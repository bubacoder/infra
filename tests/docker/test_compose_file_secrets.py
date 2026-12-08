"""Check file-secret wiring without reading deployment credentials."""

# ruff: noqa: PT009 -- unittest assertions remain active with optimized Python
import unittest
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[2]


class ComposeFileSecretTests(unittest.TestCase):
    def test_file_secret_consumers(self):
        cases = [
            (
                "core/traefik",
                "cloudflare-dns-api-token",
                "CLOUDFLARE_DNS_API_TOKEN_PATH",
                [("traefik", "CLOUDFLARE_DNS_API_TOKEN", "CLOUDFLARE_DNS_API_TOKEN_FILE")],
            ),
            (
                "media/photo/immich",
                "immich-postgres-password",
                "IMMICH_POSTGRES_PASSWORD_PATH",
                [("immich-server", "DB_PASSWORD", "DB_PASSWORD_FILE"), ("database", "POSTGRES_PASSWORD", "POSTGRES_PASSWORD_FILE")],
            ),
            (
                "monitoring/grafana",
                "grafana-authentik-client-secret",
                "GRAFANA_AUTHENTIK_CLIENT_SECRET_PATH",
                [("grafana", "GRAFANA_AUTHENTIK_CLIENT_SECRET_PATH", "GF_AUTH_GENERIC_OAUTH_CLIENT_SECRET__FILE")],
            ),
        ]
        profile = yaml.safe_load((ROOT / "config-example/profiles/docker-host/services.yaml").read_text())
        for stack, secret, path_key, consumers in cases:
            with self.subTest(stack=stack):
                compose = ROOT / "docker" / stack / (stack.rsplit("/", 1)[-1] + ".yaml")
                project = yaml.safe_load(compose.read_text())
                settings = next(entry[stack] for entry in profile["services"] if stack in entry)
                self.assertEqual(settings["secrets"][path_key]["composeSecret"], secret)
                self.assertIn(path_key, project["secrets"][secret]["file"])
                for service, old, file_key in consumers:
                    definition = project["services"][service]
                    self.assertNotIn(old, definition["environment"])
                    self.assertEqual(definition["environment"][file_key], f"/run/secrets/{secret}")
                    self.assertIn(secret, definition["secrets"])
