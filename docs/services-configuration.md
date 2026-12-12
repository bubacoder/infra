# Service configuration and management

This guide covers selecting, configuring and operating applications with labctl.
A profile describes desired service states and their settings; the Compose stack
defines how an application runs. Labctl supports Docker Compose and Kubernetes
profiles. This is the operator workflow and common configuration reference.
For authoritative backend semantics, lifecycle, ownership, and edge cases, see
[Labctl design](labctl-design.md). Creating a new Compose stack and its service
README is covered by [Compose architecture and patterns](../docker/guidelines.md).

Live deployment, stopping and removal require operator authorization. Selecting
a profile does not itself authorize operations on a host or cluster.

## Profiles and stack definitions

Profiles are stored in the ignored `config/profiles/<name>/services.yaml`.
Select one with `--profile NAME`, or use `--config FILE` for an explicit manifest
outside the profile layout; do not combine the two. A profile identifies
configuration, not a Docker host: Compose commands operate on the selected
local Docker target. Use a separate profile for each deployment and keep the
profile and its credential files private and backed up.
Declare `backend: compose` or `backend: kubernetes`; an explicit backend
selection must not contradict the manifest. Legacy manifests without a backend
default to Compose unless an explicit backend is supplied.

The tracked examples in `config-example/profiles/docker-host/` and
`config-example/profiles/kubernetes/` illustrate the two backends. They are
examples, not credentials or ready-to-apply deployment plans. Review all values,
paths and selected services before using one.

For a new local Docker host, `task docker:init-local-config` creates a minimal
profile and private secrets directory without overwriting an existing host
profile. Inspect the task and its prerequisites first. The default Compose
apply can create `config/profiles/localhost` as an alias to the current host
profile; it refuses to replace an unexpected existing alias or directory.
Explicit profile and config operations do not alter this alias.

Stacks live under `docker/<category>/<name>/<name>.yaml`. Stack identifiers
use the full path below `docker/`, for example `core/traefik` or
`media/video/jellyfin`. An application README documents its required settings
and application-specific setup, authentication and recovery precautions.

## Declare services and settings

This is a minimal Compose profile, not a complete configuration for these
applications:

```yaml
version: 1
backend: compose
defaults:
  environment:
    TIMEZONE: "Etc/UTC"
    MYDOMAIN: "example.com"
  secrets:
    SHARED_TOKEN:
      file: secrets/shared-token
services:
  - core/traefik:
      state: up
      secrets:
        CLOUDFLARE_DNS_API_TOKEN_PATH:
          path: secrets/cloudflare-dns-api-token
          composeSecret: cloudflare-dns-api-token
  - tools/searxng:
      state: down
      environment:
        MY_SETTING: "example"
      secrets:
        SEARXNG_SECRET:
          file: secrets/searxng-signing-key
```

Services are processed in list order. `up` selects a stack for deployment;
`down` selects its stop operation. Compose also accepts the documented
operation states such as `pull`, `restart`, `recreate`, `config` and `logs`;
Kubernetes profiles support `up` and `down`. Removing a declaration does not
uninstall the service or remove its data.

`defaults` supplies shared settings; a stack entry overrides a shared variable
of the same name, including across `environment` and `secrets`. A variable
cannot be declared in both sections of the same scope. Use quoted strings for
environment values. Do not place credentials under `environment`; variable
names are not automatically classified as secrets.

For Compose, `${OTHER}` in an environment value can refer to another declared
non-secret manifest variable after defaults and stack settings are merged.
Missing references, cycles, secret references and expressions such as
`${OTHER:-default}` are rejected. Shell variables and legacy dotenv files are
not sources for these references. Kubernetes environment values are explicit
converter inputs and do not use this manifest expansion.

Labctl does not load legacy dotenv files and disables Compose's implicit
project `.env` interpolation. Explicit Compose `env_file` directives and
non-labctl consumers remain separate; preserve their inputs until individually
migrated. See [Compose patterns](../docker/guidelines.md) for stack layout,
networks, storage and application README conventions.

## Declare secrets

Declare a secret before setting its value. Paths below are relative to the
directory containing `services.yaml`, unless absolute. The declaration
contains a reference, never the secret value:

| Declaration | Use |
| --- | --- |
| `TOKEN: {file: secrets/token}` | Read the file contents for an environment secret. |
| `PASSWORD_PATH: {path: secrets/password, composeSecret: password}` | Pass a file path for the named Compose secret declared and consumed by the stack. |
| `helperSecrets: {TOKEN: {file: secrets/token}}` | Kubernetes-only secret input for a trusted configuration helper, not a workload secret. |

`file` with `composeSecret` is also accepted for existing profiles; use
`path` with `composeSecret` for new mounted secrets. Mounted files retain
their host ownership and permissions: verify that the container's actual user
can read them. Kubernetes maps declared Compose-mounted secrets to its managed
Secret workflow; see [managed secrets](labctl-design.md#managed-secrets).

Environment-injected secrets can be inspected by Docker and privileged host
users. Labctl filters exact declared secret values from Docker output, but
cannot recognize transformed or encoded values. Treat command output and
application logs accordingly.

### Manage declared secrets

Commands below use the repository's `scripts/labctl` entry point. Choose the
exact scope that declares the name: `--stack CATEGORY/NAME` for a stack, or
`--defaults` for shared values. A stack can inherit defaults for deployment,
but manage a shared declaration with `--defaults`. The commands do not add,
edit or remove manifest declarations.

```sh
scripts/labctl secret list --profile myhost
scripts/labctl secret list --profile myhost --stack ai/litellm
scripts/labctl secret set --profile myhost --stack ai/litellm LITELLM_MASTER_KEY
some-command | scripts/labctl secret set --profile myhost --stack ai/litellm --stdin LITELLM_MASTER_KEY
scripts/labctl secret edit --profile myhost --stack ai/litellm LITELLM_MASTER_KEY
scripts/labctl secret show --profile myhost --stack ai/litellm --yes LITELLM_MASTER_KEY
scripts/labctl secret delete --profile myhost --stack ai/litellm LITELLM_MASTER_KEY
```

All options precede the secret name. `list` reports declared scope, name and
type; it does not read values or report whether files exist. `set` prompts
without echo, or reads standard input with `--stdin`. It refuses to overwrite
an existing value unless `--replace` is supplied. `edit` prompts for a complete
replacement without displaying the existing value; it is not an external
editor. Avoid passing credentials as command arguments.

`show` writes the value to standard output without adding a newline. Showing it
on a terminal requires `--yes`; output and pipes are sensitive. `delete`
requires confirmation, or `--yes` for automation, and refuses references
shared within the selected profile. Check other profiles and external consumers
before deletion. Deleting a stored secret does not revoke it at its provider,
remove it from running workloads, or guarantee secure erasure.

Labctl creates missing directories and files with private permissions; unsafe
existing files and symlinked paths are rejected rather than fixed. Secret
input must be nonempty UTF-8 text without NUL and at most 1 MiB. Labctl removes
one final LF or CRLF when reading file-backed environment or helper secrets.
`secret set` stores the supplied bytes as-is; mounted `path` plus `composeSecret`
files retain those bytes, including any final newline. When piping a mounted
secret, avoid adding a newline (for example, use `printf %s`). Keep private
backups: file-backed storage does not provide secret versioning or recovery.

Updating a stored value does not rotate credentials at an external provider or
automatically redeploy workloads. Follow the application's rotation procedure
and apply the affected stack as required. Never generate replacement database
passwords, encryption keys or identity secrets during recovery unless the
application's recovery procedure explicitly calls for it.

## Validate and operate services

Run commands from the repository root. Validation checks configuration offline,
without opening credential files or running Docker:

```sh
scripts/labctl config validate --profile myhost
scripts/labctl config plan --profile myhost
```

Review the plan and the target before an authorized change. Apply a profile or
operate a single declared stack with:

```sh
scripts/labctl config apply --profile myhost
scripts/labctl service up core/traefik --profile myhost
scripts/labctl service status core/traefik --profile myhost
```

Use the same profile or explicit config consistently. Kubernetes requires an
explicitly selected cluster and durable ownership state, configured in the
profile or supplied through target options. Follow the
[Kubernetes labctl guide](labctl-design.md) before applying, stopping or
uninstalling workloads; do not replace ownership receipts with empty state.
`down` and removal have different effects, and storage deletion requires
separate review.

For task shortcuts, including apply and stop, see
[application operations](../docker/README.md#service-operations). `task apps:apply`
and `task apps:stop` retain the default Compose profile when `PROFILE` is omitted;
set `PROFILE` to select another configured services profile, including one that
declares `backend: kubernetes`:

```sh
task apps:apply PROFILE=my-kubernetes-profile
task apps:stop PROFILE=my-kubernetes-profile
```

For these shortcuts, the selected Kubernetes profile must configure the explicit
cluster target and durable ownership state required by labctl. To supply target
options directly instead, use the explicit `scripts/labctl` commands above. The
image pull/update shortcuts remain Compose-only.
Image updates, backups and recovery have their own documented procedures.
Other host-oriented shortcuts are also intentionally not Kubernetes-generic:
`apps:ollama-port-forward`, `obsidian:*`, `docs:collect`, `docs:build`,
`docs:export`, `docs:deploy`, `repo:star-github-repos`, and the combined
`backup` task use Docker-host paths, Docker commands, Compose-only operations, or
Compose-only `config exec --defaults`. Their task descriptions identify these
boundaries; use explicit labctl operations for other Kubernetes workloads.

The offline Ollama task uses the same Ollama HTTP helper for Compose and
Kubernetes. `PROFILE` defaults to `localhost`; the selected profile must register
`ai/ollama` and its `https://ollama.<MYDOMAIN>` route must be reachable from the
task host. The tracked
[Kubernetes profile](../config-example/profiles/kubernetes/services.yaml)
prepares Ollama for CPU-only use with a persistent model claim configured in
[`converter/ollama.yaml`](../config-example/profiles/kubernetes/converter/ollama.yaml).
This does not deploy the workload; review the generated conversion and target
before an authorized apply. GPU Compose overrides are not applied by this path.

For offline inspection, `scripts/labctl config env --profile myhost --defaults`
or `--stack CATEGORY/NAME` returns non-secret environment values. It cannot
detect credentials mistakenly stored under `environment`; review output
before sharing. `config exec` passes explicitly selected values to a trusted
helper command, which can inspect or print them. It inherits the invoking
environment, with selected manifest values overriding it, and does not read
unrequested secret files. Kubernetes has additional restrictions on helper
inputs. For the available flags and
backend-specific behavior, see [Labctl design](labctl-design.md).

`scripts/labctl config migrate --config FILE` converts the old category/name
list format offline and retains a private backup. It does not start or stop
services. Do not discard backups or recovery records to bypass a safety check.
