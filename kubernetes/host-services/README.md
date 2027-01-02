# Host/native services behind K3s Traefik

K3s Traefik can route to applications that are not Kubernetes workloads. Use a
Service without a selector plus an explicit EndpointSlice, then an
IngressRoute in the same namespace. This replaces the old Docker Traefik
file-provider entries for host/native applications.

`host-services.yaml` contains two examples using `example.invalid` hostnames.
The production manifest with real hostnames is kept privately at
`config/kubernetes/host-services/host-services.yaml`:

- **Hermes** (`192.168.1.12:9119`): a native host process. The endpoint is the
  host's LAN address, so the K3s Traefik Pod must be able to reach that
  listener. The route keeps the old `localaccess@file` boundary.
- **Kopia** (`10.42.0.11:9080`): the Docker container publishes only
  `127.0.0.1:9080`; `k3s-kopia-ui-forward.service` forwards the Cilium
  host-only address to loopback. This keeps the UI off the LAN while
  preserving `localaccess-authentik@file` at Traefik. If Cilium's host address
  changes, update both the unit and the EndpointSlice. Check it with:

  ```sh
ip -4 -o addr show cilium_host
  ```

Apply the private production manifests and host-seeded configs with the
idempotent platform-extras playbook:

```sh
ansible-playbook -i config/profiles/colony-k3s/inventory.yaml \
  ansible/playbooks/k3s-platform-extras.yaml \
  -e k3s_platform_extras_acknowledged=true
```

The playbook applies both private manifests, installs the reviewed Frigate
writable config, and seeds ddclient's writable claim without printing private
values. For a one-off manual route check, the equivalent command is:

```sh
kubectl --kubeconfig config/profiles/colony-k3s/kubeconfig --context default \
  apply -f config/kubernetes/host-services/host-services.yaml
```

To add another HTTP host/native application, copy a Service, EndpointSlice and
IngressRoute block, set the real address/port, and choose the intended
middleware. Do not point a route at a Docker bridge IP: K3s Pods cannot reach
it. Use a host listener or a host-only forwarder instead. HTTPS backends need
a Traefik `ServersTransport` when the certificate is private or self-signed.

These routes are platform exceptions, not labctl-managed application
resources; keep them outside application receipts.
