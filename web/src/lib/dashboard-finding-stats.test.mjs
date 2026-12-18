import { summarizeDashboardFindings } from "./dashboard-finding-stats.ts";
import assert from "node:assert/strict";
import test from "node:test";

test("summarizeDashboardFindings prefers authoritative findingStats over capped findings array", () => {
  const cappedFindings = Array.from({ length: 500 }, (_, i) => ({
    id: String(i + 1),
    severity: "low",
    status: "resolved",
  }));
  const stats = {
    total: 742,
    pending: 410,
    critical: 12,
    high: 48,
    medium: 190,
    low: 492,
    vulnclasses: [],
    tasks: [],
  };

  assert.deepEqual(summarizeDashboardFindings(stats, cappedFindings), {
    total: 742,
    critical: 12,
    high: 48,
    medium: 190,
    low: 492,
  });
});

test("summarizeDashboardFindings falls back to loaded findings before findingStats arrives", () => {
  const findings = [
    { id: "1", severity: "critical", status: "pending" },
    { id: "2", severity: "high", status: "confirmed" },
    { id: "3", severity: "high", status: "fixed" },
    { id: "4", severity: "medium", status: "pending" },
  ];

  assert.deepEqual(summarizeDashboardFindings(null, findings), {
    total: 4,
    critical: 1,
    high: 2,
    medium: 1,
    low: 0,
  });
});
