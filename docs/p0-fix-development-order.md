# OpenAgent P0 与 P1 修复记录

**2026-12-27 至 2026-12-28 · 本地复验 · Command Center schema v38**

四个原始 P0 场景在当前工作树均已通过回归。原修复覆盖了正常操作路径。这轮补上了请求被拒绝、重复提交、进程退出前的短暂窗口、服务重启、桌面刷新失败和配置切换等场景。升级到 v38 后，部分历史容器执行仍需操作员重新确认终止。

本页按开发顺序记录改动。P0 基线为 `968a2be8` 加已有未提交修复，相关提交为 `44e33ba5`、`93a4a0c3`、`cb8164d4` 和 `13013321`。[第 3 节](#3-后续开发顺序)保留当时复现的五个 P1 问题，[第 4 节](#4-p1-实施记录)记录每项修复和回归测试。完整状态见[实现状态表](../08-Implementation-Status.md) §3.96–§3.99，分批结果和最终复验见[测试指南](testing.md) §3.87–§3.91。

**P0 阶段验收结果**　P0 定向测试 19/19、定向竞态检测 14/14、桌面 JS 10/10、Web 161/161。全仓 `skipCi` 有 609 个顶层测试通过，0 个失败。另有 1 个读取 Git 元数据的测试因不支持当前仓库的对象格式而跳过，28 个包没有测试文件。各批次有重叠，不能相加。

## 1 四项修复的复验结论

| 原问题 | 已有修复 | 本轮补充 |
|---|---|---|
| P0-1 进程未退出就能审批并释放下游 | 提交、通过、驳回、申请修订都检查执行终止状态 | 将普通本地执行的终止确认和任务变更放进同一事务，避免拒绝请求或重放回执改变状态 |
| P0-2 同一个取消键可以取消两个执行 | 绑定操作、项目、任务、执行和请求参数，换目标返回冲突 | 取消等待期间如实返回未确认状态，重启后重试启动命令能读到原执行的最新状态 |
| P0-3 切换项目后仍能用旧任务发起操作 | 切换时立即清空任务，按请求序号丢弃迟到响应 | 核对内层任务、事实与产物，刷新失败后继续锁定操作，设备注册失败保留原配置 |
| P0-4 旧版升级误标容器已经退出 | v38 修正历史 v36 和已盖章 v37 库 | 保留原迁移，增加重新确认后关闭、重开数据库的验证 |

## 2 本轮开发顺序

### 第一步　复跑原始场景并先写失败用例

先用原审查用例验证在途提交、取消键冲突、重启后回放和历史迁移。桌面端用相同任务 ID 的两个项目模拟乱序响应。原始取消冲突已被拦截，但重试启动时，执行列表显示 `cancelled`，返回值仍是 `running`。因此把“只执行一次”和“返回状态准确”分成两个断言。

先在[后端回归测试](../internal/commandcenter/execution_fence_regression_test.go)、[桌面宿主测试](../cmd/cc-desktop/main_test.go)和[桌面交互测试](../cmd/cc-desktop/desktop.test.mjs)里固定这些现象。迁移后的重新确认用例在原修复上已通过，因此没有再改迁移 SQL 或提升 schema 版本。

### 第二步　让终止确认和任务变更一起提交

[任务状态机](../internal/commandcenter/store.go)和[修订入口](../internal/commandcenter/deliverables.go)通过 [`transitionWithLocalRecovery`](../internal/commandcenter/execution_lifetime.go) 处理已退出但尚未落盘确认的普通本地执行。

1. 检查当前权限、命令回执和乐观版本。匹配到旧回执就直接返回。
2. 只为已结束、尚未确认的普通本地执行尝试独占已有的 OS 生命周期锁。文件缺失、锁仍被占用、执行仍在运行或属于容器时，不能由这一步放行。
3. 持锁执行事务内的终止确认及任务检查。租约、权限、验收或其他检查失败时回滚，保留锁文件。提交成功后才删除对应文件。

**验收**　`TestArtifactTransitionsReconcileOnlyAuthorizedNewCommands` 检查错误租约、只读用户和旧回执均不会清锁。原有的 `TestSubmitResultBlockedWhileExecutionRunning` 还断言任务版本、租约、预算与下游状态不变，执行退出后可用原键重试。

### 第三步　分开处理取消回执和启动重试

[执行存储](../internal/commandcenter/runtime_store.go)复用 `mutateReplay`。取消一条正在运行的执行时，事务先保存取消状态、未确认标志、一次取消事件和初始回执，再发送停止信号。此时客户端断线或重试也能看到实际进度。

| 操作 | 返回结果 | 是否会再启动或探测 |
|---|---|---|
| 取消已提交，原进程还没有退出 | `cancelled` 且 `termination_unconfirmed=true`，任务仍受阻 | 同键重试只读本键回执 |
| 同一操作者复用取消键，改为另一个执行 | `ErrConflict`，HTTP 409，CLI 退出码 1 | 不影响另一个执行 |
| 已记录未确认结果，后来需要再检查 | 由有权限的操作者使用新取消键 | 可以按适配器规则重新确认 |
| 服务重启后用原启动键重试 | 按原执行 ID 读取当前行，已取消的执行返回 `cancelled` | 不创建新执行 |

**验收**　`TestCancelExecutionReplayBeforeRunnerExitStaysUnconfirmed` 在信号发出后暂停退出流程，验证取消事件只有一次。`TestExecutionStartReplayAfterRestartAndCancellation` 关闭并重开 SQLite 后，验证重试和执行列表一致，数据库只有一条执行记录。

### 第四步　校验桌面端完整上下文

[桌面宿主](../cmd/cc-desktop/main.go)在未指定任务时先取得默认任务 ID，再按该 ID 加载 IDE、事实与交付物。任何必需请求失败都返回错误。宿主和[页面脚本](../cmd/cc-desktop/desktop.js)同时核对项目、选中任务、任务版本和最新产物。申请修订会清空当前哈希并保留历史版本，校验时保留这一语义。

同项目刷新失败也会移除旧任务与产物，阻止审批、取消、发消息和创建任务。用户可重新刷新。空项目成功加载后仍能发送项目消息，任务 ID 为空。保存连接配置时先让旧选择失效，设备注册成功后再持久化新凭证与配置。新配置未指定项目时会清空原订阅。

**验收**　`TestADEBootstrapRejectsUnavailableOrMismatchedTaskScope` 对默认和显式任务分别注入 9 类故障。`TestDesktopProfileSwitchCommitsAfterRegistration` 覆盖注册失败及成功切换。`TestDesktopJSContextIsolationAndRaceRegression` 驱动 10 个模拟 DOM 场景，要求零失败、零跳过。

### 第五步　检查同一段逻辑的其他调用入口

旧认领回执重放，以及被拒绝的手动恢复、重试、改派、交接请求，也曾提前确认本地执行并删除锁文件。将[重试与改派](../internal/commandcenter/retry.go)、[交接](../internal/commandcenter/harness_handoff.go)和状态机入口接入同一事务处理。保留各自原有的权限检查与执行阻断规则。

**验收**　`TestLifecycleReplayAndDenialPreserveTerminationFence` 的 5 个子场景从失败变为通过。`TestLocalNonContainerOrphanHealsAcrossLifecycleEntrypoints` 继续验证有效的新命令可以在进程退出后恢复。

### 第六步　验证升级后的恢复路径并跑整体验收

[历史迁移测试](../internal/commandcenter/execution_recovery_test.go)覆盖 v35 直接升级、经过历史 v36 再升级和已标记 v37 的数据库。旧记录没有保存每次确认的来源，所以 v38 会保守地将已标记确认、状态既非运行中也非成功的本地容器记录重置为未确认。曾经确实退出的失败容器也可能需要再确认一次。

**升级后操作**　对仍受阻的历史执行，先核对执行 ID 和适配器，再由有权限的操作者使用新取消键重新确认。重放旧键只能读取旧结果。迁移本身不探测或终止容器。不要直接修改数据库标志。

**验收**　`TestMigrationV38ContainerReconfirmationSurvivesReopen` 使用模拟 OCI 运行时。新键确认后重新开库，目标任务解除阻断，另一条未确认任务仍返回 `ErrBusy`。最后执行定向竞态检测、桌面脚本、Web 测试以及全仓 `skipCi` 回归。真实多主机 SSH、生产容器、真机和远程 CI 仍需单独验收。

在仓库根目录运行下面的命令可以复跑 19 个定向测试。桌面脚本由 Go 包装测试调起，运行前应确保 Node 在 `PATH` 中。

```powershell
go test -tags skipCi -count=1 -p 1 -timeout 5m -v ./internal/commandcenter ./cmd/cc-desktop -run '^Test(SubmitResult|ReviewAndRequestRevision|ArtifactTransitions|LifecycleReplay|CancelExecution|ExecutionStartReplay|MigrationV35ViaHistorical|MigrationV38|ADEBootstrap|DesktopJSContext|DesktopProfileSwitch)'
```

## 3 后续开发顺序

**已确认**　以下五项在 P0 复验时均能独立复现，后续按表中顺序分别修复。表格保留修复前的表现，便于回归时对照。

| 顺序 | 修复前表现与代码入口 | 验收标准 |
|---|---|---|
| 1　自动恢复扫描 | [自动恢复](../internal/commandcenter/auto_recovery.go)前 100 条记录都缺少锁证据时，连续 3 轮重试数均为 0。第 101 条手动重试能进入 `ready` | 让有限批次能继续扫描后续候选。前 100 条保持阻断，第 101 条能自动恢复，重复扫描不重复扣费或执行 |
| 2　在途交接 | [交接入口](../internal/commandcenter/harness_handoff.go)遇到真实运行中的执行返回 `ErrBusy`，显式取消并确认后交接成功。早期说明写有自动停止能力 | 先让 API、CLI 和界面明确提示当前操作顺序。若后续支持自动停止，必须在确认旧执行退出后才允许新执行接管。用真实本地子进程检查不会出现双写 |
| 3　创建任务 | [桌面表单](../cmd/cc-desktop/desktop.html)把任务 ID 标成可选，留空后实际请求返回 HTTP 400 | 先按现有 API 将 ID 设为必填并提示格式。留空时不发请求，合法 ID 能创建，重复提交只有一条任务 |
| 4　提醒确认 | [提醒处理](../cmd/cc-desktop/main.go)确认并重新轮询后，服务端返回 0 条，桌面仍显示 1 条 | 确认成功后移除已处理项，旧轮询结果不得重新插入。确认失败保留提醒并允许重试 |
| 5　Git 暂存差异 | [本地差异读取](../cmd/cc-desktop/git_inspector.go)把仅有暂存改动的已跟踪文件显示为整文件新增 | 区分已跟踪、未跟踪与暂存状态。仅暂存时工作区差异为空，暂存视图只显示真实改动，未跟踪文件仍按新增显示 |

前两项优先处理任务何时能继续、何时允许换执行者。后三项按创建任务、处理提醒、查看文件变更的工作顺序推进。每项完成后更新[状态表](../08-Implementation-Status.md)与[测试记录](testing.md)，再单独核对[外部发布门禁](release-decisions-and-external-verification.md)。

## 4 P1 实施记录

2026-12-27 的五项修复依次为自动恢复 `cbe77480`、在途交接 `a2fee365`、任务创建 `73501b72`、提醒确认 `8077a5f5` 和 Git 差异 `a3c2b526`。2026-12-28 的整体验收还覆盖后续群聊与验收器改动，详见[测试指南](testing.md) §3.91。

### P1-1 自动恢复扫描

每轮最多检查 100 个候选任务，按租户、项目和任务 ID 续查。整页都缺少终止证据也会前进，到末尾后重新检查队首。普通本地执行的终止确认与自动重试在同一事务中处理。游标仅在提交后推进，重启后从头扫描，任务资格始终以数据库为准。

**验收**　`TestAutoRecoveryAdvancesPastBlockedPageAndWraps` 验证第 101 条自动恢复，前 100 条保持阻断。补齐队首证据后下一轮可恢复，重复扫描不新增事件或改变预算。

### P1-2 在途交接

交接前先等旧执行退出，或由操作员用 `ccctl execution-cancel` 显式停止执行。若 `termination_unconfirmed=true`，用新 `--key` 再确认。待退出后刷新任务版本与控制租约，再发起交接。HTTP 409 保留 `execution_busy` 并返回操作提示，CLI 将未确认提醒写入 stderr，Web 显示相同步骤。交接本身不会暗中终止旧进程。

**验收**　`TestHarnessHandoffWaitsForExplicitProcessExit` 验证真实子进程退出前不转交、确认后同键重试只写一次。`TestExecutionCancelCLIWarnsBeforeUnconfirmedHandoff` 检查 JSON 输出与提示分离，`TestTaskExecutionIdleGate` 拒绝状态与退出标志矛盾的执行。

### P1-3 桌面创建任务

任务 ID 必填。允许 1–100 个英文字母、数字、点、下划线或连字符，排除单独的 `.` 和 `..`。桌面宿主与核心共用 `ValidTaskID`。页面拦截无效输入和连续提交，同一上下文中原样重试复用幂等键。

**验收**　`TestDesktopCompanionEndToEndAgainstCommandCenterLoopback` 验证非法 ID 及同键双提交。`TestDesktopJSContextIsolationAndRaceRegression` 覆盖空 ID 零请求、连续点击和超时后重试。

### P1-4 已确认提醒

宿主确认设备 ID、回执计数及 HTTP 状态后，按本次提交的提醒 ID 删除缓存。幂等重试新增数为零仍视为成功。旧轮询或旧配置的响应不能回填缓存。页面在成功时立即移除提醒，失败后保留原键供重试。

**验收**　`TestDesktopDeliveryAckFencesLatePollAndPreservesOtherIDs` 覆盖失败、错误设备、无计数、零新增、旧轮询及同任务其他提醒。`TestDesktopCompanionEndToEndAgainstCommandCenterLoopback` 用实际服务复查确认后的列表。

### P1-5 Git 暂存差异

`ReadLocalGitDiff` 为 `git diff` 与未跟踪判定统一添加 `--literal-pathspecs`，避免含 `[`、`]` 等字符的文件名被当作 pathspec 通配符。空工作区差异不再无条件读取磁盘文件生成伪造新增，而是通过 `git --literal-pathspecs status --porcelain=v1 -z -uall -- <path>` 与 `gitdiagnostics.ParsePorcelainV1Z` 核验确属 `??` 未跟踪文件后才返回新增预览，干净文件、仅暂存改动与 `.gitignore` 文件均返回空差异。桌面脚本 `loadDiff` 增加 `diffRequestSeq` 与目标路径/worktree/staged 核验，丢弃迟到的旧视图响应。

**验收**　`TestDesktopGitDiffSeparatesIndexWorktreeAndUntrackedFiles` 覆盖干净文件、仅暂存改动、索引与工作区双改、忽略文件与含通配符字面路径。`TestDesktopJSContextIsolationAndRaceRegression` 覆盖迟到的 Working 响应不得覆盖已选中的 Staged Diff。
