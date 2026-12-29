import { badge, chip, statusTone } from "../../components/Badges.js";
import { actionButton, card, emptyBox, idBox, kv, monoList, routeButton, simpleTable } from "../../components/Primitives.js";
import { $ } from "../../lib/dom.js";
import { auditPhrase, eventLabel, fmtWhen, humanStatus, shortText, taskLabel } from "../../lib/format.js";
import { e, h } from "../../lib/html.js";
import { currentCoreId, taskById } from "../../state/selectors.js";
import { state } from "../../state/store.js";
import { showToast } from "../../state/ui.js";

export function filteredAudit() {
  const f = state.auditFilter;
  const kw = (f.keyword || "").trim().toLowerCase();
  return (state.audit.records || []).filter((r) => {
    if (f.event_type && r.event_type !== f.event_type) return false;
    if (f.task_id && !String(r.task_id || "").includes(f.task_id.trim())) return false;
    if (r.event_type === "degradation" && !state.auditFilter.show_degradation && f.event_type !== "degradation") return false;
    if (kw) {
      const hay = [r.audit_id, r.event_type, r.decision, auditPhrase(r), r.task_id, r.touchpoint_id, r.detail, r.principal && r.principal.user_id, r.requester_id].join(" ").toLowerCase();
      if (!hay.includes(kw)) return false;
    }
    return true;
  }).sort((a, b) => (b.seq || 0) - (a.seq || 0));
}


export function buildAuditExport() {
  const rows = filteredAudit();
  const chain = state.audit.chain || {};
  return {
    schema: "agentos.audit.export.v1",
    exported_at_ms: Date.now(),
    exported_by: (state.identity && state.identity.subject) || "",
    core_id: currentCoreId(),
    filter: {
      event_type: state.auditFilter.event_type || "",
      task_id: state.auditFilter.task_id || "",
      keyword: state.auditFilter.keyword || "",
      show_degradation: Boolean(state.auditFilter.show_degradation)
    },
    chain: {
      valid: chain.valid === true,
      count: chain.count !== undefined ? chain.count : (state.audit.records || []).length,
      broken_seq: chain.broken_seq !== undefined ? chain.broken_seq : null
    },
    record_count: rows.length,
    records: rows
  };
}


export function exportAuditEvidence() {
  const payload = buildAuditExport();
  const blob = new Blob([JSON.stringify(payload, null, 2)], { type: "application/json" });
  const url = URL.createObjectURL(blob);
  const stamp = new Date(payload.exported_at_ms).toISOString().replace(/[:.]/g, "-");
  const name = "agentos-audit-" + (payload.core_id || "hub") + "-" + stamp + ".json";
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.hidden = true;
  document.body.appendChild(a);
  a.click();
  a.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 1500);
  showToast("已导出 " + payload.record_count + " 条审计记录", "ok");
}


export function renderAuditModule() {
  const chain = state.audit.chain || {};
  const all = state.audit.records || [];
  const types = Array.from(new Set(all.map((r) => r.event_type).filter(Boolean))).sort();
  const rows = filteredAudit();
  if (!state.auditFocus && rows.length) state.auditFocus = rows[0].audit_id;
  const selected = all.find((r) => r.audit_id === state.auditFocus) || rows[0] || null;
  const valid = chain.valid === true;
  const chainBar = e("div", { class: "card chain-bar", dataset: { chainValid: valid ? "true" : "false" } },
    e("div", { class: "row wrap" },
      e("span", { class: "chain-valid " + (valid ? "ok" : "danger") }, valid ? "哈希链正常 valid=true" : "哈希链异常 valid=false"),
      e("span", { class: "meta-line" }, "共 " + (chain.count !== undefined ? chain.count : all.length) + " 条" + (chain.broken_seq !== undefined ? " · 断裂序号 " + chain.broken_seq : "")),
      e("span", { class: "spacer" }),
      actionButton("导出证据", "export-audit", null, { sm: true, cls: "primary", id: "audit-export-btn", title: "导出当前筛选结果与哈希链" })
    )
  );
  const filterBar = e("div", { class: "toolbar" },
    e("label", { class: "field-label-sm", for: "audit-filter-type" }, "类型"),
    e("select", {
      id: "audit-filter-type", class: "select sm", value: state.auditFilter.event_type || "",
      onChange: (ev) => { state.auditFilter.event_type = ev.target.value; }
    }, [["", "全部类型"]].concat(Array.from(new Set(types)).sort().map((t) => [t, eventLabel(t)])).map(([val, label]) => e("option", { value: val, selected: state.auditFilter.event_type === val }, label))),
    e("label", { class: "field-label-sm", for: "audit-filter-task" }, "任务"),
    e("input", {
      id: "audit-filter-task", class: "input sm", type: "text", placeholder: "任务标识片段", value: state.auditFilter.task_id,
      onChange: (ev) => { state.auditFilter.task_id = ev.target.value;}
    }),
    e("label", { class: "field-label-sm", for: "audit-filter-keyword" }, "关键词"),
    e("input", {
      id: "audit-filter-keyword", class: "input sm", type: "text", placeholder: "动作 / 详情 / 操作者", value: state.auditFilter.keyword,
      onChange: (ev) => { state.auditFilter.keyword = ev.target.value;}
    }),
    e("label", { class: "toggle" },
      e("input", {
        id: "audit-filter-degradation", type: "checkbox", checked: Boolean(state.auditFilter.show_degradation),
        onChange: (ev) => { state.auditFilter.show_degradation = ev.target.checked;}
      }),
      e("span", null, "含系统降级")
    ),
    actionButton("重置", "clear-audit-filters", null, { sm: true })
  );
  const tableRows = rows.slice(0, 150).map((r) => {
    const task = r.task_id ? taskById(r.task_id) : null;
    const target = task ? taskLabel(task) : (r.touchpoint_id || (r.task_id ? shortText(r.task_id, 28) : "—"));
    return e("tr", {
      class: "clickable" + (selected && selected.audit_id === r.audit_id ? " selected" : ""),
      dataset: { auditId: r.audit_id },
      onClick: () => {
        const sc = $("audit-list-scroll");
        state.auditScroll = sc ? sc.scrollTop : 0;
        state.auditFocus = r.audit_id;
}
    },
      e("td", null, e("span", { class: "tiny mono nowrap" }, fmtWhen(r.timestamp_ms))),
      e("td", null, e("div", { class: "audit-action" }, e("span", { class: "audit-phrase" }, auditPhrase(r)))),
      e("td", null, e("span", { class: "tiny break" }, target)),
      e("td", null, e("span", { class: "tiny" }, (r.principal && r.principal.user_id) || r.requester_id || "—"))
    );
  });
  const side = selected ? {
    target: selected.task_id ? (taskById(selected.task_id) ? taskLabel(taskById(selected.task_id)) : shortText(selected.task_id, 28)) : (selected.touchpoint_id || "—"),
    actor: (selected.principal && selected.principal.user_id) || selected.requester_id || "—",
    tech: [
      ["event_type / decision", (selected.event_type || "—") + " / " + (selected.decision || "—")],
      ["audit_id", selected.audit_id], ["seq", String(selected.seq)],
      ["dept_id / requester_id", (selected.dept_id || "—") + " / " + (selected.requester_id || "—")],
      ["task / run / step", (selected.task_id || "—") + " / " + (selected.run_id || "—") + " / " + (selected.step_id || "—")],
      ["touchpoint_id", selected.touchpoint_id],
      ["principal", selected.principal ? [(selected.principal.user_id || ""), (selected.principal.agent_id || ""), (selected.principal.client_id || "")].filter(Boolean).join(" · ") : ""],
      ["jti / act_chain", (selected.jti || "—") + " / " + ((selected.act_chain || []).join(" → ") || "—")],
      ["args_digest", selected.args_digest], ["result_digest", selected.result_digest],
      ["idempotency_key", selected.idempotency_key], ["receipt_id", selected.receipt_id],
      ["approval_ticket_id", selected.approval_ticket_id], ["policy_version", selected.policy_id_version],
      ["trace_id", selected.trace_id], ["model_profile", selected.model_profile],
      ["token_usage / cost_usd", (selected.token_usage || 0) + " / " + (selected.cost_usd || 0)],
      ["prev_hash", selected.prev_hash], ["record_hash", selected.record_hash],
      ["archived", String(Boolean(selected.archived))]
    ]
  } : null;
  const evidence = selected ? card("证据详情", null,
    e("div", { class: "evidence-head" },
      e("b", null, auditPhrase(selected)),
      e("span", { class: "tiny mono muted" }, selected.audit_id || "")
    ),
    e("div", { class: "kv-grid" },
      kv("时间", fmtWhen(selected.timestamp_ms)),
      kv("对象", side.target),
      kv("操作者", side.actor),
      kv("部门", selected.dept_id || "—")
    ),
    e("div", { class: "section-k mt10" }, "详情"),
    monoList(selected.detail || "—"),
    idBox("技术标识与哈希", side.tech)
  ) : card("证据详情", null, emptyBox("选择一条审计记录查看证据"));
  return e("div", { class: "stack" },
    chainBar,
    filterBar,
    e("div", { class: "audit-split" },
      e("section", { class: "card audit-list-pane" },
        e("div", { class: "card-head" }, e("div", { class: "card-title" }, "审计记录", e("span", { class: "card-sub" }, rows.length + " / " + all.length + " 条"))),
        e("div", { class: "table-wrap scroll-box", id: "audit-list-scroll" },
          e("table", { class: "table compact", id: "audit-table" },
            e("thead", null, e("tr", null, ["时间", "动作", "对象", "操作者"].map((h) => e("th", null, h)))),
            e("tbody", { id: "audit-table-body" }, tableRows.length ? tableRows : e("tr", null, e("td", { colspan: 4 }, e("div", { class: "empty" }, "没有符合条件的审计记录"))))
          )
        )
      ),
      e("section", { class: "audit-evidence-pane" }, evidence)
    ),
    card("回执证据摘要", routeButton("命令与回执模块 →", "module", "command-receipt", { sm: true }),
      simpleTable(["工具", "任务", "决定 / 结果", "验签", "对账", "幂等"], (state.receipts || []).slice(0, 8).map((r) => [
        e("span", { class: "tiny mono" }, r.tool_name || "—"),
        e("span", { class: "tiny break" }, taskLabel(r.task_id ? taskById(r.task_id) : null)),
        e("span", { class: "tiny" }, humanStatus(r.decision) + " / " + humanStatus(r.outcome)),
        badge(humanStatus(r.signature_status || (r.signature_valid ? "verified" : "unverified")), r.signature_valid ? "ok" : "warn"),
        badge(humanStatus(r.reconcile_status || "—"), statusTone(r.reconcile_status)),
        r.idempotency_hit ? chip("幂等命中", "warn", "sm") : "—"
      ]), "暂无回执", { compact: true })
    )
  );
}

