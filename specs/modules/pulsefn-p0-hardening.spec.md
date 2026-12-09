# Module Spec: PulseFn P0 Security & Concurrency Hardening

## 1. Overview
本 Spec 定义 RFC-0010 各项 P0 加固措施的行为契约与验收标准。

---

## 2. Acceptance Criteria (BDD)

### Feature: P0 安全、并发与构建加固

#### Scenario 1: [SPEC-SEC-001] Bearer Token 鉴权与健康探针放行
- **Given** 配置了 `PULSEFN_AUTH_TOKEN="secret-token"` 的 `controlplane` 或 `orchestration` 服务
- **When** 无 Token 访问业务接口与 `/healthz`
- **Then** 业务接口返回 `401 Unauthorized`，`/healthz` 返回 `200 OK`；携带正确 Bearer Token 时业务接口正常放行
- **Mapped Test:** `go test -race ./pkg/pulsefn/...`

#### Scenario 2: [SPEC-SEC-002] Orchestration `TaskToken` 脱敏、ETag 乐观锁与 SSRF 拦截
- **Given** 正在等待回调的工作流实例，以及指向 `http://127.0.0.1:3500/v1.0/secrets` 或 `http://169.254.169.254/` 的恶意 `Task.Resource`
- **When** 查询 `GET /v1/executions/{id}`、并发提交重复 `callback`、或触发 SSRF `Task`
- **Then** 查询响应不包含 `taskToken`；并发回调仅一次成功，冲突返回错误；SSRF 请求在发起前被拦截并返回 `Failed`
- **Mapped Test:** `go test -race ./cmd/orchestration/...`

#### Scenario 3: [SPEC-SEC-003] ControlPlane 事务切流与 Helm 安全基线
- **Given** `charts/pulsefn` 启用 `isolation.networkPolicy.enabled=true` 与 `daprComponents.redis.secretName=redis-auth`
- **When** 执行 `helm template` 与 `controlplane` 并发测试
- **Then** 渲染出 `NetworkPolicy`、`secretKeyRef` 与非 root `securityContext`
- **Mapped Test:** `testings/pulsefn/hardening_test.sh`
