"use client";

import * as React from "react";

import { api } from "@/lib/api";
import { MOCK } from "@/lib/mock/enabled";
import { readActivityHistoryGap, startActivityFallback } from "@/lib/session-activity-fallback";
import {
  MAX_KEEP,
  mergeBySeq,
  PAGE,
  type SessionState,
  type SessionStore,
  SYSTEM_SCAN_PAGE,
  sessionKeyOf,
} from "@/lib/session-history";
import type { Activity } from "@/lib/types";

function hasSeq(sorted: Activity[], seq: number): boolean {
  let lo = 0;
  let hi = sorted.length - 1;
  while (lo <= hi) {
    const mid = (lo + hi) >> 1;
    const cur = sorted[mid].seq;
    if (cur === seq) return true;
    if (cur < seq) lo = mid + 1;
    else hi = mid - 1;
  }
  return false;
}

function selectFreshActivities(current: Activity[], incoming: Activity[]): Activity[] {
  if (current.length === 0) return incoming;
  const lastSeq = current[current.length - 1].seq;
  let allFresh = true;
  for (let i = 0; i < incoming.length; i++) {
    const seq = incoming[i].seq;
    if (seq <= lastSeq && hasSeq(current, seq)) {
      allFresh = false;
      break;
    }
  }
  if (allFresh) return incoming;
  const fresh: Activity[] = [];
  for (let i = 0; i < incoming.length; i++) {
    const item = incoming[i];
    if (item.seq > lastSeq || !hasSeq(current, item.seq)) fresh.push(item);
  }
  return fresh;
}

export function useSessionActivityFallback({
  taskId,
  activeKey,
  sseLive,
  loaded,
  inherited,
  storeRef,
  atBottomRef,
  patchStore,
}: {
  taskId: string;
  activeKey: string;
  sseLive: boolean;
  loaded: boolean;
  inherited: boolean;
  storeRef: React.RefObject<SessionStore>;
  atBottomRef: React.RefObject<boolean>;
  patchStore: (key: string, update: (state: SessionState) => SessionState) => void;
}) {
  // Invalidate during render too: a pending poll must not publish between a
  // selection/task/recovery render and the old effect's cleanup.
  const fallbackEnabled = !MOCK && !sseLive && loaded && !inherited;
  const fallbackScopeRef = React.useRef({ taskId, activeKey, enabled: fallbackEnabled });
  if (
    fallbackScopeRef.current.taskId !== taskId ||
    fallbackScopeRef.current.activeKey !== activeKey ||
    fallbackScopeRef.current.enabled !== fallbackEnabled
  ) {
    fallbackScopeRef.current = { taskId, activeKey, enabled: fallbackEnabled };
  }
  const fallbackScope = fallbackScopeRef.current;
  React.useEffect(() => {
    if (!fallbackScope.enabled) return;
    const latestSeq = () => storeRef.current[activeKey]?.items.at(-1)?.seq ?? 0;
    // System audit has no session-history endpoint. Scan the forward task feed,
    // retaining its cursor even when a page contains no relevant system events.
    let systemCursor = latestSeq();
    return startActivityFallback({
      isCurrent: () => fallbackScopeRef.current === fallbackScope,
      read: async (isCurrent) => {
        if (activeKey !== "system") {
          return readActivityHistoryGap(
            (before) => api.activityHistory(taskId, activeKey, before, PAGE),
            latestSeq(),
            isCurrent,
          );
        }
        let cursor = systemCursor;
        let items: Activity[] = [];
        while (isCurrent()) {
          const page = await api.activity(taskId, { since: cursor, limit: SYSTEM_SCAN_PAGE });
          if (!isCurrent()) return undefined;
          items = mergeBySeq(
            items,
            page.items.filter((item) => sessionKeyOf(item) === "system"),
          );
          if (page.items.length && page.cursor <= cursor) throw new Error("Activity cursor did not advance");
          cursor = Math.max(cursor, page.cursor);
          if (page.items.length < SYSTEM_SCAN_PAGE) {
            systemCursor = cursor;
            return items;
          }
        }
        return undefined;
      },
      merge: (incoming) => {
        patchStore(activeKey, (s) => {
          if (fallbackScopeRef.current !== fallbackScope) return s;
          const fresh = selectFreshActivities(s.items, incoming);
          if (!fresh.length) return s;
          let items = mergeBySeq(s.items, fresh);
          let hasMore = s.hasMore;
          if (atBottomRef.current && items.length > MAX_KEEP) {
            items = items.slice(-MAX_KEEP);
            hasMore = true;
          }
          return {
            ...s,
            items,
            hasMore,
            earliestSeq: items[0]?.seq ?? s.earliestSeq,
            lastTs: items.at(-1)?.ts ?? s.lastTs,
            unread: 0,
          };
        });
      },
    });
  }, [taskId, activeKey, fallbackScope, patchStore, storeRef, atBottomRef]);
}
