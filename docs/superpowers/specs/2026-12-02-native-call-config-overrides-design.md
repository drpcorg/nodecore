# NativeCall config overrides: per-request replacement of config-driven routing

**Date:** 2026-12-02
**Branch:** `ignore_settings` (nodecore and `drpcorg/public`)
**Status:** design agreed in discussion, awaiting approval

## Problem

How a request is routed is decided by the operator's config: `label-balancing`,
`balancing-strategy`, `chain-defaults.<chain>.dispatch` and the cache policies. A client of the
emerald gRPC API cannot change any of it for its own requests.

That breaks a client which follows an instance's state and then asks for data that matches it.
The instance announces the head it aggregated over all upstreams of a chain. A request for
`latest` carries a height selector that asks for the upstream with the freshest head first. Under
`label-balancing` that ordering is applied inside each group, so the request is served by the
first group even when the announced head came from an upstream of a later group: the answer is
behind a head the same instance has just reported. The other settings have the same shape: a
client that expects a write to be broadcast, a nonce read to be the maximum over upstreams, a
fresh answer instead of a cached one, or an even spread over upstreams gets whatever the config
says instead.

## Goals

1. A `NativeCall` request can state, per setting, the value it wants used for its own items in
   place of the configured one.
2. The settings covered: `balancing-strategy`, `label-balancing`, the three dispatch policies,
   the response cache.
3. A setting the request does not mention keeps its configured value. A request without the new
   field behaves exactly as today.
4. The overrides apply to every item of the request.

## Non-goals

- `NativeSubscribe` and the status streams get no overrides.
- The HTTP, WebSocket and gRPC chain ingresses get no equivalent.
- Not overridable: `integrity`, `failsafe-config` (retries, hedging), rate limits, per-upstream
  `methods`, `mode`, validators, poll intervals. The last three are process-wide state that no
  single request can change.
- No operator switch to refuse the overrides: their purpose is to be independent of the config.
- No echo of the applied overrides in the reply, no new metrics.
- No richer values for `label-balancing` or the cache than on/off (no client-supplied group
  order, no read-only or write-only cache mode).

## Constraints

- The emerald protos are owned by `drpcorg/public` (`proto/blockchain.proto`, generated into
  `pkg/dshackle` by `make dshackle-proto-gen`); nodecore needs the release that carries the new
  field.
- `blockchain.proto` has no proto3 `optional` field yet. The generator in use supports them
  (`protoc` 36.1 locally); the generated Go fields are pointers.
- An instance built before this change drops the unknown field silently and routes by config.
  The client cannot see that from the reply; `Describe` returns the build version if it needs to
  know.

## Approaches

| # | Approach | Trade-off | Verdict |
|---|----------|-----------|---------|
| 1 | One boolean on the request: "route the reference way", nodecore decides what that means | No proto change when a setting is added, but the client cannot pick settings or values | Rejected: the client wants to choose |
| 2 | A repeated enum, one value per setting to ignore | Client picks settings, but "ignore" needs a hidden fallback per value, and a setting with more than two states (`rating`/`base`) cannot be stated | Rejected |
| 3 | A repeated message with a `oneof` per setting | Explicit values, but the same setting can appear twice with different values and needs a conflict rule | Rejected |
| 4 | Every `NativeCall` ignores the config, no API change | No client work, but no way to keep the configured behaviour | Rejected |
| 5 | **One message, one typed field per setting, unset = as configured** | A new overridable setting is a new field and a release of `drpcorg/public` | **Chosen** |

## Key decisions

| # | Decision | Why |
|---|----------|-----|
| 1 | `NativeCallRequest.config_overrides`, request-level | Agreed. One routing intent per request; items do not differ. |
| 2 | `balancing_strategy` is an enum with explicit `BASE` and `RATING` | Agreed. The choice is not binary, so the client names the value it wants. |
| 3 | `label_balancing` and `cache` are `optional bool`; only `false` has an effect | Agreed: on/off is enough. `true` cannot enable groups or policies the operator never configured. |
| 4 | The three dispatch policies are separate `optional bool` fields, each can be forced on or off | Explicit values, and a client that fans out itself can switch a policy off. |
| 5 | `cache: false` skips both the read and the store | The same shape as the existing quorum-read branch; a request that refuses cached data does not feed the cache either. (Builder-side call, not discussed in detail.) |
| 6 | Precedence between the settings stays as in config: `label-balancing` is decided before `balancing-strategy` | An override replaces one config value, it does not reorder the routing paths. A client that wants plain round-robin on a label-balanced chain sends both fields. |
| 7 | Nothing is rejected: an unknown enum number, `label_balancing: true`, `cache: true` are treated as "not set" | A newer client keeps working against an older instance; a no-op is not an error. |
| 8 | `label_balancing: false` switches off the whole `label-balancing` config for the request: group order, `pass-on-error` and `include-default` | The same rule a routing header and an `upstream_selector` already follow. The announced head is aggregated over every upstream of the chain, the ones `include-default: false` keeps out of routing included, so the request must be able to reach them. (Builder-side call.) |
| 9 | The overrides are a value of the execution flow, set by the `NativeCall` handler; not a context value and not a request selector | They are per request message, and a `NativeCall` builds one flow per message. They do not filter upstreams, so they are not selectors and never enter cache or subscription keys. |

## Design

### 1. API (`drpcorg/public`, `proto/blockchain.proto`)

```proto
message NativeCallRequest {
    ChainRef chain = 1;
    repeated NativeCallItem items = 2;
    Selector selector = 3;
    int32 quorum = 4;
    AvailabilityEnum min_availability = 5;
    uint32 chunk_size = 6; // in bytes
    bool sorted = 7;
    // replaces config-driven routing decisions for the items of this request;
    // a field that is not set leaves the configured value in place
    ConfigOverrides config_overrides = 8;
}

message ConfigOverrides {
    BalancingStrategy balancing_strategy = 1;
    // only false has an effect: the request is not routed by label-balancing
    optional bool label_balancing = 2;
    DispatchOverrides dispatch = 3;
    // only false has an effect: the response cache is neither read nor written
    optional bool cache = 4;
}

enum BalancingStrategy {
    BALANCING_STRATEGY_UNSPECIFIED = 0; // as configured
    BALANCING_STRATEGY_BASE = 1;
    BALANCING_STRATEGY_RATING = 2;
}

message DispatchOverrides {
    optional bool broadcast = 1;
    optional bool maximum_value = 2;
    optional bool not_null = 3;
}
```

The generated code in `pkg/dshackle` is regenerated with `make dshackle-proto-gen`.

### 2. Meaning of each field

| Field | Value | Effect on the request's items |
|-------|-------|-------------------------------|
| `balancing_strategy` | `BASE` | round-robin over the chain's upstreams, as `balancing-strategy: base` |
| | `RATING` | rating order, as `balancing-strategy: rating` |
| | unspecified, or a number this build does not know | as configured |
| `label_balancing` | `false` | the label groups are not walked; the balancing strategy (overridden or configured) orders all upstreams |
| | `true`, or not set | as configured |
| `dispatch.broadcast`, `dispatch.maximum_value`, `dispatch.not_null` | `true` / `false` | the policy is on / off for methods whose spec declares it, whatever `chain-defaults.<chain>.dispatch` and `mode` say |
| | not set | as configured |
| `cache` | `false` | no cache read, no cache store |
| | `true`, or not set | as configured |

Consequences worth stating:

- With `label_balancing: false` a sort selector (a height selector with a block tag) orders all
  upstreams of the chain, not the members of one group. This is what makes a `latest` request
  land on the upstream whose head was announced.
- `balancing_strategy` alone has no effect on a chain with `label-balancing`: the groups are
  still walked, in rating order inside each. This mirrors the config, where `label-balancing`
  keeps priority over `balancing-strategy`.
- `label_balancing: false` sends requests to upstreams the operator placed in a later group as
  often as the strategy picks them. It also widens the candidate set on a chain with
  `include-default: false`: upstreams carrying none of the `order` labels, which that setting
  excludes from routing, serve the request too.
- On a chain with `pass-on-error: true` a fan-out dispatch reaches one upstream per group,
  because every further pick moves to the next group. Forcing `dispatch.broadcast` or
  `dispatch.maximum_value` on does not change that; together with `label_balancing: false` the
  fan-out reaches every upstream.
- `RATING` works on a chain configured with `base`: ratings are computed for every chain
  regardless of the configured strategy.
- Forcing a dispatch policy on has an effect only for methods whose spec declares that policy;
  for any other method the field is irrelevant.
- Selectors keep filtering as before. A request pinned with an `upstream_selector` already skips
  `label-balancing`; overrides add nothing to it but still apply (strategy, dispatch, cache).

### 3. The flow (`internal/upstreams/flow`)

A new value type owned by the flow package:

```go
// ConfigOverrides replaces, for the requests of one execution flow, routing
// decisions the config would otherwise make. The zero value overrides nothing.
type ConfigOverrides struct {
    BalancingStrategy  config.BalancingStrategy // "" = as configured
    SkipLabelBalancing bool
    SkipCache          bool
    Broadcast          *bool // nil = as configured
    MaximumValue       *bool
    NotNull            *bool
}
```

`GenericExecutionFlow` keeps one and exposes a setter in the style of `AddHooks`, called before
`Execute`:

```go
func (e *GenericExecutionFlow) WithConfigOverrides(overrides ConfigOverrides) *GenericExecutionFlow
```

The constructor and its other two callers (the shared ingress handler, `NativeSubscribe`) are
not touched; their flows hold the zero value.

The four places in `execution_flow.go` that read the config consult the overrides first:

| Place | Today | With overrides |
|-------|-------|----------------|
| `createStrategy`, label-balancing check | `LabelBalancingFor(chain) != nil && !hasClientRoutingSelector(...)` | additionally `&& !overrides.SkipLabelBalancing` |
| `createStrategy`, strategy switch | `BalancingStrategyFor(chain)` | the override when it is not empty, otherwise the configured value |
| `dispatchEnabled` | `GetDispatchOptions(chain)` per policy | the override pointer of that policy when it is not nil, otherwise the configured value |
| `createRequestProcessor`, the three `NewCacheRequestProcessor(...)` wraps (not-null dispatch, dispatch-disabled unary, plain unary) | always wrapped | with `SkipCache` the delegate is used unwrapped |

Everything else in `createStrategy` and `createRequestProcessor` is unchanged and keeps its
priority: the subscribe branch, the quorum rejections and the quorum strategy, sticky create and
send, local methods, the integrity processor (which is not cache-wrapped today either).

### 4. The handler (`internal/server/emerald`)

`NativeCall` maps `request.GetConfigOverrides()` to `flow.ConfigOverrides` and sets it on the
flow it builds. The mapping is a private function of the emerald package with its own test:

- a nil message gives the zero value;
- `BASE` -> `config.BaseBalancingStrategy`, `RATING` -> `config.RatingBalancingStrategy`, anything
  else -> empty;
- `label_balancing` present and `false` -> `SkipLabelBalancing`; the same for `cache` and
  `SkipCache`;
- each present dispatch field -> a pointer to its value.

Request building, selectors, signing and reply rendering are untouched. `NativeSubscribe` does
not read the field (its request message does not have it).

## Behaviour by request path

| Path | With overrides |
|------|----------------|
| Plain unary method | Strategy, label groups and cache follow the overrides; retries and hedges select through the same strategy. |
| Method with a dispatch policy | Fans out, walks until not-null, or runs as a plain unary request, per the override of its policy. The fan-out picks upstreams through the same strategy, so `label_balancing` and `balancing_strategy` shape its candidate order too. |
| Not-null dispatch | Cache-wrapped unless `cache: false`. |
| Cache hit | Does not happen with `cache: false`; otherwise unchanged (reply carries `NoUpstream`). |
| Integrity-enforced method | Unchanged; the integrity setting is not overridable. Its inner request uses the overridden strategy. |
| Sticky create / send, local methods | Unchanged. Sticky send keeps its upstream matcher on top of whichever strategy applies. |
| Quorum | Unchanged; quorum requests already skip the cache and use their own strategy. |
| gRPC and REST items | The same as JSON-RPC items: the overrides act on the flow, not on the item kind. |
| Several items | All items of the request share the overrides. |

## Errors

Nothing new. No override value fails a request. A request whose overrides leave no usable
upstream fails through the existing selection errors.

## Documentation

- `docs/nodecore/12-grpc-server.md`: a "Config overrides" section with the field table of §2,
  the precedence note, the fallback-group consequence and the older-build note; a link to it
  from the `NativeCall` entry.
- `docs/nodecore/05-upstream-config.md`: one sentence each under `label-balancing`,
  `balancing-strategy` and `chain-defaults.<chain>.dispatch` saying a `NativeCall` request can
  override the setting for itself, linking to that section.
- `docs/nodecore/04-cache.md`: the same sentence for the cache.

## Testing

- **Mapping** (`emerald`): nil message; each field alone; `true` for `label_balancing` and
  `cache` is a no-op; an unknown enum number is "not set"; dispatch fields set to `false` are
  kept as `false`, not dropped.
- **`createStrategy`** (`execution_flow_strategy_test.go`): on a label-balancing chain,
  `SkipLabelBalancing` gives the configured `rating`/`base` strategy; a strategy override alone
  keeps `LabelGroupStrategy`; `BASE` on a `rating` chain and `RATING` on a `base` chain; both
  fields together; subscribe, quorum and sticky branches unchanged.
- **`createRequestProcessor`** (`execution_flow_dispatch_test.go`): each policy forced on where
  the config has it off, and forced off where strict mode has it on; `SkipCache` leaves the
  not-null, dispatch-disabled and plain unary processors unwrapped; without overrides the
  existing assertions hold.
- **Ordering** (`flow`): on a label-balancing chain with the fresher head in the second group, a
  request with a latest-tag sort is served by the first group without the override and by the
  fresher upstream with `SkipLabelBalancing`.
- **Handler** (`grpc_blockchain_test.go`): a `NativeCall` with `config_overrides` reaches the
  flow (one case is enough, e.g. `cache: false` is not answered from a primed cache); a request
  without the field behaves as before.
- **e2e** (`test/e2e/grpc`, next to `head_consistency_e2e_test.go`): two nodes on a
  label-balanced chain, the node of the second group mined ahead; a `latest` request with the
  latest-tag height selector returns the first group's block without overrides and the announced
  head with `label_balancing: false`. The harness `NativeCall` helper gains a field for the
  overrides. (Builder-side call: one case, the motivating one; the other fields are covered by
  the unit tests.)

## Left to the builder

- Names of private helpers and of the mapping function; which emerald file holds it.
- Whether the three cache wraps go through one small private helper.
- The exact wording of the docs sections.
- How the handler-level test primes its cache or its upstream heads.
