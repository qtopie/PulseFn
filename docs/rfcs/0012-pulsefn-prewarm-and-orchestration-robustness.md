# RFC-0012: 定时预热调度与异步编排鲁棒性增强

- **Status:** Draft
- **Author:** qtopie & AI Pair
- **Created Date:** 2026-12-09
- **Target Category:** Phase B — Progressive Delivery & Orchestration Robustness

---

## 1. Summary

本提案补齐 Roadmap Phase B 中剩余的生产级冷启动治理与异步编排鲁棒性能力：
1. **波峰前定时预热（Scheduled Pre-warming）**：在 `f.yaml`、`cmd/controlplane` 与 `charts/pulsefn` 支持分时段 `minScale` 调度策略，并在 ControlPlane 内置调度器按周期评估生效的 `minScale`。
2. **异步编排鲁棒性（`cmd/orchestration` & `pkg/workflow`）**：
   - `WaitingCallback` 超时扫描器（Sweeper）与死信队列（DLQ）；
   - Cron 定时触发工作流（Workflow Cron Triggers）；
   - 大载荷 Claim-Check 模式（超出阈值自动卸载至 Dapr `objectstore`）。

---

## 2. Detailed Design

### 2.1 定时预热 (`PrewarmSchedule`)
- `FunctionSpec` 新增 `prewarmSchedules []PrewarmSchedule`：
  - `name`、`cron`（或 `startHour`/`endHour` + `timezone`）、`minScale`（int >= 0）。
- `charts/pulsefn/templates/functions-sync.yaml` 支持渲染 KEDA Cron Scaler 或标注预热策略；ControlPlane 提供 `EvaluatePrewarm(now time.Time)` 计算当前应生效的 `minScale`，并通过 `POST /v1/prewarm/evaluate` 触发即时评估。

### 2.2 `WaitingCallback` 超时扫描器与 DLQ (`cmd/orchestration`)
- `ExecutionRecord` 记录 `callbackDeadline`（RFC3339，由 `Task` 状态 `TimeoutSeconds` 或全局默认 `ORCHESTRATION_CALLBACK_TIMEOUT` 决定）。
- 后台 `Sweeper` 定期扫描处于 `WaitingCallback` 且已超过 `callbackDeadline` 的执行实例：
  - 通过 ETag 乐观锁将状态流转为 `Failed`（`error: "callback timeout"`）；
  - 将超时/失败事件发布至 Dapr PubSub 死信主题（默认 `workflow-dlq`）。

### 2.3 Workflow Cron 触发器
- `WorkflowSpec` 新增可选 `schedule`（标准 5 段 Cron 表达式）。
- `cmd/orchestration` 注册时记录带 `schedule` 的工作流，后台调度器按分钟级 Tick 匹配并自动触发 `StartExecution`。

### 2.4 大载荷 Claim-Check (`pkg/workflow/dapr.go` & `cmd/orchestration`)
- 当输入/状态载荷超过阈值（默认 `ORCHESTRATION_CLAIM_CHECK_BYTES`，如 64KB）时，自动将原始载荷写入 Dapr `objectstore`（或 State 分片键），状态中仅保留 `{"_claimCheck": true, "store": "...", "key": "...", "size": ...}`，在执行下一步 Task 前自动解引用还原。
