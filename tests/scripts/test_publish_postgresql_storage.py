"""Verify publication on private directories without mount privileges."""

# ruff: noqa: PT009, PT027
import argparse
import os
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch
from uuid import UUID

from scripts import publish_postgresql_storage as pg


class PostgreSQLPublicationTests(unittest.TestCase):
    def setUp(self):
        private = tempfile.TemporaryDirectory()
        self.addCleanup(private.cleanup)
        self.root = Path(private.name).resolve()
        self.source = self.root / "source"
        self.data = self.source / "18/docker"
        self.gate = self.root / "run/infra-postgresql"
        self.gate.parent.mkdir()
        self.args = argparse.Namespace(
            directory=self.data, mountpoint=self.root, fstype="ext4", fsroot="/", uuid=UUID(int=1), uid=os.getuid(), gid=os.getgid()
        )
        fd = os.open(self.root, os.O_DIRECTORY)
        try:
            mount = pg.mount_id(fd)
        finally:
            os.close(fd)
        self.meta = {"id": mount, "target": str(self.root), "fstype": "ext4", "fsroot": "/", "uuid": str(self.args.uuid), "vfs-options": "rw"}
        self.enterContext(patch.object(pg, "GATE", self.gate))
        self.runtime = {"id": 1000001, "fstype": "tmpfs"}
        self.mount = self.enterContext(patch.object(pg.storage, "mount_for", side_effect=self.lookup))
        self.bind = self.enterContext(patch.object(pg, "bind"))

    def lookup(self, path):
        return self.runtime if path.is_relative_to(self.gate.parent) else self.meta

    def populate(self):
        self.data.mkdir(parents=True, mode=0o700)
        for name in ("global", "base", "pg_wal", "pg_tblspc"):
            (self.data / name).mkdir()
        (self.data / "PG_VERSION").write_bytes(b"18\n")
        (self.data / "global/pg_control").write_bytes(b"fixture")

    def reject(self):
        with self.assertRaises((ValueError, OSError)):
            pg.publish(self.args)
        self.bind.assert_not_called()

    def test_delayed_mount_empty_and_valid_restart(self):
        self.reject()
        self.assertFalse(self.source.exists())
        self.data.mkdir(parents=True)
        self.reject()
        self.assertEqual(list(self.data.iterdir()), [])
        self.data.rmdir()
        self.populate()
        self.assertFalse(self.gate.exists())

        def verify(fd, target):
            self.assertTrue(os.path.samestat(os.fstat(fd), self.source.stat()))
            self.assertEqual(target, self.gate / "data")
            self.assertEqual(list(target.iterdir()), [])

        self.bind.side_effect = verify
        pg.publish(self.args)
        self.bind.assert_called_once()
        self.bind.reset_mock()
        # A reboot loses /run. The source must pass fresh checks before publication.
        (self.gate / "data").rmdir()
        self.gate.rmdir()
        (self.data / "global/pg_control").write_bytes(b"")
        self.reject()
        self.assertFalse(self.gate.exists())

    def test_wrong_identity_read_only_nested_and_redirected_storage(self):
        self.populate()
        for change in ({"uuid": None}, {"uuid": str(UUID(int=2))}, {"fsroot": "/other"}, {"vfs-options": "ro"}, {"target": "/"}):
            with self.subTest(change=change), patch.dict(self.meta, change):
                self.reject()
        for other in (self.source, self.data, self.data / "global/pg_control", self.data / "pg_wal"):
            with self.subTest(other=other):
                self.mount.side_effect = lambda path, other=other: self.meta | {"id": self.meta["id"] + int(path == other)}
                self.reject()
        self.mount.side_effect = self.lookup
        self.data.chmod(0o755)
        self.reject()
        self.data.chmod(0o700)
        (self.data / "pg_wal").rmdir()
        (self.data / "pg_wal").symlink_to(self.data / "base")
        self.reject()
        self.assertFalse(self.gate.exists())

    def test_refuse_hidden_database_mount_or_external_tablespace(self):
        self.populate()
        nested = os.fsencode(self.data / "base/123")
        with patch.object(Path, "read_bytes", return_value=b"123 10 8:1 / " + nested + b" rw - ext4 /dev/example rw\n"):
            self.reject()
        (self.data / "pg_tblspc/123").symlink_to(self.root)
        self.reject()
        self.assertFalse(self.gate.exists())

    def test_foreign_target_is_not_overmounted(self):
        self.populate()
        target = self.gate / "data"
        self.gate.mkdir(mode=0o700)
        target.symlink_to(self.source)
        self.reject()
        target.unlink()
        target.mkdir()
        foreign = target / "foreign"
        foreign.write_bytes(b"preserve")
        self.reject()
        self.assertEqual(foreign.read_bytes(), b"preserve")
        foreign.unlink()
        with patch.dict(self.runtime, fstype="ext4"):
            self.reject()
        self.mount.side_effect = lambda path: self.meta if path == target else self.lookup(path)
        self.reject()
