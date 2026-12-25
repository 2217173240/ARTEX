import { act, createElement } from "react";

import { mount } from "../../test/render.mjs";
import { loadWebModule } from "../../test/web-module.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const { api } = loadWebModule("./api.ts", import.meta.url);
const { translate, loadLocale, I18nProvider, LOCALE_STORAGE_KEY } = loadWebModule("./i18n/index.tsx", import.meta.url);
await loadLocale("en");
const { default: SyncPage } = loadWebModule("../app/(main)/function/sync/page.tsx", import.meta.url);
const { toast } = loadWebModule("sonner", import.meta.url);
const base = { status: "success", truncated: false, synced: {}, companies: null, warnings: null, errors: null };

async function harness(t, response, locale = "zh-CN") {
  const { render, container } = mount(t);
  const toasts = [];
  const requests = [];
  const completion = Promise.withResolvers();
  for (const kind of ["success", "error", "warning"]) {
    t.mock.method(toast, kind, (message) => toasts.push({ kind, message }));
  }
  t.mock.method(api, "ssStatus", async () => ({
    exists: true,
    configured: true,
    approved: true,
    enabled: true,
    tools: [],
  }));
  t.mock.method(api, "ssProjects", async () => ({ projects: [{ id: "raw-project-id", name: "Project fixture" }] }));
  t.mock.method(api, "ssSync", (body) => {
    requests.push(body);
    return completion.promise;
  });
  localStorage.setItem(LOCALE_STORAGE_KEY, locale);
  await render(createElement(I18nProvider, null, createElement(SyncPage)));
  const row = [...container.querySelectorAll("tr")].find((el) => el.textContent.includes("Project fixture"));
  await act(async () => row.click());
  const button = [...container.querySelectorAll("button")].find(
    (el) => el.textContent.trim() === translate(locale, "同步选中"),
  );
  return {
    toasts,
    requests,
    button,
    render: () => container.querySelector('[role="status"]').outerHTML,
    async runSync() {
      assert.equal(button.disabled, false);
      await act(async () => button.click());
      assert.equal(button.disabled, true);
      await act(async () => {
        if (response instanceof Error) completion.reject(response);
        else completion.resolve(response);
      });
      assert.equal(button.disabled, false);
    },
  };
}

for (const locale of ["zh-CN", "en"]) {
  for (const [description, response, kind, title] of [
    [
      "mixed writes and errors",
      { ...base, status: "partial", synced: { subdomain: 2, service: 3 }, errors: ["原始写入错误"] },
      "warning",
      "同步部分完成",
    ],
    ["all writes failed", { ...base, status: "failed", errors: ["原始来源错误"] }, "error", "同步失败"],
    [
      "warning only with zero writes",
      { ...base, status: "partial", warnings: ["原始来源警告"] },
      "warning",
      "同步部分完成",
    ],
    [
      "truncated writes",
      { ...base, status: "partial", truncated: true, synced: { app: 5000 } },
      "warning",
      "同步部分完成",
    ],
    ["missing legacy status", { ...base, status: undefined }, "warning", "同步结果未确认"],
    ["unknown status", { ...base, status: "done" }, "warning", "同步结果未确认"],
    ["missing completeness metadata", { ...base, truncated: undefined }, "warning", "同步结果未确认"],
    ["contradictory success with errors", { ...base, errors: ["原始错误"] }, "error", "同步失败"],
    ["contradictory success with warnings", { ...base, warnings: ["原始警告"] }, "warning", "同步部分完成"],
    ["contradictory success with truncation", { ...base, truncated: true }, "warning", "同步部分完成"],
  ]) {
    test(`${locale}: ${description} cannot report a successful completion`, async (t) => {
      const h = await harness(t, response, locale);
      await h.runSync();
      assert.equal(h.toasts.length, 1);
      assert.equal(h.toasts[0].kind, kind);
      assert.ok(h.toasts[0].message.startsWith(translate(locale, title)));
      const markup = h.render();
      assert.ok(markup.includes(translate(locale, title)));
      assert.match(markup, /role="status"/);
      for (const raw of [...(response.warnings ?? []), ...(response.errors ?? [])]) assert.ok(markup.includes(raw));
      assert.equal(h.button.disabled, false);
    });
  }

  for (const count of [0, 1, 3]) {
    test(`${locale}: a complete sync reports ${count} successful writes with a valid count template`, async (t) => {
      const response = { ...base, synced: count === 0 ? null : { subdomain: count }, companies: ["原始企业名称"] };
      const h = await harness(t, response, locale);
      await h.runSync();
      assert.equal(h.toasts[0].kind, "success");
      const countText = translate(locale, "成功写入的资产记录数：{v0}", { v0: count });
      assert.ok(h.toasts[0].message.includes(countText));
      assert.ok(h.render().includes(countText));
      assert.ok(h.render().includes("原始企业名称"));
      assert.deepEqual(h.requests, [
        {
          dimension: "project",
          targets: ["raw-project-id"],
          asset_types: ["subdomain", "service", "app"],
          create_company: true,
        },
      ]);
    });
  }

  test(`${locale}: truncation has an actionable persistent explanation`, async (t) => {
    const h = await harness(t, { ...base, status: "partial", truncated: true }, locale);
    await h.runSync();
    const markup = h.render();
    assert.ok(
      markup.includes(
        translate(locale, "部分目标的某些资产类型达到 5000 条上限，仍有记录未同步。请在数据源缩小目标范围后重新同步。"),
      ),
    );
    assert.ok(markup.includes(translate(locale, "计数包含新增和更新的成功写入，不代表新增或去重后的资产数。")));
  });
}

test("network failures use the error notification and release the busy state", async (t) => {
  const h = await harness(t, new Error("controlled transport failure"), "en");
  await h.runSync();
  assert.deepEqual(h.toasts, [{ kind: "error", message: "Sync failed: controlled transport failure" }]);
  assert.equal(h.button.disabled, false);
});

test("the actual API client preserves partial and failed outcome metadata from JSON", async (t) => {
  for (const response of [
    { ...base, status: "partial", truncated: true, synced: { app: 5000 }, warnings: ["原始截断警告"] },
    { ...base, status: "failed", errors: ["原始来源错误"] },
  ]) {
    await t.test(response.status, async (t) => {
      const fetch = t.mock.method(globalThis, "fetch", async () => Response.json(response));
      const received = await api.ssSync({ dimension: "task", targets: ["原始任务名"], asset_types: ["app"] });
      assert.deepEqual(received, response);
      const [[url, options]] = fetch.mock.calls.map((call) => call.arguments);
      assert.equal(url, "/api/sync/scopesentry/sync");
      assert.equal(options.method, "POST");
      const h = await harness(t, received, "en");
      await h.runSync();
      assert.equal(h.toasts[0].kind, response.status === "failed" ? "error" : "warning");
    });
  }
});

test("the production mock route supplies explicit completeness fields for a normal empty sync", async (t) => {
  const { mockHandle } = loadWebModule("./mock/handler.ts", import.meta.url);
  const draft = await mockHandle(
    "POST",
    "/sync/scopesentry/datasource",
    JSON.stringify({ url: "https://fixture.invalid" }),
  );
  await mockHandle("POST", `/mcp/${draft.id}/approve`, JSON.stringify({ revision: draft.revision }));
  const response = await mockHandle("POST", "/sync/scopesentry/sync", "{}");
  assert.deepEqual(response, base);
  const h = await harness(t, response, "en");
  await h.runSync();
  assert.equal(h.toasts[0].kind, "success");
  assert.match(h.toasts[0].message, /Successful asset record writes: 0/);
});
