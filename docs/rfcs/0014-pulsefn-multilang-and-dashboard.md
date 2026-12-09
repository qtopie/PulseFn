# RFC-0014: 多语言构建路由、`cmd/lambda-shim` 与 Web Portal Dashboard

- **Status:** Draft
- **Author:** qtopie & AI Pair
- **Created Date:** 2026-12-09
- **Target Category:** Phase D — Polyglot Ecosystem & Web Console

---

## 1. Summary

本提案落实 Roadmap Phase D 的多语言生态与控制台 UI 能力：
1. **多语言自动构建 (`pulsefn build`) & `cmd/lambda-shim`**：
   - 新增 `pulsefn build -f f.yaml [--push]`：根据 `runtime` 自动路由构建策略——`go` 使用 `ko build`；`python` / `nodejs` / `rust` 使用 Buildpacks (`pack build`) 或 `docker build`（生成默认/自定义 Dockerfile）。
   - 新增 `cmd/lambda-shim`：独立 Lambda Runtime Interface 包装进程与 `Dockerfile`，用于将遵循 AWS Lambda HTTP Runtime API 的多语言函数无缝托管至 Knative / KEDA。
2. **Web Portal Dashboard (`cmd/controlplane/ui`)**：
   - 在 `cmd/controlplane` 内嵌轻量级零构建依赖 Web Portal（`GET /ui/`），提供：
     - 函数列表、规格查看、灰度流量切分调整与在线触发调试；
     - Step Functions 工作流 DAG 状态机可视化（SVG/Mermaid/Canvas）与执行轨迹（Execution History）排查。

---

## 2. Detailed Design

### 2.1 `pulsefn build` (`cmd/pulsefn`)
- 路由表：
  - `go` / `go1.x`: `ko build --bare ...`
  - `python*` / `nodejs*` / `rust*`: 优先检测 `pack`（Cloud Native Buildpacks），回退至 `docker build`。
- 通过 `CommandRunner` 抽象执行外部构建命令，便于单元测试与 dry-run（`--dry-run` 打印将执行的构建命令）。

### 2.2 `cmd/lambda-shim`
- 启动本地 HTTP 服务监听 Lambda Runtime API（`/2018-06-01/runtime/invocation/next`、`/response`、`/error`），拉起子进程处理器，并将外部 Knative HTTP / CloudEvents 请求桥接至 Lambda Invocation 队列。

### 2.3 Web Portal Dashboard (`cmd/controlplane`)
- 使用 Go `embed.FS` 嵌入静态 HTML/CSS/JS 单页应用（无需 Node.js 构建链，保持 `go build` 单二进制交付）。
- 通过 ControlPlane 现有 `/v1/functions`、`/v1/functions/{name}/traffic`、`/v1/workflows` 与 Orchestration `/v1/executions` API 完成交互与 DAG 渲染。
