###############################################################################
# Module: pulsefn-function — Outputs
###############################################################################

output "function_name" {
  description = "Deployed PulseFn function name"
  value       = var.name
}

output "mode" {
  description = "Execution mode (sync or async)"
  value       = var.mode
}

output "endpoint" {
  description = "Knative Service URL (only populated when mode = 'sync')"
  value       = var.mode == "sync" ? try(kubernetes_manifest.knative_service[0].object.status.url, "pending") : ""
}
