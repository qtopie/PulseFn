# RFC-0005: PulseFn Helm Chart 打包与多集群发布支持

- **Status:** Approved
- **Author:** qtopie & AI Pair
- **Created Date:** 2026-12-07
- **Target Category:** Packaging, Release & Multi-Cluster Deployment (MicroK8s / Kubernetes / Rancher)

---

## 1. Summary

本提案为 **PulseFn** 新增标准 **Helm v3 Chart（`charts/pulsefn/`）** 与可选的 `cmd/pulsefn` Helm Values 渲染支持，使 PulseFn 工作负载、隔离策略（`ResourceQuota` / `LimitRange` / `PriorityClass`）、Dapr 组件（`local` / `aws`）及可选 `mcp-gateway` 能够打包为版本化的 OCI/TGZ Chart，在 **MicroK8s、标准 Kubernetes 集群及 Rancher（Apps & Marketplace）** 中实现一键部署与升级。

---

## 2. Motivation

1. **Terraform IaC 的交付边界**：当前项目通过 Terraform 模块（`pulsefn-function`、`pulsefn-dapr-components`）管理资源，适合基础设施管理员，但在跨团队分发、GitOps（ArgoCD / FluxCD）及 **Rancher UI 应用市场** 场景下，Kubernetes 生态标准交付载体是 **Helm Chart**。
2. **多集群环境适配**：用户需要在本地 **MicroK8s**、自建/托管 **Kubernetes** 以及 **Rancher** 集群间复用同一套发布包，仅通过 `values.yaml` / `values-microk8s.yaml` 切换镜像拉取策略、命名空间隔离与 Dapr 后端配置。

---

## 3. Detailed Design

### 3.1 Chart 目录结构 (`charts/pulsefn/`)

```text
charts/pulsefn/
├── Chart.yaml                  # Helm v2 元信息 (name: pulsefn, version: 0.1.0)
├── values.yaml                 # 通用 Kubernetes / Rancher 默认配置
├── values-microk8s.yaml        # MicroK8s 本地开发预设 (imagePullPolicy: Never 等)
├── values.schema.json          # JSON Schema 参数校验（Rancher / Helm install 前置校验）
└── templates/
    ├── _helpers.tpl            # 通用标签与名称辅助函数
    ├── isolation.yaml          # ResourceQuota, LimitRange, PriorityClass (按需开关)
    ├── functions-sync.yaml     # mode == "sync" -> Knative Service (serving.knative.dev/v1)
    ├── functions-async.yaml    # mode == "async" -> KEDA ScaledJob (keda.sh/v1alpha1)
    ├── dapr-components.yaml    # Dapr Component (statestore/pubsub/objectstore/secretstore)
    ├── mcp-gateway.yaml        # 可选 cmd/mcp-gateway Deployment + Service
    └── NOTES.txt               # 部署后访问与验证指引
```

### 3.2 与现有 Terraform 模块的契约对齐

为避免架构分裂，Helm Chart 模板严格对齐 `terraform/modules/pulsefn-function` 与 `pulsefn-dapr-components` 的渲染语义：
- **双模函数（`.Values.functions`）**：
  - `mode: "sync"` ➔ 渲染 `serving.knative.dev/v1` `Service`，支持 `minScale`、`maxScale`、`targetConcurrency`、`timeoutSeconds`、`runtimeClassName`、`nodeSelector`、`tolerations`。
  - `mode: "async"` ➔ 渲染 `keda.sh/v1alpha1` `ScaledJob`，支持 `maxScale`、`backoffLimit`、`timeoutSeconds`、`triggers`。
  - **Dapr Opt-in**：当函数配置 `dapr.enabled: true` 时注入 `dapr.io/*` 注解，且 `sync` 模式自动设置 `dapr.io/metrics-port: "9190"` 规避 Knative `queue-proxy` `:9090/:9091` 端口冲突。
- **隔离策略（`.Values.isolation`）**：
  - 支持通过 `isolation.enabled` 开关控制 `ResourceQuota`、`LimitRange` 与 `PriorityClass`（部分受限 Rancher/多租户集群可能由平台管理员预先创建 Quota，因此默认可配置）。
- **Dapr Components（`.Values.daprComponents`）**：
  - 支持 `profile: "local" | "aws"` 切换底层组件实现，与 `pulsefn-dapr-components` 保持一致。

### 3.3 `cmd/pulsefn` CLI 扩展（向后兼容）

在 `cmd/pulsefn/main.go` 的 `render` 子命令中增加 `-format` 参数（默认 `tfvars` 保持向后兼容）：
- `pulsefn render -f faas.json` 或 `-format tfvars`：输出 Terraform `.tfvars.json`（现有行为不变）。
- `pulsefn render -f faas.json -format helm`：输出可直接传给 `helm install -f -` 的 YAML Values。

---

## 4. Alternatives Considered

| 方案 | 优点 | 缺点 / 未采用原因 |
| :--- | :--- | :--- |
| **仅用 Terraform Helm/K8s Provider** | 无需维护两套模板 | 无法接入 Rancher App Catalog、ArgoCD Helm 原生流程，且强依赖 Terraform 状态文件 |
| **引入 cdk8s / Kustomize 替代 Helm** | 编程式生成或无模板补丁 | 缺少 Helm Release 版本管理、回滚及 Rancher 原生 `values.schema.json` 表单支持 |
| **保留 Terraform 底座 + 新增标准 Helm Chart（本方案）** | 基础设施管理员与集群应用发布者各取所需，契约由 Spec 统一约束 | 需通过 Harness 校验确保 Helm 与 Terraform 渲染字段不漂移 |

---

## 5. Security & Performance Considerations

1. **Rancher / 多租户权限边界**：`PriorityClass` 为集群级资源，`Namespace` 通常由 `helm install --create-namespace` 或 Rancher Project 预先创建。Chart 中通过 `isolation.createPriorityClass`（默认 `true`，受限环境可设为 `false`）避免无集群级权限时安装失败。
2. **零强制开销**：`daprComponents.enabled`、`mcpGateway.enabled` 与每个函数的 `dapr.enabled` 均默认 `false`，保持最小化安装。
