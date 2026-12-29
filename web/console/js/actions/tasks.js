import { api } from "../api/client.js";
import { humanStatus } from "../lib/format.js";
import { refreshNow } from "../state/refresh.js";
import { routeHash } from "../state/router.js";
import { todoItems } from "../state/selectors.js";
import { state } from "../state/store.js";
import { showToast } from "../state/ui.js";
import { validReveal } from "../views/TodoView.js";

export async function decideApproval(approvalId, decision) {
  const a = state.approvals.find((x) => x.approval_id === approvalId);
  if (!a || state.busy[approvalId]) return;
  const currentTodoKey = "approval:" + approvalId;
  const onThisTodo = state.route.view === "todo" && state.route.param === currentTodoKey;
  const todoBefore = onThisTodo ? todoItems() : null;
  const comment = (state.comments[approvalId] || "").trim();
  delete state.conflicts[approvalId];
  if (decision === "rejected" && !comment) {
    state.conflicts[approvalId] = "拒绝必须填写理由（服务端会返回 400）";
return;
  }
  const reveal = validReveal(approvalId);
  const argsDigest = reveal ? reveal.args_digest : a.args_digest;
  if (!argsDigest) {
    state.conflicts[approvalId] = "缺少 args_digest：请先 揭示";
return;
  }
  state.busy[approvalId] = true;
try {
    const res = await api("/hub/v1/approvals/" + encodeURIComponent(approvalId) + "/decision", {
      method: "POST",
      body: {
        approval_id: approvalId, args_digest: argsDigest, decision, comment,
        idempotency_key: "console-" + approvalId + "-" + ((state.identity && state.identity.subject) || "u") + "-" + decision + "-" + Date.now()
      }
    });
    delete state.comments[approvalId];
    delete state.bgReveal[approvalId];
    delete state.bgReason[approvalId];
    if (decision === "rejected") showToast("已拒绝审批", "ok");
    else if (res && res.final) showToast("审批已通过并签发凭证", "ok");
    else showToast("已记录审批进度 " + ((res && res.approvers) ? res.approvers.length : 0) + "/" + ((res && res.required_approvals) || a.required_approvals || 1), "ok");
    delete state.busy[approvalId];
    await refreshNow();
    if (todoBefore) {
      const remaining = todoItems();
      const stillThere = remaining.some((x) => x.key === currentTodoKey);
      if (!stillThere) {
        const beforeIdx = todoBefore.findIndex((x) => x.key === currentTodoKey);
        let next = null;
        for (let i = beforeIdx + 1; i < todoBefore.length; i += 1) {
          const hit = remaining.find((x) => x.key === todoBefore[i].key);
          if (hit) { next = hit; break; }
        }
        if (!next && remaining.length) next = remaining[0];
        if (next) {
          state.route.param = next.key;
          state.todoNotice = { kind: "advance", from: currentTodoKey, to: next.key, text: next.title };
          try { history.replaceState(null, "", routeHash("todo", next.key)); } catch (err) { void err; }
        } else {
          state.route.param = "";
          state.todoNotice = { kind: "done", from: currentTodoKey, text: (decision === "rejected" ? "已拒绝 · " : "已批准 · ") + (a.tool_name || "审批") };
          try { history.replaceState(null, "", routeHash("todo", "")); } catch (err) { void err; }
        }
      }
    }
} catch (err) {
    delete state.busy[approvalId];
    if (err.status === 401) return;
    const code = err.code || "";
    const data = err.data || {};
    if (code === "ERR_CN_APPROVAL_NOT_PENDING") {
      const st = (data.approval && data.approval.status) || "unknown";
      state.conflicts[approvalId] = "审批状态冲突：该审批当前状态为 " + st + "（" + code + "）";
      const local = state.approvals.find((x) => x.approval_id === approvalId);
      if (local && data.approval && data.approval.status) local.status = data.approval.status;
    } else if (code === "ERR_CN_APPROVAL_ARGS_MISMATCH") {
      state.conflicts[approvalId] = "参数摘要冲突：args_digest 与审批记录不一致，请刷新后重试";
    } else if (code === "ERR_CN_APPROVAL_REASON_REQUIRED") {
      state.conflicts[approvalId] = "拒绝必须填写非空理由（服务端 400）";
    } else if (code === "ERR_CN_APPROVAL_FORBIDDEN" || err.status === 403) {
      state.conflicts[approvalId] = "无审批权限或审批人无效：" + (data.message || err.message);
    } else {
      state.conflicts[approvalId] = "操作失败：" + (code ? code + " · " : "") + (data.message || err.message);
    }
    await refreshNow();
}
}


export async function requestBreakGlass(approvalId) {
  const reason = (state.bgReason[approvalId] || "").trim();
  if (!reason) {
    state.bgError[approvalId] = "break-glass 必须填写原因";
return;
  }
  if (state.busy["bg:" + approvalId]) return;
  state.busy["bg:" + approvalId] = true;
  state.bgError[approvalId] = "";
try {
    const res = await api("/hub/v1/approvals/" + encodeURIComponent(approvalId) + "/break_glass", { method: "POST", body: { reason } });
    state.bgReveal[approvalId] = res;
    state.busy["bg:" + approvalId] = false;
    showToast("break-glass 已揭示（审计 " + (res.audit_id || "—") + "，60s 内有效）", "ok");
} catch (err) {
    state.busy["bg:" + approvalId] = false;
    if (err.status === 401) return;
    state.bgError[approvalId] = "揭示失败：" + (err.code ? err.code + " · " : "") + err.message;
}
}


export async function resolveUnknownCombined(taskId, runId, stepId, resolution, reason, key) {
  if (state.busy["unknown:" + key]) return;
  if (!reason.trim()) {
    state.unknownError[key] = "判定原因必填";
return;
  }
  state.busy["unknown:" + key] = true;
  state.unknownError[key] = "";
const takeReason = "人工判定接管：" + reason.trim();
  let taken = false;
  try {
    await api("/hub/v1/takeover", { method: "POST", body: { scope: "task", target: taskId, reason: takeReason } });
    taken = true;
    await api("/hub/v1/unknown/resolve", { method: "POST", body: { task_id: taskId, run_id: runId, step_id: stepId, resolution, reason: reason.trim() } });
    await api("/hub/v1/takeover/release", { method: "POST", body: { scope: "task", target: taskId } });
    delete state.unknownReason[key];
    delete state.busy["unknown:" + key];
    showToast("已接管并判定：" + humanStatus(resolution) + "（审计已记录）", "ok");
    await refreshNow();
} catch (err) {
    delete state.busy["unknown:" + key];
    if (err.status === 401) return;
    if (taken) {
      try { await api("/hub/v1/takeover/release", { method: "POST", body: { scope: "task", target: taskId } }); } catch (err2) { void err2; }
    }
    if (err.status === 409) state.unknownError[key] = "判定冲突：记录已用不同结论判定或任务状态变化（409 · " + (err.code || "") + "）";
    else if (err.status === 403) state.unknownError[key] = "无权限：" + (err.code || "") + " · " + err.message;
    else if (err.status === 404) state.unknownError[key] = "判定记录不存在（404）";
    else state.unknownError[key] = "合并判定失败：" + (err.code ? err.code + " · " : "") + err.message;
    await refreshNow();
}
}


export async function engageTakeover(scope, target, reason, errKey, busyKey) {
  if (state.busy[busyKey]) return;
  state.busy[busyKey] = true;
  state.takeoverError[target] = "";
  state.tpError[target] = "";
  if (errKey) state.takeoverError[errKey] = "";
try {
    await api("/hub/v1/takeover", { method: "POST", body: { scope, target, reason: (reason || "").trim() } });
    state.busy[busyKey] = false;
    state.takeoverReason[target] = "";
    state.tpTakeoverReason[target] = "";
    showToast("已发起接管，自动执行与主动触发已暂停", "ok");
    await refreshNow();
} catch (err) {
    state.busy[busyKey] = false;
    if (err.status === 401) return;
    let msg = "接管失败：" + (err.code ? err.code + " · " : "") + err.message;
    if (err.status === 403) msg = "无权限发起接管（服务端 403）：需要接管角色";
    else if (err.status === 409) msg = "任务已终态且无待人工判定记录，不能单独接管（409）；结果待确认的终态任务请使用“接管并判定”。";
    else if (err.status === 404) msg = "目标不存在（404）";
    if (scope === "touchpoint") state.tpError[target] = msg;
    else state.takeoverError[errKey || target] = msg;
}
}


export async function releaseTakeover(scope, target) {
  const key = "rel:" + scope + ":" + target;
  if (state.busy[key]) return;
  state.busy[key] = true;
try {
    await api("/hub/v1/takeover/release", { method: "POST", body: { scope, target } });
    state.busy[key] = false;
    showToast("已交还控制权，接管审计已记录", "ok");
    await refreshNow();
} catch (err) {
    state.busy[key] = false;
    if (err.status === 401) return;
    const msg = "交还失败：" + (err.code ? err.code + " · " : "") + err.message;
    if (scope === "touchpoint") state.tpError[target] = msg;
    else state.takeoverError[target] = msg;
}
}


export async function runReadonlyCheck(taskId) {
  const key = "ro:" + taskId;
  if (state.busy[key]) return;
  state.busy[key] = true;
  delete state.readonlyError[taskId];
try {
    const res = await api("/hub/v1/tasks/" + encodeURIComponent(taskId) + "/readonly-check", { method: "POST", body: {} });
    state.readonlyResult[taskId] = res;
    state.busy[key] = false;
    showToast("只读核对完成：" + humanStatus(res.outcome || res.decision || "—") + " · 不落记忆", "ok");
    await refreshNow();
} catch (err) {
    state.busy[key] = false;
    if (err.status === 401) return;
    state.readonlyError[taskId] = "只读核对失败：" + (err.code ? err.code + " · " : "") + err.message;
}
}


export async function cancelTask(taskId) {
  const key = "cancel:" + taskId;
  if (state.busy[key]) return;
  const reason = (state.cancelReason[taskId] || "").trim();
  state.busy[key] = true;
  state.cancelError[taskId] = "";
try {
    await api("/hub/v1/tasks/" + encodeURIComponent(taskId) + "/cancel", { method: "POST", body: { reason: reason || "console_cancel" } });
    state.busy[key] = false;
    delete state.cancelReason[taskId];
    showToast("取消请求已受理", "ok");
    await refreshNow();
} catch (err) {
    state.busy[key] = false;
    if (err.status === 401) return;
    state.cancelError[taskId] = "取消失败：" + (err.code ? err.code + " · " : "") + err.message;
}
}

