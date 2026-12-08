# RFC-0006: PulseFn ControlPlane 与基于 Dapr 的 Step Functions 编排引擎

- **Status:** Approved
- **Author:** qtopie & AI Pair
- **Created Date:** 2026-12-08
- **Target Category:** Platform Control Plane & Runtime Workflow Orchestration (Go + Dapr)

---

## 1. Summary

本提案将 PulseFn 自研平台服务层拆分为两个高内聚的 Go 服务：
1. **`cmd/controlplane`（控制面）**：负责函数与 Workflow DSL 注册、校验、Helm Values / ArgoCD GitOps 清单生成，以及状态聚合查询。
2. **`cmd/orchestration`（运行时编排面）**：基于 **Dapr**（`statestore` + `pubsub`）实现的 **Step Functions 风格工作流引擎**，支持 `Task`（同步 Knative / 异步 KEDA）、`Choice`、`Parallel`、`Wait`、`Pass`、`Retry` 与 `Catch`，并将执行状态持久化至 Dapr State Store。

---

## 2. Architecture

```text
[ Developer / Portal / Agent ]
              │
              ▼
┌───────────────────────────────────────────────────────────┐
│ cmd/controlplane (Management Plane)                       │
│  • Function / Workflow 注册与校验                          │
│  • Helm Values / ArgoCD Application 生成 (GitOps)          │
└─────────────┬──────────────────────────┬──────────────────┘
              │ (Git -> ArgoCD)          │ (Sync Workflow Def)
              ▼                          ▼
┌──────────────────────────┐   ┌────────────────────────────┐
│ Cloud Base Platform      │   │ cmd/orchestration + daprd  │
│  • ArgoCD / Knative      │◄──│  • Step Functions Engine   │
│  • KEDA / Dapr           │   │  • Dapr State (statestore) │
└──────────────────────────┘   │  • Dapr PubSub (pubsub)    │
                               └────────────────────────────┘
```

---

## 3. Detailed Design

### 3.1 `pkg/workflow`（公共 DSL 与 Dapr 客户端）
- **Workflow DSL**：兼容 AWS Step Functions 精简子集（`StartAt` + `States` map），支持：
  - `Task`：调用 `sync`（HTTP POST）或 `async`（Dapr PubSub 投递事件并等待 Callback）。
  - `Choice`：基于 JSON 字段比较（`StringEquals`、`NumericGreaterThan`、`BooleanEquals` 等）进行分支跳转。
  - `Parallel`：并发执行多个分支并聚合结果数组。
  - `Wait`：按秒数延迟。
  - `Pass` / `Succeed` / `Fail`：数据透传、成功结束、显式失败。
  - `Retry` / `Catch`：节点级指数退避重试与异常兜底分支。
- **Dapr HTTP 客户端**：封装 `/v1.0/state/<store>` 与 `/v1.0/publish/<pubsub>/<topic>`，无重型第三方 SDK 锁定，便于单元测试 Mock。

### 3.2 `cmd/orchestration`
- 注入 Dapr Sidecar（`dapr.io/enabled: "true"`, `dapr.io/app-id: "pulsefn-orchestration"`）。
- HTTP API：
  - `POST /v1/workflows`：注册/更新运行时工作流定义（同步写入 Dapr `statestore`）。
  - `POST /v1/workflows/{name}/executions`：启动工作流实例并返回 `executionId`。
  - `GET /v1/executions/{id}`：从 Dapr `statestore` 查询实时执行状态与步骤轨迹。
  - `POST /v1/executions/{id}/callback`：接收异步 `ScaledJob` 回调推进工作流。

### 3.3 `cmd/controlplane`
- HTTP API：
  - `POST /v1/functions` / `GET /v1/functions`：注册/查询函数清单。
  - `POST /v1/functions/render-helm`：生成 `charts/pulsefn` Values YAML。
  - `POST /v1/gitops/argocd-app`：生成标准 `argoproj.io/v1alpha1` `Application` YAML。
  - `POST /v1/workflows` / `GET /v1/workflows/{name}`：校验并保存工作流定义，并可选同步至 `orchestration`。
