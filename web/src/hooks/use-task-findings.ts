"use client";

import * as React from "react";

import { toast } from "sonner";

import { api } from "@/lib/api";
import { useI18n } from "@/lib/i18n";
import { statusMeta } from "@/lib/status";
import type { Finding, FindingStatus } from "@/lib/types";

export function useTaskFindings(taskId: string) {
  const { t: uiText } = useI18n();
  const [findings, setFindings] = React.useState<Finding[]>([]);
  const requestVersion = React.useRef(0);

  React.useEffect(() => {
    let active = true;
    let timer: ReturnType<typeof setTimeout>;
    async function load() {
      const version = ++requestVersion.current;
      try {
        const rows = await api.findings(taskId);
        if (active && version === requestVersion.current) setFindings(rows);
      } catch {
        // Keep the last successful snapshot during transient refresh failures.
      } finally {
        if (active) timer = setTimeout(load, 3000);
      }
    }
    void load();
    return () => {
      active = false;
      requestVersion.current++;
      clearTimeout(timer);
    };
  }, [taskId]);

  const onStatus = React.useCallback(
    async (f: Finding, next: FindingStatus) => {
      if (f.inherited || !f.finding_id || next === f.status) return;
      requestVersion.current++;
      const prev = f.status;
      setFindings((cur) => cur.map((x) => (x.id === f.id ? { ...x, status: next } : x)));
      try {
        const updated = await api.setFindingStatus(f.finding_id, next, taskId);
        requestVersion.current++;
        // Task rows use exploration node IDs; PATCH returns a standalone finding DTO.
        // Refresh editable metadata without replacing this row's identity or provenance.
        setFindings((cur) =>
          cur.map((x) =>
            x.id === f.id
              ? {
                  ...x,
                  name: updated.name,
                  vulnclass: updated.vulnclass,
                  severity: updated.severity,
                  status: updated.status,
                  reviewed_by: updated.reviewed_by,
                  reviewed_at: updated.reviewed_at,
                  reviewed_status: updated.reviewed_status,
                }
              : x,
          ),
        );
        toast.success(uiText("已标记为「{v0}」", { v0: uiText(statusMeta("finding", next).label) }));
      } catch (e) {
        setFindings((cur) => cur.map((x) => (x.id === f.id ? { ...x, status: prev } : x)));
        toast.error(uiText("更新失败：") + (e as Error).message);
      }
    },
    [taskId, uiText],
  );

  return { findings, onStatus };
}
