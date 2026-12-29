import { statusTone } from "../components/Badges.js";
import { FUNNEL_LABELS, MANAGE_MAP, MODULE_MAP, VIEW_META } from "../lib/constants.js";
import { isTyping } from "../lib/dom.js";
import { auditPhrase, countdown, eventLabel, humanStatus, remainShort, sensRank, shortText, takeoverTitle } from "../lib/format.js";
import { e } from "../lib/html.js";
import { readOnly } from "./session.js";
import { state } from "./store.js";
import { noteMapLiveItem } from "../views/map/MapView.js";

export function taskById(id) {
  return state.tasks.find((t) => t.task_id === id) || null;
}


export function effectiveApprovalStatus(a) {
  if (!a) return "unknown";
  if (a.status === "pending" && a.expires_at_ms && Number(a.expires_at_ms) <= Date.now()) return "expired";
  return a.status || "unknown";
}


export function receiptsForTask(id) {
  return state.receipts.filter((r) => r.task_id === id);
}


export function approvalsForTask(id) {
  return state.approvals.filter((a) => a.task_id === id);
}


export function auditForTask(id) {
  return (state.audit.records || []).filter((r) => r.task_id === id).sort((a, b) => (b.seq || 0) - (a.seq || 0));
}


export function unknownsForTask(id) {
  return state.unknown.filter((u) => u.task_id === id);
}


export function pendingUnknowns() {
  return state.unknown.filter((u) => u.status === "pending_manual_reconciliation");
}


export function activeTakeoverForTask(taskId) {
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


export function activeTakeoverForTouchpoint(tpId) {
  return state.takeovers.find((r) => r.scope === "touchpoint" && r.target === tpId) || null;
}


export function findEstop(scope, target) {
  return state.estop.find((r) => r.scope === scope && (scope === "global" || r.target === (target || ""))) || null;
}


export function currentCoreId() {
  const b = state.pipeline && state.pipeline.bridge;
  const idn = (state.bridgeAdmin && state.bridgeAdmin.identity) || (b && b.identity) || null;
  return String((idn && idn.core_id) || (b && b.core_id) || (state.pipeline && state.pipeline.core_id) || "");
}


export function currentBridgeId() {
  const b = state.pipeline && state.pipeline.bridge;
  const idn = (state.bridgeAdmin && state.bridgeAdmin.identity) || (b && b.identity) || null;
  return String((idn && idn.bridge_id) || (b && b.bridge_id) || "");
}


export function peerSituationView(p) {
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


export function peerSituationLine(p) {
  const sv = peerSituationView(p);
  if (!sv) return "对端态势 未同步";
  if (sv.trimmed && !sv.counts) return "对端态势 已裁剪";
  const c = sv.counts || {};
  return "对端态势 系统" + (c.systems || 0) + "·实体" + (c.entities || 0) + "·异常" + (c.anomalies || 0) + (sv.trimmed ? "·裁剪" : "");
}


export function todoItems() {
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


export function todoCount() {
  return todoItems().length;
}


export function touchpointViews() {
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


export function tpQuarantined(v) {
  return Boolean((v.reg && v.reg.quarantined) || (v.access && v.access.quarantined));
}


export function tpKindText(v) {
  if (v.reg && v.reg.builtin) return "内置/自锚";
  if (v.access && v.access.builtin) return "内置/自锚";
  return "外部锚";
}


export function bridgeInfo() {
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


export function bridgePeers() {
  const b = bridgeInfo();
  return (b && Array.isArray(b.peers)) ? b.peers : [];
}


export function bridgePeerStateText(p) {
  if (!p) return "—";
  if (p.quarantined) return "已隔离";
  if (p.enabled === false) return "已禁用";
  if (p.connected) return "已连接";
  return "已断开";
}


export function bridgeStateTone(p) {
  if (!p) return "warn";
  if (p.quarantined) return "danger";
  if (p.enabled === false) return "outline";
  if (p.connected) return "ok";
  return "warn";
}


export function bridgeAdminData() {
  return state.bridgeAdmin || {};
}


export function bridgeIdentityView() {
  const ba = bridgeAdminData();
  if (ba.identity && ba.identity.fingerprint) return ba.identity;
  const info = bridgeInfo();
  if (info && info.identity) return info.identity;
  return null;
}


export function bridgePeersAdmin() {
  const ba = bridgeAdminData();
  if (Array.isArray(ba.peers) && (ba.peers.length || ba.enabled)) return ba.peers;
  return bridgePeers();
}


export function tpStatus(v) {
  if (tpQuarantined(v)) return "quarantined";
  if (v.reg && v.reg.connected) return "active";
  if (v.conn && v.conn.state === "active") return "active";
  if (v.access && v.access.status) return v.access.status;
  if (v.reg) return "disconnected";
  return "waiting_registration";
}


export function tpConnected(v) {
  if (tpQuarantined(v)) return false;
  return Boolean((v.reg && v.reg.connected) || (v.conn && v.conn.state === "active") || (v.access && v.access.connected));
}


export function defaultTouchpointId() {
  const list = touchpointViews();
  return list.length ? list[0].id : "";
}


export function selectedModuleId() {
  const id = state.route.param;
  return MODULE_MAP[id] ? id : "events-funnel";
}


export function selectedManageId() {
  const id = state.route.param;
  return MANAGE_MAP[id] ? id : "policy";
}


export function selectedTouchpointId() {
  const list = touchpointViews();
  if (!list.length) return "";
  if (state.route.param && list.some((x) => x.id === state.route.param)) return state.route.param;
  return list[0].id;
}


export function selectedTimelineTask() {
  if (state.route.param) {
    const hit = taskById(state.route.param);
    if (hit) return hit;
  }
  const sorted = state.tasks.slice().sort((a, b) => (b.updated_at_ms || 0) - (a.updated_at_ms || 0));
  return sorted[0] || null;
}


export function moduleTitleForAudit(ev) {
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

export function crumbForRoute() {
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

