###############################################################################
# Module: knative-service — Outputs
###############################################################################

output "service_name" {
  description = "Name of the created Knative Service."
  value       = kubernetes_manifest.ksvc.manifest.metadata.name
}

output "service_url" {
  description = "External URL assigned to the Knative Service (populated after Ready)."
  value       = try(kubernetes_manifest.ksvc.object.status.url, "")
}
