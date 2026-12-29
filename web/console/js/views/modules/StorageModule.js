import { statusBadge } from "../../components/Badges.js";
import { card, fact, idBox, routeButton, simpleTable } from "../../components/Primitives.js";
import { CONSUMER_LABELS } from "../../lib/constants.js";
import { fmtClock, humanStatus, idpText, transportText } from "../../lib/format.js";
import { e } from "../../lib/html.js";
import { state } from "../../state/store.js";

export function renderStorageModule() {
  const p = state.pipeline || {};
  const connections = p.connections || [];
  const consumers = p.consumers || {};
  const acked = p.acked_cursors || {};
  const stats = p.stats || {};
  const latest = p.latest_seq || 0;
  const facts = [
    fact("传输模式", transportText(p.transport_mode), "南向 gRPC 绑定"),
    fact("身份提供方", idpText(p.identity_provider), "星门 IdP / 控制面"),
    fact("冷启动", p.cold_start ? "进行中" : "已结束", "强制 " + (p.cold_start_forced ? "是" : "否")),
    fact("连接", connections.length, "活跃 gRPC 连接"),
    fact("信用 / 积压", (p.credit !== undefined ? p.credit : "—") + " / " + (p.backlog !== undefined ? p.backlog : "—"), humanStatus(p.credit_action || "—")),
    fact("吊销证书", p.revoked_certs !== undefined ? p.revoked_certs : 0, "证书吊销表")
  ];
  const connRows = connections.map((c) => [
    e("span", { class: "mono tiny" }, c.touchpoint_id || "—"),
    statusBadge(c.state || "—"),
    e("span", { class: "mono tiny" }, c.lag_ms !== undefined ? c.lag_ms + "ms" : "—"),
    e("span", { class: "mono tiny" }, (c.queue_depth !== undefined ? c.queue_depth : "—") + " / " + (c.credits_remaining !== undefined ? c.credits_remaining : "—")),
    e("span", { class: "mono tiny" }, fmtClock(c.last_heartbeat_ms))
  ]);
  const consumerRows = Object.entries(consumers).map(([k, v]) => [
    e("span", { class: "tiny" }, CONSUMER_LABELS[k] || k),
    e("span", { class: "mono tiny" }, String(v)),
    e("span", { class: "mono tiny" }, String(acked[k] !== undefined ? acked[k] : "—")),
    e("span", { class: "mono tiny" }, String(Math.max(0, Number(latest) - Number(v))))
  ]);
  const statRows = Object.entries(stats).sort((a, b) => a[0].localeCompare(b[0])).map(([k, v]) => [["统计项", k], String(v)]);
  const connTech = connections.map((c) => ["连接 " + (c.touchpoint_id || "—"), [c.connection_id || "", c.cert_identity || "", c.acked_command_seq !== undefined ? "acked " + c.acked_command_seq : ""].filter(Boolean).join(" · ")]);
  return e("div", { class: "stack" },
    e("div", { class: "facts" }, ...facts),
    card("星锚连接（" + connections.length + "）", routeButton("部署与运维配置 →", "manage", "ops-config", { sm: true }),
      simpleTable(["星锚", "状态", "延迟", "队列 / 信用", "心跳"], connRows, "暂无连接", { compact: true })
    ),
    e("div", { class: "grid-2" },
      card("消费者游标", null, simpleTable(["消费者", "位置", "已确认", "落后"], consumerRows, "暂无消费者", { compact: true })),
      card("运行明细", null,
        e("div", { class: "note" }, "运行时配置：" + [transportText(p.transport_mode), idpText(p.identity_provider), "白名单 " + ((p.expected_touchpoints || []).join(", ") || "—")].join(" · ")),
        idBox("连接标识", connTech),
        idBox("星核接入统计", statRows)
      )
    )
  );
}

