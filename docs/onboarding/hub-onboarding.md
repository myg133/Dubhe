# 星门接入手册（StarGate Onboarding Manual）

> 自动生成自系统设计（SD）§3.3.1、§8.3、§8.5、§8.9；请勿手工编辑，SD 变更后由 design-gen 重新生成。
> 机器可读版本（JSON）：`/hub/v1/docs/hub-onboarding.json`
> 发现入口：`GET /`（公开 JSON 发现索引，无需认证）与 `GET /.well-known/agent-card.json` 的 `docs_url` 字段。以下路径均相对于网关 origin（`<gateway-origin>`）；WebSocket 用 `wss://`，REST 用 `https://`（显式回环开发场景可用明文）。
> 最小可复制示例见 §12，根级兼容别名见 §13。

## 1. 网关身份与版本

| 项 | 值 |
| --- | --- |
| 名称 | Agent OS Hub（星门 / 北向接入网关） |
| 协议版本 | `hub.v1` |
| WebSocket | `/hub/v1/ws`（JSON 文本帧；支持 wss/TLS） |
| REST 基址 | `/hub/v1` |
| Agent Card | `GET /.well-known/agent-card.json`（含 `docs_url`） |
| 接入手册 Markdown | `/hub/v1/docs/hub-onboarding.md` |
| 接入手册 JSON | `/hub/v1/docs/hub-onboarding.json` |
| 公开发现索引 | `GET /`（无需认证；返回 Agent Card、接入手册、控制台、healthz、A2A 的 URL 与一句话说明） |
| 传输安全 | HTTPS/WSS（TLS 1.2+，生产 TLS 1.3；显式回环可开发明文） |

## 2. 鉴权

### 2.1 生产（OIDC / OAuth 2.1）

客户端携带公司 IdP access token（OAuth 2.1/OIDC，hello payload `idp_token` 或 `Authorization: Bearer`）；服务端在 `client.hello`/REST 时校验 token 并**从令牌重建** `sub/dept_id/roles/scope/max_sensitivity/jti/act_chain`，不信任客户端声明的身份/角色；角色动作（急停/接管/取消/审批）复用 `security.control.roles` 与审批人资格规则；`server.welcome.permissions{estop_global, estop_local, takeover, replay, ops, approver}` 按同一策略与 `approvers` 计算。

- REST / JSON-RPC / 上传：`Authorization: Bearer <IdP access token>`
- WebSocket 首帧：`client.hello.payload.idp_token`（或握手 `Authorization: Bearer` 头）
- 身份声明：`sub`, `dept_id`, `roles`, `scope`, `max_sensitivity`, `jti`, `act_chain`（服务端校验令牌后从令牌重建，不信任客户端声明的身份/角色）
- 权限视图：`server.welcome.permissions{estop_global, estop_local, takeover, replay, ops, approver}`
- 失败：`ERR_CN_AUTH_INVALID`，401；WebSocket 首帧失败同时关闭连接（Close 4401）

### 2.2 当前开发态：本地 IdP 令牌铸造（仅 dev/本地部署）

仅 dev/本地部署；生产环境使用公司 OIDC/OAuth 2.1 IdP access token，不使用本方式

```bash
go run ./var/cabin1/tools/idp-mint.go -sub <subject> -dept <dept_id> -roles <roles_csv> -scope <scopes_csv> -max-sensitivity <S0-S3> -ttl <duration>
```

使用默认值的示例：

```bash
go run ./var/cabin1/tools/idp-mint.go -sub user/it-ops -dept it-ops -roles approver -scope "*" -max-sensitivity S1 -ttl 2h
```

| 参数 | 默认 | 说明 |
| --- | --- | --- |
| `-sub` | `user/it-ops` | 请求人/审批人主体标识 |
| `-dept` | `it-ops` | 部门标识 |
| `-roles` | `approver` | 逗号分隔的角色列表 |
| `-scope` | `*` | 逗号分隔的权限范围 |
| `-max-sensitivity` | `S1` | 最大敏感度（S0–S3） |
| `-ttl` | `2h` | 令牌有效期 |
| `-issuer` | `agentos-local-idp` | 令牌签发者，须与网关本地 IdP 配置一致 |
| `-kid` | `local-idp-1` | 本地签名密钥标识，须与网关配置一致 |
| `-init` | `false` | 仅确保本地签名密钥存在后退出，不输出令牌 |

命令标准输出即访问令牌：仅粘贴到 `Authorization: Bearer <token>` 或 `client.hello.idp_token`，不得写入代码、文档、日志或回复；本手册与生成物不含任何令牌值、密钥或密钥路径（`-key` 仅部署管理员使用，不在此列出）。

### 2.3 鉴权拒绝审计与取证（R-14）

北向 REST 与 WS 的 401/403 授权拒绝响应各写入 1 条签名审计记录（`event_type=auth`、`decision=denied`），`detail` 为固定 6 字段的结构化 JSON：`principal`、`dept_id`、`method`、`path`、`code`、`correlation_id`（不含错误 message、请求体、令牌、审批票据、查询串或任何客户端自由文本）；REST 的 `method` 为 HTTP 方法（非标准方法记为 `OTHER`），`path` 仅请求路径（去查询串，超 256 字符截断）；WS 的 `method` 为已知入站消息类型（未知记为 `unknown`），`path` 固定 `/hub/v1/ws`；401 未通过认证时 `principal`/`dept_id` 为空串；`correlation_id` 与响应 `X-Correlation-Id`/错误信封 `correlation_id` 同源（取得 trace id，超 128 字符截断）。覆盖全部北向 401/403（含 `ERR_CN_AUTH_INVALID`、`ERR_CN_FORBIDDEN`、`ERR_CN_APPROVAL_FORBIDDEN`、`ERR_CN_TAKEOVER_FORBIDDEN`、`ERR_CN_MEMORY_FORBIDDEN`）；409 状态冲突与 400/404/429/5xx 不纳入。审计链哈希算法与旧记录解码不变（仅新增 `auth` 事件类型）；写入按既有 `audit.failure_mode` 处置（默认 outbox 入队补写；block 模式返回错误不改变 401/403 响应与状态码）；取证入口：`GET /hub/v1/audit`（特权角色可见全部，请求人可见本人记录；响应含 `chain.valid/count/last_hash`），保留期沿用审计热保留与冷标记。

## 3. 原生协议（WSS `/hub/v1/ws`，`hub.v1`）

### 3.1 信封

`{v:"hub.v1", id, type, ts_ms, session_id, trace_id, correlation_id?, reply_to?, payload}`

- 每个请求/响应/事件带唯一 `id`
- `payload` 按 `type` 定义
- 首帧必须 `client.hello`
- 应答 `reply_to` 关联请求 `id`
- `correlation_id` 与 `trace_id` 同源
- 未认证/非 `client.hello` 首帧/非法版本/畸形帧 → `error` 后关闭连接（WS Close 4401/1008）；超过 `max_message_bytes` → `413 ERR_CN_PAYLOAD_TOO_LARGE` 后关闭（Close 1009）。

### 3.2 客户端 → 中枢

| 类型 | payload |
| --- | --- |
| `client.hello` | `{client_id, client_type(web/desktop/im/cli/ide/a2a/other), capabilities{streaming, approval_ui, rich_media, push, max_message_bytes, async}, locale, idp_token}` |
| `intent.submit` | `{text, attachments[{ref,name,digest}], context_refs[], idempotency_key, conversation_id?, task_hint?{skill_id,skill_version,touchpoint_id,model_tier,context,max_tool_calls,max_wall_time_ms}}` |
| `sensory.input` | `{ref, kind(clarification_answer/selection/upload/takeover_request), data}` |
| `approval.decision` | `{approval_id, args_digest, decision(approved/rejected), comment, idempotency_key, ticket?}` |
| `subscription.set` | `{topics[], filters}` |
| `subscription.pull` | `{since_seq, after_seq?}` |
| `task.cancel` | `{task_id, reason?}` |
| `takeover.request` | `{scope, target, reason}` |
| `takeover.release` | `{scope, target, reason}` |
| `estop.engage` | `{scope, target, reason}` |
| `estop.release` | `{scope, target, reason}` |

### 3.3 中枢 → 客户端

| 类型 | payload |
| --- | --- |
| `server.welcome` | `{session_id, server_time_ms, capabilities, server_capabilities, limits, degradations[], identity, permissions?}` |
| `task.accepted` | `{task_id, status, idempotency_key}` |
| `task.progress` | `{task_id, state, status, steps[{step_id, title, status, summary}], expected_completion_ms?, blocked_reason?}` |
| `approval.request` | `{approval_id, task_id, step_id, tool_name, risk, args_digest, summary, impact, rollback, required_approvals, expires_at_ms, ticket, out_of_band_url?}` |
| `approval.decided` | `{approval_id, task_id, status, args_digest, final, approvers, required_approvals}` |
| `task.terminal` | `{task_id, status, summary, artifacts[{name, ref, digest}], manifest_id?, manifest_hash?, audit_receipt?, error?}` |
| `notice.proactive` | `{notice_id, severity, title, body, refs[], actions[]}` |
| `subscription.updated` | `{subscription_id, topics, filters}` |
| `subscription.push` | `{topic, seq, data, sensitivity}` |
| `subscription.pull.result` | `{events[], next_seq, latest_seq}` |
| `task.cancel.accepted` | （无 payload 定义） |
| `takeover.accepted` | （无 payload 定义） |
| `estop.accepted` | （无 payload 定义） |
| `sensory.accepted` | （无 payload 定义） |
| `error` | `{code, error, message, http_status, retryable, retry_after_ms?, approval?, correlation_id?}` |

### 3.4 能力协商与降级

`client.hello.capabilities` 未声明项按最低能力处理（`streaming=false, approval_ui=false, rich_media=false, push=false, async=true`，`max_message_bytes` 缺省 65536 且不超过服务端上限）；每次降级在 `server.welcome.degradations[]` 返回 `{capability, from, to, reason}`；推送写失败另外追加 `push_mode:push->pull`（reason `write_failed`/`queue_full`）。**语义不降级**：请求人身份与权限、审批票据与 `args_digest` 绑定、敏感度裁剪、写操作默认审批在任何客户端形态下成立。降级映射：`approval_mode` ui→out_of_band_link、`streaming_mode` stream→segmented、`media_mode` rich→link_summary、`push_mode` push→pull。

### 3.5 审批绑定

`approval.decision` 必须回传 `approval_id + args_digest`；服务端用 IdP 身份校验审批人在允许角色内、非请求人本人；幂等键 `approval_id+approver_id`；不接受自由文本替代；无审批 UI 客户端收到带 `ticket` 的 `out_of_band_url`（`/hub/v1/oob/approval/{id}?ticket=...`，票据签名绑定 `approval_id+args_digest+expires_at`），由宿主页面 GET 渲染后以 Bearer 身份 POST 审批；审批人只要能力 `approval_ui=false` 即写 `approval_mode` 降级审计；R-05：审批人资格在 `approvers.allowed`/`approvers.roles` 之上按 `approvers.levels`（部门/域/工具/风险）多级解析（并集、默认等价旧规则，非请求人/不可逆双人/去重/拒绝必填理由/不可代签均不变），`approval.sla_ms` 非 0 时作为新审批有效截止时长（缺省沿用 `approvers.approval_ttl_ms`），超时后 pending 按有效状态 `expired` 处理且不执行

### 3.6 进度与幂等

`intent.submit` 以 `idempotency_key` 去重（同键同内容返回同一 `task_id`；同键不同内容 409 `ERR_CN_IDEMPOTENCY_CONFLICT`）；`task.progress` 按任务状态机映射；断线重连以 `task_id` 查询 `task.progress`/`task.terminal` 补状态；`intent.submit` 默认按 IdP 身份自动选择请求人权限/敏感度允许的已注册 skill，`task_hint.context` 作为事件上下文（不构造系统命令）

### 3.7 状态映射（A2A 兼容）

`received → submitted`；`planning/running/canceling → working`；`waiting_input/waiting_approval/waiting_budget → input-required`；`succeeded → completed`；`failed → failed`；`canceled → canceled`；`rejected → rejected`（v3 §4.3 表；`planning` 不单独对外暴露）

### 3.8 A2A 兼容（Agent Card + JSON-RPC）

- Agent Card：`GET /.well-known/agent-card.json（增量字段 docs_url 指向本手册）`
- JSON-RPC：`POST /hub/v1/a2a（别名 /a2a/v1）`
- 规则：Agent Card `GET /.well-known/agent-card.json`（单中枢；含 `name/description/url/version/capabilities{streaming,pushNotifications,stateTransitionHistory}/defaultInputModes/defaultOutputModes/skills/authentication/endpoints`；R-13 增可选 `docs_url` 指向接入手册，既有字段不变）；JSON-RPC `POST /hub/v1/a2a`（别名 `/a2a/v1`）：`SendMessage`、`SendStreamingMessage`（`text/event-stream` SSE `status-update`，`final` 标记）、`GetTask`、`ListTasks`；TaskState 映射：`received → submitted`，`planning/running/canceling → working`，`waiting_input/waiting_approval/waiting_budget → input-required`，`succeeded → completed`，`failed → failed`，`canceled → canceled`，`rejected → rejected`；Artifact 含 `metadata{manifest_id, manifest_hash, hash, audit_receipt}` 与 manifest part（不暴露内部资产与策略细节）；认证 `Authorization: Bearer <IdP token>`

### 3.9 关联 ID 兼容回显

REST 所有响应头 `X-Correlation-Id` 与现有 `X-Trace-Id`/`traceparent` trace id 同值；REST 错误体增加 `correlation_id`（=现有 `trace_id`，保留 `{error, code, message, http_status, retryable, retry_after_ms?, approval?}` 全部旧字段与 `ERR_CN_*` 错误码）；WS 响应信封增加 `correlation_id`（与信封 `trace_id` 同源，旧客户端忽略未知字段），WS `error` 信封 payload 亦带 `correlation_id`；不新造追踪链路、不新增错误码；请求/响应 `traceparent` 与 `X-Trace-Id` 行为不变

### 3.10 订阅推送

员工订阅 `funnel/tasks/approvals/audit/situation/notices`；按请求人权限/部门/敏感度裁剪（S2/S3 态势只给计数摘要 `trimmed=true`）；推送内容与 REST/WS 拉取一致；推送不可用（能力 `push=false`）或连接写失败时降级为拉取队列（`subscription.pull` / `GET /hub/v1/notifications`）并写 `push_mode` 降级审计

## 4. REST 端点表（`/hub/v1/*` 与 OOB）

所有 REST 响应带 `X-Correlation-Id`（与 `X-Trace-Id` 同值）。错误体：`{error, code, message, http_status, retryable, retry_after_ms?, approval?, correlation_id?}`；HTTP 状态映射 `401/403/404/409/413/429/503/400/500`。

| 方法 | 路径 | 鉴权 | 查询参数（SD 列出） | 类别 |
| --- | --- | --- | --- | --- |
| GET | `/` | 无（公开） | — | 发现入口 |
| POST | `/hub/v1/intents` | Bearer IdP token | — | REST 查询/动作 |
| GET | `/hub/v1/tasks/{id}` | Bearer IdP token | — | REST 查询/动作 |
| GET | `/hub/v1/tasks` | Bearer IdP token | — | REST 查询/动作 |
| POST | `/hub/v1/tasks/{id}/cancel` | Bearer IdP token | — | REST 查询/动作 |
| POST | `/hub/v1/tasks/{id}/input` | Bearer IdP token | — | REST 查询/动作 |
| GET | `/hub/v1/approvals/{id}` | Bearer IdP token | — | REST 查询/动作 |
| GET | `/hub/v1/approvals` | Bearer IdP token | — | REST 查询/动作 |
| POST | `/hub/v1/approvals/{id}/decision` | Bearer IdP token | — | REST 查询/动作 |
| POST | `/hub/v1/approvals/batch` | Bearer IdP token | — | REST 查询/动作 |
| GET | `/hub/v1/situation` | Bearer IdP token | system_id, entity_id, entity_type, anomaly_id, anomaly_status, edge_from, edge_to, edge_type, dependency, capabilities | REST 查询/动作 |
| GET | `/hub/v1/registry` | Bearer IdP token | — | REST 查询/动作 |
| GET | `/hub/v1/audit` | Bearer IdP token | — | REST 查询/动作 |
| GET | `/hub/v1/unknown` | Bearer IdP token | — | REST 查询/动作 |
| POST | `/hub/v1/unknown/resolve` | Bearer IdP token | — | REST 查询/动作 |
| POST | `/hub/v1/estop/release` | Bearer IdP token | — | REST 查询/动作 |
| POST | `/hub/v1/estop` | Bearer IdP token | — | REST 查询/动作 |
| GET | `/hub/v1/estop` | Bearer IdP token | — | REST 查询/动作 |
| POST | `/hub/v1/takeover/release` | Bearer IdP token | — | REST 查询/动作 |
| POST | `/hub/v1/takeover` | Bearer IdP token | — | REST 查询/动作 |
| GET | `/hub/v1/takeover` | Bearer IdP token | — | REST 查询/动作 |
| GET | `/hub/v1/notifications` | Bearer IdP token | — | REST 查询/动作 |
| GET | `/hub/v1/oob/approval/{id}` | 无 Bearer；`ticket` 查询参数 | — | REST 查询/动作 |
| POST | `/hub/v1/oob/approval/{id}` | Bearer IdP token + `ticket` + `args_digest` | — | REST 查询/动作 |
| POST | `/hub/v1/a2a` | Bearer IdP token | — | REST 查询/动作 |
| POST | `/hub/v1/adapters/im/webhook` | Bearer（IM 适配器令牌） | — | REST 查询/动作 |
| GET | `/hub/v1/events` | Bearer IdP token | after_seq, limit | 控制台补充（MS-07） |
| GET | `/hub/v1/pipeline` | Bearer IdP token | — | 控制台补充（MS-07） |
| GET | `/hub/v1/receipts` | Bearer IdP token | task_id, limit | 控制台补充（MS-07） |
| POST | `/hub/v1/situation/correct` | Bearer IdP token | — | MS-08 态势/记忆 |
| GET | `/hub/v1/memories` | Bearer IdP token | kind, category, scope, keyword, system_id, entity_id, include_superseded, include_expired, limit | MS-08 态势/记忆 |
| POST | `/hub/v1/memories/semantic` | Bearer IdP token | — | MS-08 态势/记忆 |
| POST | `/hub/v1/memories/procedural` | Bearer IdP token | — | MS-08 态势/记忆 |
| POST | `/hub/v1/memories/review` | Bearer IdP token | — | MS-08 态势/记忆 |
| POST | `/hub/v1/memories/correct` | Bearer IdP token | — | MS-08 态势/记忆 |
| POST | `/hub/v1/memories/flows` | Bearer IdP token | — | MS-08 态势/记忆 |
| GET | `/hub/v1/capabilities` | Bearer IdP token | q, type=skill\|tool | R-04 兼容增强 |
| GET | `/hub/v1/docs/hub-onboarding.md` | 无（公开） | — | R-13 服务式接入手册 |
| GET | `/hub/v1/docs/hub-onboarding.json` | 无（公开） | — | R-13 服务式接入手册 |
| POST | `/hub/v1/uploads` | Bearer IdP token | — | 基础端点 |
| GET | `/hub/v1/healthz` | 无（公开） | — | 基础端点 |
| GET | `/.well-known/agent-card.json` | 无（公开） | — | 基础端点 |

说明：`POST /hub/v1/intents` 等价于 `intent.submit`；`POST /hub/v1/tasks/{id}/cancel` 等价于 `task.cancel`；`POST /hub/v1/tasks/{id}/input` 等价于 `sensory.input`（用于 `waiting_input` 任务续接）；`POST /hub/v1/approvals/{id}/decision` 等价于 `approval.decision`；`POST /hub/v1/approvals/batch` 为批量审批（仅合格审批人可用）；OOB 页面 `GET` 用 `ticket` 渲染，`POST` 需 Bearer + `ticket` + `args_digest`。

`POST /hub/v1/tasks/{id}/input`（Bearer IdP token；请求体 `{kind, data}`，任务 ID 取自路径并作为 `ref`，请求体若带 `ref` 以路径为准；`kind` 合法枚举：`clarification_answer`、`selection`、`upload`、`takeover_request`；`clarification_answer`/`selection` 从 `data` 字符串或 `data.text` 取文本；`upload`/`takeover_request` 与 WS `sensory.input` 同规则）；成功返回 HTTP 200 `{"ref":"<task_id>","kind":"<kind>","status":"accepted"}`（与 WS `sensory.accepted` 载荷同形）；`kind` 非法/缺失 → 400 `ERR_CN_UNSUPPORTED_TYPE`；任务不存在 → 404 `ERR_CN_TASK_NOT_FOUND`；非请求人且无 ops 角色 → 403 `ERR_CN_FORBIDDEN`；`takeover_request` 无 takeover 角色 → 403 `ERR_CN_TAKEOVER_FORBIDDEN`；输入信号不可用 → 503 `ERR_CN_STREAM_UNAVAILABLE`。用于 `waiting_input` 任务续接：成功写入 `intent/sensory_input` 审计并向工作流发送用户输入信号，工作流以新 run 重新规划（与 WS `sensory.input` 完全等价，无独立幂等键）；根级别名 `/tasks/{id}/input` 等价。

## 5. 错误码表（`ERR_CN_*`）

| ID | 码 | HTTP | 说明 | 可重试 |
| --- | --- | --- | --- | --- |
| ERR-CN-01 | `ERR_CN_AUTH_INVALID` | 401 | IdP 令牌缺失/失效/签名无效/过期/issuer/audience 不符/未配置 verifier（hello/REST/A2A/IM webhook token 校验）；WS 首帧非 `client.hello` 同样返回本码并关闭（Close 4401）；OOB 页面缺 ticket 也返回 401 | 刷新令牌后 |
| ERR-CN-02 | `ERR_CN_FORBIDDEN` | 403 | 请求人权限不足（`intent.submit` 无可用 skill/scope/敏感度不足；非请求人且无 ops 角色取消任务；急停角色不足；unknown 处置非 ops；A2A/IM 访问受限） | 否 |
| ERR-CN-03 | `ERR_CN_TASK_NOT_FOUND` | 404 | 任务不存在或无权查看（QueryTask/ListTasks 不可见、CancelTask 不存在/不可见、接管任务不存在） | 否 |
| ERR-CN-04 | `ERR_CN_APPROVAL_NOT_PENDING` | 409 | 审批非 pending（已批/已拒/过期/取消）；响应附 `approval.status`（含读取视图有效 `expired`）便于客户端/控制台刷新并在卡片保留冲突提示 | 否 |
| ERR-CN-05 | `ERR_CN_APPROVAL_ARGS_MISMATCH` | 409 | 审批决定回传 `args_digest` 缺失或与审批记录不符（含 OOB POST 携带错误摘要）；控制台卡片显示参数摘要冲突并刷新 | 否（需重新发起审批） |
| ERR-CN-06 | `ERR_CN_APPROVAL_FORBIDDEN` | 403 | 审批人无资格/为请求人本人/pending 中重复审批人/无效或过期审批票据；控制台界面同时禁用不可用审批按钮，服务端仍拒绝 | 否 |
| ERR-CN-07 | `ERR_CN_IDEMPOTENCY_CONFLICT` | 409 | 同 `(sub, idempotency_key)` 不同请求内容（`intent.submit`/REST/A2A）；控制台提交审批使用唯一幂等键 | 否 |
| ERR-CN-08 | `ERR_CN_RATE_LIMITED` | 429 | 部门/用户/事件源限流或唤醒配额超限（响应带 `retry_after_ms` 与 `Retry-After`） | 按 retry_after |
| ERR-CN-09 | `ERR_CN_UNSUPPORTED_TYPE` | 400 | 未知消息类型/信封版本/字段不合法/非法 JSON/参数缺失/decision 非 approved\|rejected/estop 或 takeover scope 非法/释放未触发急停/控制台固定静态文件名之外路径 404 或参数非法 | 否 |
| ERR-CN-10 | `ERR_CN_PAYLOAD_TOO_LARGE` | 413 | 超出 `max_message_bytes`（REST JSON body、WS 文本帧；WS 返回本码后 Close 1009）或上传超过 `max_upload_bytes` | 否 |
| ERR-CN-11 | `ERR_CN_STREAM_UNAVAILABLE` | 503 | 任务编排/启动器/模型/信号不可用（`Temporal` 启动失败、无注册 skill、SensoryInput 无信号通道、取消不可用） | 是（退避） |
| ERR-CN-12 | `ERR_CN_INTERNAL` | 500 | 网关/服务内部错误（存储、签名、序列化等） | 可重试 |
| ERR-CN-13 | `ERR_CN_TAKEOVER_FORBIDDEN` | 403 | 无接管权限（IdP roles 不匹配 `security.control.roles.takeover`）；控制台接管/交还按钮按 `welcome.permissions.takeover` 禁用且服务端仍拒绝 | 否 |
| ERR-CN-14 | `ERR_CN_CANCEL_NOT_ALLOWED` | 409 | 任务终态/不可取消 | 否 |
| ERR-CN-15 | `ERR_CN_ATTACHMENT_INVALID` | 400 | 附件引用不存在/摘要不符/上传为空/base64 或 JSON 非法 | 否 |
| ERR-CN-16 | `ERR_CN_NOT_FOUND` | 404 | 资源不存在（非任务：审批、技能、路由、OOB 审批、未激活接管释放、会话） | 否 |
| ERR-CN-17 | `ERR_CN_CONFLICT` | 409 | 状态冲突（ResolveUnknown 已用不同结论处置、并发冲突、终态任务接管） | 否 |
| ERR-CN-18 | `ERR_CN_ESTREAM_GAP` | 409 | 事件流游标缺口，客户端需全量刷新（保留；当前订阅基于内存序号 + 轮询） | 可重试（全量） |
| ERR-CN-19 | `ERR_CN_SUBSCRIPTION_LIMIT` | 429 | 订阅数超限（默认每会话 4，`max_subscriptions` 可配；相同 topics+filters 幂等不占新槽） | 否 |
| ERR-CN-20 | `ERR_CN_MODEL_UNAVAILABLE` | 503 | anspire 不可用/限流透传（定义保留；首版 mock 推理不触发，MS-09 接入 anspire 后启用） | 是 |
| ERR-CN-21 | `ERR_CN_APPROVAL_REASON_REQUIRED` | 400 | 拒绝审批缺少理由或理由仅空白（`decision=rejected` 且 `comment` trim 为空）：服务端双重校验并返回本码，审批保持 `pending`、不写审批动作/审计；控制台在填写理由前禁用拒绝按钮 | 否 |
| ERR-CN-22 | `ERR_CN_MEMORY_OUT_OF_SCOPE` | 400 | 语义记忆超出 DEC-01 收窄范围（非允许类别，或内容含操作流程/工具调用/工具 schema/凭证/密钥类标记）或程序记忆携带正文、流程包注册携带内联正文（MS-08）；拒绝不落库 | 否 |
| ERR-CN-23 | `ERR_CN_MEMORY_FORBIDDEN` | 403 | 记忆条目不满足作用域（个人/部门/全局）或敏感度上限（跨部门/他人个人/超上限不返回），或无审核/更正权限（MS-08） | 否 |
| ERR-CN-24 | `ERR_CN_MEMORY_NOT_FOUND` | 404 | 记忆条目不存在或不可见（MS-08） | 否 |

## 6. 事件续传（`after_seq` / `Last-Event-ID`）

`GET /hub/v1/events?after_seq&limit` 在未提供 `after_seq` 时接受 `Last-Event-ID` 请求头作为等价游标（取值为现有事件 `seq`；查询参数优先），返回与 `after_seq` 相同的 `{events, count, latest_seq, after_seq}` 且沿用既有敏感度/可见性裁剪与 `seq` 单调语义；`GET /hub/v1/notifications?since_seq=&session_id=` 接受 `since_seq`/`after_seq` 查询或 `Last-Event-ID` 请求头（顺序一致）；WS `subscription.pull{since_seq}` 接受可选别名 `after_seq`，继续使用现有 `seq` 游标；不新增事件类型或 SSE 通道，不改事件语义/裁剪

- 失败语义：非整数游标（`after_seq`/`Last-Event-ID`/`since_seq`）→ 400 `ERR_CN_UNSUPPORTED_TYPE`；`after_seq<0` 按现有语义截为 0；未认证 401 `ERR_CN_AUTH_INVALID`；旧客户端不传 `Last-Event-ID`/`after_seq` 行为不变

调用方式（摘要）：

- 轮询：`GET /hub/v1/events?after_seq=<seq>&limit=<n>`；不传 `after_seq` 时可带 `Last-Event-ID: <seq>` 请求头（查询参数优先）。
- 通知：`GET /hub/v1/notifications?since_seq=<seq>`（或 `after_seq` / `Last-Event-ID`），与 WS `subscription.pull{since_seq}` 等价。
- 游标为非负整数事件 `seq`，单调递增；非整数游标返回 `400 ERR_CN_UNSUPPORTED_TYPE`。

## 7. capabilities 目录用法（`/hub/v1/capabilities`，按身份裁剪）

`GET /hub/v1/capabilities?q=&type=skill|tool`（仅 GET，认证与信任边界同 `GET /hub/v1/registry`，无效令牌 401）；返回 `{generated_at_ms, type?, q?, capabilities[{touchpoint_id, owner_dept, skills[], tools[]}], counts{touchpoints, skills, tools, trimmed_skills, trimmed_tools}, read_only:true, source:"runtime_registry"}`；仅读运行时注册（内存/Redis 易失）当前 `connected=true` 触点与当前版本索引，不含 `history_versions`/`SKILL.md` 正文/历史 skill 包；裁剪规则：①请求人 `scope` 必须满足权限校验（无权限项不出现、不计入计数）；②触点 `owner_dept` 须等于请求人 `dept_id` 或请求人具备特权角色（`platform_ops/oncall/security_oncall/domain_owner`/`security.control.roles.ops`），否则整触点不出现；③敏感度超过请求人 `max_sensitivity` 的项仅返回名称/存在摘要 `{skill_id, name, version, sensitivity, trimmed:true}` 或 `{name, sensitivity, trimmed:true}` 并计入 `trimmed_skills/trimmed_tools`；完整 skill 字段 `{skill_id, name, version, purpose, system, permissions, sensitivity, bound_mcp_server, bound_tools, digest}`（可选 `category/tags/triggers`），完整 tool 字段 `{name, description, side_effect, sensitivity, permissions, idempotent, rollback, input_schema}`（可选 `tool_version/tags/compensation_tool`）；`q` 对未裁剪项的 id/name/purpose/system/bound_tools/description 等做大小写不敏感子串过滤（裁剪项仅匹配 id/name）；`type=skill|tool` 仅返回对应段

- 失败语义：未认证 401 `ERR_CN_AUTH_INVALID`；`type` 非空且非 `skill`/`tool` → 400 `ERR_CN_UNSUPPORTED_TYPE`；能力目录后端不可用 → 404 `ERR_CN_NOT_FOUND`；仅只读、不写审计、不落库、不参与准入，不改变 `GET /hub/v1/registry` 旧语义
- 幂等性：只读幂等；无持久化状态
- 调用方式（摘要）：`GET /hub/v1/capabilities?q=<关键字>&type=skill|tool`（仅 GET，Bearer IdP token）；返回只读运行时目录，按请求人 `scope`、部门与 `max_sensitivity` 裁剪，超敏感度项以 `trimmed:true` 只返回名称/存在摘要。

## 8. 限流与注意事项

- `max_message_bytes` / `max_upload_bytes` / `max_subscriptions`（北向运行参数，实现默认 `1 MiB` / `4 MiB` / `4`）：`client.hello.capabilities.max_message_bytes` 缺省 65536 且 clamp 到服务端上限；超出返回 413 `ERR_CN_PAYLOAD_TOO_LARGE`；订阅上限 429 `ERR_CN_SUBSCRIPTION_LIMIT`
- WebSocket 失败语义：未认证/非 hello 首帧/非法版本/畸形帧 → `error` 后关闭连接（WS Close 4401/1008）；消息超 `max_message_bytes` → `413 ERR_CN_PAYLOAD_TOO_LARGE` 后关闭（Close 1009）；未知路由/资源 → `404 ERR_CN_NOT_FOUND`
- hello 与会话：token 无效/过期/缺失 → `error{code:"ERR_CN_AUTH_INVALID", http_status:401}` + 关闭（Close 4401）；`client_id`/`client_type` 缺失或非法/重复 hello → `400 ERR_CN_UNSUPPORTED_TYPE`；能力缺省按最低（`streaming=false, approval_ui=false, rich_media=false, push=false, async=true, max_message_bytes=min(65536,server_max)`）；会话可重建（内存 TTL 默认 30min）；重连重新 hello
- 连接与订阅：首帧 hello 20s 读超时；会话 TTL 默认 30min（滑动刷新）；事件轮询 40ms；客户端指数退避重连并重新 hello；订阅 `subscription.set` 同内容幂等；推送不可用降级 `subscription.pull`/REST
- 意图提交失败语义：权限不足/技能不可用 → `403 ERR_CN_FORBIDDEN`；令牌/参数缺失或 `conversation_id` 超 256 字符 → `400 ERR_CN_UNSUPPORTED_TYPE`；附件无效/摘要不符 → `400 ERR_CN_ATTACHMENT_INVALID`；编排不可用 → `503 ERR_CN_STREAM_UNAVAILABLE`；限流/额度超限 → `429 ERR_CN_RATE_LIMITED`（带 `retry_after_ms`）
- 订阅失败语义：未知主题/空主题 → `400 ERR_CN_UNSUPPORTED_TYPE`；订阅数超限 → `429 ERR_CN_SUBSCRIPTION_LIMIT`；推送失败降级拉取并记审计；不可见事件静默过滤不泄露存在性

## 9. 安全边界声明

- 外部 agent 不可代签审批：审批只能由合格的人类审批人通过带 IdP 身份的 `approval.decision` 或 OOB 页面提交，并绑定 `approval_id + args_digest`；模型/agent 不得代签。
- 写操作默认审批、不可逆双人（2 名互异非请求人）、无自审批豁免、拒绝必填理由、审批不可由模型/agent 代签；审批运维增强不放宽这些规则（DEC-101）。
- 审批人的身份由 IdP 令牌重建；审批人必须属于 `approvers.allowed` 或对应 IdP 角色（生产），或命中 `approvers.levels` 对应审批记录上下文（部门/域/工具/风险，R-05）的多级规则，且不能是请求人本人；模型/agent 不得代签；可选 `approval.sla_ms`/`remind_before_ms` 不改写默认 `approvers.approval_ttl_ms` 行为。
- 默认按敏感度与权限裁剪；跨部门明细访问走 break-glass（审批 + 时限 + 全审计，MS-05 定义接口）。

## 10. 公开安全红线

- 本手册不含任何凭证值、密钥、私钥或访问令牌。
- 访问令牌只能通过 `Authorization: Bearer <token>` 或 `client.hello.payload.idp_token` 传输，不得写入代码、文档、日志或回复。
- 本手册不含内部部署细节、内部主机地址、端口或内部目录路径（本地开发 mint 命令除外）。
- 所有路径均相对于网关 origin；网关基址从 Agent Card 或本文档所在 origin 推导。

## 11. 契约索引

| 契约 ID | 名称 |
| --- | --- |
| CTR-N-01 | 传输与信封 |
| CTR-N-02 | client.hello / server.welcome |
| CTR-N-03 | intent.submit |
| CTR-N-04 | 审批请求与决定 |
| CTR-N-05 | 进度与终态事件 |
| CTR-N-06 | 主动告知与订阅 |
| CTR-N-07 | A2A 兼容映射 |
| CTR-N-08 | 客户端适配层接口 |
| CTR-N-09 | 关联 id 兼容回显（R-04，DEC-107） |
| CTR-N-10 | 能力目录只读查询（R-04，DEC-107） |
| CTR-N-11 | 事件流续传（R-04，DEC-107） |
| CTR-N-12 | 批量审批（R-05，DEC-108） |
| CTR-N-13 | 服务式接入手册（R-13，DEC-116） |
| CTR-N-14 | 公开发现索引与接入指路（G1/G2/G4/G6，R-13 增量，DEC-117） |
| CTR-N-15 | REST 任务输入续接（R-15，DEC-118） |
| CTR-N-16 | 鉴权拒绝审计（R-14，DEC-118） |

## 12. 最小可复制示例

以下五组示例由 SD §8.3.1 原样透传，复制后只需替换 `<IdP access token>` 占位符；示例不含任何真实凭证。

### 12.1 WS `client.hello` 完整信封

说明：`client_type` 合法枚举：`web`、`desktop`、`im`、`cli`、`ide`、`a2a`、`other`；其他取值或重复 hello 返回 `400 ERR_CN_UNSUPPORTED_TYPE`，令牌无效返回 `401 ERR_CN_AUTH_INVALID` 并关闭连接（WS Close 4401）；`capabilities` 未声明项按最低能力协商。

```json
{
  "v": "hub.v1",
  "id": "msg-hello-001",
  "type": "client.hello",
  "ts_ms": 1798380000000,
  "trace_id": "trace-hello-001",
  "payload": {
    "client_id": "my-agent",
    "client_type": "a2a",
    "capabilities": {
      "streaming": false,
      "approval_ui": false,
      "rich_media": false,
      "push": false,
      "max_message_bytes": 65536,
      "async": true
    },
    "locale": "zh-CN",
    "idp_token": "<IdP access token>"
  }
}
```

### 12.2 REST `POST /hub/v1/intents` 请求体

说明：`text` 与 `idempotency_key` 必填，`task_hint` 可选（字段：`skill_id`、`skill_version`、`touchpoint_id`、`model_tier`、`context`、`max_tool_calls`、`max_wall_time_ms`；示例指定 `skill_id`，省略时按 IdP 身份自动选择已注册 skill）；成功返回 HTTP 200 `{task_id, status, idempotency_key}`；同键同内容返回同一 `task_id`，同键不同内容返回 `409 ERR_CN_IDEMPOTENCY_CONFLICT`。

```json
{
  "text": "检查主机状态并汇报失败的 systemd 单元",
  "idempotency_key": "intent-diag-001",
  "task_hint": {
    "skill_id": "os-ops"
  }
}
```

### 12.3 `GET /hub/v1/tasks/{id}` 响应示例

说明：响应为节选（完整对象另含 `requester_scope`、`budget`、`manifest` 等字段）；`status` 枚举：`received`、`planning`、`running`、`waiting_approval`、`waiting_input`、`waiting_budget`、`canceling`、`succeeded`、`failed`、`canceled`、`rejected`；`steps[].status` 枚举：`pending`、`waiting_approval`、`dispatched`、`acked`、`succeeded`、`failed`、`timed_out`、`unknown`、`reconciling`。

```json
{
  "task_id": "task-0123456789a",
  "run_id": "run-1",
  "workflow_id": "wf-task-0123456789a",
  "status": "succeeded",
  "trigger_id": "northbound",
  "policy_version": "northbound-v1",
  "dept_id": "it-ops",
  "requester": "my-agent",
  "max_sensitivity": "S1",
  "intent_summary": "检查主机状态并汇报失败的 systemd 单元",
  "source": "northbound",
  "event_type": "intent.submit",
  "dedup_key": "north:my-agent:intent-diag-001",
  "model_summary": "只读诊断请求：查看主机资源使用情况与失败的 systemd 单元。",
  "used_tool_calls": 1,
  "steps": [
    {
      "step_id": "step-1",
      "tool_name": "osops.host_status",
      "side_effect": "READ_ONLY",
      "status": "succeeded",
      "decision": "allowed",
      "outcome": "succeeded",
      "receipt_id": "rcpt-0123456789a"
    }
  ],
  "approval_ids": [],
  "receipt_ids": [
    "rcpt-0123456789a"
  ],
  "reconciled": true,
  "created_at_ms": 1798380000000,
  "updated_at_ms": 1798380005000,
  "finished_at_ms": 1798380005000
}
```

### 12.4 A2A 最小 JSON-RPC（`message/send` 委托任务）

说明：`POST /hub/v1/a2a`（别名 `/a2a/v1`，`Authorization: Bearer <IdP access token>`）；`method` 兼容 `SendMessage`；`message.messageId` 或 `metadata.idempotency_key` 用于幂等去重；成功返回 `{jsonrpc:"2.0", id, result}`，`result` 为 A2A Task（`kind:"task"`，`status.state` 取 `submitted`、`working`、`input-required`、`completed`、`failed`、`canceled`、`rejected`）；查询任务用 `tasks/get`（`params:{"id":"<task_id>"}`，别名 `GetTask`），列任务用 `tasks/list`（别名 `ListTasks`）。

```json
{
  "jsonrpc": "2.0",
  "id": "rpc-001",
  "method": "message/send",
  "params": {
    "message": {
      "role": "user",
      "messageId": "msg-001",
      "parts": [
        {
          "kind": "text",
          "text": "检查主机状态并汇报失败的 systemd 单元"
        }
      ]
    },
    "metadata": {
      "idempotency_key": "a2a-diag-001"
    }
  }
}
```

### 12.5 REST `POST /hub/v1/tasks/{id}/input` 请求体（`waiting_input` 续接）

说明：`POST /hub/v1/tasks/{task_id}/input`（`Authorization: Bearer <IdP access token>`）；路径 `{id}` 即 `ref`（请求体无需 `ref`，若携带以路径为准）；`kind` 合法枚举：`clarification_answer`、`selection`、`upload`、`takeover_request`；`clarification_answer`/`selection` 从 `data` 字符串或 `data.text` 取文本。成功返回 HTTP 200 `{"ref":"<task_id>","kind":"clarification_answer","status":"accepted"}`，并写 `intent/sensory_input` 审计、向工作流发送用户输入信号；任务不存在返回 `404 ERR_CN_TASK_NOT_FOUND`，非请求人且无 ops 角色返回 `403 ERR_CN_FORBIDDEN`，`kind` 非法或缺失返回 `400 ERR_CN_UNSUPPORTED_TYPE`。

```json
{
  "kind": "clarification_answer",
  "data": {
    "text": "请只做 os-ops 范围内的主机状态检查（osops.host_status），不要读取凭据或私钥。"
  }
}
```

## 13. 根级兼容别名（G2）

北向路由按 `/hub/v1/` 前缀剥离后匹配，以下根级路径与 `/hub/v1/*` 同名路径行为等价（等价于 `/hub/v1/*` 的兼容别名，新客户端应统一使用 `/hub/v1/*`）：`/tasks`、`/tasks/{id}`、`/tasks/{id}/cancel`、`/tasks/{id}/input`、`/approvals`、`/approvals/batch`、`/approvals/{id}`、`/approvals/{id}/decision`、`/situation`、`/situation/correct`、`/registry`、`/registry/{touchpoint_id}`、`/audit`、`/audit/records`、`/audit/chain`、`/events`、`/pipeline`、`/receipts`、`/unknown`、`/unknown/resolve`、`/estop`、`/estop/release`、`/takeover`、`/takeover/release`、`/memories`、`/memories/semantic`、`/memories/procedural`、`/memories/review`、`/memories/correct`、`/memories/flows`、`/oob/approval/{id}`；`/registry/*` 与 `/audit/*` 的任意子路径均被接受并返回与 `/hub/v1/registry`、`/hub/v1/audit` 相同的列表响应（不按子路径过滤）；`/intents`、`/uploads`、`/notifications`、`/capabilities`、`/docs/*`、`/ws`、`/a2a`、`/healthz` 无根级别名（仅 `/hub/v1/*`、`/.well-known/agent-card.json`、`/a2a/v1` 可用）；别名只涉及路由前缀，鉴权、敏感度裁剪、状态机与错误码与 `/hub/v1/*` 完全一致。

