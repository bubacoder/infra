Client for Cloudflare Tunnel, a daemon that exposes private services through the Cloudflare edge.

## References

- Home: [Cloudflare Tunnel · Cloudflare One docs](https://www.cloudflare.com/products/tunnel/)
- Image: [cloudflare/cloudflared - Docker Image](https://hub.docker.com/r/cloudflare/cloudflared)
- Setup Guide: https://www.crosstalksolutions.com/cloudflare-tunnel-easy-setup/

## K3s deployment

The production connector runs in K3s as `security/cloudflared`; Docker
cloudflared is stopped. The connector receives its remotely managed ingress
from Cloudflare Zero Trust and sends both public hostnames to K3s Traefik.
No Docker-era host aliases, host-local origin forwarders, or `extra_hosts`
entries remain. Do not run a second connector against the same tunnel with
different ingress targets.

The Compose file remains a rollback source. A future connector change must
preserve the current remote ingress and DNS ownership; do not enable the
Compose connector alongside the K3s Deployment.

## Cloudflare dashboard configuration

Both DNS names are proxied CNAMEs to the tunnel's
`<tunnel-id>.cfargotunnel.com` hostname. The tunnel's public hostnames use
K3s Traefik as their origin:

| Public hostname | Service | Additional application settings |
| --- | --- | --- |
| `speedtest.example.invalid` | `HTTPS` `192.168.1.12:443` | TLS → Origin Server Name `speedtest.example.invalid`; HTTP Host Header `speedtest.example.invalid`; keep TLS verification enabled. |
| `connect.example.invalid` | `HTTPS` `192.168.1.12:443` | TLS → Origin Server Name `guacamole.example.invalid`; HTTP Host Header `guacamole.example.invalid`; keep TLS verification enabled. |

The fallback remains `http_status:404`. `connect.example.invalid` is protected by
Cloudflare Access, so an unauthenticated request is expected to return a 302
to the Access login page rather than a tunnel 404.

Verify from outside the host's split-DNS view, or resolve the hostname to a
Cloudflare edge address explicitly: local DNS resolves both names directly to
`192.168.1.12`, which bypasses Cloudflare and can produce misleading results.
Check that the K3s connector has registered tunnel connections and received
the expected ingress configuration, then verify `speedtest` returns 200 and
`connect` returns the Access redirect.
