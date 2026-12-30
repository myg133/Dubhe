import { uid } from "../lib/format.js";
import { refreshNow, scheduleRefreshSoon } from "../state/refresh.js";
import { recordProtocolPush, recordSubscriptionPush } from "../state/feeds.js";
import { resetDataState, state } from "../state/store.js";

let authExpiredHandler = null;

export function setAuthExpiredHandler(fn) {
  authExpiredHandler = fn;
}

export function wsUrlFor(base) {
  let b = String(base || "").trim().replace(/\/+$/, "");
  if (b.startsWith("https://")) b = "wss://" + b.slice(8);
  else if (b.startsWith("http://")) b = "ws://" + b.slice(7);
  else if (!b.startsWith("ws://") && !b.startsWith("wss://")) throw new Error("地址需以 http://、https://、ws:// 或 wss:// 开头");
  if (!b.endsWith("/hub/v1/ws")) b += "/hub/v1/ws";
  return b;
}

export function openSocket(base, token) {
  return new Promise((resolve, reject) => {
    let ws;
    try {
      ws = new WebSocket(wsUrlFor(base));
    } catch (err) {
      reject(err);
      return;
    }
    let settled = false;
    const timer = window.setTimeout(() => {
      if (settled) return;
      settled = true;
      try { ws.close(); } catch (err) { void err; }
      reject(new Error("连接星门网关超时"));
    }, 8000);
    ws.onopen = () => {
      ws.send(JSON.stringify({
        v: "hub.v1",
        id: uid(),
        type: "client.hello",
        ts_ms: Date.now(),
        payload: {
          client_id: "console-web",
          client_type: "web",
          locale: "zh",
          idp_token: token,
          capabilities: { streaming: true, approval_ui: true, rich_media: false, push: true, async: true, max_message_bytes: 65536 },
        },
      }));
    };
    ws.onmessage = (ev) => {
      if (settled) return;
      let env;
      try { env = JSON.parse(ev.data); } catch (err) { return; }
      if (env.type === "server.welcome") {
        settled = true;
        window.clearTimeout(timer);
        resolve({ ws, welcome: env.payload || {} });
        return;
      }
      if (env.type === "error") {
        settled = true;
        window.clearTimeout(timer);
        const p = env.payload || {};
        const err = new Error(p.message || p.code || "登录失败");
        err.code = p.code || "";
        err.status = p.http_status || 0;
        try { ws.close(); } catch (err2) { void err2; }
        reject(err);
      }
    };
    ws.onerror = () => {
      if (settled) return;
      settled = true;
      window.clearTimeout(timer);
      reject(new Error("无法连接星门网关（请检查地址、TLS 证书与网络）"));
    };
    ws.onclose = (ev) => {
      if (settled) return;
      settled = true;
      window.clearTimeout(timer);
      if (ev.code === 4401) {
        const err = new Error("认证失败：令牌无效或已过期");
        err.code = "ERR_CN_AUTH_INVALID";
        err.status = 401;
        reject(err);
        return;
      }
      reject(new Error("星门网关连接已关闭（" + ev.code + "）"));
    };
  });
}

export function updateWsStatus(kind, text) {
  state.wsKind = kind || "";
  state.wsText = text || "";
  state.wsConnected = kind === "connected";
}

export function sendWS(type, payload, id) {
  if (!state.ws || state.ws.readyState !== WebSocket.OPEN) return false;
  state.ws.send(JSON.stringify({
    v: "hub.v1",
    id: id || uid(),
    type,
    ts_ms: Date.now(),
    session_id: state.sessionId,
    payload,
  }));
  return true;
}

export function subscribeAll() {
  sendWS("subscription.set", {
    topics: ["funnel", "tasks", "approvals", "audit", "situation", "notices"],
    filters: {},
  });
}

export function scheduleReconnect() {
  if (!state.token || state.wsReconnectTimer) return;
  const delay = Math.min(5000, 500 * Math.pow(2, Math.min(state.wsAttempt, 4)));
  state.wsAttempt += 1;
  state.wsReconnectTimer = window.setTimeout(async () => {
    state.wsReconnectTimer = null;
    if (!state.token) return;
    try {
      const { ws, welcome } = await openSocket(state.base, state.token);
      applyWelcome(welcome, false);
      attachSocket(ws);
      updateWsStatus("connected", "WSS 已连接");
      subscribeAll();
      if (state.autoRefresh) refreshNow();
    } catch (err) {
      if (err && (err.code === "ERR_CN_AUTH_INVALID" || err.status === 401)) {
        if (authExpiredHandler) authExpiredHandler("令牌无效或已过期");
        return;
      }
      updateWsStatus("error", "重连中…");
      scheduleReconnect();
    }
  }, delay);
}

export function attachSocket(ws) {
  state.ws = ws;
  ws.onmessage = (ev) => {
    let env;
    try { env = JSON.parse(ev.data); } catch (err) { return; }
    if (!env || !env.type) return;
    if (env.type === "error") {
      const p = env.payload || {};
      if (p.code === "ERR_CN_AUTH_INVALID" && authExpiredHandler) authExpiredHandler("令牌无效或已过期");
      return;
    }
    if (env.type === "subscription.updated") {
      state.subscriptionId = (env.payload && env.payload.subscription_id) || "";
      return;
    }
    if (env.type === "subscription.push") {
      recordSubscriptionPush(env.payload || {});
      scheduleRefreshSoon();
      return;
    }
    if (["task.progress", "task.terminal", "approval.request", "approval.decided", "notice.proactive"].includes(env.type)) {
      recordProtocolPush(env.type, env.payload || {});
      scheduleRefreshSoon();
    }
  };
  ws.onclose = (ev) => {
    if (state.ws === ws) state.ws = null;
    if (!state.token) return;
    updateWsStatus("error", "WSS 已断开");
    if (ev.code === 4401) {
      if (authExpiredHandler) authExpiredHandler("会话被服务端拒绝");
      return;
    }
    scheduleReconnect();
  };
  ws.onerror = () => {
    if (state.ws === ws) updateWsStatus("error", "WSS 连接异常");
  };
}

export function applyWelcome(welcome, initial) {
  state.sessionId = welcome.session_id || "";
  state.identity = welcome.identity || null;
  state.permissions = welcome.permissions || {};
  state.capabilities = welcome.capabilities || null;
  state.degradations = welcome.degradations || [];
  state.wsAttempt = 0;
  if (initial) resetDataState();
}
