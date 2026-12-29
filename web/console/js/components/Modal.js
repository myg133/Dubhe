import { e } from "../lib/html.js";

export function modalFrame(opts) {
  const o = opts || {};
  const head = e("div", { class: "modal-head" },
    e("div", null,
      e("div", { class: "modal-title" }, o.title || ""),
      o.sub ? e("div", { class: "modal-sub" }, o.sub) : null
    ),
    o.headRight || null
  );
  return e("div", { class: "modal-backdrop", dataset: { action: "backdrop" }, onClick: (ev) => {
    if (ev.target === ev.currentTarget) o.onClose && o.onClose();
  } },
    e("div", { class: "modal " + (o.cls || ""), role: "dialog", "aria-modal": "true" },
      head,
      e("div", { class: "modal-body" }, o.body),
      o.foot ? e("div", { class: "modal-foot" }, o.foot) : null
    )
  );
}
