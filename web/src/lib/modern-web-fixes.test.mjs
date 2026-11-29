import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

const readWeb = (rel) => readFileSync(new URL(`../${rel}`, import.meta.url), "utf8");

test("MWG-H1: shared isImeComposing checks isComposing and Safari keyCode 229 and guards Enter handlers", () => {
  const sendMode = readWeb("lib/chat-send-mode.ts");
  assert.match(sendMode, /export function isImeComposing\b/);
  assert.match(sendMode, /isComposing/);
  assert.match(sendMode, /keyCode === 229/);

  for (const rel of [
    "app/(main)/chat/page.tsx",
    "app/(main)/function/tasks/page.tsx",
    "app/(main)/function/tasks/detail/_tabs/overview-tab.tsx",
    "app/(main)/function/workspace/page.tsx",
    "app/(main)/function/sync/page.tsx",
    "app/(main)/system/skills/page.tsx",
    "components/asset-dsl-search.tsx",
    "components/approval-records.tsx",
  ]) {
    const src = readWeb(rel);
    assert.match(src, /isImeComposing/, `${rel} must use isImeComposing on custom Enter handlers`);
  }

  const sideWs = readWeb("components/side-question-workspace.tsx");
  assert.match(sideWs, /useChatSendMode/);
  assert.match(sideWs, /shouldSubmitOnKey/);
  assert.match(sideWs, /!side\.snapshot\?\.available/);
});

test("MWG-H2: login terms scroll container is keyboard-focusable and auth layouts avoid fixed h-dvh clipping", () => {
  const login = readWeb("app/(auth)/login/page.tsx");
  assert.match(login, /ref=\{termsBodyRef\}[\s\S]{0,200}tabIndex=\{0\}/);
  assert.match(login, /autoComplete="username"/);
  assert.doesNotMatch(login, /disabled=\{loading \|\| !password \|\| !agreed\}/);
  assert.match(login, /min-h-dvh/);
  assert.doesNotMatch(login, /\/logo\.png/);

  const setup = readWeb("app/(auth)/setup/page.tsx");
  assert.match(setup, /min-h-dvh/);
  assert.doesNotMatch(setup, /\/logo\.png/);
});

test("MWG-H3: SheetContent wires radixOverlayWasOpenAtPointerDown guard against accidental drawer close", () => {
  const sheet = readWeb("components/ui/sheet.tsx");
  assert.match(sheet, /radixOverlayWasOpenAtPointerDown/);
  assert.match(sheet, /onInteractOutside/);
  assert.match(sheet, /data-slot='sheet-overlay'|data-slot="sheet-overlay"/);
});

test("MWG-H4: service asset links enforce http/https allowlist and target=_blank uses noopener noreferrer", () => {
  const assets = readWeb("app/(main)/function/assets/page.tsx");
  assert.match(assets, /safeHttpUrl/);
  assert.match(assets, /protocol === "http:"/);
  assert.match(assets, /protocol === "https:"/);
  assert.match(assets, /rel="noopener noreferrer"/);

  const md = readWeb("components/markdown.tsx");
  assert.match(md, /rel="noopener noreferrer"/);

  const updateCard = readWeb("app/(main)/system/settings/_components/update-card.tsx");
  assert.doesNotMatch(updateCard, /target="_blank"[^>]*rel="noreferrer"/);
});

test("MWG-H5/M6/L2: globals.css drops dead data-print-root hide rule, declares color-scheme, and respects reduced motion", () => {
  const css = readWeb("app/globals.css");
  assert.doesNotMatch(css, /body > \*:not\(\[data-print-root\]\)/);
  assert.match(css, /color-scheme:\s*light/);
  assert.match(css, /color-scheme:\s*dark/);
  assert.match(css, /prefers-reduced-motion:\s*reduce/);
});

test("MWG-H6/M5: keyboard activation, localized Cmd+J search, SortableHead ARIA, and no raw window.confirm", () => {
  for (const rel of [
    "app/(main)/system/mcp/page.tsx",
    "app/(main)/system/notify/page.tsx",
    "app/(main)/function/traffic/page.tsx",
    "app/(main)/function/commands/page.tsx",
    "app/(main)/function/llm-records/page.tsx",
    "app/(main)/function/sync/page.tsx",
    "app/(main)/system/skills/page.tsx",
  ]) {
    const src = readWeb(rel);
    assert.match(src, /tabIndex=\{0\}/, `${rel} must provide keyboard focus on interactive rows/cards`);
    assert.match(src, /onKeyDown/, `${rel} must handle keyboard activation`);
  }

  for (const rel of [
    "app/(main)/function/workspace/page.tsx",
    "app/(main)/system/intercept/assets/page.tsx",
    "app/(main)/system/skills/page.tsx",
  ]) {
    const src = readWeb(rel);
    assert.doesNotMatch(src, /window\.confirm\(/, `${rel} must use localized AlertDialog instead of window.confirm`);
  }

  const search = readWeb("app/(main)/_components/sidebar/search-dialog.tsx");
  assert.match(search, /uiText\(item\.label\)/);
  assert.match(search, /value=\{`\$\{uiText\(item\.group\)\}/);

  const sortable = readWeb("components/ui/sortable-head.tsx");
  assert.doesNotMatch(sortable, /aria-sort="none"|:\s*"none"/);
});

test("MWG-M1/M2/M3/M6/L1/CR-WEB-05: perf guards, HTTP LAN clipboard, PreferencesStore Toaster, semantic Markdown, inline mock env", () => {
  const httpCode = readWeb("components/http-code-block.tsx");
  assert.match(httpCode, /useMemo/);
  assert.match(httpCode, /content-visibility:auto/);
  assert.match(httpCode, /z-10/);

  const logs = readWeb("app/(main)/system/logs/page.tsx");
  assert.match(logs, /requestAnimationFrame/);
  assert.match(logs, /content-visibility:auto/);

  const transcript = readWeb("components/transcript.tsx");
  assert.match(transcript, /useMemo/);
  assert.match(transcript, /motion-safe:animate-bounce/);

  const approval = readWeb("components/approval-records.tsx");
  assert.doesNotMatch(approval, /navigator\.clipboard\.writeText/);
  assert.match(approval, /copyText/);

  const graph = readWeb("components/exploration-graph.tsx");
  assert.doesNotMatch(graph, /navigator\.clipboard\?\.writeText/);
  assert.match(graph, /copyText/);
  assert.match(graph, /motion-safe:animate-ping/);

  const utils = readWeb("lib/utils.ts");
  assert.match(utils, /previousFocus\?\.focus\(\{\s*preventScroll:\s*true\s*\}\)/);

  const sonner = readWeb("components/ui/sonner.tsx");
  assert.doesNotMatch(sonner, /from "next-themes"/);
  assert.match(sonner, /usePreferencesStore/);

  const layout = readWeb("app/layout.tsx");
  assert.match(layout, /name="color-scheme"/);

  const md = readWeb("components/markdown.tsx");
  assert.match(md, /<h2\b/);
  assert.match(md, /<h3\b/);

  const api = readWeb("lib/api.ts");
  assert.match(api, /if\s*\(\s*process\.env\.NEXT_PUBLIC_MOCK === "1"\s*\)/);
});
