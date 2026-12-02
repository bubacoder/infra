"""Offline coverage for the retained, explicit Homepage acceptance workspace."""

# ruff: noqa: PT009, PT027 -- unittest assertions remain active with optimized Python

import json
import subprocess
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

import yaml

from scripts.homepage_acceptance import STACKS, execute, fingerprints, labctl, main, prepare, seed_icon, verify_receipts


class HomepageAcceptanceTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.state = self.root / "run"
        self.icons = self.root / "media/homepage-icons"
        self.icons.mkdir(parents=True)
        self.inventory = self.root / "nfs.yaml"
        self.inventory.write_text(
            yaml.safe_dump(
                {
                    "version": 1,
                    "server": "192.0.2.10",
                    "clients": ["192.0.2.20"],
                    "dataRoots": [str(self.root / "media")],
                    "backingMounts": [str(self.root)],
                    "exports": {
                        "media": {
                            "source": str(self.root / "media"),
                            "serverPath": str(self.root / "media"),
                            "access": "read-only",
                            "capacity": "1Gi",
                        }
                    },
                }
            )
        )

    def test_prepare_is_offline_and_uses_synthetic_config(self):
        with patch("subprocess.run", side_effect=AssertionError("prepare must be offline")):
            plan = prepare(self.state, "labctl-acceptance-homepage-test", self.inventory)
        self.assertEqual(self.state.stat().st_mode & 0o777, 0o700)
        self.assertEqual(fingerprints(self.state / "workspace"), plan["workspaceHashes"])
        config = self.state / "workspace/docker/core/homepage/config/docker.yaml"
        self.assertIn("unused.invalid", config.read_text())
        self.assertNotIn("local-docker-proxy", config.read_text())
        self.assertEqual(list(self.icons.iterdir()), [])
        common = yaml.safe_load((self.state / "workspace/common.yaml").read_text())
        self.assertTrue(common["homepageDiscovery"])
        self.assertNotIn("storage", common)
        self.assertNotIn("namespace", common)
        httpbin = yaml.safe_load((self.state / "workspace/httpbin.yaml").read_text())
        self.assertEqual(httpbin["namespace"], "labctl-acceptance-homepage-test-web")
        self.assertTrue(plan["domain"].endswith(".invalid"))
        with self.assertRaises(ValueError):
            prepare(self.state, "labctl-acceptance-homepage-test", self.inventory)
        self.assertTrue(config.exists())

    def test_namespace_guard(self):
        for namespace in ("default", "kube-system", "labctl-test-homepage-assets", "../other", "labctl-acceptance-homepage-bad-"):
            with self.subTest(namespace=namespace), self.assertRaises(ValueError):
                prepare(self.state, namespace, self.inventory)
        self.assertFalse(self.state.exists())

    def test_icon_never_overwrites_existing_assets(self):
        plan = prepare(self.state, "labctl-acceptance-homepage-test", self.inventory)
        seed_icon(self.state, plan)
        icon = self.icons / plan["icon"]
        expected = icon.read_bytes()
        seed_icon(self.state, plan)
        self.assertEqual(icon.read_bytes(), expected)
        icon.write_text("existing work")
        with self.assertRaises(ValueError):
            seed_icon(self.state, plan)
        self.assertEqual(icon.read_text(), "existing work")

    def test_labctl_owns_operation_timeout(self):
        args = SimpleNamespace(state_dir=self.state, labctl="labctl", kubeconfig="config", context="test", konverter="konverter")
        for operation in ("up", "down"):
            with self.subTest(operation=operation), patch("scripts.homepage_acceptance.run") as run:
                labctl(args, {}, operation, STACKS[0])
                self.assertIn("--timeout", run.call_args.args[0])
                self.assertEqual(run.call_args.args[0][run.call_args.args[0].index("--timeout") + 1], "4m")
                self.assertIsNone(run.call_args.kwargs["timeout"])

    def test_timeout_diagnostics_are_private(self):
        state = self.root / "config" / "state"
        state.mkdir(parents=True, mode=0o700)
        argv = [
            "homepage_acceptance.py",
            "down",
            "--state-dir",
            str(state),
            "--kubeconfig",
            "config",
            "--context",
            "test",
            "--cluster-uid",
            "uid",
            "--ingress-ip",
            "192.0.2.1",
            "--labctl",
            "labctl",
            "--konverter",
            "konverter",
        ]
        error = subprocess.TimeoutExpired("synthetic", 240, output=b"private stdout\xff", stderr=b"private stderr")
        with (
            patch("scripts.homepage_acceptance.ROOT", self.root),
            patch("sys.argv", argv),
            patch("scripts.homepage_acceptance.execute", side_effect=error),
            patch("builtins.print") as output,
        ):
            self.assertEqual(main(), 1)
        logs = list(state.glob("failure-*.log"))
        self.assertEqual(len(logs), 1)
        self.assertEqual(logs[0].stat().st_mode & 0o777, 0o600)
        self.assertIn("private stdout\ufffd\nprivate stderr\n", logs[0].read_text())
        self.assertNotIn("private stdout", str(output.call_args_list))
        self.assertNotIn("private stderr", str(output.call_args_list))

    def test_validation_failure_logged_only_in_private_state(self):
        state = self.root / "config" / "state"
        state.mkdir(parents=True, mode=0o700)
        argv = [
            "homepage_acceptance.py",
            "down",
            "--state-dir",
            str(state),
            "--kubeconfig",
            "config",
            "--context",
            "test",
            "--cluster-uid",
            "uid",
            "--ingress-ip",
            "192.0.2.1",
            "--labctl",
            "labctl",
            "--konverter",
            "konverter",
        ]
        with (
            patch("scripts.homepage_acceptance.ROOT", self.root),
            patch("sys.argv", argv),
            patch("scripts.homepage_acceptance.execute", side_effect=ValueError("private diagnostic")),
            patch("builtins.print") as output,
        ):
            self.assertEqual(main(), 1)
            self.assertNotIn("private diagnostic", str(output.call_args_list))
            log = next(state.glob("failure-*.log"))
            self.assertEqual(log.stat().st_mode & 0o777, 0o600)
            self.assertIn("private diagnostic", log.read_text())
            log.unlink()
            state.chmod(0o755)
            self.assertEqual(main(), 1)
            self.assertFalse(list(state.glob("failure-*.log")))

    def test_partial_receipt_resource_ownership(self):
        receipts = self.state / "receipts"
        receipts.mkdir(parents=True)
        path = receipts / (STACKS[0].encode().hex() + ".json")
        args = SimpleNamespace(state_dir=self.state, cluster_uid="cluster")
        ref = {"apiVersion": "apps/v1", "kind": "Deployment", "name": "homepage", "namespace": "test"}
        receipt = {"stack": STACKS[0], "clusterUID": "cluster", "owner": "token", "resources": [ref]}
        owned = {
            "metadata": {
                "uid": "live-uid",
                "labels": {"labctl.misiko.li/owner": "token", "labctl.misiko.li/managed-by": "labctl"},
                "annotations": {"labctl.misiko.li/stack": STACKS[0]},
            }
        }

        def check(output, *, partial=True):
            path.write_text(json.dumps(receipt))
            with patch("scripts.homepage_acceptance.kube", return_value=SimpleNamespace(stdout=output)) as kube:
                result = verify_receipts(args, allow_partial=partial)
                self.assertIn("--ignore-not-found", kube.call_args.args)
                return result

        self.assertEqual(check(""), [STACKS[0]])
        self.assertEqual(check(json.dumps(owned)), [STACKS[0]])
        with self.assertRaises(ValueError):
            check("", partial=False)
        with self.assertRaises(ValueError):
            check(json.dumps(owned), partial=False)
        for field in ("owner", "manager", "stack", "uid"):
            obj = json.loads(json.dumps(owned))
            if field == "owner":
                obj["metadata"]["labels"]["labctl.misiko.li/owner"] = "other"
            elif field == "manager":
                obj["metadata"]["labels"]["labctl.misiko.li/managed-by"] = "other"
            elif field == "stack":
                obj["metadata"]["annotations"]["labctl.misiko.li/stack"] = "other"
            else:
                del obj["metadata"]["uid"]
            with self.subTest(field=field), self.assertRaises(ValueError):
                check(json.dumps(obj))
        ref["uid"] = "recorded-uid"
        for output in ("", json.dumps(owned)):
            with self.subTest(output=output), self.assertRaises(ValueError):
                check(output)
        owned["metadata"]["uid"] = "recorded-uid"
        self.assertEqual(check(json.dumps(owned)), [STACKS[0]])
        owned["metadata"]["labels"]["labctl.misiko.li/managed-by"] = "other"
        with self.assertRaises(ValueError):
            check(json.dumps(owned))

    def test_partial_namespace_requires_ownership_until_uid_recorded(self):
        receipts = self.state / "receipts"
        receipts.mkdir(parents=True)
        path = receipts / (STACKS[0].encode().hex() + ".json")
        ref = {"apiVersion": "v1", "kind": "Namespace", "name": "test"}
        receipt = {"stack": STACKS[0], "clusterUID": "cluster", "owner": "token", "resources": [ref]}
        args = SimpleNamespace(state_dir=self.state, cluster_uid="cluster")
        live = {"metadata": {"uid": "namespace-uid"}}
        path.write_text(json.dumps(receipt))
        with patch("scripts.homepage_acceptance.kube", return_value=SimpleNamespace(stdout=json.dumps(live))):
            with self.assertRaises(ValueError):
                verify_receipts(args, allow_partial=True)
            ref["uid"] = "namespace-uid"
            path.write_text(json.dumps(receipt))
            self.assertEqual(verify_receipts(args, allow_partial=True), [STACKS[0]])

    def test_down_checks_all_receipts_before_calling_labctl(self):
        config = self.root / "config"
        config.mkdir()
        self.state = config / "run"
        plan = prepare(self.state, "labctl-acceptance-homepage-test", self.inventory)
        tool = self.root / "tool"
        tool.touch()
        args = SimpleNamespace(
            state_dir=self.state,
            labctl=tool,
            konverter=tool,
            kubeconfig=tool,
            ingress_ip="192.0.2.1",
            context="test",
            cluster_uid="cluster",
            operation="down",
        )
        plan["target"] = {"context": "test", "clusterUID": "cluster", "kubeconfig": str(tool), "ingressIP": args.ingress_ip}
        (self.state / "plan.json").write_text(json.dumps(plan))
        for stack in STACKS:
            receipt = {
                "stack": stack,
                "clusterUID": "cluster",
                "owner": "token",
                "resources": [{"apiVersion": "apps/v1", "kind": "Deployment", "name": stack.split("/")[-1]}],
            }
            (self.state / "receipts" / (stack.encode().hex() + ".json")).write_text(json.dumps(receipt))

        def fake_kube(_args, *argv, **_kwargs):
            if argv[1:3] == ("namespace", "kube-system"):
                return SimpleNamespace(stdout="cluster")
            return SimpleNamespace(stdout="" if argv[2] == "homepage" else json.dumps({"metadata": {"uid": "unowned"}}))

        with (
            patch("scripts.homepage_acceptance.ROOT", self.root),
            patch("scripts.homepage_acceptance.kube", side_effect=fake_kube),
            patch("scripts.homepage_acceptance.labctl") as labctl,
        ):
            with self.assertRaises(ValueError):
                execute(args)
            labctl.assert_not_called()


if __name__ == "__main__":
    unittest.main()
