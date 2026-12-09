#!/usr/bin/env bash
# =============================================================================
# PulseFn P0 Security, Concurrency & Build Hardening Acceptance Test Suite
# Spec: specs/modules/pulsefn-p0-hardening.spec.md
# =============================================================================
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
CHART_DIR="${REPO_ROOT}/charts/pulsefn"

RED='\033[0;31m'; GREEN='\033[0;32m'; YELLOW='\033[1;33m'; NC='\033[0m'
pass() { echo -e "${GREEN}[PASS]${NC} $1"; }
fail() { echo -e "${RED}[FAIL]${NC} $1"; FAIL_COUNT=$((FAIL_COUNT+1)); }
info() { echo -e "${YELLOW}[INFO]${NC} $1"; }

PASS_COUNT=0
FAIL_COUNT=0

resolve_helm() {
  if command -v helm >/dev/null 2>&1; then
    echo "helm"
  elif command -v microk8s >/dev/null 2>&1 && microk8s helm3 version >/dev/null 2>&1; then
    echo "microk8s helm3"
  else
    echo ""
  fi
}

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

# SPEC-SEC-001 & SPEC-SEC-002: AuthMiddleware, SSRF guard, TaskToken redaction, Dapr ETag
TestSec_GoHardeningSuite() {
  cd "${REPO_ROOT}"
  go test -v -race ./pkg/pulsefn/... ./pkg/workflow/... ./cmd/orchestration/... ./cmd/controlplane/... || return 1
}

# SPEC-SEC-003: Dockerfile Go version alignment + Helm secretKeyRef, NetworkPolicy & securityContext
TestSec_DockerfileAndHelmBaseline() {
  cd "${REPO_ROOT}"
  grep -q 'golang:1.26-alpine' "${REPO_ROOT}/cmd/orchestration/Dockerfile" || return 1
  grep -q 'golang:1.26-alpine' "${REPO_ROOT}/cmd/mcp-gateway/Dockerfile" || return 1
  grep -q 'golang:1.26-alpine' "${REPO_ROOT}/cmd/controlplane/Dockerfile" || return 1

  local helm_cmd
  helm_cmd="$(resolve_helm)"
  if [ -n "${helm_cmd}" ]; then
    local rendered
    rendered="$(${helm_cmd} template pulsefn "${CHART_DIR}" -n pulsefn-workloads \
      --set isolation.networkPolicy.enabled=true \
      --set controlplane.enabled=true \
      --set orchestration.enabled=true \
      --set daprComponents.enabled=true \
      --set daprComponents.redis.secretName=redis-auth)"
    echo "${rendered}" | grep -q 'kind: NetworkPolicy' || return 1
    echo "${rendered}" | grep -q 'secretKeyRef:' || return 1
    echo "${rendered}" | grep -q 'runAsNonRoot: true' || return 1
  fi
}

run_test TestSec_GoHardeningSuite
run_test TestSec_DockerfileAndHelmBaseline

echo ""
echo "Summary: ${PASS_COUNT} passed, ${FAIL_COUNT} failed"
[ "${FAIL_COUNT}" -eq 0 ]
