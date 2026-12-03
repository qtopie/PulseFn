###############################################################################
# Environment: pulsefn-local — Outputs
###############################################################################

output "pulsefn_functions" {
  description = "Summary of declared PulseFn functions"
  value = {
    for k, m in module.pulsefn_functions : k => {
      mode     = m.mode
      endpoint = m.endpoint
    }
  }
}
