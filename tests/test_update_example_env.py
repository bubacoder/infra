"""Tests for manifest-only example regeneration."""

# ruff: noqa: PT009, S603

import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

import yaml

ROOT = Path(__file__).parent.parent
SCRIPT = ROOT / "scripts/update-example-env.py"


class UpdateExampleEnvironmentTests(unittest.TestCase):
    def test_sanitized_manifest_output(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary) / "services.yaml"
            output = Path(temporary) / "example" / "services.yaml"
            source.write_text("""\
# private-host
version: 1
defaults:
  environment:
    PUBLIC_NAME: private-domain
    API_TOKEN: private-token
  secrets:
    DATABASE_PASSWORD:
      file: /private/path
services:
  - core/example:
      state: up
      note: private-note
      environment:
        HOST: private-host
      secrets:
        TOKEN:
          file: ./private-token
  - core/other:
""")
            subprocess.run([sys.executable, str(SCRIPT), str(source), str(output)], check=True)
            text = output.read_text()
            self.assertNotIn("private", text)
            self.assertEqual(
                yaml.safe_load(text),
                {
                    "version": 1,
                    "defaults": {
                        "environment": {"PUBLIC_NAME": "example-value", "API_TOKEN": "example-value"},
                        "secrets": {"DATABASE_PASSWORD": {"file": "./secrets/example-secret"}},
                    },
                    "services": [
                        {
                            "core/example": {
                                "state": "up",
                                "environment": {"HOST": "example-value"},
                                "secrets": {"TOKEN": {"file": "./secrets/example-secret"}},
                            }
                        },
                        {"core/other": None},
                    ],
                },
            )

    def test_invalid_state_does_not_overwrite_output(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary) / "services.yaml"
            output = Path(temporary) / "example.yaml"
            source.write_text("services:\n  - core/example:\n      state: private-value\n")
            output.write_text("existing\n")
            result = subprocess.run([sys.executable, str(SCRIPT), str(source), str(output)], capture_output=True, check=False)
            self.assertNotEqual(result.returncode, 0)
            self.assertEqual(output.read_text(), "existing\n")

    def test_task_uses_manifest_not_dotenv(self) -> None:
        task = yaml.safe_load((ROOT / "docker/Taskfile.docker.yaml").read_text())["tasks"]["update-example-env"]
        self.assertNotIn("dotenv", task)
        commands = "\n".join(task["cmds"])
        self.assertIn("services.yaml", commands)
        self.assertIn("services-schema.yaml", commands)
        self.assertNotIn(".env", commands)


if __name__ == "__main__":
    unittest.main()
