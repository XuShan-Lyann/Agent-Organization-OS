# Command Center 全局代码审查报告（2026-12-02 晚，schema v27）

## 0. 范围、方法与限制

- **对象**：工作树中未提交的 Command Center 全部增量（上游基线 `f2338321`），重点是本日新增的 v26（`agent_runtime.go`）、v27（`dependency_gates.go`、`store.go` 迁移与状态转移钩子），以及 Host 路由、会话鉴权、配额计费、CI 工作流和 Web/SDK 契约。
- **方法**：直接阅读源码并用 `Select-String` 交叉核对调用链；每条结论都附文件与行号。三个并行审查子代理因配额（HTTP 429）未产出结果，**本报告全部由主审查直接核验**。
- **未逐行审查**：`runtime_ssh.go`、`runtime_remote.go`、`secrets.go`、`webhook*.go`、`mcp*.go` 内部实现，`sdk/` 各语言实现细节，以及 100 余个被修改的上游文件。这些只核查了与本轮改动的接口。
- **基线验证**（本日 20:47–20:54 实跑）：全仓 `go build` / `go vet` / `-tags skipCi` 测试退出 0；Web 68/68、typecheck、lint、build 通过；TS SDK 22/22，Python SDK 31/31。

**总体结论**：未发现 Critical 级缺陷。审查过程中复核了几处疑点，它们**确认不是缺陷**（见 §4）。共确认 3 个 Major（其中 1 个是审计归属问题，2 个会阻塞发布门禁 #4）和 6 个 Minor。

---

## 1. Major

### M1. 依赖派生的自动取消/解锁被记为触发者的操作，Agent 可能在审计里“取消”了其他任务

- **状态**：**已修复（2026-12-03）** — `dependency_gates.go` 的 `resolveDependents` 已改为使用内部专用 `platformPrincipal`（`actor = "platform:state-machine"`）释放预算、写 `FailureReason` 与发布 `task.cancelled`/`task.ready` 事件；新增 `TestDerivedDependencyTransitionsUsePlatformActor` 回归通过。

- **位置**：`internal/commandcenter/dependency_gates.go` 中的 `resolveDependents`（`s.releaseTaskBudget(ctx, tx, p, t)`，以及 `s.event(ctx, tx, p, project, candID, "task.cancelled" | "task.ready", ...)`）；`store.go:777` 把 `string(p.Kind)+":"+p.ActorID` 写入 `cc_event.actor`；读取端为 `facts.go:134-142` 与 `replay.go:181-197`。
- **触发步骤**：mock 持有租约后调用 `FailTask(Retryable=false)`，任务转为 `failed_terminal`，`transition` 随即调用 `resolveDependents`。下游所有 `on_completed` 任务都会被自动转为 `cancelled`，并释放各自的预留预算。这些事件的 `actor` 都是 `mock_harness:<agent>`，事件类型也和人工取消一样，都是 `task.cancelled`，而且不记录原因（`FailureReason` / `ReviewReason` 都为空）。
- **影响**：审计、回放和三层事实模型都会显示“Agent 取消了其他任务、释放了预算”。这与 AGENTS.md §2 #1（Agent 不能推进状态，只能由平台状态机推进）在审计层面的表述相矛盾，也让人工取消和平台派生的取消无法区分。v27 之前的 `task.ready` 解锁已有同样的归属问题，但影响仅限解锁，v27 加入级联取消后影响明显扩大。
- **建议**：
  1. 派生转移改用固定的平台主体，例如 `Principal{TenantID: p.TenantID, ActorID: "state-machine", Kind: "platform"}`。也可以给 `event` 增加一个 `actor` 参数，同时保留 `cause_task_id`。
  2. 使用独立的事件类型，例如 `task.dependency_unsatisfiable` / `task.dependency_satisfied`，并把原因写入 `FailureReason`，例如 `dependency root failed_terminal (on_completed)`。
  3. 补一条命名测试：mock 的 `FailTask` 触发级联后，下游事件的 actor 不得是 `mock_harness:*`。

### M2. 目标分支 CI 的 `go test -race ./internal/commandcenter` 很可能超出默认 10 分钟超时（风险，未实测）

- **状态**：**已修复（2026-12-03）** — `.github/workflows/build.yml:45` 已更新为 `go test -race -timeout 30m -count=1 ./internal/commandcenter`；仍待目标分支 CI 实际运行验证。

- **位置**：`.github/workflows/build.yml:45`：`run: go test -race ./internal/commandcenter`。命令里没有 `-timeout`，也没有 `-count=1`。
- **证据**：本日不带 race 的包耗时分别为 88.093s、107.661s、117.179s，高负载时达到 172–182s。race 检测器通常会让 CPU 和 SQLite 路径慢 2–10 倍，耗时很可能接近或超过 `go test` 默认的 10 分钟上限。本机是 Windows，race 本地不可用（此前出现过 ThreadSanitizer 报错），所以**这一条没有实测**。
- **影响**：发布门禁 #4（目标分支 CI 绿灯）可能因超时失败，而不是因为真实缺陷。
- **建议**：显式加 `-timeout 30m -count=1`；首次推送后记录实际耗时；如有必要，按测试名前缀分片并行执行。

### M3. `TestSubscriptionPerTaskCallAndDurationQuotas` 依赖墙钟时间，在负载下确定性失败（本日实测 2 次）

- **状态**：**已修复（2026-12-03）** — 用户确认后，将成功执行的 OS 墙钟测量替换为仅在测试中构造的确定性结算结果，仍使用生产准入和持久化结算逻辑，保留实际配额耗尽执行与转派验证。保留原 250ms / 2 次上限，新增实测值与上报值取大、累计账本精确值和两种独立超限拒绝断言。`TestSubscriptionPerTaskCallAndDurationQuotas` 首次 PASS，最终 `-count=5` 全部 PASS（7.691s）；目标分支 CI / race 仍待实测。

- **位置**：测试位于 `cli_adapter_test.go:909-948`（`MaxDurationMSPerTask: 250`，夹具上报 145ms）；计费逻辑是 `subscription_quota.go:269-286` 中的 `rowDur = max(measured duration_ms, usage.DurationMS)`；实测时长来自 `runtime_store.go:625` 的 `outcome.Duration.Milliseconds()`。
- **触发机制**：第一次调用的实际进程墙钟时间超过 250ms 时（Windows 进程启动慢、机器负载高、或 race 模式下），单任务累计时长已经达到上限，第二次调用会被拒绝：`cli_adapter_test.go:936: adapter subscription quota exhausted`。本日 20:37 和 20:46 的两次 Go 并发复跑都出现了这个失败；单独运行（4.57s）和无并发负载的全仓回归（88.093s）都通过。
- **判断**：产品语义本身合理，计费按实测与上报两者取大值可以防止少报。问题出在**测试把墙钟时长当成确定量**。叠加 M2 的 race 模式后，CI 中几乎必然随机失败。
- **建议**：不放宽断言，改为让测试与墙钟无关。具体做法任选其一：(a) 给执行结算注入可替换的计时源（与 `s.now` 同一模式），测试固定为 145ms；(b) 把上限改为远大于进程启动时间（如 60_000ms），用上报值 `usage.DurationMS` 精确触发上限。修改前需确认，因为 AGENTS.md §5.3 禁止为了让测试通过而削弱测试。

---

## 2. Minor

### m1. v27 迁移不会回溯处理“前置已失败或已取消、自身仍为 blocked”的历史任务，这些任务的预留预算永远不释放

- **状态**：**已修复（2026-12-03，schema v28）** — `store.go` 在 `version < 28` 迁移阶段调用 `reconcileBlockedTasksInTx`，以 `platform:state-machine` 对 `active`/`paused` 项目中历史 `blocked` 任务执行固定点重求值与预算释放，同时保留 `archived`/`cancelled` 项目只读；新增 `TestMigrationReconcilesHistoricalBlockedTasks` 通过。

- **位置**：`store.go` 中 `migrate()` 的 `version < 27` 分支只做了 `ALTER TABLE ... ADD COLUMN condition`。`resolveDependents` 只在新的终态转移中触发。
- **场景**：v26 数据库里，任务 B 依赖 A，A 已经是 `cancelled` 或 `failed_terminal`，B 仍处于 `blocked` 并占用预留预算。升级后 A 不会再发生转移，所以 B 不会被重新求值。B 继续永久阻塞、占用预算，项目和工作区归档也会被这类残留任务卡住。
- **建议**：提供一次性的人工对账命令，或在迁移后对所有 `blocked` 任务执行一次 `evaluateTaskGates`。对账走平台主体（见 M1），写入审计，并补迁移测试。

### m2. MCP、A2A、TypeScript SDK、Python SDK 不支持 `dependency_gates`

- **状态**：**已修复（2026-12-03）** — `mcp.go`（`task.create`）、`a2a.go`（`POST /v1/a2a/tasks`）、`client.go`、`sdk/typescript/src/index.ts` 与 `sdk/python/src/openagent_command_center/__init__.py` 均已暴露并校验 `dependency_gates` 与 `max_rounds`；新增 `TestMCPTaskCreateDependencyGates`、`TestA2ACreateTaskDependencyGates` 及 TS/Python SDK 单元测试全部通过。

- **位置**：`mcp.go:669` 与 `a2a.go:331` 显式构造的 `NewTask{...}` 都没有 `DependencyGates`；`mcp.go:338` 和 `a2a.go:286` 使用 `DisallowUnknownFields`，带 `dependency_gates` 的请求会直接被拒为 validation 错误；`sdk/typescript/src/index.ts:155,503` 只有 `dependencies`。
- **影响**：条件门目前只能通过 REST 或 Web 创建，FR-043/FR-044 的对外协议没有对齐。现状是 fail-closed，不存在安全问题。
- **建议**：补齐协议和 SDK；如果不补，在 README 和 `08-Implementation-Status.md` 中注明条件门仅支持 REST/Web。

### m3. Web 只能“切换”运行时，不能“绑定”运行时，也无法列出可用 Adapter

- **位置**：`CommandCenterPage.tsx:386` 只调用 `switchAgentRuntime`，页面上没有任何 `bindAgentRuntime` 入口；切换控件只对已绑定且 `allowed_adapters.length >= 2` 的身份显示。`HostRoutes()` 按设计排除了 `/adapters`（由 `TestHostRoutesExcludeExecutionPlane` 保证）。
- **影响**：首次绑定必须直接调用 `POST .../agents/{agent}/runtime`，而且操作者在 Host 面看不到 Adapter ID。FR-010 在工作台上不能完整闭环。
- **建议**：增加一个只读的 Adapter 摘要投影，例如 `GET .../agents/{agent}/runtime/candidates`，只返回 id、kind、健康状态，路径中避开 `adapter` 字样，或者对守卫测试做有理由的调整，并在工作台提供绑定表单。也可以在文档中写明绑定仅通过 API 完成。
- **状态**：**已记录边界（2026-12-03）**。`HostRoutes()` 刻意保持排除 `/adapters`（受 `TestHostRoutesExcludeExecutionPlane` 守卫），首次绑定/列出可用 Adapter 仍只通过控制面 REST API 完成，已在 `AGENTS.md` §7 与 `08-Implementation-Status.md` §3.29 明确记录；与此同时，FR-012 角色管理与动态绑定表单已接入 Web 工作台与 `HostRoutes()`。

### m4. `requireAgentRuntimeMutable` 只检查 `state='handoff'`，漏掉了人工接管期间的 `cancel_requested`

- **状态**：**已修复（2026-12-03）** — `internal/commandcenter/agent_runtime.go` 已改为校验 `t.control_owner<>'' AND t.control_lease_id<>''`；新增 `TestAgentRuntimeSwitchBlockedDuringCancelRequestedHandoff` 回归通过，且 `internal/commandcenter`（105.119s）与 `routers`（9.883s）全包测试通过。

- **位置**：`agent_runtime.go:102-115`。对照 `control.go:137-151`：人工接管期间如果发生取消请求，任务状态会变为 `cancel_requested`，但 `control_owner` 等控制字段会保留。
- **影响**：人工持有会话控制租约、任务处于 `cancel_requested` 时，仍然可以切换该身份的运行时，和函数注释“any task claimed by that agent under a human handoff lease”不一致。
- **建议**：把条件改为 `t.control_owner<>''`，或改为 `t.state IN ('handoff','cancel_requested') AND t.control_owner<>''`，并补测试。

### m5. 普通 `Dependencies` 的语义已经改变：前置失败或取消后，整个下游子图会被不可逆地级联取消

- **状态**：**已修复（2026-12-03）** — 已在 `04-Protocol.md`、`COMPATIBILITY.md` 与 `08-Implementation-Status.md` 明确说明级联取消语义；`web/src/lib/command-center.ts` 新增 `countCascadeCancelDependents`，`CommandCenterPage.tsx` 的 `TaskIntervention` 在“请求取消”与“强制取消”控件中展示受影响的不可逆级联下游任务数提示（`web/tests/command-center.test.mjs` 新增回归测试并通过）。

- **位置**：`normalizeTaskDependencies` 把普通依赖映射为 `on_completed`，再由 `resolveDependents` 统一处理。
- **说明**：v26 及以前，这类下游任务会永久停在 `blocked`（实际上也已经无法执行）；现在它们会转为 `cancelled` 并释放预算。从结果看更合理，但这属于默认行为变化：人工 `Cancel` 一个上游任务，会连带取消所有下游任务，而且 `cancelled` 不可恢复。
- **建议**：在 README、`04-Protocol.md` 和 Web 的取消确认文案中提示级联范围，例如显示“将级联取消 N 个下游任务”。

### m6. 代码格式与仓库卫生

- **状态**：**已修复（2026-12-03）** — `verifier.go` 与全部 `internal/commandcenter/*.go` 通过 `gofmt`；根目录约 70 份过期 `.tmp-*` 临时文件已清理（仅保留 `docs/testing.md` 引用 SHA-256 的 6 份证据日志），`.gitignore` 已加入 `.tmp-*`；提交阶段仍按 `AGENTS.md` §3 将上游文件改动单独提交并标注 `[upstream-touch]`。

- `internal/commandcenter/verifier.go:249-256` 不符合 `gofmt`（`precheck` 结构体字段对齐），是 Command Center 自有代码，应修正。`gofmt -l` 列出的大量上游 `controllers/`、`routers/` 文件多为 Windows 换行差异，需结合 `.gitattributes` 另行确认，本报告不计入。
- 仓库根目录有 70 多个未跟踪的 `.tmp-*.log` / `.bak` / `.json`，以及 `GitHub-Agent-Harness-Command-Center-Docs.zip`、`.workbuddy/`。提交前应清理，或加入 `.gitignore`。上游文件改动应按 AGENTS.md §3 单独提交，并标注 `[upstream-touch]`。

---

## 3. 建议修复顺序

1. M3（让测试与墙钟无关）和 M2（为 CI 设置 timeout）：这两项会阻塞门禁 #4，改动小。
2. M1（派生转移的归属与原因）：涉及 AGENTS.md §2 #1 的审计语义，需要先确认方案再动手。
3. m1（历史数据对账）和 m4（接管判定）：都与数据和治理正确性有关。
4. m2、m3、m5、m6：协议对齐、补全 UI 或文档，以及仓库卫生。

---

## 4. 已核验、确认不是缺陷的疑点

| 疑点 | 核验结论 |
|---|---|
| `requireAgentRuntimeMutable` 按 `requested_by='mock_harness:'+agent` 查询运行中的执行，格式可能对不上 | `runtime_store.go:547` 写入的正是 `string(p.Kind)+":"+p.ActorID`，格式一致 |
| 项目暂停期间上游转为终态，`resolveDependents` 把下游解锁为 `ready`，可能绕过暂停 | `Claim` 走 `transition`，对 `task.claimed` 调用 `requireProjectActive`（`store.go:1073-1075, 1088-1090`），暂停期间无法认领 |
| v27 迁移在最小夹具库上失败 | 已加 `tableExists("cc_dependency")` 保护；`TestLifecycleMigrationAddsColumnsToVersion17`、`TestWebhookProvenanceMigrationBackfillsFromTokenHistory` 已复跑通过 |
| `HostRoutes()` 暴露了执行面 | 只包含 `/agents/{agent}/runtime` 和 `/runtime/switch`，不含 `adapter` / `execution` 路径，由 `TestHostRoutesExcludeExecutionPlane` 保证 |
| Host 写请求的 CSRF 和替代凭证 | `host.go:270-291` 拒绝 `Authorization` 头和查询串凭证，校验 `Sec-Fetch-Site`、Origin，要求 JSON Content-Type 和 64KiB 上限 |
| Beego 路径歧义（GO-2022-0572） | `routers/path_guard_filter.go` 拒绝点段、重复斜杠、`;`、反斜杠和编码分隔符；`host.go:261` 再次要求 `path.Clean` 一致 |
| 条件门死分支在创建时预留预算 | `CreateTask` 在插入和 `reserveNewTask` 之前就返回 `ErrConflict`；`TestConditionalGateValidationCycleAndDeadOnArrival` 断言预留不变 |
