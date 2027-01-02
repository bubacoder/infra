Syncthing replaces proprietary sync and cloud services with something open, trustworthy and decentralized.
Your data is your data alone and you deserve to choose where it is stored, if it is shared with some third party and how it's transmitted over the Internet.

## References

- Home: [Syncthing](https://syncthing.net)
- Image: [linuxserver/syncthing - Docker Image](https://hub.docker.com/r/linuxserver/syncthing)

## Kubernetes access and data

Syncthing keeps host networking for peer discovery. The Kubernetes projection
uses `hostNetwork: true` and `disableTraefik: true`; the GUI is a direct node
listener on TCP 8384, not a Traefik route. Review the node firewall, peer
port 22000 TCP/UDP and discovery port 21027 UDP. The profile's converter
configuration maps the node data directory explicitly; verify that mount before
starting. The config claim holds the preserved device identity, folder IDs and
index. Test a real file round trip and conflict handling before retiring
Compose state.
