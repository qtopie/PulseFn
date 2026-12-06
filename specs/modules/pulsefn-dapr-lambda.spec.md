# Module Spec: PulseFn Dapr Opt-in & AWS Lambda Ecosystem Adapter

## 1. Overview
本 Spec 定义 **PulseFn** 平台在 **Dapr 按需集成（Opt-in）** 与 **AWS Lambda 生态适配层** 上的行为契约（关联 RFC-0004），确保在不破坏现有 `pulsefn-faas.spec.md` 薄抽象与零开销路径的前提下，提供可移植的状态、消息、绑定及 AWS Lambda 兼容能力。

---

## 2. Interface / API Contract

### 2.1 Terraform Module Extension: `terraform/modules/pulsefn-function`
- **新增 Input (`variables.tf`)**:
  - `dapr`: `object({ enabled = bool, app_id = string, app_port = number, app_protocol = string, log_level = string, enable_api_logging = bool })`，默认 `{ enabled = false }`。
- **渲染契约**:
  - `dapr.enabled = false`：不注入任何 `dapr.io/*` 注解（保持零 Sidecar 开销）。
  - `dapr.enabled = true`：向 Knative `Service` 或 KEDA `ScaledJob` Pod Template 注入 `dapr.io/enabled: "true"`、`dapr.io/app-id`、`dapr.io/app-protocol`、`dapr.io/log-level`（`sync` 模式额外注入 `dapr.io/app-port`）。

### 2.2 Terraform Module: `terraform/modules/pulsefn-dapr-components`
- **Inputs**:
  - `namespace`: 目标命名空间（如 `pulsefn-workloads`）
  - `backend_profile`: `"local"` | `"aws"`
  - `components`: 启用的标准组件映射（`statestore`, `pubsub`, `objectstore`, `secretstore`）与连接参数
- **Outputs**:
  - 已渲染的 Dapr `Component`（`dapr.io/v1alpha1`）名称列表。

### 2.3 Go Adapter Package: `pkg/pulsefn/lambda`
- **API Gateway Adapter**:
  - `NewAPIGatewayHandler(fn func(ctx context.Context, req APIGatewayProxyRequest) (APIGatewayProxyResponse, error)) http.Handler`
  - 自动将 HTTP 请求映射为 `APIGatewayProxyRequest`，并将返回的 `StatusCode`、`Headers`、`Body` 写回标准 HTTP 响应。
- **Event Envelope Adapter**:
  - `DecodeSQSEvent(r *http.Request) (SQSEvent, error)`：兼容原生 `SQSEvent` 与 Dapr Pub/Sub CloudEvents 封装。
- **Dapr Lifecycle Helper**:
  - `ShutdownDapr(ctx context.Context, daprHTTPPort int) error`：向 `http://127.0.0.1:<port>/v1.0/shutdown` 发送 POST 请求，供一次性 `ScaledJob` 退出前优雅终止 Sidecar。

### 2.4 AWS Lambda Runtime API Shim (`pkg/pulsefn/lambda/ric` 或 `cmd/lambda-shim`)
- 暴露兼容 `AWS_LAMBDA_RUNTIME_API` 的本地 HTTP 端点：
  - `GET /2018-06-01/runtime/invocation/next`
  - `POST /2018-06-01/runtime/invocation/{awsRequestID}/response`
  - `POST /2018-06-01/runtime/invocation/{awsRequestID}/error`
- 将入站 HTTP/Knative 请求投递至 `next` 队列，并等待对应 `response` 或 `error` 后返回调用方。

---

## 3. Acceptance Criteria (BDD)

### Feature: Dapr 按需注入与 AWS Lambda 生态适配

#### Scenario 1: [SPEC-DAPR-001] Terraform Dapr Opt-in 注解渲染与零开销隔离
- **Given** `terraform/modules/pulsefn-function` 配置了两个函数：`fn-plain`（`dapr.enabled = false`）与 `fn-dapr`（`dapr.enabled = true`）
- **When** 执行 `terraform validate` 与 `terraform plan`
- **Then** `fn-plain` 不包含任何 `dapr.io/*` 注解；`fn-dapr` 正确渲染 `dapr.io/enabled = "true"`、`dapr.io/app-id` 与 `dapr.io/app-port`
- **Mapped Test:** `testings/pulsefn/dapr_lambda_test.sh:TestDapr_TerraformOptIn`

#### Scenario 2: [SPEC-DAPR-002] Dapr Component 环境切换（Local vs AWS）
- **Given** `terraform/modules/pulsefn-dapr-components` 支持 `backend_profile = "local"` 与 `"aws"`
- **When** 分别以 `"local"` 和 `"aws"` 模式执行渲染校验
- **Then** `"local"` 模式渲染为 Redis/NATS/K8s Secrets 组件；`"aws"` 模式渲染为 AWS DynamoDB/SNS-SQS/S3/Secrets Manager 组件
- **Mapped Test:** `testings/pulsefn/dapr_lambda_test.sh:TestDapr_ComponentProfiles`

#### Scenario 3: [SPEC-DAPR-003] AWS Lambda API Gateway 事件适配器转换
- **Given** 一个基于 `pkg/pulsefn/lambda.NewAPIGatewayHandler` 构建的同步函数
- **When** 发送带 Query 参数、Header 与 JSON Body 的 HTTP POST 请求
- **Then** Handler 收到完整的 `APIGatewayProxyRequest`，并返回标准 HTTP 状态码、响应头与响应体
- **Mapped Test:** `go test ./pkg/pulsefn/lambda/...`

#### Scenario 4: [SPEC-DAPR-004] AWS Lambda Runtime API Shim 兼容执行
- **Given** `lambda-shim` 启动并连接一个模拟 AWS Lambda Runtime 客户端（轮询 `/next` 并提交 `/response`）
- **When** 向 `lambda-shim` 对外 HTTP 端口发送业务请求
- **Then** 请求经 `/next` 投递给 Runtime 客户端并在收到 `/response` 后原样返回 `200 OK`；若收到 `/error` 则返回 `500` 及错误摘要
- **Mapped Test:** `go test ./pkg/pulsefn/lambda/...`

#### Scenario 5: [SPEC-DAPR-005] MicroK8s 集群内 Knative + Dapr Sidecar 端到端验证
- **Given** MicroK8s 集群已安装 Dapr 控制面与 Redis/NATS 组件，并部署开启 `dapr.enabled = true` 的测试函数
- **When** 调用该函数写入并读取 Dapr State（或触发 Pub/Sub），并验证 `ShutdownDapr` 退出行为
- **Then** 函数在冷启动后成功通过 `localhost:3500` 完成状态读写且无僵尸 Sidecar 残留
- **Mapped Test:** `testings/pulsefn/dapr_lambda_test.sh:TestDapr_LiveClusterIntegration`
