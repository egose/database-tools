locals {
  admin_password = var.admin_password != null ? var.admin_password : random_password.admin[0].result

  provisioned_storage_secrets = var.create_storage_account ? {
    AZURE_STORAGE_ACCOUNT_NAME = azurerm_storage_account.this[0].name
    AZURE_STORAGE_ACCOUNT_KEY  = azurerm_storage_account.this[0].primary_access_key
    AZURE_BACKUP_CONTAINER     = azurerm_storage_container.this[0].name
  } : {}

  # Provisioned values deliberately win if a supplied map reuses these names.
  secret_environment_variables = merge(var.secret_environment_variables, local.provisioned_storage_secrets)
  config_mount_path            = "/etc/backup-server"
  config_file_name             = "backup-server-config"
}

resource "random_password" "admin" {
  count = var.admin_password == null ? 1 : 0

  length  = 32
  special = false
}

resource "random_id" "storage_suffix" {
  byte_length = 8

  keepers = {
    resource_group = var.resource_group_name
    location       = var.location
  }
}
