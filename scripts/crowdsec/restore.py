"""Restore a retained CrowdSec cutover checkpoint to inactive K3s claims."""

import argparse
import contextlib
import hashlib
import json
import os
import shutil
import sqlite3
import subprocess
import sys
from pathlib import Path, PurePosixPath

K3S_STORAGE = Path("/var/lib/rancher/k3s/storage")
SKIP_DATA = {"crowdsec.db", "crowdsec.db-wal", "crowdsec.db-shm", "crowdsec.db-journal"}
SKIP_ETC = {
    "config.yaml",
    "acquis.yaml",
    "acquis.d",
    "profiles.yaml",
    "simulation.yaml",
    "start.sh",
    "local_api_credentials.yaml",
    "online_api_credentials.yaml",
    "console.yaml",
    "console.yaml.local",
    "notifications",
}


class MigrationError(RuntimeError):
    pass


def sha256(path):
    digest = hashlib.sha256()
    with path.open("rb") as stream:
        for chunk in iter(lambda: stream.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def copy_tree(source, destination, *, exclude=()):
    destination.mkdir(mode=0o700, parents=True, exist_ok=True)
    for item in source.iterdir():
        if item.name in exclude:
            continue
        target = destination / item.name
        if item.is_symlink():
            if target.is_symlink() and os.readlink(target) == os.readlink(item):
                continue
            if target.exists() or target.is_symlink():
                target.unlink()
            os.symlink(os.readlink(item), target)
        elif item.is_dir():
            copy_tree(item, target)
        elif item.is_file():
            shutil.copy2(item, target)
        else:
            raise MigrationError(f"Unsupported file type: {item.name}")


def verify_sqlite(path):
    try:
        with contextlib.closing(sqlite3.connect(f"{path.as_uri()}?mode=ro", uri=True, timeout=30)) as connection:
            if connection.execute("PRAGMA quick_check").fetchone() != ("ok",):
                raise MigrationError("CrowdSec SQLite backup failed quick_check")
            if connection.execute("SELECT count(*) FROM sqlite_master WHERE type='table'").fetchone()[0] == 0:
                raise MigrationError("CrowdSec SQLite backup has no tables")
    except sqlite3.Error as error:
        raise MigrationError("Cannot verify CrowdSec SQLite backup") from error


def pvc_path(namespace, claim, kubeconfig, context, kubectl):
    result = subprocess.run(  # noqa: S603 -- fixed kubectl command and explicit kubeconfig/context
        [
            *kubectl,
            "--kubeconfig",
            kubeconfig,
            "--context",
            context,
            "--namespace",
            namespace,
            "get",
            "pvc",
            claim,
            "-o",
            "json",
        ],
        capture_output=True,
        text=True,
        check=False,
        timeout=60,
    )
    if result.returncode:
        raise MigrationError(f"Cannot resolve PVC {namespace}/{claim}")
    try:
        item = json.loads(result.stdout)
        volume = item["spec"]["volumeName"]
        phase = item["status"]["phase"]
    except (ValueError, KeyError, TypeError):
        raise MigrationError("Unexpected PVC response") from None
    if phase != "Bound" or not volume or Path(volume).name != volume:
        raise MigrationError(f"PVC {namespace}/{claim} is not bound to a simple volume")
    path = K3S_STORAGE / f"{volume}_{namespace}_{claim}"
    if path.is_symlink() or not path.is_dir():
        raise MigrationError(f"PVC storage path is missing or unsafe: {path}")
    return path


def verify_manifest(staging):
    manifest_path = staging / "manifest.json"
    try:
        manifest = json.loads(manifest_path.read_text())
    except (OSError, ValueError):
        raise MigrationError("Export manifest is missing or invalid") from None
    for section in ("etc", "data"):
        for entry in manifest.get(section, []):
            relative = PurePosixPath(entry.get("path", ""))
            if relative.is_absolute() or ".." in relative.parts or not relative.parts:
                raise MigrationError("Unsafe path in CrowdSec export manifest")
            path = staging / section / relative
            if entry["type"] == "file":
                if not path.is_file() or path.is_symlink() or sha256(path) != entry["sha256"]:
                    raise MigrationError(f"Exported state changed before restore: {section}/{relative}")
            elif entry["type"] == "symlink" and (not path.is_symlink() or os.readlink(path) != entry["target"]):
                raise MigrationError(f"Exported symlink changed before restore: {section}/{relative}")
    return manifest


def ensure_destination(path, manifest):
    marker = path / ".crowdsec-migration.json"
    if marker.is_file():
        try:
            existing = json.loads(marker.read_text())
        except (OSError, ValueError):
            raise MigrationError(f"Existing migration marker is invalid: {path}") from None
        if existing != manifest:
            raise MigrationError(f"PVC contains a different CrowdSec migration: {path}")
        return marker
    if any(path.iterdir()):
        raise MigrationError(f"Refusing to populate non-empty PVC storage: {path}")
    return marker


def set_owner_and_modes(root, *, private_files=(), backup_gid=1000):
    for path in sorted(root.rglob("*"), reverse=True):
        if path.is_symlink():
            os.chown(path, 65532, backup_gid, follow_symlinks=False)
        elif path.is_dir():
            os.chown(path, 65532, backup_gid)
            path.chmod(0o2770)
        elif path.is_file():
            os.chown(path, 65532, backup_gid)
            # The host backup identity reads the SQLite database through its
            # primary group. Credentials stay owner-only; the backup inventory
            # only needs their presence, not their contents.
            private = path.name in private_files and path.name != "crowdsec.db"
            path.chmod(0o600 if private or path.name.endswith("_credentials.yaml") else 0o660)
    os.chown(root, 65532, backup_gid)
    root.chmod(0o2770)


def restore_state(staging, namespace, lapi_claim, agent_claim, kubeconfig, context, kubectl, *, apply=False, backup_gid=1000):  # noqa: PLR0913, PLR0917 -- explicit migration boundaries
    manifest = verify_manifest(staging)
    if not apply:
        return {"lapi": f"{namespace}/{lapi_claim}", "agent": f"{namespace}/{agent_claim}", "apply": False}
    if os.geteuid() != 0:
        raise MigrationError("PVC restore requires root")
    lapi = pvc_path(namespace, lapi_claim, kubeconfig, context, kubectl)
    agent = pvc_path(namespace, agent_claim, kubeconfig, context, kubectl)
    lapi_marker = ensure_destination(lapi, manifest)
    agent_marker = ensure_destination(agent, manifest)
    if lapi == agent:
        raise MigrationError("LAPI and agent claims must be distinct")
    # Mark the destination before copying so an interrupted restore can be
    # resumed only with the same export. Different exports remain refused.
    for directory in (lapi, agent):
        (directory / ".crowdsec-migration.json").write_text(json.dumps(manifest, sort_keys=True) + "\n")
        (directory / ".crowdsec-migration.json").chmod(0o600)
    # LAPI: database, local machine credential, CAPI/console state and runtime
    # data files. Hub acquisition state belongs to the agent only.
    copy_tree(staging / "data", lapi)
    for name in ("local_api_credentials.yaml", "online_api_credentials.yaml", "console.yaml"):
        source = staging / "etc" / name
        if source.is_file():
            shutil.copy2(source, lapi / name)
    # cscli commands on LAPI also need a readable Hub index, even though the
    # acquisition agent owns the active Hub tree.
    copy_tree(staging / "etc" / "hub", lapi / "hub")
    # Agent: Hub/parser/scenario state plus its own local data. The ConfigMap
    # supplies config.yaml, acquis.yaml and startup; the Secret supplies only
    # the dedicated agent machine credential.
    copy_tree(staging / "etc", agent / "etc", exclude=SKIP_ETC)
    copy_tree(staging / "data", agent / "data", exclude=SKIP_DATA)
    set_owner_and_modes(
        lapi, private_files={"local_api_credentials.yaml", "online_api_credentials.yaml", "console.yaml", "crowdsec.db"}, backup_gid=backup_gid
    )
    set_owner_and_modes(agent, backup_gid=backup_gid)
    # Re-verify the copied database after ownership and mode normalization.
    verify_sqlite(lapi / "crowdsec.db")
    return {
        "lapi": str(lapi),
        "agent": str(agent),
        "lapi_marker": lapi_marker.name,
        "agent_marker": agent_marker.name,
        "apply": True,
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--staging", type=Path, required=True)
    parser.add_argument("--namespace", default="security-crowdsec")
    parser.add_argument("--lapi-claim", default="bootstrap-crowdsec")
    parser.add_argument("--agent-claim", default="bootstrap-crowdsec-agent")
    parser.add_argument("--kubeconfig", required=True)
    parser.add_argument("--context", required=True)
    parser.add_argument("--kubectl", default="/usr/local/bin/k3s kubectl")
    parser.add_argument("--backup-gid", type=int, default=1000, help="Host group that reads the database for backups (default: 1000)")
    parser.add_argument("--apply", action="store_true")
    args = parser.parse_args()
    try:
        result = restore_state(
            args.staging,
            args.namespace,
            args.lapi_claim,
            args.agent_claim,
            args.kubeconfig,
            args.context,
            args.kubectl.split(),
            apply=args.apply,
            backup_gid=args.backup_gid,
        )
        print(json.dumps(result, sort_keys=True))
    except MigrationError as error:
        print(f"CrowdSec restore failed: {error}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
