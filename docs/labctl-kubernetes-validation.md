# Labctl Kubernetes validation

## Scope and safety

Validate the real labctl and Konverter binaries using tracked Compose sources and
pinned images against an explicitly selected cluster. Platform services remain
Ansible-owned. Confirm the cluster identity before making changes, use isolated
test namespaces and fresh storage, and keep test routes local-only.

Use private ownership receipts and the exact converter inputs when resuming a
stack. Labctl does not adopt existing resources or prune them. `down` scales
workloads to zero and retains their resources and PVCs; namespace or volume
deletion is a separate destructive operation requiring explicit approval.
Check PV reclaim policies before deleting claims or namespaces.

`up` submits desired state; it does not wait for application health. Verify
readiness, restart counts and the actual application protocol, especially when
the workload has no readiness probe. Confirm resource identities, images and
storage bindings remain unchanged across stop and resume.

## Application acceptance

| Application | Compose source | Checks |
| --- | --- | --- |
| CyberChef | `docker/tools/cyberchef/cyberchef.yaml` | HTTP page, stop and resume, Loki request marker |
| OpenSpeedTest | `docker/tools/openspeedtest/openspeedtest.yaml` | HTTP page and stop/resume |
| Navidrome | `docker/media/audio/navidrome/navidrome.yaml` | HTTP page, database and synthetic data survive replacement, PVC/PV identities remain unchanged |
| Mosquitto | `docker/automation/mosquitto/mosquitto.yaml` | QoS1 retained publish/subscribe, graceful database save and recovery, log ingestion and enforced confinement |

Use reserved `.invalid` hostnames and local-only Traefik routes for isolated
tests; omit published host ports. A test with TLS verification disabled does not
establish trusted-certificate acceptance. Do not reuse production claims, host
application directories or NAS mounts for destructive tests.

## AppArmor on k3s

The opt-in [`k3s_apparmor` role](../ansible/roles/k3s_apparmor/README.md)
integrates Ubuntu's named unconfined `runc` profile with k3s's bundled runtime.
Its attachment matches a release directory containing exactly 64 lowercase
hexadecimal characters, so ordinary release changes do not require a new
runtime hash in inventory. The role preserves the profile body, containerd
policy and Ubuntu hardening sysctls; ownership receipts and recovery data are
kept under `/var/lib/k3s-apparmor/`.

Without this integration, Ubuntu's restricted unconfined transitions can stack
container and host application profiles. For example, the host Mosquitto
profile can deny access to the image's standard `/mosquitto/` paths. The
solution is runtime integration, not a Mosquitto-specific path exception or
disabling AppArmor. Existing processes retain their prior confinement until
replaced. Verify the effective process profile on the node, not just the Pod's
declared security context. Deliberate workload-specific exceptions, such as
Cilium's explicit `Unconfined` settings, remain separate decisions.

Validate broker configuration access, signals, graceful shutdown, persistence
and expected denials under the enforced container profile. Reboot and actual
k3s upgrades require their own acceptance checks; a canary alone does not
establish either.
