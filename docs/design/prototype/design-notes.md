# 天枢 · Dubhe 运行控制台 · 静态 UI/UX 原型设计说明

> 原型版本：`proto-ui-0.2`（三层结构重排）· 快照时间：2026-12-26 17:22:10（Asia/Shanghai）
> 设计依据：`docs/design/system-design.md` v1.0（实现级设计，引用简称 SD）、`docs/design/roadmap.md`、`docs/architecture-v3.md`，以及已落地的 `core/*` 代码（只读参考）。
> 交付位置：`docs/design/prototype/`（仅本目录；未修改项目任何已有文件，未运行项目 go 门禁）。

## 1. 交付物与打开方式

| 交付物 | 路径 | 说明 |
| --- | --- | --- |
| 离线原型入口 | `docs/design/prototype/index.html` | 双击即开（`file://` 可用）；默认进入 `#/map/b`（L1 总图大屏 · 场景 B）；零外网请求，无后端、无真实 API 调用 |
| 界面资源 | `styles.css`、`data.js`、`app.js` | 本地 CSS、假数据（21 个顶层 key）、渲染与交互；HTML/CSS/JS/数据文件全部零注释 |
| 每屏截图 | `docs/design/prototype/screenshots/`（25 张 PNG） | 按三层新结构重拍；每屏一张，1440 宽、1x；长内容整页截图，弹窗为视口截图 |
| 本设计说明 | `docs/design/prototype/design-notes.md` | 新结构与路由、每屏一句话用途、字段映射、假数据差异、自检记录、待拍板问题 |

入口路由：`index.html#/<view>/<scenario>[/<param>][?focus=<audit_id>]`。场景为 `a`（不可逆写审批）、`b`（unknown 接管）、`c`（失败复盘）。

| 层 | view | 路由 | param | 默认场景 |
| --- | --- | --- | --- | --- |
| 跨层常驻入口 | `todo` | `#/todo/<sc>` | — | `a` |
| 跨层常驻入口 | `timeline` | `#/timeline/<sc>` | — | `a` |
| L1 总图 | `map` | `#/map/<sc>` | — | `b` |
| L2 触点 | `touchpoint` | `#/touchpoint/<sc>/<touchpoint_id>` | 默认 `tp-alerting-prod-01`；另有 `tp-cmdb-prod-01` | `b` |
| L2 模块 | `module` | `#/module/<sc>/<module_id>` | 默认 `events-funnel`；共 8 个模块 id | `b`（`situation-memory`→`a`，`audit-evidence`→`c`） |
| L3 管理 | `manage` | `#/manage/<sc>/<page_id>` | 默认 `policy`；另有 `model` / `budget` / `roles` / `assets` / `ops-config` | `b` |
| 常驻控件 | `estop` | `#/estop/<sc>` | — | `c`（在总图之上打开急停面板） |

- 顶栏三个场景按钮在所有视图生效；切换场景保留当前 view 与 param（如 `#/manage/b/policy` → `#/manage/a/policy`），侧栏激活项保持。
- `module/audit-evidence` 支持 `?focus=<audit_id>`：从时间线锚点、模块活动、关联证据跳入时带入并选中该记录；`scenarioForAudit` 自动选择包含该锚点的场景。默认焦点随场景：A→`aud-000019`、B→`aud-000028`、C→`aud-000012`。
- 旧链接别名只做渲染映射、不重写地址栏：`running`→`map`、`situation`→`module/situation-memory`、`audit`→`module/audit-evidence`、`governance`→`manage/policy`；对应层级的侧栏项仍高亮。
- 截图专用查询参数（非产品功能）：`?full=1` 长页按内容展开以便整页截图；`?still=1` 冻结总图模拟实时回放；`?frame=N` 指定回放帧（01 号截图即 `?full=1&still=1&frame=0`）。

## 2. 原型定位与信息架构

### 2.1 定位

这是给值班、审批和审计人员用的**运行时控制台**，不是门户或营销页：信息密度优先、颜色克制，任务 ID、审计号、摘要和状态都使用等宽字体；每个动作都说明它对应哪个系统关口。原型只做“呈现、选择、确认与提示”，不实现任何业务或治理逻辑。

### 2.2 三层结构（本版重排依据）

按“先看全局 → 再看局部 → 最后看约束”的认知顺序重排：总图大屏作为首页，回答运行时最先要问的三个问题（现在有什么在流动、从哪到哪、哪个节点什么状态）；要人处理的事和单个任务的完整证据链不挂在某一层，而是作为跨层常驻入口；急停是常驻安全控件，不占层。

| 层 | 侧栏分组 | 内容 | 回答的问题 | 数量 |
| --- | --- | --- | --- | --- |
| 跨层常驻入口 | 跨层入口（常驻） | 待我处理 · 决策简报（带计数）、任务时间线（7 段） | 现在要我决定什么？某个任务从事件到对账的完整链路是什么？ | 2 |
| L1 总图 | 第一层 · 总图 | 总图大屏 · 事件流（默认首页） | 运行时现在把什么从哪送到哪、哪些节点活跃、有什么要处理？ | 1 |
| L2 组件与模块 | 第二层 · 组件与模块 | 2 个触点（各一页）+ 8 个星核模块（各一页） | 这个触点的身份/连接/租约/能力和最近活动是什么？这个模块的职责、指标、配置和证据是什么？ | 10 |
| L3 管理与配置 | 第三层 · 管理与配置 | 策略与触发、模型档位、预算、角色与敏感度、资产与发布门禁、部署与运维配置 | 约束是什么、谁能改、改动如何过门禁、部署环境怎么配？ | 6 |
| 常驻控件 | 顶栏最右 | 急停（全局 / 域 / 触点 / 任务） | 出现异常时，在任意画面立即阻断 | 1 |

- 侧栏共 19 个 `.nav-link`（2 + 1 + 2 + 8 + 6），每项对应一个 `navKey`（`todo` / `timeline` / `map` / `tp:<id>` / `mod:<id>` / `mng:<id>`）。
- 顶栏另有“待我处理”胶囊常驻，计数与侧栏同一口径 `todoCount()`：A 未决定 + B 未交还 + C 未复核（初始 3；A 批准/拒绝、B 交还、C 记录结论后依次减一）。
- **为什么以任务为基本单位**：决策简报、任务时间线、审计页的任务/步骤列都以 `task_id` 为聚合键；触点、模块、总图上的计数只是任务所处的运行时环境。时间线不是日志流，而是同一任务从事件到对账的七段证据链。
- **为什么把总图大屏放首页**：值班先看“流”，再看“点”。L1 用一张运行时事件流图把 2 个系统边界、2 个触点、5 个链路节点、1 个回执与对账节点、3 个星核支撑节点画在同一画面，并叠加 6 帧模拟实时回放；待办通过顶部“待我处理”计数、节点计数与最近事件表下钻，不把操作塞进大屏。
- **为什么急停不占层**：急停跨所有层常驻，固定在顶栏最右侧；若做成独立导航项，遇紧急情况必须先切页，与 SD §6.2.5、§10.5“触发即全局可用”相悖。

### 2.3 角色取舍

系统设计中的真实角色为 `oncall`、`security_oncall`、`platform_ops`、`domain_owner`、`approver`（角色来自 IdP 令牌重建，见 SD §2.7 B1、§3.3.1、§8.5 `security.control.roles` / `approvers`），**没有独立的 `auditor` 角色**。取最接近的三个角色承载三个场景：

| 场景 | 操作身份 | 角色（真实值） | 取舍理由 |
| --- | --- | --- | --- |
| A 不可逆写审批 | 周敏 `zhou.min` | `approver` | `approver` 同时命中 `approvers.roles` 且非请求人 `lin.xiao`；场景中 `chen.wei` 是第 1 位批准人（1/2），周敏是待决定的第 2/2 位，满足“2 名互异非请求人”规则（DEC-10）。`approver` 无急停/接管/ops 权限，用来验证“急停控件可见但角色门拒绝”和 L3 受控入口禁用 |
| B unknown 接管 | 沈启 `shen.qi` | `oncall` | `oncall` 默认同时具备 `takeover`、`ops`、`replay`、`estop_local`、`estop_global`，最接近值班台“接管 + 后续 unknown 处置 + 运维入口”的职责；其部门 `dept-it` 与任务一致 |
| C 失败复盘 | 秦岳 `qin.yue` | `security_oncall` | 没有审计岗角色；`security_oncall` 是特权角色之一，可读取全量审计与 S3 证据，且具备 `estop_global` / `estop_local`，最接近“审计人员”。注意：`security_oncall` **不在** `ops`、`takeover`、`approver` 默认名单中，因此场景 C 只能复核/新建任务，不能审批、不能用 L3 受控入口；其部门 `dept-security` 不满足 `dept-it` 的态势部门隔离，切到态势模块会看到明确的隔离提示 |

页面上的权限门统一按 `P.rolePolicy` 判定：`ops` 仅 `platform_ops` / `oncall`（L3 受控入口与运维动作、触点 drain / revoke / reregister）；`estop_global` 为 `oncall` / `security_oncall` / `platform_ops`；`estop_local` 为 `domain_owner` / `oncall` / `security_oncall`；`approver` 只保留审批权。`platform_ops`、`domain_owner` 作为真实角色出现在角色矩阵与急停权限说明里，未虚构角色名。

### 2.4 三个场景与自洽数据

三条任务互不混用，但共享同一个运行时快照（2026-12-26 17:22:10）下的连接、漏斗、审计链和态势：

| 场景 | 任务 | 状态（快照时刻） | 关键事实 | 下一步 |
| --- | --- | --- | --- | --- |
| A | `task-7f3a91c2e4b0` | `waiting_approval`；`step-03` `waiting_approval` | 关闭工单 `INC-20261226-0417`（告警 `ALT-20261226-0081`）；工具 `alerting.close_ticket`，`IRREVERSIBLE_WRITE`，`rollback=none`；审批 `apr-4c81d9a2e6f0` 要求 2 人，`chen.wei` 于 17:18:52 批准（1/2），17:27:38 过期，剩余 05:28；`manifest=mf-6d2a8c41e9b0` | 周敏（第 2/2 位、`approver`）批准或附理由拒绝 |
| B | `task-c4d92e7a1f35` | `running`；`step-03` `reconciling`，`outcome=unknown` | 签收工单 `INC-20261226-0402`（告警 `ALT-20261226-0079`）；`alerting.ack_ticket`，`REVERSIBLE_WRITE`，补偿工具 `alerting.reopen_ticket`；审批 `apr-5b7e0c2a91d4` 1/1 已批准；`execute` 命令 `cmd-2f6c8a1b4d70` 已 ack 但 60s 无回执；对账命令 `cmd-9d3f0a7251c8` 下发，回执 `rcpt-6a1d9f30b8c2` 验签通过、`reconcile_status=in_progress`、`outcome=unknown`，30s 等待已过 7s、剩余 23s；沈启 17:22:06 接管：`taken_over=true`、`takeover_paused=false`（在途对账轮询尚未到暂停点）；`unknown` 队列待处置 0 | 交还控制权恢复/继续对账；若超时进入 `unknown` 队列，再按 executed / not_executed 处置 |
| C | `task-2b8e4d61a9c7` | `failed`；`step-03` `failed` | 签收工单 `INC-20261226-0384`（告警 `ALT-20261226-0064`）；审批 `apr-8f2c6e10b4d9` 1/1 已批准；命令 `cmd-4a9e1c72d0f8` 下发并 ack；回执 `rcpt-3e7b0d61c9a4` 验签通过、`decision=allowed`、`outcome=failed`、`reason=tool_error: ticket_not_open`、`side_effect=false`；`reconciled=false`、未进入 `unknown`；执行历时 **29.5s** | `security_oncall` 记录复核结论；如确需继续，新建任务并使用新幂等键 |

**场景 C 执行历时的取数**：`clockCard` 不再写死文案，而是读取假数据 `P.scenarios.c.task.created_at_ms`（17:04:12.010）与 `finished_at_ms`（17:04:41.460），差值 29,450ms，按 0.1s 四舍五入显示为 **29.5s**（旧原型硬编码的 30.0s 已删除；`data.js` 中相关条目同步为 29.5s）。注意与场景 B 的 30s 对账等待上限不是同一个量。

运行时上下文：另有 3 条非场景任务维持运行时真实感——`task-5a6b7c8d9e0f`（`waiting_budget`，`max_tool_calls 8/8`）、`task-6c7d8e9f0a1b`（`running`，`step-02` 已下发）、`task-1f9e8d7c6b5a`（`failed`，16:59:04 由 `platform_ops` 的 `gao.lei` 按 `resolved_executed` 人工处置，`reconciled=true`）。任务 KPI 为在途 4、待审批 1、对账中 1、预算暂停 1、事件积压 0（事件 seq 1,842，四个消费者游标同步 1,842）；两个触点 `tp-alerting-prod-01` 与 `tp-cmdb-prod-01` 均 `active`；总图回放 6 帧、每帧 2600ms；审计链 28 条、链校验 28/28、链尾 `sha256:acab191e5b667e089c0b6cff1244eb021a3f0ba206dde878e80d5d4c300df7b1`。

**场景 B 的关键取舍**：真实状态机里，步骤一旦被 `MarkUnknown` 置为 `unknown`，任务即为 `failed/manual_reconciliation_required`（终态），`POST /hub/v1/takeover` 对终态任务返回 409 `ERR_CN_CONFLICT`；此时的人工入口是 `unknown/resolve`（需 `ops`）。所以原型把“接管卡在 unknown 的任务”落在仍在 `reconciling / outcome=unknown` 的在途边界，并**如实展示**接管后 `takeover_paused=false` 的竞态：接管阻断后续 `PrepareStep` 与主动触发，但当前在途 `ReconcileStep` 不读取 takeover 信号；若 23 秒内未返回，工作流仍会 `MarkUnknown` 并把任务置为 `failed/manual_reconciliation_required`，然后才进入 `unknown` 队列。这不是文案折中，而是按已落地代码（`workflow.go` 对账循环仅监听 estop/cancel）做的取舍；是否修正在第 8 节列为待拍板问题。

## 3. 逐屏说明（25 张截图，每屏一句话用途）

25 张截图全部由无头 Edge 实拍（1440 宽、1x），按三层新结构重出；长内容为整页截图（`?full=1`），24/25 号弹窗为视口截图。截图路径均在 `docs/design/prototype/screenshots/` 下。

| 序号 | 截图 / 尺寸 | 路由 | 一句话用途 | 画面要点 |
| --- | --- | --- | --- | --- |
| 01 | `01-总图大屏.png` 1440×1024 | `#/map/b`（`?still=1&frame=0`） | 用一张运行时事件流图回答“现在把什么从哪送到哪、哪个节点在跑、哪里要处理”。 | L1 首页：13 个节点、9 条路径、6 帧回放（定帧）、HUD、图例、8 行“最近事件 · 从哪到哪”表；帧 1/6 高亮事件入站路径，`对账 unknown 1 对账中 · 剩 23s`；整页高度已压到 1024 内 |
| 02 | `02-决策简报-不可逆写审批.png` 1440×1024 | `#/todo/a` | 场景 A：审批人判断是否批准一次不可逆写关闭工单。 | 左侧三场景队列与“六问”图例；右侧六问；审批进度 1/2、`apr-4c81d9a2e6f0`、剩余 05:28 |
| 03 | `03-决策简报-unknown接管.png` 1440×1145 | `#/todo/b` | 场景 B：值班在接管状态下决定交还控制权或继续等待对账。 | `takeover_paused=false` 竞态提示；操作单 3 条；`unknown 处置` 按钮禁用并说明未入队；右侧交还控制权；剩余 23s |
| 04 | `04-决策简报-失败复盘.png` 1440×1049 | `#/todo/c` | 场景 C：安全值班解释失败原因并记录复核结论，不自动重试。 | 右上“任务终态 **29.5s** · 执行历时 · 17:04:41 failed”；根因“执行期状态漂移”；失败回执 `verified · tool_error`、无副作用；右侧复核结论、备注与新建任务/升级入口 |
| 05 | `05-任务时间线-不可逆写审批.png` 1440×1716 | `#/timeline/a` | 场景 A：查看审批挂起前的完整七段链路与双人门槛证据。 | 事件/漏斗/任务/审批已完成，命令/回执/对账未开始；审批阶段展示双人门槛、ReloadSkill 与凭证；右侧判定、5 个锚点、链路摘要 |
| 06 | `06-任务时间线-unknown接管.png` 1440×1730 | `#/timeline/b` | 场景 B：看清 execute 无回执 → reconcile `in_progress` → 接管的全链路。 | 命令阶段同时列 `execute acked` 与 `reconcile dispatched`；回执 `allowed / unknown`、`in_progress`；对账阶段 00:07/00:30、剩余 23s；9 个锚点含 `taken_over` |
| 07 | `07-任务时间线-失败复盘.png` 1440×1729 | `#/timeline/c` | 场景 C：沿链路展示失败证据与旁证，确认对账未触发。 | 事件/漏斗/任务/审批/命令均正常；回执阶段标红 `tool_error: ticket_not_open`；对账不触发；9 个锚点含 `task_terminal` 与情景记忆 |
| 08 | `08-触点-告警与工单.png` 1440×1544 | `#/touchpoint/b/tp-alerting-prod-01` | 查看告警与工单触点的身份/连接/租约/证书、能力 Manifest 与最近活动，并可对触点急停/下线/吊销/重注册。 | 6 个事实卡（active、lag 180ms、队列 3/256、credit 16/16、连接 2h、6 tools）；身份连接租约卡；6 个工具（含 1 个 `IRREVERSIBLE_WRITE`）；`alert-triage@1.0.0` 摘要；9 条最近活动；右侧可执行动作、运行参数与事件源、6 个关联任务 |
| 09 | `09-触点-配置管理CMDB.png` 1440×1213 | `#/touchpoint/b/tp-cmdb-prod-01` | 查看只读 CMDB 触点的只读能力、边界与幂等命中历史。 | 6 facts（active、lag 90ms、队列 0/128、credit 16/16、连接 2h 24m、2 tools）；2 个 `READ_ONLY` 工具；`cmdb-lookup@1.1.0`（digest `sha256:4dd3cbd7…7c6b`）；6 条活动；3 个关联任务 |
| 10 | `10-模块-事件与漏斗.png` 1440×1024 | `#/module/b/events-funnel` | 查看事件日志、消费游标、L1 规则漏斗与阻断/丢弃。 | 6 指标（seq 1,842、积压 0、L1 入口 1,284、通过 326、触发 41、阻断/丢弃 2/958）；职责与边界、代码位置、配置摘要、最近活动、关联任务与证据 |
| 11 | `11-模块-任务与编排.png` 1440×1024 | `#/module/b/orchestration` | 查看任务状态机、在途与预算暂停、编排步骤与模型档位。 | 6 指标 + 通用模块布局（职责与边界 / 配置摘要 / 最近活动 / 关联任务与证据） |
| 12 | `12-模块-审批.png` 1440×1024 | `#/module/b/approval` | 查看审批门槛、凭证 TTL、ReloadSkill 校验与待审批队列。 | 6 指标（待审批 1、已批准 2、拒绝/过期/取消 0、不可逆门槛 2 人、可逆 1 人、TTL 600s/300s）+ 通用布局 |
| 13 | `13-模块-命令与回执.png` 1440×1024 | `#/module/b/command-receipt` | 查看命令下发、PEP 复核、回执验签与超时转对账。 | 6 指标 + 通用模块布局；关联任务、回执与审计锚点 |
| 14 | `14-模块-对账与unknown.png` 1440×1024 | `#/module/b/reconcile-unknown` | 查看对账等待、接管状态、unknown 队列与人工处置边界。 | 6 指标 + 通用模块布局；链接到对账 / unknown 处置来源页 |
| 15 | `15-模块-态势与记忆.png` 1440×1576 | `#/module/a/situation-memory` | 按部门与敏感度裁剪地查看态势六对象与三类记忆。 | `dept-it` / 上限 S1（场景 A）；6 facts 后直接进入态势正文（已去掉与 facts 重复的旧 KPI 条）；`1 条 S2 异常已裁剪`；系统/实体/异常/依赖图/六对象口径/四条记忆/能力矩阵；切到场景 C（`dept-security`）只显示部门隔离提示并隐藏 facts |
| 16 | `16-模块-审计与证据.png` 1440×1576 | `#/module/c/audit-evidence` | 校验哈希链并查看证据详情、回执验签与 unknown 处置历史。 | 6 facts；链 valid 28/28、链尾 `sha256:acab191e…df7b1`；选中 `aud-000012` 的证据详情（principal、args/result digest、detail、prev/record hash）；回执表 5 条；unknown 待处置 0、已处置历史 1；审计锚点与代码/契约 |
| 17 | `17-模块-存储与运行时.png` 1440×1024 | `#/module/b/storage-runtime` | 查看核心存储、消费租约、注册表与运行时健康。 | 6 指标（实例、存储、注册表、消费租约、Temporal、对象存储）+ 通用模块布局 |
| 18 | `18-管理-策略与触发.png` 1440×1024 | `#/manage/b/policy` | 查看 TriggerConfig、三条触发器版本与策略生命周期，并经受控入口进入 Gate。 | 策略卡（`trg-alert-p1/v5`、L1 条件、目标 skill、五维预算、规则 chip）；触发策略 3 条（v5/v3/v2 全 allowed）；新增“策略字段与生命周期”卡（6 字段 + 4 步）；右侧受控入口（`打开 Gate 弹窗`，需 ops）与 Gate 报告 |
| 19 | `19-管理-模型档位.png` 1440×1024 | `#/manage/b/model` | 查看 tier→model→profile 映射、主机白名单/DLP 与档位变更检查。 | tier `default` → `deepseek-v4.1-flash` → `anspire:deepseek-v4.1-flash`；provider `anspire`、`open-gateway.anspire.cn`、S1、`dlp_guard=true`；新增“网关边界与档位映射”卡（3 字段 + 5 个 check-chip）；右侧 Gate 报告 |
| 20 | `20-管理-预算.png` 1440×1024 | `#/manage/b/budget` | 查看五维预算默认值/上限、暂停任务与续批流程。 | 当前暂停 `task-5a6b7c8d9e0f`（`max_tool_calls 8/8`）与五维进度条；新增“五维预算默认值与上限”卡（default vs limits 五行 + 4 步暂停续批）；右侧 Gate 报告 |
| 21 | `21-管理-角色与敏感度.png` 1440×1024 | `#/manage/b/roles` | 查看 5 角色矩阵、S0–S3 阶梯、当前身份权限与 core.json 角色配置（只读）。 | 角色只读横幅（IdP）；5 角色表；S0–S3 阶梯与当前身份 `shen.qi` 权限；`core.json` 角色配置（只读）；右侧受控入口只有“查看说明”（sim-toast，不写运行时）与相关页面跳转 |
| 22 | `22-管理-资产与发布门禁.png` 1440×1204 | `#/manage/b/assets` | 查看资产注册表、触点 skill 边界、eval.Gate 通过与拒绝样例。 | 4 项资产（3 released + 1 in_review/pending）；2 个触点 skill 摘要（`alert-triage`、`cmdb-lookup`）；eval.Gate 报告与 `rejected · 预算无界样例`（`budget_unbounded` 9/11、ztf 1、`409 eval_gate_rejected`）；eval 配置只读项；右侧受控入口（登记 draft / 提交审核 / 发布 eval.Gate） |
| 23 | `23-管理-部署与运维配置.png` 1440×1361 | `#/manage/b/ops-config` | 查看 core.json 派生部署信息、存储/Temporal/安全/保留期与运维动作（OP 例外）。 | 实例与拓扑（`core-1`、`core-1-3f7a9c2e`、uptime 44m 59s）；存储（PostgreSQL/Redis/S3 全 ok、`consumer_leases（4 持有）`、env 仅名称）；Temporal；安全/保留期/可观测（mTLS、outbox、保留期、otel）；运行参数与阈值；右侧运维入口 4 项（sim-toast，需 ops）与审计恢复说明 |
| 24 | `24-急停面板.png` 1440×1024（视口） | `#/estop/c` | 演示从任意画面打开的四域急停范围选择、影响预览与确认。 | 背景停在总图并遮罩；当前 `qin.yue`（security_oncall），默认选中 `dept`；四域卡（global/dept/touchpoint/task）与角色门；影响预览 4 个在途任务 / 1 个未决审批 / 3 条触发策略；4 条受影响任务；原因、勾选与禁用态触发按钮 |
| 25 | `25-门禁弹窗-evalGate.png` 1440×1024（视口） | `#/manage/b/policy`（点“打开 Gate 弹窗”→“运行 eval.Gate”） | 演示受控入口的三步发布门禁（候选→评测 11/11→发布）。 | `eval.Gate · 策略与触发`；三步条（候选提交 / eval.Gate 评测 / 版本化下发）；`allowed · 评测通过`、11/11、`zero_tolerance_failed 0`、report_id 与候选摘要；底部“发布（原型模拟）”；已等待 toast 消退后拍摄 |

**分组说明**：01 为 L1 总图大屏；02–04 为跨层入口“待我处理 · 决策简报”的三个场景（队列栏内嵌在左侧，不单独占屏）；05–07 为跨层入口“任务时间线”的三个场景；08–09 为 L2 两个触点；10–17 为 L2 八个星核模块（通用布局：6 facts + 职责与边界 + 配置摘要 + 最近活动 + 关联任务与证据；15/16 为态势/审计特例）；18–23 为 L3 六个管理页；24–25 是浮层（常驻急停面板、eval.Gate 门禁弹窗），通过顶栏 / 触点页“急停该触点” / L3 受控入口打开，不在侧栏单独占项。

## 4. 总图大屏与模拟实时流动（L1）

### 4.1 图上的 13 个节点

| 分组 | 节点（`data-node`） | 图上内容（取自同一快照） | 点击去向 |
| --- | --- | --- | --- |
| 系统边界 | `sys-alerting` 告警与工单系统 | 在线；`seq 1,842`；lag 180ms；queue 3/256；credit 16/16；重连 1 | 触点 `tp-alerting-prod-01` 详情 |
| 触点 | `tp-alerting-prod-01` | `active`；credit 16/16；心跳 17:22:09.8；lag 180ms；队列 3/256；租约 redis 余 8.2s；`conn-8e1f4a92c7d0`；chip：tp.v1 / pep.v1 / 6 tools / 1 skill | 触点详情页 |
| 星核链路 01 | `events-funnel` | `1,842 seq`；L1 326/1284；积压 0 · 4 消费 | 模块“事件与漏斗” |
| 星核链路 02 | `orchestration` | `4 在途`；运行 2 · 待批 1；预算暂停 1 | 模块“任务与编排” |
| 星核链路 03 | `approval` | `1/2 待批`；`apr-4c81…`；剩 05:28（随 A 的批准/拒绝变化） | 模块“审批” |
| 星核链路 04 | `command-receipt` | `5/5 验签`；回执 5 · 失败 1；幂等命中 1 | 模块“命令与回执” |
| 星核链路 05 | `reconcile-unknown` | `1 对账中`；剩 23s · 上限 30s；unknown 0 待处置（B 交还后变为 `— 已交还 / 自动对账恢复`） | 模块“对账与 unknown” |
| 回执与对账 | `receipts-reconcile` | 验签 5/5；对账中 1；unknown 待处置 0 · 已处置 1 · 幂等命中 1；补偿未触发；哈希链 28/28；接管 1 | 模块“对账与 unknown” |
| 星核支撑 | `situation-memory` | 态势 rev 184；系统 2 · 实体 6 · 异常 3；依赖 5 · 记忆 4 · S2 裁剪 | 模块“态势与记忆” |
| 星核支撑 | `storage-runtime` | 存储 ok；PG 33 桶 · 2.4ms · 投影 0ms；Redis 租约 2 · Temporal 4 wf | 模块“存储与运行时” |
| 星核支撑 | `audit-evidence` | 审计 valid；哈希链 28/28 · 断裂 0；回执 5 · unknown 待处置 0 | 模块“审计与证据” |
| 触点 | `tp-cmdb-prod-01` | `active`；credit 16/16；心跳 17:22:09.7；lag 90ms；队列 0/128；租约 redis 余 8.0s；`conn-2c9d7b61e4a3`；chip：tp.v1 / pep.v1 / 2 tools / 1 skill | 触点详情页 |
| 系统边界 | `sys-cmdb` 配置管理 CMDB | 在线；`seq 361`；lag 90ms；queue 0/128；credit 16/16；重连 0 | 触点 `tp-cmdb-prod-01` 详情 |

“星核 CORE” 框（`core-1 · 星核运行时`，实例 `core-1-3f7a9c2e · uptime 44m 59s`）把 5 个链路节点、回执与对账节点、3 个支撑节点圈在同一运行时边界内。

### 4.2 模拟实时流动

- 9 条路径（`in-alerting` / `in-cmdb` / `chain` / `approval` / `out-alerting` / `out-cmdb` / `rcpt-alerting` / `rcpt-cmdb` / `reconcile`），按语义分色：蓝＝事件/链路、琥珀＝审批/命令下行、绿＝只读查询、紫＝回执/对账；`stroke-dasharray` 流动动效 + `marker-end` 箭头（仅激活路径显示箭头）。
- 6 帧回放，帧间隔 `P.map.tick_ms = 2600ms`：f0 事件入站 · 告警分诊 / f1 审批挂起 · 不可逆写 / f2 命令下行 · 可逆写 / f3 回执回流 · 对账中 / f4 回执失败 · 终态 / f5 CMDB 只读查询 · 回执；每帧有 `label` 与 `note`，切换时高亮对应路径、token（带 label，如 `事件 task-c7d…`）、当前帧节点与最近事件表对应行。
- 动态实现：激活路径上的 token 沿 `getPointAtLength` 在 `requestAnimationFrame` 中移动，只更新 SVG token 的 `transform`、text、节点/行 class 与 HUD 文案，不重渲染整页；`renderApp` 末尾 `syncMapLoop()` 负责启停。
- 暂停/继续：HUD 右侧“暂停回放 / 继续回放”按钮（`mapPlaying` 状态）；暂停后停在当前帧并固定 token 位置。
- HUD：`L1 · 总图大屏` / `运行时事件流 · 从哪到哪` / `模拟实时`（`?still=1` 时显示“模拟实时 · 定帧”）/ `帧 N/6`；右侧健康 pill（点击进 `storage-runtime` 模块）、急停 pill、暂停按钮；当前帧说明行在 HUD 下方。
- 图例：四色语义 + “点击节点进入细节 · 帧切换高亮当前路径” + `snapshot 2026-12-26 17:22:10`。
- `?still=1`（截图用）会停掉 rAF 并按各路径固定进度摆好 token；`?frame=N` 可指定初始帧。普通打开（无参数）自动循环。

### 4.3 最近事件 · 从哪到哪

总图下方是 8 行事件表（`P.map.events`），列：时间 / 类型（chip + type）/ 对象 ref / 从→到 / 状态 chip / 跳转按钮。类型覆盖事件、审批、命令、回执、接管；行内含 `target`（`timeline` 或 `todo` + 场景）。点击行内的“时间线→/决策简报→”按钮（`map-event`）跳到对应场景的 `#/timeline/<sc>` 或 `#/todo/<sc>`；当前回放帧对应的行有 `.map-row-active` 高亮。右下角显示 `回放帧 1/6`。

| 时间 | 类型 | 对象 | 从 → 到 | 状态 | 跳转 |
| --- | --- | --- | --- | --- | --- |
| 17:22:06 | 接管 `takeover · taken_over` | `aud-000028` | 值班 shen.qi（oncall）→ 星核 · 任务 task-c4d9… / 对账 | 已接管 · takeover_paused=false | 时间线 B |
| 17:22:03 | 回执 `reconcile · allowed / unknown` | `rcpt-6a1d9f30b8c2` | 工单 INC-20261226-0402 → tp-alerting → 星核 · 回执与对账 | 对账中 · in_progress | 时间线 B |
| 17:22:02 | 命令 `command · reconcile` | `cmd-9d3f0a7251c8` | 星核 · 命令 → tp-alerting → 告警与工单系统 | 已下发 · 等回执 | 时间线 B |
| 17:19:54 | 事件 `alert.raised · P1` | `evt-6b2e0f84` | 告警与工单系统 → tp-alerting → 星核 · 事件日志 → 任务 task-c4d9… | 已入日志 seq 1809 · 对账中 | 时间线 B |
| 17:18:52 | 审批 `approval · partial_approved` | `apr-4c81d9a2e6f0` | 审批人 chen.wei → 星核 · 审批 apr-4c81… / task-7f3a… | 1/2 · 待第 2 位 · 剩 05:28 | 决策简报 A |
| 17:17:32 | 事件 `alert.raised · P1` | `evt-03a7c9d1` | 告警与工单系统 → tp-alerting → 星核 · 事件日志 → 任务 task-7f3a… | 已入日志 seq 1784 · 待审批 | 决策简报 A |
| 17:04:41 | 回执 `command · allowed / failed` | `rcpt-3e7b0d61c9a4` | 工单 INC-20261226-0384 → tp-alerting → 星核 · 回执与对账 | 失败 · tool_error · 无副作用 | 时间线 C |
| 17:04:11 | 事件 `alert.raised · P1` | `evt-1f6c8a32` | 告警与工单系统 → tp-alerting → 星核 · 事件日志 → 任务 task-2b8e… | 已入日志 seq 1732 · 失败待复核 | 时间线 C |

### 4.4 交互与跳转汇总

- 总图节点 / 健康 pill / 事件行跳转：`data-action="goto"` 或 `map-event`；顶栏场景切换保留在 `map`；`#/map/<sc>` 的当前帧高亮节点固定由 `MAP_FRAME_NODES` 给出（与场景无关的回放帧）。
- L2/L3 的每个页面右上角都有“← 返回总图”；模块页的关联链接用 `linkScenario()` 推断场景（标签含（A/B/C）取之，todo/timeline 默认 A，其余沿用当前场景）。
- 触点页的“急停该触点”调用 `openEstopFor("touchpoint", tpId)` 打开急停弹窗，不换路由、不丢当前页；drain / revoke / reregister 只改 `state.tpOps`（内存），需 `ops` 角色，非 ops 禁用。
- L3 的“受控入口”按钮需 `ops` 角色；切到场景 A（approver）或 C（security_oncall）时按钮禁用并在侧栏给出“缺少 ops 角色”提示；roles / ops-config 只给 `sim-toast` 说明，不提供写入口。

## 5. 急停的交互与范围

### 5.1 交互

1. **常驻入口**：顶栏最右侧红色“急停”按钮出现在所有画面（25 张截图均可见；弹窗打开时位于遮罩之后），带“全局 / 域 / 触点 / 任务”副标题；有模拟生效记录时显示计数并高亮。顶栏“待我处理”计数与总图 HUD 的急停 pill 同屏可见。
2. **范围面板**：点击后打开居中的急停面板，保持当前背景只读且被遮罩。左侧四张范围卡显示：域代码、目标、所需角色（`estop_global` / `estop_local`）与具体角色名单、当前身份是否可用、是否已生效；右侧给出目标选择/说明、影响预览（在途任务取消数、未决审批取消数、触发策略阻断数）、受影响任务清单、四步生效/解除/不做事项。
3. **权限门**：`global` 需要 `estop_global`（`oncall`、`security_oncall`、`platform_ops`）；`dept` / `touchpoint` / `task` 需要 `estop_local`（`domain_owner`、`oncall`、`security_oncall`）。当前身份无权限时对应卡片禁用并标“无权限”，预览提示“当前角色无此域权限”，并注明服务端仍会返回 403；`approver` 身份下四张卡全部禁用。默认选中域：有 `estop_local` 的身份默认 `dept`（如 B 的 `shen.qi`、C 的 `qin.yue`），否则 `global`。
4. **确认**：必须填写急停原因（提示不要包含令牌/密钥/凭据）、选定目标并勾选“已核对范围与影响”；按钮保持禁用，直到全部满足。原型对四域使用同一套确认，不做二次敲字；是否加强见第 8 节。
5. **触发与解除**：触发后在面板顶部显示“急停生效中 · N 条”，正文出现活动急停列表与“解除”按钮；关闭面板后，背景顶部出现红色横幅并显示计数，侧栏底部同步计数。解除必须显式点击“解除”，无自动恢复。原型中这些只是本地 UI 状态，不调用真实系统。
6. **关闭**：右上角 ×、取消、Escape、点击遮罩空白处均可关闭（Escape 先关 gate 弹窗再关急停）；从 `#/estop/c` 打开时关闭后回到 `#/map/c`（保留当时场景）；从触点页“急停该触点”打开的弹窗关闭后留在原触点页。
7. **触点页快捷入口**：触点页“可执行动作”里的“急停该触点”直接打开 `scope=touchpoint`、`target=<该触点>` 的弹窗；`approver` 身份下按钮禁用。

### 5.2 范围（对齐 SD §6.2.5、§10.5、CTR-D-08）

| 域 | `scope` / 目标 | 权限 | 设计影响（原型预览） |
| --- | --- | --- | --- |
| 全局 | `global`，无目标 | `estop_global` | 阻断全部自动执行与主动触发；全部在途任务取消、未决审批置 `canceled`；急停期间审批决定返回 409 |
| 域 | `dept`，`target=dept_id`（`dept-it`） | `estop_local` | 按 `TaskState.dept_id` / 触发器 `dept_id` 匹配：在途任务取消、未决审批取消、触发器阻断 |
| 触点 | `touchpoint`，`target=touchpoint_id` | `estop_local` | 使用该触点的在途任务取消；触点的命令与主动触发被阻断；不影响其他触点（`tp-cmdb-prod-01` 仅 1 个在途任务） |
| 任务 | `task`，`target=task_id` | `estop_local` | 仅目标任务的后续步骤、在途信号与该任务未决审批被取消；不影响其他任务 |

四类范围的状态写持久 `estop` 桶（重启仍生效）；触发写审计 `estop/engaged`，解除写 `estop/released`；`NotifyEstop` 按范围匹配发信号；`PrepareStep` 与触发器重读急停状态并阻断；不删除事件/审计/态势/记忆，不自动重放。`dept` 域是 MS-07 新增范围（DEC-58）。

## 6. 字段与系统设计的对应

以下均指 `docs/design/system-design.md`，并对照已落地的 MS-05/06/07/08/09 代码；表中的 `CTR-*`、`DEC-*`、`ERR-*` 是原文编号。

### 6.1 决策简报（02 / 03 / 04）

| 简报问题 / 区域 | 原型字段与呈现 | 系统设计依据 | 原型对齐说明 |
| --- | --- | --- | --- |
| 01 这个任务是什么 | `task_id`、`run_id`、`status`、`intent_summary`、`requester`、`dept_id`、`source/source_touchpoint`、`event_id`、`event_cursor`、`trigger_id`、`policy_version`、`skill_ref`、`model_tier`、`model_profile`、三个步骤及状态 | SD §8.6 `CTR-D-01 TaskState`、`CTR-D-02 StepState`、`CTR-D-03 Manifest`；§8.2 `CTR-S-04 Event`；§8.5 触发器配置 `CTR-C-01`；§6.2.1 主链路 `PreparePlan` | 字段名、状态词（`waiting_approval`、`reconciling`、`failed` 等）与真实枚举一致；步骤摘要来自任务步骤，不是事件 payload |
| 02 为什么需要我 | 当前角色、角色谓词、`approver` 双人门槛（1/2、2/2）、`oncall` 的 takeover/ops、`security_oncall` 的审计只读范围、敏感度上限 | SD §2.7 B1 / B6；§3.3.1 北向认证与 `permissions`；§8.3 `CTR-N-04` 与 `server.welcome.permissions`；§10.5 不可逆双人；DEC-09、DEC-10、DEC-58；§8.5 `security.control.roles`、`approvers` | 审批人资格 = 白名单或角色命中且非请求人本人；`approver` 不能被当作急停/接管角色，原型用禁用的急停卡与禁用的 L3 受控入口体现 |
| 03 要我做什么 | 批准 / 拒绝；交还控制权；记录复核结论 / 新建任务 / 升级；`approval_id + args_digest + idempotency_key` 绑定；拒绝理由必填提示 | SD §6.2.2 审批挂起与恢复；§8.3 `CTR-N-04`（拒因 `ERR_CN_APPROVAL_REASON_REQUIRED`、冲突 409）；§8.6 `CTR-D-04 ApprovalRecord`；§8.6 `CTR-D-05 UnknownRecord` 与 `CTR-D-13 HandoffView`；§6.2.5；DEC-36、DEC-59；§8.9 北向/编排错误码 | 拒绝空理由只做原型内校验（预期服务端仍会以同样错误拒绝并保持 pending）；unknown 处置按钮在未入队时禁用，符合“只有 pending_manual_reconciliation 可处置” |
| 04 影响范围与是否不可逆 | `side_effect`（`IRREVERSIBLE_WRITE` / `REVERSIBLE_WRITE`）、`rollback`（`none` / `revert`）、补偿工具声明、影响工单/变更、爆炸半径三项计数、旁证 | SD §5.3 MOD-09；§3.2.7 工具契约与三级披露；§8.2 `CTR-S-22` 补偿工具声明；§8.5 `CTR-C-04`（`side_effect` 缺省 → `IRREVERSIBLE_WRITE`，`rollback` 缺省 → `none`）；§8.6 `CTR-D-04/11`；§6.2.3 补偿；DEC-37、DEC-85/87 | 不可逆写显示“无补偿工具”；可逆写显示 `alerting.reopen_ticket`；C 场景明确 `side_effect=false`、不触发补偿 |
| 05 依据与证据 | Manifest 摘要、skill 包摘要与签名、工具 schema 摘要、审批绑定摘要、策略/敏感度、审计锚点、链校验状态 | SD §8.6 `CTR-D-03 Manifest`、`CTR-D-07 AuditRecord`、`CTR-D-15 Bundle`；§8.7 `CTR-A-03`（幂等键）、`CTR-A-04`（去重键）、`CTR-A-06`（skill 包摘要）、`CTR-A-07`（审计哈希链）、`CTR-A-08`（回执绑定）、`CTR-A-10`（令牌与审批凭证）；§7.2 TBL-C-07..13 | 摘要均按 `sha256:` + 64 hex 形式展示，界面上超长哈希做省略，完整值在 `title` 与审计详情中；审批票据/凭证只显示绑定描述，不放真实票据或凭据 |
| 06 不处理会怎样 | 审批 TTL 到期 → `expired` / 409 → `approval_timeout`；对账 `in_progress` 超时 → `MarkUnknown`；失败不自动重试；接管/交还后的恢复路径；情景记忆写入 | SD §6.2.2 第 3/7 条；§6.2.3 第 3/4/4a 条；§8.3 `CTR-N-04`；§8.6 `CTR-D-04`（有效状态 `expired`）、`CTR-D-05`；§2.8 与 `CTR-D-14`（任务终态生成固定模板情景记忆）；DEC-34/36 | A 的审批 17:27:38 过期（快照剩余 05:28）；B 的 `in_progress` 上限 30s、已等 7s、剩余 23s；C 失败后 `reconciled=false` 且无自动重试 |
| 头部计时与状态 | 审批倒计时、`in_progress` 倒计时、任务执行历时（C 由 `created_at_ms` / `finished_at_ms` 计算得 29.5s）；状态 chip；角色/敏感度 chip | SD §6.2.2、§6.2.3；§8.6 `CTR-D-01/04/05`；§8.9 `ERR-CN-*` | 计时基于固定快照时刻 17:22:10，不是实时时钟；倒计时条只做方向性提示 |

### 6.2 任务时间线（05 / 06 / 07）

| 阶段 | 原型展示字段 | 系统设计依据 | 关键语义 |
| --- | --- | --- | --- |
| 01 事件 | `event_id`、`source`、`cursor`、`event_type`、`priority`、`sensitivity`、`dedup_key`、`trace_id`、L0 去重、`acked_cursor`、事件日志 seq | SD §3.2.2 `CTR-S-04`；§3.2.4 游标/去重/续传；§6.2.1 L0；§8.6 `CTR-D-06`；§8.7 `CTR-A-04` | 事件先入事件日志并按 `(source,cursor)` / `dedup_key` 去重；同一告警重放不会重复触发 |
| 02 漏斗 | L1 规则、`trigger_id`、`policy_version`、唤醒配额、`local_prefilter`、阻断检查、漏斗计数 | SD §5.3 MOD-08；§6.2.1；§6.2.6 与 `GET /hub/v1/pipeline` 固定键；§8.2 `CTR-S-19`；DEC-55、DEC-58 | 漏斗只做规则、配额、急停/接管阻断与意图模板，不调用模型；原型用固定键计数（1,284 / 326 / 41 等） |
| 03 任务 | `task_id`、`workflow_id`、`status`、`skill_ref`、模型档位/Profile、`manifest_id` + `manifest_hash`、步骤明细（工具、参数、`plan_reason`、`expected_impact`、`idempotency_key`、`args_digest`） | SD §3.2.7 三级披露与 `CTR-S-10/11`；§6.2.1 `PreparePlan`；§8.6 `CTR-D-01/02/03`；§8.5 `CTR-C-04`；§8.7 `CTR-A-06`；§5.3 MOD-05 注册校验 | L1 索引 → L2 DescribeSkill → L3 FetchSkill 校验签名/摘要；技能正文与 `procedure.json` 只在触点侧，星核只持引用与 Manifest；工具缺省安全字段按最严补齐 |
| 04 审批 | `approval_id`、工具名、`risk`、`side_effect`、`required_approvals`、`approvers`、`actions[]`、`args_digest`、TTL、过期时间、首人/双人进度、`ReloadSkill`、`ApprovalCredential`、票据绑定 | SD §6.2.2；§8.6 `CTR-D-04`；§8.3 `CTR-N-04`；§8.7 `CTR-A-10`；§10.5；DEC-10、DEC-59 | 不可逆写需 2 名互异非请求人；批准后按原 `skill_ref` 重载校验，失败则 `skill_reload_failed`；审批拒绝必须填理由；过期读取为 `expired`，决策 409 |
| 05 命令 | `action`（`execute` / `reconcile`）、`command_id`、工具、触达、`idempotency_key`、PEP 复核、ack 时间、`RequesterToken` 的 jti/`act_chain`、`approval_id` | SD §3.2.6 命令/Ack/Receipt/PEP/幂等；§6.2.1；§8.7 `CTR-A-10`；§8.6 `CTR-D-02`；§8.9 `ERR-PEP-*` | 命令必须经 `AuthorizeCommand` / 现签令牌；`needs_approval` 回执不缓存；对账命令复用同一幂等键 |
| 06 回执 | `receipt_id`、`command_id`、`kind`（`command` / `reconcile`）、`decision`、`outcome`、`args_digest`、`result_digest`、验签状态、幂等命中、`reconcile_status`、`reason` | SD §8.2 `CTR-S-07/09`；§6.2.1；§8.7 `CTR-A-08`；§8.3 `CTR-N-05`；§7.2 TBL-C-09；§6.2.6 回执视图 | 只有签名回执是执行证据；C 的回执明确 `allowed/failed` + `tool_error: ticket_not_open`，不是模型返回值；B 的对账回执为 `in_progress/unknown` |
| 07 对账 | `reconcile_status`、`in_progress` 等待（已等待/上限/剩余）、`executed` / `not_executed` / `unknown` 队列、接管标记、`takeover_paused`、超时后的终态 | SD §6.2.3 第 1–5 条；§8.6 `CTR-D-05 UnknownRecord`、`CTR-D-11 CompensationRecord`；§8.5 恢复参数；§6.2.5 接管；DEC-36/37/58 | 对账只读查询触点幂等表/在途表，不自动重试写操作；`executed` 按原结果继续/失败，`not_executed` 任务失败；重试耗尽/超时 → `MarkUnknown` + `failed/manual_reconciliation_required`；`ResolveUnknown` 先审计后改状态、同结论幂等/不同结论 409 |
| 审计锚点（侧栏与阶段标签） | `audit_id`、seq、event_type、decision、`record_hash`、按阶段分组、阶段内锚点 | SD §8.6 `CTR-D-07`；§8.7 `CTR-A-07`；§7.2 TBL-C-11/12；§5.3 MOD-04；§6.2.6 | 锚点是可点击入口，跳到审计模块并选中记录；哈希链 `record_hash = sha256(prev_hash + "\n" + JSON(record with record_hash=""))`，创世 `prev_hash=genesis` |
| 右侧判定与摘要 | 当前判定、链路摘要（任务/状态/审批/命令/回执/对账/接管/锚点数/trace） | SD §6.2.3、§6.2.5、§6.2.6；上述各契约 | 原型额外把判定写成操作者语言，不引入新状态字段；`takeover_paused=false` 等均来自 `CTR-D-01` |

### 6.3 总图大屏（01）

| 区域 | 原型内容 | 系统设计依据 | 备注 |
| --- | --- | --- | --- |
| 系统边界节点 | 告警与工单系统（`seq 1,842`、lag、queue、credit、重连）、配置管理 CMDB（`seq 361`） | SD §3.2.2 事件源与游标、§3.2.5 信用与背压、§8.2 `CTR-S-04/05`、§8.6 `CTR-D-01` | 边界节点的数值与触点页、L2 模块页取同一假数据快照 |
| 触点节点 | 两个触点的 state、credit、心跳、lag、队列、租约余量、connection_id、协议与工具/skill 计数 | SD §3.2.5、§8.2 `CTR-S-05 Heartbeat`、§8.6 注册与租约、§8.7 `CTR-A-09` | 租约余量 = `lease.remaining_ms / 1000`（8.2s / 8.0s），非真实 TTL 倒计时 |
| 链路节点 | 事件与漏斗、任务与编排、审批、命令与回执、对账与 unknown；回执与对账宽卡；态势/存储/审计三张支撑卡 | SD §6.2.1 主链路；§6.2.6 控制台查询（`events/pipeline/receipts`、`tasks`）；§8.2 `CTR-S-19`；§8.6 `CTR-D-01/03/07`；§8.7 `CTR-A-07/08` | 节点内数字均复用模块页/时间线的同一批字段，不新造状态 |
| 9 条路径 | 事件入站、CMDB 读路径、链路、审批挂起、命令下行、只读查询、回执回流（告警/CMDB）、对账 | SD §3.2.4 事件流、§6.2.1 命令与回执、§6.2.3 对账、§3.2.7 只读工具 | 路径为示意连线，用于说明“从哪到哪”的方向与语义分色，不代表网络拓扑 |
| 6 帧回放与最近事件表 | 6 帧（事件入站/审批挂起/命令下行/回执回流/回执失败/CMDB 只读查询）；8 行事件表 | SD §6.2.6 控制台查询补充；§8.2 `CTR-S-04/07`；§8.6 `CTR-D-04/05/07`；`P.audit.chain` | 回放帧与事件表是假数据快照内的固定编排，用于演示“哪条路径当前活跃”；不是实时数据流 |
| 健康与急停 pill | `storage-runtime` 模块跳转、急停弹窗入口、暂停回放 | SD §6.2.5、§10.5 | 任何层都可从顶栏打开急停；总图 HUD 提供快捷入口 |

### 6.4 触点 / 星核模块 / L3 管理页

| 画面 | 主要字段 / 内容 | 系统设计依据 | 备注 |
| --- | --- | --- | --- |
| 触点页（08 / 09） | 6 facts（状态、心跳/lag、队列、credit、连接时长、清单/工具）；身份连接与租约卡（`spiffe://…`、`instance_id`/`connection_id`、注册/连接始于、租约 key/driver/ttl/余量、租约 owner、证书 serial/到期、心跳 interval/timeout、最近心跳、MCP server、协议/PEP 策略、归属/scope、重连次数）；能力 Manifest（`manifest_version` 摘要、registered_at、6 或 2 个工具的 `side_effect`/`rollback`/compensation/敏感度/幂等/权限、skill 的 `id@version`、`sha256:` 摘要、历史版本、`bound_mcp_server`、`bound_tools`、`permissions`、正文留触点）；最近活动（回执/命令/PEP 复核）；右侧可执行动作、运行参数（`pep_policy_version`、`approval_ttl_ms`、`command_seq_window`、`event_log_max_events`、`heartbeat`、`max_unacked_queue`、`mcp_timeout`、`scope`）、事件源、`task_id + audit` 关联；底部 links | SD §3.2.5 信用与背压；§3.2.7 三级披露与工具契约；§6.2.5 急停；§6.2.7 触点注册；§8.2 `CTR-S-05`；§8.7 `CTR-A-06/09/10`；§8.6 注册/租约/证书 | drain / revoke / reregister 只改内存状态并提示“原型模拟”；`tp-alerting` 6 工具含 `IRREVERSIBLE_WRITE`（`alerting.close_ticket`）与 `REVERSIBLE_WRITE`（`ack_ticket` / `reopen_ticket`），`tp-cmdb` 仅 2 个 `READ_ONLY` |
| 模块页通用（10–14、17） | 6 facts；职责与边界（要点 + 边界条）；代码位置（`core/...`）；契约 chip（`CTR-*`/`DEC-*`/`ERR-*`）；配置摘要（来自 core.json / 运行快照，只读）；最近活动（审计锚点可点开证据详情）；关联任务与证据（`task_id` + `audit_id`、跳转按钮） | SD 对应模块的 §5.3 MOD-*、§6.2.6 控制台查询、§8.6/§8.7 契约；模块 `mod_refs`：MOD-07/08（事件与漏斗）、MOD-11/10/13（任务与编排）、MOD-09/11（审批）、MOD-06/09/16（命令与回执）、MOD-11/36（对账与 unknown）、MOD-03/05/33/34/13/01（存储与运行时） | 模块页是“星核”视角的细节页：显示职责、可观测指标、配置、审计锚点与代码/契约位置，不提供运行时写入口 |
| 态势与记忆模块（15） | `renderSituationBody`：系统与归属表、异常与关键实体、依赖与关联图（5 条边）、态势六对象口径（System/Entity/Anomaly/Edge/Capability/Ownership）、记忆（情景/语义/程序三类，固定模板、候选不检索、严格引用）、能力矩阵；`deptOk` 不匹配时只显示隔离提示并隐藏 facts | SD §2.8；§3.3.1 `GET /hub/v1/situation` 与 `memories`；§8.6 `CTR-D-10`、`CTR-D-14`、`CTR-D-15`；§7.2 TBL-C-19..28；DEC-12、DEC-65、DEC-74/75 | `dept-it` + 上限 S1 时显示 `1 条 S2 异常已裁剪` 与对象计数；`dept-security`（场景 C）不可见 `dept-it` 对象；本页不再叠放与 facts 重复的旧 KPI 条 |
| 审计与证据模块（16） | `renderAuditBody`：哈希链 bar（count / last_hash / 算法 / broken_seq / `events` / `intent` / 仅 `audit` 记录类型统计）、审计记录表（锚点 + 最新 4 条 + focus 记录，按 seq 倒序）、证据详情（选中 `audit_id` 的字段、`args_digest`/`result_digest`、`detail`、`prev_hash`/`record_hash`）、回执验签与对账表（5 条）、unknown 队列与处置历史 | SD §7.2 TBL-C-08..13；§8.6 `CTR-D-04/05/07`；§8.7 `CTR-A-07/08`；§6.2.3；§8.3 `CTR-N-01/08`；§8.4 `CTR-H-23`；§8.9 `ERR-ORCH-*`；DEC-36、DEC-59 | 审计只追加；冷标记 `cold_before_seq` 不改链哈希（当前快照为 0）；`unknown` 待处置 0 是因为 B 仍在 reconciling 未入队、C 未进入对账，历史 1 条来自 `task-1f9e8d7c6b5a`；`resolve` 需 `ops` 角色，禁用态只是提示，服务端仍会 403/409 |
| 策略与触发（18） | `TriggerConfig`（`trigger_id`、名称、L1 条件、`target_skill`、唤醒配额、`max_sensitivity`、五维预算、规则 chip、`policy_version`）；三条触发器（`trg-alert-p1` v5、`trg-disk-p2` v3、`trg-batch-p3` v2，全 allowed）；策略字段与生命周期卡（`dept_id/source`、`source_touchpoint`、`event_type/model_tier`、`updated_at`、`report_id`、`gate_result/zero_tolerance_failed`；4 步：候选提交→eval.Gate→版本化下发→触点接收） | SD §8.5 `CTR-C-01`（triggers、eval.*）、`CTR-C-04`；§6.2.7/6.2.8；§8.9 `ERR-GOV-*`；DEC-09/10/34/58、DEC-88/89/90 | 候选摘要覆盖完整生效 TriggerConfig 与五维预算；拒绝返回 409 `eval_gate_rejected` 且不更新、不下发 |
| 模型档位（19） | `runtime_tier` / `runtime_profile`、`tier_map`（`default → deepseek-v4.1-flash → anspire:deepseek-v4.1-flash`）、`provider=anspire`、`deployment_mode=production`、`allowed_hosts`（`open-gateway.anspire.cn`）、`max_sensitivity=S1`、`dlp_guard=true`、`override_active=false`；网关边界与档位映射卡（tier→model→profile、白名单/DLP、5 个 check-chip：`provider = anspire`、`host ∈ allowed_hosts`、`profile 命中 eval.model_tiers`、`max_sensitivity S1 上限`、`openai-compatible 被拒绝`） | SD §8.5 `eval.model_tiers`、`CTR-C-01`；§3.2.7 网关与凭据边界；§8.4 `CTR-H-19/20/21/31/32`；§6.2.8；DEC-85/86/87 | 档位变更 `POST /api/admin/model/profile` 必须命中 `eval.model_tiers` 且 Profile 一致；凭据只从环境变量读取，界面/审计不输出密钥或令牌原文；不会自动启用其他模型 |
| 预算（20） | 当前暂停任务（`task-5a6b7c8d9e0f`，`max_tool_calls 8/8`，暂停 17:21:30）、五维进度条、`on_exceeded=pause`、`eval 上限`、近 24h（1 暂停 · 2 续批 · 128,460 tok）；五维预算默认值与上限表（`max_tool_calls` 8/64、`max_wall_time_ms` 60000/600000、`max_tokens` 16384/16384、`max_cost_usd` $1.00/$1.00、`max_wakeups` 60/1000）与 4 步暂停与续批流程 | SD §6.2.8 与 DEC-34（预算暂停）；§8.5 `budget_limits`；§8.6 `CTR-D-01`（TaskState.budget）；§8.9 `ERR-GOV-*` | 0 值语义为“不限”，因此发布门禁要求候选五维预算必须全为正（缺省/0 → `budget_unbounded`）；单任务追加端点输入校验属 MS-10 残余项 |
| 角色与敏感度（21） | 5 个真实角色表（approver/oncall/security_oncall/platform_ops/domain_owner 的门禁范围、典型动作、是否当前身份）、S0–S3 阶梯、当前身份权限（`shen.qi`）、`core.json` 角色配置（`control.roles.*`、`approvers.allowed/roles`）；只读横幅“角色只读：角色从 IdP 令牌重建，服务端按 core.json 的 security.control 做 403 / 409 校验” | SD §2.7 B1 / B6；§3.3.1；§8.5 `security.control.roles`、`approvers`；§10.5；DEC-09/10/58 | 角色只读，不提供运行时写入口；“查看说明”只弹 toast；相关跳转可到部署配置与态势记忆（裁剪） |
| 资产与发布门禁（22） | 资产表（`ast-policy-alert-p1` policy v5 released allowed、`ast-rule-ack-window` rule v2 released allowed、`ast-prompt-triage` prompt v4 released allowed、`ast-policy-disk-p2` policy v4 候选 in_review pending）；触点侧 skill 引用边界（两个触点 skill 的摘要）；eval.Gate 报告与拒绝样例（`budget_unbounded`：9/11、ztf 1、`budgets.candidate.max_tokens=0`、`409 eval_gate_rejected`）；eval 配置（`set_path`、`max_sensitivity`、`content_root`、`budget_limits.*`、`allowed_permissions`、`model_tiers`）；`dev 禁用跳过` | SD §8.4 `CTR-H-19/20/21/31/32`；§8.5 `eval.*`；§6.2.8；DEC-85/86/87、DEC-88/89/90 | eval.Gate fail-closed、零容忍失败即拒绝；资产注册表只收星核自有资产；skill 正文与工具契约留触点；开发配置 `eval.model_tiers` 默认 `{"mock":"mock-deterministic-v1"}`，生产部署必须显式覆盖 |
| 部署与运维配置（23） | 实例与拓扑（`core-1`、`core-1-3f7a9c2e`、`protocol_version`、`grpc_listen`、`control_listen`、`northbound_listen`、`northbound_base_url`、`console_dir`、`data_dir`/`key_file`）；存储/注册表/对象存储（PostgreSQL/Redis/S3 健康、`kv_store`、`postgres_dsn_env`、`registry` 内容、`relay_owner`、`manifest 归档/凭据` 环境变量名）；`consumer_leases（4 持有）`；Temporal（`address`、`namespace/task_queue`、`deployment/worker`、`status/pollers`、`open_workflows`、冷启动）；安全/保留期/可观测（mTLS、撤销列表、IdP/token exchange、`audit.failure_mode=outbox`、保留期、清理间隔、otel）；运行参数与阈值（health/heartbeat/dedup/credit/quota/compensation/northbound）；右侧运维入口（清理/冷归档/强制刷盘/吊销证书，sim-toast，OP 例外） | SD §8.5 `CTR-C-01` core.json；§8.7 `CTR-A-11`；§7.2 桶定义；§6.2.8；§10.5 OP 例外 | 运行配置只读：core.json 与密钥由部署环境加载；界面只展示非敏感字段与环境变量名；凭据只以环境变量名出现；OP 例外不进发布门禁但仍写审计 |

## 7. 假数据差异与自洽性验证

### 7.1 假数据与真实系统的差异

| 维度 | 原型中的做法 | 真实系统 / 代码 | 边界说明 |
| --- | --- | --- | --- |
| 运行方式 | 纯静态 `file://` 页面，假数据在 `data.js`（21 个顶层 key）；无后端、无真实 API；动作只改当前页面内存状态，刷新/重进重置 | 静态前端经北向网关 `/console/` 托管，经 WSS `/hub/v1/ws` 与 HTTPS REST 访问，严格 CSP；令牌仅在页面内存，401/WS 4401 清会话 | 界面中“已记录/已触发/已发布/已下线”等 toast 都标“原型模拟”；不发送任何请求（冒烟测试确认 0 条外部请求） |
| 总图模拟实时流动 | 6 帧 × 2600ms 循环回放；rAF 移动 token；暂停/继续；`?still=1` 定帧 | 运行时事件流由真实事件/命令/回执的实时状态驱动，控制台有自动刷新与降级审计 | 总图的流动、帧标签与高亮是固定编排的示意动画，不代表实时数据流；帧高亮节点不随场景变化 |
| 身份与角色 | 三个固定操作者 `zhou.min` / `shen.qi` / `qin.yue`，角色数组写死在假数据；无登录 | IdP OIDC/OAuth2.1 令牌由 `shared/identity` 校验并重建 `sub/dept/roles/scope/max_sensitivity/jti/act_chain`；`permissions` 来自 `server.welcome` | 没有真实令牌、Cookie 或 `jti`；`jti-proto-*` 为合成标识，不是凭据；真实系统角色来自配置的 `security.control.roles`/`approvers`，可被部署改动；页面角色门按 `rolePolicy` 做客户端禁用，服务端仍会 403/409 |
| 凭据与密钥 | 无任何密钥；`ApprovalCredential` 只显示“已签发/已绑定”描述；`ticket` 不显示原文；所有 ID 为假数据 | `RequesterToken`、`ApprovalCredential`、审批票据为 ed25519 签名对象；密钥在 `<data_dir>`、部署凭据/anspire 环境变量；生产网关主机白名单 | 原型不实现签名、验签或密钥生成；`verified/valid` 是假数据字段，不代表真实密码学校验 |
| 审计链 | 28 条记录按 `CTR-A-07` 公式用真实 SHA-256 逐条计算，`prev_hash` 从 `genesis` 起连续，链尾 `sha256:acab191e5b667e089c0b6cff1244eb021a3f0ba206dde878e80d5d4c300df7b1`，校验 28/28 通过 | 生产审计链覆盖全部事件消费/触发/审批/命令/回执/对账/接管/急停等，bbolt → PostgreSQL；冷归档只推进 `cold_before_seq`；SIEM/WORM 归档属计划 | 原型只生成与三场景相关及必要上下文的 28 条链；`detail` 做了可读化精简（仍保留真实字段名/关键值）；这不是生产全量审计，也不代表日志已接 SIEM |
| 任务/步骤/摘要 | 任务、审批、回执 ID 与时间固定；`args_digest`、`manifest_hash`、`skill digest` 等为合成 SHA-256 形状值（Manifest 哈希和审计链为实际计算）；忽略大量无关后台任务 | 由 `core/orchestration`、`core/governance`、`core/gateway` 等运行时生成并持久化；多实例/重启由 Temporal + PG/Redis 承载 | 假数据内部自洽（同一任务跨屏 ID、状态、时间、锚点一致），但不是从运行中的 `agentd` 导出 |
| 场景 C 执行历时 | `clockCard` 从 `created_at_ms=17:04:12.010` 与 `finished_at_ms=17:04:41.460` 计算，显示 29.5s（29,450ms 四舍五入）；`data.js` 关联条目同为 29.5s | 真实历时由任务终态时间与创建时间之差得出，具体保留位数由界面决定 | 修复前原型把“执行历时 30.0s”写死在文案里，与 `data.js` 时间戳不一致；现改为取数，不涉及后端字段 |
| 场景 B 的接管与 unknown | 展示 `taken_over=true`、`takeover_paused=false`，在途 `ReconcileStep` 继续轮询；`unknown` 待处置 0；`unknown 处置` 按钮禁用并解释“未入队” | 当前工作流对账循环只监听 `estop/cancel`，不监听 takeover；`MarkUnknown` 写 unknown 队列并把任务置 `failed/manual_reconciliation_required`；终态任务 takeover 409；`unknown/resolve` 仅对 `pending_manual_reconciliation` 且调用者具 `ops` 角色 | 原型不伪称“接管冻结了在途对账”，也不提供无法成功的处置按钮；是否把 takeover 接入对账等待/合并 unknown 处置列入待拍板问题 |
| 触点操作（drain / revoke / reregister） | 只改 `state.tpOps` 内存并 toast“原型模拟：未调用真实系统”；状态影响事实卡与证书 chip；`ops` 角色门 | 触点下线、证书吊销、重新注册属于真实控制面/运维动作，写审计并影响 mTLS 与租约 | 刷新即重置；不调用任何真实系统；服务端对非 ops 会返回 403 |
| L3 治理数据与受控入口 | 策略/预算/资产/模型 Profile/Gate 报告（11/11 通过）为假数据快照；受控入口打开“候选→eval.Gate→发布”弹窗，`run-gate`/`publish-gate` 只改内存并 toast；roles/ops-config 只读；`ops-config` 运维动作为 `sim-toast` | MS-09 已落地策略/预算/模型档位/资产的 `eval.Gate` 接线；`eval.set_path`、`eval.model_tiers`、`budget_limits` 等仅部署配置可改；资产注册表只收星核自有资产，skill 正文与工具契约在触点；控制面写端点仅本机运维/调试，用户侧动作走北向 | 原型中的 `eval-report:minimal-v1@…` 与 11/11 是示意，不对应仓库实测 5/11 的结果；`rejected · budget_unbounded` 为拒绝样例；Gate 弹窗只演示受控入口形态，不调用 eval 服务；是否保留该入口形态列入待拍板问题 |
| 态势与记忆 | 六类对象与四条记忆为合成数据；S2 异常裁剪和部门隔离在 JS 中模拟展示；候选语义记忆与程序引用按设计意图展示 | `core/situation`（MOD-28）与 `core/memory`（MOD-29）已实现最小模型；裁剪、部门隔离、固定模板、候选不检索由服务端执行；部分记忆/态势字段是否经北向完整暴露受现有查询接口约束 | 原型只做展示模拟，不能替代服务端裁剪；S2/S3 明细在真实接口中不会返回给超上限调用者 |
| 视觉与计时 | 固定快照 17:22:10；倒计时/剩余时间基于快照计算；无实时 SSO/轮询刷新；截图长页面用 `?full=1` 整页模式，总图用 `?still=1` 定帧 | 控制台有自动刷新暂停开关、WS/拉取、降级审计、401/4401 清会话；CSP/安全头由北向适配器设置 | `?full=1`、`?still=1`、`?frame=N` 只为截图完整展示/定帧，不是产品功能；界面中“静态快照”“原型模拟”始终可见 |
| 现有控制台 vs 原型 | 原型重排为三层（总图大屏 / 组件与模块 / 管理与配置）+ 跨层常驻入口（待我处理、任务时间线）+ 常驻急停，并把原“态势/审计/治理”拆成 L2 模块与 L3 页面 | 现有 `web/console` 是顺序开发的只读参考，当前为总览/事件流/任务/审批/急停/审计/unknown/态势页 | 本目录是设计原型，不是对现有控制台的实现或替换；未修改 `web/console` 或任何既有文件 |

### 7.2 自洽性与验证

- 数据一致性：A/B/C 三任务与额外 3 条任务、5 条回执、28 条审计记录、态势 2 系统 / 6 实体 / 3 异常 / 5 边 / 2 能力 + 4 条记忆、2 个触点、8 个模块、6 个管理页、4 个 Gate 报告、6 帧回放、8 行最近事件，全部在同一时间轴与 ID 空间下生成；B 的 `in_progress` 等待截止为 17:22:33（快照剩余 23s），A 的审批过期时间为 17:27:38（快照剩余 05:28），C 的执行历时为 29.5s（17:04:12.010 → 17:04:41.460）。
- 审计链：已用 Node SHA-256 对 28 条记录逐条重算并与 `prev_hash` 衔接，校验 `chainValid=true`；审计模块、链路时间线锚点、模块活动锚点均引用同一批 `aud-0000xx` 记录。
- 交互冒烟：无头 Edge via CDP 跑了 **120 项检查，全部通过**（`SUMMARY 120/120 passed`，输出含 `PASS no JS exceptions / console errors`、`PASS zero external network requests`）。覆盖：默认路由 `#/map/b`、总图 13 节点 / 8 行事件 / 路径高亮 / 暂停恢复 / 行点击跳转；决策简报六问（5 个编号 + 1 个 why 标记）、C 的 29.5s；A 批准与 C 记录复核后的“待我处理”计数；三场景时间线与 7 段；时间线锚点→审计模块 `focus`；两触点页 facts 6 / 工具行 / 校验 digest / drain-reregister 模拟 / 触点急停弹窗 scope&target；场景切换保留 view+param；approver 下 ops 按钮禁用；地图链节点与健康 pill 跳转；6 个通用模块 facts 6 + 活动行；态势模块 `dept-it` 与 `dept-security` 隔离；审计模块 `focus` 与 `select-audit`；6 个管理页渲染 + policy/model/budget 新增卡；Gate 流程 allowed 11/11 → 发布；approver 门禁禁用与提示；roles / ops-config sim-toast；`consumer_leases（4 持有）` 与环境变量名；assets 拒绝样例与摘要；旧别名渲染；estop 路由与关闭回 `map/c`。
- 零外部请求与无异常：冒烟中 CDP `Network` 监听 0 条外部请求；`errors` 收集为 0（无 JS 异常 / 控制台错误）；`index.html` 仅引用本地 `styles.css`、`data.js`、`app.js`；`styles.css` 无 `@import` / 外部 `url()`（仅有 5 处 SVG marker 的 `url(#map-arr-*)` 内部引用）。
- 零注释检查：`index.html` 无 `<!--`；`styles.css` 无 `/*` 与 `*/`；`data.js` 与 `app.js` 经字符串感知扫描 0 处 `//` 或 `/*` 注释。
- 截图：25 张 PNG 均由无头 Edge 实拍，宽度 1440、1x；尺寸见第 3 节表（1024 视口高为下限，长页按内容高度展开：时间线 1716/1730/1729，决策简报 1145/1049，触点 1544/1213，态势/审计 1576，管理页 1204/1361，其余 1024；24/25 为视口截图）。
- 约束核对：改动仅在 `docs/design/prototype/`；项目既有源文件未改动，`docs/design/system-design.md`、`docs/design/roadmap.md`、`core/`、`tests/` 未改；按约定本轮**未运行项目 go 门禁**，只做原型目录内自检（语法检查、冒烟、零外部请求、零注释）。
- 仍未验证：无头 Edge 渲染与真实有头浏览器/不同 DPI 的显示差异未逐项核对；未连接真实北向 API/WS、未做真实签名验签或服务端裁剪验证；所有交互仅内存模拟；截图由 `?full=1` / `?still=1` 生成，普通打开时总图自动循环、长页在 1440×1024 视口内滚动。

## 8. 需要用户拍板的问题

1. **unknown 终态任务的接管边界**：真实状态机中，步骤进入 `unknown` 后任务已是 `failed/manual_reconciliation_required`，`POST /hub/v1/takeover` 会返回 409，只能由 `ops` 通过 `unknown/resolve` 按 `executed` / `not_executed` 处置。原型因此把场景 B 设计为接管“仍在 `reconciling`、`outcome=unknown`”的在途任务，并单独禁用 `unknown` 处置。是否要新增“接管 + unknown 处置”的合并操作，还是保持“在途接管”和“终态人工处置”严格分开？
2. **接管是否应立即打断在途对账**：当前 `ReconcileStep` 等待循环不监听 `takeover` 信号，接管后 `taken_over=true` 但 `takeover_paused=false`，对账超时仍会进入 `MarkUnknown` 终态；原型如实展示 23 秒竞态。是否把 `takeover` 信号接入对账等待（接管即冻结计时），还是接受“接管不打断当前对账”并在界面固定提示？
3. **审计人员角色**：系统设计没有独立 `auditor` 角色，本次取最接近的 `security_oncall`（可读审计与态势，无 `takeover` / `ops` / `approver` 权限）。是否为审计岗新增只读 `auditor`（或 `audit_reader`）角色，权限只含审计、证据与态势，不含急停？
4. **场景 B 的下一步入口**：在接管未到暂停点且任务未入 `unknown` 队列时，是否允许值班在界面只读发起 `alerting.get_ticket` 核对（会产生只读命令与回执），还是坚持人工去源系统查看？这决定交接操作单是否提供“一键核对”按钮。
5. **L3 管理页的权限与受控入口**：L3 六个管理页目前对所有角色只读可见；受控入口（打开 Gate 弹窗 → 查看报告 → 发布，及资产登记/提交审核、运维动作）仅 `ops`（`platform_ops` / `oncall`）可点且为原型模拟，真实发布仅 `platform_ops` 且必须先过 `eval.Gate`（另有 MS-10 残余项）。是否允许 `security_oncall` / `domain_owner` 只读查看 L3？是否认可把“Gate 弹窗”作为控制台受控入口的形态，还是治理变更只留在运维流程与 CLI？
6. **S2/S3 决策简报的可信依据可见性**：按裁剪规则，敏感度超上限的审批人看不到 Manifest、步骤参数、`args_digest`、影响细节，但审批仍要求其作出决定。是否增加经审计的 break-glass 揭示（单次、限时、写审计）供审批人查看参数摘要与影响，还是要求先由符合敏感度上限的审批人处理？
7. **急停确认强度与触点快捷入口**：原型对四类急停统一采用“选域/目标 → 预览影响 → 填原因 → 勾选确认 → 触发”，未做二次敲字；解除需显式操作；触点页的“急停该触点”直接打开 `touchpoint` 范围的弹窗（与顶栏入口共用确认）。全局急停是否要更强确认（如二次敲目标名或双人确认），而任务/域/触点急停保留快速单步？另外“任何画面都能触发”是只要求入口常驻，还是无角色者也应允许触发？
