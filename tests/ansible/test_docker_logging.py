"""Exercise Docker logging role tasks against temporary files only."""

# ruff: noqa: PT009, S603

import json
import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[2]
ROLE = ROOT / "ansible/roles/debian_docker_host"
TEST_TEMP_ROOT = Path("/tmp/opencode")  # noqa: S108 -- approved harness directory


@unittest.skipUnless(shutil.which("ansible-playbook") and Path("/usr/bin/dockerd").exists(), "Ansible and dockerd are required")
class DockerLoggingTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory(dir=TEST_TEMP_ROOT if TEST_TEMP_ROOT.is_dir() else None)
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name)
        self.daemon = self.root / "docker/daemon.json"
        tasks = yaml.safe_load((ROLE / "tasks/30-docker-logging.yaml").read_text())
        for task in tasks:
            for name in ("ansible.builtin.stat", "ansible.builtin.slurp", "ansible.builtin.file", "ansible.builtin.template"):
                if name in task:
                    params = task[name]
                    for field in ("path", "src", "dest"):
                        if field in params and params[field] in ("/etc/docker", "/etc/docker/daemon.json"):
                            params[field] = str(self.root / params[field].removeprefix("/etc/"))
                    if name in ("ansible.builtin.file", "ansible.builtin.template"):
                        params.pop("owner", None)
                        params.pop("group", None)
                    if name == "ansible.builtin.template":
                        params["src"] = str(ROLE / "templates/daemon.json.j2")
        play = [
            {
                "hosts": "all",
                "gather_facts": False,
                "vars": {"debian_docker_host_log_max_size": "10m", "debian_docker_host_log_max_file": "3"},
                "tasks": tasks,
                "handlers": [{"name": "Restart Docker", "ansible.builtin.debug": {"msg": "mock restart"}}],
            }
        ]
        self.playbook = self.root / "playbook.yaml"
        self.playbook.write_text(yaml.safe_dump(play, sort_keys=False))

    def run_play(self, expect_success=True):
        result = subprocess.run(
            [shutil.which("ansible-playbook"), "-i", "localhost,", "-c", "local", str(self.playbook)],
            cwd=self.root,
            env={**os.environ, "ANSIBLE_NOCOLOR": "1"},
            capture_output=True,
            text=True,
            timeout=60,
            check=False,
        )
        self.assertEqual(result.returncode == 0, expect_success, result.stdout + result.stderr)
        return result.stdout

    def test_create_and_idempotence(self):
        self.run_play()
        self.assertEqual(json.loads(self.daemon.read_text()), {"log-driver": "json-file", "log-opts": {"max-size": "10m", "max-file": "3"}})
        self.assertIn("changed=0", self.run_play())

    def test_existing_settings_preserved(self):
        self.daemon.parent.mkdir()
        self.daemon.write_text(json.dumps({"debug": True, "log-opts": {"max-size": "1m", "labels": "app"}}))
        self.run_play()
        self.assertEqual(
            json.loads(self.daemon.read_text()),
            {"debug": True, "log-driver": "json-file", "log-opts": {"max-size": "10m", "max-file": "3", "labels": "app"}},
        )

    def test_non_json_driver_is_not_overwritten(self):
        self.daemon.parent.mkdir()
        original = '{"log-driver":"local"}'
        self.daemon.write_text(original)
        self.run_play(expect_success=False)
        self.assertEqual(self.daemon.read_text(), original)

    def test_invalid_json_is_not_overwritten(self):
        self.daemon.parent.mkdir()
        self.daemon.write_text("{invalid")
        self.run_play(expect_success=False)
        self.assertEqual(self.daemon.read_text(), "{invalid")

    def test_pinned_nas_opts_out(self):
        inventory = yaml.safe_load((ROOT / "ansible/inventory/inventory.yaml").read_text())
        nas = inventory["debian"]["hosts"]["nas"]
        self.assertFalse(nas["debian_docker_host_manage_log_rotation"])
        self.assertTrue(nas["debian_docker_host_hold_docker_packages"])
