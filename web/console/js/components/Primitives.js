import { actionAttrs } from "../actions/dispatch.js";
import { routeAttrs } from "../state/router.js";
import { readOnly } from "../state/session.js";
import { e, h } from "../lib/html.js";
import { chip } from "./Badges.js";

export function idBox(title, rows) {
  const list = (rows || []).filter(([k, v]) => v !== undefined && v !== null && String(v).trim() !== "" && String(v) !== "—");
  if (!list.length) return null;
  return e("details", { class: "tech-box" },
    e("summary", null, title || "技术标识"),
    e("div", { class: "tech-rows" }, list.map(([k, v]) => e("div", { class: "tech-row" }, e("span", { class: "tech-k" }, k), e("code", { class: "tech-v" }, String(v)))))
  );
}


export function kv(k, v, mono) {
  const text = v === null || v === undefined || v === "" ? "—" : String(v);
  return e("div", { class: "kv" },
    e("div", { class: "k" }, k),
    e("div", { class: "v" + (mono ? " mono" : "") }, text)
  );
}


export function fact(k, v, sub, cls) {
  return e("div", { class: "fact" + (cls ? " " + cls : "") },
    e("div", { class: "k" }, k),
    e("div", { class: "v" }, v),
    sub ? e("div", { class: "s" }, sub) : null
  );
}


export function card(title, right, ...children) {
  return e("div", { class: "card" },
    title || right ? e("div", { class: "card-head" },
      e("div", { class: "card-title" }, title || ""),
      right || null
    ) : null,
    ...children
  );
}


export function simpleTable(headers, rows, emptyText, opts) {
  const o = opts || {};
  return e("div", { class: "table-wrap" + (o.wrapClass ? " " + o.wrapClass : "") },
    e("table", { class: "table" + (o.compact ? " compact" : "") },
      e("thead", null, e("tr", null, headers.map((h) => e("th", null, h)))),
      e("tbody", null, rows.length
        ? rows.map((r) => e("tr", null, r.map((c) => e("td", null, c))))
        : e("tr", null, e("td", { colspan: headers.length }, e("div", { class: "empty" }, emptyText || "暂无数据"))))
    )
  );
}


export function monoList(text) {
  return e("div", { class: "mono-list" }, text || "—");
}


export function pillList(values) {
  const arr = Array.isArray(values) ? values : (values ? [values] : []);
  if (!arr.length) return e("span", { class: "muted tiny" }, "—");
  return e("div", { class: "pill-list" }, arr.map((v) => e("span", { class: "pill" }, String(v))));
}


export function emptyBox(text) {
  return e("div", { class: "empty" }, text || "暂无数据");
}


export function viewHead(title, sub, tags) {
  const t = tags || [];
  if (!t.length) return null;
  return e("div", { class: "page-tools" }, e("div", { class: "view-tags" }, t));
}


export function routeButton(label, view, param, opts) {
  const o = opts || {};
  return e("button", {
    type: "button",
    class: "btn" + (o.sm ? " sm" : "") + (o.cls ? " " + o.cls : ""),
    disabled: o.disabled,
    title: o.title,
    ...routeAttrs(view, param, o)
  }, label);
}

export function actionButton(label, action, dataset, opts) {
  const o = opts || {};
  return e("button", {
    type: "button",
    id: o.id || null,
    class: "btn" + (o.sm ? " sm" : "") + (o.cls ? " " + o.cls : ""),
    disabled: o.disabled,
    title: o.title,
    ...actionAttrs(action, dataset || {})
  }, label);
}


export function readOnlyBanner() {
  if (!readOnly()) return null;
  return e("div", { class: "readonly-banner" },
    chip("只读", "violet"),
    e("span", null, "当前身份具备 auditor 只读角色：本视图不提供审批、急停、接管、结果判定、任务取消、break-glass 等任何写操作入口；所有查询结果由服务端按权限与敏感度裁剪。")
  );
}

