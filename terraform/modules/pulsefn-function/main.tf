###############################################################################
# Module: pulsefn-function
# Purpose: Thin dual-mode FaaS abstraction rendering either:
#   - mode = "sync"  -> Knative Serving Service (serving.knative.dev/v1)
#   - mode = "async" -> KEDA ScaledJob (keda.sh/v1alpha1)
###############################################################################

terraform {
  required_providers {
    kubernetes = {
      source  = "hashicorp/kubernetes"
      version = "~> 2.30"
    }
  }
  required_version = ">= 1.6.0"
}

locals {
  base_labels = merge(
    {
      "app.kubernetes.io/managed-by" = "terraform"
      "app.kubernetes.io/part-of"    = "pulsefn"
      "app.kubernetes.io/name"       = var.name
      "pulsefn.dev/mode"             = var.mode
    },
    var.labels
  )

  env_list = [
    for k, v in var.env : {
      name  = k
      value = v
    }
  ]

  pod_scheduling = merge(
    var.runtime_class_name != "" ? { runtimeClassName = var.runtime_class_name } : {},
    var.priority_class_name != "" ? { priorityClassName = var.priority_class_name } : {},
    length(var.node_selector) > 0 ? { nodeSelector = var.node_selector } : {},
    length(var.tolerations) > 0 ? { tolerations = var.tolerations } : {}
  )
}

resource "kubernetes_manifest" "knative_service" {
  count = var.mode == "sync" ? 1 : 0

  manifest = {
    apiVersion = "serving.knative.dev/v1"
    kind       = "Service"

    metadata = {
      name      = var.name
      namespace = var.namespace
      labels    = local.base_labels
    }

    spec = {
      template = {
        metadata = {
          annotations = {
            "autoscaling.knative.dev/min-scale" = tostring(var.min_scale)
            "autoscaling.knative.dev/max-scale" = tostring(var.max_scale)
            "autoscaling.knative.dev/target"    = tostring(var.target_concurrency)
          }
        }
        spec = merge(
          local.pod_scheduling,
          {
            timeoutSeconds = var.timeout_seconds
            containers = [
              {
                image = var.image
                ports = [{ containerPort = var.port }]
                env   = local.env_list
                resources = {
                  requests = {
                    cpu    = var.resources_requests_cpu
                    memory = var.resources_requests_memory
                  }
                  limits = {
                    cpu    = var.resources_limits_cpu
                    memory = var.resources_limits_memory
                  }
                }
              }
            ]
          }
        )
      }
      traffic = [
        {
          percent        = 100
          latestRevision = true
        }
      ]
    }
  }
}

resource "kubernetes_manifest" "keda_scaled_job" {
  count = var.mode == "async" ? 1 : 0

  manifest = {
    apiVersion = "keda.sh/v1alpha1"
    kind       = "ScaledJob"

    metadata = {
      name      = var.name
      namespace = var.namespace
      labels    = local.base_labels
    }

    spec = {
      maxReplicaCount            = var.max_scale
      successfulJobsHistoryLimit = 3
      failedJobsHistoryLimit     = 3
      jobTargetRef = {
        backoffLimit          = var.async_backoff_limit
        activeDeadlineSeconds = var.timeout_seconds
        template = {
          metadata = {
            labels = local.base_labels
          }
          spec = merge(
            local.pod_scheduling,
            {
              restartPolicy = "Never"
              containers = [
                {
                  name  = "runner"
                  image = var.image
                  env   = local.env_list
                  resources = {
                    requests = {
                      cpu    = var.resources_requests_cpu
                      memory = var.resources_requests_memory
                    }
                    limits = {
                      cpu    = var.resources_limits_cpu
                      memory = var.resources_limits_memory
                    }
                  }
                }
              ]
            }
          )
        }
      }
      triggers = var.async_triggers
    }
  }
}
