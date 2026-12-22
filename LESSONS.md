# ARTEX Rework Ledger (`LESSONS.md`)

This ledger powers ARTEX's **Magpie Slow Loop** and **Anthropic Unhobbling Constraint GC**.

## Lifecycle States

- `PROSE`: Documented recurring failure class (`Seen < 3` distinct dates or pending structural promotion).
- `PROMOTED`: Reached `Seen >= 3×` across distinct dates; permanently encoded in [docs/code-standards.md](docs/code-standards.md) and enforced by an L1/L2/L3 gate plus a paired Eval/Fixture.
- `ABLATED`: Structurally guaranteed (or invalidated by paired model ablation evals); redundant natural-language reminders have been removed from `AGENTS.md` and subsystem contracts.

Run `make nocturnal-review` to inspect the last 30 non-merge commits. The read-only report lists promotion candidates with at least three distinct incident dates. For promoted entries it checks that every cited fixture file exists. Review the fixture results and the ablation trigger before removing prose.

---

### [L-001] CI, Native Packaging & Release Pipeline Rework
- **Status**: `PROMOTED -> L2:scripts/test_ci_helpers.py + scripts/check-gate-integrity.py + .github/workflows/offline-package.yml`
- **Seen**: 28× (2026-10-10, 2026-11-02, 2026-11-16, 2026-11-24, 2026-11-30, 2026-12-01, 2026-12-09)
- **Incidents**: `4c68540f`, `52fa32de`, `dd040712`, `9b531c18`, `6d932b58`, `e95d085c`, `5f5821b9`, `d1121dd5`, `59d34977`, `61e5baa2`, `ffcaa15b`, `4e99fe78`, `127d2e7c`
- **Paired Eval / Fixture**: `scripts/test_ci_helpers.py` (PostgreSQL DSN variables, artifact prefixes, cache cleanup, offline packaging and code ownership).
- **Ablation Trigger**: Remove manual CI release checklist prose from docs once all runner pins, artifact names, cache modes, and trigger matrices are enforced in `scripts/test_ci_helpers.py` and `scripts/check-gate-integrity.py`.

### [L-002] MCP Protocol, SSE Teardown, Approval & Pool Lifecycle
- **Status**: `PROMOTED -> L3:make test-race-soak (./mcphttp) + mcphttp/client_sse_test.go + mcphttp/paging_test.go + mcphttp/result_test.go`
- **Seen**: 14× (2026-10-15, 2026-11-10, 2026-11-16, 2026-11-27, 2026-12-02, 2026-12-03, 2026-12-04, 2026-12-05, 2026-12-07, 2026-12-09, 2026-12-10)
- **Incidents**: `7705957e`, `263d9ff6`, `e8967a2e`, `dd380b4a`, `89e8b699`, `1c84e646`, `4a37835e`, `f2ecb28d`, `49287145`, `ef775f3e`, `127d2e7c`
- **Paired Eval / Fixture**: `mcphttp/client_sse_test.go`, `mcphttp/paging_test.go`, `mcphttp/result_test.go`, `server/stream_activity_open_test.go`, `server/structural_invariants_test.go` (`TestStreamActivityFlushesBeforeDBReplay`)
- **Ablation Trigger**: Remove hand-written MCP transport/lifecycle caveats from contracts once CI `-race -count=3` soak and protocol state-machine tests cover all transport modes.

### [L-003] LLM Failover, Quota Classification & Thinking Budget Regressions
- **Status**: `PROMOTED -> L1/L2:third_party/norma/llm/errors.go (*llm.APIError) + llmpool/typed_error_test.go + agent/harness_ablation_eval_test.go`
- **Seen**: 14× (2026-10-16, 2026-11-03, 2026-11-10, 2026-11-18, 2026-11-27, 2026-12-04, 2026-12-05, 2026-12-09, 2026-12-11, 2026-12-12, 2026-12-17)
- **Incidents**: `fe1a38c9`, `f9b38938`, `8bb73ddb`, `fad1557e`, `689c4f5e`, `86d25b35`, `4a37835e`, `f2ecb28d`, `127d2e7c`, `8650565a`
- **Paired Eval / Fixture**: `third_party/norma/llm/errors_test.go`, `llmpool/typed_error_test.go`, `llmpool/pool_test.go` (`TestShouldFailoverNilContextDoesNotPanic`, `TestLLMPoolFailsOverOnTransportTimeoutWithLiveCallerCtx`, `TestLLMPoolRealStreamIdleTimeoutFailoverAndEOF`), `agent/harness_ablation_eval_test.go` (`TestAblationTypedErrorClassification`), `agent/llm_timeout_test.go`, `agent/openai_content_compat_test.go`, `sidequestion/context_test.go` (`TestSideSummaryRetriesBetweenTools`), `agent/compaction_thinking_test.go` (`TestCompactorCompressRejectsTruncatedStopReason`), `server/llm_test_fallback_test.go` (`TestLLMTestProfileIDBackfillsAllFields`), `server/task_llm_test.go` (`TestTaskLLMStreamHandlesProviderTimeoutsSafely`), `server/structural_invariants_test.go` (`TestNoHardcodedDisabledThinkingInCompletions`)
- **Ablation Trigger**: Ablate remaining legacy error-text fallback helpers once all third-party provider adapters emit structured `*llm.APIError` exclusively.

### [L-004] Archive, Path Traversal, Symlink & Rooted FS Escapes
- **Status**: `PROMOTED -> L1/L2:os.OpenRoot + server/structural_invariants_test.go`
- **Seen**: 12× (2026-10-11, 2026-10-12, 2026-10-13, 2026-11-24, 2026-11-27, 2026-12-02, 2026-12-04, 2026-12-07, 2026-12-09, 2026-12-14, 2026-12-15)
- **Incidents**: `146e560d`, `f2936113`, `cf57774c`, `8c568239`, `689c4f5e`, `89e8b699`, `4a37835e`, `ef775f3e`, `127d2e7c`
- **Paired Eval / Fixture**: `server/task_archive_package_test.go` (symlinks), `server/task_archive_special_unix_test.go` (FIFO), `server/task_delete_barrier_test.go`, `server/traffic_delete_recovery_test.go` (`TestRecoverHostDeleteStagesRejectsUnknownArchiveID`), `server/workspace_guard_test.go` (`TestWorkspaceDeniesInternalTranscriptsAndNoa`), `server/structural_invariants_test.go` (canonical task ID), `traffic/archive_integrity_test.go` (`TestExportHostsSplitsLegacyHTTPBodies`, `TestTrafficArchiveRestoreKeepsSpilledBodySearchable`).
- **Ablation Trigger**: Remove manual path-anchoring reminders from backend docs once all workspace/archive/CA file opens compile through rooted `os.OpenRoot` wrappers enforced by package-wide AST guards.

### [L-005] Concurrency Races, Cancel-EOF & Shutdown Barriers
- **Status**: `PROMOTED -> L3:make test-race-soak (./server ./mcphttp ./selfupdate) + selfupdate/stage_security_test.go + third_party/norma/tool/bash_kill_test.go`
- **Seen**: 12× (2026-10-13, 2026-10-14, 2026-11-27, 2026-12-09, 2026-12-10, 2026-12-14, 2026-12-18)
- **Incidents**: `c968e64c`, `c35dbe90`, `dd380b4a`, `76cca04f`, `127d2e7c`
- **Paired Eval / Fixture**: `selfupdate/stage_security_test.go` (`TestDownloadCanceledCleanEOFReturnsCanceled`), `server/task_delete_barrier_test.go`, `server/logsink_concurrency_test.go` (`TestLogSinkSetDBSkippedWhenContextCanceled`), `traffic/archive_integrity_test.go` (`TestExportHostsSingleConnection`), `db/exploration_test.go` (`TestAddNodeAndRecordFindingRejectMissingAssetAnchors`), `mcphttp/client_sse_test.go`, `third_party/norma/tool/bash_kill_test.go` (`TestBashSyncTimeoutKillsProcessGroup`, `TestBashSyncWaitDelayUnblocksPipe`), `agent/compaction_test.go` (`TestMajorAndFoldCanceledDoNotCooldownBlock`)
- **Ablation Trigger**: Remove ad-hoc cancel/EOF and lock-ordering prose once CI `-race -count=3` soak, nil-safe `lifecycleCtx()` AST guard, and no-I/O-under-lock invariants are green across all backend packages.

### [L-006] Point-Patch AST Guards Missing Sibling Entrypoints
- **Status**: `PROMOTED -> L2:server/structural_invariants_test.go (package-wide AST guards incl. agent/sidequestion/norma coverage) + db/locks_test.go (TestAllAdvisoryLocksUseRegistry)`
- **Seen**: 10× (2026-11-30, 2026-12-01, 2026-12-02, 2026-12-03, 2026-12-04, 2026-12-05, 2026-12-07, 2026-12-09, 2026-12-11, 2026-12-12)
- **Incidents**: `a1d1f891`, `ffcaa15b`, `89e8b699`, `1c84e646`, `4a37835e`, `f2ecb28d`, `ef775f3e`, `127d2e7c`, `8650565a`
- **Paired Eval / Fixture**: `server/structural_invariants_test.go` (`TestNoRawSQLOutsideStorage`, `TestAllOutboundHTTPUsesSafeTransport`, `TestAllHTTPBodyReadsBounded`, `TestNoInFunctionRegexpMustCompile`, `TestNoBareServerCtxReads`, `TestAllResolveTaskCallersUseCanonicalID`, `TestNoHardcodedDisabledThinkingInCompletions`), `db/locks_test.go` (`TestAllAdvisoryLocksUseRegistry`), `db/findings_scan_test.go` (`TestFindingScannersMatchColumns`), `agent/planner_untrusted_test.go` (`TestFindingTriggerDetailIsCapped`)
- **Ablation Trigger**: Retire superseded single-function point-patch AST tests once package-wide architectural AST invariants prove 100% coverage of those defect classes.

### [L-007] Outbound HTTP SSRF, Cloud Metadata & Proxy Guard Bypasses
- **Status**: `ABLATED -> L1/L2:internal/httpsecurity.NewSafeTransport + server/structural_invariants_test.go::TestAllOutboundHTTPUsesSafeTransport`
- **Seen**: 7× (2026-11-19, 2026-11-27, 2026-12-02, 2026-12-03, 2026-12-04, 2026-12-05, 2026-12-07)
- **Incidents**: `38b39a51`, `3548ccf4`, `89e8b699`, `1c84e646`, `4a37835e`, `f2ecb28d`, `49287145`
- **Paired Eval / Fixture**: `internal/httpsecurity/ssrf_eval_test.go` (cloud metadata `169.254.169.254`/`100.100.100.200`/`168.63.129.16`/`fd00:ec2::254`, NAT64 `64:ff9b::/96`, DNS rebinding, explicit loopback policy), `server/structural_invariants_test.go` (`TestAllOutboundHTTPUsesSafeTransport`)
- **Ablation Trigger**: Completed 2026-12-10: duplicate SSRF IP/CIDR transport checklist removed from `docs/contracts/backend-boundaries.md` now that `TestAllOutboundHTTPUsesSafeTransport` and `internal/httpsecurity/ssrf_eval_test.go` enforce the boundary across all backend packages.

### [L-008] Proxy & DB Credential Leakage and Secret Binding
- **Status**: `PROMOTED -> L2:server/structural_invariants_test.go + internal/httpsecurity`
- **Seen**: 9× (2026-11-05, 2026-11-19, 2026-11-24, 2026-11-27, 2026-12-03, 2026-12-05, 2026-12-07, 2026-12-10, 2026-12-17)
- **Incidents**: `8760e89b`, `38b39a51`, `88b588b8`, `3548ccf4`, `1c84e646`, `f2ecb28d`, `49287145`
- **Paired Eval / Fixture**: `server/traffic_proxy_mask_test.go` (traffic response), `server/auth_credentials_unix_test.go` (`TestLoadOrCreateJWTKeyTightensLooseFileAndAcceptsOwnerOnly`), `cmd/artex/doctor_test.go` (database diagnostics), `server/llm_key_endpoint_test.go` (stored key binding), `mcphttp/client_url_test.go` (`TestParseMCPURLDoesNotEchoTheValue`), `server/structural_invariants_test.go` (`TestAllMCPSaveHandlersValidateHTTPURL`).
- **Ablation Trigger**: Remove manual credential-scrubbing reminders once redacted URL/secret wrapper types prevent raw credential serialization at compile time.

### [L-009] UI Narrow-Viewport Overflow, A11y & i18n Leaks
- **Status**: `PROMOTED -> L2/L3:web/scripts/i18n-audit.mjs + web/biome.json + scripts/audit-ui-browser.sh`
- **Seen**: 9× (2026-10-14, 2026-10-23, 2026-11-30, 2026-12-07, 2026-12-09, 2026-12-14, 2026-12-16, 2026-12-18)
- **Incidents**: `52645d53`, `fa049e88`, `0f1d2ac9`, `6a8dbd61`, `ef775f3e`, `127d2e7c`
- **Paired Eval / Fixture**: `web/scripts/i18n-audit.mjs` (English dictionary content), `web/src/lib/markdown-render.test.mjs`, `web/src/lib/logs-dedupe.test.mjs`, `web/src/lib/sidebar-shortcut.test.mjs`, `web/src/lib/table-pagination.test.mjs`, `web/src/lib/ui-a11y-fixes.test.mjs` (`Progress`, `SidebarTrigger`, `isSearchShortcut`), `scripts/audit-ui-browser.sh` (axe violations, horizontal overflow and Lighthouse score thresholds).
- **Ablation Trigger**: Ablate manual UI checklist prose in `docs/contracts/web-ui.md` once CI runs Biome 0-error, strict `i18n-audit.mjs`, and real rendered layout/IME/a11y assertions.

### [L-010] IPv6, Mapped IPv4, CIDR & Scope Normalization
- **Status**: `PROMOTED -> L1/L2:db/asset_ip_canonical_test.go + db/task_scope_net_canonical_test.go + db/task_scope_hostprefix_test.go + db/company_scope_test.go`
- **Seen**: 9× (2026-11-27, 2026-12-02, 2026-12-03, 2026-12-05, 2026-12-09, 2026-12-10, 2026-12-11, 2026-12-15, 2026-12-18)
- **Incidents**: `3548ccf4`, `89e8b699`, `1c84e646`, `f2ecb28d`, `127d2e7c`, `6459c4c4`
- **Paired Eval / Fixture**: `db/asset_ip_canonical_test.go`, `db/task_scope_net_canonical_test.go`, `db/task_scope_hostprefix_test.go`, `db/company_scope_test.go` (`TestParseScopeLine` IPv4-mapped IPv6 `/96` & `::/32` rejection), `db/slow_query_rewrite_test.go`, `db/task_scope_test.go` (`TestAddAutoScopeWithReason`), `agent/auto_scope_hygiene_test.go`, `web/src/lib/company-scope.test.mjs` (`::ffff:` mapped IPv4, host-bit CIDR normalization, `/32` & `/128` `kind=ip`, lowercase compressed IPv6, single-level wildcard `*.example.com`)
- **Ablation Trigger**: Remove ad-hoc IP/CIDR formatting prose once canonical target/CIDR value types enforce normalization at every DB and scope ingestion boundary.
