#!/usr/bin/env python3
"""Stream database exports to private host directories for Kopia snapshots."""

import argparse
import sys
from datetime import UTC, datetime, timedelta
from pathlib import Path

if __package__ in (None, ""):
    sys.path.insert(0, str(Path(__file__).resolve().parents[2]))

from scripts.backup import config, kopia, runner  # noqa: E402
from scripts.backup.common import DEFAULT_KOPIA_SOURCE, DEFAULT_KOPIA_VOLUMES_SOURCE, BackupError  # noqa: E402
from scripts.backup.runtime import build_runtime, use_runtime  # noqa: E402


def run_export(service, target, volumes, export_root, host, runtime):  # noqa: PLR0913, PLR0917 -- explicit runtime context
    if runtime is None:
        return runner.perform_export(service, target, volumes, export_root, host)
    with use_runtime(runtime):
        return runner.perform_export(service, target, volumes, export_root, host)


def run_verify(service, target, volumes, export_root, runtime):
    if runtime is None:
        return runner.verify_latest(service, target, volumes, export_root)
    with use_runtime(runtime):
        return runner.verify_latest(service, target, volumes, export_root)


def check_all_coverage(services: tuple[str, ...], export_root: Path, sources: kopia.SnapshotSources) -> int:
    recent_since = datetime.now(UTC) - timedelta(days=1)
    failures = 0
    for service in services:
        try:
            kopia.check_latest_coverage(service, export_root, sources, recent_since)
        except (BackupError, OSError) as error:
            print(f"{service}: {error}", file=sys.stderr)
            failures += 1
    print(f"B2 coverage verified for {len(services) - failures}/{len(services)} recent exports and their required paired files")
    return int(bool(failures))


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("service", nargs="?", help="Category/service (for example security/authentik)")
    parser.add_argument("--host", default="localhost", help="Host config directory (default: localhost symlink)")
    parser.add_argument("--volumes-root", help="Existing K3s volume view for file-backed exports (default: profile DOCKER_VOLUMES)")
    parser.add_argument("--keep-local", type=int, default=7, help="Completed local exports to retain per service (default: 7)")
    parser.add_argument("--kopia-source", default=DEFAULT_KOPIA_SOURCE, help="Scheduled Kopia B2 database-export source path")
    parser.add_argument("--kopia-volumes-source", default=DEFAULT_KOPIA_VOLUMES_SOURCE, help="Kopia source containing paired application files")
    parser.add_argument("--runtime", choices=("docker", "kubernetes"), default="docker", help="Database execution backend (default: docker)")
    parser.add_argument("--kubeconfig", help="Absolute Kubernetes kubeconfig for --runtime kubernetes")
    parser.add_argument("--kube-context", help="Explicit Kubernetes context for --runtime kubernetes")
    action = parser.add_mutually_exclusive_group()
    action.add_argument("--dry-run", action="store_true", help="Check configuration and display the destination without exporting")
    action.add_argument("--verify-latest", action="store_true", help="Check the newest completed export's checksums and archive structure")
    action.add_argument("--run-all", action="store_true", help="Export all configured database services")
    action.add_argument("--check-coverage", action="store_true", help="Check all recent exports for B2 coverage without changing backups")
    action.add_argument("--prune-all", action="store_true", help="Prune old local exports only after a scheduled Kopia B2 snapshot")
    args = parser.parse_args()
    all_services = args.run_all or args.check_coverage or args.prune_all
    if bool(args.service) == all_services:
        parser.error("Choose one service or --run-all/--check-coverage/--prune-all")
    args.service = config.EXPORT_ALIASES.get(args.service, args.service)

    def runtime_for(target: dict):
        if args.runtime == "docker":
            return None
        if not args.kubeconfig or not args.kube_context:
            raise BackupError("Kubernetes backups require --kubeconfig and --kube-context")
        return build_runtime("kubernetes", target, args.kubeconfig, args.kube_context)

    try:
        volumes = config.explicit_volume_root(args.volumes_root) or config.docker_volumes(args.host)
        export_root = config.backup_root(args.host, volumes)
        if all_services:
            services = config.configured_services(args.host, export_root)
            sources = kopia.SnapshotSources(args.kopia_source, args.kopia_volumes_source)
            if args.check_coverage:
                sys.exit(check_all_coverage(services, export_root, sources))
            failed = False
            for service in services:
                try:
                    if args.prune_all:
                        removed = kopia.prune_local(
                            service,
                            volumes,
                            export_root,
                            args.keep_local,
                            sources=sources,
                        )
                        print(f"{service}: B2 export and required paired snapshot coverage verified; removed {len(removed)} old local exports")
                    else:
                        target = config.load_target(service)
                        print(f"Completed export: {run_export(service, target, volumes, export_root, args.host, runtime_for(target))}")
                except (BackupError, OSError, BlockingIOError) as error:
                    print(f"{service}: {error}", file=sys.stderr)
                    failed = True
            if failed:
                sys.exit(1)
        else:
            target = config.load_target(args.service)
            if args.dry_run:
                if target["engine"] == "homeassistant":
                    source = "homeassistant:backup.create (requires host secrets/homeassistant/backup-token)"
                elif target["engine"] == "qdrant":
                    source = f"{target['container']}:full storage including collections and aliases"
                elif target["engine"] == "couchdb":
                    source = str(volumes / target["data"])
                elif target["engine"] == "mongodb":
                    source = f"{target['container']}:all databases; pause {target['writer']}"
                elif target.get("all_databases"):
                    source = f"{target['container']}:all non-template databases"
                elif target["engine"] == "postgresql":
                    source = f"{target['container']}:{target['database']}"
                else:
                    source = str(volumes / target["database"])
                print(f"{target['engine']} {source} -> {export_root}/{args.service.replace('/', '-')}")
            elif args.verify_latest:
                print(f"Verified export: {run_verify(args.service, target, volumes, export_root, runtime_for(target))}")
            else:
                print(f"Completed export: {run_export(args.service, target, volumes, export_root, args.host, runtime_for(target))}")
    except (BackupError, OSError, BlockingIOError) as error:
        print(f"Backup failed: {error}", file=sys.stderr)
        sys.exit(1)


if __name__ == "__main__":
    main()
