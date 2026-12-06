# Module Spec: PulseFn Cloud-Native FaaS Underlying Capabilities

## 1. Overview
本 Spec 定义 **PulseFn** 云原生 FaaS 底层平台的核心能力契约，聚焦于**声明式双模调度（Terraform）、轻量函数运行时底座（Go）、资源防抢占隔离**，以及**可选的 MCP 协议聚合路由插件**（不包含任何业务功能）。

---

## 2. Interface / API Contract

### 2.1 Terraform Module: `terraform/modules/pulsefn-function`
- **Inputs (`variables.tf`)**:
  - `name`: 函数名称（K8s DNS Label）
  - `namespace`: 目标命名空间
  - `mode`: `"sync"` | `"async"`（默认 `"sync"`）
  - `image`: 标准 OCI 容器镜像
  - `port`: HTTP 监听端口（`mode = "sync"` 时有效，默认 `8080`）
  - `min_scale` / `max_scale`: 弹性副本上下限（默认 `0` / `10`）
  - `labels`: 通用自定义标签 Map（如可选注入 `mcp.pulsefn.dev/enabled: "true"`）
  - `runtime_class_name`: 可选沙箱运行时（如 `"gvisor"`，默认 `""`）
  - `node_selector` / `tolerations`: 节点池隔离调度配置（对接 TKE 超级节点或污点节点池）
  - `async_trigger`: 异步触发器配置（`mode = "async"` 时有效，支持 KEDA `type`、`metadata` 与可选 `authenticationRef`）
- **Outputs (`outputs.tf`)**:
  - `function_name`, `mode`, `endpoint`

### 2.2 Go Runtime Base (`pkg/pulsefn`)
- 提供 `RunHTTP(ctx, addr, handler)` 标准化启动器：
  - 自动挂载 `GET /healthz` ➔ 返回 `200 OK` `{"status":"ok"}`
  - 自动输出结构化 JSON 日志
  - 收到 `SIGINT` / `SIGTERM` 时执行优雅退出（Graceful Shutdown），在超时内排空在途请求

### 2.3 Optional Add-on: MCP Aggregator Gateway (`cmd/mcp-gateway`)
- 纯协议代理层，不承载业务逻辑：
  - 维护后端注册表（支持静态配置或 K8s Label 发现后端端点）
  - `GET /healthz` ➔ 返回 `200 OK`
  - `POST /mcp`：
    - `tools/list` ➔ 聚合所有已注册后端探测到的工具元信息
    - `tools/call` ➔ 按工具名透明代理转发至对应后端函数；未知工具返回 JSON-RPC `-32601`

### 2.4 Isolation Policy (`ResourceQuota` / `LimitRange` / `PriorityClass`)
- 为 FaaS 业务命名空间提供标准配额上限与低优先级保护，避免与集群核心组件发生资源抢占。

### 2.5 CLI & Dual-Format Manifest Contract (`cmd/pulsefn` & `specs/schemas/faas.schema.json`)
- **双格式解耦加载（JSON 优先，兼容 YAML）：**
  - 统一使用 `sigs.k8s.io/yaml` 解析清单，同时支持 `faas.json`（AI/自动化首选，遵循 `specs/schemas/faas.schema.json`）与 `f.yml` / `faas.yaml`（人工编写友好），且**严格保留 `env` 与 `labels` 键名大小写**（避免类似 Viper 的键名自动小写化问题）。
  - 未显式传入 `-f` 参数时，CLI 按顺序自动探测当前目录：`./faas.json` ➔ `./f.yml` ➔ `./faas.yaml`。
- **统一触发器抽象 (`triggers`)：**
  - 同步触发器：`http`、`cloudevents`（映射为 `mode = "sync"` / Knative `Service`）。
  - 异步触发器：`sqs`（映射为 KEDA `aws-sqs-queue` `ScaledJob`）与通用 `keda` 触发器（支持 `auth_ref` 引用 KEDA `TriggerAuthentication`，禁止在清单中硬编码密钥）。
  - 校验约束：同一函数内禁止混用同步触发器与异步触发器；若显式指定 `mode`，须与 `triggers` 类型一致。
- **Terraform 渲染输出：**
  - `pulsefn render` 将 `faas.json` / `f.yml` 渲染为与 `terraform/environments/pulsefn-local` 兼容的 `.tfvars.json`（包含 `async_triggers` 与 `authenticationRef`）。

---

## 3. Acceptance Criteria (BDD)

### Feature: PulseFn 云原生底层能力契约验证

#### Scenario 1: [SPEC-PFN-001] 统一 Terraform 模块双模校验与调度隔离
- **Given** `terraform/modules/pulsefn-function` 已实现 `sync` 与 `async` 双模渲染及 `node_selector`/`runtime_class_name` 变量
- **When** 对 `sync` 模式与 `async` 模式配置执行 `terraform init` 与 `terraform validate`
- **Then** 均返回退出码 0，`sync` 渲染为 Knative `Service`，`async` 渲染为 KEDA `ScaledJob`，且支持自定义标签与沙箱参数
- **Mapped Test:** `testings/pulsefn/pulsefn_test.sh:TestPulseFn_TerraformDualMode`

#### Scenario 2: [SPEC-PFN-002] Go 运行时底座 (`pkg/pulsefn`) 健康检查与优雅退出
- **Given** 基于 `pkg/pulsefn` 构建的最小同步探针服务正在监听端口
- **When** 请求 `GET /healthz` 并随后向进程发送 `SIGTERM` 信号
- **Then** `/healthz` 返回 `200 OK`；收到 `SIGTERM` 后进程完成优雅退出（退出码 0）且输出结构化 JSON 日志
- **Mapped Test:** `go test ./pkg/pulsefn/...`

#### Scenario 3: [SPEC-PFN-003] 异步 Job 探针退出码与无状态契约
- **Given** `examples/async-job-probe` 无状态异步探针已构建
- **When** 传入合法任务参数执行与传入失败/非法参数执行
- **Then** 合法执行返回退出码 0 与结构化 JSON 结果；失败执行返回非 0 退出码与错误摘要
- **Mapped Test:** `testings/pulsefn/pulsefn_test.sh:TestPulseFn_AsyncJobProbe`

#### Scenario 4: [SPEC-PFN-004] [可选插件] MCP Gateway 纯协议聚合与路由转发
- **Given** `cmd/mcp-gateway` 启动并注册了一个最小后端探针（提供 `ping` 工具）
- **When** 向网关发送 `POST /mcp` 的 `tools/list`、`tools/call`（`ping`）与未知工具调用
- **Then** `tools/list` 聚合返回 `ping`；合法 `tools/call` 透明转发并返回后端响应；未知工具返回 JSON-RPC `-32601`
- **Mapped Test:** `go test ./cmd/mcp-gateway/...`

#### Scenario 5: [SPEC-PFN-005] 命名空间资源配额与优先级隔离防抢占
- **Given** PulseFn 隔离清单定义了 `ResourceQuota`、`LimitRange` 与 `PriorityClass`
- **When** 对隔离配置执行结构与策略校验
- **Then** 明确限制了 CPU/Memory/Pods 上限与较低优先级，保障核心业务不被抢占
- **Mapped Test:** `testings/pulsefn/pulsefn_test.sh:TestPulseFn_IsolationPolicy`

#### Scenario 6: [SPEC-PFN-006] `faas.json` 与 `f.yml` 双格式解耦加载与大小写保留
- **Given** 存在内容等价的 `faas.json` 与 `f.yml` 清单，且包含大写键名的 `env`（如 `LOG_LEVEL`）
- **When** 执行 `pulsefn validate` 与 `pulsefn render`（含省略 `-f` 时的自动探测）
- **Then** 两者均校验通过并渲染出完全一致的 `.tfvars.json`，且 `env` / `labels` 键名大小写完整保留
- **Mapped Test:** `go test ./cmd/pulsefn/...`

#### Scenario 7: [SPEC-PFN-007] SQS / 事件触发器渲染与 Terraform `authenticationRef` 校验
- **Given** `faas.json` 或 `f.yml` 声明了 `sqs` 触发器（含 `queue_url`、`aws_region`、`auth_ref`）或混用了 `http` 与 `sqs`
- **When** 对合法 SQS 清单执行 `pulsefn render` 并传入 `terraform validate`，以及对混用触发器清单执行 `pulsefn validate`
- **Then** 合法 SQS 清单渲染为 KEDA `aws-sqs-queue` `ScaledJob` 配置（含 `authenticationRef`）且 `terraform validate` 返回 0；混用 `http` + `sqs` 触发器被校验拒绝
- **Mapped Test:** `go test ./cmd/pulsefn/...` & `testings/pulsefn/pulsefn_test.sh:TestPulseFn_TerraformDualMode`
