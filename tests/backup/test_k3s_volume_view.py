"""K3s local-path view discovery, target derivation and bind management."""

# ruff: noqa: PT009, PT027

from collections import Counter
from pathlib import Path
from unittest.mock import patch

from scripts.backup import k3s_volume_view
from tests.backup.support import BackupTestCase


class K3sVolumeViewTests(BackupTestCase):
    def test_targets_are_derived_from_namespace_and_mounts(self):
        self.assertEqual(
            k3s_volume_view.derive_target("automation-homeassistant", "data-x", ["/config"], Counter({"automation-homeassistant": 1})),
            "homeassistant",
        )
        self.assertEqual(
            k3s_volume_view.derive_target("security-crowdsec", "data-x", ["/data"], Counter({"security-crowdsec": 2})),
            "crowdsec/data",
        )
        self.assertEqual(
            k3s_volume_view.derive_target("security-crowdsec", "agent-x", ["/etc/crowdsec"], Counter({"security-crowdsec": 2})),
            "crowdsec/agent",
        )
        self.assertEqual(
            k3s_volume_view.derive_target("security-crowdsec", "agent-x", ["/var/lib/crowdsec/data"], Counter({"security-crowdsec": 2})),
            "crowdsec/agent",
        )
        self.assertEqual(
            k3s_volume_view.derive_target("core-authentik", "data-x", ["/var/lib/postgresql/data"], Counter({"core-authentik": 4})),
            "authentik/postgresql",
        )
        self.assertEqual(
            k3s_volume_view.derive_target("tools-mattermost", "data-x", ["/mattermost/client/plugins"], Counter({"tools-mattermost": 6})),
            "mattermost/client-plugins",
        )
        self.assertEqual(
            k3s_volume_view.derive_target("observability", "observability-loki", ["/data"], Counter({"observability": 3})),
            "observability/observability-loki",
        )

    def test_apply_creates_targets_and_mounts_each_entry(self):
        source_dir = self.root / "source-dir"
        source_file = self.root / "source-file"
        source_dir.mkdir(exist_ok=True)
        source_file.write_text("config")
        entries = [
            {"source": str(source_dir), "target": "app/data", "type": "dir"},
            {"source": str(source_file), "target": "app/config.yml", "type": "file"},
        ]
        with (
            patch.object(k3s_volume_view.os, "geteuid", return_value=0),
            patch.object(k3s_volume_view.shutil, "which", return_value="/bin/mount"),
            patch.object(k3s_volume_view.subprocess, "run") as run,
        ):
            root = self.root / "view"
            changed = k3s_volume_view.apply(root, entries, prune=False)
        self.assertEqual(changed, 2)
        self.assertTrue((root / "app/data").is_dir())
        self.assertTrue((root / "app/config.yml").is_file())
        self.assertEqual(run.call_count, 2)
        self.assertEqual(run.call_args_list[0].args[0], ["/bin/mount", "--bind", str(source_dir), str(root / "app/data")])
        self.assertEqual(run.call_args_list[1].args[0], ["/bin/mount", "--bind", str(source_file), str(root / "app/config.yml")])

    def test_runtime_only_entries_are_not_written_to_fstab(self):
        entries = [
            {"source": str(self.root), "target": "boot-data", "boot": True},
            {"source": str(self.root), "target": "runtime/data", "boot": False},
        ]
        lines = k3s_volume_view.fstab_lines(self.root / "view", entries)
        self.assertEqual(len(lines), 1)
        self.assertIn("boot-data", lines[0])
        self.assertNotIn("runtime/data", lines[0])

    def test_dynamic_claims_are_discovered_and_annotated(self):
        storage = self.root / "storage"
        (storage / "pvc-live_tools-demo_data-x").mkdir(parents=True)
        cache = self.root / "cache.json"
        inventory = (
            {("tools-demo", "data-x"): "pvc-live"},
            {},
            Counter({"tools-demo": 1}),
            {("tools-demo", "data-x"): ["/config"]},
        )
        with (
            patch.object(k3s_volume_view, "K3S_STORAGE_ROOT", storage),
            patch.object(k3s_volume_view, "HOST_ENTRIES", ()),
            patch.object(k3s_volume_view, "kubernetes_inventory", return_value=inventory),
            patch.object(k3s_volume_view, "volume_root", return_value=self.root / "view"),
            patch.object(k3s_volume_view, "annotate_pvcs") as annotate,
        ):
            _, entries = k3s_volume_view.build_entries(cache, mutate=True)
        self.assertEqual([(entry["namespace"], entry["claim"], entry["target"]) for entry in entries], [("tools-demo", "data-x", "demo")])
        annotate.assert_called_once_with([("tools-demo", "data-x", "demo")])
        self.assertEqual(cache.read_text(), '{\n  "tools-demo/data-x": "demo"\n}\n')

    def test_annotations_and_cache_cover_scaled_down_claims(self):
        storage = self.root / "storage"
        (storage / "pvc-live_tools-demo_data-x").mkdir(parents=True)
        cache = self.root / "cache.json"
        cache.write_text('{"tools-demo/data-x": "cached-target"}\n')
        for annotations, expected in (({}, "cached-target"), ({"backup-target": "annotated-target"}, "annotated-target")):
            with self.subTest(expected=expected):
                inventory = (
                    {("tools-demo", "data-x"): "pvc-live"},
                    {("tools-demo", "data-x"): annotations},
                    Counter({"tools-demo": 1}),
                    {},
                )
                with (
                    patch.object(k3s_volume_view, "K3S_STORAGE_ROOT", storage),
                    patch.object(k3s_volume_view, "HOST_ENTRIES", ()),
                    patch.object(k3s_volume_view, "kubernetes_inventory", return_value=inventory),
                    patch.object(k3s_volume_view, "volume_root", return_value=self.root / "view"),
                ):
                    _, entries = k3s_volume_view.build_entries(cache, mutate=False)
                self.assertEqual(entries[0]["target"], expected)

    def test_excluded_claims_are_omitted(self):
        storage = self.root / "storage"
        (storage / "pvc-old_tools-demo_data-old").mkdir(parents=True)
        inventory = (
            {("tools-demo", "data-old"): "pvc-old"},
            {("tools-demo", "data-old"): {"backup-exclude": "true"}},
            Counter({"tools-demo": 1}),
            {},
        )
        with (
            patch.object(k3s_volume_view, "K3S_STORAGE_ROOT", storage),
            patch.object(k3s_volume_view, "HOST_ENTRIES", ()),
            patch.object(k3s_volume_view, "kubernetes_inventory", return_value=inventory),
            patch.object(k3s_volume_view, "volume_root", return_value=self.root / "view"),
        ):
            _, entries = k3s_volume_view.build_entries(self.root / "cache.json", mutate=False)
        self.assertEqual(entries, [])

    def test_duplicate_targets_fail_closed(self):
        storage = self.root / "storage"
        for claim in ("data-a", "data-b"):
            (storage / f"pvc-live_tools-demo_{claim}").mkdir(parents=True)
        inventory = (
            {("tools-demo", "data-a"): "pvc-live", ("tools-demo", "data-b"): "pvc-live"},
            {},
            Counter({"tools-demo": 2}),
            {("tools-demo", "data-a"): ["/config"], ("tools-demo", "data-b"): ["/config"]},
        )
        with (
            patch.object(k3s_volume_view, "K3S_STORAGE_ROOT", storage),
            patch.object(k3s_volume_view, "HOST_ENTRIES", ()),
            patch.object(k3s_volume_view, "kubernetes_inventory", return_value=inventory),
            patch.object(k3s_volume_view, "volume_root", return_value=self.root / "view"),
            self.assertRaisesRegex(k3s_volume_view.ViewError, "Duplicate backup target"),
        ):
            k3s_volume_view.build_entries(self.root / "cache.json", mutate=False)

    def test_boot_unit_orders_view_before_docker(self):
        unit = Path(__file__).resolve().parents[2] / "ansible/playbooks/templates/k3s-volume-view.service.j2"
        text = unit.read_text()
        self.assertIn("Before=docker.service", text)
        self.assertIn("RequiredBy=docker.service", text)
        self.assertIn("K3S_VOLUME_VIEW_RETRY_SECONDS=300", text)

    def test_kopia_ui_forward_is_host_only(self):
        unit = Path(__file__).resolve().parents[2] / "ansible/playbooks/templates/k3s-kopia-ui-forward.service.j2"
        text = unit.read_text()
        self.assertIn("bind={{ k3s_kopia_ui_forward_bind }}", text)
        self.assertIn("TCP:127.0.0.1:{{ k3s_kopia_ui_forward_port }}", text)
        self.assertNotIn("0.0.0.0", text)  # noqa: S104 -- verify the listener never binds all interfaces

    def test_stale_mounts_are_pruned(self):
        root = self.root / "view"
        stale, keep = root / "stale", root / "keep"
        stale.mkdir(parents=True)
        keep.mkdir(parents=True)
        entries = [{"source": str(self.root), "target": "keep"}]
        findmnt = self.root / "findmnt"
        umount = self.root / "umount"
        findmnt.write_text("#!/bin/sh\n")
        umount.write_text("#!/bin/sh\n")
        with (
            patch.object(k3s_volume_view.shutil, "which", side_effect=lambda name: str(findmnt if name == "findmnt" else umount)),
            patch.object(k3s_volume_view.subprocess, "run") as run,
        ):
            run.return_value.stdout = f"{stale}\n{keep}\n"
            changed = k3s_volume_view.prune_stale(root, entries)
        self.assertEqual(changed, 1)
        self.assertFalse(stale.exists())
        self.assertTrue(keep.exists())
        self.assertEqual(run.call_args_list[1].args[0], [str(umount), str(stale)])
