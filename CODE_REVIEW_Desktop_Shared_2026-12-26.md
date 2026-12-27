# OpenAgent 桌面宿主与共享客户端代码审查报告

日期：2026-12-26  
基线：`564e3480334aaed92951f5e06d402269a305cec67ec2c6275e62b7b6588574d5`  
本地分支：`review/code-quality-2026-12-26`

## 结论

本轮审查以近期新增的桌面宿主、共享 Surface Client、事件流及其调用链为重点，并对全仓执行自动回归。确认的 7 类问题均已修复；合法业务请求、状态转移、审批治理、密钥引用和客户端 API 保持不变。非法输入现在会更早、更明确地失败。

未修改后端任务状态机、审批/角色/租户规则、ADR、治理文档或生产密钥。未向远端提交、推送或合并。

## 审查范围与方法

- 人工审查：`cmd/cc-desktop`、`clients/shared/src`，以及桌面/移动端与真实 Command Center 的契约调用链。
- 边界重点：路径与 URL、JSON 严格解码、WebSocket 帧、游标与代际、超时/取消、响应大小、并发资源、进程回收。
- 自动验证：全仓 Go 测试、vet、build、目标包 race、TypeScript 类型检查、共享/桌面/移动端测试、真实 loopback 契约。
- 优化证明：同一测量脚本分别在原始提交与修复代码上运行，比较确定性读取量，而非只比较单次耗时。

## 已确认问题与修复

| 编号 | 严重度 | 问题 | 修复与边界证据 |
| --- | --- | --- | --- |
| CC-01 | 高 | 共享客户端先执行 `Response.text()`，再检查 4 MiB 上限；超大响应仍被完整读取，且不会主动取消 | 改为 Content-Length 预检与流式累计上限；超限取消 body。新增无 Content-Length、声明超限、UTF-8 分块和原有限额测试 |
| CC-02 | 高 | 切换到无默认项目的 Profile 时，旧 watcher 继续运行；旧连接还可能写入新 Profile 的游标、状态和通知 | 增加 stream generation 与关闭状态；成功切换时作废旧代际并取消旧连接；无项目时回到 `idle`；旧代际无法更新共享状态 |
| CC-03 | 高 | Go watcher 会跳过畸形 JSON，接受缺版本、错项目、游标不一致的帧；没有帧大小、ready 和 idle 上限 | 新增严格协议解析器；限制 64 KiB、10 秒 ready、45 秒 idle；校验首帧 ready、版本、项目、事件字段、sequence/cursor 与心跳游标 |
| CC-04 | 中 | `/api/deliveries/poll` 忽略 JSON 解码错误，畸形 body 被当成默认参数并触发上游请求 | 改为严格解码失败即 HTTP 400；原有缺省/越界 limit 回落到 20 的合法行为不变 |
| CC-05 | 中 | `SurfaceClient` 直接接受带 query 或 fragment 的 `baseUrl`，与文档及 Go/桌面校验不一致，可能拼接错误 URL | 在共享入口统一拒绝 query/fragment；原有 HTTPS、loopback HTTP 和凭据拒绝规则不变 |
| CC-06 | 中 | `NaN`、Infinity、负数或小数重连/超时/去重参数可导致意外无限重连、立即超时或去重缓存失去上限 | 在启动前 fail fast；`streamRetryDelayMs` 对非法辅助输入也保证有限结果；所有合法配置行为不变 |
| CC-07 | 低 | 本地 HTTP 服务缺少慢请求资源边界；浏览器子进程启动后没有回收 | 增加 read-header/read/write/idle 超时和 16 KiB 头部上限；浏览器进程启动后异步 `Wait`，不阻塞本地服务 |

## 业务逻辑一致性证明

1. **原测试未放宽**：现有 Go/TypeScript 测试均保留，只增加回归断言和测量脚本。
2. **精确请求契约**：既有桌面与共享客户端测试继续验证原方法、路径、Authorization/Cookie/Organization/CSRF、Idempotency-Key、查询参数和请求体。
3. **端到端状态机**：桌面 E2E 继续覆盖 vault、Profile、注册、ready/event、推送去重、确认、治理 triage、撤销、密钥轮换和明文扫描。
4. **流语义**：最后游标恢复、事件去重、指数退避、1008 永久停止、协议错误停止、token 轮换均通过原测试。
5. **真实契约**：桌面与移动共享 Surface Client 的真实 loopback 共 7 个场景通过，`secret_leaks=0`。
6. **文本等价**：新增多分块 UTF-8 JSON 测试，证明流式读取不会改变中文或跨 chunk emoji 的解析结果。
7. **变更隔离**：没有修改服务端状态机、角色、审批、成本或治理持久化代码。

有意变化的仅是非法输入行为：畸形 poll JSON、带 query/fragment 的 baseUrl、非法流控制参数及不合规 WebSocket 帧现在会被拒绝。

## 优化量化

测量负载：2 倍响应上限，即 8 MiB；每块 64 KiB；不发送 Content-Length。两种实现都必须返回 `response_too_large`。

| 指标 | 原始提交 | 优化后 | 变化 |
| --- | ---: | ---: | ---: |
| 测试源流读取/预取字节 | 8,388,608（8 MiB） | 4,325,376（4.125 MiB） | 减少 48.4375% |
| `pull` 次数 | 129 | 66 | 减少 63 次 |
| 超限取消次数 | 0 | 1 | 现在主动取消 |
| 渐近读取量 | 随完整响应 O(n) 增长 | O(4 MiB 上限 + 固定 chunk) | 不再随恶意响应总长增长 |

`pull` 包含 ReadableStream 的预取，因此优化后数值包含上限之外的固定小块；这不是放宽 4 MiB 业务上限。正常响应的解析和错误语义由完整测试矩阵验证。

复现命令：

```bash
node --experimental-strip-types clients/shared/tests/response-cap.measure.mjs
```

同一脚本已在原始提交的独立工作树中执行；临时工作树已清理。

## 最终验证矩阵

| 检查 | 结果 |
| --- | --- |
| `go test -vet=off ./... -tags skipCi -count=1 -p 1` | 全仓通过；修改前后均通过 |
| `go vet -tags skipCi ./...` | 通过 |
| `go build ./...` | 通过 |
| `go test -race -vet=off ./cmd/cc-desktop ./clients/conformance -tags skipCi -count=1 -p 1` | 两包通过 |
| `go test -vet=off ./clients/conformance -count=1 -v -p 1` | 真实 loopback 7 场景通过，0 密钥泄漏 |
| shared / desktop / mobile `npm test` | 10 / 6 / 3 个测试全部通过 |
| TypeScript 5.7.2 `--noEmit`：shared / desktop / mobile | 全部通过；未新增项目依赖 |
| `git diff --check` | 通过 |

## 修复前后的最小复现

- Go 畸形 poll：修复前 HTTP 200，修复后 HTTP 400。
- 无项目 Profile 切换：修复前 `cancelled=false, status="ready"`，修复后旧 watcher 被取消且状态为 `idle`。
- 超大共享响应：修复前不取消，修复后取消并停止全量读取。
- 带 query/fragment 的 baseUrl：修复前不抛错，修复后在构造阶段拒绝。
- 非法流控制参数：修复前不抛错，修复后在启动前拒绝。

## 变更文件

- `cmd/cc-desktop/main.go`
- `cmd/cc-desktop/window.go`
- `cmd/cc-desktop/stream.go`（新增）
- `cmd/cc-desktop/main_test.go`
- `cmd/cc-desktop/stream_test.go`（新增）
- `clients/shared/src/surface-client.ts`
- `clients/shared/src/event-stream.ts`
- `clients/shared/tests/shared-surface.test.mjs`
- `clients/shared/tests/response-cap.measure.mjs`（新增）
- `CODE_REVIEW_Desktop_Shared_2026-12-26.md`（本报告）

## 验收边界

本轮没有启动真实浏览器 GUI、移动真机，也没有手工验收 macOS Keychain、Linux Secret Service 或混合本地/远程浏览器拓扑。发布前仍应按目标平台矩阵执行这些环境验收。本报告不是对所有历史模块的形式化安全证明；其结论由上述人工审查范围与自动测试证据支持。
