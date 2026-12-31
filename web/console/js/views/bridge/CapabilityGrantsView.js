import { chip } from "../../components/Badges.js";
import { actionButton, card, emptyBox, simpleTable } from "../../components/Primitives.js";
import { toggleGrantSelect, grantSelKey, selectedGrantItems } from "../../actions/grants.js";
import { fmtWhen, shortHash } from "../../lib/format.js";
import {
  capabilityCardErrorText, capabilityTokenText, cardDiffFieldText, cardRenewalText, cardRenewalTone,
  federationModeText, fmtGrantMs, grantApprovalText, grantDirectionText, grantEffectiveText, grantExpiryText,
  grantStateText, grantStateTone, sideEffectText,
} from "../../lib/grantsFormat.js";
import { e } from "../../lib/html.js";
import { bridgePeersAdmin } from "../../state/selectors.js";
import { canApprover, canOps, hasRole, readOnly } from "../../state/session.js";
import { state } from "../../state/store.js";

function grantActionButtons(g, peerId) {
  const canManage = !readOnly() && (canOps() || canApprover() || hasRole("domain_owner"));
  const canDecide = !readOnly() && canApprover();
  const buttons = [];
  if (g.state === "pending_approval" && canDecide) {
    buttons.push(actionButton("批准", "bridge-grant-decision-open", { peerId: peerId, grantId: g.grant_id, decision: "approve", dir: g.direction }, { cls: "primary", sm: true }));
    buttons.push(actionButton("拒绝", "bridge-grant-decision-open", { peerId: peerId, grantId: g.grant_id, decision: "reject", dir: g.direction }, { cls: "danger", sm: true }));
  }
  if (g.state === "active" && canManage) {
    buttons.push(actionButton("暂停", "bridge-grant-state-open", { peerId: peerId, grantId: g.grant_id, op: "suspend", dir: g.direction }, { sm: true }));
    buttons.push(actionButton("吊销", "bridge-grant-state-open", { peerId: peerId, grantId: g.grant_id, op: "revoke", dir: g.direction }, { cls: "danger", sm: true }));
  }
  if (g.state === "suspended" && canManage) {
    buttons.push(actionButton("恢复", "bridge-grant-state-open", { peerId: peerId, grantId: g.grant_id, op: "resume", dir: g.direction }, { sm: true }));
    buttons.push(actionButton("吊销", "bridge-grant-state-open", { peerId: peerId, grantId: g.grant_id, op: "revoke", dir: g.direction }, { cls: "danger", sm: true }));
  }
  if (!buttons.length) return e("span", { class: "tiny muted" }, "—");
  return e("div", { class: "row wrap" }, ...buttons);
}

function grantApprovalCell(g) {
  const parts = [];
  parts.push(e("div", { class: "tiny" }, "申请人 " + (g.requested_by || "—")));
  const approvals = Array.isArray(g.approvals) ? g.approvals : [];
  for (const a of approvals.slice(-2)) {
    parts.push(e("div", { class: "tiny muted" }, (a.subject || "—") + " · " + grantApprovalText(a.decision) + (a.decided_at_ms ? " · " + fmtWhen(a.decided_at_ms) : "")));
    if (a.comment) parts.push(e("div", { class: "tiny muted" }, "意见 " + a.comment));
  }
  if (g.revoke_reason) parts.push(e("div", { class: "tiny muted" }, "理由 " + g.revoke_reason));
  return e("div", null, ...parts);
}

function grantTable(items, direction, peerId, emptyText) {
  const rows = items.filter((g) => g.direction === direction).sort((a, b) => {
    const da = String(a.domain || "");
    const db = String(b.domain || "");
    if (da !== db) return da < db ? -1 : 1;
    return String(a.skill_id || "") < String(b.skill_id || "") ? -1 : 1;
  }).map((g) => [
    e("span", { class: "tiny mono" }, g.domain || "default"),
    e("div", null, e("div", { class: "mono tiny" }, g.skill_id || "—"), g.manifest_digest ? e("div", { class: "tiny muted" }, "清单摘要 " + shortHash(g.manifest_digest)) : null),
    e("span", { class: "tiny mono" }, g.version_constraint || "—"),
    e("span", { class: "tiny" }, g.max_sensitivity || "—"),
    chip(grantStateText(g.state), grantStateTone(g.state), "sm"),
    e("div", null, e("div", { class: "tiny" }, "生效 " + grantEffectiveText(g)), e("div", { class: "tiny muted" }, grantExpiryText(g))),
    grantApprovalCell(g),
    grantActionButtons(g, peerId)
  ]);
  return simpleTable(["域", "能力", "版本约束", "敏感度", "状态", "生效 / 失效", "申请与审批", "操作"], rows, emptyText, { compact: true });
}

function durationText(ms) {
  const n = Number(ms || 0);
  if (n <= 0) return "已过期";
  const total = Math.floor(n / 1000);
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  if (h > 0) return h + " 小时 " + m + " 分";
  if (m > 0) return m + " 分";
  return total + " 秒";
}

function policyValueText(field, value) {
  const v = String(value === null || value === undefined ? "" : value);
  if (field === "allow_subdelegation") return v === "true" ? "允许" : "不允许";
  if (field === "approval_model") return v === "local-governance" ? "本地治理关口" : v;
  if (field === "allowed_depts") return v ? v.split(",").join("、") : "—";
  return v || "—";
}

function cardDiffView(cs, peerId) {
  const diff = cs && cs.diff;
  if (!diff) return null;
  const entryLine = (ent, cls) => e("div", { class: "card-diff-row " + cls },
    e("span", { class: "mono tiny" }, ent.skill_id || "—"),
    chip("版本 " + ((ent.versions || []).join("、") || "—"), "outline", "sm"),
    e("span", { class: "tiny" }, sideEffectText(ent.side_effect) + " · 敏感度 " + (ent.sensitivity || "—")),
    e("span", { class: "tiny muted mono" }, "清单摘要 " + shortHash(ent.manifest_digest || "—"))
  );
  const children = [];
  if (diff.renewal_only) {
    children.push(e("div", { class: "alert info" }, "仅续签新版本：能力条目与联邦策略无变化（版本链由旧摘要延续）。"));
  } else {
    if ((diff.added || []).length) children.push(e("div", { class: "card-diff-group" }, e("div", { class: "section-k" }, "新增能力"), ...diff.added.map((x) => entryLine(x, "added"))));
    if ((diff.removed || []).length) children.push(e("div", { class: "card-diff-group" }, e("div", { class: "section-k" }, "移除能力"), ...diff.removed.map((x) => entryLine(x, "removed"))));
    if ((diff.changed || []).length) children.push(e("div", { class: "card-diff-group" }, e("div", { class: "section-k" }, "变更能力"),
      ...diff.changed.map((c) => e("div", { class: "card-diff-row changed" },
        e("span", { class: "mono tiny" }, c.skill_id || "—"),
        e("span", { class: "tiny" }, (c.fields || []).map(cardDiffFieldText).join("、")),
        e("span", { class: "tiny muted mono" }, shortHash((c.before && c.before.manifest_digest) || "—") + " → " + shortHash((c.after && c.after.manifest_digest) || "—"))
      ))
    ));
    if ((diff.policy_changes || []).length) children.push(e("div", { class: "card-diff-group" }, e("div", { class: "section-k" }, "联邦策略变更"),
      ...diff.policy_changes.map((p) => e("div", { class: "card-diff-row changed" },
        e("span", { class: "tiny" }, cardDiffFieldText(p.field)),
        e("span", { class: "tiny mono" }, policyValueText(p.field, p.before) + " → " + policyValueText(p.field, p.after))
      ))
    ));
  }
  return card("星核级能力卡版本差异", chip("版本 " + diff.from_version + " → " + diff.to_version + " · " + fmtWhen(diff.changed_at_ms), "warn", "sm"),
    ...children,
    e("div", { class: "row wrap mt8" },
      e("span", { class: "tiny muted mono" }, "旧摘要 " + shortHash(diff.from_digest || "—") + " → 新摘要 " + shortHash(diff.to_digest || "—")),
      actionButton("刷新对端能力卡", "bridge-card-refresh-open", { peerId: peerId }, { sm: true })
    )
  );
}

function cardAlertNodes(selected) {
  if (!selected) return [];
  const cs = selected.capability_card || {};
  const renewal = cs.renewal || {};
  const localRenewal = cs.local_renewal || {};
  const nodes = [];
  if (cs.last_sync_ms && !cs.verified) {
    nodes.push(e("div", { class: "alert error" }, "对端能力卡校验未通过：" + capabilityCardErrorText(cs.error || "对端能力卡不可用") + "；新委派将被拒绝（未通过即拒绝）。"));
  }
  if (renewal.state === "due_soon") {
    nodes.push(e("div", { class: "alert warn" }, "对端能力卡临近到期（剩余 " + durationText(renewal.remaining_ms) + "），需要续签；过期后新委派会被拒绝（未通过即拒绝）。可刷新对端能力卡或等待对端续签。"));
  } else if (renewal.state === "expired") {
    nodes.push(e("div", { class: "alert error" }, "对端能力卡已过期：新委派会被拒绝；等待对端续签后由心跳或刷新重新拉取。"));
  }
  if (localRenewal.state === "due_soon") {
    nodes.push(e("div", { class: "alert warn" }, "本端签发给该对端的能力卡临近到期（剩余 " + durationText(localRenewal.remaining_ms) + "），需要续签；请及时续签新版本以延续版本链。"));
  } else if (localRenewal.state === "expired") {
    nodes.push(e("div", { class: "alert error" }, "本端签发给该对端的能力卡已过期；请立即续签或等待对端拉取时自动签发新版本。"));
  }
  return nodes;
}

function aggregateCard(allItems, gstate) {
  if (!gstate.loaded || gstate.error) return null;
  const items = Array.isArray(allItems) ? allItems : [];
  const counts = { active: 0, pending_approval: 0, suspended: 0, revoked: 0, rejected: 0, expired: 0 };
  const byPeerDir = {};
  for (const g of items) {
    if (counts[g.state] !== undefined) counts[g.state] += 1;
    const pk = String(g.peer_id || "") + "|" + String(g.direction || "");
    if (!byPeerDir[pk]) byPeerDir[pk] = { peer_id: g.peer_id || "—", direction: g.direction || "", domains: {}, total: 0, active: 0, pending: 0 };
    const row = byPeerDir[pk];
    row.total += 1;
    if (g.state === "active") row.active += 1;
    if (g.state === "pending_approval") row.pending += 1;
    const dk = String(g.domain || "default");
    row.domains[dk] = (row.domains[dk] || 0) + 1;
  }
  const rows = Object.values(byPeerDir).sort((a, b) => (a.peer_id + a.direction < b.peer_id + b.direction ? -1 : 1)).map((r) => [
    e("span", { class: "mono tiny" }, r.peer_id),
    e("span", { class: "tiny" }, grantDirectionText(r.direction)),
    e("span", { class: "tiny break" }, Object.keys(r.domains).sort().map((d) => d + "：" + r.domains[d] + " 项").join(" · ") || "—"),
    e("span", { class: "tiny mono" }, String(r.total)),
    e("span", { class: "tiny" }, "生效 " + r.active + " · 待审批 " + r.pending)
  ]);
  const pending = items.filter((g) => g.state === "pending_approval").sort((a, b) => {
    if (String(a.peer_id) !== String(b.peer_id)) return String(a.peer_id) < String(b.peer_id) ? -1 : 1;
    if (String(a.domain) !== String(b.domain)) return String(a.domain) < String(b.domain) ? -1 : 1;
    return String(a.skill_id) < String(b.skill_id) ? -1 : 1;
  });
  const u = state.bridgeUi;
  const canDecide = !readOnly() && canApprover();
  const selectedCount = selectedGrantItems().length;
  const pendingRows = pending.map((g) => {
    const k = grantSelKey(g.peer_id, g.grant_id);
    return [
      canDecide ? e("input", {
        type: "checkbox", id: "grant-select-" + (g.grant_id || ""), checked: Boolean(u.batchSelect && u.batchSelect[k]),
        onChange: () => { toggleGrantSelect(g.peer_id, g.grant_id); }
      }) : e("span", { class: "tiny muted" }, "—"),
      e("span", { class: "mono tiny" }, g.peer_id || "—"),
      e("span", { class: "tiny" }, grantDirectionText(g.direction)),
      e("span", { class: "mono tiny" }, (g.domain || "default") + " / " + (g.skill_id || "—")),
      e("span", { class: "tiny mono" }, g.version_constraint || "—"),
      e("span", { class: "tiny" }, g.max_sensitivity || "—"),
      e("span", { class: "tiny" }, g.requested_by || "—")
    ];
  });
  const pendingBlock = e("div", { class: "mt10" },
    e("div", { class: "section-k" }, "跨对端待审批授权（" + pending.length + "）"),
    e("div", { class: "tiny muted mb6" }, "此处按对端聚合展示全部待审批授权；审批时逐条显式勾选，不提供一键全开；每条批准后独立生效、可单独吊销。"),
    simpleTable(["选", "对端", "方向", "能力", "版本约束", "敏感度", "申请人"], pendingRows, "暂无待审批授权", { compact: true }),
    canDecide ? e("div", { class: "row wrap mt8" },
      chip("已勾选 " + selectedCount + " 条", selectedCount ? "info" : "outline", "sm"),
      actionButton("批量批准所选", "bridge-grant-batch-decision-open", { decision: "approve" }, { id: "grant-batch-approve-btn", cls: "primary", sm: true, disabled: selectedCount === 0 }),
      actionButton("批量拒绝所选", "bridge-grant-batch-decision-open", { decision: "reject" }, { id: "grant-batch-reject-btn", cls: "danger", sm: true, disabled: selectedCount === 0 })
    ) : e("div", { class: "tiny muted mt6" }, "仅审批人可执行批量审批（申请人与审批人分离）")
  );
  return card("跨核能力授权聚合", chip("全部 " + items.length + " 条 · 逐能力可吊销", "outline", "sm"),
    e("div", { class: "row wrap mb8" },
      chip("生效 " + counts.active, "ok", "sm"),
      chip("待审批 " + counts.pending_approval, "warn", "sm"),
      chip("已暂停 " + counts.suspended, "warn", "sm"),
      chip("已吊销 " + counts.revoked, "danger", "sm"),
      chip("已拒绝 " + counts.rejected, "danger", "sm"),
      chip("已过期 " + counts.expired, "danger", "sm")
    ),
    simpleTable(["对端", "方向", "域分布", "能力数", "状态概览"], rows, "暂无授权记录", { compact: true }),
    pendingBlock
  );
}

function statusBar(selected) {
  const cs = (selected && selected.capability_card) || {};
  const mode = selected ? selected.federation_mode : "";
  const verifiedText = cs.last_sync_ms ? (cs.verified ? "验签通过" : capabilityCardErrorText(cs.error)) : "尚未同步";
  const expiredNow = cs.expires_at_ms ? Number(cs.expires_at_ms) <= Date.now() : false;
  const cardText = cs.version ? ("版本 " + cs.version + " · 摘要 " + shortHash(cs.digest || "—")) : "暂无能力卡";
  const caps = (selected && Array.isArray(selected.peer_capabilities) ? selected.peer_capabilities : []).map(capabilityTokenText).filter(Boolean);
  const localText = cs.local_version ? ("本端已签发版本 " + cs.local_version + " · 摘要 " + shortHash(cs.local_digest || "—")) : "本端尚未签发能力卡";
  const renewal = cs.renewal || {};
  const localRenewal = cs.local_renewal || {};
  return e("div", { class: "card bridge-grant-status", id: "bridge-grant-status" },
    e("div", { class: "row wrap" },
      e("span", { class: "tiny muted" }, "本端模式"), chip(federationModeText(mode), mode === "grants" ? "ok" : "warn", "sm"),
      e("span", { class: "tiny muted" }, "对端能力卡"), e("span", { class: "tiny mono" }, cardText),
      e("span", { class: "tiny muted" }, "校验"), chip(verifiedText, cs.verified ? "ok" : (cs.last_sync_ms ? "danger" : "outline"), "sm"),
      e("span", { class: "tiny muted" }, "有效期"), chip(expiredNow ? "已过期" : (cs.expires_at_ms ? "有效至 " + fmtGrantMs(cs.expires_at_ms) : "—"), expiredNow ? "danger" : "outline", "sm"),
      e("span", { class: "tiny muted" }, "最近同步 " + (cs.last_sync_ms ? fmtWhen(cs.last_sync_ms) : "—"))
    ),
    e("div", { class: "row wrap mt6" },
      e("span", { class: "tiny muted" }, "对端协商能力 " + (caps.length ? caps.join("、") : "未协商到能力披露")),
      e("span", { class: "tiny muted" }, localText),
      e("span", { class: "tiny muted" }, "对端卡续签 "),
      chip(cardRenewalText(renewal.state), cardRenewalTone(renewal.state), "sm"),
      e("span", { class: "tiny muted" }, "本端卡续签 "),
      chip(cardRenewalText(localRenewal.state), cardRenewalTone(localRenewal.state), "sm")
    ),
    mode !== "grants" ? e("div", { class: "tiny muted mt6" }, "当前为仅桥级兼容模式：沿用旧白名单，未启用能力级双向白名单；切换后新委派才强制能力细清单引用。") : null
  );
}

export function renderCapabilityGrants(ba) {
  const peers = bridgePeersAdmin();
  const u = state.bridgeUi;
  const selected = peers.find((p) => p.peer_id === u.peerId) || peers[0] || null;
  const peerId = selected ? selected.peer_id || "" : "";
  const canRequest = !readOnly() && (canOps() || hasRole("domain_owner"));
  const canManage = !readOnly() && (canOps() || canApprover() || hasRole("domain_owner"));
  const mode = selected ? selected.federation_mode : "";
  const gstate = state.bridgeGrants || { items: [], loaded: false, error: "" };
  const allItems = gstate.items || [];
  const items = peerId ? allItems.filter((g) => g.peer_id === peerId) : [];
  if (!peers.length) {
    return card("能力授权", null, emptyBox("暂无星桥对端 · 先在对端总览完成邀请-审批建桥"));
  }
  const peerButtons = peers.map((p) => {
    const pid = p.peer_id || "";
    return actionButton((pid || "—") + (p.connected ? " · 已连接" : " · 未连接"), "bridge-grant-peer", { peerId: pid }, { sm: true, cls: pid === peerId ? "primary" : "" });
  });
  const cs = (selected && selected.capability_card) || {};
  const toolbar = e("div", { class: "row wrap mt8" },
    ...peerButtons,
    canRequest ? actionButton("申请出站暴露", "bridge-grant-create-open", { peerId: peerId, direction: "outbound_expose" }, { cls: "primary", sm: true }) : null,
    canRequest ? actionButton("申请入站使用", "bridge-grant-create-open", { peerId: peerId, direction: "inbound_use" }, { cls: "primary", sm: true }) : null,
    canRequest ? actionButton("批量申请（逐条显式）", "bridge-grant-batch-create-open", { peerId: peerId }, { sm: true }) : null,
    canManage ? actionButton("按需拉取细清单摘要", "bridge-manifest-pull-open", { peerId: peerId }, { sm: true }) : null,
    canRequest && mode === "legacy" ? actionButton("从既有白名单导入", "bridge-grant-import-open", { peerId: peerId }, { sm: true }) : null
  );
  const cardActions = e("div", { class: "row wrap mt8" },
    canManage ? actionButton("刷新对端能力卡", "bridge-card-refresh-open", { peerId: peerId }, { sm: true }) : null,
    canManage ? actionButton("续签本端能力卡", "bridge-card-renew-open", { peerId: peerId }, { sm: true }) : null,
    e("span", { class: "tiny muted" }, "根据对端/本端能力卡有效期与版本变化触发续签告警与差异高亮")
  );
  const hint = readOnly() ? e("div", { class: "tiny muted mt6" }, "只读视图不可查看或管理能力授权（服务端 403）") : null;
  const err = gstate.error ? e("div", { class: "alert error mt8" }, "能力授权加载失败：" + gstate.error) : null;
  const outCard = card("出站暴露（本核允许对端使用）", chip("逐能力精确授权", "outline", "sm"),
    grantTable(items, "outbound_expose", peerId, "暂无出站暴露授权 · 点「申请出站暴露」逐项申请（无通配）")
  );
  const inCard = card("入站使用（本核可使用对端）", chip("逐能力精确授权", "outline", "sm"),
    grantTable(items, "inbound_use", peerId, "暂无入站使用授权 · 点「申请入站使用」逐项申请（无通配）")
  );
  const dataHint = !gstate.loaded && !gstate.error ? e("div", { class: "tiny muted mt6" }, "正在读取能力授权表…") : null;
  const alerts = cardAlertNodes(selected);
  const diffCard = cardDiffView(cs, peerId);
  const agg = aggregateCard(allItems, gstate);
  const alertsCard = alerts.length ? card("能力卡续签告警", chip("需关注", "warn", "sm"), e("div", { class: "stack-sm" }, ...alerts)) : null;
  return e("div", { class: "stack" },
    statusBar(selected),
    hint,
    alertsCard,
    diffCard,
    toolbar,
    cardActions,
    dataHint,
    err,
    agg,
    e("div", { class: "bridge-grant-grid" }, outCard, inCard)
  );
}
