import { chip, statusBadge } from "../../components/Badges.js";
import { card, fact, routeButton, simpleTable } from "../../components/Primitives.js";
import { fmtWhen, taskLabel } from "../../lib/format.js";
import { e } from "../../lib/html.js";
import { state } from "../../state/store.js";
import { moduleAudit } from "./ModulesView.js";

export function renderOrchestrationModule() {
  const tasks = state.tasks.slice().sort((a, b) => (b.updated_at_ms || 0) - (a.updated_at_ms || 0));
  const count = (pred) => tasks.filter(pred).length;
  const facts = [
    fact("任务总数", tasks.length, "当前可见范围"),
    fact("在途", count((t) => ["received", "planning", "running", "reconciling", "canceling"].includes(t.status)), "接收 / 规划 / 运行 / 对账"),
    fact("待审批", count((t) => t.status === "waiting_approval"), "等待人工决定"),
    fact("预算暂停", count((t) => t.status === "waiting_budget"), "等待续批或终止"),
    fact("已完成", count((t) => t.status === "succeeded"), "成功结束"),
    fact("失败 / 取消", count((t) => ["failed", "canceled", "rejected"].includes(t.status)), "未成功结束")
  ];
  const rows = tasks.map((t) => [
    e("span", { class: "tiny break" }, t.trimmed ? "敏感度裁剪 · 步骤与参数已隐藏" : taskLabel(t)),
    statusBadge(t.status),
    e("span", { class: "tiny" }, (t.requester || "—") + " · " + (t.dept_id || "—")),
    e("span", { class: "tiny" }, (t.steps || []).length + " 步" + (t.taken_over ? " · 接管中" : "")),
    e("span", { class: "tiny mono nowrap" }, fmtWhen(t.updated_at_ms)),
    routeButton("时间线", "timeline", t.task_id, { sm: true })
  ]);
  return e("div", { class: "stack" },
    e("div", { class: "facts" }, ...facts),
    card("任务看板（" + tasks.length + "）", chip("按更新时间倒序", "outline", "sm"),
      simpleTable(["任务", "状态", "请求人 · 部门", "步骤", "更新时间", "入口"], rows, "暂无任务", { compact: true })
    ),
    moduleAudit(["intent", "assembly", "admin"], 8)
  );
}

