import { act, createElement, Suspense } from "react";

import { mount } from "../../test/render.mjs";
import { loadWebModule } from "../../test/web-module.mjs";
import { readActivityHistoryGap } from "./session-activity-fallback.ts";
import assert from "node:assert/strict";
import test from "node:test";

process.env.NEXT_PUBLIC_MOCK = "0";
const { useSessionActivityFallback } = loadWebModule("../hooks/use-session-activity-fallback.ts", import.meta.url);
const { api } = loadWebModule("./api.ts", import.meta.url);

const activity = (seq, worker = "mainagent") => ({ seq, worker, kind: "text", ts: String(seq), summary: String(seq) });
const page = (seqs, hasMore = true) => ({
  items: seqs.map((seq) => activity(seq)),
  earliestCursor: Math.min(...seqs),
  hasMore,
});
function deferred() {
  let resolve;
  let reject;
  const promise = new Promise((yes, no) => {
    resolve = yes;
    reject = no;
  });
  return { promise, resolve, reject };
}
async function settle() {
  for (let i = 0; i < 20; i++) await Promise.resolve();
}

test("a gap larger than the latest page reads every page back to the known anchor", async () => {
  const requests = [];
  const pages = new Map([
    [0, page([701, 702, 703])],
    [701, page([501, 502, 503])],
    [501, page([301, 302, 303])],
    [301, page([99, 100, 101])],
  ]);
  const rows = await readActivityHistoryGap(
    async (before) => {
      requests.push(before);
      return pages.get(before);
    },
    100,
    () => true,
  );
  assert.deepEqual(requests, [0, 701, 501, 301]);
  assert.deepEqual(
    rows.map((row) => row.seq),
    [101, 301, 302, 303, 501, 502, 503, 701, 702, 703],
  );
});

test("empty history starts at zero and overlapping pages deduplicate by sequence", async () => {
  const pages = new Map([
    [0, page([3, 4])],
    [3, page([1, 2, 3], false)],
  ]);
  const rows = await readActivityHistoryGap(
    async (before) => pages.get(before),
    0,
    () => true,
  );
  assert.deepEqual(
    rows.map((row) => row.seq),
    [1, 2, 3, 4],
  );
});

test("cancellation during an older page discards the entire partial gap", async () => {
  let current = true;
  const older = deferred();
  const requests = [];
  const result = readActivityHistoryGap(
    (before) => {
      requests.push(before);
      return before === 0 ? Promise.resolve(page([5, 6])) : older.promise;
    },
    1,
    () => current,
  );
  await settle();
  current = false;
  older.resolve(page([3, 4]));
  assert.equal(await result, undefined);
  assert.deepEqual(requests, [0, 5]);
});

test("a failed or nonadvancing older page never publishes a partial gap", async () => {
  await assert.rejects(
    readActivityHistoryGap(
      async (before) => {
        if (before === 0) return page([5, 6]);
        throw new Error("offline");
      },
      1,
      () => true,
    ),
    /offline/,
  );
  await assert.rejects(
    readActivityHistoryGap(
      async () => page([5, 6]),
      1,
      () => true,
    ),
    /did not advance/,
  );
});

async function fallbackHarness(t, options = {}) {
  t.mock.timers.enable({ apis: ["setTimeout"] });
  const { render: draw } = mount(t);
  const requests = [];
  const storeRef = { current: { "main:0": { loaded: true, items: [activity(100)], earliestSeq: 100, hasMore: true } } };
  const atBottomRef = { current: true };
  const pendingNavigation = Promise.withResolvers();
  let values = { taskId: "A", activeKey: "main:0", sseLive: false, active: {}, ...options };
  let updates = 0;
  const request = (fields) => {
    const item = { ...fields, ...deferred() };
    requests.push(item);
    return item.promise;
  };
  t.mock.method(api, "activityHistory", (taskId, session, before, limit) =>
    request({ taskId, session, before, limit }),
  );
  t.mock.method(api, "activity", (taskId, query) => request({ taskId, ...query }));
  const patchStore = (key, update) => {
    const current = storeRef.current[key];
    const next = update(current);
    if (next !== current) {
      storeRef.current = { ...storeRef.current, [key]: next };
      updates++;
    }
  };
  function Probe({ taskId, activeKey, sseLive, active, suspend }) {
    useSessionActivityFallback({
      taskId,
      activeKey,
      sseLive,
      loaded: !!storeRef.current[activeKey]?.loaded,
      inherited: !!active.inherited,
      storeRef,
      atBottomRef,
      patchStore,
    });
    if (suspend) throw pendingNavigation.promise;
    return null;
  }
  async function render(next = {}, commit = true) {
    values = { ...values, ...next };
    await draw(createElement(Suspense, { fallback: null }, createElement(Probe, { ...values, suspend: !commit })));
  }
  await render();
  return {
    requests,
    storeRef,
    render,
    updates: () => updates,
    tick: () => act(async () => t.mock.timers.tick(2000)),
    resolve: (index, result) => act(async () => requests[index].resolve(result)),
    reject: (index) => act(async () => requests[index].reject(new Error("offline"))),
    stop: () => draw(null),
  };
}

test("polls serialize, retry a failed gap from its old anchor, and avoid duplicate updates", async (t) => {
  const view = await fallbackHarness(t);
  await view.tick();
  await view.tick();
  assert.equal(view.requests.length, 1, "no overlapping tick while latest request is pending");
  await view.resolve(0, page([301, 302]));
  assert.equal(view.requests[1].before, 301);
  assert.equal(view.updates(), 0, "do not publish the latest page before recovering the gap");
  await view.reject(1);
  await view.tick();
  assert.equal(view.requests[2].before, 0);
  await view.resolve(2, page([101, 102], false));
  assert.equal(view.updates(), 1);
  await view.tick();
  await view.resolve(3, page([101, 102], false));
  assert.equal(view.updates(), 1);
  await view.stop();
});

test("the production poll recovers a 501-row outage across all 200-row history pages", async (t) => {
  const view = await fallbackHarness(t);
  const seqs = (from, count) => Array.from({ length: count }, (_, index) => from + index);
  await view.tick();
  assert.equal(view.requests[0].limit, 200);
  await view.resolve(0, page(seqs(402, 200)));
  assert.equal(view.requests[1].before, 402);
  await view.resolve(1, page(seqs(202, 200)));
  assert.equal(view.requests[2].before, 202);
  await view.resolve(2, page(seqs(2, 200), false));
  assert.deepEqual(
    Array.from(view.storeRef.current["main:0"].items, (row) => row.seq),
    seqs(100, 502),
  );
  assert.equal(view.updates(), 1);
  await view.stop();
});

test("returning to the same task and session cannot revive an old scope", async (t) => {
  const view = await fallbackHarness(t);
  await view.tick();
  await view.render({ taskId: "B" });
  await view.render({ taskId: "A" });
  await view.resolve(0, page([101, 102], false));
  assert.equal(view.updates(), 0);
  await view.tick();
  assert.equal(view.requests.length, 2);
  await view.resolve(1, page([101, 102], false));
  assert.equal(view.updates(), 1);
  await view.stop();
});

test("session/task switches discard pending rows before effect cleanup and never revive A", async (t) => {
  const view = await fallbackHarness(t);
  await view.tick();
  view.storeRef.current["intent:7"] = { loaded: true, items: [activity(200)], earliestSeq: 200 };
  await view.render({ activeKey: "intent:7" }, false);
  await view.resolve(0, page([101, 102], false));
  assert.equal(view.updates(), 0);
  await view.render();
  await view.tick();
  assert.equal(view.requests[1].session, "intent:7");
  await view.render({ taskId: "B" });
  await view.render({ taskId: "A", activeKey: "main:0" });
  await view.resolve(1, page([201, 202], false));
  assert.equal(view.updates(), 0);
  await view.tick();
  assert.equal(view.requests[2].taskId, "A");
  assert.equal(view.requests[2].session, "main:0");
  await view.stop();
});

test("SSE recovery and unmount discard pending pages and stop retry timers", async (t) => {
  const view = await fallbackHarness(t);
  await view.tick();
  await view.resolve(0, page([301, 302]));
  await view.render({ sseLive: true }, false);
  await view.resolve(1, page([101, 102], false));
  assert.equal(view.updates(), 0);
  await view.render();
  await view.tick();
  assert.equal(view.requests.length, 2);
  await view.render({ sseLive: false });
  await view.tick();
  await view.stop();
  await view.resolve(2, page([101, 102], false));
  await view.tick();
  assert.equal(view.updates(), 0);
  assert.equal(view.requests.length, 3);
});

test("an SSE row arriving during a poll is deduplicated and retained", async (t) => {
  const view = await fallbackHarness(t);
  await view.tick();
  view.storeRef.current["main:0"].items.push(activity(102));
  await view.resolve(0, page([100, 101, 102], false));
  assert.deepEqual(
    Array.from(view.storeRef.current["main:0"].items, (row) => row.seq),
    [100, 101, 102],
  );
  assert.equal(view.updates(), 1);
  await view.stop();
});

test("only loaded local transcripts poll, and active system scanning advances over unrelated rows", async (t) => {
  const view = await fallbackHarness(t, { active: { inherited: true } });
  await view.tick();
  assert.equal(view.requests.length, 0);
  await view.render({ active: {}, activeKey: "plan" });
  await view.tick();
  assert.equal(view.requests.length, 0, "first history load owns an unloaded session");
  view.storeRef.current.system = { loaded: true, items: [activity(50, "system")], earliestSeq: 50 };
  await view.render({ activeKey: "system" });
  await view.tick();
  assert.equal(view.requests[0].since, 50);
  await view.resolve(0, { items: [activity(51), activity(52, "system")], cursor: 52 });
  assert.deepEqual(
    Array.from(view.storeRef.current.system.items, (row) => row.seq),
    [50, 52],
  );
  await view.tick();
  assert.equal(view.requests[1].since, 52);
  await view.resolve(1, { items: [activity(53)], cursor: 53 });
  assert.equal(view.updates(), 1);
  await view.tick();
  assert.equal(view.requests[2].since, 53);
  await view.stop();
});
