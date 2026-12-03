###############################################################################
# Environment: local — Input Variables
###############################################################################

variable "kubeconfig_path" {
  type        = string
  description = "Absolute path to the kubeconfig file for the target cluster."
  default     = "~/.kube/config"
}

variable "kubeconfig_context" {
  type        = string
  description = "Kubeconfig context to use (empty = use current-context)."
  default     = ""
}

variable "apps" {
  description = "Map of Serverless applications to deploy. Key = service name."
  type = map(object({
    namespace          = optional(string, "default")
    image              = string
    command            = optional(list(string), [])
    port               = optional(number, 8080)
    min_scale          = optional(number, 0)
    target_concurrency = optional(number, 10)
  }))
  default = {
    demo-iac-service = {
      image   = "docker.io/library/busybox:latest"
      command = ["sh", "-c", "trap 'exit 0' TERM; echo 'Hello from Terraform IaC Serverless!' > /tmp/index.html && busybox httpd -f -p 8080 -h /tmp"]
    }
  }
}
