import { setUnauthorizedHandler } from "../api/client.js";
import { applyWelcome, attachSocket, openSocket, setAuthExpiredHandler, subscribeAll, updateWsStatus } from "../api/connection.js";
import { refreshNow, startTimers, stopTimers } from "./refresh.js";
import { resetDataState, state } from "./store.js";
import { setGlobalAlert, setLoginError } from "./ui.js";

export function readOnly() {
  return Boolean(state.permissions && (state.permissions.read_only || state.permissions.auditor));
}

export function roles() {
  return (state.identity && Array.isArray(state.identity.roles)) ? state.identity.roles : [];
}

export function hasRole(r) {
  return roles().includes(r);
}

export function perms() {
  return state.permissions || {};
}

export function canOps() {
  return Boolean(!readOnly() && perms().ops);
}

export function canTakeover() {
  return Boolean(!readOnly() && perms().takeover);
}

export function canApprover() {
  return Boolean(!readOnly() && perms().approver);
}

export function canEstop(scope) {
  if (readOnly()) return false;
  return scope === "global" ? Boolean(perms().estop_global) : Boolean(perms().estop_local);
}

export function canReadonlyCheck() {
  if (readOnly()) return false;
  return Boolean(perms().ops || perms().takeover || hasRole("security_oncall") || hasRole("domain_owner") || hasRole("platform_ops") || hasRole("oncall"));
}

export function canCancelTask(t) {
  if (!t || readOnly() || t.status === "succeeded" || t.status === "failed" || t.status === "canceled" || t.status === "rejected") return false;
  return Boolean((state.identity && state.identity.subject === t.requester) || canOps());
}

export function logout(message) {
  state.token = "";
  state.identity = null;
  state.permissions = {};
  resetDataState();
  state.route = { view: "map", param: "" };
  if (state.ws) {
    try {
      state.ws.onclose = null;
      state.ws.close();
    } catch (err) { void err; }
    state.ws = null;
  }
  stopTimers();
  updateWsStatus("", "未连接");
  setGlobalAlert("");
  setLoginError(message || "");
  state.loginToken = "";
  if (location.hash && location.hash !== "#/map") {
    try { history.replaceState(null, "", location.pathname + location.search + "#/map"); } catch (err) { void err; }
  }
}

export function sessionExpired(reason) {
  if (!state.token) return;
  logout("会话已失效，请重新登录。" + (reason ? "（" + reason + "）" : ""));
}

export async function login() {
  let base = String(state.loginBase || "").trim();
  const token = String(state.loginToken || "").trim();
  const locOrigin = typeof location !== "undefined" && (location.protocol === "http:" || location.protocol === "https:") ? location.origin : "";
  if (locOrigin) {
    base = locOrigin;
    state.loginBase = locOrigin;
  }
  if (!base) {
    const origin = typeof location !== "undefined" && (location.protocol === "http:" || location.protocol === "https:") ? location.origin : "";
    if (origin) base = origin;
  }
  setLoginError("");
  if (!base) {
    setLoginError("请填写星门网关地址（例：https://127.0.0.1:7545）");
    return;
  }
  if (!token) {
    setLoginError("请填写 IdP 访问令牌");
    return;
  }
  if (state.busy.login) return;
  state.busy.login = true;
  let welcomed = false;
  try {
    state.base = base.replace(/\/+$/, "");
    state.token = token;
    const { ws, welcome } = await openSocket(state.base, state.token);
    applyWelcome(welcome, true);
    welcomed = true;
    attachSocket(ws);
    updateWsStatus("connected", "WSS 已连接");
    subscribeAll();
    startTimers();
    await refreshNow();
  } catch (err) {
    let msg = "登录失败：" + (err && err.message ? err.message : String(err));
    if (err && (err.code === "ERR_CN_AUTH_INVALID" || err.status === 401)) msg = "认证失败：令牌无效或已过期";
    if (welcomed) {
      setGlobalAlert("登录成功，但初始快照加载异常：" + msg + "；已显示静态拓扑，可点击刷新重试。");
    } else {
      state.token = "";
      updateWsStatus("", "未连接");
      setLoginError(msg);
    }
  } finally {
    state.busy.login = false;
  }
}

export function initSessionHandlers() {
  setUnauthorizedHandler(sessionExpired);
  setAuthExpiredHandler(sessionExpired);
}
