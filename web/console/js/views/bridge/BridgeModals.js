import { updateManualFingerprint } from "../../actions/bridge.js";
import { actionAttrs } from "../../actions/dispatch.js";
import { actionButton, card } from "../../components/Primitives.js";
import { countdown, fmtWhen } from "../../lib/format.js";
import { e } from "../../lib/html.js";
import { bridgeIdentityView } from "../../state/selectors.js";
import { state } from "../../state/store.js";
import { renderGrantModal } from "./GrantModals.js";

export function renderBridgeModal() {
  const m = state.modal || {};
  if (String(m.type || "").startsWith("bridge-grant")) return renderGrantModal(m);
  if (String(m.type || "").startsWith("bridge-manifest") || m.type === "bridge-card-renew" || m.type === "bridge-card-refresh") return renderGrantModal(m);
  const closeBtn = actionButton("×", "close-modal", null, { cls: "modal-close plain", title: "关闭" });
  if (m.type === "bridge-key-rotate-request" || m.type === "bridge-key-rotate-decision") {
    const u = state.bridgeUi;
    const isReq = m.type === "bridge-key-rotate-request";
    const f = isReq ? u.keyRotate : u.keyRotateDecide;
    const idn = bridgeIdentityView();
    const reject = !isReq && f.action === "reject";
    const body = [
      e("div", { class: "alert warn" }, "轮换将在批准后生成新的桥身份密钥并替换本机密钥文件（旧密钥保留 .prev 备份）：对端必须更新本核桥公钥后桥接恢复；旧能力卡与旧令牌验签失败（未通过即拒绝）；不自动通知对端，不自动中断在途任务。"),
      isReq ? e("div", { class: "tiny muted" }, "当前桥身份 " + (idn ? idn.bridge_id : "—") + " · 指纹 " + (idn ? idn.fingerprint : "—")) : e("div", { class: "tiny muted" }, "轮换申请 " + (f.rotationId || "—") + " · 动作 " + (reject ? "拒绝" : "批准并轮换")),
      isReq ? e("div", { class: "field" },
        e("label", { class: "field-label-sm", for: "bridge-key-rotate-reason" }, "轮换原因（必填）"),
        e("textarea", { id: "bridge-key-rotate-reason", class: "input wide", rows: 3, value: f.reason, onInput: (ev) => { f.reason = ev.target.value; } })
      ) : e("div", { class: "field" },
        e("label", { class: "field-label-sm", for: "bridge-key-rotate-comment" }, reject ? "拒绝理由（必填）" : "审批意见（可选）"),
        e("textarea", { id: "bridge-key-rotate-comment", class: "input wide", rows: 3, value: f.comment, onInput: (ev) => { f.comment = ev.target.value; } })
      ),
      e("label", { class: "ack-line" },
        e("input", { id: isReq ? "bridge-key-rotate-confirm" : "bridge-key-rotate-decision-confirm", type: "checkbox", checked: f.confirm, onChange: (ev) => { f.confirm = ev.target.checked; } }),
        e("span", null, isReq ? "强确认：提交桥身份密钥轮换申请（写审计，等待非申请人审批人批准）" : (reject ? "强确认：拒绝该轮换申请（不生效，保留记录）" : "强确认：批准并立即轮换桥身份密钥（新密钥生效，写审计）"))
      ),
      u.error ? e("div", { class: "alert error" }, u.error) : null
    ];
    return e("div", { class: "modal-backdrop", ...actionAttrs("backdrop", {}) },
      e("div", { class: "modal card-modal", role: "dialog", "aria-modal": "true", "aria-label": isReq ? "申请桥身份密钥轮换" : "审批桥身份密钥轮换" },
        e("div", { class: "modal-head" },
          e("div", { class: "modal-head-left" },
            e("div", { class: "estop-emblem plain" }, "钥"),
            e("div", null,
              e("h2", { class: "modal-title plain" }, isReq ? "申请桥身份密钥轮换" : (reject ? "拒绝桥身份密钥轮换" : "批准桥身份密钥轮换")),
              e("div", { class: "modal-sub plain" }, isReq ? "配置动作 · 申请与审批分离 · 写审计" : "配置动作审批 · 审批人非申请人")
            )
          ),
          closeBtn
        ),
        e("div", { class: "modal-body" }, ...body),
        e("div", { class: "modal-foot" },
          actionButton("取消", "close-modal", null, { sm: true }),
          actionButton(isReq ? "提交轮换申请" : (reject ? "拒绝申请" : "批准并轮换"), isReq ? "bridge-key-rotate-submit" : "bridge-key-rotate-decision-submit", null, {
            id: isReq ? "bridge-key-rotate-submit-btn" : "bridge-key-rotate-decision-submit-btn",
            cls: reject ? "danger-solid" : "primary", sm: true, disabled: Boolean(u.busy)
          })
        )
      )
    );
  }
  if (m.type === "bridge-invite") {
    const u = state.bridgeUi;
    const res = u.inviteResult;
    const body = res ? e("div", { class: "stack" },
      e("div", { class: "alert info" }, "仅显示一次 · 交予发起核管理员"),
      e("div", { class: "field" },
        e("label", { class: "field-label-sm", for: "bridge-invite-code" }, "一次性邀请码"),
        e("textarea", { id: "bridge-invite-code", class: "input wide mono", rows: 4, readonly: "readonly", value: res.code || "" })
      ),
      e("div", { class: "row wrap" },
        actionButton("复制邀请码", "bridge-copy-fp", { fp: res.code || "", target: "bridge-invite-code" }, { cls: "primary", sm: true }),
        e("span", { class: "tiny muted" }, "有效期至 " + fmtWhen(res.expires_at_ms) + "（", countdown(res.expires_at_ms), "）")
      )
    ) : e("div", { class: "stack" },
      e("div", { class: "note" }, "一次性 · 24 小时有效 · 写审计"),
      e("label", { class: "ack-line" },
        e("input", { id: "bridge-invite-ack", type: "checkbox", checked: u.inviteAck, onChange: (ev) => { u.inviteAck = ev.target.checked;} }),
        e("span", null, "确认生成")
      ),
      u.error ? e("div", { class: "alert error" }, u.error) : null
    );
    return e("div", { class: "modal-backdrop", ...actionAttrs("backdrop", {}) },
      e("div", { class: "modal card-modal", role: "dialog", "aria-modal": "true", "aria-label": "生成邀请码" },
        e("div", { class: "modal-head" },
          e("div", { class: "modal-head-left" },
            e("div", { class: "estop-emblem plain" }, "码"),
            e("div", null, e("h2", { class: "modal-title plain" }, "生成邀请码"), e("div", { class: "modal-sub plain" }, "一次性 · 24 小时有效"))
          ),
          closeBtn
        ),
        e("div", { class: "modal-body" }, body),
        e("div", { class: "modal-foot" },
          actionButton("关闭", "close-modal", null, { sm: true }),
          res ? null : actionButton("生成邀请码", "bridge-invite-create", null, { id: "bridge-invite-create-btn", cls: "primary", sm: true, disabled: !u.inviteAck || Boolean(u.busy) })
        )
      )
    );
  }
  if (m.type === "bridge-join") {
    const u = state.bridgeUi;
    const f = u.join;
    const idn = bridgeIdentityView();
    const sensSel = e("select", { id: "bridge-join-sens", class: "select", value: f.sens, onChange: (ev) => { f.sens = ev.target.value; } },
      ["S0", "S1", "S2", "S3"].map((v) => e("option", { value: v, selected: f.sens === v }, v)));
    return e("div", { class: "modal-backdrop", ...actionAttrs("backdrop", {}) },
      e("div", { class: "modal card-modal", role: "dialog", "aria-modal": "true", "aria-label": "邀请建桥" },
        e("div", { class: "modal-head" },
          e("div", { class: "modal-head-left" },
            e("div", { class: "estop-emblem plain" }, "桥"),
            e("div", null, e("h2", { class: "modal-title plain" }, "邀请建桥"), e("div", { class: "modal-sub plain" }, "对端审批通过后自动建桥"))
          ),
          closeBtn
        ),
        e("div", { class: "modal-body" },
          e("div", { class: "form-note-line" },
            e("span", { class: "field-label-sm" }, "本端桥身份"),
            e("b", { class: "mono" }, idn ? (idn.bridge_id || "—") : "未启用星桥"),
            e("span", { class: "mono tiny muted" }, idn ? (idn.fingerprint || "—") : "—")
          ),
          e("div", { class: "field" },
            e("label", { class: "field-label-sm", for: "bridge-join-endpoint" }, "对端星门 URL"),
            e("input", { id: "bridge-join-endpoint", class: "input wide", type: "text", placeholder: "https://host:port", value: f.endpoint, onInput: (ev) => { f.endpoint = ev.target.value; } })
          ),
          e("div", { class: "field" },
            e("label", { class: "field-label-sm", for: "bridge-join-code" }, "一次性邀请码"),
            e("textarea", { id: "bridge-join-code", class: "input wide mono", rows: 3, placeholder: "sbinv1.…", value: f.code, onInput: (ev) => { f.code = ev.target.value; } })
          ),
          e("div", { class: "form-row" },
            e("div", { class: "field" }, e("label", { class: "field-label-sm", for: "bridge-join-depts" }, "允许部门"), e("input", { id: "bridge-join-depts", class: "input", type: "text", value: f.depts, onInput: (ev) => { f.depts = ev.target.value; } })),
            e("div", { class: "field" }, e("label", { class: "field-label-sm", for: "bridge-join-sens" }, "敏感度上限"), sensSel),
            e("div", { class: "field" }, e("label", { class: "field-label-sm", for: "bridge-join-note" }, "备注"), e("input", { id: "bridge-join-note", class: "input", type: "text", value: f.note, onInput: (ev) => { f.note = ev.target.value; } }))
          ),
          e("label", { class: "ack-line" },
            e("input", { id: "bridge-join-confirm", type: "checkbox", checked: f.confirm, onChange: (ev) => { f.confirm = ev.target.checked; } }),
            e("span", null, "强确认：已核对对端 URL 与邀请码（写审计）")
          ),
          u.error ? e("div", { class: "alert error" }, u.error) : null
        ),
        e("div", { class: "modal-foot" },
          actionButton("取消", "close-modal", null, { sm: true }),
          actionButton("提交建桥申请", "bridge-join-submit", null, { id: "bridge-join-submit-btn", cls: "primary", sm: true, disabled: Boolean(u.busy) })
        )
      )
    );
  }
  if (m.type === "bridge-manual") {
    const u = state.bridgeUi;
    const f = u.manual;
    const sensSel = e("select", { id: "bridge-manual-sens", class: "select", value: f.sens, onChange: (ev) => { f.sens = ev.target.value; } },
      ["S0", "S1", "S2", "S3"].map((v) => e("option", { value: v, selected: f.sens === v }, v)));
    return e("div", { class: "modal-backdrop", ...actionAttrs("backdrop", {}) },
      e("div", { class: "modal card-modal", role: "dialog", "aria-modal": "true", "aria-label": "手动互 pin 添加星桥" },
        e("div", { class: "modal-head" },
          e("div", { class: "modal-head-left" },
            e("div", { class: "estop-emblem plain" }, "Pin"),
            e("div", null, e("h2", { class: "modal-title plain" }, "手动互 pin（高级）"), e("div", { class: "modal-sub plain" }, "两边各自添加并核对指纹"))
          ),
          closeBtn
        ),
        e("div", { class: "modal-body" },
          e("div", { class: "form-row" },
            e("div", { class: "field" }, e("label", { class: "field-label-sm", for: "bridge-manual-peer" }, "对端桥 ID"), e("input", { id: "bridge-manual-peer", class: "input", type: "text", value: f.peerId, onInput: (ev) => { f.peerId = ev.target.value; } })),
            e("div", { class: "field" }, e("label", { class: "field-label-sm", for: "bridge-manual-core" }, "对端核心 ID"), e("input", { id: "bridge-manual-core", class: "input", type: "text", value: f.coreId, onInput: (ev) => { f.coreId = ev.target.value; } }))
          ),
          e("div", { class: "field" }, e("label", { class: "field-label-sm", for: "bridge-manual-endpoint" }, "对端星门 URL"), e("input", { id: "bridge-manual-endpoint", class: "input wide", type: "text", placeholder: "https://…", value: f.endpoint, onInput: (ev) => { f.endpoint = ev.target.value; } })),
          e("div", { class: "field" },
            e("label", { class: "field-label-sm", for: "bridge-manual-pubkey" }, "对端桥公钥（base64）"),
            e("input", { id: "bridge-manual-pubkey", class: "input wide mono", type: "text", value: f.pubkey, onInput: (ev) => { f.pubkey = ev.target.value; updateManualFingerprint(ev.target.value); } }),
            e("div", { class: "tiny muted mt6" }, "指纹 ", e("code", { id: "bridge-manual-fp", class: "mono" }, f.fp || "粘贴公钥后计算"))
          ),
          e("div", { class: "form-row" },
            e("div", { class: "field" }, e("label", { class: "field-label-sm", for: "bridge-manual-depts" }, "允许部门（逗号分隔）"), e("input", { id: "bridge-manual-depts", class: "input", type: "text", value: f.depts, onInput: (ev) => { f.depts = ev.target.value; } })),
            e("div", { class: "field" }, e("label", { class: "field-label-sm", for: "bridge-manual-sens" }, "过桥敏感度上限"), sensSel),
            e("div", { class: "field" }, e("label", { class: "field-label-sm", for: "bridge-manual-note" }, "备注（可选）"), e("input", { id: "bridge-manual-note", class: "input", type: "text", value: f.note, onInput: (ev) => { f.note = ev.target.value; } }))
          ),
          e("label", { class: "ack-line" },
            e("input", { id: "bridge-manual-enabled", type: "checkbox", checked: f.enabled, onChange: (ev) => { f.enabled = ev.target.checked; } }),
            e("span", null, "添加后立即启用连接")
          ),
          e("label", { class: "ack-line" },
            e("input", { id: "bridge-manual-confirm", type: "checkbox", checked: f.confirm, onChange: (ev) => { f.confirm = ev.target.checked; } }),
            e("span", null, "已核对公钥指纹 · 确认添加（写审计）")
          ),
          u.error ? e("div", { class: "alert error" }, u.error) : null
        ),
        e("div", { class: "modal-foot" },
          actionButton("取消", "close-modal", null, { sm: true }),
          actionButton("添加", "bridge-manual-submit", null, { id: "bridge-manual-submit-btn", cls: "primary", sm: true, disabled: Boolean(u.busy) })
        )
      )
    );
  }
  if (m.type === "bridge-edit") {
    const u = state.bridgeUi;
    const f = u.edit;
    const sensSel = e("select", { id: "bridge-edit-sens", class: "select", value: f.sens, onChange: (ev) => { f.sens = ev.target.value; } },
      ["S0", "S1", "S2", "S3"].map((v) => e("option", { value: v, selected: f.sens === v }, v)));
    return e("div", { class: "modal-backdrop", ...actionAttrs("backdrop", {}) },
      e("div", { class: "modal card-modal", role: "dialog", "aria-modal": "true", "aria-label": "编辑星桥对端" },
        e("div", { class: "modal-head" },
          e("div", { class: "modal-head-left" },
            e("div", { class: "estop-emblem plain" }, "编"),
            e("div", null, e("h2", { class: "modal-title plain" }, "编辑对端 · " + (f.peerId || "")), e("div", { class: "modal-sub plain" }, "热加载生效 · 写审计"))
          ),
          closeBtn
        ),
        e("div", { class: "modal-body" },
          e("div", { class: "form-row" },
            e("div", { class: "field" }, e("label", { class: "field-label-sm", for: "bridge-edit-depts" }, "允许部门（逗号分隔）"), e("input", { id: "bridge-edit-depts", class: "input wide", type: "text", value: f.depts, onInput: (ev) => { f.depts = ev.target.value; } })),
            e("div", { class: "field" }, e("label", { class: "field-label-sm", for: "bridge-edit-sens" }, "过桥敏感度上限"), sensSel)
          ),
          e("div", { class: "field" }, e("label", { class: "field-label-sm", for: "bridge-edit-note" }, "备注"), e("input", { id: "bridge-edit-note", class: "input wide", type: "text", value: f.note, onInput: (ev) => { f.note = ev.target.value; } })),
          e("label", { class: "ack-line" },
            e("input", { id: "bridge-edit-enabled", type: "checkbox", checked: f.enabled, onChange: (ev) => { f.enabled = ev.target.checked; } }),
            e("span", null, "启用该对端连接")
          ),
          e("label", { class: "ack-line" },
            e("input", { id: "bridge-edit-confirm", type: "checkbox", checked: f.confirm, onChange: (ev) => { f.confirm = ev.target.checked; } }),
            e("span", null, "确认修改（写审计）")
          ),
          u.error ? e("div", { class: "alert error" }, u.error) : null
        ),
        e("div", { class: "modal-foot" },
          actionButton("取消", "close-modal", null, { sm: true }),
          actionButton("保存", "bridge-edit-submit", null, { id: "bridge-edit-submit-btn", cls: "primary", sm: true, disabled: Boolean(u.busy) })
        )
      )
    );
  }
  if (m.type === "bridge-toggle") {
    const u = state.bridgeUi;
    const f = u.toggle;
    return e("div", { class: "modal-backdrop", ...actionAttrs("backdrop", {}) },
      e("div", { class: "modal card-modal", role: "dialog", "aria-modal": "true", "aria-label": "启停星桥对端" },
        e("div", { class: "modal-head" },
          e("div", { class: "modal-head-left" },
            e("div", { class: "estop-emblem plain" }, "启"),
            e("div", null, e("h2", { class: "modal-title plain" }, (f.enabled ? "启用" : "停用") + "对端 · " + (f.peerId || "")), e("div", { class: "modal-sub plain" }, f.enabled ? "立即握手" : "停止该对端心跳、过桥与委托"))
          ),
          closeBtn
        ),
        e("div", { class: "modal-body" },
          e("label", { class: "ack-line" },
            e("input", { id: "bridge-toggle-confirm", type: "checkbox", checked: f.confirm, onChange: (ev) => { f.confirm = ev.target.checked;} }),
            e("span", null, "确认" + (f.enabled ? "启用" : "停用") + "（写审计）")
          ),
          u.error ? e("div", { class: "alert error" }, u.error) : null
        ),
        e("div", { class: "modal-foot" },
          actionButton("取消", "close-modal", null, { sm: true }),
          actionButton(f.enabled ? "启用" : "停用", "bridge-toggle-submit", null, { id: "bridge-toggle-submit-btn", cls: f.enabled ? "primary" : "danger-solid", sm: true, disabled: !f.confirm || Boolean(u.busy) })
        )
      )
    );
  }
  if (m.type === "bridge-quarantine") {
    const u = state.bridgeUi;
    const f = u.quarantine;
    const q = f.mode === "quarantine";
    return e("div", { class: "modal-backdrop", ...actionAttrs("backdrop", {}) },
      e("div", { class: "modal card-modal", role: "dialog", "aria-modal": "true", "aria-label": "隔离星桥对端" },
        e("div", { class: "modal-head" },
          e("div", { class: "modal-head-left" },
            e("div", { class: "estop-emblem plain" }, "隔"),
            e("div", null, e("h2", { class: "modal-title plain" }, (q ? "隔离" : "解除隔离") + "对端 · " + (f.peerId || "")), e("div", { class: "modal-sub plain" }, q ? "拒绝入站请求，收敛在途任务与审批 · 写审计" : "清除隔离标记并重新握手"))
          ),
          closeBtn
        ),
        e("div", { class: "modal-body" },
          e("div", { class: "field" },
            e("label", { class: "field-label-sm", for: "bridge-quarantine-reason" }, q ? "隔离原因（必填）" : "解除原因（可选）"),
            e("input", { id: "bridge-quarantine-reason", class: "input wide", type: "text", value: f.reason, onInput: (ev) => { f.reason = ev.target.value; } })
          ),
          e("label", { class: "ack-line" },
            e("input", { id: "bridge-quarantine-confirm", type: "checkbox", checked: f.confirm, onChange: (ev) => { f.confirm = ev.target.checked; } }),
            e("span", null, q ? "确认隔离（不撤回对端已执行的远端副作用）" : "确认解除隔离")
          ),
          u.error ? e("div", { class: "alert error" }, u.error) : null
        ),
        e("div", { class: "modal-foot" },
          actionButton("取消", "close-modal", null, { sm: true }),
          actionButton(q ? "隔离" : "解除隔离", "bridge-quarantine-submit", null, { id: "bridge-quarantine-submit-btn", cls: q ? "danger-solid" : "primary", sm: true, disabled: Boolean(u.busy) })
        )
      )
    );
  }
  if (m.type === "bridge-delete") {
    const u = state.bridgeUi;
    const f = u.del;
    const ok = (f.typed || "").trim() === f.peerId && f.peerId !== "";
    return e("div", { class: "modal-backdrop", ...actionAttrs("backdrop", {}) },
      e("div", { class: "modal card-modal", role: "dialog", "aria-modal": "true", "aria-label": "删除星桥对端" },
        e("div", { class: "modal-head" },
          e("div", { class: "modal-head-left" },
            e("div", { class: "estop-emblem plain" }, "删"),
            e("div", null, e("h2", { class: "modal-title plain" }, "删除对端 · " + (f.peerId || "")), e("div", { class: "modal-sub plain" }, "立即断开并移除配置 · 不撤回对端已执行动作"))
          ),
          closeBtn
        ),
        e("div", { class: "modal-body" },
          e("div", { class: "alert warn" }, "不可撤销 · 输入对端桥 ID 确认："),
          e("div", { class: "field" },
            e("label", { class: "field-label-sm", for: "bridge-delete-confirm" }, "输入 " + f.peerId),
            e("input", {
              id: "bridge-delete-confirm", class: "input wide mono", type: "text", value: f.typed, placeholder: f.peerId,
              onInput: (ev) => { f.typed = ev.target.value; }
            })
          ),
          u.error ? e("div", { class: "alert error" }, u.error) : null
        ),
        e("div", { class: "modal-foot" },
          actionButton("取消", "close-modal", null, { sm: true }),
          actionButton("删除", "bridge-delete-submit", null, { id: "bridge-delete-submit-btn", cls: "danger-solid", sm: true, disabled: !ok || Boolean(u.busy) })
        )
      )
    );
  }
  return null;
}

