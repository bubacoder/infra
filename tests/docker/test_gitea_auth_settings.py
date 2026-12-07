"""Offline tests for Gitea's labctl settings handoff."""

# ruff: noqa: PT009, PT027 -- unittest assertions remain active with optimized Python
import importlib.util
import subprocess
import tempfile
import traceback
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

path = Path(__file__).resolve().parents[2] / "docker/dev/gitea/gitea-auth.py"
spec = importlib.util.spec_from_file_location("gitea_auth_settings", path)
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)


class GiteaSettingsTests(unittest.TestCase):
    def test_command_failures_do_not_expose_secret(self):
        secret = "synthetic-credential-for-errors"  # noqa: S105
        failures = [
            ({"kubeconfig": "/private/kubeconfig", "context": "k3s"}, subprocess.TimeoutExpired(["kubectl", secret], 30)),
            ({}, subprocess.CalledProcessError(1, ["docker", secret])),
        ]
        for target, failure in failures:
            with (
                self.subTest(target=target),
                patch.object(module.shutil, "which", return_value="/usr/bin/tool"),
                patch.object(module.subprocess, "run", side_effect=failure),
                self.assertRaises(RuntimeError) as error,
            ):
                module.run_gitea("add-oauth", "--secret", secret, **target)
            self.assertNotIn(secret, str(error.exception))
            self.assertNotIn(secret, "".join(traceback.format_exception(error.exception)))
            self.assertIsNone(error.exception.__cause__)

    def test_kubernetes_command_quotes_secret_and_selects_target(self):
        secret = "synthetic secret; $(not-a-command)"  # noqa: S105
        with (
            patch.object(module.shutil, "which", return_value="/usr/bin/kubectl"),
            patch.object(module.subprocess, "run", return_value=SimpleNamespace(returncode=0)) as run,
        ):
            module.run_gitea("add-oauth", "--secret", secret, kubeconfig="/private/kubeconfig", context="k3s")
        command = run.call_args.args[0]
        self.assertIn("k3s", command)
        self.assertIn("deployment/gitea", command)
        self.assertIn(module.shlex.quote(secret), command[-1])
        self.assertNotIn(secret, command[:-1])

    def test_kubernetes_requires_complete_explicit_target(self):
        with self.assertRaises(ValueError):
            module.run_gitea("list", kubeconfig="/private/kubeconfig")

    def test_manifest_uses_labctl(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            host = root / "config/profiles/host"
            host.mkdir(parents=True)
            (host / "services.yaml").write_text("services: []\n")
            with (
                patch.object(module, "ROOT", root),
                patch("sys.argv", ["gitea-auth.py", "--host", "host", "--apply"]),
                patch.object(module.subprocess, "run", return_value=SimpleNamespace(returncode=0)) as run,
                self.assertRaises(SystemExit) as result,
            ):
                module.main()
            self.assertEqual(result.exception.code, 0)
            command = run.call_args.args[0]
            self.assertIn("dev/gitea", command)
            self.assertIn("GITEA_AUTHENTIK_CLIENT_SECRET", command)
            self.assertIn("--labctl-resolved", command)
            self.assertIn("--apply", command)
