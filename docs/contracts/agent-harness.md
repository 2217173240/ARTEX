# Subsystem Contract: Product Agent Harness

**Scope**: `agent/`, `third_party/norma/`, `skills/`, `llmpool/`, `llmrec/`, `sidequestion/`

## Design North Star (Anthropic Unhobbling + Structural Verification)

1. **Preserve proven harness foundations**:
   - Prompt-cache prefix splitting via `DynamicBoundary` (`agent/worker.go`, `agent/deferred.go`, `agent/planner.go`).
   - Deferred MCP tool loading and historical unlock replay (`third_party/norma/tool/deferred.go`, `agent/deferred.go`).
   - Non-destructive tool output spilling (`third_party/norma/harness/tools.go`) and untrusted-data framing (`untrusted.go`, `assembly.go`).
   - Typed cancel causes, streaming interruption receipts (`cancelcause.go`, `terminalreason.go`), and pre-output zero-side-effect LLM failover (`llmpool/pool.go`, `llmrec/llmrec.go`).
2. **Unhobble harness scaffolding (keep pentest prompts & skills intact)**:
   - **Do NOT modify pentest prompt templates** (`plannerDefaultTmpl`, `workerDefaultTmpl`, `mainAgentDefaultTmpl`, `pentestDefaultTmpl`, `ReporterDefaultPrompt`, `RetesterDefaultPrompt`, `goalsDefaultTmpl`, `findingIDGuidance`) or `skills/**` prompt prose unless explicitly requested by the operator; apply Unhobbling strictly to harness code, runtime scaffolding, and external automation prompts.
   - Infrastructure prompts must never instruct the model to call a tool stripped from its active toolset (e.g., `noa` dynamically adapts archive search guidance to registered tools when `Glob`/`Grep` are absent).
   - Resolve `finding_id` / `finding_node_id` canonically in runtime Go code (`agent/finding_ref.go`) rather than relying on fragile manual caller IDs.
   - Keep claude-code style nudges (`TokenBudgetNudges`, `TodoReminders`) opt-in and default OFF for ARTEX sessions (`third_party/norma/harness/query.go`).
3. **Fail-closed session & typed boundaries**:
   - `third_party/norma/agentcore.NewSession` must remain fail-closed (`Tools == nil` yields an empty toolset; never auto-inject `Monitor` without `Bash`).
   - Propagate structured `*llm.APIError` across `norma/llm`, `agent/provider.go`, `llmpool`, and compaction overflow detection (`errors.As` first).
   - Keep `guard.Guard` scope/SSRF enforcement and `prove_goal` quantitative checks in Go validators, backed by isolated evaluation (`agent/evaluator.go` / `agent/retester.go`).
4. **Skills supply-chain pins**:
   - `skills/api-recon/SKILL.md` must keep `npm ci --ignore-scripts`; never commit `skills/**/node_modules/`.
   - `skills/playwright-cli/SKILL.md` must keep pinned `@playwright/cli@x.y.z` (never `@latest`).
   - `third_party/norma/tool/ripgrep.go` keeps `NORMA_RIPGREP_INSTALL=1` opt-in and pinned `@vscode/ripgrep`.

## Verification

```bash
go build ./...
ARTEX_CONFIG=/dev/null go test -race -count=1 ./agent/... ./llmpool/... ./llmrec/... ./sidequestion/...
make test-norma
```
