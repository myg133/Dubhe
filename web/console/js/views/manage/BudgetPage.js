import { chip, statusBadge } from "../../components/Badges.js";
import { card, emptyBox, fact, routeButton, simpleTable } from "../../components/Primitives.js";
import { fmtWhen, taskLabel } from "../../lib/format.js";
import { e } from "../../lib/html.js";
import { state } from "../../state/store.js";
import { gateSideCard, manageHeader, manageLayout } from "./ManageView.js";

export function renderBudgetPage(m) {
  const tasks = state.tasks || [];
  const waiting = tasks.filter((t) => t.status === "waiting_budget");
  const totalTokens = tasks.reduce((s, t) => s + Number(t.token_usage || 0), 0);
  const totalCost = tasks.reduce((s, t) => s + Number(t.cost_usd || 0), 0);
  const rows = tasks.slice().sort((a, b) => (b.updated_at_ms || 0) - (a.updated_at_ms || 0)).map((t) => {
    const b = t.budget || {};
    return [
      e("span", { class: "tiny break" }, taskLabel(t)),
      statusBadge(t.status),
      e("span", { class: "tiny mono nowrap" }, (t.used_tool_calls || 0) + " / " + (b.max_tool_calls !== undefined ? b.max_tool_calls : "—")),
      e("span", { class: "tiny mono nowrap" }, (t.token_usage || 0) + " / " + (b.max_tokens !== undefined ? b.max_tokens : "—")),
      e("span", { class: "tiny mono nowrap" }, (t.cost_usd || 0) + " / " + (b.max_cost_usd !== undefined ? b.max_cost_usd : "—")),
      e("span", { class: "tiny mono nowrap" }, b.max_wall_time_ms !== undefined ? b.max_wall_time_ms + "ms" : "—"),
      e("span", { class: "tiny break" }, t.budget_reason || "—"),
      routeButton("时间线", "timeline", t.task_id, { sm: true })
    ];
  });
  const main = [
    card("预算概览", null,
      e("div", { class: "facts" },
        fact("预算暂停", waiting.length, "等待延期或终止"),
        fact("累计 Token 用量", totalTokens.toLocaleString("en-US"), "可见任务"),
        fact("累计成本 USD", totalCost.toFixed(4), "模型 / 推理计费"),
        fact("超限策略", "暂停", "默认暂停续批（配置可改）")
      ),
      e("div", { class: "note mt8" }, "上限：工具调用、墙钟时间、Token、成本、唤醒配额；超限暂停，等待续批或终止。")
    ),
    waiting.length ? card("预算暂停任务", chip("等待延期 / 终止", "warn", "sm"),
      e("div", { class: "stack-sm" }, waiting.map((t) => e("div", { class: "tool-item" },
        e("div", { class: "tool-head" }, e("span", { class: "tool-name" }, taskLabel(t)), statusBadge(t.status)),
        e("div", { class: "tool-desc" }, (t.budget_reason || "预算超限") + " · 暂停于 " + fmtWhen(t.budget_paused_at_ms) + " · 已延期 " + (t.budget_extension_count || 0) + " 次")
      )))
    ) : card("预算暂停任务", null, emptyBox("当前没有预算暂停任务")),
    card("任务预算与用量", chip("按任务展示", "outline", "sm"),
      simpleTable(["任务", "状态", "工具调用", "Token 用量", "成本 USD", "时限", "暂停原因", "入口"], rows, "暂无任务预算记录", { compact: true })
    )
  ];
  return e("div", null, manageHeader(m), manageLayout(main, [gateSideCard("budget")]));
}

