"""Exercise the local initializer only in an isolated temporary directory."""

# ruff: noqa: PT009, S603 -- unittest assertions and trusted local fixture commands

import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[2]
TEST_TEMP_ROOT = Path("/tmp/opencode")  # noqa: S108 -- approved directory for private temporary fixtures


@unittest.skipUnless(shutil.which("task"), "Task is not installed")
class LocalInitTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory(dir=TEST_TEMP_ROOT if TEST_TEMP_ROOT.is_dir() else None)
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        shutil.copy(ROOT / "docker/Taskfile.docker.yaml", self.root / "Taskfile.yaml")
        shutil.copytree(ROOT / "config-example/profiles", self.root / "config-example/profiles")
        self.bin = self.root / "bin"
        self.bin.mkdir()
        hostname = self.bin / "hostname"
        hostname.write_text("#!/bin/sh\nprintf 'fixture-host\\n'\n")
        hostname.chmod(0o700)

    def run_init(self):
        return subprocess.run(
            [shutil.which("task"), "init-local-config"],
            cwd=self.root,
            env={**os.environ, "PATH": f"{self.bin}{os.pathsep}{os.environ['PATH']}"},
            capture_output=True,
            text=True,
            timeout=30,
            check=False,
        )

    def test_creates_flat_profile_without_dotenv_or_credentials(self):
        result = self.run_init()
        self.assertEqual(result.returncode, 0, result.stderr)
        host = self.root / "config/profiles/fixture-host"
        profile = yaml.safe_load((host / "services.yaml").read_text())
        self.assertEqual([next(iter(entry)) for entry in profile["services"]], ["core/docker-socket-proxy", "core/traefik", "core/homepage"])
        secret = profile["services"][1]["core/traefik"]["secrets"]["CLOUDFLARE_DNS_API_TOKEN_PATH"]
        self.assertEqual(secret, {"path": "secrets/cloudflare-dns-api-token", "composeSecret": "cloudflare-dns-api-token"})
        self.assertEqual(list((host / "secrets").iterdir()), [])
        self.assertEqual((host / "secrets").stat().st_mode & 0o777, 0o700)
        schema = self.root / "config/profiles/services-schema.yaml"
        self.assertEqual(schema.read_bytes(), (ROOT / "config-example/profiles/services-schema.yaml").read_bytes())
        self.assertIn("$schema=../services-schema.yaml", (host / "services.yaml").read_text())
        self.assertFalse(list((self.root / "config/profiles").rglob(".env*")))
        if shutil.which("go"):
            result = subprocess.run(
                [shutil.which("go"), "run", "./cmd/labctl", "config", "validate", "--config", str(host / "services.yaml")],
                cwd=ROOT / "tools/labctl",
                capture_output=True,
                text=True,
                timeout=60,
                check=False,
            )
            self.assertEqual(result.returncode, 0, result.stderr)

    def test_existing_files_are_preserved(self):
        host = self.root / "config/profiles/fixture-host"
        host.mkdir(parents=True)
        profile = host / "services.yaml"
        profile.write_text("existing profile\n")
        self.assertNotEqual(self.run_init().returncode, 0)
        self.assertEqual(profile.read_text(), "existing profile\n")

    def test_existing_schema_is_preserved(self):
        schema = self.root / "config/profiles/services-schema.yaml"
        schema.parent.mkdir(parents=True)
        schema.write_text("existing schema\n")
        self.assertEqual(self.run_init().returncode, 0)
        self.assertEqual(schema.read_text(), "existing schema\n")

    def test_existing_secrets_directory_is_preserved(self):
        secrets = self.root / "config/profiles/fixture-host/secrets"
        secrets.mkdir(parents=True)
        token = secrets / "cloudflare-dns-api-token"
        token.write_text("fixture credential")
        self.assertNotEqual(self.run_init().returncode, 0)
        self.assertEqual(token.read_text(), "fixture credential")
        self.assertFalse((secrets.parent / "services.yaml").exists())
