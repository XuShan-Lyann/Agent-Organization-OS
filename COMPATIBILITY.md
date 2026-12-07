# 发布前兼容性报告

> 本报告汇总 Command Center 对外契约的当前状态，作为路线图阶段 5 退出条件
> 之一的「发布前兼容性报告」。它描述已实现并经测试的兼容性承诺，以及明确
> 不承诺的部分；「未承诺」不等于未来会破坏，而是发布说明中必须如实声明的
> 边界。状态以 2026-12-02 发布前统一回归（schema v27，见 `docs/testing.md` §3.14）为准，并在 2026-12-03 对齐 `docs/innovation-reuse-study.md` 的研究边界。本报告不等于真实 CLI/SSH、浏览器渲染或生产部署验收。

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

- **幂等语义**：`cc_command` 回执（任务创建、消息发送、执行启动）对同一
  幂等键与相同指纹永久返回同一记录；跨重启成立。
- **事件日志只追加**：已发布的事件序列号与内容不变；回放读取零副作用。
- **脱敏不可逆**：已脱敏消息在所有读取面（live、MCP、A2A、回放）保持
  墓碑形态，不会因升级复活。
- **状态机不变**：任务状态迁移表（ready/running/awaiting_review/…）与
  各角色权限在 minor 版本内不变。
- **迁移向前兼容**：`user_version` 单调递增（已核验至 **32**）；旧库打开时逐版本
  迁移且保留数据（v24 CLI 及订阅配额、v25 单任务配额与重试豁免、v26 `cc_agent_runtime`、v27 `cc_dependency.condition`、v28 `reconcileBlockedTasksInTx` 在 `active`/`paused` 项目对历史 `blocked` 任务按 `platform:state-machine` 重求值与释放预算、v29 `cc_task.max_rounds` 单任务协作轮数上限、v30 `cc_role`/`cc_agent_role` 动态角色表、v31 `cc_subscription_admission` 并发订阅准入与结算账本、v32 `cc_shared_rate_quota` 跨副本共享速率窗口与 `cc_tenant_policy` 租户策略表）。
- **CLI 订阅和认证状态**：执行与健康状态增加 `auth_required`、`quota_exhausted`，客户端应将其与业务失败区分；恢复须经人工处理并显式健康探测。v25 新增单任务累计调用/耗时上限（`max_calls_per_task`/`max_duration_ms_per_task`）、`FailTask` 拒绝把 `quota_exhausted`/`rate_limit`/`auth_required` 记为业务失败，以及带真实配额证据校验的 `DeferTaskOnQuota`（每个 `attempt_no` 最多豁免一次重认领自增，冷却字段 `quota_deferred`/`deferred_until` 上限 24h，`ReassignTask` 可清除冷却）。用量允许估算；未承诺后台自动恢复、跨副本配额和实时 provider 余额。
- **跨运行时身份绑定、条件门与动态角色（schema v26–v30）**：v26 新增 `GET/POST /v1/workspaces/{workspace}/agents/{agent}/runtime` 与 `POST .../runtime/switch`，未绑定身份保持向后兼容，已绑定身份强校验 `active_adapter_id`。v27–v30 为建任务新增可选 `dependency_gates`（`on_completed`/`on_failed_terminal`/`on_cancelled`/`on_any_terminal`）与 `max_rounds`（1–100，默认 100），现已在 REST、Web 工作台、MCP `task.create`、A2A `POST /v1/a2a/tasks` 与 TypeScript/Python SDK 统一暴露（Web 并在取消干预时提示不可逆级联影响数量）。v30 新增工作区动态角色（`cc_role`/`cc_agent_role`）与可移植角色模板导出/原子导入（`GET /v1/workspaces/{workspace}/role-templates`、`POST .../role-templates/import`，契约 `openagent.role-templates/v1`），`Claim`、`ReassignTask`、`beginExecution` 与 `SubmitResult` 对已绑定角色强校验预算、工具白名单与 IO 契约，未绑定身份保持兼容。
- **独立验收器、三层事实、重试/转派与只读诊断面板**：`Task.verifier`、`Task.attempt_no`/`max_attempts`/`idempotent`/`assigned_claimant`/`failure_reason` 及 `Deliverables.verifications` 为增量字段；未配置验收器或使用默认 `max_attempts=1` 的旧任务行为不变。新增 `POST /v1/projects/{project}/tasks/{task}/fail`（mock 内部）、`/retry` 与 `/reassign`（human）及只读 `GET /v1/projects/{project}/tasks/{task}/facts`。另有增量 A/B/C/D 五个只读非权威 HTTP/`HostRoutes()` 端点（`GET .../capability-stats`、`GET .../tasks/{task}/recovery-evidence`、`POST .../recovery-evidence/compare`、`POST .../diagnostics/evidence`、`POST .../diagnostics/conflicts`），均返回 `side_effects: false` 与 `authority: "diagnostic_only_non_authoritative"`（其中 `recovery-evidence` 仅含客观引用），不触发写副作用。MCP 与 TypeScript/Python SDK/`ccctl` CLI 同步暴露只读 `task.facts`、`capability_stats.get`、`recovery_evidence.get` 以及阶段 7 只读治理/IDE 投影 `ide_workspace.get`、`team_matrix.get`、`policies.list`、`org_proposals.list`、`harness_handoffs.list`（总计 21 个 MCP 工具：19 个只读 + 2 个写入；客户端对 `side_effects: false`、非权威标记、凭证引用脱敏及防快照泄漏做 fail-closed 校验）。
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
- **未实现的边界与拟定方向**：无独立 OS 用户/容器强隔离、无跨副本 admission/broker、无 OAuth 授权服务器发现、无 npm/PyPI/Go module 正式发布、无原生移动/桌面客户端；本机浏览器渲染矩阵（`browsertest`）与 Windows `-race` 尚未通过。`docs/innovation-reuse-study.md` 中未获用户确认的新协作写面、自动上下文/文件断点、自动交接与自动组织学习改写均未实现，不进入兼容性承诺；已落地的增量 A/B/C/D 五个只读端点仅作非权威诊断观察（`diagnostic_only_non_authoritative`、`side_effects: false`），不承担审批或状态机裁决。

## 4. 已知行为变化（相对上一发布点）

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

- Go：`go test ./internal/commandcenter/ ./routers/ -tags skipCi -count=1 -p 1`（含迁移、幂等回执、脱敏、回放、A2A/MCP、v25–v27 合同测试）及 `go test ./sdk/adapter -tags skipCi -count=1`（含独立消费模块离线构建）。
- SDK：`sdk/typescript`（`npm test`、`npm run typecheck`、`npm run test:package`）、`sdk/python`
  （`python -m unittest discover -s sdk/python/tests` 与 `python sdk/python/tests/package_test.py -v`）。
- 跨语言实测：`sdk/*/tests/live.mjs|live.py` 八场景一致性（对真实 Beego
  宿主），人工触发。
- CI：`.github/workflows/build.yml`（Go，含 Linux race 步骤与 `windows-smoke`）、
  `.github/workflows/sdk-conformance.yml`（SDK 单测与离线打包验收）与
  `.github/workflows/command-center-browser.yml`（浏览器视口渲染矩阵与无跳过证据校验）。
