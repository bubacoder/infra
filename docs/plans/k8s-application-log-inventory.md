# Kubernetes application logging inventory

## Scope and evidence

Inventory of **69 tracked Compose stacks and 87 distinct stack/service pairs**.
Base files follow `docker/<stack>/<basename>.yaml`. Three service declarations
are repeated in hardware overlays; those are not additional services. The
Immich hardware overlay also changes non-service configuration.

All paths in the table are relative to `docker/`. Service keys are the original
Compose keys, not `container_name`, generated resource names or namespaces.
Each service is listed exactly once. The inventory includes dependencies,
initialization services and platform services, not just user-facing containers.
Classification totals: **50 U, 21 F, 8 H and 8 P**. The 21 file candidates
include Homepage/WebDAV and exclude the separately owned Traefik file sink.

This is a source/configuration inventory, **not a certification that 87 services
are deployed, convertible or completely logged**:

- Inspected tracked base/overlay declarations, backup exclusions, selected public
  logging configs, Konverter's current logging/override behavior and live k3s
  Deployment/mount metadata.
- Did not load host `.env`, render secret-bearing Compose models, inspect private
  app settings or change logging. Initial discovery avoided raw application logs;
  a subsequently authorized bounded log inspection is documented below.
- Backup exclusions are hints scoped to the backup source. Container paths below
  are translated using the declared mount, not copied blindly from `backup.yaml`.
- Runtime image defaults, internal subprocesses and private configuration can add
  streams not discoverable from these sources.
- Discovery is limited to tracked sources; local/private stacks are not published
  here. Stack availability and actual selected overlays need migration-time review.

### Reading the inventory

| Code | Meaning | Default next action |
| --- | --- | --- |
| U | Console/file behavior unverified; no explicit file clue identified here | Keep automatic console collection; validate the exact image when migrating |
| F | A file sink, log mount or backup log hint exists | Compare with console and decide whether an exception adds unique events |
| H | Initialization or supporting housekeeping service | Preserve diagnostic console output; review lifecycle, not blanket sidecar injection |
| P | Platform/monitoring ownership needs a separate decision | Do not migrate or instrument the Docker implementation blindly |

`U` does not mean console-only or no logs. `F` does not mean file-only.
`H` is a source-role classification, not proof Konverter already folds it into
an init container. No application has been marked fully covered.

## Per-service inventory

### AI

| Stack | Service | Code | Evidence / review |
| --- | --- | --- | --- |
| ai/litellm | litellm | U | Review proxy/request and prompt privacy; no confirmed file sink |
| ai/ollama | ollama | U | Hardware overlay shares service identity; inference logging needs review |
| ai/open-webui | open-webui | U | Private conversations/authentication; no confirmed file sink |
| ai/qdrant | qdrant | U | `QDRANT__LOG_LEVEL` controls level, not proof of destination |
| ai/sillytavern | initContainer | H | Initialization diagnostics; do not confuse user chat data with logs |
| ai/sillytavern | sillytavern | U | Chat/transcript privacy; no confirmed diagnostic file sink |

### Arr

| Stack | Service | Code | Evidence / review |
| --- | --- | --- | --- |
| arr/bazarr | bazarr | U | No backup log hint found; investigate image logging under configuration storage |
| arr/flaresolverr | flaresolverr | U | `LOG_LEVEL`/`LOG_HTML` declared; review payload logging and avoid HTML capture |
| arr/jellyseerr | jellyseerr | F | Backup hint maps to `/app/config/logs`; `LOG_LEVEL` also declared |
| arr/prowlarr | prowlarr | F | Backup hint maps to `/config/logs`; compare file/debug streams with console |
| arr/radarr | radarr | F | Backup hint maps to `/config/logs`; media names and paths are sensitive |
| arr/sonarr | sonarr | F | Backup hint maps to `/config/logs`; compare console before file relay |

### Automation

| Stack | Service | Code | Evidence / review |
| --- | --- | --- | --- |
| automation/esphome-device-builder | esphome-device-builder | U | Device/build output may contain configuration and identifiers |
| automation/homeassistant | homeassistant | F | `/config/home-assistant.log*` backup hint; console duplication/privacy review |
| automation/mosquitto | mosquitto | F | Public config explicitly writes `/mosquitto/log/mosquitto.log`; console-first pilot |
| automation/n8n | n8n-postgres-init | H | Initialization output; do not expose credentials in diagnostics |
| automation/n8n | n8n-postgres | U | Review database logger; sibling app's event-log exclusion does not apply |
| automation/n8n | initContainer | H | Application storage initialization diagnostics |
| automation/n8n | n8n | F | `/home/node/.n8n/n8nEventLog*.log` hint; distinguish specialized events from ordinary diagnostics |

### Core

| Stack | Service | Code | Evidence / review |
| --- | --- | --- | --- |
| core/adguardhome | adguardhome | U | Review DNS query-log persistence/privacy separately from server diagnostics |
| core/adguardhome-sync | adguardhome-sync | U | Sync/API settings do not prove a log destination |
| core/authentik | postgresql | U | Review database console/file settings; no inference from DB backup exclusions |
| core/authentik | server | U | Access/authentication events; review privacy and console format |
| core/authentik | worker | U | Distinct worker diagnostics, not interchangeable with server logs |
| core/crowdsec | crowdsec | P | Native LAPI already managed separately; Docker acquisition mounts are inputs, not its output logs |
| core/homepage | homepage | F | Dedicated `/app/logs` mount and public `logpath` setting, not found through backup hints |
| core/docker-socket-proxy | docker-socket-proxy | P | Docker API proxy shared by Homepage and CrowdSec; review its role separately for Kubernetes |
| core/kopia | kopia-b2 | F | `/app/logs` mount/backup hint; backup paths sensitive; settle future backup architecture first |
| core/traefik | traefik | P | Docker general/access file sinks under `/logs`; native ingress logging is separately managed |
| core/traefik | logrotate | H | Rotates Docker Traefik files; not a log source/collector or automatic k3s dependency |

### Databases

| Stack | Service | Code | Evidence / review |
| --- | --- | --- | --- |
| database/adminer | adminer | U | Review image/web-server access and error logging |
| database/couchdb | couchdb | U | Source does not establish sink; review database logging config |
| database/mongodb | mongodb-init | H | Initialization diagnostics; no database-directory tailing |
| database/mongodb | mongodb | U | Verify startup/runtime logger destination and verbosity |
| database/mssql-server | mssql-server-init | H | Initialization diagnostics and credential exposure |
| database/mssql-server | mssql-server | U | Inspect exact image's error-log behavior; no confirmed source path in this inventory |
| database/postgresql | postgresql-init | H | Initialization output; do not ship logical backup artifacts as logs |
| database/postgresql | postgresql | U | Review `logging_collector`/destination at migration; `pg_logical` is not a log directory |

### Development

| Stack | Service | Code | Evidence / review |
| --- | --- | --- | --- |
| dev/code-server | code-server | F | Backup hint maps to `/config/data/logs`; editor/extensions may expose workspace data |
| dev/dev-sites | dev-sites | U | Review hosted web-server access/error sinks and site content privacy |
| dev/gitea | gitea | F | `/data/gitea/log` hint; action artifacts/temp data are not blanket logging sources |
| dev/gitea-act-runner | act-runner | U | Distinguish runner diagnostics from potentially sensitive job output |
| dev/httpbin | httpbin | U | Request/response payload privacy; validate image server logging |
| dev/jupyter-notebook | jupyter-notebook | U | Authentication URLs/tokens and notebook output need explicit review |

### Infrastructure

| Stack | Service | Code | Evidence / review |
| --- | --- | --- | --- |
| infra/ddclient | ddclient | U | Provider response/account privacy; no confirmed file sink |
| infra/unifi-network-application | unifi-network-application | F | Backup hint maps to `/config/logs`; review controller/subprocess streams |

### Media

| Stack | Service | Code | Evidence / review |
| --- | --- | --- | --- |
| media/audio/navidrome | navidrome | U | `ND_LOGLEVEL=info`; recent k3s console ingestion observed; completeness unverified |
| media/ebook/calibre | calibre | U | GUI/web-server/internal task streams need inspection; no log-specific backup hint |
| media/ebook/calibre-web-automated | calibre-web-automated | F | `/config/log_archive` and `/config/epub-fixer.log*`; archives are not automatic backfill |
| media/ebook/kiwix-serve | kiwix-serve | U | Requests succeed; request logging not demonstrated; upstream verbose mode is debug, not an automatic recommendation |
| media/photo/immich | immich-server | U | Review server/background-worker and private media metadata exposure |
| media/photo/immich | immich-machine-learning | U | Distinct ML process diagnostics; hardware overlay does not add a service |
| media/photo/immich | redis | U | Verify cache console/config logging independently |
| media/photo/immich | database | U | Verify PostgreSQL image logging independently of Immich services |
| media/video/jellyfin | jellyfin | F | Console ingestion and `/config/log` confirmed; no FFmpeg files in bounded live check; additional coverage unproven |
| media/video/metube | metube | U | Download job output/URLs may be sensitive; verify console and retained job data separately |

### Monitoring

| Stack | Service | Code | Evidence / review |
| --- | --- | --- | --- |
| monitoring/grafana | grafana | P | Native Grafana exists; migrate assets, not another converted monitoring workload |
| monitoring/node-exporter | node-exporter | P | Native DaemonSet exists; retain Docker-host coverage until separately replaced |
| monitoring/prometheus | prometheus | P | Native Prometheus exists; converted k3s instance retired |
| monitoring/prometheus | node-exporter | P | Duplicate role with standalone source; do not blindly deploy both |
| monitoring/prometheus | cadvisor | P | Native kubelet/cAdvisor scraping replaces converted k3s workload |
| monitoring/scrutiny | scrutiny-influxdb | U | Database diagnostics; distinguish metrics database data from logs |
| monitoring/scrutiny | scrutiny-web | U | Inspect web/API logging; no confirmed file sink |
| monitoring/scrutiny-collector | scrutiny-collector | U | Disk/host access and output need their own migration review |
| monitoring/uptime-kuma | uptime-kuma | U | Check service logs independently of monitoring history database |

### Security

These stack paths would normally derive `security-*` namespaces, excluded by the
current collector policy. Kubernetes migration does not make their logs opt-in.

| Stack | Service | Code | Evidence / review |
| --- | --- | --- | --- |
| security/cloudflared | cloudflared | U | Tunnel/authentication privacy; explicit namespace collection decision needed |
| security/endlessh | endlessh | F | `-log_dir=/config/logs/endlessh/` plus `-alsologtostderr`; duplicate risk and namespace exclusion |
| security/frigate | frigate | U | Review subprocess/FFmpeg streams; hardware overlay repeats the same service |
| security/wg-easy | wg-easy | U | VPN/user/IP identifiers; explicit namespace collection decision needed |

### Storage

| Stack | Service | Code | Evidence / review |
| --- | --- | --- | --- |
| storage/bees | initContainer | H | Initialization diagnostics and privileged/host behavior need migration review |
| storage/bees | beesd | U | `--verbose` declared; actual destination/host integration unverified |
| storage/qbittorrent | qbittorrent | F | `/config/qBittorrent/logs` hint; transfer names, IPs and paths are sensitive |
| storage/samba | samba | U | `SAMBA_LOG_LEVEL` is not a destination; inspect Samba process sinks |
| storage/syncthing | syncthing | U | Review daemon diagnostics and device/file privacy |
| storage/webdav | webdav | F | `/var/log/nginx` mount; global nginx backup exclusion corroborates candidate |

### Tools

| Stack | Service | Code | Evidence / review |
| --- | --- | --- | --- |
| tools/cyberchef | cyberchef | U | Synthetic request marker reached Loki; nginx access/error paths link to stdout/stderr |
| tools/guacamole | guacamole | U | Inspect bundled processes, authentication and session diagnostics |
| tools/homelab-docs | homelab-docs | U | Inspect static web-server access/error destinations |
| tools/kasm | kasm | F | `/opt/kasm/*/log` hint; select component files, not a broad recursive tail |
| tools/mattermost | mattermost | F | `/mattermost/logs` dedicated mount/backup hint; console and auth/privacy review |
| tools/obsidian | obsidian | U | Desktop/web-proxy logs and workspace privacy; no confirmed file sink |
| tools/openspeedtest | openspeedtest | U | nginx log links target console, but access logging is off and a scoped error sink uses `/dev/null` |
| tools/scanservjs | scanservjs | U | Review web/process output and document/file-name privacy |
| tools/searxng | searxng-redis | U | `--loglevel` declared; review independently of search service |
| tools/searxng | searxng | U | Docker logging options are not application destinations; search query privacy |
| tools/stirling-pdf | stirling-pdf | F | `/logs/` mount/backup hint; document processing diagnostics and console overlap |
| tools/vaultwarden | server | F | Explicit `LOG_FILE=/data/vaultwarden.log`, warning level and extended logging; credentials/auth/privacy review |

## Current Kubernetes coverage

Observed converted Deployments are Navidrome, Jellyfin, Kiwix, CyberChef and
OpenSpeedTest. CyberChef and OpenSpeedTest also have older namespace deployments.
These are seven Deployments for five logical services, not seven different
applications. Do not confuse multiple running copies with file/console
duplication inside a single application.

The default automatic namespace policy covers these application namespaces.
A count-only Loki query over the preceding 24 hours returned records for:

- `media-audio-navidrome`: 5.
- `tools-cyberchef`: 452.
- `observability-smoke`: 532 synthetic records.

This is a point observation during inventory, not a continuous guarantee.
No rows were returned for the other application namespaces in that interval.
That means **no ingestion observed**, not proven collector failure or absence of
logs. The first-read policy skips previously existing content; quiet applications
need controlled actions. Jellyfin's live `/config/log` directory contained three
`.log` files, approximately 92 KB; their content/uniqueness was not inspected.

Native observability, CrowdSec and ingress are platform-owned separately.
Their collection/exclusions should not be changed by application exception files.

### Bounded runtime acceptance

The initial runtime follow-up used unauthenticated GET requests to the root and
a unique nonexistent path on each current application route, with a synthetic
User-Agent. No scans, media playback, database changes, authentication attempts,
debug configuration or private log queries were used.

| Application | HTTP evidence | Logging evidence | Decision |
| --- | --- | --- | --- |
| Navidrome | Both requests redirected, HTTP 302 | Existing console events in Loki; no synthetic marker observed | Keep console baseline; ordinary requests need not be logged at info |
| Jellyfin | Root 302, synthetic path 404 | Recent console events in Loki; marker not observed; three server `.log` files, no `FFmpeg*.log` | Do not duplicate server files; unique transcode diagnostics still need review |
| Kiwix | Root 200, synthetic path 302 | No recent ingestion demonstrated by these requests | Do not enable debug merely to make the check green |
| CyberChef | Root 200, synthetic path 404 | Marker found by count-only Loki query; inspected nginx sink directives and console symlinks | Console request path verified; error and restart behavior still separate checks |
| OpenSpeedTest | Root 200; first missing-path transport failed, one bounded repeat returned 404 | No marker observed; nginx access logging explicitly off; scoped error logging to `/dev/null` | Missing request logs are a source-policy issue, not proof of collector failure |

The requests were not uniformly log-producing events. They cannot prove that a
missing Loki record is a pipeline failure. Only CyberChef's marker correlation
demonstrated this particular end-to-end request path. Other applications'
existing events establish ingestion, not complete request/error coverage.

Only nginx `access_log`/`error_log` directives and symlink targets were inspected
inside the two web containers; no application log contents were printed. Both
have `/var/log/nginx/access.log -> /dev/stdout` and
`/var/log/nginx/error.log -> /dev/stderr`. A symlink does not help a source that
explicitly disables logging. Global startup notices can still use console even
where a server/location error sink is disabled.

The Kiwix 3.8.2 upstream CLI source describes `--verbose` as debug output to
stdout, and startup diagnostics already use console. It is not evidence of an
uncollected file destination. Production verbosity was not changed.

### Mosquitto console-first pilot

An isolated exact-image test compared the repository's current public
`mosquitto.conf` against a temporary copy changing only:

```text
log_dest file /mosquitto/log/mosquitto.log
```

to:

```text
log_dest stdout
```

Both tests used the declared pinned 2.0.22 image, the same log levels, in-container
loopback clients, no Docker network connectivity or published ports, non-root
execution, dropped capabilities, a read-only root filesystem and disposable
tmpfs data/log directories. No production broker or data was accessed.

- File baseline: synthetic client events appeared in the synthetic file but not
  console output.
- Console variant: client connect/disconnect events appeared in console and no
  Mosquitto log file was created.
- Cleanup verified test-owner labels and removed only the exact test containers.
- The first harness run incorrectly used an unsupported publisher timeout flag;
  its diagnostic identified the test error. Corrected checks passed both cases.

Reproduce after pulling the exact pinned image:

```bash
RUN_APPLICATION_LOGGING_RUNTIME_TESTS=1 \
  python3 -m unittest tests.observability.test_application_logging_runtime
```

The test refuses an image mismatch with the tracked Compose definition. Its
broker configuration is temporary. An additional case uses an equivalent
embedded `x-konverter.applicationLogging` policy and an explicit built Konverter binary to exercise the generated
ConfigMap contents with the pinned image:

```bash
RUN_APPLICATION_LOGGING_RUNTIME_TESTS=1 \
KONVERTER_BIN=/absolute/path/to/konverter/bin/konverter \
  python3 -m unittest tests.observability.test_application_logging_runtime
```

All three exact-image cases passed with the built converter. Conversion of the
original public Compose stack with explicit synthetic environment values also
produced identical repeated renders and left its config file unchanged.
This does not prove Kubernetes routing, broker authentication, persistence or
Loki ingestion for Mosquitto; it is not a broker deployment. The Docker
configuration remains unchanged.

### Authorized console/file inspection

With explicit operator permission, bounded console samples were inspected from
the five active path-derived application Deployments. Jellyfin's current server
log was sampled separately. No log contents, media paths, user identities or
telemetry identifiers are copied into this inventory.

| Application | Observed output | Coverage consequence |
| --- | --- | --- |
| Jellyfin | Timestamped server diagnostics plus unstructured media subprocess warnings/errors | Both event families already use console; no broad file relay justified |
| Navidrome | Logfmt startup/scanner diagnostics, warnings and informational events | Console baseline is appropriate; optional logfmt extraction is separate work |
| Kiwix | Startup command/library listing and server-ready messages | Console exists but is quiet under tested normal requests; pre-collector startup is not historical Loki coverage |
| CyberChef | nginx access records, including regular local health requests | Access logging works; quantify probe noise before any filtering |
| OpenSpeedTest | nginx startup notices and a cron PID permission warning | Console works for startup; access suppression is an application setting, not a missing file mount |

The OpenSpeedTest warning is an observed application/runtime issue, not diagnosed
or repaired here. It does not by itself establish a failed web service.
Navidrome console output also includes telemetry/status details; any future
privacy policy must consider these alongside ordinary server diagnostics.

For Jellyfin, a 60-line current-file sample was compared with a bounded 160-line
console sample. Of the file lines, 56 parsed as timestamped server events; all
56 matched console events by time-of-day, level, thread and message after
ignoring rendered quotation marks. The remaining four continuation lines were
not independently correlated. This proves overlap for this sample, not equality
of all historical logs or all possible event types.

A later bounded review of Homepage sampled the last 200 nonempty lines of
`/app/logs/logs/homepage.log` and up to 1,000 current console lines. Of the file
lines, 150 matched console text exactly; 50 did not, including after a
level-prefix comparison. The unmatched lines were classified as errors and
dated December 5, 6 and 8, 2026. This is not proof of unique events: retention,
formatting and sample boundaries may differ. The file's last modification was
December 8. The mounted `homepage-logs` PVC is dedicated to `/app/logs`, but
the file is in its application-created `logs` subdirectory. The current relay
accepts only exact filenames at the root of a selected whole-volume mount, so
this stream is not currently selectable.

The other active Deployments with log-named PVC mounts were Mosquitto and
Stirling PDF. Mosquitto's mounted log directory was empty. In Stirling PDF's
current 17-line `info.log` sample, all 17 lines had their last 40 characters
present in the bounded console sample; this is overlap evidence, not proof of
equality. Its `invalid-auths.log` was empty. Neither observation establishes a
useful file-only stream. No application log contents are reproduced here.

An approved temporary Stirling PDF relay delivered 31 structured file events
to Loki, each matching the sampled current file; 17 also matched a console
suffix. The relay was disabled after the test, retaining its receipt-owned
ConfigMap. The sample demonstrates the transport, not unique coverage.

An isolated test of WebDAV's pinned image used synthetic credentials and
disposable storage. It returned 401 without authentication, accepted a
synthetic PUT, returned the written bytes, and recorded a synthetic request
in `access.log` but not its sampled stdout. This supports the file-only access
stream decision, but does not prove complete coverage.

WebDAV is deployed in `storage-webdav` with a dedicated log claim and an
explicit access-file relay. A controlled unauthenticated request reached Loki
with the relay container identity; a separate authenticated synthetic file
write, read and conditional delete succeeded. The access stream may contain
client and request details and is subject to the existing Loki retention policy.
The deployment uses fresh local-path data, not the Docker-host data or infra
repository mount.

Count-only Loki queries also found a server scan-completion event and six
subprocess codec-diagnostic records, plus a Navidrome scan-completion event in
the preceding day. This extends observed coverage beyond web requests without
assuming every workload should emit access logs.

Jellyfin console samples contained invalid UTF-8 bytes in subprocess text; a
strict UTF-8 comparison initially failed and was repeated with explicit
replacement decoding. This does not verify Fluent Bit's handling of every
malformed byte sequence. Include invalid encoding, multiline continuation,
JSON escaping and long-line fallback in synthetic collector acceptance.

These findings change the first-exception priority:

- Keep the five deployed applications on the existing console path; no new file
  helper is currently justified by unique missing events.
- Do not tail Jellyfin's server file in addition to console. An FFmpeg-specific
  file exception remains conditional on a unique stream being demonstrated.
- Do not enable Kiwix debug logging just to generate routine events.
- Treat OpenSpeedTest access logging and CyberChef probe filtering as explicit
  source-policy decisions, not automatic conversion behavior.
- Continue with Mosquitto as a future console-configuration exception, and
  validate any generic file helper only against disposable synthetic streams
  until a real additional file-only source is established.

### Updated first-exception priorities

1. Do not introduce a Jellyfin file collector just because files exist. There
   were no FFmpeg files to validate. Review logging sink settings privately and
   use an operator-approved playback/transcode later if those diagnostics matter.
2. Treat OpenSpeedTest's access/error policy as an explicit choice: retain quiet
   defaults or enable bounded console logging in a Kubernetes-only configuration.
   Do not attach a file relay to disabled sinks.
3. Use Mosquitto as the first confirmed console-configuration exception during
   migration, preserving the Docker config. The adapter/config-snapshot mechanism
   is implemented and tested offline and with the pinned image; actual Kubernetes
   broker migration and end-to-end collection remain separate acceptance.
4. Prototype file relay identity, state and rotation with synthetic data before
   selecting a real file-only production stream.

## Priorities

1. Validate events from all five currently deployed applications. Start with the
   three namespaces without observed production records, without enabling debug
   logging or reading private bulk content by default.
2. Compare Jellyfin server console/file streams and identify any unique FFmpeg
   diagnostics before designing its exception.
3. Prove a Kubernetes-only Mosquitto console configuration with the exact image.
4. Prototype a synthetic file relay only after source scope, state storage and
   lifecycle design are approved.
5. Review WebDAV/Homepage as explicit mount-based candidates that backups missed.
6. Review sensitive/authentication and security-namespace applications individually
   as they migrate. No blanket namespace exclusion removal.

## Exception ownership and initial implementation

Use service-local `x-konverter.applicationLogging` for reviewed exceptions.
The profile must explicitly enable embedded application logging. Console
collection remains the default; missing configuration means unreviewed/default
coverage, not a promise of console-only or complete coverage.

The Mosquitto console adapter in its
[Compose service](../../docker/automation/mosquitto/mosquitto.yaml) rewrites one existing snapshotted
`log_dest file` directive to stdout, not a second maintained copy of the broker
configuration. Docker inputs are unchanged. Includes, multiple sinks, unknown
services/adapters and shared config aliases fail closed.

File relays require explicit dedicated mounts and root opt-in; arbitrary
substitutions remain unsupported. Embedded policies cannot override namespace
exclusions or select a Loki destination. UniFi's embedded policy is a draft:
its dedicated mount is not implemented and enabling it fails closed.

### Future file-collection shape, not a supported configuration

```yaml
version: 1
services:
  jellyfin:
    files:
      ffmpeg:
        enabled: false
        path: /config/log/FFmpeg*.log
        format: text
        initialRead: new-events
```

The path pattern is illustrative and unverified. It is **not** a proposal to
tail every Jellyfin file or deploy a collector with these four settings alone.
Enablement still requires reviewed mounts/permissions, state/queue storage,
rotation/lifecycle and identity/time integration. Keep operational coverage
evidence in this inventory/acceptance reports, not in fields that silently
authorize runtime changes.

## Rechecking the inventory

Enumerate tracked base Compose files matching the directory basename and confirm
all tracked overlays contain only already counted service identities. Parse
structure without interpolation or `.env` loading. Inventory unique pairs of
stack-relative directory and Compose service key. Compare the pairs with table
rows; do not equate arbitrary `services` mappings in other YAML with Compose.
Cross-check backup hints, explicit log destinations and log-directory mounts.
Exclude read-only acquisition mounts from output-log candidates.

This review does not require starting Docker services, mounting their volumes,
exporting container environments or tailing private logs. Runtime acceptance
and authoritative image-specific logging settings remain migration tasks.

See the [collection design and rollout plan](k8s-application-log-coverage.md)
for storage/security constraints, relay identity/timestamps and acceptance tests.
