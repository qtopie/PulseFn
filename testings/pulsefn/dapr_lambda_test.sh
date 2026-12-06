#!/usr/bin/env bash
# =============================================================================
# PulseFn Dapr Opt-in & AWS Lambda Adapter Acceptance Test Suite
# Spec: specs/modules/pulsefn-dapr-lambda.spec.md
# =============================================================================
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TF_FN_DIR="${REPO_ROOT}/terraform/modules/pulsefn-function"
TF_DAPR_DIR="${REPO_ROOT}/terraform/modules/pulsefn-dapr-components"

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

# SPEC-DAPR-001: Terraform Dapr Opt-in annotations & zero-overhead isolation
TestDapr_TerraformOptIn() {
  cd "${TF_FN_DIR}"
  terraform init -input=false -backend=false >/dev/null
  terraform validate >/dev/null
  grep -q 'dapr.io/enabled' "${TF_FN_DIR}/main.tf"
  grep -q 'variable "dapr"' "${TF_FN_DIR}/variables.tf"
}

# SPEC-DAPR-002: Dapr Component profiles (local vs aws)
TestDapr_ComponentProfiles() {
  cd "${TF_DAPR_DIR}"
  terraform init -input=false -backend=false >/dev/null
  terraform validate >/dev/null
  grep -q 'state.redis' "${TF_DAPR_DIR}/main.tf"
  grep -q 'state.aws.dynamodb' "${TF_DAPR_DIR}/main.tf"
  grep -q 'pubsub.aws.snssqs' "${TF_DAPR_DIR}/main.tf"
  grep -q 'bindings.aws.s3' "${TF_DAPR_DIR}/main.tf"
  grep -q 'secretstores.aws.secretmanager' "${TF_DAPR_DIR}/main.tf"
}

# SPEC-DAPR-003 & SPEC-DAPR-004: Go AWS Lambda Adapter + Runtime API Shim
TestDapr_GoLambdaAdapterAndShim() {
  cd "${REPO_ROOT}"
  go test -v -race ./pkg/pulsefn/lambda/...
}

# SPEC-DAPR-005: Live cluster Knative + Dapr Sidecar integration (skips if Dapr not installed)
TestDapr_LiveClusterIntegration() {
  if ! command -v kubectl >/dev/null 2>&1 || ! kubectl get crd components.dapr.io >/dev/null 2>&1; then
    info "[SKIP] Dapr CRDs not found in cluster; skipping live cluster integration."
    return 0
  fi
  kubectl get pods -n dapr-system -l app.kubernetes.io/part-of=dapr --no-headers | grep -q 'Running'
}

run_test TestDapr_TerraformOptIn
run_test TestDapr_ComponentProfiles
run_test TestDapr_GoLambdaAdapterAndShim
run_test TestDapr_LiveClusterIntegration

echo ""
echo "Summary: ${PASS_COUNT} passed, ${FAIL_COUNT} failed"
[ "${FAIL_COUNT}" -eq 0 ]
