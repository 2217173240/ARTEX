"use client";

import * as React from "react";

import { api } from "@/lib/api";
import {
  appendOlderIntentsPage,
  findDisplacedFirstPageIntents,
  groupIntentAssetsById,
  mergeDisplacedOlderIntents,
  mergeIntentsDescending,
  oldestLoadedIntentId,
  patchIntentRows,
} from "@/lib/session-intents";
import type { IntentAsset, TaskNode } from "@/lib/types";
import { startVisibilityPoll } from "@/lib/visibility-poll";

const INTENTS_PAGE_LIMIT = 300;

export function useSessionIntents(taskId: string) {
  const [intents, setIntents] = React.useState<TaskNode[]>([]);
  const [intentAssets, setIntentAssets] = React.useState<IntentAsset[]>([]);
  const [olderIntents, setOlderIntents] = React.useState<TaskNode[]>([]);
  const [firstIntentsHasMore, setFirstIntentsHasMore] = React.useState(false);
  const [olderIntentsHasMore, setOlderIntentsHasMore] = React.useState(false);
  const [hasLoadedOlderIntentsPage, setHasLoadedOlderIntentsPage] = React.useState(false);
  const [loadingOlderIntents, setLoadingOlderIntents] = React.useState(false);

  const firstIntentsRef = React.useRef<TaskNode[]>([]);
  const olderIntentsRequestRef = React.useRef<{ taskId: string; busy: boolean } | null>(null);
  // Invalidate during navigation, before the replacement list effect runs.
  if (olderIntentsRequestRef.current?.taskId !== taskId) olderIntentsRequestRef.current = null;

  const patchIntentState = React.useCallback((intentId: string, state?: string) => {
    setIntents((rows) => patchIntentRows(rows, intentId, state));
    setOlderIntents((rows) => patchIntentRows(rows, intentId, state));
  }, []);

  React.useEffect(() => {
    let active = true;
    const load = () =>
      api
        .taskIntentAssets(taskId)
        .then((assets) => {
          if (active) setIntentAssets(assets);
        })
        .catch(() => {
          // The next poll retries; Worker controls and transcripts remain available.
        });
    const stop = startVisibilityPoll(load, 5000);
    return () => {
      active = false;
      stop();
    };
  }, [taskId]);

  React.useEffect(() => {
    const request = { taskId, busy: false };
    olderIntentsRequestRef.current = request;
    firstIntentsRef.current = [];
    setIntents([]);
    setOlderIntents([]);
    setFirstIntentsHasMore(false);
    setOlderIntentsHasMore(false);
    setHasLoadedOlderIntentsPage(false);
    setLoadingOlderIntents(false);
    const load = () =>
      api
        .intentsPage(taskId, 0, INTENTS_PAGE_LIMIT)
        .then((r) => {
          if (olderIntentsRequestRef.current !== request) return;
          const displaced = findDisplacedFirstPageIntents(firstIntentsRef.current, r.items, r.hasMore);
          if (displaced.length > 0) {
            setOlderIntents((previous) => mergeDisplacedOlderIntents(previous, displaced));
          }
          firstIntentsRef.current = r.items;
          setIntents(r.items);
          setFirstIntentsHasMore(r.hasMore);
        })
        .catch(() => {
          // Polling is best-effort; the next interval retries automatically.
        });
    const stop = startVisibilityPoll(load, 5000);
    return () => {
      if (olderIntentsRequestRef.current === request) olderIntentsRequestRef.current = null;
      stop();
    };
  }, [taskId]);

  const loadOlderIntents = React.useCallback(() => {
    const request = olderIntentsRequestRef.current;
    if (!request || request.busy || request.taskId !== taskId) return;
    const minId = oldestLoadedIntentId(intents, olderIntents);
    if (minId === null) return;
    request.busy = true;
    setLoadingOlderIntents(true);
    api
      .intentsPage(taskId, minId, INTENTS_PAGE_LIMIT)
      .then((r) => {
        if (olderIntentsRequestRef.current !== request) return;
        setOlderIntents((prev) => appendOlderIntentsPage(intents, prev, r.items));
        setOlderIntentsHasMore(r.hasMore);
        setHasLoadedOlderIntentsPage(true);
      })
      .catch(() => {
        // A later manual retry can fetch this page again.
      })
      .finally(() => {
        if (olderIntentsRequestRef.current !== request) return;
        request.busy = false;
        setLoadingOlderIntents(false);
      });
  }, [taskId, intents, olderIntents]);

  const allIntents = React.useMemo(() => mergeIntentsDescending(intents, olderIntents), [intents, olderIntents]);
  const intentAssetsByID = React.useMemo(() => groupIntentAssetsById(intentAssets), [intentAssets]);
  const intentsHasMore = hasLoadedOlderIntentsPage ? olderIntentsHasMore : firstIntentsHasMore;

  return {
    intents,
    intentAssets,
    olderIntents,
    firstIntentsHasMore,
    olderIntentsHasMore,
    hasLoadedOlderIntentsPage,
    loadingOlderIntents,
    allIntents,
    intentAssetsByID,
    intentsHasMore,
    loadOlderIntents,
    patchIntentState,
  };
}
