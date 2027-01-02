Mattermost is a collaboration platform for mission-critical work that accelerates
workflow by integrating people, processes, tools and AI infrastructure on a resilient
and adaptable platform. The official Docker deployment solution provides enterprise-ready
team messaging with extensive customization options.

## References

- Home: [Mattermost | Collaboration Platform for Mission Critical Work](https://mattermost.com)
- Source: [GitHub - mattermost/docker: Install Mattermost server via Docker](https://github.com/mattermost/docker)
- Docs: [Deploy Mattermost using Containers | Mattermost Documentation](https://docs.mattermost.com/deployment-guide/server/deploy-containers.html)

### Additional resources

- Official Documentation: [Mattermost Documentation](https://docs.mattermost.com/)
- Docker Deployment Guide: [Deploy Mattermost using Containers | Mattermost Documentation](https://docs.mattermost.com/deployment-guide/server/deploy-containers.html)
- GitHub Repository: [GitHub - mattermost/docker: Install Mattermost server via Docker](https://github.com/mattermost/docker)
- Community Forum: [Mattermost Discussion Forums - Discussion forums for Mattermost and our open source community](https://forum.mattermost.com/)

## TODO

TODO: Configure S3-compatible storage (MinIO) for file uploads
TODO: Set up GitLab SSO integration (requires mounting PKI chain)
TODO: Configure SMTP settings for email notifications
TODO: Set up Prometheus metrics endpoint for monitoring
TODO: Review and configure Mattermost Calls settings for audio/video

## Deployment Guide

Mattermost is a secure collaboration platform for mission-critical work that provides enterprise-ready team messaging with extensive customization options.

### Prerequisites

Before deploying Mattermost, ensure the following services are running:

1. **PostgreSQL** - Database backend (deployed via `docker/database/postgresql/postgresql.yaml`)
2. **Traefik** - Reverse proxy for HTTPS access

### Database Setup

Mattermost requires its own database within the PostgreSQL instance. Create the database and user before starting Mattermost:

#### Step 1: Access PostgreSQL Container

```bash
docker exec -it postgresql psql -U postgres
```

#### Step 2: Create Mattermost Database and User

```sql
-- Create the Mattermost user
CREATE USER mattermost WITH PASSWORD 'your-secure-password-here';

-- Create the Mattermost database
CREATE DATABASE mattermost WITH OWNER mattermost;

-- Grant privileges
GRANT ALL PRIVILEGES ON DATABASE mattermost TO mattermost;

-- Exit psql
\q
```

### Environment Configuration

Configure the `tools/mattermost` entry in
`config/profiles/<hostname>/services.yaml`:

```yaml
environment:
  MATTERMOST_POSTGRES_USER: "mattermost"
  MATTERMOST_POSTGRES_DB: "mattermost"
secrets:
  MATTERMOST_POSTGRES_PASSWORD:
    file: secrets/mattermost/postgres-password
```

Create the referenced file with mode `0600` and store the same password used
for the PostgreSQL user. Because Compose inserts it directly into a connection
URL, use a password consisting only of URL-unreserved characters
(`A-Z`, `a-z`, `0-9`, `-`, `.`, `_`, `~`). Never commit the credential.

For the K3s trial, labctl instead maps the complete database connection URL
from the `MM_SQLSETTINGS_DATASOURCE` secret to the container environment. Keep
that URL in the profile's private `secrets/mattermost/database-url` file; it
must identify the separately provisioned Kubernetes database and role. Do not
copy the Docker host's credentials. Keep the trial's caller-side connection
omission and configure [destination-owned ingress](../../../tools/labctl/internal/konverter/docs/networking.md#destination-owned-database-ingress)
on PostgreSQL. With the example namespaces the private URL must target
`postgresql.database-postgresql.svc.cluster.local:5432`. Verify DNS, a login
as the application role, and denial from an unrelated workload before use.
Keep the [HTTP readiness probe](../../../config-example/profiles/kubernetes/converter/mattermost.yaml)
alongside the connection omission. Without it the Deployment can report
availability before the server listens. If a port-forward closes on connection
refusal, establish a new tunnel once the server is ready.

### Deployment

Deploy Mattermost using the standard workflow:

```bash
# Deploy the service
task apps:apply

# Or use labctl directly
scripts/labctl service up tools/mattermost
```

### Initial Setup

1. Access Mattermost at: `https://mattermost.${MYDOMAIN}/`
2. Create the first admin account during initial setup
3. Configure team settings and channels as needed

### Configuration

#### File Permissions

Mattermost container runs as UID/GID 2000. If you encounter permission issues:

```bash
sudo chown -R 2000:2000 ${DOCKER_VOLUMES}/mattermost
```

#### Site URL

The site URL is automatically configured via the `MM_SERVICESETTINGS_SITEURL` environment variable to match your domain.

#### SMTP Configuration

To enable email notifications, add the following environment variables to the compose file:

```yaml
environment:
  MM_EMAILSETTINGS_ENABLESMTPAUTH: true
  MM_EMAILSETTINGS_SMTPUSERNAME: your-smtp-username
  MM_EMAILSETTINGS_SMTPPASSWORD: your-smtp-password
  MM_EMAILSETTINGS_SMTPSERVER: smtp.example.com
  MM_EMAILSETTINGS_SMTPPORT: 587
  MM_EMAILSETTINGS_FEEDBACKEMAIL: noreply@example.com
```

#### S3 Storage (MinIO Integration)

To use MinIO for file uploads instead of local storage:

```yaml
environment:
  MM_FILESETTINGS_DRIVERNAME: amazons3
  MM_FILESETTINGS_AMAZONS3ACCESSKEYID: minio-access-key
  MM_FILESETTINGS_AMAZONS3SECRETACCESSKEY: minio-secret-key
  MM_FILESETTINGS_AMAZONS3BUCKET: mattermost
  MM_FILESETTINGS_AMAZONS3ENDPOINT: minio.${MYDOMAIN}
  MM_FILESETTINGS_AMAZONS3SSL: true
```

#### GitLab SSO

To enable GitLab SSO integration, mount the PKI chain and configure OAuth settings:

```yaml
volumes:
  - /path/to/gitlab-pki-chain.pem:/etc/ssl/certs/pki_chain.pem:ro
```

Then configure GitLab OAuth in Mattermost System Console.

### Monitoring

#### Health Check

Check if Mattermost is running:

```bash
docker ps | grep mattermost
```

#### View Logs

```bash
scripts/labctl service logs tools/mattermost
```

#### Prometheus Metrics

Mattermost exposes metrics at `/metrics` endpoint. Add to your Prometheus configuration:

```yaml
- job_name: 'mattermost'
  static_configs:
    - targets: ['mattermost:8067']
```

### Troubleshooting

#### Connection Refused to PostgreSQL

- Ensure PostgreSQL service is running: `docker ps | grep postgresql`
- Check if database exists: `docker exec -it postgresql psql -U postgres -l`
- Verify the stack's manifest settings and referenced private password file.

#### Permission Denied Errors

```bash
sudo chown -R 2000:2000 ${DOCKER_VOLUMES}/mattermost
```

#### Cannot Access via Browser

- Check Traefik logs: `docker logs traefik`
- Verify DNS resolution: `nslookup mattermost.${MYDOMAIN}`
- Check if service is in proxy network: `docker network inspect proxy`

### Upgrading

To upgrade Mattermost:

1. Check release notes: https://docs.mattermost.com/about/mattermost-release-notes.html
2. Update image tag in `docker/tools/mattermost/mattermost.yaml`
3. Pull new image and recreate container:

```bash
scripts/labctl service pull tools/mattermost
scripts/labctl service recreate tools/mattermost
```

## Backup

Mattermost's shared PostgreSQL database is covered by the host-side
`docker/database/postgresql/backup.yaml` export. Restore it with this service's
`/config`, `/data`, plugins and index data from the **paired** B2 application-volume
snapshot. Preserve original config/secrets and database ownership. See the
[backup guide](../../../docs/backup.md) for commands, retention and snapshot selection.

### Recovery

1. Stop the destination Mattermost. Follow
   [shared PostgreSQL recovery](../../database/postgresql/README.md#recovery) for
   its `database-mattermost.dump`, required roles and original DB ownership.
2. Restore `${DOCKER_VOLUMES}/mattermost/{config,data,plugins,client-plugins,bleve-indexes}`
   from the paired application snapshot and recover original config/secrets,
   database credentials and expected directory ownership.
3. Start PostgreSQL before the matching Mattermost image; check
   `/api/v4/system/ping` before switching clients. Keep outbound notifications and
   production integrations disconnected on an isolated recovery.

DB and uploaded files are not an atomic capture; verify attachment references
and plugin state as part of recovery.

### Post-restore check

Check the local system ping, sign in, open a known channel/message and download
one existing attachment. Restore the original config/secrets and paired uploads
with the database before evaluating missing data.

For an isolated Kubernetes rehearsal, use the following checks:

1. With outbound integrations, jobs and notifications disabled, create a
   synthetic account, post in a test channel and attach a small known file.
   Record the post and file IDs and file digest privately.
2. Stop only the rehearsal stack with labctl. Confirm its Pod is gone and
   there are no remaining database sessions before capturing a custom-format
   dump and the five paired directories above. Verify both archive checksums.
3. Restore into a **different empty database** owned by the application
   role and a **different empty directory** preserving numeric ownership.
   Prepare writable logs separately. Point the private connection URL and
   volume root at the restored copy, then use labctl to start the same image.
4. Confirm the new database has the application sessions, the old one has
   none and the Pod mounts the restored paths. Sign in again and fetch the
   original post and attachment by ID. Compare contents without creating
   replacement objects. Test the browser/WebSocket path separately; a
   direct API check does not exercise ingress.
