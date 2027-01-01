"""K3s Traefik access logs remain wired into the existing CrowdSec agent."""

# ruff: noqa: PT009, PT027

import unittest
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[2]
STACK = ROOT / "docker/core/crowdsec"


class CrowdsecK3sAcquisitionTests(unittest.TestCase):
    def test_traefik_cri_logs_have_the_parser_labels_and_mount(self):
        documents = list(yaml.safe_load_all((STACK / "config/acquis.yaml").read_text()))
        acquisition = next(item for item in documents if "/var/log/pods/kube-system_traefik-*/*/*.log" in item.get("filenames", []))
        self.assertEqual(acquisition["labels"], {"type": "containerd", "program": "traefik"})
        compose = yaml.safe_load((STACK / "crowdsec.yaml").read_text())
        volumes = compose["services"]["crowdsec"]["volumes"]
        self.assertIn("/var/log/pods:/var/log/pods:ro", volumes)

    def test_traefik_bootstrap_enables_json_access_logs(self):
        source = (ROOT / "scripts/bootstrap/traefik.py").read_text()
        self.assertIn('"logs": {"access": {"enabled": True, "format": "json"}}', source)


if __name__ == "__main__":
    unittest.main()
