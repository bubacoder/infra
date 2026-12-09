# Proxmox VE

> Proxmox Virtual Environment is a complete, open-source server management platform for enterprise virtualization. It tightly integrates the KVM hypervisor and Linux Containers (LXC), software-defined storage and networking functionality, on a single platform. With the integrated web-based user interface you can manage VMs and containers, high availability for clusters, or the integrated disaster recovery tools with ease.

See more: [Proxmox Virtual Environment - Open-Source Server Virtualization Platform](https://www.proxmox.com/en/proxmox-virtual-environment/overview)

Download: [Downloads - Proxmox Virtual Environment](https://www.proxmox.com/en/downloads/proxmox-virtual-environment)

- [Mobile Application](https://play.google.com/store/apps/details?id=com.proxmox.app.pve_flutter_frontend)
- [Scripts for Streamlining Your Homelab with Proxmox VE](https://tteck.github.io/Proxmox/)
- [Collection of tools for Proxmox](https://github.com/DerDanilo/proxmox-stuff)

Post-install configuration:
- [Package Repositories - Proxmox VE](https://pve.proxmox.com/wiki/Package_Repositories#sysadmin_no_subscription_repo)
- [Powertop](https://wiki.archlinux.org/title/Powertop) - Optimize power consumption and power management: `powertop --auto-tune`.

## Upgrade to Proxmox v9

[Upgrade from 8 to 9](https://pve.proxmox.com/wiki/Upgrade_from_8_to_9)

Highlights:
- In-place upgrade is available
- Check configuration before and after upgrade: `pve8to9 --full`

## Virtual machines

VM config location: `/etc/pve/qemu-server/<ID>.conf`

### Create a VM via CLI

[Proxmox VE `qm` command manual](https://pve.proxmox.com/pve-docs/qm.1.html)

See example: `create-ubuntu-server-vm.sh`

### Kernel Samepage Merging (KSM)

KSM is a memory-saving de-duplication feature.
See more: [Kernel Samepage Merging — The Linux Kernel documentation](https://docs.kernel.org/admin-guide/mm/ksm.html)

Check KSM statistics: `watch cat /sys/kernel/mm/ksm/pages_sharing`  
Note: a page is 4096 bytes.

### Proxmox VM Watchdogs

[Proxmox VM Watchdogs](https://tompaw.net/proxmox-vm-watchdogs/)

### Force stop a VM

If Proxmox is stuck terminating a VM, as last resort, the `kvm` process can be forcefully terminated.

Note: Force-killing the QEMU process can corrupt guest filesystems and lose in-flight
writes. Use the normal Proxmox shutdown/stop workflow first. Only consider
force termination as a last resort after confirming the exact VM and process,
and accepting the guest-data risk. Do not select a process with a broad `grep`
and kill it without independently verifying its VM ID.

```sh
# Get the PID of the `kvm` process of the VM:
ps -auwx | grep <VMID>

# Force kill the `kvm` process:
kill -9 <KVM_PID>
```

### Scheduled VM start/shutdown

To schedule starting and stopping a VM in Proxmox VE, create a file in `/etc/cron.d` e.g.:

```sh
sudo nano /etc/cron.d/vm-scheduler
```

Setup the scheduling, like:

```
# Start VM 100 at 8:00 AM
0 8 * * * root /usr/sbin/qm start <VMID>

# Stop VM 100 at 8:00 PM
0 20 * * * root /usr/sbin/qm stop <VMID>
```

## LXC Containers

The repository's managed provisioning workflow targets QEMU virtual machines,
not LXC containers. For current LXC creation options, use the
[Proxmox `pct` manual](https://pve.proxmox.com/pve-docs/pct.1.html). To open an
existing container console, run `pct enter <CTID>` on the Proxmox host.

### SMB/NFS mounts in LXC

Issue:
```
mount error(1): Operation not permitted
Refer to the mount.cifs(8) manual page (e.g. man mount.cifs) and kernel log messages (dmesg)
```

Direct CIFS/NFS mounts from an unprivileged container can be restricted by
Proxmox and the host kernel. Prefer mounting the share on the Proxmox host and
passing only the required path into the container when that matches the
security model. Do not make a container privileged or enable extra features
merely to bypass a mount error; review current Proxmox guidance and the
container's threat model first.
