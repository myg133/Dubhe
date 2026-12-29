import { badge, chip } from "../../components/Badges.js";
import { card, fact, simpleTable } from "../../components/Primitives.js";
import { CONSUMER_LABELS, FUNNEL_LABELS } from "../../lib/constants.js";
import { fmtWhen, humanStatus, payloadSummary, sensText } from "../../lib/format.js";
import { e } from "../../lib/html.js";
import { eventHuman } from "../../state/feeds.js";
import { state } from "../../state/store.js";
import { moduleAudit, moduleRelated } from "./ModulesView.js";

export function priorityView(p) {
  const s = String(p === null || p === undefined ? "" : p).toUpperCase();
  if (s === "CRITICAL" || s === "URGENT") return { label: "紧急", tone: "danger" };
  if (s === "HIGH") return { label: "高", tone: "warn" };
  if (s === "MEDIUM" || s === "NORMAL") return { label: "中", tone: "info" };
  if (s === "LOW") return { label: "低", tone: "outline" };
  return { label: s ? humanStatus(s) : "—", tone: "outline" };
}


export function renderEventsModule() {
  const pipeline = state.pipeline || {};
  const f = pipeline.funnel || {};
  const events = (state.events || []).slice().reverse();
  const consumers = pipeline.consumers || {};
  const acked = pipeline.acked_cursors || {};
  const latest = pipeline.latest_seq || state.latestSeq || 0;
  const dropped = (f.dropped_no_rule_match || 0) + (f.dropped_threshold_not_met || 0) + (f.dropped_storm_suppression || 0) + (f.trigger_no_match || 0) + (f.wakeup_quota_exceeded || 0);
  const facts = [
    fact("L1 入口", f.l1_entered || 0, "进入漏斗的事件"),
    fact("L1 通过", f.l1_passed || 0, "规则通过"),
    fact("触发任务", f.triggered || 0, "达到触发条件"),
    fact("阻断", (f.estop_blocked || 0) + (f.takeover_blocked || 0), "急停 / 接管"),
    fact("丢弃", dropped, "未命中 / 阈值 / 风暴抑制"),
    fact("消费积压", pipeline.consumer_backlog !== undefined ? pipeline.consumer_backlog : "—", "最慢消费者落后")
  ];
  const funnelRows = Object.entries(f).filter(([, v]) => Number(v) > 0).sort((a, b) => Number(b[1]) - Number(a[1])).map(([k, v]) => [
    e("span", { class: "tiny" }, FUNNEL_LABELS[k] || k), e("span", { class: "mono" }, String(v))
  ]);
  const consumerRows = Object.entries(consumers).map(([k, v]) => [
    e("span", { class: "tiny" }, CONSUMER_LABELS[k] || k), e("span", { class: "mono tiny" }, String(v)),
    e("span", { class: "mono tiny" }, String(acked[k] !== undefined ? acked[k] : "—")),
    e("span", { class: "mono tiny" }, String(Math.max(0, Number(latest) - Number(v)))),
    badge(Number(v) >= Number(latest) ? "已追平" : "积压", Number(v) >= Number(latest) ? "ok" : "warn")
  ]);
  const eventRows = events.slice(0, 80).map((ev) => {
    const pr = priorityView(ev.priority);
    return [
      e("span", { class: "tiny mono nowrap" }, fmtWhen(ev.received_at_ms || ev.occurred_at_ms)),
      e("span", { class: "tiny" }, ev.source || "—"),
      e("span", { class: "tiny break" }, eventHuman(ev)),
      chip(pr.label, pr.tone, "sm"),
      chip(sensText(ev.sensitivity || "S3"), ev.trimmed ? "violet" : "outline", "sm"),
      e("span", { class: "tiny mono" }, ev.touchpoint_id || "—"),
      ev.trimmed ? chip("已按敏感度摘要裁剪", "violet", "sm") : e("span", { class: "tiny muted break" }, payloadSummary(ev))
    ];
  });
  return e("div", { class: "stack" },
    e("div", { class: "facts" }, ...facts),
    e("div", { class: "grid-2" },
      card("漏斗快照", null, simpleTable(["环节", "计数"], funnelRows, "暂无漏斗计数（全部为 0）", { compact: true })),
      card("消费者游标", null, simpleTable(["消费者", "位置", "已确认", "落后", "状态"], consumerRows, "暂无消费者游标", { compact: true }))
    ),
    card("事件日志（最近 " + Math.min(80, events.length) + " 条）", chip("敏感度裁剪由服务端执行", "outline", "sm"),
      simpleTable(["时间", "来源", "事件", "优先级", "敏感度", "星锚", "内容"], eventRows, "暂无事件（实时流静默中；当前身份可见范围内无事件日志）", { compact: true })
    ),
    moduleAudit(["funnel", "trigger", "intent"], 8),
    moduleRelated(state.tasks.slice().sort((a, b) => (b.updated_at_ms || 0) - (a.updated_at_ms || 0)))
  );
}

