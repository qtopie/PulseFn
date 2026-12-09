# Module Spec: Scheduled Pre-warming & Orchestration Robustness

## 1. Overview
本 Spec 定义 RFC-0012 的行为契约与验收标准，涵盖定时预热策略、`WaitingCallback` 超时扫描与 DLQ、Cron 触发器以及 Claim-Check 大载荷卸载。

---

## 2. Acceptance Criteria (BDD)

### Feature: Scheduled Pre-warming
#### Scenario 1: [SPEC-PREWARM-001] 分时段 `minScale` 预热策略评估
- **Given** 函数 `checkout-api` 配置了预热规则（如 `08:00-22:00` `minScale: 3`，其余时间 `minScale: 0`）
- **When** 在 `10:00` 与 `23:30` 分别评估 `EvaluatePrewarm`
- **Then** `10:00` 生效 `minScale=3`，`23:30` 生效 `minScale=0`
- **Mapped Test:** `go test -race ./cmd/controlplane/...`

### Feature: Orchestration Sweeper, DLQ, Cron & Claim-Check
#### Scenario 2: [SPEC-ORCH-001] `WaitingCallback` 超时扫描与死信队列投递
- **Given** 处于 `WaitingCallback` 状态且 `callbackDeadline` 已过期的执行实例
- **When** Sweeper 执行一次扫描周期
- **Then** 实例状态流转为 `Failed`（`error` 含 `callback timeout`），且向 `workflow-dlq` 主题发布一条死信事件
- **Mapped Test:** `go test -race ./cmd/orchestration/...`

#### Scenario 3: [SPEC-ORCH-002] Workflow Cron 定时触发
- **Given** 注册了 `schedule: "* * * * *"` 的工作流
- **When** Cron 调度器触发当前分钟匹配
- **Then** 自动创建并启动一条新的工作流执行实例
- **Mapped Test:** `go test -race ./cmd/orchestration/...`

#### Scenario 4: [SPEC-ORCH-003] 大载荷 Claim-Check 卸载与还原
- **Given** 体积超过 `ORCHESTRATION_CLAIM_CHECK_BYTES` 阈值的工作流状态载荷
- **When** 保存执行状态并流转至下一步 Task
- **Then** 状态存储中仅保存 `_claimCheck` 引用，且下一步 Task 执行时自动还原完整原始载荷
- **Mapped Test:** `go test -race ./pkg/workflow/... ./cmd/orchestration/...`
