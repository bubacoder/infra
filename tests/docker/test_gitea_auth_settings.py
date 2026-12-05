"""Offline tests for Gitea's labctl settings handoff."""

# ruff: noqa: PT009, PT027 -- unittest assertions remain active with optimized Python
import importlib.util
import tempfile
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

path = Path(__file__).resolve().parents[2] / "docker/dev/gitea/gitea-auth.py"
spec = importlib.util.spec_from_file_location("gitea_auth_settings", path)
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)


class GiteaSettingsTests(unittest.TestCase):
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
