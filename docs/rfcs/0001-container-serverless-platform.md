# RFC-0001: 基于 Kubernetes 构建容器级 Serverless 平台架构方案 (Cloud Run 模式)

- **Status:** Draft (待 Review)
- **Author:** qtopie & AI Pair
- **Created Date:** 2026-09-16
- **Target Category:** Cloud Native / Serverless Architecture

---

## 1. Summary (方案概述)

本项目旨在基于已有 Kubernetes 集群（涵盖本地 MicroK8s 与 Kind 集群），构建一个**容器级 Serverless (Container-as-a-Service, CaaS)** 基础支撑平台。

开发者只需交付任意标准容器镜像（Docker / OCI Image），平台即可实现：
1. **缩容到 0 (Scale-to-Zero)**：闲置无流量时，Pod 实例数自动缩减至 0，彻底释放计算与内存资源；
2. **请求感知冷启动 (Cold Start on Demand)**：新流量到达时由网关暂存请求，秒级自动唤醒容器并将流量透明投递；
3. **基于瞬时并发的高弹性 (Concurrency-driven Autoscaling)**：依据实时请求并发量（而非滞后的 CPU 利用率）动态扩缩容；
4. **极简运维心智 (Developer-Centric)**：将原生繁杂的 Deployment、Service、Ingress、HPA 统一收敛为声明式的单一服务对象（Knative Service）。

---

## 2. Motivation (背景与核心诉求)

1. **资源成本与空闲损耗痛点**：
   - 传统 Kubernetes 部署要求至少常驻 1 个 Pod。对于大量非 7x24 高频访问的开发测试服务、Webhooks、内部工具链及展示型微服务，常驻实例导致集群内存与调度资源严重浪费。
2. **开发者体验繁琐**：
   - 开发者每次上线新服务需要编写冗长的四层/七层网络与伸缩 YAML。
3. **扩缩容灵敏度不足**：
   - 依赖 CPU/内存利用率的传统 HPA 指标聚合周期通常在 1~3 分钟以上，突发流量冲击时常因响应过慢而导致服务雪崩。

---

## 3. Detailed Design (详细技术架构)

### 3.1 技术选型：Knative Serving + Kourier (轻量网关)

经过对主流方案的评估，选定 **Knative Serving** 作为核心运行时，并搭配 CNCF 官方推荐的轻量级 Envoy 网关实现 **Kourier**：

```text
[ 外部 HTTP/HTTPS 请求 ]
           │
           ▼
┌─────────────────────────────────────────────────────────┐
│              Kourier Ingress (Envoy Gateway)             │
└──────────┬──────────────────────────────────────────────┘
           │
   [ 路由探测与流量判定 ]
           │
           ├── (若实例 > 0) ──> [ 直接转发给后端 Pod ]
           │
           └── (若实例 == 0，触发冷启动)
                   │
                   ▼
       ┌───────────────────────┐
       │   Knative Activator   │ <── 缓冲请求并上报指标
       └───────────┬───────────┘
                   │ 1. 触发扩容指令
                   ▼
       ┌───────────────────────┐
       │   KPA / Autoscaler    │
       └───────────┬───────────┘
                   │ 2. 调度拉起 Pod (1 -> N)
                   ▼
       ┌───────────────────────┐
       │    Kubernetes Pod     │ ◄─── 3. 就绪后 Activator 将缓冲请求透明送达
       │ ┌───────────────────┐ │
       │ │  app-container    │ │
       │ ├───────────────────┤ │
       │ │ queue-proxy (Side)│ │ ◄─── 收集单 Pod 瞬时并发指标
       │ └───────────────────┘ │
       └───────────────────────┘
```

### 3.2 核心组件职责

1. **Kourier (Ingress Gateway)**：
   - 基于 Envoy 构建的轻量级反向代理，负责集群外部域名的路由分发、TLS 卸载与流量百分比分流（支持灰度与金丝雀发布）。
2. **Knative Activator**：
   - **Scale-to-Zero 的核心秘密武器**。当实例数为 0 时，Kourier 会将路由重定向至 Activator；Activator 会暂存（Buffer）入境的 HTTP 请求，同时通知 Autoscaler 立即拉起 Pod；一旦容器通过 Readiness 探针就绪，Activator 将暂存的请求透明投递至该 Pod，并退回旁路模式。
3. **KPA (Knative Pod Autoscaler)**：
   - 基于**目标并发数 (Target Concurrency)** 或 **QPS** 进行毫秒级调谐，比传统 HPA 响应快一个数量级。
4. **Queue-Proxy (内置 Sidecar)**：
   - 平台自动为每个应用 Pod 注入一个超轻量的 Go 代理容器，精确度量当前容器正在并发处理的请求数，并将遥测指标回传给 Autoscaler。

### 3.3 开发者声明契约 (Knative Service CRD)

开发者只需维护一份极简 YAML：

```yaml
apiVersion: serving.knative.dev/v1
kind: Service
metadata:
  name: demo-service
  namespace: default
spec:
  template:
    metadata:
      annotations:
        # 允许缩容到 0
        autoscaling.knative.dev/min-scale: "0"
        # 最大副本数
        autoscaling.knative.dev/max-scale: "5"
        # 单个容器目标并发请求数 (超过此数自动扩容新 Pod)
        autoscaling.knative.dev/target: "100"
        # 流量静默多长时间后触发缩容 (单位: 秒)
        autoscaling.knative.dev/scale-to-zero-pod-retention-period: "1m"
    spec:
      containers:
        - image: nginx:alpine
          ports:
            - containerPort: 80
          resources:
            requests:
              cpu: 50m
              memory: 64Mi
            limits:
              cpu: 200m
              memory: 128Mi
```

---

## 4. 本地集群环境落地集成方案

在当前已就绪的 **MicroK8s** 与 **Kind** 本地环境中：

1. **与当前 vproxy 工具链深度协同**：
   - 在本地拉取 Knative 核心镜像（Kourier、Activator、Queue-Proxy、Autoscaler）时，利用已配置好规则的 `vproxy` 进行透明加速，防止因网络问题卡在就绪阶段。
2. **一键安装与运维脚本演进**：
   - 在 `scripts/` 下提供 `deploy-serverless.sh` 部署脚本，负责 CRD 注册、Knative Serving 控制面拉起与默认泛解析配置（Magic DNS: `sslip.io`）。
3. **Harness 自动化断言工程**：
   - 在 `specs/modules/serverless-serving.spec.md` 中定义验收标尺：
     - **断言 1 (Scale-to-Zero)**: 部署后静默指定周期，`kubectl get pods` 验证实例归零。
     - **断言 2 (Cold Start)**: 触发首个 HTTP 请求，断言 HTTP 状态码为 200 且延时受控，Pod 状态恢复为 1/1 Running。
     - **断言 3 (Auto Burst)**: 并发压测下断言自动扩容至指定副本数。

---

## 5. Alternatives Considered (备选方案对比)

| 候选方案 | 优势 | 不足 | 结论 |
| :--- | :--- | :--- | :--- |
| **方案 A: Knative Serving** (本案) | 功能最全，Google Cloud Run 事实标准，原生支持并发控制、蓝绿灰度、请求缓冲 | 控制面略重（约需 300~500MB 内存） | **首选采纳**。生态最健全，能提供最纯正的云原生容器 Serverless 体验。 |
| **方案 B: KEDA + HTTP Addon** | 极度轻量，直接作用于原生 Deployment | HTTP Addon 属于社区演进中阶段，流量控制与冷启动请求缓冲机制不如 Knative 健壮 | 作为轻量备选。 |
| **方案 C: OpenFaaS** | 开发者上手快，带 Web UI | 偏向于 FaaS 小函数封装，容器级通用微服务适配性不如 Knative | 不作为本期重点。 |

---

## 6. Security & Performance Considerations (安全性与性能评估)

1. **冷启动延迟优化 (Cold Start Latency)**：
   - 优化镜像体积（推荐 Alpine / Scratch / Distroless 基础镜像）。
   - 依赖本地预热或本地镜像缓存（`scripts/microk8s.sh pull` + `vproxy`）。
2. **资源隔离**：
   - 严格在 Pod 规格中限制 `requests` 与 `limits`，避免突发激增击穿宿主机。
3. **网络与安全**：
   - Kourier 支持配置基于命名空间的网络隔离策略与 TLS 加密。
