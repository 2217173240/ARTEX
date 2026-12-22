import type { Activity } from "./types";

function isStrictlyAscending(items: Activity[]): boolean {
  for (let i = 1; i < items.length; i++) {
    if (items[i].seq <= items[i - 1].seq) return false;
  }
  return true;
}

// History and live responses can overlap or arrive out of order. A persisted
// activity's seq is its identity; replay must not duplicate rows or token totals.
export function mergeActivities(current: Activity[], incoming: Activity[]): Activity[] {
  if (incoming.length === 0) return current;
  if (current.length === 0 && isStrictlyAscending(incoming)) return incoming.slice();
  if (
    current.length > 0 &&
    incoming[0].seq > current[current.length - 1].seq &&
    isStrictlyAscending(current) &&
    isStrictlyAscending(incoming)
  ) {
    return current.concat(incoming);
  }
  const bySeq = new Map<number, Activity>();
  for (const activity of current) bySeq.set(activity.seq, activity);
  for (const activity of incoming) bySeq.set(activity.seq, activity);
  return [...bySeq.values()].sort((left, right) => left.seq - right.seq);
}
