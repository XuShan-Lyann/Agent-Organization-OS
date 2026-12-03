# Command Center 增量代码审查报告（2026-12-02）

## 0. 审查范围与基线

- **审查对象**：`C:\Users\15073\Desktop\项目\openagent` 工作树中未提交的 Command Center 增量（`master` / 上游基线 `f2338321`）。
- **重点范围**：本轮新落地的 v23–v25 代码（`retry.go`、`subscription_quota.go`、`cli_contract.go`、`cli_isolation.go`、`schema.go` v23–v25 迁移、`runtime_store.go` 配额/槽位路径、`verifier.go`、`attention.go`），以及 host 路由、控制器装配、Web 工作台相关实现。
- **参考但不作为证据**：`01-PRD.md`～`07-Roadmap.md`（设计意图）、`08-Implementation-Status.md` 与 `CODE_REVIEW_Command_Center_2026-12-01.md`（历史结论）。所有缺陷判断均以当前代码与实跑结果为准。
- **未逐行审查**：100 余个被修改的上游第三方/模型/工具文件；仅在 Command Center 集成点（路由、控制器、前端构建）核查其影响。
- **本轮实跑验证**：
  - `go build ./internal/commandcenter ./controllers ./routers ./cmd/ccctl`：通过。
  - `go vet ./internal/commandcenter ./controllers ./routers`：通过（无输出）。
  - `go test ./internal/commandcenter -tags skipCi -count=1 -vet=off -run 'TestQuotaExhaustedIsNotTaskFailure|TestSubscriptionPerTaskCallAndDurationQuotas|TestSubscriptionDailyAndRoundQuotasAndHTTPContract|TestVerifierGateBlocksApprovalUntilRulesAndContentPass|TestAdapterWaitQueueAndBackpressure|TestCLIAdapterMigrationFromVersion23'`：`ok ... 6.461s`，6/6 PASS。
  - 前端 `node --experimental-strip-types --test tests/command-center.test.mjs tests/command-center-app.test.mjs tests/command-center-a11y.test.mjs`：58/58 PASS。
  - 三条缺陷使用临时探针测试做了确定性复现，探针已在验证后删除，未留在工作树中。

**总体结论（审查时点）**：上一轮 Critical/Major 的修复在主路径上有效，但 v25 新增的配额与重试豁免路径引入 3 个 Major 级问题（配额计费缺口、单连接数据库被排队等待占用、`max_attempts` 可被绕过），另有 1 个 Major 级前端能力缺口。当前代码仍适合内部预发/联调，不建议按“生产可用”直接合并。

> **修复状态（同日晚间）**：本报告 4 个 Major 与 7 个 Minor 已在当前工作树修复，未新增 schema 版本。修复证据见 `08-Implementation-Status.md` §3.14 与命名测试 `TestVerifierAdapterCheckChargesSubscriptionQuota`、`TestQueuedAdapterSlotDoesNotBlockDatabase`、`TestQuotaDeferralRequiresEvidenceAndSingleUsePerAttempt`。下文保留审查时点的原始发现与位置，便于回溯。

---

## Critical

本轮未发现新的 Critical 级问题。上一轮 C1（轮换宽限期旧令牌无法撤销）与 C2（Python SDK 跨域重定向泄露 Bearer）的修复仍在代码中，未发现回归。

---

## Major

### M1. 独立验收器的 AdapterCheck 不计入订阅配额，可无限次绕过日/任务级调用额度

- **位置**：`internal/commandcenter/verifier.go:311-321`（准入检查）、`verifier.go:347-369`（实际执行）、`verifier.go:458`（写入验收记录）；对照 `internal/commandcenter/runtime_store.go:447`（执行准入）与 `runtime_store.go:570`（执行结算计费）。
- **证据**：`VerifyTask` 在准备阶段调用 `checkSubscriptionAdmissionInTx` 并占用订阅/Adapter 槽位，但结算阶段只写 `cc_verification_record`，整个文件没有 `recordSubscriptionUsageInTx` 调用。由于 `durable=false` 不落 `cc_execution`，`taskSubscriptionConsumptionInTx` 也看不到这些调用。
- **确定性复现**：临时探针把订阅配额设为 `max_calls_per_day=1`、`max_calls_per_task=1`，对两个任务各执行一次带 AdapterCheck 的验收，两次都通过；`SubscriptionQuotas` 返回 `calls_today=0`。
- **影响**：配置 `max_calls_per_day=1` 后，普通执行只能跑一次，但攻击者或有权限的操作者可通过反复调用验收接口（HTTP `POST /v1/projects/{project}/tasks/{task}/verify`）无限运行同一订阅下的 CLI 程序，消耗真实订阅额度、绕过成本预算。配额统计与实际用量不一致，也会误导告警。
- **根本原因**：配额计费逻辑绑定在 `finishExecution` 的持久化执行记录上，而验收器是独立的、不落执行记录的调用路径；准入与结算没有共用同一个计费抽象。
- **改进建议**：
  1. 在 `VerifyTask` 第二阶段事务中，按 `outcome.Duration` 调用 `recordSubscriptionUsageInTx`，与 `finishExecution` 使用同一口径。
  2. 或者把 AdapterCheck 作为独立的配额维度（例如 `verification_calls_per_day`）显式建模，避免与执行额度混用。
  3. 增加回归测试：日调用上限为 1 时，第二次带 AdapterCheck 的验收必须返回 `ErrQuotaExhausted`（HTTP 409），且 `calls_today` 递增。
  4. 在 `internal/commandcenter/README.md` 中明确验收调用是否计入订阅额度。

### M2. 单连接 SQLite 事务内等待 Adapter 排队，最坏情况下全局阻塞约 5 秒且排队无法兑现

- **位置**：`internal/commandcenter/store.go:90`（`db.SetMaxOpenConns(1)`）、`runtime_store.go:373`（`BeginTx`）、`runtime_store.go:484`（事务未提交时 `acquireAdapterSlot`）、`runtime_store.go:497`（`Commit`）、`verifier.go:322`（同样在事务内等槽位）；等待上限 `runtime_local.go:150`（`maxAdapterQueueWait = 5s`），队列深度上限 `runtime_types.go:366`（0–8）。
- **证据与复现**：临时探针先占满某 adapter 的槽位，再模拟“事务内排队”（持有 `BeginTx` 连接后调用 `acquireAdapterSlot(..., depth=1)`），随后用 400ms 超时的 `SELECT 1` 探测同一数据库：探测返回 `context deadline exceeded`，排队协程耗时 5.11s。说明事务持有唯一连接期间，其他 Command Center 数据库操作全部被阻塞。
- **影响**：Adapter 并发打满且配置了队列深度时，每次排队都会把整个控制平面（状态机、令牌认证、事件查询、WebSocket 订阅）阻塞至多 5 秒。更严重的是，在途执行需要通过 `finishExecution` 写库并调用 `release()` 才能释放槽位，而它同样需要这条唯一连接，形成自锁；等待必然走到超时，队列机制实际上不能提高吞吐，只增加延迟。
- **根本原因**：槽位获取与数据库事务的生命周期顺序错误。订阅槽位已在 `runtime_store.go:476-483` 于事务内获取（但 `depth=0` 不等待，因此未暴露问题）；Adapter 槽位允许等待，却放在同一事务中。上一轮 M8 把 verifier/resolver 回调移出事务，但没有覆盖此处。
- **改进建议**：
  1. 把 `acquireAdapterSlot` 移到 `BeginTx` 之前（与执行计划解析、授权检查一样属于准备阶段），拿到槽位后再开短事务；任何后续失败统一释放。
  2. 若必须保留在事务内，则强制 `depth=0`（非阻塞拒绝），禁止在持连接时等待。
  3. `verifier.go:322` 同步调整。
  4. 增加回归测试：事务内等待槽位时，另一个 goroutine 必须能在 1 秒内完成一次数据库查询；或断言排队场景下无 5 秒级停顿。

### M3. `DeferTaskOnQuota` 不校验配额证据，可反复重置 `attempt_no` 绕过 `max_attempts`

- **位置**：`internal/commandcenter/subscription_quota.go:327-379`（`DeferTaskOnQuota`）、`store.go:1134-1145`（`Claim` 在 `QuotaDeferred=true` 时不递增 `attempt_no`）、`retry.go:23-25`（`FailTask` 拒绝配额类错误，进一步压缩了其他路径）。
- **证据**：`DeferTaskOnQuota` 只验证参数格式、任务状态、租约与“无运行中执行”，不检查是否存在与该任务/Adapter 对应的、`ExecutionQuotaExhausted` 或 `rate_limit` 状态的终态执行记录。`in.ErrorClass` 完全由调用方声明，仅为字符串白名单校验。
- **确定性复现**：临时探针创建一个 `max_attempts=2`、`idempotent=true` 的任务 → 第一次 `Claim`（`attempt_no=1`）→ 以 `error_class="quota_exhausted"` 调用 `DeferTaskOnQuota`（没有任何配额失败事件）→ 第二次 `Claim`：`attempt_no` 仍为 1。该序列可无限重复。
- **影响**：任何具备项目写权限的人都可以让任务永久停留在 `attempt_no=1`，绕过代码强制的尝试次数上限，违反项目约束“预算、轮数上限、权限、发言规则必须由代码强制，不能只靠 prompt 约束 Agent”。虽然单任务调用/时长配额仍可能限制实际 CLI 调用，但重试次数上限本身已失效。
- **根本原因**：重试豁免被建模为调用方可写入的任务标志（`quota_deferred`），而不是由平台在执行结果中派生事实；状态转换没有绑定不可变证据。
- **改进建议**：
  1. 在 `DeferTaskOnQuota` 中要求存在同任务、同 Adapter（若声明）、`error_class` 匹配且状态为 `ExecutionQuotaExhausted` 的终态执行记录；否则返回 `ErrInvalid`/`ErrConflict`。
  2. 用 `(task_id, attempt_no)` 维度的唯一约束或独立计数器限制豁免次数（每次 attempt 最多豁免一次），并写入治理事件。
  3. 更彻底的方案：在 `finishExecution` 判定配额失败时由平台自动 deferred，外部命令只保留人工审批与强制重试入口。
  4. 增加“无配额证据的 defer 必须被拒”“同一 attempt 二次 defer 必须被拒”两条命名测试；同步更新 `AGENTS.md` 与 `08-Implementation-Status.md` 的约束证据表。

### M4. Web 工作台未暴露 v25 配额延迟状态与处理入口

- **位置**：`web/src/lib/command-center.ts:225-243`（`Task` 类型无 `quota_deferred` / `deferred_until`）、`web/src/pages/CommandCenterPage.tsx:425`（任务详情只展示 attempts/assignment/failure）、`web/src/backend/CommandCenterBackend.ts`（无 `deferQuota` 封装）；服务端路由已存在于 `internal/commandcenter/http.go:548` 与 `host.go:116`。
- **证据**：`attention.go:320-336` 会为配额耗尽生成 `adapter_quota_exhausted` 告警，但 `alert.Actions = []`，工作台既看不到延迟状态，也点不到处理按钮。
- **影响**：操作者只能在告警里看到“配额耗尽”，无法从 Web 工作台确认任务是否在冷却、何时可重新认领，也无法执行 `defer-quota`；必须直接调用 HTTP API。这与 `08-Implementation-Status.md` §3.13 描述的“完整 Web/SDK 操作体验未专项端到端验证”一致，但当前产品文档把 Web 工作台作为主要治理入口。
- **改进建议**：
  1. `Task` 类型与 `checkedTaskResult` 增加 `quota_deferred` / `deferred_until` 校验与展示。
  2. 在任务详情操作区增加“因配额退回就绪”按钮，调用 `POST /v1/projects/{project}/tasks/{task}/defer-quota`，并展示冷却截止时间。
  3. 补前端测试：冷却中的任务显示截止、按钮禁用/可用状态正确。
  4. 若明确不提供 UI，应在 README 与能力位中标注该能力仅通过 API 提供，避免文档与产品口径冲突。

---

## Minor

### m1. `MaxRoundsPerTask` 用消息总数近似“轮次”

- **位置**：`internal/commandcenter/subscription_quota.go:211-218`。
- **问题**：`SELECT COUNT(*) FROM cc_message WHERE task_id=?` 统计所有消息，包括人类/操作者消息与脱敏墓碑。脱敏按设计保留墓碑行，因此消息被脱敏后仍占用轮次额度。
- **影响**：轮次上限语义与配置意图不一致，可能在人类协作消息较多时提前阻断 Agent 执行。
- **建议**：按 `actor_kind='mock_harness'`、消息类型白名单和非墓碑行统计，或在执行结束时写独立 round 计数器。

### m2. 跨 UTC 日界时准入与计费使用不同日期

- **位置**：`subscription_quota.go:200-204`（准入按 `now` 计算当日）、`subscription_quota.go:295-320`（结算按 `nowTime` 计算当日）。
- **问题**：一次执行在 23:59 准入、00:01 结束时，准入检查旧日额度，计费记入新日计数器。`setSubscriptionQuota` 的重置也只比较当前日。
- **影响**：跨日长执行可让两个日窗口各获得一次额度；日上限不是严格硬限额。
- **建议**：在准入时把 `window_day` 写入执行行或 `executionStart`，结算沿用同一日期。

### m3. `RetryAfter` 缺少上界

- **位置**：`subscription_quota.go:344-346`（仅拒绝负数）、`subscription_quota.go:377`（直接写入 `deferred_until`）。
- **问题**：可写入任意大的 Unix 时间戳，形成事实上的永久冷却；只有 `ReassignTask` 清除 `deferred_until`（`retry.go:122`）或再次 defer 能恢复。
- **影响**：误配置或恶意输入可使任务在 UI 中不可见地停滞，排障成本高。
- **建议**：限制在 `[now, now+24h]` 或由 CLI 契约的 `retry_after_seconds` 推导并封顶；在任务投影中展示截止时间。

### m4. CLI 契约健康探测固定使用第一个已声明程序

- **位置**：`internal/commandcenter/cli_contract.go:285`。
- **问题**：`argv := append([]string{plan.local.Programs[0]}, adapter.CLI.VersionArgs...)`，而契约绑定的是 `CLIName` + `LockedVersion`。若适配器声明了多个程序，版本探测可能跑错程序。
- **影响**：健康状态与锁定版本不一致，可能出现误判 healthy 或误报 version_drift。
- **建议**：在 `CLIAdapterContract` 中增加 `program` 字段并在注册时校验其属于白名单；或要求 `CLIName` 与程序基名一致。

### m5. CLI 输出信封多行解析遇到首个非法 `{` 行即失败

- **位置**：`internal/commandcenter/cli_contract.go:205-220`。
- **问题**：从后往前扫描时，只要某行以 `{` 开头但 JSON 解析失败就立即返回错误，不继续找更早的合法信封。
- **影响**：CLI 在合法信封前输出半截 JSON 日志行时，会误报 format_drift。若这是有意 fail-closed，错误信息也应当区分“发现非法 JSON 行”与“未发现信封”。
- **建议**：继续扫描直到找到合法信封；对 `RequireStructuredOutput=true` 的场景保留 fail-closed，但给出更精确的错误文本。

### m6. 文档状态口径不一致

- **位置**：`08-Implementation-Status.md:4` 与 `08-Implementation-Status.md:264-270`（§3.13）；`CODE_REVIEW_Command_Center_2026-12-01.md:396,410`。
- **问题**：前者开头仍称“v25 开发中，尚未取得该版本完整测试证据”，但 §3.13 已登记 v25 测试且本轮定向复跑通过；后者正文已补记验收器落地，但概览段仍保留“验收器没有独立实现”的旧结论。
- **影响**：协作者按文档头判断实现状态会得出错误结论，违反项目“以代码和测试为准、状态表统一维护”的规则。
- **建议**：统一状态表头部与章节口径；“完成”必须附本轮测试名与结果，历史快照明确标注时间。

### m7. OTLP 转发器每轮全量导出

- **位置**：`internal/commandcenter/observability_forwarder.go:92-127`。
- **问题**：`ForwardOnce` 对每个项目调用 `Traces(ctx, ..., TraceRequest{})` 与 `Metrics`，不带游标或时间窗；`Run` 按固定间隔反复执行。`deliver` 在 token 为空时仍设置 `Authorization: Bearer `。
- **影响**：项目事件增长后，每轮导出量、内存与 collector 压力线性上升；空 Bearer 可能触发 collector 的误拒绝日志。
- **建议**：按 `sequence` 游标增量导出并在成功后推进；token 为空时不设置 Authorization 头。

---

## 做得较好的部分

1. **九条不变量有命名测试与代码证据**：DAG 写入前全图环检测（`store.go` 的 `dependencyCycle` 路径）、租约+版本+幂等键、成果不可变与复审失效、回放零副作用、人工接管单写者、撤权即时阻断等，均有 `invariants_test.go` 及专项测试支撑；本轮未发现回归。
2. **验收门禁组合实现完整**：`VerifierSpec` 持久化不可变规则，执行结果写入不可变 `cc_verification_record`，`Review(approve=true)` 绑定当前 `(artifact_version, artifact_hash)`；Mock/Viewer 调用 `VerifyTask` 返回 `ErrDenied`（`verifier_test.go` 覆盖，本轮定向测试通过）。
3. **上一轮安全修复有效**：SecretResolver 增加 `SecretScope` 作用域、读角色隐藏 `credential_ref`/`health_detail`、Webhook delivery 签名覆盖 delivery ID 且按 body hash 去重、令牌轮换与撤销 grace 处理、SDK 跨源重定向与响应上限等行为在代码中可核。
4. **外部入口的输入边界统一**：MCP/Webhook/A2A/host 均限制请求体为 64 KiB；HTTP `decode` 拒绝 `null`、空体、未知字段与尾随 JSON；host 路由使用显式 allowlist + 同源/Sec-Fetch-Site 检查。
5. **执行失败的可用性处理**：`runGuarded` 把 panic 收敛为 `ExecutionFailed` 终态；SSH 握手有 deadline，输出缓冲有互斥锁；resolver/verifier 回调已移出唯一 DB 连接事务（但 M2 的槽位等待例外）。
6. **前端状态校验严格**：`checkedEvents`、`checkedSubscription`、任务/Wallet/Token 等响应校验对畸形数据 fail-closed；前端 58/58 测试通过，含新增无障碍契约。
7. **错误处理与脱敏**：统一 `writeStoreError` 映射、`boundedError`、执行输出统一脱敏后再落库，审计事件与治理事件成对工作写入。

---

## 无法确认的风险（本轮未验证，不应按“已通过”引用）

- **真实运行时**：真实 SSH 主机、独立 OS 用户/容器 UID 隔离、真实外部 CLI 登录态未接入；文档已明确为发布门禁。
- **HMAC/Webhook 生产路径**：`commandCenterSecretsDir` 默认未配置，HMAC 与 SSH 能力在创建侧 fail closed；生产配置后的端到端行为未验证。
- **并发检测器**：本轮未全量重跑 `-race`；历史记录显示分两包通过，但不能替代本轮对 M2/M3 相关并发路径的验证。
- **迁移路径**：v23→v25、v20→v25 有测试；v24→v25 的直接升级路径未见独立命名测试。
- **多副本部署**：订阅配额与并发槽位是进程内状态（`runtime_local.go` 的 map + mutex、`cc_subscription_quota` 单行计数器），跨副本共享与一致性未实现/未验证。
- **回放与外部副作用**：文件级副作用已被测试证明为零；没有 OS 级系统调用跟踪，外部 Webhook 只能靠无事件/无投递记录间接证明。
- **浏览器与设备**：未在真实浏览器/屏幕阅读器/真机视口矩阵验证；前端测试为 SSR/DOM 级。
- **本轮审查范围**：未逐行审查全部被修改的上游模型、工具与测试文件；这些文件的问题不在本报告结论覆盖范围内。

---

## 建议修复顺序

1. **M2**：先把槽位等待移出事务，消除 5 秒全局停顿与自锁（影响所有写入路径）。
2. **M3**：为 `DeferTaskOnQuota` 增加证据校验与豁免次数限制，恢复 `max_attempts` 的代码强制力。
3. **M1**：让验收器调用计入订阅配额并补回归测试。
4. **M4**：补 Web 工作台的配额状态展示与操作入口。
5. **Minor**：按 m1–m7 顺序清理；同时统一状态表口径。
6. **验证门禁**：修复后重跑 `go test ./internal/commandcenter ./routers -tags skipCi -count=1 -vet=off -p 1`、分两包 `-race`、前端测试与 `tsc --noEmit`，并为本轮三条 Major 增加命名测试。

> 说明：本报告中的三条 Major 均使用临时探针做过确定性复现，探针文件在验证后已删除；正式回归测试尚未合入工作树。
