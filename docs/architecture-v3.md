# Agent OS 架构基线 v3（企业 agent 中枢）

> 状态：草案 v3 · 2026-12-25
> 定位：企业 agent 中枢——一个常驻的智能内核（星核），通过触点感知并指挥公司各系统
> 关系：取代 v2（`architecture-v2.md`）与 2026-12-22 草案（`docs/architecture.md`）作为讨论基线；v2 与原文件保留不动，冲突处以本文为准
> 本版追加（2026-12-25）：协议与 agent 架构重定义——双向通信与事件触发是中枢核心，南向 Touchpoint Protocol、北向中枢接入协议均为自定语义，传输复用现成；MCP 是工具层标准接口，同时把「触点 = MCP server、星核 = MCP client」作为一等目标形态（§4.2.8、D40）
> 立场调整（2026-12-25，D40）：MCP 是工具层标准接口；南向当前实现是 gRPC 双向流，同时把「触点 = MCP server、星核 = MCP client」作为一等目标形态——MCP 的服务器主动事件、Tasks、渐进式披露落地后，事件、命令与回执、三级披露优先经 MCP 原语承载；同一套自定语义、两种绑定（gRPC 双向流 / MCP），不是两套语义；不依赖 MCP 路线图的交付时间，首个舱段不等它；投递保证、签名回执与对账、指挥权三块为自定 profile（§4.2.8、§13 D40）
> 本版决定（2026-12-25，原 Q16–Q18 转正）：南向**统一 gRPC 双向流**（命令 / 回执 / 事件全部走 gRPC 双向流，§4.2.6、D24）；分阶段兼容原生优先（§4.4、D25）；北向提供客户端兼容适配层并按能力降级（§4.3.1、D26）
> 决定修订（2026-12-25）：南向当前传输为统一 gRPC 双向流（命令 / 回执 / 事件），不再设第二种并行传输；MCP 目标绑定见 D40（切换前不并行）；原 Q19（跨传输实现约束）一并取消（§4.2.6、§12.2）
> 本版追加（2026-12-25）：星核进程结构与推理层——大脑就是大脑；逻辑一个心智、物理进程池；工具全部 MCP 化；Skill 在触点侧（skill + MCP 包）与运行时注册；三级渐进式披露（§4A、D27–D39）
> 标注约定：**已定** = 本版确认的决策；**提议** = 架构建议，待评审确认；**待定** = 尚未决定，带负责角色；**〔待填：角色〕** = 需要填入的参数或数字，由标注角色填写
> 一致性规则：各节状态标注与 §13「决议状态」一致；不一致时以 §13 为准并修订正文

---

## 0. 相对 v2 的变更

### 0.1 本版主要变化（已定）

- 定位从"内部 agent 中台（多部门共享编排）"改为**企业 agent 中枢**：星核是唯一的 agent，触点是它的神经和手脚；不是各部门各跑自己 agent 的共享编排平台。
- §3.1 星核定义加回**全局记忆**；新增**态势层**（§3.3）、**记忆**（§3.4）、**连接勘察与能力矩阵（零改造五级接入）**（§3.5）。
- §7 从"部门即租户、互相看不见"改为**指挥权模型 + 数据敏感度分级**：态势全局可见；明细留源系统、按请求人权限取；操作只以请求人身份、在其权限内执行；高危动作人工确认；保留凭证按部门隔离与配额。
- **§4 协议整章重做（2026-12-25 追加决定）**：双向通信与事件触发是中枢核心，不是扩展。南向以**双向常驻通道**为中心（Touchpoint Protocol：上行事件 / 心跳 / 能力清单变更 / 审批请求 / 回执，下行意图与命令 / 订阅 / 触发策略与预算 / 背压 / 确认；工具调用只是下行命令的一种，回执是上行消息的一种）；北向为**双向中枢接入协议**（客户端 → 中枢：意图、上下文、审批决定、感官输入；中枢 → 客户端：进度、审批请求、主动告知、感知订阅推送）；语义自定、传输复用现成；**MCP 是工具层标准接口**，南向当前实现是 gRPC 双向流，同时把「触点 = MCP server、星核 = MCP client」作为一等目标形态——MCP 的服务器主动事件、Tasks、渐进式披露落地后，事件、命令与回执、三级披露优先经 MCP 原语承载；这是同一套自定语义、两种绑定，不依赖 MCP 路线图的交付时间，首个舱段不等它；投递保证、签名回执与对账、指挥权三块为自定 profile；A2A 可作为北向接入协议的一部分（§4.2.8、D40）。
- **三项待定转正（2026-12-25，D24 同日修订）**：Q16 南向传输定为**统一 gRPC 双向流**（D24，§4.2.6；南向只保留 gRPC 双向流，原混合方案与 Q19 取消）、Q17 原生协议优先（D25，§4.4）、Q18 北向客户端兼容适配层（D26，§4.3.1）；原 Q 列表中的 Q16–Q18 移除。
- **§4A 新增「星核的进程结构与推理层」（2026-12-25，D27–D39）**：大脑就是大脑（星核只做推理、护栏、调度与支撑它们的数据管道，不持有系统操作知识、工具与操作流程）；逻辑一个心智、物理进程池（接入层、事件与漏斗池、推理 agent 池、任务执行池），态势与记忆是存储；推理池无状态、一次运行 = 一个决策单元、任务状态在持久工作流、决策留痕由程序记录；确定性程序五组（管道、过滤与关联、治理、编排、态势与记忆）；工具全部 MCP 化、Skill 在触点侧与 MCP 强绑定成包、星核不留持久目录（运行时注册在内存 / Redis）、三级渐进式披露、注册契约校验、冷启动窗口、治理关口、注入防护、调用链路、跨系统流程临时编排。
- **agent 架构按「大脑 + 神经系统 + 手脚」重述**：星核（态势、记忆、注意力与目标、指挥权、规划）+ 双向协议 + 触点（感知与执行）；事件触发归入感知链路：感知器产生事件 → 漏斗 → 触发策略 → 意图 → 任务（§4、§9.1）。
- §4.3 北向从多 agent 的 A2A 接入改为**统一入口**：员工对中枢说话，客户端是感官输入（客户端触点）；其他内部 agent 视为被连接系统，不构成对等网络。
- §9.6 新增**注意力与目标管理**：触发策略、优先级队列、预算、主动性分级。
- §10.5 新增**急停、手动接管、不可逆动作双人、触点失陷不连带中枢**。
- §12.3 / §14 路线改为**单舱段闭环**：先完整接管一个域（建议 IT 运维，待用户确认），跑透感知—决策—执行—审批—对账并量出漏斗与成本真实数字，再扩下一个舱段。
- 不变：§5 触点、§6 任务三段式与对账、§8 资产注册表与 Context Manifest（按 §4A.5 同步：只保留星核自有资产）、§9 事件漏斗与预算、§10.1–10.4 与 §10.2 威胁模型，以及 §1.5 选型（Go + Temporal + WASM 沙箱）。v2 的「§4.2 MCP 2026-07-28 + Touchpoint Profile」作废；MCP 是工具层标准接口，也是南向一等目标绑定（§4.2.8、D40）。

### 0.2 v2 表述在本版的处理（已定）

| v2 表述 | v3 处理 |
| --- | --- |
| 内部 agent 中台 | 改为「企业 agent 中枢」；星核是唯一 agent，触点是神经与手脚（§1.1） |
| 租户 = 部门；数据、索引互相看不见 | 改为指挥权模型 + 数据敏感度分级；态势全局可见、明细留源系统按权限取；凭证按部门隔离、配额按部门/域（§7） |
| 多 agent / 部门助手经 A2A 接入 | 改为统一入口：员工对中枢说话，客户端是感官输入；北向为双向中枢接入协议，A2A 可作为其中一部分（§4.3） |
| 南向「MCP 2026-07-28 + Touchpoint Profile」 | 作废；改为自定的 Touchpoint Protocol（双向常驻通道，语义自定、传输复用）；当前绑定 gRPC 双向流，MCP 绑定为一等目标形态（触点 = MCP server、星核 = MCP client）；同一套语义、两种绑定（§4、§4.2.8、D40） |
| 事件推送作为 MCP Profile 扩展 | 作废「作为临时扩展」的旧写法；事件与命令同属 Touchpoint Protocol 语义；MCP 目标绑定下事件优先经 Events 扩展（服务器主动事件 / 订阅 / webhook）承载，但投递保证为自定 profile，不依赖 MCP 路线图交付时间（§4.2.3、§4.2.5、§4.2.8、D40） |
| 北向「A2A 1.0 接入」 | 改为双向中枢接入协议：客户端 → 中枢（意图、上下文、审批决定、感官输入）；中枢 → 客户端（进度、审批请求、主动告知、感知订阅推送）；A2A 可作为一部分（§4.3） |
| 隔离等级 L1 / L2 / L3 | 降为部署档位与「强隔离舱段」（提议），不再作为部门租户边界（§7.2–7.3） |
| 部门私有 / 共享触点 | 保留触点 owner 与 scope；共享触点按 `dept_id` 映射凭证与授权（§5.5） |
| 阶段 0「L1 逻辑隔离、不接共享池」 | 改为「单舱段闭环」，先完整接管一个域（§12.3、§14） |
| 客户端触点（v2 删除） | 以「客户端触点（感官输入）」恢复（§3.1、§4.3） |
| 部门上下文 | 改为「请求人上下文」：`sub` = 请求人、`act` = 星核（§4.2.7） |
| MCP 降为触点适配器之一 | 改为「MCP 是工具层标准接口，也是南向一等目标绑定（触点 = MCP server、星核 = MCP client）；当前实现 gRPC 双向流，同一套语义、两种绑定；三块 profile 不随 MCP 变化」（§4.2.8、D31、D40） |
| Skill / Tool 元数据作为星核侧资产，登记在资产注册表 | 改为「Skill 在触点侧、与 MCP 强绑定成包；星核只在内存 / Redis 做运行时注册，不持久持有」（§4A.5、§8.1、D32–D34） |
| 星核持久化持有索引 / 挂载引用 | 改为「星核不留持久目录；运行时注册易失；Context Manifest 只记录任务级引用」（§3.1、§4A.5、D33） |
| 程序记忆沉淀为 Skill / Policy 资产 | 改为「单系统流程由触点在 skill 包固化；跨系统流程只入记忆；通用规则可沉淀为 Policy」（§3.4、§4A.5 第 10 条） |

---

## 1. 定位与范围（已定）

### 1.1 定位

Agent OS 是公司的**企业 agent 中枢**：一个常驻的智能内核（星核），通过部署在各系统的触点感知并指挥公司各系统。

- 类比：**飞船上的智能机器人**——一个心智（星核）、遍布全船的感觉神经（触点感知）、手脚（触点执行）、全船仪表（态势层）、航行日志与经验（记忆）。船员各自下指令，机器人按指令人的权限做事，危险操作先请人确认。
- **架构公式（大脑 + 神经系统 + 手脚）**：星核（态势、记忆、注意力与目标、指挥权、规划）+ 双向协议（南向 Touchpoint Protocol、北向中枢接入协议）+ 触点（感知与执行）。
- **星核就是那一个 agent**；触点是它的神经和手脚，是星核与外部世界唯一的界面。
- **不是**各部门各跑自己 agent 的共享编排平台；其他内部 agent（如部门已有 bot）如需接入，作为被连接系统经触点接入，不与星核并列成群（§4.3）。
- **服务对象**：公司内部业务线，**包括不愿改造老系统的归属部门**（零改造五级接入，§3.5）；不嵌入公司对外产品，不做商业产品，不做开源标准。
- **权限边界（已定）**：**全局感知 + 分级指挥**。态势全局可见；操作只能以请求人的身份、在其权限内执行；高危动作人工确认（§7）。
- **统一入口**：员工对中枢说话；客户端是感官输入（§4.3）。
- 中枢要定义的是：**一个常驻智能体与公司一切系统之间的连接、感知、态势、记忆、指挥与治理**，不是多 agent 编排框架，也不是模型调用或提示词编排。

### 1.2 中枢做什么（范围内）

1. **统一入口**：员工经内部 AI 客户端（IM / Web / 桌面 / CLI / 语音）与星核对话（客户端触点，§4.3）。
2. **双向常驻协议**：南向 Touchpoint Protocol（触点上行的感知/事件与星核下行的指挥/命令，同一常驻连接）；北向中枢接入协议（员工意图/审批决定与星核的进度/审批请求/主动告知/感知订阅推送）（§4）。
3. **连接各系统（含老系统）**：零改造五级接入、能力矩阵、系统触点感知与执行（§3.5、§5）。
4. **全局态势**：企业状态模型——有哪些系统、归谁、关键实体、当前状态、异常、依赖关系，由触点事件持续更新（§3.3）。
5. **全局记忆**：情景记忆、语义记忆、程序记忆；可过期、可纠错、可审计（§3.4）。
6. **跨系统任务**：意图理解、目标与注意力管理、资产装配、审批、回执与对账（§6、§9.6）。
7. **星核资产注册表、运行时注册与 Context Manifest**：资产注册表只保留星核自有资产；触点 Skill / MCP 包做运行时注册（内存 / Redis，易失）（§8、§4A.5）。
8. **统一治理**：指挥权、数据敏感度、策略、审批、配额、审计、评测（§7、§10、§11）。
9. **统一模型访问**：星核与触点的模型调用经公司现有 **anspire 模型网关**（§10.3）。

### 1.3 暂不做与回归条件（已定）

1. **星海 / 星桥 / 跨组织联邦 / 跨星委托**：中枢近期没有多实例跨组织委托需求，删除。
   - 重新评估条件（任一出现）：
     - C1：公司出现法律独立、数据驻留要求不同的多个实例（如境内外多区域部署），且存在经合规批准的跨实例业务流程；
     - C2：集团 / 子公司或并购整合需要跨法人实体的 agent 委托；
     - C3：外部合作伙伴（供应商 / 客户）需要通过 agent 委托访问内部能力，且安全合规批准。
   - 重新拿回时：不新造"星桥协议"，按 A2A 任务委托 + OAuth 令牌交换（RFC 8693）/ 受众绑定 + 审计链做 A2A 扩展，并先补数据主权与多跳委托威胁模型。
2. **嵌入公司对外产品 / 对外多租户 / 商业化计费**：不做。若将来公司要求把 agent 能力嵌进对外产品（条件 P1），另立产品线评估，不把外部客户塞进中枢。
3. **开源标准 / 公开协议 / 第三方开发者生态**：不做。内部协议只做内部实现；若某协议语义被证明通用，是否贡献给社区另行决策〔待定：架构组〕。
4. **自建持久执行引擎、自建模型推理**：不做（§6.6、§10.3）。
5. **多 agent 对等编排平台 / 各部门各跑自己的 agent**：不做；内部已有 agent 作为被连接系统接入（§4.3）。

### 1.4 与公司现有基础设施的关系（已定）

- **anspire 模型网关**：唯一模型访问出口，承担认证、配额、审计透传、脱敏 / DLP 与多模型路由（能力清单〔待定：平台组〕）。
- **公司 IdP**：员工身份与客户端身份来源；中枢不另建用户体系。
- **现有运行时 / 容器平台**：TaskRun 的沙箱执行优先落在公司现有容器 / 私有云上；具体载体〔待定：平台组〕。
- **现有监控 / SIEM**：审计与可观测数据对接现有平台（§11.4）。
- **现有存储 / 消息 / KMS**：态势层、记忆库、幂等表等优先复用公司已有数据库与密钥设施（具体选型〔待定：平台组〕）。

### 1.5 实现语言与关键组件选型（已定）

| 组件 | 选型 | 理由 | 替换条件（可替换性） |
| --- | --- | --- | --- |
| 星核（Core） | **Go** | Temporal 服务端本身以 Go 编写、Go SDK 为一等 SDK；gRPC 双向流、WebSocket 与 MCP / A2A 适配均有成熟 Go 生态；单二进制部署、并发模型适合常驻双向通道与编排；交付与招人快 | 语言是可替换选型，不是架构不变量：若团队主力语言与 Go 差异过大且交接成本高于收益，或 profiling 证明核心瓶颈 Go 无法解决，可在**不改协议语义（Touchpoint Protocol / 中枢接入协议）、Task / Manifest / 审计格式**的前提下替换核心语言 |
| 触点（Touchpoint） | **Go**（默认） | 与星核同栈、复用 MCP / A2A Go SDK、易招聘与交付；交叉编译适配内网 Linux / Windows 主机 | 仅**嵌入式或边缘场景**（需嵌入宿主进程、资源受限、依赖 Rust 驱动 / 嵌入式运行时或 WASI 组件模型生态）允许用 **Rust** 实现触点；必须实现同一 Touchpoint Protocol 语义并通过 conformance 用例，对星核与资产层无感 |
| 持久执行 | **Temporal + Go SDK**（`go.temporal.io/sdk`） | durable execution 成熟：事件历史、重试、定时器、长时挂起（审批可等数天）、worker 故障回放；Go SDK 与星核同语言；不自建工作流内核 | 只有出现公司强制标准或合规限制不允许 Temporal 时才替换为等价持久执行引擎；替换不得改变 Task / TaskRun / Step 状态机与回执语义，自研范围仍只限远程调用对账层 |
| 触点脚本沙箱 | **WebAssembly 运行时：wazero 或 Wasmtime**（最终〔待定：平台组〕基准后定） | Skill 自带脚本 / 胶水代码是不可信代码，必须在触点内受限执行；WASM 提供能力式隔离、低启动开销、多语言编译产物、资源计量 | **wazero**：纯 Go、零依赖、无 cgo，随触点二进制交付最简单（主选）；**Wasmtime**：需要 WASI 0.2 / 组件模型或更高计算性能时用（独立进程或 Go 绑定调用）。两者只要通过同一套沙箱安全与能力用例即可替换 |
| 嵌入式 / 边缘触点 | **Rust**（仅此场景） | 资源受限、需嵌入宿主进程或复用 Rust 嵌入式生态 | 仅当 Go 触点在资源、集成或启动指标上不满足时才用；仍须实现同一 Touchpoint Protocol 语义、PEP、回执签名与审计格式 |

补充约束：

- **语言可替换**：协议语义（Touchpoint Protocol、中枢接入协议）、Task / Manifest / 审计格式是架构不变量；语言、框架与传输实现（南向 gRPC 双向流；北向适配层可用 WebSocket 等）是可替换选型，替换须通过 conformance 用例。
- **默认单一语言（Go）**：星核、触点、对账层、Temporal 工作流 / Activity 均用 Go；Rust 只在嵌入式 / 边缘触点例外，不引入第二门核心语言。
- **WASM 沙箱规则**：默认无网络、无文件系统（除显式挂载）、资源上限（CPU / 内存 / 执行时间〔待填：平台组〕）、宿主函数白名单；脚本只能经白名单宿主函数回调触点能力，不能绕过 PEP；写操作仍走 §4.2.7 回执与 §6 幂等。
- **不做**：自建工作流 / 持久执行内核、自建模型推理。

---

## 2. 核心原则（已定）

1. **被连接系统对象化**：系统不是裸 tool 函数，而是有所有者、能力清单、权限边界与健康状态的连接（经触点暴露）。
2. **感知常驻、传输按源能力**：触点的订阅关系、游标与健康是常驻的；传输 push 优先，源不支持时轮询 / CDC 兜底。不把"常驻感知"等同于"实时推送"。
3. **全局感知、按权限指挥**：态势全局可见（按敏感度裁剪）；明细数据留在源系统，按请求人权限取；操作只以请求人身份、在其权限内执行；高危动作人工确认；凭证按部门隔离，配额按部门 / 域（§7）。
4. **治理内建**：策略、审批、审计、配额是运行时的一部分，不是外挂。
5. **数据重力（能贴近则贴近）**：过滤、脱敏、规范化尽量在触点完成；SaaS 托管连接器为同域例外（§5.3）。
6. **故障局部化**：单触点故障降级到相关能力，不影响星核与其他触点，也不影响已提交任务的对账；触点失陷不连带中枢（§10.5）。
7. **零信任**：内网不等于可信；星核与触点、触点与被连接系统之间默认双向认证与最小权限。
8. **资产化而非文件化**：星核自有 AI 资料是资产，经资产注册表、查询与上下文装配组织；Skill 与 MCP 包归触点侧（§4A.5）；文件 / 目录只作打包与交换格式。
9. **语义自定、传输复用、事件优先**：南向 Touchpoint Protocol 与北向中枢接入协议的语义自己定义（双向、常驻、事件优先、有背压与游标）；**同一套语义、两种绑定**——南向当前统一 gRPC 双向流（命令 / 回执 / 事件全部走 gRPC 双向流，D24），同时把「触点 = MCP server、星核 = MCP client」作为一等目标形态：MCP 的服务器主动事件、Tasks、渐进式披露落地后，事件、命令与回执、三级披露优先经 MCP 原语承载；不依赖 MCP 路线图的交付时间，首个舱段不等它；投递保证、签名回执与对账、指挥权在任何绑定下都由本基线定义为 MCP 之上的 profile（§4.2.8、D40）。北向经客户端兼容适配层；MCP 是工具层标准接口（§4、§4A.5）。
10. **先复用再自研**：持久执行、模型访问、密钥管理优先复用公司现有或成熟开源组件；自研只做远程调用的对账层与中枢特有语义（资产、Manifest、态势、记忆、策略、感知漏斗）。
11. **一个 agent、统一入口**：星核是唯一 agent；客户端是感官输入；其他 agent 作为系统接入，不做多 agent 对等编排（§1.1、§4.3）。
12. **主动但可控**：授权范围内自己动手，超出范围先建议并请人确认；急停与手动接管随时可用（§9.6、§10.5）。
13. **事件是一等公民**：事件触发是感知链路的结果（感知器 → 漏斗 → 触发策略 → 意图 → 任务），不是工具调用的副作用；工具调用只是下行命令的一种，回执是上行消息的一种（§4.2、§9.1）。
14. **大脑就是大脑**：星核只做推理（理解、判断、决定），以及护栏（权限、预算、审批）、调度和支撑它们的数据管道；不持有任何系统的操作知识、工具和操作流程（§4A.1）。

---

## 3. 语义层（已定）

### 3.1 名词表

| 术语 | 英文 | 定义 |
| --- | --- | --- |
| 中枢 | Hub | Agent OS 的本体：星核 + 触点 + 态势层 + 记忆 + 资产注册表 + 运行时注册 + 任务运行时 + 治理 / 审计 / 评测 |
| 星核 | Core | 中枢**唯一**的 agent、常驻智能内核：只做推理（理解、判断、决定），以及护栏（权限、预算、审批）、调度和支撑它们的数据管道；向员工提供统一对话入口。不直接操作外部系统；**不持有任何系统的操作知识、工具与操作流程**（Skill 与 MCP 包在触点侧，§4A.5）；持久化状态全部外置（§4A.2）：态势层、记忆、任务日志、事件日志与游标水位、Context Manifest、审计与星核自有资产；工具 / 技能索引只是内存或 Redis 中的**运行时注册（易失）**，随触点连接重建（§4A.5）。承担重推理——"不持有实现"不等于"计算轻量" |
| 触点 | Touchpoint | 星核的神经与手脚：可部署的边缘单元，一条「连接 + 感知 + 执行」通道；有 owner、能力清单、PEP 与独立身份；通过 Touchpoint Protocol 常驻双向通道连接星核（§4.2）；是 Skill 与 MCP 包的唯一事实来源（§4A.5）。分系统触点与客户端触点 |
| 客户端触点 | Client Touchpoint | 员工使用的内部 AI 客户端 / IM / Web / 桌面 / CLI，是星核的感官输入与对话界面（§4.3）；经中枢接入协议双向通信；携带请求人身份；不是独立 agent，不持有业务权限 |
| Touchpoint Protocol | 触点协议 | 南向自定协议：星核 ↔ 触点的常驻双向通道语义——上行事件 / 心跳 / 能力清单变更 / 审批请求 / 回执，下行命令 / 订阅 / 策略与预算 / 背压 / 确认；同一套语义、两种绑定：当前绑定 gRPC 双向流，目标绑定 MCP（触点 = MCP server、星核 = MCP client）（§4.2、§4.2.8、D40） |
| 中枢接入协议 | Hub Access Protocol（暂名） | 北向自定协议：客户端 ↔ 星核的双向消息语义——意图 / 上下文 / 审批决定 / 感官输入 ↔ 进度 / 审批请求 / 主动告知 / 感知订阅推送；A2A 可作为一部分（§4.3） |
| 上行 / 下行 | Uplink / Downlink | 以星核为参照：触点到星核为上行，星核到触点为下行（§4.2） |
| 游标 | Cursor | 每 `(touchpoint_id, source)` 单调递增的事件位置，用于续传与去重（§4.2.5） |
| 感知链路 | Perception Chain | 感知器产生事件 → 漏斗 → 触发策略 → 意图 → 任务（§9.1） |
| 被连接系统 | Target | 触点背后的业务系统、数据库、SaaS、终端或内部已有 agent |
| 请求人 | Requester | 发起本次对话 / 任务的员工；操作以请求人身份、在其权限内执行 |
| 指挥权 | Command Authority | 星核可执行的操作范围 = 请求人权限 ∩ 域策略 ∩ 数据敏感度规则 ∩ 预算；星核没有独立的业务执行权（§7） |
| 部门 | Department | 组织单位；用于资产归属、凭证隔离与配额，**不再是租户 / 可见性边界** |
| 态势层 | Situation Layer | 企业状态模型：系统 / 归属 / 关键实体 / 当前状态 / 异常 / 依赖；由触点事件持续更新，结构化、低熵，不堆原始数据（§3.3） |
| 记忆 | Memory | 星核的全局记忆：情景记忆、语义记忆、程序记忆；可过期、可纠错、可审计（§3.4） |
| 注意力与目标管理 | Attention & Goal Management | 触发策略、优先级队列、预算与主动性分级（§9.6） |
| 连接勘察 / 能力矩阵 | Connection Survey / Capability Matrix | 对系统做零改造接入评估并登记能力矩阵：接入级别、读写、事件源、敏感度、owner（§3.5） |
| 舱段 | Compartment | 一个可被中枢端到端接管的业务域（系统集合 + 流程 + 责任人）；是推广单位，不是隔离租户 |
| 能力 | Capability | 被连接系统可做之事与可读状态，由触点写入能力清单（含 skill 索引，§4.2.10）并经 Touchpoint Protocol 登记 |
| 工具 | Tool | 能力中可执行的部分（参数 schema、副作用等级、权限域、审批要求）；全部以 MCP 工具暴露（§4A.5），实现留在触点并在触点本地执行；星核不持有工具实现与描述 |
| 技能 | Skill | 某类任务的做法（知识、步骤、策略）；**在触点侧由系统归属方定义操作流程，与 MCP 强绑定成 skill 包（操作流程 + 绑定的 MCP server 与工具集 + 版本）一起由触点发布；星核不持有、不拆开用，按任务经 Touchpoint Protocol 远程加载**（§4A.5） |
| Skill 包 | Skill Package | 触点发布的操作流程 + 绑定的 MCP server 与工具集 + 版本；skill 与 MCP 强绑定，星核不拆开用（§4A.5） |
| 资产 | Asset | 一等治理对象：Prompt / Rule、Policy、通用知识引用、Model Profile、Eval Set、Trigger Policy 等**星核自有**资料；有稳定标识、版本、摘要、所有者（部门 / 团队）与可见范围。**Skill、Tool 元数据与实现不属于星核资产**（§4A.5） |
| 资产注册表 | Asset Registry | 星核自有资产元数据、版本、摘要、可见性与生命周期状态的唯一登记处；v1 的 Catalog 并入此概念，仅作为检索视图；**不含 Skill / 工具** |
| 运行时注册 | Runtime Registry | 星核内保存触点能力清单与 skill 索引的易失注册（内存 / Redis），随触点连接和清单变更更新；触点是唯一事实来源，重启后靠触点重连重建（§4A.5） |
| 上下文装配 | Context Assembly | 星核按任务从资产注册表（星核自有资产）与运行时注册（触点 skill 索引）解析所需内容、按预算组成上下文的过程 |
| 上下文清单 | Context Manifest | 一次 TaskRun 装配结果的不可变快照与审计证据（§8.6） |
| 任务 | Task | 一个意图从接收到终态的全过程，对外对应一个北向接入任务（A2A 兼容时为 A2A Task） |
| 任务运行 | TaskRun | Task 的一次计划执行实例（重新规划 / 重试产生新 run，旧 run 保留）；Skill / 资产的临时加载作用域、预算、审批挂起绑定到 TaskRun；TaskRun 终止即释放（星核不留持久副本） |
| 推理 agent 池 | Inference Agent Pool | 星核内的无状态推理进程池；一次运行 = 一个决策单元：输入上下文包，输出结构化决策（§4A.3） |
| 上下文包 | Context Package | 一次推理运行的输入：态势快照、记忆、任务状态、权限与预算（§4A.3） |
| 确定性程序 | Deterministic Programs | 星核内管道、过滤与关联、治理、编排、态势与记忆五组；推理池只经接口调用，不直接碰存储（§4A.4） |
| 步骤 | Step | TaskRun 中的一次逻辑动作（一次工具调用 / 一次模型调用 / 一次子任务） |
| 回执 | Receipt | 触点对 Step 执行结果的签名结构化凭证；对账层据此确认副作用是否发生（§6） |
| 事件 | Event | 被连接系统发生的变化，由触点规范化后上报 |
| 触发策略 | Trigger Policy | 「事件 → 任务」的过滤、目标、预算、审批与配额配置；本身是资产 |
| 连接 | Connection | 触点访问某系统的一套配置与凭证绑定；共享触点可按部门映射不同凭证 |
| 功能模型 | Functional Model | 触点内可选加载的窄任务模型（脱敏、分类、抽取等）；调用经 anspire 或本地部署 |
| 请求人上下文 | Requester Context | 请求所属请求人、`dept_id`、角色、敏感度上限与令牌声明，随每次调用传递（§4.2.7） |
| 数据敏感度 | Sensitivity | S0–S3 四级（§7.2） |
| 强隔离舱段 | Isolated Compartment | S3 域可选的独立运行时 / 凭证 / KMS / 审计域（提议，§7.2） |

### 3.2 部署单元与信任域（已定）

| 域 | 组成 | 运营方 | 信任要点 |
| --- | --- | --- | --- |
| 中枢服务域 | 星核、连接管理（连接对象 / 游标水位 / 路由）、资产注册表、运行时注册（内存 / Redis）、态势层、记忆库、任务库、策略、审计、评测 | 平台组 | 全公司共享；态势层全局可读（按敏感度裁剪）；执行必须带请求人 + `act` = 星核 |
| 运行时域 | 执行 TaskRun 的沙箱运行时 | 平台组 | 每任务 / 每会话隔离；强隔离舱段可用专属池 |
| 触点域 | 系统触点与客户端触点 | 部门或平台组 | 每触点独立身份与凭证；系统触点经 Touchpoint Protocol 常驻通道、客户端触点经中枢接入协议连接星核；共享触点按 `dept_id` 做授权与凭证映射；客户端触点只采集与呈现 |
| 模型域 | anspire 模型网关 | 平台组 | 唯一模型出口，禁止绕过 |
| 身份域 | 公司 IdP + 工作负载身份 | 安全 / IT | 员工、客户端、服务、触点分别有身份 |

### 3.3 态势层：企业状态模型（已定：必须有；粒度与更新方式待定 Q11；模型细节提议 P11）

**目的**：给星核一张"全船仪表盘"/ 企业世界模型，回答五个问题：**有哪些系统、归谁、关键实体、当前状态、异常与依赖关系**。全局可读（按敏感度裁剪），结构化、低熵、不堆原始数据。

**内容（提议）**：

1. **系统**：`system_id`、名称、归属部门、owner、接入级别（§3.5）、触点 id、能力摘要、健康与新鲜度、敏感度。
2. **关键实体**：按舱段定义实体类型（例：IT 运维——服务、实例、工单、变更、告警；财务——单据、供应商、合同）；只存 ID、类型、简称、状态量、源系统指针，不存明细字段。
3. **状态**：每实体 / 系统的关键状态量（健康、积压数、SLA 风险、异常计数、版本 / 变更窗口）。
4. **异常**：`anomaly_id`、影响实体、严重度、开始时间、来源、状态（open / ack / resolved）、置信度。
5. **依赖关系**：系统间、实体间、流程链路（边：`a → b`、类型、来源、置信度、更新时间）。
6. **能力矩阵**：每系统读 / 写能力、接入方式、事件源、写操作审批要求（§3.5）。

**更新方式（提议；选项与频率待定 Q11）**：

- **事件增量（主）**：触点事件经 §9.1 漏斗更新实体、异常与依赖。
- **定期对账（辅）**：按域周期〔待填：平台组 + 域 owner〕与源系统快照对账，修正漂移。
- **新鲜度与置信度**：每条态势带 `source, updated_at, confidence, sensitivity, ttl`；过期字段标 `stale`，不静默保留旧值。
- **冲突**：以源系统为准；态势层不是"第二真相源"。
- **写入控制**：只有星核（经事件漏斗与对账）写态势；触点只上报事件 / 快照；人工可纠错（追加更正，审计）。

**可见性与明细**：

- 态势全局可读（已定原则；细则见 §7.2）：S0 / S1 展示摘要；S2 / S3 只展示存在 / 健康 / 异常计数，不展示内容；明细不落态势层，按权限经触点实时取。
- 粒度与刷新频率：待定 Q11；建议先按首个舱段定义实体类型与状态字段，事件增量为主，刷新频率按域 SLO〔待填：平台组 + 域 owner〕。

### 3.4 记忆（已定：三类记忆必须区分；保留期与纠错流程待定 Q12；模型细节提议 P12）

星核的**全局记忆**由**态势层（当前状态）+ 记忆（跨时间经验）**构成；做法与知识中，单系统操作流程在触点侧的 skill 包里（§4A.5），星核自有的规则 / 策略可沉淀为 Policy 等资产；相关引用进入 Context Assembly 的清单。

| 类型 | 记什么 | 形态 | 写入 |
| --- | --- | --- | --- |
| 情景记忆（Episodic） | 发生了什么、怎么处理的 | Task / TaskRun / 回执 / 审批 / 结果的摘要与引用（`task_id`、`manifest_id`、`receipt_id`），不复制明细 | 任务结束、人工纠正自动生成 |
| 语义记忆（Semantic） | 规律、偏好、术语、系统与组织知识 | 条目 + 来源 + 置信度 + 有效期 | 任务/人工/评测回流产生候选，审核或规则入库 |
| 程序记忆（Procedural） | 做法 | 跨系统流程**只留在记忆**（不固化为固定资产，§4A.5 第 10 条）；确需固化的单系统操作流程由系统归属方在触点侧发布为 **skill 包**（§4A.5 第 2 条）；通用规则可沉淀为 **Policy 资产**；记忆只存引用 `id@version#digest`，不另存正文 | 人工 / 资产或 skill 包发布流程 |

**属性（已定）**：

- **可过期**：按类型设置 TTL / 复核期；到期归档或清理〔待定 Q12：安全 / 合规 + 平台组〕。
- **可纠错**：追加更正记录，不就地修改；冲突条目标注并仲裁；错误记忆可追溯到来源任务。
- **可审计**：记录来源、写入者、引用与使用记录（哪次任务检索了哪条记忆，写入 Context Manifest）。
- **按敏感度分级**：敏感明细不入记忆正文，只存引用 / 摘要；个人偏好与部门 / 全局知识作用域分开。

### 3.5 连接勘察与能力矩阵：零改造五级接入（已定：五级与写默认审批；勘察负责方待定 Q13；字段提议 P13）

**目的**：对每个舱段 / 系统做零改造勘察，登记"能怎么接、能读什么、能写什么、事件从哪来、归谁"，形成**能力矩阵**，作为态势层与触点的输入。老系统不改代码，也能被中枢感知和指挥。

| 级别 | 接入方式 | 读 | 写 | 感知 | 备注 |
| --- | --- | --- | --- | --- | --- |
| G1 | 只读库 / CDC | 只读账号或副本；CDC 捕获变更 | 无（写走其他级别） | CDC / 增量 / 轮询 | 首选；不碰生产写路径 |
| G2 | 现有 API | 现有 REST / SOAP / GraphQL 读接口 | 现有 API 写接口（默认审批） | webhook / 轮询 | 次选 |
| G3 | 网关代理 | 系统前加网关 / 代理做认证映射、审计、限流、协议转换 | 经代理转发（默认审批） | 代理 / webhook | 系统不改，网络前置 |
| G4 | UI 自动化 | 浏览器 / 桌面自动化读取 | 自动化操作（高风险，默认审批 + 限速 + 人工确认） | 定时巡检 / 变更检测 | 无 API、不可改；脆弱，仅兜底，需单独评审 |
| G5 | 中枢出指令、人执行 | 生成操作单 / 脚本 / 邮件指令 | 由系统 owner 或值班执行并回填回执 | 无（人回填） | 最保守兜底；"人在回路执行" |

- **写操作默认审批（已定）**：任何级别下的写操作默认进入审批（§10.4）；只读在请求人权限内可自动；高危 / 不可逆强制双人（§10.5）。
- **能力矩阵字段（提议）**：`system_id`、归属部门、owner、接入级别（G1–G5，可多级并存）、读能力、写能力（副作用等级、审批要求）、事件源（push / CDC / poll / 无）、敏感度 S0–S3、SLA、已知限制、勘察日期与复核日期。
- **勘察流程（提议）**：域 owner 提供系统清单与联系人 → 平台组给方法与工具 → 联合访谈与只读探查 → 产出能力矩阵 → 写入注册表 / 态势 → 域 owner 确认。
- **负责方**：待定 Q13（建议：平台组出方法与工具 + 域归属部门出系统清单、owner 与权限，联合小组完成；每个舱段目标 1–2 周〔待定〕）。
- **持续维护**：新系统 / 新能力登记进注册表与能力矩阵；变更随触点状态与复核日期管理。
- **与协议的关系**：G1–G3 由系统触点经 Touchpoint Protocol 实现；系统工具全部 MCP 化，既有 MCP server 经触点 MCP 工具层接入（§4.2.8）；G4 / G5 是兜底接入，不改变协议语义。

---

## 4. 协议（已定：语义自定、双向常驻、当前统一 gRPC 双向流、原生优先、北向客户端兼容；MCP 目标绑定 D40；提议：消息集与适配映射 P1/P2）

### 4.1 协议栈总览与立场（已定）

| 层 | 协议 | 形态与职责 | 状态 |
| --- | --- | --- | --- |
| 北向 | 中枢接入协议（暂名 Hub Access Protocol） | 双向：客户端 ↔ 星核；客户端→中枢（意图、上下文、审批决定、用户侧感官输入），中枢→客户端（进度、审批请求、主动告知、感知订阅推送）；A2A 可作为其中一部分；在自定语义之下提供**客户端兼容适配层**（§4.3.1） | 已定（语义自定 + 客户端兼容适配层，D26）；消息集与映射提议 P2 |
| 南向 | **Touchpoint Protocol（触点协议）** | 语义层：双向常驻通道：星核 ↔ 触点；上行（事件、心跳、能力清单变更、审批请求、回执），下行（意图与命令、订阅 / 取消订阅、触发策略与预算、背压 / 限流、确认）；**同一套语义、两种绑定**：当前绑定 gRPC 双向流（命令、回执、事件全部走 gRPC 双向流，D24）；一等目标绑定 MCP（触点 = MCP server、星核 = MCP client；原语成熟后事件 / 命令与回执 / 三级披露优先经 MCP 原语承载，D40） | 已定（语义自定 + 当前 gRPC 绑定 D24 + MCP 目标绑定 D40）；消息集与 MCP 映射提议 P1 |
| 工具层 | MCP（标准工具接口，当前核 2026-07-28，扩展按能力协商）＋ OpenAPI / gRPC / DB / MQ / CLI / UI 自动化 / 人工指令（G5）适配 | 星核自身不加系统级工具；系统工具全部 MCP 化，由触点在本地执行；非 MCP 协议在触点内映射为 MCP 工具；**同一套语义、两种绑定**：当前传输与感知经 Touchpoint Protocol 的 gRPC 绑定，MCP 绑定为目标一等形态（触点 = MCP server、星核 = MCP client），原语成熟后事件、命令与回执、三级披露优先经 MCP 原语承载（§4.2.8、D31、D40） | 已定（D31、D40） |
| 模型访问 | anspire 网关 API | 星核 / 触点 → 模型 | 已定 |

- **双向通信与事件触发是中枢的核心，不是扩展**。南向不以「请求 / 响应 + 工具调用」为中心，而以「常驻连接 + 事件流 + 命令流」为中心；工具调用只是下行命令的一种，回执是上行消息的一种。
- **语义层自己定义，传输层复用现成**：Touchpoint Protocol 与中枢接入协议的消息语义由本基线定义；南向当前**统一走 gRPC 双向流**（命令 / 回执 / 事件全部经同一条常驻双向流，§4.2.6、D24），同时把 MCP 绑定作为一等目标形态（触点 = MCP server、星核 = MCP client，§4.2.8、D40）；北向经**客户端兼容适配层**（§4.3.1、D26）。
- **北向客户端不确定**：无法预知接入方使用什么客户端，因此北向在自定语义之下提供适配层，覆盖 IM 机器人、Web 与桌面端、IDE / CLI、已有内部 agent 平台等形态，并按客户端能力降级（§4.3.1）。
- **MCP 的定位（D40）**：MCP 是工具层标准接口（系统工具全部 MCP 化，由触点在本地执行），同时是南向的**一等目标绑定**——把「触点 = MCP server、星核 = MCP client」作为目标形态；MCP 的服务器主动事件、Tasks、渐进式披露落地后，事件、命令与回执、三级披露优先经 MCP 原语承载；不依赖 MCP 路线图的交付时间，首个舱段不等它（§4.2.8、§4A.5）。
- **同一套语义、两种绑定**：Touchpoint Protocol 定义语义（消息、状态、游标、回执、PEP、治理）；gRPC 双向流与 MCP 只是两种承载（binding），不是两套语义。当前与首舱段只运行 gRPC 绑定（D24）；MCP 绑定在原语成熟并满足切换触发条件（§12.2 Q22）后整体替换，**不并行运行**，不改变语义，也不改变三块自定 profile（§4.2.5、§4.2.7、§7、§10.5）；映射见 §4.2.3、§4.2.4。
- **一个逻辑连接**：事件、命令、回执、心跳走同一条 gRPC 双向流，共用一个连接对象、一套游标与回执；不定义第二条南向传输通道（§4.2.1、§4.2.2）。
- **不新造模型访问协议**；模型调用统一经 anspire。

### 4.2 南向：Touchpoint Protocol（触点协议）（已定：语义自定、设计原则与统一 gRPC 双向流当前绑定；目标 MCP 绑定见 D40；提议：消息集与机制 P1）

#### 4.2.1 设计原则（已定）

1. **常驻双向**：触点启动即与星核建立逻辑连接（连接对象），下行可主动推命令 / 策略 / 背压，上行可持续推事件 / 心跳 / 回执；不是一次性 RPC，也不是"工具调用时才连接"。
2. **事件优先**：事件是感知链路的产物（感知器 → 事件上行 → 漏斗 → 触发策略 → 意图 → 任务），不由工具调用副作用产生；事件触发与工具调用解耦（§9.1）。
3. **异步**：上下行消息异步；命令可长时执行（回执后置）；星核不阻塞等待单条命令。
4. **游标与续传**：上行事件带每源单调游标 `cursor`；连接断开重连后从最后确认（acked）游标续传；游标与未确认队列在触点持久化。
5. **按源有序、去重**：同一事件源内严格按 `cursor` 有序；跨源不保证全局序，由星核合并；`dedup_key` + 去重窗口幂等。
6. **背压**：星核按消费能力发放信用窗口（gRPC 流控 + 应用层 credit）；触点只在 credit 内发送 `Event`；触点本地未确认队列有界；星核侧接收缓冲与分发队列有界；超限按 §9.4 处理（暂停、丢弃可重建低优先级、上报 lag）。
7. **至少一次 + 幂等**：投递 at-least-once；写操作靠 `idempotency_key` + 触点幂等表防重复副作用（§6.4）。
8. **一个连接对象、一条流（当前 gRPC 绑定）**：事件、命令、回执、心跳全部走同一条 gRPC 双向流，共用连接身份、协议版本、能力清单版本、游标与回执关联；不定义第二条并行传输或第二套状态；MCP 绑定切换后按 §4.2.3 / §4.2.4 映射承载同一套语义（D40）。
9. **安全内建**：连接 mTLS + 工作负载身份；下行命令携带请求人令牌与审批凭证；PEP 在触点执行；回执签名（§4.2.7、§10）。

#### 4.2.2 连接对象与生命周期（提议，P1）

连接对象字段：`connection_id`、`touchpoint_id`、`owner_dept`、`scope`（dept-private / shared / platform）、`protocol_version`、`capability_manifest_version`、状态、建立时间、最后心跳、每源 `acked_cursor`、`acked_command_seq`、背压窗口。

| 状态 | 进入条件 | 星核动作 | 触点 / 通道行为 |
| --- | --- | --- | --- |
| registering | 触点启动并请求建连 | 校验 mTLS / 工作负载身份、owner、协议版本与能力清单签名 | 协商版本、上报能力清单与初始游标 |
| active | 版本协商成功、能力清单登记、订阅确认 | 正常下发命令 / 策略 / 背压；接收事件 / 回执 | 心跳、按订阅上行事件 |
| degraded | 错误率 / lag / 队列水位超阈值 | 降级（只读或部分能力）；缩订阅；限流 | 继续心跳；上报 lag；丢弃可重建低优先级事件 |
| disconnected | 心跳超时或通道断开 | 能力标不可用；未闭环 Step 对账 | 本地有界队列缓存；重连后从 `acked_cursor` 续传 |
| draining | 运维下线 | 停止新命令，等待在途回执 | 上报剩余回执后退出 |
| retired | 注销 | 移除连接；保留游标与幂等记录至保留期 | 不再连接 |

- **重连**：同一 `touchpoint_id` + 连接恢复凭证重连；星核返回每源 `acked_cursor`；触点从该游标续传，重复事件按 `dedup_key` 丢弃。
- **心跳**：触点定时上行 `Heartbeat`；星核可按需下行 `Ping`；超时判 `disconnected`。

#### 4.2.3 上行消息（触点 → 星核）（提议，P1；字段级 schema 待定）

> **MCP 映射列说明（D40）**：MCP 映射只在 MCP 目标绑定下生效；当前 gRPC 绑定仍按「关键字段 / 语义」承载。核对基准为 MCP 2026-07-28 规范、官方扩展 Events（`io.modelcontextprotocol/events`，Beta，SEP-3415 Final）、Tasks（`io.modelcontextprotocol/tasks`，Beta，SEP-2663 Final）、Skills（`io.modelcontextprotocol/skills`，Beta，SEP-2640 Final）与官方路线图（2026-08-22 发布、2026-11-27 更新，页面标注 Last updated 2026-11-16；下版规范目标 2027-03-30，声明不承诺）。**已核对** = 官方页面明确；**待观察** = 尚无定论、仅路线图方向或未核对到。

| 消息 | 关键字段 | 语义 | MCP 目标绑定映射（核心 2026-07-28 / 官方扩展；核对状态） |
| --- | --- | --- | --- |
| `Event` | `event_id`、`source`、`schema_id` + `schema_version`、`cursor`、`dedup_key`、`priority`、`sensitivity`（S0–S3）、`occurred_at`、`payload`（脱敏或引用）、`trace_id` | 感知结果；进入 §9.1 漏斗；`cursor` 按源单调递增；`priority` 与 `sensitivity` 决定路由与背压 | **Events 扩展**（Beta）：`events/list` 发现事件类型（`inputSchema`、`payloadSchema`、`delivery`）；`events/poll`（轮询）/ `events/stream`（推送流）/ `events/subscribe`（webhook，HTTPS + Standard Webhooks HMAC + TTL）；事件 `{eventId, name, timestamp, data, cursor}`；`notifications/events/event`、`notifications/events/heartbeat`、`notifications/events/terminated`。**已核对**；`priority` / `sensitivity` / 跨源去重 / 信用背压属自定 profile（§4.2.5）。**待观察**：Events 仍为 Beta；路线图「channels + subscriptions」的最终核心原语形态未定。 |
| `Heartbeat` | `connection_id`、`timestamp`、`lag`、`queue_depth`、`last_cursor_by_source`、`status` | 健康、lag 与背压反馈 | **部分对应（Events 扩展）**：推送流 `events/stream` 用 `notifications/events/heartbeat`（带 cursor、协商 `heartbeatMs`）保活并推进游标（Beta，**已核对**）；核心 2026-07-28 已移除 `ping`，`subscriptions/listen` 无周期心跳、仅在优雅关闭时给结束结果；`lag` / `queue_depth` / 背压反馈无对应项，属自定 profile。**待观察**：SEP-3415 Open Question 6 提出 stream liveness 是否上移核心。 |
| `CapabilityManifestChanged` | `manifest_version`、`added / removed / changed`、`signature` | 能力 / 工具 / **skill 索引** / 事件源变化；星核刷新运行时注册与态势（§4.2.10） | **组合对应**：`server/discover` 返回协议版本 / 能力 / 身份（可缓存 `ttlMs`、`cacheScope`）；列表变更用 `subscriptions/listen`（`toolsListChanged` / `promptsListChanged` / `resourcesListChanged` / `resourceSubscriptions`）→ `notifications/*/list_changed`；Events 扩展加 `eventsListChanged` → `notifications/events/list_changed`；`skills/list` 可缓存、可按 TTL 刷新。**已核对**；无单一「清单变更」原语，触点 owner / SLA / 敏感度 / skill 绑定版本等字段由 profile 承载。**待观察**：Skills 扩展未规定 `list_changed` 通知，需轮询 / 按 TTL 刷新。 |
| `SkillSummary` | `skill_id`、`version`（请求指定的版本；缺省为当前版本，历史版本按需指定）、`summary`（适用场景、输入输出、副作用、绑定的 MCP server / 工具集）、`digest`、`touchpoint_signature` | 回答 `DescribeSkill`：指定版本的二级摘要（§4.2.10、§4A.5 L2）；历史版本用于审批恢复 / 审计重放（D39） | **Skills 扩展**（Beta）：`skills/list` 返回 `{uri, frontmatter, resources}`（`resources` 为逐文件 `uri` + `sha256` + `size` 的完整清单，或 `"dynamic"`）；`skills/get` 按 URI 返回单条 entry（可刷新、可读未列出 skill）；`skills/list` 带 `ttlMs` / `cacheScope`。**已核对**；L2 的适用场景 / 输入输出 / 副作用 / 绑定工具集 / 版本 / 触点签名不是标准字段（可放 `frontmatter` 扩展字段或 profile）；Skills 以 `(server identity, uri)` 为身份，无内建历史版本语义（D39 由 profile 承载）。**待观察**：Skills 仍为 Beta、destination not stated；`skills/get` 缓存字段在 overview 与 SEP 文本间不一致。 |
| `SkillDocument` | `skill_id`、`version`（指定版本；历史版本必须显式指定）、`content`（操作流程全文）、`tool_schemas[]`、`file_digests[]`、`touchpoint_signature` | 回答 `FetchSkill`：指定版本的三级全文与工具 schema（含历史版本，D39）；星核按数据对待、校验摘要与签名，任务级临时使用不持久留存（§4A.5 L3） | **Skills 扩展 + 核心 Resources**：`resources/read` 按需读取 `SKILL.md` 与支持文件（`skill://` URI；禁止预取；校验逐文件 SHA-256 与字节数、frontmatter 与 entry 一致）；`resources/directory/read` 可选（`directoryRead`）；工具 schema 由 `tools/list` 提供。**已核对**；`tools/list` 是否算 L3 强绑定包、历史版本按 `version` 拉取、触点签名、`expected_digest` 属自定 profile（D39）；Skills 明确 digest 只证一致性、不是信任边界，需本基线签名与 allowlist 补强。**待观察**：progressive discovery 尚无规范方法。 |
| `ApprovalRequest` | `approval_id`、`command_id`、`request_summary`、`risk`、`args_digest`、`expires_at` | 触点侧 PEP 需要人确认时上行（星核也可在下发前预判并直接挂起） | **MRTR 征询 / Tasks 输入请求**：核心 `tools/call`（及 `resources/read`、`prompts/get`）可返回 `resultType:"input_required"` + `inputRequests{ elicitation/create }`（`form` / `url`；`requestState` 须完整性保护），客户端重试并附 `inputResponses`；长任务用 Tasks：`tasks/get` 返回 `status:"input_required"` + `inputRequests`，客户端经 `tasks/update` 提交，`notifications/tasks` 可推完整状态。**已核对**；`approval_id` / `command_id` / `risk` / `args_digest` / `expires_at` / 审批票据与对账无对应项，属自定 profile（§4.2.7、§6、§7）；`notifications/progress` 不是审批原语，且 Tasks 明确不支持 progress / message 通知。**待观察**：agent 身份与委托（DPoP、WIF、ID-JAG、RFC 8693）仍是路线图方向。 |
| `Receipt` | `receipt_id`、`command_id`、`task_id`、`run_id`、`step_id`、`idempotency_key`、`decision`（`allowed / denied / needs_approval`）、`policy_version`、`args_digest`、`result_digest`、`side_effect`、`outcome`（`succeeded / failed / unknown`）、`started_at`、`finished_at`、`touchpoint_signature` | 命令执行结果；对账依据（§6.5） | **部分对应**：同步 `tools/call` → `CallToolResult`（`content` / `structuredContent` / `isError`）；长任务 `resultType:"task"` → `tasks/get` 返回 `completed` + `result` 或 `failed` + `error`，`notifications/tasks` 可推完整任务状态；`tasks/cancel` 协作式、只保证 ack。**已核对**；回执签名、`policy_version`、`args_digest` / `result_digest`、`idempotency_key`、`outcome:"unknown"` 与对账属自定 profile（§4.2.7、§6），不随 MCP 变化。**待观察**：路线图「Tool result shape」对 `tools/call` 返回形状的重设计。 |
| `Ack` | `acked_event_seq` / `acked_cursor`（可批量） | 确认收到下行消息（与 `Receipt` 分离：Ack 表示收到，Receipt 表示执行结果） | **部分对应**：Events 无独立 ack RPC——客户端持久化最新 `cursor`，下次 `events/poll` / 重连 `events/stream` / 刷新 `events/subscribe` 时回传；`subscriptions/listen` 首帧 `notifications/subscriptions/acknowledged`；`tasks/update` 以空结果确认；`notifications/events/heartbeat` 推进游标。**已核对**；持久 `acked_cursor` 水位、去重窗口、批量确认属自定 profile（§4.2.5）。**待观察**：Events 跨重连 / 跨订阅的确认语义是否足够承载基线水位。 |

#### 4.2.4 下行消息（星核 → 触点）（提议，P1；字段级 schema 待定）

> MCP 映射列口径与 §4.2.3 表前说明相同：只在 MCP 目标绑定下生效；**已核对** = 官方页面明确；**待观察** = 尚无定论、仅路线图方向或未核对到。

| 消息 | 关键字段 | 语义 | MCP 目标绑定映射（核心 2026-07-28 / 官方扩展；核对状态） |
| --- | --- | --- | --- |
| `Command` | `command_id`、`command_seq`、`intent_id`、`task_id`、`run_id`、`step_id`、`action`（`tool_call` / `read` / `write` / `reconcile` / `replay` / `cancel` / 其他）、`params`、`idempotency_key`、请求人令牌（`sub` = 请求人、`act` = 星核、`dept_id`、`scope`、受众 = 本触点）、`approval_credential`（可选）、`deadline`、`trace_id` | **工具调用只是 `Command` 的 `action = tool_call` 一种**；写操作必带幂等键；缺权限 / 缺审批由 PEP 拒绝（§4.2.7） | **`tools/call` 或 Tasks 扩展**：同步工具执行走 `tools/call`（`name` / `arguments` / `_meta`）；长任务由 server 决定返回 `CreateTaskResult`（`resultType:"task"` + `taskId`、`status`、`ttlMs`、`pollIntervalMs`），随后 `tasks/get` / `tasks/update` / `tasks/cancel`；支持 MRTR 在创建任务前同步征询。**已核对**；`Command` 的 `action` 分类、请求人令牌、`approval_credential`、`idempotency_key`、`command_seq`、`deadline`、`reconcile` / `replay` 无对应标准字段（MCP authorization 与路线图 agent 身份 / 委托是相邻机制，不等价）→ 自定 profile（§4.2.7、§7）。**待观察**：Tasks 仍为 Beta、拟并入核心，方法名与能力声明可能演进。 |
| `DescribeSkill` | `skill_id`、`version`（可选；缺省当前版本，历史版本按需指定）、`trace_id` | 拉取指定版本的二级摘要（适用场景、输入输出、副作用、绑定的 MCP server / 工具集）；选中候选后加载（§4A.5 L2）；审批恢复 / 审计重放可指定历史版本（D39） | **Skills 扩展**：`skills/get`（按 URI 取 entry、刷新、读取未列出 skill）与 `skills/list`（枚举目录）；entry = `frontmatter`（全部 YAML，含 `name` / `description` 与作者自定义字段）+ `resources` 清单（`uri` / SHA-256 / size）。**已核对**；适用场景 / 输入输出 / 副作用 / 绑定工具集 / 版本 / 触点签名为本基线 L2 字段，无标准对应（可放 `frontmatter` 扩展字段或 profile）。**待观察**：路线图 progressive discovery 仍在「starting」/ 实验性阶段，尚无方法；是否提供独立摘要原语未定。 |
| `FetchSkill` | `skill_id`、`version`（缺省当前版本；历史版本必须显式指定版本号）、`expected_digest`（可选）、`trace_id` | 拉取指定版本的三级全文与工具 schema（含逐文件摘要与签名）；真正执行前加载（§4A.5 L3）；审批恢复时按审批票据绑定的版本重新拉取并校验（§6.3、D39）；星核临时使用，不持久留存 | **Skills 扩展 + Resources**：`resources/read` 按需读取 `SKILL.md` 与支持文件（`skill://`；禁止预取；逐文件校验 SHA-256 与字节数、frontmatter 与 entry 一致）；`skills/get` 刷新 entry；可选 `resources/directory/read`；工具 schema 由 `tools/list` 提供。**已核对**；历史版本按 `version` 拉取（D39）、触点签名、`expected_digest` 为自定 profile；Skills 以 `(server, uri)` + manifest digest 为身份，无内建历史版本；规范明确 digest 只是同源一致性、不是信任边界。**待观察**：Skills 仍为 Beta、destination not stated。 |
| `Subscribe` / `Unsubscribe` | `subscription_id`、`source`、过滤条件、`cursor_start`、`priority`、`quota` | 订阅 / 取消订阅事件源；星核按 Trigger Policy 与配额下发 | **Events 扩展 + 核心订阅**：任意上游事件用 `events/list` 发现，`events/poll` / `events/stream` / `events/subscribe` 订阅（`name` + `arguments` + `cursor`）；取消：`events/unsubscribe`（webhook）/ 取消 `events/stream`（关闭连接或 `notifications/cancelled`）/ 停止 `events/poll`。核心 `subscriptions/listen` 只订阅 `toolsListChanged` / `promptsListChanged` / `resourcesListChanged` / `resourceSubscriptions`（扩展可加 `eventsListChanged`、`taskIds`），取消用关闭流或 `notifications/cancelled`。**已核对**；`priority` / `quota` / 本基线 `subscription_id` 持久身份与跨源游标属 profile。**待观察**：`events/subscribe` 重订阅 / 刷新与跨重启恢复依赖 TTL 与上游持久化。 |
| `TriggerPolicy` / `BudgetUpdate` | `policy_version`、触发条件、`budget`（tokens / cost / wall_time / wakeups）、`effective_at` | 把触发策略与预算下发到触点，供本地 L1 / L2 预筛与背压使用（§9.2、§9.3） | **部分对应**：Events 的 `inputSchema` / `arguments` 可表达行内过滤（如 `severity=P1`、`service=X`、`deduplicate_window_seconds`，SEP-3415 示例），但不含触发策略、唤醒配额、tokens / cost / wall_time 预算；这些属本基线漏斗与治理语义（§9.2、§9.3），MCP 无对应项 → 自定 profile。**待观察**：路线图 agentic messaging 的 composition review 是否统一事件过滤与触发策略未定。 |
| `Backpressure` / `RateLimit` | 窗口、最大速率、队列上限、信用额度、`retry_after`、动作（`slow / drop_low_priority / pause`） | 星核 → 触点的背压与限流信号（§9.4） | **MCP 路线图无对应项**：核心 2026-07-28 未定义应用层信用背压 / 限流原语；Events 扩展只有 `nextPollMs`（轮询节流建议）、订阅数限制（`ResourceExhausted`）与 webhook TTL，不等于本基线 `credit` 窗口与队列水位反馈 → 归入自定 profile「投递保证」（§4.2.5），不随 MCP 变化。**已核对**。 |
| `ApprovalDecision` | `approval_id`、`decision`（approved / rejected）、审批人、审批票据、`args_digest` | 对上行 `ApprovalRequest` 的答复；或星核侧审批完成后随新 `Command` 携带审批凭证 | **MRTR / Tasks 输入响应**：对 `input_required` 的 `inputRequests`，核心由客户端重试原请求并附 `inputResponses`（`elicitation/create` 结果 `accept` / `decline` / `cancel`，并回传 `requestState`）；Tasks 由 `tasks/update` 提交 `inputResponses`。**已核对**；审批票据、审批人身份与 `args_digest` 绑定、双人复核、审批不可由模型代签均为本基线 profile（§7、§10.4、§10.5）；MCP elicitation 只解决「向用户要输入」，不解决本基线审批语义。**待观察**：agent 身份与委托（DPoP、WIF、ID-JAG、RFC 8693）仍是路线图方向。 |
| `Ack` / `Ping` | `acked_cursor`、`acked_event_seq`、`server_time` | 确认上行事件（推进游标水位与清理）并保活 | **部分对应**：`subscriptions/listen` 首帧 `notifications/subscriptions/acknowledged`；Events 扩展用 cursor 回传与 `notifications/events/heartbeat` 保活（push 流）；`tasks/update` 空结果确认；核心 2026-07-28 已移除 `ping`，服务端无通用 `Ping`。**已核对**；`acked_cursor` 水位持久化、`server_time`、保活超时判定属自定 profile（§4.2.5）。**待观察**：stream liveness 是否上移核心（SEP-3415 Open Question 6）。 |
| `Cancel` | 目标 `command_id` / `task_id`、原因 | 取消长任务 / 命令；最终以回执与对账为准 | **Tasks + 核心取消**：任务取消 `tasks/cancel`（协作式，只保证 ack；可能仍到达非 `cancelled` 终态）；请求 / 流取消用 `notifications/cancelled` 或关闭流（`subscriptions/listen` / `events/stream`）；`events/unsubscribe` 终止 webhook。**已核对**；取消与 `Command` / 回执 / 对账的绑定（最终以 `Receipt` 与 §6.5 对账为准）为自定 profile。**待观察**：`tasks/cancel` 协作式语义不提供强取消保证，是否演进未定。 |

#### 4.2.5 游标、有序、去重、续传、背压与确认（已定原则；算法提议 P1；**投递保证为自定 profile，不随 MCP 变化，D40**）

> **MCP 边界（D40，自定 profile）**：本节的投递保证——游标续传、按源有序、去重、持久 ack 水位、重放窗口与信用背压——属于「**MCP 路线图无对应项，自定为 MCP 之上的 profile**」，在任何绑定下由本节定义，不随 MCP 变化。核对：Events 扩展（Beta，SEP-3415）已提供部分机制——opaque `cursor`、`eventId` 去重（限同一订阅）、同订阅内 poll / push 有序（webhook 为 best-effort，按 `timestamp` 排序）、可选重放与 `truncated` 缺口标记、push 流 `notifications/events/heartbeat`；但**不提供**信用背压、跨源合并、持久 ack 水位、重放窗口 / 容量与命令顺序；这些仍按本节由本基线补齐。

- **游标**：每 `(touchpoint_id, source)` 一条单调递增 `cursor`；星核持久化 `acked_cursor` 水位；触点持久化未确认事件队列；重连后在同一 gRPC 流上从此水位续传。
- **有序**：单源内严格有序（同一 gRPC 流按 `cursor` 顺序发送）；跨源由星核按优先级 / 时间 / 触发策略合并；命令按 `command_seq` 排序，乱序到达则拒绝或缓冲（〔待定：架构组〕）。
- **去重**：`dedup_key = H(source, entity_id, version 或 event_id)`；星核保留去重窗口〔待填：平台组〕；触点幂等表按 `idempotency_key` 防重复执行（§6.4）。
- **投递语义**：at-least-once；允许重复事件，不允许丢失已 Ack 事件；状态以星核 `acked_cursor` 为准。
- **背压**：信用 / 窗口（星核按消费能力通过 `Backpressure` / `RateLimit` 下发 credit，gRPC / HTTP/2 流控兜底）+ 水位；触点本地未确认队列有界；星核侧接收缓冲、事件日志与分发队列有界；星核按来源限流；超限按 §9.4 处理（暂停 / 丢弃低优先级 / 上报 lag / 熔断）。
- **确认两段**：`Ack`（收到）与 `Receipt`（执行结果）分离；`Ack` 驱动游标与清理，`Receipt` 驱动任务状态与对账。
- **重放**：触点按 `(source, cursor)` 持久化事件并可按游标范围重放（星核以下行 `Command` 的 `action = replay` 请求，保留期 / 容量〔待填：平台组〕）；星核收到事件后也写入自身事件日志，供内部多消费者重放（§4.2.6）；重放复用 `cursor` 与 `dedup_key`，幂等消费；星核不依赖"恰好一次"。

#### 4.2.6 物理传输：统一 gRPC 双向流（已定，D24；实现细节提议 P1；**当前绑定**，不随 MCP 目标绑定改变）

> **与 MCP 绑定的关系（D40）**：本节定义的是**当前绑定与首舱段唯一在线的传输**——南向现在只运行 gRPC 双向流（D24）；MCP 绑定（触点 = MCP server、星核 = MCP client，§4.2.8）是同一套语义的目标绑定，待 MCP 原语成熟并满足 §12.2 Q22 触发条件后**整体切换**，不并行运行第二套在线传输，不改变协议语义与三块 profile。

**决定**：南向当前只有一种传输——**gRPC 双向流**。命令、回执、事件、心跳、审批、订阅 / 取消订阅、触发策略与预算、背压 / 限流、确认全部走同一条常驻 gRPC 双向流；**不设第二套传输，也不引入外部消息中间件**。

**理由**：

- **低延迟、强类型、点对点可靠**：gRPC 双向流提供 HTTP/2 多路复用、mTLS、内建流控、protobuf 强类型与 Go 一等支持；命令、回执与事件共用一条流，命令低延迟直达，事件流式上行。
- **与连接对象和请求人令牌绑定**：每条流对应一个连接对象（`connection_id` + mTLS 工作负载身份），下行 `Command` 携带请求人令牌与审批凭证；传输身份、权限与审计天然对齐。
- **单流按源有序**：同一 `(touchpoint_id, source)` 的事件在同一流内按 `cursor` 单调发送；`Ack` / `acked_cursor`、断线续传、去重只有一套语义，不会出现跨传输的位点 / 顺序 / 背压分裂。
- **运维面只维护一种传输**：不再为此运维一套消息中间件；代价是削峰、重放与多消费者由协议自身和星核承担（见下）。

**协议自承载能力（削峰、重放、多消费者由协议与星核承担，不依赖外部消息中间件）**：

1. **削峰（峰值缓冲）**：
   - **信用背压**：星核按消费能力通过 `Backpressure` / `RateLimit` 下发 credit 窗口（可发送事件数 / 字节），触点只在 credit 内上行 `Event`；gRPC / HTTP/2 流控作为传输层兜底。
   - **触点本地未确认队列**：按 `(source, priority)` 分级、有界、持久化；credit 用尽时留在本地；队列满时合并或丢弃可重建的低优先级事件，保留高优先级并上报 `lag` / `queue_depth`（§9.4）。
   - **星核侧接收缓冲与分发队列**：每连接 / 每来源有界；消费变慢 → 减少 credit → 反压回触点，不把压力放进无界内存。
2. **重放（游标重放）**：
   - **触点事件日志**：触点按 `(source, cursor)` 持久化已产生事件至保留期 / 容量上限〔待填：平台组〕；星核以下行 `Command`（`action = replay`，携带 `source` / `from_cursor` / `to_cursor`）请求重放；`Ack` 之后仍保留一段重放窗口。
   - **星核事件日志**：星核收到事件后按 `(source, cursor)` 持久化（保留期〔待填：平台组 + 安全〕）；离线回放、评测重算、审计追溯从星核日志读取，不回压触点。
   - **幂等重放**：重放与实时流复用同一 `cursor` 与 `dedup_key`，星核按去重窗口丢弃重复；重放不推进（或按 P1 单独维护）`acked_cursor` 水位。
3. **多消费者（漏斗、审计、离线回放）**：
   - 触点的唯一订阅者是星核（单收件人）；星核收到事件后写入事件日志，再由**星核侧分发器**按消费者游标 fan-out：
     - `consumer_situation`：更新态势层（§3.3）；
     - `consumer_funnel`：执行 L0–L3 漏斗与 Trigger Policy（§9.1）；
     - `consumer_audit`：按审计要求落库 / 转发 SIEM（§11.3）；
     - `consumer_replay`：离线回放、评测与回归（按保留期读取历史日志）。
   - 每个消费者独立维护 `consumer_cursor`，互不阻塞；分发为 at-least-once + 幂等；单个消费者滞后不影响其他消费者，也不直接改变触点的 credit（除非整体积压触发限流）。
   - 新增消费者只是新增星核侧消费者与游标，不需要触点增加连接或订阅。
4. **高吞吐源在触点侧先处理**：日志、高频指标等事件量特别大的源，不得原样灌入星核；触点在本地先聚合、过滤、降采样或批量，只上行业务需要的事件 / 摘要（规则见 §9.1，事件量预估与触点侧处理能力写入能力清单）。

**容量与实现（提议 P1）**：单条 gRPC 流达到吞吐上限时，可在同一连接对象下开多条同构 gRPC 流（按 `source` 分片，仍属同一 `connection_id`、同一游标与回执体系），或对高吞吐触点独立建连；不引入第二类传输。credit、队列上限、事件日志容量 / 保留期数值见 §12.1。

#### 4.2.7 请求人上下文、PEP 与回执安全（已定原则；**签名回执与对账为自定 profile，不随 MCP 变化，D40**）

> **MCP 边界（D40，自定 profile）**：请求人上下文、PEP、审批票据与 `args_digest` 绑定、签名回执与对账属于「**MCP 路线图无对应项，自定为 MCP 之上的 profile**」，在任何绑定下由本节与 §6 定义，不随 MCP 变化。MCP 有 OAuth 授权框架、MRTR 征询（`elicitation/create`）与 Tasks 的输入 / 结果形状，路线图也把 agent 身份与委托（DPoP、WIF、ID-JAG、RFC 8693）列为优先方向，但这些均不提供本节的 `sub` / `act` 请求人上下文、分级指挥、PEP 本地复核、签名回执与对账；`tools/call` / Tasks 的返回不替代 `Receipt`。

- 下行 `Command` 令牌：`sub` = 请求人、`act` = 星核、`dept_id`、`scope` = 请求人权限子集、受众 = 目标触点、短 TTL、逐任务签发；随消息带请求人上下文与敏感度上限；**不得把请求人 / 部门 / 权限作为模型可编造的参数直接信任**。
- 共享触点按 `(dept_id, principal)` 查授权表与凭证映射，禁止跨部门复用凭证；无请求人上下文或令牌校验失败 fail-closed 并审计。
- PEP 在触点本地：验令牌、限流、数据分类检查、脱敏、审批要求检查、参数校验；`needs_approval` 返回审批票据，星核把 TaskRun 置 `waiting_approval`（§6.3），批准后携带审批凭证重发 `Command`，触点校验票据与 `args_digest` 一致才执行。
- `denied` 与 `failed` 都算 `Receipt`；无回执 / 超时 / 签名不合法进入 `reconciling`（§6.5），不得当成成功或失败。
- 触点对 `Receipt` 签名；星核验证签名、`args_digest`、`result_digest` 与任务绑定关系。

#### 4.2.8 MCP 的定位：工具层标准接口 + 南向一等目标绑定（已定，D31、D40）

**立场（2026-12-25 调整，D40）**：

- **MCP 是工具层标准接口**：星核自身不加任何系统级工具，要用的工具全部 MCP 化；MCP 承担工具描述、参数 schema、调用与返回，并在目标形态下承载事件、命令与回执、三级披露。
- **南向当前实现是 gRPC 双向流**：当前与首舱段仍走 Touchpoint Protocol 的 gRPC 双向流（D24、D25），不依赖 MCP 路线图的交付时间，首个舱段不等它。
- **同时把「触点 = MCP server、星核 = MCP client」作为一等目标形态**：MCP 的服务器主动事件、Tasks、渐进式披露落地后，事件、命令与回执、三级披露**优先经 MCP 原语承载**。
- **同一套自定语义、两种绑定（gRPC 双向流 / MCP），不是两套语义**：Touchpoint Protocol 定义消息、状态、游标、回执、PEP 与治理语义；gRPC 与 MCP 只是承载（binding），逐条映射见 §4.2.3、§4.2.4。任一时刻只有一个绑定在线——当前 / 首舱段是 gRPC；MCP 绑定在原语成熟并满足切换触发条件（§12.2 Q22）后整体替换，不并行运行。
- **不依赖 MCP 路线图的交付时间**：路线图自己声明反映当前思路而非承诺；下一版规范目标 2027-03-30（2026-08-22 发布、2026-11-27 更新），不在关键路径上。

**已核对的官方现状（2026-12-25 核对）**：

| 能力 | 官方状态与可用原语 | 对目标绑定的意义 | 成熟度 / 待观察 |
| --- | --- | --- | --- |
| 核心 2026-07-28 | 无状态核心：`server/discover`；`tools/list` / `tools/call`；`resources/read`；`subscriptions/listen`（tools / prompts / resources 列表与资源更新）；MRTR `resultType:"input_required"` + `elicitation/create`（form / url）；`notifications/progress`；移除 `initialize` / 会话 / `ping` / SSE 续传 | 承接工具调用、资源读取、征询与基础订阅 | 已发布稳定规范（2026-07-28） |
| 扩展框架 | `io.modelcontextprotocol/*` 官方扩展，`_meta` 的 `clientCapabilities` 与 `server/discover` 协商，显式 opt-in；Experimental → Beta → Stable 或并入核心 | 目标绑定的扩展能力按协商启用，不默认假设对端支持 | 已正式化（2026-07-28 起）；扩展生态早期 |
| Events（服务器主动事件） | 官方扩展 `io.modelcontextprotocol/events`，Beta，SEP-3415 Final；需 2026-07-28+：`events/list`、`events/poll`、`events/stream`、`events/subscribe`（webhook，HTTPS + Standard Webhooks HMAC + TTL）、`events/unsubscribe`、`notifications/events/*`（event / heartbeat / terminated / list_changed）；事件 `{eventId, name, timestamp, data, cursor}`；opaque cursor、`eventId` 去重、可选重放、`truncated` | 对应目标绑定下的 `Event`、`Subscribe` / `Unsubscribe`、推送流保活；路线图称 channels + subscriptions（含 webhook） | 已是 Beta 扩展；路线图继续做 composition review 与融入核心；客户端矩阵显示支持仍稀疏；**待观察** |
| Tasks（长时命令与回执） | 官方扩展 `io.modelcontextprotocol/tasks`，Beta（destination: Core，拟并入核心），SEP-2663 Final：`tools/call` 返回 `resultType:"task"`（`CreateTaskResult`），`tasks/get`、`tasks/update`、`tasks/cancel`；`notifications/tasks` 经 `subscriptions/listen`（`taskIds`）；状态 `working / input_required / completed / failed / cancelled`；`inputRequests` / `inputResponses`；取消协作式 | 对应目标绑定下的长时 `Command` / `Receipt` / 审批输入 / `Cancel`；同步工具调用走 `tools/call` | 已是 Beta 扩展，路线图继续推进并入核心；**待观察** |
| Skills（三级披露 / skill 包） | 官方扩展 `io.modelcontextprotocol/skills`，Beta，SEP-2640 Final：`skills/list`、`skills/get`、`resources/read`（`skill://` + 支持文件）、可选 `resources/directory/read`；entry = `frontmatter`（原样 YAML）+ `resources[]`（SHA-256 + size 的完整清单，或 `"dynamic"`）；按需读取、禁止预取；`ttlMs` / `cacheScope` 缓存 | 对应目标绑定下的 L1 / L2 / L3：`skills/list` / `skills/get` 对应索引与摘要，`resources/read` 对应全文与支持文件 | 已是 Beta 扩展，无内建版本 / 历史版本 / 触点签名；**待观察** |
| 渐进式披露（progressive discovery） | 路线图（2026-11-27 更新）列为优先方向：「starting a dedicated effort … define what an experimental server-side discovery mechanism would look like」；尚无规范方法 | 对应三级披露的 L1 / L2 按需发现；目前由 Skills 扩展 + 本基线 `DescribeSkill` / `FetchSkill` 语义承载 | 仅路线图方向，**待观察** |
| Agent 身份与委托 | 路线图优先方向：DPoP、Workload Identity Federation（SEP-1933）、ID-JAG、RFC 8693 token exchange；核心已有 OAuth 2.1 加固 | 与指挥权相邻（身份 / 授权），但不提供本基线的请求人上下文 + PEP + 分级指挥 + 急停 / 手动接管 | 路线图方向，**待观察** |
| Agentic messaging 组合性 | 路线图 Tasks & Events WG 做 composition review（Tasks、`subscriptions/listen`、progress 的生命周期 / 取消 / 错误面统一）；非新方法名 | 影响 `Event` / `Receipt` / 心跳映射的长期稳定性 | 仅路线图方向，**待观察** |

**目标绑定映射总览**：事件 → Events 扩展（`events/poll` / `events/stream` / `events/subscribe`）；命令与回执 → 同步 `tools/call`、长时 Tasks（`tasks/get` / `tasks/update` / `tasks/cancel`）；三级披露 → `skills/list` / `skills/get` + `resources/read` + `tools/list`；审批请求 / 决定 → MRTR `elicitation/create` + `inputResponses`，或 Tasks `input_required` + `tasks/update`；心跳 → Events push 流 `notifications/events/heartbeat`（Beta，待观察是否上移核心）；能力发现 → `server/discover` + `subscriptions/listen` 的 list_changed 族。逐条映射与「待观察」标注见 §4.2.3、§4.2.4。

**三块 MCP 路线图无对应项，自定为 MCP 之上的 profile（任何绑定下都由本基线定义，不随 MCP 变化）**：

| profile 块 | 内容 | 章节 | MCP 对照 | 不变性 |
| --- | --- | --- | --- | --- |
| 投递保证 | 每源单调游标、持久 `acked_cursor`、按源有序、`dedup_key` 去重、信用背压、重放窗口与多消费者 | §4.2.5、§4.2.6 | **MCP 路线图无对应项（整体）**；Events 扩展 Beta 已提供部分原语（opaque cursor、`eventId` 去重、订阅内顺序、可选重放 / `truncated`、push heartbeat），但无信用背压、无持久 ack 水位、无跨源合并、重放按事件类型可选 | 在任何绑定下由本基线定义，不随 MCP 变化；MCP 绑定只复用其原语并补齐差额 |
| 签名回执与对账 | 回执签名、`policy_version`、`args_digest` / `result_digest`、`idempotency_key` 绑定、`outcome:"unknown"` 与 §6.5 对账 / 补偿 | §4.2.7、§6 | **MCP 路线图无对应项**；MCP 仅有 `CallToolResult` 与 Tasks 终态 `result` / `error`，无签名、幂等键、审批票据绑定与对账协议 | 同上 |
| 指挥权 | 请求人上下文（`sub` / `act`）、PEP 本地复核、分级指挥、数据敏感度、审批票据、双人复核、急停与手动接管 | §7、§10.5 | **MCP 路线图无对应项**；MCP 有 OAuth 授权框架，路线图把 agent 身份与委托列为优先方向（DPoP、WIF、ID-JAG、RFC 8693），但无 PEP / 分级指挥 / 急停 / 手动接管 | 同上 |

补充约束：

- **绑定只改承载，不改语义**：MCP 的 `tools/call` / Tasks 返回不改变本基线 `Command` / `Receipt` 的语义与对账；Events 的 cursor / `eventId` 映射到本基线游标 / 去重字段，但水位、背压与补齐指标由本基线定义；Skills 的 manifest / digest 映射到 L2 / L3 字段，但版本、历史版本（D39）与触点签名由本基线 profile 定义。
- **当前实现与兼容**：既有 MCP server 由触点内的 MCP 工具层直接接入；非 MCP 系统协议（OpenAPI、DB、MQ、CLI、UI 自动化、人工指令 G5）在触点内映射为 MCP 工具；工具调用经触点本地复核后由触点执行（§4A.5 第 9 条）。旧 MCP（2025-11-25 及以前）经触点适配器 / 网关桥接；当前 gRPC 绑定下星核不直接消费 MCP 协议；MCP 绑定下星核通过运行时的 MCP client 连接触点 MCP server，模型仍不持凭证、不直连 MCP。
- **路线图不阻塞交付**：MCP 原语没落地时按当前 gRPC 绑定推进；MCP 规范 / 扩展每次发布后按 Q5 复核，切换条件按 Q22、profile 承载方式按 Q23〔均由用户 / 架构组另定〕。MCP 核心 2026-07-28 为无状态请求 / 响应，且已移除 `ping` 与 SSE 续传，事件与任务仍为 Beta 扩展——不能把目标绑定当作已具备常驻通道全部保证，这正是三块 profile 存在的原因。

#### 4.2.9 协议版本与兼容（已定：原则；细节提议 P1）

- 协议名：Touchpoint Protocol v1（暂名，最终命名〔待定：架构组〕）；版本协商在连接建立时完成；能力清单声明支持的版本；不兼容拒绝（fail-closed）。
- 新增字段向后兼容；破坏性变更升版本；多版本连接可并存，由星核按连接路由。
- 与 MCP 的兼容：Touchpoint Protocol 语义版本与绑定版本分离；当前 gRPC 绑定不携带 MCP 版本。MCP 绑定下，MCP 版本与扩展（2026-07-28 核心；Events / Tasks / Skills 等 Beta 扩展按能力协商 opt-in；旧版经网关桥接）在 MCP 绑定适配层 / 触点 MCP 层协商与处理，不改变语义与三块自定 profile（§4.2.8、D40）。

#### 4.2.10 能力清单（CapabilityManifest）与 Skill 包远程加载（已定；字段级 schema 提议 P1）

**能力清单（CapabilityManifest）**必须包含：触点身份与 scope、协议版本、**工具清单与契约字段**（工具描述、参数类型 / 输入输出 schema、副作用类别：只读 / 可逆写 / 不可逆写、权限、敏感度、幂等、回滚方式）、**skill 索引**（`skill_id`、名称、一句话用途、归属系统、权限与敏感度、绑定的 MCP server / 工具集版本）、事件源与事件 schema、连接方式、SLA。清单变更经上行 `CapabilityManifestChanged` 通知（§4.2.3）。

**注册校验（已定，D35）**：星核在触点注册时校验上述契约；缺项按最严处理（不可逆写、强制审批）；不合格不注册（§4A.5 第 5 条）。校验通过只进入**运行时注册**（内存 / Redis，易失；触点是唯一事实来源），不落星核持久目录（§4A.5 第 3 条）。

**渐进式披露与远程拉取（已定，D34）**：

- L1 索引：随能力清单登记，常驻运行时注册（仅当前版本索引）。
- L2 摘要：下行 `DescribeSkill` → 上行 `SkillSummary`（§4.2.3、§4.2.4）。
- L3 全文与工具 schema：下行 `FetchSkill` → 上行 `SkillDocument`；星核校验逐文件摘要与签名，按数据对待，任务级临时使用，不持久留存。
- 加载前先按事件来源或用户意图从运行时注册选候选，受上下文预算约束（§9.3）。
- **MCP 目标绑定下的对应（D40，核对见 §4.2.8）**：L1 索引 → `server/discover` 能力声明 + `skills/list` 的 `frontmatter`（name / description）；L2 摘要 → `skills/get` 返回的 `frontmatter` + `resources` 清单（`uri` / SHA-256 / size）；L3 全文与工具 schema → `resources/read`（`SKILL.md` 与支持文件，逐文件校验）+ `tools/list`。字段级差异（版本 / 历史版本 / 触点签名 / 适用场景等）仍由本基线 profile 承载；逐条映射与待观察项见 §4.2.3、§4.2.4。

**历史版本（已定，D39）**：触点保留它发布的 skill 包历史版本；星核的运行时注册只存当前版本的索引，历史版本在需要时凭版本号向触点远程拉取（`DescribeSkill` / `FetchSkill` 带 `version`）；触点仍是唯一事实来源，星核不替触点保存历史版本。保留期须覆盖审批挂起和审计重放所需的时间窗，具体数值〔待填：平台组 + 安全〕。

**冷启动窗口（已定，D33）**：星核重启后运行时注册为空，等待触点重连并按状态机重新注册（§4.2.2 `registering → active`）；期间事件进入缓冲，不做决策、不下发命令。

### 4.3 北向：中枢接入协议（双向；员工 ↔ 星核；客户端为感官输入）（已定：双向统一入口与客户端兼容适配层；提议：消息集与适配映射 P2）

- **统一入口**：只有一个星核；员工通过内部 AI 客户端（IM / Web / 桌面 / CLI / 语音）对星核说话；客户端是星核的**感官输入**（客户端触点，§3.1），不是独立 agent，不持有业务权限，不做决策。
- **双向消息（提议，P2）**：

| 方向 | 消息 | 关键内容 |
| --- | --- | --- |
| 客户端 → 中枢 | 意图（Intent） | 文本 / 语音 / 文件 / 结构化请求、会话与上下文引用、请求人身份（IdP 令牌） |
| 客户端 → 中枢 | 用户侧感官输入 | 对澄清的回答、选定对象 / 页面上下文、上传附件、接管请求（§10.5） |
| 客户端 → 中枢 | 审批决定 | 批准 / 拒绝 / 补充信息；绑定 `approval_id` 与 `args_digest`；由宿主渲染确认 |
| 中枢 → 客户端 | 进度（Progress） | 任务状态、步骤、流式输出、预计完成 / 受阻原因 |
| 中枢 → 客户端 | 审批请求（ApprovalRequest） | 风险摘要、参数摘要、影响范围、回滚 / 补偿能力、超时策略 |
| 中枢 → 客户端 | 主动告知（Proactive Notice） | 由 Trigger Policy / 态势异常 / 记忆产生的建议、告警、待办；受主动性档位与预算约束（§9.6） |
| 中枢 → 客户端 | 感知订阅推送（Subscription Push） | 用户订阅的态势 / 异常 / 任务变更；按权限与敏感度裁剪 |

- **A2A 可作为接入协议的一部分**：单中枢 Agent Card（`/.well-known/agent-card.json` 或内部注册表托管）；`SendMessage` / `SendStreamingMessage` / `GetTask` / `ListTasks`；JSON-RPC over HTTP + SSE 流式；长任务 push notification 或轮询；任务状态映射见下表。主动告知与感知订阅推送由客户端适配层按客户端能力选择推送或拉取（§4.3.1）。
- **不按部门拆 agent**：不发布 N 个部门 agent；如有多入口，都是同一星核的客户端前端。**其他内部 agent** 作为被连接系统经触点（南向）接入，不与星核构成对等群或联邦（回归条件见 §1.3）。
- **Task 状态映射（A2A 兼容时）**：

| 星核 Task 状态 | A2A TaskState | 说明 |
| --- | --- | --- |
| received / planning / running | submitted / working | `planning` 不单独对外暴露，统一显示为 working |
| waiting_input | input-required | 缺少必要输入或需要澄清 |
| waiting_approval | input-required | 以 metadata / Part 携带审批票据摘要；`auth-required` 只用于认证缺失，不用于业务审批 |
| succeeded | completed | Artifacts 附结果、引用、`manifest_hash` 与 `audit_receipt`；超出请求人权限时附 `recommendation` 与 `required_authority` |
| failed | failed | 带结构化错误码与原因 |
| canceled | canceled | 请求人取消或急停取消 |
| rejected | rejected | 入口或 PEP 策略拒绝 |

- **请求人身份与授权**：公司 IdP（OIDC / OAuth 2.1）；请求人令牌传入后，星核用 RFC 8693 换成 `sub` = 请求人、`act` = 星核、`dept_id`、`scope` = 请求人权限子集的短时下行令牌（§4.2.7、§7.1）。权限内只读可自动；权限内写默认人工确认；高危 / 不可逆强制确认 + 双人；超出权限不执行，只返回建议 / 转交对象。
- **客户端安全**：服务端从 IdP 令牌重建身份、部门与权限，不信任客户端声明的角色 / 部门；客户端只转发输入与呈现结果，不构造系统命令或工具参数；审批确认由宿主渲染并绑定票据与 `args_digest`（§10.4）。
- **前端可选**：若内部前端需要 token 级事件流，可加现成的 AG-UI 适配层（不定义新协议，〔待定：前端组〕）。
- 原 v2 的"多 agent / 部门助手经 A2A 接入"语义废止；A2A 多 agent 互联 / 联邦不进本版。

#### 4.3.1 客户端适配层与能力降级（已定：必须兼容与降级原则，D26；形态映射细节提议 P2）

**理由**：用户无法预知接入方使用什么客户端，北向不能绑定单一客户端形态。在 §4.3 自定双向语义之下提供**客户端适配层**，把同一套语义映射到不同客户端形态；适配层只改变呈现与交互方式，不改变语义。

| 客户端形态 | 常见能力 | 适配方式 | 能力不足时的降级 |
| --- | --- | --- | --- |
| IM 机器人（飞书 / 钉钉 / Slack / Teams 等） | 文本、卡片 / 按钮、会话；流式弱、长连接受限、富媒体有限 | 意图与审批用交互卡片按钮；进度用消息编辑或分段更新；主动告知 / 订阅推送走 IM 消息 | 不支持流式 → 分段消息或完成时一次返回 + 进度摘要；审批 → 卡片按钮（批准 / 拒绝 / 补充），无卡片时优先带外审批链接，或受限文本指令 + 服务端校验；富媒体 → 链接 / 文件 / 文本摘要 |
| Web 与桌面端 | 流式输出、富 UI、文件上传、宿主渲染审批 | WebSocket / SSE 流式；结构化审批卡片绑定 `approval_id` + `args_digest`；订阅推送 | 无流式 → 轮询进度或完成通知；无审批 UI → 带外审批链接；富媒体 → 原生渲染或链接 |
| IDE 或命令行（CLI） | 纯文本 / 终端、管道、文件；无图形审批界面 | 意图 / 进度文本流；审批用终端交互或带外审批链接 | 不支持流式 → 行缓冲输出；审批 → TTY 交互（需确认请求人身份）或带外审批链接 + 审批票据；富媒体 → 文本 / 本地路径 / URL |
| 已有内部 agent 平台 | 可能只支持 A2A / MCP 等标准接口、任务式异步、自有流式 | 经 A2A（单中枢 Agent Card）或平台适配器接入；任务式映射 | 不支持流式 → `GetTask` 轮询或任务回调；审批 → `input-required` + 审批票据或带外审批链接；富媒体 → Artifact 链接 |

**降级原则（已定）**：

1. **语义不降级**：请求人身份与权限、审批票据与 `args_digest` 绑定、敏感度裁剪、写操作默认审批在任何客户端形态下都成立；客户端只决定呈现与交互方式。
2. **能力协商**：客户端接入时声明能力（流式、审批 UI、富媒体、推送 / 拉取、最大消息尺寸、是否异步）；未声明按最低能力处理。
3. **审批不可用自由文本绕过**：无卡片 / 无 UI 时，审批必须绑定 `approval_id` + `args_digest` 并由服务端核验请求人身份与权限；无法安全确认时降级为"带外审批链接"（由具备审批 UI 的宿主页面渲染确认），不执行。
4. **主动告知与订阅推送**：无推送能力的客户端降级为拉取（下次会话摘要 / 轮询），订阅 ID、权限与敏感度裁剪与推送一致。
5. **降级可审计**：每次降级（流式 → 一次性、富媒体 → 链接、推送 → 拉取等）写入审计 metadata，便于排障与评测。

### 4.4 分阶段兼容：原生优先（已定，D25）

> **与 D40 的关系**：D25 的「原生协议优先、首舱段不等」不变；本节「MCP 只做工具层、不作为并行传输 / 感知协议」限定为**当前阶段与首舱段**。MCP 绑定是同一套语义的一等目标形态（§4.2.8、D40），原语成熟并按 Q22 触发后整体切换，不并行。

- **决定**：**原生协议优先**。首舱段直接验证原生 Touchpoint Protocol 双向通道（事件上行 + 命令下行 + 回执 + 背压 + 游标续传）；既有 MCP server 只经触点内的 MCP 工具层接入，**当前阶段 MCP 不作为并行传输 / 感知协议**（§4.2.8、§4A.5、D25、D40）。
- **理由**：
  1. 双向通信与事件触发是中枢核心（D4）；MCP 的目标绑定原语（Events / Tasks / Skills）目前仍是 Beta 扩展，渐进式发现尚无规范方法；核心 2026-07-28 走无状态请求 / 响应并移除了 `ping` 与 SSE 续传，尚不能覆盖常驻通道、游标续传与信用背压的全部语义；首舱段先把原生 Touchpoint Protocol 跑通，MCP 绑定待原语成熟并按 Q22 触发条件切换（§4.2.8、D40）。
  2. 避免"双主协议"：若首舱段同时把 MCP 当主协议，核心通道语义会被工具层 / 扩展的当前形态反向决定，重复 v2 把事件通道降为 MCP 临时扩展的问题；目标绑定是以后整体替换，不并行运行两种绑定。
  3. 既有 MCP server 仍可经触点 MCP 工具层接入，兼容性不受影响；MCP 既是工具层标准接口，也是目标绑定（D31、D40），其演进不阻塞首舱段。
- **范围**：原生 Touchpoint Protocol 是当前唯一南向主协议与首舱段绑定；触点的 MCP 工具层（含既有 MCP server 接入）长期保留（版本策略见 D12、§4.2.8、§4.2.9）；MCP 目标绑定见 §4.2.8 / D40，切换条件见 Q22；是否再支持其他适配器（如纯 OpenAPI 直连）按舱段需要决定，不影响主协议。

---

## 4A. 星核的进程结构与推理层（已定：D27–D39）

### 4A.1 设计原则：大脑就是大脑（已定，D27）

**星核只做推理（理解、判断、决定），不持有任何系统的操作知识、工具和操作流程。星核里其余部分只能是护栏（权限、预算、审批）、调度和支撑它们的数据管道。**

这里说的是如何操作系统的流程与手段；关于系统的事实性知识（状态、含义、关系）属于感知与记忆，不受这条限制。

写星核侧任何设计时用这条自检：

1. 这段逻辑是在做推理，还是护栏、调度或支撑它们的数据管道？后者归 §4A.4 的五组确定性程序，不得塞进推理提示。
2. 是否引入了系统操作知识、工具实现、操作流程（Skill）或系统凭证？有则移到触点侧的 skill 包与 MCP 工具（§4A.5）。
3. 是否让模型绕过治理（权限、预算、审批）？有则改由治理组在调用链路中强制校验（§4A.5 第 7、9 条）。

### 4A.2 进程结构：逻辑一个心智，物理一组进程池（已定，D28）

星核在逻辑上是一个心智，在物理上是一组分工不同的进程池，**状态全部外置**：

| 进程池 / 存储 | 是否有状态 | 职责 | 对应既有条文 |
| --- | --- | --- | --- |
| 接入层 | 无状态网关 | 终结触点的 gRPC 长连接；负责 mTLS、心跳、帧解析、背压信用 | §4.2.2、§4.2.6 |
| 事件与漏斗池 | 无状态 worker，按事件源分区 | 规范化、去重、落事件日志；跑漏斗前几级纯规则；原始大数据不进星核（触点侧处理，只上行摘要和引用） | §4.2.5、§4.2.6、§9.1 |
| 推理 agent 池 | 无状态推理进程 | 一次运行 = 一个决策单元：输入装配好的上下文包，输出结构化决策（§4A.3） | §4A.3、§4A.5 |
| 任务执行池 | 任务状态在持久工作流 | 每个任务是一条持久工作流，worker 池执行，可重试、可接管 | §6.1–6.6（Temporal） |
| 态势与记忆 | **存储，不是进程** | 态势层与记忆的存储，由 §4A.4 第五组程序经接口读写 | §3.3、§3.4 |

- 状态全部外置：连接对象与游标水位、事件日志、任务状态机（Temporal）、Context Manifest、态势、记忆、审计都在进程之外，进程可任意重启 / 替换。
- 推理池不直接访问存储；它只通过 §4A.4 的五组确定性程序接口读写。
- 接入层不做业务判断；事件与漏斗池不调用模型做决策；任务执行池只跑持久工作流与活动。

### 4A.3 推理 agent 池（已定，D29）

推理 agent 池是**无状态推理进程**，遵守三条约束：

1. **一次运行 = 一个决策单元**：输入是装配好的**上下文包**（态势快照、记忆、任务状态、权限与预算），输出是**结构化决策**（意图、计划、命令草案、建议），不是自由文本。
2. **任务不随进程丢失**：任务跨多次模型调用时，进程换了也不丢——任务状态机在持久工作流里（§6.6 Temporal），推理进程只是工作流调用的一个活动（Activity）。
3. **决策留痕由程序记录**：输入快照、模型与档位、输出、耗时、成本由程序写入审计 / Context Manifest（§11.3），不靠进程记忆。

**并行与一致性**：

- 同一对象（同一台机器、同一张工单）的决策**串行**；不同对象**并行**（对象锁由编排组维护，§4A.4）。
- 决策前取态势版本，提交时校验（版本变化则拒绝或重新装配，§4A.4 第五组）。
- 每次唤醒受配额与预算约束（§9.3、§9.4）。

**模型入口**：统一走 **anspire**；推理进程不持有模型配置——档位、预算和成本上限由调度器（编排组）按任务下发。

### 4A.4 确定性程序：五组（已定，D30）

星核里的确定性程序按职责分五组；**推理池只通过接口调用这五组，不直接碰存储**：

| 组 | 职责 | 与业务的关系 |
| --- | --- | --- |
| 1. 管道 | 接入、解析、规范化、去重、按源排序、事件日志、游标续传 | 与业务无关，可先定 |
| 2. 过滤与关联 | 规则、阈值、聚合窗口、风暴抑制、同源或拓扑关联、已知问题匹配；产出候选事件和置信度 | **规则依赖首个舱段的事件类型**（§12.2 Q20） |
| 3. 治理 | 身份权限、敏感度裁剪、预算配额、审批校验；**所有动作的必经关口，模型绕不过** | 与业务无关，可先定 |
| 4. 编排 | 任务状态机、重试、对账、调度与对象锁、决策留痕 | 与业务无关，可先定 |
| 5. 态势与记忆 | 态势与记忆的读写、检索、版本 | 业务相关部分随舱段扩展 |

- 管道、治理、编排与业务无关，可以先定；过滤与关联的规则要按首个舱段的事件类型再定（Q20）。
- 治理是关口，不是工具：权限、预算、审批校验由第 3 组强制执行，不提供给模型"是否调用"的选项（§4A.5 第 7 条）。

### 4A.5 模型如何使用工具与 Skill（已定，D31–D39）

**1. 工具全部 MCP 化，MCP 是工具层标准接口与南向目标绑定（D31、D40）**

- 星核自身不加任何系统级工具；要用的工具全部 MCP 化。
- MCP 是工具层标准接口，同时是南向的一等目标形态（触点 = MCP server、星核 = MCP client）：MCP 的服务器主动事件、Tasks、渐进式披露落地后，事件、命令与回执、三级披露优先经 MCP 原语承载；不依赖路线图交付时间，首个舱段不等它（§4.2.8）。
- 当前南向实现仍是 Touchpoint Protocol 的 gRPC 双向流绑定（§4.2.1–§4.2.6、D24）；这是**同一套自定语义、两种绑定**，不是两套语义；任一时刻只有一个绑定在线。
- 既有 MCP server 由触点内的 MCP 工具层直接接入；非 MCP 系统协议在触点内映射为 MCP 工具（§4.2.8、§5.1）。
- 投递保证（§4.2.5）、签名回执与对账（§4.2.7、§6）、指挥权（§7、§10.5）三块 MCP 路线图无对应项，自定为 MCP 之上的 profile，在任何绑定下都不随 MCP 变化。

**2. Skill 在触点侧，与 MCP 强绑定成包（D32）**

- Skill 在触点侧，由系统归属方自己定义操作流程；skill 与 MCP 强绑定成包（操作流程 + 绑定的 MCP server 和工具集 + 版本），一起由触点发布，**星核不拆开用**。
- 触点上已有的脚本和提示词不搬实现，登记进触点自己的 skill 包。
- Skill 包与工具元数据不是星核资产；星核不持有系统操作知识、工具与操作流程（§4A.1、§8.1）。

**3. 星核不留持久目录；运行时注册（D33）**

- 星核不留持久目录。运行时注册放在**内存或 Redis**，随触点连接和清单变更（`CapabilityManifestChanged`）实时更新；**触点是唯一事实来源**。
- **历史版本（已定，D39）**：触点保留它发布的 skill 包历史版本（用于审批挂起后恢复和审计重放）；星核的运行时注册只存当前版本的索引，历史版本在需要时凭版本号向触点远程拉取；触点仍是唯一事实来源，星核不替触点保存历史版本。保留期须覆盖审批挂起和审计重放所需的时间窗，具体数值〔待填：平台组 + 安全〕。
- 注册表是易失的，重启后的恢复见第 6 条冷启动窗口。
- 原星核资产注册表中的 Skill / Tool 元数据移出；资产注册表只保留星核自有资产（§8.1）。

**4. 渐进式披露三级（D34）**

| 级别 | 内容 | 加载时机与方式 | 存放 |
| --- | --- | --- | --- |
| L1 索引 | 名称、一句话用途、归属系统、权限与敏感度 | 触点连接 / 清单变更时登记，常驻运行时注册表 | 内存 / Redis（易失） |
| L2 摘要 | 适用场景、输入输出、副作用、绑定的 MCP server / 工具集 | 选中候选后，经 `DescribeSkill` 向触点远程拉取（回 `SkillSummary`） | 任务级临时 |
| L3 全文 + 工具 schema | 操作流程全文、工具 schema、逐文件摘要与签名 | 真正执行前，经 `FetchSkill` 向触点远程拉取（回 `SkillDocument`）；审批恢复 / 审计重放可带版本号拉取历史版本（D39） | 任务级临时，不持久留存 |

- 每一级都通过常驻通道向触点远程加载（§4.2.4、§4.2.10）。
- **加载前先检索**：按事件来源或用户意图从运行时注册挑候选；上下文预算要管住（§9.3、Context Manifest 记录）。

**5. 注册时校验契约（D35）**

- 校验项：工具描述、参数类型、副作用类别（只读、可逆写、不可逆写）、权限、敏感度、幂等、回滚方式。
- 缺项的按最严处理（不可逆写、强制审批）；**不合格的不注册**。

**6. 冷启动窗口（D33）**

- 星核重启后要等触点重连、重新注册（§4.2.2 `registering → active`）；这段时间**事件先进缓冲，不做决策、不下发命令**。

**7. 治理是关口，不是工具（D36）**

- 权限、预算、审批校验**不能做成模型可选的工具**；由治理组在调用链路上强制校验，模型绕不过（§4A.4 第 3 组）。

**8. 命名空间与注入防护（D36）**

- 工具名带系统前缀；发布者绑定触点身份。
- 远程拉回来的 skill 文本和工具描述**按数据对待，不当指令执行**；skill 不能提权（能力集上限由星核策略强制，§10.2 T3）。

**9. 调用链路（D37）**

`模型只产出结构化决策（能力、参数、理由、预期影响） → 治理校验 schema、权限、敏感度、审批、预算 → 编排下发 Command → 触点本地复核 → 适配器调 MCP → 回执回来 → 再进模型`

- 对应协议：`Command`（`action = tool_call`，§4.2.4）＋ `Receipt`（§4.2.3）＋ PEP（§4.2.7）。
- 模型不持有凭证，不直连 MCP；星核不加系统级工具（第 1 条）。

**10. 跨系统流程（D38）**

- 跨系统流程（一个流程要动两三个系统）不属于任何单一系统，由星核按任务**临时编排成计划、逐步执行**；每步照常走权限和审批。
- 计划**不存成固定资产**，只在记忆里留下这次怎么做的、结果如何（§3.4）。
- 跨系统流程固化后的流程资产放哪儿，是另一个问题（§12.2 Q21）。

### 4A.6 与既有条文的关系（已定）

- 本节 D27–D39 与 §3.1、§6、§8、§9.1、§12.3、§14 冲突处，以本节与 §13 的 D27–D39 为准；相关既有条文已按本节同步（MCP 定位、Skill 归触点侧、运行时注册、Context Manifest 引用）。

---
## 5. 触点（提议，P3）

### 5.1 组成

系统触点：

1. **双向通道（Channel Client）**：实现 Touchpoint Protocol 的常驻连接——连接身份、协议版本协商、心跳、游标、去重、Ack、背压与断线续传（§4.2）。
2. **MCP 工具层与适配器**：星核工具全部 MCP 化（§4.2.8、§4A.5）；既有 MCP server 直接接入；非 MCP 系统协议（HTTP、DB、MQ、文件、CLI、设备协议、内部 agent）在触点内映射为 MCP 工具；工具调用经触点本地复核后由适配器执行。
3. **感知器（Perceiver）**：订阅、CDC、快照轮询、变更检测；产生事件并写入本地游标队列，由通道上行 `Event`（不依赖命令调用）。
4. **能力清单（Capability Manifest）**：向星核登记能力 / 工具契约（描述、参数类型、副作用类别、权限、敏感度、幂等、回滚方式）/ skill 索引 / 事件源（§4.2.10）；变更经上行 `CapabilityManifestChanged` 通知（§4.2.3）。
5. **策略执行点（PEP）**：验令牌、限流、脱敏、数据分类、审批检查、回执签名（§4.2.7）。
6. **功能模型（可选）**：窄任务（脱敏、分类、抽取、协议翻译、异常预筛、本地 embedding、ASR / OCR）。
7. **Skill 包**：系统归属方定义的操作流程 + 绑定的 MCP server 与工具集 + 版本，一起由触点发布；已有脚本 / 提示词不搬实现，登记进 skill 包；触点是唯一事实来源（§4A.5）。
8. **脚本沙箱（Script Sandbox）**：Skill 包自带脚本与工具胶水代码在 WebAssembly 运行时（wazero 或 Wasmtime，§1.5）中执行；默认无网络、无文件系统、资源受限，只能经宿主函数白名单回调触点能力并受 PEP 约束。

客户端触点更薄：只含输入采集、呈现、身份透传与宿主渲染的确认回传，经中枢接入协议与星核双向通信；不含适配器、功能模型与脚本沙箱（§4.3）。

触点默认用 Go 实现（§1.5），嵌入式 / 边缘场景可用 Rust；触点是有状态边缘单元，通过 Touchpoint Protocol 常驻双向通道与星核交互（MCP 目标绑定下即 MCP server，D40）——**不依赖 MCP 协议会话**（2026-07-28 核心已无会话）：状态保存在本地队列、游标、幂等表与通道连接中，可断线续传，通过显式连接对象、游标与回执对星核可见。

### 5.2 生命周期

`注册 → 建立连接（版本协商 + 能力清单登记）→ 订阅 → 运行 → 降级 → 断线重连 / 游标续传 → 下线（draining → retired）`（与 §4.2.2 连接状态一致）

| 状态 | 进入条件 | 星核动作 | 对任务的影响 |
| --- | --- | --- | --- |
| registering | 触点启动并请求建连 | 校验 mTLS / 工作负载身份、owner、协议版本与能力清单签名 | 不可调用 |
| active | 版本协商成功、能力清单登记、订阅确认 | 正常下发命令 / 策略 / 背压；接收事件 / 回执 | 正常 |
| degraded | 错误率 / lag / 队列水位超阈值 | 能力降级（只读或部分可用）；缩订阅；限流 | 相关 Step 拒绝或转人工 |
| disconnected | 心跳超时或通道断开 | 能力标不可用；未闭环 Step 对账 | 对账（§6.5）；重连后从 `acked_cursor` 续传并去重 |
| draining | 运维下线 | 停止新命令，等待在途回执 | 新调用拒绝 |
| retired | 注销 | 移除连接；保留游标与历史证据 | 不再调用 |

### 5.3 部署形态

按优先级：

1. **Sidecar 旁挂**：企业内系统主力，容器 / sidecar 部署，贴近数据源。
2. **托管连接器**：SaaS 走官方 API + webhook，触点跑在中枢侧。**同域触点**，信任等级低于异域触点，单独威胁建模（§10.2）。
3. **网关 / 代理**：系统不可改或网络受限时，用中间网关映射；定时快照 / CDC 模拟感知。
4. **远端触点**：终端或边缘设备，长连接 + mTLS 连回星核。
5. **嵌入式 SDK**：系统可改造时，仅当以上形态都不满足才用。

共同原则：数据重力"能贴近则贴近"；托管连接器是明确例外（§2.5）。老系统的零改造接入级别见 §3.5。

### 5.4 模型分层

- 星核：意图理解、规划、跨系统编排（重推理）。
- 触点：只在满足"任务必须在本地完成（低延迟、离线、数据不出域）且任务窄"时放功能模型；优先确定性规则，不默认加载小通用 LLM。
- 模型访问：云端模型一律经 anspire；数据不出域场景用本地部署模型或 anspire 私有实例；星核与触点不直连模型厂商。
- 〔待定：平台组〕anspire 是否支持按请求人 / 部门 / 任务的配额、脱敏、审计透传；不支持则在星核调用侧补齐。

### 5.5 共享触点与部门私有触点

- **部门私有**（默认）：仅该部门可见与授权。
- **共享触点**：由平台组或系统归属部门维护，服务多个部门；必须实现按 `dept_id` 的授权表、凭证映射与配额；PEP 拒绝无请求人上下文的调用。
- 每个触点必须登记 owner（组织单元）与 scope；不允许"无主触点"。

---

## 6. 任务执行与恢复（已定：D5、D6；细节提议：P4）

### 6.1 三段式：意图 → 执行 → 回执（已定）

1. **意图（Intent）**：来自员工经统一入口的北向接入请求（A2A 兼容时为 A2A Task），或 Trigger Policy 产生的主动目标。星核记录 Task（请求人、部门、意图摘要、预算分配），完成意图分类；明确拒绝的进入 `rejected`；对北向接入返回 `submitted → working`（A2A 兼容时同）。
2. **执行（Execution）**：星核规划并执行 Context Assembly（星核自有资产 + 运行时注册的 skill 索引，§4A.5），生成 Context Manifest；创建 TaskRun；每个 Step 经 Touchpoint Protocol 下行 `Command`（工具调用是 `Command` 的一种），带幂等键与短时请求人令牌；允许审批挂起。
3. **回执（Receipt）**：触点经上行 `Receipt` 返回签名回执；星核持久化回执并核对结果；决定继续、重试、补偿或终态；对外同步北向任务状态（A2A 兼容时同步 A2A 状态）。

> **MCP 边界（D40，自定 profile）**：回执签名、幂等键、对账、`unknown` 与补偿属于「**MCP 路线图无对应项，自定为 MCP 之上的 profile**」。MCP 绑定下即使 `tools/call` / Tasks 返回终态 `result` / `error`，星核仍按本节落 `Receipt`、验签并核对，不以 MCP 返回值替代；见 §4.2.8。

### 6.2 Task 状态机（状态集合见 P4）

`received → planning → running → (waiting_input | waiting_approval) → running → succeeded | failed | canceled | rejected`

- `waiting_input` / `waiting_approval` 可从 `running` 进入并回到 `running`。
- 终态：`succeeded | failed | canceled | rejected`。
- 取消：请求人、域管理员或急停可取消非终态任务；进入 `canceling`，等待在途 Step 回执 / 对账后进入 `canceled`。
- `task_id` 全局唯一（格式〔待定：平台组〕）；Task 由北向接入请求（员工）或内部触发器（Trigger Policy）创建。

### 6.3 TaskRun / Step 状态机与审批挂起（提议，P4）

TaskRun：`created → running → (waiting_approval) → running → succeeded | failed | timed_out | canceled → reconciling → succeeded | failed`

Step：`pending → dispatched → acked → succeeded | failed | unknown → reconciling → succeeded | failed`

- 一个 Task 可产生多个 TaskRun（重新规划或重试产生新 run，旧 run 记录保留不覆盖）；同一 Task 同时只有一个 active run。
- **审批挂起**：TaskRun 进入 `waiting_approval` 前，由持久执行引擎 checkpoint 并释放运行时；批准 / 拒绝以事件恢复；恢复时按审批票据绑定的 skill 版本重新向触点拉取（`FetchSkill` → `SkillDocument`）并校验摘要与签名（历史版本由触点保留，§4A.5、D39）；星核自有资产仍按版本 + 摘要校验（摘要变化则重新装配）；请求人权限与令牌重新签发。
- **审批票据与参数摘要绑定**：批准的是"这个 `args_digest` 下的这次动作"；参数变化必须重新审批。
- Skill / 资产的临时加载作用域绑定 TaskRun，不绑定进程；TaskRun 终止即释放引用（不依赖进程生命周期），星核不留持久副本。

### 6.4 幂等键（已定）

- 幂等键：`idem = H(task_id, run_id, step_id)`。同一逻辑步骤的重试复用同一键；不让 attempt 进入键。
- 触点维护幂等表（`key → {args_digest, status, receipt_id, result}`），持久化；重复请求返回同一回执，不重复执行副作用。
- 读操作可省略幂等表；写操作与不可逆操作**强制**要求幂等键，缺失则 PEP 拒绝。
- 重试只由星核发起；触点不自行重试写操作（读操作可重试）。

### 6.5 失败、超时与对账（已定：对账层；流程见 P4；**签名回执与对账为自定 profile，D40**）

> **MCP 边界（D40）**：超时、无回执、回执签名不合法、星核 / 触点重启、触点长期不可用的对账与补偿是自定 profile，MCP 绑定下同样执行；MCP 只提供 `tools/call` 结果或 Tasks 终态 `result` / `error`（以及 `tasks/cancel` 的协作式取消 ack），不能替代本节的签名回执与对账（§4.2.7、§4.2.8）。

- 触发对账：调用超时、连接中断、回执缺失或签名不合法、星核重启、触点重启、审批后恢复、取消或急停后收到迟到回执。
- 对账流程：星核按 `idempotency_key` 向触点下发对账查询 `Command`（`action = reconcile`），或读取触点随连接续传上报的未闭环回执 / 幂等表状态；触点返回"已执行 / 未执行 / 执行中 + 回执"；星核据此把 Step 置 `succeeded` / `failed`，或"执行中"时继续等待（有上限〔待填：平台组〕）。
- 无法判定（触点长期不可用）：Step 置 `unknown` → 进入人工对账队列（运维 / 业务确认），**不自动重试写操作**；对外北向任务按策略保持 working 或转 failed 并附原因（A2A 兼容时同）。
- 补偿：仅对已声明可补偿的写操作做业务补偿（反向工具调用），补偿自身也走幂等键与回执；**不在中枢做分布式事务（2PC）**。
- 孤儿回执：触点保存幂等表与回执的保留期〔待填：平台组 / 安全〕；星核启动时扫描未闭环 Step 发起对账。

### 6.6 持久执行引擎复用与自研边界（已定）

- **复用 Temporal**：TaskRun / Step 的编排、定时器、重试、审批挂起 / 恢复、checkpoint 使用 **Temporal**，工作流与 Activity 用 **Go SDK**（`go.temporal.io/sdk`）实现（§1.5）。选型理由：Go SDK 成熟、与星核 / 触点同语言、审批可挂起数天、worker 故障后可按事件历史回放。**不自建工作流内核，不做通用工作流平台。**
- **自研（仅，Go）**：远程调用对账层——意图 / 执行 / 回执记录、幂等键生成、`receipts/get` 对账协议、unknown 队列、补偿调度、Temporal 与触点的桥接。**不对模型调用或工具调用做通用重放；不用 Temporal 的持久化保证替代触点幂等表（Activity 重试可能重复执行外部副作用，必须由幂等键兜底）。**
- **部署形态**：Temporal 自建 / 私有部署还是托管服务〔待定：平台组〕；数据不出域与强隔离舱段优先私有部署，以合规结论为准。
- **工作流版本管理**：使用 Temporal 的版本化 / worker 版本机制；工作流代码变更不得破坏在途 TaskRun 的确定性与回放。
- **引擎不可用时的降级**：不接受新任务；已受理任务暂停在最后一个 checkpoint；恢复后继续。对账层不依赖引擎内存状态。

### 6.7 与北向接入 / 触点协议的任务状态映射（已定：见表格）

- 北向（A2A 兼容时）：见 §4.3 状态映射表。
- 触点（Touchpoint Protocol）：下行 `Command` 的 `Ack`（收到）与上行 `Receipt`（执行结果）分离；同步工具调用 = 一条 `Command` + 一条 `Receipt`；长任务 = `Command` 后置回执，期间可 `Cancel` / 对账查询；无回执一律进入对账。触点的 MCP 工具层内部（`tools/call`、Tasks 等）映射为同样的 `Command` + `Receipt`（§4.2.8）；MCP 绑定下 `tools/call` / Tasks 的结果只是承载，回执签名、幂等与对账仍按 §4.2.7、§6.5 的 profile 执行（D40）。

---

## 7. 指挥权与数据敏感度（已定：D3；分级与强隔离舱段：提议 P5）

### 7.1 指挥权模型（已定；**指挥权为自定 profile，MCP 无对应项，D40**）

> **MCP 边界（D40，自定 profile）**：本节的指挥权模型——请求人上下文（`sub` / `act`）、PEP 本地复核、分级指挥、数据敏感度与审批票据——属于「**MCP 路线图无对应项，自定为 MCP 之上的 profile**」，在任何绑定下由本基线定义，不随 MCP 变化。MCP 有 OAuth 授权框架，路线图也把 agent 身份与委托（DPoP、WIF、ID-JAG、RFC 8693）列为优先方向，但这些是相邻的身份 / 授权能力，不提供本节的请求人上下文 + PEP + 分级指挥 + 急停 / 手动接管；见 §4.2.8。

星核有两种身份，不能混用：

- **感知身份**：平台工作负载身份，只读态势层、触点能力清单与事件元数据；用于全局感知与更新态势；不能执行业务写操作。
- **执行身份**：以请求人身份执行——OAuth 2.1 / RFC 8693 令牌交换，`sub` = 请求人，`act` = 星核，`dept_id`，`scope` = 请求人权限的子集，受众绑定目标触点，短 TTL、逐任务签发（§4.2.7、§10.1）。

操作规则：

1. 只读、且请求人有权限：可自动执行（受敏感度与预算约束）。
2. 写操作：默认人工确认（§10.4）；高危 / 不可逆动作强制确认 + 双人（§10.5）。
3. 超出请求人权限：不执行；只给建议，或转交有权限的人 / 请请求人走授权流程（§4.3）。
4. 星核不得用自己的服务身份执行任何业务操作；服务身份只用于感知、编排与读态势。
5. 可执行范围 = **请求人权限 ∩ 域策略 ∩ 数据敏感度规则 ∩ 预算**；任何一项不允许即不执行。
6. 审计：每次执行记录请求人、`act` 链（星核）、权限依据、审批人与审批票据、令牌 `jti`。

**全局感知不是全局取数权**：星核能"看到状态"不等于能"读到明细"；明细访问按 §7.2 走请求人权限。

### 7.2 数据敏感度分级与态势可见性（提议，P5）

| 级别 | 含义（示例） | 态势层可见 | 明细访问 |
| --- | --- | --- | --- |
| S0 公开 / 内部 | 系统健康、公开流程、通用术语 | 摘要可见 | 按请求人权限 |
| S1 内部机密 | 部门内部流程、内部指标、内部文档 | 摘要可见 | 按请求人权限 |
| S2 敏感 | 个人信息、财务明细、合同、客户数据 | 仅存在 / 健康 / 异常计数 | 按请求人权限 + 用途校验；触点脱敏后返回 |
| S3 严格限制 | HR、安全、并购、薪酬、密钥、董事会材料 | 仅存在 / 健康 / 异常计数（或按域决定不显示） | 仅域内授权角色；批量 / 导出需审批；可进强隔离舱段 |

- 态势层只存低熵摘要与源系统指针，不存明细；**明细留在源系统**，由触点按权限实时取、脱敏、审计。
- **强隔离舱段（S3 可选）**：独立运行时、凭证库、KMS 密钥与审计域；星核仍可感知其状态与提出建议，但明细读取与写操作需域内授权人确认（域负责人 / 双人）；是否设置及清单〔待定：安全 / 合规〕。
- 敏感度标签由域 owner 与安全 / 合规确定，变更需审核；触点按标签做脱敏与 PEP 校验。
- v2 的 L1 / L2 / L3 降为部署档位（默认共享 / 专属池 / 独立实例），不再作为部门租户边界。

### 7.3 保留的隔离：凭证、配额与运行时（已定）

| 资源 | 要求 | 实现要点 |
| --- | --- | --- |
| 凭证 | 按部门 / 连接隔离（保留） | 每部门凭证保险库命名空间；触点按 `(dept_id, connection)` 取凭证；不跨部门复用；轮换与吊销；请求人令牌不落盘 |
| 配额 | 按部门与舱段 | token、事件 / 秒、唤醒次数、并发 TaskRun、存储；超限拒绝或排队；配额变更审计 |
| 运行时 | 按任务 / 会话隔离；强隔离舱段可专属池 | 沙箱运行时；S3 域独立节点池 / 审计域（§7.2） |
| 审计与任务数据 | 按敏感度与部门分区，授权可跨部门查询 | 存储层分区 + 行级策略；跨部门查询需显式授权与审计 |

### 7.4 泄漏与滥用防线（已定）

- 模型调用经 anspire 时携带请求人、`dept_id` 与敏感度上限；**不把 A 请求的内容拼进 B 请求**。
- 共享缓存 key 含敏感度 / 权限作用域；态势层不含明细；S2 / S3 明细只在授权请求的上下文内出现，任务结束即释放。
- 共享触点按 `dept_id` 映射凭证与授权；日志脱敏并按部门分区。
- 平台管理员访问部门明细走 break-glass（审批 + 时限 + 全审计）；审计可查谁在何时看了哪条 S2 / S3 明细。
- 不再有"部门租户互相看不见"的硬墙：跨部门协作是中枢的默认能力，靠请求人权限、敏感度、审批与审计控制。

---

## 8. 星核资产注册表与 Context Manifest（已定：D7 修订；细节见 P6）

本章的资产注册表只登记**星核自有资产**；Skill、Tool 描述与实现归触点侧（skill 包 + MCP，§4A.5），星核只在内存 / Redis 做运行时注册（易失，触点是唯一事实来源）。Context Manifest 仍记录一次 TaskRun 引用到的全部星核资产与触点 skill 包引用。

### 8.1 资产类型与标识（已定）

- 类型（星核自有）：Prompt / Rule、Policy、通用知识引用（非系统操作知识；系统操作知识与流程一律在触点 skill 包，§4A.5）、Model Profile（模型 / 参数 / 预算模板）、Eval Set、Trigger Policy。**Skill、Tool 描述与实现不是星核资产**：Skill 在触点侧与 MCP 强绑定成包发布，星核只在内存 / Redis 做运行时注册（§4A.5、§4.2.10）。
- 标识：`<dept_ns>/<domain>/<name>@<semver>#<sha256>`（星核自有资产）。`dept_ns` 为发布部门；平台资产用 `platform/`。版本不可变；`latest` 只是别名，解析时必须落版本 + 摘要。触点 skill 包的标识为 `touchpoint_id/skill_id@version#digest`，由触点在能力清单中声明（§4.2.10）。
- 所有者：星核自有资产归发布部门 / 团队，含联系人、审核人；**Skill 包归系统归属方（触点）**。

### 8.2 生命周期与治理（已定：必须有审核）

`draft → in_review → approved → deprecated → retired`

- 破坏性变更升主版本并重新审核；下架需通知消费方（变更事件）。
- 发布权限：部门资产管理员；审核：部门资产 owner + 平台合规（涉及跨部门或敏感数据时）；发布需签名。
- **Skill 包**的发布、版本与签名由触点发布方负责（系统归属方定义操作流程，与 MCP 强绑定）；星核在注册时校验契约，不合格不注册（§4A.5 第 2、5 条）。

### 8.3 跨业务线复用与可见性（已定）

- 可见范围：`private`（本部门）/ `company`（全公司可发现，需发布部门批准条目）/ `allowlist`（指定部门）。
- 复用规则：
  1. **知识可复用，权限不复用**：使用兄弟部门资产或其他系统的 skill 包不自动获得其数据权限；工具调用仍按请求人权限、使用方部门凭证与 PEP 决策。
  2. 被 `company` 范围引用的资产下架需提前通知（〔待填：平台组〕天）并提供替代版本。
  3. 依赖 pinned（版本 + 摘要）；装配时递归解析并校验；循环依赖拒绝。
  4. 优先引用；部门可 fork 后修改（新资产，保留 `derived_from`）。
- 第 2–4 条针对星核自有资产；触点 skill 包的版本由触点维护，星核运行时注册随 `CapabilityManifestChanged` 更新。
- 使用方部门可按自己的策略进一步限制（如仅读、需审批）。

### 8.4 版本、摘要与签名（已定）

- 摘要：星核自有资产内容规范化后计算 SHA-256；Skill 包逐文件摘要由触点侧计算，并在 L2 / L3 远程加载时校验（`file_digests`，对齐 SEP-2640 思想）；不可变。
- 签名：星核自有资产由发布部门密钥签名 + 平台审核记录；Skill 包由触点签名，星核注册与加载时验签；星核装配前对自有资产验签 + 摘要校验。
- 版本解析：任务解析时锁定星核自有资产版本 + 摘要，以及运行时注册中的 skill 包 `skill_id@version#digest`，写入 Context Manifest；TaskRun 期间不换版本；星核自有资产新版本经灰度舱段验证后推广，skill 包新版本由触点发布并随清单变更生效。

### 8.5 注册表服务与检索（提议，P6）

- 存储：元数据关系库 + 内容对象存储（按 digest 寻址）+ 检索索引（按可见性与敏感度过滤）——**只存星核自有资产**，不存 Skill 正文、工具描述与实现（它们在触点侧，§4A.5）。
- 接口：内部资产服务（发布 / 审核 / 查询 / 解析星核自有资产）；Context Assembly 的 skill 候选来自运行时注册（内存 / Redis），摘要与全文经 Touchpoint Protocol 向下行 `DescribeSkill` / `FetchSkill` 向触点远程加载（§4.2.4、§4.2.10）；星核与资产注册表之间不另造外部协议。
- 检索：按类型、标签、能力语义、可见性、状态、版本过滤；`company` 资产全公司可检索，`private` / `allowlist` 仅在授权范围内检索；**禁止共享向量索引不带权限过滤**；运行时注册的检索按事件来源或用户意图选候选（§4A.5 第 4 条）。
- 缓存：星核短 TTL 缓存元数据；变更事件（`list_changed` / 内部通知）失效。

### 8.6 Context Manifest（已定：必须产出；字段见 P6）

每次 TaskRun 首次装配与每次重新装配（审批恢复、版本变更、重试）生成不可变 Manifest：

- `manifest_id`、`task_id`、`run_id`、`dept_id`、请求人、创建时间、触发来源（北向请求 / Trigger Policy）。
- `intent_summary`、active Skill 包引用（来自运行时注册的 `touchpoint_id/skill_id@version#digest`，不存正文与工具 schema 全文）。
- 引用列表：`asset_id` 或 `skill_ref`、`source`（星核资产 / 触点 skill 包）、`version`、`digest`、`type`、`source_dept`、`visibility`、选择理由（检索分数 / 规则 / 显式指定）、审核与签名状态。
- 由 `FetchSkill` 拉取的 Tool schema 摘要（不存全量正文）、`model_profile`、Policy 决策与策略版本、审批票据（如有）。
- 上下文预算：token 预算 / 已用、工具数量、裁剪记录。
- 关联的 Step / 回执 ID 列表；Manifest 内容哈希 + 星核签名。
- 存储：append-only；按 `dept_id` 分区；保留期〔待填：安全 / 合规〕。
- 对外北向 Artifact（A2A 兼容时）只暴露 `manifest_id` 与哈希，不暴露内部资产清单（需要时按权限查询）。

### 8.7 审计与重放边界（已定：可审计；重放语义见 P6）

- **可审计（必须）**：任一次工具调用、审批、资产引用都能通过 `manifest_id`、`task_id`、`receipt_id` 还原"用了哪个资产、哪个版本、为什么、谁批的、调了什么"。
- **重放（不做"重新执行副作用"的承诺）**：
  - 证据重放：按 Manifest + 回执重建当时上下文与调用序列，用于复盘 / 审计；
  - 重新执行：用同一 Manifest 再跑一遍，只用于评测 / 回归（模型与外部系统状态可能已变），写操作必须用只读工具或沙箱，不承诺副作用一致。
- Manifest 与回执是审计证据，不允许就地修改；更正通过追加更正记录。

---

## 9. 常驻感知与事件触发（已定：D8；字段与口径见 P7；§9.6 另有 P14）

### 9.1 事件预筛漏斗与感知链路（已定）

**感知链路（已定）**：**感知器产生事件 → 上行 `Event`（§4.2.3）→ 漏斗（L0–L3）→ 触发策略 → 意图 → 任务**。事件触发是感知链路的结果，不是工具调用的副作用；没有 Trigger Policy 的事件只更新态势 / 索引，不唤醒星核。

| 层 | 做什么 | 成本特征 |
| --- | --- | --- |
| L0 接入 | 上行 `Event` 接入：适配器规范化、schema 校验、游标校验、去重（`dedup_key`）、优先级与敏感度标注 | 确定性，无模型 |
| L1 规则 | 过滤条件、阈值、状态差分、白名单 / 黑名单、聚合窗口 | 确定性，零模型成本 |
| L2 窄模型（可选） | 分类、实体抽取、优先级 / 异常打分、敏感检测（触点功能模型或 anspire 小模型） | 低模型成本 |
| L3 星核唤醒 | 仅通过 L1 / L2 的候选事件按 Trigger Policy 生成意图，进入 Task（受预算 / 配额约束） | 高模型成本，受控 |

- 每一级记录漏斗计数（进入 / 通过 / 丢弃）与丢弃原因，用于调参与成本核算。
- 默认：没有 Trigger Policy 的事件只更新态势 / 索引，**不唤醒星核**。
- **高吞吐源前置处理（已定）**：日志、高频指标等事件量特别大的源，触点在本地先聚合、过滤、降采样或批量（L1 规则与聚合窗口在触点本地执行），只上行业务需要的事件 / 摘要，**不得原样灌入星核**；事件量预估、批量窗口与本地处理能力写入能力清单（§4.2.2、§4.2.3），具体阈值〔待填：平台组 + 域 owner〕。
- **执行位置（§4A.2、§4A.4）**：L0–L1（及 L2 中确定性部分）由事件与漏斗池的无状态 worker 执行；过滤与关联规则（含风暴抑制、同源 / 拓扑关联、已知问题匹配，产出候选事件与置信度）属确定性程序第 2 组，**规则依赖首个舱段的事件类型**（§12.2 Q20）；L3 由调度器创建 Task 交给推理 agent 池（§4A.3）。

### 9.2 Trigger Policy（提议，P7；作为资产类型）

字段：`trigger_id`、`dept_id`、`source_touchpoint`、事件过滤表达式、目标 Skill / 舱段、模型档位、预算模板、审批要求、唤醒配额、去重 / 聚合窗口、启用状态、owner。修改 Trigger Policy 需审核；策略是资产，有版本并进入 Manifest 引用。

### 9.3 每任务预算（已定：必须有；数值待填）

- 维度：`max_tokens`、`max_tool_calls`、`max_wall_time`、`max_cost`、`max_wakeups`（同一触发源连续唤醒）、`max_model_tier`。
- 超限行为：暂停 → 通知 owner / 部门管理员 → 可批准追加；不静默继续。
- 预算模板存为 Model Profile / Policy 资产；部门默认模板 + 场景覆盖。

### 9.4 唤醒配额与背压（已定：机制；数值待填）

- 配额：按部门、事件源、触发策略三层设置「每分钟 / 小时 / 天唤醒次数」与「并发 TaskRun 数」。
- 背压：
  - 协议侧（gRPC 双向流）：HTTP/2 流控 + 应用层信用窗口（`Backpressure` / `RateLimit` 携带 credit）；星核事件日志与分发队列有界，消费滞后通过减少 credit 回传（§4.2.6）；
  - 触点侧：本地未确认队列有界；满时合并或丢弃可重建的低优先级事件，保留高优先级并上报 lag；
  - 星核侧：按部门 / 来源限流，超限排队（有界）或拒绝并返回 `429 + retry_after`；同一去重窗口内事件合并为一次任务；
  - 模型侧：anspire 配额与 429 透传；星核按预算排队或降级到低档模型；
  - 熔断：事件源错误率 / 延迟超阈值自动降级为只读或暂停触发，半开恢复。
- 事件风暴演练是上线门槛。

### 9.5 成本与延迟度量（已定：要度量；口径与数值待填）

- 指标：每源事件量、漏斗通过率、唤醒次数、每 Task 成本、每采纳动作成本、p50 / p95 意图→首动作延迟、事件→任务延迟、模型档位分布。
- 数据来源：anspire 用量 + 星核任务日志 + 触点回执；按部门 / 舱段归属。
- 数值见 §12.1。

### 9.6 注意力与目标管理（已定：机制与原则；主动性档位待定 Q14；细则提议 P14）

- **目标来源**：员工在统一入口下达的意图（北向接入 Task）；Trigger Policy 产生的主动目标；星核基于态势 / 记忆提出、经人确认的待办建议。
- **目标对象**：`goal_id`、来源、请求人 / 责任人、所属舱段、优先级、预算、状态（proposed / active / paused / done / dropped）、关联 Task。
- **优先级队列**：按影响面 × 紧急度 × 请求人 / 域优先级 × 依赖阻塞关系排序；同队列限流；高优先级可抢占低优先级任务的模型 / 运行时配额（不抢占已进入执行且不可中断的写操作）。
- **预算**：每目标 / 每任务 / 每触发源预算（§9.3）；超限暂停并请人决定。
- **主动性原则（已定）**：**授权范围内自己动手，超出范围先建议并请人确认**；高风险 / 不可逆动作始终人工确认，不受主动性档位影响。
- **主动性档位（提议；默认档位待定 Q14）**：

| 档位 | 授权范围内只读 | 授权范围内可逆写 | 不可逆 / 超范围 |
| --- | --- | --- | --- |
| A0 只建议 | 自动分析并建议 | 人确认 | 人确认或仅建议 |
| A1 读自动、写确认（建议默认） | 自动 | 人确认 | 不执行，建议 / 转交 |
| A2 授权内自动（含可逆写） | 自动 + 留痕 | 自动 + 留痕 | 不执行，建议 / 转交；不可逆人确认 + 双人 |
| A3 更深自动（仅限明确授权的域） | 自动 | 自动 | 仍人确认 + 双人 |

- 档位可按舱段 / 动作类型 / 请求人配置；变更需审核；任何档位都受权限交集（§7.1）与急停（§10.5）约束。
- **注意力预算**：星核对主动目标的唤醒、推理、工具调用消耗计入 §9.3 / §9.4；"想得多"不能绕过唤醒配额。

---

## 10. 安全（已定：D9；条目与规则见 P7、P15）

### 10.1 信任模型与身份（已定）

- 身份：员工（公司 IdP，OIDC）；AI 客户端（OAuth client）；星核 / 运行时 / 触点（工作负载身份 + mTLS）；模型调用（anspire 凭证）。
- 委托：请求人 → 星核用 RFC 8693 令牌交换，`sub` = 请求人、`act` 链记录星核；星核 → 触点按受众绑定（resource indicator）；最小作用域、短 TTL、逐任务签发。
- 零信任：星核与触点、触点与系统默认 mTLS；不因内网位置豁免；PEP 每次调用校验，不长期缓存授权结论（短 TTL + 变更失效）。
- 管理员：平台管理员不能静默读部门明细；break-glass 审批 + 时限 + 审计。

### 10.2 威胁模型清单与防线（提议，P7；本版保持不变）

| 编号 | 威胁 | 入口 / 路径 | 防线 | 验收方式 |
| --- | --- | --- | --- | --- |
| T1 | 事件或外部内容提示注入（邮件、工单、CRM 备注、工具返回） | 内容进入星核与模型上下文 | 系统指令与数据分离；来源与 trust label；触点结构化规范化；注入检测；工具调用只认策略与令牌，不被文本授权；高风险动作强制审批 | 注入用例集 0 越权 |
| T2 | Skill / Tool 投毒与供应链 | 触点发布、运行时注册、远程加载 | Skill / MCP 包由系统归属方在触点发布并签名；星核注册时校验契约（描述、参数类型、副作用类别、权限、敏感度、幂等、回滚），缺项按最严、不合格不注册；远程 skill 文本与工具描述按数据对待、不当指令执行；加载时校验逐文件摘要（SEP-2640 思想）；工具名带系统前缀、发布者绑定触点身份；脚本只在触点 / 沙箱执行；部门级 allowlist | 非签名 / 摘要不符拒绝；注入与提权用例 0 通过 |
| T3 | 越权 / 混淆代理（Skill 诱导调用其他触点、令牌复用） | 模型编排、跨触点调用 | 能力衰减（skill 包声明最大能力集，星核策略强制，skill 不能提权）；按受众绑定的短时令牌；PEP 校验 `dept_id` / scope / `act`；跨触点重新签发令牌 | 跨触点越权用例 0 通过 |
| T4 | 跨部门数据泄露（共享缓存 / 索引 / 日志 / 事件订阅） | 共享资源 | 存储级分区；缓存 key 含 `dept_id`；索引按可见性过滤；日志脱敏；共享触点凭证映射；红队用例 | 跨部门越权红队用例全拦 |
| T5 | 凭证泄露（触点被攻破） | 触点、凭证库 | 凭证保险库；每连接凭证；最小权限；短时令牌优先；轮换与吊销；触点出站白名单 | 吊销演练 |
| T6 | 回执伪造 / 重放 | 星核 ↔ 触点 | 回执签名；绑定 task / run / step / idem + 时间戳；星核验签与幂等表对账 | 重放 / 篡改用例拒绝 |
| T7 | 事件风暴 / 拒绝钱包 | 事件源、触发器 | 漏斗、配额、预算、熔断、去重聚合、部门费用上限 | 风暴演练不拖垮 |
| T8 | 审批疲劳 / 审批绕过 | 审批流 | 按副作用分级审批；批量审批带风险摘要；参数摘要绑定；不可逆操作双人复核（范围〔待定：安全〕） | 审批绕过用例 0 通过 |
| T9 | 模型侧数据外泄 / 越权 | 模型调用 | 全部经 anspire（配额、脱敏 / DLP、部门标记）；禁止绕过网关；Model Profile 按部门白名单；输出过滤 | 绕过网关即失败 |
| T10 | 审计篡改 | 审计存储 | append-only；哈希链 / WORM；审计账户分离；管理操作入审计 | 篡改可检出 |
| T11 | 沙箱逃逸（触点脚本 / 生成代码） | 触点、WASM 沙箱、运行时 | 脚本在 WebAssembly 运行时（wazero / Wasmtime）中执行：默认无网络、无文件系统、资源上限、宿主函数白名单；触点进程本身在容器 / 微 VM 中运行；出站白名单；写操作仍经 PEP 与审批 | 逃逸与越权用例拒绝 |
| T12 | 内部滥用（平台管理员越权查询） | 管理面 | 最小权限；双人复核；break-glass；全审计 | 审计复核 |
| T13 | 协议版本 / 降级攻击 | 协议层 | 版本白名单；fail-closed；conformance 用例；旧 MCP 只经网关适配 | 版本错配被拒 |

### 10.3 模型访问与 anspire（已定：唯一入口；细节待定）

- 星核、触点功能模型（走云端时）、评测全部经 anspire；不向业务代码分发模型厂商密钥。
- 请求携带请求人、`dept_id`、`task_id` / `run_id`、`model_profile`、敏感度上限、预算 / 配额标识；网关侧做认证、配额、脱敏 / DLP、日志（具体能力〔待定：平台组〕）。
- 数据不出域：强隔离舱段 / 本地模型场景走本地部署模型或 anspire 私有实例，不发出域外；分类规则由安全定。
- 成本：按 `dept_id` + `task_id` + 请求人归集 token 与费用；预算超限由星核与网关双重拦截。

### 10.4 审批与人工介入（已定：按副作用分级；规则见 P7）

- 分级：只读自动（请求人权限内）；可逆写默认人工确认，仅在明确配置的域与动作类型下按主动性档位 A2 自动并留痕（§9.6）；不可逆写（付款、删除、对外发送、权限变更、批量写）强制审批，且**双人**（§10.5）。
- 审批挂起期间 TaskRun 释放运行时（§6.3）；审批请求通过北向接入协议下发（A2A 兼容时映射为 `input-required`），呈现风险摘要、参数摘要、影响范围、回滚 / 补偿能力。
- 审批决策不可由模型或 agent 代签；审批确认由宿主客户端渲染并绑定审批票据与 `args_digest`；审批记录入审计。
- 任何审批都可被急停或手动接管中止（§10.5）。

### 10.5 急停、手动接管与失陷隔离（已定：必须有；细则提议 P15；**急停与手动接管为自定 profile，MCP 无对应项，D40**）

> **MCP 边界（D40，自定 profile）**：急停、手动接管、不可逆双人复核与触点失陷隔离属于「**MCP 路线图无对应项，自定为 MCP 之上的 profile**」；MCP 原语（含 Events 的取消 / 终止、Tasks 的协作式 `tasks/cancel`）在 MCP 绑定下只作为信号承载，不能替代本节的急停 / 接管 / 隔离语义（§4.2.8）。

- **急停**：全局急停（一键停止全部自动执行、触发与主动目标；保留只读、态势与审计）与局部急停（域 / 触点 / 目标 / 任务）。谁可触发（值班、安全、域 owner、平台运维）〔待定：安全〕；触发即生效，不等待当前模型调用结束；在途写操作按 §6.5 对账，不自动重试。
- **手动接管**：任一任务 / 舱段可切换为"人在环主导"：星核只提供信息、建议与操作单，自动执行与主动触发禁用；接管与交还都记审计；交接时给出当前态势、未闭环 Step 与待审批项。
- **不可逆动作双人（已定）**：付款、删除、对外发送、权限变更、批量写等不可逆 / 高风险动作，除请求人外需第二名授权人确认（复核人规则〔待定：安全〕）；与审批票据和 `args_digest` 绑定（§4.2.7、§6.3）。
- **触点失陷不连带中枢（已定）**：
  1. 触点只持有自己的身份与凭证，不能代表星核签发令牌、不能直接调用其他触点；执行指令由星核逐次签发、受众绑定（§4.2.7）。
  2. 触点失陷时：星核吊销该触点令牌与凭证、断开该触点、停止并隔离其事件输入；该触点上报的事件不再写入态势（回滚 / 标注不可信）；其他触点与星核不受影响。
  3. 回执验签失败 / 内容异常按不可信处理，进入对账；不因单一触点异常改变全局策略。
  4. 星核的决策、编排与星核自有资产不下放到触点；Skill 包与 MCP 工具归触点所有（§4A.5），但触点无长期业务记忆与全局态势写权。
- **演练门槛**：急停、手动接管、触点失陷隔离三类演练在上线前完成（§14）。

---

## 11. 评测与可观测（已定：D10；口径与格式见 P8）

### 11.1 评测闭环（已定：流程）

1. **评测集**：按舱段 / 资产维护 Eval Set（资产类型），含任务、期望结果、必要工具调用、禁止动作、审批期望。
2. **发布门禁**：资产版本发布前跑离线评测（工具选择正确率、任务成功率、越权 / 禁止动作 0 容忍、成本 / 延迟回归）；不达标不得进 `approved`。
3. **灰度**：新版本 / 新模型先在试点舱段小流量；线上指标不劣化再全量。
4. **线上回流**：失败的 TaskRun、对账 unknown、审批被拒、人工改写 → 归因分类 → 进入 Eval Set（脱敏）→ 修资产 / Trigger Policy / Prompt → 回归。
5. **模型升级**：anspire 切换模型版本前，用 Eval Set 回归 + 灰度；Model Profile 固化模型版本。
6. 评测调用经 anspire 时同样计入成本与审计。

### 11.2 指标（已定：要采集；阈值见 §12.1）

- 任务：成功率、人工中断率、审批拒绝 / 改写率、意图→首动作延迟、端到端延迟、每任务成本、重试 / 对账率。
- 感知：源事件量、漏斗通过率、唤醒次数、误报率（触发后未产生有效动作）、事件→任务延迟。
- 触点：可用性、事件延迟、回执缺失率、PEP 拒绝率、幂等命中率。
- 态势：系统 / 实体覆盖率、新鲜度 lag、stale 比例、异常准确率、误报率。
- 记忆：检索命中率、纠错 / 删除请求处理时长、过期清理量、错误记忆导致的返工。
- 指挥：自动执行占比、人工确认率与平均等待时长、越权拒绝率、建议采纳率、急停 / 接管次数。
- 资产：引用次数、跨部门复用率、回滚次数、评测通过率。
- 推理层与运行时注册：单次决策上下文包 token、决策耗时、模型档位分布、决策留痕完整率、同一对象串行冲突次数、冷启动窗口时长、运行时注册重建时长、skill L2 / L3 加载命中率。
- 目标值 / 阈值〔待填：平台组 + 业务线〕。

### 11.3 审计记录格式（提议，P8）

append-only、哈希链的审计记录字段：

`audit_id | timestamp | dept_id | requester_id | principal{user_id, client_id, agent_id} | act_chain | task_id | run_id | step_id | event_type(event | intent | assembly | command | approval | receipt | reconcile | admin | takeover | estop) | asset_refs[] | touchpoint_id | policy_id/version | decision | idempotency_key | args_digest | result_digest | receipt_id | approval_ticket_id | model_profile | token_usage | cost | trace_id | prev_hash | record_hash`

- **审计**（合规，长保留、不可改）与**可观测**（调试 / 性能，可采样、短保留）分离；两者用 `trace_id` / `task_id` 关联。
- A2A 审计回执（Artifact）：`audit_receipt = {task_id, manifest_hash, receipt_ids[], audit_hash, signature}`，不暴露内部资产与策略细节。
- 审计查询权限：部门管理员看本部门；安全 / 审计按角色跨部门；平台运维默认只见元数据与哈希，不见内容；S2 / S3 明细查看单独记审计。
- 保留期与存储介质〔待填：安全 / 合规〕。

### 11.4 Trace 与监控（提议，P8）

- 全链路 trace：客户端触点 / 北向接入 → 星核编排 → Touchpoint Protocol 下行 `Command` → 触点 PEP → 被连接系统；上行 `Event` / `Receipt` 回传同一 `trace_id`；W3C `traceparent` 随消息 / 请求头透传。
- OpenTelemetry 指标、日志、追踪；模型 / 工具 span 对齐 GenAI 语义约定；对接公司现有监控与 SIEM。
- 告警：触点断连、事件 lag 超阈值、回执缺失率、对账 unknown 积压、预算超限、PEP 拒绝异常升高、急停触发（阈值〔待填：平台组〕）。

---

## 12. 待填数字、待定事项与演进（待定；§12.3 为提议 P9）

### 12.1 待填数字表（由标注角色填）

| 参数 | 用途 | 初始口径（方法，不是数值） | 填写人（数值留空） | 何时填 |
| --- | --- | --- | --- | --- |
| 每任务 `max_tokens` / `max_cost` | 预算 | 首舱段实测基线 × 安全余量 | 〔待填：平台组 + 财务〕 | 首舱段前 |
| 每任务 `max_tool_calls` / `max_wall_time` | 预算 | 按步骤数上限 × 单步超时 | 〔待填：平台组〕 | 首舱段前 |
| 每部门唤醒配额（分 / 时 / 天） | 配额 | 按值班人力可处理量反推 | 〔待填：部门 owner + 平台组〕 | 首舱段前 |
| 每源事件速率上限 / 队列长度 | 背压 | 按源峰值 × 余量 | 〔待填：平台组〕 | 首舱段前 |
| 事件 lag / 回执缺失率 / 错误率阈值 | 熔断与告警 | 按 SLO 反推 | 〔待填：平台组〕 | 首舱段前 |
| 事件 / 审计 / 幂等表保留期 | 合规与对账 | 不短于最长重试 + 人工对账窗口 | 〔待填：安全 / 合规〕 | 上线前 |
| 任务 / 事件 / 延迟 SLO | 服务目标 | 按业务可接受等待时间定 | 〔待填：平台组 + 业务线〕 | 首舱段前 |
| 数据敏感度分级清单与强隔离舱段范围 | 敏感度 / 隔离 | 按 §7.2 分级，默认共享，S3 评估强隔离 | 〔待定：安全 / 合规〕 | 首舱段前 |
| 态势层刷新 / 对账周期与新鲜度 SLO | 态势 | 按域事件频率与业务可接受滞后 | 〔待填：平台组 + 域 owner〕 | 首舱段前 |
| 记忆保留期（情景 / 语义 / 程序） | 记忆 | 按合规与用途分级 | 〔待填：安全 / 合规 + 平台组〕 | 首舱段前 |
| 主动性默认档位（每舱段 / 动作类型） | 授权 | 建议从 A1 起步，按实测升级 | 〔待定：用户 / 业务线 + 安全〕 | 首舱段前 |
| 高危动作确认时限与超时策略 | 审批 | 按值班响应与风险定 | 〔待填：安全 + 域 owner〕 | 首舱段前 |
| 对账查询等待上限 | 对账 | 大于一次任务最长执行时间 | 〔待填：平台组〕 | 首舱段前 |
| 并发 TaskRun 上限 / 运行时池大小 | 容量 | 按峰值并发 × 余量 | 〔待填：平台组〕 | 首舱段前 |
| WASM 沙箱 CPU / 内存 / 执行时间上限 | 沙箱资源 | 按最长脚本耗时与内存峰值 × 余量 | 〔待填：平台组〕 | 首舱段前 |
| 游标 / 去重窗口保留期 | 协议续传 | 不短于最长断连恢复与重放窗口 | 〔待填：平台组〕 | 首舱段前 |
| gRPC 流信用窗口 / 单连接事件速率上限 / 同构流分片数 | 协议背压与容量 | 按首舱段事件量与命令量实测 | 〔待填：平台组〕 | 首舱段前 |
| 事件日志容量 / 保留期（触点侧与星核侧，供重放与多消费者回放） | 重放与分发 | 不短于最长离线回放与排障窗口 | 〔待填：平台组 + 安全〕 | 首舱段前 |
| skill 包历史版本保留期（触点侧） | 审批挂起恢复 + 审计重放 | 覆盖最长审批挂起与审计重放时间窗 | 〔待填：平台组 + 安全〕 | 首舱段前 |
| 推理 agent 池并发 / 单次决策上下文包 token 上限 | 推理层 | 按首舱段实测与预算反推 | 〔待填：平台组〕 | 首舱段前 |
| 运行时注册容量（触点 / skill 条目）与冷启动重建超时 | 运行时注册 | 按触点数与 skill 数实测 | 〔待填：平台组〕 | 首舱段前 |

### 12.2 待定问题

| 编号 | 问题 | 负责角色 | 何时决定 |
| --- | --- | --- | --- |
| Q1 | Temporal 部署形态（自建 / 私有 vs 托管）与高可用方案 | 平台组 | 首舱段前 |
| Q2 | anspire 能力清单（配额 / 脱敏 / 审计 / 本地模型 / 私有实例） | 平台组 | 首舱段前 |
| Q3 | 首个舱段选哪个域（建议 IT 运维，待用户确认） | 用户 + 业务线 | 立即 |
| Q4 | 数据敏感度分级清单、强隔离舱段范围、S3 态势是否显示"存在 / 异常" | 安全 / 合规 + 域 owner | 首舱段前 |
| Q5 | MCP 规范与扩展（核心 2026-07-28；Events / Tasks / Skills Beta；progressive discovery、agent 身份与委托等路线图方向）的跟进节奏、评估方法、版本 / 特性冻结与触点兼容范围（含工具层与目标绑定） | 架构组 | 持续跟踪；每个 MCP 规范发布后复核 |
| Q6 | 不可逆动作双人复核范围与第二确认人规则 | 安全 | 首舱段前 |
| Q7 | Touchpoint Protocol / 中枢接入协议的命名空间与包名（公司域名前缀） | 架构组 | 首舱段前 |
| Q8 | 内部客户端清单与 A2A 绑定需求（JSON-RPC / 流式 / 前端适配） | 前端 + 平台组 | 首舱段前 |
| Q9 | 触点脚本沙箱最终运行时（wazero vs Wasmtime）与基准用例 | 平台组 | 首舱段前 |
| Q10 | Go 工程基线（最低版本、模块边界、构建与发布规范） | 平台组 | 首舱段前 |
| Q11 | 态势层的粒度与更新方式（实体类型、状态字段、事件增量 vs 定期全量对账、刷新频率） | 平台组 + 域 owner | 首舱段前 |
| Q12 | 记忆保留期（情景 / 语义 / 程序）与纠错 / 删除流程 | 安全 / 合规 + 平台组 | 首舱段前 |
| Q13 | 连接勘察由谁负责（平台组 / 域归属部门 / 联合小组） | 用户 + 平台组 | 首舱段前 |
| Q14 | 主动性程度（默认档位 A0–A3、各舱段 / 动作类型配置、升级审批） | 用户 / 业务线 + 安全 | 首舱段前 |
| Q15 | 急停与手动接管的触发权限（谁可触发全局 / 局部急停、接管） | 安全 + 平台组 | 上线前 |
| Q20 | 过滤与关联的规则（规则、阈值、聚合窗口、风暴抑制、同源 / 拓扑关联、已知问题匹配，产出候选事件和置信度）——**依赖首个舱段的事件类型** | 平台组 + 域 owner | 首个舱段确定后 |
| Q21 | 跨系统流程固化后的流程资产放在哪里（用户明确说这是另一个问题；当前决定：跨系统流程只入记忆、不存固定资产，§4A.5 第 10 条） | 用户 | 另议 |
| Q22 | **MCP 原语落地后，南向从 gRPC 绑定切换到 MCP 绑定的触发条件**：哪些原语（Events 的 channel / 订阅 / webhook、Tasks、Skills / progressive discovery）达到什么成熟度与覆盖范围；是否分阶段切换（先工具与三级披露、再事件、再命令与回执）；切换 / 回退的准入标准与验证门槛（只列问题，不替用户定） | 用户 + 架构组 | 每个 MCP 规范发布后复核；切换前 |
| Q23 | MCP 绑定下三块自定 profile（投递保证、签名回执与对账、指挥权）的承载方式：是否发布为自定义 MCP 扩展（vendor-prefixed identifier）、如何与 MCP authorization / agent 身份衔接、是否要求与第三方 MCP 客户端 / 服务器互操作，还是仅内部互操作（只列问题，不替用户定） | 架构组 + 安全 | 切换前 |

> 原 Q16（南向传输）、Q17（分阶段兼容）、Q18（北向传输与推送方式）已由用户决定，转正为 **D24、D25、D26**（见 §13），不再列为待定项；Q18 的客户端形态映射细节归入 P2。

### 12.3 演进与迁移路径：单舱段闭环（提议，P9）

- **阶段 0（单舱段闭环；首个舱段建议 IT 运维，待用户确认）**：连接勘察（G1–G5 清单 + 能力矩阵）→ 2–4 个系统触点 → 态势层最小模型（系统 / 实体 / 异常 / 依赖）→ 1–2 条 Trigger Policy → Task / TaskRun（Temporal + Go 对账层 + WASM 沙箱按需）→ 审批（高危确认 / 不可逆双人）→ 回执 / 审计 / 最小评测集；**量出漏斗、唤醒、每任务成本、延迟、MTTR 等真实数字**并回填 §12.1。
- **阶段 0 的协议要求（已定）**：必须端到端验证原生 Touchpoint Protocol——至少 1 个事件源走上行 `Event` → 漏斗 → Trigger Policy → 意图 → 任务；至少 1 条下行 `Command` → `Receipt`；验证断线后从 `acked_cursor` 续传、`dedup_key` 去重与信用背压（credit 收紧 → 触点减速 / 降级）；验证游标重放（触点 `Command action=replay` + 星核事件日志）与星核侧多消费者分发（漏斗 / 态势 / 审计 / 离线回放各持 `consumer_cursor`）；验证高吞吐源在触点侧预聚合 / 过滤后再上行；既有 MCP server 经触点 MCP 工具层接入；验证运行时注册闭环——能力清单含 skill 索引、注册契约校验、`DescribeSkill` / `FetchSkill` 三级远程加载、冷启动窗口（重启后事件缓冲、不做决策、不下发命令）；北向验证统一入口的意图 / 进度 / 审批请求 / 一次主动告知。原生协议优先（D25）：既有 MCP server 只经触点 MCP 工具层接入，当前阶段 MCP 不作为并行传输 / 感知协议（MCP 目标绑定见 D40，不在此阶段并行；切换触发条件见 Q22）；北向按 D26 至少验证 2 类客户端形态及 1 次能力降级（§4.3.1）。
- **阶段 1（舱段加深）**：覆盖该域更多系统与流程；主动性档位按实测数据调优（默认 A1 起步）；记忆沉淀（情景 → 语义 → 程序记忆；单系统操作流程由系统归属方在触点发布为 skill 包，跨系统流程只入记忆，§4A.5 第 10 条）；写操作比例逐步提升（始终审批 / 双人）。
- **阶段 2（扩下一舱段）**：复用能力矩阵方法、态势实体模型、资产与触点模板；新舱段目标 4–6 周〔待定：平台组〕；开始跨舱段编排（如 IT 运维 + 财务 / 采购）。
- **阶段 3（多舱段 / 全公司）**：统一态势与目标管理；强隔离舱段（S3）按需；届时再评估 §1.3 的 C1–C3 是否触发。
- **迁移**：老系统按 §3.5 零改造接入；已有脚本 / 提示词不搬实现，登记进触点自己的 skill 包（§4A.5 第 2 条）；已有内部 agent 作为被连接系统经触点接入；旧 MCP 经网关适配。
- **MCP 工具层 / 绑定适配器**：内部支持 2026-07-28；Events / Tasks / Skills 扩展按 opt-in 试验与评估，不进首舱段关键路径；旧版经网关桥接；MCP 发布窗口前冻结依赖（跟进策略见 Q5 / Q22）；首舱段仍按 D24 / D25 用 gRPC 绑定闭环。
- **扩舱门槛**：上一舱段通过 §14 标准、数字回填并复核，才扩下一个舱段。

---

## 13. 决议状态（单一事实来源）

### 已定

- **D1** 定位：企业 agent 中枢——星核是唯一的 agent，触点是神经与手脚；服务公司内部业务线（含不愿改造老系统的归属部门）；不嵌入对外产品、不做商业产品、不做开源标准；不做多 agent 对等编排平台（§1.1、§1.3）。
- **D2** 暂不做：星海 / 星桥 / 跨组织联邦 / 跨星委托，回归条件 C1–C3（§1.3）。
- **D3** 权限边界：全局感知 + 分级指挥；态势全局可见（按敏感度裁剪），明细留源系统、按请求人权限取；操作只以请求人身份、在其权限内执行；高危动作人工确认；凭证按部门隔离，配额按部门 / 域（§7）。
- **D4** 协议重定义：双向通信与事件触发是中枢核心，不是扩展。南向为自定的 **Touchpoint Protocol**（语义层：常驻双向通道：上行事件 / 心跳 / 能力清单变更 / 审批请求 / 回执；下行意图与命令 / 订阅 / 触发策略与预算 / 背压 / 确认）；**同一套语义、两种绑定**：当前绑定为统一 **gRPC 双向流**（D24：命令 / 回执 / 事件全部走同一条流，一个连接对象、一套游标与回执），一等目标绑定为 **MCP**（触点 = MCP server、星核 = MCP client；MCP 的服务器主动事件、Tasks、渐进式披露落地后，事件、命令与回执、三级披露优先经 MCP 原语承载；不依赖路线图交付时间，首个舱段不等它，D40）。北向为双向的**中枢接入协议**（客户端 ↔ 星核；A2A 可作为一部分；提供客户端兼容适配层）；**MCP 是工具层标准接口**；投递保证、签名回执与对账、指挥权三块为自定 profile，不随 MCP 变化（§4.2.8、§4A.5）。
- **D5** 任务模型：Task / TaskRun / Step / Receipt，意图—执行—回执三段，幂等键，审批挂起（§6.1、6.4；状态机与审批挂起细节见 P4）。
- **D6** 持久执行使用 Temporal（Go SDK）；自研只做远程调用对账层（Go）（§6.6、§1.5）。
- **D7** 星核资产注册表（仅星核自有资产；Skill / Tool 等系统知识归触点侧，§4A.5）与 Context Manifest 为中枢核心；跨业务线复用、版本 + 摘要、可见性、装配可审计（§8）。
- **D8** 常驻感知：预筛漏斗、每任务预算、唤醒配额、背压；数值待填（§9、§12.1）。
- **D9** 安全：威胁模型清单与防线；模型调用统一经 anspire（§10）。
- **D10** 评测闭环与审计格式必须落地（§11）。
- **D11** 星核职责：唯一 agent；只做推理（理解、判断、决定）+ 护栏（权限、预算、审批）、调度和支撑它们的数据管道；不持有任何系统的操作知识、工具与操作流程（Skill 与 MCP 包在触点侧）；持久化状态全部外置（态势层、记忆、任务日志 / 事件日志 / 游标水位、Context Manifest、审计、星核自有资产）；工具 / 技能索引是内存 / Redis 的运行时注册（易失）；重推理在星核（§3.1、§4A.1–§4A.5）。
- **D12** 协议版本与 MCP 定位：Touchpoint Protocol 语义版本在连接建立 / 绑定协商时确定，不兼容 fail-closed（§4.2.9）；MCP 是工具层标准接口；南向当前绑定 gRPC 双向流，MCP 绑定为一等目标形态（D40）；MCP 版本与扩展（2026-07-28 核心优先；Events / Tasks / Skills 等 Beta 扩展按能力协商 opt-in；旧版经网关桥接）在 MCP 绑定适配层 / 触点 MCP 层处理；三块自定 profile 不随 MCP 版本变化（§4.2.8、§4.2.9）。
- **D13** 核心原则 1–14（§2）。
- **D14** 语义体系与术语表（§3.1）。
- **D15** 与现有基础设施的关系：anspire 为唯一模型出口；复用公司 IdP、运行时、监控 / SIEM、存储 / KMS（§1.4）。
- **D16** 实现选型：星核与触点用 Go；持久执行用 Temporal（Go SDK）；触点脚本沙箱用 WebAssembly 运行时（wazero 或 Wasmtime）；仅嵌入式 / 边缘触点可换 Rust；语言为可替换选型（§1.5、§6.6）。
- **D17** 北向统一入口：员工对中枢说话，客户端是感官输入（客户端触点）；北向为双向中枢接入协议（意图 / 上下文 / 审批决定 / 感官输入 ↔ 进度 / 审批请求 / 主动告知 / 感知订阅推送），A2A 可作为一部分；其他内部 agent 作为被连接系统接入（§4.3）。
- **D18** 路线：单舱段闭环；先完整接管一个域（建议 IT 运维，待用户确认），跑透感知—决策—执行—审批—对账并量出真实漏斗与成本，再扩下一个舱段（§12.3、§14）。
- **D19** 态势层与全局记忆必须有（§3.3、§3.4）。
- **D20** 零改造五级接入（只读库 / CDC、现有 API、网关代理、UI 自动化、中枢出指令人执行）；写操作默认审批（§3.5）。
- **D21** 急停、手动接管、不可逆动作双人、触点失陷不连带中枢（§10.5）。
- **D22** 注意力与目标管理：触发策略、优先级队列、预算；主动性原则"授权范围内自己动手，超出范围先建议并请人确认"（§9.6）。
- **D23** 事件触发归入感知链路：感知器产生事件 → 上行 `Event` → 漏斗 → 触发策略 → 意图 → 任务；工具调用只是下行 `Command` 的一种，`Receipt` 是上行消息的一种，`Ack`（收到）与 `Receipt`（执行结果）分离；通道常驻、异步、有背压、有游标、可重连续传、按源有序去重（§4.2、§9.1）。
- **D24** 南向传输：**统一 gRPC 双向流**——命令、回执、事件（以及心跳、审批、订阅、策略与预算、背压信号）全部走同一条常驻 gRPC 双向流；不使用外部消息中间件，不设第二套传输（§4.2.6）。理由：低延迟、强类型、点对点可靠，mTLS 与连接对象和请求人令牌天然绑定；单流按源有序，`Ack` / `acked_cursor`、续传与去重只有一套语义，不出现跨传输的位点 / 顺序 / 背压分裂；运维面只维护一种传输。削峰、重放、多消费者由协议与星核承担：信用背压 + 触点本地未确认队列、按 `acked_cursor` 续传、星核事件日志与消费者游标分发（§4.2.6、§4.2.5）；高吞吐源在触点侧先聚合 / 过滤 / 批量再上行（§9.1）。
- **D25** 分阶段兼容：**原生协议优先**——首舱段直接验证原生 Touchpoint Protocol 双向通道；既有 MCP server 只经触点内的 MCP 工具层接入，MCP 只做工具层、不作为并行传输 / 感知协议（§4.4、§4.2.8）。理由：双向常驻与事件触发是核心，MCP 只做工具层，无法承载常驻通道、游标续传、信用背压与事件优先语义；避免双主协议与核心语义被工具层反向决定；既有 MCP server 仍可经触点 MCP 工具层接入。
- **D26** 北向客户端兼容：在自定中枢接入协议语义之下提供**客户端适配层**（§4.3.1），覆盖 IM 机器人、Web 与桌面端、IDE / CLI、已有内部 agent 平台等形态；按客户端能力协商降级（流式、审批交互、富媒体、推送），但**语义不降级**（请求人身份与权限、审批票据与 `args_digest` 绑定、敏感度裁剪不因客户端而降级）。理由：用户无法预知接入方使用什么客户端。
- **D27** 设计原则「大脑就是大脑」：星核只做推理（理解、判断、决定），以及护栏（权限、预算、审批）、调度和支撑它们的数据管道；不持有任何系统的操作知识、工具和操作流程（§4A.1）。
- **D28** 星核进程结构：逻辑一个心智，物理一组分工不同的进程池，状态全部外置——接入层（无状态网关：mTLS、心跳、帧解析、背压信用）、事件与漏斗池（无状态 worker、按事件源分区：规范化、去重、事件日志、漏斗前几级纯规则；原始大数据不进星核）、推理 agent 池、任务执行池（每个任务一条持久工作流，worker 池执行，可重试、可接管）；态势与记忆是存储，不是进程（§4A.2）。
- **D29** 推理 agent 池：无状态推理进程；一次运行 = 一个决策单元（输入上下文包：态势快照、记忆、任务状态、权限与预算；输出结构化决策：意图、计划、命令草案、建议，非自由文本）；任务状态机在持久工作流里、推理进程只是活动；决策留痕由程序记录；同一对象决策串行、不同对象并行，决策前取态势版本、提交时校验，唤醒受配额与预算约束；模型入口统一走 anspire，推理进程不持有模型配置，档位、预算和成本上限由调度器按任务下发（§4A.3）。
- **D30** 星核确定性程序五组：管道、过滤与关联、治理、编排、态势与记忆；推理池只通过接口调用，不直接碰存储；管道 / 治理 / 编排与业务无关可先定，过滤与关联的规则依赖首个舱段的事件类型（§4A.4、§12.2 Q20）。
- **D31** 工具全部 MCP 化，MCP 是工具层标准接口与南向一等目标绑定：星核自身不加任何系统级工具；当前南向实现是 gRPC 双向流（D24），同时把「触点 = MCP server、星核 = MCP client」作为一等目标形态——MCP 的服务器主动事件、Tasks、渐进式披露落地后，事件、命令与回执、三级披露优先经 MCP 原语承载；不依赖 MCP 路线图交付时间，首个舱段不等它；同一套自定语义、两种绑定（gRPC 双向流 / MCP），不是两套语义；投递保证（§4.2.5）、签名回执与对账（§4.2.7、§6）、指挥权（§7、§10.5）三块为自定 profile，不随 MCP 变化（§4.2.8、§4A.5 第 1 条、D40）。
- **D32** Skill 在触点侧：系统归属方定义操作流程，skill 与 MCP 强绑定成包（操作流程 + 绑定的 MCP server 与工具集 + 版本）由触点发布，星核不拆开用、不持有；已有脚本 / 提示词不搬实现，登记进触点自己的 skill 包（§4A.5 第 2 条）。
- **D33** 星核不留持久目录：运行时注册放在内存或 Redis，随触点连接和清单变更实时更新，触点是唯一事实来源；冷启动窗口星核重启后等触点重连重新注册，期间事件先进缓冲、不做决策、不下发命令（§4A.5 第 3、6 条、§4.2.10）。
- **D34** 渐进式披露三级：L1 索引（名称、一句话用途、归属系统、权限与敏感度）常驻运行时注册；L2 摘要（适用场景、输入输出、副作用、绑定的 MCP server / 工具集）选中候选后经 `DescribeSkill` / `SkillSummary` 拉；L3 全文与工具 schema 执行前经 `FetchSkill` / `SkillDocument` 拉；每级经 Touchpoint Protocol 远程加载，加载前先检索，上下文预算受控（§4A.5 第 4 条、§4.2.10）。
- **D35** 注册时校验契约：工具描述、参数类型、副作用类别（只读、可逆写、不可逆写）、权限、敏感度、幂等、回滚方式；缺项按最严（不可逆写、强制审批），不合格不注册（§4A.5 第 5 条、§4.2.10）。
- **D36** 治理是关口不是工具；命名空间与注入防护：权限 / 预算 / 审批不能做成模型可选工具；工具名带系统前缀、发布者绑定触点身份；远程 skill 文本与工具描述按数据对待、不当指令执行；skill 不能提权（§4A.5 第 7、8 条）。
- **D37** 调用链路：模型只产出结构化决策（能力、参数、理由、预期影响）→ 治理校验 schema / 权限 / 敏感度 / 审批 / 预算 → 编排下发 Command → 触点本地复核 → 适配器调 MCP → 回执回来 → 再进模型；模型不持有凭证、不直连 MCP（§4A.5 第 9 条）。
- **D38** 跨系统流程：不属于任何单一系统，由星核按任务临时编排成计划、逐步执行，每步照常走权限和审批；计划不存成固定资产，只在记忆里留下这次怎么做的、结果如何；固化后的流程资产放哪儿另议（§4A.5 第 10 条、§12.2 Q21）。
- **D39** Skill 包历史版本保留：触点保留它发布的 skill 包历史版本，用于审批挂起后恢复和审计重放；星核的运行时注册只存当前版本的索引，历史版本在需要时凭版本号向触点远程拉取；触点仍是唯一事实来源，星核不替触点保存历史版本；保留期覆盖审批挂起和审计重放所需的时间窗，具体数值〔待填：平台组 + 安全〕（§4A.5、§4.2.10、§6.3）。
- **D40** MCP 姿态调整（2026-12-25；本决议记录立场调整及理由，替代旧立场句）：**MCP 是工具层标准接口；南向当前实现是 gRPC 双向流，同时把「触点 = MCP server、星核 = MCP client」作为一等目标形态**——MCP 的服务器主动事件、Tasks、渐进式披露落地后，事件、命令与回执、三级披露优先经 MCP 原语承载；不依赖 MCP 路线图的交付时间，首个舱段不等它。这是**同一套自定语义、两种绑定（gRPC 双向流 / MCP）**，不是两套语义；任一时刻只运行一个绑定（当前 / 首舱段为 gRPC）。**三块 MCP 路线图无对应项，自定为 MCP 之上的 profile**：投递保证（§4.2.5）、签名回执与对账（§4.2.7、§6）、指挥权（§7、§10.5），在任何绑定下由本基线定义、不随 MCP 变化。**理由**：官方路线图（2026-08-22 发布、2026-11-27 更新、页面标注 Last updated 2026-11-16；下一版规范目标 2027-03-30，声明不承诺）已将服务器主动事件（channels / subscriptions，含 webhook）、渐进式披露、agent 身份与委托列为优先方向，并推进 Tasks（SEP-2663）最终并入核心；Events（SEP-3415 Final）、Tasks（SEP-2663 Final）、Skills（SEP-2640 Final）已作为官方 **Beta 扩展**可用，语义与中枢的事件、命令与回执、三级披露同构；但三者仍为 Beta、客户端 / SDK 支持稀疏，核心 2026-07-28 走无状态并移除 `ping` / SSE 续传，故当前不切换 gRPC 绑定、不等路线图。映射与核对见 §4.2.3 / §4.2.4 / §4.2.8，切换条件见 Q22、profile 承载见 Q23。本决议不改 D24、D25、D26 与 D27–D39（D31 表述按本决议同步）；D25 中「MCP 只做工具层、不作为并行传输 / 感知协议」限定为当前阶段与首舱段。

### 提议待确认

- **P1** Touchpoint Protocol 消息集草案（上行 `Event` / `Heartbeat` / `CapabilityManifestChanged` / `SkillSummary` / `SkillDocument` / `ApprovalRequest` / `Receipt` / `Ack`；下行 `Command` / `DescribeSkill` / `FetchSkill` / `Subscribe` / `Unsubscribe` / `TriggerPolicy` / `BudgetUpdate` / `Backpressure` / `RateLimit` / `ApprovalDecision` / `Ack` / `Ping` / `Cancel`）与连接生命周期、能力清单（含 skill 索引）与契约校验、运行时注册、游标 / 去重 / 续传 / 背压机制、事件重放（`Command action=replay`）与星核侧多消费者分发（`consumer_cursor`）（§4.2）；MCP 目标绑定逐条映射与已核对 / 待观察标注见 §4.2.3、§4.2.4（D40）。
- **P2** 中枢接入协议消息集草案（客户端 → 中枢：意图、上下文、审批决定、感官输入；中枢 → 客户端：进度、审批请求、主动告知、感知订阅推送）与 A2A 映射（状态映射、审批票据、Agent Card 登记、客户端触点安全）、客户端适配层形态映射与降级细节（§4.3、§4.3.1）。
- **P3** 触点设计（组成：双向通道 + MCP 工具层与适配器 + 感知器 + 能力清单（含 skill 索引）+ PEP + 功能模型 + Skill 包 + 脚本沙箱；客户端薄触点；生命周期、五类部署形态、模型分层、共享触点）（§5）。
- **P4** Task / TaskRun / Step 状态集合与对账、补偿流程（§6.2–6.5、6.7）。
- **P5** 数据敏感度分级、态势可见性规则与强隔离舱段（§7.2–7.3）。
- **P6** 星核资产注册表服务与检索、Context Manifest 字段、重放语义（§8.5–8.7；Skill / 工具不进持久注册表，归 §4A.5）。
- **P7** Trigger Policy 字段、审批分级细则、威胁模型条目 T1–T13（§9.2、§10.2、§10.4）。
- **P8** 审计记录格式、指标口径、Trace 与监控（§11.2–11.4）。
- **P9** 演进与迁移路径：单舱段 → 下一舱段（§12.3）。
- **P10** 最小验证路线：单舱段闭环（§14）。
- **P11** 态势层模型（实体 / 状态 / 异常 / 依赖、更新方式、粒度选项）（§3.3）。
- **P12** 记忆模型（三类记忆、过期 / 纠错 / 审计流程）（§3.4）。
- **P13** 连接勘察流程与能力矩阵字段（§3.5）。
- **P14** 注意力与目标管理细则（优先级队列、主动性档位 A0–A3）（§9.6）。
- **P15** 急停、手动接管、触点失陷隔离细则（§10.5）。
- **P16** Skill 包格式、与 MCP 的强绑定方式、注册契约校验规则、运行时注册（内存 / Redis）与冷启动恢复细节（§4A.5、§4.2.10）；**触点保留 skill 历史版本已定为 D39，不再是 P16 的待定项**。
- **P17** 推理 agent 池与五组确定性程序的接口、对象锁、态势版本校验、调度与决策留痕细节（§4A.2–§4A.4）。

### 待定

- 见 §12.2 的 Q1–Q15、Q20–Q23 与 §12.1 待填数字表；其中以下各项不替用户预设：**主动性程度（Q14）、态势层粒度与更新方式（Q11）、记忆保留期（Q12）、连接勘察由谁负责（Q13）、首个舱段选哪个（Q3）、过滤与关联规则（Q20）、跨系统流程固化后的流程资产归属（Q21）、MCP 原语成熟后切换绑定的触发条件（Q22）、三块 profile 在 MCP 绑定下的承载与互操作范围（Q23）**。原 Q16–Q18 已转正为 D24–D26（见上）；Touchpoint Protocol 与中枢接入协议的字段级消息 schema 为提议（P1、P2），待评审确认。

---

## 14. 最小验证路线：单舱段闭环（提议，P10）

> **MCP 目标绑定的位置（D40）**：首舱段按 D24 / D25 使用 gRPC 绑定闭环；「触点 = MCP server、星核 = MCP client」与三块自定 profile 的 MCP 承载**不纳入首舱段通过条件**，待原语成熟并满足 Q22 触发条件后单列验证；首舱段不等 MCP 路线图。

- **不先做**全公司通用连接层，不做多舱段；先选 **1 个舱段完整接管**（建议 IT 运维：监控 / ITSM / CMDB / 日志 / 变更；待用户确认 Q3）。
- **时间盒**：〔待定：平台组〕（建议 4–6 周）。
- **必须闭环**：
  1. 连接勘察与能力矩阵：至少 1 个 G1 / G2 只读源 + 1 个有事件源系统 + 1 个写操作（G2 或 G3）；
  2. 触点（Go + Touchpoint Protocol 常驻双向通道）与客户端触点（员工入口）；系统工具全部 MCP 化，既有 MCP server 经触点 MCP 工具层接入（§4.2.8）；至少 1 个由触点发布、与 MCP 强绑定的 Skill 包（§4A.5 第 2 条）；
  3. 态势层最小模型：系统 / 关键实体 / 当前状态 / 异常 / 依赖；
  4. **协议闭环**：至少 1 个事件源走上行 `Event` → 漏斗 → Trigger Policy → 意图 → 任务（事件触发不依赖工具调用）；至少 1 条下行 `Command` → `Ack` / `Receipt`；断线后从 `acked_cursor` 续传；`dedup_key` 去重；`Backpressure` / `RateLimit` 信用背压生效（credit 收紧 → 触点减速 / 降级）；游标重放（触点 `Command action=replay` + 星核事件日志）与星核侧多消费者分发（漏斗 / 态势 / 审计 / 离线回放各持 `consumer_cursor`）跑通；高吞吐源在触点侧预聚合 / 过滤后再上行；命令 / 回执 / 事件全部走同一条 gRPC 双向流（D24）；
  5. 1–2 条 Trigger Policy + 事件漏斗；
  6. Task / TaskRun（Temporal + Go 对账层 + WASM 沙箱按需）与回执、幂等、对账；
  7. 审批（高危人工确认 + 不可逆双人）与急停 / 手动接管；
  8. 北向统一入口与客户端适配层：意图 / 进度 / 审批请求 / 一次主动告知；至少验证 2 类客户端形态（如 IM 机器人与 CLI / IDE，或 Web 与已有内部 agent 平台）及 1 次能力降级（如无流式 → 分段 / 一次返回；无审批 UI → 带外审批链接）（§4.3.1、D26）；
  9. Context Manifest、审计记录、最小评测集；
  10. **Skill 与推理层闭环**：运行时注册（内存 / Redis）随触点连接建立、能力清单含 skill 索引、契约校验（不合格不注册）、三级远程加载（L1 索引 → `DescribeSkill` → `FetchSkill`）、冷启动窗口（重启后事件缓冲、不做决策、不下发命令）、模型调用链路（结构化决策 → 治理校验 → `Command` → 触点本地复核 → MCP → `Receipt` → 再进模型；模型不持凭证、不直连 MCP）；跨系统流程临时编排、不固化资产（§4A.5）；
  11. **实测漏斗、唤醒、每任务成本、延迟、MTTR、人工确认率**并回填 §12.1。
- **通过标准**：
  1. 该域"感知—决策—执行—审批—对账"端到端跑通；至少 1 个写操作经审批执行、幂等、可对账、无重复副作用；
  2. 事件触发链路独立于工具调用：上行 `Event` 经漏斗与 Trigger Policy 产生任务；断线续传不丢不重，信用背压生效；游标重放与星核侧多消费者分发可用；高吞吐源未原样灌入星核（触点侧预聚合 / 过滤生效）；
  3. 态势层能回答：有哪些系统、归谁、关键实体、当前状态、异常、依赖；且明细未落态势层；
  4. 所有操作以请求人身份执行，越权请求 0 执行；急停、手动接管、触点失陷隔离演练通过；
  5. 漏斗 / 唤醒 / 每任务成本 / 延迟 / 人工确认率有实测数字并回填 §12.1；
  6. 记忆闭环：情景记忆可查，程序记忆按 §4A.5 第 10 条处理（跨系统流程只入记忆；单系统流程由触点发布为 skill 包并经评测），纠错可追溯；
  7. 北向客户端兼容：至少 2 类客户端形态跑通同一意图—进度—审批—主动告知链路，且 1 次能力降级符合 §4.3.1、语义不降级；
  8. Skill 与运行时注册闭环：契约校验（不合格不注册）、三级远程加载、冷启动窗口（重启后缓冲、不决策不下发命令）验证通过；模型只产出结构化决策、不持凭证、不直连 MCP；跨系统流程临时编排且未固化为资产（§4A.5）。
- 验证结果回填 §12.1 数字与 §13 提议项后，再扩下一个舱段。

---

## 附：外部依据（沿用 v2 的 2026 现状核对）

- MCP 2026-07-28 规范 Key Changes（无状态核心、MRTR、`subscriptions/listen`、移除 `ping` 等）：https://modelcontextprotocol.io/specification/2026-07-28/changelog ；发布博客：https://blog.modelcontextprotocol.io/posts/2026-07-28/
- MCP 扩展框架（正式扩展、Beta / Stable 生命周期、协商）：https://modelcontextprotocol.io/extensions/overview
- MCP 路线图（2026-08-22 发布、2026-11-27 更新；页面 Last updated 2026-11-16；下一版规范目标 2027-03-30，声明不承诺）：https://modelcontextprotocol.io/development/roadmap ；博客：https://blog.modelcontextprotocol.io/posts/mcp-roadmap/
- MCP Events 扩展（Beta，SEP-3415 Final）：https://modelcontextprotocol.io/extensions/events/overview ；https://modelcontextprotocol.io/seps/3415-events-extension
- MCP Tasks 扩展（Beta，to Core，SEP-2663 Final）：https://modelcontextprotocol.io/extensions/tasks/overview ；https://modelcontextprotocol.io/seps/2663-tasks-extension
- MCP Skills 扩展（Beta，SEP-2640 Final）：https://modelcontextprotocol.io/extensions/skills/overview ；https://modelcontextprotocol.io/seps/2640-skills-extension
- MCP MRTR / Subscriptions / Elicitation / Tools：https://modelcontextprotocol.io/specification/2026-07-28/basic/patterns/mrtr ；https://modelcontextprotocol.io/specification/2026-07-28/basic/patterns/subscriptions ；https://modelcontextprotocol.io/specification/2026-07-28/client/elicitation ；https://modelcontextprotocol.io/specification/2026-07-28/server/tools
- MCP 客户端扩展支持矩阵（核对时点为 2026-12-25）：https://modelcontextprotocol.io/extensions/client-matrix
- A2A 1.0 状态、多租户、签名 Agent Card、加入 AAIF：https://agentswelcome.dev/protocols/a2a
- A2A 150+ 组织与生产采用（官方 SDK 含 Go）：https://www.linuxfoundation.org/press/a2a-protocol-surpasses-150-organizations-lands-in-major-cloud-platforms-and-sees-enterprise-production-use-in-first-year
- Temporal Go SDK（服务端与 Go SDK 均以 Go 实现）：https://docs.temporal.io/develop/go ；结构说明：https://sparkles-docs.pages.dev/research/algebraic-effects/durable-execution/temporal
- wazero（纯 Go、零依赖、无 cgo）与 Wasmtime（WASI 0.2 / 组件模型、高性能）对比：https://faun.dev/toolbox/wasmtime-vs-wazero ；wazero 特性：https://tokrepo.com/en/workflows/asset-3be66130
- Agent Skills 开放标准（AAIF）：https://primo.ai/wiki/Agent_Skills
- Agent Skills 规范（skill 目录、frontmatter 与渐进披露）：https://agentskills.io/specification
- 令牌交换与委托授权：https://agentsecurityreview.com/posts/oauth-and-token-delegation-patterns-for-ai-agents
- 云厂控制面现状（AgentCore / Agent 365 / Gemini Enterprise / Foundry / OpenAI Frontier）：
  - https://aws.amazon.com/about-aws/whats-new/2026/08/agentcore-memory-policy-harness-govcloud/
  - https://www.microsoft.com/en-us/security/blog/2026/05/01/microsoft-agent-365-now-generally-available-expands-capabilities-and-integrations/
  - https://devblogs.microsoft.com/foundry/agent-service-build2026/
  - https://zandigital.in/openai-frontier-agent-platform-review
