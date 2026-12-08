# PulseFn Product Roadmap & Evolution Backlog

> 本文档沉淀 PulseFn 从“云原生 FaaS 技术底座（RFC-0001 ~ RFC-0007）”向“完整可交付 FaaS 产品”演进的路线图，并吸收了《高德 Serverless 平台建设及实践》在端云一体、灰度回滚、智能预热与研发效能方面的工程经验。

---

## 1. 当前已具备能力 (Baseline: RFC-0001 ~ RFC-0007)
- **双模算力底座**：Knative Serving（`mode: sync` 0↔N）+ KEDA `ScaledJob`（`mode: async` 事件驱动一次性 Job）。
- **可移植状态与事件中间件**：Dapr Opt-in（`statestore` / `pubsub` / `objectstore` / `secretstore`，`local` ↔ `aws` 双配置，规避 `queue-proxy` `:9090` 端口冲突）。
- **一等公民生态兼容**：原生支持 `f.yaml` / `func.yaml`（Knative Functions + CloudEvents v1.0）与 `pkg/pulsefn/lambda`（API Gateway / SQS / RuntimeShim）。
- **自研平台双子星**：`cmd/controlplane`（函数/工作流管理 + Helm/ArgoCD GitOps 渲染）+ `cmd/orchestration`（基于 Dapr State & PubSub 的 Step Functions 引擎）。
- **多集群独立交付**：`charts/pulsefn` 独立 Helm Chart（兼容 MicroK8s / 标准 K8s / Rancher）与 `ko` 零 Dockerfile 构建链路。

---

## 2. 演进路线图 (Phased Roadmap)

### Phase A — 研发体验与控制面闭环（P0，建议 RFC-0008）
1. **ControlPlane 持久化与真实 GitOps Reconciler**：
   - 将内存注册表升级为持久化存储（SQLite / Postgres / Dapr State）；
   - 实现自动写入 Helm Values 至 Git 仓库并追踪 ArgoCD Sync / Knative Revision 就绪状态。
2. **借鉴高德 `xbus-cloud` 思想 — 打造 `pulsefn dev` 本地同构沙盒**：
   - 单命令拉起本地函数 + 本地 Dapr + 轻量模拟 Orchestration，做到本地调试与云端行为一致。
3. **日常运维 CLI 补齐**：
   - 新增 `pulsefn init`（模板脚手架）、`pulsefn deploy`、`pulsefn invoke`、`pulsefn logs`。

### Phase B — 生产级发布与冷启动治理（P0/P1，借鉴高德实践）
1. **灰度切流与秒级回滚（Knative Revision Traffic）**：
   - 在 `f.yaml`、`charts/pulsefn/templates/functions-sync.yaml` 与 `cmd/controlplane` 开放 `traffic` 路由切分（如 `v1: 90%`, `v2: 10%`），实现按比例灰度与秒级回滚。
2. **波峰前定时预热（Scheduled Pre-warming）**：
   - 在 `f.yaml` 与 `cmd/controlplane` 支持分时段 `minScale` 调度策略（高峰期保持热实例，低谷期缩容至 0）。
3. **异步编排鲁棒性**：
   - `cmd/orchestration` 增加异步 `WaitingCallback` 超时扫描器（Sweeper）与死信队列（DLQ）；
   - 增加 Cron 定时触发器与大载荷 Claim-Check（自动卸载至 Dapr `objectstore`）。

### Phase C — 多租户安全与可观测性（P1）
1. **AuthN / AuthZ 与租户隔离**：API Key / OIDC / JWT 鉴权、按租户隔离 Namespace + `NetworkPolicy` + Dapr `Scope`、网关限流与调用计量（Invocation / GB-s）。
2. **可观测性三件套**：接入 Loki 留存 Scale-to-Zero 历史日志、Prometheus + Grafana 指标大盘（冷启动/P99/并发度）、OpenTelemetry 全链路追踪。

### Phase D — 多语言生态与控制台 UI（P2）
1. **多语言自动构建**：`pulsefn build` 根据 `runtime` 自动路由 `ko`（Go）或 Buildpacks/BuildKit（Python/Node.js/Rust），并补齐 `cmd/lambda-shim` 独立包装镜像。
2. **Web Portal Dashboard**：函数管理、在线触发调试、Step Functions DAG 状态机可视化与执行轨迹排查。
