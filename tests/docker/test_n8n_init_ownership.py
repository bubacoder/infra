"""Verify the n8n ownership initializer excludes the database directory."""

# ruff: noqa: PT009 -- unittest assertions remain active with optimized Python
import os
import subprocess
import tempfile
import unittest
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[2]


class N8nInitOwnershipTests(unittest.TestCase):
    def test_ownership_command_skips_postgres_tree(self):
        project = yaml.safe_load((ROOT / "docker/automation/n8n/n8n.yaml").read_text())
        command = project["services"]["n8n-init"]["command"][-1]
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            data = root / "data"
            (data / "postgres-data").mkdir(parents=True)
            (data / "postgres-data" / "db").touch()
            (data / "app").touch()
            trace = root / "trace"
            chown = root / "chown"
            chown.write_text('#!/bin/sh\nprintf "%s\\n" "$@" >> "$TRACE"\n')
            chown.chmod(0o700)
            env = dict(os.environ, PATH=f"{root}:{os.environ['PATH']}", TRACE=str(trace))
            result = subprocess.run(  # noqa: S603 -- Exercises the tracked initializer in a temporary directory.
                ["/bin/sh", "-c", command.replace("/home/node/.n8n", str(data))],
                env=env,
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(result.returncode, 0)
            paths = trace.read_text().splitlines()
            self.assertIn(str(data / "app"), paths)
            self.assertNotIn(str(data / "postgres-data"), paths)
            self.assertNotIn(str(data / "postgres-data" / "db"), paths)
