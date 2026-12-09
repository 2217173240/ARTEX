import type { IntentAsset, TaskNode } from "@/lib/types";

export interface SessionIntentsState {
  intents: TaskNode[];
  olderIntents: TaskNode[];
  firstIntentsHasMore: boolean;
  olderIntentsHasMore: boolean;
  hasLoadedOlderIntentsPage: boolean;
  loadingOlderIntents: boolean;
}

export const INITIAL_SESSION_INTENTS_STATE: SessionIntentsState = {
  intents: [],
  olderIntents: [],
  firstIntentsHasMore: false,
  olderIntentsHasMore: false,
  hasLoadedOlderIntentsPage: false,
  loadingOlderIntents: false,
};

/**
 * Computes items displaced off the tail of the first page when a newer poll
 * returns a fresher page with `hasMore = true`.
 */
export function findDisplacedFirstPageIntents(
  previousFirstPage: TaskNode[],
  incomingItems: TaskNode[],
  hasMore: boolean,
): TaskNode[] {
  if (!hasMore || previousFirstPage.length === 0) return [];
  const freshIds = new Set(incomingItems.map((item) => item.id));
  const oldestFreshId = incomingItems.reduce((minimum, item) => Math.min(minimum, Number(item.id)), Infinity);
  return previousFirstPage.filter((item) => !freshIds.has(item.id) && Number(item.id) < oldestFreshId);
}

/**
 * Merges displaced items into `olderIntents`, preserving existing entries by ID.
 */
export function mergeDisplacedOlderIntents(previousOlder: TaskNode[], displaced: TaskNode[]): TaskNode[] {
  if (displaced.length === 0) return previousOlder;
  const byId = new Map(previousOlder.map((item) => [item.id, item]));
  for (const item of displaced) byId.set(item.id, item);
  return [...byId.values()];
}

/**
 * Appends a newly fetched older page to `olderIntents`, deduplicating against
 * both the fresh first page and already loaded older intents.
 */
export function appendOlderIntentsPage(
  currentFirstPage: TaskNode[],
  previousOlder: TaskNode[],
  incomingOlder: TaskNode[],
): TaskNode[] {
  const seen = new Set([...currentFirstPage, ...previousOlder].map((node) => node.id));
  return [...previousOlder, ...incomingOlder.filter((node) => !seen.has(node.id))];
}

/**
 * Returns the oldest loaded numeric intent ID across first + older pages, or null.
 */
export function oldestLoadedIntentId(intents: TaskNode[], olderIntents: TaskNode[]): number | null {
  const minId = [...intents, ...olderIntents].reduce((min, node) => Math.min(min, Number(node.id)), Infinity);
  return Number.isFinite(minId) ? minId : null;
}

/**
 * Combines first-page and older-page intents with fresh-poll-wins deduplication,
 * sorted descending by numeric ID.
 */
export function mergeIntentsDescending(intents: TaskNode[], olderIntents: TaskNode[]): TaskNode[] {
  const byId = new Map<string, TaskNode>();
  for (const node of olderIntents) byId.set(node.id, node);
  for (const node of intents) byId.set(node.id, node);
  return [...byId.values()].sort((a, b) => Number(b.id) - Number(a.id));
}

/**
 * Applies an optimistic state patch (or hard removal when `state` is omitted)
 * to a list of intent nodes.
 */
export function patchIntentRows(rows: TaskNode[], intentId: string, state?: string): TaskNode[] {
  return state
    ? rows.map((row) => (row.id === intentId ? { ...row, state } : row))
    : rows.filter((row) => row.id !== intentId);
}

/**
 * Groups intent-linked assets by stringified intent_id for O(1) lookup.
 */
export function groupIntentAssetsById(intentAssets: IntentAsset[]): Map<string, IntentAsset[]> {
  const grouped = new Map<string, IntentAsset[]>();
  for (const asset of intentAssets) {
    const key = String(asset.intent_id);
    const current = grouped.get(key);
    if (current) current.push(asset);
    else grouped.set(key, [asset]);
  }
  return grouped;
}
