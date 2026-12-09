import { replaceProperty } from "../../test/property.mjs";
import { loadWebModule } from "../../test/web-module.mjs";
import assert from "node:assert/strict";
import test from "node:test";

const { openEventStream } = loadWebModule("./event-stream.ts", import.meta.url);

class MockEventSource {
  static CONNECTING = 0;
  static OPEN = 1;
  static CLOSED = 2;
  constructor(url, init) {
    this.url = url;
    this.init = init;
    this.readyState = MockEventSource.CONNECTING;
    this.listeners = new Map();
    this.closeCount = 0;
  }
  addEventListener(type, fn) {
    if (!this.listeners.has(type)) this.listeners.set(type, new Set());
    this.listeners.get(type).add(fn);
  }
  emit(type, event = {}) {
    for (const fn of this.listeners.get(type) ?? []) fn(event);
  }
  close() {
    this.closeCount += 1;
    this.readyState = MockEventSource.CLOSED;
  }
}

test("openEventStream attaches credentials, routes lifecycle and named events, and closes idempotently", (t) => {
  const previous = process.env.NEXT_PUBLIC_SSE_BASE;
  process.env.NEXT_PUBLIC_SSE_BASE = "https://example.test";
  replaceProperty(t, globalThis, "EventSource", MockEventSource);
  t.after(() => {
    if (previous === undefined) delete process.env.NEXT_PUBLIC_SSE_BASE;
    else process.env.NEXT_PUBLIC_SSE_BASE = previous;
  });
  const seen = [];
  const handle = openEventStream("/api/logs/stream?since=0", {
    onOpen: () => seen.push("open"),
    onMessage: (ev) => seen.push(`msg:${ev.data}`),
    onError: () => seen.push("error"),
    events: {
      snapshot: (ev) => seen.push(`snapshot:${ev.data}`),
    },
  });

  assert.equal(handle.source.url, "https://example.test/api/logs/stream?since=0");
  assert.equal(handle.source.init.withCredentials, true);

  handle.source.emit("open");
  handle.source.emit("message", { data: "hello" });
  handle.source.emit("snapshot", { data: "42" });
  handle.source.emit("error");

  assert.deepEqual(seen, ["open", "msg:hello", "snapshot:42", "error"]);

  handle.close();
  handle.close();
  assert.equal(handle.source.closeCount, 1);
  assert.equal(handle.source.readyState, MockEventSource.CLOSED);
});
