# RFC-0013: 多租户安全鉴权、隔离计量与可观测性套件

- **Status:** Draft
- **Author:** qtopie & AI Pair
- **Created Date:** 2026-12-09
- **Target Category:** Phase C — Multi-tenancy Security & Observability

---

## 1. Summary

本提案落实 Roadmap Phase C 的多租户安全与可观测性能力：
1. **AuthN / AuthZ 与多租户隔离**：
   - `pkg/pulsefn` 扩展 `AuthMiddleware` 支持 OIDC/JWT（HS256/RS256 JWKS 或本地公钥验证）与租户上下文注入（`X-Tenant-ID` / `tenant` claim），兼容既有静态 Bearer Token。
   - ControlPlane 支持租户级资源隔离（`tenant` 字段过滤）、Token Bucket 网关限流与调用计量（Invocation 次数 & 估算 GB-s）。
   - `charts/pulsefn` 增强 `isolation.yaml` 与 `dapr-components.yaml`，支持按租户渲染独立 `Namespace`、`NetworkPolicy` 与 Dapr `scopes`。
2. **可观测性三件套**：
   - 在 `pkg/pulsefn`、`cmd/controlplane`、`cmd/orchestration` 暴露 Prometheus `/metrics` 端点（请求数、延迟直方图、冷启动/编排状态计数）与 OpenTelemetry Trace 上下文传播（`traceparent`）。
   - `charts/pulsefn` 新增可选 `observability` 配置（Prometheus `ServiceMonitor`、Loki 日志采集注解与 Grafana Dashboard ConfigMap）。

---

## 2. Detailed Design

### 2.1 JWT / OIDC 鉴权与租户计量 (`pkg/pulsefn`, `cmd/controlplane`)
- `pkg/pulsefn/auth.go`：
  - 支持 `PULSEFN_AUTH_TOKEN`（静态 Token）与 `PULSEFN_JWT_SECRET` / `PULSEFN_JWKS_URL`（JWT HS256/RS256）。
  - 验证通过后将 `TenantClaims{Subject, TenantID, Roles}` 写入 `context.Context`。
- `cmd/controlplane`：
  - `RateLimiterMiddleware`：按 `TenantID` 做令牌桶限流（超限返回 `429 Too Many Requests`）。
  - `GET /v1/metering`：返回各租户的调用次数与估算 `gbSeconds` 计量汇总。

### 2.2 Prometheus Metrics & OpenTelemetry (`pkg/pulsefn/telemetry.go`)
- 提供轻量无侵入 HTTP 中间件记录：
  - `pulsefn_http_requests_total{service,method,path,status}`
  - `pulsefn_http_request_duration_seconds{service,method,path}`
  - `GET /metrics` 输出 Prometheus 文本格式（放行鉴权或按配置受控）。
- 自动提取并透传 W3C `traceparent` 头，并在结构化日志中输出 `trace_id`。
