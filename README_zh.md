<div align="center">

<img src="https://cdn.openagentai.org/img/openagent-logo_1900x450.png" alt="OpenAgent" width="480">

<br/>
<br/>

**基于 LLM、RAG 和 Agent 循环的下一代个人 AI 助手 — 单一二进制文件，无需安装**

*支持计算机操控、浏览器操控和编程 Agent*

<br/>

[![Build](https://github.com/the-open-agent/openagent/workflows/Build/badge.svg?style=flat-square)](https://github.com/the-open-agent/openagent/actions/workflows/build.yml)
[![Release](https://img.shields.io/github/v/release/the-open-agent/openagent?style=flat-square&color=4f46e5)](https://github.com/the-open-agent/openagent/releases/latest)
[![Docker Pulls](https://img.shields.io/docker/pulls/casbin/openagent?style=flat-square&color=0ea5e9)](https://hub.docker.com/r/casbin/openagent)
[![Go Report](https://goreportcard.com/badge/github.com/the-open-agent/openagent?style=flat-square)](https://goreportcard.com/report/github.com/the-open-agent/openagent)
[![License](https://img.shields.io/github/license/the-open-agent/openagent?style=flat-square&color=22c55e)](https://github.com/the-open-agent/openagent/blob/master/LICENSE)
[![Discord](https://img.shields.io/discord/1022748306096537660?logo=discord&label=discord&color=5865F2&style=flat-square)](https://discord.gg/5rPsrAzK7S)

<br/>

<a href="https://trendshift.io/repositories/26577" target="_blank"><img src="https://trendshift.io/api/badge/repositories/26577" alt="the-open-agent%2Fopenagent | Trendshift" style="width: 250px; height: 55px;" width="250" height="55"/></a>

<br/>

[**在线演示**](https://demo.openagentai.org) · [**试用场**](https://try.openagentai.org) · [**文档**](https://www.openagentai.org) · [**Discord**](https://discord.gg/5rPsrAzK7S)

</div>

---

[English](./README.md) | 中文

---

## 本 Fork 的研究方向：Agent Organization OS

项目目标不仅是多 Agent 工作台，而是让协作责任、可恢复交付和组织改进建立在可验证证据及人工授权之上。要证明的是故障场景下是否减少错误验收、重复返工与人工协调，而非终端或连接器数量更多。

目前已有任务 DAG/条件门（v27–v28）、协作轮数硬上限（v29）、动态角色模型（v30）、租约、人工审批、成果版本、独立验收、三层事实、运行时绑定/切换（v26），以及**增量 A 只读契约与证据诊断、增量 C Git 文件范围与版本诊断、增量 D 只读能力统计与合成质量门对照实验**（零写面变更，见 `08-Implementation-Status.md` §3.30–3.36）。C 对照已提供的快照与任务/审查事实，不采集真实仓库或判定合并安全；D 输出持久化证据覆盖、来源及样本不足提示，通过合成实验研究验收质量与资源权衡，不生成模型排名或生产性能结论。当前仍以近端发布门禁收口优先，增量 B 待确认 §8 交接/断点规则；新契约/交接/组织学习**写面**仍属拟定方向。详见 [创新与模块复用调研](docs/innovation-reuse-study.md)、[实现状态](08-Implementation-Status.md) 和 [路线图](ROADMAP.md)。上方品牌、发布徽章与在线演示属于上游 OpenAgent，并非本 Fork 的生产发布证明。

## 什么是 OpenAgent？

OpenAgent 是一个开源个人 AI 助手，将强大的大语言模型、私有知识库和自主 Agent 循环融为一体，形成可自托管的一站式平台。你可以接入任意模型提供商、从文档构建 RAG 知识库，并让 Agent 代替你浏览网页、执行代码、调用任何兼容 MCP 的工具。

<div align="center">
<br/>

|                                               使用量统计                                                |                                                 活动监控                                                  |
|:------------------------------------------------------------------------------------------------------------:|:--------------------------------------------------------------------------------------------------------------------:|
| ![使用量统计](https://raw.githubusercontent.com/the-open-agent/static/master/img/screenshot-usages.png) | ![活动监控](https://raw.githubusercontent.com/the-open-agent/static/master/img/screenshot-activities.png) |
|                                             **工具管理**                                              |                                                  **详细日志**                                                   |
| ![工具管理](https://raw.githubusercontent.com/the-open-agent/static/master/img/screenshot-tools.png)  |       ![详细日志](https://raw.githubusercontent.com/the-open-agent/static/master/img/screenshot-logs.png)       |

<br/>
</div>

---

## 赞助商

> [想出现在这里？](mailto:admin@casibase.org)

---

## 快速开始

提供 **Linux**、**macOS** 和 **Windows**（`x86_64` / `arm64`）预编译二进制文件。安装脚本会自动下载最新版本并在 **14000 端口**启动 OpenAgent。

**macOS / Linux / WSL**
```bash
curl -fsSL https://raw.githubusercontent.com/the-open-agent/openagent/master/scripts/install.sh | bash
```

**Windows（PowerShell）**
```powershell
irm https://raw.githubusercontent.com/the-open-agent/openagent/master/scripts/install.ps1 | iex
```

> **Windows 原生支持** — 无需 WSL，无需 Docker。

打开 [http://localhost:14000](http://localhost:14000) 即可使用。

> 可选环境变量：`OPENAGENT_VERSION`、`INSTALL_DIR`、`BIN_DIR`

**从源码构建**

要求 Go 1.26.0+（见 `go.mod`）、Node.js 和 Yarn 1.x。
```bash
# 后端
go build

# 前端
cd web && yarn install && yarn start
```

**Docker**
```bash
docker-compose up
```

容器启动后访问 [http://localhost:14000](http://localhost:14000)。

### Command Center Fork

本仓库还包含一个受功能开关控制的 GitHub Agent Harness Command Center：
它是面向任务治理的 Web/API 控制平面，覆盖任务租约、DAG 依赖、成果复审、
回放、Adapter 与审计；它不替代上游聊天产品。当前状态是源码/测试级 Fork，
不是已发布的生产部署。按仓库配置启动宿主后，使用宿主挂载的 Web 路由；当前
证据与未关闭的发布门禁见 [`internal/commandcenter/README.md`](internal/commandcenter/README.md)、
[`08-Implementation-Status.md`](08-Implementation-Status.md) 和
[`ROADMAP.md`](ROADMAP.md)。

Windows 独立人工记录工作台见 [`cmd/cc-local-workbench/README.md`](cmd/cc-local-workbench/README.md)。
它仅监听本机地址、不注册 Agent 执行环境，不是生产 Command Center 或原生桌面执行器。
schema v24 的 CLI 契约测试使用合成进程与夹具；真实 CLI 登录态须先具备独立 OS 权限隔离，
不能将本地测试通过视为可安全启用真实账号。

本机复核命令：

```powershell
go test ./internal/commandcenter ./routers -tags skipCi -count=1 -vet=off -p 1
cd web
npm run test:command-center
npm run typecheck
```

先用 Yarn 安装前端依赖，测试需支持 `--experimental-strip-types` 的 Node（本轮 Node 24）。
这些检查不能证明真实 CLI/SSH、浏览器/真机渲染、生产 OTLP、外部 connector 部署
或 SDK 发包已经完成。

---

## 功能特性

### 🤖 30+ 模型提供商

接入所有主流 LLM 提供商，无需修改代码即可在对话中随时切换。

<div align="center">

`OpenAI` · `Azure OpenAI` · `Anthropic Claude` · `Google Gemini` · `DeepSeek` · `Mistral` · `Grok` · `通义千问` · `豆包` · `月之暗面` · `智谱 ChatGLM` · `百川` · `文心一言` · `讯飞星火` · `HuggingFace` · `Cohere` · `Amazon Bedrock` · `OpenRouter` · `Ollama` · `以及更多`

</div>

---

### 🔄 自主 Agent 循环

| 能力                   | 说明                                                                                        |
|:-----------------------|:--------------------------------------------------------------------------------------------|
| **浏览器操控**         | 驱动真实浏览器 — 导航、点击、填表、抓取页面内容和截图                                      |
| **网页搜索与抓取**     | 搜索互联网并将实时页面内容纳入 Agent 上下文                                                 |
| **Shell 执行**         | 在 Agent 循环中直接运行 Shell 命令和脚本                                                    |
| **Office 自动化**      | 读写 Word、Excel 和 PowerPoint 文件                                                         |
| **MCP 集成**           | 接入任意兼容 MCP 的服务器（SSE / Stdio / StreamableHTTP），将其工具暴露给 Agent 使用        |
| **透明工具调用**       | 逐步查看每次工具调用的名称、参数和返回值                                                    |

---

### 📚 RAG 与知识库

| 能力               | 说明                                                                                   |
|:-------------------|:---------------------------------------------------------------------------------------|
| **文档导入**       | 上传 PDF、Word、Excel 等文件 — 自动完成分块、嵌入和索引                                |
| **语义检索**       | 在每次 LLM 响应前，从知识库中检索最相关的段落                                          |
| **可插拔嵌入模型** | 支持 OpenAI、Azure、Gemini、通义千问、Cohere、Jina、HuggingFace、本地模型等             |
| **独立知识库**     | 将知识整理到独立的知识库中，按对话或应用分别分配                                       |

---

### ⚡ 工作流自动化

| 能力                     | 说明                                                         |
|:-------------------------|:-------------------------------------------------------------|
| **可视化工作流编辑器**   | 使用类 BPMN 风格的拖拽编辑器构建多步骤流水线                 |
| **条件与并行执行**       | 按网关条件分支；并发执行独立任务                             |
| **任务调度**             | 按计划周期触发工作流或 Agent 任务                            |
| **使用量统计**           | 按提供商、模型和用户追踪 Token 消耗与费用                    |

---

### 🏗️ 平台特性

| 能力                    | 说明                                                                                                       |
|:------------------------|:-----------------------------------------------------------------------------------------------------------|
| **单一二进制文件**      | 一个可执行文件 — 无安装程序，无运行时依赖，在任意受支持平台上即下即用                                     |
| **原生 Windows 支持**   | 直接在 Windows 上运行 — 无需 WSL、Docker 或 Linux 子系统                                                   |
| **单点登录**            | 通过内置认证层支持 OIDC / OAuth2 / LDAP / SAML                                                             |
| **多租户**              | 为每个用户或组织提供隔离的工作空间                                                                         |
| **REST API + Swagger UI** | 所有功能均可通过 API 访问                                                                               |
| **审计日志**            | 每个操作的完整活动历史记录                                                                                 |
| **文件与媒体管理**      | 内置文件、图片和视频内容存储                                                                               |

---

### 📊 管理员仪表盘

| 面板               | 内容                                                                                        |
|:-------------------|:--------------------------------------------------------------------------------------------|
| **使用量统计**     | 按应用、用户和模型的 Token 与费用指标 — 配有交互式图表和热力图                             |
| **活动监控**       | 实时系统操作，包含成功/错误率、操作类型分布和趋势                                           |
| **工具管理**       | 所有 Agent 工具的集中式管理：浏览器、Shell、Office、网页搜索等                              |
| **请求日志**       | 完整的请求/响应内容，支持 JSON 格式化、过滤和调试                                           |

---

## 在线演示

| 环境             | 地址                         | 说明                                             |
|:-----------------|:-----------------------------|:-------------------------------------------------|
| **在线预览**     | https://demo.openagentai.org | 只读浏览 — 无需注册账号                          |
| **试用场**       | https://try.openagentai.org  | 可自由操作 — 数据每 5 分钟重置一次               |

---

## 文档

完整文档请访问 **[https://www.openagentai.org](https://www.openagentai.org)**

---

## 社区

- **Discord** — [discord.gg/5rPsrAzK7S](https://discord.gg/5rPsrAzK7S) · 与维护者和其他用户交流
- **Issues & PRs** — 欢迎贡献！较大改动请先开 Issue 讨论

---

## 许可证

[Apache 2.0](https://github.com/the-open-agent/openagent/blob/master/LICENSE)
