#!/usr/bin/env python3
"""Discover K3s claim storage and bind it into the stable Kopia view.

Targets are derived from the namespace and live Pod mounts. The result is
stored in PVC annotations and an automatically maintained private cache, so
PVC recreation, added applications and scaled-to-zero workloads do not require
a hand-maintained UUID/target map.
"""

import argparse
import json
import os
import re
import shlex
import shutil
import subprocess
import sys
import time
from collections import Counter
from contextlib import suppress
from pathlib import Path, PurePosixPath

ROOT = Path(__file__).resolve().parents[2]
DEFAULT_CACHE = ROOT / "config/backup/k3s-volume-view-targets.json"
K3S_STORAGE_ROOT = Path("/var/lib/rancher/k3s/storage")
ALLOWED_SOURCES = (
    K3S_STORAGE_ROOT,
    Path("/run/infra-postgresql"),
    Path("/var/lib/infra/frigate"),
)
CATEGORY_PREFIXES = (
    "media-audio-",
    "media-ebook-",
    "media-photo-",
    "media-video-",
    "ai-",
    "automation-",
    "core-",
    "database-",
    "dev-",
    "infra-",
    "monitoring-",
    "security-",
    "storage-",
    "tools-",
)
# Only nonstandard application layouts need a stable override. Keys are
# namespace plus container mount path, not live PVC/PV identifiers.
TARGET_OVERRIDES = {
    ("media-photo-immich", "/data"): "immich",
    ("media-photo-immich", "/cache"): "immich/model-cache",
    ("media-photo-immich", "/var/lib/postgresql/data"): "immich/postgres",
    ("automation-n8n", "/var/lib/postgresql/data"): "n8n/postgres-data",
    ("security-wg-easy", "/etc/wireguard"): "wg-easy-v15",
    ("security-crowdsec", "/data"): "crowdsec/data",
    ("security-crowdsec", "/etc/crowdsec"): "crowdsec/agent",
    ("security-crowdsec", "/var/lib/crowdsec/data"): "crowdsec/agent",
    ("tools-mattermost", "/mattermost/client/plugins"): "mattermost/client-plugins",
}
HOST_ENTRIES = (
    {"source": "/var/lib/infra/frigate/config.yml", "target": "frigate/config.yml", "type": "file"},
    {"source": "/run/infra-postgresql/data", "target": "postgresql/data", "type": "dir", "boot": False},
)
TARGET_ANNOTATION = "backup-target"
EXCLUDE_ANNOTATION = "backup-exclude"
NAMESPACE_PATTERN = re.compile(r"^[a-z0-9]([-a-z0-9]*[a-z0-9])?$")
CLAIM_PATTERN = re.compile(r"^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$")


class ViewError(RuntimeError):
    pass


def fail(message: str) -> None:
    raise ViewError(message)


def kubectl_command() -> list[str]:
    return shlex.split(os.environ.get("K3S_VOLUME_VIEW_KUBECTL", "/usr/local/bin/k3s kubectl"))


def kubernetes_inventory() -> tuple[dict, dict, Counter, dict]:
    retry_seconds = float(os.environ.get("K3S_VOLUME_VIEW_RETRY_SECONDS", "0"))
    deadline = time.monotonic() + retry_seconds
    while True:
        try:
            result = subprocess.run(  # noqa: S603
                kubectl_command() + ["get", "pvc,pods", "-A", "-o", "json"],
                check=True,
                capture_output=True,
                text=True,
            )
            data = json.loads(result.stdout)
            break
        except (OSError, subprocess.CalledProcessError, json.JSONDecodeError) as error:
            if time.monotonic() >= deadline:
                raise ViewError("Cannot read bound PVCs and Pods from Kubernetes") from error
            time.sleep(2)
    pvc_paths = {}
    annotations = {}
    claim_counts = Counter()
    for item in data.get("items", []):
        if item.get("kind") != "PersistentVolumeClaim":
            continue
        metadata = item.get("metadata", {})
        namespace, claim = metadata.get("namespace"), metadata.get("name")
        volume = item.get("spec", {}).get("volumeName")
        if namespace and claim and volume and item.get("status", {}).get("phase") == "Bound":
            pvc_paths[namespace, claim] = volume
            annotations[namespace, claim] = metadata.get("annotations", {})
            claim_counts[namespace] += 1
    mounts = {}
    for item in data.get("items", []):
        if item.get("kind") != "Pod":
            continue
        namespace = item.get("metadata", {}).get("namespace")
        for volume in item.get("spec", {}).get("volumes", []):
            claim = (volume.get("persistentVolumeClaim") or {}).get("claimName")
            if not claim:
                continue
            paths = mounts.setdefault((namespace, claim), set())
            for container in item.get("spec", {}).get("containers", []):
                for mount in container.get("volumeMounts", []):
                    if mount.get("name") == volume.get("name"):
                        paths.add(mount["mountPath"])
    return pvc_paths, annotations, claim_counts, {key: sorted(value) for key, value in mounts.items()}


def app_name(namespace: str) -> str:
    if namespace == "observability":
        return namespace
    for prefix in sorted(CATEGORY_PREFIXES, key=len, reverse=True):
        if namespace.startswith(prefix):
            return namespace[len(prefix) :]
    return namespace


def override_target(namespace: str, mounts: list[str]) -> str | None:
    for mount in mounts:
        target = TARGET_OVERRIDES.get((namespace, mount))
        if target:
            return target
    return None


SINGLE_CLAIM_GENERIC_MOUNTS = {
    "/config",
    "/data",
    "/app/data",
    "/app/backend/data",
    "/home/node/.n8n",
    "/usr/share/nginx/html",
    "/var/lib/grafana",
    "/etc/wireguard",
    "/root/.ollama",
}
MULTI_CLAIM_SUBPATHS = {
    "/config": "",
    "/data": "data",
    "/app/data": "",
    "/home/node/.n8n": "",
    "/var/lib/postgresql/data": "postgresql",
    "/var/lib/influxdb2": "influxdb2",
    "/data/db": "data",
    "/etc/scanservjs": "etc",
    "/etc/searxng": "etc",
    "/usr/share/tessdata": "tessdata",
    "/customFiles": "customFiles",
    "/configs": "configs",
    "/logs": "logs",
}


def suffix_target(app: str, mount: PurePosixPath) -> str:
    parts = mount.parts
    for prefix in (("opt", app), ("var", "lib", app), (app,)):
        if parts[1 : 1 + len(prefix)] == prefix:
            return str(PurePosixPath(app, *parts[1 + len(prefix) :]))
    return str(PurePosixPath(app, mount.name))


def single_claim_target(app: str, mount: PurePosixPath) -> str:
    if str(mount) in SINGLE_CLAIM_GENERIC_MOUNTS:
        return app
    if mount == PurePosixPath("/data/db"):
        return str(PurePosixPath(app, "data"))
    return suffix_target(app, mount)


def multi_claim_target(app: str, mount: PurePosixPath) -> str:
    if str(mount) in MULTI_CLAIM_SUBPATHS:
        subpath = MULTI_CLAIM_SUBPATHS[str(mount)]
        return str(PurePosixPath(app, subpath)) if subpath else app
    return suffix_target(app, mount)


def derive_target(namespace: str, claim: str, mounts: list[str], claim_counts: Counter) -> str:
    app = app_name(namespace)
    if namespace == "observability":
        return f"observability/{claim}"
    if namespace == "kube-system" and claim == "bootstrap-traefik-acme":
        return "platform/traefik-acme"
    override = override_target(namespace, mounts)
    if override:
        return override
    mount = PurePosixPath(mounts[0]) if mounts else PurePosixPath("/")
    if claim_counts[namespace] == 1:
        return single_claim_target(app, mount)
    return multi_claim_target(app, mount)


def load_cache(path: Path) -> dict[str, str]:
    try:
        data = json.loads(path.read_text())
    except (OSError, json.JSONDecodeError):
        return {}
    if not isinstance(data, dict):
        return {}
    return {key: value for key, value in data.items() if isinstance(key, str) and isinstance(value, str)}


def write_cache(path: Path, entries: list[dict]) -> None:
    path.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
    data = {f"{entry['namespace']}/{entry['claim']}": entry["target"] for entry in entries if "namespace" in entry}
    temporary = path.with_suffix(".tmp")
    temporary.write_text(json.dumps(data, indent=2, sort_keys=True) + "\n")
    temporary.chmod(0o644)
    temporary.replace(path)


def valid_target(target: str) -> bool:
    relative = PurePosixPath(target)
    return bool(target) and not relative.is_absolute() and ".." not in relative.parts and relative != PurePosixPath(".")


def volume_root() -> Path:
    return Path(os.environ.get("K3S_VOLUME_VIEW_ROOT", "/var/lib/infra/k3s-volumes"))


def build_entries(cache_path: Path, *, mutate: bool) -> tuple[Path, list[dict]]:
    pvc_paths, annotations, claim_counts, mounts = kubernetes_inventory()
    cache = load_cache(cache_path)
    entries = []
    updates = []
    targets = set()
    for (namespace, claim), volume in sorted(pvc_paths.items()):
        claim_annotations = annotations.get((namespace, claim), {})
        if claim_annotations.get(EXCLUDE_ANNOTATION) == "true":
            continue
        mount_paths = mounts.get((namespace, claim), [])
        if mount_paths:
            target = derive_target(namespace, claim, mount_paths, claim_counts)
        else:
            target = claim_annotations.get(TARGET_ANNOTATION) or cache.get(f"{namespace}/{claim}")
            if not target:
                app = app_name(namespace)
                target = app if claim_counts[namespace] == 1 else str(PurePosixPath(app, claim))
        if not valid_target(target):
            fail(f"Invalid backup target for {namespace}/{claim}: {target}")
        if target in targets:
            fail(f"Duplicate backup target: {target}")
        targets.add(target)
        if Path(volume).name != volume:
            fail(f"Invalid PV name for {namespace}/{claim}")
        source = K3S_STORAGE_ROOT / f"{volume}_{namespace}_{claim}"
        if source.is_symlink() or not source.is_dir():
            fail(f"Resolved PV path is missing or not a directory: {source}")
        if not source.resolve().is_relative_to(K3S_STORAGE_ROOT.resolve()):
            fail(f"Resolved PV path escapes the K3s storage root: {source}")
        entries.append(
            {
                "namespace": namespace,
                "claim": claim,
                "source": str(source),
                "target": target,
                "type": "dir",
                "boot": True,
            }
        )
        if claim_annotations.get(TARGET_ANNOTATION) != target:
            updates.append((namespace, claim, target))
    for host_entry in HOST_ENTRIES:
        source = Path(host_entry["source"])
        if not source.exists() or source.is_symlink():
            fail(f"Invalid or missing volume source: {source}")
        if host_entry["type"] == "dir" and not source.is_dir():
            fail(f"Volume source is not a directory: {source}")
        if host_entry["type"] == "file" and not source.is_file():
            fail(f"Volume source is not a regular file: {source}")
        if not any(source.is_relative_to(allowed) for allowed in ALLOWED_SOURCES):
            fail(f"Volume source is outside the reviewed roots: {source}")
        entries.append(dict(host_entry))
    if mutate:
        if updates:
            annotate_pvcs(updates)
        write_cache(cache_path, entries)
    return volume_root(), entries


def annotate_pvcs(updates: list[tuple[str, str, str]]) -> None:
    for namespace, claim, target in updates:
        subprocess.run(  # noqa: S603
            kubectl_command()
            + [
                "annotate",
                "pvc",
                claim,
                "-n",
                namespace,
                f"{TARGET_ANNOTATION}={target}",
                "--overwrite",
            ],
            check=True,
            capture_output=True,
            text=True,
        )
        print(f"annotated {namespace}/{claim} -> {target}")


def target_path(root: Path, relative: str) -> Path:
    target = root / relative
    if not target.resolve().is_relative_to(root.resolve()):
        raise ViewError(f"Volume target escapes the view root: {relative}")
    return target


def same_file(source: Path, target: Path) -> bool:
    try:
        left, right = source.stat(), target.stat()
    except OSError:
        return False
    return left.st_dev == right.st_dev and left.st_ino == right.st_ino


def check(root: Path, entries: list[dict]) -> list[str]:
    problems = []
    for entry in entries:
        source, target = Path(entry["source"]), target_path(root, entry["target"])
        if not same_file(source, target):
            problems.append(entry["target"])
    return problems


def prune_stale(root: Path, entries: list[dict]) -> int:
    findmnt = shutil.which("findmnt")
    umount = shutil.which("umount")
    if findmnt is None or umount is None:
        raise ViewError("findmnt and umount are required to prune the volume view")
    desired = {target_path(root, entry["target"]) for entry in entries}
    result = subprocess.run([findmnt, "-rn", "-o", "TARGET"], check=True, capture_output=True, text=True)  # noqa: S603
    changed = 0
    for line in result.stdout.splitlines():
        target = Path(line)
        if target == root or not target.is_relative_to(root) or target in desired:
            continue
        subprocess.run([umount, str(target)], check=True)  # noqa: S603
        changed += 1
        print(f"unmounted {target.relative_to(root)}")
        with suppress(OSError):
            target.rmdir()
    return changed


def apply(root: Path, entries: list[dict], *, prune: bool = True) -> int:
    if os.geteuid() != 0:
        raise ViewError("Applying the volume view requires root")
    mount = shutil.which("mount")
    if mount is None:
        raise ViewError("mount executable not found")
    root.mkdir(mode=0o755, parents=True, exist_ok=True)
    changed = prune_stale(root, entries) if prune else 0
    for entry in entries:
        source, target = Path(entry["source"]), target_path(root, entry["target"])
        if same_file(source, target):
            continue
        if entry.get("type", "dir") == "dir":
            target.mkdir(mode=0o755, parents=True, exist_ok=True)
            if not target.is_dir():
                raise ViewError(f"Volume target is not a directory: {target}")
        else:
            target.parent.mkdir(mode=0o755, parents=True, exist_ok=True)
            if target.exists() and not target.is_file():
                raise ViewError(f"Volume file target is not a regular file: {target}")
            target.touch(mode=0o644, exist_ok=True)
        subprocess.run([mount, "--bind", str(source), str(target)], check=True)  # noqa: S603
        changed += 1
        print(f"mounted {entry['target']}")
    return changed


def fstab_lines(root: Path, entries: list[dict]) -> list[str]:
    lines = []
    for entry in entries:
        if not entry.get("boot", True):
            continue
        source, target = Path(entry["source"]), target_path(root, entry["target"])
        escaped_source = str(source).replace(" ", "\\040")
        escaped_target = str(target).replace(" ", "\\040")
        lines.append(f"{escaped_source} {escaped_target} none bind 0 0")
    return lines


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--cache",
        type=Path,
        default=Path(os.environ.get("K3S_VOLUME_VIEW_CACHE", DEFAULT_CACHE)),
        help="automatically maintained private target cache",
    )
    action = parser.add_mutually_exclusive_group(required=True)
    action.add_argument("--check", action="store_true", help="Fail if any bind is missing")
    action.add_argument("--apply", action="store_true", help="Annotate, prune stale binds and create missing mounts")
    action.add_argument("--print-fstab", action="store_true", help="Print persistent bind entries")
    args = parser.parse_args()
    try:
        root, entries = build_entries(args.cache, mutate=args.apply)
        if args.print_fstab:
            print("\n".join(fstab_lines(root, entries)))
            return
        if args.check:
            problems = check(root, entries)
            if problems:
                fail(f"{len(problems)} missing or changed volume view entries: {', '.join(problems[:8])}")
            print(f"K3s volume view verified: {len(entries)} entries")
            return
        changed = apply(root, entries)
        print(f"K3s volume view applied: {changed} mount changes, {len(entries)} total")
    except (ViewError, OSError, subprocess.CalledProcessError) as error:
        print(f"K3s volume view failed: {error}", file=sys.stderr)
        sys.exit(1)


if __name__ == "__main__":
    main()
