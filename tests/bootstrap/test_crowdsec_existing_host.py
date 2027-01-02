"""Offline checks for the production existing-host CrowdSec split."""

# ruff: noqa: PT009, PT027 -- unittest assertions

import contextlib
import json
import sqlite3
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

import yaml

from scripts.backup import config as backup_config
from scripts.backup.db import sqlite as backup_sqlite
from scripts.bootstrap.existing_host_crowdsec import prepare
from scripts.bootstrap.traefik import TraefikError
from scripts.crowdsec import restore

ROOT = Path(__file__).resolve().parents[2]


def profile():
    return {
        "name": "colony",
        "namespace": "security-crowdsec",
        "storage_class": "local-path",
        "lapi_storage_size": "2Gi",
        "agent_storage_size": "1Gi",
        "lapi_cluster_ip": "10.43.0.70",
        "online_api": True,
        "console": True,
        "sharing": True,
        "lapi_resources": {"requests": {"cpu": "100m", "memory": "128Mi"}, "limits": {"cpu": "1", "memory": "512Mi"}},
        "agent_resources": {"requests": {"cpu": "100m", "memory": "128Mi"}, "limits": {"cpu": "1", "memory": "512Mi"}},
        "acquisition": ["auth", "traefik"],
    }


def render(value=None):
    return prepare(value or profile())["manifests"]


class ExistingHostCrowdsecTests(unittest.TestCase):
    def test_lapi_and_agent_are_separate_single_writer_workloads(self):
        rendered = render()
        lapi = yaml.safe_load(rendered["k3s-crowdsec-deployment.yaml"])
        agent = yaml.safe_load(rendered["k3s-crowdsec-agent-deployment.yaml"])
        self.assertEqual(lapi["spec"]["replicas"], 1)
        self.assertEqual(lapi["spec"]["strategy"], {"type": "Recreate"})
        self.assertEqual(agent["spec"]["replicas"], 1)
        self.assertEqual(agent["spec"]["strategy"], {"type": "Recreate"})
        self.assertEqual(lapi["spec"]["template"]["spec"]["containers"][0]["command"], ["/bin/sh", "/etc/crowdsec/start.sh"])
        self.assertEqual(agent["spec"]["template"]["spec"]["containers"][0]["command"], ["/bin/sh", "/etc/crowdsec/start.sh"])
        self.assertFalse(lapi["spec"]["template"]["spec"]["automountServiceAccountToken"])
        self.assertFalse(agent["spec"]["template"]["spec"]["automountServiceAccountToken"])
        self.assertEqual(lapi["spec"]["template"]["spec"]["securityContext"]["runAsUser"], 65532)
        self.assertEqual(lapi["spec"]["template"]["spec"]["securityContext"]["fsGroup"], 1000)
        self.assertEqual(agent["spec"]["template"]["spec"]["securityContext"]["fsGroup"], 1000)
        self.assertEqual(agent["spec"]["template"]["spec"]["initContainers"][0]["name"], "install-config")
        mounts = agent["spec"]["template"]["spec"]["containers"][0]["volumeMounts"]
        self.assertIn({"name": "state", "mountPath": "/etc/crowdsec", "subPath": "etc"}, mounts)
        self.assertIn({"name": "state", "mountPath": "/var/lib/crowdsec/data", "subPath": "data"}, mounts)
        self.assertFalse(any("hostPath" in volume for volume in lapi["spec"]["template"]["spec"]["volumes"]))

    def test_lapi_state_preserves_capi_console_and_stable_service_identity(self):
        rendered = render()
        config = yaml.safe_load(yaml.safe_load(rendered["k3s-crowdsec-configmap.yaml"])["data"]["config.yaml"])
        self.assertEqual(config["api"]["client"]["credentials_path"], "/data/local_api_credentials.yaml")
        self.assertEqual(config["api"]["server"]["online_client"], {"credentials_path": "/data/online_api_credentials.yaml", "sharing": True})
        self.assertEqual(config["api"]["server"]["console_path"], "/data/console.yaml")
        self.assertEqual(config["db_config"]["db_path"], "/data/crowdsec.db")
        service = yaml.safe_load(rendered["k3s-crowdsec-service.yaml"])
        self.assertEqual(service["spec"]["clusterIP"], "10.43.0.70")
        self.assertEqual(service["spec"]["type"], "ClusterIP")

    def test_agent_owns_acquisition_and_never_has_capi_identity(self):
        rendered = render()
        config = yaml.safe_load(yaml.safe_load(rendered["k3s-crowdsec-agent-configmap.yaml"])["data"]["config.yaml"])
        self.assertNotIn("server", config["api"])
        self.assertEqual(config["config_paths"]["config_dir"], "/etc/crowdsec")
        self.assertEqual(config["config_paths"]["hub_dir"], "/etc/crowdsec/hub")
        self.assertNotIn("online_client", config["api"])
        self.assertTrue(config["prometheus"]["enabled"])
        self.assertEqual(config["prometheus"]["listen_addr"], "127.0.0.1")
        data = yaml.safe_load(rendered["k3s-crowdsec-agent-configmap.yaml"])["data"]
        acquisition = list(yaml.safe_load_all(data["acquis.yaml"]))
        self.assertEqual(acquisition[0]["labels"], {"type": "syslog"})
        self.assertEqual(acquisition[1]["labels"], {"type": "containerd", "program": "traefik"})
        self.assertIn("-no-api", data["start.sh"])
        self.assertIn("-no-capi", data["start.sh"])
        deployment = yaml.safe_load(rendered["k3s-crowdsec-agent-deployment.yaml"])
        secret = next(volume for volume in deployment["spec"]["template"]["spec"]["volumes"] if volume["name"] == "agent-credentials")
        self.assertEqual(secret["secret"]["secretName"], "bootstrap-crowdsec-agent-api")
        agent_text = yaml.safe_dump({name: text for name, text in rendered.items() if "agent" in name})
        self.assertNotIn("online_client", agent_text)
        self.assertNotIn("/data/online_api_credentials.yaml", agent_text)

    def test_host_paths_are_read_only_and_network_is_narrow(self):
        rendered = render()
        agent = yaml.safe_load(rendered["k3s-crowdsec-agent-deployment.yaml"])
        host_mount = next(mount for mount in agent["spec"]["template"]["spec"]["containers"][0]["volumeMounts"] if mount["name"] == "host-log")
        self.assertTrue(host_mount["readOnly"])
        self.assertEqual(agent["spec"]["template"]["spec"]["securityContext"]["supplementalGroups"], [4, 0])
        lapi_policy = yaml.safe_load(rendered["k3s-crowdsec-ciliumnetworkpolicy.yaml"])
        self.assertEqual(lapi_policy["spec"]["ingress"][0]["fromEntities"], ["host"])
        self.assertEqual(
            lapi_policy["spec"]["ingress"][1]["fromEndpoints"][0]["matchLabels"],
            {"app.kubernetes.io/name": "bootstrap-crowdsec-agent"},
        )
        self.assertNotIn("k3s-crowdsec-networkpolicy.yaml", rendered)
        host_policy = yaml.safe_load(rendered["k3s-crowdsec-ciliumnetworkpolicy.yaml"])
        self.assertEqual(host_policy["spec"]["ingress"][0]["toPorts"][0]["ports"], [{"port": "8080", "protocol": "TCP"}])
        agent_policy = yaml.safe_load(rendered["k3s-crowdsec-agent-networkpolicy.yaml"])
        self.assertNotIn("ingress", agent_policy["spec"])

    def test_invalid_profiles_fail_closed(self):
        for field, value in (
            ("lapi_cluster_ip", "127.0.0.1"),
            ("online_api", "true"),
            ("console", True),
            ("acquisition", ["auth", "unknown"]),
            ("namespace", "kube-system"),
        ):
            with self.subTest(field=field):
                candidate = profile()
                if field == "console":
                    candidate["online_api"] = False
                else:
                    candidate[field] = value
                with self.assertRaises(TraefikError):
                    prepare(candidate)

    def test_public_manifests_contain_no_credentials_or_docker_socket(self):
        rendered = render()
        text = "\n".join(rendered.values())
        self.assertNotIn("password", text.lower())
        self.assertNotIn("docker.sock", text)

    def test_startup_requires_preserved_state_instead_of_registering(self):
        lapi = (ROOT / "kubernetes/crowdsec/production-start.sh").read_text()
        agent = (ROOT / "kubernetes/crowdsec/agent-start.sh").read_text()
        self.assertIn('crowdsec -c "$config" -no-cs', lapi)
        self.assertIn("CAPI credentials are missing; refusing a new registration", lapi)
        self.assertIn("Console state is missing", lapi)
        self.assertIn("crowdsec -c", agent)
        self.assertIn("-no-capi", agent)
        self.assertNotIn("capi register", lapi)
        self.assertNotIn("bouncers add", lapi)

    def test_existing_host_role_has_staging_and_no_bootstrap_paths(self):
        vars_text = (ROOT / "ansible/roles/k3s_crowdsec/vars/main.yaml").read_text()
        tasks = (ROOT / "ansible/roles/k3s_crowdsec/tasks/main.yaml").read_text()
        verify = (ROOT / "ansible/roles/k3s_crowdsec/tasks/verify-resource.yaml").read_text()
        playbook = (ROOT / "ansible/playbooks/k3s-crowdsec.yaml").read_text()
        self.assertIn("k3s_crowdsec_start_enabled", vars_text)
        self.assertIn("k3s_crowdsec_existing_host", tasks)
        self.assertIn("k3s_crowdsec_input_dir", verify)
        self.assertNotIn("hostvars.localhost.bootstrap_input_dir", verify)
        self.assertIn("k3s_crowdsec_profile_defaults", playbook)
        self.assertIn("k3s_crowdsec_role_agent_credentials_file", playbook)
        self.assertIn("bind=127.0.0.1", (ROOT / "ansible/roles/k3s_crowdsec/templates/k3s-crowdsec-lapi-forward.service.j2").read_text())

    def test_agent_role_stages_secret_and_uses_dedicated_credentials(self):
        tasks = (ROOT / "ansible/roles/k3s_crowdsec_agent/tasks/main.yaml").read_text()
        self.assertIn("never reuse LAPI credentials", tasks)
        self.assertIn("k3s_crowdsec_agent_credentials_file", tasks)
        self.assertIn("agent-secret.yaml", tasks)
        self.assertIn("no_log: true", tasks)
        self.assertNotIn("k3s_crowdsec_key_result", tasks)

    def test_backup_target_is_sqlite_with_paired_identity_and_hub_state(self):
        target = backup_config.load_target("core/crowdsec")
        self.assertEqual(target["engine"], "sqlite")
        self.assertEqual(target["database"], "crowdsec/data/crowdsec.db")
        self.assertIn("data/local_api_credentials.yaml", target["paired_files"])
        self.assertIn("agent/etc/hub/.index.json", target["paired_files"])
        self.assertIn("agent/etc/acquis.yaml", target["paired_files"])

    def test_backup_export_reads_the_k3s_volume_layout(self):
        with tempfile.TemporaryDirectory(dir="/tmp/opencode") as directory:
            root = Path(directory)
            volumes = root / "volumes"
            data = volumes / "crowdsec/data"
            agent = volumes / "crowdsec/agent/etc"
            (agent / "hub").mkdir(parents=True)
            data.mkdir(parents=True)
            with contextlib.closing(sqlite3.connect(data / "crowdsec.db")) as connection:
                connection.execute("CREATE TABLE decisions (id INTEGER PRIMARY KEY)")
                connection.commit()
            for relative in (
                "data/local_api_credentials.yaml",
                "data/online_api_credentials.yaml",
                "data/console.yaml",
                "agent/etc/hub/.index.json",
                "agent/etc/acquis.yaml",
            ):
                path = volumes / "crowdsec" / relative
                path.parent.mkdir(parents=True, exist_ok=True)
                path.write_text("state\n")
            (agent / "hub/.index.json").write_text("{}\n")
            (agent / "acquis.yaml").write_text("filenames: []\n")
            result = backup_sqlite.export("core/crowdsec", backup_config.load_target("core/crowdsec"), volumes, root / "exports")
            self.assertTrue(result.is_dir())
            self.assertTrue((result / "database.sqlite3").is_file())
            backup_sqlite.verify_export(backup_config.load_target("core/crowdsec"), {}, result)
            manifest = json.loads((result / "manifest.json").read_text())
            self.assertEqual(manifest["database"], "crowdsec/data/crowdsec.db")
            self.assertIn("agent/etc/hub/.index.json", manifest["paired_files"])


class CrowdsecRestoreTests(unittest.TestCase):
    def make_checkpoint(self, root):
        etc = root / "etc"
        data = root / "data"
        (etc / "hub").mkdir(parents=True)
        (etc / "parsers").mkdir()
        data.mkdir()
        (etc / "hub/.index.json").write_text("{}\n")
        (etc / "parsers/example.yaml").write_text("name: example\n")
        (etc / "notifications").mkdir()
        (etc / "notifications/slack.yaml").write_text("webhook: synthetic-secret\n")
        (etc / "local_api_credentials.yaml").write_text("url: http://127.0.0.1:8080\nlogin: machine\npassword: secret\n")
        (etc / "online_api_credentials.yaml").write_text("url: https://api.example.invalid\nlogin: capi\npassword: secret\n")
        (etc / "console.yaml").write_text("share_context: false\n")
        (etc / "config.yaml").write_text("old: true\n")
        (data / "GeoLite2-City.mmdb").write_bytes(b"geo")
        with contextlib.closing(sqlite3.connect(data / "crowdsec.db")) as connection:
            connection.execute("CREATE TABLE decisions (id INTEGER PRIMARY KEY, value TEXT)")
            connection.execute("INSERT INTO decisions(value) VALUES ('synthetic')")
            connection.commit()
        manifest = {"version": 1, "container": "crowdsec"}
        for section in (etc, data):
            manifest[section.name] = [
                {"path": path.relative_to(section).as_posix(), "type": "file", "sha256": restore.sha256(path)}
                for path in sorted(section.rglob("*"))
                if path.is_file()
            ]
        (root / "manifest.json").write_text(json.dumps(manifest))

    def test_restore_permissions_keep_credentials_private_and_database_backup_readable(self):
        with tempfile.TemporaryDirectory(dir="/tmp/opencode") as directory:
            root = Path(directory)
            (root / "etc").mkdir()
            (root / "etc/hub").mkdir()
            (root / "etc/hub/.index.json").write_text("{}\n")
            (root / "crowdsec.db").write_text("db")
            (root / "local_api_credentials.yaml").write_text("secret")
            with patch.object(restore.os, "chown") as chown:
                restore.set_owner_and_modes(root, private_files={"crowdsec.db", "local_api_credentials.yaml"})
            self.assertEqual((root / "crowdsec.db").stat().st_mode & 0o777, 0o660)
            self.assertEqual((root / "local_api_credentials.yaml").stat().st_mode & 0o777, 0o600)
            self.assertEqual((root / "etc").stat().st_mode & 0o7777, 0o2770)
            self.assertTrue(any(call.args[1:] == (65532, 1000) for call in chown.call_args_list))

    def test_restore_populates_only_expected_claim_paths(self):
        with tempfile.TemporaryDirectory(dir="/tmp/opencode") as directory:
            root = Path(directory)
            staging = root / "export"
            self.make_checkpoint(staging)
            lapi = root / "lapi"
            agent = root / "agent"
            lapi.mkdir()
            agent.mkdir()
            with (
                patch.object(restore, "pvc_path", side_effect=[lapi, agent]),
                patch.object(restore.os, "geteuid", return_value=0),
                patch.object(restore, "set_owner_and_modes"),
            ):
                result = restore.restore_state(
                    staging,
                    "security-crowdsec",
                    "bootstrap-crowdsec",
                    "bootstrap-crowdsec-agent",
                    "/private/kubeconfig",
                    "default",
                    ["kubectl"],
                    apply=True,
                )
            self.assertTrue(result["apply"])
            self.assertTrue((lapi / "crowdsec.db").is_file())
            self.assertTrue((lapi / "local_api_credentials.yaml").is_file())
            self.assertTrue((lapi / "online_api_credentials.yaml").is_file())
            self.assertTrue((lapi / "console.yaml").is_file())
            self.assertTrue((lapi / "hub/.index.json").is_file())
            self.assertTrue((agent / "etc/hub/.index.json").is_file())
            self.assertTrue((agent / "etc/parsers/example.yaml").is_file())
            self.assertTrue((agent / "data/GeoLite2-City.mmdb").is_file())
            self.assertFalse((agent / "etc/local_api_credentials.yaml").exists())
            self.assertFalse((agent / "etc/notifications").exists())
            self.assertFalse((agent / "etc/config.yaml").exists())
            self.assertFalse((agent / "etc/acquis.yaml").exists())
            self.assertFalse((agent / "data/crowdsec.db").exists())
            restore.verify_sqlite(lapi / "crowdsec.db")

    def test_restore_refuses_different_prior_migration(self):
        with tempfile.TemporaryDirectory(dir="/tmp/opencode") as directory:
            root = Path(directory)
            staging = root / "export"
            self.make_checkpoint(staging)
            lapi = root / "lapi"
            agent = root / "agent"
            lapi.mkdir()
            agent.mkdir()
            (lapi / ".crowdsec-migration.json").write_text(json.dumps({"different": True}))
            with (
                patch.object(restore, "pvc_path", side_effect=[lapi, agent]),
                patch.object(restore.os, "geteuid", return_value=0),
                self.assertRaisesRegex(restore.MigrationError, "different CrowdSec migration"),
            ):
                restore.restore_state(
                    staging,
                    "security-crowdsec",
                    "bootstrap-crowdsec",
                    "bootstrap-crowdsec-agent",
                    "/private/kubeconfig",
                    "default",
                    ["kubectl"],
                    apply=True,
                )

    def test_preview_does_not_touch_cluster(self):
        with tempfile.TemporaryDirectory(dir="/tmp/opencode") as directory:
            root = Path(directory)
            staging = root / "export"
            self.make_checkpoint(staging)
            with patch.object(restore, "pvc_path") as path:
                result = restore.restore_state(
                    staging,
                    "security-crowdsec",
                    "bootstrap-crowdsec",
                    "bootstrap-crowdsec-agent",
                    "/private/kubeconfig",
                    "default",
                    ["kubectl"],
                    apply=False,
                )
            path.assert_not_called()
            self.assertFalse(result["apply"])


if __name__ == "__main__":
    unittest.main()
