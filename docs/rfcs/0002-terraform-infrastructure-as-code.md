# RFC-0002: 引入 Terraform 实现云原生与 Serverless 声明式基础设施即代码 (IaC)

- **Status:** Draft (待 Review)
- **Author:** qtopie & AI Pair
- **Created Date:** 2026-09-18
- **Target Category:** Infrastructure as Code (IaC) / DevOps

---

## 1. Summary (方案概述)

本项目前一阶段通过 Shell 脚本（`deploy-serverless.sh`、`kubectl`）跑通了 Knative Serving 的控制面与应用部署。但脚本化部署存在状态不可追踪、缺少执行计划预览（Dry-Run Plan）、难以维护多环境差异以及无法优雅处理资源销毁与依赖编排的局限。

本方案旨在引入 **Terraform / OpenTofu (IaC)** 作为标准基础设施编排引擎，实现：
1. **配置即代码 (Configuration as Code)**：所有 Kubernetes 命名空间、Knative 基础配置及 Serverless 业务应用统一收敛为 Terraform HCL 声明；
2. **执行计划保障 (Terraform Plan)**：变更前可视化审查基础设施差异，杜绝误操作；
3. **模块化抽象 (Modularization)**：沉淀可复用的 `serverless-service` 模块，上层应用只需传入镜像名称与弹性指标参数；
4. **状态与漂移感知 (State & Drift Detection)**：自动追踪真实集群资源与代码定义的漂移，支持幂等收敛。

---

## 2. Motivation (核心痛点与诉求)

| 痛点维度 | 纯 Shell / Kubectl 脚本模式 | Terraform IaC 模式 |
| :--- | :--- | :--- |
| **状态追踪** | 无状态持久化，不知道当前集群实际跑了哪些服务 | `.tfstate` 状态文件精准记录每一个资源的元数据与属性 |
| **变更预览** | `kubectl apply` 直接生效，无法预知是否有破坏性变更 | `terraform plan` 精确输出 `+ create` / `~ update` / `- destroy` |
| **可复用性** | 每次增加服务都要复制一大段 YAML，维护成本高 | 抽象 `module "serverless_app"`，仅需 5 行参数即可实例化服务 |
| **多环境管理** | 难以在 local、staging、prod 之间解耦参数与配置 | 支持通过 `environments/local` 与 `environments/prod` 结构化分层 |

---

## 3. Detailed Design (详细架构与工程目录设计)

### 3.1 工程目录组织

```text
terraform/
├── modules/
│   └── serverless-service/             # 可复用的 Serverless 应用模块
│       ├── main.tf                     # Knative Service 声明
│       ├── variables.tf                # 输入变量 (image, min_scale, target, envs)
│       └── outputs.tf                  # 输出变量 (service_url, latest_revision)
└── environments/
    └── local/                          # 本地开发测试环境配置
        ├── main.tf                     # 模块调用与资源组装
        ├── providers.tf                # Kubernetes & Kubectl Provider 配置
        ├── variables.tf                # 本地环境特有变量
        ├── terraform.tfvars            # 本地变量默认值
        └── outputs.tf                  # 对外输出的服务 URL 与就绪状态
```

### 3.2 Provider 选型与连接配置

使用官方成熟的 `hashicorp/kubernetes` 与社区主流的 `gavinbunney/kubectl`（针对 CRD 支持更灵活）：

```hcl
# terraform/environments/local/providers.tf
terraform {
  required_version = ">= 1.5.0"
  required_providers {
    kubernetes = {
      source  = "hashicorp/kubernetes"
      version = "~> 2.30.0"
    }
    kubectl = {
      source  = "gavinbunney/kubectl"
      version = "~> 1.14.0"
    }
  }
}

provider "kubernetes" {
  config_path = var.kubeconfig_path
}

provider "kubectl" {
  config_path = var.kubeconfig_path
}
```

### 3.3 可复用 Serverless 服务模块设计

```hcl
# terraform/modules/serverless-service/main.tf
resource "kubectl_manifest" "knative_service" {
  yaml_body = yamlencode({
    apiVersion = "serving.knative.dev/v1"
    kind       = "Service"
    metadata = {
      name      = var.name
      namespace = var.namespace
    }
    spec = {
      template = {
        metadata = {
          annotations = {
            "autoscaling.knative.dev/min-scale"                       = tostring(var.min_scale)
            "autoscaling.knative.dev/max-scale"                       = tostring(var.max_scale)
            "autoscaling.knative.dev/target"                          = tostring(var.target_concurrency)
            "autoscaling.knative.dev/scale-to-zero-pod-retention-period" = var.scale_to_zero_period
          }
        }
        spec = {
          timeoutSeconds = var.timeout_seconds
          containers = [
            {
              image = var.image
              ports = [
                {
                  containerPort = var.port
                }
              ]
              resources = {
                requests = {
                  cpu    = var.cpu_request
                  memory = var.memory_request
                }
                limits = {
                  cpu    = var.cpu_limit
                  memory = var.memory_limit
                }
              }
            }
          ]
        }
      }
    }
  })
}
```

### 3.4 开发者在环境中的声明方式

```hcl
# terraform/environments/local/main.tf
module "web_api" {
  source = "../../modules/serverless-service"

  name               = "demo-web-api"
  namespace          = "default"
  image              = "docker.io/library/busybox:latest"
  port               = 8080
  min_scale          = 0
  max_scale          = 5
  target_concurrency = 10
  scale_to_zero_period = "15s"
}
```

---

## 4. 验证与测试方案 (Harness Integration)

1. **语法与格式校验**：在 `./scripts/check.sh` 中集成 `terraform fmt -check` 与 `terraform validate`；
2. **计划与应用自动化断言**：
   - 编写 `testings/iac/terraform_test.sh` 验收套件：
     - **SPEC-IAC-001 (Init & Validate)**：验证 Provider 下载、模块语法与配置自洽；
     - **SPEC-IAC-002 (Apply & Route)**：`terraform apply` 部署并断言 Knative 服务正常分配 URL；
     - **SPEC-IAC-003 (Idempotency)**：重复执行 `terraform plan` 断言 `No changes` 零漂移；
     - **SPEC-IAC-004 (Destroy)**：`terraform destroy` 能够干净回收所有由 IaC 创建的声明式资源。

---

## 5. 安全与本地文件规则 (.gitignore)

- `.terraform/` 目录与 `.terraform.lock.hcl`、`terraform.tfstate`、`terraform.tfstate.backup` 必须纳入 `.gitignore`，严禁敏感信息或本地状态误提交。
