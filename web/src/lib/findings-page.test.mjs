import { act, createElement } from "react";

import { byText, choose, click, key } from "../../test/interaction.mjs";
import { mount } from "../../test/render.mjs";
import { loadWebModule } from "../../test/web-module.mjs";
import assert from "node:assert/strict";
import test, { beforeEach } from "node:test";

const { default: FindingsPage } = loadWebModule("../app/(main)/function/findings/page.tsx", import.meta.url);
const { api } = loadWebModule("./api.ts", import.meta.url);
const { statusMeta } = loadWebModule("./status.ts", import.meta.url);

beforeEach((t) => {
  localStorage.clear();
  t.mock.timers.enable({ apis: ["setInterval"] });
});

function pageHarness(t, view = "asset", { deferAssetTree = false, storage, taskOptions = [] } = {}) {
  if (!storage?.getItem("artex_finding_list_preferences"))
    localStorage.setItem("artex_finding_list_preferences", JSON.stringify({ view }));
  const { container, render } = mount(t);
  const requests = [],
    groupRequests = [],
    treeRequests = [],
    deletes = [],
    statusUpdates = [],
    exports = [];
  function defer(list, fields) {
    const request = { ...fields, ...Promise.withResolvers() };
    list.push(request);
    return request.promise;
  }
  const assetNode = ({ key, ...rest }) => ({ key, kind: "ip", label: key, total: 1, ...rest });
  const methods = {
    activeFindingRetests: async () => [],
    findingCaseSuggestions: async () => [],
    findingCaseReviewRuns: async () => [],
    findingStats: async () => ({
      total: 0,
      pending: 0,
      critical: 0,
      high: 0,
      medium: 0,
      low: 0,
      vulnclasses: [],
      tasks: taskOptions,
    }),
    findingAssetTree: (query) =>
      deferAssetTree
        ? defer(treeRequests, { query })
        : Promise.resolve({ nodes: ["a:1", "a:2", "a:12"].map((key) => assetNode({ key })), finding_total: 3 }),
    findingGroups: (query) => defer(groupRequests, { query }),
    findingCases: (query, originalRows) => {
      // The default cases tab mounts once before stored view preferences hydrate.
      if (query.task === "all" && !("assetScope" in query))
        return Promise.resolve({ items: [], total: 0, matched_reports: 0 });
      return defer(requests, { query, originalRows, kind: "cases" });
    },
    findingsPage: (query) => defer(requests, { query }),
    deleteFinding: (id) => defer(deletes, { id }),
    setFindingStatus: (id, status) => defer(statusUpdates, { id, status }),
    exportFindings: async (options) => {
      exports.push(options);
    },
  };
  for (const [name, implementation] of Object.entries(methods)) t.mock.method(api, name, implementation);
  const all = (selector) => [...container.querySelectorAll(selector)];
  const label = (value) => container.querySelector(`[aria-label="${value}"]`);
  const links = () => all('a[href^="/function/findings/detail?id="]');
  const linkId = (anchor) => new URL(anchor.href).searchParams.get("id");
  const sizes = () => all('[aria-label="每页条数"]');
  const pages = (value) => all(`button[aria-label="第 ${value} 页"]`);
  const resolve = (list, index, result) => act(async () => list[index].resolve(result));
  const reject = (list, index) => act(async () => list[index].reject(new Error("controlled failure")));
  return {
    requests,
    groupRequests,
    treeRequests,
    deletes,
    statusUpdates,
    exports,
    flush: () => render(createElement(FindingsPage)),
    leave: () => render(null),
    visibleText: () => container.textContent,
    hasTable: () => Boolean(container.querySelector("table")),
    paginationCount: () => sizes().length,
    hasAssetTree: () => Boolean(label("过滤资产")),
    assetKeys: () => all('button[title^="IP · "]').map((node) => node.textContent),
    rows: () => links().map(linkId),
    folderIds: () => all('a[href^="/function/findings/case?id="]').map(linkId),
    loading: () => container.querySelector('[data-slot="card"][aria-busy]')?.getAttribute("aria-busy") === "true",
    retry: (target) =>
      click(
        target
          ? byText(container, "button", target)
          : all("button").find((b) => ["重新加载", "重试"].includes(b.textContent.trim())),
      ),
    assertReview(id, at) {
      const row = links()
        .find((a) => linkId(a) === id)
        .closest("tr");
      const review = [...row.querySelectorAll("p")].find((node) => node.textContent.includes("最后人工处置"));
      if (!at) {
        assert.equal(review, undefined);
        return;
      }
      assert.ok(review);
      assert.match(review.textContent, /共享 ARTEX 管理员/);
      assert.ok(review.textContent.includes(new Date(at).toLocaleString("zh-CN")));
      assert.ok(review.textContent.includes(statusMeta("finding", "confirmed").label));
    },
    selected: () =>
      all('[aria-label^="选择漏洞："][aria-checked="true"]').map((node) =>
        node.getAttribute("aria-label").split("：").at(-1),
      ),
    selectFinding: (id) => click(label(`选择漏洞：${id}`)),
    changeStatus: (id, status) => choose(label(`更新漏洞状态：${id}`), statusMeta("finding", status).label),
    bulkStatus: (status) => choose(label("批量修改状态"), statusMeta("finding", status).label),
    async bulkDelete() {
      await click(byText(container, "button", "删除所选"));
      await click(byText(document.querySelector('[role="dialog"]'), "button", "删除"));
    },
    selectAsset: (scope) => click(container.querySelector(`button[title="IP · ${scope}"]`)),
    changeView: (view) =>
      key(byText(container, '[role="tab"]', view === "grouped" ? "按任务分组" : "原始上报"), "Enter"),
    changeSeverity: (severity) => click(label(`按${{ high: "高危", low: "低危", all: "全部" }[severity]}等级筛选`)),
    expandGroup: (id = "1") =>
      click(all('button[aria-expanded]:not([role="combobox"])').find((b) => b.textContent.includes(`任务 #${id}`))),
    changeGroupPage: (value) => click(pages(value)[0]),
    changeGroupPageSize: (value) => choose(sizes()[0], String(value)),
    changePage: (value) => click(pages(value).at(-1)),
    changePageSize: (value) => choose(sizes().at(-1), String(value)),
    resolveGroups: (index, items = [], total = 100) =>
      resolve(groupRequests, index, { items, total, finding_total: total }),
    rejectGroups: (index) => reject(groupRequests, index),
    resolveTree: (index, nodes = [], total = 0) =>
      resolve(treeRequests, index, { nodes: nodes.map(assetNode), finding_total: total }),
    rejectTree: (index) => reject(treeRequests, index),
    resolve(index, items = [], total = 100) {
      const { query, kind } = requests[index];
      return resolve(requests, index, {
        items: kind === "cases" ? items.map((f) => (f.case ? f : { finding: f, matched_ids: [] })) : items,
        total,
        matched_reports: total,
        page: query.page,
        page_size: query.pageSize,
      });
    },
    reject: (index) => reject(requests, index),
    poll: (times = 1) =>
      act(async () => {
        for (let count = 0; count < times; count++) t.mock.timers.tick(5000);
      }),
    async deleteFinding(finding) {
      await click(label(`删除漏洞：${finding.finding_id}`));
      await click(byText(document.querySelector('[role="alertdialog"]'), "button", "删除"));
    },
    finishDelete: (index = 0) => resolve(deletes, index, { deleted: 1 }),
    async exportScope(scope) {
      await click(byText(container, "button", "导出"));
      await click(document.getElementById(`export-scope-${scope}`));
      await click(byText(document.querySelector('[role="dialog"]'), "button", "导出"));
    },
  };
}

const finding = (id) => ({ name: id, id, finding_id: id, task_id: "1", status: "pending", severity: "high" });

test("asset navigation starts the new request while the previous asset is pending", async (t) => {
  const page = pageHarness(t);
  await page.flush();
  await page.resolve(0);
  await page.selectAsset("a:1");
  await page.selectAsset("a:2");
  assert.equal(page.requests.length, 3);
  assert.equal(page.requests[2].query.assetScope, "a:2");
  await page.resolve(2, [finding("B")]);
  await page.resolve(1, [finding("A")]);
  assert.deepEqual(page.rows(), ["B"]);
  assert.equal(page.loading(), false);
});

test("an old asset failure cannot clear the latest request's loading state", async (t) => {
  const page = pageHarness(t);
  await page.flush();
  await page.resolve(0);
  await page.selectAsset("a:1");
  await page.selectAsset("a:2");
  assert.equal(page.requests.length, 3);
  await page.reject(1);
  assert.equal(page.loading(), true);
  await page.resolve(2, [finding("B")]);
  assert.deepEqual(page.rows(), ["B"]);
});

test("a failed new asset query shows an error instead of the previous asset's snapshot", async (t) => {
  const page = pageHarness(t);
  await page.flush();
  await page.resolve(0, [finding("previous")]);
  await page.selectAsset("a:2");
  await page.reject(1);
  assert.equal(page.hasTable(), false);
  assert.match(page.visibleText(), /发现加载失败/);
  assert.equal(page.rows().length, 0);
  assert.doesNotMatch(page.visibleText(), /当前筛选：/);
  assert.equal(page.loading(), false);
});

test("an initial failure is distinct from an empty result and can be retried", async (t) => {
  const page = pageHarness(t, "flat");
  await page.flush();
  await page.reject(0);
  assert.equal(page.hasTable(), false);
  assert.match(page.visibleText(), /发现加载失败/);
  await page.retry();
  assert.equal(page.requests.length, 2);
  assert.match(page.visibleText(), /正在加载发现/);
  await page.resolve(1, [finding("retried")], 1);
  assert.deepEqual(page.rows(), ["retried"]);
  assert.doesNotMatch(page.visibleText(), /发现加载失败/);
});

test("a failed background refresh retains the last result and exposes a retry", async (t) => {
  const page = pageHarness(t, "flat");
  await page.flush();
  await page.resolve(0, [finding("retained")], 1);
  await page.poll();
  await page.reject(1);
  assert.deepEqual(page.rows(), ["retained"]);
  assert.match(page.visibleText(), /更新失败，正在显示上次结果/);
  await page.retry();
  await page.resolve(2, [finding("fresh")], 1);
  assert.deepEqual(page.rows(), ["fresh"]);
  assert.doesNotMatch(page.visibleText(), /更新失败/);
});

test("pagination and page size changes replace pending requests immediately", async (t) => {
  const page = pageHarness(t, "flat");
  await page.flush();
  await page.resolve(0, [finding("first")]);
  await page.poll();
  await page.changePage(3);
  await page.resolve(2, [finding("third")]);
  await page.poll();
  await page.changePageSize(50);
  assert.equal(page.requests.length, 5);
  assert.equal(page.requests[4].query.page, 1);
  assert.equal(page.requests[4].query.pageSize, 50);
  await page.reject(1);
  await page.resolve(3, [finding("old-page")]);
  assert.equal(page.loading(), true);
  await page.resolve(4, [finding("new-size")]);
  assert.deepEqual(page.rows(), ["new-size"]);
});

test("polls deduplicate an in-flight query and preserve its successful snapshot on failure", async (t) => {
  const page = pageHarness(t, "flat");
  await page.flush();
  await page.poll(2);
  assert.equal(page.requests.length, 1);
  await page.resolve(0, [finding("saved")]);
  await page.poll(2);
  assert.equal(page.requests.length, 2);
  await page.reject(1);
  assert.deepEqual(page.rows(), ["saved"]);
  assert.equal(page.loading(), false);
});

test("deleting a finding supersedes an in-flight poll so it cannot restore the deleted row", async (t) => {
  const page = pageHarness(t, "flat");
  await page.flush();
  const removed = finding("removed");
  await page.resolve(0, [removed]);
  await page.poll();
  await page.deleteFinding(removed);
  await page.finishDelete();
  await page.flush();
  assert.equal(page.requests.length, 3);
  await page.resolve(1, [removed]);
  assert.equal(page.loading(), true);
  await page.resolve(2, [], 0);
  assert.deepEqual(page.rows(), []);
});

test("deletion finishing after asset navigation refreshes the currently selected asset", async (t) => {
  const page = pageHarness(t);
  await page.flush();
  const removed = finding("removed");
  await page.resolve(0, [removed]);
  await page.deleteFinding(removed);
  await page.selectAsset("a:2");
  await page.finishDelete();
  await page.flush();
  assert.equal(page.requests.length, 3);
  assert.equal(page.requests[2].query.assetScope, "a:2");
  await page.reject(1);
  assert.equal(page.loading(), true);
  await page.resolve(2, [finding("B")]);
  assert.deepEqual(page.rows(), ["B"]);
});

test("an old asset deletion cannot decrement another asset's total or move its current page", async (t) => {
  const page = pageHarness(t);
  await page.flush();
  await page.resolve(0);
  await page.selectAsset("a:1");
  const removed = finding("A");
  await page.resolve(1, [removed], 1);
  await page.deleteFinding(removed);

  await page.selectAsset("a:2");
  await page.resolve(2, [finding("B-first")], 21);
  await page.changePage(2);
  await page.resolve(3, [finding("B-last")], 21);
  await page.finishDelete();
  await page.flush();

  assert.match(page.visibleText(), /当前筛选：21 个独立漏洞/);
  assert.equal(page.requests.length, 5);
  assert.equal(page.requests[4].query.assetScope, "a:2");
  assert.equal(page.requests[4].query.page, 2);
  await page.resolve(4, [finding("B-last")], 21);
  assert.deepEqual(page.rows(), ["B-last"]);
});

test("deleting the last row of the last page starts the corrected page while refresh is pending", async (t) => {
  const page = pageHarness(t);
  await page.flush();
  await page.resolve(0, [finding("first")], 21);
  await page.changePage(2);
  const removed = finding("last");
  await page.resolve(1, [removed], 21);
  await page.deleteFinding(removed);
  await page.finishDelete();
  await page.flush();
  assert.equal(page.requests.length, 4);
  assert.equal(page.requests[3].query.page, 1);
  await page.resolve(3, [finding("first")], 20);
  await page.resolve(2, [], 20);
  assert.deepEqual(page.rows(), ["first"]);
});

test("filtered export uses the displayed asset scope while all and selected retain their scopes", async (t) => {
  const page = pageHarness(t);
  await page.flush();
  await page.resolve(0);
  await page.selectAsset("a:12");
  await page.resolve(1, [finding("scoped")], 1);
  await page.exportScope("filtered");
  assert.equal(page.exports[0].scope, "filtered");
  assert.equal(page.exports[0].filters.assetScope, "a:12");
  await page.exportScope("all");
  assert.equal(page.exports[1].scope, "all");
  assert.equal(page.exports[1].filters.assetScope, undefined);
  await page.selectFinding("scoped");
  await page.exportScope("selected");
  assert.equal(page.exports[2].scope, "selected");
  assert.deepEqual(Array.from(page.exports[2].ids), ["scoped"]);
  assert.equal(page.exports[2].filters.assetScope, undefined);
  await page.changeView("flat");
  await page.exportScope("filtered");
  assert.equal(page.exports[3].filters.assetScope, undefined);
});

const group = (id = "1") => ({
  task_id: id,
  task_name: `group-${id}`,
  count: 21,
  critical: 0,
  high: 21,
  medium: 0,
  low: 0,
});

test("initial group-list failure is retryable and distinct from no matches", async (t) => {
  const page = pageHarness(t, "grouped");
  await page.flush();
  assert.match(page.visibleText(), /正在加载任务分组/);
  assert.equal(page.paginationCount(), 0);
  assert.doesNotMatch(page.visibleText(), /没有匹配的发现/);
  await page.rejectGroups(0);
  assert.match(page.visibleText(), /任务分组加载失败/);
  assert.doesNotMatch(page.visibleText(), /没有匹配的发现/);
  assert.equal(page.paginationCount(), 0);
  await page.retry();
  await page.resolveGroups(1, [group()], 1);
  assert.match(page.visibleText(), /group-1/);
  assert.doesNotMatch(page.visibleText(), /加载失败/);
});

test("initial expanded-group failure is retryable without showing an empty table", async (t) => {
  const page = pageHarness(t, "grouped");
  await page.flush();
  await page.resolveGroups(0, [group()], 1);
  await page.expandGroup();
  assert.match(page.visibleText(), /正在加载本组发现/);
  await page.reject(0);
  assert.equal(page.hasTable(), false);
  assert.match(page.visibleText(), /本组发现加载失败/);
  await page.retry();
  await page.resolve(1, [finding("retried-child")], 1);
  assert.deepEqual(page.rows(), ["retried-child"]);
});

test("group-list and child refresh failures retain snapshots and clear on retry", async (t) => {
  const page = pageHarness(t, "grouped");
  await page.flush();
  await page.resolveGroups(0, [group()], 1);
  await page.expandGroup();
  await page.resolve(0, [finding("retained-child")], 21);
  await page.poll();
  await page.rejectGroups(1);
  await page.reject(1);
  assert.match(page.visibleText(), /任务分组更新失败，正在显示上次结果/);
  assert.match(page.visibleText(), /本组发现更新失败，正在显示上次结果/);
  assert.deepEqual(page.rows(), ["retained-child"]);
  await page.retry("重试任务分组");
  await page.resolveGroups(2, [group()], 1);
  await page.retry("重试本组发现");
  await page.resolve(2, [finding("fresh-child")], 21);
  assert.doesNotMatch(page.visibleText(), /更新失败/);
  assert.deepEqual(page.rows(), ["fresh-child"]);
});

test("group-list navigation ignores late page responses and never clamps from old totals", async (t) => {
  const page = pageHarness(t, "grouped");
  await page.flush();
  await page.resolveGroups(0, [group("first")], 30);
  await page.poll();
  await page.changePage(3);
  assert.equal(page.paginationCount(), 0);
  await page.resolveGroups(1, [group("stale-page")], 1);
  assert.doesNotMatch(page.visibleText(), /group-first|group-stale-page/);
  assert.equal(page.groupRequests.length, 3);
  await page.rejectGroups(2);
  assert.match(page.visibleText(), /任务分组加载失败/);
  await page.retry();
  assert.equal(page.groupRequests[3].query.page, 3);
  await page.resolveGroups(3, [group("latest")], 30);
  assert.match(page.visibleText(), /group-latest/);
});

test("late group filter requests cannot overwrite the new list or its loading state", async (t) => {
  const page = pageHarness(t, "grouped");
  await page.flush();
  await page.changeSeverity("high");
  await page.rejectGroups(0);
  assert.match(page.visibleText(), /正在加载任务分组/);
  await page.poll(2);
  assert.equal(page.groupRequests.length, 2);
  await page.resolveGroups(1, [group("high")], 1);
  await page.poll();
  await page.changeSeverity("low");
  await page.resolveGroups(2, [group("stale-high")], 1);
  assert.doesNotMatch(page.visibleText(), /group-high|group-stale-high/);
  await page.resolveGroups(3, [group("low")], 1);
  assert.match(page.visibleText(), /group-low/);
});

test("child page failures hide previous pages and ignore late responses", async (t) => {
  const page = pageHarness(t, "grouped");
  await page.flush();
  await page.resolveGroups(0, [group()], 1);
  await page.expandGroup();
  await page.resolve(0, [finding("first-child")], 30);
  await page.poll();
  await page.changeGroupPage(3);
  assert.equal(page.paginationCount(), 1);
  await page.reject(1);
  assert.equal(page.hasTable(), false);
  assert.match(page.visibleText(), /正在加载本组发现/);
  await page.reject(2);
  assert.match(page.visibleText(), /本组发现加载失败/);
  assert.equal(page.requests.length, 3);
  await page.retry();
  assert.equal(page.requests[3].query.page, 3);
  await page.resolve(3, [finding("third-child")], 30);
  assert.deepEqual(page.rows(), ["third-child"]);
});

test("late child success cannot overwrite a newer page or clamp using stale totals", async (t) => {
  const page = pageHarness(t, "grouped");
  await page.flush();
  await page.resolveGroups(0, [group()], 1);
  await page.expandGroup();
  await page.resolve(0, [finding("first-child")], 30);
  await page.poll();
  await page.changeGroupPage(3);
  await page.resolve(2, [finding("third-child")], 30);
  await page.resolve(1, [finding("stale-child")], 1);
  assert.deepEqual(page.rows(), ["third-child"]);
  assert.equal(page.requests.length, 3);
});

test("late child filter responses cannot affect the newly expanded group", async (t) => {
  const page = pageHarness(t, "grouped");
  await page.flush();
  await page.resolveGroups(0, [group()], 1);
  await page.expandGroup();
  await page.changeSeverity("low");
  await page.resolveGroups(1, [group()], 1);
  await page.expandGroup();
  await page.reject(0);
  assert.match(page.visibleText(), /正在加载本组发现/);
  await page.resolve(1, [finding("low-child")], 1);
  assert.deepEqual(page.rows(), ["low-child"]);
});

test("initial asset-tree failure exposes retry instead of an empty tree", async (t) => {
  const page = pageHarness(t, "asset", { deferAssetTree: true });
  await page.flush();
  await page.resolve(0, [], 0);
  await page.rejectTree(0);
  assert.match(page.visibleText(), /资产树加载失败/);
  assert.equal(page.hasAssetTree(), false);
  await page.retry("重新加载资产树");
  await page.resolveTree(1);
  assert.doesNotMatch(page.visibleText(), /加载失败/);
});

test("a successful empty group list shows no matches only after loading", async (t) => {
  const page = pageHarness(t, "grouped");
  await page.flush();
  assert.doesNotMatch(page.visibleText(), /没有匹配的发现/);
  await page.resolveGroups(0, [], 0);
  assert.match(page.visibleText(), /没有匹配的发现/);
  assert.doesNotMatch(page.visibleText(), /正在加载|加载失败/);
});

test("group polling deduplicates slow list and child requests", async (t) => {
  const page = pageHarness(t, "grouped");
  await page.flush();
  await page.poll(2);
  assert.equal(page.groupRequests.length, 1);
  await page.resolveGroups(0, [group()], 1);
  await page.expandGroup();
  await page.resolve(0, [finding("saved-child")], 30);
  await page.poll(2);
  assert.equal(page.groupRequests.length, 2);
  assert.equal(page.requests.length, 2);
  await page.rejectGroups(1);
  await page.reject(1);
  assert.deepEqual(page.rows(), ["saved-child"]);
});

test("a new group page-size query clears previous rows and ignores a late page failure", async (t) => {
  const page = pageHarness(t, "grouped");
  await page.flush();
  await page.resolveGroups(0, [group()], 1);
  await page.expandGroup();
  await page.resolve(0, [finding("old-child")], 30);
  await page.changeGroupPage(2);
  await page.resolve(1, [finding("previous-page")], 30);
  await page.poll();
  await page.changeGroupPageSize(50);
  await page.reject(2);
  assert.equal(page.hasTable(), false);
  assert.match(page.visibleText(), /正在加载本组发现/);
  assert.equal(page.requests[3].query.page, 1);
  assert.equal(page.requests[3].query.pageSize, 50);
  await page.resolve(3, [finding("new-size-child")], 30);
  assert.deepEqual(page.rows(), ["new-size-child"]);
});

test("a child request finishing while another view is open settles its reusable group state", async (t) => {
  const page = pageHarness(t, "grouped");
  await page.flush();
  await page.resolveGroups(0, [group()], 1);
  await page.expandGroup();
  await page.changeView("flat");
  await page.reject(0);
  await page.changeView("grouped");
  await page.resolveGroups(1, [group()], 1);
  assert.match(page.visibleText(), /本组发现加载失败/);
  assert.doesNotMatch(page.visibleText(), /正在加载本组发现/);
  await page.retry();
  await page.resolve(2, [finding("returned-child")], 1);
  assert.deepEqual(page.rows(), ["returned-child"]);
});

test("returning to an earlier filter cannot revive an obsolete child request", async (t) => {
  const page = pageHarness(t, "grouped");
  await page.flush();
  await page.resolveGroups(0, [group()], 1);
  await page.expandGroup();
  await page.changeSeverity("low");
  await page.changeSeverity("all");
  await page.resolveGroups(2, [group()], 1);
  await page.resolve(0, [finding("obsolete-child")], 1);
  // The restored query keeps its expanded group and starts a fresh child request.
  assert.equal(page.hasTable(), false);
  assert.equal(page.requests.length, 2);
  await page.resolve(1, [finding("current-child")], 1);
  assert.deepEqual(page.rows(), ["current-child"]);
});

test("asset-tree refresh failure retains its tree and retry replaces it", async (t) => {
  const page = pageHarness(t, "asset", { deferAssetTree: true });
  await page.flush();
  await page.resolve(0, [finding("removed")], 1);
  await page.resolveTree(0, [{ key: "retained-asset" }], 1);
  await page.deleteFinding(finding("removed"));
  await page.finishDelete();
  await page.flush();
  await page.rejectTree(1);
  assert.match(page.visibleText(), /资产树更新失败，正在显示上次结果/);
  assert.deepEqual(page.assetKeys(), ["retained-asset"]);
  await page.retry("重试资产树");
  await page.resolveTree(2, [{ key: "fresh-asset" }], 1);
  assert.deepEqual(page.assetKeys(), ["fresh-asset"]);
});

test("old asset-tree requests cannot overwrite a new filter or clear its loading state", async (t) => {
  const page = pageHarness(t, "asset", { deferAssetTree: true });
  await page.flush();
  await page.changeSeverity("low");
  await page.rejectTree(0);
  assert.match(page.visibleText(), /正在加载资产树/);
  assert.equal(page.hasAssetTree(), false);
  await page.resolveTree(1, [{ key: "low-asset" }], 1);
  assert.deepEqual(page.assetKeys(), ["low-asset"]);
});

test("a successful out-of-range group result loads the corrected page", async (t) => {
  const page = pageHarness(t, "grouped");
  await page.flush();
  await page.resolveGroups(0, [group()], 30);
  await page.changePage(3);
  await page.resolveGroups(1, [], 10);
  assert.equal(page.groupRequests.length, 3);
  assert.equal(page.groupRequests[2].query.page, 1);
  assert.equal(page.paginationCount(), 0);
  await page.resolveGroups(2, [group("corrected")], 10);
  assert.match(page.visibleText(), /group-corrected/);
});

test("a successful out-of-range child result loads the corrected page", async (t) => {
  const page = pageHarness(t, "grouped");
  await page.flush();
  await page.resolveGroups(0, [group()], 1);
  await page.expandGroup();
  await page.resolve(0, [finding("first-child")], 30);
  await page.changeGroupPage(3);
  await page.resolve(1, [], 10);
  assert.deepEqual(
    page.requests.map(({ query }) => query.page),
    [1, 3, 1],
  );
  assert.equal(page.hasTable(), false);
  await page.resolve(2, [finding("corrected-child")], 10);
  assert.deepEqual(page.rows(), ["corrected-child"]);
});

test("a deletion finishing during child navigation supersedes that pending page without clamping it", async (t) => {
  const page = pageHarness(t, "grouped");
  await page.flush();
  await page.resolveGroups(0, [group()], 1);
  await page.expandGroup();
  const removed = finding("removed");
  await page.resolve(0, [removed], 30);
  await page.deleteFinding(removed);
  await page.changeGroupPage(2);
  await page.finishDelete();
  await page.flush();
  assert.equal(page.requests.length, 3);
  assert.equal(page.requests[2].query.page, 2);
  await page.resolve(1, [removed], 30);
  assert.equal(page.hasTable(), false);
  assert.match(page.visibleText(), /正在加载本组发现/);
  await page.resolve(2, [finding("fresh-child")], 29);
  assert.deepEqual(page.rows(), ["fresh-child"]);
});

test("group-list page-size navigation resets to page one and rejects the old page snapshot", async (t) => {
  const page = pageHarness(t, "grouped");
  await page.flush();
  await page.resolveGroups(0, [group("first")], 30);
  await page.changePage(3);
  await page.resolveGroups(1, [group("third")], 30);
  await page.poll();
  await page.changePageSize(20);
  await page.resolveGroups(2, [group("stale-page")], 1);
  assert.doesNotMatch(page.visibleText(), /group-first|group-stale-page/);
  assert.equal(page.groupRequests.length, 4);
  assert.equal(page.groupRequests[3].query.page, 1);
  assert.equal(page.groupRequests[3].query.pageSize, 20);
  assert.equal(page.paginationCount(), 0);
  await page.resolveGroups(3, [group("new-size")], 30);
  assert.match(page.visibleText(), /group-new-size/);
});

test("selected bulk status preserves failed selection and reports individual failures", async (t) => {
  const page = pageHarness(t, "flat");
  await page.flush();
  await page.resolve(0, [finding("1"), finding("2")], 2);
  await page.selectFinding("1");
  await page.selectFinding("2");
  await page.bulkStatus("fixed");
  assert.equal(page.statusUpdates[0].id, "1");
  page.statusUpdates[0].resolve({});
  await page.flush();
  assert.equal(page.statusUpdates[1].id, "2");
  page.statusUpdates[1].reject(new Error("permission denied"));
  await page.flush();
  assert.deepEqual(page.selected(), ["2"]);
  assert.match(page.visibleText(), /#2: permission denied/);
});

test("selected bulk delete completes other records after a failure", async (t) => {
  const page = pageHarness(t, "flat");
  await page.flush();
  await page.resolve(0, [finding("1"), finding("2")], 2);
  await page.selectFinding("1");
  await page.selectFinding("2");
  await page.bulkDelete();
  page.deletes[0].reject(new Error("cannot delete"));
  await page.flush();
  assert.equal(page.deletes[1].id, "2");
  page.deletes[1].resolve({ deleted: true });
  await page.flush();
  assert.deepEqual(page.selected(), ["1"]);
  assert.match(page.visibleText(), /#1: cannot delete/);
});

test("task group expansion survives returning from a detail route under the same filter", async (t) => {
  const storage = localStorage;
  storage.clear();
  const first = pageHarness(t, "grouped", { storage });
  await first.flush();
  await first.resolveGroups(0, [group()], 1);
  await first.expandGroup();
  await first.resolve(0, [finding("1")], 1);
  await first.leave();
  const back = pageHarness(t, "grouped", { storage });
  await back.flush();
  await back.resolveGroups(0, [group()], 1);
  assert.equal(back.requests.length, 1);
  await back.resolve(0, [finding("1")], 1);
  assert.deepEqual(back.rows(), ["1"]);
});

test("selected task autoopens once and a deliberate collapse persists on back", async (t) => {
  const storage = localStorage;
  storage.clear();
  storage.setItem("artex_finding_list_preferences", JSON.stringify({ view: "grouped", task: "1" }));
  const first = pageHarness(t, "grouped", { storage, taskOptions: [{ id: 1 }] });
  await first.flush();
  await first.resolveGroups(0, [group()], 1);
  assert.equal(first.requests.length, 1);
  await first.resolve(0, [finding("1")], 1);
  await first.expandGroup();
  assert.equal(first.hasTable(), false);
  await first.leave();
  const back = pageHarness(t, "grouped", { storage, taskOptions: [{ id: 1 }] });
  await back.flush();
  await back.resolveGroups(0, [group()], 1);
  assert.equal(back.requests.length, 0);
  assert.equal(back.hasTable(), false);
});

test("raw reports stay flat while asset and task table feeds request folders with original row evidence", async (t) => {
  const raw = pageHarness(t, "flat");
  await raw.flush();
  assert.equal(raw.requests[0].kind, undefined);
  await raw.resolve(0, [finding("7")], 1);
  assert.deepEqual(raw.folderIds(), []);
  await raw.leave();
  const asset = pageHarness(t, "asset");
  await asset.flush();
  assert.equal(asset.requests[0].kind, "cases");
  assert.equal(asset.requests[0].originalRows, true);
  const folder = { case: { id: "42", title: "Merged" }, matched_ids: [7] };
  await asset.resolve(0, [folder], 1);
  assert.equal(asset.folderIds()[0], "42");
  await asset.leave();
  const task = pageHarness(t, "grouped");
  await task.flush();
  await task.resolveGroups(0, [group()], 1);
  await task.expandGroup();
  assert.equal(task.requests[0].kind, "cases");
  assert.equal(task.requests[0].originalRows, true);
  await task.resolve(0, [folder], 1);
  assert.equal(task.folderIds()[0], "42");
});

test("single status mutation applies returned manual review metadata before a refresh completes", async (t) => {
  const page = pageHarness(t, "flat");
  await page.flush();
  await page.resolve(0, [finding("1")], 1);
  await page.changeStatus("1", "confirmed");
  page.statusUpdates[0].resolve({
    status: "confirmed",
    reviewed_by: "ARTEX (shared admin)",
    reviewed_at: "2026-10-10T01:00:00Z",
    reviewed_status: "confirmed",
  });
  await page.flush();
  page.assertReview("1", "2026-10-10T01:00:00Z");
});

test("bulk status mutation applies each returned review snapshot immediately", async (t) => {
  const page = pageHarness(t, "flat");
  await page.flush();
  await page.resolve(0, [finding("1"), finding("2")], 2);
  await page.selectFinding("1");
  await page.selectFinding("2");
  await page.bulkStatus("confirmed");
  page.statusUpdates[0].resolve({
    status: "confirmed",
    reviewed_by: "ARTEX (shared admin)",
    reviewed_at: "2026-10-10T01:00:00Z",
    reviewed_status: "confirmed",
  });
  await page.flush();
  page.assertReview("1", "2026-10-10T01:00:00Z");
  page.assertReview("2", null);
  page.statusUpdates[1].resolve({
    status: "confirmed",
    reviewed_by: "ARTEX (shared admin)",
    reviewed_at: "2026-10-10T02:00:00Z",
    reviewed_status: "confirmed",
  });
  await page.flush();
  page.assertReview("2", "2026-10-10T02:00:00Z");
});

test("a stale poll cannot erase a single status response's manual review snapshot", async (t) => {
  const page = pageHarness(t, "flat");
  await page.flush();
  await page.resolve(0, [finding("1")], 1);
  await page.poll();
  await page.changeStatus("1", "confirmed");
  page.statusUpdates[0].resolve({
    status: "confirmed",
    reviewed_by: "ARTEX (shared admin)",
    reviewed_at: "2026-10-10T01:00:00Z",
    reviewed_status: "confirmed",
  });
  await page.flush();
  await page.resolve(1, [finding("1")], 1);
  page.assertReview("1", "2026-10-10T01:00:00Z");
});

test("a stale poll cannot erase early bulk status results while later records are pending", async (t) => {
  const page = pageHarness(t, "flat");
  await page.flush();
  await page.resolve(0, [finding("1"), finding("2")], 2);
  await page.poll();
  await page.selectFinding("1");
  await page.selectFinding("2");
  await page.bulkStatus("confirmed");
  page.statusUpdates[0].resolve({
    status: "confirmed",
    reviewed_by: "ARTEX (shared admin)",
    reviewed_at: "2026-10-10T01:00:00Z",
    reviewed_status: "confirmed",
  });
  await page.flush();
  await page.resolve(1, [finding("1"), finding("2")], 2);
  page.assertReview("1", "2026-10-10T01:00:00Z");
  page.statusUpdates[1].resolve({
    status: "confirmed",
    reviewed_by: "ARTEX (shared admin)",
    reviewed_at: "2026-10-10T02:00:00Z",
    reviewed_status: "confirmed",
  });
  await page.flush();
});
