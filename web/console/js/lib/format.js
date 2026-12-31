import { state } from "../state/store.js";
import { e, h } from "./html.js";
import { capabilityCardErrorText } from "./grantsFormat.js";

export function uid() {
  return "console-" + Math.random().toString(36).slice(2) + "-" + Date.now();
}


export function fmtTime(ms) {
  if (!ms) return "—";
  try {
    return new Date(Number(ms)).toLocaleString("zh-CN", { hour12: false });
  } catch (err) {
    return String(ms);
  }
}


export function fmtClock(ms) {
  if (!ms) return "—";
  try {
    return new Date(Number(ms)).toLocaleTimeString("zh-CN", { hour12: false });
  } catch (err) {
    return String(ms);
  }
}


export function fmtWhen(ms) {
  if (!ms) return "—";
  const d = new Date(Number(ms));
  if (!Number.isFinite(d.getTime())) return "—";
  const now = new Date();
  if (d.getFullYear() === now.getFullYear() && d.getMonth() === now.getMonth() && d.getDate() === now.getDate()) return fmtClock(ms);
  return String(d.getMonth() + 1).padStart(2, "0") + "-" + String(d.getDate()).padStart(2, "0") + " " + String(d.getHours()).padStart(2, "0") + ":" + String(d.getMinutes()).padStart(2, "0");
}


export function humanStatus(status) {
  const map = {
    pending: "待处理", approved: "已批准", rejected: "已拒绝", expired: "已过期", canceled: "已取消",
    waiting_approval: "待审批", waiting_budget: "预算暂停", waiting_input: "待输入", waiting_registration: "待注册",
    running: "运行中", planning: "规划中", received: "已接收", reconciling: "对账中", canceling: "取消中",
    succeeded: "已完成", failed: "失败", dispatched: "已下发", acked: "已确认", active: "在线", connected: "已连接",
    disconnected: "离线", degraded: "降级", quarantined: "已隔离", resolved_executed: "已判定：已执行", resolved_not_executed: "已判定：未执行",
    pending_manual_reconciliation: "待人工判定", invalid_output: "输出无效", unknown: "结果待确认", deployed: "已发布",
    allowed: "允许", denied: "拒绝", in_progress: "进行中", matched: "已对账", verified: "已验签", unverified: "未验签",
    unreachable: "不可达", offline: "离线", closed: "已关闭", open: "待处理", acknowledged: "已确认", retrying: "重试中",
    warning: "告警", healthy: "健康", critical: "严重", ok: "正常", reconciled: "已对账",
    touchpoint_registered: "星锚已注册", touchpoint_disconnected: "星锚断开", heartbeat_timeout: "心跳超时",
    task_created: "任务已创建", policy_update: "策略更新", policy_updated: "策略更新",
    workflow_paused: "接管暂停", workflow_resumed: "接管恢复", break_glass_revealed: "审批揭示（break-glass）",
    readonly_check: "只读核对", engaged: "已触发", released: "已解除", in_progress_wait: "对账等待",
    takeover_frozen: "接管冻结", partial_approved: "已部分批准", drift_fixed: "偏差已修正",
    mtls_rejected: "mTLS 拒绝", hello_rejected: "接入拒绝", register_rejected: "注册拒绝", cert_revoked: "已吊销证书",
    REVERSIBLE_WRITE: "可逆写", IRREVERSIBLE_WRITE: "不可逆写", READ_ONLY: "只读",
    reversible_write: "可逆写", irreversible_write: "不可逆写", read_only: "只读",
    executed: "已执行", not_executed: "未执行", updated: "已更新", normal: "正常", pause: "暂停", slow: "减速", throttle: "限流",
    valid: "有效", invalid: "无效", missing: "缺失", mismatch: "不一致", revoked: "已吊销",
    candidate: "候选", admitted: "已收录", archived: "已归档",
    requested: "已发起", decision_delivered: "结果已送达", assembled: "规划完成", skill_reloaded: "Skill 重载",
    episodic_created: "情景写入", task_reconciled: "任务对账完成", task_terminal: "任务终态", task_canceling: "任务取消中",
    cert_expiry_warning: "证书到期提醒", cert_expiry_critical: "证书到期告警", wakeup_limit_warning: "唤醒配额提醒",
    wakeup_limit_exhausted: "唤醒配额耗尽", wakeup_limit_overrun: "唤醒配额超限", retention_cleanup: "保留期清理",
    bridge_peer_connected: "星桥已连接", bridge_peer_disconnected: "星桥断开", bridge_auth_rejected: "星桥鉴权拒绝",
    bridge_rejected_quarantined: "星桥拒绝已隔离对端", bridge_delegation_sent: "星桥委托已送出",
    bridge_delegation_accepted: "星桥委托已受理", bridge_delegation_rejected: "星桥委托被拒绝",
    bridge_delegation_completed: "星桥委托完成", bridge_task_quarantined_canceled: "星桥隔离取消任务",
    pending_approval: "待审批", suspended: "已暂停", completed: "已完成",
    bridge_capability_grant_requested: "授权申请", bridge_capability_grant_approved: "授权已批准",
    bridge_capability_grant_rejected: "授权已拒绝", bridge_capability_grant_suspended: "授权已暂停",
    bridge_capability_grant_resumed: "授权已恢复", bridge_capability_grant_revoked: "授权已吊销",
    bridge_capability_grant_expired: "授权已过期", bridge_capability_grant_updated: "授权已更新",
    bridge_identity_key_rotation_requested: "密钥轮换申请", bridge_identity_key_rotation_approved: "密钥轮换已批准",
    bridge_identity_key_rotation_rejected: "密钥轮换已拒绝", bridge_identity_key_rotated: "桥身份密钥已轮换"
  };
  const s = String(status === null || status === undefined ? "" : status);
  return map[s] || (s || "—");
}


export function eventLabel(ev) {
  const map = { approval: "审批", command: "命令", receipt: "回执", reconcile: "对账", takeover: "接管", estop: "急停", intent: "任务", assembly: "规划", event: "事件", situation: "态势", memory: "记忆", admin: "管理", auth: "鉴权", funnel: "漏斗", degradation: "系统", trigger: "触发", budget: "预算", unknown: "结果判定", audit: "审计", governance: "治理" };
  return map[String(ev || "")] || String(ev || "事件");
}


export function auditPhrase(r) {
  const ev = String((r && r.event_type) || "");
  const d = String((r && r.decision) || "");
  const pair = ev + "/" + d;
  const map = {
    "approval/approved": "审批通过", "approval/rejected": "审批拒绝", "approval/partial_approved": "审批进度更新",
    "approval/break_glass_revealed": "审批揭示（break-glass）", "approval/task_created": "审批创建", "approval/canceled": "审批取消",
    "approval/requested": "审批发起", "approval/decision_delivered": "审批结果已送达",
    "approval/resolved_executed": "结果判定：已执行", "approval/resolved_not_executed": "结果判定：未执行",
    "command/dispatched": "命令下发", "command/readonly_check": "只读核对", "receipt/allowed": "回执验签通过", "receipt/denied": "回执拒绝",
    "reconcile/in_progress_wait": "对账等待", "reconcile/matched": "对账完成", "reconcile/task_reconciled": "任务对账完成",
    "reconcile/resolved_executed": "结果判定：已执行", "reconcile/resolved_not_executed": "结果判定：未执行",
    "reconcile/takeover_frozen": "接管冻结对账", "takeover/taken_over": "手动接管", "takeover/released": "交还控制权",
    "takeover/workflow_paused": "接管暂停", "takeover/workflow_resumed": "接管恢复", "intent/task_created": "任务创建",
    "event/ingested": "事件入库", "situation/reconciled": "态势对账", "memory/written": "记忆写入", "memory/episodic_created": "情景记忆写入",
    "assembly/assembled": "任务规划完成", "assembly/skill_reloaded": "Skill 重新加载",
    "admin/policy_update": "策略更新", "admin/task_terminal": "任务终态", "admin/task_canceling": "任务取消中",
    "admin/touchpoint_registered": "星锚注册", "admin/touchpoint_disconnected": "星锚断开", "admin/heartbeat_timeout": "星锚心跳超时",
    "admin/cert_expiry_warning": "证书到期提醒", "admin/cert_expiry_critical": "证书到期告警", "admin/retention_cleanup": "保留期清理",
    "admin/wakeup_limit_warning": "唤醒配额提醒", "admin/wakeup_limit_exhausted": "唤醒配额耗尽",
    "admin/touchpoint_quarantined": "星锚已隔离", "admin/touchpoint_unquarantined": "星锚已解除隔离",
    "admin/task_quarantined_canceled": "隔离取消任务", "approval/denied_quarantined": "隔离拦截审批",
    "admin/bridge_peer_connected": "星桥已连接", "admin/bridge_peer_disconnected": "星桥断开",
    "admin/bridge_peer_quarantined": "星桥对端已隔离", "admin/bridge_peer_unquarantined": "星桥对端已解除隔离",
    "admin/bridge_auth_rejected": "星桥鉴权拒绝", "admin/bridge_rejected_quarantined": "星桥拒绝已隔离对端",
    "admin/bridge_delegation_sent": "星桥委托已送出", "admin/bridge_delegation_routed": "星桥委托已路由",
    "admin/bridge_delegation_accepted": "星桥委托已受理", "admin/bridge_delegation_rejected": "星桥委托被拒绝",
    "admin/bridge_delegation_completed": "星桥委托完成", "admin/bridge_delegation_failed": "星桥委托失败",
    "admin/bridge_delegation_reconciled": "星桥委托对账", "admin/bridge_task_quarantined_canceled": "星桥隔离取消任务",
    "admin/bridge_event_publish_failed": "星桥事件发布失败",
    "admin/bridge_peer_added": "星桥对端已添加", "admin/bridge_peer_updated": "星桥对端已更新", "admin/bridge_peer_removed": "星桥对端已移除",
    "admin/bridge_invitation_created": "星桥邀请码已生成", "admin/bridge_invite_used": "星桥邀请码已使用",
    "admin/bridge_join_requested": "收到建桥申请", "admin/bridge_join_started": "建桥请求已发出",
    "admin/bridge_join_approved": "建桥申请已批准", "admin/bridge_join_rejected": "建桥申请已拒绝",
    "admin/bridge_join_completed": "星桥建桥完成",
    "admin/bridge_capability_grant_requested": "跨核能力授权申请", "admin/bridge_capability_grant_approved": "跨核能力授权已批准",
    "admin/bridge_capability_grant_rejected": "跨核能力授权已拒绝", "admin/bridge_capability_grant_suspended": "跨核能力授权已暂停",
    "admin/bridge_capability_grant_resumed": "跨核能力授权已恢复", "admin/bridge_capability_grant_revoked": "跨核能力授权已吊销",
    "admin/bridge_capability_grant_expired": "跨核能力授权已过期", "admin/bridge_capability_grant_updated": "跨核能力授权已更新",
    "admin/bridge_capability_grants_imported": "跨核能力授权已从既有白名单导入",
    "admin/bridge_federation_mode_changed": "对端跨核模式已切换",
    "admin/bridge_capability_manifest_pulled": "已按需拉取对端细清单摘要",
    "admin/bridge_capability_manifest_pull_failed": "拉取对端细清单摘要失败",
    "admin/bridge_capability_card_issued": "星核级能力卡已签发",
    "admin/bridge_capability_card_renewed": "星核级能力卡已续签",
    "admin/bridge_capability_card_refreshed": "对端能力卡已刷新",
    "admin/bridge_capability_denied": "跨核能力被拒绝",
    "admin/bridge_delegation_hop_rejected": "跨核多跳被拒绝",
    "admin/bridge_task_capability_revoked_canceled": "能力吊销取消在途任务",
    "admin/bridge_identity_key_rotation_requested": "桥身份密钥轮换申请",
    "admin/bridge_identity_key_rotation_approved": "桥身份密钥轮换已批准",
    "admin/bridge_identity_key_rotation_rejected": "桥身份密钥轮换已拒绝",
    "admin/bridge_identity_key_rotated": "桥身份密钥已轮换生效",
    "admin/receipt_anomaly": "回执异常", "admin/self_anchor_restart_issued": "自锚受控重启已下发",
    "admin/self_anchor_restart_recovered": "自锚重启恢复回执", "admin/self_anchor_restart_in_progress": "自锚重启写前落盘",
    "estop/engaged": "急停触发", "estop/released": "急停解除", "estop/global_fallback": "全局急停（安全回退）",
    "auth/denied": "鉴权拒绝", "auth/allowed": "认证读请求", "degradation/degraded": "系统降级"
  };
  if (map[pair]) return map[pair];
  if (ev === "unknown") {
    if (d.indexOf("not_executed") >= 0) return "结果判定：未执行";
    if (d.indexOf("resolved") >= 0) return "结果判定：已执行";
    return "结果判定";
  }
  return eventLabel(ev) + (d ? " · " + humanStatus(d) : "");
}


export function fmtRemaining(ms) {
  if (!ms) return "—";
  const diff = Number(ms) - Date.now();
  if (diff <= 0) return "已过期";
  const total = Math.floor(diff / 1000);
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  if (h > 0) return h + "时" + String(m).padStart(2, "0") + "分" + String(s).padStart(2, "0") + "秒";
  return String(m).padStart(2, "0") + "分" + String(s).padStart(2, "0") + "秒";
}


export function remainShort(ms) {
  if (!ms) return "—";
  const diff = Number(ms) - Date.now();
  if (diff <= 0) return "已过期";
  const total = Math.floor(diff / 1000);
  const m = Math.floor(total / 60);
  const s = total % 60;
  return String(m).padStart(2, "0") + ":" + String(s).padStart(2, "0");
}


export function countdown(ms) {
  if (!ms) return e("span", { class: "mono tiny" }, "—");
  return e("span", { class: "countdown mono tiny", dataset: { deadline: ms } }, remainShort(ms));
}


export function shortText(v, n) {
  if (v === null || v === undefined) return "—";
  const s = typeof v === "string" ? v : JSON.stringify(v);
  if (!s) return "—";
  return s.length > n ? s.slice(0, n) + "…" : s;
}


export function shortHash(v) {
  if (!v) return "—";
  const s = String(v);
  if (s.length <= 16) return s;
  return s.slice(0, 12) + "…" + s.slice(-4);
}


export function jsonText(v) {
  if (v === null || v === undefined) return "—";
  if (typeof v === "string") return v;
  try {
    return JSON.stringify(v, null, 2);
  } catch (err) {
    return String(v);
  }
}


export function bool(v) {
  return Boolean(v);
}


export function sensText(v) {
  const t = String(v === null || v === undefined ? "" : v);
  if (!t || t === "—") return "—";
  return /^S\d/i.test(t) ? t : "S" + t;
}


export function sensRank(v) {
  const s = String(v || "S0").toUpperCase();
  if (s === "S3") return 3;
  if (s === "S2") return 2;
  if (s === "S1") return 1;
  return 0;
}


export function bridgeCatalogText(p) {
  const cat = p && p.catalog;
  if (!cat || !Array.isArray(cat.skills) || !cat.skills.length) return "—";
  return cat.skills.slice(0, 4).map((s) => (s.skill_id || "skill") + "@" + (s.version || "?")).join("、");
}


export function bridgeOriginText(origin) {
  if (origin === "invite") return "邀请建桥";
  if (origin === "manual") return "手动 Pin";
  if (origin === "config") return "配置文件";
  return origin || "—";
}


export function bridgeJoinStatusText(s) {
  if (s === "pending") return "等待对端审批";
  if (s === "approved") return "已批准并建桥";
  if (s === "rejected") return "已拒绝";
  return s || "—";
}


export function bridgeJoinStatusTone(s) {
  if (s === "approved") return "ok";
  if (s === "rejected") return "danger";
  return "warn";
}


export function bridgeInviteStatusText(s) {
  if (s === "issued") return "待使用";
  if (s === "pending") return "建桥请求待审批";
  if (s === "used") return "已使用";
  if (s === "rejected") return "已拒绝（失效）";
  if (s === "expired") return "已过期";
  if (s === "revoked") return "已撤销";
  return s || "—";
}


export function splitDepts(v) {
  return String(v || "").split(/[,，\s]+/).map((x) => x.trim()).filter(Boolean);
}


export function taskLabel(t) {
  if (!t) return "—";
  const raw = t.intent_summary || t.reason || "";
  if (raw) return shortText(humanText(raw), 64);
  return t.task_id ? shortText(t.task_id, 28) : "—";
}


export function skillRefText(v) {
  return String(v || "").replace(/#sha256:[0-9a-f]+/ig, "");
}


export function payloadDetailText(v) {
  const map = { monitored_unit_inactive: "监控单元未运行", started_after_stop: "停止后重新启动", unexpected_stop: "非预期停止", inactive: "未运行" };
  const t = String(v || "");
  return map[t] || humanText(t);
}


export function payloadSummary(ev) {
  const p = ev ? ev.payload : null;
  if (p && typeof p === "object") {
    const d = p.detail || p.message || p.summary || p.reason;
    if (d) return shortText(payloadDetailText(d), 56);
    if (p.trigger_id) return shortText("触发规则 " + p.trigger_id + " · 计数 " + (p.count !== undefined ? p.count : "—") + (p.limit !== undefined ? " / 上限 " + p.limit : ""), 56);
    if (p.name && ev && ev.event_type === "governance.cert_expiry") return shortText("证书 " + p.name + " · 剩余 " + (p.days_remaining !== undefined ? p.days_remaining : "—") + " 天" + (p.status ? "（" + humanStatus(p.status) + "）" : ""), 56);
    return "—";
  }
  return shortText(p !== undefined && p !== null ? p : (ev ? ev.event_id : ""), 48);
}


export function humanText(v) {
  let t = String(v === null || v === undefined ? "" : v);
  if (!t) return t;
  const pairs = [
    ["inactive/dead", "未运行"], ["monitored_unit_inactive", "监控单元未运行"],
    ["started_after_stop", "停止后重新启动"], ["unexpected_stop", "非预期停止"],
    ["REVERSIBLE_WRITE", "可逆写"], ["IRREVERSIBLE_WRITE", "不可逆写"], ["READ_ONLY", "只读"],
    ["reversible_write", "可逆写"], ["irreversible_write", "不可逆写"], ["read_only", "只读"]
  ];
  for (const [a, b] of pairs) t = t.split(a).join(b);
  t = t.replace(/（READ_ONLY，/g, "（").replace(/只读（只读，/g, "只读（");
  t = t.replace(/\breason=/g, "原因=");
  t = t.replace(/\btrigger_id=/g, "触发规则=");
  t = t.replace(/\bpercent=/g, "百分比=");
  t = t.replace(/\bskill=/g, "Skill=");
  t = t.replace(/\bevent=/g, "事件=");
  t = t.replace(/\btool=/g, "工具=");
  t = t.replace(/\bcommand=/g, "命令=");
  t = t.replace(/\bmanifest=/g, "清单=");
  t = t.replace(/\bidempotent_replay=(true|false)/g, (m, x) => "幂等重放=" + (x === "true" ? "是" : "否"));
  t = t.replace(/\bapprovers=/g, "审批人=");
  t = t.replace(/\bcomment=/g, "意见=");
  t = t.replace(/\brole=/g, "角色=");
  t = t.replace(/\bdays_remaining=/g, "剩余天数=");
  t = t.replace(/\bstate=([a-z_]+)/g, (m, x) => "状态=" + humanStatus(x));
  t = t.replace(/\bdirection=outbound_expose\b/g, "方向=出站暴露");
  t = t.replace(/\bdirection=inbound_use\b/g, "方向=入站使用");
  t = t.replace(/\bdirection=([a-z_]+)/g, (m, x) => "方向=" + humanStatus(x));
  t = t.replace(/\bmode=([a-z_]+)/g, (m, x) => "模式=" + (x === "grants" ? "能力级授权" : (x === "legacy" ? "仅桥级兼容" : humanStatus(x))));
  t = t.replace(/\bcorrelation_id=/g, "关联编号=");
  t = t.replace(/\brotation_id=/g, "轮换申请=");
  t = t.replace(/\bold_fingerprint=/g, "原指纹=");
  t = t.replace(/\bnew_fingerprint=/g, "新指纹=");
  t = t.replace(/\bpeer_id=/g, "对端=");
  t = t.replace(/\brequested_by=/g, "申请人=");
  t = t.replace(/\bapproved_by=/g, "审批人=");
  t = t.replace(/\bgrant_id=/g, "授权=");
  t = t.replace(/\bskill_id=/g, "Skill=");
  t = t.replace(/\bmax_sensitivity=/g, "敏感度上限=");
  t = t.replace(/\bcard_version=/g, "能力卡版本=");
  t = t.replace(/\bcard_digest=/g, "能力卡摘要=");
  t = t.replace(/\bmanifest_digest=/g, "细清单摘要=");
  t = t.replace(/\bcached=(true|false)/g, (m, x) => "缓存=" + (x === "true" ? "是" : "否"));
  t = t.replace(/\bresult=(ok|failed)/g, (m, x) => "结果=" + (x === "ok" ? "成功" : "失败"));
  t = t.replace(/\berror=none\b/g, "错误=无");
  t = t.replace(/\berror=([a-z_:]+)/g, (m, x) => "错误=" + capabilityCardErrorText(x));
  t = t.replace(/\bactor=/g, "操作者=");
  t = t.replace(/\bstatus=([a-z_]+)/g, (m, x) => "状态=" + humanStatus(x));
  t = t.replace(/outcome=([a-z_]+)/g, (m, x) => "结果=" + humanStatus(x));
  t = t.replace(/decision=([a-z_]+)/g, (m, x) => "决定=" + humanStatus(x));
  t = t.replace(/risk=([a-z_]+)/g, (m, x) => "风险=" + humanStatus(x));
  t = t.replace(/side_effect=(true|false)/g, (m, x) => "副作用=" + (x === "true" ? "是" : "否"));
  t = t.replace(/action=(read|write)/g, (m, x) => "动作=" + (x === "read" ? "读取" : "写入"));
  t = t.replace(/\bsteps=(\d+)/g, "步骤=$1");
  t = t.replace(/\breceipts=(\d+)/g, "回执=$1");
  t = t.replace(/\bapprovals=(\d+)/g, "审批=$1");
  t = t.replace(/\bdept=/g, "部门=");
  t = t.replace(/\bskill_ref=/g, "Skill=");
  t = t.replace(/\bcount=/g, "计数=");
  t = t.replace(/\blimit=/g, "上限=");
  t = t.replace(/\bname=/g, "名称=");
  return t;
}


export function entityTypeText(v) {
  const map = { "governance.alert": "治理告警", "os.unit.failed": "单元失败", "os.service.abnormal_restart": "服务异常重启", "alert.raised": "告警事件" };
  const t = String(v || "");
  return map[t] || humanText(t);
}


export function rejectReasonText(v) {
  const t = String(v || "");
  if (t.includes("ERR_AUTH_CERT_REVOKED")) return "证书已吊销";
  if (t.includes("ERR_AUTH_CERT_EXPIRED")) return "证书已过期";
  if (t.includes("server pin misconfigured")) return "服务端证书固定配置不匹配";
  return t;
}


export function scopeText(v) {
  const s = String(v || "");
  const map = { "dept-private": "部门内专用", dept_private: "部门内专用", shared: "共享", public: "公开", global: "全局", dept: "域", touchpoint: "星锚", task: "任务" };
  return map[s] || (s || "—");
}


export function transportText(v) {
  const s = String(v || "");
  const map = { mtls: "mTLS", dev_plaintext: "开发明文", plaintext: "明文", insecure: "明文", tls: "TLS" };
  return map[s] || (s || "—");
}


export function idpText(v) {
  const s = String(v || "");
  const map = { local: "本地 IdP", oidc: "OIDC", jwks: "JWKS" };
  return map[s] || (s || "—");
}


export function takeoverTitle(r) {
  if (!r) return "—";
  if (r.scope === "task") return "任务 · " + taskLabel((state.tasks || []).find((t) => t.task_id === r.target) || { task_id: r.target, intent_summary: "" });
  if (r.scope === "touchpoint") return "星锚 · " + (r.target || "—");
  if (r.scope === "dept") return "域 · " + (r.target || "—");
  return "全局";
}

