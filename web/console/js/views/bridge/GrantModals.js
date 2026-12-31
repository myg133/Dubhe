import { actionAttrs } from "../../actions/dispatch.js";
import { actionButton, kv } from "../../components/Primitives.js";
import { fmtGrantMs, grantDirectionText, sideEffectText } from "../../lib/grantsFormat.js";
import { e } from "../../lib/html.js";
import { state } from "../../state/store.js";

function modalShell(label, title, sub, bodyNodes, footNodes) {
  const closeBtn = actionButton("×", "close-modal", null, { cls: "modal-close plain", title: "关闭" });
  return e("div", { class: "modal-backdrop", ...actionAttrs("backdrop", {}) },
    e("div", { class: "modal card-modal", role: "dialog", "aria-modal": "true", "aria-label": label },
      e("div", { class: "modal-head" },
        e("div", { class: "modal-head-left" },
          e("div", { class: "estop-emblem plain" }, "授"),
          e("div", null, e("h2", { class: "modal-title plain" }, title), e("div", { class: "modal-sub plain" }, sub))
        ),
        closeBtn
      ),
      e("div", { class: "modal-body" }, ...bodyNodes),
      e("div", { class: "modal-foot" }, ...footNodes)
    )
  );
}

function sensSelect(id, value, onPick) {
  return e("select", { id: id, class: "select", value: value, onChange: (ev) => { onPick(ev.target.value); } },
    ["S0", "S1", "S2", "S3"].map((s) => e("option", { value: s, selected: value === s }, s))
  );
}

function renderGrantCreate(u, f) {
  const isOut = f.direction !== "inbound_use";
  const body = [
    e("div", { class: "tiny muted" }, "逐 对端 / 域 / 能力 / 版本 精确授权，无通配；提交后进入待审批，由非申请人审批人批准后生效。"),
    e("div", { class: "field" },
      e("label", { class: "field-label-sm", for: "bridge-grant-create-direction" }, "授权方向"),
      e("select", { id: "bridge-grant-create-direction", class: "select", value: f.direction, onChange: (ev) => { f.direction = ev.target.value; } },
        e("option", { value: "outbound_expose", selected: isOut }, "出站暴露（本核允许对端使用）"),
        e("option", { value: "inbound_use", selected: !isOut }, "入站使用（本核可使用对端）")
      )
    ),
    e("div", { class: "field" },
      e("label", { class: "field-label-sm", for: "bridge-grant-create-domain" }, "域（能力所属系统）"),
      e("input", { id: "bridge-grant-create-domain", class: "input wide", type: "text", placeholder: "例如 alerting", value: f.domain, onInput: (ev) => { f.domain = ev.target.value; } })
    ),
    e("div", { class: "field" },
      e("label", { class: "field-label-sm", for: "bridge-grant-create-skill" }, "能力标识"),
      e("input", { id: "bridge-grant-create-skill", class: "input wide mono", type: "text", placeholder: "例如 alert-triage", value: f.skill, onInput: (ev) => { f.skill = ev.target.value; } })
    ),
    e("div", { class: "row wrap" },
      e("div", { class: "field" },
        e("label", { class: "field-label-sm", for: "bridge-grant-create-version" }, "版本约束"),
        e("input", { id: "bridge-grant-create-version", class: "input mono", type: "text", placeholder: "=1.0.0", value: f.version, onInput: (ev) => { f.version = ev.target.value; } })
      ),
      e("div", { class: "field" },
        e("label", { class: "field-label-sm", for: "bridge-grant-create-sens" }, "敏感度上限"),
        sensSelect("bridge-grant-create-sens", f.sens || "S1", (v) => { f.sens = v; })
      ),
      e("div", { class: "field" },
        e("label", { class: "field-label-sm", for: "bridge-grant-create-days" }, "有效天数（空=长期）"),
        e("input", { id: "bridge-grant-create-days", class: "input", type: "number", min: "0", placeholder: "0", value: f.days, onInput: (ev) => { f.days = ev.target.value; } })
      )
    )
  ];
  if (isOut) {
    body.push(e("div", { class: "row wrap" },
      e("div", { class: "field" },
        e("label", { class: "field-label-sm", for: "bridge-grant-create-localdept" }, "本地执行部门（留空沿用桥配置）"),
        e("input", { id: "bridge-grant-create-localdept", class: "input", type: "text", placeholder: "it-ops", value: f.localDept, onInput: (ev) => { f.localDept = ev.target.value; } })
      ),
      e("div", { class: "field" },
        e("label", { class: "field-label-sm", for: "bridge-grant-create-depts" }, "允许的请求方部门（逗号分隔）"),
        e("input", { id: "bridge-grant-create-depts", class: "input", type: "text", placeholder: "it-ops", value: f.reqDepts, onInput: (ev) => { f.reqDepts = ev.target.value; } })
      )
    ));
  }
  body.push(e("div", { class: "field" },
    e("label", { class: "field-label-sm", for: "bridge-grant-create-digest" }, "能力清单摘要（可选，sha256:…）"),
    e("input", { id: "bridge-grant-create-digest", class: "input wide mono", type: "text", placeholder: "留空按当前清单摘要", value: f.manifestDigest, onInput: (ev) => { f.manifestDigest = ev.target.value; } })
  ));
  body.push(e("label", { class: "ack-line" },
    e("input", { id: "bridge-grant-create-confirm", type: "checkbox", checked: f.confirm, onChange: (ev) => { f.confirm = ev.target.checked; } }),
    e("span", null, "强确认：提交该能力授权申请（写审计，待审批人生效）")
  ));
  if (u.grantError) body.push(e("div", { class: "alert error" }, u.grantError));
  const foot = [
    actionButton("取消", "close-modal", null, { sm: true }),
    actionButton("提交授权申请", "bridge-grant-create-submit", null, { id: "bridge-grant-create-submit-btn", cls: "primary", sm: true, disabled: Boolean(u.grantBusy) }),
  ];
  return modalShell("申请能力授权", "申请能力授权 · " + (f.peerId || ""), "出站暴露 / 入站使用 · 精确授权、审批人分离", body, foot);
}

function renderGrantDecision(u, m) {
  const f = u.decide;
  const reject = f.action === "reject";
  const body = [
    e("div", { class: "tiny muted" }, "授权记录 " + (f.grantId || "—") + " · 审批动作 " + (reject ? "拒绝" : "批准")),
    e("div", { class: "field" },
      e("label", { class: "field-label-sm", for: "bridge-grant-comment" }, reject ? "拒绝理由（必填）" : "审批意见（可选）"),
      e("textarea", { id: "bridge-grant-comment", class: "input wide", rows: 3, value: f.comment, onInput: (ev) => { f.comment = ev.target.value; } })
    ),
    e("label", { class: "ack-line" },
      e("input", { id: "bridge-grant-decision-confirm", type: "checkbox", checked: f.confirm, onChange: (ev) => { f.confirm = ev.target.checked; } }),
      e("span", null, reject ? "强确认：拒绝该授权申请（不生效，保留记录）" : "强确认：批准该授权申请（立即生效）")
    )
  ];
  if (u.grantError) body.push(e("div", { class: "alert error" }, u.grantError));
  const foot = [
    actionButton("取消", "close-modal", null, { sm: true }),
    actionButton(reject ? "拒绝申请" : "批准申请", "bridge-grant-decision-submit", null, { id: "bridge-grant-decision-submit-btn", cls: reject ? "danger-solid" : "primary", sm: true, disabled: Boolean(u.grantBusy) }),
  ];
  return modalShell("能力授权审批", (reject ? "拒绝" : "批准") + "能力授权 · " + (f.peerId || ""), "配置动作审批 · 申请人与审批人分离", body, foot);
}

function renderGrantState(u, m) {
  const f = u.grantState;
  const needReason = f.action === "suspend" || f.action === "revoke";
  const titleAction = f.action === "revoke" ? "吊销" : (f.action === "suspend" ? "暂停" : "恢复");
  const body = [
    e("div", { class: "tiny muted" }, "授权记录 " + (f.grantId || "—") + " · 动作 " + titleAction),
    f.action === "revoke" ? e("div", { class: "alert warn" }, "吊销不可恢复：立即阻止新委派并取消未终态在途任务；不能撤回对端已发生副作用。") : null,
    f.action === "suspend" ? e("div", { class: "alert warn" }, "暂停立即生效：新委派被拒绝，绑定该能力的未终态任务与待决审批将被取消。") : null,
    needReason ? e("div", { class: "field" },
      e("label", { class: "field-label-sm", for: "bridge-grant-reason" }, "理由（必填）"),
      e("input", { id: "bridge-grant-reason", class: "input wide", type: "text", value: f.reason, onInput: (ev) => { f.reason = ev.target.value; } })
    ) : null,
    e("label", { class: "ack-line" },
      e("input", { id: "bridge-grant-state-confirm", type: "checkbox", checked: f.confirm, onChange: (ev) => { f.confirm = ev.target.checked; } }),
      e("span", null, "强确认：" + titleAction + "该能力授权（写审计）")
    )
  ];
  if (u.grantError) body.push(e("div", { class: "alert error" }, u.grantError));
  const foot = [
    actionButton("取消", "close-modal", null, { sm: true }),
    actionButton(titleAction, "bridge-grant-state-submit", null, { id: "bridge-grant-state-submit-btn", cls: f.action === "resume" ? "primary" : "danger-solid", sm: true, disabled: Boolean(u.grantBusy) }),
  ];
  return modalShell("变更能力授权状态", titleAction + "能力授权 · " + (f.peerId || ""), "立即生效 · 强确认 + 理由", body.filter(Boolean), foot);
}

function renderGrantImport(u) {
  const f = u.importConfirm;
  const body = [
    e("div", { class: "alert warn" }, "导入只会把既有白名单里的能力逐条生成出站暴露授权草案（不使用通配），每条仍需审批人批准；不会自动切换对端模式。"),
    e("label", { class: "ack-line" },
      e("input", { id: "bridge-grant-import-confirm", type: "checkbox", checked: f.confirm, onChange: (ev) => { f.confirm = ev.target.checked; } }),
      e("span", null, "强确认：从既有白名单导入对端 " + (f.peerId || "") + " 的出站暴露草案")
    )
  ];
  if (u.grantError) body.push(e("div", { class: "alert error" }, u.grantError));
  const foot = [
    actionButton("取消", "close-modal", null, { sm: true }),
    actionButton("导入草案", "bridge-grant-import-submit", null, { id: "bridge-grant-import-submit-btn", cls: "primary", sm: true, disabled: Boolean(u.grantBusy) }),
  ];
  return modalShell("从既有白名单导入", "从既有白名单导入 · " + (f.peerId || ""), "逐条生成出站暴露草案 · 仍需审批", body, foot);
}

function renderGrantBatchCreate(u, f) {
  const isOut = f.direction !== "inbound_use";
  const rows = Array.isArray(f.rows) ? f.rows : [];
  const rowNodes = rows.map((r, i) => e("div", { class: "grant-batch-row" },
    e("input", { id: "bridge-grant-batch-domain-" + i, class: "input sm", type: "text", placeholder: "域", value: r.domain, onInput: (ev) => { r.domain = ev.target.value; } }),
    e("input", { id: "bridge-grant-batch-skill-" + i, class: "input sm mono", type: "text", placeholder: "能力标识", value: r.skill, onInput: (ev) => { r.skill = ev.target.value; } }),
    e("input", { id: "bridge-grant-batch-version-" + i, class: "input sm mono", type: "text", placeholder: "=1.0.0", value: r.version, onInput: (ev) => { r.version = ev.target.value; } }),
    sensSelect("bridge-grant-batch-sens-" + i, r.sens || "S1", (v) => { r.sens = v; }),
    actionButton("移除", "bridge-grant-batch-remove", { index: i }, { sm: true, cls: "ghost", disabled: rows.length <= 1 })
  ));
  const body = [
    e("div", { class: "tiny muted" }, "批量申请 = 一条申请内显式列出多个逐项能力，每条生成独立授权记录、各自审批与单独吊销；不支持通配符，不提供一键全开。"),
    e("div", { class: "field" },
      e("label", { class: "field-label-sm", for: "bridge-grant-batch-direction" }, "授权方向"),
      e("select", { id: "bridge-grant-batch-direction", class: "select", value: f.direction, onChange: (ev) => { f.direction = ev.target.value; } },
        e("option", { value: "outbound_expose", selected: isOut }, "出站暴露（本核允许对端使用）"),
        e("option", { value: "inbound_use", selected: !isOut }, "入站使用（本核可使用对端）")
      )
    ),
    e("div", { class: "stack-sm" }, ...rowNodes,
      e("div", { class: "row wrap" },
        actionButton("添加能力行", "bridge-grant-batch-add", null, { id: "bridge-grant-batch-add", sm: true }),
        e("span", { class: "tiny muted" }, "当前 " + rows.length + " 条显式条目")
      )
    )
  ];
  if (isOut) {
    body.push(e("div", { class: "row wrap" },
      e("div", { class: "field" },
        e("label", { class: "field-label-sm", for: "bridge-grant-batch-localdept" }, "本地执行部门（留空沿用桥配置）"),
        e("input", { id: "bridge-grant-batch-localdept", class: "input", type: "text", placeholder: "it-ops", value: f.localDept, onInput: (ev) => { f.localDept = ev.target.value; } })
      ),
      e("div", { class: "field" },
        e("label", { class: "field-label-sm", for: "bridge-grant-batch-depts" }, "允许的请求方部门（逗号分隔）"),
        e("input", { id: "bridge-grant-batch-depts", class: "input", type: "text", placeholder: "it-ops", value: f.reqDepts, onInput: (ev) => { f.reqDepts = ev.target.value; } })
      ),
      e("div", { class: "field" },
        e("label", { class: "field-label-sm", for: "bridge-grant-batch-days" }, "有效天数（空=长期）"),
        e("input", { id: "bridge-grant-batch-days", class: "input", type: "number", min: "0", placeholder: "0", value: f.days, onInput: (ev) => { f.days = ev.target.value; } })
      )
    ));
  }
  body.push(e("label", { class: "ack-line" },
    e("input", { id: "bridge-grant-batch-confirm", type: "checkbox", checked: f.confirm, onChange: (ev) => { f.confirm = ev.target.checked; } }),
    e("span", null, "强确认：逐条提交所列能力的授权申请（写审计，等待审批人逐项批准）")
  ));
  if (u.grantError) body.push(e("div", { class: "alert error" }, u.grantError));
  const foot = [
    actionButton("取消", "close-modal", null, { sm: true }),
    actionButton("提交批量申请", "bridge-grant-batch-create-submit", null, { id: "bridge-grant-batch-submit-btn", cls: "primary", sm: true, disabled: Boolean(u.grantBusy) }),
  ];
  return modalShell("批量申请能力授权", "批量申请能力授权 · " + (f.peerId || ""), "逐条显式条目 · 各自独立可吊销", body, foot);
}

function renderGrantBatchDecision(u, f) {
  const reject = f.action === "reject";
  const items = Array.isArray(f.items) ? f.items : [];
  const all = state.bridgeGrants.items || [];
  const rows = items.map((it) => {
    const g = all.find((x) => x.peer_id === it.peer_id && x.grant_id === it.grant_id) || {};
    return e("div", { class: "grant-batch-item" },
      e("span", { class: "mono tiny" }, it.peer_id || "—"),
      e("span", { class: "tiny" }, grantDirectionText(g.direction)),
      e("span", { class: "mono tiny" }, (g.domain || "default") + " / " + (g.skill_id || it.grant_id)),
      e("span", { class: "tiny mono" }, g.version_constraint || "—"),
      e("span", { class: "tiny" }, g.max_sensitivity || "—")
    );
  });
  const body = [
    e("div", { class: "tiny muted" }, "逐条列出的 " + items.length + " 条待审批授权；每条独立记录、独立审批人与审批引用，批准后仍可单独暂停或吊销。"),
    e("div", { class: "grant-batch-list" }, ...rows),
    e("div", { class: "field" },
      e("label", { class: "field-label-sm", for: "bridge-grant-batch-comment" }, reject ? "拒绝理由（必填）" : "审批意见（可选）"),
      e("textarea", { id: "bridge-grant-batch-comment", class: "input wide", rows: 3, value: f.comment, onInput: (ev) => { f.comment = ev.target.value; } })
    ),
    e("label", { class: "ack-line" },
      e("input", { id: "bridge-grant-batch-decision-confirm", type: "checkbox", checked: f.confirm, onChange: (ev) => { f.confirm = ev.target.checked; } }),
      e("span", null, reject ? "强确认：逐条拒绝已明确选择的授权申请（不生效，保留记录）" : "强确认：逐条批准已明确选择的授权申请（各自生效）")
    )
  ];
  if (u.grantError) body.push(e("div", { class: "alert error" }, u.grantError));
  const foot = [
    actionButton("取消", "close-modal", null, { sm: true }),
    actionButton(reject ? "批量拒绝所选" : "批量批准所选", "bridge-grant-batch-decision-submit", null, { id: "bridge-grant-batch-decision-submit-btn", cls: reject ? "danger-solid" : "primary", sm: true, disabled: Boolean(u.grantBusy) }),
  ];
  return modalShell("能力授权批量审批", (reject ? "批量拒绝" : "批量批准") + "能力授权 · " + items.length + " 条", "逐条明确选择 · 审批人分离 · 无通配", body, foot);
}

function renderManifestPull(u, f) {
  const s = f.summary;
  const body = [
    e("div", { class: "tiny muted" }, "按需向对端拉取单个能力的细清单摘要（渐进式披露）：不整包同步、不预先落全量清单；本端仅保留短期缓存，拉取前置核验签名摘要。"),
    e("div", { class: "row wrap" },
      e("div", { class: "field" },
        e("label", { class: "field-label-sm", for: "bridge-manifest-skill" }, "能力标识（单个，不支持通配）"),
        e("input", { id: "bridge-manifest-skill", class: "input wide mono", type: "text", placeholder: "例如 alert-triage", value: f.skill, onInput: (ev) => { f.skill = ev.target.value; } })
      ),
      e("div", { class: "field" },
        e("label", { class: "field-label-sm", for: "bridge-manifest-version" }, "版本（可留空取当前）"),
        e("input", { id: "bridge-manifest-version", class: "input mono", type: "text", placeholder: "1.0.0", value: f.version, onInput: (ev) => { f.version = ev.target.value; } })
      )
    ),
    e("div", { class: "row wrap" },
      actionButton("拉取细清单摘要", "bridge-manifest-pull-submit", null, { id: "bridge-manifest-pull-btn", cls: "primary", sm: true, disabled: Boolean(f.busy) }),
      e("span", { class: "tiny muted" }, "对端 " + (f.peerId || "—"))
    )
  ];
  if (f.error) body.push(e("div", { class: "alert error" }, f.error));
  if (s) {
    const limits = s.limits || {};
    body.push(e("div", { class: "manifest-summary", id: "bridge-manifest-summary" },
      e("div", { class: "section-k" }, "细清单摘要 · " + (s.skill_id || "") + "@" + (s.version || "")),
      e("div", { class: "kv-grid" },
        kv("域", s.domain || "—"),
        kv("用途", s.purpose || "—"),
        kv("细清单摘要", s.manifest_digest || "—", true),
        kv("敏感度", s.sensitivity || "—"),
        kv("副作用", sideEffectText(s.side_effect)),
        kv("审批要求", s.requires_approval ? "需要本核审批" : "无需审批"),
        kv("绑定工具", (s.bound_tools || []).join("、") || "—", true),
        kv("输入字段", (s.inputs_fields || []).join("、") || "—"),
        kv("必填输入", (s.inputs_required || []).join("、") || "—"),
        kv("输出字段", (s.outputs_fields || []).join("、") || "—"),
        kv("限额（字节 / 时限）", [limits.max_intent_bytes, limits.max_context_bytes, limits.max_deadline_ms].filter((x) => x !== undefined).join(" / ") || "—"),
        kv("清单有效期至", fmtGrantMs(s.expires_at_ms)),
        kv("来源", s.cached ? "本端短期缓存（仍按需核验）" : "本次按需向对端拉取")
      ),
      e("div", { class: "row wrap mt8" },
        actionButton("用于入站使用申请", "bridge-manifest-use-grant", null, { id: "bridge-manifest-use-btn", cls: "primary", sm: true })
      )
    ));
  }
  const foot = [
    actionButton("关闭", "close-modal", null, { sm: true }),
  ];
  return modalShell("按需拉取对端细清单摘要", "对端细清单摘要 · " + (f.peerId || ""), "渐进式披露 · 按需拉取 · 短期缓存", body, foot);
}

function renderCardRenew(u, f) {
  const body = [
    e("div", { class: "tiny muted" }, "续签名核级能力卡：为对端关系签发新版本（同一桥身份密钥签名、旧版摘要指向旧版）。对端在下一次心跳/访问感知版本变化后拉取新卡；写审计。"),
    e("label", { class: "ack-line" },
      e("input", { id: "bridge-card-renew-confirm", type: "checkbox", checked: f.confirm, onChange: (ev) => { f.confirm = ev.target.checked; } }),
      e("span", null, "强确认：续签本端签发给对端 " + (f.peerId || "") + " 的能力卡")
    )
  ];
  if (u.grantError) body.push(e("div", { class: "alert error" }, u.grantError));
  const foot = [
    actionButton("取消", "close-modal", null, { sm: true }),
    actionButton("续签能力卡", "bridge-card-renew-submit", null, { id: "bridge-card-renew-submit-btn", cls: "primary", sm: true, disabled: Boolean(u.grantBusy) }),
  ];
  return modalShell("续签星核级能力卡", "续签能力卡 · " + (f.peerId || ""), "版本链延续 · 写审计", body, foot);
}

function renderCardRefresh(u, f) {
  const body = [
    e("div", { class: "tiny muted" }, "立即向对端拉取并验签最新星核级能力卡，更新本端缓存的版本与差异视图。刷新会写入本端状态并记录结构化审计（含对端、结果、版本与错误原因，不记录密钥或令牌）。"),
    e("label", { class: "ack-line" },
      e("input", { id: "bridge-card-refresh-confirm", type: "checkbox", checked: f.confirm, onChange: (ev) => { f.confirm = ev.target.checked; } }),
      e("span", null, "强确认：刷新对端 " + (f.peerId || "") + " 的能力卡（写审计）")
    )
  ];
  if (u.grantError) body.push(e("div", { class: "alert error" }, u.grantError));
  const foot = [
    actionButton("取消", "close-modal", null, { sm: true }),
    actionButton("刷新能力卡", "bridge-card-refresh-submit", null, { id: "bridge-card-refresh-submit-btn", cls: "primary", sm: true, disabled: Boolean(u.grantBusy) }),
  ];
  return modalShell("刷新对端能力卡", "刷新能力卡 · " + (f.peerId || ""), "强确认 · 写审计", body, foot);
}

export function renderGrantModal(m) {
  const u = state.bridgeUi;
  if (m.type === "bridge-grant-create") return renderGrantCreate(u, u.create);
  if (m.type === "bridge-grant-decision") return renderGrantDecision(u, m);
  if (m.type === "bridge-grant-state") return renderGrantState(u, m);
  if (m.type === "bridge-grant-import") return renderGrantImport(u);
  if (m.type === "bridge-grant-batch-create") return renderGrantBatchCreate(u, u.batchCreate);
  if (m.type === "bridge-grant-batch-decision") return renderGrantBatchDecision(u, u.batchDecision);
  if (m.type === "bridge-manifest-pull") return renderManifestPull(u, u.manifestPull);
  if (m.type === "bridge-card-renew") return renderCardRenew(u, u.cardRenew);
  if (m.type === "bridge-card-refresh") return renderCardRefresh(u, u.cardRefresh);
  return null;
}
