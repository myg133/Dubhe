import { badge } from "../../components/Badges.js";
import { routeButton } from "../../components/Primitives.js";
import { fmtWhen, humanStatus, shortText, transportText } from "../../lib/format.js";
import { e, h, svgEl } from "../../lib/html.js";
import { bridgeInfo, bridgePeerStateText, bridgePeers, effectiveApprovalStatus, peerSituationLine, pendingUnknowns, taskById, touchpointViews, tpConnected, tpQuarantined, tpStatus } from "../../state/selectors.js";
import { routeAttrs } from "../../state/router.js";
import { state } from "../../state/store.js";
import { mapLatestEvent } from "./MapView.js";

export const TOPO_W = 1010;

export const TOPO_BASE_H = 540;

export const TOPO_SIZES = { core: [148, 154], anchor: [152, 86], system: [172, 86], bridge: [150, 86], peer: [190, 80], gateway: [150, 86], session: [190, 78] };


export function topoNodeKeyFor(type, id) {
  return type + ":" + id;
}


export function topoPeerKey(p, idx) {
  return String((p && (p.peer_id || p.bridge_id || p.core_id)) || ("peer-" + idx));
}


export function topoHealthLabel(s) {
  if (s === "anomaly") return "异常";
  if (s === "isolated") return "隔离";
  if (s === "stale") return "过期";
  return "正常";
}


export function topoAnchorHealth(v) {
  if (tpQuarantined(v)) return "isolated";
  const builtin = Boolean((v.reg && v.reg.builtin) || (v.access && v.access.builtin));
  if (!builtin && v.access && v.access.whitelisted === false) return "isolated";
  if (!tpConnected(v)) return "anomaly";
  return "ok";
}


export function topoSystemHealth(sys, quarantined, anomalies, freshAnomalies) {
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


export function topoSessionType(t) {
  const map = { web: "网页端", desktop: "桌面端", cli: "命令行", ide: "IDE", a2a: "A2A", im: "IM", other: "其他" };
  return map[String(t || "").toLowerCase()] || (t || "会话");
}


export function mapPathForEvent(ev) {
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


export function mapPathForGateway() {
  const list = (state.topology && state.topology.sessions) || [];
  const own = state.sessionId ? String(state.sessionId).slice(0, 10) : "";
  const pick = list.find((s) => s && s.ref === own) || list[0] || null;
  if (pick) return { key: "gateway", nodes: ["sess:" + pick.ref, "gateway", "core"], edges: ["north:" + pick.ref, "trunk:gateway"] };
  return { key: "gateway", nodes: ["gateway", "core"], edges: ["trunk:gateway"] };
}


export function mapPathForItem(item) {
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


export function mapCorePath() {
  return { key: "core", nodes: ["core"], edges: [] };
}


export function buildMapTopology() {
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
      topoAvailable ? ("北向入口 · 会话 " + (sessionTotal || shownSessions.length || 0)) : "北向入口 · 本会话在线",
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


export function topoEdgeD(e) {
  if (e.side) {
    const midX = 196;
    return "M " + e.x1 + " " + e.y1 + " C " + midX + " " + e.y1 + " " + midX + " " + e.y2 + " " + e.x2 + " " + e.y2;
  }
  const dir = e.x2 >= e.x1 ? 1 : -1;
  const dx = Math.max(16, Math.abs(e.x2 - e.x1) * 0.45) * dir;
  return "M " + e.x1 + " " + e.y1 + " C " + (e.x1 + dx) + " " + e.y1 + " " + (e.x2 - dx) + " " + e.y2 + " " + e.x2 + " " + e.y2;
}


export function topoGlyphEl(health, cx, cy) {
  if (health === "anomaly") return svgEl("rect", { class: "topo-glyph glyph-anomaly", x: cx - 4, y: cy - 4, width: 8, height: 8, transform: "rotate(45 " + cx + " " + cy + ")", fill: "#d85454" });
  if (health === "stale") return svgEl("path", { class: "topo-glyph glyph-stale", d: "M " + cx + " " + (cy - 4.5) + " L " + (cx + 4.5) + " " + (cy + 4) + " L " + (cx - 4.5) + " " + (cy + 4) + " Z", fill: "#d09c3c" });
  if (health === "isolated") return svgEl("rect", { class: "topo-glyph glyph-isolated", x: cx - 4, y: cy - 4, width: 8, height: 8, fill: "none", stroke: "#9a7be0", "stroke-width": "1.8" });
  return svgEl("circle", { class: "topo-glyph glyph-ok", cx: cx, cy: cy, r: 4, fill: "#34a877" });
}


export function topoOverlapCount(model) {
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


export function topoNodeEl(n, activeNodes) {
  const size = TOPO_SIZES[n.type] || [150, 86];
  const w = size[0], h = size[1];
  const x = n.cx - w / 2, y = n.cy - h / 2;
  const attrs = {
    class: "topo-node node-" + n.type + " health-" + n.health + (activeNodes.has(n.key) ? " flowing" : "") + ((n.type === "bridge" && state.flashNodes["bridge:" + n.id]) || (n.type === "anchor" && state.flashNodes["tp:" + n.id]) ? " flash" : ""),
    "data-node-key": n.key, "data-node-type": n.type, "data-node-id": n.id,
    "data-health": n.health, "data-glyph": n.health, "data-anomalies": String(n.anomalies || 0)
  };
  if (n.type === "bridge") attrs["data-map-node"] = "bridge:" + n.id;
  else if (n.type === "anchor") attrs["data-map-node"] = "tp:" + n.id;
  if (n.route) {
    Object.assign(attrs, routeAttrs(n.route.view, n.route.param || ""));
    attrs.tabindex = "0";
    attrs.role = "button";
  }
  const kids = [];
  kids.push(svgEl("rect", { class: "topo-box", x: x, y: y, width: w, height: h, rx: 12 }));
  const bw = 16 + n.badge.length * 11.4;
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


export function mapLegendEl() {
  const states = [["ok", "正常"], ["anomaly", "异常"], ["stale", "过期"], ["isolated", "隔离"]];
  const edges = [["south", "南向关系"], ["federal", "联邦关系"], ["north", "北向关系"], ["self", "自锚关系"], ["dependency", "依赖"]];
  return e("div", { class: "map-legend" },
    e("div", { class: "map-legend-row" }, ...states.map(([k, text]) => e("span", { class: "map-legend-item" }, e("i", { class: "lg-dot lg-glyph glyph-" + k, "data-health": k }), e("span", null, text)))),
    e("div", { class: "map-legend-row" }, ...edges.map(([k, text]) => e("span", { class: "map-legend-item" }, e("i", { class: "lg-line edge-" + k, "data-edge-type": k }), e("span", null, text))))
  );
}


export function mapDrillsEl() {
  const defs = [
    ["事件漏斗", "module", "events-funnel"], ["任务编排", "module", "orchestration"], ["审批", "module", "approval"],
    ["命令回执", "module", "command-receipt"], ["对账与结果判定", "module", "reconcile-unknown"],
    ["态势与记忆", "module", "situation-memory"], ["审计与证据", "module", "audit-evidence"], ["存储与注册表", "module", "storage-runtime"]
  ];
  return e("div", { class: "map-drills" }, ...defs.map(([label, view, param]) => routeButton(label, view, param, { sm: true })));
}

