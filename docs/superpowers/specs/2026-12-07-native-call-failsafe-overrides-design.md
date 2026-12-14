# NativeCall failsafe overrides: per-request switch-off of retries and hedges

**Date:** 2026-12-07
**Branch:** `ignore-failsafe` (nodecore and `drpcorg/public`)
**Status:** approved and implemented 2026-12-07

## Problem

`failsafe-config` makes an instance retry and hedge on behalf of its clients, on two levels:

- the flow level (`upstream-config.failsafe-config`): a retryable error is retried on another
  upstream, and a slow request is duplicated to other upstreams;
- the upstream level (`upstreams[].failsafe-config`): a retryable error is retried on the same
  upstream before the flow sees it.

A `NativeCall` request can already replace routing settings for itself (`config_overrides`), but
not these. A client that spreads its requests over several instances and does its own retrying
and hedging gets the instance's failsafe on top of its own:

- the first error reaches the client only after every configured attempt and delay, so the client
  cannot move on to another instance quickly;
- one item can turn into many upstream calls. With `H` hedges, `F` flow attempts and `U` upstream
  attempts the worst case is `min((1 + H) * F, matching upstreams) * U` sends.

## Goals

1. A `NativeCall` request can switch off, for its own items, each of: the flow-level retry, the
   flow-level hedge, the upstream-level retry.
2. A switch the request does not send keeps the configured behaviour. A request without the new
   field behaves exactly as today.
3. The policies of a level, their names and the order they wrap each other in are stated in one
   place, so a further policy or a further switch does not touch the supervisor, the upstream
   factory or the connector.
4. The overrides of a request travel with the request itself, so every component that receives
   the request can read them.

## Non-goals

- No switching **on** and no client-supplied values (attempts, delays, hedge count). A request
  can only remove a policy the operator configured.
- `NativeSubscribe`, the status streams and the HTTP, WebSocket and gRPC chain ingresses get no
  overrides.
- `integrity` stays not overridable. Its re-request is not a failsafe retry.
- `failsafe-config.timeout` is parsed but not applied today, and an upstream-level `hedge` block
  is accepted and ignored. Neither changes here.
- Composed executors are not cached per combination of skipped policies.
- `protocol.SelectorAppender` is not folded into `RequestHolder` here, and selectors do not move
  into `RequestOptions` here. That is a separate task; §3 only creates the place it will use.
- No operator switch to refuse the overrides, no echo in the reply, no new metrics.

## Constraints

- The emerald protos are owned by `drpcorg/public` (`proto/blockchain.proto`, generated into
  `pkg/dshackle` by `make dshackle-proto-gen`); nodecore needs the release that carries the new
  field.
- An instance built before this change drops the unknown field silently and applies its
  failsafe config. The client cannot see that from the reply; `Describe` returns the build
  version if it needs to know.
- `internal/resilience` imports `internal/protocol`, so `protocol` cannot name anything from
  `resilience`.
- `internal/config` does not depend on `internal/protocol`, so `protocol` may import `config`
  (it needs `config.BalancingStrategy`).
- The upstream-level executor wraps every send of every connector, including internal traffic
  (head polls, validators, lower bounds). Those requests must keep the configured behaviour.
- A request may be replaced by a translated copy right before it is sent
  (`sendUnaryRequest`, `method_translation.go`); the connector sees the copy.

## Approaches

### The contract

| # | Approach | Trade-off | Verdict |
|---|----------|-----------|---------|
| 1 | **Three off-only switches: `retry`, `hedge`, `upstream_retry`** | Covers "ignore" fully, needs no bounds; cannot tune | **Chosen** |
| 2 | Explicit values (attempts, delays, hedge count) | Can tune and switch on, but needs limits on every value, and one upstream-retry value for all upstreams makes little sense | Rejected |
| 3 | One `retry` switch for both levels, plus `hedge` | Fewer fields, but merges "try another upstream" with "repeat on the same upstream" | Rejected |

### How the switches reach the code

| # | Approach | Trade-off | Verdict |
|---|----------|-----------|---------|
| 1 | A context value set by the flow, read by the flow and by the connector | Smallest diff and survives request translation, but it is an untyped lookup shared by two distant readers, and the overrides end up in two carriers (flow field and context) | Rejected |
| 2 | The flow field stays; the supervisor's `GetExecutor` takes the overrides and composes an executor from two stored policies | Straightforward, but the knowledge of which policies exist and how they are ordered stays spread over the supervisor and the connector, and the upstream level still needs a second carrier | Rejected: not flexible |
| 3 | **All overrides live on the request (`RequestOptions`); each level holds a `PolicyExecutor` with its named policies and their order** | Reworks the merged overrides code and adds one method to `RequestHolder`; in exchange there is one typed carrier and one home for policies | **Chosen** |

## Key decisions

| # | Decision | Why |
|---|----------|-----|
| 1 | `ConfigOverrides.failsafe` with three `optional bool` fields; only `false` has an effect | Agreed. The same rule as `label_balancing` and `cache`: nothing is configured by default, so there is only something to switch off. |
| 2 | The upstream-level retry has its own switch | Agreed. Retrying on the same upstream and moving to another one are different things. |
| 3 | All overrides, the existing ones included, move from the execution flow to the request | Agreed. One carrier; the connector already receives the request. Supersedes decision 9 of the 2026-12-02 overrides spec. |
| 4 | The request exposes them through one companion object, `RequestOptions`, not through a getter and a setter of its own | Agreed. `RequestHolder` grows by one method now, and the later selector task moves selectors into the same object instead of adding more methods. The same pattern as `RequestObserver`. |
| 5 | Each level has a `PolicyExecutor`: the executor built from the config, a map of policy name to policy, and the order | Agreed. Used by both the supervisor and the upstreams. |
| 6 | One explicit order list per level | Agreed. Each level names exactly the policies it applies. |
| 7 | `ConfigOverrides` keeps three typed bools; `resilience` turns them into policy names, one function per level | `protocol` cannot import `resilience`, and the policy names belong to `resilience`. (Builder-side call.) |
| 8 | In this task a translated request receives the original's overrides in one place, `sendUnaryRequest` | No translator has to remember it. Selectors keep travelling through the constructors until the selector task. (Builder-side call.) |
| 9 | `UpstreamSupervisor.GetExecutor()` keeps its name and returns the `PolicyExecutor` | The test sites that mock it stay as they are. (Builder-side call.) |
| 10 | The policy-name constants are `PolicyHedge` and `PolicyRetry` | `RetryPolicy` is already a type in `resilience`. (Builder-side call.) |
| 11 | A unit test guards that every policy a builder registers is named in its level's order; there is no runtime check | A policy missing from the order would be silently never applied; it is a programming error, not a config error. (Builder-side call.) |
| 12 | Nothing is rejected: `true` and a missing field mean "as configured" | The same rule as the other overrides. |

## Design

### 1. API (`drpcorg/public`, `proto/blockchain.proto`)

```proto
message ConfigOverrides {
    BalancingStrategy balancing_strategy = 1;
    // only false has an effect: the request is not routed by label-balancing
    optional bool label_balancing = 2;
    DispatchOverrides dispatch = 3;
    // only false has an effect: the response cache is neither read nor written
    optional bool cache = 4;
    FailsafeOverrides failsafe = 5;
}

// only false has an effect on each field: the request runs without that
// failsafe policy
message FailsafeOverrides {
    // retry of a failed request on another upstream
    optional bool retry = 1;
    // duplication of a slow request to other upstreams
    optional bool hedge = 2;
    // retry of a failed request on the same upstream
    optional bool upstream_retry = 3;
}
```

The generated code in `pkg/dshackle` is regenerated with `make dshackle-proto-gen`.

### 2. Meaning of each field

| Field | Value | Effect on the request's items |
|-------|-------|-------------------------------|
| `failsafe.retry` | `false` | the `retry` of `upstream-config.failsafe-config` is not applied: the answer of the first selected upstream is returned, a retryable error included |
| | `true`, or not set | as configured |
| `failsafe.hedge` | `false` | the `hedge` of `upstream-config.failsafe-config` is not applied: a slow request is not duplicated |
| | `true`, or not set | as configured |
| `failsafe.upstream_retry` | `false` | the `retry` of `upstreams[].failsafe-config` is not applied on any upstream: each send made for the request happens once |
| | `true`, or not set | as configured |

Consequences worth stating:

- The switches are independent. `retry: false` with `hedge` left on still duplicates a slow
  request to another upstream; each copy is sent once.
- A switch for a policy the operator did not configure changes nothing.
- On a chain with `label-balancing`, moving to the next upstream or the next group after an
  error is done by the flow retry. With `retry: false` the request makes one selection:
  `pass-on-error` and the within-group fall-through do not happen. A group that is entirely
  unavailable at selection time is still skipped, as that happens inside the one selection.
- Methods with a dispatch policy that is on (broadcast, maximum-value, not-null) do not use the
  flow retry or hedge. Only `upstream_retry` affects them. The not-null walk over upstreams and
  the fan-out are dispatch behaviour, governed by `dispatch`.
- The integrity re-request stays. Both of its requests follow the three switches.

### 3. The request (`internal/protocol`)

`ConfigOverrides` moves here from `internal/upstreams/flow` and gains the three switches:

```go
// ConfigOverrides replaces, for one request, decisions the config would
// otherwise make. The zero value overrides nothing.
type ConfigOverrides struct {
	// BalancingStrategy is used in place of the configured balancing-strategy;
	// empty means as configured.
	BalancingStrategy config.BalancingStrategy
	// SkipLabelBalancing routes the request as if the chain had no
	// label-balancing: every upstream is a candidate of the balancing strategy.
	SkipLabelBalancing bool
	// SkipCache keeps the response cache out of the request: no read, no store.
	SkipCache bool
	// Broadcast, MaximumValue and NotNull switch a dispatch policy on or off for
	// the methods that declare it; nil means as configured.
	Broadcast    *bool
	MaximumValue *bool
	NotNull      *bool
	// SkipRetry runs the request without the flow-level retry.
	SkipRetry bool
	// SkipHedge runs the request without the flow-level hedge.
	SkipHedge bool
	// SkipUpstreamRetry sends the request to an upstream once, without that
	// upstream's own retry.
	SkipUpstreamRetry bool
}

// Dispatch is the request's own on/off choice for a dispatch policy, nil when
// it made none.
func (o ConfigOverrides) Dispatch(policy specs.DispatchPolicy) *bool
```

A new companion object carries them:

```go
// RequestOptions is what the caller asked about how its request is served. It
// is filled before the request enters the execution flow and only read after.
type RequestOptions struct {
	overrides ConfigOverrides
}

func (o *RequestOptions) ConfigOverrides() ConfigOverrides
func (o *RequestOptions) SetConfigOverrides(overrides ConfigOverrides)
```

`RequestHolder` gains one method, implemented by the three holders
(`UpstreamJsonRpcRequest`, `UpstreamRestRequest`, `UpstreamGrpcRequest`):

```go
RequestOptions() *RequestOptions
```

Requirements:

- `RequestOptions()` never returns nil, however the holder was built: by any constructor
  (client, stream, internal, internal subscription, with-spec-method) or as a struct literal
  inside the package.
- A holder nobody set options on has the zero `ConfigOverrides`. That is every request of the
  HTTP, WebSocket and gRPC ingresses, `NativeSubscribe`, and all internal traffic.
- The overrides do not enter the request hash, the cache key or a subscription key.

### 4. The policy executor (`internal/resilience`)

```go
type PolicyName string

const (
	PolicyHedge PolicyName = "hedge"
	PolicyRetry PolicyName = "retry"
)

// The policies of each level, outermost first. A level applies only the
// policies its list names. Hedge wraps retry: every hedged copy runs its own
// retry loop.
var flowPolicyOrder = []PolicyName{PolicyHedge, PolicyRetry}
var upstreamPolicyOrder = []PolicyName{PolicyRetry}

// PolicyExecutor is the failsafe setup of one level (the flow, or one
// upstream): the executor built from the config, and the policies it was
// built from, so a request can run with some of them left out.
type PolicyExecutor[R any] struct {
	base     failsafe.Executor[R]
	policies map[PolicyName]failsafe.Policy[R]
	order    []PolicyName
}

func NewPolicyExecutor[R any](order []PolicyName, policies map[PolicyName]failsafe.Policy[R]) *PolicyExecutor[R]

// Base is the executor as configured.
func (p *PolicyExecutor[R]) Base() failsafe.Executor[R]

// Without is the configured executor minus the named policies.
func (p *PolicyExecutor[R]) Without(skipped ...PolicyName) failsafe.Executor[R]
```

Rules of composition:

- The chain is the level's order with two kinds of names removed: those absent from the map
  (not configured) and those in `skipped`. The first remaining name is the outermost policy.
- `Base()` is composed once, at construction, with nothing skipped. With the default config the
  map is empty and `Base()` has no policies, as today.
- `Without()` with no names returns `Base()` itself: a request without overrides uses the same
  executor object as today and allocates nothing new.
- `Without()` with names composes a new executor for that call.
- A name that is unknown, or that the level does not have, is ignored.

Two builders replace `createFlowExecutor` and `createUpstreamExecutor` of
`upstream_supervisor.go`; they register a policy only when its config block is present:

```go
func NewFlowPolicyExecutor(cfg *config.FailsafeConfig) *PolicyExecutor[*protocol.ResponseHolderWrapper]
// PolicyHedge <- CreateFlowParallelHedgePolicy(cfg.HedgeConfig)
// PolicyRetry <- CreateFlowRetryPolicy(cfg.RetryConfig)

func NewUpstreamPolicyExecutor(cfg *config.FailsafeConfig) *PolicyExecutor[protocol.ResponseHolder]
// PolicyRetry <- CreateUpstreamRetryPolicy(cfg.RetryConfig)
```

The overrides are turned into names here, one function per level:

```go
// SkippedFlowPolicies names the flow-level policies the request runs without.
func SkippedFlowPolicies(overrides protocol.ConfigOverrides) []PolicyName
// SkipHedge -> PolicyHedge, SkipRetry -> PolicyRetry

// SkippedUpstreamPolicies names the upstream-level policies the request runs without.
func SkippedUpstreamPolicies(overrides protocol.ConfigOverrides) []PolicyName
// SkipUpstreamRetry -> PolicyRetry
```

Both return nil for the zero value.

### 5. Where the executors are held and used

| Place | Today | After |
|-------|-------|-------|
| `GenericUpstreamSupervisor.executor`, `UpstreamSupervisor.GetExecutor()` | `failsafe.Executor[*protocol.ResponseHolderWrapper]` from `createFlowExecutor` | `*resilience.PolicyExecutor[*protocol.ResponseHolderWrapper]` from `NewFlowPolicyExecutor` |
| `UpstreamFactory.Create` and the factory functions it calls, `ObserverConnector.executor` | `failsafe.Executor[protocol.ResponseHolder]` from `createUpstreamExecutor` | `*resilience.PolicyExecutor[protocol.ResponseHolder]` from `NewUpstreamPolicyExecutor` |
| `executeUnaryRequest` (`flow/request_processor.go`) | `upstreamSupervisor.GetExecutor().WithContext(ctx)...` | `upstreamSupervisor.GetExecutor().Without(resilience.SkippedFlowPolicies(overrides)...).WithContext(ctx)...`, `overrides` being the request's |
| `ObserverConnector.SendRequest` | `o.executor.WithContext(executorCtx)...` | `o.executor.Without(resilience.SkippedUpstreamPolicies(overrides)...).WithContext(executorCtx)...`, `overrides` being those of the request it was given |

The function passed to `GetWithExecution` is unchanged on both levels, and so are the stats,
the hooks and the `hedge_hit` metric (which simply never fires for a request without the hedge).

`executeUnaryRequest` serves the plain unary, sticky and integrity processors, so one changed
call covers all three.

`pkg/test_utils.CreateExecutor()` returns a flow `PolicyExecutor` with no policies; the
supervisor mock and the health-server stub change their return type only.

### 6. The flow (`internal/upstreams/flow`)

`GenericExecutionFlow.overrides`, `WithConfigOverrides` and `flow/config_overrides.go` are
removed. The places that read the flow's overrides read the request's instead:

| Place | Reads |
|-------|-------|
| `createStrategy`, label-balancing check | `SkipLabelBalancing` |
| `balancingStrategy` | `BalancingStrategy` |
| `dispatchEnabled` | `Dispatch(policy)` |
| `withCache` | `SkipCache` |

Their logic and priority are unchanged.

In `sendUnaryRequest`, when a translator replaced the request, the translated request receives
the original's overrides before it is handed to the connector.

### 7. The handler (`internal/server/emerald`)

- `mapConfigOverrides` returns `protocol.ConfigOverrides` and additionally maps
  `failsafe.retry`, `failsafe.hedge` and `failsafe.upstream_retry`: present and `false` sets the
  matching `Skip…` field; a nil `failsafe` message, `true` and a missing field leave it `false`.
- `NativeCall` maps the request's `config_overrides` once and sets the result on the options of
  every request it built, before the flow executes them. The flow is built without overrides.
- Request building, selectors, signing and reply rendering are untouched.

## Behaviour by request path

| Path | `retry: false` | `hedge: false` | `upstream_retry: false` |
|------|----------------|----------------|--------------------------|
| Plain unary method | one upstream selection per copy; its answer is returned | no duplication | each send happens once |
| Sticky create / send | the same as plain unary | the same | the same |
| Integrity-enforced method | both the first request and the re-request make one selection each | no duplication of either | each send happens once |
| Broadcast, maximum-value (dispatch on) | no effect | no effect | each fanned-out send happens once |
| Not-null (dispatch on) | no effect | no effect | each upstream of the walk is asked once |
| Cache hit, local methods | no effect | no effect | no effect |
| Label-balanced chain | one selection: no fall-through after an error | no effect on grouping | no effect on grouping |
| Translated method | follows the original's overrides | the same | the same |
| gRPC and REST items | the same as JSON-RPC items | the same | the same |
| Several items | all items of the request share the overrides | the same | the same |
| Internal requests, other ingresses, `NativeSubscribe` | as configured | as configured | as configured |

## Errors

Nothing new. No override value fails a request. With the retries off, the client receives the
first upstream's error where it would otherwise have received a later upstream's answer; the
error is rendered as today.

## Documentation

- `docs/nodecore/12-grpc-server.md`, "Config overrides": the updated proto block, the three rows
  of §2 in the field table, and "Things to know" entries for the independence of the switches,
  the label-balancing consequence of `retry: false`, and the dispatch paths that only
  `upstream_retry` affects.
- `docs/nodecore/05-upstream-config.md`: one sentence under `failsafe-config` saying a
  `NativeCall` request can switch the retry and the hedge off for itself, linking to that
  section; the same sentence where the upstream-level `failsafe-config` is described.

## Testing

- **`PolicyExecutor`** (`resilience`): the base chain follows the order; `Without` one name,
  both names, an unknown name, a name of a policy that is not configured; `Without` with no
  names returns the base executor; an empty map gives an executor that runs the function once.
  The order is asserted through behaviour (which policy wraps which), not through private
  fields.
- **Builders** (`resilience`): each config block present or absent registers or omits its
  policy; every policy a builder registers is named in its level's order.
- **Name mapping** (`resilience`): each `Skip…` field alone and together; the zero value gives
  nil for both levels.
- **`RequestOptions`** (`protocol`): every holder constructor yields non-nil options with the
  zero overrides; set then get; the request hash is the same with and without overrides.
- **Flow** (`flow`): with a retry policy configured, a retryable error from the first upstream
  is retried on the second without overrides, and returned with `SkipRetry`; with a hedge
  policy configured, a slow first upstream is hedged without overrides and not with
  `SkipHedge`; a translated method reaches the connector carrying the original's overrides.
  The existing strategy and dispatch tests set their overrides on the request instead of the
  flow and keep their assertions.
- **Connector** (`connectors`): with an upstream retry policy, a retryable error gives two
  sends without overrides and one with `SkipUpstreamRetry`; an internal request (no options
  set) is retried as configured.
- **Mapping** (`emerald`): a nil `failsafe` message; each field `false` alone; `true` is a
  no-op; the existing cases keep passing against the moved type.
- **Handler** (`emerald`): a `NativeCall` with `config_overrides` puts them on the options of
  every built request; a request without the field leaves them zero.
- **e2e** (`test/e2e/grpc`): one case, flow retry configured, two upstreams: a request whose
  first upstream answers a retryable error is served by the second without overrides and gets
  the error with `failsafe.retry: false`. It is written only if the Hardhat harness can produce
  a retryable upstream error deterministically; if it cannot, there is no e2e case and the
  hand-over says so. (Builder-side call.)

## Left to the builder

- Whether a holder keeps its `RequestOptions` by value or by pointer, as long as the
  requirements of §3 hold.
- File names, and names of private helpers.
- Whether `NativeCall` sets the options in its own loop or inside `buildNativeCallRequests`.
- Whether `CreateFlowExecutor` / `CreateUpstreamExecutor` of `resilience` stay for other callers
  or are removed once unused.
- How the behaviour test of the policy order observes the wrapping.
- The exact wording of the docs sections.
