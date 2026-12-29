import { chip, statusBadge } from "../../components/Badges.js";
import { actionButton, card, emptyBox, fact, idBox, routeButton } from "../../components/Primitives.js";
import { WHY_RESULT_CHECK } from "../../lib/constants.js";
import { fmtWhen, humanStatus, takeoverTitle, taskLabel } from "../../lib/format.js";
import { e } from "../../lib/html.js";
import { pendingUnknowns, taskById } from "../../state/selectors.js";
import { canTakeover, readOnly } from "../../state/session.js";
import { state } from "../../state/store.js";
import { moduleAudit, renderReadonlyActionInline } from "./ModulesView.js";
import { renderUnknownActions } from "../TodoView.js";

export function renderReconcileModule() {
  const pending = pendingUnknowns();
  const resolved = state.unknown.filter((u) => u.status !== "pending_manual_reconciliation");
  const reconciling = state.tasks.filter((t) => (t.steps || []).some((st) => st.status === "reconciling") || t.status === "reconciling");
  const facts = [
    fact("待人工判定", pending.length, "结果待确认，等待人工判定"),
    fact("已判定", resolved.length, "已执行 / 未执行"),
    fact("对账中", reconciling.length, "等待回执确认"),
    fact("活动接管", state.takeovers.length, "手动接管生效"),
    fact("接管冻结", "启用", "接管后对账不转人工判定"),
    fact("急停", state.estop.length ? "生效 " + state.estop.length : "无", "需显式解除")
  ];
  const takeoverNodes = state.takeovers.length ? e("div", { class: "stack-sm" }, state.takeovers.map((r) => {
    const ho = r.handoff || {};
    return e("div", { class: "tool-item" },
      e("div", { class: "tool-head" },
        e("div", null, e("span", { class: "tool-name" }, takeoverTitle(r)), " ", chip("接管人 " + (r.actor || "—"), "violet", "sm")),
        e("div", { class: "row wrap" },
          readOnly() ? chip("只读", "outline", "sm") : actionButton("交还控制权", "release-takeover", { scope: r.scope, target: r.target }, { sm: true, cls: "primary", disabled: !canTakeover(), title: canTakeover() ? "" : "需要接管角色" })
        )
      ),
      e("div", { class: "tool-desc" }, "原因：" + (r.reason || "—") + " · 接管时间 " + fmtWhen(r.at_ms) + " · 未闭环步骤 " + ((ho.unclosed_steps || []).length) + " · 待审批 " + ((ho.pending_approvals || []).length)),
      e("div", { class: "row wrap mt6" },
        r.scope === "task" ? routeButton("任务时间线 →", "timeline", r.target, { sm: true }) : routeButton("星锚详情 →", "touchpoint", r.target, { sm: true }),
        r.scope === "task" ? renderReadonlyActionInline(r.target) : null
      )
    );
  })) : emptyBox("当前没有活动接管");
  const unknownNodes = state.unknown.length ? e("div", { class: "stack-sm" }, state.unknown.slice().sort((a, b) => (b.created_at_ms || 0) - (a.created_at_ms || 0)).map((u) => {
    const pendingRow = u.status === "pending_manual_reconciliation";
    const task = u.task_id ? taskById(u.task_id) : null;
    const label = task ? taskLabel(task) : (u.tool_name || "结果判定");
    return e("div", { class: "tool-item" },
      e("div", { class: "tool-head" },
        e("div", null, e("span", { class: "tool-name" }, label), " ", statusBadge(u.status), " ", e("span", { class: "tiny muted" }, "工具 " + (u.tool_name || "—") + " · 星锚 " + (u.touchpoint_id || "—"))),
        e("div", { class: "row wrap" },
          u.resolution ? chip("判定：" + humanStatus(u.resolution), "ok", "sm") : null,
          routeButton("任务时间线 →", "timeline", u.task_id, { sm: true })
        )
      ),
      e("div", { class: "meta-line mt6" }, "原因：" + (u.reason || "—") + (u.resolved_at_ms ? " · 判定人 " + (u.resolved_by || "—") + " · " + fmtWhen(u.resolved_at_ms) + "（" + fmtWhen(u.created_at_ms) + " 创建）" : " · 创建于 " + fmtWhen(u.created_at_ms))),
      idBox("技术标识", [["task / run / step", [u.task_id, u.run_id, u.step_id].join(" / ")], ["idempotency_key", u.idempotency_key], ["args_digest", u.args_digest]]),
      pendingRow ? renderUnknownActions(u) : (readOnly() ? e("div", { class: "note mt6" }, "只读视图") : null),
      pendingRow ? null : e("div", { class: "note mt6" }, "已判定")
    );
  })) : emptyBox("结果判定队列为空");
  return e("div", { class: "stack" },
    e("div", { class: "facts" }, ...facts),
    card("活动接管（" + state.takeovers.length + "）", null, takeoverNodes),
    card("结果判定队列（" + state.unknown.length + "）", chip("待人工判定优先", "outline", "sm"),
      e("div", { class: "note mb8" }, WHY_RESULT_CHECK),
      unknownNodes
    ),
    moduleAudit(["reconcile", "takeover", "estop"], 10)
  );
}

