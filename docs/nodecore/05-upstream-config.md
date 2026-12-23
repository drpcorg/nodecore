# Upstream config guide

This `upstream-config` section defines how nodecore discovers, evaluates, and interacts with upstream blockchain providers.

```yaml
upstream-config:
  mode: default
  balancing-strategy: rating
  integrity:
    enabled: true
  failsafe-config:
    retry:
      attempts: 10
      delay: 2s
      max-delay: 5s
      jitter: 3s
    hedge:
      delay: 500ms
      max: 2
  chain-defaults:
    ethereum:
      options:
        internal-timeout: 5s
        validation-interval: 30s
        disable-validation: false
        disable-settings-validation: false
        disable-chain-validation: false
        disable-health-validation: false
        disable-lower-bounds-detection: false
        disable-safe-block-detection: false
        disable-finalized-block-detection: false
        disable-labels-detection: false
        disable-methods-detection: false
        validate-syncing: true
        validate-peers: true
        min-peers: 5
        validate-call-limit: true
        call-limit-size: 131072
        disable-log-index-validation: true
        disable-erigon-bug-validation: true
        disable-liveness-subscription-validation: false
      dispatch:
        broadcast: false
        maximum-value: false
        not-null: false
      poll-interval: 45s
      head-throttle:
        enabled: true
        speed-factor: 10
        min-heads-per-second: 10
        budget: 2000
        check-period: 10s
    polygon:
      poll-interval: 30s
  score-policy-config:
    calculation-interval: 5s
    calculation-function-name: "defaultLatencyErrorRatePolicyFunc"
    #calculation-function-file-path: "path/to/func"
  label-balancing:
    order:
      - full
      - archive
    pass-on-error: false
    include-default: true
  upstreams:
    - id: my-super-upstream
      chain: ethereum
      rate-limit-budget: standard-budget
      labels:
        provider: hetzner
      connectors:
        - type: json-rpc
          url: https://path-to-eth-provider.com
          headers:
            my-header: my-header-value
          response-header-deny:
            - X-Provider-Name
    - id: full-upstream
      chain: polygon
      connectors:
        - type: json-rpc
          url: https://path-to-polygon-provider.com
          headers:
            my-header: my-header-value
        - type: websocket
          url: wss://path-to-polygon-provider.com
      head-connector: websocket
      poll-interval: 5s
      options:
        internal-timeout: 15s
        validation-interval: 10s
        disable-settings-validation: false
        disable-chain-validation: true
      methods:
        ban-duration: 10m
        enable:
          - "my_method"
        disable:
          - "eth_getBlockByNumber"
      rate-limit:
        rules:
          - method: eth_getBlockByNumber
            requests: 100
            period: 1s
          - pattern: trace_.*
            requests: 5
            period: 2m
      failsafe-config:
        retry:
          attempts: 10
          delay: 2s
          max-delay: 5s
          jitter: 3s
```

It brings together:

1. Mode (`mode`) - Picks the overall operating profile. `default` is the cost-conscious profile: heads are polled lazily over HTTP, most periodic validators are off, and the [integrity](#integrity) feature is the recommended opt-in to compensate for stale reads. `strict` is the high-fidelity profile: heads are tracked over WebSocket when configured (or polled at the chain's block time when only HTTP is available), every validator runs, and `integrity` is forcibly off because real-time tracking makes it redundant. `provider` is `strict` with no default `response-timeout` in the HTTP and gRPC connectors. See [mode](#mode) below.
2. Integrity (`integrity`) - Guarantees that methods like `eth_blockNumber` and `eth_getBlockByNumber` never return stale data. When enabled, nodecore validates responses against the current head and retries with the highest-synced upstream if needed.
3. Failsafe configuration (`failsafe-config`) - Global resilience settings: retries (attempts, backoff, max delay, jitter), hedging (duplicate a slow request after a delay, with a cap on parallel hedges), and a per-request `timeout` budget.
4. Chain defaults (`chain-defaults`) - Per-chain operational defaults: poll interval, validation toggles, and detector toggles. See [Validators and labels](#validators-and-labels) below.
5. Scoring policy (`score-policy-config`) - Controls how upstream health/quality is calculated: a calculation interval and a scoring function. The score blends metrics like latency and error rate and is used by the router to pick the best upstream.
6. Balancing strategy (`balancing-strategy`) - Selects how a normal request picks an upstream: `rating` (score-ordered, the default) or `base` (round-robin). See [balancing-strategy](#balancing-strategy) below.
7. Label balancing (`label-balancing`) - Optional priority-group routing layered on top of rating: tag upstreams with `group-labels` and serve requests from the highest-priority group first. See [label-balancing](#label-balancing) below.
8. Upstreams (`upstreams`) - The actual provider entries.

Together, these settings let you (1) register providers, (2) tune resiliency and polling, (3) define how nodecore scores and selects the best upstream at runtime, (4) apply rate limiting to control request throughput, and (5) toggle the validators and label detectors that observe each upstream's health.

## mode

```yaml
upstream-config:
  mode: default
```

`mode` chooses the overall operating profile for every upstream. It is more than a connector preference - it also shifts the default values of several `chain-defaults.options.*` flags and the default `poll-interval`. Anything you set explicitly under `chain-defaults` or on an individual upstream still wins; `mode` only changes what unset fields *fall back to*.

### `mode: default` (default)

The cost-conscious profile. nodecore deliberately runs lazy and minimises the amount of work it does against each upstream:

- **Head tracking via HTTP polling at `1m`.** When `head-connector` is not set, nodecore picks the *simplest* connector available (`json-rpc` over `rest` over `grpc` over `websocket`). For an upstream with both `json-rpc` and `websocket` connectors, the WebSocket is left dormant and heads are pulled by polling JSON-RPC.
- **Most periodic validators are off by default.** With no explicit overrides, the following fall back to *disabled*: `disable-lower-bounds-detection`, `disable-labels-detection`, `disable-methods-detection`, `validate-syncing`, `validate-peers`, `validate-call-limit`. Only the cheap, structural validators run (chain id / net version, health).
- **Stale-read protection is opt-in.** Because heads are polled lazily, `eth_blockNumber` and `eth_getBlockByNumber` can return values older than the actual tip. To compensate, enable the [integrity](#integrity) feature (`integrity.enabled: true`) - it cross-checks responses against the most-advanced upstream and retries when they look stale. Integrity is the recommended way to get consistency in `default` mode.

This mode is the right choice when upstreams are expensive (paid RPCs, metered providers) and you care more about cost / request-count than about being on the exact-current head.

### `mode: strict`

The high-fidelity profile. nodecore tracks upstream state as aggressively as it can:

- **Head tracking via WebSocket when available.** When `head-connector` is not set, nodecore picks the *most capable* connector (`websocket` over `grpc` over `rest` over `json-rpc`). If a WebSocket connector is configured, heads come from `newHeads`-style subscriptions in real time. If the upstream only exposes HTTP, the fallback `poll-interval` is the chain's `expected-block-time` from [chains.yaml](https://github.com/drpcorg/public/blob/main/chains.yaml) rather than `1m`, so even HTTP-only upstreams stay close to the tip.
- **All validators run by default.** With no explicit overrides, the following fall back to *enabled*: lower-bounds detection, labels detection, `eth_syncing`, `net_peerCount` (with the `min-peers` threshold), the `eth_call` return-data limit probe, and the [compatible-clients](#compatible-clients) check. This produces an accurate, real-time view of each upstream's capabilities for routing decisions.
- **[Integrity](#integrity) is forcibly disabled.** Real-time head tracking (or block-time polling) makes the lazy stale-read compensation unnecessary. Setting `integrity.enabled: true` together with `mode: strict` is accepted by the parser but logged as a warning, and the feature is turned off.

This mode is the right choice when upstreams are self-hosted or unmetered, when you need accurate label-based routing (e.g. archive vs. full nodes), or when always-current data matters more than minimising upstream traffic.

### `mode: provider`

`strict` in everything - the same head connector choice, validators, detectors and defaults - with one difference: the HTTP and gRPC connectors have no `response-timeout` unless one is set.

- **No default `response-timeout`.** A connector that does not set [`response-timeout`](#connector-settings) has none, where the other modes give it `60s`. That holds for the `http` group and for the `grpc` group.
- **An explicit `response-timeout` still applies.** A value written on a connector bounds its requests in this mode as in any other.
- **The wait for response headers is as in every mode.** An HTTP connector gives a node 60 seconds to start answering, counted from the moment the request has been sent; this mode lifts the limit on how long the whole answer may take, not that one. Connecting comes before those 60 seconds and has its own limits, with one exception: for a `.onion` upstream a handshake that hangs inside the [Tor proxy](07-tor-setup.md) is not limited, so such a request can wait longer.
- **Internal requests are unaffected.** Head polls, validators and detectors are bounded by `internal-timeout` in every mode. The requests the [local subscription sources](13-subscriptions.md) make themselves (`eth_getLogs`, `eth_getBlockByHash`, `eth_getTransactionByHash`) are limited to 60 seconds each.

This mode is for an instance whose caller sets a deadline on every call and must be the one to decide how long a request may run. A request whose answer legitimately takes longer than a minute is then not cut by the instance before the caller's deadline. Over HTTP this holds once the node has started answering: a node that sends nothing for 60 seconds is still cut, as the list above says. The limits of nodecore's own client-facing HTTP server are separate and stay too: the answer to a plain HTTP request must be written within 2 minutes, and a JSON-RPC batch is ended when none of its items completes for 90 seconds. Calls that arrive over gRPC have no such limit.

What it gives up: a response that has started and then stalls is no longer cut after 60 seconds and retried on another upstream, so a client request that carries no deadline can wait on it until the client disconnects. Over gRPC that is also true of a call the node never answers. Over HTTP a node that never starts answering is still cut after 60 seconds, and that request is retried. Hedging still applies.

### Per-mode defaults at a glance

`provider` uses the `strict` fallback for every row below, and wherever this document gives a mode-dependent default.

| Field | `default` mode fallback | `strict` mode fallback |
|---|---|---|
| `head-connector` (when unset) | simplest connector type | most capable connector type |
| `poll-interval` (when unset) | `1m` | chain's `expected-block-time` |
| `disable-lower-bounds-detection` | `true` (off) | `false` (on) |
| `disable-labels-detection` | `true` (off) | `false` (on) |
| `disable-methods-detection` | `true` (off) | `false` (on) |
| `validate-syncing` | `false` (off) | `true` (on) |
| `validate-lag` | `false` (off) | `true` (on) |
| `chain-defaults.<chain>.head-throttle.enabled` | `false` (off) | `true` (on) |
| `validate-peers` | `false` (off) | `true` (on) |
| `validate-call-limit` | `false` (off) | `true` (on) |
| `integrity.enabled` | as configured (default `false`) | forced to `false` |
| `disable-log-index-validation` | `true` (off) | `false` (on) |
| `disable-erigon-bug-validation` | `true` (off) | `false` (on) |
| `compatible-clients.enabled` | `false` (off) | `true` (on) |
| `chain-defaults.<chain>.dispatch.*` | `false` (off) | `true` (on) |

## Admission of an upstream

An upstream becomes visible to routing, and to anything that reads the state nodecore publishes for its upstreams, when it is **admitted**. That happens once its settings are found valid: at startup, and again every time it comes back after being removed for a fatal settings error (for example a wrong chain id). Both go the same way, in every mode.

### The admission round

Before an upstream is admitted, nodecore runs the checks that are enabled for it once and publishes the upstream with their results:

- **What the round checks.** Health validation, label detection and method detection, each only when it is enabled for the upstream. They run once, concurrently. Each check bounds its own requests with `internal-timeout`; the round has no deadline of its own and is not retried.
- **What is published.** The first published state already carries the health verdict, the detected labels and the method set without the methods the node does not serve.
- **A check that fails does not hold the upstream back.** A failed health check publishes the upstream as `Unavailable`, a label detector that fails adds nothing or the value its failure maps to (the archive detector, for example, reports `archive=false` when its probe fails), and method detection without an answer leaves the full method set. The periodic checks correct this later.
- **What is not part of the round.** The head, the finalized and safe blocks, the capabilities and the lower bounds. Their tracking starts when the upstream is admitted, so it is first published without a head.
- **Disabled checks are skipped.** With none of the three enabled the upstream is admitted at once, with status `Available`, every method of the chain's spec and only the labels from the config. In `default` mode label and method detection are off unless enabled, so the round is at most a health check there, and on the chains whose health validators are off by default (EVM among them) it has nothing to do.

The periodic checks start at admission and repeat the round's requests once. Normally their answers equal what is already published. A check that fails on that pass can change it until its next run: a method detector that does not answer no longer removes the methods it removed in the round, and a failed archive probe reports `archive=false`.

### A returning upstream starts from scratch

An upstream that was removed and later passes validation again does not keep the state it was removed with. Before its admission round the published state goes back to the initial one: the labels from the config only, no lower bounds, no finalized or safe block, no capabilities, no banned methods, the full method set. The checks that never accept a lower value (the lower bounds, the finalized and safe block) start over as well, so a node that was re-synced or replaced behind the same URL is tracked from its real values. The round then fills the state again with the results of the checks that are enabled, exactly as at startup; the lower bounds follow after their usual detection delay.

Not everything nodecore knows about the node's software is forgotten. For example, whether an EVM node serves `eth_capabilities` is asked again only once an hour, so after a node is replaced its lower bounds can be found the slower way for up to that long.

## compatible-clients

nodecore can refuse upstreams that run a node client version known to be broken. The rules come from [`compatible-clients.yaml`](https://github.com/drpcorg/public/blob/main/compatible-clients.yaml) in `drpcorg/public`: a copy is embedded at build time, and the running process refreshes it from a URL so a newly blacklisted version takes effect without a redeploy.

```yaml
upstream-config:
  compatible-clients:
    enabled: true          # default: true in strict mode, false in default mode
    allow-undetected: true # default: a node whose client cannot be probed is not held out
    url: https://raw.githubusercontent.com/drpcorg/public/main/compatible-clients.yaml
    refresh-interval: 10m
```

* `enabled` - Turns the whole feature on: the rules are refreshed and every upstream whose chain family has a client label detector (see [Validators and labels](#validators-and-labels)) gets the client version validator. Mode-dependent default: `false` in `default` mode, `true` in `strict` mode
* `allow-undetected` - What happens when a node that has never answered its client probe keeps not answering (the provider blocks `web3_clientVersion`, a timeout, an unparseable answer). `true`: the upstream passes the check, no client means no rule; `false`: the upstream is held out as a non-fatal settings error until a later tick answers. A node that answered at least once is always judged on its last reported client instead. **_Default_**: `true`
* `url` - Where the rules are refreshed from. An `http(s)://` URL fetched with a plain GET, or a local file path (with or without a `file://` prefix). **_Default_**: the raw file on the `main` branch of `drpcorg/public`
* `refresh-interval` - How often the rules are re-read. Must be greater than zero. **_Default_**: `10m`

The section is applied on restart only; a [config reload](#config-reload) reports a change to it.

### The rules file

```yaml
rules:
  - client: reth
    blacklist: [v1.4.0, v1.4.1, v1.4.2]
  - client: reth
    networks: [bsc]
    blacklist: ["reth/v1.6.0-2a4968e/x86_64-unknown-linux-gnu"]
  - client: erigon
    networks: [ethereum]
    blacklist: [v2.40.0, "3.1.0"]
```

Each entry names a `client` (matched case-insensitively against the detected `client_type` label, e.g. `reth`, `erigon`, `geth`, `lighthouse`, `solana`), an optional list of `networks` (chain names or short names, case-insensitive), a `blacklist` of versions and an optional `whitelist`. Any other key (such as `excluded-methods`) is ignored.

An entry **without** `networks` is the client's default rule. An entry **with** `networks` extends that default on those networks: the effective blacklist is the union of both, while the effective whitelist is the network entry's when it has one, otherwise the default's. Several entries for the same client and network merge the same way. A client with no entry at all is never checked.

| Upstream | Effective blacklist | Effective whitelist |
|---|---|---|
| reth on ethereum | 1.4.0, 1.4.1, 1.4.2 | none |
| reth on bsc | 1.4.0, 1.4.1, 1.4.2, `reth/v1.6.0-…` | none |
| erigon on ethereum | 2.40.0, 3.1.0 | none |
| erigon on polygon | no rule, never checked | |

A non-empty whitelist that does not contain the detected version is a violation, as is a version in the blacklist. A whitelist is not unioned on purpose: unioning would make a network entry *looser* than the default, which is never what a network-specific allow list means.

### Version matching

The detected version and every rule entry are normalized (trimmed, one leading `v` dropped, lowercased). The detected version additionally has a *core*, the part before the first `-` or `+`. A rule entry matches when it equals the normalized version or its core, so a bare entry such as `v1.4.0` matches every build of that release while `v1.4.0-5e4e5c6` matches only that build. Entries are never prefixes: `1.4` does not match `1.40.0`. The raw string the node reports is not compared, only the parsed version label.

| Node reports | Detected version | Core | Entry `v1.4.0` | Entry `v1.4.0-5e4e5c6` |
|---|---|---|---|---|
| `reth/v1.4.0-5e4e5c6/x86_64-unknown-linux-gnu` | `v1.4.0-5e4e5c6` | `1.4.0` | match | match |
| `reth/v1.4.0-9a1b2c3/…` | `v1.4.0-9a1b2c3` | `1.4.0` | match | no |
| `erigon/2.40.0/linux-amd64/go1.19` | `2.40.0` | `2.40.0` | entry `v2.40.0` matches | |
| `Nethermind/v1.25.4+20b10b35/linux-x64/dotnet8` | `v1.25.4+20b10b35` | `1.25.4` | entry `1.25.4` matches | |

### What a violation does

The check is a settings validator: it runs at startup and then on every `validation-interval`, probing the node's client with the family's client label detector (`web3_clientVersion` on EVM, `GET /eth/v1/node/version` on a beacon node, `getVersion` on Solana, and so on). A violation is a fatal settings error: the upstream is refused at startup and removed at runtime, and re-admitted as soon as a later check is clean (after the node is upgraded, or after the rules change). A node that does not answer the probe is judged on the client it last reported, against the current rules: a transient probe failure says nothing new about it, so a removed node stays out until it proves a different version, and a node that was fine stays in. A node that has **never** answered cannot be checked: with `allow-undetected: true` (the default) it passes, no client means no rule, and the next tick probes it again; with `allow-undetected: false` it is a non-fatal settings error, like with every other settings validator: at startup the upstream is not admitted until a later tick answers, at runtime its state is kept. A node whose client or version comes back empty matches no rule and passes.

### Refresh behaviour

The process starts on the embedded copy of the rules and fetches `url` right away in the background, then every `refresh-interval`. Unchanged content is skipped. A fetch that fails, returns a non-200 status or does not parse keeps the rules currently in use; the first failure after a success is logged at Warn, repeats at Debug, so an offline deployment keeps working on the embedded rules without filling the log. An accepted change is logged once at Info and is seen by every upstream on its next check.

## Extending the chain registry at startup

NodeCore ships with the public chain registry embedded from
[`drpcorg/public`](https://github.com/drpcorg/public). For private or
consortium chains (e.g. a Besu network with a customer-specific chain id),
two environment variables let you extend the registry at startup without
forking:

| Env var | Purpose |
|---------|---------|
| `NODECORE_EXTRA_CHAINS_PATH` | Path to a YAML file using the same schema as `chains.yaml`. Its entries are merged on top of the embedded registry. |
| `NODECORE_SPECS_PATH` | Directory of JSON method-spec files (same schema as the specs in [`drpcorg/public`](https://github.com/drpcorg/public)). The specs found here **extend** the embedded specs — they are loaded *in addition to* the built-in ones. A spec whose `name` already exists in the embedded set is rejected, so extras can only add new method specs, not silently replace built-ins. |

A minimal extra-chains file for a single Besu network:

```yaml
chain-settings:
  default:
    expected-block-time: 2s
    lags:
      lagging: 5
      syncing: 10
  protocols:
    - type: eth
      settings:
        method-spec: "eth"
      chains:
        - id: BesuPrivate
          short-names: [besu-acme-prod]
          chain-id: "0xdeadbeef"
          grpcId: 60001
```

Then point an upstream at it like any other chain:

```yaml
upstreams:
  - id: besu-acme
    chain: besu-acme-prod
    connectors:
      - type: json-rpc
        url: http://besu.internal:8545
```

NodeCore will:

- Allocate an internal `Chain` id for any extra short-name that isn't
  already registered (ids start at 2³⁰ to avoid colliding with generated
  values).
- Return the correct `eth_chainId` and `net_version` for the extra chain
  because both methods read from the configured `chain-id` rather than
  forwarding upstream.
- Reject duplicate short-names or `grpcId` collisions with already-known
  chains at startup.

## integrity

```yaml
integrity:
  enabled: true
```

By default, NodeCore polls upstreams periodically and does not maintain real-time tracking of chain heads. This can lead to situations where certain methods, such as `eth_blockNumber` or `eth_getBlockByNumber`, return stale values. The integrity feature ensures that these methods always return values that are consistent with or ahead of the currently known head.

When `integrity.enabled`: `true`, NodeCore enforces the following guarantees:

1. Non-decreasing results. Returned block numbers are always greater than or equal to the previously observed head or finalized block. NodeCore will never return an older block.

2. Validation and fallback. When a response from an upstream is less than the current head or finalized block, NodeCore automatically retries the request against the upstream with the highest known head (upstreams are pre-sorted by block height).

3. Manual head updates. When a response is greater than the currently tracked head or finalized block, NodeCore updates its internal head/finalized state immediately to reflect the newer value.

This mechanism provides stronger consistency guarantees without requiring full real-time head tracking across all upstreams.

## failsafe-config

```yaml
failsafe-config:
  retry:
    attempts: 10
    delay: 2s
    max-delay: 5s
    jitter: 3s
  hedge:
    delay: 500ms
    max: 2
```

`failsafe-config` defines global resilience rules that the execution flow uses while handling a request across multiple upstreams. The execution flow picks the current best upstream as provided by the scoring subsystem and applies hedging for slowness and retries for retryable errors, potentially switching to a different upstream on subsequent attempts.

Execution scheme:

1. Pick an upstream.
2. Send a request
   - If `hedge.delay` elapses with no response, the execution flow may launch a hedge (speculative parallel request), up to `hedge.max` additional copies. Hedges can target other upstreams.
3. First success wins. As soon as any in-flight attempt (original or hedge) returns a successful response, the executor returns it and cancels other in-flight attempts.
4. Retry on retryable errors. If an attempt returns a retryable error, the execution flow applies the retry policy. Non-retryable errors end the flow immediately (returned to the client).

nodecore uses the [failsafe-go](https://failsafe-go.dev/) library for resiliency primitives. At the moment we rely on:

- Retry policy – provided by failsafe-go
- Hedge policy – [custom implementation](../../internal/resilience/parallel_hedge.go) (instead of the default) for stricter latency semantics

**Why a custom hedge policy?**

The baseline hedging behavior has a few drawbacks for our use case:

- If an immediate error arrives from the primary request, the default behavior may still wait for the hedge delay (or cascade hedges serially), slowing error paths.
- Hedge requests may be issued sequentially, effectively waiting for each attempt instead of firing truly in parallel after the delay.

To eliminate these issues, nodecore implements a pure hedging strategy with clear timing and parallelism guarantees:

- Delay gate - A hedged request is sent only if `hedge.delay` has fully elapsed and the primary has not completed successfully. If we receive any response (success or error) before `hedge.delay` elapses, we return it immediately (no hedges launched)
- Parallel launch - Once `hedge.delay` elapses with no success, we launch up to `hedge.max` parallel hedges immediately (not one-by-one)
- First-success-wins - As soon as any in-flight attempt (primary or any hedge) returns success, we return that response and cancel all other in-flight attempts.

`failsafe-config` fields:

1. The `retry` section:
   - `attempts` - Maximum number of request attempts, including the initial one. **_Default_**: `3`
   - `delay` - Base wait time before a retry. Used as the starting backoff.
   - `max-delay` - Upper bound for retry backoff. The effective delay will never exceed this value
   - `jitter` - Adds randomization to each backoff
2. The `hedge` section:
   - `delay` - How long to wait after sending the initial request before launching hedged requests. Can't be less than 50ms. **_Default_**: `1s`
   - `max` - Maximum number of additional parallel hedged requests to launch once the delay has elapsed. **_Default_**: `2`

A `NativeCall` request of the [gRPC server](12-grpc-server.md#config-overrides) can switch the retry and the hedge off for itself.

## chain-defaults

```yaml
chain-defaults:
  ethereum:
    options:
      internal-timeout: 5s
      validation-interval: 30s
      disable-validation: false
      disable-settings-validation: false
      disable-chain-validation: false
      disable-health-validation: false
      disable-lower-bounds-detection: false
      disable-labels-detection: false
      disable-methods-detection: false
      validate-syncing: true
      validate-peers: true
      min-peers: 5
      validate-call-limit: true
      call-limit-size: 131072
    poll-interval: 45s
    dispatch:
      broadcast: true
      maximum-value: true
      not-null: true
    local-subscriptions:
      enable: true
      enable-new-heads: true
      enable-logs: true
      enable-new-pending-transactions: true
  polygon:
    poll-interval: 30s
    balancing-strategy: base
```

The `chain-defaults` section defines per-chain baseline settings. `<chain>.options` apply to upstreams of that chain unless explicitly overridden in the upstream configuration; `<chain>.dispatch` controls routing policies for the whole chain and is not a per-upstream setting.

`chain-defaults` fields:

* `<chain>.options` - Behavioral, validation, and detector toggles for all upstreams of this chain. Several of the boolean toggles fall back to different values depending on [`mode`](#mode); see the per-mode defaults table there for the exact fallbacks. Leaving a `*bool` field unset means "use the mode-dependent fallback":
  * `internal-timeout` - Maximum time allowed for internal nodecore probes (head poll, settings validators, label detectors). **_Default_**: `5s`
  * `validation-interval` - How frequently nodecore re-runs validators and label detectors against the upstream. **_Default_**: `30s`
  * `disable-validation` - Master switch. When `true`, no validators of any kind run. **_Default_**: `false`
  * `disable-settings-validation` - Disables the settings validators as a group (chain id / net version, peers, syncing, call-limit). **_Default_**: `false`
  * `disable-chain-validation` - Disables only the chain-id / net-version validator. **_Default_**: `false`
  * `disable-health-validation` - Disables only the health validators (per chain family). **_Default_**: `false`
  * `disable-lower-bounds-detection` - Disables the earliest-available-block detector. Mode-dependent default: `true` in `default` mode, `false` in `strict` mode
  * `disable-labels-detection` - Disables the EVM label detectors (client/version, archive, gas, flashblock, etc.). Mode-dependent default: `true` in `default` mode, `false` in `strict` mode
  * `disable-methods-detection` - Disables runtime detection of which RPC methods the node actually serves. Mode-dependent default: `true` in `default` mode, `false` in `strict` mode. Detection runs at upstream start and hourly thereafter; the interval is fixed and not derived from `validation-interval`. See [How method detection interacts with `methods`](#how-method-detection-interacts-with-methods)
  * `archive` - **Deprecated**, use the per-upstream [`labels`](#fields) `archive` entry instead. When set on an upstream it is translated into that label at startup with a warning. Setting it under `chain-defaults.<chain>.options` has never had any effect
  * `validate-syncing` - For EVM chains, calls `eth_syncing` periodically and marks the upstream unavailable when it is syncing. For beacon-chain upstreams it probes `GET /eth/v1/node/syncing` instead (marking the upstream `Syncing`, or `Unavailable` when its execution layer is offline). Bitcoin-family upstreams probe `getblockchaininfo` (`initialblockdownload`, plus a headers-vs-blocks lag threshold). For NEAR upstreams the `status` probe's `sync_info.syncing` and a stale-head guard on `latest_block_time` drive the same signal (always on as part of health validation). Starknet upstreams probe `starknet_syncing` (a plain `false` or a sync object, judged with a lag threshold). TON upstream health uses `getMasterchainInfo` liveness (v2) and `masterchainInfo` `gen_utime` freshness (v3). Cosmos upstreams read the node's own flag — `status` → `sync_info.catching_up` over the `tendermint` connector, `GET /cosmos/base/tendermint/v1beta1/syncing` over the LCD, `Service/GetSyncing` over the `grpc` connector. Polkadot upstreams read `isSyncing` from `system_health`. Stellar upstream health uses `getHealth` (stellar-rpc, which polices its own 30s staleness threshold; a "not initialized" rejection means the node is bootstrapping) and the `GET /health` booleans (Horizon). Mode-dependent default: `false` in `default` mode, `true` in `strict` mode
  * `validate-peers` - For EVM chains, calls `net_peerCount` periodically and pairs with `min-peers`. For beacon-chain upstreams it probes `GET /eth/v1/node/peer_count`. Bitcoin-family upstreams call `getconnectioncount`. NEAR upstreams probe `network_info` `num_active_peers`. Starknet has no peer probe (nodes sync from the feeder gateway, not p2p), so `validate-peers` has no effect there; likewise for TON and Stellar upstreams. Cosmos upstreams probe `net_info` → `n_peers` over the `tendermint` connector only — neither the LCD nor the gRPC API exposes a peer count, so a `rest`- or `grpc`-driven cosmos upstream ignores this flag too. Polkadot upstreams read `peers` from the same `system_health` response as the syncing check, gated on the node's own `shouldHavePeers` flag. Mode-dependent default: `false` in `default` mode, `true` in `strict` mode
  * `min-peers` - Minimum acceptable peer count when `validate-peers` is on. **_Default_**: `1`
  * `validate-call-limit` - For EVM chains, periodically probes the upstream's `eth_call` return-data limit and marks the upstream unhealthy when its observed limit is below `call-limit-size`. Mode-dependent default: `false` in `default` mode, `true` in `strict` mode
  * `call-limit-size` - Threshold (in bytes) of the smallest acceptable `eth_call` return-data limit. **_Default_**: `1000000` (1 MB)
  * `disable-log-index-validation` - Disables the EVM receipt log-index validator. The validator detects upstreams whose `logIndex` resets per transaction instead of increasing globally through the block. Mode-dependent default: `true` in `default` mode, `false` in `strict` mode
  * `disable-erigon-bug-validation` - Disables the EVM Erigon balance-bug validator. Every 10th settings validation the validator checks `web3_clientVersion`; on an Erigon node it then binary-searches `[1, latest]` with an `eth_call` whose state override installs a contract returning its own balance. A block where the node answers `0x` instead of data means the historical state is broken and the upstream is removed (fatal settings error) until a later check is clean. Each probe is a single call bounded by `internal-timeout`. A check that cannot reach a verdict (client version or latest block unreadable, or no probe answered with data) is a non-fatal settings error: at startup the upstream is not admitted until a later check passes, afterwards its state is kept. Mode-dependent default: `true` in `default` mode, `false` in `strict` mode
  * `disable-safe-block-detection` - Disables periodic safe-block polling on EVM upstreams. When `true`, nodecore skips `eth_getBlockByNumber("safe", …)` calls. **_Default_**: mode-dependent — `true` in `default` mode, `false` in `strict` mode
  * `disable-finalized-block-detection` - Disables periodic finalized-block polling on EVM upstreams. When `true`, nodecore skips `eth_getBlockByNumber("finalized", …)` calls, does not cache with `finalization-type: finalized`, and skips finalization-lag tracking. Set to `true` for chains like Viction (PoSV) that lack Ethereum's finalized-block concept. **_Default_**: `false`
  * `disable-liveness-subscription-validation` - Controls whether an EVM upstream whose head is driven by a WebSocket must prove its head is *live* before it advertises the WebSocket subscription capability (`WsCap`) and can back client subscriptions. When the validation is enabled, such an upstream gains `WsCap` only once its head has advanced **consecutively** — 3 blocks in a row (2 consecutive height increments) — and loses it on a forward gap of skipped blocks, a stall (no head progress within an adaptive timeout derived from the chain's expected block time), or a WebSocket disconnect, pulling the upstream out of subscription serving until it recovers; after a gap it stays out for a short cooldown before it can go live again (duplicate heights and backward reorgs are tolerated, and regular RPC routing is unaffected throughout). Set to `true` to skip the check and keep the historical "connected WebSocket ⇒ `WsCap`" behavior. Only affects EVM upstreams with a WebSocket head connector; poll-head upstreams and non-EVM chains are never gated. **_Default_**: mode-dependent — `true` in `default` mode, `false` in `strict` mode
* `<chain>.dispatch` - Per-chain dispatch policy toggles. These options affect routing for the whole chain, not individual upstreams:
  * `broadcast` - Enables fan-out broadcast for method specs with `dispatch: broadcast` (for example transaction propagation). In `default` mode this falls back to `false`; in `strict` mode it falls back to `true`.
  * `maximum-value` - Enables fan-out maximum-value aggregation for method specs with `dispatch: maximum-value` (for example nonce-like reads). In `default` mode this falls back to `false`; in `strict` mode it falls back to `true`.
  * `not-null` - Enables sequential retry for method specs with `dispatch: not-null`. In `default` mode this falls back to `false` to avoid extra upstream requests; in `strict` mode it falls back to `true`. See [Method specs](https://github.com/drpcorg/public/blob/main/docs/method-specs.md#settings) for dispatch semantics
  * A gRPC `NativeCall` request can switch each of the three policies on or off for itself, see [Config overrides](12-grpc-server.md#config-overrides)
* `<chain>.poll-interval` - How often nodecore polls upstreams of that chain for new head / finality information
  * Example: `ethereum.poll-interval: 45s` means all Ethereum upstreams are polled every 45 seconds unless overridden. The **_default_** is `1m` in `mode: default`, and the chain's expected block time in `mode: strict`
* `<chain>.label-balancing` - Per-chain override of the global [label-balancing](#label-balancing) block. When set it fully replaces the global block for this chain
* `<chain>.local-subscriptions` - Per-chain control over locally-synthesized subscriptions. For `eth_subscribe` topics that nodecore can serve by aggregating across upstreams (`newHeads`, `logs`, `newPendingTransactions`), this decides whether to use that local source or a plain node-backed passthrough (a single upstream subscription). All toggles default to `true` (local synthesis on, the historical behavior). With a toggle on, `newHeads` and `logs` are served locally or fail with `no available upstreams`; turn the toggle off for a chain that cannot serve the topic locally (for example when every upstream's head is polled over JSON-RPC). `newPendingTransactions` still falls back to a passthrough where no upstream has the capability:
  * `enable` - Master switch for the chain. `enable: false` turns off local synthesis for all three topics
  * `enable-new-heads` / `enable-logs` / `enable-new-pending-transactions` - Per-topic overrides that win over `enable` (e.g. `enable: false` with `enable-logs: true` keeps only `logs` local)
  * Note: the synthetic `drpc_pendingTransactions` method has no node-backed equivalent and is **always** served locally — it is never affected by these flags
  * See [Subscriptions](13-subscriptions.md) for how local synthesis and aggregation work
* `<chain>.balancing-strategy` - Per-chain override of the global [`balancing-strategy`](#balancing-strategy). Selects how a normal request (one not already handled by a more specific path such as sticky-send, quorum, dispatch, or [label-balancing](#label-balancing)) picks an upstream: `rating` orders candidates by their [score-policy](#score-policy-config) rating, `base` uses plain round-robin. When unset, the chain inherits the global value
* `<chain>.validate-lag` - When enabled, derives each upstream's availability from how far its head trails the chain head. An `Available` upstream that lags behind the best observed head by more than the chain's `settings.lags.syncing` threshold (a chain-metadata value from the embedded `chains.yaml`, overridable via [`NODECORE_EXTRA_CHAINS_PATH`](#extending-the-chain-registry-at-startup)) is marked `Syncing`, which deprioritizes it during routing until it catches up; when the lag drops back within the threshold the upstream's probe-reported status is restored. If a chain has no positive `settings.lags.syncing` threshold (i.e. `0` or unset), the check is disabled for that chain and no upstream is ever downgraded by lag. Unlike `validate-syncing`, which asks each node about its own sync state, this compares heads *across* upstreams of the chain, so it catches nodes that report healthy but silently fall behind. Mode-dependent default: `false` in `default` mode, `true` in `strict` mode
* `<chain>.head-throttle` - Limits how fast one upstream may feed new heads into nodecore. A node that is catching up on old blocks pushes heads far faster than the chain produces them - hundreds per second on a chain that makes a block every few seconds - and its syncing probe does not always report it. Without a limit every one of those heads is processed. The throttle applies to heads that are pushed by the node: a `websocket` head connector, or a `grpc` one in `head-mode: subscribe`. A polled head delivers at most one head per poll and is never throttled.
  * How it works: nodecore counts the heads the upstream delivers in every `check-period`. The allowed speed is `speed-factor` times the chain's expected block rate (from `expected-block-time` in [chains.yaml](https://github.com/drpcorg/public/blob/main/chains.yaml)), but never less than `min-heads-per-second`. The heads a period allows at that speed are free; each head above them is taken from the upstream's `budget` as it arrives, and a period under the allowed number refills the budget. The head that finds the budget empty switches the throttle on at once: nodecore then passes on the newest head once a second and skips the heads in between. The first `check-period` that ends with the upstream back within the limit switches the throttle off. Heads are counted, not heights, so a single head far ahead of the previous one - a WebSocket that comes back after an outage - is not mistaken for a flood
  * `enabled` - Turns the throttle on or off for the chain. Mode-dependent default: `false` in `default` mode, `true` in `strict` mode
  * `speed-factor` - How many times faster than the chain's expected block rate an upstream may deliver heads. Default: `10`. Must be at least `1`
  * `min-heads-per-second` - The lowest limit an upstream can get, whatever `expected-block-time` says. Default: `10`. With the defaults every chain with a block time of one second or longer is limited to 10 heads per second, so an out-of-date `expected-block-time` cannot make nodecore throttle a healthy upstream of such a chain
  * `budget` - How many heads above the allowed speed an upstream may deliver before it is throttled. It lets short bursts through untouched: a node that was down and delivers the blocks it missed, a reconnect that jumps ahead, a real burst of blocks on the chain. Default: `2000`
  * `check-period` - The period the heads are counted over: its allowance is `check-period` times the allowed speed, and at its end the budget is refilled and the throttle may switch off. Default: `10s`. Must be at least `1s`
  * While an EVM upstream is throttled its head has gaps, so the head liveness check (`disable-liveness-subscription-validation`), when it is on, withdraws its WebSocket capability: the upstream stops serving subscriptions until five minutes after it has caught up. Regular requests are not affected
  * Observability: a log line when the throttle switches on and another when it switches off, and the `nodecore_upstream_head_throttled` and `nodecore_upstream_heads_skipped_total` [metrics](08-prometheus-metrics.md)

  > **⚠️ Change these values very carefully.** The defaults are chosen so that a healthy upstream is never throttled, even on chains whose `expected-block-time` is out of date or that produce blocks in bursts. Lowering `speed-factor`, `min-heads-per-second` or `budget` can make nodecore skip heads of a healthy upstream, and on EVM chains that also takes its WebSocket capability away, so subscriptions stop being served from it. Raising them weakens the protection against a node that replays history. The usual reason to touch them is a single chain that reached the limit while healthy - change the values for that chain only.

> **⚠️ Note**: Chain names in this section must match the identifiers defined in [chains.yaml](https://github.com/drpcorg/public/blob/main/chains.yaml)

See [Validators and labels](#validators-and-labels) below for what each validator does and how it maps to these flags.

`gas-price-condition` is a chain metadata setting from embedded `chains.yaml`, not a per-upstream option. When present for an EVM chain, nodecore validates `eth_gasPrice` against the configured comparison conditions (for example `eq`, `ne`, `gt`, `gte`, `lt`, `lte` or symbolic equivalents) as part of settings validation.

## score-policy-config

```yaml
score-policy-config:
  calculation-interval: 5s
  calculation-function-name: "defaultLatencyErrorRatePolicyFunc"
  #calculation-function-file-path: "path/to/func"
```

The `score-policy-config` section defines how nodecore evaluates and ranks upstreams. It provides a flexible rating subsystem that uses built-in or user-defined Typescript functions to compute scores based on multiple performance dimensions. The result of this calculation directly influences which upstream is selected by the execution flow.

**How it works**:

1. Metrics collection. or each chain and RPC method, nodecore continuously tracks:
   - Latency percentiles: p90, p95, p99
   - Request statistics: total requests, total errors, error rate, successful retries
   - Blockchain state metrics: head lag (distance from the latest head), finalization lag (distance from the latest finalized block)
2. Rating subsystem. At each `calculation-interval`, the rating subsystem invokes a scoring function that calculates the upstreams' rating based on these metrics.
   - By default, a built-in function (e.g. defaultLatencyErrorRatePolicyFunc) is used. [All default functions](../../internal/config/default_ts_funcs.go)
   - Optionally, you can provide a custom TypeScript function that defines your own rating logic
3. Execution flow - the execution flow itself does not evaluate upstreams; it simply picks the best one according to the latest rating.

**Writing a custom scoring function with the following rules**:

1. Function signature

```typescript
function sortUpstreams(upstreamData: UpstreamData[]): SortResponse;
```

2. `UpstreamData` object

```typescript
{
  id: string,
  method: string,
  metrics: {
    latencyP90: number,
    latencyP95: number,
    latencyP99: number,
    totalRequests: number,
    totalErrors: number,
    errorRate: number,
    headLag: number,
    finalizationLag: number,
    successfulRetries: number
  }
}
```

3. `SortResponse`

```typescript
{
  sortedUpstreams: string[],  // list of upstream IDs sorted from best → worst
  scores: {
    id: string,               // upstream identifier
    score: number             // calculated score for this upstream
  }[]
}
```

`score-policy-config` fields:

- `calculation-interval` - How often the scoring subsystem recalculates upstream scores. **_Defaults_**: `10s`
- `calculation-function-name` - The name of a built-in scoring function to use. Possible functions - `defaultLatencyPolicyFunc`, `defaultLatencyErrorRatePolicyFunc`. **_Default_**: `DefaultLatencyPolicyFuncName`
- `calculation-function-file-path` - Path to a custom TypeScript file implementing your own scoring function

> **⚠️ Note**: Both `calculation-function-name` and `calculation-function-file-path` can't be set at the same time.

## label-balancing

```yaml
upstream-config:
  # global default — applies to every chain unless overridden under chain-defaults
  label-balancing:
    order:
      - full
      - archive
      - fast
    pass-on-error: false
    include-default: true
  chain-defaults:
    polygon:
      # per-chain override — fully replaces the global block for this chain
      label-balancing:
        order:
          - archive
          - full
  upstreams:
    - id: up1
      chain: ethereum
      group-labels: [full, fast]
      connectors:
        - type: json-rpc
          url: https://full-node.example.com
    - id: up2
      chain: ethereum
      group-labels: [archive]
      connectors:
        - type: json-rpc
          url: https://archive-node.example.com
```

By default nodecore balances every request across **all** of a chain's upstreams using the
[score-policy](#score-policy-config) rating. `label-balancing` layers an optional
**priority-group** mode on top: you tag upstreams with `group-labels` and declare an
`order` of those labels; requests are served from the highest-priority group first and fall
through to lower-priority groups when the current group cannot serve. Rating still decides
ordering **within** a group.

It is configured as a **global default** under `upstream-config.label-balancing` (applies to
every chain) and can be **overridden per chain** under `chain-defaults.<chain>.label-balancing`
(the per-chain block fully replaces the global one for that chain). When neither is set,
behavior is unchanged (pure rating).

> **⚠️ Requires a retry policy.** Falling through to the next group **after an error** is
> driven by retries: each retry re-selects an upstream, which is how the request advances
> within and across groups. Retries only happen when a [`failsafe-config`](#failsafe-config)
> `retry` policy is configured. Without one,
> a request makes a **single** upstream selection and will not advance on an error response —
> so `pass-on-error` and within-group error retries have no effect. (Falling through a group
> that is *entirely* unavailable at selection time still works without retries, since that
> happens within the single selection.) Set a `retry` policy with enough `attempts` to cover
> the upstreams you expect to traverse.

How groups are traversed:

- Groups are visited in `order`, then the default group (unlabeled upstreams) last.
- Within a group, upstreams keep the usual rating order.
- An upstream is selected **at most once per request**, even if it carries several labels and
  thus belongs to several groups.
- An entirely-dead group (every upstream unavailable / method banned / rate-limited) **always**
  falls through to the next group, regardless of `pass-on-error`.

`label-balancing` fields:

- `order` - Ordered list of group label names, highest priority first. **_Required_** when
  `label-balancing` is set; entries must be non-empty and unique.
- `pass-on-error` - Controls retry routing after a *retryable error response* (each error
  triggers a fresh upstream selection):
  - `false` (**_default_**) - retry **within the current group** (next-best untried upstream);
    advance to the next group only once the current group has no selectable upstream left.
  - `true` - **jump straight to the next group** on a retryable error, skipping any untried
    upstreams in the current group.
- `include-default` - When `true` (**_default_**), upstreams carrying none of the `order`
  labels form a final fallback group tried after all configured groups. When `false`, those
  upstreams are excluded from routing while label-balancing is active.

The per-upstream `group-labels` field (see [Fields](#fields)) assigns an upstream to one or
more groups. Labels not present in `order` route the upstream to the default group.

A request that carries a [routing header](02-server-config.md#routing-headers)
(`X-Nodecore-Group-Label` or `X-Nodecore-Upstream-Id`, when `server.routing-headers` is on) is
not routed by label-balancing: the client named what it wants, so the group order,
`pass-on-error` and `include-default` are skipped for that request and the chain's
[`balancing-strategy`](#balancing-strategy) orders the upstreams the header admits.

A gRPC `NativeCall` request can switch label-balancing off for itself, see
[Config overrides](12-grpc-server.md#config-overrides).

## balancing-strategy

```yaml
upstream-config:
  # global default — applies to every chain unless overridden under chain-defaults
  balancing-strategy: base
  chain-defaults:
    ethereum:
      # per-chain override
      balancing-strategy: rating
```

`balancing-strategy` selects how a **normal** request picks an upstream — that is, a request
not already handled by a more specific routing path (sticky-send, quorum, dispatch, or
[label-balancing](#label-balancing), all of which keep priority over this setting):

- `rating` (**_default_**) - orders candidates by their [score-policy](#score-policy-config)
  rating and prefers the best-scored available upstream.
- `base` - plain round-robin across the chain's available upstreams, ignoring rating.

It is configured as a **global default** under `upstream-config.balancing-strategy` (applies to
every chain) and can be **overridden per chain** under `chain-defaults.<chain>.balancing-strategy`.
Resolution order is per-chain override → global default → `rating`.

A gRPC `NativeCall` request can name the strategy for itself, see
[Config overrides](12-grpc-server.md#config-overrides).

## upstreams

```yaml
upstreams:
  - id: my-super-upstream
    chain: ethereum
    connectors:
      - type: json-rpc
        url: https://path-to-eth-provider.com
        headers:
          my-header: my-header-value
  - id: full-upstream
    chain: polygon
    connectors:
      - type: json-rpc
        url: https://path-to-polygon-provider.com
        headers:
          my-header: my-header-value
      - type: websocket
        url: wss://path-to-polygon-provider.com
    head-connector: websocket
    poll-interval: 5s
    methods:
      ban-duration: 10m
      enable:
        - "my_method"
      disable:
        - "eth_getBlockByNumber"
    failsafe-config:
      retry:
        attempts: 10
        delay: 2s
        max-delay: 5s
        jitter: 3s
```

The `upstreams` section defines the actual blockchain providers that nodecore will route requests to.
Each upstream belongs to a specific chain, declares one or more connectors (HTTP/JSON-RPC, WebSocket, etc.) and have other specific settings.

### connectors

Each upstream can expose multiple interfaces for communication. A blockchain network may support various transports - JSON-RPC, WebSocket, REST, or gRPC - and the set of transports available for any given chain is declared by that chain's method spec (see [Method specs](11-method-specs.md)).

Supported connector types:

- `json-rpc` - HTTP-based JSON-RPC. Available on every chain family. On a Cosmos SDK chain with an EVM module (Injective and the like, `method-spec: cosmos-evm`) this is the Ethereum JSON-RPC the node serves next to its Cosmos APIs; such an upstream may mix `json-rpc` with `tendermint`/`rest`/`grpc`. `json-rpc` sorts first among connector types, so when it is present it is the internal-request connector and the EVM logic runs the probes (health, chain validation against the EVM ids, labels, lower bounds), exactly as on Ethereum chains. The head is driven separately by the `head-connector`, through the logic of that connector's API family - a `grpc` head on such an upstream is the Cosmos gRPC head, a `websocket` head is the EVM `newHeads` subscription
- `tendermint` - the Tendermint/CometBFT consensus RPC (port `26657` by convention) used by every Cosmos SDK chain. This is the one connector that speaks **two wire shapes at once**: CometBFT serves the same method set as JSON-RPC on `POST /` and as URI calls on `GET /<method>?<args>`, so a client may reach `status` either as `{"method":"status"}` or as `GET /status` and nodecore forwards the request in whichever shape it arrived.
- `websocket` - WebSocket-based JSON-RPC. Required for subscriptions and certain streaming requests (e.g. `eth_subscribe`). Also valid on a Cosmos SDK chain with an EVM module, where it carries the EVM subscriptions. On Celestia it is the DA node's websocket: `header.Subscribe` and `blob.Subscribe` in the go-jsonrpc channel dialect the node speaks (`xrpc.ch.val` events, `xrpc.cancel` to cancel, `xrpc.ch.close` when a channel ends), and as `head-connector` it drives the head through `header.Subscribe` instead of polling `header.LocalHead`
- `rest` - REST endpoints. Used by chains whose canonical API is REST-shaped (e.g. Algorand, TRON, Aptos, Cosmos SDK chains, and the Ethereum/Gnosis Beacon Chain). TRON additionally exposes an Ethereum-compatible `json-rpc` surface; you can configure either or both connectors on a TRON upstream — `rest` reaches `/wallet/*` (full node) and `/walletsolidity/*` (confirmed mirror), `json-rpc` reaches `/jsonrpc`, and the same node's gRPC API is reachable through `grpc` (`protocol.Wallet`) plus `grpc-additional` (`protocol.WalletSolidity`). Aptos upstreams use `rest` exclusively, serving the fullnode `/v1/*` API. On Cosmos SDK chains `rest` is the LCD / gRPC-gateway API (port `1317` by convention, `/cosmos/*`, `/cosmwasm/*`, `/ibc/*`)
- `grpc` - native gRPC endpoints (declared by spec on a per-chain basis; currently Sui's `sui.rpc.v2`, the Cosmos SDK gRPC API - the `cosmos.*`, `ibc.*` and `cosmwasm.*` query services, port `9090` by convention - and java-tron's `protocol.Wallet` on TRON). The URL scheme selects transport security: `grpc://host:port` is plaintext, anything else (`grpcs://`, `https://`) is TLS with the system roots or the connector's `ca`. `headers` are sent as per-call gRPC metadata; `response-header-deny` filters response *metadata* (the reserved `grpc-*` family and `content-type` are always stripped). One long-lived HTTP/2 connection per connector with client keepalives; unary calls are capped by [`settings.grpc.response-timeout`](#connector-settings), `60s` by default and not at all in [`mode: provider`](#mode-provider) (a caller's own tighter deadline always wins and propagates to the node as `grpc-timeout`), server streams live as long as the client's call. A single received message (a unary reply or one stream frame) is capped by [`settings.grpc.max-response-size`](#connector-settings), `512MB` by default. For gRPC-native chains this can be the upstream's **only** connector — it then drives head, health, chain validation, labels and lower bounds. On a cosmos upstream that mixes `grpc` with `tendermint`/`rest`, the probe connector follows the upstream `mode`: `default` prefers the simpler connector for probes, `strict` prefers gRPC — which drops the tendermint-only peers probe and trades the free `earliest_block_height` bound for a binary search. Unary and server-streaming methods are supported; the head can be driven by a head subscription or by polling (`head-mode`). Client-facing gRPC traffic enters through the [gRPC chain ingress](14-grpc-ingress.md)
- `rest-indexer` - a **self-contained indexer REST API** running next to the node API (e.g. the TON v3 indexer). This is a plain type: it may be an upstream's only connector (a standalone indexer upstream with its own head/health/bounds) or sit alongside the node-API connector on one upstream; see [TON deployment modes](#ton-deployment-modes)
- `rest-additional` - REST endpoints that augment a chain whose primary transport is something else (e.g. Hyperliquid). This is an *additional* connector: it cannot work standalone at all - an upstream cannot consist of only `rest-additional` connectors, at least one plain connector (`json-rpc` / `tendermint` / `rest` / `grpc` / `websocket` / `rest-indexer`) must also be configured
- `grpc-additional` - a **second gRPC endpoint of the same upstream**, the gRPC twin of `rest-additional`. java-tron is the case: `protocol.Wallet` is served on the full-node gRPC port (`50051`) and `protocol.WalletSolidity` (confirmed data only) on the solidity port (`50061`), with no URL path to tell them apart, so each port is its own connector - `grpc` for the full node, `grpc-additional` for the solidity port. Same URL-scheme/TLS/`ca`/`headers` handling as `grpc`. An *additional* connector: an upstream cannot consist of only `grpc-additional` connectors, and it is never the head or probe connector

By defining multiple connectors under one upstream, you give nodecore the flexibility to select the right transport for each incoming request.

Every connector must be of a type the chain's method spec declares. A connector the spec doesn't know would serve no method at all - it would only be dialed for nothing and misrepresent the upstream's transports - so such a config is rejected at load time with `connector 'grpc' is not supported by the 'eth' method spec of chain 'ethereum'`. Specs extended through `NODECORE_SPECS_PATH` (see [Method specs](11-method-specs.md)) take part in this check, since they are loaded before the config is validated.

#### connector settings

Each connector may carry a `settings` block of per-transport tuning. Settings are grouped by the transport they apply to, so that knobs for different connector kinds can be added without them colliding; today the groups are `http` and `grpc`. A group may only be set on a connector that actually uses that transport - `http` settings on a `websocket` or `grpc` connector, or `grpc` settings on anything but a `grpc`/`grpc-additional` connector, are rejected at config load rather than silently ignored.

`http` applies to the connectors backed by an HTTP client: `json-rpc`, `tendermint`, `rest`, `rest-indexer` and `rest-additional`.

  * `response-timeout` - Total budget for one upstream HTTP exchange: connecting, waiting for headers **and streaming the whole body**. A response whose body cannot be delivered within it is cut. `0s` disables this budget entirely: once the node has started answering, the caller's deadline (the gRPC/HTTP request context) is then the only thing that ends a slow exchange, which is what large streamed responses such as beacon `/validators` need. It does not change the transport-level timeouts for dialing and response headers: a node that has been sent the request and returns no response headers for 60 seconds is cut whatever this value is. (Connecting to a `.onion` upstream through the Tor proxy is outside that limit.) Must carry a unit (`120s`, `0s`). **_Default_**: `60s` in `default` and `strict` mode, none in [`provider`](#mode-provider) mode

```yaml
upstreams:
  - id: eth-beacon
    chain: eth-beacon-chain
    connectors:
      - type: rest
        url: http://beacon-node:5052
        settings:
          http:
            # no client-side budget; the caller's deadline ends the exchange
            response-timeout: 0s
```

`grpc` applies to the `grpc` and `grpc-additional` connectors.

  * `max-response-size` - The largest single message the connector accepts from the node: a unary reply, or one frame of a server stream. A larger message fails the call with `RESOURCE_EXHAUSTED`. The default lifts grpc-go's own 4MB cap, which large responses easily exceed. The same size format as [`max-request-size`](02-server-config.md#request-limits): a positive integer followed by `KB` or `MB`, binary units. At most `2047MB`: nodecore's own gRPC servers can't send a larger message on to the client. **_Default_**: `512MB`
  * `response-timeout` - The cap on one unary call of the connector. A call that does not finish within it ends with `DEADLINE_EXCEEDED`. A caller's own tighter deadline always wins. Server streams are outside it: they live as long as the client's call. `0s` removes the cap, and the caller's deadline is then the only thing that ends a slow call. Must carry a unit (`120s`, `0s`). **_Default_**: `60s` in `default` and `strict` mode, none in `provider` mode

```yaml
upstreams:
  - id: sui-node
    chain: sui
    connectors:
      - type: grpc
        url: grpc://sui-node:9000
        settings:
          grpc:
            max-response-size: 1024MB
            response-timeout: 120s
```

Every upstream must also track its head (latest block / finalization state). The connector used for head tracking is selected as follows:

- If `head-connector` is set explicitly, that type is used
- Otherwise nodecore picks the best connector available on the upstream, where "best" depends on [`mode`](#mode):
  - `mode: default` - prefers the simplest type, in order `json-rpc` → `tendermint` → `rest` → `grpc` → `websocket`
  - `mode: strict` and `mode: provider` - prefer the most capable type, in reverse order `websocket` → `grpc` → `rest` → `tendermint` → `json-rpc`

`rest-additional` and `grpc-additional` connectors are never chosen as the head connector.

### TON deployment modes

TON exposes two self-contained APIs: the **v2 HTTP API** (toncenter `ton-http-api`, connector type `rest`, base URL must include the `/api/v2` prefix) and the **v3 indexer** (toncenter `ton-indexer`, connector type `rest-indexer`, no path prefix). They have independent data windows — the v2 window is the backing liteserver's block retention, the v3 window is whatever range the indexer has been backfilled with — and independent failure modes (a stalled indexer does not affect the liteserver, and vice versa). Any combination is possible in practice: a non-archival node with a genesis-deep index, or the reverse.

Two deployment modes are supported:

- **Split (recommended)** - two upstreams of the same chain: a v2 upstream (single `rest` connector) and a v3 upstream (single `rest-indexer` connector — a plain type, fully legal on its own). Each upstream gets full independent accounting: its own head, health (v3: `masterchainInfo` freshness), chain validation (v2: zerostate hashes, v3: `global_id`), client labels, and lower bounds (v2: archival probe; v3: `first.seqno`, which may legally *decrease* when the index is backfilled deeper). Method routing between the two happens automatically: each upstream only advertises the methods its connector type carries.
- **Combined** - one upstream with both connectors. This works, but **all validations and calculations (head, health, chain validation, labels, lower bounds) are computed from the primary connector's API only** (the head/internal connector — `rest`, i.e. v2, in `mode: default`); the other connector serves its methods and takes no part in any accounting. nodecore logs a warning at upstream creation to make this explicit. Use this mode only when the v3 index's data window and health can be assumed to track the v2 node's (e.g. an indexer colocated with, and fed from, that same node).

```yaml
# Split mode (recommended)
upstreams:
  - id: ton-node
    chain: ton
    connectors:
      - type: rest
        url: http://ton-node:8081/api/v2
  - id: ton-index-v3
    chain: ton
    connectors:
      - type: rest-indexer
        url: http://ton-index:8082

# Combined mode (non-primary connector = methods only; logs a warning)
upstreams:
  - id: ton-combined
    chain: ton
    connectors:
      - type: rest
        url: http://ton-node:8081/api/v2
      - type: rest-indexer
        url: http://ton-index:8082
```

### Tor .onion upstreams

NodeCore supports connecting to upstreams hosted as Tor hidden services (`.onion` addresses) for both `json-rpc` and `websocket` connectors. This provides enhanced privacy and censorship resistance.

**Configuration requirements:**

1. Set `server.tor-url` in your config to point to a SOCKS5 proxy (usually a local Tor instance):

```yaml
server:
  tor-url: localhost:9050
```

2. Use `.onion` addresses in connector URLs:

```yaml
upstreams:
  - id: tor-upstream
    chain: ethereum
    connectors:
      - type: json-rpc
        url: http://examplehidden.onion
      - type: websocket
        url: ws://examplehidden.onion
```

When NodeCore detects a `.onion` hostname, it automatically routes the connection through the configured Tor proxy using SOCKS5. If `tor-url` is not set and a `.onion` upstream is configured, NodeCore will fail to start with an error.

## Fields

`upstreams` fields:

- `id` - Unique identifier of the upstream. **_Required_**, **_Unique_**
- `chain` - The chain this upstream serves (e.g. `ethereum`, `polygon`, `solana`, `algorand`, `aztec-mainnet`, `aptos-mainnet`). Must match values from [chains.yaml](https://github.com/drpcorg/public/blob/main/chains.yaml). **_Required_**
- `connectors` - The access endpoints for this upstream. **_Required_**, **_at least one_**. There can be only one connector of each type per upstream, at least one connector must be a plain type (not `rest-additional` / `grpc-additional`), and every connector type must be declared by the chain's method spec (see [Connectors](#connectors)). Each connector has:
  - `type` - one of `json-rpc`, `tendermint`, `websocket`, `rest`, `grpc`, `rest-indexer`, `rest-additional`, `grpc-additional`. **_Required_**
  - `url` - full endpoint URL. **_Required_**
  - `headers` - optional key/value map of extra headers to send with requests. Names are matched case-insensitively. Setting `Accept-Encoding` here overrides the `zstd, br, gzip` nodecore offers by default - see [Compression](15-compression.md#pinning-the-upstream-coding)
  - `ca` - Path to a Certificate Authority (CA) certificate file to validate client certificates (for example, if you use self-signed certificates)
  - `response-header-deny` - list of upstream response-header names that must *not* be forwarded back to the client, on top of the built-in deny list (RFC 7230 hop-by-hop headers plus `Set-Cookie` and `Server`). Matching is case-insensitive
- `head-connector` - Connector type used to fetch chain head / finality information. Must match one of the connector types configured under `connectors`, and cannot be `rest-additional` or `grpc-additional`. The head and block probes always run through the logic of this connector's API family, independently of the connector that runs the other probes (the lowest type configured, `json-rpc` first). On a chain served by several API families (a Cosmos SDK chain with an EVM module) that means a `tendermint`, `rest` or `grpc` head is polled or streamed the Cosmos way while `json-rpc` runs health, chain validation, labels and lower bounds
  - Example: `head-connector: websocket`
  - If not set, nodecore picks one according to the current [`mode`](#mode)
- `head-mode` - `subscribe` | `poll`, **_Default_**: `subscribe`. Only consulted when `head-connector` is `grpc` (every other connector type implies its mode: `websocket` subscribes, `json-rpc`/`rest`/`tendermint` poll). `subscribe` opens the chain's head stream (Sui: `SubscriptionService/SubscribeCheckpoints`); `poll` calls the head probe every `poll-interval`. If the chain has no head subscription at all (the Cosmos gRPC API has none), nodecore logs a warning and polls. If the *node* rejects the stream (e.g. a Sui fullnode without `SubscriptionService` enabled answers `UNIMPLEMENTED`), the head fails - set `head-mode: poll` for such nodes
- `poll-interval` - Overrides the chain-default `poll-interval` for this specific upstream
- `options` - Overrides the chain-default `options` for this specific upstream. See [chain-defaults](#chain-defaults) for the full set of fields
- `methods` - Per-upstream method overrides. A method cannot be listed in both `enable` and `disable`:
  - `enable` - list of methods to explicitly allow
  - `disable` - list of methods to disable for this upstream
  - `ban-duration` - How long a method is excluded from this upstream after the upstream returns an error indicating the method does not exist or is unavailable. **_Default_**: `5m`

  > **⚠️ Connector scope (current limitation)**: Every entry in `enable` is applied to **all** of the API connectors declared by the chain's [method spec](11-method-specs.md). There is no per-connector targeting today, so on a chain that exposes the same method on multiple transports (e.g. EVM chains where the spec has both `json-rpc` and `websocket`), you cannot enable a method only on `json-rpc` while leaving it off on `websocket` - the flag toggles every connector at once.
  >
  > nodecore is chain-agnostic, and for chains that legitimately use several transports this is a real limitation: methods that are valid on one transport but not the other still need an explicit `api-connector` selector here. A future revision of this field will accept an `api-connector` qualifier so an entry like `eth_call@json-rpc` (or an equivalent structured form) can be scoped to a single transport. Until then, only configure `enable` for methods that share the same shape across every connector the chain advertises.

  > **Method detection**: in `strict` mode these lists are combined with what [method detection](#how-method-detection-interacts-with-methods) finds the node actually serves. `enable` always wins.
- `rate-limit-budget` - Reference to a shared rate limit budget defined in the top-level `rate-limit` section. See [Rate Limiting](06-rate-limiting.md) for details
- `rate-limit` - Inline rate limiting configuration specific to this upstream. Cannot be used together with `rate-limit-budget`. See [Rate Limiting](06-rate-limiting.md) for details
- `rate-limit-auto-tune` - Automatically adjusts the upstream's outgoing rate limit based on observed error rate and utilization. See [Rate Limiting](06-rate-limiting.md#auto-tune-rate-limiting) for the field semantics
- `failsafe-config` - Upstream-level failsafe configuration. Only the `retry` policy can be specified at this level (hedging and timeouts are configured globally on `upstream-config.failsafe-config`). A `NativeCall` request of the [gRPC server](12-grpc-server.md#config-overrides) can switch this retry off for itself
- `group-labels` - List of priority-group labels this upstream belongs to, used by [label-balancing](#label-balancing). These are **config-defined** labels, independent of the runtime labels produced by label detectors. An upstream may belong to several groups but is still selected at most once per request
- `labels` - Map of manual labels published for this upstream. Values are strings; unquoted YAML scalars are accepted and stored as their literal text (`archive: false` is the same as `archive: "false"`). Keys and values must both be non-empty. Manual labels are **seeds**: they are published to the upstream's state at startup - so they are visible to [gRPC](12-grpc-server.md) label selectors and label matchers even when `disable-labels-detection` is `true` - but a runtime label detector that owns the same key overwrites them on its first round. The one exception is `archive: false`, which skips the EVM archive detector entirely so the configured value stands - the match is an exact, case-sensitive comparison against the literal text `false`, so `archive: False` or `archive: "FALSE"` does **not** suppress the detector and silently leaves auto-detection running. This is distinct from `group-labels`, which is config-only input to [label-balancing](#label-balancing) and is never published to upstream state; manual labels take no part in label-balancing

  > **Automatic `secure-signed` label**: when [gRPC response signing](12-grpc-server.md) is configured - `server.grpc-auth.enabled` is `true` **and** `provider-private-key-path` is set - every upstream is given `secure-signed: "true"` at startup, so gRPC clients can select signing-capable providers with a label selector. An explicitly configured `secure-signed` label always wins, which lets you opt a single upstream out.
  > **Automatic `has_grpc` label**: every upstream configured with a gRPC-family connector (`grpc` or `grpc-additional`) is given `has_grpc: "true"` at startup, so gRPC clients can select upstreams that serve gRPC methods with a label selector. Connector validation guarantees such a connector only exists on a chain whose spec declares it, so the label is never advertised where no gRPC method can be served. An explicitly configured `has_grpc` label always wins. Upstreams without a `grpc` or `grpc-additional` connector don't carry the label at all.
  > **Migration**: `options.archive` is **deprecated but still honoured**. When it is set, nodecore logs a warning at startup and translates it into this `archive` label, so existing configs keep their override; an explicit `labels.archive` always wins. Prefer `labels: {archive: false}` in new configs. Two limits worth knowing: only the **upstream-level** `options.archive` is translated - `chain-defaults.<chain>.options.archive` has never had any effect (it was parsed but never merged into the upstream's options) - and `labels` itself is per-upstream only, with no chain-defaults equivalent, so a `chain-defaults.<chain>.labels` key is silently ignored
- `lower-bounds` - Map of manual lower bounds for this upstream: bound type → bound. The allowed keys are `slot`, `state`, `receipts`, `tx`, `block`, `logs`, `trace`, `proof`, `epoch` and `blob`. A bound takes one of two forms:
  - **Fixed**: a plain number such as `state: 1`, or `{type: fixed, value: 1}`. The value must be `>= 1`. It never moves, and routing predicts exactly this value. Nodecore re-publishes it every 10 seconds with a fresh timestamp, so consumers that extrapolate bounds see a flat line.
  - **Head-relative**: `{type: head, value: -N}`, where `N` must be positive. The bound is `head - N`, or `head slot - N` for `slot`. It is clamped to `1` and never moves backwards. Nodecore publishes it every 10 seconds once the upstream's head is known, and routing extrapolates it between publishes like a detected bound. Until the head is known, nothing is published and the type is treated as unavailable. Use it for nodes that keep a fixed window, such as reth `--minimal` (`block: {type: head, value: -10064}`).

  `type` is case-insensitive. The configured value always overrides detection, and types are never derived from each other. Like detected bounds, configured ones are first published after the initial detection delay, 15 seconds by default. dshackle-convert carries over both forms of `manual-lower-bounds`.

  A lower-bound detector stops running only when all of its types are configured. The EVM block detector owns `block` and `logs`, and the EVM state detector owns `state` and `trace`. If a detector keeps running, nodecore discards its output for the configured types. `disable-lower-bounds-detection` affects only unconfigured types, so a configured bound is published even when detection is disabled. This field is per-upstream only and is unrelated to the chain-level `lower-bounds` in the chain specs.

  To stop all EVM lower-bound traffic (`eth_capabilities`, `eth_call`, `eth_getBalance`, `eth_getProof` and similar probes) on an archive node, configure every EVM type:

  ```yaml
  upstreams:
    - id: blink-eth
      chain: ethereum
      lower-bounds:
        state: 1
        trace: 1
        block: 1
        logs: 1
        tx: 1
        receipts: 1
        proof: 1
  ```

#### How method detection interacts with `methods`

When [`disable-methods-detection`](#chain-defaults) is off - the default in `strict` mode - the upstream's final method set is built in this order:

1. every method in the chain's [method spec](11-method-specs.md);
2. minus everything method detection found the node does not serve;
3. minus everything in `methods.disable`;
4. minus any method currently banned for failing at runtime (see `methods.ban-duration`);
5. plus everything in `methods.enable`.

`methods.enable` is applied last, so it is an operator override that outranks both detection and runtime bans. If detection reports a method as unsupported while `enable` forces it on, nodecore logs a warning naming that method and keeps it enabled - the configured intent stands, but the conflict is visible in the logs.

Detection only ever **removes** methods. It never adds one the chain's spec does not declare, so every served method keeps its spec-defined cache policy, block-tag parsing and sticky/integrity behaviour. Methods nodecore answers itself, such as `eth_chainId` and `net_version`, are never subject to detection because their availability does not depend on the node.

In `default` mode detection is off and an unsupported method is discovered reactively instead: the first request to fail with a "method not found"-style error bans it for `ban-duration`. Both modes keep that reactive ban - detection just means a `strict`-mode upstream stops advertising the method before any client hits the failure.

## Validators and labels

Validators and label detectors run periodically (every `validation-interval`) against each upstream and feed into the availability / routing decision. They are toggled through the `chain-defaults.<chain>.options.*` flags listed above. The following table lists the validators that nodecore ships today and which flag turns each one off.

| Validator / detector | Chains | Flag to disable | What it does |
|---|---|---|---|
| Chain id / `net_version` | EVM | `disable-chain-validation`, `disable-settings-validation`, `disable-validation` | Confirms the upstream is actually serving the configured chain. The check runs over **every** `json-rpc` and `websocket` connector of the upstream, so a wrong-chain websocket next to a right-chain json-rpc refuses the upstream at startup and removes it at runtime. A connector that does not answer within `internal-timeout` keeps an upstream that is not yet admitted (at startup, or after a removal) out until it answers, and does nothing to an upstream that is already valid. Independently, a head whose height jumps by more than 10000 from the last published head is checked over the head connector before it is accepted: another chain drops the head and removes the upstream, an inconclusive check drops the head only. That head check follows the same three flags, because only the periodic settings validation can re-admit an upstream it removed. On a Cosmos SDK chain with an EVM module the expected values are the EVM ids the chain registry declares under `chain-ids` (`eth`) and `net-version`, not the cosmos network name in `chain-id` |
| Aztec chain validator | Aztec | `disable-chain-validation`, `disable-settings-validation`, `disable-validation` | Equivalent of chain-id check, using the Aztec node's chain-id endpoint |
| Aptos chain validator | Aptos | `disable-chain-validation`, `disable-settings-validation`, `disable-validation` | Equivalent of chain-id check, using the `chain_id` from the Aptos ledger-info endpoint (`GET /v1`) |
| Bitcoin chain validator | Bitcoin | `disable-chain-validation`, `disable-settings-validation`, `disable-validation` | Equivalent of chain-id check, comparing `getblockhash 0` against the expected genesis hash per chain (`getblockchaininfo.chain` is a secondary signal - it cannot distinguish bitcoin from dogecoin) |
| NEAR chain validator | NEAR | `disable-chain-validation`, `disable-settings-validation`, `disable-validation` | Equivalent of chain-id check, comparing the `status` probe's `chain_id` against the configured chain |
| Starknet chain validator | Starknet | `disable-chain-validation`, `disable-settings-validation`, `disable-validation` | Equivalent of chain-id check, comparing the `starknet_chainId` hex-felt against the configured chain |
| Stellar chain validator | Stellar | `disable-chain-validation`, `disable-settings-validation`, `disable-validation` | Equivalent of chain-id check: rpc compares the `getNetwork` passphrase, Horizon compares `network_passphrase` from the root endpoint. In combined mode the primary (stellar-rpc) connector's validator runs |
| Celestia chain validator | Celestia | `disable-chain-validation`, `disable-settings-validation`, `disable-validation` | Equivalent of chain-id check, comparing `header.LocalHead` → `header.chain_id` (`celestia`, `mocha-4`) against the configured chain-id case-insensitively. Any non-match is fatal, including an empty id |
| Polkadot chain validator | Polkadot | `disable-chain-validation`, `disable-settings-validation`, `disable-validation` | Equivalent of chain-id check, comparing `system_chain` (`Polkadot`, `Kusama`, `Vara Network`, …) against the configured chain-id case-insensitively. Any non-match is fatal, including an empty name — an upstream that answers but cannot say which chain it serves is refused |
| TON chain validator | TON | `disable-chain-validation`, `disable-settings-validation`, `disable-validation` | v2: checks the network zerostate hashes from `getMasterchainInfo` `result.init`; v3: checks `masterchainInfo` `last.global_id`. In combined mode the primary connector's validator runs |
| Tendermint chain validator | Cosmos, Celestia (`tendermint`) | `disable-chain-validation`, `disable-settings-validation`, `disable-validation` | Equivalent of chain-id check, comparing `status` → `node_info.network` against the configured chain-id (`cosmoshub-4`, `osmosis-1`, …) case-insensitively. Cosmos chain-ids are opaque strings, not numbers. Strict: **any** non-match is fatal, including an empty `network` — an upstream that answers but cannot say which chain it serves is refused at startup |
| Cosmos chain validator | Cosmos, Celestia (`rest`) | `disable-chain-validation`, `disable-settings-validation`, `disable-validation` | The same check over the LCD: `GET /cosmos/base/tendermint/v1beta1/node_info` → `default_node_info.network` |
| Cosmos chain validator (gRPC) | Cosmos, Celestia (`grpc`) | `disable-chain-validation`, `disable-settings-validation`, `disable-validation` | The same check over the SDK gRPC API: `cosmos.base.tendermint.v1beta1.Service/GetNodeInfo` → `default_node_info.network` |
| `eth_syncing` validator | EVM | `validate-syncing` (set to `false`) or `disable-settings-validation` | Marks the upstream as syncing/unavailable when the node reports it is not fully synced |
| `net_peerCount` validator | EVM | `validate-peers` / `min-peers` or `disable-settings-validation` | Marks the upstream as unhealthy when peer count drops below `min-peers`. Accepts the count as a hex string (Ethereum nodes) or a plain number (Cosmos chains with an EVM module) |
| `eth_call` return-data limit | EVM | `validate-call-limit` or `disable-settings-validation` | Probes the upstream's maximum `eth_call` return-data size and marks it unhealthy if it is below `call-limit-size` |
| Erigon balance-bug validator | EVM | `disable-erigon-bug-validation` or `disable-settings-validation` | On Erigon nodes only (by `web3_clientVersion`), binary-searches historical blocks with a state-override `eth_call`; a `0x` answer where data is expected is fatal and removes the upstream until a later check is clean |
| Client version validator | every family with a client label detector: EVM, Beacon Chain, Solana, Bitcoin, NEAR, Aztec, Aptos, Sui, Algorand, Stellar, TON, Cosmos, Celestia (`tendermint`, `rest`, `grpc`), TRON, Starknet | [`compatible-clients.enabled: false`](#compatible-clients) or `disable-settings-validation` | Probes the node's client type and version with the family's client label detector on every settings tick and checks them against the [compatible-clients](#compatible-clients) rules; a version outside a whitelist or inside a blacklist is fatal and removes the upstream until a later check is clean |
| Health validator (EVM) | EVM | `disable-health-validation` | Generic liveness check appropriate to the chain family |
| Health validator (Solana) | Solana | `disable-health-validation` | Calls the Solana `getHealth` RPC and propagates the result |
| Health validator (Aztec) | Aztec | `disable-health-validation` | Probes Aztec node health |
| Health validator (Algorand) | Algorand | `disable-health-validation` | Probes Algorand node health |
| Health validator (Aptos) | Aptos | `disable-health-validation` | Calls the Aptos `GET /v1/-/healthy` endpoint and propagates the result |
| Health validator (Beacon) | Beacon Chain | `disable-health-validation` | Calls `GET /eth/v1/node/health` and marks the upstream available only on a 2xx response |
| Syncing validator (Beacon) | Beacon Chain | `validate-syncing` (set to `false`) | Probes `GET /eth/v1/node/syncing`; marks the upstream `Syncing` when `is_syncing` is true and `Unavailable` when `el_offline` is true |
| Peers validator (Beacon) | Beacon Chain | `validate-peers` / `min-peers` | Probes `GET /eth/v1/node/peer_count` and marks the upstream immature while connected peers are below `min-peers` |
| Health validator (Bitcoin) | Bitcoin | `disable-health-validation` | Reads `getblockchaininfo`: `initialblockdownload` or a `headers - blocks` gap beyond the chain's lag threshold marks the upstream `Syncing`. With `validate-peers` on, `getconnectioncount` of zero marks it `Unavailable` |
| Health validator (NEAR) | NEAR | `disable-health-validation` | Calls the NEAR `status` RPC; marks the upstream `Syncing` when `sync_info.syncing` is true or `latest_block_time` is stale (stale-head guard). With `validate-peers` on, also probes `network_info` and marks the upstream `Unavailable` at zero `num_active_peers` |
| Health validator (Starknet) | Starknet | `disable-health-validation` | Calls `starknet_syncing`: a plain `false` is healthy, a sync object marks the upstream `Syncing` when the current-to-highest block lag exceeds the threshold. `validate-peers` has no effect (no p2p peer count — nodes sync from the feeder gateway) |
| Health validator (Stellar) | Stellar | `disable-health-validation` | rpc: calls `getHealth` (the node polices its own 30s staleness threshold); a "not initialized" error maps to `Syncing`, every other rejection to `Unavailable`. Horizon: reads the `GET /health` booleans (the 503 body is parsed too); `core_synced=false` maps to `Syncing`. In combined mode the primary connector's validator runs; `validate-peers` has no effect |
| Health validator (Celestia) | Celestia | `disable-health-validation` | Calls `node.Ready`; anything but `true` (including the code-1 "missing permission" answer a node gives without a valid auth token) marks the upstream `Unavailable`. `validate-peers` / `validate-syncing` have no effect — the DA node exposes no peer count and reports readiness itself |
| Health validator (Polkadot) | Polkadot | `disable-health-validation`, `validate-syncing`, `validate-peers` / `min-peers` | A single `system_health` call serves both arms: `isSyncing` marks the upstream `Syncing`, and `shouldHavePeers` together with `peers` below `min-peers` marks it `Immature` (a node reporting `shouldHavePeers: false` is intentionally isolated and is not penalised). With both `validate-syncing` and `validate-peers` off, no probe is issued at all. Note the peers arm is chain-dependent: `polkadot`, `kusama`, `vara` and `avail` pin `validate-peers: false` in `chains.yaml`, so only the syncing arm runs there, while the other seven protocol groups (polymesh, westend, the asset hubs, paseo, zkverify) pin nothing and therefore follow the mode default — off in `default` mode, **on** in `strict` mode |
| Health validator (TON) | TON | `disable-health-validation` | v2: `getMasterchainInfo` liveness; v3: `masterchainInfo` `gen_utime` freshness (a stale masterchain head marks the upstream `Syncing`). In combined mode the primary connector's validator runs; `validate-peers` has no effect |
| Syncing validator (Tendermint) | Cosmos, Celestia (`tendermint`) | `validate-syncing` (set to `false`) or `disable-health-validation` | Reads the node's own opinion — `status` → `sync_info.catching_up` — and marks the upstream `Syncing` while it is fast-syncing or state-syncing. No block-time arithmetic involved |
| Peers validator (Tendermint) | Cosmos, Celestia (`tendermint`) | `validate-peers` / `min-peers` or `disable-health-validation` | Reads `net_info` → `n_peers` (rendered as a decimal *string* by CometBFT) and marks the upstream immature below `min-peers`. `net_info` is frequently firewalled off on hosted endpoints, which is why this stays off unless you enable it |
| Syncing validator (Cosmos LCD) | Cosmos, Celestia (`rest`) | `validate-syncing` (set to `false`) or `disable-health-validation` | Probes `GET /cosmos/base/tendermint/v1beta1/syncing` — the same signal as `catching_up`, exposed by the LCD as its own endpoint. The LCD publishes no peer count, so `validate-peers` has no effect on a `rest`-driven cosmos upstream |
| Syncing validator (Cosmos gRPC) | Cosmos, Celestia (`grpc`) | `validate-syncing` (set to `false`) or `disable-health-validation` | Probes `cosmos.base.tendermint.v1beta1.Service/GetSyncing` — the same signal again over the third transport. The gRPC API publishes no peer count either, so `validate-peers` has no effect on a `grpc`-driven cosmos upstream |
| Syncing validator (TRON) | TRON (`rest`, `grpc`) | `validate-syncing` (set to `false`) or `disable-health-validation` | Reads the latest block's header timestamp - `POST /wallet/getblock` over `rest`, `protocol.Wallet/GetBlock` (no `id_or_num`, `detail: false`) over `grpc` - and projects how many blocks the chain produced since then (drift / the 3s block interval). The upstream is marked `Syncing` once that projection exceeds the chain's `settings.lags.syncing`; a timestamp in the future (clock skew) counts as no drift. A TRON upstream whose probe connector is `json-rpc` runs the EVM validators instead |
| Peers validator (TRON) | TRON (`rest`, `grpc`) | `validate-peers` / `min-peers` or `disable-health-validation` | Counts the peers in the node info - `peerList` of `POST /wallet/getnodeinfo` over `rest`, `peerInfoList` of `protocol.Wallet/GetNodeInfo` over `grpc` - and marks the upstream immature below `min-peers` |
| Lower-bound detector | Solana, Algorand, Aztec, Aptos | `disable-lower-bounds-detection`; per type: [`lower-bounds`](#fields) | Determines the earliest available block / slot on the upstream so that queries against pruned ranges can be routed away |
| Lower-bound detector (Beacon) | Beacon Chain | `disable-lower-bounds-detection`; per type: [`lower-bounds`](#fields) | Binary-searches the earliest retained block, state, epoch (attestation rewards), and blob-sidecar slots so requests against pruned ranges are routed away |
| Lower-bound detector (Bitcoin) | Bitcoin | `disable-lower-bounds-detection`; per type: [`lower-bounds`](#fields) | Publishes `pruneheight` as the block/transaction lower bound when `getblockchaininfo.pruned` is true, and `1` (archive) otherwise |
| Lower-bound detector (NEAR) | NEAR | `disable-lower-bounds-detection`; per type: [`lower-bounds`](#fields) | Reads `sync_info.earliest_block_height` from `status` and publishes it as the state and block lower bounds (a sliding GC window on non-archival nodes) |
| Lower-bound detector (Starknet) | Starknet | `disable-lower-bounds-detection`; per type: [`lower-bounds`](#fields) | Verified probe of block 1: success publishes `1` as the lower bound, failure emits an explicit `UnknownBound` |
| Lower-bound detector (Stellar) | Stellar | `disable-lower-bounds-detection`; per type: [`lower-bounds`](#fields) | Publishes the earliest retained ledger as the state lower bound: `getHealth` `oldestLedger` (rpc) or `history_elder_ledger` from the root endpoint (Horizon), both sliding retention windows |
| Lower-bound detector (Celestia) | Celestia | `disable-lower-bounds-detection`; per type: [`lower-bounds`](#fields) | Reads `header.Tail` — the lowest header the node still stores (its DA sampling / pruning window) — and publishes it as the block lower bound every 2 minutes; one call, no search. Nodes older than celestia-node v0.28 lack the method, so they keep no bound and are treated as archive |
| Lower-bound detector (Polkadot) | Polkadot | `disable-lower-bounds-detection`; per type: [`lower-bounds`](#fields) | Binary-searches the oldest retained state. Each probe costs two calls — `chain_getBlockHash` to turn a height into a hash, then `state_getMetadata` at that hash — because polkadot state methods key off hashes, never heights. `State already discarded for` is read as pruned rather than as a transient failure. Steady state costs a single probe per cycle, because the previously found bound is re-confirmed before any search |
| Lower-bound detector (Tendermint) | Cosmos, Celestia (`tendermint`) | `disable-lower-bounds-detection`; per type: [`lower-bounds`](#fields) | Reads `status` → `sync_info.earliest_block_height` and publishes it as the state lower bound. One call, no search — CometBFT tells you the oldest height it still holds. Reported verbatim, `0` included |
| Lower-bound detector (Cosmos LCD) | Cosmos, Celestia (`rest`) | `disable-lower-bounds-detection`; per type: [`lower-bounds`](#fields) | The LCD has no `earliest_block_height` equivalent, so the bound is binary-searched over `GET /cosmos/base/tendermint/v1beta1/blocks/{height}` (a pruned height answers 4xx). Steady state costs a single probe per cycle, because the previously found bound is re-confirmed before any search |
| Lower-bound detector (Cosmos gRPC) | Cosmos, Celestia (`grpc`) | `disable-lower-bounds-detection`; per type: [`lower-bounds`](#fields) | The same binary search over `cosmos.base.tendermint.v1beta1.Service/GetBlockByHeight`. A pruned height answers a client-error status (`INVALID_ARGUMENT` / `NOT_FOUND` / `OUT_OF_RANGE`) or a recognizable "lowest height is N" message; any other error is retried, so an outage is never read as pruning. Steady state costs a single probe per cycle |
| Lower-bound detector (TRON) | TRON (`rest`, `grpc`) | `disable-lower-bounds-detection`; per type: [`lower-bounds`](#fields) | Binary-searches the earliest retained block every 3 minutes, probing `POST /wallet/getblock {"id_or_num": "<n>", "detail": false}` over `rest` and `protocol.Wallet/GetBlock` with the same fields over `grpc`. A pruned height answers an empty block (`{}`, or an empty `BlockExtention`); any error is retried. The height found is published as the `block`, `state`, `tx` and `receipts` bounds, which a TRON node prunes together |
| Lower-bound detector (Sui) | Sui | `disable-lower-bounds-detection`; per type: [`lower-bounds`](#fields) | Two bounds. `block` is read from `LedgerService/GetServiceInfo` → `lowest_available_checkpoint` every 2 minutes — the floor every checkpoint-addressed read (`GetCheckpoint`, `ListCheckpoints`, `ListTransactions`, `ListEvents`) is checked against. An unpruned node reports an explicit `0`, published as `1` (archive); only an absent field leaves the previous bound in place. `lowest_available_checkpoint_objects` is ignored: since sui-node v1.66 it echoes the same number and is deprecated, and no Sui gRPC read addresses state by checkpoint. `epoch` routes `GetEpoch` alone and is binary-searched hourly over `GetEpoch` (an epoch below the node's index floor answers `NOT_FOUND`), because epoch metadata lives in the node's rpc-store index, whose floor is unrelated to either checkpoint watermark and is reported nowhere |
| Method detector (EVM) | EVM | `disable-methods-detection` | Narrows the upstream's method set to what the node actually serves. Two independent detectors: `rpc_modules` attributes every spec method to a module and strips those whose module the node does not report, while a short list of methods that module membership does not guarantee (`trace_callMany`, `eth_simulateV1`, `debug_storageRangeAt`, …) is confirmed with a direct read-only call. Runs at upstream start and hourly thereafter - the answer only changes when a node is restarted with different `--http.api` flags. A detector that cannot reach the node keeps its previous answer rather than reporting that everything is supported. Only ever removes methods - see [How method detection interacts with `methods`](#how-method-detection-interacts-with-methods) |
| Label detectors (EVM) | EVM | `disable-labels-detection` | Populates upstream labels - client name & version, archive vs. full, gas limit, flashblock support, high-latency-tx capability. Labels are exposed via the [gRPC API](12-grpc-server.md) so external consumers can target upstreams with specific capabilities. The archive probe is skipped when the upstream sets the manual label `archive: false` (see [`labels`](#fields)), which leaves the configured value in place. The gas labels come from a contract-creation `eth_call` that asks for a 600M gas budget: `gas-limit` is the budget the node granted, `extra_gas_limit` is `600000000` when that budget is above 590M and the granted value otherwise; no gas label is set when the node gives no usable answer (Monad upstreams are then judged by their own probe) |
| Label detectors (Aptos) | Aptos | `disable-labels-detection` | Populates client name & version labels from the ledger-info endpoint (`GET /v1`) |
| Client label detector (Beacon) | Beacon Chain | `disable-labels-detection` | Reads `GET /eth/v1/node/version` and publishes the consensus-client type and version labels (Lighthouse, Prysm, Teku, Nimbus, etc.) |
| Client label detector (Bitcoin) | Bitcoin | `disable-labels-detection` | Parses `getnetworkinfo.subversion` (`/Satoshi:26.1.0/`) into client type and version labels |
| Client label detector (NEAR) | NEAR | `disable-labels-detection` | Reads `version.version` from `status` and publishes the client (`neard`) and version labels |
| Client label detector (Starknet) | Starknet | `disable-labels-detection` | Two client detectors behind one handler: `pathfinder_version` is tried first, then `juno_version`; the one that answers sets the client (`pathfinder` or `juno`) and version labels |
| Client label detector (Stellar) | Stellar | `disable-labels-detection` | rpc: reads `getVersionInfo` and publishes `stellar-rpc` with its version; Horizon: reads `horizon_version` from the root endpoint and publishes `horizon` |
| Client label detector (TON) | TON | `disable-labels-detection` | v2: reads title/version from `GET /openapi.json`; v3: reads `GET /doc.json` and publishes `ton-index-go` with its version |
| Client label detector (Tendermint) | Cosmos, Celestia (`tendermint`) | `disable-labels-detection` | Publishes `client_type=cosmos` and the **CometBFT** version from `status` → `node_info.version` |
| Client label detector (Cosmos LCD) | Cosmos, Celestia (`rest`) | `disable-labels-detection` | Publishes `client_type=cosmos` and the **SDK application** version from `node_info` → `application_version.version` (e.g. gaia's `v21.0.0`), falling back to the CometBFT version when a trimmed LCD omits it. The two connectors therefore report different `client_version` values for the same node — app version vs. consensus-engine version |
| Client label detector (Cosmos gRPC) | Cosmos, Celestia (`grpc`) | `disable-labels-detection` | Publishes `client_type=cosmos` and the **SDK application** version from `cosmos.base.tendermint.v1beta1.Service/GetNodeInfo`, with the same CometBFT-version fallback as the LCD detector |
| Client label detector (TRON) | TRON (`rest`, `grpc`) | `disable-labels-detection` | Publishes `client_type=tron` and the java-tron version from the node info's `configNodeInfo.codeVersion` - `POST /wallet/getnodeinfo` over `rest`, `protocol.Wallet/GetNodeInfo` over `grpc` |

`disable-validation` is the master switch and overrides every per-validator flag.