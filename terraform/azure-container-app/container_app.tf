resource "azurerm_container_app" "this" {
  name                         = "ca-${var.name_prefix}"
  container_app_environment_id = azurerm_container_app_environment.this.id
  resource_group_name          = azurerm_resource_group.this.name
  revision_mode                = "Single"
  max_inactive_revisions       = 2
  tags                         = var.tags

  dynamic "registry" {
    for_each = var.registry_server != "" ? [var.registry_server] : []
    content {
      server               = registry.value
      username             = var.registry_username
      password_secret_name = "registry-password"
    }
  }

  secret {
    name  = "admin-password"
    value = local.admin_password
  }

  secret {
    name  = local.config_file_name
    value = var.backup_server_config
  }

  dynamic "secret" {
    for_each = local.secret_environment_variables
    content {
      name  = lower(replace(secret.key, "_", "-"))
      value = secret.value
    }
  }

  dynamic "secret" {
    for_each = var.registry_server != "" ? [var.registry_password] : []
    content {
      name  = "registry-password"
      value = secret.value
    }
  }

  ingress {
    external_enabled           = var.external_ingress_enabled
    allow_insecure_connections = false
    target_port                = 8080
    transport                  = "auto"

    dynamic "ip_security_restriction" {
      for_each = var.ingress_allowed_cidrs
      content {
        name             = "allow-${ip_security_restriction.key + 1}"
        action           = "Allow"
        ip_address_range = ip_security_restriction.value
        description      = "Allowed dashboard client range"
      }
    }

    traffic_weight {
      latest_revision = true
      percentage      = 100
    }
  }

  template {
    min_replicas = 1
    max_replicas = 1

    termination_grace_period_seconds = 30

    container {
      name    = "backup-server"
      image   = "${var.image_repository}:${var.image_tag}"
      command = ["backup-server"]
      args = [
        "--config=${local.config_mount_path}/${local.config_file_name}",
        "--listen=:8080",
      ]
      cpu    = var.container_cpu
      memory = var.container_memory

      env {
        name  = "BACKUPSERVER__ADMIN_USERNAME"
        value = var.admin_username
      }

      env {
        name        = "BACKUPSERVER__ADMIN_PASSWORD"
        secret_name = "admin-password"
      }

      dynamic "env" {
        for_each = var.environment_variables
        content {
          name  = env.key
          value = env.value
        }
      }

      dynamic "env" {
        for_each = local.secret_environment_variables
        content {
          name        = env.key
          secret_name = lower(replace(env.key, "_", "-"))
        }
      }

      startup_probe {
        transport               = "HTTP"
        path                    = "/healthz"
        port                    = 8080
        interval_seconds        = 5
        timeout                 = 2
        failure_count_threshold = 60
      }

      readiness_probe {
        transport               = "HTTP"
        path                    = "/healthz"
        port                    = 8080
        interval_seconds        = 10
        timeout                 = 3
        failure_count_threshold = 3
        success_count_threshold = 1
      }

      liveness_probe {
        transport               = "HTTP"
        path                    = "/healthz"
        port                    = 8080
        interval_seconds        = 30
        timeout                 = 5
        failure_count_threshold = 3
      }

      volume_mounts {
        name = "config"
        path = local.config_mount_path
      }
    }

    volume {
      name         = "config"
      storage_type = "Secret"
    }
  }
}
