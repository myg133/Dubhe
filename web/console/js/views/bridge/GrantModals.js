import { actionAttrs } from "../../actions/dispatch.js";
import { actionButton } from "../../components/Primitives.js";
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

export function renderGrantModal(m) {
  const u = state.bridgeUi;
  if (m.type === "bridge-grant-create") return renderGrantCreate(u, u.create);
  if (m.type === "bridge-grant-decision") return renderGrantDecision(u, m);
  if (m.type === "bridge-grant-state") return renderGrantState(u, m);
  if (m.type === "bridge-grant-import") return renderGrantImport(u);
  return null;
}
