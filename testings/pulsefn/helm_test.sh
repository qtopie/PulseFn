#!/usr/bin/env bash
# =============================================================================
# PulseFn Helm Chart Acceptance Test Suite
# Spec: specs/modules/pulsefn-helm.spec.md
# =============================================================================
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
CHART_DIR="${REPO_ROOT}/charts/pulsefn"
FIXTURE="${REPO_ROOT}/harness/fixtures/pulsefn-helm-demo.yaml"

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

HELM_CMD="$(resolve_helm)"
if [ -z "${HELM_CMD}" ]; then
  echo -e "${RED}[ERROR]${NC} Neither 'helm' nor 'microk8s helm3' is available."
  exit 1
fi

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

# SPEC-HELM-001: Helm Lint & Dual-Mode + Dapr Opt-in Template Rendering
TestHelm_DualModeAndDaprTemplate() {
  ${HELM_CMD} lint "${CHART_DIR}" -f "${FIXTURE}" >/dev/null
  local rendered
  rendered="$(${HELM_CMD} template pulsefn "${CHART_DIR}" -n pulsefn-workloads -f "${FIXTURE}")"
  echo "${rendered}" | grep -q 'kind: Service'
  echo "${rendered}" | grep -q 'apiVersion: serving.knative.dev/v1'
  echo "${rendered}" | grep -q 'dapr.io/metrics-port: "9190"'
  echo "${rendered}" | grep -q 'kind: ScaledJob'
  echo "${rendered}" | grep -q 'apiVersion: keda.sh/v1alpha1'
  echo "${rendered}" | grep -q 'kind: Deployment'
}

# SPEC-HELM-002: Multi-Cluster Presets (MicroK8s & Rancher Restricted Permissions + AWS Dapr)
TestHelm_ProfilesAndRancherMode() {
  local microk8s_out
  microk8s_out="$(${HELM_CMD} template pulsefn "${CHART_DIR}" -n pulsefn-workloads -f "${CHART_DIR}/values-microk8s.yaml")"
  echo "${microk8s_out}" | grep -q 'imagePullPolicy: Never'

  local rancher_aws_out
  rancher_aws_out="$(${HELM_CMD} template pulsefn "${CHART_DIR}" -n pulsefn-workloads \
    --set isolation.createPriorityClass=false \
    --set daprComponents.enabled=true \
    --set daprComponents.profile=aws \
    --set daprComponents.aws.region=us-west-2)"
  if echo "${rancher_aws_out}" | grep -q 'kind: PriorityClass'; then
    return 1
  fi
  echo "${rancher_aws_out}" | grep -q 'type: state.aws.dynamodb'
  echo "${rancher_aws_out}" | grep -q 'type: pubsub.aws.snssqs'
  echo "${rancher_aws_out}" | grep -q 'type: bindings.aws.s3'
  echo "${rancher_aws_out}" | grep -q 'type: secretstores.aws.secretmanager'
}

# SPEC-HELM-003: cmd/pulsefn render -format helm & helm package
TestHelm_PackageAndCLIRender() {
  local tmpdir
  tmpdir="$(mktemp -d)"
  trap "rm -rf ${tmpdir}" RETURN

  cd "${REPO_ROOT}"
  cat <<'EOF' > "${tmpdir}/faas.json"
{
  "name": "helm-cli-probe",
  "mode": "sync",
  "image": "pulsefn/sync-http-probe:latest",
  "port": 8080,
  "dapr": {
    "enabled": true,
    "app_id": "helm-cli-probe"
  }
}
EOF

  go run ./cmd/pulsefn render -f "${tmpdir}/faas.json" -format helm > "${tmpdir}/generated-values.yaml"
  local cli_rendered
  cli_rendered="$(${HELM_CMD} template pulsefn "${CHART_DIR}" -n pulsefn-workloads -f "${tmpdir}/generated-values.yaml")"
  echo "${cli_rendered}" | grep -q 'name: helm-cli-probe'
  echo "${cli_rendered}" | grep -q 'dapr.io/enabled: "true"'

  ${HELM_CMD} package "${CHART_DIR}" -d "${tmpdir}" >/dev/null
  ls "${tmpdir}"/pulsefn-*.tgz >/dev/null 2>&1
}

run_test TestHelm_DualModeAndDaprTemplate
run_test TestHelm_ProfilesAndRancherMode
run_test TestHelm_PackageAndCLIRender

echo ""
echo "Summary: ${PASS_COUNT} passed, ${FAIL_COUNT} failed"
[ "${FAIL_COUNT}" -eq 0 ]
