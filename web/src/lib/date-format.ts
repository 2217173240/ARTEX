// Locale-keyed Intl.DateTimeFormat cache for hot list/row renders.
// Avoids allocating a new formatter on every Date.prototype.toLocale* call.

const fullFmtCache = new Map<string, Intl.DateTimeFormat>();
const shortFmtCache = new Map<string, Intl.DateTimeFormat>();
const shortSecFmtCache = new Map<string, Intl.DateTimeFormat>();
const convFmtCache = new Map<string, Intl.DateTimeFormat>();
const dayFmtCache = new Map<string, Intl.DateTimeFormat>();
const clockFmtCache = new Map<string, Intl.DateTimeFormat>();
const customFmtCache = new Map<string, Intl.DateTimeFormat>();

const FULL_OPTS: Intl.DateTimeFormatOptions = {
  year: "numeric",
  month: "numeric",
  day: "numeric",
  hour: "numeric",
  minute: "numeric",
  second: "numeric",
};

const SHORT_OPTS: Intl.DateTimeFormatOptions = {
  month: "2-digit",
  day: "2-digit",
  hour: "2-digit",
  minute: "2-digit",
  hour12: false,
};

const SHORT_SEC_OPTS: Intl.DateTimeFormatOptions = {
  month: "2-digit",
  day: "2-digit",
  hour: "2-digit",
  minute: "2-digit",
  second: "2-digit",
};

const CONV_OPTS: Intl.DateTimeFormatOptions = {
  month: "numeric",
  day: "numeric",
  hour: "2-digit",
  minute: "2-digit",
};

const DAY_OPTS: Intl.DateTimeFormatOptions = {
  month: "long",
  day: "numeric",
  weekday: "short",
};

const CLOCK_OPTS: Intl.DateTimeFormatOptions = {
  hour: "2-digit",
  minute: "2-digit",
  second: "2-digit",
  hour12: false,
};

function getCached(
  cache: Map<string, Intl.DateTimeFormat>,
  locale: string,
  options: Intl.DateTimeFormatOptions,
): Intl.DateTimeFormat {
  let fmt = cache.get(locale);
  if (!fmt) {
    fmt = new Intl.DateTimeFormat(locale, options);
    cache.set(locale, fmt);
  }
  return fmt;
}

function toValidDate(value: Date | string | number): Date | null {
  const date = value instanceof Date ? value : new Date(value);
  return Number.isNaN(date.getTime()) ? null : date;
}

function formatWithCache(
  cache: Map<string, Intl.DateTimeFormat>,
  value: Date | string | number,
  locale: string,
  options: Intl.DateTimeFormatOptions,
): string {
  const date = toValidDate(value);
  if (!date) return "";
  return getCached(cache, locale, options).format(date);
}

/** Matches `date.toLocaleString(locale)` without allocating a formatter per call. */
export function formatFullDateTime(value: Date | string | number, locale: string): string {
  return formatWithCache(fullFmtCache, value, locale, FULL_OPTS);
}

/** Matches `{ month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", hour12: false }`. */
export function formatShortDateTime(value: Date | string | number, locale: string): string {
  return formatWithCache(shortFmtCache, value, locale, SHORT_OPTS);
}

/** Matches `{ month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit" }`. */
export function formatShortDateTimeWithSeconds(value: Date | string | number, locale: string): string {
  return formatWithCache(shortSecFmtCache, value, locale, SHORT_SEC_OPTS);
}

/** Matches `{ month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit" }`. */
export function formatConversationTime(value: Date | string | number, locale: string): string {
  return formatWithCache(convFmtCache, value, locale, CONV_OPTS);
}

/** Matches `{ month: "long", day: "numeric", weekday: "short" }`. */
export function formatDayHeader(value: Date | string | number, locale: string): string {
  return formatWithCache(dayFmtCache, value, locale, DAY_OPTS);
}

/** Matches `{ hour: "2-digit", minute: "2-digit", second: "2-digit", hour12: false }`. */
export function formatClockTime(value: Date | string | number, locale: string): string {
  return formatWithCache(clockFmtCache, value, locale, CLOCK_OPTS);
}

/** General cached formatter for arbitrary `Intl.DateTimeFormatOptions`. */
export function formatDateTime(
  value: Date | string | number,
  locale: string,
  options?: Intl.DateTimeFormatOptions,
): string {
  if (!options) return formatFullDateTime(value, locale);
  const date = toValidDate(value);
  if (!date) return "";
  const sortedEntries = Object.entries(options)
    .filter(([, v]) => v !== undefined)
    .sort(([a], [b]) => a.localeCompare(b));
  const key = `${locale}|${JSON.stringify(sortedEntries)}`;
  let fmt = customFmtCache.get(key);
  if (!fmt) {
    fmt = new Intl.DateTimeFormat(locale, options);
    customFmtCache.set(key, fmt);
  }
  return fmt.format(date);
}
