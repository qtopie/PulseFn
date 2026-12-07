# Module Spec: PulseFn Helm Chart (`charts/pulsefn`)

## 1. Overview
本 Spec 定义 **PulseFn Helm Chart (`charts/pulsefn`)** 及 `cmd/pulsefn` Helm Values 渲染扩展的行为契约（关联 RFC-0005），确保 PulseFn 能够以标准 Helm Chart 形式打包发布至 **MicroK8s**、**标准 Kubernetes** 及 **Rancher** 集群，并与现有 Terraform 模块保持双模渲染与 Dapr Opt-in 语义一致。

---

## 2. Interface / API Contract

### 2.1 Helm Chart 接口 (`charts/pulsefn/`)
- **Chart 元信息 (`Chart.yaml`)**: `apiVersion: v2`, `name: pulsefn`, `type: application`
- **核心 Values 契约 (`values.yaml`)**:
  - `imagePullPolicy`: 全局默认镜像拉取策略（默认 `IfNotPresent`；`values-microk8s.yaml` 覆盖为 `Never`）
  - `isolation`: `{ enabled: bool, createPriorityClass: bool, priorityClassName: string, quota: {...}, limitRange: {...} }`
  - `functions`: `map[string]FunctionSpec`，每个函数支持：
    - `mode`: `"sync"` | `"async"`
    - `image`, `imagePullPolicy`, `port`, `minScale`, `maxScale`, `targetConcurrency`, `timeoutSeconds`
    - `labels`, `env`, `runtimeClassName`, `nodeSelector`, `tolerations`
    - `dapr`: `{ enabled: bool, appId: string, appPort: int, appProtocol: string, logLevel: string, enableApiLogging: bool }`
    - `asyncTriggers`: KEDA triggers 列表（`mode == "async"` 时生效）
  - `daprComponents`: `{ enabled: bool, profile: "local" | "aws", enabledComponents: list, redis: {...}, aws: {...}, minio: {...} }`
  - `mcpGateway`: `{ enabled: bool, image: string, replicas: int, backends: map[string]string, servicePort: int }`
- **参数校验 (`values.schema.json`)**: 校验 `mode` 枚举（`sync`/`async`）、`daprComponents.profile` 枚举（`local`/`aws`）及必填 `image` 字段。

### 2.2 `cmd/pulsefn` CLI 扩展 (`cmd/pulsefn/main.go`)
- **Command**: `pulsefn render [-f <manifest>] [-format tfvars|helm]`
- **Inputs**: `FunctionManifest`（含可选 `dapr` 字段）
- **Outputs**:
  - `-format tfvars`（默认）：输出 Terraform JSON（向后兼容）
  - `-format helm`：输出符合 `charts/pulsefn/values.yaml` 结构的 YAML

---

## 3. Acceptance Criteria (BDD)

### Feature: PulseFn Helm Chart 多集群打包与双模渲染

#### Scenario 1: [SPEC-HELM-001] Helm Lint 与双模资源渲染校验
- **Given** `charts/pulsefn/` 包含 `sync` 函数（开启 `dapr.enabled=true`）与 `async` 函数（配置 KEDA trigger）
- **When** 执行 `helm lint charts/pulsefn` 与 `helm template pulsefn charts/pulsefn`
- **Then** 校验通过（Exit 0）；`sync` 函数渲染为 `serving.knative.dev/v1` `Service` 且包含 `dapr.io/metrics-port: "9190"`；`async` 函数渲染为 `keda.sh/v1alpha1` `ScaledJob`
- **Mapped Test:** `testings/pulsefn/helm_test.sh:TestHelm_DualModeAndDaprTemplate`

#### Scenario 2: [SPEC-HELM-002] 多环境 Values 预设与 Rancher 受限权限兼容
- **Given** 分别使用 `values-microk8s.yaml` 与 `isolation.createPriorityClass=false, daprComponents.enabled=true, daprComponents.profile=aws`
- **When** 执行 `helm template` 渲染
- **Then** MicroK8s 预设渲染 `imagePullPolicy: Never`；受限权限模式下不生成集群级 `PriorityClass` 资源，且 `daprComponents` 渲染为 AWS DynamoDB/SNS-SQS/S3/Secrets Manager 组件
- **Mapped Test:** `testings/pulsefn/helm_test.sh:TestHelm_ProfilesAndRancherMode`

#### Scenario 3: [SPEC-HELM-003] `cmd/pulsefn` Helm Values 渲染与打包
- **Given** 一个包含 `dapr` 配置的 `faas.json` 清单
- **When** 执行 `pulsefn render -f faas.json -format helm` 及 `helm package charts/pulsefn`
- **Then** 输出的 YAML 可直接作为 `helm template -f -` 的输入并成功渲染，且 `helm package` 生成 `.tgz` 发布包
- **Mapped Test:** `go test ./cmd/pulsefn/...` & `testings/pulsefn/helm_test.sh:TestHelm_PackageAndCLIRender`
