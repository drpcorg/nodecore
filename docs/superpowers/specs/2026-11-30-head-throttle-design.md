# Head throttle: limit how fast one upstream may feed heads

**Date:** 2026-11-30
**Branch:** `throttle_head`
**Status:** design agreed in discussion, awaiting approval before an implementation plan

## Problem

A node that is catching up on old blocks delivers new heads far faster than the chain produces
them: hundreds per second on a chain that makes one block every few seconds. nodecore has
per-chain syncing validators, and EVM upstreams pause their head while the probe says syncing.
But the probe can miss it: the response has an unexpected shape, a proxy answers for the node,
the method is not supported. Then every replayed head of a subscription-driven head travels
through the upstream state loop, the chain supervisor, the head feeds and the locally
synthesized subscriptions.

The original task: compare the chain's `expected-block-time` with the actual speed of block
production, and throttle the upstream when it is significantly faster.

Two facts shape the design:

- `expected-block-time` is not reliable. Chains get faster and the value is updated late
  (BSC went from 3 s to 0.45 s in four steps). Observed block rates on public chains differ
  from the configured value by 10 to 75 times on several chains (Taiko is configured as 150 s
  and produces a block about every 2 s; Starknet 20 s against about 1.7 s; Cronos 5 s against
  about 0.4 s).
- Some chains have no stable block time by design. Arbitrum-style chains produce a block only
  when there are transactions: nothing for minutes, then several blocks per second.

So a rule that only says "N times faster than `expected-block-time`" would throttle healthy
upstreams.

## Goals

1. One upstream with a subscription-driven head (websocket or gRPC stream) cannot feed heads
   into nodecore faster than a limit, however fast its node replays.
2. The decision uses only what every chain provides: the upstream's own head heights and their
   arrival times, plus `expected-block-time`. No block timestamps, no comparison with other
   upstreams.
3. It is one implementation for every chain family.
4. A healthy upstream is never affected, including on chains whose `expected-block-time` is
   badly wrong and on chains that produce blocks on demand.
5. Short bursts pass untouched: a node that was down and delivers its missed blocks, a
   reconnect that jumps ahead, a real burst of blocks on the chain.
6. It recovers on its own when the node reaches the tip.
7. An operator can see that it is happening, change the numbers per chain, or switch it off.

## Non-goals

- Detecting that a node is syncing. The upstream's availability status does not change. The
  syncing validators and the lag check stay as they are.
- Polling heads. A polling head delivers at most one head per poll, so it cannot flood; it is
  neither limited nor measured.
- Limiting a node that replays slower than the limit. That load is accepted by definition.
- Correcting `expected-block-time` values. That is a change to `chains.yaml` in
  `drpcorg/public`.

## Anti-goals

- A healthy upstream on a correctly working chain loses heads because the config value is old.

## Approaches considered

### The rule

1. **Fixed minimum interval between heads.** Pass a head only if `expected-block-time / K` has
   gone by since the previous one. Simplest, but it reacts to any two close heads: it delays
   real Bitcoin blocks that arrive close together and gaps every legitimate catch-up.
   Rejected.
2. **Continuous budget.** Each passed head costs one unit; units refill at the allowed speed.
   Correct, but it has no visible "measured speed" and no explicit state, and it was hard to
   reason about step by step.
3. **Periodic check with two modes and a budget.** Every 10 seconds count how many heads the
   node delivered, compare with the allowed number, and switch a mode ON or OFF; a budget
   absorbs bursts. **Chosen:** it is the task as written (measure, compare, throttle), every step uses
   a value that can be logged, and the budget keeps the burst tolerance of approach 2.

### The signal

- **Block timestamps** (an old block arriving as a new head). Precise, but not every chain
  family carries a timestamp in its head, and the solution has to be general. Rejected.
- **Position against other upstreams** (fast and behind the chain head). Rejected: the check
  must be self-contained per upstream.
- **Marking the upstream as syncing** instead of throttling. Rejected: a wrong verdict would
  take a healthy upstream out of rotation. Throttling only removes excess heads.

### What is counted

- **The height difference** between two checks. It measures block production even for a
  polling head, but polling heads are out of scope, and it mistakes a jump for speed: a
  websocket that comes back after an outage delivers one head thousands of blocks ahead.
  Rejected.
- **The heads the node delivered.** **Chosen:** a subscription head delivers one head per
  block, so a replaying node is counted exactly as before, a jump is one head, and the flood
  to be limited is the messages themselves. It also needs no baseline and no reorg rule.

### When the budget is charged

- **At the check.** The heads above the allowed number are taken from the budget once per
  period, and the mode is decided there. Simple, but the budget is then no cap: everything
  that arrives inside one period passes, and a node that sends a burst, goes quiet for a
  check and bursts again is throttled only while it is quiet. Rejected.
- **Head by head.** **Chosen:** the first `allowedPerCheck` heads of a period are free, each
  further head takes 1 from the budget as it arrives, and the head that finds the budget empty
  turns the mode ON at once. The check only refills the budget and turns the mode OFF. No more
  than `allowedPerCheck` plus the budget passes in a period, and a node that bursts again and
  again passes, on average, the limit.

### The pace while throttled

- **Tied to the limit** (one head per `1 / allowedPerSecond`, 10 to 100 ms). A node at normal
  speed loses nothing while ON, but a throttled upstream still feeds ten heads a second,
  about 120 times the normal head load of an Ethereum upstream. Rejected.
- **One head per second, fixed.** **Chosen:** once the mode is ON the node is known to be over
  its limit, and nothing needs its heads more often. The limit only decides when the mode
  turns ON.

### The place

- **Inside `GenericHeadProcessor`'s drain loop.** Covers every head type, but it has to share
  the loop with the "no head updates" watchdog and the jump guard, and the websocket liveness
  check would need a new event to keep seeing what the node delivered. Rejected.
- **A wrapper that implements `Head` around a subscription head.** **Chosen:** it touches only
  the heads that can flood, leaves the head processor, the watchdog, the jump guard and the
  liveness detector unchanged, and can be tested alone.

## Design

### The wrapper

A new type in `internal/upstreams/blocks` (working name `ThrottledHead`) implements `Head` and
holds an inner `Head`.

| `Head` method | What the wrapper does |
|---|---|
| `Start` | Starts the inner head, then starts its own goroutine (step 0) |
| `Stop` | Stops its goroutine, then stops the inner head (step 4) |
| `Running` | Its own lifecycle |
| `HeadsChan` | Returns its own output channel |
| `OnNoHeadUpdates` | Passes the call to the inner head |
| `GetCurrentBlock` | Passes the call to the inner head |
| `UpdateHead` | Passes the call to the inner head |

The goroutine reads the inner head's `HeadsChan()` and runs the algorithm below. "Pass on"
means sending the head to the wrapper's output channel, where `GenericHeadProcessor` reads it
exactly as it reads any head today. "Skip" means the head is dropped.

`createHead` (`internal/upstreams/blocks/head_processor.go`) wraps the result of `NewSubHead`
in both places it is used: the websocket connector and the gRPC subscribe mode. `NewRpcHead`
is never wrapped. With the throttle disabled for the chain, nothing is wrapped.

### Fixed numbers

| Name | Default | What it is | Why it exists |
|---|---|---|---|
| `checkPeriod` | 10 s | How often an upstream is measured | Speed can only be measured over a period |
| `speedFactor` | 10 | How many times faster than expected is allowed | The "significantly faster" of the task; leaves room for variation and a config a few times off |
| `minAllowedPerSecond` | 10 | The lowest limit an upstream can get | On slow chains `speedFactor × expected` is tiny, so a wrong config would throttle a healthy chain; fewer than 10 heads per second is never a load problem |
| `budgetMax` | 2000 | The largest the budget can be, and its start value | Decides how big a burst passes before anything is limited |
| `throttledGap` | 1 s | The shortest time between two heads passed on while ON | A throttled upstream feeds one head per second, on every chain |

The first four can be set per chain (see Configuration). `throttledGap` is a constant in the
code.

### Values calculated once per upstream

| Name | Calculation |
|---|---|
| `expectedPerSecond` | 1 second ÷ `expected-block-time` |
| `allowedPerSecond` | the larger of `speedFactor × expectedPerSecond` and `minAllowedPerSecond` |
| `allowedPerCheck` | `allowedPerSecond × checkPeriod` in seconds |

| Chain | `expected-block-time` | `allowedPerSecond` | `allowedPerCheck` |
|---|---|---|---|
| Bitcoin | 10 min | 10 | 100 |
| Taiko | 150 s | 10 | 100 |
| Ethereum | 12 s | 10 | 100 |
| Lisk | 2 s | 10 | 100 |
| BSC | 750 ms | 13.3 | 133 |
| Arbitrum Nova | 260 ms | 38.5 | 385 |
| Base | 200 ms | 50 | 500 |
| Aptos | 100 ms | 100 | 1000 |

Every chain with a block time of one second or longer gets a limit of 10 heads per second, so
its configured value has no influence. Faster chains get ten times their expected speed.

### Values that change

| Name | Start | What it is | Read / changed |
|---|---|---|---|
| `mode` | OFF | Whether the upstream is being limited | Turned ON in step 1, turned OFF in step 3 |
| `delivered` | 0 | Heads the node delivered since the previous check, passed on or not | Raised and read in step 1, read and reset in step 3 |
| `budget` | `budgetMax` | Heads above the limit the upstream may still deliver before it is limited | Taken from in step 1, refilled in step 3 |
| `lastPassedTime` | empty | When a head was last passed on | Set on every pass, read in step 1 (ON) |
| `keptHead` | empty | One head that arrived too soon and waits | Filled in step 1 (ON), emptied in steps 2 and 3 |
| `skipped` | 0 | Heads skipped since the mode turned ON, for the log | Raised in step 1, logged and reset in step 3 |

### Steps

**Step 0, the wrapper starts (or restarts).** `mode` = OFF, `budget` = `budgetMax`,
`skipped` = 0, everything else empty.

**Step 1, a head arrives from the inner head.**

1. Add 1 to `delivered`.
2. `mode` is OFF and `delivered` > `allowedPerCheck` (the head is over this period's
   allowance): if `budget` is 1 or more, take 1 from it. Otherwise set `mode` to ON and log a
   warning.
3. `mode` is OFF and `keptHead` is empty: pass it on, set `lastPassedTime` to now.
4. Otherwise: `sinceLast` = now − `lastPassedTime`.
   - `sinceLast` ≥ `throttledGap` and `keptHead` is empty: pass it on, set `lastPassedTime`
     to now.
   - Otherwise: if `keptHead` holds a head, add 1 to `skipped`. Put the new head into
     `keptHead` and make sure a timer is set for `lastPassedTime + throttledGap`.

A head is counted whatever its height: a head far ahead of the previous one is one head, and
a repeated block is one more.

**Step 2, the timer fires.** Pass `keptHead` on, set `lastPassedTime` to now, empty
`keptHead`.

**Step 3, the check, every `checkPeriod`.**

1. `delivered` < `allowedPerCheck`: `budget` goes up by `allowedPerCheck − delivered`, not
   above `budgetMax`. The heads over the allowance were already taken from it in step 1.
2. `mode` is ON and `delivered` ≤ `allowedPerCheck`: set `mode` to OFF, pass `keptHead` on if
   there is one, log `skipped`, reset `skipped` to 0.
3. Set `delivered` to 0.

**Step 4, the wrapper stops.** Drop `keptHead`, stop the timer and the ticker.

### Properties

- A head never overtakes a kept one, in ON mode or right after it, so order is preserved, and
  the kept head is always the newest the node delivered.
- ON never delays a node that delivers heads slower than one per second, which is every
  healthy node on a chain with a block time of a second or longer. A healthy node on a faster
  chain does lose heads while ON.
- One head at most is held, so memory is constant.
- The budget is a cap: while the mode is OFF no more than `allowedPerCheck` plus the budget
  passes in one period, and the mode turns ON at the head after that, not at the next check.
- When the node reaches the tip, the next check turns the mode OFF and the budget refills at
  `allowedPerCheck − delivered` per check (about 200 s on a chain with the 10 per second
  limit).

### What the rest of nodecore sees

Nothing outside the wrapper changes. Each of these keeps working on the heads the wrapper
passes on:

- **The "no head updates" watchdog** in `GenericHeadProcessor`. In ON mode a head still passes
  every second, so a throttled node never looks stalled; a node that goes silent is noticed as
  today, and the nudge reaches the inner head through `OnNoHeadUpdates`.
- **The jump guard** (`admit`). It checks passed heads only. While ON the passed heads are a
  second of replay apart, so a node replaying more than 10000 blocks per second trips the
  guard on each of them: one chain check per second.
- **Manual heads** (`UpdateHead`, heads learned from request responses). They go to the inner
  head; they are not counted and not limited.
- **`GetCurrentBlock`.** It returns the inner head's block, which is the newest the node
  delivered, skipped or not, as today.

### Websocket liveness

`WsHeadLivenessCapDetector` (`internal/upstreams/caps/ws_head_liveness_detector.go`) reads the
head processor's published stream and treats a forward gap of two or more heights as a missed
block: it withdraws the websocket capability and gives it back five minutes after the last gap.

Decided: the throttle is meant to affect it. In ON mode the passed heads have gaps, so a
throttled EVM upstream loses the websocket capability and gets it back five minutes after it
has caught up. A node that is replaying history should not serve subscriptions. No code in the
detector changes.

Consequences:

- A throttled EVM upstream is not used for the subscriptions that need the websocket
  capability until five minutes after the mode turned OFF.
- If the mode turns ON for the only websocket upstream of a chain, the subscriptions it backs
  end and cannot be reopened for that time.
- Only EVM has this detector. gRPC subscription heads are throttled the same way and have no
  capability to lose.

### Configuration

Per chain, under `upstream-config.chain-defaults`:

```yaml
upstream-config:
  chain-defaults:
    base:
      head-throttle:
        enabled: true              # default: true in strict mode, false in default mode
        speed-factor: 10
        min-heads-per-second: 10
        budget: 2000
        check-period: 10s
```

- `enabled` falls back to the upstream mode when unset: on in `strict` mode, off in `default`
  mode. An explicit value wins in either mode. This is the same rule as `validate-lag`.
- The four numbers fall back to the defaults above when unset.
- With the throttle off, the subscription head is left unwrapped.
- Validation: `speed-factor` ≥ 1, `min-heads-per-second` > 0, `budget` ≥ 0,
  `check-period` ≥ 1s.
- The resolved values reach `createHead` through `config.Upstream`, the way `poll-interval`
  does. No per-upstream override.
- Config reload: the setting is either applied by the reload or listed in
  `restartOnlyChainDefaults` (`internal/config/reload.go`); it must not change silently
  without effect.

### Observability

For upstreams with a wrapped head:

- `nodecore_upstream_head_throttled{chain, upstream}`, gauge, 1 while `mode` is ON.
- `nodecore_upstream_heads_skipped_total{chain, upstream}`, counter.
- Log lines on the mode changes (steps 1.2 and 3.2).

## Behaviour summary

All rows are upstreams with a websocket or gRPC-stream head.

| Situation | Counted | Result |
|---|---|---|
| Ethereum, healthy | `delivered` 1 of 100 | OFF, budget full |
| Ethereum, node was down, delivers 300 missed blocks at once | `delivered` 300, budget 2000 → 1800 | OFF, nothing skipped |
| Ethereum, node replays 500 blocks per second | 100 free, 2000 from the budget, which is empty after about 4 s | The first 2100 heads pass, then ON: 1 head per second passes, websocket capability withdrawn; OFF at the first check after it reaches the tip |
| Ethereum, node sends 1024 heads in a burst every 40 s | budget 2000 → 1076 → 452 → 0 during the third burst | The first two bursts pass. From the fourth on, 400 heads of each burst pass (the limit) and the rest is throttled |
| Lisk, node catches up at 22 blocks per second | `delivered` 220, budget −120 per check | OFF for about 3 minutes, then ON until caught up |
| Taiko, configured 150 s, real 2 s | `delivered` 5 of 100 | OFF always |
| Arbitrum Nova, quiet then a burst at the chain's maximum (4–8 per second) | `delivered` up to 80 of 385 | OFF always |
| Bitcoin, three blocks within seconds | `delivered` 3 of 100 | OFF |
| BSC, configured 750 ms, real 450 ms | `delivered` 22 of 133 | OFF |
| Aptos, healthy at 27–30 per second | `delivered` 300 of 1000 | OFF |
| Aptos, node catches up at 300 per second | `delivered` 3000 per period, budget → 0 in the first period | ON about 13 s in: 1 head per second passes |
| Base, websocket back after a 30-minute outage | the jump is one head: `delivered` about 51 of 500 | OFF, nothing skipped |
| A node repeats or reorgs a few heads | each one counted, far under the limit | OFF |
| A 2 s chain makes 100 blocks per second for 30 s | budget 2000 → 1100 → 200 → 0 | Passes for about 23 s, then ON for the rest of the burst |
| Any chain, polling head | not wrapped | Unchanged |

## Known limits

- A chain configured faster than one block per second that really becomes more than ten times
  faster than configured is throttled, down to one head per second, until the value is fixed
  or `head-throttle` is changed for it. Its upstreams are then up to a second of blocks apart
  from each other, so the lag check can mark some of them as syncing.
- A burst that stays above the limit for longer than the budget lasts turns the mode ON. One
  head per second passes and, on EVM, the websocket capability is withdrawn for the burst and
  five minutes after it. The newest head is at most a second late.
- The mode turns OFF only at a check whose whole period was within the allowance. A healthy
  node whose catch-up emptied the budget stays throttled until then: up to two check periods
  after the catch-up ended.
- A burst that crosses a check gets the allowances of both periods.
- A stream that delivers few heads far apart in height is not limited: there is no flood.
- A node that replays slower than the limit is not limited.
- A replaying node behind a polling head is not reported by this feature.

## Tasks

Each is shippable on its own, in this order:

1. The wrapper with the default numbers, the mode-change logs, and its wiring in `createHead`.
2. `head-throttle` configuration.
3. Metrics.
4. Docs.

## Tests

- The wrapper alone, with a fake inner head and a fake clock: every row of the behaviour
  summary; budget never below 0 or above `budgetMax`; the mode turns ON in the middle of a
  period, at the first head the budget cannot pay for; bursts with quiet periods between them
  pass no more than the limit; a height jump, a repeated head and a
  head that went back each count as one; a check with no head; ON to OFF passes the kept
  head; order and "newest wins" in ON mode; `Stop`
  drops the kept head and stops the inner head; a restart begins OFF with a full budget;
  `OnNoHeadUpdates`, `GetCurrentBlock` and `UpdateHead` reach the inner head; no send stays
  parked after a stop.
- `createHead`: a websocket head and a gRPC subscribe head are wrapped, a polling head is not,
  and nothing is wrapped when the throttle is disabled.
- Liveness, as an integration of the existing detector with a throttled stream: the capability
  is withdrawn in ON mode and returns after the cooldown.
- Config: on by default in `strict` mode and off in `default` mode, an explicit `enabled` in
  either mode, per-chain numbers, validation errors, reload behaviour.

## Docs

- `docs/nodecore/05-upstream-config.md`: `head-throttle` under `chain-defaults`, with the
  defaults, what each number does, and the effect on the websocket capability; a row for
  `head-throttle.enabled` in the "Per-mode defaults at a glance" table. The entry carries a
  warning that the values should be changed very carefully: lower values can make nodecore
  skip heads of a healthy upstream and withdraw its websocket capability, higher values weaken
  the protection.
- `docs/nodecore/08-prometheus-metrics.md`: the two metrics.

## Left to the builder

- The wrapper's name and its lifecycle details (start and stop order, how the goroutine is
  awaited), following how the existing heads avoid a parked send.
- How the resolved settings and `expected-block-time` reach `createHead`.
- Exact log wording and levels beyond what is stated above.
- Whether the resolved `head-throttle` values make a reload rebuild the upstream or go to the
  restart-only list.

## References

- `internal/upstreams/blocks/head.go` (`Head`, `SubscriptionHead`, `NewSubHead`),
  `internal/upstreams/blocks/head_processor.go` (`createHead`, `createGrpcHead`, the drain
  loop),
- `internal/upstreams/caps/ws_head_liveness_detector.go`,
- `internal/config/upstream_config.go` (`ChainDefaults`), `internal/config/defaults.go`,
  `internal/config/reload.go`,
- `pkg/chains/chains.go` (`ExpectedBlockTime`).
