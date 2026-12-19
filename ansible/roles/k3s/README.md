# K3s

Installs a single K3s server on an amd64/arm64 Debian-family systemd host using
the [official installer](https://docs.k3s.io/quick-start). The role uses upstream
defaults: the stable channel on first installation, containerd, SQLite, Flannel,
CoreDNS, Traefik, ServiceLB, metrics-server and local-path storage. No Docker
installation, external datastore or cluster joining is required. The separate
[`k3s_cilium` role](../k3s_cilium/README.md) can prepare Cilium on a fresh VM
before this role runs; Cilium is not installed by `k3s`. Optional direct
controller access adds one `tls-san` to the K3s configuration. Allow at least 2 CPU
cores and 2 GB RAM; 4 GB RAM is preferable for workloads.

## Bootstrap (Proxmox or AWS)

Initialize either target with the K3s profile:

```bash
task bootstrap:init TARGET=proxmox PROFILE=k3s BOOTSTRAP_CONFIG_DIR=config/my-k3s
# Or use TARGET=aws with a separate deployment directory.
```

For opt-in direct controller access, add `K3S_API_HOST=k3s.example.com` and an
optional `K3S_CONTEXT=my-k3s` during initialization. The API name must resolve
externally unless you privately enable the AdGuard DNS settings described below.
This creates no VM, changes no existing deployment and keeps provider settings
from the target template for review.

Alternatively, initialize normally and replace these sections in its private
`bootstrap.yaml` before planning:

```yaml
roles:
  - debian_base
  - k3s
services: []
host: {}
dns:
  enabled: false
```

Retain the template's `version`, `target`, `vm` and provider section. Use a dedicated
VM name such as `k3s-proxmox` or `k3s-aws`. Existing Docker deployments are not
migrated or uninstalled by changing role selection. Use a fresh VM: K3s's bundled
Traefik/ServiceLB need ports 80/443 and must not compete with an existing proxy.
Bootstrap rejects selecting Docker applications alongside this default K3s role.

Follow the usual [Proxmox](../../../docs/setup.md) or
[AWS](../../../docs/bootstrap-aws.md) plan/apply procedure, passing the same target
and deployment directory throughout. `configure` applies this local role without
requiring a published guest repository ref. `verify` independently checks the
enabled/running service, root-only kubeconfig, API readiness, Ready nodes and
availability of the default packaged deployments. Verification never installs,
restarts, upgrades or changes Kubernetes resources.

While apply is still running, use the same target and deployment directory:

```bash
task bootstrap:status TARGET=proxmox BOOTSTRAP_CONFIG_DIR=config/my-k3s
# Or use TARGET=aws with that deployment's directory.
```

Status reports the current VM/EC2 state and, once trust has been established,
K3s service and node readiness. This read-only snapshot does not check all
packaged deployments; run `bootstrap:verify` after apply for acceptance, passing
the same target and deployment directory.

AWS still provisions/verifies its standard `/storage` data disk. **K3s defaults
store cluster state and local-path volumes on the OS disk** under
`/var/lib/rancher/k3s`, not on `/storage`. Size the OS disk for workloads and back
up cluster state, the server token and application data separately; retaining only
the AWS data disk does not preserve this cluster. Default AWS bootstrap security
groups do not expose TCP 6443 unless K3s controller access is selected. When enabled,
Terraform allows it only from `aws.admin_source_address` (never from everyone).
Existing HTTP/HTTPS rules still apply to applications later exposed through ingress.

## Optional Cilium networking

Select the separate [`k3s_cilium` role](../k3s_cilium/README.md) **before `k3s`**
in private `bootstrap.yaml` before the first apply:

```yaml
roles: [debian_base, k3s_cilium, k3s]
services: []
```

Retain VM/provider settings and any `k3s.access` settings. Omit the Cilium role
for upstream Flannel defaults; no separate enable flag is required. Bootstrap
separately verifies Cilium rollouts after K3s readiness. Installation details,
the pinned chart and migration/removal guards belong to the Cilium role guide.

## Access and lifecycle

### Opt-in swap on an existing host

The role also supports an **isolated, explicitly selected** `LimitedSwap` profile
for an existing host. It does not configure swap itself or change the default
AWS/Proxmox bootstrap profile. The profile requires cgroup v2 with swap
accounting, active swap with at least 10% free at preflight, and an explicitly
pinned K3s release containing Kubernetes 1.34 or newer. It refuses existing
unmanaged K3s servers, partial server state, other kubelet drop-ins and K3s
configuration files. API-access and Cilium bootstrap configuration are not
supported with this isolated profile. Inspect failures; do not delete existing
state to pass the guard.

The dedicated `ansible/playbooks/k3s-existing-host.yaml` targets only the
`k3s_existing_hosts` inventory group. For example, an operator can privately
configure an inventory with:

```yaml
all:
  children:
    k3s_existing_hosts:
      hosts:
        workstation:
          ansible_connection: local
          k3s_existing_host_acknowledged: true
          k3s_swap_enabled: true
          k3s_swap_version: "v1.34.1+k3s1" # Example only: select a supported, reviewed release.
          k3s_swap_system_reserved_memory: 8Gi
          k3s_swap_kube_reserved_memory: 1Gi
```

These are illustrative values, not a recommended release or guaranteed
reservations. Review the selected release and memory needs first. This playbook
still installs the **default packaged Traefik and ServiceLB**. It refuses to
proceed if local TCP 80 or 443 is listening, but this is not a complete check for
NAT, other addresses, network rules or future port use. In particular, it is
**not suitable for colony while Docker Traefik owns those ports**. A separate
coexistence/ingress design and implementation is required first. Never stop
Docker or Traefik merely to pass this check.

The drop-in `/var/lib/rancher/k3s/agent/etc/kubelet.conf.d/90-infra-swap.conf`
sets `failSwapOn: false`, `memorySwap.swapBehavior: LimitedSwap`, and the two
memory reservations before the first K3s start. No eviction thresholds, cgroup
enforcement, sysctls, swapfile configuration or Docker settings are changed.
An ownership receipt at `/var/lib/rancher/k3s/agent/etc/infra-swap-receipt`
binds repeat runs to the selected release and reservations; preserve it for
recovery.
Reservations reduce scheduler allocatable capacity; they do not prevent Docker or
desktop processes consuming RAM. Kubelet eviction defaults remain in effect.
The role verifies the effective kubelet configuration and refuses to change an
existing drop-in or restart an existing server to apply new values. Review swap
encryption and the potential exposure of sensitive memory separately.

Before any authorized live run, establish a baseline for memory/swap pressure,
disk I/O, desktop responsiveness and critical Docker services. Near-full swap
is a reason to investigate, not to run `swapoff` or bypass the preflight. After
installation, verify Node Allocatable and effective kubelet settings, then test a
small representative Burstable workload and its cgroup swap limit. Monitor
swap-in/out rates, memory and I/O pressure, evictions and existing service
latency. Stop the trial if the host degrades. Changes to the profile, recovery,
and any restart or uninstall require a separately reviewed procedure; K3s
cleanup can affect shared networking or cluster data.

Swap does not add schedulable RAM. Workload requests should reflect realistic
resource needs; do not lower requests simply to increase swap allowances. See
the upstream [swap guidance](https://kubernetes.io/docs/concepts/cluster-administration/swap-memory-management/)
and [K3s kubelet configuration](https://docs.k3s.io/installation/configuration#kubelet-configuration-files).

Ubuntu 26.04 runtime AppArmor integration is available through the separate,
explicitly approved [`k3s_apparmor` role](../k3s_apparmor/README.md). It is not
enabled by this installer and does not automatically upgrade K3s or rewrite
workload security settings.

For optional shared middleware, Cloudflare DNS-01 and persistent certificates,
select [`k3s_traefik`](../k3s_traefik/README.md) after this role. It configures
the bundled controller through HelmChartConfig, requires explicit feature
settings and refuses adoption of manually managed resources. It is independent
of Cilium/API access; default K3s needs no certificate credentials.

On the guest:

```bash
sudo k3s kubectl get nodes
sudo k3s kubectl get pods -A
```

Admin kubeconfig remains root-owned mode `0600` at
`/etc/rancher/k3s/k3s.yaml`. By default it stays on the guest. To opt into direct
`kubectl`/K9s access **from the Linux bootstrap controller**, add to the same
private `bootstrap.yaml` (retaining the provider/VM settings):

```yaml
roles: [debian_base, k3s]
services: []
host:
  domain: k3s.example.com
dns:
  enabled: true
  # adguard_urls: [https://adguard.example.com] # Proxmox local DNS, if managed here
k3s:
  access:
    enabled: true
    context: k3s-proxmox
    install_context: true
    # host: k3s.example.com # Defaults to host.domain.
```

AWS DNS management also needs `dns.cloudflare_zone` and a scoped private
`dns.cloudflare_token: {file: path}`. AdGuard endpoints also require credential
file references under `dns.adguard_username` and `dns.adguard_password`.
For DNS maintained outside bootstrap, use
`dns: {enabled: false}` with `k3s.access.host` set to an externally resolvable
name or a fixed IPv4 instead of `host.domain`. Proxmox public records, DHCP and
router DNS remain outside bootstrap; reserve a stable address. Clients must reach
TCP 6443, and the API TLS certificate must match the configured host. Do not expose
the API publicly without appropriate network restrictions.

Bootstrap-managed DNS requires a fully qualified `host.domain` such as
`k3s.example.com`, not a short name like `k3s`; `bootstrap:show-config` checks this
offline. List every local AdGuard endpoint so bootstrap verifies and tracks
record ownership independently on each instance. It never edits the controller's
hosts file as a fallback.

The controller needs `kubectl`, Python 3/PyYAML and a private `~/.kube` (mode `0700`;
an existing `~/.kube/config` must be a regular `0600` file). Configure retrieves the
admin credential through pinned SSH, validates DNS/TLS and the Ready node **before**
writing `~/.kube/k3s-proxmox.yaml` and registering unique cluster/user/context names
in `~/.kube/config`. Existing context selection and unrelated entries are preserved;
conflicting names or operator edits fail closed. A private ownership receipt and
private backups of changed existing config stay under the deployment's
`state/backups/`; its ownership receipt stays in `state/`.
No credentials are printed or passed as command arguments. Run:

```bash
kubectl config use-context k3s-proxmox
kubectl get nodes
k9s
```

`bootstrap:configure` refreshes a deployment-owned copy when K3s rotates the
admin certificate. `bootstrap:verify` checks the installed client without
reinstalling or changing it; `bootstrap:status` shows controller access readiness.
After a reviewed `bootstrap:destroy`, cleanup removes only deployment-owned
controller credentials and contexts (no cluster connection is required), while
preserving unrelated kubeconfig entries and private recovery records. If an
operator changed owned credentials, cleanup stops rather than overwriting edits.
Only explicitly enabled profiles export cluster-admin credentials to the
controller. Workstation access from another machine requires its own approved
credential distribution; the bootstrap controller is not automatically your laptop.

Adding a new hostname to an **existing** K3s installation updates `config.yaml`
and restarts the service once. If the existing API certificate does not acquire
the new SAN, the controller's TLS check fails before any client kubeconfig is
installed. Inspect the K3s certificate and plan a separately approved
[certificate rotation](https://docs.k3s.io/cli/certificate#rotating-client-and-server-certificates)
with backups, then rerun `bootstrap:configure`. Never disable TLS verification
or delete the existing cluster state to bypass this check.

The installer is downloaded over verified HTTPS and verifies the downloaded K3s
binary against the upstream release checksum. The installer script itself follows
the upstream URL; it is not pinned. Repeat runs skip installation when the default
systemd unit exists and ensure the service is enabled/started. They do **not**
follow stable-channel changes or automatically upgrade an existing cluster.
Review [manual upgrades](https://docs.k3s.io/upgrades/manual) separately. A partial
installation or externally customized cluster requires investigation rather than
deleting the unit or state to force reinstall.

Removing `k3s` from `roles` does not uninstall it. There is no automatic role-level
teardown: upstream `/usr/local/bin/k3s-uninstall.sh` deletes local cluster data and
requires explicit approval and backups. VM teardown remains provider-specific.
