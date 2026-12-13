"""Opt-in container config checks using pinned images and synthetic files only."""

# ruff: noqa: PT009, PT027, S603 -- fixed local Docker commands

import json
import os
import shutil
import subprocess
import tempfile
import unittest
from pathlib import Path

import yaml

from tests.observability.test_observability import CHART, HELM


@unittest.skipUnless(os.environ.get("RUN_OBSERVABILITY_RUNTIME_TESTS") == "1" and shutil.which("docker"), "opt-in Docker config checks")
class ObservabilityRuntimeTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory(dir="/tmp/opencode" if Path("/tmp/opencode").is_dir() else None)  # noqa: S108 -- optional approved harness parent
        self.addCleanup(self.temporary.cleanup)
        self.directory = Path(self.temporary.name)
        self.directory.chmod(0o755)
        rendered = subprocess.check_output([HELM, "template", "observability", str(CHART), "-n", "observability"], text=True)
        self.images = yaml.safe_load((CHART / "values.yaml").read_text())["images"]
        for obj in yaml.safe_load_all(rendered):
            if obj["kind"] != "ConfigMap":
                continue
            folder = self.directory / obj["metadata"]["name"].removeprefix("observability-")
            folder.mkdir()
            folder.chmod(0o755)
            for name, text in obj["data"].items():
                (folder / name).write_text(text)
                (folder / name).chmod(0o644)

    def run_image(self, name, *arguments, entrypoint=None, hosts=(), success=True, extra=()):
        component = {"fluentBit": "fluent-bit", "nodeExporter": "node-exporter"}.get(name, name)
        command = [
            shutil.which("docker"),
            "run",
            "--rm",
            "--pull=never",
            "--network=none",
            "--read-only",
            "--cap-drop=ALL",
            "--security-opt=no-new-privileges",
            "--tmpfs",
            "/tmp:rw,noexec,nosuid,size=32m,mode=1777",  # noqa: S108 -- private container tmpfs, not a controller path
            "-v",
            str(self.directory / component) + ":/config:ro",
        ]
        for host in hosts:
            command += ["--add-host", host + ":127.0.0.1"]
        if entrypoint:
            command += ["--entrypoint", entrypoint]
        result = subprocess.run([*command, *extra, self.images[name], *arguments], capture_output=True, text=True, timeout=60, check=False)
        self.assertEqual(result.returncode == 0, success, result.stdout + result.stderr)
        return result

    def test_loki_config_with_exact_pinned_binary(self):
        self.run_image("loki", "-config.file=/config/loki.yaml", "-verify-config=true")

    def test_prometheus_config_with_exact_pinned_binary(self):
        self.run_image("prometheus", "check", "config", "--syntax-only", "/config/prometheus.yaml", entrypoint="/bin/promtool")
        self.run_image("prometheus", "check", "rules", "/config/rules.yaml", entrypoint="/bin/promtool")

    def test_fluent_bit_config_with_exact_pinned_binary(self):
        self.run_image("fluentBit", "--dry-run", "-c", "/config/fluent-bit.conf", hosts=("observability-loki",))

    def test_lua_callback_initializes_and_processes_a_synthetic_record(self):
        # Keep the rendered Lua source/callback, but replace network inputs and
        # outputs with a finite dummy -> Lua -> exit pipeline.
        folder = self.directory / "fluent-bit"
        rendered = (folder / "fluent-bit.conf").read_text()
        callback = next(line.split(None, 1)[1] for line in rendered.splitlines() if line.strip().startswith("call "))
        for name, success in ((callback, True), ("missing_callback", False)):
            config = (
                "[SERVICE]\n    Flush 0.2\n    Grace 1\n"
                '[INPUT]\n    Name dummy\n    Dummy {"log":"synthetic"}\n    Samples 1\n'
                "[FILTER]\n    Name lua\n    Match *\n    script /config/normalize.lua\n"
                f"    call {name}\n    time_as_table On\n"
                "[OUTPUT]\n    Name exit\n    Match *\n    flush_count 1\n"
            )
            path = folder / "startup.conf"
            path.write_text(config)
            path.chmod(0o644)
            self.run_image("fluentBit", "-c", "/config/startup.conf", success=success)

    def test_relay_payload_cannot_override_kubernetes_identity(self):
        folder = self.directory / "fluent-bit"
        payload = {
            "log": '{"namespace":"attacker","app":"attacker","container":"attacker"}',
            "parsed": {"namespace": "attacker", "app": "attacker", "container": "attacker"},
            "kubernetes": {
                "namespace_name": "trusted",
                "container_name": "log-relay",
                "labels": {"app.kubernetes.io/instance": "real-app"},
            },
        }
        config = (
            "[SERVICE]\n    Flush 0.2\n    Grace 1\n    Log_Level error\n"
            f"[INPUT]\n    Name dummy\n    Dummy {json.dumps(payload, separators=(',', ':'))}\n    Samples 1\n"
            "[FILTER]\n    Name lua\n    Match *\n    script /config/normalize.lua\n    call normalize\n    time_as_table On\n"
            "[OUTPUT]\n    Name stdout\n    Match *\n    Format json_lines\n"
            "[OUTPUT]\n    Name exit\n    Match *\n    flush_count 1\n"
        )
        path = folder / "relay-test.conf"
        path.write_text(config)
        path.chmod(0o644)
        result = self.run_image("fluentBit", "-c", "/config/relay-test.conf")
        records = [json.loads(line) for line in result.stdout.splitlines() if line.startswith("{")]
        self.assertEqual(len(records), 1)
        self.assertEqual(
            (records[0]["namespace"], records[0]["app"], records[0]["container"]),
            ("trusted", "real-app", "log-relay"),
        )

    def test_query_proxy_config_with_exact_pinned_binary(self):
        self.run_image("query", "-t", "-c", "/config/nginx.conf", entrypoint="nginx", hosts=("observability-loki",))

    def test_node_exporter_reads_synthetic_host_interfaces_without_host_network(self):
        proc = self.directory / "synthetic-proc"
        (proc / "1/net").mkdir(parents=True)
        (proc / "1/net/dev").write_text(
            "Inter-|   Receive                                                |  Transmit\n"
            " face |bytes packets errs drop fifo frame compressed multicast|bytes packets errs drop fifo colls carrier compressed\n"
            " synthetic: 1234 1 0 0 0 0 0 0 5678 1 0 0 0 0 0 0\n"
        )
        for path in [proc, proc / "1", proc / "1/net"]:
            path.chmod(0o755)
        (proc / "1/net/dev").chmod(0o644)
        sysfs = self.directory / "synthetic-sys"
        sysfs.mkdir(mode=0o755)
        sysfs.chmod(0o755)
        self.run_image(
            "nodeExporter",
            "-ec",
            '/bin/sh /config/node-exporter.sh --collector.disable-defaults --collector.netdev & pid=$!; trap \'kill "$pid"; wait "$pid" || true\' EXIT; '
            'i=0; while [ "$i" -lt 10 ]; do '
            "if wget -q -O /tmp/metrics http://127.0.0.1:9100/metrics; then "
            "grep -q 'node_network_receive_bytes_total{device=\"synthetic\"} 1234' /tmp/metrics; exit; "
            "fi; i=$((i+1)); sleep 1; done; exit 1",
            entrypoint="/bin/sh",
            extra=(
                "-v",
                str(proc) + ":/host/proc:ro",
                "-v",
                str(sysfs) + ":/host/sys:ro",
                "--tmpfs",
                "/run/node-exporter:rw,nosuid,noexec,size=4m,uid=65534,gid=65534",
            ),
        )
