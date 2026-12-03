# System Design: CloudNative Container Serverless Platform

## 1. High-Level Architecture (总体分层架构)

本系统在本地/云端标准 Kubernetes 集群之上，构建遵循 Knative 标准规范的容器级 Serverless (Cloud Run 模式) 运行流水线：

```mermaid
graph TD
    Client["客户端请求 (HTTP/REST/CloudEvents)"] --> Gateway["Kourier 流量入口 (Envoy Ingress)"]
    
    subgraph Knative_Control_Plane ["Knative Serving 控制面"]
        Gateway -.->|"冷启动路由"| Activator["Activator (请求缓冲与唤醒调度)"]
        Activator -->|"通知扩容"| Autoscaler["KPA Autoscaler (并发与QPS度量)"]
        Autoscaler -->|"调度拉起"| Controller["Serving Controller"]
    end

    subgraph Kubernetes_Runtime ["Kubernetes 工作负载运行池"]
        Controller -->|"生命周期管理"| ServerlessPods["Serverless Pods (Scale 0 <-> N)"]
        Gateway -->|"热调用直达"| ServerlessPods
        ServerlessPods -->|"遥测指标"| Autoscaler
    end

    subgraph Infrastructure_Layer ["基础网络与代理增强"]
        vproxy["vproxy eBPF/透明代理 (镜像高速拉取)"] -.->|"加速拉取"| Kubernetes_Runtime
        Storage["Hostpath / Local PV 动态存储供应"] -.-> Kubernetes_Runtime
    end
```

---

## 2. Core Modules & Responsibilities (核心模块与分工)

- **流量接入与分流网关 (Ingress Gateway - Kourier)**：负责将外部域名请求解析并路由至对应服务版本，支持流量切分（如 90% 生产版本，10% 灰度版本）。
- **请求缓冲与冷启动中枢 (Activator)**：当服务缩容到 0 时，接管流量入口，暂存 HTTP 连接并触发容器冷启动，就绪后透明转发请求。
- **并发敏捷调谐器 (KPA Autoscaler)**：脱离单一 CPU/内存指标，基于服务实时活跃并发数，执行毫秒级响应的水平扩缩容。
- **镜像加速与本地环境套件 (vproxy & microk8s/kind 工具链)**：利用本地 eBPF 透明代理解决云原生镜像拉取的网络瓶颈，配合全生命周期脚本实现极速启停与 0 资源占用休眠。

---

## 3. Data Flow (关键链路数据流转)

1. **服务注册与部署阶段**：
   开发者下发 `Service (serving.knative.dev/v1)` ➔ Controller 解析镜像并生成不可变 Revision ➔ Kourier 生成路由规则。
2. **冷启动触发阶段 (Scale-to-Zero ➔ 1)**：
   客户端发起请求 ➔ Kourier 检测无就绪实例 ➔ 请求被拦截并暂存于 Activator ➔ Activator 通知 Autoscaler 扩容 ➔ Pod 启动就绪 ➔ Activator 投递暂存请求 ➔ 客户端获得 200 响应。
3. **高并发弹性阶段 (1 ➔ N)**：
   Queue-Proxy 实时上报并发指标 ➔ Autoscaler 判断平均并发达到阈值 ➔ 驱动 Controller 极速扩容额外 Pod 副本。
4. **空闲回收阶段 (N ➔ 0)**：
   流量进入静默期超过阈值（如 60s）➔ Autoscaler 发出缩容指令 ➔ Pod 安全销毁，宿主机 CPU/内存开销降为 0。

---

## 4. Deep Dive & Principles (深入参考)
关于本平台的详细运行原理、极速扩容算法（Panic Mode）、冷启动运行时选型（gVisor vs runc）及极简声明底层裂变机制，请参阅：
- [Serverless on Kubernetes 原理剖析与核心机制深度解读](file:///home/qtopierw/workspace/projects/cloudnative-devops/docs/references/serverless-principles.md)
