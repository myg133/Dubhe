import { state } from "./store.js";

let toastTimer = null;

export function setGlobalAlert(msg, kind) {
  state.ui.globalAlert = msg ? { msg: String(msg), kind: kind || "error" } : null;
}

export function setLoginError(msg) {
  state.ui.loginError = msg ? String(msg) : "";
}

export function showToast(msg, kind) {
  state.ui.toast = { msg: String(msg), kind: kind || "" };
  if (toastTimer) clearTimeout(toastTimer);
  toastTimer = setTimeout(() => {
    state.ui.toast = null;
    toastTimer = null;
  }, 3600);
}
