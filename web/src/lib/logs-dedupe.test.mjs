import { appendLiveLogLines } from "./logs-dedupe.ts";
import assert from "node:assert/strict";
import test from "node:test";

const line = (seq, db_id) => ({
  seq,
  db_id,
  ts: "2026-12-15T00:00:00Z",
  level: "info",
  tag: "server",
  text: `msg ${seq}/${db_id}`,
});

test("appendLiveLogLines deduplicates live SSE replays against persisted history by db_id as well as seq", () => {
  // Persisted history rows are assigned synthetic negative seq values on load.
  const prev = [line(-2, 18), line(-1, 19), line(20, 20)];
  // Live SSE replay delivers the same DB rows with their original server seqs.
  const incoming = [line(18, 18), line(19, 19), line(20, 20), line(21, 21), line(22, 21)];

  const merged = appendLiveLogLines(prev, incoming);
  assert.deepEqual(
    merged.map((entry) => entry.db_id),
    [18, 19, 20, 21],
  );
  // Duplicate-only replay preserves the previous array reference.
  assert.equal(appendLiveLogLines(merged, [line(99, 18)]), merged);
});
