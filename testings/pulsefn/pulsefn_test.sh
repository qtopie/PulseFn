#!/usr/bin/env bash
# =============================================================================
# PulseFn Acceptance Test Suite
# Spec: specs/modules/pulsefn-faas.spec.md
# =============================================================================
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TF_DIR="${REPO_ROOT}/terraform/environments/pulsefn-local"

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

# SPEC-PFN-001: Terraform dual-mode validation
TestPulseFn_TerraformDualMode() {
  cd "${TF_DIR}"
  terraform init -input=false -backend=false >/dev/null
  terraform validate >/dev/null
  grep -q 'serving.knative.dev/v1' "${REPO_ROOT}/terraform/modules/pulsefn-function/main.tf"
  grep -q 'keda.sh/v1alpha1' "${REPO_ROOT}/terraform/modules/pulsefn-function/main.tf"
}

# SPEC-PFN-002 & SPEC-PFN-004: Go runtime base + optional MCP gateway tests
TestPulseFn_GoRuntimeAndMCPGateway() {
  cd "${REPO_ROOT}"
  go test -v ./pkg/pulsefn/... ./cmd/mcp-gateway/... ./cmd/pulsefn/...
}

# SPEC-PFN-003: Async Job Probe contract (success=0, failure!=0)
TestPulseFn_AsyncJobProbe() {
  cd "${REPO_ROOT}"
  local out
  out=$(TARGET_REPO="cloudnative-devops" PIPELINE_CMD="echo ok" go run ./examples/async-job-probe)
  echo "${out}" | grep -q '"status":"passed"'

  if TARGET_REPO="cloudnative-devops" PIPELINE_CMD="exit 2" go run ./examples/async-job-probe >/dev/null 2>&1; then
    echo "Expected non-zero exit code for failing command"
    return 1
  fi
}

# SPEC-PFN-005: Isolation policy verification
TestPulseFn_IsolationPolicy() {
  local main_tf="${TF_DIR}/main.tf"
  grep -q 'ResourceQuota' "${main_tf}"
  grep -q 'LimitRange' "${main_tf}"
  grep -q 'PriorityClass' "${main_tf}"
}

run_test TestPulseFn_TerraformDualMode
run_test TestPulseFn_GoRuntimeAndMCPGateway
run_test TestPulseFn_AsyncJobProbe
run_test TestPulseFn_IsolationPolicy

echo ""
echo "Summary: ${PASS_COUNT} passed, ${FAIL_COUNT} failed"
[ "${FAIL_COUNT}" -eq 0 ]
