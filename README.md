# Agent OS v0.1（星核 + 触点 + 原生协议端到端闭环）

依据 `docs/architecture-v3.md` 实现的可运行第一版：**星核（Go）+ 系统触点（Go）+ Touchpoint Protocol（gRPC 双向流）+ 演示用假「告警 + 工单」系统（经 MCP server 暴露）+ Temporal 持久工作流**，用与业务无关的主链路跑通「告警事件 → 事件上行 → 漏斗 → 触发 → 任务 → 审批挂起 → 批准 → 命令 → 回执 → 对账」，并演示断线续传、去重（游标重放）、信用背压与急停。

> 首版用演示系统代替真实业务系统；星核代码（`core/`）里**没有任何演示系统的操作知识、工具名或凭证**——所有系统操作都经触点提供的 MCP 工具发生（`core/` 中检索 `alerting` / `alert-triage` / `demo` 无命中；`ticket` 只命中通用的 `ApprovalTicket` 字段名）。

---

## 1. 一条命令跑起来

前置：Go 1.24（已验证 `go1.24.4 windows/amd64` 与 `go1.24.4 linux/amd64`；Linux 需 `gcc` 才能跑 `-race`）。Temporal CLI 固定版本 1.11.0：平台二进制与 SHA256 记在 `.tools/temporal/toolchain.json`（Windows `.tools/temporal/temporal.exe`、Linux `.tools/temporal/temporal`），缺失时执行 `go run ./scripts/fetch-temporal` 下载并校验；运行时也可用 `AGENTOS_TEMPORAL_BIN`（须为 1.11.0）或 `PATH` 中的 `temporal`（须为 1.11.0），缺失/版本或哈希不匹配会明确报错。**不需要 Docker**（本机 Docker daemon 未运行，改用 Temporal CLI dev server）。protoc 工具链同样按平台固定在 `.tools/protoc/bin/`（版本与 SHA256 见 `.tools/protoc/toolchain.json`，含 `platforms.windows-amd64` 与 `platforms.linux-amd64`）。

在项目根目录 `D:\Projects\agent_OS` 执行：

```powershell
go run ./scripts/run-demo
```

这一条命令会：

1. 先调用 `go run ./scripts/generate`：用 `.tools/protoc` 固定版本工具链（protoc 37.1 + protoc-gen-go 1.36.5 + protoc-gen-go-grpc 1.5.1，记录在 `.tools/protoc/toolchain.json`）把 `proto/touchpoint/v1/touchpoint.proto` 生成到 `var/gen/proto/touchpoint/v1/`，并立即经 `commentstrip` 剥离生成器自带注释与校验零注释；生成代码不放在 `proto/touchpoint/v1`、不入库；
2. 用 `go build` 把 4 个二进制构建到 `bin/`（`demo-system.exe`、`mcp-server.exe`、`agentd.exe`、`touchpointd.exe`）；
3. 在独立运行目录 `var/demo-run-*`（每次运行新建隔离）生成配置、**本地生成** ed25519 密钥（公钥写进配置，私钥只在本地 run 目录，代码里无密钥）与随机空闲端口、随机管理员令牌（只经环境变量 `AGENTOS_ADMIN_TOKEN` 传给星核）；
4. 从零启动全部组件：演示系统（假告警 + 工单 HTTP API）→ MCP server → Temporal CLI dev server（`--db-filename` 指向本次运行目录）→ 星核（`cold_start=true`）→ 触点（注册、上报能力清单含 skill 索引，冷启动结束）；
5. 依次执行阶段 4–9（主闭环、断线续传、去重重放、信用背压、急停、审计校验），最后输出 `DEMO PASS` 并以 0 退出；失败时打印各组件日志末尾并以 1 退出；
6. 运行产物在独立目录 `var/demo-run-*/`（配置、密钥、bbolt 数据、`logs/*.log`），输出末尾会打印本次运行目录。

重启/强杀 E2E（独立命令，覆盖星核被强杀、触点被强杀、两者同时被强杀三场景）：

```powershell
go run ./scripts/restart-e2e
```

输出末尾 `RESTART E2E PASS`；每次运行使用独立目录 `var/restart-e2e-*` 与独立 Temporal `--db-filename`。

也可以分别构建/运行单组件（先执行 `go run ./scripts/generate` 生成 `var/gen/proto/touchpoint/v1`；直接运行 `go test` / `go vet` 前同样需要先生成，或直接运行会自动先执行生成的 `go run ./scripts/check`）：

```powershell
go run ./scripts/generate
go build -o bin/agentd.exe ./core/cmd/agentd
go build -o bin/touchpointd.exe ./touchpoint/cmd/touchpointd
go build -o bin/demo-system.exe ./demo/cmd/demo-system
go build -o bin/mcp-server.exe ./demo/cmd/mcp-server
# 配置样例见 run-demo 生成的 var/demo-run/core.json 与 touchpoint.json
bin\agentd.exe -config var\demo-run\core.json
bin\touchpointd.exe -config var\demo-run\touchpoint.json
```

> `.tools/`（Temporal CLI 1.11.0 + protoc 37.1 + protoc-gen-go 1.36.5 + protoc-gen-go-grpc 1.5.1；Temporal 清单 `.tools/temporal/toolchain.json`、protoc 清单 `.tools/protoc/toolchain.json`）、`bin/`、`var/`（含 `var/gen/` 生成代码与每次独立的运行目录）都是本机开发工具与运行产物，不是源码交付物。Temporal 可用 `go run ./scripts/fetch-temporal` 重新获取并校验；Linux 侧 protoc/插件需按 `.tools/protoc/toolchain.json` 的 `platforms.linux-amd64` 放入 `.tools/protoc/bin/`（`protoc`、`protoc-gen-go`、`protoc-gen-go-grpc`，无 `.exe` 后缀）。

---

## 2. 自动化测试

```powershell
go test ./... -count=1 -timeout 240s
go test -race ./... -count=1 -timeout 240s
go run ./scripts/restart-e2e
```

（测试不需要外部 Temporal server：工作流测试用官方 `go.temporal.io/sdk/testsuite` 内存测试环境；协议/链路集成测试使用进程内真实组件 + 真实 gRPC；端到端演示与重启 E2E 用真实 Temporal CLI dev server。MS-04 起在 Windows amd64 与 Linux WSL2 amd64（Go 1.24.4）双平台验证 `go test`、`go test -race`、`run-demo`、`restart-e2e`；多触点独立注册/路由/断连隔离见 `tests/ms04_multitouch_test.go`。）

当前结果：**6 个测试包全部通过（22 个测试函数 + 8 个子用例）**，`go vet ./...` 无告警。

| 必须验证的行为 | 自动化测试 | 怎么验证的 |
| --- | --- | --- |
| 断线续传不丢不重 | `tests.TestDisconnectResumeNoLossNoDup` | 真实 gRPC 双向流 + 真实触点 + 演示系统：断开连接后在断线期间注入 2 条告警，事件写入触点本地未确认队列（`unacked=2`），重连后按 `Welcome.acked_cursors` 裁剪并续传；星核事件日志恰好 3 条、`events_accepted=3`、重复 0、任务 1；随后 `action=replay` 重放 cursor 1..3 → `duplicate_cursor+3`、不新增任务 / 日志 |
| 重复事件被去重 | `tests.TestDuplicateEventsDeduped` | 协议级 fake 触点：同 `dedup_key` 不同 cursor → `duplicate_dedup_key`；同 `(source,cursor)` 不同 `dedup_key` → `duplicate_cursor`；星核事件日志恰好 2 条、触发 2 次、漏斗只看到 2 条；并断言 4 个消费者游标（funnel/situation/audit/replay）独立推进到水位 2、态势摘要不存 payload 明细 |
| 信用收紧时触点减速 | `tests.TestCreditTighteningSlowsTouchpoint` | 真实触点 + 暂停漏斗消费者制造积压：`window=2 / low=1 / high=2`，注入 6 条事件；星核把 `credit=0, action=pause`，触点只送出 2–3 条后停住（`credit=0`、本地 `unacked=3..4`），恢复消费者后全部 6 条送达、`backlog=0`、`credit_action=normal` |
| 未批准的命令不执行 | `touchpoint.TestPEPUnapprovedWriteNotExecuted`、`governance.TestApprovalFlowArgsDigestAndDualApproval`、`orchestration.TestWorkflowEstopBlocksWriteCommand` | 触点 PEP：无审批凭证 → `needs_approval`；审批绑定的 `args_digest` 不匹配 / 过期 / 参数被篡改 → `denied`；全过程工单保持 `open`、副作用 0；治理关口：写步骤未带有效凭证时 `AuthorizeCommand` 直接拒绝（`approval_required` / `approval_invalid`）；不可逆写要 2 名互异审批人（1 人或同一人两次 → 拒绝） |
| 重试不产生重复副作用 | `touchpoint.TestPEPRetryNoDuplicateSideEffects`、`orchestration.TestWorkflowRetryNoDuplicateSideEffect`、`orchestration.TestWorkflowReconcileAfterLostReceipts` | 触点：同幂等键 + 同 `args_digest` 重试返回同一 `receipt_id`、工单 `actions` 仍为 1、`idempotency_hits=1`；同键不同参数 → `idempotency_key_conflict`；工作流：模拟「副作用已发生、回执丢失」→ Temporal Activity 重试复用同一幂等键 → 幂等命中返回原回执，`sideEffects=1`；回执持续丢失时 Activity 重试耗尽 → 主动 `reconcile` 查询幂等表 → `reconciled_executed`、任务成功、副作用仍为 1 |
| 急停后不再下发命令 | `tests.TestEstopBlocksNewTasks`、`orchestration.TestWorkflowEstopBlocksWriteCommand`、`orchestration.TestWorkflowEstopSignalCancelsWaiting` | 集成：全局急停后事件仍入日志但触发被阻断（`funnel.estop_blocked+1`）、不创建任务，解除后恢复；工作流：审批挂起期间急停（无论是否收到急停信号、即使审批被批准）→ 任务 `canceled`、写命令 0 次下发、副作用 0；急停信号直接取消等待中的审批（审批记录 `canceled`） |
| 冷启动窗口生效 | `tests.TestColdStartWindowBuffersEvents` | 星核以 `expected_touchpoints=[tp-fake]` 启动（`cold_start=true`）；fake 触点先发 3 条事件再注册：事件只进事件日志缓冲（`events_accepted=3`），漏斗计数为 0、任务 0、无 Command 下发、积压触发 `pause` 背压；发送带 skill 索引的 `Register` 后冷启动结束，3 条缓冲事件被消费并触发 3 个任务 |
| 漏斗规则（去重/阈值/风暴抑制，可配置） | `core/funnel.TestFunnelRulesThresholdAndCounters`、`TestFunnelStormSuppression`、`TestFunnelPriorityAndSensitivityConditions` | 阈值 `severity<=2` 通过 / `severity=3` 记 `threshold_not_met` / 不匹配记 `no_rule_match`；改配置阈值后结果变化；窗口内超过 `max_per_window` 记 `storm_suppression`，滑窗后恢复；priority / sensitivity 条件与嵌套 payload 字段 |
| 其它 | `touchpoint.TestSkillHistoryAndDigest`、`TestPEPTokenAndScopeChecks`、`TestPEPIrreversibleRequiresTwoApprovers`、`core/audit.TestAuditHashChainAndTamperDetection`、`core/governance.*`、`core/orchestration.TestWorkflowApprovalLoop` | skill 当前/历史版本拉取与摘要验签、已发布版本不可变；令牌 audience/过期/签名/权限/敏感度/未知工具/只读动作写工具；哈希链篡改检出；权限、预算、审批、急停范围、唤醒配额；Temporal 工作流审批挂起→批准→重拉校验 skill→命令→回执→对账→Manifest/审计 |

---

## 3. 端到端演示实际输出摘要（`go run ./scripts/run-demo`）

```
[demo] 3/9 启动：演示系统 → MCP server → Temporal dev server → 星核 → 触点
       星核启动：cold_start=true（等待触点重连并注册；期间事件只进缓冲、不做决策、不下发命令）
       触点注册成功：manifest=sha256:3c5cb48… tools=5 skills=1（skill=alert-triage@1.0.0 digest=sha256:e996e91… history=[0.9.0]）cold_start=false

[demo] 4/9 主闭环：注入告警 → 事件上行 → 漏斗 → 触发 → 任务 → 审批挂起 → 批准 → 命令 → 回执 → 对账
       注入 P1 告警：ALT-0001（Checkout API 5xx 激增，service=checkout-api），生成工单 TKT-0001（open）
       任务 task-bff9f152-07e：3 个步骤（read→read→write）；step-1/step-2 只读已自动执行，step-3 写操作被治理挂起等待审批
       待审批 apr-e6aefc81-8de：tool=alerting.ack_ticket risk=reversible_write required_approvals=1 args_digest=sha256:b0722ae…
       审批挂起期间工单状态 = open（未批准的命令在触点 PEP 也不会执行）
       审批通过：approver=oncall-lead，审批凭证绑定 args_digest 与幂等键（Temporal 工作流从挂起恢复）
       任务终态：status=succeeded reconciled=true skill_ref=tp-demo/alert-… manifest=man-51100a3f-a2f
         step-1 tool=alerting.get_alert   status=succeeded decision=allowed outcome=succeeded receipt=rcpt-9d7049f6-…
         step-2 tool=alerting.get_ticket  status=succeeded decision=allowed outcome=succeeded receipt=rcpt-070ea1e5-…
         step-3 tool=alerting.ack_ticket  status=succeeded decision=allowed outcome=succeeded receipt=rcpt-d3f258fe-…
       演示系统工单 TKT-0001：status=acknowledged，副作用动作 1 次（ack_ticket 经 MCP 工具执行；回执验签 + args_digest/result_digest + 幂等键绑定对账通过）

[demo] 5/9 断线续传：断开触点连接 → 断线期间注入 3 条告警 → 重连续传（不丢不重）
       断线续传结果：acked_cursor 1 → 4，events_accepted +3，重复 +0，丢失 0，新增任务 0

[demo] 6/9 去重：请求触点按游标重放已发事件 → 星核按 (source,cursor) + dedup_key 丢弃重复
       重放命令回执：rcpt-6b4ab8ed-… result={"replayed":4,"source":"alerting","from_cursor":1,"to_cursor":4}
       重放 4 条重复事件：duplicate_cursor +4，新增任务 0，events_accepted 不变（4）

[demo] 7/9 信用背压：暂停漏斗消费者制造积压 → 星核收紧 credit → 触点暂停发送 → 恢复后全部送达
       注入 24 条告警后：backlog=5，credit=0，action=pause；已确认游标 9 / 已产生事件 28 → 触点减速/暂停，剩余 19 条留在触点本地未确认队列
       恢复消费者后：backlog=0，credit_action=normal，acked_cursor=28（24 条全部送达），新增任务 0

[demo] 8/9 急停：在途任务挂起审批时触发全局急停 → 任务取消、审批中止、新事件被阻断、不下发任何命令
       全局急停已触发（signaled_tasks=1）；任务 task-e90ff71d-02f 处于 waiting_approval
       急停后对已取消审批点击批准：被拒绝（HTTP 409：approval apr-d…）
       在途任务 task-e90ff71d-02f：status=canceled（reason=estop: 演示全局急停），工单 TKT-0029 未被确认（副作用 0 次）
       急停期间注入 P1 告警：触发被阻断（funnel.estop_blocked +1），任务总数不变（2），新工单 TKT-0030 保持 open、副作用 0

[demo] 9/9 审计哈希链校验与收尾
       审计哈希链校验：valid=true records=63；记录类型分布=map[admin:5 approval:4 assembly:3 command:5 estop:3 event:30 intent:2 receipt:5 reconcile:6]

[demo] DEMO PASS：v0.1 主链路与协议场景全部通过
```

（`backlog`、暂停时已确认游标、剩余队列条数、receipt/hash 等随调度与每次运行略有不同；结构性结论是确定的：规划 3 步、重放 4 条、注入 24 条后必有事件留在触点队列、恢复后 28 条全部送达、审计链 valid=true。）

---

## 4. 目录与组件

```
D:\Projects\agent_OS
├─ proto/touchpoint/v1/      Touchpoint Protocol 定义与说明
│   ├─ touchpoint.proto      南向协议消息与服务（gRPC 双向流；零注释，字段语义见 PROTOCOL.md 与系统设计 §8.2）
│   └─ PROTOCOL.md           协议说明文档（握手/清单/事件/游标/确认/命令/回执/信用背压/心跳/重放/签名规范/字段语义补充）
├─ var/gen/proto/touchpoint/v1/   构建期生成的协议 Go 代码（`scripts/generate` 生成到 `var/gen` 并经 `commentstrip` 剥离注释；不入库）
├─ shared/sign/              星核与触点共用的 ed25519 签名、确定性编码与摘要工具
├─ core/                     星核（Go）
│   ├─ cmd/agentd/           星核进程入口（-config core.json）
│   ├─ config/               配置结构与默认值（待定数值全部是配置占位）
│   ├─ store/                bbolt 嵌入式存储：事件日志、去重表、acked_cursor、消费者游标、任务、审批、回执、急停、审计、态势
│   ├─ audit/                append-only 哈希链审计（§11.3 字段子集）
│   ├─ registry/             运行时注册（内存/易失）+ 能力清单契约校验（缺项按最严 / 不合格不注册）
│   ├─ gateway/              接入层：gRPC 长连接、握手、注册、心跳、信用背压、冷启动窗口、命令/回执/技能路由
│   ├─ pipeline/             分发器：多消费者（funnel / situation / audit / replay）独立 consumer_cursor、at-least-once、可暂停
│   ├─ funnel/               L1 漏斗规则（过滤/阈值/风暴抑制/计数）+ Trigger Policy 引擎 + 唤醒配额/急停检查
│   ├─ governance/           治理关口：请求人令牌与权限、敏感度、预算、审批（单/双人、args_digest 绑定）、审批凭证、急停、唤醒配额
│   ├─ inference/            推理接口 + 确定性 mock 推理 + OpenAI 兼容（anspire 占位，环境变量读配置）
│   ├─ orchestration/        Temporal 工作流 TaskWorkflow + Activities + 任务状态机存储 + 对账 / unknown 队列
│   ├─ control/              本地控制面 HTTP API（审批决定、急停、断开模拟、重放、暂停消费者、状态/审计查询；仅 127.0.0.1）
│   └─ app/                  装配 + 4 个消费者实现
├─ touchpoint/               系统触点（Go）
│   ├─ cmd/touchpointd/      触点进程入口（-config touchpoint.json）
│   ├─ channel.go            常驻 gRPC 双向流客户端：握手、注册、心跳、信用发送、断线重连、续传、技能应答
│   ├─ pep.go                本地 PEP：令牌/权限/敏感度/幂等/审批凭证/参数摘要校验、经 MCP 执行、签名回执、对账、重放
│   ├─ mcp.go                MCP 客户端（HTTP JSON-RPC：server/discover、tools/list、tools/call）
│   ├─ skills.go             skill 包加载、校验、索引、L2/L3、历史版本保留与按版本拉取
│   ├─ perceiver.go          alert-poll 感知器（轮询演示系统告警 → 规范化事件 → 本地持久队列）
│   ├─ store.go              触点本地存储：每源游标、未确认队列、事件日志、幂等表、回执
│   └─ config.go
├─ demo/                     演示系统（仅演示，不代表真实舱段）
│   ├─ system/               假「告警 + 工单」系统 HTTP API（查告警/查工单/确认/关闭；actions 记录副作用次数）
│   ├─ mcpserver/            把演示系统经 MCP 工具暴露（alerting.list_alerts / get_alert / get_ticket / ack_ticket / close_ticket）
│   ├─ cmd/demo-system, cmd/mcp-server
│   └─ skills/alert-triage/  触点发布的 skill 包：当前 1.0.0 + 历史版本 0.9.0
├─ scripts/run-demo/         一键端到端演示编排器（入口先调用 `scripts/generate`，再运行 `scripts/run-demo/runner` 构建、生成配置/密钥、起停进程、跑场景、断言、输出）；`scripts/generate` 生成协议代码；`scripts/check` 汇总门禁
├─ tests/                    协议/链路集成测试（真实 gRPC + 真实触点 + 演示系统，TemporalDisabled）
├─ .tools/                   Temporal CLI 1.11.0、protoc 37.1、protoc-gen-go 1.36.5、protoc-gen-go-grpc 1.5.1（`.tools/protoc/toolchain.json` 记录版本与 SHA256；本机开发工具）
├─ bin/                      构建出的二进制（run-demo 生成）
├─ var/                      运行产物（run-demo 生成；var/demo-last-output.txt 为最近一次完整输出）
└─ go.mod / go.sum / README.md
```

### 主链路（v0.1 实际实现）

```
演示系统(告警+工单 HTTP)
   ↑ ④ MCP tools/call（触点本地 PEP 通过后才调用）
触点 (perceiver 轮询 → 规范化 Event → 本地持久队列/游标)
   │ ① 统一 gRPC 双向流（TouchpointMessage/CoreMessage）
   ▼
星核接入层（握手 Hello/Welcome、Register 清单校验、心跳、信用 Backpressure、冷启动窗口）
   ▼ 事件日志（bbolt，全局 seq + 每源 cursor；L0：schema/cursor/dedup_key 去重）
分发器（consumer_funnel / consumer_situation / consumer_audit / consumer_replay 各自游标）
   ▼ consumer_funnel
漏斗 L1（可配置规则：过滤/阈值/风暴抑制）→ Trigger Policy（条件、唤醒配额、急停闸门）
   ▼
Temporal TaskWorkflow
   PreparePlan：L1 index → DescribeSkill(L2) → FetchSkill(L3，校验签名/摘要/逐文件摘要) → mock 推理(结构化决策) → Context Manifest
   PrepareStep(治理关：权限/敏感度/预算/幂等键；写操作 → 需要审批)
       └─ 写操作：CreateApproval → 工作流挂起 wait waiting_approval（Temporal 持久等待，不占进程）
            审批决定（本地控制面）→ 治理签发 ApprovalCredential（绑定 args_digest/idempotency/task/run/step/审批人）
            → 信号恢复 → ReloadSkill（按 skill_ref 重新 FetchSkill 校验摘要与签名）→ PrepareStep(带凭证)
   ExecuteStep：AuthorizeCommand(重校急停/权限/审批，现签短时 RequesterToken) → Command 下行
            → 触点 PEP 本地复核 → MCP 工具 → 签名 Receipt 上行
            → 星核验签 + args_digest/idempotency/task-run-step 绑定 → 对账审计 → 步骤 succeeded
            （超时/无回执/回执不合法：Temporal 重试同幂等键；耗尽后 ReconcileStep action=reconcile；无法判定 → unknown 人工对账队列）
   FinalizeTask：全部步骤成功 → 任务 succeeded + reconciled
```

---

## 5. 首版没做什么（范围外 / 留给后续）

按任务约定与 `docs/architecture-v3.md`：

- **北向客户端适配层**：没有实现正式中枢接入协议 / A2A / 客户端兼容层；只留了 `core/control` 的本地 HTTP 控制面作为 v0.1 审批、状态查询、急停与运维动作的临时替身（不是正式北向协议，没有 IM/Web 客户端）。
- **态势与记忆的完整模型**：只有 `consumer_situation` 最小摘要（按 `source/entity` 记录最近事件类型、游标、计数，不存 payload 明细）；没有记忆（情景/语义/程序）、没有资产注册表 / Context Manifest 服务 / 检索。
- **anspire 真实接入**：`inference.Provider` 接口 + 确定性 `mock` 默认实现；`openai-compatible` 适配器只是占位（从 `AGENTOS_MODEL_BASE_URL` / `AGENTOS_MODEL_API_KEY` / `AGENTOS_MODEL_NAME` 读配置，经 `/chat/completions` 要求 JSON 决策），**未对真实 anspire 实测**。
- **多舱段 / 多触点**：只验证单舱段（演示系统）单触点；协议与注册支持多触点（按 `touchpoint_id` 路由、工具归属校验），但未做多触点并发演练。
- **真实系统接入 / MCP 目标绑定（D40）**：只有假系统；MCP 只作为触点内的工具层被使用（触点调自己的 MCP server）；「触点 = MCP server、星核 = MCP client」的南向目标绑定不在此版；`TriggerPolicyUpdate` / `BudgetUpdate` / `ApprovalDecision` / `Cancel`、`CapabilityManifestChanged` 触点主动触发未启用（schema 已定义）。
- **触点脚本沙箱（wazero）、功能模型、WASM 技能**：未做；skill 包只含 `SKILL.md` + `procedure.json`。
- **手动接管、不可逆双人演练界面、触点失陷隔离**：手动接管未实现；不可逆双人校验已在治理与 PEP 实现并通过单测，但没有演示 UI；触点失陷隔离（吊销 / 隔离事件）未实现。
- **安全传输（mTLS）与正式身份**：未接公司 IdP / RFC 8693；用星核本地签发的 ed25519 短时请求人令牌（`sub`=请求人、`act`=agentos-core、`audience`=触点、`scope`、`max_sensitivity`）表达委托；localhost 明文 gRPC + 签名握手 / 签名回执。
- **取消（cancel）、同构流分片、degraded 自动降级、draining/retired 运维流程**：未实现（`Command action=cancel` 回不支持回执）。
- **补偿 / 反向工具调用**：协议与审计留了字段，未实现补偿调度。
- **数据保留期清理**：去重表过期条目只在查询时判断过期（不主动清理）；事件日志 / 审计 / 幂等表保留期配置占位未生效；触点事件日志容量上限（`event_log_max_events`）已实现，星核事件日志裁剪未实现（`event_log_max_events=0`）。
- **评测集 / 指标采集 / OTel / SIEM 对接**：只有漏斗计数、接入层计数、审计哈希链；未做指标导出与 trace 上报。
- **Linux/macOS 实测**：只在 Windows 10 + Go 1.24.4 上跑过（脚本用 `go run`，无平台特定 shell 依赖，但未在 Linux 验证）。

---

## 6. 首版自行决定的点

文档标「提议 / 待定 / 未写」而实现必须定稿的地方（均不替用户拍板待定数值，数值全部在配置里占位）：

1. **模块划分与依赖**：单 Go module `agentos`；`core/ touchpoint/ demo/ proto/ scripts/ shared/ tests/`。存储用纯 Go 的 `go.etcd.io/bbolt`；HTTP 用标准库；Temporal 用官方 Go SDK `v1.34.0` + 本地 CLI dev server（本机 Docker daemon 不可用，CLI 可行）。
2. **协议消息集定稿（P1）**：包名 `touchpoint.v1`；上行 `Ack` 对应文档"下行命令的确认"，下行 `EventAck` 对应文档"Ack 上行事件"；`Command.action ∈ tool_call/read/write/reconcile/replay/cancel`（编排对只读工具发 `read`、写工具发 `write`，PEP 对 `action=read` 指向写工具 fail-closed）；`Receipt` 增加 `kind` / `reconcile_status` / `result_json` / `touchpoint_id`；`Event` 增加 `event_type` / `entity_id`。
3. **签名与摘要规范**：所有签名对象用确定性 protobuf 编码（`Deterministic: true`，签名字段清空）做 ed25519；`args_digest` / `result_digest` = `sha256:` + hex(sha256(规范化 JSON，map 键字典序))；`manifest_version = sha256(清空 signature 与 manifest_version 后的确定性编码)`；skill 包摘要 = 逐文件 `(path, sha256, size)` 按 path 排序后求 sha256。
4. **握手安全**：触点 `Hello` 带 ed25519 公钥与对固定串的签名；星核按配置中固定的触点公钥 / owner / scope 校验（pin + 时间戳 ±5 分钟），版本白名单 `tp.v1`，不匹配 `Welcome{accepted:false}` fail-closed。mTLS 留待后续。
5. **连接对象与冷启动**：连接状态 `connecting/registering/active/draining/disconnected`；冷启动窗口 = 进程启动时 `cold_start.expected_touchpoints` 未全部 active 的时期，期间 `Welcome.cold_start=true`、`consumer_funnel` 闸门关闭（事件仍 L0 持久化进事件日志）、不下发命令；全部期望触点注册 active 或 `max_wait_ms` 超时后结束。
6. **信用背压算法**：`credit = window - backlog`（`backlog = 最后事件 seq - 最慢 consumer_cursor`）；`backlog >= high_watermark` → `credit=0, action=pause`；`>= low_watermark` → `credit=window-backlog, action=slow` 且带 `retry_after_ms`；否则 `credit=window, normal`。`Backpressure.credit` 是**绝对余额**（替换触点当前余额）；星核在每收到一条事件后、以及消费者推进导致 credit/action 变化时下发；`Welcome.initial_credit` 为初始余额。
7. **事件日志双轨**：星核事件日志用全局自增 `seq` 做多消费者游标，协议游标用每源 `cursor`；`(source,cursor)` 索引用于重放 / 续传去重；`dedup_key` 去重窗口（`dedup_window_ms`）命中即 Ack 丢弃；`acked_cursor` 为每源最高连续水位（只增不减）。
8. **漏斗与触发**：L0（schema/cursor/dedup_key）在接入层 + 事件日志；L1 规则配置模型 = `funnel.rules[]`（`source / event_type / field / op / value`，`field` 支持 `payload.x.y`、`priority`、`sensitivity`、`source`、`event_type`，`op ∈ eq/neq/lt/lte/gt/gte/in`）+ `funnel.storm{window_ms, max_per_window}`；无规则命中 → `no_rule_match`，有规则匹配来源/类型但字段条件失败 → `threshold_not_met`，风暴超限 → `storm_suppression`。Trigger Policy 首版放星核配置 JSON（`triggers[]`：条件、目标 skill、模型档位、预算、唤醒配额、请求人 / 权限子集 / 敏感度上限、意图模板、策略版本）；`escalation`/审批要求由工具副作用决定而非策略单独开关。
9. **确定性 mock 推理的语义**：mock 读取运行期拉取的 skill `procedure.json`（步骤 = `{tool, params, reason, expected_impact}`），把 `{{event.payload.x}}` / `{{requester.sub}}` / `{{intent}}` 等占位符按上下文包渲染为结构化决策（工具、参数、理由、预期影响）；只允许 skill 绑定且在同一触点的工具。它不硬编码任何演示系统知识；文档说"skill 是操作流程全文"，首版把面向模型的自由文本 `SKILL.md` 与供确定性 mock 消费的结构化 `procedure.json` 放进同一个签名 skill 包（L3 一并返回）。
10. **skill 包格式与历史版本**：包目录 `skill_id/version/{manifest.json, procedure.json, SKILL.md}`；触点启动时把发布目录（`skills.source_dir`）里的新版本复制进私有 `skills.store_dir`，**已存在版本不覆盖（不可变）**——因此历史版本一直保留；`current` 配置指定当前版本；`SkillIndex.history_versions` 列出其余版本；`DescribeSkill` / `FetchSkill` 显式 `version` 可拉历史版本（`is_historical=true`）。星核审批恢复用 `ReloadSkill` 按 `skill_ref` 重拉并校验。
11. **审批模型**：星核在**下发前**按工具副作用预判并挂起（不依赖触点上行 `ApprovalRequest`）：只读自动；可逆写 1 名审批人；不可逆写 2 名互异审批人；审批人须在配置白名单内且不能是请求人本人；同一步骤不可重复审批、重复同一审批人无效；审批 TTL 超时 → 任务失败 `approval_timeout`；拒绝 → 任务失败 `approval_rejected`；急停 → 审批标记 `canceled` 且任务 `canceled`。审批凭证 = 星核签名的 `ApprovalCredential`（绑定 approval_id / tool / args_digest / idempotency_key / task/run/step / 审批人列表 / 过期时间 / policy_version），由审批决定信号送入 Temporal 工作流（持久化在历史里）。
12. **审批决定与运维动作的入口（北向替身）**：本地控制面 HTTP API（默认只绑定配置的 `control_listen`，首版仅 127.0.0.1；若 `admin_token_env` 指定的环境变量非空则要求 `X-Admin-Token`）：`GET /api/status`、`/api/registry`、`/api/tasks[/{id}]`、`/api/manifest/{task_id}`、`/api/approvals?status=`、`POST /api/approvals/{id}/decision`、`POST /api/admin/estop`、`/api/admin/estop/release`、`POST /api/admin/disconnect`、`POST /api/admin/replay`、`POST /api/admin/consumers/{name}/pause|resume`、`GET /api/audit`、`/api/audit/verify`、`/api/unknown`、`/api/situation`。
13. **幂等与回执**：幂等键 `sha256("idem|" + task_id + "|" + run_id + "|" + step_id)`；触点幂等表存 `{args_digest, outcome, receipt_id, receipt_json}`，**失败终态也存**（重复请求返回同一回执）；读操作也写幂等表（比文档"读可省略"更严）；幂等命中直接返回原已签名回执（不改字段，`idempotent_replay` 保留不用）；星核接入层把验签通过的命令回执按 `idempotency_key` 落 `receipts` 桶，Activity 重试时直接复用，不再重复下发。
14. **对账流程**：正常回执验签 + 绑定核对通过即写一条 `reconcile / matched` 审计；Activity 重试耗尽（超时 / 无回执 / 回执非法 / outcome=unknown）→ `ReconcileStep` 下发 `Command{action:"reconcile", params:{idempotency_key}}`；触点幂等表有记录 → `reconcile_status=executed` 且 `outcome` 取原回执结果（成功才把步骤置 `succeeded`，原结果为失败则步骤失败、不自动重试）；无记录 → `not_executed` → 任务失败 `reconcile: not_executed`；对账查询本身重试耗尽 → `unknown` 队列 + 任务失败 `manual_reconciliation_required`，**不自动重试写操作**。预算超限 v0.1 简化为该步骤被治理拒绝、任务失败（文档目标是暂停并请 owner 批准追加）。
15. **Task / Run / Step 字段定稿**：Task 状态沿用文档 `received/planning/running/waiting_approval/succeeded/failed/canceled/rejected`；首版一个 Task 只有一个 `run-1`（没有重新规划产生新 run）；Step 状态用 `pending/waiting_approval/dispatched/succeeded/failed/unknown`（`reconciling` 只在回执 unknown 时短暂出现；协议层 `acked_command_seq` 只记录在连接上，不落 Step 状态）；Step 记录 `params / args_digest / idempotency_key / approval_id / receipt_id / attempts / idempotent_replay`。
16. **Context Manifest 字段**：`manifest_id`、`task_id`、`run_id`、`dept_id`、请求人、创建时间、触发来源 `trigger:<id>@<policy_version>`、`intent_summary`、`active_skill_ref = touchpoint_id/skill_id@version#digest`、引用列表（skill 包：source=touchpoint_skill、签名状态 verified、选择理由=trigger target_skill）、工具契约摘要（不存全文）、`model_profile / model_tier`、策略决定与版本、审批票据列表、预算、步骤 ID 列表、`manifest_hash = sha256(规范化 Manifest)`。单次装配生成不可变 Manifest，批准恢复时只重拉校验 skill 并追加审批票据，不改 Manifest。
17. **审计字段**：采用 §11.3 字段子集（`audit_id, seq, timestamp_ms, dept_id, requester_id, principal, act_chain, task_id, run_id, step_id, event_type, asset_refs, touchpoint_id, policy_id_version, decision, idempotency_key, args_digest, result_digest, receipt_id, approval_ticket_id, model_profile, trace_id, detail, prev_hash, record_hash`）；`record_hash = sha256(prev_hash + "\n" + 记录 JSON[record_hash 为空])`；覆盖 `event/intent/assembly/approval/command/receipt/reconcile/admin/estop`（`takeover` 预留未用）。
18. **急停范围与行为**：`scope ∈ global | touchpoint | task`，状态落在 bbolt `estop` 桶（重启后仍生效，读不到状态时 fail-closed）；触发时通过 Temporal 信号通知匹配的在途工作流立即取消，同时写紧急停用的触发 / 下发路径都会重新读状态；解除需显式调用。v0.1 无权限校验（谁能触发急停是文档待定 Q15，控制面先不替用户定）。
19. **唤醒配额**：进程内滑动 60 秒窗口按 `trigger_id` 计数（重启清零；配额数值是配置占位）。
20. **感知器**：演示系统在触点侧用 `kind=alert-poll` 轮询 `GET /api/alerts?after_seq=N`；感知器游标持久化；事件 `event_type=alert.raised`、`entity_id=alert.id`、`dedup_key=H(source|alert_id|seq)`、`priority` 按 `severity<=2 → HIGH` 否则 `NORMAL`；告警 payload 作为规范化 JSON 上行。
21. **MCP 实现**：触点内的 MCP 客户端对 HTTP JSON-RPC 2.0 的 MCP 2026-07-28 无状态核心最小子集（`server/discover`、`tools/list`、`tools/call`），未用官方 MCP Go SDK（避免额外依赖，首版自实现约 150 行）；工具副作用类别由 MCP 注解（`readOnlyHint` / `destructiveHint` / `idempotentHint`）与触点配置 `tool_contracts`（权限、敏感度、回滚说明，可覆盖副作用类别）合并生成能力清单。
22. **演示系统语义**：工单 `ack` 仅 `open` 可执行，重复 `ack` 返回 409 且不追加副作用；每次成功的写操作追加到 `ticket.actions`（长度即副作用次数，用来验证"重试无重复副作用"）；`close` 为不可逆写（要求 2 名审批人）。
23. **测试策略**：工作流逻辑用 Temporal 官方 `testsuite` 内存环境（审批/重试/对账/急停）；协议级链路用进程内真实 gRPC + 真实触点 + 真实演示系统/ MCP（`TemporalDisabled` 时用 `RecordingStarter` 记录触发）；E2E 用真实 `temporal.exe server start-dev`。测试与演示的数值（信用窗口、超时、限流）都是测试专用占位值。

---

## 7. 已知问题与风险

1. **传输无加密 / 无 mTLS**：首版 gRPC 是本机明文，只靠签名握手、固定公钥、签名令牌 / 审批凭证 / 回执保完整性；不适合跨主机部署。
2. **控制面无强认证与 TLS**：仅 127.0.0.1 + 可选共享 `X-Admin-Token`，无角色 / 审批人身份强认证（审批人只是字符串白名单）；这是北向适配层落地前的临时替身。
3. **信用模型的瞬时超发**：`Backpressure.credit` 是绝对余额（替换而非增量授权）；在极端并发调度下触点在处理到 `pause` 前可能凭旧的正 credit 多送少量事件（它们仍会被正确处理并计入 backlog，不影响不丢不重与幂等）。首版通过高位/低位水印与演示 burst 保证背压可观察；严格窗口语义需要增量式 grant（后续可改协议字段语义）。
4. **单源发送顺序**：触点未确认队列按 `(source, cursor)` 字典序选下一条，多事件源并存时低字典序源可能让其它源等待（单源演示无影响；多源时需轮询调度）。
5. **触点本地队列溢出策略未实现**：只配置了容量 `max_unacked_queue`，未实现"满时合并 / 丢弃可重建低优先级并上报"，队列溢出会怎样没有保护测试。
6. **保留期 / 清理未实现**：去重表过期条目不做主动清理（只在查询时判断）；星核事件日志、审计、幂等表、回执没有 TTL 清理；`event_log_max_events` 只在触点侧生效。长期运行磁盘会增长。
7. **预算与配额**：任务预算超限直接失败（未实现"暂停并请 owner 批准追加"）；`max_tokens` / `max_cost` 对 mock 推理恒为 0、未强制；`max_wakeups` 未按触发源累计；唤醒配额在内存中，重启清零；配额不是按部门 / 事件源多层。
8. **对账 unknown 只有队列与查询 API**（`GET /api/unknown`），没有人工处理界面、自动补偿调度或反向工具补偿；`reconcile not_executed` 直接失败而不自动重发（文档允许重试但首版保守）。
9. **进程重启演练**（MS-04 已关闭）：`go run ./scripts/restart-e2e` 覆盖星核/触点/双杀三场景（强制终止后重启），断言事件不丢不重、任务恢复终态、审批 TTL 与凭证、幂等无重复副作用、审计链 `valid=true`、`acked_cursor` 水位一致，输出 `RESTART E2E PASS`；Temporal dev server 每次运行使用独立目录 `var/<run>-*` 与 `--db-filename`（`var/demo-run-*`、`var/restart-e2e-*`），不再跨运行复用数据。
10. **能力清单变更未做运行时触发**：`CapabilityManifestChanged` 星核能收，但触点侧没有"发布新 skill 版本并推送清单变更"的运行时入口（skill 新版本在触点启动加载时才会进入 store；历史版本通过加载新版本目录的测试验证）。
11. **审批 `ApprovalRequest → ApprovalDecision`、`TriggerPolicyUpdate`、`BudgetUpdate`、`Cancel` 未启用**：消息与 schema 已定义；急停与审批走星核侧控制面。
12. **演示系统的回滚说明是占位**：`ack_ticket` 的 `rollback` 文案说明演示系统没有反向接口，没有真正的补偿实现。
13. **平台**（MS-04 已关闭）：Windows 10 amd64 与 Linux WSL2 Arch amd64（Go 1.24.4）均验证 `go test ./...`、`go test -race ./...`（Linux 无 data race 报告）、`run-demo`、`restart-e2e`；Windows 仍以非 race 的 `go test ./...` 为准（未安装 C 工具链）。
14. **Temporal CLI 为外部二进制**（MS-04 已关闭获取/校验）：固定版本 1.11.0 的 Windows/Linux 二进制与 SHA256 记在 `.tools/temporal/toolchain.json`，可用 `go run ./scripts/fetch-temporal` 下载并校验；`run-demo`/`restart-e2e` 启动前校验版本与哈希（`AGENTOS_TEMPORAL_BIN` 须版本一致），缺失明确报错。Temporal dev server 每次运行数据目录隔离；生产部署仍归 MS-10（Q1 待定）。
15. **Mock 推理的 `procedure.json` 约定**（MS-09 B 已更新，2026-12-26）：确定性 mock 仍只理解这种结构化流程模板；真实 anspire 模型改为阅读 `SKILL.md` 文本产出结构化决策，`procedure.json` 退化为可选机器可读上下文（`manifest.procedure_file` 未显式指定时允许缺失；mock 与 `run-demo` 仍保留该文件；真实 PreparePlan 已用仅 `SKILL.md` 的 skill 包实测）。

---

## 8. 复现与核对清单

- 一键演示：`go run ./scripts/run-demo` → 末尾 `DEMO PASS`；每次运行目录 `var/demo-run-*`（日志在其 `logs/`）。
- 重启/强杀 E2E：`go run ./scripts/restart-e2e` → 末尾 `RESTART E2E PASS`（三场景；运行目录 `var/restart-e2e-*`）。
- 自动化测试：`go test ./... -count=1 -timeout 240s`（Windows）与 Linux 下 `go test ./... -count=1`、`go test -race ./...`；统一门禁 `go run ./scripts/check`（`-race` 追加 race）。
- 协议：`proto/touchpoint/v1/touchpoint.proto` + `proto/touchpoint/v1/PROTOCOL.md`（如修改 proto，用 `.tools/protoc/bin/` 下当前平台固定的 `protoc` 与 `protoc-gen-go` / `protoc-gen-go-grpc` 重新生成；`scripts/generate` 会按平台选择并校验 SHA256）。
- `docs/` 下原有 5 个设计文档未被修改。
- 星核不含演示系统知识：`core/` 中无 `alerting` / `alert-triage` / `demo` 等标识（`ticket` 只出现在通用的 `ApprovalTicket` / `approval_tickets` 字段名中）；演示配置与 `triggers` / `funnel` 规则由 `scripts/run-demo` 在运行时写入 `var/demo-run/core.json`。
