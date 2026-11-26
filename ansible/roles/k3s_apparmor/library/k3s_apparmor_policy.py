#!/usr/bin/python
"""Manage the named runc profile's narrowly constrained K3s attachment."""

import fcntl
import hashlib
import json
import os
import re
import socket
import stat
import tempfile
import uuid
from pathlib import Path

DOCUMENTATION = r"""
---
module: k3s_apparmor_policy
short_description: Transactionally extend Ubuntu's named runc profile
description:
  - Preserves the vendor policy body and trusts the root-controlled K3s release tree.
  - Retains private backups and receipts; refuses unowned edits and unsafe permissions.
   - Supports read-only check mode and explicit, guarded failure recovery.
options:
  expected_hostname:
    description: Exact target hostname, checked independently on the managed host.
    type: str
    required: true
  vendor_sha256:
    description: Approved checksum of the unmodified vendor profile.
    type: str
    required: true
  expected_loaded_sha256:
    description: Approved initial loaded-policy hash, also required for vendor reenrollment.
    type: str
    required: true
  state:
    description: Install the attachments or restore the saved original policy.
    type: str
    choices: [present, absent]
    default: present
  recovery_loaded_sha256:
    description: One-time approved loaded hash when resuming a pending reload.
    type: str
    default: ""
author:
  - Infra maintainers
"""
EXAMPLES = r"""
- name: Restore the saved vendor profile after workload rollback acceptance
  k3s_apparmor_policy:
    expected_hostname: k3s-node
    vendor_sha256: "{{ approved_vendor_sha256 }}"
    expected_loaded_sha256: "{{ approved_loaded_sha256 }}"
    state: absent
"""
RETURN = r"""
changed:
  description: Whether the policy or management receipt changed.
  type: bool
  returned: always
state:
  description: Requested policy state.
  type: str
  returned: success
"""

HEADER = "profile runc /usr/{bin,sbin}/runc flags=(unconfined) {"
RELEASE = re.compile(r"[a-f0-9]{64}")
# AppArmor AARE has character classes but not regex {64} quantifiers.
ATTACHMENT = "/var/lib/rancher/k3s/data/" + "[0-9a-f]" * 64 + "/bin/runc"
HASH = re.compile(r"[a-f0-9]{64}")
PARSER = "/usr/sbin/apparmor_parser"


class PolicyError(Exception):
    """A safety check failed; preserve state and require investigation."""


class Layout:
    def __init__(self, root=Path("/"), owner=0):
        self.root = root
        self.owner = owner
        self.profile = root / "etc/apparmor.d/runc"
        self.state = root / "var/lib/k3s-apparmor"
        self.receipt = self.state / "receipt.json"
        self.recovery = self.state / "recovery"


def sha(text):
    return hashlib.sha256(text.encode()).hexdigest()


def trusted_path(path, layout):
    """Reject symlinks and non-root-controlled ancestors, not merely the leaf."""
    path = Path(path)
    if not path.is_absolute() or not path.is_relative_to(layout.root):
        raise PolicyError(f"Untrusted path: {path}")
    for item in [
        layout.root,
        *(layout.root / Path(*path.relative_to(layout.root).parts[:i]) for i in range(1, len(path.relative_to(layout.root).parts) + 1)),
    ]:
        metadata = item.lstat()
        if stat.S_ISLNK(metadata.st_mode):
            raise PolicyError(f"Refusing symlink: {item}")
        if metadata.st_uid != layout.owner or metadata.st_mode & 0o022:
            raise PolicyError(f"Path must be owned by root and not group/world writable: {item}")
        if item != path and not stat.S_ISDIR(metadata.st_mode):
            raise PolicyError(f"Ancestor is not a directory: {item}")
    return metadata


def read_file(path, layout, *, private=False):
    metadata = trusted_path(path, layout)
    if not stat.S_ISREG(metadata.st_mode) or (private and stat.S_IMODE(metadata.st_mode) & 0o077):
        raise PolicyError(f"Expected a {'private ' if private else ''}regular file: {path}")
    return path.read_text()


def verify_installation(layout):
    """Trust root-installed releases, as the distro does for /usr/bin/runc."""
    directory = layout.root / "var/lib/rancher/k3s/data"
    metadata = trusted_path(directory, layout)
    if not stat.S_ISDIR(metadata.st_mode):
        raise PolicyError("K3s data path must be a trusted directory")
    runtimes = []
    for release in directory.iterdir():
        if not RELEASE.fullmatch(release.name):
            continue
        runtime = release / "bin/runc"
        metadata = trusted_path(runtime, layout)
        if not stat.S_ISREG(metadata.st_mode) or not metadata.st_mode & 0o111:
            raise PolicyError(f"Runtime must be a regular executable: {runtime}")
        runtimes.append(str(runtime))
    if not runtimes:
        raise PolicyError("No trusted K3s runtime release is installed")
    return sorted(runtimes)


def loaded_profile(layout):
    directory = layout.root / "sys/kernel/security/apparmor/policy/profiles"
    for entry in directory.iterdir():
        try:
            if (entry / "name").read_text().strip() == "runc":
                result = {key: (entry / key).read_text().strip() for key in ["mode", "sha256"]}
                if result["mode"] != "unconfined" or not HASH.fullmatch(result["sha256"]):
                    break
                return result
        except FileNotFoundError:
            continue
    raise PolicyError("Expected the existing named runc profile in unconfined mode")


def candidate(original):
    if original.splitlines().count(HEADER) != 1:
        raise PolicyError("Unsupported vendor profile header; review the vendor policy")
    return original.replace(HEADER, "profile runc /{usr/{bin,sbin}/runc," + ATTACHMENT.lstrip("/") + "} flags=(unconfined) {")


def read_receipt(layout):
    receipt = json.loads(read_file(layout.receipt, layout, private=True))
    required = {"version", "status", "original_sha256", "profile_sha256", "attachment"}
    if not required.issubset(receipt) or receipt["version"] != 1 or receipt["status"] not in {"managed", "restored", "pending"}:
        raise PolicyError("Invalid management receipt; retain it and investigate")
    if not all(HASH.fullmatch(receipt[key]) for key in ["original_sha256", "profile_sha256"]):
        raise PolicyError("Invalid receipt checksums")
    if receipt["attachment"] not in {"", ATTACHMENT}:
        raise PolicyError("Unexpected managed attachment in receipt")
    original = read_file(layout.recovery / (receipt["original_sha256"] + ".profile"), layout, private=True)
    if sha(original) != receipt["original_sha256"]:
        raise PolicyError("Original policy backup checksum differs; retain recovery data")
    return receipt, original


def plan(layout, params):
    if params["state"] not in {"present", "absent"} or not all(HASH.fullmatch(params[key]) for key in ["vendor_sha256", "expected_loaded_sha256"]):
        raise PolicyError("Require an approved vendor checksum and supported state")
    if params["state"] == "present":
        verify_installation(layout)
    current = read_file(layout.profile, layout)
    current_hash = sha(current)
    loaded = loaded_profile(layout)
    receipt = None
    if layout.state.exists() or layout.state.is_symlink():
        mode = trusted_path(layout.state, layout).st_mode
        if not stat.S_ISDIR(mode) or stat.S_IMODE(mode) != 0o700:
            raise PolicyError("Management directory must be a private directory")
    if layout.receipt.exists() or layout.receipt.is_symlink():
        receipt, original = read_receipt(layout)
        reenroll = receipt["status"] == "restored" and current_hash == params["vendor_sha256"] and current_hash != sha(original)
        allowed = {receipt["profile_sha256"]}
        if receipt["status"] == "pending":
            previous = receipt.get("previous_sha256", "")
            if not HASH.fullmatch(previous):
                raise PolicyError("Invalid pending receipt")
            allowed.add(previous)
        if current_hash not in allowed and not reenroll:
            raise PolicyError("Policy changed outside this role; refusing to overwrite or restore it")
        if not reenroll and sha(original) != params["vendor_sha256"]:
            raise PolicyError("Approved vendor checksum differs from the saved original; restore before a vendor upgrade")
        if not reenroll:
            allowed_loaded = {receipt.get("loaded_sha256")}
            recovery_hash = params.get("recovery_loaded_sha256", "")
            if recovery_hash:
                if receipt["status"] != "pending" or not HASH.fullmatch(recovery_hash):
                    raise PolicyError("Loaded-hash recovery approval requires a pending transaction and a valid checksum")
                allowed_loaded.add(recovery_hash)
            if loaded["sha256"] not in allowed_loaded:
                raise PolicyError("The loaded policy changed outside this role; pending recovery requires an explicitly approved loaded hash")
        if reenroll:
            if loaded["sha256"] != params["expected_loaded_sha256"]:
                raise PolicyError("Loaded policy differs from the approved enrollment hash")
            original = current
    else:
        if current_hash != params["vendor_sha256"]:
            raise PolicyError("Unmanaged policy differs from the approved vendor checksum")
        if loaded["sha256"] != params["expected_loaded_sha256"]:
            raise PolicyError("Loaded policy differs from the approved enrollment hash")
        original = current
    desired = candidate(original) if params["state"] == "present" else original
    if (
        receipt
        and receipt["status"] == "pending"
        and params["state"] == "present"
        and (receipt.get("target_state") != "present" or receipt["profile_sha256"] != sha(desired))
    ):
        raise PolicyError("A pending transaction must resume with the same plan or explicitly restore")
    desired_receipt = {
        "version": 1,
        "status": "managed" if params["state"] == "present" else "restored",
        "original_sha256": sha(original),
        "profile_sha256": sha(desired),
        "attachment": ATTACHMENT if params["state"] == "present" else "",
        "loaded_sha256": loaded["sha256"],
    }
    changed = current != desired or receipt != desired_receipt
    if receipt is None and params["state"] == "absent":
        changed = False
    return {
        "current": current,
        "original": original,
        "desired": desired,
        "previous_receipt": receipt,
        "receipt": desired_receipt,
        "changed": changed,
        "loaded": loaded,
    }


def atomic_write(path, text, mode):
    """Write and fsync in the destination directory before the atomic rename."""
    descriptor, temporary = tempfile.mkstemp(prefix=".k3s-apparmor-", dir=path.parent)
    try:
        with os.fdopen(descriptor, "w") as output:
            os.fchmod(output.fileno(), mode)
            output.write(text)
            output.flush()
            os.fsync(output.fileno())
        os.replace(temporary, path)
        directory = os.open(path.parent, os.O_DIRECTORY)
        try:
            os.fsync(directory)
        finally:
            os.close(directory)
    finally:
        if os.path.exists(temporary):
            os.unlink(temporary)


def backup_profile(layout, text):
    path = layout.recovery / (sha(text) + ".profile")
    if path.exists() or path.is_symlink():
        if read_file(path, layout, private=True) != text:
            raise PolicyError("Existing recovery backup differs; refusing to replace it")
    else:
        atomic_write(path, text, 0o600)


def parser(module, layout, text=None):
    argv = [PARSER, "--skip-read-cache", "--Include", "/etc/apparmor.d"]
    if text is None:
        argv += ["--replace", str(layout.profile)]
        rc, _, stderr = module.run_command(argv)
    else:
        argv += ["--skip-kernel-load"]
        rc, _, stderr = module.run_command(argv, data=text)
    if rc:
        raise PolicyError(f"AppArmor {'reload' if text is None else 'validation'} failed: {stderr}")


def manage(module, layout, params):
    prepared = plan(layout, params)
    parser(module, layout, prepared["desired"])
    if module.check_mode or not prepared["changed"]:
        return {"changed": prepared["changed"], "state": params["state"]}
    trusted_path(layout.state.parent, layout)
    layout.state.mkdir(mode=0o700, exist_ok=True)
    trusted_path(layout.state, layout)
    lock_path = layout.state / "lock"
    descriptor = os.open(lock_path, os.O_CREAT | os.O_RDWR | os.O_NOFOLLOW, 0o600)
    with os.fdopen(descriptor, "w") as lock:
        lock_metadata = trusted_path(lock_path, layout)
        if not stat.S_ISREG(lock_metadata.st_mode) or stat.S_IMODE(lock_metadata.st_mode) != 0o600:
            raise PolicyError("Management lock must be a private regular file")
        try:
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError as exc:
            raise PolicyError("Another policy operation holds the management lock") from exc
        prepared = plan(layout, params)
        parser(module, layout, prepared["desired"])
        layout.recovery.mkdir(mode=0o700, exist_ok=True)
        trusted_path(layout.recovery, layout)
        backup_profile(layout, prepared["original"])
        backup_profile(layout, prepared["current"])
        if prepared["previous_receipt"]:
            atomic_write(layout.recovery / (str(uuid.uuid4()) + ".json"), json.dumps(prepared["previous_receipt"], indent=2), 0o600)
        if read_file(layout.profile, layout) != prepared["current"]:
            raise PolicyError("Policy changed during preparation; no policy write attempted")
        pending = {**prepared["receipt"], "status": "pending", "target_state": params["state"], "previous_sha256": sha(prepared["current"])}
        atomic_write(layout.receipt, json.dumps(pending, indent=2), 0o600)
        try:
            atomic_write(layout.profile, prepared["desired"], 0o644)
            parser(module, layout)
            prepared["receipt"]["loaded_sha256"] = loaded_profile(layout)["sha256"]
            atomic_write(layout.receipt, json.dumps(prepared["receipt"], indent=2), 0o600)
        except Exception as failure:
            # The management lock cannot exclude an independent operator writer.
            # Never check-then-overwrite during automatic recovery.
            raise PolicyError(f"{failure}; recovery data retained at {layout.state}, manual recovery required") from failure
    return {"changed": True, "state": params["state"]}


def check_target(params):
    if os.geteuid() != 0 or not params["expected_hostname"] or socket.gethostname() != params["expected_hostname"]:
        raise PolicyError("Require root and the explicitly approved target hostname")


def main():
    from ansible.module_utils.basic import AnsibleModule  # noqa: PLC0415 -- pure offline tests do not require Ansible

    module = AnsibleModule(
        argument_spec={
            "expected_hostname": {"type": "str", "required": True},
            "vendor_sha256": {"type": "str", "required": True},
            "expected_loaded_sha256": {"type": "str", "required": True},
            "recovery_loaded_sha256": {"type": "str", "default": ""},
            "state": {"type": "str", "choices": ["present", "absent"], "default": "present"},
        },
        supports_check_mode=True,
    )
    try:
        check_target(module.params)
        trusted_path(Path(PARSER), Layout())
        result = manage(module, Layout(), module.params)
    except (PolicyError, OSError, ValueError, KeyError, TypeError) as exc:
        module.fail_json(msg=str(exc))
    module.exit_json(**result)


if __name__ == "__main__":
    main()
