# 开发路线与实施任务

> 路线是计划，不是进度证明。阶段 0–6 的代码/测试现状见 [ROADMAP.md](ROADMAP.md) 与 [08-Implementation-Status.md](08-Implementation-Status.md)；原生桌面/移动、真实 Harness 和真实 collector 仍是发布门禁。

## 阶段 0：源码与许可证勘察（P0）

目标：确认 Fork 基线，不提前假设上游能力。

任务：锁定上游 commit；绘制 Agent/Session/Tool/Runtime/Message 模块；检查扩展点、测试、依赖和许可证；建立适配层边界；输出复用/替换清单和风险登记。

退出条件：可启动最小 Fork；许可证与 NOTICE 方案通过审查；所有“待源码验证”项有结论或负责人。

## 阶段 1：控制平面最小闭环（P0）

交付：组织、工作区、项目、Agent 身份、角色、Harness 注册；任务 DAG、认领租约、状态机、预算；REST；关系型状态库、事务 Outbox、事件和审计；MockHarness。

退出条件：通过基础 E2E 和不可妥协不变量测试；可创建任务、完成客观验收并查询时间线。

## 阶段 2：本地与 SSH 运行时（P0）

交付：Local Runner、SSH Connector、Adapter Registry、健康检查、取消、断线恢复、凭证引用、路径/网络/资源隔离；CLI Adapter 还必须完成独立 OS 用户/容器 home、凭证目录 denylist、`auth_required`/`quota_exhausted` 状态和订阅级并发限制。

退出条件：SSH 测试在专用低权限环境通过；无密钥泄露；CLI 登录态与宿主 home 隔离；额度耗尽不被误判为任务失败；离线、超时、重复消息、撤权和人工重新登录场景有证据。

当前进度：Command Center 已推进至 schema v30（v24 合成 CLI 与日配额、v25 重试豁免和单任务配额、v26 跨运行时身份绑定/切换、v27 条件门与预算释放、v28 阻塞任务对账迁移、v29 协作消息轮数上限、v30 FR-012 动态角色模型与在途撤权终止），最新回归见 `08-Implementation-Status.md` §3.29–§3.30 与 `docs/testing.md` §3.19–§3.20。剩余真实 OS 权限隔离/SSH/CLI 登录兼容性及真实订阅恢复仍是发布门禁，不因契约通过而关闭。

## 阶段 3：Command Center 与协作体验（P0/P1）

交付：Web 模块化工作台、任务图、时间线、审批、人工接管、成果版本和验证器；WebSocket 实时更新；结构化消息与自然语言会话并行。

退出条件：用户能定位失败因果链；接管单写者约束成立；成果变更会触发复审。

## 阶段 4：API-first 与复合 Agent（P1）

交付：MCP、CLI、Webhook、SDK、A2A 适配草案；团队作为复合 Agent；外部调用的身份、预算和审计。

退出条件：GitHub Issue/CI 之类的外部事件可通过受控入口创建任务并接收结果；契约版本和重试语义稳定；每个 CLI Adapter 的锁定版本、认证失败、额度错误和输出夹具契约测试通过。

## 阶段 5：三端与可观测性（P1）

交付：桌面本地/SSH 集成、移动审批/告警/接管、跨端通知；状态与会话回放；OpenTelemetry 导出；成本和资源指标。

退出条件：Web、桌面、移动共享权限和 API；移动端不实现独立编排；回放零副作用；发布前兼容性报告完成。

## 阶段 6：Benchmark 与开源生态（P1/P2）

交付：可复现 Benchmark、基线报告、Adapter SDK、团队模板、技能注册表、贡献指南、SECURITY、ROADMAP、CHANGELOG、LICENSE、NOTICE、`docs/adr/`。

退出条件：至少三类基线比较；结果和环境可复现；开源边界与第三方许可证审查完成。

## 阶段 7：Agent Organization OS（长期 P2）

方向：动态组织编排、跨用户协作、复合 Agent 服务、插件 API/扩展生态、可选云托管与企业支持。任何商业化不得削弱核心协议、自托管和安全治理的开放性。

### 演进路线与双轨开发方向（2026-12-03 更新）

阶段 5–6 仍以关闭 [ROADMAP.md](ROADMAP.md) 的近端发布门禁为第一优先级；同时按 [创新与模块复用调研](docs/innovation-reuse-study.md) 以“只读优先、洁净 Apache-2.0、零破坏现有不变量”的原则推进 Agent Organization OS 差异化增量：

1. **主线一（P0，发布前门禁收口）**：
   - 在目标分支同一候选提交跑通远程 GitHub Actions（Linux 全包 `-race`、Python 3.12 wheel 离线打包、`command-center-browser.yml` 三视口真实 Chromium 渲染矩阵）。截至 2026-12-04，`a329f7d4` 已确认 Build/SDK/浏览器/依赖审计同 SHA 全绿；元数据对账与具名 runner 事件复算亦通过（`08-Implementation-Status.md` §3.47–3.48）。2026-12-05 本地进一步将依赖审计纳入 `main`/`master` 每次 push 和所有 PR 的无路径过滤触发契约（见 §3.52）；后续新候选仍需相同远程验收，真实设备、低权限 OS 与外部部署门禁不因此关闭。
   - 完成独立 OS 用户/容器隔离、人工登录恢复与锁定版本兼容性验收，再开放真实 CLI/SSH 执行环境。
   - 完成外部 Connector/OTLP 联调、包发布决策，以及 Web/PWA 与原生端壳范围确认。
2. **主线二（差异化复用演进，只读层优先）**：
   - **增量 A（已落地只读诊断层，2026-12-03）**：已在 `internal/teamtemplate/contracts.go` 与 `internal/commandcenter/evidence_diagnostics.go` 实现契约边界、审查冲突码、验收特异性、无环图投影与证据/来源身份映射的纯 Go 只读诊断（不改 schema、不新增写面、不替代 `VerifierSpec`/`VerifyTask`；见 `08-Implementation-Status.md` §3.30 与 `docs/testing.md` §3.20）。
   - **增量 C（已落地只读诊断层，2026-12-03）**：`internal/commandcenter/gitdiagnostics` 实现 Git porcelain v1 `-z` 解析、显式命名空间下 common-dir 规范化、完整对象 ID 格式校验及文件范围/版本对照；项目层复用严格解析并对照任务/审查事实。合成、真实临时 Git worktree 及项目定向测试通过（见 `08-Implementation-Status.md` §3.31–3.32）。未接入真实工作区采集、API 或调度，不能判定合并安全或修改任务图。
   - **增量 B（已落地只读诊断层，2026-12-05）**：用户已确认 `AGENTS.md` §8 三项决策——沿用现有预算耗尽状态机制、断点只记录客观证据引用（不含上下文/文件快照）、沿用人工接管单写者租约；`recovery_evidence.go` 仅做非权威只读比较，不新增状态/schema/写面。MockHarness 中断注入、API/写面与跨 Harness 运行时仍未实施，不直接采用 CodexHost LGPL-3.0 源码（见 `08-Implementation-Status.md` §3.42）。
   - **增量 D（只读能力统计与合成对照实验均已落地，2026-12-03）**：`Store.ProjectCapabilityStats` 复用客观事实，输出项目/Agent 样本量、完成率、严格的当前成果证据覆盖率、来源、缺失证据及只读建议（见 `08-Implementation-Status.md` §3.34）；`benchmark/quality_bench.go`（`-suite quality-gate`）完成“契约/证据质量门 vs 普通编排”的合成故障对照实验，量化错误验收率、失效证据检出率、返工、人工介入、重复副作用、恢复耗时、资源成本、失败样本与不可测项（见 `08-Implementation-Status.md` §3.36 与 `docs/testing.md` §3.26）。仍未包含真实模型/生产历史归因，不自动修改权限、预算、角色或提示词。

**明确边界**：避免把开发时间投入完整 IDE、过早重造原生壳或堆积连接器，但不变更既有三端与 API 协议承诺；严格排除 Multica 附加许可源码与 CodexHost LGPL-3.0 源码进入本项目 Apache-2.0 模块；新契约/交接/组织学习**写面**未获确认前不实施。

## 跨阶段风险与决策门

| 风险 | 触发条件 | 决策门 |
|---|---|---|
| 上游不可扩展 | 缺少运行时/事件钩子 | 增加防腐层或评估替换模块 |
| SSH 不可安全隔离 | 无低权限/取消/审计能力 | 延后真实 SSH，保留 Mock |
| 三端成本过高 | 核心 API 未稳定 | 先 Web，桌面/移动保持 P1 |
| Agent 结果不稳定 | 验收率波动/成本失控 | 强化验证器、预算与人工门 |
| CLI 登录态泄露 | Agent 可读宿主 home 或凭证目录 | 独立 OS 用户/容器、凭证路径 denylist、Secret Store 引用；未通过则不进入真实 Harness 验收 |
| 订阅额度耗尽 | 并发请求撞到 provider 限额 | `quota_exhausted`/`rate_limit` 状态、订阅级 `max_concurrency`、延后/转移/人工处理，不消耗任务重试次数 |
| CLI 版本漂移 | 参数、认证或输出格式变化 | 锁定版本、脱敏夹具、Adapter 契约测试，升级前先通过兼容性门禁 |
| 生态过早复杂 | 插件需求超过核心稳定性 | 延后 P2 插件市场 |

## 首批实施 Backlog

1. 建立仓库文档骨架和状态标签。
2. 完成 OpenAgents 源码/许可证审查报告。
3. 定义领域模型、事件 schema 和协议版本。
4. 实现任务状态机、DAG、claim lease、Outbox 和审计。
5. 实现 MockHarness 与十类异常行为。
6. 实现 Local Runner，再实现 SSH Connector。
7. 接入 REST、WebSocket、MCP 最小集。
8. 建立 CI 六层测试和 Benchmark 数据格式。
9. 完成 Web 核心工作台，再规划桌面/移动。
10. 以证据更新 ADR，清理所有未经验证的断言。

## 关联文档

需求基线见 [01-PRD.md](01-PRD.md)，架构见 [02-Architecture.md](02-Architecture.md)，决策见 [03-ADR.md](03-ADR.md)，协议见 [04-Protocol.md](04-Protocol.md)，安全见 [05-Security.md](05-Security.md)，测试见 [06-Testing.md](06-Testing.md)。
