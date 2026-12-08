# Module Spec: PulseFn ControlPlane & Step Functions Orchestration

## 1. Overview
本 Spec 定义 `pkg/workflow`、`cmd/controlplane` 与 `cmd/orchestration`（关联 RFC-0006）的行为契约，确保多函数 Step Functions 编排依赖 Dapr 持久化状态，并与管理面解耦。

---

## 2. Interface / API Contract
- **`pkg/workflow`**:
  - `ValidateWorkflow(w WorkflowSpec) error`：校验 `StartAt` 存在性、所有 `Next`/`Default` 目标可达性及终止状态合法性。
  - `DaprClient`：提供 `SaveState`、`GetState`、`PublishEvent` 接口。
- **`cmd/orchestration`**:
  - `POST /v1/workflows` -> `200 OK`
  - `POST /v1/workflows/{name}/executions` -> `202 Accepted`（或同步模式等待完成返回 `200 OK`），返回 `ExecutionRecord`。
  - `GET /v1/executions/{id}` -> 从 Dapr `statestore` 读取 `ExecutionRecord`。
  - `POST /v1/executions/{id}/callback` -> 恢复处于 `WaitingCallback` 状态的异步节点。
- **`cmd/controlplane`**:
  - `POST /v1/functions` / `GET /v1/functions`
  - `POST /v1/functions/render-helm` -> 返回 Helm Values YAML
  - `POST /v1/gitops/argocd-app` -> 返回 `argoproj.io/v1alpha1` `Application` YAML
  - `POST /v1/workflows` -> 校验 DSL 并保存

---

## 3. Acceptance Criteria (BDD)

### Feature: Step Functions 编排与 ControlPlane 管理

#### Scenario 1: [SPEC-ORCH-001] Step Functions 顺序 + Choice + Retry 执行与 Dapr State 持久化
- **Given** 一个包含 `Task`（支持重试）、`Choice` 与 `Pass` 的工作流定义，以及 Mock Dapr `statestore` 与下游函数端点
- **When** 触发 `POST /v1/workflows/{name}/executions`
- **Then** 引擎按拓扑执行节点、触发重试并走通分支，且最终状态与步骤历史完整写入 Dapr `statestore`
- **Mapped Test:** `go test -race ./cmd/orchestration/...`

#### Scenario 2: [SPEC-ORCH-002] Parallel 扇出/扇入与异步 Callback 恢复
- **Given** 包含 `Parallel` 分支或 `async` PubSub `Task` 的工作流
- **When** 启动执行并随后调用 `POST /v1/executions/{id}/callback`
- **Then** 工作流从等待态恢复并汇总结果进入 `Succeeded`
- **Mapped Test:** `go test -race ./cmd/orchestration/...`

#### Scenario 3: [SPEC-ORCH-003] ControlPlane 函数/Workflow 管理与 ArgoCD Application 生成
- **Given** `cmd/controlplane` 服务实例
- **When** 注册函数与工作流并请求生成 Helm Values 与 ArgoCD `Application`
- **Then** 返回合法的 Helm Values YAML 与 `argoproj.io/v1alpha1` `Application` 清单
- **Mapped Test:** `go test -race ./cmd/controlplane/...`
