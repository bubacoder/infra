# Kubernetes assets

Canonical public assets for Kubernetes platform services. Ansible roles own
installation, updates, resource ownership and verification; this directory
does not introduce a separate deployment mechanism.

## Layout

```text
kubernetes/
├── cilium/
│   ├── cilium-chart.yaml
│   └── cilium-network.yaml
├── crowdsec/
│   ├── acquis.yaml
│   ├── agent-start.sh
│   ├── production-start.sh
│   ├── profiles.yaml
│   └── start.sh
├── observability/
│   ├── Chart.yaml
│   ├── values.yaml
│   ├── files/
│   └── templates/
└── traefik/
    └── crowdsec-plugin/
        ├── Dockerfile
        └── stage.sh
```

- **`cilium/`**: the pinned K3s HelmChart and server network configuration,
  installed and guarded by the
  [Cilium role](../ansible/roles/k3s_cilium/README.md).
- **`crowdsec/`**: LAPI startup and remediation configuration used by the
  bootstrap compiler and
  [CrowdSec role](../ansible/roles/k3s_crowdsec/README.md). The existing-host
  production files provide split LAPI/agent startup and K3s acquisition. The
  Docker rollback acquisition file remains under `docker/core/crowdsec/`.
  Application-log acquisition is enabled only through the reviewed production
  profile.
- **`traefik/crowdsec-plugin/`**: the plugin-only image build context and
  non-fatal source-staging initializer used by the
  [Traefik role](../ansible/roles/k3s_traefik/README.md).
- **`observability/`**: the dependency-free native Prometheus/Grafana/Loki/
  Fluent Bit chart, installed and verified by the
  [observability role](../ansible/roles/k3s_observability/README.md).

These files are not a recursive `kubectl apply` bundle. For example,
`cilium-network.yaml` is host-side K3s configuration, `cilium-chart.yaml`
requires the K3s Helm controller, and CrowdSec's files are runtime fragments.
Use the owning role's documented workflow.

Application Compose stacks can separately use
[labctl's Konverter-backed Kubernetes backend](../docs/labctl-design.md#kubernetes-backend)
for explicit single-stack `up`/`down` operations or ordered services manifests
declaring `backend: kubernetes`. Manifest-based operations do not require a
backend flag; target and ownership-state arguments remain explicit.
This does not manage or adopt
the Ansible-owned platform services above.
The [routine operations guide](../docs/labctl-design.md#routine-single-stack-operations)
also covers profile-aware single-stack commands, receipt-verified read-only status,
and offline previews with opt-in conversion of generated resource identities.

## Related locations

- `ansible/`: deployment, ownership, safety guards and verification.
- `scripts/bootstrap/`: input validation and public manifest generation.
- `tests/`: offline/native regressions and opt-in runtime checks.
- `docs/`: operating guides and validation evidence.
- `config-example/profiles/`: placeholder application profiles and schemas.
- `config-example/kubernetes/`: platform configuration examples.
- `config/`: ignored private inputs, credentials and generated manifests.

Do not put real credentials or private generated configuration here. Shared
Docker/Kubernetes Traefik policy currently remains under
`docker/core/traefik/config/dynamic/`; it is not Kubernetes-only configuration
and must not be duplicated here.
