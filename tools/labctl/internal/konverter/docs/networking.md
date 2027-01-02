# Networking

## Services and publication

Explicit published TCP/UDP ports generate LoadBalancer Services by default.
`publishMode: nodeport` or `--publish-mode nodeport` instead requires public
ports in 30000–32767; LoadBalancer accepts 1–65535. No dynamic allocation,
remapping, ranges or host-IP bindings are translated.

`expose` creates ClusterIP ports. With publication too, the base Service
is internal and `<service>-published` contains only published mappings.
Traefik backends join the internal Service; exposed-only ports never become
public. TCP and UDP may share a number; duplicate public protocol/port pairs
fail within a conversion, not across independently converted stacks.

LoadBalancer publication coexists with Traefik, including direct HTTP ports.
**Direct access bypasses Traefik auth, middleware and TLS termination.**
Explicit NodePort mode retains legacy Traefik precedence, suppressing published
TCP mappings with a diagnostic; HTTP routing cannot absorb published UDP.

An existing LoadBalancer implementation is required. Konverter configures no
controller, external IP, firewall, node labels or host port reservations.
K3s ServiceLB uses eligible node host ports, not dedicated LAN addresses;
conflicts can leave Services/helpers pending. Traefik often already uses 80/443.

Optional converter config:

```yaml
version: 1
loadBalancer:
  allowedCIDR: 192.0.2.0/24
  externalTrafficPolicy: Local
```

`allowedCIDR` requires Cilium and LoadBalancer mode. It grants only each
published workload's backend target TCP/UDP ports, not frontend numbers,
expose-only ports, egress or host/node identities. This permits Pod ingress,
not a filter specific to one Service VIP. Rules are additive and can introduce
first ingress isolation. A configured `/0` explicitly trusts the world.

Traffic policy is separate from CIDR trust. Omission leaves Kubernetes defaults;
Local is never inferred. `Cluster` may source-NAT traffic; `Local` needs a ready
backend on the receiving node. Source preservation depends on the real path.
Do not broaden grants to compensate for unexpected NAT.

## Compose networks and Cilium

For explicit networks, the CLI defaults to `--network-policy=cilium`.
Membership policies allow same-network ingress in the application namespace;
egress is unrestricted. External and bridge networks are approximations,
not Docker attachments or cross-namespace DNS. Implicit networking does not
create isolation or Services. The direct conversion API requires an explicit
network choice when needed.

`--network-policy=none` omits generated membership policies; `reject` rejects
explicit networks. Existing cluster policies still apply. Custom drivers/IPAM
are not silently translated. Network membership alone creates no Service/DNS.

Emitted policies do not prove enforcement, propagation timing or first-packet
isolation. Verify policy before workloads when startup isolation matters.
Keep authentication and least privilege as independent controls.

A historical controlled Cilium v1.20.4 experiment reproduced unauthorized
Service TCP handshakes from stale per-CPU endpoint loopback state; subsequent
ACK/data were denied, with no observed application data access. Generated policy
was correct. No fix or affected-version range was established. This external
datapath finding is not solved by broader converter grants; infrastructure owns
version/mitigation review and validation. Detailed evidence remains in Git
history (`mongodb-service-path-diagnostic.md` before repository cleanup).

## Require a protected application route

Set `requireForwardAuth: {adminer: adminer.apps.example.invalid}` in the
stack converter file. Each service must have one matching `websecure`
host rule below priority 100 with only `localaccess-authentik@file`.
Conversion explicitly enables TLS and refuses direct ports and alternate
network modes. The option restores the original protected Compose chain
over a trial `localaccess@file` override; conflicting replacements fail.
The controller and application settings must be paired. See the
[rehearsal](../../../../../docs/authentik-kubernetes.md#protected-route-rehearsal).

## Destination-owned database ingress

For labctl, keep all writes in the destination stack's own namespace.
Use a **destination converter file** with the actual generated namespace
and original Compose service keys on both sides. Example:

```yaml
version: 1
namespace: database-postgresql
ingressFrom:
  database-postgresql/postgresql:
    tools-mattermost/mattermost: 5432/tcp
```

Each caller gets its own namespace **and** name **and** instance selector
and only its listed ports. The destination must be a non-initializer on a
named Cilium network with matching `expose` ports. No external resources,
DNS aliases, credentials or egress permissions are created. Trust writers
of Pod labels in the source namespace and review all additive policies.

Keep the caller's `workloadOverrides.<service>.omitConnections` for the
equivalent caller-owned grant. See the [paired example inputs](../../../../../config-example/profiles/kubernetes/converter/)
for PostgreSQL/Mattermost and MongoDB/UniFi. Merge these sections into the
stack-specific converter files, keeping common settings separate. Do not
repeat top-level sections across the layered files.

To revoke, remove the caller from the destination map. For the last caller
use `database-postgresql/postgresql: {}` under `ingressFrom` and reapply
the **database** stack through labctl. This emits the same policy with
`ingress: [{}]` (default deny, other grants remain additive). Never use
`ingress: []`: Cilium can reject the update and retain the prior grant.
Omitting the destination entirely is not revocation. Require the live
policy's `Valid=True` condition and a fresh denied connection from the old caller;
also check unrelated clients, existing sessions and database grants.

## Cross-namespace connections and controller trust

Caller-owned service extensions declare exact destination ingress:

```yaml
x-kubernetes:
  connections:
    backend:
      service: "backend/worker"
      ports: "8080/tcp,5353/udp"
```

The destination is namespace/original-Compose-service-key. Cilium mode generates
a destination-side policy matching that workload and the caller's namespace AND
app/instance labels, on declared ports only. It creates no target Namespace,
Service, DNS rewrite, egress or RBAC. Initializers cannot own grants.
Applying requires destination-namespace permissions; destination existence and
actual ports remain the deployer's responsibility. Pod-label identity assumes
trusted writers. Permission removal from output does not revoke applied grants.

To trust an ingress controller, explicitly supply both its namespace and Pod
selector equalities, through CLI flags or converter configuration:

```yaml
version: 1
traefik:
  namespace: ingress
  podSelector:
    app.kubernetes.io/name: traefik
```

All equalities must match. In Cilium mode the extra policy permits only routed
backend TCP ports. Each routed workload must have explicit network membership,
avoiding unapproved first isolation. No controller identity is discovered;
non-routed workloads/other ports get no grant. Policies remain additive.

## Host and disabled networking

`network_mode: host` needs `x-kubernetes: {hostNetwork: true}` on every declaring
service, including selected initializers. It emits hostNetwork and
ClusterFirstWithHostNet, not privilege, scheduling or host firewall settings.
The extension also records an optional acknowledgement, allowing the same
source to select `network_mode: none` in a disconnected profile. Direct labels
remain host-only and cannot enable host networking by themselves.
Reject mixed Pod networking modes, published mappings, memberships and ordinary
Pod-identity connection/controller grants. Node exposure, discovery, port
conflicts and rollout overlap need independent review.

For host-networked services that cannot use ordinary controller grants, set
`x-kubernetes: {hostNetwork: true, disableTraefik: true}`. The Kubernetes
projection omits all `traefik.*` labels, emits no route or controller policy,
and leaves direct node access as a separately verified path. The Compose
labels remain unchanged.

`x-kubernetes.disableHomepageDiscovery: true` omits Homepage labels from
Kubernetes discovery without changing Compose. Use it for wildcard or
otherwise non-literal route rules that cannot map to a dashboard host.

`network_mode: none` instead requires Cilium, emitting ingressDeny/egressDeny
for that workload. Explicit denies cannot be reopened by additive allows.
Pod interfaces and loopback remain: this is not Docker's loopback-only namespace
or a sandbox. Node exceptions, privilege and propagation timing still matter.
All attached initializers must agree. Membership, publication, expose, routing
and connection grants conflict; no DNS exception is inferred. Existing Traefik
labels may remain only when a single `traefik.enable=false` or
`x-kubernetes.disableTraefik: true` disables routing.

## Traefik HTTP subset

`traefik.enable=true` requires explicit backend server ports. Multiple routers
may share a backend; multiple backends require explicit router `.service`.
Only routed ports join the generated Service/controller grants; unused backend
definitions are still validated. Keys are case-insensitive; duplicates fail.

Supported router suffixes are rule, middlewares, entrypoints, service, priority,
tls and tls.certresolver. Backend scheme is explicitly http by default,
including port 443; https/h2c are supported. Missing single-backend rules use
``Host(`<service>.<MYDOMAIN>`)`` and require explicit valid MYDOMAIN.
EntryPoints default to websecure, but that name alone does not promise TLS.
Full rule-expression execution is delegated to Traefik.

Middleware order is preserved. References must be existing same-namespace CRDs
or `name@file`; definitions, auth endpoints, plugins, certificates and resolvers
belong to bootstrap, never inferred or weakened. `traefik.docker.network` is a
diagnosed omission, not a Kubernetes interface selector or access grant.
The Docker-only `com.centurylinklabs.watchtower.enable` label is also omitted
with a diagnostic; it does not configure Kubernetes image updates.

Explicit backend `loadbalancer.serversTransport` accepts an existing bare
same-namespace CRD name or `name@file`. It does not infer HTTPS, CA trust,
transport definitions or insecure TLS. Other providers/cross-namespace syntax
fail. External transport policy and file-provider availability are unverified.

### External compatibility constraints

Traefik v3.6.0/v3.7.13 legacy dynamic-service naming uses Kubernetes
namespace/Service/port, not scheme/transport. Different references to one port
can overwrite each other. Therefore shared-port backends must use identical
schemes/transports. Do not assume or enable v3.7.13 `safeNaming`.

Provider-qualified transport permissions are separate from CRD cross-namespace
permissions. v3.7.13 `crossProviderNamespaces` nil allows all, while an empty
list denies all. Konverter does not configure either permission.
See upstream [v3.6.0][traefik36] and [v3.7.13][traefik37] provider source.

Tests use the pinned v3.6.0 IngressRoute schema; schema validity does not
prove middleware availability, rule execution, admission or TLS trust.

[traefik36]: https://github.com/traefik/traefik/tree/v3.6.0/pkg/provider/kubernetes/crd
[traefik37]: https://github.com/traefik/traefik/tree/v3.7.13/pkg/provider/kubernetes/crd
