# 天枢 · Dubhe 桌面锚与通用 Computer Use 能力层 + 星锚构建体系设计

> 状态：设计定稿 · 2026-12-30（DEC-146 原始定稿；2026-12-30 16:27 用户定「锚内交互闭环」方向并登记 DEC-147，修订 B 部分并扩展 `touchpoint-perception-model.md`；本刀只写文档，不改产品代码、不部署、VM 零变更；实现排期与启动前待用户拍板项见 §8；2026-12-30 用户授权按建议默认值通过：OPEN-01..15 → DEC-148..DEC-162、OPEN-16..25 → DEC-177..DEC-186）
> 依据：用户 2026-12-30 13:05 星锚构建体系口径、13:11 通用桌面 Computer Use 能力层口径、13:17「锚侧的权限模型怎么做？」口径（账本 `ws-7928a82ade`）；16:27 锚内交互闭环口径（执行控制回路下放、锚对外只提供功能面、有界执行契约、证据协议、星核多模态 fallback；账本 `ws-5a928a4f87`）
> 关联：`docs/design/system-design.md` §10 DEC-146 / DEC-147（接 DEC-140 / DEC-131 / DEC-144 / DEC-145）；`docs/design/roadmap.md` §1.4 R-25；`docs/design/self-anchor-design.md`（R-18 自锚）；`docs/design/touchpoint-perception-model.md`（DEC-140；DEC-147 扩展见 §11）；`docs/design/constellation-federation.md`（TR-01..TR-12 先例）；`docs/architecture-v7.md` §4A.6 / §5.2 / §5.7 / §13（D27、D28、D30、D31–D39）
> 概念命名：遵循 DEC-131，正文与界面用「星核 / 星门 / 星锚 / 星桥 / 星云 / 桌面锚 / 视觉锚 / 锚侧权限模型 / 有界执行 / 证据包」等具体概念；机器层标识符（`touchpoint_id`、`tool_contracts`、`allowed_processes`、`desktop.*`、`anchor new`、`anchor skill lint`、`execution_loop`、`ui_input_text` 等）为建议命名，实现时以 SD 契约为准
> 说明：本文不含任何真实密钥、令牌、密码或业务数据；配置与协议示例均为占位。**双向零信任**贯穿全文：星核侧治理已完备，锚侧对内做纵深防御、对外不盲信星核（§4）；DEC-147 的**执行控制回路下放**不改变治理关口——下放的是执行层手眼协调，不下放任务授权、预算、领地、敏感度与审批决策

## 0. 结论速览

| 维度 | 设计结论 |
| --- | --- |
| 定位 | 两条并行的产品化主线：**A. 星锚构建体系**把「做一个星锚」从手写工程变成官方模板 + `anchor new` 脚手架 + 四条业务系统快速路径 + skill linter + 影子模式；**B. 通用桌面 Computer Use 能力层**让任意带桌面的系统以「锚侧本地交互闭环（执行控制回路下放）+ 功能面 skill + 星核有界授权与抽样审计」被安全操作（DEC-147 修订；原逐动作多模态主控链保留为 fallback/兼容）。两者共用同一套星锚协议、PEP、审计与凭据边界 |
| 基础锚模板 | 自锚（已有内置）；OS 锚两类变体：**systemd 变种**（Arch/Ubuntu/Debian 共用）与**非 systemd 轻量变种**（chroot/容器/LinuxDeploy）；中间件锚：**Redis / PGSQL 模板**。每个模板出厂自带基线 skill `health` / `status` / `list`（只读） |
| `anchor new` | 一条命令生成 MCP server 骨架（Go 标准库、零 cgo、零新增运行时依赖）+ `skills/` 目录 + manifest 模板 + 部署配置 + 出厂基线 skill；默认离线、拒绝覆盖、生成物可编译、未标敏感度的工具默认 fail-closed 不加载 |
| 业务系统锚四路径 | **OpenAPI/Swagger 导入**（自动生成 skill/工具清单骨架，敏感度必须人工标注）；**SQL 模板锚**（白名单参数化模板、逐条审批、无自由 SQL）；**CLI 包装锚**（脚本/命令参数化 + 白名单、无 shell、sudo 白名单）；**UI 视觉锚**（引用 B 部分，进程级领地 + 视觉工具） |
| skill 生态 | `anchor skill lint` 静态/语义校验器（出错阻断发布）；技能包目录/归档两种形态、touchpoint 侧版本化（D31–D39）、摘要与签名、信任分层；**影子模式**先只读运行并按审计对账达标后再逐级放开写，不可逆写永不自动放开 |
| 桌面工具集（锚内原语面） | 锚内原语动作工具集（跨平台同一 schema；供本地交互闭环执行器与受控 fallback/旧逐动作模式使用，对外功能面见 §3.10.3）：只读枚举 `desktop.window_list` / `desktop.process_list` / `desktop.screenshot`（默认 S1）；输入动作 `desktop.window_focus` / `desktop.mouse_click` / `desktop.mouse_drag` / `desktop.mouse_scroll` / `desktop.key_press` / `desktop.type_text`（默认 S2、需审批）；剪贴板工具默认关闭（已拍板 DEC-155）。平台差异只在实现层（X11/Wayland/Windows 适配表见 §3.5） |
| 锚内交互闭环（DEC-147） | **执行控制回路下放、治理决策不下沉**：S2 交互功能 skill（如 `ui_input_text(target_process,text)`）在锚侧封装「看图→定位→点击/输入→观测→自检」紧凑本地循环；锚侧感知插件扩展 `execution_loop` 模块，本地小模型只提出结构化微动作提议，锚侧循环执行器 + PEP 按已批有界执行契约校验并执行；星核按需加载只见功能面与证据类型、不见内部步骤；低置信/未知界面/越界/失败即停并上报（fail-closed，不本地即兴）；证据包（脱敏截图+动作日志+自检）哈希+星锚签名上传；星核多模态转为抽样核验/升级接管 fallback |
| 决策链（DEC-147 修订） | 主路径：星核意图/任务规划与治理关口（S2 任务/skill 级有界授权；S3 逐动作审批）→ `Command`（功能面 skill + 有界执行授权）→ 锚侧本地交互闭环执行（本地小模型只提微动作；锚循环执行器 + PEP 按白名单/预算/领地/急停逐步校验）→ 签名回执 + 证据包上传 → 星核验签/审计/抽样核验。星核多模态推理不再逐步主控，转为 **fallback 与抽检审计**（证据抽查、本地模型不认识的界面、升级接管；图片输入通道只增并定位 fallback）；DEC-140 路径 B 只读本地视觉感知保留并扩展为执行闭环模块（见 §3.10） |
| 进程级访问限定 | 桌面锚（视觉锚）锚定的是某个 C/S 客户端系统而不是整台桌面：`allowed_processes` 白名单按**绝对路径 + SHA-256 二进制哈希 + 可选平台签名 + 进程启动时间/会话**核验，防进程名伪造/PID 复用；所有操作按窗口归属 PID/进程树判定，白名单外一律 fail-closed；截图只显示白名单窗口，领地外区域裁剪或打码（已拍板 DEC-150：默认打码）；窗口/区域/置顶变化在动作执行前复验（防 TOCTOU） |
| 审批粒度与有界授权（DEC-147 修订） | 常规操作 **S2**：任务/skill 级一次审批 + 有界执行（`BoundedExecutionGrant` 绑定功能工具/参数摘要、白名单进程快照、窗口/区域锁、动作白名单、步数/时限/动作数/文本/重试预算、证据与抽检策略、TTL；审批卡完整展示有界范围与预算；锚侧本地强制，超限/越界/窗口变化/未知界面/急停即停上报）；高危 **S3/不可逆写仍逐动作审批**（双人 + 强确认 + 可选本地确认；不纳入有界闭包）；原 `DesktopSessionGrant` 逐动作会话审批保留为兼容/旧模式（§3.6） |
| 锚侧权限模型 | **双向零信任的另一半**：八层纵深防御——OS 账号最小权限、领地声明 fail-closed、skill↔工具强绑定、凭证本地保险库、本地限速与预算、本地急停、高敏本地确认（可选项）、命令来源验证（mTLS + 星核身份 pin + 序列号防重放）——共 18 条可测试规则 TR-13..TR-30 |
| 目标锚对照 | Arch OS 锚 = systemd OS 锚 + 桌面能力选装；Windows 10 锚 = 桌面能力 + 进程限定（需解决交互式桌面会话与服务会话 0 的部署张力）；ARM linuxdeploy 锚 = 非 systemd 轻量变种（proc/cron/ssh 日志/电池网络事件 + 断线缓冲实测点） |
| 拍板状态 | 2026-12-30 用户授权按建议默认值通过：OPEN-01..15 已拍板（DEC-148..DEC-162），OPEN-16..25 已拍板（DEC-177..DEC-186）；原 OPEN-01..15（工具敏感度、打码/裁剪、多显示器、Wayland、Windows 运行方式、S3 本地确认、剪贴板、进程校验、模板栈、linter、生态）继续有效；DEC-147 新增 OPEN-16..25：交互闭环默认启用与影子阶段门槛、本地执行模型运行时、有界预算默认值、证据抽检率/熔断、证据包内容与留存、星核多模态图片通道、超时对齐、审批摘要输入文本脱敏、未知界面升级/人工接管、linter 新规则（§8） |
| 与既有决定 | 与 D27（大脑就是大脑）、D28/D30（状态外置、治理是关口）、D31–D39（skill 触点侧版本化）、ws-58affd96ba（工具 MCP 化）、DEC-131（具体概念命名）、DEC-140（感知下沉、决策不下沉）、MS-05（mTLS/身份/pin）、首舱段 `agentos-tp` sudo 白名单一致；张力如实登记（§5） |
| 实现排期 | 设计定稿，待用户拍板 §8 后按 §6.3 分阶段：Phase 1 模板/`anchor new`/linter；Phase 2 桌面只读工具 + 进程领地 + 审计；Phase 3 输入工具 + 有界授权/会话审批 + 本地急停；Phase 3.5 锚内交互闭环（DEC-147：本地执行模型模块、功能面 skill、证据协议、抽检/fallback、审批卡脱敏）；Phase 4 三目标锚落地与影子模式放开；**2026-12-30 实现进展：Phase 1 第一刀已实现（`cmd/agentos-anchor`：`anchor new` 8 模板 + `anchor skill lint` LINT-01..28 + OpenAPI/Swagger 导入），B 部分与 Phase 2+ 未实现**；未部署、VM 零变更 |

## 1. 现状对照、缺口与边界

### 1.1 已实现基线（事实清单）

| 能力 | 已实现事实 | 来源 |
| --- | --- | --- |
| 自锚 | R-18 已落地（DEC-133）：内建 `self-anchor` 星锚管理星核自身运行时足印；内建 `self-ops@1.0.0`（只读）与 `self-ops-restart@1.0.0`（受控自重启），工具 `selfops.status/processes/disk/log_tail/restart_runtime`，PEP 白名单由平台固定 | `docs/design/self-anchor-design.md`、SD DEC-133 |
| OS 锚（外挂） | `cabin1-vm` 现有 `osops` MCP（5 工具：`osops.query_journal/unit_status/failed_units/host_status/restart_unit`）+ 事件源 `os-systemd`（systemd-failed-poll）/`os-journal`（journal-unit-poll）+ skill `os-ops@1.0.0/1.0.1`；写操作 `restart_unit` 只允许硬白名单 `cron.service` 与 `rsyslog.service`；`touchpointd` 加载本地 skill 包并经 mTLS 连接星核 | `osops/`、`skills/os-ops/`、`var/cabin1/vm/touchpoint.json` |
| 业务系统锚（模拟云） | R-24 `simcloud`：独立 MCP server `agentos-mcp-simcloud` + 通用 `touchpointd` + 三个 skill `instance.create/list/terminate`；工具契约声明 `permissions/sensitivity/side_effect/idempotent/rollback`；S1/S0/S2 敏感度与双人审批、强确认；状态本地持久化；回执带 `simulated/evidence` | SD MOD-39 / DEC-144 |
| 触点协议与 PEP | `touchpointd` 支持 MCP 2026-07-28 最小子集（`discover/tools/list/tools/call`）；PEP 复核 `RequesterToken` 签名/有效期/权限/敏感度、参数摘要、幂等键、写操作 `ApprovalCredential` 签名与绑定、回执签名；`command_seq_window`（默认 16）拒绝乱序/重复/越窗命令；`sandbox` wazero WASM 脚本无网络无文件系统 | `touchpoint/{channel,pep,sandbox,skills,mcp}.go`、SD CTR-S-16 |
| MS-05 传输与身份 | 南向默认 mTLS + 工作负载身份（SPIFFE / 本地 CA 适配）+ ed25519 公钥 pin 二重校验；`expected_touchpoints[{touchpoint_id, owner_dept, scope, public_key}]`；Hello 签名/挑战；证书轮换/吊销表/CRL；一条活动连接 | SD §9.1 / MS-05 |
| 首舱段最小权限先例 | VM1/VM2 的 `agentos-tp` 为专用非 root 账号；`/etc/sudoers.d/agentos-tp` 逐条 6 行：仅 `systemctl start/stop/restart cron.service` 与 `rsyslog.service`；无通配、无 root 登录；`/etc/agentos/touchpoint.json` 声明静态 `tool_contracts` 与 `sources` | `var/cabin1/vm/agentos-tp.sudoers`、SD MS-12 记录 |
| 凭证本地 | `touchpoint/credentials.go`：`EnvCredentialProvider` 按 `AGENTOS_SYS_<dept>__<connection>__<name>` 从环境/本地 env 文件加载；`SystemCredential.Redacted()` 输出脱敏；凭证不进入命令/回执/审计；当前只有 env provider，无 Vault/KMS 实现 | `touchpoint/credentials.go` |
| 本地限额已有局部 | 事件侧 `admitLocally` 可对本地唤醒预算窗口限流（`local_budget_throttled`）；源配置有 `quota_per_min`；每次工具调用仍受星核任务预算约束；**尚无按 skill/全局的本地操作速率与写操作预算** | `touchpoint/policy.go`、`touchpoint/config.go` |
| 星云治理规则先例 | TR-01..TR-12：桥级不可绕过、能力级双向 AND、L3 卡签名、L2 最小披露、任务级治理不降级、敏感度只降不升、无透明路由、多跳上限、撤销即时、幂等、审计可对账、联邦不越权 | `docs/design/constellation-federation.md` §5 |
| 感知推理口径 | DEC-140：感知下沉、决策不下沉；路径 A 衍生事件；路径 B 窄任务只读 MCP 工具/skill 资源，由星核经既有 Command/治理/PEP 按需调用，默认关闭、固定 schema、模型版本固定；基础星锚纯 Go 零 cgo | `docs/design/touchpoint-perception-model.md` |
| 命名口径 | DEC-131：用户可见文案用具体概念（星核/星门/星锚/星桥/星云/桌面锚/视觉锚），内部枚举与机器标识符不改名 | SD DEC-131 |

### 1.2 缺口

1. **星锚构建仍靠逐系统手写**：已有自锚（内置）、OS 锚（osops）与 simcloud 业务锚三个样例，但没有官方模板库、没有 `anchor new` 脚手架、没有统一起点（MCP server 骨架 + skill 目录 + manifest 模板 + 部署配置 + 出厂基线 skill 仍靠复制旧项目）；每接一个系统要重新踩 MCP JSON-RPC、工具契约、touchpoint 配置、systemd/非 systemd 部署与基线 skill 的坑。
2. **业务系统锚四条快速路径未成文**：OpenAPI/Swagger 导入、SQL 模板锚、CLI 包装锚、UI 视觉锚都只在零散直觉里；没有哪类系统走哪条路径、如何生成清单骨架、敏感度谁标注、凭证放哪、审批粒度的对照。
3. **skill 生态缺质量门与渐进信任**：skill 包只有运行时加载校验（必填字段/bound_tools/SKILL.md/procedure 路径越界），没有发布前 linter（工具绑定/权限/敏感度/参数模板/秘钥扫描/影子模式兼容）；没有技能包分发、签名、信任分层与「先只读跑一段审计对账再放开写」的影子模式。
4. **通用桌面 Computer Use 空缺**：没有跨平台的锚侧桌面动作工具集（截图/点击/输入/窗口枚举/进程枚举），没有多模态决策链与治理的对接，没有跨平台实现层 API 对照；若直接把桌面当无边界 RPA，会突破「锚的管辖范围与锚定系统严格一致」的平台定位。
5. **进程级访问限定与桌面会话治理空缺**：没有 `allowed_processes`（路径+哈希/签名防进程名伪造）、没有窗口归属进程/进程树判定、没有截图裁剪/打码、没有会话级审批（一次批准 N 步）、区域锁定、常驻急停与 TOCTOU 防窗口变化。
6. **锚侧权限模型散落未成章**：OS 账号最小权限、sudo 白名单、工具白名单、凭证本地、本地限速/预算、本地急停、高敏本地确认与命令来源验证分别在 MS-05、首舱段、PEP、凭据模块里有局部实现，但没有作为「双向零信任的另一半」统一成章与可测试规则。
7. **执行控制回路仍锁在星核逐步多模态主控（DEC-147 修订补齐）**：原设计每一步看截图/点击/输入都要星核推理往返，网络与多模态延迟高、截图上传带宽重；Win10 桌面视觉锚第一轮落地还暴露三个缺口——星核适配器只有文本通道（无图片输入）、`PreparePlan` 25s 与推理 90s 超时不一致、审批摘要含输入文本明文。缺少「锚内本地视觉-动作闭环」「对外只给功能面的 skill 封装」「S2 任务级有界授权」「脱敏证据包哈希签名上传与审计重放」「星核多模态 fallback/抽样核验」规格（§3.10/§11）。

### 1.3 设计边界（做 / 不做）

| 做 | 不做 |
| --- | --- |
| 设计官方模板库（自锚已有、OS systemd/非 systemd、Redis/PGSQL）与 `anchor new` 脚手架命令规范、生成物布局、出厂基线 skill | 本刀不写脚手架代码、不建模板仓库、不影响现有 `cmd/` 与已部署锚 |
| 设计业务系统锚四条快速路径（OpenAPI/SQL/CLI/UI）与四路径对照、敏感度人工标注与 fail-closed 规则 | 不把 OpenAPI 路由做成星核直连；不允许星核存任意 SQL/脚本；不让模型自由生成 shell |
| 设计 skill linter 规则、技能包生态形态、影子模式渐进信任与放行/回退流程 | 本刀不实现 linter、不做在线市场/计费/中心化技能库（核心不留存 skill 正文，D31–D39 不变） |
| 设计跨平台桌面工具集（同一 schema）、敏感度分级、多模态决策链、DEC-140 路径 B 可选感知工具、平台 API 对照表；设计 **DEC-147 锚内交互闭环**：执行控制回路下放（本地视觉-动作循环与步进协议、fail-closed 停报）、功能面 skill 封装、有界执行契约（`allowed_processes`/动作白名单/步数/时限/文本/重试预算）、证据包哈希签名上传与审计重放、S2 任务级有界授权 vs S3 逐动作、星核多模态 fallback/抽样核验与 Win10 锚刀三问题吸收 | 不将**治理决策**（任务授权、预算、领地、敏感度、审批、S3 分级）下沉到本地模型/锚侧；本地模型仅提受限微动作提议，不持有工具/命令/凭证/授权；不做本地即兴/盲点/越界扩权；不新增南向协议或端口；不改变 MCP 绑定现有协议；交互闭环默认关闭、按 skill 影子放行 |
| 设计进程级访问限定（`allowed_processes` 路径+哈希/签名、窗口归属、裁剪/打码）、会话级审批、区域锁定、常驻急停、威胁对策 | 不做整机无边界桌面 RPA；不采集白名单外屏幕内容；不读键盘输入侧信道；不绕过星核审批 |
| 设计锚侧权限模型专章：八层纵深防御 + 18 条可测试规则 TR-13..TR-30、与 MS-05/首舱段/PEP/凭据对照 | 不推翻既有 `touchpoint.v1` 语义与错误码；不把锚侧权限替代星核治理；不假设锚拥有 root 或域管权限 |
| 给出三个目标锚（Arch OS 锚、Windows 10 锚、ARM linuxdeploy 锚）的落地对照与断线缓冲实测点 | 本刀不改 v7 正文、不改 SD 契约细节（实现时按 DEC 更新 SD）、不部署任何锚、不改 VM |

### 1.4 概念与术语（DEC-131 展示口径 + 建议机器标识符）

| 概念（文档/界面） | 含义 | 建议机器标识符（实现时以 SD 为准） |
| --- | --- | --- |
| 基础锚 | 按锚定对象分类的三类通用起点：OS 锚、中间件锚、业务系统锚；自锚为产品内置第一类，不通过模板复制 | `kind: os | middleware | business | desktop`（自锚为 `self` 内建） |
| 目标锚 | 本次落地对照的三个具体锚：Arch OS 锚、Windows 10 锚、ARM linuxdeploy 锚 | 部署配置中的 `touchpoint_id`（如 `arch-desktop`、`win10-desktop`、`arm-linuxdeploy`） |
| 桌面锚 / 视觉锚 | 通过屏幕截图理解界面、通过鼠标/键盘动作操作目标 C/S 客户端系统的星锚；锚的管辖范围 = 白名单进程/窗口，不等于整台桌面 | `touchpoint_id` 具体命名；工具前缀 `desktop.*` |
| 领地声明 | 锚配置显式声明可管的路径/服务/进程/SQL 模板/命令白名单，范围外 fail-closed | `allowed_processes[]`、`allowed_paths[]`、`allowed_services[]`、`sql_templates[]`、`cli_commands[]` |
| 会话级审批 | 一次治理审批授权一段有上限的桌面操作会话（N 步、工具集、进程/窗口/区域锁、TTL），锚侧本地计步；DEC-147 后保留为旧逐动作模式兼容，S2 交互闭环改用「有界授权」 | `session_id`、`max_steps`、`steps_used`、`expires_at_ms`、`allowed_tools[]` |
| 锚内交互闭环（执行控制回路） | 锚侧本地小模型驱动的「看图→定位→动作→观测→自检」紧凑循环，仅在已批有界执行契约内运行；执行层手眼协调微决策下放，不等于治理决策下沉 | `execution_loop`、`loop_step`、`loop_control` |
| 功能面 skill | 触点侧 skill 封装整套交互循环，对外只暴露功能工具、业务语义输入输出与证据类型（如 `ui_input_text(target_process,text)`），星核按需加载不见内部原语步骤 | skill `execution_mode:"bounded_loop"`、`evidence_types[]`、功能工具 `ui.input_text` 等 |
| 原语工具面 | 锚内部桌面原语工具（截图/点击/输入等），供本地循环执行器与受控 fallback/旧模式使用；loop 模式下不向星核目录暴露、不接受星核直接调用 | `desktop.*`（`internal` 可见性） |
| 有界执行契约 / 有界授权 | 星核审批签发、锚侧本地强制的任务/skill 级授权：绑定功能/参数摘要、白名单进程/窗口/区域快照、动作白名单、步数/时限/动作/文本/重试预算、证据与抽检策略、TTL；审批卡必须展示范围与预算 | `BoundedExecutionGrant`、`grant_id`、`bounds_snapshot_digest` |
| 证据包 | 锚侧回传的脱敏截图序列 + 动作日志 + 自检结果，带逐项/整体哈希与星锚签名，可上传、验签与审计重放（不存原始未脱敏像素/输入原文/凭证） | `EvidenceBundle`、`evidence_id`、`evidence_digest`、`evidence_sig` |
| 抽检核验 / 升级接管 | 星核多模态的 fallback 角色：按抽检率与风险触发复核证据；处理本地模型不认识的界面、失败/越界/高风险升级；不逐步主控本地循环 | `sampling_rate`、`sampling_audit`、`escalate_reason` |
| 区域锁定 | 只允许操作指定窗口客户区或固定屏幕矩形；越界拒绝 | `region_lock{mode, window_id?, rect?, displays[]}` |
| 影子模式 | skill 先只读运行并按审计对账达标，再经人工逐级放开写操作，不可逆写不自动放开 | `skills.shadow_mode`、`shadow_state` |
| `anchor new` | 星锚脚手架命令（未来 CLI），按模板生成 MCP server 骨架、skill 目录、manifest 模板、部署配置与出厂基线 skill | `anchor new`（命令）；`cmd/agentos-anchor`（实现建议） |
| `anchor skill lint` | skill 包校验器（静态 + 语义规则），发布前阻断错误 | `anchor skill lint` |
| Computer Use | 星核多模态推理 + 锚侧桌面动作工具 + 治理关口的通用桌面操作能力层 | 文档概念；工具 `desktop.*` |
| 锚侧权限模型 | 星核侧治理之外，星锚本地对内的纵深防御与对星核的不盲信约束（§4） | `anchor.permissions.*`（建议配置命名空间） |

## 2. A 部分：星锚构建体系

### 2.1 三类基础锚官方模板

官方模板是「星锚出厂起点」而不是另一套产品：每个模板都产出标准 `touchpointd` 可加载的配置、MCP server 与 skill 包，遵循 MCP 2026-07-28、触点协议与治理关口。模板分**基础锚**（OS/中间件/业务）与**内置自锚**（已有）；所有模板共享 §2.1.4 骨架与 §2.1.5 出厂基线 skill。

#### 2.1.1 自锚（已有内置，不通过模板复制）

- 自锚 R-18 已随 `agentd` 内置交付（`self-anchor`，内建 `self-ops` 与 `self-ops-restart`）：管理星核自身运行时足印，不是宿主 OS；不作为外部可复制的 `anchor new` 模板，但它的原始仓库实现（`selfops` 工具契约、PEP 白名单、内建 skill 结构、自重启收敛链）作为模板仓库的**参考基线**。
- 自锚已有基线工具/ skill（`selfops.status/processes/disk/log_tail/restart_runtime`）；后续 `anchor new` 生成的基线 skill `health/status/list` 与自锚语义对齐（只读优先、写操作审批、回执证据）。

#### 2.1.2 OS 锚模板（两类变体）

| 变体 | 适用目标 | 默认工具集（建议，实现时以 SD 为准） | 默认事件源 | 默认 skill | 权限/账号/部署要点 |
| --- | --- | --- | --- | --- | --- |
| **systemd 变种** | Arch / Ubuntu / Debian 及其他 Linux systemd 发行版共用 | 只读：`os.host_status`、`os.failed_units`、`os.unit_status`、`os.query_journal`、`os.process_list`；受控写：`os.restart_unit`（硬白名单服务，默认 S1/可逆写；需要审批） | `os-systemd`（systemd-failed-poll）、`os-journal`（journal-unit-poll），沿用现有 `osops` 源模型 | `os-ops`（诊断+硬白名单受控重启） | 运行账号专用非 root `agentos-tp`；sudoers 只列 skill 所需的精确命令（参考首舱段 6 行 `systemctl start/stop/restart cron.service`、`rsyslog.service`）；systemd unit 带 `NoNewPrivileges=true`、`ProtectSystem=strict`、`ReadWritePaths=` 仅状态目录、`CapabilityBoundingSet=` 空；`After=network-online.target`、`Restart=always` |
| **非 systemd 轻量变种** | chroot / 容器（无 systemd）/ LinuxDeploy（ARM）/ init.d、runit、supervisord 等场景 | 只读：`os.host_status`（`/proc/loadavg`、`/proc/meminfo`、`/proc/uptime`、`/sys/class/power_supply`）、`os.process_list`（`/proc`）、`os.service_status`（白名单 init 脚本/supervisor 状态）、`os.log_tail`（白名单日志尾部有界读取）；受控写：`os.service_control`（只允许白名单服务 start/stop/restart，需审批） | `os-proc`（proc 周期采样）、`os-cron`（crontab 变更/迟到）、`os-auth-log`（ssh/登录日志）、`os-power-net`（电池/网络状态，可关） | `os-ops-light`（只读诊断+白名单服务控制） | 不依赖 DBus/systemd；只用 procfs/sysfs/日志文件与白名单脚本；进程由容器/supervisor 守护；`agentos-tp` 非 root，需要 root 的命令逐条 sudo 白名单；适配 `ARCH` 无关的 POSIX 环境 |

两变种共享同一工具契约语义与 skill 命名（例如 `os.failed_units` 在无 systemd 环境返回空列表并 `available=false` 而非报错假数据）。OS 锚默认不启用桌面能力；Arch 目标锚可按 §3.8 追加 `--with-desktop`。

#### 2.1.3 中间件锚模板（Redis / PGSQL）

| 模板 | 默认只读工具（S0/S1，无审批） | 默认受控写工具（S2，审批+幂等） | 默认事件源 | 默认 skill | 权限/账号/部署要点 |
| --- | --- | --- | --- | --- | --- |
| **Redis 锚** | `redis.info`（server/memory/replication 节选）、`redis.slowlog_get`（有界条数）、`redis.key_scan`（SCAN 游标有界、不返回敏感值/只返回类型与 TTL）、`redis.config_get`（安全键白名单，绝不返回 `requirepass`/`masterauth`/ACL 密钥） | `redis.config_set`（仅白名单运行参数，如慢日志阈值；不触碰安全/持久化危险项）、`redis.client_kill`（仅白名单标签/连接 ID 受控）、`redis.key_delete`（模板白名单键前缀，需审批；`FLUSHDB/FLUSHALL/KEYS *` 永久禁止） | `redis-down`（PING 探活）、`redis-slowlog`（慢日志阈值）、`redis-memory`（内存水位，按采样） | `redis-ops` | 专用 Redis ACL 只读/受控账号（最小命令白名单，禁用 `CONFIG`/`FLUSHALL`/`KEYS`）；凭证仅本地 env/vault 加载；连接本地 `127.0.0.1`/内网白名单 |
| **PGSQL 锚** | `pgsql.health`（连接/只读探活）、`pgsql.activity`（`pg_stat_activity` 摘要，SQL 文本脱敏/截断）、`pgsql.table_stats`（表/索引大小只读）、`pgsql.slow_queries`（有界） | `pgsql.sql_template_run`（仅 `sql_templates[]` 白名单参数化模板；SELECT 只读 S1，INSERT/UPDATE/DELETE 模板默认 S2 逐条审批+幂等；DDL 默认禁止；禁止多语句/字符串拼接） | `pg-down`（连接探活）、`pg-slow`（慢查询阈值）、`pg-replication`（复制延迟） | `pgsql-ops` | 专用数据库角色（非 superuser；只读角色只授 SELECT；写模板只授指定表/列；`statement_timeout`、只读事务、行数上限）；`pg_hba` 限定主机；凭证仅本地；结果列按 `sensitive_columns` 脱敏 |

中间件模板不绑定具体云厂商/版本；`anchor new --template redis|pgsql` 生成的工具名以 `--system` 前缀归一化（例如 `--system billing-pg` 生成 `billing-pg.sql_template_run`），默认保持 `redis.`/`pgsql.` 示例命名以便文档检索。

#### 2.1.4 模板统一骨架（`anchor new` 生成物布局）

```text
<out>/<anchor_id>/
├── go.mod                         # module 由 --module 决定；仅 Go 标准库（可复用 agentos/shared 包）
├── cmd/<anchor_id>-mcp/main.go    # MCP 2026-07-28 stdlib HTTP JSON-RPC：/mcp + /healthz + /readyz
├── internal/anchor/
│   ├── tools.go                   # 每个工具：schema、handler、错误语义、脱敏、边界
│   ├── backend.go                 # 平台适配实现（systemd/proc/redis/pg/http/cli）
│   └── policy.go                  # 领地声明 / 白名单 / 限速 / 本地急停检查
├── skills/
│   ├── health/1.0.0/{manifest.json,procedure.json,SKILL.md}
│   ├── status/1.0.0/{manifest.json,procedure.json,SKILL.md}
│   └── list/1.0.0/{manifest.json,procedure.json,SKILL.md}
├── deploy/
│   ├── touchpoint.json            # touchpointd 配置（sources/skills/tool_contracts/transport/credentials）
│   ├── core.json.snippet          # expected_touchpoints / bridge 等星核配置片段（仅占位）
│   ├── <anchor_id>-mcp.service    # systemd 变种；非 systemd 变种改用 run.sh + supervisor/init 模板
│   └── credentials.env.example    # 仅变量名与占位，不含任何真实值
├── testdata/                      # linter/单测样例（无真实业务数据）
└── README.md                      # 安装、白名单、权限、回滚、影子模式说明
```

所有模板共享约束：

- **纯 Go 标准库 MCP server**（`net/http` + `encoding/json`；与 `agentos-mcp-simcloud` 同模式），零 cgo、零新增运行时依赖；MCP 能力报告 `server/discover` 2026-07-28；默认监听 `127.0.0.1` 高位端口（避开 `18082` 既有冲突；由 `anchor new` 检测端口占用并生成明确默认值）。
- **工具契约必填项**：`name/description/input_schema/output_schema/side_effect/permissions/sensitivity/idempotent/rollback/mcp_server/mcp_tool_name/tool_version/tags`；未声明敏感度的生成工具默认按 `S3 / IRREVERSIBLE_WRITE` 且**在 linter 通过前不进入 `skills.current`/不发布**（fail-closed）。
- **凭证零值原则**：模板只生成 `credentials.env.example` 的变量名（`AGENTOS_SYS_<DEPT>__<CONNECTION>__<NAME>`）与 `credentials.provider="env"` 占位；真实值由系统方注入到锚本地文件（0600）或保险库；不写进 Git/配置/skill/审计。
- **健康端点**：MCP server `/healthz` 返回 `{status, server, backend, version}`；`/readyz` 检查后端（MCP 可达/白名单目录可读/状态目录可写），不泄露内部路径详情。

#### 2.1.5 出厂基线 skill：`health` / `status` / `list`

每个 `anchor new` 生成的锚默认带三个只读基线 skill（与现有 `simcloud.instance_list`、`selfops.status` 的只读约定一致），用于注册后立即有可调用能力，且不引入写风险：

| skill | 绑定工具（建议） | 敏感度 | side_effect | 返回内容 | 审批 |
| --- | --- | --- | --- | --- | --- |
| `health@1.0.0` | `<system>.health` | S0 或 S1（默认 S1，按后端是否含服务名/版本；待拍板） | `read_only` | 锚自身与后端健康：`ok/degraded/unavailable`、组件状态、版本、检查时间；不含路径细节/凭据 | 无（只读） |
| `status@1.0.0` | `<system>.status` | S1 | `read_only` | 受管对象摘要：服务/进程/实例状态、运行时长、最近心跳；有界且脱敏 | 无 |
| `list@1.0.0` | `<system>.list` | S0 或 S1（默认 S1） | `read_only` | 锚的「领地清单」：允许的路径/服务/进程/SQL 模板/命令白名单条目 ID（不是全量系统枚举） | 无 |

基线 skill 的 `procedure.json` 只包含对应单步工具调用、参数取固定空对象或 `event.payload` 白名单字段；`SKILL.md` 必须包含「何时使用 / 输入 / 流程 / 边界 / 只读说明」。`anchor skill lint` 会强制校验三者的 manifest/procedure 一致性与敏感度标注。

### 2.2 `anchor new` 脚手架命令设计

`anchor new` 是星锚构建体系的入口命令（实现建议落 `cmd/agentos-anchor`，与 `anchor skill lint` 同一二进制；本刀只设计）。目标是「一条命令得到可编译、可 lint、可部署、可注册的星锚起点」，不替系统方决定业务语义与敏感度。

#### 2.2.1 命令接口（建议）

```text
anchor new --kind <os|middleware|business> --template <systemd|nonsystemd|redis|pgsql|openapi|sql|cli|ui|blank> \
  --id <anchor_id> --system <system_name> --dept <owner_dept> --out <dir> \
  [--module <go_module>] [--with-desktop] [--shadow] [--force] [--dry-run] [--json]

anchor template list
anchor template show <template>
anchor skill lint <skill_dir> [--strict] [--json]
anchor skill pack <skill_dir> --out <file.tar.gz> [--sign-key <key_file>]
```

- `--kind` 决定锚分类与默认说明；`--template` 决定生成骨架与基线工具；`--with-desktop` 仅对 OS/Windows 目标生成桌面能力选装（§3.8），不改变基础锚分类，而是给锚追加 `desktop` 工具组（`tools/list` 仍同一 MCP server 或按模板拆独立 MCP server，推荐同一 server 以复用进程与 PEP）。
- `--id` 必须匹配 `^[a-z][a-z0-9_-]{1,63}$`，用于 `touchpoint_id` 建议前缀与目录名；`--system` 用于工具名前缀 `<system>.*` 与 skill `system` 字段；`--dept` 用于 `owner_dept` 与凭证变量命名空间；不得含密钥/业务数据。
- `--dry-run` 只打印将生成的文件清单与占用端口/目录冲突；`--force` 才允许覆盖非空目录（覆盖前打印差异并拒绝覆盖已有的 `credentials.env` / `*.key`），默认拒绝。
- 退出码：`0` 成功；`2` 参数错误；`3` 目标目录非空未加 `--force`；`4` 端口冲突/模板不可读/写入失败；`5` 生成后自检（`go build` 骨架/lint 基线 skill）失败并回滚本次生成（不留半成品目录）。
- 完全离线，不访问网络；模板内置于二进制 `embed.FS` 或 `--template-dir` 本地目录（生产建议内置 + 可覆盖本地目录用于内网模板，但覆盖需显式参数并记录来源摘要）。

#### 2.2.2 生成物与出厂验收

| 生成物 | 内容 | 出厂验收（`anchor new` 自检 / linter） |
| --- | --- | --- |
| MCP server 骨架 | `server/discover` 返回 2026-07-28、`tools/list`、`tools/call`；`/healthz`、`/readyz`；仅监听 `127.0.0.1`；只读工具默认无审批，写工具占位 `IRREVERSIBLE_WRITE/S3` 等待人工标的 | `go build ./...` 通过；MCP `discover/tools/list` 契约自检；端口可用；`tools/call` 未知工具返回 JSON-RPC -32602 |
| skill 目录与 manifest 模板 | `health/status/list` 三套完整包 + 各业务工具对应的 draft skill 模板（`status: draft` 说明字段）；manifest 与 procedure 内参数仅 `{{event.payload.*}}` / `{{requester.*}}` | `anchor skill lint` 对三基线全绿；未标注敏感度的业务模板报阻断错误而非静默放行 |
| 部署配置 | `touchpoint.json`（`core_addr/sources/skills/tool_contracts/transport/credentials` 占位）；`<id>-mcp.service`（systemd 变种带 §4 账号/加固）；非 systemd 变种 `run.sh` + supervisor 片段 | JSON schema 校验通过；无真实密钥；无通配权限；服务文件 `User=agentos-tp` 非 root |
| 出厂基线 skill | `health/status/list`（§2.1.5） | 三套 manifest 的 `bound_tools` 与 MCP `tools/list` 完全匹配；procedure 单步参数空白/白名单变量；敏感度已标 |
| README/部署说明 | 白名单如何填、凭证如何注入（仅本地）、如何 `anchor skill lint`、影子模式如何启用、如何回滚 | 含明确「默认只读 / 写需审批 / 领地外拒绝」说明 |

### 2.3 业务系统锚四条快速构建路径

四条路径面向「业务系统没有统一 API 形态」的现实：有 HTTP 契约走 OpenAPI；有数据库走 SQL 模板；有命令行工具走 CLI 包装；只有 C/S 客户端界面走 UI 视觉锚（B 部分）。四条路径生成的最终产物完全一致（MCP server + skill 包 + touchpoint 配置），因此治理、审计、审批、影子模式与锚侧权限模型完全复用。

#### 2.3.1 路径一：OpenAPI/Swagger 导入

- **输入**：本地 OpenAPI 3.0/3.1 或 Swagger 2.0 的 JSON/YAML 文件（`anchor new --template openapi --spec <file>`；不联网拉取远端 spec；spec 作为不可信输入做大小/嵌套深度限制）；可选 `--base-url` 指向显式白名单的 API 基址（配置项，不允许命令参数覆盖主机）。
- **自动生成**：
  1. 每个 Operation 生成一个 MCP 工具（命名 `<system>.<operationId 规范化>`；无 `operationId` 用 `METHOD_path` 规范化；重名加序号并报 warning）；
  2. 按 tag/tag 组生成 draft skill 清单骨架（每个操作一个 draft skill，或按 tag 合并多步 procedure 骨架，人工选择）；manifest 填 `bound_tools`、`inputs/outputs`、`system`、`permissions` 候选（来自 `security` 方案/路径资源/HTTP 方法）；
  3. 参数/请求体/响应 schema 从 OpenAPI 转成工具 JSON Schema（裁剪/限制深度、移除示例中的敏感默认值、不接受自由 `additionalProperties` 的网络/文件路径字段）；响应只取白名单字段/摘要，原始响应体不整包入审计；
  4. `securitySchemes`（apiKey/HTTP bearer/OAuth2 本地 token）只映射到**本地凭证引用**（`credentials.env` 变量名或 `vault://` 引用占位），不生成任何真实 token；OAuth 流程默认不在锚侧做浏览器授权，由系统方离线提供短期凭证引用。
- **人工必须做**：**敏感度不由导入器最终决定**；生成时给出保守候选标签（GET/HEAD 建议只读 S1；POST/PUT/PATCH/DELETE 建议写 S2 且 `sensitivity_confirmed=false`），**未人工确认的写工具 linter 阻断发布、不加入 `skills.current`**；人工按业务后果改标 S0/S1/S2/S3 与 `side_effect`（例如「删除订单」应标 S3/IRREVERSIBLE_WRITE 而不是默认 S2）；确认 `permissions` 名称与角色映射。
- **风险与对策**：spec 中的路径模板不得允许 `../` 或任意 URL；请求超时/响应体上限/重定向禁止跨主机；幂等写操作按 OpenAPI `Idempotency-Key` 或生成的幂等键；凭证不过界；OpenAPI 导入器在 `anchor skill lint` 级别强制「敏感度已确认 + 写操作有审批声明 + 无通配权限」。

#### 2.3.2 路径二：SQL 模板锚

- **核心原则**：星核永远不发自由 SQL；系统方只在锚侧配置**命名模板**（`sql_templates[]`），每个模板是一个独立的工具契约与 skill，参数只能以数据库驱动占位符绑定（`$1`/`?`，禁止字符串拼接、禁止 `fmt.Sprintf` 拼 SQL、禁止多语句 `;`）。
- **模板模型（建议配置）**：

```json
{
  "sql_templates": [
    {
      "id": "order_lookup",
      "skill_id": "order.lookup",
      "engine": "postgres",
      "sql": "SELECT id, status, updated_at FROM orders WHERE id = $1 LIMIT 1",
      "params": {"id": {"type": "string", "pattern": "^[A-Za-z0-9_-]{1,64}$"}},
      "mode": "read_only",
      "side_effect": "read_only",
      "sensitivity": "S1",
      "row_limit": 10,
      "statement_timeout_ms": 3000,
      "sensitive_columns": ["customer_phone", "address"],
      "approval": "none"
    },
    {
      "id": "order_mark_refunded",
      "skill_id": "order.mark_refunded",
      "engine": "postgres",
      "sql": "UPDATE orders SET status = 'refunded', updated_at = now() WHERE id = $1 AND status = 'paid'",
      "params": {"id": {"type": "string", "pattern": "^[A-Za-z0-9_-]{1,64}$"}},
      "mode": "write",
      "side_effect": "irreversible_write",
      "sensitivity": "S2",
      "max_affected_rows": 1,
      "approval": "per_call",
      "confirm": true
    }
  ]
}
```

- **敏感度与审批**：SELECT/EXPLAIN 默认只读 S1（行数上限、只读事务）；INSERT/UPDATE/DELETE 默认写 S2 或 S3（按业务不可逆程度人工定级），**逐条模板审批**（每个模板在 `tool_contracts` 中声明审批要求，每次调用仍需标准审批/双重审批；不可逆模板默认双人）；DDL（CREATE/ALTER/DROP/TRUNCATE）与权限变更默认**禁止**，需要时单独列入白名单人工评审并标 S3 + 双人审批；所有模板必须先经 `anchor skill lint` + 人工确认 `sensitivity_confirmed=true`。
- **执行护栏**：专用 DB 角色最小权限（只读角色仅 SELECT；写模板只授予目标表/列）；语句超时、行数上限、影响行数上限、连接数上限；SELECT 强制只读事务；写模板不得隐式提交多条语句；结果集 JSON 化并按 `sensitive_columns` 脱敏/哈希；审计仅记录 `template_id`、参数摘要（不记录敏感参数原文）、影响行数、结果摘要；连接凭证只在锚侧加载。
- **linter 检查**：模板必须有命名参数且每个占位符在 params schema 中有定义；SQL 中不得含 `;`（多语句）、注释绕过、动态表名/列名（除白名单枚举参数）；写模板必须有 `max_affected_rows`、`approval` 与 `confirm`/双人声明；只读模板不得含写关键字；不得有 `COPY`/`pg_read_file`/`xp_cmdshell` 类逃逸函数。

#### 2.3.3 路径三：CLI 包装锚

- **核心原则**：只包装白名单可执行文件与子命令；**不经过 shell**（`exec.Command(exe, args...)` 直接 `execve`，禁止 `sh -c`/`cmd /c`/PowerShell 字符串拼接）；参数必须结构化参数化，不允许星核/模型提供任意命令行字符串。
- **配置模型（建议 `cli_commands[]`）**：`id`、`skill_id`、`executable`（绝对路径、规范化后必须位于白名单目录）、`executable_sha256`（启动/每次执行前校验，变更即拒绝）、`allowed_subcommands`、`allowed_flags`（flag 名 + 类型/枚举/范围）、`positional_schema`、`stdin_mode`（none/固定模板）、`side_effect`、`sensitivity`、`approval`、`timeout_ms`、`cwd`、`env_allowlist`（只传必要环境变量，不继承全量环境）、`max_output_bytes`、`redact_patterns`、`sudo`（仅必要时精确 sudo 规则）/能力（Linux `ambient capabilities` 或 Windows 服务账号权限）。
- **执行护栏**：参数拒绝控制字符/空字节/选项注入（以 `-` 开头的自由值必须使用 `--` 分隔或 schema 枚举）；禁止管道/重定向/通配符由锚自己展开；输出有界读取并截断+脱敏；非零退出码映射为确定性失败原因；写命令审批+幂等键；超时杀进程树；每次执行记录命令摘要（可执行路径/子命令/参数摘要）不落敏感原文。
- **sudo/能力白名单**：与首舱段先例一致，`/etc/sudoers.d/agentos-tp` 只放逐条精确命令（例如 `agentos-tp ALL=(root) NOPASSWD: /usr/bin/systemctl restart rsyslog.service`），不允许 `ALL`、通配符、shell 包装；Windows 使用最小权限服务账号/计划任务，不使用管理员令牌。

#### 2.3.4 路径四：UI 视觉锚

- 仅当目标系统**没有可用 API/SQL/CLI** 或只有 C/S 客户端界面时采用；直接引用 §3 的桌面 Computer Use 能力层：
  - 锚定对象是单个目标 C/S 客户端（`allowed_processes` 白名单 + 窗口区域），不是整台桌面；
  - 动作工具 `desktop.screenshot/window_list/process_list`（只读枚举）与 `desktop.mouse_click/type_text/key_press`（S2 输入，需审批/会话审批）；
  - 每个业务动作写成显式 skill（例如 `order.refund`：先截图核对订单号 → 点击/输入 → 再次截图核对结果），procedure 仅使用绑定桌面工具与参数白名单；
  - 必须启用区域锁定、进程白名单、截图遮罩/裁剪、TOCTOU 复验、本地急停；默认先在影子模式（只读截图/枚举）跑一段审计对账，再人工批准放开输入。

#### 2.3.5 四条路径对照

| 维度 | OpenAPI/Swagger 导入 | SQL 模板锚 | CLI 包装锚 | UI 视觉锚（B 部分） |
| --- | --- | --- | --- | --- |
| 适用对象 | 有 HTTP OpenAPI 契约的业务系统 | 核心资产在关系型数据库/报表 | 有稳定 CLI/脚本工具的系统 | 仅 C/S 客户端 UE/GUI 的系统 |
| 自动生成程度 | 高：工具清单/参数 schema/凭证引用/skill 骨架 | 中：按模板生成工具与 skill，SQL 需人工审改 | 中：按命令白名单生成工具与 skill | 低：工具固定，业务流程 skill 人工编写 |
| 敏感度确定 | 自动给候选，**人工确认后才可发布** | 人工按模板逐条标注（默认写 S2/S3） | 人工按子命令标注 | 工具默认固定 S1/S2，skill 可整体定级 |
| 审批粒度 | 每工具按 `side_effect`/敏感度；写操作审批 | 每条 SQL 模板独立审批；不可逆/DDL 双人 | 每命令/子命令按写操作审批 | 每次输入动作 S2；会话审批可覆盖 N 步 |
| 凭证位置 | 锚本地凭证引用（env/vault） | 锚本地 DB 连接（最小权限角色） | 锚本地 env/受限 sudo/服务账号 | 锚所在桌面会话凭证（本地） |
| 主要风险 | 危险写接口被误标只读、SSRF/路径注入 | SQL 注入/多语句/DDL/越权数据 | 命令注入/参数注入/sudo 过宽 | 屏幕信息泄漏/提示注入/TOCTOU/误点 |
| 对应 linter 重点 | `sensitivity_confirmed`、无通配、主机白名单 | SQL 占位符、无多语句、写模板上限 | 可执行哈希、无 shell、参数 schema | `allowed_processes`、区域锁、影子模式 |

### 2.4 skill linter、技能包生态与影子模式

#### 2.4.1 `anchor skill lint` 校验器

定位：星锚侧 skill 包的发布前质量门（与运行时 `loadPackage` 的加载校验互补：运行时只保证可加载，linter 保证安全与生态一致性）。建议同时作为 `anchor new` 自检、CI 门禁、`anchor skill pack` 前置步骤与系统方审核入口。

- **输入**：本地 skill 目录（`<skill_id>/<semver>/manifest.json`）或锚目录（检查全部 `skills/` 与绑定 `tool_contracts`）；`--strict` 把 warning 当 error；`--json` 输出机器可读结果（rule_id/level/file/line/message/fix_hint）。
- **执行方式**：纯静态解析（JSON/Markdown/SQL 词法/WASM 模块头），不执行脚本、不访问网络；规则固定可版本化（`linter_version` 进报告）。
- **规则表（建议编号 LINT-01..LINT-20）**：

| 规则 | 级别 | 检查内容 | 理由 |
| --- | --- | --- | --- |
| LINT-01 | error | `manifest.json` 必填字段齐全且类型正确（`skill_id/version/name/purpose/summary/inputs/outputs/side_effects/system/permissions/sensitivity/bound_mcp_server/bound_tools/procedure_file`） | 运行时契约与可发现性 |
| LINT-02 | error | 目录名/版本与 manifest 一致：`<skill_id>/<semver>`，semver 合法且不可变版本目录内容变化 | D31–D39 版本化与摘要稳定 |
| LINT-03 | error | `bound_tools` 非空、全部存在于目标锚的 `tool_contracts`/MCP `tools/list`；无通配符（`*`/`?`）；无重复 | 工具绑定强约束 |
| LINT-04 | error | `bound_mcp_server` 非空且与锚配置的 `mcp_server_name` 一致；工具名前缀/服务器归属一致 | 防绑定错服务器 |
| LINT-05 | error | `procedure.json` 每一步 `tool` 属于 `manifest.bound_tools`；步骤参数只能使用 `{{event.payload.*}}`、`{{requester.*}}` 等白名单模板变量；禁止字面量命令/内联脚本字段 | 防 procedure 绕过绑定调用任意工具 |
| LINT-06 | error | `procedure.json` 合法 JSON、步骤数 ≤ 上限（建议 12）、无注释、无未知字段；引用变量在输入说明中存在或显式可选 | 可预测执行与契约清晰 |
| LINT-07 | error | `skill.permissions` ⊆ 绑定工具 `permissions` 的并集；不得出现通配 `*`；空要求需显式 `["*"]` 仅平台基线允许 | 最小权限 |
| LINT-08 | error | `skill.sensitivity` 不小于绑定工具敏感度最大值（未知/缺失按 S3）；写工具不得标 S0/S1；`side_effect` 与写工具一致（只读 skill 只能含只读工具） | 敏感度 fail-closed |
| LINT-09 | error | 写工具必须有 `rollback`（非空，明确不可逆时写 `none (irreversible...)`）与 `idempotent` 声明；不可逆写工具不得默认无审批 | 审批与恢复语义 |
| LINT-10 | error | 敏感度/权限/白名单标注必须显式确认（OpenAPI/SQL/CLI 生成模板含 `confirmed:false` 时阻断） | 防自动生成误标 |
| LINT-11 | error | `SKILL.md` 非空、包含「何时使用 / 输入 / 流程 / 边界」基础段落；描述长度有界；不得含凭证/令牌/私钥/真实内网密钥 | 可读性 + 零秘密 |
| LINT-12 | error | 包内无符号链接/越界路径/非普通文件/超限文件（单文件 ≤ 4 MiB、包 ≤ 8 MiB，与现有 `loadPackage` 一致）；文件摘要可计算、`procedure_file` 在包内 | 路径逃逸与包完整性 |
| LINT-13 | error | 技能包/配置/manifest/procedure/SKILL.md 中不得出现凭证模式（密钥、token、password、私钥块、DSN 含密码、云 AK/SK 模式） | 密钥零泄漏 |
| LINT-14 | warning/error（`--strict`） | `triggers` 引用的事件源/类型存在且匹配 `sources` schema；`tags/category` 规范小写短横线；`skill_id` 命名空间规范 | 生态一致性 |
| LINT-15 | error | `script_file`（如使用）必须是合法 wasm 模块、入口点存在、仅使用宿主白名单 `log/now_ms`；脚本不能访问网络/文件系统/环境变量；脚本工具声明完整 | 沙箱边界 |
| LINT-16 | error | 声明 `read_only` 的 skill 只能绑定 `READ_ONLY` 工具；声明 `reversible_write` 不得含 `IRREVERSIBLE_WRITE` 工具 | 语义防错 |
| LINT-17 | warning | 未提供影子模式兼容标记（无只读基线 skill / 缺回滚验证说明） | 渐进信任建议 |
| LINT-18 | error（若 `--with-desktop`） | UI 视觉锚相关 skill 必须声明目标 `allowed_processes` 引用、区域锁与敏感输入工具审批；禁止把 `desktop.screenshot` 标记为可跳过遮罩 | 桌面领地约束 |
| LINT-19 | error | 模板变量类型与绑定工具 `input_schema` 字段类型可兼容（数值/枚举/长度上限）；不得把自由文本传给路径/命令/主键字段（按 schema 检查） | 参数注入防线 |
| LINT-20 | warning | linter 版本、规则集摘要、包摘要写入 lint 报告；版本目录已有同版本不同摘要时拒绝（不可变版本） | 生态溯源 |

- **输出示例**：

```text
skills/instance.create/1.0.0/manifest.json:LINT-08 error: skill sensitivity S1 < bound tool simcloud.instance_create sensitivity S2
skills/instance.create/1.0.0/procedure.json:LINT-05 error: step tool "osops.restart_unit" not in bound_tools
1 error, 1 warning; lint_report_digest=sha256:...
```

#### 2.4.2 技能包生态形态

- **包形态**：
  1. **目录形态**（运行时默认）：`<skills.source_dir>/<skill_id>/<semver>/{manifest.json,procedure.json,SKILL.md[,scripts/*.wasm][,assets/]}`；每文件有摘要，`package_digest = sha256(规范文件列表)`；`touchpointd` 加载并签名 `SkillSummary/SkillDocument`（星核不存 skill 正文，只按需拉取+摘要校验）。
  2. **归档形态**（分发/备份）：`<skill_id>-<semver>.tar.gz`（内容与目录一致，含 `lint_report.json` 与可选发布者签名），不直接挂载为运行目录（需解包校验）。
  3. **模板/基线形态**（官方）：`anchor new` 内置的 `health/status/list` 与 OS/中间件基线模板；官方维护版本，随工具升级。
- **信任分层**：
  - `official`：平台随版本发布的模板与基线 skill（签名/摘要随仓库发布）；
  - `system-owner`：系统归属部门自己编写并签名（锚身份密钥或发布者密钥）的私有 skill，最高权限只受星核授权与锚侧白名单约束；
  - `shared`：组织内共享（内网技能仓库/工单审核后导入），必须附 linter 报告、摘要、来源与负责人；
  - `community/marketplace`（未来形态，概念保留）：仅作为外来包下载来源之一，导入前必须离线 linter + 人工审核 + 摘要 pin；**核心永不在线拉取 skill**，也不把 skill 存进星核（D31–D39）。
- **生命周期与版本**：`draft → linted → shadow → active → deprecated → retired`；版本不可变（同版本目录变更 = 新版本或拒绝加载）；保留历史版本（D39 语义）；`skills.current` 显式 pin；回退 = 切回上一版本（锚本地立即生效，审计 `skill_rolled_back`）；`deprecated/retired` 仅保留历史查询不再允许新任务选择。
- **生态治理**：官方模板与 linter 规则同一发布节奏；共享包必须通过 `anchor skill lint --strict` + 摘要固定 + 来源说明；不建中心化技能市场/计费（D1「不做商业产品」语境下概念保留，见 §5 张力）。

#### 2.4.3 影子模式渐进信任

影子模式是「先只读跑一段审计对账，再放开写」的落地机制，旨在让新接入的业务系统锚（尤其 OpenAPI 导入/SQL/CLI/视觉锚）先证明只读观察与审计对账质量，再逐步开放写操作；**不是绕过审批**，写操作即使在 active 仍需审批。

| 阶段 | 锚侧行为 | 允许工具 | 进入下一阶段条件（建议） | 回退 |
| --- | --- | --- | --- | --- |
| S0 草稿/仅 lint | skill 不加载到运行清单，`skills.current` 不含；linter 可跑 | 无 | `anchor skill lint --strict` 全绿 + 人工审核 + 敏感度确认 | 修改包 |
| S1 影子只读（`shadow_read`） | skill 可被选中执行，但 PEP 仅放行 `READ_ONLY` 步骤；遇到写/不可逆步骤直接 `denied/shadow_mode_read_only` 并记录计划参数摘要，不产生副作用 | 绑定工具中的 READ_ONLY 子集 | 连续 N 次只读运行（建议 ≥20 次或 ≥24h，由系统方配置）+ `0` 写拒绝以外的异常/篡改/参数越界 + 只读回执/对账审计 `matched` 比例 ≥ 阈值（默认 99%）+ 人工批准 | 切回 S0/S1 |
| S2 影子对账（`shadow_reconcile`，可选） | 只读结果与外部基线/人工样本对账（例如截图/查询与人工核对），记录偏差率；仍禁止写 | 只读 | 偏差率 ≤ 阈值（默认 ≤1%）且无高危告警（注入/越界/白名单拒绝异常）+ 人工批准 | 切回 S1 |
| S3 审批写（`approval_gated`） | 允许 `REVERSIBLE_WRITE` 工具经标准星核审批（必要时会话审批）；`IRREVERSIBLE_WRITE` 仅逐次、双人审批，不自动提升 | 只读 + 可逆写 | 由系统方按 skill 单独申请晋升；不可逆工具永远保持逐次审批 | 降回 S1/ S2 或 active 限制 |
| S4 常规运行（`active`） | 按工具契约正常治理；不可逆写仍按规则审批 | 全部绑定工具（按契约） | 持续审计与告警监控 | 降级/弃用 |

- 配置建议：`skills.shadow[skill_id] = {stage, min_reads, max_mismatch_ratio, promoted_by, promoted_at_ms}`；提升/降级写结构化审计（`skill_shadow_promoted/demoted/rollback`），锚侧拒绝越级提升；哨兵：一旦出现 `permission_denied`/`process_not_allowed`/`linter` 复核失败/审计链异常，自动降回 S1 并告警。
- 与策略一致：影子只读阶段仍然走星核意图/任务/审批门（只读无审批）与审计；未授权写请求被拒绝也保留 `shadow_mode` 证据，便于对账。

### 2.5 与 D31–D39 及 ws-58affd96ba 对齐

| 既有口径 | 本设计落点 | 对齐说明 |
| --- | --- | --- |
| D31/D32/D35 工具 MCP 化、skill 在触点侧、与 MCP 强绑定 | `anchor new` 生成 MCP server + skill 包；linter 强制 `bound_mcp_server` 与 `bound_tools` 真实存在；procedure 只能调用绑定工具 | 不把 skill 正文/工具实现放入星核；星核只保留摘要/按需拉取文档 |
| D33/D34/D36/D39 skill 历史版本保留 | `<skill_id>/<semver>` 不可变版本目录 + `skills.current` pin + 历史版本保留；linter 拒绝同版本不同摘要 | 与现有 `touchpoint/skills.go` 的摘要与历史版本策略一致 |
| D37 星核不留存 skill | 模板/技能包生态仅在锚侧与本地模板仓库/归档；星核只索引摘要 | 未来共享包导入也发生在锚侧，星核不建中心库 |
| D27 大脑就是大脑 / 星核不持操作知识与凭证 | 模板与 skill 由系统方拥有；凭证只在锚侧；星核只收摘要/结果 | 模板不是星核内置业务知识，是「系统方的起点」 |
| ws-58affd96ba 工具 MCP 化评估（MS-13 维持现行 MCP 绑定） | 所有新工具（含桌面 `desktop.*`、OpenAPI、SQL、CLI）仍是 MCP 工具 + `ToolContract` + PEP | 不引入新的工具调用协议；MCP 2026-07-28 子集/最小发现/调用沿用 |
| 审核与合规 | linter + 影子模式 + 摘要/签名 + 审计留痕 | 满足「平台卖大脑和治理、生态卖系统感官」的边界（系统方自建 skill，平台只定协议与护栏） |

## 3. B 部分：通用桌面 Computer Use 能力层

### 3.1 定位与口径

- **跨平台通用**：同一套锚侧原语工具、功能面 skill 契约与本地交互闭环规格用于 Arch（X11/Wayland）、Windows 10 及其他带桌面系统；工具 schema 与星核/治理/审批语义完全一致，平台差异只落在锚的「桌面适配器」（§3.5）。
- **执行控制回路下放、治理决策不下沉（DEC-147 对 DEC-140 的调和）**：默认主路径改为**锚侧本地视觉-动作闭环**——星核负责任务意图、功能面 skill 选择、任务级有界授权与最终验收/抽检；桌面锚在已批有界执行契约内运行本地小模型 + 循环执行器，完成「看图→定位→点击/输入→观测→自检」的手眼协调微决策（坐标/等待/滚动/重试选择）；**下放的是执行控制回路，不是治理**：任务授权、预算、白名单进程/窗口/区域、敏感度、审批（S2 任务级有界授权 vs S3 逐动作）、急停/接管仍由星核治理关口与锚侧 PEP 共同强制，本地模型无工具/命令/凭证/授权。DEC-140「感知下沉、决策不下沉」细化为「感知下沉 + 执行控制回路下放、治理决策不下沉」；原逐动作多模态主控链保留为兼容模式与显式 fallback。
- **锚对外只提供功能面**：交互功能 skill 封装整个交互循环（例如 `ui_input_text(target_process,text)`，S2/可逆写），星核能力目录/按需加载只见功能工具、业务语义输入输出与证据类型（`evidence_types`），不见内部原语步骤/坐标脚本/循环提示词/模型细节；锚内部原语工具（§3.2）在闭环模式下不向星核暴露、不接受星核直接调用（§3.10.3）。
- **有界执行与 fail-closed 停报**：交互闭环不是自由自治——受 `allowed_processes`（路径+哈希/签名+进程树）、动作白名单、步数/时限/动作数/输入字符/重试预算、窗口/区域锁与 TTL 约束；本地模型只提结构化微动作提议，锚循环执行器 + PEP 逐步校验，越界/低置信/未知界面/窗口变化/模型错误/自检失败/急停/断连一律**立即停止并上报证据包**（不本地即兴、不盲点、不自动扩权；§3.10.2/§3.10.4）。
- **证据协议与星核多模态 fallback**：锚回传脱敏截图 + 动作日志 + 自检结果的签名证据包（哈希/签名/上传/审计重放，§3.10.5）；星核多模态推理不再逐步看屏主控，转为 **fallback 与抽检审计**：按抽检率复核证据、处理本地模型不认识的界面、失败/高风险升级接管（§3.10.7）；星核适配器图片输入通道只增并定位 fallback/审计（当前仅文本），并吸收 Win10 锚刀的超时不一致与审批摘要输入文本脱敏问题。
- **视觉锚 = 「XX 系统客户端锚」**：桌面锚不是整台桌面的无边界 RPA，而是锚定某个 C/S 客户端系统的专用星锚——`allowed_processes` 与区域锁定定义管辖领地；窗口/进程/屏幕在领地外的部分一律不可见、不可操作（§3.4）；功能 skill 的白名单只能与锚配置取交集，不能借 skill 扩权。
- **与 OS 锚的关系**：桌面工具、交互闭环模块与功能 skill 是 OS 锚/Windows 锚上的可选能力组（`desktop.enabled=true` 时追加），不是新的星锚大类；同一锚仍只有一个 `touchpoint_id`、一套 PEP/审计/回执（也允许单独 `kind=desktop` 的锚配置以兼容未来，但默认作为 OS/系统锚的桌面能力选装）。

### 3.2 统一动作工具集与敏感度默认表

下表是**锚内原语工具面**的建议默认值（待用户拍板 §8 OPEN-01）；供本地交互闭环执行器（§3.10）与受控 fallback/旧逐动作模式使用。DEC-147 后，星核默认看到并调用的是封装交互循环的**功能面 skill/工具**（如 `ui_input_text(target_process,text)`，见 §3.10.3）——原语工具在闭环模式下不进入星核目录、不接受星核直接调用；原语工具敏感度与功能面敏感度双重声明（功能 skill 取声明值且不得低于绑定原语的最大敏感度，§4.2.3）。所有写/输入操作仍受星核治理审批（S2 任务级有界授权或 S3 逐动作，§3.6/§3.10.6）。工具名、权限名、敏感度为建议，实现前落 SD 契约。

| 工具（建议名） | 作用 | side_effect | 默认敏感度 | 权限（建议） | 默认审批 | 幂等 | 说明 |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `desktop.window_list` | 列出白名单进程拥有的顶层窗口（句柄/所属 PID/进程名/标题摘要/客户区/显示器/是否前台） | `read_only` | **S1** | `desktop.window.read` | 无 | 是 | 只返回白名单进程窗口；标题可配置截断/脱敏 |
| `desktop.process_list` | 列出白名单进程及其子进程（PID/父 PID/路径摘要/启动时间/会话） | `read_only` | **S1** | `desktop.process.read` | 无 | 是 | 默认不返回全机进程（领地外不可见）；需全量时显式配置且 S2 |
| `desktop.screenshot` | 截取允许窗口/显示区域的屏幕图像（支持 `window_id`/`display`/`format`/`scale`），返回受限图像引用 + 摘要 + 允许/遮罩区域元数据 | `read_only` | **S1**（已拍板 DEC-148） | `desktop.screen.read` | 无（若定为 S2 则需审批） | 是 | 非白名单窗口区域裁剪/打码；图像不整包落审计；图像引用有 TTL；每次调用审计（窗口/区域/哈希/字节数） |
| `desktop.window_focus` | 聚焦白名单窗口（激活/置前） | `reversible_write` | **S2** | `desktop.window.focus` | 需审批（可被会话审批覆盖） | 否 | 执行前校验窗口归属/置顶/区域 |
| `desktop.mouse_click` | 在坐标（相对窗口或锁定区域）点击鼠标，参数 `button`、`count`、`x`、`y` | `reversible_write` | **S2** | `desktop.input.click` | 需审批（会话审批可覆盖） | 否 | 坐标必须在锁定窗口/区域内；执行前复验置顶窗口归属；危险业务动作由 skill 提升到 S3 |
| `desktop.mouse_drag` | 从 `(x1,y1)` 拖拽到 `(x2,y2)`（可带持续时间/按钮） | `reversible_write` | **S2** | `desktop.input.drag` | 需审批（会话审批可覆盖） | 否 | 路径与起止点均在允许区域内；禁止跨出边界 |
| `desktop.mouse_scroll` | 在坐标处滚动（`delta_x/delta_y`，有界） | `reversible_write` | **S2** | `desktop.input.scroll` | 需审批（会话审批可覆盖） | 否 | 防止无限滚动/滚轮劫持；有界步数 |
| `desktop.key_press` | 发送按键/组合键（`keys[]` 白名单键名/修饰键） | `reversible_write` | **S2** | `desktop.input.key` | 需审批（会话审批可覆盖） | 否 | 禁止系统安全组合（锁屏/任务管理器/注销/关机/安全注意序列等）；只发给目标窗口（前台校验） |
| `desktop.type_text` | 向当前焦点/指定窗口输入文本（Unicode，长度上限，逐字符注入不走剪贴板） | `reversible_write` | **S2** | `desktop.input.type` | 需审批（会话审批可覆盖） | 否 | 禁止把密码/密钥/令牌当参数（参数脱敏与禁输检查）；输入长度上限；IME 由平台适配处理 |
| `desktop.clipboard_get` / `desktop.clipboard_set`（**默认关闭**） | 读取/写入剪贴板 | get `read_only` / set `reversible_write` | **S3 或 S2（已拍板 DEC-155：默认不暴露；启用时逐次审批）** | `desktop.clipboard.read/write` | 默认禁用；启用需逐次审批 | 否 | 粘贴劫持/敏感信息泄漏高风险；推荐默认不暴露并禁止用剪贴板代替 type_text |

补充说明：

- **只读枚举默认 S1**：窗口标题/进程名/屏幕像素均可能暴露业务敏感信息，所以默认不放到 S0；如系统方确认桌面环境无敏感信息，可下调到 S0（已拍板 DEC-148：默认 S1）。
- **点击/输入默认 S2 需审批**：单个输入动作本身标 `REVERSIBLE_WRITE`（可撤销性由 skill/业务决定），默认单步审批；业务 skill 可将「提交订单/删除/审批通过」等关键点击组合标为 `IRREVERSIBLE_WRITE/S3` 并要求双人/逐次审批；会话级审批只覆盖 `S2` 输入动作且受步数上限约束（§3.6）。
- **不暴露 `desktop.mouse_move` 单独工具**：移动鼠标可触发 hover/DnD 等副作用且无独立业务价值；需要时由 `mouse_click`/`mouse_drag` 内部移动并记录轨迹摘要；如未来需要悬停菜单，可加只读? 仍按 S2 输入类评估（已拍板 DEC-161：首版无独立 mouse_move 工具）。
- **所有工具参数严格 schema 校验**：未知字段拒绝、坐标整数范围、文本 UTF-8 长度上限、按键枚举白名单；每次执行参数摘要进审计/回执；工具返回只含必要元数据与图像引用（不含凭据）。

### 3.3 多模态决策链、锚内闭环主路径与星核 fallback（DEC-147 修订）

DEC-147 后，主路径不再由星核逐步看图/逐步下发每个点击输入；星核只做任务意图、功能面 skill 选择、治理审批与最终验收/抽检，执行控制回路在锚内本地完成：

```text
用户意图 / 任务触发
  │
  ▼
星核推理与任务规划（anspire 文本规划；多模态按需仅作 fallback/审计）
  │  选择功能面 skill（如 ui_input_text(target_process,text)），给出功能参数/证据要求
  ▼
星核治理关口：权限/敏感度/预算/审批
  │  · S2 常规操作：任务/skill 级一次审批 + 有界执行授权（BoundedExecutionGrant，§3.6/§3.10.6）
  │  · S3/不可逆写：逐动作审批 + 双人 + 强确认 + 可选本地确认（不纳入有界闭包）
  ▼
Command（功能面 skill 工具调用 + RequesterToken / ApprovalCredential / 有界执行授权 / command_seq）
  │  mTLS + 身份 pin + 序列号窗口校验
  ▼
桌面锚本地交互闭环（execution_loop）：锚循环执行器 + 本地小模型模块 + 锚侧 PEP
  │  循环：看图（脱敏）→ 定位/提议微动作 → PEP/有界契约校验（进程/窗口/区域/动作白名单/预算/TTL/急停）
  │        → 平台适配器执行 → 观测/自检 → 下一步或停止
  │  任何越界/低置信/未知界面/窗口变化/模型错误/自检失败 → fail-closed 停止并上报（不本地即兴）
  │  每步产出动作日志 + 脱敏截图哈希 → 汇总签名 EvidenceBundle
  ▼
签名回执 + EvidenceBundle（evidence_id/digest/sig）上传
  │
  ▼
星核验签/摘要校验/入审计 → 抽样核验（多模态 fallback）/升级接管/结果入任务 → 任务终态
  （抽检失败或本地不确定时：星核多模态分析证据，走新审批/逐动作 fallback/人工接管；不绕过治理）
```

- **截图数据最小化**：锚本地循环只看当前允许窗口的脱敏截图（白名单外区域裁剪/打码）；上传给星核的证据包仅含脱敏截图序列 + 元数据（digest、尺寸、遮罩区域、可见窗口）与动作日志/自检摘要，不存原始未脱敏像素到审计；图像引用/证据缓存 TTL 与大小上限见 §3.10.5（已拍板 DEC-181）。
- **提示注入防护**：截图/窗口文本/网页/客户端内容都是**不可信输入**（沿用 R-08 来源标记/净化）：本地小模型不得把屏幕文本当指令执行，只允许提出契约白名单内的结构化微动作；审批/治理不因截图内容改变；星核多模态 fallback 同样把证据内容视为不可信；skill 内部循环只调用白名单原语，不允许从截图正文生成任意脚本/新目标/新 URL。
- **DEC-140 路径 A/B 保留与路径 C 扩展（DEC-147）**：
  - 路径 A（感知衍生事件）与路径 B（按需只读本地感知 MCP 工具，默认关闭）口径不变；本地视觉模型不产出动作授权；
  - 新增 **路径 C：执行闭环模块（`execution_loop`）**——运行在 §2.2 同一侧车插件进程内的本地视觉-动作模块（仍无网络/无工具调用/无凭证），输出受限微动作提议给锚循环执行器；由锚循环执行器 + PEP 在已批有界授权内执行（详见 §3.10 与 `touchpoint-perception-model.md` §11）；
  - 本地执行模型版本固定/摘要校验/资源限额/故障隔离沿用感知插件机制；模型失败/超时/非法输出 → 立即停报 `model_error`/`invalid_proposal`，不阻塞锚通道，不降级治理；
  - 星核多模态不再逐步主控；图片输入通道按 §3.10.7 只增建设，定位为证据抽检/升级处置/审计的 fallback（provider 不支持时 fail-closed 告警，不伪造核验通过）。

### 3.4 进程级访问限定（C/S 客户端系统核心模式）

桌面锚的核心安全模型：**锚的管辖范围与锚定系统严格一致**。不是「能控制整台 Windows/Arch 桌面的通用 RPA」，而是「某某系统客户端锚」——只允许看/操作白名单进程所属窗口，其余桌面不可见亦不可操作。

#### 3.4.1 领地声明：`allowed_processes` 配置

```json
{
  "desktop": {
    "enabled": true,
    "allowed_processes": [
      {
        "id": "erp-client",
        "name": "ERP 客户端",
        "exe_path": "C:\\Program Files\\ERP\\erp-client.exe",
        "sha256": "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
        "signature": {"required": true, "type": "authenticode", "subject": "O=Example ERP Co., Ltd."},
        "match_children": true,
        "child_exe_allowlist": ["C:\\Program Files\\ERP\\webview\\renderer.exe"]
      }
    ],
    "region_lock": {"mode": "window", "allow_displays": [1]},
    "screenshot": {"outside_policy": "mosaic", "mask_strength": 24, "temp_ttl_ms": 5000, "max_pixels": 1920},
    "session_approval": {"enabled": true, "max_steps": 8, "ttl_ms": 300000, "allowed_tools": ["desktop.mouse_click", "desktop.type_text", "desktop.key_press", "desktop.window_focus"]},
    "local_rate_limit": {"per_minute": 30, "max_concurrent": 1},
    "desktop_estop": {"latch_file": "/var/lib/agentos/desktop-estop.latch", "admin_group": "agentos-admin"}
  }
}
```

- **进程身份五要素核验**（防进程名伪造/PID 复用）：
  1. **绝对路径**（规范化、禁止相对路径/环境变量/`..`/符号链接绕出白名单；Windows 8.3 短名/符号链接规范化后重校验）；
  2. **二进制 SHA-256 哈希**（启动加载白名单时对 `exe_path` 目标文件计算并记录；执行关键操作前对打开句柄的进程映像路径再核对哈希/文件身份，防止替换）；
  3. **平台签名**（可选但推荐强制：Windows Authenticode 校验签名链与 subject；Linux 可选包管理器签名/ELF build-id + 包文件哈希；无法校验签名时至少要求路径+哈希+文件权限 owner root/管理员，具体严格度已拍板 DEC-156）；
  4. **进程实例标识**（PID + 启动时间/进程创建时间 + 用户/会话 ID；PID 复用或重启后的新进程必须重新匹配白名单与哈希）；
  5. **进程树/子进程规则**：目标窗口归属 PID 必须直接匹配白名单条目，或沿父子链追溯到白名单根进程（同一用户会话、根进程哈希匹配）；若 `match_children=true` 仅允许同一可执行路径/哈希的子进程或 `child_exe_allowlist` 中签名的子进程（如 WebView/CEF 渲染进程）；父链断裂、跨用户会话、跨提权级别一律拒绝。
- **窗口归属判定**：任何工具操作（包括输入/截图/枚举）先解析目标窗口 → 取窗口所属 PID（不接受调用方提供的 PID/进程名作为信任依据）→ 校验上述五要素与进程树 → 白名单外返回 `denied/process_not_allowed`（固定 reason，不泄漏其他进程详情）；窗口隐藏/最小化/不可见返回 `window_not_visible`；跨虚拟桌面/锁屏/安全桌面（UAC）一律拒绝 `secure_desktop_active`。
- **窗口→PID 映射的可靠性**：Windows 用 `GetWindowThreadProcessId` + `QueryFullProcessImageName` + `GetWindowRect`/DWM；X11 用 `_NET_WM_PID`+`XResQueryClientIds`（`_NET_WM_PID` 可被客户端伪造，必须用 XRes/按 PID 查 `/proc/<pid>/exe` + 启动时间核对）；Wayland 原生应用窗口无法被普通客户端枚举/归属时，仅通过 xdg-desktop-portal 返回的受限窗口身份执行；无法可靠归属时 **fail-closed 拒绝**（不猜测 PID/进程名）。

#### 3.4.2 截图领地：裁剪 / 打码（已拍板 DEC-150：默认打码）

- **只显示领地内像素**：截图前枚举当前显示/虚拟桌面中与允许窗口相交的可见区域；仅保留白名单进程窗口覆盖的像素；其他区域（桌面背景、任务栏、其他应用、通知、弹窗）按配置：
  - **打码（mosaic/blur/solid mask，建议默认）**：保留屏幕尺寸与相对位置上下文（星核仍能按坐标定位允许窗口），但非白名单像素不可辨认；对与允许窗口重叠的其他窗口（置顶遮挡、系统弹窗）该重叠区域也必须打码/不可见（或整窗拒绝，见 §3.4.3）。
  - **裁剪（crop）**：直接把输出裁剪为允许窗口的并集矩形/多边形，不输出领地外任何像素（更强隐私，但坐标上下文减少）；可配置为严格模式或用户拍板默认。
- 截图返回元数据需标注 `masked_regions[]`/`visible_window_ids[]`，星核据此避免对遮罩区域做点击决策；若用户要求查看白名单外内容，必须经系统方配置放宽白名单/区域（不在任务运行时由模型改写）。
- **多显示器**：`region_lock.allow_displays` 默认为允许窗口所在显示器或显式配置的主显示器；跨显示器窗口仅保留允许区域，跨到不允许显示器的部分遮罩/拒绝；虚拟桌面/多屏幕坐标统一换算（平台适配器负责 DPI/缩放/旋转，见 §3.5、§8 OPEN-04）。

#### 3.4.3 动作执行前复验（防 TOCTOU 与覆盖/点击劫持）

1. **快照绑定**：截图/窗口列表返回 `window_id + pid + process_start_time + exe_hash + client_rect + title_digest + display` 快照；星核规划动作时参数可引用该快照摘要。
2. **执行前复验**：PEP 在输入注入前重新解析目标坐标/窗口：窗口仍存在且归属同一白名单进程实例（PID+start_time+hash）；窗口几何/显示/置顶未变（允许的容差由配置，默认零容差，几何变化即 `window_changed`）；坐标处最顶层可见窗口仍属于允许窗口（若被非白名单窗口覆盖 → `target_not_allowed`）；目标不在安全桌面/锁屏/跨用户会话。
3. **不通过即拒绝**：返回 `denied/window_changed` 或 `target_not_allowed`，不注入任何输入，写审计；星核必须重新截图/重新审批（如变更涉及审批会话则使会话失效）。
4. **坐标像素级检查**：Wayland/Windows DPI 缩放/多显示器负坐标、X11 多屏偏移必须由平台适配器统一换算，禁止近似猜测；无法确定目标窗口时拒绝。

#### 3.4.4 C/S 客户端模式边界

- **一个桌面锚 = 一个目标系统客户端（或其进程组）**：不同业务客户端（ERP/CRM/OA）分别部署各自桌面锚（不同 `touchpoint_id`/`allowed_processes`），不共享一个「万能桌面锚」白名单；系统方要开放某个新客户端，必须显式编辑锚配置并重启/审计，不由模型动态添加。
- **不读取键盘全局输入/不抓取剪贴板历史/不枚举用户目录**；只通过白名单窗口的只读枚举与动作交互；进程列表默认只返回白名单进程（不暴露全机进程名）。
- **URL/文件/跨应用跳转**：从允许客户端打开的外部浏览器、文件管理器等属于白名单外 → 不可见不可操作；需要跨应用流程时由星核拆分为不同锚的显式任务（各自治理），不做自动跨锚透传（若未来与星云委派组合，每跳仍是显式治理，参考 TR-07）。

### 3.5 跨平台实现层 API 对照表

工具 schema/敏感度/治理语义统一，以下仅为桌面适配器实现映射（建议；具体 API 以各平台当前稳定接口为准，不引入第三方商业闭源组件）：

| 能力 | Linux X11（Arch X11） | Linux Wayland（Arch Wayland） | Windows 10 | 其他（macOS 等扩展） |
| --- | --- | --- | --- | --- |
| 屏幕/窗口截图 | `XGetImage`/`XCompositeNameWindowPixmap`（按窗口）或 XShm；只合成白名单窗口区域 | xdg-desktop-portal `ScreenCast`（PipeWire 流）按门户授权的窗口/显示器；无授权/无合成器支持 → fail-closed；XWayland 应用仅其窗口可归属 | Windows Graphics Capture（`GraphicsCaptureItem`/`Windows.Graphics.Capture`）或 `PrintWindow`/DWM 缩略（按窗口）；`BitBlt` 仅兼容回退；DPI Per-Monitor v2 | ScreenCaptureKit/扩展接口（未来） |
| 输入注入（鼠标/键盘） | XTEST（`XTestFakeMotionEvent`/`XTestFakeButtonEvent`/`XTestFakeKeyEvent`）；需打开目标窗口所在 DISPLAY | xdg-desktop-portal `RemoteDesktop` 输入（键盘/指针）或合成器支持的虚拟输入协议；无协议/未授权 → fail-closed；禁止 `/dev/uinput` 通用 root 注入（仅显式受限能力时） | `SendInput`（绝对/相对移动、键盘 scancode/Unicode）；不用旧 `mouse_event`/`keybd_event`；UIPI 限制（低完整性不能注入高完整性窗口）→ 拒绝并提示 | CGEvent/辅助功能权限（未来） |
| 窗口枚举/几何/置顶 | `XQueryTree`、`XGetWindowAttributes`、EWMH `_NET_CLIENT_LIST`/`_NET_WM_STATE`/`_NET_WM_PID`；`XTranslateCoordinates` | xdg-desktop-portal ScreenCast/RemoteDesktop 返回的窗口信息（受限）；原生 Wayland 协议无全局窗口枚举，未获门户窗口列表 → fail-closed | `EnumWindows`、`GetWindowRect`/`DwmGetWindowAttribute`（扩展帧边界）、`GetWindow`/z-order、`IsWindowVisible`/`IsIconic`、`GetWindowTextW`（截断） | Accessibility/AX API（未来） |
| 窗口→PID/进程归属 | `GetWindowPID` + `XResQueryClientIds` 交叉校验；`_NET_WM_PID` 仅作辅助（可伪造）；读 `/proc/<pid>/stat` 启动时间 | 门户返回的 window 身份绑定到 portal 会话；否则无法归属 → 拒绝；仅同会话应用 | `GetWindowThreadProcessId` + `QueryFullProcessImageNameW` + `GetProcessTimes`（创建时间）+ `GetWindowThreadProcessId` | 平台 API（未来） |
| 进程枚举/路径/哈希/签名 | `/proc/<pid>/{exe,stat,status}`、`readlink /proc/<pid>/exe`、`stat` 启动时间、SHA-256；Arch 包管理器签名不强制 | 同 X11（`/proc`）；无法访问其他用户命名空间进程则拒绝 | `OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION)`、`QueryFullProcessImageNameW`、文件 SHA-256、`WinVerifyTrust`/`WinGetPublisher`（Authenticode） | 平台签名/哈希 |
| 显示器/多屏/DPI | XRandR 查询/监听（输出名/几何/旋转）；XInput2（可选） | wl_output/logical position（受限）；仅允许显示器/区域 | `EnumDisplayMonitors`、`GetDpiForMonitor`、Per-Monitor DPI v2、虚拟屏幕坐标（负坐标） | 平台接口 |
| 锁屏/安全桌面/会话 | 检测会话锁屏（logind/DBus `LockedHint`，无 systemd 时读 `/var/run/utmp`/X11 锁屏无法可靠检测 → 保守拒绝） | portal 会话锁定信号/合成器锁屏；无法确认则拒绝 | `OpenInputDesktop`/`GetUserObjectInformation` 判断是否非默认桌面（Winlogon/UAC）、`WTSGetActiveConsoleSessionId`、`ProcessIdToSessionId`；UAC 安全桌面一律拒绝 | 平台接口 |
| 权限模型 | 锚以目标用户会话运行（DISPLAY/XAUTHORITY 或 Wayland `XDG_RUNTIME_DIR`）；无需 root；若用 X11 需同用户访问 Xauthority | 需运行在用户图形会话内获取 portal 会话；系统服务不能直接截图/输入；portal 授权流程需人工确认一次/持久化记录 | 需在交互式用户会话运行（服务 session 0 不可截屏/注入）；推荐「服务守护 + 用户会话助手」或计划任务登录启动；管理员提权窗口拒绝注入 | 平台辅助功能授权 |
| 失败语义 | 无 DISPLAY/归属不明/无 XTest → 启动或调用拒绝 `desktop_unavailable`/`window_unowned` | 无门户/无协议/窗口不可归属 → `desktop_unavailable`/`window_unowned`；不得回退到 X11 盲注 | 无交互会话/高完整性目标/安全桌面 → `secure_desktop_active`/`target_elevated`/`desktop_unavailable` | 同原则 fail-closed |

实现层原则：启动时探测平台能力并记录能力清单（不静默降级）；同一工具调用失败原因使用固定枚举（`desktop_unavailable`、`process_not_allowed`、`window_unowned`、`window_changed`、`target_not_allowed`、`region_violation`、`secure_desktop_active`、`session_invalid`、`session_step_limit`、`local_estop`、`rate_limited`、`permission_denied`、`approval_required` 等），不返回内部路径/其他窗口标题。

### 3.6 审批粒度、有界执行授权、会话级审批（兼容）、区域锁定与常驻急停

#### 3.6.0 审批粒度（DEC-147）：S2 任务/skill 级有界授权 vs S3 逐动作

| 操作级别 | 审批粒度 | 凭证/授权 | 锚侧强制 | 变更点 |
| --- | --- | --- | --- | --- |
| 只读（S0/S1） | 无审批（治理记录） | 无 | 领地/白名单/急停 | 不变 |
| **S2 常规交互（可逆写，交互闭环）** | **任务/skill 级一次审批 + 有界执行** | `BoundedExecutionGrant`（绑定功能工具/参数摘要、进程/窗口/区域快照、动作白名单、步数/时限/动作/文本/重试预算、证据/抽检策略、TTL） | 锚循环执行器 + PEP 每步强制；越界即停上报（§3.10.4） | **由逐动作审批改为有界授权**（审批卡必须展示范围与预算；一次审批覆盖一个功能调用的内部循环，不覆盖任务后续其它功能调用） |
| **S3 / 不可逆写 / 危险业务动作** | **逐动作审批**（双人 + 强确认 + 可选本地确认） | 每次动作单独 `ApprovalCredential`；**永不纳入有界闭包**（`bounded_tool_forbidden`） | PEP 拒绝任何有界授权下的 S3 动作 | 不变；由 skill 将关键点击组合提升到 S3 |
| 旧逐动作桌面模式（兼容/fallback） | 单步审批或原会话级审批 `DesktopSessionGrant`（一次批准 N 步） | 旧会话凭证 | 同 §3.6.1 | 保留兼容；新功能 skill 默认走有界闭环 |

- **有界授权不是无限授权**：有界闭包只覆盖「一个功能面 skill 调用」内部由锚侧执行控制回路展开的紧凑微动作（例如一次 `ui_input_text(target_process,text)` 内的聚焦/点击输入框/输入/校验）；每一步都受有界预算与 PEP 约束；预算耗尽、越界、低置信、未知界面、窗口变化、急停/断连一律停并上报，不自动续批。
- **审批卡表达「有界授权」**：审批界面必须展示任务/身份、功能 skill 与参数摘要、目标进程（白名单条目+exe 哈希摘要）、窗口/区域锁、允许微动作白名单、预算（最大步数、总时限、动作数、输入字符数、重试次数）、证据与抽检策略、TTL，以及「本审批不为任何 S3/不可逆动作授权」；输入文本在审批卡/审计按 §3.10.6 脱敏（仅长度/模式/摘要，不落原文）。
- **S2 标准规则不变**：申请人与审批人分离、写操作默认审批、不可逆双人、无自审批豁免（DEC-08/DEC-10）继续适用；有界授权不降低审批人资格与作用域。

#### 3.6.1 会话级审批（一次批准 N 步；旧逐动作模式兼容保留）

问题：桌面任务常由几十个微动作组成（点击输入框→输入→点击下拉→选择→截图确认），若每步点击/输入都独立走一次审批，审批成本不可接受；但把整个任务一次批准无限步又违背最小授权。设计采用**有界会话授权**（DEC-146 原设计；DEC-147 后保留为旧逐动作模式/显式 fallback，交互闭环功能 skill 默认使用 §3.6.0 `BoundedExecutionGrant`）：

- **会话凭证内容（建议模型 `DesktopSessionGrant`，随批准凭证/命令扩展或作为锚可验证的附加签名凭证，实现需协议只增可选字段）**：

```json
{
  "session_id": "dses-0123456789ab",
  "task_id": "task-...",
  "skill_ref": "erpclient/order.create@1.0.0#sha256:...",
  "approval_id": "apr-...",
  "approval_credential": "<现有 ApprovalCredential 签名凭证或会话扩展>",
  "allowed_tools": ["desktop.mouse_click", "desktop.type_text", "desktop.key_press"],
  "allowed_processes_snapshot": [{"id": "erp-client", "exe_hash": "sha256:...", "pid_start": 123456789}],
  "window_scope": [{"window_id": 12345, "client_rect": [0, 0, 1280, 800], "display": 1}],
  "region_lock": {"mode": "window"},
  "max_steps": 8,
  "steps_used": 0,
  "issued_at_ms": 1798600000000,
  "expires_at_ms": 1798600300000,
  "nonce": "ns-...",
  "policy_version": "desktop-session.v1"
}
```

- **签发**：星核治理关口审批通过（审批人批准该 skill 的桌面动作会话；审批界面展示任务/目标进程/窗口/允许工具/步数上限/TTL）；星核在批准凭证基础上签发会话约束（或审批凭证直接携带 `session` 可选字段——实现时按协议只增可选字段，不破坏既有单步审批）；**申请人与审批人分离、S2 审批标准规则不变**。
- **锚侧本地强制**：
  - 每条 Command 携带 `session_id` 与递增 `session_step_seq`；锚 PEP 验证会话凭证签名（星核公钥 pin）、TTL、非重放 nonce/step_seq、允许工具集、进程哈希/窗口/区域快照匹配；
  - 本地维护 `steps_used`（持久化/崩溃恢复：启动后以最后一次已确认步数继续，不因重启重置步数）；每执行一步 `steps_used++` 并写审计（关联 `approval_id/session_id`）；
  - 达到 `max_steps`、TTL 过期、窗口/进程/区域/显示器变化、出现非允许工具、降级/急停/通道断开 → 会话立即失效（`session_invalid`/`session_step_limit`/`session_expired`），星核必须重新审批新会话；
  - 会话审批**不覆盖** `IRREVERSIBLE_WRITE`/敏感度 S3 工具（即使 `allowed_tools` 写了也拒绝，`session_tool_forbidden`）；单步审批路径仍可用。
- **默认参数（已拍板 DEC-149）**：建议默认 `max_steps=8`、`ttl=300000ms (5min)`、`max_steps` 配置硬上限 30；允许工具默认仅 `mouse_click/window_focus/type_text/key_press`（`mouse_drag/scroll` 按需）；`type_text` 每会话总字符数上限（建议 4000）与单次长度上限（建议 2000）；会话结束时无论成功/失败/超时都不可复用。
- **审计**：会话创建/每一步执行/失效/撤销/超限全部写审计，关联 `approval_id`、`task_id`、`session_id`、`step_seq`、工具名、目标窗口/进程摘要（不含输入文本原文）；核心任务时间线可还原一次批准覆盖了哪些步骤。

#### 3.6.2 区域锁定（Region Lock）

- 模式：
  - `window`（默认）：锁定到批准时目标窗口客户区（可配置 `padding_px` 禁止）；窗口移动/缩放后几何跟随但若窗口替换/客户区变化超过阈值（默认任意变化）需重新校验/审批会话失效（待拍板；保守默认变化即失效）；
  - `rect`：固定屏幕虚拟坐标矩形（需显式配置，多屏坐标规范化），适合无窗口句柄场景；
  - `display`：锁定指定显示器 + 可选窗口白名单。
- 任何坐标输入必须先换算到锁定区域内（`region_violation` 拒绝，不裁剪坐标「凑近」）；拖拽路径采样点也必须在区域内；截图输出只包含区域内允许窗口像素。
- 区域锁定与 `allowed_processes` 同时生效（AND）：进程在白名单但窗口在区域外 → 拒绝；区域覆盖非白名单窗口 → 该部分遮罩且输入命中该区域时因顶层窗口归属失败拒绝。

#### 3.6.3 常驻急停与全局急停联动

- **本地常驻急停**：系统管理员（OS 管理员/指定 `admin_group`）可随时通过本地命令/本地开关/服务停止触发（例如 `anchor desktop estop engage`、写入 latch 文件或 `systemctl stop agentos-touchpoint@<id>`）；锚在桌面适配器执行每个输入动作前检查本地急停（内存原子状态 + 持久 latch 文件）；触发后：立即终止/拒绝所有在途与新输入、清空未完成会话与审批缓存、写审计 `desktop_estop_engaged`，并**持久锁存**直到管理员显式 `anchor desktop estop release`（需本地权限 + 审计）——即使星核重启/连接恢复也不自动解除。
- **与全局急停联动**：星核全局/触点/任务急停触发后，星核停止下发命令并通知/取消任务；桌面锚在下一次命令/心跳/控制消息看到急停状态时也进入本地冻结（`estop_active` 拒绝）；但**本地急停独立生效**（星核失联/被攻陷/假死时仍保护宿主桌面）。
- **失联 fail-closed**：与星核通道断开超过阈值（建议立即/心跳超时）冻结输入注入（截图只读可保留? 为最大安全默认所有桌面工具暂停，待拍板是否允许只读截图）；恢复连接后不恢复旧会话，必须重新审批。

### 3.7 安全威胁清单与逐条对策

| 编号 | 威胁 | 场景/后果 | 对策（锚侧 + 星核侧） | 残余风险/验证 |
| --- | --- | --- | --- | --- |
| TH-01 | 屏幕内容提示注入 | 窗口/网页/邮件内容含恶意指令，诱导星核点击/外发 | 截图/文本为不可信输入（R-08 来源标记+净化）；动作只经星核治理/审批；skill procedure 白名单固定步骤；桌面锚不解析文本指令 | 多模态模型仍可能被说服；高风险动作 S3/双人 + 人工核对；审计可回溯 |
| TH-02 | 粘贴劫持/剪贴板窃密 | 恶意程序篡改剪贴板，或 `type_text` 被替换成粘贴泄漏 | 默认不暴露剪贴板工具；`type_text` 直接逐字符注入不走剪贴板；输入文本参数脱敏/禁止密钥；剪贴板启用需 S2/S3 审批 | 输入法/第三方 IME 风险，需平台信任基线 |
| TH-03 | 屏幕信息泄漏 | 截图带出非白名单窗口、通知、密码框、其他租户数据 | `allowed_processes` 归属 + 截图层只合成白名单窗口像素 + 非白名单区域裁剪/打码（默认打码）；`screenshot` 默认 S1/S2；审计不存原图只存摘要/引用；临时图像 TTL | 同进程内混合渲染的敏感对话框需白名单粒度到窗口类/子窗口（后续增强） |
| TH-04 | TOCTOU 窗口变化 | 截图后窗口切换/移动/弹窗覆盖，点击落到错误位置 | 动作执行前复验窗口身份/几何/PID/置顶/坐标顶层窗口；快照摘要绑定；不通过拒绝 `window_changed`/`target_not_allowed`；会话失效 | 零容差可减少误点；极快竞态由内核级输入目标窗口校验兜底 |
| TH-05 | 进程名伪造 / PID 复用 | 恶意进程改名成目标客户端或复用 PID 骗取白名单 | 白名单按绝对路径+SHA-256+签名+启动时间/会话；窗口→PID 用可信 API（XRes/Windows API）不信任 `_NET_WM_PID`；进程树根校验；执行前复核 | 同用户同权限恶意程序篡改白名单/配置需 OS 文件 ACL 保护（§4） |
| TH-06 | 覆盖/点击劫持（overlay） | 非白名单置顶窗口覆盖允许窗口，点击误命中 | 执行前检查坐标处 z-order 顶层窗口归属；非白名单覆盖 → 拒绝；截图遮罩覆盖区域；Wayland portal 受限 | 合成器/显卡层 overlay 检测依赖平台 API 完整性 |
| TH-07 | 键盘/输入注入工具滥用（其他程序注入） | 其他恶意程序用 SendInput/XTest 争抢输入 | 锚不读全局键盘；Windows 检查 `SendInput` 事件；锚只按目标窗口校验；高完整性（管理员/UAC）窗口拒绝；会话单并发；审计步骤序列 | 同用户桌面内恶意程序仍可竞争输入；OS 隔离/专用会话可降低 |
| TH-08 | 提权/安全桌面误操作 | 锚被诱导操作 UAC/锁屏/任务管理器/注销关机 | 拒绝安全桌面/锁屏/高完整性目标（`secure_desktop_active`/`target_elevated`）；`key_press` 组合键黑名单；禁止 `Win+L`/`Ctrl+Alt+Del` 等 | 平台 API 差异需逐平台验证 |
| TH-09 | 自动化失控/循环点击/洪泛 | 星核失控或被重放反复输入造成破坏 | 星核预算/审批 + 锚侧本地限速（每分钟/并发）+ 会话步数上限 + TTL + 单步幂等/命令序列窗口；本地急停 | 合法高频操作需调参（OPEN-15） |
| TH-10 | 凭证/敏感文本输入泄漏 | 模型被诱导在普通文本框输入密码/令牌 | `type_text` 参数策略禁止凭证模式（密钥/token/DSN）；输出/审计脱敏；凭证不从星核可见；高敏输入提示 | 密码管理器/掩码框交互需专门白名单；默认禁止 |
| TH-11 | 重放/伪造命令 | 攻击者重放旧命令或伪造星核指令 | mTLS+工作负载身份+星核公钥 pin（MS-05）+ `RequesterToken`/`ApprovalCredential` 签名+`command_seq_window` 防乱序重放+会话 nonce/step_seq；单活动连接 | 需定期轮换证书/CRL，时钟偏差限制 |
| TH-12 | 平台回退/多屏/DPI 错位 | Wayland 无 portal 回退 X11 盲注、负坐标/缩放导致点击错位 | 启动探测能力不静默降级；坐标换算由适配器统一校验；无法确定窗口/显示器 fail-closed；多显示器显式白名单（OPEN-04） | 不同合成器实现差异需测试矩阵 |
| TH-13 | 本地执行模型越界即兴/失控（DEC-147） | 本地视觉模型被屏幕文本诱导盲点、切窗口、扩大范围、无限重试或自批 | 本地模型只提受限微动作提议（无工具/命令/凭证/授权）；循环执行器+PEP 每步按有界契约校验（进程/窗口/区域/动作白名单/预算/TTL/急停）；低置信/未知界面/窗口变化/模型错误即停 `stop_reason` 上报；动作日志与证据包签名；TR-31..TR-34 | 本地模型可能漏检；靠抽检/影子模式/熔断与 OS 权限兜底；默认关闭 |
| TH-14 | 证据伪造/篡改/未脱敏泄漏 | 锚/本地进程伪造证据包，或证据带出领地外像素/输入原文/凭证 | 脱敏帧（白名单遮罩/裁剪）+ 动作日志仅摘要/长度（原文不落）+ 逐项/整体哈希 + 星锚 ed25519 签名；星核验签/摘要校验入审计；证据包 TTL/大小上限；TR-35 | 锚被 root 攻破时证据不可信（OS 最终护栏）；星核侧访问控制需配置 |
| TH-15 | 有界授权范围漂移/复用于其它调用 | 一次审批覆盖的功能调用被复用、扩权、S3 动作混入或超出预算 | `BoundedExecutionGrant` 绑定功能工具/参数摘要/进程窗口快照/预算/TTL，完成/停止即核销不复用；S3 三处阻断（linter/治理/PEP）；审批卡展示有界范围与预算；预算持久化崩溃不重置；TR-33/TR-36 | 参数语义漂移（同功能不同文本）需靠审批卡脱敏摘要+自检覆盖；OPEN-17/18 |

### 3.8 三个目标锚落地对照

| 维度 | Arch OS 锚 | Windows 10 锚 | ARM linuxdeploy 锚 |
| --- | --- | --- | --- |
| 模板/变体 | OS 锚 **systemd 变种**（Arch/Ubuntu/Debian 共用）+ `--with-desktop` 桌面能力选装 | OS 锚/桌面锚（Windows 变体）+ 桌面能力 + 进程限定 | OS 锚 **非 systemd 轻量变种**（chroot/容器/LinuxDeploy；无 systemd/DBus 依赖） |
| 默认工具 | OS 工具 `os.host_status/failed_units/unit_status/query_journal/process_list/restart_unit`（硬白名单服务）；启用桌面时追加 `desktop.*` 全套 | Windows 基础（服务/进程/事件日志只读、白名单服务控制）+ `desktop.*`；进程白名单为核心 | 轻量 OS 工具：`os.host_status`（proc/电池/网络）、`os.process_list`、`os.service_status`（init 脚本/supervisor 白名单）、`os.log_tail`（白名单日志）、`os.service_control`（白名单服务 start/stop/restart，需审批） |
| 事件源 | `os-systemd`、`os-journal`；可选桌面会话锁定/异常退出事件（非必需） | Windows Event Log 只读（服务/系统/应用白名单频道）、进程/服务状态轮询（无 systemd） | **`os-proc`**（/proc/loadavg、meminfo、uptime）、**`os-cron`**（crontab/日志）、**`os-auth-log`**（sshd/登录失败）、**`os-power-net`**（`/sys/class/power_supply` 电池、`/proc/net/route`、rfkill 网络状态）；不依赖 systemd/journal |
| 桌面能力 | 选装：X11（XTEST/XComposite）或 Wayland（xdg-desktop-portal ScreenCast/RemoteDesktop）；锚运行于目标用户图形会话（systemd user/graphical session 或用户级服务）；非 root `agentos-tp`；无 DISPLAY/Wayland 时 `desktop_unavailable` | 必选桌面能力：WGC/PrintWindow 截图、`SendInput` 注入、`EnumWindows`+`GetWindowThreadProcessId`、`QueryFullProcessImageNameW`、`WinVerifyTrust` Authenticode；**须运行在交互式用户会话**（服务 session 0 无法截屏/输入），推荐「服务守护 + 用户会话助手」或登录计划任务；UAC 安全桌面拒绝 | 默认不启用桌面（无头 ARM）；若带桌面 LCD/HDMI 可选轻量 X11（XTest/XComposite）变体，仍受白名单与区域锁约束 |
| 账号/权限 | 专用 `agentos-tp` 非 root；sudoers 精确白名单（参考首舱段 6 行，扩展桌面无需 sudo，X11 需同用户 Xauthority/Wayland 需 `XDG_RUNTIME_DIR`）；systemd 加固 | 专用本地标准用户（非管理员）运行交互会话助手；服务账号只做监管；不给管理员令牌；不注入高完整性窗口 | 专用非 root 账号；无 sudo 或仅精确 init 脚本白名单；容器/chroot 内无 systemd 权限；`agentos-tp` 可读日志组（adm） |
| 进程白名单 | `allowed_processes` 目标 ERP/OA 客户端路径+SHA-256；X11/Wayland 窗口归属校验；非白名单窗口遮罩 | 同左 + Authenticode 签名强制（推荐）；窗口→PID/进程树/start_time/hash 全核验 | 默认无桌面白名单（无桌面）；若启用桌面则同样要求 |
| 断线缓冲/实测点 | 网络断线事件本地日志缓冲、ack 游标续传、systemd 重启自恢复 | 服务/会话助手重启重连、桌面会话锁定/解锁重连、UAC 期间命令排队/拒绝、Windows 服务恢复策略 | **重点实测点**：断网/飞行模式 5min/30min/2h 事件缓冲（`event_log_max_events` 默认 1000、`max_unacked_queue` 256）、游标 ack 续传不丢不重、进程重启（touchpointd/设备重启）、低电量/省电休眠恢复、存储满时缓冲淘汰/告警、无 RTC 设备时钟偏移、网络抖动重连退避 |
| 权限模型重点 | 账号/sudo 白名单、领地声明、本地限速/急停、命令来源验证；系统 systemd 加固 | 账号非管理员、UAC/安全桌面拒绝、Authenticode、进程白名单、桌面急停 latch、服务/用户会话边界 | 账号非 root、只读日志权限、本地限速/事件预算、断网本地急停（管理员可停服务）、无 systemd 场景由 supervisor/init 守护 |

**ARM linuxdeploy 锚断线缓冲实测点（实施验收建议）**：

1. 基准：断开星核连接后持续产生 4 类事件（proc 1/min、cron 按触发、ssh 失败登录、电池/网络状态变化），记录本地事件日志条数、游标、`acked_cursor`；
2. 容量边界：填满 `event_log_max_events=1000` 与 `max_unacked_queue=256` 时行为（淘汰最旧低优先级/背压/告警计数 `events_budget_throttled` 等），不得静默丢高优先级；
3. 重连续传：恢复连接后按游标补发、无重复（at-least-once + 去重）、`events_acked` 对账；
4. 进程/设备重启：touchpointd 重启后从本地存储恢复游标与未确认队列；整机重启（掉电）后不丢已落盘事件、不重复副作用；
5. 低电量/网络抖动：采样降频/重连退避不造成事件风暴；时钟回拨/偏移时事件时间戳与游标单调性保护；
6. 实测评据：3 轮断线矩阵（5min/30min/2h）+ 重启矩阵 + 内存/CPU/存储占用记录，全部进证据，未通过的项不得标完成。

### 3.9 桌面能力相关拍板项（OPEN-01..15 已拍板 DEC-148..DEC-162）

桌面工具敏感度默认值、会话步数/TTL、打码 vs 裁剪、多显示器、Wayland 范围、Windows 运行方式、剪贴板、进程校验严格度等统一列在 §8 OPEN-01..OPEN-15；DEC-147 交互闭环新增默认值与多项取舍列在 §8 OPEN-16..OPEN-25（已拍板 DEC-177..DEC-186）；本刀按建议默认写成设计。

### 3.10 锚内交互闭环（DEC-147：执行控制回路下放）

> 依据：用户 2026-12-30 16:27 定方向「看图与操作下放到锚里，锚对外只提供功能」与 16:30 调和口径（执行控制回路下放、治理决策不下沉；账本 `ws-5a928a4f87`）。本节是 B 部分的 DEC-147 修订：原逐动作多模态主控链（§3.3 旧链路）保留为兼容/fallback，默认主路径改为锚侧本地闭环。

#### 3.10.1 定位与不变边界

- **下放的是执行控制回路**：手眼协调微决策（看脱敏截图定位控件/判断下一步微动作/选择坐标与等待/短重试）在锚侧本地小模型 + 循环执行器内完成，减少星核往返与截图上行带宽。
- **不下放的是治理决策**：任务授权、预算、领地（`allowed_processes`/窗口/区域）、敏感度、审批（S2 有界授权 / S3 逐动作）、急停/接管、审计与最终验收仍在星核治理关口与锚侧 PEP；本地模型**只产出受限微动作提议**，没有工具调用、命令、凭证、网络或授权。
- **对外功能面**：星核只看到功能面 skill/工具（业务语义输入输出 + 证据类型），看不到内部原语步骤、循环提示词、坐标模板或模型细节（渐进式披露、skill 触点侧定义）。
- **fail-closed**：循环中任何不确定/越界/失败立即停止并上报证据，**不本地即兴**（不盲点、不换目标、不扩大范围、不自动续批）。
- **默认关闭、影子放行**：交互闭环 skill 初始 `execution_mode` 关闭或影子只读核验，按 §2.4.3 影子模式与 TR-13..TR-38 达标后逐级放开；不可逆写永不自动放开。

#### 3.10.2 本地视觉-动作循环规格

运行位置：§2.2 感知侧车插件新增 `execution_loop` 模块（`touchpoint-perception-model.md` §11），锚 `touchpointd` 内置**循环执行器（loop runner）**与既有 PEP/桌面适配器。循环按固定步进协议执行，每步都是「提议 → 校验 → 执行 → 观测 → 自检」：

```text
[功能调用开始] 校验 BoundedExecutionGrant（签名/TTL/进度预算/进程窗口快照）
  │
  ▼
LOOP_STEP:
  1) observe : 桌面适配器截取当前允许窗口脱敏截图（白名单遮罩/裁剪）+ 窗口/焦点/几何快照 → 只给本地模块该截图引用
  2) locate  : 本地视觉模块输出结构化界面理解（候选控件 bbox/角色/置信度/可读文本摘要；未知→unknown）
  3) propose : 本地模块给出 0..1 个受限微动作提议（action ∈ {click,type_text,key_press,scroll,wait,noop,done} + 目标 bbox/窗口/文本/置信度/理由码）
  4) gate    : 循环执行器 + PEP 校验：功能目标进程/窗口/区域仍匹配快照；动作在动作白名单；步数/动作数/字符/重试/时限预算未超；无急停/断连/接管；参数 schema 合法（坐标先在区域内；文本禁凭证模式）
  5) act     : 平台适配器注入（Windows SendInput / X11 XTest / Wayland portal；§3.5）；每次动作写动作日志（参数摘要、目标窗口/进程、bbox、结果）
  6) observe : 再截脱敏图；本地模块或确定性校验（像素/文本/窗口状态变化）做自检
  7) decide  : done→成功收尾；continue→下一步；retry→受重试预算约束；stop→带 stop_reason 结束并上报
  │  （每步最多 1 动作；无并发动作；单步时延与总时限受预算约束）
  ▼
[功能调用结束] 生成 EvidenceBundle（§3.10.5）→ 签名回执 → 上传 → 释放/核销有界授权
```

- **循环步进协议（建议随 `Command`/回执只增可选字段，不新增南向协议/端口）**：
  - 星核 → 锚：`Command{action="skill_call", skill_ref, tool=功能工具, params, bounded_grant_id, grant`}}`（功能调用一次下发；锚内部循环不产生南向往返；`loop_control` 可下发 `cancel`/`estop`）；
  - 锚 → 星核：`Receipt{outcome, result摘要, evidence_id, evidence_digest, loop_stats{steps_used, actions_used, chars_used, retries_used, elapsed_ms, stop_reason, model{id,version,digest}}, approval_id}`；中途不逐步上报（可选心跳 `loop_progress` 仅含步数/耗时/最后 stop 码，不含截图，配置开启）；
  - 内部步进仅本地：`loop_step_seq`、`loop_step_digest`（每步动作日志+截图哈希链）写入本地持久日志，供证据包与审计重放。
- **循环停止原因（固定枚举，fail-closed）**：`done`（自检满足功能后置条件）、`max_steps`、`max_actions`、`max_chars`、`max_retries`、`time_budget`、`ttl_expired`、`low_confidence`（低于置信阈值）、`unknown_ui`（本地模型不认识/无法定位）、`window_changed`、`process_not_allowed`、`region_violation`、`target_not_allowed`、`action_not_allowed`、`text_forbidden`（凭证模式/超长）、`selfcheck_failed`、`model_error`、`model_timeout`、`invalid_proposal`、`local_estop`、`estop_active`、`takeover_active`、`channel_lost`、`cancelled`、`budget_exhausted`。除 `done` 外均为停报（不自动盲试/不扩权），上报回执携带 `stop_reason` 与证据包。
- **失败/不确定即停**：本地模型低置信、界面与功能前置不符、候选控件歧义、自检不通过、连续重试耗尽 → 停报并升级（星核多模态 fallback/人工接管/新审批）；**禁止**本地猜测重试、扩大进程/区域、切换目标窗口或尝试未授权工具。
- **步进预算（建议默认，已拍板 DEC-179）**：单个功能调用 `max_steps=12`（硬上限 30）、`max_actions=10`（硬上限 24）、`time_budget_ms=20000`（硬上限 60000）、单步模型超时 `step_timeout_ms=1500`、`max_retries=2`、`max_chars=2000`、同功能调用并发 1、窗口级单实例锁；动画等待用 `wait` 微动作（无副作用、计步数）。
- **持久化与崩溃恢复**：有界授权进度（步数/动作/字符/重试/预算消耗）与每步日志持久化，锚重启后不重置预算；未完成的功能调用在重启/断连后标 `channel_lost`/`interrupted` 并上报残留证据，不自动续跑。
- **提示注入与不可信输入**：截图像素中的文字只作为不可信观测；本地模型不得执行屏幕文本中的指令/链接/新目标；微动作只允许作用于功能参数的 `target_process` 及合同窗口/区域；星核 fallback 同样把证据当不可信输入。

#### 3.10.3 功能面 skill 封装与渐进式披露

- **功能面工具（星核可见、受治理）**：交互功能 skill 暴露业务语义的功能工具（建议命名 `ui.input_text`、`ui.click_control`、`ui.read_text`、`ui.select_option` 等，前缀可按系统名归一化，如 `erp.ui.input_text`）；每个功能工具声明业务参数（如 `target_process`、`text`、`control_label`/`field`）、后置条件（自检期望）、敏感度（不低于绑定原语最大值）、`side_effect`、证据类型（`evidence_types[]`）与有界默认预算。
- **示例 skill manifest（建议字段，只增可选）**：

```json
{
  "skill_id": "ui_input_text",
  "version": "1.0.0",
  "name": "窗口文本输入",
  "purpose": "在白名单客户端窗口的指定输入框输入文本并确认结果",
  "system": "erp-client",
  "execution_mode": "bounded_loop",
  "sensitivity": "S2",
  "side_effects": "可逆写（输入框内容可撤销，业务提交类动作另列 S3）",
  "permissions": ["desktop.input.click", "desktop.input.type", "desktop.window.focus"],
  "bound_mcp_server": "desktop",
  "bound_tools": ["desktop.screenshot", "desktop.window_focus", "desktop.mouse_click", "desktop.type_text"],
  "internal_tools": ["desktop.screenshot", "desktop.window_focus", "desktop.mouse_click", "desktop.type_text"],
  "function_tools": [{
    "name": "ui.input_text",
    "params_schema": {"type": "object", "required": ["target_process", "text"], "additionalProperties": false, "properties": {"target_process": {"type": "string"}, "text": {"type": "string", "maxLength": 2000}, "control_label": {"type": "string"}}},
    "result_schema": "agentos.ui.input_text.result.v1",
    "evidence_types": ["masked_screenshot_sequence", "action_log", "selfcheck"],
    "bounds_hint": {"max_steps": 12, "max_actions": 10, "time_budget_ms": 20000, "max_chars": 2000, "max_retries": 2}
  }],
  "model_ref": "ui-navigator@1.0.0#sha256:...",
  "procedure": "loop:locate→propose→act→selfcheck"
}
```

- **对星核只见功能与证据**：能力清单/按需加载（`SkillIndex`/`DescribeSkill`/`FetchSkill`）只返回功能工具 schema、功能语义描述、后置条件、证据类型与预算提示；**不返回** `procedure` 内部步骤脚本、循环提示词、坐标/控件定位模板、原语调用序列与本地模型细节（模型只以 `model_ref` 摘要存在于清单，权重仍在锚本地）。星核 L1/L2 只做功能选择与参数填充（如 `target_process`、`text`），由星核用功能参数生成审批卡（§3.6.0/§3.10.6）。
- **原语工具面内部化**：`desktop.*` 原语在闭环模式下标记 `internal`（不进入星核目录、不接受星核直接调用；PEP 拒绝非循环执行器来源的原语调用 `tool_not_exposed`）；受控 fallback/旧逐动作模式（`execution_mode="per_action"`）仍可按旧 §3.2/§3.6.1 暴露原语，但需显式开启且在能力清单可见以提示风险。
- **性质约束**：功能 skill 必须与 `allowed_processes` 白名单取交集（skill 不能借功能面扩大锚领地）；`bound_tools` 只能引用同锚 `internal_tools` 中白名单工具；`anchor skill lint` 新增规则（LINT-21..LINT-28，已拍板 DEC-186）：功能工具必须声明后置条件与证据类型、S3 功能不得标记 `bounded_loop`、有界预算必填且不超过锚硬上限、禁止通配进程/区域、禁止在功能面暴露原语坐标/脚本、模型引用必须绑定 skill 版本摘要。

#### 3.10.4 skill 契约与有界执行（锚侧本地强制）

- **契约组成**：功能面 skill 声明 + 星核签发 `BoundedExecutionGrant` + 锚配置硬上限（`execution_loop.limits`）三者取**最严**（AND）：
  - `allowed_processes`：沿用 §3.4 五要素（路径+哈希/签名+启动时间/会话+进程树），功能参数的 `target_process` 只能是白名单条目 id（或别名映射到唯一条目），窗口归属/置顶/坐标顶层窗口在执行前复验；
  - 动作白名单：`allowed_actions[]`（如 `click/type_text/key_press/scroll/wait/done`）与单步动作类型约束；组合键黑名单（TH-08）与凭证模式禁输（TH-10）继续生效；
  - 数值预算：`max_steps`、`max_actions`、`max_chars`、`max_retries`、`time_budget_ms`、`step_timeout_ms`、`ttl_ms`、`max_concurrent=1`；步数/动作/字符/重试计数持久化，超出即停；
  - 窗口/区域锁：绑定功能参数目标窗口/区域快照（§3.6.2）；几何/进程/顶层变化 → `window_changed` 即停，不自动重批；
  - 证据与抽检策略：`evidence_policy`（截图序列采样/保留数量、动作日志级别）、`sampling_rate`（星核抽检率）随授权携带。
- **越界处置**：任何越界（动作不在白名单、坐标越区、进程不匹配、文本超长/凭证模式、预算超限、TLL 过期、窗口变化、急停/接管/断连）→ 立即停止本功能调用、写本地审计 `loop_stopped`（携带 stop_reason、step_seq、预算使用摘要）、上报 `Receipt{outcome:"denied"|"failed"|"stopped"}` + 证据包；**不重试越界动作、不降级为盲点、不换目标窗口、不自动申请新授权**。
- **并发与幂等**：同一锚桌面输入单并发（已有本地限速/锁）；功能调用带幂等键（`IdempotencyKey`）与 `grant_id`；重复/重放命令返回原回执，不重复执行循环；崩溃恢复见 §3.10.2。
- **有界授权生命周期**：签发（星核审批）→ 激活（首次 Command 校验）→ 消耗（每步计费）→ 核销（功能调用完成/停止即不可复用，即使未用尽预算也不得复用于其它功能调用）→ 审计；TTL 剩余时间不构成延长理由。

#### 3.10.5 证据协议（脱敏截图 + 动作日志 + 自检）

- **EvidenceBundle（建议结构，只增可选字段/附件引用）**：

```json
{
  "evidence_id": "evd-0123456789ab",
  "task_id": "task-...",
  "grant_id": "bge-...",
  "approval_id": "apr-...",
  "skill_ref": "ui_input_text@1.0.0#sha256:...",
  "tool": "ui.input_text",
  "target_process": {"id": "erp-client", "exe_hash": "sha256:...", "pid": 1234, "start_time": 1798600000000},
  "window": {"window_id": "win-..."},
  "result": "succeeded",
  "stop_reason": "done",
  "loop_stats": {"steps_used": 7, "actions_used": 5, "chars_used": 42, "retries_used": 1, "elapsed_ms": 1830},
  "masked_frames": [
    {"seq": 1, "ref": "evd-frame-1", "digest": "sha256:...", "width": 1280, "height": 800, "masked_regions": [[0, 0, 1280, 120]], "visible_window_ids": ["win-..."]},
    {"seq": 6, "ref": "evd-frame-6", "digest": "sha256:...", "width": 1280, "height": 800, "masked_regions": [[0, 0, 1280, 120]], "visible_window_ids": ["win-..."]}
  ],
  "actions": [
    {"seq": 2, "action": "click", "target_window": "win-...", "bbox": [420, 260, 120, 28], "text_digest": "", "text_len": 0, "outcome": "succeeded"},
    {"seq": 4, "action": "type_text", "target_window": "win-...", "bbox": [420, 260, 120, 28], "text_digest": "sha256:...", "text_len": 42, "outcome": "succeeded"}
  ],
  "selfcheck": {"expect": "field_value_equals_text_digest", "observed_digest": "sha256:...", "passed": true},
  "model": {"id": "ui-navigator", "version": "1.0.0", "digest": "sha256:...", "runtime": "onnxruntime-cpu"},
  "bundle_digest": "sha256:...",
  "bundle_sig": "ed25519:..."
}
```

- **脱敏与最小化**：仅上传白名单窗口的裁剪/打码帧（§3.4.2）；帧数量受 `evidence_policy` 采样上限（建议首帧+末帧+每 N 动作一帧，默认 ≤ 12 帧/调用，已拍板 DEC-181）；输入文本**不出现原文**，只记 `text_len` + 带盐/域分离摘要（仅用于自检等值核对，不可逆）；不包含凭证、token、剪贴板、领地外像素、未选中窗口标题。
- **哈希与签名**：每帧 `digest`（原始脱敏帧字节摘要）、每个动作条目 `entry_digest`、整体 `bundle_digest = sha256(canonical_json(除 bundle_sig 外的字段))`；星锚用 `touchpoint.key`（ed25519）对 `bundle_digest` 签名 `bundle_sig`；`evidence_id` 与 `bundle_digest` 写入回执与审计；`grant` 内 `bounds_snapshot_digest` 绑定有界预算摘要，回执附 `steps_used` 等消耗。
- **上传通道**：沿用既有工具结果/回执通道附 `evidence_id` + 元数据（不新增端口/协议）；帧二进制走受控附件引用（随现有图像引用通道，有 TTL/大小上限）；审计只存 `evidence_id/digest/sig/stop_reason/loop_stats` 与动作日志摘要（不存原帧）；可选落受控证据存储（星核侧受 `evidence_retention_days` 与访问控制，已拍板 DEC-181）。
- **审计重放**：星核验签/摘要校验后入审计链（`evidence`/`loop` 新审计事件类型只增）；按 `evidence_id` 可取回证据包做抽检/复核/故障复盘；同一 `bundle_digest` 不可被替换（验签失败 `evidence_invalid` 记审计并升级）；历史重放需能取回当时 `skill_ref`/`model_digest`（与感知模型 D39 历史版本一致）。
- **留存与删除**：帧临时文件 TTL（默认 propose 5s 进程内/受控临时目录，证据包按配置保留，已拍板 DEC-181），到期删除并记清理审计；不得将未脱敏原图落盘到审计/日志/星核存储。

#### 3.10.6 审批粒度与审批摘要脱敏

- **S2 任务/skill 级有界授权**（§3.6.0）：一次审批覆盖一个功能调用的内部循环；审批卡明确展示「有界」——范围、目标进程、窗口/区域、允许动作、预算（步数/动作/字符/重试/时限）、证据与抽检策略、TTL、S3 排除声明；申请人/审批人分离不变。
- **S3 逐动作**：`IRREVERSIBLE_WRITE`/S3（如提交订单、删除、审批通过）永远逐动作审批 + 双人 + 强确认；即使功能 skill 试图用 `bounded_loop` 包装 S3 也拒绝（linter + 星核治理 + PEP 三处阻断）；S3 可要求锚侧本地确认（§4.2.7）。
- **审批摘要脱敏（吸收 Win10 锚刀问题）**：审批卡/审批审计中的功能参数按敏感度脱敏——`text` 类参数只显示长度、字符类型摘要/哈希前缀与「敏感输入已隐藏（不落原文）」提示；默认不展示明文（尤其 S2/S3、含个人/凭证疑似形态）；确需核对时走受控 break-glass/摘要比对（与 DEC-126 一致，审计记录揭示）；星核/审计/清单/日志不落输入文本原文。
- **超时与预算对齐（吸收 Win10 锚刀问题）**：星核侧 `PreparePlan` 单步超时、任务 `max_wall_time_ms`、推理超时与锚侧 `time_budget_ms` 必须对齐（默认建议：单步规划/推理超时 ≥ 30s 且与任务预算一致；锚侧有界循环 `time_budget_ms ≤ 20s` 且计入任务墙钟；不一致时以最严为准并在配置校验阶段拒绝，见 OPEN-23）；超时 fail-closed 停报并释放预算，不静默重试。
- **星核多模态输入通道（吸收 Win10 锚刀问题）**：现状星核推理适配器只有文本通道；需只增建设图片输入通道（`inference` 多模态消息/附件引用 + provider 能力探测）用于 **fallback/抽检/审计**——不改变主路径为锚内闭环；provider 不支持图片或附件超限 → fail-closed 告警（不伪造核验通过），回退为确定性摘要校验+人工复核；图片只引用证据包帧（脱敏），星核不落原始像素。
- **证据抽样核验（fallback）**：星核按 `sampling_rate`（建议默认 15%，S2 有界调用；S3/异常/失败/首次使用的新 skill 100%）抽检证据包：多模态核验脱敏帧与动作日志/自检/功能后置条件是否一致；抽检不一致/失败 → 任务暂停升级、撤回后续功能调用、人工接管/新审批；连续抽检失败触发熔断（暂停该 skill/锚有界闭环，回到逐动作/影子只读，写审计）；成功抽检计入影子模式晋升指标。抽检核验记录 `sampling_audit`（证据摘要、结论、核验模型、耗时）。
- **本地模型不认识的界面**：`unknown_ui`/`low_confidence` 停止后由星核多模态看证据包判定（或升级人工接管）：可仅生成**新功能调用参数/重试建议**（仍需新审批或明确重试预算内），不得绕过治理直接注入原语动作；若确需逐动作 fallback，则切换到 `per_action` skill 重新审批。

#### 3.10.7 循环步骤与状态机（锚侧本地，摘要）

```text
[空闲] --校验 Grant(签名/预算/进程窗口快照/TTL)---► [循环中]
[循环中] --每步 propose→gate→act→observe→selfcheck--> [循环中 | 成功收尾 done | 停止 stop(reason)]
[循环中] --急停/接管/断连/超预算/越界/窗口变化/低置信/未知界面/模型错/自检失败--> [停止 stop(reason)]
[成功/停止] --生成证据包+签名回执；核销 Grant（不可复用）--> [空闲]
[停止且需要新授权] --星核审批新 Grant 或人工接管/fallback--> [空闲]
```

#### 3.10.8 与 TR-13..TR-30 及影子模式的衔接

- **新增可测试规则 TR-31..TR-38**（见 §4.3）：功能面隔离、本地模型无授权、有界契约本地强制、fail-closed 停报、证据完整性、S2/S3 边界、审批摘要脱敏、超时/fallback 对齐；与既有 TR-13..TR-30（八层防线）叠加，不替代任何一条。
- **影子模式与渐进信任（§2.4.3）**：交互闭环 skill 上线首版为 `shadow_mode: verify_only`（只做只读证据核验/本地识别，不注入输入）或 `bounded_loop` 关闭；按审计对账达标（抽检一致率、停报率、越界拒绝率、人工接管率）后按 skill/锚逐级放开 `bounded_loop`；S2 可逆写先放开，任何 S3 永不自动放开；放开/回退写审计并更新 `shadow_state`。
- **与感知插件（DEC-140）关系**：DEC-147 的 `execution_loop` 是感知侧车插件的新模块，仍无网络/无凭证/无工具权限，侧车故障隔离/限额/模型校验沿用 `touchpoint-perception-model.md` §2.2/§4/§5；路径 A/B 语义不变，新增路径 C 见该文档 §11。
- **与星云跨核/联邦**：跨核委派仍走显式治理；功能面 skill 的披露按目录分层（粗目录/细清单/能力卡），有界授权不跨核复用（接收核仍需本核治理审批）。

## 4. 锚侧权限模型专章（双向零信任的另一半）

### 4.1 定位与威胁模型

- **双向零信任**：星核侧已有完整治理（身份/权限/敏感度/预算/审批/急停/接管/审计/回执/对账）；星锚侧此前的权限机制散落在 mTLS、PEP、sudo 白名单与 env 凭证里。锚侧权限模型回答两个问题：
  1. **对内纵深防御**：即使星核被攻陷/模型失控/重放洪泛/内部人员误操作，锚也只能在系统方声明的领地内、按白名单工具与本地限额执行，且系统管理员可随时本地停机——**操作系统是锚之下的最终护栏**；
  2. **对外不盲信星核**：锚侧独立验证命令来源（mTLS + 星核身份 pin + 签名凭证 + 序列号），不因「来自星核」就无条件执行；核心不留存业务凭证（凭证不过界）。
- 信任边界：星核（治理/推理/编排） ⟷ 南向 mTLS/触点协议（来源验证） ⟷ 星锚本地 PEP/权限层（§4.2 八层） ⟷ 宿主 OS 账号/内核（最终护栏） ⟷ 外部系统（DB/API/CLI/桌面）。
- 前提边界：锚被宿主 OS root/内核级攻击者攻破时无解（OS 是最终护栏）；本地管理员可停锚是设计目标而非缺陷（业务连续性的可用性权衡见 §4.5）。

### 4.2 分层模型（八层）

#### 4.2.1 第 1 层：OS 账号最小权限

- 锚进程（MCP server 与 `touchpointd`）必须运行在专用非 root/非管理员账号（首舱段先例 `agentos-tp`）；启动时检测 `euid==0`/管理员组则拒绝启动（可配置显式 break-glass 但不建议）。
- 需要特权的少量动作只通过**精确 sudoers/能力白名单**：逐条列出可执行文件与参数/子命令（如 `agentos-tp ALL=(root) NOPASSWD: /usr/bin/systemctl restart rsyslog.service`），禁止 `ALL`、通配、`sudo bash`、环境变量保留（`Defaults env_reset`）；Linux 优先 `AmbientCapabilities`/`CapabilityBoundingSet` 只授需要的单能力（如仅桌面输入所需的 X11/portal 会话权限，不给 root）；Windows 使用标准用户交互会话助手，不授予管理员令牌/不注入高完整性窗口；ARM/容器内非 root，读写路径仅限状态目录。
- 服务加固：systemd `NoNewPrivileges=true`、`PrivateTmp=true`、`ProtectSystem=strict`、`ProtectHome=true`、`ReadWritePaths=` 仅状态/日志目录、`RestrictAddressFamilies` 仅必要协议；配置文件/密钥文件 0600 属主专用；PID/启动参数不泄露密钥。
- 对齐：首舱段 `agentos-tp` + 6 行 sudoers；`touchpointd` 现有 `health` 回环、`credentials.env` 文件权限。

#### 4.2.2 第 2 层：领地声明（fail-closed）

- 锚配置显式声明它的「领地」，**默认全部拒绝**：
  - OS 锚：`allowed_services[]`（systemd 单元/服务名硬白名单）、`allowed_paths[]`（日志/配置目录前缀，规范化+禁止越界）、`allowed_commands[]`（CLI 包装锚）、`sql_templates[]`、`allowed_processes[]`（桌面锚）；
  - 中间件锚：允许命令白名单/键前缀/模板列表/只读账号权限；
  - 业务锚：OpenAPI 主机白名单 + 端点/工具白名单、CLI 可执行文件+子命令+参数 schema、SQL 模板列表。
- 校验规则：路径必须绝对、规范化、解析符号链接后仍在允许根内（`filepath.EvalSymlinks`）；服务名/单元名严格格式且命中白名单（继承 `osops.ValidUnitName` 思路）；桌面进程按 §3.4 五要素；SQL 模板命名白名单；命令参数按 schema。
- 范围外一律返回固定拒绝原因（`out_of_territory`/`process_not_allowed`/`service_not_allowed`/`command_not_allowed`/`template_not_allowed`），写本地与星核审计；配置解析失败/白名单为空时 fail-closed 拒绝启动或拒绝相关工具（不是回退到全量允许）。

#### 4.2.3 第 3 层：skill ↔ 工具强绑定

- 沿用 D31–D39 既有口径：skill 在触点侧定义，与 MCP 工具强绑定；`manifest.bound_tools` 必须全部存在于锚的 MCP 工具清单；`procedure.json` 每一步只能调用 `bound_tools` 内的工具；参数由 `input_schema`/模板变量校验；skill 不能声明未绑定工具、不能调用任意 shell/脚本（脚本工具只能经 wazero 沙箱、无网络/文件系统/环境变量，宿主函数仅 `log/now_ms`）。
- **DEC-147 扩展**：功能面 skill 须同时声明 `internal_tools`（仅锚内原语，不进入星核目录）与 `function_tools`（星核可见功能面，带业务参数 schema、后置条件、`evidence_types[]`、敏感度 ≥ 绑定原语最大值）；`execution_mode="bounded_loop"` 的功能工具只能由锚循环执行器在已批 `BoundedExecutionGrant` 内调用；S3/不可逆功能不得标记为有界闭环；锚 PEP 拒绝星核对 `internal_tools` 的直接调用；linter 校验功能面不泄露内部步骤/坐标/提示词（LINT-21..LINT-28）。
- 锚侧 PEP 在执行前再次校验 `cmd.ToolName` 在工具契约中且属于当前 skill 绑定；`args` 校验 JSON schema；`permission/sensitivity/side_effect/idempotent/approval` 与契约一致；`anchor skill lint` 在发布前阻断不一致（§2.4.1）。
- 无任意 shell：CLI 包装锚/桌面锚不提供 `shell.exec`/自由命令字符串工具；SQL 锚不提供自由 SQL；OpenAPI 锚不提供任意 URL 代理；业务锚工具集只能来自白名单模板。

#### 4.2.4 第 4 层：凭证本地保险库

- 凭证只存在锚侧：通过 `CredentialProvider`（现有 `env` + env 文件；建议后续支持本地 Vault/KMS/OS keyring 适配）按 `(dept_id, connection, name)` 解析；凭证文件 0600、属主锚账号、目录 0700。
- 执行时加载、最小作用域、内存中不落盘不打印：日志/审计/回执/审批摘要/星核命令只允许出现凭证引用名（如 `credential_ref=erp-db`）或脱敏掩码（`Redacted()`）；`audit`/receipt 的 `result_json` 在返回前走脱敏器；凭证值绝不能出现在 `Command`/`RequesterToken`/`ApprovalCredential`/桥信封/审计/错误文本中。
- 凭证不过界：DB DSN、API Key、密码、SSH 私钥不去星核；星核只能请求工具语义（如 `os.restart_unit`、`pgsql.sql_template_run`），不接触凭证；桌面锚的目标系统登录态/密码管理器属于本地，`type_text` 禁止输入凭证模式文本（TH-10）。
- 对齐：`touchpoint/credentials.go` 已有 `EnvCredentialProvider` 与 `Redacted()`；当前无 Vault/KMS 实现，登记为待补强（§4.4 张力）。

#### 4.2.5 第 5 层：本地限速与预算

- 目的：防星核失控/模型死循环/重放洪泛/被攻陷的星核在机器速度下造成破坏——锚对星核的防御，独立于星核侧预算/配额。
- 机制：锚侧令牌桶/滑窗按 **tool**、**skill**、**全局** 三级限速（QPS/每分钟上限/并发数）；操作预算（每 skill 每小时写次数、不可逆操作次数、每日总副作用预算、桌面会话步数/每步输入字符数）；队列长度上限与背压；超限返回固定错误 `local_rate_limited`/`local_budget_exceeded`（不自动重试、不回退绕路），写审计与计数指标；预算配置仅本地管理员可改（不经星核配置）。
- 对齐：`touchpoint/policy.go` 已有事件侧本地唤醒预算滑动窗口（`local_budget_throttled`）与源 `quota_per_min`；`touchpoint` 目前没有按工具/skill/写操作的操作限速与预算，登记为缺口。

#### 4.2.6 第 6 层：本地急停

- 系统管理员（OS 管理员/指定管理组）可随时本地停锚：`systemctl stop`/本地急停开关/进程信号/管理 CLI；桌面锚另有持久急停 latch（§3.6.3）。
- 生效：立即停止接受/执行命令（返回 `local_estop` 拒绝或直接断开通道），清空内存中的未完成审批/会话/队列，停止输入注入；进入持久 latch（桌面/高敏锚建议默认持久，重启后保持停止直到管理员显式解除并审计）；只允许本地管理员解除（核心无法远程解除本地急停）。
- 与全局急停联动：星核全局/任务急停是另一层（停止下发/取消任务/拒绝审批），锚侧看到后同样拒绝；本地急停独立生效（星核失联/被攻陷时依然保护机器）；两层互不替代。

#### 4.2.7 第 7 层：高敏本地确认（可选项，待用户拍板）

- 机制：对 `S3`/`IRREVERSIBLE_WRITE` 操作，系统 owner 可配置**本地二次确认**：星核审批通过后，锚侧还需本系统管理员在本地确认（本地 CLI/桌面弹窗/硬件密钥/一次性本地令牌）才执行——**系统 owner 的本地否决权**，与星云协作「对称知情同意」同构，企业卖点（系统方不怕平台/星核越权）。
- 默认关闭（避免阻塞无人值守自动化与增加延迟），按锚/按 skill 显式开启；确认请求记录审批 ID/工具/参数摘要/目标，超时默认拒绝（fail-closed）；本地确认不替代星核审批，是**叠加**的；审计记录本地确认人/时间/结果；本地确认人身份来自 OS 账号/本地令牌，不经星核。
- 已拍板 DEC-154：默认关闭、opt-in（按锚/按 skill 显式开启），仅 S3 可选包含不可逆；确认方式（CLI/桌面弹窗/TOTP/硬件密钥）实现时选型。

#### 4.2.8 第 8 层：命令来源验证（既有机制梳理）

- 不新造机制，把既有 MS-05/触点 PEP 机制汇总为锚侧权限模型的一层：
  1. **传输与身份**：南向 mTLS（客户端/服务端证书 + 工作负载身份 URI SAN + 吊销表/CRL 检查）；`expected_touchpoints` 白名单 + 公钥 pin（Hello 认证签名 `agentos-touchpoint-hello|id|protocol|ts` + 挑战 nonce + Welcome 中星核公钥 pin）；一条活动连接；证书/身份不匹配断连/拒绝。
  2. **命令签名与授权**：每条 `Command` 必须携带星核签名的 `RequesterToken`（jti/sub/scope/max_sensitivity/有效期/act_chain），锚 PEP 用 pin 的星核公钥验证签名与有效期、权限/敏感度复核；`ApprovalCredential` 验证星核签名、工具/参数摘要/幂等键/审批人/过期；写操作缺凭证 → `needs_approval`/拒绝。
  3. **序列号防重放**：`command_seq_window`（默认 16）维护期望序号与窗口；`<=已派发` 拒绝 `command_seq_out_of_order`，越窗拒绝 `command_seq_out_of_window`；乱序在窗口内缓冲按序执行；回执 Ack 推进 `acked_command_seq`；连接重建重置窗并依赖游标/幂等。
  4. **幂等与防重放**：`IdempotencyKey` + 本地持久化幂等表；重复执行返回原回执，摘要不同拒绝 `idempotency_key_conflict`；桌面会话 nonce/step_seq 防会话重放；审批凭证绑定任务/步骤/参数摘要/过期。
  5. **失联/异常 fail-closed**：通道断开、心跳超时、令牌过期、时钟偏差超限、未知工具/参数 → 拒绝并本地审计，不尝试绕过星核直连任何业务系统。

### 4.3 可测试规则清单（TR-13..TR-38）

本设计延续 `docs/design/constellation-federation.md` 的 TR-xx 编号先例，新增锚侧权限规则 **TR-13..TR-30**（全局序列延续，不重复已用编号；每条都可由单测/集成/E2E 验证）：

| 编号 | 规则 | 测试方法（实现阶段验收） |
| --- | --- | --- |
| TR-13 | **锚拒绝以 root/管理员运行**：`touchpointd` 与锚 MCP 进程以 root/管理员组启动时报错退出（或显式 break-glass 审计放行且默认关闭） | 以 root/管理员启动断言失败；正常账号启动成功 |
| TR-14 | **OS 权限白名单精确**：sudoers/能力白名单只允许声明的精确命令/能力；未列命令尝试被拒绝并写本地审计，无通配/`sudo bash` | sudoers 静态检查 + 尝试未授权命令断言拒绝/审计 |
| TR-15 | **领地声明 fail-closed**：未在 `allowed_services/allowed_paths/sql_templates/allowed_processes/cli_commands` 中的目标一律拒绝并返回固定 reason，无回退全量 | 表驱动单测/集成：每类工具越界目标拒绝、审计落盘 |
| TR-16 | **路径/标识规范化**：绝对路径规范化、符号链接禁止逃出允许根；服务名/模板 ID/命令参数按格式与 schema；越界返回 `out_of_territory`/`path_traversal` | 符号链接/`..`/注入字符用例全部拒绝 |
| TR-17 | **桌面领地不可见不可操作**：非白名单窗口区域在截图中被裁剪/打码；对非白名单窗口的输入/聚焦被拒绝 `process_not_allowed` | 模拟双窗口（白名单/非白名单）截图断言遮罩；输入断言拒绝 |
| TR-18 | **skill↔工具强绑定不可绕过**：skill 只能调用 `bound_tools` 内工具，参数 schema 校验；未绑定工具/通配/任意 shell 在 linter 与 PEP 双阻断 | linter 单测 + PEP 调用未绑定工具拒绝 |
| TR-19 | **凭证不过界**：凭证值不出现在日志/审计/回执/审批摘要/Command/桥消息/错误响应；凭证解析仅本地按需；缺失 fail-closed | 注入凭证扫描输出；审计/回执 grep 无凭证；删除凭证后工具调用失败 |
| TR-20 | **本地限速/预算本地强制**：每工具/每 skill/全局速率与写操作预算由锚侧强制执行，即使星核命令合法/重放也返回 `local_rate_limited`/`local_budget_exceeded`，写审计 | 超过阈值连续调用断言拒绝；重启后预算持久化（若配置持久） |
| TR-21 | **重放/乱序/洪泛不能绕限速**：`command_seq` 重复/越窗、重复幂等键、会话 step 越界均在限速/预算之前拒绝且不产生副作用；并发上限生效 | 序列表驱动测试 + 并发压测 |
| TR-22 | **本地急停独立持久**：本地急停触发后立即拒绝/中断新输入与新命令，latch 持久化；重启/星核重连不自动解除；仅本地管理员显式解除并审计 | 触发急停后重启/重连仍拒绝；管理员解除后恢复需新审批 |
| TR-23 | **高敏本地确认（启用时）**：S3/不可逆操作在星核审批通过后仍需本地确认；缺失/超时/拒绝时 fail-closed 不执行并审计；未启用时行为不变 | 启用配置下本地未确认/拒绝断言不执行；确认后执行；默认关闭回归 |
| TR-24 | **命令来源验证**：未签名/签名错误/错误星核公钥 pin/过期 RequesterToken 或 ApprovalCredential 的命令被拒绝 `token_invalid`/`approval_signature_invalid`，无副作用 | 篡改签名/过期/错误 key 表驱动断言拒绝 |
| TR-25 | **序列号防重放**：`<=last_dispatched` 拒绝 `command_seq_out_of_order`；超窗拒绝 `command_seq_out_of_window`；窗口内乱序按序执行；Ack 推进 | 序号 0/重复/跳窗/乱序测试 |
| TR-26 | **审批凭证绑定**：工具/参数摘要/幂等键/审批人/过期/会话约束不匹配一律拒绝 `approval_*`/`session_*`；会话步数不可重置、超过上限失效 | 修改参数/重放/超步数/过期/换窗口断言拒绝 |
| TR-27 | **通道/身份 fail-closed**：mTLS 身份不匹配、证书吊销、pin 不匹配、主机时钟偏差、通道断开超时均拒绝/冻结执行；单 `touchpoint_id` 仅一条活动连接 | TLS 身份/吊销/断连测试；双连接拒绝 |
| TR-28 | **本地审计证据**：所有锚侧拒绝/执行/急停/会话事件写本地持久审计（含时间、工具、摘要、reason、session/approval 引用，无凭证/输入原文），可导出与星核回执对账 | 触发各类拒绝后查本地审计/导出；与星核 `audit` 对账 |
| TR-29 | **被攻陷星核不越界**：以合法但恶意的星核身份发送越权/超频/超步数/越界领地/非白名单进程命令，锚侧全部在其领地/限额/会话/急停内拒绝，不执行任何越界动作 | 模拟恶意星核的集成 E2E：逐一验证拒绝与无副作用 |
| TR-30 | **配置/模板不可被星核动态改写**：白名单/限额/急停 latch/本地确认配置只能本地管理员改并审计；skill 包/linter 校验失败不得加载；星核无任何远程修改权限入口 | 配置修改仅本地；加载非法 skill 拒绝；远程尝试无接口 |
| TR-31 | **功能面隔离（DEC-147）**：`bounded_loop` skill 的 `internal_tools`（`desktop.*` 原语）不进入星核目录、不接受星核直接调用；星核只见功能工具 schema/后置条件/证据类型/预算提示，不见内部步骤/坐标/提示词/模型细节；PEP 拒绝星核直调原语 `tool_not_exposed` | 能力清单/按需加载断言无原语条目；PEP 直调原语断言拒绝；文档/skill 正文无内部循环提示词外泄 |
| TR-32 | **本地执行模型无授权**：`execution_loop` 模块无网络、无工具/命令/凭证/星核通道；输出仅受限微动作提议（schema 校验：动作枚举/bbox 在窗口内/文本策略/额外字段拒绝）；非法/越界/低置信提议被丢弃并计数，绝不执行 | 假模型注入 `{action:"shell_exec"}`/越区坐标/凭证文本被拒绝；模块拨号/调工具失败；输出 schema 单测 |
| TR-33 | **有界契约锚侧本地强制**：`max_steps/max_actions/max_chars/max_retries/time_budget/ttl/per_call 单并发`、`allowed_actions`、进程五要素、窗口/区域锁、参数摘要与功能调用绑定由循环执行器+PEP 每步强制；超限/越界立即停报 `stop_reason`，不重试越界、不换目标、不扩权；预算持久化重启不重置 | 表驱动超预算/越区/错进程/窗口变化/重放 grant 断言停止与无副作用；重启后续算；并发第二个调用拒绝 |
| TR-34 | **fail-closed 停报**：`low_confidence`/`unknown_ui`/`window_changed`/`selfcheck_failed`/`model_error`/`model_timeout`/`invalid_proposal`/`local_estop`/`estop_active`/`takeover_active`/`channel_lost`/`cancelled` 任一触发即停止并上报证据，无本地盲点/自动重试越界/自动续批；`stop_reason` 枚举固定 | 故障注入（超时/低置信/未知界面/急停/断连/自检不通过）断言停止、上报、无后续动作 |
| TR-35 | **证据完整性**：证据包含脱敏帧+动作日志（仅摘要/长度/bbox，无输入原文/凭证/领地外像素）+自检；逐帧/整体哈希 + 星锚签名；星核验签/摘要校验失败 `evidence_invalid` 记审计并升级；审计只存 evidence_id/digest/sig/loop_stats；重放可取回历史 skill/model 摘要 | 篡改帧/动作日志/digest 断言验签失败；扫描证据/审计/日志无未脱敏像素、无输入原文、无凭证；审计链 valid |
| TR-36 | **S2 有界 / S3 逐动作边界**：`BoundedExecutionGrant` 仅覆盖 S2 可逆写功能调用；S3/不可逆/危险动作即使被 skill 标记 `bounded_loop` 也在 linter、星核治理与锚 PEP 三处拒绝（`bounded_tool_forbidden`），必须逐动作审批+双人+强确认（+可选本地确认）；有界授权完成/停止即核销不可复用 | 伪造 S3 功能进闭环三处拒绝；复用已核销 grant 拒绝；审批卡展示范围/预算/S3 排除断言 |
| TR-37 | **审批摘要脱敏**：审批卡/审批审计/清单/日志不出现输入文本原文；默认仅长度/字符类型摘要/摘要前缀+「敏感输入已隐藏」；核对需受控 break-glass/摘要比对并审计；星核/锚日志 grep 无明文 | 注入样例敏感文本断言审批卡/审计/回执无原文；break-glass 记录审计；证据/日志扫描 0 命中 |
| TR-38 | **超时与 fallback 对齐**：`PreparePlan`/推理超时/任务 `max_wall_time_ms` 与锚侧 `time_budget_ms` 语义对齐（配置校验拒绝不一致，或取最严）；星核多模态图片通道只用于 fallback/抽检/审计，provider 不支持时不伪造核验通过（fail-closed 告警/确定性校验/人工复核）；抽检失败触发熔断/升级，不绕过治理 | 配置不一致校验失败；假 provider 不支持图片断言告警不通过；抽检不一致触发熔断/升级测试 |

### 4.4 与既有实现对照表

| 权限层 | 既有实现事实 | 缺口/本设计新增 | 对齐状态 |
| --- | --- | --- | --- |
| OS 账号最小权限 | 首舱段 `agentos-tp` 非 root + 6 行 sudoers；systemd 服务（VM） | 统一约束到模板/`anchor new` 生成物；Windows/ARM 账号模型；启动拒绝 root 检测 | 已对齐，模板化补齐 |
| 领地声明 | `osops.restart_unit` 硬白名单 cron/rsyslog；`tool_contracts` 静态声明；SQL/CLI/桌面白名单尚无 | 通用 `allowed_services/paths/sql_templates/cli_commands/allowed_processes` 与 fail-closed 配置 | 部分实现，需补齐 |
| skill↔工具强绑定 | `touchpoint/skills.go` 校验 bound_tools/manifest/procedure 路径；PEP 检查未知工具；wazero 沙箱 | `anchor skill lint` 发布前阻断；无任意 shell/自由 SQL/自由 URL 约束写入模板 | 已对齐，linter 为增量 |
| 凭证本地保险库 | `credentials.go` env provider + `Redacted()`；凭证不过界设计口径 | Vault/KMS/OS keyring 适配、执行时短时加载、审计/回执统一脱敏扫描、凭证模式禁输入 | 部分实现（env），Vault/KMS 未实现 |
| 本地限速与预算 | 事件源 `quota_per_min` + `admitLocally` 唤醒预算滑动窗口（`local_budget_throttled`） | 工具/skill 级 QPS/并发/写预算/桌面会话步数/字符数 | 部分实现，需扩展 |
| 本地急停 | `systemctl stop` 可停服务；桌面 latch 无 | 本地急停 latch/CLI/管理组；与全局急停联动但独立；断联冻结 | 部分实现（仅进程停止），需补齐 |
| 高敏本地确认 | 无 | 可选本地确认接口/审计 | 未实现（DEC-154：默认关闭、opt-in） |
| 命令来源验证 | MS-05 mTLS+工作负载身份+证书吊销+Hello 公钥 pin+Welcome 星核公钥；PEP RequesterToken/ApprovalCredential 验签+有效期+绑定；`command_seq_window=16`；幂等表 | 无需新造；把会话 nonce/step_seq 纳入验证；文档成章与测试覆盖 | 已实现（MS-05/PEP） |

### 4.5 张力与边界

- **本地确认 vs 自动化/延迟**：S3 本地二次确认会增加延迟并可能无人值守时阻塞；默认关闭、按锚/按 skill 显式开启，超时 fail-closed。
- **本地急停 vs 可用性**：管理员可随时停锚意味着恶意/误操作管理员可造成拒绝服务；这是系统 owner 的最终控制权（与 OS 管理员权限同级）；审计与权限分离（本地管理组）缓解。
- **sudo 白名单维护成本**：每次新命令需管理员编辑 sudoers；CLI 包装锚的自动化生成不能自动改 sudoers（必须人工审阅），否则违背最小权限。
- **env 凭证 vs Vault/KMS**：首舱段现有 env/env-file 仅作起点；生产需 Vault/KMS/OS keyring 与短期凭证；本刀只登记缺口，不改实现。
- **锚侧权限 vs 星核治理**：两层是 AND 关系不是替代；锚侧权限不能恢复被星核拒绝的命令，星核治理也不能绕过锚侧领地/限额/急停。
- **进程白名单 vs 多进程客户端**：Electron/CEF/Java Web Start 等应用有多子进程/多可执行路径；子进程白名单若过宽会削弱隔离，需按签名/路径哈希精确列；WebView 渲染进程本身内容仍可能被注入，需结合 TH-01。
- **桌面锚 vs 通用 RPA 定位**：用户明确要求「锚的管辖范围与锚定系统严格一致」；不接受为省配置而把白名单设成通配或整桌面——模板与 linter 应禁止通配。

## 5. 与既有决定的对照与张力

| 维度 | 既有决定/口径 | 本设计对照 | 一致/张力 |
| --- | --- | --- | --- |
| 大脑就是大脑（D27） | 星核只做推理，不持系统操作知识、工具流程与凭证 | 模板在系统方锚侧；凭证只本地；桌面工具/技能锚侧；星核只做多模态决策与治理 | 一致；注意星核会看到截图（含业务数据）——按最小化/遮罩/临时引用限制数据暴露，不把原始图像长存审计 |
| 状态外置/进程可重启（D28） | 星核与锚状态可恢复 | 锚本地事件日志/幂等表/急停 latch/会话步数持久化；重启不重置会话步数/急停 | 一致；需为桌面会话/急停新增本地状态存储设计（实现阶段） |
| 治理是关口（D30） | 模型绕不过治理 | 每次桌面动作仍过星核治理+审批；会话审批是有界凭证不降低审批人资格 | 一致；会话审批需要协议只增可选字段（未来实现前评审） |
| skill 触点侧版本化（D31–D39） | skill 在触点侧、与 MCP 强绑定、历史版本、星核不留存 | 模板/linter/生态/影子模式全部锚侧；星核只摘要/按需拉取 | 一致 |
| 工具 MCP 化（ws-58affd96ba / MS-13） | 所有系统工具经 MCP 标准接口 | `desktop.*`、OpenAPI、SQL、CLI 工具全部是 MCP 工具 + ToolContract + PEP；无新协议 | 一致 |
| DEC-140 感知推理 | 感知下沉、决策不下沉；路径 B 默认关闭窄任务只读 | 桌面延迟敏感用路径 B 只读本地视觉工具做预处理，决策/动作仍在星核；不自动生成衍生事件 | 一致；张力：图片/屏幕内容属业务数据，本地模型资产/隐私需评估；路径 B 工具名称/模型资产归系统方 skill 版本 |
| DEC-131 命名 | 界面用具体概念（星锚/星桥/星门），内部标识符不改名 | 用「桌面锚/视觉锚/锚侧权限模型」；工具/配置命名 `desktop.*`/`allowed_processes` 建议新机器标识 | 一致 |
| D1 不做商业产品 vs 技能包生态/微调商业层 | 生态/商业层概念保留 | 技能包生态先做本地/内网分发，不建中心市场/计费；未来 marketplace 需与用户拍板 | 张力：生态形态边界需保持 D1 口径（暂不商业化） |
| Windows 交互式桌面 vs 服务模型 | 首舱段为 Linux systemd 服务；Windows 服务 session 0 无法交互 | Windows 锚需「服务守护 + 用户会话助手」或计划任务登录启动；星核安全边界不降级 | 张力/已拍板 DEC-153：采用服务守护 + 交互式用户会话助手（显式授权接受用户会话组件） |
| 会话级审批 vs 现有逐命令审批 | 现有 approval 绑定单步 args_digest | 会话审批扩展为有界会话凭证（只增可选、锚本地计步、S3 排除） | 张力：协议需扩展（本刀仅设计）；审批 UI 需展示会话范围；默认步数已拍板 DEC-149 |
| 本地高敏确认 vs 自动化 | 目前无本地确认 | S3 可配置本地二次确认，与星云对称知情同意同构；默认关闭 | 待用户拍板；企业卖点 vs 无人值守成本 |
| 首舱段现有实现 | `agentos-tp` + 6 行 sudoers + osops 5 工具 + env 凭证 | 锚侧权限模型以此为基线；模板/桌面/Win/ARM 在此基础上补齐 | 一致；现有实现仅覆盖 OS 锚小子集，需模板化扩展 |
| 视觉锚 vs UI 自动化可靠性 | 现有系统无桌面能力 | 明确视觉锚是特定 C/S 客户端锚、白名单+区域锁+遮罩+影子模式；不做通用 RPA | 一致；UI 脆性/可访问性树、多语言/DPI 需实测 |
| DEC-147 执行控制回路下放 vs DEC-140「决策不下沉」 | DEC-140：感知下沉、决策不下沉 | 细化为「感知下沉 + 执行控制回路（手眼协调微决策）下放、治理决策不下沉」：本地模型只提受限微动作，任务授权/预算/领地/敏感度/审批/急停仍在星核治理与锚 PEP；但默认主路径由星核逐步多模态主控改为锚内闭环，星核多模态转为 fallback/抽检 | 口径张力已如实登记：已拍板确认该细化（OPEN-16/19/22 → DEC-177/DEC-180/DEC-183） |
| DEC-147 功能面 skill vs D27/D31–D39 | 星核不留存 skill 正文/流程/工具实现；skill 触点侧与 MCP 强绑定 | 交互循环封装在锚侧功能 skill，星核对内只见功能工具 schema/后置条件/证据类型，不见内部原语步骤/坐标/提示词/模型细节；原语 `desktop.*` 内部化 | 一致；需扩功能面 manifest 字段与 linter 规则（OPEN-25 → DEC-186） |
| DEC-147 有界执行 vs DEC-08/10 与既有单步审批 | 写操作默认审批、不可逆双人、申请审批分离 | S2 常规交互改为任务/skill 级一次审批 `BoundedExecutionGrant`（审批卡展示范围/预算/S3 排除）；S3/不可逆逐动作+双人+强确认不变 | 张力：审批粒度变化已拍板（OPEN-17 → DEC-178）；不降低审批人资格与作用域；协议只增可选字段 |
| DEC-147 证据包 vs 审计最小化/TH-03 | 审计不存原始像素，截图最小化 | 证据包仅脱敏帧+动作日志摘要+自检，哈希+星锚签名上传，审计只存 evidence_id/digest/sig/loop_stats；留存/TTL 已拍板（OPEN-20 → DEC-181） | 一致但新增证据存储与抽检面，需访问控制与留存策略 |

## 6. DEC 登记、roadmap 增量与后续实现建议

### 6.1 DEC 登记摘要（已写入 SD §10）

- **DEC-146**：桌面锚与通用 Computer Use 能力层 + 星锚构建体系设计定稿（R-25；用户 2026-12-30 13:05/13:11/13:17 口径，账本 `ws-7928a82ade`；来源 `docs/design/desktop-anchor-computer-use.md`）。摘要：① 星锚构建体系：三类基础锚官方模板（OS systemd/非 systemd、Redis/PGSQL；自锚已有）、`anchor new` 脚手架（MCP server 骨架 + skill 目录 + manifest 模板 + 部署配置 + 出厂基线 `health/status/list`）、业务系统锚四路径（OpenAPI/Swagger 导入、SQL 模板、CLI 包装、UI 视觉锚）、`anchor skill lint` 规则（LINT-01..20）、技能包生态形态与影子模式渐进信任；② 桌面 Computer Use：跨平台统一桌面动作工具集与敏感度建议、星核多模态决策链、DEC-140 路径 B 可选本地只读视觉感知工具、进程级访问限定 `allowed_processes`（路径+哈希/签名+进程树/窗口归属+TOCTOU 复验+截图裁剪/打码）、会话级审批（默认建议 8 步/300s）、区域锁定、常驻急停、威胁清单 TH-01..12、平台 API 对照表、三目标锚（Arch/Windows 10/ARM linuxdeploy）落地对照；③ 锚侧权限模型专章：双向零信任八层（OS 账号最小权限、领地声明 fail-closed、skill↔工具强绑定、凭证本地保险库、本地限速与预算、本地急停、高敏本地确认可选、命令来源验证）与 18 条可测试规则 TR-13..TR-30；④ 与 DEC-140/DEC-131/D27/D28/D30/D31–D39/MS-05/首舱段/ws-58affd96ba 对照与张力；⑤ 待用户拍板 OPEN-01..15；本刀只写文档，不改代码、不部署、VM 零变更；roadmap R-25 登记与 HTML 重生成。

- **DEC-147**（2026-12-30 16:27 用户定方向，账本 `ws-5a928a4f87`；来源 `docs/design/desktop-anchor-computer-use.md` §3.10/§11 与 `docs/design/touchpoint-perception-model.md` §11）：**锚内交互闭环设计定稿（执行控制回路下放、治理决策不下沉）**。摘要：① 执行控制回路下放：锚侧本地视觉-动作循环（看图→定位→提议微动作→PEP 校验→执行→观测→自检）由感知侧车插件新模块 `execution_loop` + 锚循环执行器承载；本地模型只提受限微动作提议，无工具/命令/凭证/授权；低置信/未知界面/窗口变化/模型错误/自检失败/越界/急停/断连一律 fail-closed 停报，不本地即兴；② 锚对外只提供功能面：交互功能 skill（如 `ui_input_text(target_process,text)` S2）封装整个循环，星核按需加载只见功能工具 schema/后置条件/证据类型/预算提示，不见内部步骤/坐标/提示词/模型细节；原语 `desktop.*` 在闭环模式内部化不对外暴露；③ 有界执行契约：`allowed_processes` 五要素、动作白名单、步数/动作/字符/重试/时限/TTL 预算（锚配置硬上限与授权取最严）、窗口/区域锁、越界即停上报；预算持久化崩溃不重置；④ 证据协议：脱敏截图序列 + 动作日志（仅长度/摘要/bbox，无输入原文/凭证）+ 自检 → `EvidenceBundle` 逐帧/整体哈希 + 星锚 ed25519 签名 → 上传/验签/入审计/可重放（审计只存 evidence_id/digest/sig/loop_stats）；⑤ 审批粒度：S2 任务/skill 级一次审批 + 有界执行（`BoundedExecutionGrant`，审批卡展示范围/预算/S3 排除）；S3/不可逆仍逐动作双人+强确认（三处阻断，永不入有界闭包）；原 `DesktopSessionGrant` 会话审批保留为兼容；⑥ 星核多模态 fallback：图片输入通道只增（现仅文本）定位于证据抽检/升级/审计，抽检率建议 S2 默认 15%、S3/异常/新 skill 100%、连续失败熔断；吸收 Win10 锚刀三问题：星核适配器图片通道、`PreparePlan` 25s vs 推理 90s 超时不一致对齐、审批摘要不含输入文本原文（脱敏）；⑦ 与 TR-13..TR-30 衔接新增 TR-31..TR-38、TH-13..TH-15、LINT-21..LINT-28，影子模式首版 `verify_only` 达标后按 skill 逐级放开，S3 永不自动放开；⑧ 待用户拍板 OPEN-16..25；本刀只写文档，不改代码、不部署、VM 零变更；SD §10 DEC-147、roadmap R-25 进度与 HTML 重生成。

### 6.2 roadmap 增量条目（已写入 roadmap §1.1/§1.4 R-25/§6）

- R-25：桌面锚与通用 Computer Use 能力层 + 星锚构建体系设计（设计定稿，待用户拍板 §8）；DEC-147 锚内交互闭环作为 R-25 增量并入（执行控制回路下放、功能面 skill、有界执行、证据协议、审批粒度、星核多模态 fallback）；实现阶段建议见 §6.3；设计文档 `docs/design/desktop-anchor-computer-use.md`/`.html`。

### 6.3 分阶段实现建议（拍板后）

| 阶段 | 范围 | 验收/测试（TR/LINT 对应） |
| --- | --- | --- |
| Phase 0 | 用户已拍板 §8 OPEN-01..25（DEC-148..DEC-162、DEC-177..DEC-186）；把选定默认写入 SD 契约/配置 schema | 决策登记 |
| Phase 1 | 模板库 + `anchor new` + `anchor skill lint` + 出厂基线 skill `health/status/list`；OS systemd/非 systemd、Redis/PGSQL 模板；OpenAPI/SQL/CLI 生成器（骨架） | 生成物可编译/可 lint/可部署烟测；LINT-01..20 单测；TR-13..TR-16/TR-18；`go test ./...` |
| Phase 2 | 桌面只读工具（window_list/process_list/screenshot）+ allowed_processes 五要素 + 截图裁剪/打码 + 区域锁 + 本地审计；X11/Windows 适配先落 | TR-15/17/19/24..28；双窗口遮罩测试；TOCTOU 单测；威胁 TH-01..12 用例 |
| Phase 3 | 输入工具（window_focus/mouse_click/drag/scroll/key_press/type_text）+ 会话级审批（有界会话凭证/本地计步/TTL）+ 常驻急停 + 本地限速/预算/高敏本地确认可选 | TR-20..23/26/29/30；会话步数/窗口变化/重放/急停/限频测试；影子模式退化/晋升测试 |
| Phase 3.5（DEC-147） | 锚内交互闭环：感知插件 `execution_loop` 模块（受限微动作提议）、锚循环执行器与 `loop_step` 协议、功能面 skill 封装（`execution_mode=bounded_loop`/原语内部化）、`BoundedExecutionGrant` 有界授权与审批卡范围/预算/脱敏展示、`EvidenceBundle` 哈希+签名上传/验签/审计重放、抽检核验与熔断、星核多模态图片输入通道（只增，fallback/审计）、超时对齐、linter LINT-21..28 | TR-31..TR-38；TH-13..TH-15 用例；假模型越界/未知界面/超预算/篡改证据/抽检不一致/熔断测试；审批卡无输入明文；超时配置不一致拒绝；provider 不支持图片 fail-closed；影子模式 verify_only→bounded_loop 晋升 |
| Phase 4 | 三目标锚落地：Arch OS 锚（桌面选装）、Windows 10 锚（交互会话助手+进程限定）、ARM linuxdeploy 锚（非 systemd+断线缓冲实测矩阵）；影子模式生产试用 | 断线缓冲 5min/30min/2h/重启矩阵证据；三锚注册/审计/急停/升级/回滚验收 |

实现状态（2026-12-30 第一刀）：Phase 1 的模板库 + `anchor new` + `anchor skill lint` + 出厂基线 skill `health/status/list` + OpenAPI/Swagger 导入已实现（`cmd/agentos-anchor`、`anchor/scaffold`、`anchor/lint`、`touchpoint/skill_lint_export.go`）；SQL/CLI 为骨架模板（命名白名单配置与基线工具，专属执行器留后续）；LINT-01..20 已实现，LINT-21..28 复用既有 `touchpoint/skill_loop.go` 校验器；Phase 2 起（桌面 B 部分、SQL/CLI 专属执行器与完整四条路径）留待下一刀。

## 7. 附录：配置与协议示例（占位）

### 7.1 `anchor new` 输出与基线 skill 示例

```json
{
  "skill_id": "health",
  "version": "1.0.0",
  "name": "星锚健康检查",
  "purpose": "只读查询星锚自身与后端依赖的健康状态",
  "summary": "适用于接入核验与巡检：返回锚健康、组件状态与版本；只读无副作用，不返回路径细节或凭据。",
  "inputs": "无",
  "outputs": "健康状态（ok/degraded/unavailable）、组件状态、版本、检查时间",
  "side_effects": "只读，无副作用",
  "system": "<system>",
  "permissions": ["<system>.health.read"],
  "sensitivity": "S1",
  "bound_mcp_server": "<mcp_server_name>",
  "bound_tools": ["<system>.health"],
  "category": "system-health",
  "tags": ["health", "status"],
  "procedure_file": "procedure.json"
}
```

```json
{
  "steps": [
    {
      "tool": "<system>.health",
      "params": {},
      "reason": "读取锚与后端健康状态",
      "expected_impact": "只读，无副作用"
    }
  ]
}
```

### 7.2 桌面事件/审计摘要字段（建议）

桌面工具回执/本地审计建议包含（不含原始像素与输入文本原文）：

```json
{
  "tool": "desktop.mouse_click",
  "window_id": "win-12345",
  "process_id": 1234,
  "process_start_time": "2026-12-30T04:00:00Z",
  "exe_hash": "sha256:...",
  "region": [100, 120, 200, 180],
  "display": 1,
  "session_id": "dses-...",
  "session_step_seq": 3,
  "approval_id": "apr-...",
  "args_digest": "sha256:...",
  "outcome": "succeeded",
  "reason": "",
  "window_snapshot_digest": "sha256:...",
  "screenshot_digest": "sha256:...",
  "masked": true
}
```

### 7.3 会话审批状态机（锚侧本地）

```text
[无会话] --星核审批签发会话凭证--> [有效]
[有效] --每步校验+local steps_used++--> [有效|达到 max_steps→失效]
[有效] --TTL 过期/窗口或进程变化/区域越界/急停/通道断开/工具不允许--> [失效]
[失效] --清理会话缓存; 新动作需星核重新审批--> [无会话]
```

## 8. 拍板项（OPEN-01..25：2026-12-30 用户授权按建议默认值通过）

2026-12-30 用户授权按建议默认值通过；以下 OPEN 条目均已拍板（OPEN-01..15 → DEC-148..DEC-162，OPEN-16..25 → DEC-177..DEC-186），建议默认即设计决定。

| 编号 | 拍板项 | 可选方案 | 建议默认 | 影响/备注 |
| --- | --- | --- | --- | --- |
| OPEN-01（已拍板 DEC-148） | 桌面动作工具敏感度默认值 | A. 只读枚举 window_list/process_list/screenshot 全 S1（截图可 S2）；输入动作 S2 需审批；B. 只读枚举 S0（仅截图 S1）；C. 截图也 S2 | **A**：window/process/screenshot S1；click/drag/scroll/key_press/type_text/window_focus S2 需审批；S3 由 skill 提升 | 影响审批频率与屏幕隐私；S1 截图仍受遮罩/白名单约束 |
| OPEN-02（已拍板 DEC-149） | 会话级审批步数上限与 TTL | A. 8 步/300s（硬上限 30）；B. 10 步/600s；C. 20 步/600s；D. 不做会话审批逐动作审批 | **A**（8 步/300s，可配上限 30） | 步骤过少审批频繁，过多降低安全粒度；会话不覆盖 S3 |
| OPEN-03（已拍板 DEC-150） | 非白名单区域默认处理：打码 vs 裁剪 | A. 默认打码（mosaic/实心遮罩，保留坐标上下文），可选裁剪；B. 默认裁剪（不输出领地外像素）；C. 按窗口/按锚配置无默认 | **A 打码（可选配置裁剪）** | 裁剪隐私更强但星核失去坐标上下文；打码需确保不可辨认（强度/不可逆） |
| OPEN-04（已拍板 DEC-151） | 多显示器处理 | A. 显式 `allow_displays` 白名单（默认仅允许窗口所在/主显示器）；跨屏部分遮罩/拒绝；B. 全显示器可见；C. 仅允许单显示器（其他拒绝） | **A**（显式白名单，默认主/目标显示器） | 影响多屏办公/跨屏窗口；输入坐标统一虚拟桌面归一化 |
| OPEN-05（已拍板 DEC-152） | Wayland 支持范围 | A. X11 + Wayland（xdg-desktop-portal ScreenCast+RemoteDesktop，不支持/未授权 fail-closed）；B. 首版仅 X11，Wayland 延后；C. 首版仅 Wayland | **A**（Wayland 走 portal，不支持则拒绝；X11 兼容） | Arch 可能默认 Wayland；portal 能力/合成器差异需测试矩阵 |
| OPEN-06（已拍板 DEC-153） | Windows 10 锚运行方式 | A. 服务守护 + 交互式用户会话助手（推荐，解决 session 0 不可截屏/注入）；B. 登录计划任务启动用户进程；C. 自动登录专用用户会话 | **A**（服务+用户会话助手，显式授权） | 需用户确认接受用户会话组件/自动登录策略；高完整性/UAC 窗口拒绝注入 |
| OPEN-07（已拍板 DEC-154） | 高敏本地二次确认默认策略 | A. 默认关闭，按锚/按 skill 显式开启（S3 可选包含不可逆）；B. 默认对所有 S3 开启；C. 不做本地确认 | **A**（默认关闭，opt-in；仅 S3 可选） | 企业卖点 vs 无人值守延迟；本地确认方式（CLI/弹窗/硬件密钥）需定 |
| OPEN-08（已拍板 DEC-155） | 剪贴板工具是否提供 | A. 默认不暴露剪贴板工具（`type_text` 直接注入）；B. 提供但默认关闭，S2/S3 逐次审批；C. 提供并允许 S2 审批 | **A**（默认不暴露，需要时启用 B） | 粘贴劫持/秘密泄漏（TH-02/10）；不支持剪贴板可能影响某些客户端粘贴 |
| OPEN-09（已拍板 DEC-156） | `allowed_processes` 校验严格度 | A. 路径+SHA-256 必填；Windows 推荐强制 Authenticode，Linux 可选签名；B. 所有平台强制签名（Linux 需包签名基础设施）；C. 仅路径+哈希不验签 | **A**（路径+哈希必填；Windows 强制 Authenticode；Linux 可选签名，缺签名至少哈希+属主 root） | 影响旧/自研客户端签名可得性；防进程名伪造/PID 复用 |
| OPEN-10（已拍板 DEC-157） | `anchor new` 模板默认技术栈与生成物范围 | A. Go 标准库 MCP server（零 cgo，与 simcloud/osops 一致）；B. 允许 Python/Node 模板；C. 仅生成配置不生成代码 | **A**（Go stdlib，模板库含 OS/中间件/业务骨架；后续可扩展多语言） | 影响生态覆盖与运维复杂度；纯 Go 保持轻量 |
| OPEN-11（已拍板 DEC-158） | `anchor skill lint` 阻断级别 | A. error 阻断发布/加载（写操作/敏感度/绑定/秘密必 error），warning 提示；`--strict` warning 也阻断；B. 全部仅 warning；C. 仅 CI 阻断运行时不阻断 | **A** | 过严影响生态效率，过松违背 fail-closed |
| OPEN-12（已拍板 DEC-159） | 官方模板与技能包生态治理边界 | A. 官方维护基线模板 + 内网共享审核（无中心市场/计费，符合 D1）；B. 建开放社区市场；C. 仅私有模板 | **A** | 与 D1「不做商业产品」口径一致性；签名/审核责任归属 |
| OPEN-13（已拍板 DEC-160） | 截图/图像引用留存与审计 | A. 不在审计/回执存原始像素，仅摘要/引用；临时图像 TTL 5s 进程内/受控临时目录，用完即删；B. 存加密临时文件 60s；C. 允许审计存缩略图 | **A**（无原始像素入审计；TTL 可配，默认 5s） | 取证需求 vs 屏幕敏感信息泄漏；排障可能需临时开关 |
| OPEN-14（已拍板 DEC-161） | 桌面工具集最小范围 | A. 首版仅 `window_list/process_list/screenshot/window_focus/mouse_click/mouse_drag/mouse_scroll/key_press/type_text`（无剪贴板/无鼠标移动独立工具）；B. 加 `mouse_move`/剪贴板/UIA 树；C. 仅截图+点击 | **A**（按 §3.2 最小必要集；剪贴板/UIA 树后续） | 最小攻击面与可用性平衡；复杂控件可用坐标/键盘操作 |
| OPEN-15（已拍板 DEC-162） | 锚侧本地限速/预算默认数值与本地确认范围 | A. 默认桌面 30 次/分钟、并发 1、会话 8 步、每 skill 写操作预算 60 次/小时（可按系统调）；本地确认仅 S3 可选；B. 更严格 10 次/分钟/并发 1；C. 不设默认由系统方必填 | **A**（合理占位，配置必填可覆盖；实现时按首舱段/桌面实测回填） | 防失控与正常业务突发平衡；默认值需文档化并审计 |

**DEC-147 交互闭环新增拍板项（OPEN-16..OPEN-25，2026-12-30 已拍板 DEC-177..DEC-186）**：

| 编号 | 拍板项 | 可选方案 | 建议默认 | 影响/备注 |
| --- | --- | --- | --- | --- |
| OPEN-16（已拍板 DEC-177） | 锚内交互闭环默认启用与影子门槛 | A. 首版仅 `verify_only`（影子核验不注入）→ 抽检一致率 ≥ 99%（≥ 50 次样本）且无越界/0 停报误判后按 skill 放开 S2 可逆写 `bounded_loop`；B. 直接放开 S2 闭环；C. 永久只逐动作 | **A**（影子先行、按 skill 逐级放开；S3 永不放开） | 与用户「锚对外只提供功能」方向一致；门槛阈值可按首轮实测校准 |
| OPEN-17（已拍板 DEC-178） | S2 有界授权审批粒度与审批卡内容 | A. 一个功能调用一次 `BoundedExecutionGrant`（任务/skill 级，审批卡展示范围/预算/S3 排除/TTL）；B. 一个任务（多次功能调用）一次总授权（预算更大）；C. 维持逐动作 | **A**（按功能调用一次授权；任务可复用已批功能参数模板，但每次调用单独签发/核销） | B 审批更省但授权面更大；A 兼顾体验与最小授权；S3 仍逐动作 |
| OPEN-18（已拍板 DEC-179） | 有界执行预算默认值 | A. 单功能调用 `max_steps=12/max_actions=10/max_chars=2000/max_retries=2/time_budget_ms=20000/step_timeout_ms=1500`，硬上限 30 步/24 动作/60s；B. 更严 8/6/1000/1/10s；C. 更宽 20/16/4000/3/30s | **A**（配置必填可覆盖；实现按首轮实测回填） | 过紧导致频繁停报、过宽放大失控面；单功能调用单并发、TTL 默认 120s |
| OPEN-19（已拍板 DEC-180） | 星核对交互闭环的抽检率、熔断与升级接管 | A. S2 默认 15% 抽检、S3/失败/异常/首次使用新 skill 100%；连续 3 次抽检不一致熔断该 skill（回退影子/逐动作）+告警；抽检失败任务暂停升级人工；B. 5% 抽检；C. 仅失败时抽检 | **A**（15% 抽检 + 连续 3 次熔断 + 失败必查） | 抽检增加星核多模态成本；熔断避免系统性误操作持续；阈值可配 |
| OPEN-20（已拍板 DEC-181） | 证据包内容、帧采样上限与留存/TTL | A. 脱敏帧 ≤ 12 帧/调用（首帧+末帧+每 N 动作一帧），动作日志仅摘要/长度/bbox，星核证据存储保留 30 天可配（受访问控制），临时帧 TTL 5s；B. 仅 3 帧（首/末/失败时）保留 7 天；C. 全帧保留 90 天 | **A**（最小够用；证据保留期与开关由系统方配置；审计只存 digest/sig/loop_stats） | 取证/抽检需要 vs 屏幕敏感面；不存未脱敏像素/输入原文；关系 OPEN-13 |
| OPEN-21（已拍板 DEC-182） | 本地执行模型选型与硬件门槛 | A. 不锁定；首版仅 CPU 量化小模型（ONNX/llama.cpp 适配），侧车进程内 `execution_loop` 模块，内存上限 ≤ 512 MiB，单步超时 1500ms；B. 允许 GPU/NPU；C. 仅 OCR/确定性定位，不用模型 | **A**（侧车模块 + 量化小模型；模型资产随 skill 版本由系统方拥有；不锁定具体运行时，spike 实测标定） | 与 DEC-140 OPEN-05 一致；不默认加载通用大模型；失败/超时 fail-closed |
| OPEN-22（已拍板 DEC-183） | 星核多模态角色与图片输入通道 | A. 星核多模态定位为 fallback/抽检审计（不逐步主控）；只增建设图片输入通道（附件引用、provider 能力探测、不支持则 fail-closed 告警）；B. 保留星核逐步主控为默认；C. 不建图片通道，仅文本摘要核验 | **A**（主路径锚内闭环；图片通道只做抽检/升级；provider 不支持不伪造通过） | 与 DEC-140 口径细化相关；成本/延迟低于逐步看屏；需 `inference` 协议只增 |
| OPEN-23（已拍板 DEC-184） | 超时与预算对齐口径 | A. 配置校验强制对齐：星核单步 `PreparePlan`/推理超时 ≥ 30s、任务 `max_wall_time_ms` 含锚侧 `time_budget_ms`；锚侧单步 1500ms/总 20s 计入任务墙钟；不一致拒绝启动该 skill/锚；B. 仅告警不拒绝；C. 维持现状 25s/90s 各自为政 | **A**（强制对齐 + 拒绝不一致） | 吸收 Win10 锚刀 `PreparePlan` 25s vs 推理 90s 问题；避免任务中途被误判超时 |
| OPEN-24（已拍板 DEC-185） | 审批摘要输入文本脱敏口径 | A. 审批卡/审计/日志默认不显输入原文，只显长度/字符类型摘要/sha256 前 8 位 +「敏感输入已隐藏」；核对走受控 break-glass（审计）；B. 显示前 N 字符；C. 仅 S3 脱敏 | **A**（默认全脱敏；break-glass 受控且审计） | 吸收 Win10 锚刀审批摘要含输入文本问题；兼顾审批可读性与防泄漏 |
| OPEN-25（已拍板 DEC-186） | 交互闭环 linter 规则与 skill 契约校验（LINT-21..28） | A. error 阻断：功能工具缺后置条件/证据类型、S3 标 bounded_loop、预算超硬上限、通配进程/区域、功能面暴露原语坐标/脚本/提示词、模型引用未绑定 skill 版本摘要；B. 仅告警；C. 不在 linter 校验运行时报错 | **A** | 与 OPEN-11 一致；防功能面泄露内部步骤与越权 |

## 9. 本刀记录（变更/验证/并行核查）

- 本刀只写文档：新增 `docs/design/desktop-anchor-computer-use.md` 与生成 HTML（DEC-146）；DEC-147 修订同文件 B 部分（§3.1/§3.2/§3.3/§3.6/§3.7/§3.9/§3.10/§4.2.3/§4.3/§5/§6/§8/§9），扩展 `docs/design/touchpoint-perception-model.md`（§11 执行闭环模块 `execution_loop` + 路径 C），更新 `docs/design/system-design.md` §10 DEC-147、`docs/design/roadmap.md` §1.1/§1.4 R-25/§6 并重生成各 HTML 与 onboarding 文档。
- 未改任何产品代码、未改 `docs/architecture-v7.md` 正文、未部署、VM 与 hub-b/cabin1 零变更、无密钥/令牌/业务数据。
- 并行核查：DEC-146 原始刀在 worktree `.worktrees/desktop-anchor-computer-use`；DEC-147 在独立 worktree `.worktrees/anchor-interaction-loop` 分支 `docs/anchor-interaction-loop`（基于 main `c21c80f`）；全量门禁 `GOMAXPROCS=2 go run ./scripts/check` 日志 `var/anchor-interaction-loop-evidence/check.log`；worktree 提交不 push。
- 与 DEC-140 / DEC-131 / DEC-145 / 首舱段既有实现的对照见 §5/§4.4；张力见 §4.5/§5；待用户拍板见 §8（OPEN-01..15 + DEC-147 OPEN-16..25）。
- 2026-12-30 实现刀（R-25 Phase 1 第一刀，分支 `feat/anchor-kit` / worktree `.worktrees/anchor-kit`）：新增 `cmd/agentos-anchor`（`new`/`template list|show`/`skill lint`）、`anchor/scaffold`（systemd/nonsystemd/redis/pgsql/blank/openapi/sql/cli 模板、生成物自检 `go build ./...` + `go test ./...` + `touchpoint.Load` + 基线 skill lint 全绿、失败回滚、退出码 0/2/3/4/5）、`anchor/lint`（LINT-01..20 逐条 pass/reject/warn + 包摘要/规则摘要/报告摘要，`--strict`/`--json`/`--with-desktop`/`--anchor-config`/`--digest-store`）、`touchpoint/skill_lint_export.go`（复用既有 `touchpoint/skill_loop.go` 规则 LINT-21..28）；OpenAPI/Swagger 导入生成 MCP 工具与 draft skill（`sensitivity_confirmed=false`，人工确认前 LINT-10 阻断发布）；旧 skill 包零误拒；未改既有星锚、协议字段与错误码；证据 `var/anchor-kit-evidence/`；未部署、未 push。
