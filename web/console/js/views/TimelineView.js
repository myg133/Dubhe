import { actionAttrs } from "../actions/dispatch.js";
import { chip, sideEffectBadge, statusBadge } from "../components/Badges.js";
import { actionButton, card, emptyBox, idBox, routeButton, simpleTable } from "../components/Primitives.js";
import { TIMELINE_STAGE_TITLES } from "../lib/constants.js";
import { auditPhrase, countdown, fmtWhen, humanStatus, humanText, shortText } from "../lib/format.js";
import { e } from "../lib/html.js";
import { go } from "../state/router.js";
import { activeTakeoverForTask, approvalsForTask, auditForTask, effectiveApprovalStatus, receiptsForTask, selectedTimelineTask, todoItems, unknownsForTask } from "../state/selectors.js";
import { eventHuman } from "../state/feeds.js";
import { canCancelTask, canTakeover, readOnly } from "../state/session.js";
import { state } from "../state/store.js";
import { renderReadonlyAction } from "./TodoView.js";

export function timelineStageForAudit(r) {
  const ev = String((r && r.event_type) || "");
  const dec = String((r && r.decision) || "");
  if (ev === "command") return "command";
  if (ev === "receipt") return "receipt";
  if (ev === "approval") return "approval";
  if (ev === "reconcile" || ev === "takeover" || ev === "unknown" || ev === "budget") return "reconcile";
  if (ev === "admin" && (dec === "task_terminal" || dec === "task_canceling")) return "reconcile";
  if (ev === "event") return "event";
  if (ev === "funnel" || ev === "trigger") return "funnel";
  return "task";
}


export function renderTimeline() {
  const task = selectedTimelineTask();
  if (!task) {
    return e("div", { class: "empty-page" },
      e("div", { class: "empty-title" }, "暂无任务"),
      e("div", { class: "empty-sub" }, "当前可见范围内没有任务。")
    );
  }
  const taskId = task.task_id;
  const audits = auditForTask(taskId).slice().sort((a, b) => (a.seq || 0) - (b.seq || 0));
  const grouped = { event: [], funnel: [], task: [], approval: [], command: [], receipt: [], reconcile: [] };
  for (const r of audits) grouped[timelineStageForAudit(r)].push(r);
  const stageKeys = ["event", "funnel", "task", "approval", "command", "receipt", "reconcile"];
  const selectedStage = stageKeys.includes(state.timelineStage) ? state.timelineStage : "";
  const approvals = approvalsForTask(taskId);
  const receipts = receiptsForTask(taskId);
  const unknownRecs = unknownsForTask(taskId);
  const takeover = activeTakeoverForTask(taskId);
  const event = state.events.find((ev) => ev.event_id && ev.event_id === task.event_id) || state.events.find((ev) => ev.seq === task.event_cursor) || null;
  const steps = task.steps || [];
  const funnel = (state.pipeline && state.pipeline.funnel) || {};
  const hasApproval = approvals.length > 0;
  const approvalPending = approvals.some((a) => effectiveApprovalStatus(a) === "pending");
  const approvalBad = approvals.some((a) => ["rejected", "expired", "canceled"].includes(effectiveApprovalStatus(a)));
  const commandAudits = audits.filter((r) => r.event_type === "command");
  const hasCommand = steps.some((s) => s.status !== "pending") || receipts.length > 0 || commandAudits.length > 0;
  const hasReceipt = receipts.length > 0;
  const badReceipt = receipts.some((r) => ["failed", "denied"].includes(r.outcome) || r.decision === "denied");
  const reconciling = steps.some((s) => s.status === "reconciling");
  const unknownPending = unknownRecs.some((u) => u.status === "pending_manual_reconciliation");
  const stageStateChip = (st) => chip(st === "done" ? "完成" : st === "active" ? "进行中" : st === "failed" ? "异常" : "未触发", st === "done" ? "ok" : st === "active" ? "info" : st === "failed" ? "danger" : "outline", "sm");

  const stageDefs = [
    { key: "event", title: "事件", state: "done", time: task.created_at_ms, summary: event ? (eventHuman(event) + " · " + (event.source || "—")) : "由事件或星门意图触发" },
    { key: "funnel", title: "漏斗", state: "done", time: 0, summary: "L1 " + (funnel.l1_passed || 0) + "/" + (funnel.l1_entered || 0) + " 通过 · 触发任务" },
    { key: "task", title: "任务", state: task.status === "succeeded" ? "done" : (["failed", "canceled", "rejected"].includes(task.status) ? "failed" : "active"), time: task.updated_at_ms, summary: humanText(task.intent_summary || "—") },
    { key: "approval", title: "审批", state: !hasApproval ? "idle" : (approvalPending ? "active" : (approvalBad ? "failed" : "done")), time: hasApproval ? approvals[0].expires_at_ms : 0, summary: !hasApproval ? "未触发审批" : "审批 " + approvals.length + " 条 · " + approvals.map((a) => humanStatus(effectiveApprovalStatus(a))).join(" / ") },
    { key: "command", title: "命令", state: !hasCommand ? "idle" : (steps.some((s) => ["dispatched", "acked", "reconciling"].includes(s.status)) ? "active" : "done"), time: commandAudits.length ? commandAudits[commandAudits.length - 1].timestamp_ms : 0, summary: hasCommand ? "已下发 " + Math.max(commandAudits.length, steps.filter((s) => s.status !== "pending").length) + " 步" : "尚未下发" },
    { key: "receipt", title: "回执", state: !hasReceipt ? (reconciling || unknownPending ? "active" : "idle") : (badReceipt ? "failed" : "done"), time: receipts.length ? (receipts[0].finished_at_ms || receipts[0].started_at_ms) : 0, summary: hasReceipt ? "回执 " + receipts.length + " 条 · " + (badReceipt ? "含失败" : "正常") : (reconciling ? "等待回执" : "暂无回执") },
    { key: "reconcile", title: "对账", state: task.reconciled ? "done" : (unknownPending ? "failed" : (reconciling || takeover || task.taken_over ? "active" : "idle")), time: 0, summary: task.reconciled ? "已对账收敛" : unknownPending ? "待人工判定" : reconciling ? (takeover || task.takeover_paused ? "已接管 · 对账冻结" : "对账中") : (hasReceipt ? "无需对账" : "未进入") }
  ];
  for (const s of stageDefs) s.audits = grouped[s.key] || [];

  const rail = e("div", { class: "chain-rail" }, stageDefs.map((s) => e("button", {
    type: "button", class: "rail-node " + s.state + (selectedStage === s.key ? " selected" : ""), ...actionAttrs("jump-stage", { stage: s.key }), title: s.title + " · 审计 " + s.audits.length + " 条"
  },
    e("span", { class: "rail-title" }, s.title),
    e("span", { class: "rail-sub" }, s.state === "done" ? "完成" : s.state === "active" ? "进行中" : s.state === "failed" ? "异常" : "未触发"),
    s.audits.length ? e("span", { class: "rail-count" }, "审计 " + s.audits.length) : null
  )));

  const stepsTable = steps.length ? simpleTable(["工具", "状态", "结果", "副作用"], steps.map((st) => [
    e("span", { class: "mono tiny" }, st.tool_name || "—"),
    statusBadge(st.status),
    e("span", { class: "tiny" }, humanStatus(st.outcome || "—")),
    st.side_effect ? sideEffectBadge(st.side_effect) : "—"
  ]), "暂无步骤", { compact: true }) : null;

  const approvalsTable = approvals.length ? simpleTable(["工具", "状态", "进度", "到期"], approvals.map((a) => [
    e("span", { class: "mono tiny" }, a.tool_name || "—"),
    statusBadge(effectiveApprovalStatus(a)),
    e("span", { class: "tiny" }, ((a.approvers || []).length) + "/" + (a.required_approvals || 1) + (a.trimmed ? " · 已裁剪" : "")),
    a.expires_at_ms ? countdown(a.expires_at_ms) : "—"
  ]), "暂无审批", { compact: true }) : null;

  const receiptsTable = receipts.length ? simpleTable(["工具", "种类", "结果", "验签", "对账"], receipts.map((r) => [
    e("span", { class: "mono tiny" }, r.tool_name || "—"),
    e("span", { class: "tiny" }, r.kind === "reconcile" ? "对账" : "执行"),
    e("span", { class: "tiny" }, humanStatus(r.outcome || r.decision || "—")),
    e("span", { class: "tiny" }, r.signature_valid ? "已验证" : "未验证"),
    e("span", { class: "tiny" }, humanStatus(r.reconcile_status || "—"))
  ]), "暂无回执", { compact: true }) : null;

  const unknownTable = unknownRecs.length ? simpleTable(["步骤", "状态", "判定", "原因"], unknownRecs.map((u) => [
    e("span", { class: "mono tiny" }, u.step_id || "—"),
    statusBadge(u.status),
    e("span", { class: "tiny" }, u.resolution ? "判定：" + humanStatus(u.resolution) : "—"),
    e("span", { class: "tiny break" }, shortText(u.reason || "—", 42))
  ]), "暂无结果判定记录", { compact: true }) : null;

  const commandTable = commandAudits.length ? simpleTable(["时间", "动作", "操作者"], commandAudits.slice(-5).map((r) => [
    e("span", { class: "tiny mono" }, fmtWhen(r.timestamp_ms)),
    e("span", { class: "tiny" }, auditPhrase(r)),
    e("span", { class: "tiny" }, (r.principal && r.principal.user_id) || r.requester_id || "—")
  ]), "无命令审计", { compact: true }) : null;

  const stageAuditRow = (r) => e("button", {
    type: "button", class: "stage-audit-row", ...actionAttrs("open-audit", { auditId: r.audit_id || "" })
  },
    e("span", { class: "mono tiny muted" }, fmtWhen(r.timestamp_ms)),
    e("span", { class: "stage-audit-main" }, auditPhrase(r)),
    e("span", { class: "tiny muted" }, (r.principal && r.principal.user_id) || r.requester_id || "")
  );

  const stageCards = stageDefs.map((s) => e("section", { class: "stage-card " + s.state + (selectedStage === s.key ? " linked" : ""), id: "stage-" + s.key },
    e("div", { class: "stage-head" },
      e("div", { class: "stage-left" }, e("span", { class: "stage-title" }, s.title), stageStateChip(s.state)),
      e("span", { class: "stage-time" }, s.time ? fmtWhen(s.time) : "—")
    ),
    selectedStage === s.key ? e("div", { class: "stage-audits", dataset: { stageAudits: s.key } },
      s.audits.length ? s.audits.slice().reverse().slice(0, 12).map(stageAuditRow) : e("div", { class: "stage-audit-empty" }, "本阶段无审计锚点")
    ) : null,
    e("p", { class: "stage-summary" }, s.summary),
    s.key === "event" ? e("div", { class: "meta-line" }, "来源 " + (task.source || "—") + " · 星锚 " + (task.source_touchpoint || "—")) : null,
    s.key === "funnel" ? e("div", { class: "meta-line" }, "模型 " + (task.model_tier || task.model_profile || "—") + " · 敏感度 " + (task.max_sensitivity || "—") + " · 预算工具调用 " + (task.budget ? task.budget.max_tool_calls : "—")) : null,
    s.key === "task" ? e("div", null, e("div", { class: "meta-line" }, [task.requester || "—", task.dept_id || "—", "工具调用 " + (task.used_tool_calls || 0), "Token 用量 " + (task.token_usage || 0)].join(" · ")), stepsTable ? e("div", { class: "mt8" }, stepsTable) : null) : null,
    s.key === "approval" ? approvalsTable : null,
    s.key === "command" ? commandTable : null,
    s.key === "receipt" ? receiptsTable : null,
    s.key === "reconcile" ? e("div", null, e("div", { class: "meta-line" }, (task.reconciled ? "已对账" : "未对账") + " · " + (task.taken_over ? "已接管" : "未接管") + (task.takeover_paused ? " · 已冻结" : "")), unknownTable ? e("div", { class: "mt8" }, unknownTable) : null) : null,
    s.key === "reconcile" && (reconciling || takeover || task.taken_over) && !readOnly() ? e("div", { class: "mt8" }, renderReadonlyAction(taskId)) : null
  ));

  const sideAudits = selectedStage ? grouped[selectedStage] : audits.slice().reverse().slice(0, 8);
  const anchorRows = sideAudits.length ? sideAudits.slice().reverse().slice(0, 16).map((r) => e("button", {
    type: "button", class: "anchor-row", ...actionAttrs("open-audit", { auditId: r.audit_id || "" })
  },
    e("span", { class: "anchor-time" }, fmtWhen(r.timestamp_ms)),
    e("span", { class: "anchor-main" }, auditPhrase(r)),
    e("span", { class: "anchor-actor" }, (r.principal && r.principal.user_id) || r.requester_id || "")
  )) : emptyBox(selectedStage ? "本阶段无审计锚点" : "暂无审计记录");

  const fed = task.federation || null;
  const corr = fed && fed.correlation_id ? fed.correlation_id : "";
  const techRows = [
    ["task_id", task.task_id],
    ["event_id", task.event_id || (event && event.event_id)],
    ["trace_id", task.trace_id],
    ["run_id", task.run_id],
    ["trigger", task.trigger_id],
    ["approvals", approvals.map((a) => a.approval_id).join(", ")],
    ["receipts", receipts.map((r) => r.receipt_id).join(", ")],
    ["manifest", task.trimmed ? "" : (task.manifest_id || "") + (task.manifest_hash ? " · " + task.manifest_hash : "")],
    ["correlation_id", corr],
    ["federation", fed ? ["根核 " + (fed.root_core_id || "—"), "第 " + (fed.hop_index || 1) + " 跳", fed.inbound ? "被叫核（入站）" : "发起核（出站）", fed.federated_subject || ""].filter(Boolean).join(" · ") : ""]
  ];
  const techBox = idBox("技术标识", techRows);

  const side = e("div", { class: "timeline-side" },
    e("div", { class: "card side-panel", dataset: { auditStage: selectedStage || "all" } },
      e("div", { class: "card-head" },
        e("div", { class: "panel-title" }, selectedStage ? "审计 · " + TIMELINE_STAGE_TITLES[selectedStage] : "审计"),
        e("div", { class: "row" },
          selectedStage ? actionButton("全部", "clear-timeline-stage", null, { sm: true }) : null,
          chip(sideAudits.length + " 条", "outline", "sm"),
          chip("valid=" + String((state.audit.chain || {}).valid === true), (state.audit.chain || {}).valid === true ? "ok" : "danger", "sm")
        )
      ),
      e("div", { class: "anchor-list" }, anchorRows)
    ),
    techBox ? e("div", { class: "card side-panel tech-card" }, techBox) : null,
    taskActionSide(task, takeover)
  );

  return e("div", null,
    e("div", { class: "toolbar mb10" },
      e("select", {
        id: "task-select", class: "select", value: taskId, onChange: (ev) => { if (ev.target.value) go("timeline", ev.target.value); }
      }, state.tasks.slice().sort((a, b) => (b.updated_at_ms || 0) - (a.updated_at_ms || 0)).map((t) => e("option", { value: t.task_id, selected: t.task_id === taskId }, humanStatus(t.status) + " · " + shortText(humanText(t.intent_summary || t.task_id), 46) + " · " + fmtWhen(t.updated_at_ms)))),
      e("span", { class: "spacer" }),
      task.trimmed ? chip("已裁剪", "violet", "sm") : null,
      taskActionSide && itemKeyForTask(taskId) ? routeButton("决策简报", "todo", itemKeyForTask(taskId), { sm: true }) : null
    ),
    e("div", { class: "timeline-summary" },
      statusBadge(task.status),
      e("span", { class: "ts-title" }, humanText(task.intent_summary || "—"))
    ),
    corr ? e("div", { class: "row wrap mt6" },
      chip(fed && fed.inbound ? "跨核 · 被叫核任务" : "跨核 · 发起核任务", "info", "sm"),
      chip("根核 " + ((fed && fed.root_core_id) || "—"), "outline", "sm"),
      chip("第 " + ((fed && fed.hop_index) || 1) + " 跳 / 上限 " + ((fed && fed.max_hops) || 1), "outline", "sm"),
      e("code", { class: "mono tiny" }, corr),
      actionButton("按关联编号串审计", "open-correlation-audit", { correlationId: corr }, { sm: true, cls: "primary" })
    ) : null,
    task.trimmed ? e("div", { class: "alert warn mb10" }, "已裁剪：当前身份敏感度不足，部分字段已隐藏。") : null,
    rail,
    e("div", { class: "timeline-layout" }, e("div", { class: "stack" }, ...stageCards), side)
  );
}


export function itemKeyForTask(taskId) {
  const items = todoItems();
  const hit = items.find((x) => x.taskId === taskId);
  return hit ? hit.key : "";
}


export function taskActionSide(task, takeover) {
  if (readOnly()) {
    return e("div", { class: "card side-panel" }, e("div", { class: "panel-title" }, "操作"), e("div", { class: "note mt6" }, "只读视图"));
  }
  const taskId = task.task_id;
  const terminal = ["succeeded", "failed", "canceled", "rejected"].includes(task.status);
  const children = [];
  children.push(renderReadonlyAction(taskId));
  if (!terminal && !takeover && canTakeover()) {
    children.push(e("div", { class: "field" },
      e("label", { class: "field-label-sm", for: "takeover-reason" }, "接管原因"),
      e("input", { id: "takeover-reason", class: "input wide sm", type: "text", value: state.takeoverReason[taskId] || "", onInput: (ev) => { state.takeoverReason[taskId] = ev.target.value; } })
    ));
    children.push(actionButton("接管任务", "takeover-task", { taskId }, { sm: true, cls: "primary", disabled: Boolean(state.busy["tk:" + taskId]) }));
    if (state.takeoverError[taskId]) children.push(e("div", { class: "alert error" }, state.takeoverError[taskId]));
  }
  if (takeover && canTakeover()) {
    children.push(actionButton("交还控制权", "release-takeover", { scope: takeover.scope, target: takeover.target }, { sm: true, cls: "primary" }));
  }
  if (canCancelTask(task)) {
    children.push(e("div", { class: "field" },
      e("label", { class: "field-label-sm", for: "cancel-reason" }, "取消原因"),
      e("input", { id: "cancel-reason", class: "input wide sm", type: "text", value: state.cancelReason[taskId] || "", onInput: (ev) => { state.cancelReason[taskId] = ev.target.value; } })
    ));
    children.push(actionButton("取消任务", "cancel-task", { taskId }, { sm: true, cls: "danger", disabled: Boolean(state.busy["cancel:" + taskId]) }));
    if (state.cancelError[taskId]) children.push(e("div", { class: "alert error" }, state.cancelError[taskId]));
  }
  if (!children.length) children.push(e("div", { class: "note" }, "无可用操作"));
  return e("div", { class: "card side-panel" }, e("div", { class: "card-head" }, e("div", { class: "panel-title" }, "操作")), e("div", { class: "stack" }, ...children));
}

