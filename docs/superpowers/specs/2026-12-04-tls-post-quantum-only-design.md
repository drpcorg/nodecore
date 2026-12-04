# TLS: opt-in hybrid post-quantum key exchange only — design

- **Date:** 2026-12-04 (implemented 2026-12-04)
- **Status:** Implemented — branch `fix/tls-hybrid-pq-key-exchange`
- **Area:** `internal/config` (`TlsConfig`, `ServerTLSConfig`), `internal/server/grpc_server` (`transportOptions`), `internal/server/http_server` (`EchoServer.Start`)

## 1. Problem

nodecore terminates TLS itself on three listeners that share `server.tls`: HTTP (`port`),
gRPC (`grpc-port`) and gRPC ingress (`grpc-ingress-port`). The gRPC listeners are built
with `credentials.NewServerTLSFromFile`, the HTTP one with `http.Server.ListenAndServeTLS`.
Neither sets a minimum version or a group list, so both use the defaults: TLS 1.2 and 1.3,
and every group Go supports.

Go 1.24+ puts `X25519MLKEM768` first, so a current client already gets the hybrid
post-quantum key exchange. Checked from outside against a deployed node:

```
openssl s_client                      -> TLSv1.3, X25519MLKEM768
openssl s_client -groups X25519:P-256 -> TLSv1.3, X25519
openssl s_client -tls1_2              -> TLSv1.2, ECDHE-RSA-AES128-GCM-SHA256
```

A client without ML-KEM is silently accepted on a classical group. Its traffic can be
recorded today and decrypted once a quantum computer breaks X25519 or P-256 ("harvest
now, decrypt later"). An operator who knows all of its clients support the hybrid group
has no way to refuse the fallback.

## 2. Goal

An operator can restrict every TLS listener to TLS 1.3 with `X25519MLKEM768` only:

```yaml
server:
  tls:
    enabled: true
    certificate: /path/cert.pem
    key: /path/key.pem
    post-quantum-only: true
```

**Deliberately minimal:**

- One boolean, off by default. nodecore is run by many operators with clients we do not
  control (browsers, curl, web3 libraries on older OpenSSL); enforcing it by default would
  break them.
- One switch for all listeners. They already share one `tls` section.
- Certificates and signature algorithms do not change.

Non-goals: client-side TLS of upstream connectors, a free-form group or version list,
ML-DSA certificates.

## 3. Key decisions

| Decision | Choice |
|---|---|
| Default | `false`: behaviour is unchanged unless the operator opts in. |
| Group list when enabled | `[X25519MLKEM768]` only. Pure `MLKEM768` is not added; the hybrid keeps the X25519 guarantee if ML-KEM is broken. |
| Version when enabled | `MinVersion: TLS 1.3`. TLS 1.2 has no ML-KEM groups. |
| Free-form `min-version` / `curves` | No. One safe preset is easier to review and cannot be misconfigured into a weaker set. |
| Where the `tls.Config` is built | `TlsConfig.ServerTLSConfig()` in `internal/config`, used by both server packages, so they cannot drift. |

## 4. Terminology

- **Hybrid key exchange**: `X25519MLKEM768` (IETF draft-ietf-tls-ecdhe-mlkem), X25519 and
  ML-KEM-768 combined; the session key is safe while either one holds.
- **Classical-only client**: a TLS client whose key-share list has no ML-KEM group.

## 5. Architecture

```
server.tls --> TlsConfig.ServerTLSConfig() --> *tls.Config
                    |  post-quantum-only: true
                    |    MinVersion       = TLS 1.3
                    |    CurvePreferences = [X25519MLKEM768]
                    +--> grpc_server.transportOptions -> credentials.NewTLS   (grpc-port, grpc-ingress-port)
                    `--> EchoServer.Start -> http.Server.TLSConfig             (port)

hybrid client      key_share X25519MLKEM768, X25519 -> ServerHello X25519MLKEM768
classical client   key_share X25519, P-256          -> handshake_failure
TLS 1.2 client                                      -> protocol_version alert
```

## 6. Change

```go
func (t *TlsConfig) ServerTLSConfig() (*tls.Config, error) {
    cert, err := tls.LoadX509KeyPair(t.Certificate, t.Key)
    ...
    cfg := &tls.Config{Certificates: []tls.Certificate{cert}}
    if t.PostQuantumOnly {
        cfg.MinVersion = tls.VersionTLS13
        cfg.CurvePreferences = []tls.CurveID{tls.X25519MLKEM768}
    }
    return cfg, nil
}
```

- gRPC: `credentials.NewServerTLSFromFile(cert, key)` becomes
  `credentials.NewTLS(tlsConfig.ServerTLSConfig())`. That is what `NewServerTLSFromFile`
  does internally, so with the option off the result is the same.
- HTTP: `ListenAndServeTLS(cert, key)` becomes `server.TLSConfig = ServerTLSConfig()` plus
  `ListenAndServeTLS("", "")`. `net/http` still adds `h2` and `http/1.1` to ALPN, so
  WebSocket upgrades keep working.

## 7. Edge cases

- **Option off**: same `tls.Config` as before (certificate only, Go defaults).
- **`GODEBUG=tlsmlkem=0`** removes ML-KEM from Go's groups; with the option on every
  handshake would then fail.
- **Clients on Go < 1.24, OpenSSL < 3.5, or with their own classical group list** cannot
  connect once the option is on. Capture ClientHellos before enabling it.
- **Handshake size**: the ML-KEM key share adds about 1.2 KB to the ClientHello and 1.1 KB
  to the ServerHello.
- **Certificate load errors** now come from `ServerTLSConfig` with the same cause wrapped:
  `failed to load the tls certificate: ...`.

## 8. Testing

- `internal/config/tls_test.go`
  - `TestTlsPostQuantumOnlyParsed`: `post-quantum-only: true` is read from YAML.
  - `TestServerTLSConfigByDefaultAcceptsClassicalKeyExchange`: with the option off, an
    X25519-only client and a TLS 1.2 client still connect (no behaviour change).
  - `TestServerTLSConfigPostQuantumOnly`: a default Go client gets TLS 1.3 and
    `X25519MLKEM768`; an `X25519, P-256` client and a TLS 1.2 client fail.
  - `TestServerTLSConfigMissingCertificateThenError`.
- `internal/server/grpc_server/grpc_server_test.go`: a `grpc.Server` built from
  `transportOptions` with the option on negotiates `X25519MLKEM768` over `h2` and rejects a
  classical-only client.
- `internal/server/http_server/echo_server_test.go`: `TestEchoServerPostQuantumOnly`, an
  HTTPS request gets 200 on `X25519MLKEM768`, a classical-only client fails.

## 9. Key code references

- `internal/config/server_config.go` — `TlsConfig`
- `internal/config/tls.go` — `ServerTLSConfig`
- `internal/server/grpc_server/grpc_server.go` — `transportOptions`
- `internal/server/http_server/echo_server.go` — `EchoServer.Start`
- `docs/nodecore/02-server-config.md` — `tls.post-quantum-only`

## 10. Open questions / future

- ML-DSA server certificates once public CAs issue them, or from a private CA where the
  clients can be given its root.
- Enable the option by default once clients without ML-KEM are rare enough.
