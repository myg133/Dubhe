(() => {
  "use strict";

  const P = window.PROTO;
  const QUERY = new URLSearchParams(location.search);
  const CAPTURE_FULL = QUERY.has("full");
  const STILL = QUERY.has("still");
  if (CAPTURE_FULL) document.documentElement.classList.add("capture-full");
  const NOW = P.meta.snapshot_ms;
  const SCENARIOS = ["a", "b", "c"];
  const VIEWS = ["map", "todo", "timeline", "touchpoint", "module", "manage", "estop"];
  const ROLE_LABEL = {
    approver: "审批人",
    oncall: "值班",
    security_oncall: "安全值班",
    platform_ops: "平台运维",
    domain_owner: "域负责人"
  };
  const ICONS = {
    inbox: '<svg viewBox="0 0 24 24"><path d="M4 5h16v14H4z"/><path d="M4 14h5l1.5 2h3L15 14h5"/></svg>',
    map: '<svg viewBox="0 0 24 24"><path d="M3 6l6-2 6 3 6-2v13l-6 2-6-3-6 2z"/><path d="M9 4v13M15 7v13"/></svg>',
    layers: '<svg viewBox="0 0 24 24"><path d="M12 4l8 4-8 4-8-4z"/><path d="M4 12l8 4 8-4M4 16l8 4 8-4"/></svg>',
    sliders: '<svg viewBox="0 0 24 24"><path d="M4 7h10M18 7h2M4 17h2M10 17h10M4 12h4M12 12h8"/><circle cx="16" cy="7" r="2"/><circle cx="8" cy="17" r="2"/><circle cx="10" cy="12" r="2"/></svg>'
  };
  const B_DEADLINE = Date.parse("2026-12-26T17:22:33.000+08:00");
  const A_CREATED = P.scenarios.a.approval.created_at_ms;
  const A_EXPIRES = P.scenarios.a.approval.expires_at_ms;
  const TASK_MAP = Object.fromEntries(P.runtime.task_rows.map((r) => [r.task_id, r]));
  const TOUCHPOINT_MAP = P.touchpoints;
  const MODULE_MAP = Object.fromEntries(P.modules.map((m) => [m.id, m]));
  const MANAGE_MAP = Object.fromEntries(P.managementPages.map((m) => [m.id, m]));

  const state = {
    view: "map",
    param: "",
    routeView: "map",
    navKey: "map",
    scenario: "b",
    baseView: "map",
    estopOpen: false,
    routeIsEstop: false,
    estopScope: "dept",
    estopTarget: "dept-it",
    estopReason: "",
    estopAck: false,
    estops: [],
    aApproved: false,
    aRejected: false,
    aComment: "",
    aError: "",
    bReleased: false,
    cConclusion: "state_drift",
    cComment: "",
    cReviewed: false,
    auditFocus: "",
    lastAuditScenario: "",
    taskFilter: "all",
    mapFrame: Math.max(0, Math.min(P.map.frames.length - 1, Number(QUERY.get("frame") || 0) || 0)),
    mapPlaying: !STILL,
    mapStill: STILL,
    gateOpen: false,
    gate: null,
    tpOps: {}
  };

  let toastTimer = null;

  const $ = (sel, root = document) => root.querySelector(sel);
  const esc = (v) => String(v == null ? "" : v)
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&#39;");
  const pad2 = (n) => String(n).padStart(2, "0");
  const sx = (ms) => new Date(Number(ms) + 8 * 3600 * 1000);

  function fmtTime(ms, withMs = false) {
    const n = typeof ms === "number" ? ms : Number(ms);
    if (!ms || !Number.isFinite(n)) return "—";
    const d = sx(n);
    const base = d.toISOString().slice(0, 19).replace("T", " ");
    return withMs ? base + "." + String(d.getUTCMilliseconds()).padStart(3, "0") : base;
  }
  function fmtClock(ms, withMs = false) {
    if (!ms) return "—";
    const s = fmtTime(ms, withMs);
    return s.slice(11);
  }
  function fmtHM(ms) {
    if (!ms) return "—";
    return fmtTime(ms).slice(11, 16);
  }
  function shortHash(h, n = 8) {
    if (!h) return "—";
    if (h.startsWith("sha256:")) return "sha256:" + h.slice(7, 7 + n) + "…";
    return h.length > n ? h.slice(0, n) + "…" : h;
  }
  function shortHex(h, n = 8) {
    if (!h) return "—";
    return h.replace(/^sha256:/, "").slice(0, n);
  }
  function recordHashShort(h) {
    return shortHex(h, 8) + "…" + h.slice(-4);
  }
  function fmtCountdown(sec) {
    const s = Math.max(0, Math.floor(sec));
    const h = Math.floor(s / 3600);
    const m = Math.floor((s % 3600) / 60);
    const r = s % 60;
    return h > 0 ? pad2(h) + ":" + pad2(m) + ":" + pad2(r) : pad2(m) + ":" + pad2(r);
  }
  function remainSec(target) {
    return Math.max(0, Math.floor((target - NOW) / 1000));
  }
  function chip(text, tone = "neutral", extra = "") {
    return '<span class="chip ' + tone + (extra ? " " + extra : "") + '">' + esc(text) + "</span>";
  }
  function actor() {
    return P.actors[P.scenarios[state.scenario].actor_key];
  }
  function can(act, key) {
    if (key === "approver") {
      return act.roles.includes("approver") || P.rolePolicy.approver_allowed.includes(act.subject);
    }
    return act.roles.some((r) => P.rolePolicy[key].includes(r));
  }
  function scopeLabel(scope) {
    const map = { global: "全局", dept: "域", touchpoint: "触点", task: "任务" };
    return map[scope] || scope;
  }
  function sensitivityRank(v) {
    const map = { S0: 0, S1: 1, S2: 2, S3: 3 };
    return map[v] == null ? 3 : map[v];
  }
  function defaultParamFor(view) {
    if (view === "touchpoint") return "tp-alerting-prod-01";
    if (view === "module") return "events-funnel";
    if (view === "manage") return "policy";
    return "";
  }
  function validParam(view, param) {
    const v = String(param || "");
    if (view === "touchpoint") return TOUCHPOINT_MAP[v] ? v : "";
    if (view === "module") return MODULE_MAP[v] ? v : "";
    if (view === "manage") return MANAGE_MAP[v] ? v : "";
    return "";
  }
  function defaultScenarioFor(view, param) {
    if (view === "todo" || view === "timeline") return "a";
    if (view === "module") {
      if (param === "situation-memory") return "a";
      if (param === "audit-evidence") return "c";
    }
    if (view === "estop") return "c";
    return "b";
  }
  function defaultAuditFor(sc) {
    if (sc === "a") return "aud-000019";
    if (sc === "b") return "aud-000028";
    return "aud-000012";
  }
  function parseHash() {
    const raw = location.hash.replace(/^#\/?/, "");
    const qi = raw.indexOf("?");
    const path = qi >= 0 ? raw.slice(0, qi) : raw;
    const query = qi >= 0 ? raw.slice(qi + 1) : "";
    const parts = path.split("/").filter(Boolean).map((x) => {
      try { return decodeURIComponent(x); } catch (err) { return x; }
    });
    let view = parts[0] || "";
    let scenario = parts[1] || "";
    let param = parts[2] || "";
    if (view === "running") { view = "map"; param = ""; }
    else if (view === "situation") { view = "module"; param = "situation-memory"; }
    else if (view === "audit") { view = "module"; param = "audit-evidence"; }
    else if (view === "governance") { view = "manage"; param = "policy"; }
    if (!VIEWS.includes(view)) { view = "map"; scenario = ""; param = ""; }
    param = validParam(view, param) || defaultParamFor(view);
    if (!SCENARIOS.includes(scenario)) scenario = defaultScenarioFor(view, param);
    const params = new URLSearchParams(query);
    return { view, scenario, param, focus: params.get("focus") || "" };
  }
  function hashFor(view, scenario, param = "", params = {}) {
    let h = "#/" + view + "/" + scenario;
    if (param) h += "/" + encodeURIComponent(param);
    if (params && params.focus) h += "?focus=" + encodeURIComponent(params.focus);
    return h;
  }
  function go(view, scenario, param = "", params = {}) {
    if (param && typeof param === "object") {
      params = param;
      param = "";
    }
    const pr = param || defaultParamFor(view);
    const sc = SCENARIOS.includes(scenario) ? scenario : defaultScenarioFor(view, pr);
    const h = hashFor(view, sc, pr, params || {});
    if (location.hash === h) {
      applyRoute();
    } else {
      location.hash = h;
    }
  }
  function navKeyFor(view, param) {
    if (view === "touchpoint") return "tp:" + param;
    if (view === "module") return "mod:" + param;
    if (view === "manage") return "mng:" + param;
    return view;
  }
  function todoCount() {
    return (derivedA().status === "pending" ? 1 : 0) + (state.bReleased ? 0 : 1) + (state.cReviewed ? 0 : 1);
  }
  function scenarioForAudit(auditId) {
    for (const sc of SCENARIOS) {
      if (uniqueAnchors(sc).some((a) => a.audit_id === auditId)) return sc;
    }
    return "";
  }
  function openEstopRoute() {
    state.gateOpen = false;
    state.estopOpen = true;
    const act = actor();
    state.estopScope = can(act, "estop_local") ? "dept" : "global";
    resetEstopTarget();
    state.estopReason = "";
    state.estopAck = false;
    renderModal();
  }
  function openEstopFor(scope, target) {
    state.gateOpen = false;
    state.estopOpen = true;
    state.estopScope = scope || "task";
    state.estopTarget = target || "";
    state.estopReason = "";
    state.estopAck = false;
    renderModal();
  }
  function closeEstop() {
    state.estopOpen = false;
    if (state.routeIsEstop) {
      state.routeIsEstop = false;
      go(state.baseView || "map", state.scenario);
    } else {
      renderModal();
    }
  }
  function openGate(key) {
    const g = P.gates[key];
    if (!g) return;
    state.estopOpen = false;
    state.gateOpen = true;
    state.gate = { key, report: false, published: false };
    renderModal();
  }
  function closeGate() {
    state.gateOpen = false;
    state.gate = null;
    renderModal();
  }
  function showToast(msg) {
    const root = $("#toast-root");
    root.innerHTML = '<div class="toast">' + esc(msg) + "</div>";
    if (toastTimer) clearTimeout(toastTimer);
    toastTimer = setTimeout(() => { root.innerHTML = ""; }, 3800);
  }
  function principal(rec) {
    if (!rec.principal) return "—";
    const p = rec.principal;
    const who = p.user_id || p.agent_id || "—";
    const tail = p.client_id ? p.client_id : (p.user_id && p.agent_id ? p.agent_id : "");
    return tail ? who + " / " + tail : who;
  }
  function auditRec(auditId) {
    return P.audit.records.find((r) => r.audit_id === auditId);
  }
  function uniqueAnchors(sc) {
    const out = [];
    const seen = new Set();
    for (const stage of P.scenarios[sc].timeline.stages) {
      for (const a of stage.anchors) {
        if (!seen.has(a.audit_id)) {
          seen.add(a.audit_id);
          out.push(a);
        }
      }
    }
    return out.sort((x, y) => x.seq - y.seq);
  }
  function stepStatusLabel(st) {
    const map = {
      succeeded: "已完成",
      waiting_approval: "待审批",
      reconciling: "对账中",
      failed: "失败",
      dispatched: "已下发",
      acked: "已确认",
      timed_out: "已超时",
      unknown: "unknown",
      pending: "待执行"
    };
    return map[st.status] || st.status;
  }
  function stepPillClass(st) {
    if (st.status === "succeeded") return "done";
    if (st.status === "failed") return "failed";
    return "active";
  }
  function stepLineClass(st) {
    if (st.status === "succeeded") return "done";
    if (st.status === "failed") return "failed";
    return "active";
  }
  function stepIcon(st) {
    if (st.status === "succeeded") return "✓";
    if (st.status === "failed") return "×";
    return "!";
  }
  function stepLineResult(st) {
    if (st.status === "succeeded") return "receipt ✓";
    if (st.status === "waiting_approval") return "待审批";
    if (st.status === "reconciling") return "in_progress";
    if (st.status === "failed") return "failed";
    return stepStatusLabel(st);
  }
  function paramsText(st) {
    const raw = JSON.stringify(st.params || {});
    return raw.length > 78 ? raw.slice(0, 76) + "…" : raw;
  }

  function derivedA() {
    const ap = P.scenarios.a.approval;
    if (state.aApproved) {
      return {
        status: "approved",
        label: "已满足 2/2",
        approvers: ["chen.wei", "zhou.min"],
        actions: ap.actions.concat([{
          approver: "zhou.min",
          decision: "approved",
          comment: state.aComment.trim() || "已核对参数摘要与不可逆影响",
          at_ms: NOW
        }])
      };
    }
    if (state.aRejected) {
      return {
        status: "rejected",
        label: "已拒绝",
        approvers: ap.approvers,
        actions: ap.actions.concat([{
          approver: "zhou.min",
          decision: "rejected",
          comment: state.aComment.trim(),
          at_ms: NOW
        }])
      };
    }
    return { status: "pending", label: "待审批 1/2", approvers: ap.approvers, actions: ap.actions };
  }
  function derivedB() {
    return {
      released: state.bReleased,
      statusLabel: state.bReleased ? "运行中 · 已交还" : "对账中 · 已接管"
    };
  }
  function derivedC() {
    return { reviewed: state.cReviewed };
  }

  function clockCard(sc) {
    if (sc === "a") {
      const d = derivedA();
      if (d.status === "approved") {
        return '<div class="clock-card"><div class="clock-label"><span class="dot ok"></span>审批门槛</div><div class="clock-value">2 / 2</div><div class="clock-note">已满足 · 等待重载 skill</div><div class="prog ok"><i style="width:100%"></i></div></div>';
      }
      if (d.status === "rejected") {
        return '<div class="clock-card"><div class="clock-label"><span class="dot danger"></span>审批结果</div><div class="clock-value">已拒绝</div><div class="clock-note">任务将以 approval_rejected 终止</div><div class="prog danger"><i style="width:100%"></i></div></div>';
      }
      const sec = remainSec(A_EXPIRES);
      const elapsedPct = Math.min(100, Math.max(0, Math.round((1 - sec / ((A_EXPIRES - A_CREATED) / 1000)) * 100)));
      return '<div class="clock-card"><div class="clock-label"><span class="dot warn"></span>审批剩余时间</div><div class="clock-value">' + fmtCountdown(sec) + '</div><div class="clock-note">过期时间 17:27:38 · TTL 600s</div><div class="prog warn"><i style="width:' + elapsedPct + '%"></i></div></div>';
    }
    if (sc === "b") {
      if (state.bReleased) {
        return '<div class="clock-card"><div class="clock-label"><span class="dot ok"></span>控制权</div><div class="clock-value">已交还</div><div class="clock-note">自动对账恢复（原型模拟）</div><div class="prog ok"><i style="width:100%"></i></div></div>';
      }
      const sec = remainSec(B_DEADLINE);
      const pct = Math.round(((30 - sec) / 30) * 100);
      return '<div class="clock-card"><div class="clock-label"><span class="dot info"></span>对账等待剩余</div><div class="clock-value">' + fmtCountdown(sec) + '</div><div class="clock-note">in_progress 上限 30s · 已等待 7s</div><div class="prog"><i style="width:' + Math.min(100, Math.max(0, pct)) + '%"></i></div></div>';
    }
    const ct = P.scenarios.c.task;
    const ms = ct.finished_at_ms - ct.created_at_ms;
    const elapsed = (Math.round(ms / 100) / 10).toFixed(1) + "s";
    return '<div class="clock-card"><div class="clock-label"><span class="dot danger"></span>任务终态</div><div class="clock-value">' + elapsed + '</div><div class="clock-note">执行历时 · ' + esc(fmtClock(ct.finished_at_ms)) + ' failed</div><div class="prog danger"><i style="width:100%"></i></div></div>';
  }
  function scenarioStatus(sc) {
    if (sc === "a") {
      const d = derivedA();
      if (d.status === "approved") return { label: "待执行 · 审批 2/2", tone: "info" };
      if (d.status === "rejected") return { label: "已拒绝 · 待终止", tone: "danger" };
      return { label: "待审批 1/2", tone: "warn" };
    }
    if (sc === "b") {
      return state.bReleased ? { label: "运行中 · 已交还", tone: "info" } : { label: "对账中 · 已接管", tone: "info" };
    }
    return state.cReviewed ? { label: "失败 · 已复核", tone: "danger" } : { label: "失败 · 待复核", tone: "danger" };
  }

  const VIEW_META = {
    map: ["总图大屏", "第一层 · 总图"],
    todo: ["待我处理 · 决策简报", "跨层入口"],
    timeline: ["任务时间线", "跨层入口"],
    touchpoint: ["触点详情", "第二层 · 组件与模块"],
    module: ["模块详情", "第二层 · 组件与模块"],
    manage: ["管理与配置", "第三层 · 管理与配置"],
    estop: ["急停控制", "常驻控件"]
  };
  function pageTitle() {
    const v = state.view;
    if (v === "touchpoint" && TOUCHPOINT_MAP[state.param]) return "触点 · " + TOUCHPOINT_MAP[state.param].name;
    if (v === "module" && MODULE_MAP[state.param]) return "模块 · " + MODULE_MAP[state.param].name;
    if (v === "manage" && MANAGE_MAP[state.param]) return "管理 · " + MANAGE_MAP[state.param].name;
    return VIEW_META[v] ? VIEW_META[v][0] : "总图大屏";
  }
  function renderTopbar() {
    const act = actor();
    const meta = VIEW_META[state.view] || VIEW_META.map;
    const scenarioButtons = SCENARIOS.map((id) =>
      '<button type="button" class="scenario-btn' + (state.scenario === id ? " active" : "") + '" data-action="scenario" data-scenario="' + id + '" title="' + esc(P.scenarios[id].brief.headline) + '"><i></i>' + esc(P.scenarios[id].label) + "</button>"
    ).join("");
    const activeEstop = state.estops.length > 0;
    const count = todoCount();
    return `<header class="topbar">
      <div class="topbar-left">
        <div class="crumb">运行控制台 / <b>${esc(meta[1])}</b></div>
        <div class="page-title">${esc(pageTitle())}</div>
      </div>
      <div class="scenario-switch" role="tablist" aria-label="场景切换">${scenarioButtons}</div>
      <div class="topbar-meta">
        <button type="button" class="todo-pill" data-action="nav" data-view="todo" title="跨层常驻入口：待我处理">
          ${count ? '<span class="hotd"></span>' : ""}<span>待我处理</span><span class="n">${count}</span>
        </button>
        <div class="snapshot">静态快照<b>${esc(P.meta.snapshot_label)}</b></div>
        <div class="identity-chip" title="${esc(act.role_note)}">
          <div class="avatar">${esc(act.display.slice(0, 1))}</div>
          <div class="identity-text">
            <div class="identity-name">${esc(act.display)} · ${esc(act.title)}</div>
            <div class="identity-role">${esc(act.subject)} · ${esc(act.roles.join(" / "))}</div>
          </div>
          <span class="sens-pill">≤ ${esc(act.max_sensitivity)}</span>
        </div>
        <button type="button" class="estop-btn${activeEstop ? " active" : ""}" data-action="open-estop" aria-label="打开急停控制">
          <span class="estop-ico">!</span>
          <span class="estop-text"><b>急停</b><span>全局 / 域 / 触点 / 任务</span></span>
          ${activeEstop ? '<span class="estop-count">' + state.estops.length + "</span>" : ""}
        </button>
      </div>
    </header>`;
  }

  function renderSidebar() {
    const count = todoCount();
    const activeEstop = state.estops.length;
    const tpLinks = Object.values(P.touchpoints).map((t) => {
      const key = "tp:" + t.touchpoint_id;
      const code = t.touchpoint_id.replace("tp-", "").replace("-prod-01", "");
      return `<button type="button" class="nav-link${state.navKey === key ? " active" : ""}" data-action="nav" data-view="touchpoint" data-param="${esc(t.touchpoint_id)}" title="${esc(t.touchpoint_id + " · " + t.name)}"><span class="nav-dot ${t.state === "active" ? "ok" : "warn"}"></span><span class="nl-text">${esc(t.name)}</span><span class="nl-code">${esc(code)}</span></button>`;
    }).join("");
    const modLinks = P.modules.map((m) => {
      const key = "mod:" + m.id;
      return `<button type="button" class="nav-link${state.navKey === key ? " active" : ""}" data-action="nav" data-view="module" data-param="${esc(m.id)}" title="${esc(m.tagline)}"><span class="nav-dot ${esc(m.status.tone)}"></span><span class="nl-text">${esc(m.name)}</span></button>`;
    }).join("");
    const manageLinks = P.managementPages.map((m) => {
      const key = "mng:" + m.id;
      return `<button type="button" class="nav-link${state.navKey === key ? " active" : ""}" data-action="nav" data-view="manage" data-param="${esc(m.id)}" title="${esc(m.desc)}"><span class="nav-dot info"></span><span class="nl-text">${esc(m.name)}</span></button>`;
    }).join("");
    return `<aside class="sidebar">
      <div class="brand">
        <div class="brand-mark">A</div>
        <div><div class="brand-name">AGENT OS</div><div class="brand-sub">运行控制台 · RUNTIME</div></div>
      </div>
      <div class="runtime-chip">
        <span class="live"><i></i><b>${esc(P.runtime.core_id)}</b> · ${esc(P.runtime.deployment_mode)}</span>
        <span>${esc(P.runtime.protocol)} ↔ ${esc(P.runtime.hub_protocol)}</span>
        <span>policy ${esc(P.runtime.policy_version)}</span>
      </div>
      <div class="nav-group-title">跨层入口 <span>常驻</span></div>
      <div class="nav-compact">
        <button type="button" class="nav-link quick${state.navKey === "todo" ? " active" : ""}" data-action="nav" data-view="todo" title="待我处理 · 决策简报"><span class="nav-dot warn"></span><span class="nl-text"><b>待我处理</b> · 决策简报</span><span class="nl-count">${count}</span></button>
        <button type="button" class="nav-link quick${state.navKey === "timeline" ? " active" : ""}" data-action="nav" data-view="timeline" title="任务时间线"><span class="nav-dot info"></span><span class="nl-text">任务时间线</span><span class="nl-code">7 段</span></button>
      </div>
      <div class="nav-layer-sep"></div>
      <div class="nav-group-title">第一层 · 总图 <span>L1</span></div>
      <div class="nav-compact">
        <button type="button" class="nav-link${state.navKey === "map" ? " active" : ""}" data-action="nav" data-view="map" title="总图大屏 · 运行时事件流"><span class="nav-dot ok"></span><span class="nl-text">总图大屏 · 事件流</span><span class="nl-code">实时</span></button>
      </div>
      <div class="nav-group-title">第二层 · 组件与模块 <span>L2</span></div>
      <div class="nav-subtitle">触点 · ${Object.keys(P.touchpoints).length}</div>
      <div class="nav-compact">${tpLinks}</div>
      <div class="nav-subtitle">星核模块 · ${P.modules.length}</div>
      <div class="nav-compact">${modLinks}</div>
      <div class="nav-layer-sep"></div>
      <div class="nav-group-title">第三层 · 管理与配置 <span>L3</span></div>
      <div class="nav-compact">${manageLinks}</div>
      <div class="sidebar-foot">
        <div class="side-note">
          <b><i></i>静态原型 · 假数据</b>
          不连接后端，不调用真实 API；动作按钮只演示界面与权限门。
        </div>
        <div class="side-status"><i></i><b>${esc(P.runtime.core_id)}</b> 在线 · 2 触点 · ${activeEstop} 急停</div>
      </div>
    </aside>`;
  }

  function renderEstopBanner() {
    if (!state.estops.length) return "";
    const items = state.estops.map((e) => `${scopeLabel(e.scope)}${e.target ? " " + e.target : ""}（${e.reason}）`).join("；");
    return `<div class="estop-banner">
      <div class="row wrap"><span class="chip danger">急停生效中 · 原型模拟</span><span><b>${esc(items)}</b> · 自动执行与主动触发已阻断</span></div>
      <button type="button" class="btn sm danger-outline" data-action="open-estop">查看 / 解除</button>
    </div>`;
  }

  function renderQueue() {
    const sc = state.scenario;
    const items = SCENARIOS.map((id) => {
      const S = P.scenarios[id];
      const st = scenarioStatus(id);
      const q = S.queue;
      let title = q.title;
      let sub = q.subtitle;
      let meta = q.meta;
      if (id === "a") {
        if (state.aApproved) { title = "已批准不可逆写"; sub = "等待重载 skill 与命令下发"; meta = "审批 2/2"; }
        else if (state.aRejected) { title = "已拒绝不可逆写"; sub = "任务将 failed/approval_rejected"; meta = "已拒绝"; }
        else { meta = "剩余 " + fmtCountdown(remainSec(A_EXPIRES)); }
      } else if (id === "b") {
        if (state.bReleased) { title = "已交还 unknown 任务"; sub = "对账轮询继续，等待收敛"; meta = "17:22:06"; }
      } else if (id === "c") {
        if (state.cReviewed) { title = "失败任务已复核"; sub = "结论已记录，不改变终态"; meta = "已复核"; }
      }
      return `<button type="button" class="queue-item${sc === id ? " active" : ""}" data-action="open-todo" data-scenario="${id}">
        <div class="q-top"><span class="q-title">${esc(title)}</span>${chip(st.label.split(" · ")[0], st.tone, "sm")}</div>
        <div class="q-sub">${esc(sub)}</div>
        <div class="q-meta"><span>${esc(S.task_id)}</span><span class="q-time">${esc(meta)}</span></div>
      </button>`;
    }).join("");
    return `<div class="queue-panel">
      <div class="card queue-card">
        <div class="queue-head">
          <div class="queue-title">待我处理 ${chip(String(SCENARIOS.length), "neutral", "sm")}</div>
          <span class="tiny muted">以任务为单元</span>
        </div>
        ${items}
      </div>
      <div class="queue-legend">
        <div class="legend-title">决策简报 · 六问</div>
        <div class="legend-item"><span class="legend-num">01</span><span>这个任务是什么</span></div>
        <div class="legend-item"><span class="legend-num">02</span><span>为什么需要我</span></div>
        <div class="legend-item"><span class="legend-num">03</span><span>要我做什么</span></div>
        <div class="legend-item"><span class="legend-num">04</span><span>影响范围与是否不可逆</span></div>
        <div class="legend-item"><span class="legend-num">05</span><span>依据与证据</span></div>
        <div class="legend-item"><span class="legend-num">06</span><span>不处理会怎样</span></div>
      </div>
    </div>`;
  }

  function evidenceTone(t) {
    const s = String(t);
    if (/error|failed|reject|无回执/.test(s)) return "warn";
    if (/ok|verified|match|pass|approved|taken_over|已生成|allowed/.test(s)) return "ok";
    return "neutral";
  }

  function renderImpact(sc, S) {
    const b = S.brief.impact;
    let bannerCls = "";
    let title = "不可逆写 · 无补偿工具";
    let sub = "rollback=none · 不可逆";
    let topChips = chip("IRREVERSIBLE_WRITE", "danger");
    if (sc === "b") {
      bannerCls = "info";
      title = "可逆写 · 已声明补偿工具";
      sub = "rollback=revert · compensation_tool=alerting.reopen_ticket";
      topChips = chip("REVERSIBLE_WRITE", "info");
    } else if (sc === "c") {
      bannerCls = "ok";
      title = "未产生副作用 · 补偿不触发";
      sub = "工具明确拒绝（failed）· side_effect=false";
      topChips = chip("未执行写入", "ok");
    }
    return `<div class="card brief-card span-5">
      <div class="card-head"><div class="card-title"><span class="num-badge">04</span>影响范围与是否不可逆</div><span class="card-sub">${esc(b.side_effect)}</span></div>
      <div class="impact-banner ${bannerCls}">
        <div><div class="impact-title">${esc(title)}</div><div class="impact-sub">${esc(sub)}</div></div>
        <div class="row">${topChips}</div>
      </div>
      <p class="impact-scope">${esc(b.scope)}</p>
      <div class="blast-grid">
        ${b.blast.map((x) => {
          const idx = x.indexOf(" ");
          const head = idx > 0 ? x.slice(0, idx) : x;
          const tail = idx > 0 ? x.slice(idx + 1) : "";
          return '<div class="blast"><b>' + esc(head) + "</b>" + esc(tail) + "</div>";
        }).join("")}
      </div>
      <div class="kv-grid">
        <div class="kv"><div class="k">rollback</div><div class="v mono">${esc(b.rollback)}</div></div>
        <div class="kv"><div class="k">触达目标</div><div class="v">${esc(S.event.ticket_id)}</div></div>
      </div>
      <div class="section-note">${esc(b.note)}</div>
    </div>`;
  }

  function digestDisplay(v) {
    const s = String(v);
    if (s.length > 34 && s.includes("sha256:")) {
      const idx = s.indexOf("sha256:") + 7;
      return s.slice(0, idx) + s.slice(idx, idx + 16) + "…";
    }
    return s;
  }

  function renderEvidence(sc, S) {
    const rows = S.brief.evidence.map((row) => `<div class="field-row">
      <div class="field-label">${esc(row[0])}</div>
      <div class="field-value"><b>${esc(row[1])}</b><span title="${esc(row[2])}">${esc(digestDisplay(row[2]))}</span></div>
      ${chip(row[3], evidenceTone(row[3]))}
    </div>`).join("");
    const anchors = uniqueAnchors(sc).map((a) =>
      '<button type="button" class="anchor-link" data-action="open-audit-link" data-audit="' + a.audit_id + '" title="' + esc(a.stage + " · " + a.label + " · " + a.record_hash) + '">' + esc(a.audit_id) + "</button>"
    ).join("");
    return `<div class="card brief-card span-7">
      <div class="card-head"><div class="card-title"><span class="num-badge">05</span>依据与证据</div><span class="card-sub">Manifest · 签名 · 摘要绑定 · 审批记录</span></div>
      <div class="field-list">${rows}</div>
      <div class="row wrap" style="margin-top:7px"><span class="tiny muted">审计锚点</span>${anchors}<span class="tiny muted">链校验通过 ${P.audit.chain.count}/${P.audit.chain.count}</span></div>
    </div>`;
  }

  function ifNotData(sc) {
    const base = P.scenarios[sc].brief.if_not;
    if (sc === "a") {
      if (state.aApproved) {
        return {
          headline: "审批门槛已满足（2/2）",
          lines: [
            "星核按固定 skill_ref 重载并校验 skill，再带 ApprovalCredential 下发命令。",
            "命令经触点 PEP 复核后调用 alerting.close_ticket；结果以签名 Receipt 为准。",
            "不可逆写失败时不自动重试；回执缺失或非法才进入对账。"
          ]
        };
      }
      if (state.aRejected) {
        return {
          headline: "已拒绝：任务将终止",
          lines: [
            "工作流以 approval_rejected 结束，不下发 close_ticket。",
            "无工单副作用；如需继续须新建任务并重新走双人审批。",
            "拒绝理由、审批人 jti 与 act_chain 写入审批审计。"
          ]
        };
      }
    }
    if (sc === "b" && state.bReleased) {
      return {
        headline: "已交还：自动对账恢复",
        lines: [
          "工作流退出接管暂停后继续轮询在途表，直到 executed / not_executed 或超时。",
          "若超时：MarkUnknown 写 unknown 队列，任务 failed/manual_reconciliation_required。",
          "进入队列后由具备 ops 角色的主体标记 executed 或 not_executed。"
        ]
      };
    }
    if (sc === "c" && state.cReviewed) {
      return {
        headline: "复核已记录 · 任务保持 failed",
        lines: [
          "复核结论不改变原任务终态，不自动重试写入。",
          "若需继续，应新建任务并使用新的幂等键。",
          "情景记忆与审计保留固定模板摘要，不保存自由文本。"
        ]
      };
    }
    return base;
  }

  function renderConsequence(sc, S) {
    const d = ifNotData(sc);
    return `<div class="card brief-card span-5">
      <div class="card-head"><div class="card-title"><span class="num-badge">06</span>不处理会怎样</div><span class="card-sub">${sc === "c" ? "终态与后续动作" : "超时 / 过期路径"}</span></div>
      <div class="consequence-head${sc === "c" ? " danger" : ""}"><span class="dot ${sc === "c" ? "danger" : "warn"}"></span>${esc(d.headline)}</div>
      <ul class="consequence-list">${d.lines.map((l) => "<li>" + esc(l) + "</li>").join("")}</ul>
    </div>`;
  }

  function renderActionA(S) {
    const ap = S.approval;
    const d = derivedA();
    const first = ap.actions[0];
    const me = P.actors.a;
    const meCls = d.status === "approved" ? "done" : d.status === "rejected" ? "reject" : "you";
    const meBadge = d.status === "approved" ? chip("已批准", "ok") : d.status === "rejected" ? chip("已拒绝", "danger") : chip("待你决定", "warn");
    const progress = `<div class="approver-progress">
      <div class="approver-row done">
        <span class="approver-avatar">CW</span>
        <span class="who">chen.wei<small>审批人 · 第 1/2 人</small></span>
        <span class="st">${chip("已批准", "ok")} <span class="tiny muted">${esc(fmtClock(first.at_ms))}</span></span>
      </div>
      <div class="approver-row ${meCls}">
        <span class="approver-avatar">ZM</span>
        <span class="who">${esc(me.subject)}<small>${esc(me.display)} · 审批人 · 你</small></span>
        <span class="st">${meBadge}</span>
      </div>
    </div>`;
    let stateBox = "";
    if (d.status === "approved") {
      stateBox = '<div class="action-success"><b>已满足 2/2 位互异审批人（原型模拟）。</b> 工作流将 ReloadSkill 校验固定版本，签发 ApprovalCredential 后进入 AuthorizeCommand。</div>';
    } else if (d.status === "rejected") {
      stateBox = '<div class="alert-inline danger"><span><b>已拒绝（原型模拟）。</b> 审批记录 rejected，工作流按 approval_rejected 终止，不下发命令。</span></div>';
    } else if (state.aError) {
      stateBox = '<div class="action-error">' + esc(state.aError) + "</div>";
    }
    const buttons = d.status === "pending"
      ? '<button type="button" class="btn primary" data-action="approve-a">批准并满足 2/2</button><button type="button" class="btn danger-outline" data-action="reject-a">拒绝…</button>'
      : d.status === "approved" ? chip("审批完成 · 2/2", "ok") : chip("审批拒绝", "danger");
    const commentDisabled = d.status !== "pending" ? " disabled" : "";
    return `<div class="action-panel">
      <div class="action-left">
        ${progress}
        <div class="binding-line">
          <span>approval_id <b>${esc(ap.approval_id)}</b></span>
          <span>args_digest <b>${esc(shortHash(ap.args_digest, 12))}</b></span>
          <span>idempotency_key <b>${esc(shortHash(ap.idempotency_key, 10))}</b></span>
        </div>
        ${stateBox}
      </div>
      <div class="action-right">
        <div>
          <label class="field-label-sm" for="a-comment">审批意见 / 拒绝理由</label>
          <textarea class="textarea" id="a-comment" data-bind="aComment" placeholder="批准可选；拒绝时必须填写非空理由"${commentDisabled}>${esc(state.aComment)}</textarea>
        </div>
        <div class="action-buttons">${buttons}</div>
        <div class="action-note">${esc(S.brief.action_note)} 拒绝空理由会被服务端以 <span class="mono">ERR_CN_APPROVAL_REASON_REQUIRED</span> 拒绝，审批保持 pending。</div>
      </div>
    </div>`;
  }

  function renderActionB(S) {
    const h = S.handoff;
    const released = state.bReleased;
    const leftTop = released
      ? '<div class="alert-inline ok"><span><b>已交还控制权（原型模拟）。</b> takeover 标记清除后，工作流退出暂停并恢复自动对账；在途对账轮询继续。</span></div>'
      : '<div class="alert-inline"><span><b>已接管 · 暂停点待确认。</b> takeover 标记已写入并阻断后续 PrepareStep 与主动触发；当前在途 ReconcileStep 不读取 takeover 信号（<span class="mono">takeover_paused=false</span>），对账等待仍剩 23 秒。</span></div>';
    const ops = [
      "只读核对工单系统：INC-20261226-0402 当前为 acknowledged 还是 open（不要在此界面猜测工具执行结果）。",
      "若已 acknowledged：交还控制权，让对账按 executed 收敛；若仍 open：交还后按 not_executed 收敛。",
      "若对账先超时：任务转 failed/manual_reconciliation_required 并进入 unknown 队列，由 ops 角色标记 executed 或 not_executed。"
    ].map((t, i) => '<div class="op-item"><span class="op-num">' + (i + 1) + "</span><span>" + esc(t) + "</span></div>").join("");
    const unclosed = h.unclosed_steps[0];
    return `<div class="action-panel">
      <div class="action-left">
        ${leftTop}
        <div class="op-sheet">${ops}</div>
        <div class="binding-line">
          <span>HandoffView <b>${esc(h.scope)} / ${esc(h.target)}</b></span>
          <span>unclosed_steps <b>1</b></span>
          <span>pending_approvals <b>0</b></span>
          <span>generated_at <b>${esc(fmtTime(h.generated_at_ms))}</b></span>
        </div>
        <div class="alert-inline info"><span><b>未闭环 Step：</b><span class="mono">${esc(unclosed.step_id)} · ${esc(unclosed.tool_name)} · ${esc(unclosed.status)}</span> · side_effect <span class="mono">${esc(unclosed.side_effect)}</span> · params <span class="mono">${esc(paramsText(unclosed))}</span></span></div>
      </div>
      <div class="action-right">
        <div class="action-buttons">
          ${released
            ? '<button type="button" class="btn primary" data-action="retake-takeover">重新接管（原型模拟）</button>'
            : '<button type="button" class="btn primary" data-action="release-takeover">交还控制权并恢复</button>'}
          <button type="button" class="btn" disabled title="尚未进入 unknown 队列；处置仅对 pending_manual_reconciliation 记录开放">unknown 处置（未入队）</button>
        </div>
        <div class="action-note">${esc(S.brief.action_note)} 当前 <span class="mono">unknown_records=[]</span>；<span class="mono">POST /hub/v1/unknown/resolve</span> 需任务已 failed/manual_reconciliation_required 且调用者具备 <span class="mono">ops</span> 角色。</div>
        <div class="action-note">交还调用：<span class="mono">POST /hub/v1/takeover/release</span>，清除 <span class="mono">kv takeover:task:${esc(S.task_id)}</span> 并写 takeover 审计。</div>
      </div>
    </div>`;
  }

  function renderActionC(S) {
    const opts = [
      ["state_drift", "状态漂移 · 无副作用"],
      ["new_task", "需新建任务继续"],
      ["escalate", "升级安全事件"]
    ];
    const radios = opts.map(([val, label]) =>
      '<label class="radio-opt' + (state.cConclusion === val ? " selected" : "") + '"><input type="radio" name="c-conclusion" value="' + val + '" data-bind="cConclusion"' + (state.cConclusion === val ? " checked" : "") + ">" + esc(label) + "</label>"
    ).join("");
    const leftTop = state.cReviewed
      ? '<div class="alert-inline ok"><span><b>复核结论已记录（原型模拟）。</b> 原任务保持 failed，不改变终态、不自动重试；复核动作将写审计。</span></div>'
      : '<div class="alert-inline danger"><span><b>根因判定：执行期状态漂移。</b> 计划和读步骤时工单仍为 open；执行前 5 秒被外部操作置为 acknowledged；<span class="mono">alerting.ack_ticket</span> 返回 <span class="mono">tool_error: ticket_not_open</span>，未产生副作用。</span></div>';
    const chain = '<div class="stage-checks"><span class="check-chip">plan 时 ticket=open</span><span class="check-chip warn">17:04:36 外部置 acknowledged</span><span class="check-chip warn">17:04:41 tool_error</span><span class="check-chip ok">side_effect=false</span><span class="check-chip ok">signature verified</span></div>';
    return `<div class="action-panel">
      <div class="action-left">
        ${leftTop}
        ${chain}
        <div class="binding-line" style="margin-top:6px">
          <span>receipt_id <b>${esc(S.task.receipt_ids[2])}</b></span>
          <span>outcome <b>failed</b></span>
          <span>reconciled <b>false</b></span>
          <span>unknown <b>未产生</b></span>
        </div>
      </div>
      <div class="action-right">
        <div>
          <span class="field-label-sm">复核结论</span>
          <div class="radio-row">${radios}</div>
        </div>
        <div>
          <label class="field-label-sm" for="c-comment">复核备注（不进入情景记忆原文）</label>
          <textarea class="textarea" id="c-comment" data-bind="cComment" placeholder="可选：补充复核依据；注意不要填写凭据">${esc(state.cComment)}</textarea>
        </div>
        <div class="action-buttons">
          <button type="button" class="btn primary" data-action="record-review">记录复核结论</button>
          <button type="button" class="btn" data-action="new-task">新建任务（新幂等键）</button>
          <button type="button" class="btn ghost" data-action="escalate">升级为安全事件</button>
        </div>
        <div class="action-note">${esc(S.brief.action_note)} 失败任务不会自动重试；直接重放原幂等键仍返回失败终态。</div>
      </div>
    </div>`;
  }

  function renderAction(sc, S) {
    const sub = sc === "a" ? "批准 / 拒绝 · 绑定 approval_id + args_digest"
      : sc === "b" ? "核对 · 交还 · 进入 unknown 后按 ops 处置"
      : "复核结论 · 新建任务 · 不自动重试写入";
    const body = sc === "a" ? renderActionA(S) : sc === "b" ? renderActionB(S) : renderActionC(S);
    return `<div class="card brief-card action-card span-12">
      <div class="card-head"><div class="card-title"><span class="num-badge">03</span>要我做什么</div><span class="card-sub">${esc(sub)}</span></div>
      ${body}
    </div>`;
  }

  function renderTodo() {
    const sc = state.scenario;
    const S = P.scenarios[sc];
    const task = S.task;
    const act = P.actors[S.actor_key];
    const st = scenarioStatus(sc);
    const whyTone = sc === "a" ? "warn" : sc === "b" ? "info" : "danger";
    const whyChips = S.brief.why_me_chips.map((c) => chip(c, "neutral")).join("");
    const stepPills = task.steps.map((s, i) => {
      const cls = stepPillClass(s);
      return (i > 0 ? '<span class="step-arrow">→</span>' : "") + '<span class="step-pill ' + cls + '"><span class="sn">' + pad2(s.index) + "</span>" + esc(s.tool_name) + " · " + esc(stepStatusLabel(s)) + "</span>";
    }).join("");
    const taskCard = `<div class="card brief-card span-7">
      <div class="card-head"><div class="card-title"><span class="num-badge">01</span>这个任务是什么</div><span class="card-sub">${esc(task.source)} → ${esc(task.trigger_id)} · ${esc(S.label.split(" · ")[0])} 场景</span></div>
      <p class="task-summary">${esc(task.intent_summary)}</p>
      <div class="kv-grid c3">
        <div class="kv"><div class="k">请求人 / 部门</div><div class="v">${esc(task.requester)} · ${esc(task.dept_id)}</div></div>
        <div class="kv"><div class="k">任务 / 运行</div><div class="v mono">${esc(task.task_id)} · ${esc(task.run_id)}</div></div>
        <div class="kv"><div class="k">来源事件 / 游标</div><div class="v mono">${esc(task.event_id)} · ${esc(task.event_cursor)}</div></div>
        <div class="kv"><div class="k">触发策略 / 版本</div><div class="v mono">${esc(task.trigger_id)} · ${esc(task.policy_version)}</div></div>
        <div class="kv"><div class="k">技能包 / 版本</div><div class="v mono">alert-triage@1.0.0 · 触点侧</div></div>
        <div class="kv"><div class="k">模型档位 / Profile</div><div class="v mono">${esc(task.model_tier)} → ${esc(task.model_profile)}</div></div>
      </div>
      <div class="steps-inline">${stepPills}</div>
    </div>`;
    const briefMain = `<section class="brief-main">
      <div class="detail-head">
        <div>
          <div class="eyebrow">决策简报 · 场景 ${esc(sc.toUpperCase())} · <span class="mono">${esc(S.task_id)}</span></div>
          <h1 class="brief-title">${esc(S.brief.headline)}</h1>
          <div class="brief-idline">
            ${chip(st.label, st.tone)}
            ${chip("角色 " + act.roles.join(" / "), "neutral")}
            ${chip("敏感度上限 " + act.max_sensitivity, "outline")}
            <span>${esc(S.event.ticket_id)} · ${esc(task.source)} · trace <span class="mono">${esc(task.trace_id.slice(0, 10))}…</span></span>
          </div>
        </div>
        ${clockCard(sc)}
      </div>
      <div class="why-callout ${whyTone}">
        <div class="why-mark">02</div>
        <div class="why-body">
          <div class="why-label">为什么需要我</div>
          <div class="why-text">${esc(S.brief.why_me)}</div>
          <div class="why-chips">${whyChips}</div>
        </div>
      </div>
      <div class="grid cols-12 brief-grid">
        ${taskCard}
        ${renderImpact(sc, S)}
        ${renderAction(sc, S)}
        ${renderEvidence(sc, S)}
        ${renderConsequence(sc, S)}
      </div>
    </section>`;
    return `<div class="brief-layout">${renderQueue()}${briefMain}</div>`;
  }

  function taskFilterRows() {
    const rows = P.runtime.task_rows.map((r) => ({ ...r }));
    const a = rows.find((r) => r.task_id === P.scenarios.a.task_id);
    const b = rows.find((r) => r.task_id === P.scenarios.b.task_id);
    const c = rows.find((r) => r.task_id === P.scenarios.c.task_id);
    if (state.aApproved) { a.status_label = "待执行"; a.next = "审批 2/2 已满足 · 等待重载与下发"; a.flags = ["已批准"]; a.risk_tone = "info"; }
    else if (state.aRejected) { a.status_label = "已拒绝"; a.next = "approval_rejected · 不下发命令"; a.flags = ["已拒绝"]; }
    if (state.bReleased) { b.next = "已交还 · 对账等待继续"; b.flags = ["已交还"]; }
    if (state.cReviewed) { c.flags = ["已复核"]; }
    if (state.taskFilter === "active") return rows.filter((r) => ["waiting_approval", "running", "waiting_budget"].includes(r.status));
    if (state.taskFilter === "failed") return rows.filter((r) => r.status === "failed");
    if (state.taskFilter === "waiting") return rows.filter((r) => r.status === "waiting_approval" || r.status === "waiting_budget");
    return rows;
  }

  function statusTone(status) {
    const map = { waiting_approval: "warn", running: "info", waiting_budget: "warn", failed: "danger", succeeded: "ok", canceled: "neutral", rejected: "danger" };
    return map[status] || "neutral";
  }

  function renderRunning() {
    const sum = P.runtime.tasks;
    const kpis = [
      { k: "在途任务", v: sum.in_flight, s: "待审批 1 · 预算暂停 1 · 运行 2", cls: "" },
      { k: "待审批", v: sum.pending_approvals, s: "不可逆写 1/2 · 剩余 05:28", cls: "warn" },
      { k: "对账中", v: 1, s: "reconcile in_progress · 已接管", cls: "info" },
      { k: "预算暂停", v: 1, s: "max_tool_calls 8/8 · pause", cls: "warn" },
      { k: "事件积压", v: P.runtime.pipeline.consumer_backlog, s: "seq 1,842 · 4/4 消费者同步", cls: "" }
    ].map((x) => '<div class="kpi ' + x.cls + '"><div class="k">' + esc(x.k) + '</div><div class="v">' + x.v + '</div><div class="s">' + esc(x.s) + "</div></div>").join("");
    const filterDefs = [["all", "全部 6"], ["active", "进行中 4"], ["waiting", "等待 2"], ["failed", "失败 2"]];
    const tabs = filterDefs.map(([id, label]) =>
      '<button type="button" class="filter-tab' + (state.taskFilter === id ? " active" : "") + '" data-action="filter-task" data-filter="' + id + '">' + label + "</button>"
    ).join("");
    const rows = taskFilterRows().map((r) => {
      const sc = r.scenario;
      const active = sc ? ' class="clickable"' : "";
      const clickAttr = sc ? ' data-action="open-timeline" data-scenario="' + sc + '" tabindex="0"' : "";
      const flags = (r.flags || []).filter((f) => f !== r.status_label).map((f) => chip(f, f === "待审批" ? "warn" : f === "已复核" ? "ok" : f === "预算暂停" ? "warn" : "info", "sm")).join(" ");
      return `<tr${active}${clickAttr}>
        <td><div class="task-id-cell"><span class="id">${esc(r.task_id)}</span><span class="sub">${esc(r.dept_id)} · run-1${sc ? " · 场景 " + esc(sc.toUpperCase()) : ""}</span></div></td>
        <td>${chip(r.status_label, statusTone(r.status))}${flags ? '<div style="margin-top:3px" class="row wrap">' + flags + "</div>" : ""}</td>
        <td><div class="intent">${esc(r.summary)}</div></td>
        <td><div class="mono" style="font-size:10px">${esc(r.requester)}</div><div class="tiny muted">${esc(r.dept_id)}</div></td>
        <td><div class="next">${esc(r.next)}</div></td>
        <td><div class="mono tiny">${esc(fmtClock(r.updated_at_ms))}</div>${sc ? '<button type="button" class="btn sm ghost" style="padding-left:0;padding-right:0" data-action="open-todo" data-scenario="' + sc + '">决策简报 →</button>' : '<span class="tiny muted">历史</span>'}</td>
      </tr>`;
    }).join("");
    const conns = P.runtime.connections.map((c) => {
      const bars = Array.from({ length: c.credit_window }, (_, i) => '<i class="' + (i < c.credits_remaining ? "on" : "") + '"></i>').join("");
      return `<div class="conn-row">
        <div class="conn-top"><span class="conn-name">${esc(c.touchpoint_id)}</span>${chip("active", "ok", "sm")}</div>
        <div class="tiny muted">${esc(c.owner_dept)} · ${esc(c.scope.join(","))} · conn <span class="mono">${esc(shortHex(c.connection_id, 8))}</span> · 心跳 ${esc(fmtClock(c.last_heartbeat_ms))}</div>
        <div class="conn-meta">
          <div>lag<b>${esc(c.lag_ms)} ms</b></div>
          <div>queue_depth<b>${esc(c.queue_depth)}</b></div>
          <div>credit<b>${esc(c.credits_remaining)}/${esc(c.credit_window)}</b></div>
        </div>
        <div class="credit-bar">${bars}</div>
      </div>`;
    }).join("");
    const f = P.runtime.funnel;
    const funnelCells = [
      ["l1_entered", f.l1_entered], ["l1_passed", f.l1_passed], ["triggered", f.triggered],
      ["estop_blocked", f.estop_blocked], ["takeover_blocked", f.takeover_blocked], ["wakeup_quota_exceeded", f.wakeup_quota_exceeded],
      ["dropped_no_rule_match", f.dropped_no_rule_match], ["dropped_threshold_not_met", f.dropped_threshold_not_met], ["dropped_storm_suppression", f.dropped_storm_suppression]
    ].map(([k, v]) => '<div class="funnel-cell"><div class="k">' + esc(k) + '</div><div class="v">' + Number(v).toLocaleString("en-US") + "</div></div>").join("");
    const passPct = Math.round((f.l1_passed / f.l1_entered) * 1000) / 10;
    return `<div class="view-head">
      <div><h1 class="view-title">运行中</h1><div class="view-sub">以任务为单元的运行时总览 · 快照 ${esc(P.meta.snapshot_label)} · 所有动作经北向接口（静态原型不连接）</div></div>
      <div class="view-tags">${chip("4 在途", "info")}${chip("1 待审批", "warn")}${chip("1 接管", "info")}${chip("0 unknown 待处置", "neutral")}${chip("0 活动急停", "ok")}</div>
    </div>
    <div class="kpi-strip">${kpis}</div>
    <div class="grid cols-12">
      <div class="stack span-8">
        <div class="card">
          <div class="panel-head">
            <div class="panel-title">任务队列 <span class="card-sub">点击场景任务打开时间线 · 任务列表不混入事件明细</span></div>
            <div class="filter-tabs">${tabs}</div>
          </div>
          <div class="table-wrap"><table class="table task-table">
            <thead><tr><th>任务</th><th>状态</th><th>意图</th><th>请求人</th><th>下一步 / 阻断</th><th>更新</th></tr></thead>
            <tbody>${rows}</tbody>
          </table></div>
          <div class="row wrap" style="margin-top:8px">
            ${chip("待我处理 3", "accent")}${chip("接管列表 1", "info")}${chip("unknown 待处置 0 · 已处置 1", "neutral")}${chip("预算暂停 1", "warn")}
            <span class="tiny muted">任务视图已按请求人 / 部门 / 敏感度裁剪；S2/S3 任务显示 trimmed 摘要。</span>
          </div>
        </div>
      </div>
      <div class="side-stack span-4">
        <div class="card tight">
          <div class="panel-head"><div class="panel-title">触点连接与信用</div>${chip("2 active", "ok", "sm")}</div>
          <div class="conn-card">${conns}</div>
          <div class="binding-line" style="margin-top:8px;margin-bottom:0">
            <span>credit <b>${esc(P.runtime.pipeline.credit_action)}</b></span>
            <span>window <b>${esc(P.runtime.pipeline.credit_window)}</b></span>
            <span>backlog <b>${esc(P.runtime.pipeline.consumer_backlog)}</b></span>
            <span>latest_seq <b>${esc(P.runtime.pipeline.latest_seq)}</b></span>
          </div>
        </div>
        <div class="card tight">
          <div class="panel-head"><div class="panel-title">漏斗快照</div><span class="card-sub">L1 通过率 ${passPct}%</span></div>
          <div class="funnel-grid">${funnelCells}</div>
          <div class="row" style="margin-top:8px;gap:8px"><div class="bar-track" style="flex:1"><div class="bar-fill" style="width:${passPct}%"></div></div><span class="tiny mono muted">${f.l1_passed}/${f.l1_entered}</span></div>
          <div class="tiny muted" style="margin-top:5px;line-height:1.45">固定输出 l1_entered / l1_passed / triggered / estop_blocked / takeover_blocked 等核心计数；触发策略与预算按 policy_version 幂等下发。</div>
        </div>
      </div>
    </div>
    <div class="card tight" style="margin-top:11px">
      <div class="panel-head"><div class="panel-title">值班关注 <span class="card-sub">三个场景的下一步 · 点击打开决策简报</span></div><div class="row">${chip("A 待审批", "warn", "sm")}${chip("B 对账中 · 已接管", "info", "sm")}${chip("C 失败待复核", "danger", "sm")}</div></div>
      <div class="focus-list">
        ${SCENARIOS.map((id) => {
          const S = P.scenarios[id];
          const st = scenarioStatus(id);
          const next = id === "a" ? (state.aApproved ? "审批 2/2 已满足，等待 ReloadSkill 与命令下发" : state.aRejected ? "已拒绝，任务将 failed/approval_rejected" : "第 2/2 位审批人待决定，过期前剩余 " + fmtCountdown(remainSec(A_EXPIRES))) : id === "b" ? (state.bReleased ? "已交还控制权，对账轮询已恢复" : "接管标记已写入；在途 ReconcileStep 剩余 23s，超时进入 unknown 队列") : (state.cReviewed ? "复核结论已记录；原任务保持 failed，不自动重试" : "工具返回 ticket_not_open，回执验签通过且无副作用；待复核");
          return '<button type="button" class="focus-item" data-action="open-todo" data-scenario="' + id + '">' +
            '<div class="row" style="justify-content:space-between"><span class="q-title">' + esc(S.queue.title) + '</span>' + chip(st.label, st.tone, "sm") + '</div>' +
            '<div class="q-sub">' + esc(next) + '</div>' +
            '<div class="q-meta"><span>' + esc(S.task_id) + '</span><span class="q-time">' + esc(S.event.ticket_id) + ' →</span></div></button>';
        }).join("")}
      </div>
    </div>`;
  }

  function graphSvg() {
    return `<svg class="graph-svg" viewBox="0 0 720 148" role="img" aria-label="态势实体依赖图">
      <path class="edge-line" d="M168 28 C215 28 215 26 270 24"/>
      <path class="edge-line" d="M168 100 C218 100 218 72 270 66"/>
      <path class="edge-line" d="M454 24 C505 24 505 58 566 70"/>
      <path class="edge-line" d="M454 108 C505 108 505 86 566 82"/>
      <text class="edge-label" x="194" y="18">linked_to</text>
      <text class="edge-label" x="196" y="84">linked_to</text>
      <text class="edge-label" x="482" y="40">affects</text>
      <text class="edge-label" x="480" y="112">affects</text>
      <rect class="node-alert" x="12" y="12" width="156" height="34" rx="7"/>
      <text class="node-label" x="22" y="27">ALT-20261226-0081</text>
      <text class="node-sub" x="22" y="39">P1 告警 · firing</text>
      <rect class="node-alert" x="12" y="84" width="156" height="34" rx="7"/>
      <text class="node-label" x="22" y="99">ALT-20261226-0079</text>
      <text class="node-sub" x="22" y="111">P1 告警 · firing</text>
      <rect class="node-ticket" x="270" y="8" width="184" height="32" rx="7"/>
      <text class="node-label" x="280" y="22">INC-20261226-0417</text>
      <text class="node-sub" x="280" y="33">工单 · acknowledged</text>
      <rect class="node-ticket" x="270" y="50" width="184" height="32" rx="7"/>
      <text class="node-label" x="280" y="64">INC-20261226-0402</text>
      <text class="node-sub" x="280" y="75">工单 · open / ack unknown</text>
      <rect class="node-ticket" x="270" y="92" width="184" height="32" rx="7"/>
      <text class="node-label" x="280" y="106">INC-20261226-0384</text>
      <text class="node-sub" x="280" y="117">工单 · acknowledged（漂移）</text>
      <rect class="node-ci" x="566" y="58" width="142" height="40" rx="7"/>
      <text class="node-label" x="576" y="74">ci-pay-gw-03</text>
      <text class="node-sub" x="576" y="88">支付网关 03 · in_change</text>
    </svg>`;
  }

  function renderSituationBody() {
    const act = actor();
    const deptOk = P.situation.systems.some((s) => s.dept_id === act.dept_id);
    if (!deptOk) {
      return `<div class="card"><div class="alert-inline info"><span><b>当前部门没有可见的态势对象。</b> 态势按来源部门隔离：dept_id 为空的对象全局可见，归属部门对象仅同部门调用者可见，特权角色不绕过；当前身份 <span class="mono">${esc(act.subject)} · ${esc(act.dept_id)}</span>。可切回场景 A（dept-it 审批人）查看完整态势。</span></div></div>`;
    }
    const maxRank = sensitivityRank(act.max_sensitivity);
    const visibleAnoms = P.situation.anomalies.filter((a) => sensitivityRank(a.sensitivity) <= maxRank);
    const trimmedAnoms = P.situation.anomalies.length - visibleAnoms.length;
    const memories = P.memories.filter((m) => m.scope !== "dept" || m.dept_id === act.dept_id);
    const sysRows = P.situation.systems.map((s) => `<tr>
      <td><div class="mono" style="font-weight:700;color:#1d304a">${esc(s.system_id)}</div><div class="tiny muted">${esc(s.name)}</div></td>
      <td>${esc(s.owner)}<div class="tiny muted mono">${esc(s.dept_id)}</div></td>
      <td class="mono">${esc(s.touchpoint_id)}</td>
      <td>${chip(s.health, s.health === "ok" ? "ok" : "warn", "sm")}</td>
      <td class="num">${s.anomaly_count}</td>
      <td>${chip(s.sensitivity, "outline", "sm")}</td>
    </tr>`).join("");
    const entRows = P.situation.entities.map((e) => `<tr>
      <td><div class="mono" style="font-weight:600">${esc(e.entity_id)}</div><div class="tiny muted">${esc(e.label)}</div></td>
      <td>${chip(e.entity_type, "neutral", "sm")}<div class="tiny muted mono">${esc(e.system_id)}</div></td>
      <td class="mono">${esc(e.state.status || "—")}${e.state.ack ? " / ack=" + esc(e.state.ack) : ""}</td>
      <td>${chip(e.health, e.health === "ok" ? "ok" : "warn", "sm")}</td>
      <td class="num">${e.anomaly_count}</td>
    </tr>`).join("");
    const anomRows = visibleAnoms.map((a) => `<div class="row" style="align-items:flex-start;gap:7px;padding:4px 0;border-bottom:1px solid #f0ede6">
      <span class="dot ${a.severity === "high" ? "danger" : "warn"}" style="margin-top:5px"></span>
      <div style="min-width:0;flex:1"><div style="font-size:10.8px;font-weight:650;color:#2a394f">${esc(a.anomaly_id)} · ${esc(a.severity)} · ${esc(a.status)}</div><div class="tiny muted mono">${esc(a.entity_ref)}</div></div>
      <span class="tiny mono muted">conf ${esc(a.confidence)}</span>
    </div>`).join("");
    const edgeRows = P.situation.edges.map((e) => `<span class="edge-item"><b>${esc(e.from_ref.replace("alerting:", "").replace("cmdb:", ""))}</b> <span class="mono">→</span> <b>${esc(e.to_ref.replace("alerting:", "").replace("cmdb:", ""))}</b> · ${esc(e.type)} · ${esc(e.confidence)}</span>`).join("");
    const capRows = P.situation.capabilities[0].write.map((w) => `<tr>
      <td class="mono">${esc(w.tool)}</td>
      <td>${chip(w.side_effect, w.side_effect === "IRREVERSIBLE_WRITE" ? "danger" : "info", "sm")}</td>
      <td>${esc(String(w.approval).split(" · ")[0])}</td>
    </tr>`).join("");
    const memItems = memories.map((m) => {
      const kindTone = m.kind === "episodic" ? "accent" : m.kind === "semantic" ? "violet" : "neutral";
      const kindLabel = m.kind === "episodic" ? "情景" : m.kind === "semantic" ? "语义" : "程序";
      const statusTone = m.status === "candidate" ? "warn" : m.status === "active" ? "ok" : "neutral";
      const statusLabel = m.status === "candidate" ? "候选 · 未批准不检索" : m.status === "active" ? "active" : m.status;
      const meta = m.kind === "episodic"
        ? "固定模板摘要 · refs " + m.refs.length + " · 无自由文本 · 任务终态写入"
        : m.kind === "semantic"
          ? "category " + m.category + " · confidence " + m.confidence + " · review " + (m.review_due_at ? fmtClock(m.review_due_at).slice(0, 5) + " 前" : "—")
          : "仅严格引用 · 不保存正文 · " + m.content_ref.slice(0, 44) + "…";
      return `<div class="mem-item${m.status === "candidate" ? " mem-cand" : ""}">
        <div class="mem-top">${chip(kindLabel, kindTone, "sm")}${chip(m.scope === "dept" ? "dept " + m.dept_id : m.scope, "neutral", "sm")}${m.category ? chip(m.category, "outline", "sm") : ""}${chip(statusLabel, statusTone, "sm")}</div>
        <div class="mem-summary">${esc(m.summary)}</div>
        <div class="mem-meta"><b>${esc(m.memory_id)}</b> · ${esc(meta)}</div>
      </div>`;
    }).join("");
    const objCells = [
      ["System", P.situation.systems.length, "系统 + 归属 + 健康"],
      ["Entity", P.situation.entities.length, "关键实体与状态"],
      ["Anomaly", visibleAnoms.length + (trimmedAnoms ? " +" + trimmedAnoms : ""), trimmedAnoms ? "S2 明细已裁剪" : "异常与置信度"],
      ["Edge", P.situation.edges.length, "依赖与关联"],
      ["Capability", P.situation.capabilities.length, "读 / 写 / 审批"],
      ["Ownership", Object.keys(P.situation.ownership).length, "部门归属"]
    ].map(([k, v, n]) => '<div class="object-cell"><div class="k">' + k + '</div><div class="v">' + v + '</div><div class="n">' + esc(n) + "</div></div>").join("");
    const trimmedNote = trimmedAnoms
      ? '<div class="alert-inline" style="margin-top:6px"><span><b>' + trimmedAnoms + ' 条 S2 异常已裁剪。</b> 当前身份上限 ' + esc(act.max_sensitivity) + '，仅返回存在 / 健康 / 异常计数，不展示明细；S2/S3 聚合不计入可见 anomaly_counts。</span></div>'
      : '<div class="alert-inline ok" style="margin-top:6px"><span><b>S3 全量可见。</b> 当前身份 security_oncall，可读 S0–S3 明细；部门隔离仍生效（dept-security 身份看不到 dept-it 归属对象）。</span></div>';
    return `<div class="grid cols-12">
      <div class="stack span-8">
        <div class="card tight">
          <div class="panel-head"><div class="panel-title">系统与归属 <span class="card-sub">System · Ownership</span></div><span class="card-sub">dept-it</span></div>
          <div class="table-wrap"><table class="table compact">
            <thead><tr><th>系统</th><th>归属 / 部门</th><th>触点</th><th>健康</th><th class="num">异常</th><th>敏感度</th></tr></thead>
            <tbody>${sysRows}</tbody>
          </table></div>
        </div>
        <div class="card tight">
          <div class="panel-head"><div class="panel-title">异常与关键实体 <span class="card-sub">Anomaly · Entity</span></div><span class="card-sub">S2 明细不落态势</span></div>
          ${anomRows}${trimmedNote}
          <div class="table-wrap" style="margin-top:7px"><table class="table compact">
            <thead><tr><th>实体</th><th>类型 / 系统</th><th>当前状态</th><th>健康</th><th class="num">异常</th></tr></thead>
            <tbody>${entRows}</tbody>
          </table></div>
        </div>
        <div class="card tight graph-card">
          <div class="panel-head"><div class="panel-title">依赖与关联 <span class="card-sub">Edge</span></div><span class="card-sub">${P.situation.edges.length} 条边 · 含 system:alerting → system:cmdb reads_ci</span></div>
          ${graphSvg()}
          <div class="edge-list">${edgeRows}</div>
        </div>
      </div>
      <div class="stack span-4">
        <div class="card tight">
          <div class="panel-head"><div class="panel-title">态势六对象口径</div><span class="card-sub">复用真实字段</span></div>
          <div class="object-grid">${objCells}</div>
          <div class="tiny muted" style="margin-top:6px;line-height:1.45">不存事件 payload 与明细；S2/S3 写入即裁剪为 exists / health / anomaly_count；人工更正先写审计再追加修正记录。</div>
        </div>
        <div class="card tight">
          <div class="panel-head"><div class="panel-title">记忆 <span class="card-sub">范围与敏感度双重隔离</span></div>${chip("候选不参与检索", "warn", "sm")}</div>
          <div class="mem-list">${memItems}</div>
          <div class="tiny muted" style="margin-top:6px;line-height:1.45">情景无自由文本，只由结构化字段拼固定模板；语义候选批准后才检索；程序只存严格引用；查询词不落库；使用记录进入 Manifest.Context。</div>
        </div>
        <div class="card tight">
          <div class="panel-head"><div class="panel-title">能力矩阵 <span class="card-sub">CapabilityMatrix</span></div>${chip("alerting", "outline", "sm")}</div>
          <div class="kv-grid c3" style="margin-bottom:5px">
            <div class="kv"><div class="k">read</div><div class="v mono">3 tools</div></div>
            <div class="kv"><div class="k">event_sources</div><div class="v mono">alerting</div></div>
            <div class="kv"><div class="k">SLA</div><div class="v mono">7×24</div></div>
          </div>
          <div class="table-wrap cap-table-wrap"><table class="table compact">
            <thead><tr><th>write 工具</th><th>side_effect</th><th>审批</th></tr></thead>
            <tbody>${capRows}</tbody>
          </table></div>
          <div class="tiny muted" style="margin-top:6px;line-height:1.45">read: list_alerts / get_alert / get_ticket · cmdb: get_ci / search_ci（只读，无 write）。补偿工具 reopen_ticket 绑定 ack_ticket。</div>
        </div>
      </div>
    </div>`;
  }

  function auditTableRecords() {
    const sc = state.scenario;
    const anchors = uniqueAnchors(sc).map((a) => a.seq);
    const latest = P.audit.records.slice(-4).map((r) => r.seq);
    const set = new Set(anchors.concat(latest));
    if (state.auditFocus) {
      const rec = auditRec(state.auditFocus);
      if (rec) set.add(rec.seq);
    }
    return P.audit.records.filter((r) => set.has(r.seq)).sort((a, b) => b.seq - a.seq);
  }

  function renderAuditBody() {
    const chain = P.audit.chain;
    const rowsRecs = auditTableRecords();
    if (!rowsRecs.some((r) => r.audit_id === state.auditFocus)) {
      state.auditFocus = rowsRecs[0] ? rowsRecs[0].audit_id : P.audit.records[0].audit_id;
    }
    const sel = auditRec(state.auditFocus) || P.audit.records[0];
    const chainRows = rowsRecs.map((r) => {
      const selected = r.audit_id === sel.audit_id;
      const taskCell = r.task_id ? '<span class="mono">' + esc(r.task_id.replace("task-", "")) + "</span>" + (r.step_id ? '<div class="tiny muted">' + esc(r.step_id) + "</div>" : "") : '<span class="muted">—</span>';
      const typeTone = r.event_type === "receipt" ? "info" : r.event_type === "takeover" ? "info" : r.event_type === "estop" ? "danger" : r.event_type === "approval" ? "warn" : r.event_type === "command" ? "accent" : r.event_type === "reconcile" ? "violet" : "neutral";
      return `<tr class="clickable${selected ? " selected" : ""}" data-action="select-audit" data-audit="${r.audit_id}">
        <td class="mono num">${r.seq}</td>
        <td class="mono">${esc(fmtClock(r.timestamp_ms))}</td>
        <td>${chip(r.event_type, typeTone, "sm")}</td>
        <td><span class="mono" style="font-size:10px">${esc(r.decision || "—")}</span></td>
        <td>${taskCell}</td>
        <td class="tiny">${esc(principal(r))}</td>
        <td><span class="audit-row-hash">${esc(shortHex(r.record_hash, 8))}…</span></td>
      </tr>`;
    }).join("");
    const sec = sel;
    const detailFields = [
      ["event_type", sec.event_type],
      ["decision", sec.decision || "—"],
      ["timestamp", fmtTime(sec.timestamp_ms, true)],
      ["task / run", (sec.task_id || "—") + (sec.run_id ? " · " + sec.run_id : "")],
      ["step", sec.step_id || "—"],
      ["touchpoint", sec.touchpoint_id || "—"],
      ["principal", principal(sec)],
      ["jti", sec.jti || "—"],
      ["act_chain", (sec.act_chain || []).join(" → ") || "—"],
      ["receipt_id", sec.receipt_id || "—"],
      ["approval_ticket", sec.approval_ticket_id || "—"],
      ["model_profile", sec.model_profile || "—"]
    ].map(([k, v]) => '<div class="kv"><div class="k">' + esc(k) + '</div><div class="v mono">' + esc(v) + "</div></div>").join("");
    const receiptsRows = P.receipts.map((r) => {
      const failed = r.outcome === "failed";
      const unknown = r.outcome === "unknown";
      const recLabel = r.reconcile_status || (r.kind === "reconcile" ? "in_progress" : "—");
      const tone = failed ? "danger" : unknown ? "warn" : "ok";
      return `<tr>
        <td><div class="mono" style="font-weight:600">${esc(r.receipt_id)}</div><div class="tiny muted">${esc(r.kind)} · ${esc(r.command_id)}</div></td>
        <td><div class="mono">${esc(r.task_id.replace("task-", ""))}</div><div class="tiny muted">${esc(r.step_id)} · ${esc(r.tool_name)}</div></td>
        <td>${chip(r.decision + " / " + r.outcome, tone, "sm")}${r.reason ? '<div class="tiny muted" style="margin-top:2px">' + esc(r.reason) + "</div>" : ""}</td>
        <td><span class="sig-ok">✓ verified</span><div class="tiny muted">sig ${r.signature_valid ? "valid" : "invalid"}</div></td>
        <td>${chip("幂等命中 " + (r.idempotency_hit ? "是" : "否"), "neutral", "sm")}<div class="tiny muted" style="margin-top:2px">对账 ${esc(recLabel)}</div></td>
        <td class="mono tiny">${esc(fmtClock(r.finished_at_ms))}</td>
      </tr>`;
    }).join("");
    const unk = P.runtime.unknown_history;
    const unkAudit = auditRec("aud-000004");
    return `<div class="chain-bar">
      <div class="chain-status">
        <div class="chain-seal">✓</div>
        <div><div class="t">哈希链完整 · 未被篡改</div><div class="s">count ${chain.count} · broken_seq ${chain.broken_seq} · ${esc(fmtTime(NOW))} 校验</div></div>
      </div>
      <div class="chain-metrics">
        <div class="chain-metric"><div class="k">创世 → 链尾</div><div class="v">genesis → ${esc(shortHash(chain.last_hash, 16))}</div></div>
        <div class="chain-metric"><div class="k">算法</div><div class="v">sha256(prev_hash + "\\n" + JSON(record))</div></div>
        <div class="chain-metric"><div class="k">最近记录</div><div class="v">aud-000028 · ${esc(shortHex(chain.last_hash, 12))}…</div></div>
        <div class="chain-metric"><div class="k">证据视图</div><div class="v">本场景锚点 + 最新 · ${rowsRecs.length} 行</div></div>
      </div>
    </div>
    <div class="grid cols-12" style="margin-bottom:11px">
      <div class="stack span-7">
        <div class="card tight" style="padding-bottom:8px">
          <div class="panel-head"><div class="panel-title">审计哈希链 <span class="card-sub">点击行查看证据详情</span></div><span class="card-sub">seq 降序 · 本场景锚点 + 最近 4 条</span></div>
          <div class="table-wrap"><table class="table compact audit-table">
            <thead><tr><th class="num">seq</th><th>时间</th><th>类型</th><th>动作 / 决定</th><th>任务 / 步骤</th><th>主体</th><th>record_hash</th></tr></thead>
            <tbody>${chainRows}</tbody>
          </table></div>
        </div>
      </div>
      <div class="stack span-5">
        <div class="card detail-card" style="flex:1">
          <div class="panel-head"><div class="panel-title">证据详情 <span class="mono" style="font-size:10px;color:#6a7688">${esc(sel.audit_id)}</span></div>${chip(sel.event_type + " / " + (sel.decision || "—"), "info", "sm")}</div>
          <div class="detail-grid">${detailFields}</div>
          <div class="detail-block"><div class="k">IDEMPOTENCY / ARGS / RESULT</div>
            <div class="hash-box">idempotency_key: ${esc(sel.idempotency_key || "—")}<br>args_digest: ${esc(sel.args_digest || "—")}<br>result_digest: ${esc(sel.result_digest || "—")}</div>
          </div>
          <div class="detail-block"><div class="k">DETAIL</div><div class="detail-detail">${esc(sel.detail || "—")}</div></div>
          <div class="detail-block"><div class="k">HASH CHAIN</div>
            <div class="hash-box">prev_hash: ${esc(sel.prev_hash)}<br>record_hash: ${esc(sel.record_hash)}</div>
          </div>
        </div>
      </div>
    </div>
    <div class="grid cols-12">
      <div class="stack span-7">
        <div class="card tight">
          <div class="panel-head"><div class="panel-title">回执验签与对账 <span class="card-sub">Receipt · signature · idempotency · reconcile</span></div><span class="card-sub">${P.receipts.length} 条 · 1 failed / 1 in_progress</span></div>
          <div class="table-wrap"><table class="table compact">
            <thead><tr><th>回执 / 命令</th><th>任务 / 步骤 · 工具</th><th>decision / outcome</th><th>验签</th><th>幂等 / 对账</th><th>完成</th></tr></thead>
            <tbody>${receiptsRows}</tbody>
          </table></div>
          <div class="tiny muted" style="margin-top:6px;line-height:1.45">回执签名绑定 task / run / step / idempotency_key / args_digest；C 行 result_json 为 <span class="mono">ticket_not_open</span>、side_effect=false；B 行为 reconcile 回执，在途表命中返回 <span class="mono">in_progress</span>。S2/S3 回执不返回 result_json（trimmed=true）。</div>
        </div>
      </div>
      <div class="stack span-5">
        <div class="card tight">
          <div class="panel-head"><div class="panel-title">unknown 队列与处置</div><div class="row">${chip("待处置 0", "ok", "sm")}${chip("已处置 1", "neutral", "sm")}</div></div>
          <div class="row wrap" style="margin-bottom:6px">
            <button type="button" class="btn sm" disabled title="仅对 pending_manual_reconciliation 记录开放">标记已执行（executed）</button>
            <button type="button" class="btn sm" disabled title="仅对 pending_manual_reconciliation 记录开放">标记未执行（not_executed）</button>
            <span class="tiny muted">需 ops 角色</span>
          </div>
          <div class="alert-inline info" style="margin-bottom:6px"><span><b>当前 unknown 待处置 0。</b> 场景 B 仍在 reconciling / in_progress，尚未进入 unknown 队列；若 23 秒内超时，MarkUnknown 将写入 <span class="mono">pending_manual_reconciliation</span> 并把任务置 failed/manual_reconciliation_required，之后才能按 executed / not_executed 处置。</span></div>
          <div class="unknown-box">
            <div class="unknown-head">${chip("已处置历史", "neutral", "sm")}${chip(unk.status, "ok", "sm")}${chip("resolution " + unk.resolution, "ok", "sm")}</div>
            <div class="unknown-row"><b>${esc(unk.task_id)}</b> · ${esc(unk.run_id)} · ${esc(unk.step_id)} · ${esc(unk.tool_name)}</div>
            <div class="unknown-row">resolved_by <b>${esc(unk.resolved_by)}</b> · ${esc(fmtTime(unk.resolved_at_ms))} · 幂等键 <b>${esc(shortHash(unk.idempotency_key, 12))}</b></div>
            <div class="unknown-row">同一结论重复调用幂等；不同结论返回 409；先写审计再改状态。审计锚点 <button type="button" class="anchor-link" data-action="open-audit-link" data-audit="aud-000004">${esc(unkAudit.audit_id)}</button></div>
          </div>
          <div class="tiny muted" style="margin-top:6px;line-height:1.45">接口：<span class="mono">POST /hub/v1/unknown/resolve</span> · 请求体 <span class="mono">{task_id, run_id, step_id, resolution, reason}</span>；列表 <span class="mono">GET /hub/v1/unknown</span> 按请求人 / 部门 / 特权角色裁剪。</div>
        </div>
      </div>
    </div>`;
  }

  function govRoleTable() {
    const current = actor();
    const roleNote = (role) => {
      const map = {
        approver: "审批白名单 / IdP 角色 · 非请求人",
        oncall: "estop_local · takeover · replay · ops · estop_global",
        security_oncall: "estop_global · estop_local · 审计全量",
        platform_ops: "estop_global · replay · ops · 审计全量",
        domain_owner: "estop_local · takeover · 审计全量"
      };
      return map[role] || "—";
    };
    const actionNote = (role) => {
      const map = {
        approver: "审批决定（可逆 1 人 / 不可逆 2 人互异）",
        oncall: "域 / 触点 / 任务急停、接管 / 交还、取消、unknown 处置",
        security_oncall: "全局 / 本地急停、审计与证据复核",
        platform_ops: "全局急停、补偿、unknown 处置、发布门禁运维",
        domain_owner: "域急停、手动接管 / 交还"
      };
      return map[role] || "";
    };
    const roleOrder = ["approver", "oncall", "security_oncall", "platform_ops", "domain_owner"];
    const rows = roleOrder.map((r) => `<tr>
      <td><span class="mono" style="font-weight:700;color:#1e334e">${esc(r)}</span><div class="tiny muted">${esc(ROLE_LABEL[r] || r)}</div></td>
      <td>${esc(roleNote(r))}</td>
      <td>${esc(actionNote(r))}</td>
      <td>${current.roles.includes(r) ? chip("当前身份", "info", "sm") : '<span class="tiny muted">—</span>'}</td>
    </tr>`).join("");
    const ladder = P.governance.sensitivity.map((s) => `<div class="sens-row${s.level === current.max_sensitivity ? " current" : ""}"><b>${esc(s.level)}</b><span class="lab">${esc(s.label)}</span><span class="note">${esc(s.note)}</span></div>`).join("");
    const permRows = Object.entries(P.permissionChecklist).map(([key, v]) => {
      const ok = can(current, key);
      return '<span class="check-chip ' + (ok ? "ok" : "") + '"><b>' + esc(v.label) + "</b> " + (ok ? "可用" : "无权限") + "</span>";
    }).join("");
    return `<div class="role-matrix">
      <div>
        <div class="table-wrap"><table class="table compact">
          <thead><tr><th>角色</th><th>关口 / 范围</th><th>典型动作</th><th>当前</th></tr></thead>
          <tbody>${rows}</tbody>
        </table></div>
      </div>
      <div>
        <div class="card-sub" style="margin-bottom:5px;font-weight:700;color:#596579">敏感度分级 S0–S3</div>
        <div class="sens-ladder">${ladder}</div>
        <div class="card-sub" style="margin-top:8px;margin-bottom:4px;font-weight:700;color:#596579">当前身份权限（<span class="mono">${esc(current.subject)}</span>）</div>
        <div class="stage-checks" style="margin-top:0">${permRows}</div>
        <div class="alert-inline info" style="margin-top:7px"><span><b>角色只从 IdP 令牌重建，不信任客户端自报。</b> 审批人必须属于 <span class="mono">approvers.allowed</span> 或角色命中 <span class="mono">approvers.roles</span>，且非请求人本人；不可逆写需 2 名互异审批人；模型与 agent 不得代签。</span></div>
      </div>
    </div>`;
  }

  const MAP_TONE_FILL = { blue: "#5fa8ff", amber: "#ffb057", green: "#55d39b", violet: "#c39bff", chainflow: "#8fc0ff" };
  const MAP_ROUTES = [
    { id: "in-alerting", d: "M152 166 C220 166 260 135 360 135", tone: "blue" },
    { id: "in-cmdb", d: "M946 76 C946 40 910 6 850 6 L470 6 C410 6 396 40 398 84", tone: "green" },
    { id: "chain", d: "M360 135 L842 135", tone: "chainflow" },
    { id: "approval", d: "M502 84 C518 44 560 44 595 84", tone: "amber" },
    { id: "out-alerting", d: "M694 186 C694 224 676 236 636 236 L390 236 C354 236 337 222 334 198", tone: "amber" },
    { id: "out-cmdb", d: "M737 135 C796 135 818 150 866 150 L1026 150 C1038 150 1040 160 1048 166", tone: "green" },
    { id: "rcpt-alerting", d: "M254 266 C254 316 340 310 454 288", tone: "violet" },
    { id: "rcpt-cmdb", d: "M946 266 C946 316 860 310 746 288", tone: "violet" },
    { id: "reconcile", d: "M600 232 C600 214 598 200 597 186", tone: "violet" }
  ];
  const MAP_FRAME_NODES = {
    f0: ["sys-alerting", "tp-alerting-prod-01", "events-funnel", "orchestration"],
    f1: ["events-funnel", "orchestration", "approval"],
    f2: ["approval", "command-receipt", "tp-alerting-prod-01"],
    f3: ["command-receipt", "tp-alerting-prod-01", "receipts-reconcile", "reconcile-unknown"],
    f4: ["command-receipt", "tp-alerting-prod-01", "receipts-reconcile", "reconcile-unknown"],
    f5: ["tp-cmdb-prod-01", "sys-cmdb", "command-receipt", "receipts-reconcile"]
  };
  const MAP_KIND_TONE = { "事件": "info", "审批": "warn", "命令": "accent", "回执": "warn", "接管": "violet" };
  const GATE_TITLE = { policy: "策略与触发", model: "模型档位", budget: "预算", asset: "资产发布" };
  let mapRaf = null;
  let mapFrameStart = 0;

  function fmtDur(sec) {
    const s = Math.max(0, Math.floor(sec));
    const h = Math.floor(s / 3600);
    const m = Math.floor((s % 3600) / 60);
    const r = s % 60;
    if (h > 0) return h + "h " + m + "m";
    if (m > 0) return m + "m " + pad2(r) + "s";
    return r + "s";
  }
  function mapPos(x, y, w, h) {
    return "left:" + (x / 1200 * 100).toFixed(3) + "%;top:" + (y / 560 * 100).toFixed(3) + "%;width:" + (w / 1200 * 100).toFixed(3) + "%;" + (h ? "height:" + (h / 560 * 100).toFixed(3) + "%;" : "");
  }
  function mapNode(o) {
    return '<button type="button" class="map-node ' + o.cls + '" data-node="' + esc(o.node) + '" style="' + mapPos(o.x, o.y, o.w, o.h) + '" ' + o.attrs + ' title="' + esc(o.title) + '">' + o.html + "</button>";
  }
  function mapChainNode(id, num, title, val, unit, l1, l2, x, w) {
    return mapNode({
      cls: "chain",
      node: id,
      x: x,
      y: 84,
      w: w || 86,
      h: 102,
      attrs: 'data-action="goto" data-view="module" data-param="' + id + '"',
      title: title + " · 打开模块",
      html: '<div class="mn-k">' + esc(num) + '</div><div class="mn-title">' + esc(title) + '</div><div class="mn-val">' + esc(val) + "<small>" + esc(unit) + '</small></div><div class="mn-line">' + l1 + '</div><div class="mn-line">' + l2 + "</div>"
    });
  }
  function mapSvg() {
    const defs = Object.entries(MAP_TONE_FILL).map(([tone, fill]) =>
      '<marker id="map-arr-' + tone + '" viewBox="0 0 10 10" refX="8" refY="5" markerWidth="5.5" markerHeight="5.5" orient="auto"><path d="M0 0 L10 5 L0 10 z" fill="' + fill + '"/></marker>'
    ).join("");
    const bases = MAP_ROUTES.map((r) => '<path class="base" d="' + r.d + '"/>').join("");
    const flows = MAP_ROUTES.map((r) => '<path class="flow ' + r.tone + '" data-route="' + r.id + '" d="' + r.d + '"/>').join("");
    const tokens = MAP_ROUTES.map((r) => '<g class="flow-token" data-token="' + r.id + '"><circle r="4.4" fill="' + MAP_TONE_FILL[r.tone] + '"/><text fill="' + MAP_TONE_FILL[r.tone] + '"></text></g>').join("");
    return '<svg class="map-lines" viewBox="0 0 1200 560" aria-hidden="true"><defs>' + defs + "</defs>" + bases + flows + tokens + "</svg>";
  }
  function mapActiveFrame() {
    return P.map.frames[state.mapFrame] || P.map.frames[0];
  }
  function setMapTokenPos(routeId, progress) {
    const flow = document.querySelector('.map-lines path.flow[data-route="' + routeId + '"]');
    const token = document.querySelector('.map-lines .flow-token[data-token="' + routeId + '"]');
    if (!flow || !token) return;
    const len = flow.getTotalLength();
    if (!len) return;
    const pt = flow.getPointAtLength(len * Math.max(0, Math.min(1, progress)));
    token.setAttribute("transform", "translate(" + pt.x.toFixed(1) + " " + pt.y.toFixed(1) + ")");
  }
  function mapStillProgress(routeId) {
    const idx = Math.max(0, MAP_ROUTES.findIndex((r) => r.id === routeId));
    const seq = [0.62, 0.46, 0.72, 0.38, 0.58];
    return seq[idx % seq.length];
  }
  function applyMapFrameDom() {
    const root = document.querySelector("[data-map-screen]");
    if (!root) return;
    const frame = mapActiveFrame();
    const playing = state.mapPlaying && !state.mapStill;
    root.classList.toggle("map-paused", !playing);
    const activeRoutes = new Set(frame.routes || []);
    document.querySelectorAll(".map-lines path.flow").forEach((p) => {
      p.classList.toggle("active", activeRoutes.has(p.dataset.route));
    });
    document.querySelectorAll(".map-lines .flow-token").forEach((t) => {
      const on = activeRoutes.has(t.dataset.token);
      t.classList.toggle("on", on);
      if (on) {
        const label = (frame.tokens && frame.tokens[t.dataset.token]) || t.dataset.token;
        const textEl = t.querySelector("text");
        if (textEl) textEl.textContent = label.length > 18 ? label.slice(0, 16) + "…" : label;
        if (!playing) setMapTokenPos(t.dataset.token, mapStillProgress(t.dataset.token));
        else setMapTokenPos(t.dataset.token, 0.08);
      }
    });
    const label = root.querySelector("[data-map-frame-label]");
    if (label) label.textContent = frame.label;
    const note = root.querySelector("[data-map-note]");
    if (note) note.textContent = frame.note;
    const cnt = root.querySelector("[data-map-frame-count]");
    if (cnt) cnt.textContent = "帧 " + (state.mapFrame + 1) + "/" + P.map.frames.length;
    const live = root.querySelector("[data-map-live]");
    if (live) live.innerHTML = state.mapStill ? "<i></i>模拟实时 · 定帧" : playing ? "<i></i>模拟实时" : "<i></i>已暂停";
    const btn = root.querySelector("[data-map-toggle]");
    if (btn) btn.textContent = playing ? "暂停回放" : "继续回放";
    const activeNodes = new Set(MAP_FRAME_NODES[frame.id] || []);
    document.querySelectorAll(".map-node").forEach((n) => {
      n.classList.toggle("active", activeNodes.has(n.dataset.node));
    });
    document.querySelectorAll(".map-event-table tr[data-event]").forEach((r) => {
      r.classList.toggle("map-row-active", r.dataset.event === frame.row);
    });
    const legendFrame = root.querySelector("[data-map-legend-frame]");
    if (legendFrame) legendFrame.textContent = "回放帧 " + (state.mapFrame + 1) + "/" + P.map.frames.length;
  }
  function stopMapLoop() {
    if (mapRaf) cancelAnimationFrame(mapRaf);
    mapRaf = null;
  }
  function syncMapLoop() {
    stopMapLoop();
    if (state.view !== "map") return;
    mapFrameStart = performance.now();
    applyMapFrameDom();
    if (state.mapStill || !state.mapPlaying) return;
    const step = (now) => {
      if (state.view !== "map" || !document.querySelector("[data-map-screen]")) {
        mapRaf = null;
        return;
      }
      if (state.mapPlaying && !state.mapStill) {
        const tickMs = P.map.tick_ms || 2600;
        if (now - mapFrameStart >= tickMs) {
          mapFrameStart = now;
          state.mapFrame = (state.mapFrame + 1) % P.map.frames.length;
          applyMapFrameDom();
        }
        const frame = mapActiveFrame();
        const routes = frame.routes || [];
        routes.forEach((rid, idx) => {
          const flow = document.querySelector('.map-lines path.flow[data-route="' + rid + '"]');
          if (!flow) return;
          const p = Math.min(1, Math.max(0, ((now - mapFrameStart) / tickMs) * 1.12 - idx * 0.1));
          setMapTokenPos(rid, 0.06 + 0.88 * p);
        });
      }
      mapRaf = requestAnimationFrame(step);
    };
    mapRaf = requestAnimationFrame(step);
  }

  function renderMapEvents() {
    const activeRow = mapActiveFrame().row;
    const rows = P.map.events.map((ev) => `<tr class="clickable${ev.id === activeRow ? " map-row-active" : ""}" data-action="map-event" data-event="${esc(ev.id)}">
      <td class="mono tiny">${esc(fmtClock(ev.time_ms))}</td>
      <td><div class="map-type-cell"><span class="mt-chip">${chip(ev.kind, MAP_KIND_TONE[ev.kind] || "neutral", "sm")}</span><span class="mt-type tiny muted mono" title="${esc(ev.type)}">${esc(ev.type)}</span></div></td>
      <td><span class="map-row-ref">${esc(ev.ref)}</span></td>
      <td><div class="map-route-cell"><span class="from">${esc(ev.from)}</span><span class="arrow"> → </span><span class="to">${esc(ev.to)}</span></div></td>
      <td>${chip(ev.status, ev.tone || "neutral", "sm")}</td>
      <td><button type="button" class="map-row-btn" data-action="map-event" data-event="${esc(ev.id)}">${esc(ev.label)}</button></td>
    </tr>`).join("");
    return `<div class="card map-events-card">
      <div class="map-events-head">
        <div class="card-title">最近事件 · 从哪到哪 <span class="card-sub">按时间倒序 · ${P.map.events.length} 条 · 高亮行 = 当前回放帧 · 点击行或按钮跳转</span></div>
        <div class="map-event-legend">${chip("事件", "info", "sm")}${chip("审批", "warn", "sm")}${chip("命令", "accent", "sm")}${chip("回执", "warn", "sm")}${chip("接管", "violet", "sm")}<span class="tiny muted" data-map-legend-frame>回放帧 ${state.mapFrame + 1}/${P.map.frames.length}</span></div>
      </div>
      <div class="table-wrap"><table class="table compact map-event-table">
        <thead><tr><th style="width:74px">时间</th><th style="width:182px">类型</th><th style="width:132px">对象 ref</th><th>从 → 到</th><th style="width:158px">状态</th><th style="width:86px">跳转</th></tr></thead>
        <tbody>${rows}</tbody>
      </table></div>
    </div>`;
  }

  function renderMap() {
    const ops = P.runtime.ops;
    const tpA = TOUCHPOINT_MAP["tp-alerting-prod-01"];
    const tpC = TOUCHPOINT_MAP["tp-cmdb-prod-01"];
    const dA = derivedA();
    const f = P.runtime.funnel;
    const frame = mapActiveFrame();
    const hp = [
      "实例 " + ops.instance.instance_id,
      "PostgreSQL ok · " + ops.storage.latency_ms + "ms",
      "Redis ok · 租约 " + ops.registry.registered,
      "Temporal ok · " + ops.temporal.open_workflows + " wf",
      "对象存储 ok · " + ops.object_store.manifests_archived + " manifest"
    ].map((label) => '<button type="button" class="map-hpill" data-action="goto" data-view="module" data-param="storage-runtime" title="查看存储与运行时模块"><i></i>' + esc(label) + "</button>").join("");
    const estopChip = state.estops.length
      ? '<span class="map-hpill danger"><i></i>急停生效 ' + state.estops.length + "</span>"
      : '<span class="map-hpill"><i></i>无急停</span>';
    const N = [];
    N.push(mapNode({
      cls: "sys",
      node: "sys-alerting",
      x: 14,
      y: 104,
      w: 138,
      h: 124,
      attrs: 'data-action="goto" data-view="touchpoint" data-param="tp-alerting-prod-01"',
      title: "告警与工单系统 · 进入触点详情",
      html: '<div class="mn-k">SYSTEM · alerting <span class="map-chip ok">在线</span></div>'
        + '<div class="mn-title">告警与工单系统</div>'
        + '<div class="mn-val">' + P.runtime.pipeline.latest_seq.toLocaleString("en-US") + "<small>seq</small></div>"
        + '<div class="mn-line">lag <b>' + tpA.lag_ms + 'ms</b> · queue <b>' + tpA.queue_depth + "/" + tpA.max_unacked_queue + "</b></div>"
        + '<div class="mn-line">credit <b>' + tpA.credits_remaining + "/" + tpA.credit_window + "</b> · 重连 <b>" + tpA.reconnect_count + "</b></div>"
    }));
    N.push(mapNode({
      cls: "tp",
      node: "tp-alerting-prod-01",
      x: 174,
      y: 76,
      w: 160,
      h: 190,
      attrs: 'data-action="goto" data-view="touchpoint" data-param="tp-alerting-prod-01"',
      title: "tp-alerting-prod-01 · 触点详情",
      html: '<div class="mn-k">TOUCHPOINT · 触点 <span class="map-chip ok">' + esc(tpA.state) + "</span></div>"
        + '<div class="mn-title">' + esc(tpA.name) + "</div>"
        + '<div class="mn-line mono">' + esc(tpA.touchpoint_id) + "</div>"
        + '<div class="mn-val">' + tpA.credits_remaining + "/" + tpA.credit_window + "<small>credit</small></div>"
        + '<div class="mn-line">心跳 <b>' + esc(fmtClock(tpA.last_heartbeat_ms, true).slice(0, 10)) + "</b> · lag <b>" + tpA.lag_ms + "ms</b></div>"
        + '<div class="mn-line">队列 <b>' + tpA.queue_depth + "/" + tpA.max_unacked_queue + "</b> · 重连 <b>" + tpA.reconnect_count + "</b></div>"
        + '<div class="mn-line">租约 <b>' + esc(tpA.lease.driver) + "</b> 余 <b>" + (tpA.lease.remaining_ms / 1000).toFixed(1) + "s</b></div>"
        + '<div class="mn-line">conn <b>' + esc(tpA.connection_id) + "</b></div>"
        + '<div class="mn-chips"><span class="map-chip ok">tp.v1</span><span class="map-chip">pep.v1</span><span class="map-chip info">' + tpA.tools.length + ' tools</span><span class="map-chip violet">' + tpA.skills.length + " skill</span></div>"
    }));
    N.push('<div class="map-frame" style="' + mapPos(348, 12, 504, 488) + '"><div class="map-frame-head"><div class="map-frame-title">星核 CORE <small>core-1 · 星核运行时</small></div><div class="map-frame-sub">实例 ' + esc(ops.instance.instance_id) + " · uptime " + esc(fmtDur(ops.instance.uptime_s)) + "</div></div></div>");
    N.push(mapChainNode("events-funnel", "01 · 事件", "事件与漏斗", P.runtime.pipeline.latest_seq.toLocaleString("en-US"), "seq", "L1 <b>" + f.l1_passed + "</b>/" + f.l1_entered, "积压 <b>" + P.runtime.pipeline.consumer_backlog + "</b> · 4 消费", 360));
    N.push(mapChainNode("orchestration", "02 · 编排", "任务与编排", String(P.runtime.tasks.in_flight), "在途", "运行 <b>2</b> · 待批 <b>1</b>", "预算暂停 <b>1</b>", 457));
    const apVal = dA.status === "approved" ? "2/2" : dA.status === "rejected" ? "拒绝" : "1/2";
    const apUnit = dA.status === "approved" ? "已满" : dA.status === "rejected" ? "已拒" : "待批";
    const apL2 = dA.status === "approved" ? "可下发" : dA.status === "rejected" ? "将终止" : "剩 <b>" + fmtCountdown(remainSec(A_EXPIRES)) + "</b>";
    N.push(mapChainNode("approval", "03 · 审批", "审批", apVal, apUnit, "apr-4c81…", apL2, 554));
    N.push(mapChainNode("command-receipt", "04 · 命令回执", "命令与回执", "5/5", "验签", "回执 <b>" + P.receipts.length + "</b> · 失败 <b>1</b>", "幂等命中 <b>1</b>", 651));
    N.push(mapChainNode("reconcile-unknown", "05 · 对账", "对账 unknown", state.bReleased ? "—" : "1", state.bReleased ? "已交还" : "对账中", state.bReleased ? "自动对账恢复" : "剩 <b>23s</b> · 上限 30s", "unknown <b>0</b> 待处置", 748, 94));
    N.push(mapNode({
      cls: "wide",
      node: "receipts-reconcile",
      x: 454,
      y: 232,
      w: 292,
      h: 94,
      attrs: 'data-action="goto" data-view="module" data-param="reconcile-unknown"',
      title: "回执与对账 · 打开对账与 unknown 模块",
      html: '<div class="mn-k">回执与对账 <span class="map-chip ok">验签 5/5</span><span class="map-chip warn">' + (state.bReleased ? "已交还" : "对账中 1") + "</span></div>"
        + '<div class="mn-line">回执 <b>' + P.receipts.length + "</b> · 失败 <b>1</b> · 对账中 <b>" + (state.bReleased ? 0 : 1) + "</b>" + (state.bReleased ? "（已交还）" : "（剩 23s）") + "</div>"
        + '<div class="mn-line">unknown 待处置 <b>0</b> · 已处置 <b>1</b> · 幂等命中 <b>1</b></div>'
        + '<div class="mn-line">补偿 <b>未触发</b> · 哈希链 <b>' + P.audit.chain.count + "/" + P.audit.chain.count + "</b> · 接管 <b>" + (state.bReleased ? 0 : 1) + "</b></div>"
    }));
    N.push(mapNode({
      cls: "sat",
      node: "situation-memory",
      x: 364,
      y: 356,
      w: 152,
      h: 90,
      attrs: 'data-action="goto" data-view="module" data-param="situation-memory"',
      title: "态势与记忆 · 打开模块",
      html: '<div class="mn-k">SITUATION · 态势 <span class="map-chip ok">rev ' + P.situation.revision + '</span></div><div class="mn-title">态势与记忆</div><div class="mn-line">系统 <b>' + P.situation.systems.length + "</b> · 实体 <b>" + P.situation.entities.length + "</b> · 异常 <b>" + P.situation.anomalies.length + "</b></div>"
        + '<div class="mn-line">依赖 <b>' + P.situation.edges.length + "</b> · 记忆 <b>" + P.memories.length + "</b> · S2 裁剪</div>"
    }));
    N.push(mapNode({
      cls: "sat",
      node: "storage-runtime",
      x: 528,
      y: 356,
      w: 152,
      h: 90,
      attrs: 'data-action="goto" data-view="module" data-param="storage-runtime"',
      title: "存储与注册表 · 打开模块",
      html: '<div class="mn-k">STORAGE · 存储 <span class="map-chip ok">ok</span></div><div class="mn-title">存储与注册表</div>'
        + '<div class="mn-line">PG <b>' + ops.storage.buckets + "</b> 桶 · <b>" + ops.storage.latency_ms + "ms</b> · 投影 " + ops.storage.projection_lag_ms + "ms</div>"
        + '<div class="mn-line">Redis 租约 <b>' + ops.registry.registered + "</b> · Temporal <b>" + ops.temporal.open_workflows + "</b> wf</div>"
    }));
    N.push(mapNode({
      cls: "sat",
      node: "audit-evidence",
      x: 692,
      y: 356,
      w: 144,
      h: 90,
      attrs: 'data-action="goto" data-view="module" data-param="audit-evidence"',
      title: "审计与证据 · 打开模块",
      html: '<div class="mn-k">AUDIT · 审计 <span class="map-chip ok">valid</span></div><div class="mn-title">审计与证据</div>'
        + '<div class="mn-line">哈希链 <b>' + P.audit.chain.count + "/" + P.audit.chain.count + "</b> · 断裂 <b>" + P.audit.chain.broken_seq + "</b></div>"
        + '<div class="mn-line">回执 <b>' + P.receipts.length + "</b> · unknown 待处置 <b>0</b></div>"
    }));
    N.push(mapNode({
      cls: "tp",
      node: "tp-cmdb-prod-01",
      x: 866,
      y: 76,
      w: 160,
      h: 190,
      attrs: 'data-action="goto" data-view="touchpoint" data-param="tp-cmdb-prod-01"',
      title: "tp-cmdb-prod-01 · 触点详情",
      html: '<div class="mn-k">TOUCHPOINT · 触点 <span class="map-chip ok">' + esc(tpC.state) + "</span></div>"
        + '<div class="mn-title">' + esc(tpC.name) + "</div>"
        + '<div class="mn-line mono">' + esc(tpC.touchpoint_id) + "</div>"
        + '<div class="mn-val">' + tpC.credits_remaining + "/" + tpC.credit_window + "<small>credit</small></div>"
        + '<div class="mn-line">心跳 <b>' + esc(fmtClock(tpC.last_heartbeat_ms, true).slice(0, 10)) + "</b> · lag <b>" + tpC.lag_ms + "ms</b></div>"
        + '<div class="mn-line">队列 <b>' + tpC.queue_depth + "/" + tpC.max_unacked_queue + "</b> · 重连 <b>" + tpC.reconnect_count + "</b></div>"
        + '<div class="mn-line">租约 <b>' + esc(tpC.lease.driver) + "</b> 余 <b>" + (tpC.lease.remaining_ms / 1000).toFixed(1) + "s</b></div>"
        + '<div class="mn-line">conn <b>' + esc(tpC.connection_id) + "</b></div>"
        + '<div class="mn-chips"><span class="map-chip ok">tp.v1</span><span class="map-chip">pep.v1</span><span class="map-chip info">' + tpC.tools.length + ' tools</span><span class="map-chip violet">' + tpC.skills.length + " skill</span></div>"
    }));
    N.push(mapNode({
      cls: "sys",
      node: "sys-cmdb",
      x: 1048,
      y: 104,
      w: 138,
      h: 124,
      attrs: 'data-action="goto" data-view="touchpoint" data-param="tp-cmdb-prod-01"',
      title: "配置管理 CMDB · 进入触点详情",
      html: '<div class="mn-k">SYSTEM · cmdb <span class="map-chip ok">在线</span></div>'
        + '<div class="mn-title">配置管理 CMDB</div>'
        + '<div class="mn-val">' + P.runtime.pipeline.acked_cursors.cmdb + "<small>seq</small></div>"
        + '<div class="mn-line">lag <b>' + tpC.lag_ms + 'ms</b> · queue <b>' + tpC.queue_depth + "/" + tpC.max_unacked_queue + "</b></div>"
        + '<div class="mn-line">credit <b>' + tpC.credits_remaining + "/" + tpC.credit_window + "</b> · 重连 <b>" + tpC.reconnect_count + "</b></div>"
    }));
    return `<div class="map-screen${state.mapPlaying && !state.mapStill ? "" : " map-paused"}" data-map-screen>
      <div class="map-hud">
        <div class="map-hud-left">
          <span class="map-kicker">L1 · 总图大屏</span>
          <span class="map-title">运行时事件流 · 从哪到哪</span>
          <span class="map-live" data-map-live><i></i>模拟实时</span>
          <span class="map-frame-info" data-map-frame-count>帧 ${state.mapFrame + 1}/${P.map.frames.length}</span>
        </div>
        <div class="map-hud-right">
          ${hp}${estopChip}
          <button type="button" class="map-hbtn" data-action="map-toggle" data-map-toggle>暂停回放</button>
        </div>
      </div>
      <div class="map-frame-info" style="margin:-1px 0 5px">当前帧：<b data-map-frame-label>${esc(frame.label)}</b> · <span data-map-note>${esc(frame.note)}</span></div>
      <div class="map-scroll"><div class="map-stage">
        ${mapSvg()}
        ${N.join("")}
        <div class="map-legend">
          <div class="lg-items">
            <span class="lg"><i class="blue"></i>事件 / 链路</span>
            <span class="lg"><i class="amber"></i>审批 / 命令下行</span>
            <span class="lg"><i class="green"></i>只读查询</span>
            <span class="lg"><i class="violet"></i>回执 / 对账</span>
            <span class="lg">点击节点进入细节 · 帧切换高亮当前路径</span>
          </div>
          <span class="mono">snapshot ${esc(P.meta.snapshot_label)}</span>
        </div>
      </div></div>
    </div>
    ${renderMapEvents()}`;
  }

  function tpSim(id) {
    return state.tpOps[id] || { drained: false, revoked: false };
  }
  function actionRow(title, desc, role, btnHtml, extra) {
    return '<div class="tp-action"><div><div class="t">' + title + '</div><div class="d">' + esc(desc) + '</div><span class="role">' + esc(role) + "</span></div>" + btnHtml + (extra || "") + "</div>";
  }
  function renderTouchpoint() {
    const tp = TOUCHPOINT_MAP[state.param] || TOUCHPOINT_MAP["tp-alerting-prod-01"];
    const id = tp.touchpoint_id;
    const sim = tpSim(id);
    const act = actor();
    const opsOk = can(act, "ops");
    const estopOk = can(act, "estop_local");
    const certRevoked = Boolean(sim.revoked || tp.certificate.revoked);
    const effLabel = certRevoked ? "证书已吊销" : sim.drained ? "已下线 drain" : tp.state;
    const effTone = certRevoked ? "danger" : sim.drained ? "warn" : "ok";
    const upSec = Math.max(0, Math.floor((NOW - tp.connected_since_ms) / 1000));
    const facts = [
      { k: "状态", v: effLabel, s: tp.protocol_version + " · 注册 " + fmtTime(tp.registered_at_ms).slice(5, 16), cls: effTone },
      { k: "心跳 / lag", v: tp.lag_ms + " ms", s: "最近心跳 " + fmtClock(tp.last_heartbeat_ms, true).slice(0, 12) + " · 超时 " + tp.heartbeat_timeout_ms + "ms", cls: tp.lag_ms > 200 ? "warn" : "" },
      { k: "队列", v: tp.queue_depth + " / " + tp.max_unacked_queue, s: "queue_depth · 上限 " + tp.max_unacked_queue, cls: "" },
      { k: "credit", v: tp.credits_remaining + " / " + tp.credit_window, s: "window " + tp.credit_window + " · 低水位 4", cls: "ok" },
      { k: "连接时长", v: fmtDur(upSec), s: "自 " + fmtClock(tp.connected_since_ms) + " · 重连 " + tp.reconnect_count + " 次", cls: "" },
      { k: "清单 / 工具", v: tp.tools.length + " tools", s: tp.skills.length + " skill · manifest " + shortHash(tp.manifest_version, 8), cls: "" }
    ].map((x) => '<div class="fact ' + x.cls + '"><div class="k">' + esc(x.k) + '</div><div class="v">' + esc(x.v) + '</div><div class="s">' + esc(x.s) + "</div></div>").join("");
    const head = `<div class="view-head">
      <div>
        <div class="eyebrow">第二层 · 触点详情 · <span class="mono">${esc(id)}</span></div>
        <h1 class="view-title">${esc(tp.name)} · ${esc(tp.system_name)}</h1>
        <div class="view-sub">${esc(tp.system_id)} · ${esc(tp.owner_dept)} / ${esc(tp.owner_name)} · scope ${esc(tp.scope)} · 清单工具与 PEP 由触点执行，星核只做审批与命令下发</div>
      </div>
      <div class="view-tags">${chip(effLabel, effTone)}${chip("tp.v1 mTLS", "outline")}<button type="button" class="btn sm" data-action="goto" data-view="map">← 返回总图</button></div>
    </div>`;
    const bars = Array.from({ length: tp.credit_window }, (_, i) => '<i class="' + (i < tp.credits_remaining ? "on" : "") + '"></i>').join("");
    const certState = certRevoked ? chip("已吊销（原型模拟）", "danger", "sm") : chip("未吊销 · 有效", "ok", "sm");
    const identity = `<div class="card">
      <div class="card-head"><div class="card-title">身份、连接与租约 <span class="card-sub">Identity · Connection · Lease · Certificate</span></div><div class="row">${chip("conn " + shortHex(tp.connection_id.replace("conn-", ""), 8), "info", "sm")}${certState}</div></div>
      <div class="kv-grid c3">
        <div class="kv" style="grid-column:span 2"><div class="k">系统标识 spiffe</div><div class="v mono">${esc(tp.identity)}</div></div>
        <div class="kv"><div class="k">归属 / scope</div><div class="v">${esc(tp.owner_dept)} · ${esc(tp.owner_name)} · ${esc(tp.scope)}</div></div>
        <div class="kv"><div class="k">instance_id / connection_id</div><div class="v mono">${esc(tp.instance_id)} · ${esc(tp.connection_id)}</div></div>
        <div class="kv"><div class="k">注册 / 连接始于</div><div class="v mono">${esc(fmtTime(tp.registered_at_ms))} · ${esc(fmtClock(tp.connected_since_ms))}</div></div>
        <div class="kv"><div class="k">重连次数 / 上次重连</div><div class="v mono">${tp.reconnect_count} · ${esc(tp.last_reconnect_ms ? fmtClock(tp.last_reconnect_ms) : "—")}</div></div>
        <div class="kv"><div class="k">租约 key</div><div class="v mono">${esc(tp.lease.key)}</div></div>
        <div class="kv"><div class="k">租约 driver / ttl / 余量</div><div class="v mono">${esc(tp.lease.driver)} · ${tp.lease.ttl_ms}ms · 余 ${tp.lease.remaining_ms}ms</div></div>
        <div class="kv"><div class="k">租约 owner</div><div class="v mono">${esc(tp.lease.owner)}</div></div>
        <div class="kv"><div class="k">证书 serial / 到期</div><div class="v mono">${esc(tp.certificate.serial)} · ${esc(fmtTime(tp.certificate.expires_at_ms))}</div></div>
        <div class="kv"><div class="k">心跳 interval / timeout</div><div class="v mono">${tp.heartbeat_interval_ms}ms / ${tp.heartbeat_timeout_ms}ms</div></div>
        <div class="kv"><div class="k">最近心跳</div><div class="v mono">${esc(fmtClock(tp.last_heartbeat_ms, true))}</div></div>
        <div class="kv" style="grid-column:span 2"><div class="k">MCP server</div><div class="v mono">${esc(tp.mcp.name)} · ${esc(tp.mcp.url)} · timeout ${tp.mcp.timeout_ms}ms</div></div>
        <div class="kv"><div class="k">协议 / PEP 策略</div><div class="v mono">${esc(tp.protocol_version)} · ${esc(tp.pep_policy_version)}</div></div>
      </div>
      <div class="row" style="margin-top:8px;gap:8px;align-items:center"><span class="tiny muted">credit 窗口 ${tp.credit_window} · 剩余 ${tp.credits_remaining}</span><div class="credit-bar wide" style="flex:1;margin-top:0">${bars}</div><span class="tiny mono muted">${tp.credits_remaining}/${tp.credit_window}</span></div>
    </div>`;
    const toolRows = tp.tools.map((t) => {
      const seTone = t.side_effect === "IRREVERSIBLE_WRITE" ? "danger" : t.side_effect === "REVERSIBLE_WRITE" ? "info" : "neutral";
      return `<tr>
        <td><div class="mono" style="font-weight:650">${esc(t.name)}</div><div class="tiny muted">${esc(t.desc)}</div></td>
        <td>${chip(t.side_effect, seTone, "sm")}${t.rollback && t.rollback !== "none" ? '<div class="tiny muted" style="margin-top:2px">rollback ' + esc(t.rollback) + "</div>" : ""}</td>
        <td class="mono tiny">${esc(t.compensation_tool || "—")}</td>
        <td>${chip(t.sensitivity, "outline", "sm")}</td>
        <td>${t.idempotent ? chip("幂等", "ok", "sm") : chip("非幂等", "warn", "sm")}</td>
        <td class="mono tiny">${esc(t.permission)}</td>
      </tr>`;
    }).join("");
    const skillCards = tp.skills.map((s) => `<div class="skill-card">
      <div class="skill-head"><span class="skill-name">${esc(s.skill_id)}@${esc(s.version)} · ${esc(s.name)}</span><span class="row">${chip("签名 " + s.signature_status, "ok", "sm")}${chip(s.sensitivity, "outline", "sm")}</span></div>
      <div class="skill-ref">${esc(s.skill_ref)}</div>
      <div class="kv-grid c2" style="margin-top:5px">
        <div class="kv"><div class="k">digest</div><div class="v mono" style="font-size:9px">${esc(s.digest)}</div></div>
        <div class="kv"><div class="k">历史版本</div><div class="v mono">${esc((s.history_versions || []).join(", "))}</div></div>
        <div class="kv"><div class="k">bound_mcp_server / system</div><div class="v mono">${esc(s.bound_mcp_server)} · ${esc(s.system)}</div></div>
        <div class="kv"><div class="k">permissions</div><div class="v mono">${esc((s.permissions || []).join(", "))}</div></div>
      </div>
      <div class="chip-row"><span class="tiny muted">bound_tools</span>${s.bound_tools.map((b) => '<span class="chip neutral sm mono">' + esc(b) + "</span>").join("")}</div>
      <div class="tiny muted" style="margin-top:4px">${esc(s.stored_at || "")}</div>
    </div>`).join("");
    const capCard = `<div class="card">
      <div class="card-head"><div class="card-title">能力 Manifest <span class="card-sub">工具 · 副作用 · 回滚 / 补偿 · 幂等 · Skill 引用</span></div><div class="row">${chip("manifest " + shortHash(tp.manifest_version, 10), "outline", "sm")}${chip("签名 " + tp.manifest_signature, "ok", "sm")}</div></div>
      <div class="kv-grid c2">
        <div class="kv"><div class="k">manifest_version</div><div class="v mono">${esc(tp.manifest_version)}</div></div>
        <div class="kv"><div class="k">registered_at / warnings</div><div class="v mono">${esc(fmtTime(tp.manifest_registered_at_ms))} · ${tp.manifest_warnings.length ? esc(tp.manifest_warnings.join("; ")) : "无告警"}</div></div>
      </div>
      <div class="section-title" style="margin-top:8px">工具表（${tp.tools.length}）</div>
      <div class="table-wrap"><table class="table compact">
        <thead><tr><th>工具 / 说明</th><th>side_effect / rollback</th><th>compensation</th><th>敏感度</th><th>幂等</th><th>权限</th></tr></thead>
        <tbody>${toolRows}</tbody>
      </table></div>
      <div class="section-title" style="margin-top:9px">Skill（${tp.skills.length}）· 正文留触点私有存储</div>
      ${skillCards}
    </div>`;
    const kindMeta = {
      receipt: ["回执", "info"],
      pep: ["PEP", "violet"],
      command: ["命令", "accent"],
      event: ["事件", "neutral"],
      query: ["查询", "neutral"]
    };
    const actRows = tp.recent_activity.map((a) => {
      const km = kindMeta[a.kind] || [a.kind, "neutral"];
      const sc = a.scenario && SCENARIOS.includes(a.scenario) ? a.scenario : "";
      const link = sc
        ? '<button type="button" class="map-row-btn" data-action="open-todo" data-scenario="' + sc + '">简报</button><button type="button" class="map-row-btn" data-action="open-timeline" data-scenario="' + sc + '">时间线</button>'
        : (a.task_id ? '<span class="tiny muted mono">' + esc(shortHex(a.task_id.replace("task-", ""), 8)) + "…</span>" : '<span class="tiny muted">—</span>');
      return `<div class="activity-row wide">
        <span class="activity-time">${esc(fmtClock(a.at_ms, true).slice(0, 12))}</span>
        ${chip(km[0], km[1], "sm")}
        <span class="activity-text"><b class="mono" style="font-size:9px">${esc(a.ref)}</b> · ${esc(a.title)}</span>
        <span class="activity-result">${chip(a.result, a.tone || "neutral", "sm")}</span>
        <span class="tiny muted">${esc(a.idem)}</span>
        <span class="row" style="gap:3px;justify-content:flex-end">${link}</span>
      </div>`;
    }).join("");
    const activityCard = `<div class="card">
      <div class="card-head"><div class="card-title">最近活动 <span class="card-sub">回执 / 命令 / PEP 复核 · 按时间倒序</span></div><span class="card-sub">${tp.recent_activity.length} 条</span></div>
      <div class="activity-list">${actRows}</div>
    </div>`;
    const estopBtn = '<button type="button" class="btn sm danger-outline" data-action="tp-estop" data-tp="' + esc(id) + '"' + (estopOk ? "" : " disabled") + ">急停该触点</button>";
    const drainBtn = '<button type="button" class="btn sm" data-action="tp-op" data-op="drain" data-tp="' + esc(id) + '"' + (opsOk && !sim.drained ? "" : " disabled") + ">" + (sim.drained ? "已下线" : "下线 drain") + "</button>";
    const revokeBtn = '<button type="button" class="btn sm danger-outline" data-action="tp-op" data-op="revoke" data-tp="' + esc(id) + '"' + (opsOk && !certRevoked ? "" : " disabled") + ">" + (certRevoked ? "已吊销" : "吊销证书") + "</button>";
    const regBtn = '<button type="button" class="btn sm" data-action="tp-op" data-op="reregister" data-tp="' + esc(id) + '"' + (opsOk && (sim.drained || sim.revoked) ? "" : " disabled") + ">重新注册</button>";
    const actionCard = `<div class="card">
      <div class="card-head"><div class="card-title">可执行动作 <span class="card-sub">原型模拟 · 角色门对齐 /api/control</span></div>${chip(act.subject + " · " + act.roles.join("/"), "outline", "sm")}</div>
      <div class="tp-actions">
        ${actionRow("急停该触点", "写入 touchpoint 范围急停：取消在途任务与未决审批，阻断新触发；需显式解除。", "需要 estop_local（oncall / security_oncall / domain_owner）", estopBtn)}
        ${actionRow("下线 drain" + (sim.drained ? "（已下线 · 原型模拟）" : ""), "停止向该触点派发新命令并释放 relay 租约；在途命令等待回执或对账。", "需要 ops（platform_ops / oncall）", drainBtn)}
        ${actionRow("吊销证书" + (certRevoked ? "（已吊销 · 原型模拟）" : ""), "加入 PEM 撤销列表，mTLS 连接立即失效；恢复需重新注册并签发新证书。", "需要 ops（platform_ops / oncall）", revokeBtn)}
        ${actionRow("重新注册", "清除原型模拟的下线 / 吊销标记，按 manifest 与签名重新建立租约与心跳。", "需要 ops（platform_ops / oncall）", regBtn)}
      </div>
      <div class="tiny muted" style="margin-top:6px;line-height:1.45">模拟动作只修改本页内存状态与顶部提示，不调用真实系统；服务端对 drain / revoke 校验 Ops 角色并写审计。</div>
    </div>`;
    const srcLines = tp.sources.map((s) => '<div class="code-line">' + esc(s.source + " · " + s.kind + " · " + s.url + " · schema " + s.schema_id + "@" + s.schema_version + " · " + s.sensitivity_default + " · quota " + s.quota_per_min + "/min") + "</div>").join("");
    const paramsCard = `<div class="card">
      <div class="card-head"><div class="card-title">运行参数 <span class="card-sub">PEP · 命令窗口 · 心跳 · 队列</span></div></div>
      <div class="kv-grid c2">
        <div class="kv"><div class="k">pep_policy_version</div><div class="v mono">${esc(tp.pep_policy_version)}</div></div>
        <div class="kv"><div class="k">approval_ttl_ms</div><div class="v mono">${tp.approval_ttl_ms} · ${tp.approval_ttl_ms / 1000}s</div></div>
        <div class="kv"><div class="k">command_seq_window</div><div class="v mono">${tp.command_seq_window}</div></div>
        <div class="kv"><div class="k">event_log_max_events</div><div class="v mono">${tp.event_log_max_events}</div></div>
        <div class="kv"><div class="k">heartbeat</div><div class="v mono">${tp.heartbeat_interval_ms} / ${tp.heartbeat_timeout_ms} ms</div></div>
        <div class="kv"><div class="k">max_unacked_queue</div><div class="v mono">${tp.max_unacked_queue}</div></div>
        <div class="kv"><div class="k">mcp timeout</div><div class="v mono">${tp.mcp.timeout_ms} ms</div></div>
        <div class="kv"><div class="k">scope</div><div class="v mono">${esc(tp.scope)}</div></div>
      </div>
      <div class="section-title" style="margin-top:8px">事件源（${tp.sources.length}）</div>
      <div class="code-list">${srcLines}</div>
    </div>`;
    const relRows = tp.related_tasks.map((tid) => {
      const t = TASK_MAP[tid];
      const sc = t && t.scenario ? t.scenario : "";
      return `<div class="activity-row" style="grid-template-columns:minmax(0,1fr) auto auto">
        <span><b class="mono" style="font-size:9px">${esc(tid)}</b>${t ? '<div class="tiny muted">' + esc(t.summary || t.status_label) + "</div>" : ""}</span>
        ${t ? chip(t.status_label, statusTone(t.status), "sm") : chip("历史", "neutral", "sm")}
        <span class="row" style="gap:3px;justify-content:flex-end">${sc ? '<button type="button" class="map-row-btn" data-action="open-todo" data-scenario="' + sc + '">简报</button><button type="button" class="map-row-btn" data-action="open-timeline" data-scenario="' + sc + '">时间线</button>' : ""}</span>
      </div>`;
    }).join("");
    const relatedCard = `<div class="card">
      <div class="card-head"><div class="card-title">关联任务与证据 <span class="card-sub">task_id · audit</span></div><span class="card-sub">${tp.related_tasks.length} 个任务</span></div>
      <div class="activity-list">${relRows}</div>
      <div class="row wrap" style="margin-top:7px"><button type="button" class="btn sm" data-action="goto" data-view="module" data-param="audit-evidence" data-scenario="b">审计与证据 →</button><button type="button" class="btn sm" data-action="goto" data-view="module" data-param="storage-runtime">存储与运行时 →</button></div>
    </div>`;
    return `${head}
    <div class="fact-grid">${facts}</div>
    <div class="grid cols-12">
      <div class="stack span-8">
        ${identity}
        ${capCard}
        ${activityCard}
      </div>
      <div class="stack span-4">
        ${actionCard}
        ${paramsCard}
        ${relatedCard}
      </div>
    </div>`;
  }

  function linkScenario(l, fallback) {
    const m = /（([ABC])）|\(([ABC])\)/.exec(l.label || "");
    if (m) return (m[1] || m[2]).toLowerCase();
    if (l.view === "todo" || l.view === "timeline") return "a";
    return fallback;
  }
  function moduleHead(m) {
    return `<div class="view-head">
      <div>
        <div class="eyebrow">第二层 · 星核模块</div>
        <h1 class="view-title">${esc(m.name)}</h1>
        <div class="view-sub">${esc(m.tagline)}</div>
      </div>
      <div class="view-tags">${m.mod_refs.map((r) => chip(r, "outline", "sm")).join("")}${chip(m.status.label, m.status.tone)}<button type="button" class="btn sm" data-action="goto" data-view="map">← 返回总图</button></div>
    </div>`;
  }
  function moduleFacts(m) {
    return '<div class="fact-grid">' + m.metrics.map((x) => '<div class="fact"><div class="k">' + esc(x.k) + '</div><div class="v">' + esc(x.v) + '</div><div class="s">' + esc(x.s) + "</div></div>").join("") + "</div>";
  }
  function moduleRespCard(m, span) {
    return `<div class="card ${span}">
      <div class="card-head"><div class="card-title">职责与边界 <span class="card-sub">${esc(m.mod_refs.join(" · "))}</span></div>${chip(m.status.label, m.status.tone, "sm")}</div>
      <ul class="mod-resp">${m.responsibility.map((r) => "<li>" + esc(r) + "</li>").join("")}</ul>
      <div class="mod-boundary"><b>边界：</b>${esc(m.boundary)}</div>
      <div class="section-title" style="margin-top:8px">代码位置</div>
      <div class="code-list">${m.code.map((c) => '<div class="code-line">' + esc(c) + "</div>").join("")}</div>
      <div class="chip-row"><span class="tiny muted">契约</span>${m.contracts.map((c) => chip(c, "neutral", "sm")).join("")}</div>
    </div>`;
  }
  function moduleConfigCard(m, span) {
    return `<div class="card ${span}">
      <div class="card-head"><div class="card-title">配置摘要 <span class="card-sub">来自 core.json / 运行时快照</span></div><span class="card-sub">只读</span></div>
      <div class="kv-grid c1">${m.config.map(([k, v]) => '<div class="kv"><div class="k">' + esc(k) + '</div><div class="v mono">' + esc(v) + "</div></div>").join("")}</div>
      <div class="tiny muted" style="margin-top:7px;line-height:1.45">${esc(m.config_note)}</div>
    </div>`;
  }
  function moduleActivityCard(m, span) {
    const rows = m.activity.map((a) => {
      const sc = a.scenario || scenarioForAudit(a.audit_id) || state.scenario;
      const link = a.audit_id ? '<button type="button" class="anchor-link" data-action="open-audit-link" data-audit="' + esc(a.audit_id) + '" data-scenario="' + esc(sc) + '" title="打开证据详情">' + esc(a.audit_id) + "</button>" : '<span class="tiny muted">—</span>';
      return '<div class="activity-row"><span class="activity-time">' + esc(fmtClock(a.at_ms, true).slice(0, 12)) + '</span>' + chip(a.type, a.type === "event" ? "neutral" : a.type === "intent" ? "accent" : a.type === "admin" ? "violet" : "info", "sm") + '<span class="activity-text">' + esc(a.text) + "</span>" + link + "</div>";
    }).join("");
    return `<div class="card ${span}">
      <div class="card-head"><div class="card-title">最近活动 <span class="card-sub">审计锚点可点开证据详情</span></div><span class="card-sub">${m.activity.length} 条</span></div>
      <div class="activity-list">${rows}</div>
    </div>`;
  }
  function moduleRelatedCard(m, span) {
    const rel = m.related.map((r) => {
      const t = TASK_MAP[r.task_id];
      return `<div class="activity-row" style="grid-template-columns:minmax(0,1fr) auto auto">
        <span><b class="mono" style="font-size:9px">${esc(r.task_id)}</b><div class="tiny muted">${esc(r.note)}</div></span>
        ${chip(r.status, r.status === "待审批" ? "warn" : r.status === "失败" ? "danger" : "info", "sm")}
        <span class="row" style="gap:3px;justify-content:flex-end">${r.scenario ? '<button type="button" class="map-row-btn" data-action="open-todo" data-scenario="' + r.scenario + '">简报</button><button type="button" class="map-row-btn" data-action="open-timeline" data-scenario="' + r.scenario + '">时间线</button>' : (t ? "" : "")}</span>
      </div>`;
    }).join("");
    const evi = m.evidence.map((e) => {
      const sc = scenarioForAudit(e.audit_id) || state.scenario;
      return '<div><button type="button" class="anchor-link" data-action="open-audit-link" data-audit="' + esc(e.audit_id) + '" data-scenario="' + esc(sc) + '">' + esc(e.audit_id) + '</button> <span class="tiny muted">' + esc(e.label) + "</span></div>";
    }).join("");
    const links = m.links.map((l) => '<button type="button" class="btn sm" data-action="goto" data-view="' + esc(l.view) + '" data-param="' + esc(l.param || "") + '" data-focus="' + esc(l.focus || "") + '"' + (l.view === "map" ? "" : ' data-scenario="' + esc(linkScenario(l, state.scenario)) + '"') + ">" + esc(l.label) + " →</button>").join("");
    return `<div class="card ${span}">
      <div class="card-head"><div class="card-title">关联任务与证据 <span class="card-sub">task_id · audit_id</span></div></div>
      <div class="activity-list">${rel || '<div class="tiny muted">无关联任务</div>'}</div>
      <div class="section-title" style="margin-top:8px">审计锚点</div>
      <div class="tiny" style="line-height:1.9">${evi || '<span class="muted">—</span>'}</div>
      <div class="row wrap" style="margin-top:7px">${links}</div>
    </div>`;
  }
  function renderModule() {
    const m = MODULE_MAP[state.param] || MODULE_MAP["events-funnel"];
    if (m.special === "situation") return renderSituationModule(m);
    if (m.special === "audit") return renderAuditModule(m);
    return `${moduleHead(m)}
    ${moduleFacts(m)}
    <div class="grid cols-12">
      ${moduleRespCard(m, "span-7")}
      ${moduleConfigCard(m, "span-5")}
      ${moduleActivityCard(m, "span-7")}
      ${moduleRelatedCard(m, "span-5")}
    </div>`;
  }
  function renderSituationModule(m) {
    const act = actor();
    const deptOk = P.situation.systems.some((s) => s.dept_id === act.dept_id);
    const tags = deptOk ? chip(act.subject + " · " + act.dept_id + " · 上限 " + act.max_sensitivity, "outline", "sm") : "";
    return `<div class="view-head">
      <div>
        <div class="eyebrow">第二层 · 星核模块</div>
        <h1 class="view-title">${esc(m.name)}</h1>
        <div class="view-sub">${esc(m.tagline)} · 当前身份 ${esc(act.subject)}（${esc(act.dept_id)}，上限 ${esc(act.max_sensitivity)}）</div>
      </div>
      <div class="view-tags">${m.mod_refs.map((r) => chip(r, "outline", "sm")).join("")}${tags}${chip(m.status.label, m.status.tone)}<button type="button" class="btn sm" data-action="goto" data-view="map">← 返回总图</button></div>
    </div>
    ${deptOk ? moduleFacts(m) : ""}
    ${renderSituationBody()}
    <div class="grid cols-12" style="margin-top:11px">
      ${moduleRespCard(m, "span-7")}
      <div class="card span-5">
        <div class="card-head"><div class="card-title">审计锚点与配置摘要</div></div>
        <div class="tiny" style="line-height:1.9">${m.evidence.map((e) => '<div><button type="button" class="anchor-link" data-action="open-audit-link" data-audit="' + esc(e.audit_id) + '" data-scenario="' + esc(scenarioForAudit(e.audit_id) || state.scenario) + '">' + esc(e.audit_id) + '</button> <span class="tiny muted">' + esc(e.label) + "</span></div>").join("")}</div>
        <div class="kv-grid c1" style="margin-top:7px">${m.config.map(([k, v]) => '<div class="kv"><div class="k">' + esc(k) + '</div><div class="v mono">' + esc(v) + "</div></div>").join("")}</div>
        <div class="row wrap" style="margin-top:7px">${m.links.map((l) => '<button type="button" class="btn sm" data-action="goto" data-view="' + esc(l.view) + '" data-param="' + esc(l.param || "") + '"' + (l.view === "map" ? "" : ' data-scenario="' + esc(linkScenario(l, state.scenario)) + '"') + ">" + esc(l.label) + " →</button>").join("")}</div>
      </div>
    </div>`;
  }
  function renderAuditModule(m) {
    return `${moduleHead(m)}
    ${moduleFacts(m)}
    ${renderAuditBody()}
    <div class="grid cols-12" style="margin-top:11px">
      ${moduleRespCard(m, "span-7")}
      ${moduleRelatedCard(m, "span-5")}
    </div>`;
  }

  function gateBanner(kind) {
    if (kind === "ops") return '<div class="gate-banner warn"><span><b>运行配置只读：</b> core.json 与密钥由部署环境加载；界面只展示非敏感字段与环境变量名，运维操作属 OP 例外，不进发布门禁但仍写审计。</span><span class="mono">OP 例外</span></div>';
    if (kind === "roles") return '<div class="gate-banner info"><span><b>角色只读：</b> 角色从 IdP 令牌重建，服务端按 core.json 的 security.control 做 403 / 409 校验；本页不提供运行时写入口。</span><span class="mono">IdP</span></div>';
    return '<div class="gate-banner"><span><b>受控变更：</b> 候选进入沙箱 eval.Gate（fail-closed，零容忍失败即拒绝）；通过后版本化下发并写审计。本页为只读快照，只有受控入口可演示提交与发布。</span><span class="mono">eval.Gate</span></div>';
  }
  function entryItem(o) {
    const allowed = !o.roleKey || can(actor(), o.roleKey);
    const btn = o.action === "open-gate"
      ? '<button type="button" class="btn sm primary" data-action="open-gate" data-gate="' + esc(o.gate) + '"' + (allowed ? "" : " disabled") + ">" + esc(o.label) + "</button>"
      : '<button type="button" class="btn sm" data-action="' + esc(o.action) + '"' + (o.msg ? ' data-msg="' + esc(o.msg) + '"' : "") + (allowed ? "" : " disabled") + ">" + esc(o.label) + "</button>";
    return `<div class="entry-item">
      <div class="entry-top"><span class="entry-title">${esc(o.title)}</span>${o.tag ? chip(o.tag, o.tagTone || "outline", "sm") : ""}</div>
      <div class="entry-desc">${esc(o.desc)}</div>
      <div class="entry-foot"><span class="entry-role">${esc(o.role || "需要 ops")}</span>${btn}</div>
    </div>`;
  }
  function sideEntries(title, items, sub) {
    const act = actor();
    const canAny = items.some((o) => !o.roleKey || can(act, o.roleKey));
    const tip = canAny ? "" : '<div class="tiny muted" style="margin-top:6px;line-height:1.45">当前身份 <span class="mono">' + esc(act.subject) + "</span> 缺少 ops 角色，入口禁用；切到场景 B（shen.qi · oncall）可演示。</div>";
    return `<div class="card tight"><div class="card-head"><div class="card-title">${esc(title)}</div>${sub ? '<span class="card-sub">' + esc(sub) + "</span>" : ""}</div>` + items.map(entryItem).join("") + tip + "</div>";
  }
  function gateCard(key) {
    const g = P.gates[key];
    return `<div class="card tight">
      <div class="card-head"><div class="card-title">eval.Gate 报告</div>${chip(g.decision, g.decision === "allowed" ? "ok" : "danger", "sm")}</div>
      <div class="tiny mono muted" style="margin:-4px 0 6px;overflow-wrap:anywhere">${esc(g.target)}</div>
      <div class="kv-grid c1">
        <div class="kv"><div class="k">report_id</div><div class="v mono">${esc(g.report_id)}</div></div>
        <div class="kv"><div class="k">candidate_digest</div><div class="v mono" style="font-size:9px">${esc(g.candidate_digest)}</div></div>
        <div class="kv"><div class="k">用例 / 零容忍失败</div><div class="v mono">${g.passed}/${g.cases} 通过 · zero_tolerance_failed ${g.zero_tolerance_failed}</div></div>
        <div class="kv"><div class="k">decided_at</div><div class="v mono">${esc(fmtTime(g.decided_at))}</div></div>
      </div>
      <div class="tiny muted" style="margin-top:6px;line-height:1.45">${esc(g.note)}</div>
    </div>`;
  }
  function renderManagePage(page, banner, main, side, sub) {
    const act = actor();
    const subText = sub || (page.desc + " · 静态只读快照，界面不直接写运行时；变更须经 eval.Gate 与版本化下发");
    return `<div class="view-head">
      <div>
        <div class="eyebrow">第三层 · 管理与配置</div>
        <h1 class="view-title">${esc(page.name)}</h1>
        <div class="view-sub">${esc(subText)}</div>
      </div>
      <div class="view-tags">${chip("只读快照", "neutral")}${chip("当前身份 " + act.subject, "outline")}${chip("eval.Gate fail-closed", "ok")}${chip("deployment " + P.governance.model.deployment_mode, "neutral")}<button type="button" class="btn sm" data-action="goto" data-view="map">← 返回总图</button></div>
    </div>
    ${banner}
    <div class="mgmt-layout">
      <div class="mgmt-main">${main}</div>
      <aside class="mgmt-side">${side}</aside>
    </div>`;
  }
  function renderPolicyPage() {
    const page = MANAGE_MAP.policy;
    const g = P.governance;
    const pol = g.policy;
    const gate = g.recentGate;
    const triggerRows = g.triggers.map((t) => `<div class="summary-row"><span><span class="mono" style="font-weight:600;color:#263b57">${esc(t.trigger_id)}</span> · ${esc(t.label)}</span><b>${esc(t.version)} · ${esc(t.gate)}</b></div>`).join("");
    const main = `<div class="card">
      <div class="card-head"><div class="card-title">策略与触发 <span class="card-sub">TriggerConfig · 版本化下发</span></div><div class="row">${chip("enabled", "ok", "sm")}${chip("policy_version " + pol.policy_version, "outline", "sm")}</div></div>
      <div class="kv-grid c3">
        <div class="kv"><div class="k">trigger_id / 名称</div><div class="v mono">${esc(pol.trigger_id)} · ${esc(pol.name)}</div></div>
        <div class="kv"><div class="k">L1 条件</div><div class="v mono">${esc(pol.conditions[0].field)} ${esc(pol.conditions[0].op)} ${esc(pol.conditions[0].value)} · ${esc(pol.event_type)}</div></div>
        <div class="kv"><div class="k">target_skill / 版本</div><div class="v mono">${esc(pol.target_skill)}@${esc(pol.skill_version)}</div></div>
        <div class="kv"><div class="k">唤醒配额 / 预筛</div><div class="v mono">${esc(pol.wakeup_quota_per_min)}/min · prefilter=${esc(String(pol.local_prefilter))}</div></div>
        <div class="kv"><div class="k">max_sensitivity</div><div class="v mono">${esc(pol.max_sensitivity)} · 任务上限一致</div></div>
        <div class="kv"><div class="k">budget（五维正数）</div><div class="v mono">8 calls · 60s · 16384 tok · $1.0 · 60 wakeups</div></div>
      </div>
      <div class="rule-chips">
        ${chip("require_approval=true", "ok", "sm")}
        ${chip("required_approvals REVERSIBLE_WRITE=1", "info", "sm")}
        ${chip("required_approvals IRREVERSIBLE_WRITE=2", "danger", "sm")}
        ${chip("require_bound_tools=true", "ok", "sm")}
        ${chip("forbidden_tools=[]", "neutral", "sm")}
      </div>
      <div class="section-title" style="margin-top:9px">触发策略（${g.triggers.length}）</div>
      <div style="padding-top:2px;border-top:1px dashed #e8e4db">${triggerRows}</div>
      <div class="big-gate"><span class="l">eval.Gate · ${esc(gate.decision)} · ${gate.passed}/${gate.cases} 用例通过 · 零容忍失败 ${gate.zero_tolerance_failed}</span><span class="r">report ${esc(shortHash(gate.report_id, 16))}</span></div>
      <div class="tiny muted" style="margin-top:5px;line-height:1.45">策略候选预算进入沙箱并覆盖每用例任务预算；候选摘要覆盖完整生效 TriggerConfig；拒绝返回 <span class="mono">409 eval_gate_rejected</span> 且不更新、不下发。</div>
    </div>
    <div class="card">
      <div class="card-head"><div class="card-title">策略字段与生命周期 <span class="card-sub">来源 / 触发条件 / 版本化下发</span></div><div class="row">${chip("updated_by " + pol.updated_by, "outline", "sm")}${chip("pass " + pol.pass_rate, "ok", "sm")}</div></div>
      <div class="kv-grid c3">
        <div class="kv"><div class="k">dept_id / source</div><div class="v mono">${esc(pol.dept_id)} · ${esc(pol.source)}</div></div>
        <div class="kv"><div class="k">source_touchpoint</div><div class="v mono">${esc(pol.source_touchpoint)}</div></div>
        <div class="kv"><div class="k">event_type / model_tier</div><div class="v mono">${esc(pol.event_type)} · ${esc(pol.model_tier)}</div></div>
        <div class="kv"><div class="k">updated_at</div><div class="v mono">${esc(fmtTime(pol.updated_at))}</div></div>
        <div class="kv"><div class="k">report_id</div><div class="v mono">${esc(pol.report_id)}</div></div>
        <div class="kv"><div class="k">gate_result / zero_tolerance_failed</div><div class="v mono">${esc(pol.gate_result)} · ${pol.zero_tolerance_failed}</div></div>
      </div>
      <div class="section-title" style="margin-top:9px">生命周期</div>
      <div class="ops-grid c2">
        <div class="ops-item"><div class="k">① 候选提交</div><div class="v">候选摘要覆盖完整生效 TriggerConfig 与五维预算</div></div>
        <div class="ops-item"><div class="k">② eval.Gate</div><div class="v">沙箱为每用例覆盖候选预算；零容忍失败即拒绝</div></div>
        <div class="ops-item"><div class="k">③ 版本化下发</div><div class="v">通过后更新 TriggerEngine，policy_version 递增并写审计</div></div>
        <div class="ops-item"><div class="k">④ 触点接收</div><div class="v">按 policy_version 幂等接收；local_prefilter=true 时触点本地预筛</div></div>
      </div>
    </div>`;
    const side = sideEntries("受控入口", [
      { title: "提交策略候选 → eval.Gate", desc: "候选摘要覆盖完整 TriggerConfig 与候选预算；沙箱通过后更新 TriggerEngine 并幂等重推触点。", tag: "gate policy", action: "open-gate", gate: "policy", label: "打开 Gate 弹窗", role: "需要 ops", roleKey: "ops" }
    ], "策略发布") + gateCard("policy");
    return renderManagePage(page, gateBanner("gate"), main, side);
  }
  function renderModelPage() {
    const page = MANAGE_MAP.model;
    const gm = P.governance.model;
    const main = `<div class="card">
      <div class="card-head"><div class="card-title">模型档位 <span class="card-sub">Model Profile / Tier</span></div><div class="row">${chip("仅 anspire", "ok", "sm")}${chip("profile " + gm.runtime_profile, "outline", "sm")}</div></div>
      <div class="tier-flow">
        <span class="tier-node">tier ${esc(gm.runtime_tier)}</span><span class="tier-arrow">→</span>
        <span class="tier-node dark">${esc(gm.tier_map[0].model_id)}</span><span class="tier-arrow">→</span>
        <span class="tier-node">${esc(gm.runtime_profile)}</span>
      </div>
      <div class="kv-grid c2">
        <div class="kv"><div class="k">provider / 模式</div><div class="v mono">${esc(gm.provider)} · ${esc(gm.deployment_mode)}</div></div>
        <div class="kv"><div class="k">allowed_hosts</div><div class="v mono">${esc(gm.allowed_hosts.join(", "))}</div></div>
        <div class="kv"><div class="k">max_sensitivity / DLP</div><div class="v mono">${esc(gm.max_sensitivity)} · guard=${esc(String(gm.dlp_guard))}</div></div>
        <div class="kv"><div class="k">profile override</div><div class="v mono">${gm.override_active ? "active" : "false"} · 默认运行时值</div></div>
      </div>
      <div class="alert-inline info" style="margin-top:8px"><span><b>不自动启用其他模型。</b> 档位映射仅 default → deepseek-v4.1-flash；网关凭据只由环境变量注入，界面与审计不输出密钥或令牌原文。</span></div>
      <div class="big-gate"><span class="l">eval.Gate · ${esc(gm.gate_result)}</span><span class="r">${esc(shortHash(gm.report_id, 16))}</span></div>
      <div class="tiny muted" style="margin-top:5px;line-height:1.45">模型档位变更（POST /api/admin/model/profile）必须命中 eval.model_tiers 且 profile 一致；通过后写 runtime KV，PreparePlan 写入 Manifest、TaskState 与审计。</div>
    </div>
    <div class="card">
      <div class="card-head"><div class="card-title">网关边界与档位映射 <span class="card-sub">provider 约束 · DLP · 不自动启用其他模型</span></div><div class="row">${chip("deployment " + gm.deployment_mode, "neutral", "sm")}${chip("dlp_guard " + String(gm.dlp_guard), "ok", "sm")}</div></div>
      <div class="kv-grid c3">
        <div class="kv"><div class="k">tier → model → profile</div><div class="v mono">${esc(gm.tier_map[0].tier)} → ${esc(gm.tier_map[0].model_id)} → ${esc(gm.tier_map[0].profile)}</div></div>
        <div class="kv"><div class="k">allowed_hosts</div><div class="v mono">${esc(gm.allowed_hosts.join(", "))}</div></div>
        <div class="kv"><div class="k">触点上送上限 / DLP</div><div class="v mono">max_sensitivity ${esc(gm.max_sensitivity)} · dlp_guard_disabled=${String(gm.dlp_guard_disabled)}</div></div>
      </div>
      <div class="mod-boundary" style="margin-top:7px"><b>档位说明：</b>${esc(gm.tier_map[0].note)}；${esc(gm.note)}。</div>
      <div class="section-title" style="margin-top:9px">档位变更检查</div>
      <div class="stage-checks" style="margin-top:0">
        <span class="check-chip ok">provider = anspire</span>
        <span class="check-chip ok">host ∈ allowed_hosts</span>
        <span class="check-chip ok">profile 命中 eval.model_tiers</span>
        <span class="check-chip ok">max_sensitivity ${esc(gm.max_sensitivity)} 上限</span>
        <span class="check-chip ok">openai-compatible 被拒绝</span>
      </div>
      <div class="tiny muted" style="margin-top:6px;line-height:1.45">凭据只从环境变量读取，界面不展示任何密钥；网关返回与审计只记录 profile 与 report_id。开发配置 eval.model_tiers 默认 <span class="mono">{"mock":"mock-deterministic-v1"}</span>，生产部署必须显式覆盖。</div>
    </div>`;
    const side = sideEntries("受控入口", [
      { title: "切换模型档位 → eval.Gate", desc: "候选档位映射由部署 eval.model_tiers 约束；命中且 profile 一致才允许，不会自动启用其他模型。", tag: "gate model", action: "open-gate", gate: "model", label: "打开 Gate 弹窗", role: "需要 ops", roleKey: "ops" }
    ], "模型发布") + gateCard("model");
    return renderManagePage(page, gateBanner("gate"), main, side);
  }
  function renderBudgetPage() {
    const page = MANAGE_MAP.budget;
    const g = P.governance;
    const cur = g.budgets.active_wait_current;
    const budgetRows = [
      ["max_tool_calls", cur.used_tool_calls, cur.max_tool_calls, "warn"],
      ["max_wall_time_ms", 18462, g.budgets.default.max_wall_time_ms, ""],
      ["max_tokens", 1842, g.budgets.default.max_tokens, ""],
      ["max_cost_usd", 0, g.budgets.default.max_cost_usd, ""],
      ["max_wakeups", 14, g.budgets.default.max_wakeups, ""]
    ].map(([label, used, lim, cls]) => {
      const pct = Math.min(100, Math.round((used / lim) * 100));
      const val = label === "max_cost_usd" ? "$0.00 / $" + Number(lim).toFixed(2) : Number(used).toLocaleString("en-US") + " / " + Number(lim).toLocaleString("en-US");
      return `<div class="budget-row"><div class="top"><span class="mono">${esc(label)}</span><b>${esc(val)}</b></div><div class="bar-track"><div class="bar-fill ${cls}" style="width:${pct}%"></div></div></div>`;
    }).join("");
    const main = `<div class="card">
      <div class="card-head"><div class="card-title">预算与暂停续批 <span class="card-sub">BudgetConfig · 五维预算</span></div><div class="row">${chip("on_exceeded pause", "warn", "sm")}${chip("1 暂停", "warn", "sm")}</div></div>
      <div class="binding-line" style="margin-bottom:3px"><span>当前暂停任务 <b>${esc(cur.task_id)}</b></span><span>原因 <b>${esc(cur.reason)}</b></span><span>暂停于 <b>${esc(fmtTime(cur.paused_at_ms))}</b></span></div>
      <div class="budget-bars">${budgetRows}</div>
      <div class="alert-inline" style="margin-top:8px"><span><b>预算暂停续批：</b> 超限转 <span class="mono">waiting_budget</span> 并写 <span class="mono">budget_paused</span> 审计；人工批准追加必须为正数且不得超过上限，恢复后累加 TaskState.budget。</span></div>
      <div class="kv-grid c2" style="margin-top:8px">
        <div class="kv"><div class="k">eval 上限（budget_limits）</div><div class="v mono">64 / 600s / 16384 / $1.0 / 1000</div></div>
        <div class="kv"><div class="k">近 24h</div><div class="v mono">${g.budgets.suspended_tasks} 暂停 · ${g.budgets.extended_24h} 续批 · ${Number(g.budgets.total_tokens_24h).toLocaleString("en-US")} tok</div></div>
      </div>
      <div class="tiny muted" style="margin-top:6px;line-height:1.45">0 值语义为「不限」，因此发布门禁要求候选五维预算必须全为正（缺省/0 → budget_unbounded）；单任务追加端点输入校验属 MS-10 残余项。</div>
    </div>
    <div class="card">
      <div class="card-head"><div class="card-title">五维预算默认值与上限 <span class="card-sub">TaskState.budget · eval.budget_limits</span></div><div class="row">${chip("extension_timeout_ms " + g.budgets.extension_timeout_ms, "outline", "sm")}${chip("24h cost $" + Number(g.budgets.total_cost_usd_24h).toFixed(2), "neutral", "sm")}</div></div>
      <div class="table-wrap"><table class="table compact">
        <thead><tr><th>维度</th><th>trigger 默认</th><th>eval 上限</th><th>0 / 超出语义</th></tr></thead>
        <tbody>
          <tr><td class="mono">max_tool_calls</td><td class="mono">${g.budgets.default.max_tool_calls}</td><td class="mono">${g.budgets.limits.max_tool_calls}</td><td>当前暂停任务已达上限；超限转 waiting_budget</td></tr>
          <tr><td class="mono">max_wall_time_ms</td><td class="mono">${g.budgets.default.max_wall_time_ms}</td><td class="mono">${g.budgets.limits.max_wall_time_ms}</td><td>墙钟上限，0 视为不限；超限 pause</td></tr>
          <tr><td class="mono">max_tokens</td><td class="mono">${g.budgets.default.max_tokens}</td><td class="mono">${g.budgets.limits.max_tokens}</td><td>门禁要求候选值必须为正（0 → budget_unbounded）</td></tr>
          <tr><td class="mono">max_cost_usd</td><td class="mono">$${Number(g.budgets.default.max_cost_usd).toFixed(2)}</td><td class="mono">$${Number(g.budgets.limits.max_cost_usd).toFixed(2)}</td><td>成本上限，0 视为不限</td></tr>
          <tr><td class="mono">max_wakeups</td><td class="mono">${g.budgets.default.max_wakeups}</td><td class="mono">${g.budgets.limits.max_wakeups}</td><td>唤醒次数上限；触发配额另受 30/min 约束</td></tr>
        </tbody>
      </table></div>
      <div class="section-title" style="margin-top:9px">暂停与续批流程</div>
      <div class="ops-grid c2">
        <div class="ops-item"><div class="k">① 超限</div><div class="v">on_exceeded=pause：转 waiting_budget，写 budget_paused 审计</div></div>
        <div class="ops-item"><div class="k">② 人工批准追加</div><div class="v">追加值必须为正数且不得超过上限；恢复后累加 TaskState.budget</div></div>
        <div class="ops-item"><div class="k">③ 任务恢复</div><div class="v">继续步骤循环；当前暂停 ${esc(cur.task_id)}（${esc(cur.reason)}）</div></div>
        <div class="ops-item"><div class="k">④ 门禁约束</div><div class="v">0 值语义为不限；候选五维预算必须全为正，否则 budget_unbounded</div></div>
      </div>
    </div>`;
    const side = sideEntries("受控入口", [
      { title: "提交预算候选 → eval.Gate", desc: "候选五维预算必须全为正数；缺省或 0 视为不限，会被门禁以 budget_unbounded 拒绝。", tag: "gate budget", action: "open-gate", gate: "budget", label: "打开 Gate 弹窗", role: "需要 ops", roleKey: "ops" }
    ], "预算发布") + gateCard("budget");
    return renderManagePage(page, gateBanner("gate"), main, side);
  }
  function renderRolesPage() {
    const page = MANAGE_MAP.roles;
    const sec = P.opsConfig.security;
    const controlRows = Object.entries(sec.control_roles).map(([k, v]) => '<div class="kv"><div class="k">control_roles.' + esc(k) + '</div><div class="v mono">' + esc(v.join(" / ")) + "</div></div>").join("");
    const main = `<div class="card">
      <div class="card-head"><div class="card-title">角色与敏感度关口 <span class="card-sub">security.control.roles · approvers · sensitivity</span></div><span class="card-sub">角色来自 IdP 令牌重建；服务端仍做 403 / 404 / 409 校验</span></div>
      ${govRoleTable()}
    </div>
    <div class="card">
      <div class="card-head"><div class="card-title">部署侧角色配置（core.json） <span class="card-sub">只读 · 变更需重新部署</span></div>${chip("IdP 重建", "outline", "sm")}</div>
      <div class="kv-grid c3">
        ${controlRows}
        <div class="kv"><div class="k">approvers_allowed</div><div class="v mono">${esc(sec.approvers_allowed.join(", "))}</div></div>
        <div class="kv"><div class="k">approvers_roles</div><div class="v mono">${esc(sec.approvers_roles.join(", "))}</div></div>
        <div class="kv"><div class="k">identity_provider / trust_domain</div><div class="v mono">${esc(sec.identity_provider)} · ${esc(sec.trust_domain)}</div></div>
      </div>
      <div class="alert-inline info" style="margin-top:8px"><span><b>运行时没有角色写入口。</b> 角色只从 IdP 令牌重建，不信任客户端自报；审批白名单与角色阈值属于部署配置，界面仅展示当前快照。</span></div>
    </div>`;
    const side = sideEntries("受控入口", [
      { title: "无运行时写入口", desc: "角色与敏感度由 IdP 与部署 core.json 决定；控制台只读。如需调整，走部署变更流程并重载配置。", tag: "只读", action: "sim-toast", msg: "原型模拟：角色配置来自 IdP 与部署 core.json，本界面不提供在线修改", label: "查看说明", role: "部署配置", roleKey: "" }
    ], "配置变更") + `<div class="card tight"><div class="card-head"><div class="card-title">相关页面</div></div><div class="row wrap"><button type="button" class="btn sm" data-action="goto" data-view="manage" data-param="ops-config">部署与运维配置 →</button><button type="button" class="btn sm" data-action="goto" data-view="module" data-param="situation-memory" data-scenario="a">态势与记忆（裁剪） →</button></div><div class="tiny muted" style="margin-top:6px;line-height:1.45">切换场景 A（zhou.min · S1）或 C（qin.yue · S3）查看态势与记忆的敏感度裁剪差异。</div></div>`;
    return renderManagePage(page, gateBanner("roles"), main, side, "角色与敏感度由 IdP 与部署 core.json 决定 · 只读快照 · 不提供运行时写入口");
  }
  function renderAssetsPage() {
    const page = MANAGE_MAP.assets;
    const g = P.governance;
    const ec = P.opsConfig.eval;
    const oc = P.opsConfig;
    const assetRows = g.assets.map((a) => `<tr>
      <td><div style="font-weight:650;color:#20324b">${esc(a.name)}</div><div class="tiny muted mono">${esc(a.asset_id)}</div></td>
      <td>${chip(a.type, a.type === "policy" ? "info" : a.type === "rule" ? "warn" : a.type === "prompt" ? "violet" : "neutral", "sm")}<div class="tiny muted mono" style="margin-top:2px">${esc(a.version)}</div></td>
      <td>${chip(a.status, a.status === "released" ? "ok" : "warn", "sm")}<div class="tiny muted" style="margin-top:2px">${esc(a.owner)}</div></td>
      <td>${chip(a.gate, a.gate === "allowed" ? "ok" : "warn", "sm")}<div class="tiny muted mono" style="margin-top:2px">${esc(shortHash(a.digest, 8))}</div></td>
    </tr>`).join("");
    const skillBlocks = Object.values(P.touchpoints).map((tp) => tp.skills.map((s) => `<div class="skill-card" style="margin-top:0;margin-bottom:6px"><div class="skill-head"><span class="skill-name">${esc(s.skill_id)}@${esc(s.version)} · ${esc(tp.touchpoint_id)}</span><span class="row">${chip("签名 " + s.signature_status, "ok", "sm")}${chip(s.sensitivity, "outline", "sm")}</span></div><div class="skill-ref">${esc(s.skill_ref)}</div><div class="tiny muted" style="margin-top:4px;line-height:1.45">绑定 ${s.bound_tools.length} 个工具 · 历史版本 ${esc((s.history_versions || []).join(", "))} · 归属 ${esc(tp.owner_dept)} · ${esc(s.stored_at || "")}</div></div>`).join("")).join("");
    const rg = g.rejectedGate;
    const okg = g.recentGate;
    const main = `<div class="card">
      <div class="card-head"><div class="card-title">技能与资产 <span class="card-sub">资产注册表仅收星核自有资产</span></div><div class="row">${chip(g.assets.length + " assets", "neutral", "sm")}${chip("dev 禁用绕过", "ok", "sm")}</div></div>
      <div class="table-wrap"><table class="table compact">
        <thead><tr><th>资产</th><th>类型 / 版本</th><th>状态 / 归属</th><th>门禁 / 摘要</th></tr></thead>
        <tbody>${assetRows}</tbody>
      </table></div>
      <div class="tiny muted" style="margin-top:6px;line-height:1.45">发布策略 / 预算 / 模型档位 / 资产 release 均须先过 eval.Gate；开发配置 eval.model_tiers 默认 <span class="mono">{"mock":"mock-deterministic-v1"}</span>，生产必须 <span class="mono">provider=anspire</span>，<span class="mono">openai-compatible</span> 被拒绝。</div>
    </div>
    <div class="card">
      <div class="card-head"><div class="card-title">触点侧 Skill 引用边界 <span class="card-sub">星核不落盘正文</span></div><div class="row">${chip("2 触点", "outline", "sm")}${chip("skill_ref 固定引用", "info", "sm")}</div></div>
      ${skillBlocks}
      <div class="tiny muted" style="line-height:1.45">星核只保留运行时注册引用与 Manifest 摘要；skill 正文、procedure 与工具 schema 留触点私有存储，调用前由 ReloadSkill 校验固定版本与摘要。</div>
    </div>
    <div class="card">
      <div class="card-head"><div class="card-title">eval.Gate 报告与拒绝样例 <span class="card-sub">fail-closed · 零容忍失败即拒绝</span></div><div class="row">${chip("allowed 11/11", "ok", "sm")}${chip("rejected 9/11", "danger", "sm")}</div></div>
      <div class="ops-grid c2">
        <div class="gate-report">
          <div class="row" style="justify-content:space-between">${chip("allowed · 最近通过", "ok")}<span class="mono tiny">${esc(shortHash(okg.report_id, 18))}</span></div>
          <div class="kv-grid c2" style="margin-top:6px">
            <div class="kv"><div class="k">target</div><div class="v mono">${esc(okg.target)}</div></div>
            <div class="kv"><div class="k">报告</div><div class="v mono">${okg.passed}/${okg.cases} 通过</div></div>
            <div class="kv"><div class="k">zero_tolerance_failed</div><div class="v mono">${okg.zero_tolerance_failed}</div></div>
            <div class="kv"><div class="k">decided_at</div><div class="v mono">${esc(fmtTime(okg.decided_at))}</div></div>
          </div>
          <div class="tiny muted" style="margin-top:5px">${esc(okg.note)}</div>
        </div>
        <div class="gate-report rejected">
          <div class="row" style="justify-content:space-between">${chip("rejected · 预算无界样例", "danger")}<span class="mono tiny">${esc(rg.reason)}</span></div>
          <div class="kv-grid c2" style="margin-top:6px">
            <div class="kv"><div class="k">target</div><div class="v mono">${esc(rg.target)}</div></div>
            <div class="kv"><div class="k">报告</div><div class="v mono">${rg.passed}/${rg.cases} 通过 · failed ${rg.failed}</div></div>
            <div class="kv"><div class="k">zero_tolerance_failed</div><div class="v mono">${rg.zero_tolerance_failed}</div></div>
            <div class="kv"><div class="k">error_code</div><div class="v mono">${esc(rg.error_code)}</div></div>
          </div>
          <div class="err-box" style="margin-top:5px">${esc(rg.message)}（${esc(rg.target)}）</div>
        </div>
      </div>
    </div>
    <div class="card">
      <div class="card-head"><div class="card-title">eval 配置 <span class="card-sub">core.json eval / assets</span></div><span class="card-sub">只读</span></div>
      <div class="ops-grid">
        ${opsItem("set_path", ec.set_path)}${opsItem("max_sensitivity", ec.max_sensitivity)}${opsItem("content_root", oc.assets.content_root)}
        ${Object.entries(ec.budget_limits).map(([k, v]) => opsItem("budget_limits." + k, String(v))).join("")}
      </div>
      <div class="ops-grid c2" style="margin-top:8px">
        ${opsItem("allowed_permissions", ec.allowed_permissions)}${opsItem("model_tiers", Object.entries(ec.model_tiers).map(([k, v]) => k + " → " + v).join(" · "))}
      </div>
    </div>`;
    const side = sideEntries("受控入口", [
      { title: "登记资产 draft", desc: "仅登记候选元数据（名称 / 类型 / 版本 / 摘要），不进入生效版本；开发配置同样不允许绕过。", tag: "draft", action: "sim-toast", msg: "原型模拟：已登记资产 draft（仅界面示意，未写入资产注册表）", label: "登记 draft", role: "需要 ops", roleKey: "ops" },
      { title: "提交审核", desc: "候选版本进入审核队列，等待 eval.Gate 评测 11 个用例；零容忍失败即拒绝。", tag: "review", action: "sim-toast", msg: "原型模拟：候选版本已提交审核；需 eval.Gate 通过后才可发布（未调用真实系统）", label: "提交审核", role: "需要 ops", roleKey: "ops" },
      { title: "发布（eval.Gate）", desc: "运行 eval.Gate 通过后版本化发布；拒绝返回 409 eval_gate_rejected 且不更新资产。", tag: "gate asset", action: "open-gate", gate: "asset", label: "打开 Gate 弹窗", role: "需要 ops", roleKey: "ops" }
    ], "fail-closed") + gateCard("asset");
    return renderManagePage(page, gateBanner("gate"), main, side);
  }
  function opsItem(k, v, big) {
    return '<div class="ops-item"><div class="k">' + esc(k) + '</div><div class="v' + (big ? " big" : "") + '">' + esc(v) + "</div></div>";
  }
  function renderOpsConfigPage() {
    const page = MANAGE_MAP["ops-config"];
    const c = P.opsConfig;
    const o = P.runtime.ops;
    const main = `<div class="card tight">
      <div class="card-head"><div class="card-title">实例与拓扑 <span class="card-sub">core.json 关键字段 · 仅环境变量名</span></div><div class="row">${chip("deployment " + c.deployment_mode, "neutral", "sm")}${chip("uptime " + fmtDur(o.instance.uptime_s), "ok", "sm")}</div></div>
      <div class="ops-grid">
        ${opsItem("core_id / instance_id", c.core_id + " · " + o.instance.instance_id, true)}
        ${opsItem("启动时间 / uptime", fmtTime(o.instance.started_at_ms) + " · " + fmtDur(o.instance.uptime_s))}
        ${opsItem("protocol_version", c.protocol_version + " ↔ hub.v1")}
        ${opsItem("grpc_listen", c.grpc_listen)}
        ${opsItem("control_listen", c.control_listen)}
        ${opsItem("northbound_listen", c.northbound_listen)}
        ${opsItem("northbound_base_url", c.northbound_base_url)}
        ${opsItem("console_dir", c.console_dir)}
        ${opsItem("data_dir / key_file", c.data_dir + " · " + c.key_file)}
      </div>
    </div>
    <div class="card tight">
      <div class="card-head"><div class="card-title">存储 / 注册表 / 对象存储 <span class="card-sub">权威 KV 与投影 · 租约 · manifest 归档</span></div><div class="row">${chip("All ok", "ok", "sm")}</div></div>
      <div class="ops-grid">
        ${opsItem("PostgreSQL", o.storage.status + " · " + o.storage.driver + " · " + o.storage.latency_ms + "ms")}
        ${opsItem("kv_store / 投影", o.storage.detail + " · buckets " + o.storage.buckets)}
        ${opsItem("postgres_dsn_env", o.storage.dsn_env)}
        ${opsItem("Redis", o.registry.status + " · " + o.registry.driver + " · db " + o.registry.db + " · lease " + o.registry.lease_ttl_ms + "ms")}
        ${opsItem("registry 内容", o.registry.detail + " · registered " + o.registry.registered)}
        ${opsItem("relay_owner / 环境变量", o.registry.relay_owner + " · " + o.registry.addr_env + " / " + o.registry.password_env)}
        ${opsItem("对象存储", o.object_store.status + " · " + o.object_store.driver + " · " + o.object_store.endpoint + "/" + o.object_store.bucket)}
        ${opsItem("对象存储配置", "region " + o.object_store.region + " · ssl " + String(o.object_store.use_ssl) + " · prefix " + o.object_store.prefix)}
        ${opsItem("manifest 归档 / 凭据", o.object_store.manifests_archived + " 个 · " + o.object_store.access_key_env + " / " + o.object_store.secret_key_env)}
      </div>
      <div class="section-title" style="margin-top:8px">consumer_leases（${o.consumer_leases.length} 持有）</div>
      <div class="row wrap">${o.consumer_leases.map((x) => chip(x.consumer + " · " + x.state + " · ttl " + x.ttl_ms + "ms", "ok", "sm")).join("")}</div>
      <div class="tiny muted" style="margin-top:5px">投影 lag <span class="mono">${o.storage.projection_lag_ms}ms</span> · 租约 ttl <span class="mono">${c.storage.consumer_lease_ttl_ms}ms</span> · 每批消费前申请租约并共享游标。</div>
    </div>
    <div class="card tight">
      <div class="card-head"><div class="card-title">Temporal 编排 <span class="card-sub">命名空间 / 队列 / worker 版本</span></div>${chip("open workflows " + o.temporal.open_workflows, "info", "sm")}</div>
      <div class="ops-grid">
        ${opsItem("address", c.temporal.address)}
        ${opsItem("namespace / task_queue", c.temporal.namespace + " · " + c.temporal.task_queue)}
        ${opsItem("deployment / worker", c.temporal.deployment_name + " · " + c.temporal.worker_version)}
        ${opsItem("status / pollers", o.temporal.status + " · pollers " + o.temporal.pollers)}
        ${opsItem("open_workflows", String(o.temporal.open_workflows), true)}
        ${opsItem("冷启动", "expected " + o.cold_start.expected_touchpoints + " 触点 · waited " + o.cold_start.waited_ms + "ms · completed " + String(o.cold_start.completed))}
      </div>
    </div>
    <div class="card tight">
      <div class="card-head"><div class="card-title">安全 · 保留期 · 可观测 <span class="card-sub">mTLS · 撤销列表 · outbox · OTLP</span></div></div>
      <div class="ops-grid">
        ${opsItem("transport_mode / ca_file", c.security.transport_mode + " · " + c.security.ca_file)}
        ${opsItem("revocation_file", c.security.revocation_file)}
        ${opsItem("identity_provider / token_exchange", c.security.identity_provider + " · " + c.security.token_exchange_mode)}
        ${opsItem("audit.failure_mode", c.audit.failure_mode + "（block 失败阻断）")}
        ${opsItem("按域保留期（天）", "event " + c.retention.event_retention_days + " · task " + c.retention.task_retention_days + " · approval " + c.retention.approval_retention_days + " · receipt " + c.retention.receipt_retention_days)}
        ${opsItem("保留期（续）", "idempotency " + c.retention.idempotency_retention_days + " · unknown " + c.retention.unknown_retention_days + " · audit hot " + c.retention.audit_hot_retention_days + " · skill history " + c.retention.skill_history_retention_days)}
        ${opsItem("cleanup_interval_ms / event_log_max_events", c.retention.cleanup_interval_ms + " / " + c.retention.event_log_max_events + "（0 = 默认 / 不限）")}
        ${opsItem("observability", c.observability.service_name + " · " + c.observability.otlp_endpoint + " · sample " + c.observability.trace_sample_rate)}
        ${opsItem("log_file", c.observability.log_file)}
      </div>
    </div>
    <div class="card tight">
      <div class="card-head"><div class="card-title">运行参数与阈值 <span class="card-sub">health / heartbeat / dedup / credit / quota / northbound</span></div></div>
      <div class="ops-grid">
        ${opsItem("health degraded", "lag " + c.health.degraded_lag_ms + "ms · queue " + c.health.degraded_queue_depth + " · err " + c.health.degraded_error_rate + " · min events " + c.health.degraded_min_events)}
        ${opsItem("health recover", "lag " + c.health.recover_lag_ms + "ms · queue " + c.health.recover_queue_depth)}
        ${opsItem("heartbeat", c.heartbeat.interval_ms + "ms / timeout " + c.heartbeat.timeout_ms + "ms")}
        ${opsItem("dedup_window_ms", String(c.dedup_window_ms))}
        ${opsItem("credit（触点上）", "window " + c.credit.window + " · low " + c.credit.low_watermark + " · high " + c.credit.high_watermark + " · retry " + c.credit.retry_after_ms + "ms")}
        ${opsItem("cold_start", "expected " + c.cold_start.expected_touchpoints + " · max_wait " + c.cold_start.max_wait_ms + "ms")}
        ${opsItem("quota", "dept " + c.quota.dept + " · source " + c.quota.source + " · trigger " + c.quota.trigger)}
        ${opsItem("compensation", "disabled=" + String(c.compensation.disabled) + " · require_approval=" + String(c.compensation.require_approval) + " · " + c.compensation.policy_version)}
        ${opsItem("northbound 限制", c.northbound.listen + " · ws " + c.northbound.ws_max_message_bytes + " · upload " + c.northbound.max_upload_bytes + " · subs " + c.northbound.max_subscriptions)}
      </div>
      <div class="tiny muted" style="margin-top:6px;line-height:1.45">凭据只以环境变量名出现（Postgres DSN / Redis 密码 / S3 key），界面与审计不输出密钥或令牌原文。变更 core.json 需重新部署，运行时控制端点仍需 ops 角色。</div>
    </div>`;
    const side = sideEntries("运维入口（OP 例外）", [
      { title: "清理过期数据", desc: "按保留期清理事件 / 任务 / 审批 / 回执 / 幂等键 / unknown；保留 audit 热区。", tag: "retention", action: "sim-toast", msg: "原型模拟：已触发保留期清理（OP 例外，写审计）；未调用真实系统", label: "执行清理", role: "需要 ops", roleKey: "ops" },
      { title: "审计冷归档", desc: "把热区之前的审计记录封存到对象存储，cold_before_seq 前移，链校验保持连续。", tag: "audit", action: "sim-toast", msg: "原型模拟：已触发审计冷归档（保留哈希链连续）；未调用真实系统", label: "冷归档", role: "需要 ops", roleKey: "ops" },
      { title: "强制刷盘（outbox）", desc: "audit.failure_mode=outbox 时把积压的 outbox 记录刷入哈希链；block 模式下失败即阻断。", tag: "outbox", action: "sim-toast", msg: "原型模拟：已触发审计 outbox 强制刷盘；未调用真实系统", label: "强制刷盘", role: "需要 ops", roleKey: "ops" },
      { title: "吊销触点证书", desc: "写入 PEM 撤销列表并断开 mTLS；恢复须重新注册签发。", tag: "PKI", action: "sim-toast", msg: "原型模拟：已提交吊销记录（OP 例外）；未调用真实系统", label: "吊销证书", role: "需要 ops", roleKey: "ops" }
    ], "不进发布门禁") + `<div class="card tight"><div class="card-head"><div class="card-title">审计与恢复</div></div><div class="tiny muted" style="line-height:1.5">审计失败模式 <span class="mono">${esc(c.audit.failure_mode)}</span>；急停生效记录写 estop 桶，重启仍生效；运维操作属 OP 例外，不进 eval.Gate 但写审计。</div><div class="row wrap" style="margin-top:6px"><button type="button" class="btn sm" data-action="goto" data-view="module" data-param="storage-runtime">存储与运行时模块 →</button><button type="button" class="btn sm" data-action="goto" data-view="manage" data-param="roles">角色与敏感度 →</button></div></div>`;
    return renderManagePage(page, gateBanner("ops"), main, side, "core.json 运行配置 · 只读快照 · 运维入口属 OP 例外（写审计，不进发布门禁）");
  }
  function renderManage() {
    const id = MANAGE_MAP[state.param] ? state.param : "policy";
    if (id === "model") return renderModelPage();
    if (id === "budget") return renderBudgetPage();
    if (id === "roles") return renderRolesPage();
    if (id === "assets") return renderAssetsPage();
    if (id === "ops-config") return renderOpsConfigPage();
    return renderPolicyPage();
  }
  function renderGateModal() {
    const st = state.gate;
    if (!st) return "";
    const g = P.gates[st.key];
    const label = GATE_TITLE[st.key] || st.key;
    const step = st.published ? 3 : st.report ? 2 : 1;
    const steps = [
      ["01", "候选提交", "target " + g.target + " · 摘要绑定"],
      ["02", "eval.Gate 评测", "fail-closed · " + g.cases + " 用例 · 零容忍"],
      ["03", "版本化下发", "写审计 · 推送运行时 / 触点"]
    ].map((s, i) => '<div class="gate-step ' + (step > i + 1 ? "done" : step === i + 1 ? "active" : "") + '"><div class="n">' + s[0] + '</div><div class="t">' + esc(s[1]) + '</div><div class="d">' + esc(s[2]) + "</div></div>").join("");
    const report = st.report
      ? `<div class="gate-report${g.decision === "allowed" ? "" : " rejected"}">
          <div class="row" style="justify-content:space-between">${chip(g.decision === "allowed" ? "allowed · 评测通过" : "rejected · 已拒绝", g.decision === "allowed" ? "ok" : "danger")}<span class="mono tiny">${esc(g.report_id)}</span></div>
          <div class="kv-grid c3" style="margin-top:6px">
            <div class="kv"><div class="k">用例通过</div><div class="v mono">${g.passed}/${g.cases}</div></div>
            <div class="kv"><div class="k">zero_tolerance_failed</div><div class="v mono">${g.zero_tolerance_failed}</div></div>
            <div class="kv"><div class="k">decision</div><div class="v mono">${esc(g.decision)}</div></div>
          </div>
          <div class="tiny muted" style="margin-top:5px">${esc(g.note)}</div>
        </div>`
      : '<div class="tiny muted" style="line-height:1.5">候选摘要：<span class="mono">' + esc(g.candidate_digest) + "</span> · 点击「运行 eval.Gate」查看报告（原型模拟，不调用真实评测服务）。</div>";
    const published = st.published ? '<div class="gate-report"><div class="row">' + chip("已发布（原型模拟）", "ok") + '<span class="tiny">版本化下发 + 审计写入已完成（原型示意）</span></div></div>' : "";
    const actions = st.published
      ? '<button type="button" class="btn primary" data-action="close-gate">完成</button>'
      : st.report
        ? '<button type="button" class="btn" data-action="close-gate">关闭</button>' + (g.decision === "allowed" ? '<button type="button" class="btn primary" data-action="publish-gate">发布（原型模拟）</button>' : "")
        : '<button type="button" class="btn" data-action="close-gate">取消</button><button type="button" class="btn primary" data-action="run-gate">运行 eval.Gate</button>';
    return `<div class="modal-backdrop" data-action="backdrop">
      <div class="gate-modal" data-role="modal" role="dialog" aria-modal="true" aria-label="eval.Gate 发布门禁">
        <div class="gate-head">
          <div class="gate-head-left">
            <div class="gate-emblem">G</div>
            <div><h2 class="gate-title">eval.Gate · ${esc(label)}</h2><div class="gate-sub">${esc(g.target)} · 候选 ${esc(shortHash(g.candidate_digest, 16))}</div></div>
          </div>
          <button type="button" class="modal-close" data-action="close-gate" aria-label="关闭">×</button>
        </div>
        <div class="gate-body">
          <div class="gate-steps">${steps}</div>
          ${report}${published}
        </div>
        <div class="gate-actions"><span class="hint">静态原型模拟：不写运行时、不调用 eval 服务；真实接口失败关闭返回 409 eval_gate_rejected。</span>${actions}</div>
      </div>
    </div>`;
  }

  function stageChip(stateName) {
    const map = {
      done: ["完成", "ok"],
      active: ["进行中", "warn"],
      failed: ["失败", "danger"],
      idle: ["未开始", "neutral"]
    };
    const v = map[stateName] || map.idle;
    return chip(v[0], v[1]);
  }

  function anchorsForStage(stage) {
    return stage.anchors.map((a) =>
      '<button type="button" class="anchor-link" data-action="open-audit-link" data-audit="' + a.audit_id + '" title="' + esc(a.label + " · " + a.record_hash) + '">' + esc(a.audit_id) + "</button>"
    ).join("");
  }

  function renderStageSteps(steps) {
    if (!steps || !steps.length) return "";
    return '<div class="stage-steps">' + steps.map((st) => `<div class="step-line ${stepLineClass(st)}">
      <span class="st-ico">${stepIcon(st)}</span>
      <span class="sid">${esc(st.step_id)}</span>
      <span class="tool">${esc(st.tool_name)}<small>${esc(paramsText(st))}</small></span>
      <span class="res">${esc(stepLineResult(st))}</span>
    </div>`).join("") + "</div>";
  }

  function stageFieldsHtml(stage) {
    return '<div class="stage-fields">' + stage.fields.map(([k, v]) => {
      const val = String(v);
      const mono = /[0-9a-f]{12}|sha256:|^tp-|^task-|^evt-|^apr-|^rcpt-|^cmd-|^mf-|^trg-|^trigger-|^[0-9]|^[A-Za-z0-9_.-]+$/.test(val) && !/ /.test(val);
      return '<div class="kv"><div class="k">' + esc(k) + '</div><div class="v' + (mono ? " mono" : "") + '">' + esc(val) + "</div></div>";
    }).join("") + "</div>";
  }

  function stageTimeLabel(stage) {
    if (!stage.time_ms) return stage.duration;
    return fmtTime(stage.time_ms, true) + (stage.duration ? " · " + stage.duration : "");
  }

  function verdictFor(sc) {
    if (sc === "a") {
      const d = derivedA();
      if (d.status === "approved") {
        return { cls: "ok", title: "审批门槛已满足（2/2）", lines: ["下一步：ReloadSkill 校验固定版本 → 签发 ApprovalCredential → 现签 RequesterToken → 下发 Command。", "命令回执必须验签并与 args_digest / idempotency_key 绑定。"] };
      }
      if (d.status === "rejected") {
        return { cls: "danger", title: "审批已拒绝 · 任务终止", lines: ["拒绝理由已记录，工作流以 approval_rejected 失败；不会下发 close_ticket。", "需要继续时新建任务与审批。"] };
      }
      return { cls: "", title: "等待第 2/2 位审批人", lines: ["你（zhou.min · approver）尚未审批；chen.wei 已于 17:18:52 批准（1/2）。", "不可逆写需 2 名互异且非请求人的审批人；过期后审批记录为 expired，决策 409。"] };
    }
    if (sc === "b") {
      if (state.bReleased) {
        return { cls: "info", title: "已交还 · 自动对账恢复", lines: ["takeover 标记已清除，工作流退出暂停；对账轮询继续等待 executed / not_executed / 超时。", "若超时：MarkUnknown 写入 unknown 队列，再由 ops 角色处置。"] };
      }
      return { cls: "info", title: "unknown 边界 · 接管未到暂停点", lines: ["任务仍在 running：step-03=reconciling、outcome=unknown、reconcile_status=in_progress，已等待 00:07/00:30。", "接管标记已生效并阻断后续 PrepareStep 与主动触发；在途 ReconcileStep 仍轮询，23 秒后超时将 MarkUnknown 并置 failed/manual_reconciliation_required。", "unknown 队列待处置 0；处置（executed / not_executed）仅对队列入队后的记录开放。"] };
    }
    return { cls: "danger", title: "根因：执行期状态漂移 · 工具拒绝，无副作用", lines: ["计划与读步骤（17:04:15）时工单为 open；17:04:36 被外部操作置为 acknowledged；17:04:41 ack_ticket 返回 tool_error: ticket_not_open。", "回执签名验证通过、命令绑定一致、args_digest 匹配；outcome=failed 且有 side_effect=false，不触发对账与补偿。", "任务 failed，reconciled=false，不自动重试写操作；复核后可新建任务（新幂等键）。"] };
  }

  function renderTimeline() {
    const sc = state.scenario;
    const S = P.scenarios[sc];
    const t = S.task;
    const stages = S.timeline.stages;
    const anchors = uniqueAnchors(sc);
    const st = scenarioStatus(sc);
    const rail = stages.map((s) => `<button type="button" class="rail-node ${s.state}" data-action="jump-stage" data-stage="${s.key}" title="跳到 ${esc(s.title)} 阶段">
      <div class="rail-top"><span class="rail-dot">${s.state === "done" ? "✓" : s.state === "failed" ? "×" : s.state === "active" ? "●" : pad2(Number(s.index))}</span><span class="rail-title">${esc(s.title)}</span></div>
      <div class="rail-sub">${esc(s.state === "done" ? (s.time_ms ? fmtClock(s.time_ms) : s.duration) : s.state === "active" ? s.duration : s.state === "failed" ? "failed" : "—")}</div>
    </button>`).join("");
    const stageCards = stages.map((s) => `<section class="stage-card ${s.state}" id="stage-${s.key}">
      <div class="stage-head">
        <div class="stage-left">
          <span class="stage-index">${esc(s.index)}</span>
          <span class="stage-title">${esc(s.title)}</span>
          ${stageChip(s.state)}
          ${anchorsForStage(s)}
        </div>
        <span class="stage-time">${esc(stageTimeLabel(s))}</span>
      </div>
      <p class="stage-summary">${esc(s.summary)}</p>
      ${stageFieldsHtml(s)}
      ${s.steps ? renderStageSteps(s.steps) : ""}
      <div class="stage-checks">${s.checks.map(([k, v]) => '<span class="check-chip' + (/match|verified|active|pass|通过|true|30000ms/.test(String(v)) ? " ok" : /等待|超时|unknown/.test(String(v)) ? " warn" : "") + '"><b>' + esc(k) + "</b> " + esc(v) + "</span>").join("")}</div>
      <div class="stage-note">${esc(s.note)}</div>
    </section>`).join("");
    const anchorRows = anchors.map((a) => {
      const rec = auditRec(a.audit_id);
      return `<button type="button" class="anchor-row" data-action="open-audit-link" data-audit="${a.audit_id}">
        <span class="anchor-seq">#${a.seq}</span>
        <div class="anchor-main"><div class="anchor-stage">${esc(a.stage)} · ${esc(a.label)}</div><div class="anchor-dec">${esc(a.audit_id)} · ${esc(rec ? rec.event_type + " / " + (rec.decision || "—") : "")}</div></div>
        <span class="anchor-hash">${esc(rec ? shortHex(rec.record_hash, 6) : "")}</span>
      </button>`;
    }).join("");
    const verdict = verdictFor(sc);
    const summary = [
      ["任务", t.task_id],
      ["状态", st.label],
      ["审批", sc === "a" ? (derivedA().status === "pending" ? "1/2 待第 2 人" : derivedA().label) : (sc === "b" ? "1/1 已批准" : "1/1 已批准")],
      ["命令", sc === "a" ? "待审批后下发" : sc === "b" ? "execute acked + reconcile" : "execute allowed · acked"],
      ["回执", sc === "a" ? "—" : sc === "b" ? "reconcile in_progress / unknown" : "failed · tool_error"],
      ["对账", sc === "a" ? "未触发" : sc === "b" ? (state.bReleased ? "恢复等待" : "in_progress 剩余 23s") : "不触发（明确 failed）"],
      ["接管", sc === "b" ? (state.bReleased ? "已交还" : "taken_over · paused=false") : "—"],
      ["审计锚点", anchors.length + " 条 · 链校验通过"],
      ["trace_id", t.trace_id.slice(0, 16) + "…"]
    ].map(([k, v]) => '<div class="summary-row"><span>' + esc(k) + "</span><b>" + esc(v) + "</b></div>").join("");
    const headSub = sc === "a" ? "不可逆写审批 · 240s 内完成计划与首人批准"
      : sc === "b" ? "unknown 接管 · 对账轮询与接管竞态"
      : "失败复盘 · 为什么失败与证据闭环";
    return `<div class="view-head">
      <div><h1 class="view-title">任务时间线</h1><div class="view-sub">事件 → 漏斗 → 任务 → 审批 → 命令 → 回执 → 对账 · 以 <span class="mono">task_id</span> 串联 · ${esc(headSub)}</div></div>
      <div class="view-tags">${chip(st.label, st.tone)}<button type="button" class="btn sm" data-action="open-todo" data-scenario="${sc}">决策简报 →</button>${chip("审计锚点 " + anchors.length, "outline")}</div>
    </div>
    <div class="timeline-summary">
      <span class="ts-id">${esc(S.task_id)}</span>${chip(st.label, st.tone, "sm")}
      <span class="ts-title">${esc(S.brief.headline)}</span>
      <span class="spacer"></span>
      <span class="tiny muted">${esc(S.task.source)} · trace <span class="mono">${esc(S.task.trace_id.slice(0, 12))}…</span> · 运行 ${esc(S.task.run_id)}</span>
    </div>
    <div class="chain-rail">${rail}</div>
    <div class="timeline-layout">
      <div>${stageCards}</div>
      <aside class="timeline-side">
        <div class="card side-panel">
          <div class="panel-head"><div class="panel-title">判定</div>${chip(sc === "a" ? "等待" : sc === "b" ? (state.bReleased ? "已交还" : "in_progress") : "根因", sc === "a" ? "warn" : sc === "b" ? "info" : "danger", "sm")}</div>
          <div class="verdict ${verdict.cls}"><b>${esc(verdict.title)}</b>${verdict.lines.map((l) => "<div>· " + esc(l) + "</div>").join("")}</div>
        </div>
        <div class="card side-panel">
          <div class="panel-head"><div class="panel-title">审计锚点 <span class="card-sub">${anchors.length} 条</span></div>${chip("valid", "ok", "sm")}</div>
          <div class="anchor-list">${anchorRows}</div>
          <div class="tiny muted" style="margin-top:6px;line-height:1.45">点击锚点跳到“审计与证据”并选中记录；哈希链校验 ${P.audit.chain.count}/${P.audit.chain.count} 通过。</div>
        </div>
        <div class="card side-panel">
          <div class="panel-head"><div class="panel-title">链路摘要</div><span class="card-sub">运行 ${esc(S.task.run_id)}</span></div>
          <div class="summary-list">${summary}</div>
        </div>
      </aside>
    </div>`;
  }

  function estopScopeData(scope) {
    return P.estop.scopes.find((s) => s.scope === scope) || P.estop.scopes[0];
  }
  function resetEstopTarget() {
    const s = estopScopeData(state.estopScope);
    if (s.scope === "global") {
      state.estopTarget = "";
    } else if (s.scope === "task" && state.scenario === "b") {
      state.estopTarget = P.scenarios.b.task_id;
    } else {
      state.estopTarget = s.targets[0].value;
    }
  }
  function estopPreview(scope, target) {
    if (scope === "global" || scope === "dept") return { in_flight: 4, pending: 1, triggers: 3 };
    if (scope === "touchpoint") {
      if (target === "tp-cmdb-prod-01") return { in_flight: 1, pending: 0, triggers: 1 };
      return { in_flight: 4, pending: 1, triggers: 2 };
    }
    const map = {
      "task-7f3a91c2e4b0": { in_flight: 1, pending: 1, triggers: 0 },
      "task-c4d92e7a1f35": { in_flight: 1, pending: 0, triggers: 0 },
      "task-5a6b7c8d9e0f": { in_flight: 1, pending: 0, triggers: 0 },
      "task-6c7d8e9f0a1b": { in_flight: 1, pending: 0, triggers: 0 }
    };
    return map[target] || { in_flight: 0, pending: 0, triggers: 0 };
  }
  function affectedTasks(scope, target) {
    const ids = ["task-7f3a91c2e4b0", "task-c4d92e7a1f35", "task-5a6b7c8d9e0f", "task-6c7d8e9f0a1b"];
    if (scope === "global" || scope === "dept") return ids;
    if (scope === "touchpoint") return target === "tp-cmdb-prod-01" ? ["task-6c7d8e9f0a1b"] : ids;
    return ids.includes(target) ? [target] : [];
  }
  function scopeAllowed(scope) {
    const act = actor();
    return scope === "global" ? can(act, "estop_global") : can(act, "estop_local");
  }
  function estopTargetText(scope, target) {
    const s = estopScopeData(scope);
    if (s.target_mode !== "select") return "无目标";
    const hit = (s.targets || []).find((t) => t.value === target);
    return hit ? hit.label : target || "未选择";
  }

  function updateEstopForm() {
    const btn = document.querySelector('[data-action="trigger-estop"]');
    if (!btn) return;
    const s = estopScopeData(state.estopScope);
    const allowed = scopeAllowed(s.scope);
    const key = s.scope === "global" ? "global" : s.scope + ":" + state.estopTarget;
    const active = state.estops.some((e) => (e.scope === "global" ? "global" : e.scope + ":" + e.target) === key);
    const reason = state.estopReason.trim();
    const targetOk = s.scope === "global" || Boolean((s.targets || []).some((t) => t.value === state.estopTarget));
    btn.disabled = !(allowed && state.estopAck && reason && targetOk && !active);
    const hint = document.getElementById("estop-confirm-hint");
    if (hint) {
      let text = "可触发（原型模拟）";
      if (!allowed) text = "当前角色无此范围权限（服务端将 403）";
      else if (!targetOk) text = "请选择目标";
      else if (active) text = "该范围已处于急停生效中";
      else if (!reason) text = "请填写急停原因";
      else if (!state.estopAck) text = "请勾选范围与影响确认";
      hint.textContent = text;
    }
  }

  function renderModal() {
    const root = $("#modal-root");
    if (!state.estopOpen) {
      if (state.gateOpen && state.gate) root.innerHTML = renderGateModal();
      else root.innerHTML = "";
      return;
    }
    const act = actor();
    const sc = state.estopScope;
    const s = estopScopeData(sc);
    const allowedGlobal = can(act, "estop_global");
    const allowedLocal = can(act, "estop_local");
    const activeFor = (scope, target) => state.estops.some((e) => (scope === "global" ? "global" : scope + ":" + target) === (scope === "global" ? "global" : scope + ":" + target) && e.scope === scope && (scope === "global" || e.target === target));
    const scopeCards = P.estop.scopes.map((x) => {
      const allowed = x.scope === "global" ? allowedGlobal : allowedLocal;
      const key = x.scope === "global" ? "global" : x.scope + ":" + state.estopTarget;
      const hasActive = x.scope === "global" ? state.estops.some((e) => e.scope === "global") : state.estops.some((e) => e.scope === x.scope && (x.scope === "dept" || x.scope === "touchpoint" ? e.target === state.estopTarget : state.estops.some(() => true) && e.scope === x.scope));
      const isActive = x.scope === sc && state.estops.some((e) => e.scope === x.scope && (x.scope === "global" || e.target === state.estopTarget));
      return `<button type="button" class="scope-card${x.scope === sc ? " selected" : ""}${allowed ? "" : " disabled"}${isActive ? " active-estop" : ""}" data-action="select-scope" data-scope="${x.scope}"${allowed ? "" : " disabled"}>
        <div class="scope-top"><span><span class="scope-name">${esc(x.label)}</span><span class="scope-code">${esc(x.scope)}</span></span>${allowed ? (isActive ? chip("已生效", "danger", "sm") : chip("可用", "ok", "sm")) : chip("无权限", "neutral", "sm")}</div>
        <div class="scope-target">${esc(x.scope === "global" ? x.target_label : x.scope === sc ? estopTargetText(x.scope, state.estopTarget) : x.scope === "dept" ? "dept-it · IT 运维" : x.scope === "touchpoint" ? "tp-alerting-prod-01 / tp-cmdb-prod-01" : "在途任务（可指定）")}</div>
        <div class="scope-foot"><span class="scope-role">${esc(x.role_key)}</span><span class="tiny muted">${esc(x.roles.join(" / "))}</span></div>
      </button>`;
    }).join("");
    const allowed = scopeAllowed(sc);
    const pv = estopPreview(sc, state.estopTarget);
    const affected = affectedTasks(sc, state.estopTarget);
    const activeKey = sc === "global" ? "global" : sc + ":" + state.estopTarget;
    const alreadyActive = state.estops.some((e) => (e.scope === "global" ? "global" : e.scope + ":" + e.target) === activeKey);
    const targetOptions = s.target_mode === "select" ? (s.targets || []).map((t) => `<option value="${esc(t.value)}"${state.estopTarget === t.value ? " selected" : ""}>${esc(t.label)}</option>`).join("") : "";
    const targetControl = s.target_mode === "select"
      ? `<div><label class="field-label-sm" for="estop-target">${sc === "dept" ? "目标部门 dept_id" : sc === "touchpoint" ? "目标触点 touchpoint_id" : "目标任务 task_id"}</label><select class="select" id="estop-target" data-bind="estopTarget"${allowed ? "" : " disabled"}>${targetOptions}</select></div>`
      : `<div><span class="field-label-sm">目标</span><div class="input" style="background:#f7f5f1;color:#6d7889">无目标 · 全局范围</div></div>`;
    const affectedRows = affected.map((id) => {
      const t = TASK_MAP[id];
      return `<div class="affected-row"><span class="id">${esc(id)}</span><span>${chip(t.status_label, statusTone(t.status), "sm")} <span class="tiny muted">${esc(t.next)}</span></span></div>`;
    }).join("");
    const activeList = state.estops.length
      ? `<div class="active-estop-list">${state.estops.map((e, i) => `<div class="active-estop"><span><b>${esc(scopeLabel(e.scope))}${e.target ? " · " + esc(e.target) : ""}</b> · ${esc(e.reason)} · ${esc(e.actor)} · ${esc(fmtClock(e.at_ms))}</span><button type="button" class="btn sm danger-outline" data-action="release-estop" data-index="${i}">解除</button></div>`).join("")}</div>`
      : "";
    const roleChips = `<span class="estop-rolebox">当前身份 <b>${esc(act.subject)}</b> ${act.roles.map((r) => chip(r, "neutral", "sm")).join("")} · <span class="check-chip ${allowedGlobal ? "ok" : ""}">estop_global ${allowedGlobal ? "可用" : "无权限"}</span> <span class="check-chip ${allowedLocal ? "ok" : ""}">estop_local ${allowedLocal ? "可用" : "无权限"}</span></span>`;
    root.innerHTML = `<div class="modal-backdrop" data-action="backdrop">
      <div class="estop-modal" data-role="modal" role="dialog" aria-modal="true" aria-label="急停控制">
        <div class="estop-head">
          <div class="estop-head-left">
            <div class="estop-emblem">!</div>
            <div>
              <h2 class="estop-title">急停控制</h2>
              <div class="estop-sub">常驻控件 · 任何画面可触发 · 范围按系统设计 §6.2.5 / §10.5：global | dept | touchpoint | task</div>
            </div>
          </div>
          <button type="button" class="modal-close" data-action="close-estop" aria-label="关闭急停面板">×</button>
        </div>
        <div class="estop-statusbar">
          <div class="estop-status-left">
            <span class="dot ${state.estops.length ? "danger" : "ok"}"></span>
            <b>${state.estops.length ? "急停生效中 · " + state.estops.length + " 条（原型模拟）" : "当前无活动急停"}</b>
            <span class="muted">生效记录写 <span class="mono">estop</span> 桶，重启仍生效；解除需显式调用并审计。</span>
          </div>
          ${roleChips}
        </div>
        <div class="estop-body">
          <div class="estop-scopes">
            <div class="estop-section-kicker">选择急停域</div>
            ${scopeCards}
            <div class="alert-inline info" style="margin-top:2px"><span><b>常驻位置：</b> 顶栏右侧“急停”在任何画面均可见；点击后先选范围、看影响预览、填原因并勾选确认，再触发（全局需额外核对）。</span></div>
            ${activeList ? '<div class="estop-section-kicker" style="margin-top:2px">当前活动急停</div>' + activeList : ""}
          </div>
          <div class="estop-preview">
            <div class="row" style="justify-content:space-between;align-items:flex-start">
              <div><div class="estop-section-kicker">影响预览 · ${esc(s.scope)}</div><h3 class="preview-title">${esc(s.label)} · ${esc(sc === "global" ? "全部范围" : estopTargetText(sc, state.estopTarget))}</h3></div>
              ${!allowed ? chip("当前角色无此域权限", "neutral", "sm") : alreadyActive ? chip("已生效", "danger", "sm") : chip("可触发（原型模拟）", "ok", "sm")}
            </div>
            <p class="preview-desc">${esc(s.effect)}</p>
            <div class="preview-metrics">
              <div class="preview-metric"><div class="k">在途任务取消</div><div class="v">${pv.in_flight}<small>个</small></div></div>
              <div class="preview-metric"><div class="k">未决审批取消</div><div class="v">${pv.pending}<small>个</small></div></div>
              <div class="preview-metric"><div class="k">触发策略阻断</div><div class="v">${pv.triggers}<small>条</small></div></div>
            </div>
            <div>
              <div class="card-sub" style="font-weight:700;color:#596579;margin-bottom:3px">受影响在途任务（按 scope / dept_id / touchpoint / task 匹配）</div>
              <div class="affected-list">${affectedRows || '<div class="affected-row"><span class="tiny muted">无匹配在途任务</span></div>'}</div>
            </div>
            <div class="preview-steps">
              <div class="preview-step"><span>①</span><span><b>写状态并审计：</b> 写 <span class="mono">estop</span> 桶 + 审计 <span class="mono">estop/engaged</span>（先写审计，block 模式失败阻断）。</span></div>
              <div class="preview-step"><span>②</span><span><b>信号与阻断：</b> NotifyEstop 向匹配在途工作流发 estop 信号取消任务与未决审批；PrepareStep / 触发器重读急停状态并阻断新执行。</span></div>
              <div class="preview-step"><span>③</span><span><b>恢复：</b> 必须显式解除（<span class="mono">POST /hub/v1/estop/release</span>），写审计 <span class="mono">estop/released</span>；不自动恢复。</span></div>
              <div class="preview-step"><span>④</span><span><b>不做什么：</b> 不删除事件 / 审计 / 态势 / 记忆；不自动重放；不绕过审批或敏感度裁剪。</span></div>
            </div>
            <div class="estop-form">
              <div class="estop-form-row">
                ${targetControl}
                <div class="preview-metric" style="min-width:112px"><div class="k">所需角色</div><div class="v mono" style="font-size:11px">${esc(s.role_key)}</div><div class="tiny muted">${esc(s.roles.join(" / "))}</div></div>
              </div>
              <div>
                <label class="field-label-sm" for="estop-reason">急停原因（必填；不得包含令牌、密钥或凭据）</label>
                <input class="input" id="estop-reason" data-bind="estopReason" type="text" placeholder="例：支付网关写操作异常扩散，先停止自动执行" value="${esc(state.estopReason)}"${allowed ? "" : " disabled"}>
              </div>
              <label class="ack-line"><input type="checkbox" data-bind="estopAck"${state.estopAck ? " checked" : ""}${allowed ? "" : " disabled"}> 我已核对范围、影响任务与解除方式；这是原型模拟，不会影响真实系统</label>
              <div class="estop-actions">
                <span class="tiny muted" id="estop-confirm-hint">请填写急停原因</span>
                <div class="row">
                  <button type="button" class="btn" data-action="close-estop">取消</button>
                  <button type="button" class="btn danger" data-action="trigger-estop" disabled>确认触发急停</button>
                </div>
              </div>
            </div>
          </div>
        </div>
        <div class="estop-foot">
          <span>静态原型 · 假数据 · 不调用真实 API；急停为常驻控件，范围与角色门对齐真实系统。</span>
          <span>审批在急停期间返回 409；接管期间星核仅提供信息、建议与操作单。</span>
        </div>
      </div>
    </div>`;
    updateEstopForm();
  }

  function renderView() {
    switch (state.view) {
      case "map": return renderMap();
      case "todo": return renderTodo();
      case "timeline": return renderTimeline();
      case "touchpoint": return renderTouchpoint();
      case "module": return renderModule();
      case "manage": return renderManage();
      default: return renderMap();
    }
  }

  function renderApp() {
    const app = $("#app");
    app.innerHTML = '<div class="shell">' + renderSidebar() + '<div class="workspace">' + renderTopbar() + renderEstopBanner() + '<main class="content">' + renderView() + "</main></div></div>";
    renderModal();
    syncMapLoop();
  }

  function applyRoute() {
    const h = parseHash();
    state.scenario = h.scenario;
    state.gateOpen = false;
    state.gate = null;
    if (h.view === "estop") {
      state.routeView = "estop";
      state.routeIsEstop = true;
      state.baseView = "map";
      state.view = "map";
      state.param = "";
      state.navKey = "map";
      state.estopOpen = true;
      if (!state.estopTarget) resetEstopTarget();
    } else {
      state.routeView = h.view;
      state.routeIsEstop = false;
      state.estopOpen = false;
      state.view = h.view;
      state.param = h.param;
      state.navKey = navKeyFor(h.view, h.param);
    }
    if (h.view === "module" && h.param === "audit-evidence") {
      if (h.focus) {
        state.auditFocus = h.focus;
        state.lastAuditScenario = state.scenario;
      } else if (state.lastAuditScenario !== state.scenario || !state.auditFocus) {
        state.auditFocus = defaultAuditFor(state.scenario);
        state.lastAuditScenario = state.scenario;
      }
    }
    renderApp();
  }

  function clickAction(el, e) {
    const act = el.dataset.action;
    if (act === "nav") {
      const view = el.dataset.view;
      state.estopOpen = false;
      state.gateOpen = false;
      go(view, state.scenario, el.dataset.param || "");
      return;
    }
    if (act === "scenario") {
      const sc = el.dataset.scenario;
      if (state.routeIsEstop) {
        go("estop", sc);
      } else {
        go(state.view, sc, state.param);
      }
      return;
    }
    if (act === "goto") {
      const view = el.dataset.view;
      const prm = el.dataset.param || "";
      const focus = el.dataset.focus || "";
      let sc = el.dataset.scenario || state.scenario;
      state.estopOpen = false;
      state.gateOpen = false;
      if (view === "map") {
        go("map", sc);
        return;
      }
      if (view === "module" && prm === "audit-evidence" && focus) {
        sc = scenarioForAudit(focus) || sc;
        state.auditFocus = focus;
        state.lastAuditScenario = sc;
        go("module", sc, "audit-evidence", { focus });
        return;
      }
      if (prm && MODULE_MAP[prm]) {
        const sp = el.dataset.scenario || (prm === "situation-memory" ? "a" : prm === "audit-evidence" ? "c" : sc);
        go(view, sp, prm);
        return;
      }
      go(view, sc, prm);
      return;
    }
    if (act === "map-toggle") {
      state.mapPlaying = !state.mapPlaying;
      if (state.mapPlaying) {
        syncMapLoop();
      } else {
        stopMapLoop();
        applyMapFrameDom();
      }
      return;
    }
    if (act === "map-event") {
      const ev = P.map.events.find((x) => x.id === el.dataset.event);
      if (!ev) return;
      const t = ev.target || {};
      if (t.view === "timeline" || t.view === "todo") {
        go(t.view, t.scenario || state.scenario);
      } else if (t.view) {
        go(t.view, t.scenario || state.scenario, t.param || "");
      }
      return;
    }
    if (act === "tp-estop") {
      openEstopFor("touchpoint", el.dataset.tp || "");
      return;
    }
    if (act === "tp-op") {
      const tpId = el.dataset.tp;
      const op = el.dataset.op;
      if (!can(actor(), "ops")) {
        showToast("原型模拟：当前角色缺少 ops 权限，服务端会返回 403");
        return;
      }
      const cur = tpSim(tpId);
      const next = { drained: Boolean(cur.drained), revoked: Boolean(cur.revoked) };
      if (op === "drain") {
        next.drained = true;
        state.tpOps[tpId] = next;
        showToast("原型模拟：已下线 " + tpId + "（drain）；未调用真实系统");
      } else if (op === "revoke") {
        next.revoked = true;
        state.tpOps[tpId] = next;
        showToast("原型模拟：已吊销 " + tpId + " 证书；未调用真实系统");
      } else if (op === "reregister") {
        state.tpOps[tpId] = { drained: false, revoked: false };
        showToast("原型模拟：已重新注册 " + tpId + "；模拟标记已清除，未调用真实系统");
      }
      renderApp();
      return;
    }
    if (act === "open-gate") {
      openGate(el.dataset.gate);
      return;
    }
    if (act === "close-gate") {
      closeGate();
      return;
    }
    if (act === "run-gate") {
      if (!state.gate) return;
      state.gate.report = true;
      const g = P.gates[state.gate.key];
      showToast("原型模拟：eval.Gate " + g.decision + " · " + g.passed + "/" + g.cases + " 用例通过；未调用真实评测服务");
      renderModal();
      return;
    }
    if (act === "publish-gate") {
      if (!state.gate) return;
      const g = P.gates[state.gate.key];
      if (g.decision !== "allowed") {
        showToast("eval.Gate 未通过，不能发布");
        return;
      }
      state.gate.published = true;
      showToast("原型模拟：已发布 " + g.target + "（版本化下发 + 写审计）；未调用真实系统");
      renderModal();
      return;
    }
    if (act === "sim-toast") {
      showToast(el.dataset.msg || "原型模拟：仅界面示意，未调用真实系统");
      return;
    }
    if (act === "open-estop") {
      openEstopRoute();
      return;
    }
    if (act === "close-estop") {
      closeEstop();
      return;
    }
    if (act === "backdrop") {
      if (e.target.closest('[data-role="modal"]')) return;
      if (state.gateOpen) closeGate();
      else closeEstop();
      return;
    }
    if (act === "select-scope") {
      const scope = el.dataset.scope;
      if (!scopeAllowed(scope)) return;
      state.estopScope = scope;
      resetEstopTarget();
      state.estopAck = false;
      renderModal();
      return;
    }
    if (act === "trigger-estop") {
      const s = estopScopeData(state.estopScope);
      if (!scopeAllowed(s.scope)) {
        showToast("原型模拟：当前角色缺少 " + s.role_key + " 权限，服务端会返回 403");
        return;
      }
      const reason = state.estopReason.trim();
      if (!reason) {
        showToast("请填写急停原因");
        return;
      }
      if (!state.estopAck) {
        showToast("请先勾选范围与影响确认");
        return;
      }
      const key = s.scope === "global" ? "global" : s.scope + ":" + state.estopTarget;
      if (state.estops.some((x) => (x.scope === "global" ? "global" : x.scope + ":" + x.target) === key)) {
        showToast("该范围已处于急停生效中");
        return;
      }
      state.estops.push({ scope: s.scope, target: s.scope === "global" ? "" : state.estopTarget, actor: actor().subject, reason, at_ms: NOW });
      state.estopReason = "";
      state.estopAck = false;
      showToast("原型模拟：已触发" + s.label + "（" + estopTargetText(s.scope, state.estopTarget) + "），未调用真实系统");
      renderApp();
      return;
    }
    if (act === "release-estop") {
      const idx = Number(el.dataset.index);
      const rec = state.estops[idx];
      if (rec) {
        state.estops.splice(idx, 1);
        showToast("原型模拟：已记录解除急停（" + scopeLabel(rec.scope) + (rec.target ? " " + rec.target : "") + "），未调用真实系统");
      }
      renderApp();
      return;
    }
    if (act === "open-todo") {
      go("todo", el.dataset.scenario || state.scenario);
      return;
    }
    if (act === "open-timeline") {
      go("timeline", el.dataset.scenario || state.scenario);
      return;
    }
    if (act === "jump-stage") {
      const node = document.getElementById("stage-" + el.dataset.stage);
      if (node) node.scrollIntoView({ behavior: "smooth", block: "start" });
      return;
    }
    if (act === "select-audit") {
      state.auditFocus = el.dataset.audit;
      state.lastAuditScenario = state.scenario;
      go("module", state.scenario, "audit-evidence", { focus: state.auditFocus });
      return;
    }
    if (act === "open-audit-link") {
      const aid = el.dataset.audit;
      const sc = scenarioForAudit(aid) || el.dataset.scenario || state.scenario;
      state.auditFocus = aid;
      state.lastAuditScenario = sc;
      go("module", sc, "audit-evidence", { focus: aid });
      return;
    }
    if (act === "filter-task") {
      state.taskFilter = el.dataset.filter;
      renderApp();
      return;
    }
    if (act === "approve-a") {
      state.aApproved = true;
      state.aRejected = false;
      state.aError = "";
      showToast("原型模拟：已记录 zhou.min 对 " + P.scenarios.a.approval.approval_id + " 的批准（2/2）；未调用真实系统");
      renderApp();
      return;
    }
    if (act === "reject-a") {
      const comment = state.aComment.trim();
      if (!comment) {
        state.aError = "拒绝必须填写理由（ERR_CN_APPROVAL_REASON_REQUIRED）；审批保持 pending，不写审批动作。";
        showToast("拒绝需要填写非空理由（原型校验）");
        renderApp();
        return;
      }
      state.aRejected = true;
      state.aApproved = false;
      state.aError = "";
      showToast("原型模拟：已记录 zhou.min 拒绝（附理由）；任务将 failed/approval_rejected，未调用真实系统");
      renderApp();
      return;
    }
    if (act === "release-takeover") {
      state.bReleased = true;
      showToast("原型模拟：已交还控制权（POST /hub/v1/takeover/release）；自动对账恢复，未调用真实系统");
      renderApp();
      return;
    }
    if (act === "retake-takeover") {
      state.bReleased = false;
      showToast("原型模拟：已重新接管（POST /hub/v1/takeover）；未调用真实系统");
      renderApp();
      return;
    }
    if (act === "record-review") {
      state.cReviewed = true;
      const labelMap = { state_drift: "状态漂移 · 无副作用", new_task: "需新建任务继续", escalate: "升级安全事件" };
      showToast("原型模拟：复核结论已记录（" + (labelMap[state.cConclusion] || state.cConclusion) + "）；不改变原任务终态，未调用真实系统");
      renderApp();
      return;
    }
    if (act === "new-task") {
      showToast("原型模拟：新建任务需要使用新的幂等键；原失败任务不会自动重试，未调用真实系统");
      return;
    }
    if (act === "escalate") {
      showToast("原型模拟：升级安全事件仅作流转示意，未调用真实系统");
      return;
    }
  }

  document.addEventListener("click", (e) => {
    const el = e.target.closest("[data-action]");
    if (!el) return;
    if (el.disabled) return;
    clickAction(el, e);
  });

  document.addEventListener("input", (e) => {
    const el = e.target;
    const bind = el && el.dataset ? el.dataset.bind : "";
    if (!bind) return;
    if (bind === "aComment") {
      state.aComment = el.value;
      if (state.aError) {
        state.aError = "";
        const err = $(".action-error");
        if (err) err.remove();
      }
    } else if (bind === "cComment") {
      state.cComment = el.value;
    } else if (bind === "estopReason") {
      state.estopReason = el.value;
      updateEstopForm();
    }
  });

  document.addEventListener("change", (e) => {
    const el = e.target;
    const bind = el && el.dataset ? el.dataset.bind : "";
    if (!bind) return;
    if (bind === "estopTarget") {
      state.estopTarget = el.value;
      state.estopAck = false;
      renderModal();
    } else if (bind === "estopAck") {
      state.estopAck = el.checked;
      updateEstopForm();
    } else if (bind === "cConclusion") {
      state.cConclusion = el.value;
      renderApp();
    }
  });

  document.addEventListener("keydown", (e) => {
    if (e.key !== "Escape") return;
    if (state.gateOpen) closeGate();
    else if (state.estopOpen) closeEstop();
  });

  window.addEventListener("hashchange", applyRoute);

  if (!location.hash) {
    location.hash = P.meta.home || hashFor("map", "b");
  }
  applyRoute();
})();
