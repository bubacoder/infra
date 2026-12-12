"""Offline tests for the GitHub task's selective settings handoff."""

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
class GitHubTaskTests(unittest.TestCase):
    def test_selects_shared_token_and_preserves_pipe_input(self):
        executable = shutil.which("task")
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            (root / "scripts").mkdir()
            task = yaml.safe_load((ROOT / "Taskfile.repo.yaml").read_text())["tasks"]["star-github-repos"]
            (root / "Taskfile.yaml").write_text(yaml.safe_dump({"version": "3", "tasks": {"star-github-repos": task}}))
            extract = root / "scripts/github-extract-links.py"
            extract.write_text("#!/bin/sh\nprintf '%s\\n' https://example.invalid/repo https://example.invalid/repo\n")
            extract.chmod(0o755)
            labctl = root / "scripts/labctl"
            labctl.write_text(
                '#!/bin/sh\ncase " $* " in *" --defaults "*) ;; *) exit 2;; esac\nwhile [ "$1" != "--" ]; do shift; done\nshift\nexport GITHUB_API_TOKEN="$TEST_TOKEN"\nexec "$@"\n'
            )
            labctl.chmod(0o755)
            star = root / "scripts/github-star-repo.py"
            star.write_text('#!/bin/sh\n[ "$GITHUB_API_TOKEN" = synthetic ] || exit 3\ncat > "$MARKER"\n')
            star.chmod(0o755)
            marker = root / "result"
            env = dict(os.environ, MARKER=str(marker), TEST_TOKEN="synthetic")  # noqa: S106
            result = subprocess.run(
                [executable, "--taskfile", "Taskfile.yaml", "star-github-repos"], cwd=root, env=env, capture_output=True, text=True, check=False
            )
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertEqual(marker.read_text(), "https://example.invalid/repo\n")
            marker.unlink()
            env["TEST_TOKEN"] = ""
            result = subprocess.run(
                [executable, "--taskfile", "Taskfile.yaml", "star-github-repos"], cwd=root, env=env, capture_output=True, text=True, check=False
            )
            self.assertNotEqual(result.returncode, 0)
            self.assertIn("GITHUB_API_TOKEN is empty", result.stderr)
            self.assertFalse(marker.exists())
