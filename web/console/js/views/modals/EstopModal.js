import { actionAttrs } from "../../actions/dispatch.js";
import { estopTargetFor, scopeAllowed } from "../../actions/estop.js";
import { chip, statusBadge } from "../../components/Badges.js";
import { actionButton, card } from "../../components/Primitives.js";
import { ESTOP_PHRASE } from "../../lib/constants.js";
import { fmtClock, humanStatus, taskLabel } from "../../lib/format.js";
import { e } from "../../lib/html.js";
import { effectiveApprovalStatus, findEstop, taskById, touchpointViews } from "../../state/selectors.js";
import { state } from "../../state/store.js";

export function affectedTasksForEstop(scope, target) {
  const active = state.tasks.filter((t) => !["succeeded", "failed", "canceled", "rejected"].includes(t.status));
  if (scope === "global") return active;
  if (scope === "dept") return active.filter((t) => t.dept_id === target);
  if (scope === "touchpoint") return active.filter((t) => t.source_touchpoint === target || (t.steps || []).some((st) => st.touchpoint_id === target));
  if (scope === "task") return active.filter((t) => t.task_id === target);
  return [];
}


export function estopAffectedAnchors(scope, target) {
  const ids = [];
  const views = touchpointViews();
  const known = new Set(views.map((v) => v.id));
  const push = (id) => { if (id && known.has(id) && !ids.includes(id)) ids.push(id); };
  if (scope === "global") {
    for (const v of views) push(v.id);
  } else if (scope === "dept") {
    for (const v of views) {
      const d = (v.reg && v.reg.owner_dept) || (v.access && v.access.owner_dept) || "";
      if (d === target) push(v.id);
    }
    for (const t of state.tasks) {
      if (t.dept_id === target) {
        push(t.source_touchpoint);
        (t.steps || []).forEach((st) => push(st.touchpoint_id));
      }
    }
  } else if (scope === "touchpoint") {
    push(target);
  } else if (scope === "task") {
    const t = taskById(target);
    if (t) {
      push(t.source_touchpoint);
      (t.steps || []).forEach((st) => push(st.touchpoint_id));
    }
  }
  return ids;
}


export function estopBlockRows(scope, target, affected, pendingApprovals) {
  let triggerText = "新事件不再触发任务";
  if (scope === "dept") triggerText = "部门 " + target + " 的新事件不再触发任务";
  else if (scope === "touchpoint") triggerText = "星锚 " + target + " 的新事件不再触发任务";
  else if (scope === "task") triggerText = "其他任务不受影响";
  let execText = "受影响任务停止自动执行与命令下发";
  if (scope === "touchpoint") execText = "该星锚事件与命令执行双向阻断";
  else if (scope === "task") execText = "仅该任务停止自动执行与命令下发";
  return [
    ["在途任务", affected.length ? affected.length + " 个取消并停止执行" : "无"],
    ["未决审批", pendingApprovals.length ? pendingApprovals.length + " 个取消" : "无"],
    ["新任务触发", triggerText],
    ["执行 / 命令", execText]
  ];
}


export function estopReleaseRoleText(scope) {
  return scope === "global" ? "全局急停角色" : "本地急停角色";
}


export function renderEstopModal() {
  const f = state.estopForm;
  const sc = f.scope;
  const allowed = scopeAllowed(sc);
  const scopeTarget = sc === "global" ? "" : (f.target || "");
  const affected = affectedTasksForEstop(sc, scopeTarget);
  const pendingApprovals = (state.approvals || []).filter((a) => effectiveApprovalStatus(a) === "pending" && affected.some((t) => t.task_id === a.task_id));
  const estopAnchors = estopAffectedAnchors(sc, scopeTarget);
  const blockRows = estopBlockRows(sc, scopeTarget, affected, pendingApprovals);
  const already = findEstop(sc, scopeTarget);
  const targetOk = sc === "global" || Boolean((f.target || "").trim());
  const reasonOk = Boolean((f.reason || "").trim());
  const phraseOk = sc !== "global" || (f.phrase || "").trim() === ESTOP_PHRASE;
  const canEngage = allowed && targetOk && reasonOk && f.ack && phraseOk && !already && !state.busy.estop;
  let confirmHint = "可触发";
  if (!allowed) confirmHint = "当前身份无此范围急停权限（服务端将 403）";
  else if (!targetOk) confirmHint = "请选择或填写目标";
  else if (already) confirmHint = "该范围已处于急停生效中";
  else if (!reasonOk) confirmHint = "请填写急停原因";
  else if (!f.ack) confirmHint = "请勾选范围与影响确认";
  else if (!phraseOk) confirmHint = "全局急停需输入确认语：“" + ESTOP_PHRASE + "”";
  const scopeMeta = [
    { scope: "global", label: "全局急停", desc: "所有域、所有星锚、所有在途任务与未决审批", role: "estop_global" },
    { scope: "dept", label: "域急停", desc: "按部门取消在途任务与未决审批", role: "estop_local" },
    { scope: "touchpoint", label: "星锚急停", desc: "该星锚相关任务、主动触发与命令执行", role: "estop_local" },
    { scope: "task", label: "任务急停", desc: "指定在途任务及其未决审批", role: "estop_local" }
  ];
  const scopeCards = scopeMeta.map((x) => {
    const ok = scopeAllowed(x.scope);
    const targetVal = x.scope === "global" ? "" : (x.scope === sc ? f.target : estopTargetFor(x.scope, ""));
    const active = Boolean(findEstop(x.scope, targetVal));
    return e("button", {
      type: "button", class: "scope-card" + (x.scope === sc ? " selected" : "") + (ok ? "" : " disabled") + (active ? " active-estop" : ""),
      ...actionAttrs("estop-scope", { scope: x.scope }), disabled: !ok,
      title: ok ? "选择" + x.label : "当前身份无此范围权限"
    },
      e("div", { class: "scope-top" },
        e("span", { class: "scope-name" }, x.label),
        ok ? (active ? chip("已生效", "danger", "sm") : chip("可用", "ok", "sm")) : chip("无权限", "outline", "sm")
      ),
      e("div", { class: "scope-target" }, x.scope === "global" ? "全部范围 · 无目标" : (x.scope === sc ? (targetVal || "未选择目标") : (x.scope === "dept" ? "按部门选择" : (x.scope === "touchpoint" ? "选择星锚" : "选择在途任务"))))
    );
  });
  let targetControl;
  if (sc === "global") {
    targetControl = e("div", null,
      e("span", { class: "field-label-sm" }, "目标"),
      e("div", { class: "input wide", disabled: true }, "无目标 · 全局范围")
    );
  } else if (sc === "touchpoint") {
    const options = touchpointViews().map((x) => x.id);
    if (f.target && !options.includes(f.target)) options.push(f.target);
    targetControl = e("div", { class: "field" },
      e("label", { class: "field-label-sm", for: "estop-target" }, "目标星锚"),
      e("select", {
        id: "estop-target", class: "select wide", disabled: !allowed, value: f.target || "",
        onChange: (ev) => { f.target = ev.target.value; state.estopForm.target = ev.target.value;}
      }, options.length ? options.map((id) => e("option", { value: id, selected: f.target === id }, id)) : [e("option", { value: "" }, "暂无星锚")])
    );
  } else if (sc === "task") {
    const options = state.tasks.filter((t) => !["succeeded", "failed", "canceled", "rejected"].includes(t.status));
    if (f.target && !options.some((t) => t.task_id === f.target)) options.push({ task_id: f.target, intent_summary: "", status: "" });
    targetControl = e("div", { class: "field" },
      e("label", { class: "field-label-sm", for: "estop-target" }, "目标任务"),
      e("select", {
        id: "estop-target", class: "select wide", disabled: !allowed, value: f.target || "",
        onChange: (ev) => { f.target = ev.target.value; state.estopForm.target = ev.target.value;}
      }, options.length ? options.map((t) => e("option", { value: t.task_id, selected: f.target === t.task_id }, taskLabel(t) + (t.status ? " · " + humanStatus(t.status) : ""))) : [e("option", { value: "" }, "暂无在途任务")])
    );
  } else {
    const depts = Array.from(new Set(state.tasks.map((t) => t.dept_id).filter(Boolean)));
    if (f.target && !depts.includes(f.target)) depts.push(f.target);
    targetControl = e("div", { class: "field" },
      e("label", { class: "field-label-sm", for: "estop-target" }, "目标部门"),
      e("select", {
        id: "estop-target", class: "select wide", disabled: !allowed, value: f.target || "",
        onChange: (ev) => { f.target = ev.target.value; state.estopForm.target = ev.target.value;}
      }, Array.from(new Set(depts)).map((id) => e("option", { value: id, selected: f.target === id }, id)))
    );
  }
  const activeList = state.estop.length ? e("div", { class: "active-estop-list" }, state.estop.map((r) => {
    const canRelease = scopeAllowed(r.scope);
    const scopeName = (scopeMeta.find((x) => x.scope === r.scope) || { label: r.scope }).label;
    return e("div", { class: "active-estop" },
      e("span", null, e("b", null, scopeName + (r.target ? " · " + r.target : "")), " · " + (r.reason || "") + " · " + (r.actor || "") + " · " + fmtClock(r.engaged_at_ms)),
      canRelease ? actionButton("解除", "release-estop", { scope: r.scope, target: r.target || "" }, { sm: true, cls: "danger" }) : chip("无解除权限", "outline", "sm")
    );
  })) : null;
  const meta = scopeMeta.find((x) => x.scope === sc) || scopeMeta[0];
  const targetLabel = sc === "global" ? "全部范围" : (f.target || "未选择");
  const globalBox = sc === "global" ? e("div", { class: "estop-global-confirm" },
    e("b", null, "二次确认 · 全局急停"),
    e("div", { class: "tiny" }, "立即取消全部在途任务与未决审批，阻断新任务触发。"),
    e("label", { class: "field-label-sm", for: "estop-confirm-phrase" }, "输入确认语“" + ESTOP_PHRASE + "”"),
    e("input", {
      id: "estop-confirm-phrase", class: "input wide", type: "text", placeholder: ESTOP_PHRASE, value: f.phrase, autocomplete: "off",
      onInput: (ev) => { f.phrase = ev.target.value; }
    })
  ) : null;
  const modal = e("div", { class: "estop-modal modal", role: "dialog", "aria-modal": "true", "aria-label": "急停控制" },
    e("div", { class: "modal-head estop-head" },
      e("div", { class: "modal-head-left" },
        e("div", { class: "estop-emblem" }, "!"),
        e("div", null,
          e("h2", { class: "modal-title" }, "急停控制"),
          e("div", { class: "modal-sub" }, "常驻安全控件 · 范围：全局 / 域 / 星锚 / 任务")
        )
      ),
      actionButton("×", "close-modal", null, { cls: "modal-close", title: "关闭急停面板" })
    ),
    e("div", { class: "estop-statusbar" },
      e("div", { class: "estop-status-left" },
        chip(state.estop.length ? "急停生效中 · " + state.estop.length : "当前无活动急停", state.estop.length ? "danger" : "ok", "sm"),
        e("span", { class: "muted" }, "生效记录持久化，重启仍生效；解除需显式操作并写审计。")
      ),
      e("span", { class: "estop-rolebox" },
        "当前身份 ", e("b", null, (state.identity && state.identity.subject) || "—"),
        chip("全局急停 " + (scopeAllowed("global") ? "可用" : "不可用"), scopeAllowed("global") ? "ok" : "outline", "sm"),
        chip("本地急停 " + (scopeAllowed("touchpoint") ? "可用" : "不可用"), scopeAllowed("touchpoint") ? "ok" : "outline", "sm")
      )
    ),
    e("div", { class: "estop-body" },
      e("div", { class: "estop-scopes" },
        e("div", { class: "estop-section-kicker" }, "选择急停范围"),
        ...scopeCards,
        activeList ? e("div", { class: "estop-section-kicker mt8" }, "当前活动急停") : null,
        activeList
      ),
      e("div", { class: "estop-preview" },
        e("div", { class: "row between wrap" },
          e("div", null,
            e("div", { class: "estop-section-kicker" }, "影响预览"),
            e("h3", { class: "preview-title" }, meta.label + " · " + targetLabel)
          ),
          !allowed ? chip("当前身份无此域权限", "outline", "sm") : already ? chip("已生效", "danger", "sm") : chip("待确认", "ok", "sm")
        ),
        e("p", { class: "preview-desc" }, meta.desc),
        e("div", { class: "estop-preview-grid", id: "estop-preview", dataset: { scope: sc, target: scopeTarget, tasks: String(affected.length), approvals: String(pendingApprovals.length), anchors: String(estopAnchors.length) } },
          e("div", { class: "estop-preview-box" }, e("div", { class: "k" }, "在途任务"), e("div", { class: "v" }, String(affected.length))),
          e("div", { class: "estop-preview-box" }, e("div", { class: "k" }, "未决审批"), e("div", { class: "v" }, String(pendingApprovals.length))),
          e("div", { class: "estop-preview-box" }, e("div", { class: "k" }, "影响星锚"), e("div", { class: "v" }, String(estopAnchors.length))),
          e("div", { class: "estop-preview-box" }, e("div", { class: "k" }, "解除所需角色"), e("div", { class: "v", id: "estop-preview-release" }, estopReleaseRoleText(sc)))
        ),
        e("div", { class: "estop-preview-cols" },
          e("div", null,
            e("div", { class: "card-sub" }, "会拦住"),
            e("div", { class: "estop-block-list", id: "estop-preview-what" }, ...blockRows.map(([k, v]) => e("div", { class: "estop-block-row", dataset: { what: k } }, e("span", { class: "k" }, k), e("span", { class: "v" }, v))))
          ),
          e("div", null,
            e("div", { class: "card-sub" }, "影响星锚"),
            e("div", { class: "estop-anchor-list", id: "estop-preview-anchors" }, estopAnchors.length ? estopAnchors.slice(0, 8).map((id) => chip(id, "outline", "sm")) : e("span", { class: "tiny muted" }, "无"))
          )
        ),
        e("div", null,
          e("div", { class: "card-sub" }, "受影响在途任务"),
          e("div", { class: "affected-list" }, affected.length ? affected.slice(0, 8).map((t) => e("div", { class: "affected-row" },
            e("span", { class: "id" }, taskLabel(t) + " · " + (t.dept_id || "—")),
            e("span", null, statusBadge(t.status))
          )) : e("div", { class: "affected-row" }, e("span", { class: "tiny muted" }, "无匹配在途任务")))
        ),
        e("div", { class: "estop-form" },
          targetControl,
          globalBox,
          e("div", { class: "field" },
            e("label", { class: "field-label-sm", for: "estop-reason" }, "急停原因（必填）"),
            e("input", {
              id: "estop-reason", class: "input wide", type: "text", placeholder: "例：写操作异常扩散，先停止自动执行", value: f.reason, disabled: !allowed,
              onInput: (ev) => { f.reason = ev.target.value; }
            })
          ),
          e("label", { class: "ack-line" },
            e("input", { id: "estop-ack", type: "checkbox", checked: f.ack, disabled: !allowed, onChange: (ev) => { f.ack = ev.target.checked; } }),
            e("span", null, "我已核对范围、目标与影响；确认触发真实急停（写审计，不自动恢复）")
          ),
          f.error ? e("div", { class: "alert error" }, f.error) : null,
          e("div", { class: "estop-actions" },
            e("span", { class: "tiny muted", id: "estop-confirm-hint" }, confirmHint),
            e("div", { class: "row" },
              actionButton("取消", "close-modal", null, { sm: true }),
              actionButton(sc === "global" ? "确认触发全局急停（二次确认）" : "确认触发急停", "engage-estop", null, { id: "estop-engage-btn", cls: "danger-solid", sm: true, disabled: !canEngage })
            )
          )
        )
      )
    ),
    e("div", { class: "estop-foot" },
      e("span", null, "急停保留事件、审计、态势与记忆；解除需显式操作。")
    )
  );
  return e("div", { class: "modal-backdrop", ...actionAttrs("backdrop", {}) }, modal);
}

