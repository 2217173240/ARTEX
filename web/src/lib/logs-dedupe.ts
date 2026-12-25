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

// prependOlderLogLines prepends fetched history above prev, deduplicating by
// positive db_id and retaining the newly loaded older window from the head when
// the combined buffer exceeds maxLines.
export function prependOlderLogLines(prev: LogLine[], olderItems: LogLine[], maxLines = HISTORY_LOGS_MAX): LogLine[] {
  if (!olderItems.length) return prev;
  let minSeq = 0;
  for (const line of prev) {
    if (line.seq < minSeq) minSeq = line.seq;
  }
  const older = olderItems.map((line, idx) => ({
    ...line,
    seq: minSeq - olderItems.length + idx,
  }));
  const seenIds = new Set<number>();
  const deduped: LogLine[] = [];
  for (const line of older) {
    if (line.db_id) {
      if (seenIds.has(line.db_id)) continue;
      seenIds.add(line.db_id);
    }
    deduped.push(line);
  }
  for (const line of prev) {
    if (line.db_id) {
      if (seenIds.has(line.db_id)) continue;
      seenIds.add(line.db_id);
    }
    deduped.push(line);
  }
  return deduped.length > maxLines ? deduped.slice(0, maxLines) : deduped;
}

// LiveLogIndex maintains O(1) seq/db_id dedupe sets plus pre-lowercased search
// strings across SSE batches without rebuilding Sets over all lines per frame.
export class LiveLogIndex {
  private seenSeq = new Set<number>();
  private seenDbId = new Set<number>();
  private searchCache = new WeakMap<LogLine, { text: string; tag: string }>();

  clear(): void {
    this.seenSeq.clear();
    this.seenDbId.clear();
  }

  sync(lines: LogLine[]): void {
    this.seenSeq.clear();
    this.seenDbId.clear();
    for (const line of lines) {
      this.seenSeq.add(line.seq);
      if (line.db_id) this.seenDbId.add(line.db_id);
      this.prime(line);
    }
  }

  prime(line: LogLine): { text: string; tag: string } {
    let cached = this.searchCache.get(line);
    if (!cached) {
      cached = {
        text: line.text.toLowerCase(),
        tag: line.tag.toLowerCase(),
      };
      this.searchCache.set(line, cached);
    }
    return cached;
  }

  matches(line: LogLine, needle: string): boolean {
    if (!needle) return true;
    const cached = this.prime(line);
    return cached.text.includes(needle) || cached.tag.includes(needle);
  }

  append(prev: LogLine[], incoming: LogLine[], maxLines = LIVE_LOGS_MAX): LogLine[] {
    if (!incoming.length) return prev;
    if (prev.length === 0 && (this.seenSeq.size > 0 || this.seenDbId.size > 0)) {
      this.clear();
    }
    const fresh: LogLine[] = [];
    for (const line of incoming) {
      if (this.seenSeq.has(line.seq) || (line.db_id && this.seenDbId.has(line.db_id))) continue;
      this.seenSeq.add(line.seq);
      if (line.db_id) this.seenDbId.add(line.db_id);
      this.prime(line);
      fresh.push(line);
    }
    if (!fresh.length) return prev;
    const merged = prev.concat(fresh);
    if (merged.length <= maxLines) return merged;
    const dropCount = merged.length - maxLines;
    for (let i = 0; i < dropCount; i++) {
      const dropped = merged[i];
      this.seenSeq.delete(dropped.seq);
      if (dropped.db_id) this.seenDbId.delete(dropped.db_id);
    }
    return merged.slice(dropCount);
  }
}
