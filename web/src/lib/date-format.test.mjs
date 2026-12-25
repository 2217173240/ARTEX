import {
  formatClockTime,
  formatConversationTime,
  formatDateTime,
  formatDayHeader,
  formatFullDateTime,
  formatShortDateTime,
  formatShortDateTimeWithSeconds,
} from "./date-format.ts";
import assert from "node:assert/strict";
import { describe, it } from "node:test";

describe("date-format cached Intl.DateTimeFormat helpers", () => {
  const samples = [
    new Date("2026-01-02T03:04:05Z"),
    new Date("2026-12-21T12:34:56Z"),
    "2026-07-15T23:59:59Z",
    Date.UTC(2026, 5, 1, 8, 9, 10),
  ];

  for (const locale of ["zh-CN", "en"]) {
    it(`matches native toLocale* output verbatim for ${locale}`, () => {
      for (const sample of samples) {
        const d = new Date(sample);
        assert.equal(formatFullDateTime(sample, locale), d.toLocaleString(locale));
        assert.equal(
          formatShortDateTime(sample, locale),
          d.toLocaleString(locale, {
            month: "2-digit",
            day: "2-digit",
            hour: "2-digit",
            minute: "2-digit",
            hour12: false,
          }),
        );
        assert.equal(
          formatShortDateTimeWithSeconds(sample, locale),
          d.toLocaleString(locale, {
            month: "2-digit",
            day: "2-digit",
            hour: "2-digit",
            minute: "2-digit",
            second: "2-digit",
          }),
        );
        assert.equal(
          formatConversationTime(sample, locale),
          d.toLocaleDateString(locale, {
            month: "numeric",
            day: "numeric",
            hour: "2-digit",
            minute: "2-digit",
          }),
        );
        assert.equal(
          formatDayHeader(sample, locale),
          new Intl.DateTimeFormat(locale, {
            month: "long",
            day: "numeric",
            weekday: "short",
          }).format(d),
        );
        assert.equal(
          formatClockTime(sample, locale),
          new Intl.DateTimeFormat(locale, {
            hour: "2-digit",
            minute: "2-digit",
            second: "2-digit",
            hour12: false,
          }).format(d),
        );
        assert.equal(
          formatDateTime(sample, locale, { year: "numeric", month: "2-digit" }),
          new Intl.DateTimeFormat(locale, { month: "2-digit", year: "numeric" }).format(d),
        );
      }
    });
  }

  it("returns empty string on invalid dates without throwing", () => {
    for (const bad of ["", "not-a-date", Number.NaN, new Date("invalid")]) {
      assert.equal(formatFullDateTime(bad, "zh-CN"), "");
      assert.equal(formatShortDateTime(bad, "en"), "");
      assert.equal(formatShortDateTimeWithSeconds(bad, "zh-CN"), "");
      assert.equal(formatConversationTime(bad, "en"), "");
      assert.equal(formatDayHeader(bad, "zh-CN"), "");
      assert.equal(formatClockTime(bad, "en"), "");
      assert.equal(formatDateTime(bad, "en", { month: "short" }), "");
    }
  });
});
