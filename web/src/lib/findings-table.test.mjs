import { createElement } from "react";

import { byText, choose, click, key } from "../../test/interaction.mjs";
import { mount } from "../../test/render.mjs";
import { loadWebModule } from "../../test/web-module.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const { FindingsTable, findingRowKey } = loadWebModule(
  "../app/(main)/function/findings/_components/findings-table.tsx",
  import.meta.url,
);
const { api } = loadWebModule("./api.ts", import.meta.url);
const { statusMeta } = loadWebModule("./status.ts", import.meta.url);

const finding = (overrides = {}) => ({
  id: "node-1",
  finding_id: "finding-1",
  name: "跨越多个服务接口的认证绕过与敏感用户信息泄露漏洞",
  vulnclass: "Authentication bypass",
  summary: "summary",
  evidence: "request evidence",
  severity: "high",
  status: "pending",
  task_id: "task-1",
  task_description: "Task",
  ts: "2026-10-08T00:00:00Z",
  ...overrides,
});

function tableHarness(t, items = [finding()]) {
  const { container, render } = mount(t);
  const toggles = [],
    selections = [],
    statuses = [];
  const props = {
    items,
    selectedIds: new Set(),
    onToggleSelected: (...args) => selections.push(args),
    onToggleSelectedPage: () => undefined,
    expandedKey: null,
    onToggleRow: (item) => toggles.push(item),
    reports: {},
    edit: null,
    onEditChange: () => undefined,
    saving: false,
    onSave: () => undefined,
    onStatusChange: (...args) => statuses.push(args),
    onRetest: () => undefined,
    activeRetests: {},
    onDeepen: () => undefined,
    onDelete: () => undefined,
  };
  return {
    container,
    toggles,
    selections,
    statuses,
    render: (overrides = {}) => render(createElement(FindingsTable, { ...props, ...overrides })),
    find: (selector) => container.querySelector(selector),
    all: (selector) => [...container.querySelectorAll(selector)],
  };
}

const disclosure = 'button[aria-label*="漏洞详情"]';
test("empty results explain the state without an unusable wide table", async (t) => {
  const h = tableHarness(t, []);
  await h.render();
  assert.match(h.find('[role="status"]').textContent, /当前条件下暂无发现/);
  assert.match(h.container.textContent, /调整关键词/);
  assert.equal(h.find("table"), null);
});

test("native rows contain a named disclosure button with a stable, existing details target", async (t) => {
  const h = tableHarness(t);
  await h.render();
  for (const row of h.all("tr"))
    for (const attribute of ["role", "tabindex", "aria-expanded"]) assert.ok(!row.hasAttribute(attribute));
  const button = h.find(disclosure);
  await key(button.closest("tr"), "Enter");
  assert.deepEqual(h.toggles, []);
  assert.equal(button.type, "button");
  assert.equal(button.getAttribute("aria-label"), `展开漏洞详情：${finding().name}`);
  assert.equal(button.getAttribute("aria-expanded"), "false");
  const id = button.getAttribute("aria-controls");
  const details = document.getElementById(id);
  assert.equal(details.localName, "tr");
  assert.ok(details.hidden && !details.querySelector("pre"));
  await h.render({ expandedKey: findingRowKey(finding()) });
  assert.equal(details.hidden, false);
  assert.equal(button.getAttribute("aria-controls"), id);
  assert.equal(button.getAttribute("aria-expanded"), "true");
  assert.equal(button.getAttribute("aria-label"), `收起漏洞详情：${finding().name}`);
  assert.equal(details.querySelector("td").colSpan, 9);
  assert.equal(details.querySelector("pre").textContent, "request evidence");
  for (const icon of h.all(
    "svg.lucide-chevron-right,svg.lucide-arrow-up-right,svg.lucide-rotate-ccw,svg.lucide-flask-conical,svg.lucide-trash-2,svg.lucide-shield-alert,svg.lucide-file-text",
  ))
    assert.equal(icon.getAttribute("aria-hidden"), "true");
});

test("details ids are unique between table instances and task-local legacy findings", async (t) => {
  const items = [finding({ finding_id: undefined }), finding({ finding_id: undefined, task_id: "task-2" })];
  const ids = [];
  for (let i = 0; i < 2; i++) {
    const h = tableHarness(t, items);
    await h.render();
    ids.push(...h.all(disclosure).map((node) => node.getAttribute("aria-controls")));
  }
  assert.equal(ids.length, 4);
  assert.equal(new Set(ids).size, 4);
});

test("disclosure, selection, links, and status updates retain independent actions", async (t) => {
  const item = finding(),
    h = tableHarness(t, [item]);
  await h.render();
  await click(h.find(disclosure));
  const link = h.find('a[href*="/findings/detail"]');
  link.addEventListener("click", (event) => event.preventDefault(), { once: true });
  await click(link);
  await click(h.find('[aria-label^="选择漏洞"]'));
  const trigger = h.find('[aria-label^="更新漏洞状态"]');
  assert.equal(trigger.getAttribute("aria-label"), `更新漏洞状态：${item.name}`);
  assert.ok(trigger.classList.contains("focus-visible:ring-3") && !trigger.classList.contains("focus-visible:ring-0"));
  await choose(trigger, statusMeta("finding", "confirmed").label);
  assert.deepEqual(h.statuses, [[item, "confirmed"]]);
  assert.deepEqual(h.selections, [[item.finding_id, true]]);
  assert.deepEqual(h.toggles, [item]);
  await click(link.closest("tr"));
  assert.deepEqual(h.toggles, [item, item]);
});

test("the named keyboard scroll region preserves table semantics and readable title layout", async (t) => {
  const h = tableHarness(t);
  await h.render();
  const region = h.find('[role="region"]');
  region.focus();
  assert.equal(document.activeElement, region);
  assert.equal(region.tabIndex, 0);
  assert.equal(region.getAttribute("aria-label"), "漏洞发现列表，可横向滚动");
  assert.ok(region.classList.contains("overflow-x-auto") && region.classList.contains("focus-visible:ring-2"));
  assert.equal(h.all(".overflow-x-auto").length, 1);
  const table = h.find("table");
  assert.ok(
    !table.hasAttribute("role") && !table.hasAttribute("containerProps") && table.classList.contains("min-w-[68rem]"),
  );
  assert.ok(byText(table, "th", "漏洞名称").classList.contains("w-64"));
  const title = byText(table, "a", finding().name);
  assert.ok(
    title.classList.contains("line-clamp-2") &&
      title.classList.contains("break-words") &&
      !title.classList.contains("truncate"),
  );
  assert.ok(
    title.closest("td").classList.contains("whitespace-normal") &&
      !title.closest("td").classList.contains("whitespace-nowrap"),
  );
  assert.ok(h.find(disclosure).querySelector("svg").classList.contains("motion-reduce:transition-none"));
});

const folder = {
  case: {
    id: "42",
    title: "Merged finding",
    task_id: "1",
    count: 2,
    high: 2,
    critical: 0,
    medium: 0,
    low: 0,
    version: 1,
    report_version: 1,
  },
  matched_ids: [7, 8],
  task_description: "Original task label",
  assets: [{ id: "8", label: "service.example", type: "host" }],
  asset_count: 5,
};
const members = [finding({ finding_id: "7" }), finding({ id: "other", finding_id: "9" })];

test("folders use current table columns and expanded members keep controls without duplicate headers", async (t) => {
  t.mock.method(api, "findingCaseMembers", async () => ({ items: members, total: 2 }));
  const h = tableHarness(t, []);
  const retest = t.mock.fn(),
    save = t.mock.fn();
  await h.render({
    caseRows: [folder],
    expandedKey: findingRowKey(members[0]),
    edit: members[0],
    onRetest: retest,
    onSave: save,
  });
  assert.equal(h.all("th").length, 9);
  assert.ok(byText(h.container, "span", "Original task label"));
  assert.ok(byText(h.container, "code", "service.example"));
  await click(h.find('[aria-controls="finding-table-members-42"]'));
  const nested = h.find("#finding-table-members-42");
  assert.equal(nested.querySelectorAll("th").length, 0);
  assert.equal(nested.querySelectorAll('[aria-label^="选择漏洞"]').length, 1);
  assert.equal(nested.querySelectorAll('[aria-label^="更新漏洞状态"]').length, 2);
  await click(byText(nested, "button", "复测"));
  await click(byText(nested, "button", "保存"));
  await choose(nested.querySelector('[aria-label^="更新漏洞状态"]'), statusMeta("finding", "confirmed").label);
  assert.deepEqual(
    retest.mock.calls.map((call) => call.arguments),
    [[members[0]]],
  );
  assert.deepEqual(
    save.mock.calls.map((call) => call.arguments),
    [[members[0]]],
  );
  assert.deepEqual(h.statuses, [[members[0], "confirmed"]]);
});

test("member selection excludes nonmatches and read-only members retain viewing without mutation controls", async (t) => {
  const h = tableHarness(t, members);
  await h.render({ matchedIds: [7], hideHeader: true });
  assert.equal(h.all('[role="checkbox"]').length, 1);
  assert.equal(h.all("th").length, 0);
  await h.render({ readOnly: true });
  assert.ok(h.find(disclosure));
  assert.equal(h.all('[aria-label^="选择漏洞"],[role="combobox"]').length, 0);
  assert.ok(!h.all("button").some((node) => ["复测", "深入", "保存"].includes(node.textContent)));
});

test("a standalone case page has one header and mixed folders preserve row order and selection", async (t) => {
  const h = tableHarness(t, []);
  const singles = Array.from({ length: 17 }, (_, i) => ({
    finding: finding({ id: String(i), finding_id: String(i), name: `Report ${i}` }),
    matched_ids: [],
  }));
  await h.render({ caseRows: singles });
  assert.equal(h.all("table").length, 1);
  assert.equal(h.all("thead").length, 1);
  assert.equal(h.all("th").length, 9);
  let selected;
  await h.render({
    caseRows: [singles[0], folder, singles[1]],
    onToggleSelectedPage: (ids) => {
      selected = ids;
    },
  });
  assert.deepEqual(
    h
      .all('a[href*="/findings/"]')
      .slice(0, 3)
      .map((a) => a.getAttribute("href")),
    ["/function/findings/detail?id=0", "/function/findings/case?id=42", "/function/findings/case?id=42"],
  );
  await click(h.find('[aria-label="选择当前页全部"]'));
  assert.deepEqual([...selected], ["0", "7", "8", "1"]);
  assert.equal(h.all("thead").length, 1);
  assert.equal(h.all('[role="combobox"]').length, 2);
});
