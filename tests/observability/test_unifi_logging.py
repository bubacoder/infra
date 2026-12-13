"""Offline contract checks for the draft UniFi logging policy."""

# ruff: noqa: PT009 -- unittest test suite

import unittest
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[2]
STACK = ROOT / "docker/infra/unifi-network-application"


class UnifiLoggingTests(unittest.TestCase):
    def test_selects_only_explicit_server_file(self):
        compose = yaml.safe_load((STACK / "unifi-network-application.yaml").read_text())
        service = compose["services"]["unifi-network-application"]["x-konverter"]["applicationLogging"]
        self.assertTrue(service["relayRunAsRoot"])
        self.assertEqual(
            service["files"],
            [{"name": "server", "mount": "/config/logs", "dedicated": True, "include": "server.log"}],
        )

    def test_draft_does_not_change_existing_compose_mounts(self):
        compose = yaml.safe_load((STACK / "unifi-network-application.yaml").read_text())
        volumes = compose["services"]["unifi-network-application"]["volumes"]
        targets = [volume.split(":")[1].rstrip("/") for volume in volumes]
        self.assertIn("/config", targets)
        self.assertNotIn("/config/logs", targets)
