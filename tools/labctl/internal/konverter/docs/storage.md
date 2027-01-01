# Storage and configuration snapshots

## Binds and ConfigMaps

Absolute binds refer to **node paths**, never converter-host files. HostPath
type uses a filename-extension heuristic; verify actual node types separately.
Propagation is explicit; bidirectional propagation requires explicit privilege.

Relative `./config` file/directory binds become immutable read-only ConfigMap
snapshots. Other relative binds require explicit partial omission. Recursive
loading includes dotfiles, nested/binary/empty files and shared aliases; empty
directories fail. Only active ancestor cycles are skipped with a warning.
Resolved identity deduplicates bytes while lexical aliases preserve mount paths,
including symlink/`..` semantics.

Nested/reserved keys are encoded consistently with subPath mounts. Names are
bounded and stable across checkout locations. Each file and aggregate ConfigMap
is limited to 1 MiB; 512 KiB warns. Repeated alias bytes count toward the limit.
ConfigMaps are plaintext, not Secrets. SubPath projections do not update live.

The loader captures bytes and aliases once. Conversion consumes metadata and
never reads files; config mounts require LoadBundle metadata, not just Load.

## File replacements

Services can replace individual existing config snapshots:

```yaml
services:
  worker:
    x-kubernetes:
      configFiles:
        - target: /etc/app/settings.yaml
          source: kubernetes-config/settings.yaml
```

The source resolves against the Compose directory and remains inside the
Compose directory. Targets must match exactly one existing snapshotted file.
No new mounts, directories, hostPaths, PVC contents or Secrets are substituted.
Shared original aliases, including hardlinks, and duplicate targets fail.

Sources are regular files up to 1 MiB; aggregate ConfigMap limits still apply.
Empty/binary replacements use normal encoding. No interpolation, text merge or
arbitrary patch occurs. Only snapshot bytes change; original Docker inputs,
mount identities and paths remain unchanged. Sources and originals are protected
from output aliases. Catalog transformations cannot reuse that target.

## Persistent claims

Named volumes reference existing PVCs by default, including explicit
`volumes.<name>.name` overrides. The local volume driver is a PVC approximation.
Opt-in generation creates RWO claims only for used, declared, non-external
volumes:

```yaml
version: 1
storage:
  createClaims: true
  defaultSize: 5Gi
  storageClass: local-path
  bindClaims:
    /srv/app/data: worker-data
  ownershipInits:
    - service: worker
      source: /srv/app/data
      image: <reviewed-digest-pinned-image-with-chown>
      uid: 1000
      gid: 1000
```

Positive size and explicit StorageClass are required. External/undeclared claims
remain references. Exact absolute `bindClaims` mappings do not copy host data;
unused mappings, name collisions, NFS overlap and propagation conflicts fail.

When automatic bind classification is enabled, absolute binds outside the
approved roots are rejected. A reviewed kernel or system path that must stay
on the node can be listed explicitly:

```yaml
storage:
  hostPaths: [/lib/modules]
```

Host paths must be unique clean absolute paths other than `/`, and cannot also
be `bindClaims`. They emit hostPath volumes with `Directory` or `File` type
based on `create_host_path`, not generated claims. Use them only for node
resources, never application data that needs migration or recovery.

For per-claim sizes, use `claimSizes` keyed by generated PVC name. A shared
converter config may declare
`storageDefaults: {storageClass: local-path, defaultSize: 10Gi}`; each value is
inherited only when `createClaims` is true and the stack does not set its own
value. Claim creation remains disabled by default unless the operator explicitly
sets `storageDefaults.createClaims: true`; a stack may override this with its
own `storage.createClaims: false`. For example:

```yaml
storage:
  createClaims: true
  bindClaims:
    /srv/app/data: worker-data
  claimSizes:
    worker-data: 5Gi
```

Each generated claim must have a size through `claimSizes` or `defaultSize`.
An explicit claim size takes precedence; unused claim-size entries are errors.
Existing claims are not resized by this configuration.

For fresh application storage, shared defaults can opt into automatic bind
classification:

```yaml
storageDefaults:
  createClaims: true
  storageClass: local-path
  defaultSize: 10Gi
  autoBindRoots: [/srv/application-data]
```

Absolute binds strictly below a listed root receive generated RWO claims.
Explicit bind mappings and exact NFS exports take precedence; other absolute
binds fail instead of silently becoming hostPaths. Relative `./config` snapshots
are unaffected. Roots must be clean absolute paths other than `/`; matching is
lexical and does not inspect a filesystem or resolve symlinks. Use only roots
whose binds should become independent fresh claims. Claim names derive from a
hash of the source path, so changing a source changes the claim identity.
No existing host or PVC data is copied. Review mounts and any shared or nested
source paths before opting in; separate sources become separate claims.

Optional ownership initialization requires claim generation, an exclusive
writable bind, matching service UID/GID and a digest-pinned image. It runs as
root with CHOWN and changes only the claim root, not recursively, on every Pod
start. Use newly created exclusively owned storage; do not adopt existing data.

The converter does not inspect existing claims. Deployment tooling must preserve
ownership, avoid resizing/adopting storage and review collisions. RWO is not
writer exclusion; rolling Pods or external writers can overlap. Recreate is
explicit, with downtime, not an inferred storage policy.
Provisioners determine quotas, permissions, topology and durability. Local-path
capacity is generally neither reserved nor enforced; a claim is not a backup.

## Explicit NFS inventory

Converter config `nfsInventory: inventory.yaml` selects a separate versioned
snapshot, relative to the declaring config:

```yaml
version: 1
server: 192.0.2.10
clients: [192.0.2.20]
dataRoots: [/srv/media]
backingMounts: [/srv]
exports:
  files:
    source: /srv/media/files
    serverPath: /srv/exports/files
    access: read-only
    capacity: 1Gi
```

Within configured data roots, binds require exact lexical export matches,
including partial mode; outside roots, existing behavior remains. No host
filesystem/symlink inspection or server discovery occurs. Each server export
must lie under a backing mount. Inventory paths are clean absolute restricted
paths; capacities are positive int64 byte quantities with binary units.

Access must match explicitly: writable binds cannot use read-only exports;
read-only mounts generate read-only PVs. Mixed access to one claim fails.
Used exports create statically bound PV/PVC pairs with namespace-derived names,
Retain reclaim policy and explicit claim binding. Capacity is not a quota.

Infra owns server exports, backing mounts and clients. Conversion does not
configure NFS, verify permissions, adopt existing volumes or prove outage
recovery. Review static identities before apply, especially after namespace
changes; never blindly overwrite existing PVs/PVCs.

## Memory-backed storage

`shm_size` creates a sized memory emptyDir at `/dev/shm`. `tmpfs` supports plain
paths or `:size=` positive decimal bytes/binary k/m/g, and long-form tmpfs
volumes with optional positive Compose byte sizes. Unsupported mode/ownership/
mount options and overlapping targets fail rather than hide another mount.
Initializer volumes remain private even at identical paths.

**Data survives container restarts in one Pod and resets on Pod replacement.**
This accepted approximation differs from Docker's per-container lifetime.
No Docker default capacity, memory limit, fsGroup, chmod/chown or privilege is
inferred. Node/runtime defaults determine unsized capacity, flags and ownership.
Memory counts toward Pod/node pressure; kernel rounding, OOM, eviction and swap
remain runtime concerns. Secure erasure is not guaranteed.
