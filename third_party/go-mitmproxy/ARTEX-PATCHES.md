# Narrow go-mitmproxy runtime replacement

Upstream: https://github.com/lqqyt2423/go-mitmproxy, module version **v1.9.2**.
Source module checksum: `h1:+QTbDyUUaVRmEavPq0/eWzJ2K+K4JdL4ff91s/adnxk=`.
Downloaded module ZIP SHA-256: `0abd197455a47fc6045176cb29727959e51686de62d8bcd09be000236c3744d2`.
`UPSTREAM-MANIFEST.json` records SHA-256 of every retained upstream file before patching.
All retained upstream runtime files preserve their upstream contents except the changes below;
upstream LICENSE remains applicable. Tests and this provenance metadata are ARTEX additions.

Runtime fixes applied on top of v1.9.2:

1. `internal/helper/proxy.go` — remove `conn.Close()` after SOCKS5 `DialContext` returns an error (the x/net SOCKS dialer returns nil on failure and already closes an established connection after handshake failure), and handle `socks5h` identically to `socks5` (with `"socks5h": "1080"` in `internal/helper/helper.go` `portMap`).
2. `internal/helper/helper.go` — `ReaderToBuffer` reads up to `limit+1` bytes into a cap-bounded buffer and switches to streaming strictly when `len > limit`, keeping exact-limit bodies buffered and preventing unbounded doubling.
3. `proxy/connection.go`, `proxy/entry.go`, `proxy/attacker.go`, `proxy/websocket.go` — guard `ConnContext.ServerConn`, `ClientConn.Tls`, `closeAfterResponse`, and a `clientClosed` flag with a mutex so concurrent close cannot race or leak a late-assigned `ServerConn`. Guard non-TCP `CloseRead` assertion in `wrapServerConn.Close`.
4. `proxy/proxy.go`, `proxy/attacker.go` — close/shut down `attacker.listener` and `attacker.server` alongside `entry` in `Proxy.Close()` / `Proxy.Shutdown()`, unblocking `Accept()` on shutdown. Ignore `http.ErrServerClosed` when logging `attacker.start()` exit.
5. `proxy/websocket.go` — close `serverConn.Conn` when `handleWSS` fails in `dialer.Dial`, and reuse `handle`'s `bufio.Reader` inside `connResponseWriter.Hijack()` so pipelined WebSocket frames after upgrade headers are preserved.
6. `cert/self_sign_ca.go` — mint root and leaf certificate serials from 127-bit positive `crypto/rand` values instead of `time.Now().UnixNano()/100000`.
7. `proxy/sse.go`, `proxy/flow.go` — mark `sseReader.started` before the EOF branch so single-read `(n, io.EOF)` flushes the trailing event and fires `SSEEnd`; scan for `\n\n` incrementally with `bytes.Index`, compact consumed prefixes once per `parseEvents()` pass, and cap `SSEData.Events` / `WebSocketData.Messages` at 256 retained entries (preserving the latest item for addons).

Two additional whitespace-only changes keep Git whitespace checks clean:
remove the extra EOF blank line in `proxy/flow.go` and remove trailing tabs on
the blank line after SetFormatter in `proxy/instance_logger.go`. Neither changes
Go behavior. `UPSTREAM-MANIFEST.json` deliberately retains original upstream
hashes before ARTEX patches. The local `go.mod` minimum is
Go 1.27.4, matching ARTEX and its retained Norma module. This metadata change
selects the default JSON v2 engine while retaining the existing JSON API and
compatibility semantics; original upstream manifest hashes remain unchanged.

Fix idea: 6ccg, https://github.com/6ccg/ARTEX/commit/cb5dfec8fcc3844bd7d56f3e208ff1cb1a34d4b0
(author `6ccg <44950572+6ccg@users.noreply.github.com>`). This applies the same
one-line deletion to official v1.9.2, rather than adopting that fork's vendored tree.

Retained runtime packages: `cert`, `internal/helper`, `proxy`; upstream module
metadata and LICENSE. No addon, command, example, frontend, or upstream tests are
included. This replacement supports ARTEX's runtime imports, not the full upstream
module's public package surface. Future imports may require explicitly adding their
runtime sources and manifest entries. Upgrades require refreshing retained files,
checking the minimal patch and manifest, and rerunning helper and traffic tests.
Remove the replacement once an upstream release fixes the actual helper.

The local module pins dependency security fixes independently of the retained
upstream source manifest: `github.com/andybalholm/brotli v1.2.7`
([GO-2026-6888](https://pkg.go.dev/vuln/GO-2026-6888)),
`github.com/klauspost/compress v1.20.2`
([GO-2026-6865](https://pkg.go.dev/vuln/GO-2026-6865)), and
`github.com/gorilla/websocket v1.5.4-0.20240701034025-d67f41855da4`
([GO-2026-6278](https://pkg.go.dev/vuln/GO-2026-6278)). The WebSocket version
is the official upstream fix commit
[`d67f41855da42d7bccd9ef050c49f7e54e783b95`](https://github.com/gorilla/websocket/commit/d67f41855da42d7bccd9ef050c49f7e54e783b95);
the latest stable upstream tag, v1.5.3, remains affected as of 2026-11-24.
Root and replacement module manifests select the same fixed versions.
