# Backup server

`backup-server` is a long-running Go service with an embedded, server-rendered dashboard. It checks named database endpoints and backup storages in the background. Open a storage to browse previous backups, download an archive to your computer, or restore it to an eligible configured database. Schedules are optional; backups written by other `*-archive` processes, including Kubernetes CronJobs, appear in the same catalog when they use the configured prefix.

## Run locally

Build with `make build`. Keep the companion `*-archive` and `*-unarchive` binaries next to `dist/backup-server` or on `PATH`. PostgreSQL requires `psql` for endpoint checks and compatible `pg_dump` and `pg_restore` clients for backup and restore. The database-tools image includes all of these tools.

For a catalog-only dashboard, create `backup-server.yaml`:

```yaml
storages:
  postgres-local:
    databaseType: postgres
    settings:
      local-path: ./backups
```

Run these commands after setting `BACKUPSERVER__ADMIN_PASSWORD` in your shell:

```sh
mkdir -p backups
./dist/backup-server --config backup-server.yaml
```

Open <http://127.0.0.1:8080> and sign in as `admin` or set `BACKUPSERVER__ADMIN_USERNAME` to change the username. The dashboard, restore form, and downloads use HTTP Basic authentication. For remote access, use an HTTPS ingress or a loopback port-forward.

## Configure storages, databases, and schedules

See [`examples/backup-server.yaml`](../examples/backup-server.yaml) for a configuration with multiple endpoints and storage types. Names in the `storages`, `databases`, and `schedules` maps are IDs used by the dashboard. In database `uri` and storage `settings` values, `${ENV_VAR}` is expanded from the server's environment; references must be set and nonempty. Config changes take effect on restart.

- **Storages:** Set `databaseType` to `postgres` or `mongodb`. Under `settings`, use the [storage flags](../flags.md) by name without the leading `--`. Each named storage configures one backend: `local-path` for a local directory, `aws-bucket` with S3 credentials, `az-container-name` with an Azure account and key, or `gcp-bucket` with GCS credentials or Application Default Credentials. Custom endpoints use `aws-endpoint`, `az-endpoint`, or `gcp-endpoint` as in the CLI. Configure more than one entry to monitor multiple buckets, containers, directories, or prefixes, including multiple entries for the same provider.
- **Backup scope:** `backup-prefix` defaults to `postgres-archive/` or `mongo-archive/`. Use a distinct prefix per backup source sharing a backend. The list shows managed objects under that prefix, newest by storage modification time. Older unscoped archives can still be restored with the CLI's `--object-name`. Local paths are resolved relative to the server's working directory.
- **Databases:** Set `type` and `uri`. Put the PostgreSQL database in the URI path. For MongoDB, set `database` or supply it in the URI path. Set `allowRestore: true` only on named targets that should accept restores. PostgreSQL restores require an existing target database. For MongoDB restores, set the storage's `sourceDatabase` to the database directory in the archive; it can differ from the target's database.
- **Schedules:** Each entry names a source `database` and a `storage` of the same database type. Set a five-field `cron` expression and optionally an IANA `timeZone` (default `UTC`) or `expiryDays` (default `0`, no retention deletion). A MongoDB schedule requires the storage's `sourceDatabase` to match the source endpoint's database. The server skips a scheduled run when another backup or restore is using that named database or storage. It does not backfill schedules missed while stopped.
- **Server:** `listenAddress` defaults to `127.0.0.1:8080`; `--listen` can override it. `checkInterval`, `checkTimeout`, and `operationTimeout` default to `30s`, `10s`, and `2h`, respectively. The operation timeout covers full backup jobs, restore jobs, and browser downloads.

Failed storage checks preserve the last successful list and show when it was fetched. A database check verifies connectivity; it does not test backup or restore permissions. Review the job status on the dashboard after starting a restore. Restores use the existing CLI workflows and can leave partial changes if they fail. Recent job results are kept in memory, while backup history is read from storage. To diagnose a failed job in detail, run the equivalent archive or restore CLI with the same configuration.

## Scheduled-backup notifications

Define reusable channels in the top-level `notifications` map, then opt each schedule into zero or more channels by name. Omitting a schedule's `notifications` list or setting it to `[]` disables notifications for that schedule. A channel can be shared by any number of schedules. Unknown or repeated channel names prevent server startup.

```yaml
notificationTimeout: 30s
notifications:
  ops-slack:
    type: slack
    webhookURL: ${OPS_SLACK_WEBHOOK_URL}
    prefix: '[database-backups]'
    notifyOnFailureOnly: true
  dba-email:
    type: smtp
    host: smtp.example.com
    port: 587
    username: ${BACKUP_SMTP_USERNAME}
    password: ${BACKUP_SMTP_PASSWORD}
    from: backups@example.com
    to: [dba@example.com, ops@example.com]
    prefix: '[database-backups]'

schedules:
  app-nightly:
    database: app-source
    storage: app-local
    cron: '0 2 * * *'
    timeZone: UTC
    notifications: [ops-slack, dba-email]
  unmonitored-nightly:
    database: app-source
    storage: app-local
    cron: '0 3 * * *'
    notifications: []
```

All channel string settings, including recipients, support `${ENV_VAR}` expansion. Use Secrets rather than literal passwords, access keys, or webhook URLs in production. Each channel supports `prefix` and `notifyOnFailureOnly`; the prefix is optional and failure-only defaults to `false`. Channel types and their settings are:

| Type         | Settings                                                                                                                                                                                                                           |
| ------------ | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `slack`      | Required `webhookURL`; optional `allowInsecureHTTPInDevelopment`.                                                                                                                                                                  |
| `rocketchat` | Required `webhookURL`; optional `allowInsecureHTTPInDevelopment`.                                                                                                                                                                  |
| `smtp`       | Required `host`, `from`, and `to`; optional `port` (default `587`), `username`, `password`, and `allowInsecureNoTLSInDevelopment`. A password requires a username.                                                                 |
| `ses`        | Required `region`, `from`, and `to`; optional `endpoint`, `accessKeyID`, `secretAccessKey`, and `allowInsecureHTTPInDevelopment`. Set the access key ID and secret together, or omit both to use the AWS default credential chain. |

The insecure development overrides are disabled by default. Webhooks and SES endpoint overrides require HTTPS; SMTP requires STARTTLS unless its development-only override is enabled.

Successful runs notify every selected channel except failure-only channels. Failed, timed-out, interrupted, and skipped overlapping runs count as failures. Messages include the schedule, database, storage, status, and either backup details or the sanitized error, with timestamps in the schedule's `timeZone`. Only scheduled backups send these notifications; restores and endpoint health checks do not.

`notificationTimeout` defaults to `30s` and applies separately to each delivery. Delivery errors are logged with the schedule and channel names but do not change the recorded backup result or prevent delivery to the remaining channels. Schedules without selected channels run without delivery.

## Deploy to Azure Container Apps

The [`terraform/azure-container-app`](../terraform/azure-container-app) Terraform root deploys the server to Azure Container Apps with restricted HTTPS ingress, generated credentials, health probes, and a private Azure Blob backup container. Its README covers Azure provider registration, database and notification configuration, remote state, and validation with mocked Terraform plans.

## Deploy with Helm

Use [`helm/backup-server`](../helm/backup-server) with an image that contains `backup-server`. You can build one from this repository's `Dockerfile`, then push it to a registry your cluster can pull from. Set `image.repository` and `image.tag` accordingly.

The [example values](../helm/backup-server/values-example.yaml) use an existing PVC named `database-backups` and a Secret named `backup-server-credentials` in the release namespace. The Secret supplies `APP_SOURCE_URI`, `APP_RECOVERY_URI`, and `OPS_SLACK_WEBHOOK_URL` through `credentialsSecretName`. With those resources in place:

```sh
helm upgrade --install backup-server ./helm/backup-server \
  --namespace backups --create-namespace \
  -f helm/backup-server/values-example.yaml \
  --set image.repository=registry.example.com/database-tools \
  --set image.tag=your-build-tag --wait
kubectl -n backups port-forward svc/backup-server 8080:8080
```

When `envSecretName` is empty, Helm creates a `<fullname>-auth` Secret with username `admin` and a random password. Cluster-connected installs and upgrades reuse an existing Secret with that name. Helm retains the generated Secret on uninstall, so reinstalling the same release can reuse its credentials. The install notes show how to retrieve the password. For the release above:

```sh
kubectl -n backups get secret backup-server-auth -o jsonpath='{.data.BACKUPSERVER__ADMIN_PASSWORD}' | base64 --decode
```

Use `envSecretName` to supply an existing Secret with `BACKUPSERVER__ADMIN_PASSWORD` and, optionally, `BACKUPSERVER__ADMIN_USERNAME`. This also works for GitOps tools that render charts offline, where Helm cannot look up existing credentials. As before, the same Secret can also supply the variables referenced in the database, storage, and notification configuration.

The chart runs one replica so a schedule has one owner. Set inline `config` with environment references, or use `configExistingSecret` with a `backup-server.yaml` key. Restart the deployment after changing an external Secret. For local backups, mount an existing PVC using `localStorage.existingClaim` and set `localStorage.readOnly: false` only if the server writes backups there. Use `extraVolumes` and `extraVolumeMounts` for additional directories or credential files. `scratch.sizeLimit` controls temporary workspace capacity if specified; allow room for both the compressed archive and its extracted contents during a restore. Enable `ingress` and set `ingress.host` and `ingress.tlsSecretName` for HTTPS access.

### OpenShift Route

Set `route.enabled: true` for an OpenShift Route with edge TLS termination and HTTP-to-HTTPS redirects. Set `route.host` to use a specific hostname or leave it empty for OpenShift to assign one. Use `route.annotations` for router-specific settings. Helm's install notes show the HTTPS URL or the command to look up the assigned hostname.

On clusters using the `restricted-v2` security context constraint, use these overrides to let OpenShift assign the pod's UID and groups. The working directory points to the chart's writable scratch mount.

```yaml
route:
  enabled: true
podSecurityContext:
  runAsUser: null
  runAsGroup: null
  fsGroup: null
workingDir: /home/nonroot/tmp
```

Use absolute paths for mounted files and backup locations in the server configuration. If using a PVC, its permissions must allow the assigned UID or groups to access the backups.

## Published chart

Tagged releases publish the chart to `oci://ghcr.io/egose/charts/backup-server` after the container image publishes successfully. The chart version and app version match the release tag without the `v` prefix. Install a published version by replacing `0.1.0` with the desired release:

```sh
chart_version=0.1.0
curl --fail --location --output values.yaml \
  "https://raw.githubusercontent.com/egose/database-tools/v${chart_version}/helm/backup-server/values-example.yaml"
helm upgrade --install backup-server oci://ghcr.io/egose/charts/backup-server \
  --version "$chart_version" --namespace backups --create-namespace \
  -f values.yaml --set "image.tag=$chart_version" --wait
```

Set `image.tag` to the same release version so the chart and container image stay aligned. Helm package publication verifies that the chart downloaded from GHCR is byte-identical to the packaged release chart.
