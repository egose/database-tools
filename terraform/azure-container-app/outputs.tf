output "dashboard_url" {
  description = "HTTPS URL of the backup-server dashboard."
  value       = "https://${azurerm_container_app.this.ingress[0].fqdn}"
}

output "container_app_name" {
  description = "Azure Container App resource name."
  value       = azurerm_container_app.this.name
}

output "resource_group_name" {
  description = "Created resource group name."
  value       = azurerm_resource_group.this.name
}

output "admin_username" {
  description = "Dashboard HTTP Basic authentication username."
  value       = var.admin_username
}

output "admin_password" {
  description = "Dashboard HTTP Basic authentication password. Use terraform output -raw admin_password to retrieve it."
  value       = local.admin_password
  sensitive   = true
}

output "storage_account_name" {
  description = "Provisioned storage account name, or null when storage provisioning is disabled."
  value       = var.create_storage_account ? azurerm_storage_account.this[0].name : null
}

output "backup_container_name" {
  description = "Provisioned backup container name, or null when storage provisioning is disabled."
  value       = var.create_storage_account ? azurerm_storage_container.this[0].name : null
}
