#!/usr/bin/env python3
"""Magpie slow-loop nocturnal review analyzer for ARTEX.

Inspects recent git commit history (conventional scopes & touched subsystem paths),
optional out-of-repo `decisions.tsv`, and `LESSONS.md` to deterministically report:
  - Recurring structural rework clusters across distinct dates (`Seen >= 3`)
  - `PROSE` lessons ready for promotion to `docs/code-standards.md` + L1/L2/L3 gates
  - `PROMOTED` / `ABLATED` lessons eligible for prose garbage collection (Constraint GC)
"""

from __future__ import annotations

import argparse
import csv
import json
import pathlib
import re
import subprocess
import sys
from collections import defaultdict
from dataclasses import dataclass, field
from typing import Any, Dict, List, Optional, Set, Tuple

CONVENTIONAL_RE = re.compile(r"^(?P<type>[a-zA-Z]+)(?:\((?P<scopes>[^)]+)\))?!?:\s*(?P<subject>.*)$")
LESSON_HEADER_RE = re.compile(r"^###\s+\[(?P<id>L-\d+)\]\s+(?P<title>.+?)\s*$")
DATE_RE = re.compile(r"\b\d{4}-\d{2}-\d{2}\b")
SHA_RE = re.compile(r"`([0-9a-f]{7,40})`")
BACKTICK_PATH_RE = re.compile(r"`([A-Za-z0-9_./-]+\.(?:go|py|sh|mjs|ts|tsx|json|yml|yaml|md))`")


@dataclass
class CommitRecord:
    sha: str
    short_sha: str
    date: str
    subject: str
    commit_type: str
    scopes: List[str]
    files: List[str]


@dataclass
class LessonEntry:
    lesson_id: str
    title: str
    status_raw: str
    status_state: str  # PROSE | PROMOTED | ABLATED
    seen_count: int
    seen_dates: List[str]
    incidents: List[str]
    eval_paths: List[str]
    ablation_trigger: str


def subsystem_for_path(rel_path: str) -> str:
    parts = pathlib.PurePosixPath(rel_path).parts
    if not parts:
        return "root"
    if parts[0] == ".github" and len(parts) >= 2:
        return f".github/{parts[1]}"
    if parts[0] == "third_party" and len(parts) >= 2:
        return f"third_party/{parts[1]}"
    if parts[0] == "internal" and len(parts) >= 2:
        return f"internal/{parts[1]}"
    if len(parts) == 1:
        return parts[0]
    return parts[0]


def load_git_commits(root: pathlib.Path, since_commits: int) -> List[CommitRecord]:
    cmd = [
        "git",
        "-C",
        str(root),
        "log",
        f"-n{max(1, since_commits)}",
        "--no-merges",
        "--date=short",
        "--format=__COMMIT__%n%H\x1f%ad\x1f%s",
        "--name-only",
    ]
    proc = subprocess.run(cmd, check=True, capture_output=True, text=True)
    records: List[CommitRecord] = []
    blocks = proc.stdout.split("__COMMIT__\n")
    for block in blocks:
        lines = [line for line in block.splitlines() if line.strip()]
        if not lines:
            continue
        header_parts = lines[0].split("\x1f", 2)
        if len(header_parts) != 3:
            continue
        sha, date_str, subject = header_parts
        files = lines[1:]
        m = CONVENTIONAL_RE.match(subject.strip())
        if m:
            ctype = m.group("type").lower()
            raw_scopes = m.group("scopes") or ""
            scopes = [s.strip().lower() for s in raw_scopes.split(",") if s.strip()]
        else:
            ctype = "other"
            scopes = []
        records.append(
            CommitRecord(
                sha=sha,
                short_sha=sha[:8],
                date=date_str,
                subject=subject.strip(),
                commit_type=ctype,
                scopes=scopes,
                files=files,
            )
        )
    return records


def parse_lessons_md(path: pathlib.Path) -> List[LessonEntry]:
    if not path.is_file():
        return []
    text = path.read_text(encoding="utf-8")
    entries: List[LessonEntry] = []
    current_id: Optional[str] = None
    current_title = ""
    fields: Dict[str, str] = {}

    def flush() -> None:
        nonlocal current_id, current_title, fields
        if not current_id:
            return
        status_raw = fields.get("status", "").strip().strip("`")
        state = "PROSE"
        upper_status = status_raw.upper()
        if upper_status.startswith("ABLATED"):
            state = "ABLATED"
        elif upper_status.startswith("PROMOTED"):
            state = "PROMOTED"

        seen_raw = fields.get("seen", "")
        m_cnt = re.search(r"(\d+)\s*[×xX]", seen_raw)
        seen_dates = sorted(set(DATE_RE.findall(seen_raw)))
        seen_count = int(m_cnt.group(1)) if m_cnt else len(seen_dates)
        incidents = SHA_RE.findall(fields.get("incidents", ""))
        eval_paths = BACKTICK_PATH_RE.findall(fields.get("paired eval / fixture", ""))
        ablation = fields.get("ablation trigger", "").strip()

        entries.append(
            LessonEntry(
                lesson_id=current_id,
                title=current_title,
                status_raw=status_raw,
                status_state=state,
                seen_count=seen_count,
                seen_dates=seen_dates,
                incidents=incidents,
                eval_paths=eval_paths,
                ablation_trigger=ablation,
            )
        )
        current_id = None
        current_title = ""
        fields = {}

    for line in text.splitlines():
        m_hdr = LESSON_HEADER_RE.match(line)
        if m_hdr:
            flush()
            current_id = m_hdr.group("id")
            current_title = m_hdr.group("title")
            continue
        if current_id is not None:
            m_field = re.match(r"^\s*-\s+\*\*([^*]+)\*\*:\s*(.*)$", line)
            if m_field:
                fields[m_field.group(1).strip().lower()] = m_field.group(2).strip()
    flush()
    return entries


def parse_decisions_tsv(path: Optional[pathlib.Path]) -> Dict[str, Any]:
    if not path or not path.is_file():
        return {"loaded": False, "rows": 0, "by_decision": {}, "recurring_scopes": []}

    by_decision: Dict[str, int] = defaultdict(int)
    scope_dates: Dict[str, Set[str]] = defaultdict(set)
    scope_counts: Dict[str, int] = defaultdict(int)
    row_count = 0

    with path.open("r", encoding="utf-8", newline="") as handle:
        reader = csv.DictReader(handle, delimiter="\t")
        for row in reader:
            row_count += 1
            norm = {k.strip().lower(): (v or "").strip() for k, v in row.items() if k}
            decision = (norm.get("decision") or norm.get("status") or "UNKNOWN").upper()
            by_decision[decision] += 1
            scope = norm.get("scope") or norm.get("category") or norm.get("target") or "general"
            date_val = norm.get("date") or norm.get("timestamp", "")[:10]
            scope_counts[scope] += 1
            if DATE_RE.fullmatch(date_val):
                scope_dates[scope].add(date_val)

    recurring = [
        {
            "scope": scope,
            "count": scope_counts[scope],
            "distinct_dates": len(scope_dates[scope]),
            "dates": sorted(scope_dates[scope]),
        }
        for scope in sorted(scope_counts, key=lambda s: (-len(scope_dates[s]), -scope_counts[s], s))
    ]
    return {
        "loaded": True,
        "path": str(path),
        "rows": row_count,
        "by_decision": dict(sorted(by_decision.items())),
        "recurring_scopes": recurring,
    }


def cluster_rework_commits(
    commits: List[CommitRecord],
    min_dates: int,
) -> List[Dict[str, Any]]:
    """Cluster recurring fix/rework commits structurally by scope and subsystem path."""
    clusters: Dict[str, Dict[str, Any]] = {}

    def record(key: str, kind: str, commit: CommitRecord) -> None:
        entry = clusters.setdefault(
            key,
            {"cluster": key, "kind": kind, "dates": set(), "commits": []},
        )
        entry["dates"].add(commit.date)
        if commit.short_sha not in [c["sha"] for c in entry["commits"]]:
            entry["commits"].append({"sha": commit.short_sha, "date": commit.date, "subject": commit.subject})

    for commit in commits:
        # Consider fix/chore/refactor/perf or untyped maintenance commits (exclude pure docs commits).
        if commit.commit_type == "docs":
            continue
        is_rework = commit.commit_type in ("fix", "refactor", "perf", "ci") or (
            commit.commit_type == "other" and any(not f.endswith(".md") for f in commit.files)
        )
        if not is_rework:
            continue

        for scope in commit.scopes:
            record(f"scope:{scope}", "commit_scope", commit)

        subsystems = sorted({subsystem_for_path(f) for f in commit.files if not f.startswith("docs/")})
        for sub in subsystems:
            record(f"path:{sub}", "subsystem_path", commit)

    results: List[Dict[str, Any]] = []
    for entry in clusters.values():
        dates_sorted = sorted(entry["dates"])
        if len(dates_sorted) >= min_dates:
            results.append(
                {
                    "cluster": entry["cluster"],
                    "kind": entry["kind"],
                    "distinct_dates": len(dates_sorted),
                    "commit_count": len(entry["commits"]),
                    "dates": dates_sorted,
                    "recent_shas": [c["sha"] for c in entry["commits"][:8]],
                }
            )
    results.sort(key=lambda r: (-r["distinct_dates"], -r["commit_count"], r["cluster"]))
    return results


def analyze(
    root: pathlib.Path,
    since_commits: int = 50,
    min_dates: int = 3,
    decisions_tsv: Optional[pathlib.Path] = None,
) -> Dict[str, Any]:
    commits = load_git_commits(root, since_commits)
    lessons = parse_lessons_md(root / "LESSONS.md")
    decisions = parse_decisions_tsv(decisions_tsv)
    clusters = cluster_rework_commits(commits, min_dates=min_dates)

    recent_shas = {c.short_sha for c in commits}

    # 1. PROSE lessons hitting Seen >= min_dates -> Promotion candidates
    prose_promotions: List[Dict[str, Any]] = []
    # 2. PROMOTED / ABLATED lessons -> Prose-GC / ablation candidates
    ablation_candidates: List[Dict[str, Any]] = []

    for lesson in lessons:
        existing_evals = [p for p in lesson.eval_paths if (root / p).is_file()]
        missing_evals = [p for p in lesson.eval_paths if not (root / p).is_file()]
        distinct_date_count = len(lesson.seen_dates)
        if lesson.status_state == "PROSE" and distinct_date_count >= min_dates:
            prose_promotions.append(
                {
                    "lesson_id": lesson.lesson_id,
                    "title": lesson.title,
                    "seen_count": lesson.seen_count,
                    "distinct_dates": distinct_date_count,
                    "status": lesson.status_raw,
                    "eval_paths_present": existing_evals,
                    "eval_paths_missing": missing_evals,
                }
            )
        elif lesson.status_state == "ABLATED":
            ablation_candidates.append(
                {
                    "lesson_id": lesson.lesson_id,
                    "title": lesson.title,
                    "state": "ABLATED",
                    "reason": "Marked ABLATED; verify duplicate prose is removed from AGENTS.md and subsystem contracts.",
                    "ablation_trigger": lesson.ablation_trigger,
                }
            )
        elif lesson.status_state == "PROMOTED" and existing_evals and not missing_evals:
            active_in_window = any(sha[:8] in recent_shas for sha in lesson.incidents)
            ablation_candidates.append(
                {
                    "lesson_id": lesson.lesson_id,
                    "title": lesson.title,
                    "state": "PROMOTED_GC_READY",
                    "eval_paths_present": existing_evals,
                    "recent_incident_in_window": active_in_window,
                    "reason": "All cited fixture files exist. Verify their coverage and the ablation trigger before pruning prose.",
                    "ablation_trigger": lesson.ablation_trigger,
                }
            )

    recorded_shas = {sha[:8] for l in lessons for sha in l.incidents}
    untracked_clusters = [
        c for c in clusters if not any(sha in recorded_shas for sha in c["recent_shas"])
    ]

    return {
        "since_commits": since_commits,
        "commits_inspected": len(commits),
        "min_dates_threshold": min_dates,
        "lessons_total": len(lessons),
        "lessons_by_state": {
            "PROSE": sum(1 for l in lessons if l.status_state == "PROSE"),
            "PROMOTED": sum(1 for l in lessons if l.status_state == "PROMOTED"),
            "ABLATED": sum(1 for l in lessons if l.status_state == "ABLATED"),
        },
        "rework_clusters": clusters,
        "untracked_rework_clusters": untracked_clusters,
        "promotion_candidates": prose_promotions,
        "ablation_gc_candidates": ablation_candidates,
        "decisions_summary": decisions,
    }


def render_markdown(report: Dict[str, Any]) -> str:
    lines: List[str] = [
        "# ARTEX Nocturnal Review Report (Magpie Slow Loop)",
        "",
        f"- **Commits inspected**: {report['commits_inspected']} (window: last {report['since_commits']} non-merge commits)",
        f"- **Promotion threshold**: `Seen >= {report['min_dates_threshold']}` distinct dates",
        (
            f"- **`LESSONS.md` inventory**: {report['lessons_total']} total "
            f"(PROSE={report['lessons_by_state']['PROSE']}, "
            f"PROMOTED={report['lessons_by_state']['PROMOTED']}, "
            f"ABLATED={report['lessons_by_state']['ABLATED']})"
        ),
        "",
        "## 1. Promotion Candidates (`PROSE` with `Seen >= threshold`)",
        "",
    ]

    promos = report["promotion_candidates"]
    if not promos:
        lines.append("_None._")
    else:
        lines.append("| Lesson | Title | Seen | Distinct Dates | Target Status |")
        lines.append("| --- | --- | :---: | :---: | --- |")
        for item in promos:
            lines.append(
                f"| `{item['lesson_id']}` | {item['title']} | {item['seen_count']}× | {item['distinct_dates']} | `{item['status']}` |"
            )

    lines.extend(["", "## 2. Recurring Structural Rework Clusters (Git History)", ""])
    clusters = report["rework_clusters"]
    if not clusters:
        lines.append("_No clusters met the distinct-date threshold._")
    else:
        lines.append("| Cluster | Kind | Distinct Dates | Commits | Recent SHAs |")
        lines.append("| --- | --- | :---: | :---: | --- |")
        for item in clusters[:15]:
            shas = ", ".join(f"`{s}`" for s in item["recent_shas"][:5])
            lines.append(
                f"| `{item['cluster']}` | {item['kind']} | {item['distinct_dates']} | {item['commit_count']} | {shas} |"
            )

    lines.extend([
        "", "## 3. Ablation & Prose-GC Candidates (`PROMOTED` / `ABLATED`)", "",
        "For promoted lessons, all cited fixture files exist. Review their results and the trigger before removing prose.", "",
    ])
    gc_items = report["ablation_gc_candidates"]
    if not gc_items:
        lines.append("_None._")
    else:
        lines.append("| Lesson | State | Title | Ablation Trigger |")
        lines.append("| --- | --- | --- | --- |")
        for item in gc_items:
            trigger = (item.get("ablation_trigger") or "").replace("|", "\\|")
            lines.append(f"| `{item['lesson_id']}` | `{item['state']}` | {item['title']} | {trigger} |")

    dec = report["decisions_summary"]
    if dec.get("loaded"):
        lines.extend(
            [
                "",
                "## 4. `decisions.tsv` Summary",
                "",
                f"- Rows: {dec['rows']} | Breakdown: `{json.dumps(dec['by_decision'], ensure_ascii=False)}`",
            ]
        )

    lines.append("")
    return "\n".join(lines)


def main(argv: Optional[List[str]] = None) -> int:
    parser = argparse.ArgumentParser(description="Magpie slow-loop rework cluster & ablation candidate analyzer.")
    parser.add_argument("--root", type=pathlib.Path, default=pathlib.Path(__file__).resolve().parents[1], help="Repository root")
    parser.add_argument("--since-commits", type=int, default=50, help="Number of recent non-merge commits to inspect")
    parser.add_argument("--min-dates", type=int, default=3, help="Distinct-date threshold for promotion candidates")
    parser.add_argument("--decisions-tsv", type=pathlib.Path, default=None, help="Optional path to external decisions.tsv")
    parser.add_argument("--format", choices=("markdown", "json"), default="markdown", help="Output format")
    parser.add_argument("--dry-run", action="store_true", help="Read-only inspection mode (no files modified)")
    parser.add_argument("--out", type=pathlib.Path, default=None, help="Optional output file path")
    args = parser.parse_args(argv)

    report = analyze(
        root=args.root.resolve(),
        since_commits=args.since_commits,
        min_dates=args.min_dates,
        decisions_tsv=args.decisions_tsv,
    )
    output = json.dumps(report, indent=2, ensure_ascii=False) + "\n" if args.format == "json" else render_markdown(report)
    if args.out and not args.dry_run:
        args.out.write_text(output, encoding="utf-8")
    else:
        print(output, end="")
    return 0


if __name__ == "__main__":
    sys.exit(main())
