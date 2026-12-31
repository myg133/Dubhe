import { chip } from "../../components/Badges.js";
import { actionButton, card, routeButton, simpleTable } from "../../components/Primitives.js";
import { bridgeCatalogText, bridgeInviteStatusText, bridgeJoinStatusText, bridgeJoinStatusTone, bridgeOriginText, countdown, fmtClock, fmtWhen, shortHash, shortText } from "../../lib/format.js";
import { keyRotationDecisionText, keyRotationStatusText, keyRotationStatusTone } from "../../lib/grantsFormat.js";
import { e } from "../../lib/html.js";
import { bridgeAdminData, bridgeIdentityView, bridgePeerStateText, bridgePeersAdmin, bridgeStateTone } from "../../state/selectors.js";
import { canApprover, canOps, readOnly } from "../../state/session.js";
import { state } from "../../state/store.js";
import { renderCapabilityGrants } from "./CapabilityGrantsView.js";

export function renderBridgePage(m) {
  const ba = bridgeAdminData();
  const idn = bridgeIdentityView();
  const peers = bridgePeersAdmin();
  const requests = ba.requests || [];
  const pendingReqs = requests.filter((r) => r.status === "pending");
  const invitations = ba.invitations || [];
  const joins = ba.joins || [];
  const connected = Number(ba.connected_peers !== undefined ? ba.connected_peers : peers.filter((p) => p.connected).length);
  const quarantined = (ba.quarantined_peers || []).length;
  const opsOk = canOps();
  const fedOn = Boolean(ba.federation && ba.federation.enabled);
  const tab = fedOn && state.bridgeUi && state.bridgeUi.tab === "grants" ? "grants" : "peers";
  const tabBar = fedOn && !readOnly() ? e("div", { class: "bridge-tabs", id: "bridge-tabs" },
    actionButton("对端总览", "bridge-tab", { tab: "peers" }, { cls: tab === "peers" ? "primary" : "", sm: true }),
    actionButton("能力授权", "bridge-tab", { tab: "grants" }, { cls: tab === "grants" ? "primary" : "", sm: true })
  ) : null;
  if (tab === "grants") {
    return e("div", { class: "stack" }, tabBar, renderCapabilityGrants(ba));
  }
  const hero = e("div", { class: "bridge-hero" },
    e("div", { class: "bridge-id-block" },
      e("div", { class: "bridge-eyebrow" }, "本端桥身份"),
      e("div", { class: "bridge-id mono", id: "bridge-id" }, idn ? (idn.bridge_id || "—") : "未启用星桥"),
      e("div", { class: "bridge-core" }, idn ? "星核 " + (idn.core_id || "—") : "本核未启用星桥"),
      e("div", { class: "bridge-stats" },
        e("span", null, "对端 ", e("b", null, connected + "/" + peers.length), " 已连接"),
        e("span", null, "待审批 ", e("b", null, String(pendingReqs.length))),
        e("span", null, "隔离 ", e("b", null, String(quarantined)))
      )
    ),
    e("div", { class: "bridge-fp" },
      e("div", { class: "field-label-sm" }, "公钥指纹"),
      e("code", { id: "bridge-own-fp", class: "mono" }, idn ? (idn.fingerprint || "—") : "—"),
      e("div", { class: "row wrap" },
        idn ? actionButton("复制指纹", "bridge-copy-fp", { fp: idn.fingerprint || "" }, { sm: true }) : null,
        idn ? actionButton("复制公钥", "bridge-copy-fp", { fp: idn.public_key || "" }, { sm: true }) : null
      )
    ),
    e("div", { class: "bridge-actions" },
      opsOk ? actionButton("生成邀请码", "bridge-invite-open", null, { cls: "primary", sm: true }) : null,
      opsOk ? actionButton("邀请建桥", "bridge-join-open", null, { cls: "primary", sm: true }) : null,
      opsOk ? actionButton("手动互 pin", "bridge-manual-open", null, { sm: true, title: "高级：手动互 pin" }) : null,
      !opsOk && !readOnly() ? e("span", { class: "tiny muted" }, "仅 ops 角色可生成邀请码、发起建桥或修改配置（服务端 403）") : null,
      readOnly() ? e("span", { class: "tiny muted" }, "只读视图") : null
    )
  );
  const peerRows = peers.map((p) => {
    const pid = p.peer_id || "";
    const statsText = "收 " + String(p.inbox_count || 0) + " / 送 " + String(p.events_acked || 0);
    const delegText = "出 " + String(p.delegations_out || 0) + " / 入 " + String(p.delegations_in || 0);
    const blockText = "敏感度 " + String(p.events_blocked_sensitivity || 0) + " · 部门 " + String(p.events_blocked_dept || 0) + " · 重复 " + String(p.inbox_duplicates || 0);
    const ops = [];
    if (opsOk) {
      ops.push(actionButton("编辑", "bridge-edit-open", { peerId: pid }, { sm: true }));
      if (p.quarantined) ops.push(actionButton("解除隔离", "bridge-quarantine-open", { peerId: pid, mode: "unquarantine" }, { sm: true }));
      else ops.push(actionButton("隔离", "bridge-quarantine-open", { peerId: pid, mode: "quarantine" }, { cls: "danger", sm: true }));
      if (p.enabled === false) ops.push(actionButton("启用", "bridge-toggle-open", { peerId: pid, enable: "1" }, { sm: true }));
      else ops.push(actionButton("停用", "bridge-toggle-open", { peerId: pid, enable: "0" }, { sm: true }));
      ops.push(actionButton("删除", "bridge-delete-open", { peerId: pid }, { cls: "danger", sm: true }));
    }
    return [
      e("div", null, e("div", { class: "mono tiny" }, pid), e("div", { class: "tiny muted" }, "核心 " + (p.core_id || "—") + " · " + bridgeOriginText(p.origin))),
      e("div", { class: "row wrap" }, chip(bridgePeerStateText(p), bridgeStateTone(p), "sm"), p.last_error ? e("span", { class: "tiny muted" }, shortText(p.last_error, 24)) : null),
      e("div", null, e("div", { class: "tiny break" }, p.endpoint || "—"), e("div", { class: "tiny muted" }, "指纹 " + shortHash(p.public_key_fingerprint || "—"))),
      e("div", null, e("div", { class: "tiny" }, "部门 " + ((p.allowed_depts || []).join("、") || "—") + " · " + (p.max_sensitivity || "—")), e("div", { class: "tiny muted" }, p.note ? "备注 " + shortText(p.note, 24) : "—")),
      e("div", null, e("div", { class: "tiny break" }, bridgeCatalogText(p)), e("div", { class: "tiny muted" }, "最近心跳 " + (p.last_heartbeat_ms ? fmtClock(p.last_heartbeat_ms) : "—"))),
      e("div", null, e("div", { class: "tiny" }, "事件 " + statsText), e("div", { class: "tiny muted" }, "委托 " + delegText + " · " + blockText)),
      e("div", { class: "row wrap" }, ...ops)
    ];
  });
  const peersCard = card("星桥对端", chip("已连接 " + connected + "/" + peers.length, "outline", "sm"),
    simpleTable(["对端桥 ID", "状态", "对端星门 / 指纹", "范围 / 备注", "目录 / 心跳", "过桥", "操作"], peerRows, ba.enabled ? "暂无对端 · 通过「生成邀请码 + 邀请建桥」添加" : "本核未启用星桥", { compact: true, wrapClass: "bridge-peers-table" })
  );
  const reqRows = pendingReqs.map((r) => [
    e("div", null, e("div", { class: "mono tiny" }, r.origin_core_id || "—"), e("div", { class: "tiny muted" }, "桥 ID " + (r.origin_bridge_id || "—"))),
    e("span", { class: "tiny break" }, r.origin_endpoint || "—"),
    e("span", { class: "mono tiny" }, shortHash(r.origin_fingerprint || "—")),
    e("span", { class: "tiny" }, ((r.allowed_depts || []).join("、") || "—") + " · " + (r.max_sensitivity || "—")),
    e("span", { class: "tiny" }, r.note || "—"),
    e("span", { class: "tiny mono nowrap" }, fmtWhen(r.created_at_ms)),
    e("div", { class: "row wrap" }, routeButton("去决策简报", "todo", "bridgejoin:" + r.request_id, { sm: true }))
  ]);
  const reqCard = pendingReqs.length ? card("待审批建桥申请", chip(String(pendingReqs.length), "warn", "sm"),
    simpleTable(["发起核", "对端星门 URL", "公钥指纹", "请求范围", "备注", "时间", "处理"], reqRows, "暂无待审批建桥申请", { compact: true })
  ) : null;
  const joinRows = joins.map((j) => [
    e("div", null, e("div", { class: "tiny break" }, j.endpoint || "—"), e("div", { class: "mono tiny muted" }, shortHash(j.request_id || "—"))),
    e("div", { class: "row wrap" }, chip(bridgeJoinStatusText(j.status), bridgeJoinStatusTone(j.status), "sm"), j.peer_id ? e("span", { class: "mono tiny" }, j.peer_id + " → " + (j.core_id || "")) : null),
    e("span", { class: "tiny break" }, j.reason || j.last_error || "—"),
    e("span", { class: "tiny mono nowrap" }, fmtWhen(j.created_at_ms))
  ]);
  const joinCard = joins.length ? card("邀请建桥进度", chip(String(joins.length), "outline", "sm"),
    simpleTable(["对端星门 URL / 请求", "状态", "原因 / 最近错误", "发起时间"], joinRows, "暂无建桥请求", { compact: true })
  ) : null;
  const inviteRows = invitations.map((i) => [
    e("span", { class: "mono tiny" }, (i.invite_id || "—").slice(0, 16) + "…"),
    e("span", null, chip(bridgeInviteStatusText(i.status), i.status === "used" ? "ok" : (i.status === "rejected" || i.status === "expired" ? "danger" : "outline"), "sm")),
    e("span", { class: "tiny mono nowrap" }, i.expires_at_ms ? countdown(i.expires_at_ms) : "—"),
    e("span", { class: "tiny" }, i.created_by || "—"),
    e("span", { class: "tiny mono" }, i.peer_id || "—")
  ]);
  const inviteCard = invitations.length ? card("邀请码", chip("一次性", "outline", "sm"),
    simpleTable(["邀请码 ID", "状态", "剩余有效期", "生成人", "对应对端"], inviteRows, "暂无邀请码", { compact: true })
  ) : null;
  const kr = ba.key_rotation || {};
  const pendingRotation = kr.pending || null;
  const rotationHistory = Array.isArray(kr.history) ? kr.history : [];
  const approverOk = !readOnly() && canApprover();
  const subject = (state.identity && state.identity.subject) || "";
  const canDecideRotation = approverOk && pendingRotation && pendingRotation.requested_by !== subject;
  const rotationRows = rotationHistory.slice(0, 5).map((r) => [
    e("div", null, e("div", { class: "mono tiny" }, r.rotation_id || "—"), e("div", { class: "tiny muted" }, fmtWhen(r.requested_at_ms))),
    chip(keyRotationStatusText(r.status), keyRotationStatusTone(r.status), "sm"),
    e("div", null, e("div", { class: "tiny mono" }, shortHash(r.old_fingerprint || "—") + " → " + shortHash(r.new_fingerprint || "—")), e("div", { class: "tiny muted" }, "新指纹 " + (r.new_fingerprint || "—"))),
    e("div", null, e("div", { class: "tiny" }, "申请人 " + (r.requested_by || "—")), e("div", { class: "tiny muted" }, (r.decided_by ? "审批人 " + r.decided_by + (r.approvals && r.approvals.length ? " · " + keyRotationDecisionText(r.approvals[r.approvals.length - 1].decision) : "") : "待审批")), e("div", { class: "tiny muted" }, r.comment ? "意见 " + r.comment : "")),
    e("span", { class: "tiny break" }, r.reason || "—")
  ]);
  const pendingNode = pendingRotation ? e("div", { class: "alert warn" },
    e("div", { class: "row wrap" },
      e("b", null, "待审批轮换申请 " + (pendingRotation.rotation_id || "")),
      chip(keyRotationStatusText(pendingRotation.status), keyRotationStatusTone(pendingRotation.status), "sm"),
      e("span", { class: "tiny muted" }, "申请人 " + (pendingRotation.requested_by || "—") + " · " + fmtWhen(pendingRotation.requested_at_ms))
    ),
    e("div", { class: "tiny mt6" }, "原因：" + (pendingRotation.reason || "—")),
    e("div", { class: "tiny muted mt6" }, "批准后立即生成新桥身份密钥并替换本机密钥文件（旧密钥保留备份）；对端需更新本核公钥，旧能力卡/旧令牌验签失败（未通过即拒绝）。"),
    e("div", { class: "row wrap mt8" },
      canDecideRotation ? actionButton("批准并轮换", "bridge-key-rotate-decision-open", { rotationId: pendingRotation.rotation_id, decision: "approve" }, { cls: "primary", sm: true }) : null,
      canDecideRotation ? actionButton("拒绝", "bridge-key-rotate-decision-open", { rotationId: pendingRotation.rotation_id, decision: "reject" }, { cls: "danger", sm: true }) : null,
      !canDecideRotation && approverOk ? e("span", { class: "tiny muted" }, "申请人不能自行批准（审批人分离，服务端强制）") : null,
      !approverOk ? e("span", { class: "tiny muted" }, "仅非申请人审批人可批准或拒绝") : null
    )
  ) : null;
  const keyRotationCard = card("桥身份密钥轮换", chip(pendingRotation ? "待审批" : "无待审批", pendingRotation ? "warn" : "outline", "sm"),
    e("div", { class: "tiny muted" }, "桥身份密钥用于桥令牌、能力卡/细清单与跨核委派信封签名。轮换走治理关口：ops 申请 + 非申请人审批人批准 + 强确认 + 结构化审计；不提供脚本导出或绕过审批的入口。"),
    e("div", { class: "row wrap mt8" },
      e("span", { class: "tiny muted" }, "当前桥身份指纹"), e("code", { class: "mono tiny" }, idn ? (idn.fingerprint || "—") : "—"),
      !pendingRotation && opsOk ? actionButton("申请桥身份密钥轮换", "bridge-key-rotate-open", null, { id: "bridge-key-rotate-open-btn", cls: "primary", sm: true }) : null
    ),
    pendingNode ? e("div", { class: "mt8" }, pendingNode) : null,
    e("div", { class: "mt8" }, simpleTable(["轮换申请", "状态", "指纹变化", "申请 / 审批", "原因"], rotationRows, "暂无密钥轮换记录", { compact: true }))
  );
  const main = [tabBar, hero, keyRotationCard, peersCard, reqCard, joinCard, inviteCard].filter(Boolean);
  return e("div", { class: "stack" }, ...main);
}

