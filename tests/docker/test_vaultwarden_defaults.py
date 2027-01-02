"""Safety defaults for the public Vaultwarden Compose and Kubernetes inputs."""

# ruff: noqa: PT009, PT027

import unittest
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[2]


class VaultwardenConfigTests(unittest.TestCase):
    def test_open_signup_is_not_the_default_and_domain_is_required(self):
        project = yaml.safe_load((ROOT / "docker/tools/vaultwarden/vaultwarden.yaml").read_text())
        environment = project["services"]["server"]["environment"]
        self.assertEqual(environment["SIGNUPS_ALLOWED"], "${VAULTWARDEN_SIGNUPS_ALLOWED:-false}")
        self.assertIn(":?", environment["DOMAIN"])
        self.assertNotIn("localhost", environment["DOMAIN"])

    def test_public_docker_example_supplies_the_required_domain(self):
        profile = yaml.safe_load((ROOT / "config-example/profiles/docker-host/services.yaml").read_text())
        entry = next(item["tools/vaultwarden"] for item in profile["services"] if "tools/vaultwarden" in item)
        self.assertEqual(entry["environment"]["VAULTWARDEN_SIGNUPS_ALLOWED"], "false")
        self.assertEqual(entry["environment"]["VAULTWARDEN_DOMAIN"], "https://vault.example.com")


if __name__ == "__main__":
    unittest.main()
