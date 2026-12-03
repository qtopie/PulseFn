# Module Spec: Serverless Serving (Knative Container CaaS)

## 1. Overview
本模块定义了基于 Kubernetes 运行容器级 Serverless（Knative Serving）的核心行为契约，涵盖服务声明式创建、自动缩容至 0、请求感知冷启动缓冲以及基于并发指标的动态扩缩容。

---

## 2. Interface / API Contract

### Inputs
- **Knative Service Manifest**:
  - `metadata.name`: 服务名称
  - `spec.template.spec.containers[0].image`: 任意标准 Docker/OCI 镜像
  - `metadata.annotations["autoscaling.knative.dev/min-scale"]`: 最小副本数（支持 `"0"`）
  - `metadata.annotations["autoscaling.knative.dev/target"]`: 单实例目标并发请求数阈值

### Outputs
- **Service Status**:
  - `status.url`: 服务对外暴露的访问域名
  - `status.conditions`: Ready / ConfigurationsReady / RoutesReady 状态标记
- **HTTP Response**:
  - 客户端通过 Gateway 访问该 URL 返回状态码 200 OK 及应用响应体

### Invariants & Errors
- 流量静默超过保留周期后，所属 Pod 副本数必须收敛为 0。
- 当 Pod 数量为 0 时进入的 HTTP 请求，网关必须缓冲等待冷启动，禁止直接返回 502/503。

---

## 3. Acceptance Criteria (BDD)

### Feature: 容器级 Serverless 核心生命周期与弹性调谐

#### Scenario 1: [SPEC-SRV-001] 声明式注册服务并生成路由
- **Given** Kubernetes 集群已就绪 Knative Serving 与 Kourier 网关
- **When** 开发者下发声明为 `min-scale: "0"` 的 Knative Service 配置
- **Then** 控制面成功创建对应的 Revision 与 Route，并在 30 秒内分配可解析的 `status.url`
- **Mapped Test:** `testings/serverless/serving_test.sh:TestServerless_DeployAndRoute`

#### Scenario 2: [SPEC-SRV-002] 流量静默期后自动缩容至零 (Scale-to-Zero)
- **Given** 某 Knative Service 当前处于 Running 状态且无任何入站 HTTP 流量
- **When** 流量静默时长超过 `scale-to-zero-pod-retention-period`
- **Then** Autoscaler 调谐 Pod 副本数至 0，`kubectl get pods` 确认该服务实例已被安全回收，宿主机 CPU/内存开销清零
- **Mapped Test:** `testings/serverless/serving_test.sh:TestServerless_ScaleToZero`

#### Scenario 3: [SPEC-SRV-003] 零实例状态下入站请求触发透明冷启动 (Cold Start on Demand)
- **Given** 某 Knative Service 当前运行实例数为 0
- **When** 客户端向该服务的对外 URL 发送 HTTP GET 请求
- **Then** Activator 暂存该请求并唤醒调度 Pod，在 Pod 就绪后投递请求，客户端成功收到 HTTP 200 响应，且后续 `kubectl get pods` 确认已拉起 1 个运行中实例
- **Mapped Test:** `testings/serverless/serving_test.sh:TestServerless_ColdStart`

#### Scenario 4: [SPEC-SRV-004] 超过并发限制自动弹性扩容 (Concurrency Autoscaling)
- **Given** 某 Knative Service 单实例目标并发设定为 10，当前有 1 个 Pod 在运行
- **When** 客户端产生 30 个持续并发的 HTTP 请求
- **Then** KPA Autoscaler 在 10 秒内将 Pod 副本扩容至至少 3 个以分担流量压力
- **Mapped Test:** `testings/serverless/serving_test.sh:TestServerless_ConcurrencyAutoscaling`
