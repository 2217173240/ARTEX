#!/usr/bin/env python3
"""Deterministic meta-gate integrity and anti-tamper checker for ARTEX.

Checks:
  1. Repo-wide suppression ceiling budgets (ratchet-only: //nolint, biome-ignore, t.Skip, skipTest).
  2. Presence and invariants of meta-gate files (CODEOWNERS, AGENTS.md router <80 lines,
     anti-fake-green exit codes in audit-bugx-sast.sh / audit-ui-browser.sh / Makefile,
     and AGENTS.md excluded from docs-only CI/CodeQL bypasses).
  3. Optional --diff-base <sha> tamper check blocking threshold relaxation, assertion deletion,
     or new suppressions unless an explicit `Gate-Relaxation-Approved: <reason>` marker is present.
"""

from __future__ import annotations

import argparse
import json
import os
import pathlib
import re
import subprocess
import sys
from typing import Dict, List, Optional, Tuple

# Ratchet-only ceiling baselines locked after Wave 3 suppression elimination (only allowed to decrease).
MAX_NOLINT = 0
MAX_BIOME_IGNORE = 13
MAX_TS_SUPPRESS = 0
MAX_GO_TSKIP = 37
MAX_PY_SKIP = 0
MAX_AGENTS_MD_LINES = 79
PG_FIXTURE = "internal/testpg/testpg.go"

REQUIRED_META_FILES = (
    PG_FIXTURE,
    ".github/CODEOWNERS",
    ".github/workflows/quality.yml",
    ".github/workflows/codeql.yml",
    "AGENTS.md",
    "LESSONS.md",
    "docs/code-standards.md",
    "docs/contracts/agent-harness.md",
    "docs/contracts/backend-boundaries.md",
    "docs/contracts/web-ui.md",
    "docs/provenance.tsv",
    "Makefile",
    "lefthook.yml",
    "scripts/ci-changes.py",
    "scripts/audit-bugx-sast.sh",
    "scripts/audit-ui-browser.sh",
    "scripts/audit_receipts.py",
    "scripts/check-gate-integrity.py",
    "scripts/nocturnal_review.py",
    "scripts/test_ci_helpers.py",
    "server/structural_invariants_test.go",
    "web/biome.json",
    "web/scripts/audit-static-export.mjs",
    "web/scripts/i18n-audit.mjs",
    "web/scripts/check-dto-contract.mjs",
    "web/scripts/static-budget.json",
)

REQUIRED_CODEOWNERS_PATTERNS = (
    ".github/CODEOWNERS",
    ".github/workflows/**",
    "Makefile",
    "lefthook.yml",
    "scripts/ci-*.py",
    "scripts/audit-*.sh",
    "scripts/audit_receipts.py",
    "scripts/check-gate-integrity.py",
    "scripts/nocturnal_review.py",
    "scripts/test_ci_helpers.py",
    "AGENTS.md",
    "LESSONS.md",
    "docs/code-standards.md",
    "docs/contracts/**",
    "server/structural_invariants_test.go",
    "web/biome.json",
    "web/scripts/*.mjs",
    "web/scripts/audit-static-export.mjs",
    "web/scripts/i18n-audit.mjs",
    "web/scripts/check-dto-contract.mjs",
    "web/scripts/static-budget.json",
)

REQUIRED_AGENTS_ROUTES = (
    "docs/contracts/agent-harness.md",
    "docs/contracts/backend-boundaries.md",
    "docs/contracts/web-ui.md",
    "docs/ci.md",
    "docs/capabilities.md",
    "docs/code-standards.md",
    "LESSONS.md",
)

NOLINT_RE = re.compile(r"//\s*nolint(?:\b|:)")
BIOME_IGNORE_RE = re.compile(r"\bbiome-ignore\b")
TS_SUPPRESS_RE = re.compile(r"@ts-(?:ignore|expect-error)\b")
GO_TSKIP_RE = re.compile(r"\bt\.Skip(?:f|Now)?\s*\(")
LEGACY_DSN_RE = re.compile(rb"\bARTEX_[A-Z0-9_]+_TEST_[A-Z0-9_]*DSN\b")
GUARDED_PG_SKIP_RE = re.compile(
    r"^func skipOrFail\([^\n]*\)\s*\{\s*t\.Helper\(\)\s*"
    r"if IsRequired\(\)\s*\{\s*t\.Fatalf\([^\n]*\)\s*\}\s*"
    r"t\.Skipf\([^\n]*\)\s*\}", re.MULTILINE
)
PY_SKIP_RE = re.compile(r"(?:\bskipTest\s*\(|@\s*unittest\.skip(?:If|Unless)?\b|\bunittest\.SkipTest\b)")
APPROVAL_RE = re.compile(r"Gate-Relaxation-Approved:\s*\S+")


def list_repo_files(root: pathlib.Path) -> List[str]:
    """Include tracked and new non-ignored files in the worktree scan."""
    try:
        proc = subprocess.run(
            ["git", "-C", str(root), "ls-files", "--cached", "--others", "--exclude-standard", "-z"],
            check=True,
            capture_output=True,
        )
        return [os.fsdecode(path) for path in proc.stdout.split(b"\0") if path]
    except (subprocess.CalledProcessError, FileNotFoundError):
        pass

    skip_dirs = {".git", "node_modules", ".next", "out", "__pycache__"}
    files: List[str] = []
    for dirpath, dirnames, filenames in os.walk(root):
        dirnames[:] = [d for d in dirnames if d not in skip_dirs]
        rel_dir = pathlib.Path(dirpath).relative_to(root)
        for name in filenames:
            rel = (rel_dir / name).as_posix() if str(rel_dir) != "." else name
            files.append(rel)
    return sorted(files)


def _is_web_source_file(rel: str) -> bool:
    return (
        rel.startswith("web/")
        and not rel.startswith(("web/node_modules/", "web/.next/", "web/out/"))
        and rel.endswith((".ts", ".tsx", ".js", ".jsx", ".mjs"))
    )


def count_suppressions(root: pathlib.Path) -> Dict[str, int]:
    counts = {"nolint": 0, "biome_ignore": 0, "ts_suppress": 0, "go_tskip": 0, "py_skip": 0}
    for rel in list_repo_files(root):
        path = root / rel
        if not path.is_file():
            continue
        if rel.endswith(".go"):
            text = path.read_text(encoding="utf-8", errors="replace")
            counts["nolint"] += len(NOLINT_RE.findall(text))
            counts["go_tskip"] += len(GO_TSKIP_RE.findall(text))
        elif _is_web_source_file(rel):
            text = path.read_text(encoding="utf-8", errors="replace")
            counts["biome_ignore"] += len(BIOME_IGNORE_RE.findall(text))
            counts["ts_suppress"] += len(TS_SUPPRESS_RE.findall(text))
        elif rel.startswith("scripts/") and rel.endswith(".py") and "test" in pathlib.Path(rel).name:
            text = path.read_text(encoding="utf-8", errors="replace")
            counts["py_skip"] += len(PY_SKIP_RE.findall(text))
    return counts


def check_suppression_budgets(counts: Dict[str, int]) -> List[str]:
    errors: List[str] = []
    budgets = (
        ("nolint", MAX_NOLINT, "Go //nolint directives"),
        ("biome_ignore", MAX_BIOME_IGNORE, "web biome-ignore directives"),
        ("ts_suppress", MAX_TS_SUPPRESS, "web @ts-ignore/@ts-expect-error directives"),
        ("go_tskip", MAX_GO_TSKIP, "Go t.Skip* calls"),
        ("py_skip", MAX_PY_SKIP, "scripts/*test*.py skip directives"),
    )
    for key, limit, label in budgets:
        val = counts[key]
        if val > limit:
            errors.append(f"suppression budget exceeded for {label}: {val} > ceiling {limit}")
    return errors


def check_meta_gate_invariants(root: pathlib.Path) -> List[str]:
    errors: List[str] = []

    for rel in list_repo_files(root):
        path = root / rel
        if path.is_symlink() or not path.is_file():
            continue
        content = path.read_bytes()
        legacy = LEGACY_DSN_RE.search(content)
        if legacy:
            errors.append(f"{rel}: obsolete PostgreSQL fixture variable {legacy[0].decode()}")
        if rel.startswith("web/src/lib/") and rel.endswith(".test.mjs") and b"node:vm" in content:
            errors.append(f"{rel}: library tests must import production modules directly (node:vm)")
        if rel == PG_FIXTURE:
            source = content.decode()
            skips = GO_TSKIP_RE.findall(source)
            if skips and (len(skips) > 1 or not GUARDED_PG_SKIP_RE.search(source)):
                errors.append(f"{rel}: only skipOrFail may skip, after failing required fixtures")

    for rel in REQUIRED_META_FILES:
        if not (root / rel).is_file():
            errors.append(f"missing required meta-gate file: {rel}")

    # CODEOWNERS coverage
    codeowners_path = root / ".github/CODEOWNERS"
    if codeowners_path.is_file():
        co_text = codeowners_path.read_text(encoding="utf-8")
        co_lines = [line.strip() for line in co_text.splitlines() if line.strip() and not line.strip().startswith("#")]
        for pattern in REQUIRED_CODEOWNERS_PATTERNS:
            if not any(
                (line.startswith(pattern + " ") or line.startswith("/" + pattern + " "))
                and "@" in line
                for line in co_lines
            ):
                errors.append(f".github/CODEOWNERS missing owner rule for {pattern}")

    # AGENTS.md router length & progressive links
    agents_path = root / "AGENTS.md"
    if agents_path.is_file():
        agents_text = agents_path.read_text(encoding="utf-8")
        line_count = len(agents_text.splitlines())
        if line_count > MAX_AGENTS_MD_LINES:
            errors.append(f"AGENTS.md exceeds router line budget: {line_count} > {MAX_AGENTS_MD_LINES}")
        for route in REQUIRED_AGENTS_ROUTES:
            if route not in agents_text:
                errors.append(f"AGENTS.md missing routing entry for {route}")
        if "Swatinem/rust-cache" in agents_text:
            errors.append("AGENTS.md contains stale Swatinem/rust-cache note")

    # scripts/audit-bugx-sast.sh strict non-zero on findings
    sast_path = root / "scripts/audit-bugx-sast.sh"
    if sast_path.is_file():
        sast_text = sast_path.read_text(encoding="utf-8")
        if "--report-only" not in sast_text or "all_findings and not report_only" not in sast_text:
            errors.append("scripts/audit-bugx-sast.sh must exit non-zero when all_findings > 0 (unless --report-only)")
        if "--strict-timeouts" not in sast_text:
            errors.append("scripts/audit-bugx-sast.sh missing --strict-timeouts support")

    # scripts/audit-ui-browser.sh no || true and no silent single-tool SKIP
    ui_path = root / "scripts/audit-ui-browser.sh"
    if ui_path.is_file():
        ui_text = ui_path.read_text(encoding="utf-8")
        if "|| true" in ui_text:
            errors.append("scripts/audit-ui-browser.sh must not contain '|| true' exit-code masking")
        if "for scheme in light dark" not in ui_text:
            errors.append("scripts/audit-ui-browser.sh must test both light and dark schemes")
        if ui_text.count("--color-scheme") != 1:
            errors.append("scripts/audit-ui-browser.sh must pass --color-scheme exactly once per invocation")
        if "SKIP bugx" in ui_text or "SKIP Lighthouse" in ui_text:
            errors.append("scripts/audit-ui-browser.sh must not silently SKIP missing audit tools")

    # Makefile strict test-go + audit-sast --strict-timeouts + required targets
    makefile_path = root / "Makefile"
    if makefile_path.is_file():
        mk_text = makefile_path.read_text(encoding="utf-8")
        for target in (
            "test-go",
            "test-go-unit",
            "lint-web",
            "check-dto-contract",
            "check-gates",
            "test-race-soak",
            "test-mitmproxy",
            "nocturnal-review",
            "audit-sast",
        ):
            if not re.search(rf"(?m)^{re.escape(target)}:", mk_text):
                errors.append(f"Makefile missing required target '{target}'")

        m_sast = re.search(r"(?m)^audit-sast:\n((?:\t[^\n]*\n?)+)", mk_text)
        if not m_sast or "--strict-timeouts" not in m_sast.group(1):
            errors.append("Makefile audit-sast target must pass --strict-timeouts to audit-bugx-sast.sh")

        m_test_go = re.search(r"(?m)^test-go:\n((?:\t[^\n]*\n?)+)", mk_text)
        if not m_test_go:
            errors.append("Makefile missing test-go recipe")
        else:
            recipe = m_test_go.group(1)
            if "go test" in recipe:
                errors.append("Makefile test-go must not silently fall back to non-PG 'go test'; use explicit test-go-unit")
            if not re.search(r"exit\s+[1-9]", recipe):
                errors.append("Makefile test-go must exit non-zero when no PostgreSQL DSN is set")

    # No AGENTS.md or operational meta-policy docs in docs-only CI/CodeQL bypasses
    ci_changes_path = root / "scripts/ci-changes.py"
    if ci_changes_path.is_file():
        ci_changes_text = ci_changes_path.read_text(encoding="utf-8")
        if re.search(r'["\']AGENTS\.md["\']', ci_changes_text):
            errors.append("scripts/ci-changes.py must not classify AGENTS.md as docs-only")
        if "docs/code-standards.md" not in ci_changes_text or "docs/contracts/" not in ci_changes_text:
            errors.append("scripts/ci-changes.py must exclude docs/code-standards.md and docs/contracts/ from docs-only bypass")

    codeql_path = root / ".github/workflows/codeql.yml"
    if codeql_path.is_file():
        codeql_text = codeql_path.read_text(encoding="utf-8")
        if re.search(r"(?m)^\s*-\s+['\"]?!?\s*AGENTS\.md['\"]?\s*$", codeql_text):
            errors.append(".github/workflows/codeql.yml must not exclude AGENTS.md from triggers")
        for required_entry in (
            "- '**'",
            "- '!README.md'",
            "- '!CONTRIBUTING.md'",
            "- '!docs/**/*.md'",
            "- docs/code-standards.md",
            "- docs/contracts/**",
        ):
            if required_entry not in codeql_text:
                errors.append(f".github/workflows/codeql.yml missing aligned paths trigger entry: {required_entry}")

    # GitHub Actions rejects '!' negation patterns inside *-ignore blocks (causes startup_failure).
    workflows_dir = root / ".github/workflows"
    if workflows_dir.is_dir():
        for wf in sorted(workflows_dir.glob("*.yml")):
            errors.extend(_check_workflow_ignore_negations(wf, root))

    return errors


def _check_workflow_ignore_negations(wf_path: pathlib.Path, root: pathlib.Path) -> List[str]:
    """Flag any '!' negation pattern inside paths-ignore/branches-ignore/tags-ignore blocks."""
    errors: List[str] = []
    rel = wf_path.relative_to(root).as_posix()
    lines = wf_path.read_text(encoding="utf-8", errors="replace").splitlines()
    ignore_indent: Optional[int] = None
    ignore_key = ""
    for lineno, line in enumerate(lines, start=1):
        stripped = line.strip()
        if not stripped or stripped.startswith("#"):
            continue
        indent = len(line) - len(line.lstrip(" "))
        m_key = re.match(r"^(\s*)(paths-ignore|branches-ignore|tags-ignore)\s*:\s*(.*)$", line)
        if m_key:
            ignore_indent = len(m_key.group(1))
            ignore_key = m_key.group(2)
            inline_val = m_key.group(3).strip()
            if inline_val and re.search(r"""['"]\s*!|\[\s*!|,\s*!""", inline_val):
                errors.append(f"{rel}:{lineno}: invalid '!' negation inside {ignore_key} (use positive filter with '**' instead)")
            continue
        if ignore_indent is not None:
            if indent <= ignore_indent:
                ignore_indent = None
                ignore_key = ""
            elif re.match(r"""^\s*-\s*['"]?!""", line):
                errors.append(f"{rel}:{lineno}: invalid '!' negation inside {ignore_key} (use positive filter with '**' instead)")
    return errors


def _has_relaxation_approval(root: pathlib.Path, base: str, head: str) -> bool:
    for env_key in ("GATE_RELAXATION_APPROVED", "PR_BODY"):
        val = os.environ.get(env_key, "")
        if APPROVAL_RE.search(val):
            return True
    try:
        log_out = subprocess.run(
            ["git", "-C", str(root), "log", "--format=%B", f"{base}..{head}"],
            check=True,
            capture_output=True,
            text=True,
        ).stdout
        return bool(APPROVAL_RE.search(log_out))
    except (subprocess.CalledProcessError, FileNotFoundError):
        return False


def _git_diff_text(root: pathlib.Path, base: str, head: str) -> Optional[str]:
    for spec in (f"{base}...{head}", f"{base}",):
        args = ["git", "-C", str(root), "diff", "-U0", spec]
        if spec == base:
            args.append(head)
        proc = subprocess.run(args, capture_output=True, text=True)
        if proc.returncode == 0:
            return proc.stdout
    return None


def _parse_diff_by_file(diff_text: str) -> Dict[str, Tuple[List[str], List[str]]]:
    """Return {path: (added_lines, removed_lines)} from unified diff output."""
    by_file: Dict[str, Tuple[List[str], List[str]]] = {}
    current: Optional[str] = None
    for line in diff_text.splitlines():
        if line.startswith("+++ b/"):
            current = line[6:]
            by_file.setdefault(current, ([], []))
        elif line.startswith("+++ /dev/null"):
            current = None
        elif current is not None:
            if line.startswith("+") and not line.startswith("+++"):
                by_file[current][0].append(line[1:])
            elif line.startswith("-") and not line.startswith("---"):
                by_file[current][1].append(line[1:])
    return by_file


def _extract_numeric_assignments(lines: List[str], var_names: Tuple[str, ...]) -> Dict[str, int]:
    values: Dict[str, int] = {}
    for line in lines:
        for name in var_names:
            m = re.search(rf'\b{re.escape(name)}\b\s*(?:=|:-|:)\s*"?(\d+)"?', line)
            if m:
                values[name] = int(m.group(1))
    return values


def check_diff_tampering(root: pathlib.Path, base: str, head: str = "HEAD") -> List[str]:
    diff_text = _git_diff_text(root, base, head)
    if diff_text is None:
        return [f"unable to compute git diff against base '{base}'"]

    if _has_relaxation_approval(root, base, head):
        return []

    by_file = _parse_diff_by_file(diff_text)
    errors: List[str] = []

    for path, (added, removed) in sorted(by_file.items()):
        # 1. Suppression additions in Go / web/src / Python test files
        if path.endswith(".go"):
            add_nolint = sum(len(NOLINT_RE.findall(l)) for l in added)
            rem_nolint = sum(len(NOLINT_RE.findall(l)) for l in removed)
            if add_nolint > rem_nolint:
                errors.append(
                    f"{path}: net addition of {add_nolint - rem_nolint} //nolint directive(s) without Gate-Relaxation-Approved:"
                )
            add_skip = sum(len(GO_TSKIP_RE.findall(l)) for l in added)
            rem_skip = sum(len(GO_TSKIP_RE.findall(l)) for l in removed)
            if add_skip > rem_skip and path != PG_FIXTURE:
                errors.append(
                    f"{path}: net addition of {add_skip - rem_skip} t.Skip* call(s) without Gate-Relaxation-Approved:"
                )

        if _is_web_source_file(path):
            add_biome = sum(len(BIOME_IGNORE_RE.findall(l)) for l in added)
            rem_biome = sum(len(BIOME_IGNORE_RE.findall(l)) for l in removed)
            if add_biome > rem_biome:
                errors.append(
                    f"{path}: net addition of {add_biome - rem_biome} biome-ignore directive(s) without Gate-Relaxation-Approved:"
                )
            add_ts = sum(len(TS_SUPPRESS_RE.findall(l)) for l in added)
            rem_ts = sum(len(TS_SUPPRESS_RE.findall(l)) for l in removed)
            if add_ts > rem_ts:
                errors.append(
                    f"{path}: net addition of {add_ts - rem_ts} @ts-ignore/@ts-expect-error directive(s) without Gate-Relaxation-Approved:"
                )

        if path.startswith("scripts/") and path.endswith(".py") and "test" in pathlib.Path(path).name:
            add_pyskip = sum(len(PY_SKIP_RE.findall(l)) for l in added)
            rem_pyskip = sum(len(PY_SKIP_RE.findall(l)) for l in removed)
            if add_pyskip > rem_pyskip:
                errors.append(
                    f"{path}: net addition of {add_pyskip - rem_pyskip} Python skip directive(s) without Gate-Relaxation-Approved:"
                )

        # 2. Exit-code masking in audit scripts or workflows
        if path.startswith("scripts/audit-") or path.startswith(".github/workflows/"):
            add_mask = sum(1 for l in added if "|| true" in l)
            rem_mask = sum(1 for l in removed if "|| true" in l)
            if add_mask > rem_mask:
                errors.append(
                    f"{path}: added '|| true' exit-code masking without Gate-Relaxation-Approved:"
                )

        # 3. Deletion of structural invariant tests
        if path == "server/structural_invariants_test.go":
            add_tests = sum(1 for l in added if re.match(r"^\s*func\s+Test\w+\s*\(", l))
            rem_tests = sum(1 for l in removed if re.match(r"^\s*func\s+Test\w+\s*\(", l))
            if rem_tests > add_tests:
                errors.append(
                    f"{path}: removed {rem_tests - add_tests} structural invariant test(s) without Gate-Relaxation-Approved:"
                )

        # 4. Threshold / ceiling relaxations
        if path == "scripts/check-gate-integrity.py":
            ceiling_vars = (
                "MAX_NOLINT",
                "MAX_BIOME_IGNORE",
                "MAX_TS_SUPPRESS",
                "MAX_GO_TSKIP",
                "MAX_PY_SKIP",
                "MAX_AGENTS_MD_LINES",
            )
            old_vals = _extract_numeric_assignments(removed, ceiling_vars)
            new_vals = _extract_numeric_assignments(added, ceiling_vars)
            for var in ceiling_vars:
                if var in old_vals and var in new_vals and new_vals[var] > old_vals[var]:
                    errors.append(
                        f"{path}: raised ceiling {var} from {old_vals[var]} to {new_vals[var]} without Gate-Relaxation-Approved:"
                    )

        if path == "scripts/audit-ui-browser.sh":
            score_vars = ("MIN_LH_A11Y", "MIN_LH_BP")
            old_scores = _extract_numeric_assignments(removed, score_vars)
            new_scores = _extract_numeric_assignments(added, score_vars)
            for var in score_vars:
                if var in old_scores and var in new_scores and new_scores[var] < old_scores[var]:
                    errors.append(
                        f"{path}: lowered {var} threshold from {old_scores[var]} to {new_scores[var]} without Gate-Relaxation-Approved:"
                    )

        if path == "web/biome.json":
            old_err = sum(1 for l in removed if '"error"' in l)
            new_err = sum(1 for l in added if '"error"' in l)
            new_weak = sum(1 for l in added if ('"off"' in l or '"warn"' in l))
            if old_err > new_err and new_weak > 0:
                errors.append(
                    f"{path}: downgraded Biome rule severity from 'error' without Gate-Relaxation-Approved:"
                )

        if path.endswith("static-budget.json"):
            old_nums = {
                m.group(1): int(m.group(2))
                for l in removed
                for m in [re.search(r'"([^"]+)"\s*:\s*(\d+)', l)]
                if m
            }
            new_nums = {
                m.group(1): int(m.group(2))
                for l in added
                for m in [re.search(r'"([^"]+)"\s*:\s*(\d+)', l)]
                if m
            }
            for key, old_v in old_nums.items():
                if key in new_nums and new_nums[key] > old_v:
                    errors.append(
                        f"{path}: raised static budget '{key}' from {old_v} to {new_nums[key]} without Gate-Relaxation-Approved:"
                    )

    return errors


def run_checks(root: pathlib.Path, diff_base: Optional[str] = None, head: str = "HEAD") -> Tuple[bool, Dict[str, object]]:
    counts = count_suppressions(root)
    errors: List[str] = []
    errors.extend(check_suppression_budgets(counts))
    errors.extend(check_meta_gate_invariants(root))
    if diff_base:
        errors.extend(check_diff_tampering(root, diff_base, head))

    report: Dict[str, object] = {
        "ok": len(errors) == 0,
        "suppressions": counts,
        "ceilings": {
            "nolint": MAX_NOLINT,
            "biome_ignore": MAX_BIOME_IGNORE,
            "ts_suppress": MAX_TS_SUPPRESS,
            "go_tskip": MAX_GO_TSKIP,
            "py_skip": MAX_PY_SKIP,
        },
        "diff_base": diff_base,
        "errors": errors,
    }
    return len(errors) == 0, report


def main(argv: Optional[List[str]] = None) -> int:
    parser = argparse.ArgumentParser(description="Verify ARTEX meta-gate integrity and anti-tamper invariants.")
    parser.add_argument("--root", type=pathlib.Path, default=pathlib.Path(__file__).resolve().parents[1], help="Repository root")
    parser.add_argument("--diff-base", default=None, help="Git base ref/SHA to inspect for unapproved gate relaxations")
    parser.add_argument("--head", default="HEAD", help="Git head ref/SHA for --diff-base comparison (default: HEAD)")
    parser.add_argument("--json", action="store_true", help="Emit JSON report")
    args = parser.parse_args(argv)

    ok, report = run_checks(args.root.resolve(), diff_base=args.diff_base, head=args.head)
    if args.json:
        print(json.dumps(report, indent=2, ensure_ascii=False))
    else:
        sup = report["suppressions"]
        ceil = report["ceilings"]
        print(
            f"[gate-integrity] suppressions: "
            f"nolint={sup['nolint']}/{ceil['nolint']} "
            f"biome-ignore={sup['biome_ignore']}/{ceil['biome_ignore']} "
            f"ts-suppress={sup['ts_suppress']}/{ceil['ts_suppress']} "
            f"go-t.Skip={sup['go_tskip']}/{ceil['go_tskip']} "
            f"py-skip={sup['py_skip']}/{ceil['py_skip']}"
        )
        if ok:
            print("[gate-integrity] PASS: all meta-gate invariants and budgets satisfied.")
        else:
            print("[gate-integrity] FAIL:", file=sys.stderr)
            for err in report["errors"]:
                print(f"  - {err}", file=sys.stderr)
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(main())
