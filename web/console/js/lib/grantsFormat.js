export function grantStateText(v) {
  const map = { pending_approval: "待审批", active: "生效中", suspended: "已暂停", revoked: "已吊销", expired: "已过期", rejected: "已拒绝" };
  return map[String(v || "")] || "未知状态";
}

export function grantStateTone(v) {
  const map = { active: "ok", pending_approval: "warn", suspended: "warn", revoked: "danger", expired: "danger", rejected: "danger" };
  return map[String(v || "")] || "outline";
}

export function grantDirectionText(v) {
  const s = String(v || "");
  if (s === "outbound_expose" || s === "egress") return "出站暴露";
  if (s === "inbound_use" || s === "ingress") return "入站使用";
  return "—";
}

export function grantApprovalText(v) {
  const map = { approved: "已批准", rejected: "已拒绝" };
  return map[String(v || "")] || "未知";
}

export function federationModeText(v) {
  const s = String(v || "");
  if (s === "grants") return "能力级授权";
  if (s === "legacy") return "仅桥级兼容（旧白名单）";
  return "未启用";
}

export function capabilityCardErrorText(v) {
  const t = String(v || "");
  if (!t) return "";
  if (t.startsWith("rejected:")) return "对端拒绝";
  const map = {
    card_expired: "能力卡已过期（需重新同步）", card_missing: "对端未返回能力卡", card_version_invalid: "能力卡版本无效",
    schema_invalid: "能力卡格式不受支持", identity_mismatch: "能力卡身份不匹配", key_mismatch: "能力卡密钥不匹配",
    digest_mismatch: "能力卡摘要不匹配", signature_malformed: "能力卡签名格式错误", signature_invalid: "能力卡签名校验失败",
    chain_broken: "能力卡版本链不连续", card_forked: "能力卡版本分叉", card_stale: "能力卡版本回退",
    peer_unavailable: "对端不可用", timeout: "对端超时", unreachable: "对端不可达", auth_rejected: "对端鉴权拒绝",
  };
  return map[t] || "能力卡校验失败";
}

export function capabilityTokenText(v) {
  const map = {
    "cap.manifest.v1": "能力细清单", "cap.card.v1": "星核级能力卡", "deleg.envelope.v2": "跨核委派 v2",
    "deleg.multihop.v1": "显式多跳", "deleg.correlation.v1": "跨核关联编号",
  };
  return map[String(v || "")] || "";
}

export function sideEffectText(v) {
  const s = String(v || "").toUpperCase();
  if (s.includes("IRREVERSIBLE")) return "不可逆写";
  if (s.includes("REVERSIBLE")) return "可逆写";
  if (s.includes("READ_ONLY")) return "只读";
  return "—";
}

export function grantExpiryText(g) {
  if (!g) return "—";
  if (g.revoked_at_ms) return "已吊销于 " + fmtGrantMs(g.revoked_at_ms);
  if (g.expires_at_ms) return "失效 " + fmtGrantMs(g.expires_at_ms);
  return "长期有效";
}

export function fmtGrantMs(ms) {
  const n = Number(ms || 0);
  if (!n) return "—";
  const d = new Date(n);
  const p = (x) => String(x).padStart(2, "0");
  return d.getFullYear() + "-" + p(d.getMonth() + 1) + "-" + p(d.getDate()) + " " + p(d.getHours()) + ":" + p(d.getMinutes());
}

export function grantEffectiveText(g) {
  if (!g) return "—";
  if (g.effective_at_ms) return fmtGrantMs(g.effective_at_ms);
  return "未生效";
}

export function cardRenewalText(v) {
  const map = { ok: "有效期内", due_soon: "临近到期 · 需续签", expired: "已过期 · 需续签", unsynced: "尚未同步", invalid: "校验未通过" };
  return map[String(v || "")] || "尚未同步";
}

export function cardRenewalTone(v) {
  const s = String(v || "");
  if (s === "ok") return "ok";
  if (s === "due_soon") return "warn";
  if (s === "expired" || s === "invalid") return "danger";
  return "outline";
}

export function cardDiffFieldText(v) {
  const map = {
    domain: "域", versions: "版本", manifest_digest: "清单摘要", sensitivity: "敏感度", side_effect: "副作用",
    requires_approval: "审批要求", max_sensitivity: "敏感度上限", allowed_depts: "允许部门", max_hops: "最大跳数",
    allow_subdelegation: "子委派", approval_model: "审批模型", delegate_max_sensitivity: "委托敏感度上限",
  };
  return map[String(v || "")] || "字段变更";
}

export function keyRotationStatusText(v) {
  const map = { pending_approval: "待审批", completed: "已完成 · 新密钥已生效", rejected: "已拒绝" };
  return map[String(v || "")] || "未知状态";
}

export function keyRotationStatusTone(v) {
  const map = { pending_approval: "warn", completed: "ok", rejected: "danger" };
  return map[String(v || "")] || "outline";
}

export function keyRotationDecisionText(v) {
  const map = { approved: "已批准", rejected: "已拒绝" };
  return map[String(v || "")] || "—";
}

export function nebulaErrorText(msg, fallback) {
  const raw = String(msg || "");
  const map = [
    ["capability manifest unavailable", "对端未暴露该能力或细清单不可用"],
    ["capability manifest rejected", "对端细清单校验失败（未通过即拒绝）"],
    ["capability_unavailable", "对端未暴露该能力或细清单不可用"],
    ["capability_manifest_invalid", "对端细清单校验失败（未通过即拒绝）"],
    ["upstream_unavailable", "对端不可达或超时"],
    ["rate_limited", "对端限流，请稍后重试"],
    ["upstream_error", "对端返回服务端错误"],
    ["peer_rejected", "对端拒绝了请求"],
    ["rejection requires a non-empty", "拒绝必须填写理由"],
    ["applicant cannot approve their own", "申请人不能自行批准（审批人分离）"],
    ["key rotation requires a non-empty reason", "请填写轮换原因"],
    ["a key rotation request is already pending approval", "已有待审批的轮换申请"],
    ["key rotation request is not pending approval", "该轮换申请已处理"],
    ["bridge builtin touchpoint unavailable", "星桥内置组件不可用，无法轮换"],
    ["key rotation", "轮换申请处理失败"],
  ];
  for (const [needle, text] of map) {
    if (raw.toLowerCase().includes(needle.toLowerCase())) return text;
  }
  if (!raw) return fallback || "操作失败";
  return fallback ? fallback + "：" + raw : raw;
}
