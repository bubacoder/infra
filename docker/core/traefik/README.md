The Cloud Native Application Proxy

The Cloudflare DNS token is mounted as `cloudflare-dns-api-token` and read by
the ACME DNS provider through `CLOUDFLARE_DNS_API_TOKEN_FILE`. Declare
`CLOUDFLARE_DNS_API_TOKEN_PATH` with the matching `composeSecret` name in the
Traefik stack profile. Other services using the same token still require their
own configuration. The pinned image runs as root; verify secret-file access if
changing the runtime user or using rootless Docker or user namespaces.

## References

- Home: [Unified Control Plane for APIs, Models, and Agents | Traefik Labs](https://traefik.io/)
- Source: [GitHub - traefik/traefik: The Cloud Native Application Proxy](https://github.com/traefik/traefik)
- Comparison with nginx: [Nginx Proxy Manager versus Traefik](https://blog.lrvt.de/nginx-proxy-manager-versus-traefik/)
- Customizing error pages in Traefik: https://www.imandrea.me/blog/traefik-custom-404/
