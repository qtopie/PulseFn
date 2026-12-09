# Module Spec: Multi-tenancy Security & Observability Suite

## 1. Overview
本 Spec 定义 RFC-0013 的行为契约与验收标准，涵盖 OIDC/JWT 鉴权、租户隔离与计量、网关限流、Prometheus `/metrics` 与 OpenTelemetry Trace 透传。

---

## 2. Acceptance Criteria (BDD)

### Feature: JWT/OIDC AuthN & Tenant Isolation
#### Scenario 1: [SPEC-MT-001] JWT 验证与租户上下文提取
- **Given** 配置了 `PULSEFN_JWT_SECRET` 的 `AuthMiddleware`
- **When** 请求携带合法 HS256 JWT（含 `sub` 与 `tenant` claims）访问受保护接口
- **Then** 请求放行，且 handler 可从 `context.Context` 读取 `TenantID`；过期或签名错误的 JWT 返回 `401 Unauthorized`
- **Mapped Test:** `go test -race ./pkg/pulsefn/...`

#### Scenario 2: [SPEC-MT-002] 租户隔离、令牌桶限流与调用计量
- **Given** 租户 `tenant-a` 与 `tenant-b` 各自注册函数，且配置了限流阈值
- **When** `tenant-a` 查询函数列表或超出突发限流阈值
- **Then** `tenant-a` 仅可见自身函数；超限请求返回 `429 Too Many Requests`；`GET /v1/metering` 返回准确的调用次数与 `gbSeconds`
- **Mapped Test:** `go test -race ./cmd/controlplane/...`

### Feature: Observability & Helm Multi-tenant Isolation
#### Scenario 3: [SPEC-OBS-001] Prometheus `/metrics` 与 `traceparent` 透传
- **Given** 启用了可观测性中间件的服务
- **When** 携带 `traceparent` 请求业务接口后访问 `GET /metrics`
- **Then** 响应包含 `pulsefn_http_requests_total` 与 `pulsefn_http_request_duration_seconds`，且响应头回传/透传 `traceparent`
- **Mapped Test:** `go test -race ./pkg/pulsefn/...`

#### Scenario 4: [SPEC-OBS-002] Helm 多租户与可观测性模板渲染
- **Given** `charts/pulsefn` 启用 `tenants` 与 `observability.prometheus.enabled=true`
- **When** 执行 `helm template`
- **Then** 成功渲染租户独立 `Namespace`、带 `scopes` 的 Dapr 组件及 `ServiceMonitor`
- **Mapped Test:** `testings/pulsefn/helm_test.sh`
