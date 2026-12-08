Grafana open source software enables you to query, visualize, alert on, and explore your metrics, logs, and traces wherever they are stored.
Grafana OSS provides you with tools to turn your time-series database (TSDB) data into insightful graphs and visualizations.
The Grafana OSS plugin framework also enables you to connect other data sources like NoSQL/SQL databases, ticketing tools like Jira or ServiceNow, and CI/CD tooling like GitLab.
([source](https://grafana.com/docs/grafana/latest/introduction/))

Default admin user credentials: `admin` / `admin`

Recommended dashboards to import:
- [Node Exporter Full | Grafana Labs](https://grafana.com/grafana/dashboards/1860-node-exporter-full/)
- [Cadvisor exporter | Grafana Labs](https://grafana.com/grafana/dashboards/14282-cadvisor-exporter/)

## References

- Home: [Grafana Dashboards & Visualization | Grafana Cloud | Grafana Labs](https://grafana.com/grafana/)
- Image: [grafana/grafana-oss - Docker Image](https://hub.docker.com/r/grafana/grafana-oss)
- Getting Started: [Get started with Grafana Open Source | Grafana documentation](https://grafana.com/docs/grafana/latest/fundamentals/getting-started/)
- New in v12: [What's new in Grafana v12.0 | Grafana documentation](https://grafana.com/docs/grafana/latest/whatsnew/whats-new-in-v12-0/)

# Authentik OIDC

Grafana uses native OIDC for Authentik's `monitoring` group. Keep a local
Grafana administrator enabled for recovery. API tokens and service accounts are
independent of browser SSO.

## Setup

Create the ignored client-secret file:

```text
config/profiles/<host>/secrets/grafana/authentik-client-secret
```

Set its mode to `0600`. Declare both values under `secrets` in the Grafana stack
entry in `config/profiles/<host>/services.yaml`:

```yaml
secrets:
  GRAFANA_AUTHENTIK_CLIENT_ID:
    file: secrets/grafana/GRAFANA_AUTHENTIK_CLIENT_ID
  GRAFANA_AUTHENTIK_CLIENT_SECRET_PATH:
    path: secrets/grafana/authentik-client-secret
    composeSecret: grafana-authentik-client-secret
```

The profile-relative path is resolved for Compose to mount the client secret.
Create the Authentik resources and recreate Grafana, replacing
`HOST` with the selected host profile (`localhost` for the local symlink):
Run the recreate command on the intended Docker host and verify its hostname
profile corresponds to `HOST`; the command uses the local Docker target.

```bash
scripts/authentik-apps.py --host HOST --application grafana --apply
scripts/labctl service recreate monitoring/grafana
```

The Compose configuration supplies the issuer endpoints, PKCE, refresh-token
scope, and sign-out endpoint. Keep the registered callback URI exact:
`https://grafana.<domain>/login/generic_oauth`.

## Verify

Confirm a `monitoring` member can sign in, a non-member is denied, and the
retained local administrator can still sign in. Access changes are re-evaluated
when Grafana refreshes its Authentik token.
