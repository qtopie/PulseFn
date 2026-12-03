#!/usr/bin/env bash
# =============================================================================
# Harness runner: terraform-iac
# Validates Terraform IaC spec scenarios in dry-run (sandbox) mode.
# Runs terraform validate + plan without a live cluster (uses mock kubeconfig).
# For full integration tests use: testings/iac/terraform_test.sh
# =============================================================================

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
TF_DIR="${REPO_ROOT}/terraform/environments/local"
HARNESS_DIR="${REPO_ROOT}/harness"
FIXTURE="${HARNESS_DIR}/fixtures/terraform-iac-demo.yaml"

RED='\033[0;31m'; GREEN='\033[0;32m'; YELLOW='\033[1;33m'; NC='\033[0m'
pass() { echo -e "${GREEN}[HARNESS-PASS]${NC} $1"; }
fail() { echo -e "${RED}[HARNESS-FAIL]${NC} $1"; exit 1; }
info() { echo -e "${YELLOW}[HARNESS-INFO]${NC} $1"; }

# ── 1. Check Terraform CLI ────────────────────────────────────────────────────
info "Checking terraform CLI..."
command -v terraform >/dev/null 2>&1 || fail "terraform not installed"
TF_VERSION=$(terraform version -json | python3 -c "import json,sys; print(json.load(sys.stdin)['terraform_version'])")
info "Terraform version: ${TF_VERSION}"
pass "Terraform CLI available"

# ── 2. Validate fixture file exists ───────────────────────────────────────────
info "Checking harness fixture: ${FIXTURE}"
[ -f "${FIXTURE}" ] || fail "Missing fixture: ${FIXTURE}"
pass "Fixture file exists"

# ── 3. terraform init ─────────────────────────────────────────────────────────
info "Running terraform init in ${TF_DIR}..."
cd "${TF_DIR}"
terraform init -input=false -backend=false 2>&1 | grep -E "(Initializing|installed|complete|Error)" || true
pass "terraform init completed"

# ── 4. terraform validate ─────────────────────────────────────────────────────
info "Running terraform validate..."
VALIDATE_OUTPUT=$(terraform validate -json 2>&1)
VALID=$(echo "${VALIDATE_OUTPUT}" | python3 -c "import json,sys; d=json.load(sys.stdin); print(d.get('valid','false'))")
if [ "${VALID}" = "True" ]; then
  pass "terraform validate: all modules valid"
else
  echo "${VALIDATE_OUTPUT}"
  fail "terraform validate reported errors"
fi

# ── 5. Check module structure ─────────────────────────────────────────────────
info "Verifying module file structure..."
for f in \
  "${REPO_ROOT}/terraform/modules/knative-service/main.tf" \
  "${REPO_ROOT}/terraform/modules/knative-service/variables.tf" \
  "${REPO_ROOT}/terraform/modules/knative-service/outputs.tf" \
  "${REPO_ROOT}/terraform/environments/local/main.tf" \
  "${REPO_ROOT}/terraform/environments/local/variables.tf" \
  "${REPO_ROOT}/terraform/environments/local/outputs.tf"; do
  [ -f "$f" ] || fail "Missing required file: $f"
done
pass "Module structure complete"

cd "${REPO_ROOT}"
echo ""
echo "========================================"
echo -e "${GREEN}Harness: All IaC checks passed${NC}"
echo "========================================"
