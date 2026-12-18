# The admission round: an upstream is published only with a checked state

**Date:** 2026-12-09
**Branch:** `provider_mode`
**Status:** approved and implemented 2026-12-09. Revised the same day after implementation: the block processor keeps its memory inside a run and has no `Reset`, the Hyperliquid label detector's call counter is reset, the result of a cancelled lower-bound detection is dropped, and the block processor's `Stop` waits for its loops (section 2). Revised 2026-12-10 after a review: an unban carries the generation of its ban, so one armed before a reset lifts nothing, and `MethodProbeDetector.known` is reset (section 2). Revised again 2026-12-10: **the `provider` mode is dropped.** The round runs at every admission in every mode, with the checks that are enabled for the upstream; nothing in the config selects it (sections "Approaches" and 1). The file keeps its name; the first version of this design introduced the round as a new mode. Revised 2026-12-14: the search calculator keeps no bound. The lower-bound processor hands every detector the bounds in use, so the calculator and the detectors built on it have no `Reset` (section 2).

## Problem

An upstream is published to its chain the moment its settings are found valid, with the state
its constructor wrote:

- the status is `Available` (`protocol.DefaultUpstreamState`), before any health check has run;
- the methods are the full spec, before method detection has removed what the node lacks;
- the labels are only the ones from the config, before any label detector has run.

The real values arrive later as separate updates. In between, anything that routes by the
published state - the chain's own selection, and a consumer of the upstream status stream that
routes on its side - works from a placeholder. It can send a request to a node that is syncing,
or one for a method the node does not serve, or skip a node whose label has not been detected
yet.

A second problem shows when an upstream is removed for a fatal settings verdict and later comes
back. Everything it knew is kept: the state, the rules' memory, and the "never go lower" checks
in the lower-bound and block processors. If the node behind the URL was re-synced or replaced,
its lower heights and bounds are rejected for as long as the instance lives, and the first thing
published on the return is the state of the node that was removed.

## Goals

1. An upstream is published only after one round of the health validation, label detection and
   method detection that are enabled for it, so its first published state carries their
   results. This holds in every mode; no mode or option selects it.
2. The status starts `Unavailable`. An upstream that has no health validator starts `Available`,
   because nothing could ever move it out of `Unavailable`.
3. An upstream that comes back after a removal starts from scratch: its state and the memory
   that would reject the node's real values are reset (the non-goals list what is kept), and
   the round fills the state again with the results of the enabled checks.
4. A returning upstream goes through the same steps as one that starts for the first time,
   through the same code.

## Non-goals

- The head, the finalized and safe blocks, the capabilities and the lower bounds are not part of
  the round. Their processors start at admission, as today. An upstream is therefore first
  published with height 0; the upstream status stream already holds an upstream back until it
  has a head.
- No deadline for the round as a whole and no retry of it. Every check bounds its own requests
  with `internal-timeout`.
- `Start()` is not changed: one synchronous settings check, and a fatal verdict there still
  means the upstream does not start.
- The run conditions and the processors' requirements are not changed. No processor starts
  earlier than today.
- No new mode and no option for the round. Which checks it runs follows from the options that
  already enable or disable health validation, label detection and method detection.
- What a detector knows about the node's software is not reset: the EVM bound detector's
  state-override and bare-header findings and its capability memory,
  the call counters and cached verdicts of the Erigon and log-index validators, the Aztec tips
  resolver, the Solana height estimate. The next answer overwrites each of them. The two
  validators are settings validators: they keep running while the upstream is out, and
  resetting them at admission would run their full check twice at every start.
- The head processor gets no `Reset`: it already clears its last published block on every start,
  and both head implementations clear their stored block on every stop.

## Anti-goals

- A second road to admission. The first start and a return must not differ in code.
- A new state of the reducer between "out" and "admitted", or a new event for the round.
- Clearing memory that outlives a run from a processor's own `Start`. That ties the reset to
  every restart, and the head processor also restarts when a syncing pause ends, which is not a
  return. Memory that only a run's own goroutine uses is a different thing: it lives in the run
  and needs no reset at all (the block processor, section 2).

## Constraints

- The state loop is the only driver of processors and the only writer of the state
  (`upstream_state_pipeline.go`).
- A return never passes `Start()`: the settings validator's tick emits `Valid` into the loop.
  Whatever must happen on both a first start and a return has to hang off the loop's handling
  of `Valid`.
- `GenericLifecycle.Stop()` cancels the run and does not wait for a check in flight, so a
  stopped processor can still have a goroutine of the previous run finishing.
- `lower_bounds` and `blocks` cannot import `event_processors` or `upstreams`.

## Approaches

### Who gets the round

1. **A new mode, `provider` = `strict` + the round** (the first version of this design).
   `default` and `strict` keep publishing at once and get only the reset. It is opt-in, so no
   existing deployment changes. But the reset without the round is a degradation in those two
   modes: an upstream that returns is published with an unchecked placeholder in place of what
   was known about it, and nodes do come back for reasons that leave them the same node.
2. **The round on every return, in every mode, and at the first start only in `provider`.**
   Fixes the degradation, but a return then differs from a first start in two of three modes.
3. **The round at every admission, in every mode (chosen).** One behaviour: a return is a first
   start, everywhere. The mode is not needed: `strict` already enables the three checks, and in
   `default` the round runs only what the operator enabled. To publish at once, disable the
   checks. The price: existing `default` and `strict` deployments change on upgrade. The first
   publication waits for the round (at most `internal-timeout`), and a node that fails its
   health check is first published as `Unavailable`, not `Available`.

Option 3 was chosen, and with it the flag that carried the mode to the pipeline, `ProviderMode`
and `IsProvider()` are removed.

In `default` mode label and method detection are off unless enabled. Health validators depend
on the chain: on EVM, Stellar, Tron, Cosmos and Tendermint they exist only with
`validate-syncing` or `validate-peers`, which are off in `default`; Solana, Sui, Bitcoin,
Celestia, Aptos and Aztec have one in any mode unless health validation is disabled. So the
round of a `default` upstream is empty or one health check.

### How the round waits

1. **Inside the state loop (chosen).** On a `Valid` for an upstream that is out, the loop
   resets, runs the three checks concurrently, waits for them, stores the results and then
   admits. It reads no other event meanwhile. Nothing new in the reducer; an event that arrives
   during the round is simply read after it, so a fatal verdict removes the upstream through the
   ordinary path and a repeated `Valid` finds it admitted. The price: the loop is busy for the
   length of the round. The upstream is out then, only its settings validator emits, and the
   channel holds 1000 events.
2. **Beside the loop.** A goroutine runs the checks and emits one "round finished" event. The
   loop stays free, but the reducer needs a third state, the event, a rule for a fatal verdict
   that arrives during the round, a rule for a repeated `Valid`, and a way to recognise the
   result of a cancelled round.
3. **The processors' own first pass is the round.** Health, labels and methods start on "the
   settings are valid", each reports "first pass done", and a rule admits when all have
   reported. No one-shot code and no repeated request, but none of the three says "done" today
   when it has nothing to report; for labels and methods that marker would have to travel the
   same path as the results, which changes their subscription types. A marker that never comes
   keeps the upstream out forever.

Option 1 was chosen: it adds the least, and ordering comes from the loop itself.

### When the reset happens

At admission, not at removal. The state keeps changing while the upstream is out (late results
of processors that are stopping, live lower-bound corrections, bans from requests in flight), so
a reset done at removal can be dirtied before the return. A first start has no removal before
it, so only a reset at admission gives one path for both. Nobody reads the state of an upstream
that is out.

### How holders of memory are reached

One general optional interface, `Resetter`, implemented only by what holds memory, instead of
one interface per kind of memory or a method on every detector interface (which would put an
empty method on every detector that remembers nothing).

## Design

### Overview

The loop handles a `Valid` for an upstream that is out in four steps:

1. **Reset.** The rules forget, every holder of section 2 forgets, the stored state goes back to
   the initial one. The memory listed in the non-goals is kept.
2. **Round.** The health, labels and methods checks that are enabled for the upstream run once,
   concurrently. Their results go through the existing handlers into the state. The upstream is
   still out, so nothing is published. With none enabled the round returns at once.
3. **Admit.** The reducer opens the gate and publishes `ValidUpstreamEvent` with the state.
4. **Processors start**, through the existing `runProcessors`, because `admitted` now holds.

Steps 3 and 4 are today's code, untouched.

### 1. Config

Nothing. `upstream-config.mode` keeps its two values, `default` and `strict`, and the converter
keeps writing `strict`. The round has no option of its own: a check takes part when its
processor exists, and that is decided by the options that already exist
(`disable-validation`, `disable-health-validation`, `validate-syncing`, `validate-peers`,
`disable-labels-detection`, `disable-methods-detection`).

`docs/nodecore/05-upstream-config.md` gets a section on the admission of an upstream: the
round, and the returning upstream.

### 2. `Resetter`

In `pkg/utils`, beside `Lifecycle`:

```go
// Resetter is implemented by whatever remembers something about the node it works with. Reset
// forgets all of it, so the next run starts as if the node had never been seen. It is not a
// restart: it is called while the holder is stopped and starts nothing.
type Resetter interface {
	Reset()
}
```

Who implements it:

| Holder | What `Reset` clears |
|---|---|
| `availabilityRule` | the probe status goes back to the initial one, the head lag to 0 |
| `methodsRule` | `banned` and `unsupported`; it also moves to the next generation (below) |
| `GenericLowerBoundEventProcessor` | forwards to its lower-bound processor |
| `GenericLowerBoundProcessor` | its `LowerBounds`; forwards to every detector that is a `Resetter` |
| `LowerBounds` | the history and coefficients of every bound type |
| Algorand, Aptos, Bitcoin bound detectors | their remembered bound |
| `typeFilter` | forwards to the detector it wraps |
| `LabelsEventProcessor` | forwards to its labels processor |
| `GenericLabelsProcessor` | nothing of its own; forwards to every detector that is a `Resetter` |
| `EthHLTxLabelsDetector` | its count of calls, so the next call scans |
| `MethodsEventProcessor` | forwards to its methods processor |
| `GenericMethodsProcessor` | nothing of its own; forwards to every detector that is a `Resetter` |
| `MethodProbeDetector` | `known`, the last conclusive answer per probed method |

An unban is a timer that nothing can cancel, so a reset cannot take it back. The methods rule
counts its resets in `generation`, every unban carries the generation its ban was made in, and
an unban of another generation is ignored. Without it the unban of a ban from before the reset
lifts a ban of the same method made after it, and since every early unban is followed by a new
ban with a timer of its own, the bans of that method stay cut short for as long as the method
keeps being requested.

`MethodProbeDetector` keeps, per method, the last answer a probe gave, and falls back to it when
a probe has no answer. After a return that answer can belong to another node, and the round
would put it into the first published state. A round whose context is cancelled
merges nothing, for the reason a cancelled lower-bound detection is dropped; the check sits
under the lock `Reset` takes, so a round that was not cancelled always merges before a later
reset.

`LowerBoundSearchCalculator` and the detectors built on it (EVM, EVM proof, Cosmos, Cosmos gRPC,
Sui, Polkadot, Tron, Tron gRPC, beacon) remember no bound and have no `Reset`: the lower-bound
processor hands them the bounds in use at every detection, so clearing `LowerBounds` is enough.

Who calls it:

- The reducer keeps `resetters`, a list next to `reporters`, and has a `reset()` that calls
  them.
- The aggregator gets `Reset()`: it calls every processor that is a `Resetter`. This is the
  optional-interface assertion it already uses for `PredictLowerBound`.
- An owner forwards to what it owns with the same assertion.

Rule for an implementation: `Reset` is called from the state loop while the holder's processor
is stopped. A goroutine of the previous run can still be finishing, so the cleared memory must
be safe for that. Every holder above keeps it in atomics or in the concurrent map.

Safe against a data race is not enough: a late write must not bring back what the reset
cleared. A search whose context is cancelled sees every later probe fail and ends on the last
block it confirmed, which is too high. So what a cancelled detection returns is no verdict: the
search calculator returns an error instead of it, and the lower-bound processor neither stores
nor publishes it.

The Hyperliquid label detector scans only on every fifth call and answers nothing in
between. The state of an upstream that returns has lost its detected labels, so without the
reset they would stay missing until the next scan, up to four calls later; with it the first
call after the admission scans, which is the round's call.

**The block processor is not a holder.** What it remembers is used by its own goroutines only,
so it lives inside one run and a restarted processor starts over, the way the methods
processor keeps `latest`:

- the last block of each type is a local map of the event loop;
- a tag the node does not serve ends the poll loop of that tag for the run;
- `Start` first empties the channel of blocks that were put there while no run was reading it
  (a poll that finished after the stop, a block handed to `UpdateBlock`). Read first by the new
  run, such a block would pass the height check and then keep the lower blocks of a re-synced
  node out.

This is safe because the block processor's only run requirement is `admitted`: it restarts
exactly when the upstream returns. It needs no lock and no call from the pipeline.

Because each run has its own memory, two runs must never overlap: an event loop of the
previous run that is still alive could take a block meant for the new one and judge it by its
own last blocks. The block processor's `Stop` therefore waits for the run's goroutines (its
start returns the wait as the teardown, as the head processor's does), and a poll's send gives
up once the run's context is cancelled, so it cannot hold that wait.

Because the interface is optional, a holder that does not implement it is skipped silently.
Section "Testing" says what guards that.

### 3. The initial state

`NewGenericUpstream` sets the initial status after the aggregator is built:

```go
// Unavailable until the admission round says otherwise; Available when no health validator
// exists, because nothing could then move the upstream out of Unavailable
initialState.Status = startingStatus(processorAggregator)
```

Nobody outside sees this value while a health validator exists: the upstream is out until the
round ends, and the health check's `CheckOnce` always returns a verdict.

The pipeline keeps the initial state it was built with. The handlers copy before they write
(labels, blocks, lower bounds, caps), so that value is never changed and can be stored again as
it is.

### 4. One-shot checks

A processor that takes part in the round implements, in `event_processors`:

```go
// AdmissionCheck is a processor whose check is run once before the upstream is admitted. It
// returns the ordinary state events its periodic run would emit for the same answers.
type AdmissionCheck interface {
	CheckOnce(ctx context.Context) []protocol.AbstractUpstreamStateEvent
}
```

| Processor | `CheckOnce` |
|---|---|
| `GenericHealthEventProcessor` | `Validate(ctx)`, returned as one `StatusUpstreamStateEvent` |
| `LabelsEventProcessor` | the labels processor's `DetectOnce(ctx)`, one `LabelsUpstreamStateEvent` per label |
| `MethodsEventProcessor` | the methods processor's `DetectOnce(ctx)`; one `UnsupportedMethodsUpstreamStateEvent`, or nothing when no detector has an answer |

`DetectOnce` is added to the `LabelsProcessor` and `MethodsProcessor` interfaces; each has one
implementation:

- labels: every detector's `DetectLabels` runs concurrently, all are awaited, pairs with an
  empty key or value are skipped, as in the periodic run;
- methods: the existing `detect` with a fresh `latest`, returning the merged set and whether
  any detector answered.

The aggregator gets `RunAdmissionRound(ctx)`: it runs the `CheckOnce` of every processor that is
an `AdmissionCheck` concurrently, waits for all and returns their events together. Which checks
are in the round is decided by who implements the interface, so a disabled or absent processor
is skipped without a special case, and with none of the three present the round returns at once.

The round uses the same validator and detector objects as the periodic processors. Those are
stopped during the round, so nothing uses the objects from two places.

### 5. The pipeline

```go
case event := <-p.events:
	if ctx.Err() != nil {
		return
	}
	if _, valid := event.(*protocol.ValidUpstreamStateEvent); valid && !p.reducer.admitted {
		p.prepareAdmission(ctx)
		if ctx.Err() != nil {
			return // a Stop cancelled the round
		}
	}
	next := p.reducer.apply(p.current.Load(), event)
	// the rest of the loop is unchanged
```

```go
// prepareAdmission runs right before the event that admits the upstream: on its first start
// and on every return.
func (p *upstreamStatePipeline) prepareAdmission(ctx context.Context) {
	p.reducer.reset()
	p.aggregator.Reset()
	p.current.Store(p.initial)

	results := p.aggregator.RunAdmissionRound(ctx)
	if ctx.Err() != nil {
		return
	}
	for _, result := range results {
		if change := p.reducer.apply(p.current.Load(), result); change.changed {
			p.current.Store(change.state)
		}
	}
}
```

The results go through `apply`, so the availability and methods rules remember them exactly as
they would remember a periodic result. The gate drops the publication because the upstream is
out. On a first start the reset finds nothing to clear; it runs anyway, so that there is one
path.

What follows from the order of events:

- **A fatal verdict during the round** waits in the channel. The upstream is admitted when the
  round ends and removed by the next event, through `remove` as today.
- **A repeated `Valid` during the round** is read after the admission, where `admit` already
  does nothing.
- **A `Stop` during the round** cancels the context. The checks abort, their results are dropped
  and the loop exits without admitting.
- **A check that fails or times out** does not hold the upstream back. Health then says
  `Unavailable` and the upstream is published so; a labels detector that fails adds nothing or
  the label its failure maps to (the archive detector answers `archive=false`); a methods
  processor without an answer leaves the full spec.
- **The processors that start at admission repeat the round's requests once.** Normally their
  answers equal what the rules and the state already hold, and nothing is published twice. Not
  always: the methods processor's `latest` lives in a run, so its first pass does not have the
  round's answers, and a detector that fails on that pass drops its contribution until its next
  detection; the archive detector answers `archive=false` when its probe fails.

## What an observer sees differently

In every mode, at every admission:

- The `ValidUpstreamEvent` comes later, by the length of the round, and carries the health
  verdict, the detected labels and the methods without the unsupported ones. With no check
  enabled it comes at once and carries the initial state, as before.
- An upstream whose health check fails is published as `Unavailable`, not `Available`.
- The upstream status stream announces the upstream once the round is done and its first head
  has arrived, whichever is later.
- The node receives the requests of the enabled checks twice in a row: from the round, and from
  the first pass of the periodic processors.

For an upstream that returns after a removal:

- It is published with its initial state plus the results of the checks that are enabled:
  config labels and the detected ones, the health verdict, the method set without the
  unsupported methods; no lower bounds, no blocks, no capabilities, no bans. With no check
  enabled it is the initial state alone. Before this design it was published with everything it
  had when it was removed.
- A node that comes back with a lower finalized block or a lower bound is tracked from its real
  values.
- An unban timer armed before the removal still fires, and lifts nothing: it belongs to an
  earlier generation of the methods rule.
- Lower bounds are missing for the detection delay (15 s by default) plus one detection, as at
  a first start. Until then the upstream is not picked for requests that need a lower-bound
  check.

## Testing

Pipeline and reducer:

- A change stored while out is gone after the return: the published state is the initial one.
  `TestPipelineStoresWhileOutAndPublishesOnReturn` asserts the opposite today and is rewritten,
  and so is `TestGenericUpstream_ReturningWhileSyncingKeepsHeadPaused`. The reducer's own test
  of the gate (`TestReducerStoresAChangeWhileOutAndPublishesItOnReturn`) stays: the reducer
  still stores while out, it is the pipeline that resets.
- A `Valid` that arrives while the upstream is admitted (the settings validator emits one every
  tick) resets nothing and runs no round.
- After a return a banned method is back, the unsupported set is empty, the head lag is 0.
- The aggregator's `Reset` is called once per admission and before the round.
- The `ValidUpstreamEvent` carries the round's status, labels and methods, and while the round
  runs only the settings validator is running.
- With no check in the aggregator the upstream is admitted at once with its initial state.
- A fatal event emitted during the round: the upstream is admitted, then removed.
- A context cancelled during the round: nothing is published and no processor is started.

One-shot checks:

- labels `DetectOnce`: collects from all detectors, skips empty pairs, a failing detector adds
  nothing;
- methods `DetectOnce`: no answer from any detector gives no event; an empty answer gives an
  event with an empty set;
- health `CheckOnce`: one status event;
- `RunAdmissionRound` runs the checks concurrently (the round lasts as long as the slowest, not
  the sum) and skips absent processors.

`Resetter`:

- `LowerBounds` and the lower-bound processor each accept a lower value after `Reset`.
- The block processor, without any `Reset`: within a run a lower block is rejected and an
  unserved tag is polled once; after a restart a lower block is accepted, the tag is polled
  again, and blocks queued while it was stopped are dropped.
- `Reset` reaches a detector through the lower-bound processor and through `typeFilter`, and
  the Hyperliquid label detector through the labels processor; after it that detector's next
  call scans.
- Every holder in the table of section 2 has a compile-time assertion
  (`var _ utils.Resetter = (*X)(nil)`). This keeps a known holder from losing the method; it
  does not catch a holder added later, which is the cost of an optional interface.
- The lower-bound processor's reset runs under `-race` against a late write, and the result of
  a detection that ends after its run was stopped is neither stored nor published.
- The block processor's `Stop` returns only after a poll in flight has ended, and is not held
  by a poll that has nobody to hand its block to.

Upstream level:

- an upstream's first event has the health verdict, the labels and the methods;
- an upstream without a health validator starts `Available`, one with it `Unavailable`;
- a returning upstream runs the round again;
- a returning upstream without checks is published with the initial state.

## Left to the builder

- The names not fixed above, and the file the admission code lives in.
- How `LowerBounds` is cleared (a clear on the concurrent map or a fresh one behind a lock).
- Log lines for the start and the end of a round.
