###############################################################################
# Module: knative-service — Input Variables
###############################################################################

variable "name" {
  type        = string
  description = "Name of the Knative Service (ksvc) resource."
}

variable "namespace" {
  type        = string
  description = "Kubernetes namespace where the ksvc is created."
  default     = "default"
}

variable "image" {
  type        = string
  description = "OCI image reference for the workload container."
}

variable "port" {
  type        = number
  description = "Container port the application listens on."
  default     = 8080
}

variable "command" {
  type        = list(string)
  description = "Optional command override for the container entrypoint."
  default     = []
}

variable "min_scale" {
  type        = number
  description = "Minimum number of Pod replicas (0 enables scale-to-zero)."
  default     = 0
}

variable "max_scale" {
  type        = number
  description = "Maximum number of Pod replicas the autoscaler can reach."
  default     = 5
}

variable "target_concurrency" {
  type        = number
  description = "Target number of concurrent requests per Pod instance."
  default     = 10
}

variable "scale_to_zero_retention" {
  type        = string
  description = "Duration to retain Pods after traffic drops to zero before scaling to 0."
  default     = "30s"
}

variable "timeout_seconds" {
  type        = number
  description = "Maximum seconds a request may be in-flight before timeout."
  default     = 120
}

variable "resources_requests_cpu" {
  type    = string
  default = "20m"
}

variable "resources_requests_memory" {
  type    = string
  default = "32Mi"
}

variable "resources_limits_cpu" {
  type    = string
  default = "100m"
}

variable "resources_limits_memory" {
  type    = string
  default = "64Mi"
}

variable "extra_labels" {
  type        = map(string)
  description = "Additional labels to attach to the ksvc metadata."
  default     = {}
}
