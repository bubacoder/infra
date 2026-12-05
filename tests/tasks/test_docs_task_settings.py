"""Offline tests for documentation task environment selection."""

# ruff: noqa: PT009, S603 -- unittest assertions and fixture-only subprocesses
import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]


@unittest.skipUnless(shutil.which("task"), "Task is not installed")
class DocsTaskTests(unittest.TestCase):
    def test_build_requires_manifest_settings(self):
        executable = shutil.which("task")
        for manifest in (True, False):
            with self.subTest(manifest=manifest), tempfile.TemporaryDirectory() as temporary:
                root = Path(temporary)
                (root / "scripts").mkdir()
                (root / "bin").mkdir()
                (root / "config/profiles/localhost").mkdir(parents=True)
                shutil.copyfile(ROOT / "docs/web/Taskfile.web.yaml", root / "Taskfile.yaml")
                helper = root / "scripts/docs-site.sh"
                shutil.copyfile(ROOT / "scripts/docs-site.sh", helper)
                helper.chmod(0o755)
                docker = root / "bin/docker"
                docker.write_text('#!/bin/sh\nprintf "%s\\n" "$@" > "$MARKER"\n')
                docker.chmod(0o755)
                launcher = root / "scripts/labctl"
                launcher.write_text(
                    '#!/bin/sh\n[ -f config/profiles/localhost/services.yaml ] || { echo "missing services.yaml" >&2; exit 1; }\nwhile [ "$1" != "--" ]; do shift; done\nshift\nexport MYDOMAIN=example.invalid\nexec "$@"\n'
                )
                launcher.chmod(0o755)
                if manifest:
                    (root / "config/profiles/localhost/services.yaml").write_text("services: []\n")
                else:
                    (root / "config/profiles/.env").write_text("MYDOMAIN=example.invalid\n")
                marker = root / "result"
                env = dict(os.environ, PATH=f"{root / 'bin'}:{os.environ['PATH']}", MARKER=str(marker))
                env.pop("MYDOMAIN", None)
                result = subprocess.run(
                    [executable, "--taskfile", "Taskfile.yaml", "build"], cwd=root, env=env, capture_output=True, text=True, check=False
                )
                if manifest:
                    self.assertEqual(result.returncode, 0, result.stderr)
                    self.assertIn("HUGO_BASEURL=https://docs.example.invalid", marker.read_text().splitlines())
                else:
                    self.assertNotEqual(result.returncode, 0)
                    self.assertIn("missing services.yaml", result.stderr)
                    self.assertFalse(marker.exists())
