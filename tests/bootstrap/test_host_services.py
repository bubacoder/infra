"""Host/native application routes remain explicit and do not bypass authentication."""

# ruff: noqa: PT009, PT027

import unittest
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[2]


class HostServiceTests(unittest.TestCase):
    def setUp(self):
        documents = list(yaml.safe_load_all((ROOT / "kubernetes/host-services/host-services.yaml").read_text()))
        self.objects = {(doc["kind"], doc["metadata"]["name"]): doc for doc in documents}

    def test_external_services_have_no_selector_and_explicit_endpoints(self):
        for name, address, port in (("kopia-b2", "10.42.0.11", 9080), ("hermes", "192.168.1.12", 9119)):
            service = self.objects["Service", name]
            self.assertNotIn("selector", service["spec"])
            endpoint = self.objects["EndpointSlice", name]
            self.assertEqual(endpoint["endpoints"][0]["addresses"], [address])
            self.assertEqual(endpoint["ports"][0]["port"], port)

    def test_routes_keep_their_authentication_boundaries(self):
        kopia = self.objects["IngressRoute", "kopia-b2"]["spec"]["routes"][0]
        hermes = self.objects["IngressRoute", "hermes"]["spec"]["routes"][0]
        self.assertEqual(kopia["match"], "Host(`kopia-b2.example.invalid`)")
        self.assertEqual(kopia["middlewares"], [{"name": "localaccess-authentik@file"}])
        self.assertEqual(hermes["match"], "Host(`hermes.example.invalid`)")
        self.assertEqual(hermes["middlewares"], [{"name": "localaccess@file"}])

    def test_kopia_host_publication_is_loopback_only(self):
        compose = yaml.safe_load((ROOT / "docker/core/kopia/kopia.yaml").read_text())
        self.assertEqual(compose["services"]["kopia-b2"]["ports"], ["127.0.0.1:9080:80"])


if __name__ == "__main__":
    unittest.main()
