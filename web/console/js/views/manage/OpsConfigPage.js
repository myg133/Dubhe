import { chip, statusBadge } from "../../components/Badges.js";
import { card, fact, idBox, routeButton, simpleTable } from "../../components/Primitives.js";
import { CONSUMER_LABELS } from "../../lib/constants.js";
import { fmtClock, fmtWhen, humanStatus, rejectReasonText, scopeText, shortText } from "../../lib/format.js";
import { e, h } from "../../lib/html.js";
import { bridgeInfo, bridgePeerStateText, bridgePeers, bridgeStateTone } from "../../state/selectors.js";
import { state } from "../../state/store.js";
import { gateSideCard, manageHeader, manageLayout } from "./ManageView.js";

export function renderOpsConfigPage(m) {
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
    fact("已连接", connectedCount, entries.some((x) => x.status === "active") ? "注册表状态在线" : "等待注册"),
    fact("注册表星锚", (state.registry.touchpoints || []).length, "运行时注册"),
    fact("被拒总数", access.rejected_total !== undefined ? access.rejected_total : 0, "接入握手 / 注册 / mTLS 拒绝"),
    fact("连接数", connections.length, "南向 gRPC 连接"),
    fact("吊销证书", p.revoked_certs !== undefined ? p.revoked_certs : 0, "证书吊销表")
  ];
  const accessRows = entries.map((x) => [
    e("span", { class: "mono tiny" }, x.touchpoint_id || "—"),
    e("span", { class: "tiny" }, x.builtin ? "内置/自锚" : "外部锚"),
    e("span", { class: "tiny" }, x.owner_dept || "—"),
    e("span", { class: "tiny" }, scopeText(x.scope)),
    e("div", { class: "row wrap" },
      x.whitelisted ? chip("白名单", "ok", "sm") : chip("未在白名单", "danger", "sm"),
      x.in_registry ? chip("已注册", "info", "sm") : chip("未注册", "outline", "sm"),
      x.warnings && x.warnings.length ? chip("告警 " + x.warnings.length, "warn", "sm") : null
    ),
    statusBadge(x.status || "—"),
    e("span", { class: "tiny" }, (x.tools_count || 0) + " 工具 / " + (x.skills_count || 0) + " Skill"),
    e("span", { class: "tiny mono" }, String(x.rejected_count || 0)),
    e("span", { class: "tiny break" }, x.last_reject_reason ? shortText(rejectReasonText(x.last_reject_reason) + (x.last_reject_at_ms ? " · " + fmtWhen(x.last_reject_at_ms) : ""), 40) : "—")
  ]);
  const rejGroups = [];
  const rejMap = new Map();
  for (const r of rejections) {
    const reason = rejectReasonText(r.reason || "—");
    const key = (r.touchpoint_id || "—") + "|" + (r.decision || "—") + "|" + reason;
    const cur = rejMap.get(key);
    if (cur) {
      cur.count += 1;
      if ((r.timestamp_ms || 0) > cur.ts) cur.ts = r.timestamp_ms || 0;
    } else {
      const g = { tp: r.touchpoint_id || "（未绑定星锚）", decision: humanStatus(r.decision || "—"), reason, count: 1, ts: r.timestamp_ms || 0 };
      rejMap.set(key, g);
      rejGroups.push(g);
    }
  }
  rejGroups.sort((a, b) => (b.ts || 0) - (a.ts || 0));
  const rejectRows = rejGroups.slice(0, 8).map((g) => [
    e("span", { class: "tiny mono nowrap" }, fmtWhen(g.ts)),
    e("span", { class: "mono tiny" }, g.tp),
    e("span", { class: "tiny" }, g.decision),
    e("span", { class: "tiny break" }, shortText(g.reason, 48)),
    e("span", { class: "mono tiny" }, "×" + g.count)
  ]);
  const connRows = connections.map((c) => [
    e("span", { class: "mono tiny" }, c.touchpoint_id || "—"),
    statusBadge(c.state || "—"),
    e("span", { class: "mono tiny" }, c.lag_ms !== undefined ? c.lag_ms + "ms" : "—"),
    e("span", { class: "mono tiny" }, (c.queue_depth !== undefined ? c.queue_depth : "—") + " / " + (c.credits_remaining !== undefined ? c.credits_remaining : "—")),
    e("span", { class: "mono tiny" }, fmtClock(c.last_heartbeat_ms))
  ]);
  const techRows = [
    ["transport_mode / identity_provider", (p.transport_mode || "—") + " / " + (p.identity_provider || "—")],
    ["cold_start / forced", String(Boolean(p.cold_start)) + " / " + String(Boolean(p.cold_start_forced))],
    ["expected_touchpoints", (p.expected_touchpoints || []).join(", ")],
    ["credit / action / backlog", (p.credit !== undefined ? p.credit : "—") + " / " + (p.credit_action || "—") + " / " + (p.backlog !== undefined ? p.backlog : "—")],
    ["consumer_backlog", String(p.consumer_backlog || 0)],
    ["revoked_certs", String(p.revoked_certs !== undefined ? p.revoked_certs : 0)]
  ];
  for (const [k, v] of Object.entries(consumers)) techRows.push(["消费者 " + (CONSUMER_LABELS[k] || k), "位置 " + v + " · 已确认 " + (acked[k] !== undefined ? acked[k] : "—") + " · 落后 " + Math.max(0, Number(latest) - Number(v))]);
  for (const c of connections) techRows.push(["连接 " + (c.touchpoint_id || "—"), [c.connection_id || "", c.cert_identity || ""].filter(Boolean).join(" · ")]);
  for (const [k, v] of Object.entries(stats).sort((a, b) => a[0].localeCompare(b[0]))) techRows.push(["统计 " + k, String(v)]);
  const bInfo = bridgeInfo();
  const bList = bridgePeers();
  const bridgeRows = bList.map((p) => {
    const sit = p.situation_summary || null;
    const sc = sit ? (sit.counts || {}) : {};
    const sitText = sit ? (((sc.systems || 0) + " 系统 · " + (sc.entities || 0) + " 实体 · 活跃异常 " + (sc.active_anomalies || 0))) : "—";
    return [
      e("span", { class: "mono tiny" }, p.core_id || p.peer_id || "—"),
      e("span", { class: "row wrap" }, chip(bridgePeerStateText(p), bridgeStateTone(p), "sm")),
      e("span", { class: "mono tiny" }, p.last_heartbeat_ms ? fmtClock(p.last_heartbeat_ms) : "—"),
      e("span", { class: "mono tiny" }, String(p.inbox_count || 0) + " 收 / " + String(p.events_acked || 0) + " 送"),
      e("span", { class: "mono tiny" }, String(p.delegations_out || 0) + " / " + String(p.delegations_in || 0)),
      e("span", { class: "mono tiny" }, "敏感度 " + String(p.events_blocked_sensitivity || 0) + " · 部门 " + String(p.events_blocked_dept || 0) + " · 重复 " + String(p.inbox_duplicates || 0)),
      e("span", { class: "tiny" }, sitText)
    ];
  });
  const bridgeCard = card("星桥", routeButton("前往星桥管理 →", "manage", "bridge", { sm: true }),
    e("div", { class: "note" }, bInfo ? ("星桥 " + (bInfo.bridge_id || "—") + " · 已连接 " + (bInfo.connected_peers || 0) + "/" + bList.length + " · 隔离 " + ((bInfo.quarantined_peers || []).length)) : "本核未启用星桥")
  );
  const main = [
    e("div", { class: "facts" }, ...facts),
    card("星锚接入 · expected_touchpoints 白名单", chip("只读", "outline", "sm"),
      e("div", { class: "table-wrap" },
        e("table", { class: "table compact", id: "touchpoint-access-table" },
          e("thead", null, e("tr", null, ["星锚", "类型", "部门", "范围", "准入", "状态", "能力", "被拒", "最近被拒", "最近被拒原因"].map((h) => e("th", null, h)))),
          e("tbody", null, accessRows.length ? accessRows.map((r) => e("tr", null, r.map((c) => e("td", null, c)))) : e("tr", null, e("td", { colspan: 10 }, e("div", { class: "empty" }, "暂无星锚接入配置"))))
        )
      ),
      e("div", { class: "section-k mt12" }, "最近拒绝记录（共 " + rejections.length + " 次，同类合并）"),
      simpleTable(["最近时间", "星锚", "决定", "原因", "次数"], rejectRows, "暂无被拒记录", { compact: true })
    ),
    card("连接与运行时", chip("只读快照", "outline", "sm"),
      simpleTable(["星锚", "状态", "延迟", "队列 / 信用", "心跳"], connRows, "暂无连接", { compact: true }),
      idBox("运行时配置与统计", techRows)
    ),
    bridgeCard
  ];
  return e("div", null, manageHeader(m), manageLayout(main, [gateSideCard("ops-config")]));
}

