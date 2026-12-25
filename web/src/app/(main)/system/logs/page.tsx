"use client";

import * as React from "react";

import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { api } from "@/lib/api";
import { openEventStream } from "@/lib/event-stream";
import { useI18n } from "@/lib/i18n";
import { HISTORY_LOGS_MAX, LIVE_LOGS_MAX, LiveLogIndex, prependOlderLogLines } from "@/lib/logs-dedupe";
import type { LogLine } from "@/lib/types";
import { cn } from "@/lib/utils";

const levelTone: Record<LogLine["level"], string> = {
  info: "text-foreground/80",
  warn: "text-amber-800 dark:text-amber-400",
  error: "text-red-700 dark:text-red-400",
};
const levelDot: Record<LogLine["level"], string> = {
  info: "bg-muted-foreground/40",
  warn: "bg-amber-500",
  error: "bg-red-500",
};

function fmtTime(ts: string) {
  const d = new Date(ts);
  if (isNaN(d.getTime())) return "";
  const p = (n: number) => String(n).padStart(2, "0");
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())} ${p(d.getHours())}:${p(d.getMinutes())}:${p(d.getSeconds())}`;
}

export default function LogsPage() {
  const { t: uiText } = useI18n();
  const [lines, setLines] = React.useState<LogLine[]>([]);
  const [q, setQ] = React.useState("");
  const [level, setLevel] = React.useState<"all" | LogLine["level"]>("all");
  const [paused, setPaused] = React.useState(false);
  const [loadingHistory, setLoadingHistory] = React.useState(false);
  const [hasMore, setHasMore] = React.useState(false);
  const scrollContainerRef = React.useRef<HTMLDivElement>(null);
  const stick = React.useRef(true);
  const pausedRef = React.useRef(false);
  pausedRef.current = paused;
  const pendingLogsRef = React.useRef<LogLine[]>([]);
  const linesRef = React.useRef<LogLine[]>([]);
  const rafRef = React.useRef<number | null>(null);
  const logIndexRef = React.useRef<LiveLogIndex | null>(null);
  if (logIndexRef.current === null) {
    logIndexRef.current = new LiveLogIndex();
  }
  const logIndex = logIndexRef.current;

  // Minimum db_id seen — used as the cursor for loading older history.
  const minDbId = React.useMemo(() => {
    let min = 0;
    for (const l of lines) {
      if (l.db_id && (min === 0 || l.db_id < min)) min = l.db_id;
    }
    return min;
  }, [lines]);

  // Live tail via SSE. on connect, replays whatever is in the ring (includes
  // DB-restored history from the last 100 rows written before restart).
  React.useEffect(() => {
    if (process.env.NEXT_PUBLIC_MOCK === "1") {
      let active = true;
      void import("@/lib/mock/handler").then(({ MOCK_LOGS }) => {
        if (active) {
          linesRef.current = MOCK_LOGS;
          logIndex.sync(MOCK_LOGS);
          setLines(MOCK_LOGS);
        }
      });
      return () => {
        active = false;
      };
    }
    const flushPending = () => {
      rafRef.current = null;
      const batch = pendingLogsRef.current.splice(0);
      if (!batch.length) return;
      // Compute next state outside setLines so React StrictMode double-invocation
      // cannot mutate LiveLogIndex twice and drop SSE batches.
      const prev = linesRef.current;
      const cap = Math.max(
        LIVE_LOGS_MAX,
        prev.length + batch.length > HISTORY_LOGS_MAX ? HISTORY_LOGS_MAX : prev.length,
      );
      const next = logIndex.append(prev, batch, cap);
      if (next !== prev) {
        linesRef.current = next;
        setLines(next);
      }
    };
    const stream = openEventStream("/api/logs/stream?since=0", {
      onMessage: (e) => {
        if (pausedRef.current) return;
        try {
          const l = JSON.parse(e.data) as LogLine;
          pendingLogsRef.current.push(l);
          if (rafRef.current === null) {
            rafRef.current = requestAnimationFrame(flushPending);
          }
        } catch {
          /* ignore malformed frame */
        }
      },
    });
    return () => {
      stream.close();
      if (rafRef.current !== null) {
        cancelAnimationFrame(rafRef.current);
        rafRef.current = null;
      }
      pendingLogsRef.current = [];
    };
    // Wait until logIndex exists, keep dependency explicit.
  }, [logIndex]);

  // Mark "has more" once we have any db_id in view.
  React.useEffect(() => {
    if (minDbId > 1) setHasMore(true);
  }, [minDbId]);

  async function loadOlderHistory() {
    if (loadingHistory) return;
    setLoadingHistory(true);
    try {
      const data = await api.logsHistory({ before: minDbId > 0 ? minDbId : undefined, limit: 200 });
      if (data.items?.length) {
        const next = prependOlderLogLines(linesRef.current, data.items, HISTORY_LOGS_MAX);
        logIndex.sync(next);
        linesRef.current = next;
        setLines(next);
      }
      setHasMore(data.has_more ?? false);
    } catch {
      // Keep current log buffer; user can retry loading older history.
    } finally {
      setLoadingHistory(false);
    }
  }

  const filtered = React.useMemo(() => {
    const needle = q.trim().toLowerCase();
    return lines.filter((l) => (level === "all" || l.level === level) && logIndex.matches(l, needle));
  }, [lines, q, level, logIndex]);

  const filteredLength = filtered.length;
  React.useEffect(() => {
    if (filteredLength >= 0 && stick.current && !paused && scrollContainerRef.current) {
      scrollContainerRef.current.scrollTop = scrollContainerRef.current.scrollHeight;
    }
  }, [filteredLength, paused]);

  React.useEffect(() => {
    if (scrollContainerRef.current) {
      scrollContainerRef.current.tabIndex = 0;
    }
  }, []);

  const counts = React.useMemo(() => {
    let warn = 0,
      error = 0;
    for (const l of lines) {
      if (l.level === "warn") warn++;
      else if (l.level === "error") error++;
    }
    return { warn, error, total: lines.length };
  }, [lines]);

  return (
    <div className="flex flex-1 flex-col gap-3">
      <div>
        <h1 className="text-xl font-semibold tracking-tight">{uiText("系统日志")}</h1>
        <p className="text-muted-foreground text-sm">{uiText("后端实时日志流(planner / worker / 数据库 / 流量 …)")}</p>
      </div>
      <div className="flex flex-1 flex-col gap-3">
        <div className="flex flex-wrap items-center gap-2">
          <Input
            placeholder={uiText("过滤(文本 / tag)…")}
            value={q}
            onChange={(e) => setQ(e.target.value)}
            className="h-8 max-w-xs"
          />
          <div className="flex gap-1">
            {(["all", "info", "warn", "error"] as const).map((lv) => (
              <Button
                key={lv}
                size="sm"
                variant={level === lv ? "default" : "outline"}
                className="h-8"
                onClick={() => setLevel(lv)}
              >
                {lv === "all" ? uiText("全部") : lv}
              </Button>
            ))}
          </div>
          <Button
            size="sm"
            variant={paused ? "default" : "outline"}
            className="h-8"
            onClick={() => setPaused((p) => !p)}
          >
            {paused ? uiText("已暂停") : uiText("暂停")}
          </Button>
          <Button
            size="sm"
            variant="outline"
            className="h-8"
            onClick={() => {
              pendingLogsRef.current = [];
              if (rafRef.current !== null) {
                cancelAnimationFrame(rafRef.current);
                rafRef.current = null;
              }
              linesRef.current = [];
              logIndex.clear();
              setLines([]);
            }}
          >
            {uiText("清空")}
          </Button>
          <span className="ml-auto text-xs text-muted-foreground">
            {counts.total} {uiText("行 ·")}{" "}
            <span className="text-amber-800 dark:text-amber-400">
              {counts.warn} {uiText("警告")}
            </span>{" "}
            ·{" "}
            <span className="text-red-700 dark:text-red-400">
              {counts.error} {uiText("错误")}
            </span>
          </span>
        </div>

        <div
          ref={scrollContainerRef}
          role="log"
          aria-label={uiText("运行日志")}
          onScroll={(e) => {
            const el = e.currentTarget;
            stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 40;
          }}
          className="h-[calc(100vh-14rem)] overflow-auto rounded-lg border bg-card p-2 font-mono text-xs leading-relaxed focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        >
          {hasMore && (
            <div className="flex justify-center py-2">
              <Button
                size="sm"
                variant="outline"
                className="h-7 text-xs"
                disabled={loadingHistory}
                onClick={loadOlderHistory}
              >
                {loadingHistory ? uiText("加载中…") : uiText("加载更早日志")}
              </Button>
            </div>
          )}
          {filtered.length === 0 ? (
            <p className="py-10 text-center text-muted-foreground">{uiText("暂无日志。")}</p>
          ) : (
            filtered.map((l) => {
              const body =
                l.tag && l.text.startsWith("[" + l.tag + "]") ? l.text.slice(l.tag.length + 2).trimStart() : l.text;
              return (
                <div
                  key={l.seq}
                  className="flex items-start gap-2 px-1 py-0.5 [content-visibility:auto] [contain-intrinsic-size:auto_1.5rem] hover:bg-muted/40"
                >
                  <span className={cn("mt-1.5 size-1.5 shrink-0 rounded-full", levelDot[l.level])} />
                  <span className="shrink-0 tabular-nums text-muted-foreground">{fmtTime(l.ts)}</span>
                  {l.level !== "info" && (
                    <span
                      className={cn(
                        "shrink-0 rounded px-1 text-[10px] font-semibold uppercase",
                        l.level === "warn"
                          ? "bg-amber-500/15 text-amber-800 dark:text-amber-300"
                          : "bg-red-500/15 text-red-700 dark:text-red-300",
                      )}
                    >
                      {l.level === "warn" ? "WARN" : "ERR"}
                    </span>
                  )}
                  {l.tag && (
                    <span className="shrink-0 rounded bg-muted px-1 text-[10px] text-foreground/70">{l.tag}</span>
                  )}
                  <span className={cn("min-w-0 whitespace-pre-wrap break-words", levelTone[l.level])}>{body}</span>
                </div>
              );
            })
          )}
        </div>
      </div>
    </div>
  );
}
