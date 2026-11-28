# Docker socket proxy

Provides Homepage and CrowdSec with restricted, read-only Docker API access on
the shared `proxy` network. Start this stack before its consumers. It has no
published host port; access to the Docker socket and proxy network remains
privileged and must be limited to trusted services.

The proxy exposes container, daemon-info, service and task reads. `POST=0`
disables write operations; the socket mount itself is not a substitute for API
authorization.

## References

- [Docker Socket Proxy](https://github.com/Tecnativa/docker-socket-proxy)
- [Homepage Docker integration](https://gethomepage.dev/installation/docker/)
