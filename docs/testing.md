# Go 测试执行指南

> **验证导航**。[当前工作树定向复验](#3103-工作树定向复验)覆盖 ADR-0038、依赖图和 README 示例。v39–v44 的分批记录见 §3.99–§3.102，v38 的发布记录见 §3.98。远端工作流按提交列在[实现状态 §3.112](../08-Implementation-Status.md#3112-版本与验证范围)。工具版本与测试数量以各节日期为准。

> 实测时间：2026-12-02。环境：Windows / amd64、Go 1.27.4、Node v24.20.0。本文记录可复现命令与当前结果，不把“测试通过”扩大成“所有集成环境已验证”。

## 1. 两层测试

| 层级 | 命令 | 外部依赖 | 用途 |
|---|---|---|---|
| CI 单元/契约门禁 | `go test ./... -tags skipCi` | 无 MySQL、Chrome、ffmpeg、模型 API key、QA 数据集 | 每个 PR 必须通过 |
| 集成/手工验证 | `go test ./...`（不带 `skipCi`） | MySQL `localhost:3306`、Chrome、ffmpeg、Google API key、`papar_QA_dataset/papers` 等；缺失时按能力探测 `t.Skip`（见 §4） | 发布前或本机有完整环境时执行 |

`skipCi` 不是“跳过所有测试”，而是排除依赖数据库、浏览器、外部二进制或真实凭证的集成用例。纯逻辑测试不应带这个标签。

默认层（不带 `skipCi`）也不再因为缺少 MySQL、Chrome、ffmpeg、模型 key 或数据集而 panic：`internal/testenv` 会先探测能力，缺失时输出带原因的 `SKIP`；能力存在时仍执行原来的真实断言。

## 2. CI 等价命令

CI 的 Go 测试步骤在 `.github/workflows/build.yml`：

```bash
go test -v -vet=asmdecl,assign,atomic,bools,buildtag,cgocall,composites,copylocks,defers,directive,errorsas,framepointer,httpresponse,ifaceassert,loopclosure,lostcancel,nilfunc,shift,sigchanyzer,slog,stdmethods,stringintconv,structtag,testinggoroutine,tests,timeformat,unmarshal,unreachable,unsafeptr,unusedresult $(go list ./...) -tags skipCi
```

Windows PowerShell 等价命令：

```powershell
$env:Path = "C:\Users\15073\sdk\go\bin;" + $env:Path
go test -v "-vet=asmdecl,assign,atomic,bools,buildtag,cgocall,composites,copylocks,defers,directive,errorsas,framepointer,httpresponse,ifaceassert,loopclosure,lostcancel,nilfunc,shift,sigchanyzer,slog,stdmethods,stringintconv,structtag,testinggoroutine,tests,timeformat,unmarshal,unreachable,unsafeptr,unusedresult" ./... -tags skipCi -p 1
```

本机加 `-p 1` 的原因：默认并行包数会把多个测试二进制同时拉起，在这台 Windows 机器上曾出现 `fork/exec ...: The paging file is too small for this operation to complete`。这是宿主资源限制，不是测试失败；Linux CI 保持默认并行度。

### 当前结果

2026-12-01 按 `.github/workflows/build.yml` 同款 vet 白名单执行：

```powershell
go test -v "-vet=asmdecl,assign,atomic,bools,buildtag,cgocall,composites,copylocks,defers,directive,errorsas,framepointer,httpresponse,ifaceassert,loopclosure,lostcancel,nilfunc,shift,sigchanyzer,slog,stdmethods,stringintconv,structtag,testinggoroutine,tests,timeformat,unmarshal,unreachable,unsafeptr,unusedresult" ./... -tags skipCi -p 1
```

- 退出码 **0**，`0` 个 `FAIL`。
- 共 **52** 个包：**26** 个 `ok`，**26** 个 `no test files`；**345** 个 `--- PASS`，**2** 个 `--- SKIP`。
- 2 个跳过都来自 Windows 当前账号没有创建符号链接的权限（`audit`、`sdk/adapter`）；Linux CI 上这两个用例会真实执行。
- 完整日志：`.tmp-ci-gate-vet-final.log`，61,978 bytes，SHA256 `BA052F8A6B39708B5293E50EB537D9FAEB7284D43EFEFBDEEF90D41DE1432ADA`。

下表是同一份代码用 `-vet=off` 串行执行时的耗时，避免 vet 重编译放大数字（日志 `.tmp-all-tests-skipci-final4.log`，3,351 bytes，SHA256 `D48A355C3811619761513DA1BDB3E9898201CEAAACE160A19605BCA49BA1CAF5`）：

| 包 | 耗时 |
|---|---:|
| `internal/commandcenter` | 56.432s |
| `util` | 6.006s |
| `routers` | 3.288s |
| `sdk/adapter` | 1.350s |
| `guard` | 0.949s |
| `migration` | 0.892s |
| `tools/skillregistry` | 0.864s |
| `tools/dependencyreport` | 0.733s |
| `internal/teamtemplate` | 0.715s |
| `internal/testenv` | 0.339s |

### Windows smoke job

`.github/workflows/build.yml` 新增 `windows-smoke`（`windows-latest`），避免只在 Windows 编译的包逃逸 Linux 门禁：

```yaml
- run: go test ./... -count=1 -vet=off -tags skipCi -p 1
- run: go vet -unsafeptr ./tool/windows_uia
```

这是 CI 子集的跨平台编译/运行 smoke，不替代开发者的默认层。本机同命令结果：CI 子集 26 个 `ok`、26 个 `no test files`、0 个 `FAIL`（见 §2）；`go vet -unsafeptr ./tool/windows_uia` 退出码 0。工作流 YAML 已用 `gopkg.in/yaml.v3` 解析通过（7 个 job），GitHub Actions 尚未实际触发。

## 3. 本轮测试清理

### 3.1 Markdown 切片

`split.SplitText` 之前直接遍历 `ExtractMarkdownTree` 返回的 `map`，Go 的 map 遍历顺序随机，导致同一文档每次切片顺序不同；同时表格提取按标题逐段执行，会把一张标准表截成两段，并丢失 HTML 表格缩进。

修复：

- `extractMarkdownSections` 一次扫描返回有序切片，`ExtractMarkdownTree` 再基于它构造 map，公开 API 不变。
- 表格先对整篇文档提取，再切标题；标准表、无边框表、HTML 表分别按行识别，HTML 保留原始缩进。
- 空 root 不再生成额外 section。
- `split/markdown_test.go` 去掉 `!skipCi` 标签，让纯逻辑测试进入 CI。
- 2026-12-02：结构与顺序测试注入确定性的本地计数器，避免空缓存触发 tokenizer 下载；生产仍优先使用原 tokenizer。不可用时同文档只尝试一次，随后按保守 UTF-8 字节上限切分正文，表格提取语义不变。新增 `TestMarkdownTokenizerUnavailableKeepsUnicodeAndBounds` 验证长 Unicode 正文、非法 UTF-8 规范化、顺序与降级边界。

验证：

```powershell
go test ./split -tags skipCi -count=1 -vet=off -v
```

结果：`TestSplit`、`TestExtractMarkdownTree`、`TestExtractTablesAndRemainderPreservesWholeTables`、`TestSplitTextIsDeterministic` 全部通过；确定性测试连续执行 50 次输出一致。

### 3.1.1 离线与 Windows 回归（2026-12-02）

- OpenClaw SQLite 导入使用驱动支持的原生绝对路径，转义 URI 分隔字符，保留 `mode=ro`、`immutable=1` 并增加连接级 `query_only`。`TestOpenClawSQLiteReadOnlyGuard` 检查含空格及 `#` 的文件名、底层只读模式，以及缺失文件不会被创建。
- Bedrock dry-run 在 AWS SDK 配置加载之前返回本地 token 估算，包含系统提示词，无模型调用；不改变实际请求和计费路径。`TestBedrockDryRunDoesNotLoadAWSConfig` 使用不存在的合成配置验证此行为。
- 无格式参数的翻译错误使用固定格式字符串，消除 Go 新版本 `printf` vet 告警；带参数翻译仍然按原格式处理。

复现命令：

```powershell
go test ./migration ./model ./split -tags skipCi -count=1 -p 1
go vet ./...
go build ./...
```

本次本机复跑：三个受影响包整包测试通过，最终版本又按名称复跑 SQLite 3 项、Bedrock 2 项、Markdown 3 项，共 8/8 PASS；`go vet ./...` 与 `go build ./...` 均退出码 0（执行时快照）。随后全仓 `go test ./... -count=1 -tags skipCi -p 1` 中，`migration`、`model`、`split` 等通过，但工作树在运行期间并行引入 Command Center CLI 隔离及订阅配额代码，导致该包在构建时缺少当时尚未纳入的符号；因此不能把这次全仓运行记为通过。Windows `-race` 核心包再次出现 `ThreadSanitizer: failed to restore address`；路由包 `-race` 复跑在相同的并行变更中遇到缺失订阅配额符号的编译错误后停止。两项均不能记为通过。

前端：`npm run test:command-center` 58/58、`npm run typecheck`、`npm run lint`、Vite 生产构建通过。SDK：TypeScript 单元测试 22/22、类型检查通过；Python 单元测试 31/31（存在 HTTP 302 的资源清理警告）。这些为本地测试，不代替真实部署验收。

### 3.2 审计符号链接

`TestAuditDirForResolvesSymlinks` 需要创建符号链接。Windows 未开启开发者模式且当前账号没有 `SeCreateSymbolicLinkPrivilege` 时，`os.Symlink` 返回 `ERROR_PRIVILEGE_NOT_HELD`（1314）。现在遇到权限错误会 `t.Skip`，其他错误仍然失败。

验证：`go test ./audit -count=1 -vet=off -v`，3 个测试通过、1 个跳过，退出码 0。

### 3.3 旧迁移测试

- `object/video_import_test.go` 引用的 `importVideos`/`importVideos2` 已不存在，删除该死测试。
- `object/org_test.go`、`object/name_test.go` 是会修改数据库的手工迁移脚本，且仍引用已删除的 `Chat.User1`/`Chat.Users`。改为 `manual` 构建标签，并改用当前 `Chat.User` 字段；默认构建和 CI 不再编译它们，需要手工迁移时用 `-tags manual`。

验证：

```powershell
go test ./object -run '^$' -count=1 -vet=off
go test -tags manual ./object -run '^$' -count=1 -vet=off
```

两者退出码均为 0（仅验证编译，不连接数据库）。

### 3.4 能力探测：缺依赖时显式跳过

新增 `internal/testenv`，把“机器上没有这个依赖”与“代码回归”分开：

- `RequireMySQL(t)`：从当前包目录向上查找 `conf/app.conf`，用配置里的 `dataSourceName` 做 2 秒超时的 `Ping`；失败时 `t.Skipf` 并带上驱动错误。
- `RequireBinary(t, name)`：`exec.LookPath` 失败时跳过。
- `RequirePath(t, path)`：测试数据不存在时跳过。

接入范围：`object` 的 18 个数据库用例（`mysql_guard_test.go` + 各测试首行）、`contest`、`storage`、`split/provider_test.go`、`model/gemini_test.go`（改为读 `GEMINI_API_KEY`/`GOOGLE_API_KEY`）、`txt/pdf_test.go`、`txt/txt_test.go`、`audio/audio_test.go`。

另外两处不是简单加跳过，而是修掉了测试本身的问题：

- `audio/audio_test.go` 原先把 `C:\Users\yangluo\...` 硬编码临时文件当作输入。现在用 ffmpeg 合成 1 秒 `testsrc` + `sine` 视频，再调用 `GetAudioFromVideo`，并校验输出是 MP3（ID3 或帧同步）；没有 ffmpeg 才跳过。
- `util/chromedp_test.go` 原先访问 `https://www.google.com` 并打印整页 HTML，同时依赖 Chrome 和外网。现在启动本地 `httptest` 服务，用 `chromedp.Text("#app")` 断言渲染结果；Chrome 探测覆盖 `CHROME_PATH`、PATH 常见名、Windows 安装目录（含 Edge）和 macOS/Linux 常见路径。

验证：`go vet ./internal/testenv ./audio` 退出码 0；本机默认层全仓结果见 §4。

### 3.5 Windows UIA 的 `unsafeptr` 门禁

`build.yml` 的 vet 白名单包含 `unsafeptr`。`tool/windows_uia/win32.go` 把 `GlobalLock` 返回的 `uintptr` 再转回 `unsafe.Pointer` 来复制剪贴板内存，在 Windows 上会报：

```text
tool\windows_uia\win32.go:342:30: possible misuse of unsafe.Pointer
```

该包带 `//go:build windows`，Linux CI 不会编译它，因此 CI 一直是绿的，但 Windows 本地按同款命令执行会失败。修复为调用 `RtlMoveMemory`，源/目标地址都以 `uintptr` 传给 syscall，不再做 `uintptr -> unsafe.Pointer` 的反向转换。验证：

```powershell
go vet -unsafeptr ./tool/windows_uia
go test ./tool/windows_uia -count=1 -vet=off
```

`go vet` 退出码 0；该包当前没有测试文件（`[no test files]`）。

## 3.6 CLI Harness v24 专项回归（2026-12-02）

本轮使用 Go 1.27.4 / Windows amd64，重新执行当时 schema v24 工作树的 9 项 CLI 专项测试：

```powershell
go test ./internal/commandcenter -tags skipCi -count=1 -vet=off -run 'TestAdapterCredentialHomeIsolation|TestWorkspaceAllowlistExcludesCredentialDirectories|TestQuotaExhaustedIsNotTaskFailure|TestAdapterHealthAuthRequiredAndQuotaRecovery|TestSubscriptionConcurrencyLimit|TestHumanLoginRecoveryDoesNotAutomateLogin|TestAdapterCLIVersionContractFixtures|TestSubscriptionDailyAndRoundQuotasAndHTTPContract|TestCLIAdapterMigrationFromVersion23' -v
```

结果：9/9 PASS，`internal/commandcenter` 11.853s，退出码 0。包含进程 home 与路径约束、合成认证恢复、额度非失败退回、workspace 共享订阅并发和日配额、版本/格式漂移以及 v23→v24 迁移。

前端从 `web/` 执行 `npm run test:command-center`（含 SSR 无障碍契约）：58/58 PASS；随后 `npm run typecheck` 退出码 0。SSR 测试输出一条 i18next 未初始化提示，未导致失败。

边界：测试不接触真实用户登录态、真实模型或 SSH，不证明 OS 用户/容器权限隔离。额度退回测试验证当前 `attempt_no` 不变，且后续首次认领消费豁免时不再自增；该豁免要求真实配额失败证据且每个 attempt 只能用一次。日配额检查以准入时的 UTC 日窗口结算，不等于服务商实时剩余额度。部署、安全、真实浏览器、跨副本和真实 CLI 兼容性仍属发布前验证。

2026-12-02 晚间在源码稳定后复跑：`go test ./internal/commandcenter -tags skipCi -count=1 -vet=off -p 1` 通过（107.728s），包含 v23→v25 迁移、单任务配额与重试豁免（完整豁免由 `TestQuotaDeferralRequiresEvidenceAndSingleUsePerAttempt` 断言），以及本轮审查修复的命名回归测试。当时尚未复跑整仓 `-race`、生产构建或真实外部环境；这些结果不能由本段推出。

## 3.7 阶段 5 前端无障碍专项（2026-12-02）

从 `web/` 执行：

```powershell
npm run test:command-center
npm run typecheck
npm run lint
npm run build
```

新增回归测试 `Phase 5 panels expose semantic headings, decorative icons, and announced loading states` 在修复前因注意力面板缺少语义标题而失败，修复后通过。前端整套 60/60 PASS（0 fail、0 skip），TypeScript 和 ESLint 均退出 0；Vite 生产构建及 postbuild 退出 0（构建 20.78s，CommandCenterPage chunk 158.16 kB / gzip 46.45 kB）。本轮仍保留 SSR i18next 未初始化提示及 Vite i18n 分包提示，不计为失败；新测试覆盖源码级标题层级、图标及加载提示，不模拟屏幕阅读器，也不绕过认证触达实时数据。

## 3.8 阶段 5 浏览器视口专项（2026-12-02）

从仓库根目录执行独立集成包，不依赖 Command Center 后端测试编译：

```powershell
go test ./internal/commandcenter/browsertest -run '^TestCommandCenterResponsivePanelsInBrowser$' -count=1 -v
```

测试使用已安装的 Chromium/Chrome/Edge、Node/Vite，单独构建仅含合成数据的预览到临时目录，以回环 HTTP 服务和独立浏览器 profile 渲染实际组件。缺少浏览器或前端依赖由 `internal/testenv` 打印原因并跳过；`skipCi` 层不执行该测试。视口覆盖 390、768、1280 CSS 像素，实际面板内容、页面溢出、移动按钮/输入框尺寸、任务层方向及键盘切换均有明确断言。

本轮 `npm run test:command-center` 62/62 PASS（含新增 fixture 只读契约与同期新增 Agent Runtime 客户端契约），`npm run typecheck` 退出 0。新增命名测试通过生产前端客户端读取注意力、全项目/单任务回放、设备指针和 OTLP 数据，并确认 POST、异源读取被拒绝及未知路由返回 404。

浏览器执行记录：fixture 临时构建成功；首轮 `TestCommandCenterResponsivePanelsInBrowser` 390px 初始化/导航失败（`context canceled`，其余两个视口也未执行渲染断言）。独立 `go test ./util -run '^TestChromedpRendersLocalPage$' -count=1 -vet=off -v -p 1` 同样失败（`context deadline exceeded`，31.22s）。复跑矩阵时独立 browser session 启动成功，但导航超时/取消；进一步单跑 `/390px`，Go HTTP 预检已返回 200，直接 CDP `page.Navigate` 仍超时（35.01s，测试退出 1），尚未执行 DOM 断言。因此不得将本机浏览器渲染矩阵计为通过，未完成真实设备、屏幕阅读器验收。首次尝试在后端测试包中执行时，工作树同期新增的 `agent_runtime_test.go` 尚引用未实现方法导致编译失败，改用独立浏览器集成包以避免混淆此项测试结果。

**2026-12-03 本机复验**：使用上述命令分别在默认执行环境及获准的独立临时浏览器环境运行，均完成合成 fixture 构建和 Go HTTP 预检，但在 `responsive_test.go:66` 报 `start independent Chromium session: chrome failed to start:`，两次退出码均为 1（包耗时 10.347s / 9.713s）。未运行任何 390/768/1280 视口 DOM 断言。另启动仅使用合成 fixture 的回环预览，浏览器连接超时，未取得人工渲染证据，随后停止临时服务。当前不能确定浏览器启动失败的具体原因，不能归因于页面本身。同期重新执行 `npm run test:command-center`（72/72 PASS，0 fail、0 skip，7.502s；SSR 测试有 i18next 实例提示）和 `npm run typecheck`（退出码 0）。两类测试不可互相替代；下一步在独立浏览器 CI runner 获取三视口完整结构化证据，目标分支 CI、实体设备和屏幕阅读器验收仍未执行。本轮未改测试断言或业务代码。

## 3.9 FR-010 同一 Agent 身份跨运行时绑定与切换（2026-12-02，schema v26）

在 `cc_agent_runtime` 与工作台切换实现定稿并修正 `HostRoutes()` 隔离后，实际执行并观测到以下结果：

- Go 专项复验：`go vet ./internal/commandcenter ./controllers ./routers`、`go build ./internal/commandcenter ./controllers ./routers ./cmd/ccctl`、`go test ./internal/commandcenter ./routers -tags skipCi -count=1 -vet=off -p 1` 均通过（`internal/commandcenter` 117.179s、`routers` 9.510s）。
- Go 全仓静态检查与 CI 门禁：`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia` 退出码 0；全仓 `go test -vet="asmdecl,assign,atomic,bools,buildtag,cgocall,composites,copylocks,defers,directive,errorsas,framepointer,httpresponse,ifaceassert,loopclosure,lostcancel,nilfunc,shift,sigchanyzer,slog,stdmethods,stringintconv,structtag,testinggoroutine,tests,timeformat,unmarshal,unreachable,unsafeptr,unusedresult" ./... -tags skipCi -count=1 -p 1` 退出码 0（其中 `internal/commandcenter` 107.661s、`routers` 3.345s、`sdk/adapter` 1.152s、`internal/teamtemplate` 0.770s），覆盖 `agent_runtime_test.go` 四项新测试以及 8 个既有迁移测试文件中的 `user_version = 26` 断言。
- 前端：在 `web/` 执行 `npm run test:command-center`（62/62 PASS，耗时 3797.4676ms，包含 `agentRuntime binds, switches, and validates runtime fields fail-closed`）、`npm run typecheck` 与 `npm run lint` 退出码 0；FR-010 Web 改动后另执行过 `npm run build`（Vite 27.68s，`CommandCenterPage` chunk 161.66 kB / gzip 47.15 kB）。
- SDK：FR-010 后端/前端定稿后执行 `sdk/typescript` `npm test`（22/22 PASS）与 `tsc --noEmit`（退出码 0），以及 `sdk/python` `unittest` 31/31 PASS。
- 本轮未验证项：Windows `-race`、真实 SSH/CLI 宿主机、真实浏览器渲染交互矩阵（`browsertest` 仍如 §3.8 未通过）、MySQL/Redis 外部集成测试以及生产 OTLP Collector。

## 3.10 TypeScript SDK tarball 安装验收（2026-12-02）

从 `sdk/typescript/` 执行（本机使用已有 Web TypeScript 5.9.3，Node 24.20.0 / npm 11.19.0；CI 仍固定 TypeScript 5.7.2）：

```powershell
$env:Path = (Resolve-Path ..\..\web\node_modules\.bin).Path + ';' + $env:Path
npm.cmd test
npm.cmd run typecheck
npm.cmd run test:package
```

结果：22/22 SDK 原有单测通过，类型检查退出 0；新增 `npm tarball installs offline and supports native ESM and TypeScript consumers` 1/1 PASS（10.731s）。旧包在打包文件清单断言失败，修复后真实 `npm pack --offline` 只包含 JS、声明、LICENSE、NOTICE、README 与 manifest；临时 consumer 离线安装成功，并验证普通 ESM、SDK 版本、合成只读调用、NodeNext 类型解析和声明编译。整个测试仅使用临时目录、合成 token 与 mock fetch，不访问或发布 registry。

`.github/workflows/sdk-conformance.yml` 配置 `npm run typecheck && npm run test:package`，尚未在目标分支执行。未验证实际 npm/PyPI 发布、Python wheel 或外部 Go 模块安装。本轮未修改 Go 运行时或平台治理逻辑。

## 3.11 Python SDK Wheel 安装验收（2026-12-02）

仓库根目录执行（本机 Python 3.14.7 / pip 26.2.1 / setuptools 83.0.0）：

```powershell
python -m unittest discover -s sdk/python/tests -v
python sdk/python/tests/package_test.py -v
```

原有单测 31/31 PASS（1.027s；已有 HTTP 302 资源清理提示仍出现，不计为测试失败）。新增 `test_wheel_installs_offline_in_isolated_consumer` 首次构建成功但 README 元数据断言失败，补齐包配置后 1/1 PASS（26.797s）。验收构建真实 `py3-none-any` Wheel，检查源码模块与 dist-info 内容、不含运行时依赖、README 元数据、完整许可证/NOTICE；通过 pip `--no-index --no-deps --no-build-isolation` 在临时副本构建，在全新临时 venv 离线安装，`python -I` 导入路径属于 venv，SDK_VERSION 与分发版一致并完成合成只读调用。不访问包索引或真实 API，不修改源代码目录中的构建状态。

CI Python 3.12 job 已配置 setuptools 83.0.0 构建后端及独立 Wheel 测试；该目标分支 CI 尚未实际执行。未验证 Python 3.9 的独立解释器矩阵、外部 Go 模块安装、PyPI 发布，本轮未修改执行面或核心治理行为。

## 3.12 Go Adapter SDK 独立模块消费（2026-12-02）

仓库根目录执行（Go 1.27.4 / Windows amd64）：

```powershell
go test ./sdk/adapter -tags skipCi -run '^TestExternalGoAdapterConsumerBuildsOffline$' -count=1 -v -p 1
go test ./sdk/adapter -tags skipCi -count=1 -v -p 1
```

专项 `TestExternalGoAdapterConsumerBuildsOffline` PASS（13.64s，包 15.369s）；完整 Go Adapter SDK 8/8 PASS（含该专项复跑 6.15s，包 7.095s）、退出 0。测试在临时独立 module 中通过本地 `replace` 导入公开 SDK，禁用 module proxy、workspace、直接 VCS 查找与自动工具链下载，使用空模块缓存；解析实际 module 指向、`-mod=readonly` 的依赖图仅含消费程序、适配器 SDK 与标准库，实际 `go build` 后运行仅构造惰性合成 Handler 的消费程序。没有网络服务、实际执行或真实凭证。

`.github/workflows/sdk-conformance.yml` 增加 `go test ./sdk/adapter -tags skipCi -count=1` 步骤。此测试证明当前 checkout 的外部 Go 模块消费能力，不验证远程 Go module 版本存在、公开 tag/proxy 发布、第三方 connector 部署或目标分支 CI 结果。本轮未修改适配器协议与执行语义。

## 3.13 浏览器发布门禁证据校验（2026-12-02）

新增单独的 `.github/workflows/command-center-browser.yml`，使用本机/runner 上实际安装的 Chromium 家族浏览器，源代码变更或手动触发时运行完整渲染专项，不进入 `skipCi` 层。`go test -json ... -count=1` 的进程退出码须为 0，同时校验结构化日志中指定包、父测试及 390/768/1280 子测试全部实际运行并通过；缺失或 SKIP 不计为通过。详细复现命令在 `web/tests/command-center-responsive.md`。

实际本机验证：

```powershell
cd web
npm.cmd run test:command-center
npm.cmd run typecheck
npm.cmd run lint
```

结果：68/68 前端测试 PASS（14.659s，含 `command-center-browser-evidence.test.mjs` 五项，及同期新增条件门客户端契约），TypeScript 与 ESLint 退出 0。单独解析 workflow YAML 及检查 `-count=1`、`-json`、证据校验命令也通过。证据解析器验证完整通过、缺失/跳过/失败、重复/乱序状态、截断/畸形/其他包输出，并以子进程证实有 SKIP 的绿色 Go 包仍会返回非零。该轮没有重试本机已阻塞的 Chromium 导航，也没有触发真实 GitHub Actions；不可算作运行了真实浏览器矩阵。

## 3.14 FR-020 条件门与发布前统一回归（2026-12-02，schema v27）

在完成 FR-020 条件门（schema v27）全部后端与前端代码定稿后，执行了发布前统一回归：

- Go 全仓构建、静态检查与 CI 门禁：`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia` 退出码 0；`go test -vet="asmdecl,assign,atomic,bools,buildtag,cgocall,composites,copylocks,defers,directive,errorsas,framepointer,httpresponse,ifaceassert,loopclosure,lostcancel,nilfunc,shift,sigchanyzer,slog,stdmethods,stringintconv,structtag,testinggoroutine,tests,timeformat,unmarshal,unreachable,unsafeptr,unusedresult" ./... -tags skipCi -count=1 -p 1` 全仓退出码 0（其中 `internal/commandcenter` 88.093s、`routers` 3.328s、`sdk/adapter` 5.455s、`internal/teamtemplate` 0.568s、`tools/dependencyreport` 0.554s、`tools/skillregistry` 0.755s、`tools/vulnreport` 0.667s），包含 `dependency_gates_test.go` 四项新用例与 9 个既有迁移测试文件中对 `user_version = 27` 的断言。
- 前端：在 `web/` 执行 `npm run test:command-center`（68/68 PASS，0 fail、0 skip，耗时 5929.011ms，包含 `dependency gates validate request payloads and fail-closed on invalid graph conditions` 与 5 项浏览器证据校验测试）、`npm run typecheck`、`npm run lint` 退出码 0，且 FR-020 前端改动后 `npm run build` 退出码 0（Vite 38.29s，`CommandCenterPage` chunk 163.12 kB / gzip 47.62 kB，postbuild 退出码 0）。
- SDK：`sdk/typescript` `npm test`（22/22 PASS，219.7143ms）与 `.\web\node_modules\.bin\tsc.cmd -p sdk/typescript/tsconfig.json --noEmit` 退出码 0；`sdk/python` `unittest` 31/31 PASS（1.052s）。
- 备注：此前并发高负载复跑时，`TestSubscriptionPerTaskCallAndDurationQuotas` 曾因本机进程启动超过 250ms 触发一次偶发抖动，随后在单独运行（4.57s）及上述无并发负载的全仓统一回归（88.093s）中均稳定通过，未修改或放宽测试断言。
- 本轮仍未验证项：Windows `-race`、目标分支远程 GitHub Actions CI（`build.yml` / `sdk-conformance.yml` / `command-center-browser.yml`）、真实 SSH/CLI 宿主机、真实浏览器渲染矩阵（`browsertest`）、外部第三方 Connector 与生产 OTLP Collector、MySQL/Redis 集成测试以及 npm/PyPI/Go 模块正式发包。

## 3.15 阶段 5 可观测性面板加载与失败反馈（2026-12-03）

对应 `ROADMAP.md` 发布门禁 #2。本轮仅修改 Web 可观测性只读展示：指标与追踪分别维护 loading / success / error，任一请求未结束时禁用全局重新加载；追踪翻页不再重新请求指标。成功且为空与加载失败分别渲染，失败保持错误告警和重试入口。

- 在 `web/tests/command-center-a11y.test.mjs` 新增 `Observability results distinguish loading, failure, empty success, and populated success`（SSR 实际渲染四种结果）和 `Observability tracks independent requests and keeps reload pending until both settle`（请求状态、取消守卫和按钮契约）。两项在实现之前均 FAIL。
- 在 `web/` 执行 `npm run test:command-center`：70/70 PASS，0 fail、0 skip（4858.479ms；补齐翻页契约断言后复跑仍为 70/70，3963.8663ms）；`npm run typecheck`、`npm run lint` 均退出 0。
- `npm run build` 退出 0（Vite 21.38s，CommandCenterPage chunk 163.46 kB / gzip 47.78 kB；postbuild 成功）。
- 未修改 API、权限、治理状态机、运行时或数据库；未复跑 Go / SDK 测试，也未完成真实浏览器、屏幕阅读器、实体设备验收，门禁 #2 仍开放。

## 3.16 阶段 5 回放面板查询结果归属与游标反馈（2026-12-03）

对应 `ROADMAP.md` 发布门禁 #2。回放展示用当前组织、项目、任务范围、事件与消息分页游标、刷新版本标识查询；只有与当前标识匹配的成功结果或错误才可显示，无效游标隐藏历史结果并关联输入错误提示。初次及新查询的等待状态明确呈现。服务端回放协议、GET 请求及只读约束不变。

- `web/tests/command-center-a11y.test.mjs` 新增 `Replay view only presents settled results belonging to the current query`（实际调用视图选择函数，覆盖同一查询、旧查询、无效查询、成功与失败）和 `Replay cursor feedback is associated with the input and invalid queries hide stale content`（查询标识、取消守卫、输入与告警关联及禁用契约）。两项实现前均 FAIL。
- `npm run test:command-center`：72/72 PASS，0 fail、0 skip（14222.6496ms）；`npm run typecheck`、`npm run lint` 均退出 0。
- `npm run build` 退出 0（Vite 22.44s；CommandCenterPage chunk 163.84 kB / gzip 48.00 kB；postbuild 成功）。
- 未复跑 Go 或 SDK，也未完成真实浏览器、实体设备或屏幕阅读器验收。

## 3.17 SDK 契约 CI 触发范围（2026-12-03）

对应 `ROADMAP.md` 发布门禁 #4。原 workflow 只在 SDK 目录或自身文件变更时运行，后端契约变更可能没有触发客户端检查；现改为所有 pull request 均运行已有检查，push 覆盖 SDK、Go 源码、`go.mod`、`go.sum`、`LICENSE`、`NOTICE` 与 workflow 本身。没有改动任何 job 的执行命令、测试断言或运行时契约。

- `web/tests/command-center-browser-evidence.test.mjs` 的 `SDK conformance runs for every PR and backend, dependency, or packaging changes on push` 修复前因缺少 Go 源码触发路径 FAIL，修复后 PASS。
- `npm run test:command-center`：73/73 PASS、0 fail、0 skip（5522.8755ms）；使用本机已有 PyYAML 解析更新后的 YAML，确认两个触发器与原三个 job，退出码 0。
- 未运行目标分支 GitHub Actions，未复跑 Go/SDK 运行时测试。M2 的 `-race -timeout 30m -count=1` 已在 `08-Implementation-Status.md` §3.26 的实现状态记录中配置，实际 CI 耗时和 M3 测试稳定性仍未验收。

同日 CI 执行配置补强：增加 SDK 手动触发与三个 job 的显式超时（20/20/40 分钟），Go 工具链对齐 Build 的 `1.26.x`，Go Adapter 测试限时 15 分钟；Build 的 Go CI 子集使用 `-count=1 -p 1 -timeout 20m`，Linux Go / Windows smoke job 分别限时 60 / 40 分钟，race 保留独立 30 分钟超时。新增 `CI test execution has explicit time limits and fresh serial Go coverage`，与触发范围回归一并通过 `node --test web/tests/command-center-browser-evidence.test.mjs`（7/7 PASS、0 fail、0 skip）；另以 PyYAML 结构化解析核验 11 项配置契约，全部满足。未调整发布触发条件、测试业务断言或运行时治理；目标分支 CI 及 M3 墙钟依赖仍待验收。

本次尝试在 Windows 本地运行调整后的全仓 Go CI 命令，等待期间没有取得测试输出，随后中断（退出码 1）；此项不计为通过。

同日 M3 稳定性修复：用户确认后，`TestSubscriptionPerTaskCallAndDurationQuotas` 改为以合成成功结果的 100ms / 160ms 测量值配合原夹具上报 145ms，直接使用实际准入与持久化结算函数。验证计费取大值、配额耗尽不计费、累计 `(1,145)` 与 `(2,305)`、两种独立超限拒绝，并恢复原 2 次 / 250ms 上限继续真实配额耗尽、冷却转派与重试豁免测试。未修改生产代码或放宽原断言。执行 `go test ./internal/commandcenter -tags skipCi -run '^TestSubscriptionPerTaskCallAndDurationQuotas$' -count=5 -v -p 1 -timeout 5m`，最终 5/5 PASS（包耗时 7.691s），首次单跑亦 PASS；`gofmt -l` 无输出。仍未执行全包、race 或目标分支 CI。

随后尝试同包 CLI/订阅额度相关 6 个命名测试的联合回归；此时工作树新增的 `agent_role_test.go` 引用了尚不存在的 `Store.CreateRole`、`Roles`、`UpdateRole`，导致包编译失败（退出码 1），6 项没有开始执行。保留先前 M3 专项通过的快照证据，不把本次联合回归或当前工作树标记为通过。

## 3.18 角色转派校验、审查 M3/m2/m5/m6 闭环与发布前本地统一回归（2026-12-03，schema v30）

完成 `ReassignTask` 目标动态角色校验、`dependency_gates`/`max_rounds` 多端对齐（m2）、Web 级联取消不可逆提示（m5）、`.tmp-*` 清理与 `.gitignore` 收口（m6）以及文档/协议一致性收口后，按当前工作树实跑本地发布前回归：

- **专项与前置校验**：
  - `ReassignTask` 角色约束：`go test ./internal/commandcenter -tags skipCi -count=1 -vet=off -run '^(TestReassignTaskEnforcesTargetAgentRoleConstraints|TestRetryReassign)$' -v` 在 `retry.go` 修复前 FAIL，修复后 PASS（`TestReassignTaskEnforcesTargetAgentRoleConstraints` 0.17s，包耗时 1.712s）。
  - M3：`go test ./internal/commandcenter -tags skipCi -count=5 -vet=off -run '^TestSubscriptionPerTaskCallAndDurationQuotas$' -v` → 5/5 PASS（7.335s）。
  - m2（MCP/A2A）：`go test ./internal/commandcenter -tags skipCi -count=1 -vet=off -run '^(TestMCPProtocolAndToolList|TestMCPToolWritesScopesAndAudit|TestMCPTaskCreateDependencyGates|TestA2ACompositeTeamAndCLI|TestA2ACreateTaskDependencyGates)$' -v` → 5/5 PASS（3.244s）。
- **全仓 Go 构建、静态检查与 CI 门禁**：
  - `gofmt -l internal/commandcenter` 无输出；`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia` 均退出码 0。
  - `go test -vet="asmdecl,assign,atomic,bools,buildtag,cgocall,composites,copylocks,defers,directive,errorsas,framepointer,httpresponse,ifaceassert,loopclosure,lostcancel,nilfunc,shift,sigchanyzer,slog,stdmethods,stringintconv,structtag,testinggoroutine,tests,timeformat,unmarshal,unreachable,unsafeptr,unusedresult" ./... -tags skipCi -count=1 -p 1` → **退出码 0**（其中 `internal/commandcenter` 94.442s、`routers` 3.644s、`sdk/adapter` 9.749s、`internal/teamtemplate` 0.798s、`internal/testenv` 2.883s、`tools/dependencyreport` 0.529s、`tools/skillregistry` 0.600s、`tools/vulnreport` 0.618s）。
- **工具与默认层（不带 `skipCi`）**：
  - `go run ./tools/skillregistry -check` → `skills/registry.json is current (54 skills)`；`go run ./tools/teamtemplate templates/teams/*.json`（全路径展开 3 份）→ 3/3 ok；`go test ./sdk/adapter -tags skipCi -count=1 -v -p 1` → 8/8 PASS（4.718s）。
  - `go test ./internal/commandcenter -count=1 -vet=off` → **PASS**（101.382s）；默认层全仓 run 中其余各包（`routers` 8.925s、`sdk/adapter` 6.319s 等）通过，唯 `internal/commandcenter/browsertest`（`TestCommandCenterResponsivePanelsInBrowser` 8.39s / `8.615s`）与 `util`（`TestChromedpRendersLocalPage` 0.46s / `31.157s`）均因本机沙箱内无头浏览器启动失败（`chrome failed to start:`）而 FAIL。
- **Windows `-race` 实测**：
  - `routers` 在 `CGO_ENABLED=1` 与 UCRT64 工具链下 PASS（15.028s）；单项 `TestReplayHasNoSideEffects` PASS（1.38s / 3.649s）。
  - `internal/commandcenter` 整包 `-race -timeout 30m` 于 75.598s 触发 Windows ThreadSanitizer 运行时故障（`ThreadSanitizer: failed to restore address 0x2184e195c90`）中止；针对 10 个新/修复用例的专项 `-race` 前 9 项 PASS，第 10 项亦因 `ThreadSanitizer: failed to restore address 0x2c79a9f7430` 中止（19.538s）。完整 `-race` 仍依赖目标分支 Linux CI（`build.yml`）。
- **Web 与 SDK**：
  - `web/`：`npm run test:command-center` → **76/76 PASS**（6149.4146ms），`npm run typecheck`、`npm run lint`、`npm run build`（Vite 21.48s，postbuild 成功）均退出码 0。
  - `sdk/typescript/`：`npm test` → **23/23 PASS**（265.6998ms），`tsc --noEmit` 退出码 0，`npm run test:package` → **1/1 PASS**（13258.5758ms）。
  - `sdk/python/`：在 Python 3.12 执行 `python -m unittest discover -s sdk/python/tests -v` → **32/32 OK**（1.040s）；`sdk/python/tests/package_test.py` 因本机 Python 3.12 环境缺少 `setuptools.build_meta` 构建后端而 FAIL（1/1 failed in 8.563s），未做在线下载安装。
- **仍未验证 / 阻塞的发布外部条件**：目标分支远程 GitHub Actions（`build.yml` Linux `-race` / `sdk-conformance.yml` Python 3.12 wheel / `command-center-browser.yml` Chromium 渲染）、真实浏览器/移动与桌面设备渲染交互、真实 SSH 与 OS 级用户/容器权限隔离及真实 CLI 登录态兼容、外部真实 OTLP Collector / Connector、以及 npm/PyPI/Go module 正式发包与按 `AGENTS.md` §3 拆分 `[upstream-touch]` 提交。

## 3.19 撤权终止、派生审计/迁移护栏、角色工作台与发布前复验（2026-12-03，schema v30）

完成 `DisableAdapter` 在途 `VerifyTask` adapter check 终止（`runVerifierPlan`/`signalAdapterRuns`）、`UpdateRole(active=false)` 在途执行终止与 `Start`/`SendMessage`/POSIX 路径基名角色约束、派生依赖取消结构化 `failure_reason` 与 v28 工作区/预算存在性护栏、Web 工作台角色 CRUD/动态绑定/`max_rounds` 配置，以及 `04-Protocol.md`/`AGENTS.md`/`08-Implementation-Status.md`/`CHANGELOG.md`/`internal/commandcenter/README.md`/`CODE_REVIEW_Command_Center_2026-12-02-global.md` 文档收口后，重新执行全量本地验证：

- **格式、构建、静态检查与注册表校验**：
  - `gofmt -l internal/commandcenter controllers/commandcenter.go routers/commandcenter.go` 无输出；`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia` 均退出码 0。
  - `go run ./tools/skillregistry -check` → `skills/registry.json is current (54 skills)`；`go run ./tools/teamtemplate` 校验 `templates/teams/*.json` → 3/3 `ok`（`content-review`、`incident-response`、`research-delivery`）。
- **全仓 Go CI 门禁**（完整 `-vet` 白名单 + `-tags skipCi -count=1 -p 1`）：
  - 退出码 **0**，**26** 个包 `ok`（其中 `internal/commandcenter` `99.441s`、`routers` `8.667s`）、**28** 个无测试文件包、**0** `SKIP`、**0** `FAIL`。
- **默认集成层（不带 `skipCi`）**（`go test ./... -count=1 -vet=off -p 1`）：
  - **27** 个包 `ok`（含 `internal/commandcenter` `103.270s`、`routers` `8.759s`、`sdk/adapter` `6.141s`）、**25** 个无测试文件包、**2** 个包 FAIL（退出码 1）：
    - `internal/commandcenter/browsertest`（`TestCommandCenterResponsivePanelsInBrowser` `8.95s` / 包 `10.073s`）：`chrome failed to start:`。
    - `util`（`TestChromedpRendersLocalPage` `0.40s` / 包 `30.583s`）：`chrome failed to start:`。
- **Windows `-race` 复验**（`CGO_ENABLED=1 CC=gcc`，mingw64-ucrt）：
  - `routers` 全包 `-tags skipCi -count=1`：**PASS**（`15.825s`）。
  - `internal/commandcenter` 全包 `-tags skipCi -count=1` 在 `38.030s` 报 `ThreadSanitizer: failed to restore address 0x1dc93877cd0` 中止；针对本次新增/改动并发路径（`TestRoleDeactivationStopsRunningExecutionAndBlocksStartAndMessages` `5.01s`、`TestDisableAdapterStopsInFlightVerifierCheck` `2.74s`、`TestDerivedDependencyTransitionsUsePlatformActor` `1.79s`）定向 `-race` **3/3 PASS**（包 `10.915s`）。全包 `-race` 仍依赖 Linux CI。
- **Web 与 SDK**：
  - `web/`：`npm --prefix web run test:command-center` → **77/77 PASS**（7261.408ms，新增 `agent roles CRUD, bindings, and max_rounds validation work fail-closed`），`typecheck`、`lint`、`build`（Vite `27.09s`）均退出码 0。
  - `sdk/typescript/`：`npm --prefix sdk/typescript test` → **23/23 PASS**（376.7102ms），`tsc -p sdk/typescript/tsconfig.json --noEmit` 退出码 0；注入本地 `web/node_modules/.bin` 到 `PATH` 后 `npm --prefix sdk/typescript run test:package` → **1/1 PASS**（10518.7655ms；未注入 `PATH` 时直接执行会因 `sdk/typescript` 独立目录未装 `tsc` 报 `'tsc' is not recognized` 失败）。
  - `sdk/python/`：`C:\...\Python312\python.exe -m unittest discover -s sdk/python/tests -v` → **32/32 OK**（1.071s）；`package_test.py` 因本机 Python 3.12 缺少 `setuptools.build_meta` 报 `BackendUnavailable`（1/1 FAIL in 6.807s）。

## 3.20 创新复用增量 A 只读诊断回归（2026-12-03）

落地 `internal/teamtemplate/contracts.go` 与 `internal/commandcenter/evidence_diagnostics.go`（增量 A：纯 Go Apache-2.0 只读契约边界、验收特异性、图投影与证据映射诊断，不改 schema、不增写面、不引外部依赖）后，执行以下验证：

- **格式、构建、静态检查与模板兼容**：
  - `gofmt -l internal/teamtemplate internal/commandcenter` 无输出；`go build ./...`、`go vet ./...` 均退出码 0。
  - `go run ./tools/teamtemplate` → 3/3 `ok`（`content-review`、`incident-response`、`research-delivery`）。
- **CI `-vet` 白名单包回归**（`-tags skipCi -count=1 -p 1`）：
  - `internal/teamtemplate`：**PASS**（`1.175s`，13/13 用例，含 6 项新增契约边界/三态 `consumes`/审查冲突/验收特异性/图投影用例）。
  - `internal/commandcenter`：**PASS**（`96.190s`，含 3 项新增 `StrictExitCode`/`DiagnoseEvidenceBundle`/`DiagnoseTaskEvidence` 只读诊断用例）。
  - `routers`：**PASS**（`8.870s`）。
- **Windows `-race` 定向复验**（`CGO_ENABLED=1 CC=gcc`，mingw64-ucrt）：
  - `internal/teamtemplate` 全包 `-race`：13/13 **PASS**（`2.558s`）。
  - `internal/commandcenter` 新增 3 项只读诊断用例 `-race`：3/3 **PASS**（`6.439s`）。

**2026-12-03 契约可移植性补验**：新增 `internal/teamtemplate/serialization_test.go`。修复前，未声明的 `consumes` 被编码为 `null`，3/3 仓库模板与合成契约往返均失败；JSON Schema 缺少四项实际契约字段。修复后执行 `go test ./internal/teamtemplate -tags skipCi -count=1 -v`，16/16 顶层测试 PASS（1.930s；全部子测试通过，含 `TestConsumesJSONPreservesDeclaration`、`TestPortableTeamTemplatesSurviveJSONRoundTrip`、`TestTeamSchemaMatchesContractJSONFields`），`go run ./tools/teamtemplate` 3/3 ok。另复跑既有 `TestStrictExitCodeRejectsBooleansStringsFloatsAndNull`、`TestDiagnoseEvidenceBundleValidatesSourceProtocolFlagsAndCoverage`、`TestDiagnoseTaskEvidenceIsReadOnlyAndRequiresObjectiveVerification`，3/3 PASS（`internal/commandcenter` 2.304s）。Schema 测试使用标准库检查字段、必填项、嵌套引用、枚举与严格对象结构，不声称执行第三方 JSON Schema 校验器。未新增依赖、生产行为、权限或 DB schema，未复跑全仓/远程 CI。

## 3.21 创新复用增量 C：独立只读 Git 快照诊断（2026-12-03）

```powershell
go test ./internal/commandcenter/gitdiagnostics -tags skipCi -count=1 -v
go test ./internal/commandcenter/gitdiagnostics -count=1 -run '^TestCompareRealGitWorktreeFixtures$' -v
go test -race ./internal/commandcenter/gitdiagnostics -tags skipCi -count=1
go vet -tags skipCi ./internal/commandcenter/gitdiagnostics
go build ./internal/commandcenter/gitdiagnostics
```

- 先写 8 项离线单测，尚未实现模块时编译失败；实现后 8/8 PASS（6.018s，所有子场景通过）。覆盖 Git NUL 原始路径、重命名/复制顺序、畸形与大小上限、POSIX/Windows/UNC 规范化及命名空间隔离、完整对象 ID、精确与组件级父子冲突、忽略项、未合并路径、不同 ID/对象格式、未提供状态、稳定排序、输入不变及重叠超限。禁止将空结果等同于无真实冲突。
- 默认集成层 `TestCompareRealGitWorktreeFixtures` 在本机 Git `2.56.1.windows.1` 的两个临时合成 worktree 实际运行：**PASS**（2.01s，包 3.554s）。仅测试夹具创建合成 Git 仓库/提交、启动 Git；不读用户/系统 Git 配置，不连接网络，`--no-optional-locks` 采集状态。断言 common dir 相同、HEAD 相同、重命名目标/源字段正确、两个预期文件重叠、诊断前后两个 worktree 状态/HEAD/common dir 不变。缺失 Git 时 `internal/testenv.RequireBinary` 显式 SKIP，该用例不进入 `skipCi`，8 项纯函数仍执行。
- Windows `-race`（`-tags skipCi`）退出 0（7.400s）；上述 `go vet`、`go build` 均退出 0。既有 `TestDiagnoseTaskEvidenceIsReadOnlyAndRequiresObjectiveVerification`、`TestTaskDependencyGraphIsCreateOnlyAndAcyclic`、`TestReplayHasNoSideEffects` 定向 3/3 PASS（`internal/commandcenter` 3.156s）；该定向命令其他包无匹配用例，不计入通过数量。
- 本轮没有生产仓库采集、读写 API、Adapter 调用、数据库变更或任务调度联动。真实 Git 对象存在/类型、跨宿主采集、不同版本的已提交差异、真实文件别名、内容级合并或接口语义冲突、全仓回归与目标分支 CI 未验收；无新增 FR 完成或发布门禁关闭。来源文档：[git-status](https://git-scm.com/docs/git-status)、[git-rev-parse](https://git-scm.com/docs/git-rev-parse)。

## 3.22 创新复用增量 C（Store 侧只读任务图与事实冲突诊断回归，2026-12-03）

落地 `internal/commandcenter/conflict_diagnostics.go` 与 `internal/commandcenter/conflict_diagnostics_test.go`（与独立纯函数包 `internal/commandcenter/gitdiagnostics` 互补，提供复用 `TaskGraph`/`TaskFacts` 的 Store 侧只读 `(*Store).DiagnoseProjectConflicts`、512 项有界 `RepoKeyCache`、`ParsePorcelainV1Records`/`ReadGitCommonDir`/`IsFullGitObjectID` 与文件范围/基线漂移/过期审查冲突诊断；零外部依赖、零 `os/exec`、零 schema/写面变更）后，执行以下验证：

- **格式、全仓构建与静态检查**：
  - `gofmt -l internal/commandcenter` 无输出；`go build ./...`、`go vet ./...` 与 `go vet ./internal/commandcenter ./routers ./internal/teamtemplate` 均退出码 **0**。
- **定向单测与 Windows `-race`**（`CGO_ENABLED=1 CC=gcc`，mingw64-ucrt）：
  - 新增 5 项单测（`TestParsePorcelainV1RecordsHandlesRenamesCopiesUnmergedAndMalformed`、`TestReadGitCommonDirNamespacesAndUnverifiedFallback`、`TestIsFullGitObjectID`、`TestDiagnoseWorkspaceConflictsDetectsOverlapDriftDirtyTreeAndStaleReview`、`TestDiagnoseProjectConflictsIsReadOnlyAndDetectsLiveOverlapsAndStaleReviews`）：常规 5/5 **PASS**（`3.035s`）；`-race` 5/5 **PASS**（`8.137s`）。
- **CI `-vet` 白名单包回归**（`-tags skipCi -count=1 -p 1`）：
  - `internal/commandcenter`：**PASS**（`102.540s`）。
  - `routers`：**PASS**（`8.917s`）。

**2026-12-03 严格解析复用补验**（上述全包/race 为接线前的历史快照）：新增 `conflict_status_validation_test.go`，接线前 3 项测试均失败：缺失/截断/异常状态可能被标记为 `Clean`、JSON 编码丢失显式空状态、零对象 ID 被接受。项目层改用 `gitdiagnostics.ParsePorcelainV1Z`、`NormalizeObjectID` 后，前述既有 5 项与新增 `TestDiagnoseWorkspaceConflictsRequiresCompleteStatusObservation`、`TestTaskWorkspaceSnapshotJSONDistinguishesMissingAndObservedEmpty`、`TestConflictDiagnosticRejectsZeroObjectID` 合计 8/8 PASS（3.878s，全部子项通过）；`go vet -tags skipCi ./internal/commandcenter ./internal/commandcenter/gitdiagnostics` 退出 0。保留原宽容解析辅助函数，但不用于项目完整性检查；未修改 TaskGraph/TaskFacts 权限或治理。接线后未复跑全包、全仓、远程 CI 或项目包完整 race。

## 3.23 增量 C 审查版本不可比诊断（2026-12-03，复验通过）

`TestDiagnoseWorkspaceConflictsReviewRequiresComparableHead` 覆盖 review 与 HEAD 的六种组合。新增只读诊断在 HEAD 未提供、无效或对象格式不同的情况下提示无法验证版本，不将其作为已确认过期，不改变真实 review 状态。

```powershell
go test ./internal/commandcenter -tags skipCi -run '^TestDiagnoseWorkspaceConflicts' -count=1 -v -timeout 2m
go test ./internal/commandcenter -tags skipCi -run '^Test(ParsePorcelainV1Records|ReadGitCommonDir|IsFullGitObjectID|DiagnoseWorkspaceConflicts|DiagnoseProjectConflicts|TaskWorkspaceSnapshotJSON|ConflictDiagnosticRejectsZeroObjectID)' -count=1 -v -timeout 2m
go test ./internal/commandcenter/gitdiagnostics -count=1 -v -timeout 2m
gofmt -l internal/commandcenter/conflict_diagnostics.go internal/commandcenter/conflict_diagnostics_test.go
```

- 初次专项测试因非本次变更的 `capability_stats.go:119`（`undefined: TaskState`）及 `capability_evidence_test.go:81`（`undefined: capabilityObjectiveAccepted`）构建失败，退出 1，未执行断言。
- 最新工作树已消除上述构建阻塞；首次复验 3/3 顶层诊断测试 PASS（0.543s），其中新增测试 6/6 子场景 PASS。
- 扩大至 C 项目侧 9/9 顶层测试 PASS（4.164s），包含 `TestDiagnoseProjectConflictsIsReadOnlyAndDetectsLiveOverlapsAndStaleReviews` 和状态完整性等既有回归。独立 `gitdiagnostics` 9/9 顶层测试 PASS（2.654s），包含真实临时 Git worktree 夹具；两组命令均退出 0、无 SKIP。
- 两份修改文件的格式检查退出 0，无输出。此次复验未修改其他增量，未复跑全仓 CI、`-race` 或外部运行时。
- 本轮另检查 Python wheel 环境：本机 `py -0p` 未发现安装的解释器，未安装依赖、未运行 wheel 测试。先前的 wheel 验收记录不变，门禁仍开放。

## 3.24 增量 D 第一增量：客观证据能力统计（2026-12-03）

```powershell
go test ./internal/commandcenter -tags skipCi -count=1 -run '^TestCapability' -v
go test -race ./internal/commandcenter -tags skipCi -count=1 -run '^TestCapability'
go vet -tags skipCi ./internal/commandcenter
```

- 开发初期同期工作树 `TaskState`、`capabilityObjectiveAccepted` 未完整定义，构建失败（退出 1，非测试通过）；修复类型/接线后新增纯分类测试通过，但两项 Store 测试证明摘要计数与缺验收证据混淆、内容行摘要自洽却不匹配原成果行时被误计。修复后重新运行 `TestCapability*`：**8/8 PASS**（包 11.584s，含 20 个纯分类子场景，全部通过）。`go vet -tags skipCi ./internal/commandcenter` 退出 0。
- 覆盖：Human 与项目范围读权限、Mock 拒绝、自述消息不进入统计、零样本 rate 为 nil、5 样本以下提示、终态/版本返工/历史执行记录、当前版本与 SHA-256 绑定、无客观检查的通过记录不计覆盖、最新失败不被旧通过掩盖、过期/旧导入 review 不计覆盖、同哈希旧版无效、已存摘要篡改或不同原始哈希、明确来源/未归属 legacy、Task/lease/budget/events 前后不变。
- 命名测试见 `08-Implementation-Status.md` §3.34。所有测试仅使用临时 SQLite、合成内容与已有本地测试 helper；统计不执行 Adapter、不读取 Agent 消息或持久化建议，没有运行真实模型。
- 同一源码快照 Windows 定向 `-race` 退出 0（20.869s，8 项能力统计用例）；既有 `TestTaskFactsSeparatesAgentClaimsHarnessEventsAndObjectiveEvidence`、`TestVerifierRevisionInvalidatesPriorVerificationEvenWithSameHash`、`TestReplayHasNoSideEffects` 3/3 PASS（9.735s）。不是全包 `-race` 或全仓 CI。
- 未改 schema 或治理，未复跑全仓/远程 CI；生产规模/分页、准确的历史尝试归因、Web/API/SDK 与创新对照 benchmark 尚未验收。指标是非权威事实覆盖提示，不等于真实能力评分或统计显著性。

## 3.25 阶段 5 注意力面板查询归属及计数反馈（2026-12-03）

对应 `ROADMAP.md` 发布门禁 #2。注意力面板将成功结果和错误绑定到当前组织、项目、刷新版本；只有成功读取才显示审批/接管/告警真实计数（包括真实空集的 0），加载、失败及旧查询结果不显示计数。请求取消守卫与原只读 API 保持不变。

- `web/tests/command-center-a11y.test.mjs` 新增 `Attention counters reflect only successful results from the current query`（SSR 计数展示、查询归属、空集与失败）及 `Attention panel binds displayed data and errors to the current organization and project`（查询标识、取消守卫、展示契约），修复前 2/2 FAIL。
- `npm run test:command-center`：79/79 PASS、0 fail、0 skip（6316.9285ms）；`npm run typecheck`、`npm run lint` 均退出 0。
- `npm run build` 退出 0（Vite 19.62s；CommandCenterPage chunk 176.91 kB / gzip 51.29 kB，postbuild 成功）。
- 本轮未复跑 Go/SDK 套件、真实 Chromium、实体设备或屏幕阅读器。另检查本地 Python 环境：发现可运行的 UV 管理 Python 3.13.17（有 pip、无 setuptools），未发现门禁指定的 3.12，UV 列举解释器时缓存写入被拒，pip 本地构建 wheel 缓存为空；未安装依赖、未执行 Python wheel 验收，外部门禁不变。

## 3.26 增量 D 第二增量：只读能力统计最终接线与合成质量门对照 Benchmark 回归（2026-12-03，schema v30）

完成 `internal/commandcenter/capability_stats.go`、`capability_stats_test.go`（与 `capability_evidence.go`/`capability_evidence_test.go` 对齐 `capabilityObjectiveAccepted` 与唯一租约/脱敏对比）、以及 `benchmark/quality_bench.go`、`quality_bench_test.go`（`-suite quality-gate` 合成对照）后，执行以下验证：

- **能力统计与客观接受分类专项**：
  - `go test ./internal/commandcenter -tags skipCi -count=1 -vet=off -run '^TestCapability' -v` → **8/8 顶层测试 PASS**（包 `7.011s`，含 20 项子场景）。
- **合成对照 Benchmark 单元测试与实测对比**：
  - `go test ./benchmark -count=1 -v` → `TestQualityGateBenchmarkComparison` **PASS**（`4.43s`，包 `5.660s`）。
  - `go run ./benchmark -suite quality-gate -tasks 40 -workers 4 -work-ms 0` → 退出码 `0`：
    - `plain_orchestration`：`tasks=40`，错误验收率 `60.0%`，失效证据检出率 `0.0%`，返工 `8`，人工介入 `0`，重复副作用 `0`，消耗预算 `72`，失败样本 `8`，`correct=true`。
    - `contract_evidence_gates`：`tasks=40`，错误验收率 `0.0%`，失效证据检出率 `100.0%`，返工 `32`，人工介入 `32`，重复副作用 `0`，消耗预算 `120`，失败样本 `8`，`correct=true`。
    - 如实声明 `unmeasurable`: `[model_reasoning_quality live_provider_token_cost real_os_sandbox_isolation production_ssh_latency]`。
  - `go run ./benchmark -suite quality-gate -tasks 20 -workers 2 -work-ms 0 -json` → 退出码 `0`；`go run ./benchmark -suite all -tasks 8 -workers 2 -work-ms 0`（`sequential`/`parallel`/`dag`）向后兼容 PASS。
- **Windows `-race`（`CGO_ENABLED=1 CC=gcc`，mingw64-ucrt）**：
  - `benchmark` 全包 `-race -count=1` → **PASS**（`12.195s`）。
  - `internal/teamtemplate` 全包 `-race -count=1` → **PASS**（`2.562s`）。
  - `internal/commandcenter -race -count=1 -run '^TestCapability'` → **8/8 顶层测试 + 20 项子场景全部 PASS**（`13.229s`）。
- **全仓构建、静态检查与 CI 门禁回归**：
  - `gofmt -l internal/commandcenter benchmark` 无输出；`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia` 均退出码 `0`。
  - `go test -vet="asmdecl,assign,atomic,bools,buildtag,cgocall,composites,copylocks,defers,directive,errorsas,framepointer,httpresponse,ifaceassert,loopclosure,lostcancel,nilfunc,shift,sigchanyzer,slog,stdmethods,stringintconv,structtag,testinggoroutine,tests,timeformat,unmarshal,unreachable,unsafeptr,unusedresult" ./... -tags skipCi -count=1 -p 1` → **退出码 `0`**（`internal/commandcenter` `101.990s`、`benchmark` `5.551s`、`gitdiagnostics` `0.357s`、`internal/teamtemplate` `1.092s`、`routers` `8.682s`、`sdk/adapter` `4.936s` 等全部 `ok`）。
- **未验证边界**：未复跑真实模型连接、真实 CLI/SSH 环境、浏览器/Chromium 渲染、Python wheel 打包或目标分支远程 GitHub Actions；合成对照不能代替真实生产模型或大规模历史任务统计。

## 3.27 目标分支 CI checkout 与触发条件回归（2026-12-03）

- **远程证据（只读核对）**：目标仓库默认分支为 `main`；该分支所查提交 `4e104a28f38c…` 对应 SDK 运行 `47101334268` 与浏览器运行 `47101334270`。TypeScript、Python、Go 契约和浏览器四个 Job 均在 checkout 阶段退出，后续测试未执行。Python Job 日志中的 Git 版本为 `2.56.1`，普通初始化后无法获取事件指定的 64 字符提交 ID。未取得远程 Git 对象格式元数据，不将兼容性判断记作已证明的远程修复结果。Build 工作流原 push 分支仅为 `master`。
- **回归命令**（`web/`）：`node --test --test-name-pattern 'CI validation jobs use|CI push validation covers' tests/command-center-browser-evidence.test.mjs`。`CI validation jobs use the pinned checkout release with SHA-256 repository support` 与 `CI push validation covers main and master without enabling fork releases` 在修复前均 FAIL；改动后随 `npm run test:command-center` 全量通过。覆盖四份工作流的十个普通验证 Job、两个目标分支，以及既有上游限定发布条件。
- **实跑结果**：`npm run test:command-center` → 退出码 `0`，**81 PASS / 0 FAIL / 0 SKIP**，约 `4.5s`。使用已有 `js-yaml` 解析四份工作流，与 HEAD 的结构对照通过：只有预期 checkout 引用与两份工作流的 push 分支字段变化，无新增依赖或测试条件放宽。
- **未验证**：未将本地修复同步至远程，未重新执行 GitHub Actions；本次无 Go、SDK 或 Web 产品源码改动，因此未重复运行其余构建与集成验收。目标分支 CI、Linux `-race`、Python wheel 和真实浏览器矩阵继续作为开放门禁，不能用配置回归替代。

## 3.28 增量 D：合成质量门 v2 报告的覆盖对账与重复运行（2026-12-03）

```powershell
go test ./benchmark -count=1 -v
go test -race ./benchmark -count=1
go vet ./benchmark
go run ./benchmark -suite quality-gate -tasks 40 -workers 4 -work-ms 0 -json
go run ./benchmark -suite all -tasks 8 -workers 2 -work-ms 0
```

- 测试先行，尚未定义覆盖报告时编译退出 1；实现后 `go test ./benchmark` **6/6 PASS**（6.190s），原质量对照测试保留并增加两臂完整覆盖/精确计数断言，另新增 `TestQualityObservationAccountingIncomplete`、`TestQualityObservationAccountingRejectsUnexpectedAndMisboundOutcomes`、`TestQualityObservationAccountingComplete`、`TestQualityObservationWorkloadIdentity`、`TestQualityWorkersRetainFailureAndUnattemptedPlan` 五项。worker 中断夹具保留计划身份、错误和后续未尝试项；汇总不以部分数据输出 0% 或完整率。`go test -race` 退出 0（12.918s），`go vet` 退出 0，原吞吐三套件 CLI 均 `correct=true`。
- 40 任务/4 worker/0ms JSON 实际独立运行两遍，均退出 0：报告版本 `openagent.quality-gate/v2`，计划 SHA-256 `767921957aaeadacd296d903931097c32c0bd282d097879b5b6435d90c65e7f1`。两次每臂 `coverage.planned/attempted/state_observed/evaluated=40/40/40/40`，`expected_fixture_failures=8`，其余覆盖异常项为 0；每场景 8 个，`metrics_complete=true`。对账比较包括所有逐场景计数、两项比率、返工、人工介入、重复副作用、预算与预期失败数，结果一致（不比较耗时或生成时间）。

| 完整合成样本指标（两次一致） | 普通编排 | 契约/证据质量门 |
|---|---:|---:|
| 已评估 / 计划 | 40/40 | 40/40 |
| Completed / 预期终止 | 32 / 8 | 32 / 8 |
| 错误验收率 | 24/40 (60%) | 0/40 (0%) |
| 失效证据检出率 | 0/32 (0%) | 32/32 (100%) |
| 返工 / 额外人工介入 | 8 / 0 | 32 / 32 |
| 重复副作用 | 0 | 0 |
| 预算消耗 / 预留 | 72 / 0 | 120 / 0 |

另执行 `go run ./benchmark -suite quality-gate -tasks 8 -workers 2 -work-ms 0`（退出 0），终端 v2 版本、计划摘要及 `eval=8/8` 对账列均正常显示；`n/a` 分支由上述不可用率测试覆盖。该比较使用人为设计的故障与脚本决策。`Correct` 表示实验覆盖与被检查不变量正常，不表示普通臂不存在错误验收；人工介入只计故障检测后的脚本额外介入，不是所有人审阅次数或人工工时。未复跑全仓/远程 CI、生产模型/真实 Harness 或大规模场景；无治理代码/schema 变更。详见 `benchmark/README.md`。

## 3.29 Python SDK 跨解释器 Wheel 与最低版本 CI 回归（2026-12-03）

- **配置依据**：包最低 Python 版本为 3.9；[setuptools 83.0.0 发布记录](https://setuptools.pypa.io/en/latest/history.html#v83-0-0) 要求 Python >=3.10。[GitHub Python 构建清单](https://github.com/actions/python-versions/blob/main/versions-manifest.json) 确认 3.9.25 提供 Linux x64 Ubuntu 24.04 构建；`setup-python@v5` 的 `action.yml` 明确提供绝对路径 `python-path` 输出。CI 保留原 3.12 单测和构建验收，用新版后端生成同一个 Wheel，增加 3.9.25 单测与独立离线消费校验，20 分钟 Job 时限、触发条件、其他 Job 和权限不变。
- **新增回归**：`sdk/python/tests/test_package_configuration.py` 的 `test_default_consumer_is_the_build_interpreter`、`test_explicit_consumer_preserves_the_build_interpreter`、`test_incomplete_or_invalid_explicit_consumer_is_rejected`（六组无效配置）、`test_consumer_rejects_unexpected_python_version_before_sdk_import`；修复前缺少计划函数导致导入失败，修复后全部 PASS。Web `Python SDK CI verifies the minimum runtime using the modern-built wheel` 修复前 FAIL（旧 runner 与配置），修复后 PASS。原有超时回归仍检查 Python Job 上限为 20 分钟。
- **本机实跑**（Windows，未安装新依赖）：
  - `python -m unittest discover -s sdk/python/tests -v`，Python 3.14.7 → **36/36 OK**（1.412s）；已安装的 Python 3.12.10 同命令 → **36/36 OK**（1.574s）。3.14 上既有 HTTP 302 资源清理提示不计为失败。改动前同机 32/32 和默认 Wheel 测试 1/1 已恢复通过。
  - Python 3.14.7 / pip 26.2.1 / setuptools 83.0.0 执行 `python sdk/python/tests/package_test.py -v`，设置 `CC_SDK_CONSUMER_PYTHON` 为已安装的 Python 3.12.10 绝对路径，`CC_SDK_CONSUMER_VERSION=3.12` → **1/1 OK（155.725s）**，日志分别确认 `Verified offline wheel consumer: Python 3.14` 与 `Python 3.12`。一次核验 Wheel 内容和许可证；两个隔离环境均验证安装后版本、零运行时依赖与合成只读 API，不访问包索引。
  - `web/` 中 `npm run test:command-center` → **82 PASS / 0 FAIL / 0 SKIP**（7.841s）；已有 `js-yaml` 解析 SDK 工作流并校验触发、权限、TypeScript/Go Job（保留已审核 checkout 固定版本）、Python Job 时限与双版本步骤，通过。
- **未验证边界**：本次运行使用实际可用的本机 3.12/3.14 解释器，未下载 3.9 或更改构建环境；目标 CI 的 3.9.25、3.12 构建与跨版本消费仍需远程运行证明。未重新执行 Linux `-race`、真实浏览器或 SDK 正式发布，现有外部门禁继续开放。

## 3.30 本轮全工作区收口统测回归（2026-12-03，schema v30）

对照当前工作区（`42db5702` 之上的 `openagent.quality-gate/v2` 观测分类与 CI checkout SHA-pin 测试更新）及同步收口文档后，按最后一次代码状态下重新执行本地统一回归：

- **格式、构建、静态检查与注册表/模板校验**：
  - `gofmt -l benchmark internal/commandcenter internal/teamtemplate` 无输出；`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia` 均退出码 `0`。
  - `go run ./tools/skillregistry -check` → `54 skills`；`go run ./tools/teamtemplate` 校验 3 份团队模板 3/3 `ok`。
- **Benchmark v2 专项、`-race` 与 CLI 运行**：
  - `go test ./benchmark -count=1 -v` → **6/6 PASS**（`5.529s`）；`go test -race -count=1 -v ./benchmark` → **6/6 PASS**（`14.886s`，包含 `TestQualityWorkersRetainFailureAndUnattemptedPlan` 等全部观测分类与对照测试）。
  - `go run ./benchmark -suite quality-gate -tasks 40 -workers 4 -work-ms 0` → `openagent.quality-gate/v2`，`workload=767921957aaeadacd296d903931097c32c0bd282d097879b5b6435d90c65e7f1`，`plain_orchestration`（`eval=40/40, err_apprv=60.0%, inv_det=0.0%, rework=8, human=0, dup_eff=0, spent=72, failed=8, correct=true`）对比 `contract_evidence_gates`（`eval=40/40, err_apprv=0.0%, inv_det=100.0%, rework=32, human=32, dup_eff=0, spent=120, failed=8, correct=true`），退出码 `0`。
  - `go run ./benchmark -suite quality-gate -tasks 20 -workers 2 -work-ms 0 -json` 退出码 `0`；`go run ./benchmark -suite all -tasks 8 -workers 2 -work-ms 0`（`sequential` `363.6ms`、`parallel` `380.6ms`、`dag` `367.4ms`）向后兼容通过。
- **全仓 Go CI 门禁回归**：
  - `go test -vet="asmdecl,assign,atomic,bools,buildtag,cgocall,composites,copylocks,defers,directive,errorsas,framepointer,httpresponse,ifaceassert,loopclosure,lostcancel,nilfunc,shift,sigchanyzer,slog,stdmethods,stringintconv,structtag,testinggoroutine,tests,timeformat,unmarshal,unreachable,unsafeptr,unusedresult" ./... -tags skipCi -count=1 -p 1` → **退出码 `0`**（`benchmark` `5.261s`、`internal/commandcenter` `100.738s`、`gitdiagnostics` `0.865s`、`internal/teamtemplate` `2.374s`、`routers` `19.764s`、`sdk/adapter` `34.334s`、`util` `9.692s` 等全部通过）。
- **Web 与双语言 SDK**：
  - `web/`：`npm run test:command-center` → **82/82 PASS**（`5859.516ms`，含 `Python SDK CI verifies the minimum runtime using the modern-built wheel`），`npm run typecheck`、`npm run lint`、`npm run build`（Vite `31.53s`，postbuild 成功）均退出码 `0`。
  - `sdk/typescript/`：`npm test` → **23/23 PASS**（`258.2025ms`），`tsc --noEmit` 退出码 `0`，`npm run test:package` → **1/1 PASS**（`13920.92ms`）。
  - `sdk/python/`：Python 3.12 `unittest` → **36/36 OK**（`1.418s`，含 `test_package_configuration.py` 4 项跨版本配置校验）。
- **仍未验证的外部发布条件**：目标分支远程 GitHub Actions（`build.yml` Linux `-race` / `sdk-conformance.yml` / `command-center-browser.yml`）、真实 Chromium 与真实设备辅助技术交互、真实 SSH/OS 权限隔离与生产 OTLP/Connector 部署仍为开放发布门禁。

## 3.31 Linux `-race` CI 具名证据与跨平台声明回归（2026-12-04）

Linux 发布 Job 保留全量包测试命令、30 分钟测试超时及 60 分钟 Job 超时，增加结构化日志与独立验收：

```bash
set -euo pipefail
go test -race -timeout 30m -count=1 -json ./internal/commandcenter | tee "$RUNNER_TEMP/command-center-race.jsonl"
go run ./tools/ccrace-evidence "$RUNNER_TEMP/command-center-race.jsonl"
```

- `tools/ccrace-evidence` 依标准 `go test -json` / `cmd/test2json` 事件格式只读核对预期包的 start/pass、每个已观察测试的 run/终态与 28 个必验名称（九条不变量的代表测试、并发/配额回归、`TestMockHarnessFailureFixtures` 及十个子场景）。允许的唯一既有平台 SKIP 是 `TestLocalAdapterMemoryQuotaTerminatesRealProcess` 的明确 Windows-only 原因；该项不计入 PASS，`TestLocalAdapterMemoryQuotaDeclarationRejectsOtherPlatforms` 与 `TestLocalAdapterQuotaDeclarations` 都必须通过。拒绝任意其他跳过、必验项缺失、失败、截断或乱序日志，成功/普通失败均保留 CI JSONL artifact `command-center-race-evidence`。这是一份最小必验清单而非测试筛选器；不允许将选跑/合成日志当作完整 Linux 门禁，OS 与 race 插桩由 CI runner/命令证明。
- **跨平台回归纠正**：源码 `runtime_types.go` 对其他平台非零内存和 CPU cap 返回 `ErrUnsupported`；原 `TestLocalAdapterQuotaDeclarations` 在 Linux 给 CPU 0/1/100 都附加 64 MiB 内存，首个用例已与该契约冲突。改后 Windows 原组合配额注册、边界值和受限进程运行断言保留并校验持久化值；非 Windows 用零内存独立断言非零 CPU（1/100/80）拒绝、非法 CPU（-1/101）无效，明确注册零 CPU/内存后验证正常执行。未放宽生产约束、增加 SKIP 或修改原内存拒绝测试。
- **测试先行与实测**：实现前 Go 新回归缺少校验函数而编译失败，Web CI 配置新增断言 FAIL；最终 `go test ./tools/ccrace-evidence -count=1` **6 个顶层测试全通过**（含 28 个必验名称逐项缺失子测试，1.333s），`go vet ./tools/ccrace-evidence ./internal/commandcenter` 退出 0，`npm run test:command-center` **83/83 PASS、0 SKIP**（6.272s），已有 `js-yaml` 解析 `build.yml` 并检查 race 命令、runner、artifact/失败保留条件通过。
- **本机真实事件流复验（Windows / Go 1.27.4，非 `-race`）**：`go test -mod=readonly -json ./internal/commandcenter -tags skipCi -count=1 -p 1 -timeout 10m` 全包运行两遍，分别在配额测试修正前、修正后成功退出 0；最终包耗时 111.070s（含构建与捕获的外部计时 116.8s），`TestLocalAdapterQuotaDeclarations` PASS（0.70s）。两遍 `go run ./tools/ccrace-evidence <本地 JSONL>` 均退出 0，`required_passed=28`、`passed=402`、`skipped=[]`（计测试与子测试事件，不含包 PASS）。最终本地原始 JSONL 是临时测试日志，391,854 bytes，SHA256 `36D52324717EDD2F2D999ADEC5726F2ED371091C522A978FBB135FB15AA40FCD`；不提交合成日志或环境临时目录。
- **未验证**：本机 WSL 查询返回 `Wsl/E_ACCESSDENIED`，未运行 Linux/`-race` 或远程 CI，也未再次验证真实浏览器、SDK 发包和外部运行时。本轮不改变生产实现/schema/权限，不把本机正常测试流或合成 Linux SKIP 夹具当作 Linux 已通过的证据；目标分支远程门禁仍开放。

## 3.32 两语言 SDK 真实回环 HTTP 契约验收（2026-12-04）

从仓库根目录运行（无需实际 Beego 进程、外部网络或真实凭证）：

```powershell
go test ./sdk/conformance/runner -tags skipCi -count=1 -timeout 2m
go vet ./sdk/conformance/runner
go run ./sdk/conformance/runner
```

本机 Python 默认别名不可执行，实测使用 `go run ./sdk/conformance/runner -python C:\Users\15073\AppData\Local\Programs\Python\Python312\python.exe`；CI 安装 Node 22/Python 3.12 后使用 PATH 默认解释器。

- **测试与门禁设计**：`sdk/conformance/runner` 使用真实 MCP/A2A 处理器、合成 SQLite 库、标准库 loopback HTTP listener 和最小 scope 的临时合成 Token，执行同一共享 fixture 的现有 TS/Python live 脚本，不注入 mock transport；子进程环境仅保留 OS 运行所需白名单，覆盖 CC_BASE_URL/CC_TOKEN/CC_PROJECT/CC_RUN_ID，排除真实凭证、代理和语言 hook，90 秒总时限。验证每端八项 PASS、跨语言结果及 MCP/A2A 回放计数一致；数据库首轮仅产生一个 task、一条 message、两条新增 domain events，第二轮同幂等键后状态、版本、消息与完整事件流不变；最后撤销并验证 Token 拒绝，清理临时库。验收脚本缺失、解释器不可用、非法/部分报告或额外事件均显式失败，无 SKIP。`go-contract` Job 新增此门禁，保留原 Go SDK 验收、40 分钟时限和触发范围。
- **测试先行**：新增 Go 测试实现前因缺验证函数编译失败，Web `SDK CI runs both language clients against the isolated Go loopback fixture` 修复前 FAIL；事件差分测试也先因缺实现 FAIL。最终 `go test ./sdk/conformance/runner -tags skipCi -count=1 -timeout 2m` 7 个具名顶层测试全 PASS（1.712s），覆盖缺项/重复/乱序、错误绑定、无效任务/回放观测、语言间报告不一致、额外/缺失事件、子进程环境及诊断脱敏。`go vet ./sdk/conformance/runner` 退出 0。
- **真实联调复现**：Windows/Go 1.27.4，Node 24.20.0 与 Python 3.12.10。最终实现运行两次，退出均为 0（含构建外部计时 5.62s / 1.99s），均返回 `{"fixture":"go-http-loopback","typescript_steps":8,"python_steps":8,"task_count":1,"message_count":1,"task_version":1,"project_events":3,"idempotent":true}`。另用不存在的 Node 解释器实跑，明确退出 1；两次验收后临时 fixture 目录残留数为 0。
- **前端/SDK 回归**：Web `npm run test:command-center` **84/84 PASS**（5.425s、0 SKIP）；TypeScript `npm test` **23/23 PASS**（274.409ms）、`npm run typecheck` 退出 0；Python 3.12 `unittest` **36/36 OK**（1.583s）；使用已有 `js-yaml` 校验 SDK CI YAML 及原 Go 合同步骤和新增命令通过。未改软件 SDK 的运行时代码或生产权限/状态机，不新增依赖。
- **尚未执行**：本地回环脚本走的是 SDK 源码客户端至 Go HTTP 处理器，并非安装包或整个 Beego 宿主会话/中间件；原独立 Wheel/tarball、真实 Beego、外部部署、目标 CI Node 22 / Linux 运行均需分别核验。2026-12-04 目标 `main` 仍停于 `4e104a28f38c…`，旧 SDK 和浏览器 run failure，未提交/推送任何新改动。

## 3.33 增量 B 可移植恢复证据只读诊断回归（2026-12-05）

按 `AGENTS.md` §8 确认的设计决策（现有预算状态机制、仅客观证据引用、人工接管单写者）实现只读诊断，不新增 schema/写面。

```bash
go test ./internal/commandcenter -run 'TestDiagnoseRecoveryEvidence|TestTaskRecoveryEvidence' -count=1 -v
go vet ./internal/commandcenter
go build ./...
go test -vet=off ./... -tags skipCi -count=1 -p 1
```

- 九个具名测试 PASS：`TestDiagnoseRecoveryEvidenceAcceptsStableObjectiveReferences`、`TestDiagnoseRecoveryEvidenceRejectsChangedOrUnverifiedArtifact`、`TestDiagnoseRecoveryEvidenceRejectsStaleReviewAndMissingVerification`、`TestDiagnoseRecoveryEvidenceRejectsContextFileSnapshotsAndAgentClaims`、`TestDiagnoseRecoveryEvidenceEnforcesSingleWriterAndBudgetState`、`TestTaskRecoveryEvidenceIsReadOnlyAndObjectiveOnly`、`TestDiagnoseRecoveryEvidenceRejectsUnknownTaskState`、`TestDiagnoseRecoveryEvidenceRequiresAuditReferenceOnInterruption`、`TestTaskRecoveryEvidenceAuditRefsAreSortedAndDeduplicated`。覆盖稳定客观引用接受、成果身份变化/未验证成果拒绝、过期审查与缺失验证拒绝、上下文/文件快照/自述混入拒绝且不序列化、控制租约换主/配额状态变化/版本回退拒绝、未知任务状态拒绝、中断必须带审计引用、审计引用排序去重、Human-only 读取与事件/任务零副作用。
- 实测：新增测试 9/9 PASS（3.463s）；`go vet ./internal/commandcenter` 退出 0；`go build ./...` 退出 0；全仓 CI 等价 `go test -vet=off ./... -tags skipCi -count=1 -p 1` 退出 0（`internal/commandcenter` 134.156s、`routers` 11.463s、`internal/teamtemplate` 4.442s）。
- 未验证：未运行 `-race`、真实浏览器矩阵、远程 CI、MockHarness 真实中断注入或跨 Harness 运行时；未接入 API/写面，不把只读诊断当作恢复执行或权威验收。

## 3.34 目标分支 Go-Linter gofumpt 格式回归（2026-12-04）

目标 `main` 提交 `67587a5524…` 的 Build 中 Go-Linter failure，annotations 列出 10 条 gofumpt 格式问题；其余四个验证 Job 均 success。按 `.golangci.yml`（version 2，仅启用 gofumpt formatter）执行确定性格式修复。在 Linux（LF）检出上用 CI 同版本 v2.11.4 全量复跑，实际命中 13 个文件（annotation 非全集）：`cmd/cc-local-workbench/main.go`、`controllers/commandcenter.go`、`internal/commandcenter/{a2a,audit_retention_test,client,host,messages,observability_forwarder_test,replay_test,secrets_test,subscriptions,types}.go`、`routers/commandcenter_app_test.go`。

```bash
golangci-lint fmt --config .golangci.yml ./...   # v2.11.4，等价于 CI 的 gofumpt formatter
golangci-lint run --config .golangci.yml --max-same-issues=0 --timeout 5m ./...
go test ./internal/commandcenter/... -count=1 -vet=off -tags skipCi
go build ./...
```

- 修复内容仅为格式：八进制字面量 `0700`/`0600` → `0o700`/`0o600`，相邻 const/var 声明合并为分组，长复合字面量按元素逐行，`var status = 500` → `status := 500`。合并 diff：13 files changed, 48 insertions(+), 27 deletions(-)。
- 实测：全量 `golangci-lint run` 为 0 issues；`go build ./...` 退出 0；`go test ./internal/commandcenter/...` PASS（162.497s）。
- 远程复跑（已确认）：`b88b934a` 的 Build `47291310649` success——Running Go tests（Linux `-race`）、Windows smoke、Back-end、Front-end、Go-Linter 五个 Job 全 success；`dependency-audit` `47291310691` 与 `sdk-conformance` `47291310698` 亦 success。browser acceptance 因路径过滤未在该 SHA 触发，最近一次 `47283958098`（`92771bb5`）为 success。
- 未验证：真实 Chromium 三视口未在 `b88b934a` 上重跑；真实目标 SSH/设备联调仍开放。

## 3.35 同一发布候选提交的 CI 触发回归（2026-12-04）

§3.34 的目标分支 Build 与 SDK 已记录首次同提交绿灯，浏览器则是另一个 SHA。为避免 Go-only、Web-only 或文档-only 改动使同一候选缺少某项验收，`sdk-conformance.yml` 和 `command-center-browser.yml` 的 `push`/`pull_request` 不再设路径或分支过滤，继续支持手动触发和原 feature branch 覆盖。Build 的目标分支/tag 条件、依赖审计和上游专属发布 Job 不变。候选验收包含同一事件默认 checkout，而非复用较早提交的绿灯。

```powershell
node --test web/tests/command-center-browser-evidence.test.mjs
Set-Location web
npm.cmd run test:command-center
npm.cmd run typecheck
npm.cmd run lint
```

- **红绿回归**：新增两个候选触发测试在旧工作流上均 FAIL，另外 12 项 PASS；更新工作流后 14/14 PASS（0 FAIL、0 SKIP，0.341s）。既有 checkout 固定版本测试增加禁止覆盖 `ref` 的断言；新增浏览器 Job 检查保留 15 分钟时限、真实浏览器测试命令、结构化证据校验和始终保留日志，拒绝条件跳过或 `continue-on-error`。
- **全前端回归**：`npm.cmd run test:command-center` 86/86 PASS（0 FAIL、0 SKIP，5.107s）；SSR 的 i18next 实例提示与历史同类测试一致。TypeScript typecheck、ESLint 均退出 0。使用现有 `js-yaml` 结构化解析验证两个工作流均只包含三个值为 null 的事件、Build 仍覆盖 `main`/`master`/`v*` 与无过滤 PR。
- **远程关闭口径**：记录选定目标分支候选的完整 SHA，并核对三次 workflow run 的 checkout revision 一致（PR 合并测试提交不能替代目标分支提交）。Build 五个普通验证 Job 均须成功，且 `command-center-race-evidence` 满足具名测试清单；SDK 三个 Job 均须成功，包含 Python 最低版本/现代构建 Wheel 与两语言真实 loopback；浏览器 Job 须成功，且 `command-center-browser-evidence` 包含全部三个视口的实际 run/pass。记录对应 run ID 与结果，不把不同 SHA 的成功记录拼成一次验收；不改变 branch protection 或上游发布 Job 权限。
- **未验证**：修改前的远程 run ID、SHA 与结果仍按 §3.34 记录，本轮没有新的 GitHub Actions 运行；未重跑 Linux `-race`、SDK 实际打包、真实 Chromium、实体设备、外部运行时。必须在新的目标候选提交上取得三个验收工作流同 SHA 的 success 与规定的测试证据，才能关闭此远程门禁。未改业务源码、依赖、权限、schema 或治理约束。

## 3.36 增量 B MockHarness 恢复闭环与只读诊断 HTTP / Web 回归（2026-12-04）

完成增量 B MockHarness 中断注入与跨运行时恢复 E2E 闭环测试，并将增量 A/B/C/D 五个只读诊断与统计端点接入已认证 Human HTTP / `HostRoutes()` 与 Web 工作台（零 schema 变更、零写面、`side_effects: false`、`authority: "diagnostic_only_non_authoritative"`）。

```powershell
go test ./internal/commandcenter -tags skipCi -count=1 -vet=off -run '^(TestDiagnoseRecovery|TestTaskRecovery|TestMockHarnessCrossHarnessRecovery|TestMockHarnessQuotaDeferral|TestDiagnosticsAndCapabilityHTTPRoutesAndHostAllowlist|TestHostRoutesExcludeExecutionPlane)' -v
go build ./...
go vet ./...
go vet -unsafeptr ./tool/windows_uia
go test -vet=off ./... -tags skipCi -count=1 -p 1
npm.cmd --prefix web run test:command-center
npm.cmd --prefix web run typecheck
npm.cmd --prefix web run lint
npm.cmd --prefix web run build
npm.cmd --prefix sdk/typescript test
.\web\node_modules\.bin\tsc.cmd -p sdk/typescript/tsconfig.json --noEmit
C:\Users\15073\AppData\Local\Programs\Python\Python312\python.exe -m unittest discover -s sdk/python/tests
```

- **Go 专项与全仓回归**：`recovery_evidence_test.go`（11 项，含 `TestMockHarnessCrossHarnessRecoveryPreservesPortableObjectiveReferences` `2.10s`、`TestMockHarnessQuotaDeferralAndCancellationRecoveryBoundaries` `3.16s`）、`TestDiagnosticsAndCapabilityHTTPRoutesAndHostAllowlist`（`0.23s`）与 `TestHostRoutesExcludeExecutionPlane`（`0.00s`）共 **13/13 PASS**（`7.584s`）。`go vet ./internal/commandcenter/browsertest` 与 `go test -c ./internal/commandcenter/browsertest` 退出 0。全仓 `go test -vet=off ./... -tags skipCi -count=1 -p 1` 全包通过（`internal/commandcenter` `94.680s`、`routers` `3.249s`、`sdk/adapter` `5.378s`、`sdk/conformance/runner` `1.022s`、`benchmark` `4.925s` 等）；`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia` 与 `gofmt -l` 均通过。
- **Web / SDK 回归**：新增 `read-only diagnostics and capability endpoints fail closed on authority, side effects, and leaked context` 与 `CapabilityDiagnosticsPanel exposes semantic headings, decorative icon, and announced loading state`，并补齐 `command-center-responsive-fixture.ts` 对 `/capability-stats` 与 `/recovery-evidence` 的只读合成夹具支持及 `browsertest/responsive_test.go` 对 `Capability & read-only diagnostics` 的视口文本断言；`npm.cmd --prefix web run test:command-center` **91/91 PASS**（0 FAIL、0 SKIP、`5.550s`）；`typecheck`、`lint`、`build`（`18.43s`）均退出 0。TS SDK **23/23 PASS**（`188.4118ms`）且 `tsc --noEmit` 退出 0；Python SDK `unittest` **36/36 OK**（`1.377s`）。
- **未验证**：本轮尚未推送到远程执行同候选 SHA 的 Linux `-race` / Go-Linter（gofumpt v2.11.4）/ SDK Wheel / Chromium 三视口渲染矩阵，本机未成功拉起真实 Chromium 渲染断言（§3.37），亦未做实体设备、屏幕阅读器、低权限 OS/CLI/SSH 隔离及外部 OTLP/Connector 部署验收。

## 3.37 阶段 5 设备与投递面板查询归属回归（2026-12-04）

在 `web/src/pages/CommandCenterPage.tsx` 将设备清单与投递读取绑定独立查询代次，细分 loading/error/empty/populated（投递无有效选中设备时为 idle）。每次选择、刷新与失败重试只显示当前查询内容；清单中无有效设备时不得使用旧投递。UI 变更期间显示状态并禁用相关控件，确认成功后仅重读指针，注册/撤销成功后刷新清单；不修改既有 API、幂等键、服务端治理或授权。

```powershell
Set-Location web
npm.cmd run test:command-center
npm.cmd run typecheck
npm.cmd run lint
Set-Location ..
go test -json -timeout 5m ./internal/commandcenter/browsertest -run '^TestCommandCenterResponsivePanelsInBrowser$' -count=1 -v
```

- **回归**：新增三项具名测试（查询代次、独立反馈渲染、真实组件接线）及强化原四面板无障碍检查，旧组件上四项 FAIL；两设备真实客户端合成夹具校验在缺少 tablet 的旧夹具上也 FAIL。修复后全前端 91/91 PASS（0 FAIL、0 SKIP，6.836s，包含同期只读诊断新增的两项测试；源级/SSR 无障碍测试 14/14），TypeScript 与 ESLint 均退出 0。`gofmt -l internal/commandcenter/browsertest/responsive_test.go` 无输出。
- **新增验证场景**：当前组织/工作区和设备 A→B→A 的代次隔离、重试与错误隐藏、清单空/失败/仅撤销时无有效投递、清单与投递各自反馈、零计数/非零但截断空页区分、加载或错误以及空页时确认按钮禁用等均有命名回归。合成 fixture 通过真实客户端读取 phone 的 `Editorial review` 与 tablet 的真实空集合；Go 三视口测试增加双向切换、选中态和按钮可用性断言，无人为延时或新的真实数据访问。
- **本机浏览器实测**（Go 1.27.4 windows/amd64，Node v24.20.0）：临时 fixture 构建、回环 HTTP 预检和独立 Chromium 启动已到达三视口。390px 在 `responsive_test.go:125` 直接导航时 `context deadline exceeded`（35.01s）；768px 同位置 `context canceled`（31.43s）；1280px 在视口初始化（122 行）`context canceled`（0.00s）。父测试 74.61s、包 76.982s，Go JSON 记录三个子测试均 FAIL、退出码 1；未执行 DOM、布局或新设备切换断言，不将其记为渲染通过。失败点与 §3.8 的导航/环境问题同类，具体原因未确认。未修改浏览器超时、启动选项、证据门禁或原有断言。
- **未验证**：新的同 SHA 远程 Chromium/Build/SDK 验收、实体设备和屏幕阅读器；未复跑 Go/SDK 全仓及真实 CLI/SSH/外部联调。此节仅登记本批设备面板增量。

## 3.38 目标分支 a329f7d4 同 SHA 远程全绿与 FR-014 角色模板导入导出回归（2026-12-04）

- **远程 `a329f7d4` 同 SHA 四流全绿**：推送 `a329f7d4a58b75c29450c6f10f21a6bdf9874cdfb4d4e1b9e7dbb0f8a5b3bd03` 至 `agent-organization-os/main` 后，`Build`（`47333364998`，含 `Windows smoke`、`Running Go tests`/Linux `-race`/`command-center-race-evidence` 31,284 字节、`Front-end`、`Back-end`、`Go-Linter`）、`Command Center browser acceptance`（`47333365076`，含 `rendered-viewports` 与 `command-center-browser-evidence` 985 字节）、`sdk-conformance`（`47333365037`）与 `dependency-audit`（`47333365473`）全部 `completed | success`。
- **FR-014 与元数据工具本地全量回归**（post-`a329f7d4`）：
  - Go：`TestRoleTemplateExportImportAndHostRoutes` 等 8 项定向测试 **8/8 PASS**（`6.166s`）；全仓 `go test -vet=off ./... -tags skipCi -count=1 -p 1` 全包通过（`internal/commandcenter` `102.283s`、`routers` `3.258s`、`benchmark` `6.372s`、`sdk/adapter` `5.786s`、`sdk/conformance/runner` `0.908s` 等）；`gofmt -l internal/commandcenter` 无差异，`go build ./...` 与 `go vet ./...` 退出 0。
  - Web 与双语言 SDK：`WorkspaceRolesPanel` 挂载导出/导入交互与无障碍标签后，`npm.cmd --prefix web run test:command-center` **99/99 PASS**（`0 FAIL`、`0 SKIP`、`5.643s`），`typecheck`、`lint` 与 `build`（`25.21s`）全部退出 0；TS SDK **23/23 PASS**（`212.0975ms`）+ `tsc --noEmit` 退出 0；Python SDK `unittest` **36/36 OK**（`1.434s`）。
- **未验证**：上述 `FR-014` 与 `check-command-center-release-metadata.mjs` 本地改动尚待推送至远程跑通新候选同 SHA CI；实体设备/屏幕阅读器、低权限 OS/CLI/SSH 强隔离与外部 OTLP/Connector 部署仍未验证。

## 3.39 同 SHA 发布元数据对账与远程证据独立复核（2026-12-04）

在 GitHub 已认证只读 API 的实际响应上核对目标 `main` 完整 SHA `a329f7d4a58b75c29450c6f10f21a6bdf9874cdfb4d4e1b9e7dbb0f8a5b3bd03`。§3.38 的四个 workflow 均为 push、attempt 1、completed/success：Build [47333364998](https://github.com/XuShan-Lyann/Agent-Organization-OS/actions/runs/47333364998)、SDK [47333365037](https://github.com/XuShan-Lyann/Agent-Organization-OS/actions/runs/47333365037)、Chromium [47333365076](https://github.com/XuShan-Lyann/Agent-Organization-OS/actions/runs/47333365076)、依赖审计 [47333365473](https://github.com/XuShan-Lyann/Agent-Organization-OS/actions/runs/47333365473)。

### 可重复的元数据对账

`web/scripts/check-command-center-release-metadata.mjs` 不访问网络或修改仓库。输入单个 JSON 对象：`candidate: {repository, branch, sha}`（仓库的 owner/name、main 或 master、完整 SHA）；当前 v2 的 `workflows` 恰含 Build、SDK、browser、dependency-audit 四项，每项的 `run` 为 REST `/actions/runs/{run_id}` 响应，`jobs` 为 `/actions/runs/{run_id}/jobs?filter=latest&per_page=100` 的完整 `{total_count,jobs}` 响应，Build/browser 另带 `artifacts` 为 `/actions/runs/{run_id}/artifacts?per_page=100` 的完整 `{total_count,artifacts}` 响应。可用授权的只读 GitHub API 获取这些字段；不得把不同 SHA 或 Job attempt 拼装，也不得把首个页面当作全集。v1 历史三流 manifest 不满足 v2（见 §3.42）。

```powershell
node web/scripts/check-command-center-release-metadata.mjs release-metadata.json
# 亦支持通过 stdin 读取同一 JSON 对象：node web/scripts/check-command-center-release-metadata.mjs -
node --test web/tests/command-center-browser-evidence.test.mjs
npm.cmd --prefix web run test:command-center
```

CLI 检查完整 SHA/目标仓库与分支、事件、逐 Job run_id/attempt/head_sha、必要 checkout/测试/打包/回环/浏览器/依赖审计步骤、未过期且唯一并关联同 run 的两个带 digest 制品。当前报告为 `openagent.release-metadata/v2`（历史结果为 v1）；`metadata_consistent:true` 只表示所提供元数据一致，`artifact_contents_verified:false` 表示不能从元数据推断归档内容或输入真实性。通过 `--artifacts-dir <dir>` 可核验两个 ZIP 原字节的大小和 SHA-256；即使此标志为 true 也不代表解析过归档内的 JSONL 或依赖审计输出。下载归档后的原始 JSONL 仍须经现有两个解析器验证；§3.44 的 `ccrelease-evidence` 将这些步骤绑定到同一份 ZIP 原字节并一次执行。

### 实际候选证据复核

| 证据 | 实测记录 |
|---|---|
| Build Linux race | Job `145042408035`，`ccrace-evidence` 实际输出 28/28 必需结果、413 PASS、0 FAIL；`TestLocalAdapterMemoryQuotaTerminatesRealProcess` 为已知 Windows-only skip，带原约束说明 |
| 浏览器 | Job `145042407427`，实际 `run/pass` 覆盖 390/768/1280，父测试/包成功；包括双设备切换断言（候选源码） |
| TypeScript SDK | Job `145042407815`，23/23 单测、1/1 打包/消费测试 PASS |
| Python SDK | Job `145042407873`，3.9.25 与 3.12 各 36/36 OK；实际构建 Wheel 在 Python 3.12、3.9 独立离线消费通过 |
| 双语言真实回环 | Job `145042407294`，报告 `typescript_steps:8, python_steps:8, task_count:1, message_count:1, task_version:1, project_events:3, idempotent:true` |
| Race 制品元数据 | artifact `15840528361`，31,284 bytes，未过期，SHA-256 digest `5425bc02f0b37491ffc9ac12d34c48999e853170bbbe3358990a68edfd640d2e` |
| Browser 制品元数据 | artifact `15841010728`，985 bytes，未过期，SHA-256 digest `0fe615397ac8c78117d85f24298c9d3a9336eeb6f28d951f7e6f78b7a6502d99` |

实际复算读取已完成 Job 日志的 `tee` 中 JSON 事件，以保留校验器所需的 Action/Package/Test 及 Windows-only 跳过原因（其他运行输出不落入本地证据投影）。1,661 条 race、43 条 browser 事件，均有包 start/pass，当时在 v1 工具上分别执行（历史三流 manifest 需补齐 audit 才能在当前 v2 对账）：

```powershell
node web/scripts/check-command-center-release-metadata.mjs .tmp-cc-release-a329f7d4-metadata.json
go run ./tools/ccrace-evidence .tmp-cc-release-a329f7d4-race.jsonl
node web/scripts/check-command-center-browser-evidence.mjs .tmp-cc-release-a329f7d4-browser.jsonl
```

三个命令均退出 0，与远程 gate 输出一致。脱敏本地投影的 SHA-256 分别为 metadata `0f937b4b576b1539bd42aa000a2e2ea0009b4404bfb0496a2eefaf3c00f75c03`、race `cf609a8d3e72893d689d7b2d804b29521c031216255ea0abcab52f15dde15dcc`、browser `dd842ac9d797d35a78d986f3ca4e73a8cb822e9eba1970c5dcdb5d5268e2cde4`。这些是投影哈希而非 ZIP digest。已获取授权的 ZIP 下载引用，但本机文件转移 DNS 失败，未独立重算原始归档字节哈希；不把元数据和 runner 事件复算说成原始归档校验。

新增六项合成元数据回归（完整 40/64 字符 SHA/同仓库/分支/事件；坏 SHA/重复工作流；未完成/缺页/跨 attempt Job；必要步骤缺失或跳过；过期/错误来源/重复制品；CLI 正反出口）。专项 20/20 PASS（0 FAIL、0 SKIP，0.636s）；当前全前端 98/98 PASS（0 FAIL、0 SKIP，10.190s，包含同期 FR-014 改动）。该工具本轮未推送，`a329f7d4` 的远程实测不包含其新增测试。未改变测试门禁、服务端业务、权限、schema 或发布条件；滚动候选需复验，实体设备/辅助技术、OS 隔离及外部生产联调仍未完成。

## 3.40 候选提交 fdbe443c 远程同 SHA 核验与 MCP/SDK/`ccctl` 只读诊断回归（2026-12-05）

- **远程 `fdbe443c` 同 SHA 四流实测**：在 `agent-organization-os/main` 提交 `fdbe443ca76cf7ac04a7feb260e80a9a637ed01ea80ee9dcf7f4c38a0b968652` 上，经 GitHub REST API 与 `node web/scripts/check-command-center-release-metadata.mjs` 对账确认四流均于同 SHA `completed | success`：`Build`（`47337879550`，artifact `command-center-race-evidence` `15844305255` 31,334 字节）、`sdk-conformance`（`47337879379`）、`Command Center browser acceptance`（`47337879478`，artifact `command-center-browser-evidence` `15841579424` 963 字节）、`dependency-audit`（`47337879466`），输出 `metadata_consistent: true`、`artifact_contents_verified: false`。
- **MCP / `ccctl` / SDK 只读诊断本地回归（post-`fdbe443c`）**：
  - 定向与全仓 Go：`gofmt -l internal/commandcenter sdk/conformance` 无输出，`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia` 退出 0；13/13 `TestMCP*` PASS（`4.998s`，含 `TestMCPReadOnlyDiagnosticsToolsAndCLI` 覆盖 `task.facts`/`capability_stats.get`/`recovery_evidence.get`、`ccctl` 子命令、跨工作区审计隔离与零事件副作用）；`go test -vet=off ./... -tags skipCi -count=1 -p 1` 全包 PASS（`internal/commandcenter` `120.323s`、`routers` `11.975s`、`sdk/adapter` `6.973s`、`sdk/conformance/runner` `1.080s`、`benchmark` `5.286s`）。
  - Web 与双语言 SDK / 跨语言回环：`npm.cmd --prefix web run test:command-center` **99/99 PASS**（`7949.2267ms`）、`typecheck` 与 `lint` 退出 0；TypeScript SDK `client.test.mjs` **24/24 PASS**（`231.4473ms`）、`tsc --noEmit` 退出 0、`test:package` **1/1 PASS**（`10444.6015ms`）；Python SDK（Python 3.12）**37/37 OK**（`1.356s`）；`go run ./sdk/conformance/runner` 退出 0（`typescript_steps:8`、`python_steps:8`、`project_events:3`、`idempotent:true`，已涵盖 live `taskFacts`/`capabilityStats`/`recoveryEvidence` 与 13 项 `required_tools`）。
- **未验证**：post-`fdbe443c` 新增 MCP/`ccctl`/SDK 扩展尚未推送复跑远程同 SHA 四流；`fdbe443c` ZIP 字节流未重新下载计算；实体设备/辅助技术、低权限 OS/CLI/SSH 隔离及外部 OTLP/Connector 部署仍开放。

## 3.41 候选提交 d7af78d6 远程同 SHA 核验与归档校验 / `ccctl` 全对齐 / schema v31 回归（2026-12-05）

- **远程 `d7af78d6` 同 SHA 四流实测**：在 `agent-organization-os/main` 提交 `d7af78d692741214764602cf5c519c3c30ff09dd3e9406f07a564d2d2e0af969` 上，经 GitHub REST API 与 `node web/scripts/check-command-center-release-metadata.mjs` 对账确认四流同 SHA 全部 `completed | success`：`Build`（`47468575583`，artifact `command-center-race-evidence` `15911196526` 31,730 字节 `sha256:7073b033c9c65d6706df4dc4e557efce60a882d468d1c79e622fcace81757382`）、`sdk-conformance`（`47468575581`）、`Command Center browser acceptance`（`47468575720`，artifact `command-center-browser-evidence` `15910501348` 880 字节 `sha256:6f0bae831bafcb8b96a164620924f813831fe1cbeed4d8ed71fe118047fa54f0`）、`dependency-audit`（`47468575552`），输出 `metadata_consistent: true`、`artifact_contents_verified: false`。
- **post-`d7af78d6` 本地全量实测**：
  - Go：14/14 `TestMCP*`/`TestCCCTL*` PASS（`5.346s`）；`TestSubscriptionPerTaskCallAndDurationQuotas` `-count=3` 3/3 PASS（`8.197s`）；`gofmt -l internal/commandcenter sdk/conformance` 无差异，`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia` 退出 0；全仓 `go test -vet=off ./... -tags skipCi -count=1 -p 1` 全包 PASS（`internal/commandcenter` `106.474s`、`routers` `11.350s`、`sdk/adapter` `5.594s`、`sdk/conformance/runner` `0.925s`、`benchmark` `6.111s`），随后在角色模板分页与 `facts.go` 更新后重跑 `internal/commandcenter`（`107.660s`）、`routers`（`11.233s`）与 `sdk/conformance/runner`（`0.942s`）全部 PASS。
  - Web 与双语言 SDK / 跨语言回环：`npm.cmd --prefix web run test:command-center` **101/101 PASS**（`12986.3977ms`，含角色模板分页与 `--artifacts-dir` 离线归档核验）、`typecheck` 与 `lint` 退出 0；TypeScript SDK **24/24 PASS**（`192.2668ms`）、`tsc --noEmit` 退出 0、`test:package` **1/1 PASS**（`8972.1948ms`）；Python SDK **37/37 OK**（`1.443s`）；`go run ./sdk/conformance/runner` 退出 0（`typescript_steps:8`、`python_steps:8`、`project_events:3`、`idempotent:true`）。
- **未验证**：上述本地增量与 schema v31 加固尚待提交推送后复跑远程同 SHA 四流；实际远程归档 ZIP 原字节未下载；实体设备/辅助技术、低权限 OS/CLI/SSH 隔离与外部 OTLP/Connector 部署仍开放。

## 3.42 四工作流发布元数据 v2 与 d7af78d6 runner 证据独立复核（2026-12-05）

- **本地增量**：`check-command-center-release-metadata.mjs` 升级输出 `openagent.release-metadata/v2`，完整 manifest 必须含 `dependency-audit.yml` 的同仓库、同分支、同完整 SHA 的 push 或 `workflow_dispatch` run；`License matrix and vulnerability gate` Job 必须同 attempt 成功并包括固定 checkout、补偿控制、生成许可矩阵、`govulncheck`、allowlist 与上传扫描输出六个成功步骤。缺少、失败、跳过、跨 SHA、跨 attempt、缺页或仅 schedule 的记录均拒绝；未更改工作流触发方式、业务 API 或数据库，未削弱原测试断言，也未要求第三个归档文件。当时依赖审计仍有路径过滤，非触发改动需在目标候选上手动运行（本地配置随后在 §3.43 对齐）；历史 v1 三流 manifest 不可作为 v2 完整发布证据。
- **本地回归**：先运行新增 `release metadata matches all four workflows on a full SHA without asserting artifact contents`，旧实现因只支持三个 workflow 按预期 FAIL；实现后 `node --test web/tests/command-center-browser-evidence.test.mjs` **22/22 PASS**（0 FAIL、0 SKIP，1.796s），含 `release metadata rejects absent, unsuccessful or unrelated dependency-audit evidence`；`npm.cmd --prefix web run test:command-center` **102/102 PASS**（0 FAIL、0 SKIP，10.288s）。这仅是 post-`d7af78d6` 本地测试，不等于该工作树远程绿灯。
- **目标 `main` 远程只读复核**：远程 HEAD 仍为 `d7af78d692741214764602cf5c519c3c30ff09dd3e9406f07a564d2d2e0af969`，按该完整 SHA 查询的四个 push run 仍为 `completed/success`（§3.41）。`Build` Job `145511345234` 与 browser Job `145511345323` 的真实 runner 日志分别投影 1,669/34 条 JSON 事件（仅 Action/Package/Test，保留已知 Windows-only skip 原因）；依赖审计 Job `145511344834` 的 checkout、补偿控制、矩阵、扫描、allowlist 和上传输出步骤均 success，日志确认许可矩阵当前（184 个模块）及可达漏洞 allowlist gate PASS；不等于零漏洞。

```powershell
go run ./tools/ccrace-evidence .tmp-cc-release-d7af78d6-race.jsonl
node web/scripts/check-command-center-browser-evidence.mjs .tmp-cc-release-d7af78d6-browser.jsonl
```

两个解析器均实际退出 0：Linux race **28/28 必需测试、415 总 PASS、1 个有指定原因的 Windows-only skip**；Chromium 父测试与 **390/768/1280** 三视口均通过。上述文件是本地脱敏 runner 日志投影（gitignore），SHA-256 分别为 `a3abf1268b3137b7574dbb3648b8e4dfeb257ab9b0427912c671d4366414b1d5`、`cf92f60fc94ee914e8191b2a9fb06551ad9c4da29a4cb133b822c82f097211c5`，不是原始 ZIP 的摘要。

- **仍未验证**：GitHub 已返回两个原始 ZIP 的下载引用，但本机文件传输分别抛出 `HttpRequestException`；没有取得原始字节、重新计算 ZIP hash 或解析 ZIP 内文件，`artifact_contents_verified` 不可置 true。本次只读 GitHub 工具的 run/Job 投影不提供 v2 所需全部 identity/attempt/分页字段，不能补写字段来冒充完整 manifest；v2 实际四流完整元数据对账待有权限的完整 REST 响应。新本地版本仍需同 SHA 远程回归；实体设备/辅助技术、低权限 OS/CLI/SSH、外部 OTLP/Connector 与正式发包不因上述结果关闭。

## 3.43 依赖审计工作流无路径过滤触发契约（2026-12-05）

- **问题与实现**：发布元数据 v2 必须取得目标候选的四流记录，而 `dependency-audit.yml` 原先只在指定 Go/治理文件变化时触发。移除 push 与 PR 的路径过滤，保留 `main`/`master` push、所有 PR、周一 UTC 03:17 定时扫描和手动触发；同一目标分支 SHA 的文档/Web-only 改动不再因文件列表被排除。没有修改扫描命令、失败条件、制品上传、权限或其他工作流。
- **测试先行**：在 `web/tests/command-center-browser-evidence.test.mjs` 新增 `dependency-audit validates every target branch push and PR regardless of changed paths`，修改 YAML 前运行该测试退出 1（实际配置仍有两组 `paths`）；修改后执行：

```powershell
node --test web/tests/command-center-browser-evidence.test.mjs
npm.cmd --prefix web run test:command-center
npm.cmd --prefix web run typecheck
npm.cmd --prefix web run lint
```

- **实测**：证据专项 **23/23 PASS**（0 FAIL、0 SKIP，1.561s）；Web 全套 **103/103 PASS**（0 FAIL、0 SKIP，12.327s），`typecheck` 和 `lint` 均退出 0。`git diff --check` 对本轮修改文件退出 0。这是本地配置与回归证据，不是实际审计 runner 的新运行结果。
- **未验证**：当前候选尚未提交推送，远程四流触发/同 SHA 成功、真实 v2 元数据对账和原始 ZIP 字节核验仍需补证；本机 `gh api` 读取历史 run 时提示尚未配置认证，未继续尝试访问凭证。§3.42 其余外部验收门禁不变。

## 3.44 原始 ZIP 与 runner 证据统一离线验收（2026-12-05）

从仓库根目录运行（本机须有兼容 Go 工具链和 Node；以下为取得原始制品后的命令示例）：

```powershell
go run ./tools/ccrelease-evidence release-metadata.json ./release-artifacts
```

manifest 使用 §3.39 的完整 REST 输入格式（不是 `openagent.release-metadata/v2` 输出报告），也可用 `-` 从 stdin 读取。归档目录必须含原始 `command-center-race-evidence.zip` 和 `command-center-browser-evidence.zip`，各自对应当前 workflow 上传的根目录单文件 `command-center-race.jsonl` 与 `command-center-browser.jsonl`。

- **实现与边界**：新增 `tools/ccrelease-evidence`，先执行现有 v2 元数据验证器，逐制品核对完整身份、普通文件、大小和 SHA-256，再在同一已校验字节缓冲中验证 ZIP 单一常规成员、CRC、64 MiB 压缩/解压分别上限及 UTF-8。两个原始 JSONL 分别经 stdin 送入既有 `ccrace-evidence` 与 `check-command-center-browser-evidence.mjs`；不将日志解压落盘、不重新运行所报告的测试、不访问 GitHub、不输出原始日志或解析器 stderr，子 Go 命令禁止下载依赖或工具链。原有三个独立命令的文件输入与元数据/字节核验语义保持不变。
- **结论分离**：只有完整四流元数据、两份归档及两个原始 JSONL 解析器全部成功，才输出 `openagent.release-evidence/v1`（`metadata_consistent:true`、`artifact_contents_verified:true`、`runner_evidence_verified:true`，逐制品 `runner_evidence` 记录已有解析器的摘要）；`input_authenticity_verified:false` 明确此离线结果不证明 REST 输入来源真实、远程 runner 可信或依赖审计归档内容已核验。任一阶段失败退出非零，不生成部分成功报告。
- **回归**：`-tags skipCi` 的 Go 纯函数与归档测试（新增 7 个具名顶层测试，涵盖两份归档、成员 CRC、大小、身份、绑定与任一解析器失败）及既有 race 解析器包均 PASS（分别 `4.849s`、`1.333s`，无 skip）。完整跨进程集成 `TestReleaseEvidenceCLIReusesActualMetadataRaceAndBrowserParsers` 使用虚构四流、两份真实生成的合成 ZIP 和三个实际验证器，完整输入验证通过（28/28 必需 race、1 个有既定原因的 platform skip、390/768/1280 三视口），缺必需 race 测试、缺 768px 结果、缺四流元数据均拒绝；**4/4 子场景 PASS**（包 `15.358s`）。Web 专项 **24/24 PASS**（2.356s），Web 全套 **104/104 PASS**（15.230s），均无 skip。两个工具包 `go vet`（CI 层及新工具默认层）、Web `typecheck`、`lint` 均退出 0。

```powershell
go test ./tools/ccrelease-evidence ./tools/ccrace-evidence -tags skipCi -count=1
go test ./tools/ccrelease-evidence -count=1 -v -timeout 5m -run '^TestReleaseEvidenceCLIReusesActualMetadataRaceAndBrowserParsers$'
go vet -tags skipCi ./tools/ccrelease-evidence ./tools/ccrace-evidence
go vet ./tools/ccrelease-evidence
node --test web/tests/command-center-browser-evidence.test.mjs
npm.cmd --prefix web run test:command-center
npm.cmd --prefix web run typecheck
npm.cmd --prefix web run lint
```

- **最终格式化后回归**：本地 `gofumpt` v0.12.0、`gofmt -l` 对修改的 Go 工具文件无输出，`git diff --check` 退出 0；再运行 `go test ./tools/ccrelease-evidence ./tools/ccrace-evidence -count=1 -timeout 5m`（含跨进程集成），两包均 PASS（`13.040s` / `2.465s`）。`go.mod` / `go.sum` 未改动。
- **未验证**：上述合成集成证明离线工具链，不是新的远程 runner 执行或实际候选 ZIP 下载。§3.42 的真实 v2 REST manifest 和两个原始 ZIP 仍须通过授权来源取得；当前未提交工作树、远程四流、实体设备/辅助技术、低权限 OS/CLI/SSH、外部 OTLP/Connector 与正式发包门禁仍开放。

## 3.45 将归档工具跨进程集成接入必需 CI 步骤（2026-12-05）

- **实现**：`command-center-browser.yml` 保留 v2 元数据对账所需的 `Verify fail-closed acceptance evidence parser` 步骤名称和原有 Node 专项测试，扩展为 Bash `set -euo pipefail` 下的必需步骤（5 分钟步级上限，原 15 分钟 job 上限不变）。在真实 Chromium 渲染之前，另执行 `go test -json ./tools/ccrelease-evidence -run '^TestReleaseEvidenceCLIReusesActualMetadataRaceAndBrowserParsers$' -count=1 -v -timeout 4m`（不带 `skipCi`），保留该合成集成 JSONL runner 流并运行 `check-command-center-release-integration-evidence.mjs`。既有三视口 JSONL 和单一 browser ZIP 内容、权限、触发方式、步骤名称及 `openagent.release-metadata/v2` 历史语义均不变。
- **具名证据门禁**：新增共用 `verify-required-go-evidence.mjs`，浏览器和归档集成分别提供独立的固定清单。归档集成必须看到完整包、`TestReleaseEvidenceCLIReusesActualMetadataRaceAndBrowserParsers` 父测试和 `complete`、`race_missing_test`、`browser_missing_viewport`、`incomplete_metadata` 四个子场景的 `run/pass`；缺失、跳过、失败、重复、乱序、错误包、截断/无测试的绿色退出均拒绝。报告只证明合成归档验证工具实际执行，不证明远程原始制品真实或三视口重新渲染。
- **测试先行**：新增五项 Node 回归（包括 `browser CI requires fresh release archive integration evidence before rendering`）；实现前定向运行 **0/5 PASS**（缺新模块与 CI 步骤，按预期失败），实现后 Node 专项 **29/29 PASS**（2.807s）、完整 Web **109/109 PASS**（32.374s），均 0 FAIL、0 SKIP，Web `typecheck`/`lint`、新脚本 `node --check`、`git diff --check` 退出 0。

本机按 CI 等价命令实际执行，PowerShell 保留 JSONL（以下为复跑示例）：

```powershell
go test -json ./tools/ccrelease-evidence -run '^TestReleaseEvidenceCLIReusesActualMetadataRaceAndBrowserParsers$' -count=1 -v -timeout 4m | Tee-Object -FilePath release-integration.jsonl
if ($LASTEXITCODE -ne 0) { throw 'integration test failed' }
node web/scripts/check-command-center-release-integration-evidence.mjs release-integration.jsonl
```

- **实测正反证据**：实际 Go 命令与解析器均退出 0，24 条 JSON 事件、四个要求的子场景全部通过（本地合成 runner 流 SHA-256 `a2dc5d7b13cac73ade4fbb02dccdc760f06b426660836e9f5a42dd5064c6fda9`）。负控使用带 `-tags skipCi` 的同名 `go test -json`（集成测试按原分层规则未编译），Go 退出 0 而新解析器明确退出 1（`package passed without a complete parent result`），证明没有把无测试的绿色退出视为通过。使用已有 `d7af78d6` 脱敏浏览器 runner 投影复算，390/768/1280 仍全部通过原解析契约。
- **远程与未验证边界**：授权只读按完整 `d7af78d6` SHA 查询，历史四个 push run `47468575583` / `47468575581` / `47468575720` / `47468575552` 仍为 completed/success。无认证的公有仓库 REST GET 在本机仍因 DNS `HttpRequestException` 失败，未取得完整原始 REST 数据或 ZIP。历史绿灯只覆盖历史源码，不证明本节新 CI 步骤已远程运行；当前配置尚未提交推送，须取得新候选同 SHA 远程复验。工作流改动需独立提交并标记 `[upstream-touch]`，§3.44 其他外部验收门禁保持开放。

## 3.46 当前未提交候选本地回归与 Go 环境阻碍（2026-12-05）

本轮以当前工作树（不是新 commit 或远程 SHA）进行实际本机验收：HEAD `d7af78d692741214764602cf5c519c3c30ff09dd3e9406f07a564d2d2e0af969`，54 个修改/新增文件。测试开始与回归中复核的变化文件清单指纹相同 `046f47ff0b791c3dbbd67a162beeb0071f04549486c4ff61a3ec7cc27e92f2ce`（Git 修改和非忽略新增相对路径排序，每行 `path:SHA256`，LF 拼接再做 SHA-256）。本机 Windows/amd64、Go 1.27.4、Node 24.20.0；不能把本机结果当成 Linux Go 1.26/Node 22 的新远程证据。

| 已实际完成的检查 | 结果 |
|---|---|
| `npm.cmd --prefix web run test:command-center` | **109/109 PASS**（9.265s，含发布证据 29 项），0 FAIL/0 SKIP |
| Web `typecheck`、`lint`、`build` | 全部退出 0；Vite 3028 modules，37.08s，`postbuild` 成功替换忽略的生成目录 |
| TypeScript SDK `test`、`typecheck`、`test:package` | **24/24 PASS**、类型检查退出 0、npm tarball 独立离线消费 **1/1 PASS**；用本机已有 CI 固定 TypeScript 5.7.2 复跑 `typecheck` 和 `test:package` 仍 PASS（16.356s），未发包 |
| Python SDK `-m unittest discover -s sdk/python/tests` | 本机显式路径 Python 3.12.10 / 3.14.7 各 **37/37 OK**（1.373s / 1.549s） |
| Python `sdk/python/tests/package_test.py` | **1/1 OK**（106.282s）；3.14.7/pip 26.2.1/setuptools 83.0.0 构建后，3.14 与 3.12 独立 venv 离线安装、许可证、导入和合成调用均通过，未发包 |
| `go run ./sdk/conformance/runner -python <Python312 绝对路径>` | 退出 0；`typescript_steps:8, python_steps:8, task_count:1, message_count:1, task_version:1, project_events:3, idempotent:true` |
| §3.45 具名归档集成实际 Go + Node 门禁 | **4/4** 合成子场景通过，JSONL SHA-256 `81b61b790ee2fc20876f11012cc8a1ddd6fedceec003957eca50aea2709766b7` |
| `tools/dependencyreport -check`、`tools/skillregistry -check`、`tools/teamtemplate` | 184 模块矩阵 current、54 技能索引 current、3 个团队模板通过 |
| `git diff --check` | 退出 0 |

- **格式检查**：本机已有 gofumpt v0.12.0 检查 30 个修改/新增 Go 文件，唯一差异是 `facts_test.go` 的 `TestTaskFactsSummaryFitsClientEnvelope` 结构体字面量换行；按实际 formatter diff 仅调整排版，不修改测试断言、业务或治理不变量。修正后 `git diff --check` 退出 0。写入本节文档之前（仅格式差异）的变化文件指纹为 `41415409d168265040b82485ecd04682a8cb44221e290c498f3d114e19e9d00a`；因下述环境阻碍未再次执行 Go formatter 或该测试，不把修正后的快照声称为已全仓通过。
- **全仓 Go 尚未完成**：尝试 `.github/workflows/build.yml` 的 vet 白名单、`-json -v ./... -tags skipCi -count=1 -p 1 -timeout 20m` 以及 `go build ./...`，长时间未取得最终摘要；后端构建出现 Go 现有模块 stat 缓存 `.../cache/download/github.com/the-open-agent/openagent/@v/...info*.tmp` 的 `Access is denied`，相关全仓测试/构建命令已中止，不记为 PASS。为诊断扫描耗时，从 Git 中的 Go 源文件目录（排除 vendor 与独立 testdata consumer）显式 `go list -tags skipCi` 返回 57 个包但同有 cache 写入警告；该结果仅为清单，不是测试证据。没有变更缓存路径、权限或测试约束，也没有执行后续 Windows unsafe vet / `-race`。需在有正常授权 Go 工具链的环境或新候选 CI 完成这些验证。
- **仍开放**：本轮未执行 Python 3.9.25 最低运行时、Linux race、真实 Chromium 渲染/物理设备/辅助技术、live govulncheck 数据库扫描、真实远程四流和原始 ZIP、真实 OS/CLI/SSH 隔离或外部 OTLP/Connector 验收；依赖许可检查、历史绿灯与合成 fixture 均不替代这些结果。当前修改未提交或推送，不能标注为新的发布候选全绿。

## 3.47 工作区完整 Go/Web/Clients/SDK 提交前补跑闭环（2026-12-05）

- **Go 全仓与安全静态检查**：补齐 `policy_engine.go` 与 `policy_quota_test.go` 的 `gofmt -w` 格式化；`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia` 与 `git diff --check` 退出 `0`。全仓 `go test -vet=off ./... -tags skipCi -count=1 -p 1` 全包 PASS（`internal/commandcenter` `124.647s`，随后 `gofmt -w` 格式化后重跑 `internal/commandcenter` `132.799s` PASS；`routers` `11.933s`、`sdk/adapter` `7.221s`、`sdk/conformance/runner` `3.265s`、`benchmark` `7.274s`、`tools/ccrace-evidence` `0.862s`、`tools/ccrelease-evidence` `0.944s`）。
- **Web、客户端壳骨架、SDK 与归档集成**：`web` `109/109 PASS`（`10076.7381ms`）+ `typecheck`/`lint` 退出 `0`；`clients/desktop` `2/2 PASS`（`309.7253ms`）+ `tsc --noEmit`；`clients/mobile` `2/2 PASS`（`338.6301ms`）+ `tsc --noEmit`；TS SDK `24/24 PASS`（`267.3422ms`）+ `tsc --noEmit`；Python 3.12 SDK `37/37 OK`（`1.477s`）；`sdk/conformance/runner` 退出 `0`（`typescript_steps:8`、`python_steps:8`、`project_events:3`、`idempotent:true`）；`go test ./tools/ccrelease-evidence ./tools/ccrace-evidence -count=1 -v`（含 4 场景跨进程集成 `8.74s`）全 PASS。
- **未验证**：提交推送后的远程同 SHA 四流 CI（含 CI `gofumpt`、`Go-Linter`、Linux `-race`、Python 3.9.25/3.12、三视口 Chromium 渲染与依赖扫描）及实体设备/隔离/外部部署门禁仍待远程运行闭环。

## 3.48 候选提交 af3dd4a0 远程同 SHA 四流实测（2026-12-05）

目标 `agent-organization-os/main` 完整 SHA `af3dd4a0049a258825510bf1a516771d9d7a26beab3d61d39d9e8b5319a9bc8b`（前一提交 `40d0357d` 为单独 `[upstream-touch]` 工作流提交）。GitHub REST 实测四个 workflow 均为 push、attempt 1、`completed | success`：`Build` `47531169053`（Job `145708461167` Running Go tests、`145708461440` Windows smoke、`145711246730` Front-end、`145711246725` Back-end、`145711246697` Go-Linter）、`sdk-conformance` `47531168983`、`Command Center browser acceptance` `47531169013`、`dependency-audit` `47531169063`。制品 `command-center-race-evidence` `15937901989`（33,784 字节，`sha256:92e36db8ef62c4ff499036a882af908023afd36c34e45e1a9d30fcb3a30bf638`）、`command-center-browser-evidence` `15936894530`（911 字节，`sha256:bc8e84dcbe35c11b70ddc16baa26d49174f39d65e2c738211f88944c4cc7c80c`）。本机 `node web/scripts/check-command-center-release-metadata.mjs <manifest>` 退出 0，输出 `openagent.release-metadata/v2`、`metadata_consistent: true`、`artifact_contents_verified: false`。

- **边界**：只证明元数据一致；ZIP 原字节未下载，`tools/ccrelease-evidence` 的统一离线验收未对这两份真实归档运行；Linux `-race` 的 28 项必需测试由 Build job 内的 `ccrace-evidence` 步骤判定，本机未独立复算其 JSONL。实体设备/辅助技术、低权限 OS/CLI/SSH、外部 OTLP/Connector、正式发包仍开放。

## 3.49 当前 af3dd4a0 真实 runner 事件复算与日志投影工具（2026-12-06）

- **实现与边界**：`web/scripts/project-command-center-runner-log.mjs` 是无网络、零依赖的日志预处理工具。输入是授权取得的 GitHub 解码 job 日志（每行带 runner 时间戳）；`race` 要求一个完整的 commandcenter 包流，`release-integration`/`browser` 都要求当前 browser job 存在按顺序完整的归档集成和真实浏览器两段包流。识别到的 Go 流内部不得有非事件打断，拒绝错误包、重复/缺失/截断流、构建失败、包失败/跳过；忽略无证据作用的构建输出与两段流之间的普通 job 输出。只投影结构字段和既定平台 skip 原因，禁止原始 `Output` 及时间戳进入投影。它只生成 JSONL，不生成发布成功报告；所有投影必须继续通过原有验收器，原始 ZIP 与 manifest 门禁不变。文件及 stdin 输入均支持，输出失败时不产生部分 JSONL。
- **可重复运行**（从仓库根目录，`build-job.log`、`browser-job.log` 为授权取得的解码日志；仅使用测试数据为合成内容的 job）：

```powershell
node web/scripts/project-command-center-runner-log.mjs race build-job.log > race.projected.jsonl
node web/scripts/project-command-center-runner-log.mjs release-integration browser-job.log > integration.projected.jsonl
node web/scripts/project-command-center-runner-log.mjs browser browser-job.log > browser.projected.jsonl
go run ./tools/ccrace-evidence race.projected.jsonl
node web/scripts/check-command-center-release-integration-evidence.mjs integration.projected.jsonl
node web/scripts/check-command-center-browser-evidence.mjs browser.projected.jsonl
```

- **本次实测**：远程 `main` 与 §3.48 的完整 SHA 一致，四流 Job/必要步骤均 success；取实际 Build Job `145708461167` 和 browser Job `145708461127` 的解码日志，在内存中提取全部可识别时间戳 Go 结构事件，普通输出换成脱敏占位、任意 `Output` 除规定 skip 原因外删除，将这样保留流边界的中间表示交给新工具。三段分别有 1,757、24、36 条 JSONL 事件，三个既有验收器均退出 0：race 28/28 必需、437 总测试 PASS、1 个有原因的 `TestLocalAdapterMemoryQuotaTerminatesRealProcess` SKIP；归档集成 `complete`、`race_missing_test`、`browser_missing_viewport`、`incomplete_metadata` 4/4；浏览器父测试及 390/768/1280 三视口 PASS。依赖审计 Job `145708461101` 包括 checkout 在内的六个必要步骤成功记录再核对通过（不代表零漏洞）。
- **本机脱敏投影摘要**（这些摘要不是 ZIP 摘要）：race `7999047b176b8adc9e16ec53dcf42cb6978d916295e4354976cb6f162ad9ccba`（260,276 字节），归档集成 `87767e3fb7146b9fd3848aad30e5fcb403eec748c34e9fc90086a973047b6852`（3,952 字节），browser `1ba5137f406041eae0b3dc01811df7ab8ef1180a598a16a7483ecd8d8bef4108`（5,521 字节）。本地 `.tmp-cc-release-af3dd4a0-*.jsonl` 均属 gitignore 临时投影，不保存原始 job 输出。
- **测试**：实现前新增五项测试全部 FAIL（新模块未实现）；实现后 `node --test web/tests/command-center-browser-evidence.test.mjs` **34/34 PASS**（1.617s），`npm.cmd --prefix web run test:command-center` **114/114 PASS**（14.379s），均无 FAIL/SKIP；`npm.cmd --prefix web run typecheck`、`lint`、`node --check web/scripts/project-command-center-runner-log.mjs` 退出 0。`go test ./tools/ccrace-evidence ./tools/ccrelease-evidence -count=1 -timeout 5m` 两包 PASS（1.408s / 7.608s）；从实际 race 投影移除规定 skip 原因后，原验收器明确拒绝该平台跳过（退出 1）。旧解析器、工作流断言、业务代码与 schema 未修改。
- **仍未验证**：artifact 元数据中的两份 ZIP 仍未过期，下载引用已返回，但本机传输两次仍为 `HttpRequestException`；没有重新计算原始 ZIP SHA-256，不能将 `artifact_contents_verified` 置 true 或宣称 `tools/ccrelease-evidence` 对真实归档通过。本轮只是 `af3dd4a0` runner 日志复算与本地工具回归，新候选远程 CI、实体设备/辅助技术、低权限 OS/CLI/SSH 与外部 Connector/OTLP 等发布门禁仍开放。

## 3.50 紧凑任务详情焦点往返及三视口回归（2026-12-06）

- **实现**：任务卡激活与详情焦点从同步点击回调改为一次性、选中任务 ID 对应的布局提交后焦点请求；窄屏只有实际选中标题完成渲染才聚焦详情区，该区 `aria-describedby` 指向当前任务标题。`taskGraphReturnTarget` 在本任务图中查找可见选中卡，过滤、缺失或禁用时返回具名任务图区域。宽屏不主动移动焦点；不改变筛选、数据读取、业务 API、数据库与治理约束。
- **测试先行**：在 `web/` 执行 `node --test --test-name-pattern 'Compact task navigation|Task-list return focus' tests/command-center-a11y.test.mjs`，原有实现因缺少具名图区域/回退函数按预期两项失败；实现后两项都通过，涵盖详情标题描述关系、选中卡唯一性，以及可见、过滤缺失、隐藏、禁用和空图回退。最终 `npm.cmd --prefix web run test:command-center` **116/116 PASS**（6.657s，无 FAIL/SKIP），`npm.cmd --prefix web run typecheck`、`lint` 退出 0；用 Vite 的实际生产配置构建到新临时目录，生成 `index.html` 成功（未替换现有 `web/build`，仅有原 i18n chunk 警告）。
- **真实浏览器测试扩展**：保留 `TestCommandCenterResponsivePanelsInBrowser` 及三个现有子测试名称、原布局/面板/导航断言与解析器清单；在 synthetic viewer 工作台使用 Enter 激活 `research` 卡，在 focusin 事件检查已提交的新标题，紧凑布局用 Tab/Enter 返回该卡、重开同一卡片，再通过真实键盘在搜索框输入 `editorial`，确认筛选后的返回焦点落到具名图区域且筛选仍在；1280px 要求选择后焦点仍在卡片。不新增依赖或修改 CI gate。

```powershell
go test ./internal/commandcenter/browsertest -run '^TestCommandCenterResponsivePanelsInBrowser$' -count=1 -v -timeout 5m
```

- **本地实际 Chromium 结果（FAIL，不是逻辑断言结果）**：Go `go1.27.4 windows/amd64`、Node `v24.20.0`、Edge `158.0.4370.61`。临时 fixture 构建、HTTP 预检、独立浏览器初始化成功；390px 在 `page.Navigate` 报 `context deadline exceeded`（35.01s），768px 导航报 `context canceled`（30.30s），1280px 在 `EmulateViewport` 报 `context canceled`（0.00s）；整包退出 1（77.588s）。三场景均未进入实际 React DOM / 新增键盘断言，不将失败归因于新的焦点行为，也不将历史 `af3dd4a0` 绿灯作为本轮证明。未修改超时、跳过规则或验收清单。新候选远程 CI、真实设备/屏幕阅读器及原始 ZIP、隔离和外部部署门禁仍开放。

## 3.51 待办打开任务代次跳转与三视口交互扩充（2026-12-06）

- **实现与夹具**：新增 `web/src/lib/command-center-attention-navigation.ts`，由 `LiveProject.openAttentionTask` 通过 `viewLoads.begin(id)` 清空旧选中与快照、暂停并发实时失效重读并重新拉取项目图，待命中当前代次且目标任务仍在图中再提交选中状态、`Dashboard` 在 `Tasks` 分区 commit 后执行一次性焦点定向；若待办已消失则不请求任务私有详情并在任务依赖图区通过 `aria-describedby` 与 `role="status"` 提示“请求的任务在刷新后记录中不可用”。旧代次快照/详情/消息读取结果拒绝覆盖，实时失效合并到当前快照接受后的补读；已明确无选中状态保持，不由后续快照误选其他任务。`web/tests/command-center-responsive-fixture.ts` / `.tsx` 新增 opt-in `?staleAttention=1` 夹具，在保持原有无参数只读夹具不变的同时暴露一条 absent 指针供浏览器验证不乱跳。
- **测试先行与本轮实测**：实现前运行 5 项专项（模块/组件未实现、opt-in 缺失）均 FAIL；实现后专项 5/5 PASS（6.356s），再补充 `LiveProject opens attention through a new graph read before requesting task-specific records` 源码接线回归，最终 `npm.cmd --prefix web run test:command-center` **122/122 PASS**（`8255.42ms`，0 FAIL、0 SKIP，共新增六项），`npm.cmd --prefix web run typecheck`、`lint` 与隔离临时输出的生产 Vite build（3029 模块，`23.48s`）退出 0。
- **Go 全仓与安全静态检查**：`gofmt -l internal/commandcenter tools sdk` 无差异；`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia` 与 `git diff --check` 退出 0；全仓 `go test -vet=off ./... -tags skipCi -count=1 -p 1` 全包 PASS（`internal/commandcenter` `224.942s`、`routers` `3.495s`、`sdk/adapter` `6.822s`、`sdk/conformance/runner` `0.897s`、`benchmark` `6.077s`、`tools/ccrace-evidence` `0.590s`、`tools/ccrelease-evidence` `0.780s`），`TestReleaseEvidenceCLIReusesActualMetadataRaceAndBrowserParsers` 四场景（`complete`、`race_missing_test`、`browser_missing_viewport`、`incomplete_metadata`）实测 PASS（`5.391s`）。
- **远程同 SHA 四流实测（提交 `45eed297`）**：`internal/commandcenter/browsertest/responsive_test.go` 在 390/768/1280 三视口保留既有检查的同时新增 `Needs me` 回车打开 `Editorial review` 校验图读取计数与详情标题焦点、打开 `Unavailable fixture task` 校验零私有详情请求、无误选任务及任务图回退焦点。本机因 §3.50 CDP 导航/视口初始化失败未重跑浏览器；推送 `45eed29731ed03ab49e07ae8b41cb328ba10a0c4f73cbef7fcf5f71f8959d9cf` 至 `agent-organization-os/main` 后，GitHub REST 实测四流均为 `push`、attempt `1`、`completed | success`：`Build` `47596442523`（5 个必需 job 全成功，产物 `command-center-race-evidence` `15965296414` `33,230` 字节，`sha256:b678d6dd9c9b0b65e3771eedce311127a2933911245c15342376ef62867b62ea`）、`sdk-conformance` `47596442521`、`Command Center browser acceptance` `47596442637`（`rendered-viewports` 成功，产物 `command-center-browser-evidence` `15964353491` `979` 字节，`sha256:965045a968f1b5af4b62acfbf7fa910efd1be78a3ba80d43276f2094822db076`）与 `dependency-audit` `47596442610`。`node web/scripts/check-command-center-release-metadata.mjs <manifest>` 返回 `openagent.release-metadata/v2`、`metadata_consistent: true`、`artifact_contents_verified: false`。原始 ZIP 字节核验、实体设备/辅助技术及隔离/外部部署门禁仍开放。

## 3.52 工作区通知打开项目代次、范围校验及三视口交互（2026-12-06）

- **实现**：`createWorkspaceProjectLoads` 绑定一次性通知意图（原工作区 ID + 项目 ID）和双目录读取代次。`openNotificationProject` 清空旧项目选择、显示带礼貌 live 状态的加载反馈，始终通过现有 no-store 客户端重读 `Backend.workspaces`、`Backend.projects`，仅发布当前代次结果。原工作区缺失时清空工作区和项目；项目缺失或只在其他工作区出现时保留原工作区、项目留空；显式空选择在后续重读依旧留空。切换工作区/项目时清除原焦点意图，旧来源点击及旧读取结果不生效。成功后 `ProjectWorkspaceRegion` 以新目录名称作可访问描述并聚焦，失效时聚焦带 `role="status" aria-live="polite"` 的具名区域，不挂载无关项目工作台。普通初次默认选择保留，不修改业务认证、接口或写操作。
- **测试先行及回归**：实现前在 `web/` 运行 `node --experimental-strip-types --test --test-name-pattern 'Notification project selection|Notification catalog generations|Notification focus and description|Notification destination region|OrganizationWorkbench opens notifications|Opt-in notification fixture' tests/command-center-a11y.test.mjs`，6 项按预期 FAIL（缺新模块/区域/接线/opt-in 夹具）。实现后六项专项 PASS；补充空目录随后可默认选择、异常目录仍进入当前错误处理的断言后，最终 `npm.cmd --prefix web run test:command-center` **128/128 PASS**（9.325s，0 FAIL、0 SKIP），`typecheck`/`lint` 退出 0。
- **构建与浏览器测试**：实际 Vite 生产配置、`tests/command-center-responsive.html` 夹具均构建到新临时目录并检查输出 HTML，未替换生产生成目录。`gofmt -w internal/commandcenter/browsertest/responsive_test.go` 后 `go test -c -o <temp>/browsertest.exe ./internal/commandcenter/browsertest` 成功生成测试二进制（仅编译）。原 `TestCommandCenterResponsivePanelsInBrowser` 三个视口及解析器清单不变；追加 `?staleNotification=1` 合成指针，经真实键盘 Enter 打开已缓存的 `Research brief · sample`，断言新增两类目录请求、焦点描述与项目工作台；再次打开 `Unavailable fixture project`，要求原工作区保留、项目选择留空、聚焦不可用提示所在区域、不挂载其他项目或发出缺失项目详情请求。合成夹具默认仍只包含原有效项目指针。
- **范围和未验证**：基于 `45eed297` 的本地 Web 增量，无实际业务写面、后端/API/schema 更改；前次本机 CDP 导航/视口初始化失败见 §3.50，本轮仅编译浏览器用例及构建夹具，没有执行新增真实 DOM 断言。随后推送至 `agent-organization-os/main`（`2c52a4d0`）实测 `Command Center browser acceptance`（`47598409083`）、`sdk-conformance`（`47598409100`）与 `dependency-audit`（`47598409140`）三流 `success`；`Build`（`47598409176`）完整 REST 清单因未认证 GitHub API 达到 IP 速率上限而未取得最终状态。原始 ZIP、实体设备/辅助技术及外部隔离/部署门禁不变。

## 3.53 `PolicyActionWebhookDeliver` 策略执行点接入与全仓回归（2026-12-06）

- **TDD 与实现**：`internal/commandcenter/webhook.go` 的 `beginWebhookDelivery` 通过 `enforceWebhookPolicyTx` 接入 `PolicyActionWebhookDeliver` 策略检查（解析 `w.WorkspaceID` 或所属项目工作区并在同一事务内调用 `evaluateTenantPolicyTx`）。已完成的 `"ok"` 幂等重放（按 `delivery_id` 或 `body_hash`）提前返回缓存结果，不消耗跨副本策略速率配额；新投递与失败重投递在写库前受 `deny` 与 `max_rate_per_minute`（`cc_shared_rate_quota`）门控并回滚拒绝，HTTP 层返回 `403`。
- **实测证据**：新增 `TestTenantPolicyWebhookDeliverDenyRateLimitAndIdempotentReplay`，接入前按预期在限流步 FAIL（实返回 `200`），接入后该用例与相关 `TestTenantPolicy*`/`TestWebhook*`/`TestCrossReplicaSharedRateQuota`/`TestSchemaMigrationFromVersion31` 共 14 项 PASS（`12.451s`）；`gofmt -l internal/commandcenter` 无差异、`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia`、全仓 `go test -vet=off ./... -tags skipCi -count=1 -p 1`（`internal/commandcenter` `121.667s`、`routers` `11.600s`、`sdk/adapter` `6.242s`、`tools/ccrace-evidence` `0.579s`、`tools/ccrelease-evidence` `0.845s` 等全包 PASS）与 `git diff --check` 全部退出 0。
- **远程同 SHA 实测（`ed56713f`）与本轮状态**：`2c52a4d0` 上述三流后，提交 `ed56713faaed816a162f9d64e4a9ef9ac21650aec0e1637f0751ad62b309b778` 推送 `agent-organization-os/main` 已在 GitHub REST 取得完整四流同 SHA `push` / attempt `1` / `completed | success`：`Build` `47599551045`（5 个必需 job 全成功，产物 `command-center-race-evidence` `15967365267` `33,616` 字节，`sha256:1991504ff199aac68be6d2a2159b3061ab868105920378d668704aae52eba7ce`）、`sdk-conformance` `47599550862`、`Command Center browser acceptance` `47599550854`（产物 `command-center-browser-evidence` `15966695078` `984` 字节，`sha256:1ddc7cf1d625bcfdb85cb9e77f376a2db5ea9ba8eae1c590f011030376d74556`）与 `dependency-audit` `47599550891`；`node web/scripts/check-command-center-release-metadata.mjs` 返回 `openagent.release-metadata/v2`、`metadata_consistent: true`、`artifact_contents_verified: false`。既有发布门禁（原始 ZIP 核验、实体设备/辅助技术、低权限隔离与外部部署）不变。

## 3.54 草稿编辑/发布策略重验与全仓回归（2026-12-06）

- **TDD 与实现**：`internal/commandcenter/policy_engine.go`（`PolicyEvalContext.SkipRate`）与 `task_draft.go` / `store.go`（`Store.evaluateTaskCreatePolicyTx`）使 `EditDraftTask`（按修改后预算）和 `PublishDraftTask`（在 `reserveNewTask` 前按 `task.Budget`）均重验 `PolicyActionTaskCreate` 的 `deny` 与 `MaxBudgetCents` 约束，同时通过 `SkipRate: true` 保证单任务草稿创建-编辑-发布在同分钟只占用 `CreateTask` 的一次速率配额。
- **实测证据**：新增 `TestDraftEditAndPublishEnforceTaskCreateTenantPolicy`；实现前在越限编辑校验 FAIL（实返回 `<nil>`），实现后 `go test ./internal/commandcenter -run '^TestDraft|^TestTenantPolicy' -count=1 -v` **6/6 PASS**（`8.511s`）。全仓 `gofmt -l internal/commandcenter` 无差异、`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia`、全仓 `go test -vet=off ./... -tags skipCi -count=1 -p 1`（`internal/commandcenter` `129.137s`、`routers` `11.839s`、`sdk/adapter` `7.423s`、`tools/ccrace-evidence` `0.746s`、`tools/ccrelease-evidence` `0.851s` 等全包 PASS）与 `git diff --check` 全部退出 0。
- **远程进展（`37068d37`）与本轮待复验**：`37068d377ed0df0eda7974ecac7f75d69f75f935b64f46fdc0eef005ce9730c2` 推送 `agent-organization-os/main` 后实测 `Command Center browser acceptance`（`47602973440`）、`sdk-conformance`（`47602973538`）与 `dependency-audit`（`47602973518`）三流 `success`；`Build`（`47602973396`）最终完成态与 `v2` 清单因未认证 GitHub REST API 达到速率上限未能拉取。

## 3.55 `VerifyTask` `AdapterCheck` 策略拦截与全仓回归（2026-12-06）

- **TDD 与实现**：`internal/commandcenter/verifier.go` 的 `VerifyTask` 在通过 `checkAdapterAdmissible`、`planAdapter`、白名单程序与 `validateExecutionArgv` 检查后调用 `evaluateTenantPolicyTx(..., PolicyActionExecutionStart, PolicyEvalContext{BudgetCents: t.Budget, AdapterKind: adapter.Kind})`，并在 `precheck` 结束时无条件提交事务，使非订阅适配器的共享速率配额与订阅准入一并持久提交；前置检查失败仍回滚、已完成的幂等重放直接返回原记录且不耗配额。
- **实测证据**：新增 `TestVerifierAdapterCheckEnforcesExecutionStartTenantPolicy`；修改前在超预算拒绝断言 FAIL（实返回 `<nil>`），修改后 `go test ./internal/commandcenter -run '^TestVerifier|^TestTenantPolicy|^TestDraft' -count=1 -v` **13/13 PASS**（`14.325s`）。全仓 `gofmt -l internal/commandcenter` 无差异、`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia`、全仓 `go test -vet=off ./... -tags skipCi -count=1 -p 1`（`internal/commandcenter` `129.434s`、`routers` `12.025s`、`sdk/adapter` `6.924s`、`sdk/conformance/runner` `1.155s`、`tools/ccrace-evidence` `0.714s`、`tools/ccrelease-evidence` `0.985s` 等全包 PASS）与 `git diff --check` 全部退出 0。
- **远程进展（`03a37bd4`）与待收口**：`03a37bd4ee8278da6ac51a2fe7921bb030ca12e26e04ac5781450541bcac0971` 推送 `agent-organization-os/main` 后实测 `Command Center browser acceptance`（`47604313022`）、`sdk-conformance`（`47604313043`）与 `dependency-audit`（`47604313024`）三流 `success`，`Build`（`47604313026`）在最新查询时仍处 `in_progress`。外部发布门禁不变。

## 3.56 治理/通知面板可访问性一致化与生态复核（2026-12-06）

- **TDD 与实现**：为 `web/src/pages/CommandCenterPage.tsx` 中的 `MessageGovernancePanel`、`WebhookPanel`、`TokenPanel`、`WorkspaceRolesPanel`、`NotificationPanel` 与 `LiveProject` 实时/刷新按钮统一补充装饰图标 `aria-hidden="true"` 与加载中 `<p role="status" aria-live="polite">` 实时区域；先于 `web/tests/command-center-a11y.test.mjs` 新增 `Governance and notification panels hide decorative icons and announce loading states` 并观测预期 FAIL（`MessageGovernancePanel` 缺少 `aria-hidden="true"`）。
- **实测证据**：修复后 `npm.cmd --prefix web run test:command-center` **129/129 PASS**（0 FAIL / 0 SKIP）、`npm.cmd --prefix web run typecheck`、`lint` 与隔离临时目录生产 Vite build（`22.37s`）全部退出 `0`；同步运行 `go run ./tools/skillregistry -check`（54 skills）、`go run ./tools/dependencyreport -check`（184 modules）、`go run ./tools/teamtemplate`（3 templates）与 `go run ./sdk/conformance/runner`（`typescript_steps:8`、`python_steps:8`、`project_events:3`、`idempotent:true`）全部通过。
- **未验证**：本次前端/文档修改未重跑全仓 Go 测试或本机 Chromium，尚待提交并推送触发远程四流同 SHA 验收；实体设备/屏幕阅读器、原始 ZIP 核验、低权限隔离与外部部署门禁仍开放。

## 3.57 设备投递打开任务的范围、代次和只读焦点（2026-12-06）

- **测试先行**：在 `web/tests/command-center-a11y.test.mjs` 新增以下七项命名回归，先运行 `cd web; node --experimental-strip-types --test --test-name-pattern '^(Delivery |Device panel opens structured|Opt-in delivery fixture)' tests/command-center-a11y.test.mjs`，实现前 7/7 FAIL（功能尚不存在），实现后七项全部 PASS：
  - `Delivery task pointers resolve only from the committed device query and scope`
  - `Delivery catalog reads carry the exact task only within the current workspace`
  - `Delivery initial task reads wait for an exact fresh graph without a default task`
  - `Delivery project focus delegates only confirmed task routes to the fresh task view`
  - `Delivery task buttons are named, available only for populated reads, and independent of acknowledgement`
  - `Device panel opens structured delivery pointers through fresh catalogs and task reads without a write`
  - `Opt-in delivery fixture exposes an unavailable task pointer without inventing task records or writes`
- **本地执行**：Web 目录 `npm.cmd run test:command-center` **136/136 PASS**（0 FAIL / 0 SKIP，`14.620s`），根目录 `npm.cmd --prefix web run typecheck`、`npm.cmd --prefix web run lint` 与分别在临时目录构建生产 `index.html` / 响应式 `tests/command-center-responsive.html` 的 Vite build 退出 0；`gofmt -w` 格式化浏览器测试后 `go test -c -o <临时目录>/browsertest.exe ./internal/commandcenter/browsertest` 退出 0 且二进制存在。
- **扩展浏览器门禁与 `8d74c9b1` 同 SHA 远程实测**：`TestCommandCenterResponsivePanelsInBrowser` URL 新增 `staleDelivery=1`，保留已有待办、通知及设备切换断言。390/768/1280 三视口须从 Settings 用 Enter 打开真实合成 pointer：`Editorial review` 重新读取工作区、项目及图后聚焦精确详情；`Unavailable delivery task` 在新图缺席时聚焦具名任务图，无选中卡片、无缺失 ID 的详情请求。观测两次最新双目录/任务图请求和全程零非 GET 请求，确保未暗中确认/写入。`web/tests/command-center-responsive.md` 已登记复测流程。随后提交 `8d74c9b11834eb0ac9990b6c53bca959de62a677ff3ae0e98413e3375c0f4628` 推送 `agent-organization-os/main`，GitHub REST 实测四流同 SHA 全部 `push` / attempt `1` / `completed | success`：`Build` `47623248277`（5 个必需 job 全成功，产物 `command-center-race-evidence` `15977105365` `33,585` 字节，`sha256:4aa1f306c2275d9be31fcf751e04c5dd41d50eaef6f5f5d0829628d32b581e75`）、`sdk-conformance` `47623248156`、`Command Center browser acceptance` `47623248130`（`rendered-viewports` `145998876793` 成功，产物 `command-center-browser-evidence` `15976322914` `939` 字节，`sha256:5ded18c3e8bcc52e78c6c58b2c4e73f0c0826437278807d81ee58733f2f7326f`）与 `dependency-audit` `47623248191`；`node web/scripts/check-command-center-release-metadata.mjs` 返回 `openagent.release-metadata/v2`、`metadata_consistent: true`、`artifact_contents_verified: false`。
- **未验证**：实体设备/辅助技术、原始 ZIP 字节下载校验和外部运行时隔离/部署门禁保持开放。既有治理权限、schema 与 CI 证据解析契约未修改。

## 3.58 PWA 安装壳的持久焦点、安装/网络/复制状态与三视口试跑（2026-12-06）

- **测试先行**：在 `web/tests/command-center-app.test.mjs` 新增三项命名用例，Web 目录 `node --experimental-strip-types --test --test-name-pattern '^PWA shell' tests/command-center-app.test.mjs` 在实现前 3/3 按预期 FAIL（组件尚不存在），实现后全部 PASS：
  - `PWA shell keeps the browser install action focusable through a single offer and announces its outcome`
  - `PWA shell discloses a labeled read-only address and exposes persistent network and copy status regions`
  - `PWA shell remains a presentation of the existing install controller and fixed application address`
- **本地检查**：`npm.cmd run test:command-center` **139/139 PASS**（含 9 项 app 用例，0 FAIL / 0 SKIP，`49.274s`），`npm.cmd --prefix web run typecheck`（最后一次夹具修改后再次通过）、`npm.cmd --prefix web run lint`、临时目录独立生产/响应式 Vite build、`go test -c -o <临时目录>/browsertest.exe ./internal/commandcenter/browsertest` 退出 0。宿主定向 `go test -vet=off -tags skipCi ./routers ./embedsupport -run '^(TestCommandCenterManifestStaticContentType|TestCommandCenterEmbeddedWebAppAssets)$' -count=1 -v` 两项父测试及六个 identity/gzip 子场景 PASS（`routers` `0.375s`、`embedsupport` `0.352s`）；`git diff --check` 与浏览器测试 `gofmt -l` 无差异。无新依赖和治理、API、schema 改动。
- **浏览器扩展与复现**：从仓库根目录实际执行 `go test -json ./internal/commandcenter/browsertest -run '^TestCommandCenterResponsivePanelsInBrowser$' -count=1 -v`，测试 URL 包含 `preview=1&appShell=1&staleAttention=1&staleNotification=1&staleDelivery=1`，无真实项目、凭证、剪贴板、系统安装或网络切换。新断言验证 Enter 仅触发一次合成 offer、prompting/dismissed 保持同一按钮与焦点、在线/离线同一 live region、Tab/Enter 控制安装说明、剪贴板失败/成功和只读固定地址的选择、手机 44px 控件及 16px 输入字体；保留全部既有任务、通知、设备、ARIA 与布局断言。
- **真实本机结果（未通过）**：Go `go1.27.4 windows/amd64`、Node `v24.20.0`，临时 fixture 构建、HTTP 预检与独立 Chromium 启动成功。390px 导航（`responsive_test.go:127`）`context deadline exceeded`（35.01s），768px 同处 `context canceled`（35.63s），1280px 视口初始化（124 行）`context canceled`（0.00s）。父测试 81.43s、包 84.359s；实际 JSONL 中三个具名子测试和父测试/包均 FAIL，Go 退出 1。`node web/scripts/check-command-center-browser-evidence.mjs <同次 JSONL>` 拒绝该证据（`browser test fail: TestCommandCenterResponsivePanelsInBrowser/390px`），退出 1。三场景均未进入 DOM/焦点断言，不能认定为 UI 逻辑失败或通过。未修改任何启动选项、超时、跳过规则或证据契约。
- **待验证**：本机 GitHub CLI 的只读 `gh run list` 查询未登录、退出 1；仍需新候选同 SHA 的四流 CI，真实 OS 安装、手机/平板/屏幕阅读器、原始 ZIP 与低权限隔离、外部部署门禁；本次未重跑全仓 Go 回归。见 `web/tests/command-center-app.md` 和 `web/tests/command-center-responsive.md`。

## 3.59 `TokenPanel` 审计过滤一致性与 `CapabilityDiagnosticsPanel` 冲突检查取消/播报（2026-12-06）

- **测试先行**：在 `web/tests/command-center-a11y.test.mjs` 新增 `TokenPanel binds MCP audit results and JSON exports to the loaded filter with polite loading announcements` 与 `CapabilityDiagnosticsPanel cancels in-flight conflict checks on unmount or scope change and announces progress`；实现前运行 `node --experimental-strip-types --test --test-name-pattern '^(TokenPanel binds MCP audit|CapabilityDiagnosticsPanel cancels in-flight)' tests/command-center-a11y.test.mjs` 2/2 按预期 FAIL（缺少 `tokenAuditViewForQuery` 与 `conflictController`）。
- **实现与本地实测**：为 `TokenPanel` 导出 `tokenAuditViewForQuery` 并接入 `AbortController`、冻结 `filterSnapshot` 导出与独立 `role="status" aria-live="polite"` 加载状态；为 `CapabilityDiagnosticsPanel` 接入 `conflictController`（传递 `AbortSignal` 并在项目/组织切换或卸载时中止重置）及 `role="status" aria-live="polite"` 检查状态提示。修改后运行：
  - `npm.cmd --prefix web run test:command-center`：**141/141 PASS**（0 FAIL / 0 SKIP，`47.506s`）；
  - `npm.cmd --prefix web run typecheck`、`npm.cmd --prefix web run lint`：均退出 `0`；
  - 隔离临时目录 Vite 生产构建（3032 modules，`1m 3s`）与响应式夹具构建、`go test -c -o <temp>.exe ./internal/commandcenter/browsertest`、`go vet ./internal/commandcenter/browsertest`、`go test -vet=off -tags skipCi ./routers ./embedsupport -run '^(TestCommandCenterManifestStaticContentType|TestCommandCenterEmbeddedWebAppAssets)$' -count=1`（`routers` `0.330s`、`embedsupport` `0.360s`）与 `gofmt -l internal/commandcenter/browsertest/responsive_test.go`：均退出 `0`。
- **未验证**：新候选（含 §3.58 与本节改动）尚待提交推送并在远程同 SHA 四流 CI 复验；未重跑全仓 Go 测试或本机 Chromium 渲染，实体设备/屏幕阅读器、原始 ZIP、低权限隔离与外部部署门禁保持开放。

## 3.60 `8d74c9b1` 实际远程证据独立复核及 `e8f39dec` 本地候选门禁回归（2026-12-06）

**已推送候选（独立复核）**：授权 GitHub 接口查询 `XuShan-Lyann/Agent-Organization-OS/main`，实际 run 的 `head_sha` 皆为 `8d74c9b11834eb0ac9990b6c53bca959de62a677ff3ae0e98413e3375c0f4628`，`event=push`、`run_attempt=1`、`status=completed`、`conclusion=success`。实际完整 job 页面 `total_count` 与条数分别为 7/3/1/1，保留校验器要求的原字段而非补造元数据。

| 工作流 | Run ID | 本轮实际证据 |
|---|---:|---|
| Build | 47623248277 | Job `145998877172` Linux race、Windows smoke、Frontend、Backend、Go-Linter 必需步骤成功 |
| sdk-conformance | 47623248156 | TS/Go contract、Python 最低版与 3.12、离线 wheel 必需步骤成功 |
| Command Center browser acceptance | 47623248130 | Job `145998876793` 归档集成、三视口渲染与保存证据成功 |
| dependency-audit | 47623248191 | Job `145998876768` 许可矩阵、govulncheck、allowlist 及保存扫描输出成功 |

- **v2 元数据及真实 runner 日志**：`node web/scripts/check-command-center-release-metadata.mjs <manifest>` 实测 `metadata_consistent:true,artifact_contents_verified:false`。从实际解码 job 日志在内存复用经检查的 `projectRunnerLog` 函数脱敏投影（race 1769 行、归档集成 24 行、browser 38 行，不保存原始不透明日志），再运行 `go run ./tools/ccrace-evidence`、`node web/scripts/check-command-center-release-integration-evidence.mjs`、`node web/scripts/check-command-center-browser-evidence.mjs`：**28/28 必需 race、440 总 PASS**、仅规范允许的 `TestLocalAdapterMemoryQuotaTerminatesRealProcess` Windows-only SKIP、四个归档场景、390/768/1280 PASS，三解析器退出 0。此为 8d74 的旧候选（含 `staleDelivery`，不含后续 `appShell`）。
- **脱敏复算输入指纹**（本机 `.tmp-cc-release-8d74c9b1-1a364fb0-*`，Git 忽略；非原始 ZIP）：manifest `4BF2A46E4430F416EE87986318F7BF0AE7E2C6CB161699E5F8FAB90CC39E5FF6`；race `E4BE632657571B241E3140075B1182F37897C4ADAA0962BBAB1D83B43F51388E`；release-integration `87767E3FB7146B9FD3848AAD30E5FCB403EEC748C34E9FC90086A973047B6852`；browser `9027BA47BF599F9715076CB978A0019B7CB833E0410EB3C00B213C9784AC1396`（SHA-256）。
- **原始 ZIP 边界**：race artifact `15977105365`，33585 bytes，`sha256:4aa1f306c2275d9be31fcf751e04c5dd41d50eaef6f5f5d0829628d32b581e75`；browser artifact `15976322914`，939 bytes，`sha256:5ded18c3e8bcc52e78c6c58b2c4e73f0c0826437278807d81ee58733f2f7326f`。两者 metadata 均属上述确切 run/repo/main/SHA。授权下载接口返回文件引用，但本机正常 HTTP 文件传输各报 `HttpRequestException`、退出 1；未拿到本地可哈希原字节、未运行合并 ZIP 验收，不将 `artifact_contents_verified` 置 true。

**下一候选本地回归**：本机新提交 `e8f39decacaf33dffc0aa58d10f5e36ea399f65d2f2557542641a06c91c3faf7` 的 Web 门禁起止及提交后干净工作树的内容指纹一致（`git ls-files --cached --others --exclude-standard -z` 去重排序、常规文件实际字节 SHA-256、逐路径/类型/摘要记录再做 SHA-256）：1349 文件、18,422,408 bytes、`9d87df0b21f2ab37d01231ea9648f3741677597f305cd05f1554cf13aadb4f2a`。前期有并行 Web/文档修改，因此前期整树指纹不等于这一候选；Go 生产代码、SDK 与 shell skeleton 源码在 `8d74c9b1..e8f39dec` 未改变，Go 的唯一修改为既有扩展浏览器测试。以本机实际命令结果而非远端新候选绿灯记录：

| 执行项 | 实测结果 |
|---|---|
| `go build ./...` / `go vet ./...` / `go vet -unsafeptr ./tool/windows_uia` | 退出 0（190.26s / 87.34s / 5.69s）；build 有原地 stat cache 写入 Access is denied 警告但最终成功，无改缓存/权限 |
| `go test -json -vet=off ./... -tags skipCi -count=1 -p 1` | 退出 0，872 个测试 PASS 事件（含父/子）、31 个包有测试且 PASS、27 个无测试包单列、1 个命名 SKIP、0 FAIL；`internal/commandcenter` 135.045s、`routers` 3.666s、`sdk/adapter` 11.939s、`sdk/conformance/runner` 1.383s、`tools/ccrelease-evidence` 1.042s；完整本地 JSONL 摘要 SHA-256 `7B0A62E8F099ABBB8BB6E4EBF72DEA15AD46A552843BC09585164AF23522C6E2` |
| Web | **141/141 PASS**（15.403s，0 FAIL/SKIP），typecheck/lint、隔离生产/fixture build、生产 `index.html`、manifest、192/512 PNG、`CommandCenterAppPage` chunk、fixture HTML 均检查成功 |
| Clients / SDK | desktop 2/2、mobile 2/2、TS 24/24、三端各自 `typecheck`、TS `test:package` 1/1（离线 npm tarball，13.070s）、Python 3.12.10 `unittest` 37/37（1.515s） |
| 生态与实际协议回环 | `go run ./sdk/conformance/runner -python <本机 Python312>`：`typescript_steps:8,python_steps:8,project_events:3,idempotent:true`；skillregistry 54、dependencyreport 184、teamtemplate 3 全部通过 |
| 具名归档集成 | `go test -json ./tools/ccrelease-evidence -run '^TestReleaseEvidenceCLIReusesActualMetadataRaceAndBrowserParsers$' -count=1 -v` 四个场景 PASS（父 7.73s），`check-command-center-release-integration-evidence.mjs` 对同次 JSONL 验收成功 |

- **跳过与外部门禁**：`TestGetVersionInfoReturnsDisplayVersionWhenGitIsAvailable` 定向复跑确认原规则 SKIP：`core.repositoryformatversion does not support extension: objectformat`，不能把 Go 退出 0 当该测试通过。Python 本机 `import setuptools` 报 `ModuleNotFoundError`，未安装依赖/未运行本地 wheel。原始 ZIP、实体设备/辅助技术、真实系统安装、OS/CLI/SSH 隔离与外部 Connector/OTLP 门禁不变。仅更新证据文档，未改测试、API 或治理约束。

**同次推进中的新远端候选**：最初查询 `main` 仍为 `8d74c9b1`，后续确认已推进 `e8f39decacaf33dffc0aa58d10f5e36ea399f65d2f2557542641a06c91c3faf7`。实际 REST run/job 页确认以下四个均为 main/push/attempt 1/该完整 SHA：

| 工作流 | Run ID | 实际状态（最近查询） |
|---|---:|---|
| Build | 47626132467 | `in_progress`，Job `146007881276` Linux concurrency tests、`146007881453` Windows CI 子集在执行；后续必需 job 尚待完成 |
| sdk-conformance | 47626132521 | `completed/success`，Python Job `146007881412` 含最低版本、3.12 与离线 wheel 成功，TS、Go contract 成功 |
| Command Center browser acceptance | 47626132550 | `completed/success`，Job `146007881444` 具名归档集成解析及真实 390/768/1280 夹具渲染成功 |
| dependency-audit | 47626132522 | `completed/success`，Job `146007881450` 许可矩阵、govulncheck 与 allowlist 步骤成功 |

新 browser job 实际日志脱敏投影为 24 行 release-integration、49 行 browser；原两个 CLI 独立复算 **4/4 归档场景、390/768/1280 PASS**，退出 0，包含 `e8f39dec` 的 `appShell=1` 夹具及之前的 stale 指针断言。Git 忽略的 `.tmp-cc-release-e8f39dec-37621557-*` 指纹：release-integration `87767E3FB7146B9FD3848AAD30E5FCB403EEC748C34E9FC90086A973047B6852`，browser `42BFD14347FA878043013A2C8430E05C2B7DCD5E17FACDD8CD24EDF376B844EB`。新 browser artifact `15978081194`，1033 bytes，远端声明 `sha256:5587194bdd67b2c0a449e485b1dde32ce606aa67db331dbeaf097540589bfca0`，未取得本地原字节。Build 未完成前不将新候选标成四流全绿或 `metadata_consistent:true`；不得用 8d74 的 race/ZIP 替代。

### 3.61 阶段 7 全套功能与发布前回归（schema v35，2026-12-06）

在最终代码与迁移修复提交 `4d68b76d` 之后，本地完整执行并观测到以下结果：

| 检查项 | 命令与实测结果 |
|---|---|
| Go 编译与静态检查 | `go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia` 均退出 0 |
| Go 全仓 CI 等价测试 | `go test -json -vet=off ./... -tags skipCi -count=1 -p 1` 退出 0：**887** 项 PASS、**0** 项 FAIL、31 个测试包通过、27 个无测试文件包、1 项环境约束 SKIP（`TestGetVersionInfoReturnsDisplayVersionWhenGitIsAvailable`）；涵盖 `TestRuntimeTaskDependencies*`、`TestOrgProposals*`、`TestWorkspacePolicyAndProposal*`、`TestSchemaMigrationFromVersion32`、`TestTeamMatrix*`、`TestHarnessHandoff*`、`TestIDEWorkspace*` 及全量历史不变量与迁移测试 |
| Web 与构建检查 | `npm.cmd --prefix web run test:command-center` **150/150 PASS**（0 FAIL / 0 SKIP）、`npm.cmd --prefix web run typecheck`、`npm.cmd --prefix web run lint`、隔离目录生产与 `VITE_COMMAND_CENTER_FIXTURE=responsive` Vite 构建、`go vet ./internal/commandcenter/browsertest` 与 `go test -c -tags skipCi ./internal/commandcenter/browsertest` 均退出 0 |
| 多端骨架与跨语言 SDK | `clients/desktop` 2/2 + `typecheck`、`clients/mobile` 2/2 + `typecheck`、`sdk/typescript` 24/24 + `typecheck`、`sdk/python` 37/37（Python 3.12）、`go run ./sdk/conformance/runner` 双向回环 `typescript_steps:8, python_steps:8, idempotent:true` 全部退出 0 |

仍未在本机闭环的外部与远程门禁：推送后的新提交序列在目标分支上的同 SHA 四流 GitHub Actions CI（Linux `-race`、Python wheel 与 390/768/1280 Chromium 真实渲染）、原始归档 ZIP 核验、低权限 OS/容器/SSH 隔离及外部 OTLP/Connector 部署。

### 3.62 `7cab1030` 响应式修复、本地 Edge 三视口渲染与同 SHA 远程四流门禁（2026-12-06）

- **本地 Edge 实机渲染修复**：针对 `8ce7c5d3` 在 `rendered-viewports` 的 `390px` 失败，经 `CHROME_PATH="C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe" go test -count=1 -v ./internal/commandcenter/browsertest` 复现确认 `settings` 分区触发 `scrollWidth > clientWidth + 1`。为 `WorkspaceGovernancePanel` 与 `IDEWorkbenchPanel` 网格/容器补充 `min-w-0` 并在 `web/tests/command-center-responsive-fixture.ts` 桩定 `/policies`、`/proposals`、`/ide-workspace` 后，本机重跑 **390/768/1280 全 PASS**（`13.66s`：`390px` `1.60s`、`768px` `1.04s`、`1280px` `0.94s`），同步复跑 Web **150/150 PASS**、`typecheck`、`lint` 与 `git diff --check` 全部退出 0。
- **远程同 SHA 四流 CI 与元数据对账（`7cab1030520a25c92b1d713db7b7b7843f21600be3eb638df4db49627fe72a60`）**：四流全部 push/attempt 1/`completed | success`——`Build` `47633383874`（含 Linux `-race` 与 `Go-Linter`）、`sdk-conformance` `47633383839`、`Command Center browser acceptance` `47633383902`、`dependency-audit` `47633383849`；`node web/scripts/check-command-center-release-metadata.mjs` 返回 `schema: "openagent.release-metadata/v2"`、`metadata_consistent: true`、`artifact_contents_verified: false`（`command-center-race-evidence` `15981217117` / `34617` bytes，`command-center-browser-evidence` `15980806778` / `1026` bytes）。原始 ZIP 本地按字节核验及 OS/SSH 隔离/实机/外部部署门禁仍开放。

### 3.63 `500eb5cc` 远程复核与 Web `TeamMatrixPanel` 回归（2026-12-06）

- **目标分支 `500eb5cc` 实测**：四流均 `completed | success`（`Build` `47634839053`、`sdk-conformance` `47634839048`、`Command Center browser acceptance` `47634839079`、`dependency-audit` `47634839047`），`check-command-center-release-metadata.mjs` 返回 `metadata_consistent: true`、`artifact_contents_verified: false`。
- **Web `TeamMatrixPanel` 最终编辑后回归**：`npm.cmd --prefix web run test:command-center` **152/152 PASS**（0 FAIL / 0 SKIP）、`typecheck`、`lint`、生产与响应式夹具 Vite 构建全部退出 0；本机 Edge `TestCommandCenterResponsivePanelsInBrowser` **390px（`1.61s`）/ 768px（`0.95s`）/ 1280px（`0.80s`）全部 PASS**（总耗时 `13.70s`）。新提交仍须在推送后取得目标分支同 SHA 远程 CI 复验，原始 ZIP 与外部隔离/真机/实模评估门禁不变。

### 3.64 `f0cb84bc` 远程复核与阶段 7 填充夹具及 IDE 多面板三视口渲染（2026-12-06）

- **目标分支 `f0cb84bc` 实测**：提交 `f0cb84bc2c95ac3f1588a483f646d43bb8d524972732cf8c835bb6ba43f59012` 在 `XuShan-Lyann/Agent-Organization-OS/main` 四流均为 `push` / attempt `1` / `completed | success`（`Build` `47638071051`、`sdk-conformance` `47638071199`、`Command Center browser acceptance` `47638071228`、`dependency-audit` `47638071027`），`node web/scripts/check-command-center-release-metadata.mjs` 返回 `schema: "openagent.release-metadata/v2"`、`metadata_consistent: true`、`artifact_contents_verified: false`（`command-center-race-evidence` `15983057377` / `35152` bytes，`command-center-browser-evidence` `15982890848` / `1037` bytes）。
- **测试先行与夹具/UI 扩展**：在 `web/tests/command-center-a11y.test.mjs` 新增 `responsive fixture serves populated Phase 7 governance, team matrix, and IDE workspace records and stays read-only`，实现前运行按预期 FAIL（`0 !== 1`）。随后在 `web/tests/command-center-responsive-fixture.ts` 填充 `cap-create`、`prop-cap-1` 与 `ide-workspace` 四栏合成只读记录（含 64 位 SHA-256 产物与交接检查点），加固 `web/src/lib/command-center-ide-workbench.tsx` 窄屏约束，并在 `internal/commandcenter/browsertest/responsive_test.go` 新增 `IDE Workspace` 四栏与面板过滤及 `Settings` 矩阵/治理渲染断言。
- **本地回归实测**：`Set-Location C:\Users\15073\Desktop\项目\openagent\web; npm.cmd run test:command-center` **153/153 PASS**（0 FAIL / 0 SKIP，`13.73s`）、`npm.cmd --prefix web run typecheck`、`npm.cmd --prefix web run lint`、隔离临时目录生产与夹具 Vite 构建、`gofmt -w`、`go vet ./internal/commandcenter/browsertest` 与 `git diff --check` 全部退出 0。本机 Edge 通过 `CHROME_PATH="C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe"` 运行 `go test -json ./internal/commandcenter/browsertest -run '^TestCommandCenterResponsivePanelsInBrowser$' -count=1 -v`（沙箱内曾在启动独立浏览器会话阶段因环境限制取消，非沙箱实跑成功）与 `node web/scripts/check-command-center-browser-evidence.mjs` 均退出 0：**390px（`1.44s`）/ 768px（`1.21s`）/ 1280px（`0.81s`）全部 PASS**（总耗时 `12.77s`，包 `12.988s`）。新提交仍须在推送后取得目标分支同 SHA 远程 CI 复验，原始 ZIP、低权限隔离、实机/辅助技术与实模评估门禁保持开放。

### 3.65 `5b0337aa` 远程复核与 FR-054 / FR-045 收口回归（2026-12-06）

- **目标分支 `5b0337aa` 实测**：提交 `5b0337aa6bf82aa548eeb8539c083c888ec8971eda31037a64c85bb2d9a7e415` 在 `XuShan-Lyann/Agent-Organization-OS/main` 四流均为 `push` / attempt `1` / `completed | success`（`Build` `47643333697`、`sdk-conformance` `47643333682`、`Command Center browser acceptance` `47643333699`、`dependency-audit` `47643333644`），`node web/scripts/check-command-center-release-metadata.mjs` 返回 `schema: "openagent.release-metadata/v2"`、`metadata_consistent: true`、`artifact_contents_verified: false`（`command-center-race-evidence` `15985645836` / `34540` bytes，`command-center-browser-evidence` `15984553127` / `1038` bytes）。
- **测试先行与 `FR-054` / `FR-045` 实现**：在 `internal/commandcenter/policy_quota_test.go` 新增 `TestTenantPolicyArtifactPublishDenyBudgetAndRateLimit` 与 `TestAutoRecoverySchedulerCooldownRetryableHandoffAndLifecycleSafety`；随后接入 `PolicyActionArtifactPublish`（`policy_engine.go`、`store.go` `SubmitResult`、`artifact_content.go` `AttachArtifactContent` `SkipRate: true`）与 `auto_recovery.go`（`ReconcileAutoRecoveryOnce` / `StartAutoRecovery`，接入 `controllers/commandcenter.go`），同时在 `docs/adr/0036-web-pwa-delivery-scope.md` 落地 `FR-045` v1 Web/PWA 交付决策。
- **本地全套实测**：定向 `go test ./internal/commandcenter -tags skipCi -run "^(TestTenantPolicy|TestAutoRecoveryScheduler|TestCrossReplicaSharedRateQuota|TestSchemaMigrationFromVersion31)" -count=1 -v` **6/6 PASS**（`15.611s`）；`gofmt -w`、`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia`、全仓 `go test -json -vet=off ./... -tags skipCi -count=1 -p 1`（**889 PASS / 0 FAIL / 31 pkg ok / 27 no-test / 1 SKIP**：`util:TestGetVersionInfoReturnsDisplayVersionWhenGitIsAvailable`，`internal/commandcenter` `173.885s`、`routers` `12.803s`、`sdk/adapter` `10.451s`、`tools/ccrelease-evidence` `0.978s`）、`go run ./sdk/conformance/runner -python "C:\Users\15073\AppData\Local\Programs\Python\Python312\python.exe"`（`typescript_steps:8, python_steps:8, idempotent:true`）、Web `npm.cmd run test:command-center` **153/153 PASS**（`14.25s`）及 `clients/desktop`（2/2 + `tsc`）、`clients/mobile`（2/2 + `tsc`）均退出 0。新提交仍须推送至目标分支完成同 SHA 四流远程验收（含 Linux `-race`），原始 ZIP、`FR-051` 低权限 OS/容器/SSH 隔离、真机/屏幕阅读器与实模评估门禁保持开放。

### 3.66 `dc6345f6` 浏览器测试重排点击竞态修复与连续压测（2026-12-06）

- **远程与本地复现**：`dc6345f6` 推送后 `Build`（`47649025722`）、`sdk-conformance`（`47649025698`）与 `dependency-audit`（`47649025669`）通过，`Command Center browser acceptance`（`47649025668`）失败；本机 Edge `go test ./internal/commandcenter/browsertest -run '^TestCommandCenterResponsivePanelsInBrowser$' -count=2 -v` 复现 `chromedp.Click` 在面板高度重排时的偶发超时（`responsive_test.go:285` 与 `:279`）。
- **修复与 `-count=5` 压测**：将 `internal/commandcenter/browsertest/responsive_test.go` 中 `workspace`/`replay`/`observability`/`settings` 切换与 `IDE panel filter` 按钮改为 `WaitVisible + Focus + KeyEvent(kb.Enter)`，`gofmt -w`、`go vet ./internal/commandcenter/browsertest` 与本机 Edge `go test ./internal/commandcenter/browsertest -run '^TestCommandCenterResponsivePanelsInBrowser$' -count=5 -v` **5/5 轮（15 次视口）全部 PASS**（总耗时 `69.080s`）。待推送验证同 SHA 四流远程 CI。

### 3.67 `647c091d` 远程四流复核与 FR-051 容器运行时强隔离回归（2026-12-06）

- **目标分支 `647c091d` 实测**：提交 `647c091d0de1c6a001948fbd8963396383acd4c9c759ba137bc37c3ea553f306` 在 `XuShan-Lyann/Agent-Organization-OS/main` 四流均为 `push` / attempt `1` / `completed | success`（`Build` `47652515071`、`sdk-conformance` `47652515072`、`Command Center browser acceptance` `47652514972`、`dependency-audit` `47652515033`），`node web/scripts/check-command-center-release-metadata.mjs` 返回 `schema: "openagent.release-metadata/v2"`、`metadata_consistent: true`、`artifact_contents_verified: false`（`command-center-race-evidence` `15989287103` / `34865` bytes，`command-center-browser-evidence` `15989016163` / `1023` bytes）。
- **测试先行与容器强隔离实测**：在 `internal/commandcenter/os_isolation_test.go` 新增 `TestContainerIsolationCommandAndExecutionHardening`（合成 `podman` 可执行文件端到端验证 `--read-only`、`--cap-drop=ALL`、`--security-opt=no-new-privileges`、`--network=none`、`--user 10001:10001`、`--memory` 与宿主环境变量不泄露），实现后 `go test ./internal/commandcenter -tags skipCi -run "^(TestOSIsolation|TestContainerIsolation)" -count=1 -v` **3/3 PASS**（`15.203s`，保留未配置运行时返回 `ErrUnsupported` 契约）。
- **全仓回归（含 schema v36 合并收口）**：同步接入 `execution_termination.go`（schema v36 `termination_confirmed` 跨 Store 终止确认与 `watchExecutionCancellation`）、`auto_recovery_test.go`、Web 策略/提案/团队矩阵收口及 `review_regression_test.go:59` 终态夹具列对齐后，实测 `gofmt -w`、`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia`、`go run ./sdk/conformance/runner -python "C:\Users\15073\AppData\Local\Programs\Python\Python312\python.exe"`（`typescript_steps:8, python_steps:8, idempotent:true`）、Web `npm.cmd run test:command-center` **155/155 PASS**（`25.00s`）+ `typecheck` + `lint`、本机 Edge `TestCommandCenterResponsivePanelsInBrowser` **390/768/1280 PASS**（`14.26s`）与全仓 `go test -json -vet=off ./... -tags skipCi -count=1 -p 1`（**899 PASS / 0 FAIL / 31 pkg ok / 27 no-test / 1 SKIP**：`util:TestGetVersionInfoReturnsDisplayVersionWhenGitIsAvailable`，`internal/commandcenter` `148.96s`、`routers` `3.899s`）均退出 0。新提交待推送触发同 SHA 四流远程验收，原始 ZIP、真实 Linux 容器守护进程/OS UID 强隔离与真实 SSH 联调、真机/屏幕阅读器与实模评估门禁保持开放。

### 3.68 阶段 7 审查缺陷回归（2026-12-06）

- `TestTenantPolicyScopeIsImmutable` 覆盖直接保存和批准提案时对已存在策略作用域的保护。`TestTeamMatrixTerminalLifecycleKeepsAssignmentsReadOnly` 覆盖归档、取消与暂停时分工退出行为。`TestHarnessHandoffRequiresTargetRuntimeBinding` 验证无绑定时拒绝交接且不影响任务和审计记录。
- `TestAutoRecoveryWaitsForDurableTerminationAcrossStores` 用两个连接同一 SQLite 文件的 Store 核验取消后仍需等待持久化终止确认。`TestAutoRecoveryRetainsRedactedAttemptFailure` 核验重试审计保留失败原因且去除凭证内容。`TestExecutionTerminationMigrationKeepsUnsettledLegacyCancellationBlocked` 覆盖 v35 升级后仍有未确认取消的记录。`TestRemoteCancellationAcknowledgmentDoesNotReleaseExecution` 覆盖连接器仅确认已收到取消请求，以及随后查到签名终态两种路径。
- Web 回归覆盖省略零值限额的响应、带版本更新和明确停用、审批前展示经校验的变更，以及角色目录刷新和终态矩阵的可访问操作。暂存副本 Web 155 项通过，类型检查和 ESLint 通过。Edge 使用只读合成夹具通过 390、768、1280 三个视口。
- 容器执行补充（2026-12-07）：`TestContainerExecutionTerminationRequiresNormalAttachedExit` 使用合成 OCI 客户端，覆盖启动前失败、正常成功、容器内命令返回非零退出码、客户端异常、超时和人工取消。命令退出已确认时保持重试行为，终态不确定时拒绝新执行与自动重试。
- Linux 注册补充（2026-12-07）。`49f7b5b9` 的 Build 在 `TestContainerIsolationCommandAndExecutionHardening` 中发现容器的内存配额被误用宿主 Windows 限制拦截。修复后容器夹具仍声明实际内存上限并断言 OCI 参数。 [Linux Build 日志](https://github.com/XuShan-Lyann/Agent-Organization-OS/actions/runs/47747124378/job/146391373616)

### 3.69 阶段 7 只读 MCP / `ccctl` / TS & Python SDK / Conformance 对齐回归（2026-12-07）

- **测试先行红灯**：
  - `internal/commandcenter/mcp_test.go` 新增 `TestMCPPhase7ReadOnlyToolsAndCLI`，实现前运行 `go test ./internal/commandcenter -tags skipCi -run "^TestMCPPhase7ReadOnlyToolsAndCLI$" -count=1 -v` 按预期 FAIL（`unknown_tool`）。
  - `sdk/typescript/tests/client.test.mjs` 新增 `Phase 7 read-only governance and IDE methods fail closed on side effects, authority, and secret or snapshot leaks`、`sdk/python/tests/test_client.py` 新增 `test_phase7_read_only_governance_and_ide_fail_closed`，实现前运行均按预期 FAIL（`ideWorkspace is not a function` / `has no attribute 'ide_workspace'`）。
- **实现与全仓本地回归实测**：
  - Go 专项：`go test ./internal/commandcenter -tags skipCi -run "^(TestMCP|TestCCCTL)" -count=1 -v` **15/15 PASS**（`13.851s`）；`gofmt -w` 格式化、`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia` 均退出 `0`；全仓 `go test -json -vet=off ./... -tags skipCi -count=1 -p 1` 退出 `0`（**907 PASS / 0 FAIL / 31 pkg ok / 27 no-test / 1 环境 SKIP**：`util:TestGetVersionInfoReturnsDisplayVersionWhenGitIsAvailable`，其中 `internal/commandcenter` `130.295s`、`routers` `11.302s`、`sdk/adapter` `5.402s`、`sdk/conformance/runner` `1.039s`、`tools/ccrace-evidence` `0.627s`、`tools/ccrelease-evidence` `0.8s`）。
  - 双语言 SDK 与回环：`npm.cmd --prefix sdk/typescript test` **25/25 PASS**、`tsc.cmd -p sdk/typescript/tsconfig.json --noEmit` 退出 `0`、`test:package`（离线 tarball 安装与导入）**1/1 PASS**；Python 3.12 `unittest` **38/38 OK**（`1.187s` / `1.248s`）；`go test ./sdk/conformance/runner -count=1 -v` PASS（`3.038s`）；`go run ./sdk/conformance/runner -python "C:\Users\15073\AppData\Local\Programs\Python\Python312\python.exe"` 退出 `0`（`typescript_steps:8, python_steps:8, task_count:1, message_count:1, task_version:1, project_events:3, idempotent:true`，已覆盖 18 项 `required_tools` 与 5 个新只读 SDK 方法）。
  - Web 与格式检查：从 `Set-Location "C:\Users\15073\Desktop\项目\openagent\web"` 执行 `npm.cmd run test:command-center` **155/155 PASS**（0 FAIL / 0 SKIP，`47.575s`；注：在 Windows 上通过小写盘符 `c:\...` 运行 `npm --prefix web` 会因 Node ESM `C:`/`c:` 双重加载 React 触发 6 项 Hook 误报，需以一致盘符进入 `web` 目录执行）；`git diff --check` 退出 `0`。
- **补跑本地新装工具预检（同提交 `352a6ffb` 源码零改动）**：
  - `gofumpt v0.12.0 -l internal/commandcenter/mcp.go internal/commandcenter/client.go internal/commandcenter/mcp_test.go`：无输出（零格式差异）。
  - 依赖与漏洞门禁：`go run ./tools/dependencyreport -check` 输出 `dependency license matrix is current (184 modules)`；`go test -vet=off ./routers -run TestPathGuard -count=1` PASS（`8.522s`）；`govulncheck v1.10.0 -json ./...` + `go run ./tools/vulnreport -allowlist docs/vulnerability-allowlist.json` 输出 `unique OSVs: 3 (reachable 3, imported-only 0, module-only 0)`、`finding records: 394`、`gate: PASS (all reachable vulnerabilities are allowlisted)`。
  - Python 3.14.7 与离线 wheel：`C:\Users\15073\miniconda3\python.exe -m unittest discover -s sdk/python/tests` **38/38 OK**（`1.154s`）；设置 `CC_SDK_CONSUMER_PYTHON` 为 Python 3.12 后运行 `package_test.py -v` **1/1 OK**（`55.661s`，输出 `Verified offline wheel consumer: Python 3.14` 与 `Python 3.12`）。
  - 本机 Edge 三视口与 Windows `-race`：`CHROME_PATH="C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe"` 运行 `go test -json ./internal/commandcenter/browsertest -run '^TestCommandCenterResponsivePanelsInBrowser$' -count=1 -v` 并通过 `check-command-center-browser-evidence.mjs` 校验（`390px` `1.48s`、`768px` `0.75s`、`1280px` `0.85s`、父 `13.38s`、包 `13.601s`）；`CGO_ENABLED=1 CC=gcc`（`C:\msys64\ucrt64\bin`）运行 `go test -race -tags skipCi -count=1 ./internal/commandcenter` 对 `^(TestMCP|TestCCCTL)` PASS（`29.969s`），28 项核心不变量集合 PASS（`67.908s`），0 data race。
- **未验证边界**：本机未安装 `golangci-lint`、Python 3.9.25、WSL2 与 Docker/Podman，未在本轮执行远程同 SHA 四流 CI（含 Linux `-race`、CI `Go-Linter` 与 Python 3.9.25 消费）、原始 ZIP 字节核验、真实 Linux OS/容器/SSH 隔离及真机/辅助技术门禁。

### 3.70 FR-051 执行面安全加固：SSH 证书认证、证书脱敏与容器资源/探针回归（2026-12-07）

- **测试先行红灯**：在 `runtime_ssh_test.go`（`TestSSHAdapterCertificateAuthenticationAndValidation`）、`secrets_test.go`（`TestDirectorySecretResolverLoadsSSHCertificateAndRejectsOrphanCert`）、`runtime_redaction_test.go`（`ssh_user_certificate` 子用例）及 `os_isolation_test.go`（`--pids-limit=256`、`--cpus=0.50` 与移除运行时二进制后探针 `HealthUnhealthy`）补齐测试，实现前 `go test` 按预期编译失败（`Certificate` 字段与 `sshAuthMethodsAt` 尚未实现）。
- **格式化与本地全量实测**：
  - `gofumpt v0.12.0 -w` / `-l` 对全部 10 个修改 Go 文件零差异；`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia` 退出 `0`。
  - 定向测试 `go test ./internal/commandcenter -tags skipCi -run "^(TestSSH|TestDirectorySecretResolver|TestExecutionOutputRedaction|TestOSIsolation|TestContainerIsolation|TestContainerExecutionTermination)" -count=1 -v` **17/17 顶层测试（含全部子用例）PASS**（`14.911s`）。
  - Windows `-race`（`CGO_ENABLED=1 CC=gcc`，`C:\msys64\ucrt64\bin`）：同上专项 PASS（`38.751s`，0 data race）。
  - 依赖与漏洞门禁：`go run ./tools/dependencyreport -check`（184 模块 current）；`govulncheck v1.10.0 -json ./...` + `go run ./tools/vulnreport -allowlist docs/vulnerability-allowlist.json`（`unique OSVs: 3 (reachable 3, imported-only 0, module-only 0)`、`finding records: 394`、`gate: PASS`）。
  - 全仓 Go：`go test -json -vet=off ./... -tags skipCi -count=1 -p 1` 退出 `0`（**916 PASS / 0 FAIL / 31 pkg ok / 27 no-test / 1 环境 SKIP**：`util:TestGetVersionInfoReturnsDisplayVersionWhenGitIsAvailable`，`internal/commandcenter` `125.805s`、`routers` `11.147s`、`sdk/adapter` `4.75s`、`sdk/conformance/runner` `2.486s`、`tools/ccrace-evidence` `0.573s`、`tools/ccrelease-evidence` `0.734s`）。
- **未验证边界**：未在本机运行真实 `docker`/`podman` 守护进程与真实低权限 SSH 宿主机联调（本机无 WSL2 / Docker / Podman），亦未推送执行远程同 SHA 四流 CI（含 Linux `-race` 与 CI `Go-Linter`）；`FR-051` 保持 `进行中`。

### 3.71 schema v36 `termination_unconfirmed` 跨 `TaskFacts` / Web / SDK 透出回归（2026-12-07）

- **测试先行红灯**：
  - `internal/commandcenter/facts_test.go` 新增 `TestTaskFactsSurfacesUnconfirmedExecutionTermination`，实现前 `go test` 按预期编译失败（`TerminationUnconfirmed` 未定义）。
  - `sdk/typescript/tests/client.test.mjs` 与 `sdk/python/tests/test_client.py` 扩展 `taskFacts`/`ideWorkspace` 非布尔 `termination_unconfirmed` 拒收断言，实现前均按预期 FAIL（2/2 失败）。
  - `web/tests/command-center.test.mjs` 与 `web/tests/command-center-a11y.test.mjs`（`IDEWorkbenchPanel and Task details surface accessible warnings for unconfirmed execution termination`）实现前运行按预期 FAIL（3/3 失败）。
- **实现后全套本地实测**：
  - Go：`gofumpt -w/-l` 零差异；`go test ./internal/commandcenter -tags skipCi -run "^TestTaskFacts" -count=1 -v` **4/4 PASS**（`5.911s`）；Windows `-race`（`TestTaskFacts*`）PASS（`12.937s`，0 data race）；`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia` 均退出 `0`；全仓 `go test -json -vet=off ./... -tags skipCi -count=1 -p 1` 退出 `0`（**917 PASS / 0 FAIL / 31 pkg ok / 27 no-test / 1 环境 SKIP**：`util:TestGetVersionInfoReturnsDisplayVersionWhenGitIsAvailable`，`internal/commandcenter` `123.977s`、`routers` `11.133s`、`sdk/adapter` `4.834s`、`sdk/conformance/runner` `0.974s`、`tools/ccrace-evidence` `0.559s`、`tools/ccrelease-evidence` `0.804s`）。
  - Web 与本机浏览器：在 `C:\Users\15073\Desktop\项目\openagent\web` 运行 `npm.cmd run test:command-center` **156/156 PASS**（0 FAIL / 0 SKIP）、`typecheck`、`lint` 及隔离目录 Vite 生产（`15.31s`）/夹具（`13.76s`）构建全退出 `0`；本机 Edge `TestCommandCenterResponsivePanelsInBrowser` **390px（`1.78s`）/ 768px（`1.05s`）/ 1280px（`0.76s`）全 PASS**（父 `11.56s`、包 `11.78s`），并通过 `check-command-center-browser-evidence.mjs` 校验。
  - SDK 与回环：TS SDK **25/25 PASS**、`tsc --noEmit` PASS、`test:package`（离线 tarball）**1/1 PASS**（`9.269s`）；Python 3.12（`1.314s`）与 3.14（`1.271s`）`unittest` 各 **38/38 OK**；`go run ./sdk/conformance/runner` 退出 `0`（`typescript_steps:8, python_steps:8, task_count:1, message_count:1, task_version:1, project_events:3, idempotent:true`）；`git diff --check` 退出 `0`。
- **未验证边界**：未在本轮推送执行远程同 SHA 四流 CI（含 Linux `-race`、CI `Go-Linter` 与 Python 3.9.25 消费）、原始 ZIP 字节核验、真实 Linux 容器/SSH 隔离及真机/辅助技术验收。

### 3.72 候选提交 b626b26a 远程同 SHA 四流与原始 ZIP 归档核验（2026-12-07）

- **远程四流实测（同 SHA `b626b26aa53836663bb802e5fa9d9ae983465df2157681999da37df8f3213d39`）**：推送至 `XuShan-Lyann/Agent-Organization-OS` `main` 后四条 `push` 工作流全绿：`Build` `47777629737`（attempt `1`）、`sdk-conformance` `47777629726`（attempt `2`；attempt `1` 中 `typescript` 作业 `146488598538` 虽 `conclusion: success` 与 `completed_at` 已落盘，但 GitHub API 作业 `status` 滞留 `in_progress`，不放宽门禁直接重跑取得干净 attempt `2`）、`Command Center browser acceptance` `47777629834`（attempt `1`）、`dependency-audit` `47777629709`（attempt `1`）。
- **元数据与原始 ZIP 字节核验**：
  - `node web/scripts/check-command-center-release-metadata.mjs <manifest.json> --artifacts-dir <artifacts>` 退出 `0`：`schema: "openagent.release-metadata/v2"`、`metadata_consistent: true`、`artifact_contents_verified: true`。
  - `go run ./tools/ccrelease-evidence <manifest.json> <artifacts>` 退出 `0`：`schema: "openagent.release-evidence/v1"`、`metadata_consistent: true`、`artifact_contents_verified: true`、`runner_evidence_verified: true`、`input_authenticity_verified: false`。
  - `command-center-race-evidence.zip`（ID `16041424698`，`37349` bytes，`sha256:cf8807bfaa8aa28c3ea13571ba69c7e6e33802f7ab6d1059ed6ce020e40ce720`，`verified_from_file: true`）：Linux `-race` `internal/commandcenter` `required_passed: 28`、`passed: 485`、`skipped: ["TestLocalAdapterMemoryQuotaTerminatesRealProcess"]`。
  - `command-center-browser-evidence.zip`（ID `16041501653`，`971` bytes，`sha256:7477bd418869f111cb2aabc22732fc32ef75c701605ad1c251416952847442b7`，`verified_from_file: true`）：`TestCommandCenterResponsivePanelsInBrowser` `viewports: [390, 768, 1280]` PASS。
- **未验证边界**：真实 Linux 宿主机容器守护进程 / OS UID 降权 / 真实 SSH 主机联调、物理设备与屏幕阅读器无障碍验收、外部生产 OTLP/Connector 部署、实模 Benchmark 评估与正式发包门禁仍开放。

### 3.73 FR-051 OCI 容器命名生命周期清理与三视口 `termination_unconfirmed` 回归（2026-12-07）

- **测试先行红灯**：在 `internal/commandcenter/os_isolation_test.go` 新增 `TestContainerExecutionNameSanitizationAndDeterminism` 并扩展 `TestContainerIsolationCommandAndExecutionHardening`（`--name`）与 `TestContainerExecutionTerminationRequiresNormalAttachedExit`（记录 `rm -f` 与宿主环境变量剥离），实现前 `go test` 按预期编译失败（`containerExecutionName`/`validContainerName` 未定义）。
- **实现后本地全量实测**：
  - Go 专项与静态检查：`gofumpt -w/-l` 零差异；定向 `go test ./internal/commandcenter -tags skipCi -run "^(TestOSIsolation|TestContainerExecutionName|TestContainerIsolation|TestContainerExecutionTermination)" -count=1 -v` **5/5 顶层测试（含全部子用例）PASS**（`11.241s`）；Windows `-race`（`CGO_ENABLED=1 CC=gcc`）同专项 PASS（`28.052s`，0 data race）；`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia` 退出 `0`。
  - Web 与本机 Edge 三视口：在 `C:\Users\15073\Desktop\项目\openagent\web` 运行 `npm.cmd run test:command-center` **156/156 PASS**（0 FAIL / 0 SKIP，`34.068s`）、`typecheck`、`lint` 全部退出 `0`；`CHROME_PATH="C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe"` 运行 `TestCommandCenterResponsivePanelsInBrowser` **390/768/1280 PASS**（含任务详情与 `IDE Workspace` 中 `termination_unconfirmed` 告警校验，`20.641s`，通过 `check-command-center-browser-evidence.mjs`）。
  - 全仓 Go：执行 `go test -json -vet=off ./... -tags skipCi -count=1 -p 1` 退出 `0`（**918 PASS / 0 FAIL / 31 pkg ok / 27 no-test / 1 环境 SKIP**：`util:TestGetVersionInfoReturnsDisplayVersionWhenGitIsAvailable`，`internal/commandcenter` `120.32s`、`routers` `11.259s`、`benchmark` `6.579s`、`sdk/adapter` `5.424s`、`sdk/conformance/runner` `2.565s`）。
- **未验证边界**：新提交尚未推送执行远程同 SHA 四流 CI（含 Linux `-race`、CI `Go-Linter` 与 Chromium 三视口）及原始 ZIP 归档字节核验；真实 Linux 宿主机容器守护进程 / OS UID / 真实 SSH 宿主机联调、真机与屏幕阅读器及外部生产部署门禁仍开放。

### 3.74 候选提交 94adc877 五流同 SHA 远程 CI、原始 ZIP 与真实 Linux Docker / OpenSSH 隔离回归（2026-12-07）

- **本地交叉编译与静态检查**：对 `internal/commandcenter/isolationtest` 执行 `gofumpt -w/-l` 零差异、`GOOS=linux GOARCH=amd64 go test -c` 与 `go vet ./internal/commandcenter/isolationtest` 通过；`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia` 与 `go test ./internal/commandcenter/isolationtest -tags skipCi/-count=1` 全部退出 `0`；`web/tests/command-center-browser-evidence.test.mjs` **34/34 PASS**。
- **远程五流同 SHA 实测（`94adc877af156cc674f0a2a66afd1e4b4ab27f67e157cce6612b9702248c8ea4`，attempt `1`）**：
  - 四条发布门禁工作流全绿：`Build` `47786372561`、`sdk-conformance` `47786372783`、`Command Center browser acceptance` `47786372641`、`dependency-audit` `47786372793`。
  - 真实 Linux 隔离工作流 `Command Center Linux isolation`（`47786372938`，`linux-isolation` `146517493473`）全绿（注：前序提交 `c47e06a2` 曾命中测试密钥路径未按 `org-a/default/ssh-cert-1.json` 建目录与 TCP 探测触发 OpenSSH `PerSourcePenalties` 的测试配置缺陷，已于 `94adc877` 修复并通过）。
- **原始 ZIP 字节与 JSONL 证据核验**：
  - `node web/scripts/check-command-center-release-metadata.mjs <manifest.json> --artifacts-dir <artifacts>` 退出 `0`：`openagent.release-metadata/v2`、`metadata_consistent: true`、`artifact_contents_verified: true`。
  - `go run ./tools/ccrelease-evidence <manifest.json> <artifacts>` 退出 `0`：`openagent.release-evidence/v1`、`metadata_consistent: true`、`artifact_contents_verified: true`、`runner_evidence_verified: true`、`input_authenticity_verified: false`。
  - `command-center-race-evidence.zip`（`16043604933`，`36912` bytes，`sha256:e2e506021ba23b80ed6de5066bc856c518e3a271e1ee82a4b78fa73175223092`）：Linux `-race` `internal/commandcenter` `required_passed: 28`、`passed: 486`、`skipped: ["TestLocalAdapterMemoryQuotaTerminatesRealProcess"]`。
  - `command-center-browser-evidence.zip`（`16043433872`，`1028` bytes，`sha256:3431391054d7fc14942bedb55e53f256d8295884ffd98895a63b66d063b25b65`）：`TestCommandCenterResponsivePanelsInBrowser` `[390, 768, 1280]` PASS（覆盖 `termination_unconfirmed` 渲染告警）。
  - `command-center-linux-isolation-evidence.zip`（`16045520028`，`599` bytes，`sha256:a22e3dc019dc51f741203f369c03d003a781cf1a16797cccf469c8626bb2414e`，`verified_from_file: true`）：`TestRealDockerContainerIsolationAndCancellation` PASS（`7.11s`）、`TestRealOpenSSHUserCertAndProcessGroupCancellation` PASS（`0.41s`）、包 PASS（`7.529s`，0 SKIP / 0 FAIL）。
- **未验证边界**：宿主机非容器 `IsolationOSUser` UID 降权、多主机生产 SSH 联调、真实 CLI 厂商人工重登录与版本锁定兼容性、真机与屏幕阅读器、外部生产 OTLP/Connector 部署、实模评估及正式发包门禁仍开放。

### 3.75 候选提交 6be6c3f5 临时 `runtime_home`、`setgroups(0)` 修复与五流同 SHA 完整 Linux 隔离回归（2026-12-07）

- **测试先行与本地实测**：新增 `TestPrepareIsolatedRuntimeHomeContainerAndCleanup` 先行红灯后实现 `prepareIsolatedRuntimeHomeOwnership`；基于 `d6679571` 真实内核实测捕获 `NoSetGroups: true` 未清除附加组（`GROUPS=1`）问题，修复为 `Groups: []uint32{}, NoSetGroups: false` 并新增 `TestApplyOSUserIsolationClearsSupplementaryGroups`。`gofumpt -w/-l` 零差异、`GOOS=linux GOARCH=amd64 go test -c`（`internal/commandcenter` 与 `isolationtest`）及 `go vet` 通过；Windows `-race`（`TestOSIsolation|TestPrepareIsolatedRuntimeHome|TestContainerExecutionName|TestContainerIsolation|TestContainerExecutionTermination|TestAdapterCredentialHomeIsolation`）PASS（`36.719s`，0 data race）；`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia` 与 `git diff --check` 退出 `0`。
- **远程五流同 SHA 实测（`6be6c3f533db5e192ffa1fa301ae09c0921577c3fa369a0bb1d897aa342b8be8`，attempt `1`）**：
  - `Build` `47790389753`、`sdk-conformance` `47790389815`、`Command Center browser acceptance` `47790389707`、`dependency-audit` `47790389848`、`Command Center Linux isolation` `47790389865`（`linux-isolation` `146530898456`）全部 `completed | success`。
- **原始 ZIP 字节与双 JSONL 证据核验**：
  - `node web/scripts/check-command-center-release-metadata.mjs <manifest.json> --artifacts-dir <artifacts>` 退出 `0`：`openagent.release-metadata/v2`、`metadata_consistent: true`、`artifact_contents_verified: true`。
  - `go run ./tools/ccrelease-evidence <manifest.json> <artifacts>` 退出 `0`：`openagent.release-evidence/v1`、`metadata_consistent: true`、`artifact_contents_verified: true`、`runner_evidence_verified: true`、`input_authenticity_verified: false`。
  - `command-center-race-evidence.zip`（`16046778063`，`37408` bytes，`sha256:e4b683fc2f27693f607964fc3ae35cf0ff68259af541d10c1fffa14e282f060c`）：Linux `-race` `internal/commandcenter` `required_passed: 28`、`passed: 487`、`skipped: ["TestLocalAdapterMemoryQuotaTerminatesRealProcess"]`。
  - `command-center-browser-evidence.zip`（`16046946244`，`1047` bytes，`sha256:d379e588b727b96dddc5ec9d0d4d69e5f9023e7d4badabd88937a06f7fe18a9a`）：`TestCommandCenterResponsivePanelsInBrowser` `[390, 768, 1280]` PASS。
  - `command-center-linux-isolation-evidence.zip`（`16045822898`，`1104` bytes，`sha256:b172a3fe040011a772dc5fc57400005a2282dc5e212ced3287ebbc9d8ff3a944`，`verified_from_file: true`）：`command-center-linux-isolation.jsonl` 通过 `TestRealDockerContainerIsolationAndCancellation`（`3.62s`）与 `TestRealOpenSSHUserCertAndProcessGroupCancellation`（`0.59s`，包 `4.22s`）；`command-center-linux-osuser-isolation.jsonl` 通过 `TestRealLinuxOSUserIsolationAndCancellation`（`0.29s`，包 `0.3s`），0 SKIP / 0 FAIL。
- **未验证边界**：多主机生产 SSH 联调、真实 CLI 厂商人工重登录与版本锁定兼容性、真机与屏幕阅读器、外部生产 OTLP/Connector 部署、实模评估及正式发包门禁仍开放。

### 3.76 候选提交 f4983869 OCI 容器二次 `CancelExecution` 终态重核验与五流同 SHA 回归（2026-12-07）

- **测试先行与本地实测**：新增 `TestContainerCancelExecutionReconfirmsTerminationAndUnblocksTask`（`daemon-down`、`still-present`、`spoof-ok` fail-closed 与 `removed` 解阻），实现前红灯 FAIL，实现 `confirmContainerTermination` 并接入 `CancelExecution` 后通过；`gofumpt -w/-l` 零差异、`GOOS=linux GOARCH=amd64 go test -c`（`internal/commandcenter` 与 `isolationtest`）及 `go vet` 通过；Windows `-race`（`TestOSIsolation|TestPrepareIsolatedRuntimeHome|TestContainerExecutionName|TestContainerIsolation|TestContainerExecutionTermination|TestContainerCancelExecutionReconfirms|TestRemoteCancellationAcknowledgment`）PASS（`36.713s`，0 data race）；`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia` 与 `git diff --check` 退出 `0`。
- **远程五流同 SHA 实测（`f4983869be95ad4bcf10ac17c8fe86d1003df1b67ea86ae775543327a044000f`，attempt `1`）**：
  - `Build` `47795025781`、`sdk-conformance` `47795025909`、`Command Center browser acceptance` `47795026109`、`dependency-audit` `47795025997`、`Command Center Linux isolation` `47795026094`（`linux-isolation` `146546503779`）全部 `completed | success`。
- **原始 ZIP 字节与双 JSONL 证据核验**：
  - `node web/scripts/check-command-center-release-metadata.mjs <manifest.json> --artifacts-dir <artifacts>` 退出 `0`：`openagent.release-metadata/v2`、`metadata_consistent: true`、`artifact_contents_verified: true`。
  - `go run ./tools/ccrelease-evidence <manifest.json> <artifacts>` 退出 `0`：`openagent.release-evidence/v1`、`metadata_consistent: true`、`artifact_contents_verified: true`、`runner_evidence_verified: true`、`input_authenticity_verified: false`。
  - `command-center-race-evidence.zip`（`16049825061`，`37352` bytes，`sha256:0c68bba4907b93bfdf31d505de9cd6e15abcc90f07797767c0786d09b47f6c8c`）：Linux `-race` `internal/commandcenter` `required_passed: 28`、`passed: 488`、`skipped: ["TestLocalAdapterMemoryQuotaTerminatesRealProcess"]`。
  - `command-center-browser-evidence.zip`（`16046699407`，`1025` bytes，`sha256:9d35ff9d44f0c48b9b03f3bacb4e7fa51850b0ed2573a5fbcb98612f9fa1648f`）：`TestCommandCenterResponsivePanelsInBrowser` `[390, 768, 1280]` PASS。
  - `command-center-linux-isolation-evidence.zip`（`16048493415`，`1107` bytes，`sha256:d7cb477b4615a0d6531285603e34564980f0c9540a8a012745d2c3289faf3d6f`，`verified_from_file: true`）：`command-center-linux-isolation.jsonl` 通过 `TestRealDockerContainerIsolationAndCancellation`（`3.07s`）与 `TestRealOpenSSHUserCertAndProcessGroupCancellation`（`0.67s`，包 `3.749s`）；`command-center-linux-osuser-isolation.jsonl` 通过 `TestRealLinuxOSUserIsolationAndCancellation`（`0.31s`，包 `0.318s`），0 SKIP / 0 FAIL。
- **未验证边界**：多主机生产 SSH 联调、真实 CLI 厂商人工重登录与版本锁定兼容性、真机与屏幕阅读器、外部生产 OTLP/Connector 部署、实模评估及正式发包门禁仍开放。

### 3.77 FR-051 SSH 进程组 `CancelExecution` 二次终态确认与 `SIGKILL` 升级回归（2026-12-10）

- **测试先行（红灯 → 绿灯）**：在 `internal/commandcenter/runtime_ssh_test.go` 新增 `TestSSHCancelExecutionReconfirmsTerminationAndUnblocksTask`，未实现确认前 `go test -v ./internal/commandcenter -run TestSSHCancelExecutionReconfirmsTerminationAndUnblocksTask -count=1` 按预期失败（`pid-missing: expected 1 confirm probes, got 0`）；实现 `confirmSSHTermination` 与 `CancelExecution` SSH 分支后，`go test -v ./internal/commandcenter -run "TestSSH|TestContainerCancelExecution" -count=1` 全部 11 个用例 + 6 个子用例 PASS（`8.582s`）。
- **格式、交叉编译与 Windows `-race`**：`C:\Users\15073\go\bin\gofumpt.exe -w/-l` 修改的 4 个 Go 文件零差异；`GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go test -c ./internal/commandcenter/isolationtest -o <scratch>\isolationtest.linux.test`（验证后立即删除临时二进制）及 `go vet ./internal/commandcenter/isolationtest` 退出 `0`（未在 Windows 宿主机实际运行 Linux 隔离用例）；Windows `-race`（`CGO_ENABLED=1 CC=gcc`，`TestSSH|TestContainerCancelExecution|TestRemoteCancellationAcknowledgment`）PASS（`27.752s`，0 data race）。
- **全仓构建与 CI 等价回归**：`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia` 均退出 `0`；全仓 `go test -json -vet=off ./... -tags skipCi -count=1 -p 1` 退出 `0`（**`921` PASS / `0` FAIL / `31` pkg ok / `28` no test files / `1` 环境 SKIP**：`util:TestGetVersionInfoReturnsDisplayVersionWhenGitIsAvailable`，`internal/commandcenter` `129.784s`、`routers` `11.059s`）。
- **未验证边界**：新提交尚未推送目标分支完成同 SHA 五流远程 CI 与真实 Linux `/usr/sbin/sshd` `spawn-trap-term` `SIGKILL` 升级实测；多主机生产 SSH、真实 CLI 厂商人工重登录、真机与屏幕阅读器、外部 OTLP/Connector、实模评估及发包门禁仍开放。

### 3.78 候选提交 0fd57c31 / v0.3 远程 CI、原始 ZIP 核验与 `dependency-audit` OSV 阻断（2026-12-12）

- **远程工作流运行（Commit `0fd57c31529800625aec973420f39f8b8fcfc94be38efe9384fa9b3d930cdbd0`，attempt `1`）**：
  - `main` 分支：`Build` `48946517526`、`sdk-conformance` `48946517472`、`Command Center browser acceptance` `48946517442`、`Command Center Linux isolation` `48946517482`（`linux-isolation` `150543514445`）均 `completed | success`；`dependency-audit` `48946517515`（`License matrix and vulnerability gate` `150543514772`）**`completed | failure`**。
  - 标签 `v0.3`：`Build` `48946517432`、`sdk-conformance` `48946517420`、`Command Center browser acceptance` `48946517485`（产物 `16604920945`、`1021` bytes、`sha256:417623f3b88ac2da4a00baccc6cd981bad3ccf22a762c4c76776acfc5cb3bbe0`）、`Command Center Linux isolation` `48946517507`（产物 `16605225886`、`1106` bytes、`sha256:9e798ed6dba6447a72166eabca62de0d3ac2cc60c91d28c90ff3046310b357a8`）均 `completed | success`（`Docker Release` 与 `GitHub Release` 按上游仓库守卫 `skipped`）。
- **下载原始 ZIP 字节与本地验证（均精确匹配 GitHub `digest`，SHA-256 一致）**：
  - `command-center-race-evidence.zip`（`16604832324`，`37257` bytes，`sha256:21d47d8781d705bc4464252286d13715d8914b17587a91825bdf3043e49eb87e`）：`go run ./tools/ccrace-evidence` 退出 `0`：`required_passed: 28`、`passed: 489`、`skipped: ["TestLocalAdapterMemoryQuotaTerminatesRealProcess"]`。
  - `command-center-browser-evidence.zip`（`16605156260`，`1036` bytes，`sha256:610241304198f435dd1ad61501644155f04dc50119b53a8f5dd37332fb618682`）：`node web/scripts/check-command-center-browser-evidence.mjs` 退出 `0`：`viewports: [390, 768, 1280]`、`TestCommandCenterResponsivePanelsInBrowser`。
  - `command-center-linux-isolation-evidence.zip`（`16605330973`，`1111` bytes，`sha256:c8cf7a7155ad7f98e13c926a1899e346bd2a202c64b88b6c516f291abcbc9cc1`）：`command-center-linux-isolation.jsonl` 通过 `TestRealDockerContainerIsolationAndCancellation`（`3.62s`）与 `TestRealOpenSSHUserCertAndProcessGroupCancellation`（`0.75s`，实测真实 `/usr/sbin/sshd` 下 `pidfile` 留存确认与忽略 `SIGTERM` 进程组 `SIGKILL` 升级解阻，包 `4.372s`）；`command-center-linux-osuser-isolation.jsonl` 通过 `TestRealLinuxOSUserIsolationAndCancellation`（`0.20s`，包 `0.205s`），0 SKIP / 0 FAIL。
- **`dependency-audit` 失败明细与未关闭边界**：`Enforce vulnerability allowlist` 读取 `govulncheck v1.10.0`（`go1.26.11`、`db_last_modified 2026-12-11T21:51:05Z`）检出 7 个未在 `docs/vulnerability-allowlist.json` 中的新增可达漏洞阻断项（`GO-2026-7037`、`GO-2026-7039`、`GO-2026-7049`、`GO-2026-7051`、`GO-2026-7052`，分别修复于 `stdlib v1.26.12` 与 `golang.org/x/net v0.64.0`）。在完成依赖/工具链升级并重跑五流全绿前，`f4983869` 保持为最近五流全绿同 SHA 基线；多主机生产 SSH、真实 CLI 厂商人工重登录、真机与屏幕阅读器、外部 OTLP/Connector、实模评估及发包门禁仍开放。

### 3.79 依赖安全升级、五流发布证据 `v3`/`v2` 升级与全量本机回归（2026-12-26）

- **依赖与安全门禁（`[upstream-touch]` 提交 `8c927a55`）**：`GOTOOLCHAIN=go1.26.12 go get golang.org/x/net@v0.65.0 github.com/gobwas/ws@v1.6.1 && go mod tidy`（保持 `go 1.26.0`、无 `toolchain` 行）；`go run ./tools/dependencyreport -check` 通过（`184 modules, 0 unknown`）；`govulncheck@v1.10.0 -json ./...`（`go1.26.12`、`db_last_modified 2026-12-16T21:59:06Z`）+ `tools/vulnreport` 输出 `unique OSVs: 3 (reachable 3, imported-only 0, module-only 0)`、`finding records: 394`、`gate: PASS`；模块级 `-scan module` 仅含上述 3 项已 allowlist 的 `github.com/beego/beego v1.12.14`。
- **五流发布证据与契约测试**：`node --test web/tests/command-center-browser-evidence.test.mjs` **39/39 PASS**（含 `check-command-center-linux-isolation-evidence.mjs`、双流投影、`setup-go` `check-latest: true`、`command-center-linux-isolation.yml` 无路径过滤与 pinned checkout、`v3` 五流三制品校验）；`go test -v ./tools/ccrelease-evidence -count=1 -timeout 4m` 全部 PASS（`12.376s`，含 `TestReleaseEvidenceCLIReusesActualMetadataRaceAndBrowserParsers` 五场景 `10.41s`）。
- **Go 全仓构建、静态检查、互操作与浏览器渲染**：`gofumpt -l ./internal/commandcenter ./tools` 零差异；`go build ./...`、`go vet ./...`、`go vet -unsafeptr ./tool/windows_uia`、Linux `go vet ./internal/commandcenter/isolationtest`、`skillregistry -check`（54 技能）、`teamtemplate`（3 模板）退出 `0`；`routers`（`10.661s`）、`dependencyreport`（`3.112s`）、`vulnreport`（`3.594s`）、`tool`（`2.641s`）、`chain`（`2.899s`）、`model`（`6.450s`）全 PASS；全仓 `go test -json -vet=off ./... -tags skipCi -count=1 -p 1 -timeout 20m` 退出 `0`（**930 PASS / 0 FAIL / 31 pkg ok / 28 no-test / 1 SKIP**：`util:TestGetVersionInfoReturnsDisplayVersionWhenGitIsAvailable`）；`TestOutOfProcessRemoteConnectorInterop`（`5.34s`）与 `TestOutOfProcessOTLPCollectorInterop`（`9.38s`）PASS；本机 Edge `TestCommandCenterResponsivePanelsInBrowser` PASS（`21.01s`：`390px` `2.01s`、`768px` `1.27s`、`1280px` `1.28s`）。
- **Web、客户端骨架与多语言 SDK**：`web/` `typecheck`、`lint`、`npm run test:command-center`（**161/161 PASS / 0 FAIL / 0 SKIP**，`129.6s`）、生产 Vite 构建（`26.51s`）全通过；`clients/desktop`（`2/2`）、`clients/mobile`（`2/2`）；TS SDK（`25/25`、`typecheck`、离线 tarball `1/1`）；Python SDK（`38/38` OK，Python 3.12 离线 wheel `76.508s`）；Go `sdk/adapter`（`8.439s`）、`sdk/conformance/runner`（`2.648s`）与 `go run ./sdk/conformance/runner`（`typescript_steps: 8`、`python_steps: 8`、`idempotent: true`）全通过。

### 3.80 候选提交 `3a605210` 远程五流全绿与 `v3`/`v2` 三归档核验（2026-12-26）

- **远程工作流运行（`3a6052109baeb8c3a103d2c8cb94ad033a4f7563bb9820b566d95c4ee3f36b3c`，`main`，attempt `1`）**：`Build` `51891042818`、`sdk-conformance` `51891042789`、`Command Center browser acceptance` `51891042783`、`dependency-audit` `51891042773`、`Command Center Linux isolation` `51891042821` 全部 `completed | success`。
- **原字节与双解析器核验**：`check-command-center-release-metadata.mjs --artifacts-dir`（`openagent.release-metadata/v3`）与 `go run ./tools/ccrelease-evidence`（`openagent.release-evidence/v2`）均退出 `0`（`metadata_consistent: true`、`artifact_contents_verified: true`、`runner_evidence_verified: true`、`input_authenticity_verified: false`）：
  - `command-center-race-evidence.zip`（`17890845060`，`37655` bytes，`sha256:3e7ed7fe9f6b5b8f40d9cb01ea92a63255bd1d6e20fb702130013916cb76ecf4`）：`required_passed: 28`、`passed: 489`、`skipped: ["TestLocalAdapterMemoryQuotaTerminatesRealProcess"]`。
  - `command-center-browser-evidence.zip`（`17888599513`，`1030` bytes，`sha256:7a6f19d63358dd78e4719ec7c72f1afcf42c1f0bc5d0bfd4b0ecef1887299885`）：`viewports: [390, 768, 1280]`。
  - `command-center-linux-isolation-evidence.zip`（`17889935872`，`1112` bytes，`sha256:52fdf97b694ab9e29da36561fa0005c002c2fe861c4383707ca8e87a486c1142`）：`TestRealDockerContainerIsolationAndCancellation`、`TestRealOpenSSHUserCertAndProcessGroupCancellation`、`TestRealLinuxOSUserIsolationAndCancellation` 全通过，0 SKIP / 0 FAIL。

### 3.81 schema v37 终止确认加固与代码审查问题修复回归（2026-12-26）

- **新增回归测试（`internal/commandcenter/execution_recovery_test.go`）**：`TestContainerPreStartLifetimeLockBlocksPrematureConfirmation`、`TestLocalNonContainerOrphanHealsAcrossLifecycleEntrypoints`、`TestUnconfirmedExecutionBlocksHandoffReassignAndRuntimeSwitch`、`TestMigrationV35ToV37KeepsContainerFailuresUnconfirmed`、`TestResolveSQLiteLifetimeDirAndExecutionCancelCLI`。
- **实际运行并通过**：
  - `gofmt -l` / `gofumpt -l` 零差异；`go vet ./internal/commandcenter/... ./controllers ./routers ./cmd/... ./sdk/adapter/...` 通过。
  - `go test -tags skipCi ./internal/commandcenter` 全部分组通过（`^Test[A-C]` `54.085s`、`^Test[D-F]` `19.794s`、`^Test[G-L]` `31.248s`、`^Test[M-R]` `68.812s`、`^Test[S-Z]` `39.570s`）。
  - `go test -tags skipCi ./internal/commandcenter/gitdiagnostics ./routers ./cmd/cc-local-workbench ./sdk/adapter/...` 通过。
  - `web`（显式小写盘符 `c:\Users\15073\Desktop\项目\openagent\web`）：`node --test tests/command-center.test.mjs tests/command-center-app.test.mjs tests/command-center-a11y.test.mjs` **122/122 PASS**；`sdk/typescript` **25/25 PASS**；`sdk/python` **38/38 OK**。
- **未在本次本地运行**：Linux 专属 `isolationtest`（Docker / `IsolationOSUser` / `sshd`）、Chromium 真机三视口 `browsertest`、MySQL 集成用例、`-race` 全量竞态套件与联网 `govulncheck` 扫描。

### 3.82 共享客户端回环一致性与零依赖原生桌面端回归（2026-12-26）

- Stage 1（提交 `2643da48`）：`clients/shared` `6/6`、`clients/desktop` `3/3`、`clients/mobile` `3/3` 与全部 `tsc --noEmit` 通过；`go test -v ./clients/conformance -tags skipCi` 与 live loopback（6 场景，`secret_leaks=0`）通过。
- Stage 2（`ADR-0037`）：
  - **Node / TypeScript 与证据契约测试**：`clients/shared` **6/6 PASS**（`729ms`）、`clients/desktop` **6/6 PASS**（`1009ms`）、`clients/mobile` **3/3 PASS**（`438ms`）、`sdk/typescript` **25/25 PASS**（`236ms`），4 个包的 `tsc --noEmit` 全部退出 `0`；`web/tests/command-center-browser-evidence.test.mjs` **39/39 PASS**（`2399ms`）。
  - **Go 静态检查、端到端与回环一致性**：`go test -v -vet=... ./cmd/cc-desktop ./clients/conformance -tags skipCi` 全通过（`cmd/cc-desktop` `3.712s`，`clients/conformance` `0.601s`）；默认层 `cmd/cc-desktop` **4/4 PASS**（`3.829s`，含 `TestDesktopCompanionEndToEndAgainstCommandCenterLoopback` `2.40s`），`clients/conformance` `TestSurfaceClientsLiveLoopback` **7/7 场景 PASS / `secret_leaks=0`**（`3.11s`，包耗时 `4.482s`）；`tools/ccrelease-evidence` 全通过（`8.199s`，5 项集成子用例 `6.21s`）。
  - **三平台交叉编译与零新增依赖**：`GOOS=linux GOARCH=amd64`、`GOOS=darwin GOARCH=arm64`、`GOOS=windows GOARCH=amd64` 编译 `./cmd/cc-desktop` 全部退出 `0`；`git diff -- go.mod go.sum docs/dependency-license-matrix.md docs/dependency-license-matrix.json` 为空。
  - **未在本次本地运行**：远程五流 CI（尚未推送）、OS 代码签名/公证、真机托盘/屏幕阅读器无障碍验收、原生 macOS Keychain / Linux Secret Service 适配。

### 3.83 P0-1 在途执行提交/审批栅栏回归（2026-12-26）

- **新增回归测试（`internal/commandcenter/execution_recovery_test.go`）**：
  - `TestSubmitResultBlockedWhileExecutionRunning`：真实本地子进程 `sleep 2000` 在途（`state='running'`）时，`SubmitResult`（Store 层）与 `POST /v1/projects/demo/tasks/{task}/result`（HTTP 层，断言 `409` 且响应含 `"execution_busy"`）均被拒绝；断言任务 `running`、版本/数据库 `lease_id` 不变、预算未结算、无成果/下游变化、进程未被取消；进程自然结束后同一幂等键 `SubmitResult` 与 `Review(approve=true)` 成功，下游 `Blocked → Ready`。
  - `TestReviewAndRequestRevisionFenceUnconfirmedExecutions`：① 复刻存量 `awaiting_review` + 进程仍 `running` 状态，`Review(approve=true/false)` 均 `ErrBusy` 且不写 `cc_review_record`、不放行下游，进程自然退出后 `Review` 成功放行下游；② 对 `state='cancelled'` 但 `termination_confirmed=0` 的记录，`SubmitResult`、`Review`、`RequestRevision` 依次被 `ErrBusy` 拦截，确认终止（`termination_confirmed=1`）后分别恢复成功。
  - `TestSubmitResultReconcilesExitedLocalExecutionUnderLifetimeLock`：已标记 `cancelled` 但 OS 生命周期锁仍被占用时 `SubmitResult` 返回 `ErrBusy`；锁释放后 `SubmitResult` 自愈确认终止并成功进入 `awaiting_review`。
- **测试先行与修复前后对照**：未改 `store.go`/`deliverables.go` 前运行上述 3 项，全部 FAIL（`SubmitResult`/`Review` 返回 `<nil>` 而非 `ErrBusy`）；修改后运行全部 PASS（包耗时 `11.452s`）。
- **实际运行并通过（Windows，Go 1.26.12，`CGO_ENABLED=0`）**：
  - `gofmt` / `gofumpt -l` 对本次改动的 4 个 Go 文件零输出；`go vet -tags skipCi ./internal/commandcenter/...` 退出 `0`。
  - `go test ./internal/commandcenter -tags skipCi -count=1` 按既有五组拆分全部通过：`^Test[A-C]`（`71.514s`）、`^Test[D-F]`（`21.654s`）、`^Test[G-L]`（`32.172s`）、`^Test[M-R]`（`77.990s`）、`^Test[S-Z]`（`41.404s`）。
  - `go test -tags skipCi -count=1 ./internal/commandcenter/gitdiagnostics ./routers ./cmd/cc-local-workbench ./sdk/adapter/... ./cmd/cc-desktop ./clients/conformance` 全部 `ok`（`8.203s`、`10.043s`、`1.507s`、`13.222s`、`5.543s`、`3.611s`）；`./controllers` 显示 `[no test files]`（不作为测试通过证据），`./sdk/adapter/cmd/cc-connector` 同样无测试文件。
- **未在本次本地运行**：`-race` 全量竞态套件、Linux 专属 `isolationtest`（Docker / `IsolationOSUser` / `sshd`）、Chromium `browsertest`、MySQL 集成用例、联网 `govulncheck`、前端/TS/Python SDK 测试（本次未改前端或 SDK 代码）及远程 CI（改动未提交未推送）。

### 3.84 P0-2 CancelExecution 幂等回执与冲突回归（2026-12-26）

- **新增回归测试（追加于既有 `internal/commandcenter/execution_recovery_test.go`，未新建 `.go` 文件）**：
  - `TestCancelExecutionIdempotencyConflictAcrossTargets`：用两个本地适配器让任务 A、B 的执行进程同时处于 `running`；以 `operator` 和键 `same-cancel-key` 取消 A 成功，再以同一 `operator` 与同一键取消 B，期望 `ErrConflict`；断言 B 在数据库中仍 `running`、B 的真实子进程未退出、任务 B 无 `task.execution_cancel_requested` 事件、`cc_command` 仅 1 行；再换另一个 `RoleOperator` 人类以相同键字符串 `"same-cancel-key"` 取消 B 成功，证明按 `(tenant_id, actor_id, actor_kind, idempotency_key)` 隔离。
  - `TestCancelExecutionReceiptReplayAndAuthorization`：Mock 用真实 `LeaseID` 取消真实进程并等到执行循环结束，断言 `cc_command` 恰好 1 行且其 `response` 反序列化结果与 `CancelExecution` 返回值 `reflect.DeepEqual`（证明回写为等待/确认后的最终快照）且 `TerminationUnconfirmed == false`；把数据库任务租约过期时间改为已过期后用同键同参回放，断言返回与首次完全一致、耗时 `<2s`、事件数与回执数不变；另一 `RoleOperator` 人类取消后经 `SetWorkspaceRole` 降为 `RoleViewer`，同键回放返回 `ErrDenied`；第三个 actor 使用同字符串键互不干扰。
  - `TestCancelExecutionReplaySkipsSSHProbe`：基于进程内 SSH 测试服务构造两条 `termination_confirmed=0` 的 SSH 执行记录，用 `parseSSHConfirmProbeArgs` 统计远端确认探测次数；键 `ssh-idem-key-1` 首次在远端仍存活时产生 3 次探测且 `TerminationUnconfirmed=true`，远端可确认后同键回放返回与首次完全一致、`probes` 仍为 3、SSH 命令总数不增；换新键 `ssh-idem-key-2` 才增加探测（变为 4）并确认终止、任务恢复 idle；再回放旧键仍返回旧回执且不再探测；用 `ssh-idem-key-2` 指向另一条执行返回 `ErrConflict` 且不产生探测。
  - `TestCancelExecutionHTTPAndCLIIdempotency`：① `NewHTTPHandler` 路由 `POST .../executions/{exec}/cancel`：首次 200，同 `Idempotency-Key` 换执行返回 `409` 且响应体含 `"conflict"`、执行 B 仍 `running`，原参数回放返回 200 且 JSON 对应执行 A；② `RunCLI` 直连磁盘 SQLite 执行 `execution-cancel`：首次退出码 `0`，同 `--key` 换目标退出码 `1` 且 stderr 含 `"version or state conflict"`、执行 B 仍 `running`，同参数重跑退出码 `0` 且 `cc_command` 仅 1 行。
- **测试先行与修复前后对照**：实现 `CancelExecution` 修复前，上述 4 项全部 FAIL（同键第二次取消返回 `<nil>` 而非 `ErrConflict`、SSH 回放产生额外探测导致结果不等、HTTP 返回 200 且取消了执行 B、CLI 退出码为 0 且取消了执行 B）；实现后 4 项全部 PASS。
- **实际运行并通过（Windows，Go 1.26.12，`CGO_ENABLED=0`，`-tags skipCi`）**：
  - `gofmt` / `gofumpt -l` 对本次改动的 `runtime_store.go` 与 `execution_recovery_test.go` 零输出；`go vet -tags skipCi ./internal/commandcenter/...` 退出 `0`。
  - 4 项新测试定向 `-count=1 -run '^(TestCancelExecutionIdempotencyConflictAcrossTargets|TestCancelExecutionReceiptReplayAndAuthorization|TestCancelExecutionReplaySkipsSSHProbe|TestCancelExecutionHTTPAndCLIIdempotency)$' -v`：全部 PASS，单测分别为 `5.40s`、`0.76s`、`0.78s`、`1.18s`（含 2 个子测试），包总耗时 `9.563s`。
  - 既有取消/执行相关回归子集（`TestProjectCancelStopsRunningExecution`、`TestTaskCancelStopsRunningExecution`、`TestCancellationAckStopsRunningExecution`、`TestDisableAgentStopsRunningExecution`、`TestDisableAdapterStopsRunningExecution`、`TestLocalExecutionTimeout`、`TestLocalExecutionSingleActiveThenCancel`、`TestHumanCanCancelExecutionAndReadHistory`、`TestSSHCancelExecutionReconfirmsTerminationAndUnblocksTask`）全部 PASS，包耗时 `9.965s`。
  - `go test ./internal/commandcenter -tags skipCi -count=1` 按五组拆分全过：`^Test[A-C]`（`84.250s`）、`^Test[D-F]`（`21.754s`）、`^Test[G-L]`（`31.309s`）、`^Test[M-R]`（`78.753s`）、`^Test[S-Z]`（`42.212s`）。
  - 周边子包 `go test -tags skipCi -count=1`：`internal/commandcenter/gitdiagnostics`（`0.902s`）以及仓库级 `clients/conformance`（`0.951s`）、`cmd/cc-desktop`（`19.600s`）、`cmd/cc-local-workbench`（`0.471s`）、`routers`（`11.984s`）、`sdk/adapter`（`11.397s`）、`sdk/conformance/runner`（`2.284s`）全部 `ok`；`internal/commandcenter/browsertest`、`internal/commandcenter/isolationtest`、`sdk/adapter/cmd/cc-connector` 在本机标签下显示 `[no test files]`（按 `AGENTS.md` §6 不作为测试通过证据）。
- **未在本次本地运行**：`-race` 全量竞态套件、Linux 专属 `isolationtest`（`//go:build linux && !skipCi`，需 Docker 与 `sshd`）、Chromium `browsertest`、MySQL 集成用例、联网 `govulncheck`、前端/TS/Python SDK 测试（本次未改前端或 SDK 代码）及远程 CI（改动未提交未推送）。

### 3.85 P0-3 桌面三栏工作台跨项目上下文隔离与异步响应栅栏回归（2026-12-26）

- **新增测试文件与测试清单**：
  - 新建 `cmd/cc-desktop/desktop.test.mjs`（带 Apache-2.0 SPDX 头，零 npm 依赖，Node `v22.23.2` 内置 `node:test` + `node:vm` + 解析真实 `desktop.html` 的自研模拟 DOM + 可控 `deferred` 延迟 `fetch`；只通过 DOM 文本、按钮 `disabled` 与网络请求记录观察外部行为，不直接读取内部 `state`）：
    1. `P0-3 reproduction: switching Alpha -> Beta immediately clears Alpha task, locks governance and sends no cancel for stale work v3`（Alpha `work` v3 → 切 Beta，`/api/stream/select` 与 Beta bootstrap 均挂起 → 立即点击 Cancel 断言 0 次 `/api/triage` 且按钮全 `disabled`、DOM 无 Alpha `work` v3 → 解开 stream 后再点仍 0 请求 → 解开 Beta 加载（Beta 恰有同名任务 `work` v7）→ 按钮恢复可用且发出的 Cancel 请求严格为 `project_id:"beta", task_id:"work", body.version:7`）。
    2. `out-of-order ADE bootstrap responses (older project request or superseded refresh) are ignored`（Alpha 慢刷新请求晚于 Beta 加载完成后返回，不得覆盖 Beta；同一上下文内两次手动刷新的响应乱序返回时只接受最新一次）。
    3. `switching tasks within one project locks governance so Approve never mixes new task id with old task deliverables`（同项目 `t-one` v3 / `hash-art-one` 切到 `t-two` v5 / `hash-art-two` 加载期间锁死全部治理按钮；加载完成后 Approve 仅携带 `t-two`、`version:5`、`artifact_version:2`、`hash-art-two`）。
    4. `attention pointer jump and command palette task jump share the same project/task context fence`（跨项目提醒“定位”跳 Beta 与命令面板跳 `t-b` 均立即锁定治理、切流并清空旧上下文；加载完成后目标与哈希均对应目标任务）。
    5. `mismatched project payload or failed project load never unlocks governed buttons; open-workbench never mixes projects`（请求 Beta 却返回 `project_id:"alpha"` 时不渲染 Alpha 任务且按钮保持锁定；`#open-wb-btn` 的 `target` 不拼出跨项目任务路径；Beta bootstrap 返回 503 时保持 fail-closed）。
    6. `governed action in-flight lock prevents duplicate clicks and late Alpha completion cannot clobber Beta`（连击两次 Cancel 只发 1 个 `/api/triage`；Alpha 操作未完成时切到 Beta 并加载完 Beta，Beta 按钮可独立使用；Alpha triage 迟到完成后不覆盖 Beta 上下文）。
  - 在 `cmd/cc-desktop/main_test.go` 追加两个 Go 测试（未新建 `.go` 文件，复用 `main_test.go` import 并新增标准库 `regexp`、`strconv`）：
    - `TestDesktopJSContextIsolationAndRaceRegression`：通过 `exec.CommandContext`（60s 超时）运行 `node --test --test-reporter=tap <abs path>/desktop.test.mjs`，非零退出即失败，并断言 TAP 汇总满足 `pass >= 6` 且 `fail == 0`、`skipped == 0`（防止 `AGENTS.md` §6 禁止的 0 测试或全跳过假通过）；仅当 `exec.LookPath("node")` 找不到时 `t.Skipf`。
    - `TestADEBootstrapBindsResolvedTaskToFactsAndDeliverables`：在真实 SQLite Store 中创建项目 `boot-proj` 与按 ID 排序的 `boot-task-a`、`boot-task-b` 两个任务并分别 `Claim→Start→SubmitResult→AttachArtifactContent` 生成不同 SHA-256 的产物；配置 owner Bearer profile 后请求 `/api/ade/bootstrap?project=boot-proj`（不带 `task`），断言返回 `task_id=="boot-task-a"` 且 `ide_workspace.task_id`、`scoped_artifacts`（全部 `task_id` 与哈希）及 `deliverables.artifacts` 的哈希只对应 `boot-task-a`；再请求 `&task=boot-task-b` 断言只返回 `boot-task-b` 的产物与哈希。
- **测试先行与修复前后对照**：
  - 未修改 `desktop.js`/`main.go` 前，先运行 `node --test`：6 个测试 **6 FAIL / 0 PASS**。其中第 1 个测试精确捕获两次请求 `[{"action":"cancel-request","project_id":"beta","task_id":"work","idempotency_key":"...","body":{"version":3}}, ...]`（一次为点击按钮触发，一次为绕过 disabled 的程序化 `fireEvent` 触发），与报告中的 `{action:"cancel-request", project_id:"beta", task_id:"work", body:{version:3}}` 参数完全一致；第 2 个捕获迟到的 Alpha 响应覆盖出 `Stale Alpha Work`；第 6 个连击产生 2 个 `/api/triage` 请求。
  - 同期运行 `go test ./cmd/cc-desktop -tags skipCi -count=1 -v -run '^(TestDesktopJSContextIsolationAndRaceRegression|TestADEBootstrapBindsResolvedTaskToFactsAndDeliverables)$'` 两项均 FAIL（包装测试内 6/6 FAIL，`failCount=6`；bootstrap 测试报 `default task must resolve to "boot-task-a", got project="boot-proj" task=""`）。
  - 实现 `desktop.js` 与 `main.go` 修复后，上述全部转为 PASS。
- **实际运行并通过（Windows，Go 1.26.12，Node `v22.23.2`）**：
  - 静态检查：`go vet ./cmd/cc-desktop` 退出码 `0`；`gofumpt -l cmd/cc-desktop/main.go cmd/cc-desktop/main_test.go` 零输出；`node --check cmd/cc-desktop/desktop.js` 与 `node --check cmd/cc-desktop/desktop.test.mjs` 退出码均为 `0`。
  - 直接 JS 测试：`node --test cmd/cc-desktop/desktop.test.mjs` → `# tests 6`、`# pass 6`、`# fail 0`、`# skipped 0`（`duration_ms` 约 `297`）。
  - CI 等价（不带 `skipCi`，与 `.github/workflows/sdk-conformance.yml` 步骤一致）：
    - `go test ./cmd/cc-desktop -count=1 -v -timeout 2m`：7 个 Go 测试全部 PASS（含 `TestDesktopJSContextIsolationAndRaceRegression (0.44s)`、`TestADEBootstrapBindsResolvedTaskToFactsAndDeliverables (0.38s)`，以及原有 5 个测试全 PASS 未回归），包总耗时 `8.751s`。
    - `go test ./clients/conformance ./cmd/cc-desktop -count=1 -timeout 2m`：`clients/conformance` ok `5.161s`、`cmd/cc-desktop` ok `8.806s`（非零测试、无跳过）。
  - `-tags skipCi` 等价（与 `.github/workflows/build.yml` 标签一致）：`go test ./clients/conformance ./cmd/cc-desktop -tags skipCi -count=1 -timeout 2m` → `clients/conformance` ok `0.933s`、`cmd/cc-desktop` ok `8.483s`。
  - 跨平台交叉编译（`CGO_ENABLED=0`）：`GOOS=linux GOARCH=amd64 go build` 与 `GOOS=darwin GOARCH=arm64 go build ./cmd/cc-desktop` 均成功（临时二进制已清理）。
  - Web 前端回归：`node --test web/tests/command-center-browser-evidence.test.mjs web/tests/command-center.test.mjs web/tests/command-center-app.test.mjs web/tests/command-center-a11y.test.mjs` → **161 PASS / 0 fail / 0 skipped**（`duration_ms` 约 `45058.5`）。其中包含校验 `sdk-conformance.yml` 精确命令文本的测试，确认本次未修改 `.github/workflows/`（`git diff --stat -- .github/workflows/` 为空）且未破坏 workflow 契约断言。
- **未在本次运行 / 说明**：
  - P0-3 只修改 `cmd/cc-desktop/`（`desktop.js`、`main.go` 的 `handleADEBootstrap` 默认任务解析、测试与文档），未改动 `internal/commandcenter` 代码（P0-1/P0-2 在该根包的五组 `-tags skipCi` 全量回归已于 §3.84 通过），故本轮未重复运行根包五组全量、`-race` 竞态套件、Linux `isolationtest` 与 Chromium `browsertest`。
  - `TestDesktopJSContextIsolationAndRaceRegression` 在未安装 Node 的机器上会按设计 `t.Skipf`；本机与 GitHub Actions CI（`setup-node@v4` Node 22）均具备 Node，本地执行为实际运行而非跳过。
  - 未在真实 Edge/Chrome `--app=` 窗口中做人工点击切换项目的 GUI 端到端操作（本次用解析真实 HTML 的 DOM 与真实 Go Store/HTTP 回环覆盖）；改动未 commit、未 push，远程 CI 未触发。

### 3.86 P0-4 v35→历史 v36→v38 与已盖章 v37 容器终止标志迁移修复回归（2026-12-26）

- **改动范围**：`internal/commandcenter/schema.go`（`currentSchemaVersion` 37→38）、`internal/commandcenter/execution_termination.go`（新增 `migrateExecutionTerminationV38`）、`internal/commandcenter/store.go`（迁移链新增 `version < 38` 分支）；测试在 `internal/commandcenter/execution_recovery_test.go`（带 `"database/sql"` import、内嵌历史函数与 fixture）。未新增第三方依赖，未改 `AGENTS.md` §2 不变量，未 commit/push。同步文档：`AGENTS.md`、`internal/commandcenter/README.md`、`08-Implementation-Status.md` §3.95、本节。
- **测试先行与历史函数真实性核对**：
  - 新增测试：`TestMigrationV35ViaHistoricalV36ConvergesWithDirectUpgrade`、`TestMigrationV38RepairsDatabaseAlreadyStampedV37`。13 行夹具在“历史 v36 后预期 `legacyV36` → 修复后 `want`”下的期望为：
    - `local-failed`（本地 failed exit 1）：`1 → 1`
    - `local-timeout`（本地 timed_out exit -1）：`1 → 1`
    - `local-cancel-no-receipt`（本地 cancelled 无回执）：`0 → 0`
    - `ctr-failed-125`（容器 failed exit 125）：`1 → 0`
    - `ctr-failed-1`（容器 failed exit 1）：`1 → 0`
    - `ctr-failed-minus1`（容器 failed exit -1）：`1 → 0`
    - `ctr-timeout`（容器 timed_out exit -1）：`1 → 0`
    - `ctr-cancel-receipt`（容器 cancelled 有 `cc_command` cancelled 回执）：`1 → 0`
    - `ctr-cancel-no-receipt`（容器 cancelled 无回执）：`0 → 0`
    - `ctr-succeeded`（容器 succeeded exit 0）：`1 → 1`
    - `ctr-running`（容器 running）：`0 → 0`
    - `ssh-failed-exit7`（SSH failed exit 7）：v36 后 `0`，v37 回填后 `1 → 1`
    - `ssh-transport-loss`（SSH failed exit -1）：`0 → 0`
    即经历史 v36 路径下，修复前恰有 **5 个**非 running/非 succeeded 的容器行被历史 v36 误标为 `1`（`ctr-failed-125`、`ctr-failed-1`、`ctr-failed-minus1`、`ctr-timeout`、`ctr-cancel-receipt`），修复后全部收敛为 `0`。
  - 内嵌副本 `legacyV36MigrateExecutionTermination3a605210` 已用 PowerShell 正则抽取与 `git show 3a605210:internal/commandcenter/execution_termination.go` 的 `migrateExecutionTermination` 全文做 `-ceq` 比较，结果 `verbatim body match: True`。
  - 修复前实跑命令：
    `go test ./internal/commandcenter -tags skipCi -count=1 -v -run '^(TestMigrationV35ViaHistoricalV36ConvergesWithDirectUpgrade|TestMigrationV38RepairsDatabaseAlreadyStampedV37)$' -timeout 2m`
    结果：exit 1，包耗时 `7.745s`。两个测试的 fixture 中间态自检（历史 v36 后 `user_version=36` 且 13 行等于 `legacyV36`；已发布 v37 后 `user_version=37` 且 `ctr-failed-125` 仍为 `1`）均通过；随后断言失败：
    - `TestMigrationV35ViaHistoricalV36ConvergesWithDirectUpgrade` 的 Path A（`v35` 直接升级到工作区 `v37`）13 行标志断言全部通过；Path B（`v35` → 历史 `3a605210` v36 → 工作区 `v37`）在上述 5 个容器行（`ctr-failed-125`、`ctr-failed-1`、`ctr-failed-minus1`、`ctr-timeout`、`ctr-cancel-receipt`）均报 `termination_confirmed=1, want 0` 且 `expected ErrBusy fence, got <nil>`（直接证明错误标志导致 `requireTaskExecutionIdle` 栅栏误放行），并伴随与 direct 路径分歧及 `user_version=37 currentSchemaVersion=37, want 38`。
    - `TestMigrationV38RepairsDatabaseAlreadyStampedV37`（`v35` → 历史 v36 → 已发布 v37 `61676e17`–`968a2be8` 原 SQL，`user_version=37`）同样在 `Open` 后保留上述 5 行 `1`、栅栏返回 `<nil>` 而非 `ErrBusy`，并报 `user_version=37, want 38`。
- **修复后实跑结果（Windows，Go 1.26.12，全部 `-count=1`）**：
  - 定向迁移测试（`-tags skipCi`，`-run 'Migration|TerminationMigration'`）：28 个顶层测试全部 PASS（含新增两项 `0.79s`/`0.70s`、`TestMigrationV35ToV37KeepsContainerFailuresUnconfirmed` `3.18s`、`TestMigrationV37RepairsLegacySSHPositiveExitRows` `0.95s`、`TestExecutionTerminationMigrationKeepsUnsettledLegacyCancellationBlocked` `0.51s` 及各 v13–v35 迁移测试），`ok ... 18.140s`，无 `TempDir` 文件占用清理警告。
  - 不带 `skipCi` 默认标签跑新增两测试：均 PASS（`4.02s`/`0.76s`，`ok ... 6.095s`），无 skip。
  - 根包 `internal/commandcenter` 按 `AGENTS.md` §6 的 `-tags skipCi` 全量以 5 个测试名前缀分组运行（与 §3.84 相同方式，单进程包内无跳过；各组 exit 0）：
    - `^Test[A-C]`：`ok ... 76.249s`（墙钟 `80.096s`）
    - `^Test[D-F]`：`ok ... 19.643s`（墙钟 `23.412s`）
    - `^Test[G-L]`：`ok ... 28.184s`（墙钟 `31.81s`）
    - `^Test[M-R]`：`ok ... 81.647s`（墙钟 `85.569s`）
    - `^Test[S-Z]`：`ok ... 41.020s`（墙钟 `45.591s`）
  - 静态检查：`go vet -tags skipCi ./internal/commandcenter/...` exit 0；默认标签 `go vet ./internal/commandcenter/...` exit 0；`GOOS=linux GOARCH=amd64 go vet -tags skipCi ./internal/commandcenter/...` exit 0；`gofumpt -l` 检查 4 个改动 Go 文件输出为空（exit 0）。
  - 周边包回归（`-tags skipCi` 与默认标签各跑一遍，全部 `ok` 且 exit 0）：
    - `-tags skipCi`：`clients/conformance`（`1.514s`）、`routers`（`12.196s`）、`cmd/cc-local-workbench`（`0.407s`）、`cmd/cc-desktop`（`17.477s`）、`sdk/adapter`（`12.312s`）、`sdk/conformance/runner`（`1.187s`）以及 `internal/commandcenter/gitdiagnostics`（`0.707s`）；`browsertest` 与 `isolationtest` 在 `-tags skipCi` 下为 `[no test files]`（按 §6 不计为测试通过证据）。
    - 默认标签：`clients/conformance`（`5.433s`）、`routers`（`12.261s`）、`cmd/cc-local-workbench`（`1.544s`）、`cmd/cc-desktop`（`17.931s`）、`sdk/adapter`（`12.989s`）、`sdk/conformance/runner`（`2.535s`），子包 `browsertest`（`46.618s` 实跑通过）与 `gitdiagnostics`（`5.423s`）；`isolationtest` 为 `[no test files]`（Windows 无测试文件），不计为通过。
    - 注：一次探索性调用把不存在的路径 `./internal/commandcenter/testapi` 加入列表导致 `directory not found` 的 `setup failed`（与代码无关）；随后改用 `go list ./internal/commandcenter/...` 枚举真实子包重跑，上述结果均无 `setup failed`。
- **未验证项与边界（如实说明，不夸大）**：
  - 未启动任何真实生产 OCI 容器（测试仅写入占位 `podman` 文件以满足 `SetContainerRuntime` 静态校验），也未核实真实部署环境中是否仍有存活容器。迁移只修正数据库标志以恢复 fail-closed 栅栏，**不会**自行杀死或检查真实容器进程；被重置为 `0` 的存量任务需由操作员走既有 `CancelExecution`（`confirmContainerTermination` 向 OCI 守护进程核实）确认容器已退出后才会解除栅栏。
  - 历史 v36 迁移逻辑来自测试内嵌的逐字节一致函数副本（离线运行，未拉取历史二进制/远程执行 `3a605210` 二进制文件）。
  - 未运行 `-race` 竞态套件（本机 `CGO_ENABLED=0`）；`isolationtest` 仅在 Linux 上有测试文件，本轮只做了 `GOOS=linux` 的 `go vet` 编译级检查，未在 Linux 实跑；远程 GitHub Actions CI 未触发（未 commit、未 push）。

### 3.87 v38 终止确认、回执重放和桌面上下文复验（2026-12-27）

本地 `968a2be8` 加未提交改动。Windows amd64，Go 1.27.4，`CGO_ENABLED=1`，Node v24.20.0。使用临时 SQLite、虚构项目、合成凭证、本地子进程、模拟 OCI 运行时、回环服务和模拟 DOM。实现状态见 [§3.96](../08-Implementation-Status.md)。

**先复现再修复**

- 后端新增 [execution_fence_regression_test.go](../internal/commandcenter/execution_fence_regression_test.go)。`TestArtifactTransitionsReconcileOnlyAuthorizedNewCommands` 和 `TestLifecycleReplayAndDenialPreserveTerminationFence` 在修复前观察到拒绝或回放后锁文件消失、阻断提前解除。`TestCancelExecutionReplayBeforeRunnerExitStaysUnconfirmed` 观察到取消刚提交时旧回执过早显示已确认。`TestExecutionStartReplayAfterRestartAndCancellation` 观察到同一执行已取消而启动键仍返回运行中。修复后均通过。
- `TestMigrationV38ContainerReconfirmationSurvivesReopen` 在原 v38 修复上即通过。模拟容器仍存在时保留阻断，复用旧键不重新探测，新键确认退出并重开数据库后仅解除目标任务的阻断。
- 桌面端 `TestADEBootstrapRejectsUnavailableOrMismatchedTaskScope` 覆盖 9 类故障，每类分别测试默认任务和显式任务。修复前错误响应会被包装成 HTTP 200。`TestDesktopProfileSwitchCommitsAfterRegistration` 在注册失败时曾观察到配置和凭证被替换。新增脚本覆盖同项目刷新失败、嵌套数据不一致、空项目和配置切换。修复后均通过，Go 包装测试要求脚本至少 10 项通过、零失败、零跳过。

**复跑命令**

从仓库根目录运行。以下测试批次有重叠，统计时不相加。

```powershell
go test -tags skipCi -count=1 -p 1 -timeout 5m -v ./internal/commandcenter ./cmd/cc-desktop -run '^Test(SubmitResult|ReviewAndRequestRevision|ArtifactTransitions|LifecycleReplay|CancelExecution|ExecutionStartReplay|MigrationV35ViaHistorical|MigrationV38|ADEBootstrap|DesktopJSContext|DesktopProfileSwitch)'
go test -race -tags skipCi -count=1 -p 1 -timeout 8m -v ./internal/commandcenter ./cmd/cc-desktop -run '^Test(LifecycleReplayAndDenialPreserveTerminationFence|LocalNonContainerOrphanHealsAcrossLifecycleEntrypoints|UnconfirmedExecutionBlocksHandoffReassignAndRuntimeSwitch|ArtifactTransitionsReconcileOnlyAuthorizedNewCommands|CancelExecutionReplayBeforeRunnerExitStaysUnconfirmed|ExecutionStartReplayAfterRestartAndCancellation|MigrationV38ContainerReconfirmationSurvivesReopen|CancelExecutionReceiptReplayAndAuthorization|ExecutionReplayWhileRunningDoesNotStartTwice|SubmitResultBlockedWhileExecutionRunning|DesktopProfileSwitchCommitsAfterRegistration|ADEBootstrap.*|DesktopJSContextIsolationAndRaceRegression)$'
node --test --test-reporter=tap cmd/cc-desktop/desktop.test.mjs
npm --prefix web run test:command-center
go vet -tags skipCi ./internal/commandcenter ./cmd/cc-desktop
go test -v "-vet=asmdecl,assign,atomic,bools,buildtag,cgocall,composites,copylocks,defers,directive,errorsas,framepointer,httpresponse,ifaceassert,loopclosure,lostcancel,nilfunc,shift,sigchanyzer,slog,stdmethods,stringintconv,structtag,testinggoroutine,tests,timeformat,unmarshal,unreachable,unsafeptr,unusedresult" ./... -tags skipCi -count=1 -p 1
```

| 本次检查 | 结果 |
|---|---|
| P0 定向测试 | 后端 15 项、桌面 4 项，19 项全部通过，无跳过。 |
| 全仓 `skipCi` 与 §2 指定的 vet 检查 | 退出码 0。按顶层 `--- PASS` 统计 609 项通过、1 项跳过、0 项失败。33 个包返回 `ok`，28 个包没有测试文件。 |
| 全仓中的相关包 | `internal/commandcenter` 399 项，`gitdiagnostics` 8 项，`cmd/cc-desktop` 9 项，`clients/conformance` 2 项，`routers` 7 项，以上均无顶层跳过。 |
| 定向 `-race` | 后端 10 项、桌面 4 项，全部通过。未运行全仓竞态检测。 |
| 桌面 JS 与 Web | 桌面脚本 10/10、Web 工作台 161/161，均零跳过。桌面脚本也由 Go 包装测试运行。 |
| 静态检查 | 上述两个包在 Windows 上的 `go vet` 和 `GOOS=linux GOARCH=amd64 CGO_ENABLED=0` 交叉 `go vet` 均退出 0。本轮编辑的 9 个 Go 文件通过 `gofmt -l` 和 `gofumpt -l` 检查。`node --check cmd/cc-desktop/desktop.js` 退出 0。 |

**跳过与边界**

- 单独执行 `go test -count=1 -tags skipCi -v ./util -run '^TestGetVersionInfoReturnsDisplayVersionWhenGitIsAvailable$'` 再次跳过。当前仓库 `git rev-parse --show-object-format` 输出 `sha256`，Go 读取库报告 `core.repositoryformatversion does not support extension: objectformat`。此项未计入通过数。
- 全仓测试使用常规 Windows 临时目录，避免沙箱临时路径的 `#` 影响 SQLite 文件 URI，以及长路径干扰 Git 测试。已单独核对沙箱中的竞态测试与桌面脚本结果。
- P0 复验时用独立的只读审查用例复现了[五个 P1 问题](p0-fix-development-order.md#3-后续开发顺序)，当时未计入上述统计。后续修复与回归见 §3.88、§3.91。
- 本轮没有运行真实 Linux 容器或 SSH、真机与屏幕阅读器、Chromium 浏览器验收、生产外部服务、实模凭证或远程 CI。交叉静态检查仅覆盖编译目标。


### 3.88 五项 P1 定向回归（2026-12-27）

Windows amd64，Go 1.27.4，Node v24.20.0。使用合成任务、临时 SQLite 和本地测试工作区。各批次有重叠。
- **P1-1 自动恢复扫描**　修复前第二轮重试 0 条，预期 1 条。修复后 `go test -tags skipCi -count=1 -v -timeout 4m ./internal/commandcenter -run '^Test(AutoRecovery|LocalNonContainerOrphanHeals|LifecycleReplay|UnconfirmedExecution)'` 的 7 个顶层测试通过。
- **P1-2 在途交接**　修复前 API 缺少提示、CLI 未提醒、页面错误承诺原子停止。修复后 `go test -tags skipCi -count=1 -v -timeout 3m ./internal/commandcenter -run '^Test(TaskExecutionIdleGate|HarnessHandoff|ExecutionCancelCLIWarns|CancelExecutionHTTPAndCLI|UnconfirmedExecutionBlocks)'` 通过 9 项，`npm --prefix web run test:command-center` 通过 161 项，`npm --prefix web run typecheck` 退出 0。
- **P1-3 桌面创建任务**　修复前空 ID 触发 1 次请求，宿主将请求转给上游。修复后 `go test -tags skipCi -count=1 -timeout 3m -v ./cmd/cc-desktop -run '^Test(Desktop|ADEBootstrap)'` 通过 6 项，`node --test --test-reporter=tap cmd/cc-desktop/desktop.test.mjs` 通过 11 项。
- **P1-4 已确认提醒**　修复前真实服务确认后桌面仍显示旧提醒。修复后同 §3.88 第三项的桌面命令通过 7 个 Go 顶层测试与 12 个 JS 用例，覆盖 `/api/state` 迟到和即时刷新失败。
- **P1-5 Git 暂存差异**　提交 `a3c2b526` 为 `git diff` 与未跟踪核验统一添加 `--literal-pathspecs` 并以 `git status --porcelain=v1 -z -uall` 复核 `??`，同时在 `loadDiff` 增加 `diffRequestSeq` 栅栏；修复后 `node --test cmd/cc-desktop/desktop.test.mjs` 通过 **13/13**，`go test -v ./cmd/cc-desktop -count=1 -timeout 2m` 全量通过。

### 3.89 原生桌面端任务群聊回归（2026-12-27）

Windows amd64，Go 1.26.12，Node v24.20.0。仅变更 `cmd/cc-desktop`（零新增依赖，`git diff -- go.mod go.sum` 为空）。

- `node --test cmd/cc-desktop/desktop.test.mjs`：**16/16 PASS**（0 fail / 0 skip）。
- `go test -vet=... ./cmd/cc-desktop ./clients/conformance -tags skipCi -count=1 -timeout 120s`：`clients/conformance` PASS（0.389s）；修复测试符号后 `go test -vet=... ./cmd/cc-desktop -tags skipCi -count=1 -timeout 120s` PASS（14.577s）。
- `go test -v ./cmd/cc-desktop -count=1 -timeout 120s`：PASS（14.554s，含 `TestDesktopTaskGroupChatStructuredMessagesAndReadState` 与要求 ≥16 PASS 的 `TestDesktopJSContextIsolationAndRaceRegression`）；`go test ./clients/conformance -count=1 -timeout 120s` PASS（4.250s）。
- 三平台交叉编译（`linux/amd64`、`darwin/arm64`、`windows/amd64`）：均通过；`node --test web/tests/command-center-browser-evidence.test.mjs` **39/39 PASS**；`gofmt -l cmd/cc-desktop` 无输出。
- 未验证：真实厂商 CLI/Agent 并发发言体验、Web 端群聊页面（本期仅桌面端）、跨 OS 实机图形窗口与屏幕阅读器、远程 CI。

### 3.90 验收器并发幂等与执行未结束栅栏回归（2026-12-27）

Windows amd64，Go 1.26.12，零 schema 变更（v38），零新增依赖（`git diff -- go.mod go.sum` 为空）。

- 定向非竞态：`go test -v ./internal/commandcenter -run "^(TestVerifier|TestDisableAdapterStopsInFlightVerifierCheck|TestQueuedAdapterSlotDoesNotBlockDatabase|TestSubmitResultBlockedWhileExecutionRunning|TestReviewAndRequestRevisionFenceUnconfirmedExecutions|TestArtifactTransitionsReconcileOnlyAuthorizedNewCommands)" -count=1 -timeout 3m`：**14/14 PASS**（32.553s）。
- 定向 `-race`（`CGO_ENABLED=1`、`C:\msys64\ucrt64\bin`）：同上 regex **14/14 PASS**（59.707s，无 `DATA RACE`）。
- CI 等价全包回归：`go test "-vet=composites,copylocks,lostcancel,nilfunc,printf,shift,structtag,unmarshal" ./internal/commandcenter ./routers ./cmd/cc-desktop -tags skipCi -count=1 -timeout 5m`：`internal/commandcenter` PASS（237.486s）、`routers` PASS（10.296s）、`cmd/cc-desktop` PASS（14.333s）。
- 未验证：多进程共享数据库场景下的跨进程等待合并（当前进程内合并，跨进程看到持久化占位将 fail-closed 返回 `409 conflict` 不重复执行外部程序）、真实生产 SSH/容器验收器与远程 CI。

### 3.91 五项 P1、桌面群聊与验收器整体验收（2026-12-28）

Windows amd64，Go 1.27.4，Node v24.20.0，Git 2.56.1，schema v38。五项 P1 对应的提交和命名测试见[开发顺序记录第 4 节](p0-fix-development-order.md#4-p1-实施记录)。在 `13e1d5b5` 首轮复验后，`06775a0f` 补强了桌面已读断言，再次运行全仓测试。两轮之间没有改动业务代码。各批次存在重叠，不能相加。

| 范围 | 本地结果 |
|---|---|
| 全仓 Go | §2 的 PowerShell 命令追加 `-count=1 -timeout 15m`。两轮均为 617 个顶层测试通过、0 个失败、1 个跳过。33 个包返回 `ok`，另有 28 个包没有测试文件。 |
| 关键用例 | 第二轮 `internal/commandcenter` 404 项、`cmd/cc-desktop` 12 项、`routers` 7 项均通过。按测试名逐项比对，§6 的 28 项不变量基线与[开发顺序记录](p0-fix-development-order.md)中的 19 项 P0 回归均有通过记录。 |
| Command Center 整包竞态检测 | `go test -race -timeout 30m -count=1 -v ./internal/commandcenter` 用时 723.302 秒，404/404 通过，无跳过、无 `DATA RACE`。与全仓常规结果中的本包顶层测试名单一致。合并桌面竞态记录后，28 项不变量基线和 19 项 P0 回归也逐项匹配。 |
| 定向竞态检测 | §3.88 前两项的测试名去重后 15/15，§3.90 验收器 14/14。默认标签下桌面 12/12、客户端一致性 3/3、Git 诊断 9/9，包含临时 Git 仓库实测。以上均无跳过。 |
| 桌面群聊与提醒 | `node --test --test-reporter=tap cmd/cc-desktop/desktop.test.mjs` 16/16。已读请求核对实际游标、版本及分项目幂等键。桌面宿主重新加载后任务未读数为 0，项目未读数仍为 5。提醒确认后旧轮询不能将其恢复。 |
| Web 与客户端 | `npm --prefix web run test:command-center` 161/161，`npm --prefix web run typecheck` 退出 0。`clients/shared`、`clients/desktop`、`clients/mobile` 各运行 `npm test`，依次通过 6、6、3 项。三个项目均用已安装的 TypeScript 执行 `tsc --noEmit -p <项目>/tsconfig.json`，退出 0。 |
| 浏览器 | 独立临时配置运行 `TestCommandCenterResponsivePanelsInBrowser`。另按 `command-center-browser.yml` 生成 Go JSON 结果，`web/scripts/check-command-center-browser-evidence.mjs` 核验 390、768、1280 三个视口均通过。 |
| 静态检查 | Windows 原生与 `GOOS=linux GOARCH=amd64 CGO_ENABLED=0` 的 `go vet -tags skipCi ./internal/commandcenter ./cmd/cc-desktop` 均退出 0。`node --check cmd/cc-desktop/desktop.js` 退出 0。调整 Git 测试参数列表换行后，`13013321..06775a0f` 涉及的 15 个 Go 文件在工作树执行 `gofmt -l` 和 `gofumpt -l` 均无输出，桌面包再跑 `skipCi` 与 `-race` 各 12/12。 |

复跑本轮竞态检查时使用 `CGO_ENABLED=1`，将本机 UCRT64 的 GCC 加入 `PATH`。验收器定向命令沿用 §3.90 的正则表达式。

```powershell
go test -v -race -tags skipCi -count=1 -p 1 -timeout 10m ./internal/commandcenter -run '^Test(AutoRecovery|HarnessHandoff|TaskExecutionIdleGate|ExecutionCancelCLIWarns|LifecycleReplay|LocalNonContainerOrphanHeals|UnconfirmedExecutionBlocks|CancelExecutionHTTPAndCLI)'
go test -v -race -count=1 -p 1 -timeout 5m ./cmd/cc-desktop ./clients/conformance ./internal/commandcenter/gitdiagnostics
go test -race -timeout 30m -count=1 -v ./internal/commandcenter
```

**跳过、警告与范围**

- 早期一次定向运行在 `TestLifecycleReplayAndDenialPreserveTerminationFence/claim-replay` 遇到 `ThreadSanitizer: failed to restore address`，该次未计为通过。本轮定向和整包检测均完整结束，未复现该错误，原因未确定。
- 当前仓库使用 SHA-256 对象格式。`TestGetVersionInfoReturnsDisplayVersionWhenGitIsAvailable` 因读取库不支持 `objectformat` 扩展跳过。另用 `go test -c -tags skipCi` 编译 `./util`，在仅有一条合成提交和空 `conf/app.conf` 的临时 SHA-1 仓库运行同一用例，通过。此结果只适用于该临时仓库，未计入 617 项。
- Web 测试输出 `NO_I18NEXT_INSTANCE`，浏览器驱动报告无法解析部分 `IPAddressSpace: Loopback` 事件。原始日志保留这些警告，页面断言和浏览器验收脚本均成功。
- 范围限于本机。未验证远程 CI、跨进程验收器等待合并、物理设备与屏幕阅读器、生产 SSH 或真实容器环境。Linux 交叉静态检查不覆盖 Linux 运行时行为。

### 3.92 Git SHA-256 版本读取与许可证测试隔离（2026-12-28）

§3.91 中唯一跳过的测试已在本机 SHA-256 仓库实际运行通过。环境为 Windows amd64、Go 1.27.4、Git 2.56.1。未更换依赖，未改变数据库 schema。

- `6e68aef1` 的 `TestGetVersionInfoGitObjectFormats` 在两个合成仓库中构建同一段历史。修复前 SHA-1 子测试通过，SHA-256 子测试在首次读取时失败。修复后均通过，覆盖无标签时使用前 8 位、轻量标签、附注标签、合并父节点顺序、完整提交 ID、提交偏移、外部 `GIT_DIR` 干扰和找不到 Git 的场景。
- SHA-1 沿用 `go-git`。遇到不支持的扩展时，使用本机 Git 判断仓库对象格式，仅对 SHA-256 读取本地引用和可见历史。读取限时 10 秒，禁止按需拉取对象。浅克隆只计算可见祖先。无可用 Git 或读取失败时保留原错误和空版本结果，控制器仍可尝试构建信息和版本文件。
- `387675a5` 将默认测试层的 `TestUpdateAllHeaders` 限定到临时仓库。连续两次运行检查 Go、JS 文件只添加一次许可证，原有完整许可证、第三方 JS 和无关文件保持不变。复跑后没有改动真实工作树。

```powershell
go test -tags skipCi -count=1 -v -timeout 3m ./util
go test -race -count=1 -v -timeout 4m ./util
go vet ./util
go run -mod=readonly ./tools/dependencyreport -check
go run -mod=readonly ./sdk/conformance/runner
```

本地 `util` 在 `skipCi` 下通过 14 项，默认标签下的竞态检测通过 16 项，两次均零跳过。独立复跑 `clients/conformance`、`cmd/cc-desktop`、`tools/ccrace-evidence`、`tools/ccrelease-evidence`、`sdk/conformance/runner` 和 `util` 共 48 项通过。许可证清单与 184 个模块一致。TypeScript 和 Python 各完成 8 步回环联调，重复请求后仍只有 1 个任务和 1 条消息。

### 3.93 候选提交 `7246ca13` 远程五流全绿与 `v3`/`v2` 三归档原字节核验（2026-12-29）

- **远程工作流运行（`7246ca13c035b33381774282449e2760ebd397a00748a5b116ad2e7d893d36f2`，`XuShan-Lyann/Agent-Organization-OS/main`，attempt `1`）**：
  - `Build`：`52224041549`（`Running Go tests` `161496412348`、`Windows smoke` `161496411962`、`Front-end` `161501601108`、`Back-end` `161501601441`、`Go-Linter` `161501601219`；`Docker Release` `161502374035` / `GitHub Release` `161502374156` 按分支条件 `skipped`）。
  - `sdk-conformance`：`52224041412`（`typescript` `161496411667`、`python` `161496411253`、`go-contract` `161496411517`）。
  - `Command Center browser acceptance`：`52224041528`（`rendered-viewports` `161496411406`）。
  - `dependency-audit`：`52224041490`（`License matrix and vulnerability gate` `161496411531`；另有每周定时 `schedule` `52283503795` 同 SHA `success`）。
  - `Command Center Linux isolation`：`52224041501`（`linux-isolation` `161496411482`）。
- **原字节与双解析器核验**：`node web/scripts/check-command-center-release-metadata.mjs <manifest.json> --artifacts-dir <artifacts>`（`openagent.release-metadata/v3`）与 `GOTOOLCHAIN=go1.26.12 go run ./tools/ccrelease-evidence <manifest.json> <artifacts>`（`openagent.release-evidence/v2`）均退出 `0`（`metadata_consistent: true`、`artifact_contents_verified: true`、`runner_evidence_verified: true`、`input_authenticity_verified: false`）：
  - `command-center-race-evidence.zip`（ID `18022097406`，`42969` bytes，`sha256:7f2de548ead8ddae43d721a50b6573cb2a009465f65af6579ac5a2fd42f43133`）：`required_passed: 28`、`passed: 555`、`skipped: ["TestLocalAdapterMemoryQuotaTerminatesRealProcess"]`。
  - `command-center-browser-evidence.zip`（ID `18021581365`，`1028` bytes，`sha256:74fd8d33899e5c953ba50845e8dbfb5e0943edb779f962f8e20fb1cb70cb87da`）：`viewports: [390, 768, 1280]`（`TestCommandCenterResponsivePanelsInBrowser`）。
  - `command-center-linux-isolation-evidence.zip`（ID `18020618691`，`1109` bytes，`sha256:482ea1d32c2b7d6b71f1cad3f5fc8069781e6dbcf361afbd8a9ddda17aa0fa60`）：`TestRealDockerContainerIsolationAndCancellation`、`TestRealOpenSSHUserCertAndProcessGroupCancellation`、`TestRealLinuxOSUserIsolationAndCancellation` 全通过，0 SKIP / 0 FAIL。
- **未验证边界**：跨进程共享 SQLite 下的验收器等待合并（当前进程内合并、跨进程 fail-closed 返回 `409 conflict`）、多主机生产 SSH、真实 CLI 厂商人工重登录与锁定版本兼容性、真机与屏幕阅读器、桌面端跨 OS 签名/公证/自动更新、外部生产 OTLP/Connector 部署、实模凭证评估及 npm / PyPI / Go module 正式发包。

### 3.94 原生桌面端 ADE 治理与产物审查闭环回归（2026-12-29）

Windows amd64，Go `go1.26.12`，Node `v24.20.0`，零改动 `internal/commandcenter/*`、`web/` 与依赖文件（`git diff -- go.mod go.sum` 为空）。

- `node --check cmd/cc-desktop/desktop.js`、`node --check cmd/cc-desktop/desktop.test.mjs` 与 `node --test cmd/cc-desktop/desktop.test.mjs`：**20/20 PASS**（0 fail / 0 skip）。
- `gofmt`/`gofumpt` + `go vet ./cmd/cc-desktop ./clients/conformance`：退出 `0`。
- `go test -v ./cmd/cc-desktop ./clients/conformance -count=1 -timeout 3m`：`cmd/cc-desktop` **13/13 PASS**（含新增 `TestDesktopExecutionCancelArtifactPreviewRevisionAndHandoffLoopback` 与门槛升至 `>=20` 的 `TestDesktopJSContextIsolationAndRaceRegression`），`clients/conformance` **7/7 回环场景 PASS**（`secret_leaks=0`，`3.487s`）。
- `-tags skipCi`：`cmd/cc-desktop` PASS（`17.118s`），`clients/conformance` PASS（`1.596s`）。
- Windows `-race`（`CGO_ENABLED=1`、`C:\msys64\ucrt64\bin`）：`go test -race ./cmd/cc-desktop -count=1 -timeout 4m` PASS（`24.832s`，无 `DATA RACE`）。
- 三平台交叉编译（`linux/amd64`、`darwin/arm64`、`windows/amd64`）：均退出 `0`；`node --test web/tests/command-center-browser-evidence.test.mjs` **39/39 PASS**。
- 未验证：真实 Edge/Chromium GUI 人工点击联调、真实 `session` 模式下通过外部 `ccctl execution-cancel` 操作（注：提交 `e863089d` 已在云端 `main` 首轮通过全部 5 条 `push` 工作流与 3 份原始 ZIP `v3`/`v2` 核验：`Build` `52501789670`、`sdk-conformance` `52501789527`、`Command Center browser acceptance` `52501789476`、`dependency-audit` `52501789539`、`Command Center Linux isolation` `52501789567`，`race` `18135998669`: `28/28` required / `555` PASS，`browser` `18137500129`: `[390, 768, 1280]`，`linux-isolation` `18135983904`: 3/3 PASS）。

### 3.95 原生桌面端多连接配置管理与跨平台原生凭据库回归（2026-12-29）

Windows amd64，Go `go1.26.12`，Node `v24.20.0`，零改动 `internal/commandcenter/*`、`web/` 与依赖文件（`git diff -- go.mod go.sum` 为空）。

- `node --check cmd/cc-desktop/desktop.js`、`node --check cmd/cc-desktop/desktop.test.mjs` 与 `node --test cmd/cc-desktop/desktop.test.mjs`：**23/23 PASS**（0 fail / 0 skip）。
- `gofmt`/`gofumpt` + `go vet ./cmd/cc-desktop ./clients/conformance`：退出 `0`。
- `go test -v ./cmd/cc-desktop ./clients/conformance -count=1 -timeout 3m`：`cmd/cc-desktop` **15/15 PASS**（含新增 `TestCrossPlatformKeyringAdaptersAndFallback`、`TestDesktopMultiProfileSwitchCredentialIsolationAndDeviceRevocation` 及门槛升至 `>=23` 的 `TestDesktopJSContextIsolationAndRaceRegression`），`clients/conformance` **7/7 回环场景 PASS**（`secret_leaks=0`，`3.559s`）。
- `-tags skipCi`：`cmd/cc-desktop` PASS（`19.498s`），`clients/conformance` PASS（`1.766s`）。
- Windows `-race`（`CGO_ENABLED=1`、`C:\msys64\ucrt64\bin`）：`go test -race ./cmd/cc-desktop -count=1 -timeout 4m` PASS（`31.216s`，无 `DATA RACE`）。
- 三平台交叉编译与 POSIX 静态检查（`linux/amd64` build+vet、`darwin/arm64` build+vet、`windows/amd64` build）：全部退出 `0`；`node --test web/tests/command-center-browser-evidence.test.mjs` **39/39 PASS**。
- 未验证：真实 macOS Keychain 与 Linux Secret Service D-Bus 守护进程实机交互（本地通过 mock `keyringExecFunc` 与交叉编译/vet 覆盖）、真实 Edge/Chromium GUI 人工点击（注：提交 `d20fca4f` 已在云端 `main` 首轮通过全部 5 条 `push` 工作流与 3 份原始 ZIP `openagent.release-metadata/v3` / `openagent.release-evidence/v2` 核验：`Build` `52508053455`、`sdk-conformance` `52508053509`、`Command Center browser acceptance` `52508053722`、`dependency-audit` `52508053548`、`Command Center Linux isolation` `52508053636`，`race` `18139044594`: `42644` B / `sha256:19f96d954c500c3fd8b41a5b00e39559ae3b05e49a046f3b1738e336de768e0a` / `28/28` required / `555` PASS，`browser` `18139885525`: `1047` B / `sha256:4f784b59bfcb0a2df0b73a3fab6c5c685a41d337c5acfd1fe24dde2181477b85` / `[390, 768, 1280]`，`linux-isolation` `18139975368`: `1112` B / `sha256:713a330b4493b67dc77b7f87a52241583c39bad95d6ba6ad1eb7ce6cedd9ff88` / 3/3 PASS）。

### 3.96 原生桌面端单实例守护、深链唤醒、本地安装卸载与可复现多平台打包回归（2026-12-29）

Windows amd64，Go `go1.26.12`，Node `v24.20.0`，零改动 `internal/commandcenter/*`、`web/` 与依赖文件（`git diff -- go.mod go.sum` 为空）。

- `gofmt -w cmd/cc-desktop`、`node --check cmd/cc-desktop/desktop.js`、`node --check cmd/cc-desktop/desktop.test.mjs` 与 `node --test cmd/cc-desktop/desktop.test.mjs`：**25/25 PASS**（0 fail / 0 skip）。
- `go vet ./cmd/cc-desktop ./clients/conformance`：退出 `0`。
- `go test -v ./cmd/cc-desktop ./clients/conformance -count=1 -timeout 3m`：`cmd/cc-desktop` **17/17 PASS**（含新增 `TestDesktopSingleInstanceReuseDeepLinkAndShutdown`、`TestDesktopInstallUninstallAndReproducibleReleasePackaging` 及门槛升至 `>=25` 的 `TestDesktopJSContextIsolationAndRaceRegression`），`clients/conformance` **7/7 回环场景 PASS**（`secret_leaks=0`，`3.274s`）。
- `-tags skipCi`：`cmd/cc-desktop` PASS（`17.495s`），`clients/conformance` PASS（`0.805s`）。
- Windows `-race`（`CGO_ENABLED=1`、`C:\msys64\ucrt64\bin`）：`go test -race ./cmd/cc-desktop -count=1 -timeout 4m` PASS（`36.225s`，无 `DATA RACE`）。
- 三平台交叉编译与 POSIX 静态检查（`linux/amd64` build+vet、`darwin/arm64` build+vet、`windows/amd64` build）：全部退出 `0`；`node --test web/tests/command-center-browser-evidence.test.mjs` **39/39 PASS**。
- 未验证：真实 Edge/Chromium GUI 人工点击联调、真实 macOS/Linux Keychain/Secret Service 守护进程联调、OS 代码签名/公证/自动更新（注：修复 `DefaultInstallDirFor` 目标平台路径分隔符后，提交 `544dbdd9` 已在云端 `main` 通过全部 5 条 `push` 工作流与 3 份原始 ZIP `openagent.release-metadata/v3` / `openagent.release-evidence/v2` 核验：`Build` `52558360150` `run_attempt: 2`（首轮仅 `Windows smoke` 命中无关 `database/sql.(*Rows).awaitDone` 偶发 panic）、`sdk-conformance` `52558360156`、`Command Center browser acceptance` `52558360204`、`dependency-audit` `52558360187`、`Command Center Linux isolation` `52558360189`，`race` `18160894479`: `43269` B / `sha256:0e51504a5f8f0f942999e2baddb75ce0720cf2d543daf5e3aaa45dcf20f3156c` / `28/28` required / `555` PASS，`browser` `18161170919`: `984` B / `sha256:17138ef9cb5a31811684d468f6c53116e5e1a5c1f8fbd1575c1c0455bafc4c85` / `[390, 768, 1280]`，`linux-isolation` `18158494356`: `1104` B / `sha256:ce203f179551716b38726ba5d6e960c3d57b726701201a5468e6c736005d54a2` / 3/3 PASS）。

### 3.97 原生桌面端无障碍加固与真实 Chromium/Edge 渲染验收回归（2026-12-29）

Windows amd64，Go `go1.26.12`，Node `v24.20.0`，Edge `msedge.exe`，零改动 `internal/commandcenter/*`、`web/` 与依赖文件（`git diff -- go.mod go.sum` 为空）。

- `gofmt -w cmd/cc-desktop`、`node --check cmd/cc-desktop/desktop.js`、`node --check cmd/cc-desktop/desktop.test.mjs` 与 `node --test cmd/cc-desktop/desktop.test.mjs`：**26/26 PASS**（0 fail / 0 skip）。
- `go vet ./cmd/cc-desktop ./clients/conformance`：退出 `0`。
- `go test -v ./cmd/cc-desktop ./clients/conformance -count=1 -timeout 3m`：`cmd/cc-desktop` **18/18 PASS**（`27.962s`，含无头 Edge 实测 `TestDesktopWorkbenchRenderedAndAccessibilityInBrowser` `2.67s` 及门槛升至 `>=26` 的 `TestDesktopJSContextIsolationAndRaceRegression`，零跳过），`clients/conformance` **7/7 回环场景 PASS**（`secret_leaks=0`，`3.333s`）。
- `-tags skipCi`：`cmd/cc-desktop` PASS（`16.554s`），`clients/conformance` PASS（`0.789s`）。
- Windows `-race`（`CGO_ENABLED=1`、`C:\msys64\ucrt64\bin`）：`go test -race ./cmd/cc-desktop -count=1 -timeout 4m` PASS（`40.037s`，无 `DATA RACE`）。
- 三平台交叉编译与 POSIX 静态检查（`linux/amd64` build+vet、`darwin/arm64` build+vet、`windows/amd64` build）：全部退出 `0`；`node --test web/tests/command-center-browser-evidence.test.mjs` **39/39 PASS**。
- 未验证：物理屏幕阅读器（NVDA / VoiceOver）实机朗读验收、真实 macOS/Linux Keychain/Secret Service 守护进程联调、OS 代码签名/公证/自动更新；注：候选提交 `a7f4d24f` 已在 `XuShan-Lyann/Agent-Organization-OS/main` 首轮（`run_attempt: 1`）通过全部 5 条 `push` 工作流（`Build` `52677266552`、`sdk-conformance` `52677266384` 中 `go-contract` `163022527050` 日志 `ok github.com/the-open-agent/openagent/cmd/cc-desktop 12.527s`、`Command Center browser acceptance` `52677266487`、`dependency-audit` `52677266427`、`Command Center Linux isolation` `52677266360`）及 3 份原始 ZIP `openagent.release-metadata/v3` / `openagent.release-evidence/v2` 核验（`race` `18210693636`: `42620` B / `sha256:62264e86e268d4d368c3ef2d3af54d1122ee102d1702e1cdb9debf6fe0a5d7b4` / `28/28` required / `555` PASS，`browser` `18208999742`: `1027` B / `sha256:07710ba97239b3b91fd79f5e6f31b6be64bc8bcf68808b0de8719126a4615fe3` / `[390, 768, 1280]`，`linux-isolation` `18210381233`: `1104` B / `sha256:999656a4507cc16c6ba35a04077db1dc85da5c079b8c82c8fae5e91680e68637` / 3/3 PASS）。因 `sdk-conformance.yml` 以非 `-v` 执行 `go test ./cmd/cc-desktop`，云端日志未逐项打印 `TestDesktopWorkbenchRenderedAndAccessibilityInBrowser` 的 run/skip 行（本地无头 Edge 已实测 PASS `2.67s`）。

### 3.98 共享客户端 10 场景回环、桌面浏览器无障碍零跳过门禁与 SQLite 取消竞态回归（2026-12-30）

Windows amd64，Go `go1.26.12`，Node `v24.20.0`，Edge `msedge.exe`，零新增依赖（`git diff -- go.mod go.sum web/package.json clients/shared/package.json clients/desktop/package.json clients/mobile/package.json` 为空）。

- **第 1 项（提交 `82d024d9`）**：
  - `npm --prefix clients/shared test` / `clients/desktop` / `clients/mobile`：**8/8**、**7/7**、**4/4 PASS**（0 fail / 0 skip）。
  - `.\web\node_modules\.bin\tsc --noEmit -p clients/{shared,desktop,mobile}/tsconfig.json`：全部退出 `0`。
  - `go test -v ./clients/conformance -tags skipCi -count=1 -timeout 2m`：PASS（`2.250s`）。
  - `go test -v ./clients/conformance -count=1 -timeout 2m`：**10/10 回环场景 PASS**，`secret_leaks=0`（`6.09s` / 包耗时 `7.437s`）。
- **第 2 项（提交 `3715ebd4`）**：
  - `go vet ./cmd/cc-desktop`：退出 `0`。
  - `node --test web/tests/command-center-browser-evidence.test.mjs`：**42/42 PASS**（0 fail / 0 skip；同步更新 `sdk-conformance.yml` 精确步骤校验正则）。
  - `go test -json ./cmd/cc-desktop -count=1 -v -timeout 3m` + `node web/scripts/check-desktop-browser-evidence.mjs <log>`：退出 `0`，`required_passed: 14`、`passed: 33`（6 个浏览器命名子测试全部 PASS，0 skip）。
  - `go test -v ./tools/ccrelease-evidence -count=1 -timeout 3m`：PASS（`9.349s`）。
- **第 3 项（提交 `476007d8`）**：
  - `go vet ./internal/commandcenter ./cmd/cc-desktop ./clients/conformance`：退出 `0`。
  - `go test -v ./internal/commandcenter -run "^TestSQLiteQueryAndExecContextCancellationRace$" -count=3 -timeout 2m`：**3/3 PASS**（`14.213s`）。
  - Windows `-race`（`CGO_ENABLED=1`、`C:\msys64\ucrt64\bin`）：`go test -race -v ./internal/commandcenter -run "^TestSQLiteQueryAndExecContextCancellationRace$" -count=2 -timeout 3m`：**2/2 PASS**（`16.569s`，零 `DATA RACE`）。
  - `go test ./tools/ccrace-evidence ./tools/ccrelease-evidence -count=1 -timeout 3m`：PASS（`3.094s` / `13.724s`）。
  - `go test ./internal/commandcenter -tags skipCi -count=1 -timeout 5m`：PASS（`229.449s`）。
- 云端同 SHA 核验：候选提交 `853e8517`（`853e8517c4fcf0942bede567649a6099783f5c7c73d80d7c8295674da714ef2f`）已在 `XuShan-Lyann/Agent-Organization-OS/main` 首轮（`run_attempt: 1`）通过全部 5 条 `push` 工作流（`Build` `52733385760`：`Running Go tests` `163208287230`、`Windows smoke` `163208286958`、`Front-end` `163213382577`、`Back-end` `163213382451`、`Go-Linter` `163213382419`；`sdk-conformance` `52733385574`：`go-contract` `163208286701` 日志实证 `Google Chrome 159.0.8154.58` 零跳过门禁输出 `Desktop browser acceptance: required_passed: 14, passed: 33`、`clients/conformance` 10 项回环 `2.657s`、`# pass 42`；`Command Center browser acceptance` `52733385570`；`dependency-audit` `52733385878`；`Command Center Linux isolation` `52733385616`）及 3 份原始 ZIP `openagent.release-metadata/v3` / `openagent.release-evidence/v2` 本地核验（`command-center-race-evidence` `18233744751`: `43152` B / `sha256:7d814401b63790d89b76c01d53da4c890efd60769b6b2f647013b1abbf7e0f66` / `28/28` required / **`560` PASS**；`command-center-browser-evidence` `18233796325`: `992` B / `sha256:72931dd58d1f5d64f305267dbb88c0caddeff1a9fd7f6581637c4c393f040b66` / `[390, 768, 1280]`；`command-center-linux-isolation-evidence` `18233084859`: `1117` B / `sha256:9a78c488543df9e3af4255a098ebf05f63bbc4b0cff36d5d5c4c215e27a7c7d0` / 3/3 PASS）。
- 未验证：`v2` 报告保持 `input_authenticity_verified: false`（未做外部签名/溯源校验）；外部物理设备与屏幕阅读器（NVDA/VoiceOver）、真实 macOS/Linux 密钥环守护进程、多主机生产 SSH、实模凭证与 OS 代码签名/公证/自动更新仍属开放发布门禁。

### 3.99 任务边界回归（2026-12-31）

- `go test -tags skipCi -count=1 -timeout 4m ./internal/commandcenter -run '^Test(LatestVerification|Verifier|ReviewAndRequestRevision|RecoveryEvidence|DisableAdapterStopsInFlight)'`。首次通过、复验失败、重放旧回执、再次通过均须与恢复证据和依赖放行一致。非零退出码仅在本地程序正常退出且终止确认时匹配。

- `go test -tags skipCi -count=1 -p 1 -timeout 15m ./internal/commandcenter ./cmd/cc-desktop ./clients/conformance`。重点见 `TestExhaustedBudgetBlocksRetryReassignAndAutoRecovery`、`TestExhaustedBudgetFencesVerifierProgramButAllowsRuleChecks`、`TestIncreaseTaskBudgetConcurrentVersionAndReceipt`、`TestIncreaseTaskBudgetSettlementAndRevision`、`TestRejectedExplicitCancelResolvesConditionalDependents`、`TestAttentionReflectsRoleBudgetAndCancellationBoundaries`、`TestMigrationV39ReleasesLegacyArchiveReservationsOnce`、`TestDesktopTaskGroupChatStructuredMessagesAndReadState/task_after_full_project_page`。历史 v17/v18 无归档项目时，升级不访问分配表。v38 有归档项目时补记释放事件，重开不重复释放。
- `go test -race -tags skipCi -p 1 -count=1 -timeout 10m ./internal/commandcenter -run '^Test(IncreaseTaskBudget|Exhausted|AttentionReflects|RejectedExplicit|LatestVerification|ArchiveReleases|MigrationV39|VerifierExpectedNormal|VerifierRejectsNonProcess)'`。Windows 首轮 ThreadSanitizer 报 `failed to restore address`，中止场次不计通过。同范围增加 `-json` 重跑，15 个顶层测试、含子测试 21 个 PASS，零跳过。
- `npm --prefix web run test:command-center` 166 项、`node --test cmd/cc-desktop/desktop.test.mjs` 27 项。桌面已读以当前房间实际加载的消息为上限，项目与任务分别计算，大厅不能越过未展示的任务消息。
- `npm --prefix <目录> test` 分别覆盖 `clients/shared` 8 项、`clients/desktop` 7 项、`clients/mobile` 4 项和 `sdk/typescript` 25 项。上述目录与 Web 均执行 `tsc --noEmit -p <目录>/tsconfig.json`。`python -W always::ResourceWarning -m unittest discover -s sdk/python/tests` 通过 39 项，包括 HTTP 302 与超长响应流关闭。
- `go vet -tags skipCi ./internal/commandcenter ./cmd/cc-desktop ./clients/conformance` 退出 0。浏览器、实机和远端发布证据独立核算。
- 本地 Go 核心包最终复跑 421 个顶层测试，含子测试 583 项通过，零跳过。桌面 `skipCi` 17 个顶层测试、含子测试 27 项通过。默认层 `./clients/conformance` 含真实回环的 3 个顶层测试均通过。`go test -tags skipCi -count=1 ./routers -run '^TestCommandCenterHostSessionIntegration$'` 通过，覆盖追加预算的宿主路由、撤权、跨来源拒绝、跨命令幂等键冲突、同键回放和关闭项目后拒绝。
- **本地浏览器测试失败**。Windows amd64，Go 1.27.4，Edge 159.0.4402.78。`go test -count=1 -p 1 ./cmd/cc-desktop ./internal/commandcenter/browsertest` 中桌面 `TestDesktopWorkbenchRenderedAndAccessibilityInBrowser` 的 `page.Navigate` 超时，短临时目录重跑仍失败。Web `TestCommandCenterResponsivePanelsInBrowser` 在 390、768 像素导航超时，1280 像素上下文取消。临时对照使用相同浏览器打开仅有 `<p>fixture</p>` 的回环页面，Go 预检 HTTP 200，脚本求值成功，导航时服务端收到 0 次请求，最终超时。原因未确定，未修改浏览器启动选项、超时或通过条件。组件静态渲染通过，真实浏览器布局和键盘焦点仍待复验。

### 3.100 ADR-0038 M2–M4 异议、上下文隔离与知识库回归（2026-12-31，schema v40–v42）

- 定向 Go（`go test ./internal/commandcenter -tags skipCi -count=1 -vet=off -run ... -v`）：
  - M2：`-run 'TestObjection|TestMigrationV40'` 5 项 PASS，`ok ... 2.949s`：`TestObjectionBindsDecisionWithoutSideEffectsAndCap`、`TestObjectionDispositionRequiresHumanAndIsFinal`、`TestObjectionAttentionAlertAndRedaction`、`TestObjectionHTTPHostAndMCPReadSurface`、`TestMigrationV40WidensMessageTypesAndPreservesMessages`。
  - M3：`-run 'TestTaskChatIsolation|TestContextNoteHTTP|TestMigrationV41|TestMCPProtocolAndToolList'` 4 项 PASS，2.380s：`TestTaskChatIsolationAndContextNotePromotion`、`TestContextNoteHTTPHostAndMCPReadSurface`、`TestMigrationV41CreatesContextNoteTable`、`TestMCPProtocolAndToolList`（MCP 工具总数 24、只读 22）。
  - M4：`-run 'TestKnowledge|TestMigrationV42|TestMCPProtocolAndToolList'` 5 项 PASS，2.621s：`TestKnowledgeDraftRedactionAndPublicationLifecycle`、`TestKnowledgeSubmissionAndRejectionBoundaries`、`TestKnowledgeHTTPHostAndMCPReadSurface`、`TestMigrationV42CreatesKnowledgeTables`、`TestMCPProtocolAndToolList`。
- 整包：`go test ./internal/commandcenter ./routers -tags skipCi -count=1 -vet=off` 首轮 commandcenter 259.010s、routers PASS 10.125s；首轮仅 `TestMigrationV40…` / `TestMigrationV41…` 对版本号 40/41 的字面断言在 v42 下失败，改为只断言等于 `currentSchemaVersion` 后迁移 3 项 PASS（2.061s）；随后 `go test ./internal/commandcenter -tags skipCi -count=1 -vet=off` 整包 PASS（`ok ... 259.189s`，退出码 0）。`TestLifecycleMigrationAddsColumnsToVersion17` 与 `TestWebhookProvenanceMigrationBackfillsFromTokenHistory` 覆盖缺少 `cc_message` 的历史部分库：v40 迁移检测缺表时跳过重建。
- 静态检查：`go build ./internal/commandcenter ./routers ./controllers ./cmd/ccctl` 退出码 0（20s）；`go vet ./internal/commandcenter ./routers` 退出码 0；改动 Go 文件 `gofmt -l` 无输出。`execution_recovery_test.go` 中两处硬编码 `39` 的迁移版本断言改为只比较 `currentSchemaVersion`。
- Web：`npx tsc --noEmit` 退出码 0；`node --experimental-strip-types --test tests/command-center.test.mjs` 70/70 PASS（含新增 `objections and context notes bind task scope, decision version, and redacted content`、`knowledge entries enforce draft, publication, deprecation, revocation, and version contracts`）；`tests/command-center-a11y.test.mjs tests/command-center-app.test.mjs tests/command-center-browser-evidence.test.mjs` 98/98 PASS（62.8s）。
- 未验证：`-race`、远端 GitHub Actions、真实容器/浏览器渲染新面板与实机无障碍；桌面 `cmd/cc-desktop`、共享与移动客户端未新增 `objection.raise` / 知识库 / 上下文注记表单（其消息类型列表保持原有七类）；未验证真实提示词注入面（本仓库无提示词子系统，发布条目只写入只读表）。

### 3.101 ADR-0038 知识撤销回执修复（2026-12-31，schema v43）

- Windows / Go 1.27.4：`TestKnowledgeRevocationScrubsHistoricalReceipts` 与 `TestMigrationV43ScrubsPreviouslyRevokedKnowledgeReceipts` 在原 v42 代码上复现旧回执原文（退出码 1），修复后与原有 M1–M4、v39–42 迁移、验证器及执行生命周期专项测试合计 28 项 PASS（27.283s，`-tags skipCi -count=1`，退出码 0）。
- 覆盖：草稿/批准/废止旧回执，数据库内容清理、跨租户与工作区同名条目隔离、同键异参仍冲突、v42 已撤销数据升级和重复打开。
- 事务失败注入：`TestKnowledgeRevocationRollsBackOnReceiptFailure` 验证回执更新失败后条目、版本快照与旧回执均不变，同键重试成功。
- 整包首次运行（436 PASS，1 FAIL）仅 `TestResolveSQLiteLifetimeDirAndExecutionCancelCLI` 的未转义 file URI 遇到沙箱临时目录名中的 `#`，被解释为片段；切换到不含 `#` 的独立临时目录，单项复跑 PASS，随后同一代码整包 `go test -tags skipCi ./internal/commandcenter -count=1 -timeout 12m -v` 437 项顶层测试 PASS、零 SKIP（230.746s，退出码 0），未修改或跳过任何原测试。
- 所有测试使用临时 SQLite 与合成内容。未运行用户的实际数据库迁移，未获修复提交的远端 CI 证据。

### 3.102 ADR-0038 独立知识隐私脱敏（2026-12-31，schema v44）

- `TestKnowledgePrivacyRedactionPreservesStatusAcrossLifecycle`：旧实现七种组合失败（没有独立接口），新增实现七种组合均 PASS；原有知识生命周期、v42/v43 迁移与回执回归同批通过（4.144s，退出码 0）。
- Web：`tsc --noEmit` 通过，`node --experimental-strip-types --test tests/command-center.test.mjs` 72/72 PASS；独立 API 契约校验脱敏状态及空正文、证据引用，拒绝泄漏正文的响应。
- `TestKnowledgePrivacyRedactionScopeAndAtomicity`：不同工作区/租户同名条目隔离，回执更新故障注入导致整事务回滚，同键异参/二次独立脱敏冲突，HostRoutes 暴露专用 POST 路由。 `TestMigrationV44PreservesExistingKnowledgeAndSnapshots`：v43 数据升级及重复打开保留已发布条目和原始版本快照。
- 正常 Windows 临时目录下，`go test -tags skipCi ./internal/commandcenter ./routers -count=1 -timeout 12m -v` 退出 0，两包合计 447 项顶层 PASS、零 SKIP；核心包 332.438s、routers 12.256s。修改的 Go 文件通过 `gofumpt -l` 与 `git diff --check`。
- 仅本地合成数据与临时 SQLite；未进行真实运行数据库迁移、远端 CI 或实机浏览器验证。

### 3.103 工作树定向复验

2026-12-31，Windows amd64，Go 1.27.4，Node v24.20.0。以下命令从仓库根目录执行。复验范围包括 `96dc9902` 的 M1–M4、`9bab0051` 的 v43 回执清理和 `4b73d41a` 的 v44 隐私脱敏。

```powershell
go test -tags skipCi -count=1 ./internal/commandcenter -run '^TestMockLifecycleAndDependencyRelease$' -v
go test -tags skipCi -count=1 -timeout 5m ./internal/commandcenter -run '^Test(IncreaseTaskBudget|Exhausted|ArchiveReleases|MigrationV(39|40|41|42|43|44)|Objection|TaskChatIsolation|ContextNote|Knowledge|MCPProtocolAndToolList|LatestVerification|RejectedExplicitCancel|RuntimeTaskDependencies|DraftDependencyReplacement|DependencyCycleRejectedBeforeWrite)' -json
node --experimental-strip-types --test web/tests/command-center.test.mjs
```

| 验证范围 | 本次结果 |
|---|---|
| README 任务生命周期示例 | `TestMockLifecycleAndDependencyRelease` 通过 |
| Go 定向回归 | 38 个顶层测试通过，计入子测试共 51 项，零跳过。含 `TestKnowledgePrivacyRedactionScopeAndAtomicity`、`TestMigrationV44PreservesExistingKnowledgeAndSnapshots`、`TestRuntimeTaskDependenciesRejectsCyclesUnsatisfiableAndInvalidStates` 和 `TestMCPProtocolAndToolList` |
| Web 客户端契约 | 72 项通过，零跳过，含独立脱敏后拒收仍带正文的响应 |

本轮未跑全仓测试、`-race` 或真实浏览器。§3.99 的本地导航超时仍保留，远端浏览器工作流使用不同环境。测试没有访问生产库。

## 4. 仍属集成层的测试

以下包在去掉 `skipCi` 后尝试访问真实环境；缺少依赖时会显式 `t.Skip`，有依赖时仍执行原断言：

| 包/测试 | 依赖 | 无依赖时行为 |
|---|---|---|
| `tools/ccrelease-evidence`（跨进程合成夹具） | 本机 Node、Go | `TestReleaseEvidenceCLIReusesActualMetadataRaceAndBrowserParsers` 由 `internal/testenv` 报告缺失工具原因；`-tags skipCi` 仍覆盖纯 Go 归档/绑定逻辑 |
| `internal/commandcenter/isolationtest` | Linux `docker` 守护进程与 `/usr/sbin/sshd` | 构建标签 `//go:build linux && !skipCi`，非 Linux 或缺少 `docker`/`sshd` 时跳过或按集成层排除；独立 CI 工作流 `Command Center Linux isolation` 禁止跳过并强制校验两项真机隔离通过 |
| `cmd/cc-desktop`（无头渲染无障碍用例） | Chrome/Chromium/Edge | `TestDesktopWorkbenchRenderedAndAccessibilityInBrowser`（`//go:build !skipCi`）由 `testenv.RequireChromium` 缺失时显式 skip；找到浏览器后断言失败即 FAIL；`sdk-conformance` CI 通过 `web/scripts/check-desktop-browser-evidence.mjs` 禁止任何跳过并强制校验全部 6 个浏览器子测试 |
| `internal/commandcenter/browsertest` | Chromium/Chrome/Edge、Node、Vite | `TestCommandCenterResponsivePanelsInBrowser` 显式按缺失依赖 skip；已找到依赖但启动失败仍是 FAIL |
| `internal/commandcenter/gitdiagnostics`（真实夹具） | Git | `TestCompareRealGitWorktreeFixtures` 缺失 Git 时显式 skip；8 项离线纯函数不依赖 Git |
| `audio` | `ffmpeg` 在 `PATH` | `TestGetAudioFromVideo` 跳过 |
| `contest`、`storage`、`split/provider_test.go`、`object` 多数测试 | MySQL `localhost:3306` 与可用账号 | 每个数据库用例跳过，原因带 MySQL 错误 |
| `model/gemini_test.go` | `GEMINI_API_KEY` 或 `GOOGLE_API_KEY` | 跳过 |
| `txt/pdf_test.go` | `papar_QA_dataset/papers` 数据集 | 跳过 |
| `txt/txt_test.go` | `inputdir/` 文档语料 | 跳过；输出改写为 `t.TempDir()`，不再在仓库生成 `outputdir/` |
| `util/chromedp_test.go` | Chrome/Chromium | 跳过；测试改为访问本地 `httptest` 页面，不再依赖 google.com 和外网 |
| `audit/audit_test.go` | 创建符号链接的权限 | Windows 返回 1314 时跳过 |
| `sdk/adapter/runtime_test.go` | 创建符号链接的权限 | Windows 返回特权错误时跳过；Linux CI 真实执行 |
| `audio/xfyun_client_test.go`、`object/org_test.go`、`object/name_test.go` | 编译期凭证 / 手工迁移数据库 | 使用 `manual` 构建标签，默认与 CI 均不编译 |

2026-12-01 在本机（无 MySQL、无 ffmpeg、无 Google key、无 QA 数据集；系统未安装 Chrome，但存在 Edge/Chromium）执行默认层：

```powershell
go test ./... -count=1 -vet=off -p 1
```

结果：退出码 **0**，**28** 个 `ok`、**24** 个 `no test files`、**0** 个 `FAIL`；共 **28** 个 `SKIP`，全部带原因（MySQL 23、数据路径 2、ffmpeg 1、Google key 1、Windows 符号链接权限 1）。`util/chromedp_test.go` 在本机找到 Edge/Chromium 后真实执行：单独运行时 2.23s，全仓运行 `util` 包合计 18.125s（含本包其他用例与浏览器冷启动）。

| 包 | 耗时 |
|---|---:|
| `internal/commandcenter` | 57.348s |
| `util`（含真实浏览器用例） | 18.125s |
| `routers` | 3.308s |
| `split`（`provider_test.go` 跳过、Markdown 用例执行） | 0.615s |
| `object`（数据库用例全部跳过） | 0.556s |
| `storage` | 0.509s |
| `model` | 0.478s |
| `internal/testenv` | 0.393s |
| `benchmark/modelconn` | 0.365s |
| `txt` | 0.351s |
| `audio` | 0.302s |

完整日志：`.tmp-all-tests-default-final4.log`，3,334 bytes，SHA256 `67CEC1ABFB4DB0C72C21E1AF6433A95654B481B0CC54BDE8E653D7ACC565EA87`。

## 5. 复现

```powershell
Set-Location "C:\Users\15073\Desktop\项目\openagent"
$env:Path = "C:\Users\15073\sdk\go\bin;" + $env:Path

# CI 门禁
go test ./... -count=1 -vet=off -tags skipCi -p 1

# 默认层：不带 skipCi，缺依赖时显式跳过
go test ./... -count=1 -vet=off -p 1

# 本次修改的包
go test ./audit ./split -tags skipCi -count=1 -vet=off -v
go test ./internal/testenv ./audio ./object ./txt ./util ./split ./contest ./storage ./model -count=1 -vet=off

# 构建与静态检查
go build ./...
go vet ./internal/testenv ./audio ./audit ./split ./tool/windows_uia
```

## 6. 九条不变量回归矩阵

v38 追加的状态机、幂等、回放和权限回归登记在 [AGENTS.md 状态表](../AGENTS.md) 与本指南 §3.87。下文 28 项为 2026-12-01 的基线。

`internal/commandcenter` 是九条不变量的主要承载体；`routers` 只验证 HTTP 层的 `side_effects:false` 透传，`internal/teamtemplate` 只有一个模板层的环测试。2026-12-01 把 `06-Testing.md` §3 表中列出的 28 个命名测试串成一组执行：

```powershell
Set-Location "C:\Users\15073\Desktop\项目\openagent"
$env:Path = "C:\Users\15073\sdk\go\bin;" + $env:Path
$names = 'TestDifferentMockClaimersCannotBothWin|TestIdempotencyAndLeaseConcurrency|TestMockHarnessCannotGovernOrEscalate|TestWorkspaceIsolationAndRoles|TestPureWorkspaceRolePolicy|TestMockHarnessFailureFixtures|TestTaskDependencyGraphIsCreateOnlyAndAcyclic|TestDependencyCycleRejectedBeforeWrite|TestMockLifecycleAndDependencyRelease|TestRejectedResultDoesNotReleaseDependencies|TestRevokedRoleCannotReplayReceipt|TestDisabledAgentCannotReplayClaim|TestAccessTokenExpiryAndMembershipRevocation|TestWebhookHMACAndCreatorRevocation|TestSubscriptionCursorScopeAndRevocation|TestEventStreamClosesWhenReadPermissionIsRevoked|TestMessagesAreAppendOnlyAndDoNotMutateTasks|TestWebhookGitHubAndProtocolDeliveryIdempotencyAndSecurity|TestA2ACreateTaskIsIdempotentAcrossActors|TestExecutionReplayWhileRunningDoesNotStartTwice|TestHandoffBlocksAutomaticWritesUntilExplicitRelease|TestHandoffRequiresOwnerLeaseAndFreshVersion|TestCancellationCannotBypassHumanHandoff|TestArtifactRevisionPreservesReviewHistoryAndCumulativeBudget|TestArtifactContentCannotFollowAReview|TestReplayHasNoSideEffects|TestReplayDoesNotReExecuteRuntimeWork|TestReplayDoesNotRunProgramsOrWriteFiles'
go test ./internal/commandcenter -count=1 -v -run $names
```

结果：

- 常规：**28/28 PASS**，`ok ... 19.203s`，0 个 `FAIL`。
- `-race`：**28/28 PASS**，`ok ... 41.256s`，无 `DATA RACE`。本机需先设置 `CGO_ENABLED=1`、`CC` 指向 `mingw64-ucrt\bin\gcc.exe`，并把该目录加入 `PATH`。
- 整包回归：`go test ./internal/commandcenter -count=1` → `ok ... 59.579s`。
- CI 同款全仓门禁（`-tags skipCi` + `build.yml` 的 vet 白名单，52 个包）：退出码 0，26 个 `ok`、26 个 `no test files`、0 个 `FAIL`、2 个 `SKIP`（均为 Windows 符号链接权限），共 356 个 `--- PASS`。

证据文件：`.tmp-invariants-final.log`（4,599 bytes，SHA256 `3896FD3114D25CA612421B087CC1656AFACBAD6E7EB897DD1EC8C940C89F0046`）、`.tmp-invariants-race.log`（4,601 bytes，SHA256 `BA18FAC5C02CC61DCFF18962FA65DF25E486640488D02A07142E5140813DA12D`）、`.tmp-ci-gate-invariants.log`（63,264 bytes，SHA256 `433386A095DAA89F690FB826040325885DC14CC97DA5C3169D909172B7FEE936`）。

2026-12-01 晚补测（上述 28 项批次之后）：新增 `webhook_provenance_test.go` 的 `TestWebhookCreatorHostLifecycleAndCreateAdmission`、`TestWebhookHostVerifierRunsOutsideThePooledConnection`、`TestLegacyWebhookWithoutProvenanceFailsClosed`、`TestWebhookProvenanceMigrationBackfillsFromTokenHistory`，专项 4 项 PASS（`ok ... 1.911s`），`internal/commandcenter` 整包 PASS（`ok ... 52.494s`），全仓 `go test ./... -count=1 -vet=off -tags skipCi -p 1` PASS。该补测未重跑 28 项 `-race` 批次，上面的 race 结果仍是补测前快照。

2026-12-01 取消补测：`lifecycle_test.go` 新增 `TestProjectCancelStopsWorkReleasesBudgetAndKeepsAudit`、`TestWorkspaceCancelCascadesOpenProjectsButKeepsArchivedOnes`、`TestCancelAuthorizationAndHTTPContract`、`TestProjectCancelToleratesLegacyTaskWithoutAllocation`、`TestLifecycleCancelledMigrationPreservesTaskGraph`，`cancel_execution_test.go` 新增真实 local 子进程的 `TestProjectCancelStopsRunningExecution`。补丁前生命周期/取消专项 12 项 PASS（`ok ... 5.687s`）。**host allowlist 补丁后**：八个生命周期路由进入 allowlist；`TestHostSessionLifecycleCommandsEndToEnd` 通过 `NewHostHTTPHandler` 走真实会话端到端验证 pause/resume/archive/cancel、非成员拒绝、取消幂等、消息留存与工作区级联，不再只断言 allowlist；`TestCommandCenterHostSessionIntegration` 通过真实 Beego 路由、登录会话和 authz 验证项目/工作区取消、取消后 409 准入与任务级联。**取消轮重跑（host 端到端用例之后）**：`TestCommandCenterHostSessionIntegration` PASS（2.91s，routers 包 8.947s）；8 项取消与 host 路由测试 PASS（`ok ... 3.390s`，其中真实子进程停止 2.18s、host 端到端 0.17s）；`internal/commandcenter` 整包 PASS（`ok ... 60.676s`，覆盖全部生命周期/取消测试）；全仓 `go test ./... -count=1 -vet=off -tags skipCi -p 1` PASS（退出码 0，commandcenter 60.676s、routers 3.318s，本机串行总耗时 181.654s）；`go test -race ./internal/commandcenter ./routers -count=1 -tags skipCi -vet=off` PASS（205.863s / 13.959s，无 race 报告）；前端 43/43 PASS（532.0ms）；`gofmt -l internal/commandcenter` 无输出，`go vet ./internal/commandcenter`、`go build ./internal/commandcenter ./controllers ./routers` 通过。此前 55.284s / 53.175s / 169.128s 是新增 host 端到端用例前的旧结果。该轮 race 覆盖整个 commandcenter 包，不再只是 28 项不变量批次。全仓命令未带 `-v`，因此没有重新统计 `--- PASS` 条数；上文 345/356 是取消轮前的快照，本轮以包级 `ok` 与退出码为准。

2026-12-01 Minor 加固批次：m2 的 `TestEventStreamOriginCheck` 验证直接挂载 `NewHTTPHandler` 时跨源 WebSocket 握手 403、同源可升级；m3 在 `TestHTTPContract` 增加重复 `after`/`limit` 400，并用 `TestDecodeRejectsNullAndEmptyBodies` 覆盖空体/`null`；m4 的 `TestIsUniqueViolationOnlyMatchesUniqueness` 区分 UNIQUE 与 FK/CHECK/NOT NULL；m7 在 `TestExecutionTimeoutBoundRejectsTooLong` 增加 `1<<62` 溢出输入；m10 的 `TestA2ARejectedProjectIsNotPersistedInAudit` 验证被拒 project 不写入审计；m11 的 `TestA2ACreateTaskIsIdempotentAcrossActors` 验证不同 actor 同 key 不冲突。专项 6 项 PASS（3.851s），整包 61.896s，全仓退出码 0（commandcenter 62.176s、routers 9.248s），当时 `-race` PASS（191.894s / 14.031s），前端 43/43（446.85ms）。m5 的取消读回为代码加固，未加断开时序测试。

2026-12-01 Minor 收尾批次：m8 在 `LocalAdapterConfig` 记录 `resolved_root`，`TestAdapterRegistrationValidationAndIsolation` 验证普通目录；符号链接分支 `TestAdapterRejectsSymlinkedRootAndEscapingProgram` 在本机因 Windows 权限 SKIP。m9 的 `TestWebhookDeliveryRetryRearmsAndLateFinishCannotOverwrite` 验证失败重试清空旧 `action/target_id/response`、旧响应，且延迟 finish 不覆盖终态；生产代码行为在 M4 已存在。m17 的 `TestParseWebhookRejectsUnknownGitHubEvent` 验证未知 GitHub 事件在解析前拒绝。m18 的 `TestArtifactContentCannotFollowCancellation` 验证取消后新 attach 返回 `ErrLifecycle` 且无内容行。m19 的 `TestAdapterHealthFailsWhenProgramRemoved` 验证 viewer 只看到 `unhealthy`、`health_detail` 为空。m20 的 `TestValidTextRejectsControlCharacters`、`TestCreateTaskRejectsControlCharacters`、`TestStoreTaskDistinguishesMissingRowFromVersionConflict` 覆盖控制字符与 404/409 区分。专项 8 项 PASS（4.365s），整包 63.110s，routers 9.074s，全仓退出码 0（commandcenter 57.483s、routers 3.316s）。`-race` 分两包重跑：commandcenter PASS（170.527s）、routers PASS（7.536s）；此前一次合并命令跑满 11 分钟被默认超时杀掉，未复现。
2026-12-01 Minor 复核批次：`TestReplayStatesAndTaskGraphAreBoundedAndPaginated` 验证 `MaxReplayStates` 截断/`next_state_after` 与 `TaskGraphPage` 两页推进；`TestExecutionsPagePaginatesAndValidatesCursor` 单跑 PASS（4.665s），覆盖 store 两页、缺失游标 404、非法 limit，并通过真实 `NewHTTPHandler` 断言 `ExecutionPage{executions,next_after,truncated}` 信封。m6 改造后重跑：`internal/commandcenter` 整包 PASS（60.245s），`routers` PASS（8.858s），全仓 `go test ./... -count=1 -vet=off -tags skipCi -p 1` 退出码 0（commandcenter 57.487s、routers 3.269s），`go vet ./internal/commandcenter` 与 `go build ./internal/commandcenter ./controllers ./routers` 通过。`-race` 分两包重跑（本机需 `CGO_ENABLED=1` 并把 `C:\msys64\ucrt64\bin` 加入 PATH）：commandcenter PASS（172.249s）、routers PASS（12.954s）。前端测试增至 46 项，`a successful rotation immediately revokes the old row and shows its grace deadline` 覆盖轮换旧 token 状态，`event validation rejects malformed event protocol, type, task_id or state` 覆盖事件信封；`tsc --noEmit` 通过。TypeScript SDK 22/22、Python SDK 31/31，覆盖 501 不重试、4 MiB 响应上限、userinfo/非 loopback http 拒绝；Go `TestClientRejectsUnsafeURLsAndOversizedResponses` PASS。20 项 Minor 全部关闭。
2026-12-01 M9 审计保留（schema v21）：`TestAuditRetentionArchivesOldCallsAndPrunesTokens` PASS（0.17s），覆盖 180 天热表归档、1000 行分批、365 天 token 元数据清理、热审计引用 token 保留、归档 `token_hint` 与二次执行幂等；`TestAuditRetentionSchemaMigratesFromVersion20` PASS（0.11s），覆盖 v20→v21 只建归档表、原有 `cc_mcp_call` 行不移动不删除；`TestAccessTokenHistoryPruningKeepsCurrentAndAudited` PASS（1.12s），覆盖 365 天内已撤销 token 不因条数被删。schema 版本断言统一改为 21。M9 最终回归：全仓 `go test ./... -count=1 -vet=off -tags skipCi -p 1` 退出码 0（commandcenter 59.314s、routers 9.040s），`go vet ./internal/commandcenter` 与 `go build ./internal/commandcenter ./controllers ./routers` 通过；`-race` 分两包 PASS（commandcenter 224.783s、routers 13.291s，本机 `CGO_ENABLED=1` 且 PATH 加 `C:\msys64\ucrt64\bin`）；前端 52/52 PASS（996.8ms），`tsc --noEmit` 通过；TypeScript SDK 22/22、Python SDK 31/31。

| 不变量 | 代表性命名测试 | 本轮 |
|---|---|---|
| 不能被重复有效认领 | `TestDifferentMockClaimersCannotBothWin`、`TestIdempotencyAndLeaseConcurrency`、`TestMockHarnessFailureFixtures/concurrent_claims` | PASS |
| Agent 不能自行提升权限 | `TestMockHarnessCannotGovernOrEscalate`、`TestWorkspaceIsolationAndRoles`、`TestPureWorkspaceRolePolicy` | PASS |
| 依赖图不能有环 | `TestTaskDependencyGraphIsCreateOnlyAndAcyclic`、`TestDependencyCycleRejectedBeforeWrite`、`TestMockLifecycleAndDependencyRelease` | PASS（结构性 + 写入前环检测） |
| 未满足强制验收不得完成 | `TestMockHarnessFailureFixtures/false_completion`、`TestRejectedResultDoesNotReleaseDependencies` | PASS（review gate） |
| 撤权后不能做新的敏感操作 | `TestRevokedRoleCannotReplayReceipt`、`TestAccessTokenExpiryAndMembershipRevocation`、`TestWebhookHMACAndCreatorRevocation`、`TestWebhookCreatorHostLifecycleAndCreateAdmission`、`TestEventStreamClosesWhenReadPermissionIsRevoked` | PASS |
| 重复消息不产生重复副作用 | `TestMessagesAreAppendOnlyAndDoNotMutateTasks`、`TestWebhookGitHubAndProtocolDeliveryIdempotencyAndSecurity`、`TestA2ACreateTaskIsIdempotentAcrossActors` | PASS |
| 人工接管与自动写入不能同时 | `TestHandoffBlocksAutomaticWritesUntilExplicitRelease`、`TestCancellationCannotBypassHumanHandoff` | PASS |
| 成果变更后旧审查不能继续有效 | `TestArtifactRevisionPreservesReviewHistoryAndCumulativeBudget`、`TestArtifactContentCannotFollowAReview` | PASS |
| 回放不得执行命令/改文件/触发 Webhook | `TestReplayHasNoSideEffects`、`TestReplayDoesNotReExecuteRuntimeWork`、`TestReplayDoesNotRunProgramsOrWriteFiles` | PASS（含文件级观测） |

限制说明：

- 依赖图现在有写入前的显式检测：`CreateTask` 在插入任务与边之前，把“已存边 + 本次写入边”的并集做全图 DFS（`store.go:609-620`、`dependencyCycle` `store.go:874`），命中环返回 `ErrInvalid`。因为 API 只能创建任务、边不可变，正常路径永远走不到这个分支；它是为“数据库里已经有环”（历史数据、手工修复）准备的，行为是 fail-closed：环存在期间该项目拒绝任何新建，删掉坏边后恢复。测试用一条直接写库的反向边验证了拒绝、无残留和恢复三段。
- 独立验收器已在 schema v22 实现并由 FR-031 的命名测试覆盖；剩余限制是验收器目前支持声明式内容/证据规则和工作区白名单 AdapterCheck，不等于任意测试框架或生产级隔离执行环境。
- `replay.go` 不含 `os/exec`、`net/http`、`os.` 调用；回放测试覆盖所有表行数、任务图、真实执行行不变，并用“程序每次运行向工作区文件追加一行”的文件级观测证明回放没有再次执行命令。外部 Webhook 仍只能靠“回放不产生事件、投递记录行数不变”间接证明：仓库内的 Store 没有出站发送器，做不了网络级断言。
- 这 28 个测试只覆盖九条不变量，不代表 52 个包、默认层 28 个 `SKIP` 或真实 SSH/浏览器/SDK 集成已验证。
