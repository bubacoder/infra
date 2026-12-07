"""Tests for manifest-only example regeneration."""

# ruff: noqa: PT009, S603

import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[2]
SCRIPT = ROOT / "scripts/update-example-profile.py"


class UpdateExampleEnvironmentTests(unittest.TestCase):
    def test_kubernetes_profile_omits_private_values_and_paths(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary) / "services.yaml"
            output = Path(temporary) / "example.yaml"
            source.write_text("""\
version: 1
backend: kubernetes
kubernetes:
  kubeconfig: /private/kubeconfig
  context: private-context
  stateDir: /private/state
defaults:
  converterConfig: /private/common.yaml
services:
  - core/authentik:
      state: up
      converterConfig: /private/authentik.yaml
      dependencyPolicy: app-retry
      environment:
        MYDOMAIN: private.example
      secrets:
        AUTHENTIK_SECRET_KEY_PATH:
          file: /private/key
          composeSecret: private-name
      helperSecrets:
        TOKEN:
          file: /private/token
""")
            subprocess.run([sys.executable, str(SCRIPT), str(source), str(output)], check=True)
            text = output.read_text()
            self.assertNotIn("private", text)
            document = yaml.safe_load(text)
            self.assertEqual(document["kubernetes"]["context"], "example")
            settings = document["services"][0]["core/authentik"]
            self.assertEqual(settings["dependencyPolicy"], "app-retry")
            self.assertEqual(settings["secrets"]["AUTHENTIK_SECRET_KEY_PATH"]["composeSecret"], "authentik-secret-key")
            self.assertEqual(settings["helperSecrets"]["TOKEN"]["file"], "secrets/authentik/TOKEN")

    def test_sanitized_manifest_output(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary) / "services.yaml"
            output = Path(temporary) / "example" / "services.yaml"
            source.write_text("""\
# private-host
version: 1
backend: compose
defaults:
  environment:
    PUBLIC_NAME: private-domain
    API_TOKEN: private-token
    TIMEZONE: private-timezone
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
                    "backend": "compose",
                    "version": 1,
                    "defaults": {
                        "environment": {"PUBLIC_NAME": "example-value", "API_TOKEN": "example-value", "TIMEZONE": "Etc/UTC"},
                        "secrets": {"DATABASE_PASSWORD": {"file": "secrets/DATABASE_PASSWORD"}},
                    },
                    "services": [
                        {
                            "core/example": {
                                "state": "up",
                                "environment": {"HOST": "example-value"},
                                "secrets": {"TOKEN": {"file": "secrets/example/TOKEN"}},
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

    def test_invalid_inputs_do_not_overwrite_output(self) -> None:
        cases = [
            "services: []\nunexpected: private-value\n",
            "services:\n  - core/example:\n      unexpected: private-value\n",
            "services:\n  - core/example:\n      secrets:\n        TOKEN:\n          file: /private/path\n          unexpected: private-value\n",
            "version: true\nservices: []\n",
            "backend: private-value\nservices: []\n",
            "backend: kubernetes\nservices:\n  - core/example:\n      retireSecretKeys: {app: [OLD]}\n",
            "services: [\n",
        ]
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary) / "services.yaml"
            output = Path(temporary) / "example.yaml"
            for content in cases:
                with self.subTest(content=content):
                    source.write_text(content)
                    output.write_text("existing\n")
                    result = subprocess.run([sys.executable, str(SCRIPT), str(source), str(output)], capture_output=True, check=False)
                    self.assertNotEqual(result.returncode, 0)
                    self.assertNotIn(b"private", result.stderr)
                    self.assertEqual(output.read_text(), "existing\n")

    def test_refuses_to_replace_input(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary) / "services.yaml"
            original = "services:\n  - core/example:\n      state: up\n"
            source.write_text(original)
            result = subprocess.run([sys.executable, str(SCRIPT), str(source), str(source)], capture_output=True, check=False)
            self.assertNotEqual(result.returncode, 0)
            self.assertEqual(source.read_text(), original)

    def test_task_uses_manifest_not_dotenv(self) -> None:
        task = yaml.safe_load((ROOT / "docker/Taskfile.docker.yaml").read_text())["tasks"]["update-example-profile"]
        self.assertNotIn("dotenv", task)
        commands = "\n".join(task["cmds"])
        self.assertIn("config/profiles/localhost/services.yaml", commands)
        self.assertNotIn("cp config/", commands)
        self.assertNotIn(".env", commands)


if __name__ == "__main__":
    unittest.main()
