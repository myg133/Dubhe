import { chip } from "../../components/Badges.js";
import { card } from "../../components/Primitives.js";
import { fmtWhen, transportText } from "../../lib/format.js";
import { e, h, svgEl, useEffect, useRef } from "../../lib/html.js";
import { go } from "../../state/router.js";
import { bridgeInfo, bridgePeers, effectiveApprovalStatus, touchpointViews, tpConnected } from "../../state/selectors.js";
import { eventHuman, feedItems } from "../../state/feeds.js";
import { state } from "../../state/store.js";
import { TOPO_BASE_H, TOPO_W, buildMapTopology, mapCorePath, mapDrillsEl, mapLegendEl, mapPathForEvent, mapPathForItem, topoEdgeD, topoNodeEl, topoOverlapCount } from "./MapTopology.js";

export function mapIsSilent() {
  const recent = state.wsFeed.filter((it) => !it.noise && it.ts && (Date.now() - it.ts) <= 300000);
  return Boolean(state.loaded) && recent.length === 0;
}


export function mapLatestEvent() {
  const list = (state.events || []).slice().sort((a, b) => Number(a.seq || 0) - Number(b.seq || 0));
  return list.length ? list[list.length - 1] : null;
}


export function enqueueMapPulse(path, source) {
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


export function scheduleMapPulseNext(delay) {
  if (state.mapPulse.timer) return;
  state.mapPulse.timer = window.setTimeout(() => {
    state.mapPulse.timer = null;
    startNextMapPulse();
  }, Math.max(0, delay || 0));
}


export function startNextMapPulse() {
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
  state.mapPulse.timer = window.setTimeout(() => {
    state.mapPulse.timer = null;
    state.mapPulse.active = null;
    if (state.mapPulse.queue.length) scheduleMapPulseNext(120);
  }, 1250);
}


export function noteMapLiveItem(item) {
  if (!item || item.noise) return;
  state.mapPulse.lastLiveAt = Date.now();
  if (state.route.view !== "map") return;
  const path = mapPathForItem(item);
  if (path) enqueueMapPulse(path, "live");
}


export function noteNewMapEvents() {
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


export function mapReplayCandidates() {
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


export function startMapReplay() {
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


export function stopMapAnimation() {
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


export function renderTopologySvg(model, active, viewBox, handlers) {
  const hd = handlers || {};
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
  return svgEl("svg", {
    id: "map-topology-svg", viewBox: viewBox || ("0 0 " + model.W + " " + model.H),
    role: "img", "aria-label": "星核关系拓扑", preserveAspectRatio: "xMidYMid meet",
    "data-base-h": String(model.H), "data-overlap": String(topoOverlapCount(model)),
    "data-nodes": String(model.nodes.length), "data-edges": String(model.edges.length),
    onWheel: hd.onWheel, onPointerDown: hd.onPointerDown, onPointerMove: hd.onPointerMove,
    onPointerUp: hd.onPointerUp, onPointerCancel: hd.onPointerCancel
  }, defs, svgEl("g", { class: "topo-edges" }, edgeNodes), svgEl("g", { class: "topo-labels" }, labels), svgEl("g", { class: "topo-nodes" }, nodeEls));
}

export function MapView() {
  const dragRef = useRef(null);
  useEffect(() => {
    if (state.route.view !== "map") return undefined;
    startMapReplay();
    return () => { stopMapAnimation(); };
  }, [state.route.view, state.loaded]);
  useEffect(() => {
    noteNewMapEvents();
  }, [state.latestSeq, state.loaded]);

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
    snapCard("最近事件回放", loaded ? (latestEventTs ? fmtWhen(latestEventTs) : "暂无事件") : "加载中…", loaded ? (latestEvent ? eventHuman(latestEvent) : "暂无事件") + " · 回放 " + items.length + " 条 · 最近事件 ↓" : "", () => { const t = document.getElementById("map-feed-table"); if (t) t.scrollIntoView({ behavior: "smooth", block: "start" }); })
  );
  const model = buildMapTopology();
  const active = state.mapPulse && state.mapPulse.active;
  const zoom = Math.max(0.75, Math.min(2.4, Number(state.mapView.zoom) || 1));
  const vw = model.W / zoom;
  const vh = model.H / zoom;
  const maxPanX = Math.max(0, model.W - vw);
  const maxPanY = Math.max(0, model.H - vh);
  const panX = Math.max(0, Math.min(maxPanX, Number(state.mapView.panX) || 0));
  const panY = Math.max(0, Math.min(maxPanY, Number(state.mapView.panY) || 0));
  const viewBox = panX.toFixed(1) + " " + panY.toFixed(1) + " " + vw.toFixed(1) + " " + vh.toFixed(1);
  const clampPan = (nx, ny, z) => {
    const w = model.W / z, h = model.H / z;
    return [Math.max(0, Math.min(Math.max(0, model.W - w), nx)), Math.max(0, Math.min(Math.max(0, model.H - h), ny))];
  };
  const zoomBy = (factor) => {
    const newZoom = Math.max(0.75, Math.min(2.4, zoom * factor));
    const cx = (panX + (model.W / zoom) / 2) / model.W;
    const cy = (panY + (model.H / zoom) / 2) / model.H;
    const [nx, ny] = clampPan(cx * model.W - (model.W / newZoom) / 2, cy * model.H - (model.H / newZoom) / 2, newZoom);
    state.mapView.zoom = newZoom;
    state.mapView.panX = nx;
    state.mapView.panY = ny;
  };
  const zoomReset = () => {
    state.mapView.zoom = 1;
    state.mapView.panX = 0;
    state.mapView.panY = 0;
  };
  const onWheel = (ev) => {
    ev.preventDefault();
    const rect = ev.currentTarget.getBoundingClientRect();
    const px = (ev.clientX - rect.left) / Math.max(1, rect.width);
    const py = (ev.clientY - rect.top) / Math.max(1, rect.height);
    const newZoom = Math.max(0.75, Math.min(2.4, zoom * (ev.deltaY < 0 ? 1.15 : 0.87)));
    const fx = (panX + px * (model.W / zoom)) / model.W;
    const fy = (panY + py * (model.H / zoom)) / model.H;
    const [nx, ny] = clampPan(fx * model.W - px * (model.W / newZoom), fy * model.H - py * (model.H / newZoom), newZoom);
    state.mapView.zoom = newZoom;
    state.mapView.panX = nx;
    state.mapView.panY = ny;
  };
  const onPointerDown = (ev) => {
    if (ev.button !== 0) return;
    if (ev.target && ev.target.closest && ev.target.closest("[data-route]")) return;
    dragRef.current = { x: ev.clientX, y: ev.clientY, panX, panY };
    if (ev.currentTarget.setPointerCapture) ev.currentTarget.setPointerCapture(ev.pointerId);
  };
  const onPointerMove = (ev) => {
    if (!dragRef.current) return;
    const rect = ev.currentTarget.getBoundingClientRect();
    const dx = (ev.clientX - dragRef.current.x) * (model.W / Math.max(1, rect.width)) / zoom;
    const dy = (ev.clientY - dragRef.current.y) * (model.H / Math.max(1, rect.height)) / zoom;
    const [nx, ny] = clampPan(dragRef.current.panX - dx, dragRef.current.panY - dy, zoom);
    state.mapView.panX = nx;
    state.mapView.panY = ny;
  };
  const onPointerUp = () => { dragRef.current = null; };
  const svg = renderTopologySvg(model, active, viewBox, { onWheel, onPointerDown, onPointerMove, onPointerUp, onPointerCancel: onPointerUp });
  const flowText = active ? (active.source === "replay" ? "回放驱动" : "实时驱动") : (silent ? "待触发" : "等待事件");
  const flowAttrs = { class: "topo-flow-status", id: "map-flow-status", "data-active": active ? "true" : "false", "data-queue": String(state.mapPulse.queue.length) };
  if (active) flowAttrs["data-source"] = active.source || "live";
  const zoomBtn = (label, fn, title) => e("button", { type: "button", class: "map-zoom-btn", title: title || label, onClick: fn }, label);
  const toolbar = e("div", { class: "topo-toolbar" },
    e("div", { class: "row wrap" },
      e("span", { class: "topo-toolbar-title" }, "关系拓扑"),
      e("span", flowAttrs, flowText)
    ),
    e("div", { class: "map-zoom" },
      zoomBtn("−", () => zoomBy(0.85), "缩小"),
      e("span", { class: "map-zoom-label", id: "map-zoom-label" }, Math.round(zoom * 100) + "%"),
      zoomBtn("+", () => zoomBy(1.18), "放大"),
      zoomBtn("复位", zoomReset, "复位缩放")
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
