"""Rehearse the shared PostgreSQL entrypoint on disposable storage."""

# ruff: noqa: PT009 -- unittest assertions remain active with optimized Python
import os
import shutil
import subprocess
import unittest
from pathlib import Path

import yaml

STACK = Path(__file__).resolve().parents[2] / "docker/database/postgresql"
SERVICE = yaml.safe_load((STACK / "postgresql.yaml").read_text())["services"]["postgresql"]


class PostgreSQLStorageTests(unittest.TestCase):
    def test_existing_directory_and_no_kubernetes_bootstrap(self):
        data = next(v for v in SERVICE["volumes"] if isinstance(v, dict) and v["target"] == "/var/lib/postgresql")
        self.assertIs(data["bind"]["create_host_path"], False)
        self.assertNotIn("depends_on", SERVICE)
        self.assertIn("POSTGRES_COMPOSE_MODE", SERVICE["x-kubernetes"]["omitEnvironment"])
        self.assertIn("POSTGRES_SYSTEM_IDENTIFIER", SERVICE["environment"])

    @unittest.skipUnless(os.environ.get("RUN_POSTGRES_STORAGE_DRILL") == "1", "requires local Docker and cached PostgreSQL image")
    def test_isolated_startup(self):
        docker = shutil.which("docker")
        if not docker:
            self.fail("Docker executable not found")
        guard = STACK / "config/check-storage.sh"
        target = next(v.split(":")[1] for v in SERVICE["volumes"] if isinstance(v, str) and v.startswith("./config/check-storage.sh:"))
        subprocess.run(  # noqa: S603 -- Only the tracked guard is mounted; data lives in private tmpfs.
            [
                docker,
                "run",
                "--rm",
                "--pull=never",
                "--network=none",
                "--security-opt=no-new-privileges",
                "--memory=512m",
                "--tmpfs=/var/lib/postgresql:rw,nosuid,nodev,size=256m",
                f"--mount=type=bind,src={guard},dst={target},readonly",
                "--entrypoint=/bin/bash",
                SERVICE["image"],
                "-euc",
                DRILL,
                "drill",
                *SERVICE["entrypoint"],
                *SERVICE["command"],
            ],
            check=True,
            timeout=60,
        )


DRILL = r"""
guard=("$@")
reject() {
    local rc=0
    timeout 5 "${guard[@]}" > /tmp/result 2>&1 || rc=$?
    [[ $rc == 1 ]] && grep -Fq "PostgreSQL storage check failed: $1" /tmp/result || {
        echo "Expected rejection: $1" >&2
        exit 1
    }
}
start() {
    "${guard[@]}" >/tmp/startup 2>&1 &
    pid=$!
    for i in {1..100}; do
        kill -0 "$pid"
        if pg_isready -q -h 127.0.0.1 -U postgres; then return; fi
        sleep .1
    done
    exit 1
}
stop() {
    kill -INT "$pid"
    wait "$pid"
}
reject "missing system identifier"
export POSTGRES_SYSTEM_IDENTIFIER=1
reject "unverified host storage path"
export POSTGRES_HOST_DATA=/run/infra-postgresql/data
reject "missing or redirected data"
[[ -z $(ls -A /var/lib/postgresql) ]]
unset POSTGRES_SYSTEM_IDENTIFIER
export POSTGRES_COMPOSE_MODE=initialize
export POSTGRES_PASSWORD_FILE=/tmp/password
head -c 32 /dev/urandom | base64 > "$POSTGRES_PASSWORD_FILE"
start
sql=(psql -XAt -U postgres -v ON_ERROR_STOP=1)
pin=$("${sql[@]}" -c 'SELECT system_identifier FROM pg_control_system()')
"${sql[@]}" -c 'CREATE TABLE proof AS SELECT 17 AS value'
stop
reject "initialization requires an empty parent"
unset POSTGRES_COMPOSE_MODE
export POSTGRES_SYSTEM_IDENTIFIER=1
reject "wrong cluster"
export POSTGRES_SYSTEM_IDENTIFIER=$pin
chmod 755 "$PGDATA"
reject "unexpected data directory owner"
chmod 700 "$PGDATA"
mv "$PGDATA/PG_VERSION" "$PGDATA/saved"
ln -s saved "$PGDATA/PG_VERSION"
reject "missing or redirected cluster metadata"
mv -T "$PGDATA/saved" "$PGDATA/PG_VERSION"
start
reject "storage lock unavailable"
[[ $("${sql[@]}" -c 'SELECT value FROM proof') == 17 ]]
stop
"""
