# ARTEX maintenance

Keep changes focused on the current architecture, preserve user data and existing work, and verify the actual outcome. Use isolated databases and owned local services for tests. Keep raw monitoring responses, logs, one-off scripts and reports outside the source tree; retain useful dependency and build caches. Record adopted source commits, authors, licenses and adaptation boundaries in `docs/fork-integrations.md`.

## CI performance

Follow [the CI contract](docs/ci.md) during every maintenance round. Preserve necessary tests, security checks and platform lifecycle validation while reducing elapsed time and runner occupancy.

- Fetch the latest 50 workflow runs with `gh`, including earlier attempts. Inspect every job's available timestamps and steps; separate preparation, execution and cleanup. Report queue uncertainty and mixed build/test steps honestly.
- Cancel superseded runs for the same PR with `cancel-in-progress`. Keep each main push independent so every code commit receives complete validation.
- Documentation-only changes use the existing classifier and lightweight required `quality` gate. Keep CodeQL's documentation filters aligned. Do not filter the required workflow out of existence or broaden Markdown exclusions to security/configuration inputs.
- Prefer `setup-node`/`setup-go` dependency caches. Keep a 10 GB cache budget, scope keys to consumed dependencies, and avoid redundant or irrelevant caches. Use `Swatinem/rust-cache` if Rust is introduced; this repository currently has no Rust build.
- Run identical local builds twice when changing build/cache behavior. Investigate repeated downloads, invalidated dependency layers and missing inputs. Cache compilation; continue executing tests with `-count=1`.
- Download pinned, checksum-verified precompiled tools. Avoid `go install`/`cargo install` compilation during CI setup.
- Run independent jobs in parallel. Keep `needs` only for consumed outputs or required gates; rebalance long test shards using measurements while retaining complete package coverage.
- Keep platform-independent formatting, lint and audits on Ubuntu. Budget at most five simultaneous macOS jobs across all workflows; retain native macOS lifecycle checks.
- Reuse existing artifacts and completed checks where their input and validation contract match. A frontend-only job must not restore unrelated backend/toolchain caches.
- Push changes through an internal PR, review the exact HEAD, wait for the required checks, merge normally and verify main. Compare matched workflow/event/platform/cache samples; label unmatched observations and missing measurements. Refine only when evidence identifies remaining waste.

## Capability readiness

Follow [the capability contract](docs/capabilities.md): gate startup on core dependencies, and determine optional capability availability independently.

- Check each operation's actual requirements at its boundary. Missing optional capabilities affect only dependent operations and return a clear, actionable unavailable outcome.
- Support partial availability, all optional capabilities missing, capability removal, and subsequent recovery. Register only usable tools; a later operation may retry setup after recovery within a bounded budget.
- Preserve parameter validation, authorization, approval/confirmation, transaction guarantees and required operation context. An unreadable authorization catalog or corrupt requested session is a required safety/context failure for that operation.
- Do not invent success, silently replace required context, retry unconditionally, or turn optional absence into global startup failure.
- Bound setup work and preserve client/process ownership. A setup deadline must not cancel a healthy long-lived client. Close failed clients and retain per-call authorization checks after setup.

## Workflow, audits, and judgment boundaries

Use the encoded verification commands before opening a PR instead of relying on ad-hoc checks:

- Backend Go + all CI PostgreSQL DSNs: `ARTEX_TEST_PG_ADMIN_DSN=... ./scripts/test-pg-local.sh ./...` and `make test-norma` (enforces `ARTEX_CONFIG=/dev/null`, `-p 1`, and all 9 CI DSN env vars).
- Frontend tests, i18n, types, and non-mock static export invariants: `make test-web`, `make typecheck`, `make audit-static`.
- Full-repo static SAST/SCA on tracked files (never scan `web/node_modules` or `.next` directly): `make audit-sast` (`bugx-cli` over a temporary `git archive HEAD` tree).
- Real browser accessibility, contrast, and performance audit: `make audit-ui` (headless Chromium `bugx ui_audit.py` + Lighthouse desktop; requires `0` axe-core violations and `100/100` Lighthouse Accessibility and Best Practices).

Judgment rules that cannot be enforced mechanically:

- **Batch cohesive work and converge to a single `main` branch**: group verified related changes into batched PRs to avoid serial CI waits, squash-merge once required checks pass on the exact HEAD, and delete merged feature branches locally and remotely.
- **Re-verify fixes to zero before merging**: when an independent reviewer or audit tool flags concrete defects, re-run that exact reviewer or tool after fixing until prior findings reach `0`, and record every `FIX`, `DEFER`, or `FALSE_POSITIVE` rationale in an out-of-repo `decisions.tsv`.
- **Preserve product semantics over blind upstream adoption**: inspect live ARTEX behavior before porting fork patches. Example failure modes: `db.AssetStore.AddAutoScope` intentionally accumulates newly discovered targets into the coverage denominator after `EvaluateAssetGate` (gating it on `InScope` breaks auto-scope accumulation), `server/assembly.go` (`ToolResolve`) intentionally fails closed on tool-catalog database errors rather than falling back to code defaults, remote MCP and LLM runtime SSRF guards (`mcphttp` / `server.guardModelConfig`) intentionally allow operator-configured explicit `localhost`/loopback servers while blocking metadata, link-local, NAT64, multicast, and DNS-rebinding loopback addresses, and `GET /api/traffic` strips proxy credentials via `proxyWithoutCredentials` rather than returning `__masked__` while `GET /api/settings` retains direct editability.
- **Keep external UI/UX guidance non-destructive**: apply Chrome `modern-web-guidance` checks (CJK/IME `isComposing || keyCode === 229`, keyboard-focusable scroll regions, WCAG AA light-mode contrast, `Sheet` overlay-close guards, `http:`/`https:` asset link allowlists) without breaking dark-mode aesthetics or stored user preference keys (`fontOptions`).
