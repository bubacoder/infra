"""Exercise K3s swap preflight assertions using offline Ansible fixtures."""

# ruff: noqa: PT009, PT027 -- unittest assertions

import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

import yaml

ROOT = Path(__file__).resolve().parents[2]
ROLE = ROOT / "ansible/roles/k3s"


@unittest.skipUnless(shutil.which("ansible-playbook"), "Ansible is not installed")
class K3sSwapPreflightTests(unittest.TestCase):
    def run_guard(self, *, version="v1.34.1+k3s1", free=8192, swap=16384, memory=32768, paths=None, service=False):  # noqa: PLR0913
        guards = yaml.safe_load((ROLE / "tasks/swap-preflight.yaml").read_text())
        paths = paths or [
            {"stat": {"exists": True}},
            {"stat": {"exists": True}},
            *[{"stat": {"exists": False}} for _ in range(7)],
        ]
        tasks = [guards[0], {"ansible.builtin.set_fact": {"k3s_swap_paths": {"results": paths}}}, guards[2]]
        variables = {
            "k3s_swap_version": version,
            "k3s_swap_system_reserved_memory": "8Gi",
            "k3s_swap_kube_reserved_memory": "1Gi",
            "k3s_service": {"stat": {"exists": service}},
            "ansible_facts": {"swaptotal_mb": swap, "swapfree_mb": free, "memtotal_mb": memory},
        }
        with tempfile.TemporaryDirectory(dir="/tmp/opencode" if Path("/tmp/opencode").is_dir() else None) as temp:  # noqa: S108
            play = Path(temp) / "guard.yaml"
            play.write_text(yaml.safe_dump([{"hosts": "localhost", "gather_facts": False, "vars": variables, "tasks": tasks}]))
            return subprocess.run(  # noqa: S603 -- generated offline localhost fixture
                [shutil.which("ansible-playbook"), "-i", "localhost,", "-c", "local", str(play)],
                capture_output=True,
                text=True,
                timeout=60,
                check=False,
                env={**os.environ, "ANSIBLE_NOCOLOR": "1"},
            )

    def test_valid_fresh_host_passes(self):
        result = self.run_guard()
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)

    def test_requires_supported_pinned_version_and_safe_capacity(self):
        for options in (
            {"version": "v1.33.9+k3s1"},
            {"version": "stable"},
            {"free": 100},
            {"swap": 0},
            {"memory": 8192},
        ):
            with self.subTest(options=options):
                result = self.run_guard(**options)
                self.assertNotEqual(result.returncode, 0, result.stdout)

    def test_refuses_missing_cgroup_support_existing_config_and_unowned_service(self):
        for index in (0, 1, 2, 3, 6, 7, 8):
            paths = [{"stat": {"exists": i in (0, 1)}} for i in range(9)]
            paths[index]["stat"]["exists"] = index not in (0, 1)
            with self.subTest(index=index):
                self.assertNotEqual(self.run_guard(paths=paths).returncode, 0)
        self.assertNotEqual(self.run_guard(service=True).returncode, 0)
        paths = [{"stat": {"exists": i in (0, 1)}} for i in range(9)]
        paths[5]["stat"]["islnk"] = True
        self.assertNotEqual(self.run_guard(paths=paths).returncode, 0)

    def test_template_renders_selected_values_with_ansible(self):
        with tempfile.TemporaryDirectory(dir="/tmp/opencode" if Path("/tmp/opencode").is_dir() else None) as temp:  # noqa: S108
            directory = Path(temp)
            output = directory / "dropin.conf"
            play = directory / "render.yaml"
            play.write_text(
                yaml.safe_dump(
                    [
                        {
                            "hosts": "localhost",
                            "gather_facts": False,
                            "vars": {"k3s_swap_system_reserved_memory": "8Gi", "k3s_swap_kube_reserved_memory": "1Gi"},
                            "tasks": [
                                {
                                    "ansible.builtin.template": {
                                        "src": str(ROLE / "templates/90-infra-swap.conf.j2"),
                                        "dest": str(output),
                                        "mode": "0600",
                                    }
                                }
                            ],
                        }
                    ]
                )
            )
            result = subprocess.run(  # noqa: S603 -- generated offline localhost fixture
                [shutil.which("ansible-playbook"), "-i", "localhost,", "-c", "local", str(play)],
                capture_output=True,
                text=True,
                timeout=60,
                check=False,
                env={**os.environ, "ANSIBLE_NOCOLOR": "1"},
            )
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
            config = yaml.safe_load(output.read_text())
            self.assertFalse(config["failSwapOn"])
            self.assertEqual(config["memorySwap"]["swapBehavior"], "LimitedSwap")
            self.assertEqual(config["systemReserved"]["memory"], "8Gi")
            self.assertNotIn("evictionHard", config)

    def test_role_defaults_leave_swap_disabled(self):
        defaults = yaml.safe_load((ROLE / "defaults/main.yaml").read_text())
        self.assertFalse(defaults["k3s_swap_enabled"])
        rendered = (ROLE / "templates/90-infra-swap.conf.j2").read_text()
        self.assertIn("swapBehavior: LimitedSwap", rendered)
        self.assertNotIn("evictionHard", rendered)


if __name__ == "__main__":
    unittest.main()
