import { api } from "../api/client.js";
import { splitDepts } from "../lib/format.js";
import { nebulaErrorText } from "../lib/grantsFormat.js";
import { refreshNow } from "../state/refresh.js";
import { canOps, readOnly } from "../state/session.js";
import { state } from "../state/store.js";
import { showToast } from "../state/ui.js";

export function bridgeApiError(err, fallback) {
  if (err && err.status === 401) return "";
  const msg = (err && err.data && (err.data.message || err.data.error)) || (err && err.message) || String(err);
  if (err && err.status === 403) return "无权限（服务端 403）：" + msg;
  return fallback + "：" + msg;
}


export function openBridgeModal(type, init) {
  if (readOnly()) { showToast("只读视图不可操作星桥配置", "error"); return; }
  if (!canOps()) { showToast("仅 ops 角色可执行该星桥管理动作（服务端 403）", "error"); return; }
  const u = state.bridgeUi;
  u.error = "";
  u.busy = false;
  u.inviteResult = null;
  u.inviteAck = false;
  state.modal = Object.assign({ type: type }, init || {});
}


export async function updateManualFingerprint(v) {
  const f = state.bridgeUi.manual;
  const raw = String(v || "").trim();
  f.fp = "";
  if (!raw) return;
  try {
    const bin = atob(raw);
    const bytes = new Uint8Array(bin.length);
    for (let i = 0; i < bin.length; i += 1) bytes[i] = bin.charCodeAt(i);
    if (bytes.length !== 32) { f.fp = "（公钥应为 32 字节 ed25519）"; return; }
    const digest = await crypto.subtle.digest("SHA-256", bytes);
    const arr = new Uint8Array(digest);
    let b64 = "";
    for (let i = 0; i < arr.length; i += 1) b64 += String.fromCharCode(arr[i]);
    f.fp = "SHA256:" + btoa(b64).replace(/=+$/, "");
  } catch (err) {
    f.fp = "（公钥不是有效的 base64）";
  }
}


export async function bridgeInviteCreate() {
  const u = state.bridgeUi;
  if (!u.inviteAck || u.busy) return;
  u.busy = true;
  u.error = "";
try {
    const res = await api("/hub/v1/bridge-admin/invitations", { method: "POST", body: { confirm: true } });
    u.busy = false;
    u.inviteResult = res;
    showToast("邀请码已生成（仅显示一次）", "ok");
    await refreshNow();
} catch (err) {
    u.busy = false;
    if (err.status === 401) return;
    u.error = bridgeApiError(err, "生成邀请码失败");
}
}


export async function bridgeJoinSubmit() {
  const u = state.bridgeUi;
  const f = u.join;
  if (u.busy) return;
  const endpoint = (f.endpoint || "").trim();
  const code = (f.code || "").trim();
  const depts = splitDepts(f.depts);
  if (!endpoint) { u.error = "请填写对端星门 URL";return; }
  if (!code) { u.error = "请粘贴一次性邀请码";return; }
  if (!depts.length) { u.error = "请填写允许部门（至少一个）";return; }
  if (!f.confirm) { u.error = "请勾选强确认后再提交";return; }
  u.busy = true;
  u.error = "";
try {
    const res = await api("/hub/v1/bridge-admin/join", {
      method: "POST",
      body: { endpoint, invite_code: code, allowed_depts: depts, max_sensitivity: f.sens || "S1", note: (f.note || "").trim(), confirm: true }
    });
    u.busy = false;
    state.modal = null;
    u.join = { endpoint: "", code: "", depts: "it-ops", sens: "S1", note: "", confirm: false };
    showToast("建桥请求已发出（" + (res.request_id || "") + "），等待对端审批人批准", "ok");
    await refreshNow();
} catch (err) {
    u.busy = false;
    if (err.status === 401) return;
    u.error = bridgeApiError(err, "发起建桥请求失败");
}
}


export async function bridgeManualSubmit() {
  const u = state.bridgeUi;
  const f = u.manual;
  if (u.busy) return;
  const depts = splitDepts(f.depts);
  if (!(f.peerId || "").trim() || !(f.coreId || "").trim()) { u.error = "请填写对端桥 ID 与核心 ID";return; }
  if (!(f.endpoint || "").trim()) { u.error = "请填写对端星门 URL";return; }
  if (!(f.pubkey || "").trim()) { u.error = "请粘贴对端桥公钥";return; }
  if (!depts.length) { u.error = "请填写允许部门";return; }
  if (!f.confirm) { u.error = "请勾选强确认（已带外核对指纹）";return; }
  u.busy = true;
  u.error = "";
try {
    await api("/hub/v1/bridge-admin/peers", {
      method: "POST",
      body: {
        peer_id: (f.peerId || "").trim(), core_id: (f.coreId || "").trim(), endpoint: (f.endpoint || "").trim(),
        public_key: (f.pubkey || "").trim(), allowed_depts: depts, max_sensitivity: f.sens || "S1",
        note: (f.note || "").trim(), enabled: Boolean(f.enabled), confirm: true
      }
    });
    u.busy = false;
    state.modal = null;
    u.manual = { peerId: "", coreId: "", endpoint: "", pubkey: "", depts: "it-ops", sens: "S1", note: "", enabled: true, confirm: false, fp: "" };
    showToast("星桥对端已添加（热加载生效，写审计）", "ok");
    await refreshNow();
} catch (err) {
    u.busy = false;
    if (err.status === 401) return;
    u.error = bridgeApiError(err, "添加对端失败");
}
}


export async function bridgeEditSubmit() {
  const u = state.bridgeUi;
  const f = u.edit;
  if (u.busy) return;
  const depts = splitDepts(f.depts);
  if (!depts.length) { u.error = "请填写允许部门";return; }
  if (!f.confirm) { u.error = "请勾选强确认后再保存";return; }
  u.busy = true;
  u.error = "";
try {
    await api("/hub/v1/bridge-admin/peers/" + encodeURIComponent(f.peerId), {
      method: "PATCH",
      body: { allowed_depts: depts, max_sensitivity: f.sens || "S1", note: (f.note || "").trim(), enabled: Boolean(f.enabled), confirm: true }
    });
    u.busy = false;
    state.modal = null;
    showToast("对端配置已更新（热加载生效，写审计）", "ok");
    await refreshNow();
} catch (err) {
    u.busy = false;
    if (err.status === 401) return;
    u.error = bridgeApiError(err, "保存对端失败");
}
}


export async function bridgeToggleSubmit() {
  const u = state.bridgeUi;
  const f = u.toggle;
  if (u.busy || !f.confirm) return;
  u.busy = true;
  u.error = "";
try {
    await api("/hub/v1/bridge-admin/peers/" + encodeURIComponent(f.peerId) + "/" + (f.enabled ? "enable" : "disable"), { method: "POST", body: { confirm: true } });
    u.busy = false;
    state.modal = null;
    showToast(f.enabled ? "对端已启用（热加载）" : "对端已禁用（热加载）", "ok");
    await refreshNow();
} catch (err) {
    u.busy = false;
    if (err.status === 401) return;
    u.error = bridgeApiError(err, "启停对端失败");
}
}


export async function bridgeQuarantineSubmit() {
  const u = state.bridgeUi;
  const f = u.quarantine;
  if (u.busy) return;
  const q = f.mode === "quarantine";
  if (q && !(f.reason || "").trim()) { u.error = "隔离必须填写原因";return; }
  if (!f.confirm) { u.error = "请勾选确认";return; }
  u.busy = true;
  u.error = "";
try {
    await api("/hub/v1/bridge-admin/peers/" + encodeURIComponent(f.peerId) + (q ? "/quarantine" : "/unquarantine"), {
      method: "POST", body: { reason: (f.reason || "").trim() || (q ? "operator_quarantine" : "operator_unquarantine") }
    });
    u.busy = false;
    state.modal = null;
    showToast(q ? "对端已隔离（在途任务/审批已收敛，写审计）" : "对端已解除隔离（重新握手）", "ok");
    await refreshNow();
} catch (err) {
    u.busy = false;
    if (err.status === 401) return;
    u.error = bridgeApiError(err, q ? "隔离对端失败" : "解除隔离失败");
}
}


export async function bridgeDeleteSubmit() {
  const u = state.bridgeUi;
  const f = u.del;
  if (u.busy) return;
  if ((f.typed || "").trim() !== f.peerId || !f.peerId) { u.error = "请输入完整的对端桥 ID 以确认";return; }
  u.busy = true;
  u.error = "";
try {
    await api("/hub/v1/bridge-admin/peers/" + encodeURIComponent(f.peerId) + "?confirm=" + encodeURIComponent(f.typed.trim()), { method: "DELETE", body: { confirm: f.typed.trim(), reason: "console_delete" } });
    u.busy = false;
    state.modal = null;
    showToast("星桥对端已删除（写审计）", "ok");
    await refreshNow();
} catch (err) {
    u.busy = false;
    if (err.status === 401) return;
    u.error = bridgeApiError(err, "删除对端失败");
}
}


export function openKeyRotateRequest() {
  const u = state.bridgeUi;
  u.keyRotate = { reason: "", confirm: false };
  u.error = "";
  u.busy = false;
  state.modal = { type: "bridge-key-rotate-request" };
}

export async function bridgeKeyRotateRequestSubmit() {
  const u = state.bridgeUi;
  const f = u.keyRotate;
  if (u.busy) return;
  const reason = (f.reason || "").trim();
  if (!reason) { u.error = "请填写轮换原因"; return; }
  if (!f.confirm) { u.error = "请勾选强确认后再提交"; return; }
  u.busy = true;
  u.error = "";
  try {
    await api("/hub/v1/bridge-admin/key-rotation", { method: "POST", body: { reason: reason, confirm: true } });
    u.busy = false;
    state.modal = null;
    showToast("桥身份密钥轮换申请已提交，等待非申请人审批人批准", "ok");
    await refreshNow();
  } catch (err) {
    u.busy = false;
    if (err.status === 401) return;
    u.error = nebulaErrorText(err && err.data && (err.data.message || err.data.error), "提交轮换申请失败");
  }
}

export function openKeyRotateDecision(rotationId, action) {
  const u = state.bridgeUi;
  u.keyRotateDecide = { rotationId: rotationId || "", action: action === "reject" ? "reject" : "approve", comment: "", confirm: false };
  u.error = "";
  u.busy = false;
  state.modal = { type: "bridge-key-rotate-decision" };
}

export async function bridgeKeyRotateDecisionSubmit() {
  const u = state.bridgeUi;
  const f = u.keyRotateDecide;
  if (u.busy) return;
  const comment = (f.comment || "").trim();
  if (f.action === "reject" && !comment) { u.error = "拒绝必须填写理由"; return; }
  if (!f.confirm) { u.error = "请勾选强确认后再提交"; return; }
  u.busy = true;
  u.error = "";
  try {
    await api("/hub/v1/bridge-admin/key-rotation/" + encodeURIComponent(f.rotationId) + "/decision", {
      method: "POST", body: { decision: f.action === "reject" ? "rejected" : "approved", comment: comment, confirm: true },
    });
    u.busy = false;
    state.modal = null;
    showToast(f.action === "reject" ? "已拒绝桥身份密钥轮换申请" : "已批准并完成桥身份密钥轮换（新密钥生效，写审计）", "ok");
    await refreshNow();
  } catch (err) {
    u.busy = false;
    if (err.status === 401) return;
    u.error = nebulaErrorText(err && err.data && (err.data.message || err.data.error), f.action === "reject" ? "拒绝轮换申请失败" : "批准轮换申请失败");
  }
}

export async function bridgeDecideJoin(requestId, decision) {
  const u = state.bridgeUi;
  if (!requestId || u.joinBusy[requestId]) return;
  const comment = (u.joinReason[requestId] || "").trim();
  if (decision === "rejected" && !comment) {
    u.joinError[requestId] = "拒绝必须填写理由";
return;
  }
  u.joinBusy[requestId] = true;
  u.joinError[requestId] = "";
try {
    await api("/hub/v1/bridge-admin/requests/" + encodeURIComponent(requestId) + "/decision", { method: "POST", body: { decision, comment } });
    u.joinBusy[requestId] = false;
    delete u.joinReason[requestId];
    delete u.joinError[requestId];
    showToast(decision === "approved" ? "已批准建桥申请：双方自动落配置并尝试互连" : "已拒绝建桥申请：邀请码失效", "ok");
    await refreshNow();
    if (state.route.view === "todo" && state.route.param === "bridgejoin:" + requestId) state.route.param = "";
} catch (err) {
    u.joinBusy[requestId] = false;
    if (err.status === 401) return;
    u.joinError[requestId] = bridgeApiError(err, decision === "approved" ? "批准失败" : "拒绝失败");
}
}

