# Subsystem Contract: Web UI & Hard Verification Gates

**Scope**: `web/`, `lefthook.yml`

## Non-Negotiable UI/UX Product Semantics

Apply Chrome `modern-web-guidance` checks **non-destructively**:

- Preserve CJK/IME safety (`isComposing || keyCode === 229`) on all Enter-to-submit inputs.
- Keep scroll regions keyboard-focusable, enforce WCAG AA light-mode contrast (`0` axe-core violations, `100/100` Lighthouse Accessibility & Best Practices), guard `Sheet` overlay-close interactions, and restrict rendered asset links to `http:`/`https:`.
- Preserve dark-mode aesthetics (`:root:not(.dark)` scoped light fixes) and stored user preference keys (`fontOptions`).
- Keep UI locale declarative (default `zh-CN`), translating only app-owned UI text while preserving user data and raw security evidence verbatim.

## Deterministic Engineering Boundaries (Enforced by CI)

1. **Biome & TypeScript zero-error baseline**: `npx --no-install biome check` exits `0` with `noExplicitAny: error` and `0` errors; `tsc --noEmit` exits `0`; no dead `eslint-disable` comments or unapproved `biome-ignore` additions.
2. **Go ↔ TS DTO contract**: Core interfaces in `web/src/lib/types.ts` stay synchronized with `server/dto.go` via `web/scripts/check-dto-contract.mjs` (no drifted fields such as `last_activity` vs `last_activity_unix`).
3. **Single network/stream/polling boundaries**: Route all HTTP calls through `web/src/lib/api.ts`, SSE subscriptions through the shared EventSource helper, and periodic polling through `startVisibilityPoll`.
4. **Strict i18n & static export budgets**: `web/scripts/i18n-audit.mjs` fails non-zero on missing keys, untranslated JSX text, hardcoded CJK attributes/templates, hardcoded `.toLocale*("zh-CN")`, or CJK strings in `en.json`. Non-mock static builds (`npm run build:static && node scripts/audit-static-export.mjs --require-no-mock`) enforce zero mock leakage and static size budgets.
5. **Behavior-driven tests**: Test exported logic under `web/src/lib/` and rendered DOM/layout invariants instead of source-regex matching or `vm.runInNewContext` AST slicing.

## Verification

```bash
make lint-web
make typecheck
make test-web
make check-dto-contract
make audit-static
make audit-ui
```
