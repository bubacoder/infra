# Usage

For application lifecycle commands, see [application operations](../docker/README.md#service-operations).
For destructive maintenance and recovery, see [Runbooks](runbooks.md).

## Utility commands

Run from the repository root on the intended host:

| Command | Purpose |
| --- | --- |
| `task utils:get-public-ip` | Show the host's public IP |
| `task utils:versions` | Show installed OS and tool versions |
| `task backup:config` | Archive the private configuration directory locally |
| `task get-offline-data` | Download Docker-host app data/models and VM data to configured local/Proxmox storage |

Configuration archives contain private data: protect them and never publish their
contents. For application-data backups and recovery, see [Backup and recovery](backup.md).
Offline downloads use the network and storage; inspect the task and intended hosts
before starting them. Ollama and Kiwix default to the `localhost` profile;
the aggregate command keeps that profile and the Proxmox downloads. To select
another Compose or Kubernetes profile individually:

- `task offline:ollama PROFILE=<profile>` resolves the selected profile and
  pulls models through its reachable Ollama HTTPS route, using the same helper
  for Compose and Kubernetes. The profile must register
  `ai/ollama` and configure persistent model storage. The tracked Kubernetes
  example uses a CPU-only, 20 GiB `local-path` claim; review conversion and
  storage settings before applying it.
- `task offline:kiwix PROFILE=<profile>` uses labctl `config exec` to pass the
  selected profile's `STORAGE_KIWIX` directly to the downloader (default profile:
  `localhost`). Run it on the host with writable backing storage. For Kubernetes,
  the profile's Konverter NFS inventory must map that same Compose
  source path to the server export mounted read-only by Kiwix. The inventory
  translates the Kubernetes workload; it does not mount NFS on the task host or
  configure/migrate server exports.

## Most important URLs

**Dashboard (start here)**: `https://home.<domain>/`

Fallback (when Traefik reverse proxy is not yet configured):
- Proxmox direct access: `https://<proxmox_host>:8006/`

## External access

- CloudFlare tunnel for web based RDP & SSH access (via [Guacamole](https://guacamole.apache.org/)): `https://connect.<domain>/`
- Speedtest: `https://speedtest.<domain>/`
- WireGuard VPN:
  - Admin interface: `https://vpn.<domain>/`
  - Access: host: `vpn.<domain>`, port: `51820`
