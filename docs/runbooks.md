# Runbooks

## Dispose of an AWS bootstrap deployment

Follow [AWS teardown](bootstrap-aws.md#teardown) for the destroy-plan, shutdown,
resource verification and cleanup procedure, including how to retry final cleanup.

## Backup and recovery

See [Backup and recovery](backup.md) for backup operations and snapshot selection,
then follow the application README's recovery steps for the selected service.

## Rebuild or replace a Docker host - recommended method

Before rebuilding, preserve the private host configuration and use
[Backup and recovery](backup.md) to identify and verify the data needed for
recovery.

- For a bootstrap-managed host, resume or replace it only through its original
  [AWS deployment](bootstrap-aws.md) or
  [Proxmox deployment](setup.md), with the original input and state directory.
  Do not initialize a fresh deployment or swap system disks to bypass ownership
  and recovery checks.
- For an inventory-based installation, follow
  [Manual installation](manual-setup.md).

This repository does not define a generic system-disk reassignment procedure.
VM identity, storage mounts, SSH host identity, and bootstrap ownership differ
by deployment; a disk-swap workflow must be reviewed and documented for the
specific host before use.

## Rebuild or replace a Docker host - "blue-green"

Note: This method is a bit unconventional but simplifies the deployment (and possible rollback) procedure a lot.
A new VM is used to deploy the OS, then the new system disk is attached to the old VM, which is already configured (MAC address, start at boot, start order, protection, USB devices...)

Hosts involved:
- `OLD`: perform on the old host
- `NEW`: perform on the new host
- `PVE`: perform on the Proxmox VE host

Steps:

- OLD: Install the new host using `vm/proxmox/create-ubuntu-server-vm.sh`
- OLD: Apply Ansible using `ansible/apply-homelab.sh`
- OLD: Transfer container images to save bandwidth (Optional, see: [Docker](../docker/README.md))

Optional: copy **Server Host Key**, an RSA, ED25519, or ECDSA private key

- NEW: Create mount point: `mkdir -p /mnt/local/storage/`
- NEW: Add `/mnt/local/storage/` to `/etc/fstab`, e.g.: `/dev/disk/by-uuid/<uuid-of-storage> /mnt/local/storage ext4 defaults 0 0`
- NEW: Shutdown the VM

- PVE-NEW: OS Disk -> Disk Action -> Reassign Owner -> select OLD
- PVE-OLD: Options -> Boot Order -> Set the NEW disk to 1st position

- OLD: Shutdown, then start the VM

- OLD: Create symlink to repos: `ln -s /mnt/local/storage/repos ~/repos`
- OLD: Start services using `task docker:apply`

- PVE: After verification, delete the temporary VM
