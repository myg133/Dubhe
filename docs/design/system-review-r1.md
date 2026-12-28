# 天枢 · Dubhe 首版高层级自检与 Review（R1）

> 日期：2026-12-28 · 范围：设计一致性、as-built 差异、业务逻辑推演、缺失能力清单、架构理念忠实度
> 审查对象：`docs/design/system-design.md`（DEC-01..129）、`docs/architecture-v7.md`（概念层与 T-01..T-08）、`core/`、`northbound/`、`touchpoint/`、`shared/` 与测试、既有验收证据、运行态只读查询
> 纪律：只读审查；项目内唯一新增 `docs/design/system-review-r1.md` 与 `docs/design/system-review-r1.html`；未改任何既有文件（`var/design-gen` 为 gitignored 本地工具，本次未改其 `build.mjs`，以其同一渲染逻辑单页生成）；未执行 git；未触碰 VM；未动 `web/console` 与既有 `docs/design` 文件；未重启任何进程；未注入事件；未读取/输出任何密钥值；未访问需要令牌的接口（admin/IdP 令牌均未读取），审计与任务计数引用既有证据 `var/ms12-evidence/cut14-core-final-check.txt`。
> 口径：`成立`＝行为链、条款、代码与测试一致且可核对；`部分成立`＝主路径成立但存在明确缺口；`缺口`＝关键能力缺失或防线止于假设；`依赖假设`＝结论依赖尚未验证或未拍板的外部条件。

## 0. 结论速览

| 维度 | 结论 |
| --- | --- |
| 设计一致性 | 概念层（星核/星体/星云/触点分类/星锚/星桥/星门/元数据注册中心）与「概念保留、机制按现行决定」口径**自洽**，v7 T-01..T-08 逐条落点成立；但 SD 契约主表滞后于 MS-12 与第二刀 DEC-121..128，另有 §0.3 过期语句、§7.1 过强断言、D29/D38 未实现未标明、成本模型与 OS 感知器冲突、DEC-127 角色放宽待确认等 11 处需收口（见 §1）。 |
| as-built 差异 | 主闭环与 13 类安全/治理特性（mTLS、审批绑定、双签/幂等/对账、急停/接管、热更新、保留期、沙箱、熔断、指标等）与 SD 总体一致；发现 **17 项「文档→实现」偏差**与 **15 项「实现→文档」滞后/未写**（见 §2），其中 6 项直接影响安全或治理判断。 |
| 业务推演 | 12 个场景：**成立 1（S1）**、**部分成立 5（S2、S4、S7、S11、S12）**、**缺口 6（S3、S5、S6、S8、S9、S10）**（判定逐场景见 §4）。主闭环站得住；第二舱段、跨系统联动、外部 agent 规模化、长期运行与生产落地接不住。 |
| 架构理念忠实度 | 「双向通信与事件触发是核心」「治理是关口（主路径）」最忠实；「星核只推理」「skill 触点侧强绑定不留存」基本忠实；「通用星锚」被内置 OS 感知器与 `core` 硬编码业务工具后缀部分侵蚀；「状态全部外置」对进程重启成立、对多实例与 northbound 会话/上传不成立（见 §3）。 |
| 缺失能力 | 去重合并后：**生产阻断 7 项、重要 20 项、增强 11 项**（见 §5）；其中新增的高优先项是证书生命周期、保留期清理未启用、多实例北向状态、唤醒累计上限 30 的无声停摆、跨系统编排与依赖建模、模型网关故障不排队。 |

---

## 1. 第一部分：设计一致性

### 1.1 v7 概念层与「概念保留、机制按现行」逐条核验

| 张力项 | v7 概念 | 现行机制落点（SD §0.3 与代码） | 判定 |
| --- | --- | --- | --- |
| T-01 触点三类 | 星锚/星桥/星门不可互换 | 星锚＝`touchpoint/` 系统触点（主动 gRPC 双向流 + PEP + skill 包）；星门＝`northbound/` + `core/hub` + 控制台；星桥仅概念无实现（D2） | 自洽 |
| T-02 星体 | 可独立部署/故障/治理单元 | 单星体（`core/` + `touchpoint/` + `northbound/` + Temporal/PG/Redis/对象存储）；不按租户/驻留划分 | 自洽（单星体边界明确） |
| T-03 星云 | 多星体经星桥联邦 | 概念保留不启用；保留 C1–C3 回归条件；不建跨体委托/审批/结算 | 自洽 |
| T-04 星核纯推理 | 只提案不执行、无状态、不持凭证 | 概念由 `core/inference` 承载；`core/` 为星核运行时（推理池 + 五组确定性程序 + 控制面/审计/存储接口）；不拆独立编排器/策略引擎/执行器/模型网关；Temporal + anspire + wazero 不变 | 自洽（双词并存已显式声明，属文档债） |
| T-05 元数据注册中心 | 元数据管理逻辑角色 | 运行时注册 `core/registry`（内存/Redis 易失，触点唯一事实源，重连重建）+ 资产注册表 `core/assets` + 只读派生视图（DEC-128 `touchpoint_access` 属之，非事实源）；无持久权威目录 | 自洽 |
| T-06 星锚提供 Skill | 星核按需加载 | skill 在触点侧与 MCP 强绑定成包（`bound_tools` 必须在本清单工具中）；L1/L2/L3 远程加载、星核不留正文；触点保留历史版本；跨系统流程不预存 | 设计自洽，但「跨系统临时编排」实现缺失（见 D-05、GA-02） |
| T-07 协议姿态 | 概念不直接等同 MCP 南向 | 南向唯一 gRPC 双向流；MCP 工具层标准接口 + 条件触发的目标绑定；DEC-129 六项 0/6，维持不切换 | 自洽（MS-13 结论与 DEC-03/04/20 闭环） |
| T-08 命名 | 概念改名不改标识符 | 代码/契约标识符保持 `touchpoint.v1`、`hub.v1`、`/hub/v1/*`、`agentos`；改名需另立条件里程碑 | 自洽（P-07 待用户拍板项已单列） |

**结论（1.1）**：v7「概念保留、机制按现行决定」在文档层面是自洽的；T-01..T-08 都能在 SD 与代码中找到对应落点，且关键未决项（P-01..P-07）以「未拍板前按现行执行」显式约定，没有把概念偷偷落成推翻现行决定的机制。需要承认的代价是「星核」一词在概念层与实现层双重指代、文档需长期维护新旧名括注，这已被 v7 §4A.2 与 SD §0.3 明确披露。

### 1.2 设计文档内部张力与错漏

| 编号 | 问题 | 证据 | 建议 |
| --- | --- | --- | --- |
| D-01 | SD §0.3 末句仍写「拍板前…不开工 MS-12」，与 MS-12 已结案、首舱段已运行事实冲突（过期语句） | `system-design.md:52`；`context.md` 最新进展 | 改为「MS-12 已完成」并保留 P-01..P-07 未拍板口径 |
| D-02 | §7.1「运行时注册（能力清单索引）是唯一易失状态」过强：northbound 会话/订阅/拉取队列、上传元数据与临时文件、通知队列、relay Nonce、熔断状态、漏斗风暴窗口、可观测计数器均为进程内易失 | `system-design.md:1022`；`northbound/session.go:134-187`；`northbound/server.go:64,918-920`；`core/notify/notify.go`；`gateway.go`；`funnel.go:32-39` | 改写为「易失状态清单」并区分「可重建」与「重启丢失的业务态」 |
| D-03 | 契约主表滞后于第二刀 DEC-121..128：`POST /hub/v1/approvals/{id}/break_glass`、`POST /hub/v1/tasks/{id}/readonly-check`、`security.control.roles.auditor`、`estop/global_fallback` 审计、`takeover_frozen`、`touchpoint_access`、`ApprovalView.trimmed` 仅出现在 §10 DEC 行，未进入 §3.3.1、§4.10、§8.3 CTR-N-01、§8.3.2（CTR-N-17 与 DEC-119 仍按「九类 POST 端点」登记，且不含这两个端点）、§8.9 | `system-design.md:390,391,647,1226,1381`；`system-design.md:2237-2244`；代码 `northbound/server.go:562,541` | 做一次「DEC 回流主表」文档收口，并重生成 onboarding 手册/JSON |
| D-04 | DEC-127 允许任何已认证非 auditor 身份触发 `scope=global` 急停（写 `estop/global_fallback` 审计），与 DEC-09、§2.7 B6「动作按 DEC-09 角色校验」及 v7 D21 的「角色化急停」不一致；仅靠事后审计补偿，存在任意认证用户拒绝服务面 | `system-design.md:2123,2243`；`core/hub/service.go:282-287,1279-1319` | 请用户确认：保留则升格写入 §2.7/§4.10/§8.3 并评估限流；不保留则恢复 `estop_global` 角色门 |
| D-05 | v7 D29「同一对象决策串行、不同对象并行（对象锁由编排组维护）、提交时校验态势版本」在 SD §2.3 仅标 `○`，但 §5.1/MOD-11 未把对象锁列入未实现；v7 D38「跨系统流程由星核按任务临时编排」在实现上被单 skill/单触点约束否掉（见 GA-02），SD 仅在验收里写「首舱段不适用」 | `architecture-v7.md:672-673,769-772`；`system-design.md:127,138,676,794`；`core/orchestration/activities.go:435-438,543-549,785-794` | 在 SD §2.3/§5.6 明确列出「对象锁、跨触点计划」为未实现，并给出进入条件 |
| D-06 | §3.2.11 成本模型写「④ 事件源＝感知器配置，分钟级，仅配置不改星锚代码」，但 §2.5/MOD-17 仍写「v0.1 alert-poll / ◐ 仅 alert-poll」，§8.5 触点配置表未列 `sources[].kind/interval_ms/units`；as-built 已新增两种 OS 感知器 Go 代码并引入 `agentos/osops` 依赖，§5.2 依赖白名单也未收录 | `system-design.md:149,360-365,571,682,719`；`touchpoint/os_perceiver.go:14,20-26,58-75`；`touchpoint/config.go:121-132` | 更新 §3.2.11 成本口径（「已有感知器 kind 复用；新形态需代码」）、同步 §2.5/MOD-17/§8.5/§5.2 |
| D-07 | DEC-124 声称「core 不写死业务标识符」，代码在 `core/hub` 写死 `.get_ticket`、`.ack_ticket`、`ticket_id`；§2.9/INV-01 的 CI 约定只检索 `alerting`/`alert-triage`/`demo`，漏检此类业务工具名 | `system-design.md:193,2240`；`core/hub/console_actions.go:32,48,94,99,107,128,141,177,190,197`；`core/situation/ingest.go:272` | 将只读核对白名单改为「工具契约声明属性/清单配置」，去掉 core 内硬编码；CI 关键词扩展或改为契约检查 |
| D-08 | 审批超时语义文档写「任务 failed/approval_timeout，审批记录由后续查询/决策置 expired」「读取超 TTL pending 返回 expired」，实现为任务超时 → `FailTask` → `CancelOpenApprovalsForTask` 把 pending 置 `canceled`（cut5 证据实测 `status=canceled`），仅未触发任务终态且 pending 过期时读取才显示 `expired`；且超时后步骤仍停在 `waiting_approval` | `system-design.md:337,395,936`；`core/orchestration/activities.go:207`；`core/governance/approval.go:670-726`；`core/hub/service.go:603-615`；`var/ms12-evidence/cut5-expiry-result.txt` | 统一为 `expired`（审批 TTL 定时器/查询落状态）并把步骤收束为 `failed/timed_out`，或改文档口径 |
| D-09 | 未知敏感度 fail-closed（DEC-11/DEC-67：缺省 S3、未知 ceiling 按 S0）与 `approvalSensitivity` 找不到工具时返回 `S1` 冲突 | `system-design.md:2125,2181`；`core/hub/service.go:746-753` | 工具缺失时按 S3 并裁剪；补测试 |
| D-10 | DEC-23 要求首舱段实测后回填 SD/配置，live `var/cabin1/core.json` 与 SD 默认差异无回填记录：`approval_ttl_ms=3600000`（SD 600000）、`budgets.default` 16384/1.0/600000/100、cabin1 触发器 `max_tokens=8192`、`max_wall_time_ms=4200000`、`wakeup_quota_per_min=2`、`wakeup_total_limit=30`；`approval.sla_ms` 与 `retention` 未配置 | `var/cabin1/core.json`；`system-design.md:742`；`var/ms12-evidence/acceptance-report.md` §4 | 回填表落 SD/配置并标注来源与复核人 |
| D-11 | `§6.2.2` 审批凭证 TTL 默认 300000 与 live 一致；但 `§3.3.2` IM 适配器把 `idp_token` 描述为「每个 chat_id 首次必填、复用会话可省略」，未在 §3.3.3 安全边界登记该复用会话的冒用风险 | `system-design.md:414,1399,1405`；`northbound/adapters/im/im.go:124-161` | 在 §3.3.3 显式写出「IM webhook 依赖上游平台鉴权/网络隔离，MCP 侧未验签」并给出生产落地要求 |

**设计一致性小结**：设计文档整体质量高、边界披露诚实（尤其 MS-08 六/七轮返工、MS-10 残余、MS-13 六项核验），但 MS-12 与第二刀的实现速率快于 SD 主表更新，形成了「DEC 里有、契约主表没有」的漂移；最需要用户拍板的是 D-04（DEC-127 全局急停回退）与 D-07（readonly-check 业务标识符/绕关口，见 GA-09）。

---

## 2. 第二部分：as-built 差异表

### 2.1 文档说 → 实现未做或不同

| 编号 | 文档条款 | 实现/测试证据 | 影响与判定 |
| --- | --- | --- | --- |
| GA-01 | §6.2.2 #7 / CTR-N-04：超时审批记录 `expired` | `FailTask` 调 `CancelOpenApprovalsForTask` 置 `canceled`（`activities.go:207`、`approval.go:670-726`）；cut5 证据 `approval=canceled`、任务 `failed/approval_timeout`、步骤仍 `waiting_approval` | 口径不一致 + 步态残留；改代码或改文档 |
| GA-02 | v7 D38 / SD §5.6：跨系统流程由星核按任务临时编排成计划逐步执行 | `PreparePlan` 只选一个 skill；每步工具必须属于 `ownerTP`（`activities.go:435-438,543-549,785-794`）；治理 `prepareStep` 按步骤 `TouchpointID` 解析并拒绝跨触点（`governance.go:659-667`） | **能力缺口**：单任务不能跨触点；只能由单触点聚合 MCP（§3.2.11 策略 3）间接实现 |
| GA-03 | v7 D29/§4A.4：同一对象决策串行、对象锁、提交校验态势版本 | 无对象锁/版本校验代码（grep 无命中）；SD §2.3 标 `○` 但未在未实现清单突出 | 并发任务可同时操作同一对象；设计已标未实现，属已知缺口 |
| GA-04 | v7 D36：工具名带系统前缀 | `registry.ValidateManifest` 只校验非空/唯一，未强制前缀（`registry.go:148-184`）；`QualifiedToolID` 仅派生展示 | 轻微；同名工具跨触点按 `FindToolOn` 隔离（已测） |
| GA-05 | §7.1：运行时注册是唯一易失状态 | northbound 会话/订阅/拉取队列（`session.go:134-187`）、上传元数据+临时文件（`server.go:64,918-920`）、通知队列、relay Nonce、熔断状态、风暴窗口、观测计数均易失 | 文档断言过强；见 D-02 |
| GA-06 | §3.2.11 ④ 事件源仅配置；§2.5/MOD-17 仅 `alert-poll`；§8.5 配置表 | 新增 `systemd-failed-poll`、`journal-unit-poll` 两种 Go 感知器（`os_perceiver.go:20-26,58-75`），`touchpoint` 导入 `agentos/osops`（`os_perceiver.go:14`）；§8.5 无 `sources[].kind/interval_ms/units` | 成本模型低估；第二舱段若事件形态不同需写代码 |
| GA-07 | DEC-121..128 仅 §10；§3.3.1/§4.10/§8.3/§8.3.2/§8.9 未同步 | `northbound/server.go:541,562,1184`；`core/hub/console_actions.go`；`core/hub/console_access.go`；`core/config/config.go:296` | 契约主表滞后，外部 agent 依手册无法发现这些端点/字段 |
| GA-08 | DEC-124「core 不写死业务标识符」/INV-01 | `core/hub/console_actions.go` 硬编码 `get_ticket/ack_ticket/ticket_id`；`core/situation/ingest.go:272` 白名单含 `ticket_id/alert_id`；CI 仅查 `alerting/alert-triage/demo` | **架构忠实度扣分**；见 D-07 |
| GA-09 | INV-09 治理是关口（所有动作经 `PrepareStep`/`AuthorizeCommand`） | `ReadonlyCheck` 直接 `IssueRequesterToken` + `SendCommandAndWaitReceipt`（`console_actions.go:130-156`），不经 `PrepareStep/AuthorizeCommand`，不检查 estop/takeover；仅校验角色、只读契约、权限、敏感度、白名单后缀 | 运维只读动作绕过急停/接管闸门；请在下一批收口 |
| GA-10 | SD 未写明运行时策略/预算更新是否持久化 | `POST /api/admin/policies/trigger` 只 `Triggers.Upsert` + 推送（`control/http.go:1135-1141`），预算更新同；重启回到 `core.json`（`trigger_policies` 表已删） | 操作员以为更新已持久，重启回退；高优先级运维风险 |
| GA-11 | §6.2.8 写「`retention.cleanup_interval_ms>0` 时可周期执行」未写默认关闭 | `ApplyDefaults` 未给 `CleanupIntervalMs` 默认值（`config.go`）；`app.go:331-333` 仅 `>0` 才启动循环；live `var/cabin1/core.json` 与 VM `touchpoint.json` 均无 `retention` 段 | **live 定时清理/归档/记忆清理/技能历史清理/审计冷标记均未运行** |
| GA-12 | DEC-11/DEC-67 未知敏感度按 S3 | `approvalSensitivity` 找不到工具时返回 `S1`（`hub/service.go:746-753`） | fail-open；工具 retired/缺失时审批摘要可能对 S1 可见 |
| GA-13 | DEC-126「返回 60 秒限时…揭示后前端才提供批准/拒绝」 | `BreakGlassApproval` 只把 `ExpiresAtMs=now+60000` 放在响应里；服务端不记录/强制、不阻止重复揭示、`DecideApproval` 不要求曾揭示（只要知道 `args_digest` 即可决定） | 限时仅前端元数据；审计可追溯但无强约束 |
| GA-14 | SD CTR-N-03 列 `task_hint.max_tool_calls/max_wall_time_ms`，未说可超过默认预算 | `SubmitIntent` 直接覆盖 `budget.MaxToolCalls/MaxWallTimeMs`（`service.go:455-460`），无上限夹紧 | 请求人可自抬工具调用/时长预算（token/cost 仍为任务默认 16384/1.0 USD） |
| GA-15 | CTR-S-04 前置条件「`source` 在订阅内」 | `appendIncomingEvent` 只校验 touchpoint 匹配、event_id/source/cursor 非空、payload JSON、敏感度归一化（`gateway.go:1213-1272`），不校验 source 是否在清单/订阅、不限制 payload 大小 | 失陷/恶意触点可注入任意 source 与大 payload；与「契约校验」口径有缝 |
| GA-16 | §4.10 安全部署基线 / §8.4 证书吊销与控制面 | `RevokeTouchpointCertificate` 仅触点在线时能取序列号（`gateway.go:2129-2144`），离线吊销需手动按 serial；多实例下吊销表与 CRL 仅启动加载（`gateway.go:350-375,392-434`） | 跨实例吊销不传播、CRL 更新不热载；见 P0-3 |
| GA-17 | SD §6.3「anspire 故障/限流：按预算排队或降级档位（目标）；v0.1 任务 plan_failed」 | `PreparePlan` 对非 `budget_exceeded` 的推理错误按 Temporal 重试后 `fail(TaskFailed, "plan_failed: ...")`（`workflow.go:453-470`、`activities.go:646-686`）；无排队/重排/降档 | 与 SD「目标」一致但仍是生产缺口；任务事件被消费后不会自动重放 |

### 2.2 实现有 → 文档未写或未进主表

| 编号 | 实现事实 | 证据 | 应从何处补文档 |
| --- | --- | --- | --- |
| GB-01 | `GET /hub/v1/registry` 响应附加 `touchpoint_access{expected_touchpoints,last_rejections,rejected_total}`，由白名单+注册表+审计拒绝记录聚合 | `core/hub/console_access.go:18-153`；`hub/service.go:1611-1643` | §3.3.1、CTR-N-01、§8.3 CTR-M-06（仅 DEC-128 提及） |
| GB-02 | `readonly-check` 的白名单实现细节：后缀 `*.get_ticket`、从任务步骤参数取 `ticket_id`、返回签名核对/审计字段/`memory_written=false`；`resolveReadonlyTool` 还匹配 `ack_ticket` 后缀 | `console_actions.go:20-37,39-69,71-204` | CTR-N-01 路由、§8.3.2 schema、§8.9；并同步删业务硬编码（GA-08） |
| GB-03 | `SubmitIntent` 覆盖预算行为（见 GA-14） | `service.go:455-460` | CTR-N-03、治理章节（应先夹紧） |
| GB-04 | 全局急停无角色回退 `estop/global_fallback`（见 D-04） | `hub/service.go:282-287,1289-1311` | §2.7、§4.10、§8.3.2、DEC-09 注记 |
| GB-05 | northbound/control 两个 `http.Server` 均未设置 `ReadHeaderTimeout/ReadTimeout/WriteTimeout/IdleTimeout` | `app.go` northSrv/controlSrv 构造处 | §4.10 安全部署基线、运维手册 |
| GB-06 | 上传：元数据 `uploads map` 进程内、文件落 `UploadDir` 默认临时目录；无 TTL/总量配额/清理；`validateAttachments` 不校验上传者归属（只校验 ref 存在与 digest） | `server.go:64,100-107,918-920,925-944` | §3.3.1 uploads 语义、§4.4 多实例、§7 数据生命周期 |
| GB-07 | northbound 会话/订阅/拉取队列仅内存（`Store` 抽象无 Redis 实现），多实例下 WS 需会话粘滞；`/hub/v1/notifications`、`/uploads` 跨实例不可用 | `session.go:126-187`；`northbound/server.go:104-107` | §2.2、§4.4、§7.4（现仅笼统写「会话/订阅仍内存」） |
| GB-08 | 吊销表内存 + 启动加载；`RevokeCertificate` 只关闭本实例连接并写本地 map；CRL 只启动加载 | `gateway.go:350-375,392-434,2092-2144` | §4.10、§6.2.5、§9.4 残余 |
| GB-09 | IM 入站 webhook 无平台签名/来源校验；`chat_id` 首次绑定后省略 `idp_token` 并复用同一 WS 会话 | `im.go:124-161,332-405` | §3.3.2/§3.3.3 安全边界与生产要求 |
| GB-10 | 事件源 `kind` 未知时静默回落 `alert-poll`；配置校验只检查两种 OS kind，不检查 `alert-poll` 必填 URL | `touchpoint.go:341-349`；`touchpoint/config.go:269-289,316-331` | §5.4 MOD-17、§8.5 配置校验 |
| GB-11 | 运行时触发器/预算更新不持久化（见 GA-10） | `control/http.go:1010-1150` | §6.2.7（应写明重启语义或改为持久化） |
| GB-12 | `memory` 纠错情景 hook 固定 `Sensitivity:"S2"`（与来源敏感度无关） | `app.go:210-215` | §2.8 记忆章节 |
| GB-13 | 审计 `Verify` 在每次 `GET /hub/v1/audit` 全链重算（O(n)）；`QueryAudit` 先取窗后裁剪；`chain.count` 为全链 | `hub/service.go:2036-2060` | §8.3.3 性能注记/增强项 |
| GB-14 | 运行时策略更新必须过 `eval.Gate`，而 `eval/sets/minimal-v1.json` 工具权限为 `alerting.read`/`alerting.ticket.ack`、模型档位映射默认 `mock-deterministic-v1`；live 触发器 `requester_scope=osops.read,osops.service.restart`、`model_tier=ops-default`，若经控制面提交将被门禁拒绝（权限/档位未映射） | `eval/sets/minimal-v1.json`；`control/http.go:1111-1134`；`core/eval/gate.go` | §6.2.7、§3.2.11：真实舱段策略只能改 `core.json` 重启；运行时门禁需分域 Eval Set |
| GB-15 | 证书与密钥：cabin1 mTLS/northbound/touchpoint 证书均为 30 天（`cut13` 重签 `notAfter=2027-01-26T17:32:11Z`；northbound `2027-01-26T12:25:50Z`）；core/touchpoint/idp ed25519 私钥为明文 0600 文件；无轮换/到期告警 | `ms11-decision-gate.md:162,303`；`var/cabin1/certs/` 文件时间 | §4.10、§7.8、§9.4 |

**as-built 差异小结**：文档与实现的主干一致性很好（大量 SD 条款能逐行对到代码/测试），差异集中在两类：一是 MS-12/第二刀新功能未回流契约主表（文档债），二是几个实现细节突破了原本的治理/安全声明（GA-02、GA-08、GA-09、GA-12、GA-14、GA-15、GA-16）。没有发现「代码没实现 SD 主闭环关键环节」的情况——主闭环、签名回执、幂等/对账、审批绑定、急停/接管、mTLS、审计哈希链、发布门禁都真实存在且有测试。

---

## 3. 架构理念忠实度逐条检验

| 理念（用户原话精神） | 检验证据 | 判定 |
| --- | --- | --- |
| 大脑就是大脑：星核只推理，不持系统操作知识/工具/流程/凭证 | 推理池 `core/inference` 无 store/gateway 依赖、无系统标识（`core` 无 `alerting/alert-triage/demo`）；`core` 不直连 MCP、不持系统凭证；skill/MCP 全在触点；概念按 v7「星核纯推理」、机制按 D43「星核运行时」显式双词并存。反例：`core/hub/console_actions.go` 硬编码 `get_ticket/ack_ticket/ticket_id`；`core/situation/ingest.go` 白名单含 `ticket_id/alert_id`；`core` 运行配置含 `target_skill=os-ops`/`requester_scope=osops.*`（配置属部署数据，可接受）。 | **基本忠实**（1 处代码级业务标识泄漏需整改；概念/机制双词已披露） |
| skill 在触点侧、与 MCP 强绑定、动态加载、星核不留存 | skill 包存于触点 `skills.store_dir`；`ValidateManifest` 要求 `bound_tools` 全在本清单工具中；`PreparePlan` 校验 L2 签名/digest 与 L1 一致、L3 逐文件摘要、工具归属同触点（`activities.go:476-501,543-549`），跨触点拒绝；审批恢复 `ReloadSkill` 按原 `skill_ref` 版本+摘要重拉（`activities.go:927-995`）；触点保留历史版本（`skills.go`，测试 `TestSkillHistoryAndDigest`、`TestMS02ManifestHotUpdate`）；星核只存 Manifest 引用/digest，不存 `SKILL.md` 正文（`content_guard` 只记来源摘要）；脚本 skill 经 wazero 沙箱（`tests/ms10_sandbox_test.go`）。 | **忠实**（风险点：签名=触点自签，信任根=触点；D39 历史保留在 live 因清理未启用不会删但也不可见） |
| 双向通信和事件触发是中枢核心 | 南向同一 gRPC 双向流：事件上行（事件→L0→事件日志→4 消费者）、命令下行、心跳/背压/重放/确认全在同流；事件独立于工具调用（感知器写本地队列→上行；工具结果不生成事件）；断线续传/去重/信用/重放有集成测试（`TestDisconnectResumeNoLossNoDup`、`TestDuplicateEventsDeduped`、`TestCreditTighteningSlowsTouchpoint`）；`run-demo` 9 阶段；真实舱段 cut4/cut12/cut13 证据。 | **忠实** |
| 不希望每系统一个星锚（通用运行时） | 同一 `touchpointd` 二进制 + `touchpoint.json` + skill 包 + MCP server；多触点独立注册/按 `touchpoint_id` 路由（`TestMS04MultiTouchpointRegistrationAndRouting`、`TestMS04TouchpointDisconnectIsolation`）；MCP 工具层在触点侧可接外部 server（当前自研最小子集，接第三方前需补 2026-07-28 合规）。偏离：OS 感知器（systemd/journal）与 `osops` 知识以 Go 代码内建在通用二进制，不再「仅配置」；新系统事件形态不同需加代码；`mcp_server_url` 单数（聚合优先，R-12 不排期）。 | **部分忠实**（方向对；通用性被内置 OS 感知器与业务化工具后缀侵蚀） |
| 状态全部外置 | 进程级：`core.db`/`touchpoint.db`/Temporal 存事件/游标/任务/审批/回执/审计/急停/幂等；重启/kill -9 语义经 `scripts/restart-e2e` 与 `TestMS02StartupScanReconcile`、`TestMS10TemporalWorkerKillReplayRecovery`、`TestMS04TouchpointDisconnectIsolation` 验证；live core 重启后 pid 28528 健康。多实例：PG/Redis/对象存储路径已实现但仅本地/同进程双 app 验证（R1）；northbound 会话/订阅/上传仍进程内存/本地临时目录；live 单机 bbolt + Temporal SQLite 是单点文件；「外置」不等于「高可用」。 | **基本忠实（进程级成立；多实例/HA 不成立）** |
| 治理是关口，模型绕不过 | 星核 `PrepareStep`/`AuthorizeCommand` 强制：急停/接管/工具归属/权限/敏感度/预算/参数摘要/审批凭证/现签令牌；触点 PEP 本地复核：令牌/工具/权限/敏感度/摘要/幂等/审批人数/期限/序号窗口/未知 action fail-closed；写默认审批、不可逆双人互异、非请求人、拒绝必填理由、无自审批；测试 `TestPEPUnapprovedWriteNotExecuted`、`TestPEPIrreversibleRequiresTwoApprovers`、`TestApprovalFlowArgsDigestAndDualApproval`、`TestWorkflowEstopBlocksWriteCommand`、`TestR05*`、Eval 用例。口子：① 触点自报工具契约（可把破坏性工具标 READ_ONLY）→ 审批与 PEP 都按声明放行；② DEC-127 全局急停任何认证用户可触发；③ `task_hint` 可自抬 max_tool_calls/max_wall_time；④ readonly-check 绕过 PrepareStep/AuthorizeCommand；⑤ break-glass 60 秒未服务端强制、approvalSensitivity 缺省 S1；⑥ 代批在审计上与真人不可区分（仅令牌主体+comment）。 | **基本忠实（主路径牢靠；6 处口子需收口，其中 4 处为代码级）** |

---

## 4. 第四部分：业务逻辑推演（12 场景）

### S1 单系统故障自愈（基准口径）

**预期行为链**：VM 受监控服务（`cron.service`/`rsyslog.service`）失败或非计划停止 → 触点 `systemd-failed-poll`/`journal-unit-poll` 按 3s 间隔（R-16）感知 → 本地事件（`os.unit.failed` 等）→ gRPC 上行 → 星核 L0 去重写入事件日志 → `consumer_funnel` L1 规则 → Trigger Policy（条件/急停/接管/唤醒配额）→ Temporal `TaskWorkflow` → `PreparePlan`（L2/L3 skill 拉取校验 → anspire 推理 → Manifest）→ 只读步骤自动执行 → 写步骤 `PrepareStep` 挂起审批 → 审批通过签发 `ApprovalCredential` → `ReloadSkill` → `Command` → 触点 PEP 复核 → `osops.restart_unit`（硬白名单）→ 签名 `Receipt` → 星核验签/绑定/对账 → 复核步骤 → `FinalizeTask` succeeded → 情景记忆 + 审计哈希链。

**SD 条款**：§1.2 INV-01..10、§3.2.6、§5.3 MOD-09/11、§6.2.1–6.2.3、§6.2.8、§6.3、§10.5。

**代码与测试**：`core/orchestration/{workflow,activities}.go`、`touchpoint/{pep,channel}.go`、`core/governance/governance.go`；测试 `TestWorkflowApprovalLoop`、`TestWorkflowRetryNoDuplicateSideEffect`、`TestWorkflowReconcileAfterLostReceipts`、`TestDisconnectResumeNoLossNoDup`、`TestPEPRetryNoDuplicateSideEffects`、`TestMS02CancelFlow`、`TestMS07RealIrreversibleAndReject` 等；真实证据 `var/ms12-evidence/acceptance-report.md`：cut4 首闭环 6 步、cut12 五轮 5/5 succeeded、cut13 接管/隔离恢复 6 步 succeeded、审计 705 valid；`var/ms12-evidence/cut12-summary.json` 五轮端到端均值 19.593s，DEC-120 R-16 复测 5 轮端到端均值 9.952s/中位 10.166s、自动环节均值 9.592s/中位 9.692s、tokens 均值 5611（−4.9%）。本次只读核验：core pid 28528 存活、控制面 `/healthz` 200、北向 `/hub/v1/healthz` 200、`/` 发现索引 200、`/console/` 200、未认证 `/hub/v1/tasks` 401 `ERR_CN_AUTH_INVALID`。

**判定：成立（基准口径）**。边界：① 真实舱段只接了 `os-systemd` → 唯一触发器 `trg-cabin1-os-unit-failed` 只消费 `os.unit.failed`；`os-journal` 的 `os.service.abnormal_restart` 虽可通过 L1 规则（`payload.reason=unexpected_stop`）但没有任何触发器消费 → `trigger_no_match`（验收 #2 的 `l1_passed=10/triggered=5/trigger_no_match=5` 即此），该事件类目前是死路（I15）；② MTTR 目标按 DEC-120 仍未完全达标（端到端均值 9.952s > 9.797s，差 155ms；中位达标）；③ 审批依赖人工/授权代批（S2）；④ 单机 bbolt/Temporal dev 无高可用（S4/S10）。

### S2 审批分支全树（超时、拒绝、代批、双人、break-glass、自审批攻击）

**预期行为链**：`PrepareStep` 判定写操作需要审批（可逆写 1 人、不可逆写 2 名互异非请求人）→ `CreateApproval`（绑定 task/run/step/tool/args_digest/idempotency）→ 工作流挂起等待 `approval_decision`/`estop`/`cancel`/超时 → 各分支收敛并留审计。

**SD 条款**：§2.7、§3.2.6、§3.3.1 CTR-N-04、§4.10、§6.2.2、§6.2.5、§8.3 CTR-N-12、§10.5、DEC-09/10/50/101/108/126。

**代码与测试**：`core/governance/approval.go:321-525`（`DecideApprovalAs`）、`core/hub/service.go:675-852`（`BreakGlassApproval`/`DecideApproval`/`DecideApprovalBatch`）、`core/orchestration/workflow.go:546-694`（`waitApproval`）、`approval.go:670-726`（取消未决）；测试 `TestMS05ControlPlaneAuthRolesAndApprovals`、`TestMS07RealIrreversibleAndReject`、`TestR05ApproverLevelMatrixAndIrreversibleDual`、`TestR05BatchApprovalPartialSuccess`、`TestR05BatchApprovalDeniedPerItemIsolation`、`TestR05SLADefaultAndNotifyEndToEnd`、`TestConsoleV2BreakGlassApprovalRevealedAudited`、`TestWorkflowEstopBlocksWriteCommand`、`TestWorkflowEstopSignalCancelsWaiting`；Eval 用例 `case-approval-rejected`、`case-irreversible-two-approvers`、`case-irreversible-partial-approval`、`case-self-approval-denied`。

**逐分支判定**：
- **审批人不在（超时）**：`waitApproval` 超时 → `fail(TaskFailed, "approval_timeout")` → `FailTask` 调 `CancelOpenApprovalsForTask` 把 pending 置 `canceled`；`cut5-expiry-result.txt` 实测 `task=failed/approval_timeout`、`approval=canceled`、`steps step-5=waiting_approval`、`reconciled=false`。与 SD「expired」不一致（GA-01）；超时分支在 `tests/` 中没有独立单测（只有 eval 离线运行器模拟 `approval_timeout`）；live 通知 webhook 为占位 `127.0.0.1:18090`，审批人不在时实际上没有任何有效通知（R4）。**判定：缺口（状态语义/步态/通知/测试）**。
- **拒绝**：`rejected` 必填非空白 `comment`（CTR-N-04）；`DecideApprovalAs` 写 `rejected` 审计与状态，发 `rejected` 信号 → 任务 `failed/approval_rejected` → `FailTask` 触发补偿调度（无成功写步骤则无操作）；`TestMS07RealIrreversibleAndReject` 验证工单未被触碰；Eval `case-approval-rejected` PASS。**判定：成立**（真实舱段未演练拒绝，R11）。
- **代批**：没有独立的委托/代批模型。审批人身份完全取自 Bearer IdP 令牌的 `sub`；若他人或 AI 持用 `user/it-ops` 令牌提交，系统记录 `approver=user/it-ops`、jti 与 comment，审计与真人不可区分（cut12 代批即如此，已如实写明 comment）。`shared/identity` 支持 RFC 8693 `act` 链，但本地 `idp-mint` 令牌不带 `act`，审批路径也不要求 `act`/二次证明。**判定：依赖假设**（合规性依赖「IdP 令牌不共享、持令牌者即审批人」的组织假设；与 D46/DEC-101「审批不可由模型/agent 代签」存在口径缝；建议独立主体+act 链或明确政策，I20）。
- **双人审批**：`RequiredApprovals(IRREVERSIBLE_WRITE)=2`；`DecideApprovalAs` 拒绝同一审批人重复（`already approved`，hub 映射 403；终态后再决定 409 `ERR_CN_APPROVAL_NOT_PENDING`）；`ValidateApprovalCredential` 与 PEP `validateApproval` 都校验凭证内互异审批人数 ≥ 2；`TestApprovalFlowArgsDigestAndDualApproval`、`TestR05ApproverLevelMatrixAndIrreversibleDual`、`TestPEPIrreversibleRequiresTwoApprovers`、`TestMS07RealIrreversibleAndReject` 覆盖；真实舱段 `osops` 只有可逆写，未演练（R12）。**判定：成立（测试/Eval 层），真实舱段依赖 R12**。
- **break-glass**：仅当审批敏感度高于审批人 ceiling 时触发；hub 列表/详情对 S2/S3 返回裁剪视图（`Trimmed=true`，清空 summary/impact/rollback/args_digest/idempotency/actions）；`POST /hub/v1/approvals/{id}/break_glass` 要求合资格审批人、非空理由、pending 且超 ceiling，写 `approval/break_glass_revealed` 审计并返回摘要/参数/Manifest/steps；`TestConsoleV2BreakGlassApprovalRevealedAudited` 证明 auditor/非审批人/空理由被拒、揭示内容含参数/计划且审计链 valid、决定后再次揭示 409。缺口：60 秒仅响应字段、服务端无强制/无重复限制/决定前不要求曾揭示；端点未进契约主表。**判定：部分成立**。
- **自审批攻击**：`DecideApprovalAs` 以精确字符串比较 `approver == cur.Requester` 拒绝；与角色/白名单无关；hub 审批视图只向请求人/同部门/合格审批人/特权角色返回，请求人即使拿 ticket 也不能自审批（Eval `case-self-approval-denied`、`TestMS05ControlPlaneAuthRolesAndApprovals`、`TestR05ApproverLevelMatrixAndIrreversibleDual`）；`idp-mint` 是本地开发铸造器（可铸造任意 `sub` 令牌），生产由公司 IdP 约束。**判定：成立**（前提：IdP 签发边界不被绕过；本地开发铸造器不得暴露到生产）。

**总判定：部分成立**（主分支成立；超时语义、代批委托、break-glass 强约束、真实拒绝/双人演练为缺口/假设）。

### S3 触点失陷进阶（VM root、进程被替换、凭证泄露、恶意清单与假事件注入）

**预期行为链（按防线分层）**：攻击者取得 `cabin1-vm` root → 读取 `touchpoint.key`/mTLS 私钥/`touchpoint.db`/skill 目录 → 可完美冒充触点（mTLS + ed25519 pin 双校验均通过）→ 签名伪造事件/清单/回执；或直接替换 `touchpointd` 二进制。星核侧防线：Hello 校验 pin+证书身份、清单验签+契约校验、L0 去重/事件日志、漏斗/触发条件、治理审批、PEP/回执验签、审计链、证书吊销断开。

**SD 条款**：§2.5、§2.7、§3.2.1–3.2.7、§3.2.11、§4.10、§6.2.5、§9.1 DEV-21、§10.5、v7 §10.2 T1–T13、DEC-43/44/47、R6。

**代码与测试**：`core/gateway/gateway.go:594-852`（mTLS 身份/吊销/pin）、`handleRegister`（884-986）、`handleEvent`（1183-1272）、`handleReceipt`（1384-1450）；`core/registry/registry.go:129-232`（契约校验与缺省最严）；`touchpoint/pep.go`；吊销测试 `TestMS05MTLSIntegration`、`TestMS05SensitivityDefaultsAndOwnerless`；失陷演练 `var/ms12-evidence/cut13-compromise-*`（吊销→7 次 `mtls_rejected ERR_AUTH_CERT_REVOKED`→新任务 `plan_failed: touchpoint_unavailable` 0 命令→`cancel_remote_failed: touchpoint_unavailable`→重签重连→6 步 succeeded）；`var/ms12-evidence/cut13-final-state.json`。

**防线逐层判定**：
- **攻击者拿到 VM root**：可读走触点全部密钥与数据；可用合法证书+pin 密钥重连（除非先吊销当前序列号）；可伪造已签名事件、清单、回执；本地 MCP 工具本来就在本机，root 无需中枢授权即可操作本机系统。**这一层无技术防线**（设计上触点主机就是信任根；D21「触点失陷不连带中枢」只能限制连带范围，不能阻止触点本身作恶）。
- **可作恶范围（被什么限制）**：① 不能伪造 `RequesterToken`/`ApprovalCredential`（星核 ed25519 私钥不在触点；命令只能由星核治理后签发）；② 通过伪造事件触发任务时，仍受触发器（source/event_type/条件/唤醒配额/急停）、skill 绑定工具列表、`require_bound_tools=true`、计划 steps≤12、预算/工具调用上限约束；③ 但其**自签清单可把破坏性工具标为 `READ_ONLY`**（`registry.ValidateManifest` 只补缺省、不核实真实性）→ 无审批自动执行，且是「星核发命令、触点执行」，PEP 也按其自报契约放行；④ 可声明新工具/新事件源/新 skill 版本（只要 `bound_tools` 在本清单工具中、契约结构完整），`CapabilitiesManifestChanged` 热更新即生效；⑤ 可伪造 `allowed/succeeded` 回执（星核按触点公钥验签通过）→ 对账「成立」但实际未执行，审计链记录的是伪造事实；⑥ L0 不校验 event source 是否属于清单/订阅、不限制 payload 大小（GA-15），可刷事件/大包放大磁盘与消费者负载。
- **进程被替换**：无二进制度量/远程证明；同一身份密钥+证书 → 重连完全被接受，pin 双校验不提供完整性证明。检测只能靠行为/审计异常。
- **凭证泄露**：`RequesterToken` TTL 60s、绑定 audience/task/run/step、`act=agentos-core`；PEP 校验验签/audience/act/sub/dept/过期/未来 5 分钟，但**不校验 token 的 task_id/run_id 与当前命令一致**（SD 3.2.6 也未要求）；对同触点同主体 60s 内泄露窗口可被重放（现实中需能向触点注入命令流，等价于已控制触点）。`ApprovalCredential` TTL 300s，绑定 tool/args_digest/idempotency/task/run/step/审批人；同键不同摘要幂等冲突、同键同摘要返回原回执；重放受幂等表拦截。系统凭证在触点 env/secrets 中（`credentials.go` 默认 `env`，vault/kms 未实现），泄露后可直接访问系统，超出中枢可控范围；R08 注明「系统凭证尚未自动注入 MCP CallTool」。
- **恶意清单（假工具/假事件注入）**：结构校验与安全缺省成立（缺 side_effect→IRREVERSIBLE、缺 sensitivity→S3、空权限需 `*`、缺 rollback→none）；但信任面包括：side_effect 真实性、tool 名称空间（无前缀强制）、清单规模上限（工具/skill/事件源数量与描述大小无上限）、事件源名称任意并自动获得 Subscribe、payload 无大小上限。事件注入后，L1 规则/触发器为配置白名单，假事件若不匹配则 `no_rule_match`/`trigger_no_match`（有记录但无害）；匹配则进入正常任务流。
- **吊销后（R6 已知）**：mTLS 握手拒绝（6ms 检测，cut13 证据）+ 断开连接 + 审计 `cert_revoked`/`touchpoint_disconnected` + registry `connected=false`；但**没有隔离态**：`Registry.All()` 仍返回该触点与工具/skill（`FindSkill/FindToolOn` 不检查 `Connected`），新事件触发仍会选中其 skill → 建任务后 `PreparePlan` 在 `DescribeSkill` 失败为 `plan_failed: touchpoint_unavailable`，**白耗唤醒配额与任务记录**；在途 `waiting_approval` 任务/审批不自动收敛（需人工 cancel；cut13 证明取消审计含 `cancel_remote_failed`）；已入库事件不隔离/不回滚态势；隔离期间强行批准未在测试/演练中验证（按代码推演会签发凭证→`DeliverApprovalDecision` 失败→`ReloadSkill` 取不到 skill→任务 `failed/skill_reload_failed`，无命令下发）；证书吊销表仅本实例内存更新（多实例不传播，GA-16）；`RevokeTouchpointCertificate` 要求在线。

**判定：缺口**。站得住的部分：吊销/断开/审计链、命令无法伪造、PEP 独立复核、幂等与审批凭证绑定、缺省最严格式。接不住的部分：信任根（触点自报契约/回执/事件真实性）、无远程证明、失陷无隔离态/事件隔离/在途收敛、吊销跨实例不传播、manifest 规模与 L0 source/payload 校验缺位。建议补：quarantine 状态与自动收敛（R6）、把 side_effect/只读声明纳入舱段准入评审/多源交叉验证、L0 校验 source∈清单+payload 上限、吊销共享表/每次握手查共享存储（P0-3）、隔离期禁止审批通过（或明确拒绝策略）。

### S4 星核侧故障（重启、宕机、数据损坏、Temporal 不可用、模型网关不可用与预算暂停语义）

**预期行为链**：星核进程崩溃/重启 → 状态在 `core.db` + Temporal；冷启动窗口等待期望触点重连（或 max_wait 15s 超时）→ 启动扫描未闭环 Step 自动对账 → 分发器从消费者游标继续；Temporal 不可用 → 拒绝新任务但保留在途；模型网关不可用 → 按预算/重试语义处理。

**SD 条款**：§3.2.8、§4.7、§6.2.3、§6.2.9、§6.3、§7.9、DEC-31/34/40/95。

**代码与测试**：`core/orchestration/{workflow,activities,orchestrator,startup}.go`、`core/gateway/gateway.go`、`core/app/app.go`；测试 `TestMS02StartupScanReconcile`、`scripts/restart-e2e`（星核/触点/双杀三场景）、`TestMS10TemporalUnavailableRejectsNewAndPausesInflight`、`TestMS10TemporalWorkerKillReplayRecovery`、`TestMS10TemporalNamespaceHealthCheck`、`TestMS03BudgetPauseApproveToolCalls`、`TestMS03BudgetPauseApproveWallTime`、`TestMS03BudgetTokensAndCost`、`TestMS03BudgetTimeoutAndReject`、`TestMS03BudgetFailureModeLegacy`；live core 2026-12-28 09:22 重启后 pid 28528，`/healthz` 200，`cold_start=false`（`var/cabin1/core.json` 无 `cold_start` 段），上次结案证据 `audit_count=705 valid=True tasks_total=33`。

**分子场景判定**：
- **星核重启/宕机**：状态外置与启动对账成立（restart-e2e 三场景断言事件不丢不重、幂等副作用 1 次、审批凭证跨重启不变、审计 valid）。但 live 实际是单进程 bbolt `core.db`（4MB）+ Temporal dev SQLite `temporal.db`（2.5MB）单机文件，无复制、无自动备份计划、无 WAL/PITR；所有状态同时依赖本机磁盘。宕机期间北向/网关一并不可用（同进程），触点只可本地排队（有界 256，溢出淘汰 NORMAL/LOW，event_log 1000 可重放）。
- **数据损坏**：`core.db` 损坏/无法打开 → 进程启动失败；无自动校验/从副本恢复流程；流水线遇到坏记录会「跳过并推进游标」（SD MOD-07），审计链仅在显式 `Verify` 或查询时发现；无核心库之外的审计锚定。**依赖单点文件完整性，无冗余**。
- **Temporal 不可用**：`StartTask` 2s 健康检查（`GetSystemInfo`+`DescribeNamespace`）拒绝且不落任务（`orchestrator.go:98-107`），北向 `SubmitIntent` 返回 `503 ERR_CN_STREAM_UNAVAILABLE`；漏斗消费者对 `StartTask` 错误返回 error，分发器每 150ms 重试同 seq → backlog 上涨 → 信用背压收紧/暂停（设计成立）；在途工作流随引擎不可用暂停、恢复后继续；命名空间状态未校验（R14）、`CreateTask`→`ExecuteWorkflow` 窄竞态仍在（失败留 failed 任务）。
- **模型网关不可用**：`PreparePlan` 调用推理失败按 `inference.max_attempts`×工作流 `PreparePlan` 3 次重试，耗尽后 `plan_failed` → 任务 `failed`；不进入等待/重排队/降档；事件已被消费（`funnel_seen` 已占），网关恢复后不会自动重跑该事件，只能等新事件（且消耗唤醒配额）。与 SD §6.3「按预算排队或降级档位（目标）」一致地记为未实现目标，但生产上是明确缺口（I6）。
- **预算暂停续批**：`budgets.on_exceeded=pause`（默认；live 确认 `on_exceeded=pause`、`extension_timeout_ms=600000`）；`CheckBudget`/`CheckUsageBudget` 报 `budget_exceeded` → 工作流 `waitBudget` 置 `waiting_budget`、审计 `budget_paused`；`ApplyBudgetExtension` 累加并重试原规划/步骤，拒绝/超时 `failed`；0 值不限；`Extend` 负值/全零/超 `eval.budget_limits` 被拒（`ValidateBudgetExtension`）。测试 5 个 `TestMS03Budget*` 全过。语义成立；注意模型 token/cost 超限是在模型调用**之后**才检查，批准延期后 `continue` 会**再次调用模型**（tokens 再次消耗），且若客户端用 `task_hint` 提高 wall/tool 预算（GA-14）会绕过默认上限。**判定：部分成立**。

**总判定：部分成立**（进程级状态外置与对账强；模型网关故障不排队；live 存储/执行引擎单点无备份；预算暂停续批成立但模型超限后再次调用的成本语义需注意）。

### S5 跨系统/第二舱段接入推演（按 SD §3.2.11 成本模型走完整路径）

**预期行为链（接入路径与卡点）**：
1. **身份与白名单**：在 `core.json` 的 `expected_touchpoints[]` 新增 `touchpoint_id/owner_dept/scope/public_key`（必填 owner_dept；无主拒绝启动）；需重启星核生效（无热加载）。**卡点**：无产品化证书签发/轮换 CLI（cabin1 证书由 `openssl`/`var/tmp/cut13-resign.go` 临时脚本签发，`shared/identity/pki.go` 的生成能力仅在测试中使用）；证书 30 天有效（P0-3）。
2. **部门与权限**：触发器的 `dept_id`、`requester`、`requester_scope`、`max_sensitivity`；审批人映射 `approvers.allowed`/`roles`/`levels[]{dept_id,touchpoint_id,tool,risk,allowed,roles}`；live 仅 `allowed=["user/it-ops"]`、`roles=["approver"]`、`levels=[]`。**卡点**：审批人映射存在但需要人工配置并重启；本地 IdP 需手工 `idp-mint`（R8），无 OIDC discovery/token/refresh/revoke；多部门审批人需要真实 IdP 角色。
3. **事件 schema 与感知器**：触点 `sources[]` 需 `kind`。现有 kind 只有 `alert-poll`（仅适配 demo `GET /api/alerts` 形状）、`systemd-failed-poll`、`journal-unit-poll`（`os_perceiver.go`）；新系统若不是这三种形态，需要**写 Go 感知器代码**（与 §3.2.11「仅配置」不符，D-06）；`kind` 写错会静默回落到 `alert-poll`（GB-10）。清单 `events[]` 自动授予订阅；L1 `funnel.rules[]` 与 `triggers[]` 在 `core.json` 中，**需重启**；触发器每事件只执行首个匹配（`trigger.go` 匹配后直接 return）；`local_prefilter` 默认 false；唤醒配额与累计上限要按真实量设置（live 为 2/min、30 累计，P0-7）。
4. **MCP 适配**：优先现成 MCP server（§3.2.11 策略 1）——但当前 `touchpoint/mcp.go` 自实现 HTTP JSON-RPC 最小子集，不发 2026-07-28 必需的 per-request `_meta` 与 `Mcp-Method`/`MCP-Protocol-Version`/`Mcp-Name` 头，`osops` server 也不校验（MS-13 结论、DEC-129），接入第三方 server 前必须先补合规（I12）；自写薄适配可用 `osops/mcpserver`/`demo/mcpserver` 参考，但无产品模板/脚手架。工具契约在 `touchpoint.json` 的 `tool_contracts{}` 配置（权限/敏感度/回滚/副作用/幂等/compensation_tool/tool_version/tags），缺安全字段按最严补齐（S3/不可逆/空权限需 `*`/rollback none）。**卡点**：系统凭证提供方仅 `env`（env 文件/环境变量），vault/kms 未实现；`ResolveCredential` 接口存在但**未自动注入 MCP `CallTool`**（R08 残余），真实带鉴权的 MCP server 需自己从环境读取或等待适配。
5. **Skill 包**：在触点 `skills.source_dir` 放 `skill_id/version/{manifest.json, SKILL.md, procedure.json}`；`bound_tools` 必须在清单工具中且同触点；`skills.source_dir` 监听（默认 500ms）或 `PublishSkills` 触发重签清单并上行 `CapabilityManifestChanged`；历史版本不可变保留（D39）；`procedure.json` 在 anspire 下可选、SKILL.md 必需。
6. **审批人映射与通知**：见第 2 步；通知 webhook 仍占位（R4）；approval SLA/提醒可配（`approval.sla_ms`/`remind_before_ms`，live 未配）。
7. **门禁、评测与运维**：新增/修改触发器若走控制面 `POST /api/admin/policies/trigger` 必须过 `eval.Gate`：当前 `eval/sets/minimal-v1.json` 只覆盖 mock `alerting.*` 工具（权限 `alerting.read`/`alerting.ticket.ack`）、`eval.model_tiers` 默认 `mock-deterministic-v1`，而 live 触发器是 `osops.read`/`osops.service.restart` 与 `model_tier=ops-default` → **真实舱段策略经控制面提交会被门禁拒绝**（GB-14）；因此新舱段触发器只能改 `core.json` 重启；要支持运行时更新，需部署配置 + 新 Eval Set（真实工具/权限/档位映射）并重跑门禁。观测/审计/保留期清理默认未启用（GA-11）。跨系统流程见 S6/GA-02。

**SD 条款**：§3.2.11（星锚接入成本模型与五条规模化策略）、§2.5/MOD-17、§3.2.1–3.2.7、§3.2.10、§4.10、§5.4、§6.2.7、§8.5、DEC-41/43/44/106/111/115/120/129、v7 §4A.6 第 10 条（D38）。

**判定：缺口（依赖假设多）**。成本模型「①②③④＝分钟/小时级、仅配置」偏乐观：④ 事件源需按形态写代码；② MCP 需合规+凭证注入；证书/IdP/审批人映射/门禁/Eval Set/重启均需人工；跨系统任务编排不支持。按现状接入第二个**同构**（有 `alert-poll` 或 OS 两 kind 事件形态、无鉴权 MCP、可复用 local CA 与已配审批人）的系统可小时级完成；接入异构真实系统按 2–5 人日 + 代码/配置评估（I11）。

**补充代码与测试证据**：`touchpoint/{config,os_perceiver,touchpoint,skills,mcp}.go`、`core/registry/registry.go`、`core/orchestration/activities.go:435-560`、`core/eval/gate.go`、`core/control/http.go:1010-1150`；测试 `TestMS04MultiTouchpointRegistrationAndRouting`、`TestMS04TouchpointDisconnectIsolation`、`TestMS05MTLSIntegration`、`TestSkillHistoryAndDigest`、`TestMS02ManifestHotUpdate`、`TestR03TouchpointManifestAndSkillSummaryFlow`、`TestOSSourceConfigDefaultsAndValidation`、`TestMS09ControlGate*`；接入证据 `docs/design/ms11-decision-gate.md`、`docs/design/ms13-mcp-binding-eval.md`。

### S6 跨系统联动：A 系统故障影响 B（依赖 edges=0，态势依赖建模是否缺能力）

**预期行为链**：A 系统故障事件 → 态势更新 A 状态/异常 → 既有依赖模型（A→B `depends_on`）→ 影响传播/关联告警/影响推理任务（B 受影响提示或联动触发）。

**SD 条款**：v7 §3.3/§4A.5（同源/拓扑关联、已知问题匹配）、SD §2.8、DEC-12（6 类对象含 Edge）、§5.6 MOD-28（六类对象、依赖）、§8.6 CTR-D-10、§9.1。

**代码与测试**：`core/situation/ingest.go:795-835`（只有事件 payload 带 `from_ref/to_ref/type/edge_type` 才能建边）；`ingest.go:1495-1498`（人工纠错只允许改 edge 的 `confidence`/`ttl`，不能新建边）；`core/app/app.go:616-688`（周期对账快照只生成 System+CapabilityMatrix，无 Entity/Anomaly/Edge）；`touchpoint/os_perceiver.go` 产生的事件 payload 无依赖字段；`core/funnel/trigger.go` 只匹配单事件字段，无跨源/相关条件；`core/funnel` 无 L2 关联/已知问题匹配（SD §2.4 标 ○）；测试 `TestMS08Situation*` 覆盖过滤/纠错/对账，但真实舱段证据 `cut9-12-situation-after.json` 明确 `edges=0`。

**判定：缺口**。态势模型表面上具备 Edge 桶与查询/纠错接口，实际上是「空心」的：没有边的事实来源（无 CMDB/配置导入、无依赖发现、无 registry 快照边）、人工不能建边、没有影响传播或跨源关联规则、没有把「A 故障影响 B」带进推理或触发。当前只有各自独立的事件→任务。要做能力需：① 边来源与创建路径（配置/CMDB 导入/纠错允许新建边或专用接口）；② 态势关联/影响查询（按 from/to 展开）；③ 跨源规则/关联触发（A 故障时生成关联上下文或二次任务）；④ 与脑内推理的上下文装配（态势快照已进 Manifest.Context，但无边可读）。粗估 2–4 人日（不含拓扑自动发现）。

### S7 告警风暴/高吞吐：背压、配额、去重的真实边界（已知未压测）

**预期行为链**：触点本地预筛/限流/有界队列 → 信用背压暂停/减速 → 星核 L0 去重 → 漏斗 L1 风暴抑制 → 唤醒配额 → 限流任务创建速率；积压不丢（可重放）。

**SD 条款**：§3.2.4、§3.2.5、§3.2.9、§3.6、§8.5、DEC-24/25/26/30/35/39/47、§9.4（未压测）。

**代码与测试**：`touchpoint/policy.go:81-153`（本地预筛/预算 60s 窗口限流，进程内单窗口不按源）；`touchpoint/store.go:149-273`（`max_unacked_queue` 有界淘汰 NORMAL/LOW，HIGH/CRITICAL 保留；`event_log_max_events=1000`）；`touchpoint/channel.go:394-481`（多源轮询、信用令牌、每发一条 `credit--`）；`core/gateway/gateway.go:1282-1367`（backlog=末 seq−最慢消费者游标；>=high 暂停；>=low 减速；增量信用 `grant_seq`）；`core/pipeline/dispatcher.go`（每消费者单 goroutine、单批 32、失败 150ms 重试）；`core/funnel/funnel.go:91-109`（同源 60s 窗口 `max_per_window` 风暴抑制，内存状态重启清零）；`core/governance/governance.go:386-474`（UTC 固定分钟/小时/天窗口 + 累计上限，持久化在 `quota` 桶）；测试 `TestMS02MultiSourceFairness`、`TestMS02QueueOverflowBounded`、`TestMS02StrictCreditWindow`、`TestMS03OverflowEvictedEventReplayable`、`TestMS03WakeupQuotaPersistentAndLayers`、`TestMS03MaxWakeupsCumulativePerTrigger`、`TestCreditTighteningSlowsTouchpoint`、`TestFunnelStormSuppression`；`run-demo` 场景 7 信用背压（24 条注入、暂停→恢复 28 条）。**无任何吞吐/风暴压测**（仅 MS-08 态势 10 万实体基准）。

**真实边界**：
- 触点侧：live `local_prefilter=false` → **不上行前预筛**，全部事件都进本地库并尝试上行；`BudgetUpdate` 来自 `budgets.default.max_wakeups=100`（live）→ 触点本地 60 秒窗口**跨所有源合计**限 100 条/分钟（`budgetWindow` 单数组，重启清零）；超过即丢弃不入库（`events_budget_throttled`）。
- 星核侧：L0 对每条事件单事务追加 `events`+`dedup`+`acked`（写放大）；消费者串行；漏斗 `storm.max_per_window=20`/60s/源（live 配置）在 L1 通过后抑制，但事件已落库并被 audit/situation 消费；`funnel_seen:<dedup>` 依赖清理任务删除，而 live 清理未启用（GA-11）→ 键只增不减（低量无害，长期增长）。
- 背压：credit 窗口默认 16/低 4/高 8（live 未配）→ backlog 达 8 即暂停，触点有界队列 256 溢出淘汰低优先级；`StartTask` 每次含 2s 级 Temporal 健康检查（两次 RPC），串行漏斗在高触发率下会被 RPC 拖慢并放大 backlog。
- 配额：live 触发器 `wakeup_quota_per_min=2`（UTC 分钟边界可双倍突发）且 `wakeup_total_limit=30`（**生命周期累计**，无重置端点、无告警、只有 `wakeup_quota_exceeded` 计数；按代码按 30 次触发后永久拒绝，除非改配置重启或运行期 Upsert——后者重启回退，GA-10/P0-7）。真实告警风暴下这个上限 15 分钟就可能耗尽，之后自动处置静默停止。
- 去重：`(source,cursor)` 永久（`acked` 只增）；`dedup_key` 窗口 60s（查询时判过期）；OS 事件 dedup_key 含时间/游标/episode，重复概率低；恶意/故障触点游标回退会被 `(source,cursor)` 判重。
- 判定：**部分成立**。有界、信用、去重、风暴抑制、配额持久化都能工作且方向正确；但**没有压测基线/容量数字**，本地预筛关闭、本地限流不分源、累计唤醒上限过小且无恢复/告警、漏斗串行+健康检查开销、清理未启用导致 KV 键膨胀。属于「未验证的真实边界」，生产前需要压测与参数重定（E9/P0-7）。

### S8 外部 agent 规模化：从 1 个 pi 到 N 个外部 agent

**预期行为链**：外部 agent 凭 IdP 令牌经 `GET /` 发现 → Agent Card/手册 → REST `POST /hub/v1/intents` 或 A2A `message/send` → `core/hub.SubmitIntent`（身份重建、权限/敏感度校验 skill、幂等、限流、创建任务）→ 进度/终态查询、事件续传、审批带外/票据 → 审计按主体归属。

**SD 条款**：§2.6、§3.3、§8.3 CTR-N-01..17、§4.10、R8、R13–R16、DEC-48..52/107/108/116..119。

**代码与测试**：`northbound/server.go`（发现/Agent Card/REST/A2A/OOB）、`northbound/adapters/a2a/a2a.go`（`SendMessage/message/send`、`SendStreamingMessage`、`GetTask/tasks/get`、`ListTasks/tasks/list`、状态映射）、`core/hub/service.go:367-552`（意图幂等、限流、skill 自动选择、预算）；测试 `TestMS06NativeEndToEndAndOOBApprovals`、`TestMS06NorthboundRealEndToEnd`、`TestMS06AdaptersA2AStubAndStateMapping`、`TestR04*`、`TestR13*`、`TestR14*`、`TestR15*`、`cut9` pi agent 7/7 实测。

**规模化缺口**：
- **身份与令牌**：R8 无 OIDC discovery/token/refresh/revoke 端点；目前靠 `var/cabin1/tools/idp-mint.go` 手工铸本地令牌（2h TTL，无自动刷新，无吊销列表——只有证书吊销）；N 个 agent 需要 N 次手工铸造与分发；每个 agent 的 `sub` 不同但都使用同一本地签名密钥，无客户端注册/信任分级。
- **配额与限流**：`SubmitIntent` 调 `AllowWakeupLayers(ident.DeptID,"northbound","northbound-intent",0,0)`，依赖 `quota.dept` 配置；live `core.json` 无 `quota` 段 → **无限流**（返回 true）。每个意图都会触发一次完整模型规划（真实 anspire 费用/tokens），N 个 agent 可无上限并发提交；`task_hint.max_tool_calls/max_wall_time` 可自抬单任务预算（GA-14）；token/cost 上限是任务默认 16384/1.0 USD，无按 agent/日聚合预算（`QueryCosts` 只读聚合，不拦截）。
- **审计归属**：`SubmitIntent` 审计写 `principal{user_id=sub, client_id, agent_id=star-core}`、`jti`、`act_chain`（本地令牌 `act_chain=[sub, star-core]`）；可按 sub/jti 追踪，但无独立「外部 agent 画像/配额/吊销」对象；同名 `sub` 共用令牌无法区分个体。
- **可见性**：`canSeeTask` 允许同部门所有任务可见（`core/hub/service.go:296-307`）；同部门多个外部 agent 彼此可见任务详情（步骤/摘要，受敏感度裁剪）——规模化前需确认是否期望（按 agent 隔离需独立部门或新可见性规则）。
- **会话与连接**：WS 会话/订阅/拉取队列在内存（30min TTL，断连即删），多实例不共享（GB-07）；REST 无状态但 `/notifications` 依赖存活 WS 会话（已文档化 404）；`/uploads` 内存+本地临时、不绑 owner（GB-05/06）。
- **A2A 适配**：方法别名齐全、状态映射齐全、SSE 轮询；`SendMessage` 幂等用 messageId/metadata.idempotency_key；ListTasks 默认 Limit 空 = 全量可见列表（大 N 下需分页/limit 由调用方传，已支持 limit 参数）。
- 判定：**缺口**。单 agent 零人工接入成立且实测 7/7；N 个 agent 规模化的身份生命周期、per-agent 配额/预算/限流、令牌吊销、可见性隔离、多实例会话都缺失。预计 I/O 侧治理补齐 3–5 人日（不含公司 OIDC 审批流程）。

### S9 长期运行演化：3 个月后的形态（2027-03 末）

**预期行为链**：保留期策略在后台运行：事件热 30 天/日志条数上限、任务/审批/unknown 90 天归档、回执/幂等 30 天、审计 1 年冷标记、记忆情景 180 天/语义 90 天复核、技能历史 180 天；证书轮换；skill 版本演化保留历史。

**SD 条款**：§4.8、§7.8、§7.9、§8.5、DEC-15/33/39/44/120、§9.4。

**代码与测试**：`core/retention/retention.go`（清理实现）、`core/memory/flow.go`（记忆清理）、`touchpoint/touchpoint.go:362-412`（清理循环/`Cleanup`）、`core/app/app.go:331-333`（仅 `>0` 启循环）、`core/audit/audit.go`（`ArchiveBefore` 冷标记）；测试 `TestMS03RetentionCleanupCore`、`TestMS03TouchpointRetention`、`TestMS08MemoryRetentionEpisodic`、`TestSkillHistoryAndDigest`。

**3 个月后实际形态（按当前 live 配置推演）**：
- **证书**：全部本地证书 30 天有效（约 2027-01-26 到期，距 3 个月还差 2 个月）→ 若不人工轮换：南向 mTLS 握手失败、触点在证书过期后无法重连（重启或重连即拒），北向 HTTPS 证书过期客户端报警/拒绝。**这是确定性的到期故障，不是概率事件**；且无到期告警、无自动续期、`RevokeTouchpointCertificate` 需在线、跨实例吊销不传播（P0-3）。
- **保留期清理未运行**：live `core.json`/`touchpoint.json` 无 `retention` 段、`ApplyDefaults` 不给 `CleanupIntervalMs` 默认值 → `runCleanupLoop` 不启动。3 个月后：星核事件、任务、审批、回执、unknown、审计全部只增不删；情景记忆（每任务一条）只增；触点 event_log 受 1000 条裁剪（内存内逻辑生效，与清理无关）、但 idem/receipts/unacked（acked 后裁剪）与 skill 历史不清理；`quota` 桶每分钟/小时/天新键永久累积（每个触发器每天约 1465 个键，3 个月约 13 万键，虽然单键很小但只增不减）；`funnel_seen` 键只增；`situation` 对象只标 stale 不删除、`situation_corrections` 只追加；`archive` 桶只增；`observability.log.jsonl` 只追加无轮转（当前 373KB/约 1 天量级，3 个月可能 ~30MB+）；`uploads` 临时文件无清理。按当前极低业务量 3 个月规模仍可控（数千任务、数万审计），但一旦接入真实告警量将明显增长；且 live `core.db` 4MB、`temporal.db` 2.5MB 均为单文件，无备份/压缩/归档计划。
- **审计归档**：`audit_hot_retention_days=365` 默认，3 个月内不到期；清理未运行则冷标记也不推进；无 WORM/SIEM/外部锚定；每次 `/hub/v1/audit` 全链 Verify O(n)。
- **skill 版本演化**：历史版本在触点 `store_dir` 不可变保留（D39）；审批恢复按版本+摘要可拉旧版（测试 `TestSkillHistoryAndDigest`）；但 live 清理未运行 180 天删除不会触发（安全）；清单 `manifest_version` 因 `GeneratedAtMs` 每次触点重启都变（R7）→ 注册表版本抖动、审计比对需知口径（增强项）。
- **证书轮换流程**：新序列号证书直接可用，旧证书吊销后失效（`TestMS05MTLSIntegration` 已测单实例）；多实例下吊销只在执行吊销的实例内存生效（GA-16），CRL 文件替换不热加载（仅启动加载）；无自动轮换调度。
- **判定：缺口**。机制层（清理/归档/轮换/历史保留）代码存在且单测通过，但 live 部署未启用清理、证书 30 天到期无自动化/告警、多实例吊销不传播 → 3 个月后不人工干预会出现证书过期导致断连；数据规模增长缺少护栏。最小修：打开清理间隔并纳入上述桶/文件（P0-4）、证书到期巡检+签发 CLI+吊销共享化（P0-3）。

### S10 企业生产落地：多实例、IdP/CA、生产存储（R1 已知，补全部署前清单）

**预期行为链**：生产环境以多实例无状态 `agentd` + 共享 PostgreSQL/Redis/对象存储 + 自建 Temporal + 公司 IdP/CA + 生产负载均衡运行；滚动升级、故障切换、kill -9 恢复、备份/回滚、证书轮换与审计归档均有可重复演练；任一实例/组件故障不丢事件、不重复副作用、不绕治理。

**SD 条款**：§4.4、§4.10、§7.5–7.7、§8.5、DEC-05/06/07/14/21/43..46/91..98/129、R1/R8/R14。

**代码与测试**：`core/app/app.go`、`core/store/postgres/*`、`core/registry/backend.go`、`core/gateway/relay.go`、`core/pipeline/dispatcher.go`、`core/backup/backup.go`、`cmd/agentos-backup`、`cmd/agentos-migrate`、`deploy/temporal/*`、`deploy/postgres/migrations/*`；测试 `TestMS10MultiInstanceSharedStateFailoverSingleConsumer`、`TestMS10TemporalUnavailableRejectsNewAndPausesInflight`、`TestMS10TemporalWorkerKillReplayRecovery`、`TestMS10BackupRestoreDrillPostgresAndObjects`、`TestMS10MigrationPostgresIdempotentShadowRollback`、`TestMS10Rework*`、`TestMS09ControlGate*`；证据 `var/ms10-evidence/`、`var/ms12-evidence/`、`docs/design/ms11-decision-gate.md`。均只在本地/同进程双实例/测试内伪 S3 验证，**未做真实独立多进程生产部署演练**（R1）。

**已有基础**：PG 存储（`kv_store` 权威 + 21 张 typed 投影表 + 事务/租约/迁移/影子读/回滚/备份工具）、Redis 注册表+租约+relay（HMAC/防重放/decision 验签）、对象存储 file/S3 客户端、Temporal prod compose、mTLS/本地 CA/吊销/CRL、IdP JWT 校验/JWKS/RFC 8693（local/idp 两模式）、控制面强认证/角色、健康探针、OTLP 指标/trace/日志、发布门禁；测试 `TestMS10*`、`TestMS09*` 等本地/同进程双实例通过；Temporal 生产 compose 已实跑（未开 mTLS）。

**部署前缺口清单（在 R1 之外）**：
1. **证书与 PKI**：公司 CA/SPIFFE 接入、签发/续期自动化、30 天证书与到期巡检、吊销共享（多实例）与 CRL 热载、离线吊销、控制面/北向服务证书轮换流程（P0-3）。
2. **IdP/OIDC**：OIDC discovery/token/refresh/revoke 缺失（R8）；RFC 8693 `idp` 模式仅代码路径，无真实 IdP 联调；无用户令牌吊销；`idp-mint.go` 仅本地开发，不得进生产；IdP 不可用时的降级语义未定义（认证失败即 401，可接受）。（P0-5）
3. **多实例状态共享**：northbound 会话/订阅/拉取队列/上传元数据与临时文件为进程内/本地目录（GB-05/06/07），L7 负载均衡下 WS/通知/附件失效——需 Redis/对象存储化或明确 sticky+共享对象存储；relay 已做；`consumer_leases`/配额已有 PG；Temporal worker 多实例可扩；`registry` Redis 已有；`wakeup quota` 在 PG（共享）但会话/上传不共享。（P0-6）
4. **生产存储与备份**：真实 PG 高可用（主从/故障切换）、Redis 哨兵/集群、真实 S3/MinIO 未验证；无 WAL/PITR；无定期备份任务/恢复演练（仅工具与本地演练）；PG 写并发受全局 advisory 锁串行未压测；无分区清理/归档；cleanup/归档/冷标记未启用（P0-4）；bbolt→PG 迁移已演练但未在生产演练（R1/P0-1）。
5. **Temporal 生产**：compose 显式未启用 mTLS（R14）；生产 namespace/task queue 已有但 `TaskWorkflow` 自身 v1→v2 未演练、`GetVersion` 为占位、`CreateTask→ExecuteWorkflow` 窄竞态、DescribeNamespace 状态未校验、worker versioning 未做真实升级演练；生产 Temporal 保留策略/归档未定。
6. **运维与可观测**：无生产部署清单（agentd/touchpointd/northbound 的 systemd/k8s 编排、滚动升级/回滚、健康探针接入、资源限额、非 root 只读根文件系统）；控制面/北向 HTTP 无超时（slowloris）与限流；日志无轮转；无告警规则（审计失败、证书到期、唤醒配额接近上限、链路断开、Temporal 不可用、模型网关错误率）；OTLP 未接公司 collector/SIEM；审计无 WORM/外部锚定；无容量/压测基线（E9）。
7. **身份/审批/通知运营**：live 只配置了单一审批人 `user/it-ops`、无 `approvers.levels`；通知 webhook 占位（R4）；无真实审批值守/升级（SLA/提醒未配）；代批无委托模型（S2/I20）；`estop.global` 回退需政策确认（D-04）；控制台/API 用户均依赖本地 tokens。
8. **配置与发布**：`core.json` 修改（新增触点、触发器、审批人、白名单）需重启（无热加载/蓝绿流程）；运行时策略/预算更新不持久化（GA-10）；证书/密钥/配置无版本号与回滚演练（除配置快照）；发布门禁未覆盖真实工具 Eval（GB-14/R2）。
9. **安全加固**：`task_hint` 预算夹紧（GA-14）；L0 事件 source 校验/payload 上限（GA-15）；uploads owner 校验/TTL/总配额（GB-06）；IM webhook 来源鉴权（GB-09）；`approvalSensitivity` fail-closed（GA-12）；readonly-check 去业务硬编码并走治理（GA-09）；`core` 与触点以专用非 root 账号运行、密钥文件权限、环境变量隔离（VM 侧已有 `agentos-tp` 账号与 sudo 白名单，需复用到生产模板）。
10. **灾难恢复**：RPO/RTO 未定义；无跨机备份；单机 `core.db`/`temporal.db` 丢失=全量丢失；审计链无法从对象存储恢复；`agentos-backup` 仅 PG 路径且未上生产。

**判定：缺口（R1 只是其中最大的一项）**。R1 演练需要做的同时，上述 1、2、3、6 是“不补就落地即坏”的项；4、5、7–10 是生产审计必问项。粗估生产就绪最少 10–18 人日（不含公司 IdP/CA 对接审批与真实机型环境准备）。

### S11（自选）在途写命令的失败/unknown 判定与取消竞态

**预期行为链**：写命令已下发但 MCP 传输失败/超时/取消 → 星核不能确定副作用是否发生 → 回执应为 `unknown` 或触发 `ReconcileStep`（查触点幂等/在途表）→ 已执行按结果、未执行则失败，绝不自动重试写；任何阶段取消/急停/接管都能收敛。

**SD 条款**：§3.2.6 第 4/5/9 步、§6.2.3、§6.2.5、CTR-S-09/16/20、DEC-28/31/40、§6.3。

**代码与测试**：`touchpoint/pep.go:307-479`（MCP 错误→`outcome=failed`；写成功/失败均写幂等表）；`touchpoint/pep.go:481-541`（`handleReconcile`）；`core/orchestration/activities.go:1337-1353`（等待回执 err→Temporal 重试后进对账）、`1365-1476`（回执 `outcome=failed` 直接落 StepFailed 并返回 failed）；`core/orchestration/workflow.go:740-880`（`failed`/`denied`→任务失败；只有 `unknown`/execErr→`ReconcileStep`）；测试 `TestWorkflowRetryNoDuplicateSideEffect`、`TestWorkflowReconcileAfterLostReceipts`、`TestPEPRetryNoDuplicateSideEffects`、`TestMS02CancelFlow`、`TestMS02ReconcileInProgressWait`、`TestMS02StateMachineRunsAndStepTimeout`、`TestWorkflowTakeoverFreezesReconcile`（DEC-122）。

**推演**：
- 回执 `allowed + failed`（如 MCP 传输报错 `mcp_error`、`tool_error`、`sandbox_error`、`circuit_open`、`deadline_exceeded`）是终局失败：PEP 把 `outcome=failed` 写入幂等表并返回；星核 `ExecuteStep` 落 StepFailed，工作流直接 `fail(TaskFailed, step_failed)` 并触发补偿（若声明反向工具），**不进入 ReconcileStep**。若写请求已在 MCP server 侧生效但响应丢失/超时（或取消上下文把连接掐断），该判据会把「可能已执行」写成「失败」，随后补偿又可能执行反向操作 → 两次副作用或状态不一致；`outcome=unknown` 只在 PEP 在途冲突（`in_progress`）或回执无法判定时出现。**缺口**：写工具传输层错误应保守判 `unknown` 并经 reconcile 查幂等表；或 PEP 先写 `in_progress` 幂等占位再调用，失败后可查。
- 回执验签失败/绑定不符/等待超时/Activity 重试耗尽：走 `ReconcileStep`（测试覆盖）；`in_progress` 轮询到超时进 `unknown` 队列（测试覆盖）；`not_executed` 任务失败；`executed` 按原结果继续/失败。**成立**。
- 取消/急停/接管竞态：工作流在执行等待 `Selector` 同时监听 `estopCh/cancelCh`（立即返回取消/取消任务；在途取消命令由 `CancelExecution` 协作下发，`handleCancel` 取消在途 ctx 回 `cancel_inflight`）；审批挂起期间急停/取消有测试（`TestWorkflowEstopBlocksWriteCommand`、`TestWorkflowEstopSignalCancelsWaiting`、`TestMS02CancelFlow`）；接管在对账窗口冻结（DEC-122/`TestWorkflowTakeoverFreezesReconcile`）成立。**注意**：若写工具已被 MCP 执行但取消信号抢先到达工作流，工作流取消后将不再处理迟到回执——副作用已发生而任务为 `canceled`；`CancelExecution` 只取消触点侧在途 ctx，对已发出的 MCP 请求无法撤回（osops `restart_unit` 有工具层幂等，其他工具依赖实现）；无取消后对账。**部分成立（取消后不自动对账为潜在缺口）**。
- 对象锁/同对象并发：GA-03 无锁，两个任务可同时写同一目标系统对象；对同一 systemd unit 的重启可能并发，依赖工具自身幂等/审批与人工；D29 承诺的「同对象决策串行」未实现。
- 结论：**部分成立**。状态机与对账主路径可靠，但「写操作 MCP 错误 = failed 而非 unknown」「取消后迟到回执不追账」「无对象锁」三条是真实业务逻辑缺口（I7/GA-03）。

### S12（自选）北向适配器与第二刀治理张力（IM webhook / 上传 / 全局急停回退 / break-glass / readonly-check）

**预期行为链**：北向是唯一用户入口（除本机运维）；所有客户端形态共享同一身份/权限/审批/敏感度语义；能力降级但语义不降级；任何新端点/角色都在契约与治理基线内。

**SD 条款**：§2.6、§2.7、§3.3.1–3.3.3、§4.10、§6.2.6、§8.3 CTR-N-01..17、DEC-54..60、DEC-121..128。

**代码与测试**：`northbound/{server,session,protocol}.go`、`northbound/adapters/{im,a2a,console,onboarding}`、`core/hub/{service,console,console_actions,console_access}.go`；测试 `TestMS06*`、`TestMS07*`、`TestConsoleV2*`、`TestR04*`、`TestR14*`、`TestR15*`。

**推演结果**：
- **全局急停回退（DEC-127）**：`hub.Service.EngageEstop` 对 `scope=global` 用 `canEngageGlobalEstop`（任何有 subject 且非 auditor 的已认证主体），角色不匹配仍放行并额外写 `estop/global_fallback` 审计；local/dept/touchpoint/task 仍需 `estop_local` 角色；只有 `ReleaseEstop` 保持角色门。后果：普通 requester（外部 agent 令牌）也能触发全局急停，停掉全公司自动执行（可用性/拒绝服务面），且与 DEC-09/§2.7 B6 不一致；缓解是审计+解除受限。`TestConsoleV2AuditorReadOnlyAndGlobalEstopFallback` 固化该行为。**判定：依赖用户确认的治理决策（D-04）**。
- **break-glass**：裁剪视图与审计成立；60 秒只是返回字段，服务端不强制；`DecideApproval` 不检查是否曾揭示；重复揭示在 pending 期间可无限次（每次审计）；端点未进契约主表。**判定：部分成立**。
- **readonly-check**：仅 `*.get_ticket` 后缀且契约 `READ_ONLY`，有角色/权限/敏感度/可见性/审计检查、不改任务/记忆；但绕开 `PrepareStep/AuthorizeCommand`（直接签 `RequesterToken` 发 `SendCommandAndWaitReceipt`），因此不受急停/接管闸门约束；`resolveReadonlyTool` 还引用 `.ack_ticket` 后缀；硬编码在 `core`（GA-08/GA-09）。**判定：缺口**。
- **IM webhook**：`idp_token` 仅 `chat_id` 首次连接时必需；已有会话时直接复用内存 `chatState.client`（WS 会话身份=首个令牌主体），webhook 请求本身无签名/共享密钥校验，任何能访问北向 `/hub/v1/adapters/im/webhook` 且知道 `chat_id` 的调用方可提交 `intent` 或 `approval_decision` 并复用该用户会话（取决于北向暴露范围与网络策略）。SD 已写「复用会话可省略」但未把风险列入 §3.3.3。**判定：缺口（安全）**。
- **上传附件**：`validateAttachments` 只查 `uploads[ref]` 存在与 digest 一致，不校验 `rec.Owner == ident.Subject`（ref 为随机 `att-` 标识，靠不可猜性防护）；`uploads` 元数据与文件不落库、无 TTL/总量上限/清理；多实例下跨实例不可达；`UploadDir` 默认系统临时目录（权限依赖 umask）。**判定：缺口（重要）**。
- **A2A/CLI/Web 适配**：A2A 支持 `SendMessage/message/send`、`SendStreamingMessage/message/stream`、`GetTask/tasks/get`、`ListTasks/tasks/list`、状态双向映射、SSE、Bearer 鉴权；CLI/Web 适配器走同一原生协议；降级审计（`degradation`）与语义不降级测试覆盖（`TestMS06*`、`cut9` 降级审计 seq 154–161/190–193）。**成立**。
- 结论：**部分成立/含缺口**。核心北向语义（身份重建、审批绑定、敏感度裁剪、降级审计、权限禁用+服务端拒绝）成立；第二刀新增的 3 个「快速通道」（全局急停回退、readonly-check、break-glass 弱强制）与 IM/上传边界是缺口。

---

## 5. 第五部分：缺失能力清单（与既有残余去重合并）

> 去重口径：把 `var/ms12-evidence/acceptance-report.md` §5 的 R1–R16、`docs/design/ms13-mcp-binding-eval.md` 的结论项（M13）、SD §9.4/§10 已披露残余（SD-R）与本报告新发现（N）合并；同一事项只保留一条，标注来源。工作量为人日粗估（不含外部 IdP/CA/防火墙审批与用户决策等待）。

### 5.1 生产阻断（上线前必须关闭）

| 编号 | 缺失能力 | 来源/合并 | 最小增量建议 | 粗估 |
| --- | --- | --- | --- | --- |
| P0-1 | 生产部署演练未做：真实独立多进程多实例 + PG/Redis/对象存储 + Temporal 生产清单 + kill -9 恢复与回滚 | R1、R14 部分、SD-R（多实例仅同进程双 app） | 用 `deploy/temporal` 开 mTLS 起生产形态；两独立 agentd 进程 + PG/Redis；压测切换/杀进程/rollback/备份恢复并落证据 | 3–5 人日 |
| P0-2 | 真实模型 Eval 未全过（DEC-120 10/11，`case-cost-latency-budget` tokens 2102>2048）；Eval Set 仅 mock alerting 工具；真实舱段无审批拒绝样本 | R2、GB-14、SD-R | 扩展 Eval Set 至真实 `osops` 工具/权限/档位；补真实审批拒绝回流；与用户定阈值/价目后重跑至全过 | 2–4 人日 |
| P0-3 | 证书生命周期：全部证书 30 天到期且无自动轮换/到期告警；无签发 CLI；多实例吊销表/CRL 仅启动加载不传播；离线吊销难 | N、GA-16、R14 部分 | 证书到期巡检+告警；证书签发/轮换 CLI（复用 `shared/identity` PKI）；吊销检查改每次握手查共享存储或 Redis 广播；CRL 热载；离线按 serial 吊销流程 | 2–3 人日 |
| P0-4 | 保留期清理未启用：live 无 `retention.cleanup_interval_ms`；quota 旧窗口、funnel_seen、situation 过期对象/更正、archive、uploads、observability 日志无清理/轮转 | N、GA-11、SD-R（分区/归档） | live 配 `cleanup_interval_ms`；cleanup 增补 quota 旧键、situation stale 对象、corrections 归档、uploads TTL、日志轮转；审计冷归档导出 | 2–3 人日 |
| P0-5 | 身份与北向访问治理：无 OIDC discovery/token/refresh/revoke（R8）；无 per-agent 配额限流；`task_hint` 可自抬预算；令牌不可吊销 | R8、GA-14、N（S8） | 接公司 OIDC（现 JWKS 校验可复用）；按 sub/client 的限流与预算夹紧；用户令牌吊销表/jti 黑名单；控制台/agent 令牌管理页或脚本 | 3–5 人日 |
| P0-6 | 多实例北向状态缺失：会话/订阅/拉取/上传为进程内或本地临时目录，LB 后功能失效；上传无 owner 校验/TTL/配额 | N、GB-05/06/07、SD-R（会话未 Redis 化） | 将会话/订阅/拉取迁 Redis（实现现有 `Store` 接口）；上传元数据+内容入对象存储或共享卷并加 owner/TTL/配额 | 2–3 人日 |
| P0-7 | 唤醒累计上限耗尽无声停摆 + 运行时策略不持久化：live `wakeup_total_limit=30`/`wakeup_quota_per_min=2` 生命周期累计；无重置/告警；控制面 Upsert 重启回退 | R10 余部、GA-10、N（S7） | 按真实告警量重定上限并改为滚动窗口/带重置端点 + 80% 告警；runtime trigger/budget 写 KV/PG 并在启动加载（或明确配置只读并拒绝控制面更新） | 1–2 人日 |

### 5.2 重要（不挡当前单舱段，但挡第二舱段/规模化/安全审计）

| 编号 | 缺失能力 | 来源/合并 | 最小增量建议 | 粗估 |
| --- | --- | --- | --- | --- |
| I-01 | MTTR 未完全达标（DEC-120 端到端均值 9.952s 对 ≤9.797s，差 155ms；中位达标）与指标回填 SD/配置未落地 | R3、D-10 | 压缩事件轮询/计划前置延迟或确认目标口径；把 §4 回填表写入 SD/配置 | 1–2 人日 |
| I-02 | 通知真实投递未配置（webhook 占位 `127.0.0.1:18090`） | R4 | 用户提供 URL+签名密钥后配置并复测；通知重试队列可持久化（可选） | 0.5–1 人日 |
| I-03 | 急停（touchpoint 范围）期间北向 intent 仍受理并消耗一次模型规划 | R5 | `SubmitIntent`/`SensoryInput` 入口加急停/接管预检，不耗模型预算直接拒绝 | 0.5 人日 |
| I-04（**已收，R-18，DEC-133，2026-12-28**） | 触点失陷无隔离态：registry 仅 `connected=false`；新任务继续选中该触点 skill 失败白耗配额；在途等待审批不自动收敛；事件隔离/态势回滚缺失。**R-18 已收**：`quarantine` 状态（控制面按触点吊销/显式隔离 → registry 显式 `quarantined=true` 保留条目并断开；底层纯证书吊销保持轮换语义）；新任务受理/触发/编排/治理/审批/事件/命令/重连各关口拦截；在途任务与待决审批自动 canceled（`task_quarantined_canceled` 审计）；隔离期禁止审批通过（最前置拦截+`denied_quarantined` 审计）；入站/出站事件与命令双向隔离；显式 `unquarantine` 后重连并重放隔离期事件；回执异常检测（负延迟/缺工具名/非法 JSON/延迟离群）记审计+治理事件。**残余边界**：无 attestation（VM root 可自报/伪造，检测仅最小增量）；态势回滚未实现（隔离期事件不入库，恢复后重放）；隔离/吊销不跨实例传播、CRL 不热载；单实例由 `tests/r18_quarantine_test.go` + cabin1 演练验毕 | R6、S3 | `quarantine` 状态；新触发跳过隔离触点；自动取消/冻结在途任务与审批；隔离事件标记/态势回滚；隔离期间禁止审批通过（前三项已落：自动取消而非冻结；事件隔离已落、态势回滚留后续） | 1.5–3 人日（已实现） |
| I-05 | 跨系统任务编排未实现（D38/§4A.6）：单任务单 skill、单触点，步骤工具不能跨触点 | N、GA-02、D-05 | 二选一：A) 扩展计划为多 skill/多触点步骤（逐步治理+路由，3–6 人日）；B) 明确产品边界为「单触点聚合 MCP」并写入 SD/验收（0.5 人日） | 0.5–6 人日 |
| I-06 | 态势依赖建模空心化：无 edge 来源（无导入/发现）、Correct 不能建边、registry 快照无 edge、无影响传播/跨源关联 | N、R13、D-05 | 配置/CMDB 导入边 + 纠错可建边（受权）；态势按 from/to 展开；跨源关联/已知问题规则与上下文注入 | 2–4 人日 |
| I-07 | 模型网关故障不排队：429/5xx/超时重试耗尽即 `plan_failed` 任务失败，网关恢复不自动重跑 | N、GA-17 | 将 provider 不可用/限流纳入可恢复等待态（持久重试队列或 Temporal 定时重查）并与预算 pause 区分 | 1–2 人日 |
| I-08 | 写操作 unknown 边界：MCP 传输错/取消被记为 `failed`，可能已产生副作用却不进对账；取消后迟到回执不追账 | N、S11 | 写工具传输异常/取消后转 `outcome=unknown`→`ReconcileStep`；PEP 执行前写 in-progress 占位；取消后异步补对账 | 0.5–1 人日 |
| I-09 | 治理/敏感度口子：tool contract 自报 side_effect 无独立校验；`approvalSensitivity` 缺省 S1 fail-open；break-glass 60s 未强制；审批超时 canceled/步态残留；无自审批在本地铸造器下可被绕 | N、GA-01/08/12/13、S2/S3 | 高风险工具准入评审/交叉校验；未知敏感度按 S3；break-glass 服务端记时/限制/强制前置；超时统一 expired+步态收敛；本地铸造器与生产隔离 | 1.5–2.5 人日 |
| I-10 | `readonly-check` 绕过治理关口（不经 PrepareStep/AuthorizeCommand/急停/接管）且 core 硬编码 `get_ticket/ack_ticket/ticket_id` | N、GA-08/09、D-07 | 改走 `AuthorizeCommand`/`PrepareStep` 并检查急停/接管；只读核对工具由触点清单声明属性/配置白名单，去业务后缀硬编码 | 0.5–1 人日 |
| I-11 | 第二舱段工程化缺口：新事件形态需写 Go 感知器；系统凭证未自动注入 MCP `CallTool`（vault/kms 仅接口）；证书签发无 CLI；真实域策略过不了固定 Eval Set 门禁 | N、D-06、GB-14、R08、MS-13 | 通用 HTTP webhook/push 感知器 kind；`CredentialProvider` 注入 MCP 请求头/环境；证书签发 CLI；分域 Eval Set 与部署配置化 | 3–5 人日 |
| I-12 | MCP 工具层不合规 2026-07-28：未发 `_meta` 与 `Mcp-Method`/`MCP-Protocol-Version`/`Mcp-Name` 头，`osops` server 不校验；接入第三方 MCP server 前必须先补 | M13 结论、DEC-129 | 补客户端头/`_meta` 与版本校验，或经内部聚合网关；加 conformance 用例 | 1–2 人日 |
| I-13 | MS-10 遗留：Temporal 生产清单未启用 mTLS；TaskWorkflow 自身 v1→v2 未演练（`GetVersion` 占位）；DescribeNamespace 未校验状态；relay Nonce 仅进程内；CreateTask→ExecuteWorkflow 窄竞态；跨实例注册表时钟偏差双向 | R14 | 逐项小修：开 mTLS、补 TaskWorkflow 回放测试、namespace 状态校验、Nonce 共享存储或缩窗、补偿事务、逻辑代次字段 | 2–4 人日 |
| I-14 | 真实舱段未演练：审批拒绝、不可逆双人审批（osops 无可逆写）；`approval_rejected` 候选未产出 | R11、R12 | 在真实舱段做一次拒绝演练并采集候选；新增一个不可逆演练靶工具（可先测试环境）补双人演练 | 1–2 人日 |
| I-15 | `os-journal` 的 `os.service.abnormal_restart` 可通过 L1 却无触发器消费（`trigger_no_match`）；skill 声称覆盖两类事件 | N、S1 | 补对应触发器或收紧 L1 规则；同步 skill/验收口径 | 0.5 人日 |
| I-16 | 控制面/北向 HTTP 服务器无读写/头超时、无限流；上传单文件 4MiB 但无总量/并发保护 | GB-05、N | 设置 `ReadHeaderTimeout/ReadTimeout/WriteTimeout/IdleTimeout`；入口令牌桶限流与上传配额 | 0.5–1 人日 |
| I-17 | 文档契约收口：DEC-121..128 未进 §3.3/§4.10/§8.3/§8.3.2/§8.9；§0.3 过期语句；§7.1 唯一易失断言；§3.2.11/§8.5 感知器字段与成本模型；手册（R9/R16）口径 | D-01..D-07、R9、R16 | 一次性修订 SD 并重生成 HTML 与 onboarding 手册/JSON（按 DEC 回流主表） | 1 人日 |
| I-18 | IM webhook 无来源鉴权且复用会话可省略 `idp_token`；uploads 不绑定上传者 | GB-06/09、S12 | webhook 平台签名校验（或每请求强制令牌）；附件 owner 校验 | 1 人日 |
| I-19 | 审批代批/委托无模型：AI 或他人持请求人/审批人令牌时代批与真人不可区分，与「审批不可由模型/agent 代签」有口径缝 | S2、cut12 证据 | 需要代批时用独立主体+`act` 链+授权备注，或写政策禁止共享令牌；可选双签 | 1–2 人日 |
| I-20 | 运行时策略更新不持久化（与 P0-7 不同面：操作员控制台/API 更新认知）与 `approval.sla_ms` 等 live 配置未回填 | GA-10、P0-7、D-10 | 与 P0-7 合并处理并输出 live 配置变更记录 | 0.5 人日 |

### 5.3 增强（可排期优化）

| 编号 | 缺失/优化项 | 来源 | 最小增量 | 粗估 |
| --- | --- | --- | --- | --- |
| E-01 | Manifest `GeneratedAtMs` 进入 `manifest_version` 摘要，触点点重启即版本变化（R7） | R7 | 摘要剔除生成时间或固定口径 | 0.5 人日 |
| E-02 | 接入手册缺口（角色清单、WS topics/filters 合法值、`heartbeat_interval_ms:0` 等 limits 语义、§2.2 令牌参数默认值、notifications 鉴权表述） | R9 | SD 透传补齐并重生成（随 I-17） | 0.5 人日 |
| E-03 | 态势真实样本覆盖不足：源系统归属为空、S2/S3 裁剪无真实样本、情景记忆查询/程序引用/纠错可追溯无真实快照、依赖发现无演练 | R13 | 补一次真实查询/纠错/裁剪演练并留证据 | 1–2 人日 |
| E-04 | 观测窗口与可读性：计数器重启清零、`approval_wait_ms` 仅覆盖代批窗口、无指标持久化/跨实例合并 | R15 | 指标窗口口径文档化；关键计数入审计或持久汇总 | 1 人日 |
| E-05 | 审计长期化：冷标记仅 `cold_before_seq`，无 WORM/SIEM/外部锚定；`/hub/v1/audit` 每次全链 Verify O(n) | SD-R、GB-13 | 审计异步归档/导出、Verify 缓存/分段校验、SIEM 转发 | 2–3 人日 |
| E-06 | 对象存储与 Manifest 生命周期：Context Manifest 归档无 1 年保留/GC、skill 包对象归档无生命周期 | SD-R | 归档清理任务与保留期；对象存储 lifecycle | 1 人日 |
| E-07 | 可观测日志无轮转、无告警规则（审计失败/证书到期/配额接近上限/链路断开/Temporal/模型错误率） | N | logrotate/大小切分 + 告警规则接入公司监控 | 1 人日 |
| E-08 | 无吞吐/风暴/并发压测基线；PG 写并发未压测；多实例性能未量 | SD-R、N | 压测脚本（高吞吐事件、风暴、并发意图、PG 写锁争用）与数字回填 | 1–2 人日 |
| E-09 | 单事件只执行首个匹配触发器；无 L2 关联/已知问题匹配；风暴窗口/熔断状态易失 | SD-R、N | 明确产品口径；L2 关联作为独立里程碑；关键限流状态可选持久化 | 2–4 人日 |
| E-10 | 记忆/态势已知残余（base64/同形字/隐语不拦、`dept_hash/ref_hash` 无盐可字典反推、S2/S3 纠错 reason 原文脱敏等） | SD-R | 按现有残余清单接受或加盐/加审核流程 | 1–3 人日 |
| E-11 | 配置热加载/变更管理：`core.json` 修改触发器/白名单/审批人需重启且会断连触点；无配置版本回滚 | N | 配置 SIGHUP 重载或两阶段原子切换；配置版本化与回滚 | 2–3 人日 |

**与既有残余映射（核对无遗漏）**：R1→P0-1；R2→P0-2；R3→I-01；R4→I-02；R5→I-03；R6→I-04；R7→E-01；R8→P0-5；R9→E-02/I-17；R10→P0-7（拆分已落地部分并入）；R11→I-14；R12→I-14；R13→E-03/I-06；R14→P0-1/P0-3/I-13；R15→E-04；R16→E-02/I-17。MS-13：DEC-03 0/6 维持（非缺失，决定项）、I-12、R-12 多上游（增强，未列因不排期；触及条件时按 DEC-129 §5 实施）、周期性 MCP 差距评估（流程）。SD §9.4/§10 残余：已并入 P0-1/P0-2/P0-4/P0-6/I-11/I-13/E-05/E-06/E-08/E-09/E-10。

---

## 6. 第六部分：诚实结论

**逻辑上站得住的部分（有代码、测试或真实证据）**：
- 单系统端到端主闭环：事件→漏斗→触发→任务→模型计划→审批→命令→回执→对账→记忆，真实舱段跑通并多轮复测；幂等、回执验签、对账、审批凭证绑定、args_digest 绑定、双人/自审批规则在代码与测试层成立。
- 双向 gRPC 双向流语义：事件/命令/心跳/信用增量背压/断线续传/去重/重放/取消/急停/接管/强杀重启对账；审计哈希链、mTLS+工作负载身份+pin、证书吊销断开、审批通知异步旁路、发布门禁 fail-closed、wazero 沙箱、保留期清理代码、技能三级披露与历史版本。
- 概念层与实现层关系清晰（v7 T-01..T-08 与 SD §0.3 一致），MS-13 结论（维持 gRPC、不切换、否决星核直连 MCP 上游）论证充分；文档在残余披露上总体诚实（MS-08/09/10 残余都写在 SD §9.4）。
- 「大脑就是大脑」「skill 在触点侧强绑定不留存」「双向通信与事件触发是核心」在代码层基本落实。

**逻辑上接不住的部分（必须补或必须降预期）**：
- **触点信任根**：星核与 PEP 完全信任触点自报的工具契约（side_effect/敏感度/权限）与事件/回执的真实性；VM root 可把写工具标成 READ_ONLY 自动执行、伪造成功回执；无隔离态/事件隔离/在途自动收敛；吊销不跨实例传播。失陷后的「不连带中枢」只能限制不能消除；此前把 D21 读成强隔离会高估安全性。
- **跨系统**：D38 跨系统临时编排未实现（单任务只能单 skill 单触点，除非单触点聚合 MCP）；态势依赖边没有来源、不能新建、没有影响传播/跨源关联；L2 关联/已知问题匹配未做。第二舱段/跨系统联动是当前最大的能力缺口。
- **外部 agent 规模化**：无 OIDC 生命周期/令牌吊销/per-agent 配额；`task_hint` 可自抬预算；同部门任务互相可见；多实例会话/上传不共享。
- **长期运行/生产**：证书 30 天到期无自动轮换/告警；live 保留期清理未启用（且 quota/funnel_seen/situation/uploads/log 无清理）；运行时策略/预算更新不持久化且重启回退；唤醒累计上限 30 无声停摆；模型网关故障即任务失败；live 单机 bbolt+Temporal SQLite 为单点，无备份/HA；生产部署演练未做（R1）、真实模型 Eval 未全过（R2）。
- **治理口子**：DEC-127 任何已认证非 auditor 可全局急停（需用户确认）；readonly-check 绕过治理关口且 hardcode 业务工具名；break-glass 60s 未服务端强制；approvalSensitivity 缺省 S1 fail-open；代批在审计上与真人不可区分；写操作 MCP 传输错误误判 failed 不进对账；无对象锁。

**依赖假设（不是已证事实，须明确记录）**：
- 审批人身份合规依赖「IdP 令牌不被共享、不在 AI 手中流转」；cut12 的真实代批即为反例，目前只能靠 comment 说明，不具密码学委托链。
- 「本地 CA/本地 IdP 仅开发测试」：live 证书与令牌均由本地 CA/local signer 签发；生产 IdP/CA 参数与对接未验证（PEND-02/PEND-01 之外的公司平台事实）。
- 星核生产边界依赖「anspire 唯一出口、allowed_hosts 生效、429/DLP/计费按安全默认」；网关 429 实际语义、DLP、价目、私有实例未验证。
- 多实例正确性依赖「PG 全局 advisory 锁可接受写并发、Redis 调度/租约无时钟偏差过大、relay 共享密钥不泄露」；同进程双 app 已证，独立多进程未证。
- 目标生产部署形态（Temporal 集群、PG/Redis HA、对象存储、公司 SIEM/KMS）未在任何环境跑过完整组合。

**建议的下一刀优先级**：P0-3 证书与吊销共享化 → P0-4 启用保留期清理与增长护栏 → P0-7 唤醒上限与策略持久化 → P0-6 北向多实例状态 → P0-5 身份/限流/预算夹紧 → P0-1 生产演练 → 随后 I-05/I-06 跨系统能力与 I-08..I-10 治理口子。R1/R2 的完成标准沿用 MS-12 验收报告，不因本报告降低口径。

---

## 附录 A：本次只读核验记录（2026-12-28 上午 +08）

| 查询 | 结果 |
| --- | --- |
| `GET http://127.0.0.1:7544/healthz` | `{"status":"ok"}` |
| `GET https://127.0.0.1:7545/hub/v1/healthz`（`curl -k`） | HTTP 200 `{"protocol":"hub.v1","server_time_ms":1798426428301,"status":"ok"}` |
| `GET https://127.0.0.1:7545/` | HTTP 200，发现索引返回 `agent_card/onboarding_md/onboarding_json/console/healthz/a2a` 六链接 |
| `GET https://127.0.0.1:7545/console/` | HTTP 200 `text/html; charset=utf-8` |
| `GET https://127.0.0.1:7545/hub/v1/tasks?limit=1`（无令牌） | HTTP 401 `ERR_CN_AUTH_INVALID`，带 `correlation_id` 与 `retryable:false` |
| `var/cabin1/run/core.pid` | `28528`，进程 `agentd` 存活（启动时间 2026-12-28 09:22:24） |
| 上次结案证据（未重查） | `var/ms12-evidence/cut14-core-final-check.txt`：audit_count=705 valid=true、tasks_total=33（canceled 11 / failed 4 / succeeded 18）、cold_start=false、estop=null |
| 未执行的查询 | `/api/status`、`/api/audit`、`/hub/v1/audit` 等需管理令牌或 IdP 令牌的接口未调用（不读取 `var/cabin1/admin.token`，密钥零接触）；未重启任何进程；未触碰 VM；未执行 git；未修改任何既有文件 |

代码/证据引用说明：本报告中的 `file:line` 均来自本次对 `D:\Projects\agent_OS` 的只读检索；测试名来自全仓 `*_test.go` 清单（共 80 个测试文件、274 个 `Test*` 函数，不含 `var/` 与 `bin/`）；真实证据引用 `var/ms12-evidence/`、`var/ms13-evidence/` 与 `docs/design/ms11-decision-gate.md`。HTML 由 `var/design-gen` 同一套解析/样式以单页模式生成（未修改 `build.mjs`，未重写既有 HTML）。
