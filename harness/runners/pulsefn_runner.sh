#!/usr/bin/env bash
# =============================================================================
# Harness runner: pulsefn
# Validates PulseFn spec scenarios in sandbox mode (no live cluster required):
#   1. Fixture & module structure check
#   2. Terraform validate on terraform/environments/pulsefn-local
#   3. Go unit tests (pkg/pulsefn, cmd/mcp-gateway, cmd/pulsefn, examples)
# =============================================================================

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TF_DIR="${REPO_ROOT}/terraform/environments/pulsefn-local"
FIXTURE="${REPO_ROOT}/harness/fixtures/pulsefn-demo.yaml"

RED='\033[0;31m'; GREEN='\033[0;32m'; YELLOW='\033[1;33m'; NC='\033[0m'
pass() { echo -e "${GREEN}[HARNESS-PASS]${NC} $1"; }
fail() { echo -e "${RED}[HARNESS-FAIL]${NC} $1"; exit 1; }
info() { echo -e "${YELLOW}[HARNESS-INFO]${NC} $1"; }

# 1. Fixture check
[ -f "${FIXTURE}" ] || fail "Missing fixture: ${FIXTURE}"
[ -f "${REPO_ROOT}/harness/fixtures/pulsefn-dapr-lambda-demo.yaml" ] || fail "Missing Dapr/Lambda fixture"
[ -f "${REPO_ROOT}/harness/fixtures/pulsefn-helm-demo.yaml" ] || fail "Missing Helm fixture"
[ -f "${REPO_ROOT}/harness/fixtures/pulsefn-workflow-demo.json" ] || fail "Missing Workflow fixture"
[ -f "${REPO_ROOT}/harness/fixtures/pulsefn-knfunc-f.yaml" ] || fail "Missing Knative Function f.yaml fixture"
pass "PulseFn fixtures exist"

# 2. Terraform module & environment validation
for f in \
  "${REPO_ROOT}/terraform/modules/pulsefn-function/main.tf" \
  "${REPO_ROOT}/terraform/modules/pulsefn-function/variables.tf" \
  "${REPO_ROOT}/terraform/modules/pulsefn-function/outputs.tf" \
  "${REPO_ROOT}/terraform/modules/pulsefn-dapr-components/main.tf" \
  "${REPO_ROOT}/terraform/modules/pulsefn-dapr-components/variables.tf" \
  "${REPO_ROOT}/terraform/modules/pulsefn-dapr-components/outputs.tf" \
  "${TF_DIR}/main.tf" \
  "${TF_DIR}/variables.tf" \
  "${TF_DIR}/outputs.tf"; do
  [ -f "$f" ] || fail "Missing required Terraform file: $f"
done
pass "PulseFn Terraform module structure complete"

if command -v terraform >/dev/null 2>&1; then
  info "Running terraform init & validate in ${TF_DIR}..."
  cd "${TF_DIR}"
  terraform init -input=false -backend=false >/dev/null
  VALIDATE_OUTPUT=$(terraform validate -json 2>&1)
  VALID=$(echo "${VALIDATE_OUTPUT}" | python3 -c "import json,sys; d=json.load(sys.stdin); print(d.get('valid','false'))")
  if [ "${VALID}" = "True" ]; then
    pass "PulseFn terraform validate passed"
  else
    echo "${VALIDATE_OUTPUT}"
    fail "PulseFn terraform validate failed"
  fi
  cd "${REPO_ROOT}"
fi

# 3. Helm Chart lint & template check (standalone, zero Terraform dependency)
CHART_DIR="${REPO_ROOT}/charts/pulsefn"
[ -f "${CHART_DIR}/Chart.yaml" ] || fail "Missing Helm Chart: ${CHART_DIR}/Chart.yaml"
HELM_CMD=""
if command -v helm >/dev/null 2>&1; then
  HELM_CMD="helm"
elif command -v microk8s >/dev/null 2>&1 && microk8s helm3 version >/dev/null 2>&1; then
  HELM_CMD="microk8s helm3"
fi
if [ -n "${HELM_CMD}" ]; then
  info "Running Helm lint on ${CHART_DIR}..."
  ${HELM_CMD} lint "${CHART_DIR}" -f "${REPO_ROOT}/harness/fixtures/pulsefn-helm-demo.yaml" >/dev/null
  pass "PulseFn Helm Chart lint passed"
else
  info "Helm CLI not found; skipping helm lint"
fi

# 4. Go unit tests
if [ -f "${REPO_ROOT}/go.mod" ] && command -v go >/dev/null 2>&1; then
  info "Running Go tests for PulseFn..."
  cd "${REPO_ROOT}"
  go test -race ./...
  pass "PulseFn Go unit tests passed"
fi

echo ""
echo "========================================"
echo -e "${GREEN}Harness: All PulseFn checks passed${NC}"
echo "========================================"
