import { statusBadge } from "../../components/Badges.js";
import { actionButton, card, emptyBox, routeButton, simpleTable } from "../../components/Primitives.js";
import { auditPhrase, fmtWhen, humanText, shortText, taskLabel } from "../../lib/format.js";
import { e } from "../../lib/html.js";
import { selectedModuleId } from "../../state/selectors.js";
import { canReadonlyCheck, readOnly } from "../../state/session.js";
import { state } from "../../state/store.js";
import { renderApprovalModule } from "./ApprovalModule.js";
import { renderAuditModule } from "./AuditEvidenceModule.js";
import { renderCommandReceiptModule } from "./CommandReceiptModule.js";
import { renderEventsModule } from "./EventsFunnelModule.js";
import { renderOrchestrationModule } from "./OrchestrationModule.js";
import { renderReconcileModule } from "./ReconcileModule.js";
import { renderSituationModule } from "./SituationMemoryModule.js";
import { renderStorageModule } from "./StorageModule.js";

export function moduleRelated(tasks) {
  const list = (tasks || []).slice(0, 8);
  return card("关联任务", routeButton("任务看板 →", "module", "orchestration", { sm: true }),
    list.length ? simpleTable(["任务", "状态", "更新时间", "入口"], list.map((t) => [
      e("span", { class: "tiny break" }, taskLabel(t)),
      statusBadge(t.status),
      e("span", { class: "tiny mono" }, fmtWhen(t.updated_at_ms)),
      routeButton("时间线", "timeline", t.task_id, { sm: true })
    ]), "暂无任务", { compact: true }) : emptyBox("暂无任务")
  );
}


export function moduleAudit(types, limit) {
  const set = new Set(types || []);
  const rows = (state.audit.records || []).filter((r) => set.size === 0 || set.has(r.event_type)).sort((a, b) => (b.seq || 0) - (a.seq || 0)).slice(0, limit || 10);
  return card("最近活动", routeButton("审计与证据 →", "module", "audit-evidence", { sm: true }),
    rows.length ? simpleTable(["时间", "动作", "操作者", "详情"], rows.map((r) => [
      e("span", { class: "tiny mono" }, fmtWhen(r.timestamp_ms)),
      e("span", { class: "tiny" }, auditPhrase(r)),
      e("span", { class: "tiny" }, (r.principal && r.principal.user_id) || r.requester_id || "—"),
      e("span", { class: "tiny muted break" }, shortText(humanText(r.detail || ""), 72))
    ]), "暂无活动", { compact: true }) : emptyBox("暂无活动")
  );
}


export function moduleHeader() {
  return null;
}


export function renderModule() {
  const id = selectedModuleId();
  switch (id) {
    case "events-funnel": return renderEventsModule();
    case "orchestration": return renderOrchestrationModule();
    case "approval": return renderApprovalModule();
    case "command-receipt": return renderCommandReceiptModule();
    case "reconcile-unknown": return renderReconcileModule();
    case "situation-memory": return renderSituationModule();
    case "audit-evidence": return renderAuditModule();
    case "storage-runtime": return renderStorageModule();
    default: return e("div", null, emptyBox("选择左侧模块查看细节"));
  }
}


export function renderReadonlyActionInline(taskId) {
  if (readOnly() || !taskId) return null;
  const allowed = canReadonlyCheck();
  return actionButton("只读核对 get_ticket", "readonly-check", { taskId }, { sm: true, disabled: !allowed || Boolean(state.busy["ro:" + taskId]), title: allowed ? "只读工具；不落任务与记忆；写审计" : "需要值班/运维角色" });
}

