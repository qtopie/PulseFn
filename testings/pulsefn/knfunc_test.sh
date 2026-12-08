#!/usr/bin/env bash
# =============================================================================
# PulseFn First-Class Knative Functions Acceptance Test Suite
# Spec: specs/modules/pulsefn-knfunc.spec.md
# =============================================================================
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
FIXTURE="${REPO_ROOT}/harness/fixtures/pulsefn-knfunc-f.yaml"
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

# SPEC-KNFN-001: f.yaml / func.yaml native parsing + Helm rendering
TestKnFunc_ManifestAndHelmRender() {
  cd "${REPO_ROOT}"
  go test -v -race ./cmd/pulsefn/... || return 1

  local tmpdir helm_cmd
  tmpdir="$(mktemp -d)"
  trap "rm -rf ${tmpdir}" RETURN

  go run ./cmd/pulsefn validate -f "${FIXTURE}" >/dev/null
  go run ./cmd/pulsefn render -f "${FIXTURE}" -format helm > "${tmpdir}/values.yaml"

  grep -q 'order-knative-fn' "${tmpdir}/values.yaml"
  grep -q 'maxScale: 15' "${tmpdir}/values.yaml"
  grep -q 'targetConcurrency: 20' "${tmpdir}/values.yaml"

  helm_cmd="$(resolve_helm)"
  if [ -n "${helm_cmd}" ]; then
    ${helm_cmd} template knfn "${CHART_DIR}" -n pulsefn-workloads -f "${tmpdir}/values.yaml" | grep -q 'kind: Service'
  fi
}

# SPEC-KNFN-002: pkg/pulsefn/knfunc CloudEvents adapter
TestKnFunc_CloudEventsAdapter() {
  cd "${REPO_ROOT}"
  go test -v -race ./pkg/pulsefn/knfunc/...
}

# SPEC-KNFN-003: cmd/orchestration CloudEvents Task delivery
TestKnFunc_OrchestrationCloudEvents() {
  cd "${REPO_ROOT}"
  go test -v -race ./cmd/orchestration/...
}

run_test TestKnFunc_ManifestAndHelmRender
run_test TestKnFunc_CloudEventsAdapter
run_test TestKnFunc_OrchestrationCloudEvents

echo ""
echo "Summary: ${PASS_COUNT} passed, ${FAIL_COUNT} failed"
[ "${FAIL_COUNT}" -eq 0 ]
