# 天枢 · Dubhe 星门下行回调推送设计（Stargate Callback Push）

> 状态：设计定稿 · 2026-12-29（本刀只设计，不改代码、不部署；实现为下一刀，启动前待用户拍板 §8 取舍项）
> 依据：用户 2026-12-29 23:46 确认要做「缺的那块」——星核主动向不常驻的外部 agent 投递通知（回调推送），先明确工作内容；范围为主对话已确认的六块（协议层、投递管道、安全、治理与配额、A2A 对齐、测试方案与实测验收）
> 关联：`docs/design/system-design.md` §3.3 / §8.3 / §8.5 / §8.9 / §10 DEC-138；`docs/design/roadmap.md` §1.4 R-21；`docs/design/star-bridge-design.md` 体例参照；下一刀同步 `docs/onboarding/hub-onboarding.md` 手册章节与 `docs/design/system-design.md` 契约主表
> 概念命名：遵循 DEC-131，正文用「星核 / 星门 / 星锚 / 星桥 / 外部 agent」具体概念，机器层字段保持 `callback_*`、`hub.v1` 等既有命名
> 并行说明：另一任务「星门读请求审计补全」（会话 `mvs_ef49ed96ae744eb0ab36d570fb41140c`，worktree `.worktrees/stargate-read-audit`，分支 `feat/stargate-read-audit`）开工前核查时状态 `started`，正在修改 `core/hub/auth.go`、`northbound/{auth,server}.go` 及 `web/console` 读审计代码；本刀在独立 worktree `.worktrees/stargate-callback-push`（分支 `docs/stargate-callback-push`）只改 `docs/design/` 与 roadmap，不触碰其代码文件；读审计口径衔接见 §4.4
> 说明：本文不含任何密钥、令牌、私钥或真实回调地址；示例均为占位文本

## 0. 结论速览

| 维度 | 设计结论 |
| --- | --- |
| 定位 | 星门（北向接入网关）为不常驻的外部 agent 增加 HTTPS 回调推送通道，作为现有订阅的第三种下行形态；不替代 WS streaming/pull，不新增权威状态 |
| 协议声明 | `client.hello` 新增可选 `callback` 对象：`url` + `credential{hmac_secret, bearer_token?}` + `notify{types, topics, filters?}`；缺省时与现行行为逐字一致；`capabilities.push` 语义不变 |
| 控制权验证 | 注册后星门向 `callback.url` 发送 HMAC 签名 challenge POST，接收端在时限内回显 `challenge_id + nonce` 才置 `active`；变更 URL 或凭据重新 challenge；旧配置在新 challenge 成功前保持有效，成功后原子切换 |
| 通知类型 | 枚举仅三类：`event`（普通订阅事件）、`task.terminal`（任务终态）、`approval.request`（待审批请求）；按既有可见性/敏感度裁剪，每个 hub 事件对每个订阅至多生成一条通知 |
| 投递管道 | 新增 bbolt 持久回调收件箱与每订阅单调 `seq`；回调投递与拉取共用同一收件箱与游标；`delivery_id` 稳定实现重试幂等；支持退避重试、死信、降级为 pull、断线补拉 |
| POST 信封 | `callback.v1` JSON 信封（`seq/主题/通知类型/时间戳/负载`）；请求头携带 `X-Dubhe-Signature: sha256=<HMAC-SHA256(secret, timestamp + "." + raw_body)>`、`X-Dubhe-Delivery-Id`、`X-Dubhe-Timestamp` 等；接收端 2xx 视为确认，按 `delivery_id`/`seq` 去重，时间戳窗默认 ±5 分钟防重放 |
| 安全 | 仅 HTTPS；默认拒绝环回/内网/链路本地/云元数据/CGNAT/组播等保留网段；DNS 解析与连接时双重校验并钉住 IP、禁重定向、禁代理；可配精确 `allowed_hosts` 白名单，私网/回环例外需显式 `allow_private=true` + `allowed_private_hosts`；可选 agent 签发 Bearer 实现双向认证；凭据加密存储、不落日志/审计 |
| 审计闭环 | 每次投递尝试写一条 append-only 签名审计记录（新增 `event_type=callback`），与并行读审计任务的 `event_type=auth`（`decision=allowed`）共同构成外部 agent 的「读 + 推」完整审计闭环；不含密钥、令牌、完整 URL、响应体或业务正文 |
| 治理与配额 | 已认证 IdP 主体在 `client.hello` 自注册自己的回调，无需人工审批，全程审计；默认总开关关闭；订阅数、队列深度、TTL、投递速率、全局速率、challenge 频率均有上限 |
| A2A 对齐 | `tasks/pushNotificationConfig/set|get|list|delete` 与 `SendMessage.configuration.pushNotificationConfig` 映射到同一挑战、收件箱、投递与审计管道；A2A 线格式为任务作用域 Task 载荷，Agent Card `pushNotifications` 随开关置真 |
| 测试与验收 | 单测覆盖 URL/SSRF、challenge、签名、收件箱 seq、重试/死信、配额、审计、A2A、通道优先级；E2E 覆盖注册→推送→验签→断线补投→死信→pull 兜底；实测验收以宿主 agent `bot-launcher` 作为第一个回调客户端 |
| 当前状态 | 仅完成设计文档与 SD DEC-138 / roadmap R-21 登记；未改产品代码、未部署、VM 零变更；下一刀按 §9 工作包实现 |

## 1. 背景、目标与非目标

### 1.1 现状与缺口

1. **现有订阅推送只在 WS 连接存活期间有效**：`northbound.Server` 为每个 WS 会话在内存中维护 `Subscriptions` 与 `Pull` 队列；`dispatchEvent` 把事件写入 `Session.Out`（容量 256），写失败或队列满时把该会话标记为 push 不可用并降级到会话内 `subscription.pull`。WS 断开后会话 TTL（默认 30 分钟）到期即清理，未投递事件不跨会话保留。
2. **现有拉取依赖会话或轮询**：`GET /hub/v1/notifications` 需要找到该主体的在线会话，`subscription.pull` 的 `seq` 是会话内拉取序号（从 1 递增，新会话为空）；不常驻的外部 agent 无法靠固定游标跨重启补拉。
3. **现有 hub 订阅 feed 是内存派生态**：`core/hub.PollEvents` 以 40ms 轮询任务/审批/漏斗/审计/态势变化派生 `Event{seq,topic,...}`，内存保存最近 1024 条，`feedSeq` 重启归零；这套序号只适合在线会话增量推送，不能直接作为持久回调游标。
4. **A2A 尚无 push**：Agent Card 的 `capabilities.pushNotifications` 固定为 `false`，A2A 适配器只有 `SendMessage/SendStreamingMessage/GetTask/ListTasks`，没有 `PushNotificationConfig` 方法；外部 A2A agent 只能轮询或依赖 SSE 连接。
5. **审批通知 Webhook 是审批专用路径**：`core/notify` 只发送审批待办/提醒的固定摘要，不支持订阅范围、多通知类型、challenge、持久补拉或 A2A 映射，不能直接复用来承载通用回调推送。

因此需要补齐「星核主动向不常驻外部 agent 投递通知」：有身份、有范围、有控制权验证、有持久游标、有安全出站、有重试死信、有审计与配额，并且与现有 WS streaming/pull 三种下行模式共存。

### 1.2 本刀设计目标（六块）

1. **协议层**：`client.hello` 回调声明（`callback_url` + 凭据 + 通知范围）、challenge 握手（nonce 回显证明控制权）、向后兼容、手册章节草案。
2. **投递管道**：持久订阅收件箱与 `seq` 游标（与 pull 共存、幂等、断线补拉）、POST 信封（seq/主题/HMAC 签名/时间戳防重放）、退避重试与死信降级、通知类型枚举（事件/任务终态/审批请求）。
3. **安全**：SSRF 防护（https、禁内网段、白名单可配）、可选双向认证（agent 发的 Bearer 凭据）、每次投递进签名审计链（与并行读审计任务合成闭环）。
4. **治理与配额**：requester 自注册 + 审计、变更 URL 重新 challenge、投递速率与队列深度限额。
5. **A2A 对齐**：`PushNotificationConfig` 映射到同一管道。
6. **测试方案**：单测清单 + E2E 场景（注册→推送→验签→断线补投→死信→pull 兜底）+ 实测验收（宿主 agent `bot-launcher` 当第一个回调客户端）。

### 1.3 非目标与硬边界

- 本刀**不改任何代码**、不改设计外文档、不部署、VM 零变更；实现是下一刀，启动前先等用户对 §8 的取舍项拍板。
- **不改变现有 WS streaming 与 pull 语义**：既有客户端的 `client.hello`、`capabilities.push` 协商、`subscription.set/push/pull`、`GET /hub/v1/notifications`（不带 `callback_id` 时）保持原行为；回调声明只增加可选路径。
- **不保证 exactly-once**：回调是 at-least-once；接收端必须以 `delivery_id` / `(callback_id, seq)` 幂等去重，重复投递与 pull 重叠读取是预期现象。
- **回调不是授权通道**：回调只做唤醒与摘要；审批决定、任务操作、急停/接管等仍必须由外部 agent 凭自己的 IdP 令牌走既有 REST/WS，信封不携带审批票据、带外链接、IdP 令牌、RequesterToken、原始工具参数或系统凭据。
- **不改写权威状态**：通知是派生数据；外部 agent 收到通知后仍以 `GET /hub/v1/tasks/{id}`、`GET /hub/v1/approvals/{id}` 等权威查询为准。
- **v1 不提供**：回调出站 mTLS（只提供 HMAC + 可选 Bearer，mTLS client cert 列为后续）、控制台新页面（后续可基于 `GET /hub/v1/callbacks` 与审计呈现）、跨星核多实例回调调度（星门当前单实例；多实例需共享队列/选主，列为边界）、任意第三方 Webhook 管理后台。
- 不新增第二套身份、授权、任务或审批状态机；回调订阅只复用 `hub.Identity` 与现有可见性/敏感度裁剪。

### 1.4 术语与概念口径（DEC-131）

| 概念 | 含义 |
| --- | --- |
| 星核 | `agentd` 进程；持有权威状态与治理关口 |
| 星门 | 北向接入网关 `northbound/`；本设计的协议、订阅、回调收件箱与出站投递都归它 |
| 星锚 | 南向系统连接（原「系统触点」）；与回调客户端无关 |
| 星桥 | 核间联邦机制；与回调客户端无关 |
| 外部 agent | 使用星门接入协议/A2A 的外部非人类客户端；本设计的服务对象 |
| 回调订阅 | 外部 agent 以 IdP 身份在星门登记的一条持久通知订阅；具有 `callback_id`、持久 `seq` 与回调收件箱 |
| 回调端点 | 外部 agent 自己运行的 HTTPS 接收端，即 `callback.url` |

界面文案（如有后续展示）使用「星门 · 回调订阅」等具体概念，不使用泛称「触点」；机器字段 `callback_*`、`hub.v1`、`touchpoint_id` 等不因概念文案改名。

### 1.5 并行任务核查（如实记录）

- 开工前核查时间：2026-12-29 23:48–23:50（本地时间）。
- 并行任务「星门读请求审计补全」会话 `mvs_ef49ed96ae744eb0ab36d570fb41140c` 状态 `started`，正在独立 worktree `D:\Projects\agent_OS\.worktrees\stargate-read-audit`（分支 `feat/stargate-read-audit`）改代码：已观察到 `core/hub/auth.go`、`northbound/auth.go`、`northbound/server.go`、`web/console/js/api/client.js`、`web/console/js/lib/format.js`；其设计决定为「外部主体认证 GET 全量写 `event_type=auth`、`decision=allowed` 的精简 JSON 审计；控制台通过 `X-Client-Id: console-web` 识别并采用首次必记、其后每 300 次采样 1 条」。
- 本刀 worktree `D:\Projects\agent_OS\.worktrees\stargate-callback-push`（分支 `docs/stargate-callback-push`）只修改 `docs/design/stargate-callback-push.md`/`.html`、`docs/design/system-design.md`/`.html`（仅 DEC-138 行）、`docs/design/roadmap.md`/`.html`（R-21 条目、进度补充与状态表行）；与读审计任务修改的代码文件不重叠，未改动其文件；审计口径在 §4.4 对齐。

## 2. 协议层设计

### 2.1 `client.hello` 回调声明

在 `client.hello` 的 payload 中新增**可选**对象 `callback`；既有字段、`client_type` 枚举、`capabilities` 协商、首帧/重复 hello 规则保持不变。只有显式携带 `callback` 的客户端才会启用回调，且不要求 `streaming=true`。

| 字段 | 类型 | 必填 | 定义与约束 |
| --- | --- | --- | --- |
| `callback` | object | 否 | 回调声明。缺省 = 不声明；旧客户端完全不受影响；同连接重复 hello 仍按既有规则 400 `ERR_CN_UNSUPPORTED_TYPE`，变更配置需新建 WSS 连接重发 hello（或走 A2A 方法） |
| `callback.url` | string | 是 | 回调端点绝对 URL；只允许 `https://`；禁止 userinfo、fragment、query（v1 不允许查询串，避免密钥进 URL/日志与签名歧义）；大小写归一化 host；默认端口 443；长度 ≤ 2048；解析到私网/环回等按 §4.1 处理 |
| `callback.credential` | object | 是 | 回调凭据集合；只接受当前连接 TLS 内传输，服务端加密存储，不回显、不写日志/审计 |
| `callback.credential.hmac_secret` | string | 是 | HMAC-SHA256 共享密钥的 base64url（无 padding），解码后长度 32–64 字节；用于信封、challenge 签名；轮换通过重新 hello 并重新 challenge 完成 |
| `callback.credential.bearer_token` | string | 否 | 外部 agent（回调接收端）签发给星核的不透明 Bearer 凭据；长度 1–4096 字节，禁止控制字符/换行；每次回调 POST（含 challenge）放在 `Authorization: Bearer <value>`；省略则不做双向 Bearer 认证 |
| `callback.notify` | object | 是 | 通知范围；与订阅 `filters` 一起决定哪些事件进入回调收件箱 |
| `callback.notify.types` | string[] | 是 | 非空、去重后至少 1 项；合法枚举 `event`、`task.terminal`、`approval.request`；未知值 400 `ERR_CN_UNSUPPORTED_TYPE` |
| `callback.notify.topics` | string[] | 否 | 既有订阅主题子集：`funnel`、`tasks`、`approvals`、`audit`、`situation`、`notices`；省略时默认 `["tasks","approvals"]`；包含 `task.terminal` 时必须含 `tasks`；包含 `approval.request` 时必须含 `approvals`；非法主题 400 |
| `callback.notify.filters` | object | 否 | 既有过滤键子集：`dept_id`、`task_id`、`requester`；`requester` 必须等于认证主体 `sub`（否则 403/400）；未知键 400；过滤器只缩小范围，不能扩大可见性/敏感度 |
| `capabilities.push` | bool | 否 | 维持原语义：仅控制 WS 会话内 `subscription.push` 与降级协商；回调声明与它独立，不因声明 callback 改写能力协商结果 |

原生回调订阅的自然键为 `(认证主体 sub, client_id)`：同一主体同一 `client_id` 只有一个原生回调订阅，服务端分配 `callback_id`（`cb-` + 12 位十六进制），重连同一配置复用该 `callback_id`、收件箱与 `seq`；不同 `client_id` 可各自声明，受每主体订阅配额限制。`client.hello` 示例（仅展示 payload，外层仍为既有 `hub.v1` 信封）：

```json
{
  "client_id": "host-agent-bot-launcher",
  "client_type": "other",
  "capabilities": {
    "streaming": false,
    "approval_ui": false,
    "rich_media": false,
    "push": true,
    "async": true,
    "max_message_bytes": 65536
  },
  "locale": "zh",
  "idp_token": "<IdP access token>",
  "callback": {
    "url": "https://host-agent.example:8443/hooks/dubhe",
    "credential": {
      "hmac_secret": "<base64url-32B-shared-secret>",
      "bearer_token": "<optional-agent-issued-token>"
    },
    "notify": {
      "types": ["event", "task.terminal", "approval.request"],
      "topics": ["tasks", "approvals"],
      "filters": {"dept_id": "it-ops"}
    }
  }
}
```

`server.welcome` 仅在本次 hello 携带 `callback` 时增加可选字段（旧客户端不声明则无该字段，JSON 输出与现行一致）：

```json
{
  "callback": {
    "callback_id": "cb-7f3a9c2d1e4b",
    "state": "challenge_pending",
    "challenge_id": "chl-2c0d8e1a9f3b",
    "expires_at_ms": 1798560060000,
    "notify": {
      "types": ["event", "task.terminal", "approval.request"],
      "topics": ["tasks", "approvals"],
      "filters": {"dept_id": "it-ops"}
    }
  }
}
```

`state` 取值：`challenge_pending`、`active`、`rejected`、`degraded`、`expired`、`revoked`。当 `security.callback_push.enabled=false` 或 URL 策略拒绝时，hello 仍成功（客户端可继续用 WS/pull），`callback.state=rejected` 且 `reason` 只返回通用类别（`disabled` / `url_blocked`），详细原因只进审计，避免把内网策略当探测预言机。

服务端在 challenge 结果变化后通过既有 WS 连接推送新增的可选消息 `callback.status`（旧客户端永不触发、也不会收到）：

```json
{
  "v": "hub.v1",
  "id": "msg-6a1b0c2d3e4f",
  "type": "callback.status",
  "ts_ms": 1798560001200,
  "session_id": "sess-0123456789ab",
  "payload": {
    "callback_id": "cb-7f3a9c2d1e4b",
    "state": "active",
    "reason": "challenge_verified",
    "expires_at_ms": 1798646401200
  }
}
```

### 2.2 challenge 握手与配置变更规则

**目的**：证明声明者确实控制 `callback.url` 对应的 HTTPS 接收端，且防止未验证端点/内部服务被当作回调目标。**流程**：

```text
外部 agent                        星门（northbound）                       回调接收端
    |-- client.hello(callback) -------->|                                      |
    |<-- server.welcome(pending) -------| 校验 schema/凭据/URL 策略            |
    |                                   | 生成 callback_id + challenge_id     |
    |                                   | 存 pending(nonce_hash, TTL)         |
    |                                   |-- POST challenge（HMAC + nonce）--->|
    |                                   |<-- 200 {challenge_id, nonce} -------|
    |                                   | 校验 nonce + TTL，置 active         |
    |<-- callback.status(active) -------| 写审计 callback/challenge_succeeded |
    |-- （可断开 WS，订阅持久保留）       |                                      |
```

- **challenge 请求**：POST 到 `callback.url`，使用与通知信封相同的签名/时间戳/可选 Bearer 头；`X-Dubhe-Challenge-Id` 标识挑战。请求体：

```json
{
  "v": "callback.v1",
  "kind": "challenge",
  "callback_id": "cb-7f3a9c2d1e4b",
  "challenge_id": "chl-2c0d8e1a9f3b",
  "nonce": "<base64url-24B-random>",
  "ts_ms": 1798560000000,
  "expires_at_ms": 1798560060000,
  "sender": {"core_id": "hub-a"}
}
```

- **接收端应答**：HTTP 2xx（5 秒内）且响应体为 JSON `{"challenge_id":"chl-...","nonce":"<原样回显>"}`；同时校验 HMAC 签名、时间戳窗、可选 Bearer。响应体上限 4 KiB；不跟随重定向；非 JSON/不匹配/超时/3xx 均失败。
- **有效期与重试**：`challenge_ttl_ms` 默认 60000（可配范围 5000–600000，待用户拍板默认值见 §8 OPEN-02）；TTL 内最多投递 3 次（首次立即，重试退避 1s/2s，只对网络错误/超时/5xx 重试）；同一 `challenge_id`、`nonce` 不变；nonce 只存哈希，一次性使用。过期或次数耗尽 → `state=rejected`，写 `callback/challenge_failed` 审计；不放大扫描（challenge 创建本身受 §4.5 频率限制）。
- **激活与有效期**：成功 → `state=active`，`expires_at_ms = now + subscription_ttl_ms`（默认 86400000，见 §8 OPEN-04）；写 `callback/challenge_succeeded` 审计并推送 `callback.status`。订阅持久化在 bbolt，**不随 WS 断开而删除**；重新 hello 且配置指纹（URL、凭据、通知范围）未变且仍 active 时，仅续期/刷新身份快照并复用 `callback_id`/收件箱/`seq`，不重复 challenge。
- **变更 URL 或凭据**：重新建立 WSS 连接发 hello（同 `(sub, client_id)`）→ 生成新 `challenge_id`、复用原 `callback_id` 与收件箱 `seq`；在新 challenge 成功前**旧 URL/凭据保持 active 并继续投递**（避免通知空窗），成功后原子切换端点/凭据/通知范围并写 `callback/config_changed` 审计；challenge 失败则丢弃待替换配置，旧配置继续有效。仅修改 `notify` 范围/过滤器（URL/凭据不变）时在 active 状态下校验后立即生效并写 `callback/config_changed`，不强制重新 challenge；若订阅当前为 `challenge_pending`/`degraded`/`expired`，任何变更都要重新 challenge。
- **到期、撤销与降级恢复**：超过 `expires_at_ms` 无续期 → `expired`，停止入队与投递并写 `callback/expired` 审计；已入队项保留至 TTL，可通过 pull 读出。`DELETE /hub/v1/callbacks/{id}` → `revoked`，删除密文凭据并停止投递，写 `callback/revoked` 审计。`degraded` 需重新 hello/重 challenge 成功才能回到 `active`（见 §3.5）。
- **状态查询**：`GET /hub/v1/callbacks` 返回当前主体所有回调订阅的状态视图（见 §2.4），供无 WS 会话的 agent 轮询 challenge 结果。

### 2.3 POST 通知信封与验签

**请求头**（所有通知与 challenge 共用）：

| 头 | 必填 | 示例/格式 | 说明 |
| --- | --- | --- | --- |
| `Content-Type` | 是 | `application/json` | UTF-8 JSON 原始体 |
| `User-Agent` | 是 | `Dubhe-Callback/1.0` | 固定标识 |
| `X-Dubhe-Callback-Id` | 是 | `cb-7f3a9c2d1e4b` | 回调订阅 ID |
| `X-Dubhe-Delivery-Id` | 是 | `dlv-2a91c6e4b8d0f317` | 稳定幂等键，重试不变 |
| `X-Dubhe-Seq` | 是 | `42` | 该订阅收件箱持久序号 |
| `X-Dubhe-Notification-Type` | 是 | `task.terminal` | 三枚举之一；challenge 为 `challenge` |
| `X-Dubhe-Attempt` | 是 | `1` | 第几次投递尝试，从 1 递增 |
| `X-Dubhe-Timestamp` | 是 | `1798560123456` | Unix 毫秒；必须等于 body `ts_ms` |
| `X-Dubhe-Signature` | 是 | `sha256=<64位小写hex>` | `HMAC-SHA256(hmac_secret, X-Dubhe-Timestamp + "." + 原始 body 字节)` 的十六进制 |
| `Authorization` | 否 | `Bearer <agent签发凭据>` | 仅当声明了 `callback.credential.bearer_token` 时发送 |

**通知信封 JSON 示例**（`callback.v1`，`task.terminal`）：

```json
{
  "v": "callback.v1",
  "kind": "notification",
  "callback_id": "cb-7f3a9c2d1e4b",
  "delivery_id": "dlv-2a91c6e4b8d0f317",
  "seq": 42,
  "notification_type": "task.terminal",
  "topic": "tasks",
  "ts_ms": 1798560123456,
  "attempt": 1,
  "sender": {"core_id": "hub-a"},
  "sensitivity": "S1",
  "trace_id": "0123456789abcdef0123456789abcdef",
  "payload": {
    "task_id": "task-0123456789ab",
    "state": "succeeded",
    "status": "succeeded",
    "terminal": true,
    "summary": "已核对工单并完成更新",
    "manifest_id": "mf-0123456789ab",
    "audit_receipt": {
      "audit_id": "aud-0123456789ab",
      "seq": 231,
      "record_hash": "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
    }
  }
}
```

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `v` | string | 固定 `callback.v1` |
| `kind` | string | `notification`；challenge 请求为 `challenge` |
| `callback_id` | string | 回调订阅 ID |
| `delivery_id` | string | 稳定投递 ID：`dlv-` + `sha256("callback.v1|" + callback_id + "|" + seq)` 前 16 位十六进制；所有重试共用，接收端据此幂等 |
| `seq` | int64 | 订阅收件箱持久序号，从 1 单调递增，回调与 pull 共用 |
| `notification_type` | string | `event` / `task.terminal` / `approval.request` |
| `topic` | string | 产生该通知的既有订阅主题（如 `tasks`、`approvals`、`funnel`、`situation`、`audit`、`notices`） |
| `ts_ms` | int64 | 本次尝试的发送时间（毫秒）；与 `X-Dubhe-Timestamp` 相同；重试时刷新 |
| `attempt` | int | 当前尝试序号（从 1 起），重试递增 |
| `sender.core_id` | string | 星核 `core_id`，便于接收端区分来源 |
| `sensitivity` | string | 事件敏感度 `S0`–`S3`（沿用现有分级） |
| `trace_id` | string | 可选；取自事件/请求 trace，缺失时省略 |
| `payload` | object | 按 §2.5 经可见性/敏感度裁剪后的通知数据；不含票券、令牌或凭据 |

**验签、时间窗与幂等**：

- 签名原文严格为 `X-Dubhe-Timestamp + "." + 原始请求体字节`，与现有 `core/notify` 的 Webhook 约定一致；接收端用常量时间比较，不做 JSON 重排后再签名。
- 接收端校验 `X-Dubhe-Timestamp == body.ts_ms`，且 `|now_ms - ts_ms| <= timestamp_window_ms`（默认 300000，即 ±5 分钟）；超窗直接拒绝。
- 重试**沿用同一 `delivery_id`**，但刷新 `ts_ms`、`attempt` 并重新签名（避免旧时间戳被时间窗拒绝）；接收端必须以 `delivery_id`（至少保留一个重试/死信窗口）和 `(callback_id, seq)` 去重。
- 成功确认：HTTP 2xx（建议 200 或 204，5 秒超时）；响应体最多读取 4 KiB 后丢弃，不作为业务回执。重定向（3xx）不跟随、按不可重试处理。
- 回调信封不是授权：不得包含 `ticket`、`out_of_band_url`、`IdP token`、`RequesterToken`、`hmac_secret`、`bearer_token` 或原始工具参数；审批动作必须由外部 agent 持自己的 IdP 令牌调用 REST/WS 完成。

### 2.4 拉取与查询端点

在保持现有接口兼容的前提下增加回调视图：

| 端点/消息 | 变更 | 语义 |
| --- | --- | --- |
| `GET /hub/v1/notifications` | 增可选查询参数 `callback_id` | 不带 `callback_id`：严格沿用现行会话内 pull 队列行为（`session_id`/`since_seq`/`after_seq`/`Last-Event-ID`）；带 `callback_id`：按认证主体校验拥有权后，从该回调的持久收件箱读取 `seq > since_seq` 的条目（`limit` 1–200），响应 `{callback_id, events, next_seq, latest_seq}`，每条含 `seq/notification_type/topic/ts_ms/delivery_id/delivery_state/payload/attempts`。读取不改变投递/重试状态，也不产生回调确认 |
| WS `subscription.pull` | payload 增可选 `callback_id` | 省略时保持会话内拉取；给出 `callback_id` 时读取同一持久回调收件箱，语义与 REST 一致；需属于当前会话主体 |
| `GET /hub/v1/callbacks` | 新增只读 | 认证同上；返回当前主体的回调订阅摘要数组 `{callbacks:[{callback_id,state,url_host,url_path_sha256,notify,next_seq,delivered_seq,queue_depth,dead_letter_count,expires_at_ms,challenge_id?,last_error_class?,created_at_ms,updated_at_ms}]}`；绝不返回凭据、完整 URL 查询串、请求/响应体或内网拒绝细节 |
| `DELETE /hub/v1/callbacks/{callback_id}` | 新增 | 仅订阅拥有者可撤销；置 `revoked`、删除密文凭据、停止入队与投递、写 `callback/revoked` 审计；返回 `{revoked:true}`；不存在或非本主体 404 `ERR_CN_NOT_FOUND` |
| `GET /hub/v1/callbacks` 的根级别名 | 沿用既有规则 | 按既有 `/hub/v1/` 前缀剥离兼容别名的约定自动等价；不另设语义不同的路径 |

### 2.5 通知类型枚举与负载裁剪

通知类型仅为三值；每个 hub 派生事件对每个回调订阅按「首个匹配」生成至多一条收件箱条目，避免同一事件重复推送：

| `notification_type` | 来源条件（hub 事件） | 可见性与范围 | `payload` 摘要 |
| --- | --- | --- | --- |
| `event` | 其余匹配主题的事件：`funnel`、`tasks`（非终态）、`approvals`（非 pending）、`audit`、`situation`、`notices` | 复用 `canSeeTopicEvent`、`filterMatches`、`allowedForCeiling`；`situation` 继续只发结构化提示/裁剪摘要，不泄漏明细；`approvals` 非 pending 仅按既有订阅可见性 | 与现有 `subscription.push.data` 同源；`task.progress` 类包含任务步骤摘要；`audit` 为每条新审计记录字段；不附加额外敏感数据 |
| `task.terminal` | `topic=tasks` 且 `data.terminal=true` | 仅任务请求人（`subject == requester`）且敏感度 ≤ 请求人上限；与其他可见性规则一致 | 任务终态摘要：`task_id/state/status/run_id/summary/terminal/manifest_id/manifest_hash/artifacts/audit_receipt/error?` 等（与现有 `task.terminal` 同源，不含原始工具参数） |
| `approval.request` | `topic=approvals` 且 `status=pending` | 仅合格审批人（`ApproverEligible`）且非请求人本人、敏感度 ≤ 上限（沿用 `dispatchEvent` 审批分支） | `approval_id/task_id/run_id/step_id/tool_name/risk/args_digest/summary/request_summary/impact/rollback/required_approvals/expires_at_ms/status/requester/dept_id/side_effect`；**不包含** `ticket`、`out_of_band_url`、审批动作链接 |

优先级顺序：`task.terminal` > `approval.request` > `event`。若 `types` 未包含对应类型，则该事件不生成回调条目；若 `types` 含 `event` 且事件不满足上述两类专门条件，则按 `topics` 与 filters 生成 `event`。`notify.topics` 的默认值为 `["tasks","approvals"]`；要接收 `funnel`/`situation`/`audit`/`notices` 必须在 `topics` 显式列出。`approval.request` 与既有 `notices` 审批提醒是不同来源事件，若客户端同时订阅 `notices` 且启用 `event`，会分别按两个 hub 事件序号收到通知，属明确配置结果而非重复投递。

`payload` 在入队时按订阅主体身份快照做一次可见性/敏感度裁剪并固化到收件箱；投递时不再重新授权（避免同一通知在重试时因角色临时变化产生不同内容）。订阅续期（重新 hello）会刷新身份快照与上限；这一「身份快照到订阅 TTL 到期」的滞后边界见 §9.2。

### 2.6 错误码（下一刀登记，本刀不改 SD §8.9）

既有错误码尽量复用：`ERR_CN_AUTH_INVALID`（401）、`ERR_CN_FORBIDDEN`（403）、`ERR_CN_NOT_FOUND`（404）、`ERR_CN_RATE_LIMITED`（429，带 `retry_after_ms`/`Retry-After`）、`ERR_CN_UNSUPPORTED_TYPE`（400）。下一刀新增登记到 SD §8.9：

| 错误码 | HTTP | 触发 |
| --- | --- | --- |
| `ERR_CN-25` `ERR_CN_CALLBACK_REJECTED` | 400 | A2A PushNotificationConfig 或回调管理请求被 URL 策略/SSRF 规则拒绝（消息只返回通用类别；详细原因写审计）。原生 `client.hello` 不因 URL 策略拒绝而失败，而是在 `server.welcome.callback.state=rejected` 返回 |
| `ERR_CFG-31` | 启动失败 | `security.callback_push` 配置非法（负数/越界阈值、`enabled=true` 但未启用北向、`allow_private=true` 但 `allowed_private_hosts` 为空、白名单条目格式非法、CA 文件缺失等） |

### 2.7 接入手册章节草案（下一刀生成，本刀不改手册）

下一刀在 `docs/onboarding/hub-onboarding.md`/`.json` 由生成器新增 `§3.11 回调推送（R-21，可选）` 与 REST 端点表补充，内容至少包括：开关前提 `security.callback_push.enabled=true`；`client.hello.callback` 完整字段与最小示例；challenge 接收端校验（验签 + 回显 JSON）；通知信封与验签伪代码；2xx 确认、`delivery_id`/`seq` 去重、退避重试与死信/pull 兜底；`callback_id` pull 示例与 `GET /hub/v1/callbacks`；A2A `PushNotificationConfig` 方法映射；错误码与安全边界（回调不携带审批票据、动作走 IdP REST/WS）。手册生成器同步新增 JSON 结构字段与契约测试，确保示例与 SD/设计文档一致且不含任何真实密钥。

## 3. 投递管道与数据模型

### 3.1 组件链路

```text
hub.PollEvents (40ms 轮询，派生 Event)
  -> northbound.dispatchEvent
     -> 可见性/敏感度/过滤器（复用现有规则）
     -> 回调订阅匹配（按 (subject, client_id) / A2A task 订阅）
     -> bbolt 事务：callback_subs.next_seq++，写 callback_inbox(seq, delivery_id, payload)
  -> callback worker（独立 goroutine，不阻塞 pollLoop / WS）
     -> 取最早待投递条目（queued/retry_wait；按 OPEN-01 顺序策略）
     -> SSRF 安全 HTTP client（TLS/校验 IP/无重定向/超时）
     -> POST callback.url（callback.v1 或 A2A Task 载荷 + 签名头）
     -> 2xx：delivered；可重试失败：retry_wait；永久失败/耗尽：dead_letter
     -> 每次尝试：audit.Logger.Append(callback/*)
  -> pull 读取视图
     -> GET /hub/v1/notifications?callback_id=&since_seq= 或 WS subscription.pull{callback_id}
     -> 读取同一 callback_inbox（不改变投递状态）
```

### 3.2 持久数据模型（bbolt 新桶，下一刀登记 TBL-C-30..32）

| 桶（建议名） | 键 | 值（概念字段） | 说明与保留 |
| --- | --- | --- | --- |
| `callback_subs` | `callback_id` | `CallbackSubscription{callback_id, subject, dept_id, max_sensitivity, client_id, source(native|a2a), wire_profile(native.callback.v1|a2a.task.v1), task_id?, url, url_host, url_path_sha256, credential_sealed, types[], topics[], filters{}, state, next_seq, delivered_seq, dead_letter_count, created_at_ms, updated_at_ms, expires_at_ms, last_error_class?, pending_config?, challenge_id?}` | 持久订阅；凭据用 AES-256-GCM 密封（密钥文件默认 `<data_dir>/callback-push.key` 0600）；到期/撤销后保留 7 天供审计对账，再清理 |
| `callback_inbox` | `<callback_id>\x00<8字节大端 seq>` | `CallbackItem{seq, delivery_id, notification_type, topic, sensitivity, payload_json, enqueue_at_ms, state(queued|in_flight|retry_wait|delivered|dead_letter), attempts, next_attempt_at_ms, lease_until_ms, last_http_status?, last_error_class?, delivered_at_ms?, dead_letter_at_ms?, expires_at_ms}` | 持久收件箱/投递队列；同订阅 `seq` 单调递增；条目 TTL 默认 24h（`max_queue_age_ms`），过期清理并写摘要审计 |
| `callback_challenges` | `challenge_id` | `{challenge_id, callback_id, subject, client_id, url, nonce_hash, attempts, state, created_at_ms, expires_at_ms}` | challenge 一次性 nonce 哈希与状态；成功后删除或保留至过期供审计对账；按时清理 |

不把回调数据塞进既有 `kv`（避免与运行期策略键混用、便于独立清理统计）；不复用 `Session.Pull` 内存队列（生命周期和持久性不同）。下一刀在 SD §8.4 登记 TBL-C-30..32，并扩展 `retention.Cleanup` 清理过期条目/订阅/challenge。实例内由单进程串行化 bbolt 事务；多实例共享回调调度列为边界（§9.2）。

### 3.3 收件箱、seq 游标与 pull 共存

- **seq 分配**：每个回调订阅独立维护持久 `next_seq`（从 1 起），入队时在 bbolt 写事务中自增并写入条目；回调信封、pull 响应和 `GET /hub/v1/callbacks` 都使用同一个 `seq`。跨 WS 断开、星核重启保持连续，不随后端 feedSeen/内存 `feedSeq` 重置。
- **delivery_id**：`dlv-` + `sha256("callback.v1|" + callback_id + "|" + seq)` 前 16 位十六进制；根据 `(callback_id, seq)` 确定性派生，重试与重启后不变，用作接收端幂等键与审计关联 ID。
- **与 pull 共存**：回调 worker 与 pull 读取同一 `callback_inbox`，但职责不同：
  - worker 根据条目的投递状态（`queued/retry_wait`）决定何时 POST；只有 HTTP 2xx 才将条目置 `delivered`；
  - pull 按客户端传入 `since_seq` 返回后续 `seq` 条目（含状态字段），**不改变投递状态、不阻止重试、也不代替 2xx 确认**；客户端以 `delivery_id`/`seq` 去重即可安全地同时使用两种模式；
  - 即使 pull 已读取某通知，回调仍会投递直至 2xx 或转死信；这是 at-least-once 的明确语义，不得假定 pull 读取即 ack；若用户希望只拉取不推送，可在 hello 不声明 `callback`，或调用 `DELETE /hub/v1/callbacks/{id}` 后仅用既有会话 pull/回调 pull 读保留条目（保留期内）。
- **断线补投**：外部 agent 注册后即可断开 WS；星核继续把匹配事件写入它的收件箱并异步投递。端点暂时不可达时条目保留在 `retry_wait`/`dead_letter`，agent 重连后可用 `GET /hub/v1/notifications?callback_id=...&since_seq=...` 或 WS `subscription.pull{callback_id}` 从断点补拉；重连 hello 且配置指纹未变时复用 `callback_id` 与 `seq`，无需重新 challenge；若已过期/降级，重 challenge 成功后继续从收件箱未终态条目与新 `seq` 推进。
- **重复抑制**：入队以 `(callback_id, seq)` 唯一；同一订阅同一 `seq` 永不覆盖；delivery worker 通过 bbolt 租约 `in_flight` 与 `lease_until_ms` 避免多 worker 重复抓取（单实例内也防重入）；进程崩溃后租约到期的 `in_flight` 重置为 `queued` 重试（同一 `delivery_id`）。
- **保留与清理**：条目 `expires_at_ms = enqueue_at_ms + max_queue_age_ms`（默认 24h）；`delivered`/`dead_letter` 保留至 TTL 供幂等/pull 对账，之后清理。`retention.Cleanup` 扩展清理三类桶；清理数量进观测指标，不写逐条审计（避免清理自激审计膨胀），可由 `retention_cleanup` 汇总审计记录统计。
- **已知边界（重启窗口）**：`callback_inbox` 持久化的是「已入队」条目；入队源仍是现有内存 `hub.PollEvents` 派生 feed。若星核在状态变化与下一次 40ms 轮询入队之间崩溃，该条派生通知可能未入队（与现有 WS 推送同一源边界）。回调定位为唤醒+摘要，不替代权威查询；任务/审批状态可从存储/API 重查。该边界写入 §9.2，不在本刀扩展现有事件日志。

### 3.4 投递状态机

**订阅状态机**：

```text
                      +---- challenge 失败/超时/次数耗尽 ----+
                      v                                      |
 [新建/变更] --> challenge_pending --challenge 2xx+nonce--> active
                      |                                      |  ^
                      | URL 策略拒绝（hello 不失败）          |  | 重新 hello + challenge 成功
                      v                                      v  |
                   rejected <---------------------- degraded（仅 pull，停止回调投递）
                                                         ^
                                                         | 401/403、死信阈值、队列溢出
                                                         |
 active --TTL 到期--> expired                  active --DELETE--> revoked
```

**条目投递状态机**：

```text
                 +---------------- 可重试失败（网络/超时/408/425/429/5xx）----------------+
                 v                                                                     |
 [入队] --> queued --worker 租约--> in_flight --2xx--> delivered (终态)                 |
              ^                       |                                                 |
              |                       +--不可重试（3xx/4xx 除 408/425/429）或达 max_attempts或TTL--> dead_letter (终态)
              |                                                                         |
              +----------------------- retry_wait <--退避时间到/重新调度------------------+
```

| 状态转移 | 触发 | 动作与审计 |
| --- | --- | --- |
| `→ challenge_pending` | 首次 hello/A2A set 声明合法 callback，或 URL/凭据变更，或 degraded/expired 后重新声明 | 生成 challenge_id/nonce（存哈希）、TTL；发送 challenge POST；`callback/subscribed` 或 `callback/rechallenge_started` |
| `challenge_pending → active` | challenge 收到 2xx 且 `challenge_id`+`nonce` 精确匹配且未过期 | 持久化 active、设置 `expires_at_ms`；原子切换 pending 配置（如有）；`callback/challenge_succeeded`；WS 推送 `callback.status` |
| `challenge_pending → rejected` | 超时/次数耗尽/nonce 不匹配/非法响应 | 丢弃待替换配置；已有 active 保留；`callback/challenge_failed` |
| `active → degraded` | 投递收到 401/403，或窗口内死信达到阈值（默认 3 条/10 分钟），或队列溢出 | 停止回调 HTTP 投递，仍保留收件箱供 pull；`callback/degraded`；WS 推送 `callback.status` |
| `degraded → challenge_pending` | 重新 hello（同配置也要求重新 challenge）或 A2A set 触发 | 重新验证 URL/凭据控制权；成功后恢复 active，继续处理未终态条目（死信不自动重试） |
| `active → expired` | `now > expires_at_ms`（无 hello 续期） | 停止入队与投递；保留收件箱到条目 TTL；`callback/expired` |
| `active/degraded → revoked` | 拥有者调用 DELETE | 删除密文凭据、停止投递；保留审计与状态摘要；`callback/revoked` |
| `queued → in_flight` | worker 取得租约（`lease_until_ms = now + request_timeout_ms + 2s`） | 写 `callback/delivery_attempt` 前的调度日志（可选）与计数 |
| `in_flight → delivered` | HTTP 2xx | 写 `delivered` 与 `delivery` 审计；推进连续 `delivered_seq`（仅当 seq 连续） |
| `in_flight → retry_wait` | 可重试错误/状态码且未达 `max_attempts` 且未超条目 TTL | `attempts++`，计算 `next_attempt_at_ms`（退避+Retry-After）；写 `callback/retry` 审计 |
| `retry_wait → in_flight` | `now >= next_attempt_at_ms` 且订阅 active | 重新签名（刷新 ts/attempt），沿用 delivery_id |
| `in_flight/retry_wait → dead_letter` | 不可重试 3xx/4xx（除 408/425/429），或 `attempts >= max_attempts`，或条目 TTL 到期 | 停止自动重试，保留条目供 pull；写 `callback/dead_letter` 审计；命中降级阈值则订阅转 `degraded` |
| `delivered/dead_letter → 清除` | 条目 TTL 到期/清理任务 | 从收件箱删除；不重写业务状态 |

**顺序策略（OPEN-01）**：默认（建议）对每个订阅同一时刻最多 1 个 `in_flight`，按 `seq` 升序投递；队头条目处于 `retry_wait` 时后续条目等待（队头阻塞），当队头条目转 `dead_letter` 后继续下一条；永久毒丸不会无限阻塞。若用户选择并行投递，可设每订阅并发上限 `max_in_flight>1`（建议上限 4），必须同时引入连续确认水位/乱序窗口测试；当前设计的状态机与字段可支持，但默认实现建议先严格顺序。

### 3.5 重试、退避与死信降级

| 项目 | 规则（默认值，可配置） |
| --- | --- |
| 单次请求超时 | 5 秒总超时，连接/ TLS 握手 2 秒；响应体最多读取 4 KiB，连接不跟随重定向 |
| 可重试失败 | 网络错误、连接超时、TLS 握手失败（不含证书校验永久错误？证书错误按安全失败不可重试，写 `dead_letter`+审计）、HTTP 408/425/429/5xx；优先尊重 429 的 `Retry-After`（不超过 `backoff_max_ms`） |
| 不可重试失败 | 3xx（禁止重定向）、400/401/403/404/405/410/413/422 等其它 4xx、TLS 证书校验失败、响应体不合法（若实现不解析响应体则不涉及）→ 直接 `dead_letter`；401/403 另外立即将订阅置 `degraded` |
| 退避策略 | 指数退避 `min(backoff_max_ms, backoff_base_ms * 2^(attempt-1))`，基础默认 1000ms、上限默认 300000ms、抖动 ±20%；`max_attempts` 默认 8；`Retry-After` 超过剩余预算时按上限截断 |
| 死信 | 达到 `max_attempts` 或不可重试失败 → 该条目 `dead_letter`，保留在收件箱供 pull 直到 TTL；不自动重投；默认不因死信删除数据；下一刀可实现管理员/agent 显式重放接口（本设计不定义） |
| 降级 | 连续/窗口内死信阈值（默认 10 分钟内 ≥3 条）或 401/403 或队列溢出 → 订阅 `degraded`（停止自动回调，pull 仍可读）；不自动恢复，需重新 hello/重 challenge 成功；写 `callback/degraded` 与 `callback/status` |
| 恢复 | 重新 challenge 成功 → `active`；worker 继续处理 `queued/retry_wait`；`dead_letter` 保持终态（可通过 pull 读取或后续显式重放）；新事件继续从 `next_seq` 入队 |
| 审计写入失败 | 每次尝试写一条 `callback` 审计；沿既有 `audit.failure_mode`：`outbox` 时入队补写；`block` 模式若审计写入失败，本次投递置 `dead_letter` 并将订阅置 `degraded`，禁止继续无审计投递 |
| 观测 | 指标 `agentos.callback.{enqueued,delivered,failed,dead_letter,degraded,queue_depth,challenge}`（标签仅状态/类型，不含 URL/凭据）；日志只记 `callback_id/delivery_id/seq/attempt/error_class`，不写完整 URL/响应体/密钥 |

### 3.6 队列深度、速率与配额约束

- **队列深度**：每订阅 `max_queue_depth` 默认 512，条目 TTL 默认 24h。入队时若超限：优先驱逐最旧的 `event` 条目并写 `callback/queue_dropped` 审计/指标；`task.terminal` 与 `approval.request` 不被静默驱逐。若队列全为受保护条目且已满：该订阅转 `degraded`（`reason=queue_overflow`），停止继续入队并写审计，已有条目保留供 pull；不静默删除受保护通知（代价是新通知可能未入队，客户端应以权威查询兜底，见 §9.2）。
- **投递速率**：每订阅每分钟最多 `rate_limit_per_min` 次 HTTP 尝试（默认 60，含 challenge 之外的投递；challenge 另计），全局每分钟最多 `global_rate_limit_per_min` 次（默认 600），全局并发 `max_in_flight_global` 默认 16、每主机并发默认 4。使用令牌桶；桶空时 `retry_wait` 延后（受条目 TTL 约束），受保护通知优先调度；超限导致的丢弃只可能发生在 `event` 入队/队头溢出，并写 `callback/rate_limited`/`callback/queue_dropped` 审计。
- **订阅配额**：每主体默认最多 4 个回调订阅（含 A2A task 级配置）；每 challenge 默认每主体 10 分钟 5 次、全局 10 分钟 20 次；超限 429 `ERR_CN_RATE_LIMITED` 并写审计。
- **凭据/配置大小**：URL ≤2048，HMAC secret 解码 32–64B，Bearer ≤4096B，通知类型/主题/过滤器限长。
- **清理**：保留期清理扩展涵盖 `callback_inbox`/`callback_subs`/`callback_challenges`；清理不触碰审计链。

## 4. 安全、治理与配额

### 4.1 SSRF 防护策略

回调出站请求全部经统一 `CallbackHTTPClient`，**所有**通知与 challenge 请求必须走同一校验器，禁止任何旁路直连：

1. **URL 语法**：只接受绝对 `https://`；拒绝 userinfo、fragment、query（v1）、空 host、控制字符、超长 URL；host 归一化小写并去尾点；显式端口只允许 443 或 `allowed_ports`（默认只允许 443，以及白名单显式端口如 `8443`）；不允许 IP 简写/八进制/十六进制形式。
2. **解析与 IP 校验**：在建立连接前与 `DialContext` 连接时各解析一次，拒绝任何解析结果为禁止网段的地址：IPv4 `0.0.0.0/8`、`10.0.0.0/8`、`100.64.0.0/10`、`127.0.0.0/8`、`169.254.0.0/16`（含云元数据 `169.254.169.254`）、`172.16.0.0/12`、`192.0.0.0/24`、`192.0.2.0/24`、`192.168.0.0/16`、`198.18.0.0/15`、`198.51.100.0/24`、`203.0.113.0/24`、`224.0.0.0/4`、`240.0.0.0/4`、`255.255.255.255/32`；IPv6 `::/128`、`::1/128`、`::ffff:0:0/96`（按 IPv4 规则检查映射地址）、`64:ff9b::/96`、`100::/64`、`2001:db8::/32`、`fc00::/7`、`fe80::/10`、`ff00::/8`。所有解析结果任一落入禁止网段即拒绝。
3. **白名单与私网例外**：`security.callback_push.allowed_hosts` 可配精确 `host` 或 `host:port` 列表（不允许通配符/URL/路径）；非空时只允许列表内目标且仍执行上述 IP 校验；私网/环回/链路本地目标默认永不投递，只有同时满足 `allow_private=true`、目标精确列在 `allowed_private_hosts`（建议独立于 `allowed_hosts`）时才允许，并写 `callback/config_changed`/`callback/blocked_ssrf` 审计。默认 `enabled=false`、`allow_private=false`、两份白名单为空。宿主 `bot-launcher` 验收若监听 `127.0.0.1`，仅在实验配置显式打开该例外（见 §8 OPEN-03）。
4. **防 DNS rebinding/TOCTOU**：`DialContext` 自己解析并校验全部 IP，选一个通过校验的 IP 直接 `net.Dialer.DialContext(ctx, "tcp", ip:port)`，TLS `ServerName` 仍为原 hostname，避免解析后换 IP；禁用环境代理（`Transport.Proxy = nil`），避免 `HTTP_PROXY` 绕过 IP 校验；不复用未经校验的代理连接。
5. **重定向/响应处理**：`CheckRedirect` 直接返回错误（3xx 视为不可重试失败）；响应体限读 4 KiB 并丢弃；不解析响应执行任何指令；只接受 TLS 1.2+；可选 `security.callback_push.ca_file` 为私有 CA（例如宿主本机回调证书）提供信任根，绝不提供跳过校验/不安全 TLS 开关。
6. **端口/出向限制**：默认只允许 443；其他端口必须显式配置在 `allowed_ports` 且目标在允许列表；部署侧仍建议以出向防火墙/Egress Policy 作为第二道防线（设计文档不依赖单点防护）。
7. **Challenge 防护**：challenge 只在已认证 hello/A2A set 之后触发，先做 URL 策略校验再发请求；受 challenge 频率限制；错误响应只返回通用 `url_blocked`，详细原因只写审计，避免被当作内网扫描器。

### 4.2 认证、凭据与双向认证

- **星核 → 回调接收端**：HMAC-SHA256 签名（必选，见 §2.3）；可选 `Authorization: Bearer <agent 签发凭据>`。两者叠加时构成双向认证：回调接收端验证星核签名/时间戳，星核出示接收端签发的 Bearer；链路本身由 TLS 保护。
- **外部 agent → 星核**：注册、拉取、查询、撤销全部复用既有 IdP 令牌与 `hub.Identity`（从令牌重建 `sub/dept_id/roles/scope/max_sensitivity/jti`）；不新增静态令牌。`client.hello` 内的 `callback` 仅能注册到认证主体自己的 `(sub, client_id)` 命名空间；`callback_id`/`cleanup` 的跨主体访问返回 404/403。
- **凭据存储**：`hmac_secret` 与 `bearer_token` 仅在服务端内存与 bbolt 密文中存在；使用 `security.callback_push.secret_key_file`（默认 `<data_dir>/callback-push.key`，首次启用自动生成，权限 0600）派生的 AES-256-GCM 密钥加密；`GET /callbacks`、审计、日志、错误体、指标、onboarding 手册均不回显；内存中仅在签名时使用并避免 fmt/日志打印；撤销时删除密文。
- **不交换的凭据**：回调信封不携带 IdP token、RequesterToken、审批票据（`ticket`）、带外审批 URL、星核私钥或内部服务凭据；回调 URL 不允许 query 以免把凭据放进 URL。
- **密钥轮换**：外部 agent 重新 hello 提交新 `hmac_secret`/`bearer_token` → 重新 challenge（旧配置保持到成功）；成功后旧密钥立即不再用于新签名；进行中的单个 HTTP 请求使用其开始时的快照，切换后新尝试用新密钥。
- **边界**：v1 不支持回调接收端 mTLS 客户端证书（未来可作为 `callback.credential` 的可选扩展）；`bearer_token` 轮换依赖外部 agent 主动重新 hello，过期订阅需续期。

### 4.3 安全威胁清单与逐条对策

| # | 威胁 | 影响 | 对策 |
| --- | --- | --- | --- |
| T1 | SSRF：回调 URL 指向环回/内网/链路本地/云元数据/IPv6 内网/保留网段 | 借星核探测或访问内网服务/元数据 | 仅 HTTPS；解析+连接两次 IP 校验；完整禁止网段表；默认拒绝；精确白名单 + `allow_private` 双保险；禁重定向；禁代理；独立 `CallbackHTTPClient`（§4.1） |
| T2 | DNS rebinding / TOCTOU 解析到公网后连到内网 | 绕过域名/IP 校验 | `DialContext` 在连接时解析并钉住已校验 IP；TLS `ServerName` 保持原 host；禁代理；连接超时 2s；每次尝试重新校验 |
| T3 | 未验证端点/抢先注册（声明别人 URL 或内部路径） | 窃取通知或伪造接收端 | challenge POST 带 HMAC + 一次性 nonce，接收端必须精确回显 `challenge_id + nonce`；nonce 存哈希、短 TTL、限次/限频率；变更 URL/凭据强制重新 challenge；旧配置待新成功后才切换 |
| T4 | 窃听/篡改/重放通知 | 伪造通知或重放旧通知 | TLS 校验（可选私有 CA，不跳过校验）；HMAC-SHA256 覆盖时间戳+原始 body，常量时间比较；±5 分钟时间窗；每次重试刷新 `ts_ms` 与签名；接收端按稳定 `delivery_id`/`(callback_id,seq)` 去重；可选 agent 签发 Bearer |
| T5 | 凭据泄漏（日志/审计/API/DB 备份） | 攻击者伪造回调或读取通知 | 凭据 AES-256-GCM 密封，密钥文件 0600；不回显/不写日志/审计/指标；URL 禁止 query/fragment/userinfo，审计只记 host+路径哈希；信封不含 ticket/IdP/RequesterToken；撤销删密文 |
| T6 | 身份/租户越权（猜 `callback_id`、读他人收件箱） | 跨用户读取通知或劫持回调 | 订阅归属 `(subject, client_id)` / A2A `(subject, task_id)`；所有端点按认证主体校验拥有权；pull 与回调共用可见性/敏感度裁剪；跨主体统一 404/403 并写 `auth/denied` 审计 |
| T7 | 把回调当授权通道（伪造审批动作/命令注入） | 绕过治理关口 | 回调只发通知与摘要；不含 ticket/OOB 链接/令牌/原始工具参数；审批决定、任务操作、急停/接管仍必须走 IdP REST/WS；回调签名不授予任何权限 |
| T8 | 恶意/故障回调端点拖垮核心（慢响应、无限响应、连接风暴） | 占满 goroutine/连接/队列 | 独立异步 worker，不阻塞 `pollLoop`；连接 2s/总 5s 超时；响应 4 KiB；每主机/全局并发上限；每订阅/全局速率限制；队列深度/TTL；失败退避、死信、降级 pull |
| T9 | 通知风暴/队列耗尽/审计链膨胀 | 存储膨胀、审计链影响业务 | 每订阅队列 512 上限与 24h TTL；事件类型/主题过滤器只收所需；超限优先丢弃旧 `event` 并审计；受保护通知不静默驱逐但可降级停入队；每次尝试一条精简审计且受速率限制（默认 ≤60/min/订阅、600/min 全局） |
| T10 | A2A 配置越权/任务枚举 | 对他人任务注册回调或探测任务是否存在 | A2A 方法复用 IdP 身份与 `QueryTask` 可见性；配置绑定主体+taskId；未知/不可见返回 404；删除/变更仅拥有者；Agent Card 能力只按开关声明 |
| T11 | 配置误开/白名单过宽 | 私网被扫描或通知外泄 | 默认 `enabled=false`/`allow_private=false`/无白名单；启动校验 `ERR_CFG-31`；私有例外独立列表 + 审计；白名单条目精确 host[:port] 禁通配符；每项配置变更写审计 |
| T12 | Challenge 扫描/放大 | 借 challenge 探测大量 URL 或打满出口 | challenge 仅对已认证身份触发；频率上限（主体/全局）；同 URL 单次注册只发一次 challenge（TTL 内最多 3 次退避重试）；只返回通用错误类别；失败计入审计 |
| T13 | 敏感数据过度下发/审批票据泄漏 | 回调接收端/日志持有高敏数据或审批票券 | 复用可见性与敏感度上限裁剪；超限不生成条目（不降级为明文）；situation 只发结构化提示；approval.request 明确排除 ticket/OOB/令牌/原始参数；S2/S3 仅摘要计数 |
| T14 | 审计写入失败造成无记录投递 | 投递不可追溯 | 每次尝试写 `event_type=callback` 审计；`outbox` 补写；`block` 模式写入失败即将该条目置 `dead_letter` 并把订阅降级停投（§3.5）；审计 detail 固定 schema 防止日志注入 |
| T15 | 旧配置/旧凭据残留 | 轮换后旧端点仍收到通知 | URL/凭据变更先新 challenge，成功后原子切换并立即使旧密钥失效；撤销删除密文凭据；过期停止入队与投递；内存缓冲区在替换后丢弃引用 |

### 4.4 治理、自注册与审计闭环

- **自注册**：认证主体在 `client.hello` 中声明自己的 `callback`（或经 A2A `tasks/pushNotificationConfig/set`）即可注册/续期自己的回调订阅，**不需要管理员事先审批**；服务端检查 `security.callback_push.enabled`、身份拥有权、配额与 URL 策略。每次注册/变更/撤销/降级/过期写审计；ops 之后可通过控制面审计与 `GET /hub/v1/callbacks` 观察，无需新增审批队列（回调是通知通道，不产生业务动作）。
- **变更 URL 重新 challenge**：任何 URL 或凭据变更都触发新 challenge（§2.2）；通知范围/过滤器变更在 active 状态下立即生效但写 `callback/config_changed` 审计；非 active 状态一律重新 challenge。
- **审计事件模型（下一刀在 `core/audit` 新增只增类型 `callback`，不改 Record 字段/哈希算法/旧记录解码）**：

| `decision` / 场景 | 触发 | `detail` 固定 JSON 字段（示例，不含敏感值） |
| --- | --- | --- |
| `subscribed` / `config_changed` | hello/A2A 注册或变更 | `{"callback_id","client_id","host","path_sha256","types":[],"topics":[],"state","changed":[],"correlation_id"}` |
| `challenge_sent` / `challenge_succeeded` / `challenge_failed` | challenge 生命周期 | `{"callback_id","challenge_id","attempt","outcome","error_class?","elapsed_ms"}` |
| `delivery_attempt` / `delivered` / `retry` / `dead_letter` | **每次 HTTP 投递尝试**（含最终结果） | `{"callback_id","delivery_id","seq","notification_type","topic","attempt","host","http_status?","outcome","error_class?","elapsed_ms"}` |
| `degraded` / `recovered` / `expired` / `revoked` | 订阅状态变化 | `{"callback_id","previous_state","state","reason","dead_letter_count","queue_depth"}` |
| `blocked_ssrf` / `rate_limited` / `queue_dropped` | 策略/配额拦截 | `{"callback_id?","host?","reason","limit","observed"}`（reason 用枚举类别，不写策略细节/URL 路径） |

  审计顶层字段沿用现有 `Record`：`event_type=callback`、`decision`、`requester_id`/`dept_id`/`principal`（注册归属主体）、`trace_id`/`correlation_id`（能取到时）、`detail` 固定 JSON；`audit.Logger.Append` 的 `failure_mode` 语义不变（outbox 补写；block 模式拒绝继续无审计投递，见 §3.5）。回调 URL 只写 `host` 与 `path_sha256`；不写原始 URL（路径可能含令牌）、查询串、凭据、通知 payload、响应体或异常堆栈。
- **与并行读审计任务的闭环**：并行任务「星门读请求审计补全」（`feat/stargate-read-audit`）正在为外部主体的认证读取增加 `event_type=auth`、`decision=allowed` 的精简 JSON 审计（控制台经 `X-Client-Id: console-web` 识别并首次必记+采样 1/300，外部主体全量）。本设计的外部 agent 交互因此形成完整链路：
  1. 注册/变更：`callback/*`（本设计）；
  2. 主动拉取/查询：`GET /hub/v1/notifications?callback_id=...`、`GET /hub/v1/callbacks`、任务/审批查询 → 读审计任务的 `auth/allowed`；
  3. 被动接收：每次回调投递尝试 → `callback/delivered|retry|dead_letter`（**全量不采样**，受速率上限约束）；
  4. 拒绝：认证/授权拒绝 → 既有 `auth/denied`（R-14，DEC-118）。
  两侧共享 `requester_id/dept_id` 主体语义与固定 JSON `detail` 口径，均进同一条签名审计链；本设计不修改读审计代码，若其字段名/采样细节最终定稿不同，以合并后的 SD 为准。
- **审计可见性**：`GET /hub/v1/audit` 审计链验证覆盖上述 `callback` 记录；`verify valid=true` 为实测验收必查项。

### 4.5 配额与配置草案

配置建议置于 `core.json` 的 `security.callback_push` 下（下一刀实现并登记 SD §8.5、错误码 §8.9；本刀不修改配置代码/运行配置）：

```json
{
  "security": {
    "callback_push": {
      "enabled": false,
      "allowed_hosts": [],
      "allowed_private_hosts": [],
      "allow_private": false,
      "allowed_ports": [443],
      "ca_file": "",
      "secret_key_file": "",
      "challenge_ttl_ms": 60000,
      "subscription_ttl_ms": 86400000,
      "connect_timeout_ms": 2000,
      "request_timeout_ms": 5000,
      "max_attempts": 8,
      "backoff_base_ms": 1000,
      "backoff_max_ms": 300000,
      "timestamp_window_ms": 300000,
      "max_queue_depth": 512,
      "max_queue_age_ms": 86400000,
      "rate_limit_per_min": 60,
      "global_rate_limit_per_min": 600,
      "max_in_flight": 1,
      "max_in_flight_global": 16,
      "max_subscriptions_per_subject": 4,
      "challenge_rate_limit_per_10min": 5,
      "max_body_bytes": 262144
    }
  }
}
```

| 配置项 | 默认 | 说明与校验 |
| --- | --- | --- |
| `enabled` | `false` | 总开关；关闭时忽略 callback 声明（hello 返回 rejected/disabled），不改变既有 WS/pull |
| `allowed_hosts` / `allowed_private_hosts` | `[]` | 精确 `host` 或 `host:port` 白名单；不允许通配符/路径/scheme；`allowed_private_hosts` 为空时私网永不投递 |
| `allow_private` | `false` | 私网/环回例外总闸；为 true 但 `allowed_private_hosts` 为空时启动报 `ERR_CFG-31` |
| `allowed_ports` | `[443]` | 允许的出站端口；必须显式列出非 443 端口（如宿主 bot-launcher 端口） |
| `ca_file` | 空 | 可选额外信任 CA（PEM）；不覆盖系统校验、不允许跳过校验 |
| `secret_key_file` | `<data_dir>/callback-push.key` | 凭据密封密钥文件（0600，自动生成）；`enabled=true` 且为空时用默认路径 |
| `challenge_ttl_ms` | `60000` | 5000–600000；challenge 失效/重试窗口（OPEN-02） |
| `subscription_ttl_ms` | `86400000` | 订阅有效期（天）；hello 续期重置；过期为 expired（OPEN-04） |
| `connect_timeout_ms` / `request_timeout_ms` | `2000` / `5000` | 连接与总请求超时；均为正且 request ≥ connect |
| `max_attempts` / `backoff_base_ms` / `backoff_max_ms` | `8` / `1000` / `300000` | 重试上限与指数退避；base ≤ max |
| `timestamp_window_ms` | `300000` | 防重放时间窗；正数且建议 ≤ 600000 |
| `max_queue_depth` / `max_queue_age_ms` | `512` / `86400000` | 每订阅队列深度与条目 TTL；正整数 |
| `rate_limit_per_min` / `global_rate_limit_per_min` | `60` / `600` | 投递尝试令牌桶速率；positive |
| `max_in_flight` / `max_in_flight_global` | `1` / `16` | 每订阅与全局并发；`max_in_flight` 对应 OPEN-01（默认 1 严格顺序） |
| `max_subscriptions_per_subject` | `4` | 每主体回调订阅上限（含 A2A task 级配置） |
| `challenge_rate_limit_per_10min` | `5` | 每主体 challenge 频率；全局默认 20（可固定/扩展） |
| `max_body_bytes` | `262144` | 回调信封最大字节数；超限不截断、按不可重试失败处理 |

## 5. 与现有订阅 / WS streaming / pull 的关系

### 5.1 三种下行模式对比

| 模式 | 传输与生命周期 | 声明/订阅 | 收件箱与游标 | 确认/重试 | 适用场景 |
| --- | --- | --- | --- | --- | --- |
| WS 实时推送（既有） | `/hub/v1/ws` 会话存续期间；会话 TTL 30min 滑动；断线即失 | `subscription.set{topics,filters}`；`capabilities.push` 协商 | `Session.Out` 容量 256；`subscription.push` 的 `seq` 是内存 hub feed seq，断线/重启重算 | WS 帧无显式逐条 ack；写失败/队满降级到会话内 pull 并写 `push_mode:push->pull` 审计 | 在线 Web/桌面/IM/CLI；低延迟控制与交互消息 |
| 拉取（既有 + 扩展） | WS `subscription.pull` 或 `GET /hub/v1/notifications`；按需拉取 | 会话内 pull 无需额外声明；回调 pull 需已有 `callback_id` | 旧会话 pull：内存 `Session.Pull`，`seq` 从 1 递增、新会话空、上限 1024；回调 pull：bbolt 持久收件箱，`seq` 跨断线/重启保留 | pull 不重试；由客户端 `since_seq` 游标控制；回调 pull 不代替 2xx 确认 | 兜底、离线补拉、回调降级、轮询型客户端 |
| 回调推送（本设计） | HTTPS POST 到 `callback.url`；订阅持久，不要求 WS 在线 | `client.hello` 可选 `callback` + challenge；或 A2A `PushNotificationConfig`；通知类型/主题过滤 | 每订阅 bbolt 持久收件箱与单调 `seq`；`delivery_id` 幂等；与回调 pull 共用 | 每订阅单并发顺序投递（OPEN-01）；HTTP 2xx ack；失败退避重试、死信、降级 pull | 不常驻外部 agent、A2A 客户端、离线通知与唤醒 |

### 5.2 共存与路由规则

1. **同主体同 `client_id` 的通道选择**：外部 agent 在 hello 声明了 `callback` 且 `callback` 状态为 `active` 时，匹配其 `notify` 范围（types × topics × filters）且通过可见性/敏感度裁剪的事件 → 写入回调持久收件箱并由回调 worker 投递；**同一事件不再经该主体的 WS 会话重复发送**（`subscription.push`/`task.terminal`/`approval.request`/`notice.proactive` 等匹配事件抑制 WS 推送），从源头避免双通道重复。未声明 callback、callback 为 `challenge_pending`/`rejected`/`expired`/`revoked`，或事件不在 `notify` 范围内时，沿用既有 WS 推送路径（会话在线且支持 push；否则会话 pull）。
2. **`degraded` 时**：回调停止自动 HTTP 投递；若该主体仍有在线 WS 会话，仍可按既有规则接收 WS 推送/会话 pull；离线时用 `GET /hub/v1/notifications?callback_id=...&since_seq=...` 从持久收件箱补拉。降级不会删除收件箱数据。
3. **`capabilities.push` 与降级审计不变**：旧客户端 capabilities 协商、`push_mode:push->pull` 降级记录与 `server.welcome` 字段保持原样；回调声明不修改 `capabilities.push` 值、不产生旧式 push 降级审计；回调自身状态变化走 `callback/*` 审计与 `callback.status`。
4. **pull 与回调互不替代、不互相确认**：同一收件箱两种读法，客户端以 `delivery_id`/`seq` 去重；pull 始终可用（`callback_id` 存在且在保留期/未撤销前），不因 pull 读取而跳过回调重试，也不因回调成功而删除 pull 仍应可见的 TTL 内条目（`delivered` 条目在 TTL 内可被 pull 读到，便于核对）。
5. **旧客户端逐字兼容**：不发送 `callback` 的 hello 不产生 `welcome.callback`、不收到 `callback.status`；`GET /hub/v1/notifications` 不带 `callback_id` 时仍走 `findSessionForIdentity` + `ReadPull` 旧路径；WS `subscription.pull` 不带 `callback_id` 时仍走 `Session.ReadPull`；`subscription.set/push/pull` 行为与错误码不变。
6. **同时声明 WS 订阅与回调**：允许同一 hello 同时设置 `subscription.set` 与 `callback`；匹配回调范围的事件只走回调（见规则 1），非回调范围的事件（如客户端只订阅了 `funnel` 但回调只含 `task.terminal`）仍可由 WS 订阅推送/会话 pull 接收；两者互不覆盖订阅表（回调 `notify` 独立于 `subscription.set`，但共用相同的可见性/过滤器语义）。

### 5.3 seq 语义对照

| 序号名 | 归属/存储 | 生命周期 | 用途 |
| --- | --- | --- | --- |
| hub feed `seq` | `core/hub.Service.events` 内存环形（保留最近 1024） | 进程重启归零；40ms 轮询派生 | 现有 WS `subscription.push`/会话内事件增量；不作为持久回调游标 |
| 会话 pull `seq` | `northbound.Session.PullSeq` 内存 | 单 WS 会话；TTL/断线清理；新会话从 1 开始 | 旧 `subscription.pull` / 不带 `callback_id` 的 `GET /hub/v1/notifications` |
| 回调收件箱 `seq` | `callback_inbox` bbolt（每订阅） | 跨 WS 断线、跨星核重启保留；TTL 清理 | 回调信封 `seq`、`X-Dubhe-Seq`、回调 pull `since_seq`/`latest_seq`、`delivery_id` 派生、审计对账 |

三套序号互不混用：回调收件箱 `seq` 是持久通知序号，与 hub feed `seq` 不要求相等；`trace_id`（若事件带）与 `delivery_id` 用于跨日志/审计关联。

### 5.4 降级与恢复路径

- 回调正常：持久收件箱 → worker 投递 → 2xx → `delivered`；pull 可读但不影响投递。
- 回调失败：可重试 → `retry_wait` 退避；达上限/永久失败 → `dead_letter`（条目保留、pull 可读）；401/403 或死信阈值/队满 → 订阅 `degraded`，停回调。
- 离线兜底：agent 随时可用 `GET /hub/v1/notifications?callback_id=...&since_seq=...`（带自身 IdP token）从持久收件箱拉取；即使回调从未成功或已降级，只要订阅/条目未过期仍可拉取；拉取读取受读审计（`auth/allowed`，并行任务）覆盖。
- 恢复：agent 重新 hello（同配置 active 只续期；degraded/expired 或 URL/凭据变化则 challenge）或 A2A set + challenge 成功 → active；worker 继续未终态条目；`dead_letter` 保持终态（需要时通过 pull 处理后由客户端自行推进其业务状态，下一刀可扩展显式重放）。

## 6. A2A PushNotificationConfig 对齐

### 6.1 映射到同一管道

A2A 客户端通过既有 JSON-RPC `POST /hub/v1/a2a`（别名 `/a2a/v1`，`Authorization: Bearer <IdP token>`）配置回调。新增方法（兼容既有大小写别名风格）：

- `tasks/pushNotificationConfig/set`（别名 `pushNotificationConfig/set`）
- `tasks/pushNotificationConfig/get`（别名 `pushNotificationConfig/get`）
- `tasks/pushNotificationConfig/list`（别名 `pushNotificationConfig/list`）
- `tasks/pushNotificationConfig/delete`（别名 `pushNotificationConfig/delete`）
- 以及 `SendMessage`/`message/send` 参数中可选的 `configuration.pushNotificationConfig`：与 set 同语义，绑定到本次返回任务。

| A2A 字段/参数 | 映射到回调管道 | 说明 |
| --- | --- | --- |
| `taskId` | 订阅作用域 `filters.task_id = taskId`；`topics=["tasks","approvals"]`；`types=["event","task.terminal","approval.request"]`；`wire_profile="a2a.task.v1"` | 需通过 `QueryTask` 可见性校验（请求人或授权角色；不可见/不存在返回 JSON-RPC 错误，不泄漏任务存在性） |
| `pushNotificationConfig.id` | `callback_id`（客户端建议 ID；省略则服务端生成 `cb-...`） | 同一 `(subject, taskId)` 下唯一；重复 id 且字段不同 → 409 `ERR_CN_CONFLICT`；保留归属校验 |
| `pushNotificationConfig.url` | `callback.url` | 完全复用 HTTPS/SSRF/白名单/防 DNS rebinding/challenge 规则 |
| `pushNotificationConfig.token` | `callback.credential.bearer_token` | 作为 `Authorization: Bearer` 发送到 A2A 回调 URL；a2a 标准字段，不回显/不审计 |
| `pushNotificationConfig.authentication` | 仅接受 `Bearer` scheme（可取 credentials 作 `bearer_token` 等价物） | 其它 scheme 不支持 → JSON-RPC error（`ERR_CN_UNSUPPORTED_TYPE`），不静默忽略 |
| `pushNotificationConfig.signingSecret`（Dubhe 扩展，可选） | `callback.credential.hmac_secret` | 若省略，服务端随机生成 32B HMAC secret，并在 `set` 响应扩展字段 `signingSecret` 返回一次（后续不回显，`get/list` 永不返回）；客户端保存后用于验签 |
| 响应扩展 | `state`（`challenge_pending`/`active`/`rejected`）、`challenge_id`、`expires_at_ms`、`signingSecret?`（仅生成时一次） | 保留 A2A 基本响应形状 `{taskId, pushNotificationConfig{...}}` 并附加这些字段；challenge 由外部接收端按 §2.2 回显完成，客户端可用 get/list 或 `GET /hub/v1/callbacks` 查询状态 |

### 6.2 线格式与生命周期

- **线格式**：`wire_profile=a2a.task.v1` 时，回调 POST 的 body 是 A2A Task 对象（根字段 `id/contextId/kind/status/artifacts/metadata`，由星门 `a2a.BuildTask` 从该任务权威状态生成/裁剪），不再外包一层 `callback.v1`；请求头仍携带 `X-Dubhe-Callback-Id`、`X-Dubhe-Delivery-Id`、`X-Dubhe-Seq`、`X-Dubhe-Notification-Type`、`X-Dubhe-Timestamp`、`X-Dubhe-Signature` 与可选 `Authorization: Bearer`；HMAC 签名覆盖实际发送的 Task JSON 原始字节。这样标准 A2A 客户端无需解析自定义信封即可消费 Task 对象，同时 Dubhe 侧验签/序列/审计仍统一。
- **触发映射**：A2A 配置绑定 taskId 后，匹配事件（任务状态变更、终态、待审批）写入与原生相同的收件箱；投递时按订阅主体重新校验任务可见性并构造 Task 快照；任务不可见/不存在按不可重试失败入死信并审计。
- **权限/生命周期**：`set/get/list/delete` 全部要求 Bearer IdP 身份并校验任务可见性与配置归属；`delete` 删除凭据并停止投递；`list` 返回该任务的配置（不含 token/signingSecret）；订阅配额（每主体 4 个）与原生共享；`GET /hub/v1/callbacks` 同时可见 `source=a2a`、`task_id`、`wire_profile` 摘要。
- **Agent Card**：`/.well-known/agent-card.json` 的 `capabilities.pushNotifications` 从固定 `false` 改为**动态**：`security.callback_push.enabled && northbound 已启用` 时为 `true`，否则 `false`；其余 Agent Card 字段不变，旧客户端不受影响。
- **未实现边界**：A2A `pushNotificationConfig` 的签名 secret 扩展为 Dubhe 兼容扩展；非支持 `authentication.schemes` 显式拒绝；A2A push 的流式/多任务聚合不在本设计范围。

## 7. 测试方案与验收

### 7.1 单元测试清单（下一刀实现，全部零注释）

| 测试点 | 文件建议（概念命名） | 断言要点 |
| --- | --- | --- |
| hello 回调声明与向后兼容 | `northbound/callback_protocol_test.go` | 无 `callback` 的 hello/welcome 与旧行为一致；callback 字段枚举/必填/类型非法 400；`capabilities.push` 语义不变；重复 hello 仍 400；welcome.callback 字段只在声明时出现 |
| URL/SSRF 策略 | `northbound/callback_url_test.go` | https-only、query/fragment/userinfo 拒绝、私网/环回/链路本地/元数据/CGNAT/IPv6 ULA/映射地址拒绝、DNS 解析私网拒绝、重定向拒绝、代理禁用、白名单精确匹配、`allow_private` 双闸、端口校验、`err_cfg` 校验 |
| challenge 握手 | `northbound/callback_challenge_test.go` | 正确 nonce 回显激活；错误/缺失/过期 nonce 拒绝；超时/重试上限；变更 URL/凭据重新 challenge；失败保留旧 active、成功原子切换；审计事件与状态推送 |
| 签名与时间窗 | `northbound/callback_signature_test.go` | HMAC 向量与常量时间比较；篡改 body/ts/attempt 失败；时间窗边界；重试刷新 ts/attempt 但 delivery_id 不变；可选 Bearer 头仅在配置时出现；secret 不出现在任何返回/日志 |
| 收件箱、seq 与 pull | `northbound/callback_inbox_test.go` | 每订阅 seq 单调持久（重启/重连恢复）；delivery_id 确定性；`since_seq` pull 返回相同条目且不改变投递状态；重复入队不覆盖；TTL/队列深度/溢出策略；`GET /callbacks` 不泄密 |
| 重试/退避/死信/降级 | `northbound/callback_delivery_test.go` | 2xx delivered；可重试状态/网络错误的指数退避与 Retry-After 上限；4xx/3xx 不可重试；max_attempts 后 dead_letter 保留可 pull；401/403/阈值触发 degraded；re-challenge 恢复；审计失败 outbox/block 行为 |
| 配额与速率 | `northbound/callback_quota_test.go` | 每主题/全局速率令牌桶；队列上限与受保护通知保留；每主体订阅上限、challenge 频率；超限审计；空/默认配置行为 |
| 审计链与读审计衔接 | `tests/callback_audit_test.go` | 每次尝试各一条 `callback` 审计；detail 固定字段/无密钥/无 URL 路径/无 payload；链 valid；与 `auth/allowed` 读审计并存验证 |
| A2A 映射 | `northbound/adapters/a2a/push_config_test.go` | set/get/list/delete、字段映射、任务可见性/归属、重复 id 冲突、bearer 与一次性 signingSecret、Agent Card pushNotifications 开关、Task 载荷与签名头 |
| 通道优先级 | `tests/callback_channels_test.go` | callback active 时同事件抑制 WS 重复推送；degraded/无 callback 时 WS/pull 仍工作；pull 与回调共存幂等；三套 seq 不混用 |

### 7.2 E2E 场景

1. **注册→推送→验签→pull 对账**：启动真实 app + 测试 HTTPS 回调接收端；mint 开发态 IdP token；WS hello 声明 callback；接收端验证 HMAC challenge 并回显 nonce；`callback.status active`；触发任务终态、待审批请求与订阅事件（`funnel`/`situation` 等按范围）；接收端校验签名/时间戳/`seq`/`notification_type`/裁剪负载；返回 2xx；断言收件箱 `delivered`、pull `since_seq` 返回同 seq、审计链含 callback 记录且 `valid=true`。
2. **断线补投与幂等**：注册后关闭 WS；触发多条通知；回调接收端前两次返回 500/超时后恢复；断言重试同 `delivery_id`、刷新 `ts_ms`/`attempt`；重连同一配置 hello 不重复 challenge 且复用 `callback_id`/seq；pull 从旧游标补拉不漏不重（接收端以 delivery_id 去重）；再触发新事件继续推送。
3. **死信→降级→pull 兜底→恢复**：接收端持续 500 或 401；断言 `max_attempts` 后 `dead_letter`、订阅 `degraded`、停止更多回调；`GET /hub/v1/notifications?callback_id=...&since_seq=` 仍能读到队列/死信条目（按 TTL）；重新 hello + challenge 成功后恢复 active 且新事件继续投递，死信保持可读；审计记录完整。
4. **SSRF 负例**：分别在 hello/A2A set 里尝试 `http://`、`127.0.0.1`、`169.254.169.254`、私网段、解析到私网的域名、指向本地监听的 302 重定向；断言无任何内部监听请求命中，`blocked_ssrf` 审计/通用错误；白名单+`allow_private=true` 精确允许时才放行受控测试端点。
5. **pull 兜底与三模式共存**：同一身份同时订阅 WS 与 callback；断言匹配事件只到一处（回调），非匹配主题仍走 WS；WS 断开后回调继续、pull 可补；回调降级后 WS/pull 可用；旧客户端（无 callback）全流程回归不变。
6. **A2A PushNotificationConfig**：经 `/hub/v1/a2a` 对任务 set 配置（带 token）、完成 challenge；任务进入 waiting_approval/终态时收到 A2A Task 根对象 POST，验签+Bearer 校验通过；get/list/delete 正常；删除后不再投递；Agent Card `pushNotifications=true`（开关关闭时为 false）。
7. **配额/风暴**：短时注入超速率/超队列事件；断言 `event` 被丢弃并写 `callback/rate_limited`/`queue_dropped` 审计，`task.terminal`/`approval.request` 不被静默驱逐；队列满且无普通事件时订阅降级停入队；恢复后 pull 可读；审计链仍 valid。
8. **读审计闭环**：外部主体调用 `GET /hub/v1/notifications?callback_id=...` 产生 `auth/allowed`（按并行任务定稿的字段/采样规则），与回调 `callback/*` 审计在同一链；控制台 `X-Client-Id: console-web` 采样不适用于外部 agent。

### 7.3 实测验收（宿主 agent `bot-launcher` 第一个回调客户端）

- **前置条件与分工**：宿主 agent `bot-launcher` 提供 HTTPS 回调接收端（支持校验 HMAC、可选 Bearer、回显 challenge、按 `delivery_id` 去重、返回 2xx/指定错误码）；若其当前只能 HTTP/无签名能力，下一刀先补 bot-launcher 侧接收器（属宿主侧，不属本仓库代码），并在证据中记录其配置/证书指纹。实验部署（cabin1 或专用测试星核）显式开启 `security.callback_push.enabled=true`，按需配置精确白名单（本机回环需 `allow_private=true` + `allowed_private_hosts` + `allowed_ports`，仅实验配置，见 OPEN-03），并配置 `ca_file` 或系统信任其回调证书。
- **验收步骤**：
  1. 启动星核并记录审计基线（`GET /api/audit/verify` 或 `/hub/v1/audit` valid）。
  2. 用既有 `scripts/idp-mint` 铸造 bot-launcher 主体开发态 IdP 令牌；WS 建立会话发送带 `callback` 的 hello；bot-launcher 收到 challenge POST，校验 HMAC/时间戳/Bearer，回显 `challenge_id + nonce`；确认 `callback.status active` 与 `callback/challenge_succeeded` 审计。
  3. 断开 WS（模拟非驻留），通过真实意图/任务/审批场景触发 `task.terminal` 与 `approval.request`（至少各 1 条）及 1 条普通订阅事件；bot-launcher 收到 POST，逐条验签/验时间窗/解码/校验裁剪字段，并返回 2xx；验证回调信封不含 ticket/令牌/密钥；用 `GET /hub/v1/notifications?callback_id=...&since_seq=...` 对账同 `seq`；验证 `delivery_id` 幂等。
  4. 故障演练：停止 bot-launcher 或将接收端临时切到 500/超时，触发通知验证指数退避重试与 `retry` 审计；持续失败触发 `dead_letter`/`degraded`，用 pull 读取兜底；恢复接收端并重新 hello/challenge，验证后续通知恢复、死信留存可读；如需也可用 401 验证立即降级。
  5. 核对 `GET /hub/v1/audit` 链 `valid=true`，审计包含全部 `callback/*` 尝试记录与 pull 读审计；记录计数与哈希摘要；导出证据（脱敏，无密钥/令牌/完整 URL 查询串）至 `var/callback-push-evidence/`（含 check 日志、bot-launcher 验收报告、审计验证 JSON、配置脱敏快照）。
- **通过标准**：challenge 成功并可复现拒绝路径；至少 3 类通知（普通事件/任务终态/审批请求）收到并可验签；断线后补拉与回调续投成功且按 delivery_id 无重复业务处理；死信/pull 兜底与恢复路径通过；审计链 valid 且无密钥泄漏；旧 WS/pull/E2E 回归全过。

### 7.4 门禁与证据

- 本刀（仅文档）：`GOMAXPROCS=2 go run ./scripts/check` 全量日志通过（记录见 §10.3），不部署、VM 零变更、不改产品代码。
- 下一刀（实现）：按测试文件跑单测与 E2E；完整 `GOMAXPROCS=2 go run ./scripts/check` 全量日志、`go run ./scripts/check -race -skip-demo` 全量日志；实测验收证据与审计链校验；零注释（`commentlint` 通过）；不引入新依赖。

## 8. 待用户拍板的设计取舍

| 编号 | 取舍点 | 选项与代价 | 建议默认 |
| --- | --- | --- | --- |
| OPEN-01 | **严格顺序 vs 并行投递** | A. 每订阅单并发严格按 seq 顺序：实现简单、游标/幂等清晰；慢端点/退避会阻塞后续通知，毒丸需死信释放队头。B. 每订阅有界并行（如 2–4）：吞吐更好、审批不被普通事件阻塞；需处理乱序确认/连续水位窗口，测试复杂度更高 | 建议 A（严格顺序，`max_in_flight=1`）；`task.terminal`/`approval.request` 可后续再加独立快车道；用户可指定 B 及并发上限 |
| OPEN-02 | **challenge 失效时间与重试** | TTL 默认 60s（可配 5s–600s）；TTL 内最多 3 次退避重试。短 TTL 降低探测窗口但慢回调更易失败；长 TTL 容错但 pending 状态更久 | 建议 TTL 60s、3 次（首试+1s/2s 重试）；用户可定 30s/120s 等 |
| OPEN-03 | **私网/回环白名单例外（bot-launcher 宿主机）** | 默认禁私网/环回；若 bot-launcher 监听 `127.0.0.1`/VM 私网，需要 `allow_private=true` + `allowed_private_hosts` 精确例外（建议仅实验/宿主配置，生产默认关闭）；或者要求回调端点暴露公网 HTTPS。前者方便验收但扩大攻击面（靠白名单+审计+出口策略约束） | 建议保留双闸例外（默认关闭），仅在 cabin1 宿主验收配置显式开启并锁精确 `host:port`；生产是否允许该例外请用户拍板 |
| OPEN-04 | **回调订阅有效期 TTL** | 默认 24h 滑动（每次 hello 续期），降低 IdP 权限快照滞后；过短导致非驻留 agent 频繁重连，过长导致角色/授权变更滞后 | 建议 24h 滑动续期；用户可要求 7d 或更长 |
| OPEN-05 | **A2A 回调 payload 形态** | A. `a2a.task.v1`：body 根为 A2A Task 对象，复用同一投递/头/签名/审计管道（标准 A2A 客户端可直读）；B. 全部统一 `callback.v1` 信封（一致但 A2A 客户端需适配） | 建议 A + 同一管道头/HMAC；A2A HMAC secret 服务端生成并在 set 返回一次 |
| OPEN-06 | **死信/降级/配额默认值** | `max_attempts=8`、退避 1s–5min ±20%、时间窗 5min、401/403 或 10 分钟内 3 条死信触发 degraded、队列 512/24h、60/min/订阅与 600/min 全局。阈值越低越早降级保护核心但可能误降级；越高越容错但队列和审计压力更大 | 建议采用上述默认；用户可调整阈值/时间窗 |

## 9. 下一刀实现工作包与边界

### 9.1 工作包（仅规划，本刀不改代码）

1. **配置、存储与凭据**：`core/config` 增 `security.callback_push`（`ERR_CFG-31` 校验）；`core/store` 新增 `callback_subs`/`callback_inbox`/`callback_challenges` 与 TBL-C 登记；AES-GCM 密封凭据与密钥文件；`retention` 扩展清理。
2. **协议与注册**：`northbound` 处理 hello `callback`、`server.welcome.callback`、`callback.status`、challenge 校验器/状态机、`GET /hub/v1/callbacks`、`DELETE /hub/v1/callbacks/{id}`、`GET /hub/v1/notifications` 与 `subscription.pull` 的 `callback_id` 扩展。
3. **投递 worker 与出站安全**：事件匹配/入队（复用可见性裁剪与过滤器）、持久 seq/delivery_id、worker 租约与状态机、`CallbackHTTPClient`（SSRF/DNS 钉住/禁代理/禁重定向/TLS/超时）、HMAC/时间戳/Bearer 头、重试退避/死信/降级、速率与队列限额、指标/日志脱敏。
4. **审计与读审计衔接**：`core/audit` 新增只增 `TypeCallback="callback"`；固定 detail schema；outbox/block 行为；与并行任务合并后的 `auth/allowed` 共同验证闭环。
5. **A2A 与手册**：`northbound/adapters/a2a` 新增 push config 方法、Task 载荷 profile、Agent Card 动态 `pushNotifications`；`scripts/docsgen/build-onboarding.mjs` 增 §3.11 手册章节与契约测试；SD/roadmap 契约主表、TBL-C、§8.5/§8.9/§10 同步并重建 HTML。
6. **测试与验收**：§7 单测/E2E/回归；`go run ./scripts/check` 与 `-race -skip-demo` 全量日志；宿主 `bot-launcher` 首次实测与证据 `var/callback-push-evidence/`。

### 9.2 边界与残余（诚实）

- **At-least-once**：重复回调、回调和 pull 重叠是预期；接收端必须幂等（`delivery_id`/`seq`），不承诺 exactly-once。
- **核心重启窗口**：已入 `callback_inbox` 的条目、订阅、seq、challenge 持久；`hub.PollEvents` 仍未持久化，星核在 40ms 轮询入队前崩溃可能丢失未入队的派生通知（与现有 WS 推送同一边界），以任务/审批权威查询补偿；本设计不修改 hub feed 持久化。
- **单实例**：回调调度依赖 bbolt 单进程锁；星门目前单实例部署，多实例共享收件箱/选主/跨核去重为后续边界。
- **身份快照滞后**：订阅按最近一次 hello/A2A set 的身份快照与上限入队，直到 TTL 到期或重新注册；TTL 默认 24h，缩短 TTL 可降低滞后但增加重连；权限撤销/角色变化即时性依赖既有 IdP token 过期及重新注册。
- **凭据密钥**：AES-GCM 密钥为本地文件（0600），未接 KMS/HSM；备份包含数据目录时需同时保护密钥文件；密钥丢失需外部 agent 重新 hello 提交凭据（旧密文不可解）。
- **回调出站 mTLS**：v1 未实现；需要更强双向认证的部署可等待后续扩展或依赖 HMAC+Bearer+TLS。
- **A2A 兼容**：`signingSecret` 返回扩展字段与 push config 状态字段为 Dubhe 扩展；标准 A2A 客户端可忽略，但 HMAC 校验需按本设计头实现或仅依赖 TLS+token。
- **bot-launcher 前置**：宿主 `bot-launcher` 的 HTTPS 接收端/验签/去重能力属宿主侧前置，不在本仓库代码内；若不具备则需先补宿主侧接收器再实测。
- **控制台 UI**：本设计不新增控制台页面；后续展示以 `GET /hub/v1/callbacks` 与审计数据为源，遵循 DEC-131 概念命名。

## 10. DEC 登记、roadmap 增量与本刀记录

### 10.1 DEC-138（已登记至 SD §10）

`DEC-138`：星门下行回调推送设计定稿（R-21；用户 2026-12-29 23:46 确认要做「缺的那块」；本刀只设计不改代码）。登记内容：六块设计（`client.hello` 可选回调声明 + challenge 防控制权、持久回调收件箱/seq 与 pull 共存、`callback.v1` 信封/HMAC/时间戳/重试/死信/pull 降级、SSRF/双向认证/每次投递 `callback` 审计与读审计闭环、requester 自注册与配额、A2A PushNotificationConfig 同管道、单测/E2E/bot-launcher 验收）；待用户拍板 6 项（OPEN-01..06）；文档 `docs/design/stargate-callback-push.md`/`.html`；未实现、未改产品代码、未部署。

### 10.2 roadmap R-21（已登记至 roadmap §1.4 / §6）

`R-21`：星门下行回调推送（设计定稿，待用户拍板；下一刀实现）——主要落点 `northbound/callback_*`、`core/config`（`security.callback_push`）、`core/store`（callback 桶）、`core/audit`（`callback` 事件类型）、`northbound/adapters/a2a`（PushNotificationConfig）、`scripts/docsgen/build-onboarding.mjs`（手册章节）、`tests/callback_*_test.go`；当前状态：设计完成（2026-12-29，DEC-138，未实现）；已登记本设计文档与 §8 待拍板项。

### 10.3 本刀变更、验证与并行记录

- 变更文件（仅文档）：`docs/design/stargate-callback-push.md`/`.html`（新增）；`docs/design/system-design.md`/`.html`（§10 新增 DEC-138 行）；`docs/design/roadmap.md`/`.html`（§1.1 进度补充、§1.4 R-21 行、§6 状态表行）。未改 `scripts/docsgen/build.mjs`、任何产品代码、配置或部署；未部署、VM 零变更；未改 `docs/onboarding/`（手册章节仅在本设计 §2.7 草案，下一刀实现生成器同步）。
- 验证：`GOMAXPROCS=2 go run ./scripts/check` → `[check] PASS`（`generate`/`gofmt`/`go vet`/`go test`（`agentos/tests` 142.420s）/`checkimports`/`commentlint` 含 `--include-build`/`complexity`/`eval` EVAL PASS/`run-demo` DEMO PASS；全量日志 `var/callback-push-evidence/check.log`，sha256 `560692b5bd196dc4b556fa04c55460a6c28451ac3ab37b16dfc0bbd56707d191`）；新文档与生成 HTML 均为 UTF-8 无 BOM/LF，HTML 自包含无外网资源；未部署、未改产品代码、VM 零变更。
- 并行记录：开工前核查读审计任务会话 `started`、worktree `.worktrees/stargate-read-audit`、分支 `feat/stargate-read-audit`，在改 `core/hub/auth.go`、`northbound/{auth,server}.go`、`web/console/js/{api/client.js,lib/format.js}` 等代码，未改 `docs/design/`；本刀 worktree `.worktrees/stargate-callback-push`、分支 `docs/stargate-callback-push`，双方文件不冲突；读审计口径以并行任务最终合并结果为准（§4.4 已约定衔接）。
