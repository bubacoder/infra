Frigate is a local NVR (network video recorder) system built for Home Assistant
that uses AI-powered object detection on IP cameras. It minimizes resource use
and maximizes performance by only looking for objects when and where necessary,
performing real-time detection locally using OpenCV and TensorFlow.

## Kubernetes configuration

`kubernetes-config/config.yml` is the reviewed CPU profile for the real
`reolink_front` camera with OpenVINO detection and recording. Compose's
`FRIGATE_CONFIG_FILE` defaults to the Docker bind file; the K3s profile points
it at a writable host copy so Frigate can migrate its own config. K3s uses the
production media directory and the same camera secret references as Docker.
The camera env vars and config are no longer omitted. The conversion path does
not apply the Compose GPU overlay; CPU operation is the accepted profile. Seed
or refresh the writable production copy with the idempotent platform-extras
playbook:

```sh
ansible-playbook -i config/profiles/colony-k3s/inventory.yaml \
  ansible/playbooks/k3s-platform-extras.yaml \
  -e k3s_platform_extras_acknowledged=true
```

## Main-host rehearsal and cutover

On 2026-12-27 the Colony rehearsal passed host VAAPI encode and both real
camera RTSP substreams through production Docker Frigate. On K3s, CPU decoding
reached 5.1 camera FPS and 40.4 detection FPS with excellent connection
quality. A 12.151-second 3840x2160 HEVC/AAC test recording decoded, and a
recent production-path recording was also probed successfully.

A separate disposable GPU PoC mounted `/dev/dri`, used a writable config and
ran AppArmor-unconfined/privileged: VAAPI initialized and the real camera
reached 5.1 camera FPS and 4.4 detection FPS. Those direct patches are not the
production configuration. A read-only ConfigMap `subPath` prevented Frigate's
config migration and detection; the production K3s profile uses a writable
file instead. GPU/device, MQTT and retention tuning remain deferred.

TODO: Adjust shm-size based on camera count and resolution (calculate: width × height × 1.5 × 20 + 270480 bytes + 40MB)
TODO: Consider integration with Home Assistant for enhanced automation
TODO: Configure motion detection zones to reduce false positives
TODO: Set up recording retention policies in config.yml

## GPU override for Frigate — AMD VAAPI video decode for camera streams

Enable by setting `GPU_COMPOSE_SUFFIX: "amdgpu"` under `defaults.environment`
in `config/profiles/<hostname>/services.yaml`.
Set `GPU_RENDER_GID` and `GPU_VIDEO_GID` to the host's numeric render and video
group IDs under the same `defaults.environment`. Find them with
`getent group render video` on the Docker host. Verify both groups exist; the
example manifest shows where to set them.

Also set hwaccel in config/config.yml:
```yaml
ffmpeg:
  hwaccel_args: preset-vaapi
```

## References

- Home: [Frigate NVR](https://frigate.video)
- Source: [GitHub - blakeblackshear/frigate: NVR with realtime local object detection for IP cameras](https://github.com/blakeblackshear/frigate)
- Docs: [Introduction | Frigate](https://docs.frigate.video/)
- Install: [Installation | Frigate](https://docs.frigate.video/frigate/installation#docker)
- Config reference: https://docs.frigate.video/configuration/
