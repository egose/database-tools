mock_provider "azurerm" {}

variables {
  subscription_id       = "00000000-0000-0000-0000-000000000000"
  image_tag             = "0.24.0"
  ingress_allowed_cidrs = ["192.0.2.10/32"]
}

run "default_plan" {
  command = plan

  assert {
    condition = (
      azurerm_container_app.this.template[0].min_replicas == 1 &&
      azurerm_container_app.this.template[0].max_replicas == 1 &&
      azurerm_container_app.this.revision_mode == "Single"
    )
    error_message = "The scheduler must run as exactly one replica in Single revision mode."
  }

  assert {
    condition = (
      azurerm_container_app.this.ingress[0].allow_insecure_connections == false &&
      azurerm_container_app.this.ingress[0].target_port == 8080 &&
      length(azurerm_container_app.this.ingress[0].ip_security_restriction) == 1
    )
    error_message = "Ingress must use the health-checked app port with the configured client restriction."
  }

  assert {
    condition = (
      azurerm_container_app.this.template[0].container[0].args[0] == "--config=/etc/backup-server/backup-server-config" &&
      azurerm_container_app.this.template[0].container[0].startup_probe[0].path == "/healthz" &&
      azurerm_container_app.this.template[0].container[0].readiness_probe[0].path == "/healthz" &&
      azurerm_container_app.this.template[0].container[0].liveness_probe[0].path == "/healthz"
    )
    error_message = "The container must mount its config and expose all health probes on /healthz."
  }

  assert {
    condition = (
      contains([for secret in azurerm_container_app.this.secret : secret.name], "azure-storage-account-key") &&
      contains([for secret in azurerm_container_app.this.secret : secret.name], "backup-server-config") &&
      contains([for secret in azurerm_container_app.this.secret : secret.name], "admin-password")
    )
    error_message = "Managed storage, configuration, and admin credentials must use Container App secrets."
  }

  assert {
    condition = (
      azurerm_storage_account.this[0].https_traffic_only_enabled &&
      azurerm_storage_account.this[0].min_tls_version == "TLS1_2" &&
      azurerm_storage_account.this[0].allow_nested_items_to_be_public == false &&
      azurerm_storage_container.this[0].container_access_type == "private"
    )
    error_message = "Backup storage must be private and require modern TLS."
  }
}

run "custom_secret_environment" {
  command = plan

  variables {
    backup_server_config = <<-YAML
      databases:
        source:
          type: postgres
          uri: $${APP_SOURCE_URI}
      storages:
        postgres-azure:
          databaseType: postgres
          settings:
            az-account-name: $${AZURE_STORAGE_ACCOUNT_NAME}
            az-account-key: $${AZURE_STORAGE_ACCOUNT_KEY}
            az-container-name: $${AZURE_BACKUP_CONTAINER}
    YAML
    secret_environment_variables = {
      APP_SOURCE_URI = "postgresql://localhost:5432/source"
    }
  }

  assert {
    condition = (
      contains([for secret in azurerm_container_app.this.secret : secret.name], "app-source-uri") &&
      contains([
        for env in azurerm_container_app.this.template[0].container[0].env : env.secret_name
        if env.name == "APP_SOURCE_URI"
      ], "app-source-uri")
    )
    error_message = "Custom sensitive values must be injected through secret references."
  }
}

run "unresolved_config_reference_is_rejected" {
  command = plan

  variables {
    backup_server_config = <<-YAML
      storages:
        postgres-azure:
          databaseType: postgres
          settings:
            az-account-name: $${MISSING_ACCOUNT_NAME}
    YAML
  }

  expect_failures = [var.backup_server_config]
}

run "private_registry_credentials" {
  command = plan

  variables {
    registry_server   = "ghcr.io"
    registry_username = "test-user"
    registry_password = "test-token" // pragma: allowlist secret
  }

  assert {
    condition = (
      azurerm_container_app.this.registry[0].server == "ghcr.io" &&
      azurerm_container_app.this.registry[0].password_secret_name == "registry-password" &&
      contains([for secret in azurerm_container_app.this.secret : secret.name], "registry-password")
    )
    error_message = "Private registry authentication must reference a Container App secret."
  }
}

run "private_environment_can_omit_cidrs" {
  command = plan

  variables {
    external_ingress_enabled = false
    ingress_allowed_cidrs    = []
  }

  assert {
    condition = (
      azurerm_container_app.this.ingress[0].external_enabled == false &&
      length(azurerm_container_app.this.ingress[0].ip_security_restriction) == 0
    )
    error_message = "Private ingress must not create public CIDR rules."
  }
}

run "external_ingress_requires_a_trusted_cidr" {
  command = plan

  variables {
    external_ingress_enabled = true
    ingress_allowed_cidrs    = []
  }

  expect_failures = [var.ingress_allowed_cidrs]
}
