import { copyText } from "../lib/dom.js";
import { go, navigateRoute } from "../state/router.js";
import { state } from "../state/store.js";
import { showToast } from "../state/ui.js";
import { bridgeDecideJoin, bridgeDeleteSubmit, bridgeEditSubmit, bridgeInviteCreate, bridgeJoinSubmit, bridgeManualSubmit, bridgeQuarantineSubmit, bridgeToggleSubmit, openBridgeModal } from "./bridge.js";
import { bridgeGrantCreateSubmit, bridgeGrantDecisionSubmit, bridgeGrantImportSubmit, bridgeGrantSelectPeer, bridgeGrantStateSubmit, bridgeTabSelect, openGrantCreate, openGrantDecision, openGrantImport, openGrantState } from "./grants.js";
import { engageEstop, estopTargetFor, openEstopModal, releaseEstop, scopeAllowed } from "./estop.js";
import { cancelTask, decideApproval, engageTakeover, releaseTakeover, requestBreakGlass, resolveUnknownCombined, runReadonlyCheck } from "./tasks.js";
import { openGateModal } from "./ui.js";
import { exportAuditEvidence } from "../views/modules/AuditEvidenceModule.js";
import { bridgePeersAdmin } from "../state/selectors.js";
import { readOnly } from "../state/session.js";

export function actionAttrs(action, dataset) {
  const ds = Object.assign({}, dataset || {});
  return {
    dataset: Object.assign({ action }, ds),
    onClick: (ev) => {
      if (ev.currentTarget && ev.currentTarget.disabled) return;
      dispatchAction(action, ds, ev);
    },
  };
}

export function dispatchAction(act, ds, ev) {
  const d = ds || {};
  if (act === "export-audit") {
    exportAuditEvidence();
    return;
  }
  if (act === "clear-timeline-stage") {
    state.timelineStage = "";
    return;
  }
  if (act === "backdrop") {
    if (ev && ev.target === ev.currentTarget) state.modal = null;
    return;
  }
  if (act === "close-modal") {
    state.modal = null;
    return;
  }
  if (act === "bridge-invite-open") {
    openBridgeModal("bridge-invite");
    return;
  }
  if (act === "bridge-tab") {
    bridgeTabSelect(d.tab || "peers");
    return;
  }
  if (act === "bridge-grant-peer") {
    bridgeGrantSelectPeer(d.peerId || "");
    return;
  }
  if (act === "bridge-grant-create-open") {
    openGrantCreate(d.peerId || "", d.direction || "outbound_expose");
    return;
  }
  if (act === "bridge-grant-create-submit") {
    bridgeGrantCreateSubmit();
    return;
  }
  if (act === "bridge-grant-decision-open") {
    openGrantDecision(d.peerId || "", d.grantId || "", d.decision || "approve");
    return;
  }
  if (act === "bridge-grant-decision-submit") {
    bridgeGrantDecisionSubmit();
    return;
  }
  if (act === "bridge-grant-state-open") {
    openGrantState(d.peerId || "", d.grantId || "", d.op || "suspend");
    return;
  }
  if (act === "bridge-grant-state-submit") {
    bridgeGrantStateSubmit();
    return;
  }
  if (act === "bridge-grant-import-open") {
    openGrantImport(d.peerId || "");
    return;
  }
  if (act === "bridge-grant-import-submit") {
    bridgeGrantImportSubmit();
    return;
  }
  if (act === "bridge-join-open") {
    state.bridgeUi.join = { endpoint: "", code: "", depts: "it-ops", sens: "S1", note: "", confirm: false };
    openBridgeModal("bridge-join");
    return;
  }
  if (act === "bridge-manual-open") {
    state.bridgeUi.manual = { peerId: "", coreId: "", endpoint: "", pubkey: "", depts: "it-ops", sens: "S1", note: "", enabled: true, confirm: false, fp: "" };
    openBridgeModal("bridge-manual");
    return;
  }
  if (act === "bridge-invite-create") {
    bridgeInviteCreate();
    return;
  }
  if (act === "bridge-join-submit") {
    bridgeJoinSubmit();
    return;
  }
  if (act === "bridge-manual-submit") {
    bridgeManualSubmit();
    return;
  }
  if (act === "bridge-edit-open") {
    const pid = d.peerId || "";
    const p = bridgePeersAdmin().find((x) => x.peer_id === pid);
    if (!p) { showToast("未找到对端 " + pid, "error"); return; }
    state.bridgeUi.edit = { peerId: pid, depts: (p.allowed_depts || []).join(","), sens: p.max_sensitivity || "S1", note: p.note || "", enabled: p.enabled !== false, confirm: false };
    openBridgeModal("bridge-edit");
    return;
  }
  if (act === "bridge-edit-submit") {
    bridgeEditSubmit();
    return;
  }
  if (act === "bridge-toggle-open") {
    state.bridgeUi.toggle = { peerId: d.peerId || "", enabled: d.enable === "1", confirm: false };
    openBridgeModal("bridge-toggle");
    return;
  }
  if (act === "bridge-toggle-submit") {
    bridgeToggleSubmit();
    return;
  }
  if (act === "bridge-quarantine-open") {
    state.bridgeUi.quarantine = { peerId: d.peerId || "", mode: d.mode === "unquarantine" ? "unquarantine" : "quarantine", reason: "", confirm: false };
    openBridgeModal("bridge-quarantine");
    return;
  }
  if (act === "bridge-quarantine-submit") {
    bridgeQuarantineSubmit();
    return;
  }
  if (act === "bridge-delete-open") {
    state.bridgeUi.del = { peerId: d.peerId || "", typed: "" };
    openBridgeModal("bridge-delete");
    return;
  }
  if (act === "bridge-delete-submit") {
    bridgeDeleteSubmit();
    return;
  }
  if (act === "bridge-copy-fp") {
    copyText(d.fp || "", d.target || "");
    return;
  }
  if (act === "bridge-join-approve") {
    bridgeDecideJoin(d.requestId || "", "approved");
    return;
  }
  if (act === "bridge-join-reject") {
    bridgeDecideJoin(d.requestId || "", "rejected");
    return;
  }
  if (act === "open-estop") {
    openEstopModal("global", "");
    return;
  }
  if (act === "open-estop-touchpoint") {
    openEstopModal("touchpoint", d.target || "");
    return;
  }
  if (act === "estop-scope") {
    if (readOnly()) return;
    const sc = d.scope;
    if (!scopeAllowed(sc)) return;
    const f = state.estopForm;
    f.scope = sc;
    f.target = estopTargetFor(sc, "");
    f.phrase = "";
    f.ack = false;
    f.error = "";
    return;
  }
  if (act === "engage-estop") {
    engageEstop();
    return;
  }
  if (act === "release-estop") {
    releaseEstop(d.scope || "global", d.target || "");
    return;
  }
  if (act === "open-gate") {
    openGateModal(d.gate || "policy");
    return;
  }
  if (act === "jump-stage") {
    const stage = d.stage || "";
    state.timelineStage = state.timelineStage === stage ? "" : stage;
    window.requestAnimationFrame(() => {
      const target = document.getElementById("stage-" + stage);
      if (target) target.scrollIntoView({ behavior: "smooth", block: "start" });
    });
    return;
  }
  if (act === "open-audit") {
    state.auditFocus = d.auditId || "";
    state.auditFilter = { event_type: "", task_id: "", keyword: "" };
    go("module", "audit-evidence");
    return;
  }
  if (act === "open-task-audit") {
    const taskId = d.taskId || "";
    state.auditFilter = { event_type: "", task_id: taskId, keyword: "" };
    state.auditFocus = "";
    go("module", "audit-evidence");
    return;
  }
  if (act === "open-feed") {
    const view = d.view || "map";
    const param = d.param || "";
    const auditId = d.auditId || "";
    navigateRoute(view, param, auditId);
    return;
  }
  if (act === "clear-audit-filters") {
    state.auditFilter = { event_type: "", task_id: "", keyword: "" };
    return;
  }
  if (act === "approve" || act === "reject") {
    decideApproval(d.approvalId, act === "approve" ? "approved" : "rejected");
    return;
  }
  if (act === "break-glass") {
    requestBreakGlass(d.approvalId);
    return;
  }
  if (act === "takeover-resolve") {
    const key = d.key || (d.taskId + "|" + d.runId + "|" + d.stepId);
    const resolution = state.unknownResolution[key] || "executed";
    const reason = state.unknownReason[key] || "";
    resolveUnknownCombined(d.taskId, d.runId, d.stepId, resolution, reason, key);
    return;
  }
  if (act === "takeover-task") {
    const taskId = d.taskId;
    engageTakeover("task", taskId, state.takeoverReason[taskId] || "", taskId, "tk:" + taskId);
    return;
  }
  if (act === "takeover-touchpoint") {
    const tpId = d.target;
    engageTakeover("touchpoint", tpId, state.tpTakeoverReason[tpId] || "", tpId, "tk-tp:" + tpId);
    return;
  }
  if (act === "release-takeover") {
    releaseTakeover(d.scope || "task", d.target || "");
    return;
  }
  if (act === "readonly-check") {
    runReadonlyCheck(d.taskId);
    return;
  }
  if (act === "cancel-task") {
    cancelTask(d.taskId);
  }
}
