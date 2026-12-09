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
    compilerOptions: { target: ts.ScriptTarget.ES2022, module: ts.ModuleKind.CommonJS, jsx: ts.JsxEmit.ReactJSX },
  }).outputText;
  runInNewContext(output, {
    module,
    exports: module.exports,
    ...context,
  });
  return module.exports;
}

const { nextSideStreamLive } = loadTS(path.join(libDir, "side-questions-poll.ts"));

test("nextSideStreamLive transitions streamLive cleanly across stream lifecycle", () => {
  assert.equal(nextSideStreamLive(false, { type: "open" }), true);
  assert.equal(nextSideStreamLive(false, { type: "snapshot", status: "running" }), true);
  assert.equal(nextSideStreamLive(true, { type: "snapshot", status: "completed" }), false);
  assert.equal(nextSideStreamLive(true, { type: "snapshot", status: "failed" }), false);
  assert.equal(nextSideStreamLive(true, { type: "error" }), false);
  assert.equal(nextSideStreamLive(true, { type: "cleared" }), false);
  assert.equal(nextSideStreamLive(true, { type: "cleanup" }), false);
});

const sameDeps = (a, b) => a && b && a.length === b.length && a.every((item, index) => Object.is(item, b[index]));

function sideQuestionsHarness({ initialRunningItem }) {
  const hooks = [];
  const effects = [];
  const timers = new Map();
  const streams = [];
  let hookIndex = 0;
  let timerId = 0;
  let dirty = true;
  let result;
  let historyCalls = 0;
  let currentItems = [initialRunningItem];

  const React = {
    useState(initial) {
      const i = hookIndex++;
      if (!hooks[i]) hooks[i] = { value: typeof initial === "function" ? initial() : initial };
      return [
        hooks[i].value,
        (update) => {
          const next = typeof update === "function" ? update(hooks[i].value) : update;
          if (!Object.is(next, hooks[i].value)) {
            hooks[i].value = next;
            dirty = true;
          }
        },
      ];
    },
    useRef(value) {
      const i = hookIndex++;
      hooks[i] ??= { current: value };
      return hooks[i];
    },
    useCallback(callback, deps) {
      const i = hookIndex++;
      if (!sameDeps(hooks[i]?.deps, deps)) hooks[i] = { deps, callback };
      return hooks[i].callback;
    },
    useEffect(callback, deps) {
      const i = hookIndex++;
      const before = hooks[i];
      if (!sameDeps(before?.deps, deps)) {
        hooks[i] = { deps, cleanup: before?.cleanup };
        effects.push(() => {
          hooks[i].cleanup?.();
          hooks[i].cleanup = callback();
        });
      }
    },
  };

  class FakeEventSource {
    static CONNECTING = 0;
    static OPEN = 1;
    static CLOSED = 2;
    constructor(url) {
      this.url = url;
      this.readyState = FakeEventSource.CONNECTING;
      this.listeners = new Map();
      this.closed = false;
      streams.push(this);
    }
    addEventListener(type, fn) {
      if (!this.listeners.has(type)) this.listeners.set(type, new Set());
      this.listeners.get(type).add(fn);
    }
    emit(type, event = {}) {
      for (const fn of this.listeners.get(type) ?? []) fn(event);
    }
    close() {
      this.closed = true;
      this.readyState = FakeEventSource.CLOSED;
    }
  }

  const visibilityPoll = loadTS(path.join(libDir, "visibility-poll.ts"), {
    document: { hidden: false, addEventListener: () => undefined, removeEventListener: () => undefined },
    setInterval(callback, delay) {
      const id = ++timerId;
      timers.set(id, { callback, delay });
      return id;
    },
    clearInterval(id) {
      timers.delete(id);
    },
  });

  const sidePoll = loadTS(path.join(libDir, "side-questions-poll.ts"));
  const eventStream = loadTS(path.join(libDir, "event-stream.ts"), {
    EventSource: FakeEventSource,
    require: (name) => {
      if (name === "@/lib/api") return { sseUrl: (p) => p };
      throw new Error(`unexpected require: ${name}`);
    },
  });

  const hookMod = loadTS(path.join(libDir, "../hooks/use-side-questions.ts"), {
    require: (name) =>
      ({
        react: React,
        sonner: { toast: { error: () => undefined } },
        "@/lib/api": { sseUrl: (p) => p },
        "@/lib/event-stream": eventStream,
        "@/lib/side-questions": {
          isBtwCommand: () => false,
          sideAPI: {
            history: async () => {
              historyCalls += 1;
              return {
                items: currentItems,
                current: currentItems.find((item) => item.status === "running") ?? null,
                next_cursor: 0,
                snapshot: null,
              };
            },
          },
        },
        "@/lib/side-questions-poll": sidePoll,
        "@/lib/visibility-poll": visibilityPoll,
      })[name],
    EventSource: FakeEventSource,
  });

  const runSideQuestions = hookMod.useSideQuestions;

  async function flush() {
    for (let turn = 0; turn < 20; turn++) {
      if (dirty) {
        dirty = false;
        hookIndex = 0;
        result = runSideQuestions("/api/conversations/1");
        effects.splice(0).forEach((effect) => {
          effect();
        });
      }
      await Promise.resolve();
    }
    assert.equal(dirty, false);
  }

  return {
    streams,
    flush,
    get historyCalls() {
      return historyCalls;
    },
    setItems(next) {
      currentItems = next;
    },
    openPanel() {
      result.setOpen(true);
    },
    async tickPoll() {
      for (const timer of [...timers.values()]) {
        if (timer.delay === 2000) timer.callback();
      }
      await flush();
    },
    cleanup() {
      for (const h of hooks) h?.cleanup?.();
    },
  };
}

const runningItem = (seq = 1) => ({
  id: "sq-1",
  ordinal: 1,
  client_request_id: "req-1",
  question: "status?",
  answer: "working",
  status: "running",
  model: { model: "claude", name: "claude", format: "anthropic", profile_id: 1 },
  snapshot_at: "2026-11-30T00:00:00Z",
  created_at: "2026-11-30T00:00:00Z",
  sequence: seq,
});

test("healthy SSE stream pauses fallback polling", async () => {
  const h = sideQuestionsHarness({ initialRunningItem: runningItem(1) });
  await h.flush();
  h.openPanel();
  await h.flush();

  const initialCalls = h.historyCalls;
  assert.equal(h.streams.length, 1);
  const stream = h.streams[0];
  stream.readyState = 1;
  stream.emit("open");
  await h.flush();

  await h.tickPoll();
  assert.equal(h.historyCalls, initialCalls, "healthy open stream must pause 2000ms fallback polling");

  h.cleanup();
});

test("CLOSED error + re-render keeps fallback polling unpaused", async () => {
  const h = sideQuestionsHarness({ initialRunningItem: runningItem(1) });
  await h.flush();
  h.openPanel();
  await h.flush();

  const stream = h.streams[0];
  stream.readyState = 1;
  stream.emit("open");
  await h.flush();

  // Next history poll returns an updated running sequence, forcing a re-render after error.
  h.setItems([runningItem(2)]);
  const beforeError = h.historyCalls;
  stream.readyState = 2; // EventSource.CLOSED
  stream.emit("error");
  await h.flush();
  assert.equal(h.historyCalls, beforeError + 1, "CLOSED error triggers immediate recovery load");

  // Even after re-render with status still "running", 2000ms fallback polling must NOT re-pause!
  await h.tickPoll();
  assert.equal(h.historyCalls, beforeError + 2, "polling must stay unpaused after CLOSED error + re-render");

  h.cleanup();
});

test("transient CONNECTING error unpauses polling immediately and open recovery re-pauses it", async () => {
  const h = sideQuestionsHarness({ initialRunningItem: runningItem(1) });
  await h.flush();
  h.openPanel();
  await h.flush();

  const stream = h.streams[0];
  stream.readyState = 1;
  stream.emit("open");
  await h.flush();

  const beforeDisconnect = h.historyCalls;
  stream.readyState = 0; // EventSource.CONNECTING
  stream.emit("error");
  await h.flush();
  assert.equal(h.historyCalls, beforeDisconnect, "CONNECTING error does not bypass poll interval");

  await h.tickPoll();
  assert.equal(h.historyCalls, beforeDisconnect + 1, "CONNECTING error must unpause fallback polling immediately");

  // Stream reconnects via open -> polling pauses again
  stream.readyState = 1;
  stream.emit("open");
  await h.flush();
  await h.tickPoll();
  assert.equal(h.historyCalls, beforeDisconnect + 1, "stream recovery (open) must re-pause fallback polling");

  h.cleanup();
});
