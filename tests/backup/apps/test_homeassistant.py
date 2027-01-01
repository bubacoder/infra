"""Check native Home Assistant recovery artifacts and fail-closed publication."""

# ruff: noqa: PT009, PT027

import contextlib
import io
import json
import sqlite3
import tarfile
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from scripts.backup import runner
from scripts.backup.apps import homeassistant as backup_homeassistant
from scripts.backup.common import BackupError


class HomeAssistantBackupTests(unittest.TestCase):
    def setUp(self) -> None:
        self.temporary = tempfile.TemporaryDirectory()
        self.root = Path(self.temporary.name)
        self.export_root = self.root / "exports"
        self.archive = self.root / "native.tar"
        self.required = ["data/configuration.yaml", "data/.storage/auth", "data/home-assistant_v2.db"]
        self.target = {
            "engine": "homeassistant",
            "data": "homeassistant",
            "token_file": "secrets/homeassistant/backup-token",
            "required_files": self.required,
        }

    def tearDown(self) -> None:
        self.temporary.cleanup()

    def make_backup(self, *, omit_auth: bool = False, protected: bool = False) -> None:
        database = self.root / "recorder.db"
        with contextlib.closing(sqlite3.connect(database)) as connection, connection:
            connection.execute("CREATE TABLE IF NOT EXISTS states (id integer)")
            connection.execute("INSERT INTO states VALUES (1)")
        files = {"data/configuration.yaml": b"default_config:\n", "data/home-assistant_v2.db": database.read_bytes()}
        if not omit_auth:
            files["data/.storage/auth"] = b'{"data": {"users": []}}'
        payload = io.BytesIO()
        with tarfile.open(fileobj=payload, mode="w:gz") as tar:
            for name, contents in files.items():
                member = tarfile.TarInfo(name)
                member.size = len(contents)
                tar.addfile(member, io.BytesIO(contents))
        metadata = {"slug": "fixture", "protected": protected, "homeassistant": {"exclude_database": False, "version": "2026.9.3"}}
        with tarfile.open(self.archive, "w") as tar:
            for name, contents in {"./backup.json": json.dumps(metadata).encode(), "./homeassistant.tar.gz": payload.getvalue()}.items():
                member = tarfile.TarInfo(name)
                member.size = len(contents)
                tar.addfile(member, io.BytesIO(contents))

    def test_native_archive_produces_standalone_recorder_and_private_export(self) -> None:
        self.make_backup()
        with patch.object(backup_homeassistant, "create_backup", return_value=self.archive):
            export = backup_homeassistant.export("automation/homeassistant", self.target, self.root, self.export_root)
        self.assertFalse(self.archive.exists())
        self.assertEqual({p.name for p in export.iterdir()}, {"homeassistant.tar", "database.sqlite3", "manifest.json"})
        self.assertEqual(runner.verify_latest("automation/homeassistant", self.target, self.root, self.export_root), export)
        self.assertEqual(export.stat().st_mode & 0o777, 0o700)
        self.assertEqual((export / "homeassistant.tar").stat().st_mode & 0o777, 0o600)

    def test_missing_auth_or_encrypted_backup_never_publishes_and_preserves_native(self) -> None:
        for arguments in ({"omit_auth": True}, {"protected": True}):
            self.make_backup(**arguments)
            with patch.object(backup_homeassistant, "create_backup", return_value=self.archive), self.assertRaises(BackupError):
                backup_homeassistant.export("automation/homeassistant", self.target, self.root, self.export_root)
            self.assertTrue(self.archive.exists())
            self.assertEqual([p.name for p in (self.export_root / "automation-homeassistant").iterdir()], [".lock"])

    def test_token_permissions_are_checked_before_any_api_call(self) -> None:
        token = self.root / "token"
        token.write_text("fixture-not-a-real-token")
        token.chmod(0o644)
        with (
            patch.object(backup_homeassistant.urllib.request, "urlopen") as request,
            self.assertRaises(backup_homeassistant.HomeAssistantBackupError),
        ):
            backup_homeassistant.create_backup(self.root, token)
        request.assert_not_called()

    def test_missing_token_fails_before_api_call(self) -> None:
        with (
            patch.object(backup_homeassistant.urllib.request, "urlopen") as request,
            self.assertRaisesRegex(BackupError, "administrator long-lived token"),
            patch.object(backup_homeassistant, "ROOT", self.root),
        ):
            backup_homeassistant.export("automation/homeassistant", self.target, self.root, self.export_root, "test")
        request.assert_not_called()

    def test_kubernetes_runtime_uses_forwarded_api(self) -> None:
        from scripts.backup.runtime import use_runtime  # noqa: PLC0415

        self.make_backup()
        target = {**self.target, "container": "homeassistant"}

        class FakeRuntime:
            kind = "kubernetes"

            @contextlib.contextmanager
            def tunnel(self, container, port):
                self.container = container
                self.port = port
                yield "http://127.0.0.1:18123"

        runtime = FakeRuntime()
        with (
            use_runtime(runtime),
            patch.object(backup_homeassistant, "create_backup", return_value=self.archive) as create,
        ):
            export = backup_homeassistant.export("automation/homeassistant", target, self.root, self.export_root)
        self.assertTrue(export.is_dir())
        self.assertEqual((runtime.container, runtime.port), ("homeassistant", 8123))
        self.assertEqual(create.call_args.args[2], "http://127.0.0.1:18123")
