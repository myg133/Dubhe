import { actionAttrs } from "../actions/dispatch.js";
import { routeAttrs } from "../state/router.js";
import { chip, riskBadge, statusBadge } from "../components/Badges.js";
import { actionButton, card, idBox, kv, monoList, routeButton } from "../components/Primitives.js";
import { WHY_RESULT_CHECK } from "../lib/constants.js";
import { countdown, fmtClock, fmtWhen, humanStatus, humanText, jsonText, shortHash } from "../lib/format.js";
import { e } from "../lib/html.js";
import { activeTakeoverForTask, effectiveApprovalStatus, taskById, todoItems } from "../state/selectors.js";
import { canApprover, canCancelTask, canOps, canReadonlyCheck, canTakeover, readOnly } from "../state/session.js";
import { state } from "../state/store.js";

export function renderTodo() {
  const items = todoItems();
  let selectedKey = state.route.param || "";
  let selected = items.find((x) => x.key === selectedKey) || null;
  if (!selected && items.length) {
    selected = items[0];
    selectedKey = selected.key;
    state.route.param = selectedKey;
  }
  if (!items.length) {
    if (state.todoNotice && state.todoNotice.kind === "done") {
      return e("div", { class: "empty-page todo-complete", dataset: { todoComplete: "1" } },
        e("div", { class: "todo-done-mark" }, "✓"),
        e("div", { class: "empty-title" }, "待办已清空"),
        e("div", { class: "empty-sub" }, state.todoNotice.text || "已处理"),
        routeButton("查看任务时间线", "timeline", "", { sm: true, cls: "primary" })
      );
    }
    return e("div", { class: "empty-page" },
      e("div", { class: "empty-title" }, "暂无待办"),
      routeButton("返回总图大屏", "map", "", { sm: true })
    );
  }
  const typeLabel = { approval: "待审批", unknown: "结果判定", takeover: "接管", budget: "预算暂停" };
  const queueButtons = items.map((it) => e("button", {
    type: "button", class: "queue-item" + (it.key === selectedKey ? " active" : ""),
    ...routeAttrs("todo", it.key)
  },
    e("div", { class: "q-top" }, e("span", { class: "q-title" }, it.title), chip(it.meta && typeof it.meta === "string" ? it.meta : (typeLabel[it.type] || it.type), it.tone, "sm")),
    e("div", { class: "q-sub" }, it.sub || "—"),
    e("div", { class: "q-meta" }, typeof it.meta === "object" && it.meta ? it.meta : null)
  ));
  const notice = state.todoNotice;
  const auto = notice && notice.kind === "advance";
  const queuePanel = e("div", { class: "queue-panel" },
    e("div", { class: "card queue-card", dataset: { todoNotice: auto ? "advance" : "" } },
      e("div", { class: "queue-head" },
        e("div", { class: "queue-title" }, "待处理", chip(String(items.length), "neutral", "sm")),
        auto ? e("span", { class: "queue-status", id: "todo-queue-status" }, "已处理 · 下一条") : null
      ),
      ...queueButtons
    )
  );
  return e("div", { class: "todo-layout" }, queuePanel, renderBrief(selected));
}


export function renderBridgeJoinBrief(item) {
  const r = item.bridgeJoin || {};
  const rid = r.request_id || "";
  const busy = Boolean(state.bridgeUi.joinBusy[rid]);
  const reason = state.bridgeUi.joinReason[rid] || "";
  const err = state.bridgeUi.joinError[rid] || "";
  const depts = (r.allowed_depts || []).join("、") || "—";
  const head = e("div", { class: "card brief-head-card" },
    e("div", { class: "brief-head" },
      e("div", null,
        e("div", { class: "brief-title" }, "建桥申请 · " + (r.origin_core_id || "对端星核")),
        e("div", { class: "brief-sub" }, "发起核 " + (r.origin_core_id || "—") + " · 桥 ID " + (r.origin_bridge_id || "—") + " · " + fmtWhen(r.created_at_ms))
      ),
      e("div", { class: "row wrap" },
        chip("星桥", "outline", "sm"),
        statusBadge("pending")
      )
    )
  );
  const reqCard = e("div", { class: "card brief-card" },
    e("div", { class: "section-k" }, "发起核与请求范围"),
    e("div", { class: "kv-grid" },
      kv("发起核", r.origin_core_id || "—"),
      kv("对端桥 ID", r.origin_bridge_id || "—"),
      kv("对端星门 URL", r.origin_endpoint || "—", true),
      kv("对端桥公钥指纹", r.origin_fingerprint || "—", true),
      kv("允许部门", depts),
      kv("敏感度上限", r.max_sensitivity || "—"),
      kv("备注", r.note || "—"),
      kv("申请人", r.requester || "—")
    ),
    e("div", { class: "note mt8" }, "批准后双方自动配置并互 pin；拒绝后邀请码失效。")
  );
  const actionChildren = [];
  if (readOnly()) {
    actionChildren.push(e("div", { class: "note" }, "只读视图"));
  } else if (!canApprover()) {
    actionChildren.push(e("div", { class: "note" }, "仅审批人可决定"));
  } else {
    const rejectBtn = actionButton("拒绝", "bridge-join-reject", { requestId: rid }, { cls: "danger", disabled: busy || !reason.trim(), sm: true });
    actionChildren.push(e("div", { class: "field" },
      e("label", { class: "field-label-sm", for: "bridge-join-comment" }, "意见（拒绝必填）"),
      e("input", {
        id: "bridge-join-comment", class: "input wide", type: "text", placeholder: "意见或拒绝理由",
        value: reason,
        onInput: (ev) => { state.bridgeUi.joinReason[rid] = ev.target.value; }
      })
    ));
    actionChildren.push(e("div", { class: "row wrap" },
      actionButton("批准建桥", "bridge-join-approve", { requestId: rid }, { cls: "primary", disabled: busy, sm: true }),
      rejectBtn
    ));
    if (err) actionChildren.push(e("div", { class: "alert error" }, err));
  }
  const actionCard = e("div", { class: "card brief-card" },
    e("div", { class: "section-k" }, "处理"),
    e("div", { class: "stack" }, actionChildren)
  );
  const impactCard = e("div", { class: "card brief-card" },
    e("div", { class: "section-k" }, "影响"),
    e("div", { class: "stack-sm" },
      e("div", { class: "meta-line" }, "批准：写入对端配置并立即互连。"),
      e("div", { class: "meta-line" }, "拒绝：邀请码失效，不建立信任。")
    )
  );
  const techBox = idBox("技术标识", [["request_id", rid], ["invite_id", r.invite_id || ""], ["审批人", state.identity ? state.identity.subject : ""]]);
  return e("div", { class: "stack" },
    head,
    e("div", { class: "brief-grid" }, reqCard, impactCard, actionCard, techBox ? e("div", { class: "card brief-card span2 tech-card" }, techBox) : null)
  );
}


export function renderBrief(item) {
  if (item.type === "bridge_join") return renderBridgeJoinBrief(item);
  const task = item.taskId ? taskById(item.taskId) : null;
  const isApproval = item.type === "approval";
  const approval = item.approval || null;
  const unknown = item.record || null;
  const takeover = item.takeover || null;
  const corr = (approval && approval.correlation_id) || (task && task.federation && task.federation.correlation_id) || "";
  const reveal = approval ? validReveal(approval.approval_id) : null;
  const sub = isApproval && approval
    ? [
      approval.requester ? "请求人 " + approval.requester : "",
      approval.side_effect ? humanStatus(approval.side_effect) : "",
      approval.sensitivity ? "敏感度 " + approval.sensitivity : ""
    ].filter(Boolean).join(" · ")
    : (item.sub || "");
  const head = e("div", { class: "brief-head" },
    e("div", null,
      e("div", { class: "brief-title" }, item.title),
      e("div", { class: "brief-sub" }, sub)
    ),
    e("div", { class: "row wrap" },
      corr ? actionButton("跨核审计链", "open-correlation-audit", { correlationId: corr }, { sm: true }) : null,
      item.taskId ? routeButton("时间线", "timeline", item.taskId, { sm: true }) : null,
      e("button", { type: "button", class: "btn sm ghost", ...actionAttrs("open-task-audit", { taskId: item.taskId || "" }) }, "审计证据")
    )
  );

  const steps = task && Array.isArray(task.steps) ? task.steps : [];
  const taskCard = e("div", { class: "card brief-card" },
    e("div", { class: "section-k" }, "任务"),
    task ? e("div", { class: "stack-sm" },
      e("div", { class: "brief-intent" }, humanText(task.intent_summary || "—")),
      e("div", { class: "meta-line" }, [task.requester || "—", task.dept_id || "—", humanStatus(task.status), "敏感度 " + (task.max_sensitivity || "—")].join(" · ")),
      steps.length ? e("div", { class: "step-list" }, steps.map((st) => e("div", { class: "step-row" },
        e("span", { class: "mono tiny" }, st.tool_name || "工具"),
        e("span", { class: "step-meta" }, [st.side_effect ? humanStatus(st.side_effect) : "", st.status ? humanStatus(st.status) : ""].filter(Boolean).join(" · "))
      ))) : null
    ) : e("div", { class: "note" }, "无任务快照")
  );

  const actionChildren = [];
  if (isApproval) actionChildren.push(renderApprovalActions(approval));
  if (item.type === "unknown") actionChildren.push(renderUnknownActions(unknown, false));
  if (takeover) {
    actionChildren.push(e("div", { class: "stack-sm" },
      e("div", { class: "meta-line" }, "接管人 " + (takeover.actor || "—") + " · " + (takeover.reason || "手动接管")),
      readOnly() ? e("div", { class: "note" }, "只读视图") :
        actionButton("交还控制权", "release-takeover", { scope: takeover.scope, target: takeover.target }, { cls: "primary", disabled: !canTakeover(), sm: true })
    ));
  }
  if (item.type === "budget") actionChildren.push(e("div", { class: "note" }, "预算暂停；等待延期或终止。"));
  if (item.taskId && item.taskId !== "") actionChildren.push(renderTaskActionStrip(task, item));
  const actionCard = e("div", { class: "card brief-card span2" },
    e("div", { class: "section-k" }, "处理"),
    e("div", { class: "stack" }, actionChildren)
  );

  const impactCard = e("div", { class: "card brief-card" },
    e("div", { class: "section-k" }, "影响"),
    e("div", { class: "stack-sm" },
      e("div", { class: "row wrap" },
        isApproval ? riskBadge(approval.risk, approval.side_effect) : null,
        isApproval && approval.rollback && approval.rollback !== "none" ? chip("可回滚", "outline", "sm") : null,
        approval ? chip("敏感度 " + (approval.sensitivity || "—"), "outline", "sm") : null
      ),
      isApproval ? e("div", { class: "meta-line" }, "工具 " + (approval.tool_name || "—") + " · 已批 " + ((approval.approvers || []).length) + "/" + (approval.required_approvals || 1)) : null,
      isApproval ? e("div", { class: "meta-line" }, "影响：" + (approval.trimmed && !reveal ? "已裁剪，揭示后可见" : humanText(approval.impact || (steps.map((s) => s.expected_impact).filter(Boolean).join("；")) || "—"))) : null,
      unknown ? e("div", { class: "meta-line" }, "工具 " + (unknown.tool_name || "—") + " · 星锚 " + (unknown.touchpoint_id || "—") + " · " + humanStatus(unknown.status)) : null
    )
  );

  const techRows = [
    ["task", task && task.task_id],
    ["approval", approval && approval.approval_id],
    ["policy", approval && approval.policy_version],
    ["manifest", task && !task.trimmed && task.manifest_id ? task.manifest_id + " · " + shortHash(task.manifest_hash) : ""],
    ["receipts", task && (task.receipt_ids || []).join(", ")],
    ["correlation_id", corr],
    ["审计链", "valid=" + ((state.audit.chain || {}).valid === true ? "true" : "false") + " · count " + ((state.audit.chain || {}).count || (state.audit.records || []).length)]
  ];
  if (isApproval) {
    if (reveal) techRows.push(["args_digest", reveal.args_digest], ["idempotency", reveal.idempotency_key]);
    else if (!approval.trimmed) techRows.push(["args_digest", approval.args_digest], ["idempotency", approval.idempotency_key]);
  }
  if (unknown) techRows.push(["result_check", [unknown.task_id, unknown.run_id, unknown.step_id].filter(Boolean).join(" / ")], ["idempotency", unknown.idempotency_key], ["args_digest", unknown.args_digest]);
  const techBox = idBox("技术标识", techRows);

  return e("div", { class: "stack" },
    e("div", { class: "card brief-head-card" }, head),
    e("div", { class: "brief-grid" },
      taskCard,
      impactCard,
      actionCard,
      techBox ? e("div", { class: "card brief-card span2 tech-card" }, techBox) : null
    )
  );
}


export function validReveal(approvalId) {
  const r = state.bgReveal[approvalId];
  if (!r) return null;
  if (r.expires_at_ms && Number(r.expires_at_ms) <= Date.now()) {
    delete state.bgReveal[approvalId];
    return null;
  }
  return r;
}


export function renderApprovalActions(a) {
  const id = a.approval_id;
  const eff = effectiveApprovalStatus(a);
  const reveal = validReveal(id);
  const me = state.identity || {};
  const approvers = a.approvers || [];
  const need = Number(a.required_approvals || 1);
  const done = approvers.length;
  const alreadyMine = approvers.includes(me.subject);
  const isRequester = me.subject && me.subject === a.requester;
  const busy = Boolean(state.busy[id]);
  const children = [];
  const wrapProps = { class: "approval-card stack", dataset: { approvalId: id, status: eff } };
  children.push(e("div", { class: "row wrap" },
    chip("已批 " + done + "/" + need, done >= need ? "ok" : "warn", "sm"),
    statusBadge(eff),
    a.trimmed && !reveal ? chip("摘要已裁剪", "violet", "sm") : null,
    a.expires_at_ms ? e("span", { class: "tiny muted" }, "剩余 ", countdown(a.expires_at_ms)) : null
  ));
  if (state.conflicts[id]) children.push(e("div", { class: "alert error" }, state.conflicts[id]));
  if (eff !== "pending") {
    children.push(e("div", { class: "alert warn" }, "审批" + humanStatus(eff) + "，不可再决定。"));
    return e("div", wrapProps, ...children);
  }
  if (a.trimmed && !reveal) {
    children.push(e("div", { class: "alert warn" }, "内容已裁剪 · 揭示后可审批"));
    if (canApprover()) {
      const err = state.bgError[id];
      children.push(e("div", { class: "form-row" },
        e("div", { class: "field" },
          e("label", { class: "field-label-sm", for: "break-glass-reason" }, "揭示原因"),
          e("input", {
            id: "break-glass-reason", class: "input", type: "text", placeholder: "原因",
            value: state.bgReason[id] || "",
            onInput: (ev) => { state.bgReason[id] = ev.target.value; }
          })
        ),
        e("div", { class: "row" },
          actionButton("揭示", "break-glass", { approvalId: id }, { id: "break-glass-btn", cls: "primary", disabled: busy || !(state.bgReason[id] || "").trim() })
        )
      ));
      if (err) children.push(e("div", { class: "alert error" }, err));
    } else if (!readOnly()) {
      children.push(e("div", { class: "note" }, "无揭示权限"));
    }
    if (readOnly()) children.push(e("div", { class: "note" }, "只读视图"));
    return e("div", wrapProps, ...children);
  }
  if (reveal) {
    children.push(e("div", { class: "alert info" },
      "break-glass 已揭示 · 审计记录 " + reveal.audit_id + " · 有效至 " + fmtClock(reveal.expires_at_ms) + " · 剩余 ", countdown(reveal.expires_at_ms)
    ));
    children.push(e("div", { class: "kv-grid" },
      kv("request_summary", humanText(reveal.request_summary || "—")),
      kv("impact", humanText(reveal.impact || "—")),
      kv("rollback", humanText(reveal.rollback || "—")),
      kv("args_digest", reveal.args_digest || "—", true),
      kv("idempotency_key", reveal.idempotency_key || "—", true),
      kv("manifest", (reveal.manifest_id || "—") + " · " + shortHash(reveal.manifest_hash), true)
    ));
    if (Array.isArray(reveal.steps) && reveal.steps.length) {
      children.push(monoList(jsonText(reveal.steps)));
    }
  }
  if (readOnly()) return e("div", wrapProps, ...children);
  if (!canApprover()) {
    children.push(e("div", { class: "note" }, "无审批权限"));
    return e("div", wrapProps, ...children);
  }
  if (isRequester) {
    children.push(e("div", { class: "note" }, "请求人不可审批"));
    return e("div", wrapProps, ...children);
  }
  if (alreadyMine) {
    children.push(e("div", { class: "note" }, "已批准"));
    return e("div", wrapProps, ...children);
  }
  if (done >= need) {
    children.push(e("div", { class: "note" }, "已满足审批人数"));
    return e("div", wrapProps, ...children);
  }
  const argsDigest = reveal ? reveal.args_digest : a.args_digest;
  if (!argsDigest) {
    children.push(e("div", { class: "alert warn" }, "缺少 args_digest，需先揭示"));
    return e("div", wrapProps, ...children);
  }
  const comment = state.comments[id] || "";
  const rejectBtn = actionButton("拒绝", "reject", { approvalId: id }, { cls: "danger", disabled: busy || !comment.trim(), sm: true });
  children.push(e("div", { class: "field" },
    e("label", { class: "field-label-sm", for: "approval-comment" }, "意见（拒绝必填）"),
    e("input", {
      id: "approval-comment", class: "input wide comment", type: "text", placeholder: "意见或拒绝理由",
      value: comment,
      onInput: (ev) => { state.comments[id] = ev.target.value; }
    })
  ));
  children.push(e("div", { class: "row wrap" },
    actionButton("批准", "approve", { approvalId: id }, { cls: "primary", disabled: busy, sm: true }),
    rejectBtn
  ));
  return e("div", wrapProps, ...children);
}

export function renderReadonlyResult(taskId) {
  const res = state.readonlyResult[taskId];
  const err = state.readonlyError[taskId];
  const nodes = [];
  if (err) nodes.push(e("div", { class: "alert error" }, err));
  if (res) {
    nodes.push(e("div", { class: "alert ok" }, "只读核对完成 · " + (res.ticket_id || "—") + " · " + humanStatus(res.outcome)));
    nodes.push(e("div", { class: "meta-line" }, "memory_written=false · 签名有效 · 审计 " + (res.audit_id || "—")));
    const detail = idBox("回执结果", [["receipt", res.receipt_id], ["decision", res.decision], ["tool", res.tool_name]]);
    if (detail) nodes.push(detail);
    if (res.result !== undefined && res.result !== null) nodes.push(monoList(jsonText(res.result)));
  }
  return nodes;
}


export function renderReadonlyAction(taskId) {
  if (!taskId) return null;
  if (readOnly()) return null;
  const allowed = canReadonlyCheck();
  const busy = Boolean(state.busy["ro:" + taskId]);
  return e("div", { class: "stack" },
    e("div", { class: "row wrap" },
      actionButton("只读核对", "readonly-check", { taskId }, { sm: true, disabled: !allowed || busy, title: allowed ? "只读工具，不写任务与记忆" : "需要值班/运维角色" })
    ),
    ...renderReadonlyResult(taskId)
  );
}


export function renderUnknownActions(u, includeReadonly) {
  const key = u.task_id + "|" + u.run_id + "|" + u.step_id;
  const pending = u.status === "pending_manual_reconciliation";
  const activeTakeover = activeTakeoverForTask(u.task_id);
  const nodes = [];
  nodes.push(e("div", { class: "kv-grid" },
    kv("工具", u.tool_name || "—", true),
    kv("星锚", u.touchpoint_id || "—", true),
    kv("状态", humanStatus(u.status)),
    kv("判定", u.resolution ? "判定：" + humanStatus(u.resolution) + " · " + (u.resolved_by || "") : "—")
  ));
  const tech = idBox("技术标识", [["task / run / step", u.task_id + " / " + u.run_id + " / " + u.step_id], ["idempotency_key", u.idempotency_key], ["args_digest", u.args_digest]]);
  if (tech) nodes.push(tech);
  if (!pending) {
    nodes.push(e("div", { class: "alert info" }, "结果判定已提交 · " + humanStatus(u.status)));
    return e("div", { class: "stack" }, ...nodes);
  }
  nodes.push(e("div", { class: "alert info" }, WHY_RESULT_CHECK));
  if (readOnly()) {
    nodes.push(e("div", { class: "note" }, "只读视图"));
    return e("div", { class: "stack" }, ...nodes);
  }
  const eligible = canOps() && canTakeover();
  const resolution = state.unknownResolution[key] || "executed";
  const reason = state.unknownReason[key] || "";
  const suffix = (u.task_id + "-" + u.step_id).replace(/[^a-zA-Z0-9_-]/g, "_");
  const selId = "unknown-resolution-" + suffix;
  const reasonId = "unknown-reason-" + suffix;
  const btnId = "unknown-combined-btn-" + suffix;
  const selectEl = e("select", {
    id: selId, class: "select", disabled: !eligible || Boolean(state.busy["unknown:" + key]),
    value: resolution,
    dataset: { unknownResolution: key },
    onChange: (ev) => { state.unknownResolution[key] = ev.target.value; }
  }, [["executed", "判定：已执行"], ["not_executed", "判定：未执行"]].map(([v, label]) => e("option", { value: v, selected: resolution === v }, label)));
  const reasonEl = e("input", {
    id: reasonId, class: "input wide", type: "text", placeholder: "判定依据",
    value: reason, disabled: !eligible || Boolean(state.busy["unknown:" + key]),
    dataset: { unknownReason: key },
    onInput: (ev) => { state.unknownReason[key] = ev.target.value; }
  });
  const btn = actionButton("接管并判定", "takeover-resolve", {
    taskId: u.task_id, runId: u.run_id, stepId: u.step_id, key
  }, { id: btnId, cls: "primary", disabled: !eligible || !reason.trim() || Boolean(state.busy["unknown:" + key]), title: eligible ? "依次接管、判定、交还，写审计" : "需要 ops 与接管角色" });
  nodes.push(e("div", { class: "form-row" },
    e("div", { class: "field" }, e("label", { class: "field-label-sm", for: selId }, "判定结果"), selectEl),
    e("div", { class: "field" }, e("label", { class: "field-label-sm", for: reasonId }, "判定原因（必填）"), reasonEl)
  ));
  nodes.push(e("div", { class: "row wrap" }, btn,
    activeTakeover ? chip("已接管", "violet", "sm") : null,
    e("span", { class: "tiny muted" }, eligible ? "接管 · 判定 · 交还（写审计）" : "需要 ops 与接管角色")
  ));
  if (state.unknownError[key]) nodes.push(e("div", { class: "alert error" }, state.unknownError[key]));
  if (includeReadonly !== false) nodes.push(renderReadonlyAction(u.task_id));
  return e("div", { class: "stack" }, ...nodes);
}


export function renderTaskActionStrip(task, item) {
  if (!task || readOnly()) return null;
  const taskId = task.task_id;
  const terminal = ["succeeded", "failed", "canceled", "rejected"].includes(task.status);
  const activeTakeover = activeTakeoverForTask(taskId);
  const nodes = [];
  if (!terminal && !activeTakeover) {
    nodes.push(e("div", { class: "form-row" },
      e("div", { class: "field" },
        e("label", { class: "field-label-sm", for: "takeover-reason" }, "接管原因"),
        e("input", {
          id: "takeover-reason", class: "input wide", type: "text", placeholder: "原因",
          value: state.takeoverReason[taskId] || "",
          onInput: (ev) => { state.takeoverReason[taskId] = ev.target.value; }
        })
      ),
      e("div", { class: "row" }, actionButton("接管任务", "takeover-task", { taskId }, { cls: "primary", disabled: !canTakeover() || Boolean(state.busy["tk:" + taskId]), title: !canTakeover() ? "需要接管角色" : "手动接管并返回交接信息", sm: true }))
    ));
    if (state.takeoverError[taskId]) nodes.push(e("div", { class: "alert error" }, state.takeoverError[taskId]));
  }
  if (canCancelTask(task)) {
    nodes.push(e("div", { class: "form-row" },
      e("div", { class: "field" },
        e("label", { class: "field-label-sm", for: "cancel-reason" }, "取消原因"),
        e("input", {
          id: "cancel-reason", class: "input wide", type: "text", placeholder: "原因",
          value: state.cancelReason[taskId] || "",
          onInput: (ev) => { state.cancelReason[taskId] = ev.target.value; }
        })
      ),
      e("div", { class: "row" }, actionButton("取消任务", "cancel-task", { taskId }, { cls: "danger", disabled: Boolean(state.busy["cancel:" + taskId]), sm: true }))
    ));
    if (state.cancelError[taskId]) nodes.push(e("div", { class: "alert error" }, state.cancelError[taskId]));
  }
  nodes.push(renderReadonlyAction(taskId));
  if (!nodes.length) return null;
  return e("div", { class: "stack" }, e("div", { class: "divider" }), ...nodes);
}

