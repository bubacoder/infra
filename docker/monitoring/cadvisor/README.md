# Host-level Docker cAdvisor (optional rollback/monitoring component)

Native K3s cAdvisor (kubelet) metrics cover Kubernetes containers. This optional
host-level cAdvisor was previously used for the remaining Docker platform
services, listening on `192.168.1.12:9338` with the historical
`instance="cadvisor:8080"` scrape label. It is retired on Colony; native
Prometheus no longer scrapes it. K3s container metrics remain covered by the
`kubelet` and `kubelet-cadvisor` jobs.

If re-enabled for a Docker-only host, keep the endpoint private, allow the
Prometheus egress explicitly, and treat the privileged host filesystem mounts
as a host-agent trust boundary. It is not a Kubernetes workload and has no
application data.
