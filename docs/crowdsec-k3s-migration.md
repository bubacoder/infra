# CrowdSec production K3s operations and recovery

Run recovery inside an approved maintenance window with the original state
recorded and a rollback decision point.

The acquisition-free bootstrap profile remains separate. Do not point the
Proxmox bootstrap playbook at an existing-host cluster, and do not reuse its
receipts.

## Target

- `security-crowdsec/bootstrap-crowdsec`: non-root LAPI with the migrated
  SQLite database, local machine credential, bouncer registrations,
  CAPI/console identity and console settings.
- `security-crowdsec/bootstrap-crowdsec-agent`: acquisition-only agent with a
  dedicated machine credential and the migrated Hub/parser/scenario state.
- `bootstrap-crowdsec` Service: internal stable ClusterIP. A host systemd unit
  forwards `127.0.0.1:7080` to it, preserving the host firewall bouncer's
  endpoint and key.
- K3s Traefik routes: unchanged. The header-only `publicaccess-k3s` chain stays
  in place; the Traefik plugin is not part of this migration.
- Docker CrowdSec and its data: stopped and retained unchanged for rollback.

The first acquisition scope is host SSH authentication logs and K3s Traefik
CRI logs. Add application sources only through a follow-up reviewed operation.

## Private inputs

Add the production profile to the private existing-host inventory. The
ClusterIP must be unused by another Service and inside the cluster's Service
CIDR. Do not use the example address without checking it.

```yaml
k3s_crowdsec_profile:
  namespace: security-crowdsec
  storage_class: local-path
  lapi_storage_size: 2Gi
  agent_storage_size: 1Gi
  lapi_cluster_ip: 10.43.0.70
  online_api: true
  console: true
  sharing: true
  lapi_resources:
    requests: {cpu: 100m, memory: 128Mi}
    limits: {cpu: "1", memory: 512Mi}
  agent_resources:
    requests: {cpu: 100m, memory: 128Mi}
    limits: {cpu: "1", memory: 512Mi}
  acquisition: [auth, traefik]
k3s_crowdsec_agent_credentials_file: /absolute/private/path/crowdsec-agent-credentials.yaml
k3s_crowdsec_start_enabled: false
k3s_crowdsec_forward_enabled: false
```

Keep the private credential file and all exported state under the protected
`config/recovery/` tree or another owner-private recovery location. Do not put
them in Git.

## Stage K3s resources without starting writers

Use the existing-host playbook with the private inventory and explicitly
disable activation during recovery staging. This creates or validates the
namespace, claims, policies, Service, ConfigMaps and private receipts. The
staging flags do not stop existing Pods or an existing forward; stop them
separately and verify that no Pod is using either claim before restoring.

```bash
ANSIBLE_CONFIG=ansible/ansible.cfg ansible-playbook \
  -i config/profiles/colony-k3s/inventory.yaml --limit colony \
  ansible/playbooks/k3s-crowdsec.yaml \
  -e k3s_crowdsec_start_enabled=false \
  -e k3s_crowdsec_forward_enabled=false
```

The playbook checks that the configured ClusterIP is unused or already belongs
to this LAPI. It does not start the loopback forward during staging.

## Restore CrowdSec state

Fence the Docker writer and keep the K3s deployments stopped before restoring.
For routine recovery, use the verified `core-crowdsec` SQLite export together
with the paired `crowdsec/data` and `crowdsec/agent` application files and the
protected agent credential. Restore the standalone SQLite export as
`crowdsec.db` on the LAPI claim without bringing over old WAL sidecars.

The retained cutover checkpoint is an older fallback. Its restore command
accepts the checkpoint's `manifest.json` and `etc/` and `data/` trees, not a
scheduled backup export.

After staging, restore only into the two explicitly selected, empty claims.
The helper allows an interrupted restore to resume with the same checkpoint,
refuses other non-empty destinations, verifies the recorded hashes before
writing, preserves the image's absolute data
symlink, normalizes ownership to UID 65532 / backup GID 1000 and re-checks the
SQLite database. Credentials stay owner-only; the database and non-secret
configuration are group-readable by the existing unprivileged backup identity.
The helper does not start any workload. Omit `--apply` to verify the checkpoint
manifest without accessing the cluster.

```bash
sudo python3 scripts/crowdsec/restore.py \
  --staging /var/lib/infra/crowdsec-migration \
  --namespace security-crowdsec \
  --lapi-claim bootstrap-crowdsec \
  --agent-claim bootstrap-crowdsec-agent \
  --kubeconfig /absolute/path/config/profiles/colony-k3s/kubeconfig \
  --context default \
  --apply
```

Then reconcile the automatic K3s volume view and require both new targets.
Stop if an existing claim already owns either target; do not suppress the
duplicate-target failure.

```bash
sudo python3 scripts/backup/k3s_volume_view.py --apply
sudo python3 scripts/backup/k3s_volume_view.py --check
```

The volume view targets are `crowdsec/data` and `crowdsec/agent`.

## Activate and verify

Only after the restore and export checks pass, run the same playbook with both
explicit acknowledgements and the loopback forward enabled:

```bash
ANSIBLE_CONFIG=ansible/ansible.cfg ansible-playbook \
  -i config/profiles/colony-k3s/inventory.yaml --limit colony \
  ansible/playbooks/k3s-crowdsec.yaml \
  -e k3s_crowdsec_start_enabled=true \
  -e k3s_crowdsec_cutover_acknowledged=true \
  -e k3s_crowdsec_forward_enabled=true
```

The playbook refuses activation while Docker CrowdSec is running. It starts
LAPI first, then the agent, then the loopback forward. Verify before accepting
the cutover:

1. LAPI and agent Pods are ready, with exactly one replica each.
2. `cscli` reports the preserved machine and bouncer identities.
3. The host bouncer shows a fresh pull through `127.0.0.1:7080`; its key and
   endpoint were not changed.
4. CAPI authentication, community blocklist behavior, signal sharing and
   console enrollment match the pre-migration state. Do not print credential
   files or paste unredacted status output.
5. Agent acquisition metrics show the SSH and Traefik sources. Synthetic
   parser checks pass; no historical alerts or bans appear at startup. The
   pinned 1.8.2 file source starts new files at end-of-file and only reads
   lines appended after startup; events written while the agent is down are
   therefore an accepted detection gap, not a replay backlog. Never use
   `mode: cat`, `use_time_machine` or a replay DSN for this migration.
6. A temporary decision for an isolated test client reaches the IPv4/IPv6
   ipsets and is enforced through `INPUT`/`DOCKER-USER`, then is removed.
7. An unrelated Pod cannot reach LAPI, while the host forward and agent can.
8. LAPI restart, agent restart and host reboot recover automatically without a
   second CAPI writer.
9. The CrowdSec export and isolated restore pass before the old Docker data is
   considered for cleanup.

Run the first K3s SQLite export after the agent has seeded its managed
acquisition file. The online backup is safe against the active database and
provides the first post-cutover recovery point:

```bash
python3 scripts/backup/run.py core/crowdsec \
  --host localhost --runtime kubernetes \
  --kubeconfig /absolute/path/config/profiles/colony-k3s/kubeconfig \
  --kube-context default \
  --volumes-root /var/lib/infra/k3s-volumes
```

The scheduled backup set already includes CrowdSec. Keep the old Docker profile's
`core/crowdsec` entry at `state: down` and retain its volumes and keys for rollback.

## Rollback

If any activation gate fails:

1. Scale down the K3s LAPI and agent; do not leave a second CAPI writer.
2. Stop and disable `k3s-crowdsec-lapi-forward.service`.
3. Start the original Docker CrowdSec writer using the supported Compose path.
4. Verify LAPI health, a fresh host-bouncer pull, and a controlled decision in
   the host ipset.
5. Preserve the native claims, receipts and migration export for diagnosis.

The old Docker configuration, database, keys and exported state are never
modified by this procedure. Cleanup of those assets is a separate approved
operation.
