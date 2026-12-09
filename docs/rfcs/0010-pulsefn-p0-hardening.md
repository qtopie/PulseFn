# RFC-0010: PulseFn P0 安全、并发与构建加固

- **Status:** Approved
- **Author:** qtopie & AI Pair
- **Created Date:** 2026-12-09
- **Target Category:** Security, Concurrency & Production Hardening

---

## 1. Summary

本提案落实 Autopilot 独立架构评审报告（DomourNote `0101a2566c2b6f3d3c59f9315be7f034`）指出的全部 **5 项 P0 阻断与高危问题**：
1. **容器构建版本对齐**：将 `cmd/orchestration/Dockerfile` 与 `cmd/mcp-gateway/Dockerfile` 升级至 `golang:1.26-alpine`，与 `go.mod` 对齐。
2. **统一鉴权与 `TaskToken` 脱敏**：在 `pkg/pulsefn` 提供 `AuthMiddleware`（Bearer Token 常量时间比对，放行 `/healthz`），接入 `controlplane`、`orchestration`、`mcp-gateway`；外部 HTTP 接口返回 `ExecutionRecord` 时剥离 `TaskToken`。
3. **编排并发、错误传播与 SSRF 防护**：`pkg/workflow/dapr.go` 支持 Dapr ETag 乐观锁（`concurrency: first-write`）；`HandleCallback` 校验 ETag 防并发分叉；消除 `saveExecution` 吞错；`invokeHTTP` 校验 `Task.Resource` 拦截 loopback/元数据/非 HTTP(S) SSRF；`pkg/pulsefn/lambda` 补齐 `io.LimitReader`。
4. **ControlPlane 存储并发与模型对齐**：SQLite 强制 `SetMaxOpenConns(1)`；`SetTraffic` 使用事务化读写；`FunctionSpec` 补全 `asyncTriggers`、`runtimeClassName`、`nodeSelector`、`timeoutSeconds`。
5. **Helm Chart 安全基线**：`dapr-components.yaml` 支持 Redis `secretKeyRef`；新增可选 `NetworkPolicy`；为平台 Deployment 默认配置非 root `securityContext`。
