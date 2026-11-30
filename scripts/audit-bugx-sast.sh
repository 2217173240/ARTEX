#!/usr/bin/env bash
# Run bugx probe sast across tracked repository files without scanning node_modules/.next/out.
# Exports a clean git archive snapshot outside the repo, scans per directory with bounded
# timeouts so a single complex file cannot stall the whole run, and cleans up on exit.
#
# Usage:
#   ./scripts/audit-bugx-sast.sh [--timeout 30] [--out <json-path>]
set -euo pipefail

usage() {
  cat <<'EOF'
Usage: scripts/audit-bugx-sast.sh [--timeout <seconds>] [--out <json-path>]

Exports tracked files via `git archive HEAD` into a temporary directory outside the repo,
runs `bugx probe sast` per top-level directory plus root SCA (go.mod, web/package.json),
prints a JSON summary, and removes the temporary export on exit.
EOF
}

per_dir_timeout=30
out_json=""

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

python3 - "$clean_dir" "$per_dir_timeout" "$out_json" <<'PY'
import json, pathlib, shutil, subprocess, sys, tempfile, time

clean = pathlib.Path(sys.argv[1])
timeout_sec = str(sys.argv[2])
out_json = sys.argv[3]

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

summary = []
all_findings = []
for t in targets:
    rel = str(t.relative_to(clean))
    t0 = time.time()
    r = subprocess.run(
        ["bugx", "probe", "sast", "--root", str(t), "--timeout-seconds", timeout_sec,
         "scan", "--tools", "builtin", "--allow-degraded", "--json"],
        capture_output=True, text=True,
    )
    dt = round(time.time() - t0, 2)
    try:
        data = json.loads(r.stdout) if r.stdout.strip() else {}
    except Exception as exc:
        data = {"parse_error": str(exc)}
    findings = data.get("findings") or []
    for f in findings:
        f["_target"] = rel
        all_findings.append(f)
    summary.append({
        "target": rel,
        "rc": r.returncode,
        "sec": dt,
        "scanned_files": data.get("scanned_files"),
        "findings": len(findings),
        "status": data.get("status") or ("TIMEOUT_OR_ERROR" if r.returncode != 0 else "OK"),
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
    r = subprocess.run(
        ["bugx", "probe", "sast", "--root", td, "--timeout-seconds", timeout_sec,
         "scan", "--tools", "builtin", "--allow-degraded", "--json"],
        capture_output=True, text=True,
    )
    sca = json.loads(r.stdout) if r.stdout.strip() else {}
    sca_findings = sca.get("findings") or []
    for f in sca_findings:
        f["_target"] = "root-sca"
        all_findings.append(f)
    summary.append({
        "target": "root-sca",
        "rc": r.returncode,
        "scanned_files": sca.get("scanned_files"),
        "findings": len(sca_findings),
        "status": sca.get("status") or "OK",
    })

report = {
    "scanned_targets": len(summary),
    "total_findings": len(all_findings),
    "summary": summary,
    "findings": all_findings,
}
if out_json:
    pathlib.Path(out_json).write_text(json.dumps(report, indent=2, ensure_ascii=False) + "\n")

for s in summary:
    print(f"{s['target']:18s} rc={s['rc']} files={str(s['scanned_files']):>4s} findings={s['findings']:>3d} {s['status']}")
print(f"TOTAL_FINDINGS={len(all_findings)}")
PY
