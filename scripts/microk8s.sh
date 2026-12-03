#!/usr/bin/env bash
# ==============================================================================
# microk8s.sh - MicroK8s 本地极速初始化、启停与资源零占用销毁脚本 (带超时保护与代理支持)
# ==============================================================================
set -euo pipefail

# 颜色输出定义
RED='\033[0;31m'
GREEN='\033[0;32m'
YELLOW='\033[1;33m'
CYAN='\033[0;36m'
BOLD='\033[1m'
NC='\033[0m' # No Color

MICROK8S_CHANNEL="${MICROK8S_CHANNEL:-latest/stable}"
KUBECONFIG_PATH="${KUBECONFIG_PATH:-$HOME/.kube/config}"
WAIT_TIMEOUT="${WAIT_TIMEOUT:-90}" # 默认超时 90 秒，避免无限卡死

log_info() {
    echo -e "${CYAN}[INFO]${NC} $1"
}

log_success() {
    echo -e "${GREEN}[SUCCESS]${NC} $1"
}

log_warn() {
    echo -e "${YELLOW}[WARN]${NC} $1"
}

log_error() {
    echo -e "${RED}[ERROR]${NC} $1"
}

# 自动处理 sudo 提权（若存在 ~/.pass 则自动通过 stdin 注入密码，避免卡在密码提示）
run_sudo() {
    if [ -f "$HOME/.pass" ]; then
        echo "$(< "$HOME/.pass")" | sudo -S "$@"
    else
        sudo "$@"
    fi
}

check_snap() {
    if ! command -v snap &>/dev/null; then
        log_error "未检测到 snap 工具。MicroK8s 依赖 snapd，请先安装 snapd 后再试。"
        log_info "Ubuntu/Debian 安装方式: sudo apt-get update && sudo apt-get install -y snapd"
        exit 1
    fi
}

is_installed() {
    snap list microk8s &>/dev/null
}

is_running() {
    if ! is_installed; then
        return 1
    fi
    systemctl is-active --quiet snap.microk8s.daemon-kubelite.service 2>/dev/null || \
    systemctl is-active --quiet snap.microk8s.daemon-apiserver.service 2>/dev/null
}

# 配置 containerd 代理（防止 registry.k8s.io 镜像拉取超时卡死）
configure_proxy_if_available() {
    local proxy_url=""
    if [ -n "${HTTPS_PROXY:-}" ]; then
        proxy_url="$HTTPS_PROXY"
    elif [ -n "${HTTP_PROXY:-}" ]; then
        proxy_url="$HTTP_PROXY"
    elif ss -tulpn 2>/dev/null | grep -q "127.0.0.1:8118"; then
        proxy_url="http://127.0.0.1:8118"
    fi

    if [ -n "$proxy_url" ] && [ -d "/var/snap/microk8s/current/args" ]; then
        log_info "检测到可用代理 (${proxy_url})，自动配置 containerd 代理以防止镜像拉取超时..."
        run_sudo bash -c "cat << 'EOF' > /var/snap/microk8s/current/args/containerd-env
HTTPS_PROXY=${proxy_url}
HTTP_PROXY=${proxy_url}
NO_PROXY=10.1.0.0/16,10.152.183.0/24,127.0.0.1,192.168.0.0/16,localhost
PATH=\$PATH:\$KATA_PATH
ulimit -n 65536 || true
ulimit -l 16384 || true
EOF"
        run_sudo systemctl restart snap.microk8s.daemon-containerd.service 2>/dev/null || true
    fi
}

# 带超时等待集群就绪
wait_for_ready() {
    local timeout="${1:-$WAIT_TIMEOUT}"
    log_info "等待 MicroK8s 集群就绪 (超时时限: ${timeout} 秒)..."

    local start_time
    start_time=$(date +%s)

    if run_sudo microk8s status --wait-ready --timeout "$timeout" &>/dev/null; then
        log_success "集群已在 $(( $(date +%s) - start_time )) 秒内就绪！"
        return 0
    else
        log_warn "等待集群就绪超时 (${timeout}s)！"
        log_info "正在进行快速诊断..."
        if command -v microk8s &>/dev/null; then
            local node_status
            node_status=$(run_sudo microk8s.kubectl get nodes --no-headers 2>/dev/null | awk '{print $2}' || echo "Unknown")
            log_info "当前节点状态: ${node_status}"
            if [ "$node_status" != "Ready" ]; then
                log_warn "节点仍未 Ready，多因国内网络拉取 registry.k8s.io 基础镜像超时导致。"
                log_info "排查命令: sudo journalctl -u snap.microk8s.daemon-kubelite -n 20 --no-pager"
            fi
        fi
        return 1
    fi
}

# ------------------------------------------------------------------------------
# 1. 快速初始化 (Init)
# ------------------------------------------------------------------------------
cmd_init() {
    check_snap
    log_info "开始初始化 MicroK8s 环境 (超时保护已启用: ${WAIT_TIMEOUT}s)..."

    if is_installed; then
        log_warn "MicroK8s 已在系统中安装，正在唤醒并恢复配置..."
        cmd_start
        return 0
    fi

    log_info "正在通过 snap 安装 MicroK8s (Channel: ${MICROK8S_CHANNEL})..."
    run_sudo snap install microk8s --classic --channel="${MICROK8S_CHANNEL}"

    log_info "配置当前用户 ($USER) 免 sudo 权限组..."
    run_sudo usermod -a -G microk8s "$USER" || true

    log_info "配置 snap kubectl 别名..."
    run_sudo snap alias microk8s.kubectl kubectl 2>/dev/null || true

    log_info "初始化 ~/.kube 目录与权限..."
    mkdir -p "$HOME/.kube"
    run_sudo chown -f -R "$USER" "$HOME/.kube" 2>/dev/null || true

    # 防火墙与 CNI 路由放通检查
    if command -v ufw &>/dev/null && run_sudo ufw status 2>/dev/null | grep -q "Status: active"; then
        log_info "检测到 UFW 防火墙开启，配置 CNI 转发放通..."
        run_sudo ufw allow in on cni0 2>/dev/null || true
        run_sudo ufw allow out on cni0 2>/dev/null || true
        run_sudo ufw default allow routed 2>/dev/null || true
    fi

    log_info "启动 MicroK8s 服务..."
    run_sudo microk8s start

    # 代理注入，避免由于国外镜像源不可达卡死在 Init
    configure_proxy_if_available

    # 超时等待就绪
    wait_for_ready "${WAIT_TIMEOUT}" || log_warn "初始化就绪等待超时，后台仍将继续异步就绪，可随时运行 '$0 status' 检查。"

    log_info "开启基础核心插件 (DNS, Storage)..."
    run_sudo microk8s enable dns hostpath-storage || true

    log_info "导出 Kubeconfig 到 ${KUBECONFIG_PATH}..."
    if [ -f "${KUBECONFIG_PATH}" ]; then
        cp "${KUBECONFIG_PATH}" "${KUBECONFIG_PATH}.bak.$(date +%s)"
    fi
    run_sudo microk8s config > "${KUBECONFIG_PATH}"
    chmod 600 "${KUBECONFIG_PATH}"

    log_success "=========================================================="
    log_success "MicroK8s 初始化完成！"
    log_success "Kubeconfig 已就绪: ${KUBECONFIG_PATH}"
    log_info    "提示: 若要使免 sudo 组生效，请执行: newgrp microk8s 或重新打开终端"
    log_info    "空闲不使用时，运行: $0 stop 释放全部系统资源"
    log_success "=========================================================="
}

# ------------------------------------------------------------------------------
# 2. 唤醒/启动 (Start)
# ------------------------------------------------------------------------------
cmd_start() {
    check_snap
    if ! is_installed; then
        log_warn "MicroK8s 尚未安装，将自动转为执行 init 初始化流程..."
        cmd_init
        return 0
    fi

    log_info "正在启动 MicroK8s 服务..."
    run_sudo microk8s start

    # 自动保障代理配置与 containerd 就绪
    configure_proxy_if_available

    # 超时保护等待
    wait_for_ready "${WAIT_TIMEOUT}" || log_warn "唤醒等待就绪超时，正在后台调度中，可随时执行 '$0 status' 查看。"

    log_info "同步刷新 kubeconfig..."
    mkdir -p "$(dirname "${KUBECONFIG_PATH}")"
    run_sudo microk8s config > "${KUBECONFIG_PATH}"
    chmod 600 "${KUBECONFIG_PATH}"

    log_success "MicroK8s 已成功启动并更新凭据！"
}

# ------------------------------------------------------------------------------
# 3. 完全停用 (Stop / 休眠释放资源)
# ------------------------------------------------------------------------------
cmd_stop() {
    check_snap
    if ! is_installed; then
        log_info "MicroK8s 未安装，无需停止。"
        return 0
    fi

    log_info "正在优雅停用 MicroK8s 集群..."
    run_sudo microk8s stop || true

    log_info "确保所有 snap.microk8s 相关后台守护进程已完全停止..."
    MICROK8S_SERVICES=$(systemctl list-unit-files "snap.microk8s.daemon*" --no-legend 2>/dev/null | awk '{print $1}' || true)
    if [ -n "$MICROK8S_SERVICES" ]; then
        for svc in $MICROK8S_SERVICES; do
            if systemctl is-active --quiet "$svc" 2>/dev/null; then
                run_sudo systemctl stop "$svc" 2>/dev/null || true
            fi
        done
    fi

    log_success "=========================================================="
    log_success "MicroK8s 服务已完全停止，所有 CPU 和内存资源已释放！"
    log_info    "集群状态与数据已安全保留在磁盘中。"
    log_info    "下次使用时只需运行: $0 start 即可秒级唤醒。"
    log_success "=========================================================="
}

# ------------------------------------------------------------------------------
# 4. 集群重置 (Reset / 清空数据)
# ------------------------------------------------------------------------------
cmd_reset() {
    check_snap
    if ! is_installed; then
        log_error "MicroK8s 未安装，无法重置。"
        exit 1
    fi

    echo -en "${YELLOW}[WARN] 此操作将清空集群内所有 Pod、Service、存储卷等工作负载！确认重置? (y/N): ${NC}"
    read -r confirm
    if [[ "$confirm" =~ ^[Yy]$ ]]; then
        log_info "正在重置 MicroK8s 集群并清理存储..."
        run_sudo microk8s reset --destroy-storage
        log_info "重新开启基础核心插件 (DNS, Storage)..."
        run_sudo microk8s enable dns hostpath-storage || true
        run_sudo microk8s config > "${KUBECONFIG_PATH}"
        log_success "集群已重置为初始干净状态！"
    else
        log_info "已取消重置操作。"
    fi
}

# ------------------------------------------------------------------------------
# 5. 彻底销毁与卸载 (Destroy / 零残留清除)
# ------------------------------------------------------------------------------
cmd_destroy() {
    check_snap
    if ! is_installed; then
        log_info "MicroK8s 未安装，无需销毁。"
        return 0
    fi

    echo -en "${RED}${BOLD}[DANGER] 此操作将彻底卸载 MicroK8s，清除所有集群数据、持久化存储及配置文件！\n确认彻底销毁? (y/N): ${NC}"
    read -r confirm
    if [[ "$confirm" =~ ^[Yy]$ ]]; then
        log_info "1. 停止 MicroK8s 运行..."
        run_sudo microk8s stop 2>/dev/null || true

        log_info "2. 通过 snap 深度清除 (purge) microk8s..."
        run_sudo snap remove microk8s --purge

        log_info "3. 清理残存网络接口 (cni0 / vxlan 等)..."
        if ip link show cni0 &>/dev/null; then
            run_sudo ip link delete cni0 2>/dev/null || true
        fi

        log_info "4. 清理用户目录 kubeconfig..."
        if [ -f "${KUBECONFIG_PATH}" ]; then
            rm -f "${KUBECONFIG_PATH}"
            log_info "已删除 ${KUBECONFIG_PATH}"
        fi

        log_success "=========================================================="
        log_success "MicroK8s 已彻底销毁并清除完毕，系统环境恢复纯净！"
        log_success "=========================================================="
    else
        log_info "已取消销毁操作。"
    fi
}

# ------------------------------------------------------------------------------
# 6. 状态与资源占用检查 (Status)
# ------------------------------------------------------------------------------
cmd_status() {
    echo -e "${BOLD}=== MicroK8s 状态看板 ===${NC}"
    if ! is_installed; then
        echo -e "安装状态: ${RED}未安装 (Not Installed)${NC}"
        echo -e "运行状态: ${RED}未运行${NC}"
        return 0
    fi

    echo -e "安装状态: ${GREEN}已安装 (Snap: microk8s)${NC}"
    
    if is_running; then
        echo -e "运行状态: ${GREEN}正在运行 (Running)${NC}"
        echo ""
        log_info "查询集群状态 (超时保护: 10 秒)..."
        run_sudo microk8s status --timeout 10 || true

        echo ""
        log_info "当前 MicroK8s 进程资源占用 (Top 5 内存):"
        ps aux | grep -E 'microk8s|containerd|kubelite' | grep -v grep | sort -rnk 4 | head -n 5 | awk '{printf "  PID: %-7s CPU: %-5s MEM: %-5s CMD: %s\n", $2, $3"%", $4"%", $11}'
    else
        echo -e "运行状态: ${YELLOW}已完全停止 (Stopped - 0 资源占用)${NC}"
    fi
}

# ------------------------------------------------------------------------------
# 7. 导出/同步 Kubeconfig
# ------------------------------------------------------------------------------
cmd_kubeconfig() {
    if ! is_running; then
        log_error "MicroK8s 未在运行中，无法读取动态 kubeconfig。请先执行: $0 start"
        exit 1
    fi
    mkdir -p "$(dirname "${KUBECONFIG_PATH}")"
    run_sudo microk8s config > "${KUBECONFIG_PATH}"
    chmod 600 "${KUBECONFIG_PATH}"
    log_success "Kubeconfig 已同步刷新至: ${KUBECONFIG_PATH}"
}

# ------------------------------------------------------------------------------
# 8. 使用 vproxy 预拉取镜像到 k8s.io 命名空间 (Pull)
# ------------------------------------------------------------------------------
cmd_pull() {
    local image="${1:-}"
    if [ -z "$image" ]; then
        log_error "用法: $0 pull <image-name>"
        log_info "示例: $0 pull registry.k8s.io/pause:3.10"
        exit 1
    fi

    log_info "正在拉取镜像 $image 到 MicroK8s (k8s.io 命名空间)..."
    if command -v vproxy &>/dev/null; then
        log_info "检测到 vproxy，使用 vproxy 增强加速拉取..."
        run_sudo vproxy microk8s.ctr --namespace k8s.io image pull "$image"
    else
        run_sudo microk8s.ctr --namespace k8s.io image pull "$image"
    fi
    log_success "镜像 $image 已成功导入 k8s.io 命名空间！"
}

# ------------------------------------------------------------------------------
# 帮助与参数解析
# ------------------------------------------------------------------------------
usage() {
    echo -e "${BOLD}MicroK8s 本地极速生命周期管理脚本 (带超时防卡死与 vproxy 集成)${NC}"
    echo ""
    echo -e "${BOLD}用法:${NC} $0 <子命令> [参数]"
    echo ""
    echo -e "${BOLD}核心子命令:${NC}"
    echo -e "  ${GREEN}init${NC}        一键初始化：安装 snap、配置网络/用户组/代理、启动并开启核心插件、导出 kubeconfig"
    echo -e "  ${GREEN}start${NC}       秒级唤醒：启动已停用的 MicroK8s 服务并恢复状态"
    echo -e "  ${YELLOW}stop${NC}        完全停用：停用所有 MicroK8s 后台守护进程，彻底释放 CPU 和内存资源"
    echo -e "  ${CYAN}status${NC}      状态监控：查看 MicroK8s 安装、运行状态及进程资源消耗"
    echo -e "  ${CYAN}pull <image>${NC} 镜像拉取：使用 vproxy 极速拉取并自动导入 MicroK8s (k8s.io) 供 Pod 使用"
    echo -e "  ${CYAN}kubeconfig${NC}  同步凭据：导出最新的 kubeconfig 到 ~/.kube/config"
    echo -e "  ${YELLOW}reset${NC}       重置数据：清空集群内所有工作负载与存储，保留环境"
    echo -e "  ${RED}destroy${NC}     彻底销毁：卸载 snap 包、清除所有持久化数据与网络设备，0 字节残留"
    echo ""
    echo -e "${BOLD}环境变量选项:${NC}"
    echo -e "  WAIT_TIMEOUT       指定等待集群就绪的超时秒数，默认 90 (防卡死)"
    echo -e "  MICROK8S_CHANNEL   指定 snap 渠道，默认为 latest/stable"
    echo -e "  KUBECONFIG_PATH    指定 kubeconfig 输出路径，默认为 ~/.kube/config"
    echo ""
    echo -e "${BOLD}常用示例:${NC}"
    echo -e "  $0 init                    # 首次安装并就绪"
    echo -e "  $0 pull nginx:alpine       # 通过 vproxy 极速预拉取镜像"
    echo -e "  $0 stop                    # 开发完毕，完全停用省资源"
    echo -e "  $0 start                   # 重新开工，一键秒级恢复"
    echo -e "  $0 status                  # 查看当前运行与资源消耗"
}

case "${1:-}" in
    init)
        cmd_init
        ;;
    start|up)
        cmd_start
        ;;
    stop|down)
        cmd_stop
        ;;
    status)
        cmd_status
        ;;
    pull)
        shift
        cmd_pull "$@"
        ;;
    reset)
        cmd_reset
        ;;
    destroy|purge)
        cmd_destroy
        ;;
    kubeconfig|config)
        cmd_kubeconfig
        ;;
    -h|--help|help)
        usage
        ;;
    *)
        usage
        exit 1
        ;;
esac
