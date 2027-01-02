"""Opt-in Kubernetes backup execution and runtime configuration."""

# ruff: noqa: PT009, PT027

import json
import subprocess
from contextlib import contextmanager
from pathlib import Path
from unittest.mock import MagicMock, patch

import yaml

from scripts.backup import config, runner
from scripts.backup.common import BackupError
from scripts.backup.db import postgresql
from scripts.backup.runtime import DockerRuntime, KubernetesRuntime, build_runtime, use_runtime
from tests.backup.support import BackupTestCase


class KubernetesRuntimeTests(BackupTestCase):
    def spec(self):
        return {
            "namespace": "database-postgresql",
            "workload": "postgresql",
            "container": "postgresql",
            "writer": {
                "namespace": "infra-unifi-network-application",
                "workload": "unifi-network-application",
                "container": "unifi-network-application",
            },
        }

    def runtime(self):
        kubeconfig = self.root / "kubeconfig"
        kubeconfig.write_text("apiVersion: v1\n")
        return KubernetesRuntime(self.spec(), str(kubeconfig), "drill")

    @staticmethod
    def pod():
        return {
            "metadata": {"name": "postgresql-abc"},
            "status": {
                "phase": "Running",
                "containerStatuses": [{"name": "postgresql", "ready": True}, {"name": "sidecar", "ready": False}],
            },
        }

    def test_exec_uses_explicit_target_and_container_user(self):
        runtime = self.runtime()
        with (
            patch("scripts.backup.runtime.shutil.which", return_value="/usr/bin/kubectl"),
            patch("scripts.backup.runtime.subprocess.run", return_value=subprocess.CompletedProcess([], 0, json.dumps({"items": [self.pod()]}), "")),
        ):
            argv = runtime.exec_argv("ignored", ["pg_dump", "-d", "app"], user="postgres")
            interactive = runtime.exec_argv("ignored", ["pg_restore", "--list"], user="postgres", interactive=True)
        self.assertEqual(
            argv[:8],
            [
                "/usr/bin/kubectl",
                "--kubeconfig",
                str(self.root / "kubeconfig"),
                "--context",
                "drill",
                "exec",
                "--namespace",
                "database-postgresql",
            ],
        )
        self.assertIn("--stdin", interactive)
        self.assertEqual(argv[8:15], ["postgresql-abc", "--container", "postgresql", "--", "gosu", "postgres", "pg_dump"])
        self.assertNotIn("ignored", argv)

    def test_kubectl_falls_back_to_the_k3s_binary_path(self):
        runtime = self.runtime()
        with (
            patch("scripts.backup.runtime.shutil.which", return_value=None),
            patch("scripts.backup.runtime.Path.is_file", return_value=True),
            patch("scripts.backup.runtime.os.access", return_value=True),
        ):
            self.assertEqual(runtime._kubectl()[0], "/usr/local/bin/kubectl")

    def test_writer_scale_restores_original_replicas(self):
        runtime = self.runtime()

        def deployment(replicas, ready):
            return subprocess.CompletedProcess([], 0, json.dumps({"spec": {"replicas": replicas}, "status": {"readyReplicas": ready}}), "")

        with (
            patch("scripts.backup.runtime.shutil.which", return_value="/usr/bin/kubectl"),
            patch("scripts.backup.runtime.subprocess.run", side_effect=[deployment(2, 2), deployment(0, 0)]),
        ):
            self.assertTrue(runtime.is_running("unifi-network-application", writer=True))
            stop = runtime.lifecycle_argv("stop", "unifi-network-application", writer=True)
            self.assertFalse(runtime.is_running("unifi-network-application", writer=True))
            start = runtime.lifecycle_argv("start", "unifi-network-application", writer=True)
        self.assertEqual(stop[stop.index("--namespace") + 1], "infra-unifi-network-application")
        self.assertIn("deployment", stop)
        self.assertIn("unifi-network-application", stop)
        self.assertIn("--replicas=0", stop)
        self.assertIn("--replicas=2", start)

    def test_missing_or_ambiguous_pod_is_refused(self):
        runtime = self.runtime()
        with (
            patch("scripts.backup.runtime.shutil.which", return_value="/usr/bin/kubectl"),
            patch("scripts.backup.runtime.subprocess.run", return_value=subprocess.CompletedProcess([], 0, '{"items": []}', "")),
            self.assertRaisesRegex(BackupError, "exactly one ready pod"),
        ):
            runtime.exec_argv("postgresql", ["pg_dump"])

    @staticmethod
    @contextmanager
    def tunnel_process(runtime, process, connection, *, monotonic=None):
        listener = MagicMock()
        listener.__enter__.return_value = listener
        listener.getsockname.return_value = ("127.0.0.1", 23456)
        with (
            patch("scripts.backup.runtime.shutil.which", return_value="/usr/bin/kubectl"),
            patch(
                "scripts.backup.runtime.subprocess.run",
                return_value=subprocess.CompletedProcess([], 0, json.dumps({"items": [KubernetesRuntimeTests.pod()]}), ""),
            ),
            patch("scripts.backup.runtime.socket.socket", return_value=listener),
            patch("scripts.backup.runtime.socket.create_connection", side_effect=connection) as connect,
            patch("scripts.backup.runtime.subprocess.Popen", return_value=process) as popen,
            patch("scripts.backup.runtime.time.monotonic", side_effect=monotonic or [0]),
            patch("scripts.backup.runtime.time.sleep"),
        ):
            yield connect, popen

    def test_tunnel_forwards_loopback_and_cleans_up(self):
        runtime = self.runtime()
        process = MagicMock()
        process.poll.return_value = None
        process.wait.return_value = 0
        with self.tunnel_process(runtime, process, [MagicMock()]) as (connect, popen), runtime.tunnel("ignored", 8123) as base_url:
            self.assertEqual(base_url, "http://127.0.0.1:23456")
        connect.assert_called_once_with(("127.0.0.1", 23456), timeout=1)
        argv = popen.call_args.args[0]
        self.assertEqual(argv[argv.index("port-forward") + 1 :], ["--namespace", "database-postgresql", "postgresql-abc", "23456:8123"])
        process.terminate.assert_called_once_with()
        process.wait.assert_called_once_with(timeout=5)

    def test_tunnel_early_exit_is_an_error_and_cleans_up(self):
        runtime = self.runtime()
        process = MagicMock()
        process.poll.return_value = 1
        with (
            self.tunnel_process(runtime, process, []),
            self.assertRaisesRegex(BackupError, "exited before becoming ready"),
            runtime.tunnel("ignored", 8123),
        ):
            pass
        process.terminate.assert_called_once_with()
        process.wait.assert_called_once_with(timeout=5)

    def test_tunnel_timeout_is_an_error_and_cleans_up(self):
        runtime = self.runtime()
        process = MagicMock()
        process.poll.return_value = None
        with (
            self.tunnel_process(runtime, process, OSError("not ready"), monotonic=[0, 31]),
            self.assertRaisesRegex(BackupError, "did not become ready"),
            runtime.tunnel("ignored", 8123),
        ):
            pass
        process.terminate.assert_called_once_with()
        process.wait.assert_called_once_with(timeout=5)

    def test_runtime_is_only_enabled_for_implemented_engines(self):
        with self.assertRaisesRegex(BackupError, "not implemented"):
            build_runtime("kubernetes", {"engine": "syslog", "kubernetes": self.spec()}, __file__, "drill")
        self.assertIsInstance(build_runtime("kubernetes", {"engine": "sqlite"}, __file__, "drill"), DockerRuntime)
        with self.assertRaisesRegex(BackupError, "No Kubernetes runtime settings"):
            build_runtime("kubernetes", {"engine": "postgresql"}, __file__, "drill")
        self.assertIsInstance(build_runtime("docker", {}, None, None), DockerRuntime)

    def test_runtime_metadata_is_validated(self):
        path = self.root / "database/postgresql/backup.yaml"
        path.parent.mkdir(parents=True)
        path.write_text(
            yaml.safe_dump(
                {
                    "version": 1,
                    "databases": {"engine": "postgresql", "container": "postgresql", "database": "postgres", "user": "postgres"},
                    "runtime": {"kubernetes": self.spec()},
                }
            )
        )
        target = config.load_target("database/postgresql", self.root)
        self.assertEqual(target["kubernetes"]["namespace"], "database-postgresql")
        self.assertEqual(target["kubernetes"]["writer"]["workload"], "unifi-network-application")
        for mutate in (
            lambda value: value["runtime"].update(extra=True),
            lambda value: value["runtime"]["kubernetes"].update(namespace="Bad"),
            lambda value: value["runtime"]["kubernetes"]["writer"].update(extra="x"),
        ):
            definition = yaml.safe_load(path.read_text())
            mutate(definition)
            path.write_text(yaml.safe_dump(definition))
            with self.assertRaises(BackupError):
                config.load_target("database/postgresql", self.root)

    def test_postgresql_uses_selected_runtime(self):
        target = {"engine": "postgresql", "container": "postgresql", "database": "app", "user": "app"}
        outer = self

        class FakeRuntime(DockerRuntime):
            def exec_argv(self, container, command, *, user=None, interactive=False):
                outer.assertEqual(container, "postgresql")
                return ["fake-exec", *(["--user", user] if user else []), container, *command]

        def dump(command, destination):
            outer.assertTrue(command[:3] == ["fake-exec", "--user", "postgres"])
            destination.write_bytes(b"PGDMPtest")
            return {"file": destination.name, "bytes": len(destination.read_bytes()), "sha256": "synthetic"}

        with (
            patch.object(postgresql, "docker_dump", side_effect=dump),
            patch.object(postgresql, "verify_archive"),
            use_runtime(FakeRuntime()),
        ):
            result = runner.perform_export("database/postgresql", target, self.root, self.export_root, "localhost")
        manifest = json.loads((result / "manifest.json").read_text())
        self.assertEqual({entry["file"] for entry in manifest["files"]}, {"database.dump", "globals.sql"})

    def test_cli_passes_the_selected_runtime(self):
        from scripts.backup import run  # noqa: PLC0415

        kubeconfig = self.root / "kubeconfig"
        kubeconfig.write_text("apiVersion: v1\n")
        target = {
            "engine": "postgresql",
            "container": "postgresql",
            "database": "app",
            "user": "app",
            "kubernetes": {key: value for key, value in self.spec().items() if key != "writer"},
        }
        with (
            patch.object(
                run.sys,
                "argv",
                ["run.py", "database/postgresql", "--runtime", "kubernetes", "--kubeconfig", str(kubeconfig), "--kube-context", "drill"],
            ),
            patch.object(run.config, "docker_volumes", return_value=self.root),
            patch.object(run.config, "backup_root", return_value=self.export_root),
            patch.object(run.config, "load_target", return_value=target),
            patch.object(run, "run_export", return_value=self.root) as export,
        ):
            run.main()
        runtime = export.call_args.args[-1]
        self.assertIsInstance(runtime, KubernetesRuntime)
        self.assertEqual(runtime.context, "drill")
        with (
            patch.object(run.sys, "argv", ["run.py", "database/postgresql", "--runtime", "kubernetes"]),
            patch.object(run.config, "docker_volumes", return_value=self.root),
            patch.object(run.config, "backup_root", return_value=self.export_root),
            patch.object(run.config, "load_target", return_value=target),
            self.assertRaises(SystemExit) as failure,
        ):
            run.main()
        self.assertEqual(failure.exception.code, 1)

    def test_all_postgresql_targets_have_kubernetes_identity(self):
        root = Path(__file__).resolve().parents[2]
        for service in (
            "database/postgresql",
            "database/mongodb",
            "core/authentik",
            "automation/n8n",
            "media/photo/immich",
            "tools/guacamole",
            "database/couchdb",
            "ai/qdrant",
            "automation/homeassistant",
        ):
            target = config.load_target(service, root / "docker")
            self.assertIn(target["engine"], {"postgresql", "mongodb", "couchdb", "qdrant", "homeassistant"})
            self.assertTrue(target["kubernetes"]["namespace"])
            self.assertTrue(target["kubernetes"]["workload"])
            self.assertTrue(target["kubernetes"]["container"])

    def test_every_configured_backup_target_has_a_runtime(self):
        from scripts.backup.config import BACKUP_SERVICES  # noqa: PLC0415

        root = Path(__file__).resolve().parents[2]
        for service in (*BACKUP_SERVICES, "automation/homeassistant"):
            with self.subTest(service=service):
                target = config.load_target(service, root / "docker")
                runtime = build_runtime("kubernetes", target, __file__, "drill")
                if target["engine"] == "sqlite":
                    self.assertIsInstance(runtime, DockerRuntime)
                else:
                    self.assertIsInstance(runtime, KubernetesRuntime)

    def test_run_all_selects_runtime_for_every_target(self):
        from scripts.backup import run  # noqa: PLC0415
        from scripts.backup.config import BACKUP_SERVICES  # noqa: PLC0415
        from scripts.backup.runtime import current_runtime  # noqa: PLC0415

        services = (*BACKUP_SERVICES, "automation/homeassistant")
        seen = {}

        def export(service, target, _volumes, _export_root, _host):
            seen[service] = (target["engine"], current_runtime().kind)
            return self.export_root / service

        with (
            patch.object(run.sys, "argv", ["run.py", "--run-all", "--runtime", "kubernetes", "--kubeconfig", __file__, "--kube-context", "drill"]),
            patch.object(run.config, "docker_volumes", return_value=self.root),
            patch.object(run.config, "backup_root", return_value=self.export_root),
            patch.object(run.config, "configured_services", return_value=services),
            patch.object(run.runner, "perform_export", side_effect=export),
        ):
            run.main()
        self.assertEqual(set(seen), set(services))
        for service, (engine, kind) in seen.items():
            self.assertEqual(kind, "docker" if engine == "sqlite" else "kubernetes", service)

    def test_latest_view_can_verify_every_target(self):
        from scripts.backup import latest  # noqa: PLC0415
        from scripts.backup.config import BACKUP_SERVICES  # noqa: PLC0415

        latest.configure_runtime("kubernetes", __file__, "drill")
        self.addCleanup(latest.configure_runtime, "docker")
        for service in (*BACKUP_SERVICES, "automation/homeassistant"):
            with self.subTest(service=service), patch.object(latest.runner, "verify_export") as verify:
                target = config.load_target(service, Path(__file__).resolve().parents[2] / "docker")
                latest.verify_candidate(service, target, self.root, self.export_root)
                verify.assert_called_once()
