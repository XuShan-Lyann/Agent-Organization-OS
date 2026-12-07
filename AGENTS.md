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

当前阶段：阶段 7 源码与单元测试级能力已完整落地（含 FR-025、FR-005、租户策略与所有者审批组织学习及受控跨 Harness 交接）。schema v36 持久化执行终止确认，阶段 5–7 外部部署/隔离与新候选远程 CI 发布门禁待闭环。

本阶段要做：推动包含阶段 7 提交的新候选完成 `ROADMAP.md` 近端远程四流 CI 验收及外部隔离/设备/实模评估门禁；每条需求的状态和证据以 `08-Implementation-Status.md` 为准，不把设计描述当成已实现事实。

2026-12-03：Command Center 已推进至 schema v30（v24 合成 CLI 契约与日配额、v25 单任务配额与完整重试豁免、v26 FR-010 同一 Agent 身份跨运行时绑定/切换、v27 FR-020 任务图条件门与死分支自动取消释放预算、v28 历史阻塞任务对账迁移、v29 单任务协作消息轮数硬上限、v30 FR-012 动态角色模型与绑定校验；FR-052 已补齐禁用 Agent/Adapter/停用角色时的在途执行与在途验收器检查终止，M1 派生转移已归属 `platform:state-machine` 并写明前置任务与条件原因）。全局审查修复与复核证据见 `08-Implementation-Status.md` §3.26–§3.29；`M1`/`M2`/`M3`/`m1`/`m2`/`m4`/`m5` 已关闭，`m3`（Web 首次绑定运行时因 `/adapters` 刻意不暴露于 `HostRoutes()` 而仍通过 API 完成；角色定义与绑定已进 Web）与 `m6`（提交时将上游改动单独按 `[upstream-touch]` 提交）已明确边界。真实 CLI 登录态暂不接入 Agent 执行环境，直至独立 OS 用户/容器权限隔离、人工登录恢复与锁定版本兼容性验收通过；不修改第 2 节不变量。

2026-12-05 发布门禁与扩展进展：目标 `agent-organization-os/main` 已在 `a329f7d4`、`fdbe443c` 后继续于候选 `d7af78d6`（含 MCP/SDK/`ccctl` 只读诊断工具对齐与现场一致性）取得四个发布门禁工作流**同 SHA 全绿**（`Build` `47468575583`、`sdk-conformance` `47468575581`、`Command Center browser acceptance` `47468575720`、`dependency-audit` `47468575552`，`metadata_consistent: true`、`artifact_contents_verified: false`，见 `08-Implementation-Status.md` §3.50、`docs/testing.md` §3.41）。随后本地已推至 schema v31（`cc_subscription_admission` 并发订阅准入与结算账本）、补齐 `--artifacts-dir` 本地归档 SHA-256 核验与 `ccctl` 全部 MCP 只读命令，并通过本地全量回归与跨语言 conformance，新改动待推送远程同 SHA 复验；真实设备/屏幕阅读器、低权限 OS/CLI/SSH 隔离与外部 OTLP/Connector 运行时验收仍开放。

同 SHA 证据复核（2026-12-04）：`a329f7d4` 的三个主要验收工作流经 `check-command-center-release-metadata.mjs` 对账；原有证据解析器重新核验实际 runner 事件，28/28 必需 race 测试、413 总 PASS 和三个 Chromium 视口均成立。原始 ZIP 字节独立哈希校验因本机 DNS 失败仍待补证，新候选远程验收不由历史绿灯替代（`08-Implementation-Status.md` §3.48、`docs/testing.md` §3.39）。

2026-12-05 后续：本地发布元数据工具 v2 强制四流同 SHA、同 attempt 与依赖审计必要步骤检查（专项 22/22、Web 102/102 PASS）；`d7af78d6` 实际 runner 事件复算 28/28 必需 race、415 总 PASS、三视口 PASS，依赖审计许可矩阵与 allowlist gate PASS。完整实际四流 v2 元数据对账及原始 ZIP 本地传输/SHA-256 核验仍未完成；本地新候选尚需远程复验（`08-Implementation-Status.md` §3.51、`docs/testing.md` §3.42）。

2026-12-05 触发契约收口：依赖审计已在本地删除 `main`/`master` push 与 PR 的路径过滤，保留周度扫描、手动触发及原有审计步骤与只读权限，使文档/Web-only 候选也进入同 SHA 四流门禁触发范围；专项 23/23、Web 103/103 PASS（`08-Implementation-Status.md` §3.52、`docs/testing.md` §3.43）。仍须取得新候选远程运行证据，单独提交工作流改动并标注 `[upstream-touch]`。

2026-12-05 归档证据工具收口：`tools/ccrelease-evidence` 将完整 v2 元数据、两份 ZIP 原字节大小/SHA-256 与同一字节中的 JSONL 绑定到既有 race/browser 解析器，统一报告三项验证与 `input_authenticity_verified:false`；4/4 合成跨进程集成子场景、发布证据 24/24、Web 104/104 PASS（`08-Implementation-Status.md` §3.53、`docs/testing.md` §3.44）。无 schema/治理写面变化；实际远端 ZIP、完整 REST 数据与新候选同 SHA 四流仍待授权获取并复验。

2026-12-05 归档工具 CI 收口：browser 工作流原必需的证据解析器验证步骤现要求四个归档跨进程集成子场景具名 `run/pass` 与包成功（无测试或跳过不能冒充绿灯），实跑 24 条 JSON 事件、四场景 PASS，负控 Go 退出 0/解析器退出 1；发布证据 29/29、Web 109/109 PASS（`08-Implementation-Status.md` §3.54、`docs/testing.md` §3.45）。保留 v2 历史语义、视口/ZIP 契约和治理不变量；真实 REST/ZIP 仍受本机传输阻碍、新工作流待单独 `[upstream-touch]` 提交及远程同 SHA 验收。

2026-12-05 待提交候选回归：同一工作区快照已在重跑后补齐 `go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia` 与全仓 `go test -vet=off ./... -tags skipCi -count=1 -p 1`（含 `policy_engine.go`/`policy_quota_test.go` `gofmt -w` 后 `internal/commandcenter` `132.799s`、`routers` `11.933s`、`tools/ccrelease-evidence` 四场景跨进程集成等全包 PASS），同步完成 Web `109/109`、`clients/desktop` `2/2`、`clients/mobile` `2/2`、TS SDK `24/24`、Python `37/37` 与 `8+8` 协议回环复验（`08-Implementation-Status.md` §3.56、`docs/testing.md` §3.47）。准备按工作流 `[upstream-touch]` 单独提交并推送远程验收四流 CI；`gofumpt`（CI `Go-Linter` 覆盖）、Linux `-race`、真实浏览器与外部隔离门禁待远程闭环。

2026-12-06 发布门禁复核（当前 schema v32）：目标 `agent-organization-os/main` 仍为 `af3dd4a0`，四流同 SHA success（`08-Implementation-Status.md` §3.57）；本轮以真实 job 日志脱敏结构事件复算 **28/28 必需 race、437 总 PASS、1 个规定的 Windows-only SKIP、4/4 归档合成集成场景、390/768/1280 三视口 PASS**，依赖审计必要步骤均 success。新增 `web/scripts/project-command-center-runner-log.mjs` 只读日志投影工具，复用既有三解析器，专项 34/34、Web 114/114 PASS，未改变业务 API、schema、治理不变量或 CI 门禁。原始 ZIP 本机传输仍失败，不能置 `artifact_contents_verified:true`；新工具待提交与同 SHA 远程复验，实体设备/隔离/外部部署等门禁仍开放（`08-Implementation-Status.md` §3.58、`docs/testing.md` §3.49）。

2026-12-06 Web/PWA 无障碍收口增量：紧凑布局任务卡在选中详情标题完成 React 提交后再聚焦，返回任务列表优先聚焦原选中可见卡片、筛掉时回退至具名任务图；宽屏不抢焦（`08-Implementation-Status.md` §3.59、`docs/testing.md` §3.50）。随后新增 `web/src/lib/command-center-attention-navigation.ts`，使待办面板打开任务经过当前代次图重新读取后再定向至目标详情或具名任务图不可用提示（禁止用旧/首条任务替代或发出无效详情请求），旧代次不覆盖新代次并合流实时补读，配合 `?staleAttention=1` 扩充 390/768/1280 浏览器键盘校验；新增六项命名测试，Web 全套 **122/122 PASS**、typecheck/lint、隔离生产 Vite build 与全仓 Go 构建/vet/`-tags skipCi` 测试及归档集成四场景回归全部通过，提交 `45eed297` 推送后已取得四流同 SHA 远程全绿与 `v2` 元数据一致（`08-Implementation-Status.md` §3.60、`docs/testing.md` §3.51）。

2026-12-06 工作区通知跳转收口：基于 `45eed297`，新增 `web/src/lib/command-center-notification-navigation.ts`，Open project 必须重读当前工作区和项目双目录并匹配原工作区内精确 ID，失效/跨工作区指针或旧代次不误开其他项目；状态与焦点归属当前代次、成功显示新目录名称、不可用提示且保留明确空选中。新增六项命名测试、Web 128/128 PASS、typecheck/lint、生产与夹具隔离构建和三视口浏览器测试编译通过（`08-Implementation-Status.md` §3.61、`docs/testing.md` §3.52）。随后推送 `2c52a4d0` 至 `agent-organization-os/main`，实测 `Command Center browser acceptance`（`47598409083`）、`sdk-conformance`（`47598409100`）与 `dependency-audit`（`47598409140`）已 `success`（`Build` `47598409176` 因未认证 GitHub REST API 速率上限未完成最终拉取）。接着推进 `FR-054`：在 `beginWebhookDelivery` 接入 `PolicyActionWebhookDeliver`（`enforceWebhookPolicyTx`），幂等 `"ok"` 重放不耗配额，新/重投递受 `deny` 与跨副本 `max_rate_per_minute` 拦截；专项 14/14 及全仓 `go build`/`go vet`/`unsafeptr` vet/`-tags skipCi` 全包 PASS，提交 `ed56713f` 推送后已取得完整四流同 SHA 远程全绿与 `v2` 元数据一致（`08-Implementation-Status.md` §3.62、`docs/testing.md` §3.53）。随后补齐草稿编辑（`EditDraftTask`）与发布（`PublishDraftTask`）对 `PolicyActionTaskCreate` 的 `deny` 与预算上限重验（`PolicyEvalContext.SkipRate` 避免编辑/发布重复耗尽单任务创建速率配额），`TestDraftEditAndPublishEnforceTaskCreateTenantPolicy` 等 6/6 专项及全仓 Go 构建/vet/`-tags skipCi` 回归全通过；提交 `37068d37` 推送后已实测 `Command Center browser acceptance`（`47602973440`）、`sdk-conformance`（`47602973538`）与 `dependency-audit`（`47602973518`）三流 `success`（`Build` `47602973396` 因未认证 REST API 限流未取终态，见 `08-Implementation-Status.md` §3.63、`docs/testing.md` §3.54）。接着补齐 `VerifyTask` 执行独立验收 `AdapterCheck` 前对 `PolicyActionExecutionStart` 的租户预算/Adapter 类型/拒绝/跨副本限流检查并确保非订阅适配器 `precheck` 事务提交，`TestVerifierAdapterCheckEnforcesExecutionStartTenantPolicy` 等 13/13 专项与全仓 Go 构建/vet/`-tags skipCi` 回归全通过，提交 `03a37bd4` 推送后已实测 `Command Center browser acceptance`（`47604313022`）、`sdk-conformance`（`47604313043`）与 `dependency-audit`（`47604313024`）三流 `success`（`Build` `47604313026` 查询时尚未完成，见 `08-Implementation-Status.md` §3.64、`docs/testing.md` §3.55）。随后完成治理/通知面板可访问性一致化（装饰图标 `aria-hidden="true"` 与 `role="status" aria-live="polite"` 加载播报），Web **129/129 PASS**、`typecheck`/`lint`、隔离 Vite build 与技能/依赖/模板/`8+8` SDK 回环一致性复核全部通过（`08-Implementation-Status.md` §3.65、`docs/testing.md` §3.56），准备提交并推送触发新候选四流验收；真实设备/辅助技术、原始 ZIP、低权限隔离与外部部署门禁仍开放。

2026-12-06 设备投递跳转收口：基于 `b3d42149`，Web/PWA 的设备投递新增应用内 Open task 按钮（`web/src/lib/command-center-device-navigation.ts`）；仅当前可见、已提交设备结果和同工作区/设备的精确结构化指针可导航，先重读工作区/项目双目录，再在当前任务图确认精确 ID，成功聚焦目标详情，缺失则明确空选中并聚焦具名不可用提示，拒绝旧代次/跨工作区、禁止使用指针 `path` 执行动作或自动确认/审批/接管。七项新增回归与 Web **136/136 PASS**（0 FAIL / 0 SKIP）、typecheck/lint、隔离生产/夹具构建及三视口浏览器测试编译已通过（`08-Implementation-Status.md` §3.66、`docs/testing.md` §3.57）。随后提交 `8d74c9b1` 推送 `agent-organization-os/main` 已取得完整四流同 SHA 远程全绿（`Build` `47623248277`、`sdk-conformance` `47623248156`、`Command Center browser acceptance` `47623248130` 含 `?staleDelivery=1` 三视口渲染、`dependency-audit` `47623248191`）与 `v2` 元数据一致（`artifact_contents_verified: false`）。

2026-12-06 PWA 安装壳无障碍与诊断/审计收口：基于 `8d74c9b1`，`web/src/lib/command-center-app-shell.tsx` 复用原固定地址、会话和单次浏览器安装控制器；已捕获的安装 action 在等待/完成/取消等状态保持可聚焦、不可重复调用，持续播报安装/复制/设备网络状态，安装说明与按钮具名关联，手动只读地址手机 44px 且聚焦可选中。三项新增回归、app 9/9、Web **139/139 PASS**、typecheck/lint、隔离生产/夹具构建与浏览器编译通过（`08-Implementation-Status.md` §3.67、`docs/testing.md` §3.58）。三视口新增 `appShell=1` 合成验收，真实本机跑到 Chromium 导航/初始化失败（Go 与原证据解析器均退出 1，未进入 DOM 断言），不弱化门禁。随后补充 `TokenPanel` MCP 审计查询键/导出快照一致性（`tokenAuditViewForQuery`）及 `CapabilityDiagnosticsPanel` 冲突检查 `AbortController` 取消与礼貌状态播报（两项新增回归，Web **141/141 PASS**、typecheck/lint、隔离生产/夹具构建、`browsertest` 编译/vet 与 `routers`/`embedsupport` 静态资源测试通过，`08-Implementation-Status.md` §3.68、`docs/testing.md` §3.59）。无新 schema/API/治理改动；新候选同 SHA 远程四流、实际系统安装、实体设备/辅助技术、原始 ZIP 与外部隔离/部署门禁仍待验收。

2026-12-06 发布候选全量复核：通过授权 GitHub 接口对 `8d74c9b1` 实际四流同 SHA/attempt 1 完整元数据复跑 v2（`metadata_consistent:true`），真实 race/browser job 日志脱敏投影及三原解析器独立验证 **28/28 必需 race、440 PASS、1 个规定 Windows-only SKIP、4/4 归档场景、三视口 PASS**；远端 ZIP 摘要已取但本机传输失败，`artifact_contents_verified:false` 不变。新候选 `e8f39dec` 的 Web 回归首尾/提交后内容指纹完全一致（141/141 PASS、typecheck/lint、生产/夹具构建及 PWA 资源检查）；Go 全仓 build/vet/`-tags skipCi` 退出 0（872 测试 PASS 事件、31 个有测试包、27 个无测试包、1 个 SHA-256 Git 格式相关 SKIP），desktop/mobile 2/2、TS 24/24+离线 tarball、Python 37/37、8+8 SDK 回环、54 Skills/184 模块/3 模板、归档集成四场景均通过。后续实测远端 main 已推进 e8f，SDK `47626132521`（含 Python wheel）、browser `47626132550`、dependency-audit `47626132522` 三流 success；新 browser Job `146007881444` 的实际日志独立复算 4/4 归档场景、三视口（含 `appShell=1`）PASS，Build `47626132467` 查询时仍 in_progress，完整新四流 v2、原始 ZIP、实体设备、隔离及外部部署门禁保持开放（`08-Implementation-Status.md` §3.69、`docs/testing.md` §3.60）。仅记录证据，无业务或约束修改。

2026-12-06 阶段 7 收口（schema v35，提交 `1852d8d3`、`f3f06ea8`、`862702be`、`5e9dfc49`、`4d68b76d`、`8ce7c5d3`、`7cab1030`）：按用户指令“完成阶段7”推进四项能力并以 Apache-2.0 纯 Go/React 洁净落地，保持全部九条不可妥协不变量：1）FR-025 运行期动态依赖修改打通 `HostRoutes()` 与 Web `TaskIntervention`，并落地 schema v34 非授权人类规划团队矩阵（`team_matrix.go`）与 v17 旧库表存在性迁移守卫；2）schema v33 租户策略与所有者显式审批组织学习提案管理面（`org_learning.go`、`WorkspaceGovernancePanel`）开放至 REST、`HostRoutes()` 与 Web，严禁自动修改权限、预算或提示词；3）schema v35 受控跨 Harness 执行交接（`harness_handoff.go`）强校验 `session_control_lease`、目标适配器健康与白名单、同事务停在途执行并生成仅含客观引用的 `RecoveryEvidencePoint`；4）FR-005 IDE 式多面板工作台（`ide_workbench.go`、`command-center-ide-workbench.tsx`）作为只读 `IDE Workspace` 分区落地，不读写任意宿主机文件并剥离凭证引用。`4d68b76d` 后本地全量回归 PASS（Go `build`/`vet`/`unsafeptr` + `-tags skipCi` **887 PASS / 0 FAIL / 31 pkg ok**、Web **150/150 PASS**、`clients/desktop`/`mobile` 2/2、TS 24/24、Python 37/37、SDK 回环 `8+8`）；随后 `7cab1030` 修复 `WorkspaceGovernancePanel`/`IDEWorkbenchPanel` 390px 窄屏 `min-w-0` 溢出并补齐阶段 7 只读夹具桩点，本机 Edge `TestCommandCenterResponsivePanelsInBrowser` 390/768/1280 PASS（`13.66s`），且推送 `XuShan-Lyann/Agent-Organization-OS/main` 后**四流同 SHA 远程全绿**（`Build` `47633383874`、`sdk-conformance` `47633383839`、`Command Center browser acceptance` `47633383902`、`dependency-audit` `47633383849`，`v2` 元数据 `metadata_consistent: true`、`artifact_contents_verified: false`；见 `08-Implementation-Status.md` §3.70–§3.71、`docs/testing.md` §3.61–§3.62）；文档提交 `500eb5cc` 亦取得同 SHA 四流全绿。随后补全 Web 端 `TeamMatrixPanel`（`web/src/lib/command-center-team-matrix.tsx`、`teamMatrix`/`createTeam`/`updateTeam`/`setTeamAssignment`/`workspaceAgents`）及响应式夹具，提交 `f0cb84bc` 推送 `XuShan-Lyann/Agent-Organization-OS/main` 后亦取得**四流同 SHA 远程全绿**（`Build` `47638071051`、`sdk-conformance` `47638071199`、`Command Center browser acceptance` `47638071228`、`dependency-audit` `47638071027`，`v2` 元数据 `metadata_consistent: true`、`artifact_contents_verified: false`）。随后填充阶段 7 只读夹具并扩展 `responsive_test.go` 覆盖 `IDE Workspace` 四栏/过滤与 `TeamMatrixPanel`/`WorkspaceGovernancePanel` 三视口渲染，Web **153/153 PASS**、`typecheck`/`lint`/双 Vite 构建及本机 Edge 390/768/1280 全部 PASS（`12.77s`），提交 `5b0337aa` 推送 `XuShan-Lyann/Agent-Organization-OS/main` 后取得**四流同 SHA 远程全绿**（`Build` `47643333697`、`sdk-conformance` `47643333682`、`Command Center browser acceptance` `47643333699`、`dependency-audit` `47643333644`）。接着推进 `FR-054` 与 `FR-045`：1）在 `policy_engine.go`/`store.go`/`artifact_content.go` 补齐 `PolicyActionArtifactPublish`（`artifact.publish`），并新增 `auto_recovery.go`（`ReconcileAutoRecoveryOnce`/`StartAutoRecovery`，接入 `controllers/commandcenter.go`）在 `platform:state-machine` 下定时清理到期 `quota_deferred` 冷却并重排队有界 `idempotent` `failed_retryable` 任务；2）新增 `docs/adr/0036-web-pwa-delivery-scope.md` 正式确认 `FR-045` v1 仅交付 Web/PWA（`clients/desktop`/`mobile` 保持共享 `/v1/` API 骨架）。修改后 `go build`/`go vet`/`unsafeptr` vet、全仓 `-tags skipCi`（**889 PASS / 0 FAIL / 31 pkg ok**）与 `clients/desktop`/`mobile`（2/2 + `tsc`）全通过（§3.74 / §3.65）；随后修复 `responsive_test.go` 重排点击竞态（5/5 PASS，`69.080s`），`647c091d` 取得四流同 SHA 远程全绿与 `v2` 元数据一致（§3.76 / §3.67）。接着落地 `FR-051` 强隔离容器运行时接线（`runtime_container.go`，`TestContainerIsolationCommandAndExecutionHardening` 等 3/3 PASS）并合入 schema v36 跨 Store 执行终止确认（`execution_termination.go` `termination_confirmed`、`auto_recovery_test.go`）及 Web 策略/矩阵收口；`go build`/`go vet`/`sdk/conformance/runner`、Web **155/155 PASS**、本机 Edge 390/768/1280（`14.26s`）与全仓 `-tags skipCi`（**899 PASS / 0 FAIL / 31 pkg ok**）全通过（§3.76 / §3.67）；真实 Linux 容器守护进程/OS UID 与真实主机 SSH 联调、原始 ZIP 核验、真机无障碍与实模评估门禁仍开放。2026-12-07 补齐阶段 7 只读投影（`ide_workspace.get`、`team_matrix.get`、`policies.list`、`org_proposals.list`、`harness_handoffs.list`）在 MCP（21 工具：19 只读 + 2 写）、`ccctl`、TS/Python SDK（fail-closed）与 `sdk/conformance` 8+8 回环的对齐（§3.78 / §3.69）。

开发方向（2026-12-03 更新，双轨推进，详见 `ROADMAP.md` 与 `07-Roadmap.md`）：
1. **主线一（P0）**：优先关闭 `ROADMAP.md` 近端发布门禁（目标分支同一候选 SHA 的 GitHub Actions CI + Linux `-race` + Python wheel + 真实 Chromium 渲染矩阵；低权限 OS/容器 CLI 与 SSH 隔离；外部 Connector/OTLP；发包与原生端范围决策）。
2. **主线二（创新复用只读演进，基于 `docs/innovation-reuse-study.md`）**：
   - **增量 A（已落地只读诊断层）**：已在 `internal/teamtemplate/contracts.go` 与 `internal/commandcenter/evidence_diagnostics.go` 以 Apache-2.0 纯 Go 洁净实现落地（零 schema/写面改动、不替代 `VerifierSpec`/`VerifyTask`，证据见 `08-Implementation-Status.md` §3.30 与 `docs/testing.md` §3.20）。
   - **增量 C（已落地只读诊断层）**：`internal/commandcenter/gitdiagnostics` 提供 Git porcelain v1 `-z` 解析、显式命名空间的 common dir 规范化、完整对象 ID 格式与文件范围/版本对照；`conflict_diagnostics.go` 复用严格状态解析和版本格式校验，对照项目任务及事实处理范围/过期 review。证据见 `08-Implementation-Status.md` §3.31–3.32、`docs/testing.md` §3.21–3.22。没有生产数据采集、API、自动合并或任务状态改变；不将诊断作为批准或权威验收。
   - **增量 B（已落地只读诊断层，2026-12-05）**：三项 §8 设计决策已由用户确认——预算耗尽沿用现有 `deferred_until`/`failed_retryable` 机制、断点只记录客观证据引用（成果版本/哈希、验收与审查身份、审计事件 ID，不含上下文或文件快照）、跨 Harness 沿用人工接管单写者租约而不自动继承执行。`internal/commandcenter/recovery_evidence.go` 的 `DiagnoseRecoveryEvidence` 与 `Store.TaskRecoveryEvidence` 仅做非权威只读比较，不新增状态/schema/写面，不替代 `VerifierSpec`/`VerifyTask`。2026-12-04 已补齐 MockHarness 中断注入（quota deferral、`cancellation_unknown`、handoff 锁与 `SwitchAgentRuntime` 跨适配器切换/漂移）闭环测试，并与增量 A/C/D 一并接入已认证 Human 只读 HTTP、`HostRoutes()` 与 Web 面板（均保持零写面、零 schema 变更与 `diagnostic_only_non_authoritative`）。证据见 `08-Implementation-Status.md` §3.42 / §3.45、`docs/testing.md` §3.33 / §3.36；跨 Harness 真实运行时尚未实施。
   - **增量 D（只读能力统计与合成对照 Benchmark 均已落地）**：`Store.ProjectCapabilityStats`（`capability_stats.go`、`capability_evidence.go`）基于持久化任务/成果/验收/审查/执行事实统计样本与证据覆盖，严格排除未校验自述、区分来源与缺失数据；`benchmark/quality_bench.go`（`ccbench -suite quality-gate`）以合成故障工作负载对照“普通编排 vs 契约/证据质量门”，`quality_observations.go` 的 v2 报告保留逐场景覆盖与异常/预期失败，缺样本时比率不可用；两次 40 任务实验复现确定性计数（证据见 `08-Implementation-Status.md` §3.34/§3.36/§3.38、`docs/testing.md` §3.24/§3.26/§3.28）。不自动改写权限、预算、角色或提示词；真实生产统计、远程 CI 与真实模型评估仍待推进。
   - 其余新契约/交接/组织学习**写面**与 §8 未定规则仍属未批准范围，须先取得明确确认。

暂不做（除非我明确要求）：
- 原生桌面端、移动端壳（API 与 Web/PWA 门禁收口前只做 Web，跨设备投递指针已实现）
- npm/PyPI/Go module 正式发包、外部生产 OTLP/Connector 运维部署
- 插件 API 与扩展市场（P2）
- 完整 Event Sourcing
- 真实 SSH 的生产使用：隔离、取消、审计能力验证通过之前，用 Mock
- `docs/innovation-reuse-study.md` 中未获用户确认的新契约/交接/学习写面，及直接导入竞品运行时源码（尤其 Multica 附加许可 / CodexHost LGPL-3.0 代码不得进入 Apache-2.0 模块）

## 8. 还没有设计的部分：不要自行发明

遇到下面这些，先停下来问我，不要自己编方案：
- 上下文摘要、角色记忆、代码规范沉淀到代码知识库
- 任务上下文与群消息的分离规则
- Agent 对人的决定提出异议的消息类型和流程
- 预算耗尽时的状态转移、断点保存和交接方式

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

2026-12-01 只登记九条不变量与 MockHarness；完整 32 条 FR 与 6 类 NFR 的状态、边界、v25–v27 实现及 2026-12-03 调研状态见 [`08-Implementation-Status.md`](08-Implementation-Status.md)，本表不重复。本表空白行表示尚未在这里登记，不等于未实现；以 08 与代码为准。"完成"只表示当前工作树的代码与命名测试覆盖该行描述，最新全仓 CI 门禁回归与未验证项见 `docs/testing.md` §3.14 及 §6。

| 能力 | 状态 | 证据（测试名 / 提交） |
|---|---|---|
| 任务状态机 |  |  |
| 认领租约 ★ | 完成 | `TestDifferentMockClaimersCannotBothWin`、`TestIdempotencyAndLeaseConcurrency`、`TestMockHarnessFailureFixtures`（concurrent_claims） |
| DAG 环检测 ★ | 完成 | 结构性 DAG：`store.go:742-754` 只允许依赖同项目已存在任务且任务不可重建，反向边无法写入。写入前检测：`CreateTask` 在插入前把“已存边 + 本次写入边”并集做全图 DFS（`store.go:760`、`dependencyCycle` `store.go:1031`），命中环 `ErrInvalid`。测试：`TestTaskDependencyGraphIsCreateOnlyAndAcyclic`（`invariants_test.go:68`）、`TestDependencyCycleRejectedBeforeWrite`（`invariants_test.go:165`，覆盖拒绝 / 无残留 / 删边后恢复）。 |
| 成果不可变与复审失效 ★ | 完成 | `TestArtifactRevisionPreservesReviewHistoryAndCumulativeBudget`、`TestArtifactContentCannotFollowAReview` |
| 验收器（未验收不得完成）★ | 完成 | review gate + 独立验收器组合门禁：只有 Human 能调 `VerifyTask` 与 `Review`，Mock 自审/自验均 `ErrDenied`（`TestMockHarnessFailureFixtures` false_completion、`TestRejectedResultDoesNotReleaseDependencies`）；配置 `VerifierSpec` 时，`Review(approve=true)` 须绑定当前 `(artifact_version, artifact_hash)` 的通过记录否则 `ErrVerification`（HTTP 409 `verification_failed`），覆盖规则/内容字节校验、revision 同哈希失效、白名单 adapter 执行与输出脱敏、HTTP 与 v21→v22 迁移（`verifier_test.go: TestVerifierGateBlocksApprovalUntilRulesAndContentPass`、`TestVerifierRevisionInvalidatesPriorVerificationEvenWithSameHash`、`TestVerifierAdapterCheckRunsDeclaredProgramAndRedactsOutput`、`TestVerifierHTTPAndSchemaMigrationFromVersion21`）。 |
| 幂等（重复消息无重复副作用）★ | 完成 | `TestMessagesAreAppendOnlyAndDoNotMutateTasks`、`TestWebhookGitHubAndProtocolDeliveryIdempotencyAndSecurity`、`TestA2ACreateTaskIsIdempotentAcrossActors`、`TestExecutionReplayWhileRunningDoesNotStartTwice` |
| 越权拦截 ★ | 完成 | `TestMockHarnessCannotGovernOrEscalate`、`TestWorkspaceIsolationAndRoles`、`TestPureWorkspaceRolePolicy`、`TestMockHarnessFailureFixtures`（prompt_injection_payload） |
| 撤权后阻断 ★ | 完成 | `TestRevokedRoleCannotReplayReceipt`、`TestDisabledAgentCannotReplayClaim`、`TestAccessTokenExpiryAndMembershipRevocation`、`TestWebhookHMACAndCreatorRevocation`、`TestSubscriptionCursorScopeAndRevocation`、`TestEventStreamClosesWhenReadPermissionIsRevoked`、`TestDisableAgentStopsRunningExecution`、`TestDisableAdapterStopsRunningExecution`、`TestDisableAdapterStopsInFlightVerifierCheck`、`TestRoleDeactivationStopsRunningExecutionAndBlocksStartAndMessages` |
| 人工接管单写者 ★ | 完成 | `TestHandoffBlocksAutomaticWritesUntilExplicitRelease`、`TestHandoffRequiresOwnerLeaseAndFreshVersion`、`TestCancellationCannotBypassHumanHandoff` |
| 回放零副作用 ★ | 完成 | `TestReplayHasNoSideEffects`、`TestReplayDoesNotReExecuteRuntimeWork`、`TestReplayDoesNotRunProgramsOrWriteFiles`（程序每次运行向工作区文件追加一行，回放后文件字节不变）；`replay.go` 无 `os/exec`、`net/http`、`os.` 调用。外部 Webhook 仅由“回放不产生事件/投递记录”间接证明。 |
| 事务 Outbox |  |  |
| 审计 / trace |  |  |
| 预算 |  |  |
| MockHarness（十类场景） | 完成 | `TestMockHarnessFailureFixtures` 十个子场景全 PASS（2026-12-01，7.57s） |
| Local Runner |  |  |
| SSH Connector |  |  |
| REST |  |  |
| WebSocket |  |  |
| MCP |  |  |
| Web 工作台 |  |  |
