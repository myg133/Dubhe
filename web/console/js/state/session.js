import { setUnauthorizedHandler } from "../api/client.js";
import { applyWelcome, attachSocket, openSocket, setAuthExpiredHandler, subscribeAll, updateWsStatus } from "../api/connection.js";
import { refreshNow, startTimers, stopTimers } from "./refresh.js";
import { resetDataState, state } from "./store.js";
import { setGlobalAlert, setLoginError } from "./ui.js";

const SESSION_STORAGE_KEY = "dubhe.console.session";

function readStoredSession() {
  try {
    if (typeof sessionStorage === "undefined") return null;
    const raw = sessionStorage.getItem(SESSION_STORAGE_KEY);
    if (!raw) return null;
    const data = JSON.parse(raw);
    if (!data || typeof data.token !== "string" || !data.token) return null;
    return { base: typeof data.base === "string" ? data.base : "", token: data.token };
  } catch (err) {
    return null;
  }
}

function writeStoredSession(base, token) {
  try {
    if (typeof sessionStorage === "undefined") return;
    sessionStorage.setItem(SESSION_STORAGE_KEY, JSON.stringify({ base: base || "", token: token || "" }));
  } catch (err) { void err; }
}

export function clearStoredSession() {
  try {
    if (typeof sessionStorage === "undefined") return;
    sessionStorage.removeItem(SESSION_STORAGE_KEY);
  } catch (err) { void err; }
}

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
  clearStoredSession();
  state.sessionRestoring = false;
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
    writeStoredSession(state.base, state.token);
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
      clearStoredSession();
      state.token = "";
      updateWsStatus("", "未连接");
      setLoginError(msg);
    }
  } finally {
    state.busy.login = false;
  }
}

export async function restoreSession() {
  const saved = readStoredSession();
  if (!saved) return false;
  let base = String(saved.base || "").trim();
  const locOrigin = typeof location !== "undefined" && (location.protocol === "http:" || location.protocol === "https:") ? location.origin : "";
  if (locOrigin) {
    base = locOrigin;
    state.loginBase = locOrigin;
  }
  if (!base) {
    clearStoredSession();
    return false;
  }
  state.sessionRestoring = true;
  setLoginError("");
  try {
    state.base = base.replace(/\/+$/, "");
    const { ws, welcome } = await openSocket(state.base, saved.token);
    state.token = saved.token;
    applyWelcome(welcome, true);
    writeStoredSession(state.base, saved.token);
    attachSocket(ws);
    updateWsStatus("connected", "WSS 已连接");
    subscribeAll();
    startTimers();
    state.sessionRestoring = false;
    await refreshNow();
    return true;
  } catch (err) {
    const authBad = Boolean(err && (err.code === "ERR_CN_AUTH_INVALID" || err.status === 401));
    if (authBad) clearStoredSession();
    state.token = "";
    state.sessionRestoring = false;
    updateWsStatus("", "未连接");
    const detail = err && err.message ? err.message : String(err);
    setLoginError(authBad ? "会话已失效，请重新登录。（令牌无效或已过期）" : "会话恢复失败，请重新登录：" + detail);
    return false;
  }
}

export function initSessionHandlers() {
  setUnauthorizedHandler(sessionExpired);
  setAuthExpiredHandler(sessionExpired);
}
