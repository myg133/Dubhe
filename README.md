# 天枢 · Dubhe

**天枢**，英文 **Dubhe** —— 以北斗第一星为名的企业级 agent 中枢。

[English](#english) · [中文](#中文)

## English

### Positioning

**Tianshu · Dubhe** is an enterprise-grade agent hub: a reasoning core (the **Core**, 星核) connected to the systems it acts on and to the people and agents it serves through three kinds of touchpoints — **Star Anchors** (星锚), **Star Bridges** (星桥), and **Star Gate** (星门).

### Architecture at a glance

Everything Dubhe connects is organized around one core as three kinds of touchpoints: **Star Anchors** (星锚) are inward touchpoints anchored to systems — a built-in self-anchor (anchoring Dubhe's own runtime), OS anchors, middleware anchors, and business-system anchors — each exposing its system's tools and operational skills over MCP and the Touchpoint Protocol, holding system credentials and local guardrails, and remaining the source of truth for how its system is operated; **Star Bridges** (星桥) are horizontal touchpoints that connect two independently governed hubs (two trust domains) with peer identity, mutual approval, cross-core delegation, and bridge-side isolation; and **Star Gate** (星门) is the outward northbound gateway for people, the Web console, external agents (REST / WebSocket / A2A), and the onboarding manual. The core only reasons; all state is externalized, processes are restartable, and every write action passes governance gates for policy, approval, and reconciliation.

### Quick start (docs first)

- **Design and implementation docs**: `docs/design/` — `system-design.md` (implementation-level system design, SD), `development-standards.md` (development standards), `roadmap.md` (roadmap); architecture baseline: `docs/architecture-v7.md`.
- **Onboarding manual**: `docs/onboarding/hub-onboarding.md` (machine-readable: `docs/onboarding/hub-onboarding.json`); a running Star Gate serves the same manual at `/hub/v1/docs/hub-onboarding.md` and `/hub/v1/docs/hub-onboarding.json`. Discovery entry: `GET /`; Agent Card: `GET /.well-known/agent-card.json`.
- These documents are the entry point for understanding, deploying, and integrating Dubhe.

### License

- **GNU Affero General Public License v3.0 (AGPL-3.0)** — full text in [`LICENSE`](LICENSE).
- **NO-CLAUDE additional term** — [`NO-CLAUDE.md`](NO-CLAUDE.md): the repository code may not be used (in whole or in part, modified or unmodified) to train Anthropic Claude models or any Anthropic product; training of other AI models is not restricted by this term.
- **Non-OSI disclosure**: the compatibility of this additional term with AGPL-3.0 §7 is disputed; as a result, **this repository is not an open-source project under the OSI definition**.

### GitHub repository description (copy)

- **EN**: `Dubhe (天枢) — enterprise-grade agent hub: a reasoning core with Star Anchors, Star Bridges and Star Gate. AGPL-3.0 + NO-CLAUDE term (not OSI open source).`
- **ZH**: `天枢 · Dubhe — 企业级 agent 中枢：星核 + 星锚 / 星桥 / 星门。AGPL-3.0 + NO-CLAUDE 附加条款（非 OSI 开源）。`

## 中文

### 一句话定位

**天枢 · Dubhe** 是企业级 agent 中枢：一个只做推理的星核，通过星锚、星桥、星门三类连接，连通它要操作的系统以及使用它的人与外部 agent。

### 架构速览

天枢把全部连接围绕星核统一为三类触点：**星锚**（向内触点）锚定系统——内建的自锚（锚天枢自身运行时）、OS 锚、中间件锚与业务系统锚，各自经 MCP 与 Touchpoint Protocol 提供系统工具与操作 skill，持有系统凭证与本地护栏，是系统操作知识与工具的事实来源；**星桥**（横向触点）连接两个各自独立治理的星核（两个信任域），提供对等身份、互认、跨核委托双审批与桥隔离；**星门**（向外触点）是面向人、Web 控制台、外部 agent（REST / WebSocket / A2A）的北向网关，并托管接入手册。星核只做推理；状态全部外置，进程可随时重启；所有写操作都经过策略、审批与对账的治理关口。

### 快速开始（文档即入口）

- **设计与实现文档**：`docs/design/` —— `system-design.md`（实现级系统设计 SD）、`development-standards.md`（开发规范）、`roadmap.md`（路线图）；架构基线见 `docs/architecture-v7.md`。
- **接入手册**：`docs/onboarding/hub-onboarding.md`（机器可读版 `docs/onboarding/hub-onboarding.json`）；运行中的星门在 `/hub/v1/docs/hub-onboarding.md` 与 `/hub/v1/docs/hub-onboarding.json` 托管同一手册。发现入口 `GET /`，Agent Card `GET /.well-known/agent-card.json`。
- 理解、部署与接入天枢所需内容均以上述文档为准。

### License

- 代码采用 **GNU Affero General Public License v3.0（AGPL-3.0）** 授权，完整正文见 [`LICENSE`](LICENSE)。
- **NO-CLAUDE 附加条款**见 [`NO-CLAUDE.md`](NO-CLAUDE.md)：禁止使用本仓库代码（含全部或部分、修改与否）训练 Anthropic Claude 系模型及任何 Anthropic 产品；其余 AI 训练不在此列。
- **非 OSI 披露**：该附加条款与 AGPL-3.0 §7 的相容性存在争议，因此**本仓库不是 OSI 意义上的开源项目**。

### GitHub 仓库描述文案（可直接复制）

- **EN**: `Dubhe (天枢) — enterprise-grade agent hub: a reasoning core with Star Anchors, Star Bridges and Star Gate. AGPL-3.0 + NO-CLAUDE term (not OSI open source).`
- **ZH**: `天枢 · Dubhe — 企业级 agent 中枢：星核 + 星锚 / 星桥 / 星门。AGPL-3.0 + NO-CLAUDE 附加条款（非 OSI 开源）。`
