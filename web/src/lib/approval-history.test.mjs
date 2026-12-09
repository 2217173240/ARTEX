import { act, createElement } from "react";

import { byText, choose, click, inputValue } from "../../test/interaction.mjs";
import { mount } from "../../test/render.mjs";
import { freshWebModules, loadWebModule } from "../../test/web-module.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const helpers = loadWebModule("./approval-history.ts", import.meta.url);
const { ApprovalRecords } = loadWebModule("../components/approval-records.tsx", import.meta.url);
const { api } = loadWebModule("./api.ts", import.meta.url);
const { approvalFilterError, approvalDecisionSource } = helpers;
const ids = (response) => Array.from(response.items, (row) => row.id);

const row = (extra = {}) => ({
  id: 1,
  status: "allowed",
  reason: "",
  tool_name: "Write",
  tool_input: {},
  agent_name: "worker",
  created_at: "2026-10-12T00:00:00Z",
  conv_title: "",
  conv_agent_key: "",
  rule_name: "",
  ...extra,
});

test("validation counts Unicode characters and validates exact IDs and real UTC days", () => {
  assert.equal(approvalFilterError({ q: ` ${"😀".repeat(200)} ` }), null);
  assert.match(approvalFilterError({ q: "😀".repeat(201) }), /200/);
  for (const q of ["#", "#0", "#01", "#-1", "#1e2", "#9223372036854775808"]) {
    assert.match(approvalFilterError({ q }), /编号/);
  }
  assert.equal(approvalFilterError({ q: "#9223372036854775807" }), null);
  for (const created_from of ["2026-02-29", "2026-02-30", "2026-10-1", "bad"]) {
    assert.match(approvalFilterError({ created_from }), /日期/);
  }
  assert.equal(approvalFilterError({ created_from: "2024-02-29", created_to: "2024-02-29" }), null);
  assert.match(approvalFilterError({ created_from: "2026-10-13", created_to: "2026-10-12" }), /晚于/);
});

test("only matching exact human audit evidence proves a legacy manual source", () => {
  assert.equal(
    approvalDecisionSource(row({ decision_source: "model" }), { decision_reason: "人工允许执行" }),
    "manual",
  );
  assert.equal(
    approvalDecisionSource(row({ status: "denied", rule_id: 1 }), { decision_reason: "人工拒绝执行" }),
    "manual",
  );
  for (const status of ["pending", "timeout", "denied"]) {
    assert.equal(
      approvalDecisionSource(row({ status, decision_source: "model" }), { decision_reason: "人工允许执行" }),
      "model",
    );
  }
  assert.equal(approvalDecisionSource(row(), { decision_reason: "人工允许，可能执行" }), "unknown");
  assert.equal(approvalDecisionSource(row({ decision_source: "unknown", rule_id: 1 })), "unknown");
});

function mockHarness(t) {
  const load = freshWebModules(t);
  const fixtures = load("./mock/data.ts", import.meta.url);
  fixtures.interceptHistory.push(
    row({
      id: 101,
      task_id: "t-acme-web",
      tool_input: { url: "https://literal.test/a?rate=100%", text: "needle_under \\hello" },
      created_at: "2026-07-25T23:59:59Z",
    }),
    row({ id: 102, task_id: "t-acme-web", reason: "NEEDLE plain", created_at: "2026-07-26T00:00:00Z" }),
    row({ id: 103, task_id: "t-acme-web", decision_source: "model", created_at: "2026-07-26T23:59:59Z" }),
    row({ id: 104, task_id: "t-acme-api", decision_source: "manual", created_at: "2026-07-27T00:00:00Z" }),
    row({ id: 105, task_id: "t-acme-web", created_at: "2026-07-26T23:30:00-01:00" }),
  );
  fixtures.interceptDetails[103] = { decision_reason: "人工允许执行", output: "Unique audit evidence" };
  return load("./mock/handler.ts", import.meta.url).mockHandle;
}

test("actual mock history has literal search, exact ID, UTC day, task and manual-source parity", async (t) => {
  const request = mockHarness(t);
  const get = (query, endpoint = "/intercept/history") => request("GET", `${endpoint}?${new URLSearchParams(query)}`);
  assert.deepEqual(ids(await get({ q: "100%" })), [101]);
  assert.deepEqual(ids(await get({ q: "needle_under" })), [101]);
  assert.deepEqual(ids(await get({ q: "\\hello" })), [101]);
  assert.deepEqual(ids(await get({ q: "#102" })), [102]);
  assert.deepEqual(ids(await get({ q: "NeEdLe" })), [101, 102]);
  assert.deepEqual(ids(await get({ q: "unique AUDIT" })), [103]);
  assert.ok(ids(await get({ q: "Acme 官网" })).includes(103));
  assert.deepEqual(
    ids(await get({ decision_source: "manual", created_from: "2026-07-26", created_to: "2026-07-26" })),
    [103],
  );
  assert.deepEqual(ids(await get({ decision_source: "manual" }, "/intercept/task/t-acme-web")), [103]);
  assert.deepEqual(ids(await get({ q: "#104" }, "/intercept/task/t-acme-web")), []);
  assert.deepEqual(ids(await get({ q: "#105", created_to: "2026-07-26" })), []);
  assert.deepEqual(ids(await get({ q: "#105", created_from: "2026-07-27", created_to: "2026-07-27" })), [105]);
  const paged = await get({ q: "needle", page: "2", size: "1" });
  assert.deepEqual(ids(paged), [102]);
  assert.equal(paged.total, 2);
  for (const query of [
    { q: "#01" },
    { q: "😀".repeat(201) },
    { created_from: "2026-02-30" },
    { created_from: "2026-07-27", created_to: "2026-07-26" },
  ]) {
    await assert.rejects(get(query));
  }
  await request("POST", "/intercept/pending/93/decide", JSON.stringify({ decision: "allowed" }));
  assert.ok(ids(await get({ decision_source: "manual" })).includes(93));
  const detail = await request("GET", "/intercept/history/93");
  assert.equal(detail.decision_source, "manual");
  assert.match(detail.audit.initial_reason, /^\[模型\]/);
});

function pageHarness(t, taskId) {
  t.mock.timers.enable({ apis: ["setTimeout", "setInterval"] });
  const { render, container } = mount(t);
  const requests = [],
    pendingRequests = [];
  function defer(list, fields) {
    const request = Promise.withResolvers();
    list.push({ ...fields, ...request });
    return request.promise;
  }
  t.mock.method(api, "interceptHistoryPage", (page, size, filter) => defer(requests, { page, size, filter }));
  t.mock.method(api, "interceptTaskPage", (scope, page, size, filter) =>
    defer(requests, { scope, page, size, filter }),
  );
  t.mock.method(api, "interceptPending", () => defer(pendingRequests, {}));
  const input = (suffix) => container.querySelector(`input[id$="${suffix}"]`);
  const ids = (label) =>
    [...container.querySelectorAll(`table[aria-label="${label}"] button[aria-expanded]`)].map((button) =>
      Number(button.getAttribute("aria-label").split("#").at(-1)),
    );
  return {
    requests,
    input,
    flush: () => render(createElement(ApprovalRecords, { taskId })),
    rows: () => ids("审批记录列表"),
    pending: () => ids("待处理审批"),
    text: () => container.textContent,
    change: (suffix, value) => inputValue(input(suffix), value),
    page: (value) => click(container.querySelector(`button[aria-label="第 ${value} 页"]`)),
    source: () => choose(container.querySelector('[id$="-source"]'), "人工判定"),
    task: (taskId) => render(createElement(ApprovalRecords, { taskId })),
    clear: () => click(byText(container, "button", "清除筛选")),
    timers: (delay) => act(async () => t.mock.timers.tick(delay)),
    resolve: (index, items = [], total = 100) =>
      act(async () => {
        requests[index].resolve({ items, total });
        for (const request of pendingRequests) request.resolve([]);
      }),
    pendingResolve: (items) =>
      act(async () => {
        for (const request of pendingRequests) request.resolve(items);
      }),
  };
}

test("search debounces, resets page, and discards old responses before the debounce completes", async (t) => {
  const page = pageHarness(t);
  await page.flush();
  await page.resolve(0, [row()]);
  await page.page(3);
  await page.change("-search", " needle ");
  assert.deepEqual(page.rows(), []);
  await page.resolve(1, [row({ id: 999 })]);
  assert.deepEqual(page.rows(), []);
  assert.equal(page.requests.length, 2);
  await page.change("-search", " final ");
  await page.timers(300);
  assert.equal(page.requests.length, 3);
  assert.equal(page.requests[2].page, 1);
  assert.equal(page.requests[2].filter.q, "final");
  await page.resolve(2, [row({ id: 2 })]);
  assert.deepEqual(page.rows(), [2]);
  await page.change("-search", "final   ");
  assert.deepEqual(page.rows(), [2]);
  assert.equal(page.input("-search").hasAttribute("maxlength"), false);
});

test("invalid search and date ranges skip history requests while keeping pending approvals usable", async (t) => {
  const page = pageHarness(t, "t-acme-web");
  await page.flush();
  await page.resolve(0);
  await page.change("-from", "2026-10-13");
  await page.change("-to", "2026-10-12");
  const count = page.requests.length;
  await page.pendingResolve([row({ id: 7, task_id: "t-acme-web", status: "pending" })]);
  assert.match(page.text(), /开始日期不能晚于结束日期/);
  assert.equal(page.input("-to").getAttribute("aria-invalid"), "true");
  assert.equal(page.pending()[0], 7);
  await page.timers(5000);
  assert.equal(page.requests.length, count);
  await page.change("-to", "2026-10-13");
  assert.equal(page.requests.at(-1).filter.created_from, "2026-10-13");
  assert.equal(page.requests.at(-1).filter.created_to, "2026-10-13");
  await page.change("-search", "#01");
  await page.timers(300);
  assert.match(page.text(), /编号必须/);
  assert.equal(page.requests.length, count + 1);
  await page.clear();
  assert.equal(page.input("-search").value, "");
  assert.equal(page.input("-from").value, "");
  assert.equal(Object.keys(page.requests.at(-1).filter).length, 0);
});

test("filters apply per task, manual source resets page, task switches reject stale results", async (t) => {
  const page = pageHarness(t, "t-acme-web");
  await page.flush();
  await page.resolve(0);
  await page.page(3);
  await page.source();
  assert.equal(page.requests.at(-1).page, 1);
  assert.equal(page.requests.at(-1).filter.decision_source, "manual");
  const stale = page.requests.length - 1;
  await page.task("t-acme-api");
  assert.equal(page.requests.at(-1).scope, "t-acme-api");
  await page.resolve(stale, [row({ id: 99 })]);
  assert.deepEqual(page.rows(), []);
  await page.resolve(page.requests.length - 1, [row({ id: 8 })]);
  assert.deepEqual(page.rows(), [8]);
});
