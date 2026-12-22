import {
  computeVirtualWindow,
  createFrameBatcher,
  groupContainsSeq,
  groupKeyOf,
  groupSteps,
  updateGroupedSteps,
} from "./transcript-groups.ts";
import assert from "node:assert/strict";
import { describe, it } from "node:test";

function makeRng(seed) {
  let state = seed >>> 0;
  return () => {
    state ^= state << 13;
    state ^= state >>> 17;
    state ^= state << 5;
    return (state >>> 0) / 0x100000000;
  };
}

function generateSessionSteps(rng, count) {
  const kinds = [
    "usage",
    "round",
    "intercept_request",
    "user",
    "intent",
    "result",
    "text",
    "thinking",
    "tool_use",
    "tool_result",
  ];
  const workers = ["mainagent", "planner", "work#1", "work#2"];
  const pendingTools = [];
  const steps = [];
  for (let i = 0; i < count; i++) {
    const kind = kinds[Math.floor(rng() * kinds.length)];
    const worker = workers[Math.floor(rng() * workers.length)];
    const step = {
      seq: i + 1,
      worker,
      ts: "2026-12-07T00:00:00Z",
      kind,
      summary: `${kind}-${i + 1}`,
    };
    if (kind === "tool_use") {
      const id = rng() < 0.1 ? "" : `tu-${Math.floor(rng() * Math.max(1, i + 1))}`;
      step.tool_use_id = id;
      step.tool = "Bash";
      if (id) pendingTools.push(id);
    } else if (kind === "tool_result") {
      step.tool = "Bash";
      if (pendingTools.length > 0 && rng() < 0.75) {
        const pick = Math.floor(rng() * pendingTools.length);
        step.tool_use_id = pendingTools[pick];
        if (rng() < 0.8) pendingTools.splice(pick, 1);
      } else {
        step.tool_use_id = rng() < 0.5 ? `orphan-${i}` : "";
      }
    }
    steps.push(step);
  }
  return steps;
}

describe("updateGroupedSteps incremental equivalence", () => {
  it("matches groupSteps exactly across 80 randomized sessions for both chat=true and chat=false", () => {
    const rng = makeRng(0x243c0de);
    for (let trial = 0; trial < 80; trial++) {
      const chat = trial % 2 === 0;
      const full = generateSessionSteps(rng, 60 + Math.floor(rng() * 140));
      let snap = null;
      let current = [];
      let pos = 0;
      while (pos < full.length) {
        const batchSize = 1 + Math.floor(rng() * 6);
        const nextSlice = full.slice(pos, pos + batchSize);
        pos += batchSize;
        current = current.concat(nextSlice);
        const prevGroups = snap ? snap.groups : null;
        snap = updateGroupedSteps(snap, current, chat);
        const expected = groupSteps(current, chat);
        assert.deepEqual(snap.groups, expected, `mismatch on trial=${trial} chat=${chat} len=${current.length}`);
        if (prevGroups && prevGroups.length > 1) {
          const first = prevGroups[0];
          if (first.type !== "tool" || first.result) {
            assert.equal(snap.groups[0], first, "leading settled group should keep object identity");
          }
        }
      }
    }
  });

  it("rebuilds cleanly on prepend, MAX_KEEP head-trim, and chat toggle", () => {
    const rng = makeRng(0x1337);
    const full = generateSessionSteps(rng, 120);
    const latest = full.slice(60);
    let snap = updateGroupedSteps(null, latest, false);
    assert.deepEqual(snap.groups, groupSteps(latest, false));

    snap = updateGroupedSteps(snap, full, false);
    assert.deepEqual(snap.groups, groupSteps(full, false));

    const extra = generateSessionSteps(makeRng(99), 5).map((s, idx) => ({ ...s, seq: 121 + idx }));
    const trimmed = full.slice(20).concat(extra);
    snap = updateGroupedSteps(snap, trimmed, false);
    assert.deepEqual(snap.groups, groupSteps(trimmed, false));

    snap = updateGroupedSteps(snap, trimmed, true);
    assert.deepEqual(snap.groups, groupSteps(trimmed, true));

    const same = updateGroupedSteps(snap, trimmed, true);
    assert.equal(same, snap);
  });
});

describe("createFrameBatcher", () => {
  it("coalesces bursts into a single flush and supports cancel without leaking stale frames", () => {
    const flushed = [];
    let scheduledCb = null;
    let cancelCount = 0;
    const batcher = createFrameBatcher(
      (batch) => flushed.push(batch),
      (cb) => {
        scheduledCb = cb;
        return () => {
          cancelCount++;
          scheduledCb = null;
        };
      },
    );

    batcher.push({ seq: 1 });
    batcher.push({ seq: 2 });
    batcher.push({ seq: 3 });
    assert.equal(flushed.length, 0);
    assert.ok(scheduledCb);

    scheduledCb();
    assert.deepEqual(flushed, [[{ seq: 1 }, { seq: 2 }, { seq: 3 }]]);

    batcher.push({ seq: 4 });
    batcher.cancel();
    assert.equal(cancelCount, 1);
    assert.equal(scheduledCb, null);
    batcher.flushNow();
    assert.equal(flushed.length, 1);
  });
});

describe("computeVirtualWindow", () => {
  const makeGroups = (count) =>
    Array.from({ length: count }, (_, i) => ({
      type: "tool",
      key: i + 1,
      worker: "mainagent",
      use: { seq: i + 1, worker: "mainagent", ts: "", kind: "tool_use", summary: `cmd ${i + 1}` },
    }));

  it("renders a bounded visible slice with exact top + rendered + bottom height invariant", () => {
    const groups = makeGroups(4000);
    const heights = new Map();
    for (let i = 0; i < groups.length; i++) {
      heights.set(groupKeyOf(groups[i]), 30 + (i % 5) * 40);
    }
    const win = computeVirtualWindow({
      groups,
      measuredHeights: heights,
      scrollTop: 80_000,
      viewportHeight: 600,
      overscanPx: 400,
    });
    const visibleCount = win.endIndex - win.startIndex;
    assert.ok(visibleCount > 0 && visibleCount < 60, `expected bounded window, got ${visibleCount}`);
    let renderedHeight = 0;
    for (let i = win.startIndex; i < win.endIndex; i++) {
      renderedHeight += heights.get(groupKeyOf(groups[i]));
    }
    assert.equal(win.topSpacerPx + renderedHeight + win.bottomSpacerPx, win.totalHeightPx);
  });

  it("falls back to a bounded tail window when viewportHeight is 0 and always includes focusIndex", () => {
    const groups = makeGroups(500);
    const heights = new Map();

    const tail = computeVirtualWindow({
      groups,
      measuredHeights: heights,
      scrollTop: 0,
      viewportHeight: 0,
      initialTailCount: 50,
    });
    assert.equal(tail.startIndex, 450);
    assert.equal(tail.endIndex, 500);

    const focused = computeVirtualWindow({
      groups,
      measuredHeights: heights,
      scrollTop: 999999,
      viewportHeight: 600,
      overscanPx: 200,
      focusIndex: 42,
    });
    assert.ok(focused.startIndex <= 42 && 42 < focused.endIndex);
    assert.equal(groupContainsSeq(groups[42], 43), true);
  });

  it("cached measureVer offsets match uncached reference across scroll ticks, height updates, and map replacements", () => {
    const rng = makeRng(0x5eed1234);
    const groups = makeGroups(600);
    const heights = new Map();
    for (let i = 0; i < groups.length; i++) {
      if (rng() < 0.7) heights.set(groupKeyOf(groups[i]), 24 + Math.floor(rng() * 140));
    }

    let measureVer = 0;
    for (let tick = 0; tick < 80; tick++) {
      const scrollTop = Math.floor(rng() * 45_000);
      const viewportHeight = tick % 10 === 0 ? 0 : 400 + Math.floor(rng() * 600);
      const focusIndex = tick % 7 === 0 ? Math.floor(rng() * groups.length) : -1;
      const cached = computeVirtualWindow({
        groups,
        measuredHeights: heights,
        scrollTop,
        viewportHeight,
        focusIndex,
        measureVer,
      });
      const reference = computeVirtualWindow({
        groups,
        measuredHeights: heights,
        scrollTop,
        viewportHeight,
        focusIndex,
      });
      assert.deepEqual(cached, reference, `mismatch on tick=${tick} ver=${measureVer}`);

      if (tick === 25) {
        // Mutate existing key in place and bump measureVer.
        heights.set(groupKeyOf(groups[10]), 480);
        measureVer++;
      } else if (tick === 50) {
        // Replace map reference without bumping measureVer.
        const copy = new Map(heights);
        copy.set(groupKeyOf(groups[20]), 320);
        const replaced = computeVirtualWindow({
          groups,
          measuredHeights: copy,
          scrollTop,
          viewportHeight,
          focusIndex,
          measureVer,
        });
        const replacedRef = computeVirtualWindow({
          groups,
          measuredHeights: copy,
          scrollTop,
          viewportHeight,
          focusIndex,
        });
        assert.deepEqual(replaced, replacedRef);
      }
    }
  });
});
