# ADR：32 项 Grill Me 决策记录

> 记录目的：保留对话决策，不等同于源码事实。对话引用中只可读取到末尾决策与线程摘要；因此以下逐项编号按已知主题重建，凡无法由当前缓存逐字核对者均标注“待回溯确认”。

状态：**已确认** = 用户已同意；**拟定** = 推荐实现；**待核验** = 需要原对话正文、OpenAgents 源码或依赖审查。

| # | 决策 | 结论 | 优先级 | 状态/备注 |
|---:|---|---|---|---|
| 1 | 产品定位 | Harness-native Collaboration Workbench，长期 Agent Organization OS | P0 | 已确认 |
| 2 | 基础工程 | 基于 OpenAgents 模块化 Fork | P0 | 已确认；源码待核验 |
| 3 | 协作模式 | 混合自治：平台治理确定性、Agent 执行自治 | P0 | 已确认 |
| 4 | 调度模型 | 事件驱动、异步优先 | P0 | 已确认 |
| 5 | 身份边界 | Agent 身份与 Harness 运行时解耦 | P0 | 已确认 |
| 6 | 角色边界 | 角色与身份、运行时、会话分离且可动态绑定 | P0 | 已确认 |
| 7 | 会话边界 | 会话是可审计执行上下文，不等同于 Agent 身份 | P0 | 已确认 |
| 8 | 组织模型 | 支持动态组织、团队、矩阵式分工 | P1 | 已确认 |
| 9 | 任务模型 | 任务图支持依赖、并行、条件门和人工审批 | P0 | 已确认 |
| 10 | 任务认领 | 租约/版本/幂等控制，禁止重复有效认领 | P0 | 拟定实现；原则已确认 |
| 11 | 通信形态 | 自然语言通信与结构化任务协议并行 | P0 | 已确认 |
| 12 | 成果模型 | 成果版本化、可验证、审查绑定版本 | P0 | 已确认 |
| 13 | 运行时范围 | 本地、远程 Connector 纳入统一运行时抽象 | P0 | 已确认 |
| 14 | SSH 支持 | SSH 是一等运行时路径，具备最小权限与审计 | P0 | 已确认修订；实现待核验 |
| 15 | 工作台形态 | Command Center + IDE 式模块化工作台 | P0/P1 | 已确认 |
| 16 | 安全范式 | 零信任、最小权限、分层预算治理 | P0 | 已确认 |
| 17 | 凭证策略 | 凭证与普通 Agent 上下文隔离，短期化、可撤销 | P0 | 已确认原则 |
| 18 | 人工控制 | 支持人工审批、接管、暂停、取消 | P0 | 已确认 |
| 19 | 故障恢复 | 断线、拒绝、超时、重试、转派和恢复 | P0 | 已确认 |
| 20 | 可观测基础 | 结构化事件、trace、audit、运行时日志、metrics | P0 | 已确认 |
| 21 | 外部开放 | API-first；REST、WebSocket、MCP、CLI、Webhook、A2A 分层 | P0/P1 | 已确认修订为 D：长期完整开放平台/生态方向 |
| 22 | 复合 Agent | 整个团队可作为单一复合 Agent 对外服务 | P1 | 已确认 |
| 23 | 回放策略 | 状态/会话回放为 P1；回放不触发副作用 | P1 | 已确认原则 |
| 24 | 三层事实 | 自述、运行时事件、客观验证证据分离 | P0 | 已确认原则 |
| 25 | 客户端 | Web、桌面、移动三端 | P1 | 已确认；Web/PWA 与桌面架构已由 ADR-0036 / ADR-0037 落地，移动端保留共享 API 骨架 |
| 26 | 存储取舍 | 关系型业务状态 + Outbox + 追加事件；暂不完整 Event Sourcing | P0 | 已确认推荐 |
| 27 | 测试策略 | MockHarness + 真实 Harness + 故障注入 + 对照 Benchmark | P0/P1 | 已确认 |
| 28 | 确定性不变量 | 权限、依赖、幂等、验收、接管等必须程序化保证 | P0 | 已确认 |
| 29 | Benchmark | 用可复现任务比较异构协作与单 Harness 基线 | P1 | 已确认 |
| 30 | 开源边界 | 控制平面、协议、SDK、运行时、三端、安全、Benchmark 开源 | P0 | 已确认 |
| 31 | 长期商业化 | 未来可探索云托管/支持服务，不削弱自托管 | P2 | 已确认方向 |
| 32 | 许可证与治理 | Apache-2.0；保留上游许可证与源码头，上游/NOTICE/依赖已核验 | P0 | 已核验；见 ADR-032 |

## 关键 ADR 摘要

### ADR-014：SSH 一等支持

选择 SSH 是因为它覆盖个人服务器、开发机和无专用 Agent 服务的环境。代价是 host key、密钥、远端进程、网络中断和凭证撤销更复杂。首版必须把 SSH 放在 Adapter 契约中，而非由 UI 拼接命令；详细安全要求见 [05-Security.md](05-Security.md)。

### ADR-021：从 API-first 向完整开放生态演进

P0 先稳定 REST/WS/MCP，P1 增加 CLI、Webhook、SDK、A2A，P2 再开放插件 API、扩展市场和更完整第三方生态。外部开放不能绕过 AuthN、Policy、Budget、Audit。

### ADR-025：Web/桌面/移动三端

三端共享控制平面与权限。[ADR-0036](docs/adr/0036-web-pwa-delivery-scope.md) 明确 Web/PWA 是 v1 主管理工作台。[ADR-0037](docs/adr/0037-desktop-client-architecture.md) 补充了原生桌面宿主和共享客户端方案。移动端保留共享 API 骨架，原生移动壳尚未交付。

### ADR-032：上游基线与许可证（已核验）

> 范围说明：本节“已核验”仅指上游 commit、许可证兼容性与 NOTICE 义务，不代表产品实现已验证。逐条实现状态见 [08-Implementation-Status.md](08-Implementation-Status.md)。

实现基线锁定为当前检出仓库 `the-open-agent/openagent`，`origin = https://github.com/the-open-agent/openagent.git`，commit `f2338321f65ad7dd65d0749ad0bd95efa7c2c881`（master，2026-11-06）；未修改远端配置。

设计讨论中提及的 `openagents-org/openagents` 同为 Apache-2.0 仓库（页面标注 `License: Apache 2.0`，根目录 LICENSE 为 Apache License 2.0），但它是 TypeScript/Python 的 Agent Workspace 产品（npm/PyPI 包、Launcher、SDK），与当前 Go/Beego 单二进制代码库不同源。切换到该项目不是 Fork 而是重写，因此不采纳；该结论是工程取舍，不构成对项目质量的评价。

许可证兼容性：Apache-2.0 → Apache-2.0，无冲突。两个候选上游均无 NOTICE 文件（当前仓库 `NOTICE` 路径返回 404），因此 Apache-2.0 §4(d) 的 NOTICE 传递义务未被触发；`LICENSE` 原文保留，655 个源码文件保留 `Copyright ... The OpenAgent Authors` 与 Apache-2.0 头，本轮新增 Go/TS 文件同样带许可证头。本轮 Command Center 改动未新增任何 Go 或前端运行时依赖，`web/package.json` 仅新增两条测试脚本，未复制或 vendor 第三方代码。

仍需组织级流程处理：若未来引入 `openagents-org/openagents` 的桌面 Launcher 或 Agent Connector（其单独声明 MIT），须补充独立 NOTICE 与依赖清单；完整依赖许可证矩阵、漏洞扫描和法务最终意见不在本次代码核验范围内。

## 未决与回溯任务

- 逐字核对第 1—28 问原文与用户选择；当前引用只暴露部分末尾轮次。
- ~~审查 OpenAgents Fork 的实际模块和 commit。~~ 已完成 commit 与许可证核验（ADR-032）；模块映射以当前检出代码为准。
- ~~复核许可证兼容性、依赖版本、连接器能力和三端框架。~~ 许可证兼容性已核验；连接器能力与三端框架仍属产品范围验证，未因本次代码核验而关闭。
- 对所有“已确认”决策补充原始消息 ID 或 ADR 证据链接。

## 后续 ADR

ADR-033 及之后的新决策使用独立文件，索引在 [docs/adr/README.md](docs/adr/README.md)。首个新记录是
[ADR-033：以确定性 Harness 基准控制面](docs/adr/0033-control-plane-benchmark.md)，它把基准的
测量边界、替代方案和“不代表模型质量”的限制固化下来。

[ADR-0038](docs/adr/0038-budget-objection-context-knowledge-governance.md) 记录任务预算耗尽、结构化异议、任务上下文隔离及知识条目治理。M1–M4 的实现提交为 `96dc9902`。v43–v44 的回执清理和独立隐私脱敏见[实现状态 §3.110–§3.112](08-Implementation-Status.md#3112-版本与验证范围)。

### 2026-12-03 竞品与复用复盘（拟定方案，非已确认 ADR）

[创新与模块复用调研](docs/innovation-reuse-study.md) §4 逐组覆盖 ADR-001 至 ADR-032；不撤销、不改写既定决策。建议在已确认的 Go/Beego Fork 与确定性治理基础上突出协作契约、跨 Harness 可恢复交付和证据驱动组织改进；不以完整 IDE、三端或 Harness 数量竞争。任何改变原有优先级/产品承诺、协议边界、第三方代码或未决交接/记忆设计的选择，须经用户批准后另起 ADR，不能将这次调研视为批准。
