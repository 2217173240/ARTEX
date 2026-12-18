import type { Finding, FindingStats } from "./types";

export interface DashboardFindingCounts {
  total: number;
  critical: number;
  high: number;
  medium: number;
  low: number;
}

/**
 * Derives Confirmed Findings card counts from the authoritative whole-store
 * `FindingStats` aggregate when available, falling back to the loaded array
 * only before the first stats response arrives.
 */
export function summarizeDashboardFindings(
  findingStats: FindingStats | null,
  findings: ReadonlyArray<Pick<Finding, "severity">>,
): DashboardFindingCounts {
  if (findingStats) {
    return {
      total: findingStats.total,
      critical: findingStats.critical,
      high: findingStats.high,
      medium: findingStats.medium,
      low: findingStats.low,
    };
  }
  const counts: DashboardFindingCounts = {
    total: findings.length,
    critical: 0,
    high: 0,
    medium: 0,
    low: 0,
  };
  for (const f of findings) {
    if (f.severity === "critical") counts.critical++;
    else if (f.severity === "high") counts.high++;
    else if (f.severity === "medium") counts.medium++;
    else if (f.severity === "low") counts.low++;
  }
  return counts;
}
