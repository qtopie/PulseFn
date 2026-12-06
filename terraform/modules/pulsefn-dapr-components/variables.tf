###############################################################################
# Module: pulsefn-dapr-components — Input Variables
###############################################################################

variable "namespace" {
  description = "Target Kubernetes namespace for Dapr components"
  type        = string
  default     = "pulsefn-workloads"
}

variable "backend_profile" {
  description = "Infrastructure profile: 'local' (Redis/NATS/MinIO/K8s) or 'aws' (DynamoDB/SNS-SQS/S3/SecretsManager)"
  type        = string
  default     = "local"

  validation {
    condition     = contains(["local", "aws"], var.backend_profile)
    error_message = "backend_profile must be either 'local' or 'aws'."
  }
}

variable "enabled_components" {
  description = "Set of standard Dapr component names to render"
  type        = set(string)
  default     = ["statestore", "pubsub", "secretstore"]
}

variable "redis_host" {
  description = "Redis host:port for local statestore/pubsub"
  type        = string
  default     = "redis.pulsefn-system.svc.cluster.local:6379"
}

variable "redis_password" {
  description = "Optional Redis password for local profile"
  type        = string
  default     = ""
  sensitive   = true
}

variable "aws_region" {
  description = "AWS region for 'aws' backend_profile"
  type        = string
  default     = "us-east-1"
}

variable "aws_dynamodb_table" {
  description = "DynamoDB table name for aws statestore"
  type        = string
  default     = "pulsefn-state"
}

variable "aws_s3_bucket" {
  description = "S3 bucket name (or MinIO bucket for local objectstore)"
  type        = string
  default     = "pulsefn-objects"
}

variable "local_minio_endpoint" {
  description = "MinIO endpoint for local S3-compatible objectstore"
  type        = string
  default     = "http://minio.pulsefn-system.svc.cluster.local:9000"
}
