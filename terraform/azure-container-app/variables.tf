variable "subscription_id" {
  description = "Azure subscription ID. Null uses ARM_SUBSCRIPTION_ID or the Azure CLI default."
  type        = string
  default     = null
}

variable "resource_group_name" {
  description = "Name of the resource group to create."
  type        = string
  default     = "rg-backup-server"
}

variable "location" {
  description = "Azure region for all resources."
  type        = string
  default     = "eastus"
}

variable "name_prefix" {
  description = "Lowercase prefix used for resource names (maximum 20 characters)."
  type        = string
  default     = "backup-server"

  validation {
    condition     = can(regex("^[a-z0-9][a-z0-9-]{0,19}$", var.name_prefix))
    error_message = "Use 1-20 lowercase letters, digits, or hyphens, starting with a letter or digit."
  }
}

variable "tags" {
  description = "Tags applied to all taggable resources."
  type        = map(string)
  default = {
    application = "backup-server"
    managed_by  = "terraform"
  }
}

variable "image_repository" {
  description = "Container image repository without a tag."
  type        = string
  default     = "ghcr.io/egose/database-tools"

  validation {
    condition     = trimspace(var.image_repository) != ""
    error_message = "The image repository must not be empty."
  }
}

variable "image_tag" {
  description = "Published image tag containing backup-server."
  type        = string

  validation {
    condition     = can(regex("^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$", var.image_tag))
    error_message = "Use a valid container image tag, not latest or a mutable branch name in production."
  }
}

variable "container_cpu" {
  description = "vCPU allocated to the backup-server container."
  type        = number
  default     = 0.5

  validation {
    condition     = var.container_cpu > 0 && var.container_cpu <= 4
    error_message = "Container CPU must be greater than zero and no more than 4."
  }
}

variable "container_memory" {
  description = "Memory allocated to the backup-server container in GiB."
  type        = string
  default     = "1Gi"

  validation {
    condition     = can(regex("^[0-9]+(\\.[0-9]+)?Gi$", var.container_memory))
    error_message = "Memory must use the Gi suffix, for example 1Gi."
  }
}

variable "admin_username" {
  description = "HTTP Basic authentication username."
  type        = string
  default     = "admin"

  validation {
    condition     = trimspace(var.admin_username) != "" && !can(regex("[:\\r\\n]", var.admin_username))
    error_message = "The admin username must be nonempty and cannot contain a colon or newline."
  }
}

variable "admin_password" {
  description = "Optional admin password. Null generates a persistent 32-character password in Terraform state."
  type        = string
  default     = null
  sensitive   = true

  validation {
    condition     = var.admin_password == null || (length(var.admin_password) >= 16 && trimspace(var.admin_password) != "")
    error_message = "A supplied admin password must contain at least 16 characters and not be blank."
  }
}

variable "backup_server_config" {
  description = "backup-server YAML containing environment references, not literal credentials."
  type        = string
  default     = <<-YAML
    storages:
      postgres-azure:
        databaseType: postgres
        settings:
          az-account-name: $${AZURE_STORAGE_ACCOUNT_NAME}
          az-account-key: $${AZURE_STORAGE_ACCOUNT_KEY}
          az-container-name: $${AZURE_BACKUP_CONTAINER}
  YAML

  validation {
    condition     = try(length(yamldecode(var.backup_server_config).storages) > 0, false)
    error_message = "The configuration must be valid YAML with at least one storage entry."
  }

  validation {
    condition = length(setsubtract(
      toset([for reference in regexall("\\$\\{([A-Za-z_][A-Za-z0-9_]*)\\}", var.backup_server_config) : reference[0]]),
      setunion(
        toset(keys(var.environment_variables)),
        toset(keys(var.secret_environment_variables)),
        toset(var.create_storage_account ? ["AZURE_STORAGE_ACCOUNT_NAME", "AZURE_STORAGE_ACCOUNT_KEY", "AZURE_BACKUP_CONTAINER"] : []),
        toset(["BACKUPSERVER__ADMIN_USERNAME", "BACKUPSERVER__ADMIN_PASSWORD"])
      )
    )) == 0
    error_message = "Every $${ENV_VAR} reference must be supplied by environment_variables, secret_environment_variables, or provisioned Azure storage."
  }
}

variable "environment_variables" {
  description = "Additional non-secret environment variables."
  type        = map(string)
  default     = {}

  validation {
    condition = alltrue([
      for name in keys(var.environment_variables) : can(regex("^[A-Za-z_][A-Za-z0-9_]*$", name))
      ]) && !contains(keys(var.environment_variables), "BACKUPSERVER__ADMIN_USERNAME") && !contains(keys(var.environment_variables), "BACKUPSERVER__ADMIN_PASSWORD") && length(setintersection(
      toset(keys(var.environment_variables)), toset(keys(var.secret_environment_variables))
    )) == 0
    error_message = "Environment names must be valid, unique across value/secret maps, and cannot override managed admin credentials."
  }
}

variable "secret_environment_variables" {
  description = "Additional sensitive environment variables stored as Container App secrets."
  type        = map(string)
  default     = {}
  sensitive   = true

  validation {
    condition = alltrue([
      for name in keys(var.secret_environment_variables) : can(regex("^[A-Za-z_][A-Za-z0-9_]*$", name))
    ]) && !contains(keys(var.secret_environment_variables), "BACKUPSERVER__ADMIN_USERNAME") && !contains(keys(var.secret_environment_variables), "BACKUPSERVER__ADMIN_PASSWORD")
    error_message = "Secret environment names must be valid and cannot override managed admin credentials."
  }
}

variable "external_ingress_enabled" {
  description = "Expose the dashboard outside the Container Apps environment."
  type        = bool
  default     = true
}

variable "ingress_allowed_cidrs" {
  description = "Trusted client CIDRs allowed to reach the dashboard. Required when external ingress is enabled."
  type        = list(string)

  validation {
    condition = alltrue([
      for cidr in var.ingress_allowed_cidrs : can(cidrhost(cidr, 0))
      ]) && (
      !var.external_ingress_enabled || length(var.ingress_allowed_cidrs) > 0
    )
    error_message = "Supply valid CIDRs and at least one trusted range when external ingress is enabled."
  }
}

variable "registry_server" {
  description = "Optional registry hostname when private registry authentication is required, for example ghcr.io."
  type        = string
  default     = ""

  validation {
    condition = (
      var.registry_server == "" && var.registry_username == "" && var.registry_password == null
      ) || (
      var.registry_server != "" && trimspace(var.registry_username) != "" && var.registry_password != null && var.registry_password != ""
    )
    error_message = "Set registry_server, registry_username, and registry_password together, or leave all unset."
  }
}

variable "registry_username" {
  description = "Private registry username."
  type        = string
  default     = ""
}

variable "registry_password" {
  description = "Private registry password or access token."
  type        = string
  default     = null
  sensitive   = true
}

variable "create_storage_account" {
  description = "Create a private Blob container and inject its account settings into the app."
  type        = bool
  default     = true
}

variable "storage_account_name" {
  description = "Optional globally unique storage account name. Null generates a stable random name."
  type        = string
  default     = null

  validation {
    condition     = var.storage_account_name == null || can(regex("^[a-z0-9]{3,24}$", var.storage_account_name))
    error_message = "Storage account names use 3-24 lowercase letters or digits."
  }
}

variable "backup_container_name" {
  description = "Name of the private Blob container for backups."
  type        = string
  default     = "database-backups"

  validation {
    condition     = can(regex("^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$", var.backup_container_name))
    error_message = "Use 3-63 lowercase letters, digits, or hyphens, starting and ending with a letter or digit."
  }
}

variable "storage_replication_type" {
  description = "Azure Storage replication type."
  type        = string
  default     = "LRS"

  validation {
    condition     = contains(["LRS", "GRS", "RAGRS", "ZRS", "GZRS", "RAGZRS"], var.storage_replication_type)
    error_message = "Choose a supported Azure Storage replication type."
  }
}

variable "storage_soft_delete_days" {
  description = "Blob and container soft-delete retention in days."
  type        = number
  default     = 30

  validation {
    condition     = var.storage_soft_delete_days >= 7 && var.storage_soft_delete_days <= 365
    error_message = "Soft-delete retention must be between 7 and 365 days."
  }
}

variable "log_retention_days" {
  description = "Log Analytics retention in days."
  type        = number
  default     = 30

  validation {
    condition     = var.log_retention_days >= 30 && var.log_retention_days <= 730
    error_message = "Log Analytics retention must be between 30 and 730 days."
  }
}
