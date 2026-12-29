# 天枢 · Dubhe 代码组织与编码规范审计报告

> 状态：v1.0 · 2026-12-29 · 配套 `docs/design/development-standards.md`（v1.1，新增 §11 代码组织）· 简称 CR
> 范围：仓库全量手写 `.go`（259 文件 / 106,739 行，不含 `var/`、`bin/`、`.tools/`）、`web/console/`（`app.js`、`styles.css`、`index.html`）、顶层目录、`tests/`、`scripts/`、`var/` 现状。
> 纪律：本刀只审计、写规范、出方案；**未修改任何 `.go` / `.js` 产品与测试代码、未执行 git 提交/推送、未部署、未改 VM**。文件搬迁在后续独立批次执行（§7）。

## 0. 结论摘要

天枢的领域分界（`core/` 星核、`touchpoint/` 星锚、`northbound/` 星门、`shared/` 共享）本身是对的， Go 的包划分也基本按领域落了地；问题集中在**文件粒度与命名**，不是模块边界本身：

1. **前端是单文件巨石**：`web/console/app.js` 6,464 行 / 330.8 KB，单个 IIFE，无任何 ES module；手写 `refreshAll()` 合并早退 + 逐 DOM 节点同步是「审批自动跳下一条」类竞态的土壤。生产控制台数据是真的（REST `/hub/v1/*` + WSS），假数据只在设计期原型 `docs/design/prototype/`（历史交付物，保留不动）。
2. **测试代码的命名与粒度失控**：`tests/` 73 个文件里 69 个带里程碑/轮次前缀（`ms02_…`、`ms08_round6_…`、`r20_…`）；全库 299 个 `Test` 函数有 226 个（75.6%）堆在单个 `tests` 包；同时 28 个 `core/` 子目录中 20 个没有任何同包单元测试。Go 的惯例恰恰是**单元测试同包同目录**，问题不在「测试跟系统代码在一块」，而在**命名按轮次、包内单测缺位、单包用例也塞进 tests/**。
3. **生产代码大文件多概念**：20 个非测试 `.go` 文件超过 800 行，其中 11 个超过 1,200 行；最大 `northbound/server.go` 2,718 行、`core/hub/service.go` 2,469 行、`core/gateway/gateway.go` 2,341 行。`ms02.go` / `ms03.go`（`core/orchestration/`）仍以里程碑命名，`r07_config_test.go`、`approval_r05_test.go`（包内测试）同名问题并存。
4. **入口布局偏离 Go 惯例**：21 个 `main` 包中，只有 3 个运维 CLI 在 `cmd/`；`agentd` 在 `core/cmd/agentd`、`touchpointd` 在 `touchpoint/cmd/touchpointd`、两个演示二进制在 `demo/cmd/*`、评测 CLI 在顶层 `eval/`——库目录里嵌 `main` 包。
5. **边界与卫生有缺口**：`northbound` 直接 import `core/bridge` 与 `core/situation`（应只依赖 `core/hub` 契约）；`tools/checkimports` 未覆盖 `northbound`、`core/app`、`core/control` 等区域；`var/` 下 11 个非生成 Go 包被 `go list ./...` 扫入，另堆积 181 个 `demo-run-*`（323.7 MiB）；文档 HTML 生成器只存在于被忽略的 `var/design-gen/`，不可复现；`scripts/run-demo` 与 `scripts/restart-e2e` 两个 runner 约 400 行重复夹具。

### 0.1 问题分类计数（2026-12-29 实测）

| 类别 | 计数 | 证据 |
| --- | --- | --- |
| 目录/入口布局 | 5 个产品/演示入口不在 `cmd/`；`cmd/` 仅 3 个运维 CLI；21 个 `main` 包分布在 8 处 | §2.4 |
| 里程碑/轮次命名 | 76 个文件需改名：`tests/` 69 个里程碑/轮次前缀 + 2 个 `console_v2_*` + 非 `tests/` 5 个（`ms02.go`、`ms03.go`、`r07_config_test.go`、`approval_r05_test.go`、`touchpoint/r07_reliability_test.go`） | §3 |
| 超大文件（>800 行） | 27 个 `.go`（20 非测试 + 7 测试），其中 11 个 >1,200 行；另有 `app.js` 6,464 行、`styles.css` 1,721 行 | §4、§6 |
| 多概念堆叠 | 2 个 `types.go` 越界（`core/hub/types.go` 33 类型/312 行、`core/bridge/types.go` 协议 DTO+内部记录/300 行）；服务型大文件 15 个以上多概念 | §5 |
| 前端 | `web/console/` 3 文件；应用 JS 仅 1 个 6,464 行 IIFE、0 个 ES module；`console.go` 只放行 3 个固定平面文件 | §6 |
| 边界与卫生 | `northbound` 2 处跨层 import；`checkimports` 仅覆盖 core/touchpoint/demo/shared/proto 五类边界，northbound/eval/scripts/cmd 与 core 子包互赖未约束；`var/` 11 个非生成 Go 包 + 181 个 `demo-run-*`（323.7 MiB）；2 个 runner 约 400 行重复；HTML 生成器未入库；文档中 111 处路径引用（6 个 md） | §2.5、§7 |
| 测试布局 | `tests/` 71 `.go` + 2 `.mjs`、31,830 行、226 个 Test；包内测试 22 文件 / 4,585 行 / 73 个 Test；20/28 个 `core` 子目录无同包测试 | §2.3 |

### 0.2 最严重的 5 条

1. **前端 6,464 行单文件 + 手写 DOM 同步**：无模块边界，所有状态变更后靠 `refreshAll()` 合并刷新再逐块重绘；走 Preact + htm 本地内置、声明式状态与组件树迁移（§6、规范 ORG-16..ORG-22）。
2. **`tests/` 轮次命名 + 过度集中**：`ms08_round3..7_test.go`、`ms10_rework_*`、`r19_*`、`r20_*` 按施工批次而不是功能域命名；75.6% 的 Test 函数在 `tests` 一个包里，core 20/28 子目录无同包单测。按 §3.2 映射表去编号化，按 §2.3 判据决定搬/留。
3. **20 个非测试大文件多概念**：`northbound/server.go`（2,718）、`core/hub/service.go`（2,469）、`core/gateway/gateway.go`（2,341）、`core/control/http.go`（2,143）、`core/orchestration/activities.go`（1,860）、`core/situation/ingest.go`（1,820）等，一个文件混 REST/WS/鉴权/状态机/持久化多个概念；`ms02.go`、`ms03.go` 仍按里程碑命名。
4. **入口布局不合 Go 惯例**：`core/cmd/agentd`、`touchpoint/cmd/touchpointd`、`demo/cmd/*` 把 `main` 包嵌进库目录，`eval/` 在顶层；`scripts/run-demo`、`scripts/restart-e2e` 硬编码这些路径构建（批 11 一起归位）。
5. **边界与可复现性**：`northbound` 直接依赖 `core/bridge`、`core/situation`；`checkimports` 不管 `northbound`/`core/app` 等；`var/` 里的 Go 包污染 `go list ./...`；文档 HTML 生成器只在 `var/design-gen/`（未入库），现有 8 个设计 HTML 无法从仓库复现。

---

## 1. 审计口径与基线统计

- 统计方式：只读扫描（`go list`、文件行数、声明抽取、依赖边、测试函数清单）；行数为文件实际行数（含空行）。
- 全库手写 Go：259 文件 / 106,739 行；其中 `tests/` 71 文件 / 31,830 行（29.8%），包内 `_test.go` 22 文件 / 4,585 行，非测试生产 Go 约 70,324 行。
- 测试函数：299 个（`tests/` 226 + 包内 73）；`tests/` 另有 2 个 Node CDP 驱动（`ms07_console_ui_driver.mjs` 934 行、`r20_console_ui_driver.mjs` 477 行）。
- 前端：`web/console/app.js` 6,464 行 / 330,772 字节；`styles.css` 1,721 行 / 128,032 字节；`index.html` 88 行 / 4,827 字节。
- 顶层目录 Go 统计：

| 目录 | Go 文件 | Go 行数 | 其中测试文件 | 评估 |
| --- | ---: | ---: | ---: | --- |
| `cmd/` | 3 | 529 | 0 | 只有 3 个运维/工具 CLI（migrate/backup/mcp-osops），产品入口不在这里 |
| `core/` | 98 | 47,817 | 11 | 领域包 27 个 + 嵌 `core/cmd/agentd`；20/28 子目录无同包测试；hub/orchestration 扇出大 |
| `touchpoint/` | 20 | 6,884 | 5 | 领域清晰；嵌 `touchpoint/cmd/touchpointd`；`touchpoint.go` 910 行 |
| `northbound/` | 13 | 6,005 | 1 | 只有 onboarding 适配器有测试；`server.go` 2,718 行；跨层依赖 core/bridge、core/situation |
| `shared/` | 10 | 3,709 | 0 | 边界干净（仅依赖 shared/proto）；无测试 |
| `demo/` | 4 | 791 | 0 | 演示库 + 嵌 `demo/cmd/*` 两个 main |
| `eval/` | 1 | 359 | 0 | 顶层 `main` CLI + 评测集 JSON |
| `osops/` | 4 | 1,191 | 2 | 自锚 OS 运维库 + MCP server，测试齐 |
| `scripts/` | 13 | 4,483 | 0 | 门禁/演示/演练脚本；两个 runner 重复夹具约 400 行 |
| `tools/` | 22 | 3,141 | 3 | commentlint/commentstrip/checkimports，自测齐 |
| `tests/` | 71 | 31,830 | 71 | 单个 `package tests`，集中 75.6% 测试函数；69/73 文件带里程碑前缀 |
| `web/console/` | 0 | 0 | 0 | 3 个静态文件，应用 JS 6,464 行单 IIFE |

---

## 2. 目录结构审计

### 2.1 顶层布局是否符合 Go 惯例

Go 官方没有强制 `src/`，成熟项目的共同惯例是：

- **`cmd/<binary>/main.go`** 放所有可执行入口，`main` 只做装配；库目录（`core/`、`touchpoint/`、`shared/` 等）只放可导入包，不嵌 `cmd/`。
- 顶层包按**领域**划分（本仓库 `core/`、`touchpoint/`、`northbound/`、`shared/` 符合），包名短小写、与目录同名；`internal/` 仅在需要阻止外部导入时使用，不是强制项。
- **单元测试与被测包同目录同包**（`<concept>_test.go`），跨包 E2E 才集中到独立目录（常见 `e2e/` 或 `tests/`）。
- 文件名表达**概念/职责**（`server.go` 里是 `Server` 类型及其方法，`client.go` 是 `Client`，`transport.go` 是 `Transport`），不按「类型定义 / 方法实现」拆文件，不设 `types.go` 垃圾桶。
- 开发工具/脚本可保留在 `scripts/`、`tools/`（`go run ./scripts/...`），但业务入口不放这里。

对照结论：

| 项 | 现状 | 判定 |
| --- | --- | --- |
| 顶层领域分界 | `core/ touchpoint/ northbound/ shared/` | 符合，保留 |
| 入口位置 | 5 个产品/演示入口在库目录或顶层（`core/cmd/agentd`、`touchpoint/cmd/touchpointd`、`demo/cmd/demo-system`、`demo/cmd/mcp-server`、`eval/`）；`cmd/` 只有 3 个运维 CLI | **偏差**（批 11 归位） |
| 单元测试位置 | 22 文件在包内，226/299 测试函数在 `tests` 单包；20/28 个 `core` 子目录无同包测试 | **偏差**（命名先改；单包用例按 §2.3 候选迁回，另补包内单测） |
| 文件名 | `tests/` 71 个里程碑/轮次式文件；非测试 5 个；2 个 `console_v2_*` | **偏差**（批 1–3 重命名） |
| 大文件 | 27 个 `.go` >800 行（11 个 >1,200 行） | **偏差**（批 4–8 按概念拆） |
| `types.go` 角色 | `core/hub/types.go` 33 个类型横跨 intent/approval/takeover/estop/task/cost/event 等 ≥8 概念；`core/bridge/types.go` 混协议 DTO 与内部记录；`core/eval/types.go` 20 类型但属单一 eval 契约族 | 前两个**偏差**（随批 6 拆）；`eval/types.go` 可保留（≤400 行单一契约族） |
| 脚本/工具 | `scripts/` 门禁与演示、`tools/` 仓库工具 | 合理，保留（runner 重复夹具批 9 收拢） |
| `var/` | 运行产物目录被 gitignore；混入 11 个非生成 Go 包与 181 个 `demo-run-*`；文档生成器只放在 `var/design-gen/` | **偏差**（批 11 清理并入库生成器） |

关于 `internal/`：本仓库是单 module 应用，当前顶层包名清晰；整体迁入 `internal/` 会改动全部 import 路径、无行为收益，且注册表/协议包本就有对外契约需求——**不建议为形式迁 `internal/`**，规范只约束入口、测试、命名与大小。

### 2.2 入口布局明细（21 个 `main` 包）

| 二进制/命令 | 现位置 | 目标位置 | 类别 |
| --- | --- | --- | --- |
| `agentd`（星核） | `core/cmd/agentd`（112 行，含 relay 逻辑 `pidAlive`/`stripRelayArgs`/`runRelay`） | `cmd/agentd` | 产品入口（批 11） |
| `touchpointd`（星锚） | `touchpoint/cmd/touchpointd`（44 行） | `cmd/touchpointd` | 产品入口（批 11） |
| `demo-system` | `demo/cmd/demo-system`（21 行） | `cmd/demo-system` | 演示入口（批 11） |
| `mcp-server`（演示 MCP） | `demo/cmd/mcp-server`（31 行） | `cmd/demo-mcp-server`（二进制名可保持 `mcp-server`，构建路径更新） | 演示入口（批 11） |
| `eval`（评测 CLI） | `eval/main.go`（359 行） | `cmd/agentos-eval`；`eval/` 只留评测集数据（或 `eval/sets/`） | 工具入口（批 11） |
| `agentos-migrate` | `cmd/agentos-migrate`（302 行） | 原地 | 运维 CLI |
| `agentos-backup` | `cmd/agentos-backup`（197 行） | 原地 | 运维 CLI |
| `agentos-mcp-osops` | `cmd/agentos-mcp-osops`（30 行） | 原地 | 运维 CLI |
| 门禁/演示/演练脚本（10 个 main 目录）：`scripts/check`、`generate`、`run-demo`、`run-demo/runner`、`restart-e2e`、`restart-e2e/runner`、`fetch-temporal`、`cert-rotate`、`temporal-prod`、`anspire-check` | `scripts/**` | 原地保留（`go run ./scripts/...` 约定，SCOPE-03/CHK-11） | 开发脚本 |
| 仓库工具（3 个）：`tools/checkimports`、`tools/commentlint`、`tools/commentstrip` | `tools/**` | 原地保留 | 开发工具 |

影响面：`scripts/run-demo/runner/main.go:149-152`、`scripts/restart-e2e/runner/main.go:157-160` 硬编码了 4 个入口构建路径；`docs/design/system-design.md`、`docs/design/ms11-decision-gate.md` 等文档引用路径；批 11 需同步修改并重生成 HTML。

### 2.3 `tests/` 集中式布局：差距、利弊与「留 / 搬」判据

**两种模型对比**

| 模型 | 做法 | 利 | 弊 |
| --- | --- | --- | --- |
| Go 惯例分层（目标） | 单包单测放包内 `<concept>_test.go`；跨包 E2E 集中 `tests/` 并按功能域命名 | 改包即见测试；白盒可测未导出符号；单测快、可并行；`go test ./core/...` 可只跑单测 | E2E 需要 `package tests` 外部包与显式导出 API；跨包夹具要单独组织 |
| 现状集中式 | 几乎所有测试（71 文件、226 个 Test、31,830 行）在单个 `tests` 包 | 全链路场景可以共享一套真实触点/演示环境/权限夹具；集成回归一次跑完；对内部重构不敏感（黑盒） | 单包编译耦合、helper 膨胀（`ms06_helpers_test.go` 1,039 行）；单包逻辑无法在包内快速验证；命名按轮次堆积（`round3..7`、`rework`）；20/28 个 core 子目录没有同包单测 |

**如实评估**：`tests/` 里的端到端测试依赖真实 Temporal、演示环境、PostgreSQL/Redis、headless 浏览器与多实例进程，这些**有充分理由留在 `tests/`**，不能为了形式拆散——拆出去反而需要为单包测试复制整套真实环境夹具，违背 TEST-03 的离线/确定原则。应搬回包内的只是「只测单包且不依赖外部设施」的用例；现状中这类用例占比不高，真正要做的是**先把文件命名去里程碑化、再在包内补齐单测**。

**A. 必须留在 `tests/` 的测试（跨包链路或外部设施依赖）**

| 类别 | 代表文件（现名） | 依据 |
| --- | --- | --- |
| 真实 Temporal CLI / dev server | `ms06_e2e_test.go`、`ms10_temporal_test.go`、`ms10_rework_b_test.go`（namespace 健康检查） | `exec.Command(temporal …)`、`t.Skip("temporal binary unavailable")` |
| PostgreSQL / Redis / pg_dump / pg_restore | `ms10_backup_test.go`、`ms10_migration_test.go`、`ms10_multi_instance_test.go`、`ms10_rework_test.go`、`ms10_store_contract_test.go`、`ms10_isolation_test.go`（TestMain） | `AGENTOS_TEST_POSTGRES_DSN`、`ms10BasePGDSN`、`t.Skip` PG/Redis/pg 工具不可用 |
| Node + headless Chromium/Edge（CDP 驱动） | `ms07_ui_e2e_test.go`（+ `ms07_console_ui_driver.mjs`）、`r20_ui_e2e_test.go`（+ `r20_console_ui_driver.mjs`） | `exec.LookPath("node")`、浏览器探测、CDP `Page.captureScreenshot` |
| 真实演示环境 / 真实触点 / 全链路 | `helpers_test.go`（`startCore`/`startDemoEnv`/`startRealTouchpoint`/`fakeTP`）、`integration_test.go`、`ms02_flow_test.go`、`ms02_transport_test.go`、`ms04_multitouch_test.go`、`ms05_security_test.go`、`ms06_flow_test.go`、`ms06_adapters_test.go`、`ms06_protocol_test.go`、`ms07_console_api_test.go`、`ms07_e2e_helpers_test.go`、`ms07_e2e_real_test.go`、`ms08_*`、`ms09_*`、`ms09b_test.go`、`r03..r20` 大部分 | 同时装配 `app` + `gateway` + `governance` + `orchestration` + `hub` + `northbound` 多个包 |

**B. 可迁回同包（候选，本刀不执行；须另开批次）**

| 现文件 | 迁往 | 前置条件与说明 |
| --- | --- | --- |
| `tests/r13_onboarding_test.go`（Agent Card / onboarding 文件 LF 无 BOM） | `northbound/adapters/onboarding/onboarding_test.go`（合并） | 该包已有 `onboarding_test.go`；需用 `httptest` 或拆出纯文档校验函数，去掉对 `newTestHubServer` 的依赖 |
| `tests/r13_discovery_test.go` | `northbound/discovery_test.go` | 需把 discovery 路由与 onboarding/router 装配抽到 `northbound` 可测入口，或保留轻量 stub |
| `tests/r06_inference_guardrails_test.go` | 纯推理/guardrail 用例 → `core/inference/*_test.go`；依赖 contextasm/orchestration 的组装断言留 `tests/inference_guardrails_test.go` | 需按测试函数切分；无外部设施 |
| `tests/ms08_*` 中 memory 内容校验 / DEC01 模式 / identifier 校验（`ms08_round6`、`ms08_round4/5` 的 DEC01 用例、`ms08_round7` 的 memory-only 断言） | `core/memory/content_test.go`、`core/memory/patterns_test.go`（导出函数黑盒或同包白盒） | 纯函数可测；跨包 integration 断言留 `tests/`。`memory.ValidateContentField` 等已导出，适合直接同包测试 |
| `tests/ms10_store_contract_test.go`（bbolt/Postgres 仓库契约） | `core/store/postgres/store_contract_test.go`（或 `core/store`） | 依赖 `AGENTOS_TEST_POSTGRES_DSN`（仍保留 skip）；`core/store` 当前 0 同包测试 |
| `tests/ms06_protocol_test.go`、`tests/ms06_adapters_test.go` | `northbound/protocol_test.go`、`northbound/adapters/{cli,im,a2a}/*_test.go` | 需先把 `tests/ms06_helpers_test.go` 的 `stubBackend`（1,039 行）搬到 `northbound` 内部测试夹具；工作量中等，建议在批 3 之后独立评估 |
| `tests/ms10_sandbox_test.go` 中脚本沙箱纯校验部分 | `touchpoint/sandbox_test.go`（或 `core/governance`） | 现文件跨 touchpoint + governance；可切分后迁纯函数部分 |

**C. 包内单测空白清单（后续补，不在本刀）**

- `core/` 28 个子目录（含 `core/cmd`）中 20 个没有任何 `*_test.go`：`app`、`archive`、`assets`、`backup`、`bridge`、`certmonitor`、`cmd`、`contextasm`、`control`、`eval`、`hub`、`inference`、`memory`、`migrate`、`objectstore`、`pipeline`、`retention`、`selfanchor`、`situation`、`store`。
- `shared/` 10 文件 0 测试；`northbound/` 只有 `adapters/onboarding/onboarding_test.go` 1 个文件；`touchpoint/` 5 个、`core/` 11 个。
- 既有包内测试文件分布：`core/audit/audit_test.go`、`core/config/{bridge_test.go,r07_config_test.go}`、`core/funnel/funnel_test.go`、`core/gateway/quarantine_internal_test.go`、`core/governance/{governance_test.go,approval_r05_test.go}`、`core/notify/notify_test.go`、`core/orchestration/{workflow_test.go,circuit_breaker_test.go}`、`core/registry/metadata_test.go`、`touchpoint/{metadata,os_perceiver,pep,skills,r07_reliability}_test.go`、`osops/{osops_test.go,mcpserver/server_test.go}`、`northbound/adapters/onboarding/onboarding_test.go`、`tools/*` 3 个。

**结论**：批 2/3 只做文件重命名与同包内拆分（不跨包搬测试，避免夹具连锁反应）；B 表迁回与 C 表补测作为后续独立工作项，优先 `core/hub`、`core/situation`、`core/memory`、`core/eval`、`core/bridge`（各有 800+ 行核心逻辑、0 同包测试）。

### 2.4 包依赖方向与循环风险

`tools/checkimports` 当前强制：

- `core/*` 不依赖 `touchpoint/`、`demo/`、`scripts/`；
- `core/inference` 只能依赖 `core/config`；
- `touchpoint/*` 不依赖 `core/`、`demo/`、`scripts/`；
- `demo/*` 不依赖 `core/`、`touchpoint/`、`scripts/`；
- `shared/*` 只依赖 `shared/` 与 `proto`；
- `proto` 包不依赖 core/touchpoint/demo/shared。

实测内部依赖关键边（`go list`）：

| 包 | 内部依赖扇出 | 评估 |
| --- | --- | --- |
| `core/app` | 31 个内部包（含 northbound 全部适配器、control、bridge、gateway、hub、orchestration 等） | 组合根，允许；但 `app.go` 899 行把装配、situation 循环、清理循环、模型档位混在一起，按概念拆 |
| `core/hub` | 13 个内部包（audit/config/funnel/governance/memory/notify/orchestration/registry/situation/store…） | 星门服务层本身聚合多域，扇出合理；`service.go` 2,469 行需按查询域拆 |
| `core/orchestration` | 14 个内部包（含 inference/memory/contextasm/situation/objectstore） | 编排聚合多个支撑包，合理；`workflow.go`/`activities.go` 过大 |
| `core/control` | 13 个 core 包 + shared/identity/obs（共 15 个内部包）；另有 `bridge_admin.go` 直接 import `core/bridge` | 控制面 HTTP 直接拼装所有模块；按域拆 handler 文件即可；对 bridge 可直接依赖（桥是 core 内组件），但应在文档登记 |
| `core/eval` | 9 个内部包（7 个 core 包含 governance/orchestration/registry/store + shared/sign + 生成 proto） | 评测沙箱复用真实治理/审计，设计如此；`runner.go` 1,388 行拆 |
| `northbound` | `core/hub`、`core/bridge`（`bridge_admin.go:9`）、`core/situation`（`server.go:26`） | **偏差**：北向应只依赖 `core/hub` 契约；`situation` 裁剪/`bridge` 管理应由 hub 暴露视图或窄接口，批 7 修正 |
| `northbound/adapters/*` | `a2a/cli/im` 只依赖 `core/hub` + `northbound`；`console/web/onboarding` 无 core 依赖 | 符合；`northbound/adapters/*` 不得新增对 core 内部包的依赖（ORG-04） |
| `core/bridge` | 9 个 core 包 + shared/sign/obs/proto（共 12 个内部包） | 星桥是核心内组件，依赖链为 `bridge → hub/orchestration/governance/gateway`；与 `core/hub` 无环（`hub` 不 import `bridge`） |

- **循环依赖**：Go 编译器强约束，当前无环。风险在于 `core/hub`、`core/orchestration`、`core/control`、`core/app` 的高扇出——新增跨包引用容易把包拖成隐形耦合；规范要求新增跨层依赖必须同步 `SD §5.2` 与 `checkimports`。
- **检查缺口**：`checkimports` 只管 core/touchpoint/demo/shared/proto 五类。`northbound`（含 adapters）、`core/app` 的额外依赖、`eval`、`scripts` 未约束。批 11 扩展规则：`northbound` 只允许 `core/hub`（+ `northbound`、`shared`、`proto`）；`core` 除 `core/app` 外不得依赖 `northbound/*`；`core/app` 不得被任何 core 子包依赖（当前满足）。注意 `core/hub` 在 `core` 内已可反向被引用，需显式禁止「支撑包 → core/app」。
- **不重复的微风险**：`core/bridge/delegate.go` 与 `core/selfanchor/tools.go` 存在同构校验函数（`validateToken`、`validateApproval`、`scopeCovers`/`scopeCovered`、`sensitivityCovers`、`pepExecute`、`replayReceipt`，约 200 行重复）。属安全敏感代码，**不在纯移动批次里合并**；登记为后续安全评审项（若合并须单独评审 + 全套安全用例）。

### 2.5 其他目录与仓库卫生

- **`var/`（被 `.gitignore` 忽略）**
  - 181 个残留测试/演示目录 `var/demo-run-*`，合计 339,297,631 字节（约 323.7 MiB）。
  - `go list ./...` 实测扫入 11 个非生成 Go 包：`var/cabin1/tools`、`var/tmp`、`var/tmp/ms12-notify-receiver`、`var/tmp/r19-batch3/{driver,gen-material,mkconfig}`、`var/tmp/r19-dual`、`var/tmp/r19-post/{gen-cert,regression}`、`var/tmp/v2-mint`、`var/tmp/vm2-askpass`。这些临时包会被 `go vet ./...`/`go test ./...`/`go list ./...` 纳入，污染门禁与 `checkimports` 的包枚举；`var/gen` 是约定的生成树（预期纳入，NC-06）。
  - 文档 HTML 生成器 `var/design-gen/build.mjs`（46 KB）+ `build-onboarding.mjs` 只在 `var/`；`var/design-gen/out-check/` 有历史对照产物。
  - 治理建议（批 11）：清理 `var/demo-run-*` 与 `var/tmp/*` 临时 Go 包；测试/演示一律用 `t.TempDir()`/`os.MkdirTemp` 并在退出时清理；文档生成器入库到 `scripts/docsgen` 或 `tools/docgen`（纯 Node 或 Go，不依赖外网），HTML 重新生成可复现；`var/` 保留给运行产物与 `var/gen`。
- **`scripts/`**
  - `scripts/run-demo/runner/main.go`（1,264 行）与 `scripts/restart-e2e/runner/main.go`（702 行）重复实现 `binaryName`、`build`、`prepare`、`startProc`、`stopAll`、`dumpLogs`、`waitHTTP`、`waitTCP`、`waitFor`、`api/apiAs/demoAPI/doJSON`、`status`、`asMap/asList/asStr/asNum/asBool`、`short`、`statNum`、`ackedCursorOf` 等（约 380–410 行镜像）；`restart-e2e/runner/scenarios.go`（707 行）自带场景驱动。批 9 抽 `scripts/e2e/harness` 共享包（纯移动，保持输出/时序不变），并拆 `run-demo` 的 `scenario()`（约 465 行单函数）。
  - `scripts/check` 门禁步骤齐全（generate → gofmt → vet → test → checkimports → commentlint selftest → commentlint → commentlint --include-build → eval → 可选 race → run-demo），与 `.github/workflows/ci.yml` 基本对齐（CI 多 `race`，本地默认不跑 race）。
- **`deploy/`**：`deploy/postgres/migrations/0001..0004_*.sql` 与 `deploy/temporal/` compose/dynamicconfig 结构清晰，无需调整。
- **`proto/`**：`proto/touchpoint/v1/touchpoint.proto` + `PROTOCOL.md`；生成物输出 `var/gen` 不入库（NC-06），符合。
- **`docs/`**：`docs/design/*.md` ↔ `.html` 成对；`docs/design/prototype/` 是设计期静态原型（假数据，含截图与 `app.js`/`data.js`），**保留不动**，且 `core/app` 默认 `ConsoleDir=web/console`，原型不会被控制台静态服务读取（`console.Handler` 只放行白名单文件）。docs HTML 生成器未入库（见上）。
- **`skills/`**：`skills/os-ops/1.0.0/SKILL.md` 运行时 skill 包；**`secrets/`** 本地忽略，4 个文件不入库；**`bin/`** 忽略构建产物；均正常。
- **`tests/` 非 Go 文件**：2 个 `.mjs` UI 驱动（934/477 行）放在测试目录合理，改名按 §3.2。

---

## 3. 文件命名审计与完整映射表

### 3.1 非 `tests/` 源码与同包测试（5 个文件）

说明：用户提到的 `r07_config_test.go`、`approval_r05_test.go` 实际不在 `tests/`，而在对应包内（`core/config/`、`core/governance/`）；`ms02.go`、`ms03.go` 也不是测试而是 `core/orchestration/` 的**生产代码**；`touchpoint/r07_reliability_test.go` 同理是包内测试。这 5 个与 `tests/` 的 69 个同属里程碑式命名。

| 现文件 | 行数 | 新文件（按概念） | 说明 / 批次 |
| --- | ---: | --- | --- |
| `core/orchestration/ms02.go` | 431 | `approval_activities.go`（`HandlePepApprovalRequest`、`ResolveApprovalTouchpoint`、`DeliverApprovalDecision`）+ `takeover_activities.go`（`CheckTakeover`、`EnterTakeoverPause`、`ExitTakeoverPause`）+ `input_activities.go`（`SetWaitingInput`、`RecordUserInput`）+ `run_activities.go`（`BeginNewRun`、`CancelExecution`） | 批 1；同包纯拆分，导出签名不变 |
| `core/orchestration/ms03.go` | 633 | `budget_activities.go`（`BudgetWaitInput`、`EnterBudgetWait`、`BudgetExtendInput`、`ApplyBudgetExtension`、`SettleBudgetInput`、`SettleBudgetWait`）+ `unknown_activities.go`（`ResolveUnknownInput`、`ResolveUnknown`）+ `compensation.go`（`CompensateTaskInput/Result`、`findCompensation`、`cloneCompensation`、`upsertCompensation`、`saveCompensation`、`CompensateTask`、`reconcileCompensation`） | 批 1；`compensation.go` 与既有 `state.go` 的补偿记录类型同概念 |
| `core/config/r07_config_test.go` | 46 | `resilience_test.go`（`TestR07CircuitBreakerConfigDefaultsAndValidation` 保留函数名） | 批 1；测 `ResilienceConfig` 默认值与校验 |
| `core/governance/approval_r05_test.go` | 199 | `approval_approvers_test.go`（4 个 `TestR05Approver…`/`TestR05Approval…` 函数保留名） | 批 1；审批人级别/SLA/hook 属 approval 概念 |
| `touchpoint/r07_reliability_test.go` | 136 | `config_health_test.go`（`TestR07TouchpointConfigDefaultsAndValidation`）+ `circuit_breaker_test.go`（`TestR07TouchpointCircuitBreakerStateMachine`） | 批 1；健康配置与熔断器两个概念 |

### 3.2 `tests/` 完整映射表（73 个文件，逐文件）

命名规则：去里程碑/轮次/返工/版本前缀，按功能域命名；函数名**不改**（保持 roadmap/SD 引用可搜）。`批次 2` = 纯重命名；`批次 3` = 重命名 + 按概念拆分。`mem`/`sit` 等英文域名词与代码包概念一致。

| # | 现文件 | 行数 | 新文件（按功能域） | 批次 |
| ---: | --- | ---: | --- | --- |
| 1 | `console_v2_backend_test.go` | 436 | `console_access_test.go`（角色只读/break-glass/unknown 接管/只读核对） | 2 |
| 2 | `console_v2_ui_fixtures_test.go` | 82 | `console_ui_fixtures_test.go` | 2 |
| 3 | `cut11_schema_behavior_test.go` | 218 | `northbound_schema_test.go`（任务分页/通知需活动 WSS/onboarding schema） | 2 |
| 4 | `helpers_test.go` | 346 | `harness_test.go`（跨域基础夹具：freeAddr、startCore、startDemoEnv、startRealTouchpoint、fakeTP） | 2 |
| 5 | `integration_test.go` | 340 | `stream_reliability_test.go`（冷启动缓冲/去重/断线续传/信用收紧/急停阻断） | 2 |
| 6 | `ms02_flow_test.go` | 727 | `orchestration_flow_test.go` | 2 |
| 7 | `ms02_helpers_test.go` | 332 | `orchestration_harness_test.go` | 2 |
| 8 | `ms02_transport_test.go` | 535 | `touchpoint_transport_test.go` | 2 |
| 9 | `ms03_audit_test.go` | 178 | `audit_durability_test.go` | 2 |
| 10 | `ms03_budget_quota_test.go` | 562 | `governance_budget_test.go` | 2 |
| 11 | `ms03_retention_test.go` | 456 | `retention_cleanup_test.go` | 2 |
| 12 | `ms03_unknown_comp_test.go` | 286 | `orchestration_unknown_compensation_test.go` | 2 |
| 13 | `ms04_multitouch_test.go` | 333 | `touchpoint_multiplex_test.go` | 2 |
| 14 | `ms05_security_test.go` | 1,141 | `security_mtls_test.go`（mTLS 夹具 + `TestMS05MTLSIntegration` + `TestMS05ControlPlaneMTLS`）+ `security_identity_test.go`（`TestMS05TokenExchangeAndVerification` + `TestMS05SensitivityDefaultsAndOwnerless`）+ `security_control_auth_test.go`（`TestMS05ControlPlaneAuthRolesAndApprovals` + `controlReq` 等） | 3 |
| 15 | `ms06_adapters_test.go` | 484 | `northbound_adapters_test.go` | 2 |
| 16 | `ms06_e2e_test.go` | 325 | `northbound_temporal_e2e_test.go` | 2 |
| 17 | `ms06_flow_test.go` | 689 | `northbound_flow_test.go` | 2 |
| 18 | `ms06_helpers_test.go` | 1,039 | `northbound_stub_backend_test.go`（`stubTask`/`stubIdem`/`stubBackend`，约 27–829 行）+ `northbound_harness_test.go`（`newTestHubServer`、REST/WS 调用助手，约 831 行起） | 3 |
| 19 | `ms06_protocol_test.go` | 513 | `northbound_protocol_test.go` | 2 |
| 20 | `ms07_console_api_test.go` | 718 | `console_api_test.go` | 2 |
| 21 | `ms07_console_ui_driver.mjs` | 934 | `console_ui_driver.mjs`（`ms07_ui_e2e_test.go` 内 `filepath.Abs` 路径同批更新） | 2 |
| 22 | `ms07_e2e_helpers_test.go` | 178 | `console_e2e_harness_test.go` | 2 |
| 23 | `ms07_e2e_real_test.go` | 283 | `console_estop_takeover_test.go` | 2 |
| 24 | `ms07_ui_e2e_test.go` | 317 | `console_ui_e2e_test.go` | 2 |
| 25 | `ms08_context_test.go` | 359 | `context_assembly_test.go` | 2 |
| 26 | `ms08_helpers_test.go` | 50 | `memory_situation_harness_test.go`（实测被 ms08 多个文件共用 20–36 处） | 2 |
| 27 | `ms08_memory_test.go` | 375 | `memory_lifecycle_test.go` | 2 |
| 28 | `ms08_perf_test.go` | 106 | `situation_perf_test.go` | 2 |
| 29 | `ms08_rework_test.go` | 847 | `memory_authorization_test.go`（`TestMS08ReworkMemoryAuthorizationAndScope`、DEC01 normalization 迁出到 patterns）+ `situation_isolation_test.go`（`TestMS08ReworkSituationIsolationSanitizationAndCorrection`、`TestMS08ReworkContextCacheInvalidationAndKeys`、`TestMS08ReworkUnknownSensitivityFailClosed`）+ `takeover_concurrency_test.go`（`TestMS08ReworkListTakeoversConcurrentWriter`）；共享 `reworkEnv` 助手并入 `memory_situation_harness_test.go` | 3 |
| 30 | `ms08_round3_test.go` | 562 | `situation_corrections_test.go`（SituationCorrectAuthorization、SubscriptionIsolation、ReconcilePreservesSensitiveMarkers、AnomalyCountVisibility、TrimmedCacheExpiry、CorrectionMetadataRedaction）+ `situation_sensitivity_test.go`（NorthboundUnknownSensitivityFailClosed 等）+ `memory_roles_test.go`（MemoryRoleAndRejectedReactivation）+ DEC01 用例 → `memory_content_patterns_test.go` | 3 |
| 31 | `ms08_round4_test.go` | 204 | `situation_reason_policy_test.go`（SituationReasonPolicy、IntentEntryPolicy）+ DEC01PatternExpansion → `memory_content_patterns_test.go` | 3 |
| 32 | `ms08_round5_test.go` | 459 | `memory_episodic_redaction_test.go`（InternalEpisodicRedactionAndAudit）+ `funnel_trigger_policy_test.go`（EstopAndAdminReasonEntry、FunnelDefaultAndTemplateValidation）+ DEC01ClassesAndFalsePositives → `memory_content_patterns_test.go` | 3 |
| 33 | `ms08_round6_test.go` | 906 | `memory_episodic_policy_test.go`（StructuralEpisodicNoFreeText、NormalTextsAndEntries、EpisodicCorrectionNoFreeText）+ `memory_semantic_policy_test.go`（CredentialHardRejectAndSemanticScope、IdentifierValidation）；`r5env` 夹具并入 `memory_situation_harness_test.go` | 3 |
| 34 | `ms08_round7_test.go` | 434 | `memory_reference_policy_test.go`（ProgramRefBoundary、EpisodicExternalFieldsAndCorrection、MemoryUsageNoQueryText、MemoryOnlyFileNoMarker、NormalFlowRegression） | 2 |
| 35 | `ms08_situation_test.go` | 456 | `situation_lifecycle_test.go` | 2 |
| 36 | `ms09_control_gate_test.go` | 956 | `release_gate_harness_test.go`（`ms09*` 夹具/HTTP 助手）+ `release_gate_http_test.go`（PolicyBudgetModelProfileHTTP、FailClosedMissingSet）+ `release_gate_rejection_test.go`（RejectsBelowThreshold、PolicyBudgetInheritStrictSandboxAndDigest、RejectsNoncompliantCandidates） | 3 |
| 37 | `ms09_eval_test.go` | 495 | `eval_runner_test.go` | 2 |
| 38 | `ms09_helpers_test.go` | 285 | `observability_harness_test.go`（实测仅 `ms09_observability_test.go` 使用） | 2 |
| 39 | `ms09_observability_test.go` | 332 | `observability_test.go` | 2 |
| 40 | `ms09b_test.go` | 843 | `inference_anspire_test.go`（AdapterRequestsAndAccounting、Retry429QuotaAndErrors、GuardsSensitivityAndDLP、ConfigValidationProductionGatewayBoundary、ProductionGatewayHostAllowlist）+ `inference_skill_plan_test.go`（SkillMDDrivenPreparePlanAndRealModel、EvalProviderSkillContentOnlyAndFeedback） | 3 |
| 41 | `ms10_backup_test.go` | 452 | `backup_restore_test.go` | 2 |
| 42 | `ms10_isolation_test.go` | 88 | `postgres_harness_test.go`（`TestMain` + PG 库名隔离助手） | 2 |
| 43 | `ms10_migration_test.go` | 242 | `migration_test.go` | 2 |
| 44 | `ms10_multi_instance_test.go` | 301 | `multi_instance_test.go` | 2 |
| 45 | `ms10_residuals_test.go` | 514 | `runtime_policy_test.go`（预算扩展边界、运行时策略规则、白名单形态）+ `eval_defaults_test.go`（eval 默认值/集合路径、延迟阈值、结果不变量）+ `asset_security_test.go`（资产内容根/UNC、anspire 跨主机重定向、提示规则资产凭证） | 3 |
| 46 | `ms10_rework_b_test.go` | 349 | `migration_verify_test.go`（MigrationVerifyShadowTypedContent、MigrationDropsLegacyTables）+ `temporal_namespace_test.go`（TemporalManifestConsistency、NamespaceHealthCheck）+ `backup_restore_test.go`（ObjectDigestAndRestoreVerification 并入） | 3 |
| 47 | `ms10_rework_test.go` | 1,013 | `approval_atomicity_test.go`（ApprovalAtomicCrossInstance）+ `dispatcher_lease_test.go`（DispatcherLeaseFence、DispatcherLeaseLossCancelsInflight、FunnelAtomicPreemption、RelayAuth）+ `registry_lease_test.go`（RegistryLeaseRebuildAndConnGuard、RegistryRegisterGuard、RegistryRefreshLeaseMissing、MemoryRegistryRegisterGuard）+ `gateway_register_test.go`（GatewayStaleRegisterDecision + 合并 `ms10_rework_unavailable` 的 UnavailableRegisterDecision）；PG 夹具 → `postgres_harness_test.go` | 3 |
| 48 | `ms10_rework_unavailable_test.go` | 244 | 并入 `gateway_register_test.go` | 3 |
| 49 | `ms10_sandbox_test.go` | 273 | `sandbox_execution_test.go` | 2 |
| 50 | `ms10_store_contract_test.go` | 323 | `store_contract_test.go` | 2 |
| 51 | `ms10_temporal_test.go` | 408 | `temporal_durability_test.go` | 2 |
| 52 | `r03_metadata_test.go` | 638 | `protocol_metadata_compat_test.go` | 2 |
| 53 | `r04_northbound_compat_test.go` | 740 | `northbound_compat_test.go` | 2 |
| 54 | `r05_approval_ops_test.go` | 642 | `approval_batch_test.go`（BatchApprovalPartialSuccess、BatchApprovalDeniedPerItemIsolation）+ `approval_notify_test.go`（ApproverMultiLevelResolution、SLADefaultAndNotifyEndToEnd、NotifyDisabledNoDelivery、NotifyAsyncBypassDoesNotBlockApproval） | 3 |
| 55 | `r06_inference_guardrails_test.go` | 745 | `inference_guardrails_test.go` | 2 |
| 56 | `r07_reliability_test.go` | 367 | `touchpoint_health_test.go` | 2 |
| 57 | `r08_evidence_metrics_credentials_test.go` | 762 | `evidence_metrics_credentials_test.go` | 2 |
| 58 | `r13_discovery_test.go` | 189 | `discovery_index_test.go` | 2 |
| 59 | `r13_onboarding_test.go` | 225 | `onboarding_contract_test.go` | 2 |
| 60 | `r14_r15_test.go` | 629 | `auth_audit_test.go`（AuthDeniedAuditChain、AuditFailureUsesExistingOutbox）+ `task_input_rest_test.go`（TaskInputRESTSemantics、OnboardingDocs 并入 `onboarding_contract_test.go`） | 3 |
| 61 | `r16_optimization_test.go` | 192 | `wakeup_quota_test.go`（WakeupTotalLimitSplitAndLegacyMapping、WakeupTotalLimitEnforcedSeparatelyFromPerTaskBudget）+ `context_packet_test.go`（PromptPacketOmitsToolSchemaDigest） | 3 |
| 62 | `r17_fault_fixes_test.go` | 587 | `cert_monitor_test.go`（CertMonitorThresholdsAndDedup、CertMonitorAppAlertPipelineAuditEvent）+ `retention_cleanup_test.go`（RetentionDryRunAndCleanup、RetentionCleanupEndpointDryRun 并入）+ `wakeup_recovery_test.go`（WakeupAlertsStopAndRestart、WakeupExhaustedModeContinue）+ `runtime_policy_persistence_test.go`（RuntimePolicyAndBudgetPersistenceAcrossRestart）+ `readonly_check_test.go`（ReadonlyCheckConfigDrivenAndUnconfigured） | 3 |
| 63 | `r18_quarantine_test.go` | 282 | `quarantine_state_test.go` | 2 |
| 64 | `r18_selfanchor_test.go` | 738 | `selfanchor_runtime_test.go` | 2 |
| 65 | `r19_bridge_test.go` | 190 | `bridge_delegation_test.go` | 2 |
| 66 | `r19_cross_test.go` | 209 | `bridge_cross_sensitivity_test.go` | 2 |
| 67 | `r19_helpers_test.go` | 473 | `bridge_harness_test.go` | 2 |
| 68 | `r19_quarantine_test.go` | 169 | `bridge_quarantine_test.go` | 2 |
| 69 | `r20_admin_test.go` | 136 | `bridge_admin_test.go` | 2 |
| 70 | `r20_console_ui_driver.mjs` | 477 | `bridge_ui_driver.mjs`（`r20_ui_e2e_test.go` 内路径同批更新） | 2 |
| 71 | `r20_helpers_test.go` | 281 | `bridge_console_harness_test.go` | 2 |
| 72 | `r20_invite_test.go` | 286 | `bridge_invite_test.go` | 2 |
| 73 | `r20_ui_e2e_test.go` | 141 | `bridge_ui_e2e_test.go` | 2 |

说明：

- 行数取自现状（近似行数，含注释禁令下无注释的代码与空行）；拆分行以最终文件概念为准，不要求逐行平均。
- 改 `tests/` 文件名会断开 `docs/design/system-design.md`（59 处）、`roadmap.md`（41 处）、`ms11-decision-gate.md`（5 处）、`architecture-v7.md`（3 处）、`system-review-r1.md`（2 处）、`proto/touchpoint/v1/PROTOCOL.md`（1 处）中的文件路径文本引用——批 2/3 同批更新这些引用并重生成对应 HTML。`architecture-v7.md` 是用户拍板保留的架构文档？按 SCOPE-05 不得改动 `docs/architecture-v3.*` 及其伴生文件；`architecture-v7.md` 是否允许改路径引用需在批 2 前请示或只保留旧名注记（见 §7.3 风险）。至少 `system-design`/`roadmap`/`ms11`/`system-review`/`PROTOCOL` 五个非冻结文档要更新；`architecture-v7.md` 的 3 处若禁止改，在 CR 映射表留旧名说明由 `git log` 追溯。
- 函数名不改：例如 `TestMS07ConsoleUIEndToEnd`、`TestR20ConsoleUIBridgeEndToEnd` 保持，避免 roadmap/验收证据字符串失效；新测试命名遵循 NAME-08（不带里程碑前缀）。

---

## 4. 超大文件清单与按概念拆分方案

阈值：800 行触发拆分评审，1,200 行必须拆分（规范 ORG-11）。实测 >800 行共 27 个 `.go`（20 非测试 + 7 测试），另有 `web/console/app.js` 6,464 行与 `styles.css` 1,721 行（前端见 §6）。

### 4.1 非测试 `.go`（20 个，按行数降序）

| 文件 | 行数 | 多概念证据 | 拆分目标（按概念，全部同包纯移动） | 批次 |
| --- | ---: | --- | --- | --- |
| `northbound/server.go` | 2,718 | REST 路由/鉴权/发现/上传/任务/审批/OOB/态势记忆/控制台数据/急停接管/WS 会话/事件分发 11 类 | `server.go`（Options/Server/New/setters/生命周期/路由）、`auth.go`、`discovery.go`（discovery/agent-card/upload）、`tasks_rest.go`、`approvals_rest.go`、`oob.go`、`situation_memory_rest.go`、`console_data_rest.go`（registry/capabilities/audit/events/pipeline/receipts/unknown）、`estop_takeover_rest.go`（estop/takeover/topology/notifications）、`ws_session.go`、`event_dispatch.go` | 7 |
| `core/hub/service.go` | 2,469 | 鉴权/角色、意图、审批+break-glass+提醒、接管、急停、任务查询、态势查询、能力/注册表、成本、审计/unknown、ticket、事件轮询 12 类 | `service.go`（Deps/Service/New/clock/auditRecord）、`auth.go`、`intent.go`、`approval.go`、`takeover.go`、`estop.go`、`task_query.go`、`situation_query.go`、`capabilities.go`、`cost.go`、`audit_query.go`、`ticket.go`、`events.go`；`types.go` 33 类型按概念并入上述文件 + `backend.go`（Backend/子接口） | 6 |
| `core/gateway/gateway.go` | 2,341 | 连接对象、统计、TLS/CRL、流握手、注册/清单变更、心跳/事件、信用、回执/ACK、技能调用、命令等待、策略推送、排空/退役、重放/吊销 13 类 | `gateway.go`（Gateway/New/生命周期）、`stats.go`、`conn.go`、`tls.go`、`channel.go`、`register.go`、`heartbeat_event.go`、`credit.go`、`receipt.go`、`skill_call.go`、`command.go`、`policy_push.go`、`drain.go`、`replay_cert.go` | 6 |
| `core/control/http.go` | 2,143 | 控制面装配/鉴权、查询、审批、急停、管理动作、策略预算模型、资产、任务运维/保留/隔离、接管、token 交换、桥管理 11 类 | `http.go`（Deps/Server/New/routes/auth/写助手）、`queries.go`、`approvals.go`、`estop.go`、`admin_ops.go`、`policy.go`、`assets.go`、`task_admin.go`、`takeover.go`、`token_exchange.go`；桥管理 handler 并入既有 `bridge_admin.go` | 7 |
| `core/orchestration/activities.go` | 1,860 | 活动骨架/终态、PreparePlan、ReloadSkill、PrepareStep/CreateApproval、ExecuteStep、ReconcileStep、清单/技能校验助手 7 类 | `activities.go`（Activities/端口/输入输出/状态与终态活动）、`prepare.go`（PreparePlan/ReloadSkill/PrepareStep/CreateApproval）、`execute_step.go`（ExecuteStep/toolFailureClass）、`reconcile.go`（ReconcileStep/接管冻结/回执校验）、`manifest.go`（manifest*/context*/parseSkillRef/verifySkillDocument/appendUnique） | 4 |
| `core/situation/ingest.go` | 1,820 | 修订/计数、payload 取值/脱敏、marker、事件写入/upsert 六对象、对账、指纹、人工纠正、基线读取 8 类 | `ingest.go`（ApplyEvent/ApplyBatch/applyEventTx/upsert*Tx/refreshEntityAnomalyCountsTx）、`payload.go`（取值/解码/sanitize/marker/修订与计数）、`reconcile.go`（MarkStale/Reconcile/Maintain/指纹）、`correction.go`（CorrectionKey/validate/sanitize/Correct/loadBaseRaw*） | 5 |
| `core/config/config.go` | 1,505 | 根配置+安全+推理+运行时存储+治理预算触发审批等 5 个配置域；`ApplyDefaults` 405 行、`Validate` 150 行按域混合 | `config.go`（Config/Load/EffectiveTokenTTLMaxMs/IsLoopbackAddr + 调用分域默认/校验）、`security_config.go`、`inference_config.go`（+`ValidateInference`）、`runtime_config.go`（Resilience/Planning/Assets/Storage/Registry/ObjectStore/Eval/Policy/Observability/Situation/CertMonitor/Temporal/ColdStart/Credit/Heartbeat/Retention/Compensation/Audit 及其默认/校验）、`governance_config.go`（Funnel/Storm/Trigger/Condition/Budget/Quota/Approvers/Approvals/Notify/Command/Reconcile/Health/Approval 及其 `Effective*`/校验）；`ApplyDefaults`/`Validate` 按域抽子函数，字段与顺序逐字等价 | 8 |
| `core/eval/runner.go` | 1,388 | 集合运行/报告/回归/百分位、单用例执行、步骤执行与效果应用、期望断言、辅助 | `runner.go`（Options/RunSet/质量/报告ID/回归/百分位/门禁码/审批人选择）、`case_run.go`（runCase/期望/敏感度辅助）、`steps.go`（runSteps/applyEffect） | 8 |
| `core/memory/memory.go` | 1,347 | 服务/常量/类型、内容校验、写入（语义/程序/情景/纠正）、检索可见性、评审/纠正、用量 6 类 | `memory.go`（Service/New/clock/修订/摘要/记录存取）、`content.go`（ValidateContent*/敏感度/类别限制）、`add.go`（AddSemantic/AddProcedural/RecordTaskTerminal/RecordCorrectionEvent）、`query.go`（Visible/Retrieve/Get）、`review.go`（Review/Correct）、`usage.go`（RecordUsage/ListUsage） | 5 |
| `shared/obs/recorder.go` | 1,291 | Recorder/序列、指标（Counter/Gauge/Histogram/Snapshot/Overview/TraceSpans）、日志、Span、OTLP 导出 5 类 | `recorder.go`（Recorder/New/单例/生命周期）、`metrics.go`（指标读写/快照/聚合/Overview/TraceSpans）、`log.go`（LogEntry/Log/LogWithContext）、`span.go`（合并既有 25 行 `span.go`：SpanHandle/StartSpan/recordSpan）、`otlp.go`（configure/exporter/Export*/payload/recordExportResult） | 8 |
| `scripts/run-demo/runner/main.go` | 1,264 | 进程/构建/准备/启动/停止/日志、场景（`scenario()` 465 行）、北向 trace、JSON 状态助手 | `main.go`（demo/构建/进程/API/等待）、`scenario.go`、`northbound_trace.go`、`stats.go`；批 9 与 `restart-e2e` 共用夹具抽到 `scripts/e2e/harness` | 9 |
| `core/selfanchor/tools.go` | 1,076 | 幂等/回执/恢复、PEP 校验执行、工具读写（status/processes/disk/log）、探针、重启原语、脱敏/摘要 6 类 | `tools.go`（幂等/回执/recoverPending/PEP/restart/reconcile/cancel/token+approval 校验）、`read_tools.go`（status/processes/disk/log/脱敏/摘要）、`probes.go`（defaultProcessProbe/defaultDiskFree/defaultProbe/pid 探针）、`restart.go`（ProcessRestartPrimitive/Available/Trigger） | 8 |
| `core/bridge/invite.go` | 1,069 | 邀请、加入请求/状态、加入客户端轮询、管理概览 4 类 | `invite.go`（邀请创建/解析/列出/失效/限速/证书指纹/校验）、`join.go`（Join* 类型、handleJoinRequest/Status、DecideJoinRequest、AdminJoin*）、`join_client.go`（certPinnedClient/postJoinJSON/StartJoin/poll*）、`AdminOverview` 并入既有 `admin.go` | 6 |
| `core/orchestration/workflow.go` | 908 | 20+ 工作流信号/输入输出类型；`TaskWorkflow` 单函数约 650 行 | `workflow.go`（类型 + `TaskWorkflow` 入口 + `splitCancelDetail`）、`workflow_plan.go`（计划/准备阶段）、`workflow_execute.go`（审批等待/执行/对账阶段）、`workflow_cancel.go`（取消/输入处理）；**必须保持命令顺序逐字一致并跑 Temporal 重放兼容测试** | 4 |
| `core/app/app.go` | 899 | 装配/构造、北向与控制面启动、situation 循环、清理循环、模型档位、运维操作 | `app.go`（Options/App/New/Stop/访问器）、`northbound_setup.go`（buildRegistry/buildNotifier/startNorthbound）、`situation_loop.go`（runtimeModelProfile/Tier、registrySnapshots、runSituationLoop）、`app_ops.go`（SignalInput/RequestCancel/RestartSignal/ResolveUnknown/CompensateTask/RunCleanup/RecordTerminalTask/runCleanupLoop） | 8 |
| `core/governance/governance.go` | 882 | 策略规则/need、急停、接管、唤醒配额、权限/敏感度、请求人令牌、步骤计划/凭证校验/GateError 7 类 | `governance.go`（Governance/New/策略/审批需求/隔离/KeyPair）、`estop.go`、`takeover.go`、`wakeup.go`、`permission.go`、`token.go`、`step.go`（StepInput/StepPlan/Prepare*/Authorize*/ValidateApprovalCredential/GateError） | 4 |
| `core/bridge/delegate.go` | 919 | 技能描述/获取、核心消息路由、令牌/审批校验、幂等/出站记录、PEP 执行/委托、对账/取消、peer 任务绑定 7 类 | `delegate.go`（HandleCoreMessage/技能/命令入口/校验）、`delegate_idem.go`（idem/out 记录、replay、sendApprovalRequest）、`delegate_exec.go`（pepExecute/executeDelegate/receipt 构造）、`delegate_reconcile.go`（handleReconcile/handleCancel/peer 任务查询） | 6 |
| `core/bridge/bridge.go` | 880 | 构造/KV/审计/目录状态、peer 循环、HTTP 客户端/令牌、状态/隔离 4 类 | `bridge.go`（Options/Bridge/New/生命周期/kv/audit）、`peer_loop.go`、`peer_state.go`（Catalog/状态/事件/peer 查询）、`peer_http.go`；`types.go` 拆分：协议 DTO+常量 → `protocol.go`、委托记录 → `delegate_records.go`、`quarantineRecord` → `quarantine.go`、`crossStats` → `cross.go`、`Catalog*` → `bridge_catalog.go`、`BridgeError` → `bridge.go` | 6 |
| `touchpoint/touchpoint.go` | 910 | 构造/生命周期/清理、健康探针、技能发布/清单 diff、状态 4 类 | `touchpoint.go`（Touchpoint/counters/New/Run/Close/Cleanup）、`health.go`（health server/healthz/readyz）、`skills_publish.go`（watchSkillSource/PublishSkills/manifestDiff/BuildManifest/工具视图）、`status.go`（TPStatus/Status/技能消息处理/密钥访问器） | 8 |
| `core/situation/query.go` | 822 | 查询主流程（`Query` 433 行）+ 纠正叠加/异常计数 | `query.go`（callerRank/staleNow/Query/SensRank）、`correction_overlay.go`（loadCorrectionsTx/apply*Correction/correctionMap/anomalyCounter/visibleAnomalyCounterTx） | 5 |

### 4.2 测试 `.go` 超大文件（7 个）

| 文件 | 行数 | 拆分目标（见 §3.2 映射） | 批次 |
| --- | ---: | --- | --- |
| `tests/ms05_security_test.go` | 1,141 | `security_mtls_test.go` / `security_identity_test.go` / `security_control_auth_test.go` | 3 |
| `tests/ms06_helpers_test.go` | 1,039 | `northbound_stub_backend_test.go` / `northbound_harness_test.go` | 3 |
| `tests/ms10_rework_test.go` | 1,013 | `approval_atomicity_test.go` / `dispatcher_lease_test.go` / `registry_lease_test.go` / `gateway_register_test.go`（并入 unavailable） | 3 |
| `tests/ms09_control_gate_test.go` | 956 | `release_gate_harness_test.go` / `release_gate_http_test.go` / `release_gate_rejection_test.go` | 3 |
| `tests/ms08_round6_test.go` | 906 | `memory_episodic_policy_test.go` / `memory_semantic_policy_test.go`（DEC01 系列合并到 `memory_content_patterns_test.go`） | 3 |
| `tests/ms08_rework_test.go` | 847 | `memory_authorization_test.go` / `situation_isolation_test.go` / `takeover_concurrency_test.go` | 3 |
| `tests/ms09b_test.go` | 843 | `inference_anspire_test.go` / `inference_skill_plan_test.go` | 3 |

### 4.3 接近阈值（800 行以下，暂不强制拆）

`core/governance/approval.go` 743、`tests/r08_evidence_metrics_credentials_test.go` 762、`tests/r06_inference_guardrails_test.go` 745、`tests/r04_northbound_compat_test.go` 740、`tests/r18_selfanchor_test.go` 738、`tests/ms02_flow_test.go` 727、`core/gateway/relay.go` 721、`tests/ms07_console_api_test.go` 718、`scripts/restart-e2e/runner/scenarios.go` 707、`scripts/restart-e2e/runner/main.go` 702、`core/orchestration/workflow_test.go` 696、`tests/ms06_flow_test.go` 689、`touchpoint/skills.go` 685、`touchpoint/channel.go` 676、`shared/identity/jwt.go` 656、`tests/r03_metadata_test.go` 638、`tests/r14_r15_test.go` 629。这些文件在后续功能改动触及对应概念时顺带按概念拆，不单独排期（`approval.go` 若增长超 800 行按 concept 拆审批人级别/凭证/取消）。注意 `tests/ms02_flow_test.go` 727 行在批 3 之后仍按概念改名已处理（改名为 `orchestration_flow_test.go`），无需拆。

---

## 5. 结构体定义与方法定义：Go 惯例结论与多概念清单

### 5.1 要不要把结构体定义和方法定义分文件？

**不要按「定义 / 方法」分文件，也不要设 `types.go` + `methods.go` / `models.go` + `service.go` 这种语法角色分法。** Go 里的标准做法是**按概念分文件**：一个文件承载一个领域概念的类型（struct/interface/const）、构造函数、方法、专用未导出 helper；文件名就是概念名。

- 标准库证据：`net/http` 的 `server.go` 里是 `Server` 类型及其全部方法，`client.go` 是 `Client` 及方法，`transport.go` 是 `Transport` 及方法；`encoding/json` 按 `encode.go`/`decode.go`/`stream.go` 功能分；不是 `types.go`+`methods.go`。
- 理由：Go 按包编译、方法必须与类型同包；把类型集中到 `types.go` 只会制造"声明与实现两张皮"、增大跨文件跳转、掩盖多概念堆叠；按语法角色分文件还会让 `git blame`/review 与概念内聚脱节。
- 例外：真正跨多个概念共享的对外契约类型/接口（如 `core/eval/types.go` 的 EvalSet/Report/Feedback/ReleaseDecision 属同一评测契约族）可放 `types.go`/契约文件，但须 ≤400 行、单一内聚契约族、不混内部状态记录；超限或跨 ≥3 个独立概念必须拆。`core/hub/types.go`（33 类型/8+ 概念）与 `core/bridge/types.go`（协议 DTO + 内部记录）就是反例。

### 5.2 多概念堆叠清单（除 §4 大文件外）

| 文件 | 行数 | 混入的概念 | 重组方案 |
| --- | ---: | --- | --- |
| `core/hub/types.go` | 312 | Identity/Attachment/TaskHint/Intent*、Approval*（11 个类型）、CancelResult、Takeover*、EstopResult、TaskFilter、ResolveUnknownRequest、Event、DegradationRecord、AuthDeniedRecord、Backend/Capability*/Cost* 接口 | 按概念拆入 `intent.go`/`approval.go`/`takeover.go`/`estop.go`/`task_query.go`/`events.go`/`cost.go`/`capabilities.go`/`auth.go`；契约接口集中到 `backend.go`（≤150 行），随批 6 |
| `core/bridge/types.go` | 300 | 6 组常量 + 协议 DTO（Hello/Heartbeat/Delegation/Cross/Situation/Catalog/BridgeError）+ 内部记录（delegIn/Out、bridgeIdem、quarantine、crossStats） | `protocol.go` + `delegate_records.go`；`quarantineRecord` 入 `quarantine.go`，`crossStats` 入 `cross.go`，`Catalog*` 入 `bridge_catalog.go`；随批 6 |
| `core/eval/types.go` | 289 | 20 类型但同属评测契约族（集合/用例/期望/结果/报告/反馈/发布决策） | 保留（符合 ORG-09 契约族例外；若增长 >400 行按 集合/结果报告/反馈发布 拆） |
| `core/governance/approval.go` | 743 | 审批记录/审批人级别/创建/决定/凭证签发/PEP 审批/取消（6 概念，尚在同一审批主概念内） | 暂不拆；超 800 行时拆 `approval.go`（记录/创建/决定）+ `approval_approvers.go` + `approval_credential.go` + `approval_pep.go` |
| `core/bridge/delegate.go` ↔ `core/selfanchor/tools.go` | 919 / 1,076 | 两边重复 `validateToken`/`validateApproval`/`scopeCovers`/`sensitivityCovers`/`pepExecute`/`replayReceipt` 约 200 行 | 不在纯移动批合并；登记后续安全评审项（共享 PEP 库需独立设计/评审） |
| `scripts/run-demo/runner/main.go` ↔ `scripts/restart-e2e/runner/main.go` | 1,264 / 702 | 进程管理/构建/等待/HTTP/JSON 助手镜像约 380–410 行 | 批 9 抽 `scripts/e2e/harness`，两个 runner 改为调用；保持日志输出与超时不变 |
| `core/hub/service.go` / `northbound/server.go` / `core/control/http.go` / `core/gateway/gateway.go` / `core/orchestration/activities.go` / `core/situation/ingest.go` / `core/governance/governance.go` / `core/bridge/{invite,delegate,bridge}.go` / `core/selfanchor/tools.go` / `touchpoint/touchpoint.go` / `core/config/config.go` | §4 | 均为一个"服务 struct"+ 多个域 handler/方法堆叠 | 按 §4 逐文件概念拆分；每个新文件包含该概念的类型+方法+专用 helper |

---

## 6. 前端：现状、Preact + htm 组件树与分批迁移方案

### 6.1 现状审计（证据）

- `web/console/index.html` 88 行：单个 `<script src="app.js?v=20261228m" defer>`（非 module），`<link rel="stylesheet" href="styles.css?v=...">`；无框架、无构建。
- `web/console/app.js` 6,464 行 / 330,772 字节：整体一个 `(() => { "use strict"; … })();`；0 个 `import`/`export`；核心由可变 `state`、`renderApp()`、`refreshAll()`（约 920–1060 行）、`handleAction()`（约 230 行 switch）、手写 `e()`/`svgEl()` DOM 构造、逐视图 `renderX()` 组成。
- `web/console/styles.css` 1,721 行 / 128,032 字节：单文件包含 tokens/基础/shell/全部 L1–L3 视图/弹窗/响应式；无外链资源。
- **数据真实性**：生产控制台是真实数据——`fetch` 封装 `api()` 调 `/hub/v1/pipeline`、`/hub/v1/events`、`/hub/v1/tasks`、`/hub/v1/approvals`、`/hub/v1/unknown`、`/hub/v1/audit`、`/hub/v1/situation`、`/hub/v1/memories`、`/hub/v1/estop`、`/hub/v1/takeover`、`/hub/v1/receipts`、`/hub/v1/registry`、`/hub/v1/bridge-admin/overview`、`/hub/v1/topology`（`app.js:977-990`），`new WebSocket(wsUrlFor(base))`（`app.js:702`）做实时推送。**假数据只在 `docs/design/prototype/`（设计期静态原型，`data.js`/`app.js`/截图；`core/app` 默认 `ConsoleDir=web/console`，不被生产控制台加载）**——保留不动。
- 现有 CSP（`northbound/adapters/console/console.go:11`）：`default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self' ws: wss:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'`；当前 app.js 0 处 `innerHTML`/`eval`/`new Function`/内联 `onclick=`，CSP 基线干净。
- 静态服务限制：`console.go` 的 `switch name { case "index.html", "app.js", "styles.css": }` 只放行 3 个平面文件，任何子目录/子路径全部 404；`tests/ms07_console_api_test.go:161` 断言 `app.js`、`styles.css` 可服务且 `/console/unknown.js` 与路径穿越 404。拆 ES modules 必须同批改这里的白名单（CSP 不改）。

**问题归纳**：

1. **单文件巨石**：所有常量、状态、WS、API、格式化、全部视图、弹窗、动作都在 1 个 IIFE 里；改一个页面必须理解 6,464 行作用域。
2. **命令式状态同步**：`refreshAll()` 里存在 in-flight 合并早退路径（历史「审批自动跳下一条」竞态的根因），各视图依赖 `scheduleRender()`/手工 DOM 更新，易出现读取旧待办、焦点错位、局部未刷新。
3. **无组件模型**：`e()` 手写 vnode 式 DOM、每个视图函数自己组装字符串/节点，重复的 badge/table/card 模式散落；无生命周期/依赖追踪。
4. **测试驱动依赖 DOM 细节**：`ms07_console_ui_driver.mjs`（934 行）与 `r20_console_ui_driver.mjs`（477 行）通过 CDP+`querySelector`/`innerText`/`data-action` 驱动，并用包装 `window.fetch` 的 `waitHubQuiet(250)` 等待后台刷新静默（`ms07_console_ui_driver.mjs:319-330`）。

### 6.2 用户拍板（2026-12-29 17:00）与硬约束

- 技术栈：**Preact + htm**；两个库以**固定版本的本地 ES module 文件**放 `web/console/vendor/`（供应商固定、可审计、离线）；**不引入 node/npm/打包链**；**CSP 不放宽**；部署仍是纯静态文件（`console.Handler` 切根到 `web/console`）。
- 落地前核对（本次已做）：`htm@3.1.1` 的 `dist/htm.module.js` 为纯运行时模板解析器（状态机 + 缓存），源码**无 `eval`、无 `new Function`**；Preact 10.x ESM 构建同样无动态代码求值；在 `script-src 'self'` 下通过相对路径 HTML 模板（`htm.bind(h)`）即可运行，不需要内联 `<script>`、内联 `importmap` 或 `unsafe-eval`。`preact@10.25.4` 的 `dist/preact.module.js` 已确认存在（HEAD 200）；落地时固定 Preact 10.25.4 + hooks 10.25.4 + htm 3.1.1，并在 `vendor/manifest.json` 记录版本、来源 URL、SHA256、许可证（三者均 MIT）。
- 本刀**不下载、不写入 vendor 文件**；F0 批次才落地。

### 6.3 目标模块树（Preact 组件树 + 原生 ES modules，零构建）

结构（43 个应用 JS 文件 + 3 个 vendor ESM + `manifest.json`；单模块目标 ≤500 行；`app.js` 入口 ≤120 行）：

```
web/console/
  index.html                 静态壳 + 单一 <script type="module" src="app.js?v=...">
  styles.css                 F0–F6 原样保留；F7 可选按层拆（tokens/base/shell/components/views）
  app.js                     入口（≤120 行）：import <App/> + render；挂载与全局错误边界
  vendor/
    preact.module.js         固定版本（落地时写入并记录 SHA256）
    hooks.module.js
    htm.module.js
    manifest.json            版本/来源/许可证/SHA256（严格 JSON，无注释）
  lib/
    html.js                  htm.bind(h) 导出 html、Fragment
    format.js                时间/倒计时/哈希/状态/事件/审计人类可读文案（原 211–390、1527–1710 中的纯函数）
    dom.js                   copyText/download 导出等少量 DOM 工具（无渲染树操作）
  api/
    client.js                ApiError、api()、base/token 会话头、统一错误映射
    connection.js            WebSocket 连接/重连/订阅/推送帧/欢迎与降级（原 622–920、1611–1690）
  state/
    store.js                 单一 store + reducer/订阅 + 纯选择器（taskById、approvalsForTask、todoItems、activeTakeover*、findEstop 等）
    selectors.js             视图模型派生（touchpoints、bridge peers、module/audit feed、event/audit human 映射）
    refresh.js               拉取调度器：请求代次/合并、原子 commit、inflight/busy 状态导出（取代 refreshAll 早退逻辑）
    session.js               login/logout/sessionExpired、roles/perms/readOnly/can*
  components/
    Badges.js                chip/badge/status/sideEffect/sensitivity/risk/health
    Primitives.js            Card/KV/Fact/SimpleTable/MonoList/PillList/EmptyBox/ViewHead/RouteButton/ActionButton/ReadOnlyBanner/IdBox/Toast
    Modal.js                 通用弹窗外壳（遮罩/键盘/焦点约束）
  views/
    App.js                   shell：登录门、侧栏导航、顶栏、路由出口、banner、toast、modal 根（原 1712–1910 + 5085–5552）
    LoginView.js             #login-view 表单（原 6367–6444）
    TodoView.js              待我处理 + 决策简报 + 星桥加入简报 + 审批/unknown/接管动作条（原 2720–3186）
    TimelineView.js          任务时间线（原 3187–3411）
    TouchpointView.js        星锚详情（原 3412–3730）
    map/MapTopology.js       拓扑模型构建 + SVG 节点/边/图例组件 + 缩放平移（原 1911–2176、2385–2558）
    map/MapView.js           总图大屏布局、静默快照、事件流脉冲/回放 hooks（原 1955–2184、2559–2719）
    modules/ModulesView.js   模块页壳与分发（原 3729–3748、4351? 模块共享头部）
    modules/{EventsFunnel,Orchestration,Approval,CommandReceipt,Reconcile,SituationMemory,AuditEvidence,Storage}Module.js  （原 3749–4350）
    manage/ManageView.js     L3 布局与分发（原 4351–4387）
    manage/{Policy,Model,Budget,Roles,Assets,OpsConfig}Page.js（原 4388–4717）
    bridge/BridgeView.js     星桥页（原 4718–4817）
    bridge/BridgeModals.js   邀请/加入/手工指纹/编辑/删除/隔离/审批弹窗（原 4818–5084）
    modals/EstopModal.js     急停弹窗与影响面（原 5120–5420）
    modals/GateModal.js      发布门禁弹窗（原 5421–5487）
  actions/
    tasks.js                 decideApproval/requestBreakGlass/resolveUnknownCombined/engageTakeover/releaseTakeover/runReadonlyCheck/cancelTask
    estop.js                 engageEstop/releaseEstop
    bridge.js                邀请创建/加入提交/手工添加/编辑/启停/隔离/删除/审批
```

关键设计点：

- **声明式状态绑定**：单一 `store.js` 保存规范化数据快照 + 请求元数据；视图只读选择器并渲染组件树。所有异步动作 = 调用 API → 成功/失败提交 store（或使相关 slice 失效触发 `refresh.js` 原子重取）→ 组件重渲染。**没有**手写 `refreshAll()` 提前返回的合并分支：`refresh.js` 以单调请求代次合并并发拉取，过期响应丢弃，提交在一次 reducer 内完成；待办列表和"下一条"由 `todoItems` 选择器推导，`TodoView` 在列表提交后的 `useEffect` 中聚焦下一个待办——审批后自动跳下一条成为状态推导结果，而非 DOM 竞态。
- **DOM 契约保留**：E2E 依赖的 `id`（`login-view`、`app-view`、`login-btn`、`login-token`、`login-base`、`identity-chip`、`ws-status`、`auto-refresh`、`logout-btn`、`login-error`、`core-identity`、`map-topology`、`map-snapshot`、`bridge-own-fp`、`bridge-invite-ack`、`bridge-invite-create-btn`、`bridge-invite-code`、`bridge-join-endpoint`、`bridge-join-code` 等）、`data-action`/`data-route` 属性、关键 class（`.login-card`、`.map-screen`、`.topo-node[data-node-type=…]`、`.snap-card`、`#ws-status.connected`）与 `innerText` 文案在组件中保留；`data-action` 仍挂在按钮上（由组件 onClick 直接绑定动作，不再需要全局 `handleAction` switch，但属性保留给选择器）。
- **CSP 兼容**：只使用本地相对路径 `import`；无内联脚本/样式/import map；`html` 模板仅由 htm 运行时解析；Preact 的 `style` 属性通过 CSSOM 设置而非注入 `<style>` 或 `style=` 字符串；不引入任何 eval/Function 构造。

### 6.4 迁移批次 F0–F7（从 vanilla 单文件到 Preact 组件树）

原则：每批可独立运行/验证/回滚；保持页面与 E2E 断言通过；新旧渲染不得同时写同一 DOM 区域；每批结束删除被替换的旧路径。UI E2E 必跑 `TestMS07ConsoleUIEndToEnd`（F2 后）与 `TestR20ConsoleUIBridgeEndToEnd`（F2/F6 后），F7 收尾前 `TestMS07ConsoleUIEndToEnd` 连跑 3 次（审批自动跳转竞态回归）。

| 子批 | 改什么 | 行为变化 | 验证 | 风险 |
| --- | --- | --- | --- | --- |
| F0 基础设施 | 落地 `vendor/{preact.module.js,hooks.module.js,htm.module.js,manifest.json}`；扩展 `console.go` 白名单（目录+扩展名 allowlist，防穿越）；`index.html` 仍加载现有 `app.js`；补静态服务测试（vendor 可服务、未知文件/穿越/隐藏文件 404、CSP 头逐字不变） | 无 UI 变化 | `console_api` 测试 + `scripts/check` + 双部署控制台 smoke | 低 |
| F1 模块入口与纯函数层 | `index.html` 改 `<script type="module" src="app.js">`；抽 `lib/html.js`/`lib/format.js`/`lib/dom.js`/`api/client.js`/`state/session.js`；旧视图改为 import 这些模块（仍 vanilla 渲染） | 无可见变化 | 前端静态测试 + UI E2E（ms07） | 中 |
| F2 Preact 骨架与数据层 | 新建 `state/store.js`、`refresh.js`、`selectors.js`、`api/connection.js`、`views/App.js`、`LoginView.js`、`components/*`；旧视图经 `LegacyView` 容器挂载；数据拉取/WS 全部走 store；保留 DOM 契约 | 登录/壳层由 Preact 渲染；无数据语义变化 | UI E2E（ms07；r20 登录/壳层 smoke） | 中高 |
| F3 总图大屏 | `map/MapTopology.js`、`map/MapView.js` 组件化（SVG 节点/边、脉冲/回放 hook、缩放平移绑定） | L1 总图改声明式 | `TestMS07ConsoleUIEndToEnd` 中总图/拓扑/图例/对比度断言 | 中 |
| F4 待办/审批/接管/unknown | `TodoView.js` + `actions/tasks.js`；改造审批决定后的聚焦/刷新为 store 提交 + effect；新增 `data-refreshing`/`data-busy` 渲染状态供驱动"静默"等待（替代/补充 fetch 探针） | 交互结果不变；消除刷新早退竞态 | `TestMS07ConsoleUIEndToEnd` 连跑 3 次 + 审批自动跳下一条断言 | 高 |
| F5 时间线/星锚/模块 | `TimelineView.js`、`TouchpointView.js`、`modules/*`（8 页）、`components/Primitives.js` 复用 | L2 与时间线声明式 | UI E2E 全量（ms07） | 中 |
| F6 管理与星桥 | `ManageView.js` + 6 页、`BridgeView.js`、`BridgeModals.js`、`EstopModal.js`、`GateModal.js`、`actions/{estop,bridge}.js` | L3、星桥、急停/门禁弹窗声明式 | `TestMS07ConsoleUIEndToEnd` + `TestR20ConsoleUIBridgeEndToEnd`（完整双机重建流程） | 中高 |
| F7 清理与收尾 | 删除旧 `renderApp`/`refreshAll`/`handleAction`/逐视图手写渲染；把 DOM 契约与状态属性收敛为前端测试契约文档；E2E 驱动移除 sleep/陈旧探针；截图证据重拍；可选：`styles.css` 按层拆分（保持 CSP、单 CSS ≤800 行） | 无 | 全量门禁（含 `-race` 不需前端）+ UI E2E 连跑 3 次 + 双机控制台 smoke | 中 |

### 6.5 E2E 驱动适配评估

- **机制**：两个驱动都是纯 Node + CDP（`--headless=new` + `--remote-debugging-port`），没有 Puppeteer，不读取 `app.js` 内部变量；依赖的是 DOM 选择器与文本，以及 `ms07` 注入的 `window.__ms07HubProbe`（包装 `window.fetch` 统计 `/hub/v1/` inflight 与最后完成时间）。
- **必须保持的 DOM 契约**（迁移中逐项断言）：`#login-view`/`#app-view` 的 `hidden` 切换、`#login-base`/`#login-token`/`#login-btn`/`#login-error`、`#identity-chip`/`#ws-status.connected`、`#auto-refresh`、`#logout-btn`、`.login-card`、`.map-screen`、`#map-snapshot .snap-card`（5 张）、`#map-topology .topo-node[data-node-type="session"]` 与节点文字、`#core-identity[data-core-id]`、全部 `[data-action="…"]` 按钮、待办/审批/时间线/星锚/模块/管理/星桥页文本与 `#bridge-*` 系列（`#bridge-own-fp`、`#bridge-invite-ack`、`#bridge-invite-create-btn`、`#bridge-invite-code`、`#bridge-join-endpoint`、`#bridge-join-code` 等）、审批自动跳下一条的焦点/文案断言。
- **需适配的等待逻辑**：当前驱动自造"hub 静默"探针（`waitHubQuiet(250)`/`quiesceAutoRefresh`）依赖固定 250 ms 窗口；Preact 迁移后请求节奏改变。计划在 `App.js` 暴露派生 DOM 状态（如 `#app-view` 上 `data-busy="false"`/`data-refreshing="false"`，由 store 的 inflight 与最近提交派生），驱动将 `waitHubQuiet` 改为条件等待（可保留 fetch 探针作兜底）；`login()`/`sleep(350)` 等固定等待改为等待上述状态 + 目标 DOM 出现。预计两驱动改动集中在等待助手与少量文本断言，约 100–200 行；选择器若严格保留契约则 0 改动或极少改动。
- **旧 DOM 结构的风险点**：Preact 替换 `renderApp()` 后，若某个驱动依赖兄弟节点顺序/元素 `.disabled` 属性，需要保持按钮原生 `<button disabled>`；星桥加入向导的步骤切换用条件渲染而非隐藏旧节点（驱动以 `!document.querySelector('#bridge-invite-code')` 判断弹窗关闭，因此卸载语义必须保留）。F3/F4/F6 后必须实跑驱动，不能只跑 console API 测试。

---

## 7. 分批重构方案（只出方案，不执行）

### 7.1 原则

- **纯移动 / 重命名 / 拆分，零行为变化**：不改函数逻辑、不改导出 API 签名、不改配置/契约/状态格式、不改日志文案与超时；代码块逐字搬迁，`gofmt` 格式保持。
- 每批一个或多个独立提交（仅文档映射/引用更新、纯重命名、纯拆分分开提交，避免 rename + 内容修改混在同一提交，REV-02）；提交信息 `refactor(scope): <batch> <summary>` 并写 `old → new` 映射摘要，长表引用本 CR。
- 每批独立可回滚（`git revert` 对应提交；无 schema/数据迁移；无配置变更；前端每子批独立可回退）。
- **同目录多任务必须串行**：批 4–8 涉及 core 多个包，执行时同一包/同一时段只允许一个任务改动（沿用近期经验：查最近文件改动与运行进程）。
- 每批完成后更新受影响的文档路径引用并重新生成受影响 HTML（批次 2/3 涉及 tests 路径 111 处；批 1/4–8/9/11 涉及 core/scripts/cmd 路径），并追加验证证据。

### 7.2 批次总览（11 批）

| 批次 | 范围（动什么） | 为什么 | 风险 | 验证重点 | 回滚 |
| --- | --- | --- | --- | --- | --- |
| **批 1** 同包里程碑命名清理 | `core/orchestration/ms02.go`、`ms03.go` 按概念拆；`core/config/r07_config_test.go`、`core/governance/approval_r05_test.go`、`touchpoint/r07_reliability_test.go` 改名/拆分（6→12 文件，约 2,035 行） | 移除非 `tests/` 的 5 个里程碑文件名；同包内零 API 变化 | **低**（同包私有/导出签名不变；调用方均为同包） | 全量 `check`（GOMAXPROCS=2 全日志）；targeted `go test ./core/orchestration ./core/config ./core/governance ./touchpoint ./tests`；双部署 smoke | 单提交 revert |
| **批 2** `tests/` 功能域重命名 | 56 个单目标文件 `git mv`（含 2 个 `.mjs` 驱动）；更新 2 行驱动路径引用；更新文档路径引用（111 处/6 md）并重生成 HTML（`architecture-v7.md` 若受冻结保护则只加映射注记） | 去除 tests/ 里程碑/轮次/版本化命名；函数名不变，roadmap 证据可搜 | **低**（Go 按包编译，文件名不影响符号；驱动路径 2 处） | 全量 `check`；`go test ./tests -count=1` 全过；双部署 smoke | 单提交 revert（文档引用同批 revert） |
| **批 3** `tests/` 多概念与超大测试文件拆分 | 17 个多概念测试文件按概念拆分：7 个 >800 行（`ms05_security_test.go`、`ms06_helpers_test.go`、`ms08_round6_test.go`、`ms08_rework_test.go`、`ms09_control_gate_test.go`、`ms09b_test.go`、`ms10_rework_test.go`）+ 10 个 ≤800 行但一文件多概念（`ms08_round3/4/5_test.go`、`ms10_rework_b_test.go`、`ms10_rework_unavailable_test.go`、`ms10_residuals_test.go`、`r05_approval_ops_test.go`、`r14_r15_test.go`、`r16_optimization_test.go`、`r17_fault_fixes_test.go`）；按 §3.2 合并到概念文件（DEC01 系列 → `memory_content_patterns_test.go`、`gateway_register` 合并、`backup_restore` 合并、`onboarding_contract` 合并等）；17→42 文件 | 满足 800 行阈值 + 一文件一概念；测试按概念归档；测试全集守恒 | **中**（同包搬移大量测试函数/夹具，需保证测试全集不丢；测试计数前后对齐 226 个 Test 不变） | 全量 `check`；`go test ./tests -count=1 -timeout 240s` 且 Test 函数数量前后一致；`go test ./tests -run 'TestMS05|TestMS08|TestMS09|TestMS10|TestR05|TestR14|TestR16|TestR17' -count=1`；双部署 smoke | 单提交（或每文件一提交）revert |
| **批 4** core 编排与治理拆分 | `core/orchestration/{activities.go,workflow.go}`（activities→5、workflow→4，含 `ms02/ms03` 已拆后的活动文件归位）；`core/governance/governance.go`（→7） | 去 2,443 + 882 行多概念大文件；`workflow.go` 命令顺序不变 | **中**（Temporal 工作流重放兼容是硬门槛；governance 为安全关口，纯移动 + 全套安全用例） | 全量 `check`；`-race`（`scripts/check -race -skip-demo`）；`TestMS10TemporalWorkflowVersionCompatibilityReplay` 等重放用例；`tests/` 全量；双部署 smoke + 审计 valid | 按包分提交 revert |
| **批 5** core 态势与记忆拆分 | `core/situation/{ingest.go,query.go}`（ingest→4、query→2）；`core/memory/memory.go`（→6） | 去 1,820 + 822 + 1,347 行多概念文件；包内保持导出 API | **中**（situation/memory 有敏感度/脱敏/纠正语义，语义由既有 ms08 套件覆盖；纯移动） | 全量 `check`；`-race`；`go test ./tests -run 'TestMS08' -count=1`；双部署 smoke | 按文件分提交 revert |
| **批 6** core 接入层与星桥拆分 | `core/gateway/gateway.go`（→14）；`core/hub/{service.go,types.go}`（→13 + types 按概念并入 + `backend.go`）；`core/bridge/{invite.go,delegate.go,bridge.go,types.go}`（→ invite 3、delegate 4、bridge 4、types 按概念并入） | 去 2,341 + 2,469 + 312 + 1,069 + 919 + 880 + 300 行；hub 契约类型按概念归位 | **中高**（星门/星桥核心与导出接口集中；`checkimports` + `tests` 全量防回归；`types.go` 迁出可能触碰大量同包引用） | 全量 `check`；`-race`；`go test ./tests -run 'TestMS0[67]|TestR19|TestR20|TestMS10' -count=1`；`scripts/restart-e2e`；双部署 + 星桥连通/审计 valid | 按包分提交 revert |
| **批 7** 控制面与北向拆分 | `core/control/http.go`（→10 + 桥管理并入 `bridge_admin.go`）；`northbound/server.go`（→11）；另提交：收敛 `northbound` 越层依赖（`core/situation`、`core/bridge` → 经 `core/hub` 视图/窄接口）；扩展 `checkimports` 规则覆盖 northbound | 去 2,143 + 2,718 行；补齐北向只依赖 hub 的边界 | **中高**（HTTP 路由/鉴权/响应结构必须逐字保持；越层依赖收敛涉及接口注入但无行为变化） | 全量 `check`；`-race`；`go test ./tests -run 'TestMS06|TestMS07|TestR04|TestR14|TestR15' -count=1`；双部署控制台/星桥/审计 smoke | 按提交 revert（先拆文件，再依赖收敛） |
| **批 8** 运行时支撑大文件拆分 | `core/config/config.go`（按 4 配置域 + 根）、`core/eval/runner.go`（→3）、`core/app/app.go`（→4）、`core/selfanchor/tools.go`（→4）、`shared/obs/recorder.go`（→5 合并 span）、`touchpoint/touchpoint.go`（→4） | 清掉剩余 6 个 >800 非测试文件（含 `ApplyDefaults`/`Validate` 按域拆子函数） | **中**（config 默认值/校验顺序必须完全一致，否则配置行为变化；全量 gates 覆盖；obs 指标同值；touchpoint 健康/技能发布行为不变） | 全量 `check`（含 run-demo）；`-race`；config/security 用例 + `go test ./tests -run 'TestMS07|TestMS09|TestR07|TestR17' -count=1`；双部署 + 审计 valid | 按文件分提交 revert |
| **批 9** 脚本夹具与 demo runner | `scripts/run-demo/runner/main.go`→`main.go`+`scenario.go`+`northbound_trace.go`+`stats.go`；抽 `scripts/e2e/harness` 与 `restart-e2e/runner` 共用（约 400 行去重）；`restart-e2e` 保持输出不变 | 去 1,264 行大文件 + 两 runner 重复夹具；门禁可维护 | **中**（run-demo/restart-e2e 是门禁步骤；共享夹具改变内部包结构但保持日志/超时/退出码逐字一致） | `go run ./scripts/run-demo` 输出 `DEMO PASS`；`go run ./scripts/restart-e2e` 输出 `RESTART E2E PASS`；全量 `check`；双部署 smoke | revert 整批（脚本无运行态数据） |
| **批 10** 前端 Preact + htm 迁移 | `web/console/` 按 §6.4 F0–F7 子批：vendor 3 文件 + manifest；`console.go` 白名单；43 个应用模块替换 6,464 行 `app.js`；删除旧渲染；E2E 驱动适配（两 `.mjs`） | 声明式组件树 + store 原子刷新，从机制上消除审批自动跳转等 DOM 竞态；满足 ORG-16..ORG-22 | **高**（UI 重写面最大；CSP/静态服务/浏览器兼容/DOM 契约；每子批 E2E 护住，F0 先行、F7 收尾） | 每子批：全量 `check`；UI E2E（ms07，F2 起；r20，F2/F6 起）；F4/F7 `TestMS07ConsoleUIEndToEnd` 连跑 3 次；`go test ./tests -run 'TestMS07ConsoleStatic|TestMS07ConsoleAPI'`；双部署控制台 smoke + CSP 控制台零违规；`commentlint` 0 违规 | 每个 F 子批独立提交 revert；vendor F0 可单独回退 |
| **批 11** 入口归位与仓库卫生 | `core/cmd/agentd`→`cmd/agentd`；`touchpoint/cmd/touchpointd`→`cmd/touchpointd`；`demo/cmd/*`→`cmd/demo-*`；`eval/main.go`→`cmd/agentos-eval`；更新 `scripts/run-demo`/`restart-e2e` 构建路径与文档；清理 `var/demo-run-*`/`var/tmp` 临时 Go 包；文档生成器入库（`tools/docgen` 或 `scripts/docsgen`）；`scripts/docsgen` 重生成 HTML；`checkimports` 扩展 | 符合 Go `cmd/` 惯例；移除 var 对 `go list ./...` 的污染；文档 HTML 可复现 | **中**（入口路径影响构建脚本、部署文档/命令；双部署要按新路径构建并重启验证；清理 var 前确认无常驻进程引用） | 全量 `check`；`go build ./cmd/... ./core/...`；run-demo + restart-e2e；`go list ./...` 不含 `var/tmp`/`var/cabin1`；双部署（按新二进制路径重启 hub-a/hub-b + 锚点 + 桥连接 + 审计 valid）；docs HTML 复现 diff 为零 | 按提交 revert；var 清理为不可回滚本地产物，先列清单再删 |

### 7.3 每批验证协议（必须全部通过才可合并）

1. **本地全量门禁（全量日志）**：`GOMAXPROCS=2 go run ./scripts/check`，保存完整输出（含 `[check] PASS`）；步骤含 generate → gofmt → vet → test（`-count=1 -timeout 240s`）→ checkimports → commentlint selftest → commentlint → commentlint --include-build → eval → run-demo。`-race` 批（4–8）用 `go run ./scripts/check -race -skip-demo`。
2. **专项回归**：每批表中列出的 targeted 测试；`go test ./tests -count=1` 前后 Test 函数清单与数量一致（批 2/3）；`scripts/restart-e2e` 输出 `RESTART E2E PASS`（批 6/9/11）；Temporal 重放兼容用例（批 4）；`scripts/run-demo` 输出 `DEMO PASS`（全部）。
3. **双部署验证（hub-a 开发机 + hub-b VM2，含 cabin1-vm/cabin2-vm 锚点与星桥）**：每批重新构建 `agentd`/`touchpointd`（及改动涉及的二进制）→ 替换 hub-a 与 hub-b 运行二进制 → 重启 → 核对：`GET /api/status`、`GET /api/registry`（锚点 active）、`GET /api/audit/verify`（valid）、`GET /api/admin/bridge`（对端 connected，若批 6/10/11 涉及）、控制台 smoke（登录→总图→待我处理→星桥页；前端批需浏览器控制台零 CSP 报错）；任一项失败立即回滚上一版二进制并重跑门禁。
4. **文档与卫生**：改名的文件路径在 docs 中的引用清零（`git grep` 旧名仅允许出现在 CR 映射表/历史记录）；重生成受影响 HTML；UTF-8 无 BOM、LF；`commentlint` 全量 0 违规（既有规则不变）；无密钥泄漏（不涉及凭证）；未执行 git（本刀约定；执行批由主对话在提交后推送）。
5. **回滚**：每批独立提交；`git revert` 即可恢复（无数据迁移、无配置变更、无协议变更）；前端子批独立回滚；批 11 的 var 清理先移入隔离目录验证无引用后再删（如用户批准）。

### 7.4 git 大重命名对历史可读性的影响评估

- **纯重命名（批 2 的 56 个单目标文件；批 1 的 3 个包内测试改名）**：`git mv` 后内容 100% 相同，`git diff -M` 判定 rename 相似度 100%，`git log --follow -- <新路径>` 可连续跟随到旧路径；GitHub/GitLab 单提交视图显示 `renamed from …`。前提：**同一提交内不改任何字节**（连空行/格式都不动）。批 2 中 `ms07_ui_e2e_test.go`/`r20_ui_e2e_test.go` 的驱动路径 2 行修改建议先纯 rename 提交、再单独提交路径修改，保持 rename 100% 可识别。
- **一拆多（批 1、3–9）**：原文件保留主概念时，主文件仍可 `--follow`；其余新文件在 Git 视角是新增（copy），默认 `git log --follow` 不跨复制追溯。可用 `git log --follow --find-copies-harder -- <newfile>` 或 `git blame -M -C -C` 追到旧文件片段。**缓解**：拆分提交不夹带逻辑改动（片段逐字相同，copy 检测率高）；本 CR 保留逐文件映射与概念归属；提交信息写 `split <old> -> a.go, b.go`。1→N 的"非主文件历史不可 follow"是 Git 固有限制，可接受，影响限于考古场景，不影响当前可读性。
- **避免二次改名**：批 2 只改 56 个单目标文件（纯 rename），17 个多概念文件在批 3 直接一步改成最终拆分名（减少一次 rename 记录噪声）；批 1 直接一步拆好 `ms02.go`/`ms03.go`。
- **文档/证据引用**：测试函数名不改，roadmap/SD 中的 `TestMSxx*` 名称仍可 grep；文件路径引用 111 处（6 md）按批同步更新并重生成 HTML；`docs/architecture-v3.*` 冻结文件不动；`architecture-v7.md` 的 3 处测试文件引用若受架构基线保留约束，不直接改而由本 CR 映射表承接（执行前请用户/Bunny 确认是否允许更新这 3 处引用）。
- **影响结论**：整体历史可读性**可控、低损失**；代价是 CR 映射表需长期保留（本报告即存档），并在每个改名提交信息中写明映射。预计 git diff 很大（纯移动行数约 2 万+ 行），但语义 diff 为零，评审可只看文件映射与编译/测试结果。

### 7.5 预计影响面汇总

| 批 | 文件数（约） | 移动行数（约） | 外部接口/契约变化 | 评审关注点 |
| --- | ---: | ---: | --- | --- |
| 1 | 6→12 | 2,035 | 无 | 同包函数位置、编译 |
| 2 | 56→56 + 6 docs | 0（rename）+ 引用 | 无 | rename 相似度、驱动路径、文档引用 |
| 3 | 17→42 | ~6,900 | 无 | Test 数量/名称守恒 |
| 4 | 3→约 16 | ~3,300 | 无 | Temporal 重放、审批/急停安全用例 |
| 5 | 3→约 12 | ~4,000 | 无 | 敏感度/脱敏/纠正用例 |
| 6 | 7→约 38 | ~8,300 | 无（同包；类型迁徙） | 星门/星桥回归、双部署桥连通 |
| 7 | 2→约 21 + 依赖收敛 | ~4,900 | 无（HTTP 路由不变） | REST/WS 契约、北向边界检查 |
| 8 | 6→约 26 | ~5,700 | 无 | config 默认/校验等价、run-demo |
| 9 | 1→4 + 共享包 | ~1,260 | 无 | DEMO PASS / RESTART E2E PASS 文案与时序 |
| 10 | 3→46 + 驱动 2 | ~6,500（重写） | 无 API 变化（前端结构） | UI E2E 三连跑、CSP、DOM 契约 |
| 11 | 入口 5 + vars + 生成器 | ~1,100 | 二进制路径/构建命令变化（非协议） | 构建脚本、部署文档、双部署重启、docs 复现 |

---

## 8. 开发规范修订说明（DS v1.1）

- 新增 `§11 代码组织`（`ORG-01..ORG-26`）：
  - §11.1 包与目录布局：入口统一 `cmd/`；库目录禁止 `main` 包；依赖方向与 `checkimports`（含 northbound 仅依赖 hub、core 支撑包不得反向依赖 app/northbound）。
  - §11.2 文件命名：按概念/功能域小写下划线；禁止里程碑/轮次/返工/版本/日期命名；禁止按轮次追加文件；helper/fixture 按域命名。
  - §11.3 类型与方法同文件：概念的类型+构造函数+方法+专用 helper 同文件；禁止 types/methods/service 语法角色分法；`types.go` 仅限单一内聚契约族 ≤400 行；拆分按概念、逐字移动；800 行触发评审/1,200 行强制拆、函数 >150 行拆分（Temporal 工作流须过重放）。
  - §11.4 测试放置：单测同包同目录；跨包 E2E 集中 `tests/` 并按域命名；外部设施依赖用例只在 `tests/` 且缺失时显式 skip；`tests/` 共享夹具按域拆；测试文件同样受阈值与去轮次命名约束；新增测试不带里程碑前缀，既有测试函数名在搬迁中不改。
  - §11.5 前端组件模型与模块化（Preact + htm 本地内置、禁外部 CDN/npm、零构建、CSP 不放宽）：`ORG-16` 固定版本 vendor + `manifest.json`（版本/来源/SHA256/许可证）；`ORG-17` 原生 ES modules 与目录分层、入口 `app.js` ≤120 行、单模块 ≤500 行；`ORG-18` 声明式 store/组件树，禁止手写 `refreshAll` 合并早退、`innerHTML`、eval/new Function、定时 sleep 同步；`ORG-19` CSP 逐字不变与 `console.go` 白名单测试；`ORG-20` 生产控制台只用真实端点、原型只留 `docs/design/prototype/`、DOM 契约与驱动同批更新；`ORG-21` 样式分层与资源同源；`ORG-22` 迁移按 CR F0–F7、新旧不双写、每批可回滚。
  - §11.6 卫生与整改：`var/` 仅运行产物、不存源码/生成器、不堆积 `demo-run-*`；文档生成器入库可复现；纯移动/重命名纪律与提交信息映射；存量偏差按本 CR 分批整改。
- 新增 `§12 修订历史`：记录 v1.0（2026-12-26）与 v1.1（2026-12-29）变更；§0 的规则 ID 列表补 `ORG-xx`；文首状态更新为 v1.1；`§1–§10` 全部既有规则（含 NC-01 注释禁令、NAME-*、TEST-*、CHK-* 等）原样保留，未改号、未改义。
- HTML 重生成：`docs/design/development-standards.html`（v1.1）与 `docs/design/code-organization-review.html`（本报告），通过本地 `var/design-gen` 解析器生成（与现有设计文档同套 CSS/JS 模板，自包含、无外网资源）；文档生成器入库列为批 11（规范 ORG-24）。

## 9. 验证（本刀）

- 仅新增/修改文档：`docs/design/development-standards.md`（v1.1）、`docs/design/development-standards.html`、`docs/design/code-organization-review.md`、`docs/design/code-organization-review.html`；未改任何 `.go`/`.js`/`.mjs`/`.html` 应用文件（`web/console/` 三文件未动）。
- `GOMAXPROCS=2 go run ./scripts/check` 全量日志验证（见交付回复）。
- 新文档 UTF-8 无 BOM、LF；无密钥；无 git 提交/推送；未部署；未改 VM。
