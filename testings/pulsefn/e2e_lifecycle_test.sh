#!/usr/bin/env bash
# =============================================================================
# PulseFn Full Dev-to-Production Lifecycle E2E Test Suite
# Spec: specs/modules/pulsefn-knfunc.spec.md (SPEC-KNFN-004)
# Stages:
#   1. Dev: examples/knfunc-probe (f.yaml + CloudEvents handler)
#   2. Build & Validate: pulsefn validate + ko build + MicroK8s ctr import
#   3. Package & Deploy: pulsefn render -format helm + helm package + upgrade --install
#   4. GitOps & Orchestration: ArgoCD App generation + Step Functions workflow sync
#   5. Verify & Cleanup: Kourier direct CloudEvent + Orchestration -> Dapr Redis
# =============================================================================
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
PROBE_DIR="${REPO_ROOT}/examples/knfunc-probe"
CHART_DIR="${REPO_ROOT}/charts/pulsefn"
NS="pulsefn-e2e-verify"
RELEASE="pulsefn-e2e"

KO_BIN="${KO_BIN:-$(command -v ko 2>/dev/null || echo "/home/qtopierw/workspace/go/bin/ko")}"
CTR_BIN="/snap/microk8s/current/bin/ctr"
CTR_SOCK="/var/snap/microk8s/common/run/containerd.sock"

if command -v helm >/dev/null 2>&1; then
  HELM_CMD="helm"
elif command -v microk8s >/dev/null 2>&1 && microk8s helm3 version >/dev/null 2>&1; then
  HELM_CMD="microk8s helm3"
else
  echo "ERROR: Neither 'helm' nor 'microk8s helm3' is available." >&2
  exit 1
fi

[ -x "${KO_BIN}" ] || { echo "ERROR: ko binary not found at ${KO_BIN}" >&2; exit 1; }
[ -x "${CTR_BIN}" ] || { echo "ERROR: microk8s ctr not found at ${CTR_BIN}" >&2; exit 1; }

TMPDIR="$(mktemp -d)"
PF_PIDS=""

cleanup() {
  for p in ${PF_PIDS}; do
    kill "$p" 2>/dev/null || true
  done
  ${HELM_CMD} uninstall "${RELEASE}" -n "${NS}" >/dev/null 2>&1 || true
  kubectl delete ns "${NS}" --wait=false >/dev/null 2>&1 || true
  rm -rf "${TMPDIR}"
}
trap cleanup EXIT

RED='\033[0;31m'; GREEN='\033[0;32m'; YELLOW='\033[1;33m'; NC='\033[0m'
pass() { echo -e "${GREEN}[E2E-PASS]${NC} $1"; }
info() { echo -e "${YELLOW}[E2E-INFO]${NC} $1"; }

cd "${REPO_ROOT}"

# --- Stage 1 & 2: Validate f.yaml + ko build + ctr import ---
info "Stage 1-2: Validating f.yaml and building OCI images with ko..."
go run ./cmd/pulsefn validate -f "${PROBE_DIR}/f.yaml"

KO_DOCKER_REPO="pulsefn/knfunc-probe" "${KO_BIN}" build --bare --push=false --tarball="${TMPDIR}/fn.tar" ./examples/knfunc-probe >/dev/null
KO_DOCKER_REPO="pulsefn/controlplane" "${KO_BIN}" build --bare --push=false --tarball="${TMPDIR}/cp.tar" ./cmd/controlplane >/dev/null
KO_DOCKER_REPO="pulsefn/orchestration" "${KO_BIN}" build --bare --push=false --tarball="${TMPDIR}/orch.tar" ./cmd/orchestration >/dev/null

for img_tar in fn.tar cp.tar orch.tar; do
  "${CTR_BIN}" --address "${CTR_SOCK}" -n k8s.io images import "${TMPDIR}/${img_tar}" >/dev/null
done
pass "Built and imported knfunc-probe, controlplane, and orchestration images into MicroK8s"

# --- Stage 3: Render Helm values + helm package + helm upgrade --install ---
info "Stage 3: Rendering Helm values, packaging Chart, and deploying to ${NS}..."
if kubectl get ns "${NS}" >/dev/null 2>&1; then
  kubectl wait --for=delete "ns/${NS}" --timeout=60s >/dev/null 2>&1 || true
fi
go run ./cmd/pulsefn render -f "${PROBE_DIR}/f.yaml" -format helm > "${TMPDIR}/fn-values.yaml"
${HELM_CMD} package "${CHART_DIR}" -d "${TMPDIR}" >/dev/null
PKG_TGZ="$(ls "${TMPDIR}"/pulsefn-*.tgz | head -n1)"

${HELM_CMD} upgrade --install "${RELEASE}" "${PKG_TGZ}" \
  -n "${NS}" --create-namespace \
  -f "${TMPDIR}/fn-values.yaml" \
  --set imagePullPolicy=Never \
  --set isolation.createPriorityClass=false \
  --set controlplane.enabled=true \
  --set orchestration.enabled=true \
  --set daprComponents.enabled=true \
  --set daprComponents.profile=local \
  --set 'daprComponents.enabledComponents={statestore,pubsub}' \
  --set daprComponents.redis.host="redis.pulsefn-system.svc.cluster.local:6379" >/dev/null

kubectl wait --for=condition=Ready ksvc/knfunc-probe -n "${NS}" --timeout=120s >/dev/null
kubectl rollout status "deployment/${RELEASE}-controlplane" -n "${NS}" --timeout=120s >/dev/null
kubectl rollout status "deployment/${RELEASE}-orchestration" -n "${NS}" --timeout=240s >/dev/null
pass "Deployed Chart package (${PKG_TGZ##*/}) and all workloads are Ready"

# --- Stage 4: ControlPlane ArgoCD GitOps + Step Functions Workflow Sync ---
info "Stage 4: Generating ArgoCD Application and syncing CloudEvents workflow..."
kubectl port-forward -n "${NS}" "svc/${RELEASE}-controlplane" 39082:8080 >/dev/null 2>&1 &
PF_PIDS="${PF_PIDS} $!"
kubectl port-forward -n "${NS}" "svc/${RELEASE}-orchestration" 39081:8080 >/dev/null 2>&1 &
PF_PIDS="${PF_PIDS} $!"
sleep 2

ARGO_YAML="$(curl -fsS -X POST http://127.0.0.1:39082/v1/gitops/argocd-app \
  -d '{"appName":"pulsefn-e2e","namespace":"pulsefn-e2e-verify","repoURL":"https://github.com/qtopie/PulseFn.git"}')"
echo "${ARGO_YAML}" | grep -q 'apiVersion: argoproj.io/v1alpha1'
echo "${ARGO_YAML}" | grep -q 'kind: Application'

curl -fsS -X POST http://127.0.0.1:39082/v1/workflows -d "{
  \"name\": \"e2e-knfunc-wf\",
  \"startAt\": \"InvokeKnFunc\",
  \"states\": {
    \"InvokeKnFunc\": {
      \"type\": \"Task\",
      \"resource\": \"http://knfunc-probe.${NS}.svc.cluster.local\",
      \"protocol\": \"cloudevents\",
      \"eventType\": \"order.e2e.created\",
      \"eventSource\": \"pulsefn/e2e\",
      \"next\": \"CheckProcessed\"
    },
    \"CheckProcessed\": {
      \"type\": \"Choice\",
      \"choices\": [
        {\"variable\": \"\$.status\", \"stringEquals\": \"processed\", \"next\": \"Done\"}
      ],
      \"default\": \"Unexpected\"
    },
    \"Done\": {\"type\": \"Succeed\"},
    \"Unexpected\": {\"type\": \"Fail\", \"error\": \"UnexpectedReply\"}
  }
}" >/dev/null
pass "ControlPlane generated ArgoCD Application and synced CloudEvents workflow"

# --- Stage 5: Kourier Direct CloudEvent + Orchestration -> Dapr Redis Verification ---
info "Stage 5: Verifying Kourier direct CloudEvent call and Orchestration execution..."
KOURIER_INT_IP="$(kubectl get svc kourier-internal -n kourier-system -o jsonpath='{.spec.clusterIP}')"
DIRECT_RES="$(curl -fsS -i -H "Host: knfunc-probe.${NS}.svc.cluster.local" \
  -H "Content-Type: application/json" \
  -H "Ce-Specversion: 1.0" \
  -H "Ce-Id: direct-1" \
  -H "Ce-Source: e2e/curl" \
  -H "Ce-Type: ping.test" \
  -d '{"hello":"kourier"}' \
  "http://${KOURIER_INT_IP}/")"
echo "${DIRECT_RES}" | grep -qi 'ce-type: ping.test.reply'
echo "${DIRECT_RES}" | grep -q '"status":"processed"'

EXEC_RES="$(curl -fsS -X POST http://127.0.0.1:39081/v1/workflows/e2e-knfunc-wf/executions -d '{"orderId":"e2e-99"}')"
EXEC_ID="$(echo "${EXEC_RES}" | python3 -c "import json,sys; print(json.load(sys.stdin)['id'])")"
PERSISTED="$(curl -fsS "http://127.0.0.1:39081/v1/executions/${EXEC_ID}")"
echo "${PERSISTED}" | grep -q '"status":"Succeeded"'
echo "${PERSISTED}" | grep -q '"eventId"'
pass "Kourier direct CloudEvent & Orchestration Step Function (${EXEC_ID}) persisted in Dapr Redis!"

echo ""
echo "=========================================================="
echo -e "${GREEN}E2E Lifecycle Test: All 5 Stages Passed!${NC}"
echo "=========================================================="
