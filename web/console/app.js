(() => {
  "use strict";

  const $ = (id) => document.getElementById(id);
  const ESTOP_PHRASE = "确认全局急停";
  function clearNode(el) { if (!el) return; while (el.firstChild) el.removeChild(el.firstChild); }
  function appendChildren(el, ...nodes) {
    clearNode(el);
    for (const n of nodes) {
      if (n === null || n === undefined || n === false) continue;
      el.appendChild(n instanceof Node ? n : document.createTextNode(String(n)));
    }
  }

  class ApiError extends Error {
    constructor(status, data) {
      super((data && data.message) || ("HTTP " + status));
      this.status = status;
      this.data = data || {};
      this.code = (data && data.code) || "";
    }
  }

  const MODULES = [
    { id: "events-funnel", name: "事件与漏斗", tagline: "事件日志、消费游标与 L1 规则漏斗", desc: "接收星锚上行事件，按 L0 去重、持久化与游标确认，再经 L1 规则漏斗完成阻断、丢弃与触发判定。", boundary: "L1 只做规则、配额、急停/接管阻断与意图模板，不调用模型；不替用户选舱段。", refs: ["core/funnel", "core/gateway", "CTR-S-19"] },
    { id: "orchestration", name: "任务与编排", tagline: "任务状态机、预算暂停与编排步骤", desc: "以任务为基本单位驱动准备、审批、命令、回执与对账；接管期间暂停自动执行，只提供信息、建议与操作单。", boundary: "任务运行不直接访问业务系统；全部工具经星锚 MCP 与 PEP 关口。", refs: ["core/orchestration", "CTR-M-06", "DEC-56"] },
    { id: "approval", name: "审批", tagline: "风险门槛、双人审批与敏感度揭示", desc: "展示审批门槛、凭证 TTL、不可逆双人规则与审批进度；S2/S3 审批人可经审计 揭示参数与影响。", boundary: "审批决定绑定 approval_id + args_digest + 幂等键；拒绝必须给理由，服务端校验。", refs: ["core/governance", "CTR-N-04", "DEC-10"] },
    { id: "command-receipt", name: "命令与回执", tagline: "命令下发、PEP 复核与回执验签", desc: "星核向星锚下发命令并验证签名回执；回执与任务、步骤、幂等键、摘要绑定。", boundary: "回执验签失败或绑定不一致时不会推进任务；只读核对不写任务与记忆。", refs: ["core/gateway", "touchpoint/pep", "CTR-S-07"] },
    { id: "reconcile-unknown", name: "对账与结果判定", tagline: "对账等待、接管冻结与人工结果判定", desc: "写操作结果未能确认时进入对账轮询；接管立即冻结在途对账，等待接管人判定；超时仍未收敛才进入结果判定队列。", boundary: "人工判定需 ops；终态任务的接管与判定为合并操作并写审计；系统不猜测、不自动重试写操作。", refs: ["core/orchestration", "CTR-D-05", "DEC-56"] },
    { id: "situation-memory", name: "态势与记忆", tagline: "态势六对象与三类记忆裁剪视图", desc: "展示系统、实体、异常、依赖边与归属；记忆只呈现经裁剪的记录，候选记忆不参与检索。", boundary: "态势按部门隔离与敏感度裁剪；跨部门 break-glass 仍留待专门设计；记忆不保存自由文本原文。", refs: ["core/situation", "core/memory", "CTR-D-10"] },
    { id: "audit-evidence", name: "审计与证据", tagline: "哈希链校验、审计检索与回执证据", desc: "展示哈希链校验结果、可筛选审计记录及单条证据详情；回执验签、幂等命中与对账状态可核对。", boundary: "审计只读；任何审计写入失败按配置阻断或 outbox 重试；控制台不直接改审计。", refs: ["core/audit", "CTR-A-07", "DEC-59"] },
    { id: "storage-runtime", name: "存储与注册表", tagline: "运行时状态、消费游标与注册表健康", desc: "展示传输模式、身份提供方、连接、信用、消费游标、拒绝统计与注册表告警。", boundary: "控制台不直接访问数据库或 Temporal；所有状态来自星门只读快照。", refs: ["core/store", "core/registry", "MOD-25"] }
  ];

  const MANAGE_PAGES = [
    { id: "policy", name: "策略与触发", desc: "触发策略、漏斗计数与 Gate 受控入口" },
    { id: "model", name: "模型档位", desc: "已观测模型档位映射与身份敏感度上限" },
    { id: "budget", name: "预算", desc: "任务预算配置、用量与预算暂停" },
    { id: "roles", name: "角色与敏感度", desc: "角色矩阵、S0–S3 阶梯与当前身份权限" },
    { id: "assets", name: "资产与发布门禁", desc: "注册表 skill / tool 资产与 eval.Gate 说明" },
    { id: "ops-config", name: "部署与运维配置", desc: "运行时配置、存储连接与星锚接入白名单" },
    { id: "bridge", name: "星桥", desc: "星桥身份与指纹、邀请-审批建桥、对端范围与隔离" }
  ];

  const ROLE_MATRIX = [
    { role: "approver", label: "审批人", scope: "按 approvers 白名单/角色决定审批", actions: "批准/拒绝；双人不可逆需互异非请求人", estop: "默认不含（非审计身份仍可触发全局急停）", gate: "否" },
    { role: "oncall", label: "值班处置", scope: "值班处置：接管、运维、重放、本地/全局急停", actions: "任务/星锚接管、结果判定、只读核对、急停", estop: "全局 + 本地", gate: "受控入口（运维）" },
    { role: "security_oncall", label: "安全值班", scope: "安全值班：审计/证据/态势只读与本地/全局急停", actions: "审计只读、只读核对；不含运维/接管/审批", estop: "全局 + 本地", gate: "只读查看 L3" },
    { role: "platform_ops", label: "平台运维", scope: "平台运维：运维动作、重放、全局急停、控制面发布门禁", actions: "运维动作；发布须经 eval.Gate 与平台运维流程", estop: "全局（本地需额外配置）", gate: "受控入口（运维）" },
    { role: "domain_owner", label: "域负责人", scope: "域负责人：接管、本地急停、L3 只读", actions: "任务/星锚接管、交还、只读核对", estop: "本地", gate: "只读查看 L3" },
    { role: "auditor", label: "审计员", scope: "只读审计：审计/证据/态势与全量只读查询", actions: "只读查看；无审批/急停/接管/判定/取消等写入口（服务端 403）", estop: "不含（严格只读）", gate: "只读查看 L3" }
  ];

  const SENS_LEVELS = [
    { code: "S0", desc: "公开/默认上限，超限即裁剪" },
    { code: "S1", desc: "内部，默认任务敏感度上限" },
    { code: "S2", desc: "敏感：载荷/参数/态势摘要化" },
    { code: "S3", desc: "严格：默认拒绝展示，仅元数据" }
  ];

  const MODULE_MAP = {};
  for (const m of MODULES) MODULE_MAP[m.id] = m;
  const MANAGE_MAP = {};
  for (const m of MANAGE_PAGES) MANAGE_MAP[m.id] = m;

  const VIEW_META = {
    map: ["第一层 · 总图", "总图大屏"],
    todo: ["跨层入口", "待我处理 · 决策简报"],
    timeline: ["跨层入口", "任务时间线"],
    touchpoint: ["第二层 · 组件与模块", "星锚详情"],
    module: ["第二层 · 组件与模块", "模块详情"],
    manage: ["第三层 · 管理与配置", "管理与配置"]
  };

  const state = {
    base: "",
    token: "",
    ws: null,
    wsAttempt: 0,
    wsReconnectTimer: null,
    wsConnected: false,
    sessionId: "",
    identity: null,
    permissions: {},
    capabilities: null,
    degradations: [],
    subscriptionId: "",
    route: { view: "map", param: "" },
    pendingEstopOpen: false,
    autoRefresh: true,
    pollTimer: null,
    tickTimer: null,
    refreshSoonTimer: null,
    refreshing: false,
    pendingRefresh: false,
    loaded: false,
    loadErrors: [],
    events: [],
    latestSeq: 0,
    pipeline: {},
    tasks: [],
    approvals: [],
    unknown: [],
    audit: { records: [], chain: null },
    receipts: [],
    situation: {},
    situationDetail: null,
    memories: [],
    estop: [],
    takeovers: [],
    registry: { touchpoints: [], touchpoint_access: null },
    wsFeed: [],
    wsFeedSeq: 0,
    wsPushCount: 0,
    wsLastPushAt: 0,
    selectedReceiptId: "",
    receiptScroll: 0,
    auditFocus: "",
    auditScroll: 0,
    auditFilter: { event_type: "", task_id: "", keyword: "" },
    timelineStage: "",
    todoNotice: null,
    comments: {},
    conflicts: {},
    busy: {},
    bgReason: {},
    bgReveal: {},
    bgError: {},
    unknownResolution: {},
    unknownReason: {},
    unknownError: {},
    readonlyResult: {},
    readonlyError: {},
    takeoverReason: {},
    takeoverError: {},
    cancelReason: {},
    cancelError: {},
    tpTakeoverReason: {},
    tpError: {},
    estopForm: { scope: "global", target: "", reason: "", ack: false, phrase: "", error: "" },
    bridgeAdmin: { enabled: false, identity: null, peers: [], invitations: [], requests: [], joins: [], can_ops: false, can_approve: false },
    bridgeUi: {
      error: "", busy: false, inviteAck: false, inviteResult: null,
      join: { endpoint: "", code: "", depts: "it-ops", sens: "S1", note: "", confirm: false },
      manual: { peerId: "", coreId: "", endpoint: "", pubkey: "", depts: "it-ops", sens: "S1", note: "", enabled: true, confirm: false, fp: "" },
      edit: { peerId: "", depts: "", sens: "S1", note: "", enabled: true, confirm: false },
      toggle: { peerId: "", enabled: true, confirm: false },
      del: { peerId: "", typed: "" },
      quarantine: { peerId: "", mode: "quarantine", reason: "", confirm: false },
      joinReason: {}, joinError: {}, joinBusy: {}
    },
    topology: { sessions: [], total: 0, available: true },
    mapView: { zoom: 1, panX: 0, panY: 0 },
    mapPulse: { queue: [], active: null, timer: null, replayTimer: null, lastStart: 0, lastLiveAt: 0, replayIdx: 0, seenSeq: 0, seenInit: false },
    modal: null,
    lastActionMessage: ""
  };

  function e(tag, props, ...children) {
    const el = document.createElement(tag);
    if (props) {
      for (const [k, v] of Object.entries(props)) {
        if (v === null || v === undefined || v === false) continue;
        if (k === "class") el.className = v;
        else if (k === "text") el.textContent = String(v);
        else if (k === "dataset") {
          for (const [dk, dv] of Object.entries(v)) {
            if (dv !== null && dv !== undefined) el.dataset[dk] = String(dv);
          }
        } else if (k.startsWith("on") && typeof v === "function") {
          el.addEventListener(k.slice(2).toLowerCase(), v);
        } else if (k === "disabled" || k === "checked" || k === "hidden" || k === "selected") {
          el[k] = Boolean(v);
        } else if (k === "value") {
          el.value = v;
        } else {
          el.setAttribute(k, String(v));
        }
      }
    }
    for (const c of children.flat(Infinity)) {
      if (c === null || c === undefined || c === false) continue;
      el.appendChild(c instanceof Node ? c : document.createTextNode(String(c)));
    }
    return el;
  }

  const SVG_NS = "http://www.w3.org/2000/svg";

  function svgEl(tag, attrs, ...children) {
    const el = document.createElementNS(SVG_NS, tag);
    if (attrs) {
      for (const [k, v] of Object.entries(attrs)) {
        if (v === null || v === undefined || v === false) continue;
        if (k === "text") el.textContent = String(v);
        else if (k.startsWith("on") && typeof v === "function") el.addEventListener(k.slice(2).toLowerCase(), v);
        else el.setAttribute(k, String(v));
      }
    }
    for (const c of children.flat(Infinity)) {
      if (c === null || c === undefined || c === false) continue;
      el.appendChild(c instanceof Node ? c : document.createTextNode(String(c)));
    }
    return el;
  }

  function uid() {
    return "console-" + Math.random().toString(36).slice(2) + "-" + Date.now();
  }

  function fmtTime(ms) {
    if (!ms) return "—";
    try {
      return new Date(Number(ms)).toLocaleString("zh-CN", { hour12: false });
    } catch (err) {
      return String(ms);
    }
  }

  function fmtClock(ms) {
    if (!ms) return "—";
    try {
      return new Date(Number(ms)).toLocaleTimeString("zh-CN", { hour12: false });
    } catch (err) {
      return String(ms);
    }
  }

  function fmtWhen(ms) {
    if (!ms) return "—";
    const d = new Date(Number(ms));
    if (!Number.isFinite(d.getTime())) return "—";
    const now = new Date();
    if (d.getFullYear() === now.getFullYear() && d.getMonth() === now.getMonth() && d.getDate() === now.getDate()) return fmtClock(ms);
    return String(d.getMonth() + 1).padStart(2, "0") + "-" + String(d.getDate()).padStart(2, "0") + " " + String(d.getHours()).padStart(2, "0") + ":" + String(d.getMinutes()).padStart(2, "0");
  }

  function humanStatus(status) {
    const map = {
      pending: "待处理", approved: "已批准", rejected: "已拒绝", expired: "已过期", canceled: "已取消",
      waiting_approval: "待审批", waiting_budget: "预算暂停", waiting_input: "待输入", waiting_registration: "待注册",
      running: "运行中", planning: "规划中", received: "已接收", reconciling: "对账中", canceling: "取消中",
      succeeded: "已完成", failed: "失败", dispatched: "已下发", acked: "已确认", active: "在线", connected: "已连接",
      disconnected: "离线", degraded: "降级", quarantined: "已隔离", resolved_executed: "已判定：已执行", resolved_not_executed: "已判定：未执行",
      pending_manual_reconciliation: "待人工判定", invalid_output: "输出无效", unknown: "结果待确认", deployed: "已发布",
      allowed: "允许", denied: "拒绝", in_progress: "进行中", matched: "已对账", verified: "已验签", unverified: "未验签",
      unreachable: "不可达", offline: "离线", closed: "已关闭", open: "待处理", acknowledged: "已确认", retrying: "重试中",
      warning: "告警", healthy: "健康", critical: "严重", ok: "正常", reconciled: "已对账",
      touchpoint_registered: "星锚已注册", touchpoint_disconnected: "星锚断开", heartbeat_timeout: "心跳超时",
      task_created: "任务已创建", policy_update: "策略更新", policy_updated: "策略更新",
      workflow_paused: "接管暂停", workflow_resumed: "接管恢复", break_glass_revealed: "审批揭示（break-glass）",
      readonly_check: "只读核对", engaged: "已触发", released: "已解除", in_progress_wait: "对账等待",
      takeover_frozen: "接管冻结", partial_approved: "已部分批准", drift_fixed: "偏差已修正",
      mtls_rejected: "mTLS 拒绝", hello_rejected: "接入拒绝", register_rejected: "注册拒绝", cert_revoked: "已吊销证书",
      REVERSIBLE_WRITE: "可逆写", IRREVERSIBLE_WRITE: "不可逆写", READ_ONLY: "只读",
      reversible_write: "可逆写", irreversible_write: "不可逆写", read_only: "只读",
      executed: "已执行", not_executed: "未执行", updated: "已更新", normal: "正常", pause: "暂停", slow: "减速", throttle: "限流",
      valid: "有效", invalid: "无效", missing: "缺失", mismatch: "不一致", revoked: "已吊销",
      candidate: "候选", admitted: "已收录", archived: "已归档",
      requested: "已发起", decision_delivered: "结果已送达", assembled: "规划完成", skill_reloaded: "Skill 重载",
      episodic_created: "情景写入", task_reconciled: "任务对账完成", task_terminal: "任务终态", task_canceling: "任务取消中",
      cert_expiry_warning: "证书到期提醒", cert_expiry_critical: "证书到期告警", wakeup_limit_warning: "唤醒配额提醒",
      wakeup_limit_exhausted: "唤醒配额耗尽", wakeup_limit_overrun: "唤醒配额超限", retention_cleanup: "保留期清理",
      bridge_peer_connected: "星桥已连接", bridge_peer_disconnected: "星桥断开", bridge_auth_rejected: "星桥鉴权拒绝",
      bridge_rejected_quarantined: "星桥拒绝已隔离对端", bridge_delegation_sent: "星桥委托已送出",
      bridge_delegation_accepted: "星桥委托已受理", bridge_delegation_rejected: "星桥委托被拒绝",
      bridge_delegation_completed: "星桥委托完成", bridge_task_quarantined_canceled: "星桥隔离取消任务"
    };
    const s = String(status === null || status === undefined ? "" : status);
    return map[s] || (s || "—");
  }

  function eventLabel(ev) {
    const map = { approval: "审批", command: "命令", receipt: "回执", reconcile: "对账", takeover: "接管", estop: "急停", intent: "任务", assembly: "规划", event: "事件", situation: "态势", memory: "记忆", admin: "管理", auth: "鉴权", funnel: "漏斗", degradation: "系统", trigger: "触发", budget: "预算", unknown: "结果判定", audit: "审计", governance: "治理" };
    return map[String(ev || "")] || String(ev || "事件");
  }

  function auditPhrase(r) {
    const ev = String((r && r.event_type) || "");
    const d = String((r && r.decision) || "");
    const pair = ev + "/" + d;
    const map = {
      "approval/approved": "审批通过", "approval/rejected": "审批拒绝", "approval/partial_approved": "审批进度更新",
      "approval/break_glass_revealed": "审批揭示（break-glass）", "approval/task_created": "审批创建", "approval/canceled": "审批取消",
      "approval/requested": "审批发起", "approval/decision_delivered": "审批结果已送达",
      "approval/resolved_executed": "结果判定：已执行", "approval/resolved_not_executed": "结果判定：未执行",
      "command/dispatched": "命令下发", "command/readonly_check": "只读核对", "receipt/allowed": "回执验签通过", "receipt/denied": "回执拒绝",
      "reconcile/in_progress_wait": "对账等待", "reconcile/matched": "对账完成", "reconcile/task_reconciled": "任务对账完成",
      "reconcile/resolved_executed": "结果判定：已执行", "reconcile/resolved_not_executed": "结果判定：未执行",
      "reconcile/takeover_frozen": "接管冻结对账", "takeover/taken_over": "手动接管", "takeover/released": "交还控制权",
      "takeover/workflow_paused": "接管暂停", "takeover/workflow_resumed": "接管恢复", "intent/task_created": "任务创建",
      "event/ingested": "事件入库", "situation/reconciled": "态势对账", "memory/written": "记忆写入", "memory/episodic_created": "情景记忆写入",
      "assembly/assembled": "任务规划完成", "assembly/skill_reloaded": "Skill 重新加载",
      "admin/policy_update": "策略更新", "admin/task_terminal": "任务终态", "admin/task_canceling": "任务取消中",
      "admin/touchpoint_registered": "星锚注册", "admin/touchpoint_disconnected": "星锚断开", "admin/heartbeat_timeout": "星锚心跳超时",
      "admin/cert_expiry_warning": "证书到期提醒", "admin/cert_expiry_critical": "证书到期告警", "admin/retention_cleanup": "保留期清理",
      "admin/wakeup_limit_warning": "唤醒配额提醒", "admin/wakeup_limit_exhausted": "唤醒配额耗尽",
      "admin/touchpoint_quarantined": "星锚已隔离", "admin/touchpoint_unquarantined": "星锚已解除隔离",
      "admin/task_quarantined_canceled": "隔离取消任务", "approval/denied_quarantined": "隔离拦截审批",
      "admin/bridge_peer_connected": "星桥已连接", "admin/bridge_peer_disconnected": "星桥断开",
      "admin/bridge_peer_quarantined": "星桥对端已隔离", "admin/bridge_peer_unquarantined": "星桥对端已解除隔离",
      "admin/bridge_auth_rejected": "星桥鉴权拒绝", "admin/bridge_rejected_quarantined": "星桥拒绝已隔离对端",
      "admin/bridge_delegation_sent": "星桥委托已送出", "admin/bridge_delegation_routed": "星桥委托已路由",
      "admin/bridge_delegation_accepted": "星桥委托已受理", "admin/bridge_delegation_rejected": "星桥委托被拒绝",
      "admin/bridge_delegation_completed": "星桥委托完成", "admin/bridge_delegation_failed": "星桥委托失败",
      "admin/bridge_delegation_reconciled": "星桥委托对账", "admin/bridge_task_quarantined_canceled": "星桥隔离取消任务",
      "admin/bridge_event_publish_failed": "星桥事件发布失败",
      "admin/bridge_peer_added": "星桥对端已添加", "admin/bridge_peer_updated": "星桥对端已更新", "admin/bridge_peer_removed": "星桥对端已移除",
      "admin/bridge_invitation_created": "星桥邀请码已生成", "admin/bridge_invite_used": "星桥邀请码已使用",
      "admin/bridge_join_requested": "收到建桥申请", "admin/bridge_join_started": "建桥请求已发出",
      "admin/bridge_join_approved": "建桥申请已批准", "admin/bridge_join_rejected": "建桥申请已拒绝",
      "admin/bridge_join_completed": "星桥建桥完成",
      "admin/receipt_anomaly": "回执异常", "admin/self_anchor_restart_issued": "自锚受控重启已下发",
      "admin/self_anchor_restart_recovered": "自锚重启恢复回执", "admin/self_anchor_restart_in_progress": "自锚重启写前落盘",
      "estop/engaged": "急停触发", "estop/released": "急停解除", "estop/global_fallback": "全局急停（安全回退）",
      "auth/denied": "鉴权拒绝", "degradation/degraded": "系统降级"
    };
    if (map[pair]) return map[pair];
    if (ev === "unknown") {
      if (d.indexOf("not_executed") >= 0) return "结果判定：未执行";
      if (d.indexOf("resolved") >= 0) return "结果判定：已执行";
      return "结果判定";
    }
    return eventLabel(ev) + (d ? " · " + humanStatus(d) : "");
  }

  function idBox(title, rows) {
    const list = (rows || []).filter(([k, v]) => v !== undefined && v !== null && String(v).trim() !== "" && String(v) !== "—");
    if (!list.length) return null;
    return e("details", { class: "tech-box" },
      e("summary", null, title || "技术标识"),
      e("div", { class: "tech-rows" }, list.map(([k, v]) => e("div", { class: "tech-row" }, e("span", { class: "tech-k" }, k), e("code", { class: "tech-v" }, String(v)))))
    );
  }

  function fmtRemaining(ms) {
    if (!ms) return "—";
    const diff = Number(ms) - Date.now();
    if (diff <= 0) return "已过期";
    const total = Math.floor(diff / 1000);
    const h = Math.floor(total / 3600);
    const m = Math.floor((total % 3600) / 60);
    const s = total % 60;
    if (h > 0) return h + "时" + String(m).padStart(2, "0") + "分" + String(s).padStart(2, "0") + "秒";
    return String(m).padStart(2, "0") + "分" + String(s).padStart(2, "0") + "秒";
  }

  function remainShort(ms) {
    if (!ms) return "—";
    const diff = Number(ms) - Date.now();
    if (diff <= 0) return "已过期";
    const total = Math.floor(diff / 1000);
    const m = Math.floor(total / 60);
    const s = total % 60;
    return String(m).padStart(2, "0") + ":" + String(s).padStart(2, "0");
  }

  function countdown(ms) {
    if (!ms) return e("span", { class: "mono tiny" }, "—");
    return e("span", { class: "countdown mono tiny", dataset: { deadline: ms } }, remainShort(ms));
  }

  function shortText(v, n) {
    if (v === null || v === undefined) return "—";
    const s = typeof v === "string" ? v : JSON.stringify(v);
    if (!s) return "—";
    return s.length > n ? s.slice(0, n) + "…" : s;
  }

  function shortHash(v) {
    if (!v) return "—";
    const s = String(v);
    if (s.length <= 16) return s;
    return s.slice(0, 12) + "…" + s.slice(-4);
  }

  function jsonText(v) {
    if (v === null || v === undefined) return "—";
    if (typeof v === "string") return v;
    try {
      return JSON.stringify(v, null, 2);
    } catch (err) {
      return String(v);
    }
  }

  function bool(v) {
    return Boolean(v);
  }

  function setGlobalAlert(msg, kind) {
    const el = $("global-alert");
    if (!el) return;
    if (!msg) {
      el.hidden = true;
      el.textContent = "";
      return;
    }
    el.className = "alert " + (kind || "error");
    el.textContent = msg;
    el.hidden = false;
  }

  function setLoginError(msg) {
    const el = $("login-error");
    if (!el) return;
    if (!msg) {
      el.hidden = true;
      el.textContent = "";
      return;
    }
    el.className = "alert error";
    el.textContent = msg;
    el.hidden = false;
  }

  function showToast(msg, kind) {
    const el = $("toast");
    if (!el) return;
    el.textContent = msg;
    el.className = "toast " + (kind || "");
    el.hidden = false;
    window.clearTimeout(showToast.timer);
    showToast.timer = window.setTimeout(() => {
      el.hidden = true;
    }, 3600);
  }

  function isTyping() {
    const a = document.activeElement;
    if (!a) return false;
    return a.tagName === "INPUT" || a.tagName === "TEXTAREA" || a.tagName === "SELECT" || a.isContentEditable;
  }

  function readOnly() {
    return Boolean(state.permissions && (state.permissions.read_only || state.permissions.auditor));
  }

  function roles() {
    return (state.identity && Array.isArray(state.identity.roles)) ? state.identity.roles : [];
  }

  function hasRole(r) {
    return roles().includes(r);
  }

  function perms() {
    return state.permissions || {};
  }

  function canOps() {
    return Boolean(!readOnly() && perms().ops);
  }

  function canTakeover() {
    return Boolean(!readOnly() && perms().takeover);
  }

  function canApprover() {
    return Boolean(!readOnly() && perms().approver);
  }

  function canEstop(scope) {
    if (readOnly()) return false;
    return scope === "global" ? Boolean(perms().estop_global) : Boolean(perms().estop_local);
  }

  function canReadonlyCheck() {
    if (readOnly()) return false;
    return Boolean(perms().ops || perms().takeover || hasRole("security_oncall") || hasRole("domain_owner") || hasRole("platform_ops") || hasRole("oncall"));
  }

  function canCancelTask(t) {
    if (!t || readOnly() || t.status === "succeeded" || t.status === "failed" || t.status === "canceled" || t.status === "rejected") return false;
    return Boolean((state.identity && state.identity.subject === t.requester) || canOps());
  }

  function chip(text, tone, extra) {
    return e("span", { class: "chip " + (tone || "") + (extra ? " " + extra : "") }, text);
  }

  function badge(text, tone) {
    return e("span", { class: "badge " + (tone || "") }, text);
  }

  function statusTone(status) {
    const s = String(status || "");
    const low = s.toLowerCase();
    if (["succeeded", "approved", "valid", "active", "resolved_executed", "connected", "ok", "healthy", "reconciled", "matched", "verified", "allowed", "applied"].includes(low)) return "ok";
    if (["running", "planning", "received", "dispatched", "acked", "reconciling", "pending", "in_progress", "deployed"].includes(low)) return "info";
    if (["waiting_approval", "waiting_input", "waiting_budget", "waiting_registration", "canceling", "expired", "disconnected", "degraded", "pending_manual_reconciliation", "warning", "unverified", "retrying"].includes(low)) return "warn";
    if (["failed", "rejected", "canceled", "denied", "critical", "quarantined"].includes(low)) return "danger";
    return "";
  }

  function statusBadge(status) {
    return badge(humanStatus(status || "unknown"), statusTone(status));
  }

  function sideEffectTone(se) {
    const s = String(se || "").toUpperCase();
    if (s.includes("IRREVERSIBLE")) return "danger";
    if (s.includes("REVERSIBLE")) return "warn";
    if (s.includes("READ_ONLY")) return "ok";
    return "";
  }

  function sideEffectBadge(se) {
    const raw = String(se || "UNKNOWN");
    const up = raw.toUpperCase();
    let label = raw;
    if (up.includes("IRREVERSIBLE")) label = "不可逆写";
    else if (up.includes("REVERSIBLE")) label = "可逆写";
    else if (up.includes("READ_ONLY")) label = "只读";
    return badge(label, sideEffectTone(up));
  }

  function sensText(v) {
    const t = String(v === null || v === undefined ? "" : v);
    if (!t || t === "—") return "—";
    return /^S\d/i.test(t) ? t : "S" + t;
  }

  function riskBadge(risk, se) {
    if (se) return sideEffectBadge(se);
    const r = String(risk || "");
    if (r.includes("irreversible")) return badge("不可逆写 · 双人", "danger");
    if (r.includes("reversible")) return badge("可逆写 · 单人", "warn");
    if (r.includes("read")) return badge("只读", "ok");
    return badge(r || "未知风险", "");
  }

  function kv(k, v, mono) {
    const text = v === null || v === undefined || v === "" ? "—" : String(v);
    return e("div", { class: "kv" },
      e("div", { class: "k" }, k),
      e("div", { class: "v" + (mono ? " mono" : "") }, text)
    );
  }

  function fact(k, v, sub, cls) {
    return e("div", { class: "fact" + (cls ? " " + cls : "") },
      e("div", { class: "k" }, k),
      e("div", { class: "v" }, v),
      sub ? e("div", { class: "s" }, sub) : null
    );
  }

  function card(title, right, ...children) {
    return e("div", { class: "card" },
      title || right ? e("div", { class: "card-head" },
        e("div", { class: "card-title" }, title || ""),
        right || null
      ) : null,
      ...children
    );
  }

  function simpleTable(headers, rows, emptyText, opts) {
    const o = opts || {};
    return e("div", { class: "table-wrap" },
      e("table", { class: "table" + (o.compact ? " compact" : "") },
        e("thead", null, e("tr", null, headers.map((h) => e("th", null, h)))),
        e("tbody", null, rows.length
          ? rows.map((r) => e("tr", null, r.map((c) => e("td", null, c))))
          : e("tr", null, e("td", { colspan: headers.length }, e("div", { class: "empty" }, emptyText || "暂无数据"))))
      )
    );
  }

  function monoList(text) {
    return e("div", { class: "mono-list" }, text || "—");
  }

  function pillList(values) {
    const arr = Array.isArray(values) ? values : (values ? [values] : []);
    if (!arr.length) return e("span", { class: "muted tiny" }, "—");
    return e("div", { class: "pill-list" }, arr.map((v) => e("span", { class: "pill" }, String(v))));
  }

  function emptyBox(text) {
    return e("div", { class: "empty" }, text || "暂无数据");
  }

  function viewHead(title, sub, tags) {
    const t = tags || [];
    if (!t.length) return null;
    return e("div", { class: "page-tools" }, e("div", { class: "view-tags" }, t));
  }

  function routeButton(label, view, param, opts) {
    const o = opts || {};
    return e("button", {
      type: "button",
      class: "btn" + (o.sm ? " sm" : "") + (o.cls ? " " + o.cls : ""),
      disabled: o.disabled,
      title: o.title,
      dataset: { route: view, param: param || "", auditId: o.auditId || "" }
    }, label);
  }

  function actionButton(label, action, dataset, opts) {
    const o = opts || {};
    return e("button", {
      type: "button",
      id: o.id || null,
      class: "btn" + (o.sm ? " sm" : "") + (o.cls ? " " + o.cls : ""),
      disabled: o.disabled,
      title: o.title,
      dataset: Object.assign({ action: action }, dataset || {})
    }, label);
  }

  function readOnlyBanner() {
    if (!readOnly()) return null;
    return e("div", { class: "readonly-banner" },
      chip("只读", "violet"),
      e("span", null, "当前身份具备 auditor 只读角色：本视图不提供审批、急停、接管、结果判定、任务取消、break-glass 等任何写操作入口；所有查询结果由服务端按权限与敏感度裁剪。")
    );
  }

  function wsUrlFor(base) {
    let b = String(base || "").trim().replace(/\/+$/, "");
    if (b.startsWith("https://")) b = "wss://" + b.slice(8);
    else if (b.startsWith("http://")) b = "ws://" + b.slice(7);
    else if (!b.startsWith("ws://") && !b.startsWith("wss://")) throw new Error("地址需以 http://、https://、ws:// 或 wss:// 开头");
    if (!b.endsWith("/hub/v1/ws")) b += "/hub/v1/ws";
    return b;
  }

  function resetDataState() {
    stopMapAnimation();
    state.topology = { sessions: [], total: 0, available: true };
    state.mapView = { zoom: 1, panX: 0, panY: 0 };
    state.mapPulse = { queue: [], active: null, timer: null, replayTimer: null, lastStart: 0, lastLiveAt: 0, replayIdx: 0, seenSeq: 0, seenInit: false };
    state.events = [];
    state.latestSeq = 0;
    state.pipeline = {};
    state.tasks = [];
    state.approvals = [];
    state.unknown = [];
    state.audit = { records: [], chain: null };
    state.receipts = [];
    state.situation = {};
    state.situationDetail = null;
    state.memories = [];
    state.estop = [];
    state.takeovers = [];
    state.registry = { touchpoints: [], touchpoint_access: null };
    state.wsFeed = [];
    state.wsFeedSeq = 0;
    state.wsPushCount = 0;
    state.wsLastPushAt = 0;
    state.selectedReceiptId = "";
    state.receiptScroll = 0;
    state.auditFocus = "";
    state.auditScroll = 0;
    state.auditFilter = { event_type: "", task_id: "", keyword: "" };
    state.timelineStage = "";
    state.todoNotice = null;
    state.comments = {};
    state.conflicts = {};
    state.busy = {};
    state.bgReason = {};
    state.bgReveal = {};
    state.bgError = {};
    state.unknownResolution = {};
    state.unknownReason = {};
    state.unknownError = {};
    state.readonlyResult = {};
    state.readonlyError = {};
    state.takeoverReason = {};
    state.takeoverError = {};
    state.cancelReason = {};
    state.cancelError = {};
    state.tpTakeoverReason = {};
    state.tpError = {};
    state.estopForm = { scope: "global", target: "", reason: "", ack: false, phrase: "", error: "" };
    state.bridgeAdmin = { enabled: false, identity: null, peers: [], invitations: [], requests: [], joins: [], can_ops: false, can_approve: false };
    state.bridgeUi = {
      error: "", busy: false, inviteAck: false, inviteResult: null,
      join: { endpoint: "", code: "", depts: "it-ops", sens: "S1", note: "", confirm: false },
      manual: { peerId: "", coreId: "", endpoint: "", pubkey: "", depts: "it-ops", sens: "S1", note: "", enabled: true, confirm: false, fp: "" },
      edit: { peerId: "", depts: "", sens: "S1", note: "", enabled: true, confirm: false },
      toggle: { peerId: "", enabled: true, confirm: false },
      del: { peerId: "", typed: "" },
      quarantine: { peerId: "", mode: "quarantine", reason: "", confirm: false },
      joinReason: {}, joinError: {}, joinBusy: {}
    };
    state.modal = null;
    state.lastActionMessage = "";
    state.loaded = false;
    state.loadErrors = [];
    state.refreshing = false;
    state.pendingRefresh = false;
  }

  function openSocket(base, token) {
    return new Promise((resolve, reject) => {
      let ws;
      try {
        ws = new WebSocket(wsUrlFor(base));
      } catch (err) {
        reject(err);
        return;
      }
      let settled = false;
      const timer = window.setTimeout(() => {
        if (settled) return;
        settled = true;
        try { ws.close(); } catch (err) { void err; }
        reject(new Error("连接星门网关超时"));
      }, 8000);
      ws.onopen = () => {
        ws.send(JSON.stringify({
          v: "hub.v1",
          id: uid(),
          type: "client.hello",
          ts_ms: Date.now(),
          payload: {
            client_id: "console-web",
            client_type: "web",
            locale: "zh",
            idp_token: token,
            capabilities: { streaming: true, approval_ui: true, rich_media: false, push: true, async: true, max_message_bytes: 65536 }
          }
        }));
      };
      ws.onmessage = (ev) => {
        if (settled) return;
        let env;
        try { env = JSON.parse(ev.data); } catch (err) { return; }
        if (env.type === "server.welcome") {
          settled = true;
          window.clearTimeout(timer);
          resolve({ ws, welcome: env.payload || {} });
          return;
        }
        if (env.type === "error") {
          settled = true;
          window.clearTimeout(timer);
          const p = env.payload || {};
          const err = new Error(p.message || p.code || "登录失败");
          err.code = p.code || "";
          err.status = p.http_status || 0;
          try { ws.close(); } catch (err2) { void err2; }
          reject(err);
        }
      };
      ws.onerror = () => {
        if (settled) return;
        settled = true;
        window.clearTimeout(timer);
        reject(new Error("无法连接星门网关（请检查地址、TLS 证书与网络）"));
      };
      ws.onclose = (ev) => {
        if (settled) return;
        settled = true;
        window.clearTimeout(timer);
        if (ev.code === 4401) reject(new Error("认证失败：令牌无效或已过期"));
        else reject(new Error("星门网关连接已关闭（" + ev.code + "）"));
      };
    });
  }

  function updateWsStatus(kind, text) {
    const el = $("ws-status");
    const txt = $("ws-status-text");
    if (el) el.className = "ws-status " + (kind || "");
    if (txt) txt.textContent = text || "";
    state.wsConnected = kind === "connected";
  }

  function sendWS(type, payload, id) {
    if (!state.ws || state.ws.readyState !== WebSocket.OPEN) return false;
    state.ws.send(JSON.stringify({
      v: "hub.v1",
      id: id || uid(),
      type,
      ts_ms: Date.now(),
      session_id: state.sessionId,
      payload
    }));
    return true;
  }

  function subscribeAll() {
    sendWS("subscription.set", {
      topics: ["funnel", "tasks", "approvals", "audit", "situation", "notices"],
      filters: {}
    });
  }

  function scheduleReconnect() {
    if (!state.token || state.wsReconnectTimer) return;
    const delay = Math.min(5000, 500 * Math.pow(2, Math.min(state.wsAttempt, 4)));
    state.wsAttempt += 1;
    state.wsReconnectTimer = window.setTimeout(async () => {
      state.wsReconnectTimer = null;
      if (!state.token) return;
      try {
        const { ws, welcome } = await openSocket(state.base, state.token);
        applyWelcome(welcome, false);
        attachSocket(ws);
        updateWsStatus("connected", "WSS 已连接");
        subscribeAll();
        if (state.autoRefresh) refreshAll();
        if (!isTyping()) renderApp();
      } catch (err) {
        if (err && (err.code === "ERR_CN_AUTH_INVALID" || err.status === 401)) {
          sessionExpired("令牌无效或已过期");
          return;
        }
        updateWsStatus("error", "重连中…");
        scheduleReconnect();
      }
    }, delay);
  }

  function attachSocket(ws) {
    state.ws = ws;
    ws.onmessage = (ev) => {
      let env;
      try { env = JSON.parse(ev.data); } catch (err) { return; }
      if (!env || !env.type) return;
      if (env.type === "error") {
        const p = env.payload || {};
        if (p.code === "ERR_CN_AUTH_INVALID") sessionExpired("令牌无效或已过期");
        return;
      }
      if (env.type === "subscription.updated") {
        state.subscriptionId = (env.payload && env.payload.subscription_id) || "";
        return;
      }
      if (env.type === "subscription.push") {
        recordSubscriptionPush(env.payload || {});
        scheduleRefreshSoon();
        return;
      }
      if (["task.progress", "task.terminal", "approval.request", "approval.decided", "notice.proactive"].includes(env.type)) {
        recordProtocolPush(env.type, env.payload || {});
        scheduleRefreshSoon();
      }
    };
    ws.onclose = (ev) => {
      if (state.ws === ws) state.ws = null;
      if (!state.token) return;
      updateWsStatus("error", "WSS 已断开");
      if (ev.code === 4401) {
        sessionExpired("会话被服务端拒绝");
        return;
      }
      scheduleReconnect();
    };
    ws.onerror = () => {
      if (state.ws === ws) updateWsStatus("error", "WSS 连接异常");
    };
  }

  function applyWelcome(welcome, initial) {
    state.sessionId = welcome.session_id || "";
    state.identity = welcome.identity || null;
    state.permissions = welcome.permissions || {};
    state.capabilities = welcome.capabilities || null;
    state.degradations = welcome.degradations || [];
    state.wsAttempt = 0;
    if (initial) {
      resetDataState();
      const lv = $("login-view");
      const av = $("app-view");
      if (lv) lv.hidden = true;
      if (av) av.hidden = false;
    }
  }

  function stopTimers() {
    stopMapAnimation();
    if (state.pollTimer) { window.clearInterval(state.pollTimer); state.pollTimer = null; }
    if (state.tickTimer) { window.clearInterval(state.tickTimer); state.tickTimer = null; }
    if (state.refreshSoonTimer) { window.clearTimeout(state.refreshSoonTimer); state.refreshSoonTimer = null; }
    if (state.wsReconnectTimer) { window.clearTimeout(state.wsReconnectTimer); state.wsReconnectTimer = null; }
  }

  function startTimers() {
    stopTimers();
    state.pollTimer = window.setInterval(() => {
      if (state.token && state.autoRefresh) refreshAll();
    }, 2000);
    state.tickTimer = window.setInterval(() => tickCountdowns(), 1000);
  }

  function logout(message) {
    state.token = "";
    state.identity = null;
    state.permissions = {};
    resetDataState();
    state.route = { view: "map", param: "" };
    if (state.ws) {
      try {
        state.ws.onclose = null;
        state.ws.close();
      } catch (err) { void err; }
      state.ws = null;
    }
    stopTimers();
    updateWsStatus("", "未连接");
    setGlobalAlert("");
    const root = $("modal-root");
    clearNode(root);
    const loginView = $("login-view");
    const appView = $("app-view");
    if (loginView) loginView.hidden = false;
    if (appView) appView.hidden = true;
    const tokenInput = $("login-token");
    if (tokenInput) tokenInput.value = "";
    setLoginError(message || "");
    if (location.hash && location.hash !== "#/map") {
      try { history.replaceState(null, "", location.pathname + location.search + "#/map"); } catch (err) { void err; }
    }
  }

  function sessionExpired(reason) {
    if (!state.token) return;
    logout("会话已失效，请重新登录。" + (reason ? "（" + reason + "）" : ""));
  }

  async function api(path, options) {
    const opts = options || {};
    const headers = Object.assign({ Authorization: "Bearer " + state.token }, opts.headers || {});
    let body;
    if (opts.body !== undefined) {
      headers["Content-Type"] = "application/json";
      body = JSON.stringify(opts.body);
    }
    const controller = typeof AbortController !== "undefined" ? new AbortController() : null;
    const timer = controller ? window.setTimeout(() => controller.abort(), 12000) : null;
    let resp;
    try {
      resp = await fetch(state.base + path, { method: opts.method || "GET", headers, body, cache: "no-store", signal: controller ? controller.signal : undefined });
    } catch (err) {
      const aborted = Boolean(controller && controller.signal.aborted);
      throw new ApiError(0, { code: aborted ? "TIMEOUT" : "NETWORK_ERROR", message: aborted ? "请求超时（12s）" : "网络请求失败：" + (err && err.message ? err.message : String(err)) });
    } finally {
      if (timer) window.clearTimeout(timer);
    }
    const text = await resp.text();
    let data = null;
    if (text) {
      try { data = JSON.parse(text); } catch (err) { data = { raw: text }; }
    }
    if (resp.status === 401) {
      sessionExpired("HTTP 401");
      throw new ApiError(401, data || {});
    }
    if (!resp.ok) throw new ApiError(resp.status, data || {});
    return data;
  }

  function scheduleRefreshSoon() {
    if (!state.token || !state.autoRefresh) return;
    if (state.refreshSoonTimer) return;
    state.refreshSoonTimer = window.setTimeout(() => {
      state.refreshSoonTimer = null;
      refreshAll();
    }, 120);
  }

  async function refreshAll() {
    if (!state.token) return;
    if (state.refreshing) {
      state.pendingRefresh = true;
      return;
    }
    state.refreshing = true;
    try {
      const paths = {
        pipeline: "/hub/v1/pipeline",
        events: "/hub/v1/events?limit=120",
        tasks: "/hub/v1/tasks",
        approvals: "/hub/v1/approvals",
        unknown: "/hub/v1/unknown",
        audit: "/hub/v1/audit?limit=300",
        situation: "/hub/v1/situation",
        memories: "/hub/v1/memories?limit=60",
        estop: "/hub/v1/estop",
        takeover: "/hub/v1/takeover",
        receipts: "/hub/v1/receipts?limit=150",
        registry: "/hub/v1/registry",
        bridgeOverview: "/hub/v1/bridge-admin/overview",
        topology: "/hub/v1/topology"
      };
      const keys = Object.keys(paths);
      const results = await Promise.allSettled(keys.map((k) => api(paths[k])));
      const failed = [];
      for (let i = 0; i < keys.length; i += 1) {
        const key = keys[i];
        const res = results[i];
        if (res.status !== "fulfilled") {
          if (res.reason && res.reason.status === 401) return;
          if ((key === "bridgeOverview" || key === "topology") && res.reason && (res.reason.status === 404 || res.reason.code === "ERR_CN_NOT_FOUND")) {
            if (key === "topology") state.topology = { sessions: [], total: 0, available: false };
            continue;
          }
          failed.push(key + "(" + ((res.reason && (res.reason.code || res.reason.status)) || "ERR") + ")");
          continue;
        }
        const data = res.value || {};
        if (key === "pipeline") state.pipeline = data;
        else if (key === "events") {
          state.events = data.events || [];
          state.latestSeq = data.latest_seq || 0;
        } else if (key === "tasks") state.tasks = data.tasks || [];
        else if (key === "approvals") state.approvals = data.approvals || [];
        else if (key === "unknown") state.unknown = data.unknown_queue || [];
        else if (key === "audit") state.audit = data;
        else if (key === "situation") {
          state.situationDetail = data;
          state.situation = data.situation || {};
        } else if (key === "memories") state.memories = data.memories || [];
        else if (key === "estop") state.estop = data.estop || [];
        else if (key === "takeover") state.takeovers = data.takeovers || [];
        else if (key === "receipts") state.receipts = data.receipts || [];
        else if (key === "registry") {
          state.registry = { touchpoints: data.touchpoints || [], touchpoint_access: data.touchpoint_access || null };
        } else if (key === "bridgeOverview") {
          state.bridgeAdmin = {
            enabled: data.enabled !== false,
            identity: data.identity || null,
            peers: Array.isArray(data.peers) ? data.peers : [],
            invitations: Array.isArray(data.invitations) ? data.invitations : [],
            requests: Array.isArray(data.requests) ? data.requests : [],
            joins: Array.isArray(data.joins) ? data.joins : [],
            connected_peers: data.connected_peers || 0,
            quarantined_peers: data.quarantined_peers || [],
            can_ops: Boolean(data.can_ops),
            can_approve: Boolean(data.can_approve)
          };
        } else if (key === "topology") {
          state.topology = { sessions: Array.isArray(data.sessions) ? data.sessions : [], total: Number(data.total || 0), available: true };
        }
      }
      if (!state.selectedReceiptId && state.receipts.length > 0) state.selectedReceiptId = state.receipts[0].receipt_id;
      if (state.audit.records && state.audit.records.length > 0) {
        const ids = new Set(state.audit.records.map((r) => r.audit_id));
        if (state.auditFocus && !ids.has(state.auditFocus)) state.auditFocus = "";
      }
      state.loaded = true;
      state.loadErrors = failed;
      noteNewMapEvents();
      if (!isTyping()) scheduleRender();
    } finally {
      state.refreshing = false;
      if (state.pendingRefresh) {
        state.pendingRefresh = false;
        if (state.autoRefresh) scheduleRefreshSoon();
      }
    }
  }

  function taskById(id) {
    return state.tasks.find((t) => t.task_id === id) || null;
  }

  function effectiveApprovalStatus(a) {
    if (!a) return "unknown";
    if (a.status === "pending" && a.expires_at_ms && Number(a.expires_at_ms) <= Date.now()) return "expired";
    return a.status || "unknown";
  }

  function receiptsForTask(id) {
    return state.receipts.filter((r) => r.task_id === id);
  }

  function approvalsForTask(id) {
    return state.approvals.filter((a) => a.task_id === id);
  }

  function auditForTask(id) {
    return (state.audit.records || []).filter((r) => r.task_id === id).sort((a, b) => (b.seq || 0) - (a.seq || 0));
  }

  function unknownsForTask(id) {
    return state.unknown.filter((u) => u.task_id === id);
  }

  function pendingUnknowns() {
    return state.unknown.filter((u) => u.status === "pending_manual_reconciliation");
  }

  function activeTakeoverForTask(taskId) {
    const t = taskById(taskId);
    for (const r of state.takeovers) {
      if (r.scope === "task" && r.target === taskId) return r;
      if (r.scope === "touchpoint" && t) {
        if (t.source_touchpoint === r.target) return r;
        if ((t.steps || []).some((st) => st.touchpoint_id === r.target)) return r;
      }
    }
    return null;
  }

  function activeTakeoverForTouchpoint(tpId) {
    return state.takeovers.find((r) => r.scope === "touchpoint" && r.target === tpId) || null;
  }

  function findEstop(scope, target) {
    return state.estop.find((r) => r.scope === scope && (scope === "global" || r.target === (target || ""))) || null;
  }

  function currentCoreId() {
    const b = state.pipeline && state.pipeline.bridge;
    const idn = (state.bridgeAdmin && state.bridgeAdmin.identity) || (b && b.identity) || null;
    return String((idn && idn.core_id) || (b && b.core_id) || (state.pipeline && state.pipeline.core_id) || "");
  }

  function currentBridgeId() {
    const b = state.pipeline && state.pipeline.bridge;
    const idn = (state.bridgeAdmin && state.bridgeAdmin.identity) || (b && b.identity) || null;
    return String((idn && idn.bridge_id) || (b && b.bridge_id) || "");
  }

  function sensRank(v) {
    const s = String(v || "S0").toUpperCase();
    if (s === "S3") return 3;
    if (s === "S2") return 2;
    if (s === "S1") return 1;
    return 0;
  }

  function peerSituationView(p) {
    const s = p && p.situation_summary;
    if (!s) return null;
    const cap = sensRank((state.identity && state.identity.max_sensitivity) || "S0");
    const need = sensRank(s.max_sensitivity || "S0");
    const base = {
      generatedAtMs: Number(s.generated_at_ms || p.situation_pulled_at_ms || 0),
      readOnly: s.read_only !== false,
      maxSensitivity: s.max_sensitivity || "—",
      depts: Array.isArray(s.depts) ? s.depts : []
    };
    if (cap < need) return Object.assign(base, { trimmed: true, reason: "cap", counts: null, systems: [], hiddenSystems: 0 });
    const all = Array.isArray(s.systems) ? s.systems : [];
    const systems = all.filter((x) => sensRank((x && x.sensitivity) || s.max_sensitivity || "S0") <= cap);
    const hidden = all.length - systems.length;
    const raw = s.counts || {};
    const counts = {
      systems: raw.systems !== undefined ? raw.systems : systems.length,
      entities: raw.entities !== undefined ? raw.entities : 0,
      anomalies: raw.anomalies !== undefined ? raw.anomalies : 0,
      active_anomalies: raw.active_anomalies !== undefined ? raw.active_anomalies : 0
    };
    return Object.assign(base, { trimmed: hidden > 0, reason: hidden > 0 ? "system_cap" : "", counts: counts, systems: systems, hiddenSystems: hidden, anomaliesBySeverity: s.anomalies_by_severity || {} });
  }

  function peerSituationLine(p) {
    const sv = peerSituationView(p);
    if (!sv) return "对端态势 未同步";
    if (sv.trimmed && !sv.counts) return "对端态势 已裁剪";
    const c = sv.counts || {};
    return "对端态势 系统" + (c.systems || 0) + "·实体" + (c.entities || 0) + "·异常" + (c.anomalies || 0) + (sv.trimmed ? "·裁剪" : "");
  }

  function todoItems() {
    const items = [];
    for (const a of state.approvals) {
      const eff = effectiveApprovalStatus(a);
      if (eff !== "pending") continue;
      const summary = a.trimmed ? "内容已裁剪 · 待揭示" : (a.request_summary || a.impact || "等待审批决定");
      items.push({
        key: "approval:" + a.approval_id,
        type: "approval",
        approval: a,
        taskId: a.task_id,
        title: "审批 · " + (a.tool_name || "工具调用"),
        sub: summary,
        meta: a.expires_at_ms ? e("span", { class: "countdown mono tiny", dataset: { deadline: a.expires_at_ms } }, remainShort(a.expires_at_ms)) : "待审批",
        tone: a.trimmed ? "violet" : "warn"
      });
    }
    const unknownTaskIds = new Set();
    for (const u of pendingUnknowns()) {
      unknownTaskIds.add(u.task_id);
      items.push({
        key: "unknown:" + u.task_id + ":" + u.step_id,
        type: "unknown",
        record: u,
        taskId: u.task_id,
        title: "结果判定 · " + (u.tool_name || "工具"),
        sub: u.reason ? shortText(u.reason, 48) : "结果待确认，等待人工判定",
        meta: "接管 + 判定",
        tone: "danger"
      });
    }
    for (const r of state.takeovers) {
      if (r.scope === "task" && unknownTaskIds.has(r.target) && pendingUnknowns().some((u) => u.task_id === r.target)) continue;
      items.push({
        key: "takeover:" + r.scope + ":" + r.target,
        type: "takeover",
        takeover: r,
        taskId: r.scope === "task" ? r.target : "",
        title: "接管中 · " + takeoverTitle(r),
        sub: (r.actor || "") + " · " + (r.reason || "手动接管"),
        meta: "手动接管",
        tone: "violet"
      });
    }
    for (const t of state.tasks) {
      if (t.status !== "waiting_budget") continue;
      items.push({
        key: "task:" + t.task_id,
        type: "budget",
        taskId: t.task_id,
        title: "预算暂停",
        sub: t.budget_reason || "任务预算超限，等待延期或终止",
        meta: "预算暂停",
        tone: "warn"
      });
    }
    for (const r of (state.bridgeAdmin && state.bridgeAdmin.requests) || []) {
      if (!r || r.status !== "pending") continue;
      items.push({
        key: "bridgejoin:" + r.request_id,
        type: "bridge_join",
        bridgeJoin: r,
        taskId: "",
        title: "建桥申请 · " + (r.origin_core_id || r.origin_bridge_id || "对端星核"),
        sub: [r.origin_endpoint || "—", "范围 " + ((r.allowed_depts || []).join("、") || "—") + " · " + (r.max_sensitivity || "—")].join(" · "),
        meta: "建桥申请",
        tone: "info"
      });
    }
    return items;
  }

  function todoCount() {
    return todoItems().length;
  }

  function touchpointViews() {
    const regs = (state.registry && state.registry.touchpoints) || [];
    const accessList = (state.registry && state.registry.touchpoint_access && state.registry.touchpoint_access.expected_touchpoints) || [];
    const byId = {};
    const bridgeIds = new Set();
    for (const r of regs) {
      if (r && r.touchpoint_id && r.kind === "bridge") bridgeIds.add(r.touchpoint_id);
    }
    const bInfo = (state.pipeline && state.pipeline.bridge) || null;
    if (bInfo && bInfo.identity && bInfo.identity.touchpoint_id) bridgeIds.add(bInfo.identity.touchpoint_id);
    for (const r of regs) {
      if (!r || !r.touchpoint_id || r.kind === "bridge" || bridgeIds.has(r.touchpoint_id)) continue;
      byId[r.touchpoint_id] = { id: r.touchpoint_id, reg: r, access: null, conn: null };
    }
    for (const a of accessList) {
      if (!a || !a.touchpoint_id || a.kind === "bridge" || bridgeIds.has(a.touchpoint_id)) continue;
      if (!byId[a.touchpoint_id]) byId[a.touchpoint_id] = { id: a.touchpoint_id, reg: null, access: null, conn: null };
      byId[a.touchpoint_id].access = a;
    }
    const conns = (state.pipeline && state.pipeline.connections) || [];
    for (const c of conns) {
      if (c && byId[c.touchpoint_id]) byId[c.touchpoint_id].conn = c;
    }
    return Object.values(byId).sort((a, b) => a.id.localeCompare(b.id));
  }

  function tpQuarantined(v) {
    return Boolean((v.reg && v.reg.quarantined) || (v.access && v.access.quarantined));
  }

  function tpKindText(v) {
    if (v.reg && v.reg.builtin) return "内置/自锚";
    if (v.access && v.access.builtin) return "内置/自锚";
    return "外部锚";
  }

  function bridgeInfo() {
    const b = (state.pipeline && state.pipeline.bridge) || null;
    if (b && b.enabled !== false) return b;
    const ba = state.bridgeAdmin || {};
    if (ba.enabled && (ba.identity || (Array.isArray(ba.peers) && ba.peers.length))) {
      return {
        enabled: true, identity: ba.identity, peers: ba.peers || [], connected_peers: ba.connected_peers || 0,
        quarantined_peers: ba.quarantined_peers || [],
        bridge_id: (ba.identity && ba.identity.bridge_id) || "", core_id: (ba.identity && ba.identity.core_id) || ""
      };
    }
    return null;
  }

  function bridgePeers() {
    const b = bridgeInfo();
    return (b && Array.isArray(b.peers)) ? b.peers : [];
  }

  function bridgePeerStateText(p) {
    if (!p) return "—";
    if (p.quarantined) return "已隔离";
    if (p.enabled === false) return "已禁用";
    if (p.connected) return "已连接";
    return "已断开";
  }

  function bridgeStateTone(p) {
    if (!p) return "warn";
    if (p.quarantined) return "danger";
    if (p.enabled === false) return "outline";
    if (p.connected) return "ok";
    return "warn";
  }

  function bridgeAdminData() {
    return state.bridgeAdmin || {};
  }

  function bridgeIdentityView() {
    const ba = bridgeAdminData();
    if (ba.identity && ba.identity.fingerprint) return ba.identity;
    const info = bridgeInfo();
    if (info && info.identity) return info.identity;
    return null;
  }

  function bridgePeersAdmin() {
    const ba = bridgeAdminData();
    if (Array.isArray(ba.peers) && (ba.peers.length || ba.enabled)) return ba.peers;
    return bridgePeers();
  }

  function bridgeCatalogText(p) {
    const cat = p && p.catalog;
    if (!cat || !Array.isArray(cat.skills) || !cat.skills.length) return "—";
    return cat.skills.slice(0, 4).map((s) => (s.skill_id || "skill") + "@" + (s.version || "?")).join("、");
  }

  function bridgeOriginText(origin) {
    if (origin === "invite") return "邀请建桥";
    if (origin === "manual") return "手动 Pin";
    if (origin === "config") return "配置文件";
    return origin || "—";
  }

  function bridgeJoinStatusText(s) {
    if (s === "pending") return "等待对端审批";
    if (s === "approved") return "已批准并建桥";
    if (s === "rejected") return "已拒绝";
    return s || "—";
  }

  function bridgeJoinStatusTone(s) {
    if (s === "approved") return "ok";
    if (s === "rejected") return "danger";
    return "warn";
  }

  function bridgeInviteStatusText(s) {
    if (s === "issued") return "待使用";
    if (s === "pending") return "建桥请求待审批";
    if (s === "used") return "已使用";
    if (s === "rejected") return "已拒绝（失效）";
    if (s === "expired") return "已过期";
    if (s === "revoked") return "已撤销";
    return s || "—";
  }

  function splitDepts(v) {
    return String(v || "").split(/[,，\s]+/).map((x) => x.trim()).filter(Boolean);
  }

  function tpStatus(v) {
    if (tpQuarantined(v)) return "quarantined";
    if (v.reg && v.reg.connected) return "active";
    if (v.conn && v.conn.state === "active") return "active";
    if (v.access && v.access.status) return v.access.status;
    if (v.reg) return "disconnected";
    return "waiting_registration";
  }

  function tpConnected(v) {
    if (tpQuarantined(v)) return false;
    return Boolean((v.reg && v.reg.connected) || (v.conn && v.conn.state === "active") || (v.access && v.access.connected));
  }

  function defaultTouchpointId() {
    const list = touchpointViews();
    return list.length ? list[0].id : "";
  }

  function parseHash() {
    let raw = String(location.hash || "").replace(/^#\/?/, "");
    let focus = "";
    const q = raw.indexOf("?");
    if (q >= 0) {
      const query = raw.slice(q + 1);
      raw = raw.slice(0, q);
      for (const pair of query.split("&")) {
        const [k, v] = pair.split("=");
        if (k === "focus" && v) {
          try { focus = decodeURIComponent(v); } catch (err) { focus = v; }
        }
      }
    }
    let parts = raw.split("/").filter((x) => x !== "").map((x) => {
      try { return decodeURIComponent(x); } catch (err) { return x; }
    });
    let view = parts[0] || "map";
    let param = parts[1] || "";
    const aliases = { overview: ["map", ""], running: ["map", ""], events: ["module", "events-funnel"], tasks: ["module", "orchestration"], approvals: ["todo", ""], audit: ["module", "audit-evidence"], unknown: ["module", "reconcile-unknown"], situation: ["module", "situation-memory"], governance: ["manage", "policy"] };
    if (aliases[view]) {
      param = aliases[view][1];
      view = aliases[view][0];
    }
    let pendingEstop = false;
    if (view === "estop") {
      view = "map";
      param = "";
      pendingEstop = true;
    }
    if (!["map", "todo", "timeline", "touchpoint", "module", "manage"].includes(view)) {
      view = "map";
      param = "";
    }
    if (view === "module" && !MODULE_MAP[param]) param = "events-funnel";
    if (view === "manage" && !MANAGE_MAP[param]) param = "policy";
    if (view === "touchpoint" && !param) param = defaultTouchpointId();
    if (focus) state.auditFocus = focus;
    return { view, param, pendingEstop };
  }

  function routeHash(view, param) {
    if (view === "map") return "#/map";
    if (view === "todo") return param ? "#/todo/" + encodeURIComponent(param) : "#/todo";
    if (view === "timeline") return param ? "#/timeline/" + encodeURIComponent(param) : "#/timeline";
    if (view === "touchpoint") return "#/touchpoint/" + encodeURIComponent(param || "");
    if (view === "module") return "#/module/" + encodeURIComponent(param || "events-funnel");
    if (view === "manage") return "#/manage/" + encodeURIComponent(param || "policy");
    return "#/map";
  }

  function go(view, param) {
    const h = routeHash(view, param || "");
    if (location.hash === h) {
      applyRoute();
      return;
    }
    location.hash = h;
  }

  function applyRoute() {
    const parsed = parseHash();
    if (parsed.view !== "todo" || !parsed.param || (state.todoNotice && parsed.param !== state.todoNotice.to)) state.todoNotice = null;
    if (parsed.view !== "timeline" || state.route.view !== "timeline" || state.route.param !== parsed.param) state.timelineStage = "";
    state.route = { view: parsed.view, param: parsed.param };
    if (parsed.pendingEstop) {
      if (!readOnly()) openEstopModal("global", "");
    }
    if (state.modal && state.modal.type === "gate" && parsed.view !== "manage") state.modal = null;
    if (!state.token) return;
    renderApp();
    const root = $("view-root");
    if (root) root.scrollTop = 0;
  }

  function selectedModuleId() {
    const id = state.route.param;
    return MODULE_MAP[id] ? id : "events-funnel";
  }

  function selectedManageId() {
    const id = state.route.param;
    return MANAGE_MAP[id] ? id : "policy";
  }

  function selectedTouchpointId() {
    const list = touchpointViews();
    if (!list.length) return "";
    if (state.route.param && list.some((x) => x.id === state.route.param)) return state.route.param;
    return list[0].id;
  }

  function selectedTimelineTask() {
    if (state.route.param) {
      const hit = taskById(state.route.param);
      if (hit) return hit;
    }
    const sorted = state.tasks.slice().sort((a, b) => (b.updated_at_ms || 0) - (a.updated_at_ms || 0));
    return sorted[0] || null;
  }

  function moduleTitleForAudit(ev) {
    switch (ev) {
      case "funnel":
      case "trigger": return "事件与漏斗";
      case "intent":
      case "assembly":
      case "budget":
        return "任务与编排";
      case "approval": return "审批";
      case "command": return "命令与回执";
      case "receipt": return "回执与对账";
      case "reconcile":
      case "unknown": return "对账与结果判定";
      case "takeover": return "接管";
      case "estop": return "急停控制";
      case "situation":
      case "memory": return "态势与记忆";
      case "audit": return "审计与证据";
      default: return ev || "审校";
    }
  }

  function eventHuman(ev) {
    const name = String((ev && ev.event_type) || "事件");
    const map = {
      "os.unit.failed": "单元失败", "os.service.abnormal_restart": "服务异常重启", "alert.raised": "告警触发",
      "cmdb.sync": "配置同步", "governance.wakeup_limit": "唤醒配额告警", "governance.cert_expiry": "证书到期提醒",
      "governance.receipt_anomaly": "回执异常告警", "alert.resolved": "告警恢复", "ticket.updated": "工单更新",
      "bridge.peer.connected": "星桥已连接", "bridge.peer.disconnected": "星桥断开",
      "bridge.peer.quarantined": "星桥对端已隔离", "bridge.peer.unquarantined": "星桥对端解除隔离",
      "self.cert.expiring": "自检证书到期", "self.disk.recovered": "磁盘恢复", "self.disk.watermark": "磁盘水位告警",
      "self.log.growth_anomaly": "日志增长异常", "self.log.growth_recovered": "日志增长恢复",
      "self.port.recovered": "端口恢复", "self.port.unhealthy": "端口异常",
      "self.process.unavailable": "自检进程缺失", "self.store.pressure": "存储压力告警", "self.store.recovered": "存储恢复"
    };
    const label = map[name] || name;
    return ev && ev.entity_id ? label + " · " + ev.entity_id : label;
  }

  function auditToFeed(r, source) {
    const ev = r.event_type || "audit";
    const dec = r.decision || "";
    const taskId = r.task_id || "";
    const kind = eventLabel(ev);
    let from = "星核";
    let to = "审计";
    let tone = "";
    let nodes = ["audit-evidence"];
    if (ev === "command") { from = "星核"; to = "星锚"; tone = "info"; nodes = ["orchestration", "command-receipt"]; }
    else if (ev === "receipt") { from = "星锚"; to = "星核"; tone = "warn"; nodes = ["command-receipt"]; }
    else if (ev === "reconcile") { from = "对账"; to = "回执/待判定"; tone = "violet"; nodes = ["reconcile-unknown"]; }
    else if (ev === "takeover") { from = "人工"; to = "任务"; tone = "violet"; nodes = ["orchestration", "reconcile-unknown"]; }
    else if (ev === "estop") { from = "急停"; to = "全局"; tone = "danger"; nodes = ["orchestration", "events-funnel"]; }
    else if (ev === "approval") { from = "任务"; to = "审批"; tone = "warn"; nodes = ["approval", "orchestration"]; }
    else if (ev === "intent" || ev === "assembly") { from = "事件"; to = "任务"; tone = "info"; nodes = ["orchestration"]; }
    else if (ev === "admin") { from = "控制台"; to = "审计"; nodes = ["storage-runtime", "audit-evidence"]; }
    else if (ev === "auth") { from = "星门"; to = "审计"; nodes = ["storage-runtime", "audit-evidence"]; }
    else if (ev === "funnel") { from = "事件"; to = "漏斗"; tone = "info"; nodes = ["events-funnel"]; }
    else if (ev === "situation") { from = "事件"; to = "态势"; nodes = ["situation-memory"]; }
    else if (ev === "memory") { from = "任务"; to = "记忆"; nodes = ["situation-memory"]; }
    let link = { view: "module", param: "audit-evidence", auditId: r.audit_id || "" };
    if (taskId) link = { view: "timeline", param: taskId };
    else if (r.touchpoint_id) link = { view: "touchpoint", param: r.touchpoint_id };
    return {
      id: (source === "ws" ? "ws-audit-" : "hist-") + (r.audit_id || Math.random().toString(36).slice(2)),
      ts: r.timestamp_ms || Date.now(),
      kind,
      title: auditPhrase(r),
      type: "",
      ref: "",
      from,
      to,
      status: humanStatus(dec),
      tone,
      source: source || "hist",
      taskId,
      auditId: r.audit_id || "",
      touchpointId: r.touchpoint_id || "",
      eventType: ev,
      link,
      nodes,
      noise: ev === "degradation"
    };
  }

  function historyFeed() {
    const recs = (state.audit.records || []).slice().sort((a, b) => (b.seq || 0) - (a.seq || 0)).slice(0, 30);
    return recs.map((r) => auditToFeed(r, "hist")).filter((it) => !it.noise);
  }

  function eventsFeed() {
    const list = (state.events || []).slice().sort((a, b) => (b.seq || 0) - (a.seq || 0)).slice(0, 12);
    return list.map((ev) => {
      const ts = ev.occurred_at_ms || ev.received_at_ms || 0;
      const isHigh = String(ev.priority || "").toUpperCase() === "HIGH";
      return {
        id: "evt-" + (ev.seq || ev.event_id || ts),
        ts,
        kind: "事件",
        title: eventHuman(ev),
        type: "",
        ref: "",
        from: ev.source || "事件源",
        to: ev.touchpoint_id || "星核",
        status: (isHigh ? "高优先级" : "普通") + " · " + (ev.sensitivity || "—") + (ev.trimmed ? " · 已裁剪" : ""),
        tone: isHigh ? "warn" : "info",
        source: "event",
        taskId: "",
        link: { view: "module", param: "events-funnel" },
        nodes: ["events-funnel"]
      };
    });
  }

  function feedItems() {
    const live = state.wsFeed.filter((it) => !it.noise).slice(0, 40);
    const hist = historyFeed();
    const evts = eventsFeed();
    const merged = live.concat(hist, evts);
    merged.sort((a, b) => (b.ts || 0) - (a.ts || 0));
    return merged.slice(0, 10);
  }

  function recordSubscriptionPush(p) {
    const topic = p.topic || "";
    const d = p.data || {};
    const now = Date.now();
    let item = null;
    if (topic === "funnel") {
      const name = d.name || "funnel";
      const val = d.value;
      const delta = Number(d.delta || 0);
      if (state.pipeline && state.pipeline.funnel) state.pipeline.funnel[name] = val;
      item = {
        ts: now, kind: "漏斗", title: "漏斗更新 · " + (FUNNEL_LABELS[name] || name) + " " + val, type: "", ref: "",
        from: "事件", to: "漏斗", status: delta ? (delta > 0 ? "+" : "") + delta : "",
        tone: "info", link: { view: "module", param: "events-funnel" }, nodes: ["events-funnel"]
      };
    } else if (topic === "tasks") {
      const taskId = d.task_id || "—";
      const st = d.state || d.status || "updated";
      const taken = Boolean(d.taken_over || d.takeover_paused);
      const steps = Array.isArray(d.steps) ? d.steps : [];
      const reconciling = steps.some((s) => s.status === "reconciling" || s.status === "unknown") || Boolean(d.taken_over);
      let to = "执行";
      let tone = "info";
      let node = "orchestration";
      if (st === "waiting_approval") { to = "审批"; tone = "warn"; node = "approval"; }
      else if (taken || st === "reconciling" || reconciling) { to = "对账"; tone = "violet"; node = "reconcile-unknown"; }
      else if (["succeeded", "failed", "canceled", "rejected"].includes(st)) { to = "完成"; tone = statusTone(st); node = "audit-evidence"; }
      item = {
        ts: now, kind: "任务", title: "任务" + humanStatus(st) + (taken ? " · 接管中" : ""), type: "", ref: "",
        from: "任务", to, status: "",
        tone: tone || "", link: { view: "timeline", param: taskId }, taskId,
        touchpointId: d.source_touchpoint || (taskById(taskId) ? taskById(taskId).source_touchpoint : "") || "",
        nodes: ["orchestration", node]
      };
    } else if (topic === "approvals") {
      const id = d.approval_id || "—";
      const st = d.status || "updated";
      item = {
        ts: now, kind: "审批", title: "审批 · " + (d.tool_name || "工具") + " " + humanStatus(st), type: "", ref: "",
        from: "任务", to: "审批", status: humanStatus(st),
        tone: st === "approved" ? "ok" : st === "rejected" ? "danger" : "warn",
        link: { view: "todo", param: "approval:" + id }, taskId: d.task_id || "",
        touchpointId: (taskById(d.task_id || "") ? taskById(d.task_id).source_touchpoint : "") || "",
        nodes: ["approval", "orchestration"]
      };
    } else if (topic === "audit") {
      item = auditToFeed(Object.assign({ timestamp_ms: now }, d), "ws");
    } else if (topic === "situation") {
      item = {
        ts: now, kind: "态势", title: "态势更新", type: "", ref: "",
        from: "事件", to: "态势", status: "", tone: "violet",
        mapTopic: "situation",
        link: { view: "module", param: "situation-memory" }, nodes: ["events-funnel", "situation-memory"]
      };
    }
    if (item) pushFeed(item);
  }

  function recordProtocolPush(type, p) {
    const taskId = p.task_id || (p.refs && String(p.refs).includes("task:") ? "" : "");
    let link = { view: "map", param: "" };
    if (taskId) link = { view: "timeline", param: taskId };
    else if (p.approval_id) link = { view: "todo", param: "approval:" + p.approval_id };
    else if (type.startsWith("approval")) link = { view: "todo", param: "" };
    const label = type === "task.progress" ? "任务进度" : type === "task.terminal" ? "任务结束" : type === "approval.request" ? "待审批" : type === "approval.decided" ? "审批决定" : "通知";
    pushFeed({
      ts: Date.now(), kind: type.startsWith("approval") ? "审批" : (type.startsWith("task") ? "任务" : "通知"),
      title: label, type: "", ref: "",
      from: "星门", to: "控制台", status: (p.title || (p.status ? humanStatus(p.status) : "")), tone: "info",
      mapTopic: "gateway",
      link, taskId: p.task_id || "", nodes: ["storage-runtime", "orchestration"]
    });
  }

  function pushFeed(item) {
    item.id = item.id || "ws-" + (++state.wsFeedSeq);
    item.ts = item.ts || Date.now();
    item.source = "ws";
    state.wsFeed.unshift(item);
    if (state.wsFeed.length > 60) state.wsFeed.length = 60;
    state.wsPushCount += 1;
    state.wsLastPushAt = item.ts;
    noteMapLiveItem(item);
    if (state.token && state.route.view === "map" && !isTyping()) {
      scheduleRender();
      if (!item.noise) flashMapNodes(item.nodes || []);
    }
  }

  function flashMapNodes(ids) {
    for (const id of ids) {
      const nodes = document.querySelectorAll('[data-map-node="' + String(id).replace(/"/g, "") + '"]');
      nodes.forEach((n) => {
        n.classList.remove("flash");
        void n.offsetWidth;
        n.classList.add("flash");
        window.setTimeout(() => n.classList.remove("flash"), 1300);
      });
    }
  }

  function tickCountdowns() {
    document.querySelectorAll(".countdown").forEach((el) => {
      const deadline = Number(el.dataset.deadline);
      if (!deadline) return;
      el.textContent = remainShort(deadline);
    });
  }

  function updateWsStatusDom() {
    const el = $("ws-status");
    const txt = $("ws-status-text");
    if (!el || !txt) return;
    if (state.wsConnected) {
      el.className = "ws-status connected";
      txt.textContent = "WSS 已连接";
    } else if (state.token) {
      el.className = "ws-status error";
      txt.textContent = "WSS 重连中";
    } else {
      el.className = "ws-status";
      txt.textContent = "未连接";
    }
  }

  function crumbForRoute() {
    const view = state.route.view;
    const meta = VIEW_META[view] || VIEW_META.map;
    let layer = meta[0];
    let title = meta[1];
    if (view === "touchpoint") {
      const id = selectedTouchpointId();
      title = id ? "星锚 · " + id : "星锚详情";
    } else if (view === "module") {
      const m = MODULE_MAP[selectedModuleId()];
      title = "模块 · " + m.name;
    } else if (view === "manage") {
      const m = MANAGE_MAP[selectedManageId()];
      title = "管理 · " + m.name;
    }
    return { layer, title };
  }

  function updateShell() {
    const identity = state.identity;
    const chipEl = $("identity-chip");
    if (chipEl) {
      clearNode(chipEl);
      if (identity) {
        const subject = identity.subject || "unknown";
        chipEl.appendChild(e("div", { class: "avatar" }, subject.slice(0, 1).toUpperCase()));
        chipEl.appendChild(e("div", { class: "identity-text" },
          e("div", { class: "identity-name" }, subject + (readOnly() ? " · 只读" : "")),
          e("div", { class: "identity-role" }, (roles().join(" / ") || "无角色") + " · " + (identity.dept_id || "无部门"))
        ));
        chipEl.appendChild(e("span", { class: "sens-pill" + (readOnly() ? " readonly" : "") }, "上限 " + (identity.max_sensitivity || "S0")));
      }
    }
    const estopBtn = $("estop-open-btn");
    if (estopBtn) {
      estopBtn.disabled = readOnly();
      estopBtn.title = readOnly() ? "auditor 只读视图不含急停" : "打开急停控制（全局 / 域 / 星锚 / 任务）";
      estopBtn.classList.toggle("active", state.estop.length > 0);
    }
    const estopCountEl = $("estop-count");
    if (estopCountEl) {
      estopCountEl.hidden = state.estop.length === 0;
      estopCountEl.textContent = String(state.estop.length);
    }
    const count = todoCount();
    const nc = $("nav-todo-count");
    if (nc) {
      nc.textContent = String(count);
      nc.classList.toggle("hot", count > 0);
    }
    const pc = $("todo-pill-count");
    if (pc) pc.textContent = String(count);
    const pill = $("todo-pill");
    if (pill) pill.classList.toggle("clear", count === 0);
    const homeBtn = $("map-home-btn");
    if (homeBtn) homeBtn.hidden = state.route.view === "map";
    const cr = crumbForRoute();
    const titleEl = $("view-title");
    if (titleEl) titleEl.textContent = cr.title;
    const coreEl = $("core-identity");
    if (coreEl) {
      clearNode(coreEl);
      const cid = currentCoreId();
      const bid = currentBridgeId();
      coreEl.dataset.coreId = cid;
      coreEl.title = cid ? ("当前星核 " + cid + (bid ? " · 星桥 " + bid : "")) : "当前星核未标识";
      coreEl.appendChild(e("span", { class: "core-k" }, "星核"));
      coreEl.appendChild(e("b", { class: "core-id mono" }, cid || "未标识"));
    }
    updateWsStatusDom();
    updateNav();
    updateEstopBanner();
    updateGovernanceBanner();
  }

  function updateGovernanceBanner() {
    const banner = $("governance-banner");
    if (!banner) return;
    const alerts = state.pipeline && Array.isArray(state.pipeline.governance_alerts) ? state.pipeline.governance_alerts : [];
    if (!alerts.length) {
      banner.hidden = true;
      clearNode(banner);
      return;
    }
    const critical = alerts.some((a) => a.severity === "critical");
    banner.hidden = false;
    banner.className = "governance-banner" + (critical ? " critical" : "");
    clearNode(banner);
    banner.appendChild(chip("治理告警 " + alerts.length, critical ? "danger" : "warn"));
    const list = e("div", { class: "gov-list" });
    for (const a of alerts.slice(0, 6)) {
      list.appendChild(e("div", { class: "gov-item" },
        e("b", null, a.title || a.kind || "治理告警"),
        a.detail ? " · " + a.detail : ""));
    }
    if (alerts.length > 6) list.appendChild(e("div", { class: "gov-item" }, "另有 " + (alerts.length - 6) + " 条治理告警，请查看管理与审计记录。"));
    banner.appendChild(list);
  }

  function updateEstopBanner() {
    const banner = $("estop-banner");
    if (!banner) return;
    if (state.estop.length === 0 && state.takeovers.length === 0) {
      banner.hidden = true;
      clearNode(banner);
      return;
    }
    banner.hidden = false;
    banner.className = "estop-banner" + (state.estop.length === 0 ? " takeover" : "");
    clearNode(banner);
    const left = e("div", { class: "row wrap" });
    if (state.estop.length > 0) {
      left.appendChild(chip("急停生效中 " + state.estop.length, "danger"));
      left.appendChild(e("span", null, state.estop.map((r) => "[" + scopeText(r.scope) + (r.target ? " " + r.target : "") + "] " + (r.reason || "")).join("；") + " — 自动执行与主动触发已阻断"));
    }
    if (state.takeovers.length > 0) {
      left.appendChild(chip("手动接管中 " + state.takeovers.length, "violet"));
      left.appendChild(e("span", null, state.takeovers.map((r) => "[" + takeoverTitle(r) + "]").join("；") + " — 自动执行与主动触发已暂停"));
    }
    banner.appendChild(left);
    if (!readOnly()) {
      banner.appendChild(actionButton("查看 / 解除", "open-estop", null, { sm: true, cls: "danger" }));
    }
  }

  function updateNav() {
    const tpWrap = $("nav-touchpoints");
    if (tpWrap) {
      clearNode(tpWrap);
      const list = touchpointViews();
      if (!list.length) {
        tpWrap.appendChild(e("div", { class: "tiny muted" }, "暂无星锚（等待注册）"));
      } else {
        for (const v of list) {
          const st = tpStatus(v);
          const dot = st === "active" ? "ok" : st === "rejected" ? "danger" : "warn";
          const baseLabel = v.reg && v.reg.touchpoint_id ? v.reg.touchpoint_id : v.id;
          const label = (tpKindText(v) === "内置/自锚") ? baseLabel + " · 内置/自锚" : baseLabel;
          tpWrap.appendChild(e("button", {
            type: "button", class: "nav-link", title: v.id, dataset: { route: "touchpoint", param: v.id }
          }, e("span", { class: "nav-dot " + dot }), e("span", { class: "nl-text" }, label)));
        }
      }
    }
    const modWrap = $("nav-modules");
    if (modWrap) {
      clearNode(modWrap);
      for (const m of MODULES) {
        modWrap.appendChild(e("button", {
          type: "button", class: "nav-link", title: m.tagline, dataset: { route: "module", param: m.id }
        }, e("span", { class: "nl-text" }, m.name)));
      }
    }
    const manWrap = $("nav-manage");
    if (manWrap) {
      clearNode(manWrap);
      for (const m of MANAGE_PAGES) {
        manWrap.appendChild(e("button", {
          type: "button", class: "nav-link", title: m.desc, dataset: { route: "manage", param: m.id }
        }, e("span", { class: "nl-text" }, m.name)));
      }
    }
    const view = state.route.view;
    let activeParam = state.route.param || "";
    if (view === "touchpoint") activeParam = selectedTouchpointId();
    if (view === "module") activeParam = selectedModuleId();
    if (view === "manage") activeParam = selectedManageId();
    document.querySelectorAll(".nav-link[data-route]").forEach((btn) => {
      const r = btn.dataset.route;
      const p = btn.dataset.param || "";
      const active = r === view && (view === "todo" || view === "timeline" || view === "map" ? true : p === activeParam);
      btn.classList.toggle("active", active);
    });
  }

  const TOPO_W = 1010;
  const TOPO_BASE_H = 540;
  const TOPO_SIZES = { core: [148, 154], anchor: [152, 86], system: [172, 86], bridge: [150, 86], peer: [190, 80], gateway: [150, 86], session: [190, 78] };

  function topoNodeKeyFor(type, id) {
    return type + ":" + id;
  }

  function topoPeerKey(p, idx) {
    return String((p && (p.peer_id || p.bridge_id || p.core_id)) || ("peer-" + idx));
  }

  function topoHealthLabel(s) {
    if (s === "anomaly") return "异常";
    if (s === "isolated") return "隔离";
    if (s === "stale") return "过期";
    return "正常";
  }

  function topoAnchorHealth(v) {
    if (tpQuarantined(v)) return "isolated";
    const builtin = Boolean((v.reg && v.reg.builtin) || (v.access && v.access.builtin));
    if (!builtin && v.access && v.access.whitelisted === false) return "isolated";
    if (!tpConnected(v)) return "anomaly";
    return "ok";
  }

  function topoSystemHealth(sys, quarantined, anomalies, freshAnomalies) {
    if (quarantined) return "isolated";
    const h = String((sys && sys.health) || "").toLowerCase();
    if (["critical", "failed", "unavailable", "error", "warning", "degraded"].includes(h)) return "anomaly";
    if (freshAnomalies > 0) return "anomaly";
    if (anomalies > 0) return "stale";
    if (!sys) return "ok";
    if (!h || h === "unknown" || h === "stale") return "stale";
    if (sys.stale === true) return "stale";
    return "ok";
  }

  function topoSessionType(t) {
    const map = { web: "网页端", desktop: "桌面端", cli: "命令行", ide: "IDE", a2a: "A2A", im: "IM", other: "其他" };
    return map[String(t || "").toLowerCase()] || (t || "会话");
  }

  function mapIsSilent() {
    const recent = state.wsFeed.filter((it) => !it.noise && it.ts && (Date.now() - it.ts) <= 300000);
    return Boolean(state.loaded) && recent.length === 0;
  }

  function mapLatestEvent() {
    const list = (state.events || []).slice().sort((a, b) => Number(a.seq || 0) - Number(b.seq || 0));
    return list.length ? list[list.length - 1] : null;
  }

  function mapPathForEvent(ev) {
    if (!ev) return null;
    const tp = String(ev.touchpoint_id || "");
    if (tp === "bridge" || String(ev.source || "").indexOf("bridge") === 0) {
      const peers = bridgePeers();
      for (let i = 0; i < peers.length; i += 1) {
        const p = peers[i];
        const pk = topoPeerKey(p, i);
        if (String(p.core_id || "") === String(ev.entity_id || "") || p.connected) {
          return { key: "bridge:" + pk, nodes: ["peer:" + pk, "bridge:" + pk, "core"], edges: ["federal:" + pk, "trunk:bridge:" + pk] };
        }
      }
    }
    if (tp) {
      const anchor = touchpointViews().find((x) => x.id === tp);
      if (anchor) {
        return { key: "anchor:" + tp, nodes: ["sys:" + tp, "anchor:" + tp, "core"], edges: ["access:" + tp, "trunk:" + tp] };
      }
    }
    if (String(ev.source || "") === "northbound") return mapPathForGateway();
    return null;
  }

  function mapPathForGateway() {
    const list = (state.topology && state.topology.sessions) || [];
    const own = state.sessionId ? String(state.sessionId).slice(0, 10) : "";
    const pick = list.find((s) => s && s.ref === own) || list[0] || null;
    if (pick) return { key: "gateway", nodes: ["sess:" + pick.ref, "gateway", "core"], edges: ["north:" + pick.ref, "trunk:gateway"] };
    return { key: "gateway", nodes: ["gateway", "core"], edges: ["trunk:gateway"] };
  }

  function mapPathForItem(item) {
    if (!item) return null;
    const tp = String(item.touchpointId || "");
    if (tp) {
      const p = mapPathForEvent({ touchpoint_id: tp, source: item.eventType || "", entity_id: item.entityId || "" });
      if (p) return p;
    }
    if (item.taskId) {
      const t = taskById(item.taskId);
      if (t && t.source_touchpoint) {
        const p = mapPathForEvent({ touchpoint_id: t.source_touchpoint });
        if (p) return p;
      }
    }
    if (item.mapTopic === "gateway" || item.from === "星门") return mapPathForGateway();
    const ev = mapLatestEvent();
    if (ev) {
      const p = mapPathForEvent(ev);
      if (p) return p;
    }
    return null;
  }

  function mapCorePath() {
    return { key: "core", nodes: ["core"], edges: [] };
  }

  function enqueueMapPulse(path, source) {
    if (state.route.view !== "map") return;
    const p = path || mapCorePath();
    p.source = source || "live";
    if (p.source === "live") state.mapPulse.lastLiveAt = Date.now();
    const q = state.mapPulse.queue;
    const idx = q.findIndex((x) => x.key === p.key);
    if (idx >= 0) q.splice(idx, 1);
    q.push(p);
    if (q.length > 6) q.splice(0, q.length - 6);
    if (!state.mapPulse.timer) scheduleMapPulseNext(0);
  }

  function scheduleMapPulseNext(delay) {
    if (state.mapPulse.timer) return;
    state.mapPulse.timer = window.setTimeout(() => {
      state.mapPulse.timer = null;
      startNextMapPulse();
    }, Math.max(0, delay || 0));
  }

  function startNextMapPulse() {
    if (state.route.view !== "map") {
      state.mapPulse.queue = [];
      state.mapPulse.active = null;
      return;
    }
    const next = state.mapPulse.queue.shift();
    if (!next) return;
    const now = Date.now();
    const gap = now - state.mapPulse.lastStart;
    if (gap < 280) {
      state.mapPulse.queue.unshift(next);
      scheduleMapPulseNext(280 - gap);
      return;
    }
    state.mapPulse.lastStart = now;
    state.mapPulse.active = { key: next.key, nodes: next.nodes || [], edges: next.edges || [], source: next.source || "live" };
    applyMapPulseDom();
    state.mapPulse.timer = window.setTimeout(() => {
      state.mapPulse.timer = null;
      state.mapPulse.active = null;
      applyMapPulseDom();
      if (state.mapPulse.queue.length) scheduleMapPulseNext(120);
    }, 1250);
  }

  function applyMapPulseDom() {
    const active = state.mapPulse.active;
    const edges = new Set((active && active.edges) || []);
    const nodes = new Set((active && active.nodes) || []);
    document.querySelectorAll("#map-topology [data-edge-key]").forEach((el) => {
      const key = el.getAttribute("data-edge-key") || "";
      el.classList.toggle("flowing", edges.has(key));
    });
    document.querySelectorAll("#map-topology [data-node-key]").forEach((el) => {
      const key = el.getAttribute("data-node-key") || "";
      el.classList.toggle("flowing", nodes.has(key));
    });
    const status = $("map-flow-status");
    if (status) {
      status.setAttribute("data-queue", String((state.mapPulse && state.mapPulse.queue ? state.mapPulse.queue.length : 0)));
      if (active) {
        status.textContent = active.source === "replay" ? "回放驱动" : "实时驱动";
        status.setAttribute("data-source", active.source || "live");
        status.setAttribute("data-active", "true");
      } else {
        status.textContent = mapIsSilent() ? "待触发" : "等待事件";
        status.setAttribute("data-active", "false");
      }
    }
  }

  function noteMapLiveItem(item) {
    if (!item || item.noise) return;
    state.mapPulse.lastLiveAt = Date.now();
    if (state.route.view !== "map") return;
    const path = mapPathForItem(item);
    if (path) enqueueMapPulse(path, "live");
  }

  function noteNewMapEvents() {
    const list = (state.events || []).slice().sort((a, b) => Number(a.seq || 0) - Number(b.seq || 0));
    const latest = list.length ? Number(list[list.length - 1].seq || 0) : 0;
    if (!state.mapPulse.seenInit) {
      state.mapPulse.seenSeq = latest;
      state.mapPulse.seenInit = true;
      return;
    }
    if (latest > state.mapPulse.seenSeq) {
      const fresh = list.filter((ev) => Number(ev.seq || 0) > state.mapPulse.seenSeq).slice(-8);
      state.mapPulse.seenSeq = latest;
      for (const ev of fresh) {
        const p = mapPathForEvent(ev);
        if (p) enqueueMapPulse(p, "live");
      }
    }
  }

  function mapReplayCandidates() {
    const evs = (state.events || []).slice().sort((a, b) => Number(b.seq || 0) - Number(a.seq || 0)).slice(0, 5);
    const list = [];
    for (const ev of evs) {
      const path = mapPathForEvent(ev);
      if (path) list.push(path);
    }
    if (!list.length) {
      const recs = (state.audit.records || []).filter((r) => r.event_type !== "degradation").slice().sort((a, b) => Number(b.seq || 0) - Number(a.seq || 0)).slice(0, 4);
      for (const r of recs) {
        const p = mapPathForItem({ touchpointId: r.touchpoint_id || "", taskId: r.task_id || "", mapTopic: r.event_type === "auth" ? "gateway" : "" });
        if (p) list.push(p);
      }
    }
    return list;
  }

  function startMapReplay() {
    if (state.route.view !== "map") return;
    if (state.mapPulse.replayTimer) return;
    state.mapPulse.replayTimer = window.setInterval(() => {
      if (state.route.view !== "map" || document.hidden) return;
      if (!state.loaded || state.mapPulse.active || state.mapPulse.queue.length) return;
      if (!mapIsSilent()) return;
      if (Date.now() - (state.mapPulse.lastLiveAt || 0) < 1800) return;
      const cands = mapReplayCandidates();
      if (!cands.length) {
        enqueueMapPulse(mapCorePath(), "replay");
        return;
      }
      state.mapPulse.replayIdx = (state.mapPulse.replayIdx + 1) % cands.length;
      enqueueMapPulse(cands[state.mapPulse.replayIdx], "replay");
    }, 1650);
    window.setTimeout(() => {
      if (state.route.view !== "map" || !state.loaded) return;
      if (!mapIsSilent()) return;
      const cands = mapReplayCandidates();
      const pick = cands.length ? cands[state.mapPulse.replayIdx % cands.length] : mapCorePath();
      enqueueMapPulse(pick, "replay");
    }, 420);
  }

  function stopMapAnimation() {
    if (state.mapPulse.replayTimer) {
      window.clearInterval(state.mapPulse.replayTimer);
      state.mapPulse.replayTimer = null;
    }
    if (state.mapPulse.timer) {
      window.clearTimeout(state.mapPulse.timer);
      state.mapPulse.timer = null;
    }
    state.mapPulse.queue = [];
    state.mapPulse.active = null;
  }

  function buildMapTopology() {
    const sit = state.situationDetail || {};
    const systems = sit.systems || [];
    const entities = sit.entities || [];
    const anomalies = sit.anomalies || [];
    const anomalyCounts = sit.anomaly_counts || {};
    const ownership = sit.ownership || {};
    const anchors = touchpointViews();
    const bridge = bridgeInfo();
    const peers = bridge ? bridgePeers().slice(0, 2) : [];
    const sessionsAll = (state.topology && Array.isArray(state.topology.sessions)) ? state.topology.sessions : [];
    const ownRef = state.sessionId ? String(state.sessionId).slice(0, 10) : "";
    const sessions = sessionsAll.slice().sort((a, b) => {
      const ao = a && a.ref === ownRef ? 1 : 0;
      const bo = b && b.ref === ownRef ? 1 : 0;
      if (ao !== bo) return bo - ao;
      return Number((b && b.last_seen_ms) || 0) - Number((a && a.last_seen_ms) || 0);
    });
    const shownSessions = sessions.slice(0, 3);
    const sessionTotal = Number((state.topology && state.topology.total) || sessions.length || 0);
    const leftN = Math.max(anchors.length, 1);
    const extraH = Math.max((leftN - 2) * 105, (shownSessions.length - 1) * 76, (peers.length - 1) * 100, 0);
    const H = TOPO_BASE_H + extraH;
    const topPad = 104;
    const bottomPad = 78;
    const anchorYs = anchors.map((_, i) => anchors.length <= 1 ? H / 2 : topPad + ((H - topPad - bottomPad) * i) / (anchors.length - 1));
    const bridgeYs = peers.map((_, i) => peers.length <= 1 ? 152 : topPad + 26 + i * 104);
    const gatewayY = peers.length ? H - 142 : H / 2;
    const sessionYs = shownSessions.map((_, i) => {
      if (shownSessions.length <= 1) return gatewayY;
      const span = Math.min(152, 62 * (shownSessions.length - 1));
      return gatewayY - span / 2 + (span * i) / (shownSessions.length - 1);
    });
    const sysToAnchor = {};
    for (const v of anchors) {
      const sources = (v.reg && Array.isArray(v.reg.event_sources)) ? v.reg.event_sources : [];
      for (const s of systems) {
        if (!s) continue;
        const sid = String(s.system_id || "");
        if (!sid) continue;
        if (String(s.touchpoint_id || "") === v.id || sid === v.id || sources.includes(sid) || (v.reg && v.reg.kind === "self" && sid.indexOf("self-") === 0)) sysToAnchor[sid] = v.id;
      }
    }
    const anchorAnomalies = {};
    for (const v of anchors) {
      const sources = new Set((v.reg && Array.isArray(v.reg.event_sources)) ? v.reg.event_sources : []);
      let count = 0;
      let fresh = 0;
      for (const a of anomalies) {
        if (!a || a.active === false || a.status === "resolved" || a.status === "closed") continue;
        const src = String(a.source || "");
        const ref = String(a.entity_ref || "");
        let hit = src === v.id || ref === v.id || sources.has(src);
        if (!hit) {
          const ent = entities.find((e) => e && String(e.entity_id || "") === ref);
          if (ent && sysToAnchor[String(ent.system_id || "")] === v.id) hit = true;
        }
        if (hit) {
          count += 1;
          if (a.stale !== true) fresh += 1;
        }
      }
      if (!anomalies.length) {
        for (const [k, n] of Object.entries(anomalyCounts)) {
          if (k === v.id || sources.has(k)) count += Number(n || 0);
        }
      }
      anchorAnomalies[v.id] = { total: count, fresh: fresh };
    }
    const countEntities = (anchorId) => entities.filter((e) => e && sysToAnchor[String(e.system_id || "")] === anchorId).length;
    const nodes = [];
    const edges = [];
    const chain = state.audit.chain || {};
    const chainValid = chain.valid !== false;
    const pipeline = state.pipeline || {};
    const funnel = pipeline.funnel || {};
    const govAlerts = Array.isArray(pipeline.governance_alerts) ? pipeline.governance_alerts.length : 0;
    const pendingApprovals = (state.approvals || []).filter((a) => effectiveApprovalStatus(a) === "pending").length;
    const pendingUnknown = pendingUnknowns().length;
    const latestSeq = pipeline.latest_seq || state.latestSeq || 0;
    const nonTerminal = (state.tasks || []).filter((t) => !["succeeded", "failed", "canceled", "rejected"].includes(t.status)).length;
    const coreHealth = (!chainValid || state.estop.length > 0) ? "anomaly" : (govAlerts > 0 ? "stale" : "ok");
    const coreY = H / 2;
    nodes.push({
      key: "core", type: "core", id: "core", cx: 494, cy: coreY,
      badge: "星核", title: "星核 CORE", health: coreHealth, anomalies: 0,
      lines: [
        transportText(pipeline.transport_mode) + " · 漏斗 " + latestSeq + " 条",
        "审计" + (chainValid ? "正常" : "异常") + " · " + (chain.count || (state.audit.records || []).length) + " 条",
        "在途 " + nonTerminal + " · 待批 " + pendingApprovals + " · 待判定 " + pendingUnknown
      ],
      route: { view: "module", param: "events-funnel" }
    });
    const sysX = 94, ancX = 304, rmX = 691, farX = 901;
    anchors.forEach((v, i) => {
      const ay = anchorYs[i];
      const reg = v.reg || {};
      const access = v.access || {};
      const conn = v.conn || {};
      const isSelf = Boolean(reg.kind === "self" || (reg.builtin && reg.kind === "self"));
      const toolsCount = (reg.tools || []).length || access.tools_count || 0;
      const skillsCount = (reg.skills || []).length || access.skills_count || 0;
      const aHealth = topoAnchorHealth(v);
      nodes.push({
        key: "anchor:" + v.id, type: "anchor", id: v.id, cx: ancX, cy: ay,
        badge: "星锚", title: shortText(v.id, 16), health: aHealth, anomalies: 0,
        lines: [
          (isSelf ? "自锚" : "外部锚") + " · " + humanStatus(tpStatus(v)) + " · " + (conn.lag_ms !== undefined ? conn.lag_ms + "ms" : "延迟 —"),
          "工具 " + toolsCount + " · Skill " + skillsCount + " · 信用 " + (conn.credits_remaining !== undefined ? conn.credits_remaining : "—")
        ],
        route: { view: "touchpoint", param: v.id }
      });
      const sys = systems.find((s) => s && (String(s.system_id || "") === v.id || String(s.touchpoint_id || "") === v.id)) || null;
      const owner = (sys && (sys.owner || sys.dept_id)) || ownership[v.id] || (isSelf ? "平台内置" : (reg.owner_dept || "—"));
      const anomInfo = anchorAnomalies[v.id] || { total: 0, fresh: 0 };
      const anom = anomInfo.total;
      const quarantined = aHealth === "isolated";
      const sHealth = topoSystemHealth(sys, quarantined, anom, anomInfo.fresh);
      const sysName = isSelf ? "自身运行时" : (sys && sys.name ? sys.name : v.id);
      nodes.push({
        key: "sys:" + v.id, type: "system", id: v.id, cx: sysX, cy: ay,
        badge: "系统", title: shortText(sysName, 14), health: sHealth, anomalies: anom,
        lines: [
          "归属 " + shortText(String(owner || "—"), 10) + " · 状态 " + topoHealthLabel(sHealth),
          "依赖 星锚 " + (isSelf ? "自锚" : shortText(v.id, 12)) + " · 实体 " + countEntities(v.id)
        ],
        route: { view: "touchpoint", param: v.id }
      });
      edges.push({ key: "access:" + v.id, type: isSelf ? "self" : "south", role: "access", from: "sys:" + v.id, to: "anchor:" + v.id, x1: 180, y1: ay, x2: 228, y2: ay });
      edges.push({ key: "trunk:" + v.id, type: "south", role: "trunk", from: "anchor:" + v.id, to: "core", x1: 380, y1: ay, x2: 420, y2: coreY });
    });
    peers.forEach((p, i) => {
      const pk = topoPeerKey(p, i);
      const by = bridgeYs[i];
      const bHealth = p.quarantined ? "isolated" : (p.enabled === false ? "stale" : (p.connected ? "ok" : "anomaly"));
      const peerHealth = bHealth;
      nodes.push({
        key: "bridge:" + pk, type: "bridge", id: pk, cx: rmX, cy: by,
        badge: "星桥", title: "本核星桥", health: bHealth, anomalies: 0,
        lines: [
          "对端 " + shortText(p.core_id || p.peer_id || "—", 12) + " · " + bridgePeerStateText(p),
          "委托 出 " + (p.delegations_out || 0) + " / 入 " + (p.delegations_in || 0) + " · 过桥 " + (p.events_sent || 0)
        ],
        route: { view: "manage", param: "bridge" }
      });
      nodes.push({
        key: "peer:" + pk, type: "peer", id: pk, cx: farX, cy: by,
        badge: "星核 · 对端", title: shortText(p.core_id || p.peer_id || "—", 14), health: peerHealth, anomalies: 0,
        lines: [
          "联邦对端 · " + bridgePeerStateText(p) + " · 敏感度 " + (p.max_sensitivity || "—"),
          peerSituationLine(p)
        ],
        route: { view: "manage", param: "bridge" }
      });
      edges.push({ key: "federal:" + pk, type: "federal", role: "federal", from: "peer:" + pk, to: "bridge:" + pk, x1: 806, y1: by, x2: 766, y2: by });
      edges.push({ key: "trunk:bridge:" + pk, type: "bridge", role: "trunk", from: "bridge:" + pk, to: "core", x1: 616, y1: by, x2: 568, y2: coreY });
    });
    if (bridge && peers.length === 0) {
      const by = 152;
      nodes.push({
        key: "bridge:none", type: "bridge", id: "none", cx: rmX, cy: by,
        badge: "星桥", title: "未配置对端", health: "stale", anomalies: 0,
        lines: ["本核星桥 · 等待对端", "委托 出 0 / 入 0"],
        route: { view: "manage", param: "bridge" }
      });
      edges.push({ key: "trunk:bridge:none", type: "bridge", role: "trunk", from: "bridge:none", to: "core", x1: 616, y1: by, x2: 568, y2: coreY });
    }
    const topoAvailable = !(state.topology && state.topology.available === false);
    const gwHealth = (!state.wsConnected) ? "stale" : ((sessionTotal > 0 || shownSessions.length > 0 || !topoAvailable) ? "ok" : "stale");
    nodes.push({
      key: "gateway", type: "gateway", id: "stargate", cx: rmX, cy: gatewayY,
      badge: "星门", title: "星门", health: gwHealth, anomalies: 0,
      lines: [
        topoAvailable ? ("北向入口 · 会话 " + (sessionTotal || shownSessions.length || 0)) : "北向入口 · 当前会话已连接",
        "hub.v1 · REST / WSS"
      ],
      route: { view: "manage", param: "ops-config" }
    });
    edges.push({ key: "trunk:gateway", type: "gateway", role: "trunk", from: "gateway", to: "core", x1: 616, y1: gatewayY, x2: 568, y2: coreY });
    shownSessions.forEach((s, i) => {
      const ref = String(s.ref || "sess");
      const sy = sessionYs[i];
      const isOwn = ownRef && ref === ownRef;
      nodes.push({
        key: "sess:" + ref, type: "session", id: ref, cx: farX, cy: sy,
        badge: "会话", title: shortText((s.subject || "会话") + (isOwn ? " · 本会话" : ""), 19), health: "ok", anomalies: 0,
        lines: [
          topoSessionType(s.client_type) + " · " + shortText(s.client_id || "—", 12),
          "会话 " + ref + " · " + (isOwn ? "当前连接" : fmtWhen(s.last_seen_ms))
        ],
        route: null
      });
      edges.push({ key: "north:" + ref, type: "north", role: "north", from: "sess:" + ref, to: "gateway", x1: 806, y1: sy, x2: 766, y2: gatewayY });
    });
    const sysNodeByAnchor = {};
    for (const n of nodes) if (n.type === "system") sysNodeByAnchor[n.id] = n;
    for (const e of (sit.edges || [])) {
      const fromA = sysToAnchor[String((e && (e.from || e.from_ref)) || "")];
      const toA = sysToAnchor[String((e && (e.to || e.to_ref)) || "")];
      if (!fromA || !toA || fromA === toA) continue;
      const na = sysNodeByAnchor[fromA];
      const nb = sysNodeByAnchor[toA];
      if (!na || !nb) continue;
      edges.push({ key: "dep:" + fromA + ":" + toA, type: "dependency", role: "dependency", from: "sys:" + fromA, to: "sys:" + toA, x1: 180, y1: na.cy, x2: 180, y2: nb.cy, side: true });
    }
    return { W: TOPO_W, H: H, nodes: nodes, edges: edges, anchorCount: anchors.length, peerCount: peers.length, sessionTotal: sessionTotal };
  }

  function topoEdgeD(e) {
    if (e.side) {
      const midX = 196;
      return "M " + e.x1 + " " + e.y1 + " C " + midX + " " + e.y1 + " " + midX + " " + e.y2 + " " + e.x2 + " " + e.y2;
    }
    const dir = e.x2 >= e.x1 ? 1 : -1;
    const dx = Math.max(16, Math.abs(e.x2 - e.x1) * 0.45) * dir;
    return "M " + e.x1 + " " + e.y1 + " C " + (e.x1 + dx) + " " + e.y1 + " " + (e.x2 - dx) + " " + e.y2 + " " + e.x2 + " " + e.y2;
  }

  function topoGlyphEl(health, cx, cy) {
    if (health === "anomaly") return svgEl("rect", { class: "topo-glyph glyph-anomaly", x: cx - 3.5, y: cy - 3.5, width: 7, height: 7, transform: "rotate(45 " + cx + " " + cy + ")", fill: "#d85454" });
    if (health === "stale") return svgEl("path", { class: "topo-glyph glyph-stale", d: "M " + cx + " " + (cy - 4) + " L " + (cx + 4) + " " + (cy + 3.5) + " L " + (cx - 4) + " " + (cy + 3.5) + " Z", fill: "#d09c3c" });
    if (health === "isolated") return svgEl("rect", { class: "topo-glyph glyph-isolated", x: cx - 3.5, y: cy - 3.5, width: 7, height: 7, fill: "none", stroke: "#9a7be0", "stroke-width": "1.6" });
    return svgEl("circle", { class: "topo-glyph glyph-ok", cx: cx, cy: cy, r: 3.6, fill: "#34a877" });
  }

  function topoOverlapCount(model) {
    const boxes = model.nodes.map((n) => {
      const sz = TOPO_SIZES[n.type] || [150, 86];
      return { x: n.cx - sz[0] / 2, y: n.cy - sz[1] / 2, w: sz[0], h: sz[1] };
    });
    let count = 0;
    for (let i = 0; i < boxes.length; i += 1) {
      for (let j = i + 1; j < boxes.length; j += 1) {
        const a = boxes[i], b = boxes[j];
        const ox = Math.min(a.x + a.w, b.x + b.w) - Math.max(a.x, b.x);
        const oy = Math.min(a.y + a.h, b.y + b.h) - Math.max(a.y, b.y);
        if (ox > 4 && oy > 4) count += 1;
      }
    }
    return count;
  }

  function topoNodeEl(n, activeNodes) {
    const size = TOPO_SIZES[n.type] || [150, 86];
    const w = size[0], h = size[1];
    const x = n.cx - w / 2, y = n.cy - h / 2;
    const attrs = {
      class: "topo-node node-" + n.type + " health-" + n.health + (activeNodes.has(n.key) ? " flowing" : ""),
      "data-node-key": n.key, "data-node-type": n.type, "data-node-id": n.id,
      "data-health": n.health, "data-glyph": n.health, "data-anomalies": String(n.anomalies || 0)
    };
    if (n.type === "bridge") attrs["data-map-node"] = "bridge:" + n.id;
    else if (n.type === "anchor") attrs["data-map-node"] = "tp:" + n.id;
    if (n.route) {
      attrs["data-route"] = n.route.view;
      attrs["data-param"] = n.route.param || "";
      attrs.tabindex = "0";
      attrs.role = "button";
    }
    const kids = [];
    kids.push(svgEl("rect", { class: "topo-box", x: x, y: y, width: w, height: h, rx: 12 }));
    const bw = 14 + n.badge.length * 10.4;
    kids.push(svgEl("rect", { class: "topo-badge-bg", x: x + 10, y: y + 9, width: bw, height: 16, rx: 5 }));
    kids.push(svgEl("text", { class: "topo-badge", x: x + 17, y: y + 21 }, n.badge));
    kids.push(topoGlyphEl(n.health, x + 10 + bw + 9, y + 17));
    if (n.type === "core") {
      kids.push(svgEl("text", { class: "topo-state", x: x + w - 10, y: y + 21, "text-anchor": "end" }, "状态 " + topoHealthLabel(n.health)));
      kids.push(svgEl("text", { class: "topo-title", x: x + 11, y: y + 45 }, n.title));
      (n.lines || []).forEach((line, i) => {
        kids.push(svgEl("text", { class: "topo-line", x: x + 11, y: y + 69 + i * 20 }, line));
      });
    } else {
      kids.push(svgEl("text", { class: "topo-title", x: x + 11, y: y + 45 }, n.title));
      (n.lines || []).forEach((line, i) => {
        kids.push(svgEl("text", { class: "topo-line", x: x + 11, y: y + (h <= 80 ? 60 : 62) + i * (h <= 80 ? 13 : 15) }, line));
      });
    }
    if (n.anomalies > 0) {
      const label = "异常 " + n.anomalies;
      const aw = 14 + label.length * 8.2;
      const ax = x + w - aw - 8, ay = y + 8;
      kids.push(svgEl("g", { class: "topo-anom" },
        svgEl("rect", { class: "topo-anom-bg", x: ax, y: ay, width: aw, height: 17, rx: 8 }),
        svgEl("text", { class: "topo-anom-t", x: ax + aw / 2, y: ay + 12, "text-anchor": "middle" }, label)
      ));
    }
    return svgEl("g", attrs, kids);
  }

  function renderTopologySvg(model) {
    const active = state.mapPulse && state.mapPulse.active;
    const activeEdges = new Set((active && active.edges) || []);
    const activeNodes = new Set((active && active.nodes) || []);
    const defs = svgEl("defs", null,
      svgEl("marker", { id: "topo-arrow", viewBox: "0 0 10 10", refX: "8", refY: "5", markerWidth: "6", markerHeight: "6", orient: "auto-start-reverse" },
        svgEl("path", { d: "M 0 0 L 10 5 L 0 10 z", class: "topo-arrow" })
      )
    );
    const edgeNodes = [];
    for (const e of model.edges) {
      const d = topoEdgeD(e);
      edgeNodes.push(svgEl("path", {
        class: "topo-edge" + (e.type === "dependency" ? " dep" : ""),
        d: d, "data-edge-key": e.key, "data-edge-type": e.type, "data-edge-role": e.role || "",
        "data-from": e.from || "", "data-to": e.to || "", "marker-end": "url(#topo-arrow)"
      }));
      edgeNodes.push(svgEl("path", {
        class: "topo-flow flow-" + e.type + (activeEdges.has(e.key) ? " flowing" : ""),
        d: d, "data-edge-key": e.key, "data-edge-type": e.type, "data-edge-role": e.role || ""
      }));
    }
    const labels = [
      svgEl("text", { class: "topo-col-label", x: 10, y: 44 }, "系统边界"),
      svgEl("text", { class: "topo-col-label", x: 214, y: 44 }, "星锚"),
      svgEl("text", { class: "topo-col-label", x: 812, y: 44 }, model.peerCount ? "星桥 / 星门" : "星门")
    ];
    const nodeEls = model.nodes.map((n) => topoNodeEl(n, activeNodes));
    const svg = svgEl("svg", {
      id: "map-topology-svg", viewBox: "0 0 " + model.W + " " + model.H,
      role: "img", "aria-label": "星核关系拓扑", preserveAspectRatio: "xMidYMid meet",
      "data-overlap": String(topoOverlapCount(model)), "data-nodes": String(model.nodes.length), "data-edges": String(model.edges.length)
    }, defs, svgEl("g", { class: "topo-edges" }, edgeNodes), svgEl("g", { class: "topo-labels" }, labels), svgEl("g", { class: "topo-nodes" }, nodeEls));
    bindMapTopology(svg, model.W, model.H);
    return svg;
  }

  function bindMapTopology(svg, baseW, baseH) {
    if (!svg) return;
    let drag = null;
    const applyView = () => {
      const v = state.mapView;
      const zoom = Math.max(0.75, Math.min(2.4, Number(v.zoom) || 1));
      v.zoom = zoom;
      const w = baseW / zoom;
      const h = baseH / zoom;
      const maxX = Math.max(0, baseW - w);
      const maxY = Math.max(0, baseH - h);
      v.panX = Math.max(0, Math.min(maxX, Number(v.panX) || 0));
      v.panY = Math.max(0, Math.min(maxY, Number(v.panY) || 0));
      svg.setAttribute("viewBox", v.panX.toFixed(1) + " " + v.panY.toFixed(1) + " " + w.toFixed(1) + " " + h.toFixed(1));
      const lbl = $("map-zoom-label");
      if (lbl) lbl.textContent = Math.round(zoom * 100) + "%";
    };
    svg._applyZoom = applyView;
    svg.addEventListener("wheel", (ev) => {
      ev.preventDefault();
      const v = state.mapView;
      const rect = svg.getBoundingClientRect();
      const px = (ev.clientX - rect.left) / Math.max(1, rect.width);
      const py = (ev.clientY - rect.top) / Math.max(1, rect.height);
      const oldZoom = Number(v.zoom) || 1;
      const newZoom = Math.max(0.75, Math.min(2.4, oldZoom * (ev.deltaY < 0 ? 1.15 : 0.87)));
      const fx = (v.panX + px * (baseW / oldZoom)) / baseW;
      const fy = (v.panY + py * (baseH / oldZoom)) / baseH;
      v.zoom = newZoom;
      v.panX = fx * baseW - px * (baseW / newZoom);
      v.panY = fy * baseH - py * (baseH / newZoom);
      applyView();
    }, { passive: false });
    svg.addEventListener("pointerdown", (ev) => {
      if (ev.button !== 0) return;
      const tgt = ev.target;
      if (tgt && tgt.closest && tgt.closest("[data-route]")) return;
      drag = { x: ev.clientX, y: ev.clientY, panX: Number(state.mapView.panX) || 0, panY: Number(state.mapView.panY) || 0 };
      if (svg.setPointerCapture) svg.setPointerCapture(ev.pointerId);
    });
    svg.addEventListener("pointermove", (ev) => {
      if (!drag) return;
      const rect = svg.getBoundingClientRect();
      const zoom = Number(state.mapView.zoom) || 1;
      const dx = (ev.clientX - drag.x) * (baseW / Math.max(1, rect.width)) / zoom;
      const dy = (ev.clientY - drag.y) * (baseH / Math.max(1, rect.height)) / zoom;
      state.mapView.panX = drag.panX - dx;
      state.mapView.panY = drag.panY - dy;
      applyView();
    });
    const endDrag = () => { drag = null; };
    svg.addEventListener("pointerup", endDrag);
    svg.addEventListener("pointercancel", endDrag);
    applyView();
  }

  function mapZoomStep(svg, factor) {
    const v = state.mapView;
    const baseW = TOPO_W;
    const baseH = Number(svg && svg.getAttribute("data-base-h")) || TOPO_BASE_H;
    const oldZoom = Number(v.zoom) || 1;
    const newZoom = Math.max(0.75, Math.min(2.4, oldZoom * factor));
    const cx = ((Number(v.panX) || 0) + (baseW / oldZoom) / 2) / baseW;
    const cy = ((Number(v.panY) || 0) + (baseH / oldZoom) / 2) / baseH;
    v.zoom = newZoom;
    v.panX = cx * baseW - (baseW / newZoom) / 2;
    v.panY = cy * baseH - (baseH / newZoom) / 2;
    if (svg && svg._applyZoom) svg._applyZoom();
  }

  function mapLegendEl() {
    const states = [["ok", "正常"], ["anomaly", "异常"], ["stale", "过期"], ["isolated", "隔离"]];
    const edges = [["south", "南向关系"], ["federal", "联邦关系"], ["north", "北向关系"], ["self", "自锚关系"], ["dependency", "依赖"]];
    return e("div", { class: "map-legend" },
      e("div", { class: "map-legend-row" }, ...states.map(([k, text]) => e("span", { class: "map-legend-item" }, e("i", { class: "lg-dot lg-glyph glyph-" + k, "data-health": k }), e("span", null, text)))),
      e("div", { class: "map-legend-row" }, ...edges.map(([k, text]) => e("span", { class: "map-legend-item" }, e("i", { class: "lg-line edge-" + k, "data-edge-type": k }), e("span", null, text))))
    );
  }

  function mapDrillsEl() {
    const defs = [
      ["事件漏斗", "module", "events-funnel"], ["任务编排", "module", "orchestration"], ["审批", "module", "approval"],
      ["命令回执", "module", "command-receipt"], ["对账与结果判定", "module", "reconcile-unknown"],
      ["态势与记忆", "module", "situation-memory"], ["审计与证据", "module", "audit-evidence"], ["存储与注册表", "module", "storage-runtime"]
    ];
    return e("div", { class: "map-drills" }, ...defs.map(([label, view, param]) => routeButton(label, view, param, { sm: true })));
  }

  function renderMap() {
    const pipeline = state.pipeline || {};
    const funnel = pipeline.funnel || {};
    const connections = pipeline.connections || [];
    const bridge = bridgeInfo();
    const bridgePeerList = bridgePeers();
    const tasks = state.tasks || [];
    const pendingApprovals = (state.approvals || []).filter((a) => effectiveApprovalStatus(a) === "pending");
    const latestSeq = pipeline.latest_seq || state.latestSeq || 0;
    const loaded = Boolean(state.loaded);
    const silent = mapIsSilent();
    const tpViews = touchpointViews();
    const sit = state.situationDetail || {};
    const sysList = sit.systems || [];
    const sysCount = sysList.length || (sit.counts && sit.counts.systems) || 0;
    const entCount = (sit.entities || []).length || (sit.counts && sit.counts.entities) || 0;
    const anomCount = (sit.anomalies || []).length || (sit.counts && sit.counts.anomalies) || 0;
    const healthyCount = sysList.filter((x) => x && (x.health === "healthy" || x.health === "ok")).length;
    const trimmedCount = sit.trimmed_count !== undefined ? sit.trimmed_count : ((sit.counts && sit.counts.trimmed) || 0);
    const tpConnectedCount = tpViews.filter((v) => tpConnected(v)).length;
    const maxLag = connections.length ? Math.max(...connections.map((c) => Number(c.lag_ms || 0))) : null;
    const sortedEvents = (state.events || []).slice().sort((a, b) => (b.occurred_at_ms || b.received_at_ms || 0) - (a.occurred_at_ms || a.received_at_ms || 0));
    const latestEvent = sortedEvents[0] || null;
    const latestEventTs = latestEvent ? (latestEvent.occurred_at_ms || latestEvent.received_at_ms || 0) : 0;
    const dropCount = Number(funnel.dropped_no_rule_match || 0) + Number(funnel.dropped_threshold_not_met || 0) + Number(funnel.dropped_storm_suppression || 0);
    const items = feedItems();

    const live = e("span", { class: "map-live" + (state.wsConnected ? (silent ? " silent" : "") : " off") },
      e("i", null), state.wsConnected ? (silent ? "WSS 实时事件流 · 静默" : "WSS 实时事件流") : "WSS 重连中");
    const hud = e("div", { class: "map-hud" },
      e("div", { class: "map-hud-left" },
        e("span", { class: "map-kicker" }, "L1 · 总图大屏"),
        e("span", { class: "map-title" }, "运行时事件流"),
        live,
        state.wsConnected && silent ? e("span", { class: "map-silent-chip" }, "实时流静默中，最近事件 ↓") : null,
        !loaded ? e("span", { class: "map-silent-chip" }, "加载中…") : null,
        e("span", { class: "map-push-count", id: "map-ws-count" }, "推送 " + state.wsPushCount + " 条")
      ),
      e("div", { class: "map-hud-right" },
        state.estop.length ? e("span", { class: "map-hpill danger" }, "急停生效 " + state.estop.length) : null,
        state.takeovers.length ? e("span", { class: "map-hpill warn" }, "接管 " + state.takeovers.length) : null,
        e("span", { class: "map-hpill" }, transportText(pipeline.transport_mode) + " · 信用 " + (pipeline.credit !== undefined ? pipeline.credit : "—"))
      )
    );
    const silentBanner = e("div", { class: "map-silent" + (silent ? "" : " hidden") },
      e("span", { class: "map-silent-tag" }, "实时流静默中"),
      e("span", null, "最近事件 " + (latestEventTs ? fmtWhen(latestEventTs) : "—") + " · 显示快照与回放")
    );
    const snapCard = (title, value, sub, onClick) => e("button", { type: "button", class: "snap-card", onClick },
      e("span", { class: "snap-k" }, title),
      e("span", { class: "snap-v" }, value),
      e("span", { class: "snap-s" }, sub)
    );
    const snapshotStrip = e("div", { class: "map-snapshot", id: "map-snapshot" },
      snapCard("态势快照", loaded ? String(sysCount) + " 系统 · " + entCount + " 实体" : "加载中…", loaded ? "健康 " + healthyCount + "/" + sysCount + " · 异常 " + anomCount + " · 裁剪 " + trimmedCount : "", () => go("module", "situation-memory")),
      snapCard("星锚连接", loaded ? tpConnectedCount + "/" + tpViews.length + " 在线" : "加载中…", loaded ? "延迟 " + (maxLag !== null ? maxLag + "ms" : "—") + " · 信用 " + (pipeline.credit !== undefined ? pipeline.credit : "—") : "", () => { if (tpViews.length) go("touchpoint", tpViews[0].id); }),
      snapCard("星桥连接", loaded ? (bridge ? (bridge.connected_peers || 0) + "/" + bridgePeerList.length + " 已连接" : "未启用") : "加载中…", loaded ? (bridge ? ("对端 " + (bridgePeerList.map((x) => x.core_id || x.peer_id).join("、") || "未配置") + " · 隔离 " + ((bridge.quarantined_peers || []).length)) : "未配置星桥") : "", () => go("manage", "bridge")),
      snapCard("漏斗状态", loaded ? latestSeq + " 条事件" : "加载中…", loaded ? "L1 " + (funnel.l1_passed || 0) + "/" + (funnel.l1_entered || 0) + " · 触发 " + (funnel.triggered || 0) + " · 丢弃 " + dropCount : "", () => go("module", "events-funnel")),
      snapCard("最近事件回放", loaded ? (latestEventTs ? fmtWhen(latestEventTs) : "暂无事件") : "加载中…", loaded ? (latestEvent ? eventHuman(latestEvent) : "暂无事件") + " · 回放 " + items.length + " 条 · 最近事件 ↓" : "", () => { const t = $("map-feed-table"); if (t) t.scrollIntoView({ behavior: "smooth", block: "start" }); })
    );
    const model = buildMapTopology();
    const svg = renderTopologySvg(model);
    svg.setAttribute("data-base-h", String(model.H));
    const zoomBtn = (label, fn, title) => e("button", { type: "button", class: "map-zoom-btn", title: title || label, onClick: fn }, label);
    const toolbar = e("div", { class: "topo-toolbar" },
      e("div", { class: "row wrap" },
        e("span", { class: "topo-toolbar-title" }, "关系拓扑"),
        e("span", { class: "topo-flow-status", id: "map-flow-status", "data-active": "false", "data-queue": String(state.mapPulse.queue.length) }, silent ? "待触发" : "等待事件")
      ),
      e("div", { class: "map-zoom" },
        zoomBtn("−", () => mapZoomStep(svg, 0.85), "缩小"),
        e("span", { class: "map-zoom-label", id: "map-zoom-label" }, Math.round((Number(state.mapView.zoom) || 1) * 100) + "%"),
        zoomBtn("+", () => mapZoomStep(svg, 1.18), "放大"),
        zoomBtn("复位", () => { state.mapView.zoom = 1; state.mapView.panX = 0; state.mapView.panY = 0; if (svg._applyZoom) svg._applyZoom(); }, "复位缩放")
      )
    );
    const topologyWrap = e("div", { class: "map-topology-wrap" },
      toolbar,
      e("div", { class: "map-topology", id: "map-topology", dataset: { overlap: String(topoOverlapCount(model)), nodes: String(model.nodes.length), edges: String(model.edges.length) } }, svg)
    );
    const rail = e("aside", { class: "map-rail" },
      snapshotStrip,
      mapLegendEl(),
      mapDrillsEl()
    );
    const stage = e("div", { class: "map-stage" }, topologyWrap, rail);

    const feedRows = items.length ? items.map((it) => {
      const srcKind = it.source === "ws" ? "ws" : (it.source === "event" ? "event" : "hist");
      const srcLabel = it.source === "ws" ? "实时" : (it.source === "event" ? "事件回放" : "审计回放");
      return e("tr", {
        class: "clickable", dataset: { feedRow: it.id, feedSource: srcKind },
        onClick: () => {
          const link = it.link || { view: "map", param: "" };
          if (link.view === "module" && link.param === "audit-evidence" && link.auditId) state.auditFocus = link.auditId;
          go(link.view || "map", link.param || "");
        }
      },
        e("td", { class: "mono tiny" }, fmtWhen(it.ts)),
        e("td", null, e("div", { class: "feed-event" },
          e("span", { class: "feed-src" + (srcKind === "ws" ? "" : srcKind === "event" ? " event" : " hist") }, srcLabel),
          e("span", { class: "feed-title" }, it.title || it.status || "事件")
        )),
        e("td", null, e("div", { class: "map-route-cell" }, e("span", { class: "from" }, it.from || "—"), e("span", { class: "arrow" }, "→"), e("span", { class: "to" }, it.to || "—"))),
        e("td", null, e("span", { class: "feed-result" }, it.status || "—"))
      );
    }) : [e("tr", null, e("td", { colspan: 4 }, e("div", { class: "empty" }, silent ? "实时流静默中，暂无事件回放" : "暂无事件")))];

    const feedCard = e("div", { class: "card map-feed", id: "map-feed-card" },
      e("div", { class: "map-feed-head" },
        e("div", { class: "card-title" }, "最近事件", e("span", { class: "card-sub" }, silent ? "静默中 · 来自事件与审计回放（" + (latestEventTs ? fmtWhen(latestEventTs) : "—") + "）" : "实时推送 + 回放")),
        e("div", { class: "row wrap" },
          silent ? e("span", { class: "feed-state" }, "实时流静默中") : e("span", { class: "feed-state live" }, "WSS 实时")
        )
      ),
      e("div", { class: "table-wrap feed-table-wrap" },
        e("table", { class: "table compact", id: "map-feed-table" },
          e("thead", null, e("tr", null, ["时间", "事件", "流向", "结果"].map((h) => e("th", null, h)))),
          e("tbody", { id: "map-feed-body" }, feedRows)
        )
      )
    );

    return e("div", { class: "map-screen", dataset: { mapScreen: "1" } },
      e("div", { class: "map-board" }, hud, silentBanner, stage),
      feedCard
    );
  }

  function renderTodo() {
    const items = todoItems();
    let selectedKey = state.route.param || "";
    let selected = items.find((x) => x.key === selectedKey) || null;
    if (!selected && items.length) {
      selected = items[0];
      selectedKey = selected.key;
      state.route.param = selectedKey;
    }
    if (!items.length) {
      if (state.todoNotice && state.todoNotice.kind === "done") {
        return e("div", { class: "empty-page todo-complete", dataset: { todoComplete: "1" } },
          e("div", { class: "todo-done-mark" }, "✓"),
          e("div", { class: "empty-title" }, "待办已清空"),
          e("div", { class: "empty-sub" }, state.todoNotice.text || "已处理"),
          routeButton("查看任务时间线", "timeline", "", { sm: true, cls: "primary" })
        );
      }
      return e("div", { class: "empty-page" },
        e("div", { class: "empty-title" }, "暂无待办"),
        routeButton("返回总图大屏", "map", "", { sm: true })
      );
    }
    const typeLabel = { approval: "待审批", unknown: "结果判定", takeover: "接管", budget: "预算暂停" };
    const queueButtons = items.map((it) => e("button", {
      type: "button", class: "queue-item" + (it.key === selectedKey ? " active" : ""),
      dataset: { route: "todo", param: it.key }
    },
      e("div", { class: "q-top" }, e("span", { class: "q-title" }, it.title), chip(it.meta && typeof it.meta === "string" ? it.meta : (typeLabel[it.type] || it.type), it.tone, "sm")),
      e("div", { class: "q-sub" }, it.sub || "—"),
      e("div", { class: "q-meta" }, typeof it.meta === "object" && it.meta ? it.meta : null)
    ));
    const notice = state.todoNotice;
    const auto = notice && notice.kind === "advance";
    const queuePanel = e("div", { class: "queue-panel" },
      e("div", { class: "card queue-card", dataset: { todoNotice: auto ? "advance" : "" } },
        e("div", { class: "queue-head" },
          e("div", { class: "queue-title" }, "待处理", chip(String(items.length), "neutral", "sm")),
          auto ? e("span", { class: "queue-status", id: "todo-queue-status" }, "已处理 · 下一条") : null
        ),
        ...queueButtons
      )
    );
    return e("div", { class: "todo-layout" }, queuePanel, renderBrief(selected));
  }

  function renderBridgeJoinBrief(item) {
    const r = item.bridgeJoin || {};
    const rid = r.request_id || "";
    const busy = Boolean(state.bridgeUi.joinBusy[rid]);
    const reason = state.bridgeUi.joinReason[rid] || "";
    const err = state.bridgeUi.joinError[rid] || "";
    const depts = (r.allowed_depts || []).join("、") || "—";
    const head = e("div", { class: "card brief-head-card" },
      e("div", { class: "brief-head" },
        e("div", null,
          e("div", { class: "brief-title" }, "建桥申请 · " + (r.origin_core_id || "对端星核")),
          e("div", { class: "brief-sub" }, "发起核 " + (r.origin_core_id || "—") + " · 桥 ID " + (r.origin_bridge_id || "—") + " · " + fmtWhen(r.created_at_ms))
        ),
        e("div", { class: "row wrap" },
          chip("星桥", "outline", "sm"),
          statusBadge("pending")
        )
      )
    );
    const reqCard = e("div", { class: "card brief-card" },
      e("div", { class: "section-k" }, "发起核与请求范围"),
      e("div", { class: "kv-grid" },
        kv("发起核", r.origin_core_id || "—"),
        kv("对端桥 ID", r.origin_bridge_id || "—"),
        kv("对端星门 URL", r.origin_endpoint || "—", true),
        kv("对端桥公钥指纹", r.origin_fingerprint || "—", true),
        kv("允许部门", depts),
        kv("敏感度上限", r.max_sensitivity || "—"),
        kv("备注", r.note || "—"),
        kv("申请人", r.requester || "—")
      ),
      e("div", { class: "note mt8" }, "批准后双方自动配置并互 pin；拒绝后邀请码失效。")
    );
    const actionChildren = [];
    if (readOnly()) {
      actionChildren.push(e("div", { class: "note" }, "只读视图"));
    } else if (!canApprover()) {
      actionChildren.push(e("div", { class: "note" }, "仅审批人可决定"));
    } else {
      const rejectBtn = actionButton("拒绝", "bridge-join-reject", { requestId: rid }, { cls: "danger", disabled: busy || !reason.trim(), sm: true });
      actionChildren.push(e("div", { class: "field" },
        e("label", { class: "field-label-sm", for: "bridge-join-comment" }, "意见（拒绝必填）"),
        e("input", {
          id: "bridge-join-comment", class: "input wide", type: "text", placeholder: "意见或拒绝理由",
          value: reason,
          onInput: (ev) => {
            state.bridgeUi.joinReason[rid] = ev.target.value;
            rejectBtn.disabled = busy || !ev.target.value.trim();
          }
        })
      ));
      actionChildren.push(e("div", { class: "row wrap" },
        actionButton("批准建桥", "bridge-join-approve", { requestId: rid }, { cls: "primary", disabled: busy, sm: true }),
        rejectBtn
      ));
      if (err) actionChildren.push(e("div", { class: "alert error" }, err));
    }
    const actionCard = e("div", { class: "card brief-card" },
      e("div", { class: "section-k" }, "处理"),
      e("div", { class: "stack" }, actionChildren)
    );
    const impactCard = e("div", { class: "card brief-card" },
      e("div", { class: "section-k" }, "影响"),
      e("div", { class: "stack-sm" },
        e("div", { class: "meta-line" }, "批准：写入对端配置并立即互连。"),
        e("div", { class: "meta-line" }, "拒绝：邀请码失效，不建立信任。")
      )
    );
    const techBox = idBox("技术标识", [["request_id", rid], ["invite_id", r.invite_id || ""], ["审批人", state.identity ? state.identity.subject : ""]]);
    return e("div", { class: "stack" },
      head,
      e("div", { class: "brief-grid" }, reqCard, impactCard, actionCard, techBox ? e("div", { class: "card brief-card span2 tech-card" }, techBox) : null)
    );
  }

  function renderBrief(item) {
    if (item.type === "bridge_join") return renderBridgeJoinBrief(item);
    const task = item.taskId ? taskById(item.taskId) : null;
    const isApproval = item.type === "approval";
    const approval = item.approval || null;
    const unknown = item.record || null;
    const takeover = item.takeover || null;
    const reveal = approval ? validReveal(approval.approval_id) : null;
    const sub = isApproval && approval
      ? [
        approval.requester ? "请求人 " + approval.requester : "",
        approval.side_effect ? humanStatus(approval.side_effect) : "",
        approval.sensitivity ? "敏感度 " + approval.sensitivity : ""
      ].filter(Boolean).join(" · ")
      : (item.sub || "");
    const head = e("div", { class: "brief-head" },
      e("div", null,
        e("div", { class: "brief-title" }, item.title),
        e("div", { class: "brief-sub" }, sub)
      ),
      e("div", { class: "row wrap" },
        item.taskId ? routeButton("时间线", "timeline", item.taskId, { sm: true }) : null,
        e("button", { type: "button", class: "btn sm ghost", dataset: { action: "open-task-audit", taskId: item.taskId || "" } }, "审计证据")
      )
    );

    const steps = task && Array.isArray(task.steps) ? task.steps : [];
    const taskCard = e("div", { class: "card brief-card" },
      e("div", { class: "section-k" }, "任务"),
      task ? e("div", { class: "stack-sm" },
        e("div", { class: "brief-intent" }, humanText(task.intent_summary || "—")),
        e("div", { class: "meta-line" }, [task.requester || "—", task.dept_id || "—", humanStatus(task.status), "敏感度 " + (task.max_sensitivity || "—")].join(" · ")),
        steps.length ? e("div", { class: "step-list" }, steps.map((st) => e("div", { class: "step-row" },
          e("span", { class: "mono tiny" }, st.tool_name || "工具"),
          e("span", { class: "step-meta" }, [st.side_effect ? humanStatus(st.side_effect) : "", st.status ? humanStatus(st.status) : ""].filter(Boolean).join(" · "))
        ))) : null
      ) : e("div", { class: "note" }, "无任务快照")
    );

    const actionChildren = [];
    if (isApproval) actionChildren.push(renderApprovalActions(approval));
    if (item.type === "unknown") actionChildren.push(renderUnknownActions(unknown, false));
    if (takeover) {
      actionChildren.push(e("div", { class: "stack-sm" },
        e("div", { class: "meta-line" }, "接管人 " + (takeover.actor || "—") + " · " + (takeover.reason || "手动接管")),
        readOnly() ? e("div", { class: "note" }, "只读视图") :
          actionButton("交还控制权", "release-takeover", { scope: takeover.scope, target: takeover.target }, { cls: "primary", disabled: !canTakeover(), sm: true })
      ));
    }
    if (item.type === "budget") actionChildren.push(e("div", { class: "note" }, "预算暂停；等待延期或终止。"));
    if (item.taskId && item.taskId !== "") actionChildren.push(renderTaskActionStrip(task, item));
    const actionCard = e("div", { class: "card brief-card span2" },
      e("div", { class: "section-k" }, "处理"),
      e("div", { class: "stack" }, actionChildren)
    );

    const impactCard = e("div", { class: "card brief-card" },
      e("div", { class: "section-k" }, "影响"),
      e("div", { class: "stack-sm" },
        e("div", { class: "row wrap" },
          isApproval ? riskBadge(approval.risk, approval.side_effect) : null,
          isApproval && approval.rollback && approval.rollback !== "none" ? chip("可回滚", "outline", "sm") : null,
          approval ? chip("敏感度 " + (approval.sensitivity || "—"), "outline", "sm") : null
        ),
        isApproval ? e("div", { class: "meta-line" }, "工具 " + (approval.tool_name || "—") + " · 已批 " + ((approval.approvers || []).length) + "/" + (approval.required_approvals || 1)) : null,
        isApproval ? e("div", { class: "meta-line" }, "影响：" + (approval.trimmed && !reveal ? "已裁剪，揭示后可见" : humanText(approval.impact || (steps.map((s) => s.expected_impact).filter(Boolean).join("；")) || "—"))) : null,
        unknown ? e("div", { class: "meta-line" }, "工具 " + (unknown.tool_name || "—") + " · 星锚 " + (unknown.touchpoint_id || "—") + " · " + humanStatus(unknown.status)) : null
      )
    );

    const techRows = [
      ["task", task && task.task_id],
      ["approval", approval && approval.approval_id],
      ["policy", approval && approval.policy_version],
      ["manifest", task && !task.trimmed && task.manifest_id ? task.manifest_id + " · " + shortHash(task.manifest_hash) : ""],
      ["receipts", task && (task.receipt_ids || []).join(", ")],
      ["审计链", "valid=" + ((state.audit.chain || {}).valid === true ? "true" : "false") + " · count " + ((state.audit.chain || {}).count || (state.audit.records || []).length)]
    ];
    if (isApproval) {
      if (reveal) techRows.push(["args_digest", reveal.args_digest], ["idempotency", reveal.idempotency_key]);
      else if (!approval.trimmed) techRows.push(["args_digest", approval.args_digest], ["idempotency", approval.idempotency_key]);
    }
    if (unknown) techRows.push(["result_check", [unknown.task_id, unknown.run_id, unknown.step_id].filter(Boolean).join(" / ")], ["idempotency", unknown.idempotency_key], ["args_digest", unknown.args_digest]);
    const techBox = idBox("技术标识", techRows);

    return e("div", { class: "stack" },
      e("div", { class: "card brief-head-card" }, head),
      e("div", { class: "brief-grid" },
        taskCard,
        impactCard,
        actionCard,
        techBox ? e("div", { class: "card brief-card span2 tech-card" }, techBox) : null
      )
    );
  }

  function validReveal(approvalId) {
    const r = state.bgReveal[approvalId];
    if (!r) return null;
    if (r.expires_at_ms && Number(r.expires_at_ms) <= Date.now()) {
      delete state.bgReveal[approvalId];
      return null;
    }
    return r;
  }

  function renderApprovalActions(a) {
    const id = a.approval_id;
    const eff = effectiveApprovalStatus(a);
    const reveal = validReveal(id);
    const me = state.identity || {};
    const approvers = a.approvers || [];
    const need = Number(a.required_approvals || 1);
    const done = approvers.length;
    const alreadyMine = approvers.includes(me.subject);
    const isRequester = me.subject && me.subject === a.requester;
    const busy = Boolean(state.busy[id]);
    const wrap = e("div", { class: "approval-card stack", dataset: { approvalId: id, status: eff } });
    wrap.appendChild(e("div", { class: "row wrap" },
      chip("已批 " + done + "/" + need, done >= need ? "ok" : "warn", "sm"),
      statusBadge(eff),
      a.trimmed && !reveal ? chip("摘要已裁剪", "violet", "sm") : null,
      a.expires_at_ms ? e("span", { class: "tiny muted" }, "剩余 ", countdown(a.expires_at_ms)) : null
    ));
    if (state.conflicts[id]) wrap.appendChild(e("div", { class: "alert error" }, state.conflicts[id]));
    if (eff !== "pending") {
      wrap.appendChild(e("div", { class: "alert warn" }, "审批" + humanStatus(eff) + "，不可再决定。"));
      return wrap;
    }
    if (a.trimmed && !reveal) {
      wrap.appendChild(e("div", { class: "alert warn" }, "内容已裁剪 · 揭示后可审批"));
      if (canApprover()) {
        const err = state.bgError[id];
        wrap.appendChild(e("div", { class: "form-row" },
          e("div", { class: "field" },
            e("label", { class: "field-label-sm", for: "break-glass-reason" }, "揭示原因"),
            e("input", {
              id: "break-glass-reason", class: "input", type: "text", placeholder: "原因",
              value: state.bgReason[id] || "",
              onInput: (ev) => {
                state.bgReason[id] = ev.target.value;
                const b = $("break-glass-btn");
                if (b) b.disabled = busy || !ev.target.value.trim();
              }
            })
          ),
          e("div", { class: "row" },
            actionButton("揭示", "break-glass", { approvalId: id }, { id: "break-glass-btn", cls: "primary", disabled: busy || !(state.bgReason[id] || "").trim() })
          )
        ));
        if (err) wrap.appendChild(e("div", { class: "alert error" }, err));
      } else if (!readOnly()) {
        wrap.appendChild(e("div", { class: "note" }, "无揭示权限"));
      }
      if (readOnly()) wrap.appendChild(e("div", { class: "note" }, "只读视图"));
      return wrap;
    }
    if (reveal) {
      wrap.appendChild(e("div", { class: "alert info" },
        "break-glass 已揭示 · 审计记录 " + reveal.audit_id + " · 有效至 " + fmtClock(reveal.expires_at_ms) + " · 剩余 ", countdown(reveal.expires_at_ms)
      ));
      wrap.appendChild(e("div", { class: "kv-grid" },
        kv("request_summary", humanText(reveal.request_summary || "—")),
        kv("impact", humanText(reveal.impact || "—")),
        kv("rollback", humanText(reveal.rollback || "—")),
        kv("args_digest", reveal.args_digest || "—", true),
        kv("idempotency_key", reveal.idempotency_key || "—", true),
        kv("manifest", (reveal.manifest_id || "—") + " · " + shortHash(reveal.manifest_hash), true)
      ));
      if (Array.isArray(reveal.steps) && reveal.steps.length) {
        wrap.appendChild(monoList(jsonText(reveal.steps)));
      }
    }
    if (readOnly()) return wrap;
    if (!canApprover()) {
      wrap.appendChild(e("div", { class: "note" }, "无审批权限"));
      return wrap;
    }
    if (isRequester) {
      wrap.appendChild(e("div", { class: "note" }, "请求人不可审批"));
      return wrap;
    }
    if (alreadyMine) {
      wrap.appendChild(e("div", { class: "note" }, "已批准"));
      return wrap;
    }
    if (done >= need) {
      wrap.appendChild(e("div", { class: "note" }, "已满足审批人数"));
      return wrap;
    }
    const argsDigest = reveal ? reveal.args_digest : a.args_digest;
    if (!argsDigest) {
      wrap.appendChild(e("div", { class: "alert warn" }, "缺少 args_digest，需先揭示"));
      return wrap;
    }
    const comment = state.comments[id] || "";
    const rejectBtn = actionButton("拒绝", "reject", { approvalId: id }, { cls: "danger", disabled: busy || !comment.trim(), sm: true });
    wrap.appendChild(e("div", { class: "field" },
      e("label", { class: "field-label-sm", for: "approval-comment" }, "意见（拒绝必填）"),
      e("input", {
        id: "approval-comment", class: "input wide comment", type: "text", placeholder: "意见或拒绝理由",
        value: comment,
        onInput: (ev) => {
          state.comments[id] = ev.target.value;
          rejectBtn.disabled = busy || !ev.target.value.trim();
        }
      })
    ));
    wrap.appendChild(e("div", { class: "row wrap" },
      actionButton("批准", "approve", { approvalId: id }, { cls: "primary", disabled: busy, sm: true }),
      rejectBtn
    ));
    return wrap;
  }

  function renderReadonlyResult(taskId) {
    const res = state.readonlyResult[taskId];
    const err = state.readonlyError[taskId];
    const nodes = [];
    if (err) nodes.push(e("div", { class: "alert error" }, err));
    if (res) {
      nodes.push(e("div", { class: "alert ok" }, "只读核对完成 · " + (res.ticket_id || "—") + " · " + humanStatus(res.outcome)));
      nodes.push(e("div", { class: "meta-line" }, "memory_written=false · 签名有效 · 审计 " + (res.audit_id || "—")));
      const detail = idBox("回执结果", [["receipt", res.receipt_id], ["decision", res.decision], ["tool", res.tool_name]]);
      if (detail) nodes.push(detail);
      if (res.result !== undefined && res.result !== null) nodes.push(monoList(jsonText(res.result)));
    }
    return nodes;
  }

  function renderReadonlyAction(taskId) {
    if (!taskId) return null;
    if (readOnly()) return null;
    const allowed = canReadonlyCheck();
    const busy = Boolean(state.busy["ro:" + taskId]);
    return e("div", { class: "stack" },
      e("div", { class: "row wrap" },
        actionButton("只读核对", "readonly-check", { taskId }, { sm: true, disabled: !allowed || busy, title: allowed ? "只读工具，不写任务与记忆" : "需要值班/运维角色" })
      ),
      ...renderReadonlyResult(taskId)
    );
  }

  function renderUnknownActions(u, includeReadonly) {
    const key = u.task_id + "|" + u.run_id + "|" + u.step_id;
    const pending = u.status === "pending_manual_reconciliation";
    const activeTakeover = activeTakeoverForTask(u.task_id);
    const nodes = [];
    nodes.push(e("div", { class: "kv-grid" },
      kv("工具", u.tool_name || "—", true),
      kv("星锚", u.touchpoint_id || "—", true),
      kv("状态", humanStatus(u.status)),
      kv("判定", u.resolution ? "判定：" + humanStatus(u.resolution) + " · " + (u.resolved_by || "") : "—")
    ));
    const tech = idBox("技术标识", [["task / run / step", u.task_id + " / " + u.run_id + " / " + u.step_id], ["idempotency_key", u.idempotency_key], ["args_digest", u.args_digest]]);
    if (tech) nodes.push(tech);
    if (!pending) {
      nodes.push(e("div", { class: "alert info" }, "结果判定已提交 · " + humanStatus(u.status)));
      return e("div", { class: "stack" }, ...nodes);
    }
    nodes.push(e("div", { class: "alert info" }, WHY_RESULT_CHECK));
    if (readOnly()) {
      nodes.push(e("div", { class: "note" }, "只读视图"));
      return e("div", { class: "stack" }, ...nodes);
    }
    const eligible = canOps() && canTakeover();
    const resolution = state.unknownResolution[key] || "executed";
    const reason = state.unknownReason[key] || "";
    const suffix = (u.task_id + "-" + u.step_id).replace(/[^a-zA-Z0-9_-]/g, "_");
    const selId = "unknown-resolution-" + suffix;
    const reasonId = "unknown-reason-" + suffix;
    const btnId = "unknown-combined-btn-" + suffix;
    const selectEl = e("select", {
      id: selId, class: "select", disabled: !eligible || Boolean(state.busy["unknown:" + key]),
      dataset: { unknownResolution: key },
      onChange: (ev) => { state.unknownResolution[key] = ev.target.value; }
    }, [["executed", "判定：已执行"], ["not_executed", "判定：未执行"]].map(([v, label]) => {
      const opt = e("option", { value: v }, label);
      opt.selected = resolution === v;
      return opt;
    }));
    const reasonEl = e("input", {
      id: reasonId, class: "input wide", type: "text", placeholder: "判定依据",
      value: reason, disabled: !eligible || Boolean(state.busy["unknown:" + key]),
      dataset: { unknownReason: key },
      onInput: (ev) => {
        state.unknownReason[key] = ev.target.value;
        const b = $(btnId);
        if (b) b.disabled = !eligible || !ev.target.value.trim() || Boolean(state.busy["unknown:" + key]);
      }
    });
    const btn = actionButton("接管并判定", "takeover-resolve", {
      taskId: u.task_id, runId: u.run_id, stepId: u.step_id, key
    }, { id: btnId, cls: "primary", disabled: !eligible || !reason.trim() || Boolean(state.busy["unknown:" + key]), title: eligible ? "依次接管、判定、交还，写审计" : "需要 ops 与接管角色" });
    nodes.push(e("div", { class: "form-row" },
      e("div", { class: "field" }, e("label", { class: "field-label-sm", for: selId }, "判定结果"), selectEl),
      e("div", { class: "field" }, e("label", { class: "field-label-sm", for: reasonId }, "判定原因（必填）"), reasonEl)
    ));
    nodes.push(e("div", { class: "row wrap" }, btn,
      activeTakeover ? chip("已接管", "violet", "sm") : null,
      e("span", { class: "tiny muted" }, eligible ? "接管 · 判定 · 交还（写审计）" : "需要 ops 与接管角色")
    ));
    if (state.unknownError[key]) nodes.push(e("div", { class: "alert error" }, state.unknownError[key]));
    if (includeReadonly !== false) nodes.push(renderReadonlyAction(u.task_id));
    return e("div", { class: "stack" }, ...nodes);
  }

  function renderTaskActionStrip(task, item) {
    if (!task || readOnly()) return null;
    const taskId = task.task_id;
    const terminal = ["succeeded", "failed", "canceled", "rejected"].includes(task.status);
    const activeTakeover = activeTakeoverForTask(taskId);
    const nodes = [];
    if (!terminal && !activeTakeover) {
      nodes.push(e("div", { class: "form-row" },
        e("div", { class: "field" },
          e("label", { class: "field-label-sm", for: "takeover-reason" }, "接管原因"),
          e("input", {
            id: "takeover-reason", class: "input wide", type: "text", placeholder: "原因",
            value: state.takeoverReason[taskId] || "",
            onInput: (ev) => { state.takeoverReason[taskId] = ev.target.value; }
          })
        ),
        e("div", { class: "row" }, actionButton("接管任务", "takeover-task", { taskId }, { cls: "primary", disabled: !canTakeover() || Boolean(state.busy["tk:" + taskId]), title: !canTakeover() ? "需要接管角色" : "手动接管并返回交接信息", sm: true }))
      ));
      if (state.takeoverError[taskId]) nodes.push(e("div", { class: "alert error" }, state.takeoverError[taskId]));
    }
    if (canCancelTask(task)) {
      nodes.push(e("div", { class: "form-row" },
        e("div", { class: "field" },
          e("label", { class: "field-label-sm", for: "cancel-reason" }, "取消原因"),
          e("input", {
            id: "cancel-reason", class: "input wide", type: "text", placeholder: "原因",
            value: state.cancelReason[taskId] || "",
            onInput: (ev) => { state.cancelReason[taskId] = ev.target.value; }
          })
        ),
        e("div", { class: "row" }, actionButton("取消任务", "cancel-task", { taskId }, { cls: "danger", disabled: Boolean(state.busy["cancel:" + taskId]), sm: true }))
      ));
      if (state.cancelError[taskId]) nodes.push(e("div", { class: "alert error" }, state.cancelError[taskId]));
    }
    nodes.push(renderReadonlyAction(taskId));
    if (!nodes.length) return null;
    return e("div", { class: "stack" }, e("div", { class: "divider" }), ...nodes);
  }

  function timelineStageForAudit(r) {
    const ev = String((r && r.event_type) || "");
    const dec = String((r && r.decision) || "");
    if (ev === "command") return "command";
    if (ev === "receipt") return "receipt";
    if (ev === "approval") return "approval";
    if (ev === "reconcile" || ev === "takeover" || ev === "unknown" || ev === "budget") return "reconcile";
    if (ev === "admin" && (dec === "task_terminal" || dec === "task_canceling")) return "reconcile";
    if (ev === "event") return "event";
    if (ev === "funnel" || ev === "trigger") return "funnel";
    return "task";
  }

  const TIMELINE_STAGE_TITLES = { event: "事件", funnel: "漏斗", task: "任务", approval: "审批", command: "命令", receipt: "回执", reconcile: "对账" };

  function renderTimeline() {
    const task = selectedTimelineTask();
    if (!task) {
      return e("div", { class: "empty-page" },
        e("div", { class: "empty-title" }, "暂无任务"),
        e("div", { class: "empty-sub" }, "当前可见范围内没有任务。")
      );
    }
    const taskId = task.task_id;
    const audits = auditForTask(taskId).slice().sort((a, b) => (a.seq || 0) - (b.seq || 0));
    const grouped = { event: [], funnel: [], task: [], approval: [], command: [], receipt: [], reconcile: [] };
    for (const r of audits) grouped[timelineStageForAudit(r)].push(r);
    const stageKeys = ["event", "funnel", "task", "approval", "command", "receipt", "reconcile"];
    const selectedStage = stageKeys.includes(state.timelineStage) ? state.timelineStage : "";
    const approvals = approvalsForTask(taskId);
    const receipts = receiptsForTask(taskId);
    const unknownRecs = unknownsForTask(taskId);
    const takeover = activeTakeoverForTask(taskId);
    const event = state.events.find((ev) => ev.event_id && ev.event_id === task.event_id) || state.events.find((ev) => ev.seq === task.event_cursor) || null;
    const steps = task.steps || [];
    const funnel = (state.pipeline && state.pipeline.funnel) || {};
    const hasApproval = approvals.length > 0;
    const approvalPending = approvals.some((a) => effectiveApprovalStatus(a) === "pending");
    const approvalBad = approvals.some((a) => ["rejected", "expired", "canceled"].includes(effectiveApprovalStatus(a)));
    const commandAudits = audits.filter((r) => r.event_type === "command");
    const hasCommand = steps.some((s) => s.status !== "pending") || receipts.length > 0 || commandAudits.length > 0;
    const hasReceipt = receipts.length > 0;
    const badReceipt = receipts.some((r) => ["failed", "denied"].includes(r.outcome) || r.decision === "denied");
    const reconciling = steps.some((s) => s.status === "reconciling");
    const unknownPending = unknownRecs.some((u) => u.status === "pending_manual_reconciliation");
    const stageStateChip = (st) => chip(st === "done" ? "完成" : st === "active" ? "进行中" : st === "failed" ? "异常" : "未触发", st === "done" ? "ok" : st === "active" ? "info" : st === "failed" ? "danger" : "outline", "sm");

    const stageDefs = [
      { key: "event", title: "事件", state: "done", time: task.created_at_ms, summary: event ? (eventHuman(event) + " · " + (event.source || "—")) : "由事件或星门意图触发" },
      { key: "funnel", title: "漏斗", state: "done", time: 0, summary: "L1 " + (funnel.l1_passed || 0) + "/" + (funnel.l1_entered || 0) + " 通过 · 触发任务" },
      { key: "task", title: "任务", state: task.status === "succeeded" ? "done" : (["failed", "canceled", "rejected"].includes(task.status) ? "failed" : "active"), time: task.updated_at_ms, summary: humanText(task.intent_summary || "—") },
      { key: "approval", title: "审批", state: !hasApproval ? "idle" : (approvalPending ? "active" : (approvalBad ? "failed" : "done")), time: hasApproval ? approvals[0].expires_at_ms : 0, summary: !hasApproval ? "未触发审批" : "审批 " + approvals.length + " 条 · " + approvals.map((a) => humanStatus(effectiveApprovalStatus(a))).join(" / ") },
      { key: "command", title: "命令", state: !hasCommand ? "idle" : (steps.some((s) => ["dispatched", "acked", "reconciling"].includes(s.status)) ? "active" : "done"), time: commandAudits.length ? commandAudits[commandAudits.length - 1].timestamp_ms : 0, summary: hasCommand ? "已下发 " + Math.max(commandAudits.length, steps.filter((s) => s.status !== "pending").length) + " 步" : "尚未下发" },
      { key: "receipt", title: "回执", state: !hasReceipt ? (reconciling || unknownPending ? "active" : "idle") : (badReceipt ? "failed" : "done"), time: receipts.length ? (receipts[0].finished_at_ms || receipts[0].started_at_ms) : 0, summary: hasReceipt ? "回执 " + receipts.length + " 条 · " + (badReceipt ? "含失败" : "正常") : (reconciling ? "等待回执" : "暂无回执") },
      { key: "reconcile", title: "对账", state: task.reconciled ? "done" : (unknownPending ? "failed" : (reconciling || takeover || task.taken_over ? "active" : "idle")), time: 0, summary: task.reconciled ? "已对账收敛" : unknownPending ? "待人工判定" : reconciling ? (takeover || task.takeover_paused ? "已接管 · 对账冻结" : "对账中") : (hasReceipt ? "无需对账" : "未进入") }
    ];
    for (const s of stageDefs) s.audits = grouped[s.key] || [];

    const rail = e("div", { class: "chain-rail" }, stageDefs.map((s) => e("button", {
      type: "button", class: "rail-node " + s.state + (selectedStage === s.key ? " selected" : ""), dataset: { action: "jump-stage", stage: s.key }, title: s.title + " · 审计 " + s.audits.length + " 条"
    },
      e("span", { class: "rail-title" }, s.title),
      e("span", { class: "rail-sub" }, s.state === "done" ? "完成" : s.state === "active" ? "进行中" : s.state === "failed" ? "异常" : "未触发"),
      s.audits.length ? e("span", { class: "rail-count" }, "审计 " + s.audits.length) : null
    )));

    const stepsTable = steps.length ? simpleTable(["工具", "状态", "结果", "副作用"], steps.map((st) => [
      e("span", { class: "mono tiny" }, st.tool_name || "—"),
      statusBadge(st.status),
      e("span", { class: "tiny" }, humanStatus(st.outcome || "—")),
      st.side_effect ? sideEffectBadge(st.side_effect) : "—"
    ]), "暂无步骤", { compact: true }) : null;

    const approvalsTable = approvals.length ? simpleTable(["工具", "状态", "进度", "到期"], approvals.map((a) => [
      e("span", { class: "mono tiny" }, a.tool_name || "—"),
      statusBadge(effectiveApprovalStatus(a)),
      e("span", { class: "tiny" }, ((a.approvers || []).length) + "/" + (a.required_approvals || 1) + (a.trimmed ? " · 已裁剪" : "")),
      a.expires_at_ms ? countdown(a.expires_at_ms) : "—"
    ]), "暂无审批", { compact: true }) : null;

    const receiptsTable = receipts.length ? simpleTable(["工具", "种类", "结果", "验签", "对账"], receipts.map((r) => [
      e("span", { class: "mono tiny" }, r.tool_name || "—"),
      e("span", { class: "tiny" }, r.kind === "reconcile" ? "对账" : "执行"),
      e("span", { class: "tiny" }, humanStatus(r.outcome || r.decision || "—")),
      e("span", { class: "tiny" }, r.signature_valid ? "已验证" : "未验证"),
      e("span", { class: "tiny" }, humanStatus(r.reconcile_status || "—"))
    ]), "暂无回执", { compact: true }) : null;

    const unknownTable = unknownRecs.length ? simpleTable(["步骤", "状态", "判定", "原因"], unknownRecs.map((u) => [
      e("span", { class: "mono tiny" }, u.step_id || "—"),
      statusBadge(u.status),
      e("span", { class: "tiny" }, u.resolution ? "判定：" + humanStatus(u.resolution) : "—"),
      e("span", { class: "tiny break" }, shortText(u.reason || "—", 42))
    ]), "暂无结果判定记录", { compact: true }) : null;

    const commandTable = commandAudits.length ? simpleTable(["时间", "动作", "操作者"], commandAudits.slice(-5).map((r) => [
      e("span", { class: "tiny mono" }, fmtWhen(r.timestamp_ms)),
      e("span", { class: "tiny" }, auditPhrase(r)),
      e("span", { class: "tiny" }, (r.principal && r.principal.user_id) || r.requester_id || "—")
    ]), "无命令审计", { compact: true }) : null;

    const stageAuditRow = (r) => e("button", {
      type: "button", class: "stage-audit-row", dataset: { action: "open-audit", auditId: r.audit_id || "" }
    },
      e("span", { class: "mono tiny muted" }, fmtWhen(r.timestamp_ms)),
      e("span", { class: "stage-audit-main" }, auditPhrase(r)),
      e("span", { class: "tiny muted" }, (r.principal && r.principal.user_id) || r.requester_id || "")
    );

    const stageCards = stageDefs.map((s) => e("section", { class: "stage-card " + s.state + (selectedStage === s.key ? " linked" : ""), id: "stage-" + s.key },
      e("div", { class: "stage-head" },
        e("div", { class: "stage-left" }, e("span", { class: "stage-title" }, s.title), stageStateChip(s.state)),
        e("span", { class: "stage-time" }, s.time ? fmtWhen(s.time) : "—")
      ),
      selectedStage === s.key ? e("div", { class: "stage-audits", dataset: { stageAudits: s.key } },
        s.audits.length ? s.audits.slice().reverse().slice(0, 12).map(stageAuditRow) : e("div", { class: "stage-audit-empty" }, "本阶段无审计锚点")
      ) : null,
      e("p", { class: "stage-summary" }, s.summary),
      s.key === "event" ? e("div", { class: "meta-line" }, "来源 " + (task.source || "—") + " · 星锚 " + (task.source_touchpoint || "—")) : null,
      s.key === "funnel" ? e("div", { class: "meta-line" }, "模型 " + (task.model_tier || task.model_profile || "—") + " · 敏感度 " + (task.max_sensitivity || "—") + " · 预算工具调用 " + (task.budget ? task.budget.max_tool_calls : "—")) : null,
      s.key === "task" ? e("div", null, e("div", { class: "meta-line" }, [task.requester || "—", task.dept_id || "—", "工具调用 " + (task.used_tool_calls || 0), "Token 用量 " + (task.token_usage || 0)].join(" · ")), stepsTable ? e("div", { class: "mt8" }, stepsTable) : null) : null,
      s.key === "approval" ? approvalsTable : null,
      s.key === "command" ? commandTable : null,
      s.key === "receipt" ? receiptsTable : null,
      s.key === "reconcile" ? e("div", null, e("div", { class: "meta-line" }, (task.reconciled ? "已对账" : "未对账") + " · " + (task.taken_over ? "已接管" : "未接管") + (task.takeover_paused ? " · 已冻结" : "")), unknownTable ? e("div", { class: "mt8" }, unknownTable) : null) : null,
      s.key === "reconcile" && (reconciling || takeover || task.taken_over) && !readOnly() ? e("div", { class: "mt8" }, renderReadonlyAction(taskId)) : null
    ));

    const sideAudits = selectedStage ? grouped[selectedStage] : audits.slice().reverse().slice(0, 8);
    const anchorRows = sideAudits.length ? sideAudits.slice().reverse().slice(0, 16).map((r) => e("button", {
      type: "button", class: "anchor-row", dataset: { action: "open-audit", auditId: r.audit_id || "" }
    },
      e("span", { class: "anchor-time" }, fmtWhen(r.timestamp_ms)),
      e("span", { class: "anchor-main" }, auditPhrase(r)),
      e("span", { class: "anchor-actor" }, (r.principal && r.principal.user_id) || r.requester_id || "")
    )) : emptyBox(selectedStage ? "本阶段无审计锚点" : "暂无审计记录");

    const techRows = [
      ["task_id", task.task_id],
      ["event_id", task.event_id || (event && event.event_id)],
      ["trace_id", task.trace_id],
      ["run_id", task.run_id],
      ["trigger", task.trigger_id],
      ["approvals", approvals.map((a) => a.approval_id).join(", ")],
      ["receipts", receipts.map((r) => r.receipt_id).join(", ")],
      ["manifest", task.trimmed ? "" : (task.manifest_id || "") + (task.manifest_hash ? " · " + task.manifest_hash : "")]
    ];
    const techBox = idBox("技术标识", techRows);

    const side = e("div", { class: "timeline-side" },
      e("div", { class: "card side-panel", dataset: { auditStage: selectedStage || "all" } },
        e("div", { class: "card-head" },
          e("div", { class: "panel-title" }, selectedStage ? "审计 · " + TIMELINE_STAGE_TITLES[selectedStage] : "审计"),
          e("div", { class: "row" },
            selectedStage ? actionButton("全部", "clear-timeline-stage", null, { sm: true }) : null,
            chip(sideAudits.length + " 条", "outline", "sm"),
            chip("valid=" + String((state.audit.chain || {}).valid === true), (state.audit.chain || {}).valid === true ? "ok" : "danger", "sm")
          )
        ),
        e("div", { class: "anchor-list" }, anchorRows)
      ),
      techBox ? e("div", { class: "card side-panel tech-card" }, techBox) : null,
      taskActionSide(task, takeover)
    );

    return e("div", null,
      e("div", { class: "toolbar mb10" },
        e("select", {
          id: "task-select", class: "select", onChange: (ev) => { if (ev.target.value) go("timeline", ev.target.value); }
        }, state.tasks.slice().sort((a, b) => (b.updated_at_ms || 0) - (a.updated_at_ms || 0)).map((t) => {
          const opt = e("option", { value: t.task_id }, humanStatus(t.status) + " · " + shortText(humanText(t.intent_summary || t.task_id), 46) + " · " + fmtWhen(t.updated_at_ms));
          opt.selected = t.task_id === taskId;
          return opt;
        })),
        e("span", { class: "spacer" }),
        task.trimmed ? chip("已裁剪", "violet", "sm") : null,
        taskActionSide && itemKeyForTask(taskId) ? routeButton("决策简报", "todo", itemKeyForTask(taskId), { sm: true }) : null
      ),
      e("div", { class: "timeline-summary" },
        statusBadge(task.status),
        e("span", { class: "ts-title" }, humanText(task.intent_summary || "—"))
      ),
      task.trimmed ? e("div", { class: "alert warn mb10" }, "已裁剪：当前身份敏感度不足，部分字段已隐藏。") : null,
      rail,
      e("div", { class: "timeline-layout" }, e("div", { class: "stack" }, ...stageCards), side)
    );
  }

  function itemKeyForTask(taskId) {
    const items = todoItems();
    const hit = items.find((x) => x.taskId === taskId);
    return hit ? hit.key : "";
  }

  function taskActionSide(task, takeover) {
    if (readOnly()) {
      return e("div", { class: "card side-panel" }, e("div", { class: "panel-title" }, "操作"), e("div", { class: "note mt6" }, "只读视图"));
    }
    const taskId = task.task_id;
    const terminal = ["succeeded", "failed", "canceled", "rejected"].includes(task.status);
    const children = [];
    children.push(renderReadonlyAction(taskId));
    if (!terminal && !takeover && canTakeover()) {
      children.push(e("div", { class: "field" },
        e("label", { class: "field-label-sm", for: "takeover-reason" }, "接管原因"),
        e("input", { id: "takeover-reason", class: "input wide sm", type: "text", value: state.takeoverReason[taskId] || "", onInput: (ev) => { state.takeoverReason[taskId] = ev.target.value; } })
      ));
      children.push(actionButton("接管任务", "takeover-task", { taskId }, { sm: true, cls: "primary", disabled: Boolean(state.busy["tk:" + taskId]) }));
      if (state.takeoverError[taskId]) children.push(e("div", { class: "alert error" }, state.takeoverError[taskId]));
    }
    if (takeover && canTakeover()) {
      children.push(actionButton("交还控制权", "release-takeover", { scope: takeover.scope, target: takeover.target }, { sm: true, cls: "primary" }));
    }
    if (canCancelTask(task)) {
      children.push(e("div", { class: "field" },
        e("label", { class: "field-label-sm", for: "cancel-reason" }, "取消原因"),
        e("input", { id: "cancel-reason", class: "input wide sm", type: "text", value: state.cancelReason[taskId] || "", onInput: (ev) => { state.cancelReason[taskId] = ev.target.value; } })
      ));
      children.push(actionButton("取消任务", "cancel-task", { taskId }, { sm: true, cls: "danger", disabled: Boolean(state.busy["cancel:" + taskId]) }));
      if (state.cancelError[taskId]) children.push(e("div", { class: "alert error" }, state.cancelError[taskId]));
    }
    if (!children.length) children.push(e("div", { class: "note" }, "无可用操作"));
    return e("div", { class: "card side-panel" }, e("div", { class: "card-head" }, e("div", { class: "panel-title" }, "操作")), e("div", { class: "stack" }, ...children));
  }

  function renderTouchpoint() {
    const list = touchpointViews();
    const id = selectedTouchpointId();
    if (!id) {
      return e("div", { class: "empty-page" },
        e("div", { class: "empty-title" }, "暂无星锚"),
        e("div", { class: "empty-sub" }, "")
      );
    }
    const v = list.find((x) => x.id === id) || { id, reg: null, access: null, conn: null };
    const reg = v.reg || {};
    const conn = v.conn || {};
    const access = v.access || {};
    const status = tpStatus(v);
    const tools = reg.tools || [];
    const skills = reg.skills || [];
    const sources = reg.event_sources || [];
    const warnings = (reg.warnings || []).concat(access.warnings || []);
    const tpAudits = (state.audit.records || []).filter((r) => r.touchpoint_id === id || (r.detail && String(r.detail).includes(id))).sort((a, b) => (b.seq || 0) - (a.seq || 0)).slice(0, 8);
    const relatedTasks = state.tasks.filter((t) => t.source_touchpoint === id || (t.steps || []).some((st) => st.touchpoint_id === id));
    const takeover = activeTakeoverForTouchpoint(id);
    const rejected = access.rejected_count || 0;
    const manifest = reg.manifest_version || access.manifest_version || "";

    const facts = [
      fact("类型", tpKindText(v), tpQuarantined(v) ? "已隔离" : "运行时注册"),
      fact("状态", humanStatus(status), tpConnected(v) ? "已连接" : "未连接"),
      fact("延迟", conn.lag_ms !== undefined ? conn.lag_ms + "ms" : "—", conn.last_heartbeat_ms ? "心跳 " + fmtClock(conn.last_heartbeat_ms) : ""),
      fact("队列 / 信用", (conn.queue_depth !== undefined ? conn.queue_depth : "—") + " / " + (conn.credits_remaining !== undefined ? conn.credits_remaining : "—"), ""),
      fact("工具", String(tools.length || access.tools_count || 0), skills.length || access.skills_count || 0 ? (skills.length || access.skills_count || 0) + " 个 Skill" : ""),
      fact("Skill", String(skills.length || access.skills_count || 0), ""),
      fact("事件源", String(sources.length), sources.join(" · "))
    ];

    const connCard = card("身份、连接与租约", null,
      tpQuarantined(v) ? e("div", { class: "alert error" }, "已隔离：" + (reg.quarantine_reason || access.quarantine_reason || "证书吊销或失陷判定") + "；新任务拒绝、在途任务收敛、审批拦截、事件与命令双向隔离。") : null,
      e("div", { class: "kv-grid" },
        kv("星锚", id, true),
        kv("类型", tpKindText(v)),
        kv("归属 / 范围", (reg.owner_dept || access.owner_dept || "—") + " / " + scopeText(reg.scope || access.scope)),
        kv("连接状态", humanStatus(conn.state || status)),
        kv("最后心跳", conn.last_heartbeat_ms ? fmtTime(conn.last_heartbeat_ms) : "—"),
        kv("信用授予 / 已用", (conn.credit_granted_total !== undefined ? conn.credit_granted_total : "—") + " / " + (conn.credit_consumed_total !== undefined ? conn.credit_consumed_total : "—")),
        kv("接入白名单", access.whitelisted ? "已授权" : "未授权")
      ),
      warnings.length ? e("div", { class: "alert warn mt8" }, warnings[0]) : null,
      rejected > 0 ? e("div", { class: "meta-line mt8" }, "最近拒绝 " + humanStatus(access.last_reject_decision || "rejected") + " · " + fmtTime(access.last_reject_at_ms) + (access.last_reject_reason ? " · " + rejectReasonText(access.last_reject_reason) : "")) : null
    );

    const toolsCard = card("工具契约（" + tools.length + "）", null,
      tools.length ? e("div", { class: "tool-list" }, tools.map((t) => e("div", { class: "tool-row" },
        e("div", { class: "tool-main" },
          e("span", { class: "tool-name" }, t.name || "—"),
          e("span", { class: "tool-desc-inline" }, t.description ? shortText(humanText(t.description), 64) : "")
        ),
        e("div", { class: "row wrap" },
          sideEffectBadge(t.side_effect),
          chip(sensText(t.sensitivity || "S3"), "outline", "sm")
        )
      ))) : emptyBox("未注册工具")
    );

    const skillsCard = card("Skill 清单（" + skills.length + "）", null,
      skills.length ? e("div", { class: "stack-sm" }, skills.map((sk) => e("div", { class: "skill-row" },
        e("div", { class: "row wrap" },
          e("span", { class: "tool-name" }, (sk.skill_id || "skill") + "@" + (sk.version || "—")),
          chip(sensText(sk.sensitivity || "—"), "outline", "sm"),
          sk.bound_mcp_server ? chip("MCP " + sk.bound_mcp_server, "outline", "sm") : null
        ),
        e("div", { class: "tool-desc-inline" }, sk.purpose || sk.name || "—"),
        idBox("技术标识", [["permissions", (sk.permissions || []).join(", ")], ["bound_tools", (sk.bound_tools || []).join(", ")], ["digest", sk.digest], ["历史版本", (sk.history_versions || []).join(", ")]])
      ))) : emptyBox("未注册 Skill")
    );

    const activityCard = card("最近活动", null,
      tpAudits.length ? simpleTable(["时间", "动作", "操作者"], tpAudits.map((r) => [
        e("span", { class: "tiny mono" }, fmtWhen(r.timestamp_ms)),
        e("span", { class: "tiny" }, auditPhrase(r)),
        e("span", { class: "tiny" }, (r.principal && r.principal.user_id) || r.requester_id || "—")
      ]), "暂无活动", { compact: true }) : emptyBox("暂无活动")
    );

    const relatedCard = card("关联任务（" + relatedTasks.length + "）", null,
      relatedTasks.length ? simpleTable(["状态", "意图", ""], relatedTasks.slice(0, 6).map((t) => [
        statusBadge(t.status),
        e("span", { class: "tiny break" }, shortText(humanText(t.intent_summary || "—"), 52)),
        routeButton("时间线", "timeline", t.task_id, { sm: true })
      ]), "暂无关联任务", { compact: true }) : emptyBox("暂无关联任务")
    );

    const actions = [];
    if (readOnly()) {
      actions.push(e("div", { class: "note" }, "只读视图"));
    } else {
      actions.push(e("div", { class: "tp-action" },
        e("span", { class: "t" }, "急停该星锚"),
        e("button", {
          type: "button", class: "btn sm danger", disabled: !canEstop("touchpoint"),
          dataset: { action: "open-estop-touchpoint", target: id }
        }, "急停该星锚")
      ));
      if (takeover) {
        actions.push(e("div", { class: "tp-action" },
          e("span", { class: "t" }, "已接管 · " + (takeover.actor || "—")),
          canTakeover() ? actionButton("交还控制权", "release-takeover", { scope: "touchpoint", target: id }, { sm: true, cls: "primary" }) : chip("无接管角色", "outline", "sm")
        ));
      } else {
        actions.push(e("div", { class: "tp-action" },
          e("span", { class: "t" }, "接管星锚"),
          e("div", { class: "row wrap" },
            e("input", {
              class: "input sm", type: "text", placeholder: "接管原因", value: state.tpTakeoverReason[id] || "",
              disabled: !canTakeover(), onInput: (ev) => { state.tpTakeoverReason[id] = ev.target.value; }
            }),
            actionButton("接管", "takeover-touchpoint", { target: id }, { sm: true, disabled: !canTakeover() || Boolean(state.busy["tk-tp:" + id]) })
          )
        ));
      }
      if (state.tpError[id]) actions.push(e("div", { class: "alert error" }, state.tpError[id]));
    }

    const techRows = [
      ["connection_id", reg.connection_id || conn.connection_id],
      ["cert_identity", conn.cert_identity],
      ["cert_serial", conn.cert_serial],
      ["acked_command_seq", conn.acked_command_seq !== undefined ? String(conn.acked_command_seq) : ""],
      ["manifest", manifest],
      ["registered_at", reg.registered_at_ms ? fmtTime(reg.registered_at_ms) : ""],
      ["rejected_count", String(rejected)],
      ["last_reject_reason", access.last_reject_reason || ""]
    ];
    const techBox = idBox("技术标识", techRows);

    const side = e("div", { class: "timeline-side" },
      card("可执行动作", null, e("div", { class: "tp-actions" }, ...actions)),
      techBox ? e("div", { class: "card side-panel tech-card" }, techBox) : null
    );

    return e("div", null,
      e("div", { class: "facts" }, ...facts),
      e("div", { class: "timeline-layout" },
        e("div", { class: "stack" }, connCard, toolsCard, skillsCard, activityCard, relatedCard),
        side
      )
    );
  }

  function taskLabel(t) {
    if (!t) return "—";
    const raw = t.intent_summary || t.reason || "";
    if (raw) return shortText(humanText(raw), 64);
    return t.task_id ? shortText(t.task_id, 28) : "—";
  }

  function skillRefText(v) {
    return String(v || "").replace(/#sha256:[0-9a-f]+/ig, "");
  }

  function payloadDetailText(v) {
    const map = { monitored_unit_inactive: "监控单元未运行", started_after_stop: "停止后重新启动", unexpected_stop: "非预期停止", inactive: "未运行" };
    const t = String(v || "");
    return map[t] || humanText(t);
  }

  function payloadSummary(ev) {
    const p = ev ? ev.payload : null;
    if (p && typeof p === "object") {
      const d = p.detail || p.message || p.summary || p.reason;
      if (d) return shortText(payloadDetailText(d), 56);
      if (p.trigger_id) return shortText("触发规则 " + p.trigger_id + " · 计数 " + (p.count !== undefined ? p.count : "—") + (p.limit !== undefined ? " / 上限 " + p.limit : ""), 56);
      if (p.name && ev && ev.event_type === "governance.cert_expiry") return shortText("证书 " + p.name + " · 剩余 " + (p.days_remaining !== undefined ? p.days_remaining : "—") + " 天" + (p.status ? "（" + humanStatus(p.status) + "）" : ""), 56);
      return "—";
    }
    return shortText(p !== undefined && p !== null ? p : (ev ? ev.event_id : ""), 48);
  }

  function humanText(v) {
    let t = String(v === null || v === undefined ? "" : v);
    if (!t) return t;
    const pairs = [
      ["inactive/dead", "未运行"], ["monitored_unit_inactive", "监控单元未运行"],
      ["started_after_stop", "停止后重新启动"], ["unexpected_stop", "非预期停止"],
      ["REVERSIBLE_WRITE", "可逆写"], ["IRREVERSIBLE_WRITE", "不可逆写"], ["READ_ONLY", "只读"],
      ["reversible_write", "可逆写"], ["irreversible_write", "不可逆写"], ["read_only", "只读"]
    ];
    for (const [a, b] of pairs) t = t.split(a).join(b);
    t = t.replace(/（READ_ONLY，/g, "（").replace(/只读（只读，/g, "只读（");
    t = t.replace(/\breason=/g, "原因=");
    t = t.replace(/\btrigger_id=/g, "触发规则=");
    t = t.replace(/\bpercent=/g, "百分比=");
    t = t.replace(/\bskill=/g, "Skill=");
    t = t.replace(/\bevent=/g, "事件=");
    t = t.replace(/\btool=/g, "工具=");
    t = t.replace(/\bcommand=/g, "命令=");
    t = t.replace(/\bmanifest=/g, "清单=");
    t = t.replace(/\bidempotent_replay=(true|false)/g, (m, x) => "幂等重放=" + (x === "true" ? "是" : "否"));
    t = t.replace(/\bapprovers=/g, "审批人=");
    t = t.replace(/\bcomment=/g, "意见=");
    t = t.replace(/\brole=/g, "角色=");
    t = t.replace(/\bdays_remaining=/g, "剩余天数=");
    t = t.replace(/status=([a-z_]+)/g, (m, x) => "状态=" + humanStatus(x));
    t = t.replace(/outcome=([a-z_]+)/g, (m, x) => "结果=" + humanStatus(x));
    t = t.replace(/decision=([a-z_]+)/g, (m, x) => "决定=" + humanStatus(x));
    t = t.replace(/risk=([a-z_]+)/g, (m, x) => "风险=" + humanStatus(x));
    t = t.replace(/side_effect=(true|false)/g, (m, x) => "副作用=" + (x === "true" ? "是" : "否"));
    t = t.replace(/action=(read|write)/g, (m, x) => "动作=" + (x === "read" ? "读取" : "写入"));
    t = t.replace(/\bsteps=(\d+)/g, "步骤=$1");
    t = t.replace(/\breceipts=(\d+)/g, "回执=$1");
    t = t.replace(/\bapprovals=(\d+)/g, "审批=$1");
    t = t.replace(/\bdept=/g, "部门=");
    t = t.replace(/\bskill_ref=/g, "Skill=");
    t = t.replace(/\bcount=/g, "计数=");
    t = t.replace(/\blimit=/g, "上限=");
    t = t.replace(/\bname=/g, "名称=");
    return t;
  }

  function entityTypeText(v) {
    const map = { "governance.alert": "治理告警", "os.unit.failed": "单元失败", "os.service.abnormal_restart": "服务异常重启", "alert.raised": "告警事件" };
    const t = String(v || "");
    return map[t] || humanText(t);
  }

  function rejectReasonText(v) {
    const t = String(v || "");
    if (t.includes("ERR_AUTH_CERT_REVOKED")) return "证书已吊销";
    if (t.includes("ERR_AUTH_CERT_EXPIRED")) return "证书已过期";
    if (t.includes("server pin misconfigured")) return "服务端证书固定配置不匹配";
    return t;
  }

  const WHY_RESULT_CHECK = "命令已下发但结果未确认；需人工判定，不自动重试写操作";

  function scopeText(v) {
    const s = String(v || "");
    const map = { "dept-private": "部门内专用", dept_private: "部门内专用", shared: "共享", public: "公开", global: "全局", dept: "域", touchpoint: "星锚", task: "任务" };
    return map[s] || (s || "—");
  }

  function transportText(v) {
    const s = String(v || "");
    const map = { mtls: "mTLS", dev_plaintext: "开发明文", plaintext: "明文", insecure: "明文", tls: "TLS" };
    return map[s] || (s || "—");
  }

  function idpText(v) {
    const s = String(v || "");
    const map = { local: "本地 IdP", oidc: "OIDC", jwks: "JWKS" };
    return map[s] || (s || "—");
  }

  function takeoverTitle(r) {
    if (!r) return "—";
    if (r.scope === "task") return "任务 · " + taskLabel(taskById(r.target) || { task_id: r.target, intent_summary: "" });
    if (r.scope === "touchpoint") return "星锚 · " + (r.target || "—");
    if (r.scope === "dept") return "域 · " + (r.target || "—");
    return "全局";
  }

  function memoryStatusBadge(v) {
    const s = String(v || "");
    const map = { candidate: ["候选", "warn"], active: ["生效", "ok"], rejected: ["已拒绝", "danger"], admitted: ["已收录", "ok"], pending: ["待审核", "warn"], archived: ["已归档", ""] };
    if (map[s]) return badge(map[s][0], map[s][1]);
    return s ? statusBadge(s) : badge("—", "");
  }

  function healthBadge(v) {
    const s = String(v || "");
    const map = { healthy: ["健康", "ok"], ok: ["正常", "ok"], warning: ["告警", "warn"], degraded: ["降级", "warn"], critical: ["严重", "danger"], failed: ["故障", "danger"], unknown: ["未知", ""] };
    if (map[s]) return badge(map[s][0], map[s][1]);
    return s ? statusBadge(s) : badge("—", "");
  }

  function moduleRelated(tasks) {
    const list = (tasks || []).slice(0, 8);
    return card("关联任务", routeButton("任务看板 →", "module", "orchestration", { sm: true }),
      list.length ? simpleTable(["任务", "状态", "更新时间", "入口"], list.map((t) => [
        e("span", { class: "tiny break" }, taskLabel(t)),
        statusBadge(t.status),
        e("span", { class: "tiny mono" }, fmtWhen(t.updated_at_ms)),
        routeButton("时间线", "timeline", t.task_id, { sm: true })
      ]), "暂无任务", { compact: true }) : emptyBox("暂无任务")
    );
  }

  function moduleAudit(types, limit) {
    const set = new Set(types || []);
    const rows = (state.audit.records || []).filter((r) => set.size === 0 || set.has(r.event_type)).sort((a, b) => (b.seq || 0) - (a.seq || 0)).slice(0, limit || 10);
    return card("最近活动", routeButton("审计与证据 →", "module", "audit-evidence", { sm: true }),
      rows.length ? simpleTable(["时间", "动作", "操作者", "详情"], rows.map((r) => [
        e("span", { class: "tiny mono" }, fmtWhen(r.timestamp_ms)),
        e("span", { class: "tiny" }, auditPhrase(r)),
        e("span", { class: "tiny" }, (r.principal && r.principal.user_id) || r.requester_id || "—"),
        e("span", { class: "tiny muted break" }, shortText(humanText(r.detail || ""), 72))
      ]), "暂无活动", { compact: true }) : emptyBox("暂无活动")
    );
  }

  function moduleHeader() {
    return null;
  }

  function renderModule() {
    const id = selectedModuleId();
    switch (id) {
      case "events-funnel": return renderEventsModule();
      case "orchestration": return renderOrchestrationModule();
      case "approval": return renderApprovalModule();
      case "command-receipt": return renderCommandReceiptModule();
      case "reconcile-unknown": return renderReconcileModule();
      case "situation-memory": return renderSituationModule();
      case "audit-evidence": return renderAuditModule();
      case "storage-runtime": return renderStorageModule();
      default: return e("div", null, emptyBox("选择左侧模块查看细节"));
    }
  }

  const FUNNEL_LABELS = {
    l1_entered: "进入 L1", l1_passed: "通过 L1", threshold_met: "达到阈值", triggered: "触发任务",
    estop_blocked: "急停阻断", takeover_blocked: "接管阻断", dropped_no_rule_match: "丢弃 · 无规则匹配",
    dropped_threshold_not_met: "丢弃 · 未达阈值", dropped_storm_suppression: "丢弃 · 风暴抑制",
    trigger_no_match: "未匹配触发", wakeup_quota_exceeded: "唤醒配额耗尽",
    cert_expiry_critical: "证书到期 · 紧急", cert_expiry_warning: "证书到期 · 提醒",
    wakeup_limit_exhausted: "唤醒配额耗尽", wakeup_limit_overrun: "唤醒配额超限", wakeup_limit_warning: "唤醒配额提醒"
  };

  const CONSUMER_LABELS = { funnel: "漏斗", trigger: "触发", situation: "态势", memory: "记忆", audit: "审计", orchestration: "编排" };

  function priorityView(p) {
    const s = String(p === null || p === undefined ? "" : p).toUpperCase();
    if (s === "CRITICAL" || s === "URGENT") return { label: "紧急", tone: "danger" };
    if (s === "HIGH") return { label: "高", tone: "warn" };
    if (s === "MEDIUM" || s === "NORMAL") return { label: "中", tone: "info" };
    if (s === "LOW") return { label: "低", tone: "outline" };
    return { label: s ? humanStatus(s) : "—", tone: "outline" };
  }

  function renderEventsModule() {
    const pipeline = state.pipeline || {};
    const f = pipeline.funnel || {};
    const events = (state.events || []).slice().reverse();
    const consumers = pipeline.consumers || {};
    const acked = pipeline.acked_cursors || {};
    const latest = pipeline.latest_seq || state.latestSeq || 0;
    const dropped = (f.dropped_no_rule_match || 0) + (f.dropped_threshold_not_met || 0) + (f.dropped_storm_suppression || 0) + (f.trigger_no_match || 0) + (f.wakeup_quota_exceeded || 0);
    const facts = [
      fact("L1 入口", f.l1_entered || 0, "进入漏斗的事件"),
      fact("L1 通过", f.l1_passed || 0, "规则通过"),
      fact("触发任务", f.triggered || 0, "达到触发条件"),
      fact("阻断", (f.estop_blocked || 0) + (f.takeover_blocked || 0), "急停 / 接管"),
      fact("丢弃", dropped, "未命中 / 阈值 / 风暴抑制"),
      fact("消费积压", pipeline.consumer_backlog !== undefined ? pipeline.consumer_backlog : "—", "最慢消费者落后")
    ];
    const funnelRows = Object.entries(f).filter(([, v]) => Number(v) > 0).sort((a, b) => Number(b[1]) - Number(a[1])).map(([k, v]) => [
      e("span", { class: "tiny" }, FUNNEL_LABELS[k] || k), e("span", { class: "mono" }, String(v))
    ]);
    const consumerRows = Object.entries(consumers).map(([k, v]) => [
      e("span", { class: "tiny" }, CONSUMER_LABELS[k] || k), e("span", { class: "mono tiny" }, String(v)),
      e("span", { class: "mono tiny" }, String(acked[k] !== undefined ? acked[k] : "—")),
      e("span", { class: "mono tiny" }, String(Math.max(0, Number(latest) - Number(v)))),
      badge(Number(v) >= Number(latest) ? "已追平" : "积压", Number(v) >= Number(latest) ? "ok" : "warn")
    ]);
    const eventRows = events.slice(0, 80).map((ev) => {
      const pr = priorityView(ev.priority);
      return [
        e("span", { class: "tiny mono nowrap" }, fmtWhen(ev.received_at_ms || ev.occurred_at_ms)),
        e("span", { class: "tiny" }, ev.source || "—"),
        e("span", { class: "tiny break" }, eventHuman(ev)),
        chip(pr.label, pr.tone, "sm"),
        chip(sensText(ev.sensitivity || "S3"), ev.trimmed ? "violet" : "outline", "sm"),
        e("span", { class: "tiny mono" }, ev.touchpoint_id || "—"),
        ev.trimmed ? chip("已按敏感度摘要裁剪", "violet", "sm") : e("span", { class: "tiny muted break" }, payloadSummary(ev))
      ];
    });
    return e("div", { class: "stack" },
      e("div", { class: "facts" }, ...facts),
      e("div", { class: "grid-2" },
        card("漏斗快照", null, simpleTable(["环节", "计数"], funnelRows, "暂无漏斗计数（全部为 0）", { compact: true })),
        card("消费者游标", null, simpleTable(["消费者", "位置", "已确认", "落后", "状态"], consumerRows, "暂无消费者游标", { compact: true }))
      ),
      card("事件日志（最近 " + Math.min(80, events.length) + " 条）", chip("敏感度裁剪由服务端执行", "outline", "sm"),
        simpleTable(["时间", "来源", "事件", "优先级", "敏感度", "星锚", "内容"], eventRows, "暂无事件（实时流静默中；当前身份可见范围内无事件日志）", { compact: true })
      ),
      moduleAudit(["funnel", "trigger", "intent"], 8),
      moduleRelated(state.tasks.slice().sort((a, b) => (b.updated_at_ms || 0) - (a.updated_at_ms || 0)))
    );
  }

  function renderOrchestrationModule() {
    const tasks = state.tasks.slice().sort((a, b) => (b.updated_at_ms || 0) - (a.updated_at_ms || 0));
    const count = (pred) => tasks.filter(pred).length;
    const facts = [
      fact("任务总数", tasks.length, "当前可见范围"),
      fact("在途", count((t) => ["received", "planning", "running", "reconciling", "canceling"].includes(t.status)), "接收 / 规划 / 运行 / 对账"),
      fact("待审批", count((t) => t.status === "waiting_approval"), "等待人工决定"),
      fact("预算暂停", count((t) => t.status === "waiting_budget"), "等待续批或终止"),
      fact("已完成", count((t) => t.status === "succeeded"), "成功结束"),
      fact("失败 / 取消", count((t) => ["failed", "canceled", "rejected"].includes(t.status)), "未成功结束")
    ];
    const rows = tasks.map((t) => [
      e("span", { class: "tiny break" }, t.trimmed ? "敏感度裁剪 · 步骤与参数已隐藏" : taskLabel(t)),
      statusBadge(t.status),
      e("span", { class: "tiny" }, (t.requester || "—") + " · " + (t.dept_id || "—")),
      e("span", { class: "tiny" }, (t.steps || []).length + " 步" + (t.taken_over ? " · 接管中" : "")),
      e("span", { class: "tiny mono nowrap" }, fmtWhen(t.updated_at_ms)),
      routeButton("时间线", "timeline", t.task_id, { sm: true })
    ]);
    return e("div", { class: "stack" },
      e("div", { class: "facts" }, ...facts),
      card("任务看板（" + tasks.length + "）", chip("按更新时间倒序", "outline", "sm"),
        simpleTable(["任务", "状态", "请求人 · 部门", "步骤", "更新时间", "入口"], rows, "暂无任务", { compact: true })
      ),
      moduleAudit(["intent", "assembly", "admin"], 8)
    );
  }

  function renderApprovalModule() {
    const all = state.approvals || [];
    const by = (s) => all.filter((a) => effectiveApprovalStatus(a) === s).length;
    const pending = all.filter((a) => effectiveApprovalStatus(a) === "pending");
    const facts = [
      fact("待审批", pending.length, "未过期待决定"),
      fact("已批准", by("approved"), "通过"),
      fact("已拒绝", by("rejected"), "驳回"),
      fact("已过期", by("expired"), "超时失效"),
      fact("已取消", by("canceled"), "急停 / 取消 / 接管"),
      fact("不可逆门槛", "2 人", "互异非请求人")
    ];
    const sorted = all.slice().sort((a, b) => {
      const pa = effectiveApprovalStatus(a) === "pending" ? 0 : 1;
      const pb = effectiveApprovalStatus(b) === "pending" ? 0 : 1;
      if (pa !== pb) return pa - pb;
      return (b.created_at_ms || 0) - (a.created_at_ms || 0);
    });
    const rows = sorted.map((a) => {
      const eff = effectiveApprovalStatus(a);
      const task = a.task_id ? taskById(a.task_id) : null;
      return e("tr", { dataset: { approvalId: a.approval_id, status: eff }, title: "审批 " + a.approval_id },
        e("td", null, e("span", { class: "tiny break" }, task ? taskLabel(task) : (a.summary ? shortText(a.summary, 48) : "—"))),
        e("td", null, e("span", { class: "tiny mono" }, a.tool_name || "—")),
        e("td", null, riskBadge(a.risk, a.side_effect)),
        e("td", null, e("span", { class: "tiny mono" }, ((a.approvers || []).length) + "/" + (a.required_approvals || 1))),
        e("td", null, statusBadge(eff)),
        e("td", null, a.trimmed ? chip("已裁剪", "violet", "sm") : chip(sensText(a.sensitivity), "outline", "sm")),
        e("td", null, a.expires_at_ms ? countdown(a.expires_at_ms) : "—"),
        e("td", null, routeButton("决策简报", "todo", "approval:" + a.approval_id, { sm: true }))
      );
    });
    const table = e("div", { class: "table-wrap scroll-box" },
      e("table", { class: "table compact", id: "approval-table" },
        e("thead", null, e("tr", null, ["事项", "工具", "风险", "进度", "状态", "敏感度", "到期", "入口"].map((h) => e("th", null, h)))),
        e("tbody", null, rows.length ? rows : e("tr", null, e("td", { colspan: 8 }, e("div", { class: "empty" }, "暂无审批记录"))))
      )
    );
    return e("div", { class: "stack" },
      e("div", { class: "facts" }, ...facts),
      card("审批记录（" + all.length + "）", chip("待审批优先", "outline", "sm"), table),
      moduleAudit(["approval"], 8)
    );
  }

  function renderCommandReceiptModule() {
    const receipts = state.receipts || [];
    const verified = receipts.filter((r) => r.signature_valid === true || r.signature_status === "verified").length;
    const bad = receipts.filter((r) => ["failed", "denied"].includes(r.outcome) || r.decision === "denied").length;
    const idem = receipts.filter((r) => r.idempotency_hit).length;
    const facts = [
      fact("回执总数", receipts.length, "可见范围"),
      fact("验签通过", verified + "/" + receipts.length, "签名有效"),
      fact("失败 / 拒绝", bad, "执行失败或拒绝"),
      fact("幂等命中", idem, "重放保护"),
      fact("对账中 / 结果待确认", receipts.filter((r) => ["in_progress", "unknown"].includes(r.reconcile_status)).length, "待对账"),
      fact("来源", "告警 / 运维", "星锚回执")
    ];
    const sorted = receipts.slice().sort((a, b) => (b.finished_at_ms || b.started_at_ms || 0) - (a.finished_at_ms || a.started_at_ms || 0));
    if (!sorted.some((r) => r.receipt_id === state.selectedReceiptId) && sorted.length) state.selectedReceiptId = sorted[0].receipt_id;
    const rows = sorted.map((r) => e("tr", {
      class: "clickable" + (r.receipt_id === state.selectedReceiptId ? " selected" : ""),
      dataset: { receiptId: r.receipt_id },
      onClick: () => {
        const sc = $("receipt-list-scroll");
        state.receiptScroll = sc ? sc.scrollTop : 0;
        state.selectedReceiptId = r.receipt_id;
        renderApp();
      }
    },
      e("td", null, e("span", { class: "tiny mono" }, r.tool_name || "—")),
      e("td", null, e("span", { class: "tiny break" }, shortText(taskLabel(r.task_id ? taskById(r.task_id) : null), 42))),
      e("td", null, e("span", { class: "tiny" }, humanStatus(r.outcome || r.decision || "—"))),
      e("td", null, badge(r.signature_valid ? "已验证" : "未验证", r.signature_valid ? "ok" : "warn")),
      e("td", null, e("span", { class: "tiny mono nowrap" }, fmtWhen(r.finished_at_ms || r.started_at_ms)))
    ));
    const sel = sorted.find((r) => r.receipt_id === state.selectedReceiptId) || null;
    const selSideText = sel ? ((sel.side_effect === true ? "有副作用" : (sel.side_effect === false ? "无副作用" : humanStatus(sel.side_effect))) + (sel.side_effect_desc ? " · " + String(sel.side_effect_desc).replace(/^REVERSIBLE_WRITE:/, "可逆写 · ").replace(/^IRREVERSIBLE_WRITE:/, "不可逆写 · ").replace(/^READ_ONLY:/, "只读 · ") : "")) : "";
    const detail = sel ? e("div", { class: "receipt-detail", id: "receipt-detail" },
      e("div", { class: "card-head" },
        e("div", { class: "card-title" }, "回执详情", e("span", { class: "card-sub" }, taskLabel(sel.task_id ? taskById(sel.task_id) : null))),
        chip("验签 " + (sel.signature_valid ? "有效" : humanStatus(sel.signature_status || "unverified")), sel.signature_valid ? "ok" : "warn", "sm")
      ),
      e("div", { class: "kv-grid" },
        kv("工具 / 类型", (sel.tool_name || "—") + " / " + (sel.kind || "—")),
        kv("决定 / 结果", humanStatus(sel.decision) + " / " + humanStatus(sel.outcome)),
        kv("对账状态", humanStatus(sel.reconcile_status || "—")),
        kv("幂等命中", sel.idempotency_hit ? "是" : "否"),
        kv("副作用", selSideText),
        kv("完成时间", fmtWhen(sel.finished_at_ms || sel.started_at_ms)),
        kv("原因", sel.reason || "—")
      ),
      idBox("技术标识", [
        ["receipt_id", sel.receipt_id], ["command_id", sel.command_id],
        ["task / step", (sel.task_id || "—") + " / " + (sel.step_id || "—")],
        ["touchpoint / policy", (sel.touchpoint_id || "—") + " / " + (sel.policy_version || "—")],
        ["args_digest", sel.args_digest], ["result_digest", sel.result_digest],
        ["idempotent_replay / hit", String(sel.idempotent_replay) + " / " + String(sel.idempotency_hit)],
        ["signature_valid / status", String(sel.signature_valid) + " / " + (sel.signature_status || "—")],
        ["trace_id", sel.trace_id]
      ]),
      sel.result_json ? e("div", { class: "mt8" }, monoList(sel.result_json)) : e("div", { class: "note mt8" }, sel.trimmed ? "结果已裁剪" : "无回执结果")
    ) : emptyBox("暂无回执详情");
    return e("div", { class: "stack" },
      e("div", { class: "facts" }, ...facts),
      e("div", { class: "receipt-split" },
        e("section", { class: "card receipt-list-pane" },
          e("div", { class: "card-head" }, e("div", { class: "card-title" }, "回执列表", e("span", { class: "card-sub" }, String(receipts.length) + " 条"))),
          e("div", { class: "table-wrap scroll-box", id: "receipt-list-scroll" },
            e("table", { class: "table compact", id: "receipt-table" },
              e("thead", null, e("tr", null, ["工具", "任务", "结果", "验签", "完成时间"].map((h) => e("th", null, h)))),
              e("tbody", null, rows.length ? rows : e("tr", null, e("td", { colspan: 5 }, e("div", { class: "empty" }, "暂无回执"))))
            )
          )
        ),
        e("section", { class: "card receipt-detail-pane" }, detail)
      ),
      moduleAudit(["command", "receipt"], 8)
    );
  }

  function renderReconcileModule() {
    const pending = pendingUnknowns();
    const resolved = state.unknown.filter((u) => u.status !== "pending_manual_reconciliation");
    const reconciling = state.tasks.filter((t) => (t.steps || []).some((st) => st.status === "reconciling") || t.status === "reconciling");
    const facts = [
      fact("待人工判定", pending.length, "结果待确认，等待人工判定"),
      fact("已判定", resolved.length, "已执行 / 未执行"),
      fact("对账中", reconciling.length, "等待回执确认"),
      fact("活动接管", state.takeovers.length, "手动接管生效"),
      fact("接管冻结", "启用", "接管后对账不转人工判定"),
      fact("急停", state.estop.length ? "生效 " + state.estop.length : "无", "需显式解除")
    ];
    const takeoverNodes = state.takeovers.length ? e("div", { class: "stack-sm" }, state.takeovers.map((r) => {
      const ho = r.handoff || {};
      return e("div", { class: "tool-item" },
        e("div", { class: "tool-head" },
          e("div", null, e("span", { class: "tool-name" }, takeoverTitle(r)), " ", chip("接管人 " + (r.actor || "—"), "violet", "sm")),
          e("div", { class: "row wrap" },
            readOnly() ? chip("只读", "outline", "sm") : actionButton("交还控制权", "release-takeover", { scope: r.scope, target: r.target }, { sm: true, cls: "primary", disabled: !canTakeover(), title: canTakeover() ? "" : "需要接管角色" })
          )
        ),
        e("div", { class: "tool-desc" }, "原因：" + (r.reason || "—") + " · 接管时间 " + fmtWhen(r.at_ms) + " · 未闭环步骤 " + ((ho.unclosed_steps || []).length) + " · 待审批 " + ((ho.pending_approvals || []).length)),
        e("div", { class: "row wrap mt6" },
          r.scope === "task" ? routeButton("任务时间线 →", "timeline", r.target, { sm: true }) : routeButton("星锚详情 →", "touchpoint", r.target, { sm: true }),
          r.scope === "task" ? renderReadonlyActionInline(r.target) : null
        )
      );
    })) : emptyBox("当前没有活动接管");
    const unknownNodes = state.unknown.length ? e("div", { class: "stack-sm" }, state.unknown.slice().sort((a, b) => (b.created_at_ms || 0) - (a.created_at_ms || 0)).map((u) => {
      const pendingRow = u.status === "pending_manual_reconciliation";
      const task = u.task_id ? taskById(u.task_id) : null;
      const label = task ? taskLabel(task) : (u.tool_name || "结果判定");
      return e("div", { class: "tool-item" },
        e("div", { class: "tool-head" },
          e("div", null, e("span", { class: "tool-name" }, label), " ", statusBadge(u.status), " ", e("span", { class: "tiny muted" }, "工具 " + (u.tool_name || "—") + " · 星锚 " + (u.touchpoint_id || "—"))),
          e("div", { class: "row wrap" },
            u.resolution ? chip("判定：" + humanStatus(u.resolution), "ok", "sm") : null,
            routeButton("任务时间线 →", "timeline", u.task_id, { sm: true })
          )
        ),
        e("div", { class: "meta-line mt6" }, "原因：" + (u.reason || "—") + (u.resolved_at_ms ? " · 判定人 " + (u.resolved_by || "—") + " · " + fmtWhen(u.resolved_at_ms) + "（" + fmtWhen(u.created_at_ms) + " 创建）" : " · 创建于 " + fmtWhen(u.created_at_ms))),
        idBox("技术标识", [["task / run / step", [u.task_id, u.run_id, u.step_id].join(" / ")], ["idempotency_key", u.idempotency_key], ["args_digest", u.args_digest]]),
        pendingRow ? renderUnknownActions(u) : (readOnly() ? e("div", { class: "note mt6" }, "只读视图") : null),
        pendingRow ? null : e("div", { class: "note mt6" }, "已判定")
      );
    })) : emptyBox("结果判定队列为空");
    return e("div", { class: "stack" },
      e("div", { class: "facts" }, ...facts),
      card("活动接管（" + state.takeovers.length + "）", null, takeoverNodes),
      card("结果判定队列（" + state.unknown.length + "）", chip("待人工判定优先", "outline", "sm"),
        e("div", { class: "note mb8" }, WHY_RESULT_CHECK),
        unknownNodes
      ),
      moduleAudit(["reconcile", "takeover", "estop"], 10)
    );
  }

  function renderReadonlyActionInline(taskId) {
    if (readOnly() || !taskId) return null;
    const allowed = canReadonlyCheck();
    return actionButton("只读核对 get_ticket", "readonly-check", { taskId }, { sm: true, disabled: !allowed || Boolean(state.busy["ro:" + taskId]), title: allowed ? "只读工具；不落任务与记忆；写审计" : "需要值班/运维角色" });
  }

  function peerSituationCard() {
    const peers = bridgePeers().filter((p) => p && p.situation_summary);
    if (!peers.length) return null;
    const blocks = peers.map((p) => {
      const sv = peerSituationView(p);
      const core = p.core_id || p.peer_id || "—";
      const head = e("div", { class: "peer-sit-head" },
        e("div", { class: "row wrap" }, e("b", { class: "mono" }, core), chip(bridgePeerStateText(p), bridgeStateTone(p), "sm")),
        e("span", { class: "tiny muted" }, "上限 " + (p.max_sensitivity || "—") + " · 同步 " + (sv.generatedAtMs ? fmtClock(sv.generatedAtMs) : "—"))
      );
      if (sv.trimmed && !sv.counts) {
        return e("div", { class: "peer-sit", dataset: { peerCore: core, trimmed: "true" } }, head,
          e("div", { class: "peer-sit-trim" }, "超过当前身份敏感度上限（" + ((state.identity && state.identity.max_sensitivity) || "S0") + "），已裁剪"));
      }
      const c = sv.counts || {};
      const sysRows = (sv.systems || []).map((x) => [
        e("span", { class: "mono tiny" }, x.system_id || "—"),
        healthBadge(x.health || x.status || "—"),
        e("span", { class: "tiny" }, String(x.anomaly_count !== undefined ? x.anomaly_count : 0)),
        e("span", { class: "tiny mono" }, x.sensitivity || sv.maxSensitivity)
      ]);
      return e("div", { class: "peer-sit", dataset: { peerCore: core, trimmed: sv.trimmed ? "true" : "false" } }, head,
        e("div", { class: "peer-sit-metrics" },
          e("span", null, "系统 ", e("b", null, String(c.systems || 0))),
          e("span", null, "实体 ", e("b", null, String(c.entities || 0))),
          e("span", null, "异常 ", e("b", null, String(c.anomalies || 0))),
          e("span", null, "活跃异常 ", e("b", null, String(c.active_anomalies || 0))),
          e("span", null, "部门 ", e("b", null, (sv.depts || []).join("、") || "—"))
        ),
        sysRows.length ? simpleTable(["系统", "健康", "异常", "敏感度"], sysRows, "无系统", { compact: true }) : null,
        sv.trimmed && sv.hiddenSystems ? e("div", { class: "tiny muted mt6" }, "另有 " + sv.hiddenSystems + " 个系统超过当前身份敏感度上限，已裁剪") : null
      );
    });
    return card("对端星核 · 过桥态势", chip("只读 · 按敏感度裁剪", "outline", "sm"), e("div", { class: "peer-sit-list", id: "peer-situations" }, ...blocks));
  }

  function renderSituationModule() {
    const d = state.situationDetail || {};
    const legacy = state.situation || {};
    const legacyRows = Object.entries(legacy).map(([k, v]) => {
      const rec = v || {};
      return [
        e("span", { class: "tiny" }, rec.source || "—"),
        e("span", { class: "mono tiny" }, rec.entity_id || k),
        rec.trimmed ? chip("已摘要化", "violet", "sm") : chip("完整", "ok", "sm"),
        e("span", { class: "tiny" }, rec.trimmed ? "仅元数据（敏感度 " + (rec.sensitivity || "—") + "）" : shortText(rec.last_event_type ? eventHuman({ event_type: rec.last_event_type }) : (rec.detail || rec), 64)),
        e("span", { class: "tiny mono nowrap" }, fmtWhen(rec.last_seen_ms))
      ];
    });
    const sitRows = (arr, fields) => (arr || []).map((x) => fields.map((f) => e("td", { class: "tiny" + (f.mono ? " mono" : "") }, f.get(x))));
    const renderList = (title, arr, fields, emptyText) => card(title, chip(String((arr || []).length), "outline", "sm"), (arr || []).length ? simpleTable(fields.map((f) => f.label), sitRows(arr, fields), emptyText, { compact: true }) : emptyBox(emptyText));
    const trimmedCount = d.trimmed_count || 0;
    const facts = [
      fact("修订", d.revision !== undefined ? d.revision : "—", "态势快照版本"),
      fact("系统", (d.systems || []).length, "可见系统"),
      fact("实体", (d.entities || []).length, "可见实体"),
      fact("异常", (d.anomalies || []).length, "未闭环异常"),
      fact("依赖边", (d.edges || []).length, "系统依赖"),
      fact("已裁剪", trimmedCount, "超敏感度摘要化")
    ];
    const fieldsSystems = [
      { label: "系统", mono: true, get: (x) => x.system_id || "—" },
      { label: "名称", get: (x) => x.name || "—" },
      { label: "负责部门", get: (x) => (x.owner_dept || x.owner || "—") },
      { label: "健康", get: (x) => healthBadge(x.health || x.status || "—") },
      { label: "数据陈旧", get: (x) => (x.stale ? chip("陈旧", "warn", "sm") : "—") }
    ];
    const fieldsEntities = [
      { label: "实体", mono: true, get: (x) => (x.entity_id || "—") },
      { label: "类型", get: (x) => entityTypeText(x.entity_type || "—") },
      { label: "所属系统", mono: true, get: (x) => x.system_id || "—" },
      { label: "状态", get: (x) => healthBadge(x.health || x.status || "—") },
      { label: "异常数", get: (x) => String(x.anomaly_count !== undefined ? x.anomaly_count : "—") }
    ];
    const fieldsAnomalies = [
      { label: "对象", mono: true, get: (x) => (x.entity_id || x.entity_type || x.anomaly_id || "—") },
      { label: "状态", get: (x) => statusBadge(x.status || "—") },
      { label: "摘要", get: (x) => shortText(x.summary || x.title || "—", 64) }
    ];
    const fieldsEdges = [
      { label: "起点", mono: true, get: (x) => x.from || x.from_ref || "—" },
      { label: "终点", mono: true, get: (x) => x.to || x.to_ref || "—" },
      { label: "类型", get: (x) => x.edge_type || x.type || "—" }
    ];
    const memRows = state.memories.map((mm) => {
      const kind = String(mm.kind || mm.memory_kind || "—");
      const kindLabel = { procedural: "程序", semantic: "语义", episodic: "情景" }[kind] || kind;
      return [
        e("span", { class: "tiny" }, kindLabel + (mm.category ? " · " + mm.category : "")),
        e("span", { class: "tiny break" }, shortText(humanText(mm.summary || mm.text || "—"), 84)),
        e("span", { class: "tiny mono" }, mm.scope || "—"),
        chip(mm.sensitivity || "—", "info", "sm"),
        memoryStatusBadge(mm.status || mm.admission || mm.state || "—"),
        e("span", { class: "tiny break" }, shortText(mm.source_ref || mm.ref || mm.memory_id || "—", 40))
      ];
    });
    return e("div", { class: "stack" },
      e("div", { class: "facts" }, ...facts),
      trimmedCount > 0 ? e("div", { class: "alert warn" }, "敏感度裁剪 · " + trimmedCount + " 条对象超过当前身份上限") : null,
      peerSituationCard(),
      e("div", { class: "grid-2" }, renderList("系统", d.systems, fieldsSystems, "暂无系统"), renderList("实体", d.entities, fieldsEntities, "暂无实体")),
      e("div", { class: "grid-2" }, renderList("异常", d.anomalies, fieldsAnomalies, "暂无异常"), renderList("依赖边", d.edges, fieldsEdges, "暂无依赖边")),
      card("态势对象", chip(String(legacyRows.length) + " 条", "outline", "sm"),
        legacyRows.length ? simpleTable(["来源", "对象", "状态", "详情", "最近更新"], legacyRows, "暂无态势映射", { compact: true }) : emptyBox("暂无态势对象")
      ),
      card("记忆（" + state.memories.length + "）", chip("候选不参与检索 · 不含原始文本", "outline", "sm"),
        memRows.length ? simpleTable(["类型", "摘要", "范围", "敏感度", "状态", "来源引用"], memRows, "暂无记忆", { compact: true }) : emptyBox("当前视图无记忆记录或已裁剪")
      ),
      moduleAudit(["situation", "memory"], 8)
    );
  }

  function filteredAudit() {
    const f = state.auditFilter;
    const kw = (f.keyword || "").trim().toLowerCase();
    return (state.audit.records || []).filter((r) => {
      if (f.event_type && r.event_type !== f.event_type) return false;
      if (f.task_id && !String(r.task_id || "").includes(f.task_id.trim())) return false;
      if (r.event_type === "degradation" && !state.auditFilter.show_degradation && f.event_type !== "degradation") return false;
      if (kw) {
        const hay = [r.audit_id, r.event_type, r.decision, auditPhrase(r), r.task_id, r.touchpoint_id, r.detail, r.principal && r.principal.user_id, r.requester_id].join(" ").toLowerCase();
        if (!hay.includes(kw)) return false;
      }
      return true;
    }).sort((a, b) => (b.seq || 0) - (a.seq || 0));
  }

  function buildAuditExport() {
    const rows = filteredAudit();
    const chain = state.audit.chain || {};
    return {
      schema: "agentos.audit.export.v1",
      exported_at_ms: Date.now(),
      exported_by: (state.identity && state.identity.subject) || "",
      core_id: currentCoreId(),
      filter: {
        event_type: state.auditFilter.event_type || "",
        task_id: state.auditFilter.task_id || "",
        keyword: state.auditFilter.keyword || "",
        show_degradation: Boolean(state.auditFilter.show_degradation)
      },
      chain: {
        valid: chain.valid === true,
        count: chain.count !== undefined ? chain.count : (state.audit.records || []).length,
        broken_seq: chain.broken_seq !== undefined ? chain.broken_seq : null
      },
      record_count: rows.length,
      records: rows
    };
  }

  function exportAuditEvidence() {
    const payload = buildAuditExport();
    const blob = new Blob([JSON.stringify(payload, null, 2)], { type: "application/json" });
    const url = URL.createObjectURL(blob);
    const stamp = new Date(payload.exported_at_ms).toISOString().replace(/[:.]/g, "-");
    const name = "agentos-audit-" + (payload.core_id || "hub") + "-" + stamp + ".json";
    const a = document.createElement("a");
    a.href = url;
    a.download = name;
    a.hidden = true;
    document.body.appendChild(a);
    a.click();
    a.remove();
    window.setTimeout(() => URL.revokeObjectURL(url), 1500);
    showToast("已导出 " + payload.record_count + " 条审计记录", "ok");
  }

  function renderAuditModule() {
    const chain = state.audit.chain || {};
    const all = state.audit.records || [];
    const types = Array.from(new Set(all.map((r) => r.event_type).filter(Boolean))).sort();
    const rows = filteredAudit();
    if (!state.auditFocus && rows.length) state.auditFocus = rows[0].audit_id;
    const selected = all.find((r) => r.audit_id === state.auditFocus) || rows[0] || null;
    const valid = chain.valid === true;
    const chainBar = e("div", { class: "card chain-bar", dataset: { chainValid: valid ? "true" : "false" } },
      e("div", { class: "row wrap" },
        e("span", { class: "chain-valid " + (valid ? "ok" : "danger") }, valid ? "哈希链正常 valid=true" : "哈希链异常 valid=false"),
        e("span", { class: "meta-line" }, "共 " + (chain.count !== undefined ? chain.count : all.length) + " 条" + (chain.broken_seq !== undefined ? " · 断裂序号 " + chain.broken_seq : "")),
        e("span", { class: "spacer" }),
        actionButton("导出证据", "export-audit", null, { sm: true, cls: "primary", id: "audit-export-btn", title: "导出当前筛选结果与哈希链" })
      )
    );
    const filterBar = e("div", { class: "toolbar" },
      e("label", { class: "field-label-sm", for: "audit-filter-type" }, "类型"),
      e("select", {
        id: "audit-filter-type", class: "select sm",
        onChange: (ev) => { state.auditFilter.event_type = ev.target.value; renderApp(); }
      }, [["", "全部类型"]].concat(Array.from(new Set(types)).sort().map((t) => [t, eventLabel(t)])).map(([val, label]) => {
        const o = e("option", { value: val }, label); o.selected = state.auditFilter.event_type === val; return o;
      })),
      e("label", { class: "field-label-sm", for: "audit-filter-task" }, "任务"),
      e("input", {
        id: "audit-filter-task", class: "input sm", type: "text", placeholder: "任务标识片段", value: state.auditFilter.task_id,
        onChange: (ev) => { state.auditFilter.task_id = ev.target.value; renderApp(); }
      }),
      e("label", { class: "field-label-sm", for: "audit-filter-keyword" }, "关键词"),
      e("input", {
        id: "audit-filter-keyword", class: "input sm", type: "text", placeholder: "动作 / 详情 / 操作者", value: state.auditFilter.keyword,
        onChange: (ev) => { state.auditFilter.keyword = ev.target.value; renderApp(); }
      }),
      e("label", { class: "toggle" },
        e("input", {
          id: "audit-filter-degradation", type: "checkbox", checked: Boolean(state.auditFilter.show_degradation),
          onChange: (ev) => { state.auditFilter.show_degradation = ev.target.checked; renderApp(); }
        }),
        e("span", null, "含系统降级")
      ),
      actionButton("重置", "clear-audit-filters", null, { sm: true })
    );
    const tableRows = rows.slice(0, 150).map((r) => {
      const task = r.task_id ? taskById(r.task_id) : null;
      const target = task ? taskLabel(task) : (r.touchpoint_id || (r.task_id ? shortText(r.task_id, 28) : "—"));
      return e("tr", {
        class: "clickable" + (selected && selected.audit_id === r.audit_id ? " selected" : ""),
        dataset: { auditId: r.audit_id },
        onClick: () => {
          const sc = $("audit-list-scroll");
          state.auditScroll = sc ? sc.scrollTop : 0;
          state.auditFocus = r.audit_id;
          renderApp();
        }
      },
        e("td", null, e("span", { class: "tiny mono nowrap" }, fmtWhen(r.timestamp_ms))),
        e("td", null, e("div", { class: "audit-action" }, e("span", { class: "audit-phrase" }, auditPhrase(r)))),
        e("td", null, e("span", { class: "tiny break" }, target)),
        e("td", null, e("span", { class: "tiny" }, (r.principal && r.principal.user_id) || r.requester_id || "—"))
      );
    });
    const side = selected ? {
      target: selected.task_id ? (taskById(selected.task_id) ? taskLabel(taskById(selected.task_id)) : shortText(selected.task_id, 28)) : (selected.touchpoint_id || "—"),
      actor: (selected.principal && selected.principal.user_id) || selected.requester_id || "—",
      tech: [
        ["event_type / decision", (selected.event_type || "—") + " / " + (selected.decision || "—")],
        ["audit_id", selected.audit_id], ["seq", String(selected.seq)],
        ["dept_id / requester_id", (selected.dept_id || "—") + " / " + (selected.requester_id || "—")],
        ["task / run / step", (selected.task_id || "—") + " / " + (selected.run_id || "—") + " / " + (selected.step_id || "—")],
        ["touchpoint_id", selected.touchpoint_id],
        ["principal", selected.principal ? [(selected.principal.user_id || ""), (selected.principal.agent_id || ""), (selected.principal.client_id || "")].filter(Boolean).join(" · ") : ""],
        ["jti / act_chain", (selected.jti || "—") + " / " + ((selected.act_chain || []).join(" → ") || "—")],
        ["args_digest", selected.args_digest], ["result_digest", selected.result_digest],
        ["idempotency_key", selected.idempotency_key], ["receipt_id", selected.receipt_id],
        ["approval_ticket_id", selected.approval_ticket_id], ["policy_version", selected.policy_id_version],
        ["trace_id", selected.trace_id], ["model_profile", selected.model_profile],
        ["token_usage / cost_usd", (selected.token_usage || 0) + " / " + (selected.cost_usd || 0)],
        ["prev_hash", selected.prev_hash], ["record_hash", selected.record_hash],
        ["archived", String(Boolean(selected.archived))]
      ]
    } : null;
    const evidence = selected ? card("证据详情", null,
      e("div", { class: "evidence-head" },
        e("b", null, auditPhrase(selected)),
        e("span", { class: "tiny mono muted" }, selected.audit_id || "")
      ),
      e("div", { class: "kv-grid" },
        kv("时间", fmtWhen(selected.timestamp_ms)),
        kv("对象", side.target),
        kv("操作者", side.actor),
        kv("部门", selected.dept_id || "—")
      ),
      e("div", { class: "section-k mt10" }, "详情"),
      monoList(selected.detail || "—"),
      idBox("技术标识与哈希", side.tech)
    ) : card("证据详情", null, emptyBox("选择一条审计记录查看证据"));
    return e("div", { class: "stack" },
      chainBar,
      filterBar,
      e("div", { class: "audit-split" },
        e("section", { class: "card audit-list-pane" },
          e("div", { class: "card-head" }, e("div", { class: "card-title" }, "审计记录", e("span", { class: "card-sub" }, rows.length + " / " + all.length + " 条"))),
          e("div", { class: "table-wrap scroll-box", id: "audit-list-scroll" },
            e("table", { class: "table compact", id: "audit-table" },
              e("thead", null, e("tr", null, ["时间", "动作", "对象", "操作者"].map((h) => e("th", null, h)))),
              e("tbody", { id: "audit-table-body" }, tableRows.length ? tableRows : e("tr", null, e("td", { colspan: 4 }, e("div", { class: "empty" }, "没有符合条件的审计记录"))))
            )
          )
        ),
        e("section", { class: "audit-evidence-pane" }, evidence)
      ),
      card("回执证据摘要", routeButton("命令与回执模块 →", "module", "command-receipt", { sm: true }),
        simpleTable(["工具", "任务", "决定 / 结果", "验签", "对账", "幂等"], (state.receipts || []).slice(0, 8).map((r) => [
          e("span", { class: "tiny mono" }, r.tool_name || "—"),
          e("span", { class: "tiny break" }, taskLabel(r.task_id ? taskById(r.task_id) : null)),
          e("span", { class: "tiny" }, humanStatus(r.decision) + " / " + humanStatus(r.outcome)),
          badge(humanStatus(r.signature_status || (r.signature_valid ? "verified" : "unverified")), r.signature_valid ? "ok" : "warn"),
          badge(humanStatus(r.reconcile_status || "—"), statusTone(r.reconcile_status)),
          r.idempotency_hit ? chip("幂等命中", "warn", "sm") : "—"
        ]), "暂无回执", { compact: true })
      )
    );
  }

  function renderStorageModule() {
    const p = state.pipeline || {};
    const connections = p.connections || [];
    const consumers = p.consumers || {};
    const acked = p.acked_cursors || {};
    const stats = p.stats || {};
    const latest = p.latest_seq || 0;
    const facts = [
      fact("传输模式", transportText(p.transport_mode), "南向 gRPC 绑定"),
      fact("身份提供方", idpText(p.identity_provider), "星门 IdP / 控制面"),
      fact("冷启动", p.cold_start ? "进行中" : "已结束", "强制 " + (p.cold_start_forced ? "是" : "否")),
      fact("连接", connections.length, "活跃 gRPC 连接"),
      fact("信用 / 积压", (p.credit !== undefined ? p.credit : "—") + " / " + (p.backlog !== undefined ? p.backlog : "—"), humanStatus(p.credit_action || "—")),
      fact("吊销证书", p.revoked_certs !== undefined ? p.revoked_certs : 0, "证书吊销表")
    ];
    const connRows = connections.map((c) => [
      e("span", { class: "mono tiny" }, c.touchpoint_id || "—"),
      statusBadge(c.state || "—"),
      e("span", { class: "mono tiny" }, c.lag_ms !== undefined ? c.lag_ms + "ms" : "—"),
      e("span", { class: "mono tiny" }, (c.queue_depth !== undefined ? c.queue_depth : "—") + " / " + (c.credits_remaining !== undefined ? c.credits_remaining : "—")),
      e("span", { class: "mono tiny" }, fmtClock(c.last_heartbeat_ms))
    ]);
    const consumerRows = Object.entries(consumers).map(([k, v]) => [
      e("span", { class: "tiny" }, CONSUMER_LABELS[k] || k),
      e("span", { class: "mono tiny" }, String(v)),
      e("span", { class: "mono tiny" }, String(acked[k] !== undefined ? acked[k] : "—")),
      e("span", { class: "mono tiny" }, String(Math.max(0, Number(latest) - Number(v))))
    ]);
    const statRows = Object.entries(stats).sort((a, b) => a[0].localeCompare(b[0])).map(([k, v]) => [["统计项", k], String(v)]);
    const connTech = connections.map((c) => ["连接 " + (c.touchpoint_id || "—"), [c.connection_id || "", c.cert_identity || "", c.acked_command_seq !== undefined ? "acked " + c.acked_command_seq : ""].filter(Boolean).join(" · ")]);
    return e("div", { class: "stack" },
      e("div", { class: "facts" }, ...facts),
      card("星锚连接（" + connections.length + "）", routeButton("部署与运维配置 →", "manage", "ops-config", { sm: true }),
        simpleTable(["星锚", "状态", "延迟", "队列 / 信用", "心跳"], connRows, "暂无连接", { compact: true })
      ),
      e("div", { class: "grid-2" },
        card("消费者游标", null, simpleTable(["消费者", "位置", "已确认", "落后"], consumerRows, "暂无消费者", { compact: true })),
        card("运行明细", null,
          e("div", { class: "note" }, "运行时配置：" + [transportText(p.transport_mode), idpText(p.identity_provider), "白名单 " + ((p.expected_touchpoints || []).join(", ") || "—")].join(" · ")),
          idBox("连接标识", connTech),
          idBox("星核接入统计", statRows)
        )
      )
    );
  }

  function renderManage() {
    const id = selectedManageId();
    const m = MANAGE_MAP[id];
    switch (id) {
      case "policy": return renderPolicyPage(m);
      case "model": return renderModelPage(m);
      case "budget": return renderBudgetPage(m);
      case "roles": return renderRolesPage(m);
      case "assets": return renderAssetsPage(m);
      case "ops-config": return renderOpsConfigPage(m);
      case "bridge": return renderBridgePage(m);
      default: return e("div", null, viewHead("管理与配置", "", []));
    }
  }

  function gateSideCard(pageId) {
    const children = [
      e("div", { class: "card-title" }, "eval.Gate"),
      e("div", { class: "card-sub mt6" }, "策略、模型、预算与资产发布须过门禁，仅 platform_ops 可执行。")
    ];
    if (readOnly()) children.push(e("div", { class: "note mt8" }, "只读视图"));
    else if (canOps()) children.push(e("div", { class: "row wrap mt10" }, actionButton("打开 Gate", "open-gate", { gate: pageId }, { cls: "primary", sm: true })));
    else children.push(e("div", { class: "note mt8" }, "仅 ops 可打开"));
    return card("受控入口", null, e("div", { class: "stack-sm" }, ...children));
  }

  function manageLayout(mainNodes, sideNodes) {
    return e("div", { class: "timeline-layout" },
      e("div", { class: "stack" }, ...mainNodes),
      e("div", { class: "timeline-side" }, ...sideNodes)
    );
  }

  function manageHeader(m, extra) {
    return null;
  }

  function derivedTriggers() {
    const map = {};
    for (const t of state.tasks) {
      const key = (t.trigger_id || "—") + "@" + (t.policy_version || "—");
      if (!map[key]) map[key] = { key, trigger_id: t.trigger_id || "—", policy_version: t.policy_version || "—", count: 0, skills: new Set(), depts: new Set(), max_sens: "", last_ms: 0, statuses: {} };
      const g = map[key];
      g.count += 1;
      if (t.skill_ref) g.skills.add(t.skill_ref);
      if (t.dept_id) g.depts.add(t.dept_id);
      if (t.max_sensitivity && (!g.max_sens || t.max_sensitivity > g.max_sens)) g.max_sens = t.max_sensitivity;
      if ((t.updated_at_ms || 0) > g.last_ms) g.last_ms = t.updated_at_ms || 0;
      g.statuses[t.status || "unknown"] = (g.statuses[t.status || "unknown"] || 0) + 1;
    }
    return Object.values(map).sort((a, b) => b.count - a.count);
  }

  function renderPolicyPage(m) {
    const triggers = derivedTriggers();
    const f = (state.pipeline && state.pipeline.funnel) || {};
    const dropped = (f.dropped_no_rule_match || 0) + (f.dropped_threshold_not_met || 0) + (f.dropped_storm_suppression || 0) + (f.trigger_no_match || 0);
    const rows = triggers.map((g) => [
      e("span", { class: "mono tiny" }, g.trigger_id),
      e("span", { class: "mono" }, String(g.count)),
      e("span", { class: "tiny break" }, Array.from(g.skills).map(skillRefText).join(", ") || "—"),
      e("span", { class: "tiny nowrap" }, Array.from(g.depts).join(", ") || "—"),
      chip(g.max_sens || "—", "info", "sm"),
      e("span", { class: "tiny" }, Object.entries(g.statuses).map(([k, v]) => humanStatus(k) + " " + v).join(" · ")),
      e("span", { class: "tiny mono nowrap" }, fmtWhen(g.last_ms))
    ]);
    const main = [
      card("触发策略（由真实任务观测派生）", chip("只读", "outline", "sm"),
        simpleTable(["触发规则", "任务数", "使用 Skill", "部门", "最高敏感度", "状态分布", "最近触发"], rows, "暂无任务触发记录（触发策略由服务端配置）", { compact: true })
      ),
      card("漏斗与触发计数", null, e("div", { class: "facts" },
        fact("L1 入口", f.l1_entered || 0, "进入漏斗"),
        fact("L1 通过", f.l1_passed || 0, "规则通过"),
        fact("触发任务", f.triggered || 0, "达到触发条件"),
        fact("急停阻断", f.estop_blocked || 0, "急停期间拦截"),
        fact("接管阻断", f.takeover_blocked || 0, "接管期间拦截"),
        fact("规则丢弃", dropped, "未命中 / 阈值 / 风暴抑制")
      )),
      moduleAudit(["approval", "admin", "intent"], 8)
    ];
    return e("div", null, manageHeader(m), manageLayout(main, [gateSideCard("policy")]));
  }

  function derivedModels() {
    const map = {};
    for (const t of state.tasks) {
      const key = (t.model_tier || "—") + " → " + (t.model_profile || "—");
      if (!map[key]) map[key] = { key, tier: t.model_tier || "—", profile: t.model_profile || "—", count: 0, tasks: [], skills: new Set() };
      map[key].count += 1;
      map[key].tasks.push(t.task_id);
      if (t.skill_ref) map[key].skills.add(t.skill_ref);
    }
    return Object.values(map).sort((a, b) => b.count - a.count);
  }

  function renderModelPage(m) {
    const models = derivedModels();
    const id = state.identity || {};
    const caps = state.capabilities || {};
    const degr = state.degradations || [];
    const main = [
      card("已观测模型档位", chip("由任务派生", "outline", "sm"),
        simpleTable(["档位 → 模型", "任务数", "使用 Skill"], models.map((g) => [
          e("span", { class: "mono tiny break" }, g.key),
          e("span", { class: "mono" }, String(g.count)),
          e("span", { class: "tiny break" }, Array.from(g.skills).map(skillRefText).join(", ") || "—")
        ]), "暂无任务模型档位记录", { compact: true })
      ),
      card("当前身份与能力", null,
        e("div", { class: "meta-line" }, [id.subject || "—", id.dept_id || "—", (roles().join(" / ") || "无角色"), "敏感度上限 " + (id.max_sensitivity || "S0")].join(" · ")),
        e("div", { class: "note mt6" }, "模型映射、主机白名单与出站拦截由服务端执行。"),
        idBox("会话能力", [
          ["流式返回 / 审批界面 / 服务端推送", (caps.streaming ? "支持" : "不支持") + " / " + (caps.approval_ui ? "支持" : "不支持") + " / " + (caps.push ? "支持" : "不支持")],
          ["最大消息字节", String(caps.max_message_bytes || "—")],
          ["能力降级", degr.length ? degr.map((d) => d.capability + "：" + d.from + "→" + d.to).join("；") : "无"]
        ])
      )
    ];
    return e("div", null, manageHeader(m), manageLayout(main, [gateSideCard("model")]));
  }

  function renderBudgetPage(m) {
    const tasks = state.tasks || [];
    const waiting = tasks.filter((t) => t.status === "waiting_budget");
    const totalTokens = tasks.reduce((s, t) => s + Number(t.token_usage || 0), 0);
    const totalCost = tasks.reduce((s, t) => s + Number(t.cost_usd || 0), 0);
    const rows = tasks.slice().sort((a, b) => (b.updated_at_ms || 0) - (a.updated_at_ms || 0)).map((t) => {
      const b = t.budget || {};
      return [
        e("span", { class: "tiny break" }, taskLabel(t)),
        statusBadge(t.status),
        e("span", { class: "tiny mono nowrap" }, (t.used_tool_calls || 0) + " / " + (b.max_tool_calls !== undefined ? b.max_tool_calls : "—")),
        e("span", { class: "tiny mono nowrap" }, (t.token_usage || 0) + " / " + (b.max_tokens !== undefined ? b.max_tokens : "—")),
        e("span", { class: "tiny mono nowrap" }, (t.cost_usd || 0) + " / " + (b.max_cost_usd !== undefined ? b.max_cost_usd : "—")),
        e("span", { class: "tiny mono nowrap" }, b.max_wall_time_ms !== undefined ? b.max_wall_time_ms + "ms" : "—"),
        e("span", { class: "tiny break" }, t.budget_reason || "—"),
        routeButton("时间线", "timeline", t.task_id, { sm: true })
      ];
    });
    const main = [
      card("预算概览", null,
        e("div", { class: "facts" },
          fact("预算暂停", waiting.length, "等待延期或终止"),
          fact("累计 Token 用量", totalTokens.toLocaleString("en-US"), "可见任务"),
          fact("累计成本 USD", totalCost.toFixed(4), "模型 / 推理计费"),
          fact("超限策略", "暂停", "默认暂停续批（配置可改）")
        ),
        e("div", { class: "note mt8" }, "上限：工具调用、墙钟时间、Token、成本、唤醒配额；超限暂停，等待续批或终止。")
      ),
      waiting.length ? card("预算暂停任务", chip("等待延期 / 终止", "warn", "sm"),
        e("div", { class: "stack-sm" }, waiting.map((t) => e("div", { class: "tool-item" },
          e("div", { class: "tool-head" }, e("span", { class: "tool-name" }, taskLabel(t)), statusBadge(t.status)),
          e("div", { class: "tool-desc" }, (t.budget_reason || "预算超限") + " · 暂停于 " + fmtWhen(t.budget_paused_at_ms) + " · 已延期 " + (t.budget_extension_count || 0) + " 次")
        )))
      ) : card("预算暂停任务", null, emptyBox("当前没有预算暂停任务")),
      card("任务预算与用量", chip("按任务展示", "outline", "sm"),
        simpleTable(["任务", "状态", "工具调用", "Token 用量", "成本 USD", "时限", "暂停原因", "入口"], rows, "暂无任务预算记录", { compact: true })
      )
    ];
    return e("div", null, manageHeader(m), manageLayout(main, [gateSideCard("budget")]));
  }

  function renderRolesPage(m) {
    const me = (state.identity || {}).subject || "—";
    const currentRoles = roles();
    const p = perms();
    const rows = ROLE_MATRIX.map((r) => [
      e("div", null, e("div", { class: "tiny" }, r.label), e("span", { class: "mono tiny muted" }, r.role)),
      e("span", { class: "tiny break" }, r.scope),
      e("span", { class: "tiny break" }, r.actions),
      e("span", { class: "tiny" }, r.estop),
      e("span", { class: "tiny" }, r.gate),
      currentRoles.includes(r.role) ? chip("当前身份", "ok", "sm") : e("span", { class: "muted tiny" }, "—")
    ]);
    const ladder = e("div", { class: "sens-ladder" }, SENS_LEVELS.map((lv) => e("div", { class: "sens-step" + (state.identity && state.identity.max_sensitivity === lv.code ? " current" : "") },
      e("b", null, lv.code), e("span", null, lv.desc)
    )));
    const permCells = [
      ["全局急停", p.estop_global], ["本地急停", p.estop_local], ["接管", p.takeover],
      ["运维", p.ops], ["审批", p.approver], ["审计只读", p.auditor || p.read_only]
    ].map(([k, v]) => e("div", { class: "perm-item" }, e("span", { class: "perm-k" }, k), v ? chip("允许", "ok", "sm") : chip("不允许", "outline", "sm")));
    const main = [
      e("div", { class: "readonly-banner" }, chip("角色只读", "violet"), e("span", null, "角色从 IdP 令牌重建，服务端校验；控制台不提供角色写入口，auditor 无任何写操作与急停权限。")),
      card("角色矩阵（6 角色）", chip("只读", "outline", "sm"),
        e("div", { class: "table-wrap" },
          e("table", { class: "matrix" },
            e("thead", null, e("tr", null, ["角色", "权限范围", "典型动作", "急停", "Gate / L3", "当前身份"].map((h) => e("th", null, h)))),
            e("tbody", null, rows.map((cells) => e("tr", null, cells.map((c) => e("td", null, c)))))
          )
        )
      ),
      e("div", { class: "grid-2" },
        card("敏感度阶梯 S0–S3", null, ladder, e("div", { class: "note mt8" }, "当前身份 " + me + " 上限 " + ((state.identity && state.identity.max_sensitivity) || "S0") + "；超限对象由服务端摘要化。")),
        card("当前身份权限", null,
          e("div", { class: "meta-line" }, [me, (state.identity && state.identity.dept_id) || "—", currentRoles.join(" / ") || "无角色"].join(" · ")),
          e("div", { class: "perm-grid mt8" }, ...permCells),
          e("div", { class: "note mt8" }, "全局急停安全优先：任何已认证的非 auditor 身份均可触发全局急停并写审计；解除仍需急停角色。")
        )
      )
    ];
    return e("div", null, manageHeader(m), manageLayout(main, [gateSideCard("roles")]));
  }

  function renderAssetsPage(m) {
    const tps = state.registry.touchpoints || [];
    const skillRows = [];
    const toolRows = [];
    const techRows = [];
    for (const tp of tps) {
      for (const sk of (tp.skills || [])) {
        skillRows.push([
          e("span", { class: "mono tiny nowrap" }, (sk.skill_id || "skill") + "@" + (sk.version || "—")),
          e("span", { class: "mono tiny nowrap" }, tp.touchpoint_id || "—"),
          e("span", { class: "tiny break" }, shortText(sk.purpose || sk.name || "—", 80)),
          pillList(sk.permissions || []),
          chip(sensText(sk.sensitivity), "info", "sm"),
          e("span", { class: "tiny break mono" }, (sk.bound_tools || []).join(", ") || "—")
        ]);
        const extra = [sk.digest ? shortHash(sk.digest) : "", (sk.history_versions || []).length ? "历史 " + (sk.history_versions || []).join(", ") : ""].filter(Boolean).join(" · ");
        if (extra) techRows.push(["skill " + (sk.skill_id || "—"), extra]);
      }
      for (const tl of (tp.tools || [])) {
        toolRows.push([
          e("span", { class: "mono tiny nowrap" }, tl.name || "—"),
          e("span", { class: "mono tiny nowrap" }, tp.touchpoint_id || "—"),
          sideEffectBadge(tl.side_effect),
          chip(sensText(tl.sensitivity), "info", "sm"),
          pillList(tl.permissions || []),
          tl.idempotent ? chip("幂等", "outline", "sm") : "—",
          e("span", { class: "tiny break" }, shortText(humanText(tl.description || "—"), 70))
        ]);
      }
    }
    const main = [
      card("资产概览", chip("只读", "outline", "sm"), e("div", { class: "facts" },
        fact("星锚", tps.length, "运行时注册表"),
        fact("Skill", skillRows.length, "星锚侧加载"),
        fact("工具", toolRows.length, "工具契约"),
        fact("白名单", ((state.registry.touchpoint_access || {}).expected_touchpoints || []).length, "expected_touchpoints")
      )),
      card("星锚侧 Skill（" + skillRows.length + "）", chip("发布必经 eval.Gate", "outline", "sm"),
        simpleTable(["Skill", "星锚", "用途", "权限", "敏感度", "绑定工具"], skillRows, "注册表暂无 Skill", { compact: true })
      ),
      card("工具契约（" + toolRows.length + "）", null,
        simpleTable(["工具", "星锚", "副作用", "敏感度", "权限", "幂等", "说明"], toolRows, "注册表暂无工具", { compact: true })
      ),
      idBox("摘要与历史版本", techRows)
    ];
    return e("div", null, manageHeader(m), manageLayout(main, [gateSideCard("assets")]));
  }

  function renderOpsConfigPage(m) {
    const p = state.pipeline || {};
    const connections = p.connections || [];
    const access = state.registry.touchpoint_access || {};
    const entries = access.expected_touchpoints || [];
    const rejections = access.last_rejections || [];
    const consumers = p.consumers || {};
    const acked = p.acked_cursors || {};
    const stats = p.stats || {};
    const latest = p.latest_seq || 0;
    const expectedCount = entries.filter((x) => x.whitelisted).length;
    const connectedCount = entries.filter((x) => x.connected).length;
    const facts = [
      fact("接入白名单", expectedCount, "expected_touchpoints"),
      fact("已连接", connectedCount, entries.some((x) => x.status === "active") ? "注册表状态在线" : "等待注册"),
      fact("注册表星锚", (state.registry.touchpoints || []).length, "运行时注册"),
      fact("被拒总数", access.rejected_total !== undefined ? access.rejected_total : 0, "接入握手 / 注册 / mTLS 拒绝"),
      fact("连接数", connections.length, "南向 gRPC 连接"),
      fact("吊销证书", p.revoked_certs !== undefined ? p.revoked_certs : 0, "证书吊销表")
    ];
    const accessRows = entries.map((x) => [
      e("span", { class: "mono tiny" }, x.touchpoint_id || "—"),
      e("span", { class: "tiny" }, x.builtin ? "内置/自锚" : "外部锚"),
      e("span", { class: "tiny" }, x.owner_dept || "—"),
      e("span", { class: "tiny" }, scopeText(x.scope)),
      e("div", { class: "row wrap" },
        x.whitelisted ? chip("白名单", "ok", "sm") : chip("未在白名单", "danger", "sm"),
        x.in_registry ? chip("已注册", "info", "sm") : chip("未注册", "outline", "sm"),
        x.warnings && x.warnings.length ? chip("告警 " + x.warnings.length, "warn", "sm") : null
      ),
      statusBadge(x.status || "—"),
      e("span", { class: "tiny" }, (x.tools_count || 0) + " 工具 / " + (x.skills_count || 0) + " Skill"),
      e("span", { class: "tiny mono" }, String(x.rejected_count || 0)),
      e("span", { class: "tiny break" }, x.last_reject_reason ? shortText(rejectReasonText(x.last_reject_reason) + (x.last_reject_at_ms ? " · " + fmtWhen(x.last_reject_at_ms) : ""), 40) : "—")
    ]);
    const rejGroups = [];
    const rejMap = new Map();
    for (const r of rejections) {
      const reason = rejectReasonText(r.reason || "—");
      const key = (r.touchpoint_id || "—") + "|" + (r.decision || "—") + "|" + reason;
      const cur = rejMap.get(key);
      if (cur) {
        cur.count += 1;
        if ((r.timestamp_ms || 0) > cur.ts) cur.ts = r.timestamp_ms || 0;
      } else {
        const g = { tp: r.touchpoint_id || "（未绑定星锚）", decision: humanStatus(r.decision || "—"), reason, count: 1, ts: r.timestamp_ms || 0 };
        rejMap.set(key, g);
        rejGroups.push(g);
      }
    }
    rejGroups.sort((a, b) => (b.ts || 0) - (a.ts || 0));
    const rejectRows = rejGroups.slice(0, 8).map((g) => [
      e("span", { class: "tiny mono nowrap" }, fmtWhen(g.ts)),
      e("span", { class: "mono tiny" }, g.tp),
      e("span", { class: "tiny" }, g.decision),
      e("span", { class: "tiny break" }, shortText(g.reason, 48)),
      e("span", { class: "mono tiny" }, "×" + g.count)
    ]);
    const connRows = connections.map((c) => [
      e("span", { class: "mono tiny" }, c.touchpoint_id || "—"),
      statusBadge(c.state || "—"),
      e("span", { class: "mono tiny" }, c.lag_ms !== undefined ? c.lag_ms + "ms" : "—"),
      e("span", { class: "mono tiny" }, (c.queue_depth !== undefined ? c.queue_depth : "—") + " / " + (c.credits_remaining !== undefined ? c.credits_remaining : "—")),
      e("span", { class: "mono tiny" }, fmtClock(c.last_heartbeat_ms))
    ]);
    const techRows = [
      ["transport_mode / identity_provider", (p.transport_mode || "—") + " / " + (p.identity_provider || "—")],
      ["cold_start / forced", String(Boolean(p.cold_start)) + " / " + String(Boolean(p.cold_start_forced))],
      ["expected_touchpoints", (p.expected_touchpoints || []).join(", ")],
      ["credit / action / backlog", (p.credit !== undefined ? p.credit : "—") + " / " + (p.credit_action || "—") + " / " + (p.backlog !== undefined ? p.backlog : "—")],
      ["consumer_backlog", String(p.consumer_backlog || 0)],
      ["revoked_certs", String(p.revoked_certs !== undefined ? p.revoked_certs : 0)]
    ];
    for (const [k, v] of Object.entries(consumers)) techRows.push(["消费者 " + (CONSUMER_LABELS[k] || k), "位置 " + v + " · 已确认 " + (acked[k] !== undefined ? acked[k] : "—") + " · 落后 " + Math.max(0, Number(latest) - Number(v))]);
    for (const c of connections) techRows.push(["连接 " + (c.touchpoint_id || "—"), [c.connection_id || "", c.cert_identity || ""].filter(Boolean).join(" · ")]);
    for (const [k, v] of Object.entries(stats).sort((a, b) => a[0].localeCompare(b[0]))) techRows.push(["统计 " + k, String(v)]);
    const bInfo = bridgeInfo();
    const bList = bridgePeers();
    const bridgeRows = bList.map((p) => {
      const sit = p.situation_summary || null;
      const sc = sit ? (sit.counts || {}) : {};
      const sitText = sit ? (((sc.systems || 0) + " 系统 · " + (sc.entities || 0) + " 实体 · 活跃异常 " + (sc.active_anomalies || 0))) : "—";
      return [
        e("span", { class: "mono tiny" }, p.core_id || p.peer_id || "—"),
        e("span", { class: "row wrap" }, chip(bridgePeerStateText(p), bridgeStateTone(p), "sm")),
        e("span", { class: "mono tiny" }, p.last_heartbeat_ms ? fmtClock(p.last_heartbeat_ms) : "—"),
        e("span", { class: "mono tiny" }, String(p.inbox_count || 0) + " 收 / " + String(p.events_acked || 0) + " 送"),
        e("span", { class: "mono tiny" }, String(p.delegations_out || 0) + " / " + String(p.delegations_in || 0)),
        e("span", { class: "mono tiny" }, "敏感度 " + String(p.events_blocked_sensitivity || 0) + " · 部门 " + String(p.events_blocked_dept || 0) + " · 重复 " + String(p.inbox_duplicates || 0)),
        e("span", { class: "tiny" }, sitText)
      ];
    });
    const bridgeCard = card("星桥", routeButton("前往星桥管理 →", "manage", "bridge", { sm: true }),
      e("div", { class: "note" }, bInfo ? ("星桥 " + (bInfo.bridge_id || "—") + " · 已连接 " + (bInfo.connected_peers || 0) + "/" + bList.length + " · 隔离 " + ((bInfo.quarantined_peers || []).length)) : "本核未启用星桥")
    );
    const main = [
      e("div", { class: "facts" }, ...facts),
      card("星锚接入 · expected_touchpoints 白名单", chip("只读", "outline", "sm"),
        e("div", { class: "table-wrap" },
          e("table", { class: "table compact", id: "touchpoint-access-table" },
            e("thead", null, e("tr", null, ["星锚", "类型", "部门", "范围", "准入", "状态", "能力", "被拒", "最近被拒", "最近被拒原因"].map((h) => e("th", null, h)))),
            e("tbody", null, accessRows.length ? accessRows.map((r) => e("tr", null, r.map((c) => e("td", null, c)))) : e("tr", null, e("td", { colspan: 10 }, e("div", { class: "empty" }, "暂无星锚接入配置"))))
          )
        ),
        e("div", { class: "section-k mt12" }, "最近拒绝记录（共 " + rejections.length + " 次，同类合并）"),
        simpleTable(["最近时间", "星锚", "决定", "原因", "次数"], rejectRows, "暂无被拒记录", { compact: true })
      ),
      card("连接与运行时", chip("只读快照", "outline", "sm"),
        simpleTable(["星锚", "状态", "延迟", "队列 / 信用", "心跳"], connRows, "暂无连接", { compact: true }),
        idBox("运行时配置与统计", techRows)
      ),
      bridgeCard
    ];
    return e("div", null, manageHeader(m), manageLayout(main, [gateSideCard("ops-config")]));
  }

  function renderBridgePage(m) {
    const ba = bridgeAdminData();
    const idn = bridgeIdentityView();
    const peers = bridgePeersAdmin();
    const requests = ba.requests || [];
    const pendingReqs = requests.filter((r) => r.status === "pending");
    const invitations = ba.invitations || [];
    const joins = ba.joins || [];
    const connected = Number(ba.connected_peers !== undefined ? ba.connected_peers : peers.filter((p) => p.connected).length);
    const quarantined = (ba.quarantined_peers || []).length;
    const opsOk = canOps();
    const hero = e("div", { class: "bridge-hero" },
      e("div", { class: "bridge-id-block" },
        e("div", { class: "bridge-eyebrow" }, "本端桥身份"),
        e("div", { class: "bridge-id mono", id: "bridge-id" }, idn ? (idn.bridge_id || "—") : "未启用星桥"),
        e("div", { class: "bridge-core" }, idn ? "星核 " + (idn.core_id || "—") : "本核未启用星桥"),
        e("div", { class: "bridge-stats" },
          e("span", null, "对端 ", e("b", null, connected + "/" + peers.length), " 已连接"),
          e("span", null, "待审批 ", e("b", null, String(pendingReqs.length))),
          e("span", null, "隔离 ", e("b", null, String(quarantined)))
        )
      ),
      e("div", { class: "bridge-fp" },
        e("div", { class: "field-label-sm" }, "公钥指纹"),
        e("code", { id: "bridge-own-fp", class: "mono" }, idn ? (idn.fingerprint || "—") : "—"),
        e("div", { class: "row wrap" },
          idn ? actionButton("复制指纹", "bridge-copy-fp", { fp: idn.fingerprint || "" }, { sm: true }) : null,
          idn ? actionButton("复制公钥", "bridge-copy-fp", { fp: idn.public_key || "" }, { sm: true }) : null
        )
      ),
      e("div", { class: "bridge-actions" },
        opsOk ? actionButton("生成邀请码", "bridge-invite-open", null, { cls: "primary", sm: true }) : null,
        opsOk ? actionButton("邀请建桥", "bridge-join-open", null, { cls: "primary", sm: true }) : null,
        opsOk ? actionButton("手动互 pin", "bridge-manual-open", null, { sm: true, title: "高级：手动互 pin" }) : null,
        !opsOk && !readOnly() ? e("span", { class: "tiny muted" }, "仅 ops 角色可生成邀请码、发起建桥或修改配置（服务端 403）") : null,
        readOnly() ? e("span", { class: "tiny muted" }, "只读视图") : null
      )
    );
    const peerRows = peers.map((p) => {
      const pid = p.peer_id || "";
      const statsText = "收 " + String(p.inbox_count || 0) + " / 送 " + String(p.events_acked || 0);
      const delegText = "出 " + String(p.delegations_out || 0) + " / 入 " + String(p.delegations_in || 0);
      const blockText = "敏感度 " + String(p.events_blocked_sensitivity || 0) + " · 部门 " + String(p.events_blocked_dept || 0) + " · 重复 " + String(p.inbox_duplicates || 0);
      const ops = [];
      if (opsOk) {
        ops.push(actionButton("编辑", "bridge-edit-open", { peerId: pid }, { sm: true }));
        if (p.quarantined) ops.push(actionButton("解除隔离", "bridge-quarantine-open", { peerId: pid, mode: "unquarantine" }, { sm: true }));
        else ops.push(actionButton("隔离", "bridge-quarantine-open", { peerId: pid, mode: "quarantine" }, { cls: "danger", sm: true }));
        if (p.enabled === false) ops.push(actionButton("启用", "bridge-toggle-open", { peerId: pid, enable: "1" }, { sm: true }));
        else ops.push(actionButton("停用", "bridge-toggle-open", { peerId: pid, enable: "0" }, { sm: true }));
        ops.push(actionButton("删除", "bridge-delete-open", { peerId: pid }, { cls: "danger", sm: true }));
      }
      return [
        e("div", null, e("div", { class: "mono tiny" }, pid), e("div", { class: "tiny muted" }, "核心 " + (p.core_id || "—") + " · " + bridgeOriginText(p.origin))),
        e("div", { class: "row wrap" }, chip(bridgePeerStateText(p), bridgeStateTone(p), "sm"), p.last_error ? e("span", { class: "tiny muted" }, shortText(p.last_error, 24)) : null),
        e("div", null, e("div", { class: "tiny break" }, p.endpoint || "—"), e("div", { class: "tiny muted" }, "指纹 " + shortHash(p.public_key_fingerprint || "—"))),
        e("div", null, e("div", { class: "tiny" }, "部门 " + ((p.allowed_depts || []).join("、") || "—") + " · " + (p.max_sensitivity || "—")), e("div", { class: "tiny muted" }, p.note ? "备注 " + shortText(p.note, 24) : "—")),
        e("div", null, e("div", { class: "tiny break" }, bridgeCatalogText(p)), e("div", { class: "tiny muted" }, "最近心跳 " + (p.last_heartbeat_ms ? fmtClock(p.last_heartbeat_ms) : "—"))),
        e("div", null, e("div", { class: "tiny" }, "事件 " + statsText), e("div", { class: "tiny muted" }, "委托 " + delegText + " · " + blockText)),
        e("div", { class: "row wrap" }, ...ops)
      ];
    });
    const peersCard = card("星桥对端", chip("已连接 " + connected + "/" + peers.length, "outline", "sm"),
      simpleTable(["对端桥 ID", "状态", "对端星门 / 指纹", "范围 / 备注", "目录 / 心跳", "过桥", "操作"], peerRows, ba.enabled ? "暂无对端 · 通过「生成邀请码 + 邀请建桥」添加" : "本核未启用星桥", { compact: true })
    );
    const reqRows = pendingReqs.map((r) => [
      e("div", null, e("div", { class: "mono tiny" }, r.origin_core_id || "—"), e("div", { class: "tiny muted" }, "桥 ID " + (r.origin_bridge_id || "—"))),
      e("span", { class: "tiny break" }, r.origin_endpoint || "—"),
      e("span", { class: "mono tiny" }, shortHash(r.origin_fingerprint || "—")),
      e("span", { class: "tiny" }, ((r.allowed_depts || []).join("、") || "—") + " · " + (r.max_sensitivity || "—")),
      e("span", { class: "tiny" }, r.note || "—"),
      e("span", { class: "tiny mono nowrap" }, fmtWhen(r.created_at_ms)),
      e("div", { class: "row wrap" }, routeButton("去决策简报", "todo", "bridgejoin:" + r.request_id, { sm: true }))
    ]);
    const reqCard = pendingReqs.length ? card("待审批建桥申请", chip(String(pendingReqs.length), "warn", "sm"),
      simpleTable(["发起核", "对端星门 URL", "公钥指纹", "请求范围", "备注", "时间", "处理"], reqRows, "暂无待审批建桥申请", { compact: true })
    ) : null;
    const joinRows = joins.map((j) => [
      e("div", null, e("div", { class: "tiny break" }, j.endpoint || "—"), e("div", { class: "mono tiny muted" }, shortHash(j.request_id || "—"))),
      e("div", { class: "row wrap" }, chip(bridgeJoinStatusText(j.status), bridgeJoinStatusTone(j.status), "sm"), j.peer_id ? e("span", { class: "mono tiny" }, j.peer_id + " → " + (j.core_id || "")) : null),
      e("span", { class: "tiny break" }, j.reason || j.last_error || "—"),
      e("span", { class: "tiny mono nowrap" }, fmtWhen(j.created_at_ms))
    ]);
    const joinCard = joins.length ? card("邀请建桥进度", chip(String(joins.length), "outline", "sm"),
      simpleTable(["对端星门 URL / 请求", "状态", "原因 / 最近错误", "发起时间"], joinRows, "暂无建桥请求", { compact: true })
    ) : null;
    const inviteRows = invitations.map((i) => [
      e("span", { class: "mono tiny" }, (i.invite_id || "—").slice(0, 16) + "…"),
      e("span", null, chip(bridgeInviteStatusText(i.status), i.status === "used" ? "ok" : (i.status === "rejected" || i.status === "expired" ? "danger" : "outline"), "sm")),
      e("span", { class: "tiny mono nowrap" }, i.expires_at_ms ? countdown(i.expires_at_ms) : "—"),
      e("span", { class: "tiny" }, i.created_by || "—"),
      e("span", { class: "tiny mono" }, i.peer_id || "—")
    ]);
    const inviteCard = invitations.length ? card("邀请码", chip("一次性", "outline", "sm"),
      simpleTable(["邀请码 ID", "状态", "剩余有效期", "生成人", "对应对端"], inviteRows, "暂无邀请码", { compact: true })
    ) : null;
    const main = [hero, peersCard, reqCard, joinCard, inviteCard].filter(Boolean);
    return e("div", { class: "stack" }, ...main);
  }

  function renderBridgeModal() {
    const m = state.modal || {};
    const closeBtn = actionButton("×", "close-modal", null, { cls: "modal-close plain", title: "关闭" });
    if (m.type === "bridge-invite") {
      const u = state.bridgeUi;
      const res = u.inviteResult;
      const body = res ? e("div", { class: "stack" },
        e("div", { class: "alert info" }, "仅显示一次 · 交予发起核管理员"),
        e("div", { class: "field" },
          e("label", { class: "field-label-sm", for: "bridge-invite-code" }, "一次性邀请码"),
          e("textarea", { id: "bridge-invite-code", class: "input wide mono", rows: 4, readonly: "readonly", value: res.code || "" })
        ),
        e("div", { class: "row wrap" },
          actionButton("复制邀请码", "bridge-copy-fp", { fp: res.code || "", target: "bridge-invite-code" }, { cls: "primary", sm: true }),
          e("span", { class: "tiny muted" }, "有效期至 " + fmtWhen(res.expires_at_ms) + "（", countdown(res.expires_at_ms), "）")
        )
      ) : e("div", { class: "stack" },
        e("div", { class: "note" }, "一次性 · 24 小时有效 · 写审计"),
        e("label", { class: "ack-line" },
          e("input", { id: "bridge-invite-ack", type: "checkbox", checked: u.inviteAck, onChange: (ev) => { u.inviteAck = ev.target.checked; renderModal(); } }),
          e("span", null, "确认生成")
        ),
        u.error ? e("div", { class: "alert error" }, u.error) : null
      );
      return e("div", { class: "modal-backdrop", dataset: { action: "backdrop" } },
        e("div", { class: "modal card-modal", role: "dialog", "aria-modal": "true", "aria-label": "生成邀请码" },
          e("div", { class: "modal-head" },
            e("div", { class: "modal-head-left" },
              e("div", { class: "estop-emblem plain" }, "码"),
              e("div", null, e("h2", { class: "modal-title plain" }, "生成邀请码"), e("div", { class: "modal-sub plain" }, "一次性 · 24 小时有效"))
            ),
            closeBtn
          ),
          e("div", { class: "modal-body" }, body),
          e("div", { class: "modal-foot" },
            actionButton("关闭", "close-modal", null, { sm: true }),
            res ? null : actionButton("生成邀请码", "bridge-invite-create", null, { id: "bridge-invite-create-btn", cls: "primary", sm: true, disabled: !u.inviteAck || Boolean(u.busy) })
          )
        )
      );
    }
    if (m.type === "bridge-join") {
      const u = state.bridgeUi;
      const f = u.join;
      const idn = bridgeIdentityView();
      const sensSel = e("select", { id: "bridge-join-sens", class: "select", onChange: (ev) => { f.sens = ev.target.value; } },
        ["S0", "S1", "S2", "S3"].map((v) => { const o = e("option", { value: v }, v); if (f.sens === v) o.selected = true; return o; }));
      return e("div", { class: "modal-backdrop", dataset: { action: "backdrop" } },
        e("div", { class: "modal card-modal", role: "dialog", "aria-modal": "true", "aria-label": "邀请建桥" },
          e("div", { class: "modal-head" },
            e("div", { class: "modal-head-left" },
              e("div", { class: "estop-emblem plain" }, "桥"),
              e("div", null, e("h2", { class: "modal-title plain" }, "邀请建桥"), e("div", { class: "modal-sub plain" }, "对端审批通过后自动建桥"))
            ),
            closeBtn
          ),
          e("div", { class: "modal-body" },
            e("div", { class: "form-note-line" },
              e("span", { class: "field-label-sm" }, "本端桥身份"),
              e("b", { class: "mono" }, idn ? (idn.bridge_id || "—") : "未启用星桥"),
              e("span", { class: "mono tiny muted" }, idn ? (idn.fingerprint || "—") : "—")
            ),
            e("div", { class: "field" },
              e("label", { class: "field-label-sm", for: "bridge-join-endpoint" }, "对端星门 URL"),
              e("input", { id: "bridge-join-endpoint", class: "input wide", type: "text", placeholder: "https://host:port", value: f.endpoint, onInput: (ev) => { f.endpoint = ev.target.value; } })
            ),
            e("div", { class: "field" },
              e("label", { class: "field-label-sm", for: "bridge-join-code" }, "一次性邀请码"),
              e("textarea", { id: "bridge-join-code", class: "input wide mono", rows: 3, placeholder: "sbinv1.…", value: f.code, onInput: (ev) => { f.code = ev.target.value; } })
            ),
            e("div", { class: "form-row" },
              e("div", { class: "field" }, e("label", { class: "field-label-sm", for: "bridge-join-depts" }, "允许部门"), e("input", { id: "bridge-join-depts", class: "input", type: "text", value: f.depts, onInput: (ev) => { f.depts = ev.target.value; } })),
              e("div", { class: "field" }, e("label", { class: "field-label-sm", for: "bridge-join-sens" }, "敏感度上限"), sensSel),
              e("div", { class: "field" }, e("label", { class: "field-label-sm", for: "bridge-join-note" }, "备注"), e("input", { id: "bridge-join-note", class: "input", type: "text", value: f.note, onInput: (ev) => { f.note = ev.target.value; } }))
            ),
            e("label", { class: "ack-line" },
              e("input", { id: "bridge-join-confirm", type: "checkbox", checked: f.confirm, onChange: (ev) => { f.confirm = ev.target.checked; } }),
              e("span", null, "强确认：已核对对端 URL 与邀请码（写审计）")
            ),
            u.error ? e("div", { class: "alert error" }, u.error) : null
          ),
          e("div", { class: "modal-foot" },
            actionButton("取消", "close-modal", null, { sm: true }),
            actionButton("提交建桥申请", "bridge-join-submit", null, { id: "bridge-join-submit-btn", cls: "primary", sm: true, disabled: Boolean(u.busy) })
          )
        )
      );
    }
    if (m.type === "bridge-manual") {
      const u = state.bridgeUi;
      const f = u.manual;
      const sensSel = e("select", { id: "bridge-manual-sens", class: "select", onChange: (ev) => { f.sens = ev.target.value; } },
        ["S0", "S1", "S2", "S3"].map((v) => { const o = e("option", { value: v }, v); if (f.sens === v) o.selected = true; return o; }));
      return e("div", { class: "modal-backdrop", dataset: { action: "backdrop" } },
        e("div", { class: "modal card-modal", role: "dialog", "aria-modal": "true", "aria-label": "手动互 pin 添加星桥" },
          e("div", { class: "modal-head" },
            e("div", { class: "modal-head-left" },
              e("div", { class: "estop-emblem plain" }, "Pin"),
              e("div", null, e("h2", { class: "modal-title plain" }, "手动互 pin（高级）"), e("div", { class: "modal-sub plain" }, "两边各自添加并核对指纹"))
            ),
            closeBtn
          ),
          e("div", { class: "modal-body" },
            e("div", { class: "form-row" },
              e("div", { class: "field" }, e("label", { class: "field-label-sm", for: "bridge-manual-peer" }, "对端桥 ID"), e("input", { id: "bridge-manual-peer", class: "input", type: "text", value: f.peerId, onInput: (ev) => { f.peerId = ev.target.value; } })),
              e("div", { class: "field" }, e("label", { class: "field-label-sm", for: "bridge-manual-core" }, "对端核心 ID"), e("input", { id: "bridge-manual-core", class: "input", type: "text", value: f.coreId, onInput: (ev) => { f.coreId = ev.target.value; } }))
            ),
            e("div", { class: "field" }, e("label", { class: "field-label-sm", for: "bridge-manual-endpoint" }, "对端星门 URL"), e("input", { id: "bridge-manual-endpoint", class: "input wide", type: "text", placeholder: "https://…", value: f.endpoint, onInput: (ev) => { f.endpoint = ev.target.value; } })),
            e("div", { class: "field" },
              e("label", { class: "field-label-sm", for: "bridge-manual-pubkey" }, "对端桥公钥（base64）"),
              e("input", { id: "bridge-manual-pubkey", class: "input wide mono", type: "text", value: f.pubkey, onInput: (ev) => { f.pubkey = ev.target.value; updateManualFingerprint(ev.target.value); } }),
              e("div", { class: "tiny muted mt6" }, "指纹 ", e("code", { id: "bridge-manual-fp", class: "mono" }, f.fp || "粘贴公钥后计算"))
            ),
            e("div", { class: "form-row" },
              e("div", { class: "field" }, e("label", { class: "field-label-sm", for: "bridge-manual-depts" }, "允许部门（逗号分隔）"), e("input", { id: "bridge-manual-depts", class: "input", type: "text", value: f.depts, onInput: (ev) => { f.depts = ev.target.value; } })),
              e("div", { class: "field" }, e("label", { class: "field-label-sm", for: "bridge-manual-sens" }, "过桥敏感度上限"), sensSel),
              e("div", { class: "field" }, e("label", { class: "field-label-sm", for: "bridge-manual-note" }, "备注（可选）"), e("input", { id: "bridge-manual-note", class: "input", type: "text", value: f.note, onInput: (ev) => { f.note = ev.target.value; } }))
            ),
            e("label", { class: "ack-line" },
              e("input", { id: "bridge-manual-enabled", type: "checkbox", checked: f.enabled, onChange: (ev) => { f.enabled = ev.target.checked; } }),
              e("span", null, "添加后立即启用连接")
            ),
            e("label", { class: "ack-line" },
              e("input", { id: "bridge-manual-confirm", type: "checkbox", checked: f.confirm, onChange: (ev) => { f.confirm = ev.target.checked; } }),
              e("span", null, "已核对公钥指纹 · 确认添加（写审计）")
            ),
            u.error ? e("div", { class: "alert error" }, u.error) : null
          ),
          e("div", { class: "modal-foot" },
            actionButton("取消", "close-modal", null, { sm: true }),
            actionButton("添加", "bridge-manual-submit", null, { id: "bridge-manual-submit-btn", cls: "primary", sm: true, disabled: Boolean(u.busy) })
          )
        )
      );
    }
    if (m.type === "bridge-edit") {
      const u = state.bridgeUi;
      const f = u.edit;
      const sensSel = e("select", { id: "bridge-edit-sens", class: "select", onChange: (ev) => { f.sens = ev.target.value; } },
        ["S0", "S1", "S2", "S3"].map((v) => { const o = e("option", { value: v }, v); if (f.sens === v) o.selected = true; return o; }));
      return e("div", { class: "modal-backdrop", dataset: { action: "backdrop" } },
        e("div", { class: "modal card-modal", role: "dialog", "aria-modal": "true", "aria-label": "编辑星桥对端" },
          e("div", { class: "modal-head" },
            e("div", { class: "modal-head-left" },
              e("div", { class: "estop-emblem plain" }, "编"),
              e("div", null, e("h2", { class: "modal-title plain" }, "编辑对端 · " + (f.peerId || "")), e("div", { class: "modal-sub plain" }, "热加载生效 · 写审计"))
            ),
            closeBtn
          ),
          e("div", { class: "modal-body" },
            e("div", { class: "form-row" },
              e("div", { class: "field" }, e("label", { class: "field-label-sm", for: "bridge-edit-depts" }, "允许部门（逗号分隔）"), e("input", { id: "bridge-edit-depts", class: "input wide", type: "text", value: f.depts, onInput: (ev) => { f.depts = ev.target.value; } })),
              e("div", { class: "field" }, e("label", { class: "field-label-sm", for: "bridge-edit-sens" }, "过桥敏感度上限"), sensSel)
            ),
            e("div", { class: "field" }, e("label", { class: "field-label-sm", for: "bridge-edit-note" }, "备注"), e("input", { id: "bridge-edit-note", class: "input wide", type: "text", value: f.note, onInput: (ev) => { f.note = ev.target.value; } })),
            e("label", { class: "ack-line" },
              e("input", { id: "bridge-edit-enabled", type: "checkbox", checked: f.enabled, onChange: (ev) => { f.enabled = ev.target.checked; } }),
              e("span", null, "启用该对端连接")
            ),
            e("label", { class: "ack-line" },
              e("input", { id: "bridge-edit-confirm", type: "checkbox", checked: f.confirm, onChange: (ev) => { f.confirm = ev.target.checked; } }),
              e("span", null, "确认修改（写审计）")
            ),
            u.error ? e("div", { class: "alert error" }, u.error) : null
          ),
          e("div", { class: "modal-foot" },
            actionButton("取消", "close-modal", null, { sm: true }),
            actionButton("保存", "bridge-edit-submit", null, { id: "bridge-edit-submit-btn", cls: "primary", sm: true, disabled: Boolean(u.busy) })
          )
        )
      );
    }
    if (m.type === "bridge-toggle") {
      const u = state.bridgeUi;
      const f = u.toggle;
      return e("div", { class: "modal-backdrop", dataset: { action: "backdrop" } },
        e("div", { class: "modal card-modal", role: "dialog", "aria-modal": "true", "aria-label": "启停星桥对端" },
          e("div", { class: "modal-head" },
            e("div", { class: "modal-head-left" },
              e("div", { class: "estop-emblem plain" }, "启"),
              e("div", null, e("h2", { class: "modal-title plain" }, (f.enabled ? "启用" : "停用") + "对端 · " + (f.peerId || "")), e("div", { class: "modal-sub plain" }, f.enabled ? "立即握手" : "停止该对端心跳、过桥与委托"))
            ),
            closeBtn
          ),
          e("div", { class: "modal-body" },
            e("label", { class: "ack-line" },
              e("input", { id: "bridge-toggle-confirm", type: "checkbox", checked: f.confirm, onChange: (ev) => { f.confirm = ev.target.checked; renderModal(); } }),
              e("span", null, "确认" + (f.enabled ? "启用" : "停用") + "（写审计）")
            ),
            u.error ? e("div", { class: "alert error" }, u.error) : null
          ),
          e("div", { class: "modal-foot" },
            actionButton("取消", "close-modal", null, { sm: true }),
            actionButton(f.enabled ? "启用" : "停用", "bridge-toggle-submit", null, { id: "bridge-toggle-submit-btn", cls: f.enabled ? "primary" : "danger-solid", sm: true, disabled: !f.confirm || Boolean(u.busy) })
          )
        )
      );
    }
    if (m.type === "bridge-quarantine") {
      const u = state.bridgeUi;
      const f = u.quarantine;
      const q = f.mode === "quarantine";
      return e("div", { class: "modal-backdrop", dataset: { action: "backdrop" } },
        e("div", { class: "modal card-modal", role: "dialog", "aria-modal": "true", "aria-label": "隔离星桥对端" },
          e("div", { class: "modal-head" },
            e("div", { class: "modal-head-left" },
              e("div", { class: "estop-emblem plain" }, "隔"),
              e("div", null, e("h2", { class: "modal-title plain" }, (q ? "隔离" : "解除隔离") + "对端 · " + (f.peerId || "")), e("div", { class: "modal-sub plain" }, q ? "拒绝入站请求，收敛在途任务与审批 · 写审计" : "清除隔离标记并重新握手"))
            ),
            closeBtn
          ),
          e("div", { class: "modal-body" },
            e("div", { class: "field" },
              e("label", { class: "field-label-sm", for: "bridge-quarantine-reason" }, q ? "隔离原因（必填）" : "解除原因（可选）"),
              e("input", { id: "bridge-quarantine-reason", class: "input wide", type: "text", value: f.reason, onInput: (ev) => { f.reason = ev.target.value; } })
            ),
            e("label", { class: "ack-line" },
              e("input", { id: "bridge-quarantine-confirm", type: "checkbox", checked: f.confirm, onChange: (ev) => { f.confirm = ev.target.checked; } }),
              e("span", null, q ? "确认隔离（不撤回对端已执行的远端副作用）" : "确认解除隔离")
            ),
            u.error ? e("div", { class: "alert error" }, u.error) : null
          ),
          e("div", { class: "modal-foot" },
            actionButton("取消", "close-modal", null, { sm: true }),
            actionButton(q ? "隔离" : "解除隔离", "bridge-quarantine-submit", null, { id: "bridge-quarantine-submit-btn", cls: q ? "danger-solid" : "primary", sm: true, disabled: Boolean(u.busy) })
          )
        )
      );
    }
    if (m.type === "bridge-delete") {
      const u = state.bridgeUi;
      const f = u.del;
      const ok = (f.typed || "").trim() === f.peerId && f.peerId !== "";
      return e("div", { class: "modal-backdrop", dataset: { action: "backdrop" } },
        e("div", { class: "modal card-modal", role: "dialog", "aria-modal": "true", "aria-label": "删除星桥对端" },
          e("div", { class: "modal-head" },
            e("div", { class: "modal-head-left" },
              e("div", { class: "estop-emblem plain" }, "删"),
              e("div", null, e("h2", { class: "modal-title plain" }, "删除对端 · " + (f.peerId || "")), e("div", { class: "modal-sub plain" }, "立即断开并移除配置 · 不撤回对端已执行动作"))
            ),
            closeBtn
          ),
          e("div", { class: "modal-body" },
            e("div", { class: "alert warn" }, "不可撤销 · 输入对端桥 ID 确认："),
            e("div", { class: "field" },
              e("label", { class: "field-label-sm", for: "bridge-delete-confirm" }, "输入 " + f.peerId),
              e("input", {
                id: "bridge-delete-confirm", class: "input wide mono", type: "text", value: f.typed, placeholder: f.peerId,
                onInput: (ev) => {
                  f.typed = ev.target.value;
                  const b = $("bridge-delete-submit-btn");
                  if (b) b.disabled = !((f.typed || "").trim() === f.peerId && f.peerId !== "") || Boolean(state.bridgeUi.busy);
                }
              })
            ),
            u.error ? e("div", { class: "alert error" }, u.error) : null
          ),
          e("div", { class: "modal-foot" },
            actionButton("取消", "close-modal", null, { sm: true }),
            actionButton("删除", "bridge-delete-submit", null, { id: "bridge-delete-submit-btn", cls: "danger-solid", sm: true, disabled: !ok || Boolean(u.busy) })
          )
        )
      );
    }
    return null;
  }

  function renderCurrentView() {
    switch (state.route.view) {
      case "map": return renderMap();
      case "todo": return renderTodo();
      case "timeline": return renderTimeline();
      case "touchpoint": return renderTouchpoint();
      case "module": return renderModule();
      case "manage": return renderManage();
      default: return renderMap();
    }
  }

  function renderModal() {
    const root = $("modal-root");
    if (!root) return;
    if (!state.modal) {
      clearNode(root);
      return;
    }
    if (state.modal.type === "estop") {
      appendChildren(root, renderEstopModal());
      updateEstopConfirmState();
      return;
    }
    if (state.modal.type === "gate") {
      appendChildren(root, renderGateModal());
      return;
    }
    if (String(state.modal.type || "").startsWith("bridge-")) {
      appendChildren(root, renderBridgeModal());
      return;
    }
    clearNode(root);
  }

  function scopeAllowed(scope) {
    if (readOnly()) return false;
    return scope === "global" ? Boolean(perms().estop_global) : Boolean(perms().estop_local);
  }

  function estopTargetFor(scope, target) {
    if (scope === "global") return "";
    const t = String(target || "");
    if (scope === "touchpoint") {
      const list = touchpointViews();
      if (t && list.some((x) => x.id === t)) return t;
      return list.length ? list[0].id : "";
    }
    if (scope === "task") {
      if (t && taskById(t)) return t;
      const nonTerminal = state.tasks.find((x) => !["succeeded", "failed", "canceled", "rejected"].includes(x.status));
      if (nonTerminal) return nonTerminal.task_id;
      return state.tasks.length ? state.tasks[0].task_id : "";
    }
    if (scope === "dept") {
      if (t) return t;
      if (state.identity && state.identity.dept_id) return state.identity.dept_id;
      const withDept = state.tasks.find((x) => x.dept_id);
      return withDept ? withDept.dept_id : "";
    }
    return "";
  }

  function openEstopModal(scope, target) {
    if (readOnly()) {
      showToast("auditor 只读视图不含急停入口", "error");
      return;
    }
    const sc = ["global", "dept", "touchpoint", "task"].includes(scope) ? scope : "global";
    state.estopForm = { scope: sc, target: estopTargetFor(sc, target || ""), reason: "", ack: false, phrase: "", error: "" };
    state.modal = { type: "estop" };
    renderModal();
  }

  function affectedTasksForEstop(scope, target) {
    const active = state.tasks.filter((t) => !["succeeded", "failed", "canceled", "rejected"].includes(t.status));
    if (scope === "global") return active;
    if (scope === "dept") return active.filter((t) => t.dept_id === target);
    if (scope === "touchpoint") return active.filter((t) => t.source_touchpoint === target || (t.steps || []).some((st) => st.touchpoint_id === target));
    if (scope === "task") return active.filter((t) => t.task_id === target);
    return [];
  }

  function estopAffectedAnchors(scope, target) {
    const ids = [];
    const views = touchpointViews();
    const known = new Set(views.map((v) => v.id));
    const push = (id) => { if (id && known.has(id) && !ids.includes(id)) ids.push(id); };
    if (scope === "global") {
      for (const v of views) push(v.id);
    } else if (scope === "dept") {
      for (const v of views) {
        const d = (v.reg && v.reg.owner_dept) || (v.access && v.access.owner_dept) || "";
        if (d === target) push(v.id);
      }
      for (const t of state.tasks) {
        if (t.dept_id === target) {
          push(t.source_touchpoint);
          (t.steps || []).forEach((st) => push(st.touchpoint_id));
        }
      }
    } else if (scope === "touchpoint") {
      push(target);
    } else if (scope === "task") {
      const t = taskById(target);
      if (t) {
        push(t.source_touchpoint);
        (t.steps || []).forEach((st) => push(st.touchpoint_id));
      }
    }
    return ids;
  }

  function estopBlockRows(scope, target, affected, pendingApprovals) {
    let triggerText = "新事件不再触发任务";
    if (scope === "dept") triggerText = "部门 " + target + " 的新事件不再触发任务";
    else if (scope === "touchpoint") triggerText = "星锚 " + target + " 的新事件不再触发任务";
    else if (scope === "task") triggerText = "其他任务不受影响";
    let execText = "受影响任务停止自动执行与命令下发";
    if (scope === "touchpoint") execText = "该星锚事件与命令执行双向阻断";
    else if (scope === "task") execText = "仅该任务停止自动执行与命令下发";
    return [
      ["在途任务", affected.length ? affected.length + " 个取消并停止执行" : "无"],
      ["未决审批", pendingApprovals.length ? pendingApprovals.length + " 个取消" : "无"],
      ["新任务触发", triggerText],
      ["执行 / 命令", execText]
    ];
  }

  function estopReleaseRoleText(scope) {
    return scope === "global" ? "全局急停角色" : "本地急停角色";
  }

  function updateEstopConfirmState() {
    if (!state.modal || state.modal.type !== "estop") return;
    const f = state.estopForm;
    const btn = $("estop-engage-btn");
    const hint = $("estop-confirm-hint");
    if (!btn || !hint) return;
    const allowed = scopeAllowed(f.scope);
    const targetOk = f.scope === "global" || Boolean((f.target || "").trim());
    const already = findEstop(f.scope, f.scope === "global" ? "" : f.target);
    const reasonOk = Boolean((f.reason || "").trim());
    const phraseOk = f.scope !== "global" || (f.phrase || "").trim() === ESTOP_PHRASE;
    btn.disabled = !(allowed && targetOk && reasonOk && f.ack && phraseOk && !already && !state.busy.estop);
    let text = "可触发";
    if (!allowed) text = "当前身份无此范围急停权限（服务端将 403）";
    else if (!targetOk) text = "请选择或填写目标";
    else if (already) text = "该范围已处于急停生效中";
    else if (!reasonOk) text = "请填写急停原因";
    else if (!f.ack) text = "请勾选范围与影响确认";
    else if (!phraseOk) text = "全局急停需输入确认语：“" + ESTOP_PHRASE + "”";
    hint.textContent = text;
  }

  function renderEstopModal() {
    const f = state.estopForm;
    const sc = f.scope;
    const allowed = scopeAllowed(sc);
    const scopeTarget = sc === "global" ? "" : (f.target || "");
    const affected = affectedTasksForEstop(sc, scopeTarget);
    const pendingApprovals = (state.approvals || []).filter((a) => effectiveApprovalStatus(a) === "pending" && affected.some((t) => t.task_id === a.task_id));
    const estopAnchors = estopAffectedAnchors(sc, scopeTarget);
    const blockRows = estopBlockRows(sc, scopeTarget, affected, pendingApprovals);
    const already = findEstop(sc, scopeTarget);
    const scopeMeta = [
      { scope: "global", label: "全局急停", desc: "所有域、所有星锚、所有在途任务与未决审批", role: "estop_global" },
      { scope: "dept", label: "域急停", desc: "按部门取消在途任务与未决审批", role: "estop_local" },
      { scope: "touchpoint", label: "星锚急停", desc: "该星锚相关任务、主动触发与命令执行", role: "estop_local" },
      { scope: "task", label: "任务急停", desc: "指定在途任务及其未决审批", role: "estop_local" }
    ];
    const scopeCards = scopeMeta.map((x) => {
      const ok = scopeAllowed(x.scope);
      const targetVal = x.scope === "global" ? "" : (x.scope === sc ? f.target : estopTargetFor(x.scope, ""));
      const active = Boolean(findEstop(x.scope, targetVal));
      return e("button", {
        type: "button", class: "scope-card" + (x.scope === sc ? " selected" : "") + (ok ? "" : " disabled") + (active ? " active-estop" : ""),
        dataset: { action: "estop-scope", scope: x.scope }, disabled: !ok,
        title: ok ? "选择" + x.label : "当前身份无此范围权限"
      },
        e("div", { class: "scope-top" },
          e("span", { class: "scope-name" }, x.label),
          ok ? (active ? chip("已生效", "danger", "sm") : chip("可用", "ok", "sm")) : chip("无权限", "outline", "sm")
        ),
        e("div", { class: "scope-target" }, x.scope === "global" ? "全部范围 · 无目标" : (x.scope === sc ? (targetVal || "未选择目标") : (x.scope === "dept" ? "按部门选择" : (x.scope === "touchpoint" ? "选择星锚" : "选择在途任务"))))
      );
    });
    let targetControl;
    if (sc === "global") {
      targetControl = e("div", null,
        e("span", { class: "field-label-sm" }, "目标"),
        e("div", { class: "input wide", disabled: true }, "无目标 · 全局范围")
      );
    } else if (sc === "touchpoint") {
      const options = touchpointViews().map((x) => x.id);
      if (f.target && !options.includes(f.target)) options.push(f.target);
      targetControl = e("div", { class: "field" },
        e("label", { class: "field-label-sm", for: "estop-target" }, "目标星锚"),
        e("select", {
          id: "estop-target", class: "select wide", disabled: !allowed,
          onChange: (ev) => { f.target = ev.target.value; state.estopForm.target = ev.target.value; renderModal(); }
        }, options.length ? options.map((id) => { const o = e("option", { value: id }, id); o.selected = f.target === id; return o; }) : [e("option", { value: "" }, "暂无星锚")])
      );
    } else if (sc === "task") {
      const options = state.tasks.filter((t) => !["succeeded", "failed", "canceled", "rejected"].includes(t.status));
      if (f.target && !options.some((t) => t.task_id === f.target)) options.push({ task_id: f.target, intent_summary: "", status: "" });
      targetControl = e("div", { class: "field" },
        e("label", { class: "field-label-sm", for: "estop-target" }, "目标任务"),
        e("select", {
          id: "estop-target", class: "select wide", disabled: !allowed,
          onChange: (ev) => { f.target = ev.target.value; state.estopForm.target = ev.target.value; renderModal(); }
        }, options.length ? options.map((t) => { const o = e("option", { value: t.task_id }, taskLabel(t) + (t.status ? " · " + humanStatus(t.status) : "")); o.selected = f.target === t.task_id; return o; }) : [e("option", { value: "" }, "暂无在途任务")])
      );
    } else {
      const depts = Array.from(new Set(state.tasks.map((t) => t.dept_id).filter(Boolean)));
      if (f.target && !depts.includes(f.target)) depts.push(f.target);
      targetControl = e("div", { class: "field" },
        e("label", { class: "field-label-sm", for: "estop-target" }, "目标部门"),
        e("select", {
          id: "estop-target", class: "select wide", disabled: !allowed,
          onChange: (ev) => { f.target = ev.target.value; state.estopForm.target = ev.target.value; renderModal(); }
        }, Array.from(new Set(depts)).map((id) => { const o = e("option", { value: id }, id); o.selected = f.target === id; return o; }))
      );
    }
    const activeList = state.estop.length ? e("div", { class: "active-estop-list" }, state.estop.map((r) => {
      const canRelease = scopeAllowed(r.scope);
      const scopeName = (scopeMeta.find((x) => x.scope === r.scope) || { label: r.scope }).label;
      return e("div", { class: "active-estop" },
        e("span", null, e("b", null, scopeName + (r.target ? " · " + r.target : "")), " · " + (r.reason || "") + " · " + (r.actor || "") + " · " + fmtClock(r.engaged_at_ms)),
        canRelease ? actionButton("解除", "release-estop", { scope: r.scope, target: r.target || "" }, { sm: true, cls: "danger" }) : chip("无解除权限", "outline", "sm")
      );
    })) : null;
    const meta = scopeMeta.find((x) => x.scope === sc) || scopeMeta[0];
    const targetLabel = sc === "global" ? "全部范围" : (f.target || "未选择");
    const globalBox = sc === "global" ? e("div", { class: "estop-global-confirm" },
      e("b", null, "二次确认 · 全局急停"),
      e("div", { class: "tiny" }, "立即取消全部在途任务与未决审批，阻断新任务触发。"),
      e("label", { class: "field-label-sm", for: "estop-confirm-phrase" }, "输入确认语“" + ESTOP_PHRASE + "”"),
      e("input", {
        id: "estop-confirm-phrase", class: "input wide", type: "text", placeholder: ESTOP_PHRASE, value: f.phrase, autocomplete: "off",
        onInput: (ev) => { f.phrase = ev.target.value; updateEstopConfirmState(); }
      })
    ) : null;
    const modal = e("div", { class: "estop-modal modal", role: "dialog", "aria-modal": "true", "aria-label": "急停控制" },
      e("div", { class: "modal-head estop-head" },
        e("div", { class: "modal-head-left" },
          e("div", { class: "estop-emblem" }, "!"),
          e("div", null,
            e("h2", { class: "modal-title" }, "急停控制"),
            e("div", { class: "modal-sub" }, "常驻安全控件 · 范围：全局 / 域 / 星锚 / 任务")
          )
        ),
        actionButton("×", "close-modal", null, { cls: "modal-close", title: "关闭急停面板" })
      ),
      e("div", { class: "estop-statusbar" },
        e("div", { class: "estop-status-left" },
          chip(state.estop.length ? "急停生效中 · " + state.estop.length : "当前无活动急停", state.estop.length ? "danger" : "ok", "sm"),
          e("span", { class: "muted" }, "生效记录持久化，重启仍生效；解除需显式操作并写审计。")
        ),
        e("span", { class: "estop-rolebox" },
          "当前身份 ", e("b", null, (state.identity && state.identity.subject) || "—"),
          chip("全局急停 " + (scopeAllowed("global") ? "可用" : "不可用"), scopeAllowed("global") ? "ok" : "outline", "sm"),
          chip("本地急停 " + (scopeAllowed("touchpoint") ? "可用" : "不可用"), scopeAllowed("touchpoint") ? "ok" : "outline", "sm")
        )
      ),
      e("div", { class: "estop-body" },
        e("div", { class: "estop-scopes" },
          e("div", { class: "estop-section-kicker" }, "选择急停范围"),
          ...scopeCards,
          activeList ? e("div", { class: "estop-section-kicker mt8" }, "当前活动急停") : null,
          activeList
        ),
        e("div", { class: "estop-preview" },
          e("div", { class: "row between wrap" },
            e("div", null,
              e("div", { class: "estop-section-kicker" }, "影响预览"),
              e("h3", { class: "preview-title" }, meta.label + " · " + targetLabel)
            ),
            !allowed ? chip("当前身份无此域权限", "outline", "sm") : already ? chip("已生效", "danger", "sm") : chip("待确认", "ok", "sm")
          ),
          e("p", { class: "preview-desc" }, meta.desc),
          e("div", { class: "estop-preview-grid", id: "estop-preview", dataset: { scope: sc, target: scopeTarget, tasks: String(affected.length), approvals: String(pendingApprovals.length), anchors: String(estopAnchors.length) } },
            e("div", { class: "estop-preview-box" }, e("div", { class: "k" }, "在途任务"), e("div", { class: "v" }, String(affected.length))),
            e("div", { class: "estop-preview-box" }, e("div", { class: "k" }, "未决审批"), e("div", { class: "v" }, String(pendingApprovals.length))),
            e("div", { class: "estop-preview-box" }, e("div", { class: "k" }, "影响星锚"), e("div", { class: "v" }, String(estopAnchors.length))),
            e("div", { class: "estop-preview-box" }, e("div", { class: "k" }, "解除所需角色"), e("div", { class: "v", id: "estop-preview-release" }, estopReleaseRoleText(sc)))
          ),
          e("div", { class: "estop-preview-cols" },
            e("div", null,
              e("div", { class: "card-sub" }, "会拦住"),
              e("div", { class: "estop-block-list", id: "estop-preview-what" }, ...blockRows.map(([k, v]) => e("div", { class: "estop-block-row", dataset: { what: k } }, e("span", { class: "k" }, k), e("span", { class: "v" }, v))))
            ),
            e("div", null,
              e("div", { class: "card-sub" }, "影响星锚"),
              e("div", { class: "estop-anchor-list", id: "estop-preview-anchors" }, estopAnchors.length ? estopAnchors.slice(0, 8).map((id) => chip(id, "outline", "sm")) : e("span", { class: "tiny muted" }, "无"))
            )
          ),
          e("div", null,
            e("div", { class: "card-sub" }, "受影响在途任务"),
            e("div", { class: "affected-list" }, affected.length ? affected.slice(0, 8).map((t) => e("div", { class: "affected-row" },
              e("span", { class: "id" }, taskLabel(t) + " · " + (t.dept_id || "—")),
              e("span", null, statusBadge(t.status))
            )) : e("div", { class: "affected-row" }, e("span", { class: "tiny muted" }, "无匹配在途任务")))
          ),
          e("div", { class: "estop-form" },
            targetControl,
            globalBox,
            e("div", { class: "field" },
              e("label", { class: "field-label-sm", for: "estop-reason" }, "急停原因（必填）"),
              e("input", {
                id: "estop-reason", class: "input wide", type: "text", placeholder: "例：写操作异常扩散，先停止自动执行", value: f.reason, disabled: !allowed,
                onInput: (ev) => { f.reason = ev.target.value; updateEstopConfirmState(); }
              })
            ),
            e("label", { class: "ack-line" },
              e("input", { id: "estop-ack", type: "checkbox", checked: f.ack, disabled: !allowed, onChange: (ev) => { f.ack = ev.target.checked; updateEstopConfirmState(); } }),
              e("span", null, "我已核对范围、目标与影响；确认触发真实急停（写审计，不自动恢复）")
            ),
            f.error ? e("div", { class: "alert error" }, f.error) : null,
            e("div", { class: "estop-actions" },
              e("span", { class: "tiny muted", id: "estop-confirm-hint" }, "请填写急停原因"),
              e("div", { class: "row" },
                actionButton("取消", "close-modal", null, { sm: true }),
                actionButton(sc === "global" ? "确认触发全局急停（二次确认）" : "确认触发急停", "engage-estop", null, { id: "estop-engage-btn", cls: "danger-solid", sm: true, disabled: true })
              )
            )
          )
        )
      ),
      e("div", { class: "estop-foot" },
        e("span", null, "急停保留事件、审计、态势与记忆；解除需显式操作。")
      )
    );
    return e("div", { class: "modal-backdrop", dataset: { action: "backdrop" } }, modal);
  }

  function renderGateModal() {
    const page = state.modal ? state.modal.gate : "policy";
    const m = MANAGE_MAP[page] || MANAGE_MAP.policy;
    const triggers = derivedTriggers();
    const models = derivedModels();
    const waiting = state.tasks.filter((t) => t.status === "waiting_budget").length;
    const tps = state.registry.touchpoints || [];
    const access = state.registry.touchpoint_access || {};
    let candidate;
    if (page === "policy") {
      candidate = e("div", { class: "kv-grid" },
        kv("观测触发规则", String(triggers.length)),
        kv("最活跃规则", triggers.length ? triggers[0].trigger_id + " · " + triggers[0].count + " 个任务" : "—", true),
        kv("漏斗触发", String(((state.pipeline || {}).funnel || {}).triggered || 0)),
        kv("候选变更", "策略 / 触发变更仅通过 platform_ops 控制面提交")
      );
    } else if (page === "model") {
      candidate = e("div", { class: "kv-grid" },
        kv("观测模型映射", String(models.length)),
        kv("当前身份上限", ((state.identity || {}).max_sensitivity || "S0")),
        kv("模型档位变更", "经 eval.Gate 评测后由 platform_ops 版本化下发")
      );
    } else if (page === "budget") {
      candidate = e("div", { class: "kv-grid" }, kv("预算暂停任务", String(waiting)), kv("预算变更", "预算 / 续批经审批与门禁口径执行"));
    } else if (page === "assets") {
      candidate = e("div", { class: "kv-grid" },
        kv("注册表星锚", String(tps.length)), kv("Skill", String(tps.reduce((s, t) => s + (t.skills || []).length, 0))), kv("工具", String(tps.reduce((s, t) => s + (t.tools || []).length, 0))),
        kv("候选变更", "资产登记 / 提交 / 发布仅 platform_ops 受控执行")
      );
    } else if (page === "roles") {
      candidate = e("div", { class: "note" }, "角色由 IdP 与配置下发，不经 eval.Gate。");
    } else {
      candidate = e("div", { class: "kv-grid" },
        kv("白名单星锚", String((access.expected_touchpoints || []).filter((x) => x.whitelisted).length)),
        kv("最近被拒", String(access.rejected_total || 0)),
        kv("部署变更", "由 platform_ops 经运维流程执行并写审计")
      );
    }
    return e("div", { class: "modal-backdrop", dataset: { action: "backdrop" } },
      e("div", { class: "modal card-modal", role: "dialog", "aria-modal": "true", "aria-label": "eval.Gate 受控入口" },
        e("div", { class: "modal-head" },
          e("div", { class: "modal-head-left" },
            e("div", { class: "estop-emblem plain" }, "G"),
            e("div", null,
              e("h2", { class: "modal-title plain" }, "eval.Gate · 受控入口 · " + m.name),
              e("div", { class: "modal-sub plain" }, "只读预览 · 不直接发布")
            )
          ),
          actionButton("×", "close-modal", null, { cls: "modal-close plain", title: "关闭" })
        ),
        e("div", { class: "modal-body" },
          e("div", { class: "gate-steps" },
            [["1", "提交候选", "绑定摘要与版本"], ["2", "eval.Gate 评测", "通过率 + 零容忍失败"], ["3", "版本化下发", "仅 platform_ops"]].map(([n, t, d]) => e("div", { class: "gate-step" }, e("span", { class: "gate-num" }, n), e("div", null, e("b", null, t), d)))
          ),
          e("div", { class: "section-k" }, "候选 / 运行时摘要"),
          candidate,
          e("div", { class: "alert info" }, "实际发布由 platform_ops 在控制面强制执行并写审计。")
        ),
        e("div", { class: "modal-foot" },
          actionButton("关闭", "close-modal", null, { sm: true, cls: "primary" })
        )
      )
    );
  }

  let renderQueued = false;

  function scheduleRender() {
    if (renderQueued) return;
    renderQueued = true;
    const run = () => {
      renderQueued = false;
      renderApp();
    };
    if (typeof window.requestAnimationFrame === "function") window.requestAnimationFrame(run);
    else window.setTimeout(run, 16);
  }

  function renderApp() {
    if (!state.token) return;
    try {
      const rootMetrics = $("view-root");
      if (rootMetrics) rootMetrics.dataset.renderCount = String((Number(rootMetrics.dataset.renderCount) || 0) + 1);
      updateShell();
      const root = $("view-root");
      if (!root) return;
      clearNode(root);
      const ro = readOnlyBanner();
      if (ro) root.appendChild(ro);
      if (state.loadErrors && state.loadErrors.length) {
        root.appendChild(e("div", { class: "alert warn", id: "load-error-banner" },
          "部分数据加载失败（" + state.loadErrors.slice(0, 4).join("，") + (state.loadErrors.length > 4 ? "…" : "") + "）；当前已显示静态拓扑与可用快照，请确认星门网关地址与页面同源（控制台 REST 仅支持同源）并点击刷新重试。"));
      }
      root.appendChild(renderCurrentView());
      window.requestAnimationFrame(() => {
        if (state.route.view === "module" && selectedModuleId() === "command-receipt") {
          const el = $("receipt-list-scroll");
          if (el) el.scrollTop = state.receiptScroll || 0;
        }
        if (state.route.view === "module" && selectedModuleId() === "audit-evidence") {
          const el = $("audit-list-scroll");
          if (el) el.scrollTop = state.auditScroll || 0;
        }
      });
      if (state.route.view === "map") {
        applyMapPulseDom();
        startMapReplay();
      } else {
        stopMapAnimation();
      }
      renderModal();
      tickCountdowns();
    } catch (err) {
      const msg = err && err.message ? err.message : String(err);
      const root = $("view-root");
      if (root) {
        appendChildren(root,
          e("div", { class: "card" },
            e("div", { class: "card-title" }, "页面渲染异常（已保留会话）"),
            e("div", { class: "alert error" }, "L1 总图与三层渲染遇到异常：" + msg + "；可点击重试或重新登录。"),
            e("div", { class: "row mt8" },
              e("button", { type: "button", class: "btn primary", onClick: () => { renderApp(); } }, "重试渲染"),
              e("button", { type: "button", class: "btn", onClick: () => { if (state.token) refreshAll(); } }, "重新拉取快照")
            ),
            null
          )
        );
      }
      setGlobalAlert("页面渲染异常：" + msg + "（会话保留，可重试）");
    }
  }

  async function engageEstop() {
    const f = state.estopForm;
    if (state.busy.estop) return;
    const scope = f.scope;
    const target = scope === "global" ? "" : (f.target || "").trim();
    const reason = (f.reason || "").trim();
    if (scope === "global" && (f.phrase || "").trim() !== ESTOP_PHRASE) {
      f.error = "全局急停二次确认语不匹配";
      renderModal();
      return;
    }
    state.busy.estop = true;
    f.error = "";
    renderModal();
    try {
      await api("/hub/v1/estop", { method: "POST", body: { scope, target, reason } });
      state.busy.estop = false;
      state.modal = null;
      state.estopForm = { scope: "global", target: "", reason: "", ack: false, phrase: "", error: "" };
      showToast(scope === "global" ? "全局急停已触发（二次确认通过，审计已记录）" : "急停已触发（" + scopeText(scope) + "）", "ok");
      await refreshAll();
      renderApp();
    } catch (err) {
      state.busy.estop = false;
      if (err.status === 401) return;
      f.error = err.status === 403 ? "无权限触发该范围急停（服务端 403）：" + err.message : "急停触发失败：" + err.message;
      renderModal();
    }
  }

  async function releaseEstop(scope, target) {
    if (state.busy.estop) return;
    state.busy.estop = true;
    const f = state.estopForm;
    f.error = "";
    renderModal();
    try {
      await api("/hub/v1/estop/release", { method: "POST", body: { scope, target: target || "" } });
      state.busy.estop = false;
      showToast("急停已解除（" + scopeText(scope) + (target ? " " + target : "") + "）", "ok");
      await refreshAll();
      renderModal();
      renderApp();
    } catch (err) {
      state.busy.estop = false;
      if (err.status === 401) return;
      f.error = err.status === 403 ? "无权限解除该范围急停（服务端 403）" : "解除急停失败：" + err.message;
      renderModal();
    }
  }

  async function decideApproval(approvalId, decision) {
    const a = state.approvals.find((x) => x.approval_id === approvalId);
    if (!a || state.busy[approvalId]) return;
    const currentTodoKey = "approval:" + approvalId;
    const onThisTodo = state.route.view === "todo" && state.route.param === currentTodoKey;
    const todoBefore = onThisTodo ? todoItems() : null;
    const comment = (state.comments[approvalId] || "").trim();
    delete state.conflicts[approvalId];
    if (decision === "rejected" && !comment) {
      state.conflicts[approvalId] = "拒绝必须填写理由（服务端会返回 400）";
      renderApp();
      return;
    }
    const reveal = validReveal(approvalId);
    const argsDigest = reveal ? reveal.args_digest : a.args_digest;
    if (!argsDigest) {
      state.conflicts[approvalId] = "缺少 args_digest：请先 揭示";
      renderApp();
      return;
    }
    state.busy[approvalId] = true;
    renderApp();
    try {
      const res = await api("/hub/v1/approvals/" + encodeURIComponent(approvalId) + "/decision", {
        method: "POST",
        body: {
          approval_id: approvalId, args_digest: argsDigest, decision, comment,
          idempotency_key: "console-" + approvalId + "-" + ((state.identity && state.identity.subject) || "u") + "-" + decision + "-" + Date.now()
        }
      });
      delete state.comments[approvalId];
      delete state.bgReveal[approvalId];
      delete state.bgReason[approvalId];
      if (decision === "rejected") showToast("已拒绝审批", "ok");
      else if (res && res.final) showToast("审批已通过并签发凭证", "ok");
      else showToast("已记录审批进度 " + ((res && res.approvers) ? res.approvers.length : 0) + "/" + ((res && res.required_approvals) || a.required_approvals || 1), "ok");
      delete state.busy[approvalId];
      await refreshAll();
      if (todoBefore && state.route.view === "todo" && state.route.param === currentTodoKey) {
        const remaining = todoItems();
        const stillThere = remaining.some((x) => x.key === currentTodoKey);
        if (!stillThere) {
          const beforeIdx = todoBefore.findIndex((x) => x.key === currentTodoKey);
          let next = null;
          for (let i = beforeIdx + 1; i < todoBefore.length; i += 1) {
            const hit = remaining.find((x) => x.key === todoBefore[i].key);
            if (hit) { next = hit; break; }
          }
          if (!next && remaining.length) next = remaining[0];
          if (next) {
            state.route.param = next.key;
            state.todoNotice = { kind: "advance", from: currentTodoKey, to: next.key, text: next.title };
            try { history.replaceState(null, "", routeHash("todo", next.key)); } catch (err) { void err; }
          } else {
            state.route.param = "";
            state.todoNotice = { kind: "done", from: currentTodoKey, text: (decision === "rejected" ? "已拒绝 · " : "已批准 · ") + (a.tool_name || "审批") };
            try { history.replaceState(null, "", routeHash("todo", "")); } catch (err) { void err; }
          }
        }
      }
      renderApp();
    } catch (err) {
      delete state.busy[approvalId];
      if (err.status === 401) return;
      const code = err.code || "";
      const data = err.data || {};
      if (code === "ERR_CN_APPROVAL_NOT_PENDING") {
        const st = (data.approval && data.approval.status) || "unknown";
        state.conflicts[approvalId] = "审批状态冲突：该审批当前状态为 " + st + "（" + code + "）";
        const local = state.approvals.find((x) => x.approval_id === approvalId);
        if (local && data.approval && data.approval.status) local.status = data.approval.status;
      } else if (code === "ERR_CN_APPROVAL_ARGS_MISMATCH") {
        state.conflicts[approvalId] = "参数摘要冲突：args_digest 与审批记录不一致，请刷新后重试";
      } else if (code === "ERR_CN_APPROVAL_REASON_REQUIRED") {
        state.conflicts[approvalId] = "拒绝必须填写非空理由（服务端 400）";
      } else if (code === "ERR_CN_APPROVAL_FORBIDDEN" || err.status === 403) {
        state.conflicts[approvalId] = "无审批权限或审批人无效：" + (data.message || err.message);
      } else {
        state.conflicts[approvalId] = "操作失败：" + (code ? code + " · " : "") + (data.message || err.message);
      }
      await refreshAll();
      renderApp();
    }
  }

  async function requestBreakGlass(approvalId) {
    const reason = (state.bgReason[approvalId] || "").trim();
    if (!reason) {
      state.bgError[approvalId] = "break-glass 必须填写原因";
      renderApp();
      return;
    }
    if (state.busy["bg:" + approvalId]) return;
    state.busy["bg:" + approvalId] = true;
    state.bgError[approvalId] = "";
    renderApp();
    try {
      const res = await api("/hub/v1/approvals/" + encodeURIComponent(approvalId) + "/break_glass", { method: "POST", body: { reason } });
      state.bgReveal[approvalId] = res;
      state.busy["bg:" + approvalId] = false;
      showToast("break-glass 已揭示（审计 " + (res.audit_id || "—") + "，60s 内有效）", "ok");
      renderApp();
    } catch (err) {
      state.busy["bg:" + approvalId] = false;
      if (err.status === 401) return;
      state.bgError[approvalId] = "揭示失败：" + (err.code ? err.code + " · " : "") + err.message;
      renderApp();
    }
  }

  async function resolveUnknownCombined(taskId, runId, stepId, resolution, reason, key) {
    if (state.busy["unknown:" + key]) return;
    if (!reason.trim()) {
      state.unknownError[key] = "判定原因必填";
      renderApp();
      return;
    }
    state.busy["unknown:" + key] = true;
    state.unknownError[key] = "";
    renderApp();
    const takeReason = "人工判定接管：" + reason.trim();
    let taken = false;
    try {
      await api("/hub/v1/takeover", { method: "POST", body: { scope: "task", target: taskId, reason: takeReason } });
      taken = true;
      await api("/hub/v1/unknown/resolve", { method: "POST", body: { task_id: taskId, run_id: runId, step_id: stepId, resolution, reason: reason.trim() } });
      await api("/hub/v1/takeover/release", { method: "POST", body: { scope: "task", target: taskId } });
      delete state.unknownReason[key];
      delete state.busy["unknown:" + key];
      showToast("已接管并判定：" + humanStatus(resolution) + "（审计已记录）", "ok");
      await refreshAll();
      renderApp();
    } catch (err) {
      delete state.busy["unknown:" + key];
      if (err.status === 401) return;
      if (taken) {
        try { await api("/hub/v1/takeover/release", { method: "POST", body: { scope: "task", target: taskId } }); } catch (err2) { void err2; }
      }
      if (err.status === 409) state.unknownError[key] = "判定冲突：记录已用不同结论判定或任务状态变化（409 · " + (err.code || "") + "）";
      else if (err.status === 403) state.unknownError[key] = "无权限：" + (err.code || "") + " · " + err.message;
      else if (err.status === 404) state.unknownError[key] = "判定记录不存在（404）";
      else state.unknownError[key] = "合并判定失败：" + (err.code ? err.code + " · " : "") + err.message;
      await refreshAll();
      renderApp();
    }
  }

  async function engageTakeover(scope, target, reason, errKey, busyKey) {
    if (state.busy[busyKey]) return;
    state.busy[busyKey] = true;
    state.takeoverError[target] = "";
    state.tpError[target] = "";
    if (errKey) state.takeoverError[errKey] = "";
    renderApp();
    try {
      await api("/hub/v1/takeover", { method: "POST", body: { scope, target, reason: (reason || "").trim() } });
      state.busy[busyKey] = false;
      state.takeoverReason[target] = "";
      state.tpTakeoverReason[target] = "";
      showToast("已发起接管，自动执行与主动触发已暂停", "ok");
      await refreshAll();
      renderApp();
    } catch (err) {
      state.busy[busyKey] = false;
      if (err.status === 401) return;
      let msg = "接管失败：" + (err.code ? err.code + " · " : "") + err.message;
      if (err.status === 403) msg = "无权限发起接管（服务端 403）：需要接管角色";
      else if (err.status === 409) msg = "任务已终态且无待人工判定记录，不能单独接管（409）；结果待确认的终态任务请使用“接管并判定”。";
      else if (err.status === 404) msg = "目标不存在（404）";
      if (scope === "touchpoint") state.tpError[target] = msg;
      else state.takeoverError[errKey || target] = msg;
      renderApp();
    }
  }

  async function releaseTakeover(scope, target) {
    const key = "rel:" + scope + ":" + target;
    if (state.busy[key]) return;
    state.busy[key] = true;
    renderApp();
    try {
      await api("/hub/v1/takeover/release", { method: "POST", body: { scope, target } });
      state.busy[key] = false;
      showToast("已交还控制权，接管审计已记录", "ok");
      await refreshAll();
      renderApp();
    } catch (err) {
      state.busy[key] = false;
      if (err.status === 401) return;
      const msg = "交还失败：" + (err.code ? err.code + " · " : "") + err.message;
      if (scope === "touchpoint") state.tpError[target] = msg;
      else state.takeoverError[target] = msg;
      renderApp();
    }
  }

  async function runReadonlyCheck(taskId) {
    const key = "ro:" + taskId;
    if (state.busy[key]) return;
    state.busy[key] = true;
    delete state.readonlyError[taskId];
    renderApp();
    try {
      const res = await api("/hub/v1/tasks/" + encodeURIComponent(taskId) + "/readonly-check", { method: "POST", body: {} });
      state.readonlyResult[taskId] = res;
      state.busy[key] = false;
      showToast("只读核对完成：" + humanStatus(res.outcome || res.decision || "—") + " · 不落记忆", "ok");
      await refreshAll();
      renderApp();
    } catch (err) {
      state.busy[key] = false;
      if (err.status === 401) return;
      state.readonlyError[taskId] = "只读核对失败：" + (err.code ? err.code + " · " : "") + err.message;
      renderApp();
    }
  }

  async function cancelTask(taskId) {
    const key = "cancel:" + taskId;
    if (state.busy[key]) return;
    const reason = (state.cancelReason[taskId] || "").trim();
    state.busy[key] = true;
    state.cancelError[taskId] = "";
    renderApp();
    try {
      await api("/hub/v1/tasks/" + encodeURIComponent(taskId) + "/cancel", { method: "POST", body: { reason: reason || "console_cancel" } });
      state.busy[key] = false;
      delete state.cancelReason[taskId];
      showToast("取消请求已受理", "ok");
      await refreshAll();
      renderApp();
    } catch (err) {
      state.busy[key] = false;
      if (err.status === 401) return;
      state.cancelError[taskId] = "取消失败：" + (err.code ? err.code + " · " : "") + err.message;
      renderApp();
    }
  }

  function openGateModal(pageId) {
    if (readOnly()) {
      showToast("auditor 只读视图不含 Gate 受控入口", "error");
      return;
    }
    if (!canOps()) {
      showToast("Gate 受控入口仅 ops 角色可打开", "error");
      return;
    }
    state.modal = { type: "gate", gate: pageId || "policy" };
    renderModal();
  }

  function bridgeApiError(err, fallback) {
    if (err && err.status === 401) return "";
    const msg = (err && err.data && (err.data.message || err.data.error)) || (err && err.message) || String(err);
    if (err && err.status === 403) return "无权限（服务端 403）：" + msg;
    return fallback + "：" + msg;
  }

  function openBridgeModal(type, init) {
    if (readOnly()) { showToast("只读视图不可操作星桥配置", "error"); return; }
    if (!canOps()) { showToast("仅 ops 角色可执行该星桥管理动作（服务端 403）", "error"); return; }
    const u = state.bridgeUi;
    u.error = "";
    u.busy = false;
    u.inviteResult = null;
    u.inviteAck = false;
    state.modal = Object.assign({ type: type }, init || {});
    renderModal();
  }

  async function updateManualFingerprint(v) {
    const f = state.bridgeUi.manual;
    const raw = String(v || "").trim();
    const el = $("bridge-manual-fp");
    f.fp = "";
    if (!raw) { if (el) el.textContent = "（粘贴公钥后显示）"; return; }
    try {
      const bin = atob(raw);
      const bytes = new Uint8Array(bin.length);
      for (let i = 0; i < bin.length; i += 1) bytes[i] = bin.charCodeAt(i);
      if (bytes.length !== 32) { f.fp = "（公钥应为 32 字节 ed25519）"; if (el) el.textContent = f.fp; return; }
      const digest = await crypto.subtle.digest("SHA-256", bytes);
      const arr = new Uint8Array(digest);
      let b64 = "";
      for (let i = 0; i < arr.length; i += 1) b64 += String.fromCharCode(arr[i]);
      f.fp = "SHA256:" + btoa(b64).replace(/=+$/, "");
    } catch (err) {
      f.fp = "（公钥不是有效的 base64）";
    }
    if (el) el.textContent = f.fp;
  }

  function copyText(text, targetId) {
    const value = String(text || "");
    const fallback = () => {
      if (targetId) {
        const target = $(targetId);
        if (target) {
          target.focus();
          target.select();
          try { document.execCommand("copy"); showToast("已复制", "ok"); return; } catch (err) { void err; }
        }
      }
      showToast("复制失败，请手动选择文本", "warn");
    };
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(value).then(() => showToast("已复制", "ok")).catch(() => fallback());
      return;
    }
    fallback();
  }

  async function bridgeInviteCreate() {
    const u = state.bridgeUi;
    if (!u.inviteAck || u.busy) return;
    u.busy = true;
    u.error = "";
    renderModal();
    try {
      const res = await api("/hub/v1/bridge-admin/invitations", { method: "POST", body: { confirm: true } });
      u.busy = false;
      u.inviteResult = res;
      showToast("邀请码已生成（仅显示一次）", "ok");
      await refreshAll();
      renderModal();
    } catch (err) {
      u.busy = false;
      if (err.status === 401) return;
      u.error = bridgeApiError(err, "生成邀请码失败");
      renderModal();
    }
  }

  async function bridgeJoinSubmit() {
    const u = state.bridgeUi;
    const f = u.join;
    if (u.busy) return;
    const endpoint = (f.endpoint || "").trim();
    const code = (f.code || "").trim();
    const depts = splitDepts(f.depts);
    if (!endpoint) { u.error = "请填写对端星门 URL"; renderModal(); return; }
    if (!code) { u.error = "请粘贴一次性邀请码"; renderModal(); return; }
    if (!depts.length) { u.error = "请填写允许部门（至少一个）"; renderModal(); return; }
    if (!f.confirm) { u.error = "请勾选强确认后再提交"; renderModal(); return; }
    u.busy = true;
    u.error = "";
    renderModal();
    try {
      const res = await api("/hub/v1/bridge-admin/join", {
        method: "POST",
        body: { endpoint, invite_code: code, allowed_depts: depts, max_sensitivity: f.sens || "S1", note: (f.note || "").trim(), confirm: true }
      });
      u.busy = false;
      state.modal = null;
      u.join = { endpoint: "", code: "", depts: "it-ops", sens: "S1", note: "", confirm: false };
      showToast("建桥请求已发出（" + (res.request_id || "") + "），等待对端审批人批准", "ok");
      await refreshAll();
      renderApp();
    } catch (err) {
      u.busy = false;
      if (err.status === 401) return;
      u.error = bridgeApiError(err, "发起建桥请求失败");
      renderModal();
    }
  }

  async function bridgeManualSubmit() {
    const u = state.bridgeUi;
    const f = u.manual;
    if (u.busy) return;
    const depts = splitDepts(f.depts);
    if (!(f.peerId || "").trim() || !(f.coreId || "").trim()) { u.error = "请填写对端桥 ID 与核心 ID"; renderModal(); return; }
    if (!(f.endpoint || "").trim()) { u.error = "请填写对端星门 URL"; renderModal(); return; }
    if (!(f.pubkey || "").trim()) { u.error = "请粘贴对端桥公钥"; renderModal(); return; }
    if (!depts.length) { u.error = "请填写允许部门"; renderModal(); return; }
    if (!f.confirm) { u.error = "请勾选强确认（已带外核对指纹）"; renderModal(); return; }
    u.busy = true;
    u.error = "";
    renderModal();
    try {
      await api("/hub/v1/bridge-admin/peers", {
        method: "POST",
        body: {
          peer_id: (f.peerId || "").trim(), core_id: (f.coreId || "").trim(), endpoint: (f.endpoint || "").trim(),
          public_key: (f.pubkey || "").trim(), allowed_depts: depts, max_sensitivity: f.sens || "S1",
          note: (f.note || "").trim(), enabled: Boolean(f.enabled), confirm: true
        }
      });
      u.busy = false;
      state.modal = null;
      u.manual = { peerId: "", coreId: "", endpoint: "", pubkey: "", depts: "it-ops", sens: "S1", note: "", enabled: true, confirm: false, fp: "" };
      showToast("星桥对端已添加（热加载生效，写审计）", "ok");
      await refreshAll();
      renderApp();
    } catch (err) {
      u.busy = false;
      if (err.status === 401) return;
      u.error = bridgeApiError(err, "添加对端失败");
      renderModal();
    }
  }

  async function bridgeEditSubmit() {
    const u = state.bridgeUi;
    const f = u.edit;
    if (u.busy) return;
    const depts = splitDepts(f.depts);
    if (!depts.length) { u.error = "请填写允许部门"; renderModal(); return; }
    if (!f.confirm) { u.error = "请勾选强确认后再保存"; renderModal(); return; }
    u.busy = true;
    u.error = "";
    renderModal();
    try {
      await api("/hub/v1/bridge-admin/peers/" + encodeURIComponent(f.peerId), {
        method: "PATCH",
        body: { allowed_depts: depts, max_sensitivity: f.sens || "S1", note: (f.note || "").trim(), enabled: Boolean(f.enabled), confirm: true }
      });
      u.busy = false;
      state.modal = null;
      showToast("对端配置已更新（热加载生效，写审计）", "ok");
      await refreshAll();
      renderApp();
    } catch (err) {
      u.busy = false;
      if (err.status === 401) return;
      u.error = bridgeApiError(err, "保存对端失败");
      renderModal();
    }
  }

  async function bridgeToggleSubmit() {
    const u = state.bridgeUi;
    const f = u.toggle;
    if (u.busy || !f.confirm) return;
    u.busy = true;
    u.error = "";
    renderModal();
    try {
      await api("/hub/v1/bridge-admin/peers/" + encodeURIComponent(f.peerId) + "/" + (f.enabled ? "enable" : "disable"), { method: "POST", body: { confirm: true } });
      u.busy = false;
      state.modal = null;
      showToast(f.enabled ? "对端已启用（热加载）" : "对端已禁用（热加载）", "ok");
      await refreshAll();
      renderApp();
    } catch (err) {
      u.busy = false;
      if (err.status === 401) return;
      u.error = bridgeApiError(err, "启停对端失败");
      renderModal();
    }
  }

  async function bridgeQuarantineSubmit() {
    const u = state.bridgeUi;
    const f = u.quarantine;
    if (u.busy) return;
    const q = f.mode === "quarantine";
    if (q && !(f.reason || "").trim()) { u.error = "隔离必须填写原因"; renderModal(); return; }
    if (!f.confirm) { u.error = "请勾选确认"; renderModal(); return; }
    u.busy = true;
    u.error = "";
    renderModal();
    try {
      await api("/hub/v1/bridge-admin/peers/" + encodeURIComponent(f.peerId) + (q ? "/quarantine" : "/unquarantine"), {
        method: "POST", body: { reason: (f.reason || "").trim() || (q ? "operator_quarantine" : "operator_unquarantine") }
      });
      u.busy = false;
      state.modal = null;
      showToast(q ? "对端已隔离（在途任务/审批已收敛，写审计）" : "对端已解除隔离（重新握手）", "ok");
      await refreshAll();
      renderApp();
    } catch (err) {
      u.busy = false;
      if (err.status === 401) return;
      u.error = bridgeApiError(err, q ? "隔离对端失败" : "解除隔离失败");
      renderModal();
    }
  }

  async function bridgeDeleteSubmit() {
    const u = state.bridgeUi;
    const f = u.del;
    if (u.busy) return;
    if ((f.typed || "").trim() !== f.peerId || !f.peerId) { u.error = "请输入完整的对端桥 ID 以确认"; renderModal(); return; }
    u.busy = true;
    u.error = "";
    renderModal();
    try {
      await api("/hub/v1/bridge-admin/peers/" + encodeURIComponent(f.peerId) + "?confirm=" + encodeURIComponent(f.typed.trim()), { method: "DELETE", body: { confirm: f.typed.trim(), reason: "console_delete" } });
      u.busy = false;
      state.modal = null;
      showToast("星桥对端已删除（写审计）", "ok");
      await refreshAll();
      renderApp();
    } catch (err) {
      u.busy = false;
      if (err.status === 401) return;
      u.error = bridgeApiError(err, "删除对端失败");
      renderModal();
    }
  }

  async function bridgeDecideJoin(requestId, decision) {
    const u = state.bridgeUi;
    if (!requestId || u.joinBusy[requestId]) return;
    const comment = (u.joinReason[requestId] || "").trim();
    if (decision === "rejected" && !comment) {
      u.joinError[requestId] = "拒绝必须填写理由";
      renderApp();
      return;
    }
    u.joinBusy[requestId] = true;
    u.joinError[requestId] = "";
    renderApp();
    try {
      await api("/hub/v1/bridge-admin/requests/" + encodeURIComponent(requestId) + "/decision", { method: "POST", body: { decision, comment } });
      u.joinBusy[requestId] = false;
      delete u.joinReason[requestId];
      delete u.joinError[requestId];
      showToast(decision === "approved" ? "已批准建桥申请：双方自动落配置并尝试互连" : "已拒绝建桥申请：邀请码失效", "ok");
      await refreshAll();
      if (state.route.view === "todo" && state.route.param === "bridgejoin:" + requestId) state.route.param = "";
      renderApp();
    } catch (err) {
      u.joinBusy[requestId] = false;
      if (err.status === 401) return;
      u.joinError[requestId] = bridgeApiError(err, decision === "approved" ? "批准失败" : "拒绝失败");
      renderApp();
    }
  }

  function handleAction(el) {
    const act = el.dataset.action;
    if (act === "export-audit") {
      exportAuditEvidence();
      return;
    }
    if (act === "clear-timeline-stage") {
      state.timelineStage = "";
      renderApp();
      return;
    }
    if (act === "backdrop") {
      if (el === el.target) {
        state.modal = null;
        renderModal();
      }
      return;
    }
    if (act === "close-modal") {
      state.modal = null;
      renderModal();
      return;
    }
    if (act === "bridge-invite-open") {
      openBridgeModal("bridge-invite");
      return;
    }
    if (act === "bridge-join-open") {
      state.bridgeUi.join = { endpoint: "", code: "", depts: "it-ops", sens: "S1", note: "", confirm: false };
      openBridgeModal("bridge-join");
      return;
    }
    if (act === "bridge-manual-open") {
      state.bridgeUi.manual = { peerId: "", coreId: "", endpoint: "", pubkey: "", depts: "it-ops", sens: "S1", note: "", enabled: true, confirm: false, fp: "" };
      openBridgeModal("bridge-manual");
      return;
    }
    if (act === "bridge-invite-create") {
      bridgeInviteCreate();
      return;
    }
    if (act === "bridge-join-submit") {
      bridgeJoinSubmit();
      return;
    }
    if (act === "bridge-manual-submit") {
      bridgeManualSubmit();
      return;
    }
    if (act === "bridge-edit-open") {
      const pid = el.dataset.peerId || "";
      const p = bridgePeersAdmin().find((x) => x.peer_id === pid);
      if (!p) { showToast("未找到对端 " + pid, "error"); return; }
      state.bridgeUi.edit = { peerId: pid, depts: (p.allowed_depts || []).join(","), sens: p.max_sensitivity || "S1", note: p.note || "", enabled: p.enabled !== false, confirm: false };
      openBridgeModal("bridge-edit");
      return;
    }
    if (act === "bridge-edit-submit") {
      bridgeEditSubmit();
      return;
    }
    if (act === "bridge-toggle-open") {
      state.bridgeUi.toggle = { peerId: el.dataset.peerId || "", enabled: el.dataset.enable === "1", confirm: false };
      openBridgeModal("bridge-toggle");
      return;
    }
    if (act === "bridge-toggle-submit") {
      bridgeToggleSubmit();
      return;
    }
    if (act === "bridge-quarantine-open") {
      state.bridgeUi.quarantine = { peerId: el.dataset.peerId || "", mode: el.dataset.mode === "unquarantine" ? "unquarantine" : "quarantine", reason: "", confirm: false };
      openBridgeModal("bridge-quarantine");
      return;
    }
    if (act === "bridge-quarantine-submit") {
      bridgeQuarantineSubmit();
      return;
    }
    if (act === "bridge-delete-open") {
      state.bridgeUi.del = { peerId: el.dataset.peerId || "", typed: "" };
      openBridgeModal("bridge-delete");
      return;
    }
    if (act === "bridge-delete-submit") {
      bridgeDeleteSubmit();
      return;
    }
    if (act === "bridge-copy-fp") {
      copyText(el.dataset.fp || "", el.dataset.target || "");
      return;
    }
    if (act === "bridge-join-approve") {
      bridgeDecideJoin(el.dataset.requestId || "", "approved");
      return;
    }
    if (act === "bridge-join-reject") {
      bridgeDecideJoin(el.dataset.requestId || "", "rejected");
      return;
    }
    if (act === "open-estop") {
      openEstopModal("global", "");
      return;
    }
    if (act === "open-estop-touchpoint") {
      openEstopModal("touchpoint", el.dataset.target || "");
      return;
    }
    if (act === "estop-scope") {
      if (readOnly()) return;
      const sc = el.dataset.scope;
      if (!scopeAllowed(sc)) return;
      const f = state.estopForm;
      f.scope = sc;
      f.target = estopTargetFor(sc, "");
      f.phrase = "";
      f.ack = false;
      f.error = "";
      renderModal();
      return;
    }
    if (act === "engage-estop") {
      engageEstop();
      return;
    }
    if (act === "release-estop") {
      releaseEstop(el.dataset.scope || "global", el.dataset.target || "");
      return;
    }
    if (act === "open-gate") {
      openGateModal(el.dataset.gate || "policy");
      return;
    }
    if (act === "jump-stage") {
      const stage = el.dataset.stage || "";
      state.timelineStage = state.timelineStage === stage ? "" : stage;
      renderApp();
      window.requestAnimationFrame(() => {
        const target = $("stage-" + stage);
        if (target) target.scrollIntoView({ behavior: "smooth", block: "start" });
      });
      return;
    }
    if (act === "open-audit") {
      state.auditFocus = el.dataset.auditId || "";
      state.auditFilter = { event_type: "", task_id: "", keyword: "" };
      go("module", "audit-evidence");
      return;
    }
    if (act === "open-task-audit") {
      const taskId = el.dataset.taskId || "";
      state.auditFilter = { event_type: "", task_id: taskId, keyword: "" };
      state.auditFocus = "";
      go("module", "audit-evidence");
      return;
    }
    if (act === "open-feed") {
      const view = el.dataset.view || "map";
      const param = el.dataset.param || "";
      const auditId = el.dataset.auditId || "";
      if (view === "module" && param === "audit-evidence" && auditId) {
        state.auditFocus = auditId;
        state.auditFilter = { event_type: "", task_id: "", keyword: "" };
      }
      go(view, param);
      return;
    }
    if (act === "clear-audit-filters") {
      state.auditFilter = { event_type: "", task_id: "", keyword: "" };
      renderApp();
      return;
    }
    if (act === "approve" || act === "reject") {
      decideApproval(el.dataset.approvalId, act === "approve" ? "approved" : "rejected");
      return;
    }
    if (act === "break-glass") {
      requestBreakGlass(el.dataset.approvalId);
      return;
    }
    if (act === "takeover-resolve") {
      const key = el.dataset.key || (el.dataset.taskId + "|" + el.dataset.runId + "|" + el.dataset.stepId);
      const resolution = state.unknownResolution[key] || "executed";
      const reason = state.unknownReason[key] || "";
      resolveUnknownCombined(el.dataset.taskId, el.dataset.runId, el.dataset.stepId, resolution, reason, key);
      return;
    }
    if (act === "takeover-task") {
      const taskId = el.dataset.taskId;
      engageTakeover("task", taskId, state.takeoverReason[taskId] || "", taskId, "tk:" + taskId);
      return;
    }
    if (act === "takeover-touchpoint") {
      const tpId = el.dataset.target;
      engageTakeover("touchpoint", tpId, state.tpTakeoverReason[tpId] || "", tpId, "tk-tp:" + tpId);
      return;
    }
    if (act === "release-takeover") {
      releaseTakeover(el.dataset.scope || "task", el.dataset.target || "");
      return;
    }
    if (act === "readonly-check") {
      runReadonlyCheck(el.dataset.taskId);
      return;
    }
    if (act === "cancel-task") {
      cancelTask(el.dataset.taskId);
    }
  }

  document.addEventListener("click", (ev) => {
    const actionEl = ev.target.closest("[data-action]");
    if (actionEl) {
      if (actionEl.disabled) return;
      handleAction(actionEl);
      return;
    }
    const routeEl = ev.target.closest("[data-route]");
    if (routeEl) {
      if (routeEl.disabled) return;
      const view = routeEl.dataset.route;
      const param = routeEl.dataset.param || "";
      if (view === "module" && param === "audit-evidence" && routeEl.dataset.auditId) {
        state.auditFocus = routeEl.dataset.auditId;
        state.auditFilter = { event_type: "", task_id: "", keyword: "" };
      }
      if (state.modal && state.modal.type === "gate") state.modal = null;
      go(view, param);
    }
  });

  async function login() {
    const baseInput = $("login-base");
    const tokenInput = $("login-token");
    let base = (baseInput ? baseInput.value : "").trim();
    const token = (tokenInput ? tokenInput.value : "").trim();
    const locOrigin = location.protocol === "http:" || location.protocol === "https:" ? location.origin : "";
    if (locOrigin) {
      base = locOrigin;
      if (baseInput) baseInput.value = locOrigin;
    }
    if (!base) {
      const origin = location.protocol === "http:" || location.protocol === "https:" ? location.origin : "";
      if (origin) base = origin;
    }
    setLoginError("");
    if (!base) {
      setLoginError("请填写星门网关地址（例：https://127.0.0.1:7545）");
      return;
    }
    if (!token) {
      setLoginError("请填写 IdP 访问令牌");
      return;
    }
    const btn = $("login-btn");
    if (btn) btn.disabled = true;
    let welcomed = false;
    try {
      state.base = base.replace(/\/+$/, "");
      state.token = token;
      const { ws, welcome } = await openSocket(state.base, state.token);
      applyWelcome(welcome, true);
      welcomed = true;
      attachSocket(ws);
      updateWsStatus("connected", "WSS 已连接");
      subscribeAll();
      startTimers();
      renderApp();
      await refreshAll();
      renderApp();
    } catch (err) {
      let msg = "登录失败：" + (err && err.message ? err.message : String(err));
      if (err && (err.code === "ERR_CN_AUTH_INVALID" || err.status === 401)) msg = "认证失败：令牌无效或已过期";
      if (welcomed) {
        setGlobalAlert("登录成功，但初始快照加载异常：" + msg + "；已显示静态拓扑，可点击刷新重试。");
        renderApp();
      } else {
        state.token = "";
        updateWsStatus("", "未连接");
        setLoginError(msg);
      }
    } finally {
      if (btn) btn.disabled = false;
    }
  }

  function bindStaticEvents() {
    const form = $("login-form");
    if (form) form.addEventListener("submit", (ev) => { ev.preventDefault(); login(); });
    const logoutBtn = $("logout-btn");
    if (logoutBtn) logoutBtn.addEventListener("click", () => logout(""));
    const manual = $("manual-refresh");
    if (manual) manual.addEventListener("click", () => { if (state.token) refreshAll(); });
    const auto = $("auto-refresh");
    if (auto) auto.addEventListener("change", () => {
      state.autoRefresh = auto.checked;
      if (state.autoRefresh && state.token) refreshAll();
    });
    const estopOpen = $("estop-open-btn");
    if (estopOpen) estopOpen.addEventListener("click", () => {
      if (readOnly()) {
        showToast("auditor 只读视图不含急停入口", "error");
        return;
      }
      openEstopModal("global", "");
    });
    window.addEventListener("hashchange", () => applyRoute());
  }

  function init() {
    bindStaticEvents();
    const baseInput = $("login-base");
    if (baseInput && (location.protocol === "http:" || location.protocol === "https:")) {
      baseInput.value = location.origin;
      baseInput.readOnly = true;
      baseInput.title = "控制台经页面同源访问星门网关（CSP connect-src 'self'）";
    }
    const parsed = parseHash();
    state.route = { view: parsed.view, param: parsed.param };
    if (!location.hash && (location.protocol === "http:" || location.protocol === "https:")) {
      try { history.replaceState(null, "", location.pathname + location.search + "#/map"); } catch (err) { void err; }
    }
    updateWsStatus("", "未连接");
    if (location.hash) applyRoute();
  }

  init();
})();
