# Agent Organization OS：创新与模块复用调研

> 更新：2026-12-03。状态：**拟定方案 / 外部候选已完成一轮源码级读取核验**（新功能实现与优先级调整须另行确认；核验结论见 §3.4）。本次以用户提供的八个创新方向与追加的 CodexHost 为输入，核对本机 Go/Beego Fork、`08-Implementation-Status.md` 的 v27 历史验收证据，以及五个项目的公开一手材料；同日经 GitHub API 与 raw 文件读取五个项目公开源码，核对 §3.2 分级并更正两处事实性描述（Orca 文件路径与同名测试、CodexHost 交接源码可读性），详见 §3.4。未部署竞品、未运行竞品测试、未引入外部代码；网页中的 `main` 链接尚未锁定不可变 commit，不形成可合并组件的承诺。

## 1. 产品重心与可验证创新

保留 ADR-001 的短期 Harness-native Collaboration Workbench 与长期 Agent Organization OS 愿景。工作台是入口，真正要证明的价值是：在明确的人工授权边界内，让异构 Harness 的协作责任、成果版本、故障恢复和客观证据可以被统一治理、比较和审计。

| 产品 | 公开可核对的重心 | 对本项目的启示 |
|---|---|---|
| [Orca](https://github.com/stablyai/orca) | 多 CLI、工作区、终端、桌面/移动与远程运行；[SSH worktree](https://orca.dev/docs/ssh) | 并行工作区和开发体验已是成熟竞争面；不重造完整 IDE |
| [CodexHost](https://github.com/BytePioneer-AI/codex-host) | 多 Harness 工作台、跨客户端同步、子会话委派、[跨 Harness 上下文交接](https://github.com/BytePioneer-AI/codex-host/blob/main/docs/architecture/cross-harness-handoff.md) | 运行时切换、会话分支/上下文交接并非独有；进一步研究受治理的任务恢复与版本证据一致性 |
| [Multica](https://github.com/multica-ai/multica) | 人与 Agent 共用任务工作台、运行节点、组织与交付协作；[Agent 文档](https://github.com/multica-ai/multica/blob/main/apps/docs/content/docs/agents.mdx) | 任务看板、Agent 池和 Squad 不是独有功能，借鉴交互与角色呈现 |
| [Oh My Multica](https://github.com/xiaohei-info/oh-my-multica) | 契约化工程交付、DAG、独立审查、确定性质量门禁 | 最接近本项目的技术研究对象；契约/证据单项不是市场空白 |
| [Agensh](https://github.com/microsoft/Agensh) | 自组织协作、去中心化研究与规模实验；[论文](https://arxiv.org/abs/2609.26781) | 借鉴实验和组织对照方法；其报告的 1,024 Agent 是特定研究条件，不是本项目目标或能力 |

这是产品重心比较，不排除竞品具备其他能力；未经统一输入和环境对照测试，不能声称本项目领先或填补了市场空白。

尤其是 CodexHost 已公开描述以完成的对话轮次为边界、派生独立目标线程而保持源线程不变的交接机制。该证据支持将“上下文交接”列为竞品已文档化能力，但不足以评判其在业务任务租约、预算、文件与成果一致性方面的验收效果，也不能据此断言这样的治理能力在其他项目中不存在。本项目的差异化必须落实为统一任务契约与客观证据之间可测量的关联，而非单独的会话转接按钮。

建议用以下三条作为 README、演示和技术文章的创新主线：

1. **协作契约驱动的治理。** 将责任、权限边界、验收约定及可审计决策连接起来，研究如何让协作提议可验证，而不是增加一套聊天指令。
2. **跨 Harness 的可恢复交付。** 关注可移植的业务成果与验证证据，不承诺迁移模型内部推理、KV Cache 或真实账号登录态。故障接管、断点内容及预算边界仍须按 AGENTS §8 确认。
3. **证据连接组织改进。** 从客观验收及历史统计研究能力评价、配置改进的价值；学习只产生待审查建议，不得自行改变授权、预算或系统提示，也不提前确定角色记忆和知识库沉淀规则。

概念关系：

```text
历史可验证证据 ──> 待人工评审的能力/组织建议
       ↑                         |
       |                         v
客观验收与审计 <── 平台授权下的协作契约与执行
```

上述循环是创新假设，不是当前已实现的自动组织闭环。

## 2. 八个方向与本机已有基础

下表的优先级是建议，不改写原 PRD 的 FR 编号、已确认 ADR 或当前阶段 5–6 的发布门禁。组件路径相对于仓库根目录；已实现基础的历史测试以 08 和 `docs/testing.md` 为准，不代表本次重新执行。

| 方向 / 建议 | 直接复用本机能力 | 缺口与拟研究的验收 |
|---|---|---|
| 协作契约 P0 | `internal/commandcenter/store.go`、`governance.go`、`accounting.go`、`verifier.go`；`internal/teamtemplate/teamtemplate.go` 的严格校验 | 统一契约、版本和各方确认未实现。先研究离线/只读契约校验、责任可追溯和授权边界；待确认协议后再考虑写面 |
| 任务协商 P1 | `messages.go` 的结构化消息、`Claim` 租约/版本/幂等、Agent identity | 缺少协商提案/匹配和角色动态调整；仅研究受限候选建议，不代替平台认领或人工决定，不引入虚拟货币 |
| 跨 Harness 可恢复交付 P0 | `agent_runtime.go`（v26）、`retry.go`、`control.go`、`replay.go`、`artifact_content.go` | 当前身份切换与人工转派不等于迁移会话、文件快照或已执行操作；优先核对客观成果与恢复证据的可读性，断点格式/自动恢复/交接规则待确认 |
| 证据驱动交付 P0 | `facts.go` 三层事实、`verifier.go` 独立验收、`deliverables.go`、`artifact_content.go` | 现有版本绑定和 SHA-256 检查是基础；验收条目与具体测试证据的映射、契约关联仍缺失。不能把 Agent 自述提升为客观证据 |
| 动态能力画像 P1 | `facts.go`、`observability.go`、任务/验收事件、`AgentRuntime` 绑定；`capability_stats.go` / `capability_evidence.go`（D 第一增量） | 已有项目及 Agent 的事实聚合、样本量、统计口径版本、来源与证据不足提示；仍无受控历史角色/Adapter 尝试级归因、模型能力排名、生产采集或自动决策。不得以单次表现决定权限或组织分工 |
| 组织级学习 P1 | 事件/审计、`templates/teams/`、团队模板 validator | 尚无学习策略、版本化经验或有效性评估；组织改进与记忆、知识库、策略更新的边界必须先由用户确认 |
| 协作冲突检测 P0 | `dependency_gates.go`（v27 条件门）、`store.go` 写前环检测、成果版本与复审门禁；`internal/commandcenter/gitdiagnostics`、`conflict_diagnostics.go`（增量 C） | 已有独立只读 Git 快照诊断与项目 TaskGraph/TaskFacts 对照；仍未接入 API、任务调度或真实工作区采集，不检测任意语义/接口冲突，不自行修改任务图 |
| 组织模拟器 P2 | `mock.go`、`fixtures_test.go`、`benchmark/` 的 SQLite/MockHarness 基线 | 有确定性故障场景和吞吐基准，无组织拓扑模拟器；优先扩展合成实验及可重复统计，不做真实大规模自治运行 |

原有基础不能重复计作新增创新：FR-010 身份跨运行时绑定/切换、FR-020 条件门（同事务求值和环检测）、FR-023 人工转派/接管、FR-030/031/034 成果版本/验收/事实模型、FR-054 部分预算与订阅能力，已在 `08-Implementation-Status.md` 登记。关键缺口仍是 FR-012/014 的角色与模板、FR-025 动态组织，以及上表提出但尚未立项或验收的能力。

## 3. 复用清单：先内部，后外部

### 3.1 现有代码优先级

| 模块 | 复用方式 | 已有命名证据（历史） |
|---|---|---|
| 对象、状态、依赖和治理 | 复用 `Store` 事务/实体边界、`CreateTask`/`Claim`、`dependency_gates.go`；不新增另一状态源 | `TestIdempotencyAndLeaseConcurrency`、`TestConditionalGateBranchesAndAutoCancelReleasesBudget`、`TestDependencyCycleRejectedBeforeWrite` |
| 运行时、身份、恢复 | 复用 `agent_runtime.go`、`runtime_store.go`、`retry.go`、`control.go`；不替换权限检查或绑定 | `TestAgentRuntimeBindSwitchAndExecutionEnforcement`、`TestAgentRuntimeSwitchBlockedDuringRunningExecutionAndHandoff`、`TestReassignEnforcesRegisteredMockStopsExecutionAndPreservesHandoff` |
| 成果和事实 | 复用 `TaskDeliverables`、`TaskFacts`、`VerifyTask` 及现有版本记录；仅从可验证事实派生指标 | `TestTaskFactsSeparatesAgentClaimsHarnessEventsAndObjectiveEvidence`、`TestVerifierRevisionInvalidatesPriorVerificationEvenWithSameHash` |
| 测试与模板 | `internal/teamtemplate`、`templates/teams`、`benchmark` 与 `fixtures_test.go` 优先扩展 | `TestValidateRejectsCycle`、`TestMockHarnessFailureFixtures`、`docs/benchmark-baseline.md` |
| 宿主与 UI | 保留 Go/Beego 登录/session、Command Center 的 feature gate、React 工作台；不将上游 `object/task.go`（评价任务）当作 DAG 任务库 | `routers/commandcenter_integration_test.go`、`web/tests/command-center.test.mjs` |

### 3.2 外部候选及复用分级

分级：**内部直接复用**（上表）、**逻辑/夹具候选**（已查看部分源码，需固定版本及复核）、**目录候选**（只确认路径，不能承诺可抽取）、**方案参考**（不导入代码）。

| 来源与模块 | 证据深度 / 建议 | 适配目标与限制 |
|---|---|---|
| Oh My Multica [`core/manifest.py`](https://github.com/xiaohei-info/oh-my-multica/blob/main/src/omac/core/manifest.py) | 逻辑候选，已读公开源码；有契约数据类、验收责任和产出/消费对象 | 对照本项目模板与 `VerifierSpec`；该 Python 实现含本地文件与环境展开逻辑，不直接移植存储层、环境展开或引入 Python 依赖 |
| Oh My Multica [`core/evidence.py`](https://github.com/xiaohei-info/oh-my-multica/blob/main/src/omac/core/evidence.py) | **最高优先级**逻辑候选，已读源码；检查报告对应源码身份及验收测试覆盖 | 研究声明校验与测试夹具，仍由现有验证器判定客观证据；来源报告、退出码或文本自己不能授权执行或通过验收 |
| Oh My Multica [`core/graph.py`](https://github.com/xiaohei-info/oh-my-multica/blob/main/src/omac/core/graph.py) | 逻辑对照，已读源码；含层级及受影响下游查询 | 可研究只读图投影；原实现以 `abandoned` 作为满足依赖的语义、部分层级算法对环的回退均不同于本项目。不替换 v27 条件门、环检查和事务状态机 |
| Oh My Multica [`core/contract_boundaries.py`、`core/acceptance.py`](https://github.com/xiaohei-info/oh-my-multica/tree/main/src/omac/core)、[`tests/test_contract_boundaries.py`、`test_manifest.py`、`test_evidence.py`](https://github.com/xiaohei-info/oh-my-multica/tree/main/tests) | **逻辑/夹具候选**；2026-12-03 已完成五个核心文件与三个测试文件的逐文件源码读取，要点见 §3.4 | 对照单元测试、只读契约和证据边界；不复用其运行循环、派发或自动合并源码 |
| Orca [`src/main/git/`](https://github.com/stablyai/orca/tree/main/src/main/git) 下的 `source-control/status/porcelain-v1-records.ts`（[链接](https://github.com/stablyai/orca/blob/main/src/main/git/source-control/status/porcelain-v1-records.ts)）、`repositories/canonical-repo-key.ts`、`refs/resolution/commit-object-ref.ts` | **逻辑/夹具候选**；2026-12-03 已成功读取三个源文件，均为纯函数或带缓存的小模块；原文档所写文件名层级与"同名测试"不成立：仓库树中这三个文件没有同名测试，相近的是 `src/shared/git/status/git-status-porcelain-parser.test.ts`（详见 §3.4） | 用于研究 Git 只读状态/身份/版本归一化和文件冲突诊断夹具；不导入 Electron、凭证机制、终端 daemon、自动派发或远程控制模块 |
| Orca [`SSH / worktree`](https://orca.dev/docs/ssh) 与 [`src/main`](https://github.com/stablyai/orca/tree/main/src/main) | 方案参考（公开文档与目录） | 对照开发工作区体验；仍由本项目受控 Runtime Broker 管理；worktree 不能代替独立 OS 权限隔离 |
| CodexHost [`packages/harness-adapter`](https://github.com/BytePioneer-AI/codex-host/tree/main/packages/harness-adapter)、[`packages/adapters`](https://github.com/BytePioneer-AI/codex-host/tree/main/packages/adapters)、[`capability-boundaries.md`](https://github.com/BytePioneer-AI/codex-host/blob/main/docs/harnesses/capability-boundaries.md) | 方案参考；目录和能力边界文档已核对，未完成实现逐文件审计 | 对照 `runtime_types.go` 的能力声明、`cli_contract.go` 的版本/健康契约；参考区分真实支持、限制与不支持的测试思路。不复用凭证导入、代理控制、自动委派或更宽松的权限模式 |
| CodexHost [`cross-harness-handoff.md`](https://github.com/BytePioneer-AI/codex-host/blob/main/docs/architecture/cross-harness-handoff.md) 所指 `packages/shared-contracts/src/thread-handoff.ts`、`packages/mapping-store/src/thread-handoffs.ts`、`packages/host-runtime/src/thread-handoff.ts` | 方案参考；2026-12-03 三个源文件均已成功读取（原文档"单文件源码未成功读取"已更正），逐文件要点见 §3.4 | 对照只读来源与目标会话来源标记的审计需求，用本项目 `AgentRuntime`、`TaskFacts`、`Replay` 的现有边界；不直接采用其上下文裁剪、注入、参数、执行器或存储；相关设计待用户确认 |
| Multica [`server/`](https://github.com/multica-ai/multica/tree/main/server)、[`packages/`](https://github.com/multica-ai/multica/tree/main/packages) 与 [Agent 文档](https://github.com/multica-ai/multica/blob/main/apps/docs/content/docs/agents.mdx) | **仅方案参考**，不提取源码、UI、数据库迁移或 daemon | 学习工作区/任务呈现及人类管理体验；当前许可证不适合直接以本项目 Apache-2.0-only 方式集成分发 |
| Agensh [`REPRODUCE.md`](https://github.com/microsoft/Agensh/blob/main/REPRODUCE.md)、其 `tasks/`、`tests/` | 方案参考；已读研究复现说明和目录，未运行 | 采用固定配置、版本、预算和单 Agent 对照的评价方法；不接管其共享上下文、运行节点和去中心化状态管理。仅进行本地 Mock/离线实验 |

以上为候选而非已完成复用。未下载、复制或修改外部源码；跨 Go/Python/Electron 的直接耦合成本较高。能以现有 Go 数据模型承接的逻辑，优先保持原有实现并补充独立测试；仅在有必要、来源与边界核验完成、用户批准之后考虑移植小模块。

### 3.3 许可证与供应链闸门

| 仓库 | 根许可证证据 | 当前策略 |
|---|---|---|
| Orca | [MIT](https://github.com/stablyai/orca/blob/main/LICENSE) | 可列为代码候选；逐文件核验子模块、依赖、第三方声明，保留版权与 MIT 文本 |
| Oh My Multica | [MIT](https://github.com/xiaohei-info/oh-my-multica/blob/main/LICENSE) | 同上；该仓库依赖 Multica 的部分须另行审查，不因 MIT 根许可证自动取得 Multica 权利 |
| Agensh | [MIT](https://github.com/microsoft/Agensh/blob/main/LICENSE) | 同上；实验数据、模型、外部工具与容器镜像另行核验 |
| CodexHost | [LGPL-3.0](https://github.com/BytePioneer-AI/codex-host/blob/main/LICENSE) | 仅方案参考；若未来拟将它作为独立组件使用，要评估具体文件许可、链接/分发方式及 LGPL 的对应义务（含保留许可与适用源码义务）。不把其源码直接改标 Apache-2.0；本轮不集成 |
| Multica | [Multica License](https://github.com/multica-ai/multica/blob/main/LICENSE) | Apache 2.0 正文带附加许可条件，涉及托管服务、商业嵌入、品牌与完整许可传递等（另有企业目录许可）。不得直接作为 Apache-2.0-only 模块复制或改标；仅参考公开设计。确有必要须另行审查授权 |

这是工程选型初筛，并非法律结论。允许复用的候选也须记录上游仓库、不可变 commit、具体文件、原版权及 LICENSE/NOTICE、依赖图/许可证、维护状态、独立性及合成测试结果。在未取得批准之前不引入依赖、不 vendor、不执行竞品安装脚本、不修改本项目开源许可。

### 3.4 源码级核验与可复用代码说明（2026-12-03）

**核验边界（事实）**：本节通过 GitHub raw 端点读取五个项目 `main` 分支的公开源码与目录树，未部署竞品、未运行竞品测试、未下载 vendor 或修改任何代码；`main` 链接未锁定 commit，下述文件位置以核验时 `main` 快照为准。表中"可复用点"是源码事实描述，**不等于已移植或已集成**；适配建议均为**拟定方案**，按 AGENTS §2/§7/§8 须取得确认后才可实施。

#### 3.4.1 Oh My Multica（MIT，最高优先级逻辑候选）

已逐文件读取 `src/omac/core/` 下 `manifest.py`、`evidence.py`、`graph.py`、`contract_boundaries.py`、`acceptance.py`，以及 `tests/` 下 `test_contract_boundaries.py`、`test_evidence.py`、`test_manifest.py`（均为源码事实）。

| 文件 | 可复用代码点（源码事实） | 适配本项目 / 限制（拟定） |
|---|---|---|
| `core/manifest.py` | `Contract` 数据类以不可变 `Provided`（接口项）、`ProducedArtifact`（产物 ID + provides）、`ConsumedArtifact`（产物 ID + producer + `evidence_mode` + requires）表达 typed artifact boundary；`EvidenceMode` 为 `fixture`/`artifact`/`live` 三态；`MISSING_CONSUMES` 哨兵区分"未声明 / 显式空列表 / 显式 null"三种 consumes 语义；`_expand_env` 对 `commands`/`verification_commands` 用 `preserve_shell` 保留运行时变量；`_atomic_write` + fsync 目录做原子落盘 | 对照 `teamtemplate` 的契约校验与 `VerifierSpec`；哨兵区分"未声明/空"的思路可用于协议版本化。**不复用**其本地文件/环境展开、manifest 存储层或 Python 依赖 |
| `core/evidence.py` | `validate_worker_evidence`、`validate_review_evidence`、`validate_acceptance_results` 三组纯校验函数：`review_source_matches` 要求报告身份与 head/pr_url 逐字匹配且 `review_protocol == omac.review/v2`；`_command_succeeded` 要求 `exit_code` 为整数 0（排除 bool）；`_collect_business_test_coverage` 要求每条验收项映射到成功命令下的具体测试；`review_goals`/`diff_reviewed`/`tests_rerun`/`coverage_checked` 等 review flag 与 `acceptance_mapping` 强制 | 最高价值逻辑：验收条目与测试证据的双向映射、报告与源码身份绑定。可用于 `facts.go` 三层事实与 `verifier.go` 的只读诊断。**来源报告/退出码/文本自身不得授权执行或通过验收**，权威判定仍在现有验证器 |
| `core/graph.py` | 纯函数 `ready_nodes`、`prioritize_ready`、`held_nodes`、`node_waves`、`downstream_of`；`RUNNING`/`NEEDS_DECISION`/`SATISFIED` 三组状态分类；`node_waves` 对环回落到 0，`downstream_of` 用反向闭包求传递下游 | 可研究只读图投影与"受影响下游"查询；**原实现把 `abandoned` 当作满足依赖**，与本项目语义不同。不替换 v27 条件门、写前环检查或事务状态机 |
| `core/contract_boundaries.py` | `manifest_boundary_errors` 校验产物 ID 唯一生产者、consume 的 producer 必须是传递上游、fixture 节点不得要求 live 证据；`contract_boundary_conflicts` 把 Reviewer 越界要求投影为带 `reason_code` 的结构化冲突（`fixture-requires-live-evidence`、`review-requires-non-upstream-artifact`、`review-requires-undeclared-artifact`）；`build_contract_boundary_decision` 投到既有 decision schema | 可直接对照 §2 的协作冲突检测 P0 与 `dependency_gates.go`；只做只读诊断，不复用运行循环、派发或自动合并 |
| `core/acceptance.py` | `AcceptanceDoc`/`Flow`/`Action` 数据类，`flow_ids`、`action_ids_by_flow` 投影；`_validate_expected_specificity` 拒绝单一通用 `expected` 覆盖 ≥30% 动作（大文档阈值 `max(12, (total*3+9)//10)`）；schema v2/v3 强制显式 id，v1 提供确定性迁移 id | 可研究验收文档结构化与"验收判据可执行性"校验，防止空泛验收；不引入 YAML 存储层 |

#### 3.4.2 Orca（MIT，逻辑/夹具候选）

2026-12-03 读取到三个文件真实位于更深的子目录（原文档路径不精确），均为纯函数或带缓存的小模块：

| 文件（相对 `src/main/git/`） | 可复用代码点（源码事实） | 适配本项目 / 限制（拟定） |
|---|---|---|
| `source-control/status/porcelain-v1-records.ts` | `parsePorcelainV1Records(stdout)` 按 `\0` 拆分 porcelain v1 字段，XY 状态码取前两字符，遇 `R`/`C` 额外消费 origin 字段，跳过长度 <4 的字段 | 作为 Git 只读状态解析夹具；不导入 Electron、终端 daemon 或凭证机制 |
| `repositories/canonical-repo-key.ts` | `readGitCommonDir(stdout, repoPath)` 为纯函数，取 `rev-parse --path-format=absolute --git-common-dir` 最后非空非 `-` 行；`getCanonicalRepoKey` 带 512 项 LRU 缓存，WSL/本地命名空间隔离，取消时不缓存；明确"调用方路径回退不是已验证身份" | 研究 Git 仓库身份/版本归一化与缓存失效；不复用远程控制与自动派发 |
| `refs/resolution/commit-object-ref.ts` | `isFullGitObjectId` 用 40/64 位十六进制正则限定完整对象 ID；`hasCommitObjectViaGitExec` 只接受完整 ID 并做 `rev-parse --verify --quiet <id>^{commit}` | 研究版本引用身份校验；不复用其执行器 |

**更正**：仓库树检索（43,822 条路径）显示这三个文件**没有同名测试**；相近测试为 `src/shared/git/status/git-status-porcelain-parser.test.ts`。§3.2 原"及同名测试"表述不成立。

#### 3.4.3 CodexHost（LGPL-3.0，仅方案参考）

原文档标记"单文件源码未成功读取"的三个交接源文件，2026-12-03 已成功读取（事实）：

| 文件 | 读到的要点（源码事实） | 参考方式（拟定） |
|---|---|---|
| `packages/shared-contracts/src/thread-handoff.ts` | zod `.strict()` 契约 `threadHandoffParamsSchema` / `threadHandoffMetadataSchema`；metadata 含 `totalTurns`、`boundaryTurnNumber`、`includedTurnNumbers`、`omittedTurns`、`preview`（上限 32,000 字符） | 对照"来源与目标会话标记"的只读审计字段；采用 zod 思路而非引入其依赖 |
| `packages/host-runtime/src/thread-handoff.ts` | `MAX_HANDOFF_BYTES = 16_000` 硬上限；`cutStartUtf8`/`cutEndUtf8` 按 UTF-8 字符边界截断；头部写入"历史记录而非新指令"的防注入声明；只接受 `status === "completed"` 的 Turn 作边界 | 对照不可信输入的防注入边界与只读交接；**不采用**其上下文裁剪、注入、执行器或存储 |
| `packages/mapping-store/src/thread-handoffs.ts` | 以目标 Thread ID 为键、zod strict 校验、原子写（临时文件 + rename）、一个 Thread 只允许一条交接记录 | 对照审计字段的持久化约束；不复用其 store |

`docs/harnesses/capability-boundaries.md` 逐 Harness 区分"真实支持 / 限制 / 不支持"，可用于 `runtime_types.go` 能力声明与 `cli_contract.go` 版本/健康契约的表述。**LGPL-3.0 仅方案参考，本轮不集成、不改标 Apache-2.0。**

#### 3.4.4 Multica（附加许可）与 Agensh（MIT）

- Multica：`LICENSE` 确认为 Apache-2.0 正文 + Part I 附加条件，`server/ee/`、`packages/ee/` 另受商业许可；`server/` 含 `cmd`、`ee`、`internal`、`migrations`、`pkg`。**仅参考公开设计**，不提取源码/UI/迁移/daemon。
- Agensh：`REPRODUCE.md` 给出固定配置、版本、预算、镜像摘要与单 Agent 对照的记录方式（默认 8 workers、6 小时、`gpt-5.6-sol`、272k 上下文）。**仅借鉴对照实验方法**，不接管共享上下文、运行节点与去中心化状态；只做本地 Mock/离线实验。

## 4. 32 项决策复盘：保留决策，重排关注点

| ADR 编号 | 保留内容 | 拟调整重点 |
|---|---|---|
| 1、3、8 | 原产品愿景、混合自治、动态组织 | 突出契约和可验证组织改进；不将新 P0 建议视为原决策已变更 |
| 2、30、31、32 | Fork、开放边界、商业化方向、许可证 | 不换技术底座；复用先审许可证，避免双控制平面 |
| 4、9、10、11、12、16、18、19、20、23、24、26、28 | 事件、DAG、租约、通信、成果、安全、人工控制、恢复、观测、只读回放、事实、存储和不变量 | 作为所有创新模块的约束和测试基线，不做第二状态机 |
| 5、6、7 | 身份、角色、会话分离 | v26 绑定为基础；角色动态绑定和迁移不提前规定未确认的上下文规则 |
| 13、14、17 | Local/SSH/Remote、凭证隔离 | 先满足受控执行需求，不追求连接数量；真实 SSH/CLI 仍需隔离验收 |
| 15、25 | 工作台、三端 | 响应式 Web 优先，原生壳是否延后由用户决定；不取消原三端需求 |
| 21、22 | API-first、复合 Agent | 保持已有接口和权限；暂不扩展未获批准的 P1/P2 API |
| 27、29 | Mock/真实 Harness 测试、对照 Benchmark | 优先比较协作收益而非功能数量或模型能力；扩大合成对照场景 |

所有 32 条原决策保留，不把此调研写为已确认新 ADR。涉及 AGENTS §2 的实现、§8 未定的交接/预算状态/角色记忆及上下文边界，必须先取得明确确认。

## 5. 更新后的演进顺序与验收（2026-12-03）

当前开发沿双轨推进：阶段 5–6 的 `ROADMAP.md` 近端发布门禁保持 P0 优先；差异化复用按“只读优先、洁净 Apache-2.0、先无阻塞再受门控”的顺序执行（**A/C 只读层及 D 只读统计与合成对照已落地；B 待确认 §8**，不是固定四周工期，亦未批准任何新写面）：

| 增量 | 状态与顺序 | 优先成果 | 可验证的验收方式 |
|---|---|---|---|
| A | **已落地只读诊断层（2026-12-03）** | 协作契约与证据模型梳理 | 基于合成任务离线检查验收责任、版本错误及越界提议；保留现有命名不变量。已以 Apache-2.0 洁净 Go 实现落于 `internal/teamtemplate/contracts.go` 与 `internal/commandcenter/evidence_diagnostics.go`（零外部依赖、零 schema/写面变更、严格只读非权威诊断；证据见 `08-Implementation-Status.md` §3.30 与 `docs/testing.md` §3.20） |
| C | **独立与 Store 侧只读层均已落地（2026-12-03）** | 文件/版本冲突诊断 | 独立包 `internal/commandcenter/gitdiagnostics`（§3.31 / 测试 §3.21）与控制平面只读层 `internal/commandcenter/conflict_diagnostics.go`（`ParsePorcelainV1Records`、`ReadGitCommonDir`/`RepoKeyCache`、`IsFullGitObjectID`、`DiagnoseWorkspaceConflicts`、`(*Store).DiagnoseProjectConflicts`；§3.32 / 测试 §3.22），均保持零外部依赖、零 schema/写面变更、严格只读非权威 |
| B | **只读诊断层已落地（2026-12-05）；MockHarness 中断评审未实施** | 可移植恢复证据评审 | §8 三项决策已确认：沿用现有预算状态机制、断点只记录客观证据引用、沿用人工接管单写者；`recovery_evidence.go` 只做非权威只读比较（见 `08-Implementation-Status.md` §3.42） |
| D | **只读统计与合成对照均已落地（2026-12-03）** | 能力统计与对照实验 | `Store.ProjectCapabilityStats` 依据持久化事实聚合项目/Agent，严格校验当前成果版本/摘要、最新客观验收和人工批准，披露样本、来源和缺失证据（状态 §3.34 / 测试 §3.24）；`benchmark/quality_bench.go`（`-suite quality-gate`）完成“契约/证据质量门 vs 普通编排”的合成对照实验，如实披露失败样本与不可测项（状态 §3.36 / 测试 §3.26）；不改变权限或分工 |

演示建议：在虚构、隔离的软件工程任务中展示人授权的多个 Harness 角色，注入 Mock 中断和版本不一致，展示平台如何保留事实、要求复审和支持人工恢复。真实 CLI 接入、无人值守迁移、自动接管和组织策略学习未获验收前，只显示拟议能力，不作为可执行演示承诺。

Benchmark 的研究问题是：在相同输入、固定版本与预算的条件下，相比普通任务编排，增加契约/证据质量门能否减少错误验收，以及为此付出何种返工和协调成本。原控制面吞吐比较不能回答该问题；现 `quality-gate` 已在确定性合成故障中对照错误验收、失效证据识别、人工介入、重复副作用、恢复时间与资源成本。当前数据只证明该合成设置下的证据识别与成本权衡，不证明真实模型、真实协作的总返工或人工成本下降；必须同时保留样本数、分布、失败样本与不可测项。

### 增量 A：只读契约与证据诊断（已实现）

用户确认的本轮范围为离线、确定性契约校验，而非新的治理写面。当前源码中，`internal/teamtemplate` 负责声明式产出/消费边界、验收条目、图投影与审查越界诊断；`internal/commandcenter/evidence_diagnostics.go` 的 `DiagnoseEvidenceBundle` 检查自述报告的结构和来源标识一致性，`Store.DiagnoseTaskEvidence` 基于现有 `TaskFacts` 读取客观摘要与验收记录。后者区分 `ClaimsConsistent` 和 `ObjectiveReady`，并对给定的成果版本与哈希显示不一致的 review 版本。自述报告不能替代客观校验；不能将诊断结果当成对当前任务的批准或权威验收结论。

2026-12-03 兼容性补强：`templates/team-schema.json` 对齐 `openagent.team/v1` 已有的四项可选契约字段，编码不再将未声明的 `consumes` 转成无效 `null`。原有三份模板与合成契约经过加载、JSON 编码、重新加载后保持等价；显式空数组与无效 `null` 的区别保留。新增三个命名测试见 `docs/testing.md` §3.20。没有新增 schema 版本、HTTP/SDK 接口、持久化映射、运行时执行或状态变更；其他增量仍须按 AGENTS §5、§7、§8 确认。

只借鉴 §3.4.1 的关联思路，未移植外部源码、未引入依赖。实际实现与已执行证据以 `08-Implementation-Status.md` §3.30 和 `docs/testing.md` §3.20 为准。

### 增量 C：独立只读文件范围与版本诊断（已实现）

按用户本轮明确确认的范围，用 Git 官方 [porcelain v1](https://git-scm.com/docs/git-status#_porcelain_format_version_1) 与 [common directory / canonical path 约定](https://git-scm.com/docs/git-rev-parse) 独立实现 Apache-2.0 模块 `internal/commandcenter/gitdiagnostics`，不移植 Orca 运行时或第三方源码、不引入第三方依赖：

- `ParsePorcelainV1Z` 解析 NUL 分隔、两字符状态码与原始文件名，按 Git `-z` 顺序识别重命名/复制的目标与来源；保留空格、换行、反斜杠及非 UTF-8 字节，不对文件路径执行解释或访问。畸形或超限输入整体失败，不返回部分结论。
- `NormalizeRepositoryKey` 按显式宿主命名空间、路径风格与已提供的 canonical common dir 比较仓库身份；支持 POSIX（含 WSL 命名空间）、Windows 驱动器及 UNC 路径的词法规范化，不使用工作目录回退，不推断跨宿主/clone 同一性、不解析符号链接。不自动折叠名称大小写。
- `NormalizeObjectID` 只接受 40/64 位非零十六进制 ID 并统一字母大小写；**格式校验不证明对象存在或属于 commit**。版本不同只表示 ID 不同，不推断提交祖先或实际差异；不同仓库/对象格式明确标识不可比较或不可直接判断版本。
- `CompareSnapshots` 对同一提供的身份比较两个状态片段，报告精确路径、组件级父子重叠及各自的未合并路径；忽略 `!!`，复制源只作保守范围提示，不声称源被修改。输入为 nil 时拒绝，非 nil 空状态表示已提供的空观测。上限为每份状态 4 MiB、4096 条记录、每路径 4096 字节，最多 4096 个重叠结果；超限明确失败。输出排序稳定，`SideEffects: false`、`Authority: diagnostic_only_non_authoritative`，没有 `safe_to_merge` 或验收通过标记。

当前是库级诊断，既不获取 Git 数据，也不写 DB、调用 Adapter、读取凭证、合并文件或改变任务状态。真实合成 Git 夹具验证关联 worktree、重命名顺序和比较前后状态一致。同期项目层 `conflict_diagnostics.go` 复用 `TaskGraph` / `TaskFacts` 对照活跃任务、声明范围及过期 review，并复用此处严格状态解析和非零对象 ID 规范化；缺失或坏状态不得被标记为 `Clean`。项目层原有宽容解析辅助函数不用于完整性诊断；其身份处理仍有兼容语义，`Verified` 不代表独立可信采集。输入来源、时效和采集完整性仍须由未来获准的受控入口保证；状态片段不包含已提交 diff，不检测符号链接/大小写别名、内容级 merge conflict 或任意接口语义，不能替代 review/verifier。证据见 `08-Implementation-Status.md` §3.31–3.33 与 `docs/testing.md` §3.21–3.23；B 的交接、预算规则和 D 的后续对照/写面仍未批准实施。

2026-12-03 增量 C 诊断补强（本地专项验收完成）：当提供了合法的审查绑定 Commit，但 HEAD 缺失、无效或双方使用不同 Git 对象格式时，项目层返回专门的不可比诊断，而不是将证据不足视为无冲突或已确认过期。这仅是非权威只读提示。新增命名测试六个子场景与项目侧、独立 Git 库回归均通过，证据见 `docs/testing.md` §3.23；全仓 CI 和发布门禁状态不变。

### 增量 D 第一增量：基于持久化事实的能力统计（只读已实现）

`internal/commandcenter/capability_stats.go` 的 `Store.ProjectCapabilityStats` 在同一项目授权与数据库读取事务内，聚合任务终态、成果内容、已存验收记录、人工 review、执行记录、返工版本与预算使用；`capability_evidence.go` 复用既有客观事实模型，独立计算保守的证据覆盖分类。没有读取 Agent 消息/自述作为分数，不调用 Adapter，不写入组织角色或状态，不将 `CapabilityAdvisory` 自动执行。

统计口径（`statistics_version=openagent.capability-stats/v1`，数据库 schema v30）：

- 样本单位为任务，分母是 `completed` / `failed_terminal` / `cancelled` 的数量。完成率 = completed / 终态样本；客观证据覆盖率 = 具备当前版本客观验收证据的 completed / 终态样本。无样本时 rate 为 nil；少于 5 个样本标记 `InsufficientSample`，该阈值仅是解释提示，不是置信界或统计显著性证明。
- 客观证据覆盖要求当前 `(artifact_version, artifact_hash)` 与原成果行、内容实际 SHA-256/长度/类型一致；对应最新验收记录（按 sequence）通过且至少包含 `artifact_content` 或 `adapter_check`，全部检查通过，并有同版本/哈希的有效人工批准记录。仅检查 `evidence_terms` 的通过仍是已存平台记录，但不能作为客观覆盖。旧版本即使哈希相同也不能沿用；后续失败不被早先通过掩盖。本分类是分析口径，不改变现有状态机/验收门禁。
- `DigestVerifiedArtifacts` 与 Agent 的 `DigestMismatchedOrAbsent` 统计独立不可变成果版本；`MissingObjectiveRecords` 统计缺上述完整证据的 completed 任务，两者不能混用。历史 verifier/review 次数不是独立任务样本；重复验收不增加分母。
- 来源计数区分 `mock_fixture`、`legacy_import`；完成任务的 Agent 归属基于当前不可变成果的存储提交者，无法归属的终态计入项目 `UnattributedTerminalTasks`，不猜测旧认领者。其他任务按当前 claimant/历史关联/assignment 归组，当前角色/Adapter 版本仅展示当前绑定，非历史每次尝试的精确归因。预算为平台单位和任务归组，不是单 Agent 的真实调用成本。当前数据不能作为跨模型或生产能力排名。

本机 `TestCapability*` 8/8 通过（含客观分类 20 个子场景、真实临时 SQLite 记录、授权隔离、Mock/历史来源、证据缺失/摘要篡改及读前后任务/租约/预算/事件一致，详见 `docs/testing.md` §3.24）。交付边界：仅 Store 层内部查询，无新增 API/Web/SDK、Schema 或依赖；全量项目读取的规模/分页及生产样本未验收，不产生自动分工、授权或知识库记忆。见 `08-Implementation-Status.md` §3.34。

### 增量 D 第二增量：契约/证据质量门合成对照 Benchmark（离线已实现）

`benchmark/quality_bench.go`、`quality_observations.go` 与 `quality_bench_test.go`/`quality_observations_test.go` 在 `ccbench` 新增 `-suite quality-gate`（`openagent.quality-gate/v2`，保留 `-suite all` 原三套件 JSON/表格向后兼容）：以确定性 `WorkloadDigest` 标识任务计划，在相同输入、预算与 5 类合成故障分布下比较 `plain_orchestration` 与 `contract_evidence_gates`（实测 40 任务全量评测 `eval=40/40` 下错误验收率 `60.0% → 0.0%`、失效证据检出率 `0.0% → 100.0%`，伴随返工 `8 → 32`、人工介入 `0 → 32` 与消耗预算 `72 → 120` 的可量化权衡，重复业务副作用均为 `0`），按场景与样本分类保留未执行/失败/预期失败记录（`MetricsComplete=false` 时比率保持 `null` / `n/a`），并声明不可测项（`model_reasoning_quality`、`live_provider_token_cost`、`real_os_sandbox_isolation`、`production_ssh_latency`）。证据见 `08-Implementation-Status.md` §3.36 与 `docs/testing.md` §3.26 / §3.28；B 的 §8 规则、真实生产规模与真实模型对比仍未推进。

**2026-12-03 方法补强（质量报告 v2）**：`benchmark/quality_observations.go` 将计划、尝试、最终状态读取、实际评估及预期/异常失败分别对账，按场景输出覆盖和计数。worker 中断保留其失败/部分重复副作用与后续未尝试样本；缺失、身份不一致或非预期终态时 `metrics_complete=false`，错误验收/失效检出率为 JSON `null`（终端 `n/a`），非零退出，不将缺样本当 0%。固定任务 ID + 场景顺序的 SHA-256 `workload_digest` 与 `quality_report_version=openagent.quality-gate/v2` 用于核对两次计划（不等于源码 commit 或环境指纹）。本机两次 40 任务、4 worker、`work-ms=0` 的完整报告，摘要及确定性计数一致，两个 arm 各 40/40 实际评估、8 个预期终止、无执行/读取错误或未尝试项，原对照计数保持；不声称耗时或生产结果相同。人工介入只计检测故障后脚本触发的额外介入，不计全部 Review，也未测真实人工工时。证据见 `08-Implementation-Status.md` §3.38、`docs/testing.md` §3.28 与 `benchmark/README.md`。

## 6. 当前明确不做

- 不直接引入竞品工程、包或运行服务，不复制 Multica 受附加许可约束或 CodexHost LGPL-3.0 源码到本项目 Apache-2.0 模块。
- 不扩大 Agent 权限、不自动化登录、不绕过服务商配额、不以 Agent 自述推进状态或最终验收。
- 不把未知的断点保存、预算状态、上下文/群消息分离、异议流程、角色记忆和知识库设计写成现行协议。（2026-12-30 更新：这四项设计已由用户确认并记录于 [ADR-0038](adr/0038-budget-objection-context-knowledge-governance.md)，但 M1–M4 实现前仍不是现行协议。）
- 不把研究目标或公开论文的实验数字写成项目完成状态；真实生产兼容性、OS 隔离、部署和竞品性能仍未验证。增量 A/C/D 第一增量的通过范围仅限已有本机测试证据，不代表完整组织治理功能交付。
