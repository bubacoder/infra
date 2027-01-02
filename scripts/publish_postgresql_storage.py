"""Publish the verified PostgreSQL parent to a boot-local Kubernetes hostPath."""

import argparse
import os
import stat
import subprocess
import sys
from pathlib import Path
from uuid import UUID

if __package__:
    from . import check_local_storage as storage
else:
    import check_local_storage as storage

GATE = Path("/run/infra-postgresql")


def mount_id(fd: int) -> int:
    fields = Path(f"/proc/self/fdinfo/{fd}").read_text().splitlines()
    (value,) = [line.split()[1] for line in fields if line.startswith("mnt_id:")]
    return int(value)


def bind(fd: int, target: Path) -> None:
    # Keep the checked mount pinned across a concurrent host mount replacement.
    subprocess.run(  # noqa: S603 -- fixed binary and boot-local destination
        ["/usr/bin/mount", "--bind", "--no-canonicalize", f"/proc/{os.getpid()}/fd/{fd}", str(target)],
        check=True,
        timeout=30,
    )


def check_layout(parent: Path, directory: Path) -> None:
    # A non-recursive bind would silently expose whatever lies underneath
    # a nested mount (including a per-database directory under base/).
    # mountinfo escapes whitespace and backslashes; accept only literal paths.
    if "\\" in str(parent) or any(char.isspace() for char in str(parent)):
        raise ValueError("unexpected source path")
    prefix = os.fsencode(parent) + b"/"
    for row in Path("/proc/self/mountinfo").read_bytes().splitlines():
        if row.split(b" ", 5)[4].startswith(prefix):
            raise ValueError("nested storage is not supported")
    tablespaces = directory / "pg_tblspc"
    if tablespaces.is_symlink() or not tablespaces.is_dir() or any(tablespaces.iterdir()):
        raise ValueError("unexpected tablespace layout")


def publish(args: argparse.Namespace) -> None:
    parent = args.directory.parent.parent
    if args.directory != parent / "18/docker" or parent.resolve(strict=True) != parent or parent.is_relative_to(GATE) or GATE.is_relative_to(parent):
        raise ValueError("unexpected source")
    fd = os.open(parent, os.O_DIRECTORY | os.O_NOFOLLOW)
    try:
        original = mount_id(fd)
        allowed_modes = (0o700,) if args.gid == 0 else (0o700, 0o750)
        if stat.S_IMODE(args.directory.stat().st_mode) not in allowed_modes:
            raise ValueError("unexpected data permissions")
        for subdir in ("base", "pg_wal"):
            path = args.directory / subdir
            if not path.is_dir() or path.resolve(strict=True) != path or int(storage.mount_for(path)["id"]) != original:
                raise ValueError("unexpected cluster layout")
        for marker in ("PG_VERSION", "global/pg_control"):
            args.marker = Path(marker)
            if storage.check(args) or int(storage.mount_for(args.directory)["id"]) != original:
                raise ValueError("storage mismatch")
        check_layout(parent, args.directory)
        if not os.path.samestat(os.fstat(fd), parent.stat()) or int(storage.mount_for(parent)["id"]) != original:
            raise ValueError("source changed")
        GATE.mkdir(mode=0o700, exist_ok=True)
        gate = GATE.lstat()
        if not stat.S_ISDIR(gate.st_mode) or gate.st_uid != os.geteuid() or stat.S_IMODE(gate.st_mode) != 0o700:
            raise ValueError("unsafe runtime directory")
        runtime = storage.mount_for(GATE.parent)
        if runtime["fstype"] != "tmpfs" or not runtime["id"] or storage.mount_for(GATE)["id"] != runtime["id"]:
            raise ValueError("runtime directory must be boot-local")
        target = GATE / "data"
        target.mkdir(mode=0o700, exist_ok=True)
        if target.is_symlink() or not target.is_dir() or storage.mount_for(target)["id"] != runtime["id"] or any(target.iterdir()):
            raise ValueError("runtime target in use")
        bind(fd, target)
    finally:
        os.close(fd)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path, help="Absolute PostgreSQL 18 PGDATA directory")
    parser.add_argument("--mountpoint", type=Path, required=True)
    parser.add_argument("--fstype", choices=("btrfs", "ext4"), required=True)
    parser.add_argument("--fsroot", required=True)
    parser.add_argument("--uuid", type=UUID, required=True)
    parser.add_argument("--gid", type=int, choices=(0, 999), required=True)
    args = parser.parse_args(argv)
    args.uid = 999
    try:
        publish(args)
    except (OSError, RuntimeError, subprocess.SubprocessError, KeyError, TypeError, ValueError, AttributeError):
        print("PostgreSQL storage publication refused; verify mount, cluster files and runtime path", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
