# Backup and recovery

> **Production state (2026-12-28):** database exports use the Kubernetes
> runtime, and file-backed exports use the K3s volume view at
> `/var/lib/infra/k3s-volumes`. The daily export, latest-view snapshot and
> prune jobs are installed with those explicit settings. Kopia's existing
> application source path `/sources/local/docker-volumes` now points at that
> K3s view; the old Docker tree is mounted separately at
> `/sources/local/docker-volumes-rollback` and is not the active source.
> Physical PostgreSQL data has a supplementary Kopia source; logical exports
> remain the authoritative restore path.

Kopia B2 snapshots checked database/native exports separately from application
files. Application-specific recovery steps live in the service READMEs below.

## Coverage and storage

Set the host paths in `config/profiles/<host>/services.yaml` defaults:

```yaml
defaults:
  environment:
    DOCKER_VOLUMES: /mnt/docker-volumes
    DB_BACKUP_ROOT: /path/to/backup-disk/db-backups
```

The export root must exist outside Docker volumes. **It is recommended to store it
on a second physical disk, separate from the disk holding application volumes.**
Replace the example path with your own disk location. The directory must
belong to the non-root backup user and have mode `0700`. Export files are private
(`0600`). Kopia mounts both sources read-only; applications do not receive access
to the export directory.

| Data/job | Location or Kopia source | Daily time, host local |
|---|---|---|
| Export generation | `${DB_BACKUP_ROOT}/<category>-<service>/<UTC timestamp>/` | 00:05 |
| Prepare latest view and database/native snapshot | Host job → `/sources/local/db-backups` | 01:15 |
| Application-file snapshot | `/sources/local/docker-volumes` | 01:20 |
| Coverage verification and local pruning | Host job | 03:00 |

Both snapshot policies retain latest 10, hourly 48, daily 7, weekly 4, monthly 6
and annual 0 snapshots. These categories overlap. Local retention keeps seven
completed exports per service after remote coverage passes. New database snapshots
contain only the latest usable verified export per service, not all seven local exports.

### Latest-only database snapshot view

`${DB_BACKUP_ROOT}/latest/` is a real directory containing real service/timestamp
directories and hard-linked artifact files, including `manifest.json`. Kopia mounts
this view read-only at `/sources/local/db-backups`; the local timestamped history
remains outside that mount. For example:

```text
${DB_BACKUP_ROOT}/
├── tools-vaultwarden/<timestamp>/database.sqlite3  # local history
└── latest/tools-vaultwarden/<timestamp>/database.sqlite3  # same inode
```

Hard links add directory entries without another copy of the file contents. They
require the same filesystem, which placing the view under the export root provides.
Published exports must remain immutable: writing through either pathname changes
the same file. Directory symlinks are not used; backing up a link alone does not
back up its target's contents.

The host `latest.py` job holds a view lock through preparation and the foreground
Kopia upload. It locks each service while selecting and verifying its exports,
checks hashes/native format, and builds the replacement view before installing its
contents. **One service failure does not block the others or the Kopia DB upload.**

- Each service uses its newest valid export. If the newest is invalid, older local
  exports are tried and revalidated; the failure remains explicitly reported.
- A valid export older than 24 hours is still included as that service's latest
  available recovery point, with a stale-export warning. Future/invalid publication
  times are rejected.
- If local selection fails (including a busy service lock), the previous frozen
  export is revalidated and reused when available. If no usable export exists,
  only that service is omitted, with an explicit error.
- Kopia snapshots all available verified exports. After a successful upload, the
  command exits **1** and logs **DEGRADED** if any service was stale, failed validation,
  used a fallback or was omitted. Exit **0** means all configured services were
  included with valid recent exports; an export-job failure is also recorded by
  the independent `run.py --run-all` job.

Global failures such as a wrong mount, view-lock contention, inability to install
the view or a Kopia upload error still fail the job. If no service has a usable
export, the previous view is preserved and no empty snapshot is uploaded. Abandoned
staging is removed on the next run. Service exports can continue after the hard
links have been created without modifying the frozen selection.

The `latest/` root itself stays in place so Docker's bind mount remains valid. Each
successful refresh removes superseded links. Deleting a local history pathname does
not invalidate a linked file still in the view. Snapshot paths retain their timestamp
component, so remote coverage still identifies the exact local export.

The DB policy is **manual-only in Kopia**; the host cron job provides its daily
schedule. Use `latest.py` for ad-hoc DB snapshots too, so preparation and uploading
share the lock. The Kopia UI or a direct snapshot command bypasses that coordination.
`--prepare-only` is for migration/maintenance when DB uploads are stopped.

### Applications and recovery instructions

| Export target | Artifacts | Application recovery |
|---|---|---|
| `tools/vaultwarden` | `database.sqlite3` | [Vaultwarden](../docker/tools/vaultwarden/README.md#recovery) |
| `tools/guacamole` | `database.dump`, `globals.sql` | [Guacamole](../docker/tools/guacamole/README.md#recovery) |
| `dev/gitea` | `database.sqlite3` | [Gitea](../docker/dev/gitea/README.md#recovery) |
| `ai/open-webui` | `database.sqlite3`, `database-chroma.sqlite3` | [Open WebUI](../docker/ai/open-webui/README.md#recovery) |
| `automation/n8n` | `database.dump`, `globals.sql` | [n8n](../docker/automation/n8n/README.md#recovery) |
| `database/postgresql` | `database-<name>.dump`, `globals.sql` | [PostgreSQL](../docker/database/postgresql/README.md#recovery), [Mattermost](../docker/tools/mattermost/README.md#recovery) |
| `database/mongodb` | `database.archive.gz` | [MongoDB](../docker/database/mongodb/README.md#recovery), [UniFi](../docker/infra/unifi-network-application/README.md#recovery) |
| `database/couchdb` | Staged `couchdb/data/` and `couchdb/etc/` | [CouchDB](../docker/database/couchdb/README.md#recovery), [Obsidian](../docker/tools/obsidian/README.md#recovery) |
| `security/authentik` | `database.dump`, `globals.sql` | [Authentik](../docker/core/authentik/README.md#recovery) |
| `media/photo/immich` | `database.dump`, `globals.sql` | [Immich](../docker/media/photo/immich/README.md#recovery) |
| `security/wg-easy` | `database.sqlite3` | [wg-easy](../docker/security/wg-easy/README.md#recovery) |
| `automation/homeassistant` | `homeassistant.tar`, `database.sqlite3` | [Home Assistant](../docker/automation/homeassistant/README.md#recovery) |
| `ai/qdrant` | `full.snapshot`, `inventory.json` | [Qdrant](../docker/ai/qdrant/README.md#recovery-and-post-restore-check) |
| `core/crowdsec` | `database.sqlite3` | [CrowdSec recovery](crowdsec-k3s-migration.md#restore-crowdsec-state) |

CrowdSec is included in the scheduled set after its K3s claims and first
verified export; Colony now schedules 14 targets including Home Assistant.

Every export includes `manifest.json` with artifact sizes and SHA-256 hashes.
Export IDs are independent of Compose directory categories. In particular,
`security/authentik` remains the backup target and export-history ID; its
definition is loaded from `docker/core/authentik/backup.yaml`.
The backup CLI also accepts `core/authentik` and resolves it to that existing ID,
so either spelling uses the same export history.
Home Assistant is selected when `automation/homeassistant` is present in the
services manifest with no entry-level state or with state `up`, `restart`, or
`recreate`. A token or existing export directory alone does not select it.
For a selected target, missing credentials report failure.

### Coverage boundaries

- Scrutiny, Grafana and Uptime Kuma are intentionally excluded from dedicated
  database exports. Other services' files may be in the application snapshot, but
  raw live databases do not have the exporter's consistency guarantees.
- Shared PostgreSQL discovers every non-template database. `productsearch` has
  database coverage; its external-repository application recovery dependencies
  have not been inventoried here.
- Obsidian's primary vault uses the separate **repos** source. Immich's original
  library and external photos must be recovered separately from its DB; confirm
  the relevant media-source coverage rather than assuming all external mounts
  are included in the application-volume source.
- Docker named volumes are not automatically captured by the bind-source
  snapshot. Immich's PostgreSQL named volume is covered by its logical export;
  its downloaded model cache is rebuildable. Original ignored secrets and image
  versions still need recoverable copies.
- B2 is the off-host repository. Local staging is not an independent backup.
  The NAS destination is unavailable after disk failure; independent on-site,
  WAN-free recovery remains unfinished. Verify the separate off-host `config/`
  copy and access to repository passwords, application secrets and unlock methods.
  Independent on-site recovery is a separate offline-resilience work item.

## Everyday operations

Run from the repository root on the Docker host. Replace the example target with
an entry from the table. `--host <name>` selects another host configuration;
the default is `config/profiles/localhost`.

```bash
python3 scripts/backup/run.py tools/vaultwarden --dry-run
python3 scripts/backup/run.py tools/vaultwarden
python3 scripts/backup/run.py tools/vaultwarden --verify-latest
python3 scripts/backup/run.py --run-all
python3 scripts/backup/latest.py
python3 scripts/backup/run.py --prune-all --keep-local 7
```

`--verify-latest` validates the current local export's hashes and native format;
it does not prove remote coverage or a full application restore. `--prune-all`
verifies remote coverage even when fewer than seven exports exist. Only successful
coverage permits deletion, including Open WebUI model-revision pruning.

Preview/install the three managed cron entries as the backup user with Docker access:

```bash
python3 scripts/backup/schedule.py --time 00:05 --snapshot-time 01:15 --prune-time 03:00 --keep-local 7
python3 scripts/backup/schedule.py --time 00:05 --snapshot-time 01:15 --prune-time 03:00 --keep-local 7 --apply
```

Changing these values updates only this project's export/snapshot/prune entries; other jobs
are preserved. `--remove --apply` removes those entries. The prune job records
`--kopia-source /sources/local/db-backups` and
`--kopia-volumes-source /sources/local/docker-volumes`. Ensure exports finish
before the DB snapshot, and pruning starts after both snapshots complete.

### K3s volume view

File-backed exports and paired application files need a stable host view of
K3s local-path claims. `scripts/backup/k3s_volume_view.py` discovers every
bound PVC, derives its target from the namespace and live Pod mounts, and
resolves the current PV directory names from Kubernetes on every run. Targets
are stored in PVC annotations and the automatically maintained private
`config/backup/k3s-volume-view-targets.json` cache, so PVC recreation, new
workloads and scaled-to-zero applications do not need a hand-maintained map.
Only nonstandard application layouts need a code-level override; host sources
for Frigate and the gated PostgreSQL path are built in.

`k3s-volume-view.service` runs the resolver after `k3s.service` and
`infra-postgresql-storage.service`, before Docker, and is a Docker dependency.
It prunes stale mounts and creates missing ones, and can be rerun safely. It
waits for the Kubernetes API and fails closed rather than starting Kopia with
an incomplete view. No static fstab entries are required. Install and update
the unit through `ansible/playbooks/k3s-backup-view.yaml`; do not hand-edit the
installed unit.

```bash
# Read-only verification (root is required to inspect the K3s storage roots).
sudo /home/linuxbrew/.linuxbrew/bin/python3 \
  scripts/backup/k3s_volume_view.py --check

# Reapply the automatic view after a target/layout change.
sudo /home/linuxbrew/.linuxbrew/bin/python3 \
  scripts/backup/k3s_volume_view.py --apply
```

Kopia mounts this view at its existing application source path
`/sources/local/docker-volumes`, so policies and paired-file checks keep their
identity. The old Docker tree remains mounted read-only at
`/sources/local/docker-volumes-rollback` for rollback inspection, but is not a
scheduled source. Do not delete the Docker tree or its B2 snapshots until the
separate retention/cleanup review.

The view has 62 entries. Code-server and Obsidian now mount the live
`/home/buba/repos` and `/home/buba/repos/today/vault` host paths respectively,
so `code-server/repos` and `obsidian/vaults` are intentionally absent from the
application-volume view. The separate **repos** Kopia source protects that live
tree. The old copied claims remain available for rollback but are no longer
mounted into the view or included in application snapshots.

### Kubernetes export runtime

Every export target has a Kubernetes runtime path. PostgreSQL-backed targets,
MongoDB, CouchDB, Qdrant and Home Assistant use the selected K3s workload or a
loopback port-forward. SQLite exports read their files directly from the K3s
volume view; they do not contact the stopped Docker containers. Each supported
target declares its namespace, workload and container in the
`runtime.kubernetes` section of its `backup.yaml`. Kubernetes mode requires an
explicit absolute kubeconfig and context on the backup host, plus `kubectl`.
The Colony K3s profile kubeconfig uses context `default`; the normal
`kubectl` context is `colony`; `k3s` is the separate Proxmox trial and must not
be selected for production exports. Production examples:

```bash
python3 scripts/backup/run.py database/postgresql \
  --runtime kubernetes \
  --kubeconfig "$PWD/config/profiles/colony-k3s/kubeconfig" \
  --kube-context default --volumes-root /var/lib/infra/k3s-volumes
python3 scripts/backup/latest.py \
  --runtime kubernetes \
  --kubeconfig "$PWD/config/profiles/colony-k3s/kubeconfig" \
  --kube-context default --volumes-root /var/lib/infra/k3s-volumes
python3 scripts/backup/schedule.py \
  --runtime kubernetes \
  --kubeconfig "$PWD/config/profiles/colony-k3s/kubeconfig" \
  --kube-context default --volumes-root /var/lib/infra/k3s-volumes --apply
```

For an existing schedule still using `config/recovery/phase4/kubeconfig`,
keep the compatibility link until the installed schedule uses the profile path
and a scheduled run succeeds.

On the backup host, check the last 24 hours of database backup coverage:

```bash
task backup:check -- --volumes-root /var/lib/infra/k3s-volumes
```

The task checks the newest completed local export for every configured target
against the Kopia export and application snapshots. It exits nonzero if an
export is missing, stale, or lacks coverage for any required file. It does not
export data, create snapshots, prune backups, or perform a restore. On Docker
hosts, omit `--volumes-root` to use the host profile's volume path.

The exporter finds exactly one ready Pod with the configured instance label.
PostgreSQL uses the container's `gosu postgres` before `psql`, `pg_dump` and
`pg_restore --list`; MongoDB reads its root credential from the container and
streams `mongodump --archive --gzip`. MongoDB scales the configured writer
Deployment to zero for the dump and restores its previous replica count. The
writer must be in the same backup runtime configuration. Keep these exports
outside labctl deployments; scaling is a maintenance operation.

Home Assistant uses a loopback port-forward for its backup API; its native
archive must still appear under the configured host data view and its token
must remain in the host profile's private secrets. A missing host path fails
the export rather than silently using another copy. `--run-all`, `latest.py`
and the schedule's export/snapshot entries carry the selected runtime.
Pruning remains a Kopia coverage operation.

On 2026-12-24, disposable K3s exports of shared PostgreSQL (three databases
plus roles) and MongoDB passed local manifest, checksum and native validation.
MongoDB returned from 1 to 0 to 1 writer replica, and both archives were verified
by `verify_latest` through the same runtime. A Qdrant collection and its native
snapshot passed through a loopback port-forward. A CouchDB database and the
required system databases passed through the container-local API; the export
copied shards from the mounted host view. A Home Assistant native backup and
standalone recorder database passed through a loopback port-forward with the
host data view mounted over SSHFS. SQLite export remains file-based and is
covered by the backup tests.

A complete 13-target `run.py --run-all --runtime kubernetes` rehearsal then
exported every configured target. The first pass exported 11; fixture issues
were a wrong synthetic Open WebUI model revision and an expired Home Assistant
token. After correcting them, `latest.py --prepare-only --runtime kubernetes`
verified all 13 targets and built the latest view. A separate Docker network-
isolated restore from that view recovered one Mattermost user and three posts
into a fresh PostgreSQL 18 cluster. A fresh MongoDB 7 restore recovered 91
`unifi` collections, 10 `unifi_stat` collections and the synthetic probe document.
These are synthetic schedule/recovery checks, not production data or a
substitute for target credentials, storage and B2 verification.

**Production cutover evidence (2026-12-28):** all 13 targets exported through
the Kubernetes runtime, and `latest.py` verified all 13 before publishing the
recorded DB snapshot. The K3s volume view then passed a
current production Mattermost restore: 99 tables, 11 users and 10 file
references; a synthetic account authenticated through the restored
application and an existing attachment was present on disk. The PostgreSQL
cluster was relocated to `/var/lib/infra/postgresql` with its system
identifier and table counts intact. The first full K3s-view application
snapshot completed and is recorded in private migration evidence; all 13
targets then passed B2 export/paired-file coverage checks. Its 107 GB logical
size exposed a K3s path mismatch: Immich's data claim mounts at `/data`, so
`encoded-video` and `thumbs` are at the application root instead of under
`library/`. The ignore rules now cover both layouts; the next estimate is
24.7 GB. The manual physical PostgreSQL source is active; its snapshot ID is
recorded in private migration evidence. Logical exports remain the
authoritative restore path. Scheduled application snapshots on 2026-12-29 and
2026-12-30 completed with zero errors; the snapshot IDs are recorded in private
migration evidence. After the live-host repository/vault
exclusions, the next source estimate is 8.5 GB. Old recovery data must not be
pruned until the next policy-correct scheduled cycle and the restore evidence
have been reviewed together.

### Migrate the existing whole-history DB source

Run as the non-root backup user on the Docker host, outside an active DB upload.
The commands below use the default host configuration; add `--host <name>` to the
host backup commands when needed.

1. Disable Kopia's automatic DB schedule and refresh the server:
   `python3 scripts/backup/kopia_schedule.py --apply`. Application scheduling and
   DB retention/ignores are still managed by `snapshots.yaml`.
2. Ensure fresh exports exist (`python3 scripts/backup/run.py --run-all`), then
   populate the private view: `python3 scripts/backup/latest.py --prepare-only`.
   Do this before recreating Kopia so Docker does not create a root-owned directory.
3. Recreate Kopia with the updated bind mount:
   `scripts/labctl service recreate core/kopia`.
4. Run `python3 scripts/backup/latest.py`. The command checks that the running
   container actually mounts `DB_BACKUP_ROOT/latest` read-only at the DB source,
   refusing an old whole-history mount. Inspect the new snapshot: it should contain
   one timestamp directory per service. Restore a sample to a separate directory
   and verify its manifest hashes/native format.
5. Install the three host jobs with `python3 scripts/backup/schedule.py --apply`.
   Check coverage with the normal prune job after the application snapshot completes.

The source path and its existing snapshot history are preserved. Old snapshots
continue to contain multiple generations until their retention expires; exclusions
or the new mount do not rewrite them. Kopia still deduplicates shared content, but
new snapshots no longer repeatedly include the entire local history. During a
service outage, its last verified export can remain in new snapshots until a
valid replacement becomes available; its original timestamp and stale warnings
make that reduced freshness explicit.

### Snapshot policies and exclusions

Kopia-managed schedules and retention are declared in
[`snapshots.yaml`](../docker/core/kopia/snapshots.yaml):

```bash
python3 scripts/backup/kopia_schedule.py
python3 scripts/backup/kopia_schedule.py --apply
python3 scripts/backup/kopia_policy.py
python3 scripts/backup/kopia_policy.py --apply
```

Commands preview by default. The schedule command manages both active sources and
manual-only legacy sources, applies their source-specific ignores and refreshes
the running server. Its control address defaults to `http://127.0.0.1:80` inside
the container; override with `--server-address` when needed. The ignore-only command
targets `root@nest:/sources/local/docker-volumes`; use the schedule command's apply
afterward to refresh the running server immediately.

The active DB source is also manual-only, with managed retention and ignores. Its
01:15 host schedule is managed by `schedule.py --snapshot-time`, not Kopia's server.

The application policy combines all service `files.ignore` lists, including
disabled services with remaining volumes. YAML is authoritative: removing a
pattern removes its explicit policy rule on the next apply. Shared/legacy rules
live in [`docker/backup.yaml`](../docker/backup.yaml).

Live database files replaced by exports, disposable logs/caches and generated
media are excluded. Immich's native SQL archives stay local but are excluded from
B2 in favor of the checked exports. Open WebUI vector files and its pinned offline
model stay included. Overpass application data stays included; the legacy `/overpass`
rule is root-anchored. The DB source excludes incomplete staging and lock files,
and the volume source excludes `/db-backups`.

Kopia also reads `.kopiaignore` files and detects valid `CACHEDIR.TAG` markers.
Application policy rules do not apply to the separate DB source. Exclusions do
not delete local files or immediately remove data from retained snapshots.

### Troubleshooting coverage failures

Inspect `~/infra-db-backup.log`, source-host free space and both Kopia source
statuses. A failed export does not prevent attempts for the remaining services.
The latest-view job isolates service failures: healthy services are snapshotted,
stale or fallback exports are explicitly reported, and only services with no
verified recovery candidate are omitted. A **DEGRADED** exit after a completed
snapshot means a service needs attention, not that all backups stopped. Fix that
service's export problem and rerun `latest.py`; a busy service can retry after the
exporter finishes. Application-file snapshots run independently. Check that `latest/` is owned by the backup
user with mode `0700`, and that the container has been recreated with its new mount.
If snapshots are unavailable, stale or missing required paths, pruning fails and
older exports remain local. Check the configured paths, snapshot errors, export
timestamps and paired-file inventory before changing retention. An interrupted
MongoDB job can leave UniFi stopped; check its running state.

## General recovery

1. Select a completed export in `/sources/local/db-backups` and its required
   application state in `/sources/local/docker-volumes`. The verifier reports
   both snapshot IDs and end times. All declared paired paths must be present in
   one application snapshot; the eligible snapshots start after export publication.
2. Restore to a separate destination, verify artifact sizes/hashes against
   `manifest.json`, and check the native format. Use the appropriate application
   README above for destination paths, compatible images, ownership and secrets.
   For an isolated restore, `scripts.backup.runner.verify_artifacts` checks local
   files against the target and manifest without invoking the source DB client.
   Check paired paths separately and run native checks at the destination.
   See the [PostgreSQL rehearsal](../docker/database/postgresql/README.md#isolated-rehearsal).
3. Recover the original host/Compose configuration, repository password and
   application keys. Database backups do not replace master passwords, recovery
   codes or independent unlock material. Restore identity before dependent SSO apps.
4. Stop the destination app while installing its DB and paired state. Use matching
   engine tools/images, restore required roles before databases, and follow the
   app's post-restore check before switching clients or enabling automation/sync.

Database exports and later file snapshots are **not a transactionally simultaneous
capture**. Missing attachment references, repository state or vector files can
require application-specific reconciliation. Authentik and Immich recovery needs
more than their DB exports; their manifests do not declare an exhaustive paired-file
inventory. A coverage check or native artifact restore is not proof of full app recovery.

Historical `/sources/nest/docker-volumes` and nested `db-backups` sources are
manual-only, with older snapshots still available. A historical whole-volume
snapshot stores exports beneath `db-backups/`; the new DB snapshot starts directly
with `<category>-<service>/`. Inspect the selected root when recovering old data.

## Application backup manifests

The first-release `version: 1` schema separates export settings from file coverage:

```yaml
version: 1
databases:
  engine: postgresql
  container: n8n-postgres
  database: n8n
  user: root
files:
  root: n8n
  required:
    - config
    - binaryData
  ignore:
    # Live storage is covered by the logical database export.
    - /n8n/postgres-data
```

- `databases` is one database/native exporter mapping, including engine-specific
  options such as `additional_databases`, `all_databases` and archive validation.
- `files.root` is relative to `DOCKER_VOLUMES`; `files.required` is relative to that
  root. Both keys must be specified together. Requirements verify paired coverage;
  they are not a whitelist of what Kopia snapshots.
- `files.offline_model` configures Open WebUI's pinned archive; its exact archive
  and manifest paths must also appear in `files.required`.
- `files.ignore` patterns are relative to the **whole application snapshot source**,
  not `files.root`. Quote globs and anchor specific roots with `/`. Kopia sorts
  policy patterns, so avoid order-dependent negation exceptions in these lists.

Files-only manifests omit `databases`; database-only exports may omit `files`.
Unknown fields, unsupported versions and the old flat layout are rejected.

## Implementation appendix

All code lives in [`scripts/backup/`](../scripts/backup/). Host paths/secrets stay in
ignored host configuration; service manifests contain non-secret export contracts.
The loader normalizes the sectioned schema without changing stored artifact formats.

| Module | Responsibility |
|---|---|
| `run.py`, `schedule.py` | Export/verify/prune CLI and three marked cron entries |
| `latest.py` | Checked hard-link view, mount verification and locked foreground DB snapshot |
| `config.py`, `common.py` | Definitions, safe host-path parsing, private staging, locks, hashes and atomic publication |
| `runner.py` | Adapter dispatch and latest-export validation |
| `kopia.py` | Complete/recent DB snapshot plus required application snapshot; coverage before any pruning |
| `kopia_policy.py`, `kopia_schedule.py` | Ignore reconciliation and source schedules/retention |
| `db/`, `apps/` | Engine-native exports and application-specific preparation |

Per-service `.incomplete-*` directories are published by atomic rename only after
validation. Failed staging is removed, and abandoned staging is cleaned under the
service lock on the next run. Nightly coverage requires complete snapshots with no
errors, started after publication and within the last 24 hours. Verification proves
remote **path presence**, not remote checksum equality; local checks and recovered
artifact validation remain separate.

SQLite uses its online backup API and produces standalone files without sidecars.
PostgreSQL uses matching clients, custom archives and roles; the shared instance
discovers every non-template DB, without a cross-database transaction. MongoDB
pauses/restarts its known standalone writer in cleanup. CouchDB is the supported
append-only live-copy exception, capturing indexes before shards/system files and
configuration with before/after inventory checks. Qdrant validates single-node
topology, collections/aliases, nested native payloads and inventory stability, and
removes only exporter-owned snapshots.

Open WebUI creates a deterministic, validated inference archive once per pinned
revision outside tagged caches, including model/license metadata. Model pruning
follows successful remote coverage and keeps three recent revisions plus every
revision referenced by a retained local DB export.

Unfinished work includes offline resilience and the
[B2 provider migration](plans/kopia-b2-s3-provider.md). Additional native
exporters, coverage/capacity alerts and broader RPO choices need separate decisions;
they are not implied by file-snapshot coverage or this documentation cleanup.
