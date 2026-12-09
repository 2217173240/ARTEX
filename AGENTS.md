# ARTEX Agent Environment & Continuous Iteration Router

## Highest-Priority Continuous Iteration Methodology

ARTEX evolves on two coupled planes governed by **Anthropic Unhobbling + Magpie Dual-Loop Constraint Engineering + pstack Principles**:

1. **Product Agent Harness (`agent/`, `third_party/norma/`, `skills/`, `llmpool/`) — Anthropic Unhobbling (Code & Scaffolding)**:
   - Subtract weak-model runtime scaffolding, opt-in nudges, and redundant harness layers while keeping pentest prompt templates, `skills/**`, and domain tool surfaces intact unless operator-directed.
   - Separate Generator from Evaluator; encode safety, IDs, and errors in Go types and validators rather than fragile runtime workarounds.
2. **Engineering Environment (`server/`, `db/`, `web/`, `scripts/`, `.github/`) — Magpie Dual-Loop**:
   - **Fast PR Loop (4-layer inverted pyramid)**: L1 Types & Boundaries → L2 Package-Wide AST/Lint → L3 Real PG/Race/Browser E2E → L4 Minimal Prose.
   - **Slow Evolution Loop**: Run `make nocturnal-review` to cluster recurring rework in `LESSONS.md` (`Seen-N×`). Promote `Seen >= 3×` across distinct dates into `docs/code-standards.md` + deterministic gates + paired eval fixtures, then **ablate** redundant prose.
3. **pstack Core Principles**: *Subtract Before You Add* · *Encode Lessons in Structure* · *Boundary & Type Discipline* · *Test Behavior, Not Implementation* · *Guard the Context Window*.

## Progressive Context Routing (Load Only Touched Subsystems)

| Touched Paths / Topic | Authoritative Contract |
| --- | --- |
| `agent/`, `third_party/norma/`, `skills/`, `llmpool/`, `sidequestion/` | [docs/contracts/agent-harness.md](docs/contracts/agent-harness.md) |
| `server/`, `db/`, `internal/`, `traffic/`, `guard/`, `intercept/`, `mcphttp/`, `notify/`, `enrich/`, `selfupdate/`, `report/` | [docs/contracts/backend-boundaries.md](docs/contracts/backend-boundaries.md) |
| `web/`, `lefthook.yml` | [docs/contracts/web-ui.md](docs/contracts/web-ui.md) |
| `.github/`, `scripts/`, `Makefile`, `Dockerfile` | [docs/ci.md](docs/ci.md) |
| Optional capability readiness & partial degradation | [docs/capabilities.md](docs/capabilities.md) |
| Permanent promoted engineering standards | [docs/code-standards.md](docs/code-standards.md) |
| Active rework ledger (`Seen-N×`, promotions & ablation GC) | [LESSONS.md](LESSONS.md) |
| Upstream fork provenance (active TSV + R01–R66 archive) | [docs/provenance.tsv](docs/provenance.tsv) · [docs/fork-integrations.md](docs/fork-integrations.md) |

## Authoritative Verification Commands

Use encoded targets instead of ad-hoc commands:

- **Backend (PostgreSQL + Race)**: `ARTEX_TEST_PG_ADMIN_DSN=... make test-go` (strict: fails non-zero if no PG DSN is set; use `make test-go-unit` explicitly for unit-only), `make test-race-soak`, `make test-norma`, `make test-mitmproxy`
- **Frontend**: `make lint-web`, `make typecheck`, `make test-web`, `make check-dto-contract`, `make audit-static`
- **Security, Browser & Meta-Gates**: `make check-gates`, `make audit-sast`, `make audit-ui`, `make nocturnal-review`

## Iron Laws (Unhobbling · Anti-Fake-Green · Gate Integrity)

- **Zero Fake-Green**: Never mask failing checks with `|| true`, silent `t.Skip`, `--report-only` in gates, or unapproved `//nolint:` / `biome-ignore`. For bug fixes, prove the new test fails (red) without the fix before passing (green).
- **Zero Gate Tampering**: Meta-gate files (`.github/CODEOWNERS`, workflows, `Makefile`, `AGENTS.md`, `LESSONS.md`, `docs/code-standards.md`, `scripts/audit-*.sh`, `scripts/ci-*.py`, `scripts/check-gate-integrity.py`, `server/structural_invariants_test.go`, `web/biome.json`, `web/scripts/*.mjs`) cannot have assertions, thresholds, or suppression budgets weakened without explicit `Gate-Relaxation-Approved:` rationale and human review.
- **Data, Privacy & Convergence**: Use isolated test databases and owned local services; keep raw logs, scratch scripts, and `decisions.tsv` outside the repo; never commit local usernames/home paths; batch cohesive changes onto `main` and re-verify reviewer findings until `0`.
- **Constraint GC**: Once a prose rule in `LESSONS.md` or a subsystem contract is enforced by L1/L2/L3 code or proven unnecessary by paired ablation evals, remove the duplicate prose instead of accumulating stale rules.
