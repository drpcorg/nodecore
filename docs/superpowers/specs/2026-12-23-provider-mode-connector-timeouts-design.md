# Provider mode: no request timeout in the HTTP and gRPC connectors

**Date:** 2026-12-23
**Branch:** `no_timeout`
**Status:** approved 2026-12-23; revised twice the same day on the user's decisions: the mode is applied as plain values at defaulting, and the HTTP wait for response headers is left as it was

## Problem

The HTTP and gRPC connectors end an upstream request themselves after 60 seconds:

| Connector | Limit | Where | Configurable |
|---|---|---|---|
| HTTP | whole exchange (connect, headers, body), 60s | `http.Client.Timeout`, `internal/upstreams/connectors/http_connector.go` | yes, `settings.http.response-timeout` |
| HTTP | wait for the response headers, 60s | `ResponseHeaderTimeout`, `pkg/utils/http.go` | no |
| gRPC | one unary call, 60s | `grpcRequestTimeout`, `internal/upstreams/connectors/grpc_connector.go` | no |

Some requests legitimately run longer. Beacon-chain requests can take 100 seconds and more, and
that is fine for the caller that asked for them.

When the instance sits behind a caller that sets the deadline of every call itself, these limits
are a second, lower deadline that the caller does not control. The operator of the instance can
raise `response-timeout`, but:

- that leaves the decision with every operator's config file, while it belongs to the caller;
- the gRPC cap has no setting at all.

The 60s wait for response headers is listed for completeness. It stays as it is in every mode
(see Key decisions).

## Goals

1. One config value starts an instance whose HTTP and gRPC connectors put no response timeout of
   their own on an upstream request. The caller's deadline is then what ends a slow response.
2. That covers the response timeout of both connectors: the whole HTTP exchange and the gRPC
   unary call.
3. `default` and `strict` behave exactly as today, unless the new gRPC setting is used.
4. Internal requests (probes, validators, detectors, head and block fetches) stay bounded.
5. The gRPC connector's unary cap becomes a per-connector setting, as the HTTP one already is, so
   an operator can set it in any mode.

## Non-goals

- The WebSocket connector. Its 1-minute per-request limit (`rpcTimeout` in
  `internal/upstreams/ws/ws_processor.go`) stays in every mode.
- No per-request control of the timeout (nothing in `config_overrides`, nothing in the specs).
- The timeouts of the client-facing servers (`ReadTimeout`, `WriteTimeout`, `IdleTimeout` of the
  HTTP server) are not touched.
- The HTTP wait for response headers. The transport's 60s stays in every mode, `provider`
  included.
- Connection-level timeouts are not request limits and stay in every mode: dial, TLS handshake,
  `Expect: 100-continue`, idle connections, HTTP/2 pings, gRPC keepalive and connect backoff.

## Anti-goals

- Changing what an instance in `strict` mode does. `strict` is used by deployments that have no
  deadline-setting caller in front of them; they must keep their 60 seconds.

## Constraints

- `upstream-config.mode` is not reloadable (`internal/config/reload.go`: a reload defaults the
  upstreams under the running mode, and a changed mode is reported as a restart-only change).
  The new mode follows the same rule; nothing is added to the reload.
- A reload decides whether to rebuild an upstream with `reflect.DeepEqual` on its
  `*config.Upstream` (`upstream_supervisor.go`), which compares every field. Whatever defaulting
  writes into the upstream config must be the same on both sides for an unchanged upstream. It
  is, because both sides are defaulted under the same running mode.
- `utils.DefaultHttpTransport()` is shared with the drpc integration client
  (`internal/integration/drpc/drpc_http.go`). That client must keep its header timeout, so the
  function itself is not changed.
- `cmd/dshackle-convert` validates a marshalled and re-parsed copy of what it converts
  (`validateDocument`), so values written by defaulting never reach the file it writes.

## Approaches

Three ways to decide when the limit is off were considered.

1. **A `strict` default.** No limit in `strict`, 60s in `default`. One more mode-dependent
   default, and it reaches instances already running `mode: strict` without a config edit. It
   also removes the limit for every other `strict` deployment. Rejected for that reason.
2. **The caller's deadline replaces the default.** The connector applies its 60s only to a
   request whose context carries no deadline. No mode and no config edit. It makes the
   connector's behaviour depend on each request's context and needs per-request timers in the
   HTTP connector, where both limits are per client today. Not chosen.
3. **A `provider` mode.** `strict` plus no request limit in the two connectors. An instance gets
   it by setting the mode. **Chosen**: it is explicit, it touches nobody who does not ask for it,
   and the behaviour is the same for every request of the instance.

## Key decisions

- `provider` is `strict` in everything else. Every place that asks `IsStrict()` treats `provider`
  as strict; no default, validator or connector preference differs between the two.
- The gRPC connector gets its own setting, `settings.grpc.response-timeout`, the twin of the HTTP
  one: same key, same format, same `0s` meaning.
- A `response-timeout` written explicitly in a connector's `settings.http` or `settings.grpc`
  still applies in `provider` mode. Only the unset default changes, from 60s to none.
- **The mode is applied once, when the config is defaulted, as plain values.** A connector that
  sets no `response-timeout` gets one written into its own settings group: `60s` in `default` and
  `strict`, `0s` in `provider`. After that nothing asks the mode again, and there is no flag on
  the connector config. (The first version of this design carried a `NoRequestTimeouts` flag on
  the connector config; it was replaced by this.)
- **The HTTP wait for response headers is not touched.** The connector keeps the transport's 60s
  in every mode, and the mode and the config drive `response-timeout` only. Two other variants
  were tried and dropped: switching the header limit off in `provider` mode, and removing it in
  every mode. The price is stated under Accepted consequences.
- `cmd/dshackle-convert` writes `provider` instead of `strict`.

## Design

### 1. The mode (`internal/config`)

- New constant `ProviderMode UpstreamMode = "provider"`.
- `UpstreamMode.Validate` accepts it.
- `UpstreamMode.IsStrict()` is true for `strict` and `provider`.
- New `UpstreamMode.IsProvider()`, true for `provider` only.
- `sortConnectorsFunc` is a map keyed by mode and has no entry for an unknown one:
  `GetBestConnector` then returns `UnknownType` and the upstream gets no head connector. It needs
  a `ProviderMode` entry with `mostCapableConnector`.
- The other mode checks need no change: they go through `IsStrict()`, or compare with
  `DefaultMode` (`getDefaultPollInterval`, `upstream_factory.go`).

### 2. The gRPC setting (`internal/config`)

`GrpcConnectorSettings` gets `ResponseTimeout *time.Duration` with the yaml key
`response-timeout`, next to `max-response-size`:

```yaml
connectors:
  - type: grpc
    url: grpc://node:9090
    settings:
      grpc:
        response-timeout: 120s
```

- It caps one unary call of that connector. It does not apply to server streams, which live as
  long as the client's call.
- `0s` means no cap. Unset means the mode's default (section 3).
- A negative value is rejected at config load, like the HTTP one. `GrpcConnectorSettings.validate`
  returns early today when `max-response-size` is empty; the new check must run in that case too.
- Like the rest of `settings.grpc`, it is valid on `grpc` and `grpc-additional` connectors only;
  `ConnectorSettings.validate` already rejects the group elsewhere.
- Connector settings are part of the upstream config, so a reload that changes the value rebuilds
  the upstream like any other connector change. Nothing is added for it.

### 3. The default `response-timeout` (`internal/config`)

`Upstream.setDefaults(defaults, upstreamMode)` fills the `response-timeout` of every connector
that has none:

| Connector type | Where the value is written | `default` / `strict` | `provider` |
|---|---|---|---|
| `json-rpc`, `tendermint`, `rest`, `rest-indexer`, `rest-additional` | `Settings.Http.ResponseTimeout` | `60s` | `0s` |
| `grpc`, `grpc-additional` | `Settings.Grpc.ResponseTimeout` | `60s` | `0s` |
| `websocket`, or a type that is not known | nothing | | |

- `Settings` and the group are created when they are missing. Only the group of the connector's
  own transport is created or touched; a group of the other transport that the file set by
  mistake is left as it is, so validation still rejects it.
- An explicit value, `0s` included, is never replaced.
- This is the only place that knows which mode gives which value.

`ApiConnectorConfig.ResponseTimeout()` is the one accessor, for every connector. It replaces
`HttpResponseTimeout()`, which is removed; there is no gRPC-specific twin. It returns the value
of the `http` group when set, otherwise that of the `grpc` group when set, otherwise
`DefaultResponseTimeout`. The last case is a config built by hand that never went through
`setDefaults`, which then behaves like `default` mode, and a WebSocket connector, which has no
such setting and does not use the value.

`DefaultHttpResponseTimeout` is renamed `DefaultResponseTimeout`: it is the 60s default of both
transports.

### 4. The HTTP connector (`internal/upstreams/connectors/http_connector.go`)

`NewHttpConnector` changes in one line: `http.Client.Timeout` is `ResponseTimeout()` instead of
`HttpResponseTimeout()`. The transport is used as `utils.DefaultHttpTransport()` builds it,
header limit included.

With `response-timeout` at `0` an exchange ends when the node answers, when it has not started
answering within 60 seconds, when the request context ends, or when the connection is found
dead (dial timeout, HTTP/2 ping timeout).

### 5. The gRPC connector (`internal/upstreams/connectors/grpc_connector.go`)

`NewGrpcConnector` takes `requestTimeout` from the same `ResponseTimeout()` instead of the
`grpcRequestTimeout` constant, which is removed.

`SendRequest` wraps the caller's context in `context.WithTimeout` only when `requestTimeout > 0`.
With `0` the call runs on the caller's context as it is: a caller's deadline still travels to the
node as `grpc-timeout`, and a call without one carries none.

The error path does not change. A done caller context is still a total failure; a
`DEADLINE_EXCEEDED` that the node reports still goes through the status path.

Server streams (`Subscribe`) have never been capped and are not touched.

### 6. The converter (`cmd/dshackle-convert`)

`convert.go` writes `Mode: config.ProviderMode`. Its tests and `testdata/full/nodecore.yml` follow.

## Behaviour by caller

For a connector with no explicit `response-timeout`, HTTP or gRPC:

| Request | `default` / `strict` | `provider` |
|---|---|---|
| `NativeCall` or gRPC ingress call with deadline D | ends at min(D, 60s) | ends at D |
| The same without a deadline | 60s | no response timeout; the 60s header wait of an HTTP connector still applies, otherwise it ends when the client leaves |
| HTTP ingress request (carries no deadline) | 60s | no response timeout; the 60s header wait of an HTTP connector still applies, otherwise it ends when the client leaves |
| Internal request | its own `internal-timeout` | the same |

## Internal requests

With the connector's limit gone, an internal request is bounded only by its own context. All of
them were checked on 2026-12-23: 95 places outside the client request flow send a request through
a connector.

- 62 set `context.WithTimeout(ctx, internalTimeout)` in the same function, before the call, and
  pass that context on.
- 33 are helpers that use the context they are given. Each is reached only through a caller that
  sets `internal-timeout` first: a validator, a detector, a lower-bound detector, or one of the
  three block fetches (`blocks/head.go` `RpcHead.poll` and `SubscriptionHead.getLatestBlock`,
  `blocks/block_processor.go` `poll`), which are the only callers of `GetLatestBlock`,
  `GetFinalizedBlock` and `GetSafeBlock`.

That check stopped at the client request flow, and it was wrong to: `internal/upstreams/flow`
also sends requests of its own. Its one send function (`sendUnaryRequest`) has six callers. The
request processors run on the client's context. The local subscription sources do not: they run
on the subscription engine's context, which is only ever cancelled, and three fetches relied on
the connector's 60s.

- `logs_source.go`: `eth_getLogs` for a block, and `eth_getBlockByHash` for a gap in the block
  stream. A node that stalls in the middle of its answer would hold the source, and every
  subscriber sharing it, for good.
- `pending_tx_source.go`: the `eth_getTransactionByHash` broadcast. A lookup that no node
  finishes would hold one of the enrichment slots for good.

All three now set a timeout of their own, a fixed 60 seconds: the bound they had, in every
mode. As everywhere else, the code that makes the request creates the context: each attempt of
the two logs fetches gets `context.WithTimeout(ctx, logsRequestTimeout)`, and each call of the
broadcast gets `context.WithTimeout(bcastCtx, pendingTxRequestTimeout)`. The constants sit with
the other tunables of their source. `selectAndSend` and `sendUnaryRequest` are not changed.

With that, no internal request relies on the connector's 60s. The rule this leaves behind: **an
internal request must be sent with a context that has a timeout.** Nothing enforces it in code.

## Accepted consequences

- In `provider` mode a client request without a deadline has no response timeout. Over HTTP the
  60s wait for response headers still ends it when the node never starts answering.
- A node that starts answering and then stalls (over gRPC: also one that never answers) is no
  longer cut at 60s, so that request is not retried on another upstream after 60s. Hedging is
  unaffected. The request waits for the caller's deadline.
- When the caller's deadline ends such a request, it is recorded as `Cancelled`
  (`protocol.GetRespKindFromResponse`), which is not counted in the upstream's error statistics.
  Today the connector's own cut is a retryable upstream error and is counted. Noted here, not
  addressed; nobody has decided that it should be. One known exception, older than this change:
  the deadline also travels to the node, and when the node reports it a moment before the
  client's context does, the connector records a retryable upstream error. In `provider` mode
  more requests end by the caller's deadline, so this is met more often.
- A future internal request written without a timeout would hang for good in `provider` mode,
  where the 60s catches it in the other modes.
- In `provider` mode, as in every mode, an HTTP node that sends the first byte of its answer
  later than 60 seconds after the request is cut at 60 seconds. `provider` lifts the limit on
  how long the whole answer may take, not on how long the node may take to start it. gRPC has
  no such second limit.
- Every HTTP and gRPC connector has a `settings` block after the config is loaded, also when the
  file gave none.

## Documentation

`docs/nodecore/05-upstream-config.md`:

- the mode list and the `mode` section get `provider`: what it is (`strict` with no default
  `response-timeout` in the HTTP and gRPC connectors) and whom it is for, in general terms: an instance whose
  caller sets a deadline on every call and must be the one to decide how long a request may run;
- one sentence that `provider` uses the `strict` fallback for every mode-dependent default, rather
  than a third column or an edit at every "Mode-dependent default" line;
- `response-timeout`: the default is `60s` in `default` and `strict`, none in `provider`. The
  sentence saying it does not change the timeout for response headers stays, and the `provider`
  section says that the 60s wait for headers applies there too;
- the `grpc` group of the connector settings gets `response-timeout`, described like the HTTP one:
  what it caps, that streams are outside it, `0s`, the mode-dependent default;
- the `grpc` connector paragraph: unary calls are capped by `settings.grpc.response-timeout`
  instead of a fixed 60s;
- a short note of what an operator gives up: a response that has started and then stalls is not
  cut at 60s and retried, so a deadline-less client request can wait on it until the client
  leaves; over HTTP a node that never starts answering is still cut at 60s;
- the limit of the subscription sources' own requests, here and in `13-subscriptions.md`.

`docs/nodecore/16-dshackle-migration.md`: the converter writes `provider`; the places that say
`strict` about the converted config follow.

`docs/nodecore/13-subscriptions.md`: where a default is described as "on in `strict` mode", it is
on in `provider` too.

## Testing

- Config: `Validate` accepts `provider` and still rejects an unknown mode; `IsStrict` and
  `IsProvider` per mode; `GetBestConnector(ProviderMode)` picks what `StrictMode` picks; an
  upstream defaulted under `provider` gets the same option defaults as under `strict`.
- Config, the defaulting: for an HTTP connector, a gRPC connector and a WebSocket connector, in
  each mode, the value written and the group it is written into; an explicit value (including
  `0s`) is kept; a mismatched group set in the file is still rejected by validation.
- Config, `ResponseTimeout()`: reads either group, and falls back to 60s for a config that never
  went through `setDefaults`.
- Config, reload: on an instance started in `provider` mode an unchanged upstream compares equal
  to the running one.
- The existing tests of `HttpResponseTimeout()` (`internal/config/upstream_config_test.go`,
  `internal/config/connector_settings_test.go`,
  `internal/upstreams/connectors/http_response_timeout_test.go`) move to the new name.
- Config, the gRPC setting: a negative value is rejected with and without `max-response-size`;
  the group is still rejected on a non-gRPC connector.
- HTTP connector: the existing tests of the body budget, under the new accessor name, and one
  that `response-timeout` also ends a node that is slow to start answering.
- gRPC connector, against a test server that records the `grpc-timeout` it receives: with the cap
  a deadline-less call arrives with one; with `response-timeout` at `0` it arrives with none; a
  caller's deadline arrives in both; an explicit `response-timeout` arrives as that value.
- Converter: the output has `mode: provider` and passes the converter's own validation.
- Subscription sources: each of the three fetches reaches the connector with a deadline of 60
  seconds though the context it runs on has none.

## Left to the builder

- The exact wording and placement of the documentation changes.
