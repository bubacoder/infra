"""Offline tests for the Obsidian vault task's settings handoff."""

# ruff: noqa: PT009, S603 -- unittest assertions and fixture-only subprocesses
import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]


@unittest.skipUnless(shutil.which("task"), "Task is not installed")
class ObsidianTaskTests(unittest.TestCase):
    def test_requires_manifest_settings(self):
        executable = shutil.which("task")
        for manifest in (True, False):
            with self.subTest(manifest=manifest), tempfile.TemporaryDirectory() as temporary:
                root = Path(temporary)
                (root / "scripts").mkdir()
                (root / "bin").mkdir()
                (root / "config/profiles/localhost").mkdir(parents=True)
                (root / "vault/child").mkdir(parents=True)
                shutil.copyfile(ROOT / "docker/Taskfile.obsidian.yaml", root / "Taskfile.yaml")
                fake_task = root / "bin/task"
                fake_task.write_text('#!/bin/sh\n[ "$1" = improve ] && pwd > "$MARKER"\n')
                fake_task.chmod(0o755)
                launcher = root / "scripts/labctl"
                launcher.write_text(
                    '#!/bin/sh\n[ -f config/profiles/localhost/services.yaml ] || { echo "missing services.yaml" >&2; exit 1; }\nwhile [ "$1" != "--" ]; do shift; done\nshift\nexport STORAGE_OBSIDIAN="$TEST_VAULT/child"\nexec "$@"\n'
                )
                launcher.chmod(0o755)
                if manifest:
                    (root / "config/profiles/localhost/services.yaml").write_text("services: []\n")
                else:
                    (root / "config/profiles/.env").write_text(f"STORAGE_OBSIDIAN='{root}/vault/child'\n")
                    (root / "config/profiles/localhost/.env").write_text("")
                marker = root / "result"
                env = dict(os.environ, PATH=f"{root / 'bin'}:{os.environ['PATH']}", TEST_VAULT=str(root / "vault"), MARKER=str(marker))
                env.pop("STORAGE_OBSIDIAN", None)
                env.pop("OBSIDIAN_VAULT_NAME", None)
                result = subprocess.run(
                    [executable, "--taskfile", "Taskfile.yaml", "push-vault-repo"], cwd=root, env=env, capture_output=True, text=True, check=False
                )
                if manifest:
                    self.assertEqual(result.returncode, 0, result.stderr)
                    self.assertEqual(Path(marker.read_text().strip()), root / "vault")
                else:
                    self.assertNotEqual(result.returncode, 0)
                    self.assertIn("missing services.yaml", result.stderr)
                    self.assertFalse(marker.exists())
