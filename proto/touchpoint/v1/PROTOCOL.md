# Touchpoint Protocol v1（南向触点协议）说明文档

> 状态：v0.1 实现说明 · 对应设计基线 `docs/architecture-v7.md` §4.2（以 `docs/architecture-v3.md` 为骨架；P1 提议细节由本实现定稿）
> Proto 定义：`proto/touchpoint/v1/touchpoint.proto`（Go 代码生成位置：`var/gen/proto/touchpoint/v1/`，由 `go run ./scripts/generate` 使用固定版本工具链生成，不提交）
> 当前绑定：**统一 gRPC 双向流**（D24）。事件、命令、回执、心跳、能力清单、技能加载、审批、背压、确认、重放全部走同一条 `Channel` 流；不定义第二条南向传输，不使用外部 MQ（D24）。
> 术语注记（2026-12-27，R-02 同步）：按 `docs/architecture-v7.md` 概念层，**星锚** = 现行「系统触点」（`touchpoint/`、`touchpoint.v1`、`touchpoint_id`、`TouchpointCore.Channel`），是本文档协议的对端；**星门**（北向接入网关 + 客户端触点）与**星桥**（横向触点，概念保留、不启用）不在本文档协议内。概念名仅用于文档表述，**不改任何协议标识符、消息、字段、状态机或错误码**；机制与已核对行为不变。

## 1. 传输与服务

```proto
service TouchpointCore {
  rpc Channel(stream TouchpointMessage) returns (stream CoreMessage);
}
```

- 一个逻辑连接 = 一个 gRPC 双向流 = 一个连接对象（`connection_id`）。同一 `touchpoint_id` 重连时，星核用新连接替换旧连接并关闭旧流。
- 首帧必须是 `Hello`；星核以 `Welcome` 应答（`accepted=false` 即 fail-closed 拒绝）。
- 版本：`protocol_version = "tp.v1"`。`Hello.protocol_version` 不在服务端支持列表内 → `Welcome{accepted:false}` 拒绝；能力清单声明支持的版本。
- 每条消息外层 `protocol_version` 在 `Hello` 必填，后续沿用协商版本。
- v0.1 传输为 localhost 明文 gRPC + 签名握手 / 签名回执 / 签名令牌。mTLS（工作负载身份）见 §11「与基线的差距」。

## 2. 连接生命周期

```
disconnected → connecting → (Hello/Welcome) registering → (Register/RegisterAck) active
                                                   ↘ rejected（fail-closed，关闭流）
active → degraded（健康阈值触发：只读/限流）→ active（恢复阈值满足）
active/degraded → draining（停止下发新命令，等待在途回执）→ retired（注销清理：移除运行时注册并关流）
active/registering/degraded/draining → disconnected（心跳超时 / 断线 / 星核主动断开）→ 断线退避重连 → registering → active
```

| 阶段 | 触点动作 | 星核动作 |
| --- | --- | --- |
| 握手 | 发 `Hello`：`touchpoint_id`、`owner_dept`、`scope`、`protocol_version`、`public_key`、`timestamp_ms`、`auth_signature` | 校验协议版本白名单、时间戳偏差（±5 分钟）、`auth_signature`、`public_key` 是否匹配配置中固定（pin）的触点公钥与 owner/scope；不通过 → `Welcome{accepted:false, reject_reason}` |
| 握手应答 | 记录 `core_public_key`（用于验请求人令牌 / 审批凭证）、`connection_id`、`initial_credit`、`heartbeat_interval_ms`、`cold_start`、`acked_cursors`；按 `acked_cursors` 裁剪本地未确认队列 | `Welcome{accepted:true, acked_cursors, initial_credit, credit_window, core_public_key, cold_start, connection_state:"registering"}` |
| 注册 | 发 `Register{manifest}`（能力清单含工具契约、skill 索引、事件源，带拓扑签名） | 验 `manifest_version`（规范化清单摘要）与触点签名 → 契约校验（§4）→ 登记**运行时注册**（内存、易失）→ `RegisterAck{accepted, manifest_version, subscriptions, credit}` + 下发 `Subscribe` + `TriggerPolicyUpdate`（每个触发器）+ `BudgetUpdate`（默认预算） |
| active | 按订阅与 credit 上行 `Event`；定时 `Heartbeat`；处理下行命令 / 技能请求并回 `Receipt` / `SkillSummary` / `SkillDocument`；按本地策略预筛/限流；支持运行时发布新 skill 版本并推送 `CapabilityManifestChanged` | 接收事件并 L0 接入、Ack、发增量 `Backpressure`；按信用与订阅下发命令 / 技能请求；健康心跳决定 `degraded` / 恢复 |
| degraded | 心跳 `status` 仍为 active；星核下发限流后的增量信用（上限 `window/2` 至少 1），且拒绝写命令（只读/对账/取消/重放可继续） | 心跳 `lag_ms` / `queue_depth` / 错误率触发（`health.*` 阈值，审计 `touchpoint_degraded`）；恢复后审计 `touchpoint_recovered` |
| draining | 继续回在途命令的 `Receipt`；星核拒绝新命令并返回 `touchpoint_draining` | `drain` 或心跳 `status=draining` 触发；在途回执全部到达（或原本无在途）后转 `retired` |
| retired | 连接关闭，不再接受下行 | 移除运行时注册（`RuntimeRegistry.Remove`）、关流、审计 `touchpoint_retired`；新命令返回 `touchpoint_retired` |
| 断开 | 断线期间事件写本地持久队列；已接受到的命令继续执行至完成并写幂等表（不因连接断开取消）；重连后从 `Welcome.acked_cursors` 续传；重复由星核 `dedup_key` / `(source,cursor)` 丢弃 | 连接从 `byTP` 移除，运行时注册标 `connected=false`（能力不可用）；未闭环 Step 走对账（含启动扫描）；星核 `ExecuteStep` 对已成功步骤/终态任务不再下发命令 |

- 心跳：触点每 `heartbeat_interval_ms` 上行 `Heartbeat`；星核 `heartbeat.timeout_ms` 内未收到则判超时并关闭连接（审计 `heartbeat_timeout`、`heartbeat_timeouts++`、注册标断开，后续重连恢复）。星核也可下行 `Ping`。
- **健康阈值（`core.json` `health`）**：`degraded_lag_ms`（默认 5000）、`degraded_queue_depth`（默认 128）、`degraded_error_rate`（默认 0.25，累计非法事件/接收事件 ≥ 该比例且样本 ≥ `degraded_min_events` 默认 20）、`recover_lag_ms`（默认 2000）、`recover_queue_depth`（默认 64）；恢复需同时低于恢复阈值与错误率阈值。
- **冷启动窗口（§4.2.10、D33）**：星核进程启动时运行时注册为空；`cold_start.expected_touchpoints` 中声明的触点全部完成注册前，星核处于冷启动窗口：`Welcome.cold_start=true`，事件只进事件日志缓冲（`consumer_funnel` 闸门关闭），**不做决策、不下发命令**；等全部期望触点 active（或 `max_wait_ms` 超时）后窗口结束，缓冲事件被继续消费。注册前若收到 `Event` 帧，接入层仍做 L0 校验并持久化（即「进入缓冲」），但不触发漏斗 / 任务。

## 3. 消息集

### 3.1 上行（触点 → 星核，`TouchpointMessage`）

| 消息 | 关键字段 | 说明 |
| --- | --- | --- |
| `Hello` | `touchpoint_id, owner_dept, scope, protocol_version, supported_versions, public_key, timestamp_ms, auth_signature` | `auth_signature = ed25519_sign("agentos-touchpoint-hello\|<id>\|<protocol_version>\|<timestamp_ms>")` |
| `CapabilityManifestRegister` | `manifest` | 注册 / 重新注册能力清单 |
| `CapabilityManifestChanged` | `manifest_version, added, removed, changed, manifest` | 清单变更通知；触点运行时发布新 skill 版本/重签清单后主动发送；星核重新验签、校验、替换运行时注册并刷新订阅（新增源 `Subscribe` / 移除源 `Unsubscribe`） |
| `Event` | `event_id, touchpoint_id, source, schema_id, schema_version, cursor, dedup_key, priority, sensitivity, occurred_at_ms, payload(JSON bytes), trace_id, replay, entity_id, event_type` | 感知结果；进入 L0 → 事件日志 → 多消费者分发 → 漏斗；触点先按本地策略预筛/限流（§5.5） |
| `Heartbeat` | `connection_id, timestamp_ms, lag_ms, queue_depth, last_cursor_by_source, status, uptime_ms, credits_remaining` | 健康、lag（最早未确认事件年龄）与本地队列水位反馈；驱动心跳超时与 `degraded` 判定 |
| `Receipt` | 见 §3.3 | 命令 / 对账 / 重放 / 取消执行结果，带触点 ed25519 签名 |
| `Ack` | `acked_command_seq, acked_command_ids, timestamp_ms` | **确认收到下行命令**（与 `Receipt` 执行结果分离）；同为命令序号水位与步骤 `acked` 落库来源 |
| `SkillSummary` | `request_id, skill_id, version, summary, inputs, outputs, side_effects, bound_mcp_server, bound_tools, digest, touchpoint_signature, found, error, history_versions, system, permissions, sensitivity, category(可选 18), tags[](可选 19), triggers[](可选 20)` | 回答 `DescribeSkill`（L2），可指定历史版本；可选元数据回显见 §19 |
| `SkillDocument` | `request_id, skill_id, version, content, procedure_json, tools[], file_digests[], digest, touchpoint_signature, found, error, is_historical` | 回答 `FetchSkill`（L3），含逐文件摘要与工具 schema；历史版本可显式按版本号拉取 |
| `ApprovalRequest` | `approval_id, command_id, task_id, run_id, step_id, tool_name, request_summary, risk, args_digest, idempotency_key, expires_at_ms, requested_at_ms` | 触点 PEP 判定无审批凭证的写命令返回 `needs_approval` 时上行；星核创建审批记录并挂起任务；与星核前置预判审批（`approval.mode=precheck`）兼容并存 |
| `Error` | `code, message` | 触点侧错误帧（记录日志） |

`Event` 字段约定：
- `cursor`：每 `(touchpoint_id, source)` 严格递增（从 1 开始），触点在本地存储中持久化；同一源内按 cursor 顺序发送。
- `dedup_key`：`H(source, entity_id, version)`（缺失时星核用 `H(source|entity_id|event_id)` 补齐）。星核按 `(touchpoint_id,source,cursor)` 与去重窗口内的 `(touchpoint_id, dedup_key)` 去重（触点身份取自已认证连接上下文）。
- `priority`：`LOW=1 / NORMAL=2 / HIGH=3 / CRITICAL=4`，用于路由、漏斗条件与背压优先级。
- `sensitivity`：`S0..S3`。
- `payload`：规范化的 JSON（脱敏或引用）；星核不接收原始大数据，高吞吐源在触点侧聚合 / 过滤（见能力清单 `EventSource.local_processing`）。
- `replay=true`：游标重放标记，复用原 `cursor` 与 `dedup_key`，星核幂等消费且不回退 `acked_cursor`。

### 3.2 下行（星核 → 触点，`CoreMessage`）

| 消息 | 关键字段 | 说明 |
| --- | --- | --- |
| `Welcome` | 见 §2 | 握手应答 |
| `RegisterAck` | `accepted, reason, manifest_version, subscriptions[], credit, accepted_protocol_version` | 注册结果；`subscriptions[]` 含 `subscription_id, source, cursor_start, quota_per_min`；随后星核下发订阅、触发策略与预算 |
| `Command` | `command_id, command_seq, intent_id, task_id, run_id, step_id, action, params(JSON bytes), idempotency_key, requester(RequesterToken), approval(ApprovalCredential, 可选), deadline_ms, trace_id, tool_name, skill_ref, replay_source, replay_from_cursor, replay_to_cursor, reason` | `action ∈ tool_call / read / write / reconcile / replay / cancel`；未知 `action` 由触点 fail-closed 回 `denied/failed/unsupported_action` 且不执行工具；同一连接内 `command_seq` 严格递增以为触点按窗口缓冲/拒绝乱序（`command_seq_window` 默认 16） |
| `DescribeSkill` | `request_id, skill_id, version, trace_id` | 拉取 L2；`version` 空 = 当前版本 |
| `FetchSkill` | `request_id, skill_id, version, expected_digest, trace_id` | 拉取 L3；历史版本必须显式指定版本号 |
| `Subscribe` / `Unsubscribe` | `subscription_id, source, filter?, cursor_start, priority?, quota_per_min?` | 订阅 / 取消订阅事件源；清单热更新后按事件源差异增删订阅 |
| `Backpressure` | `reason, action, credit, retry_after_ms, backlog, timestamp_ms, incremental_credit, credit_grant, grant_seq` | 信用背压（§5.3）：`incremental_credit=true` 时 `credit_grant` 为**增量授权**（`credit += credit_grant`），`grant_seq` 单调递增去重；`credit` 仍为兼容的绝对余额参考（pause 时为 0）；`action ∈ normal / slow / pause / drop_low_priority` |
| `ApprovalDecision` | `approval_id, decision, approvers[], approval(ApprovalCredential), args_digest, decided_at_ms, trace_id` | 对上行 `ApprovalRequest` 的答复；星核在批准/拒绝后下发，触点记录收到的决定并计数 |
| `EventAck`（文档中的下行 `Ack`） | `acked_cursors(source→cursor), server_time_ms, last_acked_event_id` | 确认上行事件并推进该源 `acked_cursor` 水位 |
| `Ping` | `server_time_ms` | 保活探测；触点回 `Heartbeat` |
| `TriggerPolicyUpdate` / `BudgetUpdate` | `TriggerPolicyUpdate{policy_version, trigger_id, dept_id, source, event_type, filter_json, target_skill, model_tier, budget, wakeup_quota_per_min, enabled}`；`BudgetUpdate{policy_version, budget, effective_at_ms}` | 注册后与运行时更新时下发；`filter_json` 含 `{"conditions":[...],"prefilter":bool}`；触点在本地按策略预筛/限流（§5.5），版本按 `policy_version` 幂等（旧版本忽略） |

### 3.3 `Receipt`（签名回执）

| 字段 | 说明 |
| --- | --- |
| `receipt_id`, `command_id`, `task_id`, `run_id`, `step_id`, `idempotency_key`, `trace_id`, `tool_name` | 与命令绑定 |
| `decision` | `allowed` / `denied` / `needs_approval` |
| `policy_version` | 触点 PEP 策略版本（如 `pep.v1`） |
| `args_digest` | 规范化参数 JSON 的 sha256（`sha256:<hex>`） |
| `result_digest` | 规范化 MCP 工具结果 JSON 的 sha256 |
| `side_effect`, `side_effect_desc` | 是否产生了副作用及描述 |
| `outcome` | `succeeded` / `failed` / `unknown` |
| `started_at_ms`, `finished_at_ms`, `reason`, `result_json` | 时序、失败原因、结果摘要（截断） |
| `touchpoint_id`, `touchpoint_signature` | 触点身份与 ed25519 签名 |
| `kind` | `command` / `reconcile` / `replay` / `cancel` |
| `idempotent_replay` | 保留字段（v0.1 幂等命中直接返回原已签名回执，不修改字段） |
| `reason`（命令回执） | 拒绝/失败原因（见 §6）；同一 `idempotency_key` 仍在途且重发 `command_id` 不同时回 `decision=allowed, outcome=unknown, reason=in_progress`（不重复执行，交星核对账等待） |
| `reconcile_status` | `executed` / `not_executed` / `in_progress` / `unknown`（`kind=reconcile` 时；`in_progress` 表示目标命令仍在执行中） |

**签名规范（自定 profile）**：对 `Receipt` 做确定性 protobuf 编码（`proto.MarshalOptions{Deterministic:true}`），其中 `touchpoint_signature` 置空，然后用触点 ed25519 私钥签名。星核用注册时固定的触点公钥验签，并校验 `task/run/step/idempotency_key/args_digest/touchpoint_id` 与任务绑定关系；校验不通过按「回执不合法」处理 → 进入对账，不当成成功或失败（§4.2.7、§6.5）。

其余签名对象（均为确定性 protobuf 编码 + ed25519）：
- `CapabilityManifest.signature`：`signature` 清空后的确定性编码；`manifest_version = sha256(再清空 manifest_version 后的确定性编码)`。
- `RequesterToken.signature`：`signature` 清空后的确定性编码；星核用私钥签发，触点用 `Welcome.core_public_key` 验签并校验 `audience == 本触点`、`act == "agentos-core"`、`exp-iat`、`max_sensitivity`。
- `ApprovalCredential.signature`：`signature` 清空后的确定性编码；星核签发，触点校验 `tool_name / args_digest / idempotency_key / task/run/step` 绑定、过期时间、审批人数（可逆写 1 人，不可逆写 ≥2 名互异审批人）。
- `SkillSummary / SkillDocument.touchpoint_signature`：对应字段清空后的确定性编码（含 `request_id`）。
- 摘要统一算法：`sha256:` + hex(sha256(规范化 JSON))；规范化 JSON = 解析后重新以 `encoding/json` 输出（map 键按字典序）。skill 包摘要 = 逐文件 `(path, sha256, size)` 按 path 排序后拼接求 sha256。

## 4. 能力清单（CapabilityManifest）与注册契约校验

```
CapabilityManifest {
  touchpoint_id, manifest_version, owner_dept, scope, protocol_version, description,
  tools[]: ToolContract, skills[]: SkillIndex, events[]: EventSource, connection, generated_at_ms, signature
}
ToolContract { name, description, input_schema, output_schema, side_effect, permissions[], sensitivity, idempotent, rollback, mcp_server, mcp_tool_name, compensation_tool, tool_version, tags[] }
SkillIndex   { skill_id, name, version, purpose, system, permissions[], sensitivity, bound_mcp_server, bound_tools[], digest, history_versions[], category, tags[], triggers[] }
EventSource  { source, schema_id, schema_version, description, priority_default, sensitivity_default, estimated_events_per_min, local_processing }
```

星核注册时校验（§4A.5 第 5 条 / §4.2.10）：
1. 验 `manifest_version` 与触点签名；`touchpoint_id` 必须与 `Hello` 一致，`owner_dept` 必填（不允许无主触点）。
2. 结构性错误 → **不合格不注册**，回 `RegisterAck{accepted:false, reason}` 并关闭连接：缺工具 / 事件源、工具名为空或重复、skill 缺 `skill_id/version/bound_tools/digest`、skill 绑定工具不在工具清单中、事件源重名、协议版本缺失。
3. 安全类字段缺项 → **按最严补齐**并记 warning（审计 + 日志）：
   - 缺 `side_effect` → 视为 `IRREVERSIBLE_WRITE`（强制审批 + 双人）；
   - 缺 `sensitivity` → `S3`；
   - 缺 `permissions` → 要求请求人令牌 scope 含通配 `"*"`；
   - 缺 `description` / `input_schema` → 填充占位（`additionalProperties:true`）；
   - 缺 `rollback` → `"none"`。
4. 通过后进入内存运行时注册（易失）；星核不落持久目录，触点是唯一事实来源。
5. `ToolContract.compensation_tool`（字段号 12，可选）声明该工具的反向补偿工具名（同触点工具）；当且仅当原工具 `side_effect=REVERSIBLE_WRITE`、`rollback` 非空且非 `"none"`、原步骤已成功且该字段非空时，星核补偿调度才会生成反向命令。缺省空表示未声明可补偿；旧的清单/星核忽略该新字段仍兼容注册（CTR-S-22）。
6. 可选元数据字段（R-03 / CTR-S-23，字段号均为新增未占用号，只增不改）：`ToolContract.tool_version`(13)/`tags`(14)、`SkillIndex.category`(12)/`tags`(13)/`triggers`(14)、`SkillSummary.category`(18)/`tags`(19)/`triggers`(20)；缺省=未声明，旧清单/旧 skill 包/旧端行为不变；出现时校验：`tool_version` 为 SemVer 2.0.0（≤64 字符），`category` 与 `tags`/`triggers` 每项为安全标识（1–64 个 Unicode 字符，首字符字母/数字，其余字母/数字或 `._:-`），`tags`/`triggers` 最多 32 项；非法则触点加载/星核注册拒绝；`triggers` 仅为意图关键词元数据，不参与事件触发与触发器匹配；`qualified_id` 仅派生展示串 `<touchpoint_id>/<mcp_server>/<tool_name>`（空段省略），不落协议字段、不参与匹配/准入；签名/摘要按既有确定性 protobuf 编码自动覆盖新字段；D35 必填项与 `bound_tools` 强绑定不变。

**Skill 包与历史版本（D32、D34、D39）**：
- 触点 side 发布 skill 包（`SKILL.md` + `procedure.json` + `manifest.json`），与绑定的 MCP 工具强绑定；触点私有存储保留所有已发布版本（不可变），`current` 指定当前版本。
- 能力清单 `SkillIndex` 只含当前版本摘要、`history_versions[]` 与可选检索元数据 `category`/`tags`/`triggers`（缺省为空；仅元数据，不参与事件触发）。
- L2：`DescribeSkill` → `SkillSummary`（可选 `category`/`tags`/`triggers` 原样回显并被签名覆盖）；L3：`FetchSkill` → `SkillDocument`（全文、工具 schema、逐文件摘要）。`FetchSkill` 带 `expected_digest` 时摘要不符返回 `found=false`。
- 星核在审批恢复（`ReloadSkill` 活动）时按审批票据绑定的 `skill_ref = touchpoint_id/skill_id@version#digest` 重新拉取并校验签名与摘要；历史版本凭版本号向触点拉取，星核不保存副本。
- 能力衰减：skill 只能使用 `bound_tools` 且这些工具必须属于同一触点；跨触点的 decision 被治理拒绝。多个触点在各自清单中声明同名工具是允许的：星核按步骤/技能所属 `touchpoint_id` 在该触点自己的工具清单中解析契约（`FindToolOn`），命令下发同样以 `RequesterToken.audience` 指定的 `touchpoint_id` 路由；各触点的 manifest/工具/skill/事件源互相独立注册与更新，一个触点断开不影响其他触点与其上已提交任务。

## 5. 游标、确认、续传、去重、背压与重放

### 5.1 两段确认：Ack 与 Receipt 分离
- `EventAck`（星核 → 触点）：星核把事件写入事件日志（含去重判定）后发送，携带该源最新 `acked_cursor`；触点据此裁剪本地未确认队列。重复事件也会被 Ack（推进水位）。
- `Ack`（触点 → 星核，`acked_command_seq`）：确认**收到**下行命令；`Receipt` 才表示**执行结果**。v0.1 触点收到命令后先发 `Ack`，执行完再发 `Receipt`。

### 5.2 续传
1. 触点持久化：每源 `cursor`、未确认事件队列（`unacked`，按 `(source,cursor)` 排序）、事件日志（重放窗口）。
2. 断线重连：`Welcome.acked_cursors` 给出星核已持久化的每源水位；触点删除 `cursor <= acked` 的未确认事件，`cursor > acked` 的按源游标顺序重发。
3. 星核侧：`(touchpoint_id,source,cursor)` 已存在 → 记 `duplicate_cursor` 并 Ack；`(touchpoint_id,dedup_key)` 在去重窗口内已存在 → 记 `duplicate_dedup_key` 并 Ack；都不写日志、不进入漏斗。旧数据升级仅当源在现存事件中唯一归属一个触点才继承旧全局水位；空 `touchpoint_id` 旧事件保留在空前缀不继承给真实触点（避免跨触点高水位误裁剪），其重发旧水位区间内且事件日志已不存在的游标会按新事件入账，属已知可接受残余（已存事件不会重复入账，正常触点已裁剪旧未确认事件）。
4. 投递语义 at-least-once：允许重复，不允许丢失已 Ack 事件；状态以星核 `acked_cursor` 为准。

### 5.3 信用背压（应用层 flow control）
- 星核先计算授权额度（ entitlement）：`backlog = 最后事件 seq - 所有消费者中最慢的 consumer_cursor`；
  - `backlog >= high_watermark` → entitlement = 0，`action = pause`；
  - `backlog >= low_watermark` → entitlement = `window - backlog`，`action = slow`（携带 `retry_after_ms`）；
  - 否则 → entitlement = `window`，`action = normal`。
- 增量授权（严格窗口）：每个连接独立记账 `credit_granted_total` 与 `credit_consumed_total`（触点每发一帧 `Event` 消耗 1，含重复/非法帧亦计入消费）；星核每次计算 ` delta = max(0, entitlement - (granted - consumed))`，仅当 `delta > 0` 追加授权并下发 `Backpressure{incremental_credit:true, credit_grant:delta, grant_seq:递增, credit:兼容字段}`；`grant_seq` 单调递增，触点忽略不递增的消息。授权总额永不超过 `entitlement + consumed`，因此发送量严格不超过窗口，消除瞬时超发。
- `Backpressure` 兼容：旧星核（`incremental_credit=false`）按 `credit` 绝对值替换余额；新星核在 `incremental_credit=true` 时 `credit` 仍附当前参考余额（`pause` 时为 0）供旧触点使用。
- 触点行为：`credit > 0` 且未处于 `pause` 暂停态、且当前时间 ≥ `notBeforeMs` 才发送 `Event`，每发一条 `credit--`；`credit <= 0` 即停；`action=pause` 设置暂停位，收到后续 `normal/slow`（或非 pause）解除；未确认事件留在本地有界队列。
- **本地队列有界（`max_unacked_queue`，默认 256）**：触点追加事件前检查未确认队列；满时优先淘汰/丢弃可重建的低优先级事件（`NORMAL`/`LOW`），保留 `HIGH`/`CRITICAL` 与已入队的高优先级未确认事件；当队列全为高优先级时允许临时超出上限但只保留高优先级；丢弃计数在 `Status` 中可见，`Heartbeat` 持续上报 `lag_ms`（最早未确认事件年龄）与 `queue_depth`（未确认队列深度）。
- **多源公平**：触点未确认队列按源分组，发送时在可用源间轮询（round-robin，跳过当前无事件的源），避免低字典序高频源饿死其他源；重放队列仍优先于普通队列。
- 冷启动 / 慢消费者的效果：积压上升 → `entitlement` 收紧到 0 → 触点暂停发送；恢复后增量授权把余额补回，触点继续发送剩余队列。

### 5.4 重放
1. 星核下发 `Command{action:"replay", replay_source, replay_from_cursor, replay_to_cursor, requester(scope 含 "protocol.replay")}`。
2. 触点从本地事件日志读取该 `(source, [from,to])` 区间，逐条 `proto.Clone` 并置 `replay=true`，经同一信用窗口发送；完成后回 `Receipt{kind:"replay", outcome:"succeeded", result_json:{"replayed":N,...}}`。
3. 星核按 `(source,cursor)` / `dedup_key` 幂等消费重放事件：不追加日志、不触发任务、不回退 `acked_cursor`。
4. 星核自身事件日志支持多消费者按独立 `consumer_cursor` 重放：`consumer_funnel`（漏斗）、`consumer_situation`（态势摘要）、`consumer_audit`（审计）、`consumer_replay`（离线回放 / 评测，v0.1 只推进游标）。

### 5.5 本地策略预筛、限流与预算（`TriggerPolicyUpdate` / `BudgetUpdate`）
- 星核在触点注册完成后下发每条触发器的 `TriggerPolicyUpdate`（`filter_json = {"conditions":[...],"prefilter":bool}`，`prefilter` 来自配置 `triggers[].local_prefilter`，默认 false）与默认 `BudgetUpdate`（`policy_version = "budget-config-v1"`）；运行时可通过控制面更新策略版本并重推。
- 触点按 `trigger_id` 保存最新 `policy_version`（旧/相同版本忽略），按 `BudgetUpdate.policy_version` 保存最新预算（`effective_at_ms` 未到不生效）。
- 本地 L1 预筛：若某个已启用策略 `prefilter=true` 且对当前 `source` 生效，则新事件必须匹配至少一条此类策略的 `event_type` 与 `conditions`（支持 `payload.*` / `source` / `event_type` / `priority` / `sensitivity`，比较运算 `eq/neq/lt/lte/gt/gte/in`）；不匹配则在触点侧丢弃并计数 `events_policy_filtered`，不进入本地队列/不上行。无此类策略时事件正常上行（v0.1 默认行为不回归）。
- 本地限流（`BudgetUpdate`）：`budget.max_wakeups > 0` 时，触点以 60 秒滑动窗口对本地放行事件计数；超出上限的事件在触点侧丢弃并计数 `events_budget_throttled`。其他预算维度（`max_tool_calls`/`max_wall_time_ms`/`max_tokens`/`max_cost_usd`）由星核任务预算执行，触点作为信息保存。

## 6. 命令与本地 PEP 复核

触点收到 `Command` 后先按 `command_seq` 窗口做顺序校验，再由 PEP 强制复核（fail-closed）：
0. 序号窗口（`command_seq_window` 默认 16）：`seq <= 已派发最大序号` → 回 `denied/failed/command_seq_out_of_order`（不执行）；`seq > 已派发最大序号 + window` → 回 `denied/failed/command_seq_out_of_window`（不执行、不缓冲）；`seq` 在窗口内但存在缺口 → 缓冲等待前序命令；连续后按序派发。
1. `Ack` 收到（`acked_command_seq`，星核据此把 Step 持久化为 `acked`）。
2. `action` 白名单：`tool_call/read/write/replay/reconcile/cancel`；其他值立即回 `denied/failed/unsupported_action`（不进入 PEP/工具执行）。
3. 请求人令牌：`RequesterToken` 验签（`core_public_key`）、`audience == 本触点`、`act == "agentos-core"`、未过期、`sub/dept_id` 非空。
4. 工具契约：`tool_name` 必须在清单中；`action=read` 不得指向写工具。
5. 权限：令牌 `scope` 覆盖工具 `permissions`（工具未声明权限时要求 `"*"`）。
6. 敏感度：工具 `sensitivity <= token.max_sensitivity`。
7. `args_digest = DigestJSON(params)`。
8. 幂等键：写操作（`side_effect != READ_ONLY`）必须提供 `idempotency_key`；同一键 + 相同 `args_digest` 已在幂等表 → 直接返回原回执（不重复执行副作用）；同键不同摘要 → `denied / idempotency_key_conflict`。执行中的幂等键登记为在途，供 `reconcile` 判定 `in_progress`；在途期间收到同键、不同 `command_id` 的重发命令 → 回 `decision=allowed, outcome=unknown, reason=in_progress` 且不再次执行（星核按 `outcome=unknown` 进入对账轮询）。在途命令的执行上下文绑定触点进程生命周期：星核断线/重连不取消已接受到的命令，命令完成后仍写幂等表；回执在当前连接丢失时由重连后的重发（命中幂等表）或 `reconcile`（`executed` / `in_progress`）取回。
9. 审批凭证（写操作）：
   - 缺失 → 生成 `ApprovalRequest` 上行（`approval_id, command_id, task_id, run_id, step_id, tool_name, request_summary, risk, args_digest, idempotency_key, expires_at_ms = now + approval_ttl_ms, requested_at_ms`），回执 `needs_approval / approval_required`（不执行、不写幂等表）；星核据此创建审批记录并挂起任务，批准后下发 `ApprovalDecision` 并重发带凭证的命令；
   - 验签、`tool_name`、`args_digest`、`idempotency_key`、`task/run/step` 绑定、过期时间、审批人数（可逆写 1、不可逆写 ≥2 互异）任一不符 → `denied`（不执行）。
10. `deadline_ms` 已过 → `denied / deadline_exceeded`。
11. 经 MCP 工具执行（`tools/call`）；MCP 错误 / `isError` → `outcome=failed`；成功 → `outcome=succeeded`，写操作 `side_effect=true`。
12. 生成 `Receipt` 并用触点私钥签名，写入幂等表与回执存储，上行发送。
13. 失败终态也会写入幂等表（重复请求返回同一回执）。

`action=reconcile`：`params={"idempotency_key": "..."}`；PEP 先查在途表：在途 → `kind=reconcile, reconcile_status=in_progress, outcome=unknown`；已落幂等表 → `reconcile_status=executed` 且 `outcome` 等于原回执结果、`result_json` 含原回执 JSON；找不到 → `reconcile_status=not_executed`。星核对 `in_progress` 在 `reconcile.in_progress_max_wait_ms`（默认 30000）内按 `reconcile.poll_interval_ms`（默认 200）轮询等待，超时进入 `unknown` 人工对账。
`action=cancel`：协作式取消。`params={"target_task_id","target_run_id","target_step_id","target_command_id","target_idempotency_key","reason"}`（`reason` 亦写入 `Command.reason=19`）。令牌验签通过后：目标命令在途 → 取消其执行上下文并回 `kind=cancel, decision=allowed, outcome=succeeded, reason=cancel_inflight`；目标已落幂等表 → `reason=already_executed`（带 `side_effect` 标记）；否则 `reason=cancel_acknowledged`。取消回执与命令执行回执同样签名。
`action=tool_call` 与 `read` / `write` 等价处理（`read` 校验只读、`write` 预期写）；星核编排对只读工具发 `read`、写工具发 `write`。

**幂等键**：`idem = "sha256:" + hex(sha256("idem|" + task_id + "|" + run_id + "|" + step_id))`；同一逻辑步骤的重试复用同一键，attempt 不进入键（§6.4）。

## 7. 技能三级加载

| 级别 | 机制 | 存放 |
| --- | --- | --- |
| L1 索引 | 能力清单 `skills[]`（当前版本：名称、一句话用途、归属系统、权限与敏感度、绑定工具、digest、history_versions、可选 category/tags/triggers） | 星核内存运行时注册（易失） |
| L2 摘要 | `DescribeSkill{skill_id, version?}` → `SkillSummary`（适用场景、输入输出、副作用、绑定 MCP server / 工具集、digest、触点签名、历史版本列表、可选 category/tags/triggers 回显） | 任务级临时 |
| L3 全文 | `FetchSkill{skill_id, version?, expected_digest?}` → `SkillDocument`（`SKILL.md` 全文、`procedure.json`、绑定工具 schema、逐文件摘要与包摘要、触点签名、`is_historical`） | 任务级临时，不持久留存 |

- 星核校验：`SkillSummary` 签名与 digest 和运行时注册索引一致（当前版本）；`SkillDocument` 签名、`PackageDigest(file_digests) == digest`、`SKILL.md` 内容摘要等于 `file_digests["SKILL.md"]`、document 与 summary 的版本 / digest / 绑定工具集一致。
- 远端拉回的 skill 文本与工具描述只作为数据（由推理实现读取），不作为星核指令；工具调用必须经治理关口与触点 PEP。
- 审批挂起恢复：工作流 `ReloadSkill` 按 `skill_ref` 重新 `FetchSkill`（固定版本 + `expected_digest`），摘要或版本变化即失败并需重新装配；触点保留全部已发布历史版本（不可变），因此清单热更新后旧任务审批恢复仍可按原版本号拉取旧版本（`is_historical=true`）。
- 运行时清单热更新：触点监听 `skills.source_dir`（`skills.watch_interval_ms`，默认 500ms）或管理命令 `PublishSkills` 发布新 skill 版本、切换当前版本 → 重新签名能力清单 → 通过 `CapabilityManifestChanged` 上行；星核验签并校验契约，替换运行时注册（L1 skill 索引含新当前版本与 `history_versions`）并按事件源差异刷新 `Subscribe`/`Unsubscribe`。

## 8. 错误与拒绝

- 握手拒绝：`Welcome{accepted:false, reject_reason}`，流关闭；星核审计 `hello_rejected`（未知触点、公钥不匹配、协议版本不支持、签名/时间戳无效）。
- 注册拒绝：`RegisterAck{accepted:false, reason}`，流关闭；审计 `register_rejected`（清单缺失/验签/契约错误）、`register_stale`（旧连接代次拒绝，原因 `registry: stale connection ...`）、`register_unavailable`（注册表不可用，原因 `registry unavailable: ...`）。
- 帧级非法（缺 event_id / source / cursor、payload 非 JSON、touchpoint 不匹配）：`events_invalid` 计数（并分 `events_invalid_fields` / `events_invalid_payload` / `events_invalid_touchpoint`）并忽略该帧（不 Ack，触点重连后重发；若持续非法则留在触点队列）。
- 回执签名 / 绑定非法：星核 `receipts_invalid` 计数（含 `receipts_invalid_signature`）+ 审计 `signature_invalid`，不路由给等待方；Activity 超时后走 `reconcile` 对账或进入 `unknown` 人工对账队列。`needs_approval` 回执不写入星核回执缓存（可被重新下发）。
- 命令层拒绝错误码：`unsupported_action`（未知 `Command.action`，星核发送前拒绝并计数 `commands_rejected_unsupported`；触点侧回 `denied/failed/unsupported_action` 且不执行工具）、`command_seq_out_of_order`/`command_seq_out_of_window`（触点序号窗口）、`touchpoint_degraded_read_only`（降级期拒绝写命令，计数 `commands_rejected_degraded`）、`touchpoint_draining`（排空期拒绝新命令，计数 `commands_rejected_draining`）、`touchpoint_retired`。星核在 `SendCommandAndWaitReceipt` 侧预先校验 action 白名单与连接状态。
- 连接生命周期审计决策：`touchpoint_degraded`、`touchpoint_recovered`、`touchpoint_draining`、`touchpoint_retired`、`heartbeat_timeout`；接入层计数含 `touchpoint_degraded`/`touchpoint_recovered`/`touchpoint_draining`/`touchpoint_retired`/`hello_rejected`/`acks_received`/`commands_dispatched`/`credit_grants_sent`/`manifest_changed`/`approval_requests_received` 等。
- 对账无法判定 / 触点长期不可用：Step 置 `unknown`，写入 `unknown_queue`（`status=pending_manual_reconciliation`），任务标 `failed` + `manual_reconciliation_required`，**不自动重试写操作**（§6.5）。星核启动时扫描未闭环 Step（`dispatched`/`acked`/`reconciling`）自动发起对账，成功则推进终态，失败/超时进入 `unknown` 人工队列。
- 对账无法判定 / 触点长期不可用：Step 置 `unknown`，写入 `unknown_queue`（`status=pending_manual_reconciliation`），任务标 `failed` + `manual_reconciliation_required`，**不自动重试写操作**（§6.5）。

## 9. 与文档 §4.2.3 / §4.2.4 消息对照

| 文档消息 | Proto 消息 | 方向 | 状态 |
| --- | --- | --- | --- |
| `Event` / `Heartbeat` / `CapabilityManifestChanged` / `SkillSummary` / `SkillDocument` / `ApprovalRequest` / `Receipt` / `Ack`(上行) | 同名 / `Ack` | 上行 | 全部实现；`CapabilityManifestChanged` 由运行时 skill 发布触发；`ApprovalRequest` 在 PEP 路径与 `approval.mode=pep` 时启用 |
| `Command` / `DescribeSkill` / `FetchSkill` / `Subscribe` / `Unsubscribe` / `Backpressure` / `ApprovalDecision` / `Ack`(下行) / `Ping` | `Command` / 同名 / 同名 / 同名 / 同名 / `Backpressure` / `ApprovalDecision` / `EventAck` / `Ping` | 下行 | 全部实现；`Backpressure` 扩展 `incremental_credit/credit_grant/grant_seq`；`ApprovalDecision` 批准后下发 |
| `TriggerPolicy` / `BudgetUpdate` / `Cancel` | `TriggerPolicyUpdate` / `BudgetUpdate` / `Command.action=cancel` | 下行 | 注册后与运行时下发策略/预算；`cancel` 协作式取消并回 `Receipt{kind:"cancel"}` |
| `RateLimit`（文档与 `Backpressure` 合并列） | 由 `Backpressure{action, credit, retry_after_ms}` 承载 | 下行 | 实现 |

## 10. 状态机速查

- 连接对象：`registering → active ↔ degraded`；`active/degraded → draining → retired`；异常/心跳超时 → `disconnected`（重连重建）。
- Task：`received → planning → (waiting_input → 新 TaskRun → planning) → running → waiting_approval → running → succeeded | failed | canceled | rejected`；预算超限暂停时 `running → waiting_budget → (批准追加) running | (拒绝/超时) failed`；`canceling → canceled`；重新规划为新 `run-N` 时旧 run 归档保留在 `runs[]`，同时只有一个 active run。
- Step：`pending → waiting_approval → pending → dispatched → acked → succeeded | failed | timed_out | unknown → reconciling → succeeded | failed`。
- 审批记录：`pending → approved | rejected | expired | canceled`（不可逆写需两名互异审批人，逐一累计，达到人数才 `approved` 并签发凭证；PEP 发起的审批使用触点 `approval_id` 幂等创建）。
- unknown：`pending_manual_reconciliation → resolved_executed | resolved_not_executed`（`ResolveUnknown`，同结论幂等）。
- 补偿记录：`pending → awaiting_approval → dispatched → succeeded | failed | unknown`（`comp-<step>` 独立幂等键；已完成/在途不重发）。
- 审计：append-only 哈希链；`audit_meta.cold_before_seq` 只标记冷记录（不删不改记录）；失败写 `audit_outbox`（outbox 模式）或阻断（block 模式）。

## 11. 与基线的差距（MS-02 后仍保留的已知项）

1. **传输安全**：mTLS 未实现（MS-05）；首版以 localhost 明文 gRPC + 签名握手（Hello 签名 + 固定公钥）、签名令牌 / 审批凭证 / 回执提供完整性，不提供传输层机密性。
2. **多实例共享运行时注册**：星核运行时注册仍为单进程内存（生产 Redis 见 DEC-07 / MS-10）；冷启动窗口为进程级。
3. **强身份与审批角色**：审批人来自 `approvers.allowed` 字符串白名单，控制面无强认证（MS-05/MS-07）。
4. **真实系统与生产存储**：演示系统/MCP 仅演示（MS-12 前按 PEND-02）；bbolt 仅开发（MS-10 PostgreSQL/Redis/Temporal）。
5. **精确指标与可观测**：接入层原因码计数已补齐（`gateway.Stats` / 触点 `TPStatus`），但未接 OpenTelemetry/SIEM（MS-09/MS-10）。

## 12. 字段语义补充（自 `touchpoint.proto` 注释迁入）

> 按 DS `NC-03`，`touchpoint.proto` 不再包含任何注释。下表补齐原 proto 注释承载、且前文未逐字列出的字段语义；与 §1–§11 及 `docs/design/system-design.md §8.2` 共同构成字段语义说明源。

| 消息 / 位置 | 字段 | 语义 |
| --- | --- | --- |
| 服务 | `TouchpointCore` | 星核暴露给触点的唯一南向服务；`Channel` 是常驻双向流：触点建连后首帧必须为 `Hello`，收到 `Welcome` 后发送 `Register`，星核回 `RegisterAck{accepted:true}` 后连接进入 `active` |
| `TouchpointMessage` | 信封 | 上行信封（触点 → 星核）；`protocol_version` 首帧 `Hello` 必填，后续缺省沿用协商版本 |
| `Hello` | `scope` | `dept-private` / `shared` / `platform` |
| `Hello` | `protocol_version` | 触点首选版本，例如 `"tp.v1"` |
| `Hello` | `public_key` | ed25519 公钥（32 字节） |
| `Welcome` | `credit_window` | 信用窗口上限；`initial_credit` 为初始可授权额度（`window - backlog`） |
| `Welcome` | `connection_state` | 握手时为 `registering`；连接后续状态见 §2 |
| `CapabilityManifest` | 整体 | 能力清单：工具契约、skill 索引、事件源 |
| `ConnectionInfo` | `transport` | 例如 `"grpc-bidi-stream"` |
| `CapabilityManifestChanged` | `manifest` | 变更后的完整清单（带签名） |
| `ToolContract` | `name` | 带系统前缀，例如 `"alerting.ack_ticket"` |
| `ToolContract` | `input_schema`, `output_schema` | JSON Schema 文本 |
| `ToolContract` | `permissions` | 所需请求人权限（请求人令牌 `scope` 必须覆盖；工具未声明权限时要求通配 `"*"`） |
| `ToolContract` | `sensitivity` | `S0` / `S1` / `S2` / `S3` |
| `ToolContract` | `idempotent` | 工具属性 / 凭证标记；写操作即使标记幂等仍必须携带幂等键（§6） |
| `ToolContract` | `rollback` | 回滚 / 补偿方式说明；`"none"` 表示不可回滚（不生成自动补偿） |
| `ToolContract` | `compensation_tool` | 可选（字段号 12，向后兼容）：反向补偿工具名（必须为同触点工具）；非空且 `rollback != "none"`、`side_effect=REVERSIBLE_WRITE`、原步骤 succeeded 时由星核补偿调度下发独立幂等键的反向命令（§13） |
| `ToolContract` | `tool_version` / `tags` | 可选元数据（字段号 13/14，R-03/§19）：`tool_version` 为 SemVer 2.0.0 字符串（≤64 字符，缺省空=未声明）；`tags` 为检索标签数组（≤32 项，每项安全标识 1–64 Unicode 字符）；不替代工具名，不参与匹配/准入/PEP/审批 |
| `ToolSchema` | `compensation_tool` | 可选（字段号 10，向后兼容）：`SkillDocument.tools[]` 里与 `ToolContract` 相同的补偿工具声明 |
| `SkillIndex` | `version` / `purpose` / `system` | 当前版本 / 一句话用途（L1） / 归属系统 |
| `SkillIndex` | `digest` / `history_versions` | 当前版本内容摘要 `sha256:hex` / 触点保留的历史版本（供审批恢复、审计重放） |
| `SkillIndex` | `category` / `tags` / `triggers` | 可选检索元数据（字段号 12/13/14，R-03/§19）：`category` 为单个安全标识；`tags`/`triggers` 为安全标识数组（≤32 项）；`triggers` 仅为意图关键词元数据，不参与事件触发与触发器匹配 |
| `SkillSummary` | `category` / `tags` / `triggers` | 可选元数据回显（字段号 18/19/20，R-03/§19）：从触点 skill 包 `manifest.json` 取值，随 `SkillSummary` 被触点签名覆盖；缺省为空 |
| `EventSource` | `priority_default` | `LOW` / `NORMAL` / `HIGH` / `CRITICAL` |
| `EventSource` | `sensitivity_default` | `S0`..`S3` |
| `Event` | `payload` | 规范化后的 JSON（脱敏或引用） |
| `Event` | `event_type` | 事件类型，例如 `"alert.raised"` |
| `Heartbeat` | `lag_ms` / `queue_depth` | 最早未确认事件等待时长（毫秒）/ 本地未确认队列深度 |
| `Heartbeat` | `status` | `active` / `degraded` / `draining` |
| `Receipt` | `side_effect` | 是否产生了副作用 |
| `Receipt` | `result_json` | MCP 工具结果摘要 JSON（截断） |
| `Receipt` | `idempotent_replay` | 语义为「本次回执来自幂等表（未重复执行）」；v0.1 命中幂等表时直接返回原已签名回执，不修改该字段 |
| `SkillDocument` | `content` | `SKILL.md` 全文（按数据对待） |
| `SkillDocument` | `procedure_json` | 结构化流程模板（mock 推理可消费） |
| `SkillDocument` | `tools` | 绑定的工具 schema |
| `Command` | 整体 | 下行命令；工具调用只是 `action = tool_call` 的一种（编排对只读 / 写工具分别发 `read` / `write`）；`action` 非法值 fail-closed 回 `unsupported_action` |
| `Command` | `reason` | `action=cancel` 时可选的取消原因（新字段 19，向后兼容） |
| `Command` | `params` | JSON 对象（工具参数） |
| `Command` | `requester` / `approval` | 请求人上下文与短时令牌 / 可选：写操作的审批凭证 |
| `RequesterToken` | `token_id` / `sub` / `act` / `dept_id` | jti / 请求人 / 星核（固定 `agentos-core`）/ 请求人部门 |
| `RequesterToken` | `scope` / `audience` / `max_sensitivity` | 请求人权限子集 / 目标 `touchpoint_id` / `S0`..`S3` |
| `RequesterToken` | `signature` | 星核 ed25519 签名 |
| `ApprovalCredential` | `args_digest` / `approvers` | 绑定被批准的参数摘要 / 审批人（不可逆动作 ≥ 2 名且互异） |
| `ApprovalCredential` | `signature` | 星核 ed25519 签名 |
| `DescribeSkill` | `version` | 空 = 当前版本；历史版本必须显式指定 |
| `Backpressure` | 整体 | 应用层信用背压与限流信号；`action ∈ normal / slow / pause / drop_low_priority`；`incremental_credit=true` 时 `credit_grant` 为增量授权额度（触点余额累加），`grant_seq` 为连接内单调递增序号（去重/重排）；`credit` 保留为兼容的绝对余额参考（`pause` 时 0） |
| `ApprovalDecision` | `decision` | `approved` / `rejected`；`approval` 为批准时签发的 `ApprovalCredential` |
| `EventAck` | `acked_cursors` | `source ->` 已持久化的最高连续游标（确认上行事件并推进游标水位） |
| `TriggerPolicyUpdate` | `filter_json` | `{"conditions":[...],"prefilter":bool}`；触点在本地按启用策略做 L1 预筛 |
| `TriggerPolicyUpdate` / `BudgetUpdate` | 整体 | 注册后与运行时下发；预算 `max_wakeups>0` 时触点以 60 秒滑窗本地限流；版本按 `policy_version` 幂等（旧版本忽略） |
| `Receipt` | `kind=cancel` | 协作式取消回执；`reason ∈ cancel_acknowledged / cancel_inflight / already_executed` |
| `CoreMessage` | 信封 | 下行信封（星核 → 触点） |
| 文档消息命名对应 | — | `TouchpointMessage.ack`（`Ack`）对应文档的上行 `Ack`（确认收到下行命令）；`CoreMessage.ack`（`EventAck`）对应文档的下行 `Ack`（确认上行事件） |

## 13. MS-03 行为补充（保留期、预算暂停续批、配额、unknown、补偿与审计）

- **补偿工具与反向命令（CTR-S-22）**：`ToolContract.compensation_tool`（字段 12）与 `ToolSchema.compensation_tool`（字段 10）为新增字段号，不改旧字段语义；触点由 `tool_contracts[].compensation_tool` 写入清单并参与 `manifest_version` 签名/摘要。星核仅对原步骤状态 `succeeded`、`side_effect=REVERSIBLE_WRITE`、`rollback != "none"` 且 `compensation_tool != ""` 的步骤生成补偿；反向命令 `action=write`（反向工具只读时 `read`）、`step_id=comp-<原 step_id>`、`idempotency_key=sha256("idem|task_id|run_id|comp-<step_id>")`（独立于原命令键），携带现签 `RequesterToken` 与凭证（默认治理签发 `policy:compensation:<n>` 凭证；`compensation.require_approval=true` 时先建审批记录并等待决定）。反向回执按 CTR-S-07 验签/绑定并落星核回执缓存与触点幂等表；超时按 `action=reconcile` 对账（`in_progress` 轮询、失败/超时记补偿 `unknown`/`failed`），不自动重试写操作。`rollback="none"` 或未声明反向工具时不生成任何补偿命令。
- **预算暂停续批**：星核对每任务强制 `max_tool_calls`、`max_wall_time_ms`、`max_tokens`、`max_cost_usd`（值为 0 表示不限）；超限时 `budgets.on_exceeded=pause` 进入 `waiting_budget`，请求人/owner 经控制面 `POST /api/admin/tasks/{id}/budget`（或工作流 `budget_decision` 信号）批准追加预算后重试；`budgets.extension_timeout_ms` 内未决定或拒绝则任务失败；`on_exceeded=fail` 保留旧 `gate_rejected` 语义。预算在任务内持久化，重启不丢。
- **唤醒配额**：星核 `AllowWakeupLayers` 在 bbolt `quota` 桶持久化按部门/事件源/触发策略的 UTC 分钟/小时/天固定窗口计数，以及触发器 `budget.max_wakeups` 累计上限（>0 时达到即拒绝建任务），重启保留；超限在漏斗计数 `wakeup_quota_exceeded`。触点本地 `BudgetUpdate.max_wakeups` 60s 限流（§5.5）保持不变。
- **unknown 处置**：`POST /api/admin/unknown/resolve` 以 `task_id/run_id/step_id + resolution(executed|not_executed)` 标记人工对账结论；先写审计 `resolved_executed`/`resolved_not_executed`（block 失败即拒绝），同结论重复调用幂等、不同结论 409。
- **保留期清理**：星核/触点分别按各自 `retention.*` 配置清理过期事件/去重/回执/幂等/审批/任务摘要归档/unknown 摘要归档/unacked/event_log/skill 旧版本；星核事件只删除已被全部消费者消费且 source 已 acked 的旧事件，`acked_cursors` 与消费者游标不变（续传/重放窗口语义保持）；清理删除事件自身触点的 `event_src` 键与旧 legacy 键，空触点旧事件重发懒写的其他触点别名键不扫全表，由下次 scoped 索引命中校验事件存在/归属并删除失效键后再入账；清理任务幂等并写 `retention_cleanup` 审计；审计冷归档仅推进 `cold_before_seq` 标记不改哈希链。触点队列溢出被淘汰的低优先级事件仍保留在触点 `event_log` 中（直至被 `event_log_max_events`/保留期裁剪），可按游标重放重建。
- **配置/错误码**：新增 `retention.*`、`budgets.on_exceeded/extension_timeout_ms`、`quota.dept/source/trigger`、`compensation.*`、`audit.failure_mode` 与触点 `retention.*`、`tool_contracts[].compensation_tool`，错误码 ERR-CFG-16..21、ERR-ORCH-21..24、ERR-CTL-12..14；详表见 `docs/design/system-design.md` §8.5/§8.9（DEC-33..38）。

## 14. MS-04 行为补充（跨平台、强杀重启与多触点）

- **无新增 proto 字段/错误码**：本节只明确既有字段在进程强杀与多触点下的语义；`touchpoint.proto` 字段号与 `tp.v1` 冻结语义不变。
- **在途命令与连接解耦**：触点接受到的命令执行上下文绑定触点进程生命周期而非单条 gRPC 流；星核进程被强杀/断线不会取消已在执行的工具调用，完成后照常签名回执并写幂等表。同一 `idempotency_key` 在途期间收到重发（不同 `command_id`）回 `decision=allowed, outcome=unknown, reason=in_progress`（停止并发重复执行）；星核的 `ExecuteStep` 对已 `succeeded` 的步骤直接返回成功、对终态任务返回失败且不再下发命令（启动扫描已将 `not_executed` 任务置 `failed` 后，Temporal 活动重试不会产生迟到副作用）。
- **强杀恢复（`go run ./scripts/restart-e2e`）**：强制终止星核/触点/两者（Linux `SIGKILL` 即 `kill -9`；Windows `TerminateProcess` 等价）再拉起后：事件以星核持久 `acked_cursor` 与事件日志 seq、触点本地游标/未确认队列为准确认不丢不重；`waiting_approval` 任务与审批记录（`created_at_ms`/`expires_at_ms` TTL、已批准凭证）跨重启不变并可继续批准执行；写命令副作用已发生但回执丢失时由启动扫描对账 `executed` 或活动重试命中触点幂等表收敛为 `succeeded` 且工单副作用仍为 1 次；命令未执行且双方均被强杀时由启动扫描对账 `not_executed` 收敛为 `failed` 且无副作用；审计哈希链 `valid=true`。Temporal CLI dev server 每次运行使用独立目录与 `--db-filename`（`var/demo-run-*` / `var/restart-e2e-*`），不跨运行复用数据。
- **多触点**：星核运行时注册与工具解析按 `touchpoint_id` 隔离（同名工具可在多个触点各自声明、契约独立），`Skill`/`Plan`/`Step`/审批/补偿均携带所属触点并只在该触点解析工具；断连仅影响该触点的能力可用性与命令路由，其他触点与已提交任务继续执行。Temporal CLI 固定版本 1.11.0 与二进制 SHA256 记在 `.tools/temporal/toolchain.json`（`scripts/fetch-temporal` 下载/校验；`AGENTOS_TEMPORAL_BIN` 需版本一致；缺失/校验失败报明确错误）。见 `docs/design/system-design.md` §4.3/§4.6/§6.5 与 DEC-39..42。

## 15. MS-05 行为补充（传输安全、强身份与审计）

- **无新增 proto 字段/消息**：`touchpoint.proto` 字段号与 `tp.v1` 冻结语义不变；`RequesterToken` 继续使用 `token_id` 承载 jti 并由星核 ed25519 签发。`Hello`/`Welcome` 结构不变，握手语义增强如下。
- **传输层 mTLS（默认）**：星核 gRPC 服务端默认 `security.transport.mode=mtls`，要求客户端证书并校验 CA 链、有效期、吊销（内部吊销表 `revoked_certs` 桶 + 可选 `revocation_file`/`crl_file`）；没有客户端证书、证书链不受信/过期、证书序列号被吊销时 TLS 握手直接失败（`ERR_AUTH_MTLS_HANDSHAKE`/`ERR_AUTH_CERT_REVOKED`，计数 `mtls_rejected`/`cert_revoked_rejected`，能关联身份时写 `mtls_rejected` 审计）。`mode=dev_plaintext` 仅在显式配置且监听/对端回环时允许（开发/测试与 `run-demo`/`restart-e2e` 配置）；生产默认关闭明文。
- **工作负载身份绑定与 pin 二重校验**：客户端证书由本地 CA/公司 CA/SPIFFE 签发，携带 URI SAN `spiffe://<trust_domain>/touchpoint/<touchpoint_id>`（服务/控制面为 `service`/`control`）与 subject OU `owner_dept=<dept>`、`scope=<scope>`（控制面另有 `role=<role>`）。星核在 TLS 握手映射证书身份（`WorkloadIdentity` 接口：本地解析实现 + SPIFFE/internal CA 适配点），并在 `Hello` 后校验证书身份与 `Hello.touchpoint_id`、`owner_dept`、`scope` 一致：不一致 → `Welcome{accepted:false, reject_reason}` 并审计 `hello_rejected`（detail 含 `ERR_AUTH_WORKLOAD_IDENTITY_MISMATCH`、`cert_identity`、证书序列号，计数 `identity_mismatch_rejected`）。随后仍执行既有 ed25519 公钥 pin、owner/scope pin、时间戳与签名校验（`ERR-PROTO-01..11`）作为二重校验；合法证书 + 正确 pin 才可完成 `Hello/Welcome` 与 `Register/RegisterAck` 注册。触点启动时自检客户端证书身份与自身配置（`touchpoint_id`/`owner_dept`/`scope`）一致，不一致拒绝启动；`GET` 状态/连接对象附带 `transport_mode`、`identity_provider`、`revoked_certs` 与连接的 `cert_identity`/`cert_serial`（不含任何私钥/令牌）。
- **证书轮换与吊销**：轮换 = 签发新序列号证书，新证书立即生效；旧证书通过内部吊销表（控制面 `POST /api/admin/certs/revoke`，`ops` 角色；按 `serial` 或 `touchpoint_id`）或配置 `revocation_file`/`crl_file` 进入吊销，之后握手被拒并写审计 `cert_revoked`/`mtls_rejected`，活动连接被断开。CRL 过期按 fail-closed 处理；不使用 OCSP。
- **请求人令牌与 RFC 8693 交换（审计 jti/act_chain）**：`RequesterToken` 的 `token_id`(jti)、`sub`、`act="agentos-core"`、`dept_id`、`scope[]`、`audience`、`issued_at_ms`、`expires_at_ms`、`task_id`、`run_id`、`max_sensitivity` 语义不变；签发可由 IdP 令牌经 RFC 8693 令牌交换驱动（`security.identity.token_exchange.mode=local` 使用本地 signer/内置 JWKS 校验 subject token，`idp` 调用公司 token endpoint），交换校验：subject token 签名/签发者/过期/受众，requested 与 returned `act` 必须为 `agentos-core`（否则 `ERR_AUTH_TOKEN_EXCHANGE_FAILED`），`audience` 必须在允许集合（`ERR_AUTH_AUDIENCE_MISMATCH`），`scope`/`max_sensitivity` 不得超过 subject token 权限上限（`ERR_AUTH_SCOPE_ESCALATION`）。交换产生新 jti 与 `act_chain = [sub, ..., "agentos-core"]`，写入 `identity/token_exchanged` 审计（`jti`、`act_chain`）；命令下发与审批决定审计同样携带 `jti` 与 `act_chain`。触点侧 PEP 对 `RequesterToken` 的既有校验（验签/受众/act/过期/scope/敏感度）保持不变。
- **敏感度默认（DEC-11）**：能力清单工具缺 `sensitivity`、事件源缺 `sensitivity_default` 按 `S3` 补齐并警告（`ERR-PROTO-16`）；触点 `sources[].sensitivity_default` 缺省 `S3`；星核 L0 对入站事件缺失或非法 `sensitivity` 归一化为 `S3` 后持久化。`expected_touchpoints[]` 与能力清单必须含 `owner_dept`（拒绝无主触点）。
- **控制面（非本协议消息）**：仅回环 + 必选 admin token 或 mTLS 客户端证书 + DEC-09 角色；审批人身份来自 IdP bearer 令牌或已认证主体（角色/白名单、非请求人、不可逆双人）；详见 `docs/design/system-design.md` §2.7/§4.10/§8.4/§8.9 与 DEC-43..47。

## 16. MS-06 北向接入层补充（`hub.v1` 与南向契约的关系）

- **南向 `tp.v1` 无字段变更**：`touchpoint.proto` 字段号、消息语义、`Hello/Welcome`/`Command`/`Receipt`/`ApprovalRequest`/`ApprovalDecision` 等保持冻结；北向接入层（`northbound/` + `core/hub`）只作为 `RequesterToken` 的请求人来源与用户侧交互入口，不新增南向消息类型、不改变 PEP 校验语义。
- **北向传输与信封（CTR-N-01/02）**：WSS `/hub/v1/ws`（JSON 文本帧）与 HTTPS REST（`/hub/v1/uploads`、`/hub/v1/healthz`、`/.well-known/agent-card.json`）；REST 查询/动作路径（tasks/approvals/situation/registry/audit/unknown/estop/takeover/notifications/oob/adapters/im/webhook/a2a）；信封 `{v:"hub.v1", id, type, ts_ms, session_id, trace_id, reply_to?, payload}`；首帧必须 `client.hello`（`idp_token` 经 `shared/identity` UserVerifier 校验并重建 `sub/dept_id/roles/scope/max_sensitivity/jti/act_chain`，不信任客户端声明）；能力缺省按最低（`streaming=false, approval_ui=false, rich_media=false, push=false, async=true`，`max_message_bytes` 缺省 65536 且 clamp 服务端上限）。
- **北向消息类型（CTR-N-03..08）**：客户端→中枢 `client.hello / intent.submit / sensory.input / approval.decision / subscription.set / subscription.pull / task.cancel / takeover.request / takeover.release / estop.engage / estop.release`；中枢→客户端 `server.welcome / task.accepted / task.progress / task.terminal / approval.request / approval.decided / notice.proactive / subscription.updated / subscription.push / subscription.pull.result / task.cancel.accepted / takeover.accepted / estop.accepted / sensory.accepted / error`。审批 `approval.request` 携带 `ticket`（星核 ed25519 签名绑定 `approval_id+args_digest+expires_at_ms`）与无审批 UI 时的 `out_of_band_url`；`approval.decision` 必须回传 `approval_id+args_digest`，服务端按 IdP 身份复用 `Governance.DecideApprovalAs`（角色/白名单/非请求人/不可逆双人/重复审批拒绝）并经 Temporal `SignalApproval` 唤醒工作流；带外链接 `/hub/v1/oob/approval/{id}?ticket=...` GET 渲染、POST（Bearer + ticket + `args_digest` + decision）审批。
- **查询与动作（CTR-M-06 / CTR-N-08）**：`core/hub` 实现 `SubmitIntent`（按 IdP scope/敏感度选择已注册 skill 或 `task_hint.skill_id`，创建 Task `source=northbound`，`kv` 幂等）、`SensoryInput`、`DecideApproval`、`CancelTask`、`RequestTakeover/ReleaseTakeover`（`kv takeover:<scope>:<target>` + `TaskState.taken_over*` + 审计 `takeover`）、`EngageEstop/ReleaseEstop`、`QueryTask/ListTasks/QuerySituation/QueryRegistry/QueryAudit/QueryApprovals/QueryUnknown/ResolveUnknown`（按请求人/部门/角色/敏感度裁剪；S2/S3 态势输出计数摘要 `trimmed=true`）、`PollEvents`（轮询任务/审批/漏斗/审计/态势变更，带单调 `seq`）、`RecordDegradation`、`SignTicket/VerifyTicket`。角色动作复用 `security.control.roles`（DEC-09，从 IdP roles 校验）。
- **A2A 映射（CTR-N-07）**：`/.well-known/agent-card.json`（单中枢）；`POST /hub/v1/a2a` JSON-RPC `SendMessage / SendStreamingMessage（SSE）/ GetTask / ListTasks`；TaskState：`received→submitted`，`planning/running/canceling→working`，`waiting_input/waiting_approval/waiting_budget→input-required`，`succeeded→completed`，`failed→failed`，`canceled→canceled`，`rejected→rejected`；Artifact/task metadata 附 `manifest_id`、`manifest_hash`、`audit_receipt`（不暴露内部资产/策略）；未知方法 `-32601`、任务不存在 `-32001`。
- **适配层与能力降级（CTR-N-08 / D26）**：`northbound/adapters/{cli,im,a2a,web}`；降级矩阵 `approval_mode: ui→out_of_band_link`、`streaming_mode: stream→segmented`、`media_mode: rich→link_summary`、`push_mode: push→pull`；每次降级写审计 `event_type=degradation`、`decision=degraded`，`detail` 含 `degraded:<capability>:<from>-><to>`；推送不可用（`push=false` 或连接写失败）时出站消息进入会话拉取队列（`subscription.pull` / `GET /hub/v1/notifications`）并写 `push_mode` 审计；语义不降级（身份、审批绑定、敏感度裁剪、写操作审批在任意客户端形态成立）。
- **错误码与 HTTP 映射**：北向错误体 `{error, code, message, http_status, retryable, retry_after_ms?, approval?}`，`ERR_CN_AUTH_INVALID=401`、`ERR_CN_FORBIDDEN/APPROVAL_FORBIDDEN/TAKEOVER_FORBIDDEN=403`、`ERR_CN_TASK_NOT_FOUND/NOT_FOUND=404`、`ERR_CN_APPROVAL_NOT_PENDING/APPROVAL_ARGS_MISMATCH/IDEMPOTENCY_CONFLICT/CANCEL_NOT_ALLOWED/CONFLICT/ESTREAM_GAP=409`、`ERR_CN_PAYLOAD_TOO_LARGE=413`、`ERR_CN_RATE_LIMITED/SUBSCRIPTION_LIMIT=429`、`ERR_CN_STREAM_UNAVAILABLE/MODEL_UNAVAILABLE=503`、`ERR_CN_UNSUPPORTED_TYPE/ATTACHMENT_INVALID/APPROVAL_REASON_REQUIRED=400`、`ERR_CN_INTERNAL=500`；字面码与详表见 `docs/design/system-design.md` §8.9（ERR-CN-01..21）。
- **控制面收缩**：用户侧审批/急停/取消/接管/查询统一走北向；`core/control` 保留本机运维/调试端点并继续受 MS-05 回环 + admin token/mTLS + 角色约束。详见 `docs/design/system-design.md` §2.6/§3.3/§3.6/§6.2.6/§8.3/§8.9、CTR-N-01..08、CTR-M-06、MOD-25/26、DEC-17/48..53 与 DEV-19。

## 17. MS-07 控制台与人工接管补充（`hub.v1` / 南向关系）

- **南向 `tp.v1` 仍无字段号变更**：`touchpoint.proto` / `PROTOCOL.md` §1–15 语义冻结；MS-07 新增的是星核编排/治理行为（工作流 `takeover` 信号、接管阻断、域急停范围）与北向控制台查询/静态托管，不改变 PEP/命令/回执/审批凭证校验语义；`Receipt`/`Command`/`Approval*` 字段不变。
- **控制台静态应用与安全头（DEC-54）**：`web/console/{index.html,app.js,styles.css}` 自包含零外网资源、可离线 `file://` 打开、无 inline script/style/style 属性；`northbound/adapters/console` 在 `/console/` 仅托管上述三文件并输出 `Content-Security-Policy: default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self' ws: wss:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'` 与 `X-Content-Type-Options: nosniff`、`X-Frame-Options: DENY`、`Referrer-Policy: no-referrer`、`Permissions-Policy`、`Cache-Control: no-store`；路径穿越/非白名单文件 404；配置 `console_dir`（默认 `web/console`）。控制台只经北向 REST/WS，不直连 DB/Temporal。
- **认证、会话与权限（DEC-54/59）**：登录复用 `client.hello`（IdP token 经 `shared/identity` 校验、能力协商），`server.welcome` 增 `permissions{estop_global, estop_local, takeover, replay, ops, approver}`（按 `security.control.roles` 与 `approvers` 计算）；令牌仅保存在页面内存；REST `401`、WS Close `4401` 或 `ERR_CN_AUTH_INVALID` 时清理会话并回登录页提示「会话已失效」；无权限按钮在界面禁用且服务端仍按 `403/404/409` 拒绝。
- **北向查询补充（DEC-55）**：`GET /hub/v1/events?after_seq&limit`（事件流字段 `seq/received_at_ms/source/cursor/touchpoint_id/event_type/priority/sensitivity/occurred_at_ms/replay/trimmed`；超敏感度上限仅元数据摘要 `trimmed=true`，不返回 `payload/event_id/dedup_key/trace_id/entity_id/schema_*`）；`GET /hub/v1/pipeline`（`funnel` 固定包含 `l1_entered/l1_passed/dropped_no_rule_match/dropped_threshold_not_met/dropped_storm_suppression/trigger_no_match/wakeup_quota_exceeded/triggered/estop_blocked/takeover_blocked`（缺省 0）、`consumers`、`acked_cursors`（**不兼容变更**：由 `source→cursor` 平坦 map 改为 `touchpoint_id→source→cursor` 嵌套 map，空 `touchpoint_id` 用空串键承载旧/核心作用域，避免含 `/` 的源名与空触点撞键；`web/console` 三个使用点仍按 `acked[k]` 以消费者名取值，触点 id 恰为消费者名时会渲染对象，属已知低危 UI 待办、本刀不改）、`backlog`、`credit`、`credit_action`、`connections`、`stats`、`cold_start`、`estop`）；`GET /hub/v1/receipts?task_id&limit`（`signature_valid/signature_status/args_digest/result_digest/idempotent_replay/idempotency_hit/reconcile_status/side_effect/reason` 等，按任务可见性与敏感度裁剪 `result_json`）；`GET /hub/v1/approvals[/{id}]` 对超 TTL 的 pending 返回有效 `status=expired`（不改存储，决策仍 409 并落 `expired`）；任务视图增 `takeover_active/takeover_reason/unknown_records`，`trimmed=true` 时移除 `manifest/manifest_id/manifest_hash` 与步骤 `params/plan_reason/expected_impact`。
- **手动接管与交还（DEC-56/57）**：`POST /hub/v1/takeover`（`scope=task|touchpoint,target,reason`）角色 `security.control.roles.takeover`；终态任务 `409 ERR_CN_CONFLICT`；`kv takeover:<scope>:<target>` + `TaskState.{taken_over,taken_over_by,taken_over_at_ms,takeover_paused}`；接管后 `Governance.TakeoverBlocking` 使 `prepareStep` 返回 `takeover_active`、触发器记 `takeover_blocked` 并审计，Temporal `SignalTakeover(active=true)` 使工作流进入 `EnterTakeoverPause`（审批信号排队、不自动执行；在途命令不中断按 §6.5 对账）；`POST /hub/v1/takeover/release` 清除标记并 `SignalTakeover(active=false)` 触发 `ExitTakeoverPause` 恢复；接管/交还写 `takeover` 审计（`taken_over/released/workflow_paused/workflow_resumed`，`detail` 含 `handoff_tasks/unclosed_steps/pending_approvals`）；响应与记录含 `HandoffView{scope,target,generated_at_ms,task_ids,situation,unclosed_steps,pending_approvals,operation_sheet,suggestions}`（态势/步骤参数按敏感度裁剪 `trimmed`）；`GET /hub/v1/takeover` 逐条 `canSeeTakeover`（本人/特权角色/可见任务/同 `owner_dept` 触点）过滤并以调用者身份重建裁剪 `HandoffView`，不直接回传持久化接管人视角；接管期间星核只提供信息、建议与操作单。
- **拒绝理由与审批交互（DEC-59/60）**：`approval.decision` / `POST /hub/v1/approvals/{id}/decision` 的 `decision=rejected` 必须携带非空白 `comment`，`core/hub.DecideApproval` 与 `governance.DecideApprovalAs` 双重校验，缺失返回 `400 ERR_CN_APPROVAL_REASON_REQUIRED` 且审批保持 `pending`、不写审批动作/审计；控制台在填写理由前禁用拒绝按钮。
- **急停范围（DEC-58）**：`POST /hub/v1/estop`/`/release` 支持 `scope=global|dept|touchpoint|task`；`dept` 目标为 `dept_id`，角色沿用 `estop_local`；`Governance.EstopBlockingDept` 接入治理与触发器（`estop_blocked` + 审计），无编排器收敛与 `NotifyEstop` 按 `TaskState.dept_id` 匹配；解除后恢复。
- **审计与 unknown（DEC-59）**：控制台审计页展示 `chain.valid=true/false` 与记录/哈希、支持事件类型/decision/task_id/关键字筛选；回执详情展示验签状态、args/result digest、幂等命中、对账状态；unknown 队列处置（`POST /hub/v1/unknown/resolve`，ops 角色）更新 `resolved_executed/resolved_not_executed` 并写审计，界面可跳转筛选后的审计记录；跨部门任务/回执 404、非审批人/非 ops/无接管角色 403、冲突 409。
- **对应契约/决定**：`docs/design/system-design.md` §6.2.5/§6.2.6/§8.3/§8.6/§8.8/§8.9/§10.5、CTR-N-01/02/04/08、CTR-M-06、CTR-D-01/04/07/08/13、MOD-25/26/27/36、DEV-19/20/36、DEC-54..60；错误码 `ERR_CN-01..21`（新增 `ERR_CN_APPROVAL_REASON_REQUIRED`）。

## 18. MS-08 态势最小模型与记忆补充（`hub.v1` / 南向关系）

- **南向 `tp.v1` 无字段变更**：`touchpoint.proto` 字段号与 §1–17 冻结语义不变；MS-08 不新增南向消息，只把 `consumer_situation` 消费的事件摘要投影为态势最小模型（六类对象）并把态势/记忆经北向 REST 提供给控制台与客户端。
- **态势最小模型（`core/situation`，MOD-28，CTR-D-10/DEC-12）**：六类对象 `System / Entity(State) / Anomaly / Edge / CapabilityMatrix`（另含人工修正 `CorrectionRecord`），每条带 `source / updated_at(ms) / confidence / sensitivity / ttl(ms) / ttl_at / stale`；事件增量更新为主（`ApplyEvent`/`ApplyBatch` 仅按白名单提取摘要字段，不保存 payload/明细；S2/S3 写入即裁剪为 `exists/health/anomaly_count`，label/owner/能力明细为空），定期对账为辅（`situation.sources[].ttl_ms`/`reconcile_interval_ms`，默认 15 分钟；`Maintain` 先 `MarkStale` 过期标 `stale=true`，`Reconcile` 按源快照修漂移 `drift_fixed`，权威源缺失标 stale）；写者仅态势服务（事件/对账/人工更正），人工更正 `Correct` 需 ops/domain_owner 角色、先写审计 `situation/corrected` 再向 `situation_corrections` 追加修正记录（不就地改旧记录，保留 `base_hash`），查询按最新修正合成有效视图并触发纠错情景记忆；对象键入库前做标识符校验（`config.IsSituationKey`：`source/event_id/entity_id/payload.system_id/entity_id/entity_ref/anomaly_id/from_ref/to_ref/type/edge_type/entity_type/dept_id`，≤128 rune、Unicode 字母数字含中文及 `-_.:/@|+`、禁空白/控制字符），非法键事件/记录跳过不生成对象、不进记忆引用，`Counts()["invalid_keys"]` 递增并写审计 `event_rejected_invalid_key`（detail 仅 `field=<name> invalid_identifier`）；`Correct` 校验目标键为合法标识符且 S0/S1 `reason` 仅走 `ValidateCredential` 凭证硬拒（S2/S3 仍脱敏不校验原文，DEC-75）。
- **态势查询与接口（CTR-M-06 / CTR-N-01，DEC-64）**：`GET /hub/v1/situation` 保留既有 `situation` 摘要 map（兼容 MS-06/07 订阅与控制台），新增结构化字段 `systems/entities/anomalies/edges/capabilities/ownership/entity_types/counts/anomaly_counts/stale_count/trimmed_count/revision/generated_at`；支持过滤 `system_id / entity_id / entity_type / anomaly_id / anomaly_status / edge_from / edge_to / edge_type / dependency=true / capabilities=true`；敏感度裁剪：超出调用者 `max_sensitivity` 的对象仅返回存在/健康/异常计数并 `trimmed=true`，S2/S3 明细（异常列表/边/能力）不出现在低权限视图或存储中；`POST /hub/v1/situation/correct`（`{kind,key?|system_id/entity_type/entity_id/anomaly_id/from_ref/to_ref/edge_type,changes{},reason}`），只接受白名单摘要字段（拒绝 `payload/detail/secret` 等），返回 `correction{correction_id,kind,key,changes,actor,dept_id,reason,created_at,audit_id,base_hash}`；`PollEvents` 在态势修订号变化时发 `situation` 主题摘要事件（`{structured:true,revision}`，不含记录内容与 counts）；控制台态势页接收后经已过滤的 `GET /hub/v1/situation` 取数（系统/归属、实体与状态、异常、依赖、能力矩阵，保留 S2/S3 摘要化展示）。
- **记忆服务（`core/memory`，MOD-29，DEC-01/02/12/15，CTR-D-14）**：三类记忆统一 `memories` 桶 + `memory_usage` 使用记录桶 + `memory_meta` 序号；记录字段 `kind(episodic/semantic/procedural) / scope(personal/dept/global) / dept_id / owner_subject / category / content_ref / summary / source_ref / source_task_id / refs[] / system_id / entity_id / tags[] / confidence / sensitivity / supersedes_id / valid_until / review_due_at / last_reviewed_at / reviewed_by / status(candidate/active/rejected/archived) / created_by / created_at / updated_at / archived_at / rejection_reason / digest`。情景记忆由任务终态（`FinalizeTask/FailTask/MarkUnknown/ResolveUnknown/取消/急停`）与人工更正自动幂等生成，**摘要只由固定模板与结构化字段（任务/更正/种类/状态/计数/时间/敏感度/已校验标识符/程序引用）拼成，不保存 `IntentSummary/Reason/ModelSummary`、审核意见、未校验键或不合格式的 SkillRef（仅存严格程序引用格式的 `skill=`，DEC-74/第七轮）**；`RecordTaskTerminal` 只保留严格 ASCII 标识符 refs（`task/approval/receipt/manifest/step`，`IsRefToken`）与计数；`skill=` 仅接受严格程序引用 `[touchpoint/]<id>@<version>#sha256:<64hex>`（`IsProgramRef`，不合格式省略且不让终态失败），Status/StepID/步骤状态非法记 `unknown` 或省略，ToolName/Outcome 不入库；`RecordCorrectionEvent` 固定模板不含 `key=`、refs 仅 `correction:<id>`（不再写 `situation:<kind>:<key>`），不存 Reason/Actor，Actor 非法记 `operator`、Kind 非已知枚举记 `unknown`；`Correct` 对 episodic 只写固定纠错模板（审计保留原因、`SourceTaskID` 须严格标识符）；`Refs/Tags` 仅严格标识符（`IsRefToken`/`IsMemoryRef`）；身份字段非严格标识符以稳定哈希 token 存储。语义记忆保留文本但收窄范围（`ValidateMemoryScope`）：仅允许类别 `system_catalog/ownership/relationship/terminology/reviewed_preference/reviewed_rule/conclusion_summary`，禁止操作流程/操作步骤/工具调用/工具 schema/参数模板/凭证/密钥/密码/API key/secret 等内容；`AddSemantic` 与 `Review approve` 两处硬拒并返回 `ErrOutOfScope`（北向 `400 ERR_CN_MEMORY_OUT_OF_SCOPE`，审计 `memory/rejected_out_of_scope`）；`Review` 的 `comment` 在写状态前经 `ValidateCredential` 拒绝并仅写审计（拒因不写记录）；默认 `candidate` 不参与检索/上下文装配，需 `Review(approve/refresh/reject)` 入库并复检范围与标签/Refs 标识符，规则入库 `admission=rule`+`rule_id` 仅限 `system_catalog/ownership/relationship/terminology/conclusion_summary`；`valid_until<=now` 不参与检索，`approve/refresh`（可带 `extend_ms`）续期生效；`Cleanup` 按 DEC-15 将到期未复核语义转 `archived` 并归档摘要、情景默认 180 天清理归档（配置 `retention.memory_episodic_days`/`memory_semantic_review_days`，`-1` 禁用）；程序记忆只接受 `[touchpoint/]id@version#sha256:<64hex>` 严格程序引用（不合格式 `ErrOutOfScope`）并拒绝 `body` 正文（`ErrOutOfScope`）；DEC-02 流程包 `FlowRegistry` 仅在进程内注册/解析引用（`flow_id/version/digest/source_url`），拒绝内联 `content/procedure/skill_md` 且不写入任何存储桶（落点独立于星核）；`Correct` 追加新记录（`supersedes_id=旧 id`、`source_task_id`、`source_ref=task:<source_task_id>`、`refs` 含新旧引用）并生成纠错情景记忆与审计 `memory/corrected`，不修改被取代记录；检索默认隐藏被取代记录（`include_superseded=true` 返回历史）并按 `scope`（personal 仅本人同部门、dept 仅同部门、global 全体）与 `max_sensitivity` 隔离；`RecordUsage` 只在 `memory_usage` 写 `usage_id/memory_id/kind/task_id/used_at`（不保存 Query/关键词原文或 cache_key），并进入 `Manifest.Context.memory_usage`。
- **记忆北向接口（CTR-M-06 / CTR-N-01/08，DEC-64）**：`GET /hub/v1/memories?kind&category&scope&keyword&system_id&entity_id&include_superseded&include_expired&limit`；`POST /hub/v1/memories/semantic`（`{category,summary,content_ref,scope,dept_id?,sensitivity,confidence?,valid_until?,source_ref?,source_task_id?,system_id?,entity_id?,tags?,rule_id?,admission?,owner_subject?}`）；`POST /hub/v1/memories/procedural`（`{ref,summary,scope,dept_id?,sensitivity,source_ref?,source_task_id?,tags?,body?(拒绝)}`）；`POST /hub/v1/memories/review`（`{memory_id,decision(approve/reject/refresh),comment?,extend_ms?}`）；`POST /hub/v1/memories/correct`（`{memory_id,summary?,content_ref?,category?,source_task_id?,source_ref?,reason?,sensitivity?,tags?}`）；`POST /hub/v1/memories/flows`（`{flow_id,version,digest,source_url?,signature?,content?/procedure?/skill_md?(拒绝)}`，ops/domain_owner；响应 `{flow_ref,registered:true,loaded_body:false,persisted:false}`）。错误码新增 `ERR_CN_MEMORY_OUT_OF_SCOPE=400`（ERR-CN-22）、`ERR_CN_MEMORY_FORBIDDEN=403`（ERR-CN-23）、`ERR_CN_MEMORY_NOT_FOUND=404`（ERR-CN-24）。
- **记忆接入上下文装配（`core/contextasm`，CTR-D-15，DEC-63）**：`PreparePlan` 规划前调用 `Assembler.Assemble(ctx, task_id, Caller{subject,dept_id,max_sensitivity,roles,scope}, Query{text,...})` 读取态势快照与授权记忆，将 `Bundle{cache_key, generated_at, situation_ref, situation_snapshot, memory_refs[], memory_usage[], evidence[], cache_hit?}` 写入 `Manifest.Context`（`manifest_hash` 覆盖，不写出/不返回查询原文；memory_usage 条目仅 `memory_id/kind/task_id/cache_key/used_at`，不含 `query`），证据含态势摘要 `sha256` 与每条记忆 `memory_id/kind/scope/summary/content_ref/source_ref/digest/confidence/sensitivity`；共享缓存 key = `"sha256:"+hex(sha256(canonical{dept, subject, max_sensitivity, sorted(scope), sorted(roles), normalized_query}))`，同键复用缓存但每次装配仍按 `task_id` 写 `memory_usage` 与该任务 Manifest 使用记录；查询词只在内存用于检索与缓存 key 哈希，不写入记忆桶或 Bundle；跨部门/个人/超敏感度条目不进入检索结果与 Manifest（`TestMS08ContextAssemblyManifestIsolationAndCache` 核对）。
- **第二轮返工补充（DEC-65..68）**：①态势按部门隔离——`dept_id` 为空视为全局/未归属对象（对所有调用者可见但按敏感度裁剪），带部门归属的对象仅同部门调用者可见，特权角色不绕过；实体/异常/边按系统或引用解析部门，S2/S3 以 `dept_hash` 保留归属标记、以 `ref_hash`/哈希边键替代明文引用；`entity_types` 仅来自可见 S0/S1 实体，`anomaly_counts` 仅统计部门与敏感度均通过的 S0/S1 记录，裁剪实体清空 `entity_type`；S2/S3 系统/能力清 `dept_id/owner/access_levels/能力明细` 与 `touchpoint_id`，S1 事件嵌套 `state` 仅合并白名单键；人工更正按敏感度裁剪后落 `situation_corrections`（S2/S3 丢弃 `label` 与 state 非摘要键），`sensitivity` 变更须合法且不超过调用者 ceiling，纠错时间单调递增且仅严格新于基线生效。②记忆 `Review`/`Correct` 以真实调用者 ceiling/作用域取记录并校验敏感度，`Correct` 禁止修改敏感度；范围校验由 `ValidateMemoryScope` 在 `AddSemantic`/`Review approve`/`Correct`/`AddProcedural` 执行（第六轮 DEC-74 收窄，不再用于用户入口），经 NFKC/空白与分隔符归一化后校验步骤序列、工具调用与凭证模式，`Review approve/refresh` 重新校验；内容分类无法保证拦住所有改写/语义变体，语义候选默认人工审核为第二道防线。③上下文缓存 key 纳入态势/记忆修订号并对 `dept/subject` 大小写不折叠，条目过期取 min(30s, 最早 `ttl_at`, 最早 `valid_until`)，未知敏感度 fail-closed。④`ListTakeovers` 事务外执行可见性判断与交接重建，避免并发写扩容下的嵌套读死锁。
- **第三轮返工补充（DEC-69..71）**：①态势 `Correct` 先做目标可见性（同部门或全局、目标原敏感度≤调用者上限）否则 403；禁止经纠错改 `sensitivity/dept_id`（重分类/转移归属为待办）；S2/S3 纠错记录 `actor/dept_id/reason` 与审计 detail reason 脱敏；对账继承既有 `dept_hash/ref_hash/active`；实体/系统 `anomaly_count` 仅统计调用者可见异常；裁剪行保留 `ttl_at` 供缓存到期；`situation` 订阅只推 `{structured,revision}` 提示不推内容/counts，北向 legacy 事件按部门+敏感度过滤，`allowedForCeiling` 未知 required 按 S3、未知 ceiling 按 S0，token 非法 `max_sensitivity` 规范为 S0；`dept_hash/ref_hash` 无盐 sha256 可字典反推为已声明残余局限。②记忆 `Review`/`Correct` dept/global 需特权角色、personal 仅本人，rejected 不可经纠错重新激活；范围校验（`ValidateMemoryScope`，第六轮 DEC-74 起仅用于语义/程序知识条目及其批准/纠错的输入字段）做去零宽+NFKC+压缩归一化并对原串/空格串/压缩串同时匹配，保留常见编号/拆字/凭据等模式，残余局限（base64、同形字、中文隐语、有限命令清单、误伤只影响知识条目录入）如实声明；`RecordCorrectionEvent`/`RecordTaskTerminal` 现行行为见 DEC-74 结构性不变量（不再使用第四/五轮脱敏占位或入口操作类硬拒）。
- **第四/五轮返工补充（DEC-72/73，已被第六轮 DEC-74 取代）**：第四轮曾对用户入口做 DEC-01 硬拒并扩展常见写法；第五轮曾对内部 `RecordTaskTerminal` 自由文本命中字段替换 `[redacted: content policy]` 并写审计 `episodic_content_redacted`，对 `hub.EngageEstop`/`control` 管理面取消急停/`Orchestrator.RequestCancel`/`NotifyEstop` reason 做入口拦截。第六轮裁定取消这些做法与要求（`TestR3EpisodicBoundary` 不再要求），改为下条结构性不变量与策略拆分。
- **第六轮返工补充（DEC-74/75/76）**：①情景记忆不保存自由文本：任务终态/纠错情景摘要只由固定模板与结构化字段（任务/更正/种类/状态/计数/时间/敏感度/已校验标识符/程序引用）拼成，不存 `IntentSummary/Reason/ModelSummary`、审核意见、未校验键与不合格式的 SkillRef（仅存严格程序引用格式的 `skill=`）；`RecordTaskTerminal` 只保留合法标识符 refs（`task/approval/receipt/manifest/step`）与计数；`RecordCorrectionEvent` 固定模板不存 Reason/Actor，非法 Key 不进 summary/refs；`Review` comment 先经 `ValidateCredential` 拒绝并仅写审计、`RejectedReason` 置空；`Correct` 对 episodic 只写固定纠错模板（审计保留原因）；`Refs/Tags` 仅合法标识符（`IsRefToken/IsRefValue`）。②策略拆分为两个判定：`config.ValidateCredential` 只做高精度凭证硬拒（PEM/SSH 私钥、口令/令牌/密钥、Bearer、URL 内嵌认证、query token、JWT、常见平台令牌），用于 `hub.SubmitIntent`/`CancelTask`/`EngageEstop`、`control` 取消/急停、`Orchestrator.StartTask`/`RequestCancel`/`NotifyEstop`、`StateStore.CreateTask`、`situation.Correct` S0/S1 reason、`Review` comment、漏斗/配置 `intent_template`；操作/流程/命令类不再在用户入口拦截。`config.ValidateMemoryScope` 只做语义/程序记忆知识范围判定（`AddSemantic`/`Review approve`/`Correct`/`AddProcedural` 两处硬拒），移除高误伤规则（工具名后任意词、点/下划线标识符、裸 `调用`、先…再中文、`next step`、`步骤 N`、`P1、P2` 等）。③语义记忆保留文本，候选 `candidate` 不检索/装配、`Review approve` 生效并复检范围与标签/Refs 标识符；`Review`/`Correct` 的凭证/范围错误返回对应错误且不写状态。④态势对象键入库前做标识符校验（`IsSituationKey`：≤128 rune、Unicode 字母数字含中文及 `-_.:/@|+`、禁空白/控制字符），覆盖 source/event_id/entity_id/payload.system_id/entity_id/entity_ref/anomaly_id/from_ref/to_ref/type/edge_type/entity_type/dept_id，非法键事件/记录跳过不生成对象、不进记忆引用，计数 `Counts()["invalid_keys"]` 并写审计 `event_rejected_invalid_key`（detail 不含原文）。⑤残余逐项：base64/Unicode 同形字/中文隐语/非固定同义表达不拦截；`and then` 连接词放行；命令/工具清单有限类，未列名二进制或普通名词参数 `ambiguousCommandToken` 可能绕过（仅影响知识条目录入）；合法标识符/结构化元数据（TaskID/Status/StepID/ToolName/ApprovalIDs/ReceiptIDs/ManifestID、步骤摘要）不按自由文本评分；直接内部 `FailTask` 的 `TaskState.Reason`/审计 detail 仍可能含原文；`Review` comment 凭证拒绝且只留审计；S2/S3 态势纠错 reason 脱敏不校验原文；`dept_hash/ref_hash` 无盐 sha256 可字典反推；源快照显式 `DeptID` 按快照归属；同部门 legacy 事件原样转发；语义候选人工审核为第二道防线（误伤只影响知识条目录入）；运行时 payload 插入模板仅 StartTask 凭证硬拒。
- **第七轮返工补充（DEC-74..76 口径细化）**：①程序引用封闭格式 `[touchpoint/]<id>@<version>#sha256:<64hex>`（ASCII 段 touchpoint/id ≤64、version ≤32、digest 固定 64 位小写 hex、总长 ≤256；`IsProgramRef`）：情景 `skill=` 不合格式省略且终态记录照常生成，`AddProcedural` 不合格式返回 `ErrOutOfScope`；合法引用 `flow-r3@1.0.0#sha256:<64hex>`、`tp-b/alert-triage@0.9.0#sha256:<64hex>` 接受。②情景外部字段：`RecordTaskTerminal` 的 TaskID/DeptID/Manifest/Approval/Receipt/Status/StepID 使用严格 ASCII 标识符（`IsRefToken`），非法状态/步骤状态记 `unknown`、非法 StepID 省略、ToolName/Outcome 不入库；`RecordCorrectionEvent` 不写 `key=`/`situation:<kind>:<key>`，refs 仅 `correction:<id>`，Actor 非法记 `operator`、Kind 非枚举记 `unknown`；`Correct` 的 `SourceTaskID` 须严格标识符；`Refs/Tags` 严格 ASCII；身份字段非严格标识符以稳定哈希 token 存储。③`memory_usage` 不保存 Query/关键词原文或 cache_key，仅 `usage_id/memory_id/kind/task_id/used_at`；查询词只在内存用于检索与缓存 key 哈希；Bundle/MemoryUsage 回显不含查询原文；纯记忆 bbolt 文件多路径攻击标记字节扫描为 0。④允许中文的标识符规则（`IsSituationKey`）仅用于态势库，记忆层统一严格 ASCII；残余：程序引用 digest 由触点清单外部提供、格式外一律省略或拒绝，Review comment 仅审计，任务库/审计/态势库原文不在记忆库。
- **存储与保留（TBL 映射）**：bbolt 等价桶新增 `systems/situation_entities(+situation_entity_idx)/situation_anomalies/situation_edges(+situation_edge_rev)/situation_capabilities/situation_corrections/situation_meta/memories/memory_usage/memory_meta`（TBL-C-19..28，对应生产表 TBL-P-12..16/21/22；流程包 TBL-P-23 不落星核）；`RetentionStats` 增 `memories_archived`；`GET /hub/v1/audit` 可核对 `situation/corrected`、`situation/event_rejected_invalid_key`、`memory/*` 记录。详见 `docs/design/system-design.md` §2.8/§3.3/§7.2/§7.6/§7.8/§8.3/§8.6/§8.8/§8.9/§10、CTR-D-10/14/15、CTR-M-06/10/11、DEC-61..76。验收性能基准（10 万实体/1 万事件更新）见 `var/ms08-evidence/acceptance-report.md`。

## 19. R-03 可选元数据字段补充（`tp.v1` 兼容增量）

- **只增不改**：`ToolContract.tool_version`(13)/`tags`(14)、`SkillIndex.category`(12)/`tags`(13)/`triggers`(14)、`SkillSummary.category`(18)/`tags`(19)/`triggers`(20) 均为新字段号，经现有 proto 核对未占用；不复用旧号、不改旧字段与旧枚举（`SideEffect` 0..3 不变）；旧端忽略未知字段，旧端/旧清单/旧 skill 包不发送这些字段时行为与现在完全一致（缺省即旧行为，无需开关）。
- **填装与透传**：触点 `tool_contracts[name]` 可选 `tool_version`/`tags` 写入 `ToolContract`（缺省为空不声明）；skill 包 `manifest.json` 可选 `category`/`tags`/`triggers` 加载进 `SkillIndex` 并能经 `DescribeSkill` 在 `SkillSummary` 回显（历史版本同源读取）；星核 `registry.ValidateManifest` 校验并保留这些字段，运行时注册（内存/Redis）登记与查询（`FindTool`/`FindToolOn`/`FindSkill`）保留它们，`SkillBoundTools` 与 D35 强绑定不变。
- **格式校验（Q27 定稿）**：`tool_version` 非空须为 SemVer 2.0.0（`MAJOR.MINOR.PATCH[-prerelease][+build]`，ASCII ≤64 字符）；`category` 为安全标识（1–64 个 Unicode 字符，首字符字母/数字，其余字母/数字或 `._:-`）；`tags`/`triggers` 每项为安全标识且最多 32 项；空字符串/空数组表示未声明。触点配置校验与 skill 包加载、星核注册校验对非法值 fail-closed 拒绝（不注册/不加载）；缺省不报错。
- **不参与匹配与准入**：`qualified_id` 仅为展示派生串 `<touchpoint_id>/<mcp_server>/<tool_name>`（`core/registry.QualifiedToolID`，空段省略），不落 proto 字段，不参与工具/skill 匹配、权限/敏感度/审批/PEP 或准入；`tool_version`/`tags`/`category` 不改变工具查找与 `bound_tools` 绑定；`triggers` 只是意图关键词元数据，**不是**事件触发策略（`TriggerPolicy`/`TriggerPolicyUpdate`），不参与事件漏斗、触发与触发器匹配。
- **签名与摘要**：`manifest_version`、`CapabilityManifest.signature`、`SkillSummary.touchpoint_signature` 沿用清空签名字段后的确定性 protobuf 编码，新字段非空时自动纳入签名/版本摘要；`ToolSchemaDigest` 与 `SkillDocument` 结构不变；旧字段零值不落盘（wire）因而不改变旧清单的摘要/签名与既有测试。旧→新（不带新字段的旧清单/旧摘要可被新端解码、验签与注册且新字段为零）、新→旧（带新字段的消息可被只含旧字段的旧端解码并忽略未知字段）由 `tests/protocol_metadata_compat_test.go` 断言。
