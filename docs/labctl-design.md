# Labctl design

## Purpose

Labctl is the operator-facing command for selecting and managing application
stacks. Its Compose backend preserves the established stack layout,
host-specific configuration, and Docker Compose operations. Its Kubernetes
backend invokes Konverter for a single selected stack and manages only the
resulting, explicitly owned Kubernetes resources.

This document defines the boundary between the two tools and their lifecycle
and ownership contracts.

It is the authoritative reference for backend behavior, lifecycle, ownership,
and edge cases. For the operator workflow and common configuration examples,
start with [Service configuration and management](services-configuration.md).

## Contents

- [Live application deployments](#live-application-deployments)
- [Existing Compose contract](#existing-compose-contract)
- [Implementation and backend selection](#implementation-and-backend-selection)
  - [Capability matrix](#capability-matrix)
  - [Routine single-stack operations](#routine-single-stack-operations)
  - [Read-only status](#read-only-status)
  - [Offline deployment preview](#offline-deployment-preview)
- [Konverter integration](#konverter-integration)
- [Kubernetes backend](#kubernetes-backend)
  - [Kubernetes services configuration](#kubernetes-services-configuration)
  - [Managed secrets](#managed-secrets)
  - [Homepage discovery](#homepage-discovery)
  - [Commands](#commands)
  - [Operation semantics](#operation-semantics)
  - [Uninstall](#uninstall)
  - [Ownership and namespace decisions](#ownership-and-namespace-decisions)
  - [State layout](#state-layout)
  - [Conversion boundaries](#conversion-boundaries)
  - [Logging acceptance for each migration](#logging-acceptance-for-each-migration)
- [Validation](#validation)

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

The host configuration directory is `config/profiles/<hostname>`. Labctl resolves
shared and per-stack settings from `services.yaml`, passes them through the
child environment and disables implicit Compose `.env` loading. Explicit
Compose service `env_file` directives remain separate.

Labctl secret file inputs remove one final LF or CRLF line ending, if present;
interior line endings and preceding blank lines are preserved. Previously all
trailing CR and LF characters were removed, so review credentials that relied on
that behavior before applying a configuration.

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

## Implementation and backend selection

Services manifests can declare their backend at the top level:

```yaml
version: 1
backend: compose # or kubernetes
services:
  - tools/cyberchef:
      state: up
```

`config apply`, `config plan`, `config validate`, `config migrate` and
profile/config-selected `service` commands read this field.
Use `--config FILE` for an exact file. `--profile NAME` selects
`config/profiles/NAME/services.yaml`. A supplied `--backend`
must agree with the file; it never overrides a declared backend.
The optional `config/profiles/services-schema.yaml` editor schema covers both
backends. Local Docker initialization copies the self-contained tracked schema
from `config-example/profiles/services-schema.yaml` without overwriting an
existing file.

Legacy files without `backend` retain Compose behavior unless the operator
explicitly selects `--backend kubernetes`. Directory names alone do not select
the execution backend. New manifests should always declare it.
Without a selector, `config apply` continues to use the local Docker-host
manifest. Backend selection does not select or authorize a live target:
Kubernetes still requires explicit target and durable state arguments.
The default Compose apply creates `config/profiles/localhost` as an alias to
the current host profile if absent. An existing alias must already name that
profile; unexpected links or real paths cause an error rather than replacement.
Explicit profile and config operations never alter the alias. `localhost` is
reserved for this shortcut, not a separately initialized profile.

### Capability matrix

| Capability | Compose | Kubernetes |
| --- | --- | --- |
| Configuration | `config/profiles/<profile>/services.yaml` | `config/profiles/<profile>/services.yaml` |
| Manifest operations | Ordered apply; operation override and optional pull-before-start | Ordered apply; `up`/`down` override only |
| Single-stack operations | `pull`, `up`, `down`, `restart`, `recreate`, `config`, `logs` | `up`, `down`; manifest selects backend, or use explicit `--backend kubernetes` without a manifest |
| Manifest `config validate` | Structure and non-secret variable references | Structure and bounded settings only |
| Validation side effects | No credential reads or Docker calls | No input-file/credential reads, conversion, receipts or cluster calls |
| `config env`, `exec`, `compare-secret` | Supported | `exec` supports selected-stack variables only; other operations unsupported |
| `down` | Compose teardown | Scale verified Deployments to zero; retain other resources |
| Ownership | Existing Compose contract; no labctl receipts | Durable receipts, target identity, resource UIDs and owner markers |
| Readiness | No general application acceptance guarantee | Desired-state submission only; no rollout wait |
| `service status` | Allowlisted container state/health observations; no labctl ownership | Verify receipt identities/ownership and observe Deployment replica counters |
| `config plan` | Offline sources, selected operations and GPU override files | Offline settings/target metadata; opt-in conversion lists generated identity candidates |
| Data migration/adoption | Not provided by registration | Not provided; no adoption or pruning |

`config validate` does not prove that conversion, credentials, images, storage,
networking or the application will work. Live acceptance is a separate gate.
### Routine single-stack operations

Select one registered stack without applying the rest of the profile:

```sh
scripts/labctl service restart tools/cyberchef --profile colony
scripts/labctl service up tools/cyberchef --profile k3s
```

`--config FILE` is an alternative to `--profile NAME`. The manifest selects the
backend using the same rules as config commands. The requested operation overrides
that entry's configured state for this invocation; it does not edit the manifest.
An unregistered stack fails before Docker or cluster calls. Defaults and per-stack
settings are merged as for manifest apply, but unrelated credential files and
conversion inputs are not opened. These commands do not update the `localhost`
symlink. Invalid manifest structure still fails even in an unrelated entry.

For configured Kubernetes commands, conversion settings come only from the
manifest. Extra `--converter-config`, `--env` and other conversion-policy flags
are rejected, rather than silently mixing two sources. The target may be set
explicitly in the manifest; the optional timeout remains an argument.
`down` needs no conversion or up-input files, but still requires the original
durable receipts.
Without a selector, the existing direct single-stack interface remains available;
Kubernetes then needs its explicit backend and conversion flags.

### Read-only status

```sh
scripts/labctl service status tools/cyberchef --profile colony
scripts/labctl service status tools/cyberchef --profile k3s \
  --kubeconfig /absolute/path/to/kubeconfig --context k3s \
  --state-dir config/profiles/k3s/state --timeout 1m
```

Status makes read-only CLI/API calls, never conversion, apply, scale, restart or
adoption calls. Compose status defaults to a 30-second deadline; `--timeout`
overrides it. Each Kubernetes request has a 30-second request timeout, but its
status operation has no overall deadline unless `--timeout` is supplied. A
stalled subprocess may hold the stack lock; cancellation limitations described
below still apply. Its JSON separates:

- `configuredState`: the selected manifest's intent, not the last submitted action.
- `submittedIntent: not-recorded`: existing receipts record identities, not an
  operation history. Status does not invent a successful prior submission.
- `ownership`: Compose is `not-tracked`; Kubernetes is `verified` only when every
  recorded resource still matches its UID and ownership contract. Retained
  namespaces are verified by UID, not claimed as labctl-owned.
- Observed container state and health, or Deployment spec/current/updated/ready/
  available replica counts and observed generation.
- `applicationHealth: not-verified`: even a `rollout-ready` Deployment or healthy
  container is not a protocol, routing, storage or application acceptance test.

Kubernetes status requires an existing private state directory and receipt. It
uses the same exclusive stack lock and private pinned-target snapshot, removing
only those transient files on normal return. Receipts, legacy state files, live
resources and configured state are unchanged. Existing locks are never removed
to proceed. Missing resources, unrecorded UIDs, foreign ownership, wrong cluster
or unreadable objects return a failing exit status without adoption. Status may
need read permission for every recorded kind, including Secrets; object contents
and raw CLI diagnostics are not printed.

Replica observations are `unknown` when controller/generation information is
absent, `progressing` while stale or incomplete, `paused` when paused,
`scaled-to-zero` for an observed zero-count spec, or `rollout-ready` when observed
current-generation counts agree. Zero counters do not prove all terminating Pods
are gone. When termination counters are unavailable, completion is `unknown`,
not `rollout-ready` or `scaled-to-zero`. Status is a
point-in-time snapshot, not an atomic audit or persistent stopped-state check.

Compose status invokes `compose ps --all --format json`, retaining only container
name, original service, lifecycle state, reported health and exit code. It accepts
JSON arrays and JSON Lines; command strings and raw diagnostics are withheld.
An absent health report is labelled `not-reported`, not healthy. No containers is reported
with `containerCount: 0`. Declared credential files are not opened: interpolation
gets placeholders, and secret-dependent project identities fail rather than
querying a guessed project. Explicit Compose `env_file` behavior remains separate
and the trusted Docker CLI may read those inputs. The Docker target continues to
follow the established invoking CLI environment, not the profile's name.

Status exits zero when inspection/verification succeeded, even for an unhealthy
container or an incomplete rollout. It is not a deployment health gate.

### Offline deployment preview

```sh
scripts/labctl config plan --profile colony \
  --stack tools/cyberchef --mode restart
scripts/labctl config plan --profile k3s --stack tools/cyberchef \
  --kubeconfig /absolute/path/to/kubeconfig --context k3s \
  --state-dir config/profiles/k3s/state
```

The JSON preview lists stacks in manifest order, configured and requested
operations, source files, selected target metadata and explicit conversion
policies. Unset policies are marked as delegated to converter configuration/
defaults, not guessed. It lists managed credential variable names and declared
key retirements, never credential values, reference paths, environment values or
rendered manifests. The Docker target is explicitly unresolved offline.
`--stack` requires registration; `--mode` previews an operation override without
editing the file. With neither, the complete configured sequence is shown.

By default no Docker or Kubernetes command runs, and no conversion occurs.
No credential files are opened and no receipts, target snapshots or state
directories are created.
Kubernetes target arguments are required for an unambiguous preview but their
paths are not opened and the cluster is not contacted.

To evaluate generated Kubernetes identity candidates for `up` entries, add
`--convert`. The embedded converter uses the same bounded conversion inputs and
explicit Secret references; labctl still does not read credential contents.
Conversion and manifest validation run in memory, without a conversion YAML or
secret-reference file. Errors identify the selected stack; typed safe converter
diagnostics are shown, but other errors are withheld because they may contain
private values. The report lists API version, kind, namespace and name only,
including proposed managed Secrets.
Down entries are never converted. Without conversion, `resourcesEvaluated` is
false rather than implying an empty resource set.

A preview is **not** an executable saved plan, live ownership/preflight check,
exact mutation diff or authorization to deploy. It does not reconcile receipts,
validate credential files, check retirement consumers or prove readiness.
Existing owned Secrets may be retained beyond the generated candidate list.
Compose source service keys are not resolved container/network/volume identities.
Apply re-reads inputs and performs its existing safety checks; changing inputs
after a preview does not bypass those checks.
Reports still contain metadata such as paths, context names, resource names and
UIDs. Keep them private. This is not a general credential scrubber: credentials
mistakenly embedded in metadata or non-secret identity inputs cannot be reliably
classified or redacted.

The isolated Go module is `tools/labctl`, with `scripts/labctl` as the
repository-root launcher. The launcher builds the binary when it is missing or
older than its Go sources, so Go is required on the host. It can also be built
explicitly:

```sh
task dev:labctl-build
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

## Konverter integration

Labctl uses the private [Konverter packages](../tools/labctl/internal/konverter/README.md)
in the same `tools/labctl` Go module
for Kubernetes `up` and opt-in `config plan --convert`. Conversion and manifest
validation happen in memory; no conversion YAML or secret-reference file is
created. Other operations do not run conversion. A standalone
`tools/labctl/cmd/konverter` remains available for direct observability PoCs and
runtime tests.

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

### Kubernetes services configuration

Start from the placeholder
[services example](../config-example/profiles/kubernetes/services.yaml) and
[structural schema](../config-example/profiles/services-schema.yaml).
The example is not a ready-to-deploy profile: its converter configurations
must be created and reviewed separately.

For a reproducible ten-stack conversion check without credentials or a
cluster, use the separate [offline fixture](../config-example/profiles/kubernetes/offline.yaml):

```sh
scripts/labctl config plan --config config-example/profiles/kubernetes/offline.yaml --convert
```

Expect `liveChecks: false`, `secretValuesRead: false` and evaluated
resources for every stack. The fixture uses synthetic domains, source
directories and a placeholder UniFi TLS transport. It is for `plan` only.
It does not install middleware, verify storage or establish live access.

```yaml
version: 1
backend: kubernetes
kubernetes:
  kubeconfig: ~/.kube/config
  context: k3s
  stateDir: state
defaults:
  converterConfig: converter/platform.yaml
  environment:
    MYDOMAIN: "lab.invalid"
services:
  - tools/cyberchef:
      state: up
      converterConfig: converter/cyberchef.yaml
```

For a manifest at `config/profiles/k3s/services.yaml`:

```sh
scripts/labctl config validate --profile k3s
scripts/labctl config apply --profile k3s
```

No backend flag is needed when the file declares `backend: kubernetes`.
The optional top-level `kubernetes` block selects all three target fields.
Relative paths resolve against the services file; `~` resolves to the user's
home. Explicit target flags may repeat matching values but conflicting values
are rejected. Without the block all three flags remain required.
`--mode down` overrides all registered entries to stop; it is not uninstall.

The manifest requires `version: 1` and a nonempty ordered list of unique stack
paths. Each entry supports `state` (`up` by default, or `down`), an optional
operator-only `note`, and the same settings available under `defaults`:

| Setting | Merge and meaning |
| --- | --- |
| `converterConfig` | One path per scope; default config first, then stack config |
| `clusterEnvPath`, `envOverlayPath` | Nonempty per-stack value overrides the default path |
| `loggingPolicy` | Stack-wide `reject` or `cluster`; a service's `x-kubernetes.loggingPolicy` overrides it |
| `dependencyPolicy` | Explicit `reject` or `app-retry`; no automatic relaxation |
| `environment` | String-valued interpolation inputs, merged by key; per-stack wins |
| `secrets` | Private file references, merged by key; see managed secrets below |
| `retireSecretKeys` | Map of original Compose service keys to key lists; per-service stack list replaces its default |

To migrate selected external logging policies to embedded policies, use
`labctl config migrate --profile NAME --embedded-logging-stack category/name`
(repeat the stack option as needed). The migration requires each external
policy to match the corresponding Compose extension, refuses a default external
policy, and preserves a private backup of the original profile. It does not
delete external policy files, read credential files or contact the cluster.
Review the converted plan before applying.

Relative paths in these settings and secret references resolve beside the
services manifest; relative paths *inside* converter configs keep Konverter's
declaring-file rules. Kubernetes environment values are explicit converter inputs;
Docker manifest `${OTHER}` expansion is not applied here. Keep credentials out
of `environment` and `--env`.

Conversion settings belong in the services file, not additional apply flags.
The complete list and required up-inputs are checked before cluster operations.
Stacks run in file order and stop on the first failure, reporting completed,
failed and unstarted entries. Conversion and API writes are not a cross-stack
transaction. Omitted stacks are neither stopped nor pruned. Preserve receipts
after partial failure and investigate before retrying.

### Managed secrets

Operators can manage declared file-backed values through `labctl secret`;
see [Managing declared secrets](services-configuration.md#manage-declared-secrets)
for the commands, scope selection and rotation precautions. The commands do
not add or remove manifest declarations and do not deploy workloads.

For file-mounted credentials, keep the mount and its consumers in the shared
Compose definition. Declare a profile secret with `path` and `composeSecret`,
for example `PASSWORD_PATH: {path: secrets/password, composeSecret: password}`.
Compose receives the validated source path as `PASSWORD_PATH`; use it in the
top-level Compose secret's `file` setting. Kubernetes maps the named Compose
secret to a managed `<compose-secret>-credentials` Secret, key `value`, without
reading the original Compose source. Multiple services can mount the same key.
Mount targets remain in Compose, rather than a second profile-level mount path.
Existing `file`-only declarations retain their environment-variable semantics.
Mounted files use subPath and require workload rollout after rotation; labctl's
secret revision annotations provide that rollout when managed content changes.

Kubernetes `config exec --stack ... --name ... -- COMMAND` is available for
trusted application configuration helpers. It resolves only named inputs from
the selected stack, without conversion or cluster access. Environment values
remain literal, as with Kubernetes deployment inputs. File-mounted declarations
are rejected by this interface; credential contents never become a path variable.
Credentials needed only by such a helper belong in Kubernetes `helperSecrets`
using the same `{file: path}` shape. They are not passed to conversion, mounted,
or created as Kubernetes Secrets. Only explicitly requested values are read.

Kubernetes manifest `secrets` uses the same `{file: path}` input shape as Docker,
but values are not passed to Konverter as interpolation inputs. A declared
variable can match a complete Compose environment interpolation, such as
`${PASSWORD}` or `${PASSWORD:-default}`, on one or more services. Labctl maps
the file to each corresponding container environment key. Composite expressions
are not supported. For compatibility, a name with no matching interpolation can
instead match an environment key on exactly one original Compose service.
Ambiguous direct-key matches, conflicting mappings and unmatched consumers fail.
Labctl supplies explicit converter
references to a namespaced `<compose-service>-credentials` Secret and creates
the Secret itself; arbitrary converter-generated Secrets remain forbidden.

Use owner-private, current-user-owned regular credential files (`0400` or `0600`)
without symlinked path components. Secret content is never included in receipts
or converter arguments. This is not a guarantee that an
application or a privileged cluster user cannot expose it.

Secrets participate in UID/ownership checks and are established before
Deployments. Changed managed values update revision annotations used for workload
rollouts; unchanged inputs retain their revision. `down` retains Secrets.
Removing a declaration does not delete its existing Secret or keys.
Explicit retirement uses original Compose service keys:

```yaml
retireSecretKeys:
  server: [OLD_TOKEN]
```

Retirement requires reviewed consumer checks, including retained/historical
workloads and PV references, and a completed Deployment rollout. Even retirement
of the final key retains the owned Secret and receipt. Consumer checks are not
atomic with concurrent controllers; coordinate changes. Existing foreign Secrets
or UID-less creation records are not adopted to recover a failed operation.

### Homepage discovery

The converter supports Homepage discovery for generated routes. Linkless
Homepage labels are not converted into cards. Legacy catalog files, if present,
are no longer read or modified; preserve existing recovery evidence.

The [Homepage acceptance](homepage-kubernetes-acceptance.md) documents synthetic
route discovery, RBAC and asset checks; it does not prove production readiness.

### Commands

Kubernetes is opt-in on `service up`, `service down`, `service status`, and
`config apply`. A selected manifest declares the backend; direct commands
without a manifest require `--backend kubernetes`.
Kubernetes manifest operations use an explicitly selected services file and target.

```sh
scripts/labctl service up tools/cyberchef \
  --backend kubernetes \
  --kubeconfig /absolute/path/to/kubeconfig --context k3s \
  --state-dir config/profiles/k3s/state \
  --converter-config config/converter/platform.yaml \
  --converter-config config/converter/cyberchef.yaml \
  --cluster-env-path config/profiles/k3s

scripts/labctl service down tools/cyberchef \
  --backend kubernetes \
  --kubeconfig /absolute/path/to/kubeconfig --context k3s \
  --state-dir config/profiles/k3s/state
```

The paths above are examples, not a supplied deployment profile. `kubectl` must
be on `PATH` and compatible with the selected cluster. Stack paths are anchored
to the repository; explicit flag paths are relative to the caller's working
directory, as for Compose's explicit config path.

Single-stack Kubernetes operations accept an optional positive `--timeout`
duration such as `--timeout 5m`. The deadline covers the entire operation.
Labctl passes it through to conversion and cancels in-flight `kubectl` commands
when it is reached. A timeout does not roll back changes already sent to the
cluster; retain the receipt and retry or investigate the resulting state.
Without this flag no operation deadline is imposed by labctl. Abrupt termination
of labctl itself can still leave the lock or snapshot behind.
Cancellation kills the direct subprocess, not its descendants; a wrapper or
credential plugin that keeps output pipes open may delay exit or continue
running. Use trusted executables and do not assume the deadline is a hard
upper bound on process exit.

Every Kubernetes operation requires an explicit kubeconfig, context and state
directory, either in the selected services file or via flags. No current-context
fallback is used. `up` uses only the stack's base Compose file and the explicitly
provided converter inputs:

- Repeatable `--converter-config` selects Konverter configuration files.
  Relative paths inside those configs retain Konverter's declaring-file rules.
- `--cluster-env-path`, `--env-overlay-path` and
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

Conversion diagnostics go to stderr and failures stop the operation. Labctl
does not enable partial conversion, fall back to Docker, build images,
provision the platform or adopt an existing conversion.

### Operation semantics

Kubernetes is declarative, so Docker operation names are not automatically
equivalent:

| Operation | Kubernetes behavior | Scope |
| --- | --- | --- |
| `up` | Convert, ownership-check, server-preflight, create/apply and restore desired replicas | Supported; explicit retained-claim release is available during reinstall |
| `down` | Scale verified Deployments to zero | Supported; no conversion required |
| `uninstall` | Preview or remove receipt-owned resources; optionally delete owned PVCs | Kubernetes only; explicit confirmation |
| `redeploy` | Preview or replace one stack, deleting only eligible obsolete claims | Kubernetes profile only; explicit data-loss confirmation |
| `status` | Verify receipt and report observed Deployment state | Read-only; no conversion required |
| `restart`, `recreate`, `config`, `logs`, `pull` | No implicit equivalent | Not supported |

`down` retains Services, routes, configuration, network policies, namespaces,
PVCs and PVs. Routes may still resolve but have no serving Pods. This is not
uninstallation and does not remove public load balancers or their cost.
An independent scaler, GitOps controller or operator can start workloads again;
labctl does not install a persistent stopped-state reconciler.

### Redeploy after claim identity changes

Redeploy operates on one registered Kubernetes stack. It previews by default:

```sh
scripts/labctl service redeploy core/authentik --profile k3s
scripts/labctl service redeploy core/authentik --profile k3s --confirm-data-loss
```

Review the preview immediately before confirming. The confirmed command
recalculates the selection and repeats the ownership, binding and consumer
checks; the preview is not a saved plan. It replaces receipt-owned workloads
and mutable resources. Namespace, PVs, owned Secrets, and PVCs still present in
generated output are retained with their existing identities and data. An obsolete PVC
is eligible for deletion only when its owned UID and PV claimRef match, the PV
is not owned and retained by this stack, and the bound PV is verified as a
`rancher.io/local-path` provisioned hostPath/local volume using the `local-path`
StorageClass and `Delete` reclaim policy. NFS, CSI, retained, unbound, unknown
or ambiguous storage fails closed. A desired workload cannot still reference an
obsolete claim. Actual node filesystems and external storage are not inspected:
operators must verify that the local-path backing directory is not shared or
network-mounted before confirming.
Secret key retirement is not combined with redeploy; complete that separately.

Claim deletion can permanently destroy data. New desired resource identities
must not already exist. PVC consumer checks are point-in-time, not a lock
against other cluster writers; coordinate a quiet window. The operation holds
the stack lock and pins the target throughout, journals the exact selection
and desired manifest fingerprint, and uses UID/resourceVersion delete
preconditions. It does not force conflicts, adopt objects, delete retained PVs
or preserve data from deleted claims.

Redeploy is not transactional and does not wait for readiness. If deletion is
pending or interrupted, retry the same confirmed redeploy with unchanged inputs.
An in-progress redeploy refuses a changed selection or non-secret manifest.
Secret key names are included, but values are re-read and are not included in
the fingerprint. Once the
uninstall has completed and a new active receipt has been written, recover a
failed reinstall with the normal `service up` operation instead; retain all
receipts, journals and archives.

### Release a retained claim without deleting it

A storage-layout change can intentionally remove a PVC from generated output
while preserving its data. After a completed `uninstall`, run the normal
reinstall with one or more explicit claims:

```sh
scripts/labctl service up dev/code-server --profile colony-k3s \
  --release-claim dev-code-server/data-751618427879ad5f
```

`--release-claim NAMESPACE/NAME` is valid only for a Kubernetes `up` that is
reinstalling a completed uninstall. The claim must be a retained PVC in that
reinstall, must not appear in the newly generated output, and must still match
its recorded UID and ownership. Labctl then removes only the ownership record
from the new active receipt. The PVC, PV and data are not deleted, and the
archived receipt remains the recovery record. A subsequent ordinary `up` does
not manage the released claim. Missing, replaced, duplicate, foreign, still-
generated, or non-PVC selections fail closed. Use this for intentional storage
migration, not to bypass a failed identity or retention check.

### Uninstall

`service uninstall` acts on one registered Kubernetes stack and its existing
receipt, without conversion. It previews by default. Review the output, then
explicitly confirm removal:

```sh
scripts/labctl service uninstall tools/cyberchef --profile k3s \
  --kubeconfig /absolute/path/to/kubeconfig --context k3s \
  --state-dir config/profiles/k3s/state
scripts/labctl service uninstall tools/cyberchef --profile k3s \
  --kubeconfig /absolute/path/to/kubeconfig --context k3s \
  --state-dir config/profiles/k3s/state --confirm-uninstall
```

By default, PVCs, PVs and namespaces are retained. Add `--delete-data` to both
preview and confirmed invocations to select recorded owned PVCs for deletion.
PVC deletion may delete backing storage according to the PV reclaim policy;
it does not prove secure erasure. External or foreign storage is not adopted.
The command checks for other consumers before and during deletion, but these
checks cannot atomically exclude concurrent controllers or external writers:
coordinate a quiet window. Namespace and recorded PV deletion are not supported.

Deletion is not transactional. Foreground workload deletion, remaining
consumers, finalizers or API errors can require retrying the same command with
the same data selection. The private receipt records deletion intent before
each request; preserve it and do not manually delete locks or recovery files.
The command retains an archived receipt in `history/` after completion and
verifies it before a subsequent fresh install.

`up` can add generated resources after checking they do not already exist. It
records their creation intent before conditional creation and records each UID
afterwards; foreign objects are never adopted. Removing or renaming recorded
resources still fails rather than silently discarding ownership or pruning them,
unless an exact retained PVC is explicitly released as described above.
Storage and namespaces
are create-only: existing generated PVs/PVCs are retained unchanged, not resized
or reconciled. External Secret/claim references remain external. The generated
claim size therefore describes a fresh claim, not necessarily the size of an
existing claim. In the current k3s profile, Mosquitto and Stirling PDF each
generate 10 GiB claims while their retained claims request 1 GiB. Review the
intended fresh-install and recovery sizes before changing those settings; do not
force ownership conflicts or resize existing claims merely to align a preview.
The generated
allowlist is Namespace, Deployment, Service, ConfigMap, PVC, PV, CiliumNetworkPolicy,
Traefik IngressRoute and validated stack-generated ServiceAccounts and read-only
Role/RoleBinding or ClusterRole/ClusterRoleBinding resources. DaemonSets, Jobs,
StatefulSets, CRDs, generated Secrets and generated cross-namespace network grants
remain unsupported. Configure [destination-owned database ingress](../tools/labctl/internal/konverter/docs/networking.md#destination-owned-database-ingress)
on the receiving stack. For [protected routes](authentik-kubernetes.md#protected-route-rehearsal),
pin the expected application hostname in the stack converter configuration.

Service-local `x-kubernetes.access` declares Kubernetes API access. Service
accounts default to no token mount;
only selected workloads opt in. Labctl independently checks the supported
read-only resource surface, rejects aggregation and external binding targets,
and requires each account and binding to be used within the generated stack.
Roles and accounts are established before bindings, and bindings before Pods.
Cluster-scoped resources participate in the same receipt, collision, UID and
ownership checks as namespaced resources.

Service-local `x-kubernetes.configFiles` can replace selected already-snapshotted
configuration files for Kubernetes. Replacement sources stay within the stack,
and original Docker inputs remain unchanged. Generated output is still ordinary
ConfigMaps, subject to Konverter's limits and labctl's existing ownership checks;
this is not arbitrary manifest patching or an additional lifecycle operation.

RBAC changes are server-preflighted; immutable binding role references are not
deleted/recreated to bypass validation. Resource removals still fail without
pruning. `down` scales workloads only, retaining accounts, roles and
bindings: it is not credential revocation or uninstall. Replaced resources,
foreign owners and manually deployed test resources are never adopted.

All objects are checked for ownership before mutation. New namespaces are
server-dry-run validated and created first because full namespaced server
preflight needs them to exist. A later preflight failure can therefore leave a
retained namespace and receipt, but no application workload has started.
All remaining writes are server-dry-run validated before actual writes.
Storage/config/network resources are established before Deployments.

Deployments default to `Recreate`, causing downtime during updates. A service
can explicitly select `x-kubernetes.rollout.strategy: rolling` when supported.
On an existing owned Deployment, a transition from `RollingUpdate` to `Recreate`
uses guarded UID/resourceVersion checks before applying the new strategy.
Review rollout and availability impact before deployment.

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
private and not symlinks. Use one durable directory per target, such as the
profile's `config/profiles/k3s/state`, under ignored `config/`, not a temporary
directory. A configured `kubernetes.stateDir` selects it for profile operations;
otherwise pass the same directory explicitly. A supplied flag must match the
configured directory. Receipt files are `0600` and atomically
replaced. They contain stack identity, the `kube-system` namespace UID as cluster
identity, a random owner token and exact resource identities/UIDs; they do not
contain manifests, environment values, credentials or configuration contents.
Conversion manifests and Secret references are passed in memory, not written to
temporary conversion files. Labctl sends resource bodies to `kubectl` on stdin.
Each operation first snapshots the explicit context using kubectl's minified,
flattened configuration. All later reads and writes use that same `0600` private
snapshot, including the initial cluster UID read. The snapshot contains resolved
credentials, is never printed and is removed on normal return; a crash can leave
it inside the private state directory for operator inspection/cleanup. The agent
must never read these credential-bearing snapshots. Original configuration
changes cannot retarget a running operation.

Each generated object's metadata has `labctl.invalid/managed-by: labctl`,
an opaque `labctl.invalid/owner` token and a `labctl.invalid/stack` annotation
containing the original stack path. Existing resources require matching
ownership and recorded UID. Existing namespaces are an exception: their UID
is recorded, but their labels/spec are never modified. Namespace-only selection
or deletion is never used.

The annotation prefix is fixed and neutral. Metadata from older deployments
must be migrated to `labctl.invalid` before management; labctl has no
compatibility-prefix fallback and does not relabel resources automatically.

A receipt is persisted before mutation and after each verified resource,
including namespace creation. An existing Secret with no recorded UID cannot be
automatically recovered, even with matching ownership markers. A missing/replaced previously
recorded object, ownership mismatch, changed cluster identity or lost/corrupt
receipt fails closed. Existing manually converted stacks are not adopted.
Do not delete receipts to retry or to target a different cluster.

### State layout

Receipts use `receipts/<stack>.json`; nested stack categories become directories.
Completed uninstall records remain in `history/`. Legacy catalog and
catalog-history files, if present, remain untouched. Back up the entire private state directory,
including history and recovery files. Use current labctl; the state format has
no compatibility fallback.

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
4. Prefer an application-supported console setting. Declare a reviewed
   service-local `x-kubernetes.applicationLogging` policy when needed; it is
   applied automatically.
   Use application configuration for console output; file relays require dedicated
   mounts and explicit root approval. An absent policy does not prove complete
   coverage, and arbitrary substitutions are unsupported.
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

`task dev:test-labctl` runs the full labctl and Konverter Go suites and validates
the example profile. Tests use fake executors and do not contact Docker or
Kubernetes by default. Conversion tests cover
synthetic inputs and the tracked CyberChef, OpenSpeedTest, Mosquitto and
Navidrome stacks, with cluster operations still fake.

The tracked-stack tests use explicit synthetic environment values, reserved
`.invalid` hostnames, local-only middleware overrides, omitted broker host ports
and fresh claim declarations. They check unchanged source files and stable
resource identities across start/stop/resume; they do not run the applications.

Live tests require separate authorization. See
[Kubernetes acceptance](labctl-kubernetes-validation.md) for the application
checks and runtime AppArmor boundary. Fake executors do not model
the Kubernetes API's field-management implementation or host security profiles.
