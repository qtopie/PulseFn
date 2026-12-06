###############################################################################
# Module: pulsefn-dapr-components
# Purpose: Environment-portable Dapr Components ('local' vs 'aws')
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
  components = {
    statestore = var.backend_profile == "local" ? {
      type    = "state.redis"
      version = "v1"
      metadata = concat(
        [{ name = "redisHost", value = var.redis_host }],
        var.redis_password != "" ? [{ name = "redisPassword", value = var.redis_password }] : []
      )
      } : {
      type    = "state.aws.dynamodb"
      version = "v1"
      metadata = [
        { name = "table", value = var.aws_dynamodb_table },
        { name = "region", value = var.aws_region }
      ]
    }

    pubsub = var.backend_profile == "local" ? {
      type    = "pubsub.redis"
      version = "v1"
      metadata = concat(
        [{ name = "redisHost", value = var.redis_host }],
        var.redis_password != "" ? [{ name = "redisPassword", value = var.redis_password }] : []
      )
      } : {
      type    = "pubsub.aws.snssqs"
      version = "v1"
      metadata = [
        { name = "region", value = var.aws_region }
      ]
    }

    objectstore = var.backend_profile == "local" ? {
      type    = "bindings.aws.s3"
      version = "v1"
      metadata = [
        { name = "bucket", value = var.aws_s3_bucket },
        { name = "region", value = var.aws_region },
        { name = "endpoint", value = var.local_minio_endpoint },
        { name = "forcePathStyle", value = "true" }
      ]
      } : {
      type    = "bindings.aws.s3"
      version = "v1"
      metadata = [
        { name = "bucket", value = var.aws_s3_bucket },
        { name = "region", value = var.aws_region }
      ]
    }

    secretstore = var.backend_profile == "local" ? {
      type     = "secretstores.kubernetes"
      version  = "v1"
      metadata = []
      } : {
      type    = "secretstores.aws.secretmanager"
      version = "v1"
      metadata = [
        { name = "region", value = var.aws_region }
      ]
    }
  }

  selected_components = {
    for k, v in local.components : k => v if contains(var.enabled_components, k)
  }
}

resource "kubernetes_manifest" "dapr_component" {
  for_each = local.selected_components

  manifest = {
    apiVersion = "dapr.io/v1alpha1"
    kind       = "Component"

    metadata = {
      name      = each.key
      namespace = var.namespace
      labels = {
        "app.kubernetes.io/managed-by" = "terraform"
        "app.kubernetes.io/part-of"    = "pulsefn"
        "pulsefn.dev/dapr-profile"     = var.backend_profile
      }
    }

    spec = {
      type     = each.value.type
      version  = each.value.version
      metadata = each.value.metadata
    }
  }
}
