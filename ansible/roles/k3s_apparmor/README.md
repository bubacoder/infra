# K3s runtime AppArmor integration

Opt-in integration for the tested Ubuntu 26.04 platform. Extends the executable
attachment of Ubuntu's existing **named, unconfined `runc` profile** to K3s's
root-controlled release tree. It does not make application containers unconfined:
containerd still establishes its runtime-default container profile.

This prevents the unintended forced-stacking/application-profile attachment
demonstrated in [the acceptance guide](../../../docs/labctl-kubernetes-validation.md).
It is a narrowly scoped integration policy, not a substitute for container
security contexts or an upstream containerd upgrade.

## Scope and opt-in

The dedicated `ansible/playbooks/k3s-apparmor.yaml` targets only the explicitly
configured `k3s_apparmor_hosts` group. The K3s installer, bootstrap role selection,
application manifests and default inventories do not invoke it automatically.

Example inventory settings (substitute separately reviewed values):

```yaml
all:
  children:
    k3s_apparmor_hosts:
      hosts:
        k3s-node:
          k3s_apparmor_enabled: true
          k3s_apparmor_expected_hostname: k3s-node.example.com
          k3s_apparmor_vendor_sha256: "<unmodified-runc-policy-sha256>"
          k3s_apparmor_expected_loaded_sha256: "<initial-loaded-runc-policy-sha256>"
```

These checksums are different:

- `vendor_sha256`: bytes of the unmodified `/etc/apparmor.d/runc`.
- `expected_loaded_sha256`: the kernel policy hash, read from the securityfs
  profile entry whose `name` is exactly `runc`. This pins enrollment's actual
  loaded starting state, not just the on-disk file.

Collect these policy checksums through separately authorized read-only inspection.
Do not silently accept whatever policy is installed.

`k3s_apparmor_expected_hostname` is the complete kernel node name (`uname -n`),
including a domain suffix when present, not Ansible's shortened hostname.

No per-release runtime path or binary checksum is required. The generated
attachment accepts only:

```text
/var/lib/rancher/k3s/data/<exactly 64 lowercase hexadecimal characters>/bin/runc
```

AppArmor character classes enforce the directory length and alphabet; this is
not an unrestricted `*` or recursive `**` match. The fixed prefix and executable
name cannot be changed through inventory. `data/current` is not matched.

**Trust boundary:** future releases installed by root under this tree are
trusted, just as Ubuntu trusts package updates to `/usr/bin/runc`. This is not
per-binary attestation. The role validates root ownership and safe permissions
of the data tree and all currently installed matching runtime paths. It rejects
symlink runtime paths. Those checks are not a continuous monitor: the K3s
installation/update process must preserve root control over future files.

From `ansible/`, review the target before any approved application:

```bash
ansible-playbook -i inventory/inventory.yaml \
  -i ../config/ansible/inventory/inventory.yaml \
  playbooks/k3s-apparmor.yaml --limit k3s-node --check
```

Removing `--check` is a live security-policy change requiring separate approval.
Check mode parses the proposed profile without loading it and creates no
management state. Standard Ansible transport can still stage its module.

## Safeguards and ownership

The role-scoped module keeps the file change, reload and recovery transaction in
one operation. It:

1. Independently checks root execution and the approved hostname; the role also
   requires the tested Ubuntu release and explicit enable flag.
2. Requires root-controlled regular runtime files, executable permissions,
   and non-writable, nonsymlink ancestors.
3. Requires the approved vendor and loaded-policy hashes on first enrollment.
   It preserves the vendor policy body and existing `/usr/{bin,sbin}/runc`
   attachment; only the supported profile declaration is expanded.
4. Parses the complete candidate with `apparmor_parser --skip-kernel-load`
   before writing policy.
5. Uses a private state directory and an exclusive operation lock.
6. Saves content-addressed policy backups and prior receipts before changes.
   It atomically writes a pending receipt, the policy, and then the completed
   receipt after successful reload. Interrupted transactions can resume only
   with the same plan, or explicitly restore the original.
7. Refuses edits to managed policy, corrupted backups, unexpected loaded-policy
   changes.
8. Retains pending state and policy backups on failure and requires explicit
   recovery. It does not automatically write a rollback file: the operation lock
   cannot exclude independent operator writes, and check-then-rename could erase
   such an edit. Coordinate operator/package policy writes with this operation.

Managed paths:

| Path | Purpose |
| --- | --- |
| `/etc/apparmor.d/runc` | Existing distribution profile, with the approved attachment declaration |
| `/var/lib/k3s-apparmor/receipt.json` | Private ownership, policy checksums, attachment and transaction state |
| `/var/lib/k3s-apparmor/recovery/` | Immutable policy snapshots and retained prior receipts |

The role reloads **only** `runc`. It does not restart K3s, containerd, AppArmor or
applications; change sysctls; or modify containerd's shared or host-application
profiles.

Nevertheless, this is node-wide runtime integration: **new container starts and
exec operations can change behavior immediately**, including exec operations in
existing Pods. Existing processes are not automatically moved into new container
profiles. Infrastructure exceptions such as Cilium's explicit security settings
must remain separately reviewed.

## Runtime and package upgrades

Ordinary K3s upgrades need **no policy or inventory edits for a new release
hash**. Both old and new hash directories match, so existing shims are not
excluded when a release changes. Continue to approve upgrades normally,
preserve root ownership/permissions, and verify new Pod starts, exec, signals,
normal shutdown and denied operations. A different data-directory layout or
executable location requires a separate policy review; it must not silently
broaden the matching rule.

`/etc/apparmor.d/runc` is a distribution conffile. Coordinate AppArmor package,
policy-include and kernel/parser updates rather than running them concurrently
with this role. Do not overwrite `.dpkg-dist`/recovery files to clear a guard.
Before a reviewed vendor-policy update, restore this role's original profile,
complete and validate the package update, inspect the new source and loaded
hashes, then explicitly reenroll. Reenrollment accepts a different pinned vendor
source only from the restored state and retains old backups. Unexpected vendor
changes while managed fail closed.

## Rollback

With the same approved hostname and original vendor checksum, set:

```yaml
k3s_apparmor_state: absent
```

This restores and reloads the saved original profile; it does not unload it,
delete backups, stop workloads or remove receipts. Runtime binaries need not
still exist for restoration. Pending transactions can also use this explicit
restore operation.

If a reload completed but receipt persistence was interrupted, the loaded target
hash may differ from the saved starting hash. Inspect it independently and pass
`k3s_apparmor_recovery_loaded_sha256` only for that explicitly approved pending
recovery. The role otherwise refuses unknown loaded policy, including while
pending. Remove this one-time approval after recovery. If another actor changed
the source, stop for manual reconciliation; never discard the receipt or backups.

Restoration affects future runtime transitions, not already running workload
processes. Reverting their confinement requires separately approved Pod
replacement. A rollback can reintroduce host-application profile attachment;
review affected applications before replacing their Pods. The retained recovery
copy of the retired Mosquitto extension can be restored only through a separately
approved recovery operation; this role does not recreate per-application exceptions.
If the role reports drift or cannot verify rollback, stop and inspect the saved
policy/receipt and kernel state. Do not discard state or disable AppArmor to
proceed.

## Offline checks

```bash
python3 -m unittest tests.ansible.test_k3s_apparmor
```

Tests use temporary files and a fake policy loader. When the local AppArmor
parser is installed, an additional syntax check uses `--skip-kernel-load`.
No test loads policy, connects to a node or restarts applications. Native
managed application and Kubernetes canary results are described in
[the acceptance guide](../../../docs/labctl-kubernetes-validation.md).
Reboot and actual K3s-upgrade behavior require separate live lifecycle acceptance.
