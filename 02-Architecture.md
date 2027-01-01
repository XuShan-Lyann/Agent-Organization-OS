# 系统架构与技术设计

> 状态：目标技术方案。上游基线、许可证与依赖已完成核验（ADR-032、`docs/dependency-license-matrix.md`），模块映射见 `internal/commandcenter/README.md`。本文描述设计意图，不代表代码现状；逐条实现状态见 [08-Implementation-Status.md](08-Implementation-Status.md)。

## 1. 架构原则

1. 控制平面与执行平面分离。
2. Agent 身份、Harness、角色、会话和执行节点解耦。
3. 事件驱动、异步优先；同步接口只承担命令确认，不等待长任务。
4. 平台治理逻辑确定性执行，Agent 推理允许不确定。
5. 自然语言是协作载体，结构化协议是治理边界。
6. API-first、自托管优先、完全开源；许可证仍需依赖审查。

## 2. 逻辑分层

```text
Web / Desktop / Mobile / CLI / SDK / External App
                       |
              API Gateway + AuthN
                       |
     Command Center / Query API / Approval API
                       |
  Orchestrator -- Policy Engine -- Budget/Quota
       |                 |               |
 Task Graph         Event/Outbox     Audit/Trace
       |
 Runtime Broker -- Adapter Registry -- Health Monitor
       |
 Local Runner | SSH Connector | Remote Connector
       |
 Harness / Agent process / workspace / artifact store
```

## 3. 核心组件

### 3.1 API Gateway

负责身份验证、请求限流、幂等键、版本协商、租户上下文和审计入口。不得把 Gateway 当作权限最终裁决；所有敏感命令必须在策略引擎再次检查。

### 3.2 Command Center

提供团队、项目、任务图、会话、时间线、审批、日志和成本视图。采用模块化工作台：模块通过稳定查询/命令 API 访问数据，而不是直接读写执行器内部状态。

### 3.3 Orchestrator

将目标转换为任务图，管理状态机、租约、重试、转派、依赖门和人工接管。建议首版以关系型数据库为事实状态源，使用事务 Outbox 发布事件；不要一开始把所有状态做成完整 Event Sourcing。

### 3.4 Policy Engine

输入主体、角色、任务、资源、动作、环境和预算，输出 allow/deny/approval/limit。策略决策必须可解释并带 policy_version；策略更新不能追溯性改变已完成审计记录。

### 3.5 Runtime Broker 与 Adapter Registry

Broker 将平台任务映射到 Harness Adapter。Adapter 负责连接、启动、发送输入、读取输出、取消、心跳和清理，不负责替代平台的任务状态机或授权逻辑。注册信息至少包括：adapter_id、版本、能力、连接类型、认证引用、工作区策略、健康检查、取消语义和日志字段。

#### 3.5.1 CLI Adapter 的凭证、额度与版本边界（已确认设计）

- CLI 登录态必须运行在独立的 OS 用户或容器中，使用该运行时自己的 home；不得把宿主用户的 home、CLI 凭证目录（例如 `~/.codex/auth.json` 或系统凭证库映射）整体挂载到 Agent 沙箱。
- 工作区 allowlist 必须显式排除凭证目录、运行时 home、系统凭证库路径和其他不属于任务输入的身份材料。Adapter 只能收到凭证引用或受限 Secret Store 访问能力，不能通过普通 shell 读取宿主登录态。
- Adapter 健康状态至少区分 `healthy`、`unhealthy`、`auth_required`、`quota_exhausted`；额度耗尽记录 `observed_at`、可选 `retry_after`/预计恢复时间和脱敏的 provider error class。调度器不得把 `quota_exhausted` 当作任务业务失败，应按策略延后、转移到其他 Adapter 或请求人工处理。
- 订阅型 CLI 的预算使用调用次数、协作轮数、执行耗时和每日任务数等可观察单位；若 CLI 提供用量字段则记录脱敏后的结构化 usage，否则按调用次数与耗时估算，并明确标记 `estimated`。`max_concurrency` 必须能绑定到具体订阅/账号，防止同一登录态被并行击穿。
- `auth_required` 只能触发人工通知和终端重新登录；平台不得自动输入密码、验证码、授权码或调用未声明的登录流程。
- 每个 CLI Adapter 锁定支持的版本范围和输出协议版本，保存脱敏输出样例夹具；升级 CLI 前必须通过 Adapter 契约测试，参数、认证失败、额度错误、版本漂移和输出解析变化均应 fail closed。

已验证快照（schema v24–v26）：v24 已有进程环境与工作区路径约束、健康诊断、共享订阅用量记录及版本契约；v25 补齐单任务累计调用/耗时上限及带配额证据的单次重试豁免；v26 落地 `cc_agent_runtime` 跨运行时绑定与执行白名单强校验；详见 [08-Implementation-Status.md](08-Implementation-Status.md) §3.12–3.14、§3.17。独立 OS 用户/容器及真实外部 CLI 凭证隔离尚无部署验收，不应以改变 home 环境变量代替 OS 权限隔离。

### 3.6 Event、Trace、Audit

业务事件采用追加式结构；trace_id 串起跨组件执行链，causation_id 表示因果关系，audit 记录授权/审批/敏感操作。日志内容按敏感级别分层保存，运行时原始日志与平台事件分开。

### 3.7 Artifact 与验证器

成果进入不可变版本存储，元数据包含 hash、来源任务、生成 Harness、验证结果和父版本。验证器可执行测试、静态规则、人工审批或组合门；成果变更会使依赖它的审查进入 stale。

### 3.8 Subscription Budget 与额度恢复（已确认设计）

预算不是只按金额表达。平台同时维护任务调用次数、协作轮数、执行耗时、每日任务总量和 Adapter/订阅并发上限；额度错误归入协议层 `rate_limit`/`quota_exhausted` 类，不消耗任务重试次数。只有真正的任务执行失败才进入 `failed_retryable` 或 `failed_terminal`。额度恢复、切换 Adapter 和人工介入都必须通过平台调度策略，不能由 Agent 自行决定。

v25 验证快照与设计的差异：workspace 内共享订阅并发、UTC 每日调用/耗时/任务量、任务消息轮次、单任务累计调用/耗时配额（`max_calls_per_task`、`max_duration_ms_per_task`）及基于真实配额证据的每 `attempt_no` 单次重试豁免（`quota_deferred`/`deferred_until`）均已在源码与测试级落地（详见 [08-Implementation-Status.md](08-Implementation-Status.md) §3.13–3.14、`docs/testing.md` §3.14）；用量在准入/结束时按本地实测与上报口径结算，仍不是 provider 实际余额或精确实时硬上限。后台自动恢复定时调度、跨副本分布式配额以及真实环境兼容性仍待补齐。不得通过换账号规避服务商额度限制。

### 3.9 组织治理与模块复用

契约校验、恢复证据、文件范围与版本诊断、能力统计使用现有任务、成果、验收和审查记录。只读接口返回 `side_effects: false`，诊断结果没有审批权限。动态依赖、跨 Harness 交接和组织改进提案另走受控命令，复用 `Store` 的授权、版本、幂等与事务边界。

[ADR-0038](docs/adr/0038-budget-objection-context-knowledge-governance.md) 将任务预算、异议和知识管理接入同一控制平面。预算耗尽由用量和预留情况推导。异议绑定既有决定，处置结果单独记录。任务注记只接受人工选定的消息，知识草稿经人工审批才产生发布快照，两者都不会自动注入执行器。业务撤销与隐私脱敏如何同步处理条目、快照和历史回执，见[协议 §4.2](04-Protocol.md#42-知识条目与隐私脱敏)。

外部候选优先审查 Oh My Multica 的纯契约/证据校验和 Orca 的 Git 只读解析；Agensh 作为实验方法参考，Multica 作为产品参考（根许可证带附加条件），CodexHost 作为 Harness 能力边界和会话交接方案参考（LGPL-3.0）。不引入整套竞品运行时或框架，也不把 CodexHost 已文档化的上下文交接当作新创新。各模块源码、复用级别和局限见 [创新与模块复用调研](docs/innovation-reuse-study.md)；超出已确认设计的新增行为仍按 AGENTS §5、§8 先确认。

## 4. 数据模型（拟定）

核心实体：Organization、Workspace、Project、AgentIdentity、HarnessRuntime、Role、Team、Session、Task、TaskDependency、ClaimLease、Artifact、ArtifactReview、Policy、Budget、Event、Trace、AuditEntry、Approval、ConnectorCredential。

关键约束：

- Task(project_id, task_key) 唯一；状态转移带 optimistic_version。
- ClaimLease(task_id) 同时只有一个有效租约；重试使用 idempotency_key。
- TaskDependency 必须保持 DAG；写入前做环检测。
- Artifact 版本不可变；review 绑定 artifact_version_hash。
- Credential 仅保存引用和元数据；密文进入外部 Secret Store 或受限加密存储。

## 5. 任务状态机

`draft -> ready -> claimed -> running -> awaiting_review -> completed`。异常分支：`blocked`、`rejected`、`failed_retryable`、`failed_terminal`、`cancel_requested`、`cancelled`、`handoff`。所有状态由平台命令推进；Harness 只能发送 observation、proposal、result 和 evidence。

## 6. 运行时路径

- **Local**：受限子进程/容器，在工作区允许列表内执行。
- **SSH**：短期凭证或 Agent 转发、严格 host key、最小远端目录、命令白名单/沙箱、会话审计和可中断通道。SSH 是确认决策中的关键能力，但连接细节仍待源码与目标环境验证。
- **Remote Connector**：通过 TLS、短期令牌和协议版本连接外部服务；平台不假定远端可信。

## 7. 一致性与恢复

命令写入业务状态和 Outbox 必须同事务；消费者以 event_id 幂等。长任务用租约续期，心跳丢失后进入 suspect，超时后由策略决定重试、转派或人工介入。恢复不得自动重放不可重试副作用；副作用命令需 operation_id 和补偿策略。

## 8. 三端设计

Web 是功能完整控制面；桌面提供本地运行时、通知和工作区集成；移动端聚焦审批、告警、状态和人工接管。三端不各自实现编排逻辑，统一使用版本化 API、WebSocket/推送和相同权限模型。第 25 问确认三端范围，但具体框架尚待选型。

## 9. OpenAgents Fork 接入清单（待源码验证）

1. 确认上游 commit、许可证、依赖和可分叉模块。
2. 找出已有 Agent、工具、会话、消息和运行时抽象。
3. 记录可复用 API 与需要隔离的内部实现。
4. 验证是否能插入 SSH/远程 Connector、事件总线和审计钩子。
5. 建立适配层，避免产品域模型直接依赖上游内部类。
6. 运行许可证扫描、依赖漏洞扫描和最小启动验证。

## 10. 关联

产品需求见 [01-PRD.md](01-PRD.md)；协议边界见 [04-Protocol.md](04-Protocol.md)；安全控制见 [05-Security.md](05-Security.md)；实施顺序见 [07-Roadmap.md](07-Roadmap.md)。
