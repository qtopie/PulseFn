# Module Spec: Polyglot Build, `cmd/lambda-shim` & Web Portal Dashboard

## 1. Overview
本 Spec 定义 RFC-0014 的行为契约与验收标准，涵盖多语言 `pulsefn build`、`cmd/lambda-shim` 运行时包装器以及 ControlPlane 内嵌 Web Portal Dashboard。

---

## 2. Acceptance Criteria (BDD)

### Feature: Polyglot `pulsefn build` & `cmd/lambda-shim`
#### Scenario 1: [SPEC-POLY-001] 按 `runtime` 自动路由构建命令
- **Given** 分别配置 `runtime: go` 与 `runtime: python3.11` 的 `f.yaml`
- **When** 执行 `pulsefn build -f f.yaml --dry-run`
- **Then** `go` 路由至 `ko build`，`python3.11` 路由至 `pack build`（或 `docker build`）
- **Mapped Test:** `go test -race ./cmd/pulsefn/...`

#### Scenario 2: [SPEC-POLY-002] `cmd/lambda-shim` 桥接 HTTP 请求至 Lambda Runtime API
- **Given** 启动的 `lambda-shim` 实例与模拟 Lambda 处理器（轮询 `/2018-06-01/runtime/invocation/next` 并回传 `/response`）
- **When** 向 `lambda-shim` 外部端口发送 HTTP POST 请求
- **Then** 请求载荷被投递至 Lambda 处理器，并将处理器回传的响应返回给调用方
- **Mapped Test:** `go test -race ./cmd/lambda-shim/...`

### Feature: Web Portal Dashboard
#### Scenario 3: [SPEC-UI-001] 访问内嵌 Web Portal Dashboard
- **Given** 启动的 `cmd/controlplane` 服务
- **When** 请求 `GET /ui/`
- **Then** 返回 `200 OK`、`Content-Type: text/html`，且页面包含函数管理、流量切分、在线调试与 DAG 状态机可视化视图
- **Mapped Test:** `go test -race ./cmd/controlplane/...`
