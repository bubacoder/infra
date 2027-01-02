PostgreSQL is a powerful, open source object-relational database system with over
35 years of active development that has earned it a strong reputation for
reliability, feature robustness, and performance.

## Password file

Declare `POSTGRES_PASSWORD_PATH` as a `composeSecret: postgresql-password`
reference to the existing owner-private password file in the host profile.
The image reads it through `POSTGRES_PASSWORD_FILE` on initialization. Preserve the original
password: changing this file does not change credentials in an existing database.
The entrypoint reads the file as root before dropping privileges, so verify this
assumption if using rootless Docker, user namespaces, or a different image.
The image temporarily exports the password during initialization; the file-based
setting avoids placing its value in the Compose container configuration.

## Protected startup

The bind parent `${DOCKER_VOLUMES}/postgresql/data` must already exist.
On the pinned PostgreSQL 18 image the actual cluster is `18/docker` below it.
Before activation verify the host mount independently using the
[local preflight](../../../config/recovery/k8s-migration/STORAGE.md#local-preflight-and-remaining-gates)
on that cluster directory with marker `PG_VERSION`. Fence all other writers.

- **Existing cluster:** set `POSTGRES_SYSTEM_IDENTIFIER` as a quoted decimal
  string under the stack's profile `environment`. Obtain it privately from the
  known-good cluster using `SELECT system_identifier FROM pg_control_system();`
  before moving storage. A logical restore into a fresh cluster has its own
  identifier; verify the destination before pinning it. Never adopt an
  unexpected ID just to clear a startup failure.
- **Compose compatibility:** `POSTGRES_COMPOSE_MODE` defaults to `existing`.
  Without an ID this checks structure, permissions and major version but
  cannot distinguish another valid cluster. Pin the ID before migration.
- **Kubernetes:** conversion omits the Compose mode. Set `POSTGRES_HOST_DATA`
  to `/run/infra-postgresql/data` and pin the ID. Both are mandatory.
  Use `Recreate` with that exact `Directory` hostPath, outside any automatic
  PVC mappings. Remove obsolete `postgresql-init` selections. The Compose
  default remains `${DOCKER_VOLUMES}/postgresql/data`.
- **New Compose installation only:** provision a verified, empty bind parent
  and set `POSTGRES_COMPOSE_MODE: initialize` without an ID for the first
  labctl activation. This refuses a nonempty parent. After initialization,
  remove the mode override, pin the new ID and recreate through labctl
  before admitting clients. Leaving initialization selected blocks restarts
  with populated storage and could initialize an empty replacement.

The [entrypoint](config/check-storage.sh) checks storage on every process
start. Existing data runs directly as `postgres`, without initialization or
recursive ownership changes. An advisory directory lock excludes cooperating
local instances using the same parent. It cannot fence an older container,
a different mount of a child directory, or a copied cluster with the same ID.
If a check fails, keep writers stopped and verify the mount, backup, ownership
and selected cluster before retrying.

Run the disposable regression test on an authorized local Docker host with
the pinned image cached (private tmpfs, no network):

```sh
RUN_POSTGRES_STORAGE_DRILL=1 python3 -m unittest tests.docker.test_postgresql_storage
```

### Host mount gate

Before deploying the Kubernetes stack, verify the original mount and fence
all writers. The [dedicated play](../../../ansible/playbooks/k3s-postgresql-storage.yaml)
targets exactly one `k3s_existing_hosts` inventory host. Set reviewed host
variables independently of current mount discovery. Example only:

```yaml
k3s_postgresql_storage_acknowledged: true
k3s_pg_parent: /srv/apps/postgresql/data
k3s_pg_mountpoint: /srv/apps
k3s_pg_fstype: btrfs
k3s_pg_fsroot: /@apps
k3s_pg_uuid: 11111111-1111-1111-1111-111111111111
k3s_pg_gid: 999
```

After authorization, run `ansible/playbooks/k3s-postgresql-storage.yaml`
with that private inventory and a single-host limit. The oneshot unit
`infra-postgresql-storage.service` orders itself before K3s at boot and
requires the mounts for the source path. It publishes only a checked
`18/docker` layout on one writable local filesystem. The parent is bound
through an open directory descriptor to `/run/infra-postgresql/data`.
Separate WAL mounts, relocated data, nested storage and external tablespaces
are outside this procedure. Failure leaves K3s available for recovery.

Check unit success, compare source and published parent device/inode and
verify that the published path has its own mount ID. Verify the generated
hostPath before activation. If the mount is late, restore it, verify the
pins, then start the failed unit. A successful unit retains the bind for
the boot; stopping the unit does not fence writers or unmount the data.
Do not stack a second bind or edit the installed pins to bypass failure.
Fence writers and schedule a reviewed remount or reboot for source changes.

## TODO

TODO: Add PgBouncer container for connection pooling
TODO: Add PostgreSQL exporter for Prometheus monitoring
TODO: Consider enabling SSL/TLS for encrypted connections
TODO: Set up streaming replication for high availability

## References

- Home: [PostgreSQL: The world's most advanced open source database](https://www.postgresql.org/)
- Source: [GitHub - docker-library/postgres: Docker Official Image packaging for Postgres](https://github.com/docker-library/postgres)
- Docs: [postgres - Official Image | Docker Hub](https://hub.docker.com/_/postgres)

## Backup

The host-side `backup.yaml` target exports **all** non-template databases and
cluster roles to `${DB_BACKUP_ROOT}/database-postgresql/`. On this
host, it currently discovers `mattermost`, `postgres` and `productsearch`.
The daily job includes this target; restore roles and required databases with a
compatible PostgreSQL version and paired application files (including Mattermost).
See the [backup guide](../../../docs/backup.md) for commands, retention and snapshot selection.

### Recovery

1. Recover `globals.sql`, `database-<name>.dump` archives and the manifest's DB
   inventory. Globals contain password hashes and require private handling.
2. Use a compatible PostgreSQL destination/client (matching the deployed major
   version). Restore required roles first, recreate the selected databases with
   original ownership, then apply their matching custom archives using `pg_restore`.
3. Restore each application's paired files and original credentials before
   allowing it to connect. Follow [Mattermost recovery](../../tools/mattermost/README.md#recovery)
   for its configuration, uploads and plugins, then check database access and app health.

Separate database dumps are not one cross-database transaction. `productsearch`
has DB coverage only; its separate repository's application recovery dependencies
have not been inventoried by this backup setup.

### Isolated rehearsal

1. Restore the selected export and paired application tree into private,
   empty scratch directories. Reject links and unexpected files before use.
   Load the tracked target with `scripts.backup.config.load_target` and call
   `scripts.backup.runner.verify_artifacts(service, target, volumes, export)`
   on the local copy. Compare the returned database inventory with the
   expected list and check the paired paths separately. `verify_export`
   additionally invokes the **source** container for PostgreSQL.
2. Use the pinned image with disposable storage, no external network or
   published ports, and a distinct bootstrap superuser and maintenance DB.
   Use the scratch client to run `pg_restore --list` on every dump.
   With `psql -X -v ON_ERROR_STOP=1` connected to the maintenance DB, load
   the private globals first. Keep output private too.
3. In the **new scratch cluster only**, rename its empty default `postgres`
   database before restoring the archive of that name. For each dump use
   `pg_restore --create --exit-on-error -d <maintenance-db>` as the bootstrap
   user. Check database and table owners, inventory and reads as the app role.
4. Run the matching Mattermost image with the five restored directories,
   disposable logs and only the scratch DB on isolated loopback. Disable
   plugins, jobs and outbound integrations. Check `/api/v4/system/ping` and
   test sign-in and file access separately. Discard only rehearsal resources.
