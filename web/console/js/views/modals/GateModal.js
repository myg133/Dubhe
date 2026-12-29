import { actionAttrs } from "../../actions/dispatch.js";
import { actionButton, card, kv } from "../../components/Primitives.js";
import { MANAGE_MAP } from "../../lib/constants.js";
import { e } from "../../lib/html.js";
import { roles } from "../../state/session.js";
import { state } from "../../state/store.js";
import { derivedModels } from "../manage/ModelPage.js";
import { derivedTriggers } from "../manage/PolicyPage.js";

export function renderGateModal() {
  const page = state.modal ? state.modal.gate : "policy";
  const m = MANAGE_MAP[page] || MANAGE_MAP.policy;
  const triggers = derivedTriggers();
  const models = derivedModels();
  const waiting = state.tasks.filter((t) => t.status === "waiting_budget").length;
  const tps = state.registry.touchpoints || [];
  const access = state.registry.touchpoint_access || {};
  let candidate;
  if (page === "policy") {
    candidate = e("div", { class: "kv-grid" },
      kv("观测触发规则", String(triggers.length)),
      kv("最活跃规则", triggers.length ? triggers[0].trigger_id + " · " + triggers[0].count + " 个任务" : "—", true),
      kv("漏斗触发", String(((state.pipeline || {}).funnel || {}).triggered || 0)),
      kv("候选变更", "策略 / 触发变更仅通过 platform_ops 控制面提交")
    );
  } else if (page === "model") {
    candidate = e("div", { class: "kv-grid" },
      kv("观测模型映射", String(models.length)),
      kv("当前身份上限", ((state.identity || {}).max_sensitivity || "S0")),
      kv("模型档位变更", "经 eval.Gate 评测后由 platform_ops 版本化下发")
    );
  } else if (page === "budget") {
    candidate = e("div", { class: "kv-grid" }, kv("预算暂停任务", String(waiting)), kv("预算变更", "预算 / 续批经审批与门禁口径执行"));
  } else if (page === "assets") {
    candidate = e("div", { class: "kv-grid" },
      kv("注册表星锚", String(tps.length)), kv("Skill", String(tps.reduce((s, t) => s + (t.skills || []).length, 0))), kv("工具", String(tps.reduce((s, t) => s + (t.tools || []).length, 0))),
      kv("候选变更", "资产登记 / 提交 / 发布仅 platform_ops 受控执行")
    );
  } else if (page === "roles") {
    candidate = e("div", { class: "note" }, "角色由 IdP 与配置下发，不经 eval.Gate。");
  } else {
    candidate = e("div", { class: "kv-grid" },
      kv("白名单星锚", String((access.expected_touchpoints || []).filter((x) => x.whitelisted).length)),
      kv("最近被拒", String(access.rejected_total || 0)),
      kv("部署变更", "由 platform_ops 经运维流程执行并写审计")
    );
  }
  return e("div", { class: "modal-backdrop", ...actionAttrs("backdrop", {}) },
    e("div", { class: "modal card-modal", role: "dialog", "aria-modal": "true", "aria-label": "eval.Gate 受控入口" },
      e("div", { class: "modal-head" },
        e("div", { class: "modal-head-left" },
          e("div", { class: "estop-emblem plain" }, "G"),
          e("div", null,
            e("h2", { class: "modal-title plain" }, "eval.Gate · 受控入口 · " + m.name),
            e("div", { class: "modal-sub plain" }, "只读预览 · 不直接发布")
          )
        ),
        actionButton("×", "close-modal", null, { cls: "modal-close plain", title: "关闭" })
      ),
      e("div", { class: "modal-body" },
        e("div", { class: "gate-steps" },
          [["1", "提交候选", "绑定摘要与版本"], ["2", "eval.Gate 评测", "通过率 + 零容忍失败"], ["3", "版本化下发", "仅 platform_ops"]].map(([n, t, d]) => e("div", { class: "gate-step" }, e("span", { class: "gate-num" }, n), e("div", null, e("b", null, t), d)))
        ),
        e("div", { class: "section-k" }, "候选 / 运行时摘要"),
        candidate,
        e("div", { class: "alert info" }, "实际发布由 platform_ops 在控制面强制执行并写审计。")
      ),
      e("div", { class: "modal-foot" },
        actionButton("关闭", "close-modal", null, { sm: true, cls: "primary" })
      )
    )
  );
}

