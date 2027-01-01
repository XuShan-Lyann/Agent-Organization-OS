# 发布前兼容性报告

> 2026-12-31 更新。本报告记录 Command Center 的接口、迁移与客户端边界。当前工作树的 SQLite 目标版本为 v44，运行记录按[版本与验证范围](08-Implementation-Status.md#3112-版本与验证范围)区分。历史验收只适用于对应提交。

## 1. 契约面与版本

| 契约面 | 版本标记 | 稳定性承诺 |
|---|---|---|
| HTTP REST（`/v1/...`） | 响应体 `protocol_version`/`version` 字段 | 字段只增不改；错误码词表稳定 |
| MCP | JSON-RPC 2.0，`initialize` 协商 `2025-06-18` | 工具名、入参 schema、错误码稳定；新增工具为 minor 变更 |
| A2A composite team | `a2a-draft/1.0`（agent card `protocol` 字段） | 草稿期：信封字段只增不改；标记为 draft 即可能变更 |
| WebSocket 事件流 | 连接时 `protocol_version` 协商，pre-upgrade 拒绝 | 游标语义（`after`/`through`/keyset）稳定 |
| SDK（TypeScript/Python） | `SDK_VERSION = 0.1.0`，semver | `sdk/README.md` 版本与弃用策略 |
| CLI Adapter（内部） | `cc-cli-v1`，锁定具体 CLI 版本 | 合成结构化输出夹具契约；不承诺实际第三方 CLI 全版本兼容 |

## 2. 已承诺的兼容性行为

- **幂等语义**。同一主体重试相同键和请求时，服务端重新鉴权并复用已有回执，不重复执行业务操作。同键异参会冲突。脱敏会清理历史回执中的受保护内容，客户端不能依赖字节级不变。
- **事件日志只追加**：已发布的事件序列号与内容不变；回放读取零副作用。
- **脱敏不可逆**：已脱敏消息在所有读取面（live、MCP、A2A、回放）保持
  墓碑形态，不会因升级复活。
- **状态机不变**：任务状态迁移表（ready/running/awaiting_review/…）与
  各角色权限在 minor 版本内不变。
- **数据库迁移**。目标版本由 [currentSchemaVersion](internal/commandcenter/schema.go) 定义。早期变更包括v24 CLI 及订阅配额、v25 单任务配额与重试豁免、v26 `cc_agent_runtime`、v27 `cc_dependency.condition`、v28 `reconcileBlockedTasksInTx` 在 `active`/`paused` 项目对历史 `blocked` 任务按 `platform:state-machine` 重求值与释放预算、v29 `cc_task.max_rounds` 单任务协作轮数上限、v30 `cc_role`/`cc_agent_role` 动态角色表、v31 `cc_subscription_admission` 并发订阅准入与结算账本、v32 `cc_shared_rate_quota` 跨副本共享速率窗口与 `cc_tenant_policy` 租户策略表。v33–v38 加入组织改进提案、规划矩阵、跨 Harness 交接和终止确认及其历史修复。近期迁移见 §4。
- **CLI 订阅和认证状态**：执行与健康状态增加 `auth_required`、`quota_exhausted`，客户端应将其与业务失败区分；恢复须经人工处理并显式健康探测。v25 新增单任务累计调用/耗时上限（`max_calls_per_task`/`max_duration_ms_per_task`）、`FailTask` 拒绝把 `quota_exhausted`/`rate_limit`/`auth_required` 记为业务失败，以及带真实配额证据校验的 `DeferTaskOnQuota`（每个 `attempt_no` 最多豁免一次重认领自增，冷却字段 `quota_deferred`/`deferred_until` 上限 24h，`ReassignTask` 可清除冷却）。用量允许估算；未承诺后台自动恢复、跨副本配额和实时 provider 余额。
- **跨运行时身份绑定、条件门与动态角色（schema v26–v30）**：v26 新增 `GET/POST /v1/workspaces/{workspace}/agents/{agent}/runtime` 与 `POST .../runtime/switch`，未绑定身份保持向后兼容，已绑定身份强校验 `active_adapter_id`。v27–v30 为建任务新增可选 `dependency_gates`（`on_completed`/`on_failed_terminal`/`on_cancelled`/`on_any_terminal`）与 `max_rounds`（1–100，默认 100），现已在 REST、Web 工作台、MCP `task.create`、A2A `POST /v1/a2a/tasks` 与 TypeScript/Python SDK 统一暴露（Web 并在取消干预时提示不可逆级联影响数量）。v30 新增工作区动态角色（`cc_role`/`cc_agent_role`）与可移植角色模板导出/原子导入（`GET /v1/workspaces/{workspace}/role-templates`、`POST .../role-templates/import`，契约 `openagent.role-templates/v1`），`Claim`、`ReassignTask`、`beginExecution` 与 `SubmitResult` 对已绑定角色强校验预算、工具白名单与 IO 契约，未绑定身份保持兼容。
- **独立验收器、三层事实、重试/转派与只读诊断面板**：`Task.verifier`、`Task.attempt_no`/`max_attempts`/`idempotent`/`assigned_claimant`/`failure_reason` 及 `Deliverables.verifications` 为增量字段；未配置验收器或使用默认 `max_attempts=1` 的旧任务行为不变。新增 `POST /v1/projects/{project}/tasks/{task}/fail`（mock 内部）、`/retry` 与 `/reassign`（human）及只读 `GET /v1/projects/{project}/tasks/{task}/facts`。另有增量 A/B/C/D 五个只读非权威 HTTP/`HostRoutes()` 端点（`GET .../capability-stats`、`GET .../tasks/{task}/recovery-evidence`、`POST .../recovery-evidence/compare`、`POST .../diagnostics/evidence`、`POST .../diagnostics/conflicts`），均返回 `side_effects: false` 与 `authority: "diagnostic_only_non_authoritative"`（其中 `recovery-evidence` 仅含客观引用），不触发写副作用。MCP 与 TypeScript/Python SDK/`ccctl` CLI 同步暴露只读 `task.facts`、`capability_stats.get`、`recovery_evidence.get` 以及阶段 7 只读治理/IDE 投影 `ide_workspace.get`、`team_matrix.get`、`policies.list`、`org_proposals.list`、`harness_handoffs.list`（客户端对 `side_effects: false`、非权威标记、凭证引用脱敏及防快照泄漏做 fail-closed 校验）。
- **MCP 与客户端范围**。具备全部作用域时 `tools/list` 返回 24 个工具，含 22 个只读工具。新增的 `objections.list`、`task_context.list` 和 `knowledge.list` 对应 `ccctl` 的三个只读查询。两个写工具仍为 `task.create`、`message.send`。异议可经 `message.send` 提交。Web 提供处置、任务注记与知识审批界面，桌面和移动端的聊天输入仍保留原七类消息。见 `TestMCPProtocolAndToolList` 和[协议 §4](04-Protocol.md#4-消息任务上下文与知识库)。
- **审计保留**：`cc_mcp_call` 热表保留 180 天，更早的行移入
  `cc_mcp_call_archive`；token 元数据在 365 天后、且不再被热审计引用时删除。
  归档保留 `token_hint`，现有 `/v1/workspaces/{workspace}/mcp-calls` 只读热表；
  冷存储搬迁使用只读导出 `GET /v1/workspaces/{workspace}/mcp-calls/archive`
  （或 `ccctl audit-archive-export`）与游标+条数+SHA-256 摘要校验确认的清理原语
  `POST /v1/workspaces/{workspace}/mcp-calls/archive/purge`（或 `ccctl audit-archive-purge`），
  平台不会自动删除归档行。
- **错误词表**：`validation/not_found/denied/conflict/busy/rate_limit/…`
  分类与 HTTP 映射稳定；SDK 按词表分类重试。
- **SDK 弃用通道**：`Deprecation`/`Sunset` 响应头经客户端回调上报；
  sunset 之前不移除。

## 3. 明确不承诺（发布说明须如实声明）

- **执行输出内容**：执行 stdout/stderr 是不可信进程文本，无格式契约；
  消费方不得依赖其结构。已知凭证形态会被确定性脱敏，但不保证任意秘密
  均被移除。
- **Attention / delivery 指针内容**：`actions` 数组与分诊排序是读模型，
  可能随状态机细化而调整；客户端应按 `actions` 渲染而非硬编码。
- **OTLP 文档内部结构**：导出保持 OTLP/HTTP 兼容嵌套，属性键集合只增；
  已定型字段（`cc.task.id` 等）不删除。
- **指标口径**：gauge 名与单位可能随成本模型细化调整；发布说明逐项列出。
- **远程 Connector 协议**：签名方案（HMAC + nonce + 时间戳）为 v1，标记
  为 connector cooperation 契约；跨实现兼容性在连接器注册时协商。
- **交付与部署边界**。Web/PWA 和[桌面宿主](cmd/cc-desktop/README.md)共用 API，移动端为共享 API 骨架。Linux 隔离测试与浏览器 CI 仅覆盖各自的测试环境。真实 CLI 登录恢复、多主机 SSH、真机无障碍、外部 Connector 与 OTLP 部署、正式发包均有[独立验收条件](docs/release-decisions-and-external-verification.md)。
- **诊断与授权边界**。只读诊断不能代替审批。跨 Harness 交接不自动移交会话或文件快照，知识条目不自动改写权限、预算或提示词。

## 4. 已知行为变化（相对上一发布点）

| SQLite 版本 | 升级或接入时需要注意的变化 |
|---|---|
| v39 | 归档项目释放未花费的预留。预算耗尽保留任务状态，客户端可按 Attention 提示组织 owner 追加预算 |
| v40 | 消息类型增加 `objection.raise`。区分决定产生的任务版本和异议处置版本 |
| v41 | 任务注记引用消息的 `sequence`。消息脱敏后，相关注记与晋升回执同步清理 |
| v42 | 工作区引入知识条目和发布快照。发布由人类审批 |
| v43 | 仅迁移数据，清理此前已撤销知识条目的历史命令回执，保留幂等指纹 |
| v44 | 条目及快照新增 `redacted_at`、`redacted_by`、`redaction_reason`。客户端需允许已脱敏的 `published` 条目返回空正文和空证据列表，详见[协议 §4.2](04-Protocol.md#42-知识条目与隐私脱敏) |

- **普通 `dependencies` 的终态级联取消语义（schema v27）**：普通 `dependencies` 现在等价于
  `on_completed` 条件门；当任一前置任务进入 `failed_terminal` 或 `cancelled` 时，依赖它的下游 `blocked` 任务会被平台自动转为不可逆的 `cancelled` 并释放预留预算（此前 v26 会继续停留在 `blocked`）。建任务时即不可满足的分支直接返回 `409 conflict`。
- `SecretResolver` 接口新增 `SecretScope` 参数；目录密钥库布局变为
  `<root>/<tenant>/<workspace>/<reference>.json`。宿主升级时需要迁移目录
  布局；未迁移时 SSH/HMAC 解析 fail closed（不降级为无界访问）。
- 本地适配器新增可选 `memory_limit_bytes` 与 `cpu_rate_percent` 声明：Windows 上经 Job Object
  每进程限额从首字节生效；不支持确定性附加的平台在注册时拒绝该声明，
  而非静默忽略。
- 适配器读接口新增只读字段 `local.resolved_root`（`EvalSymlinks` 后的真实路径，
  `omitempty`）；声明的 `local.root` 仍是词法前缀校验基准。无写权限的角色
  不再收到 `credential_ref` 与 `health_detail`；健康枚举包括 `healthy`、`unhealthy`、
  `unknown`、`auth_required`、`quota_exhausted`。依赖健康详情做只读运维的客户端需要按权限使用诊断接口。
- SSH 远端命令包装器由 `cd && exec` 变为 `setsid` 包装器并写入服务端生成的
  pidfile 与一次性 nonce 标记（重复执行同一执行 ID 返回 77）；完成或取消时
  两个标记一并删除。依赖旧包装器文本的远端脚本需同步。
- `GET /v1/projects/{project}/tasks/{task}/executions` 由裸数组改为
  `ExecutionPage` 信封：`{"executions":[...],"next_after":"<execution-id>",
  "truncated":true}`。`after` 仍接受上一条 execution id，`limit` 上限为 200；
  只读取裸数组的旧客户端需要改读 `executions`，并把 `next_after` 作为下一页游标。
- Web 工作台在轮换成功后立即把旧 token 显示为已撤销并写入宽限期，随后用服务端
  时钟重读；依赖“刷新后才变化”的截图或测试需要同步。
- 审计导出默认只覆盖最近 180 天的热数据；更早记录位于 `cc_mcp_call_archive`，
  需要通过数据库/运维导出读取，HTTP 审计接口不返回归档行。依赖“审计列表永远
  包含全部历史”的客户端需要同步。
- 超过 365 天的已撤销/过期 token 元数据会在热审计不再引用后删除；其归档审计
  行保留 token hint，但不再能 join 回完整 token 记录。

## 5. 兼容性验证方式

- Go：`go test ./internal/commandcenter/ ./routers/ -tags skipCi -count=1 -p 1`（含迁移、幂等回执、脱敏、回放及 A2A/MCP 契约测试）及 `go test ./sdk/adapter -tags skipCi -count=1`（含独立消费模块离线构建）。
- SDK：`sdk/typescript`（`npm test`、`npm run typecheck`、`npm run test:package`）、`sdk/python`
  （`python -m unittest discover -s sdk/python/tests` 与 `python sdk/python/tests/package_test.py -v`）。
- 跨语言实测：`sdk/*/tests/live.mjs|live.py` 八场景一致性（对真实 Beego
  宿主），人工触发。
- CI 覆盖 Build、SDK 一致性、浏览器、Linux 隔离和依赖审计，见[工作流及发布条件](docs/release-decisions-and-external-verification.md)。近期本地命令见[测试指南 §3.103](docs/testing.md#3103-工作树定向复验)。
