# RFC-0011: ControlPlane GitOps Reconciler 与 `pulsefn deploy` / `logs` CLI

- **Status:** Draft
- **Author:** qtopie & AI Pair
- **Created Date:** 2026-12-09
- **Target Category:** Phase A — Developer Experience & ControlPlane GitOps

---

## 1. Summary

本提案补齐 Roadmap Phase A 中尚未完成的两项能力：
1. **ControlPlane 真实 GitOps Reconciler**：在 `cmd/controlplane` 增加可插拔的 `GitOpsReconciler`，支持将已注册函数渲染为 Helm Values（`functions` 段落）并写入指定 Git 仓库分支（本地工作区或远端 Git），同时提供状态同步接口追踪 ArgoCD Sync / Knative Revision 就绪状态。
2. **CLI 运维命令补齐 (`cmd/pulsefn`)**：
   - `pulsefn deploy`：读取 `f.yaml` / `faas.json`，构建/推送镜像（或指定 `--image`），并向 ControlPlane 注册/更新函数，触发 Reconcile。
   - `pulsefn logs`：查询本地/集群函数日志（支持 `--name`、`--namespace`、`--tail`、`--follow`），底层封装 `kubectl logs` / Knative Revision Pod 标签选择器，并在无集群环境支持可测试的命令抽象。

---

## 2. Detailed Design

### 2.1 ControlPlane GitOps Reconciler (`cmd/controlplane/reconciler.go`)
- 配置环境变量：
  - `CONTROLPLANE_GITOPS_REPO`：GitOps 仓库路径或 URL（为空时运行在 dry-run/memory 模式）。
  - `CONTROLPLANE_GITOPS_BRANCH`：目标分支（默认 `main`）。
  - `CONTROLPLANE_GITOPS_VALUES_PATH`：写入的 Values 文件相对路径（默认 `charts/pulsefn/values-generated.yaml`）。
- API 端点：
  - `POST /v1/reconcile`：渲染当前所有已注册函数为 Helm Values YAML，写入 GitOps 仓库并提交（若配置了仓库），返回 `ReconcileResult`（包含 `commitSha`、`valuesPath`、`status`）。
  - `GET /v1/functions/{name}/status`：返回函数部署与就绪状态（`phase`: `Pending` | `Synced` | `Ready` | `Degraded`、`revision`、`lastSyncedAt`、`message`）。

### 2.2 `pulsefn deploy` & `pulsefn logs` (`cmd/pulsefn`)
- `pulsefn deploy -f f.yaml [--controlplane http://localhost:8080] [--token <bearer>] [--image <ref>] [--reconcile]`：
  - 解析并校验 `f.yaml` / `faas.json`；
  - 若未传 `--image` 且配置了构建器，可调用构建流程；
  - `POST /v1/functions` 注册函数，若指定 `--reconcile` 则调用 `POST /v1/reconcile`。
- `pulsefn logs -n <name> [--namespace default] [--tail 100] [--follow]`：
  - 通过可注入的 `CommandRunner` 调用 `kubectl logs -l serving.knative.dev/service=<name> -c user-container`（或 KEDA Job 标签）。
