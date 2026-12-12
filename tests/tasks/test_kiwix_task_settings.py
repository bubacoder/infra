"""Offline tests for Compose and backing-storage Kubernetes Kiwix tasks."""

# ruff: noqa: PT009, S603 -- unittest assertions and fixture-only subprocesses
import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]


@unittest.skipUnless(shutil.which("task"), "Task is not installed")
class KiwixTaskTests(unittest.TestCase):
    def run_kiwix_task(self, *, profile=None, valid_profile=True):
        executable = shutil.which("task")
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        root = Path(temporary.name)
        (root / "scripts").mkdir()
        (root / "bin").mkdir()
        for name in ("localhost", "kubernetes"):
            profile_dir = root / "config/profiles" / name
            profile_dir.mkdir(parents=True)
            (profile_dir / "services.yaml").write_text("version: 1\nservices: []\n")

        destination = root / "kiwix storage"
        destination.mkdir()
        shutil.copyfile(ROOT / "Taskfile.offline.yaml", root / "Taskfile.yaml")

        for name in ("get-offline-data-kiwix.sh",):
            helper = root / "scripts" / name
            shutil.copyfile(ROOT / "scripts" / name, helper)
            helper.chmod(0o755)

        downloader = root / "scripts/get-offline-data-file.sh"
        downloader.write_text('#!/bin/sh\nprintf "%s\\n" "$1" >> "$DOWNLOADS"\n')
        downloader.chmod(0o755)

        launcher = root / "scripts/labctl"
        launcher.write_text(
            """#!/bin/sh
set -eu
printf '%s\\n' "$*" >> "$CALLS"
if [ "$1" = config ] && [ "$2" = exec ]; then
    [ "$VALID_PROFILE" = true ]
    shift 2
    profile=
    while [ "$#" -gt 0 ] && [ "$1" != -- ]; do
        if [ "$1" = --profile ]; then profile=$2; shift 2; else shift; fi
    done
    [ -f "config/profiles/$profile/services.yaml" ] || { echo "missing services.yaml" >&2; exit 1; }
    shift
    export STORAGE_KIWIX="$TEST_KIWIX"
    exec "$@"
fi
echo "unexpected labctl command" >&2
exit 2
"""
        )
        launcher.chmod(0o755)

        calls = root / "calls"
        downloads = root / "downloads"
        env = dict(
            os.environ,
            PATH=f"{root / 'bin'}:{os.environ['PATH']}",
            CALLS=str(calls),
            DOWNLOADS=str(downloads),
            TEST_KIWIX=str(destination),
            VALID_PROFILE=str(valid_profile).lower(),
        )
        env.pop("STORAGE_KIWIX", None)
        args = [executable, "--taskfile", "Taskfile.yaml", "kiwix"]
        if profile is not None:
            args.append(f"PROFILE={profile}")
        result = subprocess.run(args, cwd=root, env=env, capture_output=True, text=True, check=False, timeout=30)
        return result, calls, downloads, destination

    def test_default_uses_localhost_compose_profile(self):
        result, calls, downloads, destination = self.run_kiwix_task()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn("config exec --profile localhost", calls.read_text())
        self.assertNotIn("config validate", calls.read_text())
        self.assertEqual(downloads.read_text().splitlines(), [str(destination)] * 5 + [str(destination / "app")] * 2)

    def test_kubernetes_profile_uses_writable_backing_storage_on_host(self):
        result, calls, downloads, destination = self.run_kiwix_task(profile="kubernetes")
        self.assertEqual(result.returncode, 0, result.stderr)
        commands = calls.read_text().splitlines()
        self.assertEqual(len(commands), 1)
        self.assertIn("config exec --profile kubernetes", commands[0])
        self.assertEqual(downloads.read_text().splitlines(), [str(destination)] * 5 + [str(destination / "app")] * 2)

    def test_profile_resolution_failure_stops_before_downloads(self):
        result, calls, downloads, _destination = self.run_kiwix_task(profile="kubernetes", valid_profile=False)
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(len(calls.read_text().splitlines()), 1)
        self.assertFalse(downloads.exists())
