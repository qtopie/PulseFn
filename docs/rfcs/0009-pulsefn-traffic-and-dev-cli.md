# RFC-0009: Knative 灰度切流（Canary/Rollback）与 `pulsefn` 开发者 CLI

- **Status:** Approved
- **Author:** qtopie & AI Pair
- **Created Date:** 2026-12-09
- **Target Category:** Progressive Delivery & Developer Experience

---

## 1. Summary

本提案推进 [docs/roadmap.md](file:///home/qtopierw/workspace/projects/PulseFn/docs/roadmap.md) 中的两项高价值能力：
1. **Knative Revision 灰度切流与秒级回滚**：在 `f.yaml`、`charts/pulsefn` 与 `cmd/controlplane` 开放 `traffic` 路由切分（支持 `revisionName` / `tag` / `percent` / `latestRevision`，校验权重总和为 100%）。
2. **`pulsefn` 开发者 CLI 闭环**：新增 `pulsefn init`（生成 Go Knative Function + `f.yaml` 脚手架）、`pulsefn dev`（注入 `f.yaml` 环境变量本地同构启动）、`pulsefn invoke`（支持 HTTP / CloudEvents 调试调用）。
