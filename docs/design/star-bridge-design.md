# 天枢 · Dubhe 星桥设计定稿（StarBridge）

> 状态：设计定稿 · 2026-12-28（R-19 批次 0；同日按批次 1–3 实施，实装口径以本节与 SD DEC-134 为准）
> 依据：用户 2026-12-28 14:46 定「星桥要做完整实现」——星桥从概念层转为一等机制，推翻此前「星云/星桥维持概念层」口径中的星桥部分；**星云多核生态仍留概念层**
> 关联：`docs/architecture-v7.md` §0.1 / §4.5 / §5.1 / §5.4 / §13（D52、VC-15）；`docs/design/system-design.md` §5.1 MOD-38、§7.2、§8.3、§8.5、§8.9、§10 DEC-134；`docs/design/roadmap.md` §1.4 R-19
> 概念输入：v7 §0.1/§5.4 星桥定义、v6 §3.2 星桥联邦章节（仅作概念输入，机制以本定稿为准）；体例参照 `docs/design/self-anchor-design.md`
> 说明：本文不含任何密钥、令牌、私钥或凭据值。

## 0. 结论速览

| 维度 | 定稿结论 |
| --- | --- |
| 定位 | **星桥（StarBridge）是一等横向触点组件**：随 agentd 进程内运行（`core/bridge`，MOD-38），连接两个星体（各自独立的 agentd 实例）；**不承担编排**——发起核编排器唯一持有整体任务状态，目标核把委托作为本地任务执行 |
| 传输承载 | **复用星门北向 HTTPS 监听（星门 TLS）+ 桥专属 REST 语义层**，挂载 `/hub/v1/bridge/*`；不新增监听端口、不新增协议栈、不改南向 `tp.v1` proto、不动 A2A JSON-RPC 接口；星门 TLS 为单向时对等身份由**桥身份令牌**承担 |
| 对等身份 | 每核一把独立 ed25519 桥身份密钥（`bridge.key_file`，0600）+ `bridge_id`；每次桥请求携带短时效桥身份令牌（`bridge1.<payload>.<sig>`，iss/aud/时间窗/jti 防重放）；对端公钥与端点由 `bridge.peers[]` 显式配置，未配置即拒绝 |
| 能力目录交换 | `hello` 握手双向交换**受限能力目录**（仅 `delegate_allowed_skills` 白名单内且当前在线注册的 skill 元数据 + 核心摘要）；不含工具实现、凭证、审批记录；目录快照持久化在 `kv`，供发起核展示与状态查询 |
| 跨核任务委托链 | 发起核意图 → **发起核审批** → 桥传递 → 目标核受理（本地新任务 + 本地受限身份 `bridge:<peer>`）→ **目标核审批** → 目标核执行 → 回执回传（桥签名回执，绑定发起核 task/run/step/args_digest/idempotency_key）→ 发起核对账（验签、绑定、`receipt`/`reconcile matched` 审计）；**双治理关口、语义不降级**：不跨核透传用户 IdP 令牌或审批凭证，目标核审批人是目标核审批人，发起核不能代签 |
| 事件过桥 | 本地事件日志按 `(seq)` 游标批量过桥：**敏感度裁剪**（未标注按 S3；超过 `peers[].max_sensitivity`（默认 S1）不过桥、只计 blocked）+ **部门隔离**（事件部门取 `payload.dept_id`，缺失回退触点 `owner_dept`，未知或不在 `peers[].allowed_depts` 一律不过桥）；接收端二次校验 + 按 `(peer, seq)` 幂等入库到桥收件箱（**不注入本地事件日志/漏斗/触发器**，避免跨核自动触发与回环） |
| 态势过桥 | 只读摘要：目标核按对端 `allowed_depts` + `max_sensitivity` 逐部门调用态势查询并裁剪敏感度，只返回计数 / 系统健康与异常计数 / 严重度分布；不含实体明文、边、更正能力；对端拉取后仅存只读快照 |
| 断线续传 | 过桥游标 `bridge:cursor:<peer>` 仅在收到对端 `ack_seq` 后推进；断线期间不推进、不丢；接收端按 `(peer, seq)` 去重，重复批次只回重复计数、不重复入库；委托以 `delegation_id` 幂等受理，发起核以命令 `idempotency_key` 幂等重放 |
| 桥隔离 | 控制面 `POST /api/admin/bridge/peers/{id}/quarantine`（`ops` 角色）显式隔离对端桥身份并持久化：拒绝该对端全部入站（403 `ERR_BRIDGE_QUARANTINED` + 审计）、停止出站/过桥、隔离本地关联在途任务（发往该对端的在途委托 + 来自该对端的受托任务）并取消其待决审批、新委托在发起核直接拒绝（不发网络请求）、事件/态势停传；`unquarantine` 后重连并按游标续传（不丢不重）。对端吊销 = 从 `peers[]` 移除或轮换对端公钥（旧令牌验签失败 401） |
| 对端脑死亡 | 心跳失败 → `disconnected`；未受理的新委托快速失败（`peer_unavailable`，无副作用）；已受理的在途委托无法推进，超时回 `unknown` 回执进入发起核对账，对账查询对端状态；对端恢复后按 `executed`/`not_executed` 收敛，仍不明转 `unknown` 人工判定；不自动重试写操作、不自动二次委托 |
| 与 v7 对齐 | 星桥：**概念保留 → 机制实现**（v7 §0.1/§4.5/§5.1/§5.4/§13 同步，D52、VC-15）；星云（多星体联邦生态、跨体结算、多租户、元数据注册中心持久权威目录）**仍留概念层**；代码/协议标识符不改名（P-07） |
| 控制台 | 总图大屏与运维配置页按类型显示「星桥」连接（对端核心、已连接/离线/已隔离、事件/委托计数、只读态势摘要）；遵循 DEC-131：界面用具体概念、内部枚举不出界面、机器层标识符不变 |
| 决定 | SD DEC-134（按 2026-12-26 授权自行决定、待用户复核）；roadmap R-19（批次 1–3 执行记录） |
| 粗估 | 全量 16–24 人日（桥核心与双审批链 6–9、事件/态势过桥与韧性 5–7、真双机部署与演练 3–5、测试/文档/证据 2–3）；本轮 R-19 按批次 1–3 实际落地 |

## 1. 定位与边界

### 1.1 是什么

**星桥**是触点三类（星锚 / 星桥 / 星门）中的**横向触点**：星体与星体之间的连接。它把两个各自独立运行、独立存储、独立治理的 Agent OS 星体（各自一个 agentd 实例）连起来，提供三件事：

1. **对等连接**：桥身份互认、能力目录交换、心跳与断线重连、显式隔离。
2. **跨核任务委托**：发起核把一个意图委托给目标核，在双方各自治理关口下执行并回传结果与回执，发起核对账。
3. **受控数据过桥**：按敏感度与部门裁剪后的事件与只读态势摘要（不是全量数据同步）。

### 1.2 不是什么

- **不承担编排**：整体任务状态机只属于发起核编排器；目标核只执行本地任务（child task），不得反向驱动发起核编排。star bridge 不做跨核 child run 调度、不做跨体配额/结算/多租户。
- **不是星云**：星云（多星体联邦生态、目录、结算、统一控制面）仍为概念层，本次不实现、不启用；星桥只解决两核之间的连接与委托。
- **不绕过目标核治理**：目标核收到的委托是本地新任务，走目标核自己的规划、审批、急停/接管、执行、回执、对账与审计；星桥不携带、不重放发起核的审批凭证来代替目标核审批。
- **不是数据总线**：事件过桥是筛选后的观察流（进收件箱），不注入本地事件日志、漏斗或触发器；态势过桥只读且仅摘要。
- **不改南向/北向既有语义**：`touchpoint.v1`、`hub.v1`、`/api/admin/*` 既有路径、错误码与标识符不变；星桥端点全部是新增路径 `/hub/v1/bridge/*`（机器层不改名）。

### 1.3 与星锚/星门的关系

- 星桥在每核内部登记一个**内置桥触点**（`touchpoint_id=bridge`，`kind=bridge`，非星锚），复用既有 `Gateway.AttachBuiltin` 进程内通道承载 `bridge.delegate` 工具与 `bridge-delegate` skill（skill 在桥组件内、随桥组件交付，星核不留存外部 skill）；它只暴露桥委托工具，不暴露业务工具。
- 桥的对外传输复用**星门 HTTPS 监听**（`northbound_listen`）；桥端点自带桥身份令牌鉴权，不走星门 IdP 用户令牌鉴权；星门原有路由与语义不变。
- 控制台把 `kind=bridge` 的连接与 `bridge.peers[]` 状态显示为「星桥」，与「星锚」「星门」并列，不再把桥触点混入星锚列表。

## 2. 传输选择论证

**结论：星桥作为一等组件，承载在既有星门 HTTPS（星门 TLS）+ REST 语义层之上（`/hub/v1/bridge/*`），不新增原生通道、不复用 A2A JSON-RPC 作为桥协议、不改南向 gRPC proto。**

### 2.1 候选与架构事实

| 候选 | 架构事实 | 判断 |
| --- | --- | --- |
| A. 复用星门监听 + 桥专属 REST 语义层（选中） | `northbound` 已是 HTTPS 监听（星门 TLS 证书、单监听器、与 `/hub/v1/*`、`/console/` 同进程）；已有 TLS/证书配置、生命周期与审计框架；新增 `/hub/v1/bridge/*` 路由挂在通用鉴权分发之前，用桥身份令牌鉴权即可；不改 proto、不加端口 | **选中**：最小新增面、语义独立、对等鉴权可控 |
| B. A2A JSON-RPC（`/hub/v1/a2a`）扩展示意 | A2A 适配器面向客户端（IdP 用户/客户端身份），方法是 `message/send`、`tasks/get/list` 的兼容映射；无“挂起等待目标核审批”的双阶段语义、无事件游标续传、无桥隔离/目录交换；且规范演进受外部版本约束 | 不选为主承载：若以 A2A 表达，仍需叠加一套桥专属语义与对等鉴权层，反而受外部语义牵制；A2A 继续只作星门客户端兼容适配层 |
| C. 新增 gRPC/自研原生桥服务与端口 | 需要新 proto/生成/证书/端口/防火墙/配置与运维面；星桥当前负载为低频控制面（心跳、委托、批量事件），HTTP/JSON 足够；南向 proto 冻结（DEC-16）且本次不触 | 不选：收益不足、违背“避免新协议栈/最小新增面”，也与 v7 §4.5「不新造星桥协议栈」的克制一致（用现有传输语义层，而不是新协议） |

### 2.2 选中的代价与补偿

1. **共享星门监听生命周期**：星门监听不可用则星桥 HTTP 传输不可用（进程同一）。处置：星门监听故障同时导致桥心跳失败 → 对端进入 `disconnected`，按断线续传与脑死亡语义收敛；桥组件本身不依赖监听启动（内置桥触点仍可登记，但委托会以 `peer_unavailable` 失败，无副作用）。
2. **星门 TLS 当前为单向（服务端证书）**：桥对等身份不靠客户端证书，靠**桥身份令牌**（ed25519 签名、短 TTL、aud 绑定、jti 防重放）；星门 TLS 负责传输机密性与服务端身份。若后续生产要求传输层 mTLS，可作为桥的独立配置增强（记为残余），不阻塞本次。
3. **路由隔离**：`/hub/v1/bridge/*` 必须在星门通用 IdP 鉴权前分发到桥处理器，避免把桥令牌当 IdP 令牌或反之；处理器自身对每个请求做桥令牌校验（fail-closed）。
4. **接口粒度**：委托结果通过短轮询（`poll_interval_ms`）+ 幂等查询返回，而非长连接流；对当前委托频率足够，长任务通过 `delegation_timeout_ms` 上限与对账兜底。

## 3. 生命周期：建立 / 断开 / 重连 / 隔离

每核维护每个对端的连接状态（持久化隔离标记，运行态连接状态可重建）：

```
disabled（配置中 enabled=false）
   │ 启用
   ▼
disconnected ──hello+heartbeat 成功──▶ connected
   ▲                                     │ 心跳/请求失败或对端拒绝
   │◀──────────── 失败/超时 ─────────────┘
   │
   ├─ 本地显式隔离（持久化）──▶ quarantined ──显式解除──▶ disconnected（重新握手）
   └─ 对端吊销/公钥轮换（验签失败 401）──▶ disconnected（last_error=auth_rejected；不再信任旧令牌）
```

### 3.1 建立（establish）

1. 启动：加载/生成桥身份密钥（`bridge.key_file`，0600），构造受限能力目录（本地 `delegate_allowed_skills` ∩ 当前在线注册的 skill 索引）；向 `Gateway.AttachBuiltin` 注册内置桥触点（`touchpoint_id=bridge`，manifest 含 `bridge.delegate` 工具、`bridge-delegate@1.0.0` skill、`bridge-peer` 事件源，桥密钥签名）。
2. 对每个 `enabled` 对端：若本地隔离标记存在 → 状态 `quarantined`，不发起连接；否则进入 `disconnected` 并立即尝试 `POST /hub/v1/bridge/hello`。
3. `hello` 请求体携带协议版本 `bridge.v1`、本核 `bridge_id/core_id`、能力目录、生成时间；请求头 `Authorization: Bearer <桥身份令牌>`（`aud=对端 peer_id`）。对端校验：令牌签名/iss/aud/时间窗/jti、对端已配置且未隔离、协议版本兼容 → 返回 `{accepted:true, protocol_version, bridge_id, core_id, server_time_ms, catalog}`，并在对端记录本核目录。
4. 成功：双方持久化对端目录快照 `bridge:catalog:<peer>`，状态置 `connected`，审计 `admin/bridge_peer_connected`，派发 `bridge-peer` 事件 `bridge.peer.connected`（S1、本核桥 owner_dept）。
5. 失败：状态保持/置 `disconnected`，记录 `last_error`（分类：`auth_rejected`/`quarantined`/`unreachable`/`protocol_mismatch`/`bad_response`），按退避（`reconnect_min_ms`→`reconnect_max_ms`）重试；状态从 `connected` 跌落时审计 `admin/bridge_peer_disconnected` 并派发 `bridge.peer.disconnected`。

### 3.2 心跳与目录刷新

- `connected` 期间每 `heartbeat_interval_ms` 调用 `POST /hub/v1/bridge/heartbeat`；成功更新 `last_heartbeat_ms` 并返回对端目录版本；失败（超时/非 2xx/网络错误）立即置 `disconnected` 并进入退避重连。
- 目录变化（本地注册表 skill 增删或版本变化）由桥周期重算，目录版本变化时在下一次心跳后重做 `hello` 刷新对端目录（无需重启）。

### 3.3 断开（disconnect）

- 心跳连续失败、对端进程退出/不可达、对端返回鉴权失败或隔离拒绝、本地隔离、进程停止。
- 断开时：停止该对端的事件过桥与态势拉取、停止发起新委托（未受理的新委托返回 `peer_unavailable`，无副作用）；**不推进过桥游标、不丢弃游标与未确认批次**（下次重连从最后 `acked` 游标续传）；在途委托保持记录并进入重试/对账等待（见 §7）。
- 审计/事件只在状态发生真实跃迁时写（避免抖动刷屏）。

### 3.4 重连（reconnect）

- 退避结束后重新 `hello`；成功后刷新目录、恢复心跳、从 `bridge:cursor:<peer>` 续传事件、补拉态势摘要、继续对未终态委托轮询对端状态。
- 接收端按 `(peer, seq)` 幂等：重放批次中的重复事件只计 `duplicates`，不重复入库。

### 3.5 隔离（quarantine）

- 触发：`POST /api/admin/bridge/peers/{id}/quarantine`（控制面，`ops` 角色；`POST /api/admin/bridge/peers/{id}/unquarantine` 解除；`GET /api/admin/bridge` 查状态可并入状态响应）。
- 隔离动作（fail-closed，同步生效 + 持久化 `bridge:quarantine:<peer_id>`）：
  1. 入站：该对端所有 `/hub/v1/bridge/*` 请求先验令牌再查隔离 → 一律 403 `ERR_BRIDGE_QUARANTINED`，写审计 `admin/bridge_rejected_quarantined`（detail 仅 peer/reason 摘要，不含令牌）。
  2. 出站与过桥：停止心跳/事件/态势拉取/新委托发送；状态 `quarantined`；不推进游标。
  3. 在途收敛：本地发往该对端的在途委托任务、本地来自该对端的受托任务（非终态）全部取消（`RequestCancel` + 状态置 `canceled`、未闭环步骤置失败、原因 `bridge_peer_quarantined: <peer>`），取消其待决审批（`CancelOpenApprovalsForTask`），写审计 `admin/bridge_task_quarantined_canceled`；在途委托处理协程在下一轮轮询检测到隔离立即以 `peer_quarantined` 失败回执收敛，不再等待对端。
  4. 新委托：发起核在桥触点 PEP/执行前直接拒绝 `peer_quarantined`（不发网络请求、无远端副作用）；目标核入站 403。
  5. 审计 `admin/bridge_peer_quarantined`，派发 `bridge.peer.quarantined` 事件。
- 解除：删除持久化隔离标记，写审计 `admin/bridge_peer_unquarantined`；进入 `disconnected` 并由重连循环重新握手；过桥游标保留（从断点续传，不重放已确认事件）。
- 诚实边界：本地隔离不能撤回对端已经执行的远端副作用；对端自身治理/急停/隔离负责其本地收敛；不做跨核补偿回滚（登记为残余）。

## 4. 对等身份与信任模型

### 4.1 桥身份密钥与桥身份令牌

- 每核：`bridge.bridge_id`（默认 `bridge-<core_id>`）+ ed25519 密钥对文件 `bridge.key_file`（默认 `<data_dir>/bridge.key`，0600，首次启动生成；私钥不出进程/不写日志/不进审计/不进文档）。
- 令牌格式：`bridge1.<base64url(payload_json)>.<base64url(ed25519_sig)>`；签名消息为 `"bridge-token-v1|" + base64url(payload_json)`；payload 字段：`iss`（本核 bridge_id）、`sub`（本核 core_id）、`aud`（目标对端 peer_id）、`iat_ms`、`exp_ms`（默认 TTL 60s）、`jti`（随机 UUID）。
- 校验（对端入站，fail-closed）：`Authorization: Bearer <token>` 存在且前缀正确 → `iss` 必须命中一个已配置且 `enabled` 的 `peers[].peer_id` → 用该对端 `public_key` 验签 → `aud == 本地 bridge_id` → `exp_ms > now` 且 `iat_ms <= now + 5min` → `jti` 未在防重放窗口出现过（内存表按 `exp_ms` 清理）。任一步失败返回 401 `ERR_BRIDGE_AUTH`，写审计 `admin/bridge_auth_rejected`（仅原因分类/远端地址，不含令牌原文）。
- 撤销/吊销：从 `peers[]` 移除该对端或轮换其 `public_key` → 旧令牌验签失败（401）；已建立连接在下一次心跳/请求失败并断开。显式隔离是更强的本地状态（持久化、拒绝一切、在途收敛）。
- 传输层对端证书信任：`bridge.peers[].ca_file` 可选指定对端星门 TLS 服务器证书的 PEM CA，加载为该 peer 专用 RootCAs（未设置时使用系统根证书；配置启动时校验可读且为 PEM 证书）；hostname/IP SAN 由 Go TLS 标准校验，桥对等身份仍由上述桥身份令牌承担；dev 环回 HTTP 可留空，production endpoint 必须 https。

### 4.2 能力目录交换

- 目录 `BridgeCatalog`：`core_id, bridge_id, generated_at_ms, catalog_version, delegate_allowed_skills[], skills[{skill_id, version, purpose, system, sensitivity}]`。`skills` 仅列本地配置 `delegate_allowed_skills` 白名单内、当前运行时注册且在线（未隔离）的 skill 索引元数据；不列工具 schema、实现、凭证、审批记录、用户信息。
- `catalog_version = sha256:` 目录规范化 JSON 摘要；每次 `hello` 双向交换并持久化对端目录；心跳返回对端目录版本，变化则下次重连/刷新。
- 能力目录仅用于**发现与展示**（发起核可查看对端可被委托的 skill），不是权威控制面目录；委托受理时目标核仍按本地 `delegate_allowed_skills` + 运行时注册表 + 权限/敏感度重新校验（fail-closed）。

### 4.3 信任域边界

| 内容 | 是否过桥 | 规则 |
| --- | --- | --- |
| 用户 IdP 令牌 / RequesterToken / ApprovalCredential / 桥私钥 | 否 | 绝不跨核传输；目标核为本地新任务重新签发本地 RequesterToken 与审批凭证 |
| 委托请求（意图文本、上下文、目标 skill、发起人 sub/dept、敏感度上限、trace_id） | 是 | 仅到达已配置对端、经桥令牌认证、未隔离；目标核校验目标 skill 白名单与敏感度上限；文本经目标核 `ValidateCredential` 校验 |
| 能力目录元数据 | 是 | 见 §4.2，仅白名单 skill 摘要 |
| 委托状态/回执摘要 | 是（回传给发起核） | 仅状态、步骤摘要、回执 ID/决策/结果摘要、审批 ID/状态；不含目标核原始业务数据正文以外的字段（`result_json` 仅摘要与远端引用） |
| 事件 | 是（条件） | 敏感度 ≤ 对端上限 + 部门在 `allowed_depts` + 接收端二次校验；进收件箱，不进漏斗/触发器 |
| 态势 | 是（只读摘要） | 按对端 `allowed_depts` + `max_sensitivity` 裁剪，仅摘要，无写路径 |
| 审批单/凭证/密钥/审计全量 | 否 | 各自留本地；回执中只给远端引用 ID |

## 5. 跨核任务委托链（双治理关口、语义不降级）

### 5.1 链路总览

```
发起核 A（core hub-a）                                  目标核 B（core hub-b）
──────────────────────────────                          ──────────────────────────────
1 发起核意图：intent/task A
   skill=bridge-delegate（桥内置触点）
   plan: 1 step bridge.delegate
        │
2 发起核审批：A 治理 PrepareStep
   REVERSIBLE_WRITE → 待审批 apr-A
   A 审批人（非请求人）批准 → 凭证（签名）
        │  Command(action=write, tool=bridge.delegate,
        │          approval=凭证, idem=H(task,run,step))
        ▼
3 桥传递：A 桥 PEP 验令牌/凭证/args_digest/
   idempotency → 落盘出站委托记录
   POST /hub/v1/bridge/delegations ──────────────▶ 4 目标核受理：B 桥服务验桥令牌/
                                                     未隔离/skill 白名单/敏感度；
                                                     delegation_id 幂等；
                                                     B 本地身份 bridge:<peer>
                                                     SubmitIntent → task B
                                                     （skill=target_skill, 上下文）
                                                     audit bridge_delegation_accepted
        ▲                                                │
        │                                                ▼
        │                                          5 目标核审批：B 任务计划出本地
        │                                            写步骤 → B 治理待审批 apr-B
        │                                            B 审批人批准（凭证只在 B）
        │                                                │
        │                                                ▼
        │                                          6 目标核执行：B 本地触点工具调用、
        │                                            幂等键、签名回执、B 审计链
        │                                                │
7 回执回传：A 桥轮询 GET /delegations/{id} ◀──────────┘ B 任务终态 + 步骤/回执摘要
   构造桥签名回执（command 绑定）→ DeliverBuiltinReceipt
   A Gateway 验签 + 绑定校验 → A step succeeded
8 发起核对账：A 审计 receipt + reconcile matched
   A 任务终态 succeeded；A 回执 result_json 记远端 task/回执引用
```

### 5.2 发起核侧（A）

- **意图入口**：北向 `POST /hub/v1/intents`（或触发器/控制台）提交意图，`task_hint.skill_id=bridge-delegate`（可指定 `touchpoint_id=bridge`），`task_hint.context` 给出 `peer_id`、`target_skill`、`intent`（以及要带给目标核技能的上下文如 `alert_id`/`ticket_id`）。北向按既有身份/权限/敏感度规则校验（请求人 scope 需含 `bridge.delegate`）。
- **计划**：`bridge-delegate@1.0.0` skill 绑定唯一工具 `bridge.delegate`（`REVERSIBLE_WRITE`、`permissions=["bridge.delegate"]`、`sensitivity=S1`、`idempotent=true`、`rollback` 说明）；mock 推理按 `procedure.json` 产生单步；真实模型按 `SKILL.md` 产出单步（上下文事件包含 `peer_id/target_skill/intent` 等）。
- **审批**：A 治理走既有 `PrepareStep`：写操作需 1 名非请求人审批人（默认策略）；审批记录绑定 `tool/args_digest/idempotency_key/task/run/step`；A 审批人经 A 的北向/控制面批准后签发 `ApprovalCredential`；工作流向 A 桥触点下发 `Command`。
- **桥内置触点 PEP**（进程内，顺序 fail-closed，语义对齐星锚 PEP）：① 验 `RequesterToken`（核心公钥验签、audience=bridge 触点、act=agentos-core、未过期、sub/dept 非空、issued_at 不超前 5 分钟）；② 工具在固定清单（仅 `bridge.delegate`）；③ `action` 与副作用匹配（读不指向写工具）；④ scope 覆盖工具权限；⑤ 敏感度不超令牌上限；⑥ `args_digest=DigestJSON(params)`；⑦ 幂等键：同键同摘要 → 返回已存签名回执（`idempotent_replay=true`），同键不同摘要 → `denied/idempotency_key_conflict`，同键在途 → `allowed/unknown/in_progress`；⑧ 写操作必须有合法审批凭证（验签、tool/args_digest/idem/task/run/step 绑定、未过期、足够审批人数、非请求人自批）；无凭证时发 `ApprovalRequest` 并回 `needs_approval`（`pep` 模式路径）；⑨ deadline 未过 → 执行。
- **执行**：解析参数 `peer_id/target_skill/intent/target_version?/context?`；对端不存在 → 失败回执 `unknown_peer`；本地隔离 → `denied`/`peer_quarantined`；未连接 → 失败回执 `peer_unavailable`（无副作用；若该命令幂等键已有在途/已受理记录则按记录续查而非重复创建）。写前持久化出站委托记录 `bridge:deleg_out:<idempotency_key>`（含 `delegation_id, peer_id, target_skill, intent, args_digest, idempotency_key, task_id, run_id, step_id, state(pending|accepted|succeeded|failed), remote_task_id, created_at_ms`）。
- **回执**：对端终态后构造 `Receipt`（`Kind=command`, `ToolName=bridge.delegate`, `Decision=allowed`, `Outcome=succeeded|failed`, `ArgsDigest`, `IdempotencyKey`, `TaskId/RunId/StepId`, `ResultJson` 摘要、`ResultDigest`, 起止时间, `TraceId`），用桥密钥签名后交付 `Gateway.DeliverBuiltinReceipt`；`ResultJson` 含 `peer_id, remote_core_id, remote_task_id, remote_status, remote_outcome, remote_approvals[], remote_receipts[{receipt_id,tool_name,decision,outcome,result_digest}], remote_reason`。Gateway 按既有流程验签（桥内置触点公钥）、绑定校验、写 `receipt` / `reconcile matched` 审计并推进步骤/任务。
- **对账**：命令回执丢失/超时/Crash 恢复时，工作流进入 `ReconcileStep` 向桥触点发 `action=reconcile`；桥查本地出站记录：无记录 → `not_executed`；在途 → `in_progress`；已有终态回执 → `executed`（附 outcome/result）；已受理但对端状态未知 → 重新查询对端状态，终态则补记并 `executed`，非终态/不可达 → `in_progress`；对端终态失败 → `executed + failed`。与既有对账语义一致，不自动重试写操作。

### 5.3 目标核侧（B）

- **入站端点** `POST /hub/v1/bridge/delegations`：验桥令牌（§4.1）→ 查对端未隔离（否则 403 `ERR_BRIDGE_QUARANTINED`）→ 校验请求字段（`delegation_id`、`target_skill`、`intent` 必填，长度上限，`max_sensitivity` 合法）→ 校验 `target_skill ∈ bridge.delegate_allowed_skills`（否则 403 `ERR_BRIDGE_DELEGATION_DENIED` 并审计）→ 幂等记录 `bridge:deleg_in:<peer_id>:<delegation_id>`（同键同摘要返回原响应，不同摘要 409 `ERR_BRIDGE_CONFLICT`）→ 以本地受限身份调用 `SubmitIntent`：
  - 身份：`Subject=bridge:<peer_id>`、`DeptID=bridge.delegate_dept`、`Roles=["requester"]`、`Scope=bridge.delegate_scope`、`MaxSensitivity=min(bridge.delegate_max_sensitivity, 请求.max_sensitivity)`、`ActChain=[请求.requester_subject, bridge:<peer_id>, "agentos-core"]`；
  - 意图文本 = 请求 `intent`（经 `ValidateCredential` 内容校验拒绝凭证形态文本）；`IdempotencyKey="bridge:<peer_id>:<delegation_id>"`；`TaskHint{SkillID: target_skill, SkillVersion: target_version, Context: context}`；
  - 该任务完全走 B 的既有意图/漏斗/触发器/编排/治理/审批/执行/回执/对账/审计链路（与北向意图同语义，不降级），审批要求由 B 治理按工具副作用决定；B 审批人名单、审批 TTL、急停/接管、预算全部用 B 的配置。
- **受理响应**：`{accepted:true, delegation_id, task_id, status, accepted_at_ms}`；`task_id` 为 B 本地任务 ID；审计 `admin/bridge_delegation_accepted`（peer、delegation_id、task_id、skill、trace_id）。
- **状态查询** `GET /hub/v1/bridge/delegations/{delegation_id}`：仅允许创建该委托的同一对端查询；返回 `delegation_id, task_id, status, terminal, outcome(succeeded|failed|unknown), reason, summary, approvals[{approval_id,status,tool_name,decided_at_ms}], receipts[{receipt_id,tool_name,decision,outcome,result_digest}]`；不返回业务原始载荷全文（只给摘要/引用）。
- **隔离联动**：B 本地隔离该对端时，上述受托任务（`Requester=bridge:<peer>`）非终态者取消、待决审批取消，写审计；入站 403。

### 5.4 语义不降级清单

| 语义 | 发起核 A | 目标核 B | 降级？ |
| --- | --- | --- | --- |
| 审批 | A 对 `bridge.delegate` 的审批凭证（A 审批人） | B 对自己的写工具步骤的审批凭证（B 审批人） | 否：两次真实审批、两套独立审批人与凭证，互不代替 |
| 幂等 | A 命令幂等键重放返回原回执 | B 任务意图幂等键 + 工具写幂等键 | 否 |
| 回执与验签 | A 桥签发回执、A Gateway 验签 + 绑定 | B 本地触点签发回执、B Gateway 验签 + 绑定 | 否 |
| 对账 | A 步骤回执/对账收敛，`unknown` 人工判定 | B 本地步骤对账/unknown 人工判定 | 否 |
| 审计 | A 审计链（intent/approval/command/receipt/reconcile/bridge 事件） | B 审计链（intent/approval/command/receipt/reconcile/bridge 事件） | 否：各自哈希链 valid |
| 急停/接管 | A 对 bridge 触点的急停/接管照常阻断下发 | B 本地急停/接管阻断 B 任务 | 否 |
| 敏感度 | A 请求敏感度上限 + B delegate_max_sensitivity 取小 | B 本地身份 max_sensitivity 约束 | 否 |

## 6. 事件与态势过桥

### 6.1 事件过桥

- **来源**：本核事件日志（`store.ReadEventsAfter`，全局 seq 单调）按对端游标增量读取；不新增第二套事件通道。
- **裁剪规则**（发送端执行，接收端复核）：
  1. **敏感度**：事件 `sensitivity` 为空按 S3；rank > 对端 `max_sensitivity`（缺省 `bridge.max_sensitivity`，默认 S1）→ 不过桥，计 `blocked_sensitivity`。
  2. **部门隔离**：事件部门 = 事件 payload 的 `dept_id`（字符串）；缺失则回退到该事件 `touchpoint_id` 在运行时注册表的 `owner_dept`；仍未知、或不在对端 `allowed_depts` → 不过桥，计 `blocked_dept`。桥自身 `bridge-peer` 运维事件只本地，不过桥。
  3. 其余允许事件按批次（上限 100 条/批）发送：`{origin_core_id, from_seq, to_seq, events:[{seq, event_id, touchpoint_id, source, schema_id, schema_version, event_type, priority, sensitivity, occurred_at_ms, entity_id, trace_id, dept_id, payload}]}`（payload 为已裁剪的 JSON 对象，不附加本地内部字段）。
- **传输与确认**：`POST /hub/v1/bridge/events`；接收端验桥令牌、未隔离 → 逐事件复核敏感度/部门（接收端用本端对同一对端的 `max_sensitivity`/`allowed_depts`）→ 按 `(peer_id, seq)` 幂等写入桥收件箱 `bridge:inbox:<peer_id>:<seq>`（已存在计 `duplicate`，不覆盖）→ 返回 `{ack_seq, accepted, duplicates, blocked_sensitivity, blocked_dept}`（`ack_seq` = 批次 `to_seq`，仅当该批次所有事件已处理/落盘后返回）。
- **游标与不丢不重**：发送端仅将 `bridge:cursor:<peer_id>` 推进到 `ack_seq` 并持久化；网络失败/断开时不推进、不丢弃；重连后从已确认游标重发；若上次请求已被接收端落盘但响应丢失，重发批次被接收端按 `(peer, seq)` 判重，入库计数不增、`duplicates` 增加，游标推进 → **不丢不重**。
- **接收端语义**：收件箱只读观察数据，**不写入本地事件日志、不进入漏斗/L1/触发器、不参与任务创建**；通过 `GET /hub/v1/pipeline` 的 `bridge` 状态与运维页计数/最近条目可见（控制台只读展示）。
- **统计**：每对端持久化/运行统计 `events_sent, events_acked, events_duplicates, events_blocked_sensitivity, events_blocked_dept, cross_cursor, inbox_count, last_cross_at_ms, last_cross_error`。

### 6.2 态势只读摘要

- **端点** `GET /hub/v1/bridge/situation/summary`（桥令牌）：接收端按**本端对请求对端的配置**（`allowed_depts` + `max_sensitivity`）生成；逐部门以 `Caller{DeptID: dept, MaxSensitivity: cap}` 调用 `situation.Service.Query` 并对 System/Entity/Anomaly 再按 `sensitivity <= cap` 过滤，汇总：
  `{core_id, generated_at_ms, read_only:true, revision, depts[], max_sensitivity, counts{systems,entities,anomalies,active_anomalies}, systems[{system_id,name,dept_id,health,anomaly_count,sensitivity}], anomalies_by_severity{...}}`。
- 不含：实体状态明文、标签、边、能力明细、更正接口、原始事件；没有任何写路径。
- **对端拉取**：发送端在每轮过桥周期（`cross_interval_ms`）连接成功时拉取，持久化只读快照 `bridge:peer_situation:<peer_id>`（含 `pulled_at_ms`），在桥状态 `peers[].situation_summary` 与运维页展示；不写入本地态势库、不进入上下文装配/记忆。

## 7. 失败模式

### 7.1 桥断续传（不丢不重）

- 事件：游标只在 ack 后推进 + 接收端 `(peer, seq)` 幂等（§6.1）；断线期间游标与未确认批次不丢；恢复后从断点续传。
- 委托：`delegation_id` 由发起核按命令幂等键确定性生成（`dlg-<sha256 前 16 位>`）并落盘出站记录；重发同 `delegation_id` 被目标核按幂等记录返回同一 `task_id`，不重复创建任务；目标核执行侧写工具自身幂等键保护不重复副作用；发起核命令幂等重放返回原签名回执。
- 态势：摘要幂等覆盖（只读快照，无副作用）。

### 7.2 对端失陷 → 桥隔离

见 §3.5。演练验收点：隔离前建立连接并在途委托；隔离后在途任务取消/步骤失败/审批取消、新委托拒绝（无网络请求）、入站 403、事件停传；解除后重连并续传游标、无重复收件。

### 7.3 对端脑死亡

- 对端 agentd 停止/不可达或监听不可用：心跳失败 → `disconnected`；未受理的新委托立即失败回执 `peer_unavailable`（无副作用）；已受理在途委托轮询失败但继续重试直到 `delegation_timeout_ms`；超时后回 `allowed/unknown/delegation_timeout` 回执 → 发起核步骤进入对账；对账查询对端仍不可达则 `in_progress`，到 `reconcile.in_progress_max_wait_ms` 后按既有机制进入结果待确认（`unknown`）人工判定路径；对端恢复后对账查询可返回 `executed/not_executed` 收敛。**不自动重试写、不自动二次委托**。
- 发起核自身重启：桥内置触点重新登记；持久化出站委托记录保留，`reconcile` 查询对端状态收敛；已完成回执幂等重放。
- 诚实边界：对端脑死亡期间无法知道其是否已执行写操作；系统不猜测，严格遵守 `unknown` 人工判定语义。

## 8. 配置、端点与契约摘要（详见 SD）

### 8.1 配置 `bridge`（core.json）

`bridge{enabled, bridge_id, key_file, touchpoint_id(默认 bridge), owner_dept(默认 it-ops), scope(默认 platform-internal), heartbeat_interval_ms(1500), reconnect_min_ms(200), reconnect_max_ms(5000), request_timeout_ms(4000), poll_interval_ms(200), delegation_timeout_ms(600000), cross_interval_ms(500), max_sensitivity(默认 S1), delegate_allowed_skills[], delegate_dept, delegate_scope[], delegate_max_sensitivity(默认 S1), delegate_model_tier?, peers[{peer_id, core_id, endpoint, public_key, allowed_depts[], max_sensitivity?, enabled(default true)}]}`。

启用条件：`enabled=true` 时要求 `northbound_listen` 非空（传输复用星门监听）；生产模式 endpoint 必须 `https://`；`delegate_dept/delegate_scope` 在 `delegate_allowed_skills` 非空时必填；peer 公钥必须为 32 字节 ed25519；`allowed_depts` 非空；`peer_id` 不可重复、不可等于自身 `bridge_id`。

### 8.2 端点与错误码（新增，不改既有）

- `POST /hub/v1/bridge/hello`、`POST /hub/v1/bridge/heartbeat`、`GET /hub/v1/bridge/catalog`、`POST /hub/v1/bridge/events`、`GET /hub/v1/bridge/situation/summary`、`POST /hub/v1/bridge/delegations`、`GET /hub/v1/bridge/delegations/{delegation_id}`（均桥令牌鉴权，位于星门 HTTPS 监听）。
- 控制面：`POST /api/admin/bridge/peers/{id}/quarantine`、`POST /api/admin/bridge/peers/{id}/unquarantine`（ops 角色）；`GET /api/admin/bridge`（桥状态）。
- 错误码：`ERR_BRIDGE_AUTH`(401)、`ERR_BRIDGE_PEER_UNKNOWN`(401)、`ERR_BRIDGE_QUARANTINED`(403)、`ERR_BRIDGE_DELEGATION_DENIED`(403)、`ERR_BRIDGE_BAD_REQUEST`(400)、`ERR_BRIDGE_CONFLICT`(409)、`ERR_BRIDGE_INTERNAL`(500)。
- 存储（kv 前缀，不新增桶）：`bridge:quarantine:<peer>`、`bridge:catalog:<peer>`、`bridge:cursor:<peer>`、`bridge:xstats:<peer>`、`bridge:inbox:<peer>:<seq>`、`bridge:deleg_in:<peer>:<delegation_id>`、`bridge:deleg_out:<idempotency_key>`、`bridge:idem:<idempotency_key>`、`bridge:peer_situation:<peer>`、`bridge:evt_cursor`。
- 桥内置触点：`touchpoint_id=bridge`（可配置），`kind=bridge`（registry 新增 kind），工具 `bridge.delegate`，skill `bridge-delegate@1.0.0`，事件源 `bridge-peer`（`bridge.peer.connected/disconnected/quarantined/unquarantined`）。
- 审计新增决定：`bridge_peer_connected`、`bridge_peer_disconnected`、`bridge_auth_rejected`、`bridge_peer_quarantined`、`bridge_peer_unquarantined`、`bridge_rejected_quarantined`、`bridge_delegation_sent`、`bridge_delegation_accepted`、`bridge_delegation_rejected`、`bridge_delegation_completed`、`bridge_task_quarantined_canceled`、`bridge_peer_connected` 等（均为 `audit.TypeAdmin`，detail 不含令牌/密钥）。

## 9. 与 v7 概念对齐（DEC-134）

- `docs/architecture-v7.md` §0.1 星桥行改为「**机制实现**（R-19 / DEC-134）：`core/bridge` 随 agentd 运行，连接两核（传输复用星门 HTTPS + `/hub/v1/bridge/*` 桥语义层；桥身份令牌、能力目录、跨核委托双审批、事件/态势裁剪、断线续传与隔离）」，星云行保持「概念保留、不启用」。
- §0.2 张力表 T-01/T-03 与 §4.5/§5.1/§5.4 更新：星桥从「概念保留、无实现」改为「概念采纳且机制实现」；**星云联邦（多星体生态、跨体结算、多租户、超级目录）仍不实现**，D2 的其余部分继续有效；新增 §13 决定 D52（星桥机制实现，星云仍概念层）与 §0.3 VC-15。
- 不改任何代码/协议标识符（D49/P-07），不改 `architecture-v3.md` 及伴生文件。

## 10. 粗估与批次计划

| 批次 | 范围 | 粗估 | 本轮执行 |
| --- | --- | --- | --- |
| 0 | 设计定稿（本文）+ HTML、v7 概念转机制、SD DEC-134、roadmap R-19 登记 | 1–2 人日 | 执行 |
| 1 | 桥核心（`core/bridge`：连接管理、对等注册、能力目录、内置桥触点 PEP、委托/回执/对账）+ 开发机双实例 hub-a/hub-b E2E（真实双审批、双审计链、回执回传对账）+ 测试 + check + cabin1 随 agentd 上线 | 6–9 人日 | 执行 |
| 2 | 事件/态势过桥（敏感度裁剪、部门隔离、只读摘要）+ 断线续传不丢不重 + 桥隔离演练（在途收敛、新委托拒绝）+ 控制台「星桥」展示 + 测试 + 演练证据 | 5–7 人日 | 执行 |
| 3 | 真双机部署实测（第二台 VM：部署清单/脚本、agentd+自锚+bbolt+Temporal dev ≤1.5G；跨网段建立/委托双审批/断线重连/隔离演练） | 3–5 人日 | 依赖第二台 VM；未就绪则以开发机双实例收尾并如实列为后置项 |
| 合计 | | 16–24 人日 | |

## 11. 边界（诚实）

1. 本轮不实现星云联邦生态（跨体目录、跨体结算/多租户、跨体 child-run 调度、超级控制面）；星云仍概念层。
2. 星桥传输复用星门 HTTPS 单向 TLS + 桥身份令牌；未启用传输层 mTLS/客户端证书（可作后续增强）。
3. 事件/态势过桥为拉取/游标模式，桥收件箱为 `kv` 前缀存储（不新增 bbolt 桶/PG 投影表）；未做跨核事件触发、跨核图谱合并或双向态势写入。
4. 桥隔离仅本地生效，不能撤回对端已发生的副作用；无跨核补偿回滚、无远端证明（attestation）；吊销通过配置变更/公钥轮换或本地隔离实现。
5. 委托回执在 A 侧由桥密钥签名、由 A Gateway 按内置桥触点公钥验签；B 侧执行回执签名保持 B 本地验签，A 只记录 B 回执摘要与引用（不引入跨核信任根传递）。
6. 真双机跨网段部署依赖第二台 VM；未就绪时列入 roadmap 完成记录的后置项，不冒充已完成。

## 12. 界面化管理与邀请-审批建桥（R-20 / DEC-135）

> 用户 2026-12-28 19:10 定：「建立星桥……在系统页面上，通过配置的方式来建桥……肯定不能是运行脚本或外部方式来做」；19:15 补充：「星云组网不重新部署、不只靠两边各自配——在一个星核里配置，通过协议和审批完成双向配置」。

### 12.1 问题与目标

- R-19 的建桥方式是「`core.json` 静态 `peers[]` + 手工交换密钥文件 + 重启生效」，R-19 批次 3 的真双机实测也由脚本完成；这不符合产品形态。
- R-20 目标：**建桥 = 页面配置 + 协议审批**。星核自身的安装/证书签发仍是装机行为（一次性安装脚本/手册 + 各核本地 CA），不属于建桥。
- 默认路径为「邀请-审批」：被邀请核在控制台生成一次性邀请码（带外交给发起核）→ 发起核在控制台填对端 URL + 邀请码 + 范围 + 本端身份 → 被邀请核审批人在「待我处理/决策简报」核对指纹后批准/拒绝 → 批准后两侧自动落配置并热连接；拒绝则邀请码失效。手动互 pin 保留为高级选项。

### 12.2 控制面管理 API 与持久化热加载

- **控制面（回环 + 管理令牌 + ops/审批人角色）**：`GET /api/admin/bridge/identity`、`GET/POST /api/admin/bridge/peers`、`GET/PATCH/DELETE /api/admin/bridge/peers/{id}`、`POST /api/admin/bridge/peers/{id}/enable|disable`、`POST/GET /api/admin/bridge/invitations`、`GET /api/admin/bridge/requests`、`POST /api/admin/bridge/requests/{id}/decision`、`POST/GET /api/admin/bridge/join`（细节见 SD CTR-H-36）。北向以 `/hub/v1/bridge-admin/*` 镜像同一能力供控制台浏览器调用（IdP 令牌 + `permissions.ops/approver`，只读身份 403；SD CTR-N-19）。
- **强确认**：peer 增/改/删/启停、生成邀请码、发起建桥均要求请求体 `confirm:true`；删除要求 `confirm` 等于 `peer_id`（界面用输入/勾选二次确认）。审批决定不需要 confirm（审批本身即关口），拒绝必须填理由。
- **持久化**：对端列表写入 bbolt KV `runtime:bridge_peers`（复用 R-17 runtime 策略的 `StateStore` KV 机制；存在即覆盖 `core.json` 的 `peers` 初始列表，空 map 表示全部删除，重启不丢）。
- **热加载**：对端运行时改为原子快照（cfg / 公钥 / HTTP client 一起切换）+ 每对端独立循环上下文；新增/更新/删除/启停即时生效，不重启桥组件；连接中修改端点/公钥/CA 会触发重新握手；删除清理隔离标记、过桥游标、目录/态势快照与自动落盘的 CA 文件。
- **自动 CA 落盘**：邀请-审批落地的对端 CA PEM 写到 `<data_dir>/bridge-peers/<peer_id>.ca.pem` 并作为该对端 `ca_file`（无需手工拷文件/改配置）。

### 12.3 邀请码与 join 协议（`/hub/v1/bridge/join/*`）

- **邀请码**：`sbinv1.<base64url(JSON{v:"invite.v1", id, s, fp})>`；`fp` 是被邀请核星门 TLS 证书 SHA256 指纹（`SHA256:<base64raw>`）；一次性、默认 TTL 24h（`bridge.invite_ttl_ms`，最长 30 天）；被邀请核只存 secret 哈希（`bridge:invite:<id>`），邀请码原文只在生成响应中出现一次，不进入列表/审计/日志。
- **发起（POST `/hub/v1/bridge/join/request`，无桥令牌、邀请码能力鉴权）**：发起核携带 `invite_code`、本端 `origin_core_id/origin_bridge_id/origin_endpoint/origin_public_key/origin_ca_pem`、请求范围 `allowed_depts/max_sensitivity`、`note`；HTTPS 下按邀请码内嵌 `fp` pin 对端证书（不依赖系统信任库），并校验协议版本与字段。被邀请核校验邀请码（存在/未过期/未使用/secret 哈希/未绑定其他 origin）、限流（每 IP 20/min、全局 120/min、pending≤32），**只创建待审批建桥申请**（`bridge:join_req:<request_id>`，邀请码置 pending），不建立任何信任；同一 origin 重试幂等并轮换 `poll_token`。
- **轮询（POST `/hub/v1/bridge/join/status`）**：仅凭 `request_id + poll_token` 查询；`pending` / `approved` / `rejected`；批准时返回被邀请核 `bridge_id/core_id/public_key/northbound_base_url/transport CA PEM` 与商定范围。
- **对端审批**：建桥申请在控制台「待我处理/决策简报」呈现为「建桥申请」（发起核、桥 ID、URL、公钥指纹、请求范围、备注）；审批人（`approvers.allowed` 或 `approvers.roles`，非 auditor）批准/拒绝。审批人身份可用同域 `user/it-ops` 账号（代批口径如实记录）。
- **批准后自动双向落配置**：B 落 peer（pin A 公钥、A endpoint、A CA PEM→自动文件、范围/备注，origin=invite、request_id）→ 持久化 → 热启动；B 邀请码置 used；A 的轮询协程取回批准应答后自动落 peer（pin B 公钥、A 填写的 B URL、B CA PEM、范围/备注，origin=invite）→ 持久化 → 热连接；两侧 `hello` 互认后 connected。
- **拒绝路径**：B 拒绝（comment 必填）→ 申请 rejected、邀请码 rejected（失效）；A 轮询到 rejected → 本地 join 记录显示被拒原因，不落任何对端配置；后续复用同一邀请码被拒。
- **过期/非法/限流**：过期邀请码 401 `ERR_BRIDGE_INVITE_EXPIRED`；非法/已用/已拒/secret 不匹配 401 `ERR_BRIDGE_INVITE_INVALID`；限流/队列上限 429 `ERR_BRIDGE_RATE_LIMITED`；两侧审计记录 `bridge_invitation_created`、`bridge_invite_used`、`bridge_join_started`、`bridge_join_requested`、`bridge_join_approved`、`bridge_join_rejected`、`bridge_join_completed`。

### 12.4 控制台 L3「星桥」一节

- 管理页新增「星桥」（位于管理与配置组，遵循 DEC-131 具体概念与降噪）：本端桥身份卡片（桥 ID、所属星核、公钥 base64、大字公钥指纹 + 复制、私钥不出域 0600 说明）；星桥对端列表（桥 ID/核心/来源、状态 已连接/已断开/已隔离/已禁用、对端星门/指纹、部门/敏感度/备注、目录摘要、最近心跳、过桥统计、编辑/隔离/解除/启用/禁用/删除）；待审批建桥申请；邀请建桥进度；邀请码列表（仅元数据 + 剩余有效期）。
- 弹窗向导：生成邀请码（强确认 → 展示一次性邀请码 + 复制 + 有效期）；添加星桥 · 邀请-审批建桥（① 本端桥身份与指纹 → ② 对端星门 URL + 邀请码 + 允许部门/敏感度/备注 → ③ 强确认提交）；手动互 pin（高级：填对端桥 ID/核心 ID/URL/公钥，浏览器实时计算 SHA256 指纹供带外核对，强确认）；编辑（部门/敏感度/备注/启用）；隔离/解除；启停强确认；删除（输入对端桥 ID 强确认）。
- 「待我处理/决策简报」新增「建桥申请」：显示发起核、桥 ID、URL、公钥指纹、请求范围、备注、申请人；审批人可填意见批准或填理由拒绝；只读/非审批人只显示说明（服务端同时 403）。
- 大屏星桥节点由 `pipeline.bridge`（即桥运行时状态）驱动，点击进入「星桥」页；ops-config 的旧星桥只读卡片收敛为指向星桥页的入口（降噪）。

### 12.5 治理口径（为何不走任务审批）

- 添加/修改/删除/启停桥 peer、生成邀请码、发起建桥属**管理配置动作**（与星锚白名单 pin 同级）：改变的是核间信任根与本核入站信任边界，不直接对外部业务系统执行写操作，故采用「管理角色 ops + 强确认 + 全审计」，不走任务审批队列（任务审批语义绑定 task/run/step/args_digest/审批凭证，用于写命令前的人类把关，不适用于配置对象）。
- 建桥请求另设对端审批人关口（邀请码带外保证被邀请核知情同意 + 审批人核对指纹后批准/拒绝）：邀请码只凭证「被邀请核同意被请求」，审批才是建立信任的关口；批准后自动落配置，拒绝则失效。
- 隔离/解除沿用既有 `bridge.QuarantinePeer/UnquarantinePeer`（同一端点、同一审计、在途收敛语义不变）。
- 上述端点不发布策略/资产/模型档位/全局预算，不进 `eval.Gate` 发布门禁例外清单。

### 12.6 硬验收（真双机）

- 环境：hub-a（开发机 `var/cabin1`，星门 `https://192.168.31.156:7545`）↔ hub-b（VM2 `192.168.5.230:7546`，独立信任域 `hub-b.agentos.local`）。
- 步骤（全部经两核控制台界面，零脚本、零 SSH、零配置文件编辑）：① 删除现有桥（两核各在「星桥」页强确认删除现有对端）→ ② B 控制台生成邀请码并带外交给 A → ③ A 控制台「邀请建桥」填 B 的 URL + 邀请码 + 范围 + 强确认 → ④ B 控制台「待我处理」审批人核对指纹后批准 → ⑤ 两侧自动落配置并 connected → ⑥ 跨核委托双审批全链再次走通（A 审批 `bridge.delegate`，B 审批目标写工具，A 回执 matched/签名 verified）→ 两侧审计链 valid。
- 截图与两侧审计证据存 `var/r20-evidence/`（`acceptance/` 时间线与截图、`acceptance-report.md`、VM2 变更逐条记录 `vm2-changes.json`）。
- 2026-12-28 实测结果（+08:00）：19:42:21 B 界面删桥（审计 seq=321 `bridge_peer_removed`）/ 19:42:23 A 界面删桥（seq=5136）→ 19:43:23.731 B 生成邀请码 → 19:43:26.817 A 提交建桥请求 → 19:43:28.636 B 审批人批准 → 19:43:33.010 B 侧自动落配置连接 / 19:43:35.679 A 侧连接（两侧 origin=invite）→ 19:43:42.670 A 控制台审批 `bridge.delegate` → 19:43:45.957 B 控制台审批 `osops.restart_unit` → 19:43:47.343 双任务 succeeded、A 回执 `rcpt-bridge-c47f0373-a61` `reconcile_status=matched`/`signature_valid=true`；终态 A 审计 valid 5158 / B 审计 valid 370；自动落盘 CA 文件 `bridge-peers/bridge-core-hub-b.ca.pem`（A）与 `bridge-peers/bridge-core-cabin1.ca.pem`（B）。VM2 部署变更（二进制替换 + 新增 `/opt/agentos/web/console` + 重启服务）逐条记于 `vm2-changes.json`，不属建桥动作。

### 12.7 边界

1. 星核安装/升级/证书签发仍是装机行为（一次性安装脚本/手册 + 各核本地 CA），不属于建桥。
2. 邀请码带外传递由管理员负责；控制台只生成/复制，不内置邮件/IM 自动发送。
3. 邀请码/建桥申请/pending 请求状态存 bbolt，不纳入 retention 自动清理；限流为进程内固定窗口计数（重启清零、不跨实例共享）。
4. 建桥审批不走任务审批、不签审批凭证、不进 eval.Gate 发布门禁（管理配置审批）。
5. 界面不提供本端桥身份密钥轮换（首次启用自动生成 0600；轮换需改配置并让全部对端重新 pin，留作后续）。
6. 本轮不接受陌生核无邀请码请求；对端同 `peer_id` 重建按更新覆盖处理；邀请码一次仅绑定一个待审批申请。
