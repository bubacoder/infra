# Kubernetes-native observability

**Status (2026-12-09):** The native monitoring/logging stack is installed.
Application-namespace stdout/stderr collection is enabled with system and
configured namespace exclusions; synthetic acceptance passed. Source completeness
and privacy review, full outage/rotation/retention acceptance, and monitoring
cutover remain incomplete.

Use the [observability role guide](../../ansible/roles/k3s_observability/README.md)
for current settings, commands, safety boundaries, recovery, and known
limitations. This page summarizes the design and remaining acceptance work; it
is not a deployment procedure.

## Current design

- Ansible owns an additive, dependency-free native chart for Prometheus, Grafana,
  Loki, Fluent Bit, node-exporter, and a read-only query proxy.
- Loki is single-process with persistent local storage and bounded retention.
  The stack is not HA and does not provide external backup or cross-node storage
  migration.
- The running collector uses application-namespace mode with explicit system
  and configured exclusions. The tracked public example remains limited to the
  disposable smoke namespace.
- Collection defaults to workload stdout/stderr. File-only sources, application
  privacy, duplicate streams, and source-specific completeness require separate
  review; backup exclusions are clues, not collector configuration.
- The query path is read-only. The administrative cluster credential is not an
  agent credential. Logs remain sensitive and untrusted input.

Docker monitoring remains available during the migration. The old converted
Kubernetes Prometheus deployment was retired; Docker monitoring has not been
cut over or removed. No route cutover or historical metric migration is implied.

## Remaining acceptance

Before claiming complete application coverage or retiring existing monitoring:

- Review source privacy and the file-only application inventory. Keep
  application storage out of the node collector unless a reviewed exception
  requires it.
- Test plain text, JSON, malformed/long/multiline records, timestamps, rotation,
  collector/backend restart, bounded queues, and outage/overflow behavior.
- Verify actual retention deletion and restore behavior; configured retention
  alone is not evidence that data was reclaimed or can be recovered.
- Measure representative resource use and disk growth; configure actionable
  alert delivery.
- Complete Grafana access/SSO and route acceptance, preserve required dashboards
  and external scrape targets, then obtain separate cutover approval.
- Recheck multi-node behavior if the cluster topology changes. Local storage is
  node-bound and the stack is not highly available.

Centralized logs do not enable CrowdSec application detection, Docker log
collection, historical backfill, or automatic remediation. Those require
separate designs and authorization.

## References

- [Operational role guide](../../ansible/roles/k3s_observability/README.md)
- [Application logging inventory](k8s-application-log-inventory.md)
- [Application log coverage design](k8s-application-log-coverage.md)
- [Detailed design and implementation record](k8s-centralized-logging-implementation-record.md)
