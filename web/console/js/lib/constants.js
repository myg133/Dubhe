import { roles } from "../state/session.js";

export const ESTOP_PHRASE = "确认全局急停";

export const MODULES = [
  { id: "events-funnel", name: "事件与漏斗", tagline: "事件日志、消费游标与 L1 规则漏斗", desc: "接收星锚上行事件，按 L0 去重、持久化与游标确认，再经 L1 规则漏斗完成阻断、丢弃与触发判定。", boundary: "L1 只做规则、配额、急停/接管阻断与意图模板，不调用模型；不替用户选舱段。", refs: ["core/funnel", "core/gateway", "CTR-S-19"] },
  { id: "orchestration", name: "任务与编排", tagline: "任务状态机、预算暂停与编排步骤", desc: "以任务为基本单位驱动准备、审批、命令、回执与对账；接管期间暂停自动执行，只提供信息、建议与操作单。", boundary: "任务运行不直接访问业务系统；全部工具经星锚 MCP 与 PEP 关口。", refs: ["core/orchestration", "CTR-M-06", "DEC-56"] },
  { id: "approval", name: "审批", tagline: "风险门槛、双人审批与敏感度揭示", desc: "展示审批门槛、凭证 TTL、不可逆双人规则与审批进度；S2/S3 审批人可经审计 揭示参数与影响。", boundary: "审批决定绑定 approval_id + args_digest + 幂等键；拒绝必须给理由，服务端校验。", refs: ["core/governance", "CTR-N-04", "DEC-10"] },
  { id: "command-receipt", name: "命令与回执", tagline: "命令下发、PEP 复核与回执验签", desc: "星核向星锚下发命令并验证签名回执；回执与任务、步骤、幂等键、摘要绑定。", boundary: "回执验签失败或绑定不一致时不会推进任务；只读核对不写任务与记忆。", refs: ["core/gateway", "touchpoint/pep", "CTR-S-07"] },
  { id: "reconcile-unknown", name: "对账与结果判定", tagline: "对账等待、接管冻结与人工结果判定", desc: "写操作结果未能确认时进入对账轮询；接管立即冻结在途对账，等待接管人判定；超时仍未收敛才进入结果判定队列。", boundary: "人工判定需 ops；终态任务的接管与判定为合并操作并写审计；系统不猜测、不自动重试写操作。", refs: ["core/orchestration", "CTR-D-05", "DEC-56"] },
  { id: "situation-memory", name: "态势与记忆", tagline: "态势六对象与三类记忆裁剪视图", desc: "展示系统、实体、异常、依赖边与归属；记忆只呈现经裁剪的记录，候选记忆不参与检索。", boundary: "态势按部门隔离与敏感度裁剪；跨部门 break-glass 仍留待专门设计；记忆不保存自由文本原文。", refs: ["core/situation", "core/memory", "CTR-D-10"] },
  { id: "audit-evidence", name: "审计与证据", tagline: "哈希链校验、审计检索与回执证据", desc: "展示哈希链校验结果、可筛选审计记录及单条证据详情；回执验签、幂等命中与对账状态可核对。", boundary: "审计只读；任何审计写入失败按配置阻断或 outbox 重试；控制台不直接改审计。", refs: ["core/audit", "CTR-A-07", "DEC-59"] },
  { id: "storage-runtime", name: "存储与注册表", tagline: "运行时状态、消费游标与注册表健康", desc: "展示传输模式、身份提供方、连接、信用、消费游标、拒绝统计与注册表告警。", boundary: "控制台不直接访问数据库或 Temporal；所有状态来自星门只读快照。", refs: ["core/store", "core/registry", "MOD-25"] }
];


export const MANAGE_PAGES = [
  { id: "policy", name: "策略与触发", desc: "触发策略、漏斗计数与 Gate 受控入口" },
  { id: "model", name: "模型档位", desc: "已观测模型档位映射与身份敏感度上限" },
  { id: "budget", name: "预算", desc: "任务预算配置、用量与预算暂停" },
  { id: "roles", name: "角色与敏感度", desc: "角色矩阵、S0–S3 阶梯与当前身份权限" },
  { id: "assets", name: "资产与发布门禁", desc: "注册表 skill / tool 资产与 eval.Gate 说明" },
  { id: "ops-config", name: "部署与运维配置", desc: "运行时配置、存储连接与星锚接入白名单" },
  { id: "bridge", name: "星桥", desc: "星桥身份与指纹、邀请-审批建桥、对端范围与隔离" }
];


export const ROLE_MATRIX = [
  { role: "approver", label: "审批人", scope: "按 approvers 白名单/角色决定审批", actions: "批准/拒绝；双人不可逆需互异非请求人", estop: "默认不含（非审计身份仍可触发全局急停）", gate: "否" },
  { role: "oncall", label: "值班处置", scope: "值班处置：接管、运维、重放、本地/全局急停", actions: "任务/星锚接管、结果判定、只读核对、急停", estop: "全局 + 本地", gate: "受控入口（运维）" },
  { role: "security_oncall", label: "安全值班", scope: "安全值班：审计/证据/态势只读与本地/全局急停", actions: "审计只读、只读核对；不含运维/接管/审批", estop: "全局 + 本地", gate: "只读查看 L3" },
  { role: "platform_ops", label: "平台运维", scope: "平台运维：运维动作、重放、全局急停、控制面发布门禁", actions: "运维动作；发布须经 eval.Gate 与平台运维流程", estop: "全局（本地需额外配置）", gate: "受控入口（运维）" },
  { role: "domain_owner", label: "域负责人", scope: "域负责人：接管、本地急停、L3 只读", actions: "任务/星锚接管、交还、只读核对", estop: "本地", gate: "只读查看 L3" },
  { role: "auditor", label: "审计员", scope: "只读审计：审计/证据/态势与全量只读查询", actions: "只读查看；无审批/急停/接管/判定/取消等写入口（服务端 403）", estop: "不含（严格只读）", gate: "只读查看 L3" }
];


export const SENS_LEVELS = [
  { code: "S0", desc: "公开/默认上限，超限即裁剪" },
  { code: "S1", desc: "内部，默认任务敏感度上限" },
  { code: "S2", desc: "敏感：载荷/参数/态势摘要化" },
  { code: "S3", desc: "严格：默认拒绝展示，仅元数据" }
];


export const MODULE_MAP = {};
for (const m of MODULES) MODULE_MAP[m.id] = m;

export const MANAGE_MAP = {};
for (const m of MANAGE_PAGES) MANAGE_MAP[m.id] = m;


export const VIEW_META = {
  map: ["第一层 · 总图", "总图大屏"],
  todo: ["跨层入口", "待我处理 · 决策简报"],
  timeline: ["跨层入口", "任务时间线"],
  touchpoint: ["第二层 · 组件与模块", "星锚详情"],
  module: ["第二层 · 组件与模块", "模块详情"],
  manage: ["第三层 · 管理与配置", "管理与配置"]
};


export const TIMELINE_STAGE_TITLES = { event: "事件", funnel: "漏斗", task: "任务", approval: "审批", command: "命令", receipt: "回执", reconcile: "对账" };


export const WHY_RESULT_CHECK = "命令已下发但结果未确认；需人工判定，不自动重试写操作";


export const FUNNEL_LABELS = {
  l1_entered: "进入 L1", l1_passed: "通过 L1", threshold_met: "达到阈值", triggered: "触发任务",
  estop_blocked: "急停阻断", takeover_blocked: "接管阻断", dropped_no_rule_match: "丢弃 · 无规则匹配",
  dropped_threshold_not_met: "丢弃 · 未达阈值", dropped_storm_suppression: "丢弃 · 风暴抑制",
  trigger_no_match: "未匹配触发", wakeup_quota_exceeded: "唤醒配额耗尽",
  cert_expiry_critical: "证书到期 · 紧急", cert_expiry_warning: "证书到期 · 提醒",
  wakeup_limit_exhausted: "唤醒配额耗尽", wakeup_limit_overrun: "唤醒配额超限", wakeup_limit_warning: "唤醒配额提醒"
};


export const CONSUMER_LABELS = { funnel: "漏斗", trigger: "触发", situation: "态势", memory: "记忆", audit: "审计", orchestration: "编排" };

