"""Opt-in, isolated application logging checks; never use production volumes."""

# ruff: noqa: PT009, PT027, S603 -- unittest convention and fixed Docker argv

import json
import os
import shutil
import subprocess
import tempfile
import unittest
import uuid
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[2]
DOCKER = shutil.which("docker")
IMAGE = "eclipse-mosquitto:2.0.23-openssl@sha256:6a332cc7a8dbe011cbc076180cbb76b37c6f0f55809682ea08e7980ef0112ad9"


@unittest.skipUnless(
    os.environ.get("RUN_APPLICATION_LOGGING_RUNTIME_TESTS") == "1" and DOCKER,
    "opt-in exact-image Docker logging checks",
)
class MosquittoLoggingTests(unittest.TestCase):
    def docker(self, *arguments, check=True):
        return subprocess.run(
            [DOCKER, *arguments],
            capture_output=True,
            text=True,
            timeout=30,
            check=check,
        )

    def check_destination(self, console, generated_config=None):
        owner = "application-logging-" + uuid.uuid4().hex
        compose = yaml.safe_load((ROOT / "docker/automation/mosquitto/mosquitto.yaml").read_text())
        self.assertEqual(compose["services"]["mosquitto"]["image"], IMAGE, "Revalidate the pilot after an image change")
        source = (ROOT / "docker/automation/mosquitto/config/mosquitto.conf").read_text()
        original = "log_dest file /mosquitto/log/mosquitto.log"
        self.assertEqual(source.count(original), 1)
        config = generated_config if generated_config is not None else source.replace(original, "log_dest stdout") if console else source
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory)
            path.chmod(0o755)
            (path / "mosquitto.conf").write_text(config)
            (path / "mosquitto.conf").chmod(0o644)
            container = self.docker(
                "run",
                "-d",
                "--pull=never",
                "--network=none",
                "--read-only",
                "--user=1883:1883",
                "--cap-drop=ALL",
                "--security-opt=no-new-privileges",
                "--label",
                "infra.observability/test-owner=" + owner,
                "--tmpfs",
                "/mosquitto/data:rw,noexec,nosuid,size=8m,uid=1883,gid=1883",
                "--tmpfs",
                "/mosquitto/log:rw,noexec,nosuid,size=8m,uid=1883,gid=1883",
                "-v",
                str(path) + ":/mosquitto/config:ro",
                "--entrypoint=mosquitto",
                IMAGE,
                "-c",
                "/mosquitto/config/mosquitto.conf",
            ).stdout.strip()
            try:
                # A bounded readiness check, not a production connection.
                for _ in range(10):
                    result = self.docker(
                        "exec",
                        container,
                        "mosquitto_pub",
                        "-h",
                        "127.0.0.1",
                        "-i",
                        owner,
                        "-t",
                        "synthetic/coverage",
                        "-m",
                        "synthetic",
                        check=False,
                    )
                    if result.returncode == 0:
                        break
                if result.returncode:
                    diagnostic = self.docker("logs", container, check=False)
                    self.fail("Isolated broker rejected synthetic client: " + result.stderr + diagnostic.stdout + diagnostic.stderr)
                if not console:
                    synthetic_file = self.docker("exec", container, "cat", "/mosquitto/log/mosquitto.log").stdout
                    self.assertIn(owner, synthetic_file)
                else:
                    self.docker("exec", container, "sh", "-c", "test ! -e /mosquitto/log/mosquitto.log")
                # Stop gracefully so all synthetic output has been flushed.
                self.docker("stop", "--time=5", container)
                logs = self.docker("logs", container)
                emitted = logs.stdout + logs.stderr
                if console:
                    self.assertIn(owner, emitted)
                    self.assertIn("disconnected", emitted)
                else:
                    self.assertNotIn(owner, emitted)
            finally:
                state = json.loads(self.docker("inspect", container).stdout)[0]
                if state["Config"]["Labels"].get("infra.observability/test-owner") != owner:
                    raise RuntimeError("Container identity differs; refusing cleanup")
                self.docker("rm", "-f", container)

    def test_existing_file_sink_does_not_emit_client_events_to_console(self):
        self.check_destination(console=False)

    def test_console_override_emits_client_events_without_file_collector(self):
        self.check_destination(console=True)

    @unittest.skipUnless(os.environ.get("KONVERTER_BIN"), "explicit built Konverter binary is required")
    def test_konverter_generated_config_emits_client_events_to_console(self):
        binary = Path(os.environ["KONVERTER_BIN"])
        self.assertTrue(binary.is_absolute() and binary.is_file(), "Supply an absolute built KONVERTER_BIN")
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "config").mkdir()
            source = (ROOT / "docker/automation/mosquitto/config/mosquitto.conf").read_text()
            (root / "config/mosquitto.conf").write_text(source)
            (root / "kubernetes-config").mkdir()
            replacement = (ROOT / "docker/automation/mosquitto/kubernetes-config/mosquitto.conf").read_text()
            (root / "kubernetes-config/mosquitto.conf").write_text(replacement)
            compose = {
                "name": "synthetic-mosquitto",
                "services": {
                    "mosquitto": {
                        "image": IMAGE,
                        "restart": "always",
                        "volumes": ["./config:/mosquitto/config"],
                        "x-kubernetes": {
                            "configFiles": [{"target": "/mosquitto/config/mosquitto.conf", "source": "kubernetes-config/mosquitto.conf"}]
                        },
                    },
                },
            }
            (root / "mosquitto.yaml").write_text(yaml.safe_dump(compose))
            result = subprocess.run(
                [
                    str(binary),
                    "--compose",
                    str(root / "mosquitto.yaml"),
                    "--output",
                    str(root / "generated.yaml"),
                ],
                capture_output=True,
                text=True,
                timeout=30,
                check=False,
            )
            self.assertEqual(result.returncode, 0, result.stderr)
            objects = list(yaml.safe_load_all((root / "generated.yaml").read_text()))
            maps = [o for o in objects if o["kind"] == "ConfigMap"]
            self.assertEqual(len(maps), 1)
            generated = next(value for value in maps[0]["data"].values() if "log_dest stdout" in value)
            self.assertEqual(generated, replacement)
            self.assertEqual((root / "config/mosquitto.conf").read_text(), source)
            self.check_destination(console=True, generated_config=generated)
