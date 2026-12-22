import { appendLiveLogLines, LiveLogIndex, prependOlderLogLines } from "./logs-dedupe.ts";
import assert from "node:assert/strict";
import test from "node:test";

const line = (seq, db_id, text = `msg ${seq}/${db_id}`, tag = "server") => ({
  seq,
  db_id,
  ts: "2026-12-15T00:00:00Z",
  level: "info",
  tag,
  text,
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

test("prependOlderLogLines keeps newly loaded older rows when prev is already at cap", () => {
  const prev = Array.from({ length: 5 }, (_, i) => line(i + 10, i + 100));
  const older = [line(1, 50), line(2, 51), line(3, 100)];
  const merged = prependOlderLogLines(prev, older, 5);
  assert.deepEqual(
    merged.map((entry) => entry.db_id),
    [50, 51, 100, 101, 102],
  );
  assert.ok(merged[0].seq < merged[1].seq && merged[1].seq < merged[2].seq);
});

test("LiveLogIndex deduplicates incrementally, caches lowercase matches, and clears cleanly", () => {
  const idx = new LiveLogIndex();
  let rows = idx.append([], [line(1, 10, "Alpha Error", "Planner"), line(2, 11, "beta ok", "Worker")], 2);
  assert.equal(rows.length, 2);
  assert.equal(idx.matches(rows[0], "alpha"), true);
  assert.equal(idx.matches(rows[0], "planner"), true);
  assert.equal(idx.matches(rows[1], "alpha"), false);

  // Duplicate is ignored; new row evicts seq=1/db_id=10 so seq=1 can reappear after eviction.
  rows = idx.append(rows, [line(2, 11), line(3, 12, "gamma", "Net")], 2);
  assert.deepEqual(
    rows.map((entry) => entry.db_id),
    [11, 12],
  );
  idx.clear();
  rows = idx.append([], [line(1, 10, "after clear", "System")], 2);
  assert.equal(rows.length, 1);
});
