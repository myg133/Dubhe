import { humanStatus } from "../lib/format.js";
import { e } from "../lib/html.js";

export function chip(text, tone, extra) {
  return e("span", { class: "chip " + (tone || "") + (extra ? " " + extra : "") }, text);
}


export function badge(text, tone) {
  return e("span", { class: "badge " + (tone || "") }, text);
}


export function statusTone(status) {
  const s = String(status || "");
  const low = s.toLowerCase();
  if (["succeeded", "approved", "valid", "active", "resolved_executed", "connected", "ok", "healthy", "reconciled", "matched", "verified", "allowed", "applied"].includes(low)) return "ok";
  if (["running", "planning", "received", "dispatched", "acked", "reconciling", "pending", "in_progress", "deployed"].includes(low)) return "info";
  if (["waiting_approval", "waiting_input", "waiting_budget", "waiting_registration", "canceling", "expired", "disconnected", "degraded", "pending_manual_reconciliation", "warning", "unverified", "retrying"].includes(low)) return "warn";
  if (["failed", "rejected", "canceled", "denied", "critical", "quarantined"].includes(low)) return "danger";
  return "";
}


export function statusBadge(status) {
  return badge(humanStatus(status || "unknown"), statusTone(status));
}


export function sideEffectTone(se) {
  const s = String(se || "").toUpperCase();
  if (s.includes("IRREVERSIBLE")) return "danger";
  if (s.includes("REVERSIBLE")) return "warn";
  if (s.includes("READ_ONLY")) return "ok";
  return "";
}


export function sideEffectBadge(se) {
  const raw = String(se || "UNKNOWN");
  const up = raw.toUpperCase();
  let label = raw;
  if (up.includes("IRREVERSIBLE")) label = "不可逆写";
  else if (up.includes("REVERSIBLE")) label = "可逆写";
  else if (up.includes("READ_ONLY")) label = "只读";
  return badge(label, sideEffectTone(up));
}


export function riskBadge(risk, se) {
  if (se) return sideEffectBadge(se);
  const r = String(risk || "");
  if (r.includes("irreversible")) return badge("不可逆写 · 双人", "danger");
  if (r.includes("reversible")) return badge("可逆写 · 单人", "warn");
  if (r.includes("read")) return badge("只读", "ok");
  return badge(r || "未知风险", "");
}


export function memoryStatusBadge(v) {
  const s = String(v || "");
  const map = { candidate: ["候选", "warn"], active: ["生效", "ok"], rejected: ["已拒绝", "danger"], admitted: ["已收录", "ok"], pending: ["待审核", "warn"], archived: ["已归档", ""] };
  if (map[s]) return badge(map[s][0], map[s][1]);
  return s ? statusBadge(s) : badge("—", "");
}


export function healthBadge(v) {
  const s = String(v || "");
  const map = { healthy: ["健康", "ok"], ok: ["正常", "ok"], warning: ["告警", "warn"], degraded: ["降级", "warn"], critical: ["严重", "danger"], failed: ["故障", "danger"], unknown: ["未知", ""] };
  if (map[s]) return badge(map[s][0], map[s][1]);
  return s ? statusBadge(s) : badge("—", "");
}

