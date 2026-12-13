"""Opt-in synthetic relay -> CRI -> node collector -> isolated Loki test.

The host simulates CRI framing and preloads synthetic Pod metadata. The real
node collector parses and enriches it; no Kubernetes API or runtime is used.
"""

# ruff: noqa: PT009, PT027, S603 -- fixed local test commands

import contextlib
import json
import os
import re
import shutil
import subprocess
import tempfile
import threading
import time
import unittest
import urllib.error
import urllib.parse
import urllib.request
import uuid
from pathlib import Path

import yaml

from tests.observability.test_observability import CHART, HELM


@unittest.skipUnless(
    os.environ.get("RUN_RELAY_E2E") == "1" and os.environ.get("KONVERTER_BIN") and shutil.which("docker"),
    "requires RUN_RELAY_E2E=1, KONVERTER_BIN and Docker",
)
class RelayE2ETest(unittest.TestCase):
    def test_isolated_relay_node_loki(self):  # noqa: PLR0915 -- one isolated end-to-end lifecycle
        docker = shutil.which("docker")
        suffix = uuid.uuid4().hex[:12]
        network = f"relay-e2e-{suffix}"
        names = {name: f"relay-e2e-{name}-{suffix}" for name in ("loki", "node", "relay")}
        created = []
        networks = []

        def run(*args, check=True):
            return subprocess.run([docker, *args], text=True, capture_output=True, timeout=60, check=check)

        def cleanup():
            for name in reversed(created):
                run("rm", "-f", name, check=False)
            for name in networks:
                run("network", "rm", name, check=False)

        with contextlib.ExitStack() as stack:
            temp = stack.enter_context(tempfile.TemporaryDirectory(dir="/tmp/opencode" if Path("/tmp/opencode").is_dir() else None))  # noqa: S108
            directory = Path(temp)
            directory.chmod(0o755)
            stack.callback(cleanup)
            for folder in ("source", "relay-state", "relay-config", "node-state", "node-config", "cri", "loki-data", "loki-config"):
                (directory / folder).mkdir(mode=0o777)
                (directory / folder).chmod(0o777)
            compose = directory / "compose.yaml"
            compose.write_text(
                "name: synthetic\nservices:\n  app:\n    image: example.invalid/app:1\n    volumes: ['logs:/logs']\n"
                "    x-konverter:\n      applicationLogging:\n        relayRunAsRoot: true\n        files:\n"
                "          - name: events\n            mount: /logs\n            include: events.log\n            dedicated: true\n"
                "volumes:\n  logs: {}\n"
            )
            output = directory / "output.yaml"
            subprocess.run(
                [os.environ["KONVERTER_BIN"], "--compose", str(compose), "--output", str(output), "--embedded-application-logging"],
                check=True,
                capture_output=True,
                timeout=60,
            )
            objects = list(yaml.safe_load_all(output.read_text()))
            deployment = next(obj for obj in objects if obj["kind"] == "Deployment")
            relay = deployment["spec"]["template"]["spec"]["containers"][1]
            self.assertEqual(relay["resources"]["limits"], {"cpu": "200m", "memory": "128Mi"})
            config = next(
                obj["data"]["fluent-bit.conf"] for obj in objects if obj["kind"] == "ConfigMap" and "fluent-bit.conf" in obj.get("data", {})
            )
            (directory / "relay-config/fluent-bit.conf").write_text(config)
            images = yaml.safe_load((CHART / "values.yaml").read_text())["images"]
            rendered = subprocess.check_output([HELM, "template", "observability", str(CHART), "-n", "observability"], text=True)
            configmaps = {obj["metadata"]["name"]: obj["data"] for obj in yaml.safe_load_all(rendered) if obj["kind"] == "ConfigMap"}
            node = configmaps["observability-fluent-bit"]
            (directory / "node-config/normalize.lua").write_text(node["normalize.lua"])
            (directory / "loki-config/loki.yaml").write_text(configmaps["observability-loki"]["loki.yaml"])

            # Keep the chart's Kubernetes filter and use its test-only metadata
            # preload boundary instead of contacting a Kubernetes API server.
            original = node["fluent-bit.conf"]
            original = original.replace(
                "    Kube_URL https://kubernetes.default.svc:443",
                "    Kube_URL http://127.0.0.1:9\n    Kube_Meta_Preload_Cache_Dir /config/cache",
            )
            (directory / "node-config/fluent-bit.conf").write_text(original)
            cache = directory / "node-config/cache"
            cache.mkdir()
            (cache / "observability-smoke_synthetic.meta").write_text(
                json.dumps(
                    {
                        "apiVersion": "v1",
                        "kind": "Pod",
                        "metadata": {
                            "name": "synthetic",
                            "namespace": "observability-smoke",
                            "uid": "synthetic-pod",
                            "labels": {"app.kubernetes.io/instance": "synthetic-app"},
                        },
                        "spec": {"nodeName": "synthetic-node"},
                        "status": {"containerStatuses": [{"name": relay["name"], "containerID": "containerd://" + "a" * 64}]},
                    }
                )
            )
            cri = directory / f"cri/synthetic_observability-smoke_{relay['name']}-{'a' * 64}.log"
            cri.touch()
            source = directory / "source/events.log"
            source.write_text("historical-marker\n")
            run("network", "create", "--internal", network)
            networks.append(network)
            run(
                "run",
                "-d",
                "--pull=never",
                "--name",
                names["loki"],
                "--network",
                network,
                "--network-alias",
                "observability-loki",
                "--mount",
                f"type=bind,src={directory / 'loki-config'},dst=/config,readonly",
                "--tmpfs",
                "/data:rw,size=256m,mode=0777",
                images["loki"],
                "-config.file=/config/loki.yaml",
            )
            created.append(names["loki"])
            ip = run("inspect", "-f", f'{{{{(index .NetworkSettings.Networks "{network}").IPAddress}}}}', names["loki"]).stdout.strip()
            opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
            base = f"http://{ip}:3100"

            def wait_for(fn, timeout=45):
                deadline = time.monotonic() + timeout
                while time.monotonic() < deadline:
                    try:
                        value = fn()
                        if value:
                            return value
                    except urllib.error.HTTPError as error:
                        error.close()
                    except (OSError, ValueError, KeyError, urllib.error.URLError):
                        pass
                    time.sleep(0.5)
                self.fail("timed out waiting for isolated Loki pipeline")

            wait_for(lambda: opener.open(base + "/ready", timeout=2).status == 200)
            run(
                "run",
                "-d",
                "--pull=never",
                "--name",
                names["node"],
                "--network",
                network,
                "--mount",
                f"type=bind,src={directory / 'node-config'},dst=/config,readonly",
                "--tmpfs",
                "/state:rw,size=32m,mode=0777",
                "--mount",
                f"type=bind,src={directory / 'cri'},dst=/var/log/containers,readonly",
                images["fluentBit"],
                "-c",
                "/config/fluent-bit.conf",
            )
            created.append(names["node"])
            # Allow the node collector to discover the initially empty CRI file.
            time.sleep(7)
            run(
                "run",
                "-d",
                "--pull=never",
                "--name",
                names["relay"],
                "--network",
                "none",
                "--read-only",
                "--cap-drop",
                "ALL",
                "--security-opt",
                "no-new-privileges",
                "--user",
                "0:0",
                "--memory",
                "128m",
                "--cpus",
                "0.2",
                "--mount",
                f"type=bind,src={directory / 'source'},dst=/relay-source-0,readonly",
                "--mount",
                f"type=bind,src={directory / 'relay-config'},dst=/relay-config,readonly",
                "--tmpfs",
                "/relay-state:rw,size=16m,mode=0755",
                relay["image"],
                "-c",
                "/relay-config/fluent-bit.conf",
            )
            created.append(names["relay"])
            logs = subprocess.Popen([docker, "logs", "-f", names["relay"]], stdout=subprocess.PIPE, stderr=subprocess.DEVNULL)

            def close_logs():
                if logs.poll() is None:
                    logs.terminate()
                logs.wait(timeout=10)
                logs.stdout.close()

            stack.callback(close_logs)

            def frame_stdout():
                with cri.open("a", encoding="utf-8") as target:
                    for line in logs.stdout:
                        if line.startswith(b"{"):
                            now = time.time_ns()
                            stamp = time.strftime("%Y-%m-%dT%H:%M:%S", time.gmtime(now // 1_000_000_000)) + f".{now % 1_000_000_000:09d}Z"
                            text = line.decode("utf-8").rstrip("\n")
                            if f"relay-e2e-{suffix}-000" in text:
                                middle = len(text) // 2
                                target.write(f"{stamp} stdout P {text[:middle]}\n")
                                target.write(f"{stamp} stdout F {text[middle:]}\n")
                            else:
                                target.write(f"{stamp} stdout F {text}\n")
                            target.flush()

            thread = threading.Thread(target=frame_stdout, daemon=True)
            thread.start()
            time.sleep(6)
            started_ns = time.time_ns()
            with source.open("a") as f:
                for i in range(100):
                    f.write(json.dumps({"marker": f"relay-e2e-{suffix}-{i:03d}", "namespace": "attacker", "container": "attacker"}) + "\n")
            selector = f'{{namespace="observability-smoke",app="synthetic-app",container="{relay["name"]}"}}'
            params = urllib.parse.urlencode({"query": selector, "limit": 500})

            def query():
                with opener.open(base + "/loki/api/v1/query_range?" + params, timeout=3) as response:
                    streams = json.load(response)["data"]["result"]
                rows = [(stream["stream"], timestamp, json.loads(line)) for stream in streams for timestamp, line in stream["values"]]
                matching = [row for row in rows if f"relay-e2e-{suffix}-" in row[2]["message"]]
                return rows if len(matching) >= 100 else None

            rows = wait_for(query)
            messages = [row[2]["message"] for row in rows]
            for i in range(100):
                self.assertEqual(sum(f"relay-e2e-{suffix}-{i:03d}" in message for message in messages), 1)
            self.assertFalse(any("historical-marker" in message for message in messages))
            self.assertTrue(all(row[0]["namespace"] == "observability-smoke" and row[0]["container"] == relay["name"] for row in rows))
            self.assertTrue(all(row[2]["parsed"]["log"] for row in rows))
            split = next(row for row in rows if f"relay-e2e-{suffix}-000" in row[2]["message"])
            self.assertEqual(json.loads(split[2]["parsed"]["log"])["namespace"], "attacker")
            self.assertEqual(json.loads(split[2]["parsed"]["log"])["marker"], f"relay-e2e-{suffix}-000")
            self.assertEqual((split[2]["pod"], split[2]["node"], split[2]["stream"]), ("synthetic", "synthetic-node", "stdout"))
            self.assertTrue(all(started_ns - 1_000_000_000 <= int(row[1]) <= time.time_ns() for row in rows))
            stats = json.loads(run("stats", "--no-stream", "--format", "{{json .}}", names["relay"]).stdout)
            memory = re.fullmatch(r"([0-9.]+)([kKMG]i?B) / .*", stats["MemUsage"])
            self.assertIsNotNone(memory, stats["MemUsage"])
            units = {"kB": 1000, "KB": 1000, "KiB": 1024, "MB": 1000**2, "MiB": 1024**2, "GB": 1000**3, "GiB": 1024**3}
            used = float(memory.group(1)) * units[memory.group(2)]
            self.assertLess(used, 128 * 1024 * 1024)
            inspect = json.loads(run("inspect", names["relay"]).stdout)[0]
            self.assertEqual(inspect["HostConfig"]["Memory"], 128 * 1024 * 1024)
            self.assertEqual(inspect["HostConfig"]["NanoCpus"], 200_000_000)
            self.assertIn("size=16m", inspect["HostConfig"]["Tmpfs"]["/relay-state"])
            self.assertFalse(inspect["State"]["OOMKilled"])
            run("pause", names["loki"])
            stack.callback(lambda: run("unpause", names["loki"], check=False))
            before = cri.stat().st_size
            with source.open("a") as f:
                for i in range(3000):
                    f.write(json.dumps({"burst": i, "data": "x" * 1000}) + "\n")
            wait_for(lambda: cri.stat().st_size > before + 1_000_000)
            burst_stats = json.loads(run("stats", "--no-stream", "--format", "{{json .}}", names["relay"]).stdout)
            burst_memory = re.fullmatch(r"([0-9.]+)([kKMG]i?B) / .*", burst_stats["MemUsage"])
            self.assertIsNotNone(burst_memory, burst_stats["MemUsage"])
            self.assertLess(float(burst_memory.group(1)) * units[burst_memory.group(2)], 128 * 1024 * 1024)
            self.assertFalse(json.loads(run("inspect", names["relay"]).stdout)[0]["State"]["OOMKilled"])
            run("unpause", names["loki"])
            wait_for(lambda: opener.open(base + "/ready", timeout=2).status == 200)
            marker = f"post-outage-{suffix}"
            with source.open("a") as f:
                f.write(marker + "\n")
            post_params = urllib.parse.urlencode(
                {
                    "query": selector + ' |= "' + marker + '"',
                    "limit": 10,
                }
            )

            def post_outage():
                with opener.open(base + "/loki/api/v1/query_range?" + post_params, timeout=3) as response:
                    return json.load(response)["data"]["result"]

            wait_for(post_outage, timeout=90)
            print(
                f"synthetic relay: 100 unique events, CRI fragments reassembled, metadata verified; memory {stats['MemUsage']}, burst {burst_stats['MemUsage']}; "
                f"CPU {burst_stats['CPUPerc']} (limit 0.2); state tmpfs limit 16 MiB; "
                "over 1 MB crossed the relay during outage; post-outage marker delivered"
            )
