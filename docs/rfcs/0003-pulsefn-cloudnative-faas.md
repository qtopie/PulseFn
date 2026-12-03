# RFC-0003: PulseFn — 基于 Kubernetes / Knative / KEDA 的薄抽象云原生 FaaS 底层能力

- **Status:** Draft (待 Review)
- **Author:** qtopie & AI Pair
- **Created Date:** 2026-12-03
- **Target Category:** Cloud Native FaaS Infrastructure (Underlying Platform)

---

## 1. Summary (方案概述)

本项目在已有 **Knative Serving + Kourier + Terraform IaC**（见 RFC-0001、RFC-0002）的基础上，构建名为 **PulseFn** 的**云原生 FaaS 底层基础设施平台**。

**核心边界声明：**
- 本仓库**仅聚焦云原生底层能力**（弹性调度、沙箱隔离、标准化生命周期、事件驱动、声明式编排与统一可观测），**不耦合具体业务功能**。
- **MCP 聚合网关**、**DevOps Runner** 等上层场景能力均作为**可选插件（Optional Add-on）或参考验证探针**存在，底层平台对其保持业务无感。

吸取 OpenFunction 等重型封装层的教训，**PulseFn 坚持“做薄抽象、拥抱标准”**：
1. **Terraform 管底座与双模编排**：不造重型 K8s CRD Operator，用 Terraform 模块实现 `sync`（Knative `Service`）与 `async`（KEDA `ScaledJob`）双模渲染及隔离策略。
2. **Go 管极简运行时与控制工具**：
   - `pkg/pulsefn/`：极薄的容器函数生命周期基座（`/healthz`、优雅退出、结构化日志、HTTP/CloudEvents 适配），不绑定私有业务签名；
   - `cmd/pulsefn/`：轻量 Go CLI，简化本地校验与声明式部署；
   - `cmd/mcp-gateway/`（**可选扩展**）：纯路由层的 MCP 服务发现与聚合网关，不包含任何具体业务工具实现。
3. **构建与运行分离**：只认标准 OCI 镜像，不在运行时集群内塞入 Shipwright/Buildpacks。

---

## 2. Architecture (总体分层架构)

```text
               [ 统一声明与接入层: Terraform + cmd/pulsefn CLI ]
                                        │
            ┌───────────────────────────┴───────────────────────────┐
            ▼ (mode = "sync")                                       ▼ (mode = "async")
┌───────────────────────────────────────┐               ┌───────────────────────────────────────┐
│        Knative Serving + Kourier      │               │       KEDA ScaledJob + 事件触发器      │
│  • Scale-to-Zero <-> N 秒级弹性        │               │  • 事件驱动一次性容器，跑完即焚        │
│  • 标准 HTTP / CloudEvents 契约        │               │  • 支持并发上限、超时、重试与死信       │
│  • [可选] Label 暴露给 cmd/mcp-gateway │               │                                       │
└───────────────────────────────────────┘               └───────────────────────────────────────┘
            │                                                       │
            └───────────────────────────┬───────────────────────────┘
                                        ▼
        [ 云原生底层保障层: ResourceQuota / PriorityClass / RuntimeClass / pkg/pulsefn ]
```

---

## 3. Core Components (核心底层组件)

### 3.1 基础设施编排层：`terraform/modules/pulsefn-function/`
- **`mode = "sync"`**：渲染为 **Knative `Service`**，支持 `min_scale`、`max_scale`、`target_concurrency`、节点隔离调度（`node_selector` / `tolerations`）、沙箱运行时（`runtime_class_name`）及可选的发现标签。
- **`mode = "async"`**：渲染为 **KEDA `ScaledJob`**，支持 `max_replica_count`、`active_deadline_seconds`、`backoff_limit` 及触发器配置。
- **防抢占隔离资源**：独立命名空间配额（`ResourceQuota`、`LimitRange`）与优先级（`PriorityClass`）。

### 3.2 Go 底层基础设施组件
1. **`pkg/pulsefn`（轻量函数运行时底座）**：
   - 提供标准 HTTP Server 包装（内置 `/healthz` 就绪探针、SIGTERM 优雅退出、结构化 JSON 日志），任何标准 Go HTTP Handler 均可直接接入，无私有上下文锁定。
2. **`cmd/pulsefn`（轻量 CLI 工具）**：
   - 读取极简函数清单，生成/校验底层参数并触发部署或状态探测。
3. **`cmd/mcp-gateway`（可选插件：纯路由层 MCP 聚合网关）**：
   - 仅负责底层服务发现（按 Label 发现 `sync` 函数端点）、汇总工具元数据与透明转发 JSON-RPC 2.0 请求（触发 Knative 冷启动），**不内置任何业务工具**。

### 3.3 最小参考探针 (`examples/`)
仅用于验证底层能力闭环（不含业务逻辑）：
- `examples/async-job-probe/`：验证 KEDA `ScaledJob` 异步执行、退出码与资源回收的最小无状态容器探针（可用于模拟 DevOps Runner 底层机制）。
- `examples/sync-http-probe/`：验证 `pkg/pulsefn` + Knative Scale-to-Zero + 可选 `cmd/mcp-gateway` 路由转发的最小 HTTP/Ping 探针。

---

## 4. Directory Plan (目录规划)

```text
go.mod                                  # Go 工程模块定义
pkg/pulsefn/                            # 极薄函数运行时底座 (HTTP/Healthz/Shutdown/Log)
cmd/
├── pulsefn/                            # PulseFn 轻量 CLI
└── mcp-gateway/                        # [可选] 纯协议层 MCP 发现与聚合路由网关
terraform/modules/pulsefn-function/     # 统一双模 FaaS Terraform 模块 + 隔离策略
examples/
├── sync-http-probe/                    # 最小同步函数 & 可选 MCP 探针
└── async-job-probe/                    # 最小异步 Job 探针
specs/modules/pulsefn-faas.spec.md      # PulseFn 底层能力契约与 BDD 验收标准
```
