import { fmtBytes, fmtBytesUnit, fmtDurationMs, fmtDurationSec, newClientRequestID, statusTone } from "./format.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("format helpers preserve exact byte, duration, status tone, and request ID outputs", () => {
  assert.equal(fmtBytes(0), "0 B");
  assert.equal(fmtBytes(512), "512 B");
  assert.equal(fmtBytes(1536), "1.5 KB");
  assert.equal(fmtBytes(2 * 1024 * 1024), "2.0 MB");

  assert.equal(fmtBytesUnit(0, { empty: "0 B", maxUnit: "GB" }), "0 B");
  assert.equal(fmtBytesUnit(null, { empty: "—", maxUnit: "MB" }), "—");
  assert.equal(fmtBytesUnit(1024, { empty: "0 B", maxUnit: "GB" }), "1.0 KB");
  assert.equal(fmtBytesUnit(2 * 1024 ** 3, { empty: "0 B", maxUnit: "GB" }), "2.0 GB");
  assert.equal(fmtBytesUnit(2 * 1024 ** 3, { empty: "—", maxUnit: "MB" }), "2048.0 MB");

  assert.equal(fmtDurationMs(45_000), "45s");
  assert.equal(fmtDurationMs(90_000), "1m30s");
  assert.equal(fmtDurationMs(3_720_000), "1h02m");

  assert.equal(fmtDurationSec(0), "—");
  assert.equal(fmtDurationSec(45), "45s");
  assert.equal(fmtDurationSec(90), "1m 30s");
  assert.equal(fmtDurationSec(3_720), "1h 2m");
  assert.equal(fmtDurationSec(90_000), "1d 1h");

  assert.equal(statusTone(200), "text-emerald-500");
  assert.equal(statusTone(302), "text-blue-500");
  assert.equal(statusTone(404), "text-amber-500");
  assert.equal(statusTone(503), "text-red-500");
  assert.equal(statusTone(100), "text-muted-foreground");
  assert.equal(statusTone(200, "contrast"), "text-emerald-700 dark:text-emerald-400");
  assert.equal(statusTone(500, "contrast"), "text-red-700 dark:text-red-400");

  assert.ok(newClientRequestID("btw").length > 4);
});
