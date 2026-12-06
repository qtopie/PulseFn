###############################################################################
# Environment: pulsefn-local — Root Module
# Purpose: Provisions PulseFn isolation policies (Namespace, ResourceQuota,
#          LimitRange, PriorityClass) and dual-mode FaaS workloads.
###############################################################################

terraform {
  required_providers {
    kubernetes = {
      source  = "hashicorp/kubernetes"
      version = "~> 2.30"
    }
  }
  required_version = ">= 1.6.0"

  backend "local" {
    path = "terraform.tfstate"
  }
}

provider "kubernetes" {
  config_path    = var.kubeconfig_path
  config_context = var.kubeconfig_context
}

resource "kubernetes_namespace" "pulsefn_workloads" {
  metadata {
    name = var.workload_namespace
    labels = {
      "app.kubernetes.io/part-of" = "pulsefn"
    }
  }
}

resource "kubernetes_resource_quota" "pulsefn_quota" {
  metadata {
    name      = "pulsefn-workloads-quota"
    namespace = kubernetes_namespace.pulsefn_workloads.metadata[0].name
  }

  spec {
    hard = {
      "requests.cpu"    = "4"
      "requests.memory" = "4Gi"
      "limits.cpu"      = "8"
      "limits.memory"   = "8Gi"
      "pods"            = "50"
    }
  }
}

resource "kubernetes_limit_range" "pulsefn_limits" {
  metadata {
    name      = "pulsefn-workloads-limits"
    namespace = kubernetes_namespace.pulsefn_workloads.metadata[0].name
  }

  spec {
    limit {
      type = "Container"
      default = {
        cpu    = "500m"
        memory = "512Mi"
      }
      default_request = {
        cpu    = "100m"
        memory = "128Mi"
      }
    }
  }
}

resource "kubernetes_priority_class" "pulsefn_low" {
  metadata {
    name = "pulsefn-workload-low"
  }

  value          = 100
  global_default = false
  description    = "Low priority class for PulseFn workloads to prevent preempting core services."
}

module "pulsefn_functions" {
  for_each = var.functions
  source   = "../../modules/pulsefn-function"

  name                = each.key
  namespace           = kubernetes_namespace.pulsefn_workloads.metadata[0].name
  mode                = each.value.mode
  image               = each.value.image
  image_pull_policy   = "Never"
  port                = each.value.port
  min_scale           = each.value.min_scale
  max_scale           = each.value.max_scale
  target_concurrency  = each.value.target_concurrency
  labels              = each.value.labels
  env                 = each.value.env
  runtime_class_name  = each.value.runtime_class_name
  priority_class_name = kubernetes_priority_class.pulsefn_low.metadata[0].name
  node_selector       = each.value.node_selector
  async_triggers      = each.value.async_triggers
}
