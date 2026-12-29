import { canOps, readOnly } from "../state/session.js";
import { state } from "../state/store.js";
import { showToast } from "../state/ui.js";

export function openGateModal(pageId) {
  if (readOnly()) {
    showToast("auditor 只读视图不含 Gate 受控入口", "error");
    return;
  }
  if (!canOps()) {
    showToast("Gate 受控入口仅 ops 角色可打开", "error");
    return;
  }
  state.modal = { type: "gate", gate: pageId || "policy" };
}

