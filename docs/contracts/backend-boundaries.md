# Subsystem Contract: Go Backend Boundaries & Product Semantics

**Scope**: `server/`, `db/`, `internal/`, `traffic/`, `guard/`, `intercept/`, `mcphttp/`, `notify/`, `enrich/`, `selfupdate/`, `report/`, `evidence/`, `config/`

## Non-Negotiable Product Semantics (Preserve Over Blind Upstream Patches)

Inspect live ARTEX behavior before adapting any upstream/fork patch:

- **`db.AssetStore.AddAutoScope`**: Intentionally accumulates newly discovered targets into the coverage denominator *after* `EvaluateAssetGate`. Gating it on `InScope` breaks auto-scope accumulation.
- **`server/assembly.go` (`ToolResolve`)**: Intentionally **fails closed** on tool-catalog database errors rather than falling back to code defaults.
- **Explicit loopback vs SSRF boundaries**: Remote MCP and LLM runtime SSRF guards (`internal/httpsecurity`, `mcphttp`, `server.guardModelConfig`) intentionally allow operator-configured explicit `localhost`/loopback servers where intended, while always blocking cloud metadata (`169.254.169.254`, `100.100.100.200`, `168.63.129.16`, `fd00:ec2::254`), link-local, multicast, NAT64 (`64:ff9b::/96`), and DNS-rebinding loopback addresses.
- **Traffic proxy credential display**: `GET /api/traffic` strips proxy credentials via `proxyWithoutCredentials` rather than returning `__masked__`, while `GET /api/settings` retains direct editability.

## Architectural & Structural Invariants (Enforced by L1/L2/L3)

1. **Single outbound HTTP/Proxy boundary**: Construct all outbound production transports and validate proxy URLs through `internal/httpsecurity` (`NewSafeTransport`, `ValidateProxyURL`); never instantiate bare `&http.Client{}` / `&http.Transport{}` outside the explicit allowlist.
2. **Single storage & lock boundary**: All SQL queries, transactions (`*Context`), and PostgreSQL advisory locks (`db/locks.go`) live in `db/`. Zero raw `.Query`/`.Exec`/`.Begin` or `pg_advisory_*` calls in `server/`.
3. **Canonical domain & network types**: Use unified `db.SeverityRank`, typed `intercept.Action` (fail closed on unknown action in `guard/`), canonical `t.ID` after `ResolveTask`, rooted `os.OpenRoot` file access, and canonical IPv4/IPv6/CIDR storage.
4. **HTTP body limits & concurrency**: Decode request JSON via the shared bounded decoder returning HTTP `413` on `*http.MaxBytesError`; bound outbound `resp.Body` reads with `io.LimitReader`; never hold mutexes across network I/O; always use nil-safe `s.lifecycleCtx()`; never call `regexp.MustCompile` inside functions.

## Verification

PostgreSQL tests use `internal/testpg`. Set `ARTEX_PG_DSN` for a dedicated test database or `ARTEX_TEST_PG_ADMIN_DSN` to create isolated databases. CI and local integration runs set `ARTEX_TEST_PG_REQUIRED=1` so missing or unreachable fixtures fail the test.

```bash
ARTEX_TEST_PG_ADMIN_DSN="postgres://artex_ci:fixture_only@127.0.0.1:55432/postgres?sslmode=disable" make test-go
make test-race-soak
make test-mitmproxy
```
