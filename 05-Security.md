# 安全架构、权限模型与威胁分析

> 状态：安全基线与已实现控制说明。依赖/许可证扫描已完成（`docs/dependency-vulnerability-report.md`）；未进行渗透测试与真实目标 SSH 联调，不能声称安全验收已完成。逐条实现状态见 [08-Implementation-Status.md](08-Implementation-Status.md)。

## 1. 安全目标

保护组织、工作区、代码、凭证、上下文、成果和执行节点；确保 Agent 不能自行扩大权限，外部调用不能绕过治理，日志能支持事后归因，且撤销和人工接管可生效。

## 2. 零信任模型

每次命令都重新验证：主体身份、租户、角色、任务上下文、资源、动作、环境、策略版本、预算和风险等级。Harness、Connector、Agent 输出、Webhook payload 和自然语言消息均视为不可信。

## 3. 身份与权限

### 3.1 主体

人类用户、AgentIdentity、HarnessRuntime、Adapter、外部应用和系统服务分别建模。运行时不能继承创建者的全部权限；角色绑定也不能自动授予工具权限。

### 3.2 权限检查

建议采用 RBAC 基线 + 条件策略：`subject -> role -> capability -> action(resource)`，附加 workspace、sensitivity、budget、time、approval 和 network 条件。拒绝默认优先，审批要求带 reason、approver、expires_at 和审计。

### 3.3 最小权限矩阵

| 操作 | Agent | Adapter | 人类 | 系统 |
|---|---:|---:|---:|---:|
| 读取任务上下文 | 条件允许 | 条件允许 | 允许 | 允许 |
| 修改策略 | 禁止 | 禁止 | 审批 | 受限 |
| 认领任务 | 提议 | 执行 | 允许 | 允许 |
| 完成任务 | 提交证据 | 返回结果 | 审批/验收 | 验证 |
| 读取凭证明文 | 禁止 | 尽量禁止 | 受控 | 受控 |
| 发起 SSH | 受策略约束 | 受策略约束 | 受策略约束 | 受策略约束 |

## 4. 凭证与 SSH

凭证只在 Secret Store 保存，平台记录引用、用途、范围、创建者、过期时间和撤销状态。宿主可通过 `commandCenterSecretsDir` 挂载受限目录存储：目录按 `<租户>/<工作区>/<引用>.json` 分层，每个引用对应一个 64 KiB 以内、仅含固定字段的 JSON 文档；解析时绑定 `SecretScope`（租户、工作区、主体三者均须有效），跨作用域引用一律拒绝，并经符号链接解析、普通文件与大小双重校验。引用禁止路径分隔符与 `..`；每次拨号都重新读取，因此轮换或删除无需重启即可生效。未配置该目录时凭证解析器为空，SSH 与 HMAC 相关能力保持 fail closed。SSH 具体要求：固定 host key 或受信任注册流程；独立低权限账户；短期证书/密钥；禁止把私钥写入日志或 Agent 上下文；远端工作目录隔离；命令经包装器和策略检查；连接、命令摘要、退出结果和清理均审计。

### 4.1 CLI 登录态隔离（进程级隔离与 denylist 已实现；OS 用户/容器强隔离待环境验证）

CLI 的登录态是凭证，不因位于本机文件而成为普通工作区文件。每个 CLI Adapter 必须在独立运行时 home（`LocalAdapterConfig.RuntimeHome` 或自动分配的临时隔离目录；生产部署进一步要求独立 OS 用户或容器）中执行；宿主用户的 `~/.codex/auth.json`、其他 CLI auth 文件和系统凭证库不得挂入 Agent 沙箱。工作区与参数 denylist 必须显式排除运行时 home、凭证目录、密钥目录、Secret Store、浏览器 profile 和系统凭证路径；正式部署必须通过操作系统权限约束 Agent 的实际访问范围，任务工作区与运行时认证材料需隔离。平台只向 Adapter 传递 credential reference，禁止把登录文件内容放进 Agent 上下文、日志或测试快照。

登录失效时 Adapter 进入 `auth_required`，发出脱敏告警并暂停新的敏感操作；用户必须在自己的终端完成重新登录并触发健康探测。平台不自动执行登录、填写密码/验证码、提取 token 或复制宿主登录态。

当前进程级 home/environment 分离及路径约束并非操作系统访问控制；不能据此证明同一 OS 用户权限下的子进程无法接触宿主文件或系统凭证库。独立低权限 OS 用户/容器、文件系统访问控制和真实登录隔离仍是发布门禁。

## 5. 工作区和执行隔离

工作区按租户/项目/任务隔离，路径规范化后再检查 allowlist，禁止路径穿越和符号链接逃逸。Local Runner 优先容器/沙箱；网络默认拒绝，按任务能力开通；文件、进程、CPU、内存、时间和并发有配额。Adapter 声明的 `max_concurrency`（1–8）在本进程内按适配器计数准入，超限启动在执行记录写入前以 `ErrBusy` 拒绝；幂等回执重放不占用并发额度。该机制是准入控制，不是排队等待。

执行输出属于不可信进程文本。平台在结果落入执行记录、审计时间线与 API 响应之前统一应用确定性脱敏规则，覆盖 `ccpat_`/`ccwhk_` 凭证、Authorization/Bearer 头、私钥块以及 `password`/`secret`/`token`/`api_key` 形式的键值；命中处以 `[REDACTED:类别]` 标记替代，原始值不落库、不返回。这是已知凭证形态的尽量检测，不证明任意秘密均不存在；所有消费方仍须将输出按不可信内容处理。脱敏规则固定且不可由调用方配置。

### 5.1 额度、并发与健康状态（schema v24–v26 已实现契约、配额与运行时白名单控制）

v24–v26 验证快照仍是单进程、workspace 内声明的订阅共享配额、Agent 运行时白名单与人工健康恢复；不验证实际 provider 账号归属，也不提供后台自动恢复调度或跨副本分布式配额。必须遵守真实 provider 限流和服务条款，不得利用账号轮换绕过。schema v25 已在源码与测试级补齐单任务累计调用/耗时上限（`max_calls_per_task`、`max_duration_ms_per_task`）、带真实配额失败证据校验的每 `attempt_no` 单次重试豁免（`DeferTaskOnQuota` / `quota_deferred` / `deferred_until`）、`FailTask` 拒绝把配额/认证错误记为业务失败，以及验收器 `AdapterCheck` 同期扣减订阅配额（见 [08-Implementation-Status.md](08-Implementation-Status.md) §3.13–3.14）。

订阅额度耗尽不是任务失败：Adapter 返回协议层 `rate_limit` 或 `quota_exhausted`，不消耗任务重试次数、不制造虚假的失败成果，并写入 `health_retry_after` 预计恢复时间（若 provider 提供）。当前支持显式的额度退回及人工处理；`ReassignTask` 为人工转派已注册活跃 claimant，`SwitchAgentRuntime`（schema v26）为人工受控切换允许列表内的 `active_adapter_id`（运行中或人工接管期间禁止切换），均不得由 Agent 绕过 Policy Engine 自行切换账号或运行时。`cc_subscription_quota` 将 `max_concurrency`（1–8）以及日/单任务调用次数、任务消息轮次、执行耗时和每日任务上限绑定到 `subscription_id`，防止多个 Agent 共用一个账号并发绕过。

## 6. 威胁模型

| 威胁 | 例子 | 控制 |
|---|---|---|
| Prompt injection | 成果文件要求越权读取密钥 | 内容与策略分离、工具参数校验、审批 |
| 恶意 Adapter | 伪造完成或外传数据 | 签名/注册、沙箱、能力声明、审计 |
| 身份冒用 | 重放 task.claim | 短期 token、nonce、幂等键、trace |
| 越权 | Agent 修改策略或读他人工作区 | Policy Engine、默认拒绝、对象级授权 |
| 凭证泄露 | SSH key 进入日志 | Secret Store、脱敏、短期化、扫描 |
| 供应链 | Fork 依赖被污染 | lockfile、SBOM、签名、依赖扫描 |
| 资源耗尽 | 无限协作循环/预算消耗 | DAG 检查、步数/时间/费用上限、熔断 |
| 事件篡改 | 删除失败证据 | 追加式审计、访问隔离、hash/保留策略 |
| 人机冲突 | 接管时自动 Agent 仍写入 | session control lease、单写者约束 |

## 7. 数据保护

敏感度分级为 public/internal/confidential/restricted；每级定义日志、导出、回放、缓存和模型上下文规则。API Key、SSH 凭证、私有文件和原始上下文默认 restricted。导出、Webhook、Benchmark 数据使用脱敏和最小字段。

### 7.1 组织隐私与备份策略

本节声明平台当前已实现的隐私能力，以及组织在备份侧必须自行承担的策略；两者共同构成消息数据的完整生命周期管理。

**已实现的平台能力：**

- **消息保留策略**：项目级 `retention_days`，仅 workspace 所有者可设置，版本冲突显式拒绝，变更追加 `message.retention_changed` 事件；到期候选由人工审查流程处理，平台不自动删除。
- **人工脱敏**：项目所有者可对单条消息执行脱敏，原因码限定为 `privacy`、`confidential`、`inappropriate`、`retention`。脱敏以墓碑记录保留原有 sequence、ID、actor、trace 与时间，移除 `text`/`payload` 并写入 `message.redacted` 事件；同一原因幂等，更换原因显式冲突。无删除、恢复、批量脱敏或审计擦除端点。
- **统一脱敏读取面**：live 转录、MCP 读、A2A 读与回放共用同一脱敏 join，回放不能复活已脱敏内容。
- **任务注记与异议**。源消息脱敏会清理关联任务注记及晋升回执。异议脱敏时清理处置回执，保留可审计的决策事实。见 `TestTaskChatIsolationAndContextNotePromotion` 和 `TestObjectionRedactionScrubsDispositionReceipt`。
- **知识条目**。业务撤销与独立隐私脱敏都清空条目、历史快照和对应命令回执中的标题、正文与证据引用。独立脱敏仅限组织 owner，在暂停、归档、取消的工作区仍可执行。它保留业务状态和原审批理由，客户端须检查 `redacted_at`。权限和状态差异见[协议 §4.2](04-Protocol.md#42-知识条目与隐私脱敏)，事务范围见 `TestKnowledgePrivacyRedactionScopeAndAtomicity`。
- **投递隐私**：跨设备投递只发送 attention 指针（任务 ID、标题、状态、路径），不嵌入消息正文或执行输出；设备注册仅存平台属性，不持久化任何设备端密钥。
- **可审计**：MCP/A2A 调用写入 `cc_mcp_call`，支持 owner-only 过滤导出；脱敏与保留变更均有事件记录。

**组织备份策略（平台边界之外，须由组织落实）：**

- 逻辑脱敏与保留策略不擦除既有备份、旧客户端副本或物理数据库页。组织必须为备份声明与消息保留策略一致的备份生命周期：备份加密、保留期限与到期销毁。
- 从旧备份恢复后，脱敏与保留状态以备份时点为准；恢复后应执行一次人工保留审查，把超出当前保留策略的内容按脱敏流程处理，而不是依赖平台自动补齐。
- 备份本身属于 restricted 分级：与生产库相同的访问控制、最小化导出与审计。
- 平台不提供、也不应被期望提供防抵赖或外部副本清理能力。

## 8. 安全事件响应

事件至少记录发现时间、主体、资源、策略版本、影响范围、证据引用和处置人。支持立即撤销 token、停用 Adapter、暂停团队、冻结成果和导出审计。安全漏洞报告入口、SLA、披露流程和第三方通知策略在开源仓库 `SECURITY.md` 中补齐。

## 9. 发布前安全门禁

依赖/SBOM、静态扫描、Secret scan、认证授权测试、CLI 凭证目录隔离（契约测试已落地）、工作区 denylist（已落地）、SSH 集成测试、路径逃逸、注入、重放、并发越权、额度耗尽恢复（契约测试已落地）、人工重新登录（契约测试已落地）和日志脱敏演练全部通过后，才可标记安全基线完成；独立 OS 用户/容器实测、真实目标主机 SSH / 生产登录恢复、独立浏览器渲染门禁以及全局审查待办（见 `CODE_REVIEW_Command_Center_2026-12-02-global.md`）仍属于发布前环境与收口验证项。
