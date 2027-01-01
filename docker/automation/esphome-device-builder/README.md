ESPHome Device Builder is a tool for creating custom firmware for ESP8266/ESP32 microcontrollers
through simple YAML configuration files and managing them through Home Automation systems like Home Assistant.

## Isolated Kubernetes preview

For a disconnected trial, set `ESPHOME_NETWORK_MODE=none` together with
`ESPHOME_TRAEFIK_ENABLED=false` in the stack's environment overlay and
select Cilium. Preview with labctl and check for both ingress and egress
deny rules, no IngressRoute or published Service, and the intended existing
`/config` bind. Use only a disposable copy. This mode cannot establish LAN
discovery, dashboard access, downloads or over-the-air updates. Compose
defaults to host networking with routing enabled. Host networking also
exposes TCP 6052 directly; verify application authentication and firewall
rules before enabling it on a destination.

## Persistence and recovery

The dashboard uses `${DOCKER_VOLUMES}/esphome-device-builder/config` at
`/config`. Compose refuses a missing bind source. For a genuinely new installation,
prepare the directory explicitly. For an existing installation **restore first**:
an empty directory hides the previous configuration. Keep the parent private
(0700 on Colony) and preserve the original numeric ownership and file modes.
Device definitions, credentials and keys are sensitive.

1. Before replacing a legacy container, identify its actual `/config` mount
   and all writers. Record the volume identity privately. Quiesce edits and
   stop the container without removing it or its volume.
2. Archive the whole tree from a read-only mount with numeric ownership,
   permissions, timestamps, ACLs and extended attributes. Use a private
   recovery directory outside the live tree. Verify the archive checksum,
   restore into an empty isolated directory, and compare the restored tree
   with the archive before activation. Never extract over an existing tree.
3. Place the verified tree at the bind source and start only this stack
   through labctl. Confirm the bind, image, dashboard access and expected
   devices; do not flash firmware as a recovery test. Preserve the previous
   volume and archive until an independent restore succeeds.
4. For rollback, stop new writes, preserve any changes made since the
   checkpoint and restore the known-good copy into a separate directory.
   Switch the bind back to verified content before starting the matching
   image. Reverting the YAML alone does not reattach an anonymous volume.

The bind falls under the [application snapshot source](../../../docs/backup.md).
Check actual off-host snapshot coverage and test recovery separately. Private
Colony checkpoints use the profile's `backups/esphome-device-builder-<UTC>/`
directory (`config.tar`, `config.tar.sha256`, `original-volume`).

TODO: Consider implementing non-privileged mode with specific device permissions for improved security
TODO: Set up udev rules for automatic USB device discovery

## References

- Home: https://esphome.io
- Source: [GitHub - esphome/esphome: ESPHome is a system to control your ESP32, ESP8266, BK72xx, RP2040 by simple yet powerful configuration files and control them remotely through Home Automation systems.](https://github.com/esphome/esphome)
- Docs: https://esphome.io/guides/getting_started_command_line/#bonus-esphome-device-builder
- Image: [esphome/esphome - Docker Image](https://hub.docker.com/r/esphome/esphome)
