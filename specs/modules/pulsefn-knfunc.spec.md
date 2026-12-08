# Module Spec: PulseFn Knative Functions First-Class Support

## 1. Overview
本 Spec 定义 `pkg/pulsefn/knfunc`、`cmd/pulsefn`（`f.yaml` / `func.yaml` 解析）与 `cmd/orchestration`（CloudEvents 投递）的行为契约（关联 RFC-0007）。

---

## 2. Interface / API Contract
- **`pkg/pulsefn/knfunc`**:
  - `CloudEvent`：标准 CloudEvents v1.0 结构体（`ID`, `Source`, `SpecVersion`, `Type`, `DataContentType`, `Data`）。
  - `DecodeCloudEvent(r *http.Request) (CloudEvent, error)`：兼容 Binary Mode（`ce-*` headers）与 Structured Mode（`application/cloudevents+json`）。
  - `NewCloudEventHandler(fn func(ctx context.Context, ev CloudEvent) (*CloudEvent, error)) http.Handler`：自动解码入站 CloudEvent 并以 Binary Mode 写回响应事件。
- **`cmd/pulsefn`**:
  - `defaultManifestCandidates`: `["f.yaml", "f.yml", "func.yaml", "faas.json", "faas.yaml"]`。
  - 原生映射 Knative `func.yaml` 的 `run.envs`、`deploy.labels`、`deploy.options.scale`（`min` / `max` / `target`）到 Helm Values 与 Terraform TFVars。
- **`cmd/orchestration`**:
  - `StateSpec` 新增 `Protocol`（`"http"` | `"cloudevents"`）、`EventType`、`EventSource`。当 `Protocol == "cloudevents"` 时，`Task` 请求附带 `ce-specversion: "1.0"`、`ce-id`、`ce-type`、`ce-source`。

---

## 3. Acceptance Criteria (BDD)

### Feature: Knative Functions 一等公民支持

#### Scenario 1: [SPEC-KNFN-001] `f.yaml` 与 `func.yaml` 原生解析与 Helm 渲染
- **Given** 一个采用 Knative `func.yaml` 结构的 `f.yaml`（含 `run.envs`、`deploy.options.scale`、`deploy.labels` 与 `dapr.enabled: true`）
- **When** 执行 `pulsefn validate -f f.yaml` 与 `pulsefn render -f f.yaml -format helm`
- **Then** 正确映射环境变量、扩缩容边界、标签与 Dapr 配置到 Helm Values YAML
- **Mapped Test:** `go test -race ./cmd/pulsefn/...` & `testings/pulsefn/knfunc_test.sh`

#### Scenario 2: [SPEC-KNFN-002] CloudEvents v1.0 Binary 与 Structured 双向编解码
- **Given** 基于 `knfunc.NewCloudEventHandler` 构建的 Knative Function
- **When** 分别发送 Binary Mode（`ce-specversion: 1.0`）与 Structured Mode（`application/cloudevents+json`）请求
- **Then** Handler 正确解析 `CloudEvent` 并返回含 `ce-id`/`ce-type`/`ce-source` 的响应
- **Mapped Test:** `go test -race ./pkg/pulsefn/knfunc/...`

#### Scenario 3: [SPEC-KNFN-003] Step Functions Orchestration 以 CloudEvents 调用 Knative Function
- **Given** `StateSpec` 配置了 `protocol: "cloudevents"`, `eventType: "order.created"`, `eventSource: "pulsefn/orchestrator"`
- **When** `cmd/orchestration` 执行该 `Task`
- **Then** 下游 Knative Function 收到标准 CloudEvents `ce-*` 请求头并成功完成编排
- **Mapped Test:** `go test -race ./cmd/orchestration/...`

#### Scenario 4: [SPEC-KNFN-004] 从开发到上线的完整生命周期 E2E 验证
- **Given** 本地具备 `go`、`ko`、MicroK8s containerd、`helm`、Knative Serving + Kourier 与 Dapr + Redis
- **When** 执行 `testings/pulsefn/e2e_lifecycle_test.sh`（覆盖 Dev `f.yaml` ➔ `ko` 构建导入 ➔ Helm 打包部署 ➔ ControlPlane ArgoCD 生成与工作流同步 ➔ Kourier 直连与 Orchestration CloudEvents 编排落盘）
- **Then** 5 个阶段全部断言通过，且临时验证命名空间清理完成
- **Mapped Test:** `testings/pulsefn/e2e_lifecycle_test.sh`
