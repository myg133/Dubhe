# 天枢 · Dubhe 开发规范

> 状态：v1.0 · 2026-12-26 · 配套 `docs/design/system-design.md`（系统设计，简写 SD）与 `docs/design/roadmap.md`（路线图，简写 RM）
> 适用对象：所有参与天枢 · Dubhe 开发的 Agent 与工程师
> 硬约束：**代码文件禁止任何形式的注释**（§2）。规范先行、清理在后：RM MS-00 落地规范与检查工具，MS-01 清理 v0.1 存量注释。

## 0. 文档控制

| 项 | 规则 |
| --- | --- |
| 章节稳定性 | 章号 `§1–§10` 与规则 ID（`NC-xx`、`NAME-xx`、`ERRH-xx`、`LOG-xx`、`TEST-xx`、`CHG-xx`、`REV-xx`、`DOC-xx`、`CHK-xx`）一经发布不改号；新增追加新 ID；废弃保留并标 `已废止` |
| 引用方式 | 开发任务按 `DS §2 / NC-01` 形式引用本规范；设计按 `SD §x / CTR-x / MOD-x` 引用系统设计 |
| 与代码冲突 | 本规范优先于代码现状；已有代码不符合规范时按 `SD §9.3 LEGACY-01` 与 RM 计划整改，不在功能改动中顺手夹带大范围格式变动 |
| 可执行性 | 每条规则必须可被人工评审或 `commentlint` / CI 自动检查验证（§10） |

## 1. 总则与适用范围

| 规则 ID | 规则 |
| --- | --- |
| SCOPE-01 | 本规范约束版本库内所有**代码文件**（§2.1 清单）与所有开发活动（目录、命名、错误、日志、测试、契约、提交、评审、文档） |
| SCOPE-02 | 文档文件（`docs/**/*.md`、`docs/**/*.html`、`README.md`、`proto/touchpoint/v1/PROTOCOL.md`）不是代码文件，说明文字与图示不受注释禁令约束；`PROTOCOL.md` 随协议实现同步 |
| SCOPE-03 | 构建设定：Go 1.24+、单 module `agentos`、`gofmt` + `go vet` + `go test -race` 为最低门禁；本地统一门禁入口为 `go run ./scripts/check`（步骤：generate → gofmt → vet → test → checkimports → commentlint --selftest → commentlint → commentlint --include-build → 可选 race → run-demo；开关仅 `-race`、`-skip-demo`），**不另建 Makefile**；CI 由 `.github/workflows/ci.yml` 执行；新增依赖必须写入 `go.mod` 并经评审，不得引入第二门核心语言（Rust 仅限嵌入式/边缘触点） |
| SCOPE-04 | 所有实现必须对应 `SD §5` 的模块 ID（`MOD-xx`）与 `SD §8` 的契约 ID；新模块先登记 `MOD-xx` 再写代码 |
| SCOPE-05 | 不得改动 `docs/architecture-v3.md` 及其 4 个既有伴生文件（`architecture*.html/md`）；基线变更以 `SD §10 决定记录` 与 `SD §9 偏差与待定` 记录 |
| SCOPE-06 | 密钥、令牌、私钥、真实凭证严禁进入代码、配置、测试或日志；本地开发密钥仅允许落在 `var/`（已忽略）或环境变量 |

## 2. 代码注释禁令（硬约束）

### 2.1 定义与适用范围

| 规则 ID | 规则 |
| --- | --- |
| NC-01 | **代码文件不得包含任何形式的注释**：行注释、块注释、文档注释、文件头注释、行尾注释、被注释掉的代码、TODO/FIXME/HACK 注释，一律禁止。不存在"少量说明性注释可以接受"的例外 |
| NC-02 | 受约束文件类型（版本库内，非排除目录）：`.go`（含 `_test.go`）、`.proto`、`.rs`、`.js`/`.mjs`/`.cjs`/`.ts`/`.tsx`/`.jsx`、应用源码 `.html`/`.css`/`.scss`、`.sh`/`.bash`/`.zsh`/`.ps1`/`.bat`/`.cmd`、`.py`、`.sql`、`Makefile`/`*.mk`、`Dockerfile*`、配置 `.yaml`/`.yml`/`.toml`/`.json`/`.ini`/`.conf`。凡是机器解释执行或参与构建/契约的文件都算代码文件 |
| NC-03 | `.proto` 是代码契约文件，禁止任何注释（`//`、`/* */`）；字段语义以 `SD §8` 契约表与 `PROTOCOL.md` 为唯一说明源，标识符本身必须自解释 |
| NC-04 | 配置文件（JSON/YAML/TOML/INI）禁止注释：JSON 原生禁止注释；YAML/TOML/INI 的 `#`、`//` 注释一律禁止；配置语义写在 `SD §8.5`（CTR-C-01/02/03），不在配置里写说明 |
| NC-05 | 脚本（Shell/PowerShell/Batch/Python/Makefile）禁止注释；唯一例外是脚本第 1 行的 shebang（`#!/usr/bin/env ...`），它是解释器指令不是注释。PowerShell 的 `<# #>`、Batch 的 `REM`/`::` 均属注释，禁止。用户可见的帮助文本只能通过程序输出的字符串字面量提供，不得写成注释 |
| NC-06 | 协议生成代码：**不提交生成物**。生成物输出到构建目录 `var/gen`（`tools/commentlint/scope.json` 的 `generated_paths`；默认扫描豁免 `var/`，`--include-build` 时纳入检查）；由 `go run ./scripts/generate` 生成。工具链固定版本：**protoc 37.1**（实测 SHA256 `cbc01dc80d1e9435b2f1e9e4faafa89c1b001807b46eae5f3ebe0e876f7ef344`）、**protoc-gen-go v1.36.5**（MS-00 实测 SHA256 `b34c8ea01e2632b5b3232fb6056fc93a780778ab9a54ff6c4381aebf78c1b9b0`）、**protoc-gen-go-grpc 1.5.1**（MS-00 实测 SHA256 `222824c4092c768c7fb035718ae50ffca4540da4b068f24a4a1d1dc557bda8f6`）。三个可执行文件固定进项目 `.tools/protoc/bin/`，版本与 SHA256 记在 `.tools/protoc/toolchain.json`（权威记录以该文件为准）；`scripts/generate` 默认优先使用 `.tools/protoc/bin/` 下的工具（环境变量 `AGENTOS_PROTOC_BIN` / `AGENTOS_PROTOC_GEN_GO` / `AGENTOS_PROTOC_GEN_GRPC` 可覆盖，覆盖时仍按 `.tools/protoc/toolchain.json` 校验版本与 SHA256；`.tools` 缺失才回退 GOPATH → PATH），并把实际使用的工具版本与 SHA256 写入 `var/gen/toolchain.json`。**生成流水线在输出后立即运行 `commentstrip` 剥离生成器自带的全部注释**（生成树注释行必须为 0），保证构建树中生成代码同样无注释。任何生成物不得手工编辑；若因工具链强制必须交付生成源码，交付前必须经 `commentstrip` 且通过 `commentlint` |
| NC-07 | Go 编译器/工具指令型注释同样禁止：`//go:build`、`// +build`、`//go:generate`、`//go:embed`、`//go:noinline`、`//go:linkname`、`//line`、cgo 序言注释。替代方式：平台/架构差异用文件名后缀（`_windows.go`、`_linux.go`、`_amd64.go`）；代码生成用构建脚本（`go run ./scripts/generate`）；嵌入资源用运行时读取或 `go:embed` 以外的生成方式；禁止 cgo（沙箱用纯 Go wazero） |
| NC-08 | 其它语言的等价物同样禁止：Python 文档字符串（模块/类/函数首条表达式字符串）按文档注释处理；JS 的 `/** */`、`<!-- -->`、`#!`（除首行 shebang）；SQL 的 `--` 与 `/* */`；YAML 的 `#` |
| NC-09 | 字符串字面量里的 `//`、`/*`、`#`、`--`、`http://`、URL 片段是**数据不是注释**，不得被检查器误判，也不得因禁令删除合法的 URL/模式串；反之，也不允许借字符串规避注释（例如把说明拼成字符串常量只为了让检查器放过） |
| NC-10 | 允许豁免的文件/目录仅限 `tools/commentlint/scope.json` 所列：`exempt_paths` = `docs`、`var`（默认扫描豁免）、`bin`、`.tools`、`third_party`、`.git`、`.worktrees`、`node_modules`；`exempt_dir_names` = `testdata`；`docs/**`、`testdata/**` 等属文档/测试数据；`var/gen` 登记为 `generated_paths`，默认豁免、`--include-build` 时纳入检查。**`.github/workflows/*.yml` 属于受约束代码文件（CI 脚本），不得豁免**（`.yml` 在受约束扩展名内，`.github` 不在豁免目录）。豁免名单与生成目录只能经评审改动 `scope.json` |

### 2.2 意图如何表达（不靠注释）

| 规则 ID | 规则 |
| --- | --- |
| NC-11 | 意图通过**命名、结构、类型、接口、错误码、测试**表达：① 名称说明做什么与为什么（动词+领域名词，避免 `data`/`helper`/`util`/`handle2`）；② 一个函数只做一件事，用小的具名函数替代"先解释再写一段代码"；③ 用类型/枚举/常量替代魔法值与布尔开关（`type SideEffect int` 而非 `true`）；④ 用结构化错误码（`ERR-xx`）与包装（`%w`）表达失败语义；⑤ 用表驱动配置替代分支注释；⑥ 设计理由、约束、取舍写到 `docs/design/*.md` 对应 ID（`DEC/DEV/CTR/MOD`），不在代码里留说明；⑦ 提交信息正文说明"为什么"，PR 描述链接设计 ID |
| NC-12 | 禁止把未完成事项写成注释：待办一律登记到 `RM` 的里程碑或条目，或作为独立 issue/任务；禁止提交被注释掉的代码；删除即删干净，历史由版本库保留 |
| NC-13 | 命名与结构无法表达的业务背景，必须写入 `SD`（契约/模块/决定记录）后才能编码；若发现"必须写注释才能讲清"，先补文档再改代码 |

### 2.3 边界判定表

| 文件/情形 | 是否受 NC-01 约束 | 处理 |
| --- | --- | --- |
| `.go`（含测试、`cmd/`、`scripts`） | 是 | 零注释；`go/scanner` 检出任何 COMMENT 即失败 |
| `proto/touchpoint/v1/touchpoint.proto` | 是 | 零注释；语义在 `SD §8.2`/`PROTOCOL.md` |
| 生成代码 `touchpoint.pb.go` 等 | 生成物不提交 | 生成流水线 `commentstrip`；不手工编辑 |
| `core.json` / `touchpoint.json` / skill `manifest.json` | 是（配置） | 严格 JSON；零注释；字段说明在 `SD §8.5`/`CTR-C-04` |
| YAML/TOML/INI/Makefile/Dockerfile | 是（配置/构建） | 零注释；语义在 `SD §4`/`§8.5` |
| `.sh`/`.ps1`/`.py` | 是（脚本） | 零注释；仅首行 shebang 例外；帮助文本用输出字符串 |
| `.proto` 之外的其他 IDL（若未来引入） | 是 | 零注释；语义进 `SD §8` |
| `docs/**/*.md`、`docs/**/*.html`、`README.md`、`PROTOCOL.md` | 否（文档） | 可写说明；实现变更时同步 |
| `var/**`、`bin/**`、`.tools/**` | 否（运行产物/工具） | 不入库、不评审 |
| `testdata/**` | 否（数据） | 若其中含 JSON，仍须是严格 JSON（不能写 `//`） |
| `third_party/**` | 豁免（评审后） | 与自研隔离，登记来源/版本/许可证；不得修改内部注释 |

### 2.4 常见错误与正确做法（示例在文档中，不在代码中）

| 场景 | 错误（带注释） | 正确（命名/结构/类型/文档） |
| --- | --- | --- |
| 说明时限 | `timeout := 8000 // 8 秒`，随后加解释注释 | `defaultCommandTimeoutMs = 8000`，配置表在 `SD CTR-C-01` |
| 解释分支 | `if x { // 只读 }` | 提取 `func (t *ToolContract) IsReadOnly() bool` 或 `switch tool.SideEffect { case SideEffectReadOnly: ... }` |
| 文件头说明 | Go 文件首行 `// Package foo ...` | 包名/文件名自解释；模块职责在 `SD §5.3` |
| 协议字段说明 | `.proto` 行尾 `// 游标` | 字段名 `cursor` + `SD CTR-S-04` 字段表 |
| 注释掉的旧代码 | `// oldFunction()` | 删除；需要时从历史找回 |
| 待办 | `// TODO: 加 mTLS` | 写入 RM 里程碑 `MS-05` 或任务系统 |
| 编译器指令 | `//go:build linux` | 文件名 `xxx_linux.go`；`//go:generate` 改为 `go run ./scripts/generate` / 构建脚本 |

## 3. 目录与命名

| 规则 ID | 规则 |
| --- | --- |
| NAME-01 | 目录布局以 `SD §5.1` 为准：`core/`（星核）、`touchpoint/`（系统触点）、`shared/`（共享库）、`proto/`（IDL 与生成配置）、`northbound/`（计划，MOD-25/26）、`web/`（计划，MOD-27）、`demo/`（仅演示）、`scripts/`（开发脚本）、`tests/`（跨包集成测试）、`tools/`（开发工具如 commentlint）、`docs/design/`（设计与规范）。不得新建未登记的顶层目录 |
| NAME-02 | Go 包名小写单词、与目录名一致、不用下划线/复数/`util`/`common`/`helper`/`base`；一个包一个职责；包内文件按概念拆分（如 `gateway.go`、`skills.go`、`pep.go`） |
| NAME-03 | 文件名小写下划线分隔（`go` 约定），测试 `_test.go`；平台/架构特化用后缀 `_windows.go`/`_linux.go`/`_amd64.go`（禁止用构建标签注释）；一个文件一个主要概念；禁止 `misc.go`/`utils.go` |
| NAME-04 | 导出标识符大写开头、非导出小写开头；首字母缩写保持大小写一致（`ID`、`URL`、`HTTP`、`GRPC`、`MCP`、`RPC`）；接口单方法用 `-er` 后缀（`Consumer`、`Provider`、`TaskStarter`），多方法用角色名（`RuntimeRegistry`、`Storage`）；错误 `ErrX` 或类型化 `XError`；布尔用 `Is/Can/Has/Allow` 前缀 |
| NAME-05 | 函数名动词开头（`Load`、`Validate`、`AppendEvent`、`PrepareStep`、`AuthorizeCommand`、`DecideApproval`、`IssueRequesterToken`）；参数/字段名与契约表一致；同一概念全局同名（`touchpoint_id` 不写成 `tpId` 或 `touchpointID` 混用，JSON 字段一律 snake_case） |
| NAME-06 | 常量与枚举：状态值用字符串常量并集中在对应模块（如 `TaskSucceeded`、`StepWaitingApproval`、`ApprovalPending`）；跨协议字面量（`tp.v1`、`agentos-core`、`alert.raised` 仅演示）与错误码字面量与 `SD` 保持一致；禁止魔法数字（超时成默认值集中 `config` 并登记 `SD CTR-C-01/02`） |
| NAME-07 | proto：package `touchpoint.v1`（冻结，DEC-16）；消息 PascalCase；字段/枚举值 snake_case；字段号一经发布不改不重用；新增字段用新号；枚举 0 值固定 `*_UNSPECIFIED` |
| NAME-08 | 测试：函数名 `Test<Subject>_<Behavior>`（或沿用既有 `TestWorkflowApprovalLoop` 风格并保持可读）；子测试 `t.Run("场景", ...)`；测试 helper 放 `_test.go` 或 `tests/helpers_test.go`，不进入生产包 |
| NAME-09 | 模块 ID（`MOD-xx`）、契约 ID（`CTR-xx`）、错误码 ID（`ERR-xx`）只在文档/提交信息/验收中出现，不作为代码标识符前缀（代码用业务名）；日志 `component` 字段用模块名而非 ID |
| NAME-10 | 配置文件与字段命名跟 `SD §8.5` 一致（`core.json`/`touchpoint.json` snake_case）；不得另起同义别名；环境变量 `AGENTOS_*` 前缀全大写 |

## 4. 错误处理

| 规则 ID | 规则 |
| --- | --- |
| ERRH-01 | 错误一律显式返回与检查（Go `if err != nil`），禁止忽略；返回时用 `fmt.Errorf("...: %w", err)` 包装上下文（不含密钥/令牌/敏感明文）；错误消息自身说明哪个操作失败，不依赖注释 |
| ERRH-02 | 对外/跨层错误使用统一错误码注册表（`SD §8.9 ERR-xx`）：结构化错误类型（如 `GateError{Code, Message}`、`BudgetError{Dimension, Limit, Used}`）；新增错误码先登记 `SD §8.9`（分配新 `ERR-*` ID 与字面码），字面码不复用不改义 |
| ERRH-03 | 安全与一致性校验 fail-closed：PEP、治理、握手/注册校验、急停状态读取失败、审批校验、审计关键写失败均拒绝执行或阻断，不得"默认放行" |
| ERRH-04 | 禁止静默吞错：关键路径（事件持久化、审计追加、审批状态、幂等表/回执写入、回执验签、凭证据签发）不得 `_ = err`；次要/清理路径若允许失败，必须显式记录日志并注明（代码结构上以 `logError` 命名 helper 表达意图，不写注释）。v0.1 已知静默点见 `SD DEV-*`，在 MS-02 整改 |
| ERRH-05 | Panic 仅用于启动期不可能恢复的不变量错误；请求/消息/工作流处理路径不得 panic；协程内 panic 必须可恢复或转错误结果；库代码返回 error 而不是 `log.Fatal`/`os.Exit`（`main` 除外） |
| ERRH-06 | 上下文：所有可取消/超时操作接收 `context.Context` 并传递；超时用 `context.WithTimeout` 且超时值来自配置（契约表），不在调用点硬编码魔法数；`ctx.Err()` 不当业务错误吞掉 |
| ERRH-07 | 重试语义与 `SD §3.6` 一致：读/对账查询可按配置重试；写操作只由星核以同 `idempotency_key` 重试，触点不自行重试写操作；超时/无回执/非法回执进入对账而不是直接重试副作用 |
| ERRH-08 | 错误响应格式：控制面 HTTP `{error, message}`；北向错误 `{code:"ERR_CN_*", message, retryable, retry_after_ms?}`；`Receipt` 的 `decision` 与 `outcome` 分离；状态映射遵循 `SD §8.10` |
| ERRH-09 | 不得在错误信息中回显请求人令牌、审批凭证、密钥、完整敏感 payload；对外错误只给码与可读原因，详细诊断进内部日志（脱敏） |
| ERRH-10 | 测试必须覆盖每个新增/修改错误码的触发条件与恢复/拒绝行为（至少 1 个断言 `code` 的用例；安全类错误必须断言"无副作用"） |

## 5. 日志

| 规则 ID | 规则 |
| --- | --- |
| LOG-01 | 新代码统一使用结构化日志 `log/slog`（JSON handler）；v0.1 的 `log.Printf` 在 MS-02 迁移；日志字段名 snake_case 与契约一致 |
| LOG-02 | 必填字段：`ts`（slog 自带）、`level`、`component`（模块名如 `gateway`/`touchpoint.pep`）、`message`；有上下文时必带 `trace_id`、`task_id`/`run_id`/`step_id`、`touchpoint_id`、`idempotency_key`；错误带 `error_code`（`ERR-*` 字面码或 ID） |
| LOG-03 | 禁止记录：密钥、私钥、令牌（`RequesterToken` 原串）、审批凭证原串、密码、完整敏感 payload（S2/S3 明细）、个人隐私；确需定位时只记摘要/digest/长度/ID |
| LOG-04 | 日志级别：`DEBUG` 仅本地开发；`INFO` 关键生命周期（启动/就绪/注册/任务状态迁移/审批决定/急停）；`WARN` 可恢复异常（重连、重试、降级、契约缺项补齐）；`ERROR` 请求失败/存储失败/安全拒绝；`FATAL` 不用于库代码（进程退出用 `main` 返回）
| LOG-05 | 审计不是日志：审计记录走 `core/audit` 哈希链（`SD CTR-D-07`），不可用日志替代；日志不承担合规证据职责 |
| LOG-06 | 不得在热循环（每事件每命令）打印高频 INFO；循环内使用计数/指标，调试时按需采样；日志不得阻塞请求路径（慢输出交由异步/限制） |
| LOG-07 | 日志消息用稳定短语（英文或中文一致即可但同模块统一），不拼接未经脱敏的原始对象（`%+v` 慎用）；错误日志带操作与对象 ID |
| LOG-08 | 日志中禁止再出现"靠注释解释字段含义"：字段名自解释；模块/字段语义见 `SD §5`/`§8.6` |

## 6. 测试

| 规则 ID | 规则 |
| --- | --- |
| TEST-01 | 每个里程碑验收标准必须可运行、可核对；对应自动化测试或脚本必须入库（`go test` 用例、`tests/` 集成测试、或 `scripts/` 校验命令） |
| TEST-02 | 测试分层：① 纯单元测试（无 IO）；② 组件/协议测试（真实 gRPC、真实触点、内存/临时 bbolt、假时钟、`TemporalDisabled` + `RecordingStarter`）；③ 工作流测试（Temporal `testsuite` 内存环境）；④ 端到端演示（`go run ./scripts/run-demo` → `DEMO PASS`）；⑤ 回归/并发（`go test -race`） |
| TEST-03 | 测试必须确定、可重复、离线：不依赖外网、不依赖本机随机状态；端口用随机空闲端口；时钟用注入 `SetClock` 或可控时间；Temporal 测试不依赖外部 server（E2E 除外，且用本地 CLI dev server 落盘目录隔离） |
| TEST-04 | 安全与治理行为必须有负向用例：未审批写不执行、参数摘要不符拒绝、审批过期拒绝、双人规则、越权/敏感度拒绝、急停阻断、回执伪造/篡改拒绝、幂等重试无重复副作用、断线续传不丢不重、冷启动缓冲 |
| TEST-05 | 每个错误码（`SD §8.9`）至少有一个测试断言其字面码；每个状态迁移（Task/Step/Approval/连接）至少有一个正常与一个异常用例 |
| TEST-06 | 契约测试：协议消息序列化/签名/摘要固定向量；proto 兼容（新增字段可被旧端忽略）；配置默认值与校验；审计哈希链篡改可检出；skill 摘要/历史版本拉取 |
| TEST-07 | 测试与生产代码同标准：测试文件同样禁止任何注释（NC-01）；测试命名表达意图；table-driven 优先；fixture 放 `testdata/`（JSON 必须严格合法） |
| TEST-08 | 覆盖率不设空泛百分比目标；新增/修改代码的关键分支必须覆盖；安全/治理/签名/幂等/对账路径要求分支覆盖接近完整；里程碑验收以行为断言为准 |
| TEST-09 | 禁止 sleep 作为同步手段：用通道/条件轮询带超时/可注入时钟；测试超时显式设置（如 `go test -timeout 240s`） |
| TEST-10 | 并发/重启测试：状态外置模块需测进程内并发与重启恢复；kill -9 端到端测试由 RM MS-04 落地的脚本/用例维护，测试后清理临时目录（`t.TempDir()`） |

## 7. 契约变更

| 规则 ID | 规则 |
| --- | --- |
| CHG-01 | 本规范所称契约 = `SD §8` 的全部 `CTR-S/N/H/C/D/A/M-xx`、错误码 `ERR-xx`、状态枚举、配置字段、数据表/桶结构、skill 包格式。契约是跨进程/跨模块/对 Agent 的接口，变更必须先改文档再改代码 |
| CHG-02 | 任何契约变更必须在同一提交/同一 PR 内更新：`SD` 对应条款与 ID、`PROTOCOL.md`（南向协议）、受影响的 `TBL-*`/`MOD-*`/`ERR-*` 表；新增 ID 追加不复用旧号；废弃保留并标注 |
| CHG-03 | 兼容规则遵循 `SD §8.11`：仅新增字段/消息/枚举值（接收方 fail-closed 处理未知）；破坏性变更升主版本（`tp.v2`/`hub.v2`）并给迁移/双版本窗口；不得复用字段号或改变既有字面码含义 |
| CHG-04 | proto 变更流程：改 `touchpoint.proto`（无注释）→ 更新 `PROTOCOL.md` 与 `SD §8.2` → 以固定版本 protoc 重新生成（构建期生成，不提交生成物，生成后 `commentstrip`）→ 增加兼容/签名/摘要测试 → 评审通过 |
| CHG-05 | 存储格式变更：先 expand（加列/加桶/加字段，旧代码可忽略）→ migrate（离线/双写工具，可重复执行）→ contract（清理旧结构）；迁移必须带校验（计数、游标水位、哈希/审计链）与回滚方案 |
| CHG-06 | 错误码变更：新增 `ERR-*` 与字面码；字面码只在文档登记表集中维护；不得改变旧码语义；客户端可见码（北向 `ERR_CN_*`）映射表随变更更新 |
| CHG-07 | 配置变更：新增字段必须给默认值并保持旧配置可启动（除非主版本升级）；必填项新增需给迁移说明；配置变更同步 `SD §8.5`（CTR-C-01/02）与示例 `var/demo-run` 生成逻辑 |
| CHG-08 | 契约变更必须能通过"不兼容检测"：`tests/` 中的协议/契约测试覆盖双端（旧→新、新→旧）或至少新端对旧格式的兼容断言；远程 skill / MCP 工具层变更同时更新触点 `manifest` 校验与注册校验测试 |
| CHG-09 | 安全/治理相关契约（`RequesterToken`、`ApprovalCredential`、`Receipt` 签名、PEP 顺序、审批状态机、急停语义）变更属于高风险：必须单独评审并补安全用例；不得为方便实现而放宽校验 |
| CHG-10 | 每次合并后回归：`go vet ./...`、`go test ./... -count=1`、`go test -race ./...`、`go run ./scripts/run-demo`（或等价 E2E 脚本）全部通过；失败不得合并 |

## 8. 提交与评审

| 规则 ID | 规则 |
| --- | --- |
| REV-01 | 提交信息格式：`<type>(<scope>): <summary>`，type ∈ `feat|fix|refactor|test|docs|chore|perf|security`；scope 用模块名或 `design`/`roadmap`/`standards`；正文说明"为什么"并引用设计 ID（`MOD/CTR/DEC/DEV/MS`）；不写代码注释替代提交说明 |
| REV-02 | 小步提交：一个逻辑变更一个提交；不与无关格式化/去注释/重命名混在同一功能提交；清理注释作为独立重构提交（MS-01）并在提交信息注明 `refactor: remove code comments (LEGACY-01)` |
| REV-03 | 禁止提交：`bin/`、`var/`（含 `var/gen` 生成物）、`.tools/`、密钥、`*.key`、生成代码（`*.pb.go` 等）、本地日志、IDE 配置、临时文件；已建 git 库时提交前检查 `git status` 与忽略规则；项目尚未 `git init`（PEND-03 待用户决定）期间以文件清单等效核对，不执行 git 命令 |
| REV-04 | 评审必查清单：① 是否符合 `SD` 对应模块/契约 ID；② 是否有行为/契约/错误码变更并同步文档；③ 新行为是否有测试且通过；④ 是否有新增注释（`commentlint` 门禁必须 0 违规）；⑤ 是否引入注释型指令/构建标签；⑥ 是否越过治理关口或引入系统知识进 `core/`；⑦ 密钥与敏感数据；⑧ 性能/超时/重试/幂等语义 |
| REV-05 | 高风险变更（治理、PEP、签名/摘要/哈希链、审批、急停、协议握手、迁移脚本、权限）需双人评审（一名非作者 + 用户/平台组确认）；涉及用户决策的以 `SD §9.5 PEND` 与 `RM` 决策门为准，Agent 不得擅自替用户选择 |
| REV-06 | 依赖评审：新增第三方库需说明用途、许可证、维护状态、是否纯 Go/跨平台、能否避免；禁止引入注释依赖（生成器必须可 `commentstrip`）、禁止 cgo（除非架构组批准） |
| REV-07 | 任务范围纪律：任务只做被要求的范围；不顺手修改无关模块、不改基线文档（`docs/architecture-v3.*`）、不删既有代码/文档；需要偏差时在回复与 `SD §9` 记录，必要时请用户决定 |
| REV-08 | 工作树/分支规则：按任务约定执行（见任务说明）；提交前重跑门禁；合并后更新 `RM` 里程碑状态与 `SD` 实现状态（如状态变化） |
| REV-09 | 部署/运行产物：演示与测试生成的 `var/`、`bin/` 不入库；配置样例由脚本生成或放 `examples/` 且字段与 `SD CTR-C` 一致；不得写死本机路径 |
| REV-10 | 回滚与安全：涉及数据迁移/协议变更的提交必须给出回滚方式与兼容窗口说明；未通过门禁/评审的不得推送到共享分支或发布 |

## 9. 文档同步

| 规则 ID | 规则 |
| --- | --- |
| DOC-01 | 设计事实源是 `docs/design/system-design.md`；实现状态、代码位置、契约/错误码、决定（`DEC`）、偏差（`DEV`/`IMPL`）都以该文件为准；代码不是文档的替代品，注释更不是 |
| DOC-02 | 任何使"已实现/部分实现/未实现"状态变化的改动，必须更新 `SD §5.1` 模块表、`§6.1` 组件表、`§9` 对应偏差状态（并同步 HTML 版本） |
| DOC-03 | 新增/修改契约、错误码、配置字段、表/桶结构时同步 `SD §7/§8`；新增决定写 `SD §10`；新增偏差写 `SD §9`；不在多个文件里各说一套 |
| DOC-04 | `docs/design/roadmap.md` 是执行计划：完成里程碑的验收后勾选状态并写验证证据（命令/测试名/输出摘要）；范围变更须更新范围与依赖，并注明原因 |
| DOC-05 | `README.md`（v0.1 实现说明）与 `SD` 冲突时以 `SD` 为准；README 的"首版自行决定的点"已收口为 `SD §9.2 IMPL-xx`；README 的已知问题已映射到 `SD §11.2` 与 RM，新增已知问题直接登记到 RM/SD |
| DOC-06 | 文档同步必须包含离线 HTML 阅读版：`system-design.md`↔`system-design.html`、`development-standards.md`↔`development-standards.html`、`roadmap.md`↔`roadmap.html`；三页导航互通；HTML 自包含、不依赖外网资源；图用内联 SVG |
| DOC-07 | 文档中的 ID 引用必须真实存在（`MOD/CMP/TBL/CTR/ERR/DEV/IMPL/DEC/PEND/MS/NC/...`）；改号/删号禁止；废弃保留；跨文件引用带文件名或简称 |
| DOC-08 | 文档本身也不写空话：结论先写、规则可执行、每条待定要么有归属人/最晚时间（`PEND`），要么已按授权决定（`DEC`）；不把已决定的问题重新抛回给用户 |

## 10. 自动检查与工具（`CHK-xx`）

### 10.1 注释检查 `commentlint`（语法感知，禁止纯文本搜索）

| 规则 ID | 规则 |
| --- | --- |
| CHK-01 | 提供仓库工具 `tools/commentlint`（Go 实现，`go run ./tools/commentlint [--selftest] [--include-build] [路径...]`；默认无路径时扫描全仓受约束文件，`--all` 为等价全量开关；`--include-build` 额外纳入 `var/gen` 生成树；`--selftest` 运行内置正反例自检）；输出 `path:line:col: NC-01 comment (<kind>)`；退出码 `0` 无违规、`1` 有违规、`2` 工具/解析错误。**禁止用正则/文本 grep 作为准入门禁**（字符串内的 `https://`、`#`、`--` 会误判） |
| CHK-02 | Go 文件：用 `go/scanner`（开启 `ScanComments`）或 `go/parser` 词法扫描，任何 `token.COMMENT`（`//`、`/* */`、构建标签、`//go:*` 指令）即违规；字符串/原始字符串/字符字面量中的 `//`、`#` 属于 token 值，不误判 |
| CHK-03 | `.proto` 文件：**proto 词法器（识别字符串/转义）为主**，负责逐处扫描并输出 `path:line:col` 精确定位；**`protoc --descriptor_set_out --include_source_info` 为存在性兜底**——检查 `SourceCodeInfo.Location` 中 `leading_comments/trailing_comments/leading_detached_comments` 任一非空；词法器有命中时以词法器定位为准，词法器未命中而 descriptor 发现注释时至少报 1 条兜底违规；任一命中即违规 |
| CHK-04 | JSON/JSONC：严格 JSON 解析器（`encoding/json` 等）解析失败且错误指向注释位置即违规；不允许 JSONC 配置。`.tools/protoc/toolchain.json` 等工具链清单同样按严格 JSON 校验，必须完整记录 `protoc`、`protoc-gen-go`、`protoc-gen-go-grpc` 三个工具的版本与 SHA256（见 NC-06 / CHK-16） |
| CHK-05 | YAML：用保留注释的 AST（如 `gopkg.in/yaml.v3` Node 的 `HeadComment/LineComment/FootComment`）检查非空即违规；禁止纯文本逐行扫 `#`（会误判块标量/引号内 `#`） |
| CHK-06 | TOML/INI/conf：用词法扫描器识别字符串、日期、数组与转义后，遇到 `#`/`;`/`//` 注释 token 即违规；不按行 grep |
| CHK-07 | JS/TS：用 TypeScript 编译器 API 的 scanner（`SingleLineCommentTrivia`/`MultiLineCommentTrivia`）或等价词法器；HTML/CSS 用对应词法（`<!-- -->`、`/* */`）并跳过 `<pre>`/字符串；均不得误判字符串/模板字面量/正则中的 `//`、`/*`、`#` |
| CHK-08 | Shell：词法扫描（识别单/双引号、`\` 转义、heredoc、`$()`）后，仅在 token 起始位置的 `#`（非首行 shebang）判违规；PowerShell 检查 `#` 与 `<# #>`、Batch 检查 `REM`/`::`（行首/词法）、Python 检 `COMMENT` token 与模块/类/函数首条字符串文档注释。**允许纯 Go 离线词法/轻量语法实现**（当前 MS-00 实现即纯 Go 词法/轻量解析），**不要求运行环境提供 PowerShell/Python**；如环境可用可选用官方 AST 解析做交叉校验，但门禁不得依赖外部运行时 |
| CHK-09 | 生成代码流水线：`go run ./scripts/generate` 调 `.tools/protoc/bin/` 下固定版本的 protoc 37.1 + protoc-gen-go v1.36.5 + protoc-gen-go-grpc 1.5.1（版本与 SHA256 见 `.tools/protoc/toolchain.json`），生成到 `var/gen`（`scope.json` 的 `generated_paths`）→ `commentstrip`（语法感知：Go 用 `go/scanner` 删除 COMMENT token 并 `gofmt`）→ 生成树注释行必须为 0；用 `go run ./tools/commentlint --include-build` 验证生成树 0 注释；生成物不入库；生成后执行 `go build ./var/gen/...` 验证可编译，并写入 `var/gen/toolchain.json` 记录实际使用的三工具版本与 SHA256 |
| CHK-10 | `commentlint` 范围由 `tools/commentlint/scope.json` 管理：`constrained_extensions`（含 `.yml`，故 `.github/workflows/*.yml` 属受约束代码文件）、`constrained_names`（`Makefile`/`Dockerfile`）、`exempt_paths`（含 `var`，默认豁免）、`exempt_dir_names`（`testdata`）、`generated_paths`（`var/gen`）。默认扫描豁免 `var/`；`--include-build` 纳入 `generated_paths`（`var/gen`）检查；豁免/生成目录变更需评审；工具代码自身也必须无注释并遵循本规范 |
| CHK-11 | 本地/CI 门禁：本地唯一入口为 `go run ./scripts/check`（默认步骤：generate → gofmt → go vet → go test → checkimports → commentlint --selftest → commentlint → commentlint --include-build → run-demo；`-race` 追加 `go test -race ./...`；`-skip-demo` 跳过 run-demo；仅此两个开关），**不另建 Makefile**；CI 由 `.github/workflows/ci.yml` 执行（`scripts/generate` → gofmt → vet → test → race → commentlint selftest → commentlint → commentlint --include-build → checkimports → run-demo）。本地与 CI 均须全部通过：`commentlint` 退出 0、`go run ./tools/checkimports` 通过、`scripts/generate` 生成树 0 注释、`go run ./scripts/run-demo` 输出 `DEMO PASS`。MS-01 清理完成前，`scripts/check` 会在 `commentlint` 步骤按 1258 处存量基线退出 1（预期）。各里程碑的验收标准额外要求：**新增或改动的代码文件不含任何形式的注释** |
| CHK-12 | 防误判自测：`commentlint` 自带 fixture（`tools/commentlint/testdata/`，豁免区）：含 `"https://example.com//path"`、`raw string` 中的 `/*`、YAML 块标量里的 `#`、shell 引号内 `#`、proto 字符串内 `//`、无注释正例与各类注释反例；`go test ./tools/...` 与 `commentlint --selftest` 断言正例 0 违规、反例全部命中。误判率必须为 0 才允许作为门禁 |
| CHK-16 | 工具链固定版本与校验：`protoc` 37.1、`protoc-gen-go` v1.36.5、`protoc-gen-go-grpc` 1.5.1 三个可执行文件固定进项目 `.tools/protoc/bin/`，版本与 SHA256 记在 `.tools/protoc/toolchain.json`（protoc 实测 SHA256 `cbc01dc80d1e9435b2f1e9e4faafa89c1b001807b46eae5f3ebe0e876f7ef344`，其余两工具实测值见 NC-06）；`scripts/generate` 默认优先使用 `.tools/protoc/bin/` 下的工具（环境变量覆盖时仍按 `.tools/protoc/toolchain.json` 校验版本与 SHA256，`.tools` 缺失才回退 GOPATH → PATH）并输出实际来源；`scripts/check` / CI 的 `generate` 步骤须成功且生成树注释行 0 |

### 10.2 其它结构检查

| 规则 ID | 检查 | 实现建议 |
| --- | --- | --- |
| CHK-13 | 依赖方向 | `tools/checkimports`：用 `go list -deps -json` 断言 `SD §5.2` 禁行（`core` 不依赖 `touchpoint/demo`；`inference` 不依赖 `store`；`touchpoint` 不依赖 `core`；`core` 不扫出业务标识 `alerting`/`alert-triage`/`demo` 等） |
| CHK-14 | 契约/ID 完整性 | `tools/checkids`（可选，MS-01 起）：扫描 `docs/design/*.md` 的 ID 定义与引用，确认引用存在、无重复定义、错误码字面码唯一；`SD §8.9` 与代码错误码表一致 |
| CHK-15 | 版本与密钥扫描 | CI 禁止提交私钥/`*.key`/`var/`/`bin/`/`*.pb.go`；大文件与二进制检查；`go mod tidy` 后 `go.mod/go.sum` 变化需评审 |

