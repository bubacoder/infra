"""Regression checks for the reviewed CPU Frigate profile used by K3s."""

# ruff: noqa: PT009, PT027

import unittest
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[2]
STACK = ROOT / "docker" / "security" / "frigate"


class FrigateKubernetesConfigTests(unittest.TestCase):
    def test_tracked_profile_is_the_reviewed_cpu_camera_profile(self):
        config = yaml.safe_load((STACK / "kubernetes-config/config.yml").read_text())
        self.assertEqual(config["ffmpeg"]["hwaccel_args"], [])
        self.assertTrue(config["cameras"]["reolink_front"]["enabled"])
        self.assertIn("detect", {role for item in config["cameras"]["reolink_front"]["ffmpeg"]["inputs"] for role in item["roles"]})

    def test_kubernetes_projection_keeps_camera_inputs_and_writable_config(self):
        project = yaml.safe_load((STACK / "frigate.yaml").read_text())
        service = project["services"]["frigate"]
        self.assertEqual(
            service["environment"]["FRIGATE_CAMERA_PASSWORD"],
            "${FRIGATE_CAMERA_PASSWORD}",
        )
        config_mounts = [volume for volume in service["volumes"] if isinstance(volume, str) and volume.endswith(":/config/config.yml")]
        self.assertEqual(len(config_mounts), 1)
        self.assertNotIn(":ro", config_mounts[0])
        self.assertNotIn("omitEnvironment", service["x-kubernetes"]["workload"])


if __name__ == "__main__":
    unittest.main()
