#!/usr/bin/env bash
# =============================================================================
# Terraform IaC Acceptance Test Suite
# Spec: specs/modules/terraform-iac.spec.md
# =============================================================================
# Usage:
#   ./testings/iac/terraform_test.sh [TEST_NAME]
#
# Environment Variables:
#   KUBECONFIG          Path to kubeconfig (default: ~/.kube/config)
#   TF_DIR              Terraform root module dir (default: terraform/environments/local)
#   TF_TIMEOUT          Max seconds to wait for resources to be Ready (default: 120)
#   SKIP_DESTROY        Set to "1" to skip TestTerraform_Destroy (useful for dev iteration)
# =============================================================================

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TF_DIR="${TF_DIR:-${REPO_ROOT}/terraform/environments/local}"
KUBECONFIG="${KUBECONFIG:-${HOME}/.kube/config}"
TF_TIMEOUT="${TF_TIMEOUT:-120}"
SKIP_DESTROY="${SKIP_DESTROY:-0}"

# ── Color helpers ─────────────────────────────────────────────────────────────
RED='\033[0;31m'; GREEN='\033[0;32m'; YELLOW='\033[1;33m'; NC='\033[0m'
pass() { echo -e "${GREEN}[PASS]${NC} $1"; }
fail() { echo -e "${RED}[FAIL]${NC} $1"; FAIL_COUNT=$((FAIL_COUNT+1)); }
info() { echo -e "${YELLOW}[INFO]${NC} $1"; }

PASS_COUNT=0
FAIL_COUNT=0

run_test() {
  local name="$1"
  info "▶ Running ${name} ..."
  if "$name"; then
    pass "${name}"
    PASS_COUNT=$((PASS_COUNT+1))
  else
    fail "${name}"
  fi
}

# ── Prerequisites ─────────────────────────────────────────────────────────────
check_prerequisites() {
  info "Checking prerequisites..."
  command -v terraform >/dev/null 2>&1 || { echo "terraform not found"; exit 1; }
  command -v kubectl   >/dev/null 2>&1 || { echo "kubectl not found"; exit 1; }
  [ -f "${KUBECONFIG}" ] || { echo "KUBECONFIG not found: ${KUBECONFIG}"; exit 1; }
  kubectl get ns default >/dev/null 2>&1 || { echo "Cannot reach cluster"; exit 1; }
}

# ── SPEC-IAC-001: Init & Validate ────────────────────────────────────────────
TestTerraform_InitAndValidate() {
  info "[SPEC-IAC-001] terraform init + validate"
  cd "${TF_DIR}"

  # Init (suppress provider download noise)
  terraform init -input=false -upgrade 2>&1 | tail -5

  # Validate — must exit 0
  terraform validate -json | python3 -c "
import json, sys
result = json.load(sys.stdin)
if not result.get('valid'):
  print('Validation errors:', result.get('diagnostics'))
  sys.exit(1)
print('Validation: OK')
"
  cd "${REPO_ROOT}"
}

# ── SPEC-IAC-002: Apply & Ready ───────────────────────────────────────────────
TestTerraform_ApplyAndReady() {
  info "[SPEC-IAC-002] terraform apply & ksvc Ready"
  cd "${TF_DIR}"

  terraform apply -auto-approve -input=false 2>&1 | tail -20

  info "Waiting up to ${TF_TIMEOUT}s for ksvc demo-iac-service to be Ready..."
  local deadline=$((SECONDS + TF_TIMEOUT))
  while [ $SECONDS -lt $deadline ]; do
    local ready
    ready=$(kubectl get ksvc demo-iac-service -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null || echo "")
    if [ "${ready}" = "True" ]; then
      local url
      url=$(kubectl get ksvc demo-iac-service -o jsonpath='{.status.url}')
      info "Service URL: ${url}"
      [ -n "${url}" ] || { echo "status.url is empty"; cd "${REPO_ROOT}"; return 1; }
      cd "${REPO_ROOT}"
      return 0
    fi
    sleep 5
  done

  echo "Timeout waiting for ksvc Ready"
  cd "${REPO_ROOT}"
  return 1
}

# ── SPEC-IAC-003: Idempotency ─────────────────────────────────────────────────
TestTerraform_Idempotency() {
  info "[SPEC-IAC-003] terraform plan -detailed-exitcode (expect exit 0 = no changes)"
  cd "${TF_DIR}"

  # exit code 0 = no changes, exit code 2 = changes present (fail)
  set +e
  terraform plan -detailed-exitcode -input=false 2>&1 | tail -10
  local exit_code=$?
  set -e

  cd "${REPO_ROOT}"
  if [ "${exit_code}" -eq 0 ]; then
    return 0
  else
    echo "terraform plan returned exit code ${exit_code} (expected 0 = no changes)"
    return 1
  fi
}

# ── SPEC-IAC-004: Destroy ─────────────────────────────────────────────────────
TestTerraform_Destroy() {
  if [ "${SKIP_DESTROY}" = "1" ]; then
    info "[SPEC-IAC-004] SKIPPED (SKIP_DESTROY=1)"
    return 0
  fi
  info "[SPEC-IAC-004] terraform destroy & confirm resource cleanup"
  cd "${TF_DIR}"

  terraform destroy -auto-approve -input=false 2>&1 | tail -10

  # Confirm ksvc is gone
  sleep 5
  local remaining
  remaining=$(kubectl get ksvc demo-iac-service 2>&1 || true)
  if echo "${remaining}" | grep -q "not found"; then
    info "Resource demo-iac-service confirmed deleted."
    cd "${REPO_ROOT}"
    return 0
  else
    echo "Resource still present after destroy: ${remaining}"
    cd "${REPO_ROOT}"
    return 1
  fi
}

# ── Main ──────────────────────────────────────────────────────────────────────
main() {
  check_prerequisites

  if [ $# -gt 0 ]; then
    run_test "$1"
  else
    run_test TestTerraform_InitAndValidate
    run_test TestTerraform_ApplyAndReady
    run_test TestTerraform_Idempotency
    run_test TestTerraform_Destroy
  fi

  echo ""
  echo "========================================"
  echo -e "Results: ${GREEN}${PASS_COUNT} passed${NC}, ${RED}${FAIL_COUNT} failed${NC}"
  echo "========================================"
  [ "${FAIL_COUNT}" -eq 0 ]
}

main "$@"
