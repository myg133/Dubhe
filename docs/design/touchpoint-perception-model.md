# 天枢 · Dubhe 星锚感知推理扩展设计（Touchpoint Perception Model）

> 状态：设计定稿 · 2026-12-30（本刀只设计，不改产品代码、不部署；实现与运行时选型待**第二个真实业务系统实战驱动排期**；2026-12-30 用户授权按建议默认值通过：§9 OPEN-01/03/05/06/07/08 → DEC-163..DEC-168；2026-12-30 22:38 用户拍板 OPEN-02 → DEC-187、OPEN-04 → DEC-188，§9 OPEN-01..08 全部已拍板）
> 依据：用户 2026-12-30 08:22 提出「星锚加小参数模型推理能力」——动机是高并发下把轻量计算下放星锚（决策模型、内容提取小模型），商业上后续做星锚侧训练微调服务；08:26 认可主对话框架；口径账本 `ws-1046024a77`
> 关联：`docs/design/system-design.md` §10 DEC-140 / DEC-147；`docs/design/roadmap.md` §1.4 R-22 / R-25；`docs/design/desktop-anchor-computer-use.md`（DEC-146 + DEC-147 「锚内交互闭环」§3.10）；`docs/architecture-v7.md` §0.1 / §3.1 / §4A.6 / §5.2 / §5.7 / §9.1 / §13（D27、D31–D39、D51；概念层增补建议见 §7.2，本刀不改 v7 正文）
> 概念命名：遵循 DEC-131，正文用「星核 / 星门 / 星锚 / 星桥 / 外部 agent」具体概念；机器层标识符保持 `touchpoint_id`、`tp.v1`、`Event`、`Skill` 等现行名称不改（D49/P-07）
> 说明：本文不含任何真实密钥、训练数据、业务日志或模型权重；协议/配置示例均为占位。运行时内存、延迟与模型精度为规划估算，须由第二个真实业务系统选型 spike 实测标定，不锁定实现

## 0. 结论速览

| 维度 | 设计结论 |
| --- | --- |
| 核心口径 | **感知下沉、决策不下沉**：星锚侧小模型只做感知预处理（内容提取/分类/摘要/异常预判），产出**衍生事件**；任何动作授权不下沉，动作永远走「星核提案 → 治理关口 → 审批 → 星锚 PEP → MCP 工具执行」 |
| 瓶颈校正 | 星核当前最重计算（大模型推理）本就在 anspire 远端，星核运行时编排负载靠多实例横向扩展（生产化清单既有项）；边缘小模型真正治的是**网关限流/事件风暴、交互延迟、大内容上送带宽**，不是「星核算力不够」 |
| 插件形态 | **可选感知推理插件**，首版建议**侧车子进程**（独立可选二进制 + 本地 IPC）；基础星锚保持纯 Go、零 cgo、零新增运行时依赖，`touchpointd` 不配置 `perception` 时行为与今日完全一致；同进程原生运行时因崩溃域/打包/cgo 约束不作为首版默认 |
| 两条使用路径 | **路径 A（默认主路径）**：星锚本地自动感知 → 衍生事件经 Touchpoint Protocol `Event` 上行入漏斗；**路径 B（可选、默认关闭）**：窄任务只读 MCP 工具/skill 资源，由星核按任务经既有 `Command`/治理/PEP 调用；两者共用模型资产与插件运行时，调用面、预算、审计相互独立（§2.3） |
| 衍生事件 | `Event` 新增可选 `derivation`（字段号 16）：`preprocess_type`、`model_id/model_version/model_digest`、`confidence`、原始事件引用 `source_events[]`、插件/运行时/延迟/输入摘要；与传感器事件同等待遇进漏斗/态势/审计；推导字段只描述「如何感知」，不携带动作、命令或工具参数 |
| 优先级与预算 | 衍生事件进入 L0/L1 正常漏斗；**跳过 L2 模型再推理**防止递归/重复；优先级继承原事件并受配置上限 `priority_cap` 约束（模型不能自行抬级）；敏感度只升不降（`max(原事件敏感度, 配置下限, 模型建议)`）；本地插件推理有独立速率/并发/队列/超时/内存限额，星核侧事件配额、信用、触发器 `max_wakeups`/任务预算按普通事件照常计入，无免费旁路 |
| 模型资产 | 模型 = **系统归属方拥有的 skill 资产**：随 skill 包版本存放/摘要并受 D39 历史版本机制保护；星核不持久保存权重，只持运行时 L1/L2 描述（`model_id/version/digest`）与任务级引用；模型文件哈希/包摘要/清单签名可校验 |
| 审计可追溯 | 衍生事件的 `event` 审计记录顶层携带 `model_id/model_version/model_digest/derivation_type/confidence`（新增可选字段，旧记录与哈希算法不变），`Detail` 记预处理类型/原始事件引用/延迟；模型发布/校验/加载/失败新增 `event_type=model` 审计；任务/Manifest 引用衍生事件与模型摘要，重放可取回当时版本 |
| 微调服务 | 概念层商业边界：**训练数据不出系统**；训练在星锚/系统侧本地算力执行；由系统归属方发起与批准；平台提供训练器/配方/可选商业认证，生态伙伴提供各系统定制感官模型；产物在本地签发（星锚密钥签名，平台可选联签），文件哈希/包摘要/清单签名进审计链 |
| 冲突自查 | 与 D27/D31–D39/DEC-131 基本一致；**已拍板/登记的张力**：① D1「不做商业产品」与未来微调商业层口径（OPEN-04 → DEC-188：另立产品层文档、D1 不变）；② 路径 B 按需 MCP 工具调用本地模型的「模型出口/anspire」边界（D9/D15/D47，v7 §5.7 允许数据不出域本地模型但需明确调用口径；OPEN-02 → DEC-187：开放路径 B、按极窄约束默认关闭）；③ D39 历史版本保留期/存储容量对模型权重的适配；④ 衍生事件与既有 DEC-28/30（另见 v7 D28/D30）的编号对应已澄清、治理关口不变 |
| 排期 | 设计定稿、待第二个真实业务系统实战驱动排期；本刀不改代码、不部署、VM 零变更 |
| DEC-147 扩展（2026-12-30 16:27） | 感知插件新增 **`execution_loop` 模块（路径 C）**：在已批有界执行授权内，本地视觉模型只输出受限微动作提议（click/type_text/key_press/scroll/wait/noop/done + 目标 bbox/置信度/理由码），由锚循环执行器 + 锚侧 PEP 逐步校验并执行；模块仍无网络/无凭证/无工具/无授权；低置信/未知界面/非法提议即停上报（fail-closed）；星核多模态转为证据抽样核验/升级 fallback；详见 §11 与 `desktop-anchor-computer-use.md` §3.10 |

## 1. 动机与瓶颈账

### 1.1 先把事实说清：星核当前的计算与瓶颈

1. **最重的大模型推理不在星核本地**：星核运行时的 `core/inference` 统一经 anspire 调用远端大模型（生产 `provider=anspire`；`mock`/`openai-compatible` 仅开发/测试兼容，D15/D47）。因此把「高并发」说成「星核算力不够、需要本地小模型分担决策推理」不准确，也不符合本设计的「决策不下沉」。
2. **星核自身编排负载的扩展手段是多实例横向扩展**：星核运行时按 D28 拆为接入层、事件与漏斗池、推理池、任务执行池（状态在 Temporal/外部存储），生产化多实例清单（PostgreSQL 权威状态、Redis 易失注册/租约/限流、Temporal 持久工作流、对象存储等）是 MS-10/生产化既有项；星锚感知插件不能替代、也不改变这套扩展路线。
3. **星锚侧小模型的真实收益在感知入口，不在大脑**：

| 瓶颈 | 现状 | 本设计如何缓解 | 不解决什么 |
| --- | --- | --- | --- |
| 网关/模型侧限流（TPM/请求配额）与事件风暴 | 高吞吐日志/指标/告警按原始事件上行 → 星核漏斗 L1、触发器与配额；L2 可选模型当前多依赖 anspire 远端或未实现 | 星锚本地先做提取/分类/摘要/异常预判，只上送**衍生事件/摘要/引用**；本地丢弃低价值噪声，减少上行事件量、漏斗压力与 anspire TPM 消耗 | 不提升 anspire 自身配额，不替代星核的配额/预算/限流（这些仍强制执行） |
| 延迟（本地几十 ms vs 远端几百 ms 至秒级） | 事件需要上行星核再调 anspire 小模型/大模型，网络 + 排队 + 网关延迟；交互/告警初筛常等不及 | 本地插件在星锚侧完成窄任务感知（量级估算：本地数十毫秒 vs 远端数百毫秒至秒级；以实测为准），结果作为衍生事件上行；高优先级候选更快进入漏斗/唤醒 | 不降低星核大模型规划延迟，不绕过漏斗/触发策略/审批；动作执行延迟仍由治理与星锚工具链决定 |
| 大内容传输/存储/敏感度 | 日志洪流、长文档、附件整包上行会占用带宽、星核存储与敏感面；违反「数据重力能贴近则贴近」（v7 §2.5/§9.1） | 原始内容留在系统/星锚；小模型在本地提取结构化字段/摘要/分类/异常分，只上传衍生事件 + 原始引用/摘要（`input_digest`，不含正文） | 不替代原始事件在星锚侧保留期/合规留存；不允许把原始高敏数据上传到星核或外网 |
| 业务定制感官与商业化 | 通用模型对某系统专有日志/单据/术语理解差；系统方希望有自己的感官模型 | 路径 A 让系统方可选在星锚侧跑本系统定制小模型；模型作为系统方 skill 资产；长期可提供侧训练微调服务（概念层见 §6） | 不在本刀落商业服务/训练平台；不改变平台「大脑与治理」核心定位 |

### 1.2 诚实边界：什么时候才值得用本地小模型

- **先确定性规则，后模型**（v7 §5.7）：L1 规则/阈值/白名单/聚合窗口/风暴抑制能解决的不加载小模型；仅当任务确实需要**语义提取/分类/摘要/异常打分**且满足「低延迟、离线、数据不出域、任务窄」时才启用感知模型。
- **不默认加载小通用 LLM**：星锚默认仍为纯 Go 轻量进程，`perception.enabled=false`；未安装插件二进制/模型或配置关闭时零额外常驻内存、零启动依赖。首版不引入常驻大模型推理。
- **不夸大收益**：本地小模型的收益是「减少上送与唤醒、降低感知延迟、把大内容留在本地」，不是让星核推理变便宜或变快；如果某源事件量本来就低、或输出准确率不达标，L1 规则 + 远端 anspire L2 更合适。
- **不降低准确率门槛**：小模型输出带置信度与模型版本，按置信度阈值丢弃/降级；任何对动作的判断仍由星核大模型在治理护栏下完成；感知模型准确率以本地评测集与线上漏斗质量指标（采纳率、误唤醒率、丢弃率）评估，不以「快」替代「对」。

## 2. 插件架构

### 2.1 进程形态：同进程插件 vs 侧车子进程

| 形态 | 做法 | 优点 | 缺点/约束 | 结论 |
| --- | --- | --- | --- | --- |
| A. 同进程插件 | 将推理运行时（如 ONNX Runtime / llama.cpp 绑定、Go plugin 或 cgo 绑定）链接进 `touchpointd`；配置开关控制加载 | 无进程间通信开销、共享内存/队列、部署单文件 | ① 多数原生推理运行时需 cgo/native 库，与开发规范 NC-07「禁止 cgo」及基础星锚纯 Go 轻量卖点冲突；② 基础二进制体积、启动内存、依赖库随运行时增加，老系统不愿被改造/重打包；③ 插件崩溃/内存耗尽会连带杀死常驻星锚通道；④ Windows/Linux 双平台预编译/ABI 打包复杂；⑤ 模型/运行时升级与星锚版本强绑定 | **不作为首版默认**；仅在纯 Go、无 cgo、可证明零基线开销且不增加崩溃风险的极窄场景再评估 |
| B. 侧车子进程（建议） | 可选独立可执行程序（`perception-plugin`）由 `touchpointd` 按配置启动与管理；本地 IPC（Unix domain socket 或 Windows named pipe，回退 127.0.0.1 随机端口）；一次启动随机会话令牌；插件崩溃仅影响感知任务，星锚通道/事件/命令/回执不受影响 | 基础星锚纯 Go、零 cgo、零新增依赖，不启用时与今日完全一致；插件可用 Go/Rust/C++ 任意合适运行时独立打包、按 OS/arch 分发；故障隔离；可单独重启/升级/限内存；本地 IPC 开销毫秒级，仍远低于远端调用 | 多一个可选进程与本地 IPC；需要生命周期/健康/重启/序列化/权限隔离；部署包多一个二进制（仅启用时安装） | **推荐首版形态**；启动方式、二进制路径、IPC 地址与模型资产均可配置；核心只依赖抽象 `PerceptionRuntime` 接口，后续可替换而不改协议/事件 |
| C. 远端助手/集中推理 | 星锚把原始内容发到远端小模型服务或星核 L2 | 星锚侧零算力 | 重新引入跨网延迟、数据出系统、带宽/敏感度问题，与「感知下沉/数据重力」相悖 | 不采用；星核漏斗 L2 的 anspire 小模型路径维持现状，与本插件独立 |

**侧车推荐不改变基础星锚的卖点**：`touchpointd` 仍是一个纯 Go 二进制，不链接原生推理库、不强制安装模型；老系统只配现有 `sources`/`skills`/`tool_contracts` 即可运行。启用感知推理是系统归属方的显式可选动作：安装插件二进制/模型包、在 `touchpoint.json` 增加 `perception` 配置、启动后上报新的能力清单/模型描述。关闭或删除 `perception` 配置即回到纯星锚。

### 2.2 侧车插件接口与本地数据流

```text
业务系统/日志/文件/传感器（系统本地）
        │ 只读采集/订阅
        ▼
touchpointd 感知器/本地事件日志/未确认队列 ──（原有传感器路径不变）
        │
        ├─[perception.enabled=true 且任务匹配]─► 本地感知调度器（每任务有界队列/并发/超时/内存上限）
        │                                              │ 本地 IPC（Unix socket / Windows named pipe）
        │                                              ▼
        │                                    perception-plugin 侧车进程（可选二进制）
        │                                    ├─ 模型运行时（ONNX Runtime / llama.cpp / 其他适配器）
        │                                    ├─ 本地模型文件（来自 skill 版本目录，启动/加载时校验哈希）
        │                                    └─ 无网络、无系统凭证、无 MCP 工具调用权限
        │                                              │ 返回：严格 JSON 结果 + model_id/version/digest + confidence + latency_ms
        │                                              ▼
        │                                    星锚校验：输出 schema/模型引用/置信度/敏感度下限/优先级上限
        │                                    → 分配衍生源 cursor 与 dedup_key
        │                                    → 写入本地事件日志 → 经现有 gRPC 双向流上行 `Event{derivation}`
        └─ 原始传感器事件照常上行（插件故障/超时/关闭时：仅暂停衍生任务，原始路径不受影响）
```

**插件进程与 IPC 约束（设计约定）**：

- 仅监听本机回环/命名管道/Unix socket；不监听外网地址；不接受系统外请求；touchpoint 启动时生成一次性随机 IPC 访问令牌（环境变量或首帧握手），插件不持久化。
- 插件仅接收：`request_id`、`task_id`、`preprocess_type`、`model_ref`（模型 id/version/digest 与本地文件路径/摘要）、`output_schema`、`input`（受配置允许的文本/JSON/引用；默认上限按任务配置，原始大内容尽量以本地引用传递并在插件内读取本地文件，不经网络）、`timeout_ms`。
- 插件返回：`request_id`、`output_json`（符合 `output_schema` 的严格 JSON）、`confidence`（0–1）、`model_id/model_version/model_digest`、`latency_ms`，失败时 `error_class`；不得返回命令、工具名、动作参数、审批建议字段（校验器拒绝）。
- 插件**没有网络访问、系统凭证、MCP client、RequesterToken、星核通道**；它不能发事件、不能调工具、不能写星核；只作为星锚的本地纯计算依赖（按不可信数据处理其输出，星锚和星核都做 schema/边界/注入防护）。
- 模型加载：插件启动/切换模型时读取本地 skill 版本目录中的模型文件，校验 `model_digest`/文件列表摘要；校验失败拒绝加载、该任务禁用并写 `model/load_failed` 审计；已加载内存模型只保留只读数据。
- 故障与降级：插件不可用/超时/队列满/模型校验失败 → 感知任务 `degraded/paused`，丢弃或跳过对应衍生结果（记录计数器/健康状态/审计摘要），**不影响原始传感器事件、命令、回执、心跳**；插件按退避重启，重启成功并校验模型后恢复 `active`；启用/关闭/切换模型触发能力清单更新（`CapabilityManifestChanged`），不重启星锚通道。
- 本地队列与背压：每任务 `max_rps`、`max_concurrency`、`max_queue`、`timeout_ms`、`memory_limit_mb`、`cpu_time_budget_ms`（可选）均由配置限定；队列满优先丢最旧的 `LOW/NORMAL` 感知输入（沿用 DEC-25 优先级淘汰语义），保留 `HIGH/CRITICAL` 输入但受总硬上限约束；推理超时不阻塞原始事件 ack，不影响未确认队列，丢结果计数/告警写指标；不得让推理 goroutine 泄漏或把整个 touchpoint 拖死。

**配置草案（`touchpoint.json` 可选块，下一刀实现才落代码）**：

```json
{
  "perception": {
    "enabled": false,
    "plugin": {
      "command": "<optional-sidecar-binary>",
      "args": [],
      "transport": "npipe",
      "socket": "",
      "start_timeout_ms": 5000,
      "request_timeout_ms": 500,
      "restart_backoff_ms": 1000,
      "max_restarts": 5
    },
    "tasks": [
      {
        "task_id": "journal-classify",
        "source": "os-journal",
        "event_types": ["journal.entry"],
        "preprocess_type": "classify",
        "model_ref": "log-triage@1.2.0#log-classifier@1.0.0",
        "output_schema": "agentos.perception.log_classification.v1",
        "confidence_threshold": 0.6,
        "on_low_confidence": "drop",
        "priority_cap": "NORMAL",
        "sensitivity_floor": "S1",
        "max_rps": 20,
        "max_concurrency": 1,
        "max_queue": 64,
        "timeout_ms": 500,
        "memory_limit_mb": 256,
        "emit_source": "perception.journal-classify"
      }
    ]
  }
}
```

（`transport` 在 Windows 为 `npipe`、Linux 为 `unix`；字段名/默认值下一刀实现前评审，且**旧 `touchpoint.json` 不配置 `perception` 时配置解析/校验/行为完全不变**。`model_ref` 指向同星锚 skill 版本目录中的模型资产，见 §5。）

### 2.3 与 MCP 化原则的两条使用路径（核心关系）

用户特别要求说清：推理能力是否应暴露为 MCP 工具/skill 资源由星核按需调用，与「感知自动产出衍生事件」两条路径并存的关系。设计如下：

| 维度 | 路径 A：自动感知 → 衍生事件（**默认主路径**） | 路径 B：按需 MCP 工具 / skill 资源（**可选、默认关闭**） |
| --- | --- | --- |
| 触发者 | 星锚本地感知器/事件/本地内容，按 `perception.tasks[]` 配置自动触发 | 星核在任务执行中按需调用（代理模型/运行时决定调用工具；仍需治理与 PEP） |
| 传输与形态 | 星锚内插件计算 → 星锚校验 → 现有 Touchpoint Protocol 上行 `Event{derivation}` → 星核漏斗 | 星锚内 MCP 工具层暴露窄任务工具（如 `<system>.perception.extract_fields`），经现有 `Command{action=tool_call}` → 星锚 PEP → MCP 工具执行 → 签名 `Receipt`；**不是新传输/新协议** |
| 与 MCP 化（D31/D32/D40） | 感知事件通道是 Touchpoint Protocol 的 `Event`（D4/D23），不是工具调用，不需要 MCP 化；MCP 作为目标绑定后经 Events 原语承载，语义不变 | 完全遵守 D31/D32/D35/D37：工具由星锚提供、MCP 化、带 `ToolContract`（只读/幂等/权限/敏感度/`mcp_server`/`mcp_tool_name`）；必须绑定在系统方 skill 包的 `bound_tools` 中，星核不持有系统工具/模型权重 |
| 治理与授权 | 只进漏斗/触发策略；触发后仍走星核提案 → `PrepareStep`/`AuthorizeCommand` → 审批（如需）→ `Command` → PEP；无动作授权 | 与普通工具调用同一治理链：星核推理提案 → 治理校验 schema/权限/敏感度/预算/审批 → 下发 Command → 星锚 PEP 复核 → MCP 工具；输出作为**不可信工具返回**做来源标记/净化（R-08） |
| 预算与配额 | 本地插件限额 + 衍生事件占源配额/信用/触发器配额/任务预算 | 与普通工具步骤一样消耗任务 `max_tool_calls`/wall time/预算；本地推理耗时计入该任务墙钟时间；不因是本地模型而免预算 |
| 审计 | `event_type=event`（带模型版本/置信度/来源引用）+ `model` 生命周期审计 | 与普通 `command`/`receipt` 审计一致，另在 `receipt`/`tool` 审计关联 `model_ref`；`model` 生命周期审计同样适用 |
| 数据流与延迟 | 本地预处理结果/摘要少量上行；低延迟；大内容留本地 | 星核显式请求本地工具处理指定输入（通常是小段文本/引用），本地计算后返回结果；仅适合星核任务需要的按需窄任务 |
| 默认/风险 | **推荐默认启用路径（当系统方安装插件并配置任务时）**；不引入星核调用模型的新路径 | **默认关闭**；存在「星核经工具间接使用本地模型、非 anspire」的口径张力（见 §8）；只允许固定 schema 的只读窄任务，禁止通用自由生成/提示词透传/决策代理；已拍板开放但默认关闭（OPEN-02 → DEC-187） |

**建议**：

1. **把路径 A 作为本设计的主路径与默认交付面**：感知模型在星锚本地自动运行 → 衍生事件 → 漏斗；这完全符合「感知下沉、决策不下沉」、v7 §5.7「数据不出域可用本地部署模型」与既有事件协议；基础星锚可无插件运行。
2. **路径 B 默认不暴露**：若某系统确实需要星核在任务中按需调用本地感知（例如对一份文档抽出字段），仅允许系统归属方在 skill 包中显式声明一个**窄任务、只读、固定输入输出 schema、模型版本固定**的 MCP 工具（如 `erp.perception.extract_fields`），并走完整治理/PEP；不提供通用 `perception.generate`/自由 prompt/模型路由工具，避免变成绕过 anspire 的第二模型网关或决策下沉后门。路径 B 开放及边界已拍板（OPEN-02 → DEC-187）：开放但默认关闭，按上述极窄约束执行。
3. **两条路径可共存但互不替代**：同一插件进程/同一模型资产可被路径 A 的本地任务和路径 B 的 MCP 工具复用；路径 A 的自动衍生事件不由路径 B 调用触发，路径 B 的工具返回默认只作工具结果，不自动生成衍生事件（避免一次输入两条事件/重复计数）；若实现需要可显式配置某工具结果同时写入衍生事件，但必须走同一校验/审计/去重并明确计入。

### 2.4 推理运行时选型评估（不锁定实现）

**选型原则**：不锁死运行时与模型格式；首版实现排期由第二个真实业务系统实战驱动，选型 spike 在目标硬件上实测**精度、P95 延迟、RSS 内存下限、启动时间、Windows/Linux 兼容、许可证、无 cgo 基础星锚不变、离线部署**后决定；插件接口隔离适配器（`PerceptionRuntime`）以便替换。

| 候选运行时/形态 | 适用任务与模型格式 | 量化与内存量级（**规划估算，实测标定**） | Windows/Linux 双平台 | 评价 |
| --- | --- | --- | --- | --- |
| **ONNX Runtime（CPU ExecutionProvider）** | 小参数编码器/分类器/序列标注/字段抽取/句向量；ONNX（INT8/UINT8/QDQ/FP16 视内核） | 小模型（数千万参数级）侧车进程 RSS 规划下限约 150–400 MiB（含运行时与模型；实际随模型/线程数浮动）；启动几十 ms–数百 ms | 官方支持 Windows/Linux x64，预编译包成熟，可离线部署 | **推荐优先评估**：分类/抽取/异常打分等窄感知性价比高，CPU 可跑，无生成式幻觉/输出可控；需选合适 ONNX Runtime 版本并核对许可证（MIT） |
| **llama.cpp（GGUF CPU）** | 0.5B–1.5B 小生成模型做摘要/抽取（Q4_K_M/Q5_K_M）；上下文不宜过长 | GGUF Q4 权重 + KV/进程开销约 0.5–2 GiB RSS（0.5B 约 0.5–1 GiB，1.5B 约 1–2 GiB；以实际模型/上下文/线程为准）；启动秒级 | Windows/Linux x64 可编译/预编译，CPU 可运行（GPU 仅可选） | 仅在摘要/生成式抽取确有必要时评估；优先更小/ONNX 抽取模型或 L1/规则；大上下文/大模型不适合星锚默认基线 |
| **其他**（Rust `ort`/`candle`/`tract` 等封装、Go 纯推理实验、Python 原型 worker） | 依生态而定 | 差异大 | 需逐一评估 | 可作 spike 候选或原型（Python 仅原型、不建议生产默认，依赖/安全/打包成本高）；不排除后续纯 Go/Rust 更轻方案；**不锁定** |
| 星核/远端 anspire L2 | 已有漏斗 L2 可选分类/抽取/打分 | 无星锚常驻内存；按 TPM/网络延迟计 | 已验证 | 保留为中央路径；本设计不改变 anspire/漏斗 L2；星锚本地模型不是替代 |

**量化与内存下限建议**：

- 优先量化（ONNX INT8/QDQ、GGUF Q4_K_M/Q5_K_M）；量化后需用本地评测集验证精度下降可接受（分类 F1/抽取准确率不低于基线阈值，由业务系统定）。
- 每任务插件进程设置 `memory_limit_mb`（建议起始 256–512 MiB；生成式/大模型按实测调高），超限拒绝加载或触发 OOM 保护，禁止拖垮星锚；基础星锚未启用插件时常驻内存为 0 增量（纯 Go 进程不变）。
- 延迟：本地 IPC + CPU 推理目标数十毫秒级（典型小分类/抽取）；请求超时与并发上限由插件配置强制；慢模型降级为只处理高优先级或暂停。
- 模型文件格式/运行时均作为**可选插件包**随系统方部署，星核不携带/不下载模型权重；平台可提供经评估的运行时/模型清单与签名摘要，不强制绑定单一供应商。

### 2.5 能力清单与协议兼容（摘要，协议细节见 §3）

- 插件启用时，星锚在 `CapabilityManifest` 增加可选 `models[]`（模型描述：`model_id/model_version/model_digest/skill_id/skill_version/skill_digest/format/quantization/preprocess_types/runtime/size_bytes/memory_floor_mb/owner_dept`），并增加衍生事件源 `events[]`（`origin="derived"`、`derived_from_sources[]`、对应 `schema_id/schema_version`、`priority_default`、`sensitivity_default`）；未启用插件的清单不出现这些字段，旧端行为不变。
- 协议字段一律**只增可选字段号**（`Event.derivation=16`、`EventSource.origin/derived_from_sources`、`CapabilityManifest.models=13`、`SkillIndex/SkillSummary` 可选模型描述）；不删除/不改既有字段号与语义。下一刀实现必须用新旧端兼容测试验证清单签名（`ManifestVersionBytes` 确定性 proto 序列化包含新字段时旧端可验签/旧端不发送新字段时新端兼容）；若发现旧端无法验证含新字段的清单，则以能力协商 `perception.v1` 门控：旧星核不广告能力时星锚不发送衍生事件/模型清单字段（保留本地插件但不生效），不得破坏旧端。
- 星核不持有模型权重、不新增持久目录（D33）；仅运行时注册保存模型描述与事件源索引，重启由星锚重连/清单重建；模型正文/权重只在星锚侧按 `FetchSkill`（仅文件摘要，不传权重）与 skill 历史版本管理。

## 3. 衍生事件协议

### 3.1 `Event` schema 扩展（`tp.v1` 只增字段）

现有 `Event`（`proto/touchpoint/v1/touchpoint.proto` 字段 1–15：`event_id, touchpoint_id, source, schema_id, schema_version, cursor, dedup_key, priority, sensitivity, occurred_at_ms, payload, trace_id, replay, entity_id, event_type`）保持不变，新增可选子消息：

```proto
message EventDerivation {
  string preprocess_type = 1;
  string model_id = 2;
  string model_version = 3;
  string model_digest = 4;
  double confidence = 5;
  repeated SourceEventRef source_events = 6;
  string plugin_id = 7;
  string plugin_version = 8;
  string runtime = 9;
  int64 latency_ms = 10;
  string input_digest = 11;
  string skill_ref = 12;
}

message SourceEventRef {
  string event_id = 1;
  string source = 2;
  int64 cursor = 3;
  string dedup_key = 4;
  string digest = 5;
}

// Event 既有字段 1–15 不变，新增：
EventDerivation derivation = 16;
```

| 字段 | 语义与约束 |
| --- | --- |
| `preprocess_type` | 枚举（字符串约束）：`extract`（内容/字段提取）、`classify`（分类/路由标签）、`summarize`（摘要）、`anomaly_predict`（异常预判/评分）；禁止 `decide`/`authorize`/`action` 等动作语义；未知值拒收 |
| `model_id` / `model_version` / `model_digest` | 产生该结果的模型标识、语义化版本（SemVer）与内容摘要（`sha256:` 开头，需与 skill 包清单一致）；必填；缺一不可 |
| `confidence` | 模型置信度 0.0–1.0（有限数，非 NaN/Inf）；插件须给出校准后的值；低于配置阈值按任务策略丢弃或降级为低优先级；审计/展示可见 |
| `source_events[]` | 原始事件引用（可多条，聚合窗口场景）：`event_id/source/cursor/dedup_key/digest`；若原始内容仅在星锚本地、未上行星核，仍用本地事件引用/摘要（`input_digest`）表达，星核保存引用但不要求持有原文明文 |
| `input_digest` | 输入内容/引用的摘要（不含原文明文）；用于审计/防篡改/重放核对，不用于恢复大内容 |
| `plugin_id` / `plugin_version` / `runtime` | 可选执行来源标识（供观测/排障/审计）；不参与授权 |
| `latency_ms` | 本地插件推理+IPC 延迟（毫秒）；用于本地成本/质量度量，不计入星核 anspire token/cost |
| `skill_ref` | 模型资产所属 skill 版本引用（如 `log-triage@1.2.0#sha256:...`）；与能力清单/历史版本一致，用于审计重放取回当时模型版本 |

**示例（衍生事件 JSON，展示 payload + derivation；外层经既有 `tp.v1` gRPC 上行，非新协议）**：

```json
{
  "event_id": "evt-derived-0123456789ab",
  "touchpoint_id": "cabin1-vm",
  "source": "perception.journal-classify",
  "schema_id": "agentos.perception.derived.v1",
  "schema_version": "1",
  "cursor": 17,
  "dedup_key": "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
  "priority": "NORMAL",
  "sensitivity": "S1",
  "occurred_at_ms": 1798560000000,
  "event_type": "perception.journal.entry_classified",
  "entity_id": "host-01",
  "payload": {
    "category": "auth_failure",
    "severity_score": 0.82,
    "summary": "sshd repeated authentication failures from 10.0.0.5",
    "extracted": {"unit": "sshd.service", "count": 5}
  },
  "derivation": {
    "preprocess_type": "classify",
    "model_id": "log-classifier",
    "model_version": "1.0.0",
    "model_digest": "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
    "confidence": 0.86,
    "source_events": [
      {
        "event_id": "evt-source-0123456789ab",
        "source": "os-journal",
        "cursor": 123,
        "dedup_key": "sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210",
        "digest": "sha256:abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
      }
    ],
    "plugin_id": "touchpoint-perception-onnx",
    "plugin_version": "0.1.0",
    "runtime": "onnxruntime-cpu",
    "latency_ms": 14,
    "input_digest": "sha256:00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff",
    "skill_ref": "log-triage@1.2.0#sha256:00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"
  }
}
```

（示例值均为占位；实际 `payload` 由 `schema_id` 约束，星锚与星核都做严格 JSON schema 校验，不接受任意字段/动作指令。）

### 3.2 源、游标、去重与本地校验

- **独立衍生源**：每个感知任务配置唯一 `emit_source`（规范化如 `perception.<task_id>`，不得与已有传感器源冲突），在能力清单 `events[]` 以 `origin="derived"`、`derived_from_sources[]` 声明；拥有自己的单调 `cursor`（沿用星锚本地事件日志与星核 `acked_cursor` 续传/信用/去重机制）。原始事件引用在 `derivation.source_events[]` 中，保留原始 `source/cursor/event_id` 以便审计与本地重放。
- **`event_type`/`schema_id`**：约定 `schema_id="agentos.perception.derived.v1"`、`schema_version="1"`，`event_type="perception.<task_or_kind>.<result>"`（或配置的 `event_type`）；payload 符合任务 `output_schema`。原始内容不放入 payload；需要引用时放本地引用/摘要。
- **`dedup_key`**：`sha256(source + "|derived|" + source_ref_key + "|" + model_id + "@" + model_version + "#" + model_digest + "|" + preprocess_type)`；同一输入事件在同一模型版本上重试/重放不重复产生新事件（at-least-once + 幂等）；换模型版本产生新去重键（新版本感知结果可区分，审计可还原）；星核按 `dedup_key` + `(source,cursor)` 双重去重。
- **校验**：星锚在发射前校验 schema/字段/模型引用必须与当前已加载且校验通过的模型描述一致、置信度范围、敏感度下限、不包含动作/工具字段；不合格丢弃（本地计数 + 摘要审计，不发送）。星核在 L0 再次校验：`derivation` 字段齐全、模型引用与注册/清单一致（若未知模型/版本或摘要不符 → 拒绝入事件日志并写 `event`/拒绝审计与计数），防止伪造/错配衍生事件。
- **原始事件引用可追溯**：若原始事件已上行（如传感器事件），星核事件日志可按原始引用关联；若原始内容仅本地保留（日志洪流不整体上送），星核只保存引用/`input_digest`，需要重放推理时回到星锚本地按 skill/模型历史版本与本地事件日志处理（符合数据重力与 D39，不把大内容复制到星核）。

### 3.3 进漏斗的优先级、敏感度与预算口径

1. **进入漏斗的路由**：衍生事件与传感器事件走同一 `Event` 入口：L0 接入（schema/游标/去重/优先级/敏感度）→ L1 规则/阈值/聚合/风暴抑制 → **跳过 L2 模型层**（`derivation != nil` 时不再把衍生事件送 L2 分类/抽取模型，避免模型递归、重复成本与自我放大）→ 按 Trigger Policy 决定是否生成意图/任务（L3 唤醒）。无 Trigger Policy 命中时仅更新态势/审计/索引，不唤醒星核。
2. **优先级**：
   - 默认 `priority = min(原事件优先级, task.priority_cap)`（`min` 按 LOW=1..CRITICAL=4 取较低级）；若来源不是带 priority 的事件（如本地文件/长文本），使用任务 `priority_default` 后再应用 `priority_cap`；模型输出不参与决定优先级（插件返回中的任何优先级建议忽略/校验拒绝）。
   - 默认 `priority_cap` 建议不高于 `NORMAL`（异常预判任务经系统方显式配置可到 `HIGH`）；`CRITICAL` 必须由系统方显式配置且仍受 Trigger Policy/配额/急停约束，不允许模型自行抬高。
   - 低置信度：默认 `confidence < confidence_threshold` 时丢弃（只写本地计数/汇总审计，不发衍生事件）；可选 `on_low_confidence=emit_low` 以 `LOW` 优先级发送并保留 `confidence` 供证据；阈值由业务系统按本地评测集标定。
3. **敏感度只升不降**：`effective_sensitivity = max(原事件 sensitivity, task.sensitivity_floor, 模型输出建议的敏感度（若有）)`；任何情况下不得低于原事件敏感度；若原事件/任务未声明敏感度，按安全默认 `S3`（fail-closed）；高敏原始内容不上送，衍生 payload 也必须通过子模型输出 schema 过滤敏感原文（仅摘要/分类/提取字段）。
4. **预算与配额（无免费旁路）**：
   - **本地侧（星锚）**：每任务本地限额 `max_rps`、`max_concurrency`、`max_queue`、`timeout_ms`、`memory_limit_mb`（可选 `cpu_time_budget_ms`）；本地推理消耗记 `latency_ms` 与插件/星锚指标（`agentos.perception.inferences{task,status}`、`agentos.perception.latency_ms`、`dropped`），不计入星核 anspire 的 `max_tokens/max_cost_usd`（本地无远端 token 成本；未来商业计费另议）。队列满淘汰低优先级（DEC-25 语义），超时丢弃结果不影响原始事件。
   - **星核侧**：衍生事件占用所属源 `quota_per_min`/信用窗口/事件日志与保留期；若触发任务，照常消耗触发器 `wakeup_quota_per_min`、`wakeup_total_limit`、`max_wakeups` 及任务 `budget{max_tool_calls,max_wall_time_ms,max_tokens,max_cost_usd,max_wakeups}`，并受急停/接管/冷启动/风暴抑制约束。星核不因来源是本地模型而减免任何配额。
   - **策略可过滤**：Trigger Policy 条件与漏斗规则支持按 `event_type`/`schema_id`/`source`/`priority`/`sensitivity` 及新增 `derivation.*`（`model_id`、`model_version`、`preprocess_type`、`confidence`）匹配（下一刀扩展 `FieldValue`/条件解析，仍只读字段），系统方可按模型版本/置信度阈值控制唤醒成本；L1 规则与 `TriggerPolicyUpdate`/`BudgetUpdate` 既有框架不变。
   - **无原始大内容预算豁免**：大内容在星锚本地处理，不占星核事件存储/带宽；只上送压缩后的衍生事件，但衍生事件自身仍受限，不得以「摘要小」为由绕过速率/队列/唤醒配额。

### 3.4 审计字段与可追溯链

需求：**模型版本必须可追溯到审计链**。设计（下一刀实现，旧记录/哈希算法不变）：

1. **审计记录新增可选字段**（`core/audit.Record` append-only，`omitempty`，旧记录缺省不参与哈希变化）：
   - `model_id`、`model_version`、`model_digest`（必填于衍生事件相关审计；
   - `derivation_type`（`extract/classify/summarize/anomaly_predict`）、`confidence`（0–1）；
   - 复用既有 `AssetRefs` 记录 `skill_id@version#digest`（模型资产所属 skill 版本）与 `TouchpointID`/`TraceID`；无模型版本时字段省略，不影响其他审计。
2. **事件审计**（既有 `AuditConsumer` 写 `event_type=event`、`decision=ingested`）：
   - 顶层带上 `model_id/model_version/model_digest/derivation_type/confidence`；`Detail` 追加结构化摘要字段（固定 JSON 或 `k=v` 受控格式，建议固定 JSON）：`derived=true`、`preprocess_type`、`source_event_refs[]`（仅 id/source/cursor/digest）、`plugin_id/plugin_version/runtime`、`latency_ms`、`input_digest`、`skill_ref`；**不写原始日志/正文/模型输入全文**。
   - 普通传感器事件 `model_*` 字段为空、Detail 与现行格式兼容（旧解析/哈希链验证通过）。
3. **模型资产生命周期审计**：新增只增事件类型 `model`（`event_type=model`），记录 `registered/published`（skill/模型版本、digest、owner）、`verified/loaded`（插件/星锚本地加载校验）、`activated`（切换当前版本）、`load_failed/digest_mismatch`（fail-closed）、`fine_tuned_candidate`（概念接口，记录本地训练产物摘要/配方版本，不写训练数据）；字段含 `model_id/model_version/model_digest/skill_ref/touchpoint_id/principal`，Detail 固定 JSON，不写权重/数据内容。
4. **任务与 Manifest 关联**：由衍生事件触发创建的任务，`TaskStartRequest.EventID/EventContext` 保留衍生事件引用；`Manifest`/任务审计记录 `trigger_event_id` 与模型引用（`model_id/version/digest`，可放 `refs[]`/`AssetRefs` 或 `Detail`），使「任务→触发衍生事件→模型版本→原始事件引用」在审计链上可逆追查。重放时取审计记录中的模型版本摘要与衍生事件快照；需要重新推理时由星锚按 D39 历史版本取回当时模型。
5. **不可篡改**：沿用既有 append-only 哈希链、`audit.failure_mode`（outbox/block）与 `GET /hub/v1/audit` 链校验；衍生事件审计写入失败也遵循 outbox/block（block 模式不得静默成功入漏斗）。模型版本字段参与 `record_hash`（新记录），旧记录哈希不变。

## 4. 治理边界（可测试的不变量）

### 4.1 核心不变量

**边缘模型输出 = 感知输入 ≠ 动作授权**。星锚侧感知模型只产生「事实/候选/摘要/分数」作为衍生事件；它没有工具调用、没有命令、没有审批票据、没有凭证、没有星核通道。任何动作（只读工具调用与否、写操作、不可逆操作）仍只能由星核推理产生提案，经星核运行时治理组（权限/敏感度/预算/审批/急停/接管）与星锚本地 PEP 校验后下发执行；这与既有链路一致（D27/D28/D30/D36/D37、INV-09、SD DEC-28/30 相关状态机与预算策略）。

```text
传感器/原始事件/本地内容
  → [可选] 星锚感知模型（仅提取/分类/摘要/异常预判，本地处理）
      → 衍生事件（Event.derivation）
          → 星核 L0/L1 漏斗（跳过 L2 模型）
              → Trigger Policy → Task（意图）
                  → 星核推理（anspire）产出结构化提案
                      → 治理关口 PrepareStep/AuthorizeCommand（权限/敏感度/预算/审批/急停）
                          → [如需] 人工审批
                              → Command → 星锚 PEP 复核 → MCP 工具执行
                                  → 签名 Receipt → 对账 → 审计
（任何一步都不存在「衍生事件直接变 Command/工具调用/审批通过」的边）
```

### 4.2 可测试规则（TR-xx，下一刀实现/评审必须逐条验证）

| 规则 | 不变量 | 落地位置与测试方式 |
| --- | --- | --- |
| TR-01 | 衍生事件 schema **不允许**包含 `action`、`tool_name`、`command_id`、`approval`、`requester`、`params` 或审批票据字段；payload 仅符合任务 `output_schema`；非法字段/动作语义字段在星锚发送前与星核 L0 双层拒绝 | 插件返回/事件构造单测：注入 `{action:"tool_call",tool_name:"...",params:{...}}` 被拒绝或剥离；漏斗/触发器仅能 `StartTask`，不能直接调用 `gateway.SendCommand`（代码审阅 + 单测） |
| TR-02 | 边缘模型输出、插件返回、衍生事件 payload 均**不构成授权**；不得因置信度 1.0 或 `approval=true` 类字段减免审批/跳过治理；写操作默认审批、不可逆双人、无自审批豁免不变 | 治理回归：衍生事件触发写工具任务仍按 DEC-08/DEC-10 走审批；`PrepareStep`/`AuthorizeCommand` 拒绝绕过；PEP 拒绝无令牌/无审批凭证命令 |
| TR-03 | 插件侧车无网络、无系统凭证、无 MCP client/RequesterToken、不能直连星核/发事件/调工具；只通过本地 IPC 接收输入并返回 JSON；输出按不可信数据处理（净化/来源标记，R-08） | 假插件测试：尝试拨号/调用工具/发事件失败；星锚只从自身通道发事件；payload 无原始凭据/令牌；进入推理上下文前有 untrusted 包装/净化（既有 guard 测试扩展） |
| TR-04 | 衍生事件必填 `model_id/model_version/model_digest/preprocess_type/confidence/source_events[]`（或 `input_digest`）；缺失/超界（confidence ∉ [0,1] 或 NaN）/未知 `preprocess_type`/模型引用与清单不符 → 拒收/丢弃，不写入事件日志、不触发任务，写拒绝计数/审计 | 协议单测/星核 L0 校验：逐字段缺失/伪造证书/版本不符/NaN/负值；sink 无事件、漏斗无触发、计数/审计正确 |
| TR-05 | 敏感度单调不降：`effective_sensitivity = max(原事件, 配置 floor, 模型建议)`，未知默认 S3；优先级 `<= priority_cap` 且模型不能自行设优先级；低置信度按策略丢弃/降级 LOW | 表驱动测试覆盖 S0–S3、priority_cap、confidence 阈值边界；高敏源不允许低敏衍生输出 |
| TR-06 | 衍生事件不再进入 L2 模型：L2 仅在 `derivation==nil` 时运行；衍生自衍生的二次推导默认拒绝（`derivation_depth` 上限 1，除非显式白名单配置但首版不启用）；防模型自我循环与成本放大 | 漏斗单测：带 `derivation` 的事件 L2 不调用；二次衍生被拒并计数；无模型死循环 |
| TR-07 | 模型完整性：插件加载模型前校验文件列表/`model_digest` 与 skill 清单/签名一致；不一致 fail-closed（不加载、不产生衍生事件、任务 `degraded`、审计 `model/load_failed|digest_mismatch`）；原始传感器事件/通道仍工作 | 篡改模型文件测试：拒绝加载/不产生衍生事件；审计链含失败记录；传感器事件继续上行 |
| TR-08 | 预算/配额不豁免：衍生事件消耗源配额/信用/事件日志/触发唤醒配额/任务预算；本地插件 `max_rps/max_concurrency/max_queue/timeout/memory_limit` 强制；无免费触发/无绕过配额路径 | 配额/背压单测：衍生事件超源配额/触发器配额被拒或限流；本地队列满按优先级淘汰；`BudgetUpdate`/估算成本仍计 |
| TR-09 | 插件故障隔离：杀死/挂起侧车，`touchpointd` 通道心跳/事件/命令/回执不受影响，衍生任务降级暂停，重启后恢复；不阻塞原始事件 ack；不因插件 OOM/慢请求拖垮星锚 | 故障注入 E2E：kill -9/超时/持续 500/内存超限；断言通道 active、原始事件连续、衍生事件暂停并计数/审计、恢复后继续 |
| TR-10 | 模型版本可追溯/可回放：衍生事件 + `event` 审计顶层含 model_id/version/digest/derivation_type/confidence 与 skill_ref；模型发布/加载/切换/失败有 `model` 审计；历史 skill 版本（D39）可取回当时模型描述/摘要；审计链 `valid=true`；按记录能定位到当时模型版本 | 审计链测试：伪造/修改模型版本导致对不上清单；`GET /hub/v1/audit` 链验证；历史版本 `DescribeSkill/FetchSkill` 返回对应模型摘要；重放引用版本一致 |
| TR-11 | 数据不出系统：衍生事件 payload/审计/日志不含原始大内容/训练数据/权重；本地训练产物不自动上传；星核不持久保存模型权重 | 集成测试+schema/泄漏扫描：上行帧/审计记录不包含原始日志正文或模型二进制；`core/assets`/`core/store` 无权重桶/文件；训练数据目录仅本机可读 |

### 4.3 与 DEC-28/30（及 v7 D28/D30）的关系说明

- 用户来件中的「DEC-28/30 治理是关口」在仓库编号中需区分：**v7 D28** 是星核运行时进程池与状态外置，**v7 D30** 是五组确定性程序（管道、过滤与关联、治理、编排、态势与记忆；治理是关口见 D36/INV-09）；**SD DEC-28** 是取消与状态机扩展，**SD DEC-30** 是策略/预算下发与本地预筛。四者均与本设计无冲突：
  - D28/状态外置不变：模型权重/训练数据留在星锚，星核不新增权重存储桶/目录；插件是可选的星锚本地计算部件，不新增星核进程池/服务。
  - D30/D36/INV-09 治理关口不变：衍生事件只进入漏斗/触发策略、只创建任务意图；`PrepareStep/AuthorizeCommand`、审批、PEP 仍是所有工具调用的必经路径。
  - SD DEC-30 的 `TriggerPolicyUpdate`（`filter_json.prefilter`）与 `BudgetUpdate` 本地预筛/预算是既有确定性护栏；本设计把它扩展为「可选本地感知模型预筛」，同样受星核策略/配额控制、不得越权，且衍生事件不豁免预算；原规则预筛仍优先，关掉 `perception` 即回到原 DEC-30 行为。
  - SD DEC-28 取消/状态机/急停语义不变：插件任务受星锚停机/取消/急停边界约束；感知插件不得在急停/接管期间产生新动作（衍生事件仍受星核触发与治理门控；本地推理不改变急停状态）。

## 5. 模型资产管理（系统方拥有的 skill 资产）

### 5.1 所有权与存放位置

- **模型 = 系统归属方拥有的 skill 资产**：模型权重与训练数据/配方由系统方（星锚 `owner_dept`/系统归属方）拥有；星锚是唯一事实来源；星核不持久保存权重/模型文件，只保存运行时注册中的模型描述（`model_id/version/digest`）与任务级引用（D7/D32/D33）。
- **物理归属**：模型文件作为 skill 包版本内容的一部分，存放在星锚私有 skill 存储的版本目录内（`<skills.store_dir>/<skill_id>/<version>/models/...`），与 `manifest.json`、`SKILL.md`、`procedure.json` 同版本不可变；`SkillPackage` 的文件摘要列表和包摘要覆盖模型文件；D39 的历史版本保留直接覆盖模型权重（非 current 版本不可覆盖；清理按保留期且不删 current/在用/审计窗口内版本）。
- **星核资产注册表边界**：`core/assets` 只保留星核自有资产（Prompt/Rule/Policy/知识引用/Model Profile/Eval Set/Trigger Policy 等）；**模型权重不进入 `core/assets`**；`Model Profile` 是星核推理路由/档位配置，与星锚感知模型资产不是同一概念，避免命名混淆（DEC-131 展示区分「星核模型档位」与「星锚感知模型」）。

### 5.2 skill 清单与模型描述扩展（只增可选字段）

`SkillManifest`（`manifest.json`）新增可选 `models[]`（旧 skill 包不含则行为不变）：

```json
{
  "skill_id": "log-triage",
  "version": "1.2.0",
  "name": "日志分级感知",
  "models": [
    {
      "model_id": "log-classifier",
      "model_version": "1.0.0",
      "model_digest": "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
      "relative_path": "models/log-classifier.onnx",
      "format": "onnx",
      "quantization": "int8",
      "preprocess_types": ["classify"],
      "input_schema": "agentos.perception.log_input.v1",
      "output_schema": "agentos.perception.log_classification.v1",
      "runtime": "onnxruntime-cpu",
      "size_bytes": 12345678,
      "memory_floor_mb": 256,
      "owner_dept": "it-ops"
    }
  ]
}
```

- 模型文件位于 skill 版本目录内，受 `loadPackage` 的符号链接/越界拒绝与文件摘要校验保护；`model_digest` 是模型文件集合的规范摘要（文件路径+sha256+size，算法与 `sign.PackageDigest` 同源或专用 `ModelDigest`，实现时固定并测试）；`skill package digest` 同时覆盖 `manifest.json` 与模型文件，使模型版本与 skill 版本强绑定。
- **实施注意（下一刀）**：现有 `loadPackage` 用 `os.ReadFile` 读入全部文件计算摘要；模型权重可能几十 MB–数 GB，必须改为流式 SHA-256 且 `SkillDocument.file_digests` 仅返回模型文件路径/摘要/大小，不返回二进制；`SkillDocument`/`FetchSkill` 不在 L3 返回权重正文；星核只读 `CapabilityManifest.models[]`/`SkillIndex.models[]`/`SkillSummary.models[]` 元数据。
- **协议扩展**（只增字段号，默认缺省不改变旧端）：`CapabilityManifest.models=13`（`ModelDescriptor` 列表）、`EventSource.origin/derived_from_sources`（字段 9/10）、`SkillIndex.models=15`（或 `model_refs[]`）、`SkillSummary.models=21`；`SkillDocument` 通过既有 `file_digests` 携带模型文件摘要，不增二进制传输。实现须做新旧端清单验签/兼容测试；如旧端无法兼容则用 `perception.v1` 能力门控（§2.5）。
- 星锚清单 `SkillSummary/SkillIndex` 的 L1/L2 元数据可供星核/控制台展示模型版本/摘要/preprocess 类型/内存下限，不含权重；历史版本 `DescribeSkill/FetchSkill`（D39）返回对应模型描述与摘要供审计重放核对，权重只在星锚本地按历史版本目录加载。

### 5.3 模型注册、版本、切换与保留

1. **注册/发布**：系统方把模型文件与 `manifest.json` 的新 skill 版本放入 `skills.source_dir`（或调用 `PublishSkills`）→ 星锚复制到私有存储版本目录、校验路径/摘要/模型字段与清单签名 → 重签 `CapabilityManifest` → `CapabilityManifestChanged` 上行 → 星核校验签名/模型描述/digest 并刷新运行时注册；旧版本保留。发布/切换/校验失败写 `event_type=model` 审计。
2. **版本不可变**：`(skill_id, version)` 不可覆盖；模型 `model_id` 稳定、`model_version` 语义化版本、`model_digest` 内容摘要；变更模型=发布新 skill 版本（因为 skill 版本与模型绑定，D39 历史版本机制才可追溯）。不允许原地替换模型文件绕过版本（摘要/加载校验会拒绝）。
3. **切换与回滚**：`skills.current` 指向新版本；在途任务按 `skill_ref`/版本+摘要固定（D39/PreparePlan），新感知任务使用新模型版本；插件热加载新模型（旧请求保留旧模型引用）；回滚到旧 skill 版本只需把 current 指回旧版本（若仍在保留期）；模型版本切换后的新衍生事件因 `model_version/digest` 进入 dedup/审计，可与旧版本区分。
4. **保留**：默认沿用 `retention.skill_history_retention_days=180`，但模型权重体积大，不能假定 180 天适合所有模型；需支持按模型/总容量上限与保留期配置（至少覆盖审批挂起 + 审计重放窗口，D39 口径）；清理任务只删除非 current、非在途引用、超出保留期且未被审计重放窗口引用的版本，并记录清理审计/指标。**存储容量/保留期已拍板（§9 OPEN-07 → DEC-167）**。

### 5.4 数据不出系统的数据流图（微调/日常感知）

```text
┌──────────────────── 系统边界（系统归属方信任域 / 星锚侧）────────────────────┐
│ 业务系统 / 日志 / 文件 / 事件源（原始数据；可含敏感内容）                         │
│      │ 只读采集/订阅（不改造老系统，沿用星锚适配器）                              │
│      ▼                                                                          │
│ 星锚本地：原始事件日志 / 知识样例 / 训练数据工作区（本地磁盘，权限受控）           │
│      │                            │                                             │
│      │ 日常感知（路径 A）           │ 微调任务（§6，可选、系统方发起）              │
│      ▼                            ▼                                             │
│ 感知插件侧车（本地 CPU/NPU/GPU；读取本地模型/内容）   本地训练器/配方             │
│      │ 只输出衍生事件（摘要/抽取/分类/置信度/引用）       │                       │
│      ▼                                                   ▼                       │
│ 星锚校验/签名 → skill 版本 + 模型文件 + 模型清单（本地不可变存储，D39）           │
│      │ 仅上行：衍生事件 + Event.derivation + CapabilityManifest 元数据 + 审计      │
└──────┼──────────────────────────────────────────────────────────────────────────┘
       │ 唯一跨边界流量：Touchpoint Protocol（gRPC 双向流；无原始训练数据、无模型权重、无原始大内容）
       ▼
星核运行时：L0/L1 漏斗（跳过 L2）→ Trigger Policy → 任务推理（anspire）→ 治理/审批 → Command → 星锚 PEP
       │
       ▼
审计链 / 态势 / 内存/资产引用（仅模型描述、摘要、引用与审计，不存权重/训练数据）
```

- 平台商业层不在此边界内接收原始数据；若未来提供托管训练服务，必须另行用户拍板并定义数据驻留/隔离方案（本设计不默认任何数据上传）。
- 训练数据清单（路径、样本数、标签 schema、摘要）保存在本地；审计仅记录脱敏摘要/版本/任务状态，不记录样本正文。

## 6. 微调服务接口边界（概念层，商业形态）

> 本节仅定义商业层接口边界，不在本刀实现、不改变当前内部平台代码/部署；商业定价、合同、SLA 不在技术设计内。

### 6.1 角色与职责

| 角色 | 职责 | 数据/模型权利 |
| --- | --- | --- |
| 系统归属方（Owner） | 拥有系统数据与定制模型；发起/批准微调任务；定义标签与验收；决定发布/回滚模型版本 | 数据与模型所有权归系统方；训练数据不出系统 |
| 星锚（`touchpointd` + 感知插件/本地训练器） | 本地读取数据、执行训练/评测、校验产物、签名并发布 skill 版本、加载/推理 | 数据本地存储；模型打包为 skill 版本并签名 |
| 平台商业服务 | 提供大脑与治理产品、可选训练器/配方/评测工具、模型格式/运行时兼容认证、可选联合签名/许可证；平台卖大脑和治理 | 默认不接收原始训练数据/权重；仅接收经所有者同意的状态/指标（可选最小遥测） |
| 生态伙伴 | 开发/交付各系统定制感官 skill/模型包（可基于平台工具链） | 按与系统方/平台合同交付，数据仍归系统方 |
| 星核运行时 | 接收模型描述/衍生事件/审计；不发起微调、不下载权重、不持有训练数据 | 仅模型元数据/摘要/引用 |

### 6.2 训练任务由谁发起、算力在哪、流程边界

- **发起与批准**：默认仅**系统归属方**可在本地发起训练任务并批准发布（双人/审批可按系统方治理要求配置）；平台商业服务可提供配方/模板/工具，但**不得在系统方未授权时读取数据或自动发起训练**；星核不得自动把任务/审计数据回灌为训练任务（无自动闭环训练）。
- **算力位置**：训练在**系统侧/星锚本地环境**（本地 CPU/GPU/NPU 或系统方私有算力）执行；平台提供的训练器/配方以离线安装包/镜像签名分发；数据、特征、标签、评测集均留在系统边界内；不提供默认上传数据到平台/star core 的训练通路。
- **概念任务输入（本地接口，不新增星核网络协议）**：

```json
{
  "job_id": "ft-job-0123456789ab",
  "owner_dept": "it-ops",
  "skill_id": "log-triage",
  "base_model_ref": "log-classifier@1.0.0#sha256:...",
  "dataset_manifest": {
    "local_path": "<system-local-path>",
    "split": {"train": 8000, "eval": 1000},
    "label_schema": "agentos.perception.log_labels.v1",
    "content_digest": "sha256:...",
    "retention_days": 30
  },
  "recipe": {"name": "lora-classifier", "version": "1.0.0", "digest": "sha256:..."},
  "resources": {"accelerator": "cpu", "memory_mb": 2048, "wall_time_ms": 3600000},
  "target": {"format": "onnx", "quantization": "int8"},
  "initiator": "user/it-ops-owner",
  "approval_ref": "local-approval-..."
}
```

- 训练流程：本地数据准备 → 本地训练（可选 LoRA/全量微调，小模型优先）→ 本地评测（准确率/F1/延迟/内存/置信度校准）→ 产物 `ModelManifest` + 评测报告 + 模型卡（含 base model/recipe/data digest/labels/限制）→ 系统方批准 → 星锚签名并发布新的 skill 版本 → `CapabilityManifestChanged` → 星核元数据注册；不通过评测/未批准则留在本地候选区，不激活。
- 训练数据与标签不出系统；平台可提供评测协议/阈值建议；若商业上未来要做托管微调服务（平台侧算力），必须先由用户另行拍板数据驻留/隔离/合规方案（不在当前设计内）。

### 6.3 产物签发与校验（模型完整性哈希进审计）

1. **完整性摘要**：模型文件逐文件 SHA-256 → `model_digest`（模型资产内容摘要）；`manifest.json`/skill 文件列表 → 现有 `PackageDigest`；两者均写入 skill 清单与 `CapabilityManifest.models[]`。
2. **签名链**：
   - 星锚使用星锚身份密钥（现有 `touchpoint.key`）签名 `CapabilityManifest`（现有 `sign.PrepareManifest` 机制），把模型描述+摘要+skill 版本绑定到 `touchpoint_id` 身份；
   - 可选平台/训练器联签（若平台商业认证要求）：平台对模型清单/评测报告签 `attestation`，作为附加字段/旁路签名，**不替代**星锚清单签名；系统方决定是否要求联签；
   - 候选模型激活前，星锚校验文件摘要；星核 `VerifyManifest` 校验清单签名与 `model_digest` 格式；插件加载模型时再次校验文件摘要（防发布后本地篡改/替换）。
3. **审计记录**：`model` 审计记录 `registered/published/verified/activated/load_failed/digest_mismatch` + `fine_tuned_candidate`（可选）记录 `model_id/model_version/model_digest/skill_ref/recipe_digest/dataset_digest`（仅本地摘要，不含样本/权重）；衍生事件的 `event` 审计与任务审计带同一模型版本/摘要，审计链可还原「哪次训练/哪个 skill 版本产出的哪个模型驱动了哪条衍生事件/任务」。
4. **校验失败处置**：文件摘要/清单签名/模型引用不匹配 → 拒绝加载/发布/切换，写 `model` 审计（`digest_mismatch`/`verify_failed`），任务 `degraded`；已加载旧版本不受影响或按配置回滚；不产生未验证衍生事件。

## 7. DEC 登记、architecture-v7 概念增补建议与 roadmap 增量

### 7.1 DEC-140 登记（已写入 SD §10）

`DEC-140`：星锚感知推理扩展设计定稿（R-22；用户 2026-12-30 08:22/08:26 提出「星锚加小参数模型推理能力」，口径账本 `ws-1046024a77`；本刀只设计不改代码）。要点：感知下沉、决策不下沉；侧车插件推荐（基础星锚纯 Go 零侵入）；路径 A 自动衍生事件主路径 + 路径 B 按需 MCP 工具/skill 资源默认关闭；`Event.derivation` 协议与优先级/预算/审计；模型=系统方 skill 资产（D39）；微调服务商业概念（数据不出系统）；与 D9/D15/D47、D1、D39 的张力如实登记；待第二个真实业务系统实战驱动排期；本刀仅文档，未改代码、未部署、VM 零变更。

### 7.2 architecture-v7 概念层增补建议（本刀不改 v7 正文，待用户确认后落）

**建议：不新增「星体」级顶层概念（不新造「星脑」「星感」等词），不改变「星体」定义，也不把模型归入星核自有资产；归入既有「星锚 / Skill 包 / 功能模型 / Event / 资产」概念下做两个子概念 + 既有条文补充**：

建议在 `architecture-v7.md` §0.1 概念层表或 §3.1 名词表追加：

> | **感知模型（Perception Model）** | 星锚可选插件承载的窄任务功能模型，只做感知预处理（内容提取、分类、摘要、异常预判），产出衍生事件；不产出动作提案、不调用工具、不持有凭证、不做授权决定；模型资产作为 skill 包版本的一部分由系统归属方拥有，基础星锚不加载时保持纯 Go 轻量 |
> | **衍生事件（Derived Event）** | 感知模型基于本地事件/本地内容产出的 `Event` 上行变体，携带模型标识/版本/摘要、置信度、原始事件引用与预处理类型；与传感器事件同等待遇进入漏斗、态势与审计，受优先级上限/敏感度下限/配额预算约束，不等于动作授权 |

建议修改/补充既有条文（建议措辞）：

- **§5.2 第 6 项「功能模型（可选）」** 改为：「**感知模型插件（可选）**：窄任务感知预处理（脱敏、分类、抽取、摘要、异常预判、本地 embedding、ASR/OCR）；以独立侧车插件为默认形态，默认不加载、不进入基础星锚二进制；只产出衍生事件，不做动作决策、不调用工具；模型资产随系统方 skill 版本管理（`docs/design/touchpoint-perception-model.md`）。」
- **§5.7 模型分层** 追加一条：「星锚侧只允许感知预处理小模型（默认关闭、侧车可选、优先量化 ONNX/CPU 小模型，不默认加载小通用 LLM）；其输出是衍生事件（感知输入），不是决定或授权；星核重推理仍统一经 anspire；星锚感知模型若作为按需 MCP 工具由星核调用，仅限系统方显式绑定的只读窄任务（默认关闭），且不得成为通用第二模型出口。」
- **§9.1 L2 说明** 追加：「L2 可由星核漏斗调用 anspire 小模型，或由星锚感知插件在本地预处理产生衍生事件；衍生事件（`Event.derivation`）进入 L0/L1 后不再进入 L2，防止递归与重复推理；优先级继承+配置上限、敏感度只升不降，预算/配额与普通事件一致。」
- **§4A.6/D39** 追加：「模型资产属于系统方 skill 包版本的一部分，受 D39 历史版本保留机制保护；星核只持运行时模型描述（id/version/digest），不持久保存权重/训练数据；模型完整性摘要与版本进入审计链。」
- **§4.2.3 上行消息 `Event`** 追加字段说明：「可选 `derivation`（模型 id/version/digest、confidence、原始事件引用、preprocess_type）；无该字段即现行传感器事件；不改变 Event 语义与命令/回执/授权链。」

本刀不直接改 `architecture-v7.md`，避免未经用户确认新增概念层文字；以上措辞作为建议待用户拍板后由后续文档刀落入 v7（并同步 HTML/相关表）。

### 7.3 roadmap 增量条目（已写入 roadmap §1.1/§1.4 R-22/§6）

`R-22`：星锚感知推理扩展（感知下沉、决策不下沉；用户 2026-12-30 08:22/08:26 提出，口径 `ws-1046024a77`）——主要落点：`touchpoint/perception_*`（可选侧车调度/IPC/校验/本地队列）、插件二进制与适配器、`proto/touchpoint/v1`（`Event.derivation`/模型描述/衍生源可选字段）、`touchpoint/skills*`（模型资产随 skill 版本）、`core/funnel`（衍生事件跳 L2/优先级/字段条件）、`core/audit`（model 字段 + `model` 事件类型）、`core/registry`/`core/assets` 边界、`tests/perception_*_test.go`、`docs/onboarding`（启用/协议/模型资产说明）；**状态：设计完成（2026-12-30，DEC-140，未实现）；实现与运行时/模型选型待第二个真实业务系统实战驱动排期，不排期不抢跑**。

## 8. 与既有决定的冲突自查（逐条）

| 编号 | 既有决定/口径 | 对照结果 | 张力与处理建议 |
| --- | --- | --- | --- |
| C-01 | **ws-b9f74f0cc1 / D27 / D11 大脑就是大脑**：星核只做推理 + 护栏/调度/数据管道；不持有系统操作知识、工具、操作流程、凭证 | **一致**：感知模型在星锚侧，只做感知预处理；输出是衍生事件（感知输入），不是动作；动作仍走星核提案→治理→审批→星锚 PEP→MCP 工具；星核不获得系统工具/模型权重/凭证 | 需在命名/口径上明确「感知推理」不是「决策推理」；若路径 B 让星核调用本地模型，模型仍只是星锚提供的一个受治理工具，星核不持有模型/权重；不得把「小模型输出」包装成星核决策或绕过治理。无实质冲突 |
| C-02 | **ws-58affd96ba / D31/D32/D35/D37/D40（工具 MCP 化 + skill 与 MCP 强绑定）**：工具全部 MCP 化、由星锚提供；skill 在星锚、与 MCP 强绑定；模型不直连 MCP；工具契约注册校验 | **路径 A 无冲突**：感知自动产出衍生事件走 Touchpoint Protocol `Event`（感知通道），不是工具，不需要 MCP 化；MCP 作为南向目标绑定后经 MCP Events 承载同样语义。**路径 B 必须遵守 MCP 化**：只有显式暴露为星锚 MCP 工具、绑定在系统方 skill `bound_tools`、具完整 `ToolContract`（只读/幂等/权限/敏感度）并通过 `Command`+PEP 的窄任务才允许；星核不新增内置系统工具 | 禁止「星核直连插件/模型 HTTP」「通用模型补全工具」「未绑定 skill 的裸推理工具」；路径 B 默认关闭，需系统方显式在 skill 清单中声明并被用户拍板；模型输出作为工具返回仍按不可信数据处理（D36/R-08）。无实质冲突（在路径 B 合规前提下） |
| C-03 | **D9/D15/D47 / v7 §5.7 模型分层**：云端模型一律经 anspire；星核推理统一经 anspire；数据不出域场景用本地部署模型或 anspire 私有实例；星核与星锚不直连模型厂商；推理进程不出网 | **路径 A 一致**：v7 §5.7 明确允许数据不出域场景本地部署模型；星锚感知模型完全本地、不出网、不连厂商；星核重推理仍只经 anspire。**路径 B 存在口径张力**：星核任务经 MCP 工具间接调用星锚本地模型，若被理解为「星核模型调用」则可能触碰「星核推理统一经 anspire」的字面口径；但它是星锚工具调用而非 `core/inference` provider 调用 | **已拍板（OPEN-02 → DEC-187）**：开放路径 B 且默认关闭，限定固定 schema、只读、窄感知任务（不做自由生成/完整规划/决策），在 SD/DEC 明确它属于「工具返回本地推理结果」而非第二模型出口 |
| C-04 | **v7 §5.7「优先确定性规则，不默认加载小通用 LLM」** | **一致但需纪律**：本设计默认 `perception.enabled=false`、优先 L1 规则、按任务选小模型（分类/抽取优先 ONNX 量化小模型），不默认加载通用 LLM；插件可选侧车 | 不得把「星锚感知推理」演化成默认常驻大模型/通用 LLM；若某任务需 1B+ 生成模型，须在选型 spike 单独评审内存/延迟/收益，必要时仍走 anspire L2；内存下限/预算已拍板（OPEN-05 → DEC-165） |
| C-05 | **D28/D30、D36/INV-09 与 SD DEC-28/DEC-30**：星核进程池/状态外置；五组确定性程序；治理是关口不是工具；SD DEC-30 策略/预算下发+本地预筛；取消/状态机/急停 | **一致**：衍生事件只进漏斗/触发策略（仅创建任务意图）；治理/审批/PEP 不可跳过；本地预筛从确定性规则扩展为可选感知模型但仍受策略/配额；状态/权重/训练数据留在星锚，星核不新增权重存储；急停/接管/取消照常阻断 | 用户来件「DEC-28/30 治理是关口」与仓库编号层面已澄清（见 §4.3）；无行为冲突。注意衍生事件进入 L0/L1 但跳过 L2，避免与 SD DEC-30 的 `prefilter` 重叠/重复推理；§2.5 旧端兼容需测试 |
| C-06 | **D7/D33/D39 + `core/assets`**：星核不留持久目录、skill/工具归星锚；历史版本保留覆盖审批/审计重放；星核资产注册表只放星核自有资产 | **一致但有权重规模张力**：模型权重作为 skill 版本资产自然继承 D39；星核只持描述/摘要/引用；不进入 `core/assets` | ① D39 默认 180 天保留期与模型权重体积/存储成本需匹配，须支持按模型/容量配额与清理校验（OPEN-07 → DEC-167）；② 现有 `loadPackage`/`file_digests` 全量读文件算哈希不适合大权重，需流式摘要/不返回二进制（§5.2）；③ 权重与 skill 包同版本绑定 vs 共享 content-addressed 存储的复用/去重已拍板（OPEN-03 → DEC-164：先版本目录内绑定，简单且 D39 语义直接） |
| C-07 | **D1/D18/D50 定位**：企业 agent 中枢服务公司内部业务线；不嵌入对外产品、不做商业产品、不做开源标准；单舱段闭环先行 | **存在直接张力**：用户 2026-12-30 提出「商业上后续做星锚侧训练微调服务」「微调服务是商业层（平台卖大脑和治理、生态卖各系统定制感官）」；D1 原文限制商业产品/对外产品 | **如实列出，不自作主张推翻**：本设计把微调服务作为**概念层商业边界**（§6），不改当前内部平台实现/部署；已拍板（OPEN-04 → DEC-188）：采用 ② 保持 D1/D50 原样，另立产品层文档 `docs/design/anchor-finetune-product-layer.md`；当前不落商业代码/数据上传能力 |
| C-08 | **D51 星锚外挂优先/基础星锚轻量；NC-07 禁止 cgo；D16 语言选型** | **一致（采用侧车）**：同进程原生运行时会引入 cgo/依赖/内存/崩溃域风险，违背基础星锚纯 Go 轻量卖点；侧车 default off 保留零侵入，插件二进制独立分发，可 Go/Rust/其他运行时；不要求嵌入式 SDK | 侧车二进制若用 Rust/C++ 运行时，需核对 D16「Rust 仅嵌入式/边缘星锚或工具子进程」口径——作为星锚可选工具进程可类比 x-cli MCP 子进程，但需在实现评审确认打包/许可/供应链；不把原生库链接进 `touchpointd` |
| C-09 | **DEC-131 概念命名（界面具体概念、机器标识符不变）** | **一致**：机器字段用 `perception`/`derivation`/`model_id`/`model_version` 等；用户界面不应显示「触点」「小模型」「边缘 AI」等泛概念 | 建议未来控制台/文档展示用词见下表；机器层字段不改名（D49/P-07） |

**DEC-131 将来控制台展示命名建议**：

| 机器字段/事件 | 界面建议文案 | 避免用词 |
| --- | --- | --- |
| `perception` 插件/任务 | 星锚 · 感知模型 / 感知预处理任务 | 小模型、边缘 AI、触点模型、AI 盒子 |
| `Event.derivation` / 衍生事件 | 衍生事件 / 感知衍生 | 推理结果、模型输出、AI 判断 |
| `preprocess_type` | 感知预处理类型：内容提取 / 分类 / 摘要 / 异常预判 | 小模型决策、智能分析（泛化） |
| `model_id/model_version/model_digest` | 感知模型版本 / 模型完整性摘要 | 模型指纹（与星桥/密钥指纹混淆时） |
| `confidence` | 置信度 | 把握/可信度（非统一术语） |
| 状态 `disabled/degraded/load_failed` | 感知模型未启用 / 降级 / 版本不匹配（或校验失败） | 英文枚举直出、故障（不指明对象） |
| `source_events` | 原始事件引用 | 来源（过于泛化） |

## 9. 测试建议、排期与待用户拍板

### 9.1 测试与验收建议（下一刀实现时执行）

- **单元测试**：`Event.derivation` 严格 schema/缺失/NaN/越界/动作字段注入拒绝；模型清单/digest/签名校验；`dedup_key` 与衍生源 cursor；优先级上限/敏感度单调/置信度阈值；L2 跳过与二次衍生拒绝；`audit.Record` 新字段与旧记录哈希兼容；`loadPackage` 模型文件流式摘要/历史版本；`core/asset` 无权重写入/无原始内容泄漏。
- **集成/故障注入**：假插件（Go 内存插件或子进程）实现本地 IPC：A 路径正常事件→衍生事件→L0/L1→Trigger Policy→任务→治理/审批（断言衍生事件中的伪造动作不生效、写操作仍需审批、PEP 拒绝绕过）；插件 kill/挂起/OOM/超时/模型摘要篡改时通道/原始事件正常；历史 skill 版本重放；路径 B 若启用验证 MCP 工具契约/权限/预算/不可信输出；检查上行帧/审计/星核存储没有原始训练数据/模型权重。
- **验收门槛**：`go run ./scripts/check` 全量、`-race -skip-demo`、零注释、`checkimports`（星核不出现系统工具/模型实现）、复杂度门禁；真实业务系统 spike 报告（P95 延迟、RSS 内存、准确率/置信度校准、卸载插件零增量对比）作为排期启动依据。

### 9.2 排期

- **待第二个真实业务系统实战驱动排期**：本设计不排具体实现日期、不抢跑代码落地；待第二个真实业务系统接入出现可量化瓶颈（如日志/指标洪流、TPM 限流、大内容传输或本地低延迟感知需求）时，按 §2.4 选型 spike → 最小侧车插件 + 路径 A 衍生事件（单任务/单源）→ 真实系统验收 → 再评估路径 B/微调服务/运行时扩展。当前先以 L1 规则、确定性 prefilter 与 anspire L2 满足；不因「有框架」提前引入常驻模型/插件复杂度。

### 9.3 拍板项（2026-12-30：OPEN-01..08 全部已拍板；OPEN-01/03/05/06/07/08 → DEC-163..DEC-168（按建议默认值通过），OPEN-02 → DEC-187、OPEN-04 → DEC-188（22:38 拍板））

| 编号 | 取舍点 | 选项/影响 | 建议 |
| --- | --- | --- | --- |
| OPEN-01（已拍板 DEC-163） | 插件进程形态 | A. 侧车独立进程（默认关闭、本地 IPC、基础星锚纯 Go 零侵入）；B. 同进程原生运行时（更低 IPC 但 cgo/崩溃/打包/基线内存风险） | 建议 A 侧车 |
| OPEN-02（已拍板 DEC-187） | 路径 B（星核按需调用 MCP 感知工具）是否开放及边界 | A. 默认不开放，永久只做路径 A（最严格符合「大脑就是大脑/唯一 anspire 出口」）；B. 允许系统方显式声明、只读/固定 schema/窄任务/绑定 skill 的 MCP 工具（需明确 D9/D15 例外与审计）；C. 开放更多（不推荐） | 建议 A 或 B 中极窄约束；先保持默认关闭，由用户明确是否允许 B |
| OPEN-03（已拍板 DEC-164） | 模型资产存放形态 | A. 模型文件放 skill 版本目录内（与 D39/包摘要直接绑定，简单；版本间不共享权重）；B. 星锚 content-addressed 模型仓库 + skill 版本引用（可去重，多一层 GC/完整性管理） | 建议先 A（skill 版本目录）；若权重共享需求出现再演进 B |
| OPEN-04（已拍板 DEC-188） | 微调商业服务与 D1 定位 | 是否将「星锚侧训练微调商业服务（平台卖大脑/治理、生态卖定制感官，数据不出系统）」纳入 D1 例外或另立产品层文档；谁发起/签署（系统方发起、星锚签名、平台可选联签） | 需用户拍板 D1 口径；技术默认：系统方发起/拥有、本地训练、数据不出系统、星锚签名+平台可选联签 |
| OPEN-05（已拍板 DEC-165） | 运行时/模型与内存下限 | 不锁定；候选 ONNX Runtime（小分类/抽取优先）vs llama.cpp（仅必要摘要/生成）；允许内存预算范围/是否允许 GPU | 建议第二阶段真实系统 spike 后定；不以估算值承诺，先批准「小模型+量化+侧车可选」方向与内存上限（如 ≤512 MiB 起步） |
| OPEN-06（已拍板 DEC-166） | 衍生事件默认策略 | 优先级继承+默认上限 NORMAL（CRITICAL 需显式配置）、置信度阈值默认 0.6 丢弃低置信、敏感度只升不降、L2 跳过/深度 1、本地限额默认值 | 建议按上述默认；阈值由系统方本地评测集校准 |
| OPEN-07（已拍板 DEC-167） | 模型权重历史保留期与存储上限（D39 适配） | 沿用 180 天？按模型/总容量单独配置？允许清理已超审计重放窗口的旧权重？ | 需用户拍板；建议按模型/总容量上限可配，至少覆盖审批挂起+审计重放窗口，清理前校验引用 |
| OPEN-08（已拍板 DEC-168） | 未来控制台展示命名（DEC-131） | 是否采用「星锚 · 感知模型 / 衍生事件 / 感知预处理类型（内容提取/分类/摘要/异常预判）」及状态中文化 | 建议采用 §8 表；机器字段不改名 |

## 10. 本刀记录（变更/验证/并行核查）

- **变更文件（仅文档）**：`docs/design/touchpoint-perception-model.md`/`.html`（新增）；`docs/design/system-design.md`/`.html`（§10 新增 DEC-140 行）；`docs/design/roadmap.md`/`.html`（§1.1 进度补充、§1.4 R-22 行、§6 状态表行）。不改 `architecture-v7.md`（仅 §7.2 建议措辞）、不改 `scripts/docsgen/build.mjs`、不改任何产品代码/配置/部署；未改 `docs/onboarding/`。
- **并行核查**：开工前检查 main HEAD `f6ff361`、工作区干净（`git status --short` 无输出）、近四小时 `docs/` 与 `northbound/core/touchpoint/web` 无 tracked 文件改动、无活跃 `go`/`tests` 进程（仅常驻 `agentd` 与桌面 `node` 进程）；本刀在独立 worktree `.worktrees/touchpoint-perception-model`（分支 `docs/touchpoint-perception-model`）只改文档，未与主对话/其他任务冲突。
- **验证**：`GOMAXPROCS=2 go run ./scripts/check` → `[check] PASS`（`generate`/`gofmt`/`go vet`/`go test`（`agentos/tests` 125.269s）/`checkimports`/`commentlint` 502 文件与 `--include-build` 505 文件 0 违规/`complexity` 2723 函数 baseline=229/`eval` EVAL PASS/`run-demo` DEMO PASS；全量日志 `var/touchpoint-perception-evidence/check.log`，sha256 `06734918e76057aac7ff243b07fbe5667a92ce24732eb522d114fff88f2ea989`）；新文档与生成 HTML 均为 UTF-8 无 BOM/LF，HTML 自包含无外网资源；`docs/design/system-design.html`/`roadmap.html` 已同步重生成且 `docs/onboarding` 未变更；未改产品代码、未部署、VM 零变更、无密钥/令牌/真实训练数据。

## 11. DEC-147 扩展：执行闭环模块（`execution_loop`，路径 C）

> 依据：用户 2026-12-30 16:27 定方向「看图与操作下放到锚里，锚对外只提供功能」与 16:30 调和口径（执行控制回路下放、治理决策不下沉；账本 `ws-5a928a4f87`）。本章是 DEC-140 的增量扩展，不改变路径 A（自动衍生事件）与路径 B（按需只读感知 MCP 工具）的语义；完整交互闭环规范（功能面 skill、有界执行契约、证据协议、审批粒度、星核 fallback）见 `docs/design/desktop-anchor-computer-use.md` §3.10。

### 11.1 定位与不变边界

- **同一侧车插件的新模块**：`execution_loop` 运行在 §2.2 的 `perception-plugin` 侧车进程内（独立可选进程、本地 IPC、启动/加载校验/限额/故障隔离沿用 §2.2/§2.3/§5），仍**无网络、无系统凭证、无 MCP client、无 RequesterToken、无星核通道**。
- **只提微动作提议，不做授权**：模块输入是锚循环执行器提供的「允许窗口脱敏截图引用 + 功能目标（后置条件）+ 当前循环步数/预算剩余 + 可用动作枚举」；输出是 0..1 个受限微动作提议（`click/type_text/key_press/scroll/wait/noop/done` + 目标 bbox/窗口/文本/置信度/理由码）或 `unknown_ui`；它不执行动作、不选择权限、不读写预算、不调用工具。
- **治理决策不下沉**：提议由锚循环执行器 + 锚侧 PEP 按星核已批 `BoundedExecutionGrant`（§3.10.4）与锚配置硬上限逐步校验后，才由桌面适配器执行；任何越界/低置信/未知界面/自检失败/急停/断连即停报（fail-closed，不本地即兴）。
- **与路径 A/B 的关系**：路径 A（自动感知→衍生事件）与路径 B（按需只读感知 MCP 工具，默认关闭）口径不变；`execution_loop` 为**路径 C**——执行闭环模块，只能由锚循环执行器在已批有界授权内调用，不向星核直接暴露为 MCP 工具，不自动生成衍生事件（若需审计，由锚写 `loop_*` 审计与证据包，§3.10.5）。

### 11.2 模块接口与协议（建议，仅本地 IPC；下一刀实现前评审）

请求（循环执行器 → 插件 `execution_loop.propose`）：

```json
{
  "request_id": "lr-0123456789ab",
  "grant_id": "bge-0123456789ab",
  "function_tool": "ui.input_text",
  "target_process": {"id": "erp-client", "exe_hash": "sha256:...", "pid": 1234},
  "window": {"window_id": "win-...", "client_rect": [0, 0, 1280, 800]},
  "function_goal": {"expect": "field_value_equals_text_digest", "text_len": 42, "text_digest": "sha256:..."},
  "allowed_actions": ["click", "type_text", "key_press", "scroll", "wait", "noop", "done"],
  "loop_state": {"step": 3, "steps_remaining": 9, "actions_remaining": 7, "retries_remaining": 2, "elapsed_ms": 1200, "time_remaining_ms": 18800},
  "observation": {"frame_ref": "evd-frame-3", "frame_digest": "sha256:...", "width": 1280, "height": 800, "masked_regions": [[0, 0, 1280, 120]], "visible_window_ids": ["win-..."]},
  "model_ref": "ui-navigator@1.0.0#sha256:...",
  "step_timeout_ms": 1500
}
```

返回（插件 → 循环执行器）：

```json
{
  "request_id": "lr-0123456789ab",
  "kind": "proposal",
  "ui_understanding": {"known": true, "controls": [{"role": "text_input", "bbox": [420, 260, 120, 28], "confidence": 0.94, "label_digest": "sha256:..."}], "confidence": 0.92},
  "proposal": {"action": "click", "target": {"window_id": "win-...", "bbox": [420, 260, 120, 28]}, "text": "", "text_digest": "", "reason_code": "focus_input_field", "confidence": 0.94},
  "model_id": "ui-navigator", "model_version": "1.0.0", "model_digest": "sha256:...", "latency_ms": 210
}
```

- **严格输出校验（循环执行器侧，非法即丢弃并 `invalid_proposal`）**：`kind ∈ {proposal, unknown_ui, error}`；`action` 必在 `allowed_actions` 且属于固定枚举；未知字段/动作语义字段（如 `tool_name`/`command`/`approval`/`shell`/`url`）拒绝；`bbox` 必须落在目标窗口/区域/允许显示器内；`text` 遵循功能参数长度与凭证模式禁输（只接受本轮功能授权文本，不接受模型自拟文本）；`confidence ∈ [0,1]`；`ui_understanding.known=false` 或 `confidence < low_confidence_threshold` 直接 `unknown_ui`/`low_confidence` 停报；模型不得输出多动作链、脚本、循环提示词或新目标。
- **模型资产**：`execution_loop` 模型（如 `ui-navigator`）与感知模型同规则——系统方 skill 资产、版本目录存放、`model_digest` 校验、`models[]` 元数据在 `CapabilityManifest`/`SkillIndex` 仅摘要、历史版本 D39、加载失败 fail-closed（沿用 §5/§6.3）；区别是它只作为功能 skill 的内部模型，**不出现在星核可见的函数工具描述中**，只以 `model_ref` 摘要存在。

### 11.3 配置草案（`touchpoint.json` 可选块，默认关闭）

```json
{
  "perception": {
    "enabled": true,
    "execution_loop": {
      "enabled": false,
      "mode": "verify_only",
      "model_ref": "ui-navigator@1.0.0#sha256:...",
      "step_timeout_ms": 1500,
      "time_budget_ms": 20000,
      "max_steps": 12,
      "max_actions": 10,
      "max_chars": 2000,
      "max_retries": 2,
      "low_confidence_threshold": 0.75,
      "max_concurrent": 1,
      "evidence": {"frames_max": 12, "frame_ttl_ms": 5000, "mask_policy": "inherit_desktop"},
      "allowed_actions": ["click", "type_text", "key_press", "scroll", "wait", "noop", "done"],
      "memory_limit_mb": 512
    }
  }
}
```

- 旧 `touchpoint.json` 不配置 `execution_loop` 或 `enabled=false` 时行为与今日完全一致；`mode`：`off`（默认/未配置同 off）/`verify_only`（只做界面理解与提议记录、不执行动作；用于影子模式与基线评估）/`bounded_loop`（在已批 `BoundedExecutionGrant` 内执行，已拍板 DEC-177 后放开）；`mask_policy` 继承桌面截图策略 `inherit_desktop`（默认）或更严；预算硬上限锚配置不可被星核/功能 skill 放宽（取最严）。
- 故障/超时/非法输出：返回 `error_class`/`unknown_ui`/`timeout`，循环执行器按 §3.10.2 停报 `model_error`/`model_timeout`/`invalid_proposal`/`low_confidence`/`unknown_ui`，通道/命令/回执/事件不受影响（沿用 §2.2 故障隔离）。

### 11.4 不变量与可测试规则（与 `desktop-anchor-computer-use.md` §4.3 对齐）

| 规则 | 不变量 | 测试方式（实现阶段） |
| --- | --- | --- |
| TR-32（感知侧） | `execution_loop` 模块无网络/无凭证/无工具/无授权；输出仅受限微动作提议，非法字段/越界 bbox/自拟文本/多动作链被拒绝或丢弃，不执行 | 假插件注入非法提议；模块拨号/调工具失败；schema 单测 |
| TR-34（感知侧） | 低置信/未知界面/模型超时/非法输出 → 循环停止并上报 `stop_reason`，不本地即兴/不盲点；原始传感器/通道/回执不受影响 | 故障注入（低置信/unknown/超时/error）；断言停止、上报、通道 active |
| TR-35（感知侧） | 模块输入帧仅脱敏引用；输出/日志不落输入原文/凭证；证据包哈希+签名由锚生成，模块不伪造 | 扫描 IPC/日志/证据/审计无原文与凭证；鉴权/签名测试 |

### 11.5 本扩展记录

- 仅文档：本文 §11 与头部/速览/关联更新；配套修订 `docs/design/desktop-anchor-computer-use.md` §3.10（DEC-147）与 `docs/design/system-design.md` §10 DEC-147、`docs/design/roadmap.md` R-25；HTML 重生成；未改产品代码、未部署、VM 零变更。