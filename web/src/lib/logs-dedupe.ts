import type { LogLine } from "./types";

export const LIVE_LOGS_MAX = 3000;
export const HISTORY_LOGS_MAX = 5000;

export function appendLiveLogLines(prev: LogLine[], incoming: LogLine[], maxLines = LIVE_LOGS_MAX): LogLine[] {
  if (!incoming.length) return prev;
  const seenSeq = new Set<number>();
  const seenIds = new Set<number>();
  for (const line of prev) {
    seenSeq.add(line.seq);
    if (line.db_id) seenIds.add(line.db_id);
  }
  const fresh: LogLine[] = [];
  for (const line of incoming) {
    // Persisted history uses synthetic seq values; live replay carries original seqs,
    // so deduplicate by positive db_id as well as seq.
    if (seenSeq.has(line.seq) || (line.db_id && seenIds.has(line.db_id))) continue;
    seenSeq.add(line.seq);
    if (line.db_id) seenIds.add(line.db_id);
    fresh.push(line);
  }
  return fresh.length ? [...prev, ...fresh].slice(-maxLines) : prev;
}
