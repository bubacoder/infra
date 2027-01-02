# Configuration

## Converter files and namespaces

```yaml
version: 1
networkPolicy: cilium
publishMode: loadbalancer
namespace: example
stackProfile:
  file: kubernetes.yaml
  missing: ignore
```

Load only through explicit `--config FILE`. Repeat the flag for files with
disjoint top-level settings; sections never deep-merge or override. Each file
requires version 1. Unknown/duplicate fields and additional documents fail.
Explicit CLI settings win; CLI selectors replace the entire configured map.
No config file selects a Kubernetes context or authorizes deployment.

Relative `nfsInventory`, `applicationLogging` and
`namespaceRoot` paths resolve against their declaring converter file.
Profile paths instead follow the stack-local rules below.

Explicit `namespace` takes precedence over `namespaceRoot`. With the latter,
the namespace joins Compose-directory path components relative to that root.
The project name must match the final component; all components and the result
must be DNS labels. Symlinks resolve before containment checks. Ambiguous
hyphen-joined directories under the root fail, even without Compose files.
Other roots and existing cluster resources are not checked. Changing namespace
changes resource/storage identities; it does not migrate data.

## Environment

`--cluster-env-path DIR` reads, in increasing precedence:

1. `DIR/../.env`
2. `DIR/.env`
3. `DIR/../.env.<Compose-service-key>`
4. `DIR/.env.<Compose-service-key>`

Optional `--env-overlay-path DIR` then adds only `DIR/.env` and
`DIR/.env.<Compose-service-key>`, after all normal layers. No overlay parent
or unrelated service file is read. Missing individual files are allowed, but
a selected overlay directory with no applicable files fails.
Repeatable `--env KEY=VALUE` wins over every file; later repeats win.

Root interpolation uses generic files; services get independent contexts keyed
by the original service key, not `container_name`. No ambient environment or
automatic project `.env` discovery occurs. Files are snapshotted once, before
interpolated config paths are opened.

Standard Compose interpolation occurs once. Later layers do not retroactively
recompute derived dotenv values. Empty values override, not delete; `${X:-a}`
and `${X-a}` retain their distinct Compose meanings. Required-value operators
fail; undefined bare interpolation variables follow compose-go's warning/blank
behavior. Dotenv errors identify file/line without binding values.

Only declared container environment entries are emitted. Bare/null entries
must resolve from explicit contexts because Kubernetes cannot remove an
image-defined variable. Literal dollars in environment and explicit command/args
are escaped against kubelet re-expansion. Probe commands keep their own dollar
semantics. Inline values and ConfigMaps are plaintext, not automatic Secrets.
Compose `env_file` is a separate unsupported input, not a cluster dotenv layer.

## Stack-local profiles

Prefer service-local `x-kubernetes` settings for `resources`, `access`,
`omitEnvironment` and `configFiles`. These are applied without selecting a
stack profile. For example:

```yaml
services:
  worker:
    x-kubernetes:
      omitEnvironment: [DOCKER_ONLY_VARIABLE]
      resources:
        requests: {cpu: 100m, memory: 512Mi}
        limits: {memory: 2Gi}
      configFiles:
        - target: /etc/app/settings.yaml
          source: kubernetes-config/settings.yaml
```

`access` accepts the same per-service permissions shown below. Environment
omissions happen before interpolation; config replacement sources resolve
relative to the Compose directory. Duplicate declarations in a selected legacy
profile and `x-kubernetes` for the same service are rejected.

Existing stack profiles remain supported for compatibility and other settings.
The configured `stackProfile.file` resolves from the Compose directory.
`missing` is `ignore` or `error`; invalid existing profiles always fail.
Without this explicit convention, sibling files are never discovered.

Profiles and referenced access files contain one known-field version-1 YAML
document, are regular files of at most 64 KiB, and remain inside the Compose
directory, including after symlink resolution. They cannot be output targets.

```yaml
version: 1
resources:
  worker:
    requests:
      cpu: 100m
      memory: 512Mi
    limits:
      memory: 2Gi
secretEnvironment:
  worker:
    SIGNING_KEY:
      name: worker-credentials
      key: signing-key
omitEnvironment:
  worker: [UNUSED_CREDENTIAL]
```

CPU/memory quantities must be positive, and requests cannot exceed matching
limits. Unspecified values stay unset; admission may default them. Device
resources are preserved. Selected Compose initializers receive their own profile
resources; converter-generated ownership initializers do not.
Compose resource settings remain unsupported.

Secret-backed and omitted variables must each occur exactly once in the
declared Compose environment. Selected values are removed before interpolation,
so their original variables/values are not required. Unknown services, repeated
names and overlap between omission and Secret mapping fail.
Omissions emit diagnostics; Docker inputs are unchanged.

`secretEnvironment` may instead appear in converter config, but cannot be
declared in both locations. Output contains only existing same-namespace
`secretKeyRef` references. Konverter neither reads nor creates the Secret.
Provisioning, access control and restart after rotation belong to deployment.

File-backed Compose secrets separately use repeatable
`--secret-map COMPOSE=SECRET/KEY`. Original sources are replaced before
interpolation/loading; local source files and values are never read.
Mounts are read-only at `/run/secrets/COMPOSE` or the explicit target. Modes are
supported, UID/GID ownership is not. SubPath files do not update live.

## API access

Pods default to `automountServiceAccountToken: false`. Legacy
`--automount-service-account-token` enables tokens for all generated Pods and
their initializers using namespace-default accounts; it creates no RBAC.
Token opt-in rejects overlapping mounts and read-only ancestors of the standard
token path, including `/run` aliases. Image-specific symlinks remain unverified.

A profile can instead reference `access: kubernetes-access.yaml`:

```yaml
version: 1
services:
  dashboard:
    automountServiceAccountToken: true
    permissions:
      - scope: cluster
        rules:
          - apiGroups: [""]
            resources: [pods, namespaces]
            verbs: [get, list]
```

Each selected service gets a dedicated account, defaulting to no token mount.
`namespace` scope generates a Role/binding; `cluster` generates a ClusterRole
and binding, exposing namespaced resources across namespaces. Names derive from
namespace/service identity; collisions do not silently share access.
Do not combine this with the global token flag or selected Pod initializers.

Only reviewed read-only resources are allowed:

| API group | Resources |
| --- | --- |
| core | pods, namespaces, nodes, services, endpoints |
| apps | deployments, replicasets, statefulsets, daemonsets |
| batch | jobs, cronjobs |
| networking.k8s.io | ingresses |
| traefik.io | ingressroutes |
| metrics.k8s.io | pods, nodes |
| apiextensions.k8s.io | customresourcedefinitions and status |

Only get/list/watch are supported. Named rules require get only, and CRD
inspection requires explicit names. Cluster resources require cluster scope.
No wildcards, writes, Secrets, ConfigMaps, arbitrary custom resources, external
subjects, aggregation or proxy/log/exec access. Read-only metadata can still
reveal inline values; review scope and API-server authorization independently.
Deployment tooling must support and own the generated access resources.

## Workload policies

Compose services become single-replica Deployments. Restart policy may be
unset, `always` or `unless-stopped`; the Pod uses Always. Konverter supports a
command override or a command and entrypoint together. Empty overrides and
entrypoint-only overrides fail. An explicit hostname must be a DNS label and
adds no DNS alias.

Compose exec healthchecks become readiness probes, with no liveness or startup
probe and no image inspection. Defaults are 30s interval, 30s timeout and three
failures. Fractional durations round up and `start_period` approximates initial
delay. Nonzero `start_interval` and inherited-only checks fail.

`stop_grace_period` sets a nonnegative, whole-second Pod shutdown budget,
including explicit zero. Pull policies `always` and `never` map directly.
`missing` uses Always for `:latest` (including tag plus digest) and untagged
non-digest images, and IfNotPresent otherwise. Leaving `pull_policy` unset
leaves the Kubernetes default. No builds, refresh policies or registry
credentials are inferred.

Service-local `x-kubernetes.workload` supports explicit Kubernetes-only
deviations. The same fields can also be supplied through legacy converter
config `workloadOverrides`, but both cannot select the same service:

```yaml
services:
  worker:
    x-kubernetes:
      workload:
        omitReadOnlyMounts: [/optional]
        omitWritableMounts: [/explicitly-excluded]
        omitPublishedPorts: true
        omitConnections: [unused-backend]
        routerMiddlewares:
          web: reviewed-auth@file
        readinessCommand: [sh, -c, "test -f /tmp/ready"]
```

`bindSources` maps an existing bind **target** to a Kubernetes-only absolute
source. Values may reference stack environment variables and must resolve to
a clean absolute path. The target must exist and be unique. This is useful for
a relative development bind that must remain unchanged in Compose:

```yaml
x-kubernetes:
  workload:
    bindSources:
      /usr/share/nginx/html: ${DOCKER_VOLUMES}/dev-sites/content
```

The source must exist on the node; conversion does not copy data. Storage
policy may map the resulting absolute bind to a generated PVC, so verify the
plan and populate that claim. Missing variables, relative results, unknown
targets and non-bind mounts fail conversion.

For an HTTP-only application without a Compose healthcheck, use
`readinessHTTP: {port: 8065, path: /api/v4/system/ping}` instead of
`readinessCommand`. This probes the Pod IP on ordinary Pod networking.
Specify an absolute path without query, fragment or credentials. Verify the
response body and ingress separately. Neither probe restarts the container.

Selections must exist and are diagnosed. Mount omissions require absolute binds
with the declared read-only or writable access. Omitting a writable bind changes
where application writes go and requires an explicit data review. Port omission
removes all publications for that service.
Connection omissions must name unique, otherwise valid connection IDs.
Middleware replacement requires an existing router label. No replacement
network grant, endpoint, data migration or security policy is inferred.

A readiness command cannot replace a generated Compose probe. It can replace an
otherwise unspecified image-inherited healthcheck (`disable: false` without
other healthcheck settings); the image and inherited timing are not inspected.
It controls
traffic, not restarts, with 10s period, 5s timeout and three failures.
At most 16 nonempty bounded arguments are supported.

When a service depends on an existing `<service>-init` service, Konverter
selects it as that service's initializer. The dependency must require
`service_completed_successfully`; naming never bypasses initializer safety
validation. Other one-shot services require explicit `--init-service NAME`.
Both mechanisms fold a one-shot service into its sole required
completed-successfully consumer. It needs an explicit command and restart
absent/no; independent publication, health, hostname, networks, host PID and
nested dependencies are restricted. Initializers share the Pod network, run
serially by name, retry and rerun on replacement. This is not a global Job.
In partial conversion, a conventional initializer preserves dependency edges for
validation rather than silently dropping them.
`--dependency-policy=app-retry` accepts no Deployment ordering; applications
must retry, and healthy dependencies still require a readiness check.

Deployments default to `Recreate`: replacement causes downtime but avoids
overlapping old and new Pods during an update. `--recreate-service NAME` and
`x-kubernetes.rollout.strategy: recreate` are also accepted; do not combine both
for one service. Use `x-kubernetes.rollout.strategy: rolling` to opt in to
rolling updates. Rolling settings are
limited to static workloads without volumes/host networking: strategy `rolling`
defaults to maxSurge 1 and maxUnavailable 0; optional `maxSurge`,
`maxUnavailable` and `minReadySeconds` settings tune it. Missing healthchecks
warn; no strategy excludes external writers or reserves host ports.

## Container security

Konverter translates explicit numeric UID/GID, boolean privilege, host PID,
uppercase capabilities and supported mount propagation. Bidirectional propagation
requires explicit privilege. Pods disable service-link environment injection
and default API-token mounting; see [API access](#api-access) for opt-in.
Privilege may also be a single Compose variable expression that resolves exactly
to `true` or `false`; quoted literal booleans and other resolved values fail.

Numeric `group_add` uses Pod supplemental groups with Strict policy. It requires
Kubernetes 1.33+ and capable nodes and runtimes. Konverter infers neither an
image-group merge nor `fsGroup`. Initializers and their consumers cannot use
this setting.

`no-new-privileges` disables container privilege escalation and conflicts with
privileged mode or added `SYS_ADMIN`/`ALL`, even if also dropped. Explicit
Unconfined seccomp and AppArmor settings apply to the container with a warning.
Custom profiles fail. Structured AppArmor requires Kubernetes 1.30+ support
(stable in 1.31+); admission may still reject Unconfined.

## Partial conversion

By default, unsupported settings fail. In the standalone command,
`--allow-unsupported` allows diagnosed omissions of selected build, dependency,
deploy and `env_file` settings, network aliases, static addresses and priority,
relative non-config binds, and other non-Traefik labels. It does not bypass
device policy, security, mount validation, unknown Traefik settings, custom
drivers or IPAM, or invalid configuration. Compose profiles, includes, extends
and overrides are not translated; YAML anchors can reuse supported declarations.

`cpu_shares`, `ulimits`, `pids_limit` and `extra_hosts` are omitted with warnings
even in strict mode. Use stack-profile resources for CPU or memory budgets;
omitting `extra_hosts` creates no aliases or network grants.

## Device profiles

Device policy is independently `reject` (default), `disabled` or `enabled`;
CLI `--device-policy` overrides config. Disabled removes raw declarations before
interpolation but still validates the selected profile.

```yaml
version: 1
devices:
  policy: reject
  profiles:
    render-shared:
      sharing: shared
      mappings:
        - source: /dev/dri/renderD128
          target: /dev/dri/renderD128
          permissions: rwm
      resource:
        name: example.com/render-shared
        quantity: 1
```

Compose selects it with `x-kubernetes: {deviceProfile: render-shared}`.
Enabled mode requires complete source/target/permission-set matching, then emits
equal extended-resource requests/limits on only that container. Resource names
are provider-defined placeholders, not plugin installation.

Sharing is a provider assertion, not GPU partitioning, fair scheduling or a
performance guarantee. Rolling updates may need extra allocation slots.
No mounts, privilege, groups, node placement or CPU fallback are inferred.
Disabled translation does not remove other explicit access or ensure an image
works without hardware. Actual injection and sharing need infra validation.

## Application logging

`x-kubernetes.loggingPolicy: cluster` permits diagnosed omission of a service's
Docker json-file max-size/max-file rotation settings; it does not configure node
logging. It overrides the stack-wide `--logging-policy` value for that service;
`reject` explicitly retains the default refusal.

Kubernetes-specific Compose input belongs under the service's `x-kubernetes`
extension. Rename any older `x-konverter` section to `x-kubernetes`; the old
name is rejected. Legacy `konverter.*` Compose labels are also rejected; they
are not container labels or a supported input format.

The service-local `x-kubernetes.applicationLogging` declaration is applied
automatically. Remove the obsolete `embeddedApplicationLogging` profile setting
and `--embedded-application-logging` flag. Review previously disabled
declarations before converting: remove any that should remain inactive.
The former `console` adapter is unsupported; configure the application directly
or use a [file replacement](storage.md#file-replacements).

The former `--application-logging` flag and top-level converter configuration
`applicationLogging` path are no longer accepted. Migrate logging declarations
into the Compose service before removing an existing external policy input.

A file relay can select dedicated PVC mounts:

```yaml
services:
  app:
    x-kubernetes:
      applicationLogging:
        relayRunAsRoot: true
        files:
          - name: events
            mount: /app/logs
            dedicated: true
            include: events.log
```

`dedicated: true` is the operator's assertion that the entire selected claim
contains only approved log data. The converter cannot inspect claim contents or
verify file permissions. Up to eight sources per service are supported. Only
existing whole-PVC mounts and exact active
`.log` filenames are accepted; wildcards, shared data claims, subpaths,
hostPaths, duplicate volumes, and Pods with initializers or automatically mounted
API tokens are unsupported. Review sources and permissions before deployment.
The relay runs as UID 0 only with the explicit `relayRunAsRoot` approval, drops
all capabilities and has a read-only root filesystem. This can conflict with
Pod security admission. It mounts sources read-only and uses a size-limited
emptyDir for offsets. No ownership, fsGroup or application networking changes
are made. The relay has no Loki configuration or credentials, but shares the
Pod network; it is not independently network-isolated.

The relay emits JSON lines to stdout for the node collector, with its own
container identity and collector timestamp. It starts at the end of files
without offsets, including newly discovered files; early writes may be missed.
Offsets survive container restarts within a Pod but not Pod replacement.
Rotation, copy-truncate, backpressure and shutdown can lose or duplicate
events. Lines over 256 KiB are skipped; multiline assembly and historical
backfill are not provided. Test the actual storage, image, node collector,
Loki path and resource budgets before using a real stream.

To disable a previously enabled relay while retaining its ConfigMap identity
for an ownership-aware deployer, replace its file declaration with:

```yaml
services:
  app:
    x-kubernetes:
      applicationLogging:
        relayDisabled: true
```

This removes the sidecar and its ephemeral state volume from the workload.
The ConfigMap remains as an inert, empty resource with the same name; do not
remove it from an ownership receipt. Disabling a relay can lose buffered events
and offsets. Use the deployer's normal preview, ownership checks and rollout;
an existing Pod's emptyDir is removed when that Pod is replaced.
