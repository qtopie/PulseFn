#!/usr/bin/env bash
# =============================================================================
# PulseFn ControlPlane Persistence Acceptance Test Suite
# Spec: specs/modules/pulsefn-controlplane-store.spec.md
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

# SPEC-CP-001: SQLite persistence & restart recovery
TestCP_SQLitePersistence() {
  cd "${REPO_ROOT}"
  go test -v -race ./cmd/controlplane/... || return 1
}

# SPEC-CP-002: CGO_ENABLED=0 static build & Helm persistence rendering
TestCP_StaticBuildAndHelmPersistence() {
  cd "${REPO_ROOT}"
  local tmpbin
  tmpbin="$(mktemp)"
  trap "rm -f ${tmpbin}" RETURN

  CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o "${tmpbin}" ./cmd/controlplane || return 1

  local helm_cmd
  helm_cmd="$(resolve_helm)"
  if [ -n "${helm_cmd}" ]; then
    local rendered
    rendered="$(${helm_cmd} template pulsefn "${CHART_DIR}" -n pulsefn-workloads \
      --set controlplane.enabled=true \
      --set controlplane.persistence.enabled=true)"
    echo "${rendered}" | grep -q 'kind: PersistentVolumeClaim' || return 1
    echo "${rendered}" | grep -q 'CONTROLPLANE_DB_DSN' || return 1
  fi
}

run_test TestCP_SQLitePersistence
run_test TestCP_StaticBuildAndHelmPersistence

echo ""
echo "Summary: ${PASS_COUNT} passed, ${FAIL_COUNT} failed"
[ "${FAIL_COUNT}" -eq 0 ]
