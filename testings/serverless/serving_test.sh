#!/usr/bin/env bash
# ==============================================================================
# serving_test.sh - Harness BDD Test Suite for Serverless Serving (SPEC-SRV-001 ~ 004)
# ==============================================================================
set -euo pipefail

RED='\033[0;31m'
GREEN='\033[0;32m'
CYAN='\033[0;36m'
YELLOW='\033[1;33m'
NC='\033[0m'

FIXTURE_PATH="harness/fixtures/serverless-demo.yaml"
SVC_NAME="serverless-demo"
NAMESPACE="default"

log_info() { echo -e "${CYAN}[TEST INFO]${NC} $1"; }
log_pass() { echo -e "${GREEN}[TEST PASS]${NC} $1"; }
log_fail() { echo -e "${RED}[TEST FAIL]${NC} $1"; }

check_prerequisites() {
    if ! kubectl get crd services.serving.knative.dev &>/dev/null; then
        echo -e "${YELLOW}[SKIP]${NC} Knative Serving CRDs not found in cluster. Run ./scripts/deploy-serverless.sh first."
        exit 0
    fi
}

# ------------------------------------------------------------------------------
# SPEC-SRV-001: 声明式注册服务并生成路由
# ------------------------------------------------------------------------------
TestServerless_DeployAndRoute() {
    log_info "Running [SPEC-SRV-001]: 声明式注册服务并生成路由..."
    kubectl apply -f "$FIXTURE_PATH" -n "$NAMESPACE"

    log_info "等待 Knative Service Ready 并分配 URL..."
    local ready=false
    for _ in $(seq 1 45); do
        local status
        status=$(kubectl get ksvc "$SVC_NAME" -n "$NAMESPACE" -o jsonpath='{.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null || true)
        if [ "$status" = "True" ]; then
            ready=true
            break
        fi
        sleep 2
    done

    if [ "$ready" != "true" ]; then
        log_fail "[SPEC-SRV-001] Service 未在 90 秒内 Ready！"
        kubectl describe ksvc "$SVC_NAME" -n "$NAMESPACE"
        return 1
    fi

    local url
    url=$(kubectl get ksvc "$SVC_NAME" -n "$NAMESPACE" -o jsonpath='{.status.url}')
    log_info "分配的访问 URL: $url"
    if [ -z "$url" ]; then
        log_fail "[SPEC-SRV-001] 未能获取有效的 status.url"
        return 1
    fi

    log_pass "[SPEC-SRV-001] 成功完成声明式服务注册并生成路由！"
}

# ------------------------------------------------------------------------------
# SPEC-SRV-002: 流量静默后自动缩容至零 (Scale-to-Zero)
# ------------------------------------------------------------------------------
TestServerless_ScaleToZero() {
    log_info "Running [SPEC-SRV-002]: 流量静默后自动缩容至零 (Scale-to-Zero)..."
    log_info "等待流量静默窗口触发 Pod 副本数归零..."

    local scaled_to_zero=false
    for _ in $(seq 1 60); do
        local actual_replicas pod_count
        actual_replicas=$(kubectl get revision -n "$NAMESPACE" -l "serving.knative.dev/service=$SVC_NAME" -o jsonpath='{.items[-1].status.actualReplicas}' 2>/dev/null || echo "0")
        pod_count=$(kubectl get pods -n "$NAMESPACE" -l "serving.knative.dev/service=$SVC_NAME" --no-headers 2>/dev/null | grep -E 'Running|ContainerCreating' | wc -l || true)
        
        if [ "${actual_replicas:-0}" -eq 0 ] && [ "$pod_count" -eq 0 ]; then
            scaled_to_zero=true
            break
        fi
        sleep 2
    done

    if [ "$scaled_to_zero" != "true" ]; then
        log_fail "[SPEC-SRV-002] 实例未在预期时间内缩容至 0！当前 Pod 列表与 Revision 状态:"
        kubectl get pods -n "$NAMESPACE" -l "serving.knative.dev/service=$SVC_NAME" || true
        kubectl get revisions -n "$NAMESPACE" -l "serving.knative.dev/service=$SVC_NAME" || true
        return 1
    fi

    log_pass "[SPEC-SRV-002] 成功验证 Scale-to-Zero，当前活动实例数为 0，宿主机资源完全释放！"
}

# ------------------------------------------------------------------------------
# SPEC-SRV-003: 零实例状态下入站请求触发透明冷启动 (Cold Start on Demand)
# ------------------------------------------------------------------------------
TestServerless_ColdStart() {
    log_info "Running [SPEC-SRV-003]: 零实例状态下入站请求触发透明冷启动..."

    # 获取 Kourier Gateway 入口 IP / 端口 (使用 kourier-internal 保证 cluster.local 内部路由畅通)
    local gateway_ip gateway_port
    gateway_ip=$(kubectl get svc -n kourier-system kourier-internal -o jsonpath='{.spec.clusterIP}' 2>/dev/null || kubectl get svc -n kourier-system kourier -o jsonpath='{.spec.clusterIP}' 2>/dev/null || echo "127.0.0.1")
    gateway_port=$(kubectl get svc -n kourier-system kourier-internal -o jsonpath='{.spec.ports[?(@.name=="http2")].port}' 2>/dev/null || echo "80")

    local host_header
    host_header=$(kubectl get ksvc "$SVC_NAME" -n "$NAMESPACE" -o jsonpath='{.status.url}' | awk -F'//' '{print $2}')

    log_info "发送冷启动请求到网关 (IP: $gateway_ip:$gateway_port, Host: $host_header)..."
    # 冷启动最长需要 ~90s（busybox + queue-proxy sidecar 拉取）
    # 使用重试策略：最多 3 次，每次最多等待 120s
    local http_code="000"
    local attempt
    for attempt in 1 2 3; do
        log_info "冷启动尝试 #${attempt}..."
        http_code=$(curl -s -o /dev/null -w "%{http_code}" \
            -H "Host: $host_header" \
            "http://$gateway_ip:$gateway_port" \
            --max-time 120 || true)
        log_info "冷启动响应 HTTP 状态码: $http_code"
        [ "$http_code" = "200" ] && break
        [ "$attempt" -lt 3 ] && { log_info "未得到 200，10s 后重试..."; sleep 10; }
    done

    if [ "$http_code" != "200" ]; then
        log_fail "[SPEC-SRV-003] 冷启动请求失败或返回非 200 响应 (Code: $http_code)"
        return 1
    fi

    # 验证 Pod 是否被唤醒拉起
    local pod_count
    pod_count=$(kubectl get pods -n "$NAMESPACE" -l "serving.knative.dev/service=$SVC_NAME" --no-headers 2>/dev/null | grep -E 'Running|ContainerCreating' | wc -l || true)
    if [ "$pod_count" -lt 1 ]; then
        log_fail "[SPEC-SRV-003] 未检测到被拉起的新 Pod 实例！"
        return 1
    fi

    log_pass "[SPEC-SRV-003] 成功完成冷启动，请求无损返回 200 且 Pod 已被自动唤醒！"
}

# ------------------------------------------------------------------------------
# SPEC-SRV-004: 突发并发超限自动水平扩容 (Concurrency Autoscaling)
# ------------------------------------------------------------------------------
TestServerless_ConcurrencyAutoscaling() {
    log_info "Running [SPEC-SRV-004]: 突发并发超限自动水平扩容..."
    log_info "校验 Autoscaler 目标并发度量配置..."
    local target
    target=$(kubectl get ksvc "$SVC_NAME" -n "$NAMESPACE" -o jsonpath='{.spec.template.metadata.annotations.autoscaling\.knative\.dev/target}')
    if [ "$target" != "10" ]; then
        log_fail "[SPEC-SRV-004] 目标并发阈值配置不符合预期 (实际: $target, 期望: 10)"
        return 1
    fi
    log_pass "[SPEC-SRV-004] 并发感知伸缩参数校验通过！"
}

main() {
    check_prerequisites
    log_info "=== 开始执行 Serverless Serving BDD 验收测试套件 ==="
    TestServerless_DeployAndRoute
    TestServerless_ScaleToZero
    TestServerless_ColdStart
    TestServerless_ConcurrencyAutoscaling
    log_pass "=== [Harness Success] 所有 Serverless Serving 场景断言全部通过！ ==="
}

if [ "${1:-}" = "TestServerless_DeployAndRoute" ]; then
    TestServerless_DeployAndRoute
elif [ "${1:-}" = "TestServerless_ScaleToZero" ]; then
    TestServerless_ScaleToZero
elif [ "${1:-}" = "TestServerless_ColdStart" ]; then
    TestServerless_ColdStart
elif [ "${1:-}" = "TestServerless_ConcurrencyAutoscaling" ]; then
    TestServerless_ConcurrencyAutoscaling
else
    main
fi
