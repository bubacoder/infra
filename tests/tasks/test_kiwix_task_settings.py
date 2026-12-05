"""Offline tests for Kiwix task settings and download arguments."""

# ruff: noqa: PT009, S603 -- unittest assertions and fixture-only subprocesses
import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[2]


@unittest.skipUnless(shutil.which("task"), "Task is not installed")
class KiwixTaskTests(unittest.TestCase):
    def test_requires_manifest_settings(self):
        executable = shutil.which("task")
        for manifest in (True, False):
            with self.subTest(manifest=manifest), tempfile.TemporaryDirectory() as temporary:
                root = Path(temporary)
                (root / "scripts").mkdir()
                (root / "config/profiles/localhost").mkdir(parents=True)
                destination = root / "kiwix storage"
                destination.mkdir()
                task = yaml.safe_load((ROOT / "Taskfile.yaml").read_text())["tasks"]["get-offline-data-kiwix"]
                (root / "Taskfile.yaml").write_text(yaml.safe_dump({"version": "3", "tasks": {"get-offline-data-kiwix": task}}))
                helper = root / "scripts/get-offline-data-kiwix.sh"
                shutil.copyfile(ROOT / "scripts/get-offline-data-kiwix.sh", helper)
                helper.chmod(0o755)
                downloader = root / "scripts/get-offline-data-file.sh"
                downloader.write_text('#!/bin/sh\nprintf "%s\\n" "$1" >> "$MARKER"\n')
                downloader.chmod(0o755)
                launcher = root / "scripts/labctl"
                launcher.write_text(
                    '#!/bin/sh\n[ -f config/profiles/localhost/services.yaml ] || { echo "missing services.yaml" >&2; exit 1; }\nwhile [ "$1" != "--" ]; do shift; done\nshift\nexport STORAGE_KIWIX="$TEST_KIWIX"\nexec "$@"\n'
                )
                launcher.chmod(0o755)
                if manifest:
                    (root / "config/profiles/localhost/services.yaml").write_text("services: []\n")
                else:
                    (root / "config/profiles/.env").write_text(f'STORAGE_KIWIX="{destination}"\n')
                    (root / "config/profiles/localhost/.env").write_text("")
                marker = root / "result"
                env = dict(os.environ, TEST_KIWIX=str(destination), MARKER=str(marker))
                env.pop("STORAGE_KIWIX", None)
                result = subprocess.run(
                    [executable, "--taskfile", "Taskfile.yaml", "get-offline-data-kiwix"],
                    cwd=root,
                    env=env,
                    capture_output=True,
                    text=True,
                    check=False,
                )
                if manifest:
                    self.assertEqual(result.returncode, 0, result.stderr)
                    self.assertEqual(marker.read_text().splitlines(), [str(destination)] * 5 + [str(destination / "app")] * 2)
                else:
                    self.assertNotEqual(result.returncode, 0)
                    self.assertIn("missing services.yaml", result.stderr)
                    self.assertFalse(marker.exists())
