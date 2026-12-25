import type { Activity } from "./types";

// A tool group pairs a tool_use with its matching tool_result (by tool_use_id);
// a run of consecutive conversational steps (text/thinking/result) from the same
// agent is one "message".
export type Group =
  | { type: "user"; key: number; step: Activity; intent?: boolean }
  | { type: "answer"; key: number; step: Activity }
  | { type: "round"; key: number; label: string }
  | { type: "tool"; key: number; worker: string; use?: Activity; result?: Activity }
  | { type: "msg"; key: number; worker: string; steps: Activity[] }
  | { type: "intercept"; key: number; step: Activity };

export function groupKeyOf(g: Group): string {
  switch (g.type) {
    case "round":
      return `r${g.key}`;
    case "user":
      return `u${g.key}`;
    case "answer":
      return `a${g.key}`;
    case "tool":
      return `t${g.key}`;
    case "intercept":
      return `ic${g.key}`;
    case "msg":
      return `m${g.key}`;
  }
}

export function groupContainsSeq(g: Group, seq: number): boolean {
  switch (g.type) {
    case "round":
      return g.key === seq;
    case "user":
    case "answer":
    case "intercept":
      return g.step.seq === seq;
    case "tool":
      return g.use?.seq === seq || g.result?.seq === seq;
    case "msg":
      return g.steps.some((s) => s.seq === seq);
  }
}

export interface GroupSnapshot {
  readonly steps: readonly Activity[];
  readonly chat: boolean;
  readonly groups: readonly Group[];
  // Maps tool_use_id -> index in `groups` ONLY for unmatched tool_use entries
  // (those whose `result` has not yet arrived). Kept small: O(in-flight tools).
  readonly openToolIndex: ReadonlyMap<string, number>;
}

function appendStep(
  out: Group[],
  openToolIndex: Map<string, number>,
  s: Activity,
  chat: boolean,
  cowLastMsg: boolean,
): void {
  if (s.kind === "usage") return; // live token-usage marker — not a rendered step
  if (s.kind === "round") {
    out.push({ type: "round", key: s.seq, label: s.summary || "新一轮" });
    return;
  }
  if (s.kind === "intercept_request") {
    out.push({ type: "intercept", key: s.seq, step: s });
    return;
  }
  if (s.kind === "user" || s.kind === "intent") {
    out.push({ type: "user", key: s.seq, step: s, intent: s.kind === "intent" });
    return;
  }
  if (s.kind === "result" || (chat && s.kind === "text")) {
    out.push({ type: "answer", key: s.seq, step: s });
    return;
  }
  if (s.kind === "tool_use") {
    const idx = out.length;
    out.push({ type: "tool", key: s.seq, worker: s.worker, use: s });
    if (s.tool_use_id) openToolIndex.set(s.tool_use_id, idx);
    return;
  }
  if (s.kind === "tool_result") {
    const idx = s.tool_use_id ? openToolIndex.get(s.tool_use_id) : undefined;
    if (idx !== undefined) {
      const existing = out[idx];
      if (existing && existing.type === "tool" && !existing.result) {
        out[idx] = { ...existing, result: s };
        if (s.tool_use_id) openToolIndex.delete(s.tool_use_id);
        return;
      }
    }
    out.push({ type: "tool", key: s.seq, worker: s.worker, result: s });
    return;
  }
  const lastIdx = out.length - 1;
  const last = lastIdx >= 0 ? out[lastIdx] : undefined;
  if (last && last.type === "msg" && last.worker === s.worker) {
    if (cowLastMsg) {
      out[lastIdx] = { ...last, steps: [...last.steps, s] };
    } else {
      last.steps.push(s);
    }
  } else {
    out.push({ type: "msg", key: s.seq, worker: s.worker, steps: [s] });
  }
}

// groupSteps is the full-pass reference grouping used on cold loads, session
// switches, prepends (scroll-up pagination), and MAX_KEEP head-trims.
export function groupSteps(steps: readonly Activity[], chat: boolean): Group[] {
  return buildGroupSnapshot(steps, chat).groups as Group[];
}

export function buildGroupSnapshot(steps: readonly Activity[], chat: boolean): GroupSnapshot {
  const out: Group[] = [];
  const openToolIndex = new Map<string, number>();
  for (let i = 0; i < steps.length; i++) {
    appendStep(out, openToolIndex, steps[i], chat, false);
  }
  return { steps, chat, groups: out, openToolIndex };
}

function isStrictPrefix(prev: readonly Activity[], next: readonly Activity[]): boolean {
  if (next.length < prev.length) return false;
  for (let i = 0; i < prev.length; i++) {
    if (prev[i] !== next[i]) return false;
  }
  return true;
}

// updateGroupedSteps incrementally extends `prev` when `steps` is a tail-append
// over `prev.steps` (the live SSE hot path). Earlier Group objects remain
// referentially identical (copy-on-write on modified tool/msg entries) so
// React.memo row components skip re-rendering untouched history.
// Any prepend, head-trim, in-place mutation, or chat-mode change transparently
// falls back to a full rebuild so output is always identical to groupSteps().
export function updateGroupedSteps(
  prev: GroupSnapshot | null,
  steps: readonly Activity[],
  chat: boolean,
): GroupSnapshot {
  if (prev && prev.chat === chat) {
    if (prev.steps === steps) return prev;
    if (prev.steps.length > 0 && steps.length > prev.steps.length && isStrictPrefix(prev.steps, steps)) {
      const out = prev.groups.slice();
      const openToolIndex = new Map(prev.openToolIndex);
      const prevGroupsLen = out.length;
      for (let i = prev.steps.length; i < steps.length; i++) {
        // Copy-on-write any pre-existing trailing msg group so prev.groups stays immutable.
        appendStep(out, openToolIndex, steps[i], chat, out.length === prevGroupsLen);
      }
      return { steps, chat, groups: out, openToolIndex };
    }
  }
  return buildGroupSnapshot(steps, chat);
}

// ---- SSE frame batcher -------------------------------------------------------

export interface FrameBatcher<T> {
  push: (item: T) => void;
  flushNow: () => void;
  cancel: () => void;
}

type FlushScheduler = (onFlush: () => void) => () => void;

function defaultFlushScheduler(onFlush: () => void): () => void {
  let done = false;
  let rafId: number | null = null;
  let timerId: ReturnType<typeof setTimeout> | null = null;
  const run = () => {
    if (done) return;
    done = true;
    if (rafId !== null && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(rafId);
      rafId = null;
    }
    if (timerId !== null) {
      clearTimeout(timerId);
      timerId = null;
    }
    onFlush();
  };
  if (typeof requestAnimationFrame === "function") {
    rafId = requestAnimationFrame(run);
    // Cap latency in hidden/throttled tabs where rAF pauses.
    timerId = setTimeout(run, 50);
  } else {
    timerId = setTimeout(run, 16);
  }
  return () => {
    done = true;
    if (rafId !== null && typeof cancelAnimationFrame === "function") {
      cancelAnimationFrame(rafId);
      rafId = null;
    }
    if (timerId !== null) {
      clearTimeout(timerId);
      timerId = null;
    }
  };
}

// createFrameBatcher coalesces bursts of incoming SSE frames into a single state
// commit per animation frame (with a 50ms ceiling for background tabs).
export function createFrameBatcher<T>(
  onFlush: (batch: T[]) => void,
  schedule: FlushScheduler = defaultFlushScheduler,
): FrameBatcher<T> {
  let queue: T[] = [];
  let cancelScheduled: (() => void) | null = null;

  const flushNow = () => {
    if (cancelScheduled) {
      cancelScheduled();
      cancelScheduled = null;
    }
    if (queue.length === 0) return;
    const batch = queue;
    queue = [];
    onFlush(batch);
  };

  const push = (item: T) => {
    queue.push(item);
    cancelScheduled ??= schedule(() => {
      cancelScheduled = null;
      flushNow();
    });
  };

  const cancel = () => {
    if (cancelScheduled) {
      cancelScheduled();
      cancelScheduled = null;
    }
    queue = [];
  };

  return { push, flushNow, cancel };
}

// ---- Zero-dependency height-cached virtual window ----------------------------

export interface VirtualWindow {
  readonly startIndex: number; // inclusive
  readonly endIndex: number; // exclusive
  readonly topSpacerPx: number;
  readonly bottomSpacerPx: number;
  readonly totalHeightPx: number;
}

export const VIRTUALIZE_THRESHOLD = 80;
export const DEFAULT_GROUP_HEIGHT_PX = 40;
export const VIRTUAL_OVERSCAN_PX = 600;
export const INITIAL_TAIL_WINDOW = 50;

export function estimateGroupHeight(group: Group): number {
  switch (group.type) {
    case "round":
      return 28;
    case "tool":
    case "msg":
      return 30;
    case "user":
      return 72;
    case "answer":
      return 120;
    case "intercept":
      return 96;
  }
}

interface OffsetsCacheEntry {
  measureVer: number;
  measuredHeights: ReadonlyMap<string, number>;
  measuredSize: number;
  offsets: Float64Array;
}

const offsetsCache = new WeakMap<readonly Group[], OffsetsCacheEntry>();

function buildOffsets(groups: readonly Group[], measuredHeights: ReadonlyMap<string, number>): Float64Array {
  const n = groups.length;
  const offsets = new Float64Array(n + 1);
  for (let i = 0; i < n; i++) {
    const g = groups[i];
    const h = measuredHeights.get(groupKeyOf(g)) ?? estimateGroupHeight(g);
    offsets[i + 1] = offsets[i] + (h > 0 ? h : DEFAULT_GROUP_HEIGHT_PX);
  }
  return offsets;
}

function getOffsets(
  groups: readonly Group[],
  measuredHeights: ReadonlyMap<string, number>,
  measureVer?: number,
): Float64Array {
  if (measureVer === undefined) {
    // Unversioned callers may mutate measuredHeights in place without signaling.
    return buildOffsets(groups, measuredHeights);
  }
  const cached = offsetsCache.get(groups);
  if (
    cached &&
    cached.measureVer === measureVer &&
    cached.measuredHeights === measuredHeights &&
    cached.measuredSize === measuredHeights.size
  ) {
    return cached.offsets;
  }
  const offsets = buildOffsets(groups, measuredHeights);
  offsetsCache.set(groups, {
    measureVer,
    measuredHeights,
    measuredSize: measuredHeights.size,
    offsets,
  });
  return offsets;
}

// computeVirtualWindow computes the visible slice [startIndex, endIndex) plus
// top/bottom spacer heights from per-item cached heights.
// When `measureVer` is supplied, prefix-sum offsets are cached per
// (groups, measuredHeights, measureVer) so scroll ticks run pure O(log N)
// binary search with zero allocations.
export function computeVirtualWindow(params: {
  groups: readonly Group[];
  measuredHeights: ReadonlyMap<string, number>;
  scrollTop: number;
  viewportHeight: number;
  overscanPx?: number;
  focusIndex?: number;
  initialTailCount?: number;
  measureVer?: number;
}): VirtualWindow {
  const {
    groups,
    measuredHeights,
    scrollTop,
    viewportHeight,
    overscanPx = VIRTUAL_OVERSCAN_PX,
    focusIndex = -1,
    initialTailCount = INITIAL_TAIL_WINDOW,
    measureVer,
  } = params;
  const n = groups.length;
  if (n === 0) {
    return { startIndex: 0, endIndex: 0, topSpacerPx: 0, bottomSpacerPx: 0, totalHeightPx: 0 };
  }

  const offsets = getOffsets(groups, measuredHeights, measureVer);
  const totalHeightPx = offsets[n];

  let startIndex: number;
  let endIndex: number;
  if (viewportHeight <= 0) {
    if (focusIndex >= 0 && focusIndex < n) {
      const half = Math.max(10, Math.floor(initialTailCount / 2));
      startIndex = Math.max(0, focusIndex - half);
      endIndex = Math.min(n, startIndex + initialTailCount);
      startIndex = Math.max(0, endIndex - initialTailCount);
    } else {
      endIndex = n;
      startIndex = Math.max(0, n - initialTailCount);
    }
  } else {
    const viewTop = Math.max(0, scrollTop - overscanPx);
    const viewBottom = Math.min(totalHeightPx, Math.max(0, scrollTop) + viewportHeight + overscanPx);
    startIndex = findFirstOffsetGreater(offsets, n, viewTop);
    endIndex = findFirstOffsetAtLeast(offsets, n, viewBottom);
    if (endIndex <= startIndex) {
      endIndex = Math.min(n, startIndex + 1);
    }
    if (focusIndex >= 0 && focusIndex < n && (focusIndex < startIndex || focusIndex >= endIndex)) {
      const half = Math.max(10, Math.floor(initialTailCount / 2));
      startIndex = Math.max(0, focusIndex - half);
      endIndex = Math.min(n, startIndex + initialTailCount);
      startIndex = Math.max(0, endIndex - initialTailCount);
    }
  }

  const topSpacerPx = offsets[startIndex];
  const bottomSpacerPx = Math.max(0, totalHeightPx - offsets[endIndex]);
  return { startIndex, endIndex, topSpacerPx, bottomSpacerPx, totalHeightPx };
}

function findFirstOffsetGreater(offsets: Float64Array, n: number, target: number): number {
  if (target <= 0) return 0;
  let lo = 0;
  let hi = n - 1;
  while (lo < hi) {
    const mid = (lo + hi) >>> 1;
    if (offsets[mid + 1] <= target) {
      lo = mid + 1;
    } else {
      hi = mid;
    }
  }
  return lo;
}

function findFirstOffsetAtLeast(offsets: Float64Array, n: number, target: number): number {
  if (target >= offsets[n]) return n;
  let lo = 0;
  let hi = n;
  while (lo < hi) {
    const mid = (lo + hi) >>> 1;
    if (offsets[mid] < target) {
      lo = mid + 1;
    } else {
      hi = mid;
    }
  }
  return lo;
}
