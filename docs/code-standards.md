# ARTEX Promoted Engineering Standards (`docs/code-standards.md`)

Permanent engineering standards promoted from recurring historical rework (`LESSONS.md`, `Seen >= 3×`). When a standard is enforced mechanically at L1–L3, keep prose concise and never duplicate implementation minutiae.

## 1. Four-Layer Inverted Constraint Pyramid

Encode every invariant at the **highest deterministic layer** possible:

| Layer | Enforcement Mechanism | ARTEX Scope |
| --- | --- | --- |
| **L1 — Types & Architecture** | Compiler makes illegal states and boundary bypasses unrepresentable | Single `internal/httpsecurity` outbound transport/proxy entry, `db/` sole SQL & advisory-lock owner, typed domain enums (`TaskStatus`, `SeverityRank`, `intercept.Action`), typed `*llm.APIError`, Go→TS DTO contract parity |
| **L2 — Static, AST & Lint Gates** | Package-wide Go AST guards, Biome, TypeScript, i18n, DTO & gate-integrity checks | `server/structural_invariants_test.go`, `web/biome.json` (0 errors, `noExplicitAny: error`), `web/scripts/i18n-audit.mjs`, `web/scripts/check-dto-contract.mjs`, `scripts/check-gate-integrity.py` |
| **L3 — Runtime, Race & Browser E2E** | Isolated PostgreSQL (9 DSNs), `-race -count=3` soak, non-mock static export, real browser audit | `scripts/test-pg-local.sh`, `make test-race-soak`, `make audit-static`, `make audit-ui`, `make audit-sast`, isolated Harness Evaluator |
| **L4 — Minimal Natural Language** | Only product semantics & design intent that machines cannot infer | `docs/contracts/*.md`, `docs/capabilities.md`, `LESSONS.md` (with mandatory Ablation Trigger) |

## 2. Zero Fake-Green & Red-Before-Green Verification

- **No exit-code masking**: Shell/CI gates must never swallow tool failures with `|| true`, silent single-tool `SKIP`, or default report-only exit `0` when findings exist.
- **No silent database test skips**: `make test-go` requires a real PostgreSQL DSN (`ARTEX_PG_DSN` or `ARTEX_TEST_PG_ADMIN_DSN`) and fails non-zero when unset; unit-only execution must be invoked explicitly via `make test-go-unit`.
- **Suppression ceilings are ratchet-only**: Repo-wide `//nolint:`, `biome-ignore`, and `t.Skip`/`skipTest` counts may only stay flat or decrease. Any increase requires an explicit `Gate-Relaxation-Approved:` marker and `CODEOWNERS` human approval.
- **Red before green on bug fixes**: Every bug fix adds a regression test verified to fail without the fix and pass with it.

## 3. Go Backend Boundary & Type Discipline

- **Single outbound HTTP/SSRF/Proxy boundary**: All outbound production HTTP clients and proxy parsers route through `internal/httpsecurity` (`ValidateProxyURL` / `NewSafeTransport` with explicit `TargetPolicy`), blocking cloud metadata (`169.254.169.254`, `100.100.100.200`, `168.63.129.16`, `fd00:ec2::254`), link-local, multicast, NAT64 (`64:ff9b::/96`), and DNS rebinding while respecting explicit operator-configured loopback policies.
- **Strict DB boundary isolation**: All SQL queries, transactions, and PostgreSQL advisory locks (`db/locks.go`) live inside `db/` using context-aware queries (`*Context`). `server/` and `agent/` never execute raw SQL or raw `pg_advisory_*` literals.
- **Bounded HTTP I/O & canonical IDs**: Request body decoders return HTTP `413 Request Entity Too Large` on `*http.MaxBytesError`; outbound response reads are bounded with `io.LimitReader`; all `ResolveTask` callers propagate canonical `resolved.ID` into delete barriers, inflight counters, and rooted paths (`os.OpenRoot`).
- **Concurrency hygiene**: Never hold a mutex across network/disk I/O; never read bare `s.ctx` without nil-safe `lifecycleCtx()`; never call `regexp.MustCompile` inside functions; check `ctx.Err()` on clean `EOF` after cancellation.
- **Package-wide AST guards over point patches**: Prefer whole-package invariants in `server/structural_invariants_test.go` over single-function name checks.
- **Capability readiness & partial degradation**: Only core dependencies gate startup; optional capabilities register, check readiness at operation boundaries, return explicit handleable unavailable results without faking success or widening blast radius, and recover cleanly after withdrawal (see `docs/capabilities.md`).

## 4. Product Agent Harness Unhobbling & Evaluator Discipline

- **Subtract scaffolding, preserve pentest prompts**: Remove weak-model runtime scaffolding, default-on nudges, and redundant harness wrappers whenever frontier models or Go validators handle them cleanly; keep pentest prompt templates, `skills/**`, and domain tool surfaces untouched unless explicitly requested.
- **Fail-closed sessions & typed errors**: `third_party/norma/agentcore.NewSession` defaults to an empty toolset (`Tools == nil` never grants default tools); provider failures cross package boundaries as structured `*llm.APIError` rather than scraped `err.Error()` regexes.
- **Generator–Evaluator separation**: Do not let the generating agent unilaterally certify `verified` findings or `goal_met` completion; enforce quantitative validators and isolated evaluation (`agent/evaluator.go` / `agent/retester.go`).
- **Paired ablation evals**: Every harness addition or subtraction must be verified by deterministic paired tests (prompt budgets, contradiction absence, error classification, evaluator gating).

## 5. Frontend Hard Gates & Behavior-Driven Tests

- **Compile & lint parity**: Require Biome and `tsc --noEmit` to pass. The DTO check requires each exported DTO in `server/dto.go` to have a mapped TypeScript interface containing every named JSON field.
- **Strict i18n & static export budgets**: `web/scripts/i18n-audit.mjs` fails non-zero on missing keys, untranslated JSX markup, hardcoded CJK attributes/templates, hardcoded `.toLocale*("zh-CN")`, or CJK values in `en.json`. Non-mock static exports (`audit-static-export.mjs --require-no-mock`) enforce zero mock leakage and explicit bundle size ceilings.
- **Unified network boundaries**: All frontend HTTP calls go through `web/src/lib/api.ts`, SSE streams through the shared EventSource helper, and background polling through `startVisibilityPoll`.
- **Test behavior, not implementation**: Extract pure state reducers/helpers into exported modules under `web/src/lib/` and test observable behavior and real rendered DOM/layout invariants rather than source-code regexes or `vm.runInNewContext` AST slicing.

## 6. Anti-Tamper & Dual-Loop Governance

- The `changes` job in `quality.yml` checks the required owner rules, gate configuration, and suppression budgets. For PRs and main pushes with a base commit it also checks the diff. Enforcing a human code-owner approval at merge time requires the corresponding GitHub branch rule.
- `AGENTS.md` is an operational security/engineering input, never a docs-only CI/CodeQL bypass.
- Run `make nocturnal-review` periodically. Review the candidate report and fixture results before promoting a lesson or pruning its prose.
- **CI speed & cache discipline**: Measure 50-run queue/setup/exec phases via `gh`, cancel superseded PR runs only (never `main`), skip docs-only CI without stalling required `quality`, stay within the 10 GB cache cap with setup-action caches and precompiled tools, verify consecutive twice-build idempotency, keep non-macOS checks on Ubuntu within the 5-macOS concurrency cap, avoid duplicate cross-job work, and verify optimizations via real push runs (see `docs/ci.md`).
