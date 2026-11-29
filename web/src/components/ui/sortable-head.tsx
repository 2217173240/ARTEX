"use client";

import { useI18n } from "@/lib/i18n";

import { ArrowDownIcon, ArrowUpDownIcon, ArrowUpIcon } from "lucide-react";
import type * as React from "react";

import { TableHead } from "@/components/ui/table";
import type { SortDirection } from "@/lib/sort-preference";
import { cn } from "@/lib/utils";

// SortableHead is a table header cell that toggles a column's sort on click.
// It renders a neutral up/down glyph when inactive and a directional arrow when
// its field is the active sort, mirroring the pattern first used on the tasks
// table so sortable columns look and behave the same across the app.
export function SortableHead<Field extends string>({
  field,
  label,
  activeField,
  direction,
  align = "left",
  className,
  onSort,
}: {
  field: Field;
  label: string;
  activeField: Field | null;
  direction: SortDirection;
  align?: "left" | "right";
  className?: string;
  onSort: (field: Field) => void;
}) {
  const { t: uiText } = useI18n();
  const active = activeField === field;
  const ariaSort: React.AriaAttributes["aria-sort"] = active
    ? direction === "asc"
      ? "ascending"
      : "descending"
    : undefined;

  const localizedLabel = uiText(label);
  const actionLabel = active
    ? uiText("{v0}（当前{v1}，点击切换排序方向）", {
        v0: localizedLabel,
        v1: direction === "asc" ? uiText("正序") : uiText("倒序"),
      })
    : uiText("按 {v0} 倒序排序", { v0: localizedLabel });

  let icon = (
    <ArrowUpDownIcon
      aria-hidden="true"
      className="size-3.5 opacity-40 transition-opacity group-hover/sort:opacity-100"
    />
  );
  if (active) {
    icon =
      direction === "asc" ? (
        <ArrowUpIcon aria-hidden="true" className="size-3.5" />
      ) : (
        <ArrowDownIcon aria-hidden="true" className="size-3.5" />
      );
  }

  return (
    <TableHead className={className} aria-sort={ariaSort}>
      <button
        type="button"
        className={cn(
          "group/sort inline-flex h-full w-full items-center gap-1 outline-none focus-visible:underline",
          align === "right" && "justify-end",
        )}
        aria-label={actionLabel}
        onClick={() => onSort(field)}
      >
        <span>{localizedLabel}</span>
        {icon}
      </button>
    </TableHead>
  );
}
