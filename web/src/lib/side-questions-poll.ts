export type SideQuestionStreamEvent =
  | { type: "open" }
  | { type: "snapshot"; status: string }
  | { type: "cleared" }
  | { type: "error" }
  | { type: "cleanup" };

/**
 * Compute whether the side-question SSE stream is live.
 * Fallback polling pauses only while `streamLive` is true; any stream error
 * (whether EventSource enters CONNECTING or CLOSED), terminal snapshot, clear,
 * or effect cleanup immediately unpauses polling.
 */
export function nextSideStreamLive(_current: boolean, event: SideQuestionStreamEvent): boolean {
  switch (event.type) {
    case "open":
      return true;
    case "snapshot":
      return event.status === "running";
    case "cleared":
    case "error":
    case "cleanup":
      return false;
  }
}
