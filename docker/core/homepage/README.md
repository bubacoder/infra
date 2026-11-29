A highly customizable homepage (or startpage / application dashboard) with Docker and service API integrations.

Start [`core/docker-socket-proxy`](../docker-socket-proxy/README.md) before
Homepage for its Docker integration.

`HOMEPAGE_ICONS` selects the custom-icons directory and defaults to `./icons`.
`HOMEPAGE_ASSETS_MODE` controls the icons and backgrounds bind mount mode and
defaults to `rw`; set it to `ro` when both directories are read-only.

## Kubernetes API access

The stack-local `kubernetes.yaml` profile references `kubernetes-access.yaml`.
It is loaded only when the common Konverter configuration explicitly enables:

```yaml
stackProfile:
  file: kubernetes.yaml
  missing: ignore
```

The declaration creates a dedicated Homepage service account and cluster-wide
read-only access to pods, namespaces, Traefik IngressRoutes and named inspection
of the IngressRoute CRD. It grants no Secret reads or write operations.
Read-only pod and route metadata can still contain sensitive inline values.
The profile also replaces only the generated `/app/config/kubernetes.yaml`
and `/app/config/docker.yaml` snapshots with the reviewed files under
`kubernetes-config/`: in-cluster Traefik discovery is enabled and Docker
integration is empty. The original files under `config/` remain Docker inputs.
Enable `homepageDiscovery: true` in the common converter configuration to
translate other workloads' existing `homepage.*` labels into discovery
annotations. Konverter generates the pod selector; widget labels are deliberately
omitted with a diagnostic. Review permissions before deployment. Annotation
translation does not itself grant Homepage access to the Kubernetes API.
Docker Compose ignores these profile files.

## References

- Home: [Home - Homepage](https://gethomepage.dev/)
- Source: [GitHub - gethomepage/homepage: A highly customizable homepage (or startpage / application dashboard) with Docker and service API integrations.](https://github.com/gethomepage/homepage/)
- Docker integration: [Docker Installation - Homepage](https://gethomepage.dev/installation/docker/)
- Dashboard Icons: [GitHub - homarr-labs/dashboard-icons: Your definitive source for dashboard icons.](https://github.com/homarr-labs/dashboard-icons/)
- Search for Dashboard Icons: https://andrzej-zuralovic.github.io/dashboard-icons-searcher/
