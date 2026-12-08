"""Verify PostgreSQL's password is mounted rather than interpolated."""

# ruff: noqa: PT009 -- unittest assertions remain active with optimized Python
import unittest
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[2]


class PostgreSQLSecretTests(unittest.TestCase):
    def test_password_uses_file_secret(self):
        project = yaml.safe_load((ROOT / "docker/database/postgresql/postgresql.yaml").read_text())
        service = project["services"]["postgresql"]
        self.assertNotIn("POSTGRES_PASSWORD", service["environment"])
        self.assertEqual(service["environment"]["POSTGRES_PASSWORD_FILE"], "/run/secrets/postgresql-password")
        self.assertIn("postgresql-password", service["secrets"])
        self.assertIn("POSTGRES_PASSWORD_PATH", project["secrets"]["postgresql-password"]["file"])

    def test_example_profile_declares_matching_secret(self):
        profile = yaml.safe_load((ROOT / "config-example/profiles/docker-host/services.yaml").read_text())
        stack = next(entry["database/postgresql"] for entry in profile["services"] if "database/postgresql" in entry)
        self.assertEqual(stack["secrets"]["POSTGRES_PASSWORD_PATH"]["composeSecret"], "postgresql-password")
