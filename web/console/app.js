(() => {
  "use strict";

  const $ = (id) => document.getElementById(id);

  class ApiError extends Error {
    constructor(status, data) {
      super((data && data.message) || ("HTTP " + status));
      this.status = status;
      this.data = data || {};
      this.code = (data && data.code) || "";
    }
  }

  const state = {
    base: "",
    token: "",
    ws: null,
    wsAttempt: 0,
    wsReconnectTimer: null,
    sessionId: "",
    identity: null,
    permissions: {},
    capabilities: null,
    degradations: [],
    subscriptionId: "",
    view: "overview",
    autoRefresh: true,
    pollTimer: null,
    tickTimer: null,
    refreshSoonTimer: null,
    refreshing: false,
    pendingRefresh: false,
    events: [],
    latestSeq: 0,
    pipeline: {},
    tasks: [],
    approvals: [],
    unknown: [],
    audit: { records: [], chain: null },
    receipts: [],
    taskReceipts: [],
    situation: {},
    situationDetail: null,
    estop: [],
    takeovers: [],
    handoff: null,
    selectedTaskId: "",
    selectedReceiptId: "",
    taskFilter: { status: "", onlyMine: false },
    approvalFilter: "pending",
    auditFilter: { event_type: "", decision: "", task_id: "", keyword: "" },
    receiptFilter: "",
    comments: {},
    cancelReasons: {},
    unknownReasons: {},
    unknownErrors: {},
    cardErrors: {},
    conflicts: {},
    estopForm: { scope: "global", target: "", reason: "" },
    takeoverForm: { scope: "task", target: "", reason: "" },
    formErrors: {},
    busy: {},
    lastActionMessage: "",
  };

  const terminalStatuses = new Set(["succeeded", "failed", "canceled", "rejected"]);

  function e(tag, props, ...children) {
    const el = document.createElement(tag);
    if (props) {
      for (const [k, v] of Object.entries(props)) {
        if (v === null || v === undefined || v === false) {
          continue;
        }
        if (k === "class") {
          el.className = v;
        } else if (k === "text") {
          el.textContent = String(v);
        } else if (k === "dataset") {
          for (const [dk, dv] of Object.entries(v)) {
            el.dataset[dk] = String(dv);
          }
        } else if (k.startsWith("on") && typeof v === "function") {
          el.addEventListener(k.slice(2).toLowerCase(), v);
        } else if (k === "disabled" || k === "checked" || k === "hidden") {
          el[k] = Boolean(v);
        } else if (k === "value") {
          el.value = v;
        } else {
          el.setAttribute(k, String(v));
        }
      }
    }
    for (const c of children.flat(Infinity)) {
      if (c === null || c === undefined || c === false) {
        continue;
      }
      el.appendChild(c instanceof Node ? c : document.createTextNode(String(c)));
    }
    return el;
  }

  function uid() {
    return "console-" + Math.random().toString(36).slice(2) + "-" + Date.now();
  }

  function fmtTime(ms) {
    if (!ms) {
      return "—";
    }
    try {
      return new Date(Number(ms)).toLocaleString("zh-CN", { hour12: false });
    } catch (err) {
      return String(ms);
    }
  }

  function fmtRemaining(ms) {
    if (!ms) {
      return "—";
    }
    const diff = Number(ms) - Date.now();
    if (diff <= 0) {
      return "已过期";
    }
    const total = Math.floor(diff / 1000);
    const h = Math.floor(total / 3600);
    const m = Math.floor((total % 3600) / 60);
    const s = total % 60;
    if (h > 0) {
      return h + "时" + String(m).padStart(2, "0") + "分" + String(s).padStart(2, "0") + "秒";
    }
    return String(m).padStart(2, "0") + "分" + String(s).padStart(2, "0") + "秒";
  }

  function shortText(v, n) {
    if (v === null || v === undefined) {
      return "—";
    }
    const s = typeof v === "string" ? v : JSON.stringify(v);
    if (!s) {
      return "—";
    }
    return s.length > n ? s.slice(0, n) + "…" : s;
  }

  function jsonText(v) {
    if (v === null || v === undefined) {
      return "—";
    }
    if (typeof v === "string") {
      return v;
    }
    try {
      return JSON.stringify(v, null, 2);
    } catch (err) {
      return String(v);
    }
  }

  function kv(k, v, mono) {
    const text = v === null || v === undefined || v === "" ? "—" : String(v);
    return e("div", { class: "kv" },
      e("div", { class: "k" }, k),
      e("div", { class: "v" + (mono ? " mono" : "") }, text)
    );
  }

  function badge(text, kind) {
    return e("span", { class: "badge " + (kind || "") }, text);
  }

  function statusBadge(status) {
    const s = String(status || "unknown");
    let kind = "";
    if (s === "succeeded" || s === "approved" || s === "valid" || s === "resolved_executed") {
      kind = "ok";
    } else if (s === "running" || s === "planning" || s === "received" || s === "dispatched" || s === "acked") {
      kind = "info";
    } else if (s === "waiting_approval" || s === "waiting_input" || s === "waiting_budget" || s === "canceling" || s === "reconciling" || s === "pending" || s === "pending_manual_reconciliation") {
      kind = "warn";
    } else if (s === "failed" || s === "rejected" || s === "canceled" || s === "expired" || s === "denied" || s === "unknown") {
      kind = "danger";
    }
    return badge(s, kind);
  }

  function riskBadge(risk) {
    const r = String(risk || "");
    if (r.indexOf("irreversible") >= 0) {
      return badge("不可逆写 · 双人", "danger");
    }
    if (r.indexOf("reversible") >= 0) {
      return badge("可逆写 · 单人", "warn");
    }
    if (r.indexOf("read") >= 0) {
      return badge("只读", "ok");
    }
    return badge(r || "未知风险", "");
  }

  function card(title, ...children) {
    return e("div", { class: "card" }, title ? e("h3", null, title) : null, ...children);
  }

  function emptyRow(colspan, text) {
    return e("tr", null, e("td", { colspan }, e("div", { class: "empty" }, text)));
  }

  function showToast(msg, kind) {
    const el = $("toast");
    if (!el) {
      return;
    }
    el.textContent = msg;
    el.className = "toast " + (kind || "");
    el.hidden = false;
    window.clearTimeout(showToast.timer);
    showToast.timer = window.setTimeout(() => {
      el.hidden = true;
    }, 3600);
  }

  function setGlobalAlert(msg, kind) {
    const el = $("global-alert");
    if (!el) {
      return;
    }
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
    if (!el) {
      return;
    }
    if (!msg) {
      el.hidden = true;
      el.textContent = "";
      return;
    }
    el.className = "alert error";
    el.textContent = msg;
    el.hidden = false;
  }

  function wsUrlFor(base) {
    let b = String(base || "").trim().replace(/\/+$/, "");
    if (b.startsWith("https://")) {
      b = "wss://" + b.slice(8);
    } else if (b.startsWith("http://")) {
      b = "ws://" + b.slice(7);
    } else if (!b.startsWith("ws://") && !b.startsWith("wss://")) {
      throw new Error("地址需以 http://、https://、ws:// 或 wss:// 开头");
    }
    if (!b.endsWith("/hub/v1/ws")) {
      b += "/hub/v1/ws";
    }
    return b;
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
        if (!settled) {
          settled = true;
          try {
            ws.close();
          } catch (err) {
            void err;
          }
          reject(new Error("连接北向网关超时"));
        }
      }, 8000);
      ws.onopen = () => {
        const hello = {
          v: "hub.v1",
          id: uid(),
          type: "client.hello",
          ts_ms: Date.now(),
          payload: {
            client_id: "console-web",
            client_type: "web",
            locale: "zh",
            idp_token: token,
            capabilities: {
              streaming: true,
              approval_ui: true,
              rich_media: false,
              push: true,
              async: true,
              max_message_bytes: 65536,
            },
          },
        };
        ws.send(JSON.stringify(hello));
      };
      ws.onmessage = (ev) => {
        if (settled) {
          return;
        }
        let env;
        try {
          env = JSON.parse(ev.data);
        } catch (err) {
          return;
        }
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
          try {
            ws.close();
          } catch (e2) {
            void e2;
          }
          reject(err);
        }
      };
      ws.onerror = () => {
        if (!settled) {
          settled = true;
          window.clearTimeout(timer);
          reject(new Error("无法连接北向网关（请检查地址与网络）"));
        }
      };
      ws.onclose = (ev) => {
        if (!settled) {
          settled = true;
          window.clearTimeout(timer);
          if (ev.code === 4401) {
            reject(new Error("认证失败：令牌无效或已过期"));
          } else {
            reject(new Error("北向网关连接已关闭（" + ev.code + "）"));
          }
        }
      };
    });
  }

  function updateWsStatus(kind, text) {
    const el = $("ws-status");
    const txt = $("ws-status-text");
    if (el) {
      el.className = "ws-status " + (kind || "");
    }
    if (txt) {
      txt.textContent = text || "";
    }
  }

  function updateTopbar() {
    const chip = $("identity-chip");
    if (!chip) {
      return;
    }
    chip.replaceChildren();
    if (!state.identity) {
      return;
    }
    const id = state.identity;
    chip.appendChild(e("strong", null, id.subject || "unknown"));
    chip.appendChild(e("span", { class: "muted" }, (id.roles || []).join(",") || "无角色"));
    chip.appendChild(e("span", { class: "muted" }, id.dept_id || "无部门"));
    chip.appendChild(badge("上限 " + (id.max_sensitivity || "S3"), "accent"));
    const hint = $("session-hint");
    if (hint) {
      hint.textContent = state.sessionId ? "会话 " + state.sessionId.slice(0, 18) : "";
    }
  }

  function sendWS(type, payload, id) {
    if (!state.ws || state.ws.readyState !== WebSocket.OPEN) {
      return false;
    }
    state.ws.send(JSON.stringify({
      v: "hub.v1",
      id: id || uid(),
      type,
      ts_ms: Date.now(),
      session_id: state.sessionId,
      payload,
    }));
    return true;
  }

  function subscribeAll() {
    sendWS("subscription.set", {
      topics: ["funnel", "tasks", "approvals", "audit", "situation", "notices"],
      filters: {},
    });
  }

  function attachSocket(ws) {
    state.ws = ws;
    ws.onmessage = (ev) => {
      let env;
      try {
        env = JSON.parse(ev.data);
      } catch (err) {
        return;
      }
      if (!env || !env.type) {
        return;
      }
      if (env.type === "error") {
        const p = env.payload || {};
        if (p.code === "ERR_CN_AUTH_INVALID") {
          sessionExpired("令牌无效或已过期");
        }
        return;
      }
      if (env.type === "subscription.updated") {
        state.subscriptionId = (env.payload && env.payload.subscription_id) || "";
        return;
      }
      if (env.type === "subscription.push" || env.type === "task.progress" || env.type === "task.terminal" ||
          env.type === "approval.request" || env.type === "approval.decided" || env.type === "notice.proactive") {
        scheduleRefreshSoon();
      }
    };
    ws.onclose = (ev) => {
      if (state.ws === ws) {
        state.ws = null;
      }
      if (!state.token) {
        return;
      }
      updateWsStatus("error", "连接已断开");
      if (ev.code === 4401) {
        sessionExpired("会话被服务端拒绝");
        return;
      }
      scheduleReconnect();
    };
    ws.onerror = () => {
      if (state.ws === ws) {
        updateWsStatus("error", "连接异常");
      }
    };
  }

  function scheduleReconnect() {
    if (!state.token || state.wsReconnectTimer) {
      return;
    }
    const delay = Math.min(5000, 500 * Math.pow(2, Math.min(state.wsAttempt, 4)));
    state.wsAttempt += 1;
    state.wsReconnectTimer = window.setTimeout(async () => {
      state.wsReconnectTimer = null;
      if (!state.token) {
        return;
      }
      try {
        const { ws, welcome } = await openSocket(state.base, state.token);
        applyWelcome(welcome, false);
        attachSocket(ws);
        updateWsStatus("connected", "已连接");
        subscribeAll();
        if (state.autoRefresh) {
          refreshAll();
        }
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

  function applyWelcome(welcome, initial) {
    state.sessionId = welcome.session_id || "";
    state.identity = welcome.identity || null;
    state.permissions = welcome.permissions || {};
    state.capabilities = welcome.capabilities || null;
    state.degradations = welcome.degradations || [];
    state.wsAttempt = 0;
    updateTopbar();
    if (initial) {
      state.handoff = null;
      state.takeovers = [];
      $("login-view").hidden = true;
      $("app-view").hidden = false;
    }
  }

  function stopTimers() {
    if (state.pollTimer) {
      window.clearInterval(state.pollTimer);
      state.pollTimer = null;
    }
    if (state.tickTimer) {
      window.clearInterval(state.tickTimer);
      state.tickTimer = null;
    }
    if (state.refreshSoonTimer) {
      window.clearTimeout(state.refreshSoonTimer);
      state.refreshSoonTimer = null;
    }
    if (state.wsReconnectTimer) {
      window.clearTimeout(state.wsReconnectTimer);
      state.wsReconnectTimer = null;
    }
  }

  function startTimers() {
    stopTimers();
    state.pollTimer = window.setInterval(() => {
      if (state.token && state.autoRefresh) {
        refreshAll();
      }
    }, 2000);
    state.tickTimer = window.setInterval(() => {
      tickCountdowns();
    }, 1000);
  }

  function logout(message) {
    state.token = "";
    state.handoff = null;
    state.takeovers = [];
    state.situation = {};
    state.situationDetail = null;
    if (state.ws) {
      try {
        state.ws.onclose = null;
        state.ws.close();
      } catch (err) {
        void err;
      }
      state.ws = null;
    }
    stopTimers();
    setGlobalAlert("");
    const loginView = $("login-view");
    const appView = $("app-view");
    if (loginView) {
      loginView.hidden = false;
    }
    if (appView) {
      appView.hidden = true;
    }
    const tokenInput = $("login-token");
    if (tokenInput) {
      tokenInput.value = "";
    }
    setLoginError(message || "");
    updateWsStatus("", "未连接");
  }

  function sessionExpired(reason) {
    if (!state.token) {
      return;
    }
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
    let resp;
    try {
      resp = await fetch(state.base + path, {
        method: opts.method || "GET",
        headers,
        body,
        cache: "no-store",
      });
    } catch (err) {
      throw new ApiError(0, { code: "NETWORK_ERROR", message: "网络请求失败：" + err.message });
    }
    const text = await resp.text();
    let data = null;
    if (text) {
      try {
        data = JSON.parse(text);
      } catch (err) {
        data = { raw: text };
      }
    }
    if (resp.status === 401) {
      sessionExpired("HTTP 401");
      throw new ApiError(401, data || {});
    }
    if (!resp.ok) {
      throw new ApiError(resp.status, data || {});
    }
    return data;
  }

  function scheduleRefreshSoon() {
    if (!state.token || !state.autoRefresh) {
      return;
    }
    if (state.refreshSoonTimer) {
      return;
    }
    state.refreshSoonTimer = window.setTimeout(() => {
      state.refreshSoonTimer = null;
      refreshAll();
    }, 150);
  }

  async function refreshAll() {
    if (!state.token) {
      return;
    }
    if (state.refreshing) {
      state.pendingRefresh = true;
      return;
    }
    state.refreshing = true;
    try {
      const paths = {
        pipeline: "/hub/v1/pipeline",
        events: "/hub/v1/events?limit=200",
        tasks: "/hub/v1/tasks",
        approvals: "/hub/v1/approvals",
        unknown: "/hub/v1/unknown",
        audit: "/hub/v1/audit?limit=300",
        situation: "/hub/v1/situation",
        estop: "/hub/v1/estop",
        takeover: "/hub/v1/takeover",
        receipts: "/hub/v1/receipts?limit=200",
      };
      if (state.selectedTaskId) {
        paths.taskReceipts = "/hub/v1/receipts?limit=200&task_id=" + encodeURIComponent(state.selectedTaskId);
      }
      const keys = Object.keys(paths);
      const results = await Promise.allSettled(keys.map((k) => api(paths[k])));
      for (let i = 0; i < keys.length; i += 1) {
        const key = keys[i];
        const res = results[i];
        if (res.status !== "fulfilled") {
          if (res.reason && res.reason.status === 401) {
            return;
          }
          continue;
        }
        const data = res.value || {};
        if (key === "pipeline") {
          state.pipeline = data;
        } else if (key === "events") {
          state.events = data.events || [];
          state.latestSeq = data.latest_seq || 0;
        } else if (key === "tasks") {
          state.tasks = data.tasks || [];
        } else if (key === "approvals") {
          state.approvals = data.approvals || [];
        } else if (key === "unknown") {
          state.unknown = data.unknown_queue || [];
        } else if (key === "audit") {
          state.audit = data;
        } else if (key === "situation") {
          state.situationDetail = data;
          state.situation = data.situation || {};
        } else if (key === "estop") {
          state.estop = data.estop || [];
        } else if (key === "takeover") {
          state.takeovers = data.takeovers || [];
        } else if (key === "receipts") {
          state.receipts = data.receipts || [];
        } else if (key === "taskReceipts") {
          state.taskReceipts = data.receipts || [];
        }
      }
      if (!state.selectedReceiptId && state.receipts.length > 0) {
        state.selectedReceiptId = state.receipts[0].receipt_id;
      }
      const active = document.activeElement;
      const typing = active && (active.tagName === "INPUT" || active.tagName === "TEXTAREA" || active.tagName === "SELECT");
      if (!typing) {
        renderCurrent();
      }
    } finally {
      state.refreshing = false;
      if (state.pendingRefresh) {
        state.pendingRefresh = false;
        if (state.autoRefresh) {
          scheduleRefreshSoon();
        }
      }
    }
  }

  function setView(view) {
    state.view = view;
    const titles = {
      overview: "总览",
      events: "事件流",
      tasks: "任务看板",
      approvals: "审批",
      estop: "急停与手动接管",
      audit: "审计与回执",
      unknown: "unknown 队列",
      situation: "态势（最小）",
    };
    const title = $("view-title");
    if (title) {
      title.textContent = titles[view] || view;
    }
    document.querySelectorAll(".nav-item").forEach((btn) => {
      btn.classList.toggle("active", btn.dataset.view === view);
    });
    document.querySelectorAll(".panel").forEach((panel) => {
      panel.hidden = panel.id !== "panel-" + view;
    });
    renderCurrent();
    if (state.token) {
      refreshAll();
    }
  }

  function renderCurrent() {
    if (!state.token) {
      return;
    }
    const banner = $("estop-banner");
    if (banner) {
      const parts = [];
      if (state.estop.length > 0) {
        parts.push("急停生效中：" + state.estop.map((r) => "[" + r.scope + (r.target ? ":" + r.target : "") + "] " + (r.reason || "")).join("；") + " — 自动执行与主动触发已被阻断");
      }
      if (state.takeovers.length > 0) {
        parts.push("手动接管生效中：" + state.takeovers.map((r) => "[" + r.scope + ":" + r.target + "]").join("；") + " — 自动执行与主动触发已暂停");
      }
      if (parts.length > 0) {
        banner.className = state.estop.length > 0 ? "alert error mb10" : "alert warn mb10";
        banner.textContent = parts.join(" | ");
        banner.hidden = false;
      } else {
        banner.hidden = true;
        banner.textContent = "";
      }
    }
    switch (state.view) {
      case "overview":
        renderOverview();
        break;
      case "events":
        renderEvents();
        break;
      case "tasks":
        renderTasks();
        break;
      case "approvals":
        renderApprovals();
        break;
      case "estop":
        renderEstop();
        break;
      case "audit":
        renderAudit();
        break;
      case "unknown":
        renderUnknown();
        break;
      case "situation":
        renderSituation();
        break;
      default:
        renderOverview();
    }
    tickCountdowns();
  }

  function funnelEntries(funnel) {
    const order = ["l1_entered", "l1_passed", "triggered", "estop_blocked", "takeover_blocked", "dropped_no_rule_match", "dropped_threshold_not_met", "dropped_storm_suppression", "trigger_no_match", "wakeup_quota_exceeded"];
    const keys = Object.keys(funnel || {});
    keys.sort((a, b) => {
      const ia = order.indexOf(a);
      const ib = order.indexOf(b);
      if (ia >= 0 || ib >= 0) {
        return (ia < 0 ? 999 : ia) - (ib < 0 ? 999 : ib);
      }
      return a.localeCompare(b);
    });
    return keys.map((k) => [k, funnel[k]]);
  }

  function renderFunnelGrid(funnel) {
    const entries = funnelEntries(funnel);
    if (entries.length === 0) {
      return e("div", { class: "empty" }, "暂无漏斗计数");
    }
    return e("div", { class: "funnel-grid" }, entries.map(([name, val]) => e("div", { class: "funnel-item" },
      e("div", { class: "name" }, name),
      e("div", { class: "val" }, String(val))
    )));
  }

  function statCard(label, value, sub) {
    return e("div", { class: "stat-card" },
      e("div", { class: "stat-label" }, label),
      e("div", { class: "stat-value" }, String(value)),
      sub ? e("div", { class: "stat-sub" }, sub) : null
    );
  }

  function renderOverview() {
    const root = $("panel-overview");
    if (!root) {
      return;
    }
    root.replaceChildren();
    const now = Date.now();
    const pendingApprovals = state.approvals.filter((a) => a.status === "pending" && (!a.expires_at_ms || a.expires_at_ms > now));
    const runningTasks = state.tasks.filter((t) => !terminalStatuses.has(t.status));
    const openUnknown = state.unknown.filter((u) => u.status === "pending_manual_reconciliation");
    const p = state.pipeline || {};
    const creditAction = p.credit_action || "—";
    root.appendChild(e("div", { class: "grid stats" },
      statCard("待审批", pendingApprovals.length, "pending"),
      statCard("非终态任务", runningTasks.length, "共 " + state.tasks.length + " 个任务"),
      statCard("活动急停", state.estop.length, state.estop.length ? "自动执行已阻断" : "无急停"),
      statCard("活动接管", state.takeovers.length, state.takeovers.length ? "自动执行已暂停" : "无接管"),
      statCard("消费积压 backlog", p.backlog === undefined ? "—" : p.backlog, "credit=" + (p.credit === undefined ? "—" : p.credit) + " · " + creditAction),
      statCard("unknown 队列", openUnknown.length, "待人工处置")
    ));

    const id = state.identity || {};
    const perms = state.permissions || {};
    const permLabels = [
      ["estop_global", "全局急停"],
      ["estop_local", "局部急停"],
      ["takeover", "手动接管"],
      ["ops", "运维/unknown 处置"],
      ["approver", "审批人"],
      ["replay", "重放"],
    ];
    root.appendChild(e("div", { class: "grid two" },
      card("当前身份与权限",
        e("div", { class: "kv-grid" },
          kv("主体 subject", id.subject, true),
          kv("部门 dept_id", id.dept_id),
          kv("角色 roles", (id.roles || []).join(", ") || "无"),
          kv("作用域 scope", (id.scope || []).join(", ") || "—"),
          kv("敏感度上限", id.max_sensitivity || "S3"),
          kv("jti", id.jti || "—", true)
        ),
        e("div", { class: "toolbar mt12" },
          permLabels.map(([key, label]) => badge(label + (perms[key] ? " ✓" : " ×"), perms[key] ? "ok" : ""))
        )
      ),
      card("急停与接管状态",
        state.estop.length === 0 && state.takeovers.length === 0
          ? e("div", { class: "empty" }, "当前无活动急停或接管")
          : e("div", null,
            state.estop.map((r) => e("div", { class: "alert warn mb8" },
              "急停 [" + r.scope + (r.target ? ":" + r.target : "") + "] " + (r.reason || "") + " · " + (r.actor || ""))),
            state.takeovers.map((r) => e("div", { class: "alert info mb8" },
              "接管 [" + r.scope + ":" + r.target + "] " + (r.actor || "") + " · " + (r.reason || "")))
          )
      )
    ));

    root.appendChild(card("漏斗关键计数", renderFunnelGrid(p.funnel || {})));

    const recentTasks = state.tasks.slice().sort((a, b) => (b.updated_at_ms || 0) - (a.updated_at_ms || 0)).slice(0, 6);
    const recentEvents = state.events.slice().reverse().slice(0, 6);
    root.appendChild(e("div", { class: "grid two" },
      card("最近任务",
        e("div", { class: "table-wrap" }, e("table", null,
          e("thead", null, e("tr", null, ["task_id", "状态", "意向", "请求人", "更新"].map((h) => e("th", null, h)))),
          e("tbody", null,
            recentTasks.length === 0
              ? emptyRow(5, "暂无任务")
              : recentTasks.map((t) => e("tr", { class: "clickable", onClick: () => { state.selectedTaskId = t.task_id; setView("tasks"); } },
                e("td", { class: "mono" }, t.task_id),
                e("td", null, statusBadge(t.status)),
                e("td", { class: "cell-clip" }, t.intent_summary || "—"),
                e("td", null, t.requester || "—"),
                e("td", { class: "nowrap" }, fmtTime(t.updated_at_ms))
              ))
          )
        ))
      ),
      card("最近事件",
        e("div", { class: "table-wrap" }, e("table", null,
          e("thead", null, e("tr", null, ["seq", "来源", "优先级", "敏感度", "游标", "重放"].map((h) => e("th", null, h)))),
          e("tbody", null,
            recentEvents.length === 0
              ? emptyRow(6, "暂无事件")
              : recentEvents.map((ev) => e("tr", null,
                e("td", null, String(ev.seq)),
                e("td", null, ev.source || "—"),
                e("td", null, priorityBadge(ev.priority)),
                e("td", null, ev.sensitivity || "—"),
                e("td", null, String(ev.cursor)),
                e("td", null, ev.replay ? badge("重放", "info") : "—")
              ))
          )
        ))
      )
    ));
  }

  function priorityBadge(priority) {
    const p = String(priority || "");
    if (p.indexOf("CRITICAL") >= 0 || p.indexOf("HIGH") >= 0) {
      return badge(p, "danger");
    }
    if (p.indexOf("NORMAL") >= 0) {
      return badge(p, "info");
    }
    return badge(p || "—", "");
  }

  function renderEvents() {
    const root = $("panel-events");
    if (!root) {
      return;
    }
    root.replaceChildren();
    const p = state.pipeline || {};
    root.appendChild(e("div", { class: "grid stats" },
      statCard("最新事件 seq", p.latest_seq === undefined ? state.latestSeq : p.latest_seq, "事件日志游标"),
      statCard("consumer backlog", p.backlog === undefined ? "—" : p.backlog, "网关积压"),
      statCard("信用 credit", p.credit === undefined ? "—" : p.credit, "动作 " + (p.credit_action || "—")),
      statCard("冷启动", String(Boolean(p.cold_start)), p.cold_start ? "等待触点注册" : "已结束")
    ));
    root.appendChild(card("漏斗结果（L1 / 触发 / 阻断）", renderFunnelGrid(p.funnel || {})));
    const consumers = p.consumers || {};
    const consumerKeys = Object.keys(consumers).sort();
    const acked = p.acked_cursors || {};
    const ackedKeys = Object.keys(acked).sort();
    root.appendChild(e("div", { class: "grid two" },
      card("消费者游标",
        e("div", { class: "table-wrap" }, e("table", null,
          e("thead", null, e("tr", null, ["消费者", "游标 seq"].map((h) => e("th", null, h)))),
          e("tbody", null,
            consumerKeys.length === 0
              ? emptyRow(2, "暂无消费者游标")
              : consumerKeys.map((k) => e("tr", null, e("td", { class: "mono" }, k), e("td", null, String(consumers[k]))))
          )
        ))
      ),
      card("触点确认游标（acked）",
        e("div", { class: "table-wrap" }, e("table", null,
          e("thead", null, e("tr", null, ["事件源", "acked cursor"].map((h) => e("th", null, h)))),
          e("tbody", null,
            ackedKeys.length === 0
              ? emptyRow(2, "暂无确认游标")
              : ackedKeys.map((k) => e("tr", null, e("td", null, k), e("td", null, String(acked[k]))))
          )
        ))
      )
    ));
    const rows = state.events.slice().reverse();
    const table = e("table", null,
      e("thead", null, e("tr", null, ["seq", "接收时间", "来源", "event_type", "优先级", "敏感度", "触点", "游标", "重放", "详情"].map((h) => e("th", null, h)))),
      e("tbody", null,
        rows.length === 0
          ? emptyRow(10, "暂无事件")
          : rows.map((ev) => e("tr", null,
            e("td", null, String(ev.seq)),
            e("td", { class: "nowrap" }, fmtTime(ev.received_at_ms)),
            e("td", null, ev.source || "—"),
            e("td", null, ev.event_type || "—"),
            e("td", null, priorityBadge(ev.priority)),
            e("td", null, badge(ev.sensitivity || "—", ev.sensitivity === "S2" || ev.sensitivity === "S3" ? "warn" : "info")),
            e("td", null, ev.touchpoint_id || "—"),
            e("td", null, String(ev.cursor)),
            e("td", null, ev.replay ? badge("重放", "info") : "—"),
            e("td", { class: "cell-clip" }, ev.trimmed ? badge("已按敏感度摘要裁剪", "warn") : shortText(ev.payload || {}, 160))
          ))
      )
    );
    root.appendChild(card("事件流（实时/轮询）", e("div", { class: "table-wrap" }, table)));
  }

  function renderTasks() {
    const root = $("panel-tasks");
    if (!root) {
      return;
    }
    root.replaceChildren();
    const statusOptions = ["", "received", "planning", "running", "waiting_approval", "waiting_input", "waiting_budget", "canceling", "succeeded", "failed", "canceled", "rejected"];
    const statusSelect = e("select", {
      id: "task-filter-status",
      onChange: (ev) => {
        state.taskFilter.status = ev.target.value;
        renderTasks();
      },
    }, statusOptions.map((s) => {
      const opt = e("option", { value: s }, s === "" ? "全部状态" : s);
      opt.selected = state.taskFilter.status === s;
      return opt;
    }));
    const mineBox = e("input", { id: "task-filter-mine", type: "checkbox" });
    mineBox.checked = Boolean(state.taskFilter.onlyMine);
    mineBox.addEventListener("change", (ev) => {
      state.taskFilter.onlyMine = ev.target.checked;
      renderTasks();
    });
    root.appendChild(e("div", { class: "card" },
      e("div", { class: "toolbar" },
        e("span", { class: "muted" }, "筛选"),
        statusSelect,
        e("label", { class: "toggle" }, mineBox, e("span", null, "只看我请求的")),
        e("span", { class: "tiny" }, "任务视图已按敏感度与权限裁剪；点击行查看详情")
      )
    ));
    const me = state.identity ? state.identity.subject : "";
    const list = state.tasks.filter((t) => {
      if (state.taskFilter.status && t.status !== state.taskFilter.status) {
        return false;
      }
      if (state.taskFilter.onlyMine && t.requester !== me) {
        return false;
      }
      return true;
    });
    const table = e("table", null,
      e("thead", null, e("tr", null, ["task_id", "状态", "意向", "请求人", "部门", "敏感度", "接管", "对账/unknown", "更新时间"].map((h) => e("th", null, h)))),
      e("tbody", null,
        list.length === 0
          ? emptyRow(9, "没有符合条件的任务")
          : list.map((t) => e("tr", {
            class: "clickable" + (state.selectedTaskId === t.task_id ? " selected" : ""),
            dataset: { taskId: t.task_id },
            onClick: () => {
              state.selectedTaskId = t.task_id;
              state.taskReceipts = [];
              renderTasks();
              refreshAll();
            },
          },
            e("td", { class: "mono" }, t.task_id),
            e("td", null, statusBadge(t.status), t.trimmed ? badge("已裁剪", "warn") : null),
            e("td", { class: "cell-clip" }, t.intent_summary || "—"),
            e("td", null, t.requester || "—"),
            e("td", null, t.dept_id || "—"),
            e("td", null, t.max_sensitivity || "—"),
            e("td", null, (t.taken_over || t.takeover_active) ? badge("接管中", "warn") : "—"),
            e("td", null, t.unknown_reconciliation ? badge("unknown", "danger") : (t.reconciled ? badge("reconciled", "ok") : badge("待对账", ""))),
            e("td", { class: "nowrap" }, fmtTime(t.updated_at_ms))
          ))
      )
    );
    root.appendChild(card("任务列表", e("div", { class: "table-wrap" }, table)));
    const selected = state.tasks.find((t) => t.task_id === state.selectedTaskId);
    if (!selected) {
      root.appendChild(card("任务详情", e("div", { class: "empty" }, state.selectedTaskId ? "任务不存在或无权查看" : "点击任务行查看详情")));
      return;
    }
    root.appendChild(renderTaskDetail(selected));
  }

  function renderTaskDetail(t) {
    const wrap = e("div", { class: "grid" });
    const me = state.identity ? state.identity.subject : "";
    const perms = state.permissions || {};
    const canCancel = !terminalStatuses.has(t.status) && (me === t.requester || Boolean(perms.ops));
    const reasonKey = t.task_id;
    const reasonInput = e("input", {
      type: "text",
      placeholder: "取消理由（可选）",
      value: state.cancelReasons[reasonKey] || "",
      onInput: (ev) => {
        state.cancelReasons[reasonKey] = ev.target.value;
      },
    });
    const cancelBtn = e("button", {
      type: "button",
      class: "btn danger",
      disabled: !canCancel || Boolean(state.busy["cancel:" + t.task_id]),
      onClick: async () => {
        await cancelTask(t, state.cancelReasons[reasonKey] || "");
      },
    }, "取消任务");
    const headerCard = card(null,
      e("div", { class: "card-head" },
        e("div", null,
          e("h3", { class: "mono inline-title" }, t.task_id),
          " ",
          statusBadge(t.status),
          t.takeover_active || t.taken_over ? badge("手动接管", "warn") : null,
          t.takeover_paused ? badge("工作流已暂停", "warn") : null,
          t.trimmed ? badge("敏感度裁剪", "warn") : null
        ),
        e("div", { class: "toolbar" }, reasonInput, cancelBtn)
      ),
      !canCancel && !terminalStatuses.has(t.status) ? e("div", { class: "tiny" }, "当前身份无取消权限（仅请求人或 ops 角色可取消）") : null,
      t.trimmed ? e("div", { class: "alert warn my8" }, "敏感度裁剪：已隐藏 Manifest 明细、步骤参数、计划理由与预期影响（S2/S3 摘要化）") : null,
      e("div", { class: "kv-grid mt10" },
        kv("状态", t.status),
        kv("原因", t.reason),
        kv("意图", t.intent_summary),
        kv("请求人 / 部门", (t.requester || "—") + " / " + (t.dept_id || "—")),
        kv("敏感度上限", t.max_sensitivity),
        kv("run_id", t.run_id, true),
        kv("workflow_id", t.workflow_id, true),
        kv("trigger / policy", (t.trigger_id || "—") + " / " + (t.policy_version || "—")),
        kv("skill_ref", t.skill_ref, true),
        kv("模型", (t.model_tier || "—") + " / " + (t.model_profile || "—")),
        kv("对账状态", "reconciled=" + Boolean(t.reconciled) + " · unknown_reconciliation=" + Boolean(t.unknown_reconciliation)),
        kv("接管", t.taken_over || t.takeover_active ? ((t.taken_over_by || "—") + " @ " + fmtTime(t.taken_over_at_ms) + (t.takeover_reason ? " · " + t.takeover_reason : "")) : "未接管"),
        kv("创建 / 更新", fmtTime(t.created_at_ms) + " / " + fmtTime(t.updated_at_ms)),
        kv("结束时间", fmtTime(t.finished_at_ms))
      )
    );
    wrap.appendChild(headerCard);

    const manifest = t.manifest;
    const manifestCard = card("Manifest 摘要",
      manifest
        ? e("div", { class: "kv-grid" },
          kv("manifest_id", manifest.manifest_id, true),
          kv("manifest_hash", manifest.manifest_hash, true),
          kv("policy_decision / version", (manifest.policy_decision || "—") + " / " + (manifest.policy_version || "—")),
          kv("active_skill_ref", manifest.active_skill_ref, true),
          kv("model_profile / tier", (manifest.model_profile || "—") + " / " + (manifest.model_tier || "—")),
          kv("step_ids", (manifest.step_ids || []).join(", ") || "—"),
          kv("approval_tickets", (manifest.approval_tickets || []).join(", ") || "—"),
          kv("refs", shortText(manifest.refs || [], 240)),
          kv("created_at_ms", fmtTime(manifest.created_at_ms))
        )
        : e("div", { class: "empty" }, t.trimmed ? "Manifest 已按敏感度裁剪" : "暂无 Manifest（任务尚未完成规划或已裁剪）")
    );
    wrap.appendChild(manifestCard);

    const steps = t.steps || [];
    const stepRows = steps.map((st) => e("tr", null,
      e("td", { class: "mono" }, st.step_id),
      e("td", null, st.tool_name || "—"),
      e("td", null, statusBadge(st.status)),
      e("td", null, st.touchpoint_id || "—"),
      e("td", null, st.side_effect || "—"),
      e("td", { class: "mono" }, st.approval_id || "—"),
      e("td", { class: "mono" }, st.receipt_id || "—"),
      e("td", null, (st.decision || "—") + " / " + (st.outcome || "—")),
      e("td", { class: "mono" }, shortText(st.args_digest, 22)),
      e("td", { class: "mono" }, shortText(st.idempotency_key, 22)),
      e("td", null, st.idempotent_replay ? badge("幂等命中", "info") : "—"),
      e("td", { class: "cell-clip" }, st.params !== undefined ? shortText(st.params, 140) : (t.trimmed ? badge("已裁剪", "warn") : "—")),
      e("td", { class: "cell-clip" }, st.plan_reason || st.reason || st.expected_impact || "—")
    ));
    wrap.appendChild(card("步骤（Steps）",
      e("div", { class: "table-wrap" }, e("table", null,
        e("thead", null, e("tr", null, ["step_id", "工具", "状态", "触点", "副作用", "审批", "回执", "决策/结果", "args_digest", "幂等键", "幂等", "参数", "理由/说明"].map((h) => e("th", null, h)))),
        e("tbody", null, stepRows.length ? stepRows : emptyRow(13, t.trimmed ? "步骤明细已裁剪" : "暂无步骤"))
      ))
    ));

    const taskApprovals = state.approvals.filter((a) => a.task_id === t.task_id);
    wrap.appendChild(card("关联审批",
      e("div", { class: "table-wrap" }, e("table", null,
        e("thead", null, e("tr", null, ["approval_id", "工具", "风险", "状态", "审批进度", "过期", "args_digest"].map((h) => e("th", null, h)))),
        e("tbody", null, taskApprovals.length === 0 ? emptyRow(7, "暂无审批") : taskApprovals.map((a) => e("tr", null,
          e("td", { class: "mono" }, a.approval_id),
          e("td", null, a.tool_name),
          e("td", null, riskBadge(a.risk)),
          e("td", null, statusBadge(a.status)),
          e("td", null, (a.approvers || []).length + "/" + a.required_approvals),
          e("td", null, fmtTime(a.expires_at_ms)),
          e("td", { class: "mono" }, shortText(a.args_digest, 26))
        )))
      ))
    ));

    const taskReceipts = state.taskReceipts || [];
    wrap.appendChild(card("回执与对账",
      e("div", { class: "table-wrap" }, e("table", null,
        e("thead", null, e("tr", null, ["receipt_id", "工具", "决策/结果", "签名", "args_digest", "result_digest", "幂等命中", "对账", "余额状态"].map((h) => e("th", null, h)))),
        e("tbody", null, taskReceipts.length === 0 ? emptyRow(9, "暂无回执") : taskReceipts.map((r) => e("tr", null,
          e("td", { class: "mono" }, r.receipt_id),
          e("td", null, r.tool_name || "—"),
          e("td", null, (r.decision || "—") + " / " + (r.outcome || "—")),
          e("td", null, r.signature_valid ? badge("验签通过", "ok") : badge(r.signature_status || "未验签", "danger")),
          e("td", { class: "mono" }, shortText(r.args_digest, 20)),
          e("td", { class: "mono" }, shortText(r.result_digest, 20)),
          e("td", null, r.idempotency_hit || r.idempotent_replay ? badge("命中", "info") : "否"),
          e("td", null, badge(r.reconcile_status || "—", r.reconcile_status === "matched" || r.reconcile_status === "executed" ? "ok" : "warn")),
          e("td", null, r.trimmed ? badge("结果已裁剪", "warn") : shortText(r.result_json || "—", 60))
        )))
      ))
    ));

    const unknowns = t.unknown_records || state.unknown.filter((u) => u.task_id === t.task_id);
    if (unknowns.length > 0) {
      wrap.appendChild(card("对账 unknown 记录",
        e("div", { class: "table-wrap" }, e("table", null,
          e("thead", null, e("tr", null, ["run_id", "step_id", "状态", "结论", "处置人", "原因"].map((h) => e("th", null, h)))),
          e("tbody", null, unknowns.map((u) => e("tr", null,
            e("td", { class: "mono" }, u.run_id),
            e("td", { class: "mono" }, u.step_id),
            e("td", null, statusBadge(u.status)),
            e("td", null, u.resolution || "—"),
            e("td", null, u.resolved_by || "—"),
            e("td", null, u.reason || "—")
          )))
        ))
      ));
    }
    return wrap;
  }

  async function cancelTask(t, reason) {
    const key = "cancel:" + t.task_id;
    if (state.busy[key]) {
      return;
    }
    state.busy[key] = true;
    renderTasks();
    try {
      await api("/hub/v1/tasks/" + encodeURIComponent(t.task_id) + "/cancel", {
        method: "POST",
        body: { reason: reason || "cancel_requested" },
      });
      showToast("已提交取消请求", "ok");
      delete state.cancelReasons[t.task_id];
      await refreshAll();
    } catch (err) {
      if (err.status === 401) {
        return;
      }
      if (err.status === 403) {
        showToast("无权限取消该任务", "error");
      } else if (err.status === 404) {
        showToast("任务不存在或无权查看", "error");
      } else if (err.status === 409) {
        showToast("任务已终态，无法取消（" + (err.data.code || err.message) + "）", "error");
      } else {
        showToast("取消失败：" + err.message, "error");
      }
      await refreshAll();
    } finally {
      delete state.busy[key];
      renderTasks();
    }
  }

  function approvalEffectiveStatus(a) {
    const status = a.status || "";
    if (status === "pending" && a.expires_at_ms && Number(a.expires_at_ms) <= Date.now()) {
      return "expired";
    }
    return status;
  }

  function renderApprovals() {
    const root = $("panel-approvals");
    if (!root) {
      return;
    }
    root.replaceChildren();
    const filters = ["pending", "approved", "rejected", "expired", "canceled", "all"];
    const select = e("select", {
      id: "approval-filter",
      onChange: (ev) => {
        state.approvalFilter = ev.target.value;
        renderApprovals();
      },
    }, filters.map((f) => {
      const opt = e("option", { value: f }, f === "all" ? "全部状态" : f);
      opt.selected = state.approvalFilter === f;
      return opt;
    }));
    root.appendChild(e("div", { class: "card" },
      e("div", { class: "toolbar" },
        e("span", { class: "muted" }, "状态筛选"),
        select,
        e("span", { class: "tiny" }, "审批卡片绑定 approval_id + args_digest；拒绝需填写理由；双人审批显示进度")
      )
    ));
    const me = state.identity ? state.identity.subject : "";
    const perms = state.permissions || {};
    const list = state.approvals
      .slice()
      .sort((a, b) => (b.created_at_ms || 0) - (a.created_at_ms || 0))
      .filter((a) => state.approvalFilter === "all" || approvalEffectiveStatus(a) === state.approvalFilter || Boolean(state.conflicts[a.approval_id]));
    if (list.length === 0) {
      root.appendChild(card(null, e("div", { class: "empty" }, "当前筛选下没有审批")));
      return;
    }
    const grid = e("div", { class: "grid two" });
    for (const a of list) {
      grid.appendChild(renderApprovalCard(a, me, perms));
    }
    root.appendChild(grid);
  }

  function renderApprovalCard(a, me, perms) {
    const id = a.approval_id;
    const status = approvalEffectiveStatus(a);
    const approvers = a.approvers || [];
    const required = Number(a.required_approvals || 1);
    const already = approvers.includes(me);
    const isRequester = me === a.requester;
    const expired = status === "expired" || (a.status === "pending" && a.expires_at_ms && Number(a.expires_at_ms) <= Date.now());
    const conflict = state.conflicts[id] || "";
    const cardError = state.cardErrors[id] || "";
    const busy = Boolean(state.busy[id]);
    const canAct = Boolean(perms.approver) && !isRequester && status === "pending" && !already && !expired && !busy;
    const comment = state.comments[id] || "";
    const hint = [];
    if (!perms.approver) {
      hint.push("当前身份不是审批人（需要 approver 角色或白名单）");
    }
    if (isRequester) {
      hint.push("请求人本人不可审批");
    }
    if (already) {
      hint.push("你已批准，等待其他审批人");
    }
    if (expired) {
      hint.push("审批已过期");
    }
    const commentInput = e("input", {
      type: "text",
      class: "comment",
      placeholder: "审批意见（拒绝时必填）",
      value: comment,
      onInput: (ev) => {
        state.comments[id] = ev.target.value;
        const rejectBtn = ev.target.closest(".approval-card").querySelector("[data-action='reject']");
        if (rejectBtn) {
          rejectBtn.disabled = !canAct || !ev.target.value.trim();
        }
      },
    });
    const approveBtn = e("button", {
      type: "button",
      class: "btn success",
      dataset: { action: "approve" },
      disabled: !canAct,
      onClick: () => decideApproval(a, "approved"),
    }, "批准");
    const rejectBtn = e("button", {
      type: "button",
      class: "btn danger",
      dataset: { action: "reject" },
      disabled: !canAct || !comment.trim(),
      onClick: () => decideApproval(a, "rejected"),
    }, "拒绝");
    const actionsList = (a.actions || []).map((act) => e("li", null,
      (act.approver || "—") + " · " + (act.decision || "—") + (act.comment ? " · " + act.comment : "") + " · " + fmtTime(act.at_ms)
    ));
    return e("div", { class: "approval-card " + status, dataset: { approvalId: id, status } },
      e("div", { class: "approval-top" },
        e("div", null,
          e("div", { class: "approval-tool" }, a.tool_name || "unknown_tool"),
          e("div", { class: "mono muted" }, "approval_id: " + id)
        ),
        e("div", { class: "toolbar" },
          riskBadge(a.risk),
          e("span", { class: "status-slot" }, statusBadge(status)),
          badge("敏感度 " + (a.sensitivity || "S3"), "info")
        )
      ),
      conflict ? e("div", { class: "conflict" }, conflict) : null,
      cardError ? e("div", { class: "conflict" }, cardError) : null,
      e("div", { class: "kv-grid" },
        kv("任务 / 步骤", (a.task_id || "—") + " / " + (a.step_id || "—")),
        kv("请求人 / 部门", (a.requester || "—") + " / " + (a.dept_id || "—")),
        kv("所需人数", required + " 人（已批准 " + approvers.length + "/" + required + "）"),
        kv("审批人", approvers.length ? approvers.join(", ") : "暂无"),
        kv("args_digest", a.args_digest, true),
        kv("幂等键", a.idempotency_key, true),
        kv("策略版本", a.policy_version || "—"),
        kv("过期时间", fmtTime(a.expires_at_ms))
      ),
      e("div", null,
        e("div", { class: "tiny mb4" }, "剩余时间：",
          e("span", { class: "countdown" + (expired ? " expired" : ""), dataset: { expires: String(a.expires_at_ms || 0) } }, fmtRemaining(a.expires_at_ms))
        ),
        e("progress", { class: "progress", max: String(required), value: String(approvers.length) })
      ),
      e("div", { class: "summary-box" },
        "摘要：" + (a.request_summary || "—") + "\n" +
        "影响：" + (a.impact || "—") + "\n" +
        "回滚：" + (a.rollback || "—") + "\n" +
        "副作用：" + (a.side_effect || "—") + " · 风险：" + (a.risk || "—")
      ),
      actionsList.length ? e("div", null,
        e("div", { class: "tiny" }, "审批记录"),
        e("ul", { class: "list-plain" }, actionsList)
      ) : null,
      hint.length ? e("div", { class: "tiny" }, hint.join("；")) : null,
      e("div", { class: "approval-actions" }, commentInput, approveBtn, rejectBtn)
    );
  }

  async function decideApproval(a, decision) {
    const id = a.approval_id;
    const comment = (state.comments[id] || "").trim();
    delete state.cardErrors[id];
    if (decision === "rejected" && !comment) {
      state.cardErrors[id] = "拒绝必须填写理由";
      renderApprovals();
      return;
    }
    if (state.busy[id]) {
      return;
    }
    state.busy[id] = true;
    renderApprovals();
    try {
      const res = await api("/hub/v1/approvals/" + encodeURIComponent(id) + "/decision", {
        method: "POST",
        body: {
          approval_id: id,
          args_digest: a.args_digest,
          decision,
          comment,
          idempotency_key: "ui-" + id + "-" + (state.identity ? state.identity.subject : "u") + "-" + decision + "-" + Date.now(),
        },
      });
      delete state.conflicts[id];
      delete state.comments[id];
      if (decision === "rejected") {
        showToast("已拒绝审批", "ok");
      } else if (res && res.final) {
        showToast("审批已通过并签发凭证", "ok");
      } else {
        const done = res && res.approvers ? res.approvers.length : 0;
        const need = res && res.required_approvals ? res.required_approvals : Number(a.required_approvals || 1);
        showToast("已记录审批进度 " + done + "/" + need, "ok");
      }
      await refreshAll();
    } catch (err) {
      if (err.status === 401) {
        return;
      }
      const code = err.code || "";
      const data = err.data || {};
      if (code === "ERR_CN_APPROVAL_NOT_PENDING") {
        const st = (data.approval && data.approval.status) || "unknown";
        state.conflicts[id] = "审批状态冲突：该审批当前状态为 " + st + "（" + code + "）";
        const local = state.approvals.find((x) => x.approval_id === id);
        if (local && data.approval && data.approval.status) {
          local.status = data.approval.status;
        }
        showToast("审批状态冲突：" + st, "error");
        await refreshAll();
      } else if (code === "ERR_CN_APPROVAL_ARGS_MISMATCH") {
        state.conflicts[id] = "参数摘要冲突：args_digest 与审批记录不一致，请刷新后重试";
        showToast("参数摘要冲突", "error");
        await refreshAll();
      } else if (code === "ERR_CN_APPROVAL_FORBIDDEN" || err.status === 403) {
        state.conflicts[id] = "无审批权限或审批人无效：" + (data.message || err.message);
        showToast("无审批权限", "error");
      } else {
        state.conflicts[id] = "操作失败：" + (code ? code + " · " : "") + (data.message || err.message);
        showToast("审批操作失败", "error");
      }
    } finally {
      delete state.busy[id];
      renderApprovals();
    }
  }

  function canEstop(scope) {
    const perms = state.permissions || {};
    return scope === "global" ? Boolean(perms.estop_global) : Boolean(perms.estop_local);
  }

  function renderEstop() {
    const root = $("panel-estop");
    if (!root) {
      return;
    }
    root.replaceChildren();
    const perms = state.permissions || {};
    root.appendChild(e("div", { class: "alert info" },
      "手动接管后自动执行与主动触发禁用，星核只提供信息、建议与操作单；接管与交还均写 takeover 审计。"));
    const estopForm = state.estopForm;
    const estopScope = e("select", {
      id: "estop-scope",
      onChange: (ev) => {
        estopForm.scope = ev.target.value;
        renderEstop();
      },
    }, [["global", "全局急停"], ["dept", "域急停"], ["touchpoint", "触点急停"], ["task", "任务急停"]].map(([v, label]) => {
      const opt = e("option", { value: v }, label);
      opt.selected = estopForm.scope === v;
      return opt;
    }));
    const estopTarget = e("input", {
      id: "estop-target",
      type: "text",
      placeholder: estopForm.scope === "global" ? "全局急停无需目标" : (estopForm.scope === "dept" ? "dept_id（域）" : "目标 touchpoint_id 或 task_id"),
      value: estopForm.target,
      disabled: estopForm.scope === "global",
      onInput: (ev) => {
        estopForm.target = ev.target.value;
      },
    });
    const estopReason = e("input", {
      id: "estop-reason",
      type: "text",
      placeholder: "急停原因",
      value: estopForm.reason,
      onInput: (ev) => {
        estopForm.reason = ev.target.value;
      },
    });
    const estopAllowed = canEstop(estopForm.scope);
    const estopBtn = e("button", {
      id: "estop-engage-btn",
      type: "button",
      class: "btn danger-solid",
      disabled: !estopAllowed || Boolean(state.busy["estop"]) || (estopForm.scope !== "global" && !estopForm.target.trim()),
      onClick: () => engageEstop(estopForm.scope, estopForm.scope === "global" ? "" : estopForm.target.trim(), estopForm.reason.trim()),
    }, "触发急停");
    const estopList = state.estop.length === 0
      ? e("div", { class: "empty" }, "当前没有活动急停")
      : e("div", { class: "table-wrap" }, e("table", null,
        e("thead", null, e("tr", null, ["范围", "目标", "触发人", "原因", "触发时间", "操作"].map((h) => e("th", null, h)))),
        e("tbody", null, state.estop.map((r) => e("tr", null,
          e("td", null, badge(r.scope, r.scope === "global" ? "danger" : "warn")),
          e("td", { class: "mono" }, r.target || "—"),
          e("td", null, r.actor || "—"),
          e("td", null, r.reason || "—"),
          e("td", null, fmtTime(r.engaged_at_ms)),
          e("td", null, e("button", {
            type: "button",
            class: "btn small",
            disabled: !canEstop(r.scope) || Boolean(state.busy["estop"]),
            onClick: () => releaseEstop(r.scope, r.target || ""),
          }, "解除"))
        )))
      ));
    root.appendChild(card("急停触发与解除", 
      e("div", { class: "toolbar mb10" },
        estopScope, estopTarget, estopReason, estopBtn
      ),
      !estopAllowed ? e("div", { class: "alert warn mb10" }, "当前身份无该范围急停角色权限") : null,
      state.formErrors.estop ? e("div", { class: "alert error mb10" }, state.formErrors.estop) : null,
      estopList
    ));

    const tf = state.takeoverForm;
    const takeoverScope = e("select", {
      id: "takeover-scope",
      onChange: (ev) => {
        tf.scope = ev.target.value;
        renderEstop();
      },
    }, [["task", "任务接管"], ["touchpoint", "舱段/触点接管"]].map(([v, label]) => {
      const opt = e("option", { value: v }, label);
      opt.selected = tf.scope === v;
      return opt;
    }));
    const takeoverTarget = e("input", {
      id: "takeover-target",
      type: "text",
      placeholder: tf.scope === "task" ? "task_id" : "touchpoint_id",
      value: tf.target,
      onInput: (ev) => {
        tf.target = ev.target.value;
      },
    });
    const takeoverReason = e("input", {
      id: "takeover-reason",
      type: "text",
      placeholder: "接管原因",
      value: tf.reason,
      onInput: (ev) => {
        tf.reason = ev.target.value;
      },
    });
    const takeoverAllowed = Boolean(perms.takeover);
    const takeoverBtn = e("button", {
      id: "takeover-engage-btn",
      type: "button",
      class: "btn primary",
      disabled: !takeoverAllowed || Boolean(state.busy["takeover"]) || !tf.target.trim(),
      onClick: () => engageTakeover(tf.scope, tf.target.trim(), tf.reason.trim()),
    }, "发起接管");
    const takeoverList = state.takeovers.length === 0
      ? e("div", { class: "empty" }, "当前没有活动接管")
      : e("div", { class: "table-wrap" }, e("table", null,
        e("thead", null, e("tr", null, ["范围", "目标", "接管人", "原因", "接管时间", "操作"].map((h) => e("th", null, h)))),
        e("tbody", null, state.takeovers.map((r) => e("tr", null,
          e("td", null, badge(r.scope, "warn")),
          e("td", { class: "mono" }, r.target || "—"),
          e("td", null, r.actor || "—"),
          e("td", null, r.reason || "—"),
          e("td", null, fmtTime(r.at_ms)),
          e("td", null, e("button", {
            type: "button",
            class: "btn small",
            disabled: !takeoverAllowed || Boolean(state.busy["takeover"]),
            onClick: () => releaseTakeover(r.scope, r.target || ""),
          }, "交还"))
        )))
      ));
    root.appendChild(card("手动接管与交还",
      e("div", { class: "toolbar mb10" }, takeoverScope, takeoverTarget, takeoverReason, takeoverBtn),
      !takeoverAllowed ? e("div", { class: "alert warn mb10" }, "当前身份无手动接管角色权限（需要 domain_owner 或 oncall）") : null,
      state.formErrors.takeover ? e("div", { class: "alert error mb10" }, state.formErrors.takeover) : null,
      takeoverList
    ));
    const handoff = state.handoff || (state.takeovers.length && state.takeovers[0].handoff) || null;
    root.appendChild(renderHandoff(handoff));
  }

  function renderHandoff(h) {
    if (!h) {
      return card("交接信息", e("div", { class: "empty" }, "触发接管或交还后显示当前态势、未闭环 Step、待审批项与操作单"));
    }
    const situation = (h.situation && h.situation.situation) || {};
    const sitKeys = Object.keys(situation);
    const unclosed = h.unclosed_steps || [];
    const pending = h.pending_approvals || [];
    const sheet = h.operation_sheet || [];
    const suggestions = h.suggestions || [];
    const situationList = sitKeys.length === 0
      ? e("div", { class: "empty" }, "暂无态势条目")
      : e("div", { class: "table-wrap" }, e("table", null,
        e("thead", null, e("tr", null, ["对象", "敏感度", "摘要", "详情"].map((t) => e("th", null, t)))),
        e("tbody", null, sitKeys.map((k) => {
          const item = situation[k] || {};
          const trimmed = Boolean(item.trimmed);
          return e("tr", null,
            e("td", { class: "mono" }, item.entity_id || k),
            e("td", null, badge(item.sensitivity || "S3", "info")),
            e("td", null, trimmed ? badge("S2/S3 摘要化", "warn") : badge("完整", "ok")),
            e("td", { class: "cell-clip" }, trimmed
              ? "entity_id=" + (item.entity_id || "—") + " event_count=" + (item.event_count === undefined ? "—" : item.event_count) + " last_seen_ms=" + (item.last_seen_ms || "—")
              : shortText(item, 180))
          );
        }))
      ));
    const stepTable = (steps, showTask) => e("div", { class: "table-wrap" }, e("table", null,
      e("thead", null, e("tr", null, ["任务", "step_id", "工具", "状态", "审批", "幂等键", "参数/原因"].map((t) => e("th", null, t)))),
      e("tbody", null, steps.length === 0 ? emptyRow(7, "无未闭环 Step") : steps.map((st) => e("tr", null,
        e("td", { class: "mono" }, showTask ? st.task_id || "—" : ""),
        e("td", { class: "mono" }, st.step_id),
        e("td", null, st.tool_name || "—"),
        e("td", null, statusBadge(st.status)),
        e("td", { class: "mono" }, st.approval_id || "—"),
        e("td", { class: "mono" }, shortText(st.idempotency_key, 22)),
        e("td", { class: "cell-clip" }, st.trimmed ? badge("已裁剪", "warn") : shortText(st.params !== undefined ? st.params : (st.reason || "—"), 140))
      )))
    ));
    const pendingTable = pending.length === 0
      ? e("div", { class: "empty" }, "无待审批项")
      : e("div", { class: "table-wrap" }, e("table", null,
        e("thead", null, e("tr", null, ["approval_id", "任务", "工具", "风险", "状态", "进度", "过期"].map((t) => e("th", null, t)))),
        e("tbody", null, pending.map((a) => e("tr", null,
          e("td", { class: "mono" }, a.approval_id),
          e("td", { class: "mono" }, a.task_id),
          e("td", null, a.tool_name),
          e("td", null, riskBadge(a.risk)),
          e("td", null, statusBadge(a.status)),
          e("td", null, (a.approvers || []).length + "/" + a.required_approvals),
          e("td", null, fmtTime(a.expires_at_ms))
        )))
      ));
    return card(null,
      e("div", { class: "card-head" },
        e("h3", null, "交接信息（当前态势 · 未闭环 Step · 待审批项）"),
        e("div", { class: "toolbar" },
          badge(h.scope + ":" + h.target, "accent"),
          e("span", { class: "tiny" }, "生成于 " + fmtTime(h.generated_at_ms))
        )
      ),
      e("div", { class: "handoff" },
        e("div", { class: "section-title" }, e("h3", null, "当前态势"), badge((sitKeys.length) + " 条", "info")),
        situationList,
        e("div", { class: "section-title mt14" }, e("h3", null, "未闭环 Step"), badge(unclosed.length + " 个", unclosed.length ? "warn" : "ok")),
        stepTable(unclosed, true),
        e("div", { class: "section-title mt14" }, e("h3", null, "待审批项"), badge(pending.length + " 个", pending.length ? "warn" : "ok")),
        pendingTable,
        e("div", { class: "section-title mt14" }, e("h3", null, "操作单"), badge(sheet.length + " 项", "info")),
        stepTable(sheet, false),
        e("div", { class: "section-title mt14" }, e("h3", null, "建议")),
        e("ul", { class: "list-plain" }, suggestions.map((s) => e("li", null, s)))
      )
    );
  }

  async function engageEstop(scope, target, reason) {
    if (state.busy.estop) {
      return;
    }
    state.busy.estop = true;
    delete state.formErrors.estop;
    renderEstop();
    try {
      await api("/hub/v1/estop", { method: "POST", body: { scope, target: scope === "global" ? "" : target, reason } });
      showToast("急停已触发（" + scope + "）", "ok");
      state.estopForm = { scope: "global", target: "", reason: "" };
      await refreshAll();
    } catch (err) {
      if (err.status === 401) {
        return;
      }
      state.formErrors.estop = err.status === 403 ? "无权限触发该范围急停（服务端拒绝 403）" : "急停触发失败：" + err.message;
    } finally {
      delete state.busy.estop;
      renderEstop();
    }
  }

  async function releaseEstop(scope, target) {
    if (state.busy.estop) {
      return;
    }
    state.busy.estop = true;
    delete state.formErrors.estop;
    renderEstop();
    try {
      await api("/hub/v1/estop/release", { method: "POST", body: { scope, target: target || "" } });
      showToast("急停已解除", "ok");
      await refreshAll();
    } catch (err) {
      if (err.status === 401) {
        return;
      }
      state.formErrors.estop = err.status === 403 ? "无权限解除该范围急停（服务端拒绝 403）" : "解除急停失败：" + err.message;
    } finally {
      delete state.busy.estop;
      renderEstop();
    }
  }

  async function engageTakeover(scope, target, reason) {
    if (state.busy.takeover) {
      return;
    }
    state.busy.takeover = true;
    delete state.formErrors.takeover;
    renderEstop();
    try {
      const res = await api("/hub/v1/takeover", { method: "POST", body: { scope, target, reason } });
      state.handoff = res.handoff || null;
      showToast("已发起接管，自动执行与主动触发已禁用", "ok");
      state.takeoverForm = { scope, target: "", reason: "" };
      await refreshAll();
    } catch (err) {
      if (err.status === 401) {
        return;
      }
      if (err.status === 403) {
        state.formErrors.takeover = "无权限发起接管（服务端拒绝 403）";
      } else if (err.status === 409) {
        state.formErrors.takeover = "任务已终态，不能接管（409）";
      } else if (err.status === 404) {
        state.formErrors.takeover = "目标不存在（404）";
      } else {
        state.formErrors.takeover = "接管失败：" + err.message;
      }
    } finally {
      delete state.busy.takeover;
      renderEstop();
    }
  }

  async function releaseTakeover(scope, target) {
    if (state.busy.takeover) {
      return;
    }
    state.busy.takeover = true;
    delete state.formErrors.takeover;
    renderEstop();
    try {
      const res = await api("/hub/v1/takeover/release", { method: "POST", body: { scope, target } });
      state.handoff = res.handoff || null;
      showToast("已交还控制权，takeover 审计已记录", "ok");
      await refreshAll();
    } catch (err) {
      if (err.status === 401) {
        return;
      }
      state.formErrors.takeover = err.status === 403 ? "无权限交还接管（服务端拒绝 403）" : "交还失败：" + err.message;
    } finally {
      delete state.busy.takeover;
      renderEstop();
    }
  }

  function renderAudit() {
    const root = $("panel-audit");
    if (!root) {
      return;
    }
    root.replaceChildren();
    const chain = state.audit.chain || {};
    const valid = chain.valid === true;
    root.appendChild(card("审计哈希链校验",
      e("div", { class: "kv-grid" },
        e("div", { class: "kv" },
          e("div", { class: "k" }, "校验结果"),
          e("div", { class: "v", dataset: { chainValid: String(valid) } }, valid ? "valid=true" : "valid=false", " ", badge(valid ? "完整性通过" : "链损坏", valid ? "ok" : "danger"))
        ),
        kv("参与校验记录数", chain.count === undefined ? "—" : chain.count),
        kv("last_hash", chain.last_hash || "—", true),
        kv("cold_before_seq", chain.cold_before_seq === undefined ? "—" : chain.cold_before_seq, true),
        kv("broken_seq / mismatch", chain.broken_seq ? String(chain.broken_seq) + " / " + (chain.mismatch_at || "") : "—")
      )
    ));
    const af = state.auditFilter;
    const records = state.audit.records || [];
    const eventTypes = Array.from(new Set(records.map((r) => r.event_type).filter(Boolean))).sort();
    const typeSelect = e("select", {
      id: "audit-filter-type",
      onChange: (ev) => {
        af.event_type = ev.target.value;
        renderAuditTable();
      },
    }, [""].concat(eventTypes).map((t) => {
      const opt = e("option", { value: t }, t === "" ? "全部类型" : t);
      opt.selected = af.event_type === t;
      return opt;
    }));
    const decisionInput = e("input", {
      id: "audit-filter-decision",
      type: "text",
      placeholder: "decision 筛选",
      value: af.decision,
      onInput: (ev) => {
        af.decision = ev.target.value;
        renderAuditTable();
      },
    });
    const taskInput = e("input", {
      id: "audit-filter-task",
      type: "text",
      placeholder: "task_id 筛选",
      value: af.task_id,
      onInput: (ev) => {
        af.task_id = ev.target.value;
        renderAuditTable();
      },
    });
    const keywordInput = e("input", {
      id: "audit-filter-keyword",
      type: "text",
      placeholder: "关键字（detail/requester）",
      value: af.keyword,
      onInput: (ev) => {
        af.keyword = ev.target.value;
        renderAuditTable();
      },
    });
    const auditCard = card(null,
      e("div", { class: "card-head" },
        e("h3", null, "审计记录查询"),
        e("div", { class: "toolbar" }, typeSelect, decisionInput, taskInput, keywordInput)
      ),
      e("div", { id: "audit-table-slot" })
    );
    root.appendChild(auditCard);
    renderAuditTable();

    const rf = state.receiptFilter;
    const receiptTaskInput = e("input", {
      id: "receipt-filter-task",
      type: "text",
      placeholder: "task_id 筛选",
      value: rf,
      onInput: (ev) => {
        state.receiptFilter = ev.target.value;
        renderReceiptsSection();
      },
    });
    root.appendChild(card(null,
      e("div", { class: "card-head" },
        e("h3", null, "回执详情（签名验证 · args/result digest · 幂等命中 · 对账状态）"),
        e("div", { class: "toolbar" }, receiptTaskInput)
      ),
      e("div", { id: "receipt-section-slot" })
    ));
    renderReceiptsSection();
  }

  function filteredAuditRecords() {
    const af = state.auditFilter;
    const kw = af.keyword.trim().toLowerCase();
    return (state.audit.records || []).filter((r) => {
      if (af.event_type && r.event_type !== af.event_type) {
        return false;
      }
      if (af.decision && String(r.decision || "").toLowerCase().indexOf(af.decision.trim().toLowerCase()) < 0) {
        return false;
      }
      if (af.task_id && String(r.task_id || "").indexOf(af.task_id.trim()) < 0) {
        return false;
      }
      if (kw) {
        const hay = [r.detail, r.requester_id, r.decision, r.task_id, r.event_type, r.principal && r.principal.user_id].join(" ").toLowerCase();
        if (hay.indexOf(kw) < 0) {
          return false;
        }
      }
      return true;
    });
  }

  function renderAuditTable() {
    const slot = $("audit-table-slot");
    if (!slot) {
      return;
    }
    const rows = filteredAuditRecords();
    const table = e("table", null,
      e("thead", null, e("tr", null, ["seq", "时间", "event_type", "decision", "请求人", "主体", "task_id", "approval", "detail", "record_hash"].map((h) => e("th", null, h)))),
      e("tbody", null, rows.length === 0 ? emptyRow(10, "没有符合条件的审计记录") : rows.slice().reverse().map((r) => e("tr", null,
        e("td", null, String(r.seq)),
        e("td", { class: "nowrap" }, fmtTime(r.timestamp_ms)),
        e("td", null, badge(r.event_type || "—", r.event_type === "takeover" ? "accent" : (r.event_type === "estop" ? "danger" : ""))),
        e("td", null, r.decision || "—"),
        e("td", null, r.requester_id || "—"),
        e("td", null, (r.principal && r.principal.user_id) || "—"),
        e("td", { class: "mono" }, r.task_id || "—"),
        e("td", { class: "mono" }, r.approval_ticket_id || "—"),
        e("td", { class: "cell-clip" }, r.detail || "—"),
        e("td", { class: "mono" }, shortText(r.record_hash, 18))
      )))
    );
    slot.replaceChildren(e("div", { class: "tiny mb6" }, "共 " + rows.length + " 条（已按权限过滤）"),
      e("div", { class: "table-wrap" }, table));
  }

  function renderReceiptsSection() {
    const slot = $("receipt-section-slot");
    if (!slot) {
      return;
    }
    const q = state.receiptFilter.trim();
    const list = (state.receipts || []).filter((r) => !q || String(r.task_id || "").indexOf(q) >= 0);
    if (!state.selectedReceiptId && list.length > 0) {
      state.selectedReceiptId = list[0].receipt_id;
    }
    const selected = list.find((r) => r.receipt_id === state.selectedReceiptId) || list[0] || null;
    if (selected && state.selectedReceiptId !== selected.receipt_id) {
      state.selectedReceiptId = selected.receipt_id;
    }
    const table = e("table", null,
      e("thead", null, e("tr", null, ["receipt_id", "task_id", "step", "工具", "类型", "决策/结果", "签名", "幂等命中", "对账", "完成时间"].map((h) => e("th", null, h)))),
      e("tbody", null, list.length === 0 ? emptyRow(10, "暂无回执") : list.map((r) => e("tr", {
        class: "clickable" + (selected && selected.receipt_id === r.receipt_id ? " selected" : ""),
        dataset: { receiptId: r.receipt_id },
        onClick: () => {
          state.selectedReceiptId = r.receipt_id;
          renderReceiptsSection();
        },
      },
        e("td", { class: "mono" }, r.receipt_id),
        e("td", { class: "mono" }, r.task_id),
        e("td", { class: "mono" }, r.step_id),
        e("td", null, r.tool_name || "—"),
        e("td", null, r.kind || "command"),
        e("td", null, (r.decision || "—") + " / " + (r.outcome || "—")),
        e("td", null, r.signature_valid ? badge("验签通过 " + r.signature_status, "ok") : badge(r.signature_status || "未验签", "danger")),
        e("td", null, r.idempotency_hit || r.idempotent_replay ? badge("命中", "info") : "否"),
        e("td", null, badge(r.reconcile_status || "—", r.reconcile_status === "matched" || r.reconcile_status === "executed" ? "ok" : "warn")),
        e("td", { class: "nowrap" }, fmtTime(r.finished_at_ms))
      )))
    );
    const detail = selected
      ? e("div", { class: "mt12" },
        e("div", { class: "section-title" }, e("h3", null, "回执 " + selected.receipt_id), selected.signature_valid ? badge("签名验证通过", "ok") : badge("签名验证失败/未知", "danger")),
        e("div", { class: "kv-grid" },
          kv("task_id / step_id", selected.task_id + " / " + selected.step_id),
          kv("tool_name / kind", (selected.tool_name || "—") + " / " + (selected.kind || "command")),
          kv("decision / outcome", (selected.decision || "—") + " / " + (selected.outcome || "—")),
          kv("签名验证", "valid=" + Boolean(selected.signature_valid) + " · " + (selected.signature_status || "—")),
          kv("args_digest", selected.args_digest, true),
          kv("result_digest", selected.result_digest, true),
          kv("idempotency_key", selected.idempotency_key, true),
          kv("幂等命中", "idempotent_replay=" + Boolean(selected.idempotent_replay) + " · idempotency_hit=" + Boolean(selected.idempotency_hit)),
          kv("对账状态", selected.reconcile_status || "—"),
          kv("副作用", (selected.side_effect ? "true" : "false") + " · " + (selected.side_effect_desc || "—")),
          kv("触点 / 策略版本", (selected.touchpoint_id || "—") + " / " + (selected.policy_version || "—")),
          kv("原因", selected.reason || "—"),
          kv("结果", selected.trimmed ? "已按敏感度裁剪" : shortText(selected.result_json || "—", 500))
        )
      )
      : e("div", { class: "empty mt12" }, "点击回执行查看详情");
    slot.replaceChildren(e("div", { class: "table-wrap" }, table), detail);
  }

  function renderUnknown() {
    const root = $("panel-unknown");
    if (!root) {
      return;
    }
    root.replaceChildren();
    const perms = state.permissions || {};
    root.appendChild(e("div", { class: "alert info" }, "unknown 队列人工处置（ResolveUnknown）：需 ops 角色；先写审计再更新 unknown/步骤/任务状态，同结论幂等、不同结论返回 409。"));
    if (state.unknown.length === 0) {
      root.appendChild(card("unknown 队列", e("div", { class: "empty" }, "当前没有 unknown 记录")));
      return;
    }
    const list = state.unknown.slice().sort((a, b) => (b.created_at_ms || 0) - (a.created_at_ms || 0));
    for (const u of list) {
      const key = u.task_id + "|" + u.run_id + "|" + u.step_id;
      const pending = u.status === "pending_manual_reconciliation";
      const resolution = state.unknownResolutions && state.unknownResolutions[key] ? state.unknownResolutions[key] : "executed";
      const select = e("select", {
        disabled: !pending || !perms.ops,
        dataset: { unknownResolution: key },
        onChange: (ev) => {
          state.unknownResolutions = state.unknownResolutions || {};
          state.unknownResolutions[key] = ev.target.value;
        },
      }, [["executed", "executed（已执行）"], ["not_executed", "not_executed（未执行）"]].map(([v, label]) => {
        const opt = e("option", { value: v }, label);
        opt.selected = resolution === v;
        return opt;
      }));
      const reasonInput = e("input", {
        type: "text",
        placeholder: "处置原因",
        dataset: { unknownReason: key },
        value: state.unknownReasons[key] || "",
        disabled: !pending || !perms.ops,
        onInput: (ev) => {
          state.unknownReasons[key] = ev.target.value;
        },
      });
      const resolveBtn = e("button", {
        type: "button",
        class: "btn primary",
        dataset: { unknownResolve: key },
        disabled: !pending || !perms.ops || Boolean(state.busy["unknown:" + key]),
        onClick: () => resolveUnknown(u, resolution, state.unknownReasons[key] || ""),
      }, pending ? "处置 unknown" : "已处置");
      root.appendChild(card(null,
        e("div", { class: "card-head" },
          e("h3", { class: "mono" }, u.task_id + " / " + u.step_id),
          e("div", { class: "toolbar" }, statusBadge(u.status), u.resolution ? badge("结论 " + u.resolution, "ok") : null)
        ),
        e("div", { class: "kv-grid" },
          kv("run_id", u.run_id, true),
          kv("tool_name / touchpoint", (u.tool_name || "—") + " / " + (u.touchpoint_id || "—")),
          kv("idempotency_key", u.idempotency_key, true),
          kv("args_digest", u.args_digest, true),
          kv("原因", u.reason || "—"),
          kv("处置人 / 时间", (u.resolved_by || "—") + " / " + fmtTime(u.resolved_at_ms)),
          kv("创建时间", fmtTime(u.created_at_ms))
        ),
        state.unknownErrors[key] ? e("div", { class: "conflict mt10" }, state.unknownErrors[key]) : null,
        e("div", { class: "toolbar mt12" }, select, reasonInput, resolveBtn,
          e("button", {
            type: "button",
            class: "btn small ghost",
            onClick: () => {
              state.auditFilter = { event_type: "reconcile", decision: u.resolution ? "resolved_" + u.resolution : "resolved", task_id: u.task_id, keyword: "" };
              setView("audit");
            },
          }, "查看处置审计")
        ),
        !perms.ops ? e("div", { class: "tiny mt8" }, "当前身份无 ops 角色，处置按钮已禁用（服务端仍会拒绝 403）") : null
      ));
    }
  }

  async function resolveUnknown(u, resolution, reason) {
    const key = u.task_id + "|" + u.run_id + "|" + u.step_id;
    if (state.busy["unknown:" + key]) {
      return;
    }
    state.busy["unknown:" + key] = true;
    delete state.unknownErrors[key];
    renderUnknown();
    try {
      await api("/hub/v1/unknown/resolve", {
        method: "POST",
        body: { task_id: u.task_id, run_id: u.run_id, step_id: u.step_id, resolution, reason },
      });
      showToast("unknown 已处置，状态与审计已更新", "ok");
      delete state.unknownReasons[key];
      await refreshAll();
    } catch (err) {
      if (err.status === 401) {
        return;
      }
      if (err.status === 409) {
        state.unknownErrors[key] = "处置冲突：该记录已用不同结论处置（409）";
      } else if (err.status === 403) {
        state.unknownErrors[key] = "无权限处置 unknown（需要 ops 角色，服务端拒绝 403）";
      } else if (err.status === 404) {
        state.unknownErrors[key] = "unknown 记录不存在";
      } else {
        state.unknownErrors[key] = "处置失败：" + err.message;
      }
    } finally {
      delete state.busy["unknown:" + key];
      renderUnknown();
    }
  }

  function renderSituation() {
    const root = $("panel-situation");
    if (!root) {
      return;
    }
    root.replaceChildren();
    root.appendChild(e("div", { class: "alert info" }, "态势最小模型：系统与归属、关键实体与当前状态、异常与依赖；S2/S3 仅存在、健康与异常计数，超出身份上限时只显示摘要计数。"));
    const entries = Object.entries(state.situation || {});
    const detail = state.situationDetail || {};
    const systems = Array.isArray(detail.systems) ? detail.systems : [];
    const entities = Array.isArray(detail.entities) ? detail.entities : [];
    const anomalies = Array.isArray(detail.anomalies) ? detail.anomalies : [];
    const edges = Array.isArray(detail.edges) ? detail.edges : [];
    const caps = Array.isArray(detail.capabilities) ? detail.capabilities : [];
    if (entries.length === 0 && systems.length === 0 && entities.length === 0 && anomalies.length === 0 && edges.length === 0) {
      root.appendChild(card("态势", e("div", { class: "empty" }, "暂无态势条目")));
      return;
    }
    if (entries.length > 0) {
      const grid = e("div", { class: "grid two" });
      for (const [key, raw] of entries) {
        const item = raw || {};
        const trimmed = Boolean(item.trimmed);
        const sens = item.sensitivity || "S3";
        if (trimmed) {
          grid.appendChild(card(null,
            e("div", { class: "card-head" },
              e("h3", { class: "mono" }, item.entity_id || key),
              e("div", { class: "toolbar" }, badge("敏感度 " + sens, "warn"), badge("已摘要化", "warn"))
            ),
            e("div", { class: "kv-grid" },
              kv("entity_id", item.entity_id || key),
              kv("event_count", item.event_count === undefined ? "—" : item.event_count),
              kv("last_seen_ms", fmtTime(item.last_seen_ms)),
              kv("说明", "超出敏感度上限，仅展示摘要计数")
            )
          ));
        } else {
          const fields = Object.keys(item).filter((k) => k !== "trimmed");
          grid.appendChild(card(null,
            e("div", { class: "card-head" },
              e("h3", { class: "mono" }, item.entity_id || key),
              e("div", { class: "toolbar" }, badge("敏感度 " + sens, "info"), badge("完整可见", "ok"))
            ),
            e("div", { class: "kv-grid" },
              fields.map((f) => kv(f, typeof item[f] === "object" ? shortText(item[f], 200) : item[f], typeof item[f] === "string" && item[f].length > 24))
            )
          ));
        }
      }
      root.appendChild(grid);
    }
    if (systems.length > 0) {
      const grid = e("div", { class: "grid two" });
      for (const sys of systems) {
        const trimmed = Boolean(sys.trimmed);
        const head = e("div", { class: "card-head" },
          e("h3", { class: "mono" }, sys.system_id || "system"),
          e("div", { class: "toolbar" }, badge("敏感度 " + (sys.sensitivity || "S3"), trimmed ? "warn" : "info"), badge(trimmed ? "已摘要化" : "系统", trimmed ? "warn" : "ok"))
        );
        const rows = [kv("system_id", sys.system_id), kv("exists", String(Boolean(sys.exists))), kv("health", sys.health || "—"), kv("anomaly_count", sys.anomaly_count === undefined ? 0 : sys.anomaly_count), kv("stale", String(Boolean(sys.stale)))];
        if (!trimmed) {
          rows.unshift(kv("name", sys.name || "—"), kv("dept_id", sys.dept_id || "—"), kv("owner", sys.owner || "—"), kv("capability_summary", sys.capability_summary || "—"));
        }
        grid.appendChild(card(null, head, e("div", { class: "kv-grid" }, rows)));
      }
      root.appendChild(card("系统与归属", e("div", { class: "grid two" }, grid)));
    }
    if (entities.length > 0) {
      const grid = e("div", { class: "grid two" });
      for (const ent of entities) {
        const trimmed = Boolean(ent.trimmed);
        const head = e("div", { class: "card-head" },
          e("h3", { class: "mono" }, (ent.entity_type || "entity") + "/" + (ent.entity_id || "")),
          e("div", { class: "toolbar" }, badge("敏感度 " + (ent.sensitivity || "S3"), trimmed ? "warn" : "info"), badge(trimmed ? "已摘要化" : "实体", trimmed ? "warn" : "ok"))
        );
        const rows = [kv("entity_id", ent.entity_id), kv("system_id", ent.system_id || "—"), kv("exists", String(Boolean(ent.exists))), kv("health", ent.health || "—"), kv("anomaly_count", ent.anomaly_count === undefined ? 0 : ent.anomaly_count), kv("state", shortText(ent.state || {}, 200)), kv("stale", String(Boolean(ent.stale)))];
        if (!trimmed) {
          rows.unshift(kv("label", ent.label || "—"));
        }
        grid.appendChild(card(null, head, e("div", { class: "kv-grid" }, rows)));
      }
      root.appendChild(card("关键实体与当前状态", e("div", { class: "grid two" }, grid)));
    }
    if (anomalies.length > 0 || edges.length > 0) {
      const rows = [];
      for (const an of anomalies) {
        rows.push(kv("异常 " + (an.anomaly_id || ""), (an.severity || "—") + " · " + (an.status || "—") + " · " + (an.entity_ref || "") + (an.stale ? " · stale" : ""), true));
      }
      for (const edge of edges) {
        rows.push(kv("依赖 " + (edge.type || "depends_on"), (edge.from_ref || "") + " → " + (edge.to_ref || "") + (edge.stale ? " · stale" : ""), true));
      }
      root.appendChild(card("异常与依赖", e("div", { class: "kv-grid" }, rows)));
    }
    if (caps.length > 0) {
      const grid = e("div", { class: "grid two" });
      for (const cap of caps) {
        const rows = [kv("system_id", cap.system_id), kv("sensitivity", cap.sensitivity || "S3"), kv("read", shortText(cap.read || [], 160)), kv("write", shortText(cap.write || [], 160)), kv("event_sources", shortText(cap.event_sources || [], 160)), kv("sla", cap.sla || "—"), kv("stale", String(Boolean(cap.stale)))];
        grid.appendChild(card(null, e("div", { class: "card-head" }, e("h3", { class: "mono" }, "能力矩阵 " + (cap.system_id || "")), e("div", { class: "toolbar" }, badge(cap.trimmed ? "已摘要化" : "能力", cap.trimmed ? "warn" : "info"))), e("div", { class: "kv-grid" }, rows)));
      }
      root.appendChild(card("能力矩阵", e("div", { class: "grid two" }, grid)));
    }
  }

  function tickCountdowns() {
    document.querySelectorAll(".countdown[data-expires]").forEach((el) => {
      const expires = Number(el.dataset.expires || 0);
      if (!expires) {
        return;
      }
      const remain = expires - Date.now();
      el.textContent = fmtRemaining(expires);
      const expired = remain <= 0;
      el.classList.toggle("expired", expired);
      const cardEl = el.closest(".approval-card");
      if (cardEl && expired) {
        const status = cardEl.dataset.status;
        if (status === "pending") {
          cardEl.classList.remove("pending");
          cardEl.classList.add("expired");
          const slot = cardEl.querySelector(".status-slot");
          if (slot) {
            slot.replaceChildren(statusBadge("expired"));
          }
          cardEl.querySelectorAll("[data-action='approve'], [data-action='reject']").forEach((btn) => {
            btn.disabled = true;
          });
        }
      }
    });
  }

  function bindStaticEvents() {
    const baseInput = $("login-base");
    if (baseInput && !baseInput.value) {
      if (window.location.protocol === "http:" || window.location.protocol === "https:") {
        baseInput.value = window.location.origin;
      }
    }
    $("login-form").addEventListener("submit", async (ev) => {
      ev.preventDefault();
      setLoginError("");
      const base = $("login-base").value.trim();
      const token = $("login-token").value.trim();
      if (!base) {
        setLoginError("请填写北向网关地址");
        return;
      }
      if (!token) {
        setLoginError("请填写 IdP 访问令牌");
        return;
      }
      const btn = $("login-btn");
      btn.disabled = true;
      btn.textContent = "连接并协商能力…";
      updateWsStatus("", "连接中…");
      try {
        const { ws, welcome } = await openSocket(base, token);
        state.base = base.replace(/\/+$/, "");
        state.token = token;
        applyWelcome(welcome, true);
        attachSocket(ws);
        updateWsStatus("connected", "已连接");
        subscribeAll();
        state.wsReconnectTimer = null;
        startTimers();
        setView("overview");
        await refreshAll();
        if (state.degradations && state.degradations.length > 0) {
          setGlobalAlert("能力协商降级：" + state.degradations.map((d) => d.capability + " " + d.from + "→" + d.to).join("；"), "warn");
        }
        if (welcome.limits) {
          state.limits = welcome.limits;
        }
        showToast("登录成功：" + (state.identity ? state.identity.subject : ""), "ok");
      } catch (err) {
        state.token = "";
        if (state.ws) {
          try {
            state.ws.close();
          } catch (e2) {
            void e2;
          }
          state.ws = null;
        }
        updateWsStatus("error", "未连接");
        if (err && (err.code === "ERR_CN_AUTH_INVALID" || err.status === 401)) {
          setLoginError("认证失败：令牌无效或已过期");
        } else {
          setLoginError(err && err.message ? err.message : "登录失败");
        }
      } finally {
        btn.disabled = false;
        btn.textContent = "登录并协商能力";
      }
    });
    $("logout-btn").addEventListener("click", () => {
      logout("");
      showToast("已退出登录", "ok");
    });
    $("manual-refresh").addEventListener("click", () => {
      refreshAll().catch(() => {});
    });
    $("auto-refresh").addEventListener("change", (ev) => {
      state.autoRefresh = ev.target.checked;
      showToast(state.autoRefresh ? "已开启自动刷新" : "已暂停自动刷新（可手动刷新）", "ok");
      if (state.autoRefresh) {
        refreshAll();
      }
    });
    document.querySelectorAll(".nav-item").forEach((btn) => {
      btn.addEventListener("click", () => {
        setView(btn.dataset.view);
      });
    });
  }

  document.addEventListener("DOMContentLoaded", bindStaticEvents);
})();
