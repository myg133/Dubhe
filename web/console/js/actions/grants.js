import { api } from "../api/client.js";
import { splitDepts } from "../lib/format.js";
import { nebulaErrorText } from "../lib/grantsFormat.js";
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

export function grantSelKey(peerId, grantId) {
  return String(peerId || "") + "|" + String(grantId || "");
}

export function toggleGrantSelect(peerId, grantId) {
  if (readOnly()) return;
  const u = state.bridgeUi;
  const k = grantSelKey(peerId, grantId);
  if (u.batchSelect[k]) delete u.batchSelect[k];
  else u.batchSelect[k] = true;
}

export function openGrantBatchCreate(peerId, direction) {
  const u = state.bridgeUi;
  u.batchCreate = {
    peerId: peerId || "",
    direction: direction === "inbound_use" ? "inbound_use" : "outbound_expose",
    rows: [{ domain: "", skill: "", version: "=1.0.0", sens: "S1" }],
    localDept: "it-ops", reqDepts: "it-ops", days: "", confirm: false,
  };
  openGrantModal("bridge-grant-batch-create");
}

export function grantBatchAddRow() {
  state.bridgeUi.batchCreate.rows.push({ domain: "", skill: "", version: "=1.0.0", sens: "S1" });
}

export function grantBatchRemoveRow(index) {
  const rows = state.bridgeUi.batchCreate.rows;
  if (rows.length <= 1) return;
  rows.splice(Number(index), 1);
}

export async function bridgeGrantBatchCreateSubmit() {
  const u = state.bridgeUi;
  const f = u.batchCreate;
  if (u.grantBusy) return;
  const rows = Array.isArray(f.rows) ? f.rows : [];
  if (!rows.length) { grantFail("至少填写一条显式能力条目"); return; }
  const items = [];
  const seen = {};
  for (const r of rows) {
    const domain = (r.domain || "").trim();
    const skill = (r.skill || "").trim();
    const version = (r.version || "").trim();
    if (!domain || !skill || !version) { grantFail("每条都必须填写域、能力标识与版本约束"); return; }
    if (domain.includes("*") || skill.includes("*") || version.includes("*")) { grantFail("不支持通配符，请逐条显式授权"); return; }
    const key = domain + "|" + skill;
    if (seen[key]) { grantFail("批量条目中存在重复的能力：" + skill); return; }
    seen[key] = true;
    const item = { direction: f.direction === "inbound_use" ? "inbound_use" : "outbound_expose", domain: domain, skill_id: skill, version_constraint: version, max_sensitivity: r.sens || "S1" };
    if (item.direction === "outbound_expose") {
      const localDept = (f.localDept || "").trim();
      if (localDept) item.local_dept = localDept;
      item.allowed_requester_depts = splitDepts(f.reqDepts);
    }
    const days = Number(f.days || 0);
    if (days > 0) item.expires_at_ms = Date.now() + Math.round(days * 86400000);
    items.push(item);
  }
  if (!f.confirm) { grantFail("请勾选强确认后再提交"); return; }
  u.grantBusy = true;
  u.grantError = "";
  try {
    const res = await api("/hub/v1/bridge-admin/peers/" + encodeURIComponent(f.peerId) + "/capability-grants", {
      method: "POST", body: { confirm: true, items: items },
    });
    u.grantBusy = false;
    state.modal = null;
    const created = res && Array.isArray(res.grants) ? res.grants.length : items.length;
    showToast("已提交 " + created + " 条逐项授权申请（各自独立、可单独吊销，等待审批人批准）", "ok");
    await refreshNow();
  } catch (err) {
    u.grantBusy = false;
    if (err.status === 401) return;
    u.grantError = nebulaErrorText(err && err.data && (err.data.message || err.data.error), "提交批量授权申请失败");
  }
}

export function selectedGrantItems() {
  const u = state.bridgeUi;
  const items = [];
  for (const g of (state.bridgeGrants.items || [])) {
    const k = grantSelKey(g.peer_id, g.grant_id);
    if (u.batchSelect && u.batchSelect[k] && g.state === "pending_approval") {
      items.push({ peer_id: g.peer_id, grant_id: g.grant_id });
    }
  }
  return items;
}

export function openGrantBatchDecision(action) {
  const items = selectedGrantItems();
  if (!items.length) { showToast("请先逐条勾选待审批的授权（不提供一键全开）", "error"); return; }
  const u = state.bridgeUi;
  u.batchDecision = { action: action === "reject" ? "reject" : "approve", items: items, comment: "", confirm: false };
  openGrantModal("bridge-grant-batch-decision");
}

export async function bridgeGrantBatchDecisionSubmit() {
  const u = state.bridgeUi;
  const f = u.batchDecision;
  if (u.grantBusy) return;
  if (!f.items || !f.items.length) { grantFail("未选择任何授权记录"); return; }
  const comment = (f.comment || "").trim();
  if (f.action === "reject" && !comment) { grantFail("拒绝必须填写理由"); return; }
  if (!f.confirm) { grantFail("请勾选强确认后再提交"); return; }
  u.grantBusy = true;
  u.grantError = "";
  try {
    const res = await api("/hub/v1/bridge-admin/capability-grants/batch-decision", {
      method: "POST",
      body: { confirm: true, decision: f.action === "reject" ? "rejected" : "approved", comment: comment, items: f.items },
    });
    u.grantBusy = false;
    state.modal = null;
    for (const it of f.items) delete u.batchSelect[grantSelKey(it.peer_id, it.grant_id)];
    const count = res && Array.isArray(res.grants) ? res.grants.length : f.items.length;
    showToast((f.action === "reject" ? "已逐条拒绝 " : "已逐条批准 ") + count + " 条授权（每条独立记录，可单独吊销）", "ok");
    await refreshNow();
  } catch (err) {
    u.grantBusy = false;
    if (err.status === 401) return;
    u.grantError = nebulaErrorText(err && err.data && (err.data.message || err.data.error), f.action === "reject" ? "批量拒绝失败" : "批量批准失败");
  }
}

export function openManifestPull(peerId) {
  const u = state.bridgeUi;
  u.manifestPull = { peerId: peerId || "", skill: "", version: "", summary: null, error: "", busy: false };
  openGrantModal("bridge-manifest-pull");
}

export async function bridgeManifestPullSubmit() {
  const u = state.bridgeUi;
  const f = u.manifestPull;
  if (f.busy) return;
  const skill = (f.skill || "").trim();
  if (!skill) { f.error = "请填写要按需查看的能力标识"; return; }
  if (skill.includes("*")) { f.error = "不支持通配符：请指定单个能力按需拉取"; return; }
  f.busy = true;
  f.error = "";
  f.summary = null;
  try {
    const res = await api("/hub/v1/bridge-admin/peers/" + encodeURIComponent(f.peerId) + "/capability-manifests/pull", {
      method: "POST", body: { skill_id: skill, version: (f.version || "").trim() },
    });
    f.busy = false;
    f.summary = res && res.summary ? res.summary : null;
    if (!f.summary) f.error = "对端未返回细清单摘要";
    await refreshNow();
  } catch (err) {
    f.busy = false;
    if (err.status === 401) return;
    f.error = nebulaErrorText(err && err.data && (err.data.message || err.data.error), "拉取细清单摘要失败");
  }
}

export function bridgeManifestUseForGrant() {
  const u = state.bridgeUi;
  const s = u.manifestPull && u.manifestPull.summary;
  if (!s) return;
  u.create = {
    peerId: u.manifestPull.peerId || "", direction: "inbound_use",
    domain: s.domain || "", skill: s.skill_id || "", version: "=" + (s.version || ""),
    sens: s.sensitivity || "S1", reqDepts: "it-ops", localDept: "it-ops",
    manifestDigest: s.manifest_digest || "", days: "", confirm: false,
  };
  state.modal = { type: "bridge-grant-create" };
}

export function openCardRenew(peerId) {
  state.bridgeUi.cardRenew = { peerId: peerId || "", confirm: false };
  openGrantModal("bridge-card-renew");
}

export async function bridgeCardRenewSubmit() {
  const u = state.bridgeUi;
  const f = u.cardRenew;
  if (u.grantBusy) return;
  if (!f.confirm) { grantFail("请勾选强确认后再续签"); return; }
  u.grantBusy = true;
  u.grantError = "";
  try {
    await api("/hub/v1/bridge-admin/peers/" + encodeURIComponent(f.peerId) + "/capability-card/renew", {
      method: "POST", body: { confirm: true },
    });
    u.grantBusy = false;
    state.modal = null;
    showToast("本端能力卡已续签新版本（版本链延续，写审计）", "ok");
    await refreshNow();
  } catch (err) {
    u.grantBusy = false;
    if (err.status === 401) return;
    u.grantError = nebulaErrorText(err && err.data && (err.data.message || err.data.error), "续签能力卡失败");
  }
}

export function openCardRefresh(peerId) {
  state.bridgeUi.cardRefresh = { peerId: peerId || "", confirm: false };
  openGrantModal("bridge-card-refresh");
}

export async function bridgeCardRefreshSubmit() {
  const u = state.bridgeUi;
  const f = u.cardRefresh;
  if (u.grantBusy) return;
  if (!f.confirm) { grantFail("请勾选强确认后再刷新"); return; }
  u.grantBusy = true;
  u.grantError = "";
  try {
    const res = await api("/hub/v1/bridge-admin/peers/" + encodeURIComponent(f.peerId) + "/capability-card/refresh", {
      method: "POST", body: { confirm: true },
    });
    u.grantBusy = false;
    state.modal = null;
    const card = res && res.capability_card ? res.capability_card : null;
    if (card && card.verified) showToast("已刷新对端能力卡（验签通过，写审计）", "ok");
    else showToast("对端能力卡刷新未通过校验（未通过即拒绝）", "error");
    await refreshNow();
  } catch (err) {
    u.grantBusy = false;
    if (err.status === 401) return;
    u.grantError = nebulaErrorText(err && err.data && (err.data.message || err.data.error), "刷新对端能力卡失败");
  }
}
