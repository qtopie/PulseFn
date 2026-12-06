###############################################################################
# Environment: pulsefn-local — Input Variables
###############################################################################

variable "kubeconfig_path" {
  description = "Path to kubeconfig"
  type        = string
  default     = "~/.kube/config"
}

variable "kubeconfig_context" {
  description = "Kubeconfig context"
  type        = string
  default     = ""
}

variable "workload_namespace" {
  description = "Isolated namespace for PulseFn workloads"
  type        = string
  default     = "pulsefn-workloads"
}

variable "functions" {
  description = "Map of PulseFn functions (sync or async)"
  type = map(object({
    mode               = optional(string, "sync")
    image              = string
    port               = optional(number, 8080)
    min_scale          = optional(number, 0)
    max_scale          = optional(number, 10)
    target_concurrency = optional(number, 10)
    labels             = optional(map(string), {})
    env                = optional(map(string), {})
    runtime_class_name = optional(string, "")
    node_selector      = optional(map(string), {})
    async_triggers = optional(list(object({
      type     = string
      metadata = map(string)
      authenticationRef = optional(object({
        name = string
      }))
    })), [])
  }))
  default = {
    "sync-http-probe" = {
      mode      = "sync"
      image     = "pulsefn/sync-http-probe:latest"
      port      = 8080
      min_scale = 0
      labels = {
        "mcp.pulsefn.dev/enabled" = "true"
        "mcp.pulsefn.dev/tool"    = "ping"
      }
    }
    "async-job-probe" = {
      mode      = "async"
      image     = "pulsefn/async-job-probe:latest"
      max_scale = 5
      async_triggers = [
        {
          type = "nats-jetstream"
          metadata = {
            natsServerMonitoringEndpoint = "nats.pulsefn-system:8222"
            stream                       = "pulsefn-jobs"
            consumer                     = "async-job-probe"
          }
        }
      ]
    }
  }
}
