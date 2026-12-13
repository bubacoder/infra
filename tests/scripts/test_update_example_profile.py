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
    def test_embedded_logging_selection_is_preserved(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary) / "services.yaml"
            output = Path(temporary) / "example.yaml"
            source.write_text(
                "version: 1\nbackend: kubernetes\ndefaults:\n"
                "  embeddedApplicationLogging: true\nservices:\n"
                "  - core/example:\n      embeddedApplicationLogging: false\n"
            )
            subprocess.run([sys.executable, str(SCRIPT), str(source), str(output)], check=True)
            document = yaml.safe_load(output.read_text())
            self.assertIs(document["defaults"]["embeddedApplicationLogging"], True)
            self.assertIs(document["services"][0]["core/example"]["embeddedApplicationLogging"], False)

    def test_preserves_comments_and_formatting(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary) / "services.yaml"
            output = Path(temporary) / "example.yaml"
            source.write_text(
                "# profile comment\nversion: 1\n\n"
                "defaults:\n  environment:\n"
                '    PUID: "1000" # keep this\n'
                "    TIMEZONE: 'private-zone' # timezone\n"
                "    API_TOKEN: private-token # token\n"
                "services:\n  - core/example: # service\n      state: up\n"
            )
            subprocess.run([sys.executable, str(SCRIPT), str(source), str(output)], check=True)
            self.assertEqual(
                output.read_text(),
                "# profile comment\nversion: 1\n\n"
                "defaults:\n  environment:\n"
                '    PUID: "1000" # keep this\n'
                "    TIMEZONE: 'Etc/UTC' # timezone\n"
                "    API_TOKEN: use-some-very-secure-value-here # token\n"
                "services:\n  - core/example: # service\n      state: up\n",
            )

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
          file: secrets/authentik/key
          composeSecret: authentik-secret-key
        OTHER_PATH:
          path: secrets/authentik/other
          composeSecret: another-secret
      helperSecrets:
        TOKEN:
          file: secrets/authentik/helper-token
""")
            subprocess.run([sys.executable, str(SCRIPT), str(source), str(output)], check=True)
            text = output.read_text()
            self.assertNotIn("private", text)
            document = yaml.safe_load(text)
            self.assertEqual(document["kubernetes"]["context"], "example")
            settings = document["services"][0]["core/authentik"]
            self.assertEqual(settings["dependencyPolicy"], "app-retry")
            self.assertEqual(settings["secrets"]["AUTHENTIK_SECRET_KEY_PATH"]["composeSecret"], "authentik-secret-key")
            self.assertEqual(settings["secrets"]["AUTHENTIK_SECRET_KEY_PATH"]["path"], "secrets/authentik/key")
            self.assertEqual(settings["secrets"]["OTHER_PATH"], {"path": "secrets/authentik/other", "composeSecret": "another-secret"})
            self.assertEqual(settings["helperSecrets"]["TOKEN"]["file"], "secrets/authentik/helper-token")

    def test_sanitized_manifest_output(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary) / "services.yaml"
            output = Path(temporary) / "example" / "services.yaml"
            source.write_text("""\
# example profile
version: 1
backend: compose
defaults:
  environment:
    PUBLIC_NAME: example-public
    API_TOKEN: private-token
    GRAFANA_AUTHENTIK_CLIENT_SECRET_PATH: /run/secrets/grafana
    TIMEZONE: private-timezone
    MYDOMAIN_TLS_SANS: private-domain
    PUID: "1000"
  secrets:
    DATABASE_PASSWORD:
      file: secrets/database/password
services:
  - core/example:
      state: up
      note: example-note
      environment:
        HOST: example-host
      secrets:
        TOKEN:
          file: ./secrets/example/token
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
                        "environment": {
                            "PUBLIC_NAME": "example-public",
                            "API_TOKEN": "use-some-very-secure-value-here",
                            "GRAFANA_AUTHENTIK_CLIENT_SECRET_PATH": "/run/secrets/grafana",
                            "TIMEZONE": "Etc/UTC",
                            "MYDOMAIN_TLS_SANS": "*.${MYDOMAIN}",
                            "PUID": "1000",
                        },
                        "secrets": {"DATABASE_PASSWORD": {"file": "secrets/database/password"}},
                    },
                    "services": [
                        {
                            "core/example": {
                                "state": "up",
                                "note": "example-note",
                                "environment": {"HOST": "example-host"},
                                "secrets": {"TOKEN": {"file": "./secrets/example/token"}},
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
            "services:\n  - core/example:\n      secrets:\n        TOKEN:\n          path: /private/path\n",
            "services:\n  - core/example:\n      secrets:\n        TOKEN:\n          file: one\n          path: two\n          composeSecret: token\n",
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

    def test_refuses_complex_masked_scalar_without_overwriting(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary) / "services.yaml"
            output = Path(temporary) / "example.yaml"
            source.write_text("defaults:\n  environment:\n    API_TOKEN: |\n      private-token\nservices: []\n")
            output.write_text("existing\n")
            result = subprocess.run([sys.executable, str(SCRIPT), str(source), str(output)], capture_output=True, check=False)
            self.assertNotEqual(result.returncode, 0)
            self.assertEqual(output.read_text(), "existing\n")

    def test_refuses_yaml_merge_keys_without_overwriting(self) -> None:
        with tempfile.TemporaryDirectory() as temporary:
            source = Path(temporary) / "services.yaml"
            output = Path(temporary) / "example.yaml"
            source.write_text("defaults:\n  environment:\n    <<: {API_TOKEN: private-token}\nservices: []\n")
            output.write_text("existing\n")
            result = subprocess.run([sys.executable, str(SCRIPT), str(source), str(output)], capture_output=True, check=False)
            self.assertNotEqual(result.returncode, 0)
            self.assertNotIn(b"private-token", result.stderr)
            self.assertEqual(output.read_text(), "existing\n")

    def test_task_uses_manifest_not_dotenv(self) -> None:
        task = yaml.safe_load((ROOT / "docker/Taskfile.apps.yaml").read_text())["tasks"]["update-example-profile"]
        self.assertNotIn("dotenv", task)
        commands = "\n".join(task["cmds"])
        self.assertIn("config/profiles/localhost/services.yaml", commands)
        self.assertIn("config-example/profiles/docker-host/services.yaml", commands)
        self.assertIn("config/profiles/k3s/services.yaml", commands)
        self.assertIn("config-example/profiles/kubernetes/services.yaml", commands)
        self.assertNotIn("cp config/", commands)
        self.assertNotIn(".env", commands)


if __name__ == "__main__":
    unittest.main()
