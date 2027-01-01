# WebDAV

Nginx WebDAV provides authenticated file access to the configured data tree.

## Kubernetes storage and logging

Conversion exposed two independent storage requirements:

- The application data bind is outside the profile's automatic claim roots.
  Keep the existing data as an explicit hostPath:

  ```yaml
  storage:
    hostPaths: [/mnt/st-ironwolf-10t/service/webdav]
  ```

- The file-log relay only accepts a dedicated PVC. The log bind
  `/labctl-webdav/volumes/webdav/log` is therefore mapped to the `webdav-logs`
  claim, with `webdav-logs: 1Gi` in `claimSizes`.

The private Kubernetes converter file is
`config/profiles/k3s/converter/webdav.yaml`. The source `applicationLogging`
declaration remains unchanged. If the data path changes, update `hostPaths`
and remove stale `bindClaims`/`claimSizes` entries; the converter rejects
unused mappings. Preserve the data and log directories before activation;
conversion does not copy them.

A disposable deployment ran the WebDAV container and Fluent Bit relay (2/2)
and returned HTTP 401 without credentials. Verify authenticated read, write,
delete and log delivery with the private credentials before cutover.
