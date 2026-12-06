###############################################################################
# Module: pulsefn-function — Input Variables
###############################################################################

variable "name" {
  description = "Function name (must be a valid Kubernetes DNS label)"
  type        = string
}

variable "namespace" {
  description = "Target Kubernetes namespace"
  type        = string
  default     = "pulsefn-workloads"
}

variable "mode" {
  description = "Execution mode: 'sync' (Knative Service) or 'async' (KEDA ScaledJob)"
  type        = string
  default     = "sync"

  validation {
    condition     = contains(["sync", "async"], var.mode)
    error_message = "mode must be either 'sync' or 'async'."
  }
}

variable "image" {
  description = "Standard OCI container image"
  type        = string
}

variable "image_pull_policy" {
  description = "Container image pull policy (IfNotPresent, Always, Never)"
  type        = string
  default     = "IfNotPresent"
}

variable "port" {
  description = "HTTP container port (used when mode = 'sync')"
  type        = number
  default     = 8080
}

variable "min_scale" {
  description = "Minimum scale replicas (0 enables Scale-to-Zero)"
  type        = number
  default     = 0
}

variable "max_scale" {
  description = "Maximum scale replicas"
  type        = number
  default     = 10
}

variable "target_concurrency" {
  description = "Target concurrent requests per pod (mode = 'sync')"
  type        = number
  default     = 10
}

variable "timeout_seconds" {
  description = "Execution timeout in seconds"
  type        = number
  default     = 300
}

variable "labels" {
  description = "Custom labels (e.g. optional mcp.pulsefn.dev/enabled = 'true')"
  type        = map(string)
  default     = {}
}

variable "env" {
  description = "Environment variables injected into the function container"
  type        = map(string)
  default     = {}
}

variable "runtime_class_name" {
  description = "Optional Kubernetes RuntimeClass for sandboxing (e.g. 'gvisor' or 'kata')"
  type        = string
  default     = ""
}

variable "priority_class_name" {
  description = "Optional PriorityClass name for workload isolation"
  type        = string
  default     = ""
}

variable "node_selector" {
  description = "Node selector for isolating workloads (e.g. TKE Super Node or dedicated pool)"
  type        = map(string)
  default     = {}
}

variable "tolerations" {
  description = "Pod tolerations for tainted dedicated FaaS node pools"
  type = list(object({
    key      = string
    operator = string
    value    = optional(string)
    effect   = string
  }))
  default = []
}

variable "resources_requests_cpu" {
  type    = string
  default = "100m"
}

variable "resources_requests_memory" {
  type    = string
  default = "128Mi"
}

variable "resources_limits_cpu" {
  type    = string
  default = "500m"
}

variable "resources_limits_memory" {
  type    = string
  default = "512Mi"
}

variable "async_backoff_limit" {
  description = "Retry backoff limit for async ScaledJob"
  type        = number
  default     = 2
}

variable "async_triggers" {
  description = "KEDA triggers list (used when mode = 'async')"
  type = list(object({
    type     = string
    metadata = map(string)
    authenticationRef = optional(object({
      name = string
    }))
  }))
  default = []
}

variable "dapr" {
  description = "Optional Dapr sidecar opt-in configuration (disabled by default for zero sidecar overhead)"
  type = object({
    enabled            = optional(bool, false)
    app_id             = optional(string, "")
    app_port           = optional(number, 0)
    app_protocol       = optional(string, "http")
    log_level          = optional(string, "info")
    enable_api_logging = optional(bool, false)
  })
  default = {
    enabled = false
  }
}
