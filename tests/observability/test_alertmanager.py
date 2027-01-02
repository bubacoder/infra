"""Alert delivery rendering for the native observability chart."""

# ruff: noqa: PT009, PT027, S603

import shutil
import subprocess
import unittest
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[2]
CHART = ROOT / "kubernetes/observability"
HELM = shutil.which("helm")


@unittest.skipUnless(HELM, "Helm is required")
class AlertmanagerTests(unittest.TestCase):
    def test_ntfy_relay_script_is_valid_python(self):
        script = (CHART / "files/alertmanager_ntfy.py").read_text()
        compile(script, "alertmanager_ntfy.py", "exec")
        self.assertIn("NTFY_URL_FILE", script)

    def test_alerting_is_opt_in_and_wires_prometheus_to_the_private_receiver(self):
        baseline = subprocess.check_output(
            [HELM, "template", "observability", str(CHART), "--namespace", "observability"],
            text=True,
        )
        self.assertNotIn("alertmanager", baseline)
        rendered = subprocess.check_output(
            [
                HELM,
                "template",
                "observability",
                str(CHART),
                "--namespace",
                "observability",
                "--set",
                "alertmanager.enabled=true",
                "--set",
                "alertmanager.ntfySecret=observability-ntfy",
                "--set",
                "alertmanager.ntfyHost=ntfy.sh",
            ],
            text=True,
        )
        objects = list(yaml.safe_load_all(rendered))
        by_name = {(obj["kind"], obj["metadata"]["name"]): obj for obj in objects}
        deployment = by_name["Deployment", "observability-alertmanager"]
        containers = {container["name"]: container for container in deployment["spec"]["template"]["spec"]["containers"]}
        self.assertEqual(set(containers), {"alertmanager", "ntfy-relay"})
        self.assertEqual(
            containers["ntfy-relay"]["env"],
            [
                {"name": "PYTHONDONTWRITEBYTECODE", "value": "1"},
                {"name": "CLUSTER_NAME", "value": "homelab"},
                {"name": "NTFY_URL_FILE", "value": "/run/secrets/ntfy-webhook-url"},
            ],
        )
        secret = deployment["spec"]["template"]["spec"]["volumes"][-1]["secret"]
        self.assertEqual(secret["secretName"], "observability-ntfy")
        self.assertEqual(secret["defaultMode"], 0o440)
        prometheus = by_name["ConfigMap", "observability-prometheus"]["data"]["prometheus.yaml"]
        config = yaml.safe_load(prometheus)
        self.assertEqual(config["alerting"]["alertmanagers"][0]["static_configs"][0]["targets"], ["observability-alertmanager:9093"])
        self.assertFalse(any(obj["kind"] == "Secret" for obj in objects))
        fqdn = by_name["CiliumNetworkPolicy", "observability-alertmanager-ntfy"]["spec"]["egress"][1]
        self.assertEqual(fqdn["toFQDNs"], [{"matchName": "ntfy.sh"}])
        self.assertEqual(fqdn["toPorts"][0]["ports"], [{"port": "443", "protocol": "TCP"}])
        for container in containers.values():
            self.assertTrue(container["securityContext"]["readOnlyRootFilesystem"])
            self.assertFalse(container["securityContext"]["allowPrivilegeEscalation"])
            self.assertEqual(container["securityContext"]["capabilities"]["drop"], ["ALL"])


if __name__ == "__main__":
    unittest.main()
