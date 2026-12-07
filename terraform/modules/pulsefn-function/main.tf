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

  dapr_app_port = var.dapr.app_port > 0 ? var.dapr.app_port : (var.mode == "sync" ? var.port : 0)

  dapr_annotations = var.dapr.enabled ? merge(
    {
      "dapr.io/enabled"            = "true"
      "dapr.io/app-id"             = var.dapr.app_id != "" ? var.dapr.app_id : var.name
      "dapr.io/app-protocol"       = var.dapr.app_protocol
      "dapr.io/log-level"          = var.dapr.log_level
      "dapr.io/enable-api-logging" = tostring(var.dapr.enable_api_logging)
    },
    local.dapr_app_port > 0 ? { "dapr.io/app-port" = tostring(local.dapr_app_port) } : {},
    # Knative queue-proxy binds :9090 and :9091 for metrics; shift daprd metrics port to avoid collision.
    var.mode == "sync" ? { "dapr.io/metrics-port" = "9190" } : {}
  ) : {}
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
          annotations = merge(
            {
              "autoscaling.knative.dev/min-scale" = tostring(var.min_scale)
              "autoscaling.knative.dev/max-scale" = tostring(var.max_scale)
              "autoscaling.knative.dev/target"    = tostring(var.target_concurrency)
            },
            local.dapr_annotations
          )
        }
        spec = merge(
          local.pod_scheduling,
          {
            timeoutSeconds = var.timeout_seconds
            containers = [
              merge(
                {
                  image           = var.image
                  imagePullPolicy = var.image_pull_policy
                  ports           = [{ containerPort = var.port }]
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
                },
                length(local.env_list) > 0 ? { env = local.env_list } : {}
              )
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
          metadata = merge(
            {
              labels = local.base_labels
            },
            length(local.dapr_annotations) > 0 ? { annotations = local.dapr_annotations } : {}
          )
          spec = merge(
            local.pod_scheduling,
            {
              restartPolicy = "Never"
              containers = [
                merge(
                  {
                    name            = "runner"
                    image           = var.image
                    imagePullPolicy = var.image_pull_policy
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
                  },
                  length(local.env_list) > 0 ? { env = local.env_list } : {}
                )
              ]
            }
          )
        }
      }
      triggers = [
        for t in var.async_triggers : merge(
          {
            type     = t.type
            metadata = t.metadata
          },
          t.authenticationRef != null ? { authenticationRef = t.authenticationRef } : {}
        )
      ]
    }
  }
}
