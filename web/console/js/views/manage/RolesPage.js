import { chip } from "../../components/Badges.js";
import { card } from "../../components/Primitives.js";
import { ROLE_MATRIX, SENS_LEVELS } from "../../lib/constants.js";
import { e, h } from "../../lib/html.js";
import { perms, roles } from "../../state/session.js";
import { state } from "../../state/store.js";
import { gateSideCard, manageHeader, manageLayout } from "./ManageView.js";

export function renderRolesPage(m) {
  const me = (state.identity || {}).subject || "—";
  const currentRoles = roles();
  const p = perms();
  const rows = ROLE_MATRIX.map((r) => [
    e("div", null, e("div", { class: "tiny" }, r.label), e("span", { class: "mono tiny muted" }, r.role)),
    e("span", { class: "tiny break" }, r.scope),
    e("span", { class: "tiny break" }, r.actions),
    e("span", { class: "tiny" }, r.estop),
    e("span", { class: "tiny" }, r.gate),
    currentRoles.includes(r.role) ? chip("当前身份", "ok", "sm") : e("span", { class: "muted tiny" }, "—")
  ]);
  const ladder = e("div", { class: "sens-ladder" }, SENS_LEVELS.map((lv) => e("div", { class: "sens-step" + (state.identity && state.identity.max_sensitivity === lv.code ? " current" : "") },
    e("b", null, lv.code), e("span", null, lv.desc)
  )));
  const permCells = [
    ["全局急停", p.estop_global], ["本地急停", p.estop_local], ["接管", p.takeover],
    ["运维", p.ops], ["审批", p.approver], ["审计只读", p.auditor || p.read_only]
  ].map(([k, v]) => e("div", { class: "perm-item" }, e("span", { class: "perm-k" }, k), v ? chip("允许", "ok", "sm") : chip("不允许", "outline", "sm")));
  const main = [
    e("div", { class: "readonly-banner" }, chip("角色只读", "violet"), e("span", null, "角色从 IdP 令牌重建，服务端校验；控制台不提供角色写入口，auditor 无任何写操作与急停权限。")),
    card("角色矩阵（6 角色）", chip("只读", "outline", "sm"),
      e("div", { class: "table-wrap" },
        e("table", { class: "matrix" },
          e("thead", null, e("tr", null, ["角色", "权限范围", "典型动作", "急停", "Gate / L3", "当前身份"].map((h) => e("th", null, h)))),
          e("tbody", null, rows.map((cells) => e("tr", null, cells.map((c) => e("td", null, c)))))
        )
      )
    ),
    e("div", { class: "grid-2" },
      card("敏感度阶梯 S0–S3", null, ladder, e("div", { class: "note mt8" }, "当前身份 " + me + " 上限 " + ((state.identity && state.identity.max_sensitivity) || "S0") + "；超限对象由服务端摘要化。")),
      card("当前身份权限", null,
        e("div", { class: "meta-line" }, [me, (state.identity && state.identity.dept_id) || "—", currentRoles.join(" / ") || "无角色"].join(" · ")),
        e("div", { class: "perm-grid mt8" }, ...permCells),
        e("div", { class: "note mt8" }, "全局急停安全优先：任何已认证的非 auditor 身份均可触发全局急停并写审计；解除仍需急停角色。")
      )
    )
  ];
  return e("div", null, manageHeader(m), manageLayout(main, [gateSideCard("roles")]));
}

