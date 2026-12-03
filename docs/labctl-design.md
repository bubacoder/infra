# Labctl design

## Purpose

Labctl is the operator-facing command for selecting and managing application
stacks. Its Compose backend preserves the established stack layout,
host-specific configuration, and Docker Compose operations. Its Kubernetes
backend invokes Konverter for a single selected stack and manages only the
resulting, explicitly owned Kubernetes resources.

This document defines the boundary between the two tools and their lifecycle
and ownership contracts.

## Live application deployments

Use labctl as the normal entry point for supported live application deployments:
`config apply` with a services manifest for Compose or Kubernetes, or the explicit
single-stack operations described below. Offline Konverter conversion and read-only
`kubectl` diagnostics remain available; they are not substitutes for labctl's
Kubernetes ownership checks. Receipt-based ownership checks apply to the
Kubernetes backend; Compose operations do not perform a labctl ownership check.

Direct deployment is reserved for explicitly scoped, authorized PoCs whose
requirements labctl does not yet support. Record the unsupported requirement
and preserve their inputs, target identity and recovery evidence. Do not bypass
ownership checks or fall back to direct apply when a supported labctl operation
fails. Platform provisioning continues through its existing Terraform/Ansible
workflows; this rule does not make labctl a cluster installer.

Registration or conversion does not migrate data or adopt existing workloads.
Moving a manual deployment into labctl requires a reviewed ownership-safe
replacement, never an invented receipt or relabelling. Preserve the receipt
directory across runs; a new empty directory is not a substitute for existing
ownership state.

## Existing Compose contract

A stack identifier has the form `category/name` or
`category/subcategory/name`. Its base Compose file is:

```text
docker/<category>/<name>/<name>.yaml
```

The host configuration directory is `config/docker/<hostname>`. Labctl resolves
shared and per-stack settings from `services.yaml`, passes them through the
child environment and disables implicit Compose `.env` loading. Explicit
Compose service `env_file` directives remain separate.

When the merged manifest supplies `GPU_COMPOSE_SUFFIX`, labctl also supplies the
existing `<name>-<suffix>.yaml` Compose override. Before `up` or `recreate`,
labctl creates missing external bridge networks declared by the stack.

Host-wide desired state remains a YAML file such as:

```yaml
services:
  - core/traefik:
      state: up
  - core/homepage: {}
```

The supported Compose operations are `pull`, `up`, `down`, `restart`,
`recreate`, `config`, and `logs`. `config` uses
`docker compose config --no-interpolate --no-env-resolution` to avoid
interpolating variables or resolving service environment files. The output
can still contain values written directly in Compose files; treat it as sensitive.

## Phase one: Go Compose implementation

The isolated Go module is `tools/labctl`, with `scripts/labctl` as the
repository-root launcher. The launcher builds the binary when it is missing or
older than its Go sources, so Go is required on the host. It can also be built
explicitly:

```sh
task labctl:build
scripts/labctl config apply
scripts/labctl service recreate ai/ollama
```

The launcher anchors stack and configuration paths to its repository, regardless
of the caller's working directory.
When `config apply --config FILE` selects an alternate manifest, secret file
references resolve relative to its parent directory.

The command has a backend-neutral controller for stack identifiers and
configuration iteration, and a Compose backend that invokes Docker explicitly.
The default Compose path neither reads Kubernetes configuration nor makes
Kubernetes API calls.

The implementation supports GPU overrides, external-network creation,
operations, and log options. Tests use temporary Compose/config fixtures and a
fake Docker executor; they never contact a Docker daemon.

## Sharing Go code with Konverter

Go shares code through imported packages in modules. Konverter's current
conversion packages are under `konverter/internal/`. Go intentionally prevents
this separate infra repository from importing those packages, because they are
not a public API.

The initial Kubernetes backend will therefore invoke the versioned Konverter
binary with explicit inputs and a temporary output location. It must not copy
or fork conversion logic. A future public Konverter Go package is an option
only if subprocess use becomes a measured limitation and a stable API can be
designed. A Go workspace or local `replace` directive resolves local modules;
it does not bypass Go's `internal` visibility rule.

## Kubernetes backend

The single-stack flow is:

```text
labctl selects a stack
  -> Konverter converts its Compose input
  -> labctl validates and applies the generated Kubernetes resource set
```

Responsibilities are intentionally separate:

- **labctl** chooses stacks, loads desired-state configuration, selects an
  explicit target, records ownership, and performs lifecycle operations.
- **Konverter** translates explicitly supplied Compose and environment inputs
  into typed Kubernetes manifests, preserving its fail-closed diagnostics.
- **Kubernetes** reconciles the declared resources.

No Kubernetes context, namespace, environment file, converter configuration,
or security setting may be inferred from the shell environment.

### Commands

Kubernetes is opt-in on `service up`, `service down`, and `config apply`.
Kubernetes `config apply` uses an explicitly selected services manifest and target.

```sh
scripts/labctl service up tools/cyberchef \
  --backend kubernetes \
  --kubeconfig /absolute/path/to/kubeconfig --context k3s \
  --state-dir config/labctl/k3s \
  --konverter /absolute/path/to/konverter/bin/konverter \
  --converter-config config/converter/platform.yaml \
  --converter-config config/converter/cyberchef.yaml \
  --cluster-env-path config/docker/k3s

scripts/labctl service down tools/cyberchef \
  --backend kubernetes \
  --kubeconfig /absolute/path/to/kubeconfig --context k3s \
  --state-dir config/labctl/k3s
```

The paths above are examples, not a supplied deployment profile. Build/pin a
reviewed Konverter binary separately. `kubectl` must be on `PATH` and compatible
with the selected cluster. Stack paths are anchored to the repository; explicit
flag paths are relative to the caller's working directory, as for Compose's
explicit config path.

Both Kubernetes operations accept an optional positive `--timeout` duration
such as `--timeout 5m`. The deadline covers the entire operation and cancels
its subprocess when reached, allowing labctl to remove its lock and private
target snapshot. A timeout does not roll back changes already sent to the
cluster; retain the receipt and retry or investigate the resulting state.
Without this flag no operation deadline is imposed by labctl. Abrupt termination
of labctl itself can still leave the lock or snapshot behind.
Cancellation kills the direct subprocess, not its descendants; a wrapper or
credential plugin that keeps output pipes open may delay exit or continue
running. Use trusted executables and do not assume the deadline is a hard
upper bound on process exit.

Every Kubernetes operation requires `--kubeconfig`, `--context` and
`--state-dir`. No current-context fallback is used. `up` additionally requires
`--konverter`; it uses only the stack's base Compose file and the explicitly
provided converter inputs:

- Repeatable `--converter-config` becomes Konverter's repeatable `--config`.
  Relative paths inside those configs retain Konverter's declaring-file rules.
- `--cluster-env-path`, `--env-overlay-path`, `--application-logging` and
  repeatable `--env KEY=VALUE` pass through explicitly.
- `--logging-policy` and `--dependency-policy` are optional explicit Konverter
  policies, not automatic relaxations. For example, `--logging-policy cluster`
  opts out of Docker rotation settings; it does not configure node rotation.

Labctl does not discover host environment files, logging policies or GPU
overrides on this backend. Set `namespaceRoot` to the repository's absolute
`docker/` path in an explicit converter config for path-derived namespaces;
alternatively select `namespace` explicitly there. Without either, Konverter's
own project-derived namespace behavior applies. Labctl does not invent namespace
names. Shared namespaces are allowed, but generated objects must not collide.

Conversion diagnostics go to stderr and failures stop the operation. There is
no automatic partial conversion, arbitrary converter-argument passthrough,
Docker fallback, image build, platform provisioning or adoption of an existing
conversion. A stack requiring an unsupported converter CLI feature must fail
until a deliberate integration is added.

### Operation semantics

Kubernetes is declarative, so Docker operation names are not automatically
equivalent:

| Operation | Kubernetes behavior | Scope |
| --- | --- | --- |
| `up` | Convert, ownership-check, server-preflight, create/apply and restore desired replicas | Supported |
| `down` | Scale verified Deployments to zero | Supported; no conversion required |
| `restart`, `recreate`, `config`, `logs`, `pull` | No implicit equivalent | Not supported |

`down` retains Services, routes, configuration, network policies, namespaces,
PVCs and PVs. Routes may still resolve but have no serving Pods. This is not
uninstallation and does not remove public load balancers or their cost.
An independent scaler, GitOps controller or operator can start workloads again;
labctl does not install a persistent stopped-state reconciler.

`up` applies configuration changes only when the resource identity set is
unchanged. Renames/additions/removals fail without pruning. Storage and namespaces
are create-only: existing generated PVs/PVCs are retained unchanged, not resized
or reconciled. External Secret/claim references remain external. The generated
allowlist is Namespace, Deployment, Service, ConfigMap, PVC, PV, CiliumNetworkPolicy,
Traefik IngressRoute and validated stack-generated ServiceAccounts and read-only
Role/RoleBinding or ClusterRole/ClusterRoleBinding resources. DaemonSets, Jobs,
StatefulSets, CRDs, generated Secrets and generated cross-namespace network grants
remain unsupported.

Konverter's common-config `stackProfile` can explicitly load a stack-local
`kubernetes.yaml` profile and its `kubernetes-access.yaml` declaration. No new
labctl or Konverter flag is required. Service accounts default to no token mount;
only selected workloads opt in. Labctl independently checks the supported
read-only resource surface, rejects aggregation and external binding targets,
and requires each account and binding to be used within the generated stack.
Roles and accounts are established before bindings, and bindings before Pods.
Cluster-scoped resources participate in the same receipt, collision, UID and
ownership checks as namespaced resources.

The same profile's `configFiles` entries can replace selected already-snapshotted
configuration files for Kubernetes. Replacement sources stay within the stack,
and original Docker inputs remain unchanged. Generated output is still ordinary
ConfigMaps, subject to Konverter's limits and labctl's existing ownership checks;
this is not arbitrary manifest patching or an additional lifecycle operation.

RBAC changes are server-preflighted; immutable binding role references are not
deleted/recreated to bypass validation. Resource identity changes still fail
without pruning. `down` scales workloads only, retaining accounts, roles and
bindings: it is not credential revocation or uninstall. Replaced resources,
foreign owners and manually deployed test resources are never adopted.

All objects are checked for ownership before mutation. New namespaces are
server-dry-run validated and created first because full namespaced server
preflight needs them to exist. A later preflight failure can therefore leave a
retained namespace and receipt, but no application workload has started.
All remaining writes are server-dry-run validated before actual writes.
Storage/config/network resources are established before Deployments.

New objects use conditional `kubectl create` under `labctl-create`, never an
upsert. The UID returned by creation is checked against subsequent reads; a
replacement cannot become the recorded creation identity. Existing mutable
objects use SSA under the non-default `labctl` manager, avoiding kubectl's
implicit migration writes. Initial `labctl-create` ownership can be transferred
with a JSON patch that tests UID and resourceVersion. Generic `kubectl` and
`kubectl-client-side-apply` field managers require manual ownership review;
they are not automatically transferred. Actual applies never force conflicts.
Preflight alone can force conflicts
without persistence, before any ownership transfer is attempted.

Replica ownership is explicitly excluded from that transfer without changing
the persisted count. Counts are excluded from subsequent SSA updates and changed through
JSON patches that atomically test UID and resourceVersion before replacing
`spec.replicas`. This avoids apply/scale field-ownership conflicts. `down`
checks the entire receipt before changing the first workload. `up` restores
Konverter's explicitly generated replica counts, not a guessed value of one.

Operations are not transactional: failures during writes can leave partial
changes. Keep the receipt and investigate before retrying. An existing Secret
with a receipt lacking its UID requires manual identity review; matching labels
alone do not authorize adoption. Commands report desired-state submission, not application readiness or
Pod termination. They do not wait for rollouts or prove storage/network health.

### Ownership and namespace decisions

`--state-dir` is created with mode `0700`; existing directories must also be
private and not symlinks. Use one durable directory per target, under ignored
`config/`, not a temporary directory. Receipt files are `0600` and atomically
replaced. They contain stack identity, the `kube-system` namespace UID as cluster
identity, a random owner token and exact resource identities/UIDs; they do not
contain manifests, environment values, credentials or configuration contents.
Conversion manifests are written in a private temporary directory and removed
when the command returns.
Each operation first snapshots the explicit context using kubectl's minified,
flattened configuration. All later reads and writes use that same `0600` private
snapshot, including the initial cluster UID read. The snapshot contains resolved
credentials, is never printed and is removed on normal return; a crash can leave
it inside the private state directory for operator inspection/cleanup. The agent
must never read these credential-bearing snapshots. Original configuration
changes cannot retarget a running operation.

Each generated object's metadata has `labctl.misiko.li/managed-by: labctl`,
an opaque `labctl.misiko.li/owner` token and a `labctl.misiko.li/stack` annotation
containing the original stack path. Existing resources require matching
ownership and recorded UID. Existing namespaces are an exception: their UID
is recorded, but their labels/spec are never modified. Namespace-only selection
or deletion is never used.

A receipt is persisted before mutation and after each verified resource,
including namespace creation. An existing Secret with no recorded UID cannot be
automatically recovered, even with matching ownership markers. A missing/replaced previously
recorded object, ownership mismatch, changed cluster identity or lost/corrupt
receipt fails closed. Existing manually converted stacks are not adopted.
Do not delete receipts to retry or to target a different cluster.

Secret key retirement retains the owned Secret and its receipt, including when
the last key is removed. Retirement requires permission to list potential
namespace consumers and cluster-scoped PersistentVolumes. It blocks on
PersistentVolume Secret references in the stack namespace, references in
retained Pods, Jobs and ReplicaSets, and any recorded Deployment that is not
fully rolled out. Consumer checks are not atomic with the update; coordinate other
controllers and concurrent changes. Fake tests do not prove real API-server
server-side apply behavior.

An exclusive per-stack lock prevents concurrent commands sharing the same
state directory. A crash can leave a `.lock` file: verify no command still runs
and preserve/inspect the receipt before manually removing that exact lock.
Do not use separate state directories to bypass a lock or ownership failure.

### Conversion boundaries

Konverter intentionally does not claim full Docker Compose equivalence.
Examples relevant to this repository include Compose build directives,
multi-file overrides, Docker external networks, volumes/PVCs, Cilium policy,
Traefik trust, and unsupported security settings. A Kubernetes backend must
report conversion diagnostics and fail each unsuitable stack clearly. It must
not globally enable partial conversion, silently fall back to Docker, build
images, infer registry credentials, or weaken security settings.

### Logging acceptance for each migration

The [Homepage acceptance runner](homepage-kubernetes-acceptance.md) exercises
stack profiles, generated read-only RBAC, configuration replacements and
label-based discovery together through labctl, using isolated synthetic inputs
and retained ownership receipts.

Treat log coverage as part of the stack migration, not as a separate collector
installation for every application. The
[observability guide](../ansible/roles/k3s_observability/README.md#collection-and-queries)
describes the collector's namespace selection, privacy boundaries and query
interface. Collection from stdout/stderr is the default for eligible namespaces;
it does not prove every application event is present.

Before converting a stack:

1. For each Compose service, identify expected stdout/stderr and file streams,
   including access, authentication, helper and subprocess logs. Inspect public
   configuration and mount metadata first; a log directory or backup exclusion
   is a discovery clue, not proof that its contents are unique or needed.
2. Review sensitive fields, retention and authorized readers before collection.
   Original messages are retained without general redaction. Confirm that the
   generated namespace is included; in application mode, `security-*` and other
   platform namespaces are excluded by name. A Pod annotation is not an opt-out.
3. Identify consumers such as CrowdSec separately: Loki ingestion does not
   automatically preserve their acquisition or detection. Keep the existing
   Docker source and its consumers until their replacements are accepted.
4. Prefer an application-supported console setting in explicit Kubernetes-only
   converter inputs. Use a supported, reviewed stack-local `logging.yaml` only
   when necessary; pass it explicitly with `--application-logging` or the
   converter's `applicationLogging` configuration. The currently supported
   adapter is Mosquitto; an absent file is not proof of complete coverage.
   File relays and arbitrary substitutions are not currently supported.
5. Review Compose logging-driver settings separately. `loggingPolicy: cluster`
   explicitly accepts the loss of Docker rotation settings; it neither configures
   kubelet rotation nor enables collection of application log files.

After deployment, exercise each required stream with a safe synthetic event and
verify it is queryable under the expected namespace, app and container identity.
Check privacy, duplicates, restart/rotation behavior and any security consumer;
record gaps rather than treating a successful `up` or a single log line as proof
of complete coverage. Avoid reading or publishing private log contents by
default. Collector offsets, bounded queues and source rotation can cause gaps;
newly discovered files start at their end.

Prefer reusable, explicit configuration and deterministic validation over
application-specific Go or Ansible branches. Do not silently discover or tail
file paths, mount application data into the node collector, weaken namespace
exclusions, or alter the Compose source merely to make migration succeed.
Additional collection mechanisms require a separately reviewed design and
acceptance; the [coverage plan](plans/k8s-application-log-coverage.md) discusses
their tradeoffs without implying they are implemented.

## Validation

`task test:labctl` tests both backends with fake executors; it does not contact
Docker or Kubernetes. To also exercise an explicitly selected real Konverter
binary against synthetic inputs and the tracked CyberChef, OpenSpeedTest,
Mosquitto and Navidrome stacks, with all cluster operations still fake:

```sh
KONVERTER_BIN=/absolute/path/to/konverter/bin/konverter \
  go -C tools/labctl test ./... -run 'TestKubernetes(RealKonverter|TrackedApplications)' -v
```

The tracked-stack tests use explicit synthetic environment values, reserved
`.invalid` hostnames, local-only middleware overrides, omitted broker host ports
and fresh claim declarations. They check unchanged source files and stable
resource identities across start/stop/resume; they do not run the applications.

Live tests require separate authorization. See
[Kubernetes acceptance](labctl-kubernetes-validation.md) for the application
checks and runtime AppArmor boundary. Fake executors do not model
the Kubernetes API's field-management implementation or host security profiles.
