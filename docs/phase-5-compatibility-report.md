# Phase 5 兼容性报告

- 日期：2026-12-01
- 范围：Command Center 阶段 5（三端共享权限/API、移动注意力、跨设备投递、远程连接器、回放与可观测导出）
- 结论：**有条件通过**。协议与服务端兼容性已验证；Web 工作台通过自动化契约与构建验证；桌面/移动原生壳层不在本仓库交付范围内，其接入面（REST、只读注意力、投递指针）已验证，但未做真机壳层验收。

## 1. 验证环境

| 项 | 值 |
| --- | --- |
| 服务端 | Go 1.27.4，Windows 10/11 x64 |
| 客户端构建 | Node v22.23.2，Vite + React + TypeScript |
| 数据库 | SQLite，schema `user_version = 17` |
| 宿主 | beego 路由 `/api/command-center`，真实会话中间件 |
| 测试方式 | Go 单元/契约/宿主集成、Node 契约测试、SDK 测试、静态构建 |

> 本报告是阶段 5 的验收快照。之后 FR-001 生命周期改动把 schema 提升到 v18，Webhook 创建者 provenance 提升到 v19，取消语义与 lifecycle CHECK 重建又提升到 v20，M9 审计保留策略提升到 v21，FR-031 独立验收器提升到 v22（并补齐 FR-034 三层事实模型、Web 无障碍/SSR 契约加固，以及跨进程 Remote Connector `TestOutOfProcessRemoteConnectorInterop` 与跨进程 OTLP Collector `TestOutOfProcessOTLPCollectorInterop` 互操作验证），随后 v23 增加可控重试与人工转派、v24 增加 CLI 契约与订阅配额；本表旧时点的 `user_version = 17` 仅指 12-01 阶段 5 基线，当前实现状态以 `08-Implementation-Status.md` 为准。

## 2. 三端能力矩阵

| 能力 | Web 工作台 | 桌面壳（约定） | 移动端（约定） | 结论 |
| --- | --- | --- | --- | --- |
| 身份与工作区权限 | 登录会话 + 工作区角色 | 复用同一会话，不新增凭据 | 复用同一会话，不新增凭据 | 通过：设备只是路由目标，不能提权 |
| 项目/任务读取 | REST + WebSocket | 同一 REST | 同一 REST | 通过：契约测试覆盖 |
| 人工审批/接管/重试 | 有，版本化 + 幂等键 | 允许，同一接口 | 允许，同一接口 | 通过：越权与版本冲突均拒绝 |
| 聚合注意力 | 有，`/attention` | 同一投影 | 同一投影，默认 50 条 | 通过：MCP/A2A/Store 三面逐字段一致 |
| 跨设备投递 | 有，设备注册/撤销/轮询/确认 | 同一接口 | 同一接口，内容免费指针 | 通过：不携带正文/验收/artifact |
| 独立编排 | 无 | 不允许 | 不允许 | 通过：移动端只读聚合，动作回原任务 |
| 回放 | 有，零副作用 | 同一接口 | 同一接口 | 通过：`side_effects=false` 强校验 |
| 可观测导出 | 有，trace/metrics | 同一接口 | 可选 | 通过：只读、项目隔离 |
| 远程连接器 | 服务端执行面 | 服务端执行面 | 服务端执行面 | 通过：pin + 双向签名 + 断线恢复 |

## 3. 兼容性证据

### 3.1 协议一致性

- `TestAttentionTransportSurfacesAgree`：同一项目下 MCP `attention.get`、A2A `GET /v1/a2a/projects/{project}/attention` 与 Store 投影逐字段一致。
- `TestDeliveryPointersAgreeWithAttentionAcrossSurfaces`：设备投递的每个指针与 attention 的 task/version/action/updated_at 完全一致，计数与截断标志一致。
- `TestRemoteAdapterHealthNegotiation`：远程连接器 manifest 的协议版本、适配器版本、能力与程序 allowlist 必须完全匹配，否则 unhealthy。
- `TestRemoteExecutionSuccessIdempotencyAndRecovery`：同一 execution id 重放不重复执行；POST 响应丢失后通过 GET 恢复终态。

### 3.2 权限与隔离

- `TestDeviceRegistrationOwnershipAndRevocation`：设备绑定 actor 与 workspace，他人不能抢占、撤销或读取；撤销后投递 403；每 actor 上限 20。
- `TestDeliveryPointersFanInAndAcknowledgement`：跨项目聚合、muted 项目跳过、确认幂等、30 天过期后重新提醒。
- 宿主集成覆盖：viewer 访问他人设备 403、已撤销设备重注册 400、非法 query 400、空确认 400。
- 远程连接器：TLS SPKI pin、证书有效期、HMAC 请求/响应签名、nonce 回显、512 KiB 响应上限、凭据每次解析且长度下限 16 字节。

### 3.3 构建与前端

- Web 契约测试：43/43 通过（模型、REST 客户端、注意力、设备/投递、形状校验）。
- Web 应用测试：6/6 通过。
- `vite build`：通过（24.20s；CommandCenterPage chunk 136.13 kB / gzip 40.09 kB，含设置页 Devices and delivery 面板）。
- SDK：TypeScript 19/19，Python 28/28；TypeScript `tsc --noEmit` 通过。
- Go：`go build ./internal/commandcenter`、`go vet` 通过；宿主集成 `TestCommandCenterHostSessionIntegration` 通过（8.694s）。

2026-12-02 增量：注意力、设备投递、回放与可观测性面板补齐语义标题层级、装饰图标隐藏及无障碍加载反馈，并避免设备初次加载/失败时误显示空列表。`web/tests/command-center-a11y.test.mjs` 新增命名回归，前端 60/60 PASS、TypeScript、ESLint 与生产构建通过。这是源码契约证据，尚未完成真实浏览器/屏幕阅读器或真机验收；见 `docs/testing.md` §3.7。

2026-12-04 门禁更新：目标分支的 Chromium 三视口任务已有成功记录（`92771bb5`，run `47283958098`）；Linux `-race` 与 SDK 的首次全绿在另一提交 `b88b934a`。两独立验收工作流现取消 push/PR 路径过滤，保留手动执行，专项 14/14、全前端 86/86 通过（`docs/testing.md` §3.34–3.35）。未取得新候选同 SHA 的远程证据，未完成真机及辅助技术验收。

2026-12-04 设备面板增量：设备与投递读取按工作区、有效设备和独立代次隔离，加载、失败、成功空集合和非空集合分别反馈，当前工作树前端 91/91 通过（包含同期只读诊断改动）。双设备切换、确认控件和布局已纳入 390/768/1280 Chromium 真实渲染测试；本机 fixture 与预检完成并启动浏览器，但三个视口在导航/初始化阶段 FAIL，未取得新的 DOM 渲染证据（`docs/testing.md` §3.37）。

2026-12-04 远程复核：目标 `main` 候选 `a329f7d4` 的浏览器 run `47333365076` 三视口（含双设备切换）全部 PASS，且 Build/Linux `-race`、SDK 与依赖审计同 SHA 全绿。重新取得的官方元数据、实际 runner JSON 事件均经本地对账/原有解析器验证（`docs/testing.md` §3.38–3.39）；之后的本地改动仍待新候选 CI，真机及辅助技术不以模拟视口替代。

## 4. 未覆盖与风险

| 项 | 状态 | 影响 | 处置 |
| --- | --- | --- | --- |
| 桌面原生壳 | 未交付 | 无法声明桌面安装包兼容 | 接入面已稳定；壳层需单独做签名、自动更新与代理配置验收 |
| 移动原生壳/PWA 安装 | 未交付 | 无真机通知、后台唤醒证据 | 当前投递为拉取式指针；推送通道需另行评估 |
| 真机响应式渲染 | 已建立 `TestCommandCenterResponsivePanelsInBrowser` 390/768/1280 CSS 像素矩阵，前端合成 API 契约已通过；本机 Chromium 导航仍有失败，目标分支 `a329f7d4` 的同 SHA Chromium 渲染和具名事件复验已通过（见 §3.3 更新） | 缺少后续候选、屏幕阅读器及实体设备验收证据 | 每个后续候选核对 CI，再做实体设备与辅助技术验收 |
| 远程连接器跨进程互操作 | 已补 `sdk/adapter/cmd/cc-connector` 与 `TestOutOfProcessRemoteConnectorInterop` | 覆盖真实 OS 进程 TLS/SPKI pin、HMAC 与脱敏回传 | 生产上线前仍需对真实第三方环境做一次联调 |
| SSH 真实主机 | 单测/契约覆盖，未连真实跳板 | 环境差异风险 | 发布前在目标发行版做一次握手与命令回读 |
| 并发/竞态 | CI `.github/workflows/build.yml` 已配置 `go test -race ./internal/commandcenter`，目标分支首次全绿见 §3.3 更新 | 本机 Windows 全包曾受 TSan 地址映射限制，定向与 `routers` 通过 | 新候选仍需 Linux `-race` 门禁通过 |

## 5. 发布建议

1. 允许以 **Web + API** 形态进入阶段 5 验收；三端共享权限与只读移动聚合已满足。
2. 桌面/移动壳层发布前，必须补齐真机渲染、后台投递与撤销链路验收，并附截图/录屏证据。
3. 远程连接器上线前，至少完成一次非 httptest 的对端互操作，并验证证书轮换与 token 轮换。
4. 将 `go test -race ./internal/commandcenter` 与前端视口矩阵纳入发布门禁。

## 6. 复现命令

```powershell
$env:Path = "C:\Users\15073\sdk\go\bin;" + $env:Path
go test ./internal/commandcenter -run 'TestAttention|TestDelivery|TestDevice|TestRemote' -count=1 -vet=off
go test ./routers -run TestCommandCenterHostSessionIntegration -count=1 -vet=off
cd web
node --experimental-strip-types --test tests/command-center.test.mjs tests/command-center-app.test.mjs
```
