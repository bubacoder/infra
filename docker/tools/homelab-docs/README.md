Static website containing the lab documentation, generated from the repository.
Build the image with `task docs:build`; for the source list and local build
workflow, see the [documentation site guide](../../../docs/web/README.md).

## References

- Repository: [Documentation site source and build guide](../../../docs/web/README.md)

## K3s image rebuild

K3s uses its own containerd image store, not the Docker daemon's store. Build
and import the tracked image before deploying or refreshing the K3s workload:

```sh
task docs:build
docker save "local/docs.${MYDOMAIN}:latest" | sudo k3s ctr images import -
```

The Kubernetes deployment uses `imagePullPolicy: Never`; after importing a new
`latest` image, restart the `homelab-docs` Deployment through the reviewed
Kubernetes operation path and verify `https://docs.${MYDOMAIN}/`. The build uses
the pinned Hugo modules and checksums under `docs/web/`; the resulting image
was rebuilt and the route verified on 2026-12-28.
