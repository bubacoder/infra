"""Offline tests for LiveSync configuration and credential handling."""

# ruff: noqa: PT009, PT027

import importlib.util
import io
import json
import os
import unittest
import urllib.error
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import MagicMock, patch

PATH = Path(__file__).resolve().parents[2] / "docs/tools/obsidian-livesync/livesync.py"
SPEC = importlib.util.spec_from_file_location("livesync_settings", PATH)
livesync = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(livesync)


class LiveSyncSettingsTests(unittest.TestCase):
    def setUp(self):
        self.env = {
            "MYDOMAIN": "example.invalid",
            "COUCHDB_USER": "synthetic-user",
            "COUCHDB_PASSWORD": "synthetic-password",
            "OBSIDIAN_LIVESYNC_DATABASE_NAME": "synthetic-db",
            "OBSIDIAN_LIVESYNC_PASSPHRASE": "synthetic-passphrase",
        }

    def test_setup_uri_passes_names_not_secret_values_in_arguments(self):
        with (
            patch.dict(os.environ, self.env, clear=True),
            patch.object(livesync.subprocess, "run", return_value=SimpleNamespace(returncode=0)) as run,
        ):
            if livesync.setup_uri() != 0:
                self.fail("setup URI command failed")
        args = run.call_args.args[0]
        if any(value in args for value in self.env.values()):
            self.fail("private values were placed in process arguments")
        if not {"username", "password", "passphrase"}.issubset(args):
            self.fail("environment variable names are missing")

    def test_couchdb_requests_contain_correct_json_and_no_process_arguments(self):
        opener = MagicMock()
        opener.open.return_value.__enter__.return_value = MagicMock()
        with patch.dict(os.environ, self.env, clear=True), patch.object(livesync.urllib.request, "build_opener", return_value=opener):
            livesync.init_couchdb()
        calls = opener.open.call_args_list
        if len(calls) != 10:
            self.fail("expected the ten CouchDB operations")
        request = calls[0].args[0]
        body = json.loads(request.data)
        if body["password"] != self.env["COUCHDB_PASSWORD"] or request.get_method() != "POST":
            self.fail("cluster setup request did not preserve credentials and method")
        if calls[-1].args[0].full_url != "https://couchdb.example.invalid/_node/nonode@nohost/_config/cors/origins":
            self.fail("unexpected final endpoint")

    def test_invalid_domain_stops_before_network(self):
        with (
            patch.dict(os.environ, dict(self.env, MYDOMAIN="evil.invalid/other"), clear=True),
            patch.object(livesync.urllib.request, "build_opener") as opener,
            self.assertRaises(ValueError),  # noqa: PT027
        ):
            livesync.init_couchdb()
        if opener.called:
            self.fail("invalid domain reached network setup")

    def test_already_finished_setup_continues_configuration(self):
        error = urllib.error.HTTPError(
            "https://example.invalid/_cluster_setup",
            400,
            "Bad Request",
            {},
            io.BytesIO(b'{"error":"bad_request","reason":"Cluster is already finished"}'),
        )
        opener = MagicMock()
        opener.open.side_effect = [error] + [MagicMock() for _ in range(9)]
        with patch.dict(os.environ, self.env, clear=True), patch.object(livesync.urllib.request, "build_opener", return_value=opener):
            livesync.init_couchdb()
        self.assertEqual(opener.open.call_count, 10)

    def test_other_http_errors_are_not_suppressed(self):
        cases = [
            (400, b'{"error":"bad_request","reason":"other"}', 0),
            (401, b'{"error":"bad_request","reason":"Cluster is already finished"}', 0),
            (400, b"not json", 0),
            (400, b'{"error":"bad_request","reason":"Cluster is already finished"}', 1),
        ]
        for status, body, successful_calls in cases:
            with self.subTest(status=status, body=body, successful_calls=successful_calls):
                error = urllib.error.HTTPError("https://example.invalid", status, "error", {}, io.BytesIO(body))
                opener = MagicMock()
                opener.open.side_effect = [MagicMock()] * successful_calls + [error]
                with (
                    patch.dict(os.environ, self.env, clear=True),
                    patch.object(livesync.urllib.request, "build_opener", return_value=opener),
                    self.assertRaises(urllib.error.HTTPError),
                ):
                    livesync.init_couchdb()
                error.close()
