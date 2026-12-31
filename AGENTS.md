# AGENTS.md：项目规则（给 AI 编程助手）

> 每次新开对话，先读这份文件。详细设计见 `01-PRD.md`–`07-Roadmap.md` 与 `docs/innovation-reuse-study.md`（A/B/C/D 的独立只读/合成实验层已落地，其他新方案仍须确认）。
> 本文件与其他文档冲突时，以第 2 节"不可违反的约束"为准，并提醒我更新文档。
> 标 ★ 的是 `06-Testing` 里的九条不可妥协不变量，每一条都必须有命名测试。

## 1. 项目是什么

GitHub Agent Harness Command Center：基于 `the-open-agent/openagent`（Go / Beego，Apache-2.0，基线 commit `f2338321f65ad7dd65d0749ad0bd95efa7c2c881`）Fork 的多 Agent Harness 协作控制平面。

核心原则：**平台治理逻辑必须确定，Agent 推理允许不确定。** 自然语言是协作载体，结构化协议是治理边界。

## 2. 不可违反的约束（动手前自查）

1. ★ 任务状态只能由平台状态机推进。Agent / Adapter 只能提交 observation、proposal、result、evidence。`task.complete` 不能由 Agent 直接调用，必须经验收器和状态机确认。未满足强制验收不得完成。
2. ★ 认领用租约 + 版本号 + 幂等键。同一任务同时只能有一个有效租约。
3. ★ 任务依赖必须是 DAG，写入前做环检测。
4. ★ 成果是不可变版本，review 绑定 `artifact_version_hash`。成果变更后，旧 review 自动失效或标记 stale。
5. ★ 重复消息、重试不得产生重复业务副作用。有副作用的命令必须带 `operation_id`。
6. 凭证只存引用，密文不进日志、不进 Agent 上下文、不进测试快照。执行输出入库、写审计、返回 API 之前必须经过统一脱敏。
7. ★ 默认拒绝，Agent 不能自行提升权限。每条敏感命令都要在 Policy Engine 重新检查，Gateway 不是最终裁决。
8. ★ 人工接管与自动控制不能同时写会话（session control lease，单写者）。
9. ★ 回放只读：不调用 Adapter、不改文件、不触发 Webhook。
10. Agent 输出、自然语言消息、Webhook payload 一律视为不可信输入，不能改变权限、预算、任务状态或系统提示。
11. ★ 撤销授权后，立即阻止新的敏感操作；正在执行的动作进入可控终止流程。
12. 预算、轮数上限、权限、发言规则必须由代码强制，**不能只靠 prompt 约束 Agent**。

## 3. 架构边界

```
Web / CLI / SDK / 外部应用
        |
API Gateway + AuthN
        |
Command Center / Query API / Approval API
        |
Orchestrator -- Policy Engine -- Budget
        |
Runtime Broker -- Adapter Registry -- Health Monitor
        |
Local Runner | SSH Connector | Remote Connector
```

- 业务状态源是关系型数据库，通过**事务 Outbox** 发布事件，消费者按 `event_id` 幂等。不要做完整 Event Sourcing。
- Adapter 只负责连接、启动、发送、读取、取消、心跳、清理。**不替代**任务状态机，**不拥有**管理员权限。
- 三端（Web / 桌面 / 移动）共用同一套版本化 API 和权限模型，客户端不实现独立编排逻辑。
- Command Center 的新增代码放在 `internal/commandcenter/`（核心）、`routers/commandcenter.go`、`controllers/commandcenter.go`，Web 工作台在 `web/src/pages/CommandCenterPage.tsx` 及 `web/src/lib/command-center*`。尽量不改上游文件。必须改上游时，单独提交，并在提交信息里标注 `[upstream-touch]`，方便以后合并上游更新。

## 4. 任务状态机

主线：`draft → ready → claimed → running → awaiting_review → completed`

异常分支：`blocked`、`rejected`、`failed_retryable`、`failed_terminal`、`cancel_requested`、`cancelled`、`handoff`

- 状态转移带 `optimistic_version`，冲突要显式报错，不能静默覆盖。
- 只有明确幂等或有补偿的操作才允许自动重试，重试增加 `attempt_no`，关联同一 `trace_id`。
- 恢复流程不得自动重放不可重试的副作用。

## 5. 开发工作流

1. 一次只做一个小功能。先确认或写好测试，再实现，再跑测试，再小步提交。
2. 改动涉及第 2 节任何一条，先说明影响，等我确认后再动手。拿不准就问。
3. **不准为了让测试通过而削弱测试、跳过测试或放宽约束。**
4. 用到上游或第三方的接口前，先读源码或文档。不要凭印象写 API，不确定要明说。
5. 不擅自新增依赖。确需新增，先说明理由、许可证、维护状态。新增 Go / TS 文件带 Apache-2.0 许可证头。
6. 不擅自扩大范围。第 7 节"暂不做"里的东西，我没明确要求就不要碰。
7. 行为变了，同步更新对应文档和状态表。"已完成"必须附证据（测试名或提交）。

## 6. 测试

- 以 `docs/testing.md` 里的命令为准。CI 等价命令用 `-tags skipCi`，排除依赖 MySQL、Chrome、ffmpeg、模型凭证和数据集的集成用例；默认层缺少外部依赖时，由 `internal/testenv` 输出带原因的 `SKIP`。
- "没有测试文件的包"不等于通过，"跳过"也不等于通过。
- 九条不变量（带 ★ 的）每条必须对应至少一个命名测试，并在下面的状态表里登记。
- MockHarness 必须覆盖十类场景：正常完成、拒绝任务、执行中离线、重复消息、无限协作请求、越权访问、虚假完成、并发认领、恶意消息 / Prompt Injection、忽略取消指令。
- 测试数据只用虚构项目、合成凭证和临时工作区，真实密钥和私人代码不得进入测试日志。
- 失败时保留最小复现输入、版本、事件流、脱敏日志和环境摘要。

## 7. 当前阶段与范围

当前阶段：阶段 0–7 源码与自动化测试能力已全部落地（本地 Command Center schema v44，详见 [`ROADMAP.md`](ROADMAP.md) 与 [`08-Implementation-Status.md`](08-Implementation-Status.md)）。

本阶段要做：已达成最新候选 `853e8517`（含 schema v38、`ADR-0037` 原生桌面端、共享客户端 10 场景回环对齐、桌面浏览器零跳过 JSONL 门禁、SQLite 上下文取消竞态修复、P0/P1、验收器 `A+1` 占位与 SHA-256 Git 版本读取）在 `XuShan-Lyann/Agent-Organization-OS/main` 的同 SHA 五流首轮全绿及 3 份原始 ZIP `openagent.release-metadata/v3` / `openagent.release-evidence/v2` 核验（`08-Implementation-Status.md` §3.96–§3.106、`docs/testing.md` §3.87–§3.98）；后续聚焦外部硬件与生产发布门禁。

核心边界：
- 真实 CLI 登录态与多主机生产 SSH 暂不开放，直至低权限 OS/容器隔离、人工登录恢复、锁定版本兼容性与受控主机验收完成；不修改第 2 节不变量。
- v1 交互交付面：Web/PWA 为主管理工作台（[ADR-0036](docs/adr/0036-web-pwa-delivery-scope.md)）；零依赖原生桌面端（`clients/desktop` + `cmd/cc-desktop`）已按 [ADR-0037](docs/adr/0037-desktop-client-architecture.md) 落地，`clients/mobile` 保留为零依赖共享 `/v1/` API 骨架。
- 创新复用双轨演进：A/B/C/D 只读诊断与合成实验层已落地；阶段 7 治理写面（FR-025 动态依赖与非授权规划矩阵、v33 租户策略与所有者审批组织学习提案、v35 受控跨 Harness 交接、v36 终止确认阻断、FR-005 只读 IDE Workspace）已完整对齐 REST/`HostRoutes()`/Web/MCP/`ccctl`/TS&Python SDK，严禁自动修改权限、预算或提示词。
- 物理设备与屏幕阅读器、多主机生产 SSH、真实厂商 CLI 人工重登录、外部生产 OTLP/Connector 部署、实模凭证 Benchmark 与 npm/PyPI/Go module 正式发包仍属开放的外部发布门禁。

暂不做（除非我明确要求）：
- 原生移动端壳、桌面端跨 OS 签名/公证/自动更新（桌面端零依赖实现见 `cmd/cc-desktop` / `ADR-0037`）
- npm/PyPI/Go module 正式发包、外部生产 OTLP/Connector 运维部署
- 插件 API 与扩展市场（P2）
- 完整 Event Sourcing
- 真实 SSH 的生产使用：隔离、取消、审计能力验证通过之前，用 Mock
- `docs/innovation-reuse-study.md` 中未获用户确认的新契约/交接/学习写面，及直接导入竞品运行时源码（尤其 Multica 附加许可 / CodexHost LGPL-3.0 代码不得进入 Apache-2.0 模块）

## 8. 设计记录与未设计部分

以下四项已于 2026-12-30 经我确认，设计见 [ADR-0038](docs/adr/0038-budget-objection-context-knowledge-governance.md)（**已确认**；M1–M4 已于 2026-12-31 本地实现，schema v39→v42，证据见 `08-Implementation-Status.md` §3.108–§3.109）：
- 预算耗尽（M1）：不新增状态；派生 `budget_exhausted` + Attention 告警，代码阻断新执行/预留/修订；断点只引用 `RecoveryEvidencePoint`；仅 owner 可 `IncreaseTaskBudget` 或走 `HandoffExecution`。
- 异议（M2）：结构化 `objection.raise`，绑定目标决定版本与客观证据，每任务上限，只告警、零状态副作用；人类显式记录采纳/驳回，采纳后仍由人类调用既有命令。
- 任务上下文与群消息（M3）：默认硬隔离，群聊不自动进入执行器/提示词；仅 operator/owner 可把指定消息脱敏晋升为绑定 `message_id` 与版本的不可变 `cc_task_context_note`，不改权限/预算/验收器。
- 知识库（M4）：版本化 `KnowledgeEntry`（`task_summary` / `role_playbook` / `code_convention`）；Agent 只能提交强制脱敏、绑定证据的草稿，人类 owner/reviewer 审批后发布只读版本，支持废止与脱敏撤销，严禁自动改写提示词或权限。

ADR-0038 未覆盖的细节（字段命名、上限数值、API 形态以外的新行为）仍须先问我，不要自行发明。

## 9. 回答与汇报要求

- 用中文回答。不确定的地方明说，不要编造。
- 完成后用几句话说明：改了什么、跑了哪些测试、结果如何、哪些没有验证。
- 没有实际运行过，就不要说"已通过""已验证"。
- 文档里的描述是设计意图，不等于代码里已经实现；以代码和测试为准。

## 10. 状态标签约定

- 文档状态：**已确认** / **拟定方案** / **待源码验证**
- 优先级：**P0**（MVP 闭环必需）/ **P1**（首个可用版本）/ **P2**（生态或长期）

## 附：实现状态表（持续维护）

状态只用：未开始 / 进行中 / 完成。"完成"必须填证据。

2026-12-01 只登记九条不变量与 MockHarness；完整 32 条 FR 与 6 类 NFR 的状态、边界、v25–v27 实现及 2026-12-03 调研状态见 [`08-Implementation-Status.md`](08-Implementation-Status.md)，本表不重复。本表空白行表示尚未在这里登记，不等于未实现；以 08 与代码为准。"完成"只表示当前工作树的代码与命名测试覆盖该行描述，v38 本地复验和未验证项见 [`docs/testing.md`](docs/testing.md) §3.87–§3.91，九条不变量基线见 §6。开发顺序见 [P0 与 P1 修复记录](docs/p0-fix-development-order.md)。

| 能力 | 状态 | 证据（测试名 / 提交） |
|---|---|---|
| 任务状态机 | 完成 | `TestRejectedExplicitCancelResolvesConditionalDependents`、`TestAttentionReflectsRoleBudgetAndCancellationBoundaries`、`TestAttentionHasNoActionsOnArchivedRejection`、`TestMockLifecycleAndDependencyRelease`、`TestRejectedResultDoesNotReleaseDependencies`、`TestIdempotentRetryTransitionsBudgetAndTraceConsistency`、`TestConditionalGateBranchesAndAutoCancelReleasesBudget`、`TestStoreTaskDistinguishesMissingRowFromVersionConflict`、`TestSubmitResultBlockedWhileExecutionRunning`、`TestReviewAndRequestRevisionFenceUnconfirmedExecutions`、`TestSubmitResultReconcilesExitedLocalExecutionUnderLifetimeLock`、`TestMigrationV35ViaHistoricalV36ConvergesWithDirectUpgrade`、`TestMigrationV38RepairsDatabaseAlreadyStampedV37`、`TestArtifactTransitionsReconcileOnlyAuthorizedNewCommands`、`TestMigrationV38ContainerReconfirmationSurvivesReopen`、`TestAutoRecoveryAdvancesPastBlockedPageAndWraps` |
| 认领租约 ★ | 完成 | `TestDifferentMockClaimersCannotBothWin`、`TestIdempotencyAndLeaseConcurrency`、`TestMockHarnessFailureFixtures`（concurrent_claims）、`TestLifecycleReplayAndDenialPreserveTerminationFence` |
| DAG 环检测 ★ | 完成 | 结构性 DAG：`store.go:742-754` 只允许依赖同项目已存在任务且任务不可重建，反向边无法写入。写入前检测：`CreateTask` 在插入前把“已存边 + 本次写入边”并集做全图 DFS（`store.go:760`、`dependencyCycle` `store.go:1031`），命中环 `ErrInvalid`。测试：`TestTaskDependencyGraphIsCreateOnlyAndAcyclic`（`invariants_test.go:68`）、`TestDependencyCycleRejectedBeforeWrite`（`invariants_test.go:165`，覆盖拒绝 / 无残留 / 删边后恢复）。 |
| 成果不可变与复审失效 ★ | 完成 | `TestArtifactRevisionPreservesReviewHistoryAndCumulativeBudget`、`TestArtifactContentCannotFollowAReview` |
| 验收器（未验收不得完成）★ | 完成 | review gate + 独立验收器组合门禁：只有 Human 能调 `VerifyTask` 与 `Review`，Mock 自审/自验均 `ErrDenied`（`TestMockHarnessFailureFixtures` false_completion、`TestRejectedResultDoesNotReleaseDependencies`）；配置 `VerifierSpec` 时，`Review(approve=true)` 须绑定当前 `(artifact_version, artifact_hash)` 的最新落库记录且通过，否则 `ErrVerification`（HTTP 409 `verification_failed`），覆盖规则/内容字节校验、revision 同哈希失效、白名单 adapter 执行与输出脱敏、HTTP 与 v21→v22 迁移、在途幂等占位合并与执行未结束栅栏（`TestLatestVerificationControlsReviewAndDependencyRelease`、`TestVerifierExpectedNormalExitCode`、`TestVerifierRejectsNonProcessFailuresAndUnconfirmedExits`、`verifier_test.go: TestVerifierGateBlocksApprovalUntilRulesAndContentPass`、`TestVerifierRevisionInvalidatesPriorVerificationEvenWithSameHash`、`TestVerifierAdapterCheckRunsDeclaredProgramAndRedactsOutput`、`TestVerifierHTTPAndSchemaMigrationFromVersion21`、`TestVerifierConcurrentSameKeyExecutesAdapterOnce`、`TestVerifierFencesRunningAndUnconfirmedTaskExecutions`）。 |
| 幂等（重复消息无重复副作用）★ | 完成 | `TestMessagesAreAppendOnlyAndDoNotMutateTasks`、`TestWebhookGitHubAndProtocolDeliveryIdempotencyAndSecurity`、`TestA2ACreateTaskIsIdempotentAcrossActors`、`TestExecutionReplayWhileRunningDoesNotStartTwice`、`TestCancelExecutionIdempotencyConflictAcrossTargets`、`TestCancelExecutionReceiptReplayAndAuthorization`、`TestCancelExecutionHTTPAndCLIIdempotency`、`TestCancelExecutionReplayBeforeRunnerExitStaysUnconfirmed`、`TestExecutionStartReplayAfterRestartAndCancellation`、`TestVerifierConcurrentSameKeyExecutesAdapterOnce` |
| 越权拦截 ★ | 完成 | `TestMockHarnessCannotGovernOrEscalate`、`TestWorkspaceIsolationAndRoles`、`TestPureWorkspaceRolePolicy`、`TestMockHarnessFailureFixtures`（prompt_injection_payload） |
| 撤权后阻断 ★ | 完成 | `TestRevokedRoleCannotReplayReceipt`、`TestDisabledAgentCannotReplayClaim`、`TestAccessTokenExpiryAndMembershipRevocation`、`TestWebhookHMACAndCreatorRevocation`、`TestSubscriptionCursorScopeAndRevocation`、`TestEventStreamClosesWhenReadPermissionIsRevoked`、`TestDisableAgentStopsRunningExecution`、`TestDisableAdapterStopsRunningExecution`、`TestDisableAdapterStopsInFlightVerifierCheck`、`TestRoleDeactivationStopsRunningExecutionAndBlocksStartAndMessages`、`TestCancelExecutionReceiptReplayAndAuthorization` |
| 人工接管单写者 ★ | 完成 | `TestHandoffBlocksAutomaticWritesUntilExplicitRelease`、`TestHandoffRequiresOwnerLeaseAndFreshVersion`、`TestCancellationCannotBypassHumanHandoff`、`TestHarnessHandoffWaitsForExplicitProcessExit`、`TestExecutionCancelCLIWarnsBeforeUnconfirmedHandoff` |
| 回放零副作用 ★ | 完成 | `TestReplayHasNoSideEffects`、`TestReplayDoesNotReExecuteRuntimeWork`、`TestReplayDoesNotRunProgramsOrWriteFiles`（程序每次运行向工作区文件追加一行，回放后文件字节不变）；`CancelExecution` 回执回放不再发送取消信号、不写重复取消事件、不做 SSH/远端探测（`TestCancelExecutionReplaySkipsSSHProbe`、`TestCancelExecutionReceiptReplayAndAuthorization`）；`replay.go` 无 `os/exec`、`net/http`、`os.` 调用。`TestArtifactTransitionsReconcileOnlyAuthorizedNewCommands` 与 `TestLifecycleReplayAndDenialPreserveTerminationFence` 验证旧回执和被拒请求保留终止标志及锁文件。外部 Webhook 仅由“回放不产生事件/投递记录”间接证明。 |
| 事务 Outbox | 完成 | `Event` 兼作事务 Outbox 记录（`types.go`），单事务写业务/事件/幂等回执：`TestPersistenceAfterReopen`、`TestEventStreamReplaysAfterCursorAndFiltersTask`、`TestEventStreamAdvisoryWakeCannotPublishRolledBackEvent`、`TestSubscriptionPersistsUnacknowledgedDelivery`、`TestSQLiteQueryAndExecContextCancellationRace` |
| 审计 / trace | 完成 | `TestObservabilityHTTPContract`、`TestTracesExportRecordedExecutions`、`TestObservabilityForwarderDeliversReadOnlyExports`、`TestAuditRetentionArchivesOldCallsAndPrunesTokens`、`TestMessageRedactionPreservesAuditAndSanitizesReplay`、`TestOutOfProcessOTLPCollectorInterop`（外部生产 OTLP 部署属发布门禁） |
| 异议机制（ADR-0038 M2） | 完成 | `TestObjectionBindsDecisionWithoutSideEffectsAndCap`、`TestObjectionDispositionRequiresHumanAndIsFinal`、`TestObjectionAttentionAlertAndRedaction`、`TestObjectionHTTPHostAndMCPReadSurface`、`TestMigrationV40WidensMessageTypesAndPreservesMessages` |
| 上下文隔离（ADR-0038 M3） | 完成 | `TestTaskChatIsolationAndContextNotePromotion`、`TestContextNoteHTTPHostAndMCPReadSurface`、`TestMigrationV41CreatesContextNoteTable` |
| 知识库（ADR-0038 M4） | 完成 | `TestKnowledgeDraftRedactionAndPublicationLifecycle`、`TestKnowledgeSubmissionAndRejectionBoundaries`、`TestKnowledgeHTTPHostAndMCPReadSurface`、`TestMigrationV42CreatesKnowledgeTables`；撤销后同步清除旧幂等回执（`TestKnowledgeRevocationScrubsHistoricalReceipts`、`TestMigrationV43ScrubsPreviouslyRevokedKnowledgeReceipts`、`TestKnowledgeRevocationRollsBackOnReceiptFailure`）；owner 专属独立隐私脱敏保留业务状态（`TestKnowledgePrivacyRedactionPreservesStatusAcrossLifecycle`、`TestKnowledgePrivacyRedactionScopeAndAtomicity`、`TestMigrationV44PreservesExistingKnowledgeAndSnapshots`） |
| 预算 | 完成 | `TestIncreaseTaskBudgetRequiresOwnerAndPolicyAndResumesOnce`、`TestIncreaseTaskBudgetHTTPAndHost`、`TestIncreaseTaskBudgetConcurrentVersionAndReceipt`、`TestIncreaseTaskBudgetSettlementAndRevision`、`TestExhaustedBudgetBlocksRetryReassignAndAutoRecovery`、`TestExhaustedBudgetBlocksLegacyClaimStartAndExecution`、`TestExhaustedBudgetFencesVerifierProgramButAllowsRuleChecks`、`TestExhaustedHandoffRequiresOwnerAndCannotFundClaim`、`TestArchiveReleasesOnlyUnspentReservationsAndPreservesTasks`、`TestMigrationV39ReleasesLegacyArchiveReservationsOnce`、`TestWorkspaceBudgetReservationAndRelease`、`TestBudgetSettlementAndCancellationDoNotRefundSpentUnits`、`TestBudgetManagementRequiresOwner`、`TestRevisionCannotResetExhaustedTaskBudget`、`TestTenantPolicyEngineEnforcesBudgetAdapterKindAndRate`、`TestTenantPolicyArtifactPublishDenyBudgetAndRateLimit` |
| MockHarness（十类场景） | 完成 | `TestMockHarnessFailureFixtures` 十个子场景全 PASS（2026-12-01，7.57s） |
| Local Runner | 完成 | `TestLocalExecutionSucceedsAndReplays`、`TestLocalExecutionFailureAndTruncation`、`TestLocalExecutionTimeout`、`TestLocalExecutionCancelTerminatesDescendants`、`TestLocalExecutionCompletionTerminatesDescendants`、`TestLocalAdapterQuotaDeclarations` |
| SSH Connector | 完成 | `TestSSHAdapterValidation`、`TestSSHAdapterCertificateAuthenticationAndValidation`、`TestSSHCancellationTerminatesRemoteProcessGroup`、`TestSSHCancelExecutionReconfirmsTerminationAndUnblocksTask`、`TestRealOpenSSHUserCertAndProcessGroupCancellation`（真实 Linux `/usr/sbin/sshd` CI；多主机生产 SSH 属发布门禁） |
| REST | 完成 | `TestHTTPContract`、`TestArtifactContentHTTPContractAndHostAllowlist`、`TestLifecycleHTTPContract`、`TestAttentionHTTPContract`、`TestCommandCenterHostSessionIntegration` |
| WebSocket | 完成 | `TestEventStreamOriginCheck`、`TestEventStreamReplaysAfterCursorAndFiltersTask`、`TestEventStreamResumesFromLastDeliveredCursor`、`TestEventStreamClosesWhenReadPermissionIsRevoked`、`TestEventStreamHostRouteUsesOrganizationQuery` |
| MCP | 完成 | `TestMCPProtocolAndToolList`、`TestMCPToolWritesScopesAndAudit`、`TestMCPRateLimit`、`TestMCPTransportBoundaries`、`TestMCPReadOnlyDiagnosticsToolsAndCLI`、`TestMCPPhase7ReadOnlyToolsAndCLI` |
| Web 工作台 | 完成 | `web/tests/command-center.test.mjs`、`web/tests/command-center-a11y.test.mjs`、`TestCommandCenterResponsivePanelsInBrowser`（390/768/1280 三视口 Chromium 渲染；真机与屏幕阅读器属发布门禁） |
| 桌面端 ADE 工作台 | 完成 | `TestDesktopCompanionEndToEndAgainstCommandCenterLoopback`、`TestDesktopExecutionCancelArtifactPreviewRevisionAndHandoffLoopback`、`TestDesktopMultiProfileSwitchCredentialIsolationAndDeviceRevocation`、`TestCrossPlatformKeyringAdaptersAndFallback`、`TestDesktopSingleInstanceReuseDeepLinkAndShutdown`、`TestDesktopInstallUninstallAndReproducibleReleasePackaging`、`TestDesktopWorkbenchRenderedAndAccessibilityInBrowser`（`check-desktop-browser-evidence.mjs` 零跳过门禁）、`TestDesktopJSContextIsolationAndRaceRegression`（`desktop.test.mjs` 27 项全通过，零跳过）、`TestDesktopDeliveryAckFencesLatePollAndPreservesOtherIDs`、`TestDesktopGitDiffSeparatesIndexWorktreeAndUntrackedFiles`、`TestDesktopTaskGroupChatStructuredMessagesAndReadState`（含 `task_after_full_project_page`）、`TestADEBootstrapBindsResolvedTaskToFactsAndDeliverables`、`TestADEBootstrapRejectsUnavailableOrMismatchedTaskScope`、`TestDesktopProfileSwitchCommitsAfterRegistration` |
