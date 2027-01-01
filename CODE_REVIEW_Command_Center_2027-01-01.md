# Command Center 全局代码审查报告（2027-01-01，schema v44）

## 0. 范围、方法与限制

- **对象**：`34cfe090`（v28，2026-12-03，含上次 2026-12-02 全局审查的全部修复）→ `4b73d41a`（v44，当前 HEAD），共 103 个提交。覆盖 ADR-0038 M1–M4（预算/异议/上下文/知识库）、v33 租户策略与组织学习、v34 团队矩阵、v35 跨 Harness 交接、v36–v38 终止确认与迁移修复、自动恢复、恢复证据诊断、FR-005 只读 IDE Workspace、零依赖桌面端（`cmd/cc-desktop`）与 Web/协议面增量。
- **规模**：Go 143 个文件变更，+32,105 / −728 行（其中 70 个新增文件）；`web/src` 12 个文件 +3,221 / −220 行。
- **方法**：直接阅读源码并用 Grep 交叉核对调用链；每条结论附文件与行号。基线命令实跑（见 §1）。
- **未逐行审查**（只核查了与其余改动的接口）：`runtime_ssh.go`、`runtime_remote.go`、`runtime_process*.go`、`runtime_local.go`、`runtime_store.go`、`secrets.go`、`subscriptions/accounting` 内部、`mcp.go` / `a2a.go` / `client.go` 全量增量、`benchmark/`、`tools/`、`util/` 上游改动。Web 的 3,221 行增量仅做了危险 API / 存储敏感点模式扫描，未逐行审阅 UI 逻辑。
- **race 检测**：Windows 本机不可用（历史 ThreadSanitizer 报错），本轮未实跑。

## 1. 基线验证（本日 14:21–14:33 实跑）

| 命令 | 结果 |
|---|---|
| `go build ./...` | 退出 0（29.8s） |
| `go vet ./internal/commandcenter/... ./cmd/cc-desktop/... ./routers/` | 退出 0，无输出 |
| `gofmt -l internal/commandcenter cmd/cc-desktop` | 无输出（格式干净） |
| `go test -tags skipCi -count=1 ./internal/commandcenter/` | **ok 271.658s** |
| `go test -tags skipCi -count=1 ./routers/` | **ok 5.962s** |
| `go test -tags skipCi -count=1 ./cmd/cc-desktop/` | **ok 20.368s** |

**总体结论**：未发现 Critical 或 Major 级缺陷。九条 ★ 不变量在新代码中全部保持并有对应实现点；`replay.go`、`control.go`、`fixtures_test.go`（MockHarness 十类场景）在本范围内未被改动，回放只读与单写者会话控制的基础未受影响。共确认 4 个 Minor 观察项（均不阻塞发布）。

---

## 2. 重点模块审查结论（附证据）

### 2.1 ADR-0038 M1 预算耗尽（`task_budget.go`）

- `IncreaseTaskBudget`（`task_budget.go:30-112`）：`authorize(p, Human)` + `requireOwner` 双重门禁；乐观版本 `t.Version != in.Version` 显式 `ErrConflict`（L53）；状态白名单仅活动态可增额（L56-60）；人工接管期间非控制者拒绝（L61-63）；`in.Delta > math.MaxInt64-t.Budget` 溢出前置拒绝（L64）；预算增量、账本 `changeBudget`、allocation 更新、事件与幂等回执全部在同一 `mutate` 事务（L89-111）。**符合 ADR-0038 M1"仅 owner 可增额、不推进状态"。**

### 2.2 ADR-0038 M2 异议（`objections.go` + `messages.go`）

- `objection.raise` 是消息类型，发送路径校验绑定：`checkObjectionBinding`（`objections.go:224-262`）验证目标决定存在于所声称的任务版本（review/revision/reassignment/cancel_requested 四类查询），上限 `MaxTaskObjections=5` 只计未脱敏消息。发送无任何状态副作用。
- 人工裁决 `DisposeObjection`（L287-328）：`authorize(p, Human)`，workspace write/review 角色才可裁决（`requireObjectionDispositionAccess` L266-282）；裁决仅写 disposition 行 + governance 事件，"采纳后仍由人类调用既有命令"成立。
- 源消息脱敏时级联清洗裁决回执：`redactDependentObjectionReceipts`（L361-364）用 `json_set` 清空 reason/evidence_refs，防止幂等重放恢复已脱敏内容。挂接点在 `message_governance.go:157`。

### 2.3 ADR-0038 M3 任务上下文（`context_notes.go`）

- 晋升 `PromoteMessageToTaskContext`（L134-205）：仅人类 writePermission；源消息已脱敏拒绝（L158）；必须任务作用域消息（L161）；`message.Sequence != in.MessageVersion` 冲突拒绝（L164，消息只有 append-only sequence 这一个不可变版本，注释与实现一致）；存储前 `redactExecutionOutput` 强制脱敏 + `truncateUTF8Bytes` 8000 字节整 rune 截断（L178-179，截断算法经推演正确，含多字节边界回退）。
- 唯一任务上下文读模型 `TaskContextNotes` 只读 `cc_task_context_note`，聊天消息不进入执行器提示词。
- 源消息脱敏级联：`redactDependentContextNotes`（L244-252）清空内容并同步清洗晋升回执，挂接点 `message_governance.go:152`。

### 2.4 ADR-0038 M4 知识库（`knowledge.go` / `knowledge_privacy.go`）

- 草稿提交 `SubmitKnowledgeDraft`（`knowledge.go:268-321`）：允许 Mock（`mockRegistered` 门禁）与人类 write 角色，**均不能发布**；`normalizeKnowledgeDraft`（L245-263）对 title/content 先 `redactExecutionOutput` 再校验长度，证据引用强制规范化。
- 裁决 `DecideKnowledgeEntry`（L326-374）：仅 `reviewPermission`，draft→published/rejected，发布写不可变版本快照（version 快照与条目版本同号推进）。
- 废止/脱敏：`RevokeKnowledgeEntry` 清空条目 + 全部版本快照 + 命令回执（L415-437，回执清洗带 `knowledgeReceiptShapeSQL` 形状匹配防误伤，L168-182）；v43 数据迁移只清洗 `status='revoked'` 的条目回执（L187-204，`EXISTS` 绑定防止清洗他条目）。
- v44 隐私脱敏 `RedactKnowledgeEntry`（`knowledge_privacy.go:57-104`）：org owner 专用、**故意不做生命周期准入检查**（paused/archived 也可执行，注释 L72-73 明确为设计决策）、条目与快照与回执三级清空、乐观版本推进防在途发布。

### 2.5 租户策略引擎（`policy_engine.go`，v33）

- `evaluateTenantPolicyTx`（L364-435）：deny 优先（任一 deny 规则命中立即 `ErrDenied`，保守方向正确）；预算上限、适配器种类白名单、共享速率配额（固定 60s 窗口，`consumeSharedRateQuotaTx` L90-126 原子 INSERT-or-UPDATE，与调用方 mutate 事务同生死，回滚不泄漏配额）。
- 六个动作全部接入且都在 mutate 事务内：`task.create`（`task_draft.go:261`）、`adapter.register`（`runtime_store.go:99`）、`execution.start`（`runtime_store.go:576` + `verifier.go:551` AdapterCheck）、`webhook.deliver`（`webhook.go:683`）、`artifact.publish`（`artifact_content.go:97` + `store.go:1438` 修订路径）。
- 写授权 `authorizeTenantPolicyWriteTx`（L183-214）：workspace 级需 org owner 或 workspace RoleOwner；tenant 级仅 org owner。upsert 保留既有 scope，授权范围不可被请求体改写（L255-259）。

### 2.6 跨 Harness 交接（`harness_handoff.go`，v35）

- `HandoffExecution`（L71-274）：人类专用；调用方提供的上下文/文件快照/Agent 声明直接 `ErrInvalid`（L78-80，ADR"客观检查点"落点）；预算耗尽时升格为 owner-only（L99-101）；状态白名单 + `FailedRetryable` 需幂等且未超次数（L112-119）；控制租约持有或 handoff 态必须本人 + 租约 ID 匹配，完成后清租防双写者（L124-130）；目标身份注册校验 + 角色声明校验 + 适配器健康校验 + 目标运行时绑定校验（L136-157）；`requireTaskExecutionIdle` 栅栏未确认终止（L172）；检查点重建后二次验证无主观载荷（L180-182）；目标适配器切换带乐观版本（L204-218）。**单写者 ★#8 与恢复只引用客观证据点均成立。**

### 2.7 执行终止确认（`execution_termination.go`，v36–v38）

- v36 迁移（L12-56）回填 `termination_confirmed` 的 SQL 语义保守：仅 succeeded 或非 running 且本地非容器适配器且有取消回执佐证；容器模式不回填。v37 修复 SSH 正退出码确认（L63-79，`exit_code>0` 仅来自 `ExitError`，传输丢失 `-1` 不确认）；v38 将 v36 误回填的容器行复位为 0（L94-112，fail-closed，任务被 `requireTaskExecutionIdle` 栅栏直至 OCI 守护进程重确认）。三条迁移均有命名测试且全绿。
- 跨 Store 取消观察 `watchExecutionCancellation`（L116-132）：250ms 轮询持久化状态，非 running 即取消本地执行。

### 2.8 自动恢复（`auto_recovery.go`）

- `ReconcileAutoRecoveryOnce`（L31-64）：平台状态机主体；仅清配额冷却与重排"显式幂等且 attempt_no < max_attempts"的 `failed_retryable` 任务；显式排除 `control_owner<>''`、暂停/归档/取消的工作区与项目、活跃执行、过期认领租约（留给人工 `RecoverExpired`）。有界分页 + 游标回绕（L75-104），对应 `cbe77480` 修复的"阻塞页卡死扫描"。**"恢复流程不得自动重放不可重试副作用"成立。**

### 2.9 桌面端（`cmd/cc-desktop`）

- 凭证库 `vault.go`：文件后端 AES-256-GCM，AAD 绑定 `ref`（L210-211，防密文挪用），随机 32 字节密钥原子 0600 写入 + POSIX 权限校验（L137-163）；keyring 后端命令行仅经 `validRefPattern = ^[A-Za-z0-9._:-]{1,128}$`（`profile.go:30`）校验的 ref 与 base64url 信封拼装，无注入面；错误信息 `RedactSecrets` 脱敏（L427）；keyring 环境变量白名单 `allowedKeyringEnv`（L317-331）；未命中回退 legacy 文件库、写入成功即删 legacy 副本（迁移路径正确）。
- 单实例 `instance.go`：wakeup token 64hex 仅存 0600 instance.json，doctor/`/api/state`/CLI 参数均不回显；`LoadInstanceInfo` 严格解析（DisallowUnknownFields + 尾数据检查 + 16KB 上限）；删除实例文件用 `subtle.ConstantTimeCompare`；探测强制回环地址 `ValidateLoopbackListenAddr`。
- 服务端鉴权：CSRF 与实例令牌均常量时间比较（`main.go:303,1904`）；session 模式拒绝执行控制路由（`main.go:1479`，fail-closed）。
- `git_inspector.go`：全部硬编码只读子命令（worktree list / rev-parse / status / diff），环境加固（`GIT_TERMINAL_PROMPT=0`、`LC_ALL=C`、`GIT_OPTIONAL_LOCKS=0`），输出 64KB–1MB 截断上限。

### 2.10 Web 前端（增量 3,221 行）

- 危险 API 模式扫描：无 `dangerouslySetInnerHTML` / `innerHTML` / `eval` / `document.write` / `localStorage|sessionStorage` 敏感令牌落盘。其余 UI 逻辑未逐行审阅（见 §0）。

### 2.11 协议面与路由（`http.go` / `host.go` / `controllers/commandcenter.go`）

- v33–v36 全部新增 REST 端点经统一 `a.route` 入口（`http.go:1174`）做会话验证与 Principal 解析；`HostRoutes()` 白名单同步新增（`host.go` diff +39 行），执行平面排除由 `TestHostRoutesExcludeExecutionPlane` 守卫（本轮随包测试通过）。
- 控制器增量（+27/−7）：目录权限改 `0o700`、容器运行时配置注入、自动恢复生命周期 `StartAutoRecovery`/stop 挂钩，`CloseCommandCenter` 先停恢复循环再关 Store（顺序正确）。

---

## 3. 九条 ★ 不变量映射（v29–v44 新代码视角）

| # | 不变量 | 新代码中的实现点 | 状态 |
|---|---|---|---|
| 1 | 状态机唯一推进 | v35 交接经状态机置 Ready；Mock 可写面仅消息/知识草稿（均非任务状态） | 保持 |
| 2 | 租约+版本+幂等 | 交接清租防双写（`harness_handoff.go:124-130`）；依赖更新在租约持有/已分配时拒绝（`task_dependencies.go:55-66`） | 保持 |
| 3 | DAG 环检测 | `UpdateTaskDependencies` 写前 `dependencyCycleAfter`（`task_dependencies.go:67-73`） | 保持 |
| 4 | 成果不可变 | `artifact_content.go` 仅 +7 行且为 INSERT 前策略检查；未动版本哈希语义 | 保持 |
| 5 | 副作用幂等 | 全部新命令走 `mutate(key=operation_id)`；验收回执增加在途占位与重放栅栏（`verifier.go` readOrWaitVerificationReceipt，fail-closed） | 保持 |
| 6 | 凭证脱敏 | 知识/上下文/异议/消息四级脱敏 + 回执清洗；桌面 `RedactSensitivePatterns`；`redactExecutionOutput` 统一入口 | 保持 |
| 7 | 默认拒绝 | 策略引擎 deny 优先；六个动作全部在事务内重新检查 | 保持 |
| 8 | 单写者会话 | 交接租约匹配 + 清租；`control.go` 未改动 | 保持 |
| 9 | 回放只读 | `replay.go` 未改动 | 保持 |

（#10 不可信输入：知识草稿/异议载荷强制脱敏与规范化；#11 撤销授权、#12 代码强制预算：`IncreaseTaskBudget` owner-only + 策略预算上限 + 交接预算耗尽升格，均在 §2 覆盖。）

## 4. Minor 观察项（不阻塞发布）

1. **m1.** `ListTenantPolicies`（`policy_engine.go:332-339`）工作区级读者可读到租户级（`workspace_id=''`）策略行。与"生效策略对成员可见"的语义一致，但属信息面边界，建议在 README 或 `08-Implementation-Status.md` 明示该读取范围。
2. **m2.** 组织学习提案的角色更新目标版本在**裁决时**才做乐观校验（`org_learning.go:279-287`）。若提案创建后角色已被他人推进，裁决报冲突且提案仍停留 pending，需重新创建。行为 fail-closed 无安全影响，建议在 Web 提案详情提示目标角色当前版本，减少操作者困惑。
3. **m3.** `migrateObjectionV40`（`objections.go:108-134`）重建 `cc_message` 时硬编码 message_type CHECK 枚举。未来新增消息类型需要再次整表重建，建议在该函数注释中登记此维护约束（目前注释已说明 SQLite 无法改 CHECK，但未提"后续类型也要走重建"）。
4. **m4.** `watchExecutionCancellation`（`execution_termination.go:116-132`）对每个运行中执行固定 250ms 轮询。本地单机规模可接受；若未来多主机并发执行数量级上升，可评估改为 SQLite UPDATE 钩子或事件通知。

## 5. 未验证与遗留

- `-race` 未实跑（Windows 不可用）；race 结果依赖 CI（上次记录见 `docs/testing.md` §3.101–§3.103）。
- Web 套件（68 用例）、typecheck、lint、build 未在本轮实跑；TS/Python SDK 套件未实跑。
- 逐行未审清单见 §0；目标分支 CI、生产 SSH、真实 CLI 登录态等外部门禁按 AGENTS.md §7 仍开放。

## 6. 结论与建议顺序

本轮范围（v29–v44，ADR-0038 四模块 + 阶段 7 治理写面 + 桌面端）实现质量高：授权分层一致、乐观版本覆盖完整、脱敏与幂等回执成体系、迁移 fail-closed。无阻塞缺陷；m1–m4 可随下一版本文档或小改动处理。建议下一轮重点补齐 §0 未逐行清单中执行平面（runtime_*/secrets）的增量审阅。
