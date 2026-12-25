import argparse
import json
import os
import pathlib
import re
import subprocess
import time

TIMINGS_PATH = os.path.join(os.path.dirname(os.path.abspath(__file__)), "package-timings.json")
SKIP_PATTERN = "^TestLiveContextReview$"
EXCLUDED_TESTS = {"TestLiveContextReview", "TestMain"}
TEST_FUNC_RE = re.compile(r"^func\s+(Test[A-Z0-9_]\w*)\s*\([^)]*\*testing\.T\s*\)", re.MULTILINE)


def packages():
    output = subprocess.run(["go", "list", "./..."], check=True, text=True, stdout=subprocess.PIPE).stdout
    return sorted(output.splitlines())


def _load_timings_raw():
    try:
        with open(TIMINGS_PATH, encoding="utf-8") as handle:
            data = json.load(handle)
    except (OSError, ValueError):
        return {}
    return data if isinstance(data, dict) else {}


def load_timings():
    data = _load_timings_raw()
    default = float(data.get("_meta", {}).get("default_estimate", 3.0))
    table = {}
    for name, value in data.items():
        if name.startswith("_") or not isinstance(value, (int, float)):
            continue
        table[name] = float(value)
    return table, default


def load_test_timings(package):
    data = _load_timings_raw()
    default = float(data.get("_meta", {}).get("default_test_estimate", 0.15))
    raw_pkg = data.get("_test_timings", {}).get(package, {})
    table = {}
    if isinstance(raw_pkg, dict):
        for name, value in raw_pkg.items():
            if isinstance(value, (int, float)):
                table[name] = float(value)
    return table, default


def partition(items, count, timings=None, default_estimate=3.0):
    """按实测时长做 LPT(最长处理时间优先)均衡分片。

    未知包按 default_estimate 估(新包略偏保守,避免低估造成隐性热点);
    无时长数据时退回轮转分片。排序与并列都按包名字典序,保证确定性:
    同一份包列表在任何机器上分出同一结果。
    """
    groups = [[] for _ in range(count)]
    loads = [0.0] * count
    if not timings:
        for index, item in enumerate(items):
            groups[index % count].append(item)
        return groups
    for item in sorted(items, key=lambda name: (-timings.get(name, default_estimate), name)):
        target = min(range(count), key=lambda index: (loads[index], index))
        groups[target].append(item)
        loads[target] += timings.get(item, default_estimate)
    return groups


def parse_split_specs(specs):
    splits = {}
    for spec in specs or ():
        if "=" not in spec:
            raise ValueError(f"invalid --split-package spec {spec!r}; expected PKG=K")
        pkg, raw_k = spec.rsplit("=", 1)
        pkg = pkg.strip()
        k = int(raw_k)
        if not pkg or k < 2:
            raise ValueError(f"invalid --split-package spec {spec!r}; K must be >= 2")
        splits[pkg] = k
    return splits


def expand_work_units(pkgs, timings=None, default_estimate=3.0, split_packages=None):
    """将指定重型包展开为 K 个逻辑工作单元(pkg#i/K),以便 LPT 跨分片均衡调度。"""
    splits = split_packages or {}
    units = []
    unit_timings = dict(timings or {})
    for pkg in pkgs:
        k = splits.get(pkg, 1)
        if k > 1:
            base = (timings or {}).get(pkg, default_estimate)
            per_slice = base / k
            for idx in range(k):
                unit = f"{pkg}#{idx}/{k}"
                units.append(unit)
                unit_timings[unit] = per_slice
        else:
            units.append(pkg)
    return units, unit_timings


def parse_work_unit(unit):
    if "#" not in unit:
        return unit, None, None
    pkg, frac = unit.rsplit("#", 1)
    idx_s, total_s = frac.split("/", 1)
    return pkg, int(idx_s), int(total_s)


def list_package_tests(package):
    """通过 `go list -json` 获取受 build tag 过滤后的测试文件并静态扫描顶层 Test 函数，
    避免 `go test -list` 先行编译链接整包（每次额外耗 ~37s）。"""
    output = subprocess.run(
        ["go", "list", "-json", package],
        check=True,
        text=True,
        stdout=subprocess.PIPE,
    ).stdout
    info = json.loads(output)
    pkg_dir = pathlib.Path(info["Dir"])
    files = list(info.get("TestGoFiles") or []) + list(info.get("XTestGoFiles") or [])
    tests = set()
    for fname in files:
        src = (pkg_dir / fname).read_text(encoding="utf-8")
        for match in TEST_FUNC_RE.finditer(src):
            name = match.group(1)
            if name not in EXCLUDED_TESTS:
                tests.add(name)
    return sorted(tests)


def partition_package_tests(test_names, slices, test_timings=None, default_estimate=0.15):
    """将单个包内的顶层测试确定性地划分为 slices 个互不重叠、并集完备的子集。"""
    if slices < 2:
        return [sorted(test_names)]
    groups = partition(sorted(test_names), slices, test_timings or None, default_estimate)
    return [sorted(group) for group in groups]


def build_exact_run_regex(test_names):
    if not test_names:
        return "^$"
    return "^(" + "|".join(re.escape(name) for name in test_names) + ")$"


def tune_ephemeral_postgres(container):
    """禁用临时 CI 容器的每次提交磁盘刷盘等待,保持完整 SQL/事务/锁语义不变。"""
    subprocess.run(
        [
            "docker",
            "exec",
            container,
            "psql",
            "-U",
            "artex_ci",
            "-d",
            "postgres",
            "-v",
            "ON_ERROR_STOP=1",
            "-c",
            "ALTER SYSTEM SET synchronous_commit = off;",
            "-c",
            "SELECT pg_reload_conf();",
        ],
        check=True,
    )


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--shard", type=int, required=True)
    parser.add_argument("--shards", type=int, default=3)
    parser.add_argument("--split-package", action="append", default=[], help="Split one package across K shards as PKG=K")
    args = parser.parse_args()
    if not 0 <= args.shard < args.shards:
        parser.error("shard must be in [0, shards)")
    try:
        split_packages = parse_split_specs(args.split_package)
    except ValueError as err:
        parser.error(str(err))

    timings, default_estimate = load_timings()
    units, unit_timings = expand_work_units(packages(), timings, default_estimate, split_packages)
    selected = partition(units, args.shards, unit_timings, default_estimate)[args.shard]
    print(f"Race shard {args.shard + 1}/{args.shards}: {len(selected)} work units ({', '.join(selected)})", flush=True)
    container = os.environ["POSTGRES_CONTAINER"]
    tune_ephemeral_postgres(container)
    base = "postgres://artex_ci:fixture_only@127.0.0.1:5432/{}?sslmode=disable"
    for index, unit in enumerate(selected, 1):
        package, slice_idx, slice_total = parse_work_unit(unit)
        database = "artex_ci_%s_%s" % (args.shard, index)
        subprocess.run(
            ["docker", "exec", container, "psql", "-U", "artex_ci", "-d", "postgres", "-v", "ON_ERROR_STOP=1", "-c", "CREATE DATABASE %s" % database],
            check=True,
        )
        dsn = base.format(database)
        env = os.environ.copy()
        env.update(
            ARTEX_PG_DSN=dsn,
            ARTEX_TEST_PG_ADMIN_DSN=os.environ["ARTEX_TEST_PG_ADMIN_DSN"],
            ARTEX_TEST_PG_REQUIRED="1",
        )
        cmd = ["go", "test", "-race", "-count=1", "-skip", SKIP_PATTERN]
        label = package
        if slice_idx is not None:
            all_tests = list_package_tests(package)
            test_timings, default_test_est = load_test_timings(package)
            slice_tests = partition_package_tests(all_tests, slice_total, test_timings, default_test_est)[slice_idx]
            if not slice_tests:
                print(f"Skipping empty slice {unit}", flush=True)
                continue
            cmd.extend(["-run", build_exact_run_regex(slice_tests)])
            label = f"{package}#{slice_idx + 1}/{slice_total} ({len(slice_tests)} tests)"
        cmd.append(package)
        started = time.monotonic()
        print(f"Testing {label}", flush=True)
        subprocess.run(cmd, check=True, env=env)
        print(f"Package timing: {unit} {time.monotonic() - started:.3f}s", flush=True)


if __name__ == "__main__":
    main()
