# 企业级AI中枢架构设计 — 星云联邦

> 文档版本 v5.1（架构基线版）。在 v5.0 基础上补齐表达式 DSL、即兴规划、模型网关交互、审批运维、星锚高可用与跨星体费用归属。

---

## 读者指南

| 读者 | 推荐阅读顺序 |
|------|-------------|
| 架构师 | 一、二、三、六、七、十一、十二 |
| 后端/平台开发 | 二、四、五、六（API）、七、八 |
| 集成/星锚开发 | 3.1、4.3–4.5、6.3、7.3–7.5 |
| 运维/SRE | 一、8.1–8.2、六（缓存/降级）、十二 |
| 安全/合规 | 七、8.3、6.2（ACL/生命周期） |

---

## 一、星云全景

```
                                   ┌───────────────────────────────────────┐
                                   │        控制面 · 元数据注册中心          │
                                   │  星体 / 星锚 / 工具 / Skill 权威元数据   │
                                   │  能力索引 · 策略配置 · 信任配置         │
                                   │  按所有权分区 · 副本 + 变更事件         │
                                   └──────────────────┬────────────────────┘
                                                      │ 发布 / 订阅
              ┌───────────────────────────────────────┼───────────────────────────────────────┐
              │                                       │                                       │
     ┌────────▼──────────┐                 ┌──────────▼────────┐                 ┌────────────▼───────┐
     │      星体 α        │      星桥        │      星体 β        │      星桥        │      星体 γ        │
     │                   │◀═══════════════▶│                   │◀═══════════════▶│                   │
     │  星门 / 编排器     │  gRPC + mTLS     │  星门 / 编排器     │  gRPC + mTLS     │  星门 / 编排器     │
     │  星核池 / 策略     │  委托令牌        │  星核池 / 策略     │  委托令牌        │  星核池 / 策略     │
     │  执行器 / 星锚     │  幂等 · 取消     │  执行器 / 星锚     │  幂等 · 取消     │  执行器 / 星锚     │
     │  ERP / CRM        │                  │  OA / 邮件        │                  │  BI / HR          │
     └─────────▲─────────┘                  └─────────▲─────────┘                  └─────────▲─────────┘
               │                                      │                                      │
               └──────────────────────────────────────┴──────────────────────────────────────┘
                     外部客户端 (Web / Mobile / API / Bot / 第三方Agent / 用户自有Agent)
```

**架构不变式：**

- 星门、编排器、星核池、策略引擎、执行器、星锚同属一个星体；注册中心是**控制面**，不参与数据面请求转发，星体在本地缓存元数据。
- **星体边界按信任域 / 数据驻留 / 租户 / 故障域划分**，不按业务系统类型划分。ERP、CRM 等系统按数据依赖挂到相应星体的星锚下。
- 数据面路径固定为：`客户端 → 星门 → 编排器 → {星核 | 策略引擎 | 执行器} → 星锚 → 业务系统`；跨星体由星桥承载，星桥不承担编排职责。
- 单个星体即可完整运行（见第十二节演进路线），联邦是后续扩展而非前置条件。

---

## 二、核心概念体系

### 2.0 触点 (TouchPoint) — 文档层泛化概念

> **触点是星体所有连接的泛化统称。星锚、星桥、星门是触点的三种具体类型。**

```
                     触 点  (TouchPoint) — 文档层泛化统称
                            │
            ┌───────────────┼───────────────┐
            │               │               │
            ▼               ▼               ▼
      ┌──────────┐  ┌──────────┐  ┌──────────┐
      │  星 锚    │  │  星 桥   │  │  星 门   │
      │StarAnchor│  │StarBridge│  │StarGate │
      │          │  │          │  │          │
      │ 向内连接  │  │ 横向连接  │  │ 向外连接  │
      │ 业务系统  │  │ 星体联邦  │  │ 客户端    │
      └──────────┘  └──────────┘  └──────────┘
```

**触点的三层抽象：**

| 抽象层级 | 概念 | 说明 |
|---------|------|------|
| **泛化层** | 触点 (TouchPoint) | 文档与沟通层的统称，用于统一描述"星体与外部世界的连接" |
| **具体层** | 星锚 / 星桥 / 星门 | 三种独立组件类型，各有独立契约、安全模型与扩缩容方式 |
| **实例层** | 具体的星锚/星桥/星门实例 | 运行中的连接实例 |

> **约束：** 触点只是概念归类，**不能把三者当作可互换组件**。星锚是 MCP 能力提供者，星桥是联邦传输与信任通道，星门是对外 API 网关，接口层直接使用工程术语。

### 2.1 星体 (StarBody)

> **星体是星云中可独立部署、独立故障、独立治理的运行单元：星门 + 编排器 + 星核池 + 执行器 + 一组星锚 + 本地元数据缓存。**

```
┌──────────────────────────────────────────────────────┐
│                  星  体  (StarBody)                     │
│                                                       │
│  ┌────────────────────────────────────────────────┐  │
│  │            编排器 (Orchestrator)                 │  │
│  │   Run / Step 状态机 · 持久化执行 · 审批 · 预算      │  │
│  └───────┬──────────────┬──────────────┬──────────┘  │
│          │              │              │              │
│  ┌───────▼──────┐ ┌─────▼──────┐ ┌─────▼──────┐     │
│  │ AI 星核 (池)  │ │ 策略引擎    │ │ 执行器      │     │
│  │ 只提案不执行   │ │ Policy     │ │ Runner     │     │
│  └──────────────┘ └────────────┘ └─────┬──────┘     │
│                                        │              │
│   ┌──────────┐   ┌──────────┐   ┌──────▼─────┐      │
│   │ 星锚: ERP │   │ 星锚: CRM│   │ 状态存储    │      │
│   │ +MCP工具  │   │ +MCP工具 │   │ Run/Event  │      │
│   │ +Skill   │   │ +Skill   │   │ 审批/幂等   │      │
│   └──────────┘   └──────────┘   └────────────┘      │
│                                                       │
│  星体的三种触点(连接):                                   │
│  ① 星 锚  — 向内连接业务系统 (触点类型之一)                │
│  ② 星 桥  — 横向连接其他星体 (触点类型之一)                │
│  ③ 星 门  — 向外连接外部客户端 (触点类型之一)               │
└───────────────────────────────────────────────────────┘
```

**星体边界划分依据（优先级从高到低）：**

1. 租户与数据驻留 / 合规边界；
2. 网络与信任域边界；
3. 故障域与运维责任边界；
4. 业务系统类型（仅在以上都不区分时作为次级依据）。

**为什么每个星体可以有自己的星核池：** 数据不出域、降低跨域推理延迟、故障隔离与独立治理。若这些理由不成立，应使用单星体部署，避免重复的算力成本（见第十二节）。

### 2.2 星云 (StarCloud)

> **星云是由多个星体通过星桥联邦连接构成的分布式AI中枢。**

- 每个星体可独立运行，拥有独立的星核池、编排器与星锚集
- 星体通过星桥互联，形成联邦协作网络；星桥只负责传输、信任与配额，不负责编排
- 星云对外呈现统一的 AI 能力面，但内部是分布式的
- 星体可动态加入或离开星云；元数据通过控制面发布，数据面在星体本地缓存

### 2.3 三元触点体系

```
                    业 务 系 统
                         │
                         │  ① 星 锚
                         │  (向内触点 · 工具与能力)
                         ▼
                    ┌───────────┐
                    │           │
          ③ 星 门   │   星  体   │  ② 星 桥
   (向外触点 · 客户端)│           │ (横向触点 · 星体联邦)
           │          │           │          │
           │          └───────────┘          │
           │                                 │
           ▼                                 ▼
    外部客户端                        其他星体
    (含第三方Agent)                (星体β / 星体γ / ...)
```

| 触点类型 | 方向 | 角色 | 说明 |
|---------|------|------|------|
| **星锚 (StarAnchor)** | 向内 | 星体 ← 业务系统 | 连接企业应用，提供 MCP 工具和 Skill |
| **星桥 (StarBridge)** | 横向 | 星体 ↔ 星体 | 联邦桥接协议，星体间能力互操作 |
| **星门 (StarGate)** | 向外 | 星体 → 外部客户端 | 对外门户，接收客户端和第三方 Agent 请求 |

### 2.4 运行资源模型

> **无状态星核之外，必须显式建模有状态的执行过程。**

```
Conversation（可选 · 多轮会话）
  └─ Goal（目标 · 客户端提交 · tenant / principal / client / budget / state / id）
       └─ Run（一次执行 · 由某星体编排器持有 · pin 元数据版本 · idempotency_key）
            ├─ Step（llm_propose | tool_call | approval | child_run | generate）
            │    └─ ToolCall（MCP server + tool + args_ref + result_ref + attempts）
            └─ Event（追加式事件流：状态迁移、策略决定、审批、token 用量）
```

| 对象 | 关键字段 | 状态 | 说明 |
|------|---------|------|------|
| **Conversation** | conversation_id, tenant | active / closed | 仅多轮交互需要；单次目标可省略 |
| **Goal** | goal_id, tenant, principal, client, budget, state | submitted → running → waiting_approval → completed / failed / canceled / expired | 客户端提交的目标；状态由入口编排器维护 |
| **Run** | run_id, goal_id, starbody_id, pinned_versions, idempotency_key, state | pending → running → waiting_approval → succeeded / failed / canceled | 一次执行尝试；跨体时每体可产生 child run |
| **Step** | step_id, run_id, type, attempt, input_ref, output_ref | pending → running → succeeded / failed / canceled | 最小可重试单元；审批是一个 Step |
| **ToolCall** | step_id, server_id, tool_id, args_ref, result_ref | pending → running → succeeded / failed | 一次具体 MCP 调用 |
| **Event** | seq, run_id, type, payload, timestamp | — | 追加写、有序；驱动 SSE 流与审计重放 |

**运行期不变式：**

1. 星核实例不持有任何 Run/Step 状态；所有状态在状态存储中持久化。
2. 每个写操作都携带幂等键；执行器与星锚共同保证重试不产生重复副作用。
3. Run 启动时固定 Skill / 工具 / 模型 / 策略版本；元数据热更新只影响新 Run。
4. 取消沿 `Goal → Run → Step → ToolCall / child_run` 传播，跨体通过星桥传递取消信号。
5. 所有状态迁移写入 Event 流；SSE 断线可按 `Last-Event-ID` 续传。

### 2.5 执行组件与职责

| 组件 | 职责 | 不得做什么 |
|------|------|-----------|
| **星门 (StarGate)** | 认证鉴权（OIDC/OAuth2）、租户识别、限流、协议适配、SSE 流、能力目录暴露、Agent 注册 | 不执行编排、不直接调用业务系统 |
| **编排器 (Orchestrator)** | 持有 Run 状态机，驱动 Step，编译星核提案为受控动作，调用策略引擎，调度执行器，处理审批/重试/补偿，执行预算 | 不做 LLM 推理；不绕过策略引擎 |
| **星核 (StarCore)** | 理解目标、匹配 Skill、生成结构化计划与动作提案、生成用户响应 | 不直接调用工具、不持有凭证、不持有会话状态、不做授权决定 |
| **模型网关 (Model Gateway)** | 独立内部服务；模型路由、降级、租户模型白名单、上下文预算、输出结构校验、Prompt 版本管理（交互见 4.1） | 不做业务编排 |
| **策略引擎 (Policy Engine)** | 工具级授权、风险分级、审批规则、数据约束，输出可审计的决策 | 不执行工具 |
| **执行器 (Runner)** | 参数 schema 校验、获取短期委托凭证、调用星锚 MCP、超时/重试/取消/幂等、记录结果 | 不接受 LLM 对策略的修改；不做推理 |
| **星锚 (StarAnchor)** | 托管 MCP Server，提供工具与 Skill 元数据，连接业务系统 | 不直接对外暴露给客户端；不持有长期用户凭证 |
| **星桥 (StarBridge)** | 跨星体 gRPC 传输、mTLS 对端认证、委托令牌交换、配额、幂等与取消透传、注册发现 | 不做跨星体编排、不信任未验证的对端 |
| **状态存储** | Run/Step/审批/幂等表/事件日志/本地元数据缓存 | — |
| **注册中心 (Registry)** | 权威元数据管理、能力索引、发布/版本/审核/ACL 元数据 | 不承载数据面请求转发 |

---

## 三、三元触点详解

### 3.1 星锚 (StarAnchor) — 向内触点

> **星体与业务系统的连接面，是工具能力和 Skill 的来源。**

每个星锚可托管一个或多个 MCP Server，并提供 Skill 元数据。**MCP 传输约定：**

- 星体内部：MCP over Streamable HTTP / SSE（同机进程可使用 stdio，但 stdio 不用于跨网络调用）；
- 星锚不直接向外部客户端暴露；所有外部调用必须经星门与策略校验；
- 星锚发布元数据时必须通过 schema 校验，Skill 需审核与签名。

```json
{
  "staranchor_id": "sa:erp:sap-prod",
  "starbody_id": "sb:alpha",
  "name": "ERP系统 (SAP)",
  "type": "erp",
  "touchpoint_type": "staranchor",
  "mcp_endpoint": "https://erp-mcp.internal:8443/mcp",
  "mcp_transport": "streamable-http",
  "mcp_servers": [
    {
      "server_id": "mcp:erp:order",
      "tools": [
        { "tool_id": "erp.order.query",   "name": "查询订单", "version": "1.0.0", "risk_level": "read" },
        { "tool_id": "erp.order.create",  "name": "创建订单", "version": "1.0.0", "risk_level": "write" },
        { "tool_id": "erp.order.cancel",  "name": "取消订单", "version": "1.0.0", "risk_level": "destructive" }
      ]
    },
    {
      "server_id": "mcp:erp:inventory",
      "tools": [
        { "tool_id": "erp.inventory.check",   "name": "查询库存", "version": "1.0.0", "risk_level": "read" },
        { "tool_id": "erp.inventory.reserve", "name": "锁定库存", "version": "1.0.0", "risk_level": "write" }
      ]
    }
  ],
  "skills_provided": [
    "skill:erp:order_assistant@1.0.0",
    "skill:erp:inventory_monitor@1.0.0"
  ]
}
```

**星锚的双重产出：**

```
星锚
 ├── MCP Server  →  原子工具能力（"有什么"）
 └── Skill 元数据  →  工具使用编排模板（"怎么用"）
```

**星锚高可用与健康检查：**

- 星锚按多实例部署（业务会话/连接池外置），执行器经服务发现 + 负载均衡选择实例，单实例故障不影响整体可用；
- 健康检查：`/healthz`（存活）与 `/readyz`（就绪，依赖业务系统可达时才算就绪）；星锚控制器定期 probe，不健康实例移出可用列表；
- 执行器侧熔断：连续失败 N 次打开熔断，M 秒后半开探测；仅对幂等调用自动重试；
- 故障隔离：星锚故障只影响依赖它的 Step；Skill 声明了备选工具则切换，否则该 Step 失败，由 Run 策略决定是否终止；
- 优雅下线：停止接收新调用，等待在途调用完成或 deadline 后退出。

### 3.2 星桥 (StarBridge) — 横向触点

> **星体间的联邦桥接协议，实现跨星体能力互操作。**

#### 星桥联邦模型

```
    ┌──────────┐         ┌──────────┐         ┌──────────┐
    │  星体 α   │◁═══════│  星体 β   │════════▷│  星体 γ   │
    │          │  星桥   │          │  星桥    │          │
    │ 星核+锚  │         │ 星核+锚  │         │ 星核+锚  │
    │ 星锚:ERP  │         │ 星锚:OA  │         │ 星锚:BI  │
    │ 星锚:CRM  │         │ 星锚:邮件  │         │ 星锚:HR  │
    └──────────┘         └──────────┘         └──────────┘
```

#### 星桥核心能力

| 能力 | 说明 |
|------|------|
| **星体发现** | 通过控制面注册与星桥握手发现其他星体及其能力清单 |
| **能力联邦** | 跨星体查询可用 Skill 和 MCP 工具的统一目录（读本地缓存） |
| **跨星体调用** | 星体α的编排器经星桥调度星体β的星锚工具，远端以 child run 受控执行 |
| **委托身份** | 对端验证 + 每跳令牌交换（RFC 8693），权限逐跳收敛 |
| **配额与流控** | 星体间调用配额、并发限制、背压 |
| **幂等与取消** | 透传 idempotency key 与取消信号，定义部分失败语义 |

> **编排归属：** 星桥**不做跨星体编排**。整体 Goal 的 Run 状态机由入口星体的编排器唯一持有；远端星体把收到的调用作为 child run 执行，不得反向驱动入口编排。跨体嵌套深度设上限并检测循环。

#### 星桥联邦协议（gRPC + mTLS）

```
service StarBridge {
  rpc Hello(HelloRequest) returns (HelloResponse);               // 协议版本协商、能力互认
  rpc Invoke(InvokeRequest) returns (stream InvokeEvent);        // 调用：进度/结果/错误事件流
  rpc Cancel(CancelRequest) returns (CancelResponse);            // 取消传播
  rpc GetCatalog(CatalogRequest) returns (stream CatalogEvent);  // 能力目录订阅（读缓存）
  rpc ExchangeToken(TokenExchangeRequest) returns (TokenResponse); // 逐跳委托令牌交换
}
```

**协议要求：**

- 对端身份：工作负载身份（SPIFFE/mTLS）；未通过 mTLS 校验的对端拒绝一切调用；
- 每次调用携带：goal_id、run_id、parent_run_id、tenant、委托令牌、deadline、idempotency_key、traceparent；
- 长任务：`Invoke` 返回事件流；超出 deadline 时返回可重试错误，或由入口编排器以 child run 形式恢复；
- 错误模型：`{ code, message, retryable, correlation_id }`，取消通过错误码区分；
- 版本协商：`Hello` 拒绝不兼容的协议版本；
- 数据驻留：跨体调用前由策略引擎校验租户/数据驻留策略。

### 3.3 星门 (StarGate) — 向外触点

> **星体的对外门户，所有外部客户端和第三方 Agent 通过星门接入。**

#### 星门职责

- **认证鉴权** — OIDC / OAuth2 客户端凭证；用户身份与 Agent 身份分离
- **租户隔离** — 多租户数据与配额隔离；租户上下文注入所有后续调用
- **速率限制** — 客户端级 / Agent 级 / 租户级限流与背压
- **协议适配** — REST / SSE / MCP (Streamable HTTP) 适配为内部标准调用
- **审计入口** — 全链路追踪起点，注入 correlation_id
- **能力目录暴露** — 只暴露当前租户/Agent 可见且获授权的 Skill 与工具

#### 星门接入协议

```
① 目标提交
   POST /stargate/v1/goals                    (Idempotency-Key 必填)
   Body: { goal, context, conversation_id?, budget?, metadata }
② 状态查询
   GET  /stargate/v1/goals/{id}
   GET  /stargate/v1/goals/{id}/status
③ 流式响应 (可续传)
   GET  /stargate/v1/goals/{id}/stream        (SSE，支持 Last-Event-ID)
④ 取消
   POST /stargate/v1/goals/{id}/cancel
⑤ 人工审批
   POST /stargate/v1/goals/{id}/approvals/{step_id}
   Body: { decision: "approve" | "reject", comment, args_hash }
⑥ 能力目录
   GET  /stargate/v1/capabilities
   GET  /stargate/v1/skills/search?q=
⑦ Agent 注册
   POST /stargate/v1/agents/register
   GET  /stargate/v1/agents/{id}
⑧ MCP Client 接入
   POST /stargate/v1/mcp                      (Streamable HTTP；不向远程客户端提供 STDIO)
⑨ 批量人工审批
   POST /stargate/v1/goals/{id}/approvals/batch
```

**统一错误模型：**

```json
{
  "code": "POLICY_DENIED",
  "message": "当前 Agent 无权调用 erp.order.create",
  "retryable": false,
  "correlation_id": "req-...",
  "details": { "tool_id": "erp.order.create", "policy": "tool-create-deny" }
}
```

| 错误类别 | 示例 | 重试语义 |
|---------|------|---------|
| 认证/授权 | UNAUTHENTICATED, POLICY_DENIED | 不可重试 |
| 请求错误 | INVALID_ARGUMENT, VALIDATION_FAILED | 不可重试 |
| 限流/配额 | RATE_LIMITED, BUDGET_EXCEEDED | 按 Retry-After 重试 |
| 暂时故障 | UPSTREAM_UNAVAILABLE, TIMEOUT | 仅幂等调用可重试 |
| 状态冲突 | CONFLICT, IDEMPOTENCY_MISMATCH | 不自动重试 |
| 取消 | CANCELED | 不可重试 |

---

## 四、星体内部模型

### 4.1 AI 星核 — 纯推理 · 无状态 · 只提案不执行

> **星核是星体的推理大脑，只负责理解、匹配、提案与生成，不直接执行工具、不持有状态。**

```
┌────────────────────────────────────────────┐
│              AI 星核 (StarCore)              │
│         纯推理 · 无状态 · 提案不执行            │
│────────────────────────────────────────────│
│   输入（由编排器组装）:                          │
│   • 目标 / 上下文摘要                            │
│   • Skill 描述 + 检索后的相关工具 schema 子集     │
│   • 约束（租户、预算、权限、数据策略）              │
│   输出（严格 JSON Schema 校验）:                  │
│   • PlanProposal / ActionProposal / Answer       │
│                                             │
│  ┌─────────┐  ┌─────────┐  ┌─────────┐     │
│  │理解引擎  │  │推理引擎  │  │生成引擎  │     │
│  │意图解析  │  │Skill匹配│  │答案渲染  │     │
│  │实体抽取  │  │参数推断 │  │结构化输出│     │
│  └─────────┘  └─────────┘  └─────────┘     │
│                                             │
│  ★ 无工具 · 无凭证 · 无状态 · 可池化 · 水平扩展  │
└────────────────────────────────────────────┘
```

**约束：**

- 星核不直接调用星锚，不访问外部网络，不持有用户/服务凭证；
- 工具清单按需检索、渐进式披露，避免全量塞入上下文；
- 输出必须是受 schema 约束的结构化提案；自然语言只用于最终响应；
- 星核产生的条件与参数由编排器重新校验，不信任模型输出。

**编排器与模型网关的交互：**

模型网关是星体内**独立部署**的内部服务（每星体可独立部署或共享集群），编排器通过内部 gRPC/HTTP 调用；星核 Pod 不直连公网模型端点，上游模型密钥由模型网关持有。

```
编排器 ──GenerateRequest──▶ 模型网关 ──▶ 模型供应商 / 自建推理集群
   ▲                              │
   └────GenerateResponse / 流─────┘
```

- 请求：`{ run_id, step_id, model_policy, messages, temperature, max_tokens, output_schema, deadline, traceparent }`；`model_policy` 声明能力要求与租户白名单，不绑定具体供应商；
- 响应：`{ structured_output | completion, usage{model, input_tokens, output_tokens}, finish_reason }`；
- **输出校验**：优先使用受约束解码/结构化输出；校验失败时把校验错误反馈给模型重试 1 次（可调整 temperature），二次失败则 Step 进入 `failed`（`MODEL_OUTPUT_INVALID`），不得静默降级为自由文本；
- **流式**：模型网关支持增量流；编排器把增量流临时转发到星门 SSE 供展示，但 **Event Log 只持久化状态迁移、Step 最终结果与校验摘要**，不逐 token 落盘；审计记录模型、Prompt 版本、usage 与输出哈希；
- 路由、回退、预算与配额在模型网关执行；编排器只声明能力与预算上限。

**池化部署：**

- "星核池" = K8s Deployment 管理的多个无状态 Pod；编排器经 Service 负载均衡（轮询/随机）调用，**无需实例亲和性**，任意实例可处理任意请求；在途推理失败可安全重试（提案生成无副作用）；
- 模型加载/预热与缩容冷却期纳入就绪探针与 SLO；HPA 依据 QPS、并发队列深度与 GPU 利用率（自定义指标）扩缩容。

### 4.2 编排器与执行器

**编排器 (Orchestrator)：**

- 持有 Run 状态机（可由 Temporal 等持久化执行引擎承载，或自研状态机）；
- 启动 Run 时固定 Skill/工具/模型/策略版本，记录幂等键，读取本地能力目录；
- 根据 Step 类型驱动执行：`llm_propose` 调星核；`tool_call` 调策略与执行器；`approval` 挂起等待人工；`child_run` 经星桥发起；
- 执行预算与超时；处理重试策略、取消传播、saga 补偿；所有状态迁移写入 Event 流；
- 写路径：**星核提案 → 编排器编译 → 策略引擎校验 → 执行器执行**，模型无法跳过策略。

**执行器 (Runner)：**

- 策略校验的第二道执行点（纵深防御）；
- 从凭证代理获取短期、限定 audience 的委托令牌；
- 校验参数满足工具 input_schema；调用星锚 MCP；带幂等键、deadline、traceparent；
- 星锚出网按 allowlist；结果写入状态存储，不直接回传模型；
- 对非幂等写操作不做自动重试。

### 4.3 星锚 — MCP 工具提供者 + Skill 提供者

```
┌──────────────────────────────────────────────┐
│              星  锚 (StarAnchor)               │
│                                               │
│  产出 一: MCP Server (原子工具能力)             │
│  mcp:erp:order     → 订单CRUD工具集             │
│  mcp:erp:inventory  → 库存管理工具集             │
│  ...                                            │
│                                               │
│  产出 二: Skill 元数据 (工具使用模板)            │
│  skill:erp:order_assistant   → 订单助手          │
│  skill:crm:lead_qualifier    → 线索评分          │
│                                               │
│  Skill 定义"在什么场景下如何组合调用MCP工具"      │
└──────────────────────────────────────────────┘
```

### 4.4 Skill 元数据结构（星锚提供）

```json
{
  "skill_id": "skill:erp:order_assistant",
  "version": "1.0.0",
  "name": "订单助手",
  "owner_staranchor": "sa:erp:sap-prod",
  "owner_starbody": "sb:alpha",
  "description": "帮助用户查询、创建、跟踪订单",
  "category": "erp/order",
  "tags": ["订单", "查询", "创建", "ERP"],
  "triggers": [
    { "intent_pattern": "查询订单", "keywords": ["订单", "查单", "order"] },
    { "intent_pattern": "创建订单", "keywords": ["下单", "新建订单"] }
  ],
  "required_tools": [
    { "tool_id": "erp.order.query",      "selection": "any", "min_version": "1.0.0" },
    { "tool_id": "erp.order.create",     "selection": "any", "min_version": "1.0.0" },
    { "tool_id": "erp.inventory.check",  "selection": "any", "min_version": "1.0.0" }
  ],
  "workflow": {
    "type": "adaptive",
    "dsl_version": "1",
    "input_schema": { "type": "object", "properties": { "intent": { "type": "string" } } },
    "output_schema": { "type": "object" },
    "steps": [
      {
        "id": "step_1",
        "type": "llm_propose",
        "description": "星核判断用户意图：查询 or 创建",
        "output_schema": {
          "type": "object",
          "properties": { "intent": { "enum": ["query", "create"] } },
          "required": ["intent"]
        }
      },
      {
        "id": "step_2_query",
        "type": "tool_call",
        "when": "${steps.step_1.output.intent} == 'query'",
        "tool": "erp.order.query",
        "args": { "customer_id": "${goal.entities.customer_id}" }
      },
      {
        "id": "step_2_create",
        "type": "tool_call",
        "when": "${steps.step_1.output.intent} == 'create'",
        "tool": "erp.inventory.check",
        "args": { "customer_id": "${goal.entities.customer_id}" }
      },
      {
        "id": "step_3_decide",
        "type": "llm_propose",
        "description": "判断库存是否充足",
        "output_schema": {
          "type": "object",
          "properties": { "inventory_sufficient": { "type": "boolean" } },
          "required": ["inventory_sufficient"]
        }
      },
      {
        "id": "step_4_create",
        "type": "tool_call",
        "when": "${steps.step_3_decide.output.inventory_sufficient} == true",
        "tool": "erp.order.create",
        "args": { "customer_id": "${goal.entities.customer_id}", "items": "${steps.step_2_create.output.items}" }
      }
    ]
  },
  "risk": { "level": "write", "requires_approval": ["erp.order.create"] },
  "visibility": { "starcloud": true, "tenants": ["*"], "agents": ["agent:*"] },
  "signature": "ed25519:<publisher-key-id>:<signature>",
  "status": "active"
}
```

**Skill 语义约定：**

- `tool_call` 由编排器确定性执行；`llm_propose` 由星核在输出 schema 约束下决策；二者分离。
- `when` / `args` 使用下文的表达式 DSL；求值器仅支持声明式取值、比较与布尔运算，**不支持任意代码执行**；自然语言只能出现在 `description` 中。
- `required_tools` 是能力需求而非端点硬编码；运行时通过本地目录解析，跨星体时经星桥调用；Run 启动时固定工具与 Skill 版本。
- Skill 发布需 schema 校验、人工审核（或按租户策略自动审核）与签名；第三方星锚的 Skill 等同于可执行外部输入，必须使用信任分级与执行白名单。
- 是否允许星核绕过 Skill 即兴组合工具，由下文的即兴组合策略决定；如允许，仍受工具白名单、预算、风险分级与审批约束。

**表达式 DSL 规范（v1）：**

- `workflow.dsl_version` 声明 DSL 版本；未声明或不受支持的版本在发布校验时拒绝。
- 语义：`when` 为布尔表达式；`args` 为 JSON 模板，模板字符串若恰为单个 `${path}` 占位符则按原类型取值，**禁止字符串拼接/嵌入模板**；`when` 缺省视为 `true`。
- 语法（EBNF）：

```
expr        := or_expr
or_expr     := and_expr ( '||' and_expr )*
and_expr    := unary ( '&&' unary )*
unary       := '!' unary | primary
primary     := '(' expr ')' | path compare_op literal | path
compare_op  := '==' | '!=' | '<' | '<=' | '>' | '>='
path        := '${' scope ( '.' identifier | '[' digits ']' )* '}'
literal     := single_quoted_string | number | 'true' | 'false' | 'null'
```

- 数据源白名单（仅以下作用域可读）：

| 作用域 | 内容 | 说明 |
|--------|------|------|
| `goal.*` | `goal.text`、`goal.entities.*`、`goal.metadata.*` | 目标输入；`goal.text` 视为不可信数据 |
| `context.*` | 编排器准备的只读上下文摘要 | 不暴露原始会话全量、系统提示与密钥 |
| `steps.<id>.output.*` | 已完成 Step 的结构化输出 | 发布校验拒绝未来/未知 Step 与环引用 |
| `run.*` | `run.id`、`run.tenant_id` 等只读运行元数据 | 不可读取策略内部状态或环境信息 |

- **不可用数据源**：环境变量、平台密钥、文件系统、网络、请求头、其他 Run/租户数据。
- 类型与比较：`==`/`!=` 要求同类型（允许与 `null` 比较），`<`/`<=`/`>`/`>=` 仅限数字；禁止隐式类型转换；字符串字面量使用单引号并支持 `\'`、`\\` 转义。
- **禁止操作**：函数/方法调用、正则、算术、字符串函数/拼接、通配符与过滤器、赋值、任意代码执行；值只作为数据使用，不被二次求值。
- 限制：单表达式 ≤ 1024 字符、嵌套深度 ≤ 16、路径段 ≤ 16；求值必须确定性、无副作用、无 I/O。
- **求值失败默认 fail-closed**：路径缺失、类型错误、超限等一律令 Step 进入 `failed`（错误码 `EXPR_EVAL_ERROR`），不把条件当作 `false` 跳过；发布期做语法、引用与可静态判定的类型校验。
- 示例：`when: "${steps.step_1.output.intent} == 'query'"`；`args.items: "${steps.step_2_create.output.items}"`。

**即兴组合策略（Ad-hoc Planning）：**

- **默认拒绝**：租户策略 `allow_adhoc_planning` 默认 `false`，显式开启后生效（可按租户/Agent 分别配置）。
- **触发条件**：编排器完成 Skill 匹配后无可用 Skill，且策略允许时才进入即兴规划；已匹配 Skill 时不得绕过（除非策略显式允许 `allow_skill_override`）。
- **输出格式**：星核输出与 Skill 同构的 `PlanProposal`（`steps[]`，每步含 `id/type/tool/args/when`），编排器复用同一套编译、策略校验、审批与执行器路径，不引入第二套执行逻辑。
- **工具范围**：默认仅限本星体能力目录中、对当前租户/Agent 可见且已授权的工具；跨星体工具需 `allow_adhoc_cross_body=true` 且位于星桥白名单内。
- **限额**：单次计划候选工具数 ≤ 20（上下文注入集合）、`PlanProposal.steps` ≤ 12、单 Run 总 Step 数受预算/策略上限约束；工具检索采用 top-K 与渐进式披露。
- **可审计**：Run/Event 记录 `planning_mode: "adhoc"`；每步的授权、审批与风险分级与 Skill 路径完全一致。

### 4.5 MCP 工具元数据结构（星锚提供）

```json
{
  "server_id": "mcp:erp:order",
  "starbody_id": "sb:alpha",
  "staranchor_id": "sa:erp:sap-prod",
  "name": "订单管理 MCP Server",
  "tools": [
    {
      "tool_id": "erp.order.query",
      "qualified_id": "sb:alpha/sa:erp:sap-prod/mcp:erp:order/erp.order.query",
      "version": "1.0.0",
      "name": "查询订单",
      "description": "根据订单号或客户查询订单详情",
      "risk_level": "read",
      "idempotent": true,
      "input_schema": {
        "type": "object",
        "properties": {
          "order_id":    { "type": "string", "description": "订单号" },
          "customer_id": { "type": "string", "description": "客户ID" },
          "status":      { "type": "string", "enum": ["pending", "processing", "shipped", "completed"] }
        }
      },
      "visibility": { "starcloud": true, "tenants": ["*"] }
    },
    {
      "tool_id": "erp.order.create",
      "qualified_id": "sb:alpha/sa:erp:sap-prod/mcp:erp:order/erp.order.create",
      "version": "1.0.0",
      "name": "创建订单",
      "description": "在ERP系统中创建新订单",
      "risk_level": "write",
      "idempotent": false,
      "input_schema": {
        "type": "object",
        "properties": {
          "customer_id": { "type": "string" },
          "items":       { "type": "array" },
          "amount":      { "type": "number" }
        },
        "required": ["customer_id", "items", "amount"]
      },
      "visibility": { "starcloud": true, "tenants": ["*"] }
    }
  ]
}
```

**命名与所有权约定：**

- `tool_id` 在 `server_id` 内唯一；全局引用使用 `qualified_id` 或 registry 颁发的稳定 UUID；
- 工具/Skill 的 ID 不含版本；版本使用独立 semver 字段，版本一经发布不可变；
- 工具所有权归星锚；运行中 Run 固定版本，新版本只对新 Run 生效，支持灰度、弃用与回滚。

### 4.6 状态存储与一致性

| 存储 | 内容 | 一致性要求 |
|------|------|-----------|
| **Run Store** | Goals / Runs / Steps / Approvals / Idempotency 表 | 强一致、事务写入、HA 复制 |
| **Event Log** | 追加式事件、SSE 重放、审计来源 | 有序追加、至少一次投递 + 幂等消费 |
| **本地元数据缓存** | 星体可见的工具/Skill/版本/ACL | 最终一致；TTL + 变更通知；降级时只读 |
| **凭证与策略配置** | 策略包、信任根、短期凭证 | 策略决策按短 TTL 缓存，未知时 fail-closed |

- 事件发布使用 transactional outbox，避免状态提交与事件丢失不一致；
- 消息队列/事件总线在审计、异步长任务、元数据变更分发确有规模需求时引入，不作为架构前置条件。

---

## 五、完整请求链路

### 5.1 单一星体内请求

示例目标：`帮我查一下客户 X 的订单状态`（Skill `skill:erp:order_assistant@1.0.0`，工具 `erp.order.query`）。

```
  用户目标 (通过星门进入)
     │
     ▼
┌──────────┐
│  星 门    │  认证 → 租户识别 → 协议适配 → 注入 correlation_id
└────┬─────┘
     │ POST /stargate/v1/goals (Idempotency-Key)
     ▼
┌─────────────────────────────────────────────────────┐
│              编排器 Orchestrator                       │
│  ① 创建 Goal / Run，写入状态存储，固定版本与预算         │
│  ② 读取本地能力目录 → 匹配 skill:erp:order_assistant     │
│  ③ 经模型网关调用星核 → PlanProposal                    │
│      step_1: llm_propose(intent=query)                 │
│      step_2: tool_call(erp.order.query, customer_id=X) │
│  ④ 编译 Step；每个动作先过策略引擎                       │
└────┬──────────────────────────────────────┬─────────┘
     │ llm_propose（经模型网关）                │ tool_call
     ▼                                        ▼
┌──────────────┐                      ┌──────────────┐
│ AI 星核(无状态)│                      │ 策略引擎      │
│ 意图=query    │                      │ 授权·风险·范围 │
└──────────────┘                      └──────┬───────┘
                                             │ allow
                                             ▼
                                    ┌──────────────────┐
                                    │ 执行器 Runner     │
                                    │ schema校验·幂等   │
                                    │ 短期凭证·超时取消  │
                                    └────────┬─────────┘
                                             ▼
                                    ┌──────────────────┐
                                    │ 星锚 MCP Server   │ erp.order.query
                                    │ (ERP 星锚)        │ → ERP → 订单数据
                                    └────────┬─────────┘
                                             │ 结果写入 Run Store / Event Log
                                             ▼
                                    ┌──────────────────┐
                                    │ 星核生成最终响应   │（经模型网关）
                                    └────────┬─────────┘
                                             ▼
                                    星门 SSE 回传客户端
```

每步状态迁移、策略决定与模型 usage 均写入 Event 流，SSE 与审计可重放。

### 5.2 跨星体联邦请求

```
用户: "查客户X的订单，分析销售趋势，生成报告发给总监"
  │
  ▼
星门(α) 认证/租户识别 → 编排器(α) 创建 Goal/Run(α)
  │
  ▼
星核(α) 生成跨星体计划提案；编排器(α) 唯一持有整体状态机:
  ├─ Phase 1: α.local  erp.order.query        (本星体星锚)
  ├─ Phase 2: γ.child  bi.query_sales_data    (星桥 → 星体γ child run)
  ├─ Phase 3: β.child  oa.create_doc          (星桥 → 星体β child run)
  └─ Phase 4: β.child  email.send             (星桥 → 星体β child run)
  │
  ├── 星桥(α→γ) 携带委托令牌、deadline、幂等键、traceparent
  │      └─ 星体γ策略校验 → 执行器 → 星锚(BI) → 结果回传
  │
  ├── 星桥(α→β) 发起 child run（文档生成 + 发送）
  │      └─ 星体β执行，多步写操作按策略等待审批或 saga 补偿
  │
  ▼
编排器(α) 聚合结果 → 星核(α) 生成最终响应 → 星门(α) SSE 返回
```

- **唯一编排者**：整体计划由入口编排器持有，星桥仅搬运调用；远端星体的编排器只负责本地 child run。
- **权限收敛**：星体α用用户身份 + 自身工作负载身份换取面向星体γ的委托令牌；星体γ再向星锚换取更小权限的令牌。
- **失败语义**：远端调用超时/失败由入口编排器按重试策略处理；不可重试则标记 child run 失败并执行补偿或上报人工。
- **防循环**：跨体调用携带调用链与深度，超过上限或检测到环直接拒绝。

### 5.3 写操作与人工审批

```
编排器识别 tool_call(risk_level = write|destructive)
  → 策略引擎命中 requires_approval
  → 创建 approval Step，状态置 waiting_approval，Event 流推送
  → 通知/回调审批人（按租户配置）
  → POST /stargate/v1/goals/{id}/approvals/{step_id}
       { decision, args_hash }
  → 校验 args_hash 与当前 Step 参数一致；否则要求重新审批
  → 通过则执行；拒绝则 Run 进入 canceled / failed，并执行补偿
  → 审批超时默认过期，不执行
```

- 审批记录绑定：tenant、approver、tool_id、参数哈希、策略版本、时间；
- 执行器在执行前再次比对参数哈希，防止“批 A 执行 B”。

**审批通知与运维：**

- **审批人决定**：租户策略按风险级别 / 工具 / 金额等属性解析审批人（角色、群组或具体人员，可配置多级）；审批人需通过 OIDC 认证并具备对应角色；**职责分离**：发起者不可审批自己的请求（策略显式豁免须审计）；
- **通知通道**：Webhook（租户配置 URL，签名校验、失败退避重试）+ 邮件/IM（可选）；通知只包含脱敏摘要与不透明审批链接，不携带完整参数或敏感数据；
- **SLA**：默认超时 30 分钟（租户可配置），临近超时可提醒；超时后 approval Step 进入 `expired`，Run 按策略终止或走备选路径，写操作不执行；
- **批量审批 API**：`POST /stargate/v1/goals/{id}/approvals/batch`，Body `{ "items": [{ "step_id", "decision", "args_hash" }] }`；逐项校验与审计，允许部分成功并返回每项结果，不提供全有或全无语义；
- **跨星体审批**：child run 中的写操作由**执行星体（数据所有者）的策略**决定审批人与审批流，审批在其编排器内完成；入口星体仅透传状态与通知，不得代替远端审批；委托令牌需携带审批完成凭证（绑定 `step_id` + `args_hash`）。

### 5.4 失败、重试与补偿

- 只有 `idempotent=true` 或携带幂等键的调用才自动重试；非幂等写操作不自动重试；
- 重试使用指数退避与抖动，受 deadline 与预算约束；超限进入失败态；
- 多写操作流程定义 saga 补偿步骤；无法补偿的失败进入人工处理队列并记录审计；
- 编排器崩溃后可从 Run Store 恢复；状态机以 Step 粒度持久化；
- 跨体取消通过 `Cancel` RPC 传播到 child run 与执行器。

---

## 六、元数据注册中心

### 6.1 定位与所有权

> **注册中心是控制面：管理权威元数据与能力索引，不转发数据面请求。**

- **所有权归生产者**：星锚拥有自身工具/Skill 元数据；星体拥有自身运行信息与星桥端点；客户端/Agent 注册信息归注册中心管理域；
- **全局目录是派生读模型**：由权威元数据通过变更日志构建，允许最终一致；
- **星体读路径**：优先读本地缓存；缓存未知或校验失败时 fail-closed。

### 6.2 分层与一致性

```
┌─────────────────────────────────────────────────────┐
│              元 数 据 注 册 中 心 (控制面)               │
│                                                       │
│  ┌──────────────── 权威元数据存储 ────────────────┐   │
│  │ 星体注册 · 星桥端点 · 星锚 · 工具 · Skill         │   │
│  │ 按所有权分区 · 强一致 · 版本不可变 · 审核状态       │   │
│  └──────────────────────┬────────────────────────┘   │
│                         │ outbox / CDC               │
│  ┌──────────────────────▼────────────────────────┐   │
│  │ 能力索引 (派生读模型)                            │   │
│  │ 全文 + 语义检索 · 可重建 · 最终一致               │   │
│  └─────────────────────────────────────────────────┘   │
└─────────────────────────────────────────────────────┘
        │ 变更事件（TTL + 失效通知）
        ▼
  星体本地元数据缓存（只读副本）
```

| 层 | 一致性 | 说明 |
|----|--------|------|
| 权威元数据 | 强一致 | 按 owner 分片，版本比较-交换写入；不存在多写冲突 |
| 能力索引 | 最终一致 | 由变更日志重建；索引延迟不阻塞发布，但检索可能短暂滞后 |
| 星体缓存 | 最终一致 | 短 TTL + 失效事件；注册中心不可用时继续用缓存，未知能力拒绝 |
| 策略/信任配置 | 短缓存 + fail-closed | 授权决定不能依赖过期缓存 |

**发布流程：**

```
星锚发布元数据 → schema 校验 → （Skill）审核/签名 → 写入权威存储
  → 版本落库（不可变） → outbox 事件 → 索引更新 → 星体缓存失效/下发
```

**版本生命周期：** `draft → active → deprecated → retired`；Run 启动时固定版本；热更新只对新 Run 生效；支持回滚到历史 active 版本。

**可见性 ACL：** 不只依赖 `visible_in_starcloud`，需支持按租户、Agent、信任等级、星体维度授权。

### 6.3 API 概览

```
# ── 星云管理（控制面）──
GET    /api/v1/starcloud/topology          # 星云拓扑
GET    /api/v1/starcloud/starbodies        # 星体列表

# ── 星体管理（唯一注册入口）──
POST   /api/v1/starbodies                  # 注册星体（含星桥端点；工作负载身份认证）
GET    /api/v1/starbodies/{id}
GET    /api/v1/starbodies/{id}/capabilities

# ── 星锚与能力管理 ──
POST   /api/v1/staranchors                 # 注册/更新星锚
GET    /api/v1/staranchors/{id}
POST   /api/v1/staranchors/{id}/publish    # 发布工具/Skill 版本（校验/审核/签名）
GET    /api/v1/staranchors/{id}/tools
GET    /api/v1/staranchors/{id}/skills

# ── 能力发现 (跨星体，读派生索引) ──
GET    /api/v1/capabilities/search?q=
GET    /api/v1/capabilities/tools?q=
POST   /api/v1/capabilities/match          # 意图匹配能力

# ── 星门接入（数据面）──
POST   /stargate/v1/goals
GET    /stargate/v1/goals/{id}
GET    /stargate/v1/goals/{id}/stream
POST   /stargate/v1/goals/{id}/cancel
POST   /stargate/v1/goals/{id}/approvals/{step_id}
POST   /stargate/v1/goals/{id}/approvals/batch
POST   /stargate/v1/agents/register

# ── 星桥联邦（gRPC，不提供 REST 注册入口）──
rpc StarBridge.Invoke
rpc StarBridge.Cancel
rpc StarBridge.GetCatalog
rpc StarBridge.ExchangeToken
```

> **注：** 移除了与 `/api/v1/starbodies` 重复的 `/starbridge/v1/starbodies/register`；星体加入联邦先经控制面注册，再由双方建立 mTLS 信任并握手。

---

## 七、安全与信任模型

### 7.1 身份体系

| 身份类型 | 机制 | 用途 |
|---------|------|------|
| **用户 (User)** | OIDC id_token | 人类主体 |
| **客户端 / Agent** | OAuth2 client credentials / OIDC | 调用方身份；含 owner、trust_tier 属性 |
| **工作负载 (Workload)** | SPIFFE / mTLS | 星门、编排器、执行器、星锚、星桥之间的服务身份 |
| **联邦对端** | mTLS + 信任根 + Hello 协商 | 星体间互信 |
| **凭证代理** | Vault / KMS 短期凭证 | 星锚访问业务系统，不落盘、不进入元数据 |

### 7.2 委托与授权

```
用户 / Agent ──(OIDC/OAuth2)──▶ 星门
  → 星门签发/换取面向本星体的委托令牌
  → 编排器每次执行工具前：
       策略引擎（OPA/Cedar）按 tenant + principal + agent + tool + risk + args 判定
  → 执行器向凭证代理换取短期令牌（audience=目标星锚/工具，TTL ≤ 5min）
  → 跨体：星桥 ExchangeToken (RFC 8693 Token Exchange) 换取面向对端星体的新令牌
       每跳降权、缩短有效期，禁止跨体透传原始用户令牌
```

**授权原则：**

- 默认拒绝；工具级授权必须同时校验租户、用户、Agent、工具与参数；
- 授权决策点：星门（粗粒度）、编排器（步骤级）、执行器（强制执行点）三重校验；
- 每次决策记录策略版本、输入摘要与结果，进入审计；
- 客户端/Agent 只能获得其被授权的 Skill/工具目录。

### 7.3 工具风险分级与人工审批

| 风险级别 | 示例 | 默认策略 |
|---------|------|---------|
| **read** | 查询订单、查库存 | 允许（仍受租户/Agent/数据范围约束） |
| **write** | 创建订单、锁定库存 | 需明确授权；按租户/工具配置是否人工审批 |
| **destructive** | 取消订单、删除数据 | 默认必须人工审批 + 二次确认参数哈希 |

### 7.4 提示注入与工具输出处理

- 星核系统指令、用户指令、工具输出分层处理；**工具输出、外部文档、第三方 Agent 输入一律视为数据，不作为指令执行**；
- 工具返回内容在进入星核上下文前做来源标记与净化；模型不能修改策略、审批与工具清单；
- 策略校验在模型之外完成，模型只输出提案；
- 星锚出网 allowlist；凭据不暴露给星核；
- 第三方发布的 Skill workflow 必须签名、审核，并仅在白名单内执行；禁止在 workflow 中使用任意代码表达式。

### 7.5 第三方 Agent 与星锚信任

- **信任分级**：自有 / 合作伙伴 / 公开；注册需审核，接入配额、并发与预算限制；
- **隔离**：第三方 Agent 调用运行在受限策略与独立配额下；可撤销凭证；
- **注册信息**：owner、issuer、trust_tier、允许的租户与工具范围、审计责任；
- **第三方星锚**：独立凭证命名空间、网络隔离、元数据隔离；其 Skill 仅在被显式授权后可见。

### 7.6 审计、密钥与数据合规

- **审计**：追加写、防篡改（哈希链或签名）；字段含 tenant、principal、actor、run/step/tool、模型与版本、策略决定、审批、token 用量、时间；可按合规策略留存；
- **密钥**：集中托管，短期凭证，轮换；元数据与日志中不出现明文密钥；
- **数据**：分类分级、脱敏、日志脱敏；跨星体数据流需满足驻留与合规策略；保留期可配置。

---

## 八、可靠性、可观测性与成本

### 8.1 失败模式与降级

| 依赖故障 | 行为 |
|---------|------|
| 注册中心/索引不可用 | 使用本地缓存目录；暂停发布；未知能力 fail-closed |
| 星桥网络分区 | 熔断快速失败；本地能力继续服务；未决跨体写操作不自动迁移 |
| 星锚/工具不可用 | 多实例健康检查剔除不健康实例；执行器熔断（连续失败 N 次 → 快速失败，M 秒后半开探测）；仅幂等调用重试；按 Skill 声明切换备选工具；仅影响相关 Step，无备选工具则该 Step 失败 |
| 模型不可用 | 模型网关回退同能力模型；超预算/超时 fail-fast |
| 审批超时 | approval Step 过期，Run 取消，不执行写操作 |
| 状态存储故障 | 拒绝新 Run，保护已有 Run 不丢状态 |
| 重复消息/重试 | 幂等键 + 去重表；写操作至多一次效果 |
| 多步部分失败 | saga 补偿；不可补偿进入人工处理队列 |

### 8.2 可观测性

- **追踪**：OpenTelemetry；`traceparent` 沿星门→编排器→星核/执行器→星锚 / 星桥→child run 透传；
- **指标**：Goal/Run 延迟与成功率、工具错误率、策略拒绝率、审批等待时长、模型 token 用量、跨体调用延迟；
- **日志**：结构化 + correlation_id / goal_id / run_id / tenant；
- **审计**：独立于运行日志的不可篡改存储；
- **质量评估**：意图匹配/Skill 匹配准确率、计划成功率、工具调用失败归因。

### 8.3 成本与配额

- 按 tenant / agent / goal / run 计量 token 与工具调用次数；
- 预算在编排器与模型网关双重执行；超预算返回 `BUDGET_EXCEEDED` 并停止执行；
- 配额与限流产生背压；成本数据支持账单/分摊。

**跨星体费用归属：**

- 默认由**调用方（入口星体所属租户/Agent）**承担该 Goal 全部费用，包括远端星体执行 child run 产生的工具调用与模型消耗；
- 每个 `llm_propose`/`generate` Step 与 `ToolCall` 的 Event 记录计量：`tokens{model,input,output}`、`tool_calls`、`billable_units`、`pricing_version`、`executing_body`、`tenant`、`agent`、`goal_id`、`run_id`；
- 星体间内部结算由星云运营方基于上述计量数据配置，不强制内置于数据面；若租户策略另行约定费用归属，需在 Goal 上显式声明并审计；
- 计费归属上下文（`billing_tenant`）随委托令牌/调用传递，远端不得修改；计量失败不阻塞主流程，但必须落补偿计量事件。

### 8.4 模型层治理

- 模型网关作为独立内部服务负责路由、降级、上下文预算、结构化输出校验（交互契约见 4.1）；
- 租户级模型白名单与数据驻留约束；
- Prompt 版本化、回归评测；Skill/意图匹配模型的效果评测与灰度；
- 工具清单检索与渐进式披露，控制上下文规模。

---

## 九、无物理目录结构管理

> **组织关系通过元数据注册表表达；物理存储依然存在（数据库、索引、对象存储），只是不向使用方暴露目录树。**

| 维度 | 传统目录管理 | 本架构（元数据驱动） |
|------|-------------|-------------------|
| 组织方式 | 物理目录树 | 逻辑分类 + 标签 + 所有权元数据 |
| 发现机制 | 文件系统扫描 | 注册表 API + 本地缓存查询 |
| 版本管理 | 目录/文件名约定 | 不可变版本 + semver + 生命周期 |
| 依赖管理 | 硬编码路径 | 声明式 ID/能力引用 + 运行时解析 |
| 部署方式 | 文件分发 + 挂载 | 注册发布 + 星体拉取/缓存 |
| 热更新 | 需重启 | 新版本发布即时对新 Run 生效；运行中 Run 固定版本 |
| 跨星体 | 需网络共享存储 | 控制面元数据联邦 + 数据面 gRPC |

---

## 十、技术选型建议

| 层级 | 推荐技术 | 说明 |
|------|---------|------|
| 星核 - 大模型 | 开源模型（Qwen/LLaMA 等）或商业模型（GPT/Claude 等） | 纯推理、无状态 |
| 星核 - 池化 | Kubernetes Deployment + HPA | 水平扩缩容 |
| 模型网关 | 自建轻网关 / 开源 LLM 网关 | 路由、降级、预算、输出校验 |
| 执行编排 | Temporal（推荐）/ 自研状态机 | Run/Step 持久化执行、重试、补偿 |
| 状态存储 | PostgreSQL（Run/Step/审批/幂等/outbox）+ Redis（缓存） | 事务与 HA |
| 元数据注册中心 | PostgreSQL（权威）+ 全文/向量索引（OpenSearch/pgvector 等） | 权威与索引分离，outbox/CDC 同步 |
| 星桥 - 联邦协议 | gRPC + mTLS + SPIFFE/SPIRE | 流式调用、取消、委托令牌 |
| 星桥 - 服务发现 | 控制面注册 + 本地缓存 | 不依赖中心同步在每个请求上 |
| 星门 - API 网关 | APISIX / Kong / Envoy | OIDC 认证、限流、SSE |
| 策略引擎 | OPA / Cedar | 工具级授权与审批规则 |
| 密钥管理 | Vault / KMS | 短期凭证代理 |
| 可观测性 | OpenTelemetry + Prometheus + Grafana + Tempo/Jaeger | 全链路追踪与指标 |
| 事件驱动（按需） | Kafka / Pulsar | 仅用于审计、长任务、元数据分发的规模场景 |
| 基础设施 | Kubernetes（可选 Istio） | 容器化、服务网格 |

> 说明：v4.1 选型中的 Flink / Spark Streaming 仅在确有复杂事件处理（CEP）需求时引入，当前架构场景不需要；Kafka 也不再作为默认必需组件。

---

## 十一、关键设计原则

| # | 原则 | 说明 |
|---|------|------|
| 1 | **星体自治** | 星体按信任/数据驻留/租户/故障域划分，可独立部署与运行 |
| 2 | **星云联邦** | 多星体通过星桥联邦连接；联邦能力按需演进，不作为单星体前置 |
| 3 | **三元触点** | 星锚(向内) / 星桥(横向) / 星门(向外)，各自独立契约 |
| 4 | **触点泛化仅限文档层** | 触点是沟通概念，接口实现不抽象为可互换组件 |
| 5 | **星核纯推理** | 只理解、提案、生成；不执行工具、不持凭证、不做授权 |
| 6 | **星核无状态** | 状态外置到 Run Store 与 Event Log；实例可随时替换 |
| 7 | **单一编排者** | 每个 Goal 只有一个入口编排器持有状态机；星桥不编排 |
| 8 | **模型提案不执行** | 星核提案须经编排器编译与策略校验，执行器落实 |
| 9 | **工具外置到星锚** | 所有 MCP 工具由星锚提供；星锚不直接暴露给外部 |
| 10 | **Skill 由星锚定义** | Skill 版本化、可审核、可签名；确定性步骤与模型决策分离 |
| 11 | **元数据所有权归生产者** | 全局目录为派生读模型；控制面与数据面分离 |
| 12 | **默认拒绝的授权** | 工具级 ABAC；风险分级；写/破坏性操作可要求人工审批 |
| 13 | **委托身份最小权限** | 逐跳令牌交换、降权、短时效；跨体不透传原始用户令牌 |
| 14 | **幂等与可补偿** | 写操作幂等键；重试安全；多步失败有 saga 补偿 |
| 15 | **端到端可观测与可审计** | OTel 全链路、指标、不可篡改审计、按租户成本计量 |
| 16 | **单星体先行** | 先闭环单星体运行时与安全，再扩展联邦、事件驱动与复杂编排 |

---

## 十二、演进路线

| 阶段 | 目标 | 范围 |
|------|------|------|
| **阶段一：单星体 MVP** | 端到端闭环、可运营 | 星门 + 编排器 + Run Store + 星核 + 模型网关 + 策略引擎 + 执行器 + 星锚 MCP + 注册中心（版本化 + ACL）+ 审批 + OTel + 审计 |
| **阶段二：联邦** | 跨星体协作 | 星桥 gRPC + mTLS + SPIFFE、委托令牌交换、跨体 child run、注册中心联邦缓存/事件、跨体配额与结算、取消与幂等透传 |
| **阶段三：规模化** | 多租户/多区域/事件驱动 | 能力索引规模化与多区域、灾难恢复；按需引入 Kafka/CEP；高级编排与评测体系 |

---

## 十三、术语表

| 术语 | 英文 | 定义 |
|------|------|------|
| **星核** | StarCore | AI 推理大脑，纯理解/推理/提案/生成，无状态、只提案不执行 |
| **星体** | StarBody | 按信任/数据驻留/租户/故障域划分的独立运行单元，含星门、编排器、星核池、执行器与星锚 |
| **星云** | StarCloud | 多个星体通过星桥联邦连接构成的分布式AI中枢 |
| **触点** | TouchPoint | 文档层泛化统称；含星锚、星桥、星门三种具体类型 |
| **星锚** | StarAnchor | 向内连接业务系统的触点，提供 MCP 工具和 Skill |
| **星桥** | StarBridge | 横向联邦桥接触点，gRPC + mTLS，负责传输、信任、配额、幂等与取消 |
| **星门** | StarGate | 向外连接外部客户端的触点，含第三方 Agent 接入 |
| **编排器** | Orchestrator | 持有 Run 状态机的组件，驱动 Step、审批、重试与补偿 |
| **执行器** | Runner | 策略校验后实际调用星锚 MCP 的组件 |
| **Goal** | Goal | 客户端提交的目标 |
| **Run** | Run | 某一星体编排器持有的一次执行，固定元数据版本 |
| **Step** | Step | 最小可重试执行单元（模型提案/工具调用/审批/子运行/生成） |
| **ToolCall** | ToolCall | 一次具体 MCP 工具调用 |
| **人工审批** | HITL Approval | 写/破坏性操作前的人工确认步骤，绑定参数哈希 |
| **策略引擎** | Policy Engine | 工具级授权、风险与审批规则判定组件（OPA/Cedar） |
| **委托令牌** | Delegation Token | 通过 OAuth2 Token Exchange 逐跳换取的最小权限短期令牌 |
| **模型网关** | Model Gateway | 星体内独立推理网关，负责路由/降级/预算/结构化输出校验 |
| **表达式 DSL** | Workflow Expression DSL | Skill workflow 中受限的声明式取值与布尔表达式语法（v1，见 4.4） |
| **即兴规划** | Ad-hoc Planning | 无匹配 Skill 时，经租户显式授权由星核在受限工具集内生成计划的模式 |
| **MCP** | Model Context Protocol | 星锚提供的标准化原子工具能力协议 |
| **Skill** | Skill | 星锚提供的工具使用编排模板，定义场景化的 MCP 组合方式 |
| **元数据注册中心** | Registry | 控制面元数据存储，管理星云/星体/星锚/Skill/MCP，不转发数据面请求 |

---

*文档版本: v5.1 | 更新时间: 2026-12-27*

**v5.1 变更摘要：**

1. Skill 表达式 DSL v1 正式化：EBNF 语法子集、完整数据源白名单、类型规则、禁止项与求值 fail-closed；workflow 增加 `dsl_version`。
2. 新增即兴组合（ad-hoc planning）策略：默认拒绝、复用 PlanProposal schema、默认仅限本星体、工具数量上限与审计标记。
3. 明确编排器—模型网关交互契约：独立内部服务、结构化输出校验失败重试一次、流式增量与 Event Log 持久化分离、星核池化部署与扩缩容。
4. 审批运维补齐：审批人解析与职责分离、Webhook/邮件/IM 通知、SLA 默认 30 分钟、批量审批 API、跨星体审批归属。
5. 星锚高可用：多实例负载均衡、健康探针、执行器熔断、故障隔离与优雅下线。
6. 跨星体费用归属：调用方租户承担，计量字段随 Event 记录，内部结算由运营商基于计量数据配置。
7. 新增读者指南；5.1 请求链路统一使用"查询客户 X 订单"示例。

**v5.0 变更摘要（保留）：**

1. 新增运行资源模型（Conversation → Goal → Run → Step → ToolCall），补齐编排器、执行器、状态存储、事件流与审批模型，明确"星核只提案不执行、单一编排者、状态外置"。
2. 新增安全与信任模型：身份体系、逐跳委托令牌交换、工具风险分级与人工审批、提示注入防护、第三方 Agent/星锚信任、审计与密钥。
3. 注册中心改为控制面：权威元数据归生产者、全局目录为派生读模型、明确一致性与缓存降级、统一注册入口、版本生命周期与 ACL。
4. 统一协议：星桥改用 gRPC + mTLS 并给出 RPC 契约；星门明确 REST/SSE/Streamable HTTP MCP；移除远程 STDIO；统一错误模型、幂等键与 SSE 续传。
5. 修正概念与命名：星体按信任/数据/故障域划分；触点泛化仅限文档层；tool_id 稳定且全局引用使用 qualified_id 或 UUID；版本独立 semver。
6. 新增可靠性与失败降级、可观测性、成本配额、模型治理、演进路线（单星体 MVP → 联邦 → 规模化）。
7. 技术选型移除默认的 Flink/Spark/Kafka，改为按需引入；补充 Temporal、PostgreSQL、OPA/Cedar、SPIFFE、Vault、OpenTelemetry。
