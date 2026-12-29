import { api } from "../api/client.js";
import { ESTOP_PHRASE } from "../lib/constants.js";
import { scopeText } from "../lib/format.js";
import { refreshNow } from "../state/refresh.js";
import { taskById, touchpointViews } from "../state/selectors.js";
import { perms, readOnly } from "../state/session.js";
import { state } from "../state/store.js";
import { showToast } from "../state/ui.js";

export function scopeAllowed(scope) {
  if (readOnly()) return false;
  return scope === "global" ? Boolean(perms().estop_global) : Boolean(perms().estop_local);
}


export function estopTargetFor(scope, target) {
  if (scope === "global") return "";
  const t = String(target || "");
  if (scope === "touchpoint") {
    const list = touchpointViews();
    if (t && list.some((x) => x.id === t)) return t;
    return list.length ? list[0].id : "";
  }
  if (scope === "task") {
    if (t && taskById(t)) return t;
    const nonTerminal = state.tasks.find((x) => !["succeeded", "failed", "canceled", "rejected"].includes(x.status));
    if (nonTerminal) return nonTerminal.task_id;
    return state.tasks.length ? state.tasks[0].task_id : "";
  }
  if (scope === "dept") {
    if (t) return t;
    if (state.identity && state.identity.dept_id) return state.identity.dept_id;
    const withDept = state.tasks.find((x) => x.dept_id);
    return withDept ? withDept.dept_id : "";
  }
  return "";
}


export function openEstopModal(scope, target) {
  if (readOnly()) {
    showToast("auditor 只读视图不含急停入口", "error");
    return;
  }
  if (!scopeAllowed(scope)) {
    showToast("当前身份无此范围急停权限", "error");
    return;
  }
  state.estopForm = { scope: scope || "global", target: estopTargetFor(scope || "global", target || ""), reason: "", ack: false, phrase: "", error: "" };
  state.modal = { type: "estop" };
}

export async function engageEstop() {
  const f = state.estopForm;
  if (state.busy.estop) return;
  const scope = f.scope;
  const target = scope === "global" ? "" : (f.target || "").trim();
  const reason = (f.reason || "").trim();
  if (scope === "global" && (f.phrase || "").trim() !== ESTOP_PHRASE) {
    f.error = "全局急停二次确认语不匹配";
return;
  }
  state.busy.estop = true;
  f.error = "";
try {
    await api("/hub/v1/estop", { method: "POST", body: { scope, target, reason } });
    state.busy.estop = false;
    state.modal = null;
    state.estopForm = { scope: "global", target: "", reason: "", ack: false, phrase: "", error: "" };
    showToast(scope === "global" ? "全局急停已触发（二次确认通过，审计已记录）" : "急停已触发（" + scopeText(scope) + "）", "ok");
    await refreshNow();
} catch (err) {
    state.busy.estop = false;
    if (err.status === 401) return;
    f.error = err.status === 403 ? "无权限触发该范围急停（服务端 403）：" + err.message : "急停触发失败：" + err.message;
}
}


export async function releaseEstop(scope, target) {
  if (state.busy.estop) return;
  state.busy.estop = true;
  const f = state.estopForm;
  f.error = "";
try {
    await api("/hub/v1/estop/release", { method: "POST", body: { scope, target: target || "" } });
    state.busy.estop = false;
    showToast("急停已解除（" + scopeText(scope) + (target ? " " + target : "") + "）", "ok");
    await refreshNow();
} catch (err) {
    state.busy.estop = false;
    if (err.status === 401) return;
    f.error = err.status === 403 ? "无权限解除该范围急停（服务端 403）" : "解除急停失败：" + err.message;
}
}

