#!/usr/bin/env bash
# =============================================================================
# PulseFn Traffic Splitting & Developer CLI Acceptance Test Suite
# Spec: specs/modules/pulsefn-traffic-dev.spec.md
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

TestTD_ControlPlaneAndHelmTraffic() {
  cd "${REPO_ROOT}"
  go test -v -race ./cmd/controlplane/... || return 1

  local helm_cmd tmpdir
  helm_cmd="$(resolve_helm)"
  if [ -n "${helm_cmd}" ]; then
    tmpdir="$(mktemp -d)"
    trap "rm -rf ${tmpdir}" RETURN
    cat <<'EOF' > "${tmpdir}/traffic-values.yaml"
functions:
  canary-fn:
    mode: sync
    image: pulsefn/canary:v2
    traffic:
      - revisionName: canary-fn-00001
        percent: 90
        tag: stable
      - latestRevision: true
        percent: 10
        tag: canary
EOF
    local rendered
    rendered="$(${helm_cmd} template pulsefn "${CHART_DIR}" -n pulsefn-workloads -f "${tmpdir}/traffic-values.yaml")"
    echo "${rendered}" | grep -q 'revisionName: canary-fn-00001' || return 1
    echo "${rendered}" | grep -q 'percent: 90' || return 1
    echo "${rendered}" | grep -q 'tag: canary' || return 1
  fi
}

TestTD_DeveloperCLI() {
  cd "${REPO_ROOT}"
  go test -v -race ./cmd/pulsefn/... || return 1
}

run_test TestTD_ControlPlaneAndHelmTraffic
run_test TestTD_DeveloperCLI

echo ""
echo "Summary: ${PASS_COUNT} passed, ${FAIL_COUNT} failed"
[ "${FAIL_COUNT}" -eq 0 ]
