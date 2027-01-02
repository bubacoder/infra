"""Keep the Kubernetes logging override aligned with the Docker config."""

# ruff: noqa: PT009 -- unittest test suite

import unittest
from pathlib import Path


class MosquittoConfigTests(unittest.TestCase):
    def test_kubernetes_only_changes_log_destination(self):
        stack = Path(__file__).resolve().parents[2] / "docker/automation/mosquitto"
        docker = (stack / "config/mosquitto.conf").read_text()
        kubernetes = (stack / "kubernetes-config/mosquitto.conf").read_text()
        old = "log_dest file /mosquitto/log/mosquitto.log"
        self.assertEqual(docker.count(old), 1)
        self.assertEqual(kubernetes, docker.replace(old, "log_dest stdout"))
