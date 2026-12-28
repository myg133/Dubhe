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
    { id: "events-funnel", name: "事件与漏斗", tagline: "事件日志、消费游标与 L1 规则漏斗", desc: "接收触点上行事件，按 L0 去重、持久化与游标确认，再经 L1 规则漏斗完成阻断、丢弃与触发判定。", boundary: "L1 只做规则、配额、急停/接管阻断与意图模板，不调用模型；不替用户选舱段。", refs: ["core/funnel", "core/gateway", "CTR-S-19"] },
    { id: "orchestration", name: "任务与编排", tagline: "任务状态机、预算暂停与编排步骤", desc: "以任务为基本单位驱动准备、审批、命令、回执与对账；接管期间暂停自动执行，只提供信息、建议与操作单。", boundary: "任务运行不直接访问业务系统；全部工具经触点 MCP 与 PEP 关口。", refs: ["core/orchestration", "CTR-M-06", "DEC-56"] },
    { id: "approval", name: "审批", tagline: "风险门槛、双人审批与敏感度揭示", desc: "展示审批门槛、凭证 TTL、不可逆双人规则与审批进度；S2/S3 审批人可经审计 break-glass 揭示参数与影响。", boundary: "审批决定绑定 approval_id + args_digest + 幂等键；拒绝必须给理由，服务端校验。", refs: ["core/governance", "CTR-N-04", "DEC-10"] },
    { id: "command-receipt", name: "命令与回执", tagline: "命令下发、PEP 复核与回执验签", desc: "星核向触点下发命令并验证签名回执；回执与任务、步骤、幂等键、摘要绑定。", boundary: "回执验签失败或绑定不一致时不会推进任务；只读核对不写任务与记忆。", refs: ["core/gateway", "touchpoint/pep", "CTR-S-07"] },
    { id: "reconcile-unknown", name: "对账与 unknown", tagline: "对账等待、接管冻结与 unknown 人工处置", desc: "写操作结果未知时进入对账轮询；接管立即冻结在途对账，等待接管人处置；超时仍未收敛才进入 unknown 队列。", boundary: "unknown 处置需 ops；终态 unknown 任务的接管与处置为合并操作并写审计；不自动重放写操作。", refs: ["core/orchestration", "CTR-D-05", "DEC-56"] },
    { id: "situation-memory", name: "态势与记忆", tagline: "态势六对象与三类记忆裁剪视图", desc: "展示系统、实体、异常、依赖边与归属；记忆只呈现经裁剪的记录，候选记忆不参与检索。", boundary: "态势按部门隔离与敏感度裁剪；跨部门 break-glass 仍留待专门设计；记忆不保存自由文本原文。", refs: ["core/situation", "core/memory", "CTR-D-10"] },
    { id: "audit-evidence", name: "审计与证据", tagline: "哈希链校验、审计检索与回执证据", desc: "展示哈希链校验结果、可筛选审计记录及单条证据详情；回执验签、幂等命中与对账状态可核对。", boundary: "审计只读；任何审计写入失败按配置阻断或 outbox 重试；控制台不直接改审计。", refs: ["core/audit", "CTR-A-07", "DEC-59"] },
    { id: "storage-runtime", name: "存储与注册表", tagline: "运行时状态、消费游标与注册表健康", desc: "展示传输模式、身份提供方、连接、信用、消费游标、拒绝统计与注册表告警。", boundary: "控制台不直接访问数据库或 Temporal；所有状态来自北向只读快照。", refs: ["core/store", "core/registry", "MOD-25"] }
  ];

  const MANAGE_PAGES = [
    { id: "policy", name: "策略与触发", desc: "触发策略、漏斗计数与 Gate 受控入口" },
    { id: "model", name: "模型档位", desc: "已观测模型档位映射与身份敏感度上限" },
    { id: "budget", name: "预算", desc: "任务预算配置、用量与预算暂停" },
    { id: "roles", name: "角色与敏感度", desc: "角色矩阵、S0–S3 阶梯与当前身份权限" },
    { id: "assets", name: "资产与发布门禁", desc: "注册表 skill / tool 资产与 eval.Gate 说明" },
    { id: "ops-config", name: "部署与运维配置", desc: "运行时配置、存储连接与触点接入白名单" }
  ];

  const ROLE_MATRIX = [
    { role: "approver", scope: "按 approvers 白名单/角色决定审批", actions: "批准/拒绝；双人不可逆需互异非请求人", estop: "默认不含（非审计身份仍可触发全局急停）", gate: "否" },
    { role: "oncall", scope: "值班处置：接管、ops、重放、本地/全局急停", actions: "任务/触点接管、unknown 处置、只读核对、急停", estop: "global + local", gate: "受控入口（ops）" },
    { role: "security_oncall", scope: "安全值班：审计/证据/态势只读与本地/全局急停", actions: "审计只读、只读核对；不含 ops/takeover/approver", estop: "global + local", gate: "只读查看 L3" },
    { role: "platform_ops", scope: "平台运维：ops、重放、全局急停、控制面发布门禁", actions: "运维动作；发布须经 eval.Gate 与平台运维流程", estop: "global（local 需额外配置）", gate: "受控入口（ops）" },
    { role: "domain_owner", scope: "域负责人：接管、本地急停、L3 只读", actions: "任务/触点接管、交还、只读核对", estop: "local", gate: "只读查看 L3" },
    { role: "auditor", scope: "只读审计：审计/证据/态势与全量只读查询", actions: "只读查看；无审批/急停/接管/处置/取消等写入口（服务端 403）", estop: "不含（严格只读）", gate: "只读查看 L3" }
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
    touchpoint: ["第二层 · 组件与模块", "触点详情"],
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
    auditFocus: "",
    auditFilter: { event_type: "", task_id: "", keyword: "" },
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
    if (["succeeded", "approved", "valid", "active", "resolved_executed", "connected", "ok"].includes(s)) return "ok";
    if (["running", "planning", "received", "dispatched", "acked", "reconciling", "pending", "in_progress", "deployed"].includes(s)) return "info";
    if (["waiting_approval", "waiting_input", "waiting_budget", "waiting_registration", "canceling", "expired", "disconnected", "degraded", "pending_manual_reconciliation"].includes(s)) return "warn";
    if (["failed", "rejected", "canceled", "denied", "unknown", "rejected"].includes(s)) return "danger";
    return "";
  }

  function statusBadge(status) {
    return badge(status || "unknown", statusTone(status));
  }

  function sideEffectTone(se) {
    const s = String(se || "");
    if (s.includes("IRREVERSIBLE")) return "danger";
    if (s.includes("REVERSIBLE")) return "warn";
    if (s.includes("READ_ONLY")) return "ok";
    return "";
  }

  function sideEffectBadge(se) {
    const s = String(se || "UNKNOWN");
    let label = s;
    if (s === "IRREVERSIBLE_WRITE") label = "不可逆写";
    else if (s === "REVERSIBLE_WRITE") label = "可逆写";
    else if (s === "READ_ONLY") label = "只读";
    return badge(label, sideEffectTone(s));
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
    return e("div", { class: "view-head" },
      e("div", null,
        e("h1", { class: "view-title" }, title),
        sub ? e("div", { class: "view-sub" }, sub) : null
      ),
      e("div", { class: "view-tags" }, tags || [])
    );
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
      e("span", null, "当前身份具备 auditor 只读角色：本视图不提供审批、急停、接管、unknown 处置、任务取消、break-glass 等任何写操作入口；所有查询结果由服务端按权限与敏感度裁剪。")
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
    state.auditFocus = "";
    state.auditFilter = { event_type: "", task_id: "", keyword: "" };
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
        reject(new Error("连接北向网关超时"));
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
        reject(new Error("无法连接北向网关（请检查地址、TLS 证书与网络）"));
      };
      ws.onclose = (ev) => {
        if (settled) return;
        settled = true;
        window.clearTimeout(timer);
        if (ev.code === 4401) reject(new Error("认证失败：令牌无效或已过期"));
        else reject(new Error("北向网关连接已关闭（" + ev.code + "）"));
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
        registry: "/hub/v1/registry"
      };
      const keys = Object.keys(paths);
      const results = await Promise.allSettled(keys.map((k) => api(paths[k])));
      const failed = [];
      for (let i = 0; i < keys.length; i += 1) {
        const key = keys[i];
        const res = results[i];
        if (res.status !== "fulfilled") {
          if (res.reason && res.reason.status === 401) return;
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
        }
      }
      if (!state.selectedReceiptId && state.receipts.length > 0) state.selectedReceiptId = state.receipts[0].receipt_id;
      if (state.audit.records && state.audit.records.length > 0) {
        const ids = new Set(state.audit.records.map((r) => r.audit_id));
        if (state.auditFocus && !ids.has(state.auditFocus)) state.auditFocus = "";
      }
      state.loaded = true;
      state.loadErrors = failed;
      if (!isTyping()) renderApp();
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

  function todoItems() {
    const items = [];
    for (const a of state.approvals) {
      const eff = effectiveApprovalStatus(a);
      if (eff !== "pending") continue;
      const summary = a.trimmed ? "敏感审批已裁剪 · 合资格审批人可 break-glass 揭示（审计）" : (a.request_summary || a.impact || "等待审批决定");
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
        title: "unknown 处置 · " + (u.tool_name || u.task_id),
        sub: (u.task_id || "") + " / " + (u.step_id || "") + " · " + (u.reason || "等待人工处置"),
        meta: "接管 + 处置",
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
        title: "接管中 · " + r.scope + " " + r.target,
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
        title: "预算暂停 · " + t.task_id,
        sub: t.budget_reason || "任务预算超限，等待延期审批或终止",
        meta: "waiting_budget",
        tone: "warn"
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
    for (const r of regs) {
      if (!r || !r.touchpoint_id) continue;
      byId[r.touchpoint_id] = { id: r.touchpoint_id, reg: r, access: null, conn: null };
    }
    for (const a of accessList) {
      if (!a || !a.touchpoint_id) continue;
      if (!byId[a.touchpoint_id]) byId[a.touchpoint_id] = { id: a.touchpoint_id, reg: null, access: null, conn: null };
      byId[a.touchpoint_id].access = a;
    }
    const conns = (state.pipeline && state.pipeline.connections) || [];
    for (const c of conns) {
      if (c && byId[c.touchpoint_id]) byId[c.touchpoint_id].conn = c;
    }
    return Object.values(byId).sort((a, b) => a.id.localeCompare(b.id));
  }

  function tpStatus(v) {
    if (v.reg && v.reg.connected) return "active";
    if (v.conn && v.conn.state === "active") return "active";
    if (v.access && v.access.status) return v.access.status;
    if (v.reg) return "disconnected";
    return "waiting_registration";
  }

  function tpConnected(v) {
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
      case "unknown": return "对账与 unknown";
      case "takeover": return "接管";
      case "estop": return "急停控制";
      case "situation":
      case "memory": return "态势与记忆";
      case "audit": return "审计与证据";
      default: return ev || "审校";
    }
  }

  function auditToFeed(r, source) {
    const ev = r.event_type || "audit";
    const dec = r.decision || "";
    const taskId = r.task_id || "";
    let kind = "审计";
    let from = "星核运行时";
    let to = "审计与证据";
    let tone = "";
    let nodes = ["audit-evidence"];
    if (ev === "command") { kind = "命令"; from = "星核编排"; to = "触点执行"; tone = "info"; nodes = ["orchestration", "command-receipt"]; }
    else if (ev === "receipt") { kind = "回执"; from = "触点回执"; to = "星核验签"; tone = "warn"; nodes = ["command-receipt"]; }
    else if (ev === "reconcile") { kind = "对账"; from = "对账轮询"; to = "回执/unknown"; tone = "violet"; nodes = ["reconcile-unknown"]; }
    else if (ev === "takeover") { kind = "接管"; from = "人工接管"; to = "任务编排"; tone = "violet"; nodes = ["orchestration", "reconcile-unknown"]; }
    else if (ev === "estop") { kind = "急停"; from = "急停控制"; to = "全局阻断"; tone = "danger"; nodes = ["orchestration", "events-funnel"]; }
    else if (ev === "approval") { kind = "审批"; from = "审批门槛"; to = "任务编排"; tone = "warn"; nodes = ["approval", "orchestration"]; }
    else if (ev === "intent" || ev === "assembly") { kind = "任务"; from = "任务受理"; to = "编排/规划"; tone = "info"; nodes = ["orchestration"]; }
    else if (ev === "admin") { kind = "管理"; from = "控制面/网关"; to = "审计与证据"; nodes = ["storage-runtime", "audit-evidence"]; }
    else if (ev === "auth") { kind = "鉴权"; from = "北向网关"; to = "审计与证据"; nodes = ["storage-runtime", "audit-evidence"]; }
    else if (ev === "funnel") { kind = "漏斗"; from = "事件漏斗"; to = "任务触发"; tone = "info"; }
    const ref = taskId || r.touchpoint_id || r.audit_id || "—";
    let link = { view: "module", param: "audit-evidence", auditId: r.audit_id || "" };
    if (taskId) link = { view: "timeline", param: taskId };
    else if (r.touchpoint_id) link = { view: "touchpoint", param: r.touchpoint_id };
    return {
      id: (source === "ws" ? "ws-audit-" : "hist-") + (r.audit_id || Math.random().toString(36).slice(2)),
      ts: r.timestamp_ms || Date.now(),
      kind,
      type: ev,
      ref,
      from,
      to,
      status: ev + (dec ? " / " + dec : ""),
      tone,
      source: source || "hist",
      taskId,
      auditId: r.audit_id || "",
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
        type: ev.event_type || "event",
        ref: (ev.entity_id ? ev.entity_id + " · " : "") + "seq " + (ev.seq !== undefined ? ev.seq : "—"),
        from: (ev.source || "—") + " → " + (ev.touchpoint_id || "—"),
        to: "星核 · 事件日志 → 漏斗",
        status: (ev.priority || "—") + " · " + (ev.sensitivity || "—") + (ev.trimmed ? " · 已裁剪" : ""),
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
    return merged.slice(0, 24);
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
        ts: now, kind: "漏斗", type: "funnel." + name, ref: name,
        from: "事件漏斗", to: "触发 / 阻断", status: name + "=" + val + (delta ? " (" + (delta > 0 ? "+" : "") + delta + ")" : ""),
        tone: "info", link: { view: "module", param: "events-funnel" }, nodes: ["events-funnel"]
      };
    } else if (topic === "tasks") {
      const taskId = d.task_id || "—";
      const st = d.state || d.status || "updated";
      const taken = Boolean(d.taken_over || d.takeover_paused);
      const steps = Array.isArray(d.steps) ? d.steps : [];
      const reconciling = steps.some((s) => s.status === "reconciling" || s.status === "unknown") || Boolean(d.taken_over);
      let to = "执行 / 步骤";
      let tone = "info";
      let node = "orchestration";
      if (st === "waiting_approval") { to = "审批"; tone = "warn"; node = "approval"; }
      else if (taken || st === "reconciling" || reconciling) { to = "对账 / 人工接管"; tone = "violet"; node = "reconcile-unknown"; }
      else if (["succeeded", "failed", "canceled", "rejected"].includes(st)) { to = "回执 / 审计"; tone = statusTone(st); node = "audit-evidence"; }
      item = {
        ts: now, kind: "任务", type: taskId, ref: taskId,
        from: "任务编排", to, status: st + (taken ? " · 接管冻结" : ""),
        tone: tone || "", link: { view: "timeline", param: taskId }, taskId,
        nodes: ["orchestration", node]
      };
    } else if (topic === "approvals") {
      const id = d.approval_id || "—";
      const st = d.status || "updated";
      item = {
        ts: now, kind: "审批", type: id, ref: (d.task_id || "—") + " / " + id,
        from: "审批门槛", to: "任务编排", status: (d.tool_name || "approval") + " · " + st,
        tone: st === "approved" ? "ok" : st === "rejected" ? "danger" : "warn",
        link: { view: "todo", param: "approval:" + id }, taskId: d.task_id || "",
        nodes: ["approval", "orchestration"]
      };
    } else if (topic === "audit") {
      item = auditToFeed(Object.assign({ timestamp_ms: now }, d), "ws");
    } else if (topic === "situation") {
      item = {
        ts: now, kind: "态势", type: "situation." + (d.revision || "update"), ref: "revision " + (d.revision || "—"),
        from: "事件 / 漏斗", to: "态势与记忆", status: "态势已更新", tone: "violet",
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
    pushFeed({
      ts: Date.now(), kind: type.startsWith("approval") ? "审批" : (type.startsWith("task") ? "任务" : "通知"),
      type, ref: p.task_id || p.approval_id || p.notice_id || "—",
      from: "北向会话", to: "控制台订阅", status: (p.title || p.status || type), tone: "info",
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
    if (state.token && state.route.view === "map" && !isTyping()) {
      renderApp();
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
      title = id ? "触点 · " + id : "触点详情";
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
      estopBtn.title = readOnly() ? "auditor 只读视图不含急停" : "打开急停控制（全局 / 域 / 触点 / 任务）";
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
    const chipSub = $("runtime-chip-sub");
    if (chipSub) {
      const sid = state.sessionId ? state.sessionId.slice(0, 12) : "session";
      chipSub.textContent = sid + " · 急停 " + state.estop.length + " · 接管 " + state.takeovers.length;
    }
    const note = $("console-mode-note");
    if (note) {
      if (readOnly()) {
        note.className = "side-note readonly";
        note.textContent = "auditor 只读视图：无审批、急停、接管、unknown 处置、取消任务等写入口；查询由服务端裁剪。";
      } else {
        note.className = "side-note";
        note.textContent = "运行时控制台：全部动作经北向 REST / WSS，并写入审计链。全局急停对所有非审计身份开放（安全优先）。";
      }
    }
    const hint = $("session-hint");
    if (hint) {
      clearNode(hint);
      if (state.sessionId) {
        hint.appendChild(e("i", null));
        hint.appendChild(e("b", null, "会话 "));
        hint.appendChild(e("span", { class: "mono" }, state.sessionId.slice(0, 18)));
      }
    }
    const homeBtn = $("map-home-btn");
    if (homeBtn) homeBtn.hidden = state.route.view === "map";
    const cr = crumbForRoute();
    const titleEl = $("view-title");
    if (titleEl) titleEl.textContent = cr.title;
    const crumbEl = $("crumb");
    if (crumbEl) {
      appendChildren(crumbEl, document.createTextNode("运行控制台 / "), e("b", null, cr.layer));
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
      left.appendChild(e("span", null, state.estop.map((r) => "[" + r.scope + (r.target ? ":" + r.target : "") + "] " + (r.reason || "")).join("；") + " — 自动执行与主动触发已阻断"));
    }
    if (state.takeovers.length > 0) {
      left.appendChild(chip("手动接管中 " + state.takeovers.length, "violet"));
      left.appendChild(e("span", null, state.takeovers.map((r) => "[" + r.scope + ":" + r.target + "]").join("；") + " — 自动执行与主动触发已暂停"));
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
        tpWrap.appendChild(e("div", { class: "tiny muted" }, "暂无触点（等待注册）"));
      } else {
        for (const v of list) {
          const st = tpStatus(v);
          const dot = st === "active" ? "ok" : st === "rejected" ? "danger" : "warn";
          const label = v.reg && v.reg.touchpoint_id ? v.reg.touchpoint_id : v.id;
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
        }, e("span", { class: "nav-dot info" }), e("span", { class: "nl-text" }, m.name)));
      }
    }
    const manWrap = $("nav-manage");
    if (manWrap) {
      clearNode(manWrap);
      for (const m of MANAGE_PAGES) {
        manWrap.appendChild(e("button", {
          type: "button", class: "nav-link", title: m.desc, dataset: { route: "manage", param: m.id }
        }, e("span", { class: "nav-dot info" }), e("span", { class: "nl-text" }, m.name)));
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

  function renderMap() {
    const pipeline = state.pipeline || {};
    const funnel = pipeline.funnel || {};
    const connections = pipeline.connections || [];
    const stats = pipeline.stats || {};
    const tasks = state.tasks || [];
    const nonTerminal = tasks.filter((t) => !["succeeded", "failed", "canceled", "rejected"].includes(t.status));
    const running = tasks.filter((t) => ["running", "planning", "received", "reconciling", "canceling"].includes(t.status));
    const waitingApproval = tasks.filter((t) => t.status === "waiting_approval");
    const waitingBudget = tasks.filter((t) => t.status === "waiting_budget");
    const pendingApprovals = (state.approvals || []).filter((a) => effectiveApprovalStatus(a) === "pending");
    const approvedApprovals = (state.approvals || []).filter((a) => a.status === "approved");
    const receipts = state.receipts || [];
    const failedReceipts = receipts.filter((r) => ["failed", "denied"].includes(r.outcome) || ["denied"].includes(r.decision));
    const verifiedReceipts = receipts.filter((r) => r.signature_valid === true || r.signature_status === "verified");
    const reconciling = tasks.filter((t) => (t.steps || []).some((st) => st.status === "reconciling") || t.status === "reconciling" || t.taken_over || t.takeover_paused);
    const unknownPending = pendingUnknowns().length;
    const unknownResolved = state.unknown.filter((u) => u.status !== "pending_manual_reconciliation").length;
    const tpViews = touchpointViews();
    const auditRecs = state.audit.records || [];
    const chain = state.audit.chain || {};
    const sitDetail = state.situationDetail || {};
    const latestSeq = pipeline.latest_seq || state.latestSeq || 0;
    const consumerCount = Object.keys(pipeline.consumers || {}).length;
    const loaded = Boolean(state.loaded);
    const meaningfulLive = state.wsFeed.filter((it) => !it.noise);
    const recentLive = meaningfulLive.filter((it) => it.ts && (Date.now() - it.ts) <= 300000);
    const silent = loaded && recentLive.length === 0;
    const sit = sitDetail || {};
    const sitCounts = sit.counts || {};
    const sysList = sit.systems || [];
    const sysCount = sysList.length || sitCounts.systems || 0;
    const entCount = (sit.entities || []).length || sitCounts.entities || 0;
    const anomCount = (sit.anomalies || []).length || sitCounts.anomalies || 0;
    const healthyCount = sysList.filter((x) => x && (x.health === "healthy" || x.health === "ok")).length;
    const staleCount = sit.stale_count !== undefined ? sit.stale_count : (sitCounts.stale !== undefined ? sitCounts.stale : 0);
    const trimmedCount = sit.trimmed_count !== undefined ? sit.trimmed_count : (sitCounts.trimmed !== undefined ? sitCounts.trimmed : 0);
    const tpConnectedCount = tpViews.filter((v) => tpConnected(v)).length;
    const tpActiveCount = tpViews.filter((v) => tpStatus(v) === "active").length;
    const maxLag = connections.length ? Math.max(...connections.map((c) => Number(c.lag_ms || 0))) : null;
    const backlog = pipeline.consumer_backlog !== undefined ? pipeline.consumer_backlog : (pipeline.backlog !== undefined ? pipeline.backlog : 0);
    const sortedEvents = (state.events || []).slice().sort((a, b) => (b.occurred_at_ms || b.received_at_ms || 0) - (a.occurred_at_ms || a.received_at_ms || 0));
    const latestEvent = sortedEvents[0] || null;
    const latestEventTs = latestEvent ? (latestEvent.occurred_at_ms || latestEvent.received_at_ms || 0) : 0;
    const meaningfulAudit = (state.audit.records || []).filter((r) => r.event_type !== "degradation").slice().sort((a, b) => (b.timestamp_ms || 0) - (a.timestamp_ms || 0));
    const latestAudit = meaningfulAudit[0] || null;
    const latestAuditTs = latestAudit ? (latestAudit.timestamp_ms || 0) : 0;
    const dropCount = Number(funnel.dropped_no_rule_match || 0) + Number(funnel.dropped_threshold_not_met || 0) + Number(funnel.dropped_storm_suppression || 0);
    const blockCount = Number(funnel.estop_blocked || 0) + Number(funnel.takeover_blocked || 0);
    const items = feedItems();

    const live = e("span", { class: "map-live" + (state.wsConnected ? (silent ? " silent" : "") : " off") },
      e("i", null), state.wsConnected ? (silent ? "WSS 实时事件流 · 静默" : "WSS 实时事件流") : "WSS 重连中 · 轮询快照");
    const hud = e("div", { class: "map-hud" },
      e("div", { class: "map-hud-left" },
        e("span", { class: "map-kicker" }, "L1 · 总图大屏"),
        e("span", { class: "map-title" }, "运行时事件流 · 从哪到哪"),
        live,
        state.wsConnected && silent ? chip("实时流静默中，最近事件 ↓", "warn", "sm") : null,
        !loaded ? chip("快照加载中…", "outline", "sm") : null,
        e("span", { class: "chip sm outline", id: "map-ws-count" }, "WSS 推送 " + state.wsPushCount + " 条")
      ),
      e("div", { class: "map-hud-right" },
        e("span", { class: "map-hpill" }, e("i", null), "模式 " + (pipeline.transport_mode || "—")),
        e("span", { class: "map-hpill" }, e("i", null), "信用 " + (pipeline.credit !== undefined ? pipeline.credit : "—") + " · backlog " + (pipeline.backlog !== undefined ? pipeline.backlog : "—")),
        state.estop.length
          ? e("span", { class: "map-hpill danger" }, e("i", null), "急停生效 " + state.estop.length)
          : e("span", { class: "map-hpill" }, e("i", null), "无急停"),
        state.takeovers.length
          ? e("span", { class: "map-hpill warn" }, e("i", null), "接管 " + state.takeovers.length)
          : null,
        routeButton("存储与注册表 →", "module", "storage-runtime", { sm: true })
      )
    );

    const flowbar = e("div", { class: "flowbar" + (state.wsConnected ? "" : " paused") + (silent ? " silent" : "") },
      e("div", { class: "flow-track" }),
      e("div", { class: "flow-dots" },
        e("span", { class: "flow-dot" }), e("span", { class: "flow-dot d2" }),
        e("span", { class: "flow-dot d3" }), e("span", { class: "flow-dot d4" })
      ),
      e("span", { class: "flowbar-label" }, "事件 → 触点 → 漏斗 → 任务 → 审批 → 命令 → 回执 → 对账 → 审计" + (silent ? " · 静默快照" : ""))
    );
    const silentBanner = e("div", { class: "map-silent" + (silent ? "" : " hidden") },
      chip(silent ? "实时流静默中" : "WSS 实时推送中", silent ? "warn" : "ok", "sm"),
      e("span", null, silent
        ? "当前无新 WSS 事件；以下保留态势快照、触点连接、漏斗状态与最近事件/审计回放（最近事件 " + (latestEventTs ? fmtClock(latestEventTs) : "—") + "）↓"
        : "WSS 推送实时更新中；最近事件与审计回放持续保留 ↓")
    );
    const snapCard = (title, value, sub, right) => e("div", { class: "snap-card" },
      e("div", { class: "snap-top" }, e("span", { class: "snap-k" }, title), right || null),
      e("div", { class: "snap-v" }, value),
      e("div", { class: "snap-s" }, sub)
    );
    const snapshotStrip = e("div", { class: "map-snapshot", id: "map-snapshot" },
      snapCard("态势快照", loaded ? "系统 " + sysCount + " / 实体 " + entCount : "加载中…", loaded ? "健康 " + healthyCount + "/" + sysCount + " · 异常 " + anomCount + " · 陈旧 " + staleCount + " · 裁剪 " + trimmedCount + " · rev " + (sit.revision !== undefined ? sit.revision : "—") : "读取 /hub/v1/situation", routeButton("态势 →", "module", "situation-memory", { sm: true })),
      snapCard("触点连接", loaded ? "在线 " + tpConnectedCount + " / " + tpViews.length : "加载中…", loaded ? "active " + tpActiveCount + " · lag " + (maxLag !== null ? maxLag + "ms" : "—") + " · 信用 " + (pipeline.credit !== undefined ? pipeline.credit : "—") + " · backlog " + backlog : "读取 /hub/v1/registry", tpViews.length ? routeButton("触点 →", "touchpoint", tpViews[0].id, { sm: true }) : null),
      snapCard("漏斗状态", loaded ? "seq " + latestSeq : "加载中…", loaded ? "L1 " + (funnel.l1_passed || 0) + "/" + (funnel.l1_entered || 0) + " · 触发 " + (funnel.triggered || 0) + " · 阻断 " + blockCount + " · 丢弃 " + dropCount : "读取 /hub/v1/pipeline", routeButton("漏斗 →", "module", "events-funnel", { sm: true })),
      snapCard("最近事件回放", loaded ? (latestEvent ? fmtClock(latestEventTs) + " · " + (latestEvent.event_type || "event") : "暂无历史事件") : "加载中…", loaded ? "审计 " + (latestAudit ? fmtClock(latestAuditTs) + " · " + latestAudit.event_type + "/" + (latestAudit.decision || "—") : "—") + " · 回放 " + items.length + " 条" : "读取 /hub/v1/events 与 /hub/v1/audit", e("button", { type: "button", class: "btn sm ghost", id: "map-jump-feed", onClick: () => { const t = $("map-feed-table"); if (t) t.scrollIntoView({ behavior: "smooth", block: "start" }); } }, "最近事件 ↓"))
    );

    const sourceMap = {};
    for (const v of tpViews) {
      const sources = (v.reg && Array.isArray(v.reg.event_sources)) ? v.reg.event_sources : [];
      for (const s of sources) {
        if (!sourceMap[s]) sourceMap[s] = { source: s, tpId: v.id };
      }
    }
    if (!Object.keys(sourceMap).length) sourceMap["northbound"] = { source: "northbound", tpId: tpViews.length ? tpViews[0].id : "" };
    const sysNodes = Object.values(sourceMap).map((item) => e("button", {
      type: "button", class: "map-node sys", dataset: { mapNode: "sys:" + item.source, route: item.tpId ? "touchpoint" : "module", param: item.tpId || "events-funnel" },
      title: "系统边界事件源 " + item.source
    },
      e("div", { class: "mn-k" }, "SYSTEM · " + item.source, e("span", { class: "map-chip ok" }, item.tpId ? "已接入" : "northbound")),
      e("div", { class: "mn-title" }, item.source === "northbound" ? "北向意图接入" : "系统事件源"),
      e("div", { class: "mn-val" }, latestSeq, e("small", null, "seq")),
      e("div", { class: "mn-line" }, "触点 ", e("b", null, item.tpId || "—")),
      e("div", { class: "mn-line" }, "最近推送 ", e("b", null, fmtClock(state.wsLastPushAt)))
    ));

    const tpNodes = tpViews.length ? tpViews.map((v) => {
      const st = tpStatus(v);
      const conn = v.conn || {};
      const reg = v.reg || {};
      const access = v.access || {};
      const tools = reg.tools || [];
      const skills = reg.skills || [];
      return e("button", {
        type: "button", class: "map-node tp", dataset: { mapNode: "tp:" + v.id, route: "touchpoint", param: v.id },
        title: "触点 " + v.id + " · 进入单触点详情"
      },
        e("div", { class: "mn-k" }, "TOUCHPOINT · 触点", e("span", { class: "map-chip " + (st === "active" ? "ok" : st === "rejected" ? "danger" : "warn") }, st)),
        e("div", { class: "mn-title" }, v.id),
        e("div", { class: "mn-val" }, tools.length || access.tools_count || 0, e("small", null, "tools")),
        e("div", { class: "mn-line" }, "skills ", e("b", null, skills.length || access.skills_count || 0), " · 事件源 ", e("b", null, (reg.event_sources || []).length)),
        e("div", { class: "mn-line" }, "lag ", e("b", null, (conn.lag_ms !== undefined ? conn.lag_ms + "ms" : "—")), " · credit ", e("b", null, conn.credits_remaining !== undefined ? conn.credits_remaining : "—")),
        e("div", { class: "mn-chips" },
          e("span", { class: "map-chip " + (tpConnected(v) ? "ok" : "warn") }, tpConnected(v) ? "connected" : "offline"),
          e("span", { class: "map-chip info" }, "manifest " + shortHash(reg.manifest_version || access.manifest_version || "—")),
          access.whitelisted ? e("span", { class: "map-chip ok" }, "白名单") : null,
          access.last_reject_reason ? e("span", { class: "map-chip danger" }, "曾拒绝") : null
        )
      );
    }) : [e("div", { class: "card" }, emptyBox("暂无已注册触点，等待触点接入"))];

    const chainDefs = [
      { id: "events-funnel", k: "01 · 事件", title: "事件与漏斗", val: latestSeq, unit: "seq", l1: "L1 " + (funnel.l1_passed || 0) + "/" + (funnel.l1_entered || 0), l2: "积压 " + (pipeline.consumer_backlog || 0) + " · 消费 " + consumerCount },
      { id: "orchestration", k: "02 · 编排", title: "任务与编排", val: nonTerminal.length, unit: "在途", l1: "待审批 " + pendingApprovals.length, l2: "预算暂停 " + waitingBudget.length },
      { id: "approval", k: "03 · 审批", title: "审批", val: pendingApprovals.length, unit: "待批", l1: "已批准 " + approvedApprovals.length, l2: "双人门槛须互异非请求人" },
      { id: "command-receipt", k: "04 · 命令回执", title: "命令与回执", val: verifiedReceipts.length + "/" + receipts.length, unit: "验签", l1: "失败 " + failedReceipts.length + " · 幂等 " + receipts.filter((r) => r.idempotency_hit).length, l2: "PEP 复核 + 摘要绑定" },
      { id: "reconcile-unknown", k: "05 · 对账", title: "对账 unknown", val: unknownPending, unit: "待处置", l1: "对账/接管 " + reconciling.length + (state.takeovers.length ? " · 接管 " + state.takeovers.length : ""), l2: "已处置 " + unknownResolved + " · 接管冻结对账" }
    ];
    const chainNodes = chainDefs.map((c) => e("button", {
      type: "button", class: "map-node chain", dataset: { mapNode: c.id, route: "module", param: c.id }, title: c.title + " · 打开模块"
    },
      e("div", { class: "mn-k" }, c.k),
      e("div", { class: "mn-title" }, c.title),
      e("div", { class: "mn-val" }, c.val, e("small", null, c.unit)),
      e("div", { class: "mn-line" }, c.l1),
      e("div", { class: "mn-line" }, c.l2)
    ));

    const supportNodes = [
      e("button", { type: "button", class: "map-node sat", dataset: { mapNode: "situation-memory", route: "module", param: "situation-memory" }, title: "态势与记忆 · 打开模块" },
        e("div", { class: "mn-k" }, "SITUATION · 态势", e("span", { class: "map-chip ok" }, "rev " + (sitDetail.revision || "—"))),
        e("div", { class: "mn-title" }, "态势与记忆"),
        e("div", { class: "mn-line" }, "系统 ", e("b", null, (sitDetail.systems || []).length), " · 实体 ", e("b", null, (sitDetail.entities || []).length), " · 异常 ", e("b", null, (sitDetail.anomalies || []).length)),
        e("div", { class: "mn-line" }, "裁剪 ", e("b", null, sitDetail.trimmed_count || 0), " · 记忆 ", e("b", null, state.memories.length))
      ),
      e("button", { type: "button", class: "map-node sat", dataset: { mapNode: "storage-runtime", route: "module", param: "storage-runtime" }, title: "存储与注册表 · 打开模块" },
        e("div", { class: "mn-k" }, "STORAGE · 存储", e("span", { class: "map-chip ok" }, pipeline.cold_start ? "cold" : "ready")),
        e("div", { class: "mn-title" }, "存储与注册表"),
        e("div", { class: "mn-line" }, "连接 ", e("b", null, connections.length), " · 信用 ", e("b", null, pipeline.credit !== undefined ? pipeline.credit : "—")),
        e("div", { class: "mn-line" }, "拒绝 ", e("b", null, (stats.register_rejected || 0) + (stats.hello_rejected || 0)), " · 吊销 ", e("b", null, pipeline.revoked_certs || 0))
      ),
      e("button", { type: "button", class: "map-node sat", dataset: { mapNode: "audit-evidence", route: "module", param: "audit-evidence" }, title: "审计与证据 · 打开模块" },
        e("div", { class: "mn-k" }, "AUDIT · 审计", e("span", { class: "map-chip " + (chain.valid === false ? "danger" : "ok") }, chain.valid === false ? "invalid" : "valid")),
        e("div", { class: "mn-title" }, "审计与证据"),
        e("div", { class: "mn-line" }, "哈希链 ", e("b", null, (chain.count || auditRecs.length) + " 条 · broken " + (chain.broken_seq || 0))),
        e("div", { class: "mn-line" }, "回执 ", e("b", null, receipts.length), " · unknown 待处置 ", e("b", null, unknownPending))
      )
    ];

    const core = e("div", { class: "map-core" },
      e("div", { class: "map-core-head" },
        e("div", { class: "map-core-title" }, "星核 CORE", e("small", null, "hub.v1 · " + (pipeline.transport_mode || "runtime") + " · " + (pipeline.identity_provider || "idp"))),
        e("div", { class: "row wrap" },
          chip("在途 " + nonTerminal.length, "info", "sm"),
          chip("待审批 " + pendingApprovals.length, "warn", "sm"),
          chip("对账中 " + reconciling.length, "violet", "sm")
        )
      ),
      e("div", { class: "map-chain" }, chainNodes),
      e("div", { class: "map-support" }, supportNodes)
    );

    const mapGrid = e("div", { class: "map-grid" },
      e("div", { class: "map-col" }, e("div", { class: "map-col-title" }, "系统边界 · 事件源"), ...sysNodes),
      e("div", { class: "map-col" }, e("div", { class: "map-col-title" }, "触点 · L2 单点详情入口"), ...tpNodes),
      core
    );

    const feedRows = items.length ? items.map((it) => {
      const linkBtn = actionButton("打开 →", "open-feed", {
        view: it.link && it.link.view ? it.link.view : "map",
        param: it.link && it.link.param ? it.link.param : "",
        auditId: it.link && it.link.auditId ? it.link.auditId : "",
        auditFocus: it.link && it.link.auditId ? it.link.auditId : ""
      }, { sm: true, cls: "ghost" });
      const srcKind = it.source === "ws" ? "ws" : (it.source === "event" ? "event" : "hist");
      const srcLabel = it.source === "ws" ? "WSS 实时" : (it.source === "event" ? "事件回放" : "审计回放");
      return e("tr", {
        class: "clickable", dataset: { feedRow: it.id, feedSource: srcKind },
        onClick: () => {
          const link = it.link || { view: "map", param: "" };
          if (link.view === "module" && link.param === "audit-evidence" && link.auditId) state.auditFocus = link.auditId;
          go(link.view || "map", link.param || "");
        }
      },
        e("td", { class: "mono tiny" }, fmtClock(it.ts)),
        e("td", null, e("div", { class: "row wrap" },
          e("span", { class: "feed-src" + (srcKind === "ws" ? "" : srcKind === "event" ? " event" : " hist") }, srcLabel),
          chip(it.kind, it.tone || "", "sm")
        )),
        e("td", { class: "mono tiny break" }, it.ref || "—"),
        e("td", null, e("div", { class: "map-route-cell" }, e("span", { class: "from" }, it.from || "—"), e("span", { class: "arrow" }, "→"), e("span", { class: "to" }, it.to || "—"))),
        e("td", null, e("div", { class: "row wrap" }, chip(it.status || "—", it.tone || "", "sm"), e("span", { class: "mono tiny muted" }, it.type || ""))),
        e("td", null, linkBtn)
      );
    }) : [e("tr", null, e("td", { colspan: 6 }, e("div", { class: "empty" }, silent ? "实时流静默中 · 暂无事件/审计回放；静默快照已展示态势、触点与漏斗状态" : "暂无事件流记录；WSS 推送到达后将实时显示“从哪到哪”")))];

    const feedCard = e("div", { class: "card map-feed", id: "map-feed-card" },
      e("div", { class: "map-feed-head" },
        e("div", { class: "card-title" }, "最近事件 · 从哪到哪", e("span", { class: "card-sub" }, silent ? "实时流静默中 · 以下为最近事件与审计回放（最近事件 " + (latestEventTs ? fmtClock(latestEventTs) : "—") + "）· 点击行跳转" : "实时 WSS 推送优先，历史由事件日志与审计回放补足 · 点击行跳转")),
        e("div", { class: "row wrap" },
          silent ? chip("实时流静默中", "warn", "sm") : chip("WSS 实时", "ok", "sm"),
          chip("事件", "info", "sm"), chip("审批", "warn", "sm"), chip("命令/回执", "accent", "sm"), chip("对账/接管", "violet", "sm"),
          e("span", { class: "tiny muted" }, "live " + meaningfulLive.length + " / " + items.length)
        )
      ),
      e("div", { class: "table-wrap" },
        e("table", { class: "table compact", id: "map-feed-table" },
          e("thead", null, e("tr", null, ["时间", "类型 / 来源", "对象 ref", "从 → 到", "状态", "入口"].map((h) => e("th", null, h)))),
          e("tbody", { id: "map-feed-body" }, feedRows)
        )
      )
    );

    return e("div", { class: "map-screen", dataset: { mapScreen: "1" } }, e("div", { class: "map-board" }, hud, flowbar, silentBanner, snapshotStrip, mapGrid), feedCard);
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
      return e("div", null,
        viewHead("待我处理 · 决策简报", "以任务为基本单位 · 六问决策简报 · 待审批 / unknown 处置 / 接管 / 预算暂停", [chip("待处理 0", "ok")]),
        card("当前没有待处理事项", null, e("div", { class: "empty" }, "待审批、unknown 待处置或活动接管出现后会自动进入本队列。"))
      );
    }
    const queueButtons = items.map((it) => e("button", {
      type: "button", class: "queue-item" + (it.key === selectedKey ? " active" : ""),
      dataset: { route: "todo", param: it.key }
    },
      e("div", { class: "q-top" }, e("span", { class: "q-title" }, it.title), chip(it.meta && typeof it.meta === "string" ? it.meta : it.type, it.tone, "sm")),
      e("div", { class: "q-sub" }, it.sub || "—"),
      e("div", { class: "q-meta" }, e("span", null, it.taskId || "—"), typeof it.meta === "object" && it.meta ? it.meta : e("span", null, it.type))
    ));
    const queuePanel = e("div", { class: "queue-panel" },
      e("div", { class: "card queue-card" },
        e("div", { class: "queue-head" },
          e("div", { class: "queue-title" }, "待我处理", chip(String(items.length), "neutral", "sm")),
          e("span", { class: "tiny muted" }, "以任务为单元")
        ),
        ...queueButtons
      ),
      e("div", { class: "queue-legend" },
        e("div", { class: "legend-title" }, "决策简报 · 六问"),
        ["这个任务是什么", "为什么需要我", "要我做什么", "影响范围与是否不可逆", "依据与证据", "不处理会怎样"].map((t, i) => e("div", { class: "legend-item" }, e("span", { class: "legend-num" }, "0" + (i + 1)), e("span", null, t)))
      )
    );
    const brief = renderBrief(selected);
    return e("div", null,
      viewHead("待我处理 · 决策简报", "以任务为基本单位 · 队列中的每一项都可核对依据、影响与不处理的后果", [chip("待处理 " + items.length, items.length ? "warn" : "ok")]),
      e("div", { class: "todo-layout" }, queuePanel, brief)
    );
  }

  function renderBrief(item) {
    const task = item.taskId ? taskById(item.taskId) : null;
    const isApproval = item.type === "approval";
    const approval = item.approval || null;
    const unknown = item.record || null;
    const takeover = item.takeover || null;
    const typeChips = {
      approval: chip("审批决策", approval && approval.trimmed ? "violet" : "warn"),
      unknown: chip("unknown 接管 + 处置", "danger"),
      takeover: chip("手动接管", "violet"),
      budget: chip("预算暂停", "warn")
    };
    const head = e("div", { class: "brief-head" },
      e("div", null,
        e("div", { class: "brief-title" }, item.title),
        e("div", { class: "brief-sub" }, (item.taskId || "—") + " · " + (item.sub || ""))
      ),
      e("div", { class: "row wrap" },
        typeChips[item.type] || chip(item.type, ""),
        item.taskId ? routeButton("任务时间线 →", "timeline", item.taskId, { sm: true }) : null,
        e("button", { type: "button", class: "btn sm", dataset: { action: "open-task-audit", taskId: item.taskId || "" } }, "审计证据")
      )
    );

    const taskCard = e("div", { class: "card" },
      e("div", { class: "q-label" }, "01 · 这个任务是什么"),
      task ? e("div", { class: "kv-grid" },
        kv("task_id", task.task_id, true),
        kv("状态", task.status),
        kv("意图", task.intent_summary || "—"),
        kv("请求人 / 部门", (task.requester || "—") + " / " + (task.dept_id || "—")),
        kv("来源 / 触发", (task.source || "—") + " / " + (task.trigger_id || "—")),
        kv("skill / 敏感度", (task.skill_ref || "—") + " / " + (task.max_sensitivity || "—")),
        kv("步骤数 / 回执数", (task.steps || []).length + " / " + ((task.receipt_ids || []).length))
      ) : e("div", { class: "note" }, "未找到任务快照（可能已不可见或被裁剪）。"),
      task && Array.isArray(task.steps) && task.steps.length ? e("div", { class: "mt8" },
        simpleTable(["step", "tool", "status", "side_effect", "reason"], task.steps.map((st) => [
          e("span", { class: "mono tiny" }, st.step_id || "—"),
          e("span", { class: "mono tiny" }, st.tool_name || "—"),
          statusBadge(st.status),
          st.side_effect ? sideEffectBadge(st.side_effect) : "—",
          e("span", { class: "tiny break" }, st.reason || st.outcome || "—")
        ]), "无可展示步骤", { compact: true })
      ) : null
    );

    const me = state.identity || {};
    const whyLines = [];
    if (isApproval) {
      whyLines.push("你的身份：" + (me.subject || "—") + " · 角色 " + (roles().join(" / ") || "无") + " · 敏感度上限 " + (me.max_sensitivity || "S0"));
      whyLines.push("审批门槛：requires " + (approval.required_approvals || 1) + " 人，已批准 " + ((approval.approvers || []).length) + " 人；请求人 " + (approval.requester || "—") + " 不可自审。");
      if (approval.trimmed) whyLines.push("敏感度 " + (approval.sensitivity || "—") + " 超出当前上限：摘要、参数、影响已裁剪；须先经审计 break-glass 揭示。");
      if (canApprover()) whyLines.push("你具备 approver 资格；最终资格与双人规则由服务端校验。");
      else if (!readOnly()) whyLines.push("当前身份无 approver 资格：可查看，但服务端会拒绝审批决定（403）。");
    } else if (item.type === "unknown") {
      whyLines.push("unknown 记录处于待人工处置状态：自动执行已停止，需 ops 给出 executed / not_executed 结论。");
      whyLines.push("终态 unknown 任务不允许单独接管；本控制台提供合并操作：接管 → 处置 unknown → 交还，逐步写审计。");
      whyLines.push("需要同时具备 ops 与 takeover 角色（如 oncall）。");
    } else if (item.type === "takeover") {
      whyLines.push("手动接管生效中：自动执行与主动触发暂停，星核只提供信息、建议与操作单。");
      whyLines.push("需要 takeover 角色交还控制权；交还写 takeover 审计并恢复工作流。");
    } else if (item.type === "budget") {
      whyLines.push("任务预算超限进入 waiting_budget；本页只读展示，延期/终止由预算审批或运维流程处理。");
    }
    if (readOnly()) whyLines.push("当前身份为 auditor 只读角色：本页无任何写操作入口。");
    const whyCard = e("div", { class: "card" },
      e("div", { class: "q-label" }, "02 · 为什么需要我"),
      e("div", { class: "stack" }, whyLines.map((l) => e("div", { class: "note" }, "· " + l)))
    );

    const actionChildren = [];
    if (isApproval) actionChildren.push(renderApprovalActions(approval));
    if (item.type === "unknown") actionChildren.push(renderUnknownActions(unknown, false));
    if (takeover) {
      actionChildren.push(e("div", { class: "stack" },
        e("div", { class: "note" }, "接管范围 " + takeover.scope + " · 目标 " + takeover.target + " · 接管人 " + (takeover.actor || "—")),
        readOnly() ? e("div", { class: "note" }, "auditor 只读视图不提供交还控制权入口。") :
          actionButton("交还控制权", "release-takeover", { scope: takeover.scope, target: takeover.target }, { cls: "primary", disabled: !canTakeover(), title: !canTakeover() ? "需要 takeover 角色" : "", sm: true })
      ));
    }
    if (item.type === "budget") {
      actionChildren.push(e("div", { class: "note" }, "预算暂停只读展示；如需延期，由具备权限的运维/审批流程处理。可前往时间线查看预算与步骤明细。"));
    }
    if (item.taskId && item.taskId !== "") {
      actionChildren.push(renderTaskActionStrip(task, item));
    }
    const actionCard = e("div", { class: "card span2" },
      e("div", { class: "q-label" }, "03 · 要我做什么"),
      e("div", { class: "stack" }, actionChildren)
    );

    const impactCard = e("div", { class: "card" },
      e("div", { class: "q-label" }, "04 · 影响范围与是否不可逆"),
      e("div", { class: "stack" },
        e("div", { class: "row wrap" },
          isApproval ? riskBadge(approval.risk, approval.side_effect) : null,
          isApproval ? chip("回滚 " + (approval.rollback || "—"), "outline", "sm") : null,
          task ? sideEffectBadge((task.steps || [])[0] && (task.steps || [])[0].side_effect) : null,
          approval ? chip("敏感度 " + (approval.sensitivity || "—"), "info", "sm") : null
        ),
        e("div", { class: "kv-grid" },
          isApproval ? kv("tool_name", approval.tool_name || "—", true) : null,
          isApproval ? kv("touchpoint", approval.touchpoint_id || "—", true) : null,
          isApproval ? kv("required_approvals", String(approval.required_approvals || 1)) : null,
          isApproval ? kv("已批准", (approval.approvers || []).join(", ") || "—") : null,
          task ? kv("预期影响", approval && approval.trimmed ? "已裁剪（需 break-glass）" : ((task.steps || []).map((s) => s.expected_impact).filter(Boolean).join("；") || "—")) : null,
          task ? kv("接管标记", task.taken_over ? "taken_over · " + (task.taken_over_by || "") : (task.takeover_active ? "takeover_active" : "—")) : null
        ),
        isApproval && approval.trimmed ? e("div", { class: "alert warn" }, "敏感审批：摘要 / 影响 / 参数摘要 / 幂等键已由服务端裁剪，未揭示前不显示。") : null
      )
    );

    const evidenceChildren = [];
    if (isApproval) {
      const reveal = validReveal(approval.approval_id);
      evidenceChildren.push(e("div", { class: "evidence-list" },
        e("div", { class: "evidence-row" }, e("span", { class: "ek" }, "approval_id"), e("span", { class: "ev mono" }, approval.approval_id)),
        e("div", { class: "evidence-row" }, e("span", { class: "ek" }, "args_digest"), e("span", { class: "ev mono" }, reveal ? reveal.args_digest : (approval.trimmed ? "已裁剪 · 需 break-glass" : (approval.args_digest || "—")))),
        e("div", { class: "evidence-row" }, e("span", { class: "ek" }, "idempotency_key"), e("span", { class: "ev mono" }, reveal ? reveal.idempotency_key : (approval.trimmed ? "已裁剪" : (approval.idempotency_key || "—")))),
        e("div", { class: "evidence-row" }, e("span", { class: "ek" }, "策略版本"), e("span", { class: "ev mono" }, approval.policy_version || "—"))
      ));
    }
    if (task) {
      evidenceChildren.push(e("div", { class: "evidence-list" },
        e("div", { class: "evidence-row" }, e("span", { class: "ek" }, "manifest"), e("span", { class: "ev mono" }, task.manifest_id ? task.manifest_id + " · " + shortHash(task.manifest_hash) : (task.trimmed ? "已裁剪" : "—"))),
        e("div", { class: "evidence-row" }, e("span", { class: "ek" }, "receipt_ids"), e("span", { class: "ev mono" }, (task.receipt_ids || []).join(", ") || "—")),
        e("div", { class: "evidence-row" }, e("span", { class: "ek" }, "审计链"), e("span", { class: "ev mono" }, "valid=" + ((state.audit.chain || {}).valid === true ? "true" : "false") + " · count " + ((state.audit.chain || {}).count || (state.audit.records || []).length)))
      ));
      const taskAudits = auditForTask(task.task_id).slice(0, 4);
      if (taskAudits.length) {
        evidenceChildren.push(e("div", { class: "mt6" }, simpleTable(["seq", "event", "decision", "hash"], taskAudits.map((r) => [
          e("span", { class: "mono tiny" }, "#" + (r.seq || "")),
          e("span", { class: "mono tiny" }, r.event_type || ""),
          e("span", { class: "mono tiny" }, r.decision || ""),
          e("span", { class: "mono tiny" }, shortHash(r.record_hash))
        ]), "暂无审计记录", { compact: true })));
      }
    }
    if (!evidenceChildren.length) evidenceChildren.push(e("div", { class: "note" }, "暂无可用证据。"));
    const evidenceCard = e("div", { class: "card" },
      e("div", { class: "q-label" }, "05 · 依据与证据"),
      e("div", { class: "stack" }, evidenceChildren)
    );

    const consequence = [];
    if (isApproval) {
      consequence.push("审批 TTL 到期后记录变为 expired，决策返回 409；任务以 approval_timeout 失败，不会自动重试写操作。");
      consequence.push("不可逆写需要 2 名互异非请求人；需要继续时应新建任务并使用新幂等键。");
    } else if (item.type === "unknown") {
      consequence.push("不处置则任务停在 failed / manual_reconciliation_required，写操作副作用不确定，不会自动重试。");
      consequence.push("处置结论（executed / not_executed）与接管、交还都会写审计；不同结论重复处置返回 409。");
    } else if (item.type === "takeover") {
      consequence.push("不交还则任务自动执行与主动触发持续暂停；在途对账被冻结，不会转入 unknown。");
    } else if (item.type === "budget") {
      consequence.push("不处理则任务持续 waiting_budget，直到延期批准或超时终止。");
    } else {
      consequence.push("未处理事项会持续保留在队列中；服务端按 TTL 与状态机处理超时。");
    }
    const consequenceCard = e("div", { class: "card" },
      e("div", { class: "q-label" }, "06 · 不处理会怎样"),
      e("div", { class: "stack" }, consequence.map((l) => e("div", { class: "note" }, "· " + l)))
    );

    return e("div", { class: "stack" },
      e("div", { class: "card" }, head),
      e("div", { class: "brief-grid" }, taskCard, whyCard, actionCard, impactCard, evidenceCard, consequenceCard)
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
      chip("审批进度 " + done + " / " + need + " · 已批准 " + done + "/" + need, done >= need ? "ok" : "warn", "sm"),
      statusBadge(eff),
      a.trimmed && !reveal ? chip("摘要已裁剪", "violet", "sm") : null,
      a.expires_at_ms ? e("span", { class: "tiny muted" }, "剩余 ", countdown(a.expires_at_ms)) : null
    ));
    if (state.conflicts[id]) wrap.appendChild(e("div", { class: "alert error" }, state.conflicts[id]));
    if (eff !== "pending") {
      wrap.appendChild(e("div", { class: "alert warn" }, "审批当前状态为 " + eff + "，不可再决定；" + (eff === "expired" ? "TTL 已过期（服务端返回 409）。" : "状态以服务端为准。")));
      return wrap;
    }
    if (a.trimmed && !reveal) {
      wrap.appendChild(e("div", { class: "alert warn" }, "敏感度超出当前上限：摘要、影响、args_digest、幂等键已裁剪，未揭示前不提供批准/拒绝。"));
      if (canApprover()) {
        const err = state.bgError[id];
        wrap.appendChild(e("div", { class: "form-row" },
          e("div", { class: "field" },
            e("label", { class: "field-label-sm", for: "break-glass-reason" }, "break-glass 揭示原因（必填；单次、限时 60s、写审计）"),
            e("input", {
              id: "break-glass-reason", class: "input", type: "text", placeholder: "例：审批前核对参数与影响",
              value: state.bgReason[id] || "",
              onInput: (ev) => {
                state.bgReason[id] = ev.target.value;
                const b = $("break-glass-btn");
                if (b) b.disabled = busy || !ev.target.value.trim();
              }
            })
          ),
          e("div", { class: "row" },
            actionButton("经审计 break-glass 揭示", "break-glass", { approvalId: id }, { id: "break-glass-btn", cls: "primary", disabled: busy || !(state.bgReason[id] || "").trim(), title: "仅合资格审批人可揭示；每次揭示写审计并限时" })
          )
        ));
        if (err) wrap.appendChild(e("div", { class: "alert error" }, err));
      } else if (!readOnly()) {
        wrap.appendChild(e("div", { class: "note" }, "仅具备 approver 资格的身份可发起 break-glass 揭示；揭示动作与原因写入审计。"));
      }
      if (readOnly()) wrap.appendChild(e("div", { class: "note" }, "auditor 只读视图：不提供 break-glass 揭示入口。"));
      return wrap;
    }
    if (reveal) {
      wrap.appendChild(e("div", { class: "alert info" },
        "break-glass 已揭示 · 审计记录 " + reveal.audit_id + " · 有效至 " + fmtClock(reveal.expires_at_ms) + " · 剩余 ", countdown(reveal.expires_at_ms)
      ));
      wrap.appendChild(e("div", { class: "kv-grid" },
        kv("request_summary", reveal.request_summary || "—"),
        kv("impact", reveal.impact || "—"),
        kv("rollback", reveal.rollback || "—"),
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
      wrap.appendChild(e("div", { class: "note" }, "当前身份无 approver 资格，服务端将拒绝审批决定（403）。"));
      return wrap;
    }
    if (isRequester) {
      wrap.appendChild(e("div", { class: "note" }, "请求人不可审批本任务；双人审批需互异非请求人。"));
      return wrap;
    }
    if (alreadyMine) {
      wrap.appendChild(e("div", { class: "note" }, "你已批准该审批（已记录在 approvers 中），无需重复决定。"));
      return wrap;
    }
    if (done >= need) {
      wrap.appendChild(e("div", { class: "note" }, "审批人数已满足门槛，等待工作流推进。"));
      return wrap;
    }
    const argsDigest = reveal ? reveal.args_digest : a.args_digest;
    if (!argsDigest) {
      wrap.appendChild(e("div", { class: "alert warn" }, "缺少 args_digest：须先完成 break-glass 揭示后才能提交决定。"));
      return wrap;
    }
    const comment = state.comments[id] || "";
    const rejectBtn = actionButton("拒绝（必须填理由）", "reject", { approvalId: id }, { cls: "danger", disabled: busy || !comment.trim(), sm: true });
    wrap.appendChild(e("div", { class: "field" },
      e("label", { class: "field-label-sm", for: "approval-comment" }, "审批意见 / 拒绝理由（拒绝必填）"),
      e("input", {
        id: "approval-comment", class: "input wide comment", type: "text", placeholder: "填写审批意见或拒绝理由",
        value: comment,
        onInput: (ev) => {
          state.comments[id] = ev.target.value;
          rejectBtn.disabled = busy || !ev.target.value.trim();
        }
      })
    ));
    wrap.appendChild(e("div", { class: "row wrap" },
      actionButton("批准", "approve", { approvalId: id }, { cls: "primary", disabled: busy, sm: true }),
      rejectBtn,
      e("span", { class: "tiny muted" }, "绑定 approval_id + args_digest；双人审批已由服务端校验")
    ));
    return wrap;
  }

  function renderReadonlyResult(taskId) {
    const res = state.readonlyResult[taskId];
    const err = state.readonlyError[taskId];
    const nodes = [];
    if (err) nodes.push(e("div", { class: "alert error" }, err));
    if (res) {
      nodes.push(e("div", { class: "alert ok" },
        "只读核对完成 · " + (res.tool_name || "alerting.get_ticket") + " · outcome " + (res.outcome || "—") + " · receipt " + (res.receipt_id || "—") + " · audit " + (res.audit_id || "—")
      ));
      nodes.push(e("div", { class: "kv-grid" },
        kv("ticket_id", res.ticket_id || "—", true),
        kv("decision / outcome", (res.decision || "—") + " / " + (res.outcome || "—")),
        kv("signature_valid", String(res.signature_valid)),
        kv("memory_written", String(res.memory_written))
      ));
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
        actionButton("只读核对 get_ticket", "readonly-check", { taskId }, { sm: true, disabled: !allowed || busy, title: allowed ? "只读工具；不写任务与记忆；写审计" : "需要值班/运维角色" }),
        e("span", { class: "tiny muted" }, allowed ? "只读工具 · 结果不落任务与记忆 · 写审计" : "需值班/运维角色（oncall / platform_ops / security_oncall / domain_owner）")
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
      kv("task / run / step", u.task_id + " / " + u.run_id + " / " + u.step_id, true),
      kv("tool / touchpoint", (u.tool_name || "—") + " / " + (u.touchpoint_id || "—"), true),
      kv("idempotency_key", u.idempotency_key || "—", true),
      kv("args_digest", u.args_digest || "—", true),
      kv("状态", u.status),
      kv("处置结论", u.resolution ? u.resolution + " · " + (u.resolved_by || "") : "—")
    ));
    if (!pending) {
      nodes.push(e("div", { class: "alert info" }, "unknown 记录已处置：" + (u.status || "—") + "；不同结论重复处置将被服务端 409 拒绝。"));
      return e("div", { class: "stack" }, ...nodes);
    }
    if (readOnly()) {
      nodes.push(e("div", { class: "note" }, "auditor 只读视图：不提供接管与 unknown 处置入口。"));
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
    }, [["executed", "executed（已执行）"], ["not_executed", "not_executed（未执行）"]].map(([v, label]) => {
      const opt = e("option", { value: v }, label);
      opt.selected = resolution === v;
      return opt;
    }));
    const reasonEl = e("input", {
      id: reasonId, class: "input wide", type: "text", placeholder: "处置原因（必填）",
      value: reason, disabled: !eligible || Boolean(state.busy["unknown:" + key]),
      dataset: { unknownReason: key },
      onInput: (ev) => {
        state.unknownReason[key] = ev.target.value;
        const b = $(btnId);
        if (b) b.disabled = !eligible || !ev.target.value.trim() || Boolean(state.busy["unknown:" + key]);
      }
    });
    const btn = actionButton("接管并处置 unknown", "takeover-resolve", {
      taskId: u.task_id, runId: u.run_id, stepId: u.step_id, key
    }, { id: btnId, cls: "primary", disabled: !eligible || !reason.trim() || Boolean(state.busy["unknown:" + key]), title: eligible ? "依次执行 takeover → unknown/resolve → takeover/release，全部写审计" : "需要 ops + takeover 角色" });
    nodes.push(e("div", { class: "form-row" },
      e("div", { class: "field" }, e("label", { class: "field-label-sm", for: selId }, "处置结论"), selectEl),
      e("div", { class: "field" }, e("label", { class: "field-label-sm", for: reasonId }, "处置原因（必填）"), reasonEl)
    ));
    nodes.push(e("div", { class: "row wrap" }, btn,
      activeTakeover ? chip("当前已接管生效", "violet", "sm") : chip("将先接管任务", "outline", "sm"),
      e("span", { class: "tiny muted" }, eligible ? "合并操作：takeover → unknown/resolve → takeover/release；全部写审计" : "需要 ops + takeover 角色（oncall 具备）")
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
          e("label", { class: "field-label-sm", for: "takeover-reason" }, "手动接管原因（接管后自动执行与主动触发暂停）"),
          e("input", {
            id: "takeover-reason", class: "input wide", type: "text", placeholder: "例：人工核对后决定下一步",
            value: state.takeoverReason[taskId] || "",
            onInput: (ev) => { state.takeoverReason[taskId] = ev.target.value; }
          })
        ),
        e("div", { class: "row" }, actionButton("接管任务", "takeover-task", { taskId }, { cls: "primary", disabled: !canTakeover() || Boolean(state.busy["tk:" + taskId]), title: !canTakeover() ? "需要 takeover 角色" : "手动接管并返回交接信息", sm: true }))
      ));
      if (state.takeoverError[taskId]) nodes.push(e("div", { class: "alert error" }, state.takeoverError[taskId]));
    }
    if (canCancelTask(task)) {
      nodes.push(e("div", { class: "form-row" },
        e("div", { class: "field" },
          e("label", { class: "field-label-sm", for: "cancel-reason" }, "取消任务原因"),
          e("input", {
            id: "cancel-reason", class: "input wide", type: "text", placeholder: "填写取消原因",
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

  function renderTimeline() {
    const task = selectedTimelineTask();
    if (!task) {
      return e("div", null,
        viewHead("任务时间线", "事件 → 漏斗 → 任务 → 审批 → 命令 → 回执 → 对账", []),
        card("暂无任务", null, emptyBox("当前身份可见范围内暂无任务。"))
      );
    }
    const taskId = task.task_id;
    const audits = auditForTask(taskId).slice().sort((a, b) => (a.seq || 0) - (b.seq || 0));
    const approvals = approvalsForTask(taskId);
    const receipts = receiptsForTask(taskId);
    const unknownRecs = unknownsForTask(taskId);
    const takeover = activeTakeoverForTask(taskId);
    const event = state.events.find((ev) => ev.event_id && ev.event_id === task.event_id) || state.events.find((ev) => ev.seq === task.event_cursor) || null;
    const steps = task.steps || [];
    const terminal = ["succeeded", "failed", "canceled", "rejected"].includes(task.status);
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

    const stageDefs = [
      { key: "event", title: "事件", state: "done", time: fmtTime(task.created_at_ms), summary: event ? ("来源 " + (event.source || "—") + " · 类型 " + (event.event_type || "—") + " · 已按 L0 去重入库") : "任务由事件 / 北向意图触发；事件元数据" + (task.event_id ? " " + task.event_id : "未在最近事件快照中") },
      { key: "funnel", title: "漏斗", state: "done", time: task.trigger_id || "—", summary: "L1 规则通过并触发任务；当前漏斗累计 L1 " + (funnel.l1_passed || 0) + "/" + (funnel.l1_entered || 0) + "，triggered " + (funnel.triggered || 0) },
      { key: "task", title: "任务", state: task.status === "succeeded" ? "done" : (["failed", "canceled", "rejected"].includes(task.status) ? "failed" : "active"), time: fmtTime(task.updated_at_ms), summary: "任务 " + task.status + (task.reason ? " · " + task.reason : "") + " · 意图：" + (task.intent_summary || "—") },
      { key: "approval", title: "审批", state: !hasApproval ? "idle" : (approvalPending ? "active" : (approvalBad ? "failed" : "done")), time: hasApproval ? (approvals[0].expires_at_ms ? "TTL " + fmtClock(approvals[0].expires_at_ms) : "—") : "未触发", summary: !hasApproval ? "该任务未触发审批门槛（只读或无需审批步骤）。" : "审批记录 " + approvals.length + " 条；状态 " + approvals.map((a) => effectiveApprovalStatus(a)).join(" / ") },
      { key: "command", title: "命令", state: !hasCommand ? "idle" : (steps.some((s) => ["dispatched", "acked", "reconciling"].includes(s.status)) ? "active" : "done"), time: commandAudits.length ? fmtTime(commandAudits[commandAudits.length - 1].timestamp_ms) : "—", summary: hasCommand ? ("命令下发记录 " + commandAudits.length + " 条；步骤状态 " + steps.map((s) => s.step_id + ":" + s.status).join(" / ")) : "审批通过后才会下发命令；当前尚未下发。" },
      { key: "receipt", title: "回执", state: !hasReceipt ? (reconciling || unknownPending ? "active" : "idle") : (badReceipt ? "failed" : "done"), time: receipts.length ? fmtTime(receipts[0].finished_at_ms || receipts[0].started_at_ms) : "—", summary: hasReceipt ? ("回执 " + receipts.length + " 条；" + receipts.map((r) => (r.kind || "command") + ":" + (r.decision || "") + "/" + (r.outcome || "")).join("；")) : (reconciling ? "命令已下发但尚无回执，等待对账。" : "尚无回执记录。") },
      {
        key: "reconcile", title: "对账",
        state: task.reconciled ? "done" : (unknownPending ? "failed" : (reconciling || takeover || task.taken_over ? "active" : "idle")),
        time: "—",
        summary: task.reconciled
          ? "任务已对账收敛（reconciled=true）。"
          : unknownPending
            ? "已进入 unknown 队列，等待人工处置（不自动重试写操作）。"
            : reconciling
              ? ("对账轮询中" + (takeover || task.takeover_paused ? " · 已被接管冻结，等待接管人处置（不转 unknown）。" : " · 等待 executed / not_executed 或超时。"))
              : (hasReceipt ? "回执明确，无需对账等待。" : "未进入对账。")
      }
    ];

    const rail = e("div", { class: "chain-rail" }, stageDefs.map((s, i) => e("button", {
      type: "button", class: "rail-node " + s.state, dataset: { action: "jump-stage", stage: s.key }, title: "跳到 " + s.title + " 阶段"
    },
      e("div", { class: "rail-top" },
        e("span", { class: "rail-dot" }, s.state === "done" ? "✓" : s.state === "failed" ? "×" : s.state === "active" ? "●" : String(i + 1)),
        e("span", { class: "rail-title" }, s.title)
      ),
      e("div", { class: "rail-sub" }, s.time || "—")
    )));

    const stepsTable = steps.length ? simpleTable(["step", "tool", "status", "decision/outcome", "side_effect", "reason"], steps.map((st) => [
      e("span", { class: "mono tiny" }, st.step_id || "—"),
      e("span", { class: "mono tiny" }, st.tool_name || "—"),
      statusBadge(st.status),
      e("span", { class: "tiny mono" }, (st.decision || "—") + " / " + (st.outcome || "—")),
      st.side_effect ? sideEffectBadge(st.side_effect) : "—",
      e("span", { class: "tiny break" }, st.reason || "—")
    ]), "暂无步骤", { compact: true }) : null;

    const approvalsTable = approvals.length ? simpleTable(["approval", "tool", "status", "progress", "args_digest", "expires"], approvals.map((a) => [
      e("span", { class: "mono tiny" }, a.approval_id || "—"),
      e("span", { class: "mono tiny" }, a.tool_name || "—"),
      statusBadge(effectiveApprovalStatus(a)),
      e("span", { class: "tiny" }, ((a.approvers || []).length) + "/" + (a.required_approvals || 1) + (a.trimmed ? " · 已裁剪" : "")),
      e("span", { class: "mono tiny" }, a.trimmed ? "已裁剪 · break-glass" : (a.args_digest || "—")),
      a.expires_at_ms ? countdown(a.expires_at_ms) : "—"
    ]), "暂无审批", { compact: true }) : null;

    const receiptsTable = receipts.length ? simpleTable(["receipt", "kind", "decision/outcome", "signature", "reconcile", "reason"], receipts.map((r) => [
      e("span", { class: "mono tiny" }, r.receipt_id || "—"),
      e("span", { class: "mono tiny" }, r.kind || "—"),
      e("span", { class: "tiny mono" }, (r.decision || "—") + " / " + (r.outcome || "—")),
      badge(r.signature_status || (r.signature_valid ? "verified" : "unverified"), r.signature_valid ? "ok" : "warn"),
      badge(r.reconcile_status || "—", statusTone(r.reconcile_status)),
      e("span", { class: "tiny break" }, r.reason || "—")
    ]), "暂无回执", { compact: true }) : null;

    const unknownTable = unknownRecs.length ? simpleTable(["unknown step", "status", "resolution", "reason", "resolved_by"], unknownRecs.map((u) => [
      e("span", { class: "mono tiny" }, u.step_id || "—"),
      statusBadge(u.status),
      e("span", { class: "mono tiny" }, u.resolution || "—"),
      e("span", { class: "tiny break" }, u.reason || "—"),
      e("span", { class: "tiny" }, u.resolved_by || "—")
    ]), "无 unknown 记录", { compact: true }) : null;

    const stageCards = stageDefs.map((s, i) => e("section", { class: "stage-card " + s.state, id: "stage-" + s.key },
      e("div", { class: "stage-head" },
        e("div", { class: "stage-left" },
          e("span", { class: "stage-index" }, i + 1),
          e("span", { class: "stage-title" }, s.title),
          chip(s.state === "done" ? "完成" : s.state === "active" ? "进行中" : s.state === "failed" ? "失败/异常" : "未触发", s.state === "done" ? "ok" : s.state === "active" ? "info" : s.state === "failed" ? "danger" : "outline", "sm")
        ),
        e("span", { class: "stage-time" }, s.time || "—")
      ),
      e("p", { class: "stage-summary" }, s.summary),
      s.key === "event" ? e("div", { class: "kv-grid" },
        kv("event_id", task.event_id || (event && event.event_id) || "—", true),
        kv("event_type", task.event_type || (event && event.event_type) || "—"),
        kv("source / touchpoint", (task.source || "—") + " / " + (task.source_touchpoint || "—")),
        kv("cursor / seq", String(task.event_cursor || (event && event.seq) || "—"), true),
        kv("trace_id", task.trace_id || "—", true),
        kv("dedup_key", task.dedup_key || "—", true)
      ) : null,
      s.key === "funnel" ? e("div", { class: "kv-grid" },
        kv("trigger_id", task.trigger_id || "—", true),
        kv("policy_version", task.policy_version || "—", true),
        kv("skill_ref", task.skill_ref || "—", true),
        kv("model_tier / profile", (task.model_tier || "—") + " / " + (task.model_profile || "—")),
        kv("max_sensitivity", task.max_sensitivity || "—"),
        kv("budget", "tools " + (task.budget ? task.budget.max_tool_calls : "—") + " · wall " + (task.budget ? task.budget.max_wall_time_ms : "—") + "ms")
      ) : null,
      s.key === "task" ? e("div", null, e("div", { class: "kv-grid" },
        kv("task_id", task.task_id, true),
        kv("status / reason", task.status + (task.reason ? " / " + task.reason : "")),
        kv("requester / dept", (task.requester || "—") + " / " + (task.dept_id || "—")),
        kv("used_tool_calls", String(task.used_tool_calls || 0)),
        kv("token_usage / cost_usd", (task.token_usage || 0) + " / " + (task.cost_usd || 0)),
        kv("创建 / 更新", fmtTime(task.created_at_ms) + " / " + fmtTime(task.updated_at_ms))
      ), stepsTable ? e("div", { class: "mt8" }, stepsTable) : null) : null,
      s.key === "approval" ? approvalsTable : null,
      s.key === "command" ? e("div", null, hasCommand ? e("div", { class: "note" }, "命令下发通过 PEP 关口；回执必须验签并与 args_digest / idempotency_key 绑定。") : null, commandAudits.length ? simpleTable(["seq", "decision", "tool", "step", "detail"], commandAudits.map((r) => [
        e("span", { class: "mono tiny" }, "#" + (r.seq || "")),
        e("span", { class: "mono tiny" }, r.decision || ""),
        e("span", { class: "mono tiny" }, r.detail || ""),
        e("span", { class: "mono tiny" }, r.step_id || "—"),
        e("span", { class: "tiny break" }, shortText(r.detail || "", 80))
      ]), "无命令审计", { compact: true }) : null) : null,
      s.key === "receipt" ? receiptsTable : null,
      s.key === "reconcile" ? e("div", null, e("div", { class: "kv-grid" },
        kv("reconciled", String(Boolean(task.reconciled)), true),
        kv("unknown_reconciliation", String(Boolean(task.unknown_reconciliation)), true),
        kv("taken_over / paused", String(Boolean(task.taken_over)) + " / " + String(Boolean(task.takeover_paused))),
        kv("takeover_active", String(Boolean(task.takeover_active)))
      ), unknownTable ? e("div", { class: "mt8" }, unknownTable) : null) : null,
      s.key === "reconcile" && (reconciling || takeover || task.taken_over) && !readOnly() ? e("div", { class: "mt8" }, renderReadonlyAction(taskId)) : null
    ));

    const anchorRows = audits.length ? audits.slice().reverse().map((r) => e("button", {
      type: "button", class: "anchor-row", dataset: { action: "open-audit", auditId: r.audit_id || "" }
    },
      e("span", { class: "anchor-seq" }, "#" + (r.seq || "")),
      e("div", { class: "anchor-main" },
        e("div", { class: "anchor-stage" }, (r.event_type || "audit") + " · " + (r.decision || "")),
        e("div", { class: "anchor-dec" }, (r.audit_id || "") + " · " + (r.principal && r.principal.user_id ? r.principal.user_id : (r.requester_id || "")))
      ),
      e("span", { class: "anchor-hash" }, shortHash(r.record_hash))
    )) : emptyBox("暂无审计锚点");

    const verdict = task.status === "succeeded"
      ? { cls: "ok", title: "任务已成功并完成对账", lines: ["事件 → 漏斗 → 任务 → 审批 → 命令 → 回执 → 对账 链路完整。"] }
      : task.status === "failed"
        ? { cls: "danger", title: "任务失败 · 不自动重试写操作", lines: [task.reason || "见步骤与回执证据", unknownPending ? "存在待处置 unknown：需 ops 合并接管处置。" : "按回执/对账证据人工复盘；如继续请新建任务与新幂等键。"] }
        : ["canceled", "rejected"].includes(task.status)
          ? { cls: "danger", title: "任务已终止（" + task.status + "）", lines: [task.reason || "已取消或拒绝，自动执行停止。"] }
          : { cls: "info", title: "任务进行中（" + task.status + "）", lines: [approvalPending ? "存在待决定审批，批准/拒绝后工作流继续。" : reconciling ? "处于对账/接管边界；接管冻结期间不转入 unknown。" : "等待工作流下一步推进。"] };
    const verification = state.audit.chain || {};
    const side = e("div", { class: "timeline-side" },
      e("div", { class: "card side-panel" },
        e("div", { class: "card-head" }, e("div", { class: "panel-title" }, "判定"), chip(verdict.cls === "ok" ? "完成" : verdict.cls === "danger" ? "失败" : "进行中", verdict.cls, "sm")),
        e("div", { class: "verdict " + verdict.cls }, e("b", null, verdict.title), verdict.lines.map((l) => e("div", null, "· " + l)))
      ),
      e("div", { class: "card side-panel" },
        e("div", { class: "card-head" }, e("div", { class: "panel-title" }, "审计锚点 ", e("span", { class: "card-sub" }, audits.length + " 条")), chip("valid=" + String(verification.valid === true), verification.valid === true ? "ok" : "danger", "sm")),
        e("div", { class: "anchor-list" }, anchorRows),
        e("div", { class: "tiny muted mt6" }, "点击锚点跳转“审计与证据”并选中记录；哈希链校验 " + (verification.count || (state.audit.records || []).length) + " 条。")
      ),
      e("div", { class: "card side-panel" },
        e("div", { class: "card-head" }, e("div", { class: "panel-title" }, "链路摘要"), e("span", { class: "card-sub" }, "运行 " + (task.run_id || "—"))),
        e("div", { class: "summary-list" },
          [["任务", task.task_id], ["状态", task.status], ["审批", hasApproval ? approvals.map((a) => effectiveApprovalStatus(a)).join("/") : "未触发"], ["命令", hasCommand ? commandAudits.length + " 条" : "未下发"], ["回执", hasReceipt ? receipts.length + " 条" : "—"], ["对账", task.reconciled ? "已收敛" : (reconciling ? "对账中" : "—")], ["接管", takeover || task.taken_over ? "已接管" : "—"], ["审计锚点", audits.length + " 条"]].map(([k, v]) => e("div", { class: "summary-row" }, e("span", null, k), e("b", null, v)))
        )
      ),
      taskActionSide(task, takeover)
    );

    return e("div", null,
      viewHead("任务时间线", "事件 → 漏斗 → 任务 → 审批 → 命令 → 回执 → 对账 · 以 task_id 串联 · 实时数据", [
        statusBadge(task.status), chip("审计锚点 " + audits.length, "outline"),
        routeButton("决策简报 →", "todo", itemKeyForTask(taskId), { sm: true })
      ]),
      e("div", { class: "toolbar mb10" },
        e("label", { class: "field-label-sm", for: "task-select" }, "选择任务"),
        e("select", {
          id: "task-select", class: "select", onChange: (ev) => { if (ev.target.value) go("timeline", ev.target.value); }
        }, state.tasks.slice().sort((a, b) => (b.updated_at_ms || 0) - (a.updated_at_ms || 0)).map((t) => {
          const opt = e("option", { value: t.task_id }, t.task_id + " · " + t.status + " · " + shortText(t.intent_summary || "", 40));
          opt.selected = t.task_id === taskId;
          return opt;
        }))
      ),
      e("div", { class: "timeline-summary" },
        e("span", { class: "ts-id" }, taskId), statusBadge(task.status),
        e("span", { class: "ts-title" }, task.intent_summary || "—"),
        e("span", { class: "spacer" }),
        e("span", { class: "tiny muted" }, "trace " + shortHash(task.trace_id) + " · 运行 " + (task.run_id || "—") + " · 敏感度 " + (task.max_sensitivity || "—"))
      ),
      task.trimmed ? e("div", { class: "alert warn mb10" }, "敏感度裁剪：任务敏感度 " + (task.max_sensitivity || "—") + " 超出当前身份上限，已裁剪 Manifest / 步骤参数 / 计划理由 / 预期影响（trimmed=true）。") : null,
      rail,
      e("div", { class: "timeline-layout" }, e("div", null, ...stageCards), side)
    );
  }

  function itemKeyForTask(taskId) {
    const items = todoItems();
    const hit = items.find((x) => x.taskId === taskId);
    return hit ? hit.key : "";
  }

  function taskActionSide(task, takeover) {
    if (readOnly()) {
      return e("div", { class: "card side-panel" }, e("div", { class: "panel-title" }, "操作"), e("div", { class: "note mt6" }, "auditor 只读视图：不提供接管、取消、只读核对等写入口。"));
    }
    const taskId = task.task_id;
    const terminal = ["succeeded", "failed", "canceled", "rejected"].includes(task.status);
    const children = [];
    children.push(renderReadonlyAction(taskId));
    if (!terminal && !takeover && canTakeover()) {
      children.push(e("div", { class: "field" },
        e("label", { class: "field-label-sm", for: "takeover-reason" }, "手动接管原因"),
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
        e("label", { class: "field-label-sm", for: "cancel-reason" }, "取消任务原因"),
        e("input", { id: "cancel-reason", class: "input wide sm", type: "text", value: state.cancelReason[taskId] || "", onInput: (ev) => { state.cancelReason[taskId] = ev.target.value; } })
      ));
      children.push(actionButton("取消任务", "cancel-task", { taskId }, { sm: true, cls: "danger", disabled: Boolean(state.busy["cancel:" + taskId]) }));
      if (state.cancelError[taskId]) children.push(e("div", { class: "alert error" }, state.cancelError[taskId]));
    }
    if (!children.length) children.push(e("div", { class: "note" }, "当前身份无可用任务动作。"));
    return e("div", { class: "card side-panel" }, e("div", { class: "card-head" }, e("div", { class: "panel-title" }, "任务操作")), e("div", { class: "stack" }, ...children));
  }

  function renderTouchpoint() {
    const list = touchpointViews();
    const id = selectedTouchpointId();
    if (!id) {
      return e("div", null, viewHead("触点详情", "L2 组件与模块 · 单触点", []), card("暂无触点", null, emptyBox("尚无已注册或已配置白名单的触点。")));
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
    const tpAudits = (state.audit.records || []).filter((r) => r.touchpoint_id === id || (r.detail && String(r.detail).includes(id))).sort((a, b) => (b.seq || 0) - (a.seq || 0)).slice(0, 12);
    const relatedTasks = state.tasks.filter((t) => t.source_touchpoint === id || (t.steps || []).some((st) => st.touchpoint_id === id));
    const takeover = activeTakeoverForTouchpoint(id);
    const rejected = access.rejected_count || 0;

    const facts = [
      fact("状态", status, tpConnected(v) ? "已连接" : "未连接 / 等待注册"),
      fact("lag", (conn.lag_ms !== undefined ? conn.lag_ms + "ms" : "—"), "心跳 " + (conn.last_heartbeat_ms ? fmtClock(conn.last_heartbeat_ms) : "—")),
      fact("队列 / credit", (conn.queue_depth !== undefined ? conn.queue_depth : "—") + " / " + (conn.credits_remaining !== undefined ? conn.credits_remaining : "—"), "队列深度 / 剩余信用"),
      fact("tools", String(tools.length || access.tools_count || 0), toolSummary(tools)),
      fact("skills", String(skills.length || access.skills_count || 0), "触点侧加载 / 版本历史"),
      fact("Manifest", reg.manifest_version || access.manifest_version || "—", "白名单 " + (access.whitelisted ? "是" : "否") + " · 被拒 " + rejected)
    ];

    const connCard = card("身份、连接与租约", chip("tp.v1", "outline", "sm"),
      e("div", { class: "kv-grid" },
        kv("touchpoint_id", id, true),
        kv("owner_dept / scope", (reg.owner_dept || access.owner_dept || "—") + " / " + (reg.scope || access.scope || "—")),
        kv("connection_id", reg.connection_id || conn.connection_id || "—", true),
        kv("连接状态", conn.state || status),
        kv("cert_identity", conn.cert_identity || "—", true),
        kv("cert_serial", conn.cert_serial || "—", true),
        kv("最后心跳", fmtTime(conn.last_heartbeat_ms)),
        kv("信用授予 / 消费", (conn.credit_granted_total !== undefined ? conn.credit_granted_total : "—") + " / " + (conn.credit_consumed_total !== undefined ? conn.credit_consumed_total : "—")),
        kv("acked_command_seq", conn.acked_command_seq !== undefined ? String(conn.acked_command_seq) : "—", true),
        kv("manifest 版本", reg.manifest_version || access.manifest_version || "—"),
        kv("已注册时间", fmtTime(reg.registered_at_ms)),
        kv("接入白名单", access.whitelisted ? "whitelisted" : "未在白名单")
      ),
      warnings.length ? e("div", { class: "alert warn mt8" }, "Manifest 告警：" + warnings.join("；")) : null,
      access.last_reject_reason ? e("div", { class: "alert error mt8" }, "最近拒绝（" + (access.last_reject_decision || "rejected") + " · " + fmtTime(access.last_reject_at_ms) + "）：" + access.last_reject_reason) : null
    );

    const toolsCard = card("工具契约（" + tools.length + "）", chip("PEP 复核", "outline", "sm"),
      tools.length ? e("div", { class: "stack" }, tools.map((t) => e("div", { class: "tool-item" },
        e("div", { class: "tool-head" },
          e("span", { class: "tool-name" }, t.name || "—"),
          e("div", { class: "row wrap" }, sideEffectBadge(t.side_effect), chip("敏感度 " + (t.sensitivity || "S3"), "info", "sm"), t.idempotent ? chip("幂等", "ok", "sm") : chip("非幂等", "warn", "sm"))
        ),
        e("div", { class: "tool-desc" }, t.description || "（无描述）"),
        e("div", { class: "row wrap mt6" },
          e("span", { class: "tiny muted" }, "permissions:"), pillList(t.permissions || []),
          e("span", { class: "tiny muted" }, "rollback=" + (t.rollback || "none"))
        )
      ))) : emptyBox("该触点未注册工具契约")
    );

    const skillsCard = card("Skill 清单（" + skills.length + "）", chip("触点侧加载", "outline", "sm"),
      skills.length ? e("div", { class: "stack" }, skills.map((sk) => e("div", { class: "tool-item" },
        e("div", { class: "tool-head" },
          e("span", { class: "tool-name" }, (sk.skill_id || "skill") + "@" + (sk.version || "—")),
          e("div", { class: "row wrap" }, chip("敏感度 " + (sk.sensitivity || "—"), "info", "sm"), chip("MCP " + (sk.bound_mcp_server || "—"), "outline", "sm"))
        ),
        e("div", { class: "tool-desc" }, sk.purpose || sk.name || "—"),
        e("div", { class: "kv-grid mt6" },
          kv("permissions", (sk.permissions || []).join(", ") || "—"),
          kv("bound_tools", (sk.bound_tools || []).join(", ") || "—", true),
          kv("digest", shortHash(sk.digest), true),
          kv("历史版本", (sk.history_versions || []).join(", ") || "—")
        )
      ))) : emptyBox("该触点未注册 skill")
    );

    const sourcesCard = card("事件源（" + sources.length + "）", null,
      sources.length ? e("div", { class: "row wrap" }, sources.map((s) => e("span", { class: "pill" }, s))) : e("div", { class: "note" }, "该触点未声明事件源。")
    );

    const activityCard = card("最近活动", routeButton("全部审计 →", "module", "audit-evidence", { sm: true }),
      simpleTable(["时间", "event_type", "decision", "审计号", "详情"], tpAudits.map((r) => [
        e("span", { class: "tiny mono" }, fmtClock(r.timestamp_ms)),
        e("span", { class: "mono tiny" }, r.event_type || ""),
        e("span", { class: "mono tiny" }, r.decision || ""),
        e("span", { class: "mono tiny" }, r.audit_id || ""),
        e("span", { class: "tiny break" }, shortText(r.detail || "", 100))
      ]), "暂无与触点相关的审计记录", { compact: true })
    );

    const relatedCard = card("关联任务（" + relatedTasks.length + "）", null,
      relatedTasks.length ? simpleTable(["task_id", "状态", "意图", "入口"], relatedTasks.slice(0, 12).map((t) => [
        e("span", { class: "mono tiny" }, t.task_id),
        statusBadge(t.status),
        e("span", { class: "tiny break" }, shortText(t.intent_summary || "", 60)),
        routeButton("时间线", "timeline", t.task_id, { sm: true })
      ]), "暂无关联任务", { compact: true }) : emptyBox("暂无关联任务")
    );

    const actions = [];
    if (readOnly()) {
      actions.push(e("div", { class: "note" }, "auditor 只读视图：无急停、接管等写操作入口。"));
    } else {
      actions.push(e("div", { class: "tp-action" },
        e("div", null, e("div", { class: "t" }, "急停该触点"), e("div", { class: "d" }, "打开急停面板并预选 touchpoint 范围；确认影响后触发。"), e("span", { class: "role-label" }, "estop_local")),
        e("button", {
          type: "button", class: "btn sm danger", disabled: !canEstop("touchpoint"),
          title: canEstop("touchpoint") ? "急停该触点" : "当前身份无 estop_local 角色",
          dataset: { action: "open-estop-touchpoint", target: id }
        }, "急停该触点")
      ));
      if (takeover) {
        actions.push(e("div", { class: "tp-action" },
          e("div", null, e("div", { class: "t" }, "已接管（" + (takeover.actor || "—") + "）"), e("div", { class: "d" }, takeover.reason || "手动接管生效中；自动执行与主动触发暂停。")),
          canTakeover() ? actionButton("交还控制权", "release-takeover", { scope: "touchpoint", target: id }, { sm: true, cls: "primary" }) : chip("无 takeover 角色", "outline", "sm")
        ));
      } else {
        actions.push(e("div", { class: "tp-action" },
          e("div", null, e("div", { class: "t" }, "手动接管触点"), e("div", { class: "d" }, "接管后阻断该触点主动触发与关联任务自动执行，返回交接信息。"), e("span", { class: "role-label" }, "takeover")),
          e("div", { class: "stack" },
            e("input", {
              class: "input sm", type: "text", placeholder: "接管原因", value: state.tpTakeoverReason[id] || "",
              disabled: !canTakeover(), onInput: (ev) => { state.tpTakeoverReason[id] = ev.target.value; }
            }),
            actionButton("接管触点", "takeover-touchpoint", { target: id }, { sm: true, disabled: !canTakeover() || Boolean(state.busy["tk-tp:" + id]), title: canTakeover() ? "" : "需要 takeover 角色" })
          )
        ));
      }
      if (state.tpError[id]) actions.push(e("div", { class: "alert error" }, state.tpError[id]));
      actions.push(e("div", { class: "note" }, "下线 / 吊销证书 / 重新注册属于控制面运维流程（无控制台写入口）；本页仅展示注册表与连接状态。"));
    }

    const side = e("div", { class: "timeline-side" },
      card("可执行动作", chip("按角色门", "outline", "sm"), e("div", { class: "tp-actions" }, ...actions)),
      card("接入与边界", null,
        e("div", { class: "kv-grid" },
          kv("whitelisted", String(Boolean(access.whitelisted))),
          kv("in_registry", String(Boolean(v.reg))),
          kv("rejected_count", String(rejected)),
          kv("last_reject_reason", access.last_reject_reason || "—"),
          kv("last_reject_at", fmtTime(access.last_reject_at_ms)),
          kv("manifest_version", reg.manifest_version || access.manifest_version || "—")
        ),
        e("div", { class: "row wrap mt8" },
          routeButton("事件与漏斗模块", "module", "events-funnel", { sm: true }),
          routeButton("审计与证据", "module", "audit-evidence", { sm: true })
        )
      )
    );

    return e("div", null,
      viewHead("触点 · " + id, "L2 组件与模块 · 单触点身份、连接、租约、能力与最近活动（含急停快捷入口）", [
        statusBadge(status), chip("owner " + (reg.owner_dept || access.owner_dept || "—"), "outline", "sm"),
        routeButton("全部触点在总图", "map", "", { sm: true })
      ]),
      e("div", { class: "facts" }, ...facts),
      e("div", { class: "timeline-layout" },
        e("div", { class: "stack" }, connCard, toolsCard, skillsCard, sourcesCard, activityCard, relatedCard),
        side
      )
    );
  }

  function toolSummary(tools) {
    if (!tools || !tools.length) return "tools 0";
    const counts = {};
    for (const t of tools) {
      const k = t.side_effect || "UNKNOWN";
      counts[k] = (counts[k] || 0) + 1;
    }
    return Object.entries(counts).map(([k, n]) => k.replace("_WRITE", "").replace("READ_ONLY", "read") + ":" + n).join(" · ");
  }

  function moduleBoundary(m) {
    return e("div", { class: "boundary-box" }, "边界：" + m.boundary);
  }

  function moduleRefs(m) {
    return e("div", { class: "pill-list" }, (m.refs || []).map((r) => e("span", { class: "code-chip" }, r)));
  }

  function moduleRelated(tasks) {
    const list = (tasks || []).slice(0, 8);
    return card("关联任务", routeButton("任务看板 →", "module", "orchestration", { sm: true }),
      list.length ? simpleTable(["task_id", "状态", "意图", "入口"], list.map((t) => [
        e("span", { class: "mono tiny" }, t.task_id), statusBadge(t.status), e("span", { class: "tiny break" }, shortText(t.intent_summary || "", 54)), routeButton("时间线", "timeline", t.task_id, { sm: true })
      ]), "暂无任务", { compact: true }) : emptyBox("暂无任务")
    );
  }

  function moduleAudit(types, limit) {
    const set = new Set(types || []);
    const rows = (state.audit.records || []).filter((r) => set.size === 0 || set.has(r.event_type)).sort((a, b) => (b.seq || 0) - (a.seq || 0)).slice(0, limit || 10);
    return card("最近活动", routeButton("审计与证据 →", "module", "audit-evidence", { sm: true }),
      rows.length ? simpleTable(["seq", "时间", "类型", "decision", "task", "详情"], rows.map((r) => [
        e("span", { class: "mono tiny" }, "#" + (r.seq || "")),
        e("span", { class: "tiny mono" }, fmtClock(r.timestamp_ms)),
        e("span", { class: "mono tiny" }, r.event_type || ""),
        e("span", { class: "mono tiny" }, r.decision || ""),
        e("span", { class: "mono tiny" }, r.task_id || "—"),
        e("span", { class: "tiny break" }, shortText(r.detail || "", 86))
      ]), "暂无活动", { compact: true }) : emptyBox("暂无活动")
    );
  }

  function moduleHeader(m) {
    return viewHead("模块 · " + m.name, "L2 组件与模块 · " + m.tagline, [chip("L2", "outline", "sm"), routeButton("总图 →", "map", "", { sm: true })]);
  }

  function renderModule() {
    const id = selectedModuleId();
    const m = MODULE_MAP[id];
    switch (id) {
      case "events-funnel": return renderEventsModule(m);
      case "orchestration": return renderOrchestrationModule(m);
      case "approval": return renderApprovalModule(m);
      case "command-receipt": return renderCommandReceiptModule(m);
      case "reconcile-unknown": return renderReconcileModule(m);
      case "situation-memory": return renderSituationModule(m);
      case "audit-evidence": return renderAuditModule(m);
      case "storage-runtime": return renderStorageModule(m);
      default: return e("div", null, moduleHeader(m));
    }
  }

  function renderEventsModule(m) {
    const pipeline = state.pipeline || {};
    const f = pipeline.funnel || {};
    const events = (state.events || []).slice().reverse();
    const consumers = pipeline.consumers || {};
    const acked = pipeline.acked_cursors || {};
    const latest = pipeline.latest_seq || state.latestSeq || 0;
    const dropped = (f.dropped_no_rule_match || 0) + (f.dropped_threshold_not_met || 0) + (f.dropped_storm_suppression || 0) + (f.trigger_no_match || 0) + (f.wakeup_quota_exceeded || 0);
    const facts = [
      fact("最新事件 seq", latest, "事件日志最新序号"),
      fact("消费积压", pipeline.consumer_backlog !== undefined ? pipeline.consumer_backlog : "—", "消费者最小游标落后"),
      fact("L1 入口", f.l1_entered || 0, "进入漏斗事件"),
      fact("L1 通过", f.l1_passed || 0, "规则通过"),
      fact("触发", f.triggered || 0, "任务触发"),
      fact("阻断 / 丢弃", (f.estop_blocked || 0) + "/" + (f.takeover_blocked || 0) + " / " + dropped, "急停阻断 / 接管阻断 / 规则丢弃")
    ];
    const funnelRows = Object.entries(f).sort((a, b) => a[0].localeCompare(b[0])).map(([k, v]) => [
      e("span", { class: "mono tiny" }, k), e("span", { class: "mono" }, String(v))
    ]);
    const consumerRows = Object.entries(consumers).map(([k, v]) => [
      e("span", { class: "mono tiny" }, k), e("span", { class: "mono" }, String(v)), e("span", { class: "mono" }, String(acked[k] !== undefined ? acked[k] : "—")),
      e("span", { class: "mono" }, String(Math.max(0, Number(latest) - Number(v)))), badge(Number(v) >= Number(latest) ? "已追平" : "积压", Number(v) >= Number(latest) ? "ok" : "warn")
    ]);
    const eventRows = events.slice(0, 80).map((ev) => [
      e("span", { class: "mono tiny" }, "#" + (ev.seq !== undefined ? ev.seq : "—")),
      e("span", { class: "tiny mono" }, fmtClock(ev.received_at_ms || ev.occurred_at_ms)),
      e("span", { class: "mono tiny" }, (ev.source || "—") + " / " + (ev.event_type || "—")),
      statusBadge(ev.priority),
      chip(ev.sensitivity || "S3", ev.trimmed ? "violet" : "outline", "sm"),
      e("span", { class: "mono tiny" }, ev.touchpoint_id || "—"),
      ev.trimmed ? chip("已按敏感度摘要裁剪（payload/event_id 已省略）", "violet", "sm") : e("span", { class: "tiny break" }, shortText(ev.payload !== undefined ? ev.payload : ev.event_id, 70))
    ]);
    return e("div", null,
      moduleHeader(m),
      e("div", { class: "facts" }, ...facts),
      e("div", { class: "grid-2" },
        card("职责与边界", null, e("div", { class: "module-desc" }, m.desc), e("div", { class: "mt8" }, moduleRefs(m)), e("div", { class: "mt8" }, moduleBoundary(m))),
        card("漏斗快照（固定键）", null, simpleTable(["key", "值"], funnelRows, "暂无漏斗计数", { compact: true }))
      ),
      e("div", { class: "grid-2 mt10" },
        card("消费者游标", null, simpleTable(["consumer", "cursor", "acked", "落后", "状态"], consumerRows, "暂无消费者游标", { compact: true })),
        card("配置摘要（只读）", null, e("div", { class: "kv-grid" },
          kv("latest_seq", String(latest), true), kv("consumer_backlog", String(pipeline.consumer_backlog || 0), true),
          kv("estop_blocked", String(f.estop_blocked || 0)), kv("takeover_blocked", String(f.takeover_blocked || 0)),
          kv("triggered", String(f.triggered || 0)), kv("dropped_total", String(dropped))
        ), e("div", { class: "mt8" }, moduleBoundary(m)))
      ),
      e("div", { class: "mt10" }, card("事件日志（最近 " + Math.min(80, events.length) + " 条）", chip("敏感度裁剪由服务端执行", "outline", "sm"),
        simpleTable(["seq", "时间", "source / type", "优先级", "敏感度", "触点", "载荷 / 裁剪"], eventRows, "暂无事件（实时流静默中；当前身份可见范围内无事件日志）", { compact: true })
      )),
      e("div", { class: "mt10" }, moduleAudit(["funnel", "trigger", "intent"], 8)),
      e("div", { class: "mt10" }, moduleRelated(state.tasks.slice().sort((a, b) => (b.updated_at_ms || 0) - (a.updated_at_ms || 0))))
    );
  }

  function renderOrchestrationModule(m) {
    const tasks = state.tasks.slice().sort((a, b) => (b.updated_at_ms || 0) - (a.updated_at_ms || 0));
    const count = (pred) => tasks.filter(pred).length;
    const facts = [
      fact("任务总数", tasks.length, "当前可见范围"),
      fact("在途", count((t) => ["received", "planning", "running", "reconciling", "canceling"].includes(t.status)), "运行/规划/对账中"),
      fact("待审批", count((t) => t.status === "waiting_approval"), "waiting_approval"),
      fact("预算暂停", count((t) => t.status === "waiting_budget"), "waiting_budget"),
      fact("成功", count((t) => t.status === "succeeded"), "succeeded"),
      fact("失败 / 取消", count((t) => ["failed", "canceled", "rejected"].includes(t.status)), "failed / canceled / rejected")
    ];
    const rows = tasks.map((t) => [
      e("span", { class: "mono tiny" }, t.task_id),
      statusBadge(t.status),
      e("span", { class: "tiny break" }, t.trimmed ? "敏感度裁剪 · 步骤参数/Manifest 已隐藏" : (t.intent_summary || "—")),
      e("span", { class: "tiny mono" }, (t.requester || "—") + " / " + (t.dept_id || "—")),
      e("span", { class: "tiny mono" }, (t.steps || []).length + " 步" + (t.taken_over ? " · 接管" : "")),
      e("span", { class: "tiny mono" }, fmtTime(t.updated_at_ms)),
      routeButton("时间线", "timeline", t.task_id, { sm: true })
    ]);
    return e("div", null,
      moduleHeader(m),
      e("div", { class: "facts" }, ...facts),
      e("div", { class: "grid-2" },
        card("职责与边界", null, e("div", { class: "module-desc" }, m.desc), e("div", { class: "mt8" }, moduleRefs(m)), e("div", { class: "mt8" }, moduleBoundary(m))),
        card("配置摘要（只读）", null, e("div", { class: "kv-grid" },
          kv("状态口径", "任务状态由 core/orchestration 写入"),
          kv("接管语义", "接管期间自动执行与主动触发暂停"),
          kv("对账冻结", "接管立即冻结在途对账，等待接管人处置"),
          kv("预算暂停", "waiting_budget 可由延期审批恢复")
        ), e("div", { class: "mt8" }, moduleBoundary(m)))
      ),
      e("div", { class: "mt10" }, card("任务看板（" + tasks.length + "）", chip("按更新时间倒序", "outline", "sm"),
        simpleTable(["task_id", "状态", "意图", "请求人 / 部门", "步骤", "更新时间", "入口"], rows, "暂无任务", { compact: true })
      )),
      e("div", { class: "mt10" }, moduleAudit(["intent", "assembly", "admin"], 8)),
      e("div", { class: "mt10" }, moduleRelated(tasks))
    );
  }

  function renderApprovalModule(m) {
    const all = state.approvals || [];
    const by = (s) => all.filter((a) => effectiveApprovalStatus(a) === s).length;
    const pending = all.filter((a) => effectiveApprovalStatus(a) === "pending");
    const facts = [
      fact("待审批", pending.length, "未过期 Pending"),
      fact("已批准", by("approved"), "approved"),
      fact("已拒绝", by("rejected"), "rejected"),
      fact("已过期", by("expired"), "TTL 到期（有效状态）"),
      fact("已取消", by("canceled"), "急停/取消/接管相关"),
      fact("不可逆门槛", "2 人", "互异非请求人")
    ];
    const sorted = all.slice().sort((a, b) => {
      const pa = effectiveApprovalStatus(a) === "pending" ? 0 : 1;
      const pb = effectiveApprovalStatus(b) === "pending" ? 0 : 1;
      if (pa !== pb) return pa - pb;
      return (b.created_at_ms || 0) - (a.created_at_ms || 0);
    });
    const rows = sorted.map((a) => [
      e("span", { class: "mono tiny" }, a.approval_id),
      e("span", { class: "mono tiny" }, (a.task_id || "—") + " / " + (a.step_id || "—")),
      e("span", { class: "mono tiny" }, a.tool_name || "—"),
      riskBadge(a.risk, a.side_effect),
      e("span", { class: "tiny mono" }, ((a.approvers || []).length) + "/" + (a.required_approvals || 1)),
      statusBadge(effectiveApprovalStatus(a)),
      a.trimmed ? chip("已裁剪", "violet", "sm") : chip("S " + (a.sensitivity || "—"), "outline", "sm"),
      a.expires_at_ms ? countdown(a.expires_at_ms) : "—",
      routeButton("决策简报", "todo", "approval:" + a.approval_id, { sm: true })
    ]);
    return e("div", null,
      moduleHeader(m),
      e("div", { class: "facts" }, ...facts),
      e("div", { class: "grid-2" },
        card("职责与边界", null, e("div", { class: "module-desc" }, m.desc), e("div", { class: "mt8" }, moduleRefs(m)), e("div", { class: "mt8" }, moduleBoundary(m))),
        card("配置摘要（只读）", null, e("div", { class: "kv-grid" },
          kv("绑定", "approval_id + args_digest + idempotency_key"),
          kv("拒绝理由", "服务端双重校验，空理由返回 400"),
          kv("敏感度", "超上限卡片裁剪；break-glass 经审计单次揭示"),
          kv("审批人", "按 approvers 名单/角色 + 非请求人校验")
        ), e("div", { class: "mt8" }, moduleBoundary(m)))
      ),
      e("div", { class: "mt10" }, card("审批记录（" + all.length + "）", chip("待审批优先", "outline", "sm"),
        simpleTable(["approval", "task / step", "tool", "风险", "进度", "状态", "敏感度", "到期", "入口"], rows, "暂无审批记录", { compact: true })
      )),
      e("div", { class: "mt10" }, moduleAudit(["approval"], 8))
    );
  }

  function renderCommandReceiptModule(m) {
    const receipts = state.receipts || [];
    const verified = receipts.filter((r) => r.signature_valid === true || r.signature_status === "verified").length;
    const bad = receipts.filter((r) => ["failed", "denied"].includes(r.outcome) || r.decision === "denied").length;
    const idem = receipts.filter((r) => r.idempotency_hit).length;
    const facts = [
      fact("回执总数", receipts.length, "可见范围"),
      fact("验签通过", verified + "/" + receipts.length, "signature_status=verified"),
      fact("失败 / 拒绝", bad, "outcome failed / denied"),
      fact("幂等命中", idem, "idempotent_replay / idempotency_hit"),
      fact("对账中/unknown", receipts.filter((r) => ["in_progress", "unknown"].includes(r.reconcile_status)).length, "reconcile_status"),
      fact("来源", "alerting / osops", "触点回执")
    ];
    const sorted = receipts.slice().sort((a, b) => (b.finished_at_ms || b.started_at_ms || 0) - (a.finished_at_ms || a.started_at_ms || 0));
    if (!sorted.some((r) => r.receipt_id === state.selectedReceiptId) && sorted.length) state.selectedReceiptId = sorted[0].receipt_id;
    const rows = sorted.map((r) => e("tr", {
      class: "clickable" + (r.receipt_id === state.selectedReceiptId ? " selected" : ""),
      dataset: { receiptId: r.receipt_id },
      onClick: () => { state.selectedReceiptId = r.receipt_id; renderApp(); }
    },
      e("td", { class: "mono tiny" }, r.receipt_id || "—"),
      e("td", { class: "mono tiny" }, r.task_id || "—"),
      e("td", { class: "mono tiny" }, (r.tool_name || "—") + " / " + (r.kind || "—")),
      e("td", { class: "mono tiny" }, (r.decision || "—") + " / " + (r.outcome || "—")),
      e("td", null, badge(r.signature_status || (r.signature_valid ? "verified" : "unverified"), r.signature_valid ? "ok" : "warn")),
      e("td", null, badge(r.reconcile_status || "—", statusTone(r.reconcile_status))),
      e("td", null, r.idempotency_hit ? chip("幂等命中", "warn", "sm") : "—"),
      e("td", { class: "tiny mono" }, fmtTime(r.finished_at_ms || r.started_at_ms))
    ));
    const sel = sorted.find((r) => r.receipt_id === state.selectedReceiptId) || null;
    const detail = sel ? e("div", { class: "receipt-detail mt10", id: "receipt-detail" },
      e("div", { class: "card-head" }, e("div", { class: "card-title" }, "回执详情 · " + sel.receipt_id), chip("签名验证 " + (sel.signature_valid ? "valid=true" : (sel.signature_status || "unverified")), sel.signature_valid ? "ok" : "warn", "sm")),
      e("div", { class: "kv-grid" },
        kv("receipt_id", sel.receipt_id, true), kv("command_id", sel.command_id, true), kv("task / step", (sel.task_id || "—") + " / " + (sel.step_id || "—"), true),
        kv("tool / kind", (sel.tool_name || "—") + " / " + (sel.kind || "—")),
        kv("decision / outcome", (sel.decision || "—") + " / " + (sel.outcome || "—")),
        kv("signature_valid / status", String(sel.signature_valid) + " / " + (sel.signature_status || "—")),
        kv("args_digest", sel.args_digest || "—", true), kv("result_digest", sel.result_digest || "—", true),
        kv("idempotent_replay / hit", String(sel.idempotent_replay) + " / " + String(sel.idempotency_hit)),
        kv("reconcile_status", sel.reconcile_status || "—"),
        kv("side_effect / desc", String(sel.side_effect) + " / " + (sel.side_effect_desc || "—")),
        kv("reason", sel.reason || "—"),
        kv("started / finished", fmtTime(sel.started_at_ms) + " / " + fmtTime(sel.finished_at_ms)),
        kv("touchpoint / policy", (sel.touchpoint_id || "—") + " / " + (sel.policy_version || "—"), true),
        kv("trace_id", sel.trace_id || "—", true)
      ),
      sel.result_json ? monoList(sel.result_json) : e("div", { class: "note mt8" }, sel.trimmed ? "result_json 已按敏感度裁剪（trimmed=true）" : "无 result_json")
    ) : emptyBox("暂无回执详情");
    return e("div", null,
      moduleHeader(m),
      e("div", { class: "facts" }, ...facts),
      e("div", { class: "grid-2" },
        card("职责与边界", null, e("div", { class: "module-desc" }, m.desc), e("div", { class: "mt8" }, moduleRefs(m)), e("div", { class: "mt8" }, moduleBoundary(m))),
        card("配置摘要（只读）", null, e("div", { class: "kv-grid" },
          kv("验签", "回执逐条验签，失败不推进任务"),
          kv("绑定", "task / run / step / touchpoint / idempotency_key / args_digest"),
          kv("对账状态", "receipt.reconcile_status 与审计 matched 联动"),
          kv("幂等命中", "idempotent_replay / 步骤幂等重放")
        ), e("div", { class: "mt8" }, moduleBoundary(m)))
      ),
      e("div", { class: "mt10" }, card("回执列表（" + receipts.length + "）", chip("点击行查看详情", "outline", "sm"),
        e("div", { class: "table-wrap" },
          e("table", { class: "table compact", id: "receipt-table" },
            e("thead", null, e("tr", null, ["receipt", "task", "tool / kind", "decision / outcome", "验签", "对账", "幂等", "完成时间"].map((h) => e("th", null, h)))),
            e("tbody", null, rows.length ? rows : e("tr", null, e("td", { colspan: 8 }, e("div", { class: "empty" }, "暂无回执"))))
          )
        )
      )),
      e("div", { class: "mt10" }, card("回执详情", null, detail)),
      e("div", { class: "mt10" }, moduleAudit(["command", "receipt"], 8))
    );
  }

  function renderReconcileModule(m) {
    const pending = pendingUnknowns();
    const resolved = state.unknown.filter((u) => u.status !== "pending_manual_reconciliation");
    const reconciling = state.tasks.filter((t) => (t.steps || []).some((st) => st.status === "reconciling") || t.status === "reconciling");
    const facts = [
      fact("unknown 待处置", pending.length, "pending_manual_reconciliation"),
      fact("已处置", resolved.length, "executed / not_executed"),
      fact("对账中", reconciling.length, "step=reconciling"),
      fact("活动接管", state.takeovers.length, "手动接管生效"),
      fact("接管冻结", "启用", "接管后对账不转 unknown"),
      fact("急停", state.estop.length ? "生效 " + state.estop.length : "无", "显式解除")
    ];
    const takeoverNodes = state.takeovers.length ? e("div", { class: "stack" }, state.takeovers.map((r) => {
      const ho = r.handoff || {};
      return e("div", { class: "tool-item" },
        e("div", { class: "tool-head" },
          e("div", null, e("span", { class: "tool-name" }, r.scope + " · " + r.target), " ", chip("接管人 " + (r.actor || "—"), "violet", "sm")),
          e("div", { class: "row wrap" },
            readOnly() ? chip("只读", "outline", "sm") : actionButton("交还控制权", "release-takeover", { scope: r.scope, target: r.target }, { sm: true, cls: "primary", disabled: !canTakeover(), title: canTakeover() ? "" : "需要 takeover 角色" })
          )
        ),
        e("div", { class: "tool-desc" }, "原因：" + (r.reason || "—") + " · 接管时间 " + fmtTime(r.at_ms) + " · 未闭环步骤 " + ((ho.unclosed_steps || []).length) + " · 待审批 " + ((ho.pending_approvals || []).length)),
        e("div", { class: "row wrap mt6" },
          r.scope === "task" ? routeButton("任务时间线 →", "timeline", r.target, { sm: true }) : routeButton("触点详情 →", "touchpoint", r.target, { sm: true }),
          r.scope === "task" ? renderReadonlyActionInline(r.target) : null
        )
      );
    })) : emptyBox("当前没有活动接管");
    const unknownNodes = state.unknown.length ? e("div", { class: "stack" }, state.unknown.slice().sort((a, b) => (b.created_at_ms || 0) - (a.created_at_ms || 0)).map((u) => {
      const pendingRow = u.status === "pending_manual_reconciliation";
      const idx = u.task_id + "|" + u.run_id + "|" + u.step_id;
      return e("div", { class: "tool-item" },
        e("div", { class: "tool-head" },
          e("div", null, e("span", { class: "tool-name" }, (u.task_id || "—") + " / " + (u.step_id || "—")), " ", statusBadge(u.status)),
          e("div", { class: "row wrap" },
            u.resolution ? chip("结论 " + u.resolution, "ok", "sm") : null,
            routeButton("任务时间线 →", "timeline", u.task_id, { sm: true })
          )
        ),
        e("div", { class: "kv-grid mt6" },
          kv("run_id", u.run_id || "—", true), kv("tool / touchpoint", (u.tool_name || "—") + " / " + (u.touchpoint_id || "—"), true),
          kv("idempotency_key", u.idempotency_key || "—", true), kv("args_digest", u.args_digest || "—", true),
          kv("原因", u.reason || "—"), kv("处置人 / 时间", (u.resolved_by || "—") + " / " + fmtTime(u.resolved_at_ms)),
          kv("创建时间", fmtTime(u.created_at_ms))
        ),
        pendingRow ? renderUnknownActions(u) : null,
        pendingRow ? null : e("div", { class: "note mt6" }, "记录已处置；可前往审计与证据查看 resolved_" + (u.resolution || "") + " 审计记录。")
      );
    })) : emptyBox("unknown 队列为空");
    return e("div", null,
      moduleHeader(m),
      e("div", { class: "facts" }, ...facts),
      e("div", { class: "grid-2" },
        card("职责与边界", null, e("div", { class: "module-desc" }, m.desc), e("div", { class: "mt8" }, moduleRefs(m)), e("div", { class: "mt8" }, moduleBoundary(m))),
        card("配置摘要（只读）", null, e("div", { class: "kv-grid" },
          kv("对账等待", "ReconcileStep 轮询 executed / not_executed / in_progress"),
          kv("接管冻结", "takeover 信号/状态命中即暂停窗口，不转 unknown"),
          kv("unknown 处置", "ops 角色；先写审计再更新记录与步骤"),
          kv("合并操作", "终态 unknown 任务：takeover → resolve → release")
        ), e("div", { class: "mt8" }, moduleBoundary(m)))
      ),
      e("div", { class: "mt10" }, card("活动接管（" + state.takeovers.length + "）", chip("HandoffView", "outline", "sm"), takeoverNodes)),
      e("div", { class: "mt10" }, card("unknown 队列（" + state.unknown.length + "）", chip("待处置优先", "outline", "sm"), unknownNodes)),
      e("div", { class: "mt10" }, moduleAudit(["reconcile", "takeover", "estop"], 10))
    );
  }

  function renderReadonlyActionInline(taskId) {
    if (readOnly() || !taskId) return null;
    const allowed = canReadonlyCheck();
    return actionButton("只读核对 get_ticket", "readonly-check", { taskId }, { sm: true, disabled: !allowed || Boolean(state.busy["ro:" + taskId]), title: allowed ? "只读工具；不落任务与记忆；写审计" : "需要值班/运维角色" });
  }

  function renderSituationModule(m) {
    const d = state.situationDetail || {};
    const legacy = state.situation || {};
    const legacyRows = Object.entries(legacy).map(([k, v]) => {
      const rec = v || {};
      return [
        e("span", { class: "mono tiny" }, k),
        e("span", { class: "mono tiny" }, rec.source || "—"),
        e("span", { class: "mono tiny" }, rec.entity_id || "—"),
        rec.trimmed ? chip("已摘要化", "violet", "sm") : chip("完整", "ok", "sm"),
        e("span", { class: "tiny" }, rec.trimmed ? "仅元数据（sensitivity " + (rec.sensitivity || "—") + "）" : shortText(rec.last_event_type || rec.detail || rec, 70)),
        e("span", { class: "tiny mono" }, fmtTime(rec.last_seen_ms))
      ];
    });
    const sitRows = (arr, fields) => (arr || []).map((x) => fields.map((f) => e("td", { class: "tiny" + (f.mono ? " mono" : "") }, f.get(x))));
    const renderList = (title, arr, fields, emptyText) => card(title, chip(String((arr || []).length), "outline", "sm"), (arr || []).length ? simpleTable(fields.map((f) => f.label), sitRows(arr, fields), emptyText, { compact: true }) : emptyBox(emptyText));
    const trimmedCount = d.trimmed_count || 0;
    const facts = [
      fact("revision", d.revision !== undefined ? d.revision : "—", "态势快照版本"),
      fact("系统", (d.systems || []).length, "Systems"),
      fact("实体", (d.entities || []).length, "Entities"),
      fact("异常", (d.anomalies || []).length, "Anomalies"),
      fact("依赖边", (d.edges || []).length, "Edges"),
      fact("已裁剪", trimmedCount, "超敏感度摘要化")
    ];
    const fieldsSystems = [
      { label: "system_id", mono: true, get: (x) => x.system_id || "—" },
      { label: "name", get: (x) => x.name || "—" },
      { label: "owner", get: (x) => (x.owner_dept || x.owner || "—") },
      { label: "health", get: (x) => statusBadge(x.health || x.status || "—") },
      { label: "sensitivity", get: (x) => chip(x.sensitivity || "—", "outline", "sm") },
      { label: "stale", get: (x) => String(Boolean(x.stale)) }
    ];
    const fieldsEntities = [
      { label: "entity", mono: true, get: (x) => (x.entity_id || "—") },
      { label: "type", get: (x) => x.entity_type || "—" },
      { label: "system", mono: true, get: (x) => x.system_id || "—" },
      { label: "state / anomalies", get: (x) => statusBadge(x.health || x.status || "—") },
      { label: "anomaly_count", get: (x) => String(x.anomaly_count !== undefined ? x.anomaly_count : "—") },
      { label: "sensitivity", get: (x) => chip(x.sensitivity || "—", "outline", "sm") }
    ];
    const fieldsAnomalies = [
      { label: "anomaly", mono: true, get: (x) => x.anomaly_id || "—" },
      { label: "entity", mono: true, get: (x) => (x.entity_id || x.entity_type || "—") },
      { label: "status", get: (x) => statusBadge(x.status || "—") },
      { label: "summary", get: (x) => shortText(x.summary || x.title || "—", 60) },
      { label: "sensitivity", get: (x) => chip(x.sensitivity || "—", "outline", "sm") }
    ];
    const fieldsEdges = [
      { label: "from", mono: true, get: (x) => x.from || x.from_ref || "—" },
      { label: "to", mono: true, get: (x) => x.to || x.to_ref || "—" },
      { label: "type", get: (x) => x.edge_type || x.type || "—" },
      { label: "sensitivity", get: (x) => chip(x.sensitivity || "—", "outline", "sm") }
    ];
    const memRows = state.memories.map((mm) => [
      e("span", { class: "mono tiny" }, (mm.kind || mm.memory_kind || "—") + " / " + (mm.category || "—")),
      e("span", { class: "tiny break" }, shortText(mm.summary || mm.text || "—", 90)),
      e("span", { class: "tiny mono" }, mm.scope || "—"),
      chip(mm.sensitivity || "—", "info", "sm"),
      statusBadge(mm.status || mm.admission || mm.state || "—"),
      e("span", { class: "tiny mono" }, mm.source_ref || mm.ref || mm.memory_id || "—")
    ]);
    return e("div", null,
      moduleHeader(m),
      e("div", { class: "facts" }, ...facts),
      trimmedCount > 0 ? e("div", { class: "alert warn mb10" }, "敏感度裁剪：当前视图有 " + trimmedCount + " 条对象超敏感度上限，已按服务端规则摘要化（仅保留存在/健康/异常计数）。") : null,
      e("div", { class: "grid-2" },
        card("职责与边界", null, e("div", { class: "module-desc" }, m.desc), e("div", { class: "mt8" }, moduleRefs(m)), e("div", { class: "mt8" }, moduleBoundary(m))),
        card("查询口径（只读）", null, e("div", { class: "kv-grid" },
          kv("generated_at", fmtTime(d.generated_at)),
          kv("counts", jsonText(d.counts || {})),
          kv("anomaly_counts", jsonText(d.anomaly_counts || {})),
          kv("stale_count", String(d.stale_count !== undefined ? d.stale_count : "—")),
          kv("trimmed_count", String(trimmedCount)),
          kv("dept", (state.identity && state.identity.dept_id) || "—")
        ), e("div", { class: "mt8" }, moduleBoundary(m)))
      ),
      e("div", { class: "mt10" }, card("态势对象（裁剪后映射）", chip("服务端裁剪为准", "outline", "sm"),
        legacyRows.length ? simpleTable(["key", "source", "entity", "状态", "详情", "last_seen"], legacyRows, "暂无态势映射", { compact: true }) : emptyBox("暂无态势对象")
      )),
      e("div", { class: "grid-2 mt10" },
        renderList("系统", d.systems, fieldsSystems, "暂无系统"),
        renderList("实体", d.entities, fieldsEntities, "暂无实体")
      ),
      e("div", { class: "grid-2 mt10" },
        renderList("异常", d.anomalies, fieldsAnomalies, "暂无异常"),
        renderList("依赖边", d.edges, fieldsEdges, "暂无依赖边")
      ),
      e("div", { class: "mt10" }, card("记忆（" + state.memories.length + "）", chip("候选不参与检索 · 不含自由文本原文", "outline", "sm"),
        memRows.length ? simpleTable(["kind / category", "摘要", "scope", "敏感度", "状态", "来源引用"], memRows, "暂无记忆", { compact: true }) : emptyBox("当前视图无记忆记录或已裁剪")
      )),
      e("div", { class: "mt10" }, moduleAudit(["situation", "memory"], 8))
    );
  }

  function filteredAudit() {
    const f = state.auditFilter;
    const kw = (f.keyword || "").trim().toLowerCase();
    return (state.audit.records || []).filter((r) => {
      if (f.event_type && r.event_type !== f.event_type) return false;
      if (f.task_id && !String(r.task_id || "").includes(f.task_id.trim())) return false;
      if (kw) {
        const hay = [r.audit_id, r.event_type, r.decision, r.task_id, r.touchpoint_id, r.detail, r.principal && r.principal.user_id, r.requester_id].join(" ").toLowerCase();
        if (!hay.includes(kw)) return false;
      }
      return true;
    }).sort((a, b) => (b.seq || 0) - (a.seq || 0));
  }

  function renderAuditModule(m) {
    const chain = state.audit.chain || {};
    const all = state.audit.records || [];
    const types = Array.from(new Set(all.map((r) => r.event_type).filter(Boolean))).sort();
    const ifType = new Set(["intent", "approval", "command", "receipt", "reconcile", "takeover", "estop", "admin", "auth", "funnel", "situation", "memory"]);
    for (const t of types) ifType.add(t);
    const rows = filteredAudit();
    if (!state.auditFocus && rows.length) state.auditFocus = rows[0].audit_id;
    const selected = all.find((r) => r.audit_id === state.auditFocus) || rows[0] || null;
    const valid = chain.valid === true;
    const chainBar = e("div", { class: "card", dataset: { chainValid: valid ? "true" : "false" } },
      e("div", { class: "row wrap" },
        e("span", { class: "chain-valid " + (valid ? "ok" : "danger") }, "valid=" + String(valid)),
        e("span", { class: "mono tiny" }, "count " + (chain.count !== undefined ? chain.count : all.length)),
        e("span", { class: "mono tiny" }, "broken_seq " + (chain.broken_seq !== undefined ? chain.broken_seq : "—")),
        e("span", { class: "mono tiny break" }, "last_hash " + shortHash(chain.last_hash || chain.last_record_hash || "")),
        e("span", { class: "spacer" }),
        chip("链校验以服务端 /audit Verify 为准", "outline", "sm")
      )
    );
    const filterBar = e("div", { class: "toolbar mb10" },
      e("label", { class: "field-label-sm", for: "audit-filter-type" }, "event_type"),
      e("select", {
        id: "audit-filter-type", class: "select",
        onChange: (ev) => { state.auditFilter.event_type = ev.target.value; renderApp(); }
      }, [["", "全部类型"]].concat(Array.from(ifType).sort().map((t) => [t, t])).map(([val, label]) => {
        const o = e("option", { value: val }, label); o.selected = state.auditFilter.event_type === val; return o;
      })),
      e("label", { class: "field-label-sm", for: "audit-filter-task" }, "task_id"),
      e("input", {
        id: "audit-filter-task", class: "input sm", type: "text", placeholder: "按 task_id 过滤", value: state.auditFilter.task_id,
        onChange: (ev) => { state.auditFilter.task_id = ev.target.value; renderApp(); }
      }),
      e("label", { class: "field-label-sm", for: "audit-filter-keyword" }, "关键词"),
      e("input", {
        id: "audit-filter-keyword", class: "input sm", type: "text", placeholder: "decision / detail / principal", value: state.auditFilter.keyword,
        onChange: (ev) => { state.auditFilter.keyword = ev.target.value; renderApp(); }
      }),
      actionButton("清空筛选", "clear-audit-filters", null, { sm: true })
    );
    const tableRows = rows.slice(0, 150).map((r) => e("tr", {
      class: "clickable" + (selected && selected.audit_id === r.audit_id ? " selected" : ""),
      dataset: { auditId: r.audit_id },
      onClick: () => { state.auditFocus = r.audit_id; renderApp(); }
    },
      e("td", { class: "mono tiny" }, "#" + (r.seq || "")),
      e("td", { class: "mono tiny" }, fmtTime(r.timestamp_ms)),
      e("td", { class: "mono tiny" }, r.audit_id || "—"),
      e("td", { class: "mono tiny" }, (r.event_type || "—") + " / " + (r.decision || "—")),
      e("td", { class: "mono tiny break" }, r.task_id || "—"),
      e("td", { class: "mono tiny" }, r.touchpoint_id || "—"),
      e("td", { class: "tiny break" }, (r.principal && r.principal.user_id) || r.requester_id || "—"),
      e("td", { class: "tiny break" }, shortText(r.detail || "", 70))
    ));
    const evidence = selected ? card("证据详情 · " + selected.audit_id, chip("已选中", "info", "sm"),
      e("div", { class: "kv-grid" },
        kv("audit_id", selected.audit_id, true), kv("seq", String(selected.seq), true), kv("timestamp", fmtTime(selected.timestamp_ms)),
        kv("event_type / decision", (selected.event_type || "—") + " / " + (selected.decision || "—")),
        kv("dept_id / requester_id", (selected.dept_id || "—") + " / " + (selected.requester_id || "—")),
        kv("task / run / step", (selected.task_id || "—") + " / " + (selected.run_id || "—") + " / " + (selected.step_id || "—"), true),
        kv("touchpoint_id", selected.touchpoint_id || "—", true),
        kv("principal", selected.principal ? [(selected.principal.user_id || ""), (selected.principal.agent_id || ""), (selected.principal.client_id || "")].filter(Boolean).join(" · ") : "—"),
        kv("jti / act_chain", (selected.jti || "—") + " / " + ((selected.act_chain || []).join(" → ") || "—"), true),
        kv("args_digest", selected.args_digest || "—", true), kv("result_digest", selected.result_digest || "—", true),
        kv("idempotency_key", selected.idempotency_key || "—", true),
        kv("receipt_id", selected.receipt_id || "—", true), kv("approval_ticket_id", selected.approval_ticket_id || "—", true),
        kv("policy_version", selected.policy_id_version || "—", true), kv("trace_id", selected.trace_id || "—", true),
        kv("model_profile", selected.model_profile || "—", true), kv("token_usage / cost_usd", (selected.token_usage || 0) + " / " + (selected.cost_usd || 0)),
        kv("prev_hash", selected.prev_hash || "—", true), kv("record_hash", selected.record_hash || "—", true),
        kv("archived", String(Boolean(selected.archived)))
      ),
      e("div", { class: "q-label mt10" }, "DETAIL"),
      monoList(selected.detail || "—")
    ) : card("证据详情", null, emptyBox("选择一条审计记录查看证据"));
    return e("div", null,
      moduleHeader(m),
      chainBar,
      e("div", { class: "mt10" }, filterBar),
      e("div", { class: "stack" },
        card("审计记录（" + rows.length + " 条匹配 / 共 " + all.length + " 条）", chip("点击行选中证据", "outline", "sm"),
          e("div", { class: "table-wrap" },
            e("table", { class: "table compact", id: "audit-table" },
              e("thead", null, e("tr", null, ["seq", "时间", "audit_id", "event / decision", "task", "touchpoint", "principal", "detail"].map((h) => e("th", null, h)))),
              e("tbody", { id: "audit-table-body" }, tableRows.length ? tableRows : e("tr", null, e("td", { colspan: 8 }, e("div", { class: "empty" }, "没有符合条件的审计记录"))))
            )
          )
        ),
        evidence
      ),
      e("div", { class: "mt10" }, card("回执证据摘要", routeButton("命令与回执模块 →", "module", "command-receipt", { sm: true }),
        simpleTable(["receipt", "task", "tool", "decision/outcome", "验签", "对账", "幂等"], (state.receipts || []).slice(0, 8).map((r) => [
          e("span", { class: "mono tiny" }, r.receipt_id || "—"), e("span", { class: "mono tiny" }, r.task_id || "—"), e("span", { class: "mono tiny" }, r.tool_name || "—"),
          e("span", { class: "mono tiny" }, (r.decision || "—") + "/" + (r.outcome || "—")),
          badge(r.signature_status || (r.signature_valid ? "verified" : "unverified"), r.signature_valid ? "ok" : "warn"),
          badge(r.reconcile_status || "—", statusTone(r.reconcile_status)),
          r.idempotency_hit ? chip("幂等命中", "warn", "sm") : "—"
        ]), "暂无回执", { compact: true })
      ))
    );
  }

  function renderStorageModule(m) {
    const p = state.pipeline || {};
    const connections = p.connections || [];
    const consumers = p.consumers || {};
    const acked = p.acked_cursors || {};
    const stats = p.stats || {};
    const latest = p.latest_seq || 0;
    const facts = [
      fact("传输模式", p.transport_mode || "—", "南向 gRPC 绑定"),
      fact("身份提供方", p.identity_provider || "—", "北向 IdP / 控制面"),
      fact("冷启动", p.cold_start ? "进行中" : "已结束", "forced " + String(Boolean(p.cold_start_forced))),
      fact("连接", connections.length, "活跃 gRPC 连接"),
      fact("信用 / backlog", (p.credit !== undefined ? p.credit : "—") + " / " + (p.backlog !== undefined ? p.backlog : "—"), p.credit_action || "—"),
      fact("吊销证书", p.revoked_certs !== undefined ? p.revoked_certs : 0, "CRL/吊销表")
    ];
    const statRows = Object.entries(stats).sort((a, b) => a[0].localeCompare(b[0])).map(([k, v]) => [e("span", { class: "mono tiny" }, k), e("span", { class: "mono" }, String(v))]);
    const consumerRows = Object.entries(consumers).map(([k, v]) => [
      e("span", { class: "mono tiny" }, k), e("span", { class: "mono" }, String(v)), e("span", { class: "mono" }, String(acked[k] !== undefined ? acked[k] : "—")),
      e("span", { class: "mono" }, String(Math.max(0, Number(latest) - Number(v))))
    ]);
    const connRows = connections.map((c) => [
      e("span", { class: "mono tiny" }, c.touchpoint_id || "—"), statusBadge(c.state || "—"),
      e("span", { class: "mono tiny" }, c.connection_id || "—"),
      e("span", { class: "mono tiny" }, String(c.lag_ms !== undefined ? c.lag_ms + "ms" : "—")),
      e("span", { class: "mono tiny" }, String(c.queue_depth !== undefined ? c.queue_depth : "—") + " / " + String(c.credits_remaining !== undefined ? c.credits_remaining : "—")),
      e("span", { class: "mono tiny" }, fmtClock(c.last_heartbeat_ms)),
      e("span", { class: "mono tiny" }, String(c.acked_command_seq !== undefined ? c.acked_command_seq : "—")),
      e("span", { class: "tiny break" }, c.cert_identity || "—")
    ]);
    const access = state.registry.touchpoint_access || {};
    const expected = access.expected_touchpoints || [];
    return e("div", null,
      moduleHeader(m),
      e("div", { class: "facts" }, ...facts),
      e("div", { class: "grid-2" },
        card("职责与边界", null, e("div", { class: "module-desc" }, m.desc), e("div", { class: "mt8" }, moduleRefs(m)), e("div", { class: "mt8" }, moduleBoundary(m))),
        card("运行时配置（只读快照）", null, e("div", { class: "kv-grid" },
          kv("transport_mode", p.transport_mode || "—", true),
          kv("identity_provider", p.identity_provider || "—", true),
          kv("cold_start / forced", String(Boolean(p.cold_start)) + " / " + String(Boolean(p.cold_start_forced)), true),
          kv("expected_touchpoints", (p.expected_touchpoints || []).join(", ") || "—", true),
          kv("credit / credit_action", (p.credit !== undefined ? p.credit : "—") + " / " + (p.credit_action || "—"), true),
          kv("revoked_certs", String(p.revoked_certs !== undefined ? p.revoked_certs : 0)),
          kv("latest_seq / backlog", latest + " / " + (p.consumer_backlog || 0), true),
          kv("白名单 / 已发现", expected.length + " / " + (state.registry.touchpoints || []).length)
        ), e("div", { class: "mt8" }, moduleBoundary(m)))
      ),
      e("div", { class: "mt10" }, card("触点连接（" + connections.length + "）", routeButton("部署与运维配置 →", "manage", "ops-config", { sm: true }),
        simpleTable(["touchpoint", "state", "connection_id", "lag", "queue / credit", "心跳", "acked_seq", "cert_identity"], connRows, "暂无连接", { compact: true })
      )),
      e("div", { class: "grid-2 mt10" },
        card("消费者游标", null, simpleTable(["consumer", "cursor", "acked", "落后"], consumerRows, "暂无消费者", { compact: true })),
        card("网关统计（只读）", null, simpleTable(["metric", "value"], statRows, "暂无统计", { compact: true }))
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
      default: return e("div", null, viewHead("管理与配置", "", []));
    }
  }

  function gateSideCard(pageId) {
    const children = [];
    children.push(e("div", { class: "gate-card" },
      e("div", { class: "card-title" }, "eval.Gate · 策略/变更受控入口", chip("受控", "outline", "sm")),
      e("div", { class: "card-sub mt6" }, "控制台只读预览门禁步骤与候选摘要；策略、模型档位、预算与资产发布必须由 platform_ops 经控制面强制过 eval.Gate 执行，控制台不直接写运行时。"),
      e("div", { class: "gate-steps" },
        [["1", "候选提交", "草稿/候选摘要与变更绑定"], ["2", "eval.Gate 评测", "用例通过率 + 零容忍失败检查"], ["3", "版本化下发", "仅 platform_ops 受控执行"]].map(([n, t, d]) => e("div", { class: "gate-step" }, e("span", { class: "gate-num" }, n), e("div", null, e("b", null, t), d)))
      )
    ));
    if (readOnly()) {
      children.push(e("div", { class: "note mt8" }, "auditor 只读视图：不提供 Gate 受控入口按钮。"));
    } else if (canOps()) {
      children.push(e("div", { class: "row wrap mt10" },
        actionButton("打开 Gate 弹窗", "open-gate", { gate: pageId }, { cls: "primary", sm: true }),
        e("span", { class: "tiny muted" }, "ops 受控入口（只读核对）")
      ));
    } else {
      children.push(e("div", { class: "alert info mt8" }, "只读可见：L3 管理页对 security_oncall / domain_owner 等角色只读展示；Gate 弹窗受控入口仅具备 ops 角色可打开。"));
    }
    children.push(e("div", { class: "row wrap mt8" },
      routeButton("策略与触发", "manage", "policy", { sm: true }),
      routeButton("资产与发布门禁", "manage", "assets", { sm: true }),
      routeButton("部署与运维配置", "manage", "ops-config", { sm: true })
    ));
    return card("受控入口", null, e("div", { class: "stack" }, ...children));
  }

  function manageLayout(mainNodes, sideNodes) {
    return e("div", { class: "timeline-layout" },
      e("div", { class: "stack" }, ...mainNodes),
      e("div", { class: "timeline-side" }, ...sideNodes)
    );
  }

  function manageHeader(m, extra) {
    return viewHead("管理 · " + m.name, "第三层 · 管理与配置 · " + m.desc + "（只读展示；变更经服务端受控门禁流程）", [
      chip(readOnly() ? "只读视图" : (canOps() ? "ops · 受控入口可用" : "只读可见"), readOnly() ? "violet" : (canOps() ? "ok" : "outline"), "sm"),
      routeButton("总图 →", "map", "", { sm: true })
    ]);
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
    const rows = triggers.map((g) => [
      e("span", { class: "mono tiny" }, g.trigger_id), e("span", { class: "mono tiny" }, g.policy_version),
      e("span", { class: "mono" }, String(g.count)),
      e("span", { class: "tiny break" }, Array.from(g.skills).join(", ") || "—"),
      e("span", { class: "tiny mono" }, Array.from(g.depts).join(", ") || "—"),
      chip(g.max_sens || "—", "info", "sm"),
      e("span", { class: "tiny" }, Object.entries(g.statuses).map(([k, v]) => k + ":" + v).join(" · ")),
      e("span", { class: "tiny mono" }, fmtTime(g.last_ms))
    ]);
    const main = [
      card("触发策略（由真实任务观测派生）", chip("只读", "outline", "sm"),
        simpleTable(["trigger_id", "policy_version", "任务数", "观测 skills", "部门", "最大敏感度", "状态分布", "最近触发"], rows, "暂无任务触发记录（触发策略由服务端 core.json 配置）", { compact: true })
      ),
      card("漏斗与触发计数", null, e("div", { class: "facts" },
        fact("l1_entered", f.l1_entered || 0, "L1 入口"), fact("l1_passed", f.l1_passed || 0, "L1 通过"),
        fact("triggered", f.triggered || 0, "触发"), fact("estop_blocked", f.estop_blocked || 0, "急停阻断"),
        fact("takeover_blocked", f.takeover_blocked || 0, "接管阻断"), fact("dropped", (f.dropped_no_rule_match || 0) + (f.dropped_threshold_not_met || 0) + (f.dropped_storm_suppression || 0) + (f.trigger_no_match || 0), "丢弃")
      )),
      card("策略字段与生命周期（只读口径）", null,
        e("div", { class: "kv-grid" },
          kv("dept_id / source", "触发作用域与事件源绑定"),
          kv("target_skill", "目标 skill 与版本由服务端绑定"),
          kv("wakeup_quota", "三层唤醒配额与预算上限"),
          kv("max_sensitivity", "触发任务敏感度上限"),
          kv("budget", "五维预算（tools / wall / tokens / cost / wakeups）"),
          kv("policy_version", "策略版本化并写审计")
        ),
        e("div", { class: "row wrap mt8" },
          chip("1 候选摘要", "outline", "sm"), chip("2 eval.Gate 评测", "outline", "sm"), chip("3 版本化下发", "outline", "sm"), chip("4 审计与回滚", "outline", "sm")
        )
      ),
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
    const main = [
      card("已观测模型档位映射（由任务派生）", chip("只读", "outline", "sm"),
        simpleTable(["tier → profile", "任务数", "skills", "示例任务"], models.map((g) => [
          e("span", { class: "mono tiny" }, g.key), e("span", { class: "mono" }, String(g.count)),
          e("span", { class: "tiny break" }, Array.from(g.skills).join(", ") || "—"),
          e("span", { class: "tiny mono" }, g.tasks.slice(0, 3).join(", "))
        ]), "暂无任务模型档位记录", { compact: true })
      ),
      card("当前身份敏感度与能力协商", null, e("div", { class: "kv-grid" },
        kv("subject / dept", (id.subject || "—") + " / " + (id.dept_id || "—")),
        kv("roles", roles().join(" / ") || "无"),
        kv("max_sensitivity", id.max_sensitivity || "S0", true),
        kv("streaming / approval_ui / push", String(Boolean(caps.streaming)) + " / " + String(Boolean(caps.approval_ui)) + " / " + String(Boolean(caps.push))),
        kv("max_message_bytes", String(caps.max_message_bytes || "—")),
        kv("degradations", (state.degradations || []).length ? state.degradations.map((d) => d.capability + ":" + d.from + "→" + d.to).join("；") : "无")
      )),
      card("网关边界与合规口径（只读）", null,
        e("div", { class: "module-desc" }, "模型提供方、允许主机白名单、DLP 守卫与出站凭证拦截均由服务端配置与执行；控制台只显示已观测映射与当前身份上限，不展示或修改密钥。"),
        e("div", { class: "mt8" }, moduleBoundary({ boundary: "生产模式强制 provider=anspire、HTTPS 与主机白名单；S2/S3 默认摘要化；模型资产发布需过 eval.Gate。" }))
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
        e("span", { class: "mono tiny" }, t.task_id), statusBadge(t.status),
        e("span", { class: "mono tiny" }, (t.used_tool_calls || 0) + " / " + (b.max_tool_calls !== undefined ? b.max_tool_calls : "—")),
        e("span", { class: "mono tiny" }, (t.token_usage || 0) + " / " + (b.max_tokens !== undefined ? b.max_tokens : "—")),
        e("span", { class: "mono tiny" }, (t.cost_usd || 0) + " / " + (b.max_cost_usd !== undefined ? b.max_cost_usd : "—")),
        e("span", { class: "mono tiny" }, b.max_wall_time_ms !== undefined ? b.max_wall_time_ms + "ms" : "—"),
        e("span", { class: "tiny break" }, t.budget_reason || "—"),
        routeButton("时间线", "timeline", t.task_id, { sm: true })
      ];
    });
    const main = [
      card("预算概览", null, e("div", { class: "facts" },
        fact("预算暂停任务", waiting.length, "waiting_budget"),
        fact("累计 tokens", totalTokens.toLocaleString("en-US"), "可见任务"),
        fact("累计成本 USD", totalCost.toFixed(4), "模型/推理计费"),
        fact("超限策略", "pause", "默认暂停续批（配置可改）")
      )),
      waiting.length ? card("预算暂停任务", chip("等待延期审批 / 终止", "warn", "sm"),
        e("div", { class: "stack" }, waiting.map((t) => e("div", { class: "tool-item" },
          e("div", { class: "tool-head" }, e("span", { class: "tool-name" }, t.task_id), statusBadge(t.status)),
          e("div", { class: "tool-desc" }, (t.budget_reason || "预算超限") + " · 暂停于 " + fmtTime(t.budget_paused_at_ms) + " · 已延期 " + (t.budget_extension_count || 0) + " 次")
        )))
      ) : card("预算暂停任务", null, emptyBox("当前没有 waiting_budget 任务")),
      card("任务预算与用量（只读）", chip("按任务展示", "outline", "sm"),
        simpleTable(["task_id", "状态", "tool_calls", "tokens", "cost_usd", "max_wall_time", "暂停原因", "入口"], rows, "暂无任务预算记录", { compact: true })
      ),
      card("五维预算口径（只读）", null, e("div", { class: "kv-grid" },
        kv("max_tool_calls", "任务工具调用上限"),
        kv("max_wall_time_ms", "任务墙钟时间上限"),
        kv("max_tokens", "模型 token 上限"),
        kv("max_cost_usd", "成本上限（USD）"),
        kv("max_wakeups", "唤醒配额上限"),
        kv("on_exceeded", "默认 pause：暂停并等待续批/终止")
      ))
    ];
    return e("div", null, manageHeader(m), manageLayout(main, [gateSideCard("budget")]));
  }

  function renderRolesPage(m) {
    const me = (state.identity || {}).subject || "—";
    const currentRoles = roles();
    const p = perms();
    const rows = ROLE_MATRIX.map((r) => [
      e("span", { class: "mono tiny" }, r.role), " ",
      e("span", { class: "tiny break" }, r.scope),
      e("span", { class: "tiny break" }, r.actions),
      e("span", { class: "tiny" }, r.estop),
      e("span", { class: "tiny" }, r.gate),
      currentRoles.includes(r.role) ? chip("当前身份", "ok", "sm") : e("span", { class: "muted tiny" }, "—")
    ]).map((r) => r.filter((c) => c !== " "));
    const ladder = e("div", { class: "sens-ladder" }, SENS_LEVELS.map((lv) => e("div", { class: "sens-step" + (state.identity && state.identity.max_sensitivity === lv.code ? " current" : "") },
      e("b", null, lv.code), e("span", null, lv.desc)
    )));
    const main = [
      e("div", { class: "readonly-banner" }, chip("角色只读", "violet"), e("span", null, "角色从 IdP 令牌重建，服务端按 core.json 的 security.control.roles 与 approvers 校验；控制台不提供角色写入口。auditor 为只读角色，无任何业务写操作与急停权限。")),
      card("角色矩阵（6 角色）", chip("只读", "outline", "sm"),
        e("div", { class: "table-wrap" },
          e("table", { class: "matrix" },
            e("thead", null, e("tr", null, ["角色", "权限范围", "典型动作", "急停", "Gate / L3", "当前身份"].map((h) => e("th", null, h)))),
            e("tbody", null, rows.map((cells) => e("tr", null, cells.map((c) => e("td", null, c)))))
          )
        )
      ),
      e("div", { class: "grid-2" },
        card("敏感度阶梯 S0–S3", null, ladder, e("div", { class: "note mt8" }, "当前身份 " + me + " 上限 " + ((state.identity && state.identity.max_sensitivity) || "S0") + "；超限对象由服务端摘要化（trimmed=true）。")),
        card("当前身份权限（server.welcome.permissions）", null, e("div", { class: "kv-grid" },
          kv("subject", me), kv("roles", currentRoles.join(" / ") || "无"), kv("dept", (state.identity && state.identity.dept_id) || "—"),
          kv("estop_global", String(Boolean(p.estop_global))), kv("estop_local", String(Boolean(p.estop_local))),
          kv("takeover", String(Boolean(p.takeover))), kv("ops", String(Boolean(p.ops))),
          kv("approver", String(Boolean(p.approver))), kv("auditor / read_only", String(Boolean(p.auditor)) + " / " + String(Boolean(p.read_only)))
        ), e("div", { class: "alert info mt8" }, "全局急停安全优先：任何已认证的非 auditor 身份均可触发全局急停并写审计；解除仍需急停角色。"))
      )
    ];
    return e("div", null, manageHeader(m), manageLayout(main, [gateSideCard("roles")]));
  }

  function renderAssetsPage(m) {
    const tps = state.registry.touchpoints || [];
    const skillRows = [];
    const toolRows = [];
    for (const tp of tps) {
      for (const sk of (tp.skills || [])) {
        skillRows.push([
          e("span", { class: "mono tiny" }, (sk.skill_id || "skill") + "@" + (sk.version || "—")),
          e("span", { class: "mono tiny" }, tp.touchpoint_id || "—"),
          e("span", { class: "tiny break" }, sk.purpose || sk.name || "—"),
          pillList(sk.permissions || []),
          chip("S " + (sk.sensitivity || "—"), "info", "sm"),
          e("span", { class: "tiny break mono" }, (sk.bound_tools || []).join(", ") || "—"),
          e("span", { class: "mono tiny" }, shortHash(sk.digest)),
          stringOrDash((sk.history_versions || []).join(", "))
        ]);
      }
      for (const tl of (tp.tools || [])) {
        toolRows.push([
          e("span", { class: "mono tiny" }, tl.name || "—"),
          e("span", { class: "mono tiny" }, tp.touchpoint_id || "—"),
          sideEffectBadge(tl.side_effect),
          chip("S " + (tl.sensitivity || "—"), "info", "sm"),
          pillList(tl.permissions || []),
          String(Boolean(tl.idempotent)),
          e("span", { class: "tiny break" }, shortDescription(tl.description))
        ]);
      }
    }
    const main = [
      card("资产概览（注册表驱动）", chip("只读", "outline", "sm"), e("div", { class: "facts" },
        fact("触点", tps.length, "运行时注册表"),
        fact("skills", skillRows.length, "触点侧加载"),
        fact("tools", toolRows.length, "工具契约"),
        fact("whitelist", ((state.registry.touchpoint_access || {}).expected_touchpoints || []).length, "expected_touchpoints")
      )),
      card("触点侧 Skill 摘要（" + skillRows.length + "）", chip("发布必经 eval.Gate", "outline", "sm"),
        simpleTable(["skill", "touchpoint", "用途", "permissions", "敏感度", "bound_tools", "digest", "历史版本"], skillRows, "注册表暂无 skill", { compact: true })
      ),
      card("工具契约摘要（" + toolRows.length + "）", null,
        simpleTable(["tool", "touchpoint", "side_effect", "敏感度", "permissions", "幂等", "描述"], toolRows, "注册表暂无 tool", { compact: true })
      ),
      card("eval.Gate 受控发布说明", null, e("div", { class: "gate-steps" },
        [["1", "候选提交", "资产登记草稿与候选摘要"], ["2", "eval.Gate 评测", "通过率与零容忍失败检查"], ["3", "版本化发布", "仅 platform_ops 受控执行，失败写审计"]].map(([n, t, d]) => e("div", { class: "gate-step" }, e("span", { class: "gate-num" }, n), e("div", null, e("b", null, t), d)))
      ), e("div", { class: "note mt8" }, "控制台不直接登记/提交/发布资产；受控入口用于查看门禁说明与当前注册表资产。"))
    ];
    return e("div", null, manageHeader(m), manageLayout(main, [gateSideCard("assets")]));
  }

  function stringOrDash(v) {
    return v ? e("span", { class: "tiny mono" }, v) : e("span", { class: "muted" }, "—");
  }

  function shortDescription(v) {
    return shortText(v || "—", 70);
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
      fact("已连接", connectedCount, entries.filter((x) => x.status === "active").length ? "注册表状态 active" : "等待注册"),
      fact("注册表触点", (state.registry.touchpoints || []).length, "运行时注册"),
      fact("被拒总数", access.rejected_total !== undefined ? access.rejected_total : 0, "hello/register/mtls 拒绝"),
      fact("连接数", connections.length, "南向 gRPC 连接"),
      fact("吊销证书", p.revoked_certs !== undefined ? p.revoked_certs : 0, "证书吊销表")
    ];
    const accessRows = entries.map((x) => [
      e("span", { class: "mono tiny" }, x.touchpoint_id || "—"),
      e("span", { class: "tiny mono" }, x.owner_dept || "—"),
      e("span", { class: "tiny mono" }, x.scope || "—"),
      x.whitelisted ? chip("白名单", "ok", "sm") : chip("未在白名单", "danger", "sm"),
      x.in_registry ? chip("已注册", "info", "sm") : chip("未注册", "outline", "sm"),
      statusBadge(x.status || "—"),
      e("span", { class: "mono tiny" }, (x.tools_count || 0) + " tools / " + (x.skills_count || 0) + " skills"),
      e("span", { class: "mono tiny" }, (x.manifest_version || "—") + (x.warnings && x.warnings.length ? " · warn " + x.warnings.length : "")),
      e("span", { class: "mono tiny" }, String(x.rejected_count || 0)),
      e("span", { class: "tiny break" }, x.last_reject_reason ? ((x.last_reject_decision || "") + " · " + x.last_reject_reason + (x.last_reject_at_ms ? " · " + fmtClock(x.last_reject_at_ms) : "")) : "—")
    ]);
    const rejectRows = rejections.map((r) => [
      e("span", { class: "tiny mono" }, fmtTime(r.timestamp_ms)),
      e("span", { class: "mono tiny" }, r.touchpoint_id || "（未绑定触点）"),
      e("span", { class: "mono tiny" }, r.decision || "—"),
      e("span", { class: "tiny break" }, r.reason || "—"),
      e("span", { class: "mono tiny" }, r.audit_id || "—")
    ]);
    const connRows = connections.map((c) => [
      e("span", { class: "mono tiny" }, c.touchpoint_id || "—"), statusBadge(c.state || "—"), e("span", { class: "mono tiny" }, c.connection_id || "—"),
      e("span", { class: "mono tiny" }, String(c.lag_ms !== undefined ? c.lag_ms + "ms" : "—")),
      e("span", { class: "mono tiny" }, String(c.queue_depth !== undefined ? c.queue_depth : "—") + " / " + String(c.credits_remaining !== undefined ? c.credits_remaining : "—")),
      e("span", { class: "mono tiny" }, fmtClock(c.last_heartbeat_ms)),
      e("span", { class: "tiny break" }, c.cert_identity || "—")
    ]);
    const statRows = Object.entries(stats).sort((a, b) => a[0].localeCompare(b[0])).map(([k, v]) => [e("span", { class: "mono tiny" }, k), e("span", { class: "mono" }, String(v))]);
    const consumerRows = Object.entries(consumers).map(([k, v]) => [e("span", { class: "mono tiny" }, k), e("span", { class: "mono" }, String(v)), e("span", { class: "mono" }, String(acked[k] !== undefined ? acked[k] : "—")), e("span", { class: "mono" }, String(Math.max(0, Number(latest) - Number(v))))]);
    const main = [
      e("div", { class: "facts" }, ...facts),
      card("触点接入（expected_touchpoints 白名单，注册表驱动）", chip("只读", "outline", "sm"),
        e("div", { class: "module-desc" }, "白名单来自 core.json 的 expected_touchpoints；每个触点的注册/连接状态由运行时注册表驱动；被拒原因来自网关审计（hello_rejected / register_rejected / mtls_rejected 等）。"),
        e("div", { class: "mt8" }, e("div", { class: "table-wrap" },
          e("table", { class: "table compact", id: "touchpoint-access-table" },
            e("thead", null, e("tr", null, ["touchpoint_id", "owner_dept", "scope", "白名单", "注册表", "状态", "能力", "Manifest / 告警", "被拒次数", "最近被拒原因"].map((h) => e("th", null, h)))),
            e("tbody", null, accessRows.length ? accessRows.map((r) => e("tr", null, r.map((c) => e("td", null, c)))) : e("tr", null, e("td", { colspan: 10 }, e("div", { class: "empty" }, "暂无触点接入配置"))))
          )
        )),
        e("div", { class: "section-title mt12" }, e("h3", null, "最近拒绝记录（" + rejections.length + "）")),
        simpleTable(["时间", "touchpoint_id", "decision", "原因", "audit_id"], rejectRows, "暂无被拒记录", { compact: true })
      ),
      card("运行时配置与连接", chip("只读快照", "outline", "sm"),
        e("div", { class: "kv-grid" },
          kv("transport_mode / identity_provider", (p.transport_mode || "—") + " / " + (p.identity_provider || "—")),
          kv("cold_start / forced", String(Boolean(p.cold_start)) + " / " + String(Boolean(p.cold_start_forced))),
          kv("expected_touchpoints", (p.expected_touchpoints || []).join(", ") || "—", true),
          kv("credit / action / backlog", (p.credit !== undefined ? p.credit : "—") + " / " + (p.credit_action || "—") + " / " + (p.backlog !== undefined ? p.backlog : "—")),
          kv("consumer_backlog", String(p.consumer_backlog || 0)),
          kv("revoked_certs", String(p.revoked_certs !== undefined ? p.revoked_certs : 0))
        ),
        e("div", { class: "mt8" }, simpleTable(["touchpoint", "state", "connection_id", "lag", "queue / credit", "心跳", "cert_identity"], connRows, "暂无连接", { compact: true }))
      ),
      e("div", { class: "grid-2" },
        card("消费者游标", null, simpleTable(["consumer", "cursor", "acked", "落后"], consumerRows, "暂无消费者", { compact: true })),
        card("网关统计", null, simpleTable(["metric", "value"], statRows, "暂无统计", { compact: true }))
      )
    ];
    return e("div", null, manageHeader(m), manageLayout(main, [gateSideCard("ops-config")]));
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
    const affected = affectedTasksForEstop(sc, sc === "global" ? "" : f.target);
    const pendingApprovals = (state.approvals || []).filter((a) => effectiveApprovalStatus(a) === "pending" && affected.some((t) => t.task_id === a.task_id));
    const already = findEstop(sc, sc === "global" ? "" : f.target);
    const scopeMeta = [
      { scope: "global", label: "全局急停", desc: "所有域、所有触点、所有在途任务、未决审批与全部触发策略", role: "estop_global" },
      { scope: "dept", label: "域急停", desc: "按 dept_id 取消/阻断该部门的在途任务、未决审批与触发", role: "estop_local" },
      { scope: "touchpoint", label: "触点急停", desc: "取消/阻断该触点相关任务、主动触发与命令执行", role: "estop_local" },
      { scope: "task", label: "任务急停", desc: "取消指定在途任务及其未决审批", role: "estop_local" }
    ];
    const scopeCards = scopeMeta.map((x) => {
      const ok = scopeAllowed(x.scope);
      const targetVal = x.scope === "global" ? "" : (x.scope === sc ? f.target : estopTargetFor(x.scope, ""));
      const active = Boolean(findEstop(x.scope, targetVal));
      return e("button", {
        type: "button", class: "scope-card" + (x.scope === sc ? " selected" : "") + (ok ? "" : " disabled") + (active ? " active-estop" : ""),
        dataset: { action: "estop-scope", scope: x.scope }, disabled: !ok,
        title: ok ? "选择 " + x.label : "当前身份无此范围权限"
      },
        e("div", { class: "scope-top" },
          e("span", null, e("span", { class: "scope-name" }, x.label), e("span", { class: "scope-code" }, x.scope)),
          ok ? (active ? chip("已生效", "danger", "sm") : chip("可用", "ok", "sm")) : chip("无权限", "outline", "sm")
        ),
        e("div", { class: "scope-target" }, x.scope === "global" ? "全部范围 · 无目标" : (x.scope === sc ? (targetVal || "未选择目标") : (x.scope === "dept" ? "按 dept_id" : (x.scope === "touchpoint" ? "选择触点" : "选择在途任务")))),
        e("div", { class: "scope-foot" }, e("span", { class: "scope-role" }, x.role), e("span", { class: "tiny muted" }, x.role === "estop_global" ? "非 auditor 安全回退" : "local 角色"))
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
        e("label", { class: "field-label-sm", for: "estop-target" }, "目标触点 touchpoint_id"),
        e("select", {
          id: "estop-target", class: "select wide", disabled: !allowed,
          onChange: (ev) => { f.target = ev.target.value; state.estopForm.target = ev.target.value; renderModal(); }
        }, options.length ? options.map((id) => { const o = e("option", { value: id }, id); o.selected = f.target === id; return o; }) : [e("option", { value: "" }, "暂无触点")])
      );
    } else if (sc === "task") {
      const options = state.tasks.filter((t) => !["succeeded", "failed", "canceled", "rejected"].includes(t.status)).map((t) => t.task_id);
      if (f.target && !options.includes(f.target)) options.push(f.target);
      targetControl = e("div", { class: "field" },
        e("label", { class: "field-label-sm", for: "estop-target" }, "目标任务 task_id"),
        e("select", {
          id: "estop-target", class: "select wide", disabled: !allowed,
          onChange: (ev) => { f.target = ev.target.value; state.estopForm.target = ev.target.value; renderModal(); }
        }, options.length ? options.map((id) => { const o = e("option", { value: id }, id); o.selected = f.target === id; return o; }) : [e("option", { value: "" }, "暂无在途任务")])
      );
    } else {
      const depts = Array.from(new Set(state.tasks.map((t) => t.dept_id).filter(Boolean)));
      if (f.target) depts.push(f.target);
      targetControl = e("div", { class: "field" },
        e("label", { class: "field-label-sm", for: "estop-target" }, "目标部门 dept_id"),
        e("select", {
          id: "estop-target", class: "select wide", disabled: !allowed,
          onChange: (ev) => { f.target = ev.target.value; state.estopForm.target = ev.target.value; renderModal(); }
        }, Array.from(new Set(depts)).map((id) => { const o = e("option", { value: id }, id); o.selected = f.target === id; return o; }))
      );
    }
    const activeList = state.estop.length ? e("div", { class: "active-estop-list" }, state.estop.map((r) => {
      const canRelease = scopeAllowed(r.scope);
      return e("div", { class: "active-estop" },
        e("span", null, e("b", null, r.scope + (r.target ? " · " + r.target : "")), " · " + (r.reason || "") + " · " + (r.actor || "") + " · " + fmtClock(r.engaged_at_ms)),
        canRelease ? actionButton("解除", "release-estop", { scope: r.scope, target: r.target || "" }, { sm: true, cls: "danger" }) : chip("无解除权限", "outline", "sm")
      );
    })) : null;
    const meta = scopeMeta.find((x) => x.scope === sc) || scopeMeta[0];
    const targetLabel = sc === "global" ? "全部范围" : (f.target || "未选择");
    const globalBox = sc === "global" ? e("div", { class: "estop-global-confirm" },
      e("b", null, "二次确认 · 范围明示：全局急停"),
      e("div", { class: "tiny" }, "触发后将立即取消全部在途任务与未决审批，并阻断所有新任务触发；影响范围：全部域 / 全部触点 / 全部任务。解除需具备急停角色并显式操作。"),
      e("label", { class: "field-label-sm", for: "estop-confirm-phrase" }, "请输入确认语“" + ESTOP_PHRASE + "”"),
      e("input", {
        id: "estop-confirm-phrase", class: "input wide", type: "text", placeholder: ESTOP_PHRASE, value: f.phrase, autocomplete: "off",
        onInput: (ev) => { f.phrase = ev.target.value; updateEstopConfirmState(); }
      }),
      e("div", { class: "tiny muted" }, "当前输入：" + (f.phrase || "（空）"))
    ) : null;
    const modal = e("div", { class: "estop-modal modal", role: "dialog", "aria-modal": "true", "aria-label": "急停控制" },
      e("div", { class: "modal-head estop-head" },
        e("div", { class: "modal-head-left" },
          e("div", { class: "estop-emblem" }, "!"),
          e("div", null,
            e("h2", { class: "modal-title" }, "急停控制"),
            e("div", { class: "modal-sub" }, "常驻控件 · 任何画面可触发 · 范围 global | dept | touchpoint | task · 全局强确认 + 范围明示")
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
          " · ", chip("roles " + (roles().join("/") || "无"), "outline", "sm"),
          chip("estop_global " + (scopeAllowed("global") ? "可用" : "不可用"), scopeAllowed("global") ? "ok" : "outline", "sm"),
          chip("estop_local " + (scopeAllowed("touchpoint") ? "可用" : "不可用"), scopeAllowed("touchpoint") ? "ok" : "outline", "sm")
        )
      ),
      e("div", { class: "estop-body" },
        e("div", { class: "estop-scopes" },
          e("div", { class: "estop-section-kicker" }, "选择急停范围"),
          ...scopeCards,
          e("div", { class: "note mt6" }, "全局急停安全优先：任何已认证的非 auditor 身份均可触发并写审计（global_fallback 标记）；域/触点/任务急停仍按 estop_local 角色门校验。auditor 严格只读，不含急停。"),
          activeList ? e("div", { class: "estop-section-kicker mt8" }, "当前活动急停") : null,
          activeList
        ),
        e("div", { class: "estop-preview" },
          e("div", { class: "row between wrap" },
            e("div", null,
              e("div", { class: "estop-section-kicker" }, "影响预览 · " + sc),
              e("h3", { class: "preview-title" }, meta.label + " · " + targetLabel)
            ),
            !allowed ? chip("当前身份无此域权限", "outline", "sm") : already ? chip("已生效", "danger", "sm") : chip("待确认", "ok", "sm")
          ),
          e("p", { class: "preview-desc" }, meta.desc),
          e("div", { class: "preview-metrics" },
            e("div", { class: "preview-metric" }, e("div", { class: "k" }, "受影响在途任务"), e("div", { class: "v" }, String(affected.length), e("small", null, "个"))),
            e("div", { class: "preview-metric" }, e("div", { class: "k" }, "未决审批"), e("div", { class: "v" }, String(pendingApprovals.length), e("small", null, "个"))),
            e("div", { class: "preview-metric" }, e("div", { class: "k" }, "已有活动急停"), e("div", { class: "v" }, String(state.estop.length), e("small", null, "条")))
          ),
          e("div", null,
            e("div", { class: "card-sub" }, "受影响在途任务（按 scope / dept_id / touchpoint / task 匹配）"),
            e("div", { class: "affected-list" }, affected.length ? affected.slice(0, 8).map((t) => e("div", { class: "affected-row" },
              e("span", { class: "id" }, t.task_id + " · " + (t.dept_id || "—")),
              e("span", null, statusBadge(t.status), " ", e("span", { class: "tiny muted" }, shortText(t.intent_summary || "", 40)))
            )) : e("div", { class: "affected-row" }, e("span", { class: "tiny muted" }, "无匹配在途任务")))
          ),
          e("div", { class: "estop-form" },
            e("div", { class: "estop-form-row" },
              targetControl,
              e("div", { class: "preview-metric" },
                e("div", { class: "k" }, "所需角色"),
                e("div", { class: "v mono" }, meta.role),
                e("div", { class: "tiny muted" }, meta.role === "estop_global" ? "非 auditor 安全回退 + 审计" : "estop_local 名单")
              )
            ),
            globalBox,
            e("div", { class: "field" },
              e("label", { class: "field-label-sm", for: "estop-reason" }, "急停原因（必填；不得包含令牌、密钥或凭据）"),
              e("input", {
                id: "estop-reason", class: "input wide", type: "text", placeholder: "例：写操作异常扩散，先停止自动执行", value: f.reason, disabled: !allowed,
                onInput: (ev) => { f.reason = ev.target.value; updateEstopConfirmState(); }
              })
            ),
            e("label", { class: "ack-line" },
              e("input", { id: "estop-ack", type: "checkbox", checked: f.ack, disabled: !allowed, onChange: (ev) => { f.ack = ev.target.checked; updateEstopConfirmState(); } }),
              e("span", null, "我已核对范围、目标、影响任务与解除方式；确认触发真实急停（写审计，不自动恢复）")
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
        e("span", null, "急停是常驻安全控件：入口常驻顶栏；触点详情页提供“急停该触点”快捷入口。"),
        e("span", null, "急停不删除事件/审计/态势/记忆，不自动重放；解除需显式操作。")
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
        kv("观测 trigger 数", String(triggers.length)),
        kv("top trigger", triggers.length ? triggers[0].key + " · " + triggers[0].count + " 任务" : "—", true),
        kv("funnel triggered", String(((state.pipeline || {}).funnel || {}).triggered || 0)),
        kv("候选变更", "策略/触发变更仅通过 platform_ops 控制面提交")
      );
    } else if (page === "model") {
      candidate = e("div", { class: "kv-grid" },
        kv("观测模型映射", String(models.length)),
        kv("当前身份上限", ((state.identity || {}).max_sensitivity || "S0")),
        kv("模型档位变更", "经 eval.Gate 评测后由 platform_ops 版本化下发")
      );
    } else if (page === "budget") {
      candidate = e("div", { class: "kv-grid" }, kv("预算暂停任务", String(waiting)), kv("预算变更", "预算/续批经审批与门禁口径执行"));
    } else if (page === "assets") {
      candidate = e("div", { class: "kv-grid" },
        kv("注册表触点", String(tps.length)), kv("skills", String(tps.reduce((s, t) => s + (t.skills || []).length, 0))), kv("tools", String(tps.reduce((s, t) => s + (t.tools || []).length, 0))),
        kv("候选变更", "资产登记/提交/发布仅 platform_ops 受控执行")
      );
    } else if (page === "roles") {
      candidate = e("div", { class: "note" }, "角色来自 IdP 令牌与服务端配置，不通过 eval.Gate 发布；本页 Gate 入口仅作说明。");
    } else {
      candidate = e("div", { class: "kv-grid" },
        kv("白名单触点", String((access.expected_touchpoints || []).filter((x) => x.whitelisted).length)),
        kv("最近被拒", String(access.rejected_total || 0)),
        kv("部署变更", "由 platform_ops 经运维流程执行并写审计")
      );
    }
    return e("div", { class: "modal-backdrop", dataset: { action: "backdrop" } },
      e("div", { class: "modal card-modal", role: "dialog", "aria-modal": "true", "aria-label": "eval.Gate 受控入口" },
        e("div", { class: "modal-head" },
          e("div", { class: "modal-head-left" },
            e("div", { class: "estop-emblem" }, "G"),
            e("div", null,
              e("h2", { class: "modal-title plain" }, "eval.Gate · 受控入口 · " + m.name),
              e("div", { class: "modal-sub plain" }, "控制台只读预览：候选摘要 + 三步门禁说明；不直接发布或写运行时")
            )
          ),
          actionButton("×", "close-modal", null, { cls: "modal-close plain", title: "关闭 Gate 弹窗" })
        ),
        e("div", { class: "modal-body" },
          e("div", { class: "gate-steps" },
            [["1", "候选提交", "绑定候选摘要与资产/策略版本"], ["2", "eval.Gate 评测", "用例通过率 + 零容忍失败检查"], ["3", "版本化下发", "仅 platform_ops 控制面执行并写审计"]].map(([n, t, d]) => e("div", { class: "gate-step" }, e("span", { class: "gate-num" }, n), e("div", null, e("b", null, t), d)))
          ),
          e("div", { class: "q-label" }, "当前候选 / 运行时摘要（真实数据派生）"),
          candidate,
          e("div", { class: "alert info" }, "受控入口说明：控制台不持有控制面管理员令牌；实际发布、预算/模型变更与资产发布须由 platform_ops 在控制面执行并强制过 eval.Gate。此弹窗不提供“模拟发布”按钮。"),
          e("div", { class: "note" }, "L3 管理页对 security_oncall / domain_owner 等角色只读可见；受控入口仅 ops 角色可打开。")
        ),
        e("div", { class: "modal-foot" },
          actionButton("关闭", "close-modal", null, { sm: true, cls: "primary" })
        )
      )
    );
  }

  function renderApp() {
    if (!state.token) return;
    try {
      updateShell();
      const root = $("view-root");
      if (!root) return;
      clearNode(root);
      const ro = readOnlyBanner();
      if (ro) root.appendChild(ro);
      if (state.loadErrors && state.loadErrors.length) {
        root.appendChild(e("div", { class: "alert warn", id: "load-error-banner" },
          "部分数据加载失败（" + state.loadErrors.slice(0, 4).join("，") + (state.loadErrors.length > 4 ? "…" : "") + "）；当前已显示静态拓扑与可用快照，请确认网关地址与页面同源（控制台 REST 仅支持同源）并点击刷新重试。"));
      }
      root.appendChild(renderCurrentView());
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
            e("div", { class: "note mt8" }, "提示：静态拓扑与登录会话未丢失；若持续失败请查看浏览器控制台。")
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
      showToast(scope === "global" ? "全局急停已触发（二次确认通过，审计已记录）" : "急停已触发（" + scope + "）", "ok");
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
      showToast("急停已解除（" + scope + (target ? ":" + target : "") + "）", "ok");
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
      state.conflicts[approvalId] = "缺少 args_digest：请先 break-glass 揭示";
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
      showToast("break-glass 已揭示（audit " + (res.audit_id || "—") + "，60s 内有效）", "ok");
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
      state.unknownError[key] = "处置原因必填";
      renderApp();
      return;
    }
    state.busy["unknown:" + key] = true;
    state.unknownError[key] = "";
    renderApp();
    const takeReason = "combined unknown takeover: " + reason.trim();
    let taken = false;
    try {
      await api("/hub/v1/takeover", { method: "POST", body: { scope: "task", target: taskId, reason: takeReason } });
      taken = true;
      await api("/hub/v1/unknown/resolve", { method: "POST", body: { task_id: taskId, run_id: runId, step_id: stepId, resolution, reason: reason.trim() } });
      await api("/hub/v1/takeover/release", { method: "POST", body: { scope: "task", target: taskId } });
      delete state.unknownReason[key];
      delete state.busy["unknown:" + key];
      showToast("已接管并处置 unknown：" + resolution + "（审计已记录）", "ok");
      await refreshAll();
      renderApp();
    } catch (err) {
      delete state.busy["unknown:" + key];
      if (err.status === 401) return;
      if (taken) {
        try { await api("/hub/v1/takeover/release", { method: "POST", body: { scope: "task", target: taskId } }); } catch (err2) { void err2; }
      }
      if (err.status === 409) state.unknownError[key] = "处置冲突：记录已用不同结论处置或任务状态变化（409 · " + (err.code || "") + "）";
      else if (err.status === 403) state.unknownError[key] = "无权限：" + (err.code || "") + " · " + err.message;
      else if (err.status === 404) state.unknownError[key] = "unknown 记录不存在（404）";
      else state.unknownError[key] = "合并操作失败：" + (err.code ? err.code + " · " : "") + err.message;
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
      if (err.status === 403) msg = "无权限发起接管（服务端 403）：需要 takeover 角色";
      else if (err.status === 409) msg = "任务已终态且无待处置 unknown，不能单独接管（409）；unknown 终态任务请使用“接管并处置 unknown”。";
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
      showToast("已交还控制权，takeover 审计已记录", "ok");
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
      showToast("只读核对完成：" + (res.outcome || "—") + " · 不落记忆", "ok");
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

  function handleAction(el) {
    const act = el.dataset.action;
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
      const target = $("stage-" + el.dataset.stage);
      if (target) target.scrollIntoView({ behavior: "smooth", block: "start" });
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
      setLoginError("请填写北向网关地址（例：https://127.0.0.1:7545）");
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
      baseInput.title = "控制台经页面同源访问北向网关（CSP connect-src 'self'）";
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
