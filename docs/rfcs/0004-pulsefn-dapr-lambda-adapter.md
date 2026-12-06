# RFC-0004: PulseFn Dapr 集成与 AWS Lambda 生态适配层

- **Status:** Draft (待 Review / APPROVE)
- **Author:** qtopie & AI Pair
- **Created Date:** 2026-12-06
- **Target Category:** Cloud Native FaaS Infrastructure & Ecosystem Compatibility

---

## 1. Summary

本提案在 **PulseFn** 现有底座（RFC-0003：Knative Serving + KEDA + Terraform + `pkg/pulsefn`）之上，引入 **Dapr（按需注入 / Opt-in）** 与 **AWS Lambda 生态适配层（`pkg/pulsefn/lambda` + Dapr Component 模板）**。

目标是在不破坏 PulseFn “薄抽象、零强制 Sidecar 开销”原则的前提下，让熟悉 **AWS Lambda 生态**（API Gateway、SQS、SNS、S3、DynamoDB、Secrets Manager、EventBridge）的用户能够以极低的迁移成本将函数与工作负载无缝运行在 PulseFn（本地 MicroK8s 或生产 Kubernetes）之上。

---

## 2. Motivation (为什么需要 Dapr 与 AWS Lambda 适配？)

### 2.1 现有方案的生态缺口
Knative Serving 与 KEDA 解决了**算力弹性调度**（Scale-to-Zero、并发扩缩容、事件驱动一次性 Job），但真实 FaaS 业务往往高度依赖周边的**状态、消息、存储与密钥服务**：
- 在 AWS Lambda 生态中，开发者习惯通过事件源映射（SQS/SNS/S3/DynamoDB Streams/EventBridge）触发函数，并在函数内读写 DynamoDB、S3 或 Secrets Manager。
- 若仅提供 Knative + KEDA，开发者仍需在函数代码中硬编码特定云厂商 SDK（如 `aws-sdk-go-v2`）或自行维护连接池/重试逻辑，导致：
  1. **本地开发与生产割裂**：本地 MicroK8s 难以复现 DynamoDB/SQS/Secrets Manager 行为；
  2. **云厂商锁定**：同一函数代码无法无痛在 AWS、TKE 与本地私有集群间迁移；
  3. **迁移门槛高**：存量 AWS Lambda 函数（依赖 API Gateway/SQS 事件结构或 `AWS_LAMBDA_RUNTIME_API`）无法直接运行。

### 2.2 为什么选择 Dapr（而非自研 SDK 或重型 FaaS 框架）
1. **标准化云原语抽象**：Dapr 原生提供 State、Pub/Sub、Bindings、Secrets、Service Invocation 与 Workflows，且社区已内置 AWS（SQS/SNS/S3/DynamoDB/Secrets Manager）与开源组件（Redis/NATS/MinIO/K8s Secrets）的双向实现。
2. **环境解耦**：函数代码只调用本地 `localhost:3500` Dapr HTTP/gRPC API，本地用 Redis/NATS/MinIO，生产通过更换 Dapr `Component` YAML 即可切换至 AWS 托管服务，业务代码零改动。
3. **跨语言友好**：虽然 PulseFn 底座是 Go，但 Dapr Sidecar 使 Python、Node.js、Rust 等多语言函数容器都能平等获得状态与事件能力。

### 2.3 为什么必须坚持 Opt-in（按需注入）
- **避免 OpenFunction 式的重型耦合与冷启动惩罚**：注入 `daprd` Sidecar 会增加内存占用与冷启动延迟（约数百毫秒至 1 秒）。
- 因此，Dapr 必须作为**按函数粒度显式开启（`dapr.enabled = true`）**的可选能力：纯 HTTP/Webhook/轻量探针函数保持 `dapr.enabled = false`（零 Sidecar 开销）；需要状态、Pub/Sub 或云服务绑定的函数再按需开启。

---

## 3. Detailed Design (详细设计)

### 3.1 总体分层架构

```text
               [ 统一声明层: Terraform pulsefn-function (dapr.enabled = true/false) ]
                                                  │
        ┌─────────────────────────────────────────┴─────────────────────────────────────────┐
        ▼ (mode = "sync" / Knative Service)                                                 ▼ (mode = "async" / KEDA ScaledJob)
┌───────────────────────────────────────────────────┐                             ┌───────────────────────────────────────────────────┐
│ Pod: user-container + queue-proxy + [daprd*]      │                             │ Pod: runner + [daprd*]                            │
│  • 可选注入 dapr.io/* 注解                         │                             │  • 短生命周期任务完成后需优雅关闭 daprd (/shutdown)   │
│  • 可选 AWS Lambda Adapter (HTTP/Event 转换)       │                             │  • 支持 SQS/NATS/EventBridge 事件载荷解析          │
└────────────────────────┬──────────────────────────┘                             └────────────────────────┬──────────────────────────┘
                         │ localhost:3500 (HTTP/gRPC)                                                      │
                         ▼                                                                                 ▼
               [ Dapr Components (环境可替换) ]
               • statestore  : Redis (Local)       <──> AWS DynamoDB (Prod)
               • pubsub      : NATS / Redis (Local)<──> AWS SQS / SNS (Prod)
               • objectstore : MinIO (Local)       <──> AWS S3 (Prod)
               • secretstore : K8s Secrets (Local) <──> AWS Secrets Manager (Prod)
```

### 3.2 Terraform 编排层扩展 (`terraform/modules/pulsefn-function/`)
在 `variables.tf` 中新增可选 `dapr` 对象变量（默认禁用）：
```hcl
variable "dapr" {
  description = "Optional Dapr sidecar configuration for the function"
  type = object({
    enabled            = optional(bool, false)
    app_id             = optional(string, "")      # 默认回退为 var.name
    app_port           = optional(number, 0)       # sync 模式默认回退为 var.port；async 模式可为 0
    app_protocol       = optional(string, "http")
    log_level          = optional(string, "info")
    enable_api_logging = optional(bool, false)
  })
  default = { enabled = false }
}
```
- **注解注入**：当 `var.dapr.enabled == true` 时，向 Pod Template `metadata.annotations` 注入：
  - `dapr.io/enabled: "true"`
  - `dapr.io/app-id: coalesce(var.dapr.app_id, var.name)`
  - `dapr.io/app-protocol: var.dapr.app_protocol`
  - `dapr.io/log-level: var.dapr.log_level`
  - 若 `mode == "sync"` 或 `app_port > 0`，注入 `dapr.io/app-port: tostring(...)`。
- **Async Job 生命周期处理**：KEDA `ScaledJob` 中若开启 Dapr，容器退出前需支持调用 `POST http://localhost:3500/v1.0/shutdown`（由 `pkg/pulsefn` 自动封装），避免 `daprd` 阻止 Job Pod 正常结束（Completed）。

### 3.3 新增 Dapr 组件基建模块 (`terraform/modules/pulsefn-dapr-components/`)
提供标准化 Dapr `Component` 资源渲染，通过 `backend_profile = "local" | "aws"` 切换底层实现：
- `statestore`（`local` ➔ `state.redis`；`aws` ➔ `state.aws.dynamodb`）
- `pubsub`（`local` ➔ `pubsub.nats` 或 `pubsub.redis`；`aws` ➔ `pubsub.aws.snssqs`）
- `objectstore`（`local` ➔ `bindings.aws.s3` 指向 MinIO endpoint；`aws` ➔ `bindings.aws.s3` + IRSA）
- `secretstore`（`local` ➔ `secretstores.kubernetes`；`aws` ➔ `secretstores.aws.secretmanager`）

### 3.4 AWS Lambda 生态适配层 (`pkg/pulsefn/lambda/` & Runtime Shim)
分两层降低存量 AWS Lambda 迁移成本：
1. **事件与协议适配器（`pkg/pulsefn/lambda`）**：
   - **API Gateway Adapter**：将标准 HTTP 请求（Method、Path、Headers、QueryStringParameters、Body）转换为 `APIGatewayProxyRequest` / `APIGatewayV2HTTPRequest`，并将 `APIGatewayProxyResponse`（StatusCode、Headers、Body）写回 HTTP 响应。
   - **Event Envelope Adapter**：支持将 Dapr Pub/Sub（CloudEvents）或 Binding 载荷映射为标准 `SQSEvent`、`S3Event`、`EventBridgeEvent`，供业务 Handler 统一消费。
   - **Dapr Sidecar Helper**：提供轻量 `ShutdownDapr(ctx)`（供 `async` Job 退出前关闭 `daprd`）以及状态/绑定最小客户端封装。
2. **AWS Lambda Runtime API Shim（`cmd/lambda-shim` 或 `pkg/pulsefn/lambda/ric`）**：
   - 在 Pod 内或包装进程暴露兼容 `AWS_LAMBDA_RUNTIME_API` 的本地端点：
     - `GET /2018-06-01/runtime/invocation/next`
     - `POST /2018-06-01/runtime/invocation/{AwsRequestId}/response`
     - `POST /2018-06-01/runtime/invocation/{AwsRequestId}/error`
   - 使基于 AWS Lambda Base Image / Custom Runtime 构建的存量函数容器无需修改业务代码即可响应 Knative HTTP 与 Dapr 事件。

---

## 4. Alternatives Considered (备选方案对比)

| 方案 | 优点 | 缺点 / 未采用原因 |
| :--- | :--- | :--- |
| **强绑定 OpenFunction** | 内置 Dapr + KEDA + Knative 集成 | 引入重型 CRD Operator 与私有函数签名，难以调试与局部裁剪 |
| **自研多云抽象 SDK** | 无 Sidecar 进程 | 需自行维护 SQS/DynamoDB/S3/Redis/NATS 等数十种驱动，维护成本极高，且仅限 Go 语言 |
| **Dapr Opt-in + Lambda Adapter（本方案）** | 保留 Knative/KEDA 标准原语；零侵入按需开启 Sidecar；复刻 AWS Lambda 生态体验 | 需维护一份 `pulsefn-dapr-components` 模板与轻量 Lambda Shim（复杂度可控） |

---

## 5. Security & Performance Considerations (安全性与性能评估)

1. **冷启动与资源开销**：
   - `dapr.enabled = false` 时冷启动与内存占用**完全不受影响**。
   - `dapr.enabled = true` 时，`daprd` Sidecar 默认限制约 `50m CPU / 64Mi RAM`；需在 `ResourceQuota` 与 `LimitRange` 规划中预留 Sidecar 配额。
2. **Pod 生命周期与僵尸 Sidecar 防护**：
   - `ScaledJob` 场景下，如果主容器退出但 `daprd` 仍在运行，Kubernetes Job 无法进入 `Completed` 状态。本方案强制在 `pkg/pulsefn` 退出钩子中调用 Dapr `/v1.0/shutdown`（或使用 K8s Native Sidecar `initContainers` `restartPolicy: Always`，MicroK8s v1.36.2 原生支持）。
3. **安全与最小权限**：
   - 生产环境通过 Dapr `Component` 结合 AWS IRSA / K8s ServiceAccount 授权，避免在函数环境变量中明文存放 `AWS_ACCESS_KEY_ID` / `AWS_SECRET_ACCESS_KEY`；
   - 通过 Dapr `Scope` 限制单个 `app-id` 仅能访问授权的 `statestore` / `pubsub` / `secretstore`。
