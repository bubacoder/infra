"""Offline tests for unified existing-host Traefik ingress."""

# ruff: noqa: PT009, PT027 -- unittest assertions

import json
import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

import yaml

from scripts.bootstrap.config import ConfigError
from scripts.bootstrap.existing_host_traefik import prepare
from scripts.bootstrap.traefik import TraefikError
from tests.bootstrap.test_traefik import profile

ROOT = Path(__file__).resolve().parents[2]
ROLE = ROOT / "ansible/roles/k3s"
MANAGED_ROLE = ROOT / "ansible/roles/k3s_traefik"


class ExistingHostTraefikCompilerTests(unittest.TestCase):
    def test_compiles_one_acme_and_port_resource_with_private_token(self):
        with tempfile.TemporaryDirectory(dir="/tmp/opencode" if Path("/tmp/opencode").is_dir() else None) as temp:  # noqa: S108
            token = Path(temp) / "token"
            token.write_text("synthetic-token\n")
            token.chmod(0o600)
            settings = profile()["k3s"]["traefik"]
            settings.update(http_port=18080, https_port=18443)
            result = prepare({"name": "synthetic", "email": "admin@example.invalid", "settings": settings, "token_file": str(token)})
            self.assertEqual(result["token"], "synthetic-token")
            self.assertTrue(all("synthetic-token" not in text for text in result["manifests"].values()))
            document = yaml.safe_load(result["manifests"]["k3s-traefik-helmchartconfig.yaml"])
            values = yaml.safe_load(document["spec"]["valuesContent"])
            self.assertEqual(values["ports"]["web"]["exposedPort"], 18080)
            self.assertEqual(values["ports"]["websecure"]["exposedPort"], 18443)
            self.assertIn("letsencrypt", values["certificatesResolvers"])
            self.assertEqual(values["persistence"]["existingClaim"], "bootstrap-traefik-acme")
            self.assertEqual(document["metadata"]["labels"]["app.kubernetes.io/managed-by"], "infra-bootstrap-traefik")

    def test_rejects_unsafe_token_and_missing_ports(self):
        with tempfile.TemporaryDirectory(dir="/tmp/opencode" if Path("/tmp/opencode").is_dir() else None) as temp:  # noqa: S108
            token = Path(temp) / "token"
            token.write_text("synthetic-token")
            token.chmod(0o644)
            settings = profile()["k3s"]["traefik"]
            settings.update(http_port=18080, https_port=18443)
            request = {"name": "synthetic", "email": "admin@example.invalid", "settings": settings, "token_file": str(token)}
            with self.assertRaises(ConfigError):
                prepare(request)
            token.chmod(0o600)
            del settings["https_port"]
            with self.assertRaises(TraefikError):
                prepare(request)

    def test_refuses_symlinked_token_path(self):
        with tempfile.TemporaryDirectory(dir="/tmp/opencode" if Path("/tmp/opencode").is_dir() else None) as temp:  # noqa: S108
            directory = Path(temp)
            token = directory / "token"
            token.write_text("synthetic-token")
            token.chmod(0o600)
            link = directory / "token-link"
            link.symlink_to(token)
            settings = profile()["k3s"]["traefik"]
            settings.update(http_port=18080, https_port=18443)
            with self.assertRaises(OSError):
                prepare({"name": "synthetic", "email": "admin@example.invalid", "settings": settings, "token_file": str(link)})


@unittest.skipUnless(shutil.which("ansible-playbook"), "Ansible is not installed")
class ManagedIngressPortTests(unittest.TestCase):
    def run_play(self, tasks, values):
        with tempfile.TemporaryDirectory(dir="/tmp/opencode" if Path("/tmp/opencode").is_dir() else None) as temp:  # noqa: S108
            play = Path(temp) / "play.yaml"
            play.write_text(yaml.safe_dump([{"hosts": "localhost", "gather_facts": False, "vars": values, "tasks": tasks}]))
            return subprocess.run(  # noqa: S603 -- generated offline localhost fixture
                [shutil.which("ansible-playbook"), "-i", "localhost,", "-c", "local", str(play)],
                capture_output=True,
                text=True,
                timeout=60,
                check=False,
                env={**os.environ, "ANSIBLE_NOCOLOR": "1"},
            )

    def test_port_cutover_requires_confirmation_even_when_ports_are_swapped(self):
        tasks = yaml.safe_load((MANAGED_ROLE / "tasks/ports.yaml").read_text())
        guard = next(item for item in tasks if item.get("name") == "Require explicit approval for existing owned ingress port changes")
        previous = [{"name": "web", "port": 18080}, {"name": "websecure", "port": 18443}]
        values = {
            "k3s_traefik_paths": {"results": [{}, {"stat": {"exists": True}}]},
            "k3s_traefik_current_service_ports": previous,
            "k3s_traefik": {"http_port": 18443, "https_port": 18080},
        }
        self.assertNotEqual(self.run_play([guard], values).returncode, 0)
        self.assertEqual(self.run_play([guard], {**values, "k3s_traefik_confirm_port_change": True}).returncode, 0)

    def test_first_start_requires_exact_receipt_owned_configuration(self):
        tasks = yaml.safe_load((ROLE / "tasks/unified-ingress-first-start.yaml").read_text())
        guard = next(item for item in tasks if item.get("name") == "Require the exact managed configuration before enabling Traefik")
        config = {"spec": {"valuesContent": "ports: {}"}}
        live = {"metadata": {"uid": "synthetic-uid"}, "spec": config["spec"]}
        values = {
            "k3s_unified_initial_config": {"stdout": json.dumps(live)},
            "k3s_traefik_receipt": {"uids": {"helmchartconfig": "synthetic-uid"}},
            "k3s_traefik_documents": {"k3s-traefik-helmchartconfig.yaml": yaml.safe_dump(config)},
        }
        self.assertEqual(self.run_play([guard], values).returncode, 0)
        values["k3s_traefik_receipt"]["uids"]["helmchartconfig"] = "foreign"
        self.assertNotEqual(self.run_play([guard], values).returncode, 0)

    def test_initial_adapter_reads_skipped_packaged_chart(self):
        import base64  # noqa: PLC0415

        tasks = yaml.safe_load((MANAGED_ROLE / "tasks/configure.yaml").read_text())
        decode = next(item for item in tasks if item.get("name") == "Decode the chart configuration without displaying values")
        base = next(item for item in tasks if item.get("name") == "Decode the bundled chart values")
        chart = {
            "metadata": {"name": "traefik"},
            "spec": {
                "chart": "https://127.0.0.1/static/charts/traefik-40.1.5+up40.1.0.tgz",
                "valuesContent": "service:\n  spec:\n    ipFamilyPolicy: PreferDualStack\n",
            },
        }
        documents = yaml.safe_dump_all([{"metadata": {"name": "traefik-crd"}, "spec": {"chart": "crd"}}, chart])
        values = {
            "k3s_traefik_initial_skip": True,
            "k3s_traefik_packaged_chart": {"content": base64.b64encode(documents.encode()).decode()},
        }
        check = {"ansible.builtin.assert": {"that": ["k3s_traefik_chart.chart.endswith('/traefik-40.1.5+up40.1.0.tgz')"]}}
        result = self.run_play([decode, base, check], values)
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)

    def test_preflight_refuses_unowned_and_interrupted_ingress_state(self):
        tasks = yaml.safe_load((ROLE / "tasks/unified-ingress-preflight.yaml").read_text())
        guard = next(item for item in tasks if item.get("name") == "Refuse port-only, incomplete or unowned configurations")
        for existing, paths, succeeds in (
            (False, [False, False, False, False], True),
            (True, [False, False, False, True], True),
            (False, [True, False, False, False], False),
            (True, [False, False, True, True], False),
            (True, [False, False, False, False], False),
        ):
            values = {"k3s_service": {"stat": {"exists": existing}}, "k3s_unified_paths": {"results": [{"stat": {"exists": v}} for v in paths]}}
            result = self.run_play([guard], values)
            self.assertEqual(result.returncode == 0, succeeds, result.stdout + result.stderr)

    def test_traefik_waits_for_deployment_json_before_parsing(self):
        tasks = yaml.safe_load((MANAGED_ROLE / "tasks/verify.yaml").read_text())[0]["block"]
        names = [task.get("name") for task in tasks]
        gate_name = "Wait for the Traefik Deployment to exist before reading its JSON"
        parse_name = "Wait for Helm to publish the intended controller template, not an old Ready deployment"
        self.assertLess(names.index(gate_name), names.index(parse_name))
        gate = tasks[names.index(gate_name)]
        self.assertFalse(gate.get("failed_when", True))
        self.assertTrue(any("k3s_traefik_deployment.stdout | default('') | trim | length" in condition for condition in gate["until"]))
        self.assertEqual(gate["retries"], 60)

    def test_servicelbd_wait_reads_json_items_key(self):
        tasks = yaml.safe_load((ROLE / "tasks/ingress-verify.yaml").read_text())
        wait = next(task for task in tasks if task.get("name") == "Wait for the matching ServiceLB DaemonSet to reconcile and become ready")
        daemonset = {
            "metadata": {"generation": 1},
            "status": {
                "observedGeneration": 1,
                "desiredNumberScheduled": 1,
                "numberReady": 1,
                "numberAvailable": 1,
                "updatedNumberScheduled": 1,
            },
            "spec": {"template": {"spec": {"containers": [{"ports": [{"hostPort": 18080}, {"hostPort": 18443}]}]}}},
        }
        play = [
            {"ansible.builtin.set_fact": {"k3s_ingress_lb": {"rc": 0, "stdout": "{{ synthetic_daemonsets }}"}}},
            {"ansible.builtin.assert": {"that": wait["until"]}},
        ]
        values = {
            "synthetic_daemonsets": json.dumps({"items": [daemonset]}),
            "k3s_ingress_http_port": 18080,
            "k3s_ingress_https_port": 18443,
        }
        result = self.run_play(play, values)
        self.assertEqual(result.returncode, 0, result.stdout + result.stderr)

    def test_existing_host_playbook_prepares_compiled_inputs_without_disclosing_token(self):
        with tempfile.TemporaryDirectory(dir="/tmp/opencode" if Path("/tmp/opencode").is_dir() else None) as temp:  # noqa: S108
            directory = Path(temp)
            token = directory / "token"
            token.write_text("synthetic-secret-not-for-logs")
            token.chmod(0o600)
            settings = profile()["k3s"]["traefik"]
            settings.update(http_port=18080, https_port=18443)
            inventory = directory / "inventory.yaml"
            inventory.write_text(
                yaml.safe_dump(
                    {
                        "all": {
                            "children": {
                                "k3s_existing_hosts": {
                                    "hosts": {
                                        "synthetic": {
                                            "ansible_connection": "local",
                                            "k3s_existing_host_acknowledged": True,
                                            "k3s_swap_enabled": True,
                                            "k3s_ingress_ports_enabled": True,
                                            "k3s_ingress_http_port": 18080,
                                            "k3s_ingress_https_port": 18443,
                                            "k3s_existing_acme_email": "admin@example.invalid",
                                            "k3s_existing_traefik_token_file": str(token),
                                            "k3s_traefik": settings,
                                        }
                                    }
                                }
                            }
                        }
                    }
                )
            )
            plays = yaml.safe_load((ROOT / "ansible/playbooks/k3s-existing-host.yaml").read_text())
            plays[0]["gather_facts"] = False
            plays[0]["pre_tasks"][2]["ansible.builtin.command"]["chdir"] = str(ROOT)
            plays[0]["tasks"] = [
                {
                    "ansible.builtin.assert": {
                        "that": [
                            "k3s_existing_compiled.token == 'synthetic-secret-not-for-logs'",
                            "'k3s-traefik-helmchartconfig.yaml' in k3s_existing_compiled.manifests",
                        ]
                    },
                    "no_log": True,
                }
            ]
            play = directory / "play.yaml"
            play.write_text(yaml.safe_dump(plays))
            result = subprocess.run(  # noqa: S603 -- generated offline fixture, never runs live roles
                [shutil.which("ansible-playbook"), "-i", str(inventory), str(play)],
                capture_output=True,
                text=True,
                timeout=60,
                check=False,
                env={**os.environ, "ANSIBLE_NOCOLOR": "1"},
            )
            self.assertEqual(result.returncode, 0, result.stdout + result.stderr)
            self.assertNotIn("synthetic-secret-not-for-logs", result.stdout + result.stderr)


if __name__ == "__main__":
    unittest.main()
