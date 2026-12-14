# gRPC API

In addition to the HTTP JSON-RPC entrypoint described in the other docs, nodecore exposes a **general-purpose gRPC API** that external clients can use to query upstream / chain state and to execute RPC calls through the same upstream-selection, scoring, retry, and hedging machinery as the HTTP path. The gRPC surface is compatible with the [emerald-grpc / dshackle](https://github.com/drpcorg/emerald-grpc) protocol, so existing dshackle clients work against nodecore.

This API is intended for external consumption - dashboards, automation, multi-chain wallets, or any service that wants a typed, streaming view of the nodes that nodecore is fronting. It is not a control plane.

> Looking for **native gRPC chain traffic** (calling a chain's own gRPC API, e.g. Sui's `sui.rpc.v2`, through nodecore)? That is a separate server on `server.grpc-ingress-port` — see [gRPC chain ingress](14-grpc-ingress.md).

## Enabling

The gRPC server is off unless `server.grpc-port` is set. Optionally enable signed-session authentication via `server.grpc-auth`:

```yaml
server:
  port: 9090
  grpc-port: 9091
  tls:
    enabled: true
    certificate: /path/to/cert.pem
    key: /path/to/key.pem
  grpc-auth:
    enabled: true
    public-key-owner: drpc
    provider-private-key-path: /path/to/provider.key
    external-public-key-path: /path/to/external.pub
    session-ttl: 24h
```

When `server.tls.enabled: true`, the gRPC server shares the same certificate and listens with TLS. The gRPC port is independent of the HTTP port, the Prometheus port, and the pprof port - all four must be distinct (or zero / unset).

For the field semantics, see [Server config](02-server-config.md).

## Services and RPCs

The protocol definitions (`proto/`) and the generated Go stubs (`pkg/dshackle`) live in the [`drpcorg/public`](https://github.com/drpcorg/public) module; nodecore imports `github.com/drpcorg/public/pkg/dshackle`. To change the protocol, PR against that repo, release it, and bump the dependency here.

### `BlockchainService`

The main service. Exposes the following RPCs:

- **`SubscribeChainStatus(SubscribeChainStatusRequest) → stream ChainStatusEvent`**

  Server-streaming RPC. Emits an event whenever the state of any tracked chain changes (head moves, finality moves, an upstream becomes available / unavailable / syncing, labels change). On stream open, nodecore replays the current state for every chain it knows about so a fresh subscriber receives a complete snapshot before live updates begin.

  Use this to drive a real-time view of which upstreams are healthy, what block heights they are at, and which capability labels they carry.

- **`SubscribeUpstreamStatus(SubscribeUpstreamStatusRequest) → stream SubscribeUpstreamStatusResponse`**

  Server-streaming RPC. The same information as `SubscribeChainStatus`, but for every upstream on its own instead of merged per chain: each response describes one upstream of one chain and names it with `upstream_key`. See [Upstream status stream](#upstream-status-stream).

- **`Describe(DescribeRequest) → DescribeResponse`**

  Unary RPC. Returns the nodecore build version and one entry per served chain that has a `ChainRef`: its availability, current height, the methods available through `NativeCall`, the subscriptions available through `NativeSubscribe`, and the labels of its upstreams.

  A chain is listed once one of its upstreams has reported state; its height is `0` until the first head arrives. Chains come back ordered by their `chain` (`ChainRef`) value, methods and subscriptions alphabetically. `status.quorum`, `capabilities`, `excludedMethods`, `current_lower_block` and `current_lower_slot` are not filled.

  This is a point-in-time read. To follow state as it changes, use `SubscribeChainStatus`.

- **`NativeCall(NativeCallRequest) → stream NativeCallReplyItem`**

  Server-streaming RPC. Executes one or more JSON-RPC calls against a configured chain. The call goes through nodecore's full execution flow - rating-based upstream selection, cache check, retries, hedging, integrity checks - just as if it had arrived over HTTP. Multiple items in one request are returned as separate stream items so a client can read partial results as they complete.

  A request can be bound to one upstream with the `upstream_selector`, see [Upstream selector](#upstream-selector). It can also replace some of the configured routing settings for its own items, see [Config overrides](#config-overrides).

- **`NativeSubscribe(NativeSubscribeRequest) → stream NativeSubscribeReplyItem`**

  Server-streaming RPC. Opens a subscription on the target chain. Two transports are served, chosen by the chain's [method spec](11-method-specs.md):

  - **JSON-RPC subscriptions** (`newHeads`, `logs` on EVM; `slotSubscribe`, `accountSubscribe` on Solana; `header.Subscribe`, `blob.Subscribe` on Celestia; any native sub method). `payload` is the JSON params. The subscription is fulfilled through nodecore's shared-subscription engine, so multiple clients asking for the same subscription are coalesced onto a single upstream WebSocket. Each event is a reply item whose `payload` is the bare event result: for Celestia that is the value of the node's `xrpc.ch.val` notification (an `ExtendedHeader` for `header.Subscribe`, a `{Blobs, Height, Header}` object per height for `blob.Subscribe`), without channel id or envelope; the client speaks the go-jsonrpc channel dialect to its own consumers if it needs to. A failure ends the stream with a gRPC status, including the node closing the channel (`xrpc.ch.close`).
  - **gRPC server streams** (methods whose spec declares `grpc.call-type: server-stream-subscription` or `server-stream-finite`, e.g. Sui `/sui.rpc.v2.SubscriptionService/SubscribeCheckpoints`, `/sui.rpc.v2.LedgerService/ListCheckpoints`). `method` is the full gRPC method name, `payload` the serialized request message (no wire-frame prefix; an empty payload is a valid empty message), and `grpc_data.metadata` optional call metadata forwarded to the upstream (nodecore's own credential headers are dropped). Streams are not shared: each request opens its own upstream stream. Reply items carry `grpc_data` only when it has something to say (a plain data item has none):

    | field | when | meaning |
    |---|---|---|
    | `payload` | data item | one upstream message, verbatim |
    | `grpc_data.metadata` | the first item | the upstream's initial metadata |
    | `grpc_data.trailers` | the final item | the upstream's trailers |
    | `grpc_data.final` | the final item | the upstream stream ended; `payload` is absent |
    | `grpc_data.status` | the final item | serialized `google.rpc.Status` (decode with `status.FromProto`); empty on a clean end, otherwise the upstream's status verbatim (typed details included) or nodecore's own failure on a canonical code (`UNAVAILABLE` when the node closed a live subscription without a status, or when the client fell too far behind and was dropped; the message tells which) |

    After the final item the NativeSubscribe stream closes with `OK`. Only failures before dispatch (unknown chain, a method the chain does not advertise, a nonce without a signing key) end the stream with a non-OK status. Client rules, in order: skip heartbeats; if `grpc_data.final` is set, take the trailers, decode `status` if non-empty, the stream is done; otherwise deliver `payload`, taking `grpc_data.metadata` from it if present.

  Periodic `heartbeat: true` items are emitted (default every 30 seconds) so idle subscriptions don't look dead; they carry nothing else.

### `AuthService`

Used only when `server.grpc-auth.enabled: true`. The handshake is a single RPC that exchanges a signed JWT for a session ID:

1. The client constructs a JWT containing a `version: V1` claim and an `iat` (issued-at) timestamp, signs it with the *external* private key (whose public counterpart lives at `external-public-key-path` on the server side), and presents it.
2. nodecore verifies the signature with `external-public-key-path` and, on success, returns a session ID signed in turn with `provider-private-key-path`.
3. The client includes the session ID in the `sessionid` gRPC metadata header on every subsequent `BlockchainService` call.
4. Sessions auto-extend on every successful use, up to `session-ttl` of inactivity. Stale sessions are evicted.

This is the same handshake shape that the DRPC platform uses against its provider fleet. When `grpc-auth.enabled: false`, no session is required and all `BlockchainService` RPCs are open.

## Upstream status stream

`SubscribeUpstreamStatus` lets a client that does its own balancing see every upstream behind a nodecore separately. The response has the fields of `SubscribeChainStatusResponse` (`chain_description`, `build_info`, `full_response`) plus `upstream_key`, which names the upstream and is set on every response.

### Upstream key

The key is the upstream's `id` from the config, a `-`, and 12 hex characters, for example `upstream-2334-9f3c21ab7d10`. The 12 characters are a hash of what says where the upstream's traffic goes:

| part of the upstream config | changes the key |
|---|---|
| `chain` (an alias of the same chain gives the same key) | yes |
| the `type` and `url` of every connector, in any order | yes |
| connector `headers`, `ca`, `settings` | no |
| `labels`, `group-labels`, `methods`, `lower-bounds` | no |
| `failsafe-config`, rate limits, `head-connector`, `head-mode`, `poll-interval`, `options` | no |

What follows from that:

- **The key depends on the config alone.** It is the same after a restart, after a config reload that did not touch the upstream, and on two nodecore instances with the same config. A client can keep what it learned about an upstream across all of these.
- **The key changes only when the `id` points somewhere else.** Then the old key is reported unavailable and the upstream is announced under the new key.
- **A credential in a connector URL is part of the URL**, so replacing it changes the key. A credential in `headers` does not.
- A client should treat the key as one opaque value: store it as received and send it back unchanged in the [upstream selector](#upstream-selector). The hash has a fixed length, so if the `id` is needed it is the key without its last 13 characters.

### Responses

A response is one of four kinds:

| kind | content | when |
|---|---|---|
| full | `full_response = true`, `build_info`, and all seven events: status, supported methods, lower bounds, head, finalization blocks, supported subscriptions, node labels | the first time the stream reports this upstream instance |
| delta | only the events that changed | any later change |
| resync | all events except the head | once a minute, for every reported upstream |
| unavailable | one status event, unavailable | the upstream was removed; sent once |

Details a client relies on:

- **The first response waits for a head.** An upstream is reported once it has a head, as a chain is in `SubscribeChainStatus`.
- **One response may carry several events.** A delta can hold the head together with other events. A client must apply every event of a response.
- **The resync repairs lost updates.** It repeats the whole upstream without its head. The head is added only when it differs from the last head the stream sent for that upstream, so an unchanged head is never sent twice.
- **A removed upstream is reported unavailable once** and then no longer mentioned.
- **A replaced upstream arrives as a full response.** A config reload that changes an upstream replaces it. If its key did not change, the full response comes under the same key; when the replacement has no head yet, the key is reported unavailable first and the full response follows with the head. If its key changed, the old key is reported unavailable and the full response comes under the new key, in that order.
- **Status** is the upstream's own status, including the verdict of the head-lag check.
- **Labels** are sent as a single node with quorum 1.
- A chain without a `ChainRef` is not reported.

### Throttling

`min_interval_ms` in the request is the minimum time between two responses that carry the state of the same upstream: its status, supported methods, lower bounds, finalization blocks, supported subscriptions or node labels. `0` (the default) sends every change at once. With a positive value:

- a state update about an upstream that was quiet for at least the interval goes out immediately, so the first response about an upstream is never delayed;
- state updates that follow within the interval are held and merged into one response, the latest value of each event winning;
- the interval counts from when the previous response with that upstream's state was sent.

The throttle is per upstream: a busy upstream does not delay a quiet one.

**The head is not throttled.** A new head goes out as soon as nodecore has it, whatever the interval:

- while state is held, the head goes out alone and the state follows when its interval is over. A client can therefore receive a head before a status change that happened at the same moment;
- a response that carries only a head does not count for the interval;
- when nothing holds the state back, a head and state that are pending together share one response;
- the resync follows the same rule: a head it carries is sent at once, the rest of it when the interval is over.

With a positive `min_interval_ms` the rate of responses about an upstream is therefore bounded by its head rate, not by the interval.

The interval does not carry over a removal. Once an upstream has been reported unavailable because it was removed, the stream keeps nothing about it, so an upstream that comes back under the same key is announced again and its full response goes out at once, however recently the unavailable status was sent.

## Upstream selector

`Selector` has the member `upstream_selector` with one field, `upstream_key`. It admits exactly one upstream, the one a `SubscribeUpstreamStatus` response named with that [key](#upstream-key). The key is compared as a whole; a selector with an empty key is rejected.

For a `NativeCall` or `NativeSubscribe` request that carries it:

- only that upstream serves the request. Retries, hedging, dispatch fan-out and integrity re-checks have no other upstream to go to, and the upstream's own error is the response;
- if the upstream cannot serve - it is unavailable, does not support the method, was removed, or its key changed - the request fails with `no available upstreams`;
- an upstream that was replaced by a config reload but kept its key still serves the request;
- the request is not routed by `label-balancing`; the chain's `balancing-strategy` applies to the one admitted upstream;
- the response cache is used as for any other request: the selector decides which upstream may answer, not what the answer is;
- the locally built pending-transaction subscriptions (`newPendingTransactions`, `drpc_pendingTransactions`) do not apply upstream restrictions, this one included.

The selector combines with the other selectors like any of them.

## Config overrides

How a request is routed is normally decided by the instance's config. A `NativeCall` request can state, setting by setting, the value it wants used for its own items instead. It does so in `NativeCallRequest.config_overrides`; a field the request leaves out keeps the configured value, and a request without `config_overrides` is routed exactly as configured. The overrides apply to every item of the request.

```proto
message ConfigOverrides {
    BalancingStrategy balancing_strategy = 1;
    optional bool label_balancing = 2;
    DispatchOverrides dispatch = 3;
    optional bool cache = 4;
    FailsafeOverrides failsafe = 5;
}

message DispatchOverrides {
    optional bool broadcast = 1;
    optional bool maximum_value = 2;
    optional bool not_null = 3;
}

message FailsafeOverrides {
    optional bool retry = 1;
    optional bool hedge = 2;
    optional bool upstream_retry = 3;
}
```

| Field | Value | Effect on the request's items |
|---|---|---|
| `balancing_strategy` | `BALANCING_STRATEGY_BASE` | round-robin over the chain's upstreams, as [`balancing-strategy: base`](05-upstream-config.md#balancing-strategy) |
| | `BALANCING_STRATEGY_RATING` | rating order, as `balancing-strategy: rating` |
| | not set, or a value this build does not know | as configured |
| `label_balancing` | `false` | [`label-balancing`](05-upstream-config.md#label-balancing) is switched off: the group order, `pass-on-error` and `include-default` are skipped and the balancing strategy orders all upstreams of the chain |
| | `true`, or not set | as configured |
| `dispatch.broadcast`, `dispatch.maximum_value`, `dispatch.not_null` | `true` / `false` | the [dispatch policy](05-upstream-config.md#chain-defaults) is on / off, whatever `chain-defaults.<chain>.dispatch` and `mode` say |
| | not set | as configured |
| `cache` | `false` | the [response cache](04-cache.md) is neither read nor written |
| | `true`, or not set | as configured |
| `failsafe.retry` | `false` | the `retry` of [`upstream-config.failsafe-config`](05-upstream-config.md#failsafe-config) is not applied: the answer of the first selected upstream is returned, a retryable error included |
| | `true`, or not set | as configured |
| `failsafe.hedge` | `false` | the `hedge` of `upstream-config.failsafe-config` is not applied: a slow request is not duplicated |
| | `true`, or not set | as configured |
| `failsafe.upstream_retry` | `false` | the `retry` of an upstream's own [`failsafe-config`](05-upstream-config.md#upstreams) is not applied on any upstream: each send made for the request happens once |
| | `true`, or not set | as configured |

No value is rejected: one that has no effect is ignored.

Things to know:

- **`balancing_strategy` alone has no effect on a chain with `label-balancing`.** The groups are still walked, in rating order inside each, as in the config, where `label-balancing` keeps priority over `balancing-strategy`. To have the strategy order all upstreams, send `label_balancing: false` as well.
- **`label_balancing: false` reaches every upstream of the chain.** Upstreams of a later group serve the request as often as the strategy picks them, and so do the upstreams that `include-default: false` keeps out of routing. With it, a request that asks for the freshest head (a height selector with a block tag) is ordered by head across the whole chain, not inside one group.
- **A dispatch field matters only for methods whose spec declares that policy.** `dispatch.broadcast: true` does not make any other method fan out.
- **A forced fan-out goes to the upstreams the routing yields.** On a chain with `label-balancing` and `pass-on-error: true` that is one upstream per group; together with `label_balancing: false` it is every upstream.
- **The three `failsafe` switches are independent.** `failsafe.retry: false` with the hedge left on still duplicates a slow request to another upstream; each copy then makes one selection and is not retried.
- **A `failsafe` switch for a policy the config does not have changes nothing.** The request runs as it would have anyway.
- **`failsafe.retry: false` on a chain with `label-balancing` makes one selection.** Moving to the next upstream or to the next group after an error is done by the retry, so `pass-on-error` and the fall-through inside a group do not happen: the error of the first selected upstream is the answer. A group that has no available upstream at selection time is still skipped.
- **Methods served by a dispatch policy follow only `failsafe.upstream_retry`.** A broadcast, a maximum-value or a not-null request does not go through the retry and the hedge of `upstream-config.failsafe-config`, so `failsafe.retry` and `failsafe.hedge` do not change it. The fan-out and the not-null walk over upstreams are switched by `dispatch`.
- **Selectors keep filtering as before.** An upstream a selector of the request rejects does not serve it, whatever the overrides say.
- **`NativeSubscribe` has no overrides.**
- **An instance built before a field of `config_overrides` existed ignores that field** and serves the request by its config; nothing in the reply tells the two apart. `Describe` returns the build version.

## Response signing

When `grpc-auth.enabled: true` **and** `provider-private-key-path` is set, nodecore can sign the responses it returns. Signing is opt-in per request: set a non-zero `nonce` on a `NativeCallItem` or on a `NativeSubscribeRequest`, and the reply carries a `NativeCallReplySignature` with the signature, the `key_id`, the originating `upstream_id`, and the nonce you sent.

The signed message is `DSHACKLESIG/<nonce>/<upstream-id>/<hex(sha256(result))>`, signed RSA PKCS#1 v1.5 over SHA-256 — the same scheme dshackle uses, so an existing verifier works unchanged. `key_id` is the first 8 bytes of `sha256` over the X.509 SubjectPublicKeyInfo of the signing public key, read big-endian.

Three behaviours are worth knowing:

- **Streamed replies are not signed.** A reply that arrives as a stream carries no signature, matching dshackle. Note that `chunk_size` requests streaming but does not guarantee it — a response served from cache or by a non-streaming connector still comes back buffered, and is signed. Combine `nonce` with `chunk_size` and whether you get a signature depends on where the response came from, so a client that needs a signature should leave `chunk_size` unset.
- **A nonce with no signing key is an error, not an unsigned reply.** The request is rejected before it is dispatched — a `NativeCall` item fails without an upstream call, and a `NativeSubscribe` fails before the upstream subscription is established — rather than returning a silently unsigned result.
- **Errors are never signed**, and neither are subscription heartbeats nor the `final` item of a gRPC stream. Data items of a gRPC stream are signed over `payload` like any other event.

Upstreams on a signing-capable instance advertise the [`secure-signed`](05-upstream-config.md#fields) label, so clients can find them with a label selector.

Likewise, every upstream configured with a `grpc` or `grpc-additional` connector advertises the [`has_grpc`](05-upstream-config.md#fields) label, so a client that needs a gRPC method served can select such upstreams the same way.

## Minimal client snippet (Go)

```go
package main

import (
    "context"
    "log"

    "github.com/drpcorg/nodecore/pkg/dshackle"
    "google.golang.org/grpc"
    "google.golang.org/grpc/credentials/insecure"
)

func main() {
    conn, err := grpc.Dial("localhost:9091", grpc.WithTransportCredentials(insecure.NewCredentials()))
    if err != nil {
        log.Fatal(err)
    }
    defer conn.Close()

    client := dshackle.NewBlockchainClient(conn)
    stream, err := client.SubscribeChainStatus(context.Background(), &dshackle.SubscribeChainStatusRequest{})
    if err != nil {
        log.Fatal(err)
    }

    for {
        event, err := stream.Recv()
        if err != nil {
            log.Fatal(err)
        }
        log.Printf("chain status: %+v", event)
    }
}
```

For a TLS or authenticated setup, swap `insecure.NewCredentials()` for proper credentials and add the `sessionid` to the outgoing metadata after completing the `AuthService` handshake.

## Observability

The gRPC API does not have a dedicated set of Prometheus metrics today; calls made through `NativeCall` and `NativeSubscribe` flow through the same request pipeline as HTTP calls, so they show up under the existing `nodecore_request_*` and `nodecore_upstream_*` metrics (see [Prometheus metrics](08-prometheus-metrics.md)).
