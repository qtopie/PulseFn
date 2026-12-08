# Module Spec: Knative Traffic Splitting & Developer CLI

## 1. Overview
本 Spec 定义 Knative Revision 流量切分（灰度/回滚）与 `pulsefn init/dev/invoke` CLI 命令（关联 RFC-0009）的行为契约。

---

## 2. Interface / API Contract
- **TrafficTarget**: `{ revisionName?: string, tag?: string, percent: int, latestRevision?: bool }`
- **ControlPlane API**:
  - `POST /v1/functions/{name}/traffic`：接收 `{"traffic": [...]}`，校验 `sum(percent) == 100` 后更新持久化存储中的函数配置。
- **Helm Chart (`charts/pulsefn`)**:
  - `functions.<name>.traffic` 非空时渲染至 Knative `Service.spec.traffic`；为空时默认 `[{ percent: 100, latestRevision: true }]`。
- **CLI (`cmd/pulsefn`)**:
  - `pulsefn init [-name <name>] [-dir <dir>]`：生成 `main.go` 与 `f.yaml`。
  - `pulsefn dev [-f <f.yaml>] [-port <8080>]`：注入 `f.yaml` 环境变量并在本地启动函数进程。
  - `pulsefn invoke -url <url> [-data <json>] [-ce-type <type>]`：发送 HTTP 或 CloudEvents 请求。

---

## 3. Acceptance Criteria (BDD)

### Feature: Knative 灰度切流与开发者 CLI

#### Scenario 1: [SPEC-TD-001] ControlPlane 灰度切流与 Helm 渲染
- **Given** 已注册函数 `order-fn`
- **When** 调用 `POST /v1/functions/order-fn/traffic` 设置 `v1: 90%`、`v2: 10%`，并用生成的 Helm Values 执行 `helm template`
- **Then** ControlPlane 校验权重总和为 100% 并持久化，Helm 渲染出对应的 `spec.traffic` 切流规则；若权重之和不为 100 则返回 400
- **Mapped Test:** `go test -race ./cmd/controlplane/...` & `testings/pulsefn/traffic_dev_test.sh`

#### Scenario 2: [SPEC-TD-002] `pulsefn init` 与 `pulsefn invoke` 闭环
- **Given** 一个空临时目录
- **When** 执行 `pulsefn init -name my-fn -dir <dir>` 并校验生成的 `f.yaml`，再用 `pulsefn invoke` 调用本地 HTTP/CloudEvents 测试服务
- **Then** 生成的 `f.yaml` 通过 `ValidateManifest`，`invoke` 成功返回响应
- **Mapped Test:** `go test -race ./cmd/pulsefn/...` & `testings/pulsefn/traffic_dev_test.sh`
