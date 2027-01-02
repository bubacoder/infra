WireGuard® is an extremely simple yet fast and modern VPN that utilizes state-of-the-art cryptography. It aims to be faster, simpler, leaner, and more useful than IPsec, while avoiding the massive headache.
It intends to be considerably more performant than OpenVPN. WireGuard is designed as a general purpose VPN for running on embedded interfaces and super computers alike, fit for many different circumstances.
Initially released for the Linux kernel, it is now cross-platform (Windows, macOS, BSD, iOS, Android) and widely deployable. It is currently under heavy development,
but already it might be regarded as the most secure, easiest to use, and simplest VPN solution in the industry.

Android - configure application exclusion, e.g. Android Auto: Open the Wireguard app, edit the profile, click "All Applications", select the application you want to exclude.

## References

- Home: https://www.wireguard.com/
- Source: [GitHub - wg-easy/wg-easy: The easiest way to run WireGuard VPN + Web-based Admin UI.](https://github.com/wg-easy/wg-easy)
- Migration Guide: [Migrate from v14 to v15](https://wg-easy.github.io/wg-easy/latest/advanced/migrate/from-14-to-15/)

## Authentik

wg-easy v15 uses native OIDC for Authentik's `admins` group. WireGuard peer keys
and UDP traffic remain independent of browser SSO. Traefik still limits the UI
to LAN/VPN through `localaccess@file`.

### Setup

Set `WG_EASY_AUTHENTIK_CLIENT_ID` under `environment` and reference an
owner-private file for `WG_EASY_AUTHENTIK_CLIENT_SECRET` under `secrets` in the
`security/wg-easy` services-manifest entry. Create the Authentik application,
replacing `HOST` with the selected host profile (`localhost` for the local symlink):
Run the recreate command on the intended Docker host and verify its hostname
profile corresponds to `HOST`; the command uses the local Docker target.

```bash
scripts/authentik-apps.py --host HOST --application wg-easy --apply
scripts/labctl service recreate security/wg-easy
```

Password authentication remains disabled. Before starting wg-easy, ensure an
administrator can complete OIDC login through Authentik. For a v14 migration,
import `wg0.json` into a separate v15 state directory and verify OIDC access
before retiring the v14 deployment. Never mount v15 over the v14 state; retain
v14 data as the rollback source.

The registered callbacks are `https://vpn.<domain>/api/auth/oidc/callback` and
`https://vpn.<domain>/api/auth/oidc/link`.

### Future Hardening

The current OIDC mapping marks every Authentik user's email as verified. Before
relying on email-based account linking beyond the initial administrator setup,
consider creating a dedicated `wg-easy-email-verified` Authentik group and
emitting `email_verified: true` only for its members. This makes email
verification an explicit, reviewable approval rather than trusting every local
or break-glass account.

### Verify

Confirm an `admins` member can sign in through OIDC, a non-member is denied,
the imported peers remain intact, and WireGuard clients continue connecting.

## Kubernetes preparation

The converter supports the explicit `NET_ADMIN` and `SYS_MODULE` capabilities,
UDP 51820 publication and the OIDC environment. Use a per-stack converter file
with the kernel module path kept as a hostPath:

```yaml
version: 1
namespace: security-wg-easy
storage:
  hostPaths: [/lib/modules]
```

A public example is [converter/wg-easy.yaml](../../../config-example/profiles/kubernetes/converter/wg-easy.yaml).
The profile's storage policy must also map the `/etc/wireguard` data directory
to an appropriate claim and restore the v15 state before startup. Keep
`/lib/modules` read-only and verify the node has the WireGuard module or kernel
support. The UDP service requires an available LoadBalancer/NodePort address
and firewall path; Traefik only covers the web UI. Verify external peer
handshakes, forwarding and DNS, not just Pod readiness. Restore the original
OIDC client settings and peers before disabling password authentication.

The Kubernetes profile registers this stack using the same
`secrets/wg-easy/WG_EASY_AUTHENTIK_CLIENT_ID` and
`WG_EASY_AUTHENTIK_CLIENT_SECRET` references as Colony. Keep the files
private and verify the Authentik provider accepts the target redirect URI.
A disposable deployment started `wg0`, published UDP 51820 and served the
initial setup UI. An external peer handshake and restored v15 state remain
target acceptance checks.

## Backup

`backup.yaml` exports `wg-easy-v15/wg-easy.db` online each night under
`${DB_BACKUP_ROOT}/security-wg-easy/`, preserving accounts, OIDC links,
server/peer keys and interface settings without interrupting the VPN. B2 pairs
it with `wg0.conf`; restore the original services-manifest settings, private
credential files, Authentik settings and keys.
See the [backup guide](../../../docs/backup.md) for commands, retention and snapshot selection.

### Recovery

1. Stop only the destination wg-easy. Restore the standalone `database.sqlite3`
   as `${DOCKER_VOLUMES}/wg-easy-v15/wg-easy.db`, removing stale destination WAL/SHM.
2. Restore paired `wg0.conf`, original services-manifest OIDC settings, private
   credential files and ownership, then start the matching v15 image. Restore Authentik access first
   when password authentication is disabled.
3. The database is authoritative and interface configuration is regenerated;
   do not rerun initial setup or generate new server/peer keys. Preserve v14
   rollback state separately rather than mounting v15 over it.

### Post-restore check

Confirm the peers and server public key recorded by the selected backup, sign in through
OIDC, and connect one existing WireGuard client. Check its handshake and LAN access.
