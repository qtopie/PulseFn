#!/usr/bin/env bash
# =============================================================================
# PulseFn KEDA ScaledJob (mode=async) Live Cluster Verification
# Verifies:
#   1. Deploying mode=async ScaledJob via charts/pulsefn (Helm)
#   2. KEDA Redis List trigger detects queued item (LPUSH)
#   3. KEDA spawns Kubernetes Job Pod which RPOPs item and exits Completed (0)
#   4. Clean up temporary namespace and Helm release
# =============================================================================
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
CHART_DIR="${REPO_ROOT}/charts/pulsefn"
NS="pulsefn-keda-verify"
RELEASE="pulsefn-keda"
LIST_KEY="pulsefn-keda-verify-jobs"

if command -v helm >/dev/null 2>&1; then
  HELM_CMD="helm"
elif command -v microk8s >/dev/null 2>&1 && microk8s helm3 version >/dev/null 2>&1; then
  HELM_CMD="microk8s helm3"
else
  echo "ERROR: Neither 'helm' nor 'microk8s helm3' is available." >&2
  exit 1
fi

TMPDIR="$(mktemp -d)"
cleanup() {
  ${HELM_CMD} uninstall "${RELEASE}" -n "${NS}" >/dev/null 2>&1 || true
  kubectl delete ns "${NS}" --wait=false >/dev/null 2>&1 || true
  rm -rf "${TMPDIR}"
}
trap cleanup EXIT

RED='\033[0;31m'; GREEN='\033[0;32m'; YELLOW='\033[1;33m'; NC='\033[0m'
pass() { echo -e "${GREEN}[KEDA-PASS]${NC} $1"; }
info() { echo -e "${YELLOW}[KEDA-INFO]${NC} $1"; }

if kubectl get ns "${NS}" >/dev/null 2>&1; then
  kubectl wait --for=delete "ns/${NS}" --timeout=60s >/dev/null 2>&1 || true
fi

cat <<EOF > "${TMPDIR}/keda-values.yaml"
imagePullPolicy: Never
isolation:
  enabled: true
  createPriorityClass: false
  priorityClassName: pulsefn-workload-low
functions:
  keda-redis-probe:
    mode: async
    image: docker.io/library/busybox:latest
    imagePullPolicy: Never
    maxScale: 3
    timeoutSeconds: 120
    command:
      - sh
      - -c
      - |
        printf "RPOP ${LIST_KEY}\r\nQUIT\r\n" | nc redis.pulsefn-system.svc.cluster.local 6379
        echo '{"status":"passed","probe":"keda-redis-probe"}'
    asyncTriggers:
      - type: redis
        metadata:
          address: redis.pulsefn-system.svc.cluster.local:6379
          listName: ${LIST_KEY}
          listLength: "1"
EOF

info "1. Deploying KEDA ScaledJob via Helm into ${NS}..."
${HELM_CMD} upgrade --install "${RELEASE}" "${CHART_DIR}" \
  -n "${NS}" --create-namespace \
  -f "${TMPDIR}/keda-values.yaml" >/dev/null

kubectl get scaledjob keda-redis-probe -n "${NS}" >/dev/null
pass "ScaledJob keda-redis-probe created via Helm"

REDIS_POD="$(kubectl get pods -n pulsefn-system -l app=redis -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
if [ -z "${REDIS_POD}" ]; then
  REDIS_POD="$(kubectl get pods -n pulsefn-system --no-headers | awk '/redis/{print $1; exit}')"
fi
[ -n "${REDIS_POD}" ] || { echo "ERROR: Redis pod not found in pulsefn-system" >&2; exit 1; }

info "2. Pushing job item '${LIST_KEY}' into Redis (${REDIS_POD})..."
kubectl exec -n pulsefn-system "${REDIS_POD}" -- redis-cli DEL "${LIST_KEY}" >/dev/null
kubectl exec -n pulsefn-system "${REDIS_POD}" -- redis-cli LPUSH "${LIST_KEY}" "job-1" >/dev/null

info "3. Waiting for KEDA to spawn Job and complete..."
JOB_NAME=""
for _ in $(seq 1 30); do
  JOB_NAME="$(kubectl get jobs -n "${NS}" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
  if [ -n "${JOB_NAME}" ]; then
    break
  fi
  sleep 2
done
[ -n "${JOB_NAME}" ] || { echo "ERROR: KEDA did not spawn a Job within 60s" >&2; kubectl describe scaledjob keda-redis-probe -n "${NS}"; exit 1; }
info "Detected KEDA-spawned Job: ${JOB_NAME}"

kubectl wait --for=condition=complete "job/${JOB_NAME}" -n "${NS}" --timeout=60s >/dev/null
LOGS="$(kubectl logs -n "${NS}" "job/${JOB_NAME}")"
echo "${LOGS}" | grep -q '"status":"passed"'
REMAINING="$(kubectl exec -n pulsefn-system "${REDIS_POD}" -- redis-cli LLEN "${LIST_KEY}")"
[ "${REMAINING}" = "0" ] || { echo "ERROR: Expected Redis LLEN=0 after Job consumed item, got ${REMAINING}" >&2; exit 1; }

pass "KEDA ScaledJob spawned ${JOB_NAME}, consumed Redis item (LLEN=0), and exited Completed!"
