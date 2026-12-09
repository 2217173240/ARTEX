import ts from "typescript";

import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import path from "node:path";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { runInNewContext } from "node:vm";

const libDir = path.dirname(fileURLToPath(import.meta.url));

function loadTS(filename, context = {}) {
  const module = { exports: {} };
  const output = ts.transpileModule(readFileSync(filename, "utf8"), {
    compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS },
  }).outputText;
  runInNewContext(output, {
    module,
    exports: module.exports,
    ...context,
  });
  return module.exports;
}

const sessionIntentsLib = loadTS(path.join(libDir, "session-intents.ts"));

function deferred() {
  let resolve;
  let reject;
  const promise = new Promise((yes, no) => {
    resolve = yes;
    reject = no;
  });
  return { promise, resolve, reject };
}

const sameDeps = (before, after) =>
  before && after && before.length === after.length && before.every((value, index) => Object.is(value, after[index]));

// Exercises the real exported `useSessionIntents` hook directly — no AST slicing.
function sessionIntentsHarness(initialTaskId = "A") {
  const hooks = [];
  const effects = new Map();
  const timers = new Map();
  const requests = [];
  const writesAfterUnmount = [];
  let taskId = initialTaskId;
  let nextHook = 0;
  let nextTimer = 0;
  let dirty = true;
  let mounted = true;
  let view;

  const React = {
    useState(initial) {
      const index = nextHook++;
      if (!hooks[index]) hooks[index] = { value: typeof initial === "function" ? initial() : initial };
      const set = (update) => {
        if (!mounted) {
          writesAfterUnmount.push(index);
          return;
        }
        const value = typeof update === "function" ? update(hooks[index].value) : update;
        if (!Object.is(value, hooks[index].value)) {
          hooks[index].value = value;
          dirty = true;
        }
      };
      return [hooks[index].value, set];
    },
    useRef(initial) {
      const index = nextHook++;
      if (!hooks[index]) hooks[index] = { current: initial };
      return hooks[index];
    },
    useMemo(factory, deps) {
      const index = nextHook++;
      if (!sameDeps(hooks[index]?.deps, deps)) hooks[index] = { deps, value: factory() };
      return hooks[index].value;
    },
    useCallback(callback, deps) {
      const index = nextHook++;
      if (!sameDeps(hooks[index]?.deps, deps)) hooks[index] = { deps, value: callback };
      return hooks[index].value;
    },
    useEffect(callback, deps) {
      const index = nextHook++;
      if (sameDeps(hooks[index]?.deps, deps)) {
        effects.delete(index);
        return;
      }
      effects.set(index, () => {
        hooks[index]?.cleanup?.();
        hooks[index] = { deps, cleanup: callback() };
      });
    },
  };

  const api = {
    taskIntentAssets: async () => [],
    intentsPage(requestTaskId, beforeID, limit) {
      const request = { taskId: requestTaskId, beforeID, limit, ...deferred() };
      requests.push(request);
      return request.promise;
    },
  };

  const visibilityPoll = loadTS(path.join(libDir, "visibility-poll.ts"), {
    document: { hidden: false, addEventListener: () => undefined, removeEventListener: () => undefined },
    setInterval(callback, delay) {
      const id = ++nextTimer;
      timers.set(id, { callback, delay });
      return id;
    },
    clearInterval: (id) => timers.delete(id),
  });

  const hookMod = loadTS(path.join(libDir, "../hooks/use-session-intents.ts"), {
    require: (name) =>
      ({
        react: React,
        "@/lib/api": { api },
        "@/lib/session-intents": sessionIntentsLib,
        "@/lib/visibility-poll": visibilityPoll,
      })[name],
  });

  const runSessionIntents = hookMod.useSessionIntents;

  async function flush({ commitEffects = true } = {}) {
    for (let turn = 0; turn < 20; turn++) {
      if (mounted && dirty) {
        dirty = false;
        nextHook = 0;
        view = runSessionIntents(taskId);
      }
      if (mounted && commitEffects) {
        const pending = [...effects.values()];
        effects.clear();
        for (const effect of pending) effect();
      }
      await Promise.resolve();
      if (!dirty && (!commitEffects || effects.size === 0)) {
        await Promise.resolve();
        await Promise.resolve();
        await Promise.resolve();
        if (!dirty) return;
      }
    }
    assert.fail("useSessionIntents failed to settle");
  }

  return {
    requests,
    writesAfterUnmount,
    flush,
    state: () => view,
    olderIDs: () => Array.from(view.olderIntents, (intent) => intent.id),
    loadOlder: () => view.loadOlderIntents(),
    async changeTask(next, options) {
      taskId = next;
      dirty = true;
      await flush(options);
    },
    async resolve(index, items = [], hasMore = false, options) {
      requests[index].resolve({ items, hasMore });
      await flush(options);
    },
    async reject(index) {
      requests[index].reject(new Error("controlled failure"));
      await flush();
    },
    unmount() {
      mounted = false;
      dirty = false;
      effects.clear();
      for (const hook of hooks) hook?.cleanup?.();
    },
  };
}

const intent = (id, state = "open") => ({ id: String(id), state });

async function loadedTask() {
  const page = sessionIntentsHarness();
  await page.flush();
  await page.resolve(0, [intent(100)], true);
  return page;
}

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

test("older pagination uses the oldest loaded ID and suppresses same-tick duplicate clicks", async () => {
  const page = await loadedTask();
  page.loadOlder();
  page.loadOlder();
  await page.flush();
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

test("delayed older results from A do not appear after navigation to B", async () => {
  const page = await loadedTask();
  page.loadOlder();
  await page.flush();
  await page.changeTask("B");
  await page.resolve(2, [intent(200)], true);
  await page.resolve(1, [intent(99)], true);
  assert.deepEqual(page.olderIDs(), []);
  assert.equal(page.state().hasLoadedOlderIntentsPage, false);
  assert.equal(page.state().olderIntentsHasMore, false);
  assert.equal(page.state().loadingOlderIntents, false);
});

test("task navigation invalidates A before the replacement list effect runs", async () => {
  const page = await loadedTask();
  page.loadOlder();
  await page.flush();
  await page.changeTask("B", { commitEffects: false });
  await page.resolve(1, [intent(99)], true, { commitEffects: false });
  assert.deepEqual(page.olderIDs(), []);
  assert.equal(page.state().hasLoadedOlderIntentsPage, false);
  assert.equal(page.state().olderIntentsHasMore, false);
  await page.flush();
  assert.equal(page.requests[2].taskId, "B");
});

test("A to B to A does not revive the first A pagination request", async () => {
  const page = await loadedTask();
  page.loadOlder();
  await page.flush();
  await page.changeTask("B");
  await page.changeTask("A");
  await page.resolve(3, [intent(300)], true);
  page.loadOlder();
  await page.flush();
  assert.equal(page.requests.length, 5);
  await page.resolve(1, [intent(99)], true);
  assert.deepEqual(page.olderIDs(), []);
  assert.equal(page.state().loadingOlderIntents, true);
  await page.resolve(4, [intent(299)], false);
  assert.deepEqual(page.olderIDs(), ["299"]);
  assert.equal(page.state().loadingOlderIntents, false);
});

test("unmount prevents pending older results and finally from calling state setters", async () => {
  const page = await loadedTask();
  page.loadOlder();
  await page.flush();
  page.unmount();
  await page.resolve(1, [intent(99)], true);
  assert.deepEqual(page.writesAfterUnmount, []);
});

test("an old A finally cannot clear B's loading flag or unlock its pending request", async () => {
  const page = await loadedTask();
  page.loadOlder();
  await page.flush();
  await page.changeTask("B");
  await page.resolve(2, [intent(200)], true);
  page.loadOlder();
  await page.flush();
  assert.equal(page.requests.length, 4);
  await page.reject(1);
  assert.equal(page.state().loadingOlderIntents, true);
  page.loadOlder();
  assert.equal(page.requests.length, 4);
  await page.resolve(3, [intent(199)], false);
  assert.deepEqual(page.olderIDs(), ["199"]);
  assert.equal(page.state().loadingOlderIntents, false);
});

test("a rejected older page releases the lock so the same page can be retried", async () => {
  const page = await loadedTask();
  page.loadOlder();
  await page.flush();
  await page.reject(1);
  assert.deepEqual(page.olderIDs(), []);
  assert.equal(page.state().hasLoadedOlderIntentsPage, false);
  assert.equal(page.state().loadingOlderIntents, false);
  page.loadOlder();
  await page.flush();
  assert.equal(page.requests.length, 3);
  assert.equal(page.requests[2].beforeID, 100);
  await page.resolve(2, [intent(99)], false);
  assert.deepEqual(page.olderIDs(), ["99"]);
  assert.equal(page.state().hasLoadedOlderIntentsPage, true);
  assert.equal(page.state().loadingOlderIntents, false);
});
