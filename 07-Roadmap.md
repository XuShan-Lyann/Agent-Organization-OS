# 开发路线与实施任务

> 本文列出阶段目标与退出条件。阶段 0–7 的实现及验证记录见[项目进度](ROADMAP.md)和[实现状态](08-Implementation-Status.md#3112-版本与验证范围)。实际部署、真机和发包范围以[外部验收手册](docs/release-decisions-and-external-verification.md)为准。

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

当前进度见[外部验收手册 §1](docs/release-decisions-and-external-verification.md)。仓库已有 OS 用户、容器与 OpenSSH 隔离测试。真实厂商 CLI 登录、锁定版本兼容性和生产多主机 SSH 仍待目标环境验收。

## 阶段 3：Command Center 与协作体验（P0/P1）

交付：Web 模块化工作台、任务图、时间线、审批、人工接管、成果版本和验证器；WebSocket 实时更新；结构化消息与自然语言会话并行。

退出条件：用户能定位失败因果链；接管单写者约束成立；成果变更会触发复审。

## 阶段 4：API-first 与复合 Agent（P1）

交付：MCP、CLI、Webhook、SDK、A2A 适配草案；团队作为复合 Agent；外部调用的身份、预算和审计。

退出条件：GitHub Issue/CI 之类的外部事件可通过受控入口创建任务并接收结果；契约版本和重试语义稳定；每个 CLI Adapter 的锁定版本、认证失败、额度错误和输出夹具契约测试通过。

## 阶段 5：三端与可观测性（P1）

交付：桌面本地/SSH 集成、移动审批/告警/接管、跨端通知；状态与会话回放；OpenTelemetry 导出；成本和资源指标。

退出条件：Web、桌面、移动共享权限和 API；移动端不实现独立编排；回放零副作用；发布前兼容性报告完成。

交付范围按 [ADR-0036](docs/adr/0036-web-pwa-delivery-scope.md) 与 [ADR-0037](docs/adr/0037-desktop-client-architecture.md) 确定。Web/PWA 为主管理工作台，原生桌面宿主已落地，移动端保留共享 API 骨架。桌面签名、公证、系统凭据库实机联调和屏幕阅读器验收仍开放。

## 阶段 6：Benchmark 与开源生态（P1/P2）

交付：可复现 Benchmark、基线报告、Adapter SDK、团队模板、技能注册表、贡献指南、SECURITY、ROADMAP、CHANGELOG、LICENSE、NOTICE、`docs/adr/`。

退出条件：至少三类基线比较；结果和环境可复现；开源边界与第三方许可证审查完成。

## 阶段 7：Agent Organization OS（长期 P2）

方向：动态组织编排、跨用户协作、复合 Agent 服务、插件 API/扩展生态、可选云托管与企业支持。任何商业化不得削弱核心协议、自托管和安全治理的开放性。

### 当前实现与发布条件（2026-12-31）

| 范围 | 已有实现 | 验证入口 |
|---|---|---|
| 只读诊断与合成实验 | A 契约与证据映射、B 恢复证据、C 文件范围与版本冲突、D 能力统计与合成对照。五个只读端点均已接入 Web | [协议 §9](04-Protocol.md#9-兼容性与契约测试)，实现状态 §3.30–§3.45 |
| 阶段 7 治理 | 可调整任务依赖、组织提案需所有者审批、跨 Harness 交接只携带客观证据引用。团队矩阵只供规划，IDE 工作区只读 | [实现状态](08-Implementation-Status.md) FR-005、FR-025 及 §3.96–§3.97 |
| ADR-0038 | v39–v42 引入预算耗尽处理、结构化异议、人工晋升任务注记与知识库。v43 补清已撤销条目的历史回执，v44 支持独立隐私脱敏 | [决策记录](docs/adr/0038-budget-objection-context-knowledge-governance.md)，[本地复验](docs/testing.md#3103-工作树定向复验) |

每个发布候选需核对同一 SHA 的 Build、SDK、浏览器、Linux 隔离、依赖审计以及三份原始 ZIP。历史候选和本地工作树的证据见[实现状态 §3.112](08-Implementation-Status.md#3112-版本与验证范围)。外部 Connector、OTLP、真实模型评测与正式发包仍待独立验收。

[创新与模块复用调研](docs/innovation-reuse-study.md)中其余新契约、交接或学习写入仍需先确认。不得把 Multica 附加许可源码或 CodexHost LGPL-3.0 源码引入 Apache-2.0 模块。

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

## 首批实施 Backlog（历史计划）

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
