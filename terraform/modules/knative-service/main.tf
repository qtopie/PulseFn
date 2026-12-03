###############################################################################
# Module: knative-service
# Purpose: Declaratively manage a Knative Serving Service (ksvc) resource on
#          a target Kubernetes cluster using the kubernetes provider.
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

resource "kubernetes_manifest" "ksvc" {
  manifest = {
    apiVersion = "serving.knative.dev/v1"
    kind       = "Service"

    metadata = {
      name      = var.name
      namespace = var.namespace
      labels = merge(
        {
          "app.kubernetes.io/managed-by" = "terraform"
          "app.kubernetes.io/name"       = var.name
        },
        var.extra_labels
      )
    }

    spec = {
      template = {
        metadata = {
          annotations = {
            "autoscaling.knative.dev/min-scale"                        = tostring(var.min_scale)
            "autoscaling.knative.dev/max-scale"                        = tostring(var.max_scale)
            "autoscaling.knative.dev/target"                           = tostring(var.target_concurrency)
            "autoscaling.knative.dev/scale-to-zero-pod-retention-period" = var.scale_to_zero_retention
          }
        }
        spec = {
          timeoutSeconds = var.timeout_seconds
          containers = [
            {
              image   = var.image
              command = var.command
              ports   = [{ containerPort = var.port }]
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
      }
      traffic = [
        {
          percent         = 100
          latestRevision  = true
        }
      ]
    }
  }

  # Wait until Knative marks the service Ready
  wait {
    fields = {
      "status.conditions[0].status" = "True"
    }
  }
}
