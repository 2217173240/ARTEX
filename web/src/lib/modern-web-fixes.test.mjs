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

test("MWG-H3: SheetContent and DialogContent wire preventDismissUnlessOverlayClick guard against accidental close", () => {
  const sheet = readWeb("components/ui/sheet.tsx");
  assert.match(sheet, /preventDismissUnlessOverlayClick/);
  assert.match(sheet, /onInteractOutside/);
  assert.match(sheet, /"sheet-overlay"/);

  const dialog = readWeb("components/ui/dialog.tsx");
  assert.match(dialog, /preventDismissUnlessOverlayClick/);
  assert.match(dialog, /onInteractOutside/);
  assert.match(dialog, /"dialog-overlay"/);
});

test("MWG-H4: service asset links enforce http/https allowlist and target=_blank uses noopener noreferrer", () => {
  const assets = readWeb("app/(main)/function/assets/page.tsx");
  assert.match(assets, /safeHttpUrl/);
  assert.match(assets, /protocol === "http:"/);
  assert.match(assets, /protocol === "https:"/);
  assert.match(assets, /rel="noopener noreferrer"/);

  const md = readWeb("components/markdown.tsx");
  assert.match(md, /rel="noopener noreferrer"/);
  assert.match(md, /sameOriginImageSrc/);
  assert.match(md, /httpHref/);
  assert.match(md, /img:\s*\(/);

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
  const mcpKeyboard = readWeb("app/(main)/system/mcp/page.tsx");
  assert.match(mcpKeyboard, /<button[\s\S]{0,120}type="button"[\s\S]{0,120}onClick=\{\(\)\s*=>\s*openEdit\(s\)\}/, "system/mcp/page.tsx must expose a native <button> for card edit activation");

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

test("LH-01..LH-06: Lighthouse & axe-core accessibility and light-mode contrast fixes", () => {
  // LH-01: AccountSwitcher wraps Avatar in native <button>; MentionTextarea declares role="combobox".
  const accountSwitcher = readWeb("app/(main)/_components/sidebar/account-switcher.tsx");
  assert.match(accountSwitcher, /<button[\s\S]{0,200}aria-label=\{uiText\("账号菜单"\)\}[\s\S]{0,200}<Avatar/);

  const mention = readWeb("components/mention-textarea.tsx");
  assert.match(mention, /<Control[\s\S]{0,200}role="combobox"/);

  // LH-02: Unnamed SelectTriggers across chat, tasks, traffic, settings carry discernible labels.
  const chat = readWeb("app/(main)/chat/page.tsx");
  assert.match(chat, /<SelectTrigger[^>]*aria-label=\{uiText\("选择 Agent"\)\}/);

  const tasks = readWeb("app/(main)/function/tasks/page.tsx");
  assert.match(tasks, /<SelectTrigger[^>]*aria-label=\{t\("按任务状态筛选"\)\}/);
  assert.match(tasks, /<SelectTrigger[^>]*aria-label=\{t\("按任务分类筛选"\)\}/);
  assert.match(tasks, /<SelectTrigger[^>]*aria-label=\{t\("按归档处理状态筛选"\)\}/);

  const traffic = readWeb("app/(main)/function/traffic/page.tsx");
  assert.match(traffic, /<SelectTrigger[^>]*aria-label=\{uiText\("按请求方法筛选"\)\}/);
  assert.match(traffic, /<SelectTrigger[^>]*aria-label=\{uiText\("每页条数"\)\}/);
  assert.match(traffic, /<SelectTrigger[^>]*aria-label=\{uiText\("按状态码筛选"\)\}/);

  const settings = readWeb("app/(main)/system/settings/page.tsx");
  assert.match(settings, /<Label htmlFor="web-search-backend"/);
  assert.match(settings, /<SelectTrigger[^>]*id="web-search-backend"[^>]*aria-label=\{uiText\("搜索来源"\)\}/);

  // LH-03: Findings view Tabs mount matching TabsContent panels; FindingsTable headers cover every column.
  const findings = readWeb("app/(main)/function/findings/page.tsx");
  assert.match(findings, /<TabsContent value="cases"/);
  assert.match(findings, /<TabsContent value="flat"/);
  assert.match(findings, /<TabsContent value="grouped"/);
  assert.match(findings, /<TabsContent value="asset"/);

  const findingsTable = readWeb("app/(main)/function/findings/_components/findings-table.tsx");
  assert.doesNotMatch(findingsTable, /<TableHead\b[^>]*\/>/);
  assert.match(findingsTable, /<span className="sr-only">\{uiText\("选择"\)\}<\/span>/);
  assert.match(findingsTable, /<span className="sr-only">\{uiText\("展开"\)\}<\/span>/);

  // LH-04: Dashboard Progress bar has an accessible name.
  const dashboard = readWeb("app/(main)/dashboard/page.tsx");
  assert.match(dashboard, /<Progress[^>]*aria-label=\{uiText\("目标进度"\)\}/);

  // LH-05: Light-mode WCAG AA contrast without breaking dark-mode classes.
  const button = readWeb("components/ui/button.tsx");
  assert.match(button, /destructive:[\s\S]{0,120}text-red-700[\s\S]{0,160}dark:text-red-400/);

  const badge = readWeb("components/ui/badge.tsx");
  assert.match(badge, /destructive:[\s\S]{0,120}text-red-700[\s\S]{0,160}dark:text-red-400/);

  assert.doesNotMatch(dashboard, /(?<!dark:)text-(?:emerald|amber|red|blue)-(?:400|500)(?![\w/-])/);
  assert.doesNotMatch(traffic, /(?<!dark:)text-(?:emerald|blue|amber|red)-[45]00(?![\w/-])/);

  const logs = readWeb("app/(main)/system/logs/page.tsx");
  assert.match(logs, /text-amber-800 dark:text-amber-400/);
  assert.match(logs, /text-amber-800 dark:text-amber-300/);

  assert.doesNotMatch(chat, /text-muted-foreground\/70/);
  assert.doesNotMatch(chat, /#\{conv\.id\}[\s\S]{0,20}opacity-60|opacity-60[\s\S]{0,40}#\{conv\.id\}/);
  assert.doesNotMatch(chat, /opacity-60[\s\S]{0,40}group\.conversations\.length/);

  // LH-06: Table containers and Logs scroll region are keyboard-focusable.
  const table = readWeb("components/ui/table.tsx");
  assert.match(table, /data-slot="table-container"[\s\S]{0,300}tabIndex=\{scrollProps\.tabIndex \?\? 0\}/);
  assert.match(table, /focus-visible:ring-2/);
  assert.match(logs, /tabIndex=\{0\}[\s\S]{0,80}role="log"[\s\S]{0,80}aria-label=\{uiText\("运行日志"\)\}/);

  // R65/BaaRai#1093: System settings drawers must stay full-width on narrow viewports without vw/min-w pinching.
  for (const [rel, maxClass] of [
    ["app/(main)/system/tools/page.tsx", "sm:max-w-lg!"],
    ["app/(main)/system/tools/page.tsx", "sm:max-w-2xl!"],
    ["app/(main)/system/llm/page.tsx", "sm:max-w-xl!"],
    ["app/(main)/system/agents/page.tsx", "sm:max-w-2xl!"],
  ]) {
    const src = readWeb(rel);
    assert.match(src, /w-full!/, `${rel} drawer must span w-full! on narrow screens`);
    assert.ok(src.includes(maxClass), `${rel} drawer must bound sm+ width with ${maxClass}`);
    assert.doesNotMatch(src, /sm:min-w-\[4[28]0px\]|sm:w-\[(?:30|45)vw\]/, `${rel} drawer must not hardcode narrow-screen min-w/vw pinch`);
  }

  const systemLlm = readWeb("app/(main)/system/llm/page.tsx");
  assert.doesNotMatch(systemLlm, /(?<!dark:|fill-amber-400 )text-(?:emerald|amber)-[456]00(?!\/)/);

  // R66/BaaRai#1146: Pin light color-scheme for React Flow in light mode under dark OS settings.
  const globalsCss = readWeb("app/globals.css");
  assert.match(globalsCss, /:root:not\(\.dark\)\s+\.react-flow\s*\{[^}]*color-scheme:\s*light;/);

  // R66/BaaRai#1169+#1181+Route1: MCP cards wrap header badges, keep actions pinned inside CardAction, and avoid nested role="button" around switches/checkboxes.
  const mcpPage = readWeb("app/(main)/system/mcp/page.tsx");
  assert.match(mcpPage, /<CardAction\b/);
  assert.match(mcpPage, /flex min-w-0 flex-wrap items-center gap-2/);
  assert.doesNotMatch(mcpPage, /<Card[\s\S]{0,120}role="button"/);

  // R66/BaaRai#1187+fiestorra#1: Finding detail right-hand panel stacks FieldRow and clamps narrow widths.
  const findingDetail = readWeb("app/(main)/function/findings/detail/page.tsx");
  assert.match(findingDetail, /grid grid-cols-1 gap-4 lg:grid-cols-3/);
  assert.match(findingDetail, /flex flex-col gap-1 py-2\.5 sm:flex-row/);
  assert.match(findingDetail, /max-w-full[\s\S]{0,120}sm:max-w-\[16rem\]/);
});
