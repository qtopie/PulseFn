# Module Spec: PulseFn ControlPlane Persistent Store

## 1. Overview
本 Spec 定义 `cmd/controlplane` 持久化存储层（关联 RFC-0008）的行为契约，确保函数注册表与 Workflow 定义在服务重启后不丢失，并兼容 `CGO_ENABLED=0` 静态容器构建。

---

## 2. Interface / API Contract
- **Env Config**:
  - `CONTROLPLANE_DB_DRIVER`: `"sqlite"` (default) | `"postgres"`
  - `CONTROLPLANE_DB_DSN`: 数据库连接串
- **Invariants**:
  - 启动时幂等初始化 `functions` 与 `workflows` 表结构。
  - 所有写入使用 Upsert（重复注册同名函数/工作流覆盖更新而非报错）。

---

## 3. Acceptance Criteria (BDD)

### Feature: ControlPlane 重启不丢状态

#### Scenario 1: [SPEC-CP-001] SQLite 持久化与跨重启恢复
- **Given** 使用临时 SQLite 文件初始化 `SQLStore` 与 `Server`
- **When** 注册函数与工作流后关闭 `Server`，再用同一 SQLite 文件新建 `Server` 实例
- **Then** 新 `Server` 实例仍能查询到已注册的函数列表、`RenderHelmValuesYAML` 输出与工作流定义
- **Mapped Test:** `go test -race ./cmd/controlplane/...`

#### Scenario 2: [SPEC-CP-002] 无 CGO 静态构建与 Helm 持久化渲染
- **Given** `cmd/controlplane` 引入纯 Go SQL 驱动，且 `charts/pulsefn` 配置 `controlplane.persistence.enabled=true`
- **When** 执行 `CGO_ENABLED=0 go build ./cmd/controlplane` 与 `helm template`
- **Then** 静态编译成功，且 Helm 渲染出 PVC 与 `CONTROLPLANE_DB_DSN` 环境变量
- **Mapped Test:** `testings/pulsefn/controlplane_store_test.sh`
