provider "azurerm" {
  features {}

  subscription_id = var.subscription_id

  # Keep provider registration explicit in deployment policy rather than
  # registering a broad provider set during every plan.
  resource_provider_registrations = "none"
}
