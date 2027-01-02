"""Host-level Docker cAdvisor remains a private scrape target, not an app route."""

# ruff: noqa: PT009, PT027

import unittest
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[2]


class CadvisorTests(unittest.TestCase):
    def test_host_agent_listens_only_on_the_reviewed_endpoint(self):
        compose = yaml.safe_load((ROOT / "docker/monitoring/cadvisor/cadvisor.yaml").read_text())
        service = compose["services"]["cadvisor"]
        self.assertEqual(service["network_mode"], "host")
        self.assertIn("--listen_ip=192.168.1.12", service["command"])
        self.assertIn("--port=9338", service["command"])
        self.assertNotIn("ports", service)
        self.assertTrue(service["privileged"])


if __name__ == "__main__":
    unittest.main()
