# Norma runtime dependency patch

## Anthropic Opus sampling parameters (2026-11-18)

Local protocol adaptation discovered through bradleyXIE's
[RuoJi6/ARTEX PR #164](https://github.com/RuoJi6/ARTEX/pull/164), reviewed at
exact head `369f21f89fdb4aebc94b4271bcb2fb3792ad9380`.
The protocol reference is Anthropic's
[Opus migration guide](https://platform.claude.com/docs/en/models/opus-5-5/migration-guide),
which documents removal of sampling parameters starting with Opus 4.7.

- `llm/anthropic.go` omits `temperature` at the shared Stream/Complete JSON
  serialization boundary for the exact model IDs `claude-opus-4-7` and
  `claude-opus-4-8`. The original request, provider configuration, thinking
  overrides (including `disabled`) and reasoning effort retain their values.
  Other model IDs and both OpenAI providers retain their existing behavior.
- `llm/anthropic_sampling_test.go` executes the production body serializer
  with declared inputs for streaming and nonstreaming requests, zero/nonzero
  temperature, thinking overrides, old/unknown model IDs and source immutability.
  No external model calls or simulated providers are used.

The source PR supplies discovery context; its provider wrapper implementation
is not copied into this patch. This local change introduces no wrapper,
provider interface, model alias inference or future-version comparison.
The retained Norma baseline, original hashes and license provenance remain
unchanged. Live provider acceptance is outside this regression's scope.

## OpenAI-compatible usage aliases and snapshots

Adapted from lin9527ya's Norma commit
[`f46fa0dd`](https://github.com/lin9527ya/Norma/commit/f46fa0dde683bca3a2e9553df633e5b0561912a7),
under Apache-2.0, verified from LICENSE at that exact commit. GitHub compare
records the vendored `320ae329` base as its merge base (17 ahead, 0 behind).
The [DeepSeek API reference](https://api-docs.deepseek.com/api/create-chat-completion/)
documents `prompt_cache_hit_tokens` as the cache-read count. OpenAI documents a
[final full usage chunk](https://developers.openai.com/api/reference/resources/chat/subresources/completions/streaming-events);
partial snapshot merging provides compatibility with gateways that split it.

- Decode canonical cache reads first, then DeepSeek `prompt_cache_hit_tokens`,
  then the optional `opencode.tokens.cache_read` extension. A present canonical
  zero wins. Malformed or negative optional aliases are ignored independently;
  existing canonical integer handling, including negative values, is retained.
- Merge gateway partial cumulative usage by field presence: omitted/null fields
  preserve their prior value; explicit zero and downward corrections replace it.
  OpenAI's documented final full usage chunk remains supported. Stream-local
  state emits the final snapshot once. Anthropic's signed-delta path is unchanged.
- Declared JSON tests execute production nonstream and streaming parsers for
  alias precedence, invalid extensions, partial/repeated/null/zero/corrected
  snapshots and independent stream state. No provider traffic is simulated.

This is the runtime dependency closure ARTEX uses from the official
`github.com/Autumn-27/norma v0.4.3`, commit
`320ae32989da97dd91469bb89164cbfe87d83d5d` (annotated tag
`09c5cab1bc085b2f5d9966e861c2f07abb2467f2`). No RC application/module was imported.
`UPSTREAM-SHA256.json` records the original bytes of every retained upstream file,
including the original bytes of files changed here. Runtime packages not in
ARTEX's dependency closure, command binaries, examples, README and unrelated
upstream tests are omitted. There are no runtime embed assets in this version.

The v0.4.3 tag contains no LICENSE or NOTICE. The included `LICENSE` is the
official project's Apache-2.0 license (Copyright 2026 Autumn-27), fetched from
commit `70d12d96de11030137b968e7637385fb09529109`, blob
`52e2373e0ab621b7ca99ef3e26bec7eb2e70897c`. That commit descends from v0.4.3
(compare ahead 12, behind 0, merge base equal to the v0.4.3 commit).
It is explicitly a later upstream license document, not a file shipped in that tag.

The bounded changes and regression tests derived from RuochenPan (RC-CHN)'s
ARTEX fork are covered by the source fork's AGPL-3.0 license, reproduced in
`PATCH-LICENSE`; ARTEX remains AGPL-3.0. Original source links:

- https://github.com/RC-CHN/ARTEX/commit/956abad73e9f88cd9f4dcc37036af4344bf2f3ba
  — adapted `noaadapter/project.go`, `session.go`, `exchange_order_test.go`.
  Defers synthetic summaries past surviving original-message/tool spans, and
  stores that same ordered view for model reference resolution.
- https://github.com/RC-CHN/ARTEX/commit/568ad83a2e5978ec2546434c832bc6076ae86bce
  — adapted `llm/openai.go`, `sanitize_test.go`. Validates results only in the
  immediately following continuous tool run, once per nonempty call ID, and
  encodes legitimate empty tool results as `content:""`.

Local extensions: the send guard preserves its input; tests verify source
immutability, real localhost Stream/Complete encoding, restore and model-ref
alignment. `continuity_helpers_test.go` extracts only required upstream test
helpers; `continuity_wire_test.go` is a local regression. No reasoning/signature, provider selection or token sizing behavior was upgraded.
The subsequent bounded interruption repair is documented below.

Additional local safety repair: `llm/openai.go` and `llm/anthropic.go` use
a single existing slice length for initial capacity instead of adding lengths.
This removes unchecked allocation-capacity arithmetic (CodeQL allocationoverflow)
while append preserves output order/content and Anthropic merge source immutability.
This repair is local ARTEX work, separate from the attributed RC-derived changes.

Retained upstream tests cover provider encoders (OpenAI, Responses, Anthropic),
thinking placeholders/overrides, boundary pairing, projection/reassembly,
Session initialization and state persistence. Noa's unrelated pacing, long-session
capacity and retry tests are not presented as passing: the full original v0.4.3
`llm`, `noa`, `noaadapter` test run has the following independently reproduced
failures on untouched commit `320ae32989da97dd91469bb89164cbfe87d83d5d`:

- `TestDoStreamHonorsConfiguredRetries`: nil HTTPClient panic. Fixed and
  restored on 2026-12-09 (see "Typed provider errors ..." below).
- `TestAdaptiveGrowthTracksTheWindow`: equal growth floor/cap prevent adaptation.
- `TestSuppressionReleaseFitsInsideTheWindow`: suppression growth threshold
  exceeds the small-window pressure band.
- `TestLongSessionStaysBounded`: last-ten-turn token peak exceeds the bound.
- `TestLongSessionWithPartiallyCompliantModel`: view token peak exceeds window.
- `TestOverflowLearningIsWiredIn`: armed floor follows configured rather than
  provider-reported window. Fixed and restored on 2026-12-09 (see below).
- `TestTierTwoIsUnreachableOnSmallWindows`: its limitation assertion fails
  because tier two does fire.

These unrelated tests are omitted from this bounded replacement; no unrelated
runtime repair is claimed. A passing retained suite does not establish that the
complete upstream suite passes. The complete omitted-test list is in the manifest.

Root `go test ./...` does not enter nested modules. CI must explicitly run:

```sh
(cd third_party/norma && go test -race -count=1 ./...)
```

Maintenance boundary: review the production files documented here against the
original hashes. Upgrade by restoring exact official source, reconsidering each
patch against the new version, and rerunning retained tests and ARTEX tests.
Remove the replacement once an official release carries equivalent fixes.
Do not treat this directory as a general independent Norma fork.


## Interrupted streaming tool input (round 21)

Adapted from RuochenPan (RC-CHN), commit
[`05a861856c69ddbbf4b904680ea984ca2757519f`](https://github.com/RC-CHN/ARTEX/commit/05a861856c69ddbbf4b904680ea984ca2757519f),
2026-10-16, under the same AGPL-3.0 `PATCH-LICENSE` boundary. The original
v0.4.3 baseline and all original-file hashes above remain unchanged. No newer
Norma module, application lifecycle or UI patch was imported.

- `harness/query.go` / `event.go`: an error or cancellation does not complete
  the tool input currently being generated, even when its JSON is valid.
  Raw input is available only as terminal diagnostics and is absent from
  executable/replayable history. Previously dispatched calls and receipts are
  recorded together; reactive overflow recovery is disabled after dispatch
  to avoid automatically repeating possible effects. Usage and error reasons
  are retained. Legitimate successful empty arguments still become `{}`.
- Local adaptations in `harness/streaming.go` / `tools.go`: each executor owns
  a child tool context, canceled on stream failure or consumer exit; queued
  tools do not start after cancellation. Actual completed results are retained.
  Active calls without an observed result receive an explicit **outcome unknown**
  interruption receipt, while queued calls receive a **not invoked** receipt.
  `Event.ToolResultDisposition` distinguishes actual, interrupted and not-invoked
  receipts without parsing their text; ARTEX capture uses it to avoid describing
  a synthetic receipt or actual error as a successful tool return. Permissions
  and tool hooks also receive that child context. Late returns cannot overwrite
  terminal receipts. This does not prove that an external side effect stopped;
  a tool or callback that ignores context may continue.
- Additional local adaptations: preserve tool-injected `Extra` guidance, and
  remove only the last unfinished tool block by position, so an empty/repeated
  provider call ID cannot erase an earlier dispatched block.
- `harness/stream_interruption_test.go` uses only synthetic providers/tools.
  It covers empty/partial/valid-but-unclosed input, provider errors, cancellation,
  silent cancellation, late events, actual successful results, running/queued/
  unfinished calls in one turn, late-write protection, recorder and usage,
  waiting-approval cancellation, no post-dispatch retry or settlement,
  safe pre-dispatch compaction recovery,
  successful empty arguments, normal token budget completion, duplicate IDs,
  and the existing API projection's tool-pair continuity.

The v0.4.3 normalized stream API has no explicit per-tool block-end event.
This repair retains its existing successful boundary convention (the next
non-input event or clean iterator end). It does not add provider protocol
validation for a silent non-canceled EOF or change completed `max_tokens`
handling. The retained nested-module suite and ARTEX regressions must both run.

## Tool output and file/search memory (round 25)

Adapted from RuochenPan (RC-CHN), commit
[`d2b11ab3674f426a6f9044ce96be40c6736a1a0a`](https://github.com/RC-CHN/ARTEX/commit/d2b11ab3674f426a6f9044ce96be40c6736a1a0a),
2026-10-19, under AGPL-3.0 in `PATCH-LICENSE`. The original v0.4.3 baseline,
`UPSTREAM-SHA256.json`, and both license documents remain unchanged. The source
commit's LICENSE bytes match `PATCH-LICENSE` (SHA-256
`0d96a4ff68ad6d4b6f1f30f713b18d5184912ba8dd389f86aa7710db079abcb0`).

- `tool/capture_writer.go` / `bash.go`: synchronous Bash captures bounded head
  and tail while optionally streaming complete output to disk. Output formatting,
  combined stdout/stderr, exit and timeout reporting follow the existing Capture
  contract. Incomplete artifacts are removed after write/close failure, and the
  ordinary truncation notice is returned. Exclusive file creation avoids replacing
  an existing artifact. Managed background commands keep their existing file/tail
  behavior.
- `tool/helpers.go`: spill strings through `io.WriteString`, avoiding a complete
  byte-slice copy. `CaptureToolOutput` and `harness/tools.go` retain Read's bounded
  line-pagination allowance and continuation notice through the final runtime cap.
- `tool/files.go`: independently adapt Read to buffered line traversal, keeping
  at most one truncated line and one output page. Binary detection still inspects
  the first 8000 bytes. Offsets, line numbers, trailing empty lines and the 2000-byte
  per-line cap retain v0.4.3 semantics. A first line larger than a very small output
  budget is returned whole (within the per-line cap), so the continuation offset
  advances. Context cancellation is checked between input fragments. Read still
  uses its existing line offset API; a high offset scans earlier lines and callers
  must account for concurrent file changes. No version token or byte-offset API
  is introduced.
- `tool/search.go`: stream non-multiline counts/file matches without retaining
  complete files or match-index arrays; ordered multiline spans advance through
  file lines once; ordered context windows merge directly. Glob patterns compile
  once per walk. Content/multiline search retains whole-file storage, and a single
  long line remains uncapped for regular-expression correctness.
- `tool/ripgrep.go`: retain only the requested page while counting the exact
  remaining results. Unlimited pages and selected very long lines retain their
  existing memory requirements. Ripgrep uses the caller's context; cancellation
  returns to the caller without beginning a Go fallback scan. The Go backend
  checks cancellation during traversal, line counting and match processing.
- `tool/ls.go` / `tool/tool.go`: use existing directory order for directory-first
  listing and a builder for multi-block result flattening.

`tool/performance_test.go` benchmarks actual Read/Go-search calls on a fixed
8,400,000-byte text file and actual `cat` subprocess output. Baselines were run
before the production changes. `tool/performance_compatibility_test.go` compares
real file fixtures with the previous read/search rules and exercises real command
artifacts, stderr/exit status, timeout/cancellation, disk failure, and installed
ripgrep pagination/cancellation. These measurements are local ARTEX evidence,
not a reproduction of the source fork's benchmark results. No source `file_commit`,
CAS, output-receipt, runner, or application-lifecycle implementation is imported.

## Monitor process environment (round 26)

Local ARTEX adaptation: `tool/monitor.go` forwards the existing `ToolContext.Env`
to `SpawnSpec.Env`, matching Bash and interactive shell environment propagation.
ARTEX defines its default server-secret masks in the host package; Norma retains
its extra-environment contract and contains no ARTEX-specific secret names.
Real controlled Monitor process coverage is in ARTEX's agent environment tests.

## Anthropic streaming usage snapshots (round 34)

Adapted from sharenjun's ARTEX commit
[`5ce2fc9d`](https://github.com/sharenjun/ARTEX-main/commit/5ce2fc9d670180711a577ad07baca755a5922691),
under AGPL-3.0. The exact source commit's license was verified; the original
Norma v0.4.3 source hashes and Apache-2.0 license provenance remain unchanged.

- `llm/anthropic.go`: maintain a usage snapshot inside each Stream iterator
  invocation. Present fields replace their previous values; omitted or null
  fields retain them, and explicit zero is authoritative. Normalize before and
  after the update and emit signed differences for the existing additive
  `Usage`/`Accumulator` consumers. Repeated cumulative output or late input/cache
  corrections therefore converge to the latest observed snapshot.
- Retain nonstream normalization, content/stop events, transport, capture and
  cancellation behavior. The existing application policy excludes initial
  `message_start` output and waits for a later output snapshot. This policy is
  distinct from the official SDK, which retains initial output; a start-only
  interrupted stream still records zero output under this compatibility policy.
- `llm/anthropic_usage_test.go` executes the production decoder and accumulator
  on declared protocol inputs, including the official stream example,
  cumulative/repeated snapshots, late cache/input fields, explicit zero, null,
  downward corrections, independent snapshots and unchanged content events.
  These tests exercise protocol transformation without a simulated provider or
  HTTP response server. Live provider billing and multi-message concatenation
  within one Stream remain outside this validation.

References: [official streaming event contract](https://platform.claude.com/docs/en/build-with-claude/streaming)
and [official optional cumulative usage fields](https://github.com/anthropics/anthropic-sdk-python/blob/main/src/anthropic/types/message_delta_usage.py),
read on 2026-10-28. Run both the retained nested-module suite and ARTEX's consumers.

## OpenAI-compatible tool signatures and indexed streams (2026-11-03)

Adapted from heonjinjeong's
[`6a8abc7`](https://github.com/Autumn-27/norma/commit/6a8abc786c2f8c25b19505cb7c411cc6fdc9a90a)
and Autumn-27's
[`6fce368`](https://github.com/Autumn-27/norma/commit/6fce368e13f3206510a4540f5104c1969f211ae4)
and [`a6254c4`](https://github.com/Autumn-27/norma/commit/a6254c4bec2cec97ded34f1938224ed9e6d7b67e).
The source LICENSE at the first commit is Apache-2.0, blob
`52e2373e0ab621b7ca99ef3e26bec7eb2e70897c`. The recorded v0.4.3 baseline
and its original hashes continue to identify the retained source tree.

- `llm/types.go`, `provider.go`, `openai.go`, and `accumulate.go` preserve opaque
  `extra_content.google.thought_signature` on its tool block. Explicit optional
  tool indexes distinguish index zero from legacy sequential events and route
  interleaved arguments and early or late signature metadata to the correct call.
- `harness/query.go` buffers indexed tool calls until the stream completes
  successfully. Cancellation and errors retain raw diagnostics while excluding
  unfinished calls from execution and replay. Legacy sequential calls retain
  their existing completion boundaries. Metadata events keep tool inputs open.
- `llm/anthropic.go` creates outbound copies with Gemini tool metadata removed.
  Thinking signatures remain available to Anthropic. `noaadapter/project.go`
  preserves tool signatures through projection and clears them when valid
  rewritten arguments replace the signed input.
- The application classifies tool signature events as pre-output metadata, so
  its safe retry/failover window closes when actual content or a tool start arrives.

Regression tests use the production decoders, accumulator, encoder, streaming
buffer and NOA projection with declared protocol inputs. JSON history roundtrips,
parallel call association and interruption handling are covered alongside the
retained Anthropic cumulative usage suite. Live Gemini API acceptance remains
unverified. The protocol reference is Google's
[OpenAI compatibility documentation](https://ai.google.dev/gemini-api/docs/openai).

## Shared effective API base URL (2026-11-05)

`llm.ResolveBaseURL` exposes the existing provider-specific environment and
public-default URL resolution. `NewProvider` consumes the same function; an
explicit nonempty URL retains its exact existing value. The host uses this
resolution to bind stored credentials to the actual connection-test and model
discovery target. API key, API version, caller-supplied HTTP client, retry and
rate-limit behavior retain their existing contracts. This is a local extraction
of the retained Apache-2.0 implementation; the upstream version and original
`UPSTREAM-SHA256.json` remain unchanged.

## Go 1.27 JSON engine

The local module minimum is Go 1.27.4, matching ARTEX and the retained proxy
module. The standard `encoding/json` API uses Go 1.27's v2 engine with v1
compatibility semantics. JSON tags, raw-message handling, provider encoders,
decoders and the recorded upstream baseline remain unchanged. This module
metadata adjustment does not upgrade the retained SDK or rewrite its JSON API.

## WebFetch dynamic ProxyFunc and socks5h mapping (2026-12-01)

Adapted from lin9527ya's Norma commit
[`53e2c5f9`](https://github.com/lin9527ya/Norma/commit/53e2c5f9), under
Apache-2.0 (`52e2373e0ab621b7ca99ef3e26bec7eb2e70897c`).

- `tool/webfetch.go` and `agentcore/agentcore.go` add `ProxyFunc` (backed by a
  bounded 8-entry client cache that closes idle connections on eviction) and
  `parseFetchProxyURL` mapping `socks5h://` to `socks5://`.
- Existing fail-closed invalid-proxy error handling (`newFetchClient`) and
  absence of direct no-proxy fallback are retained. `tool/webfetch_test.go`
  covers `ProxyFunc` dynamic proxy switching and `socks5h://` mapping.

## Opt-in pinned ripgrep auto-install (2026-12-02)

Adapted from klinux's PR
[`klinux/artex-norma#1`](https://github.com/klinux/artex-norma/pull/1) and
BaaRai's PR [`BaaRai/ARTEX#763`](https://github.com/BaaRai/ARTEX/pull/763),
preserving the `PATCH-LICENSE` Apache-2.0 / MIT boundary.

- `tool/ripgrep.go`: pins `ripgrepNpmPkg = "@vscode/ripgrep@1.15.9"` and
  requires explicit `NORMA_RIPGREP_INSTALL=1` (while continuing to honor
  `NORMA_RIPGREP_NO_INSTALL=1`) before invoking `npm install -g` at runtime.
  When `rg` is absent on `PATH` and opt-in is not set, Norma falls back to its
  pure-Go grep implementation with no network side effects.
- `tool/ripgrep_test.go` verifies opt-in gating and pinned package metadata.

## Typed provider errors, fail-closed tools, opt-in nudges, tool-aware noa prompt (2026-12-09)

Local ARTEX work (no external source). `UPSTREAM-SHA256.json` is updated in
lockstep to record the restored upstream test files, new local files, and
changed production paths.

- Typed LLM error boundary. New `llm/errors.go`: `ErrorKind`, `APIError`
  (`Provider`, `StatusCode`, `Code`, `Type`, `Message`, `Body`, `Kind`, `Err`),
  `AsAPIError`, `ClassifyFields`, `Classify`, `IsQuotaExhaustedText`,
  `NewHTTPError`. `APIError.Error()` keeps the legacy text byte-for-byte
  (`<provider>: status <N>: <trimmed body>`, or `<provider>: <message>` in-band).
  `ClassifyFields` uses structured code/type first, then status, then message
  phrases; quota codes never win under 401/403/5xx. `Classify` trusts an
  `APIError` and is the only place that parses legacy `status NNN` text for
  untyped errors. `IsQuotaExhaustedText` carries the host's previous
  quota-message semantics verbatim. `llm/retry.go` returns `NewHTTPError` for
  non-200 responses and falls back to the built-in default client when
  `Config.HTTPClient` is nil (previously a panic). In-band errors in
  `anthropic.go` (Complete and stream), `openai.go` (Complete) and
  `openai_responses.go` (Complete and stream) are typed and decode code/type;
  the Responses stream also reads `response.failed`'s `response.error` and the
  root `code`/`message` of an `error` event (previously reported as the
  generic "stream error").
- `compaction.IsOverflow` delegates to `llm.Classify`. `noaadapter`
  `Compactor.IsOverflow` uses it and records the provider-reported window
  (`overflowWindowFromError`: `APIError.Message`, then `Body`, then error text)
  so `Reactive` arms against that window rather than the configured one.
- `agentcore.NewSession` is fail-closed: nil `Options.Tools` yields no base
  tools unless new `Options.UseDefaultTools` is true. Background-task tools
  (TaskOutput/TaskStop/TaskList/Monitor) and the task manager are added only
  when the final toolset contains `Bash` and background tasks are enabled.
  NewSession no longer appends into the caller's `Tools` backing array.
- New opt-ins `Options.TokenBudgetNudges` / `Options.TodoReminders`, mirrored on
  `harness.QueryInput`. Default off: `TokenBudget > 0` alone no longer injects
  the 90% keep-working nudge and non-nil `Todos` alone no longer injects the
  todo reminder. The two existing `harness/stream_interruption_test.go` cases
  that set `TokenBudget` now also set `TokenBudgetNudges` to keep their path.
- noa archive guidance names only registered tools. `noa.Sections.Tools` and
  `noa.NudgeSections.Tools` (new `noa/archive_access.go`,
  `HowToCompressRulesFor`): Grep present gives the Grep example, else Bash gives
  `Bash(command="grep -rn 'refresh token' <archive root>")`; Read present gives
  Read, else Bash `cat`; neither Read nor Bash says the archives exist on disk
  but are not readable in this session, with no tool names. A nil list keeps
  the legacy text, so `BuildSystemPrompt(Sections{})` and `HowToCompressRules`
  are byte-identical. `noaadapter.Enable` renders from `opts.Tools` at Enable
  time (resolving nil Tools plus `UseDefaultTools` to `tool.DefaultTools()`
  first) and passes the same names to nudges.
- `tool/shell_session.go`, `tool/task.go`: whitespace-only gofmt (Go 1.27)
  comment alignment so `gofmt -l .` is clean; no code change.

Tests added: `llm/errors_test.go`, `agentcore/agentcore_test.go`,
`harness/opt_in_nudges_test.go`, `noa/archive_access_test.go`,
`noaadapter/enable_tools_test.go`.

Upstream tests restored byte-identical from the Go module proxy
(`github.com/Autumn-27/norma@v0.4.3`, origin hash
`320ae32989da97dd91469bb89164cbfe87d83d5d`):

- `llm/retry_config_test.go` (sha256 `a9c29a2c8111897d68d0e4c4338c4bbfef570c3577f96b6d070e9a0e3a159efe`),
  including `TestDoStreamHonorsConfiguredRetries`.
- `llm/openai_empty_retry_test.go` (sha256 `d439376048da4d44116fbffa3b5f927fd156eb4262fd73794cdd5df6a631244c`),
  which defines `emptyStop` used by `retry_config_test.go`.
- `noaadapter/overflow_test.go` (upstream sha256 `655ad57592f946536868c08489fc56346faf3f3f13af23873573789aee156696`,
  with a 1-line local hardening replacing upstream `t.Skip` on `floor == 0`
  with `t.Fatal` so reactive-disarm regressions cannot pass silently),
  including `TestOverflowLearningIsWiredIn`.

The manifest lists these three under `restored_upstream_tests` (removed from
`omitted_upstream_tests`) and records the new local files and changed
production paths above. Still omitted and still failing when
re-run against this tree: `TestAdaptiveGrowthTracksTheWindow`,
`TestSuppressionReleaseFitsInsideTheWindow` (`noa/pacing_test.go`),
`TestLongSessionStaysBounded`, `TestLongSessionWithPartiallyCompliantModel`
(`noaadapter/longsession_test.go`), `TestTierTwoIsUnreachableOnSmallWindows`
(`noaadapter/tiering_test.go`).

Follow-up in the same change: `llm.Classify`'s legacy-text fallback decodes the
body after `status NNN:` with the same parser as `NewHTTPError`, so an untyped
`"<prefix>: status 400: {"code":"invalid_prompt"}"` keeps its structured
code; the content-policy phrase list is the four exact refusal codes
(`cyber_policy`, `content_policy_violation`, `invalid_prompt`, `content_filter`)
without looser words, matching the host's previous refusal matcher.
