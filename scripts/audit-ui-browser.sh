#!/usr/bin/env bash
# End-to-end rendered browser audit combining bugx ui_audit.py (axe-core across
# desktop/mobile/zoom/light/dark) and Lighthouse (performance, accessibility, best-practices).
#
# Usage:
#   ./scripts/audit-ui-browser.sh [--skip-build] [--port 13458] [--out <dir>] [--route name:/path]
#
# Environment overrides:
#   BUGX_UI_PYTHON   Python interpreter with Playwright installed (default: $HOME/.bugx/venv/bin/python)
#   BUGX_UI_AUDIT    Path to bugx ui_audit.py (default: $HOME/.bugx/core/probes/ui_audit.py)
#   CHROME_PATH      Chrome/Chromium binary for Lighthouse (auto-detected if unset)
#   MIN_LH_A11Y      Minimum Lighthouse Accessibility score (default: 100)
#   MIN_LH_BP        Minimum Lighthouse Best Practices score (default: 100)
set -euo pipefail

usage() {
  cat <<'EOF'
Usage: scripts/audit-ui-browser.sh [--skip-build] [--port <port>] [--out <dir>] [--route <name:/path>]

Starts an owned local NEXT_PUBLIC_MOCK=1 Next.js server, runs bugx ui_audit.py
(axe-core) and Lighthouse across core ARTEX routes (or custom --route entries),
asserts all expected reports exist with 0 axe violations, 0 horizontal overflow,
and minimum Lighthouse accessibility/best-practices scores, and stops the server on exit.
EOF
}

skip_build=0
port=13458
out_dir=""
custom_routes=()

while [ "$#" -gt 0 ]; do
  case "$1" in
    -h|--help)
      usage
      exit 0
      ;;
    --skip-build)
      skip_build=1
      shift
      ;;
    --port)
      port="$2"
      shift 2
      ;;
    --out)
      out_dir="$2"
      shift 2
      ;;
    --route)
      custom_routes+=("$2")
      shift 2
      ;;
    *)
      echo "error: unknown argument: $1" >&2
      usage >&2
      exit 2
      ;;
  esac
done

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
venv_py="${BUGX_UI_PYTHON:-$HOME/.bugx/venv/bin/python}"
ui_audit="${BUGX_UI_AUDIT:-$HOME/.bugx/core/probes/ui_audit.py}"
min_a11y="${MIN_LH_A11Y:-100}"
min_bp="${MIN_LH_BP:-100}"

if [ -z "${CHROME_PATH:-}" ]; then
  if [ -x "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" ]; then
    CHROME_PATH="/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"
  elif command -v google-chrome >/dev/null 2>&1; then
    CHROME_PATH="$(command -v google-chrome)"
  elif command -v chromium >/dev/null 2>&1; then
    CHROME_PATH="$(command -v chromium)"
  fi
fi

if [ ! -x "$venv_py" ] || [ ! -f "$ui_audit" ]; then
  echo "error: required bugx ui_audit.py tool is missing (expected executable BUGX_UI_PYTHON='$venv_py' and BUGX_UI_AUDIT='$ui_audit'); refusing to silently skip." >&2
  exit 2
fi

if [ -z "${CHROME_PATH:-}" ] || [ ! -x "$CHROME_PATH" ]; then
  echo "error: required Chrome/Chromium binary for Lighthouse is missing (set CHROME_PATH); refusing to silently skip." >&2
  exit 2
fi

owned_out=0
if [ -z "$out_dir" ]; then
  out_dir="$(mktemp -d "${TMPDIR:-/tmp}/artex-ui-audit.XXXXXX")"
  owned_out=1
fi
mkdir -p "$out_dir/bugx-ui" "$out_dir/lighthouse"

server_pid=""
cleanup() {
  set +e
  if [ -n "$server_pid" ] && kill -0 "$server_pid" 2>/dev/null; then
    kill "$server_pid" 2>/dev/null
    wait "$server_pid" 2>/dev/null
  fi
  if [ "$owned_out" -eq 1 ] && [ -d "$out_dir" ]; then
    python3 -c 'import shutil, sys; shutil.rmtree(sys.argv[1], ignore_errors=True)' "$out_dir"
  fi
}
trap cleanup EXIT INT TERM

cd "$repo_root/web"
if [ "$skip_build" -eq 0 ]; then
  NEXT_EXPORT=0 NEXT_PUBLIC_MOCK=1 npm run build
fi

NEXT_EXPORT=0 NEXT_PUBLIC_MOCK=1 npx --no-install next start -H 127.0.0.1 -p "$port" > "$out_dir/next-server.log" 2>&1 &
server_pid=$!

ready=0
for _ in $(seq 1 40); do
  if curl -sSf "http://127.0.0.1:$port/dashboard" >/dev/null 2>&1; then
    ready=1
    break
  fi
  sleep 0.5
done
if [ "$ready" -ne 1 ]; then
  echo "error: mock Next.js server failed to start on 127.0.0.1:$port" >&2
  if [ -f "$out_dir/next-server.log" ]; then
    cat "$out_dir/next-server.log" >&2
  fi
  exit 1
fi

if [ "${#custom_routes[@]}" -gt 0 ]; then
  routes=("${custom_routes[@]}")
else
  routes=(
    "dashboard:/dashboard"
    "tasks:/function/tasks"
    "assets:/function/assets"
    "traffic:/function/traffic"
    "findings:/function/findings"
    "chat:/chat"
    "approvals:/system/intercept/approvals"
    "logs:/system/logs"
    "settings:/system/settings"
  )
fi

expected_names=()
for item in "${routes[@]}"; do
  expected_names+=("${item%%:*}")
done

tool_failures=0

for item in "${routes[@]}"; do
  name="${item%%:*}"
  route="${item#*:}"
  for scheme in light dark; do
    mkdir -p "$out_dir/bugx-ui/$name/$scheme"
    if ! "$venv_py" "$ui_audit" --root "$repo_root" \
      --url "http://127.0.0.1:$port$route" \
      --out-dir "$out_dir/bugx-ui/$name/$scheme" \
      --viewport "desktop=1440x900" \
      --viewport "mobile=390x844" \
      --color-scheme "$scheme" \
      > "$out_dir/bugx-ui/$name.$scheme.stdout.json" 2> "$out_dir/bugx-ui/$name.$scheme.stderr.log"; then
      echo "error: bugx ui_audit.py failed for route '$name' ($scheme)" >&2
      tool_failures=$((tool_failures + 1))
    fi
  done
done

for item in "${routes[@]}"; do
  name="${item%%:*}"
  route="${item#*:}"
  if ! CHROME_PATH="$CHROME_PATH" npx --yes lighthouse "http://127.0.0.1:$port$route" \
    --preset=desktop \
    --only-categories=performance,accessibility,best-practices \
    --output=json \
    --output-path="$out_dir/lighthouse/$name.json" \
    --chrome-flags="--headless=new --no-sandbox --disable-gpu" \
    --quiet 2> "$out_dir/lighthouse/$name.stderr.log"; then
    echo "error: Lighthouse failed for route '$name'" >&2
    tool_failures=$((tool_failures + 1))
  fi
done

python3 - "$out_dir" "$tool_failures" "$min_a11y" "$min_bp" "${expected_names[@]}" <<'PY'
import json, pathlib, sys
out = pathlib.Path(sys.argv[1])
tool_failures = int(sys.argv[2])
min_a11y = int(sys.argv[3])
min_bp = int(sys.argv[4])
expected = sys.argv[5:]
failed = tool_failures > 0

print("=== bugx ui_audit.py (axe-core light+dark) ===")
for page in expected:
    for scheme in ("light", "dark"):
        m = out / "bugx-ui" / page / scheme / "manifest.json"
        if not m.is_file():
            print(f"  {page:12s} ({scheme:5s}) | MISSING manifest.json")
            failed = True
            continue
        data = json.loads(m.read_text())
        captures = data.get("captures") or []
        if not captures:
            print(f"  {page:12s} ({scheme:5s}) | EMPTY captures")
            failed = True
            continue
        viols = 0
        overflow = 0
        for cap in captures:
            insp = cap.get("inspection") or {}
            overflow = max(overflow, int(insp.get("horizontal_overflow_px") or 0))
            for v in (insp.get("axe") or {}).get("violations") or []:
                viols += len(v.get("targets") or [])
        print(f"  {page:12s} ({scheme:5s}) | axe_violations={viols} | overflow_px={overflow}")
        if viols > 0 or overflow > 0:
            failed = True

print("=== Lighthouse (desktop) ===")
for page in expected:
    f = out / "lighthouse" / f"{page}.json"
    if not f.is_file():
        print(f"  {page:12s} | MISSING lighthouse json")
        failed = True
        continue
    d = json.loads(f.read_text())
    cats = d.get("categories") or {}
    perf = round((cats.get("performance", {}).get("score") or 0) * 100)
    a11y = round((cats.get("accessibility", {}).get("score") or 0) * 100)
    bp = round((cats.get("best-practices", {}).get("score") or 0) * 100)
    print(f"  {page:12s} | perf={perf:3d} a11y={a11y:3d} bp={bp:3d}")
    if a11y < min_a11y or bp < min_bp:
        failed = True

if tool_failures > 0:
    print(f"ERROR: {tool_failures} audit tool invocation(s) exited non-zero.", file=sys.stderr)

sys.exit(1 if failed else 0)
PY
