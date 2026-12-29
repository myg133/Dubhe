import { chip, sideEffectBadge } from "../../components/Badges.js";
import { card, fact, idBox, pillList, simpleTable } from "../../components/Primitives.js";
import { humanText, sensText, shortHash, shortText } from "../../lib/format.js";
import { e } from "../../lib/html.js";
import { state } from "../../state/store.js";
import { gateSideCard, manageHeader, manageLayout } from "./ManageView.js";

export function renderAssetsPage(m) {
  const tps = state.registry.touchpoints || [];
  const skillRows = [];
  const toolRows = [];
  const techRows = [];
  for (const tp of tps) {
    for (const sk of (tp.skills || [])) {
      skillRows.push([
        e("span", { class: "mono tiny nowrap" }, (sk.skill_id || "skill") + "@" + (sk.version || "—")),
        e("span", { class: "mono tiny nowrap" }, tp.touchpoint_id || "—"),
        e("span", { class: "tiny break" }, shortText(sk.purpose || sk.name || "—", 80)),
        pillList(sk.permissions || []),
        chip(sensText(sk.sensitivity), "info", "sm"),
        e("span", { class: "tiny break mono" }, (sk.bound_tools || []).join(", ") || "—")
      ]);
      const extra = [sk.digest ? shortHash(sk.digest) : "", (sk.history_versions || []).length ? "历史 " + (sk.history_versions || []).join(", ") : ""].filter(Boolean).join(" · ");
      if (extra) techRows.push(["skill " + (sk.skill_id || "—"), extra]);
    }
    for (const tl of (tp.tools || [])) {
      toolRows.push([
        e("span", { class: "mono tiny nowrap" }, tl.name || "—"),
        e("span", { class: "mono tiny nowrap" }, tp.touchpoint_id || "—"),
        sideEffectBadge(tl.side_effect),
        chip(sensText(tl.sensitivity), "info", "sm"),
        pillList(tl.permissions || []),
        tl.idempotent ? chip("幂等", "outline", "sm") : "—",
        e("span", { class: "tiny break" }, shortText(humanText(tl.description || "—"), 70))
      ]);
    }
  }
  const main = [
    card("资产概览", chip("只读", "outline", "sm"), e("div", { class: "facts" },
      fact("星锚", tps.length, "运行时注册表"),
      fact("Skill", skillRows.length, "星锚侧加载"),
      fact("工具", toolRows.length, "工具契约"),
      fact("白名单", ((state.registry.touchpoint_access || {}).expected_touchpoints || []).length, "expected_touchpoints")
    )),
    card("星锚侧 Skill（" + skillRows.length + "）", chip("发布必经 eval.Gate", "outline", "sm"),
      simpleTable(["Skill", "星锚", "用途", "权限", "敏感度", "绑定工具"], skillRows, "注册表暂无 Skill", { compact: true })
    ),
    card("工具契约（" + toolRows.length + "）", null,
      simpleTable(["工具", "星锚", "副作用", "敏感度", "权限", "幂等", "说明"], toolRows, "注册表暂无工具", { compact: true })
    ),
    idBox("摘要与历史版本", techRows)
  ];
  return e("div", null, manageHeader(m), manageLayout(main, [gateSideCard("assets")]));
}

