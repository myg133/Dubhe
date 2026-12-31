# 星门接入手册（StarGate Onboarding Manual）

> 自动生成自系统设计（SD）§3.3.1、§8.3、§8.5、§8.9；请勿手工编辑，SD 变更后由 design-gen 重新生成。
> 机器可读版本（JSON）：`/hub/v1/docs/hub-onboarding.json`
> 发现入口：`GET /`（公开 JSON 发现索引，无需认证）与 `GET /.well-known/agent-card.json` 的 `docs_url` 字段。以下路径均相对于网关 origin（`<gateway-origin>`）；WebSocket 用 `wss://`，REST 用 `https://`（显式回环开发场景可用明文）。
> 最小可复制示例见 §12，根级兼容别名见 §13。

## 1. 网关身份与版本

| 项 | 值 |
| --- | --- |
| 名称 | 天枢 · Dubhe Hub（星门 / 北向接入网关） |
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
go run ./scripts/idp-mint -sub <subject> -dept <dept_id> -roles <roles_csv> -scope <scopes_csv> -max-sensitivity <S0-S3> -ttl <duration>
```

使用默认值的示例：

```bash
go run ./scripts/idp-mint -sub user/it-ops -dept it-ops -roles approver -scope "*" -max-sensitivity S1 -ttl 2h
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
| `takeover.request` | `{scope(task/touchpoint), target, reason?}` |
| `takeover.release` | `{scope(task/touchpoint), target, reason?}` |
| `estop.engage` | `{scope(global/dept/touchpoint/task), target, reason?}` |
| `estop.release` | `{scope(global/dept/touchpoint/task), target, reason?}` |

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

`approval.decision` 必须回传 `approval_id + args_digest`；服务端用 IdP 身份校验审批人在允许角色内、非请求人本人；幂等键 `approval_id+approver_id`；不接受自由文本替代；无审批 UI 客户端收到带 `ticket` 的 `out_of_band_url`（`/hub/v1/oob/approval/{id}?ticket=...`，票据签名绑定 `approval_id+args_digest+expires_at`），由宿主页面 GET 渲染后以 Bearer 身份 POST 审批；审批人只要能力 `approval_ui=false` 即写 `approval_mode` 降级审计；R-05：审批人资格在 `approvers.allowed`/`approvers.roles` 之上按 `approvers.levels`（部门/域/工具/风险）多级解析（并集、默认等价旧规则，非请求人/不可逆双人/去重/拒绝必填理由/不可代签均不变），`approval.sla_ms` 非 0 时作为新审批有效截止时长（缺省沿用 `approvers.approval_ttl_ms`）；超时 as-built（D-08 收口）：工作流置任务 `failed/approval_timeout` 并取消未决审批（记录状态 `canceled`、审计 `approval/canceled` detail `task terminal: approval_timeout`、步骤保持 `waiting_approval`），仅未触发任务终态且 pending 过期时读取/决策按有效状态 `expired` 处理，均不执行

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

员工订阅 `funnel/tasks/approvals/audit/situation/notices`；按请求人权限/部门/敏感度裁剪（S2/S3 态势只给计数摘要 `trimmed=true`）；推送内容与 REST/WS 拉取一致；推送不可用（能力 `push=false`）或连接写失败时降级为本 WS 会话的拉取队列（`subscription.pull` 或 `GET /hub/v1/notifications`；队列自 hello 起为空，仅含 `subscription.set` 订阅后进入拉取的消息，会话断开即删除）并写 `push_mode` 降级审计；纯 REST 客户端无存活 WS 会话访问 `/hub/v1/notifications` 返回 404 `ERR_CN_NOT_FOUND`（`session not found`），应改用 `GET /hub/v1/events?after_seq=` 获取全局事件流，状态用 `GET /hub/v1/tasks/{id}` 与 `GET /hub/v1/approvals`

拉取通道（`subscription.pull` / `GET /hub/v1/notifications`）仅读取存活 WS 会话的拉取队列，与 `GET /hub/v1/events` 全局事件流的差异及纯 REST 客户端替代见 §4.2。

### 3.11 回调推送（R-21，可选）

开关前提：`security.callback_push.enabled=true`（默认关闭；关闭时 `client.hello.callback` 不改变 hello 成功，但 `server.welcome.callback.state=rejected`、`reason=disabled`，既有 WS/pull 行为不变）。认证复用既有 IdP 令牌（`Authorization: Bearer` 或 `client.hello.idp_token`）。

`client.hello.callback` 字段：`url`（`https://` 绝对 URL，禁 userinfo/fragment/query，长度 ≤2048，解析到私网/环回/链路本地/云元数据等保留网段默认拒绝）、`credential.hmac_secret`（必填，base64url 无 padding，解码 32–64 字节 HMAC-SHA256 共享密钥）、`credential.bearer_token`（可选，1–4096 字节，禁止控制字符/换行，回调时以 `Authorization: Bearer <value>` 发送）、`notify.types[]`（非空，枚举 `event`、`task.terminal`、`approval.request`）、`notify.topics[]`（可选，默认 `["tasks","approvals"]`；含 `task.terminal` 时须含 `tasks`，含 `approval.request` 时须含 `approvals`）、`notify.filters?`（`dept_id`/`task_id`/`requester`，`requester` 必须等于认证主体）。最小声明示例：

```json
{
  "client_id": "host-agent",
  "client_type": "other",
  "capabilities": {"streaming": false, "approval_ui": false, "rich_media": false, "push": true, "async": true, "max_message_bytes": 65536},
  "idp_token": "<IdP access token>",
  "callback": {
    "url": "https://callback.example/hooks/dubhe",
    "credential": {"hmac_secret": "<base64url-32B-shared-secret>", "bearer_token": "<optional-agent-issued-token>"},
    "notify": {"types": ["event", "task.terminal", "approval.request"], "topics": ["tasks", "approvals"], "filters": {"dept_id": "it-ops"}}
  }
}
```

`server.welcome.callback{callback_id, state, reason?, challenge_id?, expires_at_ms?, notify}` 仅在本次 hello 声明 `callback` 时出现。星门随即向 `callback.url` POST `callback.v1` challenge（`kind:"challenge"`，含 `challenge_id`/`nonce`/`ts_ms`/`expires_at_ms`，头与通知相同但不含 `X-Dubhe-Seq`、`X-Dubhe-Notification-Type` 为 `challenge`，并带 `X-Dubhe-Challenge-Id`）；接收端须在默认 5 秒（`request_timeout_ms`）内返回 HTTP 2xx 且响应体为 JSON `{"challenge_id":"<原值>","nonce":"<原样回显>"}`（最多读取 4 KiB，不跟随重定向，校验 HMAC 签名/时间戳/可选 Bearer）；通过后状态 `active` 并经既有 WS 连接推送 `callback.status{callback_id, state, reason, expires_at_ms}`。challenge 默认 60 秒 TTL 内最多 3 次（首试+1s/2s 退避，只对网络错误/超时/408/425/429/5xx 重试）；变更 URL/凭据要求重新 challenge，新成功前旧配置保持有效并原子切换；仅修改 `notify` 在 `active` 下校验后立即生效；订阅有效期 24 小时滑动（再次 `client.hello` 续期，同配置不重复 challenge 并复用 `callback_id` 与 `seq`）。`GET /hub/v1/callbacks` 查询当前主体回调摘要（不含凭据与完整 URL）；`DELETE /hub/v1/callbacks/{id}` 撤销并删除凭据密文。

通知以 HTTPS POST 发送，`callback.v1` 信封 `{v:"callback.v1", kind:"notification", callback_id, delivery_id, seq, notification_type, topic, ts_ms, attempt, sender:{core_id}, sensitivity, trace_id?, payload}`；请求头：`Content-Type: application/json`、`User-Agent: Dubhe-Callback/1.0`、`X-Dubhe-Callback-Id`、`X-Dubhe-Delivery-Id`（`dlv-` + 16 位十六进制，重试不变）、`X-Dubhe-Seq`（订阅持久序号，从 1 单调）、`X-Dubhe-Notification-Type`（`event`/`task.terminal`/`approval.request`）、`X-Dubhe-Attempt`、`X-Dubhe-Timestamp`（Unix 毫秒，等于 `body.ts_ms`）、`X-Dubhe-Signature: sha256=<hex>`、可选 `Authorization: Bearer`。验签伪代码：

```text
raw = exact request body bytes
ts = header X-Dubhe-Timestamp
if ts != body.ts_ms: reject
if abs(now_ms - ts) > 300000: reject
want = hex(HMAC_SHA256(hmac_secret, ts + "." + raw))
if !constant_time_equal("sha256=" + want, header X-Dubhe-Signature): reject
if bearer_token configured and header Authorization != "Bearer " + bearer_token: reject
dedupe by X-Dubhe-Delivery-Id and (callback_id, seq)
```

接收端 HTTP 2xx（默认 5 秒超时）视为确认；重试沿用同一 `delivery_id` 与 `seq`，刷新 `ts_ms`/`attempt` 并重新签名。不可重试失败（3xx 与 4xx 除 408/425/429、TLS 证书校验错误）或达 `max_attempts`（默认 8）或条目 TTL 到期转 `dead_letter` 并保留供拉取；网络错误/超时/408/425/429/5xx 指数退避重试（默认 1s–300s ±20%，尊重 429 `Retry-After` 且不超过上限）；401/403、10 分钟内 3 条死信或队列溢出使订阅 `degraded`（停止自动回调，拉取仍可读），须重新 `client.hello` + challenge 成功恢复；队列 512/24h、每主体 4 个订阅、challenge 每主体 10 分钟 5 次与全局 20 次、投递 60/min/订阅与 600/min 全局；超限 `429 ERR_CN_RATE_LIMITED`。回调仅承载通知与摘要（不含审批票据、带外链接、IdP 令牌、原始工具参数），审批决定/任务操作/急停/接管仍须凭自己的 IdP 令牌走既有 REST/WS。

拉取兜底：`GET /hub/v1/notifications?callback_id=<callback_id>&since_seq=<seq>&limit=<1-200>`（或 WS `subscription.pull{callback_id, since_seq}`）读取该订阅持久收件箱 `seq > since_seq` 的条目，响应 `{callback_id, events:[{seq, notification_type, topic, ts_ms, delivery_id, delivery_state, payload, attempts}], next_seq, latest_seq}`；读取不改变投递状态，也不代替 2xx 确认。

A2A 映射：`tasks/pushNotificationConfig/set`、`tasks/pushNotificationConfig/get`、`tasks/pushNotificationConfig/list`、`tasks/pushNotificationConfig/delete`（别名 `pushNotificationConfig/set` 等）与 `message/send` 的 `configuration.pushNotificationConfig` 绑定任务作用域并映射同一 challenge/收件箱/投递/审计管道；`token` 映射 Bearer，`signingSecret` 可选（省略时服务端生成 32 字节并在 `set` 响应返回一次，get/list 不回显）；`a2a.task.v1` 投递体为 A2A Task 根对象（不外包 `callback.v1`），头/签名/序号/审计一致；Agent Card `capabilities.pushNotifications` 随开关动态置真。

错误码：`ERR_CN_CALLBACK_REJECTED`（400，A2A 配置被 URL 策略拒绝或回调推送未启用）、`ERR_CN_UNSUPPORTED_TYPE`（400，枚举/凭据/过滤器非法）、`ERR_CN_FORBIDDEN`（403，`filters.requester` 非本人或跨主体访问）、`ERR_CN_NOT_FOUND`（404，订阅不存在或已撤销）、`ERR_CN_CONFLICT`（409，A2A 重复 id 配置不同）、`ERR_CN_RATE_LIMITED`（429，配额/challenge 超限）；审计事件 `event_type=callback`（固定 JSON detail，不含密钥、URL 路径或业务正文）。

## 4. REST 端点表（`/hub/v1/*` 与 OOB）

所有 REST 响应带 `X-Correlation-Id`（与 `X-Trace-Id` 同值）。错误体：`{error, code, message, http_status, retryable, retry_after_ms?, approval?, correlation_id?}`；HTTP 状态映射 `401/403/404/409/413/429/503/400/500`。

| 方法 | 路径 | 鉴权 | 查询参数（SD 列出） | 类别 |
| --- | --- | --- | --- | --- |
| GET | `/` | 无（公开） | — | 发现入口 |
| POST | `/hub/v1/intents` | Bearer IdP token | — | REST 查询/动作 |
| GET | `/hub/v1/tasks/{id}` | Bearer IdP token | — | REST 查询/动作 |
| GET | `/hub/v1/tasks` | Bearer IdP token | status, limit, offset | REST 查询/动作 |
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
| GET | `/hub/v1/notifications` | Bearer IdP token | callback_id, since_seq, limit | REST 查询/动作 |
| GET | `/hub/v1/callbacks` | Bearer IdP token | — | REST 查询/动作 |
| DELETE | `/hub/v1/callbacks/{id}` | Bearer IdP token | — | REST 查询/动作 |
| GET | `/hub/v1/oob/approval/{id}` | 无 Bearer；`ticket` 查询参数 | — | REST 查询/动作 |
| POST | `/hub/v1/oob/approval/{id}` | Bearer IdP token + `ticket` + `args_digest` | — | REST 查询/动作 |
| POST | `/hub/v1/a2a` | Bearer IdP token | — | REST 查询/动作 |
| POST | `/hub/v1/adapters/im/webhook` | 事件体 `idp_token`（IM 适配器令牌） | — | REST 查询/动作 |
| GET | `/hub/v1/events` | Bearer IdP token | after_seq, limit | 控制台补充（MS-07/第二刀） |
| GET | `/hub/v1/pipeline` | Bearer IdP token | — | 控制台补充（MS-07/第二刀） |
| GET | `/hub/v1/receipts` | Bearer IdP token | task_id, limit | 控制台补充（MS-07/第二刀） |
| POST | `/hub/v1/tasks/{id}/readonly-check` | Bearer IdP token | — | 控制台补充（MS-07/第二刀） |
| POST | `/hub/v1/approvals/{id}/break_glass` | Bearer IdP token | — | 控制台补充（MS-07/第二刀） |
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

### 4.1 REST 请求体 schema（全部 POST 端点，cut11/R-17）

字段定义以此表为唯一事实来源，客户端不得依赖报错反推；本节由 design-gen 原样提取进接入手册 §4.1 与 JSON `request_schemas`。除 `POST /hub/v1/uploads` 外所有请求体为 JSON；未知字段忽略；空 body 等价于空对象。`POST /hub/v1/estop` 与 `POST /hub/v1/estop/release`、`POST /hub/v1/takeover` 与 `POST /hub/v1/takeover/release` 分别共用同一请求体；WS 的 `estop.engage`/`estop.release`/`takeover.request`/`takeover.release` 同体同枚举。

| 端点 | 请求体字段（★必填） | 合法枚举与约束 | 最小 JSON 示例 |
| --- | --- | --- | --- |
| `POST /hub/v1/uploads` | `name`（或 `filename`；也可用 `X-File-Name` 头或 `?name=`；缺省 `upload.bin`）；`content_base64`（或 `data_base64`）★（JSON 形态至少一项）；`digest` 可选 | 三种形态：JSON（`Content-Type: application/json` 或 body 以 `{` 开头）、`multipart/form-data`（文件部分 + 可选 `name` 字段）、其它 `Content-Type` 按原始二进制；`digest` 为 `sha256:<64hex>` 且须与内容一致；上限 `max_upload_bytes`（默认 4 MiB）超限 413 `ERR_CN_PAYLOAD_TOO_LARGE`；缺/坏 base64、空内容、摘要不符 400 `ERR_CN_ATTACHMENT_INVALID`；返回 `{attachment_ref, name, digest, size, created_at_ms}` | `{"name":"note.txt","content_base64":"aGVsbG8="}` |
| `POST /hub/v1/situation/correct` | `kind` ★；`key` 可选（直接定位键）；定位字段：system 用 `system_id`，entity 用 `system_id`+`entity_type`+`entity_id`，anomaly 用 `anomaly_id`，edge 用 `from_ref`+`to_ref`+`edge_type`，capability 用 `system_id`；`changes` ★ 对象；`reason` 可选（缺省 `manual correction`） | `kind` 合法枚举：`system`、`entity`、`anomaly`、`edge`、`capability`；`changes` 允许字段：system `name`/`owner`/`access_levels`/`touchpoint_id`/`capability_summary`/`health`/`confidence`/`ttl`，entity `label`/`health`/`state`/`anomaly_count`/`confidence`/`ttl`（`state` 为标量值对象），anomaly `severity`/`status`/`started_at`/`entity_ref`/`confidence`/`ttl`，edge `confidence`/`ttl`，capability `owner`/`access_levels`/`read`/`write`/`event_sources`/`sla`/`limits`/`surveyed_at`/`review_at`/`confidence`/`ttl`；禁止改 `sensitivity`/`dept_id` 与含 payload/detail/secret 的字段；需 ops 或特权角色（403 `ERR_CN_FORBIDDEN`）；目标不存在 404 `ERR_CN_NOT_FOUND`；kind/字段非法 400 `ERR_CN_UNSUPPORTED_TYPE`；返回 `{correction:{correction_id, kind, key, changes, actor, dept_id, reason, created_at, audit_id, base_hash, memory_ref}}` | `{"kind":"system","system_id":"cabin1-vm","changes":{"health":"healthy"},"reason":"operator confirmed"}` |
| `POST /hub/v1/memories/semantic` | `category` ★；`summary` ★；`content_ref` ★；`scope` 可选；`dept_id`；`owner_subject`；`sensitivity` 可选；`confidence` 可选（缺省 0.8）；`valid_until` 可选（毫秒时间戳）；`source_ref` 可选（缺省 `semantic:<category>:<content_ref>`）；`source_task_id`；`system_id`；`entity_id`；`tags` 字符串数组；`rule_id`；`admission` 可选 | `category` 合法枚举（完整）：`system_catalog`、`ownership`、`relationship`、`terminology`、`reviewed_preference`、`reviewed_rule`、`conclusion_summary`；其它取值（如 `observation`）或缺失 → 400 `ERR_CN_MEMORY_OUT_OF_SCOPE` 并写审计 `memory rejected_out_of_scope`；`scope` 枚举：`personal`、`dept`、`global`（缺省有部门取 `dept` 否则 `global`；`personal` 缺省归属本人；跨部门 `dept` 或 `global` 写需特权角色，否则 403 `ERR_CN_MEMORY_FORBIDDEN`）；`sensitivity` 取 `S0`–`S3`，缺省为调用者上限且不得越界（403 同码）；`admission=rule` 且 `rule_id` 非空且 category 为 `system_catalog`/`ownership`/`relationship`/`terminology`/`conclusion_summary` 时直接 `active`（`semantic_rule_admitted`），否则 `candidate` 待人工审核；`summary`/`content_ref`/`tags` 等须过记忆范围校验（操作流程、工具调用、凭证类内容被拒 400 `ERR_CN_MEMORY_OUT_OF_SCOPE`）；返回记忆记录（`memory_id`、`kind`、`status`、`category`、`scope`、`sensitivity`、`digest` 等） | `{"category":"ownership","summary":"cabin1-vm owned by it-ops","content_ref":"ref-ops-001","scope":"dept"}` |
| `POST /hub/v1/memories/procedural` | `ref` ★（格式 `<touchpoint_id>/<id>@<version>#sha256:<64hex>` 或 `<id>@<version>#sha256:<64hex>`）；`summary`；`scope`；`dept_id`；`owner_subject`；`sensitivity`；`confidence`（缺省 0.9）；`valid_until`；`source_ref`（缺省 `procedural:<ref>`）；`source_task_id`；`tags`；`body` | `body` 必须省略或为空串，非空 → 400 `ERR_CN_MEMORY_OUT_OF_SCOPE`（程序记忆只存引用，不存正文）；`ref` 不符合格式或 summary/source_ref/tags 等超范围 → 400 `ERR_CN_MEMORY_OUT_OF_SCOPE`；`scope`/`sensitivity` 约束同 semantic（越权 403 `ERR_CN_MEMORY_FORBIDDEN`）；注册即 `active`（审计 `procedural_created`）；返回记忆记录 | `{"ref":"cabin1-vm/osops@1.0.0#sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","summary":"cabin1-vm osops package reference","scope":"dept"}` |
| `POST /hub/v1/memories/review` | `memory_id` ★；`decision` ★；`comment` 可选；`extend_ms` 可选（正整数，缺省按语义保留期） | `decision` 合法枚举：`approve`、`refresh`、`reject`（仅语义记忆可审核，其它类型 400 `ERR_CN_UNSUPPORTED_TYPE`）；`approve`/`refresh` 置 `active` 并续期 `valid_until=now+extend_ms`；`reject` 置 `rejected`，已拒绝记录仅允许再次 `reject`（改判 409 `ERR_CN_CONFLICT`）；审核资格：`personal` 属主、`dept` 需同部门特权角色、`global` 需特权角色（否则 403 `ERR_CN_MEMORY_FORBIDDEN`）；不存在 404 `ERR_CN_MEMORY_NOT_FOUND`；目标不可见 403 `ERR_CN_MEMORY_FORBIDDEN`；`comment` 含凭证 → 400 `ERR_CN_MEMORY_OUT_OF_SCOPE`；返回更新后的记忆记录 | `{"memory_id":"mem-0123456789ab","decision":"approve","comment":"verified by owner","extend_ms":86400000}` |
| `POST /hub/v1/memories/correct` | `memory_id` ★；`summary`；`content_ref`；`category`；`source_task_id`；`source_ref`；`reason`；`tags`；`sensitivity` 必须省略 | 生成新记录并 `supersedes_id=旧 memory_id`，旧记录保留，新记录 `active`；`sensitivity` 非空 → 403 `ERR_CN_MEMORY_FORBIDDEN`（更正不可改敏感度）；`category` 若提供须为 semantic 行的 7 个合法枚举之一；内容/标识符超范围 → 400 `ERR_CN_MEMORY_OUT_OF_SCOPE`；被拒记录不可更正（409 `ERR_CN_CONFLICT`）；需具备审核资格（否则 403 `ERR_CN_MEMORY_FORBIDDEN`）；情景记忆更正由服务端重写固定摘要字段；返回新记录 | `{"memory_id":"mem-0123456789ab","summary":"cabin1-vm owned by it-ops","category":"ownership","reason":"verified by owner"}` |
| `POST /hub/v1/memories/flows` | `flow_id` ★；`version` ★；`digest` ★；`source_url` 可选；`signature` 可选；`content`/`procedure`/`skill_md` 必须省略或为空 | 需 ops 或特权角色（否则 403 `ERR_CN_FORBIDDEN`）；`content`/`procedure`/`skill_md` 任一非空 → 400 `ERR_CN_MEMORY_OUT_OF_SCOPE`（流程包正文不落星核，仅运行期注册引用）；必填缺失/空 → 400 `ERR_CN_UNSUPPORTED_TYPE`；响应 `{flow_id, version, digest, flow_ref:"<flow_id>@<version>#<digest>", registered:true, loaded_body:false, persisted:false}` | `{"flow_id":"flow-restart","version":"1.0.0","digest":"sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","source_url":"https://flows.example/flow-restart"}` |
| `POST /hub/v1/approvals/batch` | `items` ★ 至少 1 项：`approval_id` ★；`args_digest` ★；`decision` ★；`comment`（`rejected` 必填）；`idempotency_key` ★；`ticket` 可选 | `decision` 合法枚举：`approved`、`rejected`；`items` 为空/缺失/非数组 → 400 `ERR_CN_UNSUPPORTED_TYPE`；逐项复用单条审批校验（`args_digest`、票据、状态机、拒绝必填理由、审批人资格、非请求人本人、不可逆双人、幂等）；允许部分成功、顶层恒 200；每项错误写入 `results[].error`（`ERR_CN_APPROVAL_*`/`ERR_CN_NOT_FOUND`/`ERR_CN_UNSUPPORTED_TYPE`）；响应 `{total, succeeded, failed, results[{index, approval_id, ok, result?, error?, risk, side_effect, required_approvals}], risk_summary{total, succeeded, failed, approved_final, rejected, partial_approved, irreversible, by_side_effect, by_risk}, note}`；后端未实现 404 `ERR_CN_NOT_FOUND` | `{"items":[{"approval_id":"apr-0123456789ab","args_digest":"sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","decision":"approved","comment":"reviewed","idempotency_key":"batch-001"}]}` |
| `POST /hub/v1/unknown/resolve` | `task_id` ★；`run_id` ★；`step_id` ★；`resolution` ★；`reason` 可选 | `resolution` 合法枚举：`executed`、`not_executed`；需 ops 角色（否则 403 `ERR_CN_FORBIDDEN`）；unknown 记录不存在 → 404 `ERR_CN_NOT_FOUND`；已按同结论解决幂等返回 200，不同结论 → 409 `ERR_CN_CONFLICT`；缺必填/非法 resolution → 400 `ERR_CN_UNSUPPORTED_TYPE`；`executed` 置步骤 succeeded、`not_executed` 置 failed，写审计 `resolved_executed`/`resolved_not_executed` 并结束任务；返回 unknown 记录（含 `status`、`resolution`、`resolved_by`、`resolved_at_ms`） | `{"task_id":"task-0123456789ab","run_id":"run-1","step_id":"step-2","resolution":"not_executed","reason":"checkpoint confirms not executed"}` |
| `POST /hub/v1/estop`、`POST /hub/v1/estop/release` | `scope` ★；`target`（非 `global` 必填）；`reason`（engage 可选，release 忽略） | `scope` 合法枚举：`global`、`dept`、`touchpoint`、`task`；`target` 对应 `dept_id`/`touchpoint_id`/`task_id`，`global` 时省略；角色：`global` 需 `security.control.roles.estop_global`，其余需 `estop_local`（缺角色 403 `ERR_CN_FORBIDDEN`）；非法 scope/缺 target/释放未触发 → 400 `ERR_CN_UNSUPPORTED_TYPE`；`reason` 含凭据 → 400 `ERR_CN_UNSUPPORTED_TYPE`；响应 `{scope, target, reason, active, signaled_tasks}`；release 同字段（只用 `scope`/`target`） | `{"scope":"task","target":"task-0123456789ab","reason":"stop runaway remediation"}` |
| `POST /hub/v1/takeover`、`POST /hub/v1/takeover/release` | `scope` ★；`target` ★；`reason` 可选（release 忽略） | `scope` 合法枚举：`task`、`touchpoint`；`target` 为 `task_id` 或 `touchpoint_id`；需 `security.control.roles.takeover` 角色（否则 403 `ERR_CN_TAKEOVER_FORBIDDEN`）；非法 scope/缺 target → 400 `ERR_CN_UNSUPPORTED_TYPE`；任务不存在 404 `ERR_CN_TASK_NOT_FOUND`；任务已终态/不可接管 409 `ERR_CN_CONFLICT`；释放无生效接管 404 `ERR_CN_NOT_FOUND`；响应 `{scope, target, actor, reason, active, at_ms, handoff?}`；release 同字段 | `{"scope":"task","target":"task-0123456789ab","reason":"manual inspection"}` |
| `POST /hub/v1/oob/approval/{id}` | 查询 `ticket`（或 body `ticket`）；body：`decision` ★；`comment`（`rejected` 必填）；`args_digest` 可选（省略时服务端回填审批记录的 args_digest，给出须一致）；`idempotency_key` 可选；`ticket` 可选 | `decision` 合法枚举：`approved`、`rejected`；`ticket` 缺失 → 401 `ERR_CN_AUTH_INVALID`，票据签名/approval_id/有效期不符 → 403 `ERR_CN_APPROVAL_FORBIDDEN`，审批不存在 → 404 `ERR_CN_NOT_FOUND`；需 Bearer IdP token（401 `ERR_CN_AUTH_INVALID`）；审批人仍须合格且非请求人（403 `ERR_CN_APPROVAL_FORBIDDEN`）；`args_digest` 不符 409 `ERR_CN_APPROVAL_ARGS_MISMATCH`；非 pending 409 `ERR_CN_APPROVAL_NOT_PENDING`；决策非法 400 `ERR_CN_UNSUPPORTED_TYPE`；`rejected` 缺理由 400 `ERR_CN_APPROVAL_REASON_REQUIRED`；路径 `{id}` 即 `approval_id`（body 中 `approval_id` 被忽略）；返回 `{approval_id, task_id, status, args_digest, final, approvers, required_approvals, signaled, signal_error?}` | `{"decision":"approved","comment":"verified by approver","args_digest":"sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","idempotency_key":"oob-001"}` |
| `POST /hub/v1/tasks/{id}/readonly-check` | `tool_name` 可选（省略时按任务步骤自动匹配配置白名单后缀；显式提供须匹配白名单后缀） | 请求体可空（`{}`）或仅含 `tool_name`；白名单来自 `security.control.readonly_check.{enabled,tool_suffixes,param_field}`（未配置或禁用 → 400 `ERR_CN_UNSUPPORTED_TYPE`）；工具契约须 `READ_ONLY`；调用者角色需 ops 或特权非 auditor（auditor 403）；调用者权限覆盖工具权限且敏感度不超上限（否则 403）；参数取自任务步骤 `param_field`（缺失 400）；只读核对不修改任务、不写记忆，只写 `command/readonly_check` 审计；响应含 `task_id/tool_name/param_field/param_value/<param_field>/command_id/receipt_id/decision/outcome/reason/result/signature_valid/read_only/memory_written:false/audit_id/audit_seq/started_at_ms/finished_at_ms` | `{"tool_name":"alerting.get_ticket"}` |
| `POST /hub/v1/approvals/{id}/break_glass` | `reason` ★（非空白，过凭证内容策略） | 仅已认证非 auditor 且为合格审批人（`approvers.allowed`/`approvers.roles`/`approvers.levels`）、审批为 `pending` 且未过期、且审批敏感度超过调用者 `max_sensitivity` 时可揭示；返回 `BreakGlassView`（`request_summary/impact/rollback/args_digest/idempotency_key/steps/manifest_id/manifest_hash/expires_at_ms=granted_at_ms+60000/audit_id/audit_seq` 等）并写 `approval/break_glass_revealed` 审计；60 秒限时仅响应元数据（服务端不强制阻止重复揭示，决定不要求先揭示，仅审计追溯）；缺理由/含凭证 → 400 `ERR_CN_UNSUPPORTED_TYPE`；审批不存在 404 `ERR_CN_NOT_FOUND`；非 pending/过期 409 `ERR_CN_APPROVAL_NOT_PENDING`；非审批人或审批已在敏感度上限内 → 403/400 按 `ERR_CN_APPROVAL_FORBIDDEN`/`ERR_CN_UNSUPPORTED_TYPE` | `{"reason":"approver needs to verify high-sensitivity step params"}` |
| `POST /hub/v1/adapters/im/webhook` | `type` ★；`chat_id` ★；`idp_token` ★（每个 `chat_id` 首次请求必填，用于建立该 chat 的 WS 会话；复用会话可省略）；`user` 可选（缺省 `chat_id`）；`text`（`intent`）；`idempotency_key` 可选；`task_hint` 可选；`approval_id`/`args_digest`/`ticket`/`decision`/`comment`（`approval_decision`） | `type` 合法枚举：`connect`、`ping`、`intent`、`approval_decision`（其它 400 `ERR_CN_UNSUPPORTED_TYPE`）；仅 POST；需已启用 IM 适配器（否则 404 `ERR_CN_NOT_FOUND`）；缺 `chat_id`/非法 JSON → 400 `ERR_CN_UNSUPPORTED_TYPE`；缺/无效 `idp_token` → 401 `ERR_CN_AUTH_INVALID`；`intent` 的 `text` 非空（空 400）、`idempotency_key` 缺省 `im-<uuid>`；`approval_decision` 需 `approval_id`，`decision` 缺省 `approved`、幂等键缺省 `<approval_id>:<subject>`；响应：`connect`/`ping` → `{ok:true, session_id}`，`intent` → `{ok:true, task_id, status}`，`approval_decision` → `{ok:true, result}` | `{"type":"intent","chat_id":"chat-ops","idp_token":"<IdP access token>","text":"check host status","idempotency_key":"im-001"}` |

### 4.2 行为口径与安全注记（cut11）

- **通知拉取与存活 WS 会话**：`GET /hub/v1/notifications` 只读取调用者当前存活 WS 会话的拉取队列（`session_id` 可选：给出时须为同一 subject 的存活会话，否则取该 subject 最新存活会话；`since_seq`/`after_seq`/`Last-Event-ID` 游标语义同 `subscription.pull`）；没有存活 WS 会话（纯 REST 客户端、会话已断开或过期）→ 404 `ERR_CN_NOT_FOUND`（`message=session not found`）。会话随 `client.hello` 建立、WS 断开即从会话存储删除，因此 `notifications` 不是独立的 REST 事件源；纯 REST 客户端的正确替代：`GET /hub/v1/events?after_seq=<seq>&limit=<n>`（全局事件流，按请求人与敏感度裁剪，`latest_seq` 为全局事件序号），状态用 `GET /hub/v1/tasks[/{id}]` 与 `GET /hub/v1/approvals[/{id}]`。
- **事件通道差异**：WS `subscription.pull{since_seq}` 返回本会话拉取队列 `{events[], next_seq, latest_seq}`——`seq` 是会话内拉取序号（从 1 递增，`latest_seq` 为当前会话队列末尾），新会话队列为空（`events:[], latest_seq:0`）；只有 `push=false` 或写失败/队列满的会话才会把 `subscription.set` 订阅后由服务端按订阅投递的消息追加进拉取队列（推送正常时直接在 WS 推送，不入拉取队列）。REST `GET /hub/v1/events?after_seq=` 返回全局事件库的可见事件流（`events[]` 为全局 `seq`，`latest_seq` 为全局事件序号，`limit` 缺省 100、上限 500）。两者游标空间不同、不可互换：新会话 `subscription.pull` 为空是预期，历史/全量查询用 `/events`。
- **任务列表分页**：`GET /hub/v1/tasks?status=&limit=&offset=` 支持可选分页：可见任务先按 `created_at_ms` 升序（同刻按 `task_id`）排序，再做可见性裁剪（请求人本人、同部门、或特权角色），最后应用 `offset`（跳过前 N 条，缺省 0）与 `limit`（最多返回 N 条，缺省或 0 表示不限制）；不传参时返回全部可见任务（旧行为不变）；`limit`/`offset` 非整数或负数 → 400 `ERR_CN_UNSUPPORTED_TYPE`；响应体仍为 `{tasks:[...]}`。
- **审计可见性与链计数**：`GET /hub/v1/audit?limit=<n>` 先取审计链最近 `n` 条（缺省 50，上限 500）作为候选窗口，再按调用者裁剪输出 `records`：特权角色（`platform_ops`、`oncall`、`security_oncall`、`domain_owner`、`security.control.roles.ops` 或 `*`）可见全部候选；其他调用者仅见 `requester_id` 或 `principal.user_id` 等于本人 `sub` 的记录。响应 `count` 为裁剪后可见条数；`chain`（`{valid, count, last_hash}`）始终是对整条审计链全量校验的结果（`chain.count` 为全链记录总数，与调用者可见条数无关，不可用 `count` 与 `chain.count` 是否相等判断链完整性）；因先取窗后裁剪，非特权调用者单次返回可能少于 `limit`。审计拒绝事件（401/403）口径见 §8.3.1；`/audit/records`、`/audit/chain` 等别名子路径返回同一裁剪结果。
- **审批票据安全注记**：`GET /hub/v1/approvals/{id}` 的响应（以及 `approval.request`、`notice.proactive`、OOB 页面）包含 `ticket` 与 `out_of_band_url`；`ticket` 是星核 ed25519 签名的带外审批凭据，绑定 `approval_id + args_digest + expires_at_ms`。客户端必须把 `ticket` 与 `out_of_band_url` 视为敏感凭据：不得写入日志、审计、指标、文档、代码仓库或聊天回复，不得展示给请求人或无关人员，仅在合格审批人的审批界面或带外页面使用。持有票据仍须携带本人 IdP Bearer 令牌，服务端仍强制审批人资格（`approvers.allowed`/`approvers.roles`/`approvers.levels`）、非请求人本人、不可逆双人、状态机与 `args_digest` 绑定；请求人本人拿到票据也不能自审批（403 `ERR_CN_APPROVAL_FORBIDDEN`）。`GET /hub/v1/approvals/{id}` 只向请求人、同部门、合格审批人或特权角色返回；`GET /hub/v1/approvals` 列表不含 `ticket`/`out_of_band_url`；票据过期或审批终态后不可再用（403/409）。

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
| ERR-CN-25 | `ERR_CN_CALLBACK_REJECTED` | 400 | A2A PushNotificationConfig 或回调管理请求被 URL 策略/SSRF 规则拒绝（消息只返回通用类别；详细原因写审计）；原生 `client.hello` 不因 URL 策略拒绝而失败，而是在 `server.welcome.callback.state=rejected` 返回（R-21，DEC-139） | 否 |

## 6. 事件续传（`after_seq` / `Last-Event-ID`）

`GET /hub/v1/events?after_seq&limit` 在未提供 `after_seq` 时接受 `Last-Event-ID` 请求头作为等价游标（取值为现有事件 `seq`；查询参数优先），返回与 `after_seq` 相同的 `{events, count, latest_seq, after_seq}` 且沿用既有敏感度/可见性裁剪与 `seq` 单调语义；`GET /hub/v1/notifications?since_seq=&session_id=` 接受 `since_seq`/`after_seq` 查询或 `Last-Event-ID` 请求头（顺序一致），但仅读取调用者当前存活 WS 会话的拉取队列（无存活会话 → 404 `ERR_CN_NOT_FOUND`，不返回全局事件历史）；WS `subscription.pull{since_seq}` 接受可选别名 `after_seq`，游标为本会话拉取队列序号（非全局事件序号，新会话为空），全局事件流用 `GET /hub/v1/events`；不新增事件类型或 SSE 通道，不改事件语义/裁剪

- 失败语义：非整数游标（`after_seq`/`Last-Event-ID`/`since_seq`）→ 400 `ERR_CN_UNSUPPORTED_TYPE`；`after_seq<0` 按现有语义截为 0；未认证 401 `ERR_CN_AUTH_INVALID`；`notifications` 无调用者存活 WS 会话 → 404 `ERR_CN_NOT_FOUND`（`session not found`）；旧客户端不传 `Last-Event-ID`/`after_seq` 行为不变

调用方式（摘要）：

- 轮询：`GET /hub/v1/events?after_seq=<seq>&limit=<n>`；不传 `after_seq` 时可带 `Last-Event-ID: <seq>` 请求头（查询参数优先）；返回全局事件流（可见性/敏感度裁剪，`latest_seq` 为全局事件序号）。
- 通知：`GET /hub/v1/notifications?since_seq=<seq>&session_id=<WS session_id>`（或 `after_seq` / `Last-Event-ID`）仅读取调用者当前存活 WS 会话的拉取队列，与 WS `subscription.pull{since_seq}` 等价；无存活会话返回 `404 ERR_CN_NOT_FOUND`（`session not found`）。纯 REST 客户端（无 WS 会话）请用 `GET /hub/v1/events` 获取事件流，状态用 `GET /hub/v1/tasks[/{id}]` 与 `GET /hub/v1/approvals[/{id}]`，详见 §4.2。
- WS `subscription.pull{since_seq}`：返回本会话拉取队列（会话内序号从 1 起，新会话为空），不是全局事件历史；与 `GET /hub/v1/events` 的游标空间不同，详见 §4.2。
- 全局事件流游标为非负整数事件 `seq`，单调递增；非整数游标返回 `400 ERR_CN_UNSUPPORTED_TYPE`。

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
- 审批票据安全：`ticket` 与 `out_of_band_url` 是带外审批凭据，客户端不得写入日志、审计、指标、文档、代码仓库或聊天回复；持有票据仍须携带本人 IdP 令牌并通过审批人资格、非请求人与 `args_digest` 绑定校验（见 §4.2）。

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
| CTR-N-17 | REST 请求体 schema 与补充口径（cut11，DEC-119；R-17 补齐 DEC-124/126） |
| CTR-N-18 | 第二刀控制台补充契约（DEC-121..128，R-17 收口） |
| CTR-N-19 | 控制台星桥管理契约（R-20，DEC-135） |
| CTR-N-21 | 北向星桥能力授权镜像（R-23 阶段 1，DEC-142） |
| CTR-N-22 | 北向星云剩余交互镜像（R-23 增补，DEC-189） |
| CTR-N-20 | 星门下行回调推送契约（R-21，DEC-138/DEC-139） |

## 12. 最小可复制示例

以下五组示例由 SD §8.3.1 原样透传，复制后只需替换 `<IdP access token>` 占位符；示例不含任何真实凭证。

### 12.1 WS `client.hello` 完整信封

说明：`client_type` 合法枚举：`web`、`desktop`、`im`、`cli`、`ide`、`a2a`、`other`；其他取值或重复 hello 返回 `400 ERR_CN_UNSUPPORTED_TYPE`，令牌无效返回 `401 ERR_CN_AUTH_INVALID` 并关闭连接（WS Close 4401）；`capabilities` 未声明项按最低能力协商；在 `capabilities` 中显式声明 `streaming:true` 与 `push:true` 可避免 `streaming_mode` 与 `push_mode` 两项降级（示例按最低能力展示，实际客户端按需声明）。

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

