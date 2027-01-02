"""Home Assistant's host-network K3s access path needs an explicit route."""

# ruff: noqa: PT009, PT027

import unittest
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[2]
STACK = ROOT / "docker" / "automation" / "homeassistant"


class HomeAssistantKubernetesAccessTests(unittest.TestCase):
    def test_host_network_route_preserves_compose_access_policy(self):
        compose = yaml.safe_load((STACK / "homeassistant.yaml").read_text())
        service = compose["services"]["homeassistant"]
        self.assertEqual(service["network_mode"], "${HOMEASSISTANT_NETWORK_MODE:-host}")
        self.assertEqual(
            service["labels"]["traefik.http.routers.homeassistant.rule"],
            "Host(`ha.${MYDOMAIN}`)",
        )
        self.assertEqual(
            service["labels"]["traefik.http.routers.homeassistant.middlewares"],
            "localaccess@file",
        )
        self.assertTrue(service["x-kubernetes"]["hostNetwork"])
        self.assertTrue(service["x-kubernetes"]["disableTraefik"])

        documents = list(yaml.safe_load_all((STACK / "kubernetes-host-route.yaml").read_text()))
        service_doc = next(item for item in documents if item["kind"] == "Service")
        route_doc = next(item for item in documents if item["kind"] == "IngressRoute")
        self.assertEqual(service_doc["spec"]["ports"][0]["port"], 8123)
        route = route_doc["spec"]["routes"][0]
        self.assertEqual(route["match"], "Host(`ha.example.invalid`)")
        self.assertEqual(route["middlewares"], [{"name": "localaccess@file"}])
        self.assertEqual(route["services"], [{"name": "homeassistant-host-route", "port": 8123, "scheme": "http"}])


if __name__ == "__main__":
    unittest.main()
