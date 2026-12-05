"""Offline tests for the Ollama port-forward settings handoff."""

# ruff: noqa: PT009, S603 -- unittest assertions and fixture-only subprocesses
import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]


@unittest.skipUnless(shutil.which("task"), "Task is not installed")
class OllamaTaskTests(unittest.TestCase):
    def test_requires_manifest_settings(self):
        executable = shutil.which("task")
        for manifest in (True, False):
            with self.subTest(manifest=manifest), tempfile.TemporaryDirectory() as temporary:
                root = Path(temporary)
                (root / "scripts").mkdir()
                (root / "bin").mkdir()
                (root / "config/profiles/localhost").mkdir(parents=True)
                shutil.copyfile(ROOT / "docker/Taskfile.apps.yaml", root / "Taskfile.yaml")
                ssh = root / "bin/ssh"
                ssh.write_text('#!/bin/sh\nprintf "%s\\n" "$@" > "$MARKER"\n')
                ssh.chmod(0o755)
                launcher = root / "scripts/labctl"
                launcher.write_text(
                    '#!/bin/sh\n[ -f config/profiles/localhost/services.yaml ] || { echo "missing services.yaml" >&2; exit 1; }\nwhile [ "$1" != "--" ]; do shift; done\nshift\nexport ADMIN_USER=demo PRIMARY_NODE=host.invalid\nexec "$@"\n'
                )
                launcher.chmod(0o755)
                if manifest:
                    (root / "config/profiles/localhost/services.yaml").write_text("services: []\n")
                else:
                    (root / "config/profiles/.env").write_text("ADMIN_USER=demo\nPRIMARY_NODE=host.invalid\n")
                marker = root / "result"
                env = dict(os.environ, PATH=f"{root / 'bin'}:{os.environ['PATH']}", MARKER=str(marker))
                env.pop("ADMIN_USER", None)
                env.pop("PRIMARY_NODE", None)
                result = subprocess.run(
                    [executable, "--taskfile", "Taskfile.yaml", "ollama-port-forward"], cwd=root, env=env, capture_output=True, text=True, check=False
                )
                if manifest:
                    self.assertEqual(result.returncode, 0, result.stderr)
                    self.assertEqual(
                        marker.read_text().splitlines(),
                        ["-N", "-o", "ExitOnForwardFailure yes", "-R", "*:11444:localhost:11434", "demo@host.invalid"],
                    )
                else:
                    self.assertNotEqual(result.returncode, 0)
                    self.assertIn("missing services.yaml", result.stderr)
                    self.assertFalse(marker.exists())
