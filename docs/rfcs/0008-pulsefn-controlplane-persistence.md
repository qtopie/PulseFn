# RFC-0008: ControlPlane 持久化存储（SQLite / PostgreSQL）

- **Status:** Approved
- **Author:** qtopie & AI Pair
- **Created Date:** 2026-12-08
- **Target Category:** ControlPlane Reliability & Persistence

---

## 1. Summary

本提案为 `cmd/controlplane` 引入极简的 `Store` 持久化抽象与基于标准库 `database/sql` 的 `SQLStore` 实现，支持：
- **SQLite（`modernc.org/sqlite`，纯 Go 无 CGO）**：作为单机/本地/MicroK8s 默认持久化后端，零外部数据库依赖；
- **PostgreSQL（`github.com/lib/pq`，纯 Go 无 CGO）**：用于生产多副本高可用部署。

---

## 2. Detailed Design

### 2.1 `Store` 接口 (`cmd/controlplane/store.go`)
- `SaveFunction(ctx, fn FunctionSpec) error`
- `ListFunctions(ctx) ([]FunctionSpec, error)`
- `SaveWorkflow(ctx, wf workflow.WorkflowSpec) error`
- `GetWorkflow(ctx, name string) (workflow.WorkflowSpec, bool, error)`
- `Close() error`

### 2.2 统一 Schema 与跨库兼容 SQL
- 表 `functions(name TEXT PRIMARY KEY, spec_json TEXT NOT NULL, updated_at TEXT NOT NULL)`
- 表 `workflows(name TEXT PRIMARY KEY, spec_json TEXT NOT NULL, updated_at TEXT NOT NULL)`
- 使用 `$1, $2, $3` 位置参数与标准 `ON CONFLICT(name) DO UPDATE` 语法，使 SQLite 与 PostgreSQL 共享同一套 SQL 语句。

### 2.3 环境变量与 Helm 配置
- `CONTROLPLANE_DB_DRIVER`: `sqlite`（默认）| `postgres`
- `CONTROLPLANE_DB_DSN`: 默认 `file:pulsefn-controlplane.db?_pragma=journal_mode(WAL)`（测试可用 `:memory:` 或临时文件）
- `charts/pulsefn`: 新增 `controlplane.persistence` 配置，支持挂载 PVC 或注入外部 Postgres DSN。
