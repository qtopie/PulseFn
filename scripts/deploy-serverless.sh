#!/usr/bin/env bash
# ==============================================================================
# deploy-serverless.sh - 容器级 Serverless (Knative Serving + Kourier) 自动化安装与管理
# ==============================================================================
set -euo pipefail

RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
CYAN='\033[0;36m'
BOLD='\033[1m'
NC='\033[0m'

KNATIVE_VERSION="${KNATIVE_VERSION:-v1.15.0}"
DEPLOY_TIMEOUT="${DEPLOY_TIMEOUT:-180s}"

log_info() { echo -e "${CYAN}[INFO]${NC} $1"; }
log_success() { echo -e "${GREEN}[SUCCESS]${NC} $1"; }
log_warn() { echo -e "${YELLOW}[WARN]${NC} $1"; }
log_error() { echo -e "${RED}[ERROR]${NC} $1"; }

check_cluster() {
    if ! kubectl get nodes &>/dev/null; then
        log_error "无法连接到 Kubernetes 集群！请先运行 ./scripts/microk8s.sh start"
        exit 1
    fi
}

# ------------------------------------------------------------------------------
# 1. 安装 Knative Serving 控制面与 Kourier 网关
# ------------------------------------------------------------------------------
cmd_install() {
    check_cluster
    log_info "=== 开始安装 Knative Serving 容器级 Serverless 控制面 (${KNATIVE_VERSION}) ==="

    log_info "1. 安装 Knative Serving 自定义资源定义 (CRDs)..."
    kubectl apply -f "https://github.com/knative/serving/releases/download/knative-${KNATIVE_VERSION}/serving-crds.yaml"

    log_info "2. 安装 Knative Serving 核心组件 (Activator, Autoscaler, Controller, Webhook)..."
    kubectl apply -f "https://github.com/knative/serving/releases/download/knative-${KNATIVE_VERSION}/serving-core.yaml"

    log_info "3. 安装轻量级 Kourier 网关 (基于 Envoy 实现)..."
    kubectl apply -f "https://github.com/knative/net-kourier/releases/download/knative-${KNATIVE_VERSION}/kourier.yaml"

    log_info "4. 配置 Knative Serving 默认 Ingress Class 为 Kourier..."
    kubectl patch configmap/config-network \
        --namespace knative-serving \
        --type merge \
        --patch '{"data":{"ingress-class":"kourier.ingress.networking.knative.dev"}}'

    log_info "5. 配置代理/本地环境跳过 Digest 远程解析 (registries-skipping-tag-resolving: *)..."
    kubectl patch configmap/config-deployment \
        --namespace knative-serving \
        --type merge \
        --patch '{"data":{"registries-skipping-tag-resolving":"*"}}'

    log_info "6. 调优本地开发 Scale-to-Zero 响应窗口 (30 秒无流量即缩容)..."
    kubectl patch configmap/config-autoscaler \
        --namespace knative-serving \
        --type merge \
        --patch '{"data":{"scale-to-zero-grace-period":"30s","stable-window":"30s"}}'

    log_info "7. 配置默认域名 Magic DNS (sslip.io)..."
    kubectl apply -f "https://github.com/knative/serving/releases/download/knative-${KNATIVE_VERSION}/serving-default-domain.yaml" || true

    log_info "8. 等待控制面 Pod 就绪 (超时时限: ${DEPLOY_TIMEOUT})..."
    kubectl wait --namespace knative-serving \
        --for=condition=ready pod \
        --all \
        --timeout="${DEPLOY_TIMEOUT}" || log_warn "部分 Pod 仍在异步拉取镜像中，后台将持续拉起。"

    kubectl wait --namespace kourier-system \
        --for=condition=ready pod \
        --all \
        --timeout="${DEPLOY_TIMEOUT}" || true

    log_success "=========================================================="
    log_success "Knative Serving Serverless 平台安装就绪！"
    log_info    "运行状态查询: $0 status"
    log_info    "运行验收测试: ./scripts/check-harness.sh"
    log_success "=========================================================="
}

# ------------------------------------------------------------------------------
# 2. 状态查询 (Status)
# ------------------------------------------------------------------------------
cmd_status() {
    check_cluster
    echo -e "${BOLD}=== Knative Serverless 运行状态看板 ===${NC}"
    echo ""
    log_info "Knative Serving 命名空间 Pod 列表:"
    kubectl get pods -n knative-serving -o wide || true
    echo ""
    log_info "Kourier 网关 Pod 列表:"
    kubectl get pods -n kourier-system -o wide || true
    echo ""
    log_info "Kourier 网关 Service 访问入口:"
    kubectl get svc -n kourier-system || true
    echo ""
    log_info "当前集群已注册 Knative 业务服务:"
    kubectl get ksvc -A || echo "暂无业务服务部署。"
}

# ------------------------------------------------------------------------------
# 3. 卸载清除 (Uninstall)
# ------------------------------------------------------------------------------
cmd_uninstall() {
    check_cluster
    echo -en "${RED}${BOLD}[DANGER] 确认卸载 Knative Serving 控制面与 Kourier? (y/N): ${NC}"
    read -r confirm
    if [[ "$confirm" =~ ^[Yy]$ ]]; then
        log_info "正在清理 Knative 默认服务与资源..."
        kubectl delete -f "https://github.com/knative/serving/releases/download/knative-${KNATIVE_VERSION}/serving-default-domain.yaml" 2>/dev/null || true
        kubectl delete -f "https://github.com/knative/net-kourier/releases/download/knative-${KNATIVE_VERSION}/kourier.yaml" 2>/dev/null || true
        kubectl delete -f "https://github.com/knative/serving/releases/download/knative-${KNATIVE_VERSION}/serving-core.yaml" 2>/dev/null || true
        kubectl delete -f "https://github.com/knative/serving/releases/download/knative-${KNATIVE_VERSION}/serving-crds.yaml" 2>/dev/null || true
        log_success "Knative Serving 控制面已成功卸载！"
    else
        log_info "已取消卸载操作。"
    fi
}

usage() {
    echo -e "${BOLD}Knative 容器级 Serverless 控制面管理脚本${NC}"
    echo ""
    echo -e "${BOLD}用法:${NC} $0 <子命令>"
    echo ""
    echo -e "${BOLD}核心子命令:${NC}"
    echo -e "  ${GREEN}install${NC}    一键安装 Knative Serving CRDs、核心控制面、Kourier 网关与 sslip.io 域名"
    echo -e "  ${CYAN}status${NC}     状态查询：查看 Knative Serving 与 Kourier 网关组件健康状态"
    echo -e "  ${RED}uninstall${NC}  卸载清理：彻底清除 Knative 控制面与网关资源"
    echo ""
    echo -e "${BOLD}常用示例:${NC}"
    echo -e "  $0 install         # 首次安装部署"
    echo -e "  $0 status          # 检查组件状态"
}

case "${1:-}" in
    install)
        cmd_install
        ;;
    status)
        cmd_status
        ;;
    uninstall)
        cmd_uninstall
        ;;
    -h|--help|help)
        usage
        ;;
    *)
        usage
        exit 1
        ;;
esac
