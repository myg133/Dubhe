# 天枢 · Dubhe MS-13 条件项评估：MCP 绑定评估与切换材料包

> 状态：**评估完成，切换未触发（2026-12-28）**——DEC-03 六项条件 **0/6 满足**；结论：**维持现行 gRPC 双向流唯一绑定 + 触点侧 skill+MCP 工具层，不切换、不部分引入、不并行双跑**（DEC-129，按 2026-12-26 授权自行决定、待用户复核）。MS-13 保持 `条件触发/未启动`（本次为 DEC-20 周期性差距评估，不启动切换实现）。
> 用途：给 agent/平台组的评估底稿与后续复核依据；给用户看的版本是 `docs/design/ms13-mcp-binding-eval.html`（由本文生成，文本一致）。
> 依据：`docs/design/roadmap.md` §3 MS-13、§1.4 R-12；`docs/design/system-design.md` §3.2.10、§3.2.11、§9.1 DEV-37、§10 DEC-03/04/20、§10 DEC-129；`docs/architecture-v7.md` D27/D31–D40；`proto/touchpoint/v1/touchpoint.proto`。
> 外部事实检索日期：2026-12-28（公开检索；MCP 2026-07-28 为最新稳定修订，截至 2026-11-26 无更新修订或候选版，下一版目标 2027-03-30）。外部检索仅作规范/生态证据，不代表本机安装或实测过第三方 SDK。

## 0. 结论摘要

**结论：维持现行，不切换；R-12 暂不实现、不排期。** 这是按 DEC-03「六项全满足才整体切换（不并行、不分阶段双跑）」与 DEC-20「规范发布后只评估、不自动切换」得到的直接结果，不是消极维持。

| 项 | 结论 | 一句话依据 |
| --- | --- | --- |
| DEC-03 六项条件 | **0/6 满足**（①–⑥ 均未满足；其中 ①②③④ 部分要素已出现但不满足原文口径） | 见 §2 逐条核验；核心缺口：可靠续传/确认原语被移除、Tasks 迁为扩展非核心、Skills 扩展非核心且版本/签名完整性不足、我方 conformance 未建未跑、三块 profile 未定义/实现、无影子对比 |
| 方案建议 | **A 不切换（维持现行）**；否决 B 部分引入（含星核直连外部 MCP 上游、双跑/部分绑定）；C 全切换仅在六项全满足 + 用户批准后按 D40 执行 | 见 §3；现行架构已在 cabin1-VM 端到端闭环跑通，切换无实证收益 |
| 架构不变量 | 不切换：D27/D31–D39 全部保持；星核直连外部 MCP 上游违反 D27/D31/D32/D39/DEC-04，明确不做；全切换只有在「星核仅作触点的 MCP client、tp.v1 语义经 `io.agentos/*` 扩展承载、系统工具不进星核」时才不违反 D27，当前条件不成立 | 见 §4 |
| R-12 星锚多 MCP 上游 | **暂不实现**；维持单数 `mcp_server_url` + 聚合 MCP server 优先；触发条件满足后再按只增不改实现 `mcp_upstreams[]` | 当前 cabin1 单系统单上游，聚合模式零代码够用；原生多上游收益（省触点实例/治理面）与成本（配置/路由/健康/技能绑定）见 §5 |
| MS-13 里程碑状态 | **条件触发/未启动**（2026-12-28 差距评估完成；切换路径未启动） | roadmap §3 验收口径；DEC-129 |
| 落档 | 本报告 `.md`/`.html`；SD §3.2.10 第 7 条、§3.2.11、DEV-37、§10 DEC-129；roadmap §1.4 R-12、§3 MS-13、§6；`var/ms13-evidence/` | 见 §7 |

**诚实口径**：本次没有做任何 MCP 绑定实现或影子对比，不能声称「已评估过切换收益/风险」——只评估了是否满足触发条件、方案与不变量的相容性、以及 R-12 的建模与成本；切换收益对比要等 ①–⑤ 具备后才能做（条件 ⑥ 本身要求影子数据）。

## 1. 评估范围、输入与事实基线

### 1.1 现行架构事实（用户多次纠正后定型，D31–D39）

- **南向唯一绑定**：gRPC 双向流（`TouchpointCore.Channel`，同一 `touchpoint_id` 一次一个活动连接；默认 mTLS），不使用外部 MQ、不并行第二传输（D24；SD §3.1/§3.2.6）。
- **工具层 MCP 在触点侧**：系统工具全部 MCP 化、由触点提供；触点以 MCP client 连本机/受控 MCP server（`touchpoint/mcp.go`），星核不直连系统 MCP server、不持系统凭证与操作知识（D27、D31、DEC-04「外部 MCP server 只经触点工具层接入」）。
- **skill 在触点侧、与 MCP 强绑定、动态加载、星核不留存**：三级渐进披露（L1 清单/ L2 摘要/ L3 全文），历史版本在触点不可变保留、星核按需拉取不持久保存（D32–D39；SD §3.2.7）。
- **首舱段已按此运行**：cabin1-vm 上 `touchpointd` + `osops` MCP server（5 工具，HTTP JSON-RPC，`127.0.0.1:18081`）systemd 常驻；星核 `agentd` 以 mTLS 监听 7443，触点 `cabin1-vm` 经 gRPC 注册并完成事件→漏斗→任务→审批→命令→回执→对账闭环、三类演练与 MTTR 复测（MS-12 已核对结案；本机星核 pid 28528、Temporal pid 30312 运行中）。
- **MCP 工具层现状（代码核对）**：`touchpoint/mcp.go` 自实现约 150 行 HTTP JSON-RPC 2.0 客户端，只调用 `server/discover`、`tools/list`、`tools/call`（`touchpoint/mcp.go:78-133`）；未依赖官方/社区 Go MCP SDK（`go.mod` 无相关依赖）；请求未携带 2026-07-28 必需的 per-request `_meta`（`io.modelcontextprotocol/protocolVersion`、`io.modelcontextprotocol/clientCapabilities`）与 HTTP 头（`Mcp-Method`、`MCP-Protocol-Version`、`Mcp-Name`）（`touchpoint/mcp.go:78-115`）。`osops/mcpserver/server.go:135-189` 同样不校验这些头/`_meta`，仅在 `server/discover` 返回 `protocolVersion`。**即当前工具层是自控 server↔client 的最小互通子集，不是合规的 2026-07-28 实现**——这是接入现成第三方 MCP server（SD §3.2.11 策略 1）前的既有残余，不属 MS-13 代码改动（见 §5/§7）。
- **配置与模型能力（当前单上游形态）**：`touchpoint.Config` 为单数 `mcp_server_url`/`mcp_server_name`/`mcp_timeout_ms`（`touchpoint/config.go:22-24`，必填校验 `:305-307`）；事件源已是数组 `sources[]`（`:34`），工具契约是 map `tool_contracts`（`:36`）。生成清单时所有 MCP 工具统一写 `McpServer: t.cfg.MCPServerName`、`McpToolName: mt.Name`（`touchpoint/touchpoint.go:660-673`）；PEP 按 `cmd.ToolName` 查契约并直接调唯一 `t.mcp.CallTool(cmd.ToolName, args)`（`touchpoint/pep.go:321-324,427-432`）；`readyz` 只探测唯一 MCP 端点（`touchpoint/touchpoint.go:280-296`）；熔断器按工具名计数（`touchpoint/pep.go:427`、`touchpoint/mcp.go:243`）；skill 的 `bound_mcp_server` 为单数字符串、`bound_tools` 为数组（`touchpoint/skills.go:75-99`；`touchpoint/touchpoint.go` 清单索引/摘要透传）。协议字段已按工具携带 `mcp_server`/`mcp_tool_name`（`proto/touchpoint/v1/touchpoint.proto:96-97`），skill 摘要携带 `bound_mcp_server`/`bound_tools`（`:111-112,232-233`），`core/registry.QualifiedToolID` 已按 `<touchpoint_id>/<mcp_server>/<tool_name>` 派生展示（`core/registry/registry.go:116-121`）——这些是 R-12 可复用的既有形态。

### 1.2 MCP 规范与生态事实（2026-12-28 检索）

- **当前稳定版**：`2026-07-28`（2026-07-28 发布，2026-05-29 发布 RC；截至 2026-11-26 无更新修订/候选版；SEP-3398 定三月/九月节奏，下一版目标 2027-03-30/2027-09-28）。核心变化：无状态协议核心（移除协议级会话、`Mcp-Session-Id`、`initialize`/`notifications/initialized`、`ping`、`logging/setLevel`、`notifications/roots/list_changed`）；服务器必须实现 `server/discover`（客户端可选先调用）；MRTR（`InputRequiredResult`/`resultType`）取代服务器主动请求；**Tasks 迁为官方扩展**；**移除 SSE 流续传与消息重投（`Last-Event-ID` 与 SSE event ID），断流即丢在途请求，客户端必须用新请求 ID 重发**（SEP-2575）；`subscriptions/listen` 长连接 POST 响应流取代 GET 流与 `resources/subscribe`，仅推送客户端 opt-in 的通知类型；扩展框架（扩展默认关闭、显式 opt-in、`_meta` 逐请求声明）。
- **Tasks**：官方扩展 `io.modelcontextprotocol/tasks`（SEP-2663），不再在核心；`tools/call` 可返回 `CreateTaskResult`（`resultType:"task"`），客户端轮询 `tasks/get`（取代阻塞式 `tasks/result`），`tasks/update` 提交输入（`input_required` 状态与 `inputRequests`/`inputResponses`），`tasks/cancel` 协作取消，状态 `working/input_required/completed/failed/cancelled`；`notifications/tasks` 经 `subscriptions/listen` 为可选能力（规范以轮询为默认，部分实现不发送）。
- **Skills**：官方扩展 `io.modelcontextprotocol/skills`（SEP-2640 Final），复用 Resources 原语，新增 `skills/list`、`skills/get`，文件经 `resources/read` 读取；**不是核心**。扩展规范生命周期在 2026-11-03 工作组记录中为 **Beta**（允许破坏性变更），且「skill version 应是什么」仍为未决问题；Agent Skills 规范本身没有 version 字段。完整性为文件清单的**同源未签名 SHA-256 摘要与大小**，规范明确摘要只证明与清单一致、不能作为安全边界（中间网关可同时改写清单与文件；`resources:"dynamic"` 不可按摘要校验）。产品侧 Claude/Claude Code 2026-12-18 将 Skills over MCP 推到 GA，但 Go SDK 等实现支持不齐（2026-11-03 时官方 Go SDK 支持仍为 open PR；mcp-go 于 2026-12-16 v1.10.0 才加客户端支持）。
- **Go SDK**：官方 `github.com/modelcontextprotocol/go-sdk` v1.8.0（2026-09-04 发布，v1.7.0 起支持 2026-07-28；检索日已见 v1.9.1 2026-12-07）稳定；`github.com/mark3labs/mcp-go` v1.0.0（2026-09）起支持 2026-07-28，2026-12-16 v1.10.0 稳定。两者均为成熟 Go 生产级候选（外部事实，未在本机安装/实测）。
- **MCP Events 扩展**：检索到官方/社区提及以 webhook 唤醒 agent 的 Events 扩展，属扩展而非核心；本次未据此认定满足「核心可靠续传/确认」条件。

### 1.3 判定规则

- 六项条件按 DEC-03 / SD §3.2.10 原文逐条判定：**满足**＝原文全部要素有可核对证据；**部分**＝有相邻能力但不满足原文关键限定；**不满足**＝缺失或证据相反。DEC-03 要求「全部满足才整体切换」，故任一项不满足即不触发。
- 外部规范证据以官方规范/变更日志/发布说明为准；二手评述只作交叉印证。我方证据以代码/配置/文档行号与运行态为准；不把「外部已有」当作「我方已具备」。

## 2. DEC-03 六项条件逐条核验

| # | DEC-03 条件原文（SD §3.2.10/DEC-03） | 现状与证据（2026-12-28） | 判定 | 差多少 / 要补什么 |
| --- | --- | --- | --- | --- |
| ① | MCP 核心（非 Beta）提供服务器主动事件/订阅流 + 可靠续传/确认原语 | `2026-07-28` 核心已有 `subscriptions/listen` 长连接 POST 响应流（客户端按通知类型 opt-in；替代 GET 流与 `resources/subscribe`）——订阅流具备。但同版明确**移除 SSE 流续传与消息重投**（`Last-Event-ID`/SSE event ID，SEP-2575）：「断流即丢在途请求，客户端必须用新请求 ID 重发」；未见核心级游标/确认/重放原语。Events 扩展非核心。对照我方：事件不丢不重依赖 `EventAck`/每源 `cursor`/`acked_cursor`/重放事件日志（tp.v1 §3.2.5/§3.2.6），核心 MCP 承载不了 | **不满足**（订阅流有；可靠续传/确认无） | 差核心级可靠续传/确认/重放语义（断流后无损续传、逐事件 ack、重放窗口），或我方通过扩展自建但那就不是「核心原语」；需等 MCP 后续修订或由用户改 DEC-03 口径 |
| ② | Tasks 并入核心并含 `input_required`、取消、状态通知 | `2026-07-28` 把 Tasks **迁出核心**为官方扩展 `io.modelcontextprotocol/tasks`（SEP-2663），扩展默认关闭、逐请求 `_meta` 显式声明、未声明客户端被拒（`-32021`）。扩展本身有 `input_required`（`tasks/get` 状态 + `tasks/update` 输入）、`tasks/cancel` 协作取消、状态 `working/input_required/completed/failed/cancelled`；`notifications/tasks` 经 `subscriptions/listen` 为**可选**（轮询默认，部分实现不发） | **不满足**（扩展具备大部分语义；核心化未发生；状态通知可选非保证） | 差「并入核心」；需核心吸收 Tasks，或用户明确同意把「官方扩展」视同核心（属改 DEC-03，须用户拍板，本报告不改） |
| ③ | Skills/渐进披露稳定且支持版本化拉取与完整性校验 | Skills 为官方扩展 `io.modelcontextprotocol/skills`（SEP-2640 Final），**非核心**；扩展规范 2026-11 工作组记录仍为 **Beta**（允许破坏性变更），「skill version 含义」未决、Agent Skills 无 version 字段；完整性仅为文件清单的**同源未签名 SHA-256 + 大小**，规范明确不作安全边界，`resources:"dynamic"` 不可按摘要校验；历史版本不可变拉取无标准机制；Go SDK 支持滞后（2026-11-03 仍 open PR）。对照我方：skill 包有签名清单、摘要、不可变历史版本、审批恢复按原版本+摘要拉取（D32–D39/CTR-S-10/CTR-S-03），MCP 扩展承载不了「版本化 + 可信完整性」 | **不满足**（扩展非核心且 Beta；版本语义未定；完整性未签名非信任边界；无历史版本拉取） | 差稳定（非 Beta/核心）+ 标准版本语义与不可变历史拉取 + 可绑定信任根的签名完整性；当前扩展提供「文件摘要检测变更」，不满足我方签名与历史版本要求 |
| ④ | 至少两个稳定 Go 生产级 MCP 客户端/服务端 SDK 通过我方 conformance 用例 | 外部前提已具备：官方 go-sdk v1.8.0/v1.9.1 与 mark3labs/mcp-go v1.0.0+（v1.10.0）稳定且支持 2026-07-28。但「通过我方 conformance 用例」为 0：仓库无 MCP conformance 套件/用例（只有 gRPC tp.v1 测试与 eval）；`go.mod` 未依赖任一 SDK；`touchpoint/mcp.go` 自实现客户端子集未发 2026-07-28 必需 `_meta`/HTTP 头，`osops` server 也不校验；两款 SDK 均未接入或跑过任何我方用例 | **不满足**（外部两款 SDK 存在；我方 conformance 未建未跑） | 差我方 conformance 套件（覆盖 tp.v1 语义映射/三 profile）与两款 SDK 客户端/服务端的实跑通过证据；另当前自实现工具层客户端/服务端不合规 2026-07-28，需补 `_meta`/头（本里程碑不改代码） |
| ⑤ | 三块自定 profile（投递保证、签名回执与对账、指挥权/急停）的 MCP 承载（DEC-04）通过评审与 conformance | DEC-04 规定以 vendor-prefixed MCP 扩展（`io.agentos/*`，经 `_meta` 能力协商与扩展方法）承载，仅内部互操作。仓库内无 `io.agentos/*` 扩展规范/方法/命名空间/实现，无评审记录，无 conformance；三块 profile 目前只在 gRPC tp.v1 实现（信用/EventAck/游标/重放；ed25519 回执签名/幂等/对账/补偿；请求人令牌/审批/急停/接管/PEP），DEV-37 明确未实现 | **不满足**（0 规范、0 实现、0 评审、0 conformance） | 差三块 profile 的 MCP 扩展规范、tp.v1 到 MCP 方法/通知的等价映射、双侧实现、conformance 套件与评审；工作量为切换主体（roadmap 5–10 人日基线偏乐观，未含 conformance 套件与扩展评审） |
| ⑥ | 在试点舱段影子对比不劣于 gRPC 绑定 | 无 MCP 绑定实现，无影子路径/开关/指标；cabin1-vm 只跑 gRPC 绑定（MTTR 复测 9.952s/10.166s、三类演练、审计 valid 均来自 gRPC）；无与 MCP 绑定的时延、MTTR、事件不丢不重、回执对账、审批/急停一致性、资源占用对比数据；DEC-03 禁并行双跑，影子对比还需限时评估模式例外，当前无 | **不满足**（未做，依赖 ⑤ 先完成） | 差影子对比方案（限时、只读/旁路、不改生产语义）+ 指标基线 + 试点数据 + 「不劣于」判定；没有 ⑤ 就没有可比的 MCP 绑定 |

**总览**：6 项中 0 项完全满足；① 订阅流有但可靠续传/确认被规范移除；② Tasks 语义在扩展中基本具备但已迁出核心；③ Skills 产品侧 GA 但扩展规范/版本/签名完整性不足；④ 外部两款 Go SDK 具备但 conformance 缺位；⑤⑥ 未开始。按 DEC-03「六项全满足才整体切换」→ **不触发切换**；按 DEC-20 → 保持周期性差距评估，不自动切换。

**复核触发（不排期）**：下一次 MCP 规范发布（SEP-3398 目标 2027-03-30）或 ①–⑤ 任一补足可核对证据后重评；临时出现新修订/RC 也可提前复核一次。

## 3. 方案对比（不切换 / 部分引入 / 全切换）

### 3.1 MCP 目标绑定与现行「skill+MCP 在触点侧」架构的关系

先澄清同名不同层：

- **现行「skill+MCP 在触点侧」**是**工具层**：触点作为 MCP client 调系统 MCP server（`osops` 等），skill 与这些工具强绑定、在触点侧动态加载、星核只按需拉取不留存（D31–D39）。
- **D40「MCP 目标绑定」**是**南向传输绑定**：触点 = MCP server、星核 = MCP client，用 MCP 承载同一套 tp.v1 语义（事件/订阅/心跳/重放、命令/长任务/回执/取消/`input_required`、Skills 三级披露、审批；三块 profile 走 `io.agentos/*` 扩展，DEC-04），整体替换 gRPC 双向流（DEC-03：不并行、不分阶段双跑）。
- **关系结论**：作为传输绑定，它**替代**的是 gRPC 绑定，**不替代**触点内 MCP 工具层；与现行工具层可**并存**（同一套触点内 skill+MCP 不变），但**不是互补**——它不给星核增加任何直接调外部 MCP 上游的能力。若把「引入」理解为**星核直接连系统/外部 MCP 上游当工具**，那不是 D40 的目标绑定，而是与现行架构**冲突**（见 §3.3 的 D27 论证），必须否决。真正与现行架构互补的「MCP 用法」只有一种：继续在触点工具层扩大现成 MCP server 接入（SD §3.2.11 策略 1），这不需要改南向绑定。

### 3.2 三案对比

| 维度 | A 不切换（维持现行，推荐） | B 部分引入 | C 全切换（仅条件满足时） |
| --- | --- | --- | --- |
| 具体形态 | gRPC 双向流唯一南向绑定；触点侧 skill+MCP 工具层不变；MCP 仅作工具层接口 | B1 星核直连外部/系统 MCP 上游当工具；B2 部分触点/部分消息走 MCP 绑定（双跑）；B3 仅工具层用 MCP（＝现状，不是绑定引入） | 触点＝MCP server、星核＝MCP client；tp.v1 语义经 MCP 方法 + `io.agentos/*` 扩展承载；系统工具仍在触点工具层 |
| 对 DEC-03/DEC-20 | ✅ 符合（只评估、不自动切换；六项未全满足不切换） | ❌ B1 非 D40 目标绑定且违反 D27/D31/D32/D39/DEC-04；B2 违反 DEC-03「不并行、不分阶段双跑」与 roadmap「不并行运行两种绑定」；B3 是现状 | ✅ 仅当六项全满足 + 用户批准才启动（DEC-03 明文）；当前不满足 |
| 与 D27 大脑就是大脑 | ✅ 保持：星核只推理、不持系统工具/操作知识/凭证 | ❌ B1：星核持有工具清单/schema 并参与选择与调用（即使凭证由代理注入），违反 D27；B2 不直接违反 D27 但违反 DEC-03 | ⚠️ 有条件保持：星核只能作**触点的** MCP client，tp.v1 语义走协议扩展；若映射成系统工具 `tools/list`+`tools/call` 直给星核，则违反 D27/D31，必须否决该映射 |
| 与 D31–D39（工具 MCP 化/ skill 触点侧/三级披露/历史版本/星核不留存） | ✅ 全部保持（cabin1 已实测） | ❌ B1 把工具层上移星核；B2 破坏单一绑定语义与验证面 | ⚠️ 需在 MCP 扩展上等价重建三级披露/签名/历史版本/不留存；当前 Skills 扩展（条件 ③）不够 |
| 与 DEC-04（内部 `io.agentos/*` 扩展；外部 MCP 只经触点工具层） | ✅ 保持 | ❌ B1 让星核直连外部 MCP，直接违反 DEC-04；B2 无扩展承载方案 | ✅ 按 DEC-04 实施（条件 ⑤：规范+评审+conformance 必须过） |
| 与 D24/D25/D26/§3.2.10 | ✅ 保持 gRPC 唯一南向；北向兼容不受影响 | ❌ B2 破坏「同一套语义两种绑定，不并行」；B1 与绑定无关但违 D27 | ✅ 仅在整体切换时替换绑定，tp.v1 语义不变（§3.2.10 第 4 条）；北向不变 |
| 当前可行性/成本 | 0 实现；持续低频复核（每次规范发布一次差距评估） | 不可行/不可接受（B1 违反不变量；B2 违反 DEC-03） | 当前不可行；需 ①–⑤ 补足 + 影子对比 + 回退演练 + 用户批准，粗估 10–18 人日（roadmap 5–10 人日为切换映射基线，未含 conformance 套件与三 profile 规范） |
| 风险 | 维护自研 gRPC 协议（已有完整测试/演练/审计）；不与第三方 MCP 客户端互通（非目标，内部系统） | 架构失守或双协议分叉、治理/审计/急停/回执语义双份实现易漂移 | 规范仍在演进（2026-07-28 为破坏性大版本；Tasks/Skills 均扩展且变动中）；迁移与回退风险集中 |
| 结论 | **推荐** | **否决**（B3 属现状，无需另案） | 保留为条件触发目标，当前不启动 |

### 3.3 为什么「星核直连外部 MCP 上游」不成立（D27 论证）

- D27 原文（SD §1.2/§2.9）：星核只做推理，其余只能是护栏、调度和支撑它们的数据管道；**不持有任何系统的操作知识、工具、操作流程与凭证**。D31：系统工具全部 MCP 化、由触点提供；D32–D39：skill 在触点侧、与 MCP 强绑定、动态加载、星核不留存；DEC-04：外部 MCP server 只经触点工具层接入。
- 若星核作为 MCP client 直连系统/外部 MCP 上游：星核必然持有 `tools/list` 返回的工具清单/描述/inputSchema（工具与操作知识）、参与工具选择并发出 `tools/call`（工具执行入口）。即使把凭证交给独立代理注入，**「持有工具与操作知识」本身已违反 D27**，「工具由触点提供」被绕过（D31），「skill 与 MCP 强绑定在触点侧」被架空（D32–D39），且直接违反 DEC-04「外部 MCP server 只经触点工具层接入」。因此无法论证不违反 D27——**不做**。
- 唯一的「星核 = MCP client」合法形态是 D40 的**目标绑定**：对端是**触点**（不是系统 MCP 上游），承载的是 tp.v1 语义（事件/命令/回执/审批/急停/skill 元数据），系统工具/凭证/操作流程仍全部留在触点；且它必须等 DEC-03 六项全满足、用户批准后整体替换 gRPC，不并行。此形态下星核不直连任何系统 MCP server，故与 D27 相容；但当前六项不满足，不启动。

## 4. 架构不变量逐条对照

| 不变量 | A 不切换 | B1 星核直连外部 MCP 上游 | B2 双跑/部分绑定 | C 全切换（D40，按扩展承载 tp.v1 语义） |
| --- | --- | --- | --- | --- |
| D27 大脑就是大脑（不持系统操作知识/工具/流程/凭证） | ✅ | ❌ 星核持工具清单/schema 并调用 | ✅ 不必然违反 D27，但违反 DEC-03 | ⚠️ 有条件：星核仅连触点 MCP server；系统工具不得以 MCP `tools/*` 暴露给星核；须扩展承载语义并通过 conformance 证明 |
| D31 系统工具全部 MCP 化、由触点提供 | ✅（osops MCP server 在触点） | ❌ 星核直连系统工具 | ✅ | ✅ 触点仍是唯一系统工具出口（触点内 MCP client） |
| D32–D39 skill 在触点、与 MCP 强绑定、动态加载、三级披露、历史版本、星核不留存 | ✅ | ❌ skill 依赖被破坏 | ✅ | ⚠️ 需在 MCP 扩展等价实现版本化/签名/历史版本/不留存；当前 Skills 扩展不满足（条件 ③） |
| D40 MCP 目标绑定 | ✅ 保留为目标形态，不启用 | ❌ 不是 D40 形态 | ❌ 部分绑定违背整体切换 | ⚠️ 仅在六项全满足且用户批准后 |
| DEC-04 内部 `io.agentos/*` 扩展承载三 profile；外部 MCP 只经触点工具层 | ✅ | ❌ | ❌ | ⚠️ 需先完成扩展规范/评审/conformance（条件 ⑤） |
| D24 南向 gRPC 双向流唯一（当前） | ✅ | 不适用（绕过南向） | ❌ 并行第二传输 | 仅在整体切换时替换（DEC-03 允许的唯一路径） |
| D28/D30 状态外置、进程可重启、治理是关口、模型绕不过 | ✅ | ✅ 治理不变但工具入口失守 | ⚠️ 双路径易漏治理/审计 | ⚠️ 必须逐项等价：审批、PEP、急停、接管、回执签名、审计链；以 conformance + 影子对比验证 |
| D25/D26 北向原生协议优先/客户端兼容 | ✅ | 无关 | 无关 | ✅ 北向不变；tp.v1 语义不变（§3.2.10 第 4 条） |
| 安全与身份（mTLS/工作负载身份/签名回执/吊销/审计） | ✅ 既有实测 | ❌ 新增北向式工具直连面，身份/凭证边界重构 | ❌ 双绑定安全面 | ⚠️ 需在 MCP 绑定上承载等价身份/签名/吊销/审计，未证明 |
| 结论 | **符合全部** | **不予考虑** | **不予考虑** | **条件未满足，不启动** |

## 5. R-12 星锚多 MCP 上游评估（SD §3.2.11 接入成本模型）

### 5.1 现状与问题

- 现状是**单上游**：`mcp_server_url` 单数、启动必须有值（`touchpoint/config.go:22-24,305-307`）；`MCPClient` 单 URL（`touchpoint/mcp.go:19-30`）；清单把所有工具标成同一个 `mcp_server_name`（`touchpoint/touchpoint.go:669`）；PEP 只按工具名路由到唯一 client（`touchpoint/pep.go:321-324,432`）；`readyz` 探唯一 MCP 端点（`touchpoint/touchpoint.go:291`）；skill `bound_mcp_server` 单值（`touchpoint/skills.go:87`）。
- 对比：**事件源已经支持多源**（`sources[]`、`sources` 数组轮询/游标/订阅），工具契约已是按工具名索引的 map，协议 `ToolContract.mcp_server/mcp_tool_name`、`SkillIndex.bound_mcp_server/bound_tools` 已存在，`qualified_id` 派生已按 `<touchpoint_id>/<mcp_server>/<tool_name>` 支持多服务器命名——**协议面与展示面已为多服务器留位，缺口在触点配置、清单聚合、执行路由、健康/熔断与 skill 绑定校验**。
- 场景：① 同类系统多实例（如两个 DB 实例/两类服务）需在一个触点内以工具名前缀区分；② 一个触点服务多个系统（同机多个小系统，共用一个 MCP server 聚合不方便时）；③ 一系统一触点会复制注册/mTLS/审计/审批/急停边界，运维面变大。

### 5.2 绑定模型（三案）

| 模型 | 形态 | 绑定方式 | 治理边界 | 成本/风险 |
| --- | --- | --- | --- | --- |
| M0 维持单上游 + 聚合 MCP server（推荐） | 触点仍单 `mcp_server_url`，指向一个聚合 MCP server（mcp-proxy 类）或单个系统 MCP server；工具名由聚合器/契约带系统前缀区分；聚合器内部连多个系统 MCP server | 零触点代码；配置 + 聚合器部署；工具路由在聚合器内 | 一个触点 = 一个 `touchpoint_id/owner_dept/scope`/mTLS 身份/审计/急停范围；多系统共享该边界 | 省触点实例与治理面（SD §3.2.11 策略 3）；代价：多一个聚合进程（单点、自身需健康/超时/鉴权/升级），按上游的隔离与健康只能靠聚合器，聚合器不透明则排障困难；工具名/前缀约束靠约定与契约 |
| M1 原生多上游 R-12（暂不实现） | 触点配置新增 `mcp_upstreams[]`（每条 `name,url,timeout_ms?`），保留旧单数 `mcp_server_url`/`mcp_server_name`/`mcp_timeout_ms` 兼容；触点直连 N 个上游 | 见 §5.3 最小模型：工具契约带 `mcp_server=上游名`、`mcp_tool_name=上游原始名`；PEP 按契约路由；skill `bound_mcp_server` 单上游强绑定 | 仍是一个触点一个治理边界；跨部门/跨 scope/强隔离 S3 仍必须独立触点（不能借多上游合并治理） | 触点内代码改动（配置/清单/PEP/健康/熔断/可观测/测试）；无协议字段改动（既有字段已够）；省去 N 个触点实例/证书/注册/审批配置，但失去按系统独立的生命周期、故障域与升级节奏（单个触点进程/身份覆盖全部上游） |
| M2 每系统一个星锚 | 每个系统独立触点 | 各自单上游 | 天然按系统隔离 | 与 SD §3.2.11「核心判断：不是每个系统一个星锚」相反；注册/mTLS/审计/审批/急停/部署成本线性增长，企业推广做不到「小时级接入」 |

**多实例/多系统建模要点**：
- 同类系统多实例：若工具集相同、只是实例不同，优先由一个 MCP server（或聚合器）按参数/实例名路由，避免 N 份同名工具；只有当每实例暴露不同工具契约、且需要各自超时/健康/熔断/生命周期时，才用原生多上游（每实例一个上游名 + 工具名前缀）。
- 一触点多系统：必须同一 `owner_dept`/`scope`/敏感度治理边界；skill 仍**一个 skill 绑定一个上游**（`bound_mcp_server` 单值，`bound_tools` 必须都是该上游工具）；跨系统流程继续走 DEC-02 流程包/临时编排，不在多上游里造跨上游 skill。
- 路由与安全：不自动切换备选上游（与 R-07「不自动切换备选工具/写不自动重试」一致），避免写操作重复副作用；回执/审批/幂等键语义保持不变（`tool_name` 仍为全局唯一契约名，避免改审计/回执/审批绑定格式）。

### 5.3 若未来触发 R-12：最小增量模型（只增不改，不排期）

1. **配置兼容**：保留 `mcp_server_url/mcp_server_name/mcp_timeout_ms` 旧形态（旧配置文件零改动可用，视为单元素默认上游）；新增可选 `mcp_upstreams[]`（`name` 非空且唯一、`url` 非空、可选 `timeout_ms` 缺省沿用 `mcp_timeout_ms`）；两形态并存时约定优先级或互斥校验（建议互斥、报错清晰），错误码沿用配置校验失败语义（ERR-CFG-10/ERR-TP-01 类），不新增协议字段。
2. **清单聚合**：启动时对每个上游 `server/discover` + `tools/list`；任一上游失败则启动/重签失败（fail-closed，不发布半份清单）；合并工具时全局工具名冲突直接拒绝（与现有「script tool 冲突」同口径）；`ToolContract.McpServer=上游名`、`McpToolName=上游原始工具名`（线协议不变）。
3. **执行路由**：PEP 授权按契约照旧；执行改为按 `tool.McpServer` 找上游 client、用 `tool.McpToolName` 调用；幂等/审批/回执/对账/补偿路径不改（`tool_name` 仍为契约名）。
4. **skill 绑定校验**：加载/发布时校验 `bound_mcp_server` 必须命中某个上游名，且 `bound_tools` 全部属于该上游工具；不匹配拒绝；不支持跨上游 skill。
5. **健康/可观测/熔断**：`readyz` 逐上游 `server/discover`（全部就绪才 ready，或至少逐上游状态经配置暴露且默认严格）；每上游独立超时 client；熔断键保持 `(upstream, tool)`/工具名（工具名全局唯一）；指标/日志加 `mcp_server` 标签；不自动切换上游。
6. **治理边界**：一个触点仍一个 `owner_dept/scope`；配置校验/运维文档明确跨部门、跨 scope、S3 强隔离不得用多上游合并，必须独立触点。

**验收口径（未来实现时）**：旧单上游配置与行为零回归（既有测试全过）；双上游夹具下工具清单、PEP 路由到正确上游与原始工具名、回执/幂等/审批/审计语义不变；工具名冲突 fail-closed；skill 绑定跨上游或绑定不存在上游被拒；任一上游不可达时 `readyz` 不 ready 且不影响其他上游错误隔离；熔断/超时按上游隔离；新增/改动代码零注释、`commentlint` 与 `go run ./scripts/check` PASS；SD/roadmap/HTML 同步。粗估 2–4 人日（含测试与文档；不含接入第三方 2026-07-28 MCP server 的合规修复）。

### 5.4 R-12 成本影响（按 SD §3.2.11 四层）

| 层 | 维持单上游 + 聚合（推荐） | 原生多上游 R-12（若触发） | 每系统一个星锚 |
| --- | --- | --- | --- |
| ① 星锚本体 | 零代码；模板配置；每增加系统若走聚合器只需配置/部署聚合器 | 小改触点本体（配置/清单/PEP/健康/熔断/测试，粗估 2–4 人日）；同一二进制、同一版本线；省去 N 个触点的证书/注册/审计/审批/急停配置 | N 倍触点实例、证书、部署/升级/审计/审批配置；与「不是每系统一个星锚」矛盾 |
| ② MCP 适配 | 每个系统照旧一个 MCP server；聚合器为新增薄组件（现成 mcp-proxy 或薄代理） | 每个系统照旧一个 MCP server；无聚合器 | 同左 |
| ③ skill 包 | 不变（小时级/包；绑定到聚合器工具名） | 不变，但需校验单上游绑定；跨系统 skill 不支持 | 不变（每系统各自触点） |
| ④ 事件源 | 已是 `sources[]` 多源，无额外成本 | 无变化（已支持多源） | 分散到各触点 |
| 运维/治理面 | 一个触点治理面；聚合器为额外进程/单点需监控；按上游精细健康/超时受限 | 一个触点治理面；无额外进程；按上游健康/超时/熔断可精细；故障域合并到一个触点进程/身份 | 治理面线性膨胀；故障域隔离最好 |

**R-12 结论**：当前 cabin1 只有一个系统（OS 运维）一个上游（osops），无任何多上游真实需求；聚合模式足够且零代码，故**暂不实现 R-12、不排期**。保留触发条件：**同一治理边界（同 `touchpoint_id/owner_dept/scope`）内单触点确需直连 ≥2 个 MCP 上游（同系统多实例或一触点多系统），且聚合模式无法满足按上游健康/超时/熔断隔离、独立生命周期/升级，或第三方可用的 MCP server 无法经聚合器接入，且有具体舱段需求与 owner 认可**——满足时再按 §5.3 只增不改实现。

## 6. 建议、理由与条件性最小路径

### 6.1 建议与理由

1. **维持现行，不切换**：DEC-03 六项 0/6 满足，DEC-03 明文要求六项全满足才整体切换、不并行不分阶段；DEC-20 只评估不自动切换。首舱段已在现行绑定上完成端到端闭环、三类演练与 MTTR 复测，切换无实证收益、只有迁移/双语义/安全面风险。继续把 MCP 用在它当前合适的位置——触点工具层（D31/D40；SD §3.2.11 策略 1 现成 MCP 优先），不使其成为南向绑定。
2. **部分引入亦不做**：星核直连外部 MCP 上游违反 D27/D31/D32/D39/DEC-04（§3.3）；双跑/部分绑定违反 DEC-03；B3 只是现状。没有可接受的部分引入形态。
3. **R-12 暂不实现**：无多上游需求，聚合模式足够；保留为兼容增量候选，触发条件与最小模型见 §5。
4. **下一步（不排期）**：下一次 MCP 规范发布（目标 2027-03-30）或条件证据变化时按 DEC-20 复核；若未来要把第三方 2026-07-28 MCP server 接入触点工具层，先修工具层客户端最小子集的合规缺口（`_meta`/必需 HTTP 头/`server/discover` 版本校验等），这是独立于 MS-13 的最小增量。

### 6.2 若未来触发 R-12 的最小增量范围与验收口径

见 §5.3（配置兼容、清单聚合、执行路由、skill 校验、健康/熔断/可观测、治理边界、验收口径）。**本轮不实现代码。**

### 6.3 若未来六项全满足并获用户批准：全切换最小路径（保留作触发时计划，不排期）

1. **扩展规范与评审**：按 DEC-04 定义 `io.agentos/*` 三块 extension（投递保证/ EventAck+游标+重放；签名回执与对账；指挥权/急停/接管），明确仅内部互操作、系统工具不经 `tools/*` 暴露给星核。
2. **映射实现**：Events（`subscriptions/listen` + 我方扩展补齐可靠续传/确认）、Tasks（`io.modelcontextprotocol/tasks` 或扩展补齐核心化缺口）、Skills/progressive disclosure（版本化+签名完整性）、审批/`input_required`/取消；保持 tp.v1 语义与 Task/Manifest/审计格式不变（roadmap MS-13 不做项）。
3. **Conformance 套件**：双绑定跑通；至少两款稳定 Go SDK 的客户端/服务端经我方 conformance（条件 ④）；三 profile 语义等价（事件不丢不重、回执签名对账、审批/急停行为一致）。
4. **影子对比与回退**：试点舱段限时影子对比不劣于 gRPC（条件 ⑥），回退演练成功；用户批准后整体切换、不并行。
5. **门禁**：新增/改动代码零注释、`commentlint`、`go run ./scripts/check` PASS；DS CHG 流程与文档同步。

### 6.4 明确不做（本轮与可预见期）

- 不实现 MCP 目标绑定、不写 `io.agentos/*` 扩展代码、不建 MCP conformance 套件、不改 `touchpoint/mcp.go` / `osops` server（本里程碑不改产品代码；工具层合规缺口只登记）。
- 不实现 R-12、不改触点配置 schema/协议字段、不新增 `mcp_upstreams[]`。
- 不并行运行 gRPC 与 MCP 两种绑定；不把系统 MCP 工具暴露给星核；不执行 git；不改 VM；不改 `architecture-v3.md`/`architecture-v7.md` 原文件。

## 7. 落档、证据与验证

| 项 | 内容 |
| --- | --- |
| 评估报告 | `docs/design/ms13-mcp-binding-eval.md`（本文件）+ `docs/design/ms13-mcp-binding-eval.html`（由 design-gen 重建，文本一致） |
| SD 落档 | §3.2.10 新增第 7 条（评估结论与复核触发）；§3.2.11 更新 R-12 结论/触发条件/工具层最小子集口径；§9.1 DEV-37 更新；§10 DEC-129；§0 决定记录范围同步到 DEC-129 |
| roadmap 落档 | 进度补充（MS-13 差距评估完成，维持现行）；§1.4 R-12 状态更新；§3 MS-13 增状态与结论；§6 完成记录表 MS-13 行更新（条件触发/未启动，评估完成） |
| 证据目录 | `var/ms13-evidence/`：规范与代码事实摘录、check 日志、LF/无 BOM 校验、文档/构建校验记录 |
| 门禁 | `go run ./scripts/check` → 末尾 `[check] PASS`（本里程碑不改产品代码；见 `var/ms13-evidence/check.log`） |
| 约束核对 | 未执行 git；VM 零变更（未 SSH/未改 VM）；密钥零泄漏（不含任何密钥/令牌值）；星核与触点保持运行（星核 pid 28528、Temporal pid 30312；触点 cabin1-vm 未重启/未变更） |
| 复核 | DEC-129 标注「按 2026-12-26 授权自行决定、待用户复核」；DEC-03/04/20 原文不变；MS-13 保持条件触发/未启动 |

## 8. 证据来源

**外部规范/生态（2026-12-28 检索）**

- MCP 2026-07-28 发布公告：<https://blog.modelcontextprotocol.io/posts/2026-07-28/>（无状态核心、MRTR、扩展框架、Tasks 迁为扩展、Tier 1 SDK 支持）。
- MCP 2026-07-28 Key Changes：<https://modelcontextprotocol.io/specification/2026-07-28/changelog>（移除 SSE 续传/重投 `Last-Event-ID`、`subscriptions/listen` 取代 GET 流与 `resources/subscribe`、Tasks 迁为 `io.modelcontextprotocol/tasks`、`server/discover`、MRTR）。
- 版本状态（最新稳定 2026-07-28；截至 2026-11-26 无更新修订/RC；下一版目标 2027-03-30）：<https://microsoft.github.io/mcp-azure-security-guide/whats-new>。
- Tasks 扩展（`io.modelcontextprotocol/tasks`：`tasks/get`、`tasks/update`、`tasks/cancel`、`input_required`、状态通知经 `subscriptions/listen` 可选、轮询默认）：MCP Extensions Overview <https://modelcontextprotocol.io/extensions/overview> 及公开检索到的 Tasks 规范摘录（2026-12-28）。
- Skills 扩展（`io.modelcontextprotocol/skills`，SEP-2640 Final，Beta 状态、版本语义未决、未签名 SHA-256 清单非安全边界、Claude 2026-12-18 GA、Go SDK 支持滞后）：MCP Extensions Overview 及公开检索到的 SEP-2640/工作组记录/发布说明（2026-12-28）。
- Go SDK：官方 `modelcontextprotocol/go-sdk` v1.8.0（2026-09-04，v1.7.0 起支持 2026-07-28）/v1.9.1（2026-12-07）；社区 `mark3labs/mcp-go` v1.0.0（2026-09 支持 2026-07-28）/v1.10.0（2026-12-16）；公开检索（GitHub releases/proxy 摘要，2026-12-28），未在本机安装实测。
- 说明：外部事实来自公开检索与官方页面；其中二手评述存在时间点差异（如 Skills 产品 GA 与扩展规范 Beta 标签并存），本报告按规范仓库状态与发布日期区分「产品可用」与「协议稳定」，不把二手评述当规范原文。

**项目内证据（代码/文档行号）**

- `docs/design/system-design.md:344-378`（§3.2.10/§3.2.11）、`:2035`（DEV-37）、`:2115-2116`（DEC-03/04）、`:2132`（DEC-20）、`:2242`（DEC-128 之前）、`:53`（DEC 范围）。
- `docs/design/roadmap.md:29`（MS-13 行）、`:101`（R-12）、`:576-587`（MS-13 条目）、`:651`（§6 表）；`docs/design/roadmap.md:55` 附近进度补充。
- `touchpoint/config.go:22-24,34-36,305-307`（单上游配置与多源/工具契约）；`touchpoint/mcp.go:19-30,78-133,243`（自实现最小子集/单 client/熔断）；`touchpoint/touchpoint.go:280-296,616-677`（readyz 单探测、清单统一 McpServer）；`touchpoint/pep.go:321-324,427-465`（按工具名查契约与调用唯一 client）；`touchpoint/skills.go:75-99,527-528,555-556`（skill 单绑定上游）；`core/registry/registry.go:116-121`（qualified_id 派生）。
- `proto/touchpoint/v1/touchpoint.proto:96-97,111-112,232-233`（ToolContract/Skill 既有 `mcp_server`/`bound_mcp_server` 字段）；`osops/mcpserver/server.go:135-189`（自控 MCP server 最小子集，无头/`_meta` 校验）；`go.mod`（无 MCP SDK 依赖）。
- 运行态：`var/cabin1/`（星核/Temporal 运行、mTLS 7443、触点 cabin1-vm 常驻；本机只读检查 pid 28528/30312）；`var/ms12-evidence/acceptance-report.md`（首舱段闭环、演练与 MTTR 证据）。
