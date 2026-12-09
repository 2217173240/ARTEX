import { act, createElement, Suspense, useLayoutEffect } from "react";

import { mount } from "../../test/render.mjs";
import { loadWebModule } from "../../test/web-module.mjs";
import * as sessionIntentsLib from "./session-intents.ts";
import assert from "node:assert/strict";
import test from "node:test";

const { useSessionIntents } = loadWebModule("../hooks/use-session-intents.ts", import.meta.url);
const { api } = loadWebModule("./api.ts", import.meta.url);

async function loadedTask(t, trackUnmount = false) {
  const { render } = mount(t);
  const requests = [];
  const writesAfterUnmount = [];
  let view;
  let taskId = "A";
  let unmounted = false;
  const pendingNavigation = Promise.withResolvers();
  t.mock.method(api, "taskIntentAssets", async () => []);
  t.mock.method(api, "intentsPage", (taskId, beforeID, limit) => {
    const request = { taskId, beforeID, limit, ...Promise.withResolvers() };
    requests.push(request);
    return request.promise;
  });

  if (trackUnmount) {
    // React intentionally ignores post-unmount writes. Observe the actual dispatches as well as the rendered result.
    const react = loadWebModule("react", import.meta.url);
    const useState = react.useState;
    t.mock.method(react, "useState", (initial) => {
      const [value, dispatch] = useState(initial);
      return [
        value,
        (update) => {
          if (unmounted) writesAfterUnmount.push(update);
          dispatch(update);
        },
      ];
    });
  }

  function Probe({ id, suspend }) {
    const next = useSessionIntents(id);
    useLayoutEffect(() => {
      view = next;
    });
    if (suspend) throw pendingNavigation.promise;
    return null;
  }
  const draw = (suspend = false) =>
    render(createElement(Suspense, { fallback: null }, createElement(Probe, { id: taskId, suspend })));
  const resolve = (index, items, hasMore) => act(async () => requests[index].resolve({ items, hasMore }));
  await draw();
  await resolve(0, [intent(100)], true);
  return {
    requests,
    writesAfterUnmount,
    resolve,
    state: () => view,
    olderIDs: () => view.olderIntents.map((row) => row.id),
    loadOlder: () => act(() => view.loadOlderIntents()),
    reject: (index) => act(async () => requests[index].reject(new Error("offline"))),
    async changeTask(id, suspend = false) {
      taskId = id;
      await draw(suspend);
    },
    finishNavigation: () => draw(),
    async unmount() {
      await render(null);
      unmounted = true;
    },
  };
}

const intent = (id, state = "open") => ({ id: String(id), state });

test("pure session-intents helpers merge displaced first-page intents, deduplicate, and patch state", () => {
  const displaced = sessionIntentsLib.findDisplacedFirstPageIntents(
    [intent(105), intent(100), intent(95)],
    [intent(110), intent(105)],
    true,
  );
  assert.deepEqual(
    Array.from(displaced, (n) => n.id),
    ["100", "95"],
  );

  const mergedOlder = sessionIntentsLib.mergeDisplacedOlderIntents([intent(95, "old"), intent(80)], displaced);
  assert.deepEqual(
    Array.from(mergedOlder, (n) => n.id),
    ["95", "80", "100"],
  );

  const descending = sessionIntentsLib.mergeIntentsDescending(
    [intent(100, "running")],
    [intent(100, "open"), intent(90)],
  );
  assert.deepEqual(
    Array.from(descending, (n) => `${n.id}:${n.state}`),
    ["100:running", "90:open"],
  );

  const patched = sessionIntentsLib.patchIntentRows([intent(100, "open"), intent(90, "open")], "100", "paused");
  assert.equal(patched[0].state, "paused");
  const removed = sessionIntentsLib.patchIntentRows(patched, "100");
  assert.deepEqual(
    Array.from(removed, (n) => n.id),
    ["90"],
  );
});

test("older pagination uses the oldest loaded ID and suppresses same-tick duplicate clicks", async (t) => {
  const page = await loadedTask(t);
  page.loadOlder();
  page.loadOlder();
  assert.equal(page.requests.length, 2);
  assert.equal(page.requests[1].taskId, "A");
  assert.equal(page.requests[1].beforeID, 100);
  assert.equal(page.requests[1].limit, 300);
  assert.equal(page.state().loadingOlderIntents, true);
  await page.resolve(1, [intent(100), intent(99)], true);
  assert.deepEqual(page.olderIDs(), ["99"]);
  assert.equal(page.state().hasLoadedOlderIntentsPage, true);
  assert.equal(page.state().olderIntentsHasMore, true);
  assert.equal(page.state().loadingOlderIntents, false);
  page.loadOlder();
  assert.equal(page.requests[2].beforeID, 99);
});

test("delayed older results from A do not appear after navigation to B", async (t) => {
  const page = await loadedTask(t);
  page.loadOlder();
  await page.changeTask("B");
  await page.resolve(2, [intent(200)], true);
  await page.resolve(1, [intent(99)], true);
  assert.deepEqual(page.olderIDs(), []);
  assert.equal(page.state().hasLoadedOlderIntentsPage, false);
  assert.equal(page.state().olderIntentsHasMore, false);
  assert.equal(page.state().loadingOlderIntents, false);
});

test("task navigation invalidates A before the replacement list effect runs", async (t) => {
  const page = await loadedTask(t);
  page.loadOlder();
  await page.changeTask("B", true);
  assert.equal(page.requests.length, 2);
  await page.resolve(1, [intent(99)], true);
  assert.deepEqual(page.olderIDs(), []);
  assert.equal(page.state().hasLoadedOlderIntentsPage, false);
  assert.equal(page.state().olderIntentsHasMore, false);
  await page.finishNavigation();
  assert.equal(page.requests[2].taskId, "B");
});

test("A to B to A does not revive the first A pagination request", async (t) => {
  const page = await loadedTask(t);
  page.loadOlder();
  await page.changeTask("B");
  await page.changeTask("A");
  await page.resolve(3, [intent(300)], true);
  page.loadOlder();
  assert.equal(page.requests.length, 5);
  await page.resolve(1, [intent(99)], true);
  assert.deepEqual(page.olderIDs(), []);
  assert.equal(page.state().loadingOlderIntents, true);
  await page.resolve(4, [intent(299)], false);
  assert.deepEqual(page.olderIDs(), ["299"]);
  assert.equal(page.state().loadingOlderIntents, false);
});

test("unmount prevents pending older results and finally from calling state setters", async (t) => {
  const page = await loadedTask(t, true);
  page.loadOlder();
  await page.unmount();
  await page.resolve(1, [intent(99)], true);
  assert.deepEqual(page.writesAfterUnmount, []);
});

test("an old A finally cannot clear B's loading flag or unlock its pending request", async (t) => {
  const page = await loadedTask(t);
  page.loadOlder();
  await page.changeTask("B");
  await page.resolve(2, [intent(200)], true);
  page.loadOlder();
  assert.equal(page.requests.length, 4);
  await page.reject(1);
  assert.equal(page.state().loadingOlderIntents, true);
  page.loadOlder();
  assert.equal(page.requests.length, 4);
  await page.resolve(3, [intent(199)], false);
  assert.deepEqual(page.olderIDs(), ["199"]);
  assert.equal(page.state().loadingOlderIntents, false);
});

test("a rejected older page releases the lock so the same page can be retried", async (t) => {
  const page = await loadedTask(t);
  page.loadOlder();
  await page.reject(1);
  assert.deepEqual(page.olderIDs(), []);
  assert.equal(page.state().hasLoadedOlderIntentsPage, false);
  assert.equal(page.state().loadingOlderIntents, false);
  page.loadOlder();
  assert.equal(page.requests.length, 3);
  assert.equal(page.requests[2].beforeID, 100);
  await page.resolve(2, [intent(99)], false);
  assert.deepEqual(page.olderIDs(), ["99"]);
  assert.equal(page.state().hasLoadedOlderIntentsPage, true);
  assert.equal(page.state().loadingOlderIntents, false);
});
