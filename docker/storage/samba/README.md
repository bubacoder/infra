Samba via crazy-max/docker-samba image.
Users and shares are configured in config/config.yml (mounted at /data/config.yml).
${ADMIN_USER} and ${ADMIN_PASSWORD} are passed as container env vars so that
config.yml can reference them via envsubst at container startup.

## Existing state

The `/data/config.yml` bind does not cover the rest of `/data`. Colony has
additional files in a Docker volume at `/data`, outside the application bind
snapshot. Preserve the volume before replacing the container. Account for the
nested configuration bind separately; do not include `/samba/*` shares in a
runtime-state export. Verify server identity, account mappings and client
access on an isolated restore before assuming the state is regenerable.

## Kubernetes trial

The K3s preparation exposes only the existing read-only media NFS export to
Samba and uses an isolated network policy; it does not publish an SMB port.
Other host paths are omitted. The account name and password are separate
profile-managed secrets, not copied from the Docker host. Samba's `/data`
runtime state is ephemeral in this trial. Verify NFS permissions for the
configured UID/GID before attempting SMB access.

## References

- Source: [GitHub - crazy-max/docker-samba: Samba Docker image](https://github.com/crazy-max/docker-samba)
- Image: [crazymax/samba - Docker Image](https://hub.docker.com/r/crazymax/samba)
