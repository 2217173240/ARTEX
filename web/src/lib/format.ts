/** Formats byte counts using binary units (B / KB / MB), matching attachment chips. */
export function fmtBytes(n: number): string {
  if (n >= 1 << 20) return `${(n / (1 << 20)).toFixed(1)} MB`;
  if (n >= 1 << 10) return `${(n / (1 << 10)).toFixed(1)} KB`;
  return `${n} B`;
}

/** Formats byte counts with configurable empty fallback and optional GB unit. */
export function fmtBytesUnit(value?: number | null, options?: { empty?: string; maxUnit?: "MB" | "GB" }): string {
  const empty = options?.empty ?? "0 B";
  if (value == null || !Number.isFinite(value) || value <= 0) return empty;
  const units = options?.maxUnit === "MB" ? ["B", "KB", "MB"] : ["B", "KB", "MB", "GB"];
  const index = Math.min(Math.floor(Math.log(value) / Math.log(1024)), units.length - 1);
  const scaled = value / 1024 ** index;
  return `${index === 0 ? scaled : scaled.toFixed(1)} ${units[index]}`;
}

/** Formats elapsed milliseconds compactly (e.g. 90_000 -> "1m30s"). */
export function fmtDurationMs(ms: number): string {
  const s = Math.floor(ms / 1000);
  if (s < 60) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 60) return `${m}m${String(s % 60).padStart(2, "0")}s`;
  const h = Math.floor(m / 60);
  return `${h}h${String(m % 60).padStart(2, "0")}m`;
}

/** Formats elapsed seconds compactly (e.g. 0 -> "—", 90 -> "1m 30s"). */
export function fmtDurationSec(sec: number): string {
  if (sec <= 0) return "—";
  const d = Math.floor(sec / 86400);
  const h = Math.floor((sec % 86400) / 3600);
  const m = Math.floor((sec % 3600) / 60);
  const s = sec % 60;
  if (d > 0) return `${d}d ${h}h`;
  if (h > 0) return `${h}h ${m}m`;
  if (m > 0) return `${m}m ${s}s`;
  return `${s}s`;
}

/** Maps an HTTP status code to a Tailwind text color token. */
export function statusTone(status: number, variant: "muted" | "contrast" = "muted"): string {
  if (variant === "contrast") {
    if (status >= 500) return "text-red-700 dark:text-red-400";
    if (status >= 400) return "text-amber-700 dark:text-amber-400";
    if (status >= 300) return "text-blue-700 dark:text-blue-400";
    if (status >= 200) return "text-emerald-700 dark:text-emerald-400";
    return "text-muted-foreground";
  }
  if (status >= 500) return "text-red-500";
  if (status >= 400) return "text-amber-500";
  if (status >= 300) return "text-blue-500";
  if (status >= 200) return "text-emerald-500";
  return "text-muted-foreground";
}

/** Generates a client request ID with fallback for non-secure HTTP contexts. */
export function newClientRequestID(prefix: string): string {
  return (
    globalThis.crypto?.randomUUID?.() ??
    `${prefix}-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 12)}`
  );
}
