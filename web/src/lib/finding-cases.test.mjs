import { act, createElement } from "react";

import { mount } from "../../test/render.mjs";
import { loadWebModule } from "../../test/web-module.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const components = loadWebModule("../components/finding-case-list.tsx", import.meta.url);
const { api } = loadWebModule("./api.ts", import.meta.url);

async function harness(t, component, initialProps) {
  const { render, container } = mount(t);
  const requests = [];
  for (const method of ["findingCaseMembers", "findingCases", "findingCaseSuggestions", "findingCaseReviewRuns"]) {
    t.mock.method(api, method, (...args) => {
      const request = { method, args, ...Promise.withResolvers() };
      requests.push(request);
      return request.promise;
    });
  }
  const props = (next) => render(createElement(components[component], next));
  await props(initialProps);
  return {
    requests,
    props,
    container,
    text: () => container.textContent,
    showsFinding: (id) => [...container.querySelectorAll("a")].some((link) => link.textContent.startsWith(`#${id} `)),
    resolve: (i, page) => act(async () => requests[i].resolve(page)),
    reject: (i) => act(async () => requests[i].reject(new Error("offline"))),
    poll: () => act(async () => t.mock.timers.tick(5000)),
    click: (el) => act(async () => el.click()),
    unmount: () => render(null),
  };
}
const finding = (id) => ({ id, finding_id: id, name: id, severity: "high", status: "pending" });
const page = (id, total = 1) => ({
  items: [{ finding: finding(id), matched_ids: [] }],
  total,
  matched_reports: total + 10,
  stats: { total: 100, reports: 200, unassessed: 0 },
});

test("case query changes hide old snapshots and late successes cannot restore them", async (t) => {
  t.mock.timers.enable({ apis: ["setInterval"] });
  const totals = [],
    onTotal = (total) => totals.push(total),
    h = await harness(t, "FindingCaseList", { query: { severity: "all" }, readOnly: true, onTotal });
  await h.resolve(0, page("first"));
  await h.poll();
  await h.props({ query: { severity: "low" }, readOnly: true, onTotal });
  assert.equal(h.showsFinding("first"), false);
  assert.equal(totals.at(-1), 0);
  await h.resolve(1, page("obsolete"));
  assert.equal(h.showsFinding("obsolete"), false);
  await h.resolve(2, page("current"));
  assert.equal(h.showsFinding("current"), true);
  assert.equal(totals.at(-1), 11);
  assert.match(h.text(), /当前筛选：1 个独立漏洞 · 11 条上报/);
  assert.doesNotMatch(h.text(), /100 个独立漏洞|200 条上报/);
});

test("case refresh failures retain evidence and offer retry; unmounted requests are ignored", async (t) => {
  t.mock.timers.enable({ apis: ["setInterval"] });
  const h = await harness(t, "FindingCaseList", { query: {}, readOnly: true });
  await h.resolve(0, page("retained"));
  await h.poll();
  await h.reject(1);
  assert.equal(h.showsFinding("retained"), true);
  assert.match(h.text(), /offline/);
  await h.click([...h.container.querySelectorAll("button")].find((el) => el.textContent === "重试"));
  await h.unmount();
  await h.resolve(2, page("late"));
  assert.equal(h.showsFinding("late"), false);
});

test("member pagination hides earlier pages and ignores old failures", async (t) => {
  const h = await harness(t, "FindingCaseMembers", { caseId: "c1" });
  await h.resolve(0, { items: [finding("first")], total: 40 });
  await h.click(h.container.querySelector("button[aria-label='下一页']"));
  assert.equal(h.showsFinding("first"), false);
  await h.props({ caseId: "c2" });
  await h.reject(1);
  assert.doesNotMatch(h.text(), /offline/);
  const latest = h.requests.length - 1;
  await h.resolve(latest, { items: [finding("new")], total: 1 });
  assert.equal(h.showsFinding("new"), true);
});

test("nonmatching members and inherited reports cannot be selected", async (t) => {
  for (const props of [{ matched: false }, { finding: { ...finding("1"), inherited: true } }]) {
    const h = await harness(t, "FindingCaseMemberRow", {
      finding: finding("1"),
      onSelect() {
        /* Selection is intentionally unavailable. */
      },
      ...props,
    });
    assert.equal(Boolean(h.container.querySelector("[role='checkbox']")), false);
  }
});

test("member mutation refresh reloads evidence even when the folder version is unchanged", async (t) => {
  const rendered = [];
  const renderRecords = (items) => {
    rendered.push(items.map((item) => item.finding_id));
    return createElement("p", null, items.map((item) => item.name).join(", "));
  };
  const h = await harness(t, "FindingCaseMembers", { caseId: "42", version: 1, refreshToken: 0, renderRecords });
  await h.resolve(0, { items: [finding("7")], total: 1 });
  await h.props({ caseId: "42", version: 1, refreshToken: 1, renderRecords });
  assert.equal(h.requests.length, 2);
  await h.reject(1);
  assert.match(h.text(), /offline/);
  assert.deepEqual(rendered.at(-1), ["7"]);
});

test("finished review history is collapsed and failures are never duplicated", async (t) => {
  const h = await harness(t, "FindingCaseReviewPanel", { taskId: "a" });
  await h.resolve(0, []);
  await h.resolve(1, [
    { conversation_id: 103, task_id: "a", state: "failed", error: "fixture failure" },
    { conversation_id: 101, task_id: "a", state: "done", error: "" },
  ]);
  const ids = () =>
    [...h.container.querySelectorAll('a[href^="/chat?c="]')].map((link) =>
      Number(new URL(link.href).searchParams.get("c")),
    );
  assert.deepEqual(ids(), [103]);
  await h.click(h.container.querySelector("button[data-slot='collapsible-trigger']"));
  assert.deepEqual(ids(), [103, 101]);
  await h.click(h.container.querySelector("button[data-slot='collapsible-trigger']"));
  assert.deepEqual(ids(), [103]);
});

test("case pages render one shared table for all standalone reports and retain mixed API order", async (t) => {
  t.mock.timers.enable({ apis: ["setInterval"] });
  const calls = [];
  const renderCaseRows = (rows) => {
    calls.push(rows);
    return createElement("table", { "aria-label": "Reports" });
  };
  const h = await harness(t, "FindingCaseList", { query: {}, readOnly: true, renderCaseRows });
  assert.equal(h.requests[0].args[1], true);
  const standalone = Array.from({ length: 17 }, (_, i) => ({ finding: finding(String(i)), matched_ids: [] }));
  await h.resolve(0, { items: standalone, total: 17, matched_reports: 17 });
  assert.equal(h.container.querySelectorAll("table").length, 1);
  assert.equal(calls.at(-1).length, 17);
  assert.equal(h.container.querySelectorAll("a[href*='/function/findings/detail']").length, 0);
  await h.poll();
  const mixed = [standalone[0], { case: { id: "42", title: "Merged" }, matched_ids: [7, 8] }, standalone[1]];
  await h.resolve(1, { items: mixed, total: 3, matched_reports: 4 });
  assert.equal(h.container.querySelectorAll("table").length, 1);
  assert.deepEqual(
    calls.at(-1).map((row) => row.case?.id ?? row.finding.id),
    ["0", "42", "1"],
  );
  await h.poll();
  await h.reject(2);
  assert.match(h.text(), /offline/);
  assert.equal(h.container.querySelectorAll("table").length, 1);
});
