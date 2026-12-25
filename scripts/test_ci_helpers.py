import os
import pathlib
import re
import shlex
import shutil
import signal
import subprocess
import sys
import tempfile
import time
import unittest
import importlib.util

def load(name):
    path = pathlib.Path(__file__).with_name(name + ".py")
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    sys.modules[name] = module
    spec.loader.exec_module(module)
    return module

backend = load("ci-backend")
changes = load("ci-changes")
gate_integrity = load("check-gate-integrity")
nocturnal_review = load("nocturnal_review")
audit_receipts = load("audit_receipts")


class CIHelpersTest(unittest.TestCase):
    def setUp(self):
        parent = os.environ.get("ARTEX_CI_TEST_TMP") or os.environ.get("RUNNER_TEMP") or tempfile.gettempdir()
        self.temp = tempfile.TemporaryDirectory(dir=parent)
        self.root = pathlib.Path(self.temp.name)
        subprocess.run(["git", "init", "-q", str(self.root)], check=True)
        self.git("config", "user.email", "ci@example.invalid")
        self.git("config", "user.name", "CI fixture")
        (self.root / "README.md").write_text("base\n")
        self.git("add", ".")
        self.git("commit", "-qm", "base")

    def tearDown(self):
        self.temp.cleanup()

    def git(self, *args):
        return subprocess.run(["git", *args], cwd=self.root, check=True, text=True, stdout=subprocess.PIPE).stdout.strip()

    def run_changes(self, event, output, **values):
        env = os.environ.copy()
        env.update({"GITHUB_EVENT_NAME": event, "GITHUB_OUTPUT": str(output), **values})
        return subprocess.run(["python3", str(pathlib.Path(__file__).with_name("ci-changes.py"))], cwd=self.root, env=env, check=True, text=True, capture_output=True)

    def test_real_git_pr_three_dot_and_github_output(self):
        base = self.git("rev-parse", "HEAD")
        self.git("checkout", "-qb", "base-advance")
        (self.root / "README.md").write_text("advanced\n")
        self.git("add", "README.md")
        self.git("commit", "-qm", "advance base")
        advanced = self.git("rev-parse", "HEAD")
        self.git("checkout", "-qb", "feature", base)
        (self.root / "docs").mkdir()
        (self.root / "docs" / "old.md").write_text("doc\n")
        self.git("add", ".")
        self.git("commit", "-qm", "docs")
        self.git("mv", "docs/old.md", "docs/new.md")
        self.git("commit", "-qm", "rename")
        output = self.root / "github-output"
        result = self.run_changes("pull_request", output, GITHUB_BASE_SHA=advanced, GITHUB_HEAD_SHA=self.git("rev-parse", "HEAD"))
        self.assertIn('"run_ci":false', result.stdout)
        self.assertEqual(output.read_text(), "run_ci=false\n")

        (self.root / "strange name [x].go").write_text("package x\n")
        self.git("add", ".")
        self.git("commit", "-qm", "code")
        output.unlink()
        result = self.run_changes("pull_request", output, GITHUB_BASE_SHA=advanced, GITHUB_HEAD_SHA=self.git("rev-parse", "HEAD"))
        self.assertIn('"run_ci":true', result.stdout)
        self.assertEqual(output.read_text(), "run_ci=true\n")
    def test_path_parser_handles_docs_code_rename_delete_and_unusual_names(self):
        self.assertTrue(changes.is_docs_only(b"M\0docs/guide.md\0"))
        self.assertFalse(changes.is_docs_only(b"M\0src/odd name [x].go\0"))
        self.assertFalse(changes.is_docs_only(b"R100\0docs/old.md\0src/new.go\0"))
        self.assertTrue(changes.is_docs_only(b"D\0docs/removed.md\0"))
        self.assertFalse(changes.is_docs_only(b"A\0docs/example.go\0"))

    def test_partition_is_exact_and_non_overlapping(self):
        items = backend.packages()
        groups = backend.partition(items, 3)
        self.assertEqual(sorted(sum(groups, [])), items)
        self.assertEqual(len(set(sum(groups, []))), len(items))
        self.assertTrue(all(groups))

    def test_backend_package_splitting_is_exact_disjoint_and_balanced(self):
        pkgs = backend.packages()
        timings, default_est = backend.load_timings()
        server_pkg = "github.com/Autumn-27/artex/server"
        units, unit_timings = backend.expand_work_units(pkgs, timings, default_est, {server_pkg: 3})
        groups = backend.partition(units, 5, unit_timings, default_est)
        flat = sum(groups, [])
        self.assertEqual(len(flat), len(pkgs) - 1 + 3)
        self.assertEqual(len(set(flat)), len(flat))
        self.assertTrue(all(groups))
        # All 3 slices of server must land on distinct shards to eliminate the single-shard tail.
        server_shards = [idx for idx, g in enumerate(groups) if any(u.startswith(server_pkg + "#") for u in g)]
        self.assertEqual(len(server_shards), 3)

        all_server_tests = backend.list_package_tests(server_pkg)
        self.assertGreater(len(all_server_tests), 100)
        test_timings, default_test_est = backend.load_test_timings(server_pkg)
        slices = backend.partition_package_tests(all_server_tests, 3, test_timings, default_test_est)
        self.assertEqual(sorted(sum(slices, [])), sorted(all_server_tests))
        self.assertEqual(len(set(sum(slices, []))), len(all_server_tests))
        self.assertTrue(all(slices))
        # The two heaviest server tests must not land in the same slice.
        heavy_slices = {
            idx
            for idx, group in enumerate(slices)
            if "TestSSEAuthorizationLifecycle" in group or "TestChatUpload512MiBBoundary" in group
        }
        self.assertEqual(len(heavy_slices), 2)
        for group in slices:
            pattern = re.compile(backend.build_exact_run_regex(group))
            for name in group:
                self.assertRegex(name, pattern)

    def test_root_guidance_allowlist_preserves_code_and_rename_guards(self):
        for path in ("README.md", "CONTRIBUTING.md"):
            with self.subTest(path=path):
                self.assertTrue(changes.is_docs_only(f"M\0{path}\0".encode()))
                self.assertFalse(changes.is_docs_only(f"M\0{path}\0M\0server/session.go\0".encode()))
                self.assertFalse(changes.is_docs_only(f"R100\0{path}\0server/session.go\0".encode()))
                self.assertFalse(changes.is_docs_only(f"R100\0server/session.go\0{path}\0".encode()))
                self.assertFalse(changes.is_docs_only(f"C100\0server/session.go\0{path}\0".encode()))
        for path in (
            "AGENTS.md",
            "LESSONS.md",
            "docs/code-standards.md",
            "docs/contracts/agent-harness.md",
            "docs/contracts/backend-boundaries.md",
            "docs/contracts/web-ui.md",
            "agents.md",
            "CONTRIBUTING.MD",
            "SECURITY.md",
            "other.md",
            "server/AGENTS.md",
            "docs/example.go",
            ".github/workflows/quality.yml",
            "config.json",
        ):
            with self.subTest(path=path):
                self.assertFalse(changes.is_docs_only(f"M\0{path}\0".encode()))
        self.assertFalse(changes.is_docs_only(b""))

    def test_real_git_guidance_only_and_mixed_push(self):
        base = self.git("rev-parse", "HEAD")
        (self.root / "CONTRIBUTING.md").write_text("contribution guide\n")
        self.git("add", ".")
        self.git("commit", "-qm", "guidance")
        output = self.root / "guidance-output"
        result = self.run_changes("push", output, GITHUB_EVENT_BEFORE=base, GITHUB_SHA=self.git("rev-parse", "HEAD"))
        self.assertIn('"run_ci":false', result.stdout)
        # Modifying AGENTS.md MUST trigger full CI (never docs-only bypass).
        agents_base = self.git("rev-parse", "HEAD")
        (self.root / "AGENTS.md").write_text("agent engineering contract\n")
        self.git("add", ".")
        self.git("commit", "-qm", "update agents policy")
        result = self.run_changes("push", output, GITHUB_EVENT_BEFORE=agents_base, GITHUB_SHA=self.git("rev-parse", "HEAD"))
        self.assertIn('"run_ci":true', result.stdout)
        (self.root / "config.json").write_text("{}\n")
        self.git("add", ".")
        self.git("commit", "-qm", "configuration")
        result = self.run_changes("push", output, GITHUB_EVENT_BEFORE=base, GITHUB_SHA=self.git("rev-parse", "HEAD"))
        self.assertIn('"run_ci":true', result.stdout)

    def test_dispatch_and_missing_sha_fail_open_to_full(self):
        root = pathlib.Path(__file__).resolve().parents[1]
        env = os.environ.copy()
        env.update({"GITHUB_EVENT_NAME": "workflow_dispatch"})
        result = subprocess.run(["python3", "scripts/ci-changes.py"], cwd=root, env=env, check=True, text=True, capture_output=True)
        self.assertIn('"run_ci":true', result.stdout)
        env.update({"GITHUB_EVENT_NAME": "pull_request", "GITHUB_BASE_SHA": "", "GITHUB_HEAD_SHA": ""})
        result = subprocess.run(["python3", "scripts/ci-changes.py"], cwd=root, env=env, check=True, text=True, capture_output=True)
        self.assertIn('"run_ci":true', result.stdout)


class TestStructuralLessonsParity(unittest.TestCase):
    def test_sast_receipt_requires_a_completed_scan(self):
        invalid = (
            "",
            "invalid JSON",
            "{}",
            '{"status":"COMPLETED","scanned_files":1,"findings":null}',
            '{"status":"DEGRADED","scanned_files":1,"findings":[],"budget_exhausted":true}',
            '{"status":"COMPLETED","scanned_files":1,"findings":[],"parse_errors":1}',
        )
        for receipt in invalid:
            with self.subTest(receipt=receipt), self.assertRaises(ValueError):
                audit_receipts.parse_sast_receipt(receipt)
        clean = audit_receipts.parse_sast_receipt('{"status":"COMPLETED","scanned_files":0,"findings":[]}')
        self.assertEqual(clean["scanned_files"], 0)

    def test_browser_receipts_require_measured_viewports_and_count_violated_rules(self):
        def capture(name, **inspection):
            return {"name": name, "status": "PASS", "inspection": inspection}

        clean = {"horizontal_overflow_px": 0, "axe": {"status": "PASS", "violations": []}}
        desktop = capture("desktop", **clean)
        mobile = capture("mobile", **clean)
        self.assertEqual(audit_receipts.ui_capture_metrics([desktop, mobile]), (0, 0))
        incomplete = (
            [desktop],
            [desktop, {"name": "mobile", "status": "BLOCKED"}],
            [desktop, capture("mobile", axe=clean["axe"])],
            [desktop, capture("mobile", horizontal_overflow_px=0, axe={"status": "BLOCKED"})],
            [desktop, capture("mobile", horizontal_overflow_px=0, axe={"status": "UNVERIFIED", "violations": []})],
        )
        for captures in incomplete:
            with self.subTest(captures=captures), self.assertRaises(ValueError):
                audit_receipts.ui_capture_metrics(captures)
        violation = capture("mobile", horizontal_overflow_px=4, axe={"status": "FAIL", "violations": [{"id": "contrast"}]})
        self.assertEqual(audit_receipts.ui_capture_metrics([desktop, violation]), (1, 4))

    def test_local_pg_script_exports_all_ci_dsn_vars_and_guards(self):
        root = pathlib.Path(__file__).resolve().parents[1]
        quality_yml = (root / ".github/workflows/quality.yml").read_text(encoding="utf-8")
        ci_backend = (root / "scripts/ci-backend.py").read_text(encoding="utf-8")
        local_pg = (root / "scripts/test-pg-local.sh").read_text(encoding="utf-8")
        makefile = (root / "Makefile").read_text(encoding="utf-8")

        dsns = {"ARTEX_PG_DSN", "ARTEX_TEST_PG_ADMIN_DSN"}
        for source in (ci_backend, local_pg):
            self.assertEqual(set(re.findall(r"\bARTEX_[A-Z0-9_]*DSN\b", source)), dsns)
        for var in dsns:
            self.assertIn(f"export {var}=", local_pg)
        self.assertIn("export ARTEX_TEST_PG_REQUIRED=1", local_pg)
        self.assertIn('ARTEX_TEST_PG_REQUIRED="1"', ci_backend)
        self.assertIn('ARTEX_TEST_PG_REQUIRED: "1"', quality_yml)
        self.assertIn('ARTEX_TEST_PG_ADMIN_DSN:', quality_yml)
        for rel in gate_integrity.list_repo_files(root):
            if rel.endswith("_test.go") or rel == ".github/workflows/quality.yml":
                path = root / rel
                if path.is_file():
                    self.assertNotRegex(path.read_text(), r"\bARTEX_[A-Z0-9_]+_TEST_[A-Z0-9_]*DSN\b", rel)

        self.assertIn("export ARTEX_CONFIG=/dev/null", local_pg)
        self.assertIn("-p 1", local_pg)
        self.assertIn("ARTEX_CONFIG=/dev/null go test", makefile)

        for target in ("test-web", "typecheck", "test-norma", "test-go", "audit-static", "audit-ui", "audit-sast"):
            self.assertRegex(makefile, rf"(?m)^{re.escape(target)}:")

        release_yml = (root / ".github/workflows/release.yml").read_text(encoding="utf-8")
        self.assertIn("node scripts/audit-static-export.mjs --require-no-mock", release_yml)
        self.assertIn("node scripts/audit-static-export.mjs --require-no-mock", quality_yml)
        self.assertIn("npm run build:static", quality_yml)
        self.assertNotIn("NEXT_PUBLIC_MOCK=0 npm run build:static", makefile)
        next_cfg = (root / "web/next.config.mjs").read_text(encoding="utf-8")
        self.assertIn("NEXT_PUBLIC_MOCK:", next_cfg)

        ui_audit = (root / "scripts/audit-ui-browser.sh").read_text(encoding="utf-8")
        self.assertIn("for scheme in light dark", ui_audit)
        self.assertEqual(ui_audit.count("--color-scheme"), 1, "ui_audit.py overwrites repeated --color-scheme flags")

        sast_audit = (root / "scripts/audit-bugx-sast.sh").read_text(encoding="utf-8")
        self.assertIn("PARTIAL_FALLBACK", sast_audit)
        self.assertIn("--strict-timeouts", sast_audit)

        native_macos_yml = (root / ".github/workflows/native-macos.yml").read_text(encoding="utf-8")
        nm_runner = re.search(r"macos-arm64-runner:\s*(\S+)", native_macos_yml)
        r_runner = re.search(r"macos-arm64-runner:\s*(\S+)", release_yml)
        self.assertIsNotNone(nm_runner, "native-macos.yml must pin macos-arm64-runner")
        self.assertIsNotNone(r_runner, "release.yml must pin macos-arm64-runner")
        self.assertEqual(nm_runner.group(1), r_runner.group(1), "release.yml and native-macos.yml macos-arm64-runner drifted")

        native_yml = (root / ".github/workflows/native-packages.yml").read_text(encoding="utf-8")
        msi_diag = re.search(r"Upload Windows MSI diagnostics[\s\S]*?name:\s*(\S+)", native_yml)
        self.assertIsNotNone(msi_diag, "native-packages.yml must define Upload Windows MSI diagnostics artifact name")
        self.assertTrue(
            msi_diag.group(1).startswith("diag-"),
            f"MSI diagnostics artifact {msi_diag.group(1)!r} must not match release.yml pattern 'pkg-*'",
        )

    def test_audit_shell_scripts_syntax_and_help(self):
        root = pathlib.Path(__file__).resolve().parents[1]
        for rel in ("scripts/test-pg-local.sh", "scripts/audit-ui-browser.sh", "scripts/audit-bugx-sast.sh"):
            script = root / rel
            subprocess.run(["bash", "-n", str(script)], check=True)
            out = subprocess.run(["bash", str(script), "--help"], check=True, text=True, capture_output=True)
            self.assertIn("Usage:", out.stdout)

    def test_start_sh_sigterm_interrupts_crash_backoff(self):
        root = pathlib.Path(__file__).resolve().parents[1]
        sh_script = root / "start.sh"
        subprocess.run(["sh", "-n", str(sh_script)], check=True)
        parent = os.environ.get("ARTEX_CI_TEST_TMP") or os.environ.get("RUNNER_TEMP") or tempfile.gettempdir()
        with tempfile.TemporaryDirectory(dir=parent) as tmp_dir:
            tmp_path = pathlib.Path(tmp_dir)
            copied_sh = tmp_path / "start.sh"
            copied_sh.write_text(sh_script.read_text(encoding="utf-8"), encoding="utf-8")
            copied_sh.chmod(0o755)
            dummy_bin = tmp_path / "artex"
            dummy_bin.write_text("#!/bin/sh\nexit 1\n", encoding="utf-8")
            dummy_bin.chmod(0o755)
            proc = subprocess.Popen(
                ["sh", str(copied_sh)],
                cwd=tmp_dir,
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
            )
            try:
                time.sleep(0.35)
                t0 = time.monotonic()
                proc.send_signal(signal.SIGTERM)
                rc = proc.wait(timeout=1.5)
                elapsed = time.monotonic() - t0
                self.assertEqual(rc, 0, f"start.sh exited with {rc}")
                self.assertLess(elapsed, 1.5, f"SIGTERM took too long during backoff sleep: {elapsed:.2f}s")
            finally:
                if proc.poll() is None:
                    proc.kill()
                    proc.wait()

    def test_skills_supply_chain_and_ops_scripts(self):
        root = pathlib.Path(__file__).resolve().parents[1]
        pw_skill = (root / "skills/playwright-cli/SKILL.md").read_text(encoding="utf-8")
        self.assertNotIn("@playwright/cli@latest", pw_skill)
        self.assertRegex(pw_skill, r"@playwright/cli@\d+\.\d+\.\d+")

        api_recon = (root / "skills/api-recon/SKILL.md").read_text(encoding="utf-8")
        self.assertIn("npm ci --ignore-scripts", api_recon)

        for rel in ("install.sh", "update.sh"):
            text = (root / rel).read_text(encoding="utf-8")
            self.assertIn("mkdir -p server/webui", text, f"{rel} must create server/webui before copying dist")
            self.assertIn("docker-compose", text, f"{rel} must preserve docker-compose fallback")
        reset_text = (root / "reset-password.sh").read_text(encoding="utf-8")
        self.assertIn("docker-compose", reset_text)
        subprocess.run(["bash", "-n", str(root / "install.sh")], check=True)
        subprocess.run(["bash", "-n", str(root / "update.sh")], check=True)
        subprocess.run(["bash", "-n", str(root / "reset-password.sh")], check=True)

    def test_codeql_docs_filter_aligned_with_ci_changes(self):
        root = pathlib.Path(__file__).resolve().parents[1]
        codeql = (root / ".github/workflows/codeql.yml").read_text(encoding="utf-8")
        self.assertNotIn("paths-ignore:", codeql, "use paths: with last-match-wins instead of invalid '!' in paths-ignore")
        self.assertIn("- '**'", codeql)
        for doc in ("README.md", "CONTRIBUTING.md", "docs/**/*.md"):
            self.assertIn(f"- '!{doc}'", codeql)
            if doc != "docs/**/*.md":
                self.assertTrue(changes.is_docs_only(f"M\0{doc}\0".encode()))
        self.assertTrue(changes.is_docs_only(b"M\0docs/nested/guide.md\0"))
        self.assertNotIn("AGENTS.md", codeql, "AGENTS.md must trigger CodeQL and full CI")
        self.assertIn("- docs/code-standards.md", codeql)
        self.assertIn("- docs/contracts/**", codeql)
        self.assertFalse(changes.is_docs_only(b"M\0AGENTS.md\0"))
        self.assertFalse(changes.is_docs_only(b"M\0docs/code-standards.md\0"))
        self.assertFalse(changes.is_docs_only(b"M\0docs/contracts/web-ui.md\0"))
        self.assertNotIn("SECURITY.md", codeql)

    def test_package_timings_covers_all_go_packages(self):
        import json

        timings, default_est = backend.load_timings()
        self.assertGreater(default_est, 0)
        pkgs = backend.packages()
        missing = [p for p in pkgs if p not in timings]
        self.assertEqual(missing, [], f"scripts/package-timings.json missing packages: {missing}")
        for pkg, val in timings.items():
            self.assertGreater(val, 0, f"non-positive timing for {pkg}: {val}")

    def test_dev_sh_syntax_and_non_recursive_trap(self):
        root = pathlib.Path(__file__).resolve().parents[1]
        dev_sh = root / "dev.sh"
        text = dev_sh.read_text(encoding="utf-8")
        subprocess.run(["bash", "-n", str(dev_sh)], check=True)
        self.assertIn("trap '' TERM INT", text)
        self.assertNotIn("wait -n", text, "dev.sh must stay compatible with macOS Bash 3.2")

    def test_cache_cleanup_workflow_invariants(self):
        root = pathlib.Path(__file__).resolve().parents[1]
        cleanup_yml = (root / ".github/workflows/cache-cleanup.yml").read_text(encoding="utf-8")
        self.assertIn("pull_request:", cleanup_yml)
        self.assertIn("types: [closed]", cleanup_yml)
        self.assertIn("branches: [main]", cleanup_yml)
        self.assertIn("actions: write", cleanup_yml)
        self.assertIn("pull-requests: read", cleanup_yml)
        self.assertNotIn("actions/checkout", cleanup_yml)
        self.assertNotIn(
            "pull_request_target:",
            cleanup_yml,
            "GitHub blocks pull_request_target by default on public repos since 2026-12-02 (startup_failure)",
        )
        self.assertNotIn(
            "cache-mode: none",
            cleanup_yml,
            "cache-cleanup.yml has no cache steps and cache-mode: none triggered startup_failure on closed PRs",
        )

    def test_quality_workflow_uses_unified_ubuntu_and_tracks_all_jobs(self):
        root = pathlib.Path(__file__).resolve().parents[1]
        quality_yml = (root / ".github/workflows/quality.yml").read_text(encoding="utf-8")
        self.assertNotIn("runs-on: ubuntu-latest", quality_yml, "pin ubuntu-24.04 so Go toolchain and Linux x64 caches stay unified")
        for job in ("changes", "backend-race", "backend-tools", "backend-soak", "frontend", "frontend-ui", "native", "image", "security"):
            self.assertIn(job, quality_yml)
        self.assertIn("needs: frontend-ui", quality_yml)
        self.assertIn("--shards 5", quality_yml)
        self.assertIn("--split-package github.com/Autumn-27/artex/server=3", quality_yml)

    def test_macos_ci_decoupling_and_release_contract(self):
        root = pathlib.Path(__file__).resolve().parents[1]
        quality_yml = (root / ".github/workflows/quality.yml").read_text(encoding="utf-8")
        native_yml = (root / ".github/workflows/native-packages.yml").read_text(encoding="utf-8")
        release_yml = (root / ".github/workflows/release.yml").read_text(encoding="utf-8")
        macos_path = root / ".github/workflows/native-macos.yml"
        self.assertTrue(macos_path.is_file(), "standalone .github/workflows/native-macos.yml must exist")
        macos_yml = macos_path.read_text(encoding="utf-8")

        def job_block(text: str, name: str) -> str:
            match = re.search(rf"(?ms)^  {re.escape(name)}:\n(.*?)(?=^  [\w-]+:|\Z)", text)
            self.assertIsNotNone(match, f"missing job '{name}'")
            return match.group(1)

        def assert_external_actions_pinned(text: str, label: str) -> None:
            for ref in re.findall(r"(?m)^\s*(?:-\s+)?uses:\s*([^\s#]+)", text):
                if ref.startswith("./"):
                    continue
                self.assertRegex(
                    ref,
                    r"^[^@]+@[0-9a-f]{40}$",
                    f"{label}: external action {ref!r} must be pinned to a 40-char commit SHA",
                )

        # 1. Reusable native-packages.yml inputs and split jobs
        self.assertRegex(native_yml, r"(?ms)include-linux-windows:.*?type:\s*boolean.*?default:\s*true")
        self.assertRegex(native_yml, r"(?ms)include-macos:.*?type:\s*boolean.*?default:\s*true")

        native_job = job_block(native_yml, "native")
        self.assertIn("inputs.include-linux-windows", native_job)
        for leg in (
            "{ os: linux, arch: amd64, runner: ubuntu-24.04, channel: deb }",
            "{ os: linux, arch: arm64, runner: ubuntu-24.04-arm, channel: deb }",
            "{ os: windows, arch: amd64, runner: windows-2022, channel: msi }",
            "{ os: windows, arch: arm64, runner: windows-11-arm, channel: msi }",
        ):
            self.assertIn(leg, native_job)
        self.assertNotIn("os: darwin", native_job)

        cross_job = job_block(native_yml, "darwin-cross-compile")
        self.assertIn("!inputs.include-macos", cross_job)
        self.assertIn("runs-on: ubuntu-24.04", cross_job)
        self.assertIn('CGO_ENABLED: "0"', cross_job)
        self.assertIn("for arch in amd64 arm64", cross_job)
        self.assertIn("GOOS=darwin", cross_job)
        self.assertIn("go build -tags embedui", cross_job)
        self.assertIn("go build -trimpath", cross_job)
        self.assertIn("go test -c -o /dev/null", cross_job)
        for pkg in ("./server", "./evidence", "./agent", "./selfupdate", "./internal/processenv"):
            self.assertIn(pkg, cross_job)
        self.assertIn("go test -tags embedui -c -o /dev/null ./server", cross_job)

        macos_job = job_block(native_yml, "native-macos")
        self.assertIn("inputs.include-macos", macos_job)
        self.assertIn("{ os: darwin, arch: amd64, runner: macos-15-intel, channel: pkg }", macos_job)
        self.assertIn('{ os: darwin, arch: arm64, runner: "${{ inputs.macos-arm64-runner }}", channel: pkg }', macos_job)
        for token in (
            "scripts/package-macos.sh",
            "pkgutil --expand-full",
            "sudo installer -pkg",
            "lipo -archs",
            "scripts/native-smoke.py",
            "name: ${{ inputs.artifact-prefix }}-darwin-${{ matrix.arch }}",
        ):
            self.assertIn(token, macos_job)
        assert_external_actions_pinned(native_yml, "native-packages.yml")

        # 2. PR quality.yml runs Linux/Windows + Darwin dual-arch cross-compile and keeps strict aggregator
        quality_native = job_block(quality_yml, "native")
        self.assertIn("uses: ./.github/workflows/native-packages.yml", quality_native)
        self.assertIn("include-macos: false", quality_native)
        quality_agg = job_block(quality_yml, "quality")
        self.assertIn('NATIVE_RESULT: ${{ needs.native.result }}', quality_agg)
        self.assertIn('"$NATIVE_RESULT"', quality_agg)
        self.assertNotIn("|| true", quality_agg)

        # 3. release.yml mandates real dual-arch macOS .pkg validation
        release_native = job_block(release_yml, "native")
        self.assertIn("uses: ./.github/workflows/native-packages.yml", release_native)
        self.assertIn("include-macos: true", release_native)
        self.assertIn("macos-arm64-runner: macos-15", release_native)
        release_draft = job_block(release_yml, "release-draft")
        self.assertIn("needs: [prepare, binaries, native]", release_draft)

        # 4. Standalone non-blocking native-macos.yml invariants
        self.assertRegex(macos_yml, r"(?m)^name:\s*native-macos\s*$")
        for trigger in ("pull_request:", "push:", "branches: [main]", "schedule:", "cron:", "workflow_dispatch:"):
            self.assertIn(trigger, macos_yml)
        self.assertNotIn("paths-ignore:", macos_yml)
        self.assertNotIn("AGENTS.md", macos_yml)
        for path_entry in ("- '**'", "- '!README.md'", "- '!CONTRIBUTING.md'", "- '!docs/**/*.md'", "- docs/code-standards.md", "- docs/contracts/**"):
            self.assertIn(path_entry, macos_yml)
        self.assertIn("concurrency:", macos_yml)
        self.assertIn("cancel-in-progress: ${{ github.event_name == 'pull_request' }}", macos_yml)
        macos_call = job_block(macos_yml, "native-macos")
        self.assertIn("uses: ./.github/workflows/native-packages.yml", macos_call)
        self.assertIn("include-linux-windows: false", macos_call)
        self.assertIn("include-macos: true", macos_call)
        self.assertIn("macos-arm64-runner: macos-15", macos_call)
        assert_external_actions_pinned(macos_yml, "native-macos.yml")
        self.assertEqual(gate_integrity._check_workflow_ignore_negations(macos_path, root), [])

    def test_makefile_strict_test_go_and_magpie_targets(self):
        root = pathlib.Path(__file__).resolve().parents[1]
        makefile = (root / "Makefile").read_text(encoding="utf-8")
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
            self.assertRegex(makefile, rf"(?m)^{re.escape(target)}:")

        env = os.environ.copy()
        env.pop("ARTEX_PG_DSN", None)
        env.pop("ARTEX_TEST_PG_ADMIN_DSN", None)
        proc = subprocess.run(
            ["make", "test-go"],
            cwd=root,
            env=env,
            text=True,
            capture_output=True,
        )
        self.assertNotEqual(proc.returncode, 0, "make test-go must fail non-zero when no PG DSN is set")
        self.assertIn("make test-go-unit", proc.stderr)

    def test_audit_bugx_sast_fails_on_findings_unless_report_only(self):
        root = pathlib.Path(__file__).resolve().parents[1]
        sast_src = (root / "scripts/audit-bugx-sast.sh").read_text(encoding="utf-8")
        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = pathlib.Path(tmp)
            repo = tmp_path / "repo"
            (repo / "scripts").mkdir(parents=True)
            (repo / "pkg").mkdir()
            sast_copy = repo / "scripts/audit-bugx-sast.sh"
            shutil.copy(root / "scripts/audit_receipts.py", repo / "scripts")
            sast_copy.write_text(sast_src, encoding="utf-8")
            sast_copy.chmod(0o755)
            (repo / "pkg/app.go").write_text("package pkg\n", encoding="utf-8")
            subprocess.run(["git", "init", "-q", str(repo)], check=True)
            subprocess.run(["git", "-C", str(repo), "config", "user.email", "ci@example.invalid"], check=True)
            subprocess.run(["git", "-C", str(repo), "config", "user.name", "CI fixture"], check=True)
            subprocess.run(["git", "-C", str(repo), "add", "."], check=True)
            subprocess.run(["git", "-C", str(repo), "commit", "-qm", "init"], check=True)

            bin_dir = tmp_path / "bin"
            bin_dir.mkdir()
            fake_bugx = bin_dir / "bugx"
            fake_bugx.write_text(
                '#!/usr/bin/env bash\n'
                'if [ "${FAKE_FINDINGS:-1}" = "1" ]; then\n'
                '  echo \'{"scanned_files":1,"status":"OK","findings":[{"id":"F-1","severity":"high"}]}\'\n'
                'else\n'
                '  echo \'{"scanned_files":1,"status":"OK","findings":[]}\'\n'
                'fi\n',
                encoding="utf-8",
            )
            fake_bugx.chmod(0o755)

            env = os.environ.copy()
            env["PATH"] = f"{bin_dir}:{env.get('PATH', '')}"

            # Default strict mode MUST fail non-zero when findings > 0.
            env["FAKE_FINDINGS"] = "1"
            res_strict = subprocess.run([str(sast_copy)], cwd=repo, env=env, text=True, capture_output=True)
            self.assertNotEqual(res_strict.returncode, 0, "audit-bugx-sast.sh must exit non-zero on findings")
            self.assertIn("TOTAL_FINDINGS=", res_strict.stdout)

            # Explicit --report-only allows exiting 0 while still reporting findings.
            res_report = subprocess.run([str(sast_copy), "--report-only"], cwd=repo, env=env, text=True, capture_output=True)
            self.assertEqual(res_report.returncode, 0, res_report.stderr)
            self.assertIn("TOTAL_FINDINGS=", res_report.stdout)

            # Clean scan (0 findings) exits 0 in default strict mode.
            env["FAKE_FINDINGS"] = "0"
            res_clean = subprocess.run([str(sast_copy)], cwd=repo, env=env, text=True, capture_output=True)
            self.assertEqual(res_clean.returncode, 0, res_clean.stderr)
            self.assertIn("TOTAL_FINDINGS=0", res_clean.stdout)

    def test_audit_ui_browser_no_or_true_and_requires_both_tools(self):
        root = pathlib.Path(__file__).resolve().parents[1]
        script = root / "scripts/audit-ui-browser.sh"
        text = script.read_text(encoding="utf-8")
        self.assertNotIn("|| true", text, "audit-ui-browser.sh must not mask exit codes with '|| true'")
        self.assertNotIn("SKIP bugx", text)
        self.assertNotIn("SKIP Lighthouse", text)

        with tempfile.TemporaryDirectory() as tmp:
            tmp_path = pathlib.Path(tmp)
            fake_bin = tmp_path / "fake-tool"
            fake_bin.write_text("#!/usr/bin/env bash\nexit 0\n", encoding="utf-8")
            fake_bin.chmod(0o755)
            fake_py = tmp_path / "ui_audit.py"
            fake_py.write_text("print('ok')\n", encoding="utf-8")

            # Missing bugx ui_audit.py even when CHROME_PATH exists -> must fail non-zero.
            env1 = os.environ.copy()
            env1["BUGX_UI_PYTHON"] = str(tmp_path / "missing-python")
            env1["BUGX_UI_AUDIT"] = str(tmp_path / "missing-ui_audit.py")
            env1["CHROME_PATH"] = str(fake_bin)
            r1 = subprocess.run(["bash", str(script), "--skip-build"], cwd=root, env=env1, text=True, capture_output=True)
            self.assertEqual(r1.returncode, 2, "missing bugx ui_audit.py must fail fast with exit 2")

            # Missing Chrome even when bugx ui_audit.py exists -> must fail non-zero.
            env2 = os.environ.copy()
            env2["BUGX_UI_PYTHON"] = str(fake_bin)
            env2["BUGX_UI_AUDIT"] = str(fake_py)
            env2["CHROME_PATH"] = str(tmp_path / "missing-chrome")
            r2 = subprocess.run(["bash", str(script), "--skip-build"], cwd=root, env=env2, text=True, capture_output=True)
            self.assertEqual(r2.returncode, 2, "missing CHROME_PATH must fail fast with exit 2")

    def test_codeowners_and_workflows_enforce_zero_trust_gates(self):
        root = pathlib.Path(__file__).resolve().parents[1]
        codeowners = (root / ".github/CODEOWNERS").read_text(encoding="utf-8")
        for pattern in gate_integrity.REQUIRED_CODEOWNERS_PATTERNS:
            self.assertIn(pattern, codeowners)

        quality = (root / ".github/workflows/quality.yml").read_text(encoding="utf-8")
        self.assertIn("scripts/check-gate-integrity.py", quality)
        self.assertIn('--diff-base "$GITHUB_BASE_SHA"', quality)
        self.assertIn('--diff-base "$GITHUB_EVENT_BEFORE"', quality)
        self.assertIn("npx --no-install biome check", quality)
        self.assertIn("node scripts/check-dto-contract.mjs", quality)
        self.assertIn("run: make test-race-soak", quality)
        soak = subprocess.check_output(["make", "-n", "test-race-soak"], cwd=root, text=True)
        self.assertIn("go test -race -count=3 ./mcphttp ./selfupdate", soak)
        server = next(shlex.split(line) for line in soak.splitlines() if line.endswith(" ./server"))
        self.assertIn("-race", server)
        self.assertIn("-count=3", server)
        selection = server[server.index("-run") + 1]
        for case in ("TestEngineDeleteBarrierRejectsNewTaskOperations", "TestBeginTaskDeleteSerializesWithLifecycleLock"):
            self.assertRegex(case, selection)
        self.assertRegex(quality, r"working-directory:\s*third_party/go-mitmproxy\s*\n\s*run:\s*go test -race -count=1 \./\.\.\.")

        offline = (root / ".github/workflows/offline-package.yml").read_text(encoding="utf-8")
        self.assertIn("- Dockerfile", offline)
        self.assertIn("- cmd/artex/**", offline)

    def test_ci_helper_job_checks_out_history_for_nocturnal_review(self):
        root = pathlib.Path(__file__).resolve().parents[1]
        quality = (root / ".github/workflows/quality.yml").read_text(encoding="utf-8")
        job = re.search(r"(?ms)^  backend-tools:\n(.*?)(?=^  [\w-]+:|\Z)", quality)
        self.assertIsNotNone(job)
        checkout = re.search(r"(?ms)^      - uses: actions/checkout@[^\n]+\n(.*?)(?=^      - |\Z)", job.group(1))
        self.assertIsNotNone(checkout)
        self.assertRegex(checkout.group(1), r"(?m)^          fetch-depth: 0$")

    def test_worktree_suppression_counts_include_new_nonignored_files(self):
        with tempfile.TemporaryDirectory() as tmp:
            repo = pathlib.Path(tmp)
            subprocess.run(["git", "init", "-q", str(repo)], check=True)
            (repo / ".gitignore").write_text("ignored.go\n", encoding="utf-8")
            subprocess.run(["git", "-C", str(repo), "add", ".gitignore"], check=True)
            for filename in ("pending.go", "ignored.go"):
                (repo / filename).write_text("package example //nolint:stylecheck\n", encoding="utf-8")
            self.assertEqual(gate_integrity.count_suppressions(repo)["nolint"], 1)

    def test_fixture_invariants_identify_offending_files(self):
        with tempfile.TemporaryDirectory() as tmp:
            repo = pathlib.Path(tmp)
            files = {
                "contributor.env": "ARTEX_SAMPLE_" + "TEST_ADMIN_DSN=unused",
                "web/src/lib/nested/component.test.mjs": "import vm from 'node:vm'",
                gate_integrity.PG_FIXTURE: 'package testpg\nfunc broken(t testing.TB) { t.Skip("missing") }',
            }
            for rel, content in files.items():
                path = repo / rel
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_text(content, encoding="utf-8")
            errors = gate_integrity.check_meta_gate_invariants(repo)
            for rel in files:
                self.assertTrue(any(error.startswith(rel + ":") for error in errors), rel)

    def test_gate_integrity_passes_repo_and_blocks_tampering(self):
        root = pathlib.Path(__file__).resolve().parents[1]
        ok, report = gate_integrity.run_checks(root)
        self.assertTrue(ok, f"check-gate-integrity.py failed on repo: {report['errors']}")
        self.assertEqual(report["suppressions"]["py_skip"], 0)
        self.assertEqual(report["suppressions"]["ts_suppress"], 0)
        self.assertLess(gate_integrity.MAX_AGENTS_MD_LINES, 80)

        with tempfile.TemporaryDirectory() as empty:
            errors = gate_integrity.check_meta_gate_invariants(pathlib.Path(empty))
            for required in (".github/workflows/quality.yml", ".github/workflows/codeql.yml", "scripts/test_ci_helpers.py"):
                self.assertIn(f"missing required meta-gate file: {required}", errors)

        # Verify diff-base tamper detection on an isolated git repo fixture.
        with tempfile.TemporaryDirectory() as tmp:
            repo = pathlib.Path(tmp)
            subprocess.run(["git", "init", "-q", str(repo)], check=True)
            subprocess.run(["git", "-C", str(repo), "config", "user.email", "ci@example.invalid"], check=True)
            subprocess.run(["git", "-C", str(repo), "config", "user.name", "CI fixture"], check=True)
            (repo / "server").mkdir()
            (repo / "web/src").mkdir(parents=True)
            (repo / "web/scripts").mkdir(parents=True)
            (repo / "scripts").mkdir()
            (repo / "server/structural_invariants_test.go").write_text(
                "package server\n\nimport \"testing\"\n\nfunc TestOne(t *testing.T) {}\nfunc TestTwo(t *testing.T) {}\n",
                encoding="utf-8",
            )
            (repo / "server/app.go").write_text("package server\nfunc ok() {}\n", encoding="utf-8")
            (repo / "web/src/app.ts").write_text("export const x = 1;\n", encoding="utf-8")
            (repo / "web/scripts/check.mjs").write_text("export const y = 1;\n", encoding="utf-8")
            (repo / "scripts/sample_test.py").write_text("import unittest\n", encoding="utf-8")
            (repo / "scripts/audit-ui-browser.sh").write_text("min_a11y=\"${MIN_LH_A11Y:-100}\"\n", encoding="utf-8")
            (repo / "scripts/check-gate-integrity.py").write_text("MAX_NOLINT = 40\n", encoding="utf-8")
            subprocess.run(["git", "-C", str(repo), "add", "."], check=True)
            subprocess.run(["git", "-C", str(repo), "commit", "-qm", "base"], check=True)
            base_sha = subprocess.check_output(["git", "-C", str(repo), "rev-parse", "HEAD"], text=True).strip()

            # Introduce multiple unapproved gate relaxations (spaced nolint, web/scripts, TS suppress, Python skips).
            (repo / "server/app.go").write_text("package server\n// nolint:errcheck\nfunc ok() {}\n", encoding="utf-8")
            (repo / "server/structural_invariants_test.go").write_text(
                "package server\n\nimport \"testing\"\n\nfunc TestOne(t *testing.T) { t.Skip(\"flaky\") }\n",
                encoding="utf-8",
            )
            (repo / "web/src/app.ts").write_text("// @" + "ts-expect-error\nexport const x = 1;\n", encoding="utf-8")
            (repo / "web/scripts/check.mjs").write_text("// biome-ignore lint: temp\nexport const y = 1;\n", encoding="utf-8")
            (repo / "scripts/sample_test.py").write_text(
                "import unittest\n@" + "unittest.skip('later')\ndef f():\n    raise unittest." + "SkipTest('nope')\n",
                encoding="utf-8",
            )
            (repo / "scripts/audit-ui-browser.sh").write_text("min_a11y=\"${MIN_LH_A11Y:-80}\"\ncmd || true\n", encoding="utf-8")
            (repo / "scripts/check-gate-integrity.py").write_text("MAX_NOLINT = 99\n", encoding="utf-8")
            subprocess.run(["git", "-C", str(repo), "add", "."], check=True)
            subprocess.run(["git", "-C", str(repo), "commit", "-qm", "sneaky gate relaxation"], check=True)

            errs = gate_integrity.check_diff_tampering(repo, base_sha)
            joined = "\n".join(errs)
            self.assertIn("//nolint", joined)
            self.assertIn("t.Skip", joined)
            self.assertIn("biome-ignore", joined)
            self.assertIn("@ts-ignore/@ts-expect-error", joined)
            self.assertIn("Python skip directive", joined)
            self.assertIn("structural invariant test", joined)
            self.assertIn("|| true", joined)
            self.assertIn("MIN_LH_A11Y", joined)
            self.assertIn("MAX_NOLINT", joined)

            # Explicit approval marker in commit log allows justified relaxation.
            subprocess.run(
                ["git", "-C", str(repo), "commit", "--allow-empty", "-qm", "approve\n\nGate-Relaxation-Approved: ticket-123"],
                check=True,
            )
            self.assertEqual(gate_integrity.check_diff_tampering(repo, base_sha), [])

            # Verify invalid '!' negation inside *-ignore workflow blocks is rejected.
            wf_dir = repo / ".github/workflows"
            wf_dir.mkdir(parents=True)
            bad_wf = wf_dir / "bad.yml"
            bad_wf.write_text(
                "on:\n  pull_request:\n    paths-ignore:\n      - 'docs/**/*.md'\n      - '!docs/contracts/**'\n",
                encoding="utf-8",
            )
            wf_errs = gate_integrity._check_workflow_ignore_negations(bad_wf, repo)
            self.assertEqual(len(wf_errs), 1)
            self.assertIn("paths-ignore", wf_errs[0])

    def test_nocturnal_review_real_repo_and_synthetic_fixture(self):
        root = pathlib.Path(__file__).resolve().parents[1]
        report = nocturnal_review.analyze(root, since_commits=50, min_dates=3)
        self.assertGreaterEqual(report["lessons_total"], 10)
        self.assertIsInstance(report["promotion_candidates"], list)
        self.assertGreaterEqual(len(report["ablation_gc_candidates"]), 1)
        self.assertGreaterEqual(len(report["rework_clusters"]), 1)
        md = nocturnal_review.render_markdown(report)
        self.assertIn("ARTEX Nocturnal Review Report", md)

        # Synthetic fixture testing 3-date clustering, PROSE promotion, ABLATED GC, and decisions.tsv.
        with tempfile.TemporaryDirectory() as tmp:
            repo = pathlib.Path(tmp)
            subprocess.run(["git", "init", "-q", str(repo)], check=True)
            subprocess.run(["git", "-C", str(repo), "config", "user.email", "ci@example.invalid"], check=True)
            subprocess.run(["git", "-C", str(repo), "config", "user.name", "CI fixture"], check=True)
            (repo / "mcphttp").mkdir()
            (repo / "mcphttp/client_test.go").write_text("package mcphttp\n", encoding="utf-8")
            (repo / "LESSONS.md").write_text(
                "### [L-001] Recurring MCP bug\n"
                "- **Status**: `PROSE`\n"
                "- **Seen**: 3× (2026-12-01, 2026-12-03, 2026-12-05)\n"
                "- **Incidents**: `aaaaaaa`\n"
                "- **Paired Eval / Fixture**: `mcphttp/client_test.go`\n"
                "- **Ablation Trigger**: Once guarded in AST.\n\n"
                "### [L-002] Old ablated rule\n"
                "- **Status**: `ABLATED`\n"
                "- **Seen**: 4× (2026-11-01, 2026-11-02, 2026-11-03, 2026-11-04)\n"
                "- **Incidents**: `bbbbbbb`\n"
                "- **Paired Eval / Fixture**: `mcphttp/client_test.go`\n"
                "- **Ablation Trigger**: Already removed.\n\n"
                "### [L-003] Repeated on one day\n"
                "- **Status**: `PROSE`\n"
                "- **Seen**: 5× (2026-12-01, 2026-12-01)\n\n"
                "### [L-004] Incomplete fixture set\n"
                "- **Status**: `PROMOTED`\n"
                "- **Paired Eval / Fixture**: `mcphttp/client_test.go`, `mcphttp/other_test.go`\n\n"
                "### [L-005] Complete fixture set\n"
                "- **Status**: `PROMOTED`\n"
                "- **Paired Eval / Fixture**: `mcphttp/client_test.go`\n",
                encoding="utf-8",
            )
            for idx, day in enumerate(("2026-12-01", "2026-12-03", "2026-12-05"), start=1):
                (repo / "mcphttp/client.go").write_text(f"package mcphttp // v{idx}\n", encoding="utf-8")
                subprocess.run(["git", "-C", str(repo), "add", "."], check=True)
                env = os.environ.copy()
                env["GIT_AUTHOR_DATE"] = f"{day}T10:00:00Z"
                env["GIT_COMMITTER_DATE"] = f"{day}T10:00:00Z"
                subprocess.run(["git", "-C", str(repo), "commit", "-qm", f"fix(mcp): fix issue {idx}"], env=env, check=True)

            decisions = repo / "decisions.tsv"
            decisions.write_text(
                "date\tscope\tdecision\trationale\n"
                "2026-12-01\tmcp\tFIX\tconfirmed race\n"
                "2026-12-03\tmcp\tDEFER\ttracked separately\n",
                encoding="utf-8",
            )
            syn = nocturnal_review.analyze(repo, since_commits=10, min_dates=3, decisions_tsv=decisions)
            cluster_names = [c["cluster"] for c in syn["rework_clusters"]]
            self.assertIn("scope:mcp", cluster_names)
            self.assertIn("path:mcphttp", cluster_names)
            with self.subTest("promotion requires three distinct dates"):
                self.assertEqual([p["lesson_id"] for p in syn["promotion_candidates"]], ["L-001"])
            with self.subTest("ablation review requires all cited fixtures"):
                self.assertEqual([a["lesson_id"] for a in syn["ablation_gc_candidates"]], ["L-002", "L-005"])
            self.assertTrue(syn["decisions_summary"]["loaded"])
            self.assertEqual(syn["decisions_summary"]["by_decision"], {"DEFER": 1, "FIX": 1})


if __name__ == "__main__":
    unittest.main()
