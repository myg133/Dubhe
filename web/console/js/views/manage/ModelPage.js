import { chip } from "../../components/Badges.js";
import { card, idBox, simpleTable } from "../../components/Primitives.js";
import { skillRefText } from "../../lib/format.js";
import { e } from "../../lib/html.js";
import { roles } from "../../state/session.js";
import { state } from "../../state/store.js";
import { gateSideCard, manageHeader, manageLayout } from "./ManageView.js";

export function derivedModels() {
  const map = {};
  for (const t of state.tasks) {
    const key = (t.model_tier || "—") + " → " + (t.model_profile || "—");
    if (!map[key]) map[key] = { key, tier: t.model_tier || "—", profile: t.model_profile || "—", count: 0, tasks: [], skills: new Set() };
    map[key].count += 1;
    map[key].tasks.push(t.task_id);
    if (t.skill_ref) map[key].skills.add(t.skill_ref);
  }
  return Object.values(map).sort((a, b) => b.count - a.count);
}


export function renderModelPage(m) {
  const models = derivedModels();
  const id = state.identity || {};
  const caps = state.capabilities || {};
  const degr = state.degradations || [];
  const main = [
    card("已观测模型档位", chip("由任务派生", "outline", "sm"),
      simpleTable(["档位 → 模型", "任务数", "使用 Skill"], models.map((g) => [
        e("span", { class: "mono tiny break" }, g.key),
        e("span", { class: "mono" }, String(g.count)),
        e("span", { class: "tiny break" }, Array.from(g.skills).map(skillRefText).join(", ") || "—")
      ]), "暂无任务模型档位记录", { compact: true })
    ),
    card("当前身份与能力", null,
      e("div", { class: "meta-line" }, [id.subject || "—", id.dept_id || "—", (roles().join(" / ") || "无角色"), "敏感度上限 " + (id.max_sensitivity || "S0")].join(" · ")),
      e("div", { class: "note mt6" }, "模型映射、主机白名单与出站拦截由服务端执行。"),
      idBox("会话能力", [
        ["流式返回 / 审批界面 / 服务端推送", (caps.streaming ? "支持" : "不支持") + " / " + (caps.approval_ui ? "支持" : "不支持") + " / " + (caps.push ? "支持" : "不支持")],
        ["最大消息字节", String(caps.max_message_bytes || "—")],
        ["能力降级", degr.length ? degr.map((d) => d.capability + "：" + d.from + "→" + d.to).join("；") : "无"]
      ])
    )
  ];
  return e("div", null, manageHeader(m), manageLayout(main, [gateSideCard("model")]));
}

