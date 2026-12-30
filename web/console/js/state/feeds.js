import { statusTone } from "../components/Badges.js";
import { FUNNEL_LABELS } from "../lib/constants.js";
import { e } from "../lib/html.js";
import { isTyping } from "../lib/dom.js";
import { auditPhrase, eventLabel, fmtWhen, humanStatus, shortText } from "../lib/format.js";
import { taskById } from "./selectors.js";
import { state } from "./store.js";
import { noteMapLiveItem } from "../views/map/MapView.js";

export function eventHuman(ev) {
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


export function auditToFeed(r, source) {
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
    noise: ev === "degradation" || (ev === "auth" && dec === "allowed")
  };
}


export function historyFeed() {
  const recs = (state.audit.records || []).slice().sort((a, b) => (b.seq || 0) - (a.seq || 0)).slice(0, 30);
  return recs.map((r) => auditToFeed(r, "hist")).filter((it) => !it.noise);
}


export function eventFeedItem(ev, source) {
  const ts = ev.occurred_at_ms || ev.received_at_ms || 0;
  const isHigh = String(ev.priority || "").toUpperCase() === "HIGH";
  const src = source || "event";
  return {
    id: (src === "replay" ? "replay-" : "evt-") + (ev.seq || ev.event_id || ts),
    ts,
    kind: "事件",
    title: eventHuman(ev),
    type: "",
    ref: "",
    from: ev.source || "事件源",
    to: ev.touchpoint_id || "星核",
    status: (isHigh ? "高优先级" : "普通") + " · " + (ev.sensitivity || "—") + (ev.trimmed ? " · 已裁剪" : ""),
    tone: isHigh ? "warn" : "info",
    source: src,
    taskId: "",
    link: { view: "module", param: "events-funnel" },
    nodes: ["events-funnel"]
  };
}


export function eventsFeed() {
  const list = (state.events || []).slice().sort((a, b) => (b.seq || 0) - (a.seq || 0)).slice(0, 12);
  return list.map((ev) => eventFeedItem(ev, "event"));
}


export function replayFeedItems(events, cursor) {
  const played = (events || []).slice(0, Math.max(0, Number(cursor) || 0));
  return played.slice(-10).reverse().map((ev) => eventFeedItem(ev, "replay"));
}


export function feedItems() {
  const live = state.wsFeed.filter((it) => !it.noise).slice(0, 40);
  const hist = historyFeed();
  const evts = eventsFeed();
  const merged = live.concat(hist, evts);
  merged.sort((a, b) => (b.ts || 0) - (a.ts || 0));
  return merged.slice(0, 10);
}


export function recordSubscriptionPush(p) {
  const topic = p.topic || "";
  const d = p.data || {};
  const now = Date.now();
  let item = null;
  if (topic === "funnel") {
    const name = d.name || "funnel";
    const val = d.value;
    const delta = Number(d.delta || 0);
    if (!state.mapReplay.enabled && state.pipeline && state.pipeline.funnel) state.pipeline.funnel[name] = val;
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


export function recordProtocolPush(type, p) {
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


const flashTimers = new Map();

export function flashMapNodes(ids) {
  for (const id of ids || []) {
    const key = String(id);
    state.flashNodes[key] = Date.now();
    const prev = flashTimers.get(key);
    if (prev) clearTimeout(prev);
    flashTimers.set(key, setTimeout(() => {
      delete state.flashNodes[key];
      flashTimers.delete(key);
    }, 1300));
  }
}

export function applyLivePush(item) {
  state.wsFeed.unshift(item);
  if (state.wsFeed.length > 60) state.wsFeed.length = 60;
  state.wsPushCount += 1;
  state.wsLastPushAt = item.ts;
  noteMapLiveItem(item);
  if (state.token && state.route.view === "map" && !isTyping()) {
    if (!item.noise) flashMapNodes(item.nodes || []);
  }
}

export function pushFeed(item) {
  item.id = item.id || "ws-" + (++state.wsFeedSeq);
  item.ts = item.ts || Date.now();
  item.source = "ws";
  if (state.mapReplay.enabled) {
    const buf = state.mapReplay.buffer;
    buf.push(item);
    if (buf.length > 60) buf.splice(0, buf.length - 60);
    return;
  }
  applyLivePush(item);
}
