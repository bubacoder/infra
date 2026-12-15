Eclipse Mosquitto is an open-source MQTT broker implementing versions 5.0, 3.1.1, and 3.1 of the MQTT protocol.
It is lightweight and suitable for devices from single board computers to full servers, providing publish/subscribe
messaging capabilities with support for TLS, WebSockets, and various authentication methods.

TODO: Consider enabling TLS/SSL certificates for secure connections on port 8883
TODO: Implement authentication with password file and ACL for access control
TODO: Configure performance tuning for high-throughput environments (max_connections, max_queued_messages)

## Kubernetes logging

The service's `x-kubernetes.configFiles` replaces the snapshotted configuration
with `kubernetes-config/mosquitto.conf`, which logs to stdout.
This does not change `config/mosquitto.conf` or Docker.
The existing node collector then discovers console output in eligible namespaces.

This does not migrate the broker, configure authentication or expose ports.
Keep the two configurations in sync; an offline test checks that only the log
destination differs.

## References

- Home: [Eclipse Mosquitto](https://mosquitto.org/)
- Source: [GitHub - eclipse-mosquitto/mosquitto: Eclipse Mosquitto - An open source MQTT broker](https://github.com/eclipse/mosquitto)
- Image: [eclipse-mosquitto - Official Image | Docker Hub](https://hub.docker.com/_/eclipse-mosquitto)
- Configure Authentication: [Authentication methods | Eclipse Mosquitto](https://mosquitto.org/documentation/authentication-methods/)
