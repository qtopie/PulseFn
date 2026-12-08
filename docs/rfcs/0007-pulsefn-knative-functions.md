# RFC-0007: PulseFn 原生支持 Knative Functions（一等公民）

- **Status:** Approved
- **Author:** qtopie & AI Pair
- **Created Date:** 2026-12-08
- **Target Category:** Developer Experience, CloudEvents Runtime & Workflow Integration

---

## 1. Summary

本提案将 **Knative Functions** 确立为 PulseFn 的**一等公民**：
1. **统一主清单 `f.yaml` + 原生兼容 `func.yaml`**：`cmd/pulsefn` 优先探测 `f.yaml`（并兼容 `f.yml`、`func.yaml`、`faas.json`、`faas.yaml`），直接解析 Knative `func.yaml` 字段（`specVersion`、`runtime`、`run.envs`、`deploy.labels`、`deploy.options.scale`）并支持叠加 PulseFn `mode`/`dapr`/`triggers`。
2. **CloudEvents 运行时适配（`pkg/pulsefn/knfunc`）**：提供与 `pkg/pulsefn/lambda` 平级的 Knative Functions Go SDK 适配层，支持 CloudEvents v1.0 Binary（`ce-*` Headers）与 Structured（`application/cloudevents+json`）双模式。
3. **编排引擎支持 CloudEvents（`cmd/orchestration`）**：Step Functions `Task` 支持 `protocol: "cloudevents"`，以标准 CloudEvents 调用下游 Knative Function。
