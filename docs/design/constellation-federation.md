# 天枢 · Dubhe 星云跨核协作协议设计（Constellation Federation Protocol）

> 状态：设计定稿 · 2026-12-30（本刀只设计，不改产品代码、不部署、VM 零变更；实现排期建议见 §7.3；2026-12-30 用户授权按建议默认值通过：§8 OPEN-01..08 → DEC-169..DEC-176）
> 依据：用户 2026-12-30 09:29 认可设计口径——**分层披露 + 对称三道闸 + 显式委派不做透明路由**；口径账本 `ws-77a5aeab07`
> 关联：`docs/design/system-design.md` §10 DEC-141；`docs/design/roadmap.md` §1.4 R-23；`docs/architecture-v7.md` §0.1 / §1.3 / §4.5 / §5.4 / §13 / 附录 E P-01..P-07（星云层增补建议见 §7.2，本刀不改 v7 正文）；`docs/design/star-bridge-design.md`（R-19/R-20 已实现基线）
> 概念命名：遵循 DEC-131，正文用「星核 / 星门 / 星锚 / 星桥 / 星云 / 外部 agent」具体概念；机器层标识符保持 `bridge.v1`、`/hub/v1/bridge/*`、`bridge.peers[]`、`delegate_allowed_skills`、`act_chain` 等现行名称不改（D49/P-07）
> 说明：本文不含任何真实密钥、令牌或业务数据；协议/配置示例均为占位。本文是 R-19/R-20 星桥既有实现的**只增式正式化**：不推翻 `/hub/v1/bridge/*` 传输、桥身份令牌、目录交换、双审批委托、事件/态势过桥、隔离与邀请-审批建桥

## 0. 结论速览

| 维度 | 设计结论 |
| --- | --- |
| 定位 | **星云跨核协作协议**是星桥既有实现之上的协作语义正式化：把「两个星核经星桥能互相发现什么、允许用对方什么能力、请求如何被治理地委派与对账」写成可测试协议；**仍不做星云联邦生态**（不建全局目录、跨体结算、多租户、统一控制面），星桥不承担编排（D52 不变） |
| 不推翻既有 | R-19/R-20 的 `bridge.v1`、`/hub/v1/bridge/*`、桥身份令牌（`bridge1.<payload>.<sig>`）、`bridge.peers[]`、`hello/heartbeat/catalog`、双审批委托链、事件/态势裁剪过桥、隔离与 R-20 邀请-审批建桥全部保留；新能力一律「只增可选字段 / 新增端点 / 能力协商」 |
| 能力披露分层 | **L1 粗目录**（现有 `hello` 目录交换正式化，建桥即同步，schema 不变）；**L2 细清单**（skill manifest 按需拉取，对齐渐进式披露，含输入/输出 schema、绑定工具、副作用、审批要求、限额、digest 与签名）；**L3 星核级能力卡**（按对端关系作用域生成、`card_version` 单调、`card_digest`/`previous_digest` 链接、ed25519 桥密钥签名、可过期可吊销、可审计） |
| 权限三道闸 | **① 桥级闸**：R-20 邀请-审批 + `bridge.peers[]` + 隔离/启停（已有，不可被能力授权覆盖）；**② 能力级双向白名单**：每个对端每核各两张本地表——出站暴露范围（被叫核 B 声明对 A 暴露哪些域/skill/版本/敏感度）+ 入站使用策略（调用核 A 声明本核大脑可用 B 的哪些能力/上限/预算/子委派），**两侧同时 active 才生效（AND）**，逐域逐 skill、控制台可管理可吊销；**③ 任务级不变量**：跨核请求到达被叫核按外部 agent 待遇，联邦主体 `bridge-peer/<core_id>` 映射为本地受限 principal（`Subject=bridge:<peer_id>`、角色 `guest-requester`、scope 限定、敏感度取最小值），照走本核意图/漏斗/编排/治理/审批/预算/急停/接管/审计，任何核关口不可被另一核绕过 |
| 跨核委派 | **显式委派，不做透明路由**：A 核大脑判断需要 B 核能力 X → A 侧显式委派（A 本核审批 `bridge.delegate` + 桥 PEP）→ 经桥发送跨核意图信封（联邦身份 + `origin_task_ref` + `capability_ref` + 敏感度 + `correlation_id` + hop 链）→ B 核受理为本地新任务（B 独立审批/执行/回执）→ 结果沿桥回流进 A 任务；无「按能力名自动选核/自动转发/自动 fallback/跨核透传工具调用」；多跳 A→B→C 每跳都是显式被治理委派，B 再委派 C 由 B 自己大脑决定并走 B 审批 |
| 跨核审计 | `act_chain` 只增扩展：被叫核记录 `[origin_requester, "bridge-peer/<root_core>", ..., "bridge:<direct_peer>", "agentos-core"]`；跨核 `correlation_id` 随每跳不变，`audit.Record` 只增可选 `correlation_id`（omitempty，旧记录与哈希算法不变），双侧/多跳链按 `correlation_id` 可拼完整路径与每跳结果，各自哈希链保持 valid |
| 治理规则 | 12 条可测试不变量 TR-01..TR-12（桥级不可绕过、双向 AND、卡签名完整性、L2 最小披露、任务级治理不降级、敏感度只降不升、无透明路由、多跳上限、撤销即时生效、幂等、审计可对账、联邦不越权） |
| 与既有决定 | 与 R-20「纯界面+协议+审批、禁脚本」、互为客户端模型、D25/D26 北向兼容、A2A、D52 不编排、DEC-31 不自动重试写、DEC-131 命名、D49/P-07 标识符不改基本一致；**如实登记张力**：D2/D50「星云联邦生态仍概念保留」与本次跨核协作协议正式化之间的口径张力（不建联邦生态，仅点对点/显式多跳协作；v7 星云行措辞需用户拍板） |
| 排期 | 设计定稿，待用户拍板；实现顺序建议：**能力级授权管理先行**（授权数据模型/审批/吊销 + L2/L3 披露 + 主体映射 + 兼容），**跨核委派协议随后**（v2 信封 + 多跳 + correlation 审计 + 失败语义）；控制台 UI 提案进积压不随协议先行实现；本刀不改代码、不部署、VM 零变更 |

## 1. 现状对照与正式化边界

### 1.1 已实现基线（R-19 / R-20，事实清单）

| 能力 | 已实现事实 | 来源 |
| --- | --- | --- |
| 星桥组件 | `core/bridge`（MOD-38）随 agentd 进程内运行（`bridge.enabled` 默认关闭）；内置桥触点 `touchpoint_id=bridge`，工具 `bridge.delegate`，skill `bridge-delegate@1.0.0`，事件源 `bridge-peer`；桥不承担编排队列，只做对等连接/委托/过桥 | R-19 / DEC-134 |
| 桥身份与信任 | 每核 ed25519 桥身份密钥（`bridge.key_file`，0600）+ `bridge_id`；每次请求携带短时效桥身份令牌 `bridge1.<payload>.<sig>`（iss/aud/时间窗/jti 防重放，默认 60s）；对端公钥与端点由 `bridge.peers[]` 显式配置，未配置即拒绝 | R-19 |
| 传输 | 复用星门北向 HTTPS 监听 + 桥语义层 `/hub/v1/bridge/*`；不新增监听端口/协议栈、不改南向 `touchpoint.v1`、不动 A2A JSON-RPC | R-19 |
| 端点 | `POST /hub/v1/bridge/hello`、`POST /hub/v1/bridge/heartbeat`、`GET /hub/v1/bridge/catalog`、`POST /hub/v1/bridge/events`、`GET /hub/v1/bridge/situation/summary`、`POST /hub/v1/bridge/delegations`、`GET /hub/v1/bridge/delegations/{delegation_id}`；R-20 增 `POST /hub/v1/bridge/join/request`、`POST /hub/v1/bridge/join/status` | 代码与设计 |
| 能力目录（L1 现状） | `hello` 双向交换 `Catalog{core_id, bridge_id, generated_at_ms, catalog_version, delegate_allowed_skills[], skills[{skill_id, version, purpose, system, sensitivity}]}`；仅含 `delegate_allowed_skills` 白名单 ∩ 在线未隔离已注册 skill；`catalog_version` 为规范 JSON（`generated_at_ms` 置零）sha256；心跳报目录版本；目录仅用于发现展示，目标核受理委托时重新校验 | `core/bridge/bridge_catalog.go` |
| 跨核委托（单跳） | `DelegationRequest{delegation_id, origin_core_id, origin_bridge_id, target_skill, target_version?, intent, context?, requester_subject, requester_dept, max_sensitivity?, trace_id?, deadline_ms?}`；受理校验桥令牌/未隔离/字段/skill 白名单/敏感度 ≤ `delegate_max_sensitivity`；`bridge:deleg_in:<peer>:<delegation_id>` 幂等（同摘要返回原响应、不同摘要 409）；发起核 `bridge:deleg_out:<idempotency_key>` 落盘 + 桥签名回执 + A Gateway 验签 + 对账 matched；写操作双审批（A 审 `bridge.delegate`、B 审本核写步骤） | `core/bridge/protocol.go`、`handler.go` |
| 目标核 principal（现状） | `hub.Identity{Subject: "bridge:<peer_id>", DeptID: delegate_dept, Roles: ["requester"], Scope: delegate_scope, MaxSensitivity: min(请求.max_sensitivity, delegate_max_sensitivity), ActChain: [requester_subject, "bridge:<peer_id>", "agentos-core"]}`；`SubmitIntent` 幂等键 `bridge:<peer>:<delegation_id>` | `handler.go` 279–405 |
| 事件/态势过桥 | 事件按敏感度（缺省 S3）与部门（`allowed_depts`）裁剪，按 `(peer, seq)` 幂等入桥收件箱，**不注入本地事件日志/漏斗/触发器**；态势只读摘要按部门+敏感度裁剪；断线按 `ack_seq` 续传不丢不重 | R-19 |
| 隔离 | 控制面 `quarantine/unquarantine`（ops）持久化；隔离拒绝该对端全部入站（403 `ERR_BRIDGE_QUARANTINED`）、停止出站/过桥、取消双向在途任务与待决审批；解除后重连续传 | R-19 |
| 界面化建桥 | R-20 控制面 `CTR-H-36` / `/api/admin/bridge/*` + 北向镜像 `/hub/v1/bridge-admin/*`；`runtime:bridge_peers` 持久化热加载不重启；邀请-审批双向建桥（`sbinv1.` 一次性邀请码 + 证书指纹 pin + 对端审批队列）；配置动作不走任务审批、进不了 `eval.Gate` | R-20 / DEC-135 |
| 错误码 | `ERR_BRIDGE_AUTH/PEER_UNKNOWN/QUARANTINED/DELEGATION_DENIED/BAD_REQUEST/CONFLICT/INTERNAL/INVITE_INVALID/INVITE_EXPIRED/RATE_LIMITED/JOIN_NOT_FOUND` | `protocol.go` |
| 审计 | 桥事件均写 `audit.TypeAdmin`（`bridge_peer_connected/disconnected/quarantined/...`、`bridge_delegation_sent/accepted/rejected/routed/completed/failed/reconciled` 等），detail 不含令牌/密钥；`audit.Record` 已有 `ActChain []string`、`TraceID`、`Detail` | `core/audit/audit.go` |

### 1.2 缺口：为什么还要「星云跨核协作协议」

现有星桥解决了「两核如何安全连上并把一个任务委托过去」，但离「可管理的跨核协作」还缺五块：

1. **披露只有一层**：只有粗目录（L1），没有按需获取的细清单（L2：输入/输出 schema、绑定工具、副作用、审批要求、限额），也没有版本化、签名、可审计的星核级能力卡（L3）；发现信息与授权/审计证据没有绑定。
2. **授权粒度太粗**：只有桥级信任 + 全局 `delegate_allowed_skills` 开关；没有「对哪个对端暴露哪些域/skill/版本」的出站范围，也没有「本核大脑允许使用对端哪些能力」的入站使用策略；无法逐能力审批、暂停、吊销、按 manifest 摘要锁定。
3. **委派信封不完整**：`DelegationRequest` 没有原始任务引用（`origin_task_ref`）、联邦主体标识、能力引用（`manifest_digest`/`card_digest`）、预算归属、`correlation_id`、hop 链；单跳之外的寻径与责任边界未成文。
4. **跨核审计链未串联**：`act_chain` 目前只有 `[requester_subject, bridge:<peer>, agentos-core]`；没有跨核 `correlation_id` 把 A 侧任务/审批/回执/对账与 B 侧任务/审批/执行/回执串起来，多跳更无法重建路径。
5. **治理不变量未成文可测试**：三道闸不可绕过、敏感度只降不升、无透明路由、撤销即生效、不自动重试写等只散落在实现与 DEC 中，没有 TR-xx 规则清单供下一刀实现与评审逐条验收。

### 1.3 本次正式化边界（只增不改、不推翻既有）

| 做 | 不做 |
| --- | --- |
| 把现有 `Catalog` 正式化为 **L1 粗目录**（字段与 `catalog_version` 规则不变）；在 `hello` 增可选能力协商字段（`capabilities[]`、`card_digest`、`card_version`） | 不改变现有目录字段语义；不把新字段塞进 `Catalog` 改变其 digest 计算；不要求旧对端理解新字段 |
| 新增 **L2 细清单** 与 **L3 能力卡** 端点（`/hub/v1/bridge/capabilities/...`、`/hub/v1/bridge/capability-card`）；均桥令牌鉴权、按对端关系作用域 | 不新增端口/协议栈；不改南向 `tp.v1`；不改 A2A（`/.well-known/agent-card.json` 与 JSON-RPC 方法不变） |
| 新增**能力级双向白名单**数据模型、审批流、生效/吊销语义；持久化复用 `runtime:*` bbolt KV 热加载模式（建议键 `runtime:bridge_capability_grants`） | 不把授权做成任务审批（沿用 R-20 配置动作口径）；不引入租户/多租户/跨体结算/全局目录；不实现控制台 UI（仅 §3.7 提案进积压） |
| 在既有 `DelegationRequest` 上**只增可选字段**形成 v2 信封（`schema`、`correlation_id`、`federated_subject`、`origin_task_ref`、`capability_ref`、`budget`、`hop`）；旧字段/旧行为保持 | 不做透明路由/自动选核/自动 fallback/跨核工具调用透传；不做跨核 child-run 调度器；不做跨体配额/结算 |
| 目标核 principal 正式化：保留机器 `Subject=bridge:<peer_id>`，联邦主体 `bridge-peer/<core_id>`，本地受限角色 `guest-requester`（已拍板 DEC-170），`act_chain` 扩展 | 不跨核透传用户 IdP 令牌或审批凭证；不改变 A 侧 `bridge.delegate` 审批与 B 侧本地审批语义；不做自审批豁免 |
| `audit.Record` 只增可选 `correlation_id`（omitempty）；桥审计 detail 固定 schema 增加 `correlation_id`；回执/对账/状态查询同步携带 | 不改旧审计记录与哈希算法；不新建第二套审计链；不把原始载荷/凭证写入审计 |
| 12 条 TR-xx 可测试规则；DEC-141 / R-23 登记；v7 星云层增补建议措辞（不改 v7 正文） | 本刀不改任何产品代码/配置/部署；不排期抢跑；不启用联邦生态 |

### 1.4 概念与术语（DEC-131 展示口径 + 机器标识符）

| 概念（文档/界面） | 含义 | 机器标识符（不改名） |
| --- | --- | --- |
| 星核 / 星桥 | 同 v7；星桥是两核之间的横向连接 | `core/bridge`、`bridge_id`、`bridge.v1`、`/hub/v1/bridge/*` |
| 星云跨核协作协议 | 本设计正式化的协作语义：分层披露、对称三道闸、显式委派、跨核审计 | 文档概念名；协议版本仍 `bridge.v1` + 能力协商 token |
| L1 粗目录 | 建桥即同步的能力概览 | `Catalog`、`/hub/v1/bridge/catalog`、`hello` |
| L2 细清单 | 按需拉取的 skill 能力清单 | `bridge.capability.manifest.v1` |
| L3 星核级能力卡 | 按对端关系签发的版本化签名能力卡 | `bridge.capability.card.v1` |
| 出站暴露范围 | 本核允许对某对端暴露的能力白名单 | `direction=egress` 的 grant |
| 入站使用策略 | 本核大脑允许使用某对端能力的白名单与上限 | `direction=ingress` 的 grant |
| 跨核意图信封 | 显式委派请求的扩展信封 | `bridge.delegation.v2`（可选 `schema` 字段） |
| 联邦主体 | 跨核调用方在对端命名空间中的受限身份 | `federated_subject=bridge-peer/<core_id>`；本地 `Subject=bridge:<peer_id>` |
| 跨核关联标识 | 贯穿多跳、串起双侧审计链的关联 ID | `correlation_id`（`fcor-<24hex>`） |
| hop 链 | 多跳路径与每跳委派引用 | `hop{hop_index, max_hops, allow_subdelegation, path[]}` |

## 2. 能力披露协议（分层披露）

### 2.1 三层总览

```text
                     ┌──────────────────────────────────────────────────────┐
L1 粗目录（hello 同步） │ 有哪些能力（skill_id/version/purpose/system/sensitivity）│  建桥即得；发现展示与变更检测
                     └──────────────────────────────────────────────────────┘
                                      │ A 核大脑考虑要不要用 X（按需，不广播）
                                      ▼
                     ┌──────────────────────────────────────────────────────┐
L2 细清单（按需拉取）   │ 怎么调用 X：inputs/outputs schema、bound_tools、      │  渐进式披露；缓存有界；digest 绑定
                     │ side_effect、requires_approval、limits、签名           │
                     └──────────────────────────────────────────────────────┘
                                      │ 授权/审计/委派前核验
                                      ▼
                     ┌──────────────────────────────────────────────────────┐
L3 星核级能力卡        │ 本核对该对端承诺/暴露的全部能力 + 联邦策略 + 版本链   │  版本化、签名、过期、可吊销、可审计
（hello 携带或按需拉取） │ + ed25519 桥密钥签名（关系作用域，不跨对端泄漏）        │
                     └──────────────────────────────────────────────────────┘
```

- **披露不构成授权**：L1/L2/L3 只描述能力，任何一次跨核调用都必须同时通过 §3 的三道闸；看到能力 ≠ 有权使用。
- **最小披露**：L1 只含已暴露且在线未隔离的 skill；L2 仅对已授权（或 legacy 允许）能力返回；L3 按对端关系生成，只包含对该对端暴露的能力与策略。
- **不进入本地漏斗**：L1/L2/L3 均只是桥查询/缓存数据，不注入本地事件日志、漏斗或触发器（与过桥事件同一边界）。

### 2.2 L1 粗目录（现有 hello 目录交换正式化）

**schema（现有字段与语义保持不变）**：

```json
{
  "core_id": "hub-b",
  "bridge_id": "bridge-hub-b",
  "generated_at_ms": 1798600000000,
  "catalog_version": "sha256:9b1d...",
  "delegate_allowed_skills": ["alerting.ack_ticket"],
  "skills": [
    {
      "skill_id": "alerting.ack_ticket",
      "version": "1.0.0",
      "purpose": "确认并关闭告警工单",
      "system": "ticketing",
      "sensitivity": "S1"
    }
  ]
}
```

- **同步时机**：`hello` 请求/响应双向交换；`heartbeat` 响应返回接收端当前 `catalog_version`，版本变化时对端重新 `hello`/拉取；建桥（R-20 邀请-审批完成）即完成首次同步。
- **`catalog_version` 规则**：规范 JSON（`generated_at_ms` 置零）的 sha256，保持现行实现；新增的协商字段放在 `hello` 顶层而非 `Catalog` 内，旧对端计算与比较完全不受影响。
- **`hello` 只增可选字段（能力协商）**：

```json
{
  "protocol_version": "bridge.v1",
  "core_id": "hub-a",
  "bridge_id": "bridge-hub-a",
  "catalog": { "...": "同上" },
  "capabilities": ["cap.manifest.v1", "cap.card.v1", "deleg.envelope.v2", "deleg.multihop.v1", "deleg.correlation.v1"],
  "card_version": 7,
  "card_digest": "sha256:8f14e45fceea167a5a36dedd4bea2543..."
}
```

- 旧对端忽略未知字段；未协商到 `cap.manifest.v1`/`cap.card.v1`/`deleg.envelope.v2` 时，该对端关系按 `legacy` 模式运行（只有 L1 + 现有 `delegate_allowed_skills` + v1 信封），新能力不启用、不降级冒充。
- `delegate_allowed_skills` 继续保留（兼容 + legacy 模式），在 `grants` 模式下由出站暴露授权表派生并可被收窄，不能越过桥级 `allowed_depts`/`max_sensitivity`/隔离与启停。

### 2.3 L2 细清单（skill manifest 按需拉取）

**端点**：`GET /hub/v1/bridge/capabilities/{skill_id}/manifest?version=<version>`（桥身份令牌鉴权；位于星门 HTTPS 监听；仅对被叫核已授权给该对端的能力可读）。

- **何时拉取**：A 核大脑在计划里考虑使用 B 的某能力时按需拉取（对齐渐进式披露：不推送全部 skill 细节）；或收到 L3 能力卡后对能力条目按需补全；B 受理委派时用本端实时 manifest 重新校验，不信任 A 缓存。
- **响应（`bridge.capability.manifest.v1`，占位示例）**：

```json
{
  "schema": "bridge.capability.manifest.v1",
  "core_id": "hub-b",
  "bridge_id": "bridge-hub-b",
  "skill_id": "alerting.ack_ticket",
  "version": "1.0.0",
  "manifest_digest": "sha256:5d41402abc4b2a76b9719d911017c592...",
  "purpose": "确认并关闭告警工单",
  "system": "ticketing",
  "domain": "ticketing",
  "sensitivity": "S1",
  "side_effect": "REVERSIBLE_WRITE",
  "requires_approval": true,
  "bound_tools": ["ticketing.ack", "ticketing.close"],
  "inputs_schema": {"type": "object", "required": ["alert_id"], "properties": {"alert_id": {"type": "string"}, "ticket_id": {"type": "string"}}},
  "outputs_schema": {"type": "object", "properties": {"status": {"type": "string"}}},
  "limits": {"max_intent_bytes": 16384, "max_context_bytes": 32768, "max_deadline_ms": 600000},
  "issued_at_ms": 1798600000000,
  "expires_at_ms": 1798686400000,
  "key": {"alg": "ed25519", "key_id": "bridge-hub-b", "public_key": "<base64>"},
  "signature": "<base64 ed25519 over canonical JSON without signature>"
}
```

- **字段来源与边界**：`purpose/system/sensitivity/version/bound_tools` 等从本核运行时注册与 skill 清单/包元数据派生；**不包含**工具实现代码、凭证、审批记录、其他对端授权、内部策略阈值。
- **签名与校验**：`manifest_digest` = 去掉 `signature` 的规范 JSON 的 sha256；`signature` 为桥身份 ed25519 密钥对 digest 的签名；A 用 `bridge.peers[].public_key` 验签，失败/过期 fail-closed。实现落点复用 `shared/sign` 规范摘要与桥密钥签名能力（与桥令牌/回执签名同一套密钥与 canonical JSON 约定）。
- **缓存**：A 按 `(peer_id, skill_id, version, manifest_digest)` 缓存；TTL = `min(expires_at_ms - now, bridge.federation.manifest_cache_ttl_ms)`（默认 5 分钟，已拍板 DEC-174）；委派时把 `manifest_digest` 放进 `capability_ref`，B 校验不符返回 `ERR_BRIDGE_CAPABILITY_MISMATCH`（不自动降级到别的版本）。
- **未授权行为**：对未暴露/不存在/已隔离的 skill 统一返回 404/403 的通用拒绝（不区分「不存在」与「未授权」），并写桥审计（不含敏感细节）。

### 2.4 L3 星核级能力卡（版本化、签名、可审计）

**端点**：`GET /hub/v1/bridge/capability-card`（桥身份令牌鉴权）；`hello` 可选携带 `card_version` + `card_digest`（只带引用，完整卡按需拉取或建桥时拉取）。

- **作用域**：**按对端关系生成**（请求方 peer 视角）：只列本核已对该对端暴露且当前有效的能力与联邦策略；A 看不到 B 只对 D 暴露的能力；卡不是全局目录，也不是持久权威注册中心（P-03 边界不变）。
- **响应（`bridge.capability.card.v1`，占位示例）**：

```json
{
  "schema": "bridge.capability.card.v1",
  "core_id": "hub-b",
  "bridge_id": "bridge-hub-b",
  "card_version": 7,
  "card_digest": "sha256:8f14e45fceea167a5a36dedd4bea2543...",
  "previous_digest": "sha256:2c624232cdd221771294dfbb310aca00...",
  "issued_at_ms": 1798600000000,
  "expires_at_ms": 1798686400000,
  "policy": {
    "max_sensitivity": "S1",
    "allowed_depts": ["it-ops"],
    "max_hops": 1,
    "allow_subdelegation": false,
    "approval_model": "local-governance",
    "delegate_max_sensitivity": "S1"
  },
  "capabilities": [
    {
      "skill_id": "alerting.ack_ticket",
      "versions": ["1.0.0"],
      "manifest_digest": "sha256:5d41402abc4b2a76b9719d911017c592...",
      "domain": "ticketing",
      "sensitivity": "S1",
      "side_effect": "REVERSIBLE_WRITE",
      "requires_approval": true
    }
  ],
  "key": {"alg": "ed25519", "key_id": "bridge-hub-b", "public_key": "<base64>"},
  "signature": "<base64 ed25519 over canonical JSON without signature>"
}
```

- **版本规则**：`card_version` 对 `(本核, 对端)` 单调递增，任何影响该对端可见能力/策略的变更（出站授权新增/暂停/恢复/吊销/过期、版本约束变化、`delegate_*`/peer 敏感度/部门上限变化、skill 上下线）都生成新版本；`card_digest` = 去掉 `signature` 的规范 JSON sha256；`previous_digest` 指向上一个版本，形成可校验的版本链。
- **签发与保存**：卡由本核星桥按当前授权状态确定性生成并用桥身份密钥签名；版本快照持久化（建议 kv 前缀 `bridge:card:<peer_id>:<card_version>`）供审计重放；签发/更换写结构化审计（`bridge_capability_card_issued`，detail 含 card_version/card_digest/previous_digest，不含密钥）。
- **对端验签与缓存**：A 拉取/收到卡后用 `bridge.peers[].public_key` 验签、检查 `core_id/bridge_id` 匹配、`expires_at_ms` 未过期、`card_digest` 与 `previous_digest` 连续；验签失败/过期/链断 fail-closed（该对端新委派拒绝 `ERR_BRIDGE_CARD_INVALID`，写审计，直到取到合法新卡）。
- **能力卡与授权一致性**：卡内 `capabilities` 必须等于「本条对端关系下所有 active 出站暴露授权」的派生视图；`manifest_digest` 与 L2 当前 manifest 摘要一致；合约测试保证 L1 ∩ L2 ↔ L3 一致（TR-03）。
- **过期与续签**：`card_ttl_ms` 建议默认 24h（已拍板 DEC-174）；心跳/访问时可自动续签新版本（`previous_digest` 指向旧版）；过期后新委派拒绝，已受理在途任务按 §3.5 处理。
- **吊销**：出站授权吊销/暂停/删除 → 立即生成不含该能力的新卡版本 + 更新 L1 目录版本；A 在下次握手/心跳/拉取感知差异并失效缓存；B 侧实时授权检查已先一步拒绝新请求（不依赖 A 刷新）。

### 2.5 与 A2A Agent Card 的语义对照

现有 `northbound/discovery.go` 的 A2A Agent Card 位于 `/.well-known/agent-card.json`，面向北向 A2A 客户端公开发现：`name/description/url/version/docs_url/protocolVersion(0.3.0)/provider/capabilities{streaming,pushNotifications,stateTransitionHistory}/defaultInputModes/defaultOutputModes/skills[{id,name,description,tags}]/authentication/endpoints`，无敏感度/部门/签名/版本链/过期。**两者不是同一个东西，不互相替代、不合并**：

| 对照维度 | A2A Agent Card（现有，不变） | 星核级能力卡 L3（新增，桥内） |
| --- | --- | --- |
| 面向对象 | 北向外部 A2A 客户端 / 发现索引 | 已建立桥关系的对端星核（peer-scoped） |
| 鉴权 | 无（公开发现端点） | 桥身份令牌 `bridge1.<payload>.<sig>`，仅桥端点 |
| 内容范围 | 本核运行时已注册触点 skill 的公开摘要（id/name/description/tags），全部可见 | 仅对该对端暴露的已授权能力（skill/版本/manifest_digest/敏感度/副作用/审批要求）+ 联邦策略（部门/敏感度/hop/子委派/审批模型） |
| 版本与完整性 | `version=hub.v1`、`protocolVersion=0.3.0`；无签名、无过期、无版本链 | `card_version` 单调 + `card_digest` + `previous_digest` + `expires_at_ms` + ed25519 桥密钥签名 |
| 敏感度/部门 | 无 | 有（`max_sensitivity`、`allowed_depts`、`delegate_max_sensitivity`） |
| 用途 | A2A 客户端发现、能力协商（D26） | 联邦授权核验、委派校验、审计证据、变更检测 |
| 变更语义 | 随注册表动态生成 | 随授权/策略/目录变更生成新版本，旧版可追溯 |
| 兼容口径 | 保持不变（D25/D26、A2A 语义） | 不通过 `/.well-known` 暴露，不新增 A2A 方法，不改变 A2A `skills[]` 语义 |

### 2.6 版本、过期、吊销与缓存一致性

| 变更 | 新版本/摘要 | 对端感知 | 生效点 |
| --- | --- | --- | --- |
| 出站授权新增/恢复/版本约束变化 | L1 `catalog_version` 变；L3 `card_version+1` | 心跳/hello 发现 card_digest 变化 → 拉取新卡；L2 按需重取 | B 实时检查；A 下次委派以新 digest 引用 |
| 出站授权暂停/吊销/过期 | 新卡不含该能力；L1 可能变 | 同上；A 缓存失效 | 新请求立即拒（B 侧实时判定）；在途按 §3.5 |
| 能力 manifest 变更（新版本/绑定工具变） | 新 `manifest_digest`；L3 条目 digest 变 | 卡/清单 digest 不匹配 | 委派 `capability_ref.manifest_digest` 不符拒绝 `ERR_BRIDGE_CAPABILITY_MISMATCH` |
| 桥身份密钥轮换 | 对端 `public_key` 更新；旧卡验签失败 | 需经控制面审批更新 peer（R-20） | 与既有桥令牌轮换一致；旧卡 fail-closed |
| 对端版本不支持 L2/L3 | 协商缺失 | hello 无对应 capability token | 关系留在 `legacy`，控制台提示不支持能力级授权 |

## 3. 能力级授权管理（对称三道闸 + 双向白名单）

### 3.1 三道闸总览

```text
跨核请求（A 核大脑 → B 核能力）
   │
   ├─ 闸 1 桥级（已有 R-20）：对端已配置/启用/未隔离/桥令牌验签通过 + allowed_depts/max_sensitivity
   │        └─ 不通过：直接拒绝（401/403 ERR_BRIDGE_AUTH/PEER_UNKNOWN/QUARANTINED），不进入后续判断
   │
   ├─ 闸 2 能力级双向白名单（本次正式化，AND）：
   │        A 侧入站使用策略 active（A→B, domain, skill, version, ≤max_sensitivity）
   │        ∧ B 侧出站暴露范围 active（B→A, domain, skill, version, ≤max_sensitivity）
   │        ∧ capability_ref.manifest_digest/card_digest 与双方当前值一致
   │        └─ 不通过：403 ERR_BRIDGE_CAPABILITY_DENIED / ERR_BRIDGE_CAPABILITY_MISMATCH
   │
   └─ 闸 3 任务级不变量（本次正式化）：
            联邦主体 bridge-peer/<A> → B 本地受限 principal（Subject=bridge:<peer>, Roles=[guest-requester],
            Scope=delegate_scope, DeptID=delegate_dept, MaxSensitivity=min(...)）
            → B 本地新任务 → B 自己的意图/漏斗/编排/治理/审批/预算/急停/接管/PEP/回执/对账/审计
            └─ 任何核关口不可被另一核绕过；A 审批/令牌/审批凭证不跨核代替 B 审批
```

**对称含义**：A 与 B 地位对等，互为客户端；每一核同时维护「出站暴露范围」（我允许对方用我什么）与「入站使用策略」（我允许自己用对方什么）。一次调用只有在**两侧各自都批准且 active** 时成立；任一侧吊销即失效。桥级闸与任务级闸不因能力级授权而放宽。

### 3.2 双向白名单数据模型

**持久化与热加载**：建议沿用 R-20 `runtime:bridge_peers` 的机制，新增 `runtime:bridge_capability_grants`（bbolt KV，存储该核全部 grant 记录；存在即覆盖初始/旧配置，原子快照 + 热加载不重启）；读取路径 fail-closed：加载失败或无记录时 `grants` 模式一律拒绝、`legacy` 模式沿用旧白名单。每次状态变更写结构化审计并递增 `revision`。

**统一记录结构（`CapabilityGrant`）**：

```json
{
  "grant_id": "cg-7a1e9c2b4d6f",
  "peer_id": "hub-b",
  "direction": "egress",
  "domain": "ticketing",
  "skill_id": "alerting.ack_ticket",
  "version_constraint": "=1.0.0",
  "local_dept": "it-ops",
  "allowed_requester_depts": ["it-ops"],
  "manifest_digest": "sha256:5d41402abc4b2a76b9719d911017c592...",
  "max_sensitivity": "S1",
  "budget": {"owner": "target_core", "max_steps": 3},
  "allow_subdelegation": false,
  "max_hops": 1,
  "state": "pending_approval",
  "requested_by": "ops:alice",
  "approvals": [
    {"subject": "approver:bob", "decision": "approved", "decided_at_ms": 1798600000000, "approval_ref": "apr-..."}
  ],
  "created_at_ms": 1798600000000,
  "effective_at_ms": 1798600000000,
  "expires_at_ms": 0,
  "updated_at_ms": 1798600000000,
  "revoked_at_ms": 0,
  "revoke_reason": "",
  "revision": 1
}
```

**字段语义（按方向）**：

| 字段 | `direction=egress`（出站暴露，被叫核 B 的本地表） | `direction=ingress`（入站使用，调用核 A 的本地表） |
| --- | --- | --- |
| `peer_id` | 对端 `bridge.peers[].peer_id` | 对端 `bridge.peers[].peer_id` |
| `domain` | 本地 skill 的域（取 skill 元数据 `system`，缺省 `default`） | 对端 skill 的域（从 L1/L2 读取） |
| `skill_id` | 本核允许暴露的 skill | 本核大脑允许调用的对端 skill |
| `version_constraint` | 允许暴露的版本约束（精确 `=x.y.z` 或 semver 区间） | 允许调用的版本约束（建议同时 pin `manifest_digest`） |
| `local_dept` | 该能力以哪个本地部门上下文执行（默认 `bridge.delegate_dept`） | 不使用 |
| `allowed_requester_depts` | 允许哪些请求方部门调用（缺省沿用桥级约束；空数组=不放行新部门） | 不使用 |
| `manifest_digest` | 可选 pin；空=按当前 manifest | 建议必填：审批时看到的清单摘要（变更即失配需重审） |
| `max_sensitivity` | 该能力允许的最大敏感度（≤ `delegate_max_sensitivity` ∩ peer `max_sensitivity`） | 本核允许请求声明的最大敏感度（结果回传同样受限） |
| `budget` | 不适用 | 建议 `{owner: "target_core", max_steps: N}`（预算归属见 OPEN-03） |
| `allow_subdelegation` / `max_hops` | 不适用（由本地 `delegate_*`/`federation` 配置决定是否允许对端子委派） | 本核允许该委派继续向下一跳（默认 false/1，见 OPEN-05） |
| `state` | `pending_approval` → `active` ⇄ `suspended`；终态 `revoked`/`expired` | 同上 |
| `approvals[]` | 审批记录（申请人/审批人/时间/approval_ref，拒绝必填理由） | 同上 |

**有效授权判定（AND）**：

```text
allowed(A→B, X) =
      peer_A.B enabled ∧ connected ∧ ¬quarantined(A,B)
  ∧ A.ingressGrant(A,B,domain,skill,version).state == active
  ∧ B.egressGrant(B,A,domain,skill,version).state == active
  ∧ request.max_sensitivity ≤ min(A.ingress.max_sensitivity, B.egress.max_sensitivity,
                                  B.delegate_max_sensitivity, B.peers[A].max_sensitivity)
  ∧ manifest_digest(request) == B.currentManifest.digest == A.reviewedManifest.digest
  ∧ card_digest(request) == A.cachedCard.digest（未过期，验签通过）
  ∧ hop 约束满足（§4.5）
```

- **授权粒度**：以 `(peer_id, direction, domain, skill_id)` 为唯一业务键；同一键的版本约束/敏感度/上限变更视为修改（需重新审批，`revision+1`）。**默认不允许通配符 `*` 或隐式整域放行**；批量授权 = 在一条申请中显式列出多个 skill（逐条生成 grant，逐条可单独吊销），由审批人整体确认。
- **域的定义**：`domain` 取 skill 元数据 `system`（与 `CatalogSkill.System` 一致，缺失归 `default`）；UI 按域分组展示，但**授权粒度仍是逐 skill**。
- **上限关系**：grant 的 `max_sensitivity` 只能收窄不能放宽桥级 `delegate_max_sensitivity` / peer `max_sensitivity`；scope 仍由 `delegate_scope` 控制，grant 不授予任何新工具/权限；出站 grant 的能力集合是 `delegate_allowed_skills` 在 `grants` 模式下的正式化替代/收窄。
- **落盘前校验**：`version_constraint` 可解析、`skill_id` 合法、`domain` 与 skill 元数据一致、`max_sensitivity` 为 S0–S3 且不超过桥级上限、审批人非申请人且具备审批角色；否则 400 拒绝并审计。

### 3.3 联邦主体 → 本地受限 principal 映射

跨核请求在被叫核 B 不被当作「可信内部主体」，而是**外部 agent 待遇的联邦访客**：

| 维度 | 现实现状 | 正式化口径（建议） | 兼容性 |
| --- | --- | --- | --- |
| 联邦主体 | 无独立字段（`requester_subject` 为对端自报字符串） | `federated_subject = "bridge-peer/" + origin_core_id`（文档/审计）；`origin_requester` 仅作来源元数据（不可信，不参与授权） | 新增可选字段；旧请求缺省时由 `origin_core_id` 推导展示 |
| 本地机器 Subject | `bridge:<peer_id>`（这里的 `peer_id` 是 B 配置中 A 的 peer id） | **保留不变**（任务、审批、审计、幂等记录继续用该 Subject） | 完全兼容 |
| 本地角色 | `Roles: ["requester"]` | 建议改为 `Roles: ["guest-requester"]`（受限访客角色：无内部审批人/ops/domain_owner 资格，不能自审批、不能访问管理 API；仅能作为任务请求人） | 旧任务/审计保留 `requester` 记录；角色对照过渡（OPEN-02） |
| 部门与 scope | `DeptID=delegate_dept`、`Scope=delegate_scope` | 不变；出站 grant 的 `local_dept` 可指定该 grant 的本地部门上下文（默认仍 `delegate_dept`，且不得越出 `delegate_scope`） | 只增可选 |
| 敏感度上限 | `min(请求.max_sensitivity, delegate_max_sensitivity)` | `min(请求.max_sensitivity, A.ingress.max_sensitivity, B.egress.max_sensitivity, delegate_max_sensitivity, peer.max_sensitivity)` | 只收紧（更安全） |
| 审批/预算/急停/接管 | 走 B 本地全链路 | 不变；并明确：A 的审批凭证/IdP 令牌不跨核、不可代替 B 审批；B 的审批人/阈值/TTL/急停/接管/预算全部本地生效 | 语义不变 |
| `act_chain` | `[requester_subject, "bridge:<peer>", "agentos-core"]` | `[origin_requester, "bridge-peer/<root_core>", ...transit cores..., "bridge:<direct_peer>", "agentos-core"]`（单跳：`[origin_requester, "bridge-peer/<A>", "bridge:<peer>", "agentos-core"]`）；`origin_requester` 仅作展示与追溯，不用于授权 | 旧任务保持旧链；新任务扩展（见 §4.6） |

### 3.4 审批流（配置动作，不进任务审批）

沿用 R-20 DEC-135 的治理口径：**星桥配置/授权动作是控制面配置动作，不走任务审批、进不了 `eval.Gate`；但必须角色校验 + 强确认 + 结构化审计 + 审批人分离**。

```text
申请（ops / domain_owner）──► pending_approval ──[非申请人 approver 批准 + 强确认]──► active
                                   │                                                    │
                                   ├─[拒绝，必填理由]──► rejected（不生效，保留记录）       ├─[ops/approver 暂停]──► suspended
                                   └─[超时未决，默认 7 天]──► expired（不生效）            └─[ops/approver 吊销]──► revoked（终态）
                                                                                             active/suspended ──[到期]──► expired
```

- **角色**：申请需 `ops`（或该域 `domain_owner`，已拍板 DEC-169）；批准需非申请人的 `approver`（`ops` 与 `approver` 分离，双人控制）；暂停/恢复/吊销由 `ops` 或 `approver` 执行（强确认 + 理由）；只读角色 `403`。
- **强确认**：沿用 R-20 `confirm` 参数语义（删除/吊销需显式确认字段；缺失 400 `confirmation_required`）；所有变更写审计，detail 含 `grant_id/peer_id/direction/domain/skill_id/version_constraint/max_sensitivity/state/revision/approver`，不含密钥/令牌。
- **跨核无分布式事务**：两侧各自审批自己的本地表；任一侧可先批准，此时状态为「本端已生效、对端未确认」（控制台按对端 L1/L3 展示对端能力卡是否已包含该能力与版本；不自动替对端审批）。调用只有在两侧都 `active` 时才通过闸 2（§3.6 兼容模式例外）。
- **申请入口**：控制面 API（下面的提案端点）；控制台 UI 提案见 §3.7（进积压，不随协议先行实现）。
- **配置动作提案端点（只增，R-23 实现时落地）**：
  - 控制面（回环 + 管理令牌 + ops/approver）：`GET/POST /api/admin/bridge/peers/{id}/capability-grants`；`PATCH /api/admin/bridge/peers/{id}/capability-grants/{grant_id}`；`POST .../{grant_id}/approve`、`.../reject`、`.../suspend`、`.../resume`、`.../revoke`；`GET /api/admin/bridge/capability-grants?state=pending_approval`（待审批队列）。
  - 北向镜像（IdP + `permissions.ops/approver`，只读身份 403）：`/hub/v1/bridge-admin/peers/{id}/capability-grants*` 同语义（与 CTR-N-19 同一模式）。
  - 桥协议（桥令牌）：`GET /hub/v1/bridge/capabilities`（L1 兼容视图，可选）、`GET /hub/v1/bridge/capabilities/{skill_id}/manifest`（L2）、`GET /hub/v1/bridge/capability-card`（L3）；`POST /hub/v1/bridge/delegations` 扩展 v2 信封（§4）。
- **已拍板（OPEN-01 → DEC-169）**：授权审批默认门槛（双人分离 vs ops+强确认）、是否要求 `domain_owner` 参与、待审批超时默认 7 天。

### 3.5 生效、吊销、过期与在途任务语义

| 事件 | 对 grant 的影响 | 对能力卡/目录的影响 | 对新委派 | 对在途任务（已拍板 OPEN-04 → DEC-172） |
| --- | --- | --- | --- | --- |
| 批准（active） | 立即生效（`effective_at_ms`） | L3 新版本 + L1 目录版本更新 | 允许（满足 AND） | 不适用 |
| 暂停（suspended） | 立即停用 | 新卡不含该能力 | 立即拒绝 `ERR_BRIDGE_CAPABILITY_DENIED`（reason=capability_suspended） | 在 B：绑定该 `(peer, skill)` 且未终态的本地任务取消、待决审批置 canceled；已终态/执行中写步骤按对账收敛，不回滚、不自动重试 |
| 吊销（revoked，终态） | 立即失效，不可恢复（重新授权需新建 grant） | 新卡不含该能力 | 立即拒绝 `ERR_BRIDGE_CAPABILITY_DENIED`（reason=capability_revoked） | 同上；不自动重试写、不自动二次委派；A 侧对账据实呈现 failed/unknown，不自动 fallback 到其他核 |
| 过期（expired） | 到 `expires_at_ms` 自动失效 | 新卡不含该能力；续期需重新审批或按策略自动（OPEN-06 → DEC-174） | 拒绝（reason=capability_expired） | 同暂停 |
| 对端能力卡过期/验签失败 | 不改变本地 grant | 对端卡失效 | 拒绝 `ERR_BRIDGE_CARD_INVALID` | 已受理任务按 B 本地治理继续/取消，A 对账不静默重路由 |
| 撤销/暂停在 A 的入站策略 | A 本地立即停用 | A 侧缓存清理 | A 在发出前即拒绝（不发网络请求，无副作用） | 已发出/已受理的按 B 侧规则与 A 对账处理；不自动取消已批准写步骤（避免不明副作用） |

- **撤销不可撤回副作用**：与桥隔离边界一致——撤销只阻止后续与取消未终态任务，不能撤回对端已发生的写操作；结果不明时按 `unknown` 人工判定，不自动重试、不自动回滚（DEC-31）。
- **审计**：`bridge_capability_grant_requested/approved/rejected/suspended/resumed/revoked/expired`、`bridge_capability_denied`（含 reason，detail 固定 schema，无敏感载荷）；关联在途取消复用 `bridge_task_quarantined_canceled` 类似语义但 action 名建议 `bridge_task_capability_revoked_canceled`。

### 3.6 与现有配置字段的兼容与迁移

| 模式 | 触发条件 | 行为 |
| --- | --- | --- |
| 默认关闭（现状） | `bridge.federation.enabled=false`（默认） | 与今日完全一致：只交换 L1 目录、只接受 v1 委派、只按 `delegate_allowed_skills`/`delegate_dept`/`delegate_scope`/`delegate_max_sensitivity` 校验；L2/L3 端点 404；无新审计/存储 |
| `legacy` 对端模式 | `federation.enabled=true` 且该对端未配置 grants 或对端不支持 `deleg.envelope.v2` | 行为同现状（L1 + 旧白名单 + v1 信封）；控制台提示「对端不支持能力级授权，仅桥级+旧白名单」；不得声称已启用三道闸 |
| `grants` 对端模式 | 两侧均协商支持 `cap.manifest.v1`/`cap.card.v1`/`deleg.envelope.v2` 且本端为该对端配置了 grants | 强制闸 2 双向 AND + 闸 3 受限 principal + v2 信封；v1 委派拒绝（`ERR_BRIDGE_CAPABILITY_REQUIRED` 或 `ERR_BRIDGE_BAD_REQUEST`，reason 明确）；出站能力集合由 active egress grants 决定，L1/L3 由 grants 派生 |

- **配置建议（新增 `bridge.federation` 可选段，默认关闭）**：`{enabled(false), default_mode("legacy"), card_ttl_ms(86400000), manifest_cache_ttl_ms(300000), default_max_hops(1), allow_subdelegation(false), grants_max_ttl_ms?, pending_approval_ttl_ms(604800000)}`；`enabled=true` 需要 `bridge.enabled=true` 且 `northbound_listen` 非空（复用现有校验链）。
- **一次性迁移（控制台操作，禁止脚本）**：`legacy → grants` 时控制台提供「从既有白名单导入」：把 `delegate_allowed_skills` 生成 egress grant 草案（`domain` 取 skill 元数据 `system`、`version_constraint` 取当前版本、`max_sensitivity` 取 `delegate_max_sensitivity`、`local_dept=delegate_dept`），逐条经审批后切换该对端为 `grants` 模式；旧配置字段保留只读兼容（`grants` 模式下不作为放行依据，避免隐式放宽）。
- **不引入通配**：迁移不会生成 `*` grant；未在 `delegate_allowed_skills` 里的 skill 不导入。

### 3.7 控制台 UI 提案（进积压，不随协议先行实现）

> 按用户要求，控制台 UI 仅作为提案写入积压，本刀不设计页面实现、不改 `web/console`；实现排期在能力级授权管理/跨核委派协议之后按需另批。

- **入口**：控制台「星桥」页 → 对端详情 → 新增「能力授权」页签（与现有「身份 / 对端 / 邀请 / 申请」并列）；只在 `federation.enabled=true` 时可见。
- **布局**：
  1. 顶部状态条：本端模式（legacy/grants）、对端能力卡版本 `card_version`/`card_digest` 摘要、是否验签通过、是否过期、最近同步时间。
  2. 双栏矩阵：左「本核允许对端使用（出站暴露）」、右「本核可使用对端（入站使用）」；按域分组，行 = skill（名称/版本约束/敏感度/副作用/审批要求）；列 = 状态徽标（生效中/待审批/已暂停/已吊销/已过期/对端未暴露）。对端能力卡变化时高亮「新增/变更/移除」差异行。
  3. 操作：申请暴露/申请使用（弹窗逐 skill 勾选 + 版本约束 + 敏感度 + 上限，强确认）；暂停/恢复/吊销（强确认 + 原因）；approver 在「待我处理」看到「跨核能力授权」待办，带 manifest 摘要与差异摘要，批准/拒绝（拒绝必填理由）。
  4. 安全块：显示对端能力卡签名校验状态与最近一次 `correlation_id` 委派审计链接；不展示密钥、令牌、原始业务载荷。
- **不显示**：内部枚举直出（按 DEC-131 用具体概念：「出站暴露」「入站使用」「星核级能力卡」「跨核委派」）；不提供 manifest 原文在线编辑；不提供脚本/API 密钥导出。
- **控制面 API**：见 §3.4 提案端点；UI 仅调用北向镜像 `/hub/v1/bridge-admin/*`，不直连控制面。
- **积压记录**：roadmap R-23 备注「控制台 UI 提案已写入 §3.7，进积压，不随协议先行实现」。

## 4. 跨核委派协议（显式委派，不做透明路由）

### 4.1 原则：显式委派 ≠ 透明路由

**显式委派（采用）**：

```text
A 核大脑判断「这个任务需要 B 核的能力 X」
  → A 任务计划出现显式步骤（bridge.delegate，参数 target_skill=X 等）
  → A 治理关口审批 bridge.delegate（写操作；A 审批人）
  → A 桥 PEP 验令/幂等/构建跨核意图信封
  → 经桥 POST /hub/v1/bridge/delegations（桥令牌 + v2 信封）
  → B 桥验令牌/闸 2/闸 3 → B 本地新任务（受限 principal）
  → B 自己的编排/治理/审批/执行/回执/审计
  → A 轮询状态 → A 桥签名回执 → A Gateway 验签/对账 → A 任务继续
```

**透明路由（禁止）**：

- 不提供「按能力名自动选核/自动转发」的目录路由或反向代理；
- 不做「跨核透传工具调用」：A 的模型不能把 B 的工具当本地工具直接调，必须走 A 的显式委派步骤与 A 审批；
- 不做「失败自动 fallback 到另一核/另一能力」；不做跨核 child-run 调度器；不会由 B 替 A 静默改写目标核；
- 多跳 A→B→C：B 必须自己产生一个本地显式委派步骤并走 B 的治理审批（B 自己大脑决定），A 不能经 B 透明路由到 C。

**理由**：透明路由会让治理链断在中间（B 未审批即转发、A 的审批覆盖不了 C、预算/敏感度无归属、审计链断点、爆炸半径不可控）；显式委派保证每一跳都有本核大脑决策 + 本核审批 + 本核审计 + 可对账。

### 4.2 跨核意图信封（在 DelegationRequest 上只增可选字段）

现有 `DelegationRequest` 全部字段保留并保持校验/幂等语义；新增字段均可选（`omitempty`），旧对端/旧请求序列化与摘要不变：

| 字段 | 类型 | 必填 | 语义 |
| --- | --- | --- | --- |
| `schema` | string | 否 | `"bridge.delegation.v2"`；缺省按 v1（legacy）处理 |
| `correlation_id` | string | v2 是 | 跨核关联 ID，根发起核生成（`fcor-<24hex>`，由 `origin_core_id + origin_task_id + run_id + step_id + idempotency_key` 的 sha256 前 24 位确定性派生，同一步重试幂等一致）；每跳不变 |
| `federated_subject` | string | v2 是 | 直接调用方联邦主体 `bridge-peer/<origin_core_id>`；必须与 `origin_core_id` 一致（由网关按声明校验） |
| `origin_task_ref` | object | v2 是 | `{core_id, task_id, run_id, step_id, idempotency_key}`：指向本次跨核委派在发起核的原始任务/步骤（用于 A 对账与审计拼接，不携带业务正文） |
| `capability_ref` | object | v2 是 | `{domain, skill_id, version, manifest_digest, card_digest, card_version}`：引用已审核的 L2/L3；`skill_id/version` 必须与既有 `target_skill/target_version` 一致 |
| `budget` | object | 否 | `{owner: "target_core"（默认）或 "origin_core", max_steps?}`；预算归属建议默认 `target_core`（B 的本地预算/限额生效，A 的 `max_steps` 仅为提示上限），不做跨体结算（OPEN-03 → DEC-171） |
| `hop` | object | 否 | `{hop_index, max_hops, allow_subdelegation, path: [{core_id, bridge_id, delegation_id?, received_at_ms?}]}`；缺省等价 `hop_index=1,max_hops=1,allow_subdelegation=false` |
| `origin_signature` | object | 否 | `{alg:"ed25519", key_id, value}`：发起核对信封规范 JSON 的签名，供下游审计证据；只有当下游已配置根核为对端时才验签（`signature_verified=true/false`），**不作为 C 的授权依据**（C 的授权依据是直接对端 B 与 C 的本地闸） |
| `requester_subject` / `requester_dept` | string | 保持必填 | 既有字段；在 B 作为不可信来源元数据，仅用于展示、追溯与 `origin_requester` 记录，不用于授权 |
| `max_sensitivity` | string | 是（v2 亦强制） | 请求上限；与 A ingress、B egress、B delegate 上限取最小（§3.2） |
| `trace_id` / `deadline_ms` / `context` | 保持 | 否 | 既有字段；`context` 只带完成能力所需最小上下文，不得携带 A 的审批凭证/IdP 令牌/密钥 |

**完整信封样例（占位值，非真实密钥/数据）**：

```json
{
  "schema": "bridge.delegation.v2",
  "delegation_id": "dlg-3b7c9e1f2a4d6b8c",
  "correlation_id": "fcor-9f2a6c1d8e4b7a30f5c2d9e6",
  "origin_core_id": "hub-a",
  "origin_bridge_id": "bridge-hub-a",
  "federated_subject": "bridge-peer/hub-a",
  "origin_task_ref": {
    "core_id": "hub-a",
    "task_id": "task-9a1c2f7b",
    "run_id": "run-3",
    "step_id": "step-4",
    "idempotency_key": "idem-6f1c8a2d"
  },
  "requester_subject": "alice",
  "requester_dept": "it-ops",
  "target_skill": "alerting.ack_ticket",
  "target_version": "1.0.0",
  "capability_ref": {
    "domain": "ticketing",
    "skill_id": "alerting.ack_ticket",
    "version": "1.0.0",
    "manifest_digest": "sha256:5d41402abc4b2a76b9719d911017c592...",
    "card_digest": "sha256:8f14e45fceea167a5a36dedd4bea2543...",
    "card_version": 7
  },
  "intent": "确认并关闭告警 ALT-2041（工单 TK-8891）",
  "context": {"alert_id": "ALT-2041", "ticket_id": "TK-8891"},
  "max_sensitivity": "S1",
  "trace_id": "trace-3e9a0c7d",
  "deadline_ms": 300000,
  "budget": {"owner": "target_core", "max_steps": 3},
  "hop": {
    "hop_index": 1,
    "max_hops": 1,
    "allow_subdelegation": false,
    "path": [{"core_id": "hub-a", "bridge_id": "bridge-hub-a"}]
  },
  "origin_signature": {"alg": "ed25519", "key_id": "bridge-hub-a", "value": "<base64>"}
}
```

**幂等与摘要**：B 仍按 `(peer_id, delegation_id)` + 整个请求规范 JSON 摘要判重；相同 `delegation_id` 摘要不同 → 409 `ERR_BRIDGE_CONFLICT`；`SubmitIntent` 幂等键仍 `bridge:<peer>:<delegation_id>`。A 侧 `delegation_id` 仍由命令 `idempotency_key` 派生 `dlg-<sha256 前 16 位>`；多跳时每一跳由该跳发起核用自己的命令幂等键派生新的 `delegation_id`。`correlation_id` 仅用于关联，不替代幂等键。

**A 侧 `bridge.delegate` 工具参数扩展（可选）**：在既有 `peer_id/target_skill/intent/target_version?/context?` 基础上只增可选 `domain?`、`manifest_digest?`、`card_digest?`、`max_hops?`、`allow_subdelegation?`、`budget_owner?`；缺省由 A 的入站策略与桥配置填充。工具调用仍走 A 的 `bridge.delegate` 审批与桥 PEP（幂等/审批凭证/args_digest 不变）。

### 4.3 被叫核受理流程（B 侧）

1. **桥级闸**：`requirePeer` 验桥令牌（iss/aud/时间窗/jti 防重放）；未配置/隔离/禁用拒绝（401/403）；字段与大小上限校验（`intent ≤ 16384` 等既有上限）。
2. **信封校验**：
   - `schema` 缺省：走 v1 既有流程（仅 `legacy` 模式；`grants` 模式拒绝并提示需要 v2）。
   - `schema=bridge.delegation.v2`：`correlation_id` 格式 `fcor-<24hex>`；`federated_subject == "bridge-peer/"+origin_core_id`；`origin_core_id/origin_bridge_id` 与令牌 claims 一致（既有校验）；`capability_ref.skill_id/version` 与 `target_skill/target_version` 一致；`origin_task_ref` 必填且不含控制字符/超长；`hop.path` 非空且 `path[0].core_id` 为根核、`len(path)==hop_index`、`path[hop_index-1].core_id==origin_core_id`、`hop_index ≤ max_hops`、无重复 core（默认拒绝环路）；超限/不一致 → 403 `ERR_BRIDGE_HOP_LIMIT` 或 400 `ERR_BRIDGE_BAD_REQUEST`。
3. **闸 2 能力级 AND 校验**（B 侧实时，不依赖 A 缓存）：
   - 查 `egressGrant(B→A, domain, skill, version)` 必须 `active` 且 constraints 通过（`local_dept`、`allowed_requester_depts`、`max_sensitivity`、`version_constraint`）；
   - 校验 `manifest_digest` 与当前 manifest 一致、`card_digest/card_version` 与当前对 A 的能力卡一致（若 A 引用旧卡 → 409 `ERR_BRIDGE_CAPABILITY_MISMATCH`，B 不自动替 A 刷新）；
   - 敏感度 `≤ min(egress.max_sensitivity, delegate_max_sensitivity, peer[A].max_sensitivity)`；
   - 任一不通过 → 403 `ERR_BRIDGE_CAPABILITY_DENIED`（reason 细分 `capability_not_exposed/version_not_allowed/sensitivity_exceeded/capability_suspended/capability_revoked`）或 409 `ERR_BRIDGE_CAPABILITY_MISMATCH`；拒绝写审计 `bridge_capability_denied`/`bridge_delegation_rejected`。
4. **闸 3 主体映射**：构造本地受限身份（§3.3）：`Subject="bridge:"+peer_id`、`Roles=["guest-requester"]`（建议）、`DeptID=egress.local_dept`（默认 `delegate_dept`）、`Scope=delegate_scope`、`MaxSensitivity=min(请求, ingress, egress, delegate_max, peer.max)`、`ActChain=[requester_subject, "bridge-peer/<root>", ...transit..., "bridge:<direct_peer>", "agentos-core"]`；`origin_requester` 仅入审计 detail。
5. **幂等**：`bridge:deleg_in:<peer>:<delegation_id>` 同摘要返回原 `task_id` 响应（不重复建任务）；不同摘要 409。
6. **本地任务**：`SubmitIntent(ident, IntentRequest{Text: intent, IdempotencyKey: "bridge:<peer>:<delegation_id>", TaskHint: {SkillID: target_skill, SkillVersion: target_version, Context: context}, TraceID: trace_id})`；任务完全走 B 的意图/漏斗/编排/治理/审批/PEP/执行/回执/对账/审计；B 审批要求由 B 治理按工具副作用决定（写默认审批、不可逆双人、无自审批豁免）；B 的急停/接管/预算/配额/限流全部生效；B 不得因「跨核请求」减免审批或跳过治理。
7. **落盘与审计**：写 `deleg_in` 记录（增可选 `correlation_id`、`hop`、`capability_ref`、`federated_subject`、`origin_task_ref`）；写 `bridge_delegation_accepted`（detail 含 `delegation_id/task_id/skill/correlation_id/card_version/hop_index`，不含令牌/明文上下文）；任务审计写 `correlation_id`。
8. **响应**：既有 `{accepted, delegation_id, task_id, status, accepted_at_ms}` + 可选 `correlation_id`、`principal{subject, roles, dept_id, max_sensitivity}`、`capability_ref{manifest_digest, card_digest}`。

### 4.4 结果回流、失败与拒绝语义（对齐 DEC-31）

- **状态查询**：既有 `GET /hub/v1/bridge/delegations/{delegation_id}`（仅创建该委托的同一 peer 可查）；返回 `delegation_id, task_id, status, terminal, outcome(succeeded|failed|unknown), reason, summary, approvals[], receipts[]`；可选新增 `correlation_id`、`hop_index`、`root_core_id`、`capability_ref.manifest_digest`。不返回业务原始载荷全文，只给摘要/引用。
- **A 侧回执与对账**：A 轮询到终态后构造桥签名 `Receipt`（`Kind=command, ToolName=bridge.delegate`，含 `ArgsDigest/IdempotencyKey/TaskId/RunId/StepId/ResultJson/ResultDigest/TraceId`）；`ResultJson` 只增可选 `correlation_id`、`capability_ref`、`hop_count`、`remote_principal` 摘要；A Gateway 既有验签/绑定/`receipt`/`reconcile matched` 流程不变。
- **三类结果严格区分（拒绝语义，已拍板 OPEN-04 → DEC-172）**：

| 类别 | 触发 | 协议表现 | B 侧副作用 | A 侧行为 |
| --- | --- | --- | --- | --- |
| 不予受理（pre-acceptance） | 桥级/能力级/信封/幂等冲突/授权拒绝 | HTTP 4xx + `ERR_BRIDGE_*`；`accepted:false` 语义 | **无副作用**（未建任务、未审批、未执行） | 显式失败；不自动重试、不自动 fallback 到其他核/能力；记录拒绝 reason |
| 已受理后本地拒绝/失败（terminal failed） | B 本地治理拒绝审批、B 急停/接管、执行失败、撤销取消未终态 | 状态查询 `terminal:true, outcome:"failed", reason`（如 `approval_rejected/estop_active/capability_revoked/...`） | B 本地任务存在并走完对账/审计；写步骤是否发生副作用由 B 回执/对账如实呈现 | A 记录 failed 回执与对账结果；不自动重试写、不自动二次委派（DEC-31） |
| 结果不明（unknown） | 已受理但 B 脑死亡/响应超时/回执丢失 | 超时回 `unknown` 回执 → A `ReconcileStep` 查对端；仍不明 → `unknown` 进人工判定队列 | B 可能已执行写（不可假设）；恢复后对账收敛 | 严格人工判定；不猜测、不自动重试操作、不自动二次委派 |

- **拒绝理由**：B 审批拒绝必须携带非空 `comment`（既有规则）；能力级拒绝返回固定 reason 枚举 + 审计 detail，不向 A 泄漏 B 内部策略细节（如具体哪个审批人/阈值），只返回通用类别与 `correlation_id`。
- **不自动重试/不自动 fallback**：任何写委派失败后，A 只能显式重新发起新任务/新审批（新 `delegation_id` 或人工操作）；网络重发仅在同 `delegation_id` 幂等语义内进行，不产生重复副作用。

### 4.5 多跳委派（A→B→C）

默认关闭：`max_hops=1`、`allow_subdelegation=false`（已拍板 OPEN-05 → DEC-173）。开启需同时满足：

1. A 的入站策略对应 grant 显式允许 `allow_subdelegation=true` 且 `max_hops ≥ 2`；A 在 v2 信封中声明；
2. B 本地配置 `bridge.federation.allow_subdelegation=true`（默认 false）且 B 对该委派有本地决定权；
3. B 自己作为新的发起核对 C 发起**新的显式委派**：B 生成新的 `delegation_id`（由 B 本地的命令幂等键派生）、以 B 本地任务（`bridge:<A peer>` 受限身份发起的任务，或 B 自己任务）的计划步骤 `bridge.delegate` 触发；走 B 的治理审批与桥 PEP；`origin_core_id=B`、`origin_bridge_id=bridge-hub-b`（保持既有 `origin_* == 令牌 claims` 校验）；`correlation_id` 沿用根值；`hop.hop_index = 2`；`hop.path = [A 跳条目, B 跳条目]`；`federated_subject=bridge-peer/hub-b`；`origin_task_ref` 指向 B 的本地任务；
4. C 侧按 §4.3 处理：直接对端是 B，授权依据是 C 的 egress grant 对 B + C 的 ingress/本地策略；C 看到 `hop_index=2 ≤ max_hops`、`path[0]=A`、`path[1]=B`（`path[1].core_id==origin_core_id`），记录根核 `A` 与 `correlation_id` 供审计；`origin_signature` 若 C 配置了 A 为 peer 则验签，否则仅存证据并标 `signature_verified=false`（不用于授权）；
5. 结果按跳回流：C→B（B 轮询、验签回执、B 对账）→ A（B 的委托状态为 A 的远端回执内容）；A 不直接联系 C；
6. 限制：`hop_index > max_hops` → 403 `ERR_BRIDGE_HOP_LIMIT`；路径不一致/环路 → 400 `ERR_BRIDGE_BAD_REQUEST`；每跳仍各自执行闸 1/2/3、审批、预算、审计、幂等；任一跳 unknown 由该跳发起方按既有对账收敛，A 只看到 B 的终态/unknown 并按 DEC-31 处理。

```text
A 任务（step: bridge.delegate → B 的 X）           correlation_id = fcor-...
   │ hop.path=[A], hop_index=1, max_hops=2, allow_subdelegation=true
   ▼
B 任务（受限主体 bridge:<A>，本地审批）──B 大脑决定子委派──┐
   │  B 本地步骤 bridge.delegate → C 的 Y（B 审批 + 桥 PEP）│
   │  hop.path=[A,B], hop_index=2, max_hops=2              │
   ▼                                                       │
C 任务（受限主体 bridge:<B>，C 本地审批/执行/回执）◄────────┘
   │ 结果 C→B（B 对账）→ A（A 对账，仅见 B 的终态）
```

**不做**：A 不能把 C 直接写进目标核让 B 转发（除非 B 自己显式发起新委派并走 B 治理）；不提供跨核路由表；不做全局最短路径/自动选核；不做跨核 child-run 编排；不做自动重试或跨跳补偿回滚。

### 4.6 审计链跨核：`act_chain` 扩展与 `correlation_id`

- **`act_chain` 扩展（只增元素，字段类型 `[]string` 不变）**：
  - 规则：`[origin_requester, "bridge-peer/<root_core_id>", ...(每跳 transit core "bridge-peer/<core>")..., "bridge:<direct_peer_id>", "agentos-core"]`
  - 单跳 A→B（B 侧本地任务）：`[requester_subject, "bridge-peer/hub-a", "bridge:<B 配置中 A 的 peer_id>", "agentos-core"]`；
  - 两跳 A→B→C（C 侧本地任务）：`[requester_subject, "bridge-peer/hub-a", "bridge-peer/hub-b", "bridge:<C 配置中 B 的 peer_id>", "agentos-core"]`；
  - 旧/legacy 任务与既有 `[requester_subject, "bridge:<peer>", "agentos-core"]` 完全兼容（不重写历史）；`origin_requester` 在 v2 下由 `origin_task_ref`/`requester_subject` 校验后只作展示与追溯，**不参与授权**（受限角色与 scope 才是授权依据）。
- **`correlation_id`**：
  - 根发起核在创建跨核委派时确定性生成 `fcor-<24hex>`，写入 A 的 `bridge:deleg_out:<idempotency_key>` 出站记录、A 的任务/步骤/command/receipt/reconcile/bridge 审计记录；
  - 随 v2 信封传到 B，B 写入 `deleg_in` 记录、B 本地任务审计（intent/approval/command/receipt/reconcile/bridge 事件）以及可选的 bridge 审计 detail；
  - 多跳每跳沿用同一 `correlation_id`，各跳新增自己的 `delegation_id` 与 hop 条目；
  - `audit.Record` 只增可选顶层字段 `CorrelationID string json:"correlation_id,omitempty"`（旧记录无此字段、序列化与哈希不变；新记录纳入哈希，保持链 valid）；`Detail` 保持既有字符串格式，桥事件 detail 追加 `correlation_id=...`（固定字段顺序/转义约定，仍不含令牌/密钥/原始载荷）；
  - **对账拼接**：审计查询新增可选过滤参数 `correlation_id`（建议 `GET /hub/v1/audit?correlation_id=...`，北向只读、按调用者权限裁剪；控制面/控制台审计页后续接入）；把 A/B（及多跳各核）按 `correlation_id` 筛出的链按 `act_chain`/时间排序，即可还原「谁在哪个核、哪个任务/步骤、经过哪些审批、每跳结果与摘要」。不建跨核共享审计库、不复制对端哈希链（各自保持本地 valid，证据导出各自带链校验）。

### 4.7 端点与错误码增量（提案，R-23 实现时落 SD）

| 类别 | 增量 | 说明 |
| --- | --- | --- |
| 桥协议（桥令牌） | `GET /hub/v1/bridge/capabilities/{skill_id}/manifest`（L2）；`GET /hub/v1/bridge/capability-card`（L3）；既有 `POST /hub/v1/bridge/delegations` / `GET /hub/v1/bridge/delegations/{id}` 扩展可选字段 | 全部挂现有星门 HTTPS + `/hub/v1/bridge/*` 前缀；不改既有路径语义 |
| 控制面（管理令牌 + ops/approver） | `/api/admin/bridge/peers/{id}/capability-grants*`（CRUD/approve/reject/suspend/resume/revoke）；`GET /api/admin/bridge/capability-grants?state=` | 复用 R-20 控制面与强确认模式；`CTR-H-37` 候选编号由 SD 实现时登记 |
| 北向镜像（IdP + permissions.ops/approver） | `/hub/v1/bridge-admin/peers/{id}/capability-grants*` | 控制台浏览器调用；只读身份 403；`CTR-N-21` 候选编号由 SD 实现时登记 |
| 审计 | `GET /hub/v1/audit?correlation_id=` 可选过滤（建议） | 只读、按调用者可见性裁剪 |
| 错误码（新增常量） | `ERR_BRIDGE_CAPABILITY_DENIED`(403)、`ERR_BRIDGE_CAPABILITY_MISMATCH`(409)、`ERR_BRIDGE_CARD_INVALID`(403)、`ERR_BRIDGE_HOP_LIMIT`(403)、`ERR_BRIDGE_CAPABILITY_REQUIRED`(403，legacy 请求打到 grants 模式) | 既有错误码全部保留；新错误码仅在 `federation.enabled=true` 的 `grants` 路径出现 |
| 存储（kv 前缀，不新增桶） | `runtime:bridge_capability_grants`；`bridge:card:<peer_id>:<card_version>`；`bridge:peer_card:<peer_id>`；`bridge:manifest_cache:<peer_id>:<skill_id>:<version>`（可选，缓存）；既有 `bridge:deleg_in/out` 记录只增可选字段 | 复用 R-20 runtime KV 热加载模式；不新增 bbolt 桶/PG 表 |
| 配置 | `bridge.federation{enabled, default_mode, card_ttl_ms, manifest_cache_ttl_ms, default_max_hops, allow_subdelegation, pending_approval_ttl_ms}` | 默认关闭；`enabled=true` 要求 `bridge.enabled=true` 与 `northbound_listen` 非空 |
| 审计事件（新增，均 `audit.TypeAdmin`，detail 固定 schema） | `bridge_capability_grant_requested/approved/rejected/suspended/resumed/revoked/expired`、`bridge_capability_denied`、`bridge_capability_card_issued`、`bridge_capability_manifest_denied`、`bridge_delegation_hop_rejected` | 不含令牌/密钥/原始业务载荷 |

## 5. 治理不变量与可测试规则（TR-xx）

### 5.1 可测试规则（下一刀实现/评审必须逐条验证）

| 规则 | 不变量 | 落地位置与测试方式 |
| --- | --- | --- |
| TR-01 | **桥级闸不可绕过**：未配置/禁用/隔离的对端请求一律拒绝；任何能力授权、能力卡、L2 清单都不能覆盖桥隔离/禁用；跨核调用只发生在已建立 `bridge.peers[]` 关系内 | 桥处理器单测：quarantine/disabled/unknown peer 分别打 L2/L3/delegations/v2 信封 → 401/403 且无副作用；审计含拒绝；隔离期间能力卡拉取也拒绝 |
| TR-02 | **双向白名单 AND**：调用放行必须同时满足 A 侧 ingress grant active 与 B 侧 egress grant active；单边 active 不得放行；不得隐式通配 `*` 或默认允许；版本必须在约束内 | 表驱动单测：仅 A 有/仅 B 有/两侧有但版本不符/域不符/已暂停/已吊销/已过期 → 全部拒绝；legacy 模式只走旧白名单且不声称三道闸；未知 `domain` 拒绝 |
| TR-03 | **L3 能力卡完整性与最小作用域**：卡必须用对端 `bridge.peers[].public_key` 验签通过、`core_id/bridge_id` 匹配、`card_digest` 与 `previous_digest` 链连续、未过期；卡只含对该对端暴露的 active 能力；卡内 `capabilities` 必须等于该对端 active egress grants 派生视图且 `manifest_digest` 与 L2 一致 | 验签单测：篡改卡字段/换 key/过期/断链 → 拒绝并标 `ERR_BRIDGE_CARD_INVALID`；双对端测试：B 对 A/D 暴露不同能力集，A 拉到的卡只含对 A 的部分；合约测试核对 L1∩L2↔L3 一致 |
| TR-04 | **L2 最小披露**：manifest 只对已授权（或 legacy 允许）且在线未隔离的 skill 返回；不包含工具实现/凭证/审批记录/其他对端授权/内部策略；未授权/不存在统一拒绝不泄漏存在性；B 受理时用实时 manifest 重新校验，不信任 A 缓存 | 单测：未授权 skill 返回通用 404/403、无区别；响应 JSON 扫描不含 `bridge.key`/token/其他 peer_id 能力；A 缓存被改后发 v2 委派 → `ERR_BRIDGE_CAPABILITY_MISMATCH` |
| TR-05 | **任务级治理不降级**：跨核请求在 B 生成新本地任务 + 受限 principal（`Subject=bridge:<peer>`、角色 `guest-requester`、scope 限定、部门限定）；B 的审批/急停/接管/预算/配额/审计全部生效；A 的审批凭证/IdP 令牌不跨核、不代替 B 审批；无自审批豁免；B 审批写操作仍按本地规则（写默认审批、不可逆双人） | 端到端：A 审批 `bridge.delegate` 后发到 B，B 写步骤仍需 B 审批人批准；伪造/携带 A 审批凭证不生效；B 急停/接管阻断 B 任务；B 审批人拒绝需理由；`guest-requester` 调管理 API/审批接口 403 |
| TR-06 | **敏感度只降不升**：有效敏感度 = `min(请求.max_sensitivity, A.ingress.max_sensitivity, B.egress.max_sensitivity, B.delegate_max_sensitivity, peer.max_sensitivity)`，未知按 S3；超过任一部分即拒；回执/状态/摘要不返回超限内容 | 表驱动覆盖 S0–S3 与各上限组合；缺省/非法值按 S3 拒绝；超限委派 403 且无本地任务；状态查询只返回摘要/引用与 `result_digest` |
| TR-07 | **显式委派、无透明路由**：每一次跨核调用都有 A 侧显式 `bridge.delegate` 计划步骤 + A 审批 + 桥 PEP 幂等/审批校验与本地出站记录；代码中不存在按能力名自动选核/自动转发/自动 fallback/跨核透传工具调用的路径；委派失败不自动重试写、不自动二次委派（DEC-31） | 代码审阅 + 集成测试：无 `bridge.delegate` 审批凭证的调用被 PEP 拒；对端拒绝/超时后不产生对第二核的新请求、不重发新 `delegation_id`；断网/脑死亡只走既有 `unknown` 人工路径；检查不存在 `auto_route`/fallback 逻辑 |
| TR-08 | **多跳上限与子委派许可**：默认 `max_hops=1`、`allow_subdelegation=false`；多跳需 A 策略 + B 配置显式允许；每跳新建本地委派记录、走双方治理与审批、`hop_index` 严格递增 ≤ `max_hops`、`path[0]` 为根、`path[hop_index-1]==origin_core_id`、默认拒绝环路；超限/路径不符拒绝 | 单测/E2E：默认配置下 B 试图子委派 → 拒绝/不发送；开启后 A→B→C 全链通过且三段审计 `correlation_id` 相同、每跳双审批/双回执；`hop_index>max_hops`、伪造/断链 path、环路 → 403/400 且无任务 |
| TR-09 | **撤销即时生效**：grant 暂停/吊销/过期后 B 侧新请求立即拒绝（不依赖 A 刷新缓存）；未终态在途任务与待决审批取消、写审计；不能撤回已发生副作用，不自动重试/回滚；能力卡新版本不含被吊销能力；A 侧对账据实呈现不静默 fallback | E2E：审批通过→委派成功；吊销→立即新委派 403、在途任务 canceled/审批 canceled、B 审计链 valid；对端缓存未刷新时用旧 card_digest 委派 → `ERR_BRIDGE_CAPABILITY_MISMATCH` 或 `CAPABILITY_DENIED`；不产生对第三核请求 |
| TR-10 | **幂等与重复**：同 `(peer, delegation_id)` 同摘要幂等返回原响应/原任务；不同摘要 409；`correlation_id` 跨跳不变；重发/重放不重复建任务/审批/副作用；`bridge:deleg_in/out` 与 `SubmitIntent` 幂等键保持 | 幂等测试：重复 POST 返回同 `task_id`；改一个字段重用 `delegation_id` → 409；A 重发/重启恢复对账不新增任务；多跳各跳 `delegation_id` 独立但 `correlation_id` 一致 |
| TR-11 | **审计链跨核可对账**：相关审计记录带同一 `correlation_id`；`act_chain` 符合扩展格式（根核前缀 `bridge-peer/` + 每跳 transit + 直接对端 `bridge:<peer>` + `agentos-core`）；旧记录/旧哈希不变、新记录纳入哈希后各自链 `valid=true`；按 `correlation_id` 可还原完整调用路径与每跳结果 | 审计测试：单跳/两跳后 A/B/C 链 `valid=true`；按 `correlation_id` 筛选出的记录能拼出 `act_chain` 路径与每跳审批/回执/对账；旧数据升级后链校验仍通过；审计导出无令牌/密钥/原始载荷 |
| TR-12 | **联邦不越权、不泄漏**：L1/L2/L3 与委派响应不返回未授权能力/其他对端信息/原始业务载荷全文/凭证；控制面只经 IdP/管理令牌 + 角色 + 强确认 + 审计；桥协议只用桥身份令牌；A2A Agent Card 不暴露能力卡/不新增 A2A 方法；外部 A2A 客户端不能经北向绕过桥级/能力级闸 | 负例测试：只读身份调用授权 API 403；无 ops/approver 审批 403；A2A `/.well-known/agent-card.json` 快照对比无新增字段；外部 A2A `message/send` 无法触发未授权跨核委派；L2/L3 响应扫描无敏感信息；审计 detail 无密钥/令牌 |

### 5.2 测试与验收建议（下一刀实现时执行）

- **单元测试**：grant 状态机/校验/权限/强确认；L1 目录与 `catalog_version` 兼容；L2 manifest 生成/签名/最小披露/缓存 TTL；L3 能力卡生成/签名/版本链/过期/伪造/关系作用域；v2 信封字段校验/摘要/幂等/路径检查；principal 映射与敏感度取最小；audit `correlation_id` 旧记录哈希兼容。
- **集成/E2E**：双实例（沿用 R-19 开发机 hub-a/hub-b + R-20 邀请-审批建桥）跑通：legacy 行为回归 → 导入 grants → 双向授权审批 → L2/L3 拉取验签 → v2 委派双审批全链 → 撤销/暂停/过期在途取消 → 旧卡/旧 manifest 失配负例 → 多跳 A→B→C（默认拒绝 + 开启通过）→ 桥隔离/脑死亡 `unknown` 人工判定 → 审计链双侧 `valid` + `correlation_id` 拼接。
- **验收门槛**：`GOMAXPROCS=2 go run ./scripts/check` 全量 PASS（含 `-race -skip-demo` 按上一刀惯例）；零注释、复杂度/导入门禁；不改既有 `bridge_*` 测试语义（仅增用例）；`architecture-v7.md` 若需更新须用户拍板后另刀。

## 6. 与既有决定的对照与张力

| 编号 | 既有决定/口径 | 对照结果 | 张力与处理建议 |
| --- | --- | --- | --- |
| C-01 | **ws-c0f3d9610b / R-20 DEC-135**：星云组网纯界面 + 协议 + 审批，禁止脚本；「不重新部署、不只靠两边各自配——在一个星核里配置，通过协议和审批完成双向配置」；配置动作不走任务审批、进不了 `eval.Gate` | **一致**：能力级授权、暂停、吊销、导入均走控制台/控制面 API + 角色 + 强确认 + 审批人分离 + 审计，不提供脚本入口；跨核侧仍靠协议（能力卡/清单交换、委派）完成，不靠改配置重启；本地审批 = 配置动作审批（不走任务审批） | 需在实现时把「从白名单导入」也放控制台操作而非脚本；控制台 UI 是积压项，但 API/协议先行不能成为绕过 UI 的部署脚本理由；OPEN-01/07 已拍板（DEC-169/DEC-175） |
| C-02 | **互为客户端模型**（星桥设计 §1.1/§2.1）：A/B 对等，任一核可同时作为发起核与目标核，无主从/无中央控制器 | **一致**：每核同时维护出站暴露表与入站使用表；双向 AND；多跳中 B 既是 A 的被叫核又是 C 的调用核（B 自己审批）；无中心目录/控制器 | 无实质冲突；实现时确保控制面 API/UI 同时支持两方向，不把某一方向做成默认主导 |
| C-03 | **D52 / star-bridge-design §1.2**：星桥不承担编排；发起核编排器唯一持有整体任务状态，目标核把委托作为本地任务执行；不建跨体 child-run 编排 | **一致**：跨核委派只是 A 任务中的一个显式步骤（`bridge.delegate`），B 只执行本地任务；多跳由 B 自己的任务/大脑决定，不做跨核 child-run 调度器或自动路由 | 需明确「多跳 ≠ 跨核编排服务」：B 的子委派是 B 本地任务的一个步骤，A 不直接控制 C；OPEN-05 默认关闭多跳 |
| C-04 | **D2 / D50 / v7 §1.3/§13**：「星云联邦生态仍概念保留」；不启用多星体目录、跨体 child run 编排、跨体配额/结算、多租户、统一控制面；C1–C3 回归条件 | **存在口径张力（需用户拍板）**：本次正式化跨核协作协议（分层披露 + 双向授权 + 显式多跳委派）是「星云层」的协议落地，虽不建联邦生态（无全局目录/结算/多租户/统一控制面），但比 R-19 的点对点星桥更接近联邦协作语义 | 如实列出、不擅自推翻：本文与 v7 建议措辞坚持「**星云联邦生态仍概念保留、不启用**」；把本次定位为「点对点/显式多跳的跨核协作协议（R-23 设计定稿）」，能力卡/清单是关系作用域运行时视图而非持久权威目录；是否把 v7 星云行从「概念保留」改为「协作协议设计定稿（联邦生态仍概念保留）」、是否新增 D53/VC-16，列入 OPEN-08 待用户拍板 |
| C-05 | **D25 原生协议优先 / D26 北向客户端兼容与能力协商**：北向 `hub.v1`、A2A 0.3.0 语义与兼容降级；星门监听复用；不新增端口/协议栈 | **一致**：新端点全部挂 `/hub/v1/bridge/*`（桥令牌）；不改 A2A JSON-RPC 方法与 Agent Card 语义；hello 增可选能力协商字段，旧对端忽略未知字段并按 `legacy` 降级，不破坏 D26 | 安全提示：旧对端不支持 v2 时无法强制三道闸，只能在控制台如实标记「legacy 仅桥级」；是否要求 `grants` 模式必须双端协商通过、否则拒绝启用，建议按本文执行（OPEN-08） |
| C-06 | **A2A 语义（northbound/adapters/a2a 与 Agent Card）**：A2A 仅作北向客户端兼容适配层，不承载桥协议；`/.well-known/agent-card.json` 公开发现 | **一致**：L3 能力卡与 A2A Agent Card 明确区分（§2.5），不合并、不通过 `/.well-known` 暴露、不新增 A2A 方法；外部 A2A 客户端仍只能按北向协议提交任务，跨核委派只能由星核大脑显式发起并走桥闸 | 实现时避免把能力卡字段塞进 Agent Card 或 A2A `skills[]`；快照测试防回归 |
| C-07 | **DEC-31 不自动重试写 / `unknown` 人工判定**：超时/脑死亡回 `unknown` 回执 → ReconcileStep → 人工；不自动重试写、不自动二次委托 | **一致**：§4.4 三类结果严格区分；pre-acceptance 无副作用、terminal failed 据实呈现、unknown 人工判定；撤销/暂停在途取消但不回滚、不重试；无自动 fallback | 保持既有 ReconcileStep/Gateway 语义不动；v2 只增字段与 reason 枚举，不改变对账状态机 |
| C-08 | **DEC-131 概念命名 / D49 / P-07**：界面与文档用具体概念（星核/星桥/星云/星锚/星门），机器标识符不改名（`bridge.v1`、`/hub/v1/bridge/*`、`delegate_allowed_skills`、`act_chain`、`touchpoint_id` 等） | **一致**：新增机器字段 `capability_ref`/`correlation_id`/`federated_subject`/`hop` 等保持英文机器名；文档/界面用「能力授权/出站暴露/入站使用/星核级能力卡/跨核委派/跨核访客主体」等具体概念 | 控制台展示命名建议见下表；不把内部枚举（`pending_approval` 等）直出界面；ID 不改名 |
| C-09 | **2026-12-26 授权自行决定、待用户复核；用户 2026-12-30 09:29 设计口径（口径账本 ws-77a5aeab07）** | **一致**：本刀只设计不改代码；DEC-141 按授权自行决定待复核；所有待取舍项集中 §8 OPEN 上抛，不擅自定默认 | 拍板前不实现；实现排期建议见 §7.3 |
| C-10 | **D1/D18 内部平台定位**：企业 agent 中枢服务公司内部业务线，不嵌入对外产品、不做商业产品、不做租户/对外多租户 | **一致**：不引入跨组织/跨租户/跨体结算/商业化；跨核协作为内部多星核部署服务；不改变 D1/D18 定位 | 无实质冲突；v7 措辞保持内部平台口径 |
| C-11 | **既有审批与治理规则**：写操作默认审批、不可逆双人、无自审批豁免、拒绝必填理由、审批不由模型/agent 代签；跨核双审批不降级 | **一致**：闸 3 明确 B 本地审批独立、A 审批不跨核、`guest-requester` 无审批资格；授权审批配置动作也要求申请人与审批人分离（已拍板，OPEN-01 → DEC-169） | 实现时确保 B 的审批人/TTL/急停/接管配置完全本地；不得因请求来自联邦主体而跳过 `PrepareStep`/`AuthorizeCommand` |
| C-12 | **数据边界与敏感度**：S0–S3 唯一分级、缺省 S3、部门隔离/裁剪（R-19 事件/态势已有）；D25/D26 北向兼容 | **一致**：TR-06 敏感度取最小；L2/L3 关系作用域最小披露；回执只给摘要/引用；不新建租户/数据驻留维度 | 注意 L2 的 `inputs_schema` 可能暴露字段名但不应含默认敏感值/样本；实现时由 skill 元数据白名单派生 |

**DEC-131 将来控制台展示命名建议**：

| 机器字段/事件 | 界面建议文案 | 避免用词 |
| --- | --- | --- |
| `direction=egress` 的 grant | 出站暴露 / 本核允许对端使用 | 对外授权、联邦白名单（泛化） |
| `direction=ingress` 的 grant | 入站使用 / 本核可使用对端 | 准入、进口策略 |
| `capability-card`（L3） | 星核级能力卡 / 能力卡版本 | 联邦证书、Token、Agent Card（与 A2A 混淆） |
| `manifest`（L2） | 能力细清单 / 能力说明 | 工具清单（混淆工具）、模型清单 |
| `capability_ref`/`manifest_digest` | 能力引用 / 能力清单摘要 | 哈希、指纹（非密钥指纹时） |
| `correlation_id` | 跨核关联编号 | 追踪 ID（与 trace_id 混淆） |
| `federated_subject=bridge-peer/<core>` | 跨核访客主体 / 对端星核 | 联邦用户、外部用户 |
| `state=pending_approval/active/suspended/revoked/expired` | 待审批 / 生效中 / 已暂停 / 已吊销 / 已过期 | 英文枚举直出 |
| `hop_index/max_hops/allow_subdelegation` | 第 N 跳 / 最多跳数 / 允许继续委派 | 路由深度、转发开关 |
| `GUEST-REQUESTER` 角色 | 跨核访客（仅可发起任务，不可审批/管理） | 客人、访客用户（脱离上下文） |
| `peer` 能力卡验签失败/过期 | 对端能力卡校验失败 / 能力卡已过期（需重新同步） | 认证失败（不指明对象） |

## 7. DEC 登记、architecture-v7 星云层增补建议与 roadmap 增量

### 7.1 DEC-141 登记摘要（已写入 SD §10）

> **DEC-141｜星云跨核协作协议设计定稿（R-23；用户 2026-12-30 09:29 认可「分层披露 + 对称三道闸 + 显式委派不做透明路由」口径，口径账本 `ws-77a5aeab07`；来源：`docs/design/constellation-federation.md`）**——设计定稿，待用户拍板 §8；本刀只设计不改代码、不部署、VM 零变更。要点：① 不推翻 R-19/R-20 星桥既有实现（`bridge.v1`、`/hub/v1/bridge/*`、桥身份令牌、目录交换、双审批委托、事件/态势过桥、隔离、邀请-审批建桥全部保留），新能力只增可选字段/新增端点/能力协商；② 能力披露三层：L1 粗目录（现有 `Catalog` 正式化）→ L2 细清单（`GET /hub/v1/bridge/capabilities/{skill_id}/manifest`，按需拉取、签名、digest、缓存有界）→ L3 星核级能力卡（按对端关系作用域、`card_version` 单调、`card_digest`/`previous_digest` 链、ed25519 桥密钥签名、过期/吊销可审计；与 A2A Agent Card 明确区分）；③ 对称三道闸：桥级（R-20 已有）→ 能力级双向白名单（每核每对端出站暴露 + 入站使用两表，逐 `(peer, domain, skill, version_constraint)`，两侧同时 active 才放行（AND），审批人分离 + 强确认 + 审计，暂停/吊销/过期立即生效，控制台可管理可吊销，UI 提案进积压不实现）→ 任务级不变量（联邦主体 `bridge-peer/<core_id>` 映射本地受限 principal `Subject=bridge:<peer_id>` + 建议角色 `guest-requester` + scope/部门/敏感度取最小，照走 B 本地编排/治理/审批/预算/急停/接管/审计，任何核关口不可被另一核绕过）；④ 显式委派不做透明路由：在 `DelegationRequest` 上只增可选字段形成 v2 信封（`schema`、`correlation_id`、`federated_subject`、`origin_task_ref`、`capability_ref`、`budget`、`hop`、`origin_signature`）；被叫核流程/回执回流/失败语义对齐 DEC-31（不自动重试写、不自动二次委派、`unknown` 人工判定；pre-acceptance / terminal failed / unknown 三类严格区分）；多跳 A→B→C 每跳显式治理，默认 `max_hops=1`/`allow_subdelegation=false`；⑤ 跨核审计：`act_chain` 扩展 `[origin_requester, "bridge-peer/<root>", ...transit..., "bridge:<direct_peer>", "agentos-core"]`，`audit.Record` 只增可选 `correlation_id`（omitempty，旧记录/哈希不变），每跳同 `correlation_id` 串双侧/多跳链可拼完整路径；⑥ 12 条可测试治理不变量 TR-01..TR-12；⑦ 既有决定对照：与 ws-c0f3d9610b/DEC-135 纯界面+协议+审批禁脚本、互为客户端模型、D52 不编排、D25/D26 北向兼容、A2A、DEC-31、DEC-131、D49/P-07 一致；**张力如实登记**：D2/D50「星云联邦生态仍概念保留」与本次跨核协作协议正式化（不建联邦生态，仅点对点/显式多跳协作）需用户拍板 v7 措辞（建议不改概念保留边界，仅将星云行注为「协作协议设计定稿，联邦生态仍概念保留」，是否新增 D53/VC-16 见 OPEN-08）；⑧ architecture-v7 星云层增补仅给建议措辞（§7.2，本刀不改 v7 正文）；⑨ roadmap 增 R-23（实现顺序建议：能力级授权管理先行，跨核委派协议随后；控制台 UI 提案进积压）；⑩ 待用户拍板 OPEN-01..08（授权粒度与审批门槛、联邦主体角色命名、预算归属、拒绝/失败语义与撤销后在途处理、多跳默认上限与子委派许可、能力卡/清单版本与过期吊销、UI 入口与批量操作、兼容模式与 v7 措辞）；未实现、未改代码、未部署、VM 零变更、无密钥/令牌/真实业务数据。

### 7.2 architecture-v7 星云层增补建议（本刀不改 v7 正文，待用户确认后落）

**总原则**：不新增「星云」之外的新顶层概念（不新造「联邦目录」「联邦网关」等词），不把「星云联邦生态」从概念保留改成启用；把本次定稿定位为**星云概念下的跨核协作协议**（星桥之上的关系作用域披露/授权/显式委派语义），并把它与 P-01..P-07 的边界逐条对齐。

#### 7.2.1 建议措辞（v7 条文）

- **§0.1 概念表「星云」行**（在现状后追加）：
  > **跨核协作协议设计定稿（R-23，DEC-141）**：在星桥点对点机制之上正式化「分层披露（L1 粗目录 / L2 细清单 / L3 星核级能力卡）+ 对称三道闸（桥级 / 能力级双向白名单 / 任务级受限主体）+ 显式委派不做透明路由」，支持显式多跳；**星云联邦生态（多星体全局目录、跨体结算、对外多租户、统一控制面）仍概念保留、不启用**（D2/D50 不变）。
- **§0.2 张力表 T-03**：维持「星云联邦生态不启用」结论，补充「跨核协作协议为星桥之上的只增语义层，不建全局目录/结算/多租户/统一控制面；每跳显式委派与本地审批，不做透明路由」。
- **§1.3 / D2 注记**：在「星云联邦生态仍概念保留」后加一句「星桥点对点机制与星云跨核协作协议（R-23 设计定稿）不构成启用联邦生态；多跳仅按显式策略开启且每跳独立治理」。
- **§4.5 星桥（横向触点）**：在现有端点/能力描述后追加「**跨核协作协议（R-23，DEC-141 设计定稿）**：L1 粗目录（既有 `Catalog`）+ L2 细清单（按需 manifest，签名/digest）+ L3 星核级能力卡（按对端关系作用域、版本链、ed25519 桥密钥签名、过期/吊销）；能力级双向白名单（出站暴露 ∧ 入站使用）与受限联邦主体；显式委派 v2 信封（`correlation_id`/`origin_task_ref`/`capability_ref`/`hop`），不做透明路由；跨核 `act_chain` 扩展 + `correlation_id` 串双侧审计；不改变星桥不承担编排（D52）」。
- **§5.4 星桥触点表行**：追加「跨核协作协议（R-23 设计定稿）：能力披露三层 + 对称三道闸 + 显式委派（含显式多跳）；联邦生态仍概念保留」。
- **§13 决定**：建议在 D52 后新增 **D53（星云跨核协作协议，2026-12-30 设计定稿，R-23）**：「星云概念下正式化跨核协作协议：分层披露（L1 粗目录/L2 细清单/L3 星核级能力卡）、对称三道闸（桥级/能力级双向白名单/任务级受限 principal `guest-requester`）、显式委派不做透明路由（v2 信封/多跳默认关闭）、跨核 `act_chain` 扩展与 `correlation_id` 审计串联；复用 `bridge.v1` 与 `/hub/v1/bridge/*`，不新增端口/协议栈，不碰 A2A 与 `touchpoint.v1`；**星云联邦生态（全局目录/结算/多租户/统一控制面）仍概念保留不启用**；`docs/design/constellation-federation.md` + SD DEC-141 + roadmap R-23」。
- **§0.3 变更登记**：建议新增 **VC-16**（对应 D53，记录 R-23 设计定稿，未实现）。
- **附录 E P-01**：在 2026-12-28 更新后追加 2026-12-30 更新：「星桥点对点机制已实现；星云跨核协作协议设计定稿（R-23/DEC-141）——能力披露/能力级授权/显式委派协议正式化，仍不做联邦目录、跨体结算、多租户、统一控制面；C1–C3 回归条件保持」。

#### 7.2.2 P-01 落地路径（本协议落点）

| 维度 | 本次落地内容（设计定稿，未实现） | 仍不做（D2/D50 保持） |
| --- | --- | --- |
| 发现/披露 | L1 粗目录（沿用）；L2 按需细清单；L3 关系作用域签名能力卡 | 全局持久权威目录/中心化元数据注册中心 |
| 授权 | 桥级（已有）+ 能力级双向白名单（逐域逐 skill、审批/吊销/过期）+ 任务级受限主体 | 跨体配额/结算/计费；租户级数据驻留 |
| 委派 | 显式委派 v2 信封；单跳默认；显式多跳默认关闭；无透明路由 | 跨体 child-run 编排服务；自动选核/自动路由/自动 fallback |
| 审计 | `act_chain` 扩展 + `correlation_id` 双侧/多跳拼接 | 跨核共享审计库/统一控制面 |
| 形态 | 点对点/显式多跳协作，关系作用域 | 多租户网络、对外生态/第三方 Agent 注册 |

#### 7.2.3 P-02..P-07 概念落地路径与建议措辞

| 编号 | v7 待拍板项 | 本协议下的落地路径/边界 | 建议补充措辞（不改现行决定） |
| --- | --- | --- | --- |
| P-02 | 星核概念与运行时边界（组件拆分、选型） | **不拆星核运行时**：B 的跨核请求仍是 B 本地任务，走 B 的 `core/` 编排/治理/审批/PEP/审计（D28–D30 五组程序与状态外置）；星桥只做传输/关系/披露/委派语义，不做跨核编排服务 | 在 §4.5/§13 D53 注记：「跨核委派仍由各核星核运行时本地编排与治理；不引入独立联邦编排器/联邦策略引擎/第二模型出口；P-02 结论不变」 |
| P-03 | 元数据注册中心机制 | **能力卡/清单不是元数据注册中心**：L1/L2/L3 由各核星桥按关系作用域实时生成、按需拉取、有界缓存、随授权变化重新签名；不建 PG 权威元数据表/审核 ACL/本地缓存中心，不替代 `core/registry` 与 `core/assets` | 在 §6/§10 或 §4.5 注记：「星桥能力卡、细清单是关系作用域的运行时只读披露视图，非持久权威目录，非事实源；P-03 结论不变」 |
| P-04 | 连接方向与协议姿态 | **复用星门 HTTPS + `bridge.v1` REST 语义层 + 桥身份令牌**：不新增 gRPC 联邦协议/端口/协议栈；不改南向 `touchpoint.v1`（星锚仍 gRPC 双向流、事件优先、PEP/回执/对账不变）；不采用 MCP 作为桥协议；MCP 仍按 D40/MS-13 | 在 §4.5 注记：「跨核协作协议仅使用既有 `/hub/v1/bridge/*` 与桥身份令牌，不新增联邦 RPC/端口、不改 touchpoint.v1/MCP 姿态；P-04 结论不变」 |
| P-05 | 数据边界、对外边界与治理口径 | **不引入租户/多租户/跨组织联邦/第三方 Agent 注册/跨体结算**；保持 S0–S3 唯一分级、缺省 S3、部门隔离与敏感度裁剪；跨核请求按外部 agent 待遇，写默认审批、不可逆双人、无自审批豁免、拒绝必填理由；联邦主体为受限本地角色，不因跨核降低治理 | 在 §7.2/§10.4 注记：「跨核委派按外部 agent 待遇映射本地受限主体，不降低审批/敏感度/部门隔离/急停接管要求；不引入租户与对外多租户；P-05 结论不变」 |
| P-06 | Skill 形态 | **能力披露描述的是既有 skill**：skill 仍在星锚侧、与 MCP 强绑定成包、按需远程加载、星核不留存；L2 细清单只暴露调用契约摘要（schema/绑定工具/副作用/审批要求/限额），不改变 skill 包形态；不采用 `required_tools` 跨体解析或 workflow DSL；B 执行时仍由 B 运行时加载本核/星锚 skill | 在 §5.1/§5.4 注记：「跨核能力披露不改变 skill 在星锚侧、与 MCP 强绑定的形态；不引入跨体 `required_tools` 解析或声明式 workflow；P-06 结论不变」 |
| P-07 | 改名排期 | **机器标识符全部保持现状**：`bridge.v1`、`/hub/v1/bridge/*`、`bridge_id`、`bridge.peers[]`、`delegate_allowed_skills`、`act_chain`、`correlation_id`、`touchpoint_id`、`/api/admin/*` 等不改名；文档/界面用「星核/星桥/星云跨核协作协议/能力授权/星核级能力卡/跨核委派」等概念名；改名不排入 MS-11/12/13 | 在 §13 D49 注记：「星云跨核协作协议新增字段与端点仍遵循 D49/P-07 不改既有标识符；新增机器字段用英文 snake_case（`capability_ref`/`correlation_id`/`federated_subject`/`hop`）；P-07 结论不变」 |

> 本刀不直接改 `architecture-v7.md`，避免未经用户确认调整星云/联邦生态口径；以上为建议措辞，待用户拍板后由后续文档刀落入 v7（同步 `docs/architecture-v7.md` HTML/相关表/附录 E P-01）。

### 7.3 roadmap 增量条目（已写入 roadmap §1.1/§1.4 R-23/§6）

**R-23**：星云跨核协作协议（分层披露 + 对称三道闸 + 显式委派不做透明路由；用户 2026-12-30 09:29 认可口径，口径账本 `ws-77a5aeab07`）——

- **阶段 1（先行）：能力级授权管理**——`bridge.federation` 配置（默认关闭）；`runtime:bridge_capability_grants` 持久化热加载（复用 R-20 runtime KV 模式）；grant 数据模型/状态机/审批流/强确认/审计（申请人与审批人分离）；控制面与北向镜像 API；L1 粗目录兼容、L2 细清单（按需拉取/签名/digest/缓存）、L3 星核级能力卡（关系作用域/版本链/过期/吊销/验签）；联邦主体映射（`bridge-peer/<core>` → 本地 `Subject=bridge:<peer>` + 建议角色 `guest-requester`）；`legacy/grants` 模式与从 `delegate_allowed_skills` 的界面化导入；控制台 UI 提案进积压（不随阶段 1 实现）。
- **阶段 2（随后）：跨核委派协议**——在既有 `DelegationRequest` 上只增可选字段形成 v2 信封（`schema`/`correlation_id`/`federated_subject`/`origin_task_ref`/`capability_ref`/`budget`/`hop`/`origin_signature`）；被叫核受理流程（闸 2/闸 3、幂等、本地任务、受限 principal）；回执/状态/对账增量；失败与拒绝语义对齐 DEC-31（三类结果严格区分、不自动重试写、不自动二次委派）；多跳显式委派（默认关闭，`max_hops=1`/`allow_subdelegation=false`）；`act_chain` 扩展 + `audit.Record` 可选 `correlation_id` + 审计按 `correlation_id` 过滤；新增错误码与端点（`CTR-H-37`/`CTR-N-21` 候选编号由实现时 SD 登记）；TR-01..TR-12 测试与双实例/多跳 E2E。
- **落点（建议）**：`core/config`（`bridge.federation`）、`core/bridge`（grant 存储/状态机/审批/审计、L2 manifest、L3 card 签名与验签、v2 信封校验、principal 映射、hop/相关 ID）、`core/audit`（可选 `correlation_id`）、`core/control`（控制面 grants API）、`northbound`（`/hub/v1/bridge-admin/*` 镜像、`/hub/v1/audit?correlation_id=` 过滤、桥端路由挂载）、`web/console`（UI 积压项，后续批）、`tests/bridge_federation_*_test.go`、`docs/design/constellation-federation.md`/`.html`、SD §10 DEC-141/契约表。
- **状态**：设计完成（2026-12-30，DEC-141，**待用户拍板 §8；未实现、未改代码、未部署**）；实现顺序建议能力级授权管理先行、跨核委派协议随后；控制台 UI 提案进积压。
- **验收建议**：`GOMAXPROCS=2 go run ./scripts/check` 全量 PASS（含 `-race -skip-demo`）；既有 `bridge_*` 测试全部回归通过；新增单测/E2E 覆盖 §5.2；双机实测沿用 R-19/R-20（邀请-审批建桥 → 导入 grants → 能力卡/清单 → v2 委派双审批 → 吊销/在途取消 → 多跳默认拒绝/开启通过 → 双链 `valid`）。

> 2026-12-30：OPEN-01..08 已按建议默认经用户确认（账本 `ws-958251c7ec`；21:00 用户授权按建议默认值通过，正式登记 DEC-169..DEC-176）。OPEN-02（`guest-requester` + `bridge-peer/<core>` + `act_chain` 扩展）、OPEN-03（预算 owner 默认 `target_core` 不跨体结算）、OPEN-04（三类拒绝语义、撤销/暂停立即拒新并取消在途、不自动重试/fallback）、OPEN-05（默认 `max_hops=1`/`allow_subdelegation=false`，显式开启 + 硬上限 3 + 环路拒绝）已随阶段 2 实现落地（DEC-143，见 §9）；OPEN-01 随阶段 1 落地（DEC-142）；OPEN-06 的 L2/L3 端点、OPEN-07 控制台 UI 与 OPEN-08 的 v7 措辞仍待后续。

## 8. 拍板项（OPEN-01..08：2026-12-30 用户授权按建议默认值通过 → DEC-169..DEC-176）

| 编号 | 取舍点 | 选项/影响 | 建议 |
| --- | --- | --- | --- |
| OPEN-01（已拍板 DEC-169） | 能力级授权默认粒度与审批门槛 | A. 逐 `(peer, domain, skill, version_constraint)` 精确授权，无通配；创建/变更需 ops/domain_owner 申请 + 非申请人 approver 批准（双人分离）+ 强确认；暂停/吊销即时（强确认+理由）。B. 单 ops + 强确认即可（更快但内控弱）。C. 允许域级/通配批量（方便但放大暴露面） | 建议 A：无默认通配，批量=一条申请显式多选逐条生成；创建/扩权双人分离，吊销即时；配置动作不走任务审批（沿用 R-20） |
| OPEN-02（已拍板 DEC-170） | 联邦主体角色与命名 | A. 联邦主体 `bridge-peer/<core_id>`；本地 `Subject=bridge:<peer_id>` 保留；本地受限角色 `guest-requester`（替代/兼容 `requester`）；`act_chain` 按 §4.6 扩展。B. 保留 `requester` 不变，仅加 `federated_subject` 字段。C. 用其他角色名（如 `federation-guest`） | 建议 A：`guest-requester` 语义清晰且最小权限；旧 `requester` 记录/别名保留兼容；界面称「跨核访客」；机器 Subject 不改名 |
| OPEN-03（已拍板 DEC-171） | 预算归属规则 | A. 默认 `target_core`：B 的本地任务预算/配额/限流生效，A 的 `budget.max_steps` 仅作提示上限；A 自身 `bridge.delegate` 步骤消耗 A 预算；不做跨体结算。B. 默认 `origin_core`：由 A 承担并下发配额（需跨核配额/计费，超出本设计边界） | 建议 A：不引入跨体结算；B 预算不足可在受理前/执行中按 B 规则拒绝或失败；A 预算独立计 |
| OPEN-04（已拍板 DEC-172） | 拒绝/失败语义与撤销后在途任务处理 | A. 三类严格区分（pre-acceptance 4xx 无副作用 / terminal failed 本地治理拒绝 / unknown 人工判定）；吊销/暂停/过期立即拒新请求，并取消绑定该 `(peer, skill)` 的未终态任务与待决审批，不回滚已发生副作用、不自动重试/不自动 fallback。B. 撤销只拒新请求，在途任务全部跑完（副作用面更大）。C. 撤销时也取消已审批未执行步骤并尝试回滚（引入跨核补偿，本设计不做） | 建议 A：与 R-19 隔离语义一致、可测试；拒绝返回固定 reason 枚举不泄漏 B 内部细节；审批拒绝必填理由 |
| OPEN-05（已拍板 DEC-173） | 多跳默认上限与子委派许可 | A. 默认 `max_hops=1`、`allow_subdelegation=false`；开启需 A 入站策略显式允许 + B 本地配置显式允许 + 每跳独立授权/审批；硬上限可配置（建议默认最大 3）；拒绝环路。B. 默认允许 2 跳。C. 不支持多跳（永远 1 跳） | 建议 A：默认关闭、按需显式开启；多跳只在「B 自己大脑决定 + 本地审批 + 每跳双方授权」下成立；不做透明路由/自动寻径 |
| OPEN-06（已拍板 DEC-174） | 能力卡/清单版本、过期与吊销策略 | A. 能力卡 `card_version` 每对端单调递增、`card_digest/previous_digest` 链、TTL 默认 24h 自动续签；过期后新委派 fail-closed、在途按本地治理；manifest 缓存 TTL 默认 5min；旧卡快照保留供审计重放；吊销/暂停立即生成新卡版本。B. 能力卡不过期（长期有效，仅吊销时变）。C. 卡 TTL 很短（如 1h，刷新频繁） | 建议 A：24h TTL + 心跳/访问续签，兼顾安全与负载；旧版本保留（至少覆盖审计重放窗口，参考 D39 口径按容量/保留策略拍板）；过期即拒绝新委派 |
| OPEN-07（已拍板 DEC-175） | 控制台 UI 入口与批量操作方式 | A. 「星桥」页 → 对端详情新增「能力授权」页签：左出站暴露 / 右入站使用双栏矩阵，按域分组逐 skill 展示状态/差异；申请/审批/暂停/吊销/强确认；批量=一条申请多选 skill 逐条生成；待审批进「待我处理」；仅 `federation.enabled=true` 可见。B. 独立全局「跨核授权」页。C. 不做 UI，仅控制面 API | 建议 A；作为积压项排后续批，不随阶段 1/2 强制实现；UI 只调 `/hub/v1/bridge-admin/*` 镜像；不展示密钥/原始载荷；沿用 §6 DEC-131 命名表 |
| OPEN-08（已拍板 DEC-176） | 兼容模式、L2/L3 默认开关与 v7 措辞确认 | A. `bridge.federation.enabled=false` 默认（完全现状）；逐对端 `legacy/grants`；`grants` 模式要求双方协商 `deleg.envelope.v2`，否则拒绝启用；从 `delegate_allowed_skills` 控制台导入；v7 建议：星云行注「协作协议设计定稿，联邦生态仍概念保留」，新增 D53/VC-16 + P-01 更新，不改变 D2/D50 边界与不做联邦生态。B. 默认开启新协议（影响既有对端兼容）。C. v7 仅加注不新增 D53/VC-16 | 建议 A：默认关闭、显式启用、旧对端 legacy 不被冒充为三道闸；若同意，后续文档刀按 §7.2 措辞更新 v7（含星云行/D53/VC-16/P-01），本刀不改 v7 正文 |

## 9. 本刀记录（变更/验证/并行核查）

- **变更文件（仅文档）**：`docs/design/constellation-federation.md`/`.html`（新增）；`docs/design/system-design.md`/`.html`（§10 新增 DEC-141 行）；`docs/design/roadmap.md`/`.html`（§1.1 进度补充、§1.4 R-23 行、§6 状态表行）。不改 `architecture-v7.md`（仅 §7.2 建议措辞）、不改 `scripts/docsgen/build.mjs`、不改任何产品代码/配置/部署；未改 `docs/onboarding/`。
- **并行核查**：开工前 main `3fa52f3` 干净、无 `.worktrees` 并行任务、无活跃 go/test 进程（仅常驻 agentd 与桌面 node）；近 3–4 小时仅上一刀设计文档（2026-12-30 08:41）改动；本刀在独立 worktree `.worktrees/constellation-federation`（分支 `docs/constellation-federation`，基于 `3fa52f3`）只改文档，未与主对话/其他任务冲突。
- **验证**：`GOMAXPROCS=2 go run ./scripts/check` → `[check] PASS`（`generate`/`gofmt`/`go vet`/`go test`（`agentos/tests` 128.254s）/`checkimports`/`commentlint` 502 文件与 `--include-build` 505 文件 0 违规/`complexity` 2723 函数 baseline=229/`eval` EVAL PASS（11/11）/`run-demo` DEMO PASS；全量日志 `var/constellation-federation-evidence/check.log`，sha256 `75E1C6E9AD28F0BFA4872D96E935B32A07B5E89483ABB6FAF4DAC5B9DE22D731`）；`docs/design/constellation-federation.md` 与新 HTML 均为 UTF-8 无 BOM/LF，表格列数校验 0 失配，HTML 自包含无外网资源；`docs/design/system-design.html`/`roadmap.html` 已同步重生成且 `docs/onboarding` 未变更；未改产品代码、未部署、VM 零变更、无密钥/令牌/业务数据。

### 9.1 阶段 1 实现记录（2026-12-30，DEC-142）

- 能力级授权管理已落地：`bridge.federation`（默认关闭）、`bridge_capability_grants` 桶（TBL-C-33）、`CapabilityGrant` 状态机/审批/暂停/吊销/过期与在途取消、控制面 CTR-H-37 与北向镜像 CTR-N-21、导入、AND 判定 `evaluateGrantsAND`/`EvaluateFederationGrants`、grants 模式 v1 委派 fail-closed、legacy 零变化；测试 `core/bridge/grants_test.go`、`core/config/bridge_federation_test.go`、`tests/bridge_grants_test.go`；证据 `var/federation-grants-evidence/{check.log,check-race.log}`；详见 SD §10 DEC-142。

### 9.2 阶段 2 实现记录（2026-12-30，DEC-143）

- **协议与验签**：`shared/federation/federation.go` 定义 `bridge.delegation.v2` 结构（`correlation_id` 派生/校验、`origin_task_ref`、`capability_ref`、`budget`、`hop`、`origin_signature`、`inbound_declaration`）；`core/bridge/federation_v2.go` 以桥身份 ed25519 对去掉签名字段的规范 JSON 摘要签名/验签（`key_id==origin_bridge_id==令牌 iss`），身份/`capability_ref`/`budget`/`hop`/`inbound_declaration` 校验与固定 reason 枚举。
- **被叫核（B）**：仅在 `federation.enabled=true` 且对端 `grants` 模式受理 v2；`SetPeerDeclaredGrants`（信封入站声明）+ 本侧出站暴露表 AND 判定；manifest pin 不一致 409 `ERR_BRIDGE_CAPABILITY_MISMATCH`；受限 principal 映射（`Subject=bridge:<peer_id>`、`Roles=["guest-requester"]`、`DeptID=local_dept/delegate_dept`、`Scope=delegate_scope`、`MaxSensitivity` 取最小、`ActChain` 扩展）；本地任务写入 `TaskState.Federation`；`deleg_in` 只增可选字段；状态查询对 v2 终态失败 reason 映射固定枚举，不泄漏内部审批/阈值细节。
- **发起核（A）**：仅对端 `grants` 模式构建 v2 信封（`bridge.delegate` 增可选参数 `domain/manifest_digest/card_digest/max_hops/allow_subdelegation/budget_owner/max_steps`）；先校验本地 `inbound_use` grant 活跃（本地 deny 无网络请求），信封携带 active/suspended 入站声明；`deleg_out` 持久化 `envelope_json` 重试复用；`result_json` 仅 v2 增 `correlation_id/hop_index/root_core_id/capability_ref/remote_principal`；对端 terminal 拒绝/失败收敛 failed，不自动重试/fallback（DEC-31）。
- **多跳**：默认 `max_hops=1`/`allow_subdelegation=false`，硬上限 `default_max_hops` 1–3；开启需父跳 `allow_subdelegation` + 本地 `federation.allow_subdelegation` + grant 允许；仅入站联邦任务的 `bridge.delegate` 发起下一跳（新 `delegation_id`、同 `correlation_id`、path 追加本核、末跳 `allow_subdelegation=false`）；路径含本地/目标核拒绝 `path_loop`；每跳独立授权/审批/预算/审计。
- **跨核审计**：`audit.Record` 只增可选 `correlation_id`/`origin_task_ref`（omitempty，旧记录序列化与哈希不变），治理/编排各审计点与 `ApprovalRecord` 传播；`act_chain` 扩展 `[requester,"bridge-peer/<root>",...transit...,"bridge:<direct_peer>","agentos-core"]`；`GET /hub/v1/audit?correlation_id=` 与 `/api/audit?correlation_id=` 按关联 ID 过滤（含任务关联）并返回 `tasks` 摘要，沿用可见性裁剪，`chain` 全量 valid；不建共享审计库。
- **测试**：`core/bridge/federation_v2_test.go`（签验/篡改/缺失/算法/key/格式、身份/capability_ref/budget/hop 校验与硬上限/子委派/路径/环路、inbound_declaration、reason 映射、act_chain、敏感度取最小、hop builder、legacy JSON/记录零增量）；`tests/bridge_federation_v2_test.go`（双核 v2 全流程与双链 `audit?correlation_id` 拼接 + control audit；B 审批拒绝 terminal failed 脱敏且不重试、B 出站 grant suspended pre-acceptance 403 无副作用且 A failed 收敛、A 本地入站 suspended 无网络拒绝、篡改信封 403 `signature_invalid`、默认多跳拒绝 `hop_limit_exceeded`、声明缺失/暂停 AND 拒绝；三核显式 hop2 成功且 `correlation_id` 贯穿 C `act_chain` 五段、硬上限 4 拒绝、环路 `path_loop` 本地拒绝且不到达 B）。
- **门禁与证据**：`GOMAXPROCS=2 go run ./scripts/check` 与 `go run ./scripts/check -race` 全量 PASS，日志 `var/federation-delegation-evidence/{check.log,check-race.log}`；`tools/complexitycheck/baseline.json` 移除已降至限值内的 `executeDelegate`/`handleDelegationCreate`；未部署、hub-b/VM 零变更、密钥零泄漏。
## 10. 附录：业务走查

> 2026-12-30 10:08 用户批准补遗（原话「可以」）：将主对话中向用户讲解的两个业务场景落进本文，仅作书面化整理，事实与流程不改动；不修改前文任何决定、字段、端点或待拍板项。以下人名/部门/资源均为示意（用户 a/b/c，部门 A/B/C，资源 Aa/Bb/Cc，星核记为 A 核/B 核/C 核），不涉及真实部署与真实云账号。

### 附录 A：基础拓扑走查

**拓扑**：三个部门 A、B、C 各有一个星核（A 核、B 核、C 核），各有一名用户（a、b、c）和一份本部门资源（Aa、Bb、Cc）。A↔B 之间建了星桥，B↔C 之间建了星桥，A↔C 之间没有桥。用户 a 属于部门 A，Bb 是 B 核侧的部门 B 资源，Cc 是 C 核侧的部门 C 资源。

```text
部门 A（A 核，用户 a，资源 Aa）──星桥──▶ 部门 B（B 核，用户 b，资源 Bb）
                                             │
                                           星桥
                                             ▼
                                      部门 C（C 核，用户 c，资源 Cc）

A 核与 C 核之间无桥、无对端配置、无能力授权。
```

#### A.1 场景 ①：a 访问 B 核资源 Bb 的五步全流程

| 步骤 | 发生什么 | 归属/责任 |
| --- | --- | --- |
| 第 1 步：能力开门（一次性双人审批） | B 核把「访问 Bb」对应的能力（skill）通过出站暴露授权开放给 A 核；A 核建立对应的入站使用策略；两侧各自走「申请人 + 非申请人审批人」双人审批与强确认，并把能力细清单/能力卡摘要绑定到授权。**这是一次性配置**，后续每次申请不再重复授权审批 | A、B 两核各自的控制台/控制面；审批人为各自部门的审批人 |
| 第 2 步：a 发起 + A 核本地关口 | 用户 a 在 A 核发起访问 Bb 的业务请求。A 核先在本核走意图/任务/治理：a 本人是否有权限发起、该请求是否值得做、成本归属是否确认；随后 A 核审批 `bridge.delegate` 显式委派步骤，签发本核审批凭证并进入桥内置触点 PEP | A 核本地关口（本地授权 + 业务审批/预算） |
| 第 3 步：显式委派信封 | A 核桥向 B 核发出跨核委派 v2 信封：联邦身份 `federated_subject=bridge-peer/<A 核>`、`origin_task_ref` 指向原始任务/步骤、`capability_ref` 指向已开门的能力（skill/版本/manifest_digest/card_digest）、`correlation_id`、`max_sensitivity`、`budget.owner=target_core`、`hop={hop_index:1, max_hops:1, allow_subdelegation:false}`；走既有星门 HTTPS `/hub/v1/bridge/delegations` | A 核桥 + A 审批凭证；不做透明路由 |
| 第 4 步：B 核跨核访客映射 + 每任务审批 | B 核先过桥级闸（桥令牌/未隔离/启用）与能力级双向白名单闸（A 入站策略 active 且 B 出站暴露 active，digest 一致）；把联邦主体映射为 B 核本地受限 principal（`bridge-peer/<A 核>` → `Subject=bridge:<peer_id>`、建议角色 `guest-requester`、scope 限定、部门限定、敏感度取最小），创建 B 核本地新任务；**每次任务**仍按 B 核本地治理关口走审批（例如对 Bb 的写操作由 B 核审批人批准），A 核审批凭证不代替 B 核审批 | B 核本地治理关口（技术/资源侧审批 + 每任务审批） |
| 第 5 步：执行回流 | B 核用本核触点/skill 访问 Bb（走本核编排、命令、PEP、回执、对账），结果以摘要/引用形式沿桥回流：B 核桥签名状态/回执 → A 核验签、绑定校验、对账 matched → 结果并入 A 核任务，a 得到结果；两侧审计链各自 valid，按 `correlation_id` 可拼完整路径 | B 核执行、A 核对账与呈现；结果只回流摘要/引用，原始业务载荷与凭据不过桥 |

**四道权限关（任何一道不通过都不放行，互不替代）**：

| 权限关 | 回答的问题 | 生效位置 | 与五步的对应 |
| --- | --- | --- | --- |
| ① 本地授权 | a 在 A 核是否允许发起该请求、是否具备相应角色/scope？B 核本地角色是否允许执行？ | A 核/ B 核各自本地身份与治理 | 第 2 步（A 核本地关口）与第 4 步（B 核受限 principal/本地治理） |
| ② 双向白名单 | A 核是否允许使用 B 核该能力（入站使用策略）且 B 核是否允许对 A 核暴露该能力（出站暴露）？ | 能力级 `CapabilityGrant` 两表 AND + 能力卡/清单摘要校验 | 第 1 步一次性开门；第 4 步受理前实时校验 |
| ③ B 核每任务审批 | 这一次具体操作（尤其是写/不可逆操作）B 核的审批人是否批准？ | B 核治理关口，每个本地任务独立审批 | 第 4 步 |
| ④ 敏感度与 scope | 这次请求/结果涉及的敏感度是否在上限内？A/B 侧 scope、部门边界是否允许？ | 任务级不变量：敏感度取两核所有上限的最小值；scope/部门限定 | 第 2 步请求声明 + 第 4 步 B 核受理校验 + 第 5 步回流裁剪 |

**费用归属（`budget.owner=target_core`，即 B 核）**：

- **B 核支付执行预算**：B 核本地任务实际执行 Bb 访问所消耗的推理预算、工具/资源配额与限流，都由 B 核本地预算承担；B 核预算不足时可在受理前/执行中按 B 核规则拒绝或失败，不因请求来自 A 核而豁免。
- **A 核只付委派步骤**：A 核本地任务中 `bridge.delegate` 这一步的推理、审批与桥传输开销计入 A 核预算；A 核在 `budget.max_steps` 中给的上限只是提示，不替 B 核承担执行费用。
- **云账单归 B 核，但审计可查成本分摊依据**：Bb 所在系统的云资源账单计在 B 核/部门 B 账上；由于跨核审计共享同一个 `correlation_id`，A 侧任务/审批记录与 B 侧执行/费用摘要可互相引用（A 审批时的成本确认、B 执行时的资源消耗/结果引用），形成内部成本分摊依据。本设计不做自动跨体结算/计费。

#### A.2 场景 ②：a 访问 C 核资源 Cc = 禁止

**结论：禁止。**

- **无桥**：A 核与 C 核之间没有星桥、没有对端配置、没有桥身份互信，A 核不能直接向 C 核发任何请求。
- **不会自动转发**：A↔B、B↔C 有桥不代表 A 能到 C。按本设计默认 `max_hops=1` 且 `allow_subdelegation=false`：A 核发往 B 核的委派只允许 B 核用本核能力完成，B 核不得把 A 核的请求自动转发给 C 核；不存在「按能力名选路」「A→B→C 透明路由」「失败自动 fallback 到 C」。
- **多跳不是默认能力**：即使将来双方显式开启多跳（A 策略允许 + B 本地配置允许 + 每跳独立授权/审批），也必须是 B 核自己的大脑决定发起一跳新的显式委派、走 B 核治理审批并由 B 核自己负责，不是替 A 核转发；默认关闭，本场景不成立。
- **正确做法：建直桥**。要访问 Cc，应为 A 核与 C 核建立直连星桥：走 R-20 邀请-审批流程（C 核生成一次性邀请码 → A 核控制台填对端 URL + 邀请码 → C 核审批人在待我处理中核对指纹后批准 → 两侧自动落配置并热连接），实测约 30 秒完成建桥；建桥后 hello 自动交换 L1 粗目录，再按 §3/§4 做能力开门与每次任务审批即可访问 Cc。A 核当前对 Cc 的请求直接拒绝、无副作用，不会经 B 核兜圈。

### 附录 B：IT 云资源申请全景

**角色设定**：IT 部门 = IT 核（部署云星锚，连接云厂商，可创建云实例）；业务 A 部门 = A 核（用户 a 在此发起申请）。本场景展示「一次装机建桥、一次能力开门、之后每次申请七步」的完整跨核协作。

#### B.1 阶段 0：装机建桥与目录交换

1. **装机（一次性装机行为，不属于建桥）**：IT 核与 A 核各自安装星核运行时；IT 核侧部署云星锚（外挂式，闭源/受控环境，连接云厂商 API 并暴露 MCP 工具）与云资源申请 skill；A 核侧部署本核星锚/触点（如需要）。
2. **邀请-审批建桥（纯界面 + 协议 + 审批，禁止脚本）**：IT 核或 A 核在一侧控制台生成一次性邀请码（`sbinv1.`）并带外交给对端；另一侧在控制台填写对端 URL、邀请码、允许部门与敏感度上限；被邀请核审批人在控制台核对对端证书/公钥指纹后批准；批准后两侧自动落配置、热连接，无需重新部署、无需两边手工改配置。
3. **目录交换**：建桥后 `hello` 双向交换 L1 粗目录（IT 核把已登记且允许暴露的 skill 摘要、版本、purpose、system、sensitivity 给 A 核；A 核同理），心跳同步 `catalog_version`；此时只是「看见有云资源申请能力」，尚不能调用。

#### B.2 阶段 1：能力开门（双向白名单，双人审批）

- **skill 由 IT 触点侧定义**：云资源申请 skill（绑定云星锚的 MCP 工具，如规格校验、询价、创建实例、查询状态；含 `SKILL.md`/`procedure.json` 与工具契约）由 IT 部门/云星锚侧拥有和定义，星核不留存 skill 正文；A 核只通过 L2 细清单看到调用契约摘要。
- **IT 核出站暴露**：IT 核控制台创建出站暴露授权（`direction=egress`，peer=A 核，domain/skill=云资源申请，版本约束，`local_dept`、`allowed_requester_depts`、`max_sensitivity`、可选绑定 manifest 摘要）；申请人发起，非申请人审批人批准 + 强确认。
- **A 核入站使用策略**：A 核控制台创建入站使用策略（`direction=ingress`，peer=IT 核，同一 skill/版本约束，`manifest_digest` 锁定审批时看到的细清单，敏感度上限，预算 `owner=target_core`，`allow_subdelegation=false`、`max_hops=1`）；同样双人审批 + 强确认。
- **按需披露与签名**：A 核大脑考虑使用该能力时按需拉取 L2 细清单（输入/输出 schema、绑定工具、副作用=写、需审批、限额、签名）与 L3 星核级能力卡（关系作用域、版本链、ed25519 桥签名、有效期）；A 核验签后缓存；两侧授权都 active 后，能力正式生效。之后每次申请不再重复开门审批，但每次任务仍走两级审批（见下）。

#### B.3 阶段 2：每次申请七步

| 步骤 | 动作 | 负责关口/落点 |
| --- | --- | --- |
| 第 1 步：a 发起 | 用户 a 在 A 核发起云资源申请：用途、实例规格/镜像/数量、使用时长、成本归属部门等 | A 核意图入口（a 的本地权限校验） |
| 第 2 步：A 核业务关口批「值不值 + 成本归我」 | A 核本地治理关口审批：业务必要性（值不值得开）、部门预算是否够、成本由 A 部门承担是否确认；审批通过后 A 核审批 `bridge.delegate` 显式委派步骤 | A 核业务审批人（业务部门对自己花的钱负责） |
| 第 3 步：委派经桥 | A 核桥发 v2 显式委派信封（`federated_subject=bridge-peer/<A 核>`、`origin_task_ref`、`capability_ref`、`correlation_id`、`max_sensitivity`、`budget.owner=target_core`、`hop=1`），走星门 HTTPS `/hub/v1/bridge/delegations`；不做透明路由 | A 核桥 + 桥令牌；信封不含云厂商凭据 |
| 第 4 步：IT 核技术关口批「允不允许」 | IT 核过桥级闸（桥令牌/未隔离）+ 能力级双向白名单闸（两侧 active + manifest/card digest 一致）+ 映射本地受限 principal（`bridge-peer/<A 核>` → `bridge:<peer>`、建议角色 `guest-requester`、部门/scope/敏感度取最小），建 IT 核本地任务；IT 核技术审批人/云资源管理员审批：规格是否合规、配额是否足够、安全/网络策略是否允许、是否允许创建实例 | IT 核技术审批人（资源与技术合规方对「允不允许」负责） |
| 第 5 步：云星锚执行 | IT 核把通过审批的命令下发到云星锚；云星锚 PEP 验命令/审批凭证/参数摘要/幂等后调用绑定的 MCP 工具，MCP 工具持本地云厂商凭据调用云 API 创建实例；云星锚签发回执 | 云星锚（凭据只在本侧）；云厂商 API |
| 第 6 步：回执回流 / 凭据不过界 | 云厂商结果 → 云星锚回执 → IT 核任务/对账 → IT 核桥签名回执 → 经桥回流 A 核 → A 核验签、绑定校验、对账 matched → 结果（实例 ID、规格、状态等摘要/引用）并入 A 核任务并呈现给 a。全程只回流结果摘要/引用与 `result_digest`，**云厂商凭据不进入 A 核、不进入桥信封、不进入审计/回执** | IT 核执行与回执；A 核对账；凭据不过界 |
| 第 7 步：双侧审计链 + `correlation_id` 串联 | A 核审计链记 a 发起、A 核审批、`bridge.delegate` 命令、receipt、reconcile；IT 核审计链记受理、IT 核审批、命令、云星锚回执、reconcile；两侧记录都带同一 `correlation_id`，`act_chain` 记 `[a, "bridge-peer/<A 核>", "bridge:<IT 核配置的 A 对端>", "agentos-core"]`；两条哈希链各自 valid；按 `correlation_id` 可还原「谁申请→A 批→桥→IT 批→云星锚执行→回执回流」全路径与成本分摊依据 | A 核审计链 + IT 核审计链，各自 valid、按 `correlation_id` 串联 |

#### B.4 文字全景图

```text
业务侧                     A 核（业务 A 部门）                                IT 核（IT 部门）                            云星锚 / 云厂商
──────                     ─────────────────────                              ─────────────────                            ──────────────────
用户 a
  │ 发起云资源申请
  ▼
[A 核：a 的本地权限校验]
  │
  ▼
[A 核业务关口审批：值不值？成本归我（A 部门预算）] ──通过──▶ A 核任务 step: bridge.delegate（A 核审批）
                                                                 │
                                                                 ▼
                                                      星桥（星门 HTTPS /hub/v1/bridge/delegations）
                                                      v2 显式委派信封：federated_subject + origin_task_ref
                                                      + capability_ref + correlation_id + max_sensitivity
                                                      + budget.owner=target_core + hop=1
                                                                 │
                                                                 ▼
                                                  IT 核桥：桥级闸（桥令牌/未隔离）
                                                  → 能力级双向白名单闸（A 入站策略 ∧ IT 出站暴露，digest 一致）
                                                  → 跨核访客映射本地受限 principal（guest-requester，scope/敏感度取最小）
                                                  → IT 核本地任务
                                                                 │
                                                                 ▼
                                                  IT 核技术关口审批：允不允许？（规格/配额/安全/合规）
                                                                 │ 通过
                                                                 ▼
                                                  命令 + 审批凭证 ──▶ 云星锚 PEP（验命令/凭证/幂等）──▶ MCP 工具 ──▶ 云厂商 API 创建实例
                                                  （云厂商凭据仅存在 IT 核/云星锚侧，不过界）                       │
                                                                                                                   ▼
用户 a ◀──结果摘要/实例 ID◀── A 核对账/回执 ◀── 星桥回执 ◀── IT 核任务终态 ◀── 云星锚签名回执 ◀── 云厂商创建结果
（A 核审计链：a 发起 / A 审批 / bridge.delegate 命令 / receipt / reconcile；
  IT 核审计链：受理 / 受限主体 / IT 审批 / 命令 / 云星锚回执 / reconcile；
  两侧各自哈希链 valid，共享 correlation_id，按 correlation_id 可拼完整路径与成本分摊依据）
```

#### B.5 两级审批分工的价值

| 关口 | 审批人 | 回答的问题 | 责任 |
| --- | --- | --- | --- |
| A 核业务关口 | A 部门业务负责人/审批人 | 「值不值 + 成本归我」：业务上是否必要？优先级如何？A 部门预算是否承担？ | 花的是 A 部门的钱，业务部门对需求与成本负责 |
| IT 核技术关口 | IT 部门技术审批人/云资源管理员 | 「允不允许」：规格合规？配额够不够？安全/网络/合规策略是否放行？实例该不该创建？ | 掌的是 IT 资源，IT 部门对技术合规与资源安全负责 |

- **不同责任人回答不同问题**：不是同一件事审两遍，也不是互相替代——业务部门不能替 IT 批准违规规格，IT 也不能替业务部门确认预算；A 核审批凭证不跨核、不代替 IT 核审批，IT 核审批也不豁免 A 核的业务审批。
- **每任务审批是「这一次」的审批**：能力开门只回答「这条路允许存在」；每一次创建实例仍由 IT 核按本次规格/配额/安全再次批准（写操作默认审批、不可逆双人按 IT 规则），撤销/暂停授权则立即阻断新申请。
- **凭据不过界**：云厂商 API 凭据只存在 IT 核/云星锚本地受控存储，桥信封、L2 细清单、L3 能力卡、审计与回执均不含凭据；A 核只拿能力引用与结果摘要/引用，凭据面不因跨核协作扩大。
- **责任可追溯**：两侧审计链用同一 `correlation_id` 串联，谁在哪个核、哪个任务/步骤、谁批的、执行结果与成本分摊依据都可对账还原；`unknown` 走人工判定、不自动重试写、不自动 fallback。

#### B.6 与现状的对比（工单 + Excel + 群聊 + 手动 console）

| 维度 | 现状：工单 + Excel + 群聊 + 手动 console | 本设计：星云跨核协作 |
| --- | --- | --- |
| 申请入口 | 填工单、登记 Excel、群里催办 | a 在 A 核直接发起意图，A 核任务化 |
| 审批与授权 | 群聊口头确认/工单审批；权限常是一次性 blanket 或每次重复沟通；责任与依据散落 | 一次性能力开门（双向白名单 + 双人审批 + 能力卡/细清单，可暂停/吊销/过期）+ 每次申请两级结构化审批（A 业务关口 + IT 技术关口），逐任务留痕 |
| 执行与凭据 | 人登云 console 手动点选；云凭据由人保管/共享，操作无统一审计 | 云星锚 MCP 工具执行，PEP 校验命令/审批凭证/幂等；凭据只在 IT 核/云星锚侧，不过界 |
| 审计与对账 | 工单、Excel、群聊、云 console 日志割裂，成本归属事后人工核对 | 双侧哈希链审计 + `correlation_id` 串联；回执验签/对账；成本分摊依据可查（预算归属 target_core=IT 核执行预算、A 核只付委派步骤、云账单归 IT 核） |
| 失败/超时处理 | 群里追问、重复提单、可能重复创建 | 三类结果严格区分（不予受理无副作用 / 本地治理拒绝 / `unknown` 人工判定）；不自动重试写、不自动二次委派、不自动 fallback；幂等保护 |
| 跨部门/多跳 | 靠人转发，审计链断点 | 默认 `max_hops=1` 不自动转发；要访问无直桥部门就按 R-20 建直桥（实测约 30 秒）；显式开启多跳时每跳独立审批、独立审计 |

**一句话总结**：这个场景把「分层披露（L1/L2/L3）+ 对称三道闸（桥级 / 双向白名单 / 任务级不变量）+ 显式委派不做透明路由」用一次云主机申请讲清楚——业务部门保留业务审批权与预算权，IT 部门保留资源与技术审批权，云凭据留在资源方，两边审计按 `correlation_id` 拼成一条可对账的链。
