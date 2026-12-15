"""Contracts for migrated application file relays."""

# ruff: noqa: PT009 -- unittest test suite

import unittest
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[2]


class EmbeddedRelayPolicyTests(unittest.TestCase):
    def test_webdav_retains_only_the_approved_access_stream(self):
        project = yaml.safe_load((ROOT / "docker/storage/webdav/webdav.yaml").read_text())
        policy = project["services"]["webdav"]["x-kubernetes"]["applicationLogging"]
        self.assertEqual(
            policy,
            {
                "relayRunAsRoot": True,
                "files": [{"name": "access", "mount": "/var/log/nginx", "dedicated": True, "include": "access.log"}],
            },
        )

    def test_stirling_retains_the_disabled_relay_receipt(self):
        project = yaml.safe_load((ROOT / "docker/tools/stirling-pdf/stirling-pdf.yaml").read_text())
        policy = project["services"]["stirling-pdf"]["x-kubernetes"]["applicationLogging"]
        self.assertEqual(policy, {"relayDisabled": True})
