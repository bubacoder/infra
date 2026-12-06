Code-server is VS Code running on a remote server, accessible through the browser.

Alternative: OpenVSCode Server
- [GitHub - gitpod-io/openvscode-server: Run upstream VS Code on a remote machine with access through a modern web browser from any device, anywhere.](https://github.com/gitpod-io/openvscode-server)
- [OpenVSCode Server - LinuxServer.io](https://docs.linuxserver.io/images/docker-openvscode-server/)

## Kubernetes

The k3s profile uses a private password file and `localaccess@file`, not the
Docker ForwardAuth configuration below. The password file is referenced from
the private services profile; do not copy it into configuration or logs.
Fresh PVCs hold the configuration, repositories and SSH directory; they do not
contain the Docker host's existing repositories or keys. Sudo is not configured.
Back up the PVC contents and the private credential before changing storage.

## References

- Home: [Coder | Enterprise AI Development Infrastructure & Governance](https://coder.com/)
- Image: [linuxserver/code-server - Docker Image](https://hub.docker.com/r/linuxserver/code-server)
- Source: [GitHub - coder/code-server: VS Code in the browser](https://github.com/coder/code-server)
- FAQ: [code-server/docs/FAQ.md at main · coder/code-server](https://github.com/coder/code-server/blob/main/docs/FAQ.md)

# Authentik ForwardAuth

Authentik ForwardAuth limits browser access to code-server to Authentik's
`developers` group. Every authorized user reaches the same container,
workspace, repositories, and mounted SSH material; this is not a multi-user
authorization boundary.

## Setup

```bash
scripts/authentik-apps.py --application code-server --apply
scripts/labctl service recreate dev/code-server
```

Keep `localaccess-authentik@file` on the router and keep the service reachable
only through Traefik's `dev-code-server` network. Set `PASSWORD` or
`HASHED_PASSWORD` temporarily only when local recovery is necessary.

## Verify

Confirm authorized access, non-member denial, logout, session-refresh group
revocation, WebSocket/editor functionality, recovery, and absence of a direct
browser route.
