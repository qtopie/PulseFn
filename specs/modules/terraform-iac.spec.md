# Module Spec: Terraform Infrastructure as Code (IaC)

## 1. Overview
本模块定义了使用 Terraform 声明式管理 Kubernetes 资源与 Knative Serverless 应用配置的行为契约，涵盖模块初始化校验、应用部署、状态幂等性与资源销毁。

---

## 2. Interface / API Contract

### Inputs
- **Terraform Root Module Variables** (`terraform/environments/local/variables.tf`):
  - `kubeconfig_path`: Kubeconfig 绝对路径（默认指向 `~/.kube/config`）
  - `apps`: 拟声明的 Serverless 应用字典（包含 `name`, `image`, `port`, `min_scale`, `target_concurrency`）

### Outputs
- **Terraform Outputs** (`terraform/environments/local/outputs.tf`):
  - `deployed_services`: 已成功部署并分配路由的 Serverless 服务清单与其对外 URL

### Invariants & Errors
- `terraform plan` 在配置无变更时必须报告 `No changes. Your infrastructure matches the configuration.`。
- `terraform destroy` 之后，对应命名空间下不得遗留任何未被回收的孤儿资源。

---

## 3. Acceptance Criteria (BDD)

### Feature: Terraform 声明式生命周期与基础设施自洽性

#### Scenario 1: [SPEC-IAC-001] Terraform 模块初始化与语法校验
- **Given** 本地环境已安装 Terraform CLI 且集群 kubeconfig 可达
- **When** 在 `terraform/environments/local` 下执行 `terraform init` 和 `terraform validate`
- **Then** Provider 插件成功下载，语法检查返回状态码 0，且无任何语法/引用错误
- **Mapped Test:** `testings/iac/terraform_test.sh:TestTerraform_InitAndValidate`

#### Scenario 2: [SPEC-IAC-002] 声明式部署 Serverless 应用并分配 URL
- **Given** Terraform 根模块中声明了一个名为 `demo-iac-service` 的 Serverless 服务
- **When** 执行 `terraform apply -auto-approve`
- **Then** Terraform 成功创建该资源，`kubectl get ksvc demo-iac-service` 显示状态为 Ready，且输出有效的访问 URL
- **Mapped Test:** `testings/iac/terraform_test.sh:TestTerraform_ApplyAndReady`

#### Scenario 3: [SPEC-IAC-003] 状态幂等性与零漂移验证
- **Given** 服务已通过 Terraform 成功部署且未在外部被篡改
- **When** 再次执行 `terraform plan -detailed-exitcode`
- **Then** Terraform 返回 exit code 0，报告没有任何资源需要添加、修改或销毁（No changes）
- **Mapped Test:** `testings/iac/terraform_test.sh:TestTerraform_Idempotency`

#### Scenario 4: [SPEC-IAC-004] 声明式全生命周期销毁与资源干净释放
- **Given** 已通过 Terraform 管理部署的资源
- **When** 执行 `terraform destroy -auto-approve`
- **Then** Terraform 成功将声明的服务彻底清理，集群内 `demo-iac-service` 资源被安全回收，状态文件无遗留
- **Mapped Test:** `testings/iac/terraform_test.sh:TestTerraform_Destroy`
