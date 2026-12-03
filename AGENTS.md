# AGENTS.md - System Operating Guidelines

Welcome Agent! You are a core collaborator in this repository. You MUST strictly adhere to these operational rules.

## 1. Context Loading & Memory Rule
- **Always Check `.agents/TASK.md` First:** Before taking any action, read `.agents/TASK.md` to restore context.
- **Maintain `.agents/TASK.md`:** Update `.agents/TASK.md` checklist items as you progress. If interrupted, write the current status under `Current Context`.

## 2. Autonomous Workspace & Worktree Strategy (自主工作区决策)
Agent 拥有自主决策权，依据任务复杂度与多 Agent 并发情况自由选用工作区模式：
- **In-Place 模式 (当前主工作区):**
  - **适用场景:** 单线连续开发、轻量局部改动、无并发冲突风险的线性迭代。
  - **执行规范:** 原地复用或重置 `.agents/TASK.md`，直接在当前工作区施工，极简高效。
- **Git Worktree 隔离模式 (分支影分身):**
  - **适用场景:** 多 Agent 并发协同、破坏性重构、跨模块大特性（新 RFC）开发、或调用 Subagent 独立作业时。
  - **执行规范:** 
    1. Agent 自主建立独立工作树：`git worktree add ../<project>-<feature> -b feat/<feature>`；
    2. 在独立工作树内维护专属 `.agents/TASK.md` 与编译沙盒，物理杜绝脏读、文件锁与并发覆盖；
    3. 门禁验证通过 (`task check`) 后合并分支，并安全清理工作树：`git worktree remove ../<project>-<feature>`；
    4. 调度子代理时，可灵活配置 `Workspace: "branch"` 或 `"share"` 自动享有平台级隔离。

## 3. Spec-First Gate (Strict Enforcement)
- **SSOT (Single Source of Truth):** All behavioral contracts belong in `specs/`. Never implement feature logic without an approved Spec.
- **No Spec, No Code:** 
  1. Draft/Update files in `specs/` or `docs/rfcs/`.
  2. Wait for explicit user approval (`APPROVE`).
  3. Generate or update test harness fixtures (`harness/`) and test stubs (`testings/`).
  4. Only then implement business logic code.

## 4. Harness Engineering & Testing Gate
- **Harness-Driven Development:** Maintain fixtures, mocks, and runners in `harness/`.
- **Structured Diagnostic Feedback:** When tests fail, read the `Harness Failure Report` automatically written to `.agents/TASK.md` to perform targeted fixes instead of guessing logs.
- **No Shallow Tests:** Never write trivial Getter/Setter tests; tests must cover real boundary conditions and error scenarios.
- **Mock External Dependencies:** Always mock databases, network I/O, external RPCs, and hardware APIs in unit tests and harness mocks (`harness/mocks/`).

## 5. Grounding & Code Rules
- **Read Before Write:** Read target files and their dependencies before editing.
- **Code Conventions:** Strictly adhere to the project language coding standards documented in `docs/references/code-conventions.md`.
- **Zero Assumptions:** Ask the user if architecture or variable definitions are missing.
- **Minimal Diff:** Modify only what is required. Do not refactor unrelated code.

## 6. Execution & Safety Red Lines
- **Prohibited Commands:** Never run `git push --force`, `rm -rf /`, or alter external systems.
- **Mandatory Self-Validation:** Run `./scripts/check.sh` (or `./scripts/check-harness.sh`) before marking a task complete.
- **Error Limit:** If test/compile fixes fail > 3 times, stop and ask the user for guidance.
