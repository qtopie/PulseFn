###############################################################################
# Environment: local — Root Module
# Purpose: Deploys one or more Knative Serverless applications on the local
#          Kubernetes cluster using the knative-service child module.
###############################################################################

terraform {
  required_providers {
    kubernetes = {
      source  = "hashicorp/kubernetes"
      version = "~> 2.30"
    }
  }
  required_version = ">= 1.6.0"

  # Local state file — switch to remote backend (e.g. GCS/S3) for production.
  backend "local" {
    path = "terraform.tfstate"
  }
}

provider "kubernetes" {
  config_path    = var.kubeconfig_path
  config_context = var.kubeconfig_context
}

###############################################################################
# Deploy each application declared in var.apps
###############################################################################
module "serverless_apps" {
  for_each = var.apps
  source   = "../../modules/knative-service"

  name               = each.key
  namespace          = each.value.namespace
  image              = each.value.image
  command            = each.value.command
  port               = each.value.port
  min_scale          = each.value.min_scale
  target_concurrency = each.value.target_concurrency
  extra_labels = {
    "app.kubernetes.io/environment" = "local"
  }
}
