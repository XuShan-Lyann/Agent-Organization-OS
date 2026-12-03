# Command Center 增量代码审查报告

- 审查对象：`C:\Users\15073\Desktop\项目\openagent` 工作树中未提交的 Command Center 增量（`master` / `f2338321`）。
- 覆盖范围：`internal/commandcenter`、`routers/commandcenter.go`、`controllers/commandcenter.go`、React 工作台、TypeScript/Python SDK、`01-PRD.md`～`07-Roadmap.md`、`internal/commandcenter/README.md`。
- 基线结果：`go build ./...`、`go vet`（仅既有无关告警）、`go test ./internal/commandcenter ./routers`、前端 `tsc`/ESLint/44 项 Node 测试、TS SDK 16 项、Python SDK 19 项均通过。
- 结论：**审查时为“不建议按当前状态直接合并为生产可用增量”**，发现 2 个 Critical、12 个 Major、若干 Minor。最严重的问题是“轮换后的旧令牌无法真正撤销”和“Python SDK 跨域重定向泄露 Bearer”。当时生产装配没有接入 `SecretResolver`，HMAC Webhook / SSH 相关缺陷处于 latent 状态；现在装配改为按 `commandCenterSecretsDir` 条件启用，未配置时相关能力在创建侧即被拒绝（见 M2/M3）。

> 说明：`01-PRD.md`～`07-Roadmap.md` 明确是需求基线与拟定方案，不是实现验收证据。本报告只把代码实际行为与这些文档的能力声明做对照，不把文档里的 P0/P1 直接当作“应已完成”。

> 版本提示：本文是 2026-12-01 的审查快照，文中 `user_version=17` 指审查时状态。随后 FR-001 生命周期改动将 schema 提升到 v18，M12 Webhook 创建者 provenance 提升到 v19，取消语义与 lifecycle CHECK 重建又提升到 v20，M9 审计保留策略提升到 v21，FR-031 独立验收器提升到 v22；当前实现状态与证据以 `08-Implementation-Status.md` 为准。

**修复进展（2026-12-01 晚，共四轮 + 取消增量 + Minor 批次）。**

第一轮：C1、C2、M1、M4、M5 已修并补回归测试。

第二轮：M2（作用域 + 读角色裁剪）、M3（创建侧拒绝 + 工作台锁定）、M6（SSH 握手 deadline + 有锁 buffer）、M7（panic 收敛为失败终态）、M8（verifier/resolver 移出唯一连接的事务）、M10（按目标 actor 计配额 + 管理员轮换审计）、M11（pre-v14 provenance 回填/拒绝）已修，新增 10 项测试。

第三轮：M12（Webhook 创建者宿主账号生命周期）已修，schema v19；新增 `webhook_provenance_test.go` 4 项测试，含账号禁用后 HTTP 401、verifier 不占连接池、旧行失败关闭和 v18→v19 回填。

取消增量：FR-001 的“取消”按“终止并保留审计”落地，schema v20 扩 lifecycle CHECK；新增项目/工作区 cancel 路由，八个生命周期路由已进入 host allowlist，并由 `TestHostSessionLifecycleCommandsEndToEnd` 通过 `NewHostHTTPHandler` 做真实会话端到端验证（pause/resume/archive/cancel、非成员拒绝、取消幂等、消息留存、工作区级联）；`TestCommandCenterHostSessionIntegration` 进一步通过真实 Beego 路由、登录会话和 authz 验证取消级联与取消后 409 准入（2.91s）；级联任务取消、预算释放、running execution 终止、legacy 无 allocation 兼容与 v19→v20 迁移测试。取消轮重跑：8 项取消/host 路由专项（3.390s）、`internal/commandcenter` 全包（60.676s）、全仓（commandcenter 60.676s、routers 3.318s）、`-race`（205.863s / 13.959s）、前端 43 项均通过；55.284s / 53.175s / 169.128s 是新增端到端用例前的旧结果。

Minor 批次：m2（直接挂载 `NewHTTPHandler` 的 WebSocket 默认同源）、m3（REST 重复分页参数与 `null` 体拒绝）、m4（只有 UNIQUE 失败映射 `ErrBusy`）、m5（`CancelExecution` 提交后用 detached bounded context 读回）、m7（timeout 先比较再乘）、m10（A2A 拒绝时不持久化未授权 project）、m11（核对确认 A2A task ID 已含 actor 作用域）已落地。6 项定向测试 PASS（3.851s）；`internal/commandcenter` 61.896s；全仓退出码 0（commandcenter 62.176s、routers 9.248s）；当时 `-race` 191.894s / 14.031s；前端 43/43（446.85ms）。m5 没有断开时序的确定性测试。

Minor 收尾批次：m8（local adapter 同时记录 lexical root 与 `resolved_root`）、m9（Webhook 重试 re-arm 清空旧 action/target/response，finish 只从 `started` CAS）、m17（GitHub 事件头先过 allowlist）、m18（取消/拒绝后的任务不再接受新 artifact content）、m19（adapter health detail 对只读角色隐藏）、m20（文本拒绝控制字符，`storeTask` 区分缺失与版本冲突）已落地。m9 的代码在 M4 修复时已经具备 re-arm/CAS 行为，本批次补的是回归测试，不是新逻辑。专项 8 项 PASS（4.365s）；`internal/commandcenter` 63.110s；`routers` 9.074s；全仓 `go test ./... -count=1 -vet=off -tags skipCi -p 1` 退出码 0（commandcenter 57.483s、routers 3.316s）；`go vet ./internal/commandcenter`、`go build ./internal/commandcenter ./controllers ./routers` 通过；`-race` 分两包重跑（commandcenter 170.527s、routers 7.536s）通过。`TestAdapterRejectsSymlinkedRootAndEscapingProgram` 的符号链接分支在本机因 Windows 权限 SKIP，另有普通目录的 `resolved_root` 断言通过。

Minor 复核批次（文档关闭）：逐项对照当前工作树，确认 m1、m6、m12、m13、m14、m15、m16 的代码与测试已经存在，不再作为未修项。m1 已有 `MaxReplayStates`/`MaxGraphTasks`、游标与 `states_truncated`/`next_after`，由 `TestReplayStatesAndTaskGraphAreBoundedAndPaginated` 覆盖；m6 已改为 `ExecutionPage` 信封：`after` 用 execution id 解析创建秒，按 `(created_at, id)` 键集分页，截断时返回 `next_after` 与 `truncated`，由 `TestExecutionsPagePaginatesAndValidatesCursor` 覆盖 store 与 HTTP 两层；m12 的轮换路径在成功后立即把旧 token 标为 `revoked_at` 并写 `grace_until`，再后台重读服务端时钟，抽出的 `applyAccessTokenRotation` 由前端测试 `a successful rotation immediately revokes the old row and shows its grace deadline` 覆盖；m13–m15 的 501 分类、4 MiB 响应上限和 URL 限制同时存在于 TypeScript、Python SDK 与 Go client；m16 的 `checkedEvents` 已校验 protocol/sequence/event_id/trace_id/actor/type/task_id/task_version/state，且 `ProjectEvent` 本身不含 payload 字段。复核运行：当时前端 46/46、TypeScript SDK 22/22、Python SDK 31/31、Go `TestClientRejectsUnsafeURLsAndOversizedResponses` PASS；`tsc --noEmit` 通过；M9 收尾后前端为 52/52。m6 改造后重跑 `internal/commandcenter` 整包（60.245s）、`routers`（8.858s）、全仓（退出码 0）、`go vet`/`go build` 和分两包 `-race`（172.249s / 12.954s）均通过，详见文末测试记录。

仍未处理：无。**M9** 已按 180 天热保留/365 天 token 元数据策略在 schema v21 关闭；20 项 Minor 此前已全部关闭；2026-12-02 补充四项产品/运维边界收敛及 **FR-031 独立验收器（schema v22）**。当前状态适合内部预发/联调，仍不适合直接按“生产可用”合并：执行面与 HMAC 是否对外暴露，取决于 `commandCenterSecretsDir` 的部署配置。

验证与未验证项见文末“测试与验证记录”。

## Critical

### C1. 轮换宽限期中的旧令牌无法撤销，`revoke` 实际是 no-op（已修复）

- 位置：`internal/commandcenter/tokens.go:436-438`、`internal/commandcenter/tokens.go:131-139`、`web/src/pages/CommandCenterPage.tsx:1125`
- 证据：
  - `RevokeAccessToken` 在 `token.RevokedAt != 0` 时直接 `return token, nil`，不会把 `grace_until` 清零。
  - `AccessToken.Usable` 对 `RevokedAt != 0` 的令牌仍接受 `GraceUntil > now`。
  - UI 的 Revoke 按钮 `disabled={busy || Boolean(token.revoked_at)}`，轮换中的旧令牌正好是 `revoked_at != 0`。
- 影响：轮换后旧密钥在默认 60 秒、最大 300 秒内仍然可用。调用者以为已经撤销泄露的旧密钥，实际仍可认证；UI 又不给撤销入口。这是认证边界上的真实缺陷，不是显示问题。
- 修复：
  - `RevokeAccessToken` 对已撤销但仍在 grace 的令牌，也执行 `UPDATE cc_access_token SET revoked_at=?, grace_until=0 ...`；只在首次撤销时写 governance event，后续保持幂等。
  - UI 对 `inGrace` 状态开放 Revoke；撤销成功后用服务端返回记录更新本地列表。
  - 增加测试：轮换 `grace=120` → 撤销旧令牌 → `AuthenticateAccessToken(old)` 必须 `ErrDenied`，列表中的 `grace_until` 必须为 0。
- 落地与验证：已修改 `RevokeAccessToken`（撤销时同步 `grace_until=0`，保留首次 `revoked_at` 与 governance event）、`token_rotation_test.go` 的 `TestRevokeAccessTokenEndsRotationGrace`，以及工作台 `rotate()`/Revoke 按钮状态。`gofmt -l` 无输出；`go test ./internal/commandcenter -run 'TestAccessToken|TestRevokeAccessToken|TestMCPAudit' -count=1` 通过（`ok ... 5.810s`）。

### C2. Python SDK 跨域 302 会继续携带 `Authorization: Bearer ccpat_...`（已修复）

- 位置：`sdk/python/src/openagent_command_center/__init__.py:107-120`；TypeScript 对应位置 `sdk/typescript/src/index.ts:610-636`
- 证据：
  - Python 使用 `urllib.request.urlopen`，默认 `HTTPRedirectHandler` 会跟随 302，并把原请求头复制到新请求。
  - 本轮用本地两个端口实测：302 到另一个 `127.0.0.1` 端口后，目标仍收到 `Authorization: Bearer ccpat_secret`。
  - TypeScript 的 `fetch` 没有设置 `redirect`，默认 `follow`；本轮未实测 TypeScript 侧是否在所有运行时都保留 Authorization。
- 影响：只要服务端、反向代理或开放重定向返回 30x 到攻击者控制的地址，Bearer 令牌就会泄露。这是客户端凭据泄露，不是普通网络错误。
- 修复：
  - Python 使用自定义 `HTTPRedirectHandler` 或 `redirect=False`，只允许同 scheme/host/port 的重定向；跨源直接报错。
  - TypeScript 显式 `redirect: "manual"`，自行处理同源重定向；不要依赖运行时默认行为。
  - 两个 SDK 都增加“302 到不同 origin 不得携带 Authorization”的回归测试；同时拒绝 URL 中的 userinfo。
  - 可考虑除 loopback 外强制 `https`。
- 落地与验证：Python 改用 `_NO_REDIRECT_OPENER`（`HTTPRedirectHandler.redirect_request` 返回 `None`），3xx 作为失败返回；TypeScript `FetchLike` 增加 `redirect`，`once()` 固定 `redirect: "manual"`。Python 新增本地双端口 302 回归测试，目标站未收到 `Authorization`，全套 25/25 通过；TS 18/18 通过，SDK `tsc --noEmit` 通过。

## Major

### M1. GitHub/HMAC Webhook 的 delivery ID 不在签名范围内，可改头重放（已修复）

- 位置：`internal/commandcenter/webhook_http.go:225-232`、`internal/commandcenter/webhook_http.go:331-335`、`internal/commandcenter/webhook.go:159-172`、`internal/commandcenter/webhook.go:505-557`
- 证据：
  - `X-Command-Center-Delivery` / `X-GitHub-Delivery` 来自客户端请求头。
  - `verifyHMACSHA256` 只对 body 做 HMAC，不覆盖 delivery ID。
  - `beginWebhookDelivery` 以 `(tenant, project, webhook, delivery_id)` 去重，只对“同一 delivery ID + 不同 body”返回 409；没有按 `(webhook, body_hash)` 的全局去重。
  - `harness-collab` 协议路径会校验 header 与 body 里的 `idempotency_key` 一致（`webhook_http.go:258-260`），但 GitHub 路径没有等价约束。
- 影响：捕获一次合法 HMAC 请求后，只改 delivery ID、不改 body，就能绕过 delivery 去重。具体可利用面取决于 action：`message.send`（消息 ID 派生自 delivery ID）、`reopened` issue（task ID 派生自 delivery ID）以及 body 未带 `idempotency_key` 的 protocol `task.create` 会创建重复消息/任务；`opened` issue 和 CI run 使用固定 task ID，第二次通常得到 `ErrConflict` 而不是重复任务，但仍会留下新的 delivery 审计行并返回 409。当前生产未接 `SecretResolver`，HMAC 不可用；一旦接入，这应升级为 Critical。Bearer Webhook 的持有者也可以改 delivery ID 重复投递，虽然其本身已有创建权限，但幂等语义被破坏。
- 修复：
  - 对 HMAC 签名覆盖规范化后的 `deliveryID + "\n" + body`；或要求 delivery ID 由签名保护。
  - GitHub 无法签 header，至少对 side-effecting action 增加 `(webhook_id, body_hash, action)` 的短窗口去重；同一 body 换 delivery ID 应返回原结果或 409。
  - 增加“同 body 不同 delivery ID”测试。
- 落地与验证：协议 HMAC 改为 `command-center-v2\n{delivery_id}\n{body}`，GitHub 保持 body-only 签名；`beginWebhookDelivery` 增加 body hash/event type 冲突检测和“同一 body 换新 delivery ID 返回原回执”的全局去重。新增改 delivery header 必须 401、同 body 新 ID 返回同一响应的测试；Webhook 定向测试 6 项全部通过。

### M2. `SecretResolver` 没有 tenant/workspace 作用域，SSH adapter 可跨租户引用密钥（已修复）

- 位置：`internal/commandcenter/runtime_types.go`（`SecretScope` / `SecretResolver`）、`internal/commandcenter/secrets.go`、`internal/commandcenter/runtime_store.go:105-134`、`internal/commandcenter/webhook.go`（`Webhooks`）
- 原证据：
  - `Resolve(ctx, reference)` 没有 tenant/workspace 参数。
  - `RegisterAdapter` 只要求当前 workspace 的 `writePermission`，不校验 `CredentialRef` 是否属于当前 tenant/workspace。
  - `Adapters` 把 `credential_ref` 返回给包括 viewer 在内的读角色。
- 原影响：任一 workspace 的 operator 如果知道/猜到其他租户的 ref，就能注册指向自己服务器的 SSH adapter，健康检查时把对方密码发到自己的机器（跨租户凭据外送）。
- 落地与验证：
  - 接口改为 `Resolve(ctx, SecretScope{TenantID,WorkspaceID,ActorID}, reference)`；`DirectorySecretResolver` 固定从 `<root>/<tenant>/<workspace>/<ref>.json` 读取并做严格 JSON 解析，同一 ref 字符串在不同租户/工作区不会互相命中。
  - `Adapters` 改为 `workspaceRole` + `roleAllows(role, readPermission)`，对不具备 `writePermission` 的 viewer/reviewer 把 `adapter.CredentialRef` 置空；`Webhooks` 在 `requireProject(read)` 后按 workspace 角色同样清空 `CredentialRef`。
  - 新增 `TestCredentialRefHiddenFromReadRoles`：viewer 与 reviewer 读 adapter/webhook 列表时 `credential_ref` 为空，operator 仍可见。
- 残留：`SecretScope.ActorID` 只做绑定记录，`DirectorySecretResolver` 不做 per-actor ACL —— 同一 workspace 内任一 writer 仍可引用该 workspace 下任意 ref。跨租户外送已被路径隔离阻断，per-actor 精细授权仍是后续工作。

### M3. 生产装配依赖 `commandCenterSecretsDir`，未配置时 HMAC Webhook 永不可用（已缓解）

- 位置：`controllers/commandcenter.go:60-71`、`conf/app.conf:15`、`internal/commandcenter/webhook.go`（`CreateWebhook` 的 `WebhookAuthHMAC` 分支）、`internal/commandcenter/http.go`（`writeStoreError`）、`web/src/pages/CommandCenterPage.tsx`（`WebhookPanel`）
- 现状：
  - 装配侧已改为：配置了 `commandCenterSecretsDir` 就走 `NewDirectorySecretResolver` + `OpenWithSecrets`，未配置则 resolver 为 nil，SSH/HMAC fail closed。
  - `conf/app.conf` 默认为空，因此默认部署仍无 secret store —— 这是有意的“默认不暴露能力”，但需要在部署文档里说清。
- 落地与验证：
  - `CreateWebhook` 在 `s.secrets == nil` 时直接拒绝 HMAC 创建，返回新哨兵 `ErrSecretStoreUnavailable`，`writeStoreError` 映射 `409 secret_store_unavailable`。不再存下“只能 503”的 webhook 记录。
  - 工作台 `WebhookPanel` 捕获该 code 后锁定 HMAC 选项、回退到 bearer，并提示“当前主机未配置密钥目录，HMAC Webhook 不可用”。
  - `TestHMACWebhookRequiresSecretStore` 断言无 resolver 时创建被拒；`TestWebhookHMACAndCreatorRevocation` 证明有 resolver 时 HMAC 路径不受影响。
- 残留：启动自检与能力位已于 2026-12-02 补齐：`controllers/commandcenter.go` 在未配置 `commandCenterSecretsDir` 时输出 `logs.Warn`，`GET /v1/capabilities`（`TestHostCapabilitiesReportsSecretStore`）暴露 `secret_store` 能力位，工作台加载即锁定 HMAC；`conf/app.conf` 默认值仍保持为空。

### M4. Webhook 业务写入已提交后，`finishWebhookDelivery` 用请求 context，且没有 CAS/RowsAffected（已修复）

- 位置：`internal/commandcenter/webhook_http.go:151`、`internal/commandcenter/webhook_http.go:157`、`internal/commandcenter/webhook_http.go:161`、`internal/commandcenter/webhook.go:559-570`
- 证据：
  - 三个 finish 调用都使用 `r.Context()`。
  - `finishWebhookDelivery` 直接 `UPDATE ... WHERE tenant_id=? AND sequence=?`，没有 `context.WithoutCancel`、没有 `RowsAffected` 检查、没有 `outcome='started'` 的状态 CAS。
- 影响：`CreateTask`/`SendMessage` 已经提交后客户端断开，finish 失败，delivery 永久停在 `started`；后续同 delivery 重试一直 409，而任务/消息已经产生但没有回执。并发/延迟 finish 还可能覆盖重试结果。
- 修复：
  - finish 使用 `context.WithoutCancel(r.Context())` + 短超时（例如 5s）。
  - `UPDATE ... WHERE tenant_id=? AND sequence=? AND outcome='started'`，检查 `RowsAffected()==1`；失败时记录并对账。
  - 重试 re-arm 时清空旧 `action/target_id/response`，避免脏字段。
- 落地与验证：`finishWebhookDelivery` 使用 `context.WithoutCancel` + 5s timeout，`UPDATE ... AND outcome='started'` 并检查 `RowsAffected`；已是终态时幂等返回。新增取消后的 finalize 测试，确认 delivery 仍落入 `ok` 且二次 finalize 不报错。

### M5. GitHub issue / CI task ID 没有 repo 或 webhook 作用域，跨仓库会冲突（已修复）

- 位置：`internal/commandcenter/webhook_http.go:375`、`internal/commandcenter/webhook_http.go:458`
- 证据：
  - opened issue 使用 `gh-issue-<number>`；issue number 只在单个 repo 内唯一。
  - CI 使用 `ci-run-<runID>`；没有 repo/event 类型；workflow_run 与 check_run 的 ID 也不保证同一序列。
- 影响：同一 project 挂两个 repo 的 webhook 时，两个 repo 的 issue #1 生成同一个 task ID，第二次 `CreateTask` 返回 `ErrConflict`，事件被丢弃；CI run 同理。
- 修复：`gh-issue-<hash(hookID, repo, number)>`，CI 使用 `hash(hookID, repo, ghEvent, runID)`，或统一复用 `derivedWebhookTaskID(hook.ID, deliveryID)` 并对 reopened/edit 做稳定映射。
- 增加多 repo 同编号测试。
- 落地与验证：opened issue 与 CI failure 的 task ID 改为 `prefix-<sha256("repo:"+repoScope)[:8]>-<number>`；repo 为空时用 `webhook:<id>` 作用域。新增 `TestGitHubWebhookTaskIDsAreRepositoryScoped`，同 repo 稳定、不同 repo 不冲突；routers 集成测试改为解析响应 `target_id` 后再读取 A2A task。

### M6. SSH 握手没有连接 deadline；stdout/stderr 共用无锁 buffer（已修复）

- 位置：`internal/commandcenter/runtime_ssh.go:36-68`、`internal/commandcenter/runtime_ssh.go:121-123`、`internal/commandcenter/runtime_local.go:267-280`
- 证据：
  - `net.Dialer.DialContext` 只约束 TCP 建连；随后直接 `ssh.NewClientConn`，没有 `conn.SetDeadline`。`ssh.ClientConfig.Timeout` 只对 `ssh.Dial` 的 TCP 建连有意义，不能中断 SSH 握手。
  - `session.Stdout, session.Stderr = output, output`，而 `boundedBuffer.Write` 直接写 `bytes.Buffer`/`truncated`，没有 mutex。
- 影响：对端接受 TCP 但不完成 SSH 握手时，健康检查（8s ctx）和执行（30s ctx）都无法中断，长期占用 goroutine。stdout/stderr 可能并发写同一个 buffer，产生 data race、输出损坏或 `bytes.Buffer` 并发写 panic。当前 SSH 未启用，属 latent；启用后为 Major。
- 落地与验证：
  - `dialSSH` 在 `DialContext` 成功后 `conn.SetDeadline`（取 `now+5s` 与 ctx deadline 中较早者），`ssh.NewClientConn` 成功立即 `SetDeadline(time.Time{})` 清除；握手失败关闭底层连接。
  - `boundedBuffer` 加 `sync.Mutex`，`Write`/`String` 互斥，新增 `Truncated() bool` 访问器；`runtime_local.go:375` 与 `runtime_ssh.go:127/133/159` 的裸字段读取全部改为 `Truncated()`。
  - `TestSSHHandshakeHonoursContextDeadline`：本机 listener 接受 TCP 但从不发版本串，ctx 300ms，断言返回 `SSH handshake` 错误且耗时 <3s。`TestBoundedBufferConcurrentWritersStayBounded`：8 goroutine × 100 次写，断言缓冲区不超 1024 字节且 `Truncated()` 为真。
- 残留：`-race` 复跑受本机工具链限制（见“测试与验证记录”）。

### M7. 执行 goroutine panic 后不会写终态，任务永久 `ErrBusy`（已修复）

- 位置：`internal/commandcenter/runtime_store.go:314-315`、`internal/commandcenter/runtime_local.go:56-107`
- 证据：`Execute` 直接调用 `runPlan`，`runPlan` 没有 `defer recover`。net/http 会 recover handler panic，但 `finishExecution` 不会执行。
- 影响：任何 runner panic（当前代码或未来 adapter）都会留下 `cc_execution.state=running`；`cc_execution_active` 的 partial unique 让该 task 之后所有执行返回 `ErrBusy`，只能人工 `CancelExecution`。
- 落地与验证：抽出 `runGuarded(started time.Time, run func() executionOutcome) executionOutcome`，`defer recover()` 把 panic 收敛为 `{State: ExecutionFailed, ExitCode: -1, Duration: time.Since(started), Error: boundedError(...)}`；`runPlan` 改为命名返回值，内部各分支由赋值改成 `return`（`return runLocal/runSSH/runRemote`），保证 `finishExecution` 一定写终态。`TestRunGuardedConvertsPanicToFailedOutcome` 注入 panic 并断言得到 `ExecutionFailed`。

### M8. 外部回调在 SQLite 事务内执行，而连接池只有 1 条连接（已修复）

- 位置：`internal/commandcenter/tokens.go:578-613`、`internal/commandcenter/webhook.go:430-495`（`Resolve` 在 473）、`internal/commandcenter/store.go:82`
- 证据：`AuthenticateAccessToken` 先 `BeginTx`，再调用 `s.actorVerifier`；Webhook HMAC 认证在事务内调用 `s.secrets.Resolve`。`store.go` 设置 `db.SetMaxOpenConns(1)`。
- 影响：host 账号查询或 KMS/网络 resolver 慢时，整个 Command Center 的数据库操作被串行阻塞；如果 verifier 反向访问同一个 Command Center 数据库，还存在死锁风险。这不是正确性错误，但会放大成全局可用性问题。
- 落地与验证：
  - `AuthenticateAccessToken`：新增 `rowQueryer` 接口与 `readAccessTokenByHash`，先在 `s.db`（无事务）读令牌并判 `Usable`，再调用 `s.actorVerifier`（不持连接），最后开短事务重读 `expires_at/revoked_at/grace_until` 与先前快照比对（不一致即 `ErrDenied`，覆盖校验期间被撤销/轮换/过期）、复核 `workspaceRole`、更新 `last_used_at`、提交。
  - `authenticateWebhook`：改为 `s.db.QueryRowContext` 读 webhook 行 → 校验 enabled/actions/bearer/HMAC（`s.secrets.Resolve` 在事务外）→ 短事务 `requireProject(writePermission)` + 条件 `UPDATE cc_webhook SET last_delivery_at=? WHERE ... AND enabled=1` 并检查 `RowsAffected()==1`（并发禁用即 `ErrDenied`）→ 提交。
  - `TestVerifierRunsOutsideThePooledConnection` 与 `TestWebhookSecretResolvedOutsideThePooledConnection`：在 verifier/resolver 内部用 300ms ctx 对同一库执行 `SELECT 1`，外面 5s 超时判死锁；两者通过，证明回调期间连接池不再被占用。
- 残留：resolver/verifier 本身仍未做有界缓存，慢调用只会拖慢单个请求而不再拖住全局。

### M9. `cc_mcp_call` 与有审计引用的 token 元数据无限增长（已修复，schema v21）

- 位置：`internal/commandcenter/tokens.go`、`internal/commandcenter/audit_retention.go`、`internal/commandcenter/schema.go`
- 证据：每次 MCP/A2A 调用都 `INSERT cc_mcp_call`；原 `pruneAccessTokenHistory` 通过 `NOT EXISTS cc_mcp_call` 保留所有有审计的 token；`MaxMCPAuditRows=500` 只是分页上限。
- 影响：长期运行后 `cc_mcp_call` 和 `cc_access_token` 元数据无界增长；审计导出越来越慢，SQLite 文件和备份持续膨胀。
- 修复：
  - schema v21 新增 `cc_mcp_call_archive`（含 `token_hint`、`archived_at` 与 workspace/token 索引），不改动现有 `cc_mcp_call` 行；迁移本身不删除审计。
  - `pruneAudit` 把超过 180 天的 `cc_mcp_call` 按 1000 行一批复制到归档表后再从热表删除，避免一次性长事务和静默丢失证据。
  - token 元数据超过 365 天、已撤销或过期、且不再被热审计行引用时删除；create/revoke/rotate 路径的 `pruneAccessTokenHistory` 使用同一时间窗，`MaxAccessTokenHistory` 只限制管理列表。归档行保留 `token_hint`，冷证据仍可读。
  - `beginMCPCall` 触发受 24 小时节流的一次保留任务；失败会清空节流标记，下次调用重试。没有新增 HTTP 删除接口。
  - `TestAuditRetentionArchivesOldCallsAndPrunesTokens` 覆盖归档、token 保留/删除、token hint 与幂等；`TestAccessTokenHistoryPruningKeepsCurrentAndAudited` 覆盖 365 天内已撤销 token 不因条数被删；`TestAuditRetentionSchemaMigratesFromVersion20` 覆盖 v20→v21 建表且保留原有调用行。
- 残留：归档表冷存储搬迁原语已于 2026-12-02 补齐（`MCPCallArchive`、`PurgeMCPCallArchive`、`ccctl audit-archive-export`/`purge` 与对应 HTTP 路由，见 `TestMCPCallArchiveExportAndVerifiedPurge`）：平台仍不自动删档，仅在核对 `through_sequence + expected_count + export_digest` 后受控清理已导出冷归档。

### M10. Owner 可轮换他人令牌：会铸造“以他人身份认证”的 secret，且 per-actor 配额按调用者计算（已修复）

- 位置：`internal/commandcenter/tokens.go:489-491`、`internal/commandcenter/tokens.go:512-517`、`internal/commandcenter/README.md:255`
- 证据：
  - 非本人 token 只要求 `requireWorkspaceOwner`，replacement 的 `ActorID` 仍是旧 actor，secret 返回给 owner。
  - `mine` 配额查询使用 `p.ActorID`（调用者），不是 `old.ActorID`（目标 actor）。
- 影响：这是 README 明确允许的管理员能力，不是隐藏 bug；但它与 `CreateAccessToken` 注释“token acts as its creator, never minted for someone else”冲突，owner 可以获得一个以其他成员身份通过认证的令牌，审计归因会落在被冒充者身上。并且当目标 actor 已有 5 个令牌时，owner 轮换仍可能成功，突破 per-actor 上限。
- 落地与验证：
  - 配额统计 SQL 的参数由 `p.ActorID` 改为 `old.ActorID`：目标成员已有 5 个令牌时，owner 轮换也返回 `ErrTokenLimit`。`TestRotateQuotaCountsTargetActor` 覆盖。
  - 管理员轮换（`old.ActorID != p.ActorID`）额外写 `access_token.rotated_by_admin` governance event，detail 含 `actor_id / rotated_by / rotated_from`，让“谁为谁铸造”在审计上不再落在被冒充者名下。
- 残留：owner 铸造他人令牌的能力按 README 管理语义保留；已于 2026-12-02 在工作台 `TokenPanel` 补齐“将以该成员身份签发与认证”的警告及勾选二次确认（`isAdminTokenRotation`）。

### M11. 轮换继承旧 token 的 host provenance，但不校验/回填（已修复）

- 位置：`internal/commandcenter/tokens.go:471`、`internal/commandcenter/tokens.go:527-539`
- 证据：`RotateAccessToken` 只校验当前调用者 `p` 的 Host 字段，replacement 直接复制 `old.HostProvider/HostSubject/HostName`。v14 之前创建的旧 token 这些字段为空。
- 影响：已安装 verifier 后，pre-v14 旧 token 本身 fail closed；调用者通过当前会话轮换它，拿到看似成功的新 secret，但 replacement 仍为空 provenance，之后永远认证失败。升级路径上会产生“死令牌”。
- 落地与验证：replacement 构造后，若 `s.actorVerifier != nil` 且 `old.HostProvider/HostSubject/HostName` 任一不合法：
  - 本人轮换（`old.ActorID == p.ActorID`）→ 用调用者 `p.Host*` 回填，不再产生“死令牌”。
  - 管理员轮换（`old.ActorID != p.ActorID`）→ 返回新哨兵 `ErrProvenanceRequired`，`writeStoreError` 映射 `409 token_provenance_required`，提示改用“本人重新创建”。
  - `TestRotateAdoptsCallerProvenanceForLegacyToken`、`TestRotateAdminRejectsLegacyTokenWithoutProvenance` 覆盖两条分支。

### M12. Webhook 创建者生命周期只查成员表，不查 host 账号状态（已修复，schema v19）

- 位置：`internal/commandcenter/webhook.go`（`authenticateWebhook`）
- 证据：`authenticateWebhook` 构造 `Principal{TenantID, ActorID: w.CreatedBy, Kind: Human}`，只调用 `requireProject(... writePermission)`；没有像 access token 那样调用 `actorVerifier`，也没有在 webhook 表存创建者 host provenance。
- 影响：创建者被禁用/删除但 workspace membership 还在时，其 Webhook 仍能创建 task/message。与“账号禁用立即让令牌失效”的安全语义不一致。
- 落地与验证（2026-12-01，schema v19）：
  - `cc_webhook` 增加 `creator_host_provider`、`creator_host_subject`、`creator_host_name`；迁移从创建者最近一份 `cc_access_token` 的宿主 provenance 回填，找不到则留空。
  - `CreateWebhook` 在配置 `actorVerifier` 时要求创建者携带合法宿主身份；`authenticateWebhook` 在 bearer/HMAC 校验后、写事务前调用 verifier，账号禁用/删除立即 `ErrDenied`（HTTP 401）。verifier 在事务外执行，不占单连接池。
  - 无法回填 provenance 的旧 Webhook 在配置 verifier 后失败关闭，需重新创建。
  - `webhook_provenance_test.go` 覆盖：创建准入、账号禁用后 HTTP 401、verifier 不占连接池、旧行失败关闭、v18→v19 回填；专项 4 项通过（1.911s），`internal/commandcenter` 全包通过（52.494s）。

## Minor

### m1. Replay `states` 与 `TaskGraph` 无上限（已修复）

- 位置：`internal/commandcenter/replay.go:29-30`、`internal/commandcenter/replay.go:214-248`、`internal/commandcenter/store.go:1191-1230`
- 影响：项目 task 很多时，回放状态快照和任务图一次读全量，内存/响应无界；MCP `project.graph`、A2A replay、REST replay 都可触发。Human + read，风险有限，但应加分页或项目 task 上限。
- 修复：`replayStates` 使用 `stateAfter` 键集游标 + `MaxReplayStates=1000`，多读一行检测截断并返回 `states_truncated`/`next_state_after`；`TaskGraphPage` 用 `after` + `MaxGraphTasks`，同样返回 `truncated`/`next_after`。`TestReplayStatesAndTaskGraphAreBoundedAndPaginated` 覆盖两页任务图、游标推进、依赖边归属和 states 截断。

### m2. `stream.go` 的 `CheckOrigin` 恒 true，且 `NewHTTPHandler` 直接注册了 stream（已修复）

- 位置：`internal/commandcenter/stream.go`、`internal/commandcenter/http.go`
- 影响：如果第三方把导出的 `NewHTTPHandler` 直接挂到生产 mux，并且认证依赖 cookie，就存在 CSWSH。`NewHostHTTPHandler` 有同源检查，当前宿主路径安全；这是 latent。
- 修复：`NewHTTPHandler` 的 WebSocket 升级默认使用 `allowedHostOrigin` 同源检查；`NewHostHTTPHandler` 在外层 public-origin/fetch-site 检查通过后，才显式关闭内层检查，避免 TLS 终止代理被误拒。`TestEventStreamOriginCheck` 覆盖跨源 403 与同源升级。

### m3. REST 的 `page` 不拒绝重复 query，`decode` 接受 `null`（已修复）

- 位置：`internal/commandcenter/http.go`
- 影响：`?after=1&after=2` 静默取第一个；`null` body 解码成零值结构，部分端点可能把零值当合法输入。MCP 侧已经严格拒绝重复/`null`，REST 与其不一致。
- 修复：`page` 拒绝重复 `after`/`limit`；`decode` 先读取并拒绝空体与 `null`，再做 `DisallowUnknownFields` 和尾随 JSON 检查。`TestHTTPContract` 增加重复 query 断言，`TestDecodeRejectsNullAndEmptyBodies` 覆盖空体/`null`。

### m4. `isUniqueViolation` 把所有 `constraint failed` 都映射成 `ErrBusy`（已修复）

- 位置：`internal/commandcenter/runtime_store.go`
- 影响：SQLite 的 FK/NOT NULL/CHECK 失败也可能包含 `constraint failed`，会被误报成“已有执行”（409 `execution_busy`），掩盖真实数据错误。
- 修复：只匹配 `UNIQUE constraint` / `constraint failed: unique`，不再匹配泛化的 `constraint failed`。`TestIsUniqueViolationOnlyMatchesUniqueness` 覆盖 UNIQUE、FK、CHECK、NOT NULL 四类文本。

### m5. `CancelExecution` 在取消已提交后用请求 ctx 读回（已修复）

- 位置：`internal/commandcenter/runtime_store.go`
- 影响：取消已经提交、执行已终止，但客户端断开导致最后 `readTx` 失败，API 返回错误；调用者会误以为取消未生效。
- 修复：提交后用 `context.WithoutCancel(ctx)` 加 5 秒超时读回，客户端断开不再把已提交的取消报成失败。该时序没有单独的确定性测试；现有 `CancelExecution` 正常路径测试继续通过。

### m6. `Executions` 固定 `LIMIT 200` 且无分页（已修复）

- 位置：`internal/commandcenter/runtime_store.go:656-701`、`internal/commandcenter/http.go:528-532`
- 影响：超过 200 条历史执行不可见，UI/API 没有 `next` 游标。
- 修复：`ExecutionsPage` 用 `after` execution id 解析出 `created_at`，以 `(created_at, id)` 复合键集分页，多取一行检测截断；`limit` 默认 200、上限 200。响应改为 `ExecutionPage` 信封：`executions`、`truncated`、`next_after`（最后一条 execution id）。REST 路由直接返回该信封，`Executions` 保留为默认首页的 `[]Execution` 兼容入口。`TestExecutionsPagePaginatesAndValidatesCursor` 覆盖两页推进、游标缺失 404、非法 limit，并通过真实 HTTP handler 断言信封字段。

### m7. `TimeoutSeconds` 先乘后校验，可能溢出绕过 120s 上限（已修复）

- 位置：`internal/commandcenter/runtime_types.go`
- 影响：极大的 `TimeoutSeconds` 在 `time.Duration` 乘法中溢出，可能变成小正数/负数；负数会被拒绝，小正数会被接受，结果是“立即超时”而不是长执行。不会造成超长执行，但输入校验不严谨。
- 修复：先把秒数与 `maxExecutionTimeout/time.Second` 比较，再转换为 `time.Duration`。`TestExecutionTimeoutBoundRejectsTooLong` 增加 `1<<62` 溢出用例。

### m8. 本地 adapter 存储 `filepath.Clean(root)`，但校验用 `EvalSymlinks(root)`（已修复）

- 位置：`internal/commandcenter/runtime_types.go:215-234`
- 影响：root 是符号链接时，展示/存储路径与实际解析路径不一致；执行时 `secureLocalProgram` 会再次解析，安全边界未被绕过，但审计和 UI 显示的 root 可能误导。
- 修复：`LocalAdapterConfig` 增加 `resolved_root`；注册时保留调用者声明的 lexical `root`（否则已声明的 program 前缀校验会失效），同时记录 `EvalSymlinks` 后的真实路径。执行路径仍每次重新解析，安全边界不变。`TestAdapterRegistrationValidationAndIsolation` 断言普通目录的 `resolved_root` 已记录；`TestAdapterRejectsSymlinkedRootAndEscapingProgram` 的符号链接分支在本机因 Windows 权限 SKIP。

### m9. Webhook 重试 re-arm 不清旧字段，finish 无状态 CAS（已核对并补测试）

- 位置：`internal/commandcenter/webhook.go:529-536`、`internal/commandcenter/webhook.go:559-570`
- 影响：失败 delivery 重新置 `started` 时保留旧 `action/target_id/response`；并发/延迟 finish 可能覆盖重试结果。与 M4 同根因。
- 修复：核对确认 M4 修复已经包含 `UPDATE ... SET outcome='started',error_code='',action='',target_id='',response=''` 和 `finish ... WHERE outcome='started'` 的 CAS；本批次新增 `TestWebhookDeliveryRetryRearmsAndLateFinishCannotOverwrite`，覆盖失败后同 delivery 重试清空旧字段、旧响应，以及延迟 finish 不覆盖已终态结果。没有新增生产代码。

### m10. A2A 在 project 校验前把原始 `in.Project` 写入审计（已修复）

- 位置：`internal/commandcenter/a2a.go`
- 影响：任何持有 token 的调用者都可以把任意字符串写进 `cc_mcp_call.project_id`，污染审计/放大行宽；MCP 侧已经改为 guard 后再审计，A2A 未对齐。
- 修复：先做 idempotency key 和 `projectInTokenWorkspace` 校验，拒绝时用空 project 写审计行；只有通过 guard 的 project 才进入 `beginMCPCall`。`TestA2ARejectedProjectIsNotPersistedInAudit` 覆盖 404、`project_id` 为空且 outcome 为 `not_found`。

### m11. A2A 派生 task ID 只含 idempotency key（已修复）

- 位置：`internal/commandcenter/a2a.go`
- 影响：同一 project 内不同 actor 使用相同 idem key 会生成同一个 task ID，第二个请求 `ErrConflict`。MCP 已把 tenant/project/actor 纳入派生，A2A 未对齐。
- 修复：`derivedA2ATaskID` 已包含 tenant、actor、actor kind、project 和 idem key；`TestA2ACreateTaskIsIdempotentAcrossActors` 覆盖两个 actor 使用同一 key 各自创建成功且 replay 稳定。

### m12. 轮换成功后 UI 只 upsert 新 token，不更新旧 token 的撤销/宽限状态（已修复）

- 位置：`web/src/pages/CommandCenterPage.tsx:1336-1349`、`web/src/lib/command-center.ts:83-93`
- 影响：旧 token 在刷新前仍显示 Active，刷新后才变 Rotating；Revoke 按钮又因 `revoked_at` 被禁用。与 C1 同根因，但即使服务端修好，UI 也需要刷新才能看到旧 token 的 grace 截止时间。
- 修复：轮换成功后用 `applyAccessTokenRotation` 在同一状态更新中把旧 token 写为 `revoked_at=rotatedAt`、`grace_until=rotatedAt+graceSeconds`，再 upsert 新 token；随后后台 `load()` 用服务端时钟覆盖本地乐观值。`a successful rotation immediately revokes the old row and shows its grace deadline` 覆盖旧行撤销、宽限截止、替换行插入一次且不误改其他 token。

### m13. SDK 把 501 归为 `transient_transport`，会对永久“未实现”重试（已修复）

- 位置：`sdk/typescript/src/index.ts:259-267`、`sdk/python/src/openagent_command_center/__init__.py:208-223`
- 影响：501 是永久错误，幂等写请求会按 5xx 退避重试，浪费请求并放大延迟。
- 修复：501 单独映射为 `runtime_failure`，`retryable=false`（Python 为 `status==429 or (>=500 and !=501)`）。TypeScript `501 is classified as runtime_failure and never retried`、Python `test_501_is_runtime_failure_and_not_retried` 覆盖，且两套 SDK 的 429/5xx 重试测试继续通过。

### m14. SDK 响应体无上限；Go client 的 1 MiB `LimitReader` 静默截断（已修复）

- 位置：`sdk/typescript/src/index.ts:275`、`sdk/python/src/openagent_command_center/__init__.py:114`、`internal/commandcenter/client.go:52`、`internal/commandcenter/client.go:256-262`
- 影响：恶意/异常服务端可让客户端一次性读入超大响应，造成内存压力；Go client 截断后 JSON 解析失败，但错误信息不说明“响应超限”。
- 修复：TypeScript/Python 设 `MAX_RESPONSE_BYTES = 4 MiB`，TypeScript 先看 `content-length` 再流式累计并 cancel reader，Python 读 `limit+1` 后抛 `response_too_large`；Go client 用 `io.LimitReader(..., MaxClientResponseBytes+1)`，超限返回明确错误。TypeScript `oversized responses fail explicitly without silent truncation`、Python `test_oversized_response_fails_explicitly`、Go `TestClientRejectsUnsafeURLsAndOversizedResponses` 覆盖。

### m15. SDK 允许 `http` 和 URL userinfo（已修复）

- 位置：`sdk/typescript/src/index.ts:331`、`sdk/python/src/openagent_command_center/__init__.py:185`、`internal/commandcenter/client.go:35-42`
- 影响：非 loopback 的 `http` 会让 Bearer 明文过网；`https://user:pass@host` 会把 userinfo 带进请求/日志。当前本地开发需要 http，但生产应限制。
- 修复：两套 SDK 与 Go client 都拒绝 userinfo、query/fragment；除 `localhost`、`.localhost`、`127.0.0.0/8`、`::1` 等 loopback 外要求 `https`。TypeScript `baseUrl rejects userinfo and non-loopback http while allowing loopback http`、Python `test_base_url_rejects_userinfo_and_non_loopback_http`、Go `TestClientRejectsUnsafeURLsAndOversizedResponses` 覆盖。

### m16. 前端 `checkedEvents` 只校验 sequence/project/event_id，不校验事件类型和 payload（已修复）

- 位置：`web/src/backend/CommandCenterBackend.ts:81-101`、`web/src/lib/command-center.ts:201-213`
- 影响：同源代理/服务端返回畸形事件时，前端可能把未知 event_type、错误 task_id 或异常 payload 带入状态机；不是远程可利用漏洞，但削弱 fail-closed。
- 修复：`checkedEvents` 现在要求 `protocol_version === "1.0"`、正整数 `sequence`、非空 `event_id`/`trace_id`/`actor`、`created_at > 0`，`type` 匹配 `^[a-z0-9_.-]{1,100}$`；可选 `task_id` 走 `isValidIdentifier`，`task_version` 为非负安全整数，`state` 必须在 `validEventStates` 内或空串。`ProjectEvent` 本身不含 payload 字段，因此事件流没有可注入的 payload 形状。前端测试 `event validation rejects malformed event protocol, type, task_id or state` 覆盖 protocol、type、task_id、state 四类拒绝。

### m17. GitHub `X-GitHub-Event` 未做允许值校验（已修复）

- 位置：`internal/commandcenter/webhook_http.go:218-222`、`internal/commandcenter/webhook_http.go:331-336`
- 影响：事件类型来自未签名 header；虽然 switch 会拒绝未知值，但审计/event_type 会使用 sanitize 后的任意值。应视为不可信输入。
- 修复：`parseWebhookPayload` 在进入 GitHub 解析前先调用 `allowedGitHubEvent`，闭集为 `ping/issues/workflow_run/check_run`；`TestParseWebhookRejectsUnknownGitHubEvent` 覆盖 `deployment` 在解析前返回 `ErrInvalid`。原 switch 的兜底保留。

### m18. `AttachArtifactContent` 不校验 task 是否已取消/拒绝（已修复）

- 位置：`internal/commandcenter/artifact_content.go:47-95`
- 影响：任务取消后，提交者仍可为已有 artifact version 附着内容；内容不可变、需 hash 匹配，但产品语义上“取消后不再接受交付”可能被绕过。
- 修复：读取 task 后，`Cancelled`/`Rejected` 直接返回 `ErrLifecycle`，不写入内容；已有内容仍可读，幂等 receipt 重放仍走原路径。`TestArtifactContentCannotFollowCancellation` 覆盖取消后新 attach 被拒且 `cc_artifact_content` 无残留行。

### m19. `credential_ref` 与 adapter health detail 对读角色暴露（已修复）

- 位置：`internal/commandcenter/runtime_store.go`（`Adapters`）、`internal/commandcenter/webhook.go`（`Webhooks`）、`internal/commandcenter/runtime_store.go:192-196`（health detail）
- 影响：viewer 也能看到 `credential_ref`；adapter health detail 可能包含 resolver 错误文本。当前 ref 是不透明 ID，但结合 M2 会降低攻击门槛。
- 修复：`Adapters` 与 `Webhooks` 对不具备 `writePermission` 的角色把 `credential_ref` 置空；`Adapters` 同时把 `health_detail` 置空，只保留健康类别。`TestCredentialRefHiddenFromReadRoles` 与 `TestAdapterHealthFailsWhenProgramRemoved` 覆盖（后者断言 viewer 看到 `unhealthy` 但 detail 为空）。

### m20. `validText` 允许控制字符，`storeTask` 把 RowsAffected 0 一律当冲突（已修复）

- 位置：`internal/commandcenter/store.go:246`、`internal/commandcenter/store.go:552-564`
- 影响：title/objective/evidence 可写入 NUL 等控制字符；版本冲突与“行不存在”都返回 `ErrConflict`，调用者无法区分。
- 修复：`validText` 拒绝除 `\n`/`\r`/`\t` 外的 C0 控制字符和 DEL；`TestValidTextRejectsControlCharacters`、`TestCreateTaskRejectsControlCharacters` 覆盖。`storeTask` 在 `RowsAffected=0` 时再查任务是否存在，缺失返回 `ErrNotFound`，存在但版本不匹配才返回 `ErrConflict`；`TestStoreTaskDistinguishesMissingRowFromVersionConflict` 覆盖两条分支。

## 已核对为设计行为 / 非缺陷

以下项本轮复核后**不列为缺陷**，避免误报：

- README 当前是 **ten governed tools**，与 `mcp.go` 一致；“nine tools”是旧结论。
- 轮换在 workspace 20 / actor 5 满额时返回 409 `token_limit`，README 明确写了“rotation cannot bypass the 20/5 caps”；这是产品选择，不是 bug。需要注意的是 owner 轮换他人时的 per-actor 计数错误（见 M10）。
- Owner 可以轮换他人 token 是 README 和测试明确允许的行为（`token_rotation_test.go:96-101`）；本报告把它作为设计风险 M10，而不是“未实现的越权”。
- `RecoverExpired` 不清 `control_owner/control_lease` 不是可触发缺陷：`TakeControl` 只对 Claimed/Running 设 Handoff，`RecoverExpired` 对 Handoff 返回 ErrConflict；该路径不成立。
- `Notifications` 的 `COUNT` 包含 redacted/own/muted，而 `NotificationCount` 排除，这是“未读”与“提醒”两个语义；README 有说明，属于产品定义，不是计数 bug。
- `createAccessToken`/`rotateAccessToken` 响应缺少 `secret` 时前端返回空字符串，是幂等重放的有意行为；但建议服务端增加 `replayed` 标志，UI 区分“首次签发”和“重放”。
- Task filter heartbeat cursor 允许前进是设计行为：全局 cursor 跨过被过滤 task 的事件；当前 UI 未传 task 参数。
- 消息 `text` 与 structured `payload` 互斥，前端 `checkedMessages` 与后端一致，不是过度校验。
- `mergeEvents`/`mergeMessages`/`dependencyLayers` 的去重、脱敏墓碑、malformed/cycle 处理未发现明确缺陷。
- `ReplayPanel` 只读、独立分页、不推进 live subscription cursor，符合设计。

## 测试与验证记录

**修复前基线（本轮审查开始时）**：

- `go build ./...`
- `go vet ./internal/commandcenter/ ./routers/ ./controllers/`（当时仅既有 `controllers/experience.go`、`controllers/message_util.go` 的 non-constant format string）
- `go test ./internal/commandcenter ./routers -count=1`（53.517s / 3.533s）
- 前端 `tsc --noEmit`、ESLint、Node 44/44
- TypeScript SDK 16/16 + 严格 `tsc`
- Python SDK 19/19

**修复后复跑（2026-12-01）**：

- `gofmt -l` 对 `tokens.go`、`token_rotation_test.go`、`webhook.go`、`webhook_http.go`、`webhook_test.go`、`governance_test.go`、`routers/commandcenter_integration_test.go` 无输出。
- `go build ./...` 成功。
- `go vet ./internal/commandcenter/ ./routers/ ./controllers/` 成功（无输出）。
- `go test ./internal/commandcenter ./routers -count=1`：`ok ... 49.530s` / `ok ... 8.821s`（修复过程中另一次全量运行 53.641s / 3.572s，均通过）。
- Webhook 定向测试 6 项全部通过（含 HMAC 改 delivery 头 401、同 body 新 delivery 返回同一回执、repo 作用域 ID、取消后的 finalize）。
- `TestCommandCenterHostSessionIntegration` 通过（8.798s），其中 A2A task 读取改为解析 webhook 响应 `target_id`。
- C1 定向测试通过（含新增 `TestRevokeAccessTokenEndsRotationGrace`）。
- 定向 `-race`（mingw64-ucrt + `CGO_ENABLED=1`）：`go test -race ./internal/commandcenter -run 'TestWebhook|TestRevokeAccessTokenEndsRotationGrace|TestGitHubWebhook' -count=1` 通过（4.812s，无 race 报告）。
- 前端 `tsc --noEmit`、ESLint、Node 46/46 通过。
- TypeScript SDK 18/18 通过，`tsc -p sdk/typescript/tsconfig.json --noEmit` 通过。
- Python SDK 25/25 通过（含 302 目标站未收到 Authorization 的回归测试）。

**第二轮修复（M2/M3/M6/M7/M8/M10/M11，2026-12-01 16:00–17:10）**：

- `gofmt -l`：`runtime_local.go`、`runtime_ssh.go`、`runtime_hardening_test.go`、`tokens.go`、`webhook.go`、`runtime_store.go`、`types.go`、`http.go`、`tokens_admin_test.go` 均无输出。
- `go build ./...` 成功；`go vet ./internal/commandcenter/` 通过。
- `go test ./internal/commandcenter ./routers -count=1`：`ok ... 56.770s` / `ok ... 8.901s`（全量，含并发工作流的 memory/remote/observability 增量）。
- 新增 `internal/commandcenter/runtime_hardening_test.go`：`TestSSHHandshakeHonoursContextDeadline`、`TestRunGuardedConvertsPanicToFailedOutcome`、`TestBoundedBufferConcurrentWritersStayBounded`，3/3 PASS。
- 新增 `internal/commandcenter/tokens_admin_test.go`：`TestRotateAdoptsCallerProvenanceForLegacyToken`、`TestRotateAdminRejectsLegacyTokenWithoutProvenance`、`TestRotateQuotaCountsTargetActor`、`TestCredentialRefHiddenFromReadRoles`、`TestVerifierRunsOutsideThePooledConnection`、`TestWebhookSecretResolvedOutsideThePooledConnection`、`TestHMACWebhookRequiresSecretStore`，7/7 PASS。
- 前端 `tsc --noEmit`、`eslint src --ext .ts,.tsx` 无输出（含 `WebhookPanel` 的 HMAC 锁定与提示）。
- **`-race` 未跑成**：本机 `go test -race` 需要 cgo，`CGO_ENABLED=1` 时报 `cgo: C compiler "gcc" not found`；此前用过的 mingw64-ucrt 环境本轮不可用。并发相关的 `boundedBuffer` 改动因此只有功能测试（8 写者 × 100 次），没有 detector 背书。

- **`-race` 状态更新（17:35）**：mingw64-ucrt 的 `gcc` 已可用，`CGO_ENABLED=1`、`CC` 指向 `mingw64-ucrt\bin\gcc.exe` 后，26 个不变量测试组 `-race` 全部通过（见第三轮记录）。上面 16:00 那次“未跑成”只代表当时环境。

**第三轮（九条不变量覆盖补测，2026-12-01 17:20–17:50）**：

- 新增 `internal/commandcenter/invariants_test.go` 3 个命名测试：
  - `TestMockHarnessCannotGovernOrEscalate`：Mock 主体调用 `SetWorkspaceRole`、`CreateWorkspace`、`CreateProjectInWorkspace`、`CreateAgent`、`CreateTask`、`CreateAccessToken` 六个入口，全部返回 `ErrDenied`。
  - `TestTaskDependencyGraphIsCreateOnlyAndAcyclic`：自依赖/重复/缺失/跨项目依赖均被拒；用新 key 重建已有任务返回 `ErrConflict`，证明反向边无法写入；对 `TaskGraph` 返回的边集做 DFS 无环断言。
  - `TestReplayDoesNotReExecuteRuntimeWork`：先跑一次真实 local 执行，再用 `{}`、`{Task}`、`{Task, Through:3}` 三种参数回放；执行行数、ID、状态、完成时间、输出均不变。
- 26 个不变量测试单组复跑：26/26 PASS，`ok ... 18.031s`；同组 `-race` 26/26 PASS，`ok ... 35.906s`，无 `DATA RACE`。
- 整包 `go test ./internal/commandcenter -count=1`：`ok ... 56.770s`，0 FAIL。
- `06-Testing.md` §3 增加“不变量 → 命名测试 → 覆盖强度”矩阵；§9 改写“0 失败”表述，补上分母、SKIP 归属和“无测试文件不等于通过”。
- `docs/testing.md` §6 记录 26 个测试的复现命令与结果；`AGENTS.md` 附表登记九条 ★ 与 MockHarness 的证据（“验收器”行保持“进行中”，因为平台仍无独立验收器）。

**第四轮（补齐三个覆盖缺口，2026-12-01 20:00–20:35）**：

- 缺口 3（DAG）：`CreateTask` 增加写入前全图环检测。`dependencyCycle`（`store.go:874`）把已存边与本次写入边合并后做 DFS，命中环在插入任务和边之前返回 `ErrInvalid`（`store.go:609-620`）。新增 `TestDependencyCycleRejectedBeforeWrite`：直接向数据库写入一条 API 无法产生的反向边，验证“环存在时新建被拒 / 不落任何行 / 删掉坏边后恢复可写”三段。语义是 fail-closed：环存在期间该项目拒绝所有新建，避免损坏边被新任务继承。
- 缺口 9（回放）：测试 helper 增加 `append` 子命令；新增 `TestReplayDoesNotRunProgramsOrWriteFiles`，程序每次运行向工作区文件追加一行，执行一次后用三种参数回放，文件字节不变——从文件系统层证明回放没有再次执行命令。外部 Webhook 仍只能间接证明：Store 内没有出站发送器，做不了网络级断言。
- 缺口 4（验收器）：**已于 2026-12-02 补齐（schema v22）**。按确认方案实现组合门禁：`NewTask.Verifier` 持久化不可变规则（`RequireArtifactContent`、`MinArtifactBytes`、`RequiredEvidenceTerms`）及可选白名单 `AdapterCheck`；`VerifyTask` / `POST .../verify` 在长工作之外两阶段执行并写入不可变 `cc_verification_record`（含输出脱敏）；未通过当前 `(artifact_version, artifact_hash)` 验收时 `Review(approve=true)` 返回 `ErrVerification`（409 `verification_failed`）。见 `verifier_test.go` 四项测试与 `08-Implementation-Status.md` §3.7。
- 28 个不变量测试：28/28 PASS（`ok ... 19.203s`）；同组 `-race` 28/28 PASS（`ok ... 41.256s`，无 `DATA RACE`）。
- 整包 `go test ./internal/commandcenter -count=1`：`ok ... 59.579s`，0 FAIL。
- CI 同款门禁（`-tags skipCi` + `build.yml` 的 vet 白名单，52 个包）：退出码 0，26 `ok` / 26 `no test files` / 0 `FAIL` / 2 `SKIP`（均为 Windows 符号链接权限），356 个 `--- PASS`。日志 `.tmp-ci-gate-invariants.log`（63,264 bytes，SHA256 `433386A095DAA89F690FB826040325885DC14CC97DA5C3169D909172B7FEE936`）。
- 文档同步：`06-Testing.md` §3 的 DAG / 回放 / 验收器三行改写，§9 数字改为 356 PASS 与 28 个测试；`docs/testing.md` §6 补两个新测试、复跑结果和证据文件；`AGENTS.md` 附表 DAG 行转“完成”、回放行补新测试。

**仍未验证**：

- 完整 `go test -race ./internal/commandcenter ./routers`：只跑了 28 个不变量测试组的 `-race`（28/28 PASS，41.256s）；全包 `-race` 与 `routers -race` 未跑。
- 浏览器 WebSocket/SSE smoke
- 跨语言 SDK live E2E
- 真实 SSH / local 执行（特别是 Windows Job Object 受限账户、嵌套 Job）
- A2A 端到端
- TypeScript SDK 302 重定向在所有运行时下的实测（已用 `redirect: "manual"` 固定行为，并有类型/单测断言）
- 验收器：没有独立验收器，第 4 条只验证了人工 `Review` 门禁；补齐需要先定输入、判定规则和失败语义。
- 回放：文件级副作用已由 `TestReplayDoesNotRunProgramsOrWriteFiles` 覆盖；仍不做 OS 级系统调用跟踪，外部 Webhook 只能靠“无事件、无投递记录”间接证明。
- 依赖图：写入前检测只对“数据库中已存在的环”生效，正常路径走不到该分支；没有配套的坏边排查/修复工具，需要人工 SQL。

## 建议修复顺序

1. **C1（已完成）**：修 `RevokeAccessToken` 的 grace 清理 + UI 撤销入口 + 回归测试。
2. **C2（已完成）**：两个 SDK 禁用/限制跨源重定向，先修 Python，再补 TS 实测。
3. **M4/M5/M1（已完成）**：Webhook 回执可靠性、task ID 作用域、delivery ID 签名/去重；这三项决定 Webhook 是否能安全上线。
4. **M2/M3（已完成）**：SecretResolver 作用域与读角色裁剪；未配置 resolver 时创建侧直接拒绝，工作台锁定 HMAC。
5. **M6/M7/M8（已完成）**：SSH 握手 deadline、有锁输出缓冲、panic 收敛终态、verifier/resolver 移出唯一连接事务。
6. **M10/M11（已完成）**：配额按目标 actor、管理员轮换审计、pre-v14 provenance 回填/拒绝。
7. **M12（已完成，schema v19）**：`cc_webhook` 增加创建者 provenance，投递认证时查 host 账号。
8. **M9（已完成，schema v21）**：新增 `cc_mcp_call_archive`，180 天热保留、365 天 token 元数据保留，按批归档并保留 token hint。
9. **Minor（全部完成）**：m1（回放 states/TaskGraph 上限与游标）、m2（CSWSH latent）、m3（重复 query/`null`）、m4（约束误报）、m5（取消读回 ctx）、m6（`Executions` 分页信封）、m7（超时溢出）、m8（local root 展示）、m9（Webhook 重试 re-arm）、m10（A2A 审计污染）、m11（A2A task ID 作用域）、m12（前端轮换旧 token 状态）、m13（SDK 501 不重试）、m14（SDK/Go 响应上限）、m15（SDK URL 限制）、m16（前端事件校验）、m17（GitHub 事件 allowlist）、m18（取消后交付）、m19（健康详情读权限）、m20（控制字符/404 区分）均已修复或有回归测试。M9 已关闭，当前无未处理 Major/Minor。

## 总体判断

主路径完成度进一步提高：四轮修复后，2 个 Critical 与 12 个 Major 全部落地并有回归测试；20 项 Minor 此前已全部关闭（m1–m20），M9 已在 schema v21 关闭。

仍不建议按“生产可用增量”直接合并，理由如下：

- M12 已修（schema v19；当前 schema v21）—— Webhook 绑定创建者宿主账号，账号禁用/删除后投递立即 401；无法回填 provenance 的旧 Webhook 需重新创建。
- 执行面与 HMAC 是否可用完全取决于 `commandCenterSecretsDir` 是否配置，默认部署是关闭的；这属于能力声明而非缺陷，但必须在发布说明里写清。
- M9 已按 180 天热保留、365 天 token 元数据策略关闭（schema v21），并于 2026-12-02 补齐 `MCPCallArchive` / `PurgeMCPCallArchive` 与 `ccctl audit-archive-export`/`purge` 冷存储导出与游标校验清理原语（平台仍不自动删档）。
- FR-001 取消与生命周期边界已于 2026-12-02 收口：工作区归档允许其下包含 `cancelled` 项目（所有项目进入终态即可归档，已取消容器自身仍不转 `archived`）；单任务 `Cancel` 与 `AcknowledgeCancellation(acknowledged=true)` 同步终止 `running` execution 并 signal 停止进程；工作台已提供项目/工作区生命周期操作与 M3/M10 显式提示。

`-race` 分两包重跑通过：`go test -race ./internal/commandcenter -count=1 -tags skipCi -vet=off` 为 `ok`（170.527s），`go test -race ./routers -count=1 -tags skipCi -vet=off` 为 `ok`（7.536s），无 race 报告。此前一次把两包放在同一条命令里的运行跑满 11 分钟被 `go test` 默认超时杀掉，随后单独重跑未复现，保留为不稳定记录。全仓 `go test ./... -count=1 -vet=off -tags skipCi -p 1` 退出码 0（commandcenter 57.483s、routers 3.316s）；`internal/commandcenter` 单包 63.110s。Minor 复核批次：前端 46/46 PASS（约 395ms），TypeScript SDK 22/22，Python SDK 31/31，Go `TestClientRejectsUnsafeURLsAndOversizedResponses` PASS，`tsc --noEmit` 通过；`TestExecutionsPagePaginatesAndValidatesCursor` 在分页改造后单跑 PASS（4.665s）。m6 信封改造后最终回归：`internal/commandcenter` 整包 PASS（60.245s），`routers` PASS（8.858s），全仓退出码 0（commandcenter 57.487s、routers 3.269s），`go vet ./internal/commandcenter` 与 `go build ./internal/commandcenter ./controllers ./routers` 通过；`-race` 分两包重跑（本机 `CGO_ENABLED=1`，PATH 加 `C:\msys64\ucrt64\bin`）：commandcenter PASS（172.249s）、routers PASS（12.954s）。M9（schema v21）落地后的最终回归：`TestAuditRetentionArchivesOldCallsAndPrunesTokens` PASS（0.17s）、`TestAuditRetentionSchemaMigratesFromVersion20` PASS（0.11s）、`TestAccessTokenHistoryPruningKeepsCurrentAndAudited` PASS（1.12s）；全仓 `go test ./... -count=1 -vet=off -tags skipCi -p 1` 退出码 0（commandcenter 59.314s、routers 9.040s），`go vet ./internal/commandcenter`、`go build ./internal/commandcenter ./controllers ./routers` 通过；`-race` 分两包重跑（本机 `CGO_ENABLED=1`，PATH 加 `C:\msys64\ucrt64\bin`）：commandcenter PASS（224.783s）、routers PASS（13.291s），无 race 报告；前端 52/52 PASS（996.8ms），`tsc --noEmit` 通过，TypeScript SDK 22/22、Python SDK 31/31 通过。九条不变量的逐条测试映射与覆盖强度已写入 `06-Testing.md` §3，复现命令与结果见 `docs/testing.md` §6。
