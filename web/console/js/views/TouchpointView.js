import { actionAttrs } from "../actions/dispatch.js";
import { chip, sideEffectBadge, statusBadge } from "../components/Badges.js";
import { actionButton, card, emptyBox, fact, idBox, kv, routeButton, simpleTable } from "../components/Primitives.js";
import { auditPhrase, fmtClock, fmtTime, fmtWhen, humanStatus, humanText, rejectReasonText, scopeText, sensText, shortText } from "../lib/format.js";
import { e } from "../lib/html.js";
import { activeTakeoverForTouchpoint, selectedTouchpointId, touchpointViews, tpConnected, tpKindText, tpQuarantined, tpStatus } from "../state/selectors.js";
import { canEstop, canTakeover, readOnly } from "../state/session.js";
import { state } from "../state/store.js";

export function renderTouchpoint() {
  const list = touchpointViews();
  const id = selectedTouchpointId();
  if (!id) {
    return e("div", { class: "empty-page" },
      e("div", { class: "empty-title" }, "暂无星锚"),
      e("div", { class: "empty-sub" }, "")
    );
  }
  const v = list.find((x) => x.id === id) || { id, reg: null, access: null, conn: null };
  const reg = v.reg || {};
  const conn = v.conn || {};
  const access = v.access || {};
  const status = tpStatus(v);
  const tools = reg.tools || [];
  const skills = reg.skills || [];
  const sources = reg.event_sources || [];
  const warnings = (reg.warnings || []).concat(access.warnings || []);
  const tpAudits = (state.audit.records || []).filter((r) => r.touchpoint_id === id || (r.detail && String(r.detail).includes(id))).sort((a, b) => (b.seq || 0) - (a.seq || 0)).slice(0, 8);
  const relatedTasks = state.tasks.filter((t) => t.source_touchpoint === id || (t.steps || []).some((st) => st.touchpoint_id === id));
  const takeover = activeTakeoverForTouchpoint(id);
  const currentRegistered = Boolean(v.reg || (v.access && v.access.in_registry));
  const rejectRecent = Boolean(access.last_reject_at_ms) && (Date.now() - Number(access.last_reject_at_ms)) <= 600000;
  const rejected = currentRegistered || !rejectRecent ? 0 : (access.rejected_count || 0);
  const manifest = reg.manifest_version || access.manifest_version || "";

  const facts = [
    fact("类型", tpKindText(v), tpQuarantined(v) ? "已隔离" : "运行时注册"),
    fact("状态", humanStatus(status), tpConnected(v) ? "已连接" : "未连接"),
    fact("延迟", conn.lag_ms !== undefined ? conn.lag_ms + "ms" : "—", conn.last_heartbeat_ms ? "心跳 " + fmtClock(conn.last_heartbeat_ms) : ""),
    fact("队列 / 信用", (conn.queue_depth !== undefined ? conn.queue_depth : "—") + " / " + (conn.credits_remaining !== undefined ? conn.credits_remaining : "—"), ""),
    fact("工具", String(tools.length || access.tools_count || 0), skills.length || access.skills_count || 0 ? (skills.length || access.skills_count || 0) + " 个 Skill" : ""),
    fact("Skill", String(skills.length || access.skills_count || 0), ""),
    fact("事件源", String(sources.length), sources.join(" · "))
  ];

  const connCard = card("身份、连接与租约", null,
    tpQuarantined(v) ? e("div", { class: "alert error" }, "已隔离：" + (reg.quarantine_reason || access.quarantine_reason || "证书吊销或失陷判定") + "；新任务拒绝、在途任务收敛、审批拦截、事件与命令双向隔离。") : null,
    e("div", { class: "kv-grid" },
      kv("星锚", id, true),
      kv("类型", tpKindText(v)),
      kv("归属 / 范围", (reg.owner_dept || access.owner_dept || "—") + " / " + scopeText(reg.scope || access.scope)),
      kv("连接状态", humanStatus(conn.state || status)),
      kv("最后心跳", conn.last_heartbeat_ms ? fmtTime(conn.last_heartbeat_ms) : "—"),
      kv("信用授予 / 已用", (conn.credit_granted_total !== undefined ? conn.credit_granted_total : "—") + " / " + (conn.credit_consumed_total !== undefined ? conn.credit_consumed_total : "—")),
      kv("接入白名单", access.whitelisted ? "已授权" : "未授权")
    ),
    warnings.length ? e("div", { class: "alert warn mt8" }, warnings[0]) : null,
    rejected > 0 ? e("div", { class: "meta-line mt8" }, "最近拒绝 " + humanStatus(access.last_reject_decision || "rejected") + " · " + fmtTime(access.last_reject_at_ms) + (access.last_reject_reason ? " · " + rejectReasonText(access.last_reject_reason) : "")) : null
  );

  const toolsCard = card("工具契约（" + tools.length + "）", null,
    tools.length ? e("div", { class: "tool-list" }, tools.map((t) => e("div", { class: "tool-row" },
      e("div", { class: "tool-main" },
        e("span", { class: "tool-name" }, t.name || "—"),
        e("span", { class: "tool-desc-inline" }, t.description ? shortText(humanText(t.description), 64) : "")
      ),
      e("div", { class: "row wrap" },
        sideEffectBadge(t.side_effect),
        chip(sensText(t.sensitivity || "S3"), "outline", "sm")
      )
    ))) : emptyBox("未注册工具")
  );

  const skillsCard = card("Skill 清单（" + skills.length + "）", null,
    skills.length ? e("div", { class: "stack-sm" }, skills.map((sk) => e("div", { class: "skill-row" },
      e("div", { class: "row wrap" },
        e("span", { class: "tool-name" }, (sk.skill_id || "skill") + "@" + (sk.version || "—")),
        chip(sensText(sk.sensitivity || "—"), "outline", "sm"),
        sk.bound_mcp_server ? chip("MCP " + sk.bound_mcp_server, "outline", "sm") : null
      ),
      e("div", { class: "tool-desc-inline" }, sk.purpose || sk.name || "—"),
      idBox("技术标识", [["permissions", (sk.permissions || []).join(", ")], ["bound_tools", (sk.bound_tools || []).join(", ")], ["digest", sk.digest], ["历史版本", (sk.history_versions || []).join(", ")]])
    ))) : emptyBox("未注册 Skill")
  );

  const activityCard = card("最近活动", null,
    tpAudits.length ? simpleTable(["时间", "动作", "操作者"], tpAudits.map((r) => [
      e("span", { class: "tiny mono" }, fmtWhen(r.timestamp_ms)),
      e("span", { class: "tiny" }, auditPhrase(r)),
      e("span", { class: "tiny" }, (r.principal && r.principal.user_id) || r.requester_id || "—")
    ]), "暂无活动", { compact: true }) : emptyBox("暂无活动")
  );

  const relatedCard = card("关联任务（" + relatedTasks.length + "）", null,
    relatedTasks.length ? simpleTable(["状态", "意图", ""], relatedTasks.slice(0, 6).map((t) => [
      statusBadge(t.status),
      e("span", { class: "tiny break" }, shortText(humanText(t.intent_summary || "—"), 52)),
      routeButton("时间线", "timeline", t.task_id, { sm: true })
    ]), "暂无关联任务", { compact: true }) : emptyBox("暂无关联任务")
  );

  const actions = [];
  if (readOnly()) {
    actions.push(e("div", { class: "note" }, "只读视图"));
  } else {
    actions.push(e("div", { class: "tp-action" },
      e("span", { class: "t" }, "急停该星锚"),
      e("button", {
        type: "button", class: "btn sm danger", disabled: !canEstop("touchpoint"),
        ...actionAttrs("open-estop-touchpoint", { target: id })
      }, "急停该星锚")
    ));
    if (takeover) {
      actions.push(e("div", { class: "tp-action" },
        e("span", { class: "t" }, "已接管 · " + (takeover.actor || "—")),
        canTakeover() ? actionButton("交还控制权", "release-takeover", { scope: "touchpoint", target: id }, { sm: true, cls: "primary" }) : chip("无接管角色", "outline", "sm")
      ));
    } else {
      actions.push(e("div", { class: "tp-action" },
        e("span", { class: "t" }, "接管星锚"),
        e("div", { class: "row wrap" },
          e("input", {
            class: "input sm", type: "text", placeholder: "接管原因", value: state.tpTakeoverReason[id] || "",
            disabled: !canTakeover(), onInput: (ev) => { state.tpTakeoverReason[id] = ev.target.value; }
          }),
          actionButton("接管", "takeover-touchpoint", { target: id }, { sm: true, disabled: !canTakeover() || Boolean(state.busy["tk-tp:" + id]) })
        )
      ));
    }
    if (state.tpError[id]) actions.push(e("div", { class: "alert error" }, state.tpError[id]));
  }

  const techRows = [
    ["connection_id", reg.connection_id || conn.connection_id],
    ["cert_identity", conn.cert_identity],
    ["cert_serial", conn.cert_serial],
    ["acked_command_seq", conn.acked_command_seq !== undefined ? String(conn.acked_command_seq) : ""],
    ["manifest", manifest],
    ["registered_at", reg.registered_at_ms ? fmtTime(reg.registered_at_ms) : ""],
    ["rejected_count", String(rejected)],
    ["last_reject_reason", access.last_reject_reason || ""]
  ];
  const techBox = idBox("技术标识", techRows);

  const side = e("div", { class: "timeline-side" },
    card("可执行动作", null, e("div", { class: "tp-actions" }, ...actions)),
    techBox ? e("div", { class: "card side-panel tech-card" }, techBox) : null
  );

  return e("div", null,
    e("div", { class: "facts" }, ...facts),
    e("div", { class: "timeline-layout" },
      e("div", { class: "stack" }, connCard, toolsCard, skillsCard, activityCard, relatedCard),
      side
    )
  );
}

