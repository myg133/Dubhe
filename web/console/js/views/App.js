import { openEstopModal } from "../actions/estop.js";
import { actionButton, readOnlyBanner } from "../components/Primitives.js";
import { MANAGE_PAGES, MODULES } from "../lib/constants.js";
import { scopeText, takeoverTitle } from "../lib/format.js";
import { e, html, useEffect, useReducer } from "../lib/html.js";
import { applyRoute, navigateRoute } from "../state/router.js";
import { crumbForRoute, currentBridgeId, currentCoreId, selectedManageId, selectedModuleId, selectedTouchpointId, todoCount, touchpointViews, tpKindText, tpStatus } from "../state/selectors.js";
import { logout, readOnly } from "../state/session.js";
import { state, useStore } from "../state/store.js";
import { showToast } from "../state/ui.js";
import { refreshNow } from "../state/refresh.js";
import { chip } from "../components/Badges.js";
import { renderBridgeModal } from "./bridge/BridgeModals.js";
import { renderManage } from "./manage/ManageView.js";
import { MapView } from "./map/MapView.js";
import { renderGateModal } from "./modals/GateModal.js";
import { renderEstopModal } from "./modals/EstopModal.js";
import { renderModule } from "./modules/ModulesView.js";
import { LoginView } from "./LoginView.js";
import { renderTimeline } from "./TimelineView.js";
import { renderTodo } from "./TodoView.js";
import { renderTouchpoint } from "./TouchpointView.js";

function navActive(view, param) {
  const cur = state.route.view;
  if (view !== cur) return false;
  if (view === "todo" || view === "timeline" || view === "map") return true;
  let activeParam = state.route.param || "";
  if (view === "touchpoint") activeParam = selectedTouchpointId();
  if (view === "module") activeParam = selectedModuleId();
  if (view === "manage") activeParam = selectedManageId();
  return param === activeParam;
}

function navButton(route, param, label, opts) {
  const o = opts || {};
  return html`<button type="button" class=${"nav-link" + (navActive(route, param) ? " active" : "")} id=${o.id || null}
    title=${o.title || null} data-route=${route} data-param=${param} data-audit-id=""
    onClick=${(ev) => { if (ev.currentTarget.disabled) return; navigateRoute(route, param, ""); }}>
    ${o.dot ? html`<span class=${"nav-dot " + o.dot}></span>` : null}
    <span class="nl-text">${label}</span>
    ${o.count !== undefined ? html`<span class=${"nav-count" + (o.count > 0 ? " hot" : "")} id=${o.countId || null}>${String(o.count)}</span>` : null}
  </button>`;
}

function currentView() {
  switch (state.route.view) {
    case "map": return e(MapView, null);
    case "todo": return renderTodo();
    case "timeline": return renderTimeline();
    case "touchpoint": return renderTouchpoint();
    case "module": return renderModule();
    case "manage": return renderManage();
    default: return e(MapView, null);
  }
}

function identityChip() {
  const identity = state.identity;
  if (!identity) return null;
  const subject = identity.subject || "unknown";
  return html`
    <div class="avatar">${subject.slice(0, 1).toUpperCase()}</div>
    <div class="identity-text">
      <div class="identity-name">${subject + (readOnly() ? " · 只读" : "")}</div>
      <div class="identity-role">${(Array.isArray(identity.roles) ? identity.roles.join(" / ") : "") || "无角色"} · ${identity.dept_id || "无部门"}</div>
    </div>
    <span class=${"sens-pill" + (readOnly() ? " readonly" : "")}>${"上限 " + (identity.max_sensitivity || "S0")}</span>
  `;
}

function estopBannerBody() {
  const left = e("div", { class: "row wrap" },
    state.estop.length > 0 ? chip("急停生效中 " + state.estop.length, "danger") : null,
    state.estop.length > 0 ? e("span", null, state.estop.map((r) => "[" + scopeText(r.scope) + (r.target ? " " + r.target : "") + "] " + (r.reason || "")).join("；") + " — 自动执行与主动触发已阻断") : null,
    state.takeovers.length > 0 ? chip("手动接管中 " + state.takeovers.length, "violet") : null,
    state.takeovers.length > 0 ? e("span", null, state.takeovers.map((r) => "[" + takeoverTitle(r) + "]").join("；") + " — 自动执行与主动触发已暂停") : null
  );
  return [left, !readOnly() ? actionButton("查看 / 解除", "open-estop", null, { sm: true, cls: "danger" }) : null];
}

function governanceBannerBody() {
  const alerts = state.pipeline && Array.isArray(state.pipeline.governance_alerts) ? state.pipeline.governance_alerts : [];
  if (!alerts.length) return null;
  const critical = alerts.some((a) => a.severity === "critical");
  const items = alerts.slice(0, 6).map((a) => e("div", { class: "gov-item" }, e("b", null, a.title || a.kind || "治理告警"), a.detail ? " · " + a.detail : ""));
  if (alerts.length > 6) items.push(e("div", { class: "gov-item" }, "另有 " + (alerts.length - 6) + " 条治理告警，请查看管理与审计记录。"));
  return { critical, chipNode: chip("治理告警 " + alerts.length, critical ? "danger" : "warn"), listNode: e("div", { class: "gov-list" }, items) };
}

export function App() {
  useStore();
  const [, tick] = useReducer((x) => x + 1, 0);
  useEffect(() => {
    const timer = setInterval(() => {
      if (state.token) tick();
    }, 1000);
    return () => clearInterval(timer);
  }, []);
  useEffect(() => {
    const onHash = () => applyRoute();
    window.addEventListener("hashchange", onHash);
    return () => window.removeEventListener("hashchange", onHash);
  }, []);
  useEffect(() => {
    const el = document.getElementById("view-root");
    if (el) el.scrollTop = 0;
  }, [state.routeEpoch]);
  const tokenOn = Boolean(state.token);
  const cr = crumbForRoute();
  const identity = state.identity;
  const cid = currentCoreId();
  const bid = currentBridgeId();
  const tpList = touchpointViews();
  const todoN = todoCount();
  const ga = state.ui.globalAlert;
  const toast = state.ui.toast;
  const gov = governanceBannerBody();
  const estopActive = state.estop.length > 0 || state.takeovers.length > 0;
  const estopRow = estopBannerBody();
  const modalNode = state.modal ? (state.modal.type === "estop" ? renderEstopModal() : state.modal.type === "gate" ? renderGateModal() : String(state.modal.type || "").startsWith("bridge-") ? renderBridgeModal() : null) : null;
  const busyOn = state.busy && Object.keys(state.busy).some((k) => Boolean(state.busy[k]));
  const viewNode = tokenOn ? currentView() : null;
  return html`
    <div id="toast" class=${"toast " + (toast ? toast.kind : "")} hidden=${!toast}>${toast ? toast.msg : ""}</div>
    <section id="session-restore" class="login-view" hidden=${!state.sessionRestoring}>
      <div class="login-card">
        <div class="brand-mark large">枢</div>
        <h1>天枢 · Dubhe 运行控制台</h1>
        <p class="login-sub">正在恢复本标签页会话…</p>
      </div>
    </section>
    <${LoginView} />
    <div id="app-view" class="shell" hidden=${!tokenOn} data-busy=${busyOn ? "true" : "false"} data-refreshing=${state.refreshing ? "true" : "false"}>
      <aside class="sidebar">
        <div class="brand">
          <div class="brand-mark">枢</div>
          <div>
            <div class="brand-name">天枢 · DUBHE</div>
            <div class="brand-sub">运行控制台 · RUNTIME</div>
          </div>
        </div>
        <nav class="sidebar-nav" id="sidebar-nav">
          <div class="nav-group-title">入口</div>
          <div class="nav-compact">
            ${navButton("todo", "", "待我处理", { id: "nav-todo", dot: "warn", count: todoN, countId: "nav-todo-count" })}
            ${navButton("timeline", "", "任务时间线", { dot: "info" })}
          </div>
          <div class="nav-layer-sep"></div>
          <div class="nav-group-title">总图 <span>L1</span></div>
          <div class="nav-compact">
            ${navButton("map", "", "总图大屏", { id: "nav-map", dot: "ok" })}
          </div>
          <div class="nav-layer-sep"></div>
          <div class="nav-group-title">组件与模块 <span>L2</span></div>
          <div class="nav-subtitle">星锚</div>
          <div class="nav-compact" id="nav-touchpoints">
            ${tpList.length ? tpList.map((v) => {
              const st = tpStatus(v);
              const dot = st === "active" ? "ok" : st === "rejected" ? "danger" : "warn";
              const baseLabel = v.reg && v.reg.touchpoint_id ? v.reg.touchpoint_id : v.id;
              const label = tpKindText(v) === "内置/自锚" ? baseLabel + " · 内置/自锚" : baseLabel;
              return html`<button type="button" class=${"nav-link" + (navActive("touchpoint", v.id) ? " active" : "")} title=${v.id} data-route="touchpoint" data-param=${v.id} data-audit-id=""
                onClick=${(ev) => { if (ev.currentTarget.disabled) return; navigateRoute("touchpoint", v.id, ""); }}>
                <span class=${"nav-dot " + dot}></span><span class="nl-text">${label}</span>
              </button>`;
            }) : html`<div class="tiny muted">暂无星锚（等待注册）</div>`}
          </div>
          <div class="nav-subtitle">模块</div>
          <div class="nav-compact" id="nav-modules">
            ${MODULES.map((m) => html`<button type="button" class=${"nav-link" + (navActive("module", m.id) ? " active" : "")} title=${m.tagline} data-route="module" data-param=${m.id} data-audit-id=""
              onClick=${(ev) => { if (ev.currentTarget.disabled) return; navigateRoute("module", m.id, ""); }}><span class="nl-text">${m.name}</span></button>`)}
          </div>
          <div class="nav-layer-sep"></div>
          <div class="nav-group-title">管理与配置 <span>L3</span></div>
          <div class="nav-compact" id="nav-manage">
            ${MANAGE_PAGES.map((m) => html`<button type="button" class=${"nav-link" + (navActive("manage", m.id) ? " active" : "")} title=${m.desc} data-route="manage" data-param=${m.id} data-audit-id=""
              onClick=${(ev) => { if (ev.currentTarget.disabled) return; navigateRoute("manage", m.id, ""); }}><span class="nl-text">${m.name}</span></button>`)}
          </div>
        </nav>
        <div class="sidebar-foot">
          <div class=${"ws-status " + (state.wsKind || "")} id="ws-status"><span class="dot"></span><span id="ws-status-text">${state.wsText}</span></div>
        </div>
      </aside>
      <div class="workspace">
        <header class="topbar">
          <div class="topbar-left">
            <div class="page-title" id="view-title">${cr.title}</div>
            <div class="core-chip" id="core-identity" data-core-id=${cid} title=${cid ? ("当前星核 " + cid + (bid ? " · 星桥 " + bid : "")) : "当前星核未标识"}>
              <span class="core-k">星核</span><b class="core-id mono">${cid || "未标识"}</b>
            </div>
          </div>
          <div class="topbar-meta">
            <button type="button" class="btn sm primary" id="map-home-btn" hidden=${state.route.view === "map"} title="返回第一层 · 总图大屏"
              data-route="map" data-param="" data-audit-id="" onClick=${(ev) => { if (ev.currentTarget.disabled) return; navigateRoute("map", "", ""); }}>← 总图大屏</button>
            <button type="button" class=${"todo-pill" + (todoN === 0 ? " clear" : "")} id="todo-pill" title="跨层常驻入口：待我处理"
              data-route="todo" data-param="" data-audit-id="" onClick=${(ev) => { if (ev.currentTarget.disabled) return; navigateRoute("todo", "", ""); }}><span>待我处理</span><span class="n" id="todo-pill-count">${String(todoN)}</span></button>
            <label class="toggle"><input id="auto-refresh" type="checkbox" checked=${state.autoRefresh}
              onChange=${(ev) => { state.autoRefresh = ev.target.checked; if (state.autoRefresh && state.token) refreshNow(); }} /><span>自动刷新</span></label>
            <button id="manual-refresh" type="button" class="btn sm" onClick=${() => { if (state.token) refreshNow(); }}>刷新</button>
            <div id="identity-chip" class="identity-chip">${identityChip()}</div>
            <button id="estop-open-btn" type="button" class=${"estop-btn" + (state.estop.length > 0 ? " active" : "")} aria-label="打开急停控制"
              disabled=${readOnly()} title=${readOnly() ? "auditor 只读视图不含急停" : "打开急停控制（全局 / 域 / 星锚 / 任务）"}
              onClick=${() => { if (readOnly()) { showToast("auditor 只读视图不含急停入口", "error"); return; } openEstopModal("global", ""); }}>
              <span class="estop-ico">!</span>
              <span class="estop-text"><b>急停</b><span>全局 / 域 / 星锚 / 任务</span></span>
              <span class="estop-count" id="estop-count" hidden=${state.estop.length === 0}>${String(state.estop.length)}</span>
            </button>
            <button id="logout-btn" type="button" class="btn sm ghost danger" onClick=${() => logout("")}>退出</button>
          </div>
        </header>
        <div id="global-alert" class=${"alert " + (ga ? ga.kind : "error") + (ga ? "" : " hidden")} hidden=${!ga}>${ga ? ga.msg : ""}</div>
        <div id="estop-banner" class=${"estop-banner" + (estopActive && state.estop.length === 0 ? " takeover" : "")} hidden=${!estopActive}>
          ${estopActive ? estopRow : ""}
        </div>
        <div id="governance-banner" class=${"governance-banner" + (gov && gov.critical ? " critical" : "")} hidden=${!gov}>${gov ? gov.chipNode : ""}${gov ? gov.listNode : ""}</div>
        <main id="view-root" class="content">
          ${tokenOn ? readOnlyBanner() : null}
          ${tokenOn && state.loadErrors && state.loadErrors.length ? html`<div class="alert warn" id="load-error-banner">${"部分数据加载失败（" + state.loadErrors.slice(0, 4).join("，") + (state.loadErrors.length > 4 ? "…" : "") + "）；当前已显示静态拓扑与可用快照，请确认星门网关地址与页面同源（控制台 REST 仅支持同源）并点击刷新重试。"}</div>` : null}
          ${viewNode}
        </main>
      </div>
    </div>
    <div id="modal-root">${modalNode}</div>
  `;
}

