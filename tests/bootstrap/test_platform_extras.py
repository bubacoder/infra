"""Offline checks for the idempotent platform-extras apply path."""

# ruff: noqa: PT009 -- unittest assertions

import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]


class PlatformExtrasTests(unittest.TestCase):
    def test_playbook_covers_private_routes_and_host_seeds(self):
        text = (ROOT / "ansible/playbooks/k3s-platform-extras.yaml").read_text()
        self.assertIn("k3s_platform_extras_acknowledged", text)
        self.assertIn("config/kubernetes/host-services/host-services.yaml", text)
        self.assertIn("config/kubernetes/homeassistant-host-route.yaml", text)
        self.assertIn("docker/security/frigate/kubernetes-config/config.yml", text)
        self.assertIn("docker/infra/ddclient/config/ddclient.conf", text)
