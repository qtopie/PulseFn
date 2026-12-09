# Module Spec: ControlPlane GitOps Reconciler & `pulsefn deploy` / `logs` CLI

## 1. Overview
本 Spec 定义 RFC-0011 的行为契约与验收标准，涵盖 ControlPlane GitOps Reconciler 与 `pulsefn deploy` / `pulsefn logs` CLI 命令。

---

## 2. Acceptance Criteria (BDD)

### Feature: ControlPlane GitOps Reconciler
#### Scenario 1: [SPEC-GITOPS-001] 渲染并写入 Helm Values 至 GitOps 仓库
- **Given** ControlPlane 已注册函数 `hello-fn`，且配置了本地 GitOps 仓库路径 `CONTROLPLANE_GITOPS_REPO`
- **When** 调用 `POST /v1/reconcile`
- **Then** 返回 `200 OK` 及非空 `commitSha` 与 `valuesPath`，且目标 Helm Values 文件包含 `hello-fn` 完整配置并已提交至目标分支
- **Mapped Test:** `go test -race ./cmd/controlplane/...`

#### Scenario 2: [SPEC-GITOPS-002] 查询函数部署与就绪状态
- **Given** 已注册函数 `hello-fn`
- **When** 调用 `GET /v1/functions/hello-fn/status`
- **Then** 返回 `200 OK` 与结构化状态对象（`name`, `phase`, `lastSyncedAt`）
- **Mapped Test:** `go test -race ./cmd/controlplane/...`

### Feature: `pulsefn deploy` & `pulsefn logs`
#### Scenario 3: [SPEC-CLI-001] `pulsefn deploy` 注册并触发 Reconcile
- **Given** 包含合法 `f.yaml` 的函数目录与运行中的 ControlPlane 测试服务
- **When** 执行 `pulsefn deploy -f f.yaml --controlplane <url> --reconcile`
- **Then** ControlPlane 成功持久化该函数并执行一次 Reconcile，CLI 退出码为 0
- **Mapped Test:** `go test -race ./cmd/pulsefn/...`

#### Scenario 4: [SPEC-CLI-002] `pulsefn logs` 查询函数日志
- **Given** 注入模拟 `CommandRunner` 的 CLI 实例
- **When** 执行 `pulsefn logs -n hello-fn --namespace prod --tail 50`
- **Then** 组装正确的 `kubectl logs` 参数（含 `-l serving.knative.dev/service=hello-fn`、`-n prod`、`--tail=50`）并输出日志流
- **Mapped Test:** `go test -race ./cmd/pulsefn/...`
