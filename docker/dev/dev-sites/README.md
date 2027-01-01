# Dev Sites

Nginx serves the contents of the configured site directory.

## Kubernetes content migration

Compose defaults to the tracked `content/` directory through
`DEV_SITES_CONTENT_PATH`. Kubernetes uses
`x-kubernetes.workload.bindSources` to map `/usr/share/nginx/html` to
`${DOCKER_VOLUMES}/dev-sites/content` on the node. This keeps the Compose
source unchanged and requires the directory to exist. Copy the tracked
`content/` tree there before activation, verify file ownership and served
routes, and update the copy when sites change. The profile's storage policy
may convert this bind to a generated PVC; inspect the plan and copy content
into that claim rather than assuming the host path was used.
On the disposable K3s VM, a 1 GiB local-path claim served the copied
`studylist` tree at `studylist.dev.apps.example.invalid` and returned the
custom 404 for a missing path. The bare `dev` host returned 403 because no
root index exists; decide whether that route is required.

Homepage discovery is disabled in Kubernetes because its wildcard
`HostRegexp` rule cannot be represented as a literal dashboard host. Preserve
the required dashboard link manually and verify wildcard host/path routes.
