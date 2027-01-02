# 实现状态表

> **2026-12-31 更新**。`4b73d41a` 的 SQLite 目标版本为 v44。提交 `96dc9902` 对应 v42，远端 Build 在格式检查步骤失败。[版本与验证范围](#3112-版本与验证范围)列出各版本的证据。
>
> §3.108–§3.109 记录任务预算、异议、任务注记及知识库。§3.110 记录撤销时的历史回执清理，§3.111 记录独立隐私脱敏。P0/P1 排查入口见[开发顺序记录](docs/p0-fix-development-order.md)。

**早期核验快照**

> 核验时间：2026-12-03（2026-12-04 Linux/SDK 门禁专项见 §3.40–§3.41）。核验方式：读取当前工作区代码、运行针对性测试与发布前回归（Go 1.27.4 / Windows amd64、Node v24.20.0、Python 3.12）。历史验证快照见 §3.11；当前 CLI v24 专项见 §3.12 与 `docs/testing.md` §3.6，最近全工作区收口复验见 `docs/testing.md` §3.30。
> 基线：`the-open-agent/openagent` commit `f2338321`。截至 2026-12-04，本地 HEAD 为 `42db5702`（Command Center 主提交；此前上游改动独立提交 `e2e39224`），后续创新增量与发布门禁修复仍含未提交的工作区改动，不代表目标分支已经通过 CI。当前 schema 已演进至 v30（2026-12-02 完成 FR-010 与 FR-020；2026-12-03 完成 FR-052 在途终止、FR-012 动态角色模型、M1/M3/m1/m2/m4/m5/m6 审查项与 `ReassignTask` 角色校验；见 §3.13–§3.29）。本表引用已有测试函数与代码位置，后续提交应回填对应实现 SHA。

本文回答一个问题：**当前代码实际做到了什么**。它不回答产品是否发布、模型质量如何、真实环境是否验收。

## 0. 状态定义与读取规则

| 状态 | 判定标准 |
|---|---|
| 完成 | 需求描述的行为在代码中存在，且至少有一个自动化测试直接断言该行为；本次抽跑通过，或仓库内有可执行测试且无失败记录 |
| 进行中 | 部分行为已实现，但需求中的关键子项缺失 |
| 未开始 | 未找到对应实现或测试 |

证据优先级：**测试函数 > 代码位置 > 文档描述**。没有测试支撑的“完成”一律降为“进行中”。

给 AI 与协作者的读取顺序：

1. 先读本表，确认某条需求是“设计”还是“事实”。
2. 再读代码与测试；`01-PRD.md`、`02-Architecture.md`、`04-Protocol.md`、`05-Security.md`、`06-Testing.md`、`07-Roadmap.md` 描述的是意图、契约或计划，不是实现证明。
3. 任何“已实现”的表述，必须能在本表找到证据，否则按设计描述处理。

## 1. 需求实现状态

### 1.1 控制平面与工作区

| 编号 | 需求摘要 | 状态 | 证据 | 说明 |
|---|---|---|---|---|
| FR-001 | 项目/工作区创建、暂停、恢复、取消、归档 | 完成 | `lifecycle_test.go: TestProjectLifecycleBlocksAdmissionAndDrainsBeforeArchive`、`TestWorkspaceLifecycleGatesNewWorkAndRequiresArchivedProjects`、`TestWorkspaceArchiveAllowsCancelledProjectsWhileKeepingCancelledTerminal`、`TestLifecycleAuthorizationVersionAndReplay`、`TestLifecycleHTTPContract`、`TestHostRoutesExposeLifecycleCommands`、`TestLifecycleStatePersistsAfterReopen`、`TestProjectCancelStopsWorkReleasesBudgetAndKeepsAudit`、`TestWorkspaceCancelCascadesOpenProjectsButKeepsArchivedOnes`、`TestCancelAuthorizationAndHTTPContract`、`TestProjectCancelToleratesLegacyTaskWithoutAllocation`、`TestLifecycleCancelledMigrationPreservesTaskGraph`、`TestLifecycleMigrationAddsColumnsToVersion17`；`cancel_execution_test.go: TestProjectCancelStopsRunningExecution`、`TestTaskCancelStopsRunningExecution`、`TestCancellationAckStopsRunningExecution` | 创建、暂停、恢复、归档、取消均已实现（生命周期 schema v20，当前 CLI schema v25 已复跑；HTTP 八个路由，且已加入 host allowlist；Web 工作台已挂载项目/工作区 `LifecycleControls`）。工作区所有项目进入终态（`archived` 或 `cancelled`）即可归档；已 `cancelled` 的项目/工作区自身不转 `archived`，见 3.1、3.3、3.6 |
| FR-002 | 租户/组织隔离资源、身份、日志、预算 | 完成 | `governance_test.go: TestWorkspaceIsolationAndRoles`、`TestUnprovisionedIdentityCannotAccessTenant` | 所有命令带 tenant/workspace 作用域，跨租户读取被拒绝 |
| FR-003 | 保存任务、依赖、认领、状态、成果版本与验收记录 | 完成 | `store_test.go: TestMockLifecycleAndDependencyRelease`、`TestPersistenceAfterReopen`、`deliverables_test.go` | 单事务写入业务状态、事件与幂等回执 |
| FR-004 | 模块化工作台：总览、任务图、时间线、日志、成本、审批 | 完成 | `web/src/pages/CommandCenterPage.tsx`、`web/tests/command-center.test.mjs`（当前前端 79/79 PASS，含角色管理/绑定与 `max_rounds` 配置、级联取消影响提示、App/SSR、阶段 5 面板无障碍及待办查询归属、合成响应式 fixture 与浏览器证据校验，2026-12-03） | Web 端实现；原生端不在本条 |
| FR-005 | IDE 式工作台：文件、会话、运行时控制台 | 完成 | `ide_workbench_test.go`（`TestIDEWorkspaceReadOnlyProjectionScopesDataAndStripsSecrets`、`TestIDEWorkspaceHostRouteAndQueryValidation`）、`ide_workbench.go`、`web/src/lib/command-center-ide-workbench.tsx`、`web/tests/command-center.test.mjs`（`ideWorkspace validates read-only side_effects, project scope, and fail-closed invariants`）、`web/tests/command-center-a11y.test.mjs`（`IDEWorkbenchPanel exposes multi-panel regions, aria-hidden icons, and Dashboard mounts IDE Workspace tab`、`IDEWorkbenchPanel and Task details surface accessible warnings for unconfirmed execution termination`），提交 `5e9dfc49` / §3.80 | 在不修改既有默认 `Tasks` 视图与三端响应式矩阵的前提下，提供只读 `GET /v1/projects/{project}/ide-workspace`（进 `HostRoutes()`）与 `Dashboard` 中 `IDE Workspace` 四栏布局（Context & DAG、Scoped files & artifacts、Session transcript、Runtime console）；严格只展示 `cc_artifact_content` 作用域产物元数据，不读取宿主机任意路径，对只读角色及投射视图剥离 `credential_ref`/探针诊断详情、遵循消息脱敏并在执行控制台显式展示 `termination_unconfirmed` 告警 |

### 1.2 Agent、Harness 与角色

| 编号 | 需求摘要 | 状态 | 证据 | 说明 |
|---|---|---|---|---|
| FR-010 | Agent 身份与 Harness 运行时分离，一个身份可跨运行时执行 | 完成 | `agent_runtime_test.go`（`TestAgentRuntimeBindSwitchAndExecutionEnforcement`、`TestAgentRuntimeSwitchBlockedDuringRunningExecutionAndHandoff`、`TestAgentRuntimeSwitchBlockedDuringCancelRequestedHandoff`、`TestAgentRuntimeHTTPAndHostRoutes`、`TestAgentRuntimeMigrationFromVersion25`）、`governance_test.go`、`runtime_test.go`、`web/tests/command-center.test.mjs` | schema v26 新增 `cc_agent_runtime`：支持绑定工作区级允许运行时集合（`allowed_adapters`）与当前 `active_adapter_id`、乐观锁切换与幂等、运行中/人工接管（含 `cancel_requested` 持锁态）冲突拦截、`beginExecution` 运行时白名单强校验（未绑定旧身份保持兼容），以及工作台运行时切换；真实 SSH/CLI 宿主机接入仍受门禁 #1/#6 约束 |
| FR-011 | Adapter 注册、能力、连接、健康状态、版本 | 完成 | `runtime_test.go: TestAdapterRegistrationValidationAndIsolation`、`TestAdapterHealthAndDisable`、`TestAdapterRejectsSymlinkedRootAndEscapingProgram`；`cli_adapter_test.go: TestAdapterHealthAuthRequiredAndQuotaRecovery`、`TestHumanLoginRecoveryDoesNotAutomateLogin`、`TestAdapterCLIVersionContractFixtures` | 注册、健康探测、`auth_required` / `quota_exhausted`（含 `retry_after` 与 `error_class`）状态、CLI 版本锁定、脱敏输出夹具与版本漂移和强制结构化输出时的格式漂移 fail-closed 均已实现（schema v24）；真实外部 CLI 进程长期兼容性仍需发布前兼容性验证 |
| FR-012 | 角色动态绑定，含目标、工具范围、预算、IO 契约 | 完成 | `agent_role_test.go`（`TestAgentRoleCRUDAndValidation`、`TestAgentRoleDynamicBindingAndConstraints`、`TestAgentRoleBindBlockedDuringRunningExecutionAndHandoff`、`TestAgentRoleHTTPAndHostRoutes`、`TestAgentRoleMigrationFromVersion29`、`TestReassignTaskEnforcesTargetAgentRoleConstraints`、`TestRoleDeactivationStopsRunningExecutionAndBlocksStartAndMessages`）、`governance_test.go`、`accounting_test.go`、`web/tests/command-center.test.mjs` | schema v30 新增 `cc_role` 与 `cc_agent_role`：支持工作区级角色定义（目标、工具白名单、预算上限、`required_input_terms`/`required_output_terms` 输入输出契约）及版本化动态绑定/解绑（运行中与人工接管期禁止变更）；停用角色立即取消在途执行；在 `Claim`、`Start`、`ReassignTask`、`SubmitResult`、`SendMessage` 与 `beginExecution` 中代码强制校验（未绑定保持兼容），REST、`HostRoutes()` 与 Web 工作台已打通 |
| FR-013 | 本地、SSH、远程 Connector 三种运行时路径 | 完成 | `runtime_exec_test.go`、`runtime_ssh_test.go`、`runtime_remote_test.go` | SSH 为代码与 httptest 级验证，未对真实主机联调 |
| FR-014 | 角色模板、技能配置、团队模板的导入导出 | 完成 | `templates/teams/*.json`、`tools/teamtemplate`、`skills/registry.json`、`agent_role_test.go: TestRoleTemplateExportImportAndHostRoutes`、`web/tests/command-center.test.mjs` | 团队模板（`openagent.team/v1`）、技能注册表与工作区角色模板包导出/原子导入（`openagent.role-templates/v1`、`GET /v1/workspaces/{workspace}/role-templates`、`POST .../role-templates/import`、`HostRoutes()` 与 Web `exportRoleTemplates`/`importRoleTemplates`）均已实现并覆盖 |

### 1.3 任务与协作

| 编号 | 需求摘要 | 状态 | 证据 | 说明 |
|---|---|---|---|---|
| FR-020 | 任务图支持 DAG 依赖、并发分支、条件门、人工审批 | 完成 | `dependency_gates_test.go`（`TestConditionalGateBranchesAndAutoCancelReleasesBudget`、`TestConditionalGateValidationCycleAndDeadOnArrival`、`TestConditionalGateHTTPAndGraphContract`、`TestDependencyConditionMigrationFromVersion26`、`TestDerivedDependencyTransitionsUsePlatformActor`、`TestMigrationReconcilesHistoricalBlockedTasks`）、`mcp_test.go: TestMCPTaskCreateDependencyGates`、`webhook_test.go: TestA2ACreateTaskDependencyGates`、`store_test.go: TestMockLifecycleAndDependencyRelease`、`invariants_test.go: TestDependencyCycleRejectedBeforeWrite`、`deliverables_test.go`、`web/tests/command-center.test.mjs`、`sdk/typescript/tests/client.test.mjs`、`sdk/python/tests/test_client.py` | schema v27–v28 为 `cc_dependency` 增加 `condition`（`on_completed`/`on_failed_terminal`/`on_cancelled`/`on_any_terminal`）；支持并发分支、写入前全图环检测、人工审批、终态按 `platform:state-machine` 条件求值、死分支自动取消并级联释放预留预算、v28 历史阻塞对账、REST/MCP/A2A/TS&Python SDK 一致支持与工作台条件门/级联取消预警 |
| FR-021 | 认领采用租约/版本号/幂等键，禁止重复有效认领 | 完成 | `store_test.go: TestIdempotencyAndLeaseConcurrency`、`TestDifferentMockClaimersCannotBothWin` | 部分唯一索引保证同一任务最多一个有效租约 |
| FR-022 | 平台状态机推进；Agent 只能提交提议、证据或请求 | 完成 | `store_test.go`、`messages_test.go: TestMessagesAreAppendOnlyAndDoNotMutateTasks` | 消息写入不改变任务状态、预算、权限或审批 |
| FR-023 | 正常完成、拒绝、离线、超时、重试、转派、取消、人工接管 | 完成 | `control_test.go`、`store_test.go: TestExpiredLeaseRequiresHumanRecovery`、`retry_test.go: TestIdempotentRetryTransitionsBudgetAndTraceConsistency`、`TestReassignEnforcesRegisteredMockStopsExecutionAndPreservesHandoff`、`TestRetryReassignHTTPAndMigrationFromVersion22`、`agent_role_test.go: TestReassignTaskEnforcesTargetAgentRoleConstraints`；前端 `retryTask, reassignTask, and retryable/terminal task states pass validation`、`countCascadeCancelDependents counts only blocked downstream tasks whose gates become unsatisfiable` | 拒绝、过期租约恢复、取消（Web 提示下游不可逆级联影响数）、接管、可控重试（`failed_retryable`/`failed_terminal`、`attempt_no`/`max_attempts`、`idempotent` 门禁、沿用剩余预留预算、同 `trace_id`）及人工转派（`ReassignTask` 终止在途执行、指定已注册活跃 mock 并校验目标动态角色预算/输入契约）均已实现并覆盖 HTTP 与 Web 工作台，见 3.10、3.29 |
| FR-024 | 自然语言通信与结构化任务协议并行 | 完成 | `messages_test.go: TestStructuredMessagePayloadValidation`、`message_read_test.go` | 七类消息；结构化 payload 走严格 JSON 校验 |
| FR-025 | 动态组织、矩阵式分工、运行期调整角色与依赖 | 完成 | `agent_role_test.go`、`dependency_gates_test.go`、`dynamic_dependencies_test.go`（`TestRuntimeTaskDependenciesUpdateAndStateTransition`、`TestRuntimeTaskDependenciesRejectsCyclesUnsatisfiableAndInvalidStates`、`TestRuntimeTaskDependenciesRejectsAssignedReadyTask`、`TestRuntimeTaskDependenciesHostRoutesAndAuthorization`，提交 `1852d8d3`）、`team_matrix_test.go` & `team_matrix_lifecycle_test.go`（`TestTeamMatrixDynamicAssignmentsDoNotGrantExecutionAuthority`、`TestTeamMatrixVersionScopeAndRevocation`、`TestTeamMatrixPlanningAvailabilityFollowsCatalogLifecycle`、`TestTeamMatrixSchemaMigrationFromVersion33`、`TestTeamMatrixHostRoutesAndAuthorization`，提交 `f3f06ea8`/`4d68b76d`）、`org_learning_test.go`（提交 `f3f06ea8`）、`harness_handoff_test.go`（提交 `862702be`）；前端 `web/src/lib/command-center-runtime-dependencies.ts`、`web/src/lib/command-center-team-matrix.tsx`、`web/tests/command-center.test.mjs` & `web/tests/command-center-a11y.test.mjs`（**152/152 PASS**） | 运行期动态角色模型与绑定见 FR-012；草稿编辑发布见 `task_draft.go`；`UpdateTaskDependencies` 暴露于 REST、`HostRoutes()` 与 Web `TaskIntervention`（ready/blocked 且未分配任务写入前全图环检测与条件门重算）；schema v34 `cc_team`/`cc_team_assignment` 实现非授权人类矩阵化规划与可用性计算，并与 Web `TeamMatrixPanel`（`teamMatrix`/`createTeam`/`updateTeam`/`setTeamAssignment`）打通；schema v33 组织学习提案需经所有者显式批准；schema v35 `HandoffExecution` 原子停执行/校适配器/清控制锁并留存仅含客观引用的交接检查点 |

### 1.4 成果、验证与审计

| 编号 | 需求摘要 | 状态 | 证据 | 说明 |
|---|---|---|---|---|
| FR-030 | 成果不可变版本；变更后旧审查失效或需复审 | 完成 | `deliverables_test.go: TestArtifactRevisionPreservesReviewHistoryAndCumulativeBudget`、`artifact_content_test.go` | 新版本必须重新审查，旧审查不能批准新版本 |
| FR-031 | 验收器可执行测试、规则、人工审批或组合门禁 | 完成 | `verifier_test.go: TestVerifierGateBlocksApprovalUntilRulesAndContentPass`、`TestVerifierRevisionInvalidatesPriorVerificationEvenWithSameHash`、`TestVerifierAdapterCheckRunsDeclaredProgramAndRedactsOutput`、`TestVerifierHTTPAndSchemaMigrationFromVersion21`、`TestVerifierAdapterCheckEnforcesExecutionStartTenantPolicy`、`TestVerifierConcurrentSameKeyExecutesAdapterOnce`、`TestVerifierFencesRunningAndUnconfirmedTaskExecutions`；`deliverables_test.go`；前端 `verifyTask validates request, response, idempotency, and deliverables verifications` | 支持建任务时绑定不可变 `VerifierSpec`（规则检查 `RequireArtifactContent`、`MinArtifactBytes`、`RequiredEvidenceTerms` + 可选工作区白名单 `AdapterCheck`，执行前校验 `PolicyActionExecutionStart` 租户预算/Adapter 类型/跨副本速率策略，见 §3.64），与人工 `Review` 组合门禁；第一阶段写入 `pending_verification_id` 持久化占位合并在途同键并发并接入 `requireTaskExecutionIdle` 执行未结束栅栏（§3.99）；未对当前 `artifact_version` + `artifact_hash` 验收通过前 `Review(approve=true)` 返回 `ErrVerification`（HTTP 409 `verification_failed`）；见 3.7 |
| FR-032 | 事件、trace、审计日志、运行时日志、指标统一关联 | 完成 | `observability_test.go`、`stream_test.go`、`schema.go`（`cc_event`、`cc_governance_event`、`trace_id`） | OTLP/JSON 导出已实现；真实 collector 接入仍是发布门禁 |
| FR-033 | 时间线、状态回放、会话回放；回放不得触发副作用 | 完成 | `replay_test.go: TestReplayHasNoSideEffects`、`TestReplaySessionTranscriptHonoursRedaction`、`TestReplayDoesNotRunProgramsOrWriteFiles` | 回放只读，显式返回 `side_effects: false`；文件级观测证明回放不再次执行命令 |
| FR-034 | 区分 Agent 自述、Harness 事件与客观验证证据 | 完成 | `facts_test.go: TestTaskFactsSeparatesAgentClaimsHarnessEventsAndObjectiveEvidence`、`TestTaskFactsAuthorizationIsolationAndHTTP`、`TestTaskFactsSurfacesUnconfirmedExecutionTermination`；`mcp_test.go: TestMCPReadOnlyDiagnosticsToolsAndCLI`；前端 `taskFacts enforces three-tier trust boundaries and rejects redacted leaks`、`IDEWorkbenchPanel and Task details surface accessible warnings for unconfirmed execution termination`；TS/Python SDK `taskFacts`/`task_facts` | `Store.TaskFacts` 与 `GET /v1/projects/{project}/tasks/{task}/facts`、MCP `task.facts`、`ccctl facts` 及双语言 SDK 返回显式三层只读事实模型（`untrusted_agent_claim` / `platform_harness_event` / `verified_objective_evidence`、`side_effects: false`），隔离 Agent 自述/消息与平台事件/脱敏执行输出（含 schema v36 `termination_unconfirmed` 阻断标志）及实测 SHA-256/独立验收/人工审批证据，并遵守消息脱敏与 200 条上限；见 3.8、3.49、3.80 |

### 1.5 外部接口与终端

| 编号 | 需求摘要 | 状态 | 证据 | 说明 |
|---|---|---|---|---|
| FR-040 | REST 管理资源、提交任务、查询状态、领取成果 | 完成 | `http_test.go: TestHTTPContract`、`routers/commandcenter_integration_test.go` | — |
| FR-041 | WebSocket 推送事件、状态和审批变化 | 完成 | `stream_test.go`（13 个用例） | 只读 tail，支持 `after` 游标、心跳与撤权关闭 |
| FR-042 | 通过 MCP 暴露受治理的团队工具 | 完成 | `mcp_test.go`（15 个用例，含 `TestMCPPhase7ReadOnlyToolsAndCLI`） | 21 个工具（19 只读 + 2 写）；写工具要求幂等键；每令牌 60 请求/分钟 |
| FR-043 | CLI、Webhook、Python/TypeScript SDK、A2A | 完成 | `webhook_test.go: TestA2ACompositeTeamAndCLI`、`mcp_test.go: TestMCPReadOnlyDiagnosticsToolsAndCLI`、`TestMCPPhase7ReadOnlyToolsAndCLI`、`sdk/conformance`、`sdk/python`、`sdk/typescript`、`cmd/ccctl`；npm tarball/Python wheel/Go 本地外部模块验收见 §3.18–3.20、§3.49、§3.78 | `task.facts`/`capability_stats.get`/`recovery_evidence.get` 与阶段 7 只读投影（`ide_workspace.get`/`team_matrix.get`/`policies.list`/`org_proposals.list`/`harness_handoffs.list`）已同步暴露于 MCP、`ccctl` CLI 与双语言 SDK（fail-closed）；实际 registry/Go module 发布仍是 release gate，不是实现缺口 |
| FR-044 | 整个团队可作为复合 Agent 被外部调用 | 完成 | `webhook_test.go: TestA2ACompositeTeamAndCLI`、`TestA2ACreateTaskIsIdempotentAcrossActors` | — |
| FR-045 | Web、桌面、移动共享 API 与权限模型 | 完成 | [ADR-0036](docs/adr/0036-web-pwa-delivery-scope.md)、[ADR-0037](docs/adr/0037-desktop-client-architecture.md)、`delivery_test.go`、`web/`、设备面板查询/反馈及任务跳转回归（§3.46、§3.66）、PWA 壳无障碍回归（§3.67）、`clients/shared`（`8/8` + `tsc`）、`clients/desktop`（`7/7` + `tsc`）、`clients/mobile`（`4/4` + `tsc`）、`clients/conformance`（10 项回环场景）、`cmd/cc-desktop`（`26/26` JS + `18/18` Go + 零跳过 JSONL 门禁，§3.91、§3.94、§3.97–§3.98、§3.102–§3.106） | [ADR-0036](docs/adr/0036-web-pwa-delivery-scope.md) 确认 Web/PWA 为主管理工作台，[ADR-0037](docs/adr/0037-desktop-client-architecture.md) 补充零依赖 Go 原生桌面端宿主 `cmd/cc-desktop`（三栏 Orca 风格 ADE 工作台、只读 Git 工作树/差异检视器、隔离式任务群聊、执行停止/终止重确认、已校验只读产物预览、申请修订/转派/跨 Harness 交接、多连接配置管理与设备注销、Windows DPAPI / macOS Keychain / Linux Secret Service 适配及 `0600` AES-256-GCM 回退、单实例守护、深链 `open`/`stop`、本地 `install`/`uninstall`、确定性无签名多平台打包，以及无障碍语义/键盘焦点加固与真实 Chromium/Edge 渲染验收，不改变 `/v1/` API、权限模型或 `HostRoutes()`）；`clients/mobile` 保留为零依赖 TypeScript 共享 API/深链接骨架；跨 OS 代码签名/公证/自动更新、真机 Keychain/Secret Service 联调与物理屏幕阅读器验收继续由 `可访问性` 与 `ROADMAP.md` 门禁 #2 跟踪 |

### 1.6 安全与治理

| 编号 | 需求摘要 | 状态 | 证据 | 说明 |
|---|---|---|---|---|
| FR-050 | 零信任、最小权限、分层预算、审批、完整审计 | 完成 | `governance_test.go`、`accounting_test.go`、`control_test.go` | P0 基线为固定 RBAC + 事务内授权；不是通用 Policy Engine |
| FR-051 | 凭证不进 Agent 上下文；SSH key、API key、敏感日志隔离/脱敏 | 进行中 | `secrets_test.go`（4 个用例，含 `TestDirectorySecretResolverLoadsSSHCertificateAndRejectsOrphanCert`）、`runtime_redaction_test.go`（2 个用例，含 OpenSSH 证书脱敏）、`runtime_ssh_test.go: TestSSHAdapterCertificateAuthenticationAndValidation`、`TestSSHCancelExecutionReconfirmsTerminationAndUnblocksTask`、`tokens_admin_test.go: TestCredentialRefHiddenFromReadRoles`；`cli_adapter_test.go: TestAdapterCredentialHomeIsolation`、`TestWorkspaceAllowlistExcludesCredentialDirectories`、`TestHumanLoginRecoveryDoesNotAutomateLogin`；`os_isolation_test.go: TestOSIsolationValidationRejectsRootAndWeakContainerConfig`、`TestOSIsolationFailsClosedOnUnsupportedPlatformOrUnconfiguredContainer`、`TestContainerExecutionNameSanitizationAndDeterminism`、`TestContainerIsolationCommandAndExecutionHardening`、`TestContainerExecutionTerminationRequiresNormalAttachedExit`、`TestPrepareIsolatedRuntimeHomeContainerAndCleanup`、`TestContainerCancelExecutionReconfirmsTerminationAndUnblocksTask`；`runtime_process_test_unix.go: TestApplyOSUserIsolationClearsSupplementaryGroups`；`internal/commandcenter/isolationtest/isolation_linux_test.go: TestRealDockerContainerIsolationAndCancellation`、`TestRealOpenSSHUserCertAndProcessGroupCancellation`、`TestRealLinuxOSUserIsolationAndCancellation` | Secret Store 引用（含短周期 OpenSSH 用户证书与私钥绑定校验）、已知凭证与 OpenSSH 证书脱敏、CLI 进程级独立 `runtime_home`（隔离 `HOME`/`USERPROFILE`/`CODEX_HOME`/`XDG_*`/`APPDATA`，且针对 `IsolationOSUser`/`IsolationContainer` 递归校正临时目录属主/权限并保持宿主外层 `0o700`）、工作区/参数/Secret Store denylist 拦截、人工终端重登录恢复、`ContainerRuntimeConfig` 强隔离 OCI CLI、`rm -f` 清理与二次 `CancelExecution` 守护进程终端状态重核验（`confirmContainerTermination`：fail-closed 校验 `ps -a` 与 `inspect` 缺失后才清除 `termination_unconfirmed` 阻断）、以及 SSH 取消保留 pidfile 与二次 `CancelExecution` `confirmSSHTermination`（`SIGKILL -pgid`、`kill -0`、随机挑战码与 marker 清理，fail-closed）已在真实 Linux `dockerd`（`ubuntu-latest`：非 root `65534:65534`、只读根文件系统、`CapEff=0`、`NoNewPrivs=1`、`NON_LO_IFACES=0`、可写 `$HOME/.cache`、零宿主密钥泄漏、取消后 `docker inspect` 确认已删除、初始取消保留 `termination_unconfirmed` 并在二次核验后恢复任务执行）、真实 Linux 内核 `IsolationOSUser`（`sudo` 降权 `UID=65534/GID=65534`、`NoSetGroups:false` 调用 `setgroups(0)` 清空附加组 `GROUPS=0`、可写 `TMPDIR`/`HOME/.cache`、root 文件 `EACCES` 拒绝、`-pgid` 子进程 `ESRCH` 终止）及真实 Linux `/usr/sbin/sshd`（`0fd57c31` `48946517482`：`TestRealOpenSSHUserCertAndProcessGroupCancellation` `0.75s` 覆盖 OpenSSH 用户证书认证、`setsid` 子进程 `ESRCH`、`pidfile` 留存确认与忽略 `SIGTERM` 的 `spawn-trap-term` 进程组 `SIGKILL` 升级释放 `ErrBusy` 后恢复任务执行）上端到端实测通过；多主机生产 SSH 部署、真实 CLI 厂商人工重登录与版本锁定兼容性仍在发布门禁中 |
| FR-052 | 撤销授权立即阻止新的敏感操作 | 完成 | `tokens_test.go: TestAccessTokenExpiryAndMembershipRevocation`、`stream_test.go: TestEventStreamClosesWhenReadPermissionIsRevoked`、`webhook_provenance_test.go: TestWebhookCreatorHostLifecycleAndCreateAdmission`、`TestLegacyWebhookWithoutProvenanceFailsClosed`、`cancel_execution_test.go: TestDisableAgentStopsRunningExecution`、`TestDisableAdapterStopsRunningExecution`、`TestDisableAdapterStopsInFlightVerifierCheck`、`agent_role_test.go: TestRoleDeactivationStopsRunningExecutionAndBlocksStartAndMessages` | 每次调用重查成员关系与宿主账号状态；Webhook 创建者在 v19 起保存宿主 provenance，账号禁用后投递返回 401；`DisableAgent`、`DisableAdapter` 与 `UpdateRole(active=false)` 同事务终态取消在途执行（含 `VerifyTask` 在途 adapter check）并在提交后 signal 终止进程 |
| FR-053 | 人工接管锁，人工与自动控制不能同时写入 | 完成 | `control_test.go: TestHandoffBlocksAutomaticWritesUntilExplicitRelease` | `session_control_lease` 单写者约束 |
| FR-054 | 租户级策略、资源配额、速率限制、成本预算 | 完成 | `accounting_test.go`、`mcp_test.go: TestMCPRateLimit`、`webhook_test.go: TestWebhookRateLimitAndRetryAfterQuotaError`；`cli_adapter_test.go: TestQuotaExhaustedIsNotTaskFailure`、`TestSubscriptionConcurrencyLimit`、`TestSubscriptionDailyAndRoundQuotasAndHTTPContract`、`TestSubscriptionPerTaskCallAndDurationQuotas`、`org_learning_test.go: TestWorkspacePolicyAndProposalHTTPAndHostRoutes`、`policy_quota_test.go: TestCrossReplicaSharedRateQuota`、`TestTenantPolicyEngineEnforcesBudgetAdapterKindAndRate`、`TestTenantPolicyWebhookDeliverDenyRateLimitAndIdempotentReplay`、`TestTenantPolicyArtifactPublishDenyBudgetAndRateLimit`、`TestAutoRecoverySchedulerCooldownRetryableHandoffAndLifecycleSafety` | 成本预算、令牌/Webhook 限速、workspace 内跨 Adapter 共享订阅并发、UTC 日调用/耗时/任务量、任务轮次、单任务累计调用/耗时配额与完整重试豁免（v25）均已实现；v32–v33 `cc_tenant_policy` 与跨副本共享速率配额 `cc_shared_rate_quota` 已接入 `task.create`（含草稿编辑/发布）、`adapter.register`、`execution.start`（含 `VerifyTask` 检查）、`webhook.deliver` 与 `artifact.publish`（`SubmitResult` / `AttachArtifactContent` `SkipRate: true`），并开放至 REST、`HostRoutes()` 与 Web `WorkspaceGovernancePanel`；`auto_recovery.go`（`ReconcileAutoRecoveryOnce` / `StartAutoRecovery`，接入 `controllers/commandcenter.go`）在 `platform:state-machine` 下定时清理到期 `deferred_until` 冷却并重排队有界 `idempotent` `failed_retryable` 任务（严守 `control_owner` 接管锁、生命周期门与过期租约需人工 `RecoverExpired` 不变量）。策略引擎按设计采用确定性优先级规则而非通用 ABAC 表达式语言（通用 ABAC 仍在 `安全` NFR 中列明未做） |

## 2. 非功能需求状态

| 类别 | 状态 | 证据与说明 |
|---|---|---|
| 可靠性 | 完成 | 事务一致性、消息幂等、租约恢复、可配置有界幂等重试（`max_attempts` 1–5）与人工转派（`retry_test.go`）及远程连接器断线恢复（`runtime_remote_test.go`）已实现并覆盖 |
| 可观测性 | 完成 | trace/event/audit 关联、OTLP/JSON 导出、跨进程 loopback collector 接收验证（`TestOutOfProcessOTLPCollectorInterop`）与指标已测；真实生产 collector 运维部署属发布门禁 |
| 安全 | 进行中 | RBAC、凭证隔离、输出脱敏、审计已实现；ABAC、组织级策略、渗透测试与真实 SSH 联调未完成 |
| 可扩展性 | 进行中 | Adapter SDK 与协议一致性测试已实现；插件 API/扩展市场为 P2 |
| 可移植性 | 进行中 | 自托管单二进制与 API-first 成立；多云/边缘未验证 |
| 可访问性 | 进行中 | 已完成代码审计与 ARIA/键盘/响应式加固（跳过链接、区域 `aria-label`、方向键/Home/End 分区切换、`role="group"`、`role="status"`/`aria-live="polite"`、设备 `aria-pressed`、防窄屏溢出与有序标题层级）；`web/tests/command-center-a11y.test.mjs` 覆盖 SSR DOM、阶段 5 四面板契约与合成 API（§3.15–3.16），设备/投递读取代次与独立反馈见 §3.46；`TestCommandCenterResponsivePanelsInBrowser` 的三视口真实渲染矩阵与无跳过结果校验见 §3.21。已发布 `af3dd4a0` 三视口 PASS（§3.58）；紧凑任务焦点及待办打开任务（§3.59–3.60）在 `45eed297` 已有源码与本地回归证据。工作区通知打开项目的精确目录匹配、代次与全宽度焦点（六项命名测试，Web 128/128 PASS，§3.61）；治理/通知面板装饰图标 `aria-hidden="true"` 与礼貌实时加载提示（一项命名回归，Web 129/129 PASS，§3.65）；设备投递打开任务的当前代次/范围、精确目录与任务图、可访问焦点委托及无替代/无写操作（七项命名回归，Web 136/136 PASS，§3.66，提交 `8d74c9b1` 已取得含 `?staleDelivery=1` 三视口的同 SHA 四流远程全绿与 `v2` 元数据一致）；PWA 安装壳的单次操作焦点、持久 live regions、具名安装说明及 44px 地址输入（三项命名回归，Web 139/139 PASS，§3.67）；`TokenPanel` MCP 审计查询代次/导出一致性与 `CapabilityDiagnosticsPanel` 冲突检查取消/状态播报（两项命名回归，Web **141/141 PASS**，§3.68）。原生桌面端 `cmd/cc-desktop` 已补齐 skip-link、地标、WAI-ARIA 标签页键盘导航、`aria-expanded`/`aria-pressed` 同步与弹窗焦点锁定/恢复，并新增真实无头 Edge/Chromium 渲染验收（`TestDesktopWorkbenchRenderedAndAccessibilityInBrowser`，§3.105）。`?appShell=1` 与最新面板改动尚待新候选同 SHA 远程复验，屏幕阅读器与真机仍属 `ROADMAP.md` 门禁 #2 |

## 3. 五个争议点的核验结果

这五项在 `05-Security.md` 中以“已实现”口吻描述，而文档头又整体声明未验证，容易被读成虚构能力。逐条核验如下。

| 能力 | 代码位置 | 测试 | 结论 |
|---|---|---|---|
| 密钥目录 `commandCenterSecretsDir` | `controllers/commandcenter.go:64` 读取配置；`internal/commandcenter/secrets.go:44` `DirectorySecretResolver`；按 `<tenant>/<workspace>/<ref>.json` 解析并绑定 `SecretScope` | `secrets_test.go: TestDirectorySecretResolverReadsAndRotates`、`TestDirectorySecretResolverIsolatesScopesAndRejectsUnsafeReferences`、`TestDirectorySecretResolverRejectsMalformedDocuments` | 完成；未配置目录时 resolver 为空，SSH/HMAC fail closed |
| `max_concurrency` 准入 | `runtime_types.go:250` 限制 1–8；`runtime_store.go:429` `acquireAdapterSlot`；`runtime_local.go:209-283` 超限返回 `ErrBusy` | `runtime_concurrency_test.go: TestAdapterSlotReservationIsBoundedAndReleased`、`TestAdapterWaitQueueAndBackpressure`、`TestAdapterConcurrencyLimitAdmissionAndRecovery` | 完成；是准入拒绝，不是排队等待 |
| 输出脱敏 | `runtime_local.go:100-102` 在所有适配器分支汇合后调用 `redactExecutionOutcome`；规则在 `runtime_redaction.go` | `runtime_redaction_test.go: TestExecutionOutputRedactionRules`、`TestStoredExecutionOutputIsRedacted` | 完成；覆盖 local/SSH/remote 与早期失败路径 |
| 消息保留与脱敏 | `message_governance.go`；表 `cc_message_redaction`（schema:347）、`cc_message_retention`（schema:357） | `message_governance_test.go`（6 个用例，含回放、MCP 读、事务与迁移） | 完成；墓碑保留原 sequence/ID/actor/trace，平台不自动删除 |
| MCP 调用记录 | 表 `cc_mcp_call`（schema:297）；`mcp.go` / `mcp_http.go` 记录 `started`/`ok`/`error` | `mcp_test.go`（7 个用例）、`tokens_test.go: TestAccessTokenMCPCallAudit`、`TestMCPCallAuditSurvivesCanceledContext` | 完成；只记录通过 workspace guard 的项目，外部或畸形项目记空 |

2026-12-01 复跑命令与结果：

```powershell
go test ./internal/commandcenter -tags skipCi -count=1 -vet=off `
  -run "TestDirectorySecretResolver|TestAdapterSlotReservation|TestAdapterConcurrencyLimitAdmission|TestExecutionOutputRedactionRules|TestStoredExecutionOutputIsRedacted|TestMessageRedaction|TestMessageRetention|TestMCPToolWritesScopesAndAudit|TestMCPAuditUsesOnlyAuthorizedProject" -v
```

结果：`ok github.com/the-open-agent/openagent/internal/commandcenter 6.964s`，全部 PASS。

## 3.1 FR-001 生命周期实现口径（2026-12-01，2026-12-02 补齐边界）

项目和 workspace 共用一套状态机：`active → paused → active`，`active|paused → archived`，`active|paused → cancelled`；`archived` 与 `cancelled` 都是终态，不能恢复，也不能互相转换。Web 端 `CommandCenterPage.tsx` 已通过 `LifecycleControls` 挂载项目与工作区的 pause/resume/archive/cancel 按钮。每次变更必须提交当前 `version`，过期版本返回 `409 conflict`；同一幂等键重放返回首次结果。

| 对象与操作 | 权限 | 允许的前态 | 效果 |
|---|---|---|---|
| 项目暂停 | owner / operator | active | 阻止新工作准入，保留在途收尾与消息 |
| 项目恢复 | owner / operator | paused | 重新允许新工作 |
| 项目归档 | owner / operator | active / paused | 要求无在途任务；归档后只读 |
| 项目取消 | owner / operator | active / paused | 不要求先清空任务；级联取消所有非终态任务，释放预留预算，终止 running execution，之后只读 |
| 工作区暂停 | owner | active | 阻止新建项目/Agent/Adapter，并阻止其下所有项目的新工作准入 |
| 工作区恢复 | owner | paused | 重新允许新工作 |
| 工作区归档 | owner | active / paused | 要求其下所有项目均处于终态（`archived` 或 `cancelled`）；归档后只读，且含有的 `cancelled` 项目保持 `cancelled` |
| 工作区取消 | owner | active / paused | 保留已归档项目，取消其余项目及其任务，最后将工作区置为 cancelled |

- **暂停与取消的区别**：暂停只挡住新工作，仍允许 `SubmitResult`、`Review`、`RequestRevision`、`Cancel`、`RequestCancel`、`TakeControl` / `ReleaseControl`、`RecoverExpired` 和 `SendMessage`，让在途工作收尾；取消则同时挡住这些写入，工作不能继续。
- **被暂停挡住的新工作**：`CreateTask`、`Claim`、`Start`、`Execute`、`RegisterMock`、`CreateWebhook`；工作区级还包括 `CreateProject`、`CreateAgent`、`RegisterAdapter`。
- **取消时的任务处理**：除 `completed` / `cancelled` / `rejected` 外的任务全部置为 `cancelled`，清空 claimant、lease 与人工控制；有 `cc_task_allocation` 的任务释放预留预算，没有该行的 legacy 任务跳过预算释放但同样取消；任务与 execution 的旧记录不删除。
- **归档前提**：项目没有处于 `claimed`、`running`、`awaiting_review`、`cancel_requested`、`handoff` 的任务；`ready` / `blocked` 的任务可以随项目一起冻结。工作区归档要求所有项目先进入终态（`archived` 或 `cancelled`）。
- **归档/取消后**：读取（任务、事件、图、成果、项目/工作区列表）和幂等回放仍可用；任务、消息、Webhook 等业务写入返回 `ErrLifecycle`，对终态对象再调 `pause` / `resume` / `archive` / `cancel` 返回 `ErrConflict`。
- **迁移**：schema v18 给 `cc_project`、`cc_workspace` 增加 `state` 与 `version`，旧行默认 `active` / `1`；schema v20 重建两张表，把 CHECK 扩为 `active|paused|archived|cancelled` 并保留全部行。迁移期间临时关闭外键，提交前执行 `PRAGMA foreign_key_check`。
- **HTTP**：`POST /v1/projects/{project}/pause|resume|archive|cancel`、`POST /v1/workspaces/{workspace}/pause|resume|archive|cancel`。生命周期拒绝映射为 `409 {"error":"lifecycle"}`。八个路由均由 `HostRoutes()` 暴露；`TestHostSessionLifecycleCommandsEndToEnd` 通过 `NewHostHTTPHandler` 走真实会话端到端验证 pause/resume/archive/cancel、非成员拒绝、取消幂等、消息留存与工作区级联；`routers/commandcenter_integration_test.go` 的 `TestCommandCenterHostSessionIntegration` 进一步通过真实 Beego 路由、登录会话与 authz 过滤器验证项目/工作区取消、取消后 409 准入和任务级联，不再只验证 allowlist 或单层 handler。

证据：`lifecycle_test.go` 与 `cancel_execution_test.go` 中的生命周期/取消测试；专项测试与全包结果见 3.3、3.6。**范围边界**：取消不提供硬删除接口，审计依赖既有 `cc_event` / `cc_governance_event` 与任务事件。

## 3.2 Webhook 创建者生命周期补口（2026-12-01）

这是对代码审查 M12 的收口，也是 FR-052 的证据补强：此前 Webhook 只重查创建者的 workspace membership，不查宿主账号是否已被禁用；账号禁用后，旧 Webhook 仍能创建任务或发消息，与访问令牌的“禁用即失效”不一致。

- **schema v19**：`cc_webhook` 增加 `creator_host_provider`、`creator_host_subject`、`creator_host_name`，默认空串。
- **迁移回填**：从同一 tenant/workspace/actor 的最近一份 `cc_access_token` 宿主 provenance 回填；找不到可回填令牌的行保持空串。
- **创建准入**：配置了 `actorVerifier` 时，创建者必须携带合法宿主身份，否则返回 `ErrDenied`；本地未配置 verifier 时保持旧行为。
- **投递校验**：`authenticateWebhook` 在验证 bearer/HMAC 之后、开启写事务之前调用 `actorVerifier`；账号禁用/删除立即返回 `ErrDenied`，HTTP 映射为 401。verifier 在事务外执行，不占用单连接池。
- **失败关闭**：v19 之前创建且无法回填 provenance 的 Webhook，在配置 verifier 后一律拒绝，需重新创建；这是有意的安全取舍，不是兼容性缺陷。
- **证据**：`webhook_provenance_test.go` 的 4 个测试；专项 `go test ... -run "TestWebhookCreatorHost|TestWebhookHostVerifier|TestLegacyWebhook|TestWebhookProvenanceMigration"` 通过（1.911s），`internal/commandcenter` 全包通过（52.494s）。

## 3.3 FR-001 “取消”语义与实现（2026-12-01）

“取消”按“终止并保留审计”落地，不是硬删除，也不与归档同义：

- **语义**：`cancelled` 是终态；项目/工作区保留全部任务、消息、成果、事件和审计行，但停止新工作。`archived` 表示正常收尾后的只读留存；`cancelled` 表示中途终止。
- **项目取消**：允许 `active|paused`，owner/operator，要求精确 `version`；级联取消所有非终态任务（包括 `blocked`、`ready`、`claimed`、`running`、`awaiting_review`、`cancel_requested`、`handoff`），释放已预留预算，清空 claimant/lease/人工控制；running execution 在同一事务内置为 `cancelled`，提交后 signal，不等待进程退出。
- **工作区取消**：owner only，允许 `active|paused`；已归档项目保持 `archived`，其余项目逐个取消并级联任务，最后工作区置 `cancelled`。
- **准入**：取消后 `requireProjectOpen` 同时拒绝 `archived` 与 `cancelled`；创建任务、认领、启动、执行、消息、Webhook、Adapter/Agent 注册等写入返回 `ErrLifecycle`；读取与历史审计保留。
- **schema v20**：SQLite 不能原地改 CHECK，`widenLifecycleStates` 用“重建表 → 复制行 → 改名”将 `cc_project` / `cc_workspace` 的 `state` 扩为 `active|paused|archived|cancelled`。迁移在 `Open` 中临时关闭外键，提交前执行 `PRAGMA foreign_key_check`；v17 加列测试、v19 带任务的迁移测试均通过。
- **HTTP**：新增 `POST /v1/projects/{project}/cancel`、`POST /v1/workspaces/{workspace}/cancel`，请求体 `{"version":N}`；生命周期拒绝仍映射 `409 {"error":"lifecycle"}`。
- **边界**：v19 之前没有 allocation 的 legacy task 取消时跳过预算释放，不阻断整批取消（`TestProjectCancelToleratesLegacyTaskWithoutAllocation`）；没有新增硬删除接口。单任务 `Cancel` 与 `AcknowledgeCancellation(acknowledged=true)` 均已在同一事务内置终态该任务的 running execution 并在提交后 signal 停止进程（`TestTaskCancelStopsRunningExecution`、`TestCancellationAckStopsRunningExecution`）。工作区归档允许其下包含 `cancelled` 项目（只要全部项目为 `archived` 或 `cancelled` 终态即可，`TestWorkspaceArchiveAllowsCancelledProjectsWhileKeepingCancelledTerminal`），而 `cancelled` 项目/工作区自身仍不能再转为 `archived`（`ErrConflict`）。

证据：`lifecycle_test.go` 的 `TestProjectCancelStopsWorkReleasesBudgetAndKeepsAudit`、`TestWorkspaceCancelCascadesOpenProjectsButKeepsArchivedOnes`、`TestCancelAuthorizationAndHTTPContract`、`TestProjectCancelToleratesLegacyTaskWithoutAllocation`、`TestLifecycleCancelledMigrationPreservesTaskGraph`、`TestHostRoutesExposeLifecycleCommands`、`TestHostSessionLifecycleCommandsEndToEnd`；`cancel_execution_test.go` 的 `TestProjectCancelStopsRunningExecution`；`routers/commandcenter_integration_test.go` 的 `TestCommandCenterHostSessionIntegration`（真实 Beego 路由 + 登录会话 + authz）。**2026-12-01 取消轮验证（host 路由补丁、host 端到端用例与 Beego 会话集成之后）**：8 项取消与 host 路由专项 PASS（`ok ... 3.390s`，其中真实子进程停止 2.18s、host 会话端到端 0.17s）；`TestCommandCenterHostSessionIntegration` PASS（2.91s，routers 包 8.947s）；整包 `go test ./internal/commandcenter -tags skipCi -count=1 -vet=off` PASS（60.676s，覆盖全部生命周期/取消测试）；全仓 `go test ./... -count=1 -vet=off -tags skipCi -p 1` PASS（退出码 0，commandcenter 60.676s、routers 3.318s，本机串行总耗时 181.654s）；`go test -race ./internal/commandcenter ./routers -count=1 -tags skipCi -vet=off` PASS（205.863s / 13.959s，无 race 报告）；前端 `node --experimental-strip-types --test tests/command-center.test.mjs` 43/43 PASS；`gofmt -l internal/commandcenter` 无输出，`go vet ./internal/commandcenter`、`go build ./internal/commandcenter ./controllers ./routers` 均通过。此前记录的 55.284s / 53.175s / 169.128s 是新增端到端用例之前的旧结果，不再作为当前证据。Minor 批次后的最新全仓/race 数字见 §3.4。

## 3.4 代码审查 Minor 加固批次（2026-12-01）

本轮处理不需要产品决策的 Minor，不改 FR 状态表。先落地 7 项：

- **m2 WebSocket 同源**：`NewHTTPHandler` 默认用 `allowedHostOrigin` 检查 `Origin`；`NewHostHTTPHandler` 在外层 public-origin/fetch-site 检查通过后才关闭内层检查，避免 TLS 终止代理被二次拒绝。`TestEventStreamOriginCheck` 覆盖跨源 403 与同源升级。
- **m3 REST 严格输入**：`page` 拒绝重复 `after`/`limit`；`decode` 拒绝空体、`null` 与尾随 JSON。`TestHTTPContract`、`TestDecodeRejectsNullAndEmptyBodies` 覆盖。
- **m4 约束分类**：`isUniqueViolation` 只把 UNIQUE 失败映射为 `ErrBusy`；`TestIsUniqueViolationOnlyMatchesUniqueness` 覆盖 UNIQUE/FK/CHECK/NOT NULL。
- **m5 取消读回**：`CancelExecution` 提交后用 `context.WithoutCancel` 加 5 秒超时读回，客户端断开不再把已提交的取消报成失败；没有单独的断开时序测试。
- **m7 超时溢出**：`TimeoutSeconds` 先与 `maxExecutionTimeout/time.Second` 比较再乘；`TestExecutionTimeoutBoundRejectsTooLong` 增加 `1<<62` 用例。
- **m10 A2A 审计**：先 `projectInTokenWorkspace`，拒绝时审计空 project；`TestA2ARejectedProjectIsNotPersistedInAudit` 覆盖。
- **m11 A2A task ID**：`derivedA2ATaskID` 已含 tenant/actor/kind/project/key；`TestA2ACreateTaskIsIdempotentAcrossActors` 覆盖不同 actor 同 key。

收尾批次再处理 6 项：

- **m8 local root 展示**：`LocalAdapterConfig` 增加 `resolved_root`；保留 lexical `root` 供 program 前缀校验，另存 `EvalSymlinks` 后的真实路径。`TestAdapterRegistrationValidationAndIsolation` 断言普通目录记录 resolved root；符号链接分支在本机因 Windows 权限 SKIP。
- **m9 Webhook re-arm/CAS**：核对确认 M4 已有清空旧 `action/target_id/response` 和 `WHERE outcome='started'` 的 CAS；新增 `TestWebhookDeliveryRetryRearmsAndLateFinishCannotOverwrite` 覆盖重试清空旧字段与延迟 finish 不覆盖终态。
- **m17 GitHub 事件 allowlist**：`parseWebhookPayload` 在解析前校验 `ping/issues/workflow_run/check_run`；`TestParseWebhookRejectsUnknownGitHubEvent` 覆盖未知事件 `ErrInvalid`。
- **m18 取消后禁止新交付**：`AttachArtifactContent` 对 `Cancelled`/`Rejected` 返回 `ErrLifecycle`；`TestArtifactContentCannotFollowCancellation` 覆盖无内容残留。
- **m19 只读健康详情**：`Adapters` 对无写权限角色同时清空 `credential_ref` 与 `health_detail`；`TestAdapterHealthFailsWhenProgramRemoved` 覆盖 viewer 只看到 `unhealthy`。
- **m20 控制字符与缺失区分**：`validText` 拒绝除 `\n`/`\r`/`\t` 外的 C0 控制字符和 DEL；`storeTask` 在 0 行更新时区分 `ErrNotFound` 与 `ErrConflict`。`TestValidTextRejectsControlCharacters`、`TestCreateTaskRejectsControlCharacters`、`TestStoreTaskDistinguishesMissingRowFromVersionConflict` 覆盖。

复核批次关闭剩余的 m1/m6/m12–m16：

- **m1 回放与任务图上限**：`replayStates` 使用 `stateAfter` 键集游标、`MaxReplayStates=1000` 和多读一行检测截断，返回 `states_truncated`/`next_state_after`；`TaskGraphPage` 使用 `after`、`MaxGraphTasks=2000`，返回 `truncated`/`next_after`。`TestReplayStatesAndTaskGraphAreBoundedAndPaginated` 覆盖任务图两页推进、依赖边归属和 states 截断。
- **m6 执行历史分页**：`ExecutionsPage` 把 `after` execution id 解析为创建秒，按 `(created_at, id)` 键集分页并多取一行检测截断，返回 `ExecutionPage{executions, next_after, truncated}`；`limit` 默认/上限均为 200。`Executions` 保留为默认首页的兼容入口；REST 路由返回新信封。`TestExecutionsPagePaginatesAndValidatesCursor` 覆盖 store 两页推进、缺失游标 404、非法 limit 和真实 HTTP handler 的信封字段。
- **m12 前端轮换状态**：`applyAccessTokenRotation` 在同一次状态更新中把旧 token 标为 `revoked_at`、写 `grace_until`，再 upsert 新 token；页面随后后台重读服务端时钟。前端测试 `a successful rotation immediately revokes the old row and shows its grace deadline` 覆盖。
- **m13 501 分类**：TypeScript/Python SDK 均把 501 映射为 `runtime_failure` 且 `retryable=false`；`501 is classified as runtime_failure and never retried`、`test_501_is_runtime_failure_and_not_retried` 覆盖。
- **m14 响应上限**：TypeScript/Python SDK 与 Go client 均限制 4 MiB 并显式报错；`oversized responses fail explicitly without silent truncation`、`test_oversized_response_fails_explicitly`、`TestClientRejectsUnsafeURLsAndOversizedResponses` 覆盖。
- **m15 URL 限制**：两套 SDK 与 Go client 拒绝 userinfo/query/fragment，非 loopback 要求 `https`；`baseUrl rejects userinfo and non-loopback http while allowing loopback http`、`test_base_url_rejects_userinfo_and_non_loopback_http`、`TestClientRejectsUnsafeURLsAndOversizedResponses` 覆盖。
- **m16 前端事件校验**：`checkedEvents` 校验 protocol、sequence、event_id、trace_id、actor、type、created_at、task_id、task_version、state；`ProjectEvent` 不含 payload 字段。`event validation rejects malformed event protocol, type, task_id or state` 覆盖四类拒绝。

验证：首批 6 项专项 PASS（`ok ... 3.851s`）；收尾批 8 项专项 PASS（`ok ... 4.365s`）；`internal/commandcenter` 整包 PASS（63.110s）；`routers` PASS（9.074s）；全仓 `go test ./... -count=1 -vet=off -tags skipCi -p 1` 退出码 0（commandcenter 57.483s、routers 3.316s）；`go vet ./internal/commandcenter`、`go build ./internal/commandcenter ./controllers ./routers` 通过。`-race` 分两包重跑：`internal/commandcenter` PASS（170.527s），`routers` PASS（7.536s），无 race 报告；此前一次合并命令跑满 11 分钟被 `go test` 默认超时杀掉，随后单独重跑未复现，保留为不稳定记录。复核批：`TestExecutionsPagePaginatesAndValidatesCursor` PASS（4.665s）。m6 信封改造后最终回归：`internal/commandcenter` 整包 PASS（60.245s），`routers` PASS（8.858s），全仓退出码 0（commandcenter 57.487s、routers 3.269s），`go vet`/`go build` 通过；`-race` 分两包重跑（本机需 `CGO_ENABLED=1` 且 PATH 含 `C:\msys64\ucrt64\bin`）：commandcenter PASS（172.249s）、routers PASS（12.954s）。TypeScript SDK 22/22，Python SDK 31/31，前端最终 52/52，`tsc --noEmit` 通过。20 项 Minor 已全部关闭；M9 见 §3.5。

## 3.5 M9 审计保留策略（2026-12-01，schema v21）

- **热/冷分层**：schema v21 新增 `cc_mcp_call_archive`，字段包含原始 `sequence`、`tenant_id`、`token_id`、`token_hint`、`workspace_id`、`actor_id`、`tool`、`project_id`、`outcome`、`error_code`、`created_at` 与 `archived_at`。迁移只建表，不移动或删除已有行。
- **保留窗口**：`cc_mcp_call` 热表保留 180 天；更早的行按 1000 行一批复制到归档表后再从热表删除。`cc_access_token` 元数据保留 365 天；只有已撤销或过期、且不再被热审计行引用的行才会删除。create/revoke/rotate 路径的 `pruneAccessTokenHistory` 也按 365 天判定，`MaxAccessTokenHistory` 只限制管理列表，不再按条数提前删除。归档行保留 `token_hint`，因此 token 元数据删除后冷证据仍可读。
- **触发**：`beginMCPCall` 调用 `maybePruneAudit`，24 小时内最多执行一次；失败清空节流标记，下一次 MCP 调用重试。保留任务不在迁移/启动路径执行，不新增 HTTP 删除接口。
- **测试**：`TestAuditRetentionArchivesOldCallsAndPrunesTokens` 覆盖 180 天归档、热审计 token 保留、无引用 token 删除、`token_hint` 与二次执行幂等；`TestAccessTokenHistoryPruningKeepsCurrentAndAudited` 覆盖 365 天内已撤销 token 不因条数被删；`TestAuditRetentionSchemaMigratesFromVersion20` 覆盖 v20→v21 建表且原有 `cc_mcp_call` 行保留。定向测试 PASS（0.17s / 0.11s / 1.12s）。
- **最终回归**：全仓 `go test ./... -count=1 -vet=off -tags skipCi -p 1` 退出码 0（commandcenter 59.314s、routers 9.040s），`go vet`/`go build` 通过，`-race` PASS（224.783s / 13.291s），前端 52/52、TypeScript SDK 22/22、Python SDK 31/31。
- **边界与冷存储迁移**：平台不自动删除 `cc_mcp_call_archive`；新增受控导出与游标确认清理原语（`Store.MCPCallArchive` / `Store.PurgeMCPCallArchive`，owner 专属 HTTP `GET /v1/workspaces/{workspace}/mcp-calls/archive` 与 `POST .../mcp-calls/archive/purge`，以及运维 CLI `ccctl audit-archive-export` / `ccctl audit-archive-purge`）。清理必须先完成只读导出与文件校验，且在事务内校验 `through_sequence`、`expected_count` 与规范 NDJSON SHA-256 `export_digest` 完全一致后才删除对应归档行并写 `audit.archive.purged` 治理事件（`TestMCPCallArchiveExportAndVerifiedPurge`）。

## 3.6 产品/运维口径边界收口（2026-12-02）

- **工作区归档兼容已取消项目**：`nonTerminalProjects` 允许所有项目处于 `archived` 或 `cancelled` 终态时归档工作区；已 `cancelled` 的项目/工作区本身保持终态不可转 `archived`。`TestWorkspaceArchiveAllowsCancelledProjectsWhileKeepingCancelledTerminal` 覆盖。
- **单任务取消同步停止运行中执行**：`Cancel` 与 `AcknowledgeCancellation(acknowledged=true)` 通过 `cancelTaskExecutions` 在事务内将 `running` execution 置为 `cancelled`，提交后触发 `signalExecution` 终止进程；幂等重放不重复触发。`TestTaskCancelStopsRunningExecution`、`TestCancellationAckStopsRunningExecution` 覆盖。
- **归档表冷存储搬迁原语**：`MCPCallArchive` 按 `sequence` 升序分页导出并计算确定性 SHA-256 摘要；`PurgeMCPCallArchive` 在事务内校验 `through_sequence + expected_count + export_digest` 全部匹配且写 `audit.archive.purged` 治理事件后再删除，不自动删档；`ccctl audit-archive-export` / `audit-archive-purge --verify-file` 提供离线冷备与防篡改校验闭环。`TestMCPCallArchiveExportAndVerifiedPurge` 覆盖。
- **M3 启动提示与前端能力位**：`controllers/commandcenter.go` 在 `commandCenterSecretsDir` 未配置时输出 `logs.Warn` 启动提示；新增 `GET /v1/capabilities`（返回 `{"secret_store": bool}`，已挂载 `HostRoutes()`），工作台 `LiveWorkbench` / `WebhookPanel` 在初始化即锁定 HMAC 并展示提示，不必先失败一次。`TestHostCapabilitiesReportsSecretStore` 与前端测试 `capabilities, me, and admin token rotation checks fail closed` 覆盖。
- **M10 管理员代轮换令牌确认提示**：工作台 `LiveWorkbench` 读取 `GET /v1/me` 后将 `currentActorID` 传入 `TokenPanel`；owner 轮换他人令牌时（`isAdminTokenRotation`），界面显示“将以成员 `<actor_id>` 身份签发并写审计”的警告并要求勾选确认框后才可提交。前端测试 `capabilities, me, and admin token rotation checks fail closed` 覆盖。
- **2026-12-02 验证**：`gofmt -l internal/commandcenter controllers/commandcenter.go` 无输出；`go vet ./internal/commandcenter ./controllers ./routers` 与 `go build ./internal/commandcenter ./controllers ./routers ./cmd/ccctl` 通过；`go test ./internal/commandcenter ./routers -tags skipCi -count=1 -vet=off -p 1` 全部 PASS（`internal/commandcenter` 132.218s、`routers` 9.297s）；前端 `node --experimental-strip-types --test tests/command-center.test.mjs tests/command-center-app.test.mjs` 53/53 PASS、`tsc --noEmit` 与 ESLint 通过。本次未重跑 `-race`、全仓其余包、SDK 套件或真实浏览器渲染。

## 3.7 FR-031 独立验收器（2026-12-02，schema v22）

- **不可变规格与组合门禁**：`NewTask.Verifier` 在创建任务时校验并写入 `cc_task_verifier`（`RequireArtifactContent`、`MinArtifactBytes`、`RequiredEvidenceTerms`、可选 `AdapterCheck` 绑定工作区已启用且白名单登记的程序），任务读取（`GetTask`、`TaskGraphPage`）附带返回。
- **两阶段执行与脱敏审计**：Human（`RoleReviewer`/`RoleOperator`/`Owner`）通过 `Store.VerifyTask` 或 `POST /v1/projects/{project}/tasks/{task}/verify` 执行验收。第一阶段在短事务内校验权限、幂等回执与规则并申请 adapter 并发槽位；若需运行 `AdapterCheck`，释放事务后通过 `runPlanWithLifecycle(..., durable=false)` 同期运行并走统一输出脱敏；第二阶段在事务内写入不可变 `cc_verification_record`（含检查明细、退出码、脱敏输出、耗时）及 `task.verified` / `task.verification_failed` 事件，并在 `TaskDeliverables.Verifications` 中可读。
- **强制门禁与版本失效**：对带 `VerifierSpec` 的任务，`Review(approve=true)` 必须在 `cc_verification_record` 中存在绑定当前 `(task_version/artifact_version, artifact_hash)` 且 `passed = 1` 的记录，否则返回 `ErrVerification`（HTTP 409 `verification_failed`）；`RequestRevision` 后新版本的 `artifact_version` 即使内容与哈希完全一致也不继承旧验收结果。Mock 与 `RoleViewer` 调 `VerifyTask` 返回 `ErrDenied`；宿主 `HostRoutes()` 与 Web 工作台（`Backend.verifyTask`、任务详情规格展示、History 校验记录与“执行独立验收”按钮）已打通。

## 3.8 FR-034 显式三层事实模型（2026-12-02）

- **三层隔离模型**：`TaskFactModel`（`internal/commandcenter/facts.go`）在单次只读事务内将同一任务的事实严格划分为三层，互不混用信任等级：
  1. `agent_claims`（`trust: "untrusted_agent_claim"`）：Agent/Mock 提交的 `cc_artifact_version` 声明及该任务下 `actor_kind = mock_harness` 的协作消息，遵守 `cc_message_redaction` 墓碑语义（已脱敏消息不返回正文与 payload），不包含人类消息。
  2. `harness_events`（`trust: "platform_harness_event"`）：平台 `cc_event` 状态转移与 `cc_execution` 脱敏执行输出（不含凭证引用）。
  3. `objective_evidence`（`trust: "verified_objective_evidence"`）：`cc_artifact_content` 读取时重算 SHA-256 并输出 `digest_matches`（字节篡改立即反映为 `false`）、独立验收器 `cc_verification_record` 与人工审批 `cc_review_record`。
- **只读与边界**：`side_effects: false`，每组列表上限 `MaxTaskFactEntries = 200`（超限时设置 `truncated: true`）；路由 `GET /v1/projects/{project}/tasks/{task}/facts` 已加入 `HostRoutes()` 与 Web 工作台任务详情（`Backend.taskFacts` 与“三层事实验证模型”卡片）。

## 3.9 ROADMAP 近端门禁独立进程互操作验证（2026-12-02）

- **跨进程 Remote Connector（`sdk/adapter/cmd/cc-connector` + `TestOutOfProcessRemoteConnectorInterop`）**：独立 OS 进程监听本地随机端口、生成自签 ECDSA P-256 证书并计算 SPKI SHA-256，校验错误 pin 拒绝、健康协商通过、执行回传凭证脱敏、幂等重放与 FR-031 `VerifyTask` 远程检查闭环。
- **跨进程 OTLP 接收端（`TestOutOfProcessOTLPCollectorInterop`）**：独立 OS 进程通过真实 TCP HTTP 接收 `ObservabilityForwarder` 导出的 `traces` 与 `metrics` JSON 文档，校验 Bearer 鉴权、结构完整性，且确认不包含执行输出文本。

## 3.10 FR-023 可控重试与人工转派（2026-12-02，schema v23）

- **状态机与预算口径**：`cc_task` 在 schema v23 新增 `attempt_no`（每次 `Claim` 自增）、`max_attempts`（1–5，默认 1）、`idempotent`（默认 false）、`assigned_claimant` 与 `failure_reason`。
- **失败判定（`FailTask` / `POST .../fail`）**：仅 lease 持有 mock 可上报执行失败并终止运行中 `cc_execution`。只有建任务时声明 `idempotent=true` 且 `attempt_no < max_attempts` 才允许进入 `failed_retryable`，通过 `consumeReservedBudget` 扣除已用额度并沿用剩余预留预算；否则进入终态 `failed_terminal` 并释放全部剩余预留预算。
- **重试与转派（`RetryTask` / `ReassignTask`）**：Human（owner/operator）可将 `failed_retryable` 重置为 `ready`（不重复预扣预算、同 `trace_id`、`Claim` 推进 `attempt_no`）；`ReassignTask`（`POST .../reassign`）允许对 `ready`/`claimed`/`running`/`failed_retryable` 终止运行中执行并指定同项目已注册且活跃的 `target_actor`，不能绕过 `handoff` 或 `cancel_requested`。`/retry` 与 `/reassign` 已挂载 `HostRoutes()` 与 Web 工作台，并纳入 `Attention` 投影。

## 3.11 v23 阶段工作区复核（2026-12-02，历史快照）

- `go test ./internal/commandcenter ./routers -tags skipCi -count=1 -vet=off -p 1`：两个包均 PASS（`internal/commandcenter` 62.943s，`routers` 8.719s）。
- `node --experimental-strip-types --test web/tests/command-center.test.mjs web/tests/command-center-app.test.mjs`：56/56 PASS；本地 TypeScript 编译器执行 `tsc --noEmit -p web/tsconfig.json`：PASS。
- `go test ./sdk/... -tags skipCi -count=1 -vet=off -p 1`：`sdk/adapter` PASS，`sdk/adapter/cmd/cc-connector` 无测试文件；这不是完整 Python/TypeScript SDK 套件的本轮复跑。
- 本轮没有重跑全仓 `go test ./...`、`-race`、ESLint、生产构建、真实浏览器/屏幕阅读器、真实 SSH、外部 connector 部署或生产 OTLP collector；这些仍不能标记为本轮已验证。

## 3.12 本次确认的 CLI Harness 设计与实现（2026-12-02，schema v24 验证快照）

本节记录用户确认的 CLI Harness 边界的当前落地情况（`cli_isolation.go`、`cli_contract.go`、`subscription_quota.go`、`runtime_local.go`、`runtime_store.go`、`cli_adapter_test.go`）：

1. **进程级 Runtime Home 隔离与目录 Denylist**：`LocalAdapterConfig.RuntimeHome`（缺省时每次执行分配临时隔离目录并在结束后清理）通过 `isolatedEnvironment` 将 `HOME`、`USERPROFILE`、`XDG_*`、`APPDATA`、`LOCALAPPDATA`、`CODEX_HOME`、`CLAUDE_CONFIG_DIR`、`GEMINI_CLI_HOME`、`TMPDIR` 全量隔离，不再继承宿主 `HOME`。`validateAdapterSecurityPaths` 与 `validateExecutionArgv` 对工作区 root、program、runtime home、`DirectorySecretResolver` 密钥目录及运行参数施加显式 denylist，拒绝 `.codex`/`.claude`/`.ssh`/`.aws`/`.gnupg`/`.config/gh`/浏览器 profile/`auth.json`/Secret Store 等路径（`TestAdapterCredentialHomeIsolation`、`TestWorkspaceAllowlistExcludesCredentialDirectories`）。独立 OS 用户/容器 UID 隔离仍由部署宿主负责，属发布门禁。
2. **订阅级并发与可观察用量配额（`cc_subscription_quota`）**：Adapter 可声明 `SubscriptionID` 与 `SubscriptionMaxConcurrency`；人类写角色可通过 `SetSubscriptionQuota` / `POST /v1/workspaces/{workspace}/subscriptions/{subscription}/quota` 配置跨 Adapter 共享的 `max_concurrency`（1–8）、`max_calls_per_day`、`max_rounds_per_task`、`max_duration_ms_per_day` 与 `max_tasks_per_day`。运行时分别持有订阅槽位与 Adapter 槽位，防止多个 Adapter 绕过同一订阅并发上限；每次执行记录结构化或带 `estimated: true` 标记的 `CLIUsage`（`TestSubscriptionConcurrencyLimit`、`TestSubscriptionDailyAndRoundQuotasAndHTTPContract`）。
3. **非失败的 `auth_required` / `quota_exhausted` 健康状态与人工恢复**：健康检查（`CheckAdapterHealth`）与执行落盘（`finishExecution`）在命中 `quota_exhausted` / `rate_limit` 或 `auth_required` 时将 Adapter 健康置为 `HealthQuotaExhausted`（记录 `health_retry_after` 与 `health_error_class`）或 `HealthAuthRequired` 并阻止后续敏感执行（`ErrQuotaExhausted` / `ErrAuthRequired`），在人工排障或终端重新登录后通过显式健康探测才重新恢复 `healthy`（`TestAdapterHealthAuthRequiredAndQuotaRecovery`、`TestHumanLoginRecoveryDoesNotAutomateLogin`）。新增 `Store.DeferTaskOnQuota`（`POST /v1/projects/{project}/tasks/{task}/defer-quota`）可在不增加 `attempt_no`、不产生失败成果、不扣减预算的前提下把任务退回 `ready`，`Attention` 投影将此类执行标记为 `adapter_quota_exhausted` / `adapter_auth_required` 告警而非 `execution_failed`（`TestQuotaExhaustedIsNotTaskFailure`）。
4. **CLI 版本锁定与脱敏输出契约夹具**：`CLIAdapterContract`（`cli_name`、`locked_version`、`output_protocol: "cc-cli-v1"`、`require_structured_output`、`version_args`）配合 `testdata/cli_fixtures/` 下的 5 份脱敏夹具，验证正常执行、认证失败、额度限制、版本漂移及启用强制结构化输出时的格式漂移按照契约 fail closed（`TestAdapterCLIVersionContractFixtures`、`TestCLIAdapterMigrationFromVersion23`）。

**补充核验边界（代码与测试）：** 九个 CLI 专项测试于本轮实际执行，9/9 PASS（11.853s，含 v23→v24 迁移）。`runtime_home` 和路径约束不是 OS 强隔离；测试使用合成进程与测试文件，不读取真实用户凭证。额度退回保持现有 `attempt_no`，后续首次 `Claim` 消费 `quota_deferred` 时不再自增 `attempt_no`（`TestQuotaExhaustedIsNotTaskFailure`、`TestQuotaDeferralRequiresEvidenceAndSingleUsePerAttempt`）；该豁免现在要求真实配额失败证据且每个 attempt 只能用一次。日配额是 UTC 窗口下执行准入与结束结算的本地统计，不是实时供应商余额或精确硬限额。订阅共享范围是 workspace 和本进程；订阅管理及告警的完整 Web/SDK 操作体验没有专项端到端验证。

## 3.13 v25 单任务配额与完整重试豁免（2026-12-02，schema v25）

在 schema v24 基础上补齐两项 `FR-054` / `FR-023` 缺口（`schema.go`、`store.go`、`types.go`、`runtime_types.go`、`retry.go`、`subscription_quota.go`、`cli_adapter_test.go`）：

1. **单任务累计调用/耗时配额**：`cc_subscription_quota` 新增 `max_calls_per_task` 与 `max_duration_ms_per_task`；`checkSubscriptionAdmissionInTx` 在准入阶段统计同一任务下该订阅的非 `quota_exhausted`/`auth_required` 历史执行累计调用次数与耗时，超限返回 `ErrQuotaExhausted`（`TestSubscriptionPerTaskCallAndDurationQuotas`、`TestCLIAdapterMigrationFromVersion23` 覆盖 v23→v25 升级）。
2. **完整重试豁免与冷却转派**：`cc_task` 新增 `quota_deferred` 与 `deferred_until`；`DeferTaskOnQuota` 写入退避标记与冷却截止时间（不改 `attempt_no`），未转派且处于 `deferred_until` 冷却期内的 `Claim` 返回 `ErrQuotaExhausted`，冷却后或经 `ReassignTask` 清除 `deferred_until` 后首次 `Claim` 消费 `quota_deferred` 而不自增 `attempt_no`；`FailTask` 显式拒绝 `quota_exhausted`/`rate_limit`/`auth_required` 错误类别（`TestQuotaExhaustedIsNotTaskFailure`、`TestSubscriptionPerTaskCallAndDurationQuotas`）。
3. **范围边界**：独立 OS 用户/容器强隔离、真实外部 CLI 二进制联调、后台自动恢复定时调度与跨副本分布式配额仍未实现或未验证，不受 schema 升级替代。

## 3.14 2026-12-02 代码审查修复（schema 仍为 v25）

对照 `CODE_REVIEW_Command_Center_2026-12-02.md` 修复 4 个 Major 与 7 个 Minor，未新增数据库 schema 版本：

1. **M1 验收器配额计费**：`VerifyTask` 的 AdapterCheck 在 Phase 2 事务中调用 `recordSubscriptionUsageInTx`，与执行路径同口径。证据：`TestVerifierAdapterCheckChargesSubscriptionQuota`（`max_calls_per_day=1` 时第二次验收返回 `ErrQuotaExhausted`，`calls_today=1`）。
2. **M2 槽位等待不占数据库连接**：`adapterSlotLimits` 用短事务读取并发参数，`beginExecution` 与 `VerifyTask` 在事务外获取 Adapter 槽位，并在主事务内校验参数未被并发修改。证据：`TestQueuedAdapterSlotDoesNotBlockDatabase`（排队等待期间 `SELECT 1` 在 1 秒内返回）。
3. **M3 重试豁免证据与次数限制**：`DeferTaskOnQuota` 要求同任务存在 `ExecutionQuotaExhausted` 且错误类别匹配的终态执行记录，并用治理事件按 `attempt_no` 限制每次 attempt 最多豁免一次；`RetryAfter` 限制在 24 小时内。证据：`TestQuotaDeferralRequiresEvidenceAndSingleUsePerAttempt`。
4. **M4 Web 工作台**：Task 类型与响应校验新增 `quota_deferred`/`deferred_until`，任务干预区新增“按配额退回就绪”按钮；证据：`tests/command-center.test.mjs` 的 defer 命令测试与 `tsc --noEmit`。
5. **Minor**：脱敏消息不再占用轮次额度；跨 UTC 日界按准入日结算；CLI 契约支持显式 `Program` 并校验其属于程序白名单；CLI 信封多行扫描跳过非法前缀行；OTLP 转发器按 trace 游标增量导出且空 token 不发送 Authorization 头。

## 3.15 阶段 5 面板无障碍增量（2026-12-02）

- 注意力、回放、可观测性与设备投递面板使用语义化标题及一致的子标题层级，装饰图标从辅助技术朗读中隐藏；注意力和设备加载过程增加 `role="status"` / `aria-live="polite"` 反馈。设备面板在初次加载及失败时不再将空数组误呈现为已确认无设备。
- 证据：`web/tests/command-center-a11y.test.mjs` 的 `Phase 5 panels expose semantic headings, decorative icons, and announced loading states`（先红后绿）；`npm run test:command-center` 60/60 PASS，`npm run typecheck`、`npm run lint` 与 `npm run build` 退出码 0（Vite 20.78s）。
- 本轮仅改变 UI 展示与源码契约，不修改权限、API、状态机、数据库或回放语义。源代码级回归不等于真实屏幕阅读器、浏览器渲染或真机验收；门禁 #2 保持开放。

## 3.16 阶段 5 浏览器视口验收工具（2026-12-02）

- 开发专用响应式预览已补齐合成 viewer 身份、注意力、设备指针、分游标回放、OTLP 指标/追踪及事实模型；所有数据仍为本地合成，只允许同源 GET，不连接真实后端。
- `TestCommandCenterResponsivePanelsInBrowser` 位于独立 `internal/commandcenter/browsertest` 集成包，使用已有 chromedp 依赖构建临时 fixture、启动回环 HTTP 服务及临时浏览器配置，断言 390/768/1280 CSS 像素下的布局、控件尺寸、键盘导航和四面板有数据渲染。该测试不带 `skipCi` 时才运行。
- 已实际复跑：前端 62/62 PASS（含本轮 `responsive fixture serves populated Phase 5 records through the real client and stays read-only` 与工作树同期新增的 Agent Runtime 客户端契约），`npm run typecheck` PASS。Chromium 集成测试在导航处超时/取消，临时构建、HTTP 预检及浏览器会话初始化成功，但直接 CDP 导航仍超时；现有独立最小渲染测试 `TestChromedpRendersLocalPage` 也超时。不计为浏览器验收通过，详见 `docs/testing.md` §3.8。真实设备及屏幕阅读器均未验证。

## 3.17 FR-010 同一 Agent 身份跨运行时绑定与切换（2026-12-02，schema v26）

- 存储与领域模型：`internal/commandcenter/schema.go` 与 `store.go` 升级至 schema v26（`cc_agent_runtime`，关联 `cc_agent_identity` 与 `cc_workspace`）；`agent_runtime.go` 实现 `AgentRuntime`、`BindAgentRuntime`、`SwitchAgentRuntime` 与 `requireAgentRuntimeMutable`，校验允许列表、工作区适配器、乐观并发 `version` 与 `operation_id` 幂等，并在存在同身份 `ExecutionRunning`（`ErrConflict`）或认领任务处于 `Handoff`（`ErrDenied`）时拒绝绑定或切换。
- 执行校验与向后兼容：`governance.go` 的 `Agents` 查询左连接 `cc_agent_runtime` 投影运行时字段；`runtime_store.go` 的 `beginExecution` 调用 `checkAgentExecutionRuntimeInTx`，已绑定的身份仅允许在当前 `active_adapter_id`（且位于 `allowed_adapters` 内）执行，越界返回 `ErrDenied`；未绑定的历史/测试夹具身份保持兼容。
- HTTP 与前端契约：`http.go` 新增 `GET/POST /v1/workspaces/{workspace}/agents/{agent}/runtime` 与 `POST /v1/workspaces/{workspace}/agents/{agent}/runtime/switch`；`host.go` 将两条代理运行时路由纳入 `HostRoutes()`，同时保持 `/adapters` 路由排除在 `HostRoutes()` 之外（由 `TestHostRoutesExcludeExecutionPlane` 保护）。`web/src/lib/command-center.ts`、`web/src/backend/CommandCenterBackend.ts` 与 `web/src/pages/CommandCenterPage.tsx` 提供 fail-closed 校验与工作台切换控件 `AgentRuntimeSwitch`。
- 证据：见 `docs/testing.md` §3.9（全仓 Go CI 门禁、`web` 62/62 + `typecheck` + `lint` + 生产构建、TypeScript SDK 22/22、Python SDK 31/31）。真实 SSH/CLI 宿主机、真实浏览器渲染矩阵及 Windows `-race` 仍未验证。

## 3.18 TypeScript SDK 本地 npm 打包验收（2026-12-02）

- `sdk/typescript/package.json` 的公开入口从源码 TS 切换为 `dist/index.js` / `dist/index.d.ts`；`tsconfig.build.json` 输出编译 JS 与声明，`prepack` 自动编译并复制仓库 `LICENSE`、`NOTICE`，包文件白名单只容许上述四项与 README/manifest。仍为 ESM、零运行时依赖、`private: true`，未发布任何 registry。
- `sdk/typescript/tests/package.test.mjs` 的 `npm tarball installs offline and supports native ESM and TypeScript consumers` 首次运行因旧包只有源码和测试文件而失败，修复后实际 `npm pack`、离线安装、普通 Node ESM 导入、合成只读 API 调用、版本匹配、许可证字节一致性及独立 NodeNext TS 消费编译全部通过。SDK 原有 22/22 单测与 `typecheck` 也通过（见 `docs/testing.md` §3.10）。
- `.github/workflows/sdk-conformance.yml` 已配置该打包验收步骤；真实 Actions 未触发，本轮不验证 Python wheel、外部 Go 模块消费或实际 npm/PyPI 发布，门禁 #6 仍开放。

## 3.19 Python SDK Wheel 本地安装验收（2026-12-02）

- `sdk/python/pyproject.toml` 增加 README 与明确许可证文件清单，目录内随包携带仓库 `LICENSE` / `NOTICE` 的完整副本，零运行时依赖及 Python >=3.9 约束保持不变。未升级声明的 setuptools 最低版本；CI 固定现有已测试的 setuptools 83.0.0 构建工具。
- `sdk/python/tests/package_test.py` 的 `test_wheel_installs_offline_in_isolated_consumer` 首次因旧 Wheel 缺少 README 元数据失败，修复后实际构建 `py3-none-any` Wheel，核验包内容、README、版本/依赖元数据、许可证及 NOTICE 与根文件一致，在全新临时 venv 离线安装并以 `-I` 导入已安装 SDK，合成只读 API 调用通过（26.797s）。原有 Python SDK 31/31 单测通过，见 `docs/testing.md` §3.11。
- `.github/workflows/sdk-conformance.yml` 已配置构建验收，未触发真实 Actions、未上传 npm/PyPI、未验证外部 Go 模块安装；门禁 #6 仍开放。

## 3.20 Go Adapter SDK 独立模块消费验收（2026-12-02）

- `sdk/adapter/testdata/external-consumer` 是独立 Go module，使用公开的 `adapter.Config`、`Handler`、`ExecutorFunc`、`ProtocolVersion`，只使用合成配置创建 Handler 并退出，不监听、不调用 executor、不启动运行时。
- `sdk/adapter/consumer_test.go` 的 `TestExternalGoAdapterConsumerBuildsOffline` 复制夹具至临时目录，使用本地 `replace` 指向当前 checkout，禁用 Go workspace、模块下载/直接 VCS 查找并使用空模块缓存，`-mod=readonly` 验证模块解析和仅标准库的依赖图，实际构建并启动消费程序。专项 PASS（13.64s）；Adapter 8/8 全部 PASS（7.095s 包耗时），详见 `docs/testing.md` §3.12。
- `.github/workflows/sdk-conformance.yml` 已配置 Go Adapter 完整测试；npm、Python、Go 的本地分发/消费形态均有验收，但没有实际发布 Go module tag、上传 npm/PyPI 或跑目标分支 Actions。门禁 #6 仍开放。

## 3.21 浏览器发布门禁的独立 CI 与验收证据（2026-12-02）

- 新增 `.github/workflows/command-center-browser.yml`，独立于 `skipCi` 的常规 CI 子集；相关文件变更或手动触发时显式探测 Chromium、安装锁定前端依赖，执行 `TestCommandCenterResponsivePanelsInBrowser -count=1 -json` 并保留 JSONL 日志。
- `web/scripts/check-command-center-browser-evidence.mjs` 要求指定包、父测试与 390/768/1280 三个子测试均有完整 `run` / `pass` 事件，拒绝缺失、跳过、失败、重复、乱序、畸形或其他包的输出；CLI 失败退出非零。`web/tests/command-center-browser-evidence.test.mjs` 五项通过，已加入正常前端测试命令。
- 证据：前端 68/68 PASS（新增五项证据校验，以及同期工作树新增一项条件门客户端契约），TypeScript、ESLint 及工作流 YAML 解析通过。该工作流尚未在目标分支触发，真实 Chromium 渲染、真实设备及屏幕阅读器仍未验收；未修改治理、权限、运行时或 `skipCi` 行为。
- 2026-12-03 复验：当前前端 72/72 PASS、TypeScript 退出码 0；独立 Chromium 集成测试两次均在启动浏览器时 FAIL（合成 fixture 构建及 HTTP 预检已成功），没有三视口 DOM 证据；另一次回环预览连接超时，未获得人工渲染证据。详见 `docs/testing.md` §3.8。发布门禁 #2 仍开放，未新增 FR 完成项。

## 3.22 FR-020 任务图条件门与发布前统一回归（2026-12-02，schema v27）

- 存储与领域模型：`internal/commandcenter/schema.go` 与 `store.go` 升级至 schema v27（`cc_dependency.condition`，默认 `on_completed`，`migrate()` 对最小夹具库做 `tableExists("cc_dependency")` 保护）；新增 `dependency_gates.go`，支持 `on_completed`、`on_failed_terminal`、`on_cancelled`、`on_any_terminal` 四类终态条件门，并通过 `NewTask.DependencyGates` 与 `Dependency.Condition` 保持向后兼容。
- 确定性求值与死分支清理：`CreateTask` 在写入前校验条件枚举、去重、全图 DAG 环检测并拦截已不可满足的死分支（`ErrConflict`，不预留预算）；任务进入终态（`completed`/`failed_terminal`/`cancelled`）时，`resolveDependents` 在同一事务内按队列迭代求值：条件全部满足则解锁 `ready`，任一条件永久不可满足则自动转 `cancelled`、释放预留预算并继续向下游级联传播（`rejected` 非终态，不触发自动取消）。
- 前端与回归证据：`web/src/lib/command-center.ts`、`CommandCenterBackend.ts` 与 `CommandCenterPage.tsx` 支持 `dependency_gates` 校验、任务图条件标签展示与建任务条件门选择。发布前统一回归证据见 `docs/testing.md` §3.14（全仓 Go CI 门禁退出码 0，`internal/commandcenter` 88.093s、`routers` 3.328s、`sdk/adapter` 5.455s；Web 68/68 PASS + 生产构建 38.29s；TypeScript SDK 22/22；Python SDK 31/31）。后续全局审查遗留项（含派生转移审计主体 M1、CI `-race` 超时 M2、测试墙钟抖动 M3 及 m1–m6）见 `CODE_REVIEW_Command_Center_2026-12-02-global.md`。

## 3.23 组织治理创新调研（2026-12-03，拟定方案）

对应 [创新与模块复用调研](docs/innovation-reuse-study.md)。本轮读取 `store.go`、`agent_runtime.go`、`dependency_gates.go`、`verifier.go`、`facts.go` 等本机源码与命名测试，确认当前 schema v27、现有身份绑定和条件门是可复用基础。并未修改代码或复跑测试，不新增“完成”状态或重新计算 32 条 FR 的完成情况。完整协作契约、跨 Harness 检查点迁移、协作文件/接口冲突诊断、能力画像、组织学习和组织模拟器仍属于方案研究；现有转派、审查失效或 Mock 基准不能作为它们的完成证明。新协议及优先级须按 AGENTS §5、§8 另行确认。

## 3.24 阶段 5 可观测性面板加载与失败反馈（2026-12-03）

- `web/src/pages/CommandCenterPage.tsx` 的 `ObservabilityPanel` 分离指标和追踪读取状态，分别处理 loading / success / error，任一请求未结束时保持全局重新加载禁用，追踪翻页只读取追踪。取消后的请求不更新展示状态。
- `ObservabilityResult` 将等待、告警、成功空集和成功非空集分开渲染；加载失败不再同时宣称没有数据。
- 证据：`web/tests/command-center-a11y.test.mjs` 的 `Observability results distinguish loading, failure, empty success, and populated success` 与 `Observability tracks independent requests and keeps reload pending until both settle`；前端 70/70 PASS、TypeScript、ESLint 和生产构建通过，见 `docs/testing.md` §3.15。
- 不新增 FR 完成项、不改变权限、治理、运行时或 API；真实渲染、屏幕阅读器及实体设备验收仍未完成，发布门禁 #2 保持开放。

## 3.25 阶段 5 回放面板查询结果归属与游标反馈（2026-12-03）

- `web/src/pages/CommandCenterPage.tsx` 的 `ReplayPanel` 使用查询标识绑定成功结果和失败反馈，防止修改范围、游标、分页或刷新时显示旧数据；无效游标不发请求且隐藏旧结果。输入声明安全整数上限、`aria-invalid` 与错误描述，初次加载即显示等待状态。
- 证据：`web/tests/command-center-a11y.test.mjs` 中 `Replay view only presents settled results belonging to the current query`、`Replay cursor feedback is associated with the input and invalid queries hide stale content`；前端 72/72 PASS、TypeScript、ESLint、生产构建通过（`docs/testing.md` §3.16）。
- 仅改变 Web 展示与输入反馈，服务端、回放 API 与零副作用约束不变。真实设备、渲染与辅助技术验收仍开放。

## 3.26 2026-12-03 全局代码审查修复第一批（M2、m4、m6 格式）

对应 `CODE_REVIEW_Command_Center_2026-12-02-global.md` 中不涉及 AGENTS §2/§5.3 语义变更的三项修复：

- **m4 接管锁在 `cancel_requested` 下拦截运行时切换**：`internal/commandcenter/agent_runtime.go` 的 `requireAgentRuntimeMutable` 由检查 `t.state='handoff'` 改为校验 `t.control_owner<>'' AND t.control_lease_id<>''`（与 `sessionControlHeld` 一致）。新增 `agent_runtime_test.go: TestAgentRuntimeSwitchBlockedDuringCancelRequestedHandoff`（先复现失败，修复后通过），验证 `TakeControl → RequestCancel` 后切换/重绑运行时返回 `ErrDenied`，`ReleaseControl` 后恢复可切换。
- **M2 CI `-race` 超时防护**：`.github/workflows/build.yml` 第 45 行改为 `go test -race -timeout 30m -count=1 ./internal/commandcenter`（本机 Windows `-race` 未跑，目标分支 CI 尚未触发）。
- **m6 `verifier.go` 格式对齐**：已执行 `gofmt -w`，`gofmt -l internal/commandcenter` 无输出。
- **验证**：`go vet ./internal/commandcenter ./controllers ./routers`、`go build ./internal/commandcenter ./controllers ./routers ./cmd/ccctl` 退出码 0；`TestAgentRuntime*` 5/5 PASS（6.714s）；`go test ./internal/commandcenter ./routers -tags skipCi -count=1 -vet=off -p 1` 全部 PASS（`internal/commandcenter` 105.119s、`routers` 9.883s）。`M1`、`M3`（待用户确认）与 `m1`、`m2`、`m3`、`m5`、`m6`（临时文件清理）仍保持待处理。

## 3.27 五项高优先级治理与模型补齐（2026-12-03，schema v28–v30）

按用户确认的 1–5 顺序完成以下五个小增量：

1. **FR-052 撤销授权后的在途终止**：`lifecycle.go` 抽取共享 `cancelWorkspaceExecutions`/`cancelExecutionTargets`，`DisableAgent` 与 `DisableAdapter` 在同一事务内置 `cancelled` 所有相关 `running` `cc_execution`、写入 `task.execution_cancel_requested` 并在提交后调用 `signalExecution` 终止进程（幂等重放不重复触发）。证据：`cancel_execution_test.go` 的 `TestDisableAgentStopsRunningExecution`、`TestDisableAdapterStopsRunningExecution`。
2. **M1 依赖派生操作的平台审计归属**：`types.go` 新增内部专用 `platformPrincipal`（`platform:state-machine`，外部 `authorize()` 不可冒充）；`dependency_gates.go` 的 `resolveDependents` 使用 `platform:state-machine` 执行下游预算释放、状态更新、写入 `FailureReason` 与发布 `task.cancelled`/`task.ready`。证据：`dependency_gates_test.go: TestDerivedDependencyTransitionsUsePlatformActor`。
3. **m1 历史依赖数据迁移对账（schema v28）**：`store.go` 在 `version < 28` 调用 `reconcileBlockedTasksInTx`，对 `active`/`paused` 项目中仍处于 `blocked` 的历史任务按固定点迭代重求值条件门、自动取消不可满足死分支并释放预留预算（归属 `platform:state-machine`），`archived`/`cancelled` 项目保持只读。证据：`dependency_gates_test.go: TestMigrationReconcilesHistoricalBlockedTasks`（全部 17 项迁移测试通过）。
4. **协作轮数硬限制与无限协作验收（schema v29）**：`cc_task` 新增 `max_rounds`（默认/上限 `100`，可通过 `NewTask.MaxRounds` 在 `1–100` 配置）；`messages.go` 抽出 `countActiveTaskMessagesInTx` 与 `subscription_quota.go` 共用，在 `SendMessage` 事务内强制拦截超限任务消息（含 Mock 无任务项目消息安全上限 `500`），已脱敏消息不占额度。证据：`fixtures_test.go: TestMockHarnessFailureFixtures/unbounded_coordination_requests` 与 `messages_test.go: TestTaskCollaborationRoundLimitBlocksInfiniteRequests`。
5. **FR-012 Agent 动态角色领域模型（schema v30）**：新增 `cc_role`、`cc_agent_role` 与 `agent_role.go`，实现工作区角色 CRUD、版本化动态绑定/解绑（复用 `requireAgentRuntimeMutable` 拦截运行中与人工接管/取消持锁期变更）、`Claim` 预算与输入契约校验、`beginExecution` 工具白名单校验、`SubmitResult` 输出契约校验、`Agents` 列表角色投影，以及 REST/`HostRoutes()` 四个端点。证据：`agent_role_test.go` 五项测试。

## 3.28 SDK 契约 CI 触发范围（2026-12-03）

- `.github/workflows/sdk-conformance.yml` 的 PR 触发不再按文件过滤；push 会覆盖原 SDK 路径、全部 Go 源码、模块依赖、发包许可证/NOTICE 和 workflow 自身。既有 job 与命令保持不变。
- 证据：`web/tests/command-center-browser-evidence.test.mjs` 新增 `SDK conformance runs for every PR and backend, dependency, or packaging changes on push`，实现前 FAIL、修复后 PASS；前端 73/73、YAML 配置解析通过（`docs/testing.md` §3.17）。
- CI 执行配置补强：SDK 增加手动触发及显式 job 超时、Go 版本对齐；Build 的常规 Go 测试增加无缓存、串行与显式超时参数，保留原 race 覆盖。证据：`CI test execution has explicit time limits and fresh serial Go coverage` 与专项文件共 7/7 PASS，另核验 11 项 YAML 配置契约（`docs/testing.md` §3.17）。
- 仅收口 CI 配置覆盖范围，无 API 或 FR 状态变化；M2 已配置扩展超时，M3 仍待确认，真实目标分支 CI 与发布门禁 #4 保持开放。

## 3.29 角色转派校验、审查 M3/m2/m5/m6 闭环与发布前复验（2026-12-03）

- **人工转派角色约束校验（FR-012 / FR-023）**：`retry.go` 的 `ReassignTask` 在验证目标活跃身份后调用 `checkAgentClaimRoleInTx`，阻止将超预算或违反目标角色输入契约的任务提前转派给受限 Agent。证据：`agent_role_test.go: TestReassignTaskEnforcesTargetAgentRoleConstraints`（先复现 FAIL、修复后 PASS）。
- **M3 确定性验证闭环**：`cli_adapter_test.go` 的 `TestSubscriptionPerTaskCallAndDurationQuotas` 使用测试注入的合成测量时长验证单任务双上限配额累计，本轮 `-count=5` 5/5 PASS（7.335s）。
- **m2 多面支持 `dependency_gates` 与 `max_rounds`**：MCP `task.create`（`mcp.go`）、A2A `POST /v1/a2a/tasks`（`a2a.go` / `client.go`）、TypeScript SDK（`sdk/typescript/src/index.ts` `DependencyGate`/`maxRounds` 客户端先验校验）与 Python SDK（`sdk/python/src/openagent_command_center/__init__.py` `dependency_gates`/`max_rounds` 先验校验）均已对齐实现。证据：`mcp_test.go: TestMCPTaskCreateDependencyGates`、`webhook_test.go: TestA2ACreateTaskDependencyGates`、TS SDK 23/23 PASS、Python SDK 32/32 PASS。
- **m5 Web 级联取消不可逆影响提示**：`web/src/lib/command-center.ts` 新增 `countCascadeCancelDependents`，仅对 `blocked` 下游且条件在取消后永久不可满足（`on_completed`/`on_failed_terminal`）的任务做去重 BFS 计数；`CommandCenterPage.tsx` 的 `TaskIntervention` 在“请求取消”/“强制取消”出现时按影响数展示中英文不可逆预警条。证据：`web/tests/command-center.test.mjs` 新增 `countCascadeCancelDependents counts only blocked downstream tasks whose gates become unsatisfiable`，前端 76/76 PASS。
- **m6 临时文件清理与 `.gitignore` 收口**：清理根目录历史 `.tmp-*` 临时文件（保留 `docs/testing.md` 引用 SHA-256 的 6 份证据日志），`.gitignore` 新增 `.tmp-*` 忽略规则；`gofmt -l internal/commandcenter` 无输出。`m3`（Web 仅切换运行时、绑定仍经 API，受 `TestHostRoutesExcludeExecutionPlane` 刻意隔离）按既有设计保持 API 闭环；提交阶段按 AGENTS §3 将上游文件修改单独拆分为 `[upstream-touch]` 提交。
- **发布前本地最终回归**：本机最终全仓回归与真实环境阻塞项见 `docs/testing.md` §3.19（Go CI 门禁 `26 ok / 0 SKIP / 0 FAIL`、Web `77/77 PASS` + 构建通过、TS SDK `23/23 PASS` + 打包验证通过、Python SDK `32/32 PASS`、`routers` 全包 `-race` PASS、新增并发/撤权路径定向 `-race` `3/3 PASS`；仍阻塞/未验收项为本机 Chromium 启动失败导致的 `browsertest`/`TestChromedpRendersLocalPage` FAIL、本机缺少 `setuptools.build_meta` 导致的 Python wheel 打包失败、Windows 全包 `commandcenter -race` TSan 地址映射错误，以及目标分支远程 CI 与真实 SSH/CLI/外部 OTLP 环境）。

## 3.30 创新复用增量 A：只读契约边界与证据映射诊断（2026-12-03）

- **获批范围与合规边界**：按 `docs/innovation-reuse-study.md` §3.4.1 与 §5 增量 A，以 **Apache-2.0 纯 Go 洁净逻辑复用**落地只读诊断层；未引入第三方依赖或 Python 运行时，未导入任何 Multica/CodexHost 源码，未修改数据库 schema（保持 v30）、未新增写面 API、未修改状态机或削弱九条不变量。
- **团队模板契约边界与只读图投影（`internal/teamtemplate`）**：
  - `internal/teamtemplate/teamtemplate.go` 与 `internal/teamtemplate/contracts.go` 扩展向后兼容的可选契约字段（`evidence_mode`、`produces`、`consumes` 三态边界区分“未声明 / 显式空数组 `[]` / 显式 `null`”、`acceptance_criteria`），新增 `DiagnoseContractBoundaries`（唯一生产者、传递上游、接口覆盖、fixture 不得要求 live 证据）、`DiagnoseReviewBoundaryConflicts`（结构化审查越界冲突码）、`DiagnoseAcceptance`（显式唯一 ID、非空期望及 `max(12, ceil(total*0.30))` 通用模板化期望检测）与 `ProjectGraph`（只读波次与传递上下游投影，遇环显式失败不回退到 0）。
  - 证据：`internal/teamtemplate/contracts_test.go`（`TestContractBoundariesValidTemplatePasses`、`TestConsumesBoundaryDistinguishesOmittedEmptyAndNull`、`TestContractBoundariesDetectsViolations`、`TestDiagnoseReviewBoundaryConflicts`、`TestDiagnoseAcceptanceEnforcesSpecificityAndUniqueIDs`、`TestProjectGraphWavesAndTransitiveClosures`），3 份既有 `templates/teams/*.json` 零修改兼容。
  - 兼容性补强：`Task.Consumes` 使用 Go 的 `omitzero` 保留未声明/空数组/null/具体声明的区别；`templates/team-schema.json` 补齐已实现的四个可选契约字段及嵌套定义，保持 `openagent.team/v1`。新增证据：`TestConsumesJSONPreservesDeclaration`、`TestPortableTeamTemplatesSurviveJSONRoundTrip`、`TestTeamSchemaMatchesContractJSONFields`（本机全模板包 16/16 PASS，3 份原有模板及合成契约往返；模板 CLI 3/3 ok）。第三方 JSON Schema 运行时、远程 CI 仍未复验。
- **任务证据映射与来源身份只读诊断（`internal/commandcenter`）**：
  - `internal/commandcenter/evidence_diagnostics.go` 新增 `StrictExitCode`（严格要求 JSON 整数，拒绝 `true`/`false`/字符串/浮点/`null`）、纯函数 `DiagnoseEvidenceBundle`（校验源码/产物版本身份、`openagent.review/v1` 协议与四项审查标志、业务验收项到成功命令下通过测试的映射）以及复用 `TaskFacts` 的只读方法 `(*Store).DiagnoseTaskEvidence`（区分 `ClaimsConsistent` 与 `ObjectiveReady`，强制要求 `ObjectiveEvidence` 具备摘要匹配的产物内容与通过的 `VerificationRecord`，并显式标记修订后过期 review；恒返回 `SideEffects: false` 与 `Authority: "diagnostic_only_non_authoritative"`，不改变任务状态或替代 `VerifierSpec`/`VerifyTask`/`Review`）。
  - 证据：`internal/commandcenter/evidence_diagnostics_test.go`（`TestStrictExitCodeRejectsBooleansStringsFloatsAndNull`、`TestDiagnoseEvidenceBundleValidatesSourceProtocolFlagsAndCoverage`、`TestDiagnoseTaskEvidenceIsReadOnlyAndRequiresObjectiveVerification`），回归结果见 `docs/testing.md` §3.20。

## 3.31 创新复用增量 C：独立只读 Git 文件范围与版本诊断（2026-12-03）

- **完成（独立源码/测试范围）**：新建 `internal/commandcenter/gitdiagnostics/diagnostics.go`，纯 Go、Apache-2.0、零新增外部依赖；`ParsePorcelainV1Z` 解析 Git 状态 NUL 记录、重命名/复制两端；`NormalizeRepositoryKey` 规范化显式命名空间、路径风格、已提供的绝对 common dir；`NormalizeObjectID` 校验完整 40/64 位非零十六进制形式（不验证对象存在/类型）。`CompareSnapshots` 报告同一提供的仓库身份下的版本 ID 对照、精确及组件级路径父子重叠、两侧未合并路径，明确不同仓库/对象格式的不可比性。拒绝未提供状态、畸形/超限输入，报告非权威且没有通过/合并安全标志。
- **证据**：`TestParsePorcelainV1ZPreservesRawPaths`、`TestParsePorcelainV1ZRejectsMalformedOrOversizedInput`、`TestRepositoryIdentityNormalizationKeepsNamespacesAndCase`、`TestRepositoryIdentityRejectsUnverifiedPathFallbacks`、`TestNormalizeObjectIDRequiresFullNonzeroHex`、`TestCompareSnapshotsDiagnosesOverlapsVersionsAndUnmergedPaths`、`TestCompareSnapshotsSeparatesUnknownAndDifferentVersions`、`TestCompareSnapshotsRejectsInvalidAndExcessiveOverlap` 共 8/8 PASS（6.018s）；Windows `-race` 通过（7.400s）。`TestCompareRealGitWorktreeFixtures` 真实临时 Git/关联 worktree 通过（2.01s，包 3.554s），诊断前后两份状态及 HEAD/common dir 一致。`go vet`、`go build` 退出码 0；另 3 项既有证据/DAG/回放专项 PASS（3.156s）。详见 `docs/testing.md` §3.21。
- **边界**：不改变 schema v30、状态机、任务图、权限、预算、回放和任何既有 API；仅比较已有输入，不采集真实工作区、执行 Git 命令、访问文件或持久化。真实 Git 仅在合成测试夹具执行。未来受控采集、Web/API 接入、当前版本/证据可信性校验、已提交 diff、跨 clone/主机身份映射、文件别名和内容/接口语义冲突仍未实现/未验证；没有新增 FR 完成项，没有关闭现有发布门禁或开始 B 的未定交接规则。

## 3.32 创新复用增量 C（Store 侧只读任务图与事实冲突诊断，2026-12-03）

- **获批范围与合规边界**：在 `internal/commandcenter/gitdiagnostics` 独立纯函数包之外，于 `internal/commandcenter/conflict_diagnostics.go` 以 **Apache-2.0 纯 Go 洁净逻辑**补齐与控制平面 `Store` 衔接的只读诊断面；不引入第三方依赖、不调用 `os/exec`、不导入 Orca/Multica/CodexHost 源码，不改数据库 schema（保持 v30）、不新增写面 API 或修改任务图/状态机。
- **核心能力（`internal/commandcenter/conflict_diagnostics.go`）**：
  - `ParsePorcelainV1Records` 保留原宽容解析辅助函数及其测试，但不作为完整性判断。`DiagnoseWorkspaceConflicts` 已直接复用 §3.31 的严格 `gitdiagnostics.ParsePorcelainV1Z`；缺失、截断、畸形或超限的状态产生 `conflict-invalid-git-status`，不继续使用部分状态记录，不标记 `Clean`。`porcelain_v1` 序列化区分未知（nil）与明确空观测。
  - `ReadGitCommonDir` 与 `RepoKeyCache`：取 `rev-parse --path-format=absolute --git-common-dir` 最后非空非 `-` 行并解析相对路径，区分本地与 WSL（`\\wsl.localhost\`/`\\wsl$\`）命名空间；`Verified` 标记代表已提供 common-dir 文本而非平台独立验证来源，路径回退标记 false；512 项有界并发安全 LRU 拒绝缓存未标记或已取消的查询。该项目层兼容身份处理尚不同于 §3.31 的严格显式命名空间入口，不保证宿主/clone/路径别名等价。
  - `IsFullGitObjectID` / `NormalizeFullGitObjectID`：复用 `gitdiagnostics.NormalizeObjectID`，严格限定完整 40 位 SHA-1 或 64 位 SHA-256 非零十六进制对象 ID，拒绝短哈希、分支名、引用后缀、空白和零哨兵；不验证对象存在或类型。
  - `DiagnoseWorkspaceConflicts` 与 `(*Store).DiagnoseProjectConflicts`：纯只读诊断跨活跃任务文件范围重叠（含重命名/复制原路径与目录前缀包含）、基线 Commit 漂移、跨仓库命名空间冲突、未声明文件修改/未跟踪文件/合并冲突标记、越界路径穿越，以及绑定过期 Commit 或过期产物版本的 review；复用 `TaskGraph`/`TaskFacts` 继承 Human 权限校验，恒返回 `SideEffects: false` 与 `Authority: "diagnostic_only_non_authoritative"`。`Clean` 仅表示给定输入未触发诊断规则，不是复审批准或合并安全；输入来源和采集范围仍待验证。
- **证据**：`internal/commandcenter/conflict_diagnostics_test.go`（`TestParsePorcelainV1RecordsHandlesRenamesCopiesUnmergedAndMalformed`、`TestReadGitCommonDirNamespacesAndUnverifiedFallback`、`TestIsFullGitObjectID`、`TestDiagnoseWorkspaceConflictsDetectsOverlapDriftDirtyTreeAndStaleReview`、`TestDiagnoseProjectConflictsIsReadOnlyAndDetectsLiveOverlapsAndStaleReviews`）。严格接线补验：新增 `TestDiagnoseWorkspaceConflictsRequiresCompleteStatusObservation`、`TestTaskWorkspaceSnapshotJSONDistinguishesMissingAndObservedEmpty`、`TestConflictDiagnosticRejectsZeroObjectID`，与既有 5 项合计 8/8 PASS（3.878s），项目包及独立包 `go vet` 退出 0；全包/race 早期证据不代替接线后验证。见 `docs/testing.md` §3.22。

## 3.33 增量 C：审查版本不可比诊断（2026-12-03，完成）

- `conflict_diagnostics.go` 在提供合法 `review_bound_commit` 但缺少/无效 `head_commit` 或二者对象格式（SHA-1 / SHA-256）不同的情况下新增 `conflict-review-commit-unverifiable`；报告不得为 `Clean`，也不得把不可比版本误标为已确认过期。可比较的不同 ID 仍产生原来的过期诊断。
- 新增命名测试 `TestDiagnoseWorkspaceConflictsReviewRequiresComparableHead`，覆盖未绑定审查、缺失/无效 HEAD、不同对象格式、同一 ID、可比不同 ID 六种输入；维持 `SideEffects: false`、非权威诊断，不修改 schema、真实 review、API、状态机或权限。
- 验收：此前非本次改动的两处未定义符号曾阻塞测试包构建；最新工作树已恢复构建，版本不可比诊断六个子用例全部 PASS，C 的项目侧 9/9 顶层测试（含 Store 只读集成）PASS（4.164s），独立 Git 诊断包 9/9 顶层测试（含真实临时 Git worktree 夹具）PASS（2.654s），均退出 0、无 SKIP。证据见 `docs/testing.md` §3.23；仅完成此专项，不新增 FR 完成项或关闭发布门禁。

## 3.34 创新复用增量 D 第一增量：客观证据能力统计（2026-12-03）

- **完成（Store 只读源码/专项范围）**：`internal/commandcenter/capability_stats.go` 的 `ProjectCapabilityStats` 使用 Human + project read 权限与同一只读查询事务，聚合终态/执行/历史成果版本/验收/人工审查记录，报告来源、样本数、缺失证据、统计口径 `openagent.capability-stats/v1` 和 DB schema 版本；建议均为 `RequiresHumanApproval`，没有写面、调度或权限变更。
- **严格证据分类**：`capability_evidence.go` 的 `capabilityObjectiveAccepted` 要求 Completed、当前成果版本与不可变原记录的哈希一致、内容摘要核验、该版最新有客观检查的通过验收及绑定的人工批准；纯 `evidence_terms`、历史同哈希不同版本、篡改或摘要自洽但不匹配原记录、最新失败、缺失审查均不计入客观覆盖。完成率与客观证据覆盖率分开；历史成果摘要与缺完整验收的 completed 数量分开。完成任务按当前原成果提交者归属，旧导入或未知提交者计入未归属样本；披露 `mock_fixture` / `legacy_import` 数量。当前角色/Adapter 不代表历史运行身份。
- **证据**：`TestCapability*` 8/8 PASS（11.584s），含既有 `TestCapabilityStatsRequiresHumanReadAndRejectsMockAndForeignWorkspace`、`TestCapabilityStatsExcludesUntrustedClaimsAndFlagsMissingEvidence`、`TestCapabilityStatsAggregatesObjectiveVerificationReworkAndTamperedBytes`；新增 `TestCapabilityAcceptanceEvidenceRequiresCurrentObjectiveFacts`（20 个子场景）、`TestCapabilityStatsDoesNotCreditClaimsOnlyVerification`、`TestCapabilityStatsRejectsDigestForDifferentArtifactHash`、`TestCapabilityStatsReadDoesNotMutateTaskBudgetOrEvents`、`TestCapabilityStatsReportsProvenanceAndUnattributedLegacyCompletion`。`go vet -tags skipCi ./internal/commandcenter` 退出 0；见 `docs/testing.md` §3.24。
- **复验**：同一源码快照 Windows 定向 `-race`（`TestCapability*`）通过（20.869s），既有三层事实、同哈希修订失效与零副作用回放命名测试 3/3 PASS（9.735s）。
- **未交付**：真实模型能力/尝试级历史角色及成本归因、规模与分页、Web/API/SDK 接入、生产样本与远程 CI。此项没有修改数据库 schema v30、任务状态机或验收门禁，不新增 FR 完成项，不关闭发布门禁，B 的交接规则仍需确认（第二增量合成对照 Benchmark 已见 §3.36）。

## 3.35 阶段 5 注意力面板查询归属及计数反馈（2026-12-03）

- `web/src/pages/CommandCenterPage.tsx` 的注意力面板按组织、项目和刷新版本绑定结果与错误；请求未完成或失败时不显示虚构的零计数，成功后才呈现真实全量计数。查询切换即隐藏旧结果与旧错误；保留现有请求取消守卫、加载宣告及只读分流行为。
- 新增 `web/tests/command-center-a11y.test.mjs` 中 `Attention counters reflect only successful results from the current query` 与 `Attention panel binds displayed data and errors to the current organization and project`，修复前均 FAIL，修复后 PASS。前端 79/79、类型检查、ESLint 和生产构建通过，证据见 `docs/testing.md` §3.25。
- 仅改 Web 展示和读取结果归属，不改变 API、任务状态、权限或操作控制；真实浏览器/设备验收仍为开放发布门禁。

## 3.36 增量 D 第二增量：契约/证据质量门合成对照 Benchmark（2026-12-03，`openagent.quality-gate/v2`）

- **范围与约束**：在 `benchmark/` 新增 `quality_bench.go`、`quality_observations.go`、`quality_bench_test.go` 与 `quality_observations_test.go`（`benchmark/main.go` 支持 `-suite quality-gate`，`benchmark/README.md` 同步说明，保持原 `-suite all` JSON/表格输出完全向后兼容）；零新增外部依赖、零 schema 变更、不调用真实模型/进程。
- **对照与观测完整性设计（`openagent.quality-gate/v2`）**：相同 `SampleSize`、确定性 `WorkloadDigest`（`workload=767921957a...`）、预算与 5 类工作负载分布下比较 `plain_orchestration` 与挂载 `teamtemplate.DiagnoseContractBoundaries`/`DiagnoseAcceptance` + `VerifierSpec`/`VerifyTask` + `Store.DiagnoseTaskEvidence` + `StrictExitCode` 的 `contract_evidence_gates`；通过 `qualityCoverage` 与 `ScenarioResults` 显式区分 `planned`/`attempted`/`state_observed`/`evaluated`、异常样本分类（`not_attempted` / `execution_error` / `state_observation_error` / `unexpected_state` / `inconsistent_outcome` / `expected_fixture_failure`）及 `MetricsComplete` 标志——仅当全量样本完整评测才计算比率，不完整时序列化为 JSON `null` / 终端 `n/a` 并退出非零。
- **实测对照结果（40 tasks, 4 workers, work-ms=0，见 `docs/testing.md` §3.26 / §3.28）**：
  - `plain_orchestration`：`eval=40/40`，错误验收率 `60.0%`（24/40）、失效证据检出率 `0.0%`（0/32）、返工 `8` 次、人工介入 `0` 次、重复业务副作用 `0`、消耗预算 `72`、失败样本 `8` 个。
  - `contract_evidence_gates`：`eval=40/40`，错误验收率 `0.0%`（0/40）、失效证据检出率 `100.0%`（32/32）、返工 `32` 次、人工介入 `32` 次、重复业务副作用 `0`、消耗预算 `120`、失败样本 `8` 个（如实披露不可恢复合约违规样本，并声明 `unmeasurable_metrics`: `model_reasoning_quality`、`live_provider_token_cost`、`real_os_sandbox_isolation`、`production_ssh_latency`）。
- **证据**：`benchmark` 6/6 PASS（`TestQualityGateBenchmarkComparison`、`TestQualityObservationAccountingIncomplete`、`TestQualityObservationAccountingRejectsUnexpectedAndMisboundOutcomes`、`TestQualityObservationAccountingComplete`、`TestQualityObservationWorkloadIdentity`、`TestQualityWorkersRetainFailureAndUnattemptedPlan`，`5.529s`；`-race` 6/6 PASS `14.886s`），全仓 Go CI 门禁、Web 81/81 及 TS/Python SDK 均通过（见 `docs/testing.md` §3.28）。真实模型评估、生产历史归因与远程 CI 仍待后续验收。

## 3.37 远程 CI checkout 与默认分支兼容性修复（2026-12-03）

- **远程失败定位**：目标仓库 `XuShan-Lyann/Agent-Organization-OS` 默认分支 `main`，所查提交 `4e104a28f38c…` 的 [SDK 契约运行](https://github.com/XuShan-Lyann/Agent-Organization-OS/actions/runs/47101334268) 与 [浏览器验收运行](https://github.com/XuShan-Lyann/Agent-Organization-OS/actions/runs/47101334270) 共四个 Job 均在 `actions/checkout@v4` 失败，未进入实际测试。日志显示普通 `git init` 后获取 64 个十六进制字符的提交 ID 失败（`couldn't find remote ref`）；该现象与旧 checkout 的 SHA-256 兼容问题一致，未单独取得远程对象格式元数据。远程 Build 的 push 分支仍只有 `master`，未覆盖该次 `main` 提交。
- **本地修复**：`build.yml`、`sdk-conformance.yml`、`command-center-browser.yml`、`dependency-audit.yml` 的十个普通验证 Job 统一固定到 `actions/checkout` [v7.0.1](https://github.com/actions/checkout/releases/tag/v7.0.1)（完整提交 `3d3c42e5aac5ba805825da76410c181273ba90b1`，包含 [v6.0.3](https://github.com/actions/checkout/releases/tag/v6.0.3) 引入的 SHA-256 仓库初始化兼容性修复）。Build 和依赖审计的 push 分支同时覆盖 `master`、`main`；保留既有路径过滤、PR/tag 触发、测试命令、超时、权限与上游专属发布 Job，未扩大 Fork 发布权限。
- **证据**：`web/tests/command-center-browser-evidence.test.mjs` 新增两个命名配置回归，修复前均 FAIL，修复后全量 `npm run test:command-center` **81/81 PASS**，无 SKIP；四份 YAML 解析后与 HEAD 做结构比较，仅 checkout 引用与预期 push 分支字段变化。详见 `docs/testing.md` §3.27。
- **门禁状态**：仅完成本地 CI 配置修复，尚未同步至目标分支或重新执行远程 CI；Linux `-race`、Python wheel 与实际 Chromium 矩阵仍待目标分支运行证明。本次不修改 schema v30、业务状态机、权限判定或创新增量范围，不新增 FR 完成项。

## 3.38 增量 D：合成对照实验的覆盖对账与可重复性补强（2026-12-03）

- **完成（离线 Benchmark 范围）**：新增 `benchmark/quality_observations.go`，`quality-gate` 报告使用独立 `openagent.quality-gate/v2` 和固定计划摘要；区分计划/尝试/状态读取/已评估样本，按 5 类场景对账，`failed_samples[].kind` 区分预期夹具终止、worker 失败、未尝试、状态读取失败、非预期终态及不一致结果。保留部分重复副作用计数；完整性不足时 `metrics_complete=false`、两项比率为 `null` / `n/a` 且 `correct=false`。不将预期 `failed_terminal` 计作实验执行错误，不改变原吞吐套件或业务状态机。
- **实际重复运行**：两次 `-suite quality-gate -tasks 40 -workers 4 -work-ms 0 -json` 退出 0，固定计划摘要 `767921957aaeadacd296d903931097c32c0bd282d097879b5b6435d90c65e7f1`，两个 arm 每次均计划/尝试/观察/评估 40，32 completed、8 预期夹具失败，执行/读取错误、未尝试与不一致均为 0；每场景 8 个。两次逐场景和确定性计数一致，保留 §3.36 的错误验收 24→0、检出 0/32→32/32、返工 8→32、额外人工介入 0→32、预算 72→120、重复副作用 0→0。未比较时延相等，也未测真实人工工时。
- **证据**：`TestQualityGateBenchmarkComparison`、`TestQualityObservationAccountingIncomplete`、`TestQualityObservationAccountingRejectsUnexpectedAndMisboundOutcomes`、`TestQualityObservationAccountingComplete`、`TestQualityObservationWorkloadIdentity`、`TestQualityWorkersRetainFailureAndUnattemptedPlan` 6/6 PASS（6.190s）；`go test -race ./benchmark -count=1` PASS（12.918s）；`go vet ./benchmark` 退出码 0；原 `-suite all -tasks 8 -workers 2 -work-ms 0` 的 sequential/parallel/dag 各 `correct=true`。见 `docs/testing.md` §3.28。
- **边界**：只是合成样本的诊断覆盖及统计口径，不是实际运行能力/成本排名；未新增依赖、数据库 schema、权限、运行时或写面，未新增 FR 完成项，未复跑全仓/远程 CI 或生产环境。B 的未定规则及发布门禁仍开放。

## 3.39 Python SDK 最低版本与跨解释器 Wheel 验收（2026-12-03）

- **发布门禁补强**：`sdk/python/pyproject.toml` 仍声明 Python `>=3.9`、零运行时依赖。现有 CI 只覆盖 3.12，而 setuptools 83.0.0 要求 Python >=3.10。`sdk-conformance.yml` 的 Python Job 改为 `ubuntu-24.04`（官方 `actions/python-versions` 清单存在 3.9.25 x64 构建），先运行 3.9.25 单测，再运行原有 3.12 单测、使用原固定构建后端生成 Wheel；通过 setup-python 的 `python-path` 输出追加 3.9 独立消费者。不降级构建工具、改变包最低版本或削弱原测试门禁。
- **实现**：`sdk/python/tests/package_test.py` 继续构建一次真实 `py3-none-any` Wheel、核验元数据及许可证，通过 `CC_SDK_CONSUMER_PYTHON` / `CC_SDK_CONSUMER_VERSION` 追加独立解释器的临时 venv；默认构建解释器的安装验收仍必做。缺失、空值、相对路径、不合法版本配置会显式失败，消费者在隔离导入 SDK 前校验实际 Python 版本。
- **证据**：新增 `test_package_configuration.py` 四项具名回归与 Web 的 `Python SDK CI verifies the minimum runtime using the modern-built wheel`。修复前新测试失败；修复后本机 Python 3.14.7 与 3.12.10 的 SDK 单测均 **36/36 PASS**，同一个由 3.14.7/setuptools 83.0.0 构建的 Wheel 在 3.14 与 3.12 两个新 venv 离线安装、导入和合成只读调用均通过（155.725s）；Web **82/82 PASS**，SDK YAML 校验通过。见 `docs/testing.md` §3.29。
- **未验证**：本机没有可用的 3.9 解释器，不将配置与 3.12/3.14 的实测视为 3.9 已验证；3.12 构建、3.9 消费的完整远程 Job 和实际 PyPI 发布仍待验收。未修改产品 SDK 行为、平台治理、schema 或权限，无新增 FR 完成项。

## 3.40 Linux `-race` 发布门禁：具名证据对账与跨平台配额测试（2026-12-04）

- **门禁实现**：`.github/workflows/build.yml` 的 Linux `go-tests` Job 保留全包 `go test -race -timeout 30m -count=1`，追加 `-json`，由 `set -euo pipefail` 保留 Go/写入失败退出语义，使用 `tools/ccrace-evidence` 只读校验日志，并在普通失败时也上传 `command-center-race-evidence`。原 60 分钟 Job 上限、测试范围、checkout 和发布条件不改变。
- **证据边界**：至少 28 个具名 PASS（九条不变量代表用例、并发/配额声明回归、MockHarness 父测试与全部 10 个子场景）；所有观察到的测试均须有完整的 run 和终态。必验用例缺失、重复/乱序结果、未结束、失败、异常跳过、错误包名及截断日志均拒绝。唯一既有 Windows-only 内存实际限制测试仅在附明确平台原因时允许 SKIP，并单独列出；对应非 Windows 声明拒绝测试仍必须通过。日志检查不声称证明 OS 或 `-race` 插桩，CI 命令与 runner 提供该运行条件。
- **跨平台测试修正**：`TestLocalAdapterQuotaDeclarations` 原来在 Linux 的第一个 CPU 0 用例也携带 64 MiB Windows 专用内存上限，而 `runtime_types.go` 明确拒绝非 Windows 的非零内存/CPU 声明。现保留 Windows 组合上限、边界和实际受限进程断言；非 Windows 分离 CPU 验证，要求合法非零 CPU 返回 `ErrUnsupported`、非法 CPU 返回 `ErrInvalid`、明确无上限的声明及执行通过。不新增 SKIP，不修改产品运行时、权限、schema 或任何不变量。
- **证据**：`tools/ccrace-evidence` 6 个具名顶层测试（含 28 个缺失场景子测试）通过；Windows 非 race 全包两遍通过，最终实际 JSONL `required_passed=28`、`passed=402`、`skipped=[]`（111.070s，解析退出 0）；`go vet` 退出 0，Web **83/83 PASS**（含 `Linux race CI requires complete named test evidence and keeps the JSON log on failure`）。详见 `docs/testing.md` §3.31。仅门禁代码/测试配置收口；目标分支 Linux `-race`、Python wheel/浏览器矩阵及真实环境验收仍开放，无新增 FR 完成项。

## 3.41 TypeScript/Python SDK 真实 HTTP 回环验收门禁（2026-12-04）

- **本地与 CI 接线完成**：`sdk/conformance/runner` 复用现有 `sdk/conformance/fixtures.json`、`sdk/typescript/tests/live.mjs`、`sdk/python/tests/live.py` 八项场景，通过临时 SQLite Store 和 loopback-only `NewMCPHandler` / `NewA2AHandler` 实际 HTTP 请求执行。仅签发合成 `read` / `task.create` / `message.send` Token，子进程采用环境变量白名单，不继承原 CC/供应商凭证、代理或语言注入配置；90s 整体超时，成功后撤销 Token、验证拒绝并清理临时库。`.github/workflows/sdk-conformance.yml` 的原 `go-contract` Job 保留 Go build、Go adapter 验收和 40 分钟时限，新增 Node 22 / Python 3.12 与具名回环门禁，无第三方新依赖。
- **验收条件**：每语言必须具备同一 run id 的八项完整 PASS，工作区、协议、工具清单计数、任务 id/state/version、持久化消息 id、成果计数、MCP/A2A 回放窗口结果一致；直接从 Store 核对一个 ready 任务/版本 1、一条消息、首轮仅新增 `task.created` / `message.sent` 两条项目事件、第二轮完整项目事件流不变。不接受外部 host/Token 配置；错误、跳过、缺运行时或结果不完整均不可作为通过。回环验证仅含现有八场景，不扩展生产 API 或权限。
- **证据**：`TestClientReportsRequireEightNamedPassesAndAgree`、`TestClientReportRejectsMissingRepeatedMisboundOrFailedScenarios`、`TestClientReportRejectsInvalidTaskAndReplayDetails`、`TestClientReportsRejectDifferentPersistedMessageOrProtocolResult`、`TestDomainEventDeltaRequiresOnlyTheExpectedTwoWrites`、`TestFixtureEnvironmentDoesNotInheritCredentialsOrExternalEndpoint`、`TestDiagnosticRedactsFixtureCredentialBeforeTruncation` 7/7 PASS；最终两次独立真实 HTTP 对接均为 TS 8/8 + Python 8/8、task=1/message=1/version=1/project events=3/idempotent=true。缺解释器实跑退出 1，临时库目录无残留。Web 84/84、TS 23/23 + typecheck、Python 36/36、Go vet/YAML 校验通过（见 `docs/testing.md` §3.32）。
- **边界**：本机 Windows、Node 24.20.0、Python 3.12.10；不替代已单独配置的 SDK 安装包验收或真实 Beego 宿主/远端 CI。2026-12-04 只读查看目标 `main` 仍为 `4e104a28f38c…`，两次旧 workflow failure，当前工作区未同步；Linux/Node 22 目标 runner、Chromium、包正式发布及真实外部环境依旧开放。无生产源码/schema/权限和新 FR 状态变更。

## 3.42 增量 B：可移植恢复证据只读诊断（2026-12-05）

- **设计门控已确认**：按 `AGENTS.md` §8 由用户确认三项决策——预算耗尽沿用现有 `deferred_until`/`failed_retryable` 机制，不新增状态或 schema；断点只保存客观证据引用（artifact version/hash、验收与审查身份、审计事件 ID），不保存对话上下文或文件快照；跨 Harness 沿用 `TakeControl`/`ReleaseControl` 人工单写者租约，不自动继承执行租约。涉及 §2 不变量的写面仍未获准。
- **只读实现**：新增 `internal/commandcenter/recovery_evidence.go`，纯函数 `DiagnoseRecoveryEvidence` 比较 before/after 两个证据点，只接受稳定的客观引用，拒绝上下文/文件快照/自述混入客观层、成果身份变化、未验证成果、过期审查、缺失验收、控制租约换主、配额状态变化与任务版本回退。`Store.TaskRecoveryEvidence` 以 Human 读权限从 `GetTask` + `TaskFacts` 构造快照，审计引用仅取持久化事件 ID，不含租约 token、上下文、文件字节或 Agent 自述。
- **非权威边界**：报告 `authority=diagnostic_only_non_authoritative`、`side_effects=false`；不调用 Adapter、不改状态/预算/租约/提示词，不替代 `VerifierSpec`/`VerifyTask`，不将诊断结果当作批准或恢复执行。
- **证据**：`TestDiagnoseRecoveryEvidenceAcceptsStableObjectiveReferences`、`TestDiagnoseRecoveryEvidenceRejectsChangedOrUnverifiedArtifact`、`TestDiagnoseRecoveryEvidenceRejectsStaleReviewAndMissingVerification`、`TestDiagnoseRecoveryEvidenceRejectsContextFileSnapshotsAndAgentClaims`、`TestDiagnoseRecoveryEvidenceEnforcesSingleWriterAndBudgetState`、`TestTaskRecoveryEvidenceIsReadOnlyAndObjectiveOnly`、`TestDiagnoseRecoveryEvidenceRejectsUnknownTaskState`、`TestDiagnoseRecoveryEvidenceRequiresAuditReferenceOnInterruption`、`TestTaskRecoveryEvidenceAuditRefsAreSortedAndDeduplicated` 9/9 PASS（3.463s）；`go vet ./internal/commandcenter` 退出 0；`go build ./...` 退出 0；全仓 `go test -vet=off ./... -tags skipCi -count=1 -p 1` 退出 0（`internal/commandcenter` 134.156s）。见 `docs/testing.md` §3.33。
- **未验证/不做**：未接入真实跨 Harness 运行时、MockHarness 中断注入或 API/写面；未验证真实历史证据的可移植性；不新增 schema、依赖、FR 完成项或权限。目标分支远程 CI 与实际浏览器/设备验收仍开放。

## 3.43 目标分支 Go-Linter 格式门禁修复（2026-12-04）

- **远程失败定位**：目标 `main` 提交 `67587a5524…` 的 Build 运行中，Windows smoke、Running Go tests、Front-end、Back-end 均 success，仅 Go-Linter failure。Check run annotations 列出 10 条 `File is not properly formatted (gofumpt)`；在 Linux（LF）检出上用 CI 同版本 golangci-lint v2.11.4 加 `--max-same-issues=0` 全量复跑得到 **13 个文件**，annotation 不是全集，另 3 个为 `internal/commandcenter/subscriptions.go`、`internal/commandcenter/types.go`、`routers/commandcenter_app_test.go`。另一条 annotation 为 `actions/setup-go@v4` 的 Node.js 20 弃用告警，不是失败原因。
- **修复**：分两批提交，`6a726e8a` 修 10 个文件，`b88b934a` 补 3 个文件；合并 diff 为 13 files changed, 48 insertions(+), 27 deletions(-)。改动仅为格式：八进制字面量 `0700`/`0600` → `0o700`/`0o600`、相邻 const/var 声明分组、长复合字面量按元素逐行、`var status = 500` → `status := 500`。在同一 Linux 检出上以 `golangci-lint run --config .golangci.yml --max-same-issues=0 --timeout 5m ./...` 复跑为 **0 issues**。无语义、schema、权限或依赖变化。
- **证据**：`go build ./...` 退出 0；`go test ./internal/commandcenter/... -count=1 -vet=off -tags skipCi` PASS（162.497s）。见 `docs/testing.md` §3.34。
- **远程复跑（已确认）**：`b88b934a` 推送后 Build `47291310649` **success**，Running Go tests（Linux `-race`）、Windows smoke、Back-end、Front-end、Go-Linter 五个 Job 全部 success；`dependency-audit` `47291310691` success；`sdk-conformance` `47291310698` success。这是目标 `main` 上 Build 首次全绿。Command Center browser acceptance 因路径过滤未在该 SHA 触发，其最近一次 `47283958098`（`92771bb5`）为 success。
- **未验证**：真实 Chromium 三视口验收未在 `b88b934a` 上重跑（路径未触发；最近通过记录不在同一 SHA）；真实目标 SSH/设备联调仍未完成。

## 3.44 同一发布候选提交的 CI 触发收口（2026-12-04）

- **问题**：§3.43 记录的 Build/SDK 绿灯与 Chromium 绿灯来自不同提交。`command-center-browser.yml` 原有路径过滤不覆盖普通 Go 源码；SDK push 过滤也不覆盖仅 Web/文档改动。独立 Job 通过不等于同一候选提交的完整发布证据。
- **实现**：SDK 和浏览器工作流均保留 `workflow_dispatch`，将 `push`、`pull_request` 改为不带路径或分支过滤的事件；覆盖目标 `main`/`master`、发布 tag 和此前的 feature branch，保留相同提交的默认 checkout。Build 的目标分支/tag 触发、依赖审计的触发、发布 Job 限制、权限、超时及所有真实测试命令不变。
- **证据**：`sdk-conformance.yml validates every candidate push and PR without path filters`、`command-center-browser.yml validates every candidate push and PR without path filters` 在修改工作流前各自 FAIL，修改后通过；`browser acceptance renders all viewports and verifies their retained evidence without conditional skips` 锁定真实浏览器命令、三视口校验和失败日志保留；checkout 回归同时禁止改取其他 ref。专项 14/14 PASS，全前端 86/86 PASS（0 FAIL、0 SKIP），TypeScript typecheck、ESLint 均退出 0，YAML 结构化解析验证两工作流的三个无过滤事件及原 Build 触发。见 `docs/testing.md` §3.35。
- **未验证/范围**：本轮仅改 CI 配置、回归和文档，不改变业务代码、schema、权限或任一治理不变量；未重新执行 Linux `-race`/SDK/真实 Chromium 或远程 GitHub Actions。新的触发配置仍待推送后的同 SHA 远程复验；真实设备、屏幕阅读器、OS/CLI 隔离及外部联调门禁不变。没有新增已完成 FR。

## 3.45 增量 B MockHarness 恢复闭环与 A/B/C/D 只读诊断 API / Web 接入（2026-12-04）

- **增量 B MockHarness 中断注入与跨运行时恢复 E2E 闭环**：在 `internal/commandcenter/recovery_evidence_test.go` 新增 `TestMockHarnessCrossHarnessRecoveryPreservesPortableObjectiveReferences` 与 `TestMockHarnessQuotaDeferralAndCancellationRecoveryBoundaries`。真实走通 `BindAgentRuntime` → `Execute` → `AttachArtifactContent` → `VerifyTask` → `Review` → `SwitchAgentRuntime` 跨适配器切换时可移植客观引用保持（`Passed=true, Comparable=true, ObjectiveReady=true`）、`TakeControl` 人工单写者租约持锁期间拦截运行时切换及释放恢复、返工后 `v2` 成果变更触发 `recovery-artifact-changed`/`recovery-no-objective-verification`/`recovery-stale-review` 漂移诊断，以及 `cli-quota` 触发 `DeferTaskOnQuota` 后经 `SwitchAgentRuntime` 重认领与 `AcknowledgeCancellation(acknowledged=false)`（`cancellation_unknown`）保留单写者与审计引用的完整链路。
- **A/B/C/D 只读 HTTP 与 `HostRoutes()` 接入（零写面、零 schema 变更）**：
  - `internal/commandcenter/http.go` 与 `internal/commandcenter/host.go` 新增五个仅面向已认证 `Human` 的只读路由并加入 `HostRoutes()` 合法人类操作面（继续保持 `/adapters` 与执行面排除，由 `TestHostRoutesExcludeExecutionPlane` 守卫）：
    - `GET /v1/projects/{project}/capability-stats`（`Store.ProjectCapabilityStats`，增量 D）
    - `GET /v1/projects/{project}/tasks/{task}/recovery-evidence`（`Store.TaskRecoveryEvidence`，增量 B）
    - `POST /v1/projects/{project}/tasks/{task}/recovery-evidence/compare`（`RecoveryCompareRequest` + `DiagnoseRecoveryEvidence`，支持比对传入 `before` 与实时客观证据或显式 `after`，含空载荷 400 fail-closed，增量 B）
    - `POST /v1/projects/{project}/tasks/{task}/diagnostics/evidence`（`Store.DiagnoseTaskEvidence`，增量 A）
    - `POST /v1/projects/{project}/diagnostics/conflicts`（`Store.DiagnoseProjectConflicts`，增量 C）
  - 所有诊断报告均保持 `side_effects: false` 与 `authority: "diagnostic_only_non_authoritative"`，不写数据库事件、不扣预算、不改变任务状态/租约/角色。`diagnostics_http_test.go`（`TestDiagnosticsAndCapabilityHTTPRoutesAndHostAllowlist`）验证 Viewer/Reviewer 读取、Mock/跨租户/越界 JSON 拒绝（403/400/404）及零数据库副作用。
- **Web 只读客户端与工作台展示**：`web/src/lib/command-center.ts`、`web/src/backend/CommandCenterBackend.ts` 新增五个 fail-closed 只读方法（校验 `side_effects === false`、`authority === "diagnostic_only_non_authoritative"`、`untrusted_claims_excluded === true`，并显式拒绝 `recovery-evidence` 返回中混入 `context_text`/`file_snapshot`/`agent_claim_in_objective`/`execution_lease_id` 且不发送 `Idempotency-Key`）；`web/src/pages/CommandCenterPage.tsx` 在任务详情挂载“恢复客观证据快照”，在可观测性分区下挂载 `CapabilityDiagnosticsPanel` 仅做只读展示，无任何自动改写操作；并同步更新 `web/tests/command-center-responsive-fixture.ts`、`web/tests/command-center-a11y.test.mjs` 与 `internal/commandcenter/browsertest/responsive_test.go` 以保证响应式夹具与 `observability` 视图渲染对齐。
- **实测证据**：专项 13/13 Go 测试 PASS（7.584s）；`go test -c ./internal/commandcenter/browsertest` 与 `go vet ./internal/commandcenter/browsertest` 退出 0；全仓 `go test -vet=off ./... -tags skipCi -count=1 -p 1` 全绿退出 0（`internal/commandcenter` 94.680s、`routers` 3.249s）；`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia` 退出 0；`gofmt -l` 对改动 Go 文件零差异；`web` `npm.cmd run test:command-center` **91/91 PASS**（0 FAIL、0 SKIP，5.550s）、`typecheck`/`lint`/`build`（18.43s）退出 0；`sdk/typescript` **23/23 PASS**（188.4118ms）+ `tsc --noEmit` 退出 0；`sdk/python` **36/36 OK**（1.377s）。见 `docs/testing.md` §3.36。
- **未验证/不做**：尚未推送至目标分支复跑远程 GitHub Actions（Linux `-race`/SDK/Chromium 三视口，且受限于本地 Chromium 启动/导航环境，仅验证 `browsertest` 编译与夹具契约，未跑通本机 Chromium 渲染）；未安装本地 `golangci-lint` 对整仓重扫 `gofumpt`；未做真实设备/屏幕阅读器、低权限 OS/CLI/SSH 隔离及外部 OTLP/Connector 部署；仍不接入任何未获准写面或 §8 未定规则。

## 3.46 阶段 5 设备与投递面板的查询归属与独立反馈（2026-12-04）

- **问题**：旧 `DevicePanel` 以共享的 loading/error 表示设备清单与投递读取。后返回的读取可能覆盖另一读取的加载/错误状态，切换设备或重新读取时暂留上一设备的投递内容及计数。
- **实现**：`deviceViewsForQuery` 将清单结果绑定到组织、工作区及清单代次；仅当前成功清单中的未撤销设备可以形成投递查询，投递另以设备 ID 和投递代次绑定，切换 A→B→A 或重试不会复用先前的结果。两类请求独立记录 success/error 并在清理时 abort，旧代次的内容和错误均不显示；加载及失败不被表示为零记录。撤销记录仍显示但不可选中；现有确认按钮只读取当前成功结果，变更完成后按清单或投递分别刷新，不改变注册/撤销/确认 API、幂等键或服务端权限。
- **验收**：`Device read views bind inventory and delivery results to the active query generation`、`Device inventory and delivery feedback distinguish pending, error, empty and populated results`、`Device panel consumes only query-scoped read states and refreshes the appropriate read` 三个新增测试，强化原四面板无障碍断言、真实客户端合成夹具测试；前端当前工作树 **91/91 PASS**（含同期新增的两项只读诊断测试），typecheck、ESLint 退出 0。三视口浏览器夹具扩为有指针的 phone、空投递 tablet，真实浏览器测试增加双向切换、选中态、确认按钮与布局断言。
- **本机浏览器未通过**：临时 fixture 构建、HTTP 预检与 Chromium 启动成功，但 390px 在现有 `page.Navigate` 超时，768px 导航被取消，1280px 视口初始化被取消，三项均未到达 DOM/新切换断言（实际运行包耗时 76.982s，退出 1；见 `docs/testing.md` §3.37）。不能将源码回归替代渲染验收。
- **范围**：本轮设备面板及测试只涉及展示、读取状态和现有 UI 控件，无新增 schema、服务端业务、权限、凭证或治理规则；同 SHA 远程 Chromium、辅助技术、真机及其他发布门禁仍开放。

## 3.47 候选提交 a329f7d4 远程同 SHA 全绿与 FR-014 角色模板导入导出（2026-12-04）

- **目标分支同 SHA 远程全绿记录（`a329f7d4a58b75c29450c6f10f21a6bdf9874cdfb4d4e1b9e7dbb0f8a5b3bd03`）**：推送至 `agent-organization-os/main` 后，四个发布门禁工作流在同一候选 SHA 全部取得 `completed | success`：
  - `Build`（`47333364998`）：`Windows smoke`、`Running Go tests`（含 Linux `-race` 与 `ccrace-evidence` 门禁及 `command-center-race-evidence` 工件 31,284 字节）、`Front-end`、`Back-end`、`Go-Linter` 全绿；
  - `Command Center browser acceptance`（`47333365076`）：`rendered-viewports` 真实 Chromium 390/768/1280px 全绿并上传 `command-center-browser-evidence` 工件（985 字节）；
  - `sdk-conformance`（`47333365037`）：`go-contract`、`typescript`、`python`（含 3.9.25 与 3.12 Wheel）全绿；
  - `dependency-audit`（`47333365473`）：`success`。
- **FR-014 角色模板导出与原子导入实现**：在已有团队模板（`internal/teamtemplate`）与技能注册表（`skills/registry.json`）基础上，于 `internal/commandcenter/types.go`、`agent_role.go`、`http.go`、`host.go` 补齐工作区级角色模板包导出/导入（`RoleTemplateSchema = "openagent.role-templates/v1"`，零 schema 变更）：`ExportRoleTemplates` 只读导出活跃角色（`side_effects: false`）；`ImportRoleTemplates` 在单事务内全量校验去重、幂等键与冲突检测（任何项无效或冲突整体回滚零残留）并记录治理事件 `role.templates_imported`；REST 端点 `GET /v1/workspaces/{workspace}/role-templates` 与 `POST /v1/workspaces/{workspace}/role-templates/import` 已加入 `HostRoutes()`；`web/src/lib/command-center.ts` 与 `CommandCenterBackend.ts` 新增 fail-closed `exportRoleTemplates` / `importRoleTemplates`，并在 `CommandCenterPage.tsx` 的 `WorkspaceRolesPanel` 挂载双语导出与原子导入控件。
- **实测证据（本机提交前，post-`a329f7d4` 新增改动）**：Go `TestRoleTemplateExportImportAndHostRoutes` 等 8 项角色/host 测试 PASS（6.166s）；全仓 `go test -vet=off ./... -tags skipCi -count=1 -p 1` 全包 PASS（`internal/commandcenter` 102.283s、`routers` 3.258s、`sdk/adapter` 5.786s、`sdk/conformance/runner` 0.908s、`benchmark` 6.372s），`gofmt -l internal/commandcenter` 无差异、`go build ./...` 与 `go vet ./...` 退出 0；`web` 全套 `npm.cmd run test:command-center` **99/99 PASS**（0 FAIL、0 SKIP，5.643s，含 `WorkspaceRolesPanel exposes labeled role template export and atomic import controls`、`role template export and import validate schema, workspace scope, idempotency, and side_effects fail-closed` 与 6 项 `check-command-center-release-metadata.mjs` 测试），`typecheck`/`lint`/`build`（25.21s）退出 0；TS SDK **23/23 PASS**（212.0975ms）+ `tsc --noEmit` 退出 0；Python SDK **36/36 OK**（1.434s）。见 `docs/testing.md` §3.38。
- **未验证/开放门禁**：`FR-014` 与发布元数据脚本为 `a329f7d4` 之后的新增本地改动，仍待推送复跑远程同 SHA CI；实体设备/屏幕阅读器、低权限 OS/CLI/SSH 强隔离与外部 OTLP/Connector 部署仍属开放门禁。

## 3.48 同 SHA 发布元数据对账与远程具名证据复核（2026-12-04）

- **新增工具**：`web/scripts/check-command-center-release-metadata.mjs` 对账三个既有 Workflow 的 GitHub REST run、latest-attempt jobs、必要 artifact 元数据。要求完整 40/64 字符 SHA、同目标仓库/分支、允许的 push/手动事件、固定工作流路径、同次 attempt 的完整 Job 页和必需步骤全部 success；拒绝 PR merge、跨 SHA/仓库/attempt、缺失/跳过 Job/步骤、缺页、重复或过期证据制品。输出 `openagent.release-metadata/v1` 明确 `metadata_consistent: true`、`artifact_contents_verified: false`，不把元数据当作签名或原始 ZIP 内容验收，无网络、写操作、权限或 schema 改动。
- **真实远端复核**：对 §3.47 的目标 SHA `a329f7d4a58b75c29450c6f10f21a6bdf9874cdfb4d4e1b9e7dbb0f8a5b3bd03`，读取 GitHub 实际 run/job/artifact 元数据，三个验证 workflow 均为 push、attempt 1、`completed/success`；本地工具对账退出 0（5+3+1 个必要 Job、两个证据制品），另核对 `dependency-audit` `47333365473` 同 SHA success。保留原上游发布 Job skipped，不发布任何内容。
- **真实日志独立复算**：从 GitHub 已完成 Job 的 `tee` 流提取必要 JSON 事件字段，仅保留 Windows 特定跳过原因的输出；用原有 `ccrace-evidence`（1,661 条事件，28/28 必需测试、413 总 PASS、0 FAIL、1 个已解释的 Windows-only skip）与浏览器证据解析器（43 条事件，390/768/1280 三视口完整 PASS）本地复跑，均退出 0，与远程 gate 的实际输出一致。SDK 原始日志确认 TypeScript 23/23 与打包 1/1、Python 两解释器各 36/36 及 3.12/3.9 离线 wheel 消费、`go-http-loopback` 两端各 8 步且 `idempotent:true`。制品 ID、大小、GitHub 返回 digest 与复验方法见 `docs/testing.md` §3.39。
- **测试与边界**：新增 6 个元数据专项测试（旧工作树缺少工具时红灯；实现后整体门禁专项 20/20 PASS）；全前端当前工作树 98/98 PASS（含同期 FR-014 新增项）。本机从已授权的证据归档下载引用获取本地 ZIP 时出现 DNS 失败，未独立重算 ZIP 字节哈希；本轮实际核验的是官方运行元数据和真实 runner 事件记录，不宣称 ZIP 字节已验证。历史候选同 SHA 远程绿灯成立；新工具及同期本地改动尚不属于该远程 SHA，需下一候选重新跑 CI。真实设备/辅助技术、OS/CLI/SSH 强隔离和外部部署仍开放。

## 3.49 候选提交 fdbe443c 远程同 SHA 全绿校验与 MCP/SDK/`ccctl` 只读诊断扩展（2026-12-05）

- **目标分支 `fdbe443c` 同 SHA 四流远程全绿校验**：推送 `fdbe443ca76cf7ac04a7feb260e80a9a637ed01ea80ee9dcf7f4c38a0b968652`（含 `FR-014` 角色模板导出/原子导入与 `check-command-center-release-metadata.mjs`）至 `agent-organization-os/main` 后，通过 GitHub REST API 实际核对并运行 `check-command-center-release-metadata.mjs`：四个工作流在同一候选 SHA 全部 `completed | success`——`Build`（`47337879550`，5 项 Job 全部 success，制品 `command-center-race-evidence` `15844305255` 31,334 字节）、`sdk-conformance`（`47333365037`→新跑次 `47337879379`，3 项 Job 全部 success）、`Command Center browser acceptance`（`47337879478`，`rendered-viewports` success，制品 `command-center-browser-evidence` `15841579424` 963 字节）、`dependency-audit`（`47337879466`）；对账工具退出 0，返回 `metadata_consistent: true`、`artifact_contents_verified: false`。
- **MCP / `ccctl` CLI / TypeScript & Python SDK 只读诊断对齐**：
  - 在 `internal/commandcenter/mcp.go` 新增三个受 `ScopeRead` 与 `projectGuard` 约束的只读 MCP 工具（工具总数由 13 扩至 16：14 只读 + 2 写）：`task.facts`（调用 `Store.TaskFacts`）、`capability_stats.get`（调用 `Store.ProjectCapabilityStats`）与 `recovery_evidence.get`（调用 `Store.TaskRecoveryEvidence`），严格遵循三层事实隔离、非权威声明与零上下文/文件快照原则；
  - 在 `internal/commandcenter/client.go` 的 `RunCLI` 暴露 `ccctl facts`、`ccctl capability-stats`、`ccctl recovery-evidence`；
  - 在 `sdk/typescript/src/index.ts` 与 `sdk/python/src/openagent_command_center/__init__.py` 新增 fail-closed 只读方法（`taskFacts`/`capabilityStats`/`recoveryEvidence` 与 `task_facts`/`capability_stats`/`recovery_evidence`），客户端强制校验 `side_effects === false`、`authority === "diagnostic_only_non_authoritative"`、禁入 `context_text`/`file_snapshot`/`agent_claim_in_objective`，并将工具清单元数据与跨语言现场调用接入 `sdk/conformance/fixtures.json`、`live.mjs` 与 `live.py`（保持零额外领域事件）。
- **本机全量回归实测（post-`fdbe443c` 当前工作树，见 `docs/testing.md` §3.40）**：
  - Go：13/13 `TestMCP*` PASS（`4.998s`）；全仓 `go test -vet=off ./... -tags skipCi -count=1 -p 1` 全包 PASS（`internal/commandcenter` `120.323s`、`routers` `11.975s`、`sdk/adapter` `6.973s`、`sdk/conformance/runner` `1.080s`、`benchmark` `5.286s`），`gofmt -l internal/commandcenter sdk/conformance` 无差异、`go build ./...`、`go vet ./...` 与 `go vet -unsafeptr ./tool/windows_uia` 退出 0；
  - Web 与双语言 SDK / 一致性回环：`npm.cmd --prefix web run test:command-center` **99/99 PASS**（`7949.2267ms`）、`typecheck` 与 `lint` 退出 0；TypeScript SDK **24/24 PASS**（`231.4473ms`）、`tsc --noEmit` 退出 0、`test:package` **1/1 PASS**（`10444.6015ms`）；Python SDK **37/37 OK**（`1.356s`）；`go run ./sdk/conformance/runner`（Node + Python 3.12）退出 0（`typescript_steps:8`、`python_steps:8`、`project_events:3`、`idempotent:true`）。
- **未验证/开放门禁**：上述 MCP/`ccctl`/SDK 只读诊断扩展尚待推送远程并取得新一轮同 SHA 四流 CI 绿灯；`fdbe443c` 原始归档 ZIP 字节下载复算（未重抓）、实体设备/屏幕阅读器、低权限 OS/CLI/SSH 强隔离与外部 OTLP/Connector 部署仍属开放门禁。

## 3.50 候选提交 d7af78d6 远程同 SHA 全绿校验与归档核验 / `ccctl` 全读命令对齐 / schema v31 并发配额与证据加固（2026-12-05）

- **目标分支 `d7af78d6` 同 SHA 四流远程全绿校验**：推送 `d7af78d692741214764602cf5c519c3c30ff09dd3e9406f07a564d2d2e0af969` 至 `agent-organization-os/main` 后，经 GitHub REST API 实际核对并运行 `check-command-center-release-metadata.mjs`：四个工作流在同一候选 SHA 全部 `completed | success`——`Build`（`47468575583`，5 项 Job 全部 success，制品 `command-center-race-evidence` `15911196526` 31,730 字节 `sha256:7073b033...`）、`sdk-conformance`（`47468575581`，已覆盖 live `taskFacts`/`capabilityStats`/`recoveryEvidence` 与 13 项 `required_tools`）、`Command Center browser acceptance`（`47468575720`，制品 `command-center-browser-evidence` `15910501348` 880 字节 `sha256:6f0bae83...`）、`dependency-audit`（`47468575552`）；对账工具退出 0，返回 `metadata_consistent: true`、`artifact_contents_verified: false`。
- **post-`d7af78d6` 工作区增量与并发加固**：
  - **发布归档离线 SHA-256 校验**：`web/scripts/check-command-center-release-metadata.mjs` 新增 `--artifacts-dir <dir>`（零第三方依赖），对本地下载的 `<name>.zip` 校验非常规/符号链接拒绝、精确字节数与 SHA-256 摘要，全部匹配时输出 `artifact_contents_verified: true` 与逐制品 `verified_from_file: true`（缺失或篡改 fail-closed 退出 1）。
  - **`ccctl` CLI 补齐全部 MCP 只读工具**：`internal/commandcenter/client.go` 新增 `deliverables`、`messages`、`replay`、`traces`、`metrics`、`attention` 子命令，与 16 个 MCP 工具实现 1:1 覆盖（`TestCCCTLReadMCPParity`）。
  - **schema v31 订阅配额准入账本与诊断 fail-closed 加固**：工作区 `schema.go` 升至 v31（`cc_subscription_admission` 事务级预留/结算与单次超时裁剪，`subscription_quota.go`、`verifier.go`、`runtime_store.go`），修复 `TestSubscriptionPerTaskCallAndDurationQuotas` 在真实子进程 `quota_exhausted` 夹具阶段因 250ms 单次预算限制触发的 Windows 启动超窗；`RecoveryEvidencePoint` 补齐 `schema_version`/`project_id`/`task_id`/`side_effects`/`authority` 与 `verification_id`/`reviewer_id` 并与 Web / TypeScript SDK（导出 `PROTOCOL_VERSION = "1.0"`） / Python SDK fail-closed 校验对齐。
- **本机全量回归实测（当前工作树，见 `docs/testing.md` §3.41）**：
  - Go：`gofmt -l internal/commandcenter sdk/conformance` 无输出，`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia` 退出 0；全仓 `go test -vet=off ./... -tags skipCi -count=1 -p 1` 全包 PASS 后（`internal/commandcenter` `106.474s`、`routers` `11.350s`、`sdk/adapter` `5.594s`、`sdk/conformance/runner` `0.925s`、`benchmark` `6.111s`），补充角色模板分页与 `facts.go` 截断演进后重跑受影响 Go 包 `internal/commandcenter`（`107.660s`）、`routers`（`11.233s`）与 `sdk/conformance/runner`（`0.942s`）全部 PASS。
  - Web、SDK 与回环门禁：`npm.cmd --prefix web run test:command-center` **101/101 PASS**（`12986.3977ms`，含角色模板分页与 `browser-evidence` 专项 **21/21 PASS**）、`typecheck` 与 `lint` 退出 0；TypeScript SDK **24/24 PASS**（`192.2668ms`）、`tsc --noEmit` 退出 0、`test:package` **1/1 PASS**（`8972.1948ms`）；Python SDK **37/37 OK**（`1.443s`）；`go run ./sdk/conformance/runner` 退出 0（`typescript_steps:8`、`python_steps:8`、`project_events:3`、`idempotent:true`）。
- **未验证/开放门禁**：上述 post-`d7af78d6` 改动待提交推送后重新取得同 SHA 四流远程 CI 绿灯；远程归档 ZIP 原文件未通过本地下载核验（最新下载尝试见 §3.51）、实体设备/屏幕阅读器、低权限 OS/CLI/SSH 强隔离与外部 OTLP/Connector 部署仍属开放门禁。

## 3.51 四流发布元数据强制对账与 d7af78d6 runner 证据复核（2026-12-05）

- **完成（本地工具与命名测试）**：`web/scripts/check-command-center-release-metadata.mjs` 升为 `openagent.release-metadata/v2`，将 dependency-audit 纳入完整 SHA、目标仓库/分支、run/job/attempt、必要步骤的统一 fail-closed 对账，不再接受只有 Build/SDK/browser 三流的 manifest；依赖审计必须是该候选的 push/手动触发记录，且许可矩阵、补偿控制、扫描、allowlist、上传步骤与 checkout 全部成功。`release metadata matches all four workflows on a full SHA without asserting artifact contents`、`release metadata rejects absent, unsuccessful or unrelated dependency-audit evidence` 等专项 **22/22 PASS**，Web 完整套件 **102/102 PASS**；无新依赖、数据库 schema 与平台治理写面变化。
- **远程事实（仅已发布候选 `d7af78d6`）**：再次按完整 SHA 查询 GitHub，目标 `main` 未变，四流均 success。实际 runner 日志重投影后独立运行既有两个验收解析器，Linux race **28/28 必需、415 总 PASS、1 个有原因的 Windows-only SKIP**，浏览器三视口 **390/768/1280** 全部 PASS。依赖审计的实际 Job `145511344834` 必需步骤均 success，184 模块许可矩阵 current、allowlist gate PASS（不代表零漏洞）。具体命令、投影哈希、run/job ID 与测试证据见 `docs/testing.md` §3.42。
- **仍进行中**：ZIP 下载服务返回文件引用但本机传输失败（`HttpRequestException`），两个原始 ZIP 的 SHA-256/内容未独立复核；本轮 GitHub API 投影缺 v2 所需完整元数据字段，不能宣称实际四流 v2 manifest 已对账。当前本地变更远程同 SHA CI、实际设备/辅助技术、低权限 OS/CLI/SSH 强隔离、外部 OTLP/Connector 运行验收仍开放。

## 3.52 依赖审计触发契约与四流同 SHA 门禁对齐（2026-12-05）

- **完成（本地配置）**：`dependency-audit.yml` 移除 `push` 和 `pull_request` 的路径过滤，保留 `main`/`master` 的 push 分支范围、所有 PR、每周 `17 3 * * 1` 定时扫描与 `workflow_dispatch`。文档、Web 或 Go 单独改动均在目标分支四流触发范围内。许可矩阵、补偿控制、扫描、allowlist、制品上传步骤和 `contents: read` 权限保持原样；未改 Build、SDK、浏览器工作流、业务 API、数据库或九条治理不变量。
- **证据**：新增 `dependency-audit validates every target branch push and PR regardless of changed paths` 在原路径过滤配置下按预期 FAIL，修改后专项 **23/23 PASS**（0 FAIL、0 SKIP），Web 完整测试 **103/103 PASS**（0 FAIL、0 SKIP），`typecheck`/`lint` 退出 0。见 `docs/testing.md` §3.43。
- **仍进行中**：新的触发配置尚未提交/推送，未实际观察目标分支上的工作流运行；完整实际 v2 manifest、原始 ZIP 及 §3.51 已列其余运行时门禁仍开放，不能以旧候选绿灯替代。工作流修改提交时须单独标注 `[upstream-touch]`。

## 3.53 发布归档与原始 runner 证据统一离线验收（2026-12-05）

- **完成（本地工具）**：`tools/ccrelease-evidence` 在完整 v2 元数据通过后，对两份原始 ZIP 做普通文件、大小和 SHA-256 校验，绑定同一已验证字节缓冲内的唯一预期 JSONL 成员（CRC/UTF-8/64 MiB 压缩与解压上限），经 stdin 调用既有 Go race 与 Node browser 验收器。统一报告 `openagent.release-evidence/v1` 仅在全部成功时输出 `metadata_consistent`、`artifact_contents_verified`、`runner_evidence_verified` 三个 true，另列 `input_authenticity_verified:false` 与逐制品摘要；原有元数据与文件输入命令兼容，不新增运行时依赖、不解压写盘、不访问 GitHub、不执行业务操作或改变治理不变量。
- **证据**：`TestReleaseEvidenceBindsBothParsersToTheHashedArchives`、`TestReleaseEvidenceRejectsUnexpectedOrAmbiguousZIPMembers`、`TestReleaseEvidenceReturnsNoSuccessWhenEitherParserFails` 等 7 个具名顶层纯 Go 回归与既有 race 解析器包 PASS；`TestReleaseEvidenceCLIReusesActualMetadataRaceAndBrowserParsers` 实际运行三种解析器并通过 **4/4 合成集成子场景**（完整、缺 race 必需项、缺浏览器视口、缺完整元数据），Web 发布证据 **24/24 PASS**、全套 Web **104/104 PASS**，Go vet / Web 类型检查 / lint 退出 0。详细命令和证据见 `docs/testing.md` §3.44。
- **仍进行中**：真实候选完整 REST 元数据与原始 ZIP 要在授权下载后运行统一命令，当前合成 fixture 不替代原始制品或新候选四流远程验收；其余 §3.52 门禁不变。

## 3.54 归档跨进程集成的强制 CI 证据门禁（2026-12-05）

- **完成（本地配置与工具）**：浏览器工作流原 v2 必需的 `Verify fail-closed acceptance evidence parser` 步骤增加不带 `skipCi` 的归档 CLI 真实跨进程集成与 JSONL 检查；5 分钟步级/4 分钟 Go 上限、`pipefail`，先验收 `complete` / `race_missing_test` / `browser_missing_viewport` / `incomplete_metadata` 四个具名场景再渲染。浏览器与归档集成复用 `verify-required-go-evidence.mjs`，必须有父/子 `run/pass` 和包通过；无测试、跳过或不完整证据不能以 Go 零退出冒充通过。保留原 browser ZIP、三视口断言、权限、触发及元数据 v2 兼容语义；没有业务、schema 或不变量变更。
- **证据**：新增五项定向测试实现前 FAIL、实现后全过；发布证据专项 **29/29 PASS**，Web 全套 **109/109 PASS**。实跑归档集成产生 24 条 JSON 事件、解析器四项全部 PASS；带 `skipCi` 无测试的负控是 Go 退出 0、证据解析器退出 1；历史浏览器投影三视口复算 PASS，类型检查/lint/语法与 diff 检查通过。见 `docs/testing.md` §3.45。
- **仍进行中**：历史 `d7af78d6` 四流状态仍为 success，但本节新步骤没有远程执行证据；直接 public REST 读取仍因本机 DNS 失败，完整 manifest 和原始 ZIP 仍待授权获取。该工作流修改待独立 `[upstream-touch]` 提交，新候选同 SHA 四流及 §3.53 其余运行时门禁不变。

## 3.55 当前工作树发布候选回归与环境阻碍（2026-12-05）

- **完成（已实测的独立检查）**：HEAD `d7af78d6` + 54 个未提交修改/新增文件的原始回归指纹见 `docs/testing.md` §3.46。Web **109/109 PASS**、typecheck/lint/生产构建（含生成目录切换）成功；TS SDK **24/24 PASS**、CI 固定 TypeScript 5.7.2 类型检查及 npm 离线消费 **1/1 PASS**；Python 3.12.10/3.14.7 各 **37/37 OK**、wheel 在两个隔离运行时独立离线消费 **1/1 OK**；实际双语言回环 **8+8**、一个任务/一条消息/3 个项目事件、`idempotent:true`；归档集成四场景 PASS；184 模块许可矩阵、54 技能索引、3 个团队模板核验通过。
- **已修正（仅格式）**：gofumpt 实测在本轮 30 个改动 Go 文件里标记唯一 `facts_test.go` 结构体字面量排版差异，已按 diff 修正（`TestTaskFactsSummaryFitsClientEnvelope` 断言不变）；`git diff --check` 退出 0。未在受阻环境上再次运行 Go formatter/测试，不能把格式后的候选标为全仓绿灯。
- **进行中 / 受阻**：本机完整 Go vet 白名单测试和后端 `go build ./...` 未取得最终结果，模块 stat cache 写入被拒（`Access is denied`）后中止；显式 Go 源包清单返回 57 个包仅供诊断。Windows 专项 vet、本机 race、Linux race、真实浏览器、Python 最低 3.9.25、live dependency scan、新候选远程四流/原始 ZIP 和实际设备/隔离/外部部署门禁均未由本轮关闭。未绕过权限或改变测试；待有正常授权的 Go 环境或 CI 复验。此次未提交或推送。

## 3.56 全仓 Go 补跑闭环与待推送远程验证准备（2026-12-05）

- **完成（补跑关闭 §3.55 本机 Go 阻塞项）**：针对 `policy_engine.go` 与 `policy_quota_test.go` 执行 `gofmt -w` 并核验 `git diff --check` 无异常；完成 §3.55 未取证的全仓 Go 与各客户端复跑：
  - Go 全仓：`go build ./...`、`go vet ./...` 与 `go vet -unsafeptr ./tool/windows_uia` 全部退出 `0`；`go test -vet=off ./... -tags skipCi -count=1 -p 1` 全包 PASS（其中 `internal/commandcenter` `124.647s`，随后 `gofmt -w` 格式化后重跑 `internal/commandcenter` 整包 **`132.799s` PASS**、`routers` `11.933s`、`sdk/adapter` `7.221s`、`sdk/conformance/runner` `3.265s`、`benchmark` `7.274s`、`tools/ccrace-evidence` `0.862s`、`tools/ccrelease-evidence` `0.944s`）。
  - Web、原生壳骨架、SDK 与归档工具：`npm.cmd --prefix web run test:command-center` **109/109 PASS**（`10076.7381ms`）、`typecheck`/`lint` 退出 `0`；`clients/desktop` **2/2 PASS**（`309.7253ms`）+ `tsc --noEmit`；`clients/mobile` **2/2 PASS**（`338.6301ms`）+ `tsc --noEmit`；TS SDK **24/24 PASS**（`267.3422ms`）+ `tsc --noEmit`；Python 3.12 SDK **37/37 OK**（`1.477s`）；`go run ./sdk/conformance/runner` 退出 `0`（`typescript_steps:8`、`python_steps:8`、`project_events:3`、`idempotent:true`）；`go test ./tools/ccrelease-evidence ./tools/ccrace-evidence -count=1 -v`（含四场景跨进程集成 `8.74s`）全过。
- **未验证**：本地未发现可执行的 `gofumpt` 二进制（以远程 `Go-Linter` 为准）；新提交推送后的目标分支四流同 SHA 远程 CI、Linux `-race`、Python 3.9.25、真实 Chromium、实体设备/屏幕阅读器、低权限 OS/CLI/SSH 隔离及外部 OTLP/Connector 运行时验收仍需远程 CI 或外部环境闭环。

## 3.57 候选提交 af3dd4a0 远程同 SHA 四流全绿与 schema v32 文档对账（2026-12-05）

- **远程事实（目标分支 `agent-organization-os/main`，完整 SHA `af3dd4a0049a258825510bf1a516771d9d7a26beab3d61d39d9e8b5319a9bc8b`，含 `40d0357d` `[upstream-touch]` 工作流提交）**：`Build` `47531169053`（`Running Go tests`、`Windows smoke`、`Front-end`、`Back-end`、`Go-Linter` 全部 success，`command-center-race-evidence` `15937901989` 33,784 字节）、`sdk-conformance` `47531168983`、`Command Center browser acceptance` `47531169013`（`command-center-browser-evidence` `15936894530` 911 字节）、`dependency-audit` `47531169063` 均为 push、attempt 1、`completed | success`。`check-command-center-release-metadata.mjs`（`openagent.release-metadata/v2`，四流）对真实 REST manifest 退出 0：`metadata_consistent: true`、`artifact_contents_verified: false`。这是首次由 CI 实际执行 §3.54 的归档集成必需步骤与无路径过滤的 dependency-audit 触发；`gofumpt` 由 `Go-Linter` job 在远程通过。
- **文档对账（代码在 `af3dd4a0` 已合入、此前文档未登记）**：schema 现为 **v32**。v31 `cc_subscription_admission`（并发订阅准入与结算账本）；v32 `cc_shared_rate_quota`（跨副本共享速率窗口，MCP 令牌限流已改用）与 `cc_tenant_policy`（`evaluateTenantPolicyTx` 在 `task.create`、`adapter.register`、`execution.start` 评估 deny、预算上限、适配器类型白名单与每分钟速率）；草稿任务 `EditDraftTask`/`PublishDraftTask`（发布时才预留预算、重算 DAG，`HostRoutes()` 已含 `draft/edit`、`publish`）；`UpdateTaskDependencies`（仅 REST，未进 `HostRoutes()`）；OS 用户/容器/SSH 隔离配置校验与不支持平台 fail-closed（`TestOSIsolationValidationRejectsRootAndWeakContainerConfig`、`TestOSIsolationFailsClosedOnUnsupportedPlatformOrUnconfiguredContainer`，不等于真实低权限宿主验收）。FR-025/FR-045/FR-054 三行已据此改写，仍保持“进行中”。
- **需用户确认的范围提示**：`AGENTS.md` §7 将“原生桌面端、移动端壳”列为暂不做，但 `clients/desktop`、`clients/mobile`、`clients/shared` 的 TypeScript 骨架已随 `af3dd4a0` 提交。其为零依赖骨架（各 2 个单测 + `tsc`），不是原生应用；是否保留须由用户决定。租户策略的管理面（REST/Web）与 `UpdateTaskDependencies` 的 Web 入口未设计，不擅自新增。
- **仍开放**：两份远程 ZIP 的原字节未经授权下载复算；实体设备/屏幕阅读器、低权限 OS/CLI/SSH 隔离、外部 OTLP/Connector、正式发包。

## 3.58 af3dd4a0 真实 runner 日志独立复核与可重复投影工具（2026-12-06）

- **远程事实**：只读比较确认目标 `main` 与完整 SHA `af3dd4a0049a258825510bf1a516771d9d7a26beab3d61d39d9e8b5319a9bc8b` 一致，§3.57 的四个 push run 仍为 `completed/success`。分别读取真实 Build Job `145708461167` 与 browser Job `145708461127`，对脱敏结构事件运行三个原有验收器，Linux race **28/28 必需测试、437 总 PASS、1 个有规定原因的 Windows-only SKIP**，归档跨进程集成 **4/4**、Chromium **390/768/1280** 均独立复算通过；依赖审计 Job `145708461101` 的 checkout、补偿控制、许可矩阵、扫描、allowlist 与上传步骤均 success。见 `docs/testing.md` §3.49。
- **完成（本地只读工具）**：`web/scripts/project-command-center-runner-log.mjs` 依据当前两个 job 的单一 race / 有序 integration+browser Go JSON 流契约，拒绝中断、截断、重复、错包、额外流及构建失败，投影只保留 `Action`/`Package`/`Test` 和既定 Windows-only skip 原因，不保留任意 `Output`。三类投影必须再运行既有验收器；不从日志推断 runner 真实性或 ZIP 字节，不访问网络、不新增依赖，不改变 CI 工作流、schema、API 或九条治理不变量。
- **测试证据**：新增五个 `runner log projection ...` 命名测试，补齐两个 browser job 流分离/复用验收器、race skip 原因白名单、损坏/重复/错包拒绝、缺失/跳过负控和 CLI 非零退出无部分输出；专项 **34/34 PASS**，Web 全套 **114/114 PASS**，`typecheck`/`lint` 及 Node 语法检查退出 0；Go 的 `ccrace-evidence`/`ccrelease-evidence` 两包 PASS，实际 race 投影去掉规定 skip 原因后验收器退出 1。工具以 `ad892c43` 之后的本地工作树为当前范围，远程候选仍是 `af3dd4a0`。
- **仍开放**：已取得 artifact 下载引用，但两份 ZIP 的本机传输再次抛出 `HttpRequestException`，无原始字节且未运行真实归档的统一离线命令；§3.57 的 `metadata_consistent:true`、`artifact_contents_verified:false` 界限不变。新工具尚待提交/推送及新的同 SHA CI；实体设备/辅助技术、低权限 OS/CLI/SSH、外部 OTLP/Connector、正式发包及原生壳范围决策仍开放。

## 3.59 紧凑布局任务详情键盘焦点往返（2026-12-06）

- **完成（Web 展示层）**：`Dashboard` 的任务卡在 1280px 以下仅登记一次焦点请求，React 完成当前选中任务标题和详情区 `aria-describedby` 提交后再移动焦点；同一任务重复打开也有效。返回按钮以实际可见且未禁用的选中卡为落点，筛选导致该卡不可见时回退至带可访问名称的任务依赖图区域，不改变筛选或选中任务。1280px 及以上保留卡片焦点，沿用减少动态效果偏好与原滚动规则。只改变 UI 焦点/ARIA，不改变 API、权限、schema、任务状态机、执行或九条治理不变量。
- **测试证据**：新增 `Compact task navigation exposes the current detail title and a named task-list focus fallback`、`Task-list return focus prefers the visible selected card and falls back when the card is filtered out`，修改前按预期 FAIL、修改后 PASS；Web 全量 **116/116 PASS**（无 FAIL/SKIP），typecheck/lint 与临时目录生产 Vite build 退出 0。原 `TestCommandCenterResponsivePanelsInBrowser` 的 390/768/1280 子场景增加 Enter/Tab 焦点、focusin 时的实际标题、同一卡片往返、筛选落点与宽屏不抢焦断言，原必需视口和证据解析器保持不变。
- **未验证**：本机实跑 `TestCommandCenterResponsivePanelsInBrowser` 成功构建/预检夹具并启动独立 Chromium 会话，但 390px 导航超时、768px 导航取消、1280px 视口初始化取消，三者均未到达 DOM 断言（`docs/testing.md` §3.50）。新候选真实渲染同 SHA CI、实体设备和辅助技术仍需验证，原始 ZIP 校验与其他发布门禁不变。

## 3.60 待办打开任务跨面板跳转与全宽度焦点定向（2026-12-06）

- **完成（Web 展示层与交互状态管理）**：新增 `web/src/lib/command-center-attention-navigation.ts`（`createProjectTaskViewLoads`、`reconcileProjectTaskSelection`、`attentionTaskFocusTarget`、`consumeAttentionTaskFocus`），并在 `web/src/pages/CommandCenterPage.tsx`（`LiveProject`、`Dashboard`）接入待办面板打开任务的代次化图读取与延迟实时刷新合流：等待新快照确认目标任务存在后切换至 Tasks 分区并在全宽度把一次性焦点移至详情区（`aria-describedby` 指向该任务标题）；待办指向失效或被淘汰时清空选中任务、不触发目标任务私有记录请求，把焦点移至带 `role="status"`/`aria-live="polite"` 提示绑定 `aria-describedby` 的任务图区域，并拒绝以旧快照或首条任务替代。旧代次快照、详情/消息读结果不得覆盖新代次，合并延后的实时刷新在目标快照接受后只补一次；初次未选择才默认首项，已明确无选中或选中项不再存在时不自动选别的任务。待办按钮的可访问名称包含任务标题。不新增业务写面、API 或数据库字段，不修改九条治理不变量。
- **测试证据**：`web/tests/command-center-a11y.test.mjs` 新增 5 项命名测试（`Attention task selection waits for the current snapshot and never substitutes another task`、`Attention navigation cancels superseded or rejected reads and coalesces live invalidation`、`Attention focus is one-shot, generation-bound and targets only the requested task`、`Unavailable attention destination names the task graph and renders no unrelated task details`、`LiveProject opens attention through a new graph read before requesting task-specific records`）以及 `Opt-in attention fixture exposes an unavailable pointer without inventing a task record` 夹具测试，共 6 项；Web 全套 **122/122 PASS**（`8255.42ms`）、`typecheck`/`lint`、隔离临时输出的生产 Vite build（`23.48s`）、`gofmt`、`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia`、全仓 `go test -vet=off ./... -tags skipCi -count=1 -p 1`（`internal/commandcenter` `224.942s`、`routers` `3.495s`、`sdk/adapter` `6.822s`、`tools/ccrelease-evidence` `0.780s` 等全包 PASS）、`TestReleaseEvidenceCLIReusesActualMetadataRaceAndBrowserParsers`（4/4 场景 `5.391s`）与 `git diff --check` 均退出 0；`internal/commandcenter/browsertest/responsive_test.go`（配合 `web/tests/command-center-responsive-fixture.ts` / `.tsx` 可选 `?staleAttention=1` 夹具参数）已加入 390/768/1280 键盘打开待办任务与不可用指针断言（`docs/testing.md` §3.51）。
- **未验证（本地浏览器）与已补证（远程同 SHA CI）**：Windows 本机浏览器在前轮已于导航/视口初始化阶段超时取消，未在本地执行新增 DOM 断言；提交 `45eed297` 推送 `agent-organization-os/main` 后，四流同 SHA CI 已全绿通过（`Build` `47596442523`、`sdk-conformance` `47596442521`、`Command Center browser acceptance` `47596442637` 完成三视口 390/768/1280 真实 Chromium 键盘与 `?staleAttention=1` 验收、`dependency-audit` `47596442610`，均为 `push` / attempt 1 / `success`），[check-command-center-release-metadata.mjs](web/scripts/check-command-center-release-metadata.mjs) 返回 `openagent.release-metadata/v2`、`metadata_consistent: true`、`artifact_contents_verified: false`（产出物 `command-center-race-evidence` `15965296414` 与 `command-center-browser-evidence` `15964353491`）。原始 ZIP 字节独立下载校验、真实设备/辅助技术及隔离门禁仍开放。

## 3.61 工作区通知打开项目的精确目录读取与焦点定向（2026-12-06）

- **完成（本地 Web 表示层）**：从已提交 `45eed297` 继续，新增 `web/src/lib/command-center-notification-navigation.ts`（`createWorkspaceProjectLoads`、`reconcileWorkspaceProjectSelection`、`notificationProjectUnavailable`、`consumeNotificationProjectFocus`）。`OrganizationWorkbench` 的通知打开操作始终重新读取现有 `workspaces` 与 `projects` 接口，绑定发起工作区和当前读取代次；只在最新列表同时存在原工作区及所属精确项目时挂载项目工作台。源工作区已切换或请求代次失效时拒绝继续，若工作区/项目缺失则对应选择留空，不以其他工作区、首条项目或旧列表替代。后续普通重读保持已明确的空选择，未选择的初始默认规则仍保留；手动切换覆盖在途意图。`ProjectWorkspaceRegion` 提供当前项目名称描述、不可用状态提示和一次性布局提交后焦点，通知按钮带项目名称；没有新增 API、写面、权限或 schema 变化。
- **测试证据**：六项命名测试 `Notification project selection requires the exact fresh workspace and never substitutes a project`、`Notification catalog generations reject stale workspace pointers and superseded responses`、`Notification focus and description remain bound to the exact project and generation`、`Notification destination region describes the confirmed project or an unavailable notice without substitute content`、`OrganizationWorkbench opens notifications by refreshing both catalogs before mounting a project`、`Opt-in notification fixture exposes an unavailable project pointer without inventing a catalog entry` 均 PASS；Web **128/128 PASS**、typecheck/lint、隔离临时生产/响应式夹具构建及既有三视口 Go 测试编译通过（`docs/testing.md` §3.52）。`?staleNotification=1` 只在合成夹具暴露缺失项目 pointer，三视口用例新增现有项目亦需重读双目录、焦点描述、缺失时不挂载替代项目且不请求缺失项目详情的实际键盘断言。
- **未验证**：本轮未重复启动前次在导航/视口初始化阶段失败的本机浏览器，未取得新增 DOM 断言的实际渲染结果；未重跑全仓 Go 测试/`-race`（仅新浏览器用例编译），当前改动待提交及目标分支同 SHA 远程 CI。原始 ZIP、实体设备/辅助技术及外部隔离/部署门禁不变。

## 3.62 `PolicyActionWebhookDeliver` 策略执行点接入（2026-12-06）

- **完成（策略边界，基于 `2c52a4d0`）**：在 `internal/commandcenter/webhook.go` 的 `beginWebhookDelivery` 中接入 `enforceWebhookPolicyTx`（复用 `evaluateTenantPolicyTx(..., PolicyActionWebhookDeliver, PolicyEvalContext{})`，以 `w.WorkspaceID` 或所属项目 `workspace_id` 判定工作区与全局规则）。幂等重放（同 `delivery_id` 或同 `body_hash` 且已 `outcome='ok'` 的交付）先返回缓存响应，**不消耗跨副本策略速率配额也不被后加规则阻断**；新投递或失败后重试在写入/重装 `"started"` 行之前同一事务内评估 `deny` 与 `max_rate_per_minute`（`cc_shared_rate_quota`），被拒返回 `ErrDenied`（HTTP `403`）并回滚事务不留半截记录。无新 schema、新 API、新 Web 写面，不修改九条治理不变量。
- **测试先行与全仓回归**：在 `internal/commandcenter/policy_quota_test.go` 新增 `TestTenantPolicyWebhookDeliverDenyRateLimitAndIdempotentReplay`；实现前运行确认第二条限流投递返回 `200` 而按预期 FAIL，接入后 `TestTenantPolicyWebhookDeliverDenyRateLimitAndIdempotentReplay` 与相关 `TestTenantPolicy*`/`TestWebhook*`/`TestCrossReplicaSharedRateQuota`/`TestSchemaMigrationFromVersion31` 共 14 项全 PASS（`12.451s`）；全仓 `gofmt -l internal/commandcenter` 无差异、`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia`、全仓 `go test -vet=off ./... -tags skipCi -count=1 -p 1`（`internal/commandcenter` `121.667s`、`routers` `11.600s`、`sdk/adapter` `6.242s` 等全包 PASS）与 `git diff --check` 全部退出 0（`docs/testing.md` §3.53）。
- **未验证（含 `2c52a4d0` 遗留说明）与 `ed56713f` 远程全绿**：`2c52a4d0` 推送后已实测三流 `success`（`Build` 当时受 REST 速率上限未拉取）；随后提交 `ed56713f` 推送至 `agent-organization-os/main` 已补齐完整四流同 SHA 远程全绿（`Build` `47599551045`、`sdk-conformance` `47599550862`、`Command Center browser acceptance` `47599550854`、`dependency-audit` `47599550891`，均为 `push` / attempt 1 / `success`），[check-command-center-release-metadata.mjs](web/scripts/check-command-center-release-metadata.mjs) 返回 `openagent.release-metadata/v2`、`metadata_consistent: true`、`artifact_contents_verified: false`（产物 `command-center-race-evidence` `15967365267` `33,616` 字节与 `command-center-browser-evidence` `15966695078` `984` 字节）。原始 ZIP 核验、真机/辅助技术与隔离部署门禁仍开放。

## 3.63 草稿编辑与发布重验 `PolicyActionTaskCreate` 策略边界（2026-12-06）

- **完成（策略闭环，基于 `ed56713f`）**：在 `internal/commandcenter/policy_engine.go` 的 `PolicyEvalContext` 增加内部控制字段 `SkipRate bool`，并抽出 `Store.evaluateTaskCreatePolicyTx`（`task_draft.go` / `store.go` 共用）：
  - `EditDraftTask` 每次提交修改均按目标预算与 `task.create` 规则执行 `deny` 与 `MaxBudgetCents` 检查（`SkipRate: true` 不重复扣减每分钟 `task.create` 速率限额），阻断通过草稿编辑把预算抬高到策略上限之上。
  - `PublishDraftTask` 在占用预算（`reserveNewTask`）与从 `draft` 推进为 `ready`/`blocked` 之前再次按 `task.Budget` 校验 `PolicyActionTaskCreate`（`SkipRate: true`），确保草稿创建后新收紧或启用的策略立即拦截发布，同时保持同一分钟窗口内“创建草稿 -> 编辑 -> 发布”单任务仅计入一次 `CreateTask` 速率配额。
  - 无新 schema、新 API、新 Web 写面，不修改九条治理不变量。
- **测试先行与全仓回归**：在 `internal/commandcenter/task_draft_test.go` 新增 `TestDraftEditAndPublishEnforceTaskCreateTenantPolicy`；实现前按预期在越限编辑断言处 FAIL（返回 `<nil>` 而非 `ErrDenied`）；接入后 `TestDraft*` 与 `TestTenantPolicy*` 共 **6/6 PASS**（`8.511s`）；全仓 `gofmt -l internal/commandcenter` 无差异、`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia`、全仓 `go test -vet=off ./... -tags skipCi -count=1 -p 1`（`internal/commandcenter` `129.137s`、`routers` `11.839s`、`sdk/adapter` `7.423s`、`tools/ccrace-evidence` `0.746s`、`tools/ccrelease-evidence` `0.851s` 等全包 PASS）与 `git diff --check` 全部退出 0（`docs/testing.md` §3.54）。
- **未验证与 `37068d37` 远程进展**：`ed56713f` 已取得四流同 SHA 远程全绿与 `v2` 元数据一致；随后 `37068d37` 推送 `agent-organization-os/main` 已实测 `Command Center browser acceptance`（`47602973440`）、`sdk-conformance`（`47602973538`）与 `dependency-audit`（`47602973518`）三流 `success`，`Build`（`47602973396`）最终状态与 `v2` 全清单拉取受未认证 GitHub REST API IP 速率上限影响未完成；原始 ZIP、实体设备/辅助技术、低权限隔离与外部部署门禁仍开放。

## 3.64 `VerifyTask` 独立验收器 `AdapterCheck` 接入 `PolicyActionExecutionStart`（2026-12-06）

- **完成（策略执行点，基于 `37068d37`）**：在 `internal/commandcenter/verifier.go` 的 `VerifyTask`（`precheck` 事务内）完成适配器和程序白名单校验之后、`reserveSubscriptionAdmissionInTx` 之前接入 `evaluateTenantPolicyTx(ctx, tx, s.now().Unix(), p.TenantID, workspace, PolicyActionExecutionStart, PolicyEvalContext{BudgetCents: t.Budget, AdapterKind: adapter.Kind})`；同时把 `precheck` 的 `tx.Commit()` 移出 `adapter.SubscriptionID != ""` 条件分支，确保非订阅适配器的跨副本 `cc_shared_rate_quota` 消耗也能持久提交（任一前序检查失败则自动回滚且不误扣配额，已提交的幂等重放直接返回缓存 `VerificationRecord`）。无新 schema、API 或 Web 写面，不改变九条治理不变量。
- **测试先行与全仓回归**：在 `internal/commandcenter/verifier_test.go` 新增 `TestVerifierAdapterCheckEnforcesExecutionStartTenantPolicy`；接入前在超预算拒绝断言 FAIL（实返回 `<nil>`），接入后 `TestVerifier*`/`TestTenantPolicy*`/`TestDraft*` 共 **13/13 PASS**（`14.325s`）；全仓 `gofmt -l internal/commandcenter` 无差异、`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia`、全仓 `go test -vet=off ./... -tags skipCi -count=1 -p 1`（`internal/commandcenter` `129.434s`、`routers` `12.025s`、`sdk/adapter` `6.924s`、`tools/ccrace-evidence` `0.714s`、`tools/ccrelease-evidence` `0.985s` 等全包 PASS）与 `git diff --check` 全部退出 0（`docs/testing.md` §3.55）。
- **未验证**：`03a37bd4` 推送 `agent-organization-os/main` 后已实测 `Command Center browser acceptance`（`47604313022`）、`sdk-conformance`（`47604313043`）与 `dependency-audit`（`47604313024`）三流 `success`（`Build` `47604313026` 在最新查询时尚处 `in_progress`）。既有发布门禁（原始 ZIP、实体设备/辅助技术、低权限隔离与外部部署）不变。

## 3.65 治理/通知面板可访问性一致化与全链路校验（2026-12-06）

- **完成（Web 展示层，基于 `03a37bd4`）**：统一为 `web/src/pages/CommandCenterPage.tsx` 的 `MessageGovernancePanel`、`LiveProject`、`WebhookPanel`、`TokenPanel`、`WorkspaceRolesPanel`、`NotificationPanel` 补齐装饰性 Lucide 图标 `aria-hidden="true"` 与加载阶段 `role="status" aria-live="polite"` 播报，保持 UI 只读/语义修饰，不改变任何 API、权限、schema 或治理不变量。
- **测试先行与回归**：在 `web/tests/command-center-a11y.test.mjs` 新增 `Governance and notification panels hide decorative icons and announce loading states`；实现前运行按预期在 `MessageGovernancePanel` 缺少 `aria-hidden="true"` 处 FAIL；实现后 `npm.cmd --prefix web run test:command-center` **129/129 PASS**（0 FAIL / 0 SKIP）、`typecheck`、`lint` 与隔离临时目录生产 Vite build（`22.37s`）全部退出 0；同步复核 `tools/skillregistry -check`（54 skills）、`tools/dependencyreport -check`（184 modules）、`tools/teamtemplate`（3 templates）与 `sdk/conformance/runner`（`typescript_steps:8`、`python_steps:8`、`idempotent:true`）全部 PASS（`docs/testing.md` §3.56）。
- **未验证**：本组纯前端/文档/测试改动尚待提交并推送触发远程同 SHA 四流验收；未重跑全仓 Go 测试与本机 Chromium DOM 断言；实体设备、屏幕阅读器、原始 ZIP、低权限隔离与外部部署门禁仍开放。

## 3.66 设备投递指针的应用内精确任务跳转（2026-12-06）

- **完成（Web/PWA 只读导航，基于 `b3d42149`）**：`web/src/lib/command-center-device-navigation.ts` 的 `deliveryTaskPointerForView` 只接受当前已提交的设备查询代次、同工作区/设备、`side_effects:false` 与精确指针 ID，从结构化 `project_id`/`task_id` 提取目的地；不执行 `path` 或 `actions`。`DevicePanel` 在可见的成功读取中提供具名 Open task 按钮，切换设备、刷新、变更设备或确认时即时废弃旧打开代次。打开与显式确认完全独立，不触发审批、接管或其他写操作。
- **范围、刷新与焦点**：复用 `createWorkspaceProjectLoads().beginDelivery` 原工作区/项目 ID 检查，重新读取双目录；找不到工作区/项目时明确空选中并聚焦具名项目区域。成功时只将经目录确认的 `taskID` 委托给新 `LiveProject` 的 `createProjectTaskViewLoads(initialTaskID)`，在当前任务图确认前不默认选任务、不读任务专属数据。找到精确任务后聚焦具名详情，找不到时聚焦任务图和不可用通知且不替换为首条任务。指针版本不替代最新任务状态/版本与现有平台授权。无 API/schema/治理不变量变更。
- **实测证据**：先写七项回归并运行，旧代码 7/7 按预期 FAIL；实现后 `web/tests/command-center-a11y.test.mjs` 七项全部 PASS，`npm.cmd --prefix web run test:command-center` **136/136 PASS**（0 FAIL / 0 SKIP），typecheck、lint、隔离生产与响应式 Vite build、`go test -c ... ./internal/commandcenter/browsertest` 全部退出 0（测试名与命令见 `docs/testing.md` §3.57）。保留原 `?staleAttention=1`/`?staleNotification=1`，新增合成 `?staleDelivery=1`，扩充 `TestCommandCenterResponsivePanelsInBrowser` 全三视口的键盘打开、最新目录/任务图、不可用目标、零写入断言。
- **远程同 SHA 四流实测（提交 `8d74c9b1`）与仍未验证边界**：提交 `8d74c9b11834eb0ac9990b6c53bca959de62a677ff3ae0e98413e3375c0f4628` 推送至 `agent-organization-os/main` 后，GitHub REST 实测四流均为 `push` / attempt `1` / `completed | success`：`Build` `47623248277`（5 个必需 job 全成功，产物 `command-center-race-evidence` `15977105365` `33,585` 字节）、`sdk-conformance` `47623248156`、`Command Center browser acceptance` `47623248130`（`rendered-viewports` `145998876793` 完成含 `?staleDelivery=1` 的 390/768/1280 真实 Chromium 渲染验收，产物 `command-center-browser-evidence` `15976322914` `939` 字节）与 `dependency-audit` `47623248191`；[check-command-center-release-metadata.mjs](web/scripts/check-command-center-release-metadata.mjs) 返回 `openagent.release-metadata/v2`、`metadata_consistent: true`、`artifact_contents_verified: false`。实体设备/辅助技术、原始 ZIP、低权限隔离、外部部署和原生端范围等门禁保持开放，FR-045 与可访问性仍为进行中。

## 3.67 PWA 安装壳的键盘焦点、状态播报与地址访问（2026-12-06）

- **完成（Web/PWA 展示层，基于 `8d74c9b1`）**：将 `CommandCenterAppPage` 的安装壳提取到 `web/src/lib/command-center-app-shell.tsx`，继续使用现有宿主会话、固定 `commandCenterLaunchURL` 与单次 `commandCenterInstallPrompt`。已捕获的安装按钮在 prompting/accepted/dismissed/installed/failed 状态保持同一可聚焦控件，`aria-disabled`、处理函数和原控制器共同阻止重复请求，不主动抢焦；不可用或非安全上下文仍不给出可执行安装动作。安装、网络、复制使用持续存在的 `role="status" aria-live="polite" aria-atomic="true"` 区域，网络提示不宣称后端健康；安装说明以 `aria-controls` 绑定同一可隐藏区域，手动地址只读、聚焦可选中、手机高度 44px，装饰图标隐藏且保留工作台首个 `h1`。无新依赖、schema、业务 API、授权或治理写面变化。
- **测试先行与本地证据**：新增 `web/tests/command-center-app.test.mjs` 三项具名 SSR/接线回归，实现前 3/3 按预期 FAIL；实现后 app 专项 9/9 与 Web 全套 **139/139 PASS**（0 FAIL / 0 SKIP，`49.274s`），typecheck、lint、隔离生产和响应式夹具 Vite build 与浏览器测试编译通过；宿主 `TestCommandCenterManifestStaticContentType`、`TestCommandCenterEmbeddedWebAppAssets` 两项及六个子场景均 PASS（`docs/testing.md` §3.58）。
- **扩展浏览器矩阵与实际失败证据**：`?appShell=1` 复用正式安装壳与合成单次 offer、离线/在线、剪贴板失败/成功；保留三个旧指针旗标和所有既有断言，新增三视口键盘焦点、live region 同一节点、手动地址选中和手机触控尺寸。实跑 `TestCommandCenterResponsivePanelsInBrowser` 时，夹具构建、HTTP 预检、独立 Chromium 启动已完成，390px 在 `page.Navigate` 超时（35.01s），768px 同处取消（35.63s），1280px `EmulateViewport` 取消（0.00s）；包 `84.359s`、Go 退出 1，原证据解析器也退出 1（据实际 JSON 事件）。未进入新增 DOM 断言，不能据此声称渲染通过或判定逻辑断言失败；未修改验收超时、跳过规则或证据门禁。
- **未验证**：新候选远端同 SHA 四流仍待验收，本机 GitHub CLI 查询因未登录明确失败；实际 OS 安装、实体设备、辅助技术、原始 ZIP、低权限隔离及外部运行时门禁均保持开放。FR-045 与可访问性仍为进行中。

## 3.68 `TokenPanel` 审计查询绑定与 `CapabilityDiagnosticsPanel` 冲突检查取消/播报（2026-12-06）

- **完成（Web 只读视图状态与无障碍一致性，基于 `8d74c9b1`）**：
  - 在 `web/src/pages/CommandCenterPage.tsx` 新增并导出 `tokenAuditViewForQuery`：`TokenPanel` 将 MCP 审计结果绑定到当前 `(organization, workspace.id, tool, outcome, limit)` 查询键与请求时冻结的 `filterSnapshot`，修改筛选条件后立即退出旧结果/禁止导出失配 `{filter, calls}` JSON；同时为 `Backend.mcpCalls` 接入 `AbortController`（重查/切换工作区/卸载即中止）、独立 `auditView.status === "error"` 错误提示（不再覆盖令牌 CRUD 错误）以及 `<p role="status" aria-live="polite">Loading MCP audit…</p>` 播报。
  - 为 `CapabilityDiagnosticsPanel` 的 `runConflictCheck` 接入 `AbortController`（传入 `Backend.diagnoseProjectConflicts(..., controller.signal)`，切换项目/组织或卸载时中止并重置冲突状态），并以 `<p role="status" aria-live="polite">` 播报 `Checking conflicts…` 与诊断结果摘要。
  - 不改变任何 API、权限、schema 或九条治理不变量。
- **测试先行与全链路校验**：在 `web/tests/command-center-a11y.test.mjs` 新增 `TokenPanel binds MCP audit results and JSON exports to the loaded filter with polite loading announcements` 与 `CapabilityDiagnosticsPanel cancels in-flight conflict checks on unmount or scope change and announces progress`；实现前运行 2/2 按预期 FAIL；实现后 `npm.cmd --prefix web run test:command-center` **141/141 PASS**（0 FAIL / 0 SKIP，`47.506s`，含 §3.67 三项 PWA 壳用例），`typecheck`、`lint`、隔离临时目录 Vite 生产与夹具构建、`go vet ./internal/commandcenter/browsertest`、`go test -c ... ./internal/commandcenter/browsertest`、`routers`/`embedsupport` 静态资源定向测试、`gofmt -l` 与 `git diff --check` 全部退出 0（`docs/testing.md` §3.59）。
- **未验证**：本次与 §3.67 合入的新工作树尚待提交推送并取得新候选同 SHA 远程四流 CI 复验；本机未重跑全仓 Go `skipCi` / `-race` 与 Chromium DOM 渲染，实体设备/屏幕阅读器、原始 ZIP、低权限隔离与外部部署门禁仍开放。

## 3.69 `8d74c9b1` 远程同 SHA 证据复算与 `e8f39dec` 候选回归（2026-12-06）

- **远程证据闭环（仅 `8d74c9b1`）**：通过授权 GitHub 读取接口获取目标 `XuShan-Lyann/Agent-Organization-OS/main` 完整 SHA `8d74c9b11834eb0ac9990b6c53bca959de62a677ff3ae0e98413e3375c0f4628` 的实际 REST run、完整 latest-attempt job 页面及 artifact 页面。四流均 push/attempt 1/`completed | success`：Build `47623248277`、sdk-conformance `47623248156`、Command Center browser acceptance `47623248130`、dependency-audit `47623248191`。现有 `check-command-center-release-metadata.mjs` 实际输出 `metadata_consistent:true`、`artifact_contents_verified:false`，依赖审计许可矩阵、govulncheck 与 allowlist 必需步骤均成功。独立读取真实 race/browser job 日志并复用已检视的 `projectRunnerLog` 纯函数脱敏投影、再执行原三个验证器，得到 **28/28 必需 race、440 总测试 PASS、1 个规定的 Windows-only SKIP、4/4 归档集成场景、390/768/1280 三视口 PASS**（详见 `docs/testing.md` §3.60）。
- **原始归档仍未闭环**：两份实际远端 ZIP 的 ID、字节数、SHA-256、来源 run/repository/branch/SHA 已获取，GitHub 下载接口返回文件引用，但本机经正常下载路径传输两者均报 `HttpRequestException`。不把远端声明摘要或 runner 日志投影当原始 ZIP 字节证据，不写入临时签名下载地址，不宣称合并验收报告或来源真实性已验证。
- **本地候选身份**：PWA、MCP 审计和冲突诊断展示增量已收录于 `e8f39decacaf33dffc0aa58d10f5e36ea399f65d2f2557542641a06c91c3faf7`。Web 全套回归开始/结束及提交后干净工作树的 1349 个 tracked/non-ignored 文件内容指纹均为 `9d87df0b21f2ab37d01231ea9648f3741677597f305cd05f1554cf13aadb4f2a`（18,422,408 bytes），故该 Web 证据对应此提交内容。早期 Go/SDK 检查期间观察到并行 Web/文档增量，未将初始整树指纹等同最终提交；两提交间无 Go 生产代码或 SDK 代码变化。
- **本地回归**：`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia`、全仓 CI 子集 `go test -json -vet=off ./... -tags skipCi -count=1 -p 1` 全部退出 0（872 个测试 PASS 事件、31 个有测试包成功、27 个无测试文件包单列、1 个具名 SKIP：`TestGetVersionInfoReturnsDisplayVersionWhenGitIsAvailable`，复跑确认 Git 库不支持 `objectformat`，不计为通过）；Web **141/141 PASS**、typecheck/lint、独立生产/夹具构建及 manifest/双 PNG/专用应用 chunk 检查通过；desktop/mobile 各 2/2、TS SDK 24/24 与类型检查、离线 npm tarball 1/1、Python 3.12 SDK 37/37、8+8 SDK loopback、54 Skills/184 模块许可矩阵/3 团队模板、具名归档集成四场景及原解析器全部 PASS。
- **新候选远端进展**：本轮后续查询确认远端 main 已推进 `e8f39dec`；实际 push/attempt 1 同 SHA 的 `sdk-conformance` `47626132521`、`Command Center browser acceptance` `47626132550`、`dependency-audit` `47626132522` 均 `success`，Build `47626132467` 在查询时 `in_progress`（Linux `Command Center concurrency tests` 与 `Windows smoke` 执行中）。Python 最低版/3.12 及离线 wheel 步骤已在 SDK workflow 成功；对新 browser Job `146007881444` 的真实日志复用脱敏投影和两个原解析器，4/4 归档场景及 390/768/1280 三视口 **PASS**，覆盖新 `appShell=1` 夹具断言，区别于此前本机导航失败。完整四流 v2 对账仍须等待 Build 终态。
- **仍开放**：`e8f39dec` 的 Build 终态、完整四流同 SHA v2、原始 ZIP 本地字节核验，以及真实 OS 安装、实体设备/辅助技术、低权限隔离与外部部署。Python 本机缺少声明的 wheel 构建后端 `setuptools`，未新增依赖或声称本地 wheel 通过；远端 SDK wheel 已成功。仅新增验证证据文档，不改业务 API、schema、治理约束或 CI 门禁。

## 3.70 阶段 7 高阶治理写面、矩阵分工、跨 Harness 交接与 IDE 工作台落地（schema v35，2026-12-06）

- **P7-1（FR-025 运行期动态依赖，`1852d8d3`）**：将 `POST /v1/projects/{project}/tasks/{task}/dependencies` 暴露至 `HostRoutes()`，新增 `Backend.updateTaskDependencies` 与 `web/src/lib/command-center-runtime-dependencies.ts`，在 `TaskIntervention` 为未分配的 `ready`/`blocked` 任务提供运行期依赖编辑器，写入前强制全图 DAG 环检测与条件门可满足性重算。
- **P7-2 & 矩阵组织（schema v33–v34，`f3f06ea8` + `4d68b76d`）**：新增 `org_learning.go`（`cc_org_proposal`），支持基于 `openagent.capability-stats/v1` 的受控组织学习提案与所有者显式审批（批准时同事务复用 `authorizeTenantPolicyWriteTx` / `upsertTenantPolicyTx` / `applyRoleUpdateTx`）；开放 `GET/POST /v1/workspaces/{workspace}/policies`、`.../proposals`、`.../proposals/{proposal}/decide` 至 REST、`HostRoutes()` 与 Web `WorkspaceGovernancePanel`。同步落地 schema v34 `team_matrix.go`（`cc_team`、`cc_team_assignment`）非授权规划矩阵、`GET /v1/workspaces/{workspace}/team-matrix` 与 `POST /v1/workspaces/{workspace}/teams*` 路由，并对早期 v17 合成库迁移补充 `tableExists(tx, "cc_agent_identity")` 前置守护（`4d68b76d`）。
- **P7-3（受控跨 Harness 执行交接，schema v35，`862702be`）**：新增 `harness_handoff.go`（`cc_harness_handoff`），要求人类写入权限、`session_control_lease` 单写者校验（持有锁时必须匹配 `control_lease_id` 且交接后清空）、目标角色与目标 Adapter 健康/白名单校验、在途执行同事务取消并提交后发送信号，仅记录客观 `RecoveryEvidencePoint`（拒绝传入 `context_text`/`file_snapshot`/`agent_claim_in_objective`），接入 REST、`HostRoutes()`、`CommandCenterBackend.ts` 与 `TaskIntervention`。
  - 2026-12-27 复验补注。当前 `HandoffExecution` 会在交接前检查执行是否已终止。存在运行中或未确认终止的执行时返回 `ErrBusy`。先显式取消并确认退出，再交接。早期关于自动停止在途执行的描述不适用于本工作树。
- **P7-4（FR-005 IDE 多面板工作台，`5e9dfc49`）**：新增只读 `GET /v1/projects/{project}/ide-workspace`（`ide_workbench.go`，`side_effects:false`）及 `HostRoutes()` 与 `web/src/lib/command-center-ide-workbench.tsx`（挂载为 `Dashboard` 中 `IDE Workspace` 分区），整合 Context & DAG、Scoped files & artifacts（仅项目级 `cc_artifact_content` 元数据，禁止任意宿主机路径）、Session transcript 与 Runtime console（剥离凭证引用并遵守脱敏）。
- **最终代码后回归结果（`4d68b76d`）**：`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia` 与 `go test -json -vet=off ./... -tags skipCi -count=1 -p 1` 均退出 0（**887 PASS / 0 FAIL / 31 pkg ok / 27 no-test / 1 SKIP**，仅 `TestGetVersionInfoReturnsDisplayVersionWhenGitIsAvailable`）；`go run ./sdk/conformance/runner`（`typescript_steps:8, python_steps:8, idempotent:true`）、Web **150/150 PASS** + `typecheck` + `lint` + 隔离 Vite 生产与响应式夹具构建 + `browsertest` `go vet` 与 `go test -c` 编译、`clients/desktop` 2/2 + `typecheck`、`clients/mobile` 2/2 + `typecheck`、`sdk/typescript` 24/24 + `typecheck`、`sdk/python` 37/37 全部通过（详见 `docs/testing.md` §3.61）。
- **仍开放发布门禁**：新提交序列推送后的目标分支同 SHA 四流远程 CI（Linux `-race`、Python wheel、真实 390/768/1280 Chromium 渲染、dependency-audit）、原始 ZIP 校验、低权限 OS/容器/SSH 隔离、真实外部 OTLP/Connector 部署与实机辅助技术验收仍开放。

## 3.71 `7cab1030` 390px 响应式收口与同 SHA 四流远程全绿验证（2026-12-06）

- **问题发现与修复（`7cab1030`）**：`8ce7c5d3` 推送后，`Command Center browser acceptance`（`47632073707`）在 `Render all three browser viewports (integration layer)` 失败；本地通过 `CHROME_PATH` 指定 `msedge.exe` 复现（`browsertest` `13.24s`：`768px`/`1280px` PASS，`390px` 在 `settings` 视图 `291/299/304` 行触发 `scrollWidth > clientWidth + 1`）。原因为 `WorkspaceGovernancePanel` 内 CSS Grid 与 `<label>`/`<select>` 缺少 `min-w-0` 导致窄屏横向溢出，且只读夹具未桩定阶段 7 的 `/policies`、`/proposals`、`/ide-workspace`。补齐 [CommandCenterPage.tsx](web/src/pages/CommandCenterPage.tsx) 与 [command-center-ide-workbench.tsx](web/src/lib/command-center-ide-workbench.tsx) `min-w-0` 约束及 [command-center-responsive-fixture.ts](web/tests/command-center-responsive-fixture.ts) 夹具桩点后，本机真实 Edge 重跑 `TestCommandCenterResponsivePanelsInBrowser` **390/768/1280 三视口全 PASS**（`13.66s`），Web **150/150 PASS**、`typecheck`、`lint` 与 `git diff --check` 全部退出 0。
- **远程同 SHA 四流全绿（`7cab1030520a25c92b1d713db7b7b7843f21600be3eb638df4db49627fe72a60`）**：推送至 `XuShan-Lyann/Agent-Organization-OS/main` 后，四条必需工作流在同 SHA、push、attempt 1 全部 `completed / success`：`Build`（`47633383874`，含 Linux `-race` `Running Go tests` `146030855011`、`Windows smoke` `146030855161`、`Front-end` `146033295461`、`Back-end` `146033295442`、`Go-Linter` `146033295439`）、`sdk-conformance`（`47633383839`）、`Command Center browser acceptance`（`47633383902`，`rendered-viewports` `146030854885`）、`dependency-audit`（`47633383849`）。经 `web/scripts/check-command-center-release-metadata.mjs` 实测校验输出 `schema: "openagent.release-metadata/v2"`、`metadata_consistent: true`、`artifact_contents_verified: false`（两份远端归档元数据：`command-center-race-evidence` `15981217117` / `34617` bytes / `sha256:ef82c2956dec89f2a20966f210379bb70f7f233ab1b08f40aab36fa9f73d5b8b`，`command-center-browser-evidence` `15980806778` / `1026` bytes / `sha256:33475a8339cdffc4c3c0c9133209caa9939ffc466560f9801382ca0569e6546a`）。
- **仍开放外部门禁**：本机未下载并按字节核验上述两份远端 ZIP（`artifact_contents_verified: false`）；真实设备/屏幕阅读器辅助技术、低权限 OS/容器/SSH 宿主隔离、外部 OTLP/Connector 部署与实模评估门禁仍开放。

## 3.72 `500eb5cc` 远程核验与 Web 矩阵分工面板补全（2026-12-06）

- **`500eb5cc` 远程同 SHA 四流全绿**：文档提交 `500eb5ccc569867ef7dc8c2ab96ed397b65f36b4951189e577c16bc47c043aba` 在 `XuShan-Lyann/Agent-Organization-OS/main` 四流均 `completed / success`（`Build` `47634839053`、`sdk-conformance` `47634839048`、`Command Center browser acceptance` `47634839079`、`dependency-audit` `47634839047`）；`check-command-center-release-metadata.mjs` 核验输出 `schema: "openagent.release-metadata/v2"`、`metadata_consistent: true`、`artifact_contents_verified: false`。
- **Web `TeamMatrixPanel` 闭环（FR-025）**：补全 [command-center.ts](web/src/lib/command-center.ts) 矩阵类型与 `TEAM_MATRIX_AUTHORITY`、[CommandCenterBackend.ts](web/src/backend/CommandCenterBackend.ts) `workspaceAgents` / `teamMatrix` / `createTeam` / `updateTeam` / `setTeamAssignment` 严格校验客户端，新增 [command-center-team-matrix.tsx](web/src/lib/command-center-team-matrix.tsx) 挂载至 [CommandCenterPage.tsx](web/src/pages/CommandCenterPage.tsx) 设置分区并更新 [command-center-responsive-fixture.ts](web/tests/command-center-responsive-fixture.ts) 只读桩点。修改后实测 Web **152/152 PASS**、`typecheck`、`lint`、生产与夹具 Vite 构建、以及本机 Edge `TestCommandCenterResponsivePanelsInBrowser` **390/768/1280 全 PASS**（`13.70s`）；新提交待推送后由目标分支四流远程复验，原始 ZIP 字节校验与外部隔离/真机/实模门禁仍开放。

## 3.73 `f0cb84bc` 远程核验与阶段 7 填充夹具及 IDE 多面板三视口实测（2026-12-06）

- **`f0cb84bc` 远程同 SHA 四流全绿**：提交 `f0cb84bc2c95ac3f1588a483f646d43bb8d524972732cf8c835bb6ba43f59012` 在 `XuShan-Lyann/Agent-Organization-OS/main` 四流均为 `push` / attempt `1` / `completed | success`（`Build` `47638071051`、`sdk-conformance` `47638071199`、`Command Center browser acceptance` `47638071228`、`dependency-audit` `47638071027`）；`check-command-center-release-metadata.mjs` 实测输出 `schema: "openagent.release-metadata/v2"`、`metadata_consistent: true`、`artifact_contents_verified: false`（`command-center-race-evidence` `15983057377` / `35152` bytes / `sha256:19cef9804850826ecd3af906d69376c44a5885c1f267165c0ec735a510d6cf89`，`command-center-browser-evidence` `15982890848` / `1037` bytes / `sha256:bd7c7d05466bb2870714ad308b03c2088f49b59f95449bf5c6f405c3570aa076`）。
- **阶段 7 填充夹具与浏览器三视口覆盖**：在 [command-center-a11y.test.mjs](web/tests/command-center-a11y.test.mjs) 先新增 `responsive fixture serves populated Phase 7 governance, team matrix, and IDE workspace records and stays read-only`（实现前按预期 FAIL `0 !== 1`）；随后在 [command-center-responsive-fixture.ts](web/tests/command-center-responsive-fixture.ts) 填充只读合成 `tenantPolicies`（`cap-create`）、`orgProposals`（`prop-cap-1`）及 `ide-workspace` 四栏数据（64 位 SHA-256 产物 `ideArtifacts`、适配器 `mock-local`、执行记录 `exec-1` 与跨 Harness 交接检查点 `handoff-1`），为 [command-center-ide-workbench.tsx](web/src/lib/command-center-ide-workbench.tsx) 补充 `min-w-0` / `break-all` / `flex-wrap` 窄屏防溢出约束，并扩展 [responsive_test.go](internal/commandcenter/browsertest/responsive_test.go) 在 390/768/1280 实测 `IDE Workspace` 四栏与面板过滤及 `Settings` 下 `TeamMatrixPanel`/`WorkspaceGovernancePanel` 渲染与零横向溢出。
- **本地实测与待验证边界**：Web **153/153 PASS**（`13.73s`，0 FAIL / 0 SKIP）、`typecheck`、`lint`、临时目录生产与夹具 Vite 构建、`gofmt`、`go vet ./internal/commandcenter/browsertest`、`git diff --check` 全退出 0；本机 Edge（`BypassSandbox` 启动，沙箱内曾报 `start independent Chromium session: context canceled`）实跑 `TestCommandCenterResponsivePanelsInBrowser` **390/768/1280 全 PASS**（`12.77s`，包 `12.988s`）并通过 `check-command-center-browser-evidence.mjs` 校验。新提交待推送由目标分支四流远程复验，原始 ZIP 字节核验、低权限 OS/容器/SSH 隔离、真实设备/屏幕阅读器与实模评估门禁仍开放。

## 3.74 `5b0337aa` 远程核验与 FR-054 / FR-045 收口（2026-12-06）

- **`5b0337aa` 远程同 SHA 四流全绿**：提交 `5b0337aa6bf82aa548eeb8539c083c888ec8971eda31037a64c85bb2d9a7e415` 在 `XuShan-Lyann/Agent-Organization-OS/main` 四流均为 `push` / attempt `1` / `completed | success`（`Build` `47643333697`、`sdk-conformance` `47643333682`、`Command Center browser acceptance` `47643333699`、`dependency-audit` `47643333644`）；`check-command-center-release-metadata.mjs` 实测输出 `schema: "openagent.release-metadata/v2"`、`metadata_consistent: true`、`artifact_contents_verified: false`（`command-center-race-evidence` `15985645836` / `34540` bytes / `sha256:b79cfa9a5f7a9af2a1b4d5648dcd2bb47b91fda61623c34b574c3b97e6a2fd1a`，`command-center-browser-evidence` `15984553127` / `1038` bytes / `sha256:9f91d52d8b2b194eaf74ec0d747ec75e4a6692790c0e32602e9c24923770be29`）。
- **FR-054 `artifact.publish` 策略点与后台自动恢复定时调度**：
  - 在 [policy_engine.go](internal/commandcenter/policy_engine.go) 新增 `PolicyActionArtifactPublish`（`"artifact.publish"`，与 Web `CommandCenterPage.tsx` / `command-center.ts` 对齐），在 `Store.SubmitResult`（[store.go](internal/commandcenter/store.go)）评估 `deny`/`MaxBudgetCents`/`MaxRatePerMinute`，并在 `Store.AttachArtifactContent`（[artifact_content.go](internal/commandcenter/artifact_content.go)）以 `SkipRate: true` 评估 `deny`/`MaxBudgetCents`（避免同一产物上传重复耗尽发布速率限额）。
  - 新增 [auto_recovery.go](internal/commandcenter/auto_recovery.go)（`ReconcileAutoRecoveryOnce` 与 `StartAutoRecovery`，接入 [controllers/commandcenter.go](controllers/commandcenter.go) 启停生命周期）：在 `platform:state-machine` 权限下清理已到期 `quota_deferred` 任务冷却时间（`task.cooldown_elapsed`，保留单次重试豁免至 `Claim`）并重排队有界 `idempotent` `failed_retryable` 任务（`task.auto_retried`）；严格跳过 `control_owner != ""` 人工接管任务、非 `active` 工作区/项目、运行中执行及过期租约（保留 `RecoverExpired` 人工恢复不变量）。无 schema 变更，九条不变量全保留。
- **FR-045 v1 Web/PWA 交付范围决策**：新增 [ADR-0036](docs/adr/0036-web-pwa-delivery-scope.md) 并登记于 [docs/adr/README.md](docs/adr/README.md) 与 [ROADMAP.md](ROADMAP.md)，正式确认 v1 交互界面仅交付 Web/PWA（共用 `/v1/` API、权限模型与跨设备投递指针），`clients/desktop` 与 `clients/mobile` 作为零依赖 TypeScript 共享 API/深链接骨架保留，不打包原生壳；关闭 `ROADMAP.md` 门禁 #1。
- **本地实测与待验证边界**：先写后测 `TestTenantPolicyArtifactPublishDenyBudgetAndRateLimit` 与 `TestAutoRecoverySchedulerCooldownRetryableHandoffAndLifecycleSafety` 等 6/6 PASS（`15.611s`）；`gofmt -w`、`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia`、全仓 `go test -json -vet=off ./... -tags skipCi -count=1 -p 1`（**889 PASS / 0 FAIL / 31 pkg ok / 27 no-test / 1 环境 SKIP**：`util:TestGetVersionInfoReturnsDisplayVersionWhenGitIsAvailable`，`internal/commandcenter` `173.885s`、`routers` `12.803s`、`sdk/adapter` `10.451s`、`tools/ccrelease-evidence` `0.978s`）、`go run ./sdk/conformance/runner`（`typescript_steps:8, python_steps:8, idempotent:true`）、Web **153/153 PASS**（`14.25s`）及 `clients/desktop`（2/2 + `tsc`）、`clients/mobile`（2/2 + `tsc`）全部退出 0。新提交待推送由目标分支四流远程复验（含 Linux `-race`），原始 ZIP 字节核验、`FR-051` 低权限 OS/容器/SSH 隔离、真机/屏幕阅读器与实模评估门禁仍开放。

## 3.75 `dc6345f6` 浏览器偶发点击竞态定位与稳定性修复（2026-12-06）

- **`dc6345f6` 远程运行观测**：推送 `dc6345f6328ad1cb20f41dad60297565142b4c1c11189da4d1c7d7c9a580f692` 后，`Build`（`47649025722`，含 Linux `-race` 等 5 个必需 job）、`sdk-conformance`（`47649025698`）与 `dependency-audit`（`47649025669`）均 `completed / success`；`Command Center browser acceptance`（`47649025668`，Job `146080561197`）在 `Render all three browser viewports` 失败（`19s`）。
- **根因复现与修复**：本机 Edge 连续复跑 `TestCommandCenterResponsivePanelsInBrowser -count=2` 复现该偶发超时（分别在 `responsive_test.go:285` 与 `:279`）：`IDE Workspace` 等分区切换/展开时引起页面高度重排，使 `chromedp.Click` 鼠标坐标偶发点空。将 [responsive_test.go](internal/commandcenter/browsertest/responsive_test.go) 中 `IDE Workspace`/`Replay`/`Observability`/`Settings` 切换及 `IDE panel filter` 按钮激活统一改为 `WaitVisible + Focus + KeyEvent(kb.Enter)` 键盘触发。
- **修复后压测**：`gofmt -w`、`go vet ./internal/commandcenter/browsertest` 与本机 Edge `TestCommandCenterResponsivePanelsInBrowser -count=5`（5 轮共 15 次视口）**5/5 全部 PASS**（总耗时 `69.080s`）。待推送触发新候选同 SHA 四流远程复验。

## 3.76 `647c091d` 远程核验与 FR-051 强隔离容器运行时接线（2026-12-06）

- **`647c091d` 远程同 SHA 四流全绿**：提交 `647c091d0de1c6a001948fbd8963396383acd4c9c759ba137bc37c3ea553f306` 在 `XuShan-Lyann/Agent-Organization-OS/main` 四流均为 `push` / attempt `1` / `completed | success`（`Build` `47652515071`、`sdk-conformance` `47652515072`、`Command Center browser acceptance` `47652514972`、`dependency-audit` `47652515033`）；`check-command-center-release-metadata.mjs` 实测输出 `schema: "openagent.release-metadata/v2"`、`metadata_consistent: true`、`artifact_contents_verified: false`（`command-center-race-evidence` `15989287103` / `34865` bytes / `sha256:e2ba92f629ee0bcba3e827af3eee1d6722e69c12d9357fe1809ad56be0bbd4db`，`command-center-browser-evidence` `15989016163` / `1023` bytes / `sha256:a31f97a89d8557a937ea262d26254c361bedf78a67ae073574bef5d50df5e3d6`）。
- **FR-051 强隔离容器运行时接入**：新增 [runtime_container.go](internal/commandcenter/runtime_container.go)（`ContainerRuntimeConfig`、`Store.SetContainerRuntime`、`buildContainerRunArgs`），接入 [store.go](internal/commandcenter/store.go)、[runtime_types.go](internal/commandcenter/runtime_types.go)、[runtime_store.go](internal/commandcenter/runtime_store.go)、[runtime_local.go](internal/commandcenter/runtime_local.go)、[cli_contract.go](internal/commandcenter/cli_contract.go) 与 [controllers/commandcenter.go](controllers/commandcenter.go)（可选读取 `commandCenterContainerRuntime`）。仅允许经过校验的绝对路径 `docker`/`podman` 可执行文件（禁止相对路径、非白名单二进制或凭证目录重叠）；未配置容器运行时时 `IsolationContainer` 注册与执行继续 fail-closed 返回 `ErrUnsupported`；配置后强制 `--rm --read-only --cap-drop=ALL --security-opt=no-new-privileges --network=<none|bridge> --user <uid>:<gid> --tmpfs /tmp:rw,noexec,nosuid,size=64m` 与隔离 `runtime_home` 挂载及可选 `--memory`。
- **本地实测与待验证边界**：先写后测 `os_isolation_test.go` 三项（含合成 `podman` 可执行文件端到端 `TestContainerIsolationCommandAndExecutionHardening`）**3/3 PASS**（`15.203s`）；同步合并执行跨 Store 执行终止确认（**schema v36**，[execution_termination.go](internal/commandcenter/execution_termination.go) `termination_confirmed` 与 `watchExecutionCancellation`、`auto_recovery_test.go`、`review_regression_test.go` `termination_confirmed=1` 夹具对齐，以及 Web 策略/提案/团队矩阵校验收口）。最终树实测：`gofmt -w`、`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia`、`go run ./sdk/conformance/runner`（`typescript_steps:8, python_steps:8, idempotent:true`）、Web **155/155 PASS**（`25.00s`）+ `typecheck` + `lint`、本机 Edge `TestCommandCenterResponsivePanelsInBrowser` **390/768/1280 PASS**（`14.26s`）与全仓 `go test -json -vet=off ./... -tags skipCi -count=1 -p 1`（**899 PASS / 0 FAIL / 31 pkg ok / 27 no-test / 1 SKIP**：`util:TestGetVersionInfoReturnsDisplayVersionWhenGitIsAvailable`，`internal/commandcenter` `148.96s`、`routers` `3.899s`）全部退出 0。新提交待推送由目标分支四流远程复验（含 Linux `-race`），原始 ZIP、真实 Linux 宿主容器/OS UID 隔离及真实 SSH 联调、真机/屏幕阅读器与实模评估门禁仍开放。

## 3.77 阶段 7 代码审查修复（2026-12-06）

- **租户治理**：普通保存和组织提案共用作用域不可变的策略更新规则。Web 接受服务端省略的零值限额，支持按当前版本编辑、启用或停用策略，并在审批前展示将被应用的策略或角色字段。作用域回归见 `TestTenantPolicyScopeIsImmutable`。
- **执行恢复和交接**：schema v36 持久化执行终止确认，共用数据库的实例依据同一记录决定任务能否重试和重新认领。执行响应以 `termination_unconfirmed` 标出未确认状态。重新发起远程取消时可以补查签名终态记录，历史或断连执行缺少可靠终止证据时继续阻止重试。自动重试审计保留脱敏失败原因。回归见 `TestAutoRecoveryWaitsForDurableTerminationAcrossStores`、`TestAutoRecoveryRetainsRedactedAttemptFailure` 和 `TestRemoteCancellationAcknowledgmentDoesNotReleaseExecution`。跨 Harness 交接要求目标 Agent 已绑定运行时，且选定适配器属于其允许列表，见 `TestHarnessHandoffRequiresTargetRuntimeBinding`。
- **团队矩阵**：归档或取消后矩阵记录保持只读，暂停期间仍可退出分工。Web 在角色目录更新后刷新矩阵，终态隐藏退出操作。生命周期回归见 `TestTeamMatrixTerminalLifecycleKeepsAssignmentsReadOnly`。
- **容器执行补充（2026-12-07）**：OCI 客户端启动后，取消、超时或运行时异常可使客户端退出而容器终态仍未确认。此类执行继续标记 `termination_unconfirmed`，阻止重新认领和重试。容器内命令正常返回退出码时仍按原有规则处理。回归见 `TestContainerExecutionTerminationRequiresNormalAttachedExit`。
- **Linux 容器注册补充（2026-12-07）**：已通过隔离校验的容器配置可在 Linux 声明 `MemoryLimitBytes`，由 OCI CLI 的 `--memory` 执行上限。普通本地进程的 Windows 专用内存和 CPU 配额规则继续适用。回归见 `TestContainerIsolationCommandAndExecutionHardening`。

## 3.78 阶段 7 只读治理与 IDE 投影在 MCP / `ccctl` / SDK / Conformance 对齐（2026-12-07）

- **MCP 与 `ccctl` CLI 对齐（零 schema 变更、零新写面）**：在 [mcp.go](internal/commandcenter/mcp.go) 新增五个受 `ScopeRead` 约束的只读工具（受治理 MCP 工具由 16 扩至 **21**：19 只读 + 2 写）：`ide_workspace.get`（`IDEWorkspace`，支持可选 `task` 过滤与 `projectGuard`）、`team_matrix.get`（`TeamMatrix`）、`policies.list`（`ListTenantPolicies`）、`org_proposals.list`（`OrgProposals`）及 `harness_handoffs.list`（`ListHarnessHandoffs` + `projectGuard`）；所有无参工具强制经 `decodeToolArgs(..., &struct{}{})` 拒绝未知字段。同步在 [client.go](internal/commandcenter/client.go) 新增 `ide-workspace`、`team-matrix`、`policies`、`org-proposals`、`harness-handoffs` 五个 `ccctl` 子命令（复用 `parseNoExtraArgs`），并在 [mcp_test.go](internal/commandcenter/mcp_test.go) 以 `TestMCPPhase7ReadOnlyToolsAndCLI` 覆盖正常读取、空切片/密钥/检查点防泄漏、未知字段/跨工作区审计隔离与零领域事件副作用（MCP/CCCTL 专项 **15/15 PASS**，`13.851s`）。
- **双语言 SDK 与跨语言 Conformance 回环**：在 [sdk/typescript/src/index.ts](sdk/typescript/src/index.ts)（`ideWorkspace`/`teamMatrix`/`policies`/`orgProposals`/`harnessHandoffs`）与 [sdk/python/src/openagent_command_center/__init__.py](sdk/python/src/openagent_command_center/__init__.py)（`ide_workspace`/`team_matrix`/`policies`/`org_proposals`/`harness_handoffs`，保持 Python 3.9+ 类型兼容）新增 fail-closed 客户端方法，校验 `side_effects === false`、`authority === "human_planning_non_authoritative"`、adapter `credential_ref` 脱敏及 handoff checkpoint 禁止快照/租约字段；同步将 5 个新工具纳入 [sdk/conformance/fixtures.json](sdk/conformance/fixtures.json)（18 项 `required_tools`）并在 [live.mjs](sdk/typescript/tests/live.mjs) / [live.py](sdk/python/tests/live.py) 的 `mcp-task-deliverables` 步骤实测调用，保持 8 场景协议输出与零额外领域事件不变。
- **本地实测与待验证边界**：`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia`、全仓 `go test -json -vet=off ./... -tags skipCi -count=1 -p 1`（**907 PASS / 0 FAIL / 31 pkg ok / 27 no-test / 1 SKIP**：`util:TestGetVersionInfoReturnsDisplayVersionWhenGitIsAvailable`，`internal/commandcenter` `130.295s`、`routers` `11.302s`）、TS SDK **25/25 PASS** + `tsc --noEmit` + `test:package`（离线 tarball **1/1 PASS**）、Python 3.12/3.14 SDK **38/38 OK** + 离线 wheel 构建/3.14&3.12 消费（`package_test.py` **1/1 OK**，`55.661s`）、`go test ./sdk/conformance/runner`（PASS，`3.038s`）、`go run ./sdk/conformance/runner`（`typescript_steps:8, python_steps:8, task_count:1, message_count:1, task_version:1, project_events:3, idempotent:true`）、Web **155/155 PASS**（`47.58s`）、`gofumpt v0.12.0 -l` 零差异、`tools/dependencyreport -check`（184 模块 current）、`TestPathGuard`（`8.522s`）、`govulncheck v1.10.0` + `tools/vulnreport`（`3 reachable OSVs`, `gate: PASS`）、本机 Edge `TestCommandCenterResponsivePanelsInBrowser` **390/768/1280 PASS**（`13.38s`，`check-command-center-browser-evidence.mjs` 退出 0）、Windows `-race`（`TestMCP|TestCCCTL` `29.969s`、28 项核心不变量 `67.908s` 均 0 data race）及 `git diff --check` 全部退出 0。新提交尚待推送完成目标分支同 SHA 四流远程 CI（含 Linux `-race`、CI `golangci-lint`、Python 3.9.25 与 wheel、Chromium 三视口渲染及依赖审计），真实 Linux OS/容器/SSH 隔离、原始 ZIP 核验、真机/辅助技术与外部部署门禁仍开放。

## 3.79 FR-051 执行面安全加固：SSH 用户证书认证与容器资源/探针收口（2026-12-07）

- **SSH 用户证书认证与脱敏（零 schema 变更、零新依赖）**：
  - 在 [runtime_types.go](internal/commandcenter/runtime_types.go) `Secret` 新增内存态 `Certificate []byte`（不落库/不进日志）；在 [secrets.go](internal/commandcenter/secrets.go) `DirectorySecretResolver.Resolve` 解析 JSON `certificate` 字段并拒绝无 `private_key` 的孤立证书。
  - 在 [runtime_ssh.go](internal/commandcenter/runtime_ssh.go) `dialSSH` / `sshAuthMethodsAt` 接入 OpenSSH 用户证书认证：强校验 `ssh.UserCert` 类型、`ValidAfter`/`ValidBefore` 时间窗、`ValidPrincipals` 与 Adapter `User` 一致性及 `ssh.NewCertSigner` 密钥绑定（拒绝降级为密码或裸私钥），并在进程内 `ssh.CertChecker` 端到端测试（`TestSSHAdapterCertificateAuthenticationAndValidation`）与解析器测试（`TestDirectorySecretResolverLoadsSSHCertificateAndRejectsOrphanCert`）中全覆盖。
  - 在 [runtime_redaction.go](internal/commandcenter/runtime_redaction.go) 新增 OpenSSH 证书文本脱敏规则（`[REDACTED:ssh_certificate]`，覆盖 `TestExecutionOutputRedactionRules/ssh_user_certificate`）。
- **容器运行时 PID / CPU 限额与探针存活性 fail-closed**：
  - 在 [runtime_container.go](internal/commandcenter/runtime_container.go) 与 [runtime_types.go](internal/commandcenter/runtime_types.go) 固定注入 `--pids-limit=256`，支持 `CpuRatePercent` 映射 `--cpus=<rate>`（在 Linux 容器注册路径与 `MemoryLimitBytes` 一致放行给 OCI 运行时，普通本地进程保持 Windows 专属限制）。
  - 新增 `validateContainerRuntimeBinary` 并接入 [cli_contract.go](internal/commandcenter/cli_contract.go) `probeLocalCLIContract`：当 OCI 二进制缺失或落入凭证拒绝目录时，`CheckAdapterHealth` fail-closed 置为 `HealthUnhealthy`（`TestContainerIsolationCommandAndExecutionHardening`）。
- **本地实测与待验证边界**：先测后写（红灯编译失败后实现）；`gofumpt v0.12.0 -w` / `-l` 零差异；定向 17 项测试 PASS（`14.911s`）；Windows `-race`（`CGO_ENABLED=1 CC=gcc`）专项 PASS（`38.751s`，0 data race）；`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia`、`tools/dependencyreport -check`（184 模块）、`govulncheck v1.10.0` + `tools/vulnreport`（3 reachable OSVs allowlisted, `gate: PASS`）及全仓 `go test -json -vet=off ./... -tags skipCi -count=1 -p 1`（**916 PASS / 0 FAIL / 31 pkg ok / 27 no-test / 1 环境 SKIP**：`util:TestGetVersionInfoReturnsDisplayVersionWhenGitIsAvailable`，`internal/commandcenter` `125.805s`、`routers` `11.147s`）全部退出 0。`FR-051` 保持 **进行中**：真实 Linux 宿主容器守护进程/OS 用户 UID 降权、真实测试 SSH 主机联调及远程同 SHA 四流 CI 仍在发布门禁中。

## 3.80 schema v36 `termination_unconfirmed` 跨 `TaskFacts`、Web 与双语言 SDK 端到端透出（2026-12-07）

- **Go `TaskFacts` 补齐（零 schema 变更）**：在 [types.go](internal/commandcenter/types.go) `HarnessExecutionFact` 新增 `TerminationUnconfirmed bool \`json:"termination_unconfirmed,omitempty"\``，并在 [facts.go](internal/commandcenter/facts.go) `readHarnessEvents` 读取 `termination_confirmed`（`State != ExecutionRunning && termConfirmed == 0` 置 `true`），覆以 [facts_test.go](internal/commandcenter/facts_test.go) `TestTaskFactsSurfacesUnconfirmedExecutionTermination`。
- **TS / Python SDK fail-closed 校验**：在 [sdk/typescript/src/index.ts](sdk/typescript/src/index.ts)（`checkedTaskFacts`/`checkedIDEWorkspace`）与 [sdk/python/src/openagent_command_center/__init__.py](sdk/python/src/openagent_command_center/__init__.py)（`_checked_task_facts`/`_checked_ide_workspace`，显式 `isinstance(..., bool)` 排除 `int`）强制校验 `termination_unconfirmed` 仅可省略或为布尔值，防止协议篡改。
- **Web 校验与可访问告警提示**：在 [command-center.ts](web/src/lib/command-center.ts) 与 [CommandCenterBackend.ts](web/src/backend/CommandCenterBackend.ts) 补齐类型及 fail-closed 布尔校验；在 [command-center-ide-workbench.tsx](web/src/lib/command-center-ide-workbench.tsx) `Runtime console` 渲染 `Termination unconfirmed` 徽章与 `role="status"` 阻断说明（并保留可选 `initialView` 供 SSR 单测），在 [CommandCenterPage.tsx](web/src/pages/CommandCenterPage.tsx) 任务详情 `2. Harness & platform events` 卡片渲染未确认计数与 `role="status"` 告警。
- **本地实测与待验证边界**：`gofumpt -w/-l` 零差异、`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia`、Windows `-race`（`TestTaskFacts*` `12.937s`）、全仓 `go test -json -vet=off ./... -tags skipCi -count=1 -p 1`（**917 PASS / 0 FAIL / 31 pkg ok / 27 no-test / 1 SKIP**，`internal/commandcenter` `123.977s`、`routers` `11.133s`）、Web **156/156 PASS** + `typecheck` + `lint` + 隔离 Vite 生产（`15.31s`）/夹具（`13.76s`）构建、本机 Edge `TestCommandCenterResponsivePanelsInBrowser` **390/768/1280 PASS**（`11.78s`，通过 `check-command-center-browser-evidence.mjs`）、TS SDK **25/25 PASS** + `tsc` + 离线 tarball `test:package`（**1/1 PASS**）、Python 3.12 & 3.14 SDK **38/38 OK**、`go run ./sdk/conformance/runner`（`typescript_steps:8, python_steps:8, idempotent:true`）及 `git diff --check` 全部退出 0。新候选远程同 SHA 四流 CI、Linux `-race`、原始 ZIP 核验、真机/辅助技术及真实 Linux 容器/SSH 隔离门禁仍待闭环。

## 3.81 候选提交 b626b26a 远程同 SHA 四流验收与原始 ZIP 归档字节核验（2026-12-07）

- **同 SHA 四流远程全绿**：已将候选 `b626b26aa53836663bb802e5fa9d9ae983465df2157681999da37df8f3213d39`（覆盖 `352a6ffb`、`08f50450`、`715b3f24`、`b626b26a`）推送至 `XuShan-Lyann/Agent-Organization-OS` `main`，四条 `push` 工作流在同 SHA 上全部 `completed | success`：
  - `Build`：`47777629737`（attempt `1`；`Running Go tests` `146488598827`、`Windows smoke` `146488598315`、`Front-end` `146494635271`、`Back-end` `146494635350`、`Go-Linter` `146494635575`）
  - `sdk-conformance`：`47777629726`（attempt `2`；`typescript` `146497193158`、`python` `146497193543`、`go-contract` `146497193575`。注：attempt `1` 工作流级虽为 `completed | success`，但 `typescript` 作业 `146488598538` 出现 GitHub API 状态字段滞留为 `in_progress` 而 `conclusion` 为 `success` 的异常；在不放宽 `check-command-center-release-metadata.mjs` 门禁的前提下重跑 attempt `2` 取得干净元数据）
  - `Command Center browser acceptance`：`47777629834`（attempt `1`；`rendered-viewports` `146488599288`）
  - `dependency-audit`：`47777629709`（attempt `1`；`License matrix and vulnerability gate` `146488598467`）
- **元数据与原始 ZIP 归档实字节核验（`artifact_contents_verified: true`）**：两份远程归档 ZIP 原字节成功拉取并与 `openagent.release-metadata/v2`（`--artifacts-dir`）及 `go run ./tools/ccrelease-evidence`（`openagent.release-evidence/v1`）联合通过：`metadata_consistent: true`、`artifact_contents_verified: true`、`runner_evidence_verified: true`、`input_authenticity_verified: false`。
  - `command-center-race-evidence`（ID `16041424698`，run `47777629737`，`37349` bytes，`sha256:cf8807bfaa8aa28c3ea13571ba69c7e6e33802f7ab6d1059ed6ce020e40ce720`，`verified_from_file: true`）：Linux `-race` 实测 `internal/commandcenter` **28/28** 必需测试与 **485** 项总 PASS（仅 1 个规定的 Windows 专属 `TestLocalAdapterMemoryQuotaTerminatesRealProcess` SKIP）。
  - `command-center-browser-evidence`（ID `16041501653`，run `47777629834`，`971` bytes，`sha256:7477bd418869f111cb2aabc22732fc32ef75c701605ad1c251416952847442b7`，`verified_from_file: true`）：`TestCommandCenterResponsivePanelsInBrowser` 覆盖 `[390, 768, 1280]` 三视口全部 PASS。
- **仍开放的外部/发布门禁**：真实 Linux 容器守护进程 / OS UID 降权 / 真实 SSH 宿主机联调（`FR-051` 保持 `进行中`）、真机与屏幕阅读器无障碍验收、外部生产 OTLP/Connector 部署验证、实模凭证 Benchmark 评估，以及 npm / PyPI / Go module 正式发包决策。

## 3.82 FR-051 OCI 容器命名生命周期清理与三视口 `termination_unconfirmed` 渲染验收（2026-12-07）

- **OCI 命名生命周期与隔离强制清理（零 schema 变更）**：
  - 在 [runtime_container.go](internal/commandcenter/runtime_container.go) 新增确定性/脱敏命名函数 `containerExecutionName`（固定 `cc-exec-<24-hex>` 格式，对非空 `executionID` 取 SHA-256 前 12 字节十六进制、空 ID 使用加密随机字节）与 `validContainerName` 校验，在 `buildContainerRunArgs` 强制注入 `--name <containerName>`；新增 `cleanupContainerExecution`，在脱离请求上下文的 5 秒超时与 `isolatedEnvironment(runtimeHome)`（不带宿主环境变量）下执行 `<binary> rm -f <containerName>`。
  - 在 [runtime_local.go](internal/commandcenter/runtime_local.go) 通过 `runLocalWithExecution` 传入 `executionID`；当容器在 `tree.attach` 失败或进入 `TerminationUnknown`（`cli-error` 退出码 125 / `<0` / `>255`、超时、取消、非 `ExitError`）时触发 `cleanupContainerExecution`，同时保持 `TerminationUnknown`（`termination_unconfirmed`）fail-closed 阻断不放宽（正常退出与普通工作负载非零退出码不触发 `rm -f`）。
  - 在 [os_isolation_test.go](internal/commandcenter/os_isolation_test.go) 新增 `TestContainerExecutionNameSanitizationAndDeterminism` 并扩展 `TestContainerIsolationCommandAndExecutionHardening`（验证 `--name cc-exec-<24-hex>`）及 `TestContainerExecutionTerminationRequiresNormalAttachedExit`（内置记录型 mock `podman` 验证 `cli-error`/`timeout`/`cancel` 精确调用 `rm|-f|<name>|LEAK=` 且无宿主密钥泄漏、正常/业务退出不误删且 `termination_unconfirmed` 门禁不变）。
- **三视口浏览器 `termination_unconfirmed` 渲染与无障碍扩展**：
  - 在 [command-center-responsive-fixture.ts](web/tests/command-center-responsive-fixture.ts) 为 `ideExecutions` 与 `/facts`（`review` 任务）补充 `termination_unconfirmed: true` 合成执行记录；在 [command-center-a11y.test.mjs](web/tests/command-center-a11y.test.mjs) 增补夹具断言；在 [responsive_test.go](internal/commandcenter/browsertest/responsive_test.go) 于 `390px`/`768px`/`1280px` 实测校验任务详情与 `IDE Workspace`（`Runtime console`）中的 `Termination unconfirmed` 告警提示渲染。
- **本地实测与待验证边界**：`gofumpt -w/-l` 零差异；定向 5 项测试（11 个子用例）PASS（`11.241s`）；Windows `-race`（`CGO_ENABLED=1 CC=gcc`）同专项 PASS（`28.052s`，0 data race）；`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia` 退出 `0`；Web **156/156 PASS**（`34.068s`）+ `typecheck` + `lint`；本机 Edge `TestCommandCenterResponsivePanelsInBrowser` **390/768/1280 PASS**（`20.641s`，通过 `check-command-center-browser-evidence.mjs`）；全仓 `go test -json -vet=off ./... -tags skipCi -count=1 -p 1` 退出 `0`（**918 PASS / 0 FAIL / 31 pkg ok / 27 no-test / 1 环境 SKIP**：`util:TestGetVersionInfoReturnsDisplayVersionWhenGitIsAvailable`，`internal/commandcenter` `120.32s`、`routers` `11.259s`）。新提交尚待推送完成目标分支同 SHA 四流远程 CI；真实 Linux 容器守护进程 / OS UID / 真实 SSH 宿主机联调、真机与屏幕阅读器、外部 OTLP/Connector 部署与实模评估门禁仍开放。

## 3.83 候选提交 94adc877 五流同 SHA 远程 CI、原始 ZIP 核验与真实 Linux Docker / OpenSSH 隔离实测（2026-12-07）

- **真实 Linux 隔离套件与独立工作流落地**：
  - 新增 [isolation_linux_test.go](internal/commandcenter/isolationtest/isolation_linux_test.go)（`//go:build linux && !skipCi`，配套 [doc.go](internal/commandcenter/isolationtest/doc.go)），在真实 Linux 上分别对接宿主 `docker` 守护进程（本地无外网构建 `FROM scratch` 镜像、校验 `UID=65534`、只读根文件系统、`CapEff=0`、`NoNewPrivs=1`、`NON_LO_IFACES=0`、宿主密钥零泄漏及取消后 `docker inspect` 确认容器已强制删除且保留 `termination_unconfirmed=true`）与真实 `/usr/sbin/sshd`（基于 `org-a/default/ssh-cert-1.json` 租户作用域密钥的 OpenSSH 用户证书认证与取消后远程 `setsid` 子进程 `ESRCH` 终止确认）。
  - 新增 [.github/workflows/command-center-linux-isolation.yml](.github/workflows/command-center-linux-isolation.yml)（`Command Center Linux isolation`），在 `ubuntu-latest` 校验 `docker info` 与 `/usr/sbin/sshd`，要求 `isolationtest` 两项真机测试与包均 `pass`（零 `skip`/`fail`）并保留 `command-center-linux-isolation-evidence`。
- **同 SHA 五流远程全绿（`94adc877af156cc674f0a2a66afd1e4b4ab27f67e157cce6612b9702248c8ea4`，attempt `1`）**：
  - `Build`：`47786372561`（`Running Go tests` `146517493266`、`Windows smoke` `146517492711`、`Front-end` `146521738777`、`Back-end` `146521738710`、`Go-Linter` `146521738647`）
  - `sdk-conformance`：`47786372783`（`typescript` `146517493752`、`python` `146517493766`、`go-contract` `146517493065`）
  - `Command Center browser acceptance`：`47786372641`（`rendered-viewports` `146517492153`）
  - `dependency-audit`：`47786372793`（`License matrix and vulnerability gate` `146517492675`）
  - `Command Center Linux isolation`：`47786372938`（`linux-isolation` `146517493473`）
- **元数据、原始 ZIP 字节与真实隔离 JSONL 核验（`artifact_contents_verified: true`）**：
  - `node web/scripts/check-command-center-release-metadata.mjs ... --artifacts-dir ...`：`openagent.release-metadata/v2`、`metadata_consistent: true`、`artifact_contents_verified: true`。
  - `go run ./tools/ccrelease-evidence ...`：`openagent.release-evidence/v1`、`metadata_consistent: true`、`artifact_contents_verified: true`、`runner_evidence_verified: true`、`input_authenticity_verified: false`。
  - `command-center-race-evidence`（ID `16043604933`，`36912` bytes，`sha256:e2e506021ba23b80ed6de5066bc856c518e3a271e1ee82a4b78fa73175223092`，`verified_from_file: true`）：Linux `-race` `internal/commandcenter` `required_passed: 28`、`passed: 486`、`skipped: ["TestLocalAdapterMemoryQuotaTerminatesRealProcess"]`。
  - `command-center-browser-evidence`（ID `16043433872`，`1028` bytes，`sha256:3431391054d7fc14942bedb55e53f256d8295884ffd98895a63b66d063b25b65`，`verified_from_file: true`）：`TestCommandCenterResponsivePanelsInBrowser` `[390, 768, 1280]`（含 §3.82 新增 `termination_unconfirmed` 渲染告警）全部 PASS。
  - `command-center-linux-isolation-evidence`（ID `16045520028`，`599` bytes，`sha256:a22e3dc019dc51f741203f369c03d003a781cf1a16797cccf469c8626bb2414e`，`verified_from_file: true`）：`TestRealDockerContainerIsolationAndCancellation` PASS（`7.11s`）、`TestRealOpenSSHUserCertAndProcessGroupCancellation` PASS（`0.41s`）、包 `isolationtest` PASS（`7.529s`，0 SKIP / 0 FAIL）。
- **仍开放的外部/发布门禁**：宿主机非容器 `IsolationOSUser` UID 降权、多主机生产 SSH 部署、真实 CLI 厂商人工登录恢复与锁定版本兼容性（`FR-051` 保持 `进行中`）、真机与屏幕阅读器无障碍验收、外部生产 OTLP/Connector 部署验证、实模凭证 Benchmark 评估及 npm / PyPI / Go module 正式发包决策。

## 3.84 临时 `runtime_home` 属主修复、`setgroups(0)` 附加组清除与 `6be6c3f5` 五流同 SHA 完整 Linux 隔离验收（2026-12-07）

- **OS 用户与容器临时主目录属主收口及 `setgroups(0)` 安全修复**：
  - 在 [cli_isolation.go](internal/commandcenter/cli_isolation.go)、[runtime_isolation_unix.go](internal/commandcenter/runtime_isolation_unix.go) 与 [runtime_isolation_windows.go](internal/commandcenter/runtime_isolation_windows.go) 落地 `prepareIsolatedRuntimeHomeOwnership`：为临时 `IsolationContainer` 在外层 `0o700` 目录下建立内层 `home`（root 时 `os.Lchown` 给 `RunAsUID:RunAsGID`、非特权宿主时内层 `0o777` 且保持外层 `0o700` 宿主隐私），为 `IsolationOSUser` 递归 `os.Lchown` 给目标 `RunAsUID:RunAsGID`，覆以 `TestPrepareIsolatedRuntimeHomeContainerAndCleanup`。
  - 通过首次真实内核 `TestRealLinuxOSUserIsolationAndCancellation`（`d6679571` 暴露 `GROUPS=1`）定位并修复 [runtime_isolation_unix.go](internal/commandcenter/runtime_isolation_unix.go) `applyOSUserIsolation` 的 `NoSetGroups: true` 缺陷：改为 `Groups: []uint32{}, NoSetGroups: false`，确保 Go 子进程启动时先调用 `setgroups(0, NULL)` 清除继承的 `root`/宿主附加组后再 `setgid`/`setuid`，新增 [runtime_process_test_unix.go](internal/commandcenter/runtime_process_test_unix.go) `TestApplyOSUserIsolationClearsSupplementaryGroups`。
  - 在 [isolation_linux_test.go](internal/commandcenter/isolationtest/isolation_linux_test.go) 与 [.github/workflows/command-center-linux-isolation.yml](.github/workflows/command-center-linux-isolation.yml) 为 `TestRealDockerContainerIsolationAndCancellation` 补齐 `$HOME/.cache` 可写断言，并新增 `sudo env ...` 下执行的 `TestRealLinuxOSUserIsolationAndCancellation`（核验 `UID=65534`、`GID=65534`、`GROUPS=0`、`TMPDIR`/`HOME/.cache` 可写、root 只读文件 `EACCES` 拦截、零宿主环境变量泄漏与取消后 `-pgid` 子进程 `ESRCH` 终止）。
- **本地前置实测**：`gofumpt -w/-l` 零差异、`GOOS=linux GOARCH=amd64 go test -c`（`internal/commandcenter` 与 `isolationtest`）及 `go vet` 退出 `0`；Windows `-race`（`TestOSIsolation|TestPrepareIsolatedRuntimeHome|TestContainerExecutionName|TestContainerIsolation|TestContainerExecutionTermination|TestAdapterCredentialHomeIsolation`）PASS（`36.719s`，0 data race）；`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia` 与 `git diff --check` 退出 `0`。
- **同 SHA 五流远程全绿（`6be6c3f533db5e192ffa1fa301ae09c0921577c3fa369a0bb1d897aa342b8be8`，attempt `1`）**：
  - `Build`：`47790389753`（`Running Go tests` `146530897912`、`Windows smoke` `146530900148`、`Front-end` `146537768054`、`Back-end` `146537768102`、`Go-Linter` `146537768036`）
  - `sdk-conformance`：`47790389815`（`typescript` `146530898783`、`python` `146530898287`、`go-contract` `146530898828`）
  - `Command Center browser acceptance`：`47790389707`（`rendered-viewports` `146530898035`）
  - `dependency-audit`：`47790389848`（`License matrix and vulnerability gate` `146530898404`）
  - `Command Center Linux isolation`：`47790389865`（`linux-isolation` `146530898456`）
- **元数据、原始 ZIP 字节与三引擎真机 Linux 隔离核验（`artifact_contents_verified: true`）**：
  - `node web/scripts/check-command-center-release-metadata.mjs ... --artifacts-dir ...`：`openagent.release-metadata/v2`、`metadata_consistent: true`、`artifact_contents_verified: true`。
  - `go run ./tools/ccrelease-evidence ...`：`openagent.release-evidence/v1`、`metadata_consistent: true`、`artifact_contents_verified: true`、`runner_evidence_verified: true`、`input_authenticity_verified: false`。
  - `command-center-race-evidence`（ID `16046778063`，`37408` bytes，`sha256:e4b683fc2f27693f607964fc3ae35cf0ff68259af541d10c1fffa14e282f060c`，`verified_from_file: true`）：Linux `-race` `internal/commandcenter` `required_passed: 28`、`passed: 487`、`skipped: ["TestLocalAdapterMemoryQuotaTerminatesRealProcess"]`。
  - `command-center-browser-evidence`（ID `16046946244`，`1047` bytes，`sha256:d379e588b727b96dddc5ec9d0d4d69e5f9023e7d4badabd88937a06f7fe18a9a`，`verified_from_file: true`）：`TestCommandCenterResponsivePanelsInBrowser` `[390, 768, 1280]` PASS。
  - `command-center-linux-isolation-evidence`（ID `16045822898`，`1104` bytes，`sha256:b172a3fe040011a772dc5fc57400005a2282dc5e212ced3287ebbc9d8ff3a944`，`verified_from_file: true`）：`command-center-linux-isolation.jsonl` 通过 `TestRealDockerContainerIsolationAndCancellation`（`3.62s`）与 `TestRealOpenSSHUserCertAndProcessGroupCancellation`（`0.59s`，包 `4.22s`）；`command-center-linux-osuser-isolation.jsonl` 通过 `TestRealLinuxOSUserIsolationAndCancellation`（`0.29s`，包 `0.3s`），零跳过零失败。
- **仍开放的外部/发布门禁**：多主机生产 SSH 部署、真实 CLI 厂商人工登录恢复与锁定版本兼容性（`FR-051` 保持 `进行中`）、真机与屏幕阅读器无障碍验收、外部生产 OTLP/Connector 部署验证、实模凭证 Benchmark 评估及 npm / PyPI / Go module 正式发包决策。

## 3.85 OCI 容器 `CancelExecution` 二次终态确认（`confirmContainerTermination`）与 `f4983869` 五流同 SHA 验收（2026-12-07）

- **OCI 容器终态重核验闭环（零 schema 变更）**：
  - 在 [runtime_container.go](internal/commandcenter/runtime_container.go) 新增 `Store.confirmContainerTermination`并在 [runtime_store.go](internal/commandcenter/runtime_store.go) `CancelExecution` 接入（仅在 `!wasRunning` 的二次/后续 `CancelExecution` 上执行，保留首次运行中取消的 `TerminationUnconfirmed: true` 审计边界）：使用隔离临时 `tmpHome` 与 `isolatedEnvironment(tmpHome)` 先执行 `rm -f <containerName>`，再依次校验 `ps -a --filter name=<containerName>` 返回空输出且无错误、以及 `inspect --type container <containerName>` 返回错误（且 `ctx.Err() == nil`），仅当守护进程可达且容器对象确已不存在时置位 `termination_confirmed=1` 并解除任务 `ErrBusy` 阻断；守护进程异常、容器仍存在、伪造全零退出或超时均 fail-closed 保持阻断。
  - 在 [os_isolation_test.go](internal/commandcenter/os_isolation_test.go) 新增 `TestContainerCancelExecutionReconfirmsTerminationAndUnblocksTask`（覆盖 `daemon-down`、`still-present`、`spoof-ok` 三类负控 fail-closed 与 `removed` 解阻后恢复执行），并在 [isolation_linux_test.go](internal/commandcenter/isolationtest/isolation_linux_test.go) `TestRealDockerContainerIsolationAndCancellation` 扩展真实 `dockerd` 上的 `ErrBusy` 阻断 → 二次 `CancelExecution` 清除 `termination_unconfirmed` → 后续 `probe` 执行成功端到端闭环。
- **本地前置实测**：`gofumpt -w/-l` 零差异、`GOOS=linux GOARCH=amd64 go test -c`（`internal/commandcenter` 与 `isolationtest`）及 `go vet` 退出 `0`；Windows `-race`（含 `TestContainerCancelExecutionReconfirmsTerminationAndUnblocksTask` 与 `TestRemoteCancellationAcknowledgmentDoesNotReleaseExecution`）PASS（`36.713s`，0 data race）；`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia` 与 `git diff --check` 退出 `0`。
- **同 SHA 五流远程全绿（`f4983869be95ad4bcf10ac17c8fe86d1003df1b67ea86ae775543327a044000f`，attempt `1`）**：
  - `Build`：`47795025781`（`Running Go tests` `146546503475`、`Windows smoke` `146546502886`、`Front-end` `146551587282`、`Back-end` `146551587440`、`Go-Linter` `146551587171`）
  - `sdk-conformance`：`47795025909`（`typescript` `146546503822`、`python` `146546503123`、`go-contract` `146546503753`）
  - `Command Center browser acceptance`：`47795026109`（`rendered-viewports` `146546502878`）
  - `dependency-audit`：`47795025997`（`License matrix and vulnerability gate` `146546503635`）
  - `Command Center Linux isolation`：`47795026094`（`linux-isolation` `146546503779`）
- **元数据、原始 ZIP 字节与真实隔离双 JSONL 核验（`artifact_contents_verified: true`）**：
  - `node web/scripts/check-command-center-release-metadata.mjs ... --artifacts-dir ...`：`openagent.release-metadata/v2`、`metadata_consistent: true`、`artifact_contents_verified: true`。
  - `go run ./tools/ccrelease-evidence ...`：`openagent.release-evidence/v1`、`metadata_consistent: true`、`artifact_contents_verified: true`、`runner_evidence_verified: true`、`input_authenticity_verified: false`。
  - `command-center-race-evidence`（ID `16049825061`，`37352` bytes，`sha256:0c68bba4907b93bfdf31d505de9cd6e15abcc90f07797767c0786d09b47f6c8c`，`verified_from_file: true`）：Linux `-race` `internal/commandcenter` `required_passed: 28`、`passed: 488`、`skipped: ["TestLocalAdapterMemoryQuotaTerminatesRealProcess"]`。
  - `command-center-browser-evidence`（ID `16046699407`，`1025` bytes，`sha256:9d35ff9d44f0c48b9b03f3bacb4e7fa51850b0ed2573a5fbcb98612f9fa1648f`，`verified_from_file: true`）：`TestCommandCenterResponsivePanelsInBrowser` `[390, 768, 1280]` PASS。
  - `command-center-linux-isolation-evidence`（ID `16048493415`，`1107` bytes，`sha256:d7cb477b4615a0d6531285603e34564980f0c9540a8a012745d2c3289faf3d6f`，`verified_from_file: true`）：`command-center-linux-isolation.jsonl` 通过 `TestRealDockerContainerIsolationAndCancellation`（`3.07s`，含真实 `dockerd` 阻断解除与后续任务恢复）与 `TestRealOpenSSHUserCertAndProcessGroupCancellation`（`0.67s`，包 `3.749s`）；`command-center-linux-osuser-isolation.jsonl` 通过 `TestRealLinuxOSUserIsolationAndCancellation`（`0.31s`，包 `0.318s`），0 SKIP / 0 FAIL。
- **仍开放的外部/发布门禁**：多主机生产 SSH 部署、真实 CLI 厂商人工登录恢复与锁定版本兼容性（`FR-051` 保持 `进行中`）、真机与屏幕阅读器无障碍验收、外部生产 OTLP/Connector 部署验证、实模凭证 Benchmark 评估及 npm / PyPI / Go module 正式发包决策。

## 3.86 FR-051 SSH 进程组 `CancelExecution` 二次终态确认与 `SIGKILL` 升级（2026-12-10）

- **SSH 进程组保留 pidfile 与 fail-closed 二次终态确认（零 schema 变更）**：
  - 在 [runtime_ssh.go](internal/commandcenter/runtime_ssh.go) 将 `runSSH` 改为命名返回值并在 `outcome.TerminationUnknown` 为真时跳过 `cleanupSSHProcessGroup`，同时令 `terminateSSHProcessGroup` 发送 `kill -TERM -$(cat pidfile)` 后仅清理 `nonceFile`、保留 `.cc-exec-<id>.pid`，避免未确认退出或忽略 `SIGTERM` 的远端工作负载丢失进程组 ID 导致任务永久 `ErrBusy` 阻断。
  - 新增 `sshConfirmTerminationCommand` 与 `Store.confirmSSHTermination`，并在 [runtime_store.go](internal/commandcenter/runtime_store.go) `CancelExecution` 接入（仅在 `!wasRunning && adapter.Kind == AdapterSSH && adapter.SSH != nil` 的二次/后续取消执行，保留首次取消的 `TerminationUnconfirmed: true` 边界）：使用执行原 `SecretScope`（由 `RequestedBy` 与 `WorkspaceID` 重建）重拨固定指纹 SSH 连接，最多 3 次探针（退避 `150ms`/`300ms`）校验常规非符号链接 `pidfile`、拒收 `""`/`1`/`0*`/非纯数字 PGID、发送 `kill -KILL -"$pgid"`、校验 `kill -0 -"$pgid"` 已无存活成员、删除 `pidfile`/`nonceFile` 并在分离的 `Stdout`（`Stderr` 丢弃）中严格匹配每探针 16 字节随机十六进制挑战码 `CC_SSH_TERMINATED <challenge>` 后才置位 `termination_confirmed=1` 并解除任务阻断。
- **TDD 先行、Linux 交叉编译与本机回归实测（见 `docs/testing.md` §3.77）**：
  - 在 [runtime_ssh_test.go](internal/commandcenter/runtime_ssh_test.go) 新增 `TestSSHCancelExecutionReconfirmsTerminationAndUnblocksTask`（实现前红灯 `pid-missing: expected 1 confirm probes, got 0` 失败），实现后通过全部子检查（初始取消保持 `TerminationUnconfirmed=true` + `ErrBusy` + `ReconcileAutoRecoveryOnce` 不重放；`pid-missing`/`pid-invalid`/`still-alive`(3 次)/`rm-failed`/`spoof-ok`/`wrong-token`/`missing-secret` 全 fail-closed 维持阻断；不同随机挑战码、退避重试 2 次确认、`TaskFacts` 更新及后续任务执行恢复）。
  - 在 [isolation_linux_test.go](internal/commandcenter/isolationtest/isolation_linux_test.go) `TestRealOpenSSHUserCertAndProcessGroupCancellation` 扩展真实 `/usr/sbin/sshd` 下的 pidfile 留存确认闭环及忽略 `SIGTERM` 的父子进程组（`spawn-trap-term`/`child-trap-term`）`SIGKILL` 升级与 `ESRCH` 验证（Windows 环境仅完成 `GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go test -c` 与 `go vet ./internal/commandcenter/isolationtest`，真实 Linux 运行待推送触发 `Command Center Linux isolation`）。
  - `gofumpt -w/-l` 零差异；定向 SSH/容器 `-race` PASS（`27.752s`，0 data race）；`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia` 退出 `0`；全仓 `go test -json -vet=off ./... -tags skipCi -count=1 -p 1` 退出 `0`（**921 PASS / 0 FAIL / 31 pkg ok / 28 no-test / 1 环境 SKIP**：`util:TestGetVersionInfoReturnsDisplayVersionWhenGitIsAvailable`，`internal/commandcenter` `129.784s`、`routers` `11.059s`）。
- **仍待验收边界**：新候选尚未推送至远程执行五流 CI 与真实 Linux `sshd` `SIGKILL` 升级实测；多主机生产 SSH 部署、真实 CLI 厂商人工重登录与版本锁定兼容性（`FR-051` 保持 `进行中`）、真机与屏幕阅读器、外部生产 OTLP/Connector 部署、实模评估及 npm / PyPI / Go module 正式发包门禁仍开放。

## 3.87 候选提交 0fd57c31 / v0.3 远程 CI、原始 ZIP 核验、真实 Linux OpenSSH `SIGKILL` 验证与 `dependency-audit` 阻断（2026-12-12）

- **远程 CI 执行结果（`0fd57c31529800625aec973420f39f8b8fcfc94be38efe9384fa9b3d930cdbd0`，`main` 与附注标签 `v0.3` `a80da8d3b7c4b468d5b9e60ff576ae8708385f12c606ef857ae7dc36b6b646d0`，attempt `1`）**：
  - `main` 分支（4 通过 / 1 失败）：
    - `Build`：`48946517526` `success`（`Running Go tests` `150543514442`、`Windows smoke` `150543514725`、`Back-end` `150546489546`、`Front-end` `150546489547`、`Go-Linter` `150546489567`；`Docker Release` `150547018305` 与 `GitHub Release` `150547018383` 按分支条件 `skipped`）。
    - `sdk-conformance`：`48946517472` `success`（`python` `150543514768`、`typescript` `150543515013`、`go-contract` `150543515021`）。
    - `Command Center browser acceptance`：`48946517442` `success`（`rendered-viewports` `150543514563`）。
    - `Command Center Linux isolation`：`48946517482` `success`（`linux-isolation` `150543514445`）。
    - `dependency-audit`：`48946517515` **`failure`**（`License matrix and vulnerability gate` `150543514772`；产物 `govulncheck-48946517515` `16605191177`、`162389` bytes、`sha256:37add1be31cef8493480873b97439e6690ec9cdafbd254fd5f4e8ebeba38b13c`）。
  - `v0.3` 标签触发 4 个功能工作流全 `success`：`Build` `48946517432`（`Running Go tests` `150543514667`、`Windows smoke` `150543514789`、`Back-end` `150546523797`、`Go-Linter` `150546523821`、`Front-end` `150546523856`；产物 `16605366530`、`37192` bytes）、`sdk-conformance` `48946517420`（`go-contract` `150543514470`、`python` `150543514655`、`typescript` `150543514782`）、`Command Center browser acceptance` `48946517485`（`150543514532`；产物 `16604920945`、`1021` bytes、`sha256:417623f3b88ac2da4a00baccc6cd981bad3ccf22a762c4c76776acfc5cb3bbe0`）、`Command Center Linux isolation` `48946517507`（`150543514597`；产物 `16605225886`、`1106` bytes、`sha256:9e798ed6dba6447a72166eabca62de0d3ac2cc60c91d28c90ff3046310b357a8`）；`Docker Release` / `GitHub Release` 按上游仓库守卫 `skipped`。
- **原始 ZIP 字节下载、SHA-256 核验与真机隔离 JSONL 结果（`main` 产物，见 `docs/testing.md` §3.78）**：
  - `command-center-race-evidence`（ID `16604832324`，`37257` bytes，`sha256:21d47d8781d705bc4464252286d13715d8914b17587a91825bdf3043e49eb87e`，SHA-256 精确匹配）：`go run ./tools/ccrace-evidence` PASS，`required_passed: 28`、`passed: 489`、`skipped: ["TestLocalAdapterMemoryQuotaTerminatesRealProcess"]`。
  - `command-center-browser-evidence`（ID `16605156260`，`1036` bytes，`sha256:610241304198f435dd1ad61501644155f04dc50119b53a8f5dd37332fb618682`，SHA-256 精确匹配）：`check-command-center-browser-evidence.mjs` PASS，`viewports: [390, 768, 1280]`。
  - `command-center-linux-isolation-evidence`（ID `16605330973`，`1111` bytes，`sha256:c8cf7a7155ad7f98e13c926a1899e346bd2a202c64b88b6c516f291abcbc9cc1`，SHA-256 精确匹配）：`command-center-linux-isolation.jsonl` 通过 `TestRealDockerContainerIsolationAndCancellation`（`3.62s`）与 `TestRealOpenSSHUserCertAndProcessGroupCancellation`（`0.75s`，实测真实 `/usr/sbin/sshd` 下 `pidfile` 留存确认与忽略 `SIGTERM` 的 `spawn-trap-term` 进程组 `SIGKILL` 升级与任务解阻，包 `4.372s`）；`command-center-linux-osuser-isolation.jsonl` 通过 `TestRealLinuxOSUserIsolationAndCancellation`（`0.20s`，包 `0.205s`），0 SKIP / 0 FAIL。
- **`dependency-audit` 新漏洞阻断与门禁结论**：
  - `govulncheck v1.10.0`（Go `go1.26.11`，漏洞库时间 `2026-12-11T21:51:05Z`）在 3 项已 allowlist `beego` 漏洞外检出 7 项无 allowlist 阻断项（`unique OSVs: 8`、`finding records: 448`）：`GO-2026-7037`（`stdlib`）、`GO-2026-7039`（`stdlib`）、`GO-2026-7049`（`stdlib`）、`GO-2026-7051`（`stdlib` 与 `golang.org/x/net`）、`GO-2026-7052`（`stdlib` 与 `golang.org/x/net`），均指向升级至 Go `v1.26.12` 与 `golang.org/x/net v0.64.0`。
  - 因此 `0fd57c31` / `v0.3` **未通过五流全绿发布门禁**，`f4983869` 仍为最近一次同 SHA 五流全绿基线；需升级 Go 工具链与 `golang.org/x/net` 后重跑五流全绿验收。

## 3.88 依赖安全阻断修复、五流发布证据管道升级（`v3`/`v2`）与本机全量回归（2026-12-26）

- **依赖漏洞与工具链收口（`[upstream-touch]` 提交 `8c927a55`）**：
  - 在 `GOTOOLCHAIN=go1.26.12` 下升级 `golang.org/x/net` `v0.62.0 -> v0.65.0`、`github.com/gobwas/ws` `v1.5.0 -> v1.6.1`（修复 `GO-2026-7051`、`GO-2026-7052` 与 `GO-2026-7150`）及联动 `golang.org/x/*` 补丁，保持 `go.mod` `go 1.26.0` 不变且不引入 `toolchain` 固定行。
  - 在全部 5 条工作流（`build.yml`、`dependency-audit.yml`、`sdk-conformance.yml`、`command-center-browser.yml`、`command-center-linux-isolation.yml`）的 8 处 `actions/setup-go` 步骤补充 `check-latest: true`，确保 CI 始终解析最新 `1.26.x` 安全补丁而非复用旧缓存 `1.26.11`。
  - 重生成 `docs/dependency-license-matrix.md` 与 `.json`（**184 modules, 0 unknown**）；在 `go1.26.12` 下运行 `govulncheck v1.10.0`（DB `2026-12-16T21:59:06Z`）符号级与模块级扫描，确认仅剩 3 项已 allowlist 的 `github.com/beego/beego v1.12.14`（`GO-2022-0572`: 4、`GO-2024-3331`: 195、`GO-2025-3585`: 195，共 394 条记录；`imported-only: 0`、`module-only: 0`），`tools/vulnreport` 返回 **`gate: PASS`**；详见 [docs/dependency-vulnerability-report.md](docs/dependency-vulnerability-report.md)。
- **五流发布证据校验升级（`openagent.release-metadata/v3`、`openagent.release-evidence/v2`）**：
  - 新增 [web/scripts/check-command-center-linux-isolation-evidence.mjs](web/scripts/check-command-center-linux-isolation-evidence.mjs)（fail-closed 校验顺序双 JSONL 流中的三项真实 Linux 隔离测试：`TestRealDockerContainerIsolationAndCancellation`、`TestRealOpenSSHUserCertAndProcessGroupCancellation`、`TestRealLinuxOSUserIsolationAndCancellation`，支持文件参数与 `--stdin-json`），并接入 [.github/workflows/command-center-linux-isolation.yml](.github/workflows/command-center-linux-isolation.yml)（前置 `actions/setup-node@v4` Node 22）。
  - 扩展 [web/scripts/project-command-center-runner-log.mjs](web/scripts/project-command-center-runner-log.mjs) 支持 `linux-isolation` 与 `linux-osuser-isolation` 脱敏投影；将 [web/scripts/check-command-center-release-metadata.mjs](web/scripts/check-command-center-release-metadata.mjs) 升为 `openagent.release-metadata/v3`（5 工作流、3 制品）；将 [tools/ccrelease-evidence](tools/ccrelease-evidence/main.go) 升为 `openagent.release-evidence/v2`（强制多成员 ZIP 精确 1:1 匹配、零磁盘解压）并扩充 [check-command-center-release-integration-evidence.mjs](web/scripts/check-command-center-release-integration-evidence.mjs) 至 5 场景。
  - 同步精简 `AGENTS.md` 至 **16,032 字节**（低于 24 KB 截断上限）并补齐底部状态表全部空白行。
- **本机全量回归实测（见 `docs/testing.md` §3.79）**：`gofumpt -l` 零差异、`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia`、Linux `go vet ./internal/commandcenter/isolationtest`、`skillregistry -check`（54 技能）、`teamtemplate`（3 模板）、依赖回归（`routers`/`dependencyreport`/`vulnreport`/`tool`/`chain`/`model`）、`tools/ccrelease-evidence`（含 5 场景跨进程集成 `10.41s`）、全仓 `go test -tags skipCi -p 1`（**930 PASS / 0 FAIL / 31 pkg ok / 28 no-test / 1 环境 SKIP**）、跨进程互操作（`RemoteConnector` `5.34s`、`OTLPCollector` `9.38s`）、本机 Edge 三视口（`21.01s`：`390px`/`768px`/`1280px`）、Web（`typecheck`/`lint`/**161/161 PASS**/Vite 构建 `26.51s`）、`clients/desktop`（2/2）、`clients/mobile`（2/2）、TS SDK（25/25 + `typecheck` + 离线 tarball 1/1）、Python SDK（38/38 + Python 3.12 离线 wheel `76.508s`）、Go Adapter SDK 与 `sdk/conformance/runner`（`8+8` 实时回环 `idempotent: true`）全部通过。
- **仍待远程/外部验收边界**：即将推送 `XuShan-Lyann/Agent-Organization-OS/main` 获取同 SHA 五流全绿与 3 份原始 ZIP SHA-256 `v3`/`v2` 核验；多主机生产 SSH、真实 CLI 厂商人工重登录与版本锁定兼容性（`FR-051` 保持 `进行中`）、真机与屏幕阅读器、外部生产 OTLP/Connector 部署、实模评估及 npm / PyPI / Go module 正式发包仍属开放发布门禁。

## 3.89 候选提交 `3a605210` 远程五流首轮全绿与 `v3`/`v2` 三归档原字节核验（2026-12-26）

- **同 SHA 五流远程首轮全绿（`3a6052109baeb8c3a103d2c8cb94ad033a4f7563bb9820b566d95c4ee3f36b3c`，attempt `1`）**：
  - `Build`：`51891042818` `success`（`Running Go tests` `160432299839`、`Windows smoke` `160432299682`、`Front-end` `160436598816`、`Back-end` `160436598869`、`Go-Linter` `160436598863`；`Docker Release` / `GitHub Release` 按分支条件 `skipped`）。
  - `sdk-conformance`：`51891042789` `success`（`typescript` `160432299477`、`python` `160432299693`、`go-contract` `160432299937`）。
  - `Command Center browser acceptance`：`51891042783` `success`（`rendered-viewports` `160432299487`，含 5 场景 `ccrelease-evidence` 跨进程集成与三视口渲染）。
  - `dependency-audit`：`51891042773` `success`（`License matrix and vulnerability gate` `160432299369`，以 `check-latest: true` 自动解析 Go `1.26.12+` 与升级后的 `x/net v0.65.0`、`gobwas/ws v1.6.1` 通过漏洞门禁）。
  - `Command Center Linux isolation`：`51891042821` `success`（`linux-isolation` `160432299757`，由新接入的 `check-command-center-linux-isolation-evidence.mjs` 校验通过）。
- **`openagent.release-metadata/v3` 与 `openagent.release-evidence/v2` 三份原始 ZIP 实字节核验**：
  - `node web/scripts/check-command-center-release-metadata.mjs <manifest.json> --artifacts-dir <artifacts>` 退出 `0`：`schema: "openagent.release-metadata/v3"`、`metadata_consistent: true`、`artifact_contents_verified: true`。
  - `go run ./tools/ccrelease-evidence <manifest.json> <artifacts>` 退出 `0`：`schema: "openagent.release-evidence/v2"`、`metadata_consistent: true`、`artifact_contents_verified: true`、`runner_evidence_verified: true`、`input_authenticity_verified: false`。
  - `command-center-race-evidence`（ID `17890845060`，`37655` bytes，`sha256:3e7ed7fe9f6b5b8f40d9cb01ea92a63255bd1d6e20fb702130013916cb76ecf4`，`verified_from_file: true`）：`required_passed: 28`、`passed: 489`、`skipped: ["TestLocalAdapterMemoryQuotaTerminatesRealProcess"]`。
  - `command-center-browser-evidence`（ID `17888599513`，`1030` bytes，`sha256:7a6f19d63358dd78e4719ec7c72f1afcf42c1f0bc5d0bfd4b0ecef1887299885`，`verified_from_file: true`）：`viewports: [390, 768, 1280]`。
  - `command-center-linux-isolation-evidence`（ID `17889935872`，`1112` bytes，`sha256:52fdf97b694ab9e29da36561fa0005c002c2fe861c4383707ca8e87a486c1142`，`verified_from_file: true`）：`TestRealDockerContainerIsolationAndCancellation`、`TestRealOpenSSHUserCertAndProcessGroupCancellation`、`TestRealLinuxOSUserIsolationAndCancellation` 全部 `pass`（0 SKIP / 0 FAIL）。
- **仍开放的外部/硬件发布门禁**：多主机生产 SSH 部署、真实 CLI 厂商人工重登录与版本锁定兼容性（`FR-051` 保持 `进行中`）、真机与屏幕阅读器无障碍验收、外部生产 OTLP/Connector 部署、实模凭证 Benchmark 评估及 npm / PyPI / Go module 正式发包。

## 3.90 schema v37 终止确认加固、生命周期自愈与 Windows SSR 测试修复（2026-12-26）

- **容器与本地生命周期锁加固**：
  - 在 `beginExecution` 阶段对所有 `AdapterLocal`（含非容器与 `IsolationContainer`）预创建并立即加排他 OS 锁（`cc-lifetime-locks/<id>.lock` / `<id>.container.lock`），由 `heldLifetimeLock` 直接移交给 runner；`confirmContainerTermination` 在探测 OCI 守护进程前先确认宿主机 `.container.lock` 未被占用，阻断跨 Store 启动前窗口因 `"No such container"` 误解封栅栏。
  - 兼容磁盘型 SQLite `file:` URI（`resolveSQLiteLifetimeDir`），纯内存库（`:memory:` / `mode=memory`）仍返回空。
  - Windows `processTree.release()` 改为返回 `bool`，在关闭 `KILL_ON_JOB_CLOSE` 句柄并释放 `LockFileEx` 之前通过 `QueryInformationJobObject(JobObjectBasicAccountingInformation)` 有界等待 `ActiveProcesses == 0`。
- **迁移过滤、门禁一致性与运维入口**：
  - `migrateExecutionTermination`（`<v36 -> v37`）与 `execution_lifetime.go` 查询均排除 `isolation.mode == 'container'` 的 `local` Adapter，避免将未确认的容器失败/超时记录误标为已确认。
  - 将 `reconcileLocalNonContainerTerminations` 接入 `Claim`、`RecoverExpired`、`RetryTask`、`ReassignTask`、`HandoffExecution` 及 `ReconcileAutoRecoveryOnce`；`HandoffExecution` 与 `ReassignTask` 阻止在存在未确认（非 running）执行记录时推进，`requireAgentRuntimeMutable` 由 `state='running'` 收紧至 `termination_confirmed=0`。
  - 新增本地库运维命令 `ccctl execution-cancel`（不开放 `HostRoutes()` 执行路由，亦不新增 MCP 工具），复用 `Store.CancelExecution` 与权限/审计校验。
- **Windows 测试隔离、许可证头与文档同步**：
  - 修复 [web/tests/command-center-a11y.test.mjs](web/tests/command-center-a11y.test.mjs) 与 [web/tests/command-center-app.test.mjs](web/tests/command-center-app.test.mjs) 在 Windows 小写盘符 `cwd` 下因 Vite 规范化盘符导致的双 React 实例问题（统一经 `realpathSync.native` 解析根路径与 CJS `react` / `react-dom/server`）。
  - 补齐 `execution_lifetime*.go`、`execution_recovery_test.go`、`web/tests/command-center*.test.mjs` 与 `web/scripts/generate-command-center-icons.mjs` 的 Apache-2.0 许可证头，并将 `AGENTS.md` 与 `internal/commandcenter/README.md` 同步至 schema v37。
  - 新增 5 项回归测试（见 `docs/testing.md` §3.81）。

## 3.91 共享客户端能力与零依赖原生桌面端（ADR-0037，2026-12-26）

- **Stage 1（已提交 `2643da48`）**：补齐 `clients/shared`、`clients/desktop`、`clients/mobile` 零依赖共享能力与 `clients/conformance` 实时 Go 回环一致性测试（`SecretStorageBridge`、`"bearer"` / `"session"` 双认证模式、可恢复 WebSocket `/stream` 去重与 `1008` 撤权永久停机、4 MiB 响应上限、三层事实 fail-closed 校验与 1:1 人工治理命令；回环测试实际捕获并修复了 `registerDevice` / `revokeDevice` 缺少 `Idempotency-Key` 的 `HTTP 400` 缺陷）。
- **Stage 2（零依赖桌面端，`ADR-0037`）**：
  - 新增 [`docs/adr/0037-desktop-client-architecture.md`](docs/adr/0037-desktop-client-architecture.md)，更新 `docs/adr/README.md`、`docs/adr/0036-web-pwa-delivery-scope.md` 与 `03-ADR.md` ADR-025 状态。
  - 扩展 `clients/shared`（`getIDEWorkspace`，校验 `protocol_version === "1.0"` 与 `side_effects === false`）与 `clients/desktop`（`profile.ts` 非密文配置校验与同源导航守卫、`workspace-companion.ts` 本地路径校验 / 环境变量传参 `ccctl` / 脱敏、`DesktopShell.fromProfile` / `openDeliveryPointer` / `startLiveAttentionWatcher`），`clients/conformance` 扩至 7 项实时回环场景。
  - 新增 `cmd/cc-desktop` Go 原生桌面宿主（仅监听字面回环 IP，强制 `Host`/CSP/`Origin`/常量时间 CSRF，Windows DPAPI 与 POSIX `0600` AES-256-GCM 凭据库，Edge/Chrome/Chromium `--app=` 隔离窗口启动，Gorilla WebSocket `/stream` 实时监听与 `1008` 永久停机，1:1 `/v1/` 治理代理，只读本地工作区敏感文件名保护，进程内 `commandcenter.RunCLI` `ccctl` 诊断桥与脱敏）。
  - 将 `clients/{shared,desktop,mobile}`、`clients/conformance` 与 `cmd/cc-desktop` 接入 `.github/workflows/sdk-conformance.yml`，同步更新发布元数据校验与证据测试（未新增任何 Go 或 npm 依赖）。
  - **仍开放的外部发布门禁**：桌面端跨 OS 代码签名/公证、自动更新分发、真机托盘/无障碍交互验证及原生 macOS Keychain / Linux Secret Service 适配。

## 3.92 P0-1 提交成果/人工审批与在途执行栅栏修复（2026-12-26）

- **问题与根因**：未配置 `VerifierSpec` 的任务在本地执行进程仍在运行（`cc_execution.state='running'`、`termination_confirmed=0`）时可调用 `SubmitResult`；`SubmitResult` 只把任务推进到 `awaiting_review` 并清空租约（`lease_id=''`，此后 Mock 因租约不匹配也无法再自行调用 `CancelExecution`），既不取消也不检查在途执行。随后 `Review(approve=true)` 将任务置为 `completed` 并在 `transition` 内触发 `resolveDependents` 放行下游 `ready`，出现“任务 `completed`、执行 `running`、下游 `ready`”并存，原进程继续修改工作区文件而下游已开始使用文件。
- **修复语义（复用既有 `termination_confirmed` 栅栏，不改 `AGENTS.md` 第 2 节不变量）**：
  - `SubmitResult`（`store.go`）、`Review`（`store.go`，通过与驳回均覆盖）、`RequestRevision`（`deliverables.go`）在事务提交转移前统一要求 `requireTaskExecutionIdle`（`runtime_store.go`，存在任意 `termination_confirmed=0` 执行记录即返回 `ErrBusy`，HTTP 映射为 `409 execution_busy`）。
  - 初版在事务外尝试确认普通本地进程是否已经退出。§3.96 将此步骤移入通过授权和幂等检查的新命令事务，只有提交成功才删除已释放的锁文件。容器、运行中的执行、缺失或仍被占用的锁不会由此放行。
  - 被拦截时事务整体回滚：不清租约、不结算预算、不写成果/评审记录、不写幂等回执，同一幂等键与租约可在执行终止确认后重试成功；`Review` 拦截时不会隐式杀死执行进程，操作员如需终止仍显式调用 `CancelExecution` / `Cancel`。
  - 范围边界：`FailTask`、`Cancel`、`AcknowledgeCancellation`（显式取消/可控终止路径，同事务标记执行 `cancelled` 并在提交后 `signalExecution`）以及 `on_failed_terminal` / `on_cancelled` 门语义本次未改动；`Claim` 原本就已有 `requireTaskExecutionIdle` 栅栏。
- **证据与验证**：新增 `TestSubmitResultBlockedWhileExecutionRunning`、`TestReviewAndRequestRevisionFenceUnconfirmedExecutions`（含存量 `awaiting_review` + 在途执行、非 running 但 `termination_confirmed=0` 对三入口的拦截）、`TestSubmitResultReconcilesExitedLocalExecutionUnderLifetimeLock`（锁占用拦截与释放后自愈两个方向），位于 `internal/commandcenter/execution_recovery_test.go`；修复前 3 项全部 FAIL（实际返回 `nil` 而非 `ErrBusy`），修复后全部 PASS，`go vet`、`gofumpt` 与 `skipCi` 分组回归结果详见 `docs/testing.md` §3.83。

## 3.93 P0-2 CancelExecution 幂等键与持久化回执绑定修复（2026-12-26）

- **问题与根因**：`CancelExecution`（`internal/commandcenter/runtime_store.go`）要求幂等键非空，但此前完全没有读写 `cc_command`，也未将键与请求指纹、执行目标绑定。实测同一个幂等键 `same-cancel-key` 先取消 Execution A 成功、再对 Execution B 调用也成功，两个执行都被取消，违反 `AGENTS.md` §2 第 5 条幂等不变量；直连 SQLite 的 `ccctl execution-cancel`（`client.go` `runExecutionCancelCLI`）因直接调用 `store.CancelExecution` 同样受影响。
- **修复语义（补齐 §2.5 实现，不改第 2 节不变量文本，不回写 `client.go`）**：
  - 采用执行器式回执模式（与 `Execute`/`finishExecution` 一致）：键存入 `cc_command`（沿用 `(tenant_id, actor_id, actor_kind, idempotency_key)` 主键，同一 actor 不同键空间隔离、跨操作共享键空间），指纹为 `commandFingerprint("execution.cancel", ...)`（绑定 operation、project、task、execution ID 与 `CancelExecution` 请求体含 `lease_id`）。
  - 当前实现见 §3.96。`mutateReplay` 在同一事务里复核权限、比较指纹并读取已有回执。新请求额外检查 Mock 租约。对运行中的执行，事务写入 `cancelled`、`termination_confirmed=0`、一次取消事件和含 `termination_unconfirmed=true` 的初始回执。提交后发送停止信号、等待并按适配器确认，再更新本键的回执。
  - 重放语义：同键同指纹重放在通过当前粗粒度权限检查后直接返回该键已保存的回执（执行尚未退出时可能仍显示未确认），不再触发 `signalExecution`、不重复写取消事件、不再做 SSH/容器/远端探测，也不要求租约仍未过期。回放前校验当前权限（Mock 需仍为已注册 mock，Human 需仍具项目写权限），角色降为 `RoleViewer` 后回放返回 `ErrDenied`。
  - 冲突语义：同 actor 同键但目标执行不同或请求参数不同返回 `ErrConflict`（HTTP 映射 `409 conflict`），不取消新目标、不产生新事件或外部探测；不同 actor 使用相同键字符串互不影响。授权检查、回执查询和首次写入由同一命令事务处理。
  - `ccctl execution-cancel` 不改 `client.go`：Store 返回 `ErrConflict` 时按既有错误分支输出 `error: version or state conflict` 到 stderr 并以退出码 `1` 结束，重放成功退出码为 `0`；运维侧如需对终止未确认的执行再次触发外部探测，使用新的幂等键（既有测试与再确认辅助函数原本即使用新键）。
- **证据与验证**：新增 4 个测试（`internal/commandcenter/execution_recovery_test.go`）：`TestCancelExecutionIdempotencyConflictAcrossTargets`（精确复现 `same-cancel-key` 取消 A 后取消 B，断言第二次 `ErrConflict`、B 仍 `running` 且进程存活、无额外取消事件与回执，不同 actor 同键隔离）、`TestCancelExecutionReceiptReplayAndAuthorization`（回执存最终状态、`reflect.DeepEqual` 一致、租约过期后回放不再触碰进程/事件且耗时 <2s、降级 `RoleViewer` 回放 `ErrDenied`、跨 actor 键隔离）、`TestCancelExecutionReplaySkipsSSHProbe`（SSH 取消未确认时 3 次探测，回放 0 次新增探测并返回旧回执，换新键才再探测并确认）、`TestCancelExecutionHTTPAndCLIIdempotency`（HTTP 首次 200、同键换目标 409 `conflict`、回放 200；`ccctl execution-cancel` 首次退出码 0、同键换目标退出码 1 且 stderr 含冲突文本、同参重跑退出码 0 且回执仅 1 行）。修复前 4 项全部 FAIL，修复后全部 PASS；`go vet`、`gofumpt` 与全量分组回归见 `docs/testing.md` §3.84。

## 3.94 P0-3 桌面三栏工作台跨项目上下文隔离与异步响应栅栏修复（2026-12-26）

- **问题与根因**：提交 `968a2be8` 引入的三栏桌面工作台（`cmd/cc-desktop/desktop.js`）在项目下拉切换时仅同步改写 `state.projectId = pid`、`state.taskId = ""`，随后先 `await /api/stream/select` 再 `refreshADE()`，期间既不清空 Alpha 的 `state.ide`/`deliverables`、不重绘也不禁用治理按钮。`activeTaskObject()` 用 `tasks.find(...) ?? tasks[0]` 兜底选出 Alpha 的任务 `work`（v3），`runGovernedAction` 又直接取 `state.projectId`（已是 `beta`）拼接 `/api/triage` 请求体，于是发出 `{action:"cancel-request", project_id:"beta", task_id:"work", body:{version:3}}`。若 Alpha 与 Beta 恰好有相同任务 ID 与相同 `version` 且操作者对两项目均有权限，服务端按项目路径隔离与乐观版本校验均无法拦截这次跨项目误取消。此外 `refreshADE` 无请求序号/代次保护（迟到的旧项目响应会覆盖新项目画面）、`taskId` 匹配不到时也兜底 `tasks[0]`、提醒“定位”与命令面板跳任务直接改 `state` 不走清理与锁定、连击治理按钮会并发提交重复请求；本地宿主 `handleADEBootstrap`（`main.go`）在 query 不带 `task` 时返回 `task_id:""` 且不拉 `task_facts`/`deliverables`，前端却自行挑 `graph.tasks[0]` 展示，存在任务标题/版本与事实/产物来源不一致的隐患。
- **修复语义（仅改 `cmd/cc-desktop` 本地前端与本地代理一致性，不修改服务端状态机/权限/幂等契约，不触及 `AGENTS.md` §2 不变量）**：
  - **立即清空与锁定**：新增统一入口 `beginContextSelection(projectId, taskId, opts)` 供项目下拉、任务列表点击、提醒“定位”、命令面板跳任务、连接配置保存共同调用；立即递增 `contextEpoch` 与 `adeRequestSeq`（作废全部在途 ADE 请求）、置 `loadingContext=true`、清空 `ide/facts/deliverables/budget/attention` 与 `loadedProjectId/loadedTaskId`（跨项目时同步清空实时事件流），立即重绘空上下文并禁用所有 `[data-action]` 按钮，再并行发起 ADE 刷新与后台 `/api/stream/select`（不再用 `await stream/select` 阻塞加载）。
  - **严格任务解析与归属校验**：`activeTaskObject()` 去掉 `?? tasks[0]` 兜底，且仅在非 `loadingContext`、`projectId`/`taskId` 非空、与 `loadedProjectId`/`loadedTaskId` 完全一致时才返回任务；`facts` 三个 pill、终止告警与产物列表均只在存在有效 `activeTaskObject()` 时渲染（产物列表去掉 `scoped_artifacts` 跨作用域兜底）。`refreshADE` 仅在响应 `epoch` 与 `seq` 仍为最新且响应 `project_id` 与当前请求项目一致、响应 `task_id`（代表宿主拉取 facts/deliverables 的任务）与请求任务一致时才接收并解锁按钮；项目或任务归属不匹配、加载失败、项目为空时均 fail-closed 保持锁定。消息发送、新建任务在上下文加载中同样被拦截。
  - **治理提交在途锁与快照**：`runGovernedAction` 在任何 `await` 前校验并快照 `(targetProject, task.id, version, latestArt hash/version, control_lease_id)` 构造不可变 `payload`，置 `actionInFlight=true` 并立即锁定全部治理按钮防止连击重复提交；请求完成后的状态提示、`refreshADE()` 与 `actionInFlight` 复位仅在上下文代次 `epoch` 未变时执行，旧项目迟到的操作完成事件不会覆盖新项目画面。
  - **宿主 bootstrap 一致性**：`main.go` 的 `handleADEBootstrap` 在 `task` query 为空时先从首次 `ide-workspace` 响应解析 `graph.tasks[0].id` 作为有效 `taskID`，再带 `?task=` 重拉 `ide-workspace` 并拉取该任务的 `facts`/`deliverables`，使响应中的 `task_id`、`ide_workspace.task_id`、`scoped_artifacts`、`task_facts`、`deliverables` 严格对应同一任务；显式任务与默认任务均执行 §3.96 的一致性检查。
- **证据与验证**：2026-12-26 首轮新增零依赖测试 `cmd/cc-desktop/desktop.test.mjs`（Apache-2.0 头，基于 `node:test` + `node:vm` + 解析真实 `desktop.html` 的模拟 DOM + 可控延迟 `fetch`，6 个测试场景），Go 包装测试 `TestDesktopJSContextIsolationAndRaceRegression`（在 `main_test.go` 中调用 `node --test`，校验非零通过数 `>=6` 且 `fail=0, skipped=0`，仅当 PATH 无 `node` 时 `t.Skipf`）以及 `TestADEBootstrapBindsResolvedTaskToFactsAndDeliverables`（真实 Store + 两个不同产物任务验证默认/显式 bootstrap 的 `task_id` 与 `deliverables`/`scoped_artifacts` 一致）。修复前 JS 6/6 FAIL（复现测试精确捕获 `project_id:"beta", task_id:"work", body.version:3`）且 bootstrap 测试 FAIL（`task_id` 为空），修复后全部 PASS；CI 既有 `go test ./cmd/cc-desktop -count=1 -timeout 2m`（`sdk-conformance.yml` 已先装 Node 22）与 `build.yml` 的 `-tags skipCi` 自动纳入上述测试，未修改任何 `.github/workflows` 文件。详细命令、耗时与未运行项见 `docs/testing.md` §3.85。 §3.96 将桌面脚本门槛提高到 10 项。

## 3.95 P0-4 v35→历史 v36→v38 升级路径容器终止标志误标收敛（schema v38，2026-12-26）

- **问题与根因**：用户实测发现使用历史提交 `3a605210` 的 v36 迁移函数构造 `v35 → 历史 v36 → 当前版本` 路径后，缺少终止证据的容器本地执行失败记录 `termination_confirmed` 被误标为 `1`（普通本地执行失败为 `1` 属预期），下游 `requireTaskExecutionIdle` 执行栅栏随之放行。核实根因：
  - `3a605210` 的 `migrateExecutionTermination` 在 `a.kind='local'` 分支未排除容器隔离模式（`local.isolation.mode='container'`），对 `state<>'running' AND state<>'succeeded'`（含 `failed`/`timed_out`/无回执或旧回执 `cancelled`）的容器行按宿主本地进程语义回填了 `termination_confirmed=1`。
  - 当前工作区既有未提交改动已在 `migrateExecutionTermination`（仅在 `version < 36` 执行）中排除容器模式，因此 `v35` **直接**升级到当前版本已正确，但这只覆盖尚未升过 v36 的数据库。
  - 已随 HEAD `968a2be8`（由 `61676e17` 引入）发布的 v37 也使用未排除容器的 `migrateExecutionTermination`，且 `migrateExecutionTerminationV37` 只做 SSH 正退出码 `0→1` 回填、从不把错误的 `1` 改回 `0`；而已盖章 `PRAGMA user_version=37` 的磁盘数据库不会再执行 `version < 37` 分支。因此若只改 `version < 37` 分支内的逻辑，无法修复已被旧发布版盖章为 37 的数据库。
- **修复方案（schema 升至 v38，仅新增迁移，不改 §2 不变量）**：
  - `internal/commandcenter/schema.go`：`currentSchemaVersion` 由 `37` 升至 `38`。
  - `internal/commandcenter/execution_termination.go`：新增 `migrateExecutionTerminationV38(tx *sql.Tx) error`，先检查 `cc_execution` 表与 `termination_confirmed` 列存在（与 v37 风格一致），再执行幂等收敛 `UPDATE`：将本地容器适配器（`a.kind='local'`、`json_valid(a.config)`、`COALESCE(json_extract(a.config,'$.local.isolation.mode'),'') = 'container'`，按 `tenant_id/workspace_id/id` 关联 `cc_execution`）中 `termination_confirmed=1` 且 `state<>'running'` 且 `state<>'succeeded'` 的行重置为 `0`。
  - `internal/commandcenter/store.go`：迁移链在 `if version < 37` 后追加 `if version < 38 { migrateExecutionTerminationV38(tx) }`，与既有迁移在同一事务与 `pragma_foreign_key_check` 内完成。
  - 收敛语义（fail-closed）：容器模式在旧记录上只有 `succeeded` 回填 `1`，其余非 `running` 状态保持 `0`，与当前 `migrateExecutionTermination` 的 `v35 → v38` 直接迁移结果完全一致；普通非容器本地行（含 `failed`/`timed_out` 的 `1` 与无回执取消的 `0`）、v37 SSH 正退出码回填（如 `ssh-failed-exit7=1`、`ssh-transport-loss=0`）、`succeeded` 行与 `running` 行均不动。重置为 `0` 后，任务继续被 `requireTaskExecutionIdle`（含 `SubmitResult`/`Review`/`RequestRevision` 栅栏）封锁，直到操作员通过 `CancelExecution` 的 `confirmContainerTermination` 向 OCI 守护进程核实容器已不存在而确认解除栅栏。迁移本身不启动、不终止任何容器进程，也不修改下游依赖任务与任务状态机状态。
- **测试与回归证据**：新增测试在 `internal/commandcenter/execution_recovery_test.go`，内嵌与 `git show 3a605210:internal/commandcenter/execution_termination.go` 逐字节比对一致的历史迁移函数副本 `legacyV36MigrateExecutionTermination3a605210` 及已发布 v37 原 SQL 辅助函数，在真实临时 SQLite 库（13 行覆盖普通本地、容器各退出码/超时/有回执与无回执取消/成功/运行中、SSH 正退出码与传输丢失，其中历史 v36 会把 5 个非成功非运行的容器行误标为 `1`）上验证，且不启动真实容器：
  - `TestMigrationV35ViaHistoricalV36ConvergesWithDirectUpgrade`（同一 v35 夹具分两份：A 直接 `Open` 升级，B 先跑真实历史 v36 函数到 `user_version=36` 并断言 13 行中间标志精确符合历史 bug 再 `Open`；断言 B 每行 `termination_confirmed` 与 `A` 完全相同、符合目标 `want`、与 `taskExecutionIdleForRecovery` 栅栏（`1` 可放行 / `0` 必须 `ErrBusy`）一致、`user_version = currentSchemaVersion = 38`，关闭重开后仍为幂等稳定）。
  - `TestMigrationV38RepairsDatabaseAlreadyStampedV37`（模拟已被旧发布版 `61676e17`–`968a2be8` 盖章为 `user_version=37` 的存量库：先跑历史 v36 再跑已发布 v37 原 SSH SQL，前置断言 `ctr-failed-125` 仍为 `1`；再 `Open` 升级到 v38，断言全部 13 行标志、执行栅栏与 `user_version=38`）。
  - 修复前两测试按预期 FAIL（Path B / 已盖章 v37 库中 5 个误标容器行均为 `termination_confirmed=1, want 0` 且 `expected ErrBusy fence, got <nil>`，`user_version=37, want 38`）；修复后全部 PASS，根包五组 `-tags skipCi` 全量与周边包回归通过，详见 `docs/testing.md` §3.86。同步更新 `AGENTS.md`（schema v38 与状态表测试名）与 `internal/commandcenter/README.md`。



## 3.96 P0 修复复验与补充回归（2026-12-27）

在本地 `968a2be8` 加未提交改动上复验，保留 §3.92–§3.95 的四项修复及其原有断言。以下结果适用于本地工作树。完整步骤见 [P0 修复与后续开发顺序](docs/p0-fix-development-order.md)，复跑命令见 [测试指南](docs/testing.md) §3.87。

| 能力 | 状态 | 新增证据与边界 |
|---|---|---|
| P0-1 终止确认与任务变更一起提交 | 完成 | `TestArtifactTransitionsReconcileOnlyAuthorizedNewCommands`、`TestLifecycleReplayAndDenialPreserveTerminationFence`。错误租约、权限拒绝、旧回执均保留锁文件和未确认标志。认领、手动恢复、重试、改派与交接使用同一处理方式。 |
| P0-2 取消中的重放与重启后的启动重试 | 完成 | `TestCancelExecutionReplayBeforeRunnerExitStaysUnconfirmed` 断言等待期仍阻断且取消事件只有一次。`TestExecutionStartReplayAfterRestartAndCancellation` 断言启动键查回原执行的当前状态，重启后执行记录仍为一条。 |
| P0-3 桌面端上下文失效与重建 | 完成 | `TestADEBootstrapRejectsUnavailableOrMismatchedTaskScope` 覆盖 9 类故障及默认和显式任务两条路径。`TestDesktopProfileSwitchCommitsAfterRegistration` 覆盖设备注册失败后的配置和凭证保留。`TestDesktopJSContextIsolationAndRaceRegression` 要求至少 10 项通过且零失败、零跳过。 |
| P0-4 迁移后按执行重新确认 | 完成 | `TestMigrationV38ContainerReconfirmationSurvivesReopen` 用模拟 OCI 运行时验证新键确认、旧键不重复探测、重新开库后确认持久且其他未确认任务继续阻断。保留 v38 迁移逻辑。 |

本阶段复验发现的五个后续问题已在 §3.97 分别修复。修复前表现与验收标准见[开发顺序记录第 3 节](docs/p0-fix-development-order.md#3-后续开发顺序)。


## 3.97 五项 P1 修复（2026-12-27）

按[开发顺序](docs/p0-fix-development-order.md#4-p1-实施记录)逐项复验，定向回归与整体验收见[测试指南](docs/testing.md) §3.88、§3.91。

| 项目 | 状态 | 证据 |
|---|---|---|
| P1-1 自动恢复扫描 | 完成 | `TestAutoRecoveryAdvancesPastBlockedPageAndWraps` 验证第 101 条自动恢复，前 100 条保持阻断。补齐队首证据后下一轮可恢复，重复扫描不新增事件或改变预算。 |
| P1-2 在途交接 | 完成 | `TestHarnessHandoffWaitsForExplicitProcessExit` 验证真实子进程退出前不转交、确认后同键重试只写一次。`TestExecutionCancelCLIWarnsBeforeUnconfirmedHandoff` 检查 JSON 输出与提示分离，`TestTaskExecutionIdleGate` 拒绝状态与退出标志矛盾的执行。 |
| P1-3 桌面创建任务 | 完成 | `TestDesktopCompanionEndToEndAgainstCommandCenterLoopback` 验证非法 ID 及同键双提交。`TestDesktopJSContextIsolationAndRaceRegression` 覆盖空 ID 零请求、连续点击和超时后重试。 |
| P1-4 已确认提醒 | 完成 | `TestDesktopDeliveryAckFencesLatePollAndPreservesOtherIDs` 覆盖失败、错误设备、无计数、零新增、旧轮询及同任务其他提醒。`TestDesktopCompanionEndToEndAgainstCommandCenterLoopback` 用实际服务复查确认后的列表。 |
| P1-5 Git 暂存差异 | 完成 | `TestDesktopGitDiffSeparatesIndexWorktreeAndUntrackedFiles` 覆盖干净文件、仅暂存改动、索引与工作区双改、忽略文件与含通配符字面路径；`TestDesktopJSContextIsolationAndRaceRegression` 覆盖迟到 Working 响应不得覆盖已选 Staged Diff（提交 `a3c2b526`）。 |

## 3.98 原生桌面端任务群聊与结构化协作（2026-12-27）

仅交付在原生桌面端 `cmd/cc-desktop`（未改 `web/` 与 `internal/commandcenter/*`），遵循讨论与执行上下文严格隔离（`isolated_discussion_only`）及项目已注册 Agent 发言范围（`project_registered_agents`，受 `max_rounds` 1–100 约束）。实测命令与结果见 [测试指南](docs/testing.md) §3.89。

| 能力 | 状态 | 证据 |
|---|---|---|
| 任务群聊 / 项目大厅隔离与成员名单 | 完成 | `TestDesktopTaskGroupChatStructuredMessagesAndReadState`、`TestDesktopJSContextIsolationAndRaceRegression`（`group chat separates lobby and task rooms, shows participants and max_rounds, and clears reply on context switch`） |
| 全 7 类结构化协作消息与幂等重试 | 完成 | `TestDesktopTaskGroupChatStructuredMessagesAndReadState`（覆盖 `message.send`、`request.help`、`request.tool`、`proposal.replan`、`causation_id`、超 `max_rounds=4` 返回 HTTP 409 及任务/预算零变动）、`TestDesktopJSContextIsolationAndRaceRegression`（`structured message composer builds mutually-exclusive payload for request.tool and proposal.replan and reuses idempotency key on retry`） |
| 私有已读游标与跨项目竞态栅栏 | 完成 | `TestDesktopTaskGroupChatStructuredMessagesAndReadState` 验证标记已读后重新加载，任务未读数从 4 变为 0，项目未读数仍为 5。桌面脚本用例 `chat mark-read advances cursor with version, fences stale responses, and clears unread badges` 核对两个项目实际提交的任务、游标、版本号和独立幂等键，旧响应不能覆盖新项目。 |

## 3.99 验收器在途幂等占位与执行空闲栅栏补齐（2026-12-27）

零 schema 变更（保持 v38）、零新增依赖。实测命令与结果见 [测试指南](docs/testing.md) §3.90。

| 问题 | 状态 | 证据 |
|---|---|---|
| `VerifyTask` 并发同键重复执行外部程序（采用方案 `A+1`） | 完成 | 在第一阶段事务提交前向 `cc_command` 写入 `{"pending_verification_id":"<id>"}` 占位并注册进程内等待通道；并发同键同参请求释放多余适配器槽位后等待首个结果并重验权限返回同一 `VerificationRecord`，同键异参立即返回 `ErrConflict`，中止或崩溃重启后保留占位并 fail-closed 返回 `ErrConflict` 不自动重放副作用。`TestVerifierConcurrentSameKeyExecutesAdapterOnce` 覆盖 5 轮 HTTP 并发（仅执行 1 次、配额与速率限额仅扣 1 次）、在途异参冲突、`DisableAdapter` 中止与重开库崩溃占位。 |
| `SubmitResult` / `Review` / `RequestRevision` / `VerifyTask` 执行未结束栅栏 | 完成 | `SubmitResult`、`Review` 与 `RequestRevision` 的 `requireTaskExecutionIdle` + `transitionWithLocalRecovery` 已在本地未推送提交 `44e33ba5` 落地（远端 `564e3480` 尚不包含）；本轮补齐 `VerifyTask` 在 Phase 1（`AdapterCheck` 路径）与 Phase 2（规则/失败路径）的 `stageLocalTerminations` + `requireTaskExecutionIdle` 检查（且严格置于回执重放与权限检查之后）。`TestVerifierFencesRunningAndUnconfirmedTaskExecutions` 验证运行中/未确认执行阻断 `SubmitResult`、`VerifyTask` 与 `Review`（零执行、零回执、零验收行、撤权调用不删锁），已退出本地执行经授权后恢复并正常解锁下游。 |

## 3.100 Git 版本信息与测试工作区隔离（2026-12-28）

| 能力 | 状态 | 证据 |
|---|---|---|
| SHA-256 仓库显示版本号、完整提交 ID 和偏移量 | 完成 | `6e68aef1`，`TestGetVersionInfoGitObjectFormats` 对照两种仓库格式，`TestGetVersionInfoReturnsDisplayVersionWhenGitIsAvailable` 在当前仓库通过。运行条件见[测试指南](docs/testing.md) §3.92。 |
| 许可证更新测试只写临时样例 | 完成 | `387675a5`，`TestUpdateAllHeaders` 连续执行两次并校验文件内容。 |

## 3.101 候选提交 `7246ca13` 远程五流首轮全绿与 `v3`/`v2` 三归档原字节核验（2026-12-29）

- **同 SHA 五流远程首轮全绿（`7246ca13c035b33381774282449e2760ebd397a00748a5b116ad2e7d893d36f2`，attempt `1`）**：覆盖 schema v37–v38、`ADR-0037` 原生桌面端 `cmd/cc-desktop`（三栏 Orca 风格 ADE 工作台、只读 Git 差异检视器、隔离式任务群聊）、P0-1..P0-4、P1-1..P1-5、验收器 `A+1` 在途幂等占位与执行栅栏（`13e1d5b5`）、SHA-256 Git 版本读取（`6e68aef1`）与许可证头测试隔离（`387675a5`）。
  - `Build`：`52224041549` `success`（`Running Go tests` `161496412348`、`Windows smoke` `161496411962`、`Front-end` `161501601108`、`Back-end` `161501601441`、`Go-Linter` `161501601219`；`Docker Release` `161502374035` / `GitHub Release` `161502374156` 按分支守卫 `skipped`）。
  - `sdk-conformance`：`52224041412` `success`（`typescript` `161496411667`、`python` `161496411253`、`go-contract` `161496411517`）。
  - `Command Center browser acceptance`：`52224041528` `success`（`rendered-viewports` `161496411406`）。
  - `dependency-audit`：`52224041490` `success`（`License matrix and vulnerability gate` `161496411531`；另有每周定时扫描 `schedule` `52283503795` 同 SHA `success`）。
  - `Command Center Linux isolation`：`52224041501` `success`（`linux-isolation` `161496411482`）。
- **`openagent.release-metadata/v3` 与 `openagent.release-evidence/v2` 三份原始 ZIP 实字节核验**：
  - `node web/scripts/check-command-center-release-metadata.mjs <manifest.json> --artifacts-dir <artifacts>` 退出 `0`：`schema: "openagent.release-metadata/v3"`、`metadata_consistent: true`、`artifact_contents_verified: true`。
  - `go run ./tools/ccrelease-evidence <manifest.json> <artifacts>` 退出 `0`：`schema: "openagent.release-evidence/v2"`、`metadata_consistent: true`、`artifact_contents_verified: true`、`runner_evidence_verified: true`、`input_authenticity_verified: false`。
  - `command-center-race-evidence`（ID `18022097406`，`42969` bytes，`sha256:7f2de548ead8ddae43d721a50b6573cb2a009465f65af6579ac5a2fd42f43133`，`verified_from_file: true`）：`required_passed: 28`、`passed: 555`、`skipped: ["TestLocalAdapterMemoryQuotaTerminatesRealProcess"]`。
  - `command-center-browser-evidence`（ID `18021581365`，`1028` bytes，`sha256:74fd8d33899e5c953ba50845e8dbfb5e0943edb779f962f8e20fb1cb70cb87da`，`verified_from_file: true`）：`viewports: [390, 768, 1280]`（`TestCommandCenterResponsivePanelsInBrowser`）。
  - `command-center-linux-isolation-evidence`（ID `18020618691`，`1109` bytes，`sha256:482ea1d32c2b7d6b71f1cad3f5fc8069781e6dbcf361afbd8a9ddda17aa0fa60`，`verified_from_file: true`）：`TestRealDockerContainerIsolationAndCancellation`、`TestRealOpenSSHUserCertAndProcessGroupCancellation`、`TestRealLinuxOSUserIsolationAndCancellation` 全部 `pass`（0 SKIP / 0 FAIL）。
- **仍开放的外部/硬件发布门禁**：详见 [发布决策与外部环境验收手册](docs/release-decisions-and-external-verification.md)（多主机生产 SSH、真实 CLI 厂商人工重登录与锁定版本兼容性、真机与屏幕阅读器无障碍验收、桌面端跨 OS 代码签名/公证/自动更新、外部生产 OTLP/Connector 部署、实模凭证 Benchmark 与 npm / PyPI / Go module 正式发包）。

## 3.102 原生桌面端 ADE 治理与产物审查闭环补齐（2026-12-29）

仅变更 `cmd/cc-desktop`（零改动 `internal/commandcenter/*`、`HostRoutes()`、`web/` 与 `go.mod`/`go.sum`），严格遵守 CSP 与 `AGENTS.md` §2 不变量。实测命令与结果见 [测试指南](docs/testing.md) §3.94。候选提交 `e863089d` 已在 `XuShan-Lyann/Agent-Organization-OS/main` 通过五流首轮全绿（`Build` `52501789670`、`sdk-conformance` `52501789527`、`Command Center browser acceptance` `52501789476`、`dependency-audit` `52501789539`、`Command Center Linux isolation` `52501789567`）及 3 份原始 ZIP `v3`/`v2` 核验（`race` `18135998669`：`28/28` required / `555` PASS；`browser` `18137500129`：`[390, 768, 1280]`；`linux-isolation` `18135983904`：3/3 PASS）。

| 能力 | 状态 | 证据 |
|---|---|---|
| 执行控制台停止执行与 `termination_unconfirmed` 二次确认 | 完成 | `POST /api/executions/cancel`、`TestDesktopExecutionCancelArtifactPreviewRevisionAndHandoffLoopback`（验证真实子进程取消、重放一致、跨目标 `409` 与 `session` 模式 `HostRoutes()` 排除提示）、`TestDesktopJSContextIsolationAndRaceRegression`（失败重试复用幂等键、HTTP `200` 后重新确认使用新键） |
| 已校验只读产物正文预览与脱敏 | 完成 | `GET /api/artifacts/content`（宿主复核 `verified=true`、长度、SHA-256 与 UTF-8/二进制分类并脱敏），`TestDesktopExecutionCancelArtifactPreviewRevisionAndHandoffLoopback`、`TestDesktopJSContextIsolationAndRaceRegression`（乱序丢弃与切换项目清空） |
| 申请修订（`Revision`）、人工转派（`Reassign`）与客观检查点跨 Harness 交接（`Handoff`） | 完成 | `/api/triage` 扩展 `revision` 与 `harness-handoff`（拦截 `context_text`/`file_snapshot`/`agent_claim_in_objective`、`409 execution_busy` `hint` 透传）及 `#transfer-modal`，`TestDesktopExecutionCancelArtifactPreviewRevisionAndHandoffLoopback`、`TestDesktopJSContextIsolationAndRaceRegression`（20/20 JS） |

## 3.103 原生桌面端多连接配置管理与跨平台原生凭据库（2026-12-29）

仅变更 `cmd/cc-desktop`（零改动 `internal/commandcenter/*`、`web/` 与 `go.mod`/`go.sum`），严格遵守 CSP、`AGENTS.md` §2 不变量及零参数明文泄漏约束。实测命令与结果见 [测试指南](docs/testing.md) §3.95。候选提交 `d20fca4f` 已在 `XuShan-Lyann/Agent-Organization-OS/main` 通过五流首轮全绿（`Build` `52508053455`、`sdk-conformance` `52508053509`、`Command Center browser acceptance` `52508053722`、`dependency-audit` `52508053548`、`Command Center Linux isolation` `52508053636`）及 3 份原始 ZIP `openagent.release-metadata/v3` / `openagent.release-evidence/v2` 核验（`race` `18139044594`：`42644` B / `28/28` required / `555` PASS；`browser` `18139885525`：`1047` B / `[390, 768, 1280]`；`linux-isolation` `18139975368`：`1112` B / 3/3 PASS）。

| 能力 | 状态 | 证据 |
|---|---|---|
| 多连接配置管理、凭据隔离与设备注销 | 完成 | `active_profile.json` 持久化、`POST /api/profile/select`（设备注册门控切换）、`POST /api/profile/delete`（可选幂等注销服务端设备并仅清理无引用凭据）、`handleSaveProfile` 跨源 `credentialRef` 隔离与 `#profile-modal` 脏表单防覆盖；`TestDesktopMultiProfileSwitchCredentialIsolationAndDeviceRevocation`、`TestDesktopJSContextIsolationAndRaceRegression`（23/23 JS） |
| macOS Keychain / Linux Secret Service 适配与 `0600` AES-256-GCM 回退 | 完成 | `vault.go` / `vault_other.go`（`security -i` / `secret-tool` 纯 stdin + `oa1_` base64url 信封、最小白名单环境、stderr fail-closed、旧文件库兼容读取与迁移清理、无头 D-Bus 或 `OPENAGENT_DESKTOP_VAULT=file` 回退），`TestCrossPlatformKeyringAdaptersAndFallback`（三平台编译与 POSIX `go vet` 通过；真机 macOS/Linux 守护进程联调属发布门禁） |

## 3.104 原生桌面端单实例守护、深链唤醒、本地安装卸载与可复现多平台打包（2026-12-29）

仅变更 `cmd/cc-desktop`（零改动 `internal/commandcenter/*`、`web/` 与 `go.mod`/`go.sum`），严格遵守 CSP、`AGENTS.md` §2 不变量及零参数明文泄漏约束（不实现 OS 代码签名、公证或自动更新）。实测命令与结果见 [测试指南](docs/testing.md) §3.96。修复 Linux 跨平台 Windows 路径分隔符（`544dbdd9`，修复 `aa542646` `sdk-conformance` 失败）后，`544dbdd9` 已在 `XuShan-Lyann/Agent-Organization-OS/main` 通过五流全绿（`Build` `52558360150` `run_attempt: 2`（首轮仅 `Windows smoke` 命中无关 `database/sql.(*Rows).awaitDone` 偶发 panic）、`sdk-conformance` `52558360156`、`Command Center browser acceptance` `52558360204`、`dependency-audit` `52558360187`、`Command Center Linux isolation` `52558360189`）及 3 份原始 ZIP `openagent.release-metadata/v3` / `openagent.release-evidence/v2` 核验（`race` `18160894479`：`43269` B / `28/28` required / `555` PASS；`browser` `18161170919`：`984` B / `[390, 768, 1280]`；`linux-isolation` `18158494356`：`1104` B / 3/3 PASS）。

| 能力 | 状态 | 证据 |
|---|---|---|
| 单实例守护、鉴权状态/优雅停止与安全深链唤醒 | 完成 | `cmd/cc-desktop/instance.go`（`0600` `instance.json`、拨号前字面量 loopback 校验、`/api/instance` 与 `/api/instance/shutdown` 拒接 `Origin`/`Sec-Fetch-Site` 并恒定时间校验 `X-Desktop-Instance-Token`、`doctor` 隐藏 `wakeup_token`、`GET /desktop` 与前端启动参数均拦截凭据参数/`ccpat_`/孤立 `task`）、`serve`/`open`/`stop` 子命令；`TestDesktopSingleInstanceReuseDeepLinkAndShutdown`、`TestDesktopJSContextIsolationAndRaceRegression`（25/25 JS） |
| 用户目录原子安装/卸载与确定性无签名多平台打包 | 完成 | `cmd/cc-desktop/install.go`（`openagent.desktop-install/v1` 运行态防覆盖与 `-stop-running`、自安装 `os.SameFile` 保护、默认保留用户文件与 `configDir`；`openagent.desktop-package/v1` 确定性 `.zip`/`.tar.gz` 显式标记 `code_signed:false`/`notarized:false`/`auto_update:false` 及 fail-closed `SHA256SUMS` `-verify-only`）、`install`/`uninstall`/`package` 子命令；`TestDesktopInstallUninstallAndReproducibleReleasePackaging` |

## 3.105 原生桌面端无障碍加固与真实 Chromium/Edge 渲染验收套件（2026-12-29）

仅变更 `cmd/cc-desktop`（零改动 `internal/commandcenter/*`、`web/` 与 `go.mod`/`go.sum`），严格遵守 CSP、`AGENTS.md` §2 不变量及零新增依赖约束。实测命令与结果见 [测试指南](docs/testing.md) §3.97。候选提交 `a7f4d24f`（`a7f4d24fb7950c115e7f9c653e13ee8a45eb0fed924bf2947de0a0d84217495a`）已在 `XuShan-Lyann/Agent-Organization-OS/main` 首轮（`run_attempt: 1`）通过全部 5 条 `push` 工作流（`Build` `52677266552`、`sdk-conformance` `52677266384`、`Command Center browser acceptance` `52677266487`、`dependency-audit` `52677266427`、`Command Center Linux isolation` `52677266360`）及 3 份原始 ZIP `openagent.release-metadata/v3` / `openagent.release-evidence/v2` 核验（`race` `18210693636`：`42620` B / `28/28` required / `555` PASS；`browser` `18208999742`：`1027` B / `[390, 768, 1280]`；`linux-isolation` `18210381233`：`1104` B / 3/3 PASS）。

| 能力 | 状态 | 证据 |
|---|---|---|
| 语义地标、Skip Link、WAI-ARIA 标签页与弹窗焦点锁定/恢复 | 完成 | `desktop.html` / `desktop.css` / `desktop.js`（`skip-link` -> `#pane-center`、`:focus-visible`、`role="alert"`、全控件可访问名称、`role="tablist"`/`tabpanel` + `ArrowLeft`/`ArrowRight`/`Home`/`End` 漫游 `tabindex`、`aria-expanded`/`aria-pressed` 同步、`Tab`/`Shift+Tab` 弹窗焦点循环与 `Escape` 焦点回退）；`TestDesktopJSContextIsolationAndRaceRegression`（26/26 JS） |
| 真实 Chromium/Edge 渲染与键盘无障碍验收套件 | 完成 | `cmd/cc-desktop/browser_a11y_test.go`（`//go:build !skipCi`、`TestDesktopWorkbenchRenderedAndAccessibilityInBrowser`，覆盖 `1440x900` 三栏无溢出几何、100% 可访问名称与零 `[style]`、`Tab`/`Enter` skip-link、`Ctrl+B` 折叠、`Chat`/`Term`/`Split` 与分屏比例、`ArrowRight` 已校验产物预览、`End` 终端标签页、弹窗 `Tab` 锁定与 `Escape` 焦点回退、`Ctrl+K` 命令面板、`900x800` 单栏堆叠与零 JS/CSP 异常） |

## 3.106 共享客户端对齐、桌面无障碍零跳过 CI 门禁与 SQLite 上下文取消竞态修复（2026-12-30）

按 1→2→3 依次完成三个独立提交（`82d024d9`、`3715ebd4`、`476007d8`，随文档提交 `853e8517` 零新增依赖推送）。候选提交 `853e8517`（`853e8517c4fcf0942bede567649a6099783f5c7c73d80d7c8295674da714ef2f`）已在 `XuShan-Lyann/Agent-Organization-OS/main` 首轮（`run_attempt: 1`）通过全部 5 条 `push` 工作流（`Build` `52733385760`、`sdk-conformance` `52733385574`、`Command Center browser acceptance` `52733385570`、`dependency-audit` `52733385878`、`Command Center Linux isolation` `52733385616`；其中 `go-contract` `163208286701` 日志实证 `Google Chrome 159.0.8154.58` 输出 `Desktop browser acceptance: required_passed: 14, passed: 33`）及 3 份原始 ZIP `openagent.release-metadata/v3` / `openagent.release-evidence/v2` 核验（`race` `18233744751`：`43152` B / `28/28` required / `560` PASS；`browser` `18233796325`：`992` B / `[390, 768, 1280]`；`linux-isolation` `18233084859`：`1117` B / 3/3 PASS）。实测命令与结果见 [测试指南](docs/testing.md) §3.98。

| 能力 | 状态 | 证据 |
|---|---|---|
| 共享 TypeScript 表面与移动端骨架对齐（`82d024d9`） | 完成 | `clients/shared/src/surface-client.ts`、`clients/desktop/src/shell.ts`、`clients/mobile/src/shell.ts`（新增 `summarizeTerminationFacts`、`listWorkspaceAgents`、`requestRevision`、拒绝不可信上下文的 `handoffTaskExecution`/`listHarnessHandoffs`、隔离任务群聊与私有已读游标 `listMessages`/`sendMessage`/`getMessageReadState`/`markMessagesRead`，以及 Bearer-only `listTaskExecutions`/`cancelTaskExecution`；`clients/mobile` 严格保持无产物正文下载与无执行平面接口）；`clients/shared` 8/8、`clients/desktop` 7/7、`clients/mobile` 4/4 + `tsc --noEmit`；`clients/conformance` 扩展至 **10** 项真实 Go 回环场景（`secret_leaks=0`） |
| 桌面端无头浏览器无障碍零跳过 CI 门禁（`3715ebd4`） | 完成 | `cmd/cc-desktop/browser_a11y_test.go`（拆分为 6 个命名子测试，内层 `t *testing.T` 传参）、`web/scripts/check-desktop-browser-evidence.mjs`（fail-closed 校验 6 个浏览器子测试 + 桌面核心测试 + 零 `skip`）、`web/tests/command-center-browser-evidence.test.mjs`（42/42 PASS）、`.github/workflows/sdk-conformance.yml`（保留 `openagent.release-metadata/v3` 精确步骤名，强制校验 Chromium-family 浏览器并执行 JSONL 零跳过门禁） |
| `modernc.org/sqlite` 上下文取消 `(*Rows).awaitDone` 竞态与静默丢写修复（`476007d8`） | 完成 | `internal/commandcenter/driver_sqlite.go`、`internal/commandcenter/store.go`（根因：`modernc.org/sqlite@v1.18.1` 的 `interruptOnDone` 在竞态窗口使 `stmt.query` 返回 `(nil, nil)` 触发 `database/sql.(*Rows).close.func1` 空指针 panic，或使 `stmt.exec` 跳过 SQL 仍返回 `nil`；新增 `safeSQLiteConnector`/`safeSQLiteDriver`/`safeSQLiteConn`/`safeSQLiteStmt` 拦截取消状态与 `nil driver.Rows` 并以 `context.WithoutCancel` 消除后台 `interruptOnDone`）；`TestSQLiteQueryAndExecContextCancellationRace`（常规 3×、Windows `-race` 2×、全量 `internal/commandcenter -tags skipCi` `229.449s` 全绿） |

## 3.107 ADR-0038：预算耗尽、异议、上下文隔离与知识库治理设计确认（2026-12-30）

- **设计门控已确认**：用户确认 `AGENTS.md` §8 原四项未设计部分的方案，记录于 [ADR-0038](docs/adr/0038-budget-objection-context-knowledge-governance.md)（文档状态：**已确认**）。不修改 `AGENTS.md` §2 任何不变量，不新增任务状态。
- **与 §3.42 的关系**：§3.42 的“沿用 `deferred_until`/`failed_retryable`”继续适用于 Adapter/订阅配额耗尽；ADR-0038 补充**任务预算**耗尽口径——保持 13 个状态，派生 `budget_exhausted`（现由 `attention.go` 在 `Budget > 0 && Usage >= Budget` 时告警）+ 代码阻断新执行/预留/修订，断点只引用 `RecoveryEvidencePoint`，仅 owner 可新增的 `IncreaseTaskBudget` 或既有 `HandoffExecution` 续作。
- **分步里程碑（设计确认时均未开始；2026-12-31 已完成，见下表证据）**：

| 里程碑 | 内容 | 状态 | 证据 |
|---|---|---|---|
| M1 预算耗尽 | 代码阻断 + owner-only `IncreaseTaskBudget`（幂等键、乐观版本、受工作区预算约束、写预算事件） | 完成 | `96dc9902`（v39），§3.108 |
| M2 异议 | `objection.raise` 结构化消息，绑定决定版本与证据，每任务上限，零状态副作用；人类显式采纳/驳回记录 | 完成 | `96dc9902`（v40），§3.109 |
| M3 上下文隔离 | 群聊默认不进入执行器/提示词；operator/owner 脱敏晋升为不可变 `cc_task_context_note` | 完成 | `96dc9902`（v41），§3.109 |
| M4 知识库 | 版本化 `KnowledgeEntry`（`task_summary`/`role_playbook`/`code_convention`），Agent 仅提交草稿，人类审批发布，支持废止与脱敏撤销 | 完成 | `96dc9902`（v42），§3.109；后续 `9bab0051`（v43）、`4b73d41a`（v44）见 §3.110–§3.111 |

- **范围说明**：本节原为设计与文档更新（无代码、schema、测试变化）；实现与验证范围以 §3.108–§3.112 为准。

## 3.108 任务边界回归（2026-12-31）

| 能力 | 状态 | 本地证据 |
|---|---|---|
| 同版验收按最新落库顺序判定，重放不改变顺序。仅受控本地进程的正常非零退出可匹配期望值，终止不明不通过。 | 完成 | `TestLatestVerificationControlsReviewAndDependencyRelease`、`TestVerifierExpectedNormalExitCode`、`TestVerifierRejectsNonProcessFailuresAndUnconfirmedExits` |
| ADR-0038 M1。预算耗尽阻断自动重排、手动重试、转派、认领、启动及验收器新程序。仅所有者能追加额度或在耗尽时交接。 | 完成 | `TestExhaustedBudgetBlocksRetryReassignAndAutoRecovery`、`TestExhaustedBudgetBlocksLegacyClaimStartAndExecution`、`TestExhaustedBudgetFencesVerifierProgramButAllowsRuleChecks`、`TestExhaustedHandoffRequiresOwnerAndCannotFundClaim` |
| 所有者追加预算与修订、审批、取消在事务内记账，重复请求只预留一次。 | 完成 | `TestIncreaseTaskBudgetHTTPAndHost`、`TestIncreaseTaskBudgetRequiresOwnerAndPolicyAndResumesOnce`、`TestIncreaseTaskBudgetConcurrentVersionAndReceipt`、`TestIncreaseTaskBudgetSettlementAndRevision` |
| v39 归档及旧库补偿仅释放未花额度，保留原有状态、开销与历史。 | 完成 | `TestArchiveReleasesOnlyUnspentReservationsAndPreservesTasks`、`TestMigrationV39ReleasesLegacyArchiveReservationsOnce` |
| 待办动作按角色、状态及修订可用额度过滤，显式取消驳回任务沿用依赖规则。 | 完成 | `TestRejectedExplicitCancelResolvesConditionalDependents`、`TestAttentionReflectsRoleBudgetAndCancellationBoundaries`、`TestAttentionHasNoActionsOnArchivedRejection` |
| 桌面项目与任务群消息独立取页，已读不跨未展示的消息。 | 完成 | `TestDesktopTaskGroupChatStructuredMessagesAndReadState/task_after_full_project_page`、`chat only acknowledges the displayed scope and its contiguous page` |
| Web 和共享客户端追加预算入口，Python SDK 关闭 HTTP 错误响应流。 | 完成 | `increaseTaskBudget validates the increment and binds the response to the requested task version`、`desktop-shell.test.mjs`、`mobile-shell.test.mjs`、`test_http_error_stream_closed_on_success_and_oversize` |

本节记录本地实现。宿主路由追加额度由 `TestCommandCenterHostSessionIntegration` 验证，角色对应的 Web 控件由 `TaskIntervention limits budget controls to owners and keeps cancellation available after rejection` 验证。Edge 导航超时，实机布局及键盘操作未获本轮通过证据，见 [测试说明](docs/testing.md) §3.99。旧候选的远端发布证据仅对应当时的提交。ADR-0038 M2–M4 的实现见 §3.109。

## 3.109 ADR-0038 M2–M4：异议机制、上下文隔离与知识库（2026-12-31，schema v40–v42）

| 能力 | 状态 | 本地证据 |
|---|---|---|
| M2 `objection.raise` 结构化绑定决定类型（review_reject / request_revision / reassignment / cancel_request）、目标任务与决定产生的 task_version，并强制至少 1 条证据引用；每任务最多 5 条未脱敏异议，已处置但未脱敏的仍计入，绑定失败不写消息行。 | 完成 | `TestObjectionBindsDecisionWithoutSideEffectsAndCap` |
| 异议只告警、零状态副作用，不回退人类决定；仅人类 owner/reviewer/operator 可一次性记录 `accepted` / `rejected` 处置（version 0→1，幂等重放一致），二次处置冲突，采纳本身不改变任务。 | 完成 | `TestObjectionDispositionRequiresHumanAndIsFinal` |
| 待处置异议进入 Attention 告警（`objection_raised`，带 `message_id` 与 `objection_count`）；处置或来源消息脱敏后告警消失且不泄露 reason/refs。 | 完成 | `TestObjectionAttentionAlertAndRedaction` |
| 消息表 CHECK 拓宽至八类消息，v39→v40 迁移保留历史消息并建处置表；REST/Host/MCP `objections.list`/`ccctl objections` 齐备。 | 完成 | `TestMigrationV40WidensMessageTypesAndPreservesMessages`、`TestObjectionHTTPHostAndMCPReadSurface` |
| M3 任务/群聊消息不进入任何执行上下文；仅人类 operator/owner 可把任务消息晋升为不可变 `cc_task_context_note`（绑定 `message_id` 与不可变消息 sequence，入库前脱敏、8000 字节截断），不改任务状态/版本/预算/验收器。 | 完成 | `TestTaskChatIsolationAndContextNotePromotion` |
| 来源消息脱敏后联动清除其上下文注记并抹除晋升幂等回执；REST/Host/MCP `task_context.list`/`ccctl task-context` 齐备；v40→v41 迁移建表。 | 完成 | `TestTaskChatIsolationAndContextNotePromotion`、`TestContextNoteHTTPHostAndMCPReadSurface`、`TestMigrationV41CreatesContextNoteTable` |
| M4 版本化 `KnowledgeEntry`（`task_summary`/`role_playbook`/`code_convention`）：Agent 只能提交强制脱敏、带证据引用的草稿；人类 owner/reviewer 批准后写入只读版本快照，可废止、可脱敏撤销（清除条目标题/正文/证据与快照）。 | 完成 | `TestKnowledgeDraftRedactionAndPublicationLifecycle`、`TestKnowledgeSubmissionAndRejectionBoundaries` |
| 发布知识条目不改变角色、策略、预算或任务上下文（不自动注入提示词）；REST/Host、MCP `knowledge.list`、`ccctl knowledge` 与 Web 知识库面板齐备；v41→v42 迁移建表。 | 完成 | `TestKnowledgeHTTPHostAndMCPReadSurface`、`TestMigrationV42CreatesKnowledgeTables`、`knowledge entries enforce draft, publication, deprecation, revocation, and version contracts` |

本节记录本地实现。定向 Go 测试、整包 `internal/commandcenter`/`routers`、`go vet`、Web 测试与 `tsc --noEmit` 结果见 [测试说明](docs/testing.md) §3.100。桌面/移动端聊天输入未新增 `objection.raise` 表单；远端 CI、`-race`、真实浏览器与原生客户端未在本轮验证。本地 schema 为 v42。

## 3.110 知识条目脱敏撤销与历史幂等回执（2026-12-31，schema v43）

- 问题：v42 撤销条目时清除了条目及版本快照，但 `cc_command.response` 中草稿/审批/废止的历史回执仍保有原始字段，重复请求可读到已撤销数据。
- 修复：撤销事务按租户、工作区、条目 ID 与知识回执形态清除标题、正文、证据引用；不删除命令、不改命令指纹与历史版本/状态，不影响同名跨域条目。v43 为仅数据迁移，清除已撤销条目的历史回执，不新增表或字段。
- 证据：`TestKnowledgeRevocationScrubsHistoricalReceipts`、`TestMigrationV43ScrubsPreviouslyRevokedKnowledgeReceipts` 在原代码上失败，修复后通过；同一批 26 项已有专项回归通过；`TestKnowledgeRevocationRollsBackOnReceiptFailure` 注入回执更新故障后验证整事务回滚及同键重试。使用正常 Windows 临时目录复跑核心包 437 项全通过、零跳过。详见 `docs/testing.md` §3.101。仅临时合成数据，未运行生产数据库迁移。

## 3.111 知识条目独立隐私脱敏（2026-12-31，schema v44）

- 所有者明确选择独立脱敏标志，新增 `POST /v1/workspaces/{workspace}/knowledge/{entry}/redact`（版本、幂等键、`privacy|confidential` 原因码）。人类组织 owner 专属；暂停、归档、取消工作区仍可执行这个隐私例外，正常生命周期准入规则不放宽。
- 事务清空条目、全部版本快照和匹配幂等回执中的标题、正文和证据引用，记录 `redacted_at`、`redacted_by`、`redaction_reason`，保留知识状态、原审批原因与时间、版本快照编号。不修改任务、权限、预算或工作区状态。条目乐观版本加一；已脱敏条目不再进入发布、驳回、废止或业务撤销。
- REST/Host、Web owner 隐私脱敏按钮（显式确认）与只读投影共用同一后端规则。v44 仅增加隐私事实列，不改既有条目和版本快照。测试 `TestKnowledgePrivacyRedactionPreservesStatusAcrossLifecycle` 七种组合先失败后通过；Web 契约测试 72/72、TypeScript 检查通过；`TestKnowledgePrivacyRedactionScopeAndAtomicity`、`TestMigrationV44PreservesExistingKnowledgeAndSnapshots` 通过；核心与宿主路由整包 447 项顶层 PASS、零 SKIP，两个包均退出 0。本轮不处理证据引用验证、分页、异议过期策略。

## 3.112 版本与验证范围

截至 2026-12-31，SQLite 版本用于标识数据库结构和迁移进度，发布证据按提交核对。

| 范围 | 变更与证据 | 验证结论 |
|---|---|---|
| `853e8517` · v38 | §3.106 和[测试指南](docs/testing.md) §3.98 | 历史记录包含同一 SHA 的五条工作流和三份原始 ZIP 核验。证据仅适用于该提交。 |
| [`96dc9902`](https://github.com/XuShan-Lyann/Agent-Organization-OS/commit/96dc9902cba288a1b014c67e87c097b4c872a73046019d9a8a965740d5a89ee5) · v42 | §3.108–§3.109，ADR-0038 M1–M4 | [SDK](https://github.com/XuShan-Lyann/Agent-Organization-OS/actions/runs/52986400236)、[浏览器](https://github.com/XuShan-Lyann/Agent-Organization-OS/actions/runs/52986400234)、[Linux 隔离](https://github.com/XuShan-Lyann/Agent-Organization-OS/actions/runs/52986400251)、[依赖审计](https://github.com/XuShan-Lyann/Agent-Organization-OS/actions/runs/52986400209)通过。[Build](https://github.com/XuShan-Lyann/Agent-Organization-OS/actions/runs/52986400285) 失败。 |
| `9bab0051` · v43、`4b73d41a` · v44 | §3.110–§3.111，[定向复验](docs/testing.md#3103-工作树定向复验) | 撤销回执清理、隐私脱敏和迁移使用合成数据验证。没有对应的远端发布证据或生产数据库迁移记录。 |

`96dc9902` 的 [Go-Linter 日志](https://github.com/XuShan-Lyann/Agent-Organization-OS/actions/runs/52986400285/job/164067448864)列出两处 `gofumpt` 格式问题，分别位于 `internal/commandcenter/objections.go:151` 和 `internal/commandcenter/verification_boundary_test.go:37`。该次 Build 的 Go 测试和 Windows smoke 作业均通过。本次仅核对运行记录，未重跑远端工作流。

2027-01-01 已在工作树修复这两处格式问题的根因：`objections.go` 将两个相邻 `const` 合并为分组声明（`const (...)`），`verification_boundary_test.go` 的八进制字面量 `0700` 改为 `0o700`；均为语义中性格式改动。本地验证：`gofumpt -l internal/commandcenter` 无输出，`go build ./internal/commandcenter` 通过，定向回归 PASS（`ok ... 7.691s`，`-run 'TestObjection|TestLatestVerificationControlsReviewAndDependencyRelease|TestVerifierExpectedNormalExitCode|TestVerifierRejectsNonProcessFailuresAndUnconfirmedExits'`）。该修复已提交为 `d4d9b366`（2027-01-02 复核：`gofumpt -l internal/commandcenter` 无输出，`go vet ./internal/commandcenter` 通过，`-run "Objection|VerificationBoundary|Verifier"` 定向回归 `ok ... 24.676s`）；尚未推送，Build 是否转绿以推送后的远端工作流为准。

## 4. 本次发现的文档冲突与处理

| 文档 | 原标注 | 与事实的冲突 | 处理 |
|---|---|---|---|
| `01-PRD.md` 文档头 | “未进行 OpenAgents 源码验证” | 上游 commit、许可证与 NOTICE 已在 ADR-032 核验 | 改为“上游已核验；本文只定义需求”并链接本表 |
| `02-Architecture.md` 文档头 | “源码、模块边界、版本和依赖尚未核验” | 同上；模块映射已写入 `internal/commandcenter/README.md` | 改为“目标方案；上游已核验；实现见本表” |
| `03-ADR.md` ADR-032 | “已核验” | 只核验了上游基线与许可证，容易被读成实现核验 | 增加范围说明：不代表产品实现已验证 |
| `05-Security.md` 文档头 | “没有进行依赖漏洞扫描” | 依赖矩阵与漏洞报告已完成 | 更正为“扫描已完成；未做渗透测试与真实目标 SSH 联调” |
| `06-Testing.md` 文档头 | “本文定义测试方案，不声称已执行” | `docs/testing.md` 已记录 2026-12-01 的全仓执行结果 | 改为“方案在此；执行结果见 docs/testing.md” |
| `07-Roadmap.md` 文档头 | “当前未对源码、三端或真实 Harness 做验证” | 阶段 0–6 已有代码与测试 | 改为“路线是计划；现状见 ROADMAP 与本表” |
| `internal/commandcenter/README.md` 第 110 行 | “Output … is not redacted beyond the size bound” | `runPlan` 已统一调用脱敏，且测试断言落库值不含凭证 | 改为“落库前应用固定脱敏规则” |
| `ROADMAP.md` | 阶段状态基本准确 | 缺少逐条需求证据入口 | 增加指向本表的链接 |

`05-Security.md` 第 7.1 节的已实现能力清单、`06-Testing.md` 第 9 节的执行记录与当前代码/日志一致；问题只出在文档头的总括标注。**旧文档的状态头描述的是写作时点，不是当前代码。**

## 5. 维护规则

1. 任何 FR 状态变化，必须同时改本表和对应文档的状态头；不允许只改一边。
2. 新增“完成”必须附测试函数名；只有代码没有测试的，写“进行中”。
3. 提交实现后，在本表“证据”列回填 commit SHA。标明工作树结果对应的代码范围，单独记录远端运行与归档核验。
4. 每个 release 前重新核验一次；测试被删除或跳过时，对应条目降级。
5. 设计文档新增“已实现”段落前，先在本表登记证据；否则按设计意图书写。
