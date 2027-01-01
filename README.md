# Agent Organization OS

English | [中文](README_zh.md)

This fork of [OpenAgent](https://github.com/the-open-agent/openagent) coordinates
agents across runtimes. The Command Center tracks who holds a task lease, which
artifact version a reviewer approved, and what evidence supports the decision.
The platform enforces permissions, budgets and task transitions.

## Try the Command Center

1. In a checkout of this fork, set `commandCenterEnabled = true` in
   [conf/app.conf](conf/app.conf). The module is off by default and uses its own
   SQLite database. For a development proxy, set `commandCenterPublicOrigin`
   to the browser origin. See [host configuration](internal/commandcenter/README.md#openagent-host-configuration).
2. Start the host and web app, sign in and open `/command-center` or
   `/command-center/app` for the PWA. The [desktop workbench](cmd/cc-desktop/README.md)
   uses the same API. The [mobile client](clients/mobile/README.md) is a shared API skeleton.
3. To exercise the task lifecycle locally with synthetic data, run
   `go test -tags skipCi -count=1 ./internal/commandcenter -run '^TestMockLifecycleAndDependencyRelease$' -v`.

## What this fork implements

- Read-only diagnostics compare contracts, recovery evidence, file scopes and
  artifact versions. Capability statistics and synthetic benchmarks describe
  the recorded samples. They cannot certify a merge or rank production models.
- Authorized humans can change task dependencies, approve organizational
  proposals and hand work across runtimes using objective evidence.
- [ADR-0038](docs/adr/0038-budget-objection-context-knowledge-governance.md)
  covers budget exhaustion, objections, explicit promotion of chat messages to
  task notes and reviewed knowledge entries. The current working tree targets
  SQLite v44, including historical receipt cleanup and owner-only privacy redaction.

[API and permissions](internal/commandcenter/README.md) · [Implementation status](08-Implementation-Status.md) · [Tests](docs/testing.md) · [Roadmap](ROADMAP.md) · [Release gates](docs/release-decisions-and-external-verification.md)

## Upstream OpenAgent

The badges, demos and installation links below belong to upstream OpenAgent.
Use this fork's source for the Command Center.

---

<div align="center">

<img src="https://cdn.openagentai.org/img/openagent-logo_1900x450.png" alt="OpenAgent" width="480">

<br/>
<br/>

**Next-generation personal AI assistant powered by LLM, RAG and agent loops — ships as a single binary, no installation needed**

*Supporting computer-use, browser-use and coding agent*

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

[**Live Demo**](https://demo.openagentai.org) · [**Playground**](https://try.openagentai.org) · [**Docs**](https://www.openagentai.org) · [**Discord**](https://discord.gg/5rPsrAzK7S)

</div>

---

## What is OpenAgent?

OpenAgent is an open-source personal AI assistant that brings together powerful LLMs, your own knowledge base, and autonomous agent loops — all in one self-hostable platform. Connect any model provider, build a RAG knowledge base from your documents, and let agents browse the web, run code, and call any MCP-compatible tool on your behalf.

<div align="center">
<br/>

|                                               Usage Analytics                                                |                                                 Activity Monitoring                                                  |
|:------------------------------------------------------------------------------------------------------------:|:--------------------------------------------------------------------------------------------------------------------:|
| ![Usage Analytics](https://raw.githubusercontent.com/the-open-agent/static/master/img/screenshot-usages.png) | ![Activity Monitoring](https://raw.githubusercontent.com/the-open-agent/static/master/img/screenshot-activities.png) |
|                                             **Tool Management**                                              |                                                  **Detailed Logs**                                                   |
| ![Tool Management](https://raw.githubusercontent.com/the-open-agent/static/master/img/screenshot-tools.png)  |       ![Detailed Logs](https://raw.githubusercontent.com/the-open-agent/static/master/img/screenshot-logs.png)       |

<br/>
</div>

---

## Sponsors

> [Want to appear here?](mailto:admin@casibase.org)

---

## Quick Start

Pre-built binaries for **Linux**, **macOS**, and **Windows** (`x86_64` / `arm64`). The installer downloads the latest release and starts OpenAgent on **port 14000**.

**macOS / Linux / WSL**
```bash
curl -fsSL https://raw.githubusercontent.com/the-open-agent/openagent/master/scripts/install.sh | bash
```

**Windows (PowerShell)**
```powershell
irm https://raw.githubusercontent.com/the-open-agent/openagent/master/scripts/install.ps1 | iex
```

> **Windows runs natively** — no WSL, no Docker required.

Open [http://localhost:14000](http://localhost:14000) and you're in.

> Optional env vars: `OPENAGENT_VERSION`, `INSTALL_DIR`, `BIN_DIR`

**Build from source**

Prerequisites:
- **Backend**: [Go](https://golang.org/dl/) 1.26.0+ (see `go.mod`)
- **Frontend**: [Node.js](https://nodejs.org/) 20+ and [Yarn](https://classic.yarnpkg.com/) 1.x

```bash
# Backend
go build

# Frontend
cd web && yarn install && yarn start
```

**Docker**
```bash
docker-compose up
```

Open [http://localhost:14000](http://localhost:14000) once the containers are running.

### Command Center fork

This checkout also contains a feature-gated GitHub Agent Harness Command Center.
It is a Web/API control plane for governed tasks, leases, DAG dependencies,
artifact reviews, replay, adapters and audit; it does not replace the upstream
chat product. The implementation is currently a source/test-level fork, not a
published production deployment. Start the host as usual, enable the Command
Center integration using the repository configuration, and use the Web route
mounted by the host. See [`internal/commandcenter/README.md`](internal/commandcenter/README.md),
[`08-Implementation-Status.md`](08-Implementation-Status.md) and
[`ROADMAP.md`](ROADMAP.md) for the current evidence and open release gates.

The separate Windows-only human-records workbench is documented at
[`cmd/cc-local-workbench/README.md`](cmd/cc-local-workbench/README.md).
It runs on loopback and does not register agent runtimes. It is not a production
Command Center or a native desktop execution environment. Real CLI credentials
must not be used without independent OS-level isolation; schema v24's synthetic
CLI contract tests do not establish that deployment boundary.

For a local verification run:

```powershell
go test ./internal/commandcenter ./routers -tags skipCi -count=1 -vet=off -p 1
cd web
npm run test:command-center
npm run typecheck
```

These checks require the installed frontend dependencies (use Yarn for installation)
and a Node version supporting `--experimental-strip-types` (tested here with Node 24).
They do not prove real CLI/SSH, browser/device rendering, production OTLP,
external connector deployment or package publication.

---

## Features

### 🤖 30+ Model Providers

Connect every major LLM provider and switch between them per conversation — no code changes required.

<div align="center">

`OpenAI` · `Azure OpenAI` · `Anthropic Claude` · `Google Gemini` · `DeepSeek` · `Mistral` · `Grok` · `Qwen` · `Doubao` · `Moonshot` · `ChatGLM` · `Baichuan` · `Ernie` · `iFlytek` · `HuggingFace` · `Cohere` · `Amazon Bedrock` · `OpenRouter` · `Ollama` · `and more`

</div>

---

### 🔄 Autonomous Agent Loops

| Capability                 | Description                                                                                        |
|:---------------------------|:---------------------------------------------------------------------------------------------------|
| **Browser-Use**            | Drive a real browser — navigate, click, fill forms, scrape, and screenshot pages                   |
| **Web Search & Fetch**     | Search the web and pull live page content into the agent's context                                 |
| **Shell Execution**        | Run shell commands and scripts directly from the agent loop                                        |
| **Office Automation**      | Read and write Word, Excel, and PowerPoint files                                                   |
| **MCP Integration**        | Plug in any MCP-compatible server (SSE / Stdio / StreamableHTTP) and expose its tools to the agent |
| **Transparent Tool Calls** | See every tool invocation, its arguments, and its return value — step by step                      |

---

### 📚 RAG & Knowledge Base

| Capability               | Description                                                                                   |
|:-------------------------|:----------------------------------------------------------------------------------------------|
| **Document Ingestion**   | Upload PDFs, Word docs, Excel sheets, and more — chunked, embedded, and indexed automatically |
| **Semantic Search**      | Retrieves the most relevant passages from your knowledge base before each LLM response        |
| **Pluggable Embeddings** | OpenAI, Azure, Gemini, Qwen, Cohere, Jina, HuggingFace, local models, and more                |
| **Isolated Stores**      | Organise knowledge into separate stores; assign them per chat or per application              |

---

### ⚡ Workflow Automation

| Capability                           | Description                                                         |
|:-------------------------------------|:--------------------------------------------------------------------|
| **Visual Workflow Builder**          | Compose multi-step pipelines with a BPMN-style drag-and-drop editor |
| **Conditional & Parallel Execution** | Branch on gateway conditions; run independent tasks concurrently    |
| **Task Scheduling**                  | Trigger workflows or agent jobs on a recurring schedule             |
| **Usage Analytics**                  | Track token consumption and cost per provider, model, and user      |

---

### 🏗️ Platform Features

| Capability                  | Description                                                                                                       |
|:----------------------------|:------------------------------------------------------------------------------------------------------------------|
| **Single Binary**           | One executable file — no installer, no runtime dependencies. Download and run instantly on any supported platform |
| **Native Windows Support**  | Runs directly on Windows — no WSL, no Docker, no Linux subsystem required                                         |
| **Single Sign-On**          | OIDC / OAuth2 / LDAP / SAML via the built-in auth layer                                                           |
| **Multi-tenancy**           | Isolated workspaces per user or organisation                                                                      |
| **REST API + Swagger UI**   | Every feature is accessible programmatically                                                                      |
| **Audit Logs**              | Full activity history for every action                                                                            |
| **File & Media Management** | Built-in storage for files, images, and video content                                                             |

---

### 📊 Admin Dashboard

| Panel                   | What you get                                                                                |
|:------------------------|:--------------------------------------------------------------------------------------------|
| **Usage Statistics**    | Token & cost metrics per app, user, and model — with interactive charts and heatmaps        |
| **Activity Monitoring** | Real-time system operations with success/error rates, operation-type breakdowns, and trends |
| **Tool Management**     | Centralised CRUD for all agent tools: browser, shell, office, web search, and more          |
| **Request Logs**        | Full request/response payloads with JSON formatting, filtering, and debugging               |

---

## Online Demo

| Environment      | URL                          | Notes                                             |
|:-----------------|:-----------------------------|:--------------------------------------------------|
| **Live Preview** | https://demo.openagentai.org | Read-only tour — no account needed                |
| **Playground**   | https://try.openagentai.org  | Make changes freely — data resets every 5 minutes |

---

## Documentation

Full docs at **[https://www.openagentai.org](https://www.openagentai.org)**

---

## Community

- **Discord** — [discord.gg/5rPsrAzK7S](https://discord.gg/5rPsrAzK7S) · chat with maintainers and other users
- **Issues & PRs** — welcome! Please open an issue first to discuss larger changes

---

## License

[Apache 2.0](https://github.com/the-open-agent/openagent/blob/master/LICENSE)
