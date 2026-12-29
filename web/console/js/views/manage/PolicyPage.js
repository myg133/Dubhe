import { chip } from "../../components/Badges.js";
import { card, fact, simpleTable } from "../../components/Primitives.js";
import { fmtWhen, humanStatus, skillRefText } from "../../lib/format.js";
import { e } from "../../lib/html.js";
import { state } from "../../state/store.js";
import { gateSideCard, manageHeader, manageLayout } from "./ManageView.js";
import { moduleAudit } from "../modules/ModulesView.js";

export function derivedTriggers() {
  const map = {};
  for (const t of state.tasks) {
    const key = (t.trigger_id || "—") + "@" + (t.policy_version || "—");
    if (!map[key]) map[key] = { key, trigger_id: t.trigger_id || "—", policy_version: t.policy_version || "—", count: 0, skills: new Set(), depts: new Set(), max_sens: "", last_ms: 0, statuses: {} };
    const g = map[key];
    g.count += 1;
    if (t.skill_ref) g.skills.add(t.skill_ref);
    if (t.dept_id) g.depts.add(t.dept_id);
    if (t.max_sensitivity && (!g.max_sens || t.max_sensitivity > g.max_sens)) g.max_sens = t.max_sensitivity;
    if ((t.updated_at_ms || 0) > g.last_ms) g.last_ms = t.updated_at_ms || 0;
    g.statuses[t.status || "unknown"] = (g.statuses[t.status || "unknown"] || 0) + 1;
  }
  return Object.values(map).sort((a, b) => b.count - a.count);
}


export function renderPolicyPage(m) {
  const triggers = derivedTriggers();
  const f = (state.pipeline && state.pipeline.funnel) || {};
  const dropped = (f.dropped_no_rule_match || 0) + (f.dropped_threshold_not_met || 0) + (f.dropped_storm_suppression || 0) + (f.trigger_no_match || 0);
  const rows = triggers.map((g) => [
    e("span", { class: "mono tiny" }, g.trigger_id),
    e("span", { class: "mono" }, String(g.count)),
    e("span", { class: "tiny break" }, Array.from(g.skills).map(skillRefText).join(", ") || "—"),
    e("span", { class: "tiny nowrap" }, Array.from(g.depts).join(", ") || "—"),
    chip(g.max_sens || "—", "info", "sm"),
    e("span", { class: "tiny" }, Object.entries(g.statuses).map(([k, v]) => humanStatus(k) + " " + v).join(" · ")),
    e("span", { class: "tiny mono nowrap" }, fmtWhen(g.last_ms))
  ]);
  const main = [
    card("触发策略（由真实任务观测派生）", chip("只读", "outline", "sm"),
      simpleTable(["触发规则", "任务数", "使用 Skill", "部门", "最高敏感度", "状态分布", "最近触发"], rows, "暂无任务触发记录（触发策略由服务端配置）", { compact: true })
    ),
    card("漏斗与触发计数", null, e("div", { class: "facts" },
      fact("L1 入口", f.l1_entered || 0, "进入漏斗"),
      fact("L1 通过", f.l1_passed || 0, "规则通过"),
      fact("触发任务", f.triggered || 0, "达到触发条件"),
      fact("急停阻断", f.estop_blocked || 0, "急停期间拦截"),
      fact("接管阻断", f.takeover_blocked || 0, "接管期间拦截"),
      fact("规则丢弃", dropped, "未命中 / 阈值 / 风暴抑制")
    )),
    moduleAudit(["approval", "admin", "intent"], 8)
  ];
  return e("div", null, manageHeader(m), manageLayout(main, [gateSideCard("policy")]));
}

