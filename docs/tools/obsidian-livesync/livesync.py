#!/usr/bin/env python3
"""Use labctl settings for the CouchDB setup and sensitive LiveSync URI."""

import argparse
import base64
import json
import os
import re
import subprocess
import sys
import urllib.error
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parents[3]


def settings_handoff(action: str) -> int:
    labctl = str(ROOT / "scripts/labctl")
    command = [labctl, "config", "exec", "--profile", "localhost", "--stack", "database/couchdb"]
    for name in ("MYDOMAIN", "COUCHDB_USER", "COUCHDB_PASSWORD"):
        command.extend(("--name", name))
    if action == "setup-uri":
        command.extend(("--", labctl, "config", "exec", "--profile", "localhost", "--stack", "tools/obsidian"))
        for name in ("OBSIDIAN_LIVESYNC_DATABASE_NAME", "OBSIDIAN_LIVESYNC_PASSPHRASE"):
            command.extend(("--name", name))
    command.extend(("--", sys.executable, str(Path(__file__).resolve()), action, "--resolved"))
    return subprocess.run(command, check=False).returncode  # noqa: S603


def required(name: str) -> str:
    value = os.environ.get(name, "")
    if not value:
        raise ValueError(f"{name} is required")
    return value


def init_couchdb() -> None:
    domain, username, password = (required(name) for name in ("MYDOMAIN", "COUCHDB_USER", "COUCHDB_PASSWORD"))
    if not re.fullmatch(r"[A-Za-z0-9.-]+", domain):
        raise ValueError("Invalid domain")

    class NoRedirect(urllib.request.HTTPRedirectHandler):
        def redirect_request(self, req, fp, code, msg, headers, newurl):  # noqa: PLR0913, PLR0917 -- urllib override
            return None

    opener = urllib.request.build_opener(NoRedirect())
    authorization = base64.b64encode(f"{username}:{password}".encode()).decode("ascii")
    requests = [
        (
            "POST",
            "/_cluster_setup",
            {"action": "enable_single_node", "username": username, "password": password, "bind_address": "0.0.0.0", "port": 5984, "singlenode": True},  # noqa: S104 -- preserves CouchDB setup
        ),
        ("PUT", "/_node/nonode@nohost/_config/chttpd/require_valid_user", "true"),
        ("PUT", "/_node/nonode@nohost/_config/chttpd_auth/require_valid_user", "true"),
        ("PUT", "/_node/nonode@nohost/_config/httpd/WWW-Authenticate", 'Basic realm="couchdb"'),
        ("PUT", "/_node/nonode@nohost/_config/httpd/enable_cors", "true"),
        ("PUT", "/_node/nonode@nohost/_config/chttpd/enable_cors", "true"),
        ("PUT", "/_node/nonode@nohost/_config/chttpd/max_http_request_size", "4294967296"),
        ("PUT", "/_node/nonode@nohost/_config/couchdb/max_document_size", "50000000"),
        ("PUT", "/_node/nonode@nohost/_config/cors/credentials", "true"),
        ("PUT", "/_node/nonode@nohost/_config/cors/origins", "app://obsidian.md,capacitor://localhost,http://localhost"),
    ]
    for method, path, body in requests:
        request = urllib.request.Request(
            f"https://couchdb.{domain}{path}",
            data=json.dumps(body).encode(),
            headers={"Authorization": f"Basic {authorization}", "Content-Type": "application/json"},
            method=method,
        )
        # Do not log response bodies or errors: they can contain credentials.
        try:
            with opener.open(request, timeout=30):
                pass
        except urllib.error.HTTPError as error:
            if method != "POST" or path != "/_cluster_setup" or error.code != 400:
                raise
            try:
                response = json.loads(error.read(4096))
            except (ValueError, UnicodeDecodeError):
                raise error from None
            if not isinstance(response, dict) or response.get("error") != "bad_request" or response.get("reason") != "Cluster is already finished":
                raise
            error.close()
    print("CouchDB LiveSync configuration submitted.")


def setup_uri() -> int:
    env = dict(os.environ)
    if not re.fullmatch(r"[A-Za-z0-9.-]+", required("MYDOMAIN")):
        raise ValueError("Invalid domain")
    env.update(
        hostname=f"https://couchdb.{required('MYDOMAIN')}",
        database=required("OBSIDIAN_LIVESYNC_DATABASE_NAME"),
        passphrase=required("OBSIDIAN_LIVESYNC_PASSPHRASE"),
        username=required("COUCHDB_USER"),
        password=required("COUCHDB_PASSWORD"),
    )
    script = Path(__file__).resolve().with_name("generate-setupuri.ts")
    command = ["docker", "run", "--rm", "-it"]
    for name in ("hostname", "database", "passphrase", "username", "password"):
        command.extend(("-e", name))
    command.extend(("-v", f"{script}:/app/generate-setupuri.ts", "denoland/deno:latest", "run", "-A", "/app/generate-setupuri.ts"))
    print("The generated setup URI contains credentials; keep it private.", file=sys.stderr)
    return subprocess.run(command, env=env, check=False).returncode  # noqa: S603


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("action", choices=("init-couchdb", "setup-uri"))
    parser.add_argument("--resolved", action="store_true", help=argparse.SUPPRESS)
    args = parser.parse_args()
    try:
        if not args.resolved:
            return settings_handoff(args.action)
        if args.action == "init-couchdb":
            init_couchdb()
            return 0
        return setup_uri()
    except (ValueError, OSError, urllib.error.URLError):
        print("LiveSync command failed; private diagnostics withheld.", file=sys.stderr)
        return 1


if __name__ == "__main__":
    sys.exit(main())
