# Acquisition-only CrowdSec agent

This role is the existing-host production counterpart to the
[CrowdSec LAPI role](../k3s_crowdsec/README.md). It is deliberately separate
from the acquisition-free bootstrap profile.

## Boundaries

- The agent runs `crowdsec -no-api -no-capi`; it cannot start a second LAPI or
  Central API writer.
- LAPI owns the database, CAPI/console identity and host firewall bouncer
  registrations. The agent receives only a dedicated machine credential for
  the internal LAPI Service.
- The agent owns the Hub/parser/scenario state and the acquisition ConfigMap.
  Acquisition changes restart only the agent, not LAPI.
- The agent has no Kubernetes service-account token and no inbound Service.
  Its NetworkPolicy denies ingress.
- Host logs are mounted read-only. The production profile currently selects
  host SSH authentication logs and K3s Traefik CRI logs only. Add application
  sources one at a time after parser, replay and log-rotation tests.
- The agent runs as UID 65532 with primary GID 1000 for the host backup
  reader. Supplemental groups `adm` (4) and `root` (0) provide read/traverse
  access to `auth.log` and `/var/log/pods` without root UID, capabilities, a
  writable host mount or a Docker socket. The broad `/var/log` mount is
  read-only and is the agent's explicit host-log boundary.
- The startup path requires a pre-seeded Hub catalog and credential file. It
  never downloads Hub content or registers a replacement identity.

## Inputs

The owning `k3s-crowdsec.yaml` playbook passes compiler-generated public
manifests and one private machine-credential file. The file must be mode
`0600`, regular (not a symlink), and contain `url`, `login` and `password`.
The role replaces the URL with the internal LAPI Service URL and stores only
the resulting credential in a Secret. It never prints or logs the value.

The first staging run creates the claim and private ownership receipt. A later
activation run applies the Secret, NetworkPolicy and Deployment. A missing
credential file or Hub catalog stops the rollout; do not regenerate identity to
bypass a failed migration.

## Verification

The role checks resource ownership, bound storage and rollout. Live acceptance
must additionally verify:

- `cscli lapi status` from the agent Pod;
- acquisition metrics for each selected source and no historical replay;
- parser/scenario selection with synthetic events;
- Pod replacement and log rotation;
- LAPI outage behavior and recovery;
- no inbound access to the agent and no CAPI/console identity on the agent.

See [the production migration runbook](../../../docs/crowdsec-k3s-migration.md).
