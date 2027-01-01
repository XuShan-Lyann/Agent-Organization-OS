# 发布决策与外部环境验收手册

> 状态为**拟定方案 / 待外部环境验收**。截至 2026-12-31，`853e8517` 的五条工作流和三份原始 ZIP 已有历史核验记录。`96dc9902` 的 Build 失败，v43（`9bab0051`）与 v44（`4b73d41a`）的本地验证单独记录。详见[版本与验证范围](../08-Implementation-Status.md#3112-版本与验证范围)。以下各项对应[路线图](../ROADMAP.md#near-term-release-gates)中仍需外部条件的验收。

## 1. 真实运行时安全隔离（Gate #7）

### 仓库内已落地（源码、本地与 Linux CI 实测级）
- 进程级隔离：`runtime_home` 隔离 `HOME`/`USERPROFILE`/`CODEX_HOME`/`XDG_*`/`APPDATA`，工作区与命令行参数路径拒绝凭证目录，已知凭证与 OpenSSH 用户证书自动脱敏。
- schema v38 OS 生命周期锁与终止确认栅栏：`SubmitResult`/`Review`/`RequestRevision`/`VerifyTask` 统一接入 `requireTaskExecutionIdle` 与事务内 `transitionWithLocalRecovery`，历史 v36/v37 容器误标通过 v38 迁移收敛回未确认。
- OS 用户、容器与 SSH 强隔离（`internal/commandcenter/isolationtest`，已于 `Command Center Linux isolation` CI 真机通过，0 skip）：
  - `os_user` 模式强制 `RunAsUID > 0`、`RunAsGID > 0`，Unix 下调用 `setgroups(0, NULL)` 清除继承附加组；Windows 等不支持平台 fail-closed 返回 `ErrUnsupported`。
  - `container` 模式强制 `ReadOnlyRootFS: true`、`DropAllCapabilities: true`、`--pids-limit=256`、`--cpus` 与命名 `rm -f` 清理及二次 `CancelExecution` `confirmContainerTermination` 核验。
  - SSH 配置强制 `HostKeySHA256` 钉扎、拒绝高权限账号，并支持 OpenSSH 用户证书认证与二次 `CancelExecution` `confirmSSHTermination`（`SIGKILL -pgid`、`kill -0`、随机挑战码）。

### 仍需在目标宿主机/容器环境完成的外部验收
1. **独立低权限 OS 用户与只读容器端到端验收**（Linux 宿主机）：使用非特权 UID/GID 与真实只读容器运行时执行受限 CLI，验证工作区外只读/不可访问、进程树内存/CPU 限制与取消信号终止。
2. **真实人工登录恢复演练**：在 `auth_required` 触发后由人工在终端完成登录，确认平台不代存明文登录态、不自动驱动登录流程。
3. **锁定版本兼容性长期验证**：针对目标真实 CLI 二进制验证 `LockedVersion` 探测、结构化输出格式漂移 fail-closed 及订阅配额恢复。
4. **真实生产 SSH 主机联调**：在受控测试 SSH 宿主机验证密钥引用解析、非特权账号执行、在途取消与审计输出脱敏。

> 在上述 4 项真实环境验收通过前，**不开放真实 CLI 登录态与生产 SSH 主机**。

## 2. 外部联调部署验证（Gate #3、Gate #5）

### 仓库内已落地（回环跨进程级）
- `TestOutOfProcessOTLPCollectorInterop`：本地回环跨进程 OTLP HTTP/JSON collector 接收验证。
- `TestOutOfProcessRemoteConnectorInterop`：本地回环跨进程 HTTPS + TLS SPKI SHA-256 钉扎 + Bearer 密钥引用联调验证。

### 仍需在外部部署环境完成的验收
1. **真实外部 OTLP Collector 部署验证**：将 Command Center 导出端点指向独立部署的 OTLP Collector，验证 trace/span/metrics 完整入库且不含未脱敏凭证。
2. **真实第三方 Connector 部署验证**：在独立主机部署 `sdk/adapter/cmd/cc-connector` 或第三方兼容 Connector，验证 TLS SPKI SHA-256 钉扎、能力清单一致性校验、执行取消与断线重连恢复。

## 3. Web/PWA 与原生端壳交付边界（Gate #1）

| 端 | 仓库位置 | 当前状态 | 交付边界 |
|---|---|---|---|
| Web / PWA | `web/` | 核心面板已接入浏览器矩阵 | **首版主交付面**，提供管理与协作 UI；继续关闭真机与屏幕阅读器可访问性验收（Gate #2）。 |
| 原生桌面端 | `clients/desktop/`、`cmd/cc-desktop/` | 零依赖 Go 原生桌面宿主已按 [ADR-0037](adr/0037-desktop-client-architecture.md) 落地（[桌面端使用说明](../cmd/cc-desktop/README.md)） | 提供三栏 Orca 风格 ADE 工作台、只读 Git 工作树/差异检视器、隔离式任务群聊、执行停止/终止重确认、已校验只读产物预览、修订/转派/跨 Harness 交接、多连接配置管理（含设备注销与跨配置凭据隔离）、零依赖 Windows DPAPI / macOS Keychain / Linux Secret Service（带 `0600` AES-256-GCM 回退）、单实例守护（`0600` `instance.json`）、安全深链 `open`/`stop`、用户目录原子 `install`/`uninstall`、确定性无签名多平台打包（`.zip`/`.tar.gz` + `SHA256SUMS`），以及无障碍语义/键盘焦点加固与真实 Edge/Chromium 渲染验收套件（`TestDesktopWorkbenchRenderedAndAccessibilityInBrowser`）；仅复用 `/v1/` API、权限模型与受控 `ccctl` 诊断桥（不实现独立编排或状态机）；跨 OS 代码签名/公证、自动更新分发、真机 Keychain / Secret Service 守护进程联调及物理辅助屏幕阅读器验收仍属外部发布门禁。 |
| 原生移动壳 | `clients/mobile/` | 零依赖 TS 骨架、单测与类型检查通过 | 仅负责 `platform: "mobile"` 设备注册、前台指针轮询、安全相对深链接路由与幂等确认，**不缓存正文/成果字节**；iOS/Android 原生壳签名分发作为后续原生交付阶段。 |

## 4. SDK 与 Go Module 正式发布计划（Gate #6）

发布前核对同一候选 SHA 的五条工作流。

- [Build](../.github/workflows/build.yml) 含 Linux `-race`、Windows smoke 与 Go-Linter。
- [SDK 一致性](../.github/workflows/sdk-conformance.yml)、[浏览器验收](../.github/workflows/command-center-browser.yml)、[Linux 隔离](../.github/workflows/command-center-linux-isolation.yml)和[依赖审计](../.github/workflows/dependency-audit.yml)分别核验。

按 [测试指南](testing.md) §3.98 的历史案例核对 `openagent.release-metadata/v3`、`openagent.release-evidence/v2` 和三份原始 ZIP。通过仓库门禁后，正式发包仍需单独决定。

1. **TypeScript SDK（`@openagent/command-center-sdk`）**
   - 位置：`sdk/typescript/`（当前版本 `0.1.0`，Apache-2.0，`private: true`，零外部依赖）。
   - 发布前门禁：`npm test`、`npm run typecheck`、`npm run test:package`（离线 tarball 安装与 ESM/DTS 校验）及 `sdk/conformance/runner` 8/8 场景通过。
   - 发布动作：由维护者移除 `package.json` 的 `"private": true`，打版本 tag 并执行受保护的 `npm publish`。
2. **Python SDK（`openagent-command-center`）**
   - 位置：`sdk/python/`（当前版本 `0.1.0`，Apache-2.0，Python `>=3.9`，零外部依赖）。
   - 发布前门禁：Python 3.9 / 3.12 / 3.14 单元测试、wheel 构建与独立虚拟环境离线消费测试及 `sdk/conformance/runner` 8/8 场景通过。
   - 发布动作：通过 GitHub Actions OIDC Trusted Publisher（或维护者凭据）将已验证的 wheel/sdist 上传至 PyPI。
3. **Go Module & Adapter SDK（`github.com/the-open-agent/openagent`、`sdk/adapter/`）**
   - 发布前门禁：全仓 `go vet` / `go test -tags skipCi`、Linux `-race` 28 项核心用例通过、`TestExternalGoAdapterConsumerBuildsOffline` 无网离线消费者构建通过。
   - 发布动作：在目标发布分支打签名语义化版本 tag（如 `v0.1.0`）并触发模块代理索引。
