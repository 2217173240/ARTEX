#!/usr/bin/env bash
# Run bugx probe sast across tracked repository files without scanning node_modules/.next/out.
# Exports a clean git archive snapshot outside the repo, scans per directory with bounded
# timeouts so a single complex file cannot stall the whole run, and cleans up on exit.
#
# Usage:
#   ./scripts/audit-bugx-sast.sh [--timeout 30] [--out <json-path>] [--strict-timeouts] [--report-only]
set -euo pipefail

usage() {
  cat <<'EOF'
Usage: scripts/audit-bugx-sast.sh [--timeout <seconds>] [--out <json-path>] [--strict-timeouts] [--report-only]

Exports tracked files via `git archive HEAD` into a temporary directory outside the repo,
runs `bugx probe sast` per top-level directory plus root SCA (go.mod, web/package.json),
falls back to per-file scanning when a directory times out, prints a summary, and removes
the temporary export on exit.

Exits non-zero when any findings are reported unless --report-only is passed explicitly.
EOF
}

per_dir_timeout=30
out_json=""
strict_timeouts=0
report_only=0

while [ "$#" -gt 0 ]; do
  case "$1" in
    -h|--help)
      usage
      exit 0
      ;;
    --timeout)
      per_dir_timeout="$2"
      shift 2
      ;;
    --out)
      out_json="$2"
      shift 2
      ;;
    --strict-timeouts)
      strict_timeouts=1
      shift
      ;;
    --report-only)
      report_only=1
      shift
      ;;
    *)
      echo "error: unknown argument: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

command -v bugx >/dev/null 2>&1 || {
  echo "error: bugx CLI is not installed (install with: npm i -g bugx-cli)" >&2
  exit 2
}

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
clean_dir="$(mktemp -d "${TMPDIR:-/tmp}/artex-bugx-clean.XXXXXX")"
cleanup() {
  python3 -c 'import shutil, sys; shutil.rmtree(sys.argv[1], ignore_errors=True)' "$clean_dir"
}
trap cleanup EXIT INT TERM

git -C "$repo_root" archive HEAD | tar -x -C "$clean_dir"

PYTHONPATH="$repo_root/scripts" python3 - "$clean_dir" "$per_dir_timeout" "$out_json" "$strict_timeouts" "$report_only" <<'PY'
import json, pathlib, shutil, subprocess, sys, tempfile, time
from audit_receipts import IncompleteScan, parse_sast_receipt

clean = pathlib.Path(sys.argv[1])
timeout_sec = str(sys.argv[2])
out_json = sys.argv[3]
strict_timeouts = sys.argv[4] == "1"
report_only = sys.argv[5] == "1"

targets = []
for p in sorted(clean.iterdir()):
    if not p.is_dir():
        continue
    if p.name == "web":
        for sub in sorted(p.iterdir()):
            if sub.is_dir() and sub.name in ("src", "scripts"):
                targets.append(sub)
    elif p.name not in ("screenshots", "docs"):
        targets.append(p)

def run_scan(root_path):
    t0 = time.time()
    r = subprocess.run(
        ["bugx", "probe", "sast", "--root", str(root_path), "--timeout-seconds", timeout_sec,
         "scan", "--tools", "builtin", "--allow-degraded", "--json"],
        capture_output=True, text=True,
    )
    dt = round(time.time() - t0, 2)
    if r.returncode:
        try:
            data = json.loads(r.stdout)
        except json.JSONDecodeError:
            data = {}
        return r.returncode, dt, data if isinstance(data, dict) else {}
    try:
        data = parse_sast_receipt(r.stdout)
    except IncompleteScan as exc:
        print(f"Incomplete SAST receipt for {root_path}: {exc}", file=sys.stderr)
        return 1, dt, exc.report
    except ValueError as exc:
        raise ValueError(f"Invalid SAST receipt for {root_path}: {exc}") from exc
    return r.returncode, dt, data

summary = []
all_findings = []
timed_out_targets = []
for t in targets:
    rel = str(t.relative_to(clean))
    rc, dt, data = run_scan(t)
    findings = data.get("findings") or []
    if rc == 0:
        for f in findings:
            f["_target"] = rel
            all_findings.append(f)
        summary.append({
            "target": rel,
            "rc": rc,
            "sec": dt,
            "scanned_files": data.get("scanned_files"),
            "findings": len(findings),
            "status": data.get("status") or "OK",
        })
        continue

    # Directory scan timed out or errored: fall back to per-file isolation so
    # healthy sibling files in the same package are still audited.
    files = sorted(p for p in t.rglob("*") if p.is_file())
    scanned_count = 0
    fallback_findings = 0
    failed_files = []
    fallback_sec = dt
    for fpath in files:
        frel = str(fpath.relative_to(clean))
        with tempfile.TemporaryDirectory(prefix="artex-bugx-file-") as ftd:
            dst = pathlib.Path(ftd) / fpath.relative_to(t)
            dst.parent.mkdir(parents=True, exist_ok=True)
            shutil.copy2(fpath, dst)
            frc, fdt, fdata = run_scan(ftd)
            fallback_sec = round(fallback_sec + fdt, 2)
            if frc == 0:
                scanned_count += fdata["scanned_files"]
                ff = fdata.get("findings") or []
                for item in ff:
                    item["_target"] = frel
                    all_findings.append(item)
                fallback_findings += len(ff)
            else:
                failed_files.append(frel)
                timed_out_targets.append(frel)
    status = "PARTIAL_FALLBACK" if failed_files else "COMPLETED_VIA_FALLBACK"
    summary.append({
        "target": rel,
        "rc": 0 if not failed_files else rc,
        "sec": fallback_sec,
        "scanned_files": scanned_count,
        "findings": fallback_findings,
        "status": status,
        "failed_files": failed_files,
    })

# Root SCA on go.mod & web/package.json
with tempfile.TemporaryDirectory(prefix="artex-bugx-sca-") as td:
    for name in ("go.mod", "go.sum", "build.sh", "dev.sh", "Makefile", "Dockerfile"):
        src = clean / name
        if src.is_file():
            shutil.copy2(src, pathlib.Path(td) / name)
    if (clean / "web" / "package.json").is_file():
        (pathlib.Path(td) / "web").mkdir()
        shutil.copy2(clean / "web" / "package.json", pathlib.Path(td) / "web" / "package.json")
    rc, _, sca = run_scan(td)
    sca_findings = sca.get("findings") or []
    for f in sca_findings:
        f["_target"] = "root-sca"
        all_findings.append(f)
    if rc != 0:
        timed_out_targets.append("root-sca")
    summary.append({
        "target": "root-sca",
        "rc": rc,
        "scanned_files": sca.get("scanned_files"),
        "findings": len(sca_findings),
        "status": sca.get("status") or ("TIMEOUT_OR_ERROR" if rc != 0 else "OK"),
    })

report = {
    "scanned_targets": len(summary),
    "total_findings": len(all_findings),
    "timed_out_targets": timed_out_targets,
    "summary": summary,
    "findings": all_findings,
}
if out_json:
    pathlib.Path(out_json).write_text(json.dumps(report, indent=2, ensure_ascii=False) + "\n")

for s in summary:
    extra = f" failed_files={s['failed_files']}" if s.get("failed_files") else ""
    print(f"{s['target']:18s} rc={s['rc']} files={str(s['scanned_files']):>4s} findings={s['findings']:>3d} {s['status']}{extra}")
print(f"TOTAL_FINDINGS={len(all_findings)}")
print(f"TIMED_OUT_TARGETS={len(timed_out_targets)}")
failed = False
if all_findings and not report_only:
    print(f"ERROR: SAST reported {len(all_findings)} finding(s); refusing to exit 0 (pass --report-only to inspect without gating).", file=sys.stderr)
    failed = True
if strict_timeouts and timed_out_targets:
    print(f"ERROR: SAST had {len(timed_out_targets)} timed-out/errored target(s) under --strict-timeouts.", file=sys.stderr)
    failed = True
if failed:
    sys.exit(1)
PY
