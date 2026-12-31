import { openEstopModal } from "../actions/estop.js";
import { MANAGE_MAP, MODULE_MAP } from "../lib/constants.js";
import { state } from "./store.js";
import { defaultTouchpointId } from "./selectors.js";
import { readOnly } from "./session.js";

export function parseHash() {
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

export function routeHash(view, param) {
  if (view === "map") return "#/map";
  if (view === "todo") return param ? "#/todo/" + encodeURIComponent(param) : "#/todo";
  if (view === "timeline") return param ? "#/timeline/" + encodeURIComponent(param) : "#/timeline";
  if (view === "touchpoint") return "#/touchpoint/" + encodeURIComponent(param || "");
  if (view === "module") return "#/module/" + encodeURIComponent(param || "events-funnel");
  if (view === "manage") return "#/manage/" + encodeURIComponent(param || "policy");
  return "#/map";
}

export function go(view, param) {
  const h = routeHash(view, param || "");
  if (location.hash === h) {
    applyRoute();
    return;
  }
  location.hash = h;
}

export function applyRoute() {
  const parsed = parseHash();
  if (parsed.view !== "todo" || !parsed.param || (state.todoNotice && parsed.param !== state.todoNotice.to)) state.todoNotice = null;
  if (parsed.view !== "timeline" || state.route.view !== "timeline" || state.route.param !== parsed.param) state.timelineStage = "";
  state.route = { view: parsed.view, param: parsed.param };
  state.routeEpoch = (state.routeEpoch || 0) + 1;
  if (parsed.pendingEstop) {
    if (!readOnly()) openEstopModal("global", "");
  }
  if (state.modal && state.modal.type === "gate" && parsed.view !== "manage") state.modal = null;
}

export function navigateRoute(view, param, auditId) {
  if (view === "module" && param === "audit-evidence" && auditId) {
    state.auditFocus = auditId;
    state.auditFilter = { event_type: "", task_id: "", keyword: "" };
    state.auditAppliedCorrelation = "";
    state.auditCorrelationInput = "";
  }
  if (state.modal && state.modal.type === "gate") state.modal = null;
  go(view, param || "");
}

export function routeAttrs(view, param, opts) {
  const o = opts || {};
  const dataset = { route: view, param: param || "", auditId: o.auditId || "" };
  return {
    dataset,
    onClick: (ev) => {
      if (ev.currentTarget && ev.currentTarget.disabled) return;
      navigateRoute(view, param || "", o.auditId || "");
    },
  };
}
