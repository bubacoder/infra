Home Assistant Core - Open source home automation that puts local control and privacy first. Powered by a worldwide community of tinkerers and DIY enthusiasts. Perfect to run on a Raspberry Pi or a local server.

Home Assistant needs to set up to allow the Traefik reverse proxy (details: [HTTP - Home Assistant](https://www.home-assistant.io/integrations/http/))
For this, add to `${DOCKER_VOLUMES}/homeassistant/configuration.yaml`:

```yaml
http:
  use_x_forwarded_for: true
  trusted_proxies:
    - 172.16.0.0/12  # All Docker bridge networks
```

## Kubernetes access

The shared Compose file supports host networking for discovery. Kubernetes
uses `x-kubernetes: {hostNetwork: true, disableTraefik: true}` so the same
source can also run with `network_mode: none` in an isolated profile. Host
mode exposes TCP 8123 directly on the node; the converter cannot create the
ordinary Cilium ingress grant for a host-networked Pod.

`kubernetes-host-route.yaml` is the explicit, reviewed route for this
unsupported labctl case. It creates a Service selecting the host-networked
Pod and an `IngressRoute` for `https://ha.example.invalid/` with the same
`localaccess@file` boundary as Compose. The production route with the real
hostname is kept privately at
`config/kubernetes/homeassistant-host-route.yaml` and is intentionally outside
labctl receipts. Restore it with the idempotent platform-extras playbook:

```bash
ansible-playbook -i config/profiles/colony-k3s/inventory.yaml \
  ansible/playbooks/k3s-platform-extras.yaml \
  -e k3s_platform_extras_acknowledged=true
```

For a one-off manual apply, use the private kubeconfig and production context:

```bash
kubectl --kubeconfig config/profiles/colony-k3s/kubeconfig --context default \
  apply -f config/kubernetes/homeassistant-host-route.yaml
```

Home Assistant must trust the K3s Traefik Pod network for forwarded headers.
The required HTTP configuration is:

```yaml
http:
  use_x_forwarded_for: true
  trusted_proxies:
    - 172.16.0.0/12  # Docker bridge networks (rollback path)
    - 10.42.0.0/16   # K3s pod network (Traefik)
```

Home Assistant 2026.11+ migrates this YAML block into its private
`.storage/http` configuration once and then treats the stored configuration as
authoritative. After that migration, change `trusted_proxies` through the HTTP
integration's configuration UI/API, not only in `configuration.yaml`. Apply the
new value as pending, verify `https://ha.example.invalid/`, then promote it. Keeping
the YAML block consistent preserves a readable recovery reference.

Direct node listeners can conflict with other workloads; restrict TCP 8123
with host firewall rules. `network_mode: none` denies all Pod traffic and is
only for disconnected tests.

## References

- [Home Assistant](https://www.home-assistant.io/)
- [linuxserver/homeassistant - Docker Image](https://hub.docker.com/r/linuxserver/homeassistant)
- [HTTP - Home Assistant](https://www.home-assistant.io/integrations/http/)

## Backup

`backup.yaml` creates native `backup.create` backups of this Container
installation's full configuration, `.storage`, automations/secrets/custom
components and recorder state, plus a standalone SQLite export under
`${DB_BACKUP_ROOT}/automation-homeassistant/`. Provision an
administrator token in the ignored `secrets/homeassistant/backup-token` file (mode
`0600`) before running the backup.
See the [backup guide](../../../docs/backup.md) for scheduling, retention and snapshot selection.

### Obtain and save the administrator token

1. Sign in to Home Assistant with an **administrator** account.
2. Open your user profile (bottom of the sidebar), then the **Security** tab.
3. Under **Long-lived access tokens**, select **Create token** and name it
   `Homelab native backups`.
4. Copy the generated token immediately: it is shown only once. Save it on the
   Docker host, never in chat, tracked files or a shell command argument.

Run as the non-root backup user (`buba` on this host), without `sudo`. The private
parent directory must already exist and be owned by that user with mode `0700`.
Replace `YOUR_PROFILE` with the selected Compose profile name. This hidden prompt
saves mode `0600` and refuses to overwrite an existing token:

```bash
python3 - <<'PY'
import getpass
import os
from pathlib import Path

path = Path("/home/buba/repos/infra/config/profiles/YOUR_PROFILE/secrets/homeassistant/backup-token")
token = getpass.getpass("Paste Home Assistant token (hidden): ").strip()
if not token or any(character.isspace() for character in token):
    raise SystemExit("Token is empty or contains whitespace.")
fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
with os.fdopen(fd, "w") as output:
    output.write(token + "\n")
print("Token saved privately.")
PY
```

The scheduled backup selects Home Assistant when `automation/homeassistant` is
present in the services manifest with no entry-level state or with state `up`,
`restart`, or `recreate`. Saving a token alone does not select it. For token rotation, provision and validate
the replacement privately before revoking the old token in the same profile page.
References: [token creation](https://developers.home-assistant.io/docs/auth_api/#long-lived-access-token),
[native backup action](https://www.home-assistant.io/actions/backup.create/).

Validate activation or a rotated token with:

```bash
python3 scripts/backup/run.py --host YOUR_PROFILE automation/homeassistant
python3 scripts/backup/run.py --host YOUR_PROFILE automation/homeassistant --verify-latest
```

For a selected target, missing credentials report failure. Only the
exporter-created native duplicate is
removed after publication; pre-existing UI backups remain.

### Recovery

Recover `homeassistant.tar`, `database.sqlite3` and their checksum manifest. The
native archive includes `.storage` accounts/credentials/device/entity state,
YAML/secrets/automations, custom components and recorder DB/WAL. It is unencrypted
locally, protected by private staging and Kopia repository encryption; this
adapter's archive does not require a separate HA backup emergency key.

Use onboarding **Upload backup** with a compatible image. For manual Container
recovery, stop the destination, unpack the native archive's
`homeassistant.tar.gz`, and restore its `data/` contents into `/config`. Preserve
ownership and the matching recorder DB/WAL. If installing the separate standalone
SQLite export as `home-assistant_v2.db`, discard stale destination WAL/SHM instead.
Recover original host/Compose settings and keep restored automations isolated from
production devices until ready.

### Post-restore check

After an actual restore, sign in with the existing account, confirm expected
devices/entities and automations, inspect recorder history, and test one harmless
local action.
