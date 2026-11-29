# Homepage Kubernetes acceptance

The tracked runner, `scripts/homepage_acceptance.py`, stages the actual
`core/homepage` and `dev/httpbin` Compose stacks into a private workspace, with
synthetic Homepage inputs from `tests/fixtures/homepage-kubernetes/`.
It copies Homepage's tracked Kubernetes profile and configuration replacements.
It never reads Docker host environment files or production application data.

## Scope and prerequisites

- Build the reviewed Konverter and labctl binaries before preparing a run.
- Use explicit absolute binary and kubeconfig paths, context, expected cluster
  UID and ingress IP. Kubeconfig contents are not printed or copied by this
  runner; labctl uses its existing private target snapshot boundary.
- Supply the existing metadata-only NFS inventory. The `media` entry must be
  read-only. Existing `homepage-icons` and `backgrounds` directories, including
  `background.jpg`, must be accessible to the selected NFS client.
- The cluster needs Traefik, `localaccess@file`, Cilium, local-path storage and
  the existing application log collector. The bounded Loki query endpoint and
  `observability-reader` must already exist.
- The administrative context must support impersonating that reader for the
  query and the generated Homepage service account for authorization checks.
  No service-account token contents are exported.

Preparation makes no cluster calls. It selects only synthetic dashboard
configuration, fresh logs storage and `.invalid` routes. Existing public
backgrounds are served read-only; they are not copied to fresh storage.
`up` creates one namespace-named synthetic SVG in `homepage-icons`, without
overwriting an existing different file. This test asset is retained.

## Reproduce

Use a new private directory under `config/` and a new namespace prefix. This
example uses placeholders deliberately:

```bash
python3 scripts/homepage_acceptance.py prepare \
  --state-dir config/homepage-acceptance-new \
  --namespace labctl-acceptance-homepage-new \
  --nfs-inventory /absolute/path/to/nfs-inventory.yaml \
  --kubeconfig /absolute/path/to/kubeconfig --context YOUR_CONTEXT \
  --cluster-uid EXPECTED_KUBE_SYSTEM_UID --ingress-ip YOUR_INGRESS_IP \
  --labctl /absolute/path/to/labctl \
  --konverter /absolute/path/to/konverter
```

For `up`, `verify` and `down`, repeat the state directory, kubeconfig, context,
cluster UID, ingress IP and binary arguments. The namespace and input selection
come from the retained plan; no new Konverter flags are introduced.

The common converter config enables stack profiles and Homepage label
translation. Per-stack config declares namespaces and Homepage's fresh logs
claim. Absolute media binds are matched exactly in a derived NFS inventory.
All configuration generation is in the tracked runner, not manual patches.

The two stacks intentionally use separate namespaces:

- `labctl-acceptance-homepage-new`: Homepage, its account/RBAC and asset claims.
- `labctl-acceptance-homepage-new-web`: httpbin and its generated discovery
  annotations, obtained from the existing Homepage Compose labels.

Sharing a namespace would collide on the generated Compose network policy.
Labctl rejects that ownership collision; do not bypass the check or share an
ownership token. Cross-namespace discovery is a stronger acceptance test, and
synthetic HTTP requests go through the existing Traefik grant rather than an
extra direct application-network grant.

## Operations and evidence

- `prepare`: copy public sources and record workspace hashes; refuse an existing
  state directory. Review generated config or run offline conversion before up.
- `up`: check the expected cluster UID and prepared target. Require an absent
  namespace for each stack that has no receipt. Apply only through labctl.
  Submitted desired state is not application readiness; run `verify` next.
- `verify`: verify every receipt resource UID and ownership, wait for both
  deployments, and test discovery/status through Homepage's actual API.
  Compare served background/icon hashes to mounted files; verify read-only
  access, disabled Docker integration and enforced AppArmor. Check cross-namespace
  pod reads and denied Secret reads/workload creation. Check both isolated
  routes and find a unique synthetic httpbin request in Loki through the
  impersonated read-only query interface.
- `down`: verify existing receipts and scale their deployments to zero. A
  partially completed run can be stopped without inventing a missing receipt.
  Namespace, storage, RBAC, network policies, routes, icon and receipts remain.
  This is not uninstall or credential revocation.

Workspace changes fail closed; create a fresh run rather than modifying staged
inputs, deleting receipts, bypassing locks or adopting existing resources.
Each successful verification writes a timestamped `evidence-*.json`. Failed
tool commands retain private diagnostic logs. Treat those logs as private and
untrusted; do not publish raw credentials or unrelated application messages.
The runner never deletes cluster resources or recovery data.

The routes use Traefik's default certificate for `.invalid` names. The HTTPS
probe explicitly skips certificate verification and does **not** prove TLS
trust, public DNS, authentication or production cutover readiness.

## Validated behavior

The isolated two-namespace deployment passed live discovery, running pod status,
RBAC denials, read-only NFS background and icon checks, route HTTP checks,
AppArmor enforcement and synthetic Loki ingestion. This validates the synthetic
acceptance path, not all Homepage widgets, all workloads or a production move.
The Docker Homepage and the earlier manual test remain independent.
