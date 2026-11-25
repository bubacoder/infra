"""Behavioral regressions for bounded queries and synthetic acceptance."""

# ruff: noqa: PT009, PT027, S603 -- unittest, fixed synthetic subprocesses

import importlib.util
import json
import os
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

import yaml

from scripts.observability import smoke
from scripts.observability.query import run_bounded

ROOT = Path(__file__).resolve().parents[1]


@unittest.skipUnless(shutil.which("ansible-playbook"), "Ansible is required")
class RolloutIdentityTests(unittest.TestCase):
    def setUp(self):
        self.tasks = yaml.safe_load((ROOT / "ansible/roles/k3s_observability/tasks/install.yaml").read_text())
        self.obj = {
            "apiVersion": "v1",
            "kind": "ConfigMap",
            "metadata": {
                "name": "example",
                "uid": "owned",
                "labels": {"app.kubernetes.io/managed-by": "Helm"},
                "annotations": {"meta.helm.sh/release-name": "observability", "meta.helm.sh/release-namespace": "observability"},
            },
        }

    def task(self, name):
        return next(t for t in self.tasks if t.get("name") == name)

    def run_play(self, root, tasks, variables):
        play = root / "play.yaml"
        play.write_text(
            yaml.safe_dump(
                [
                    {
                        "hosts": "localhost",
                        "connection": "local",
                        "gather_facts": False,
                        "vars": {
                            "ansible_python_interpreter": sys.executable,
                            "k3s_observability_state_dir": str(root),
                            "k3s_observability_release": "observability",
                            "k3s_observability_namespace": "observability",
                            **variables,
                        },
                        "tasks": tasks,
                    }
                ]
            )
        )
        return subprocess.run(
            [shutil.which("ansible-playbook"), "-i", "localhost,", str(play)],
            check=False,
            capture_output=True,
            text=True,
            timeout=60,
            env={**os.environ, "ANSIBLE_CONFIG": str(ROOT / "ansible/ansible.cfg"), "ANSIBLE_CACHE_PLUGIN": "memory"},
        )

    def test_failed_rollout_recovers_only_explicit_owned_uids(self):
        start = self.tasks.index(self.task("Validate explicit interrupted-rollout recovery approvals"))
        end = self.tasks.index(self.task("Read all previously recorded identities including retiring resources"))
        tasks = self.tasks[start:end] + [self.task("Refuse unrecorded or non-Helm-owned existing objects")]
        for mode in ("approved", "unapproved", "wrong-uid", "foreign"):
            with self.subTest(mode=mode), tempfile.TemporaryDirectory() as directory:
                root = Path(directory)
                obj = json.loads(json.dumps(self.obj))
                if mode == "foreign":
                    obj["metadata"]["annotations"]["meta.helm.sh/release-name"] = "foreign"
                approvals = {} if mode == "unapproved" else {"ConfigMap/example": "wrong" if mode == "wrong-uid" else "owned"}
                result = self.run_play(
                    root,
                    tasks,
                    {
                        "k3s_observability_receipt": {"uids": {}, "release_intent": True},
                        "k3s_observability_recover_resource_uids": approvals,
                        "k3s_observability_existing_objects": [obj],
                    },
                )
                self.assertEqual(result.returncode == 0, mode == "approved", result.stdout + result.stderr)
                if mode == "approved":
                    self.assertEqual(yaml.safe_load((root / "receipt.yaml").read_text())["uids"], approvals)
                else:
                    self.assertFalse((root / "receipt.yaml").exists())

    def test_retirement_checks_old_identities_then_reconciles_receipt(self):
        route = {"kind": "IngressRoute", "metadata": {"name": "route", "uid": "route-uid"}}
        tasks = [
            self.task(name)
            for name in (
                "Refuse replacement or disappearance of previously recorded objects",
                "Record each created object identity",
                "Record only the successfully applied current resource set",
                "Persist public identities for subsequent preflight guards",
            )
        ]
        for replaced in (False, True):
            with self.subTest(replaced=replaced), tempfile.TemporaryDirectory() as directory:
                root = Path(directory)
                result = self.run_play(
                    root,
                    tasks,
                    {
                        "k3s_observability_receipt": {
                            "uids": {"ConfigMap/example": "owned", "IngressRoute/route": "wrong" if replaced else "route-uid"}
                        },
                        "k3s_observability_recorded_objects": [self.obj, route],
                        "k3s_observability_existing_objects": [self.obj],
                        "k3s_observability_applied": {"stdout": json.dumps({"items": [self.obj]})},
                    },
                )
                self.assertEqual(result.returncode == 0, not replaced, result.stdout + result.stderr)
                if not replaced:
                    self.assertEqual(yaml.safe_load((root / "receipt.yaml").read_text())["uids"], {"ConfigMap/example": "owned"})
                else:
                    self.assertFalse((root / "receipt.yaml").exists())


class QueryBudgetTests(unittest.TestCase):
    def test_reads_valid_output_and_reaps_failure_paths(self):
        result = run_bounded([sys.executable, "-c", "print('{}')"])
        self.assertEqual(json.loads(result.stdout), {})
        for stream in ("stdout", "stderr"):
            with self.subTest(stream=stream), self.assertRaisesRegex(ValueError, "budget"):
                run_bounded(
                    [sys.executable, "-c", f"import sys,time; sys.{stream}.write('x'*100000); sys.{stream}.flush(); time.sleep(30)"],
                    stdout_limit=100,
                    stderr_limit=100,
                )
        with self.assertRaises(TimeoutError):
            run_bounded([sys.executable, "-c", "import time; time.sleep(30)"], timeout=0.05)


class ResourceQuantityTests(unittest.TestCase):
    def test_equivalent_quantities_and_actual_drift(self):
        spec = importlib.util.spec_from_file_location(
            "observability_filters", ROOT / "ansible/roles/k3s_observability/filter_plugins/bootstrap_resources.py"
        )
        module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)
        compare = module.resource_subset
        expected = {"spec": {"resources": {"requests": {"storage": "1024Mi"}, "limits": {"cpu": "1000m", "memory": "2048Mi"}}}}
        actual = {"spec": {"resources": {"requests": {"storage": "1Gi"}, "limits": {"cpu": "1", "memory": "2Gi"}}}}
        self.assertTrue(compare(expected, actual))
        actual["spec"]["resources"]["limits"]["memory"] = "3Gi"
        self.assertFalse(compare(expected, actual))
        self.assertFalse(compare({"data": {"message": "1024Mi"}}, {"data": {"message": "1Gi"}}))
        self.assertFalse(compare({"spec": {"enabled": True}}, {"spec": {"enabled": 1}}))

    def test_exporter_proc_view_reads_host_network_and_survives_restart(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            proc = root / "host/proc"
            (proc / "1/net").mkdir(parents=True)
            (proc / "self/net").mkdir(parents=True)
            (proc / "1/net/dev").write_text("host-interface-counters\n")
            (proc / "self/net/dev").write_text("pod-interface-counters\n")
            (proc / "net").symlink_to("self/net")
            (proc / "stat").write_text("host-cpu-counters\n")
            binary = root / "exporter"
            binary.write_text(
                '#!/bin/sh\nfor arg; do case "$arg" in --path.procfs=*) proc=${arg#*=};; esac; done\ncat "$proc/net/dev" "$proc/stat"\n'
            )
            binary.chmod(0o755)
            script = (ROOT / "kubernetes/observability/files/node-exporter.sh").read_text()
            script = (
                script.replace("/host/proc", str(proc)).replace("/run/node-exporter", str(root / "view")).replace("/bin/node_exporter", str(binary))
            )
            for _ in range(2):
                result = subprocess.run(["/bin/sh", "-ec", script], check=True, capture_output=True, text=True, timeout=10)
                self.assertEqual(result.stdout, "host-interface-counters\nhost-cpu-counters\n")


class SmokeBoundaryTests(unittest.TestCase):
    def test_cleanup_binds_delete_to_the_checked_version(self):
        metadata = {"uid": "owned", "resourceVersion": "12", "labels": {"infra.observability/test-owner": "owner"}}
        calls = []

        def kubectl(*args, **kwargs):
            calls.append(args)
            if args[0] == "get":
                return SimpleNamespace(stdout=json.dumps({"metadata": metadata}))
            self.assertEqual(kwargs["body"]["preconditions"], {"uid": "owned", "resourceVersion": "12"})
            raise RuntimeError("simulated server precondition failure after ownership update")

        with self.assertRaisesRegex(RuntimeError, "precondition"):
            smoke.cleanup_namespace(kubectl, "owned", "owner")
        self.assertEqual([c[0] for c in calls], ["get", "delete"])
        calls.clear()
        metadata["labels"]["infra.observability/test-owner"] = "other"
        with self.assertRaisesRegex(RuntimeError, "identity differs"):
            smoke.cleanup_namespace(kubectl, "owned", "owner")
        self.assertEqual([c[0] for c in calls], ["get"])

    def test_denial_requires_http_forbidden_and_correct_subresource(self):
        calls = []

        def kubectl(*args, **kwargs):
            calls.append(args)
            if args[0] == "auth":
                self.assertEqual(args[3], "services/http:observability-query:8080")
                self.assertIn("--subresource=proxy", args)
                return SimpleNamespace(returncode=1, stdout="no\n", stderr="")
            if args[-1].endswith("/ready"):
                return SimpleNamespace(returncode=0, stdout="ready", stderr="")
            return SimpleNamespace(returncode=1, stdout="", stderr="Error from server (Forbidden): forbidden")

        smoke.verify_reader_boundary(kubectl)
        self.assertEqual({c[2] for c in calls if c[0] == "auth"}, {"create", "update", "patch", "delete", "deletecollection"})

        def unavailable(*args, **kwargs):
            if args[-1].endswith("/config"):
                return SimpleNamespace(returncode=1, stderr="Error from server (ServiceUnavailable): unavailable")
            return kubectl(*args, **kwargs)

        with self.assertRaisesRegex(RuntimeError, "HTTP 403"):
            smoke.verify_reader_boundary(unavailable)

        def write_granted(*args, **kwargs):
            if args[:3] == ("auth", "can-i", "patch"):
                return SimpleNamespace(returncode=0, stdout="yes\n", stderr="")
            return kubectl(*args, **kwargs)

        with self.assertRaisesRegex(RuntimeError, "write authorization"):
            smoke.verify_reader_boundary(write_granted)

    def test_restart_requires_a_fresh_post_rollout_marker(self):
        sample = {"timestamp": 1, "message": "base plain"}
        resource = {
            "metadata": {"uid": "owned", "resourceVersion": "1", "annotations": {"meta.helm.sh/release-name": "observability"}},
            "spec": {"template": {"metadata": {}}},
        }
        for fresh in (False, True):
            calls = []

            def kubectl(*args, calls=calls, **kwargs):
                calls.append((args, kwargs))
                return SimpleNamespace(stdout=json.dumps(resource))

            messages = [[sample], [{"timestamp": 100, "message": "base-after-fresh" if fresh else "base plain"}]]
            with (
                self.subTest(fresh=fresh),
                patch.object(smoke.uuid, "uuid4", return_value=SimpleNamespace(hex="fresh")),
                patch.object(smoke.time, "time_ns", return_value=50),
                patch.object(smoke.time, "monotonic", side_effect=[0, 0, 91]),
                patch.object(smoke.time, "sleep"),
                patch.object(smoke, "read_records", side_effect=messages),
            ):
                if fresh:
                    smoke.restart_owned_stack(kubectl, "synthetic", sample, "base", "owner")
                else:
                    with self.assertRaisesRegex(RuntimeError, "did not recover"):
                        smoke.restart_owned_stack(kubectl, "synthetic", sample, "base", "owner")
            creation = next(i for i, (args, _) in enumerate(calls) if "create" in args)
            rollouts = [i for i, (args, _) in enumerate(calls) if "rollout" in args]
            self.assertEqual(len(rollouts), 2)
            self.assertLess(max(rollouts), creation)

    def test_network_probe_rejects_tcp_success_and_dns_failures(self):
        for mode, expected in (("blocked", 0), ("connected", 1), ("dns-failure", 2), ("unsupported", 2)):
            with self.subTest(mode=mode), tempfile.TemporaryDirectory() as directory:
                root = Path(directory)
                nc = root / "nc"
                nc.write_text(
                    "#!/bin/sh\n"
                    f'if [ "$1" = -h ]; then echo "{"" if mode == "unsupported" else "Zero-I/O mode"}"; exit 0; fi\n'
                    '[ "$4" = 192.0.2.1 ] || exit 0\n'
                    f"exit {0 if mode == 'connected' else 1}\n"
                )
                dns = root / "nslookup"
                dns.write_text(
                    "#!/bin/sh\n"
                    + ('case "$1" in *prometheus*) exit 1;; esac\n' if mode == "dns-failure" else "")
                    + "printf 'Server: dns\\nAddress: 192.0.2.53:53\\nName: synthetic\\nAddress: 192.0.2.1\\n'\n"
                )
                nc.chmod(0o755)
                dns.chmod(0o755)
                result = subprocess.run(
                    ["/bin/sh", "-c", smoke.NETWORK_PROBE],
                    check=False,
                    timeout=10,
                    env={**os.environ, "PATH": directory + os.pathsep + os.environ["PATH"]},
                )
                self.assertEqual(result.returncode, expected)
