ddclient is a Perl client used to update dynamic DNS entries for accounts on Dynamic DNS Network Service Provider. It was originally written by Paul Burry and is now mostly by wimpunk.
It has the capability to update more than just dyndns and it can fetch your WAN-ipaddress in a few different ways.

## References

- Home: [Home | ddclient docs](https://ddclient.net/)
- Source: [GitHub - ddclient/ddclient: ddclient updates dynamic DNS entries for accounts on a wide range of dynamic DNS services.](https://github.com/ddclient/ddclient)
- Image: [ddclient - LinuxServer.io](https://docs.linuxserver.io/images/docker-ddclient/)

## Native environment-backed configuration

The tracked `ddclient.conf` uses ddclient's native `password_env`, `zone_env`
and `host_env` settings. The Cloudflare token is supplied at runtime through the
service-specific environment file; it is not rendered into a config file or
image. `MYDOMAIN` supplies the zone and the Compose service constructs the two
host names.

The image's init step runs `chmod 600 /config/*`. A read-only bind of
`ddclient.conf` therefore fails initialization and can leave the updater
stopped. Keep the whole `/config` directory writable and seed the tracked
configuration into it before starting or recreating the service:

```bash
sudo mkdir -p "${DOCKER_VOLUMES}/ddclient"
sudo install -m 600 -o "${PUID}" -g "${PGID}" \
  config/ddclient.conf "${DOCKER_VOLUMES}/ddclient/ddclient.conf"
sudo chown -R "${PUID}:${PGID}" "${DOCKER_VOLUMES}/ddclient"
```

Run these commands with the service's environment variables loaded. The image
defaults to UID/GID `1000:1000` when run without the Compose user override.
Repeat the install step whenever the tracked config changes. For Kubernetes,
seed the same file into the writable `/config` claim before allowing the
updater to run; never mount it as a read-only ConfigMap or host file. The
idempotent `ansible/playbooks/k3s-platform-extras.yaml` playbook performs this
claim discovery, config installation and required restart.

## Kubernetes preparation

The K3s profile declares a separate private Cloudflare token file and uses a
fresh cache claim. Do not start it merely to test conversion: it can update
the configured zone and wildcard DNS records on a schedule. Review the token's
scope, target names and interaction with the existing updater first. Supplying
the token makes the configured `up` entry eligible for a full profile apply.
