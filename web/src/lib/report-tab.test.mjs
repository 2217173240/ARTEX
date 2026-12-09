import { act, createElement } from "react";

import { mount } from "../../test/render.mjs";
import { loadWebModule } from "../../test/web-module.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const { api } = loadWebModule("./api.ts", import.meta.url);
const { ReportTab } = loadWebModule("../app/(main)/function/tasks/detail/_tabs/report-tab.tsx", import.meta.url);

async function reportHarness(t) {
  const { container, render } = mount(t);
  const requests = [];
  const copies = [];
  t.mock.method(api, "report", (scope) => new Promise((resolve, reject) => requests.push({ scope, resolve, reject })));
  document.execCommand = () => {
    copies.push(document.activeElement.value);
    return true;
  };
  t.after(() => {
    delete document.execCommand;
  });
  const button = (label) => [...container.querySelectorAll("button")].find((el) => el.textContent.trim() === label);
  const task = (taskId) => render(createElement(ReportTab, { taskId }));
  await task("one");
  return {
    requests,
    copies,
    task,
    text: () => container.textContent,
    roles: () => [...container.querySelectorAll("[role]")].map((el) => el.getAttribute("role")),
    report: () => container.querySelector("[data-slot='card-content'] p")?.textContent,
    heading: () => container.querySelector("h2")?.textContent,
    copyVisible: () => Boolean(button("复制")),
    copy: () => act(async () => button("复制").click()),
    retry: () => act(async () => button("重试").click()),
    resolve: (i, value) => act(async () => requests[i].resolve(value)),
    reject: (i) => act(async () => requests[i].reject(new Error("offline"))),
  };
}

test("failed fetch has an accessible error and retry; successful empty report remains distinct", async (t) => {
  const report = await reportHarness(t);
  assert.ok(report.roles().includes("status"));
  await report.reject(0);
  assert.match(report.text(), /报告加载失败，请重试。/);
  assert.doesNotMatch(report.text(), /暂无报告/);
  assert.ok(report.roles().includes("alert"));
  assert.equal(report.copyVisible(), false);
  await report.retry();
  assert.ok(report.roles().includes("status"));
  assert.equal(report.requests.length, 2);
  await report.resolve(1, "");
  assert.match(report.text(), /暂无报告/);
  assert.equal(report.roles().includes("alert"), false);
  assert.equal(report.copyVisible(), false);
});

test("a recovered report is rendered and copied verbatim", async (t) => {
  const report = await reportHarness(t);
  await report.reject(0);
  await report.retry();
  const content = "# Raw report\n\n中文用户证据";
  await report.resolve(1, content);
  assert.equal(report.heading(), "Raw report");
  assert.equal(report.report(), "中文用户证据");
  assert.equal(report.copyVisible(), true);
  await report.copy();
  assert.deepEqual(report.copies, [content]);
});

test("task key removes previous content and copy immediately, and stale responses cannot replace the new report", async (t) => {
  const report = await reportHarness(t);
  await report.resolve(0, "old report");
  await report.task("two");
  assert.equal(report.report(), undefined);
  assert.equal(report.copyVisible(), false);
  assert.equal(report.requests[1].scope, "two");
  await report.task("three");
  await report.resolve(2, "current report");
  await report.resolve(1, "stale report");
  assert.equal(report.report(), "current report");
  await report.copy();
  assert.deepEqual(report.copies, ["current report"]);
});

test("late failures from an unmounted task do not change the current task", async (t) => {
  const report = await reportHarness(t);
  await report.task("two");
  await report.resolve(1, "current report");
  await report.reject(0);
  assert.equal(report.report(), "current report");
  assert.equal(report.roles().includes("alert"), false);
});
