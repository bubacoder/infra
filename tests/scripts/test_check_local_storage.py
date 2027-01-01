"""Exercise the local storage gate on disposable directories and synthetic mounts."""

# ruff: noqa: PT009

import os
import tempfile
import unittest
from contextlib import redirect_stderr, redirect_stdout
from io import StringIO
from pathlib import Path
from unittest.mock import patch

from scripts import check_local_storage as storage

UUID = "11111111-1111-1111-1111-111111111111"


class LocalStorageTests(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name).resolve()
        self.directory = self.root / "database"
        self.marker = self.directory / "PG_VERSION"
        self.mount = {"id": 51, "uuid": UUID, "target": str(self.root), "fstype": "btrfs", "fsroot": "/@data", "vfs-options": "rw,noatime"}

    def run_check(self, marker="PG_VERSION", uid=None):
        args = [
            str(self.directory),
            "--marker",
            marker,
            "--mountpoint",
            str(self.root),
            "--fstype",
            "btrfs",
            "--fsroot",
            "/@data",
            "--uuid",
            UUID,
            "--uid",
            str(os.getuid() if uid is None else uid),
            "--gid",
            str(os.getgid()),
        ]
        output = StringIO()
        with redirect_stdout(output), redirect_stderr(output):
            code = storage.main(args)
        self.assertNotIn(str(self.root), output.getvalue())
        return code

    def test_missing_empty_delayed_and_replaced(self):
        with patch.object(storage, "mount_for", return_value=self.mount):
            self.assertEqual(self.run_check(), 1)
            self.assertFalse(self.directory.exists())
            self.directory.mkdir(mode=0o700)
            self.assertEqual(self.run_check(), 1)
            self.assertEqual(list(self.directory.iterdir()), [])
            self.marker.touch()
            self.assertEqual(self.run_check(), 1)
            self.marker.write_text("17\n")
            self.assertEqual(self.run_check(), 0)
            self.assertEqual(self.run_check(uid=os.getuid() + 1), 1)
            self.directory.chmod(0o500)
            self.addCleanup(self.directory.chmod, 0o700)
            self.assertEqual(self.run_check(), 1)
            self.assertEqual(self.marker.read_text(), "17\n")

    def test_wrong_mount_or_unavailable_identity(self):
        self.directory.mkdir(mode=0o700)
        self.marker.write_text("17\n")
        for change in (
            {"uuid": None},
            {"uuid": "00000000-0000-0000-0000-000000000001"},
            {"target": "/"},
            {"fsroot": "/@other"},
            {"fstype": "ext4"},
            {"vfs-options": "ro"},
            {},
        ):
            mount = self.mount | change if change else {}
            with self.subTest(change=change), patch.object(storage, "mount_for", return_value=mount):
                self.assertEqual(self.run_check(), 1)
        with patch.object(storage, "mount_for", side_effect=[self.mount, self.mount | {"id": 52}]):
            self.assertEqual(self.run_check(), 1)
        self.assertEqual(self.marker.read_text(), "17\n")

    def test_marker_cannot_escape_or_redirect(self):
        self.directory.mkdir(mode=0o700)
        other = self.root / "other"
        other.write_text("17\n")
        self.marker.symlink_to(other)
        with patch.object(storage, "mount_for", return_value=self.mount):
            for marker in ("../other", str(other), "PG_VERSION", "."):
                with self.subTest(marker=marker):
                    self.assertEqual(self.run_check(marker), 1)
