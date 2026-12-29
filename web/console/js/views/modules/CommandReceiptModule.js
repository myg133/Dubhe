import { badge, chip } from "../../components/Badges.js";
import { card, emptyBox, fact, idBox, kv, monoList } from "../../components/Primitives.js";
import { $ } from "../../lib/dom.js";
import { fmtWhen, humanStatus, shortText, taskLabel } from "../../lib/format.js";
import { e, h } from "../../lib/html.js";
import { taskById } from "../../state/selectors.js";
import { state } from "../../state/store.js";
import { moduleAudit } from "./ModulesView.js";

export function renderCommandReceiptModule() {
  const receipts = state.receipts || [];
  const verified = receipts.filter((r) => r.signature_valid === true || r.signature_status === "verified").length;
  const bad = receipts.filter((r) => ["failed", "denied"].includes(r.outcome) || r.decision === "denied").length;
  const idem = receipts.filter((r) => r.idempotency_hit).length;
  const facts = [
    fact("回执总数", receipts.length, "可见范围"),
    fact("验签通过", verified + "/" + receipts.length, "签名有效"),
    fact("失败 / 拒绝", bad, "执行失败或拒绝"),
    fact("幂等命中", idem, "重放保护"),
    fact("对账中 / 结果待确认", receipts.filter((r) => ["in_progress", "unknown"].includes(r.reconcile_status)).length, "待对账"),
    fact("来源", "告警 / 运维", "星锚回执")
  ];
  const sorted = receipts.slice().sort((a, b) => (b.finished_at_ms || b.started_at_ms || 0) - (a.finished_at_ms || a.started_at_ms || 0));
  if (!sorted.some((r) => r.receipt_id === state.selectedReceiptId) && sorted.length) state.selectedReceiptId = sorted[0].receipt_id;
  const rows = sorted.map((r) => e("tr", {
    class: "clickable" + (r.receipt_id === state.selectedReceiptId ? " selected" : ""),
    dataset: { receiptId: r.receipt_id },
    onClick: () => {
      const sc = $("receipt-list-scroll");
      state.receiptScroll = sc ? sc.scrollTop : 0;
      state.selectedReceiptId = r.receipt_id;
}
  },
    e("td", null, e("span", { class: "tiny mono" }, r.tool_name || "—")),
    e("td", null, e("span", { class: "tiny break" }, shortText(taskLabel(r.task_id ? taskById(r.task_id) : null), 42))),
    e("td", null, e("span", { class: "tiny" }, humanStatus(r.outcome || r.decision || "—"))),
    e("td", null, badge(r.signature_valid ? "已验证" : "未验证", r.signature_valid ? "ok" : "warn")),
    e("td", null, e("span", { class: "tiny mono nowrap" }, fmtWhen(r.finished_at_ms || r.started_at_ms)))
  ));
  const sel = sorted.find((r) => r.receipt_id === state.selectedReceiptId) || null;
  const selSideText = sel ? ((sel.side_effect === true ? "有副作用" : (sel.side_effect === false ? "无副作用" : humanStatus(sel.side_effect))) + (sel.side_effect_desc ? " · " + String(sel.side_effect_desc).replace(/^REVERSIBLE_WRITE:/, "可逆写 · ").replace(/^IRREVERSIBLE_WRITE:/, "不可逆写 · ").replace(/^READ_ONLY:/, "只读 · ") : "")) : "";
  const detail = sel ? e("div", { class: "receipt-detail", id: "receipt-detail" },
    e("div", { class: "card-head" },
      e("div", { class: "card-title" }, "回执详情", e("span", { class: "card-sub" }, taskLabel(sel.task_id ? taskById(sel.task_id) : null))),
      chip("验签 " + (sel.signature_valid ? "有效" : humanStatus(sel.signature_status || "unverified")), sel.signature_valid ? "ok" : "warn", "sm")
    ),
    e("div", { class: "kv-grid" },
      kv("工具 / 类型", (sel.tool_name || "—") + " / " + (sel.kind || "—")),
      kv("决定 / 结果", humanStatus(sel.decision) + " / " + humanStatus(sel.outcome)),
      kv("对账状态", humanStatus(sel.reconcile_status || "—")),
      kv("幂等命中", sel.idempotency_hit ? "是" : "否"),
      kv("副作用", selSideText),
      kv("完成时间", fmtWhen(sel.finished_at_ms || sel.started_at_ms)),
      kv("原因", sel.reason || "—")
    ),
    idBox("技术标识", [
      ["receipt_id", sel.receipt_id], ["command_id", sel.command_id],
      ["task / step", (sel.task_id || "—") + " / " + (sel.step_id || "—")],
      ["touchpoint / policy", (sel.touchpoint_id || "—") + " / " + (sel.policy_version || "—")],
      ["args_digest", sel.args_digest], ["result_digest", sel.result_digest],
      ["idempotent_replay / hit", String(sel.idempotent_replay) + " / " + String(sel.idempotency_hit)],
      ["signature_valid / status", String(sel.signature_valid) + " / " + (sel.signature_status || "—")],
      ["trace_id", sel.trace_id]
    ]),
    sel.result_json ? e("div", { class: "mt8" }, monoList(sel.result_json)) : e("div", { class: "note mt8" }, sel.trimmed ? "结果已裁剪" : "无回执结果")
  ) : emptyBox("暂无回执详情");
  return e("div", { class: "stack" },
    e("div", { class: "facts" }, ...facts),
    e("div", { class: "receipt-split" },
      e("section", { class: "card receipt-list-pane" },
        e("div", { class: "card-head" }, e("div", { class: "card-title" }, "回执列表", e("span", { class: "card-sub" }, String(receipts.length) + " 条"))),
        e("div", { class: "table-wrap scroll-box", id: "receipt-list-scroll" },
          e("table", { class: "table compact", id: "receipt-table" },
            e("thead", null, e("tr", null, ["工具", "任务", "结果", "验签", "完成时间"].map((h) => e("th", null, h)))),
            e("tbody", null, rows.length ? rows : e("tr", null, e("td", { colspan: 5 }, e("div", { class: "empty" }, "暂无回执"))))
          )
        )
      ),
      e("section", { class: "card receipt-detail-pane" }, detail)
    ),
    moduleAudit(["command", "receipt"], 8)
  );
}

