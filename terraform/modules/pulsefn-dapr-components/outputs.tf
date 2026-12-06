output "component_names" {
  description = "Rendered Dapr component names"
  value       = sort(keys(kubernetes_manifest.dapr_component))
}
