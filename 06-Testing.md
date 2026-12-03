# 测试体系、Benchmark 与验收标准

> 核心原则：Agent 推理可以不确定，但平台治理逻辑必须确定。本文定义测试方案；2026-12-01 的实际执行结果见 [`docs/testing.md`](docs/testing.md)，逐条需求证据见 [08-Implementation-Status.md](08-Implementation-Status.md)。

## 1. 六层测试体系

1. **单元测试（P0）**：状态机、DAG 环检测、权限、预算、幂等、脱敏、版本冲突。
2. **契约测试（P0）**：REST、WS、MCP、事件 schema、Adapter capability manifest。
3. **MockHarness 集成测试（P0）**：不依赖 LLM，确定性复现协作与故障。
4. **故障注入测试（P0/P1）**：断网、超时、重复消息、进程崩溃、事件延迟、数据库冲突。
5. **真实 Harness 兼容性测试（P1）**：本地、SSH、远程 Connector，定期和发布前执行。
6. **Benchmark/端到端验收（P1）**：比较单 Harness、同构多 Agent、异构协作三种基线。

真实 Harness 兼容性层还必须覆盖 CLI Adapter：锁定每个 Adapter 的 CLI 版本，使用脱敏输出夹具测试参数、认证失败、`rate_limit`/`quota_exhausted`、输出解析和版本漂移。测试不得使用真实登录态；认证场景使用合成凭证、独立测试用户或受控容器。

CLI Harness 安全与额度契约测试（已于 2026-12-02 在 `internal/commandcenter/cli_adapter_test.go` 与 `internal/commandcenter/testdata/cli_fixtures/` 实现，基于进程级 `runtime_home` 隔离、denylist、`cc_subscription_quota` 与脱敏夹具验证；OS 级独立用户/容器和真实外部登录仍属发布前环境验证）：

- `TestAdapterCredentialHomeIsolation`（`cli_adapter_test.go`）：验证合成测试进程使用分离的运行时 home，且不继承宿主凭证环境变量；不证明通过 OS 文件权限隔离任意访问。
- `TestWorkspaceAllowlistExcludesCredentialDirectories`（`cli_adapter_test.go`）：工作区 allowlist/denylist 及执行参数校验拒绝 `.codex`、`.ssh`、`.aws`、`.gnupg`、`.config/gh`、`Chrome/User Data`、`DirectorySecretResolver` 密钥目录、重叠的 runtime home 和宿主 home。
- `TestQuotaExhaustedIsNotTaskFailure`（`cli_adapter_test.go`）：额度耗尽归类为 `quota_exhausted`/`rate_limit`，配合 `DeferTaskOnQuota` 退回时保持 `attempt_no`、不生成失败成果、不标记为 `execution_failed`。后续在 schema v25 中由 `TestQuotaDeferralRequiresEvidenceAndSingleUsePerAttempt`、`TestSubscriptionPerTaskCallAndDurationQuotas` 与 `TestVerifierAdapterCheckChargesSubscriptionQuota` 进一步覆盖真实配额失败证据校验、每 attempt 单次重试豁免、单任务累计配额与验收器扣费（注：`TestSubscriptionPerTaskCallAndDurationQuotas` 在高并发负载下存在墙钟时长敏感性，见 `CODE_REVIEW_Command_Center_2026-12-02-global.md` M3）。
- `TestAdapterHealthAuthRequiredAndQuotaRecovery`（`cli_adapter_test.go`）：未登录进入 `auth_required`，额度耗尽记录 `retry_after` 恢复时间并在显式健康探测恢复前持续阻止新敏感操作；恢复后才重新准入。
- `TestSubscriptionConcurrencyLimit`（`cli_adapter_test.go`）：同一订阅的并发上限跨多个 Adapter 独立计数，不能被多个 Agent/Adapter 合并绕过。
- `TestHumanLoginRecoveryDoesNotAutomateLogin`（`cli_adapter_test.go`）：登录失效只通知人并等待人工在隔离终端环境完成重登录后再由人工触发健康探测，平台不填写或复制宿主凭证，Mock 无法触发探测。
- `TestAdapterCLIVersionContractFixtures`（`cli_adapter_test.go`）：锁定 CLI 版本（`CLIAdapterContract`），脱敏夹具覆盖成功、认证失败、额度错误和版本漂移；要求结构化输出时，格式漂移 fail closed。
- `TestSubscriptionDailyAndRoundQuotasAndHTTPContract`：检查日配额、任务消息计数与 HTTP 契约。
- `TestCLIAdapterMigrationFromVersion23`：检查 v23→v24 数据库升级。

v24 批次上述 9 项均实际执行并通过（11.853s），后续 v25–v27 扩展及 2026-12-02 发布前统一回归结果见 [`docs/testing.md`](docs/testing.md) §3.6–§3.14。独立 OS 用户/容器、真实外部登录、Windows `-race` 与浏览器渲染矩阵仍不在已验收范围。

## 2. MockHarness 场景

MockHarness 必须可配置行为、延迟、输出、错误和副作用，并覆盖：正常完成、拒绝任务、执行中离线、重复消息、无限协作请求、越权访问、虚假完成、并发认领、恶意消息/Prompt Injection、忽略取消指令。每个场景都应能断言事件序列、最终状态、权限结果、预算和副作用次数。

## 3. 不可妥协不变量

- 一个任务不能被重复有效认领。
- Agent 不能自行提升权限。
- 任务依赖图不能有环。
- 未满足强制验收不得完成。
- 撤销授权不能用于新的敏感操作。
- 重复消息不能产生重复业务副作用。
- 人工接管与自动控制不能同时写入会话。
- 成果变更后旧审查不能自动继续有效。
- 回放不得执行命令、修改文件或触发外部 Webhook。

每条不变量至少对应一个命名测试。`file:line` 以 2026-12-01 的工作树为准；执行命令与结果见 [`docs/testing.md`](docs/testing.md) §6。

| 不变量 | 命名测试（file:line） | 覆盖说明 |
|---|---|---|
| 一个任务不能被重复有效认领 | `TestDifferentMockClaimersCannotBothWin`（`store_test.go:223`）、`TestIdempotencyAndLeaseConcurrency`（`store_test.go:146`）、`TestMockHarnessFailureFixtures/concurrent_claims`（`fixtures_test.go:159`） | 强：八并发同 key 收敛到同一 lease，不同 key 返回 `ErrConflict`，事件数固定。 |
| Agent 不能自行提升权限 | `TestMockHarnessCannotGovernOrEscalate`（`invariants_test.go:33`）、`TestWorkspaceIsolationAndRoles`（`governance_test.go:35`）、`TestPureWorkspaceRolePolicy`（`validation_test.go:42`）、`TestMockHarnessFailureFixtures/prompt_injection_payload`（`fixtures_test.go:197`） | 强：Mock 主体调用 6 个治理/授权入口全部 `ErrDenied`；非 owner 改角色被拒；请求体伪造 `tenant_id/actor_id/state` 返回 400。 |
| 任务依赖图不能有环 | `TestTaskDependencyGraphIsCreateOnlyAndAcyclic`（`invariants_test.go:68`）、`TestDependencyCycleRejectedBeforeWrite`（`invariants_test.go:165`）、`TestMockLifecycleAndDependencyRelease`（`store_test.go:90`） | 强：依赖只能指向同项目已存在任务（`store.go:742-754`），且任务不可二次创建（`store.go:735-739`），反向边无法写入；`CreateTask` 在插入前对“已存边 + 本次写入边”的并集做全图 DFS（`store.go:760`、`dependencyCycle` `store.go:1031`），命中环即 `ErrInvalid`。测试用一条直接写入数据库的环验证：环存在时该项目的任何新建都被拒且不留残留，删掉坏边后恢复可写。 |
| 未满足强制验收不得完成 | `TestMockHarnessFailureFixtures/false_completion`（`fixtures_test.go:143`）、`TestMockLifecycleAndDependencyRelease`（`store_test.go:90`，L107-118）、`TestRejectedResultDoesNotReleaseDependencies`（`store_test.go:254`）、`TestVerifierGateBlocksApprovalUntilRulesAndContentPass`、`TestVerifierRevisionInvalidatesPriorVerificationEvenWithSameHash`、`TestVerifierAdapterCheckRunsDeclaredProgramAndRedactsOutput`、`TestVerifierHTTPAndSchemaMigrationFromVersion21`（`verifier_test.go`） | 强（组合门禁）：只有 Human 能调 `VerifyTask` 与 `Review`，Mock 自审/自验均 `ErrDenied`；`Review` 之前 `Complete` 不生效；被拒绝的结果不释放依赖；配置 `VerifierSpec`（规则/内容校验 + 可选工作区白名单 `AdapterCheck`，输出经脱敏）后，未对当前 `artifact_version` + `artifact_hash` 验收通过前 `Review(approve=true)` 返回 `ErrVerification`（HTTP 409 `verification_failed`），revision 后即使哈希相同也须重新验收。 |
| 撤销授权不能用于新的敏感操作 | `TestRevokedRoleCannotReplayReceipt`（`governance_test.go:101`）、`TestDisabledAgentCannotReplayClaim`（`governance_test.go:138`）、`TestAccessTokenExpiryAndMembershipRevocation`（`tokens_test.go:90`）、`TestWebhookHMACAndCreatorRevocation`（`webhook_test.go:354`）、`TestWebhookCreatorHostLifecycleAndCreateAdmission`（`webhook_provenance_test.go`）、`TestSubscriptionCursorScopeAndRevocation`（`subscriptions_test.go:81`）、`TestEventStreamClosesWhenReadPermissionIsRevoked`（`stream_test.go:229`） | 强：角色撤销、Agent 禁用、令牌过期/成员移除、Webhook 创建者撤销、Webhook 创建者宿主账号禁用（HTTP 401）、订阅游标越权、SSE 流关闭七条路径均阻断。 |
| 重复消息不能产生重复业务副作用 | `TestMessagesAreAppendOnlyAndDoNotMutateTasks`（`messages_test.go:39`）、`TestMockHarnessFailureFixtures/duplicate_message`（`fixtures_test.go:95`）、`TestWebhookGitHubAndProtocolDeliveryIdempotencyAndSecurity`（`webhook_test.go:133`）、`TestA2ACreateTaskIsIdempotentAcrossActors`（`webhook_test.go:573`）、`TestExecutionReplayWhileRunningDoesNotStartTwice`（`runtime_exec_test.go:201`） | 强：消息只追加不改任务；同一 delivery 只落一次；A2A 同 key 跨 actor 返回同一结果；执行重放不二次启动。 |
| 人工接管与自动控制不能同时写入会话 | `TestHandoffBlocksAutomaticWritesUntilExplicitRelease`（`control_test.go:57`）、`TestHandoffRequiresOwnerLeaseAndFreshVersion`（`control_test.go:96`）、`TestCancellationCannotBypassHumanHandoff`（`control_test.go:193`） | 强：接管期间自动写入 `ErrDenied`；释放需要 owner lease 和新版本；取消不能绕过接管。 |
| 成果变更后旧审查不能自动继续有效 | `TestArtifactRevisionPreservesReviewHistoryAndCumulativeBudget`（`deliverables_test.go:22`，L56-58）、`TestArtifactContentCannotFollowAReview`（`artifact_content_test.go:160`） | 强：同一 hash 的新版本也使旧 `ArtifactVersion` 返回 `ErrConflict`；审查后内容不可再改。 |
| 回放不得执行命令、修改文件或触发外部 Webhook | `TestReplayHasNoSideEffects`（`replay_test.go:117`）、`TestReplayDoesNotReExecuteRuntimeWork`（`invariants_test.go:243`）、`TestReplayDoesNotRunProgramsOrWriteFiles`（`invariants_test.go:206`） | 强：6 种回放参数下所有表行数不变、任务图不变；另起真实执行后回放，执行行数、状态、完成时间和输出均不变；新增文件级观测——让程序每次运行向工作区文件追加一行，执行一次后多次回放，文件字节不变，证明回放既没再执行命令也没碰文件。`replay.go` 不含 `os/exec`、`net/http`、`os.` 调用；外部 Webhook 仍只能靠“回放不产生事件/投递记录”间接证明，仓库内没有出站发送器可做网络级断言。 |

**FR-001 生命周期与取消**另有独立测试：`lifecycle_test.go` 覆盖暂停/恢复/归档的准入、版本冲突、权限、HTTP 合约、host allowlist 挂载、重启持久化、v17 加列与 v19→v20 重建；`TestHostSessionLifecycleCommandsEndToEnd` 进一步通过 `NewHostHTTPHandler` 走真实会话端到端验证八个生命周期命令、非成员拒绝、取消幂等、消息留存与工作区级联；`routers/commandcenter_integration_test.go` 的 `TestCommandCenterHostSessionIntegration` 通过真实 Beego 路由、登录会话和 authz 验证项目/工作区取消、取消后 409 准入与任务级联；取消覆盖运行中/排队任务、预算释放、审计保留、幂等重放、工作区级联、已归档项目保留、legacy 无 allocation 任务兼容。`cancel_execution_test.go` 用真实 local 子进程验证项目取消后 running execution 在 10 秒内停止且落为 `cancelled`。逐条证据见 `08-Implementation-Status.md` FR-001 与 §3.3。取消不删除任何行；测试断言取消后消息与事件仍可读。

2026-12-01 Minor 加固批次另有六项契约测试：`TestEventStreamOriginCheck`（直接挂载 `NewHTTPHandler` 时跨源 WebSocket 403、同源可升级）、`TestDecodeRejectsNullAndEmptyBodies` 与 `TestHTTPContract` 的重复 `after`/`limit` 断言、`TestIsUniqueViolationOnlyMatchesUniqueness`、`TestExecutionTimeoutBoundRejectsTooLong` 的 `1<<62` 溢出用例、`TestA2ARejectedProjectIsNotPersistedInAudit`。m5 的取消读回改动为 `context.WithoutCancel` + 5 秒超时，没有单独的断开时序测试。
Minor 收尾批次补充：`TestValidTextRejectsControlCharacters` 与 `TestCreateTaskRejectsControlCharacters`（控制字符拒绝）、`TestStoreTaskDistinguishesMissingRowFromVersionConflict`（`ErrNotFound` 与 `ErrConflict` 区分）、`TestArtifactContentCannotFollowCancellation`（取消后拒绝新内容）、`TestAdapterHealthFailsWhenProgramRemoved`（viewer 看不到 health detail）、`TestAdapterRegistrationValidationAndIsolation`（`resolved_root` 记录）、`TestWebhookDeliveryRetryRearmsAndLateFinishCannotOverwrite`（Webhook 重试 re-arm/CAS）、`TestParseWebhookRejectsUnknownGitHubEvent`（GitHub 事件 allowlist）。m8 的符号链接分支在本机因 Windows 权限 SKIP，普通目录分支通过；m9 的 Webhook 行为在 M4 已存在，本轮只补回归测试。
Minor 复核批次关闭剩余项：`TestReplayStatesAndTaskGraphAreBoundedAndPaginated`（回放 states 截断、TaskGraph 两页与依赖边归属）、`TestExecutionsPagePaginatesAndValidatesCursor`（execution 两页、缺失游标 404、非法 limit、HTTP `ExecutionPage` 信封）、前端 `a successful rotation immediately revokes the old row and shows its grace deadline`（轮换后旧 token 撤销与宽限）、前端 `event validation rejects malformed event protocol, type, task_id or state`；TypeScript SDK `501 is classified as runtime_failure and never retried` / `oversized responses fail explicitly without silent truncation` / `baseUrl rejects userinfo and non-loopback http while allowing loopback http`，Python SDK `test_501_is_runtime_failure_and_not_retried` / `test_oversized_response_fails_explicitly` / `test_base_url_rejects_userinfo_and_non_loopback_http`，Go `TestClientRejectsUnsafeURLsAndOversizedResponses`。20 项 Minor 已全部关闭。
M9 审计保留策略（schema v21）：`TestAuditRetentionArchivesOldCallsAndPrunesTokens` 覆盖 180 天热表归档、1000 行分批、365 天 token 元数据清理、热审计引用 token 保留、归档 `token_hint` 和第二次执行幂等；`TestAuditRetentionSchemaMigratesFromVersion20` 覆盖 v20→v21 只建归档表、原有 `cc_mcp_call` 行不移动不删除；`TestAccessTokenHistoryPruningKeepsCurrentAndAudited` 覆盖 365 天内已撤销 token 不因条数被删。定向 PASS（0.17s / 0.11s / 1.12s）；全仓退出码 0（commandcenter 59.314s、routers 9.040s），`-race` PASS（224.783s / 13.291s），前端 52/52、TypeScript SDK 22/22、Python SDK 31/31。

## 4. 测试数据与隔离

默认使用虚构项目、合成凭证和临时工作区；真实密钥、私人代码和生产数据禁止进入测试日志。每个 E2E 运行生成 run_id、trace、事件快照和清理报告。并发测试使用独立租户或数据库 schema。

## 5. Benchmark 设计

任务集分为：串行编码、并行研究、跨文件修改、失败恢复、受限权限、多人审批和高噪声协作。每个任务提供固定输入、验收器、资源预算和可重复环境。

核心指标：任务成功率、客观验收率、首次成功率、恢复成功率、平均/尾延迟、人工介入率、重复副作用率、单任务 token/费用、消息量、跨 Harness 协调开销和失败归因完整度。

比较组：单一 Harness、同构多 Agent、异构 Harness 团队；报告均值、分位数、失败样本和置信区间，不只报告成功案例。模型、提示、硬件、网络、预算和版本必须固定并记录。

### 5.1 组织治理差异化评测（拟定方案，未执行）

在既有 `ccbench` 控制面/模型协议 loopback 基线之外，研究在同一合成任务、版本、预算和故障条件下，加入契约校验、证据关联和冲突诊断的对照收益。拟记录错误验收率、失效证据识别率、重复副作用次数、恢复时间、人工介入与返工；能力统计必须标注样本量、版本、任务类别及缺失数据，不以模型自述或模拟分数宣布真实模型优劣。现有九条不变量仍是不可妥协门禁。复用研究、对照边界和分期验收见 [创新与模块复用调研](docs/innovation-reuse-study.md)。未冻结的断点/交接、角色记忆等方案在用户确认后再写专项命名测试。

## 6. CI/CD 质量门禁

每次提交：单元测试、类型检查、静态检查、Secret scan。每个 PR：协议契约、MockHarness E2E、并发、故障注入、安全回归和数据库迁移。发布前：真实 Harness 兼容性、三端核心流程、Benchmark、恢复演练、依赖/许可证审查和可观测性检查。CI 另有 `windows-smoke` job：在 `windows-latest` 上跑 CI 子集（`-tags skipCi`），并执行 `go vet -unsafeptr ./tool/windows_uia`，防止只在 Windows 编译的代码逃逸 Linux 门禁。

## 7. 验收矩阵

| 能力 | P0 通过条件 | 证据 |
|---|---|---|
| 任务闭环 | 创建、认领、执行、验证、交付 | E2E 报告与事件快照 |
| SSH | 连接、最小权限、取消、审计、清理 | 受控测试日志 |
| 幂等 | 重复 claim/message 不重复副作用 | 计数断言 |
| 安全 | 越权、注入、撤权均阻断 | 安全测试报告 |
| 恢复 | 离线/超时可按策略重试或转派 | 故障注入记录 |
| 可观测 | trace/event/audit 可关联 | 查询和回放截图/JSON |
| 三端 | Web 核心流程；桌面/移动 P1 验证 | 兼容性报告 |

## 8. 失败处理

测试失败必须保留最小复现输入、版本、随机种子（如有）、事件流、日志脱敏副本和环境摘要。Agent 行为波动不能掩盖平台不变量失败；对于真实 Harness，使用重复运行和基线比较报告稳定性，而不是把单次成功当作兼容性证明。

## 9. 执行入口

两层测试的实际命令、当前结果和依赖清单见 [`docs/testing.md`](docs/testing.md)。CI 使用 `-tags skipCi` 排除依赖 MySQL、Chrome、ffmpeg、模型凭证和数据集的集成用例；纯逻辑测试不得带该标签。2026-12-01 在本机按 CI 同款命令与 vet 白名单执行（本机 `-p 1` 串行；CI Linux 默认并行）：52 个包中 26 个 `ok`、26 个 `no test files`、0 个 `FAIL`、2 个 `SKIP`（都是 Windows 符号链接权限），共 345 个 `--- PASS`（取消轮新增测试后未重新统计逐条 PASS 数，当前以包级 `ok` 与退出码为准）。默认层（不带 `skipCi`）：28 个 `ok`、24 个 `no test files`、0 个 `FAIL`、28 个 `SKIP`（全部带原因）。

“0 失败”的分母不是 52 个包，也不等于九条不变量都被验证：26 个 `ok` 中只有 `internal/commandcenter` 与 `routers` 承载九条不变量，`internal/teamtemplate` 仅有一个模板层的环测试；其余 23 个与九条无直接关系。“没有测试文件”和“跳过”都不等于通过。九条逐条对应的命名测试与覆盖强度见 §3 的矩阵，2026-12-01 针对 28 个不变量测试的分组及 `-race` 复跑结果见 `docs/testing.md` §6；2026-12-02 schema v27 发布前统一回归（全仓 Go CI 门禁退出码 0、Web 68/68 + 构建、TS SDK 22/22、Python SDK 31/31）见 `docs/testing.md` §3.14。
