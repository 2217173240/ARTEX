import os
import pathlib
import re
import signal
import subprocess
import tempfile
import time
import unittest
import importlib.util

def load(name):
    path = pathlib.Path(__file__).with_name(name + ".py")
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module

backend = load("ci-backend")
changes = load("ci-changes")


class CIHelpersTest(unittest.TestCase):
    def setUp(self):
        parent = os.environ.get("ARTEX_CI_TEST_TMP") or os.environ.get("RUNNER_TEMP")
        if not parent:
            self.skipTest("set ARTEX_CI_TEST_TMP locally or RUNNER_TEMP in CI")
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

    def test_root_guidance_allowlist_preserves_code_and_rename_guards(self):
        for path in ("README.md", "AGENTS.md", "CONTRIBUTING.md"):
            with self.subTest(path=path):
                self.assertTrue(changes.is_docs_only(f"M\0{path}\0".encode()))
                self.assertFalse(changes.is_docs_only(f"M\0{path}\0M\0server/session.go\0".encode()))
                self.assertFalse(changes.is_docs_only(f"R100\0{path}\0server/session.go\0".encode()))
                self.assertFalse(changes.is_docs_only(f"R100\0server/session.go\0{path}\0".encode()))
                self.assertFalse(changes.is_docs_only(f"C100\0server/session.go\0{path}\0".encode()))
        for path in ("agents.md", "CONTRIBUTING.MD", "SECURITY.md", "other.md", "server/AGENTS.md", "docs/example.go", ".github/workflows/quality.yml", "config.json"):
            with self.subTest(path=path):
                self.assertFalse(changes.is_docs_only(f"M\0{path}\0".encode()))
        self.assertFalse(changes.is_docs_only(b""))

    def test_real_git_guidance_only_and_mixed_push(self):
        base = self.git("rev-parse", "HEAD")
        (self.root / "AGENTS.md").write_text("maintenance policy\n")
        (self.root / "CONTRIBUTING.md").write_text("contribution guide\n")
        self.git("add", ".")
        self.git("commit", "-qm", "guidance")
        output = self.root / "guidance-output"
        result = self.run_changes("push", output, GITHUB_EVENT_BEFORE=base, GITHUB_SHA=self.git("rev-parse", "HEAD"))
        self.assertIn('"run_ci":false', result.stdout)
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
    def test_local_pg_script_exports_all_ci_dsn_vars_and_guards(self):
        root = pathlib.Path(__file__).resolve().parents[1]
        quality_yml = (root / ".github/workflows/quality.yml").read_text(encoding="utf-8")
        ci_backend = (root / "scripts/ci-backend.py").read_text(encoding="utf-8")
        local_pg = (root / "scripts/test-pg-local.sh").read_text(encoding="utf-8")
        makefile = (root / "Makefile").read_text(encoding="utf-8")

        import re
        ci_dsns = set(re.findall(r"\bARTEX_[A-Z0-9_]*DSN\b", quality_yml + "\n" + ci_backend))
        self.assertGreaterEqual(len(ci_dsns), 9, f"unexpected CI DSN set: {sorted(ci_dsns)}")
        for var in sorted(ci_dsns):
            self.assertIn(f"export {var}=", local_pg, f"scripts/test-pg-local.sh must export CI var {var}")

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

        q_runner = re.search(r"macos-arm64-runner:\s*(\S+)", quality_yml)
        r_runner = re.search(r"macos-arm64-runner:\s*(\S+)", release_yml)
        self.assertIsNotNone(q_runner, "quality.yml must pin macos-arm64-runner")
        self.assertIsNotNone(r_runner, "release.yml must pin macos-arm64-runner")
        self.assertEqual(q_runner.group(1), r_runner.group(1), "release.yml and quality.yml macos-arm64-runner drifted")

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
        for doc in ("README.md", "AGENTS.md", "CONTRIBUTING.md", "docs/**/*.md"):
            self.assertIn(f"- {doc}", codeql)
            if doc != "docs/**/*.md":
                self.assertTrue(changes.is_docs_only(f"M\0{doc}\0".encode()))
        self.assertTrue(changes.is_docs_only(b"M\0docs/nested/guide.md\0"))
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
        self.assertIn("pull_request_target:", cleanup_yml)
        self.assertIn("types: [closed]", cleanup_yml)
        self.assertIn("actions: write", cleanup_yml)
        self.assertIn("pull-requests: read", cleanup_yml)
        self.assertNotIn("actions/checkout", cleanup_yml)
        self.assertNotIn(
            "cache-mode: none",
            cleanup_yml,
            "cache-cleanup.yml has no cache steps and cache-mode: none triggered startup_failure on closed PRs",
        )


if __name__ == "__main__":
    unittest.main()
