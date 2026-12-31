import { api } from "../api/client.js";
import { readOnly } from "./session.js";
import { state } from "./store.js";

let running = false;

const REFRESH_PATHS = {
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
  topology: "/hub/v1/topology",
};

function refreshPaths() {
  const paths = Object.assign({}, REFRESH_PATHS);
  if (state.bridgeUi && state.bridgeUi.tab === "grants" && state.route && state.route.view === "manage" && state.route.param === "bridge" && !readOnly()) {
    paths.bridgeGrants = "/hub/v1/bridge-admin/capability-grants";
  }
  const corr = state.auditAppliedCorrelation ? String(state.auditAppliedCorrelation).trim() : "";
  if (corr) paths.audit = "/hub/v1/audit?limit=300&correlation_id=" + encodeURIComponent(corr);
  return paths;
}

async function fetchSnapshot() {
  const paths = refreshPaths();
  const keys = Object.keys(paths);
  const results = await Promise.allSettled(keys.map((k) => api(paths[k])));
  return { keys, results };
}

function commitSnapshot(keys, results) {
  if (state.mapReplay.enabled) return;
  const failed = [];
  const next = {};
  for (let i = 0; i < keys.length; i += 1) {
    const key = keys[i];
    const res = results[i];
    if (res.status !== "fulfilled") {
      if (res.reason && res.reason.status === 401) return;
      if ((key === "bridgeOverview" || key === "topology") && res.reason && (res.reason.status === 404 || res.reason.code === "ERR_CN_NOT_FOUND")) {
        if (key === "topology") next.topology = { sessions: [], total: 0, available: false };
        continue;
      }
      if (key === "bridgeGrants") {
        next.bridgeGrants = { items: [], loaded: false, error: (res.reason && (res.reason.data && res.reason.data.message || res.reason.message)) || "无权限或加载失败" };
        continue;
      }
      failed.push(key + "(" + ((res.reason && (res.reason.code || res.reason.status)) || "ERR") + ")");
      continue;
    }
    const data = res.value || {};
    if (key === "pipeline") next.pipeline = data;
    else if (key === "events") {
      next.events = data.events || [];
      next.latestSeq = data.latest_seq || 0;
    } else if (key === "tasks") next.tasks = data.tasks || [];
    else if (key === "approvals") next.approvals = data.approvals || [];
    else if (key === "unknown") next.unknown = data.unknown_queue || [];
    else if (key === "audit") next.audit = data;
    else if (key === "situation") {
      next.situationDetail = data;
      next.situation = data.situation || {};
    } else if (key === "memories") next.memories = data.memories || [];
    else if (key === "estop") next.estop = data.estop || [];
    else if (key === "takeover") next.takeovers = data.takeovers || [];
    else if (key === "receipts") next.receipts = data.receipts || [];
    else if (key === "registry") {
      next.registry = { touchpoints: data.touchpoints || [], touchpoint_access: data.touchpoint_access || null };
    } else if (key === "bridgeOverview") {
      next.bridgeAdmin = {
        enabled: data.enabled !== false,
        identity: data.identity || null,
        peers: Array.isArray(data.peers) ? data.peers : [],
        invitations: Array.isArray(data.invitations) ? data.invitations : [],
        requests: Array.isArray(data.requests) ? data.requests : [],
        joins: Array.isArray(data.joins) ? data.joins : [],
        connected_peers: data.connected_peers || 0,
        quarantined_peers: data.quarantined_peers || [],
        can_ops: Boolean(data.can_ops),
        can_approve: Boolean(data.can_approve),
        federation: data.federation || { enabled: false, default_mode: "legacy" },
        key_rotation: data.key_rotation || {},
      };
    } else if (key === "bridgeGrants") {
      next.bridgeGrants = { items: Array.isArray(data.grants) ? data.grants : [], loaded: true, error: "" };
    } else if (key === "topology") {
      next.topology = { sessions: Array.isArray(data.sessions) ? data.sessions : [], total: Number(data.total || 0), available: true };
    }
  }
  if (!state.selectedReceiptId && next.receipts && next.receipts.length > 0) next.selectedReceiptId = next.receipts[0].receipt_id;
  if (next.audit && next.audit.records && next.audit.records.length > 0) {
    const ids = new Set(next.audit.records.map((r) => r.audit_id));
    if (state.auditFocus && !ids.has(state.auditFocus)) next.auditFocus = "";
  }
  next.loaded = true;
  next.loadErrors = failed;
  Object.assign(state, next);
}

export async function refreshNow() {
  if (!state.token || state.mapReplay.enabled) return;
  if (running) {
    state.pendingRefresh = true;
    return;
  }
  running = true;
  state.refreshing = true;
  try {
    while (state.token && !state.mapReplay.enabled) {
      state.pendingRefresh = false;
      const { keys, results } = await fetchSnapshot();
      if (!state.token || state.mapReplay.enabled) break;
      commitSnapshot(keys, results);
      if (!state.pendingRefresh) break;
    }
  } finally {
    running = false;
    state.refreshing = false;
    state.pendingRefresh = false;
  }
}

export function scheduleRefreshSoon() {
  if (!state.token || !state.autoRefresh || state.mapReplay.enabled) return;
  if (state.refreshSoonTimer) return;
  state.refreshSoonTimer = window.setTimeout(() => {
    state.refreshSoonTimer = null;
    refreshNow();
  }, 120);
}

export function stopTimers() {
  if (state.pollTimer) { window.clearInterval(state.pollTimer); state.pollTimer = null; }
  if (state.refreshSoonTimer) { window.clearTimeout(state.refreshSoonTimer); state.refreshSoonTimer = null; }
  if (state.wsReconnectTimer) { window.clearTimeout(state.wsReconnectTimer); state.wsReconnectTimer = null; }
}

export function startTimers() {
  stopTimers();
  state.pollTimer = window.setInterval(() => {
    if (state.token && state.autoRefresh && !state.refreshing) refreshNow();
  }, 2000);
}
