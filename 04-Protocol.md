# 通信协议、任务协议与 Harness 适配规范

> 本文是可实施的协议草案，字段可在源码审查和版本评审后冻结。已落地的契约（当前 schema v30）与未实现边界见 [08-Implementation-Status.md](08-Implementation-Status.md)；[创新与模块复用调研](docs/innovation-reuse-study.md) 中提出的协作契约、恢复证据与冲突诊断尚属拟定研究，不代表已冻结协议，下文不将草案等同于发布兼容性承诺。

## 1. 协议分层

| 层 | 载体 | 用途 | 优先级 |
|---|---|---|---|
| 管理面 | REST/CLI/SDK | 资源、团队、任务、成果 | P0 |
| 实时面 | WebSocket/SSE | 事件、状态、审批 | P0 |
| Agent 工具面 | MCP | 向外部 Agent 暴露受治理工具 | P0 |
| 触发面 | Webhook | 外部事件进入平台 | P1 |
| 跨平台面 | A2A | 服务发现与跨平台任务交互 | P1 |
| 扩展面 | Plugin API | 第三方扩展 | P2 |

统一要求：版本化、幂等、可追踪、可审计、显式错误、能力协商和向后兼容策略。

## 2. 信封格式

```json
{
  "protocol": "harness-collab",
  "version": "1.0",
  "message_id": "msg_01",
  "message_type": "task.claim",
  "trace_id": "trace_01",
  "causation_id": "evt_00",
  "tenant_id": "org_01",
  "workspace_id": "ws_01",
  "actor": {"type": "agent", "id": "agent_01"},
  "sent_at": "2026-11-30T00:00:00Z",
  "idempotency_key": "claim-task-01-v3",
  "payload": {}
}
```

服务端必须验证版本、租户、主体、时间窗口、幂等键和 payload schema；未知字段默认忽略但不得改变安全语义。

## 3. 任务协议

### 3.1 创建与条件门

`task.create` 至少包含 title、objective、inputs、acceptance、dependencies、required_capabilities、budget、deadline、workspace_ref 和 sensitivity。平台返回 task_id、版本、状态和 trace_id。

当前 schema v27–v30 在 REST、Go `Client.CreateCompositeTask`、Web 工作台、MCP `task.create`、A2A `POST /v1/a2a/tasks` 与 TypeScript/Python SDK 均支持可选 `dependency_gates`（`on_completed`、`on_failed_terminal`、`on_cancelled`、`on_any_terminal`）与单任务协作轮数上限 `max_rounds`（默认/上限 100）；普通 `dependencies` 映射为 `on_completed`。前置任务进入终态（`completed`/`failed_terminal`/`cancelled`）时，平台在同一事务内由 `platform:state-machine` 求值：全部满足则解锁 `ready`，任一永久不可满足则级联将下游 `blocked` 任务不可逆地置为 `cancelled`（记录带前置任务 ID、终态与未满足条件的 `failure_reason`）并释放预留预算；建任务时即不可满足的分支返回 `conflict`。schema v28 在升级时自动对活跃/暂停项目及活跃/暂停工作区下的历史 `blocked` 任务执行一次幂等对账迁移（`reconcileBlockedTasksInTx`，跳过 `cancelled`/`archived` 项目），迁移级联取消标注 `migration reconciliation:` 前缀。Web 工作台在请求/强制取消时按当前任务图统计并提示受影响的不可逆级联取消任务数（见 `08-Implementation-Status.md` §3.22 / §3.29 与 `CODE_REVIEW_Command_Center_2026-12-02-global.md` M1/m2/m5）。

### 3.2 认领

`task.claim` 由 Adapter/Agent 提议，平台以租约原子确认。返回 lease_id、expires_at、task_version。重复请求必须返回同一业务结果或明确冲突，不得重复触发执行。

### 3.3 进度、结果与验收

`task.progress` 只写事实观察和预计状态；`task.result` 必须带 artifact_refs、evidence_refs、exit_reason、runtime_usage 和 claims。`task.complete` 不是 Agent 可直接调用的状态跳转，必须由验收器和平台状态机确认。若任务在创建时声明 `verifier` 规格，人类审查通过（`review`）前必须存在绑定当前 `(artifact_version, artifact_hash)` 的 `verify` 通过记录，否则返回 `verification_failed`（schema v22）。

### 3.4 取消、接管与跨运行时切换

`task.cancel.requested` 进入可控终止；Adapter 返回 cancellation_ack 或 cancellation_unknown。人工接管先取得 session_control_lease，再阻止自动控制写入；交还时必须重新授权和记录原因。schema v26 支持同一 Agent 身份的受控运行时绑定与切换（`/workspaces/{workspace}/agents/{agent}/runtime` 与 `/runtime/switch`），运行中或人工接管期间禁止切换。

### 3.5 订阅额度与人工恢复

已确认语义：额度不足属于资源暂不可用，不应作为任务业务失败；登录失效由人处理，禁止自动登录。schema v24 已区分 `quota_exhausted`、`auth_required` 执行与健康状态，保存可选恢复时间，并在显式健康探测确认恢复前拒绝新执行；schema v25 进一步在源码与测试级落地单任务累计调用/耗时上限（`max_calls_per_task`、`max_duration_ms_per_task`）、`FailTask` 拒绝把额度/认证错误记为业务失败，以及带真实配额失败证据校验的 `DeferTaskOnQuota`（每个 `attempt_no` 最多豁免一次重认领自增，冷却期 `deferred_until` 上限 24 小时，`ReassignTask` 可清除冷却）。后台自动恢复调度、跨副本分布式配额与真实 CLI 兼容性仍未验收；协议演进不得改变九条不变量。

### 3.6 动态角色模型与协作轮数边界（schema v29–v30）

schema v29 引入任务级协作消息轮数硬上限 `max_rounds`（创建默认 `100`，合法范围 `1–100`）；`agent` / `mock` 发送针对具体任务的协作消息时按 `round` 计费校验，超限拒绝写入以防无限协作循环。

schema v30 新增工作区动态角色（`cc_role`：目标、`allowed_tools`、`max_cost_cents`、`max_tokens`、`required_input_terms`、`required_output_terms`、`active`）与版本化绑定（`cc_agent_role`：按 `(role_id, role_version)` 绑定到活跃 Agent 身份）。角色约束由平台在事务内强制检查：`Claim`、`Start`、`ReassignTask`、`beginExecution`、`SubmitResult` 与任务级 `SendMessage` 均校验角色存在、处于启用态（`active=true`）、预算上限、工具白名单（含 POSIX/Windows 路径基名兼容）及输入/输出契约条款；Agent 运行中或处于人工接管期禁止绑定或解绑角色；停用角色（`UpdateRole(active=false)`）会同事务终态取消所有已绑定该角色的 Agent 名下 `running` 执行并在提交后触发 signal 终止在途进程。Web 工作台、`HostRoutes()` 与 REST 均已暴露角色管理、绑定与 `max_rounds` 配置入口。

## 4. Agent 消息类型

`message.send` 支持自然语言；`request.help`、`request.tool`、`proposal.replan`、`observation`、`evidence.submit`、`approval.request`、`objection.raise` 支持结构化协作。自然语言内容视为不可信输入，不能直接改变权限、预算、任务状态或系统提示。

## 5. Harness Adapter 接口

拟定最小接口：

```text
register(capabilities, version, auth_ref, workspace_policy)
health_check() -> Health
start(context, task) -> ExecutionHandle
send(handle, input_message) -> Ack
stream(handle) -> EventStream
cancel(handle, reason) -> CancellationResult
collect(handle) -> RuntimeResult
cleanup(handle) -> CleanupResult
```

Adapter 必须声明：是否支持流式输出、取消是否强制、是否可恢复、最大并发、文件/网络能力、日志脱敏方式、退出码语义和版本兼容范围。Adapter 不得拥有平台管理员权限。

## 6. 连接器规范

- Local：工作区路径必须经过解析和允许列表检查。
- SSH：使用 host key 校验、最小远端账户、短期凭证、远端目录隔离、命令包装器、超时、取消和审计；禁止从普通消息拼接任意 shell。
- Remote：TLS、短期 token、nonce、防重放、能力协商和断线恢复。

## 7. 错误与重试

错误分类：validation、authentication、authorization、conflict、rate_limit、transient_transport、runtime_failure、policy_block、verification_failed、unknown。只有明确幂等或有补偿的操作允许自动重试；每次重试增加 attempt_no 并关联同一 trace_id。

## 8. 事件订阅

WebSocket 订阅按 tenant/workspace/project/task 过滤；服务端必须再次做权限过滤。客户端用 cursor 恢复，事件以 event_id 去重。状态回放接口只读，不调用 Adapter。

## 9. 兼容性与契约测试

每个 Adapter 提供 capability manifest、schema fixtures、模拟异常脚本和版本兼容矩阵。协议变更先新增版本或可选字段，禁止无公告改变状态语义。契约测试见 [06-Testing.md](06-Testing.md)。

人类控制面另暴露五个只读非权威诊断端点（均已纳入 `HostRoutes()` 且返回 `side_effects: false` / `authority: "diagnostic_only_non_authoritative"`）：`GET /v1/projects/{project}/capability-stats`、`GET /v1/projects/{project}/tasks/{task}/recovery-evidence`、`POST /v1/projects/{project}/tasks/{task}/recovery-evidence/compare`、`POST /v1/projects/{project}/tasks/{task}/diagnostics/evidence`、`POST /v1/projects/{project}/diagnostics/conflicts`。上述端点不写入事件、不推进状态机，也不替代 `VerifyTask` 或人工审批。
