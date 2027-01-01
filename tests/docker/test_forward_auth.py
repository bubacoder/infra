"""Opt-in loopback-only ForwardAuth drill with a synthetic outpost and backend."""

# ruff: noqa: PT009, S603 -- unittest with fixed Docker commands
import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

import yaml

from scripts.bootstrap.traefik import selected_policy

ROOT = Path(__file__).resolve().parents[2]
TRAEFIK = "traefik@sha256:f4bb143d1135a579b630ed491e17ec50f6f7c9c6a30585ff3d385471d2a86f5a"
PYTHON = "python@sha256:540c7d91f98ff6880174c40e99067bf5941eb54d818a7a5e094d188b196a934d"


@unittest.skipUnless(os.environ.get("RUN_FORWARD_AUTH_DRILL") == "1", "requires cached images and local Docker")
class ForwardAuthDrill(unittest.TestCase):
    def test_only_authorized_request_reaches_backend(self):
        directory = Path(self.enterContext(tempfile.TemporaryDirectory()))
        policy = selected_policy(ROOT, ["localaccess", "localaccess-authentik"], forward_auth=["adminer"])
        dynamic = yaml.safe_load(policy["middlewares.yaml"])
        http = dynamic["http"]
        # Stand in for the CRD provider; no Kubernetes API or published ports.
        http["routers"]["adminer"] = {
            "rule": "Host(`adminer.apps.example.invalid`)",
            "entryPoints": ["websecure"],
            "tls": {},
            "middlewares": ["localaccess-authentik@file"],
            "service": "adminer",
        }
        http["services"]["adminer"] = {"loadBalancer": {"servers": [{"url": "http://127.0.0.1:8080"}]}}
        path = directory / "policy.yaml"
        path.write_text(yaml.safe_dump(dynamic, sort_keys=False))
        docker = [shutil.which("docker"), "--context", "default"]
        run = [*docker, "run", "--rm", "--pull=never"]
        cid = subprocess.check_output(
            [
                *run,
                "-d",
                "--network=none",
                "--add-host=server.core-authentik.svc.cluster.local:127.0.0.1",
                "-e",
                "MYDOMAIN=apps.example.invalid",
                "-e",
                "LOCAL_ACCESS_ADMIN_CIDR=192.0.2.1/32",
                "-v",
                f"{path}:/policy.yaml:ro",
                "--entrypoint=traefik",
                TRAEFIK,
                "--providers.file.filename=/policy.yaml",
                "--entrypoints.websecure.address=:18443",
            ],
            text=True,
        ).strip()
        self.addCleanup(subprocess.run, [*docker, "stop", cid], check=True, stdout=subprocess.DEVNULL)
        probe = Path(__file__).with_name("forward_auth_probe.py").read_text()
        subprocess.run([*run, "-i", "--network=container:" + cid, PYTHON, "python", "-"], input=probe, text=True, check=True, timeout=35)
