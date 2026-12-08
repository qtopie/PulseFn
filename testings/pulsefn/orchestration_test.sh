#!/usr/bin/env bash
# =============================================================================
# PulseFn ControlPlane & Step Functions Orchestration Acceptance Test Suite
# Spec: specs/modules/pulsefn-orchestration.spec.md
# =============================================================================
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"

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

TestOrch_WorkflowPackage() {
  cd "${REPO_ROOT}"
  go test -v -race ./pkg/workflow/...
}

TestOrch_StepFunctionsEngine() {
  cd "${REPO_ROOT}"
  go test -v -race ./cmd/orchestration/...
}

TestOrch_ControlPlaneServer() {
  cd "${REPO_ROOT}"
  go test -v -race ./cmd/controlplane/...
}

run_test TestOrch_WorkflowPackage
run_test TestOrch_StepFunctionsEngine
run_test TestOrch_ControlPlaneServer

echo ""
echo "Summary: ${PASS_COUNT} passed, ${FAIL_COUNT} failed"
[ "${FAIL_COUNT}" -eq 0 ]
