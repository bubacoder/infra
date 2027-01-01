"""Offline contract checks for the shared Docker API proxy."""

# ruff: noqa: PT009 -- unittest assertions remain active under optimized Python

import unittest
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[2]


class DockerSocketProxyTest(unittest.TestCase):
    def test_independent_proxy_and_consumers(self):
        proxy = yaml.safe_load((ROOT / "docker/core/docker-socket-proxy/docker-socket-proxy.yaml").read_text())
        service = proxy["services"]["docker-socket-proxy"]
        self.assertEqual(proxy["name"], "docker-socket-proxy")
        self.assertEqual(service["container_name"], "docker-socket-proxy")
        self.assertEqual(set(service["environment"]), {"CONTAINERS=1", "INFO=1", "SERVICES=1", "TASKS=1", "POST=0"})
        self.assertEqual(service["volumes"], ["/var/run/docker.sock:/var/run/docker.sock:ro"])
        self.assertNotIn("ports", service)
        self.assertEqual(service["networks"], ["proxy"])
        homepage = yaml.safe_load((ROOT / "docker/core/homepage/homepage.yaml").read_text())
        self.assertEqual(set(homepage["services"]), {"homepage"})
        self.assertNotIn("depends_on", homepage["services"]["homepage"])
        integration = yaml.safe_load((ROOT / "docker/core/homepage/config/docker.yaml").read_text())
        self.assertTrue(any(item.get("host") == "docker-socket-proxy" and item.get("port") == 2375 for item in integration.values()))
        acquisitions = list(yaml.safe_load_all((ROOT / "docker/core/crowdsec/config/acquis.yaml").read_text()))
        # K3s production uses file/CRI acquisition. The proxy remains only for
        # optional Compose Homepage discovery.
        self.assertEqual(
            [item["docker_host"] for item in acquisitions if isinstance(item, dict) and "docker_host" in item],
            [],
        )

    def test_examples_start_proxy_before_consumers(self):
        for name in ["local-core/services.yaml", "docker-host/services.yaml"]:
            with self.subTest(name=name):
                data = yaml.safe_load((ROOT / "config-example/profiles" / name).read_text())
                names = [next(iter(item)) for item in data["services"]]
                self.assertLess(names.index("core/docker-socket-proxy"), names.index("core/homepage"))
                if "core/crowdsec" in names:
                    self.assertLess(names.index("core/docker-socket-proxy"), names.index("core/crowdsec"))


if __name__ == "__main__":
    unittest.main()
