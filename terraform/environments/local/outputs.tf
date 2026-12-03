###############################################################################
# Environment: local — Outputs
###############################################################################

output "deployed_services" {
  description = "Map of deployed Serverless service names to their external URLs."
  value = {
    for name, mod in module.serverless_apps :
    name => mod.service_url
  }
}
