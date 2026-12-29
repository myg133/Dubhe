import { actionButton, card, viewHead } from "../../components/Primitives.js";
import { MANAGE_MAP } from "../../lib/constants.js";
import { e } from "../../lib/html.js";
import { selectedManageId } from "../../state/selectors.js";
import { canOps, readOnly, roles } from "../../state/session.js";
import { renderBridgePage } from "../bridge/BridgeView.js";
import { renderAssetsPage } from "./AssetsPage.js";
import { renderBudgetPage } from "./BudgetPage.js";
import { renderModelPage } from "./ModelPage.js";
import { renderOpsConfigPage } from "./OpsConfigPage.js";
import { renderPolicyPage } from "./PolicyPage.js";
import { renderRolesPage } from "./RolesPage.js";

export function renderManage() {
  const id = selectedManageId();
  const m = MANAGE_MAP[id];
  switch (id) {
    case "policy": return renderPolicyPage(m);
    case "model": return renderModelPage(m);
    case "budget": return renderBudgetPage(m);
    case "roles": return renderRolesPage(m);
    case "assets": return renderAssetsPage(m);
    case "ops-config": return renderOpsConfigPage(m);
    case "bridge": return renderBridgePage(m);
    default: return e("div", null, viewHead("管理与配置", "", []));
  }
}


export function gateSideCard(pageId) {
  const children = [
    e("div", { class: "card-title" }, "eval.Gate"),
    e("div", { class: "card-sub mt6" }, "策略、模型、预算与资产发布须过门禁，仅 platform_ops 可执行。")
  ];
  if (readOnly()) children.push(e("div", { class: "note mt8" }, "只读视图"));
  else if (canOps()) children.push(e("div", { class: "row wrap mt10" }, actionButton("打开 Gate", "open-gate", { gate: pageId }, { cls: "primary", sm: true })));
  else children.push(e("div", { class: "note mt8" }, "仅 ops 可打开"));
  return card("受控入口", null, e("div", { class: "stack-sm" }, ...children));
}


export function manageLayout(mainNodes, sideNodes) {
  return e("div", { class: "timeline-layout" },
    e("div", { class: "stack" }, ...mainNodes),
    e("div", { class: "timeline-side" }, ...sideNodes)
  );
}


export function manageHeader(m, extra) {
  return null;
}

