import { chip, riskBadge, statusBadge } from "../../components/Badges.js";
import { card, fact, routeButton } from "../../components/Primitives.js";
import { countdown, sensText, shortText, taskLabel } from "../../lib/format.js";
import { e, h } from "../../lib/html.js";
import { effectiveApprovalStatus, taskById } from "../../state/selectors.js";
import { state } from "../../state/store.js";
import { moduleAudit } from "./ModulesView.js";

export function renderApprovalModule() {
  const all = state.approvals || [];
  const by = (s) => all.filter((a) => effectiveApprovalStatus(a) === s).length;
  const pending = all.filter((a) => effectiveApprovalStatus(a) === "pending");
  const facts = [
    fact("待审批", pending.length, "未过期待决定"),
    fact("已批准", by("approved"), "通过"),
    fact("已拒绝", by("rejected"), "驳回"),
    fact("已过期", by("expired"), "超时失效"),
    fact("已取消", by("canceled"), "急停 / 取消 / 接管"),
    fact("不可逆门槛", "2 人", "互异非请求人")
  ];
  const sorted = all.slice().sort((a, b) => {
    const pa = effectiveApprovalStatus(a) === "pending" ? 0 : 1;
    const pb = effectiveApprovalStatus(b) === "pending" ? 0 : 1;
    if (pa !== pb) return pa - pb;
    return (b.created_at_ms || 0) - (a.created_at_ms || 0);
  });
  const rows = sorted.map((a) => {
    const eff = effectiveApprovalStatus(a);
    const task = a.task_id ? taskById(a.task_id) : null;
    return e("tr", { dataset: { approvalId: a.approval_id, status: eff }, title: "审批 " + a.approval_id },
      e("td", null, e("span", { class: "tiny break" }, task ? taskLabel(task) : (a.summary ? shortText(a.summary, 48) : "—"))),
      e("td", null, e("span", { class: "tiny mono" }, a.tool_name || "—")),
      e("td", null, riskBadge(a.risk, a.side_effect)),
      e("td", null, e("span", { class: "tiny mono" }, ((a.approvers || []).length) + "/" + (a.required_approvals || 1))),
      e("td", null, statusBadge(eff)),
      e("td", null, a.trimmed ? chip("已裁剪", "violet", "sm") : chip(sensText(a.sensitivity), "outline", "sm")),
      e("td", null, a.expires_at_ms ? countdown(a.expires_at_ms) : "—"),
      e("td", null, routeButton("决策简报", "todo", "approval:" + a.approval_id, { sm: true }))
    );
  });
  const table = e("div", { class: "table-wrap scroll-box" },
    e("table", { class: "table compact", id: "approval-table" },
      e("thead", null, e("tr", null, ["事项", "工具", "风险", "进度", "状态", "敏感度", "到期", "入口"].map((h) => e("th", null, h)))),
      e("tbody", null, rows.length ? rows : e("tr", null, e("td", { colspan: 8 }, e("div", { class: "empty" }, "暂无审批记录"))))
    )
  );
  return e("div", { class: "stack" },
    e("div", { class: "facts" }, ...facts),
    card("审批记录（" + all.length + "）", chip("待审批优先", "outline", "sm"), table),
    moduleAudit(["approval"], 8)
  );
}

