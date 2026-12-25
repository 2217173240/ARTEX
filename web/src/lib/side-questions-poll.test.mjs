import { act, createElement, useLayoutEffect } from "react";

import { replaceProperty } from "../../test/property.mjs";
import { mount } from "../../test/render.mjs";
import { loadWebModule } from "../../test/web-module.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const { mergeSideExchanges, useSideQuestions } = loadWebModule("../hooks/use-side-questions.ts", import.meta.url);
const { nextSideStreamLive } = loadWebModule("./side-questions-poll.ts", import.meta.url);
const { sideAPI } = loadWebModule("./side-questions.ts", import.meta.url);

test("nextSideStreamLive transitions streamLive cleanly across stream lifecycle", () => {
  assert.equal(nextSideStreamLive(false, { type: "open" }), true);
  assert.equal(nextSideStreamLive(false, { type: "snapshot", status: "running" }), true);
  assert.equal(nextSideStreamLive(true, { type: "snapshot", status: "completed" }), false);
  assert.equal(nextSideStreamLive(true, { type: "snapshot", status: "failed" }), false);
  assert.equal(nextSideStreamLive(true, { type: "error" }), false);
  assert.equal(nextSideStreamLive(true, { type: "cleared" }), false);
  assert.equal(nextSideStreamLive(true, { type: "cleanup" }), false);
});

async function sideQuestionsHarness(t, initialRunningItem) {
  t.mock.timers.enable({ apis: ["setInterval"] });
  const { render } = mount(t);
  let currentItems = [initialRunningItem];
  const streams = [];
  let result;
  const history = t.mock.method(sideAPI, "history", async () => ({
    items: currentItems,
    current: currentItems.find((item) => item.status === "running") ?? null,
    next_cursor: 0,
    snapshot: null,
  }));

  class TestEventSource extends window.EventTarget {
    static CONNECTING = 0;
    static CLOSED = 2;
    readyState = 0;
    constructor() {
      super();
      streams.push(this);
    }
    emit(type) {
      return act(async () => this.dispatchEvent(new window.Event(type)));
    }
    close() {
      this.readyState = TestEventSource.CLOSED;
    }
  }
  replaceProperty(t, globalThis, "EventSource", TestEventSource);

  function Probe() {
    const next = useSideQuestions("/api/conversations/1");
    useLayoutEffect(() => {
      result = next;
    });
    return null;
  }
  await render(createElement(Probe));
  await act(async () => result.setOpen(true));
  return {
    streams,
    get historyCalls() {
      return history.mock.callCount();
    },
    setItems(next) {
      currentItems = next;
    },
    tickPoll: () => act(async () => t.mock.timers.tick(2000)),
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

test("healthy SSE stream pauses fallback polling", async (t) => {
  const h = await sideQuestionsHarness(t, runningItem(1));

  const initialCalls = h.historyCalls;
  assert.equal(h.streams.length, 1);
  const stream = h.streams[0];
  stream.readyState = 1;
  await stream.emit("open");

  await h.tickPoll();
  assert.equal(h.historyCalls, initialCalls, "healthy open stream must pause 2000ms fallback polling");
});

test("CLOSED error + re-render keeps fallback polling unpaused", async (t) => {
  const h = await sideQuestionsHarness(t, runningItem(1));

  const stream = h.streams[0];
  stream.readyState = 1;
  await stream.emit("open");

  // Next history poll returns an updated running sequence, forcing a re-render after error.
  h.setItems([runningItem(2)]);
  const beforeError = h.historyCalls;
  stream.readyState = 2; // EventSource.CLOSED
  await stream.emit("error");
  assert.equal(h.historyCalls, beforeError + 1, "CLOSED error triggers immediate recovery load");

  // Even after re-render with status still "running", 2000ms fallback polling must NOT re-pause!
  await h.tickPoll();
  assert.equal(h.historyCalls, beforeError + 2, "polling must stay unpaused after CLOSED error + re-render");
});

test("transient CONNECTING error unpauses polling immediately and open recovery re-pauses it", async (t) => {
  const h = await sideQuestionsHarness(t, runningItem(1));

  const stream = h.streams[0];
  stream.readyState = 1;
  await stream.emit("open");

  const beforeDisconnect = h.historyCalls;
  stream.readyState = 0; // EventSource.CONNECTING
  await stream.emit("error");
  assert.equal(h.historyCalls, beforeDisconnect, "CONNECTING error does not bypass poll interval");

  await h.tickPoll();
  assert.equal(h.historyCalls, beforeDisconnect + 1, "CONNECTING error must unpause fallback polling immediately");

  // Stream reconnects via open -> polling pauses again
  stream.readyState = 1;
  await stream.emit("open");
  await h.tickPoll();
  assert.equal(h.historyCalls, beforeDisconnect + 1, "stream recovery (open) must re-pause fallback polling");
});

test("mergeSideExchanges fast-paths streaming deltas, ignores stale sequences, and sorts out-of-order batches", () => {
  const a1 = { ...runningItem(1), id: "sq-1", ordinal: 1, answer: "v1" };
  const a2 = { ...runningItem(2), id: "sq-1", ordinal: 1, answer: "v2" };
  const b1 = { ...runningItem(1), id: "sq-2", ordinal: 2, answer: "b1" };
  const c0 = { ...runningItem(1), id: "sq-0", ordinal: 0, answer: "c0" };

  const initial = [a1];
  assert.equal(mergeSideExchanges(initial, []), initial);

  const tailUpdated = mergeSideExchanges(initial, [a2]);
  assert.equal(tailUpdated.length, 1);
  assert.equal(tailUpdated[0].answer, "v2");
  assert.equal(initial[0].answer, "v1");

  // Stale delta returns previous array unchanged.
  assert.equal(mergeSideExchanges(tailUpdated, [a1]), tailUpdated);

  // New higher-ordinal append.
  const appended = mergeSideExchanges(tailUpdated, [b1]);
  assert.deepEqual(
    appended.map((x) => x.id),
    ["sq-1", "sq-2"],
  );

  // Non-tail same-ordinal replacement.
  const a3 = { ...runningItem(3), id: "sq-1", ordinal: 1, answer: "v3" };
  const midUpdated = mergeSideExchanges(appended, [a3]);
  assert.equal(midUpdated[0].answer, "v3");
  assert.equal(midUpdated[1].id, "sq-2");

  // Earlier ordinal falls back cleanly to sorted merge.
  const prepended = mergeSideExchanges(midUpdated, [c0]);
  assert.deepEqual(
    prepended.map((x) => x.id),
    ["sq-0", "sq-1", "sq-2"],
  );
});
