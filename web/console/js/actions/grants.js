import { api } from "../api/client.js";
import { splitDepts } from "../lib/format.js";
import { refreshNow } from "../state/refresh.js";
import { readOnly } from "../state/session.js";
import { state } from "../state/store.js";
import { showToast } from "../state/ui.js";
import { bridgeApiError } from "./bridge.js";

export function openGrantModal(type, init) {
  if (readOnly()) { showToast("只读视图不可管理能力授权", "error"); return; }
  const u = state.bridgeUi;
  u.grantError = "";
  u.grantBusy = false;
  state.modal = Object.assign({ type: type }, init || {});
}

export function bridgeTabSelect(tab) {
  if (readOnly()) return;
  state.bridgeUi.tab = tab === "grants" ? "grants" : "peers";
  refreshNow();
}

export function bridgeGrantSelectPeer(peerId) {
  if (readOnly()) return;
  state.bridgeUi.peerId = peerId || "";
  refreshNow();
}

export function openGrantCreate(peerId, direction) {
  const u = state.bridgeUi;
  u.create = {
    peerId: peerId || "", direction: direction === "inbound_use" ? "inbound_use" : "outbound_expose",
    domain: "", skill: "", version: "=1.0.0", sens: "S1", reqDepts: "it-ops", localDept: "it-ops",
    manifestDigest: "", days: "", confirm: false,
  };
  openGrantModal("bridge-grant-create");
}

export function openGrantDecision(peerId, grantId, action) {
  const u = state.bridgeUi;
  u.decide = { peerId: peerId || "", grantId: grantId || "", action: action === "reject" ? "reject" : "approve", comment: "", confirm: false };
  openGrantModal("bridge-grant-decision");
}

export function openGrantState(peerId, grantId, action) {
  const u = state.bridgeUi;
  const act = action === "revoke" || action === "resume" ? action : "suspend";
  u.grantState = { peerId: peerId || "", grantId: grantId || "", action: act, reason: "", confirm: false };
  openGrantModal("bridge-grant-state");
}

export function openGrantImport(peerId) {
  const u = state.bridgeUi;
  u.importConfirm = { peerId: peerId || "", confirm: false };
  openGrantModal("bridge-grant-import");
}

function grantFail(msg) {
  state.bridgeUi.grantError = msg;
}

export async function bridgeGrantCreateSubmit() {
  const u = state.bridgeUi;
  const f = u.create;
  if (u.grantBusy) return;
  const domain = (f.domain || "").trim();
  const skill = (f.skill || "").trim();
  const version = (f.version || "").trim();
  const manifestDigest = (f.manifestDigest || "").trim();
  if (!domain) { grantFail("请填写能力所属域"); return; }
  if (!skill) { grantFail("请填写能力标识（逐能力精确授权，不支持通配）"); return; }
  if (!version) { grantFail("请填写版本约束（例：=1.0.0）"); return; }
  if (domain.includes("*") || skill.includes("*") || version.includes("*")) { grantFail("不支持通配符，请逐能力精确授权"); return; }
  if (!f.confirm) { grantFail("请勾选强确认后再提交"); return; }
  const item = {
    direction: f.direction === "inbound_use" ? "inbound_use" : "outbound_expose",
    domain: domain, skill_id: skill, version_constraint: version, max_sensitivity: f.sens || "S1",
  };
  if (item.direction === "outbound_expose") {
    const localDept = (f.localDept || "").trim();
    if (localDept) item.local_dept = localDept;
    item.allowed_requester_depts = splitDepts(f.reqDepts);
  }
  if (manifestDigest) item.manifest_digest = manifestDigest;
  const days = Number(f.days || 0);
  if (days > 0) item.expires_at_ms = Date.now() + Math.round(days * 86400000);
  u.grantBusy = true;
  u.grantError = "";
  try {
    await api("/hub/v1/bridge-admin/peers/" + encodeURIComponent(f.peerId) + "/capability-grants", {
      method: "POST", body: { confirm: true, items: [item] },
    });
    u.grantBusy = false;
    state.modal = null;
    showToast("能力授权申请已提交，等待审批人批准（写审计）", "ok");
    await refreshNow();
  } catch (err) {
    u.grantBusy = false;
    if (err.status === 401) return;
    u.grantError = bridgeApiError(err, "提交授权申请失败");
  }
}

export async function bridgeGrantDecisionSubmit() {
  const u = state.bridgeUi;
  const f = u.decide;
  if (u.grantBusy) return;
  const comment = (f.comment || "").trim();
  if (f.action === "reject" && !comment) { grantFail("拒绝必须填写理由"); return; }
  if (!f.confirm) { grantFail("请勾选强确认后再提交"); return; }
  u.grantBusy = true;
  u.grantError = "";
  try {
    await api("/hub/v1/bridge-admin/peers/" + encodeURIComponent(f.peerId) + "/capability-grants/" + encodeURIComponent(f.grantId) + "/" + (f.action === "reject" ? "reject" : "approve"), {
      method: "POST", body: { confirm: true, comment: comment },
    });
    u.grantBusy = false;
    state.modal = null;
    showToast(f.action === "reject" ? "已拒绝该授权申请（不生效，保留记录）" : "已批准该授权申请（生效中）", "ok");
    await refreshNow();
  } catch (err) {
    u.grantBusy = false;
    if (err.status === 401) return;
    u.grantError = bridgeApiError(err, f.action === "reject" ? "拒绝失败" : "批准失败");
  }
}

export async function bridgeGrantStateSubmit() {
  const u = state.bridgeUi;
  const f = u.grantState;
  if (u.grantBusy) return;
  const reason = (f.reason || "").trim();
  if ((f.action === "suspend" || f.action === "revoke") && !reason) { grantFail("暂停与吊销必须填写理由"); return; }
  if (!f.confirm) { grantFail("请勾选强确认后再提交"); return; }
  u.grantBusy = true;
  u.grantError = "";
  try {
    await api("/hub/v1/bridge-admin/peers/" + encodeURIComponent(f.peerId) + "/capability-grants/" + encodeURIComponent(f.grantId) + "/" + f.action, {
      method: "POST", body: { confirm: true, reason: reason },
    });
    u.grantBusy = false;
    state.modal = null;
    showToast(f.action === "revoke" ? "授权已吊销（立即生效，不可恢复）" : (f.action === "suspend" ? "授权已暂停" : "授权已恢复"), "ok");
    await refreshNow();
  } catch (err) {
    u.grantBusy = false;
    if (err.status === 401) return;
    u.grantError = bridgeApiError(err, "变更授权状态失败");
  }
}

export async function bridgeGrantImportSubmit() {
  const u = state.bridgeUi;
  const f = u.importConfirm;
  if (u.grantBusy) return;
  if (!f.confirm) { grantFail("请勾选强确认后再导入"); return; }
  u.grantBusy = true;
  u.grantError = "";
  try {
    const res = await api("/hub/v1/bridge-admin/peers/" + encodeURIComponent(f.peerId) + "/capability-grants/import", {
      method: "POST", body: { confirm: true },
    });
    u.grantBusy = false;
    state.modal = null;
    const created = res && res.imported !== undefined ? res.imported : (res && res.grants ? res.grants.length : 0);
    showToast("已从既有白名单生成授权草案（" + created + " 条），逐条待审批后可切换为能力级授权", "ok");
    await refreshNow();
  } catch (err) {
    u.grantBusy = false;
    if (err.status === 401) return;
    u.grantError = bridgeApiError(err, "导入失败");
  }
}
