import { chip } from "../../components/Badges.js";
import { actionButton, card, emptyBox, simpleTable } from "../../components/Primitives.js";
import { fmtWhen, shortHash } from "../../lib/format.js";
import {
  capabilityCardErrorText, capabilityTokenText, federationModeText, fmtGrantMs,
  grantApprovalText, grantEffectiveText, grantExpiryText, grantStateText, grantStateTone,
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

function statusBar(selected) {
  const cs = (selected && selected.capability_card) || {};
  const mode = selected ? selected.federation_mode : "";
  const verifiedText = cs.last_sync_ms ? (cs.verified ? "验签通过" : capabilityCardErrorText(cs.error)) : "尚未同步";
  const expiredNow = cs.expires_at_ms ? Number(cs.expires_at_ms) <= Date.now() : false;
  const cardText = cs.version ? ("版本 " + cs.version + " · 摘要 " + shortHash(cs.digest || "—")) : "暂无能力卡";
  const caps = (selected && Array.isArray(selected.peer_capabilities) ? selected.peer_capabilities : []).map(capabilityTokenText).filter(Boolean);
  const localText = cs.local_version ? ("本端已签发版本 " + cs.local_version + " · 摘要 " + shortHash(cs.local_digest || "—")) : "本端尚未签发能力卡";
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
      e("span", { class: "tiny muted" }, localText)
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
  const mode = selected ? selected.federation_mode : "";
  const gstate = state.bridgeGrants || { items: [], loaded: false, error: "" };
  const items = peerId ? (gstate.items || []).filter((g) => g.peer_id === peerId) : [];
  if (!peers.length) {
    return card("能力授权", null, emptyBox("暂无星桥对端 · 先在对端总览完成邀请-审批建桥"));
  }
  const peerButtons = peers.map((p) => {
    const pid = p.peer_id || "";
    return actionButton((pid || "—") + (p.connected ? " · 已连接" : " · 未连接"), "bridge-grant-peer", { peerId: pid }, { sm: true, cls: pid === peerId ? "primary" : "" });
  });
  const toolbar = e("div", { class: "row wrap mt8" },
    ...peerButtons,
    canRequest ? actionButton("申请出站暴露", "bridge-grant-create-open", { peerId: peerId, direction: "outbound_expose" }, { cls: "primary", sm: true }) : null,
    canRequest ? actionButton("申请入站使用", "bridge-grant-create-open", { peerId: peerId, direction: "inbound_use" }, { cls: "primary", sm: true }) : null,
    canRequest && mode === "legacy" ? actionButton("从既有白名单导入", "bridge-grant-import-open", { peerId: peerId }, { sm: true }) : null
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
  return e("div", { class: "stack" },
    statusBar(selected),
    hint,
    toolbar,
    dataHint,
    err,
    e("div", { class: "bridge-grant-grid" }, outCard, inCard)
  );
}
