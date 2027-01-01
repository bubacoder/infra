"""Read-only preflight for an existing writable application directory on Linux."""

import argparse
import json
import stat
import subprocess
import sys
from pathlib import Path
from uuid import UUID


def mount_for(path: Path) -> dict:
    result = subprocess.run(  # noqa: S603 - fixed executable, no shell
        ["/usr/bin/findmnt", "--json", "--target", str(path), "--output", "ID,TARGET,FSTYPE,UUID,FSROOT,VFS-OPTIONS"],
        capture_output=True,
        check=True,
        timeout=10,
    )
    (mount,) = json.loads(result.stdout)["filesystems"]
    return mount


def check(args: argparse.Namespace) -> str | None:
    directory = args.directory
    marker = directory / args.marker
    if not directory.is_absolute() or args.marker.is_absolute() or ".." in marker.parts or marker == directory:
        return "expected an absolute directory and a relative marker below it"
    if directory.resolve(strict=True) != directory or marker.resolve(strict=True) != marker:
        return "symlinks are not allowed"
    root = directory.stat()
    if not stat.S_ISDIR(root.st_mode) or (root.st_uid, root.st_gid) != (args.uid, args.gid):
        return "directory type or owner mismatch"
    if root.st_mode & 0o700 != 0o700:
        return "directory lacks owner read/write/search permissions"
    data = marker.stat()
    if not stat.S_ISREG(data.st_mode) or not data.st_size:
        return "marker must be an existing nonempty regular file"
    mount = mount_for(directory)
    if not mount["uuid"] or UUID(mount["uuid"]) != args.uuid:
        return "filesystem UUID missing or mismatched"
    if (mount["target"], mount["fstype"], mount["fsroot"]) != (str(args.mountpoint), args.fstype, args.fsroot):
        return "mountpoint, filesystem type or filesystem root mismatch"
    if "rw" not in mount["vfs-options"].split(","):
        return "mount is not writable"
    if not mount["id"] or mount_for(marker)["id"] != mount["id"]:
        return "marker is on another mount"
    return None


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path)
    parser.add_argument("--marker", type=Path, required=True)
    parser.add_argument("--mountpoint", type=Path, required=True)
    parser.add_argument("--fstype", choices=("btrfs", "ext4"), required=True)
    parser.add_argument("--fsroot", required=True, help="Expected findmnt FSROOT, including any Btrfs subvolume")
    parser.add_argument("--uuid", type=UUID, required=True)
    parser.add_argument("--uid", type=int, required=True)
    parser.add_argument("--gid", type=int, required=True)
    args = parser.parse_args(argv)
    try:
        error = check(args)
    except (OSError, RuntimeError, subprocess.SubprocessError, KeyError, TypeError, ValueError, AttributeError):
        error = "path or mount metadata unavailable"
    if error:
        print(f"Storage preflight failed: {error}", file=sys.stderr)
        return 1
    print("Local storage metadata matches")
    return 0


if __name__ == "__main__":
    sys.exit(main())
