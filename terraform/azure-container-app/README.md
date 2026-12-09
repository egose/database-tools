# Backup server on Azure Container Apps

This Terraform root deploys `backup-server` as an Azure Container App with:

- a resource group, Log Analytics workspace, and Container Apps environment;
- one container replica with startup, readiness, and liveness probes on `/healthz`;
- HTTPS ingress restricted to explicitly configured client CIDRs;
- a generated dashboard password and secret-mounted `backup-server` YAML;
- a private Azure Blob container with versioning and 30-day soft delete;
- optional private-registry credentials and additional secret environment variables.

## Provider versions

Versions were checked against the Terraform Registry on **2026-12-08** and are pinned exactly in [`versions.tf`](versions.tf) and [`.terraform.lock.hcl`](.terraform.lock.hcl):

| Provider            | Version  |
| ------------------- | -------- |
| `hashicorp/azurerm` | `5.16.0` |
| `hashicorp/random`  | `3.9.1`  |

Terraform `>= 1.10.0, < 2.0.0` is required. This configuration was validated with Terraform `1.17.3`.

## Prerequisites

Install Terraform and the Azure CLI, then authenticate and select the subscription that will own the deployment:

```sh
az login
az account set --subscription "<subscription-id>"
```

The identity needs permission to create the resources and to read the storage account's access keys. AzureRM 5 defaults to no automatic provider registration. Register the required namespaces once, or have an Azure administrator register them:

```sh
az provider register --namespace Microsoft.App
az provider register --namespace Microsoft.OperationalInsights
az provider register --namespace Microsoft.Storage
```

Wait until `az provider show --namespace <namespace>` reports `Registered` before applying.

## Deploy

Copy the example and edit it locally:

```sh
cp terraform.tfvars.example terraform.tfvars
```

At minimum:

1. Set `image_tag` to a **published** database-tools image that contains `backup-server`. Do not assume a repository version means its image has already been published.
2. Replace `ingress_allowed_cidrs` with your trusted public IP or corporate egress CIDR. The documentation address `203.0.113.10/32` is only a placeholder.
3. Review the region, resource names, storage redundancy, and tags.

Then run:

```sh
terraform init
terraform plan -var-file=terraform.tfvars -out=backup-server.tfplan
terraform apply backup-server.tfplan
terraform output dashboard_url
terraform output -raw admin_password
```

Sign in with the configured `admin_username`, which defaults to `admin`. The generated password is retained by the `random_password` resource across normal applies. The password output is sensitive, and shell history or terminal logs may still expose it when printed.

`terraform.tfvars`, state files, plans, and `.terraform/` are ignored by Git. The lock file is intentionally committed.

## Add databases, schedules, and notifications

The example starts with a catalog-only PostgreSQL storage backed by the provisioned Blob container. Add database endpoints and schedules to `backup_server_config`, and put every credential referenced by the YAML in `secret_environment_variables`.

For example, replace the configuration in your local `terraform.tfvars` with:

```hcl
backup_server_config = <<-YAML
  databases:
    app-source:
      type: postgres
      uri: $${APP_SOURCE_URI}
    app-recovery:
      type: postgres
      uri: $${APP_RECOVERY_URI}
      allowRestore: true

  notifications:
    ops-slack:
      type: slack
      webhookURL: $${OPS_SLACK_WEBHOOK_URL}
      notifyOnFailureOnly: true

  storages:
    postgres-azure:
      databaseType: postgres
      settings:
        az-account-name: $${AZURE_STORAGE_ACCOUNT_NAME}
        az-account-key: $${AZURE_STORAGE_ACCOUNT_KEY}
        az-container-name: $${AZURE_BACKUP_CONTAINER}

  schedules:
    app-nightly:
      database: app-source
      storage: postgres-azure
      cron: '0 2 * * *'
      timeZone: UTC
      notifications: [ops-slack]
YAML

# Replace these values only in your ignored local terraform.tfvars.
secret_environment_variables = {
  APP_SOURCE_URI       = "replace-with-the-source-postgresql-uri"
  APP_RECOVERY_URI     = "replace-with-the-recovery-postgresql-uri"
  OPS_SLACK_WEBHOOK_URL = "replace-with-the-slack-webhook-url"
}
```

Inside HCL heredocs, `$${NAME}` produces the literal `${NAME}` reference expected by `backup-server`. See [the server configuration guide](../../docs/backup-server.md) for MongoDB, other storage backends, notification channels, and restore rules.

Terraform validates YAML syntax, the presence of a storage, and whether every `${NAME}` reference has a corresponding plain or secret environment variable. Full server validation still occurs when the container starts.

### Automatic Azure storage variables

With `create_storage_account = true`, Terraform supplies these secrets automatically:

| Environment variable         | Value                                   |
| ---------------------------- | --------------------------------------- |
| `AZURE_STORAGE_ACCOUNT_NAME` | Provisioned storage account name        |
| `AZURE_STORAGE_ACCOUNT_KEY`  | Storage account primary access key      |
| `AZURE_BACKUP_CONTAINER`     | Provisioned private Blob container name |

The current `backup-server` Azure backend requires an account key, so shared-key access remains enabled on the provisioned account. These credentials are stored as Container App secrets. Provisioned values override duplicate names in `secret_environment_variables`.

To use only external storage, set `create_storage_account = false`, replace the default configuration, and supply all required environment references yourself. S3, GCS, local-path, and external Azure configurations are not otherwise changed by this option.

### Private registry authentication

Public GHCR images need no registry block. For a private registry, set all three:

```hcl
registry_server   = "ghcr.io"
registry_username = "your-registry-user"
registry_password = "your-registry-token"
```

Keep registry credentials only in the ignored local variables file or another supported sensitive input mechanism.

## Security and operations

- **State contains secrets.** Admin credentials, storage keys, registry tokens, and sensitive environment variables are stored in Terraform state even when marked sensitive. Use an encrypted remote backend with restricted access before a real deployment. The default local backend is only a starting point.
- **The dashboard uses HTTP Basic authentication.** Keep HTTPS enabled and the ingress allowlist narrow. `external_ingress_enabled = true` requires at least one CIDR. Do not use `0.0.0.0/0` unless public access is an explicit decision.
- **Private networking is not provisioned.** Setting `external_ingress_enabled = false` disables external access, but useful private access requires your own VNet-integrated environment, DNS, and client connectivity. The Blob endpoint is public with private containers; private endpoints are outside this initial configuration.
- **One scheduler replica is enforced.** `min_replicas` and `max_replicas` are both `1`, and revision mode is `Single`. During a revision rollout Azure may briefly run old and new revisions together; avoid deploying during scheduled backup windows if strict cross-revision overlap prevention is required.
- **Logs go to Log Analytics.** The default retention is 30 days. Notification and application failures are visible in container logs; delivery failures do not change completed backup results.
- **Storage soft delete is not account-deletion protection.** `terraform destroy` can delete the resource group, storage account, and all backups. Export required backups before destroying the deployment. Versioning and soft delete help with object-level deletion only.
- **Secrets are mounted in the app trust boundary.** The Secret volume contains the YAML and app secrets under `/etc/backup-server`; only the backup-server container should be run in this Container App.

## Validate without Azure credentials

The test suite mocks AzureRM and performs plans only; it does not create cloud resources:

```sh
terraform fmt -check -recursive
terraform init -backend=false
terraform validate
terraform test
```

The six tests cover single-replica behavior, health probes, managed and custom secret injection, private Blob storage, private registry credentials, restricted ingress, unresolved environment references, and rejection of public ingress without a trusted CIDR.

## Updating providers

The exact constraints make updates deliberate. Check the registry, update `versions.tf`, then run:

```sh
terraform init -upgrade -backend=false
terraform validate
terraform test
```

Review the provider changelog and lock-file changes before applying. Renovate's built-in Terraform manager can track these provider constraints.
