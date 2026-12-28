import assert from "node:assert/strict";
import { spawn, spawnSync } from "node:child_process";
import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { setTimeout as sleep } from "node:timers/promises";

const ENV = process.env;
const BROWSER = ENV.MS07_BROWSER;
const CDP_PORT = ENV.MS07_CDP_PORT;
const USER_DATA_DIR = ENV.MS07_USER_DATA_DIR;
const CONSOLE_URL = ENV.MS07_CONSOLE_URL;
const FILE_URL = ENV.MS07_FILE_URL;
const HUB_BASE = ENV.MS07_HUB_BASE;
const DEMO_URL = ENV.MS07_DEMO_URL;
const TOKEN_URL = ENV.MS07_TOKEN_URL;
const SHOTS = ENV.MS07_SHOTS_DIR;
const TPID = ENV.MS07_TPID;
const TOKENS = {
  alice: ENV.MS07_TOKEN_ALICE,
  bob: ENV.MS07_TOKEN_BOB,
  ops: ENV.MS07_TOKEN_OPS,
  owner: ENV.MS07_TOKEN_OWNER,
  auditor: ENV.MS07_TOKEN_AUDITOR,
  sec: ENV.MS07_TOKEN_SEC,
  dom: ENV.MS07_TOKEN_DOM,
};
const FIX = {
  taskS2: ENV.MS07_TASK_S2,
  secretParam: ENV.MS07_SECRET_PARAM,
  secretPlan: ENV.MS07_SECRET_PLAN,
  secretImpact: ENV.MS07_SECRET_IMPACT,
  eventSecret: ENV.MS07_EVENT_SECRET,
  situationSecret: ENV.MS07_SITUATION_SECRET,
  taskUnknown: ENV.MS07_TASK_UNKNOWN,
  expiredApproval: ENV.MS07_EXPIRED_APPROVAL,
  conflictApproval: ENV.MS07_CONFLICT_APPROVAL,
  s2Approval: ENV.CONSOLE_V2_S2_APPROVAL,
  s2Task: ENV.CONSOLE_V2_S2_TASK,
  v2Param: ENV.CONSOLE_V2_SECRET_PARAM,
  v2Sum: ENV.CONSOLE_V2_SECRET_SUM,
  v2Plan: ENV.CONSOLE_V2_SECRET_PLAN,
  v2Impact: ENV.CONSOLE_V2_SECRET_IMP,
  v2Digest: ENV.CONSOLE_V2_SECRET_DIG,
};
mkdirSync(SHOTS, { recursive: true });

function log(msg) {
  console.log("[ui-e2e] " + msg);
}

const browserProc = spawn(BROWSER, [
  "--headless=new",
  "--disable-gpu",
  "--no-first-run",
  "--no-default-browser-check",
  "--disable-extensions",
  "--disable-background-networking",
  "--hide-scrollbars",
  "--window-size=1440,1020",
  "--remote-debugging-port=" + CDP_PORT,
  "--user-data-dir=" + USER_DATA_DIR,
  "about:blank",
], { stdio: "ignore", windowsHide: true });

function killBrowser() {
  try {
    browserProc.kill();
  } catch (err) {
    void err;
  }
  if (process.platform === "win32" && browserProc.pid) {
    try {
      spawnSync("taskkill", ["/PID", String(browserProc.pid), "/T", "/F"], { stdio: "ignore", windowsHide: true });
    } catch (err) {
      void err;
    }
  }
}

const WATCHDOG_MS = 190000;
setTimeout(() => {
  console.error("[ui-e2e] FAILED: driver watchdog timeout after " + WATCHDOG_MS + "ms");
  killBrowser();
  process.exit(2);
}, WATCHDOG_MS);

async function fetchWithTimeout(url, opts, timeoutMs) {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(new Error("fetch timeout after " + timeoutMs + "ms")), timeoutMs);
  try {
    const merged = Object.assign({}, opts || {}, { signal: controller.signal });
    return await fetch(url, merged);
  } finally {
    clearTimeout(timer);
  }
}

let ws = null;
let msgId = 0;
const pending = new Map();
const requests = [];
const pageErrors = [];
const cspViolations = [];

async function waitHttpJson(url, timeoutMs) {
  const deadline = Date.now() + timeoutMs;
  let lastErr = null;
  while (Date.now() < deadline) {
    try {
      const resp = await fetchWithTimeout(url, {}, 5000);
      if (resp.ok) return await resp.json();
      lastErr = new Error("http " + resp.status);
    } catch (err) {
      lastErr = err;
    }
    await sleep(120);
  }
  throw new Error("cdp endpoint not ready: " + url + " " + (lastErr && lastErr.message));
}

function send(method, params) {
  const id = ++msgId;
  return new Promise((resolve, reject) => {
    if (!ws) {
      reject(new Error("cdp websocket not connected: " + method));
      return;
    }
    const timer = setTimeout(() => {
      pending.delete(id);
      reject(new Error("cdp timeout after 15000ms: " + method));
    }, 15000);
    pending.set(id, {
      resolve: (value) => {
        clearTimeout(timer);
        resolve(value);
      },
      reject: (err) => {
        clearTimeout(timer);
        reject(err);
      },
      method,
    });
    try {
      ws.send(JSON.stringify({ id, method, params: params || {} }));
    } catch (err) {
      clearTimeout(timer);
      pending.delete(id);
      reject(err);
    }
  });
}

async function connectCDP() {
  const list = await waitHttpJson("http://127.0.0.1:" + CDP_PORT + "/json/list", 15000);
  const page = Array.isArray(list) ? list.find((t) => t.type === "page") : null;
  if (!page || !page.webSocketDebuggerUrl) throw new Error("no page target in CDP list");
  ws = new WebSocket(page.webSocketDebuggerUrl);
  await new Promise((resolve, reject) => {
    ws.onopen = () => resolve();
    ws.onerror = (err) => reject(new Error("cdp websocket error: " + err));
  });
  ws.onmessage = (ev) => {
    let msg;
    try {
      msg = JSON.parse(ev.data);
    } catch (err) {
      return;
    }
    if (msg.id) {
      const p = pending.get(msg.id);
      if (!p) return;
      pending.delete(msg.id);
      if (msg.error) p.reject(new Error(p.method + ": " + JSON.stringify(msg.error)));
      else p.resolve(msg.result || {});
      return;
    }
    if (msg.method === "Network.requestWillBeSent") {
      const u = msg.params && msg.params.request ? msg.params.request.url : "";
      if (u) requests.push({ url: u, type: msg.params.type || "" });
    }
    if (msg.method === "Runtime.exceptionThrown") {
      const d = msg.params && msg.params.exceptionDetails;
      pageErrors.push(d && d.exception ? (d.exception.description || d.text) : "exception");
    }
    if (msg.method === "Runtime.consoleAPICalled") {
      const p = msg.params || {};
      const text = (p.args || []).map((a) => a.value !== undefined ? String(a.value) : (a.description || "")).join(" ");
      if (p.type === "error") pageErrors.push(text);
      if (text.includes("Content Security Policy") || text.includes("Refused to")) cspViolations.push(text);
    }
  };
  await send("Page.enable");
  await send("Runtime.enable");
  await send("Network.enable");
  await send("Emulation.setDeviceMetricsOverride", { width: 1440, height: 1020, deviceScaleFactor: 1, mobile: false });
}

async function evaluate(expression, awaitPromise) {
  const res = await send("Runtime.evaluate", {
    expression,
    returnByValue: true,
    awaitPromise: awaitPromise !== false,
  });
  if (res.exceptionDetails) {
    const d = res.exceptionDetails;
    throw new Error("eval failed: " + (d.exception && d.exception.description ? d.exception.description : d.text) + " expr=" + expression.slice(0, 240));
  }
  return res.result ? res.result.value : undefined;
}

async function waitFor(expression, timeoutMs, desc) {
  const deadline = Date.now() + (timeoutMs || 20000);
  while (Date.now() < deadline) {
    try {
      if (await evaluate("!!(" + expression + ")")) return;
    } catch (err) {
      void err;
    }
    await sleep(100);
  }
  let body = "";
  try {
    body = await evaluate("document.body ? document.body.innerText.slice(0, 3000) : ''");
  } catch (err) {
    body = String(err);
  }
  throw new Error("timeout waiting for " + (desc || expression) + "; page=" + body);
}

async function waitApi(fn, timeoutMs, desc) {
  const deadline = Date.now() + (timeoutMs || 25000);
  let last = null;
  while (Date.now() < deadline) {
    try {
      const v = await fn();
      if (v) return v;
    } catch (err) {
      last = err;
    }
    await sleep(150);
  }
  throw new Error("timeout api " + (desc || "") + " last=" + String(last));
}

async function click(selector) {
  await evaluate("(() => { const el = document.querySelector(" + JSON.stringify(selector) + "); if (!el) throw new Error('missing ' + " + JSON.stringify(selector) + "); if (el.disabled) throw new Error('disabled ' + " + JSON.stringify(selector) + "); el.scrollIntoView({block:'center'}); el.click(); return true; })()");
}

async function isDisabled(selector) {
  return await evaluate("(() => { const el = document.querySelector(" + JSON.stringify(selector) + "); return !el || el.disabled === true; })()");
}

async function fill(selector, value) {
  await evaluate("(() => { const el = document.querySelector(" + JSON.stringify(selector) + "); if (!el) throw new Error('missing input ' + " + JSON.stringify(selector) + "); if (el.disabled) throw new Error('disabled input ' + " + JSON.stringify(selector) + "); const proto = el.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype; const setter = Object.getOwnPropertyDescriptor(proto, 'value').set; setter.call(el, " + JSON.stringify(value) + "); el.dispatchEvent(new Event('input', {bubbles:true})); el.dispatchEvent(new Event('change', {bubbles:true})); return true; })()");
}

async function selectValue(selector, value) {
  await evaluate("(() => { const el = document.querySelector(" + JSON.stringify(selector) + "); if (!el) throw new Error('missing select ' + " + JSON.stringify(selector) + "); el.value = " + JSON.stringify(value) + "; el.dispatchEvent(new Event('change', {bubbles:true})); return true; })()");
}

async function pageText(selector) {
  const sel = selector || "body";
  return await evaluate("(() => { const el = document.querySelector(" + JSON.stringify(sel) + "); return el ? el.innerText : ''; })()");
}

async function goto(url) {
  await send("Page.navigate", { url });
  await waitFor("document.readyState === 'complete'", 15000, "load " + url);
  await sleep(250);
}

async function shot(name, selector) {
  if (selector) {
    await evaluate("(() => { const el = document.querySelector(" + JSON.stringify(selector) + "); if (!el) throw new Error('missing shot target ' + " + JSON.stringify(selector) + "); el.scrollIntoView({ block: 'center', inline: 'nearest' }); return true; })()");
    await sleep(250);
  }
  const res = await send("Page.captureScreenshot", { format: "png" });
  writeFileSync(join(SHOTS, name), Buffer.from(res.data, "base64"));
  log("screenshot " + name);
}

async function ensureAutoRefresh(on) {
  const checked = await evaluate("document.getElementById('auto-refresh').checked");
  if (Boolean(checked) !== Boolean(on)) {
    await click("#auto-refresh");
    await sleep(150);
  }
}

async function login(token, subject) {
  await waitFor("document.getElementById('login-view') && !document.getElementById('login-view').hidden", 10000, "login view visible");
  await fill("#login-base", HUB_BASE);
  await fill("#login-token", token);
  await click("#login-btn");
  await waitFor("document.getElementById('app-view') && !document.getElementById('app-view').hidden && document.getElementById('identity-chip').innerText.includes(" + JSON.stringify(subject) + ")", 15000, "login as " + subject);
  await waitFor("document.querySelector('#ws-status.connected')", 10000, "ws connected");
  await ensureAutoRefresh(true);
  await sleep(350);
}

async function logout() {
  await click("#logout-btn");
  await waitFor("!document.getElementById('login-view').hidden && document.getElementById('app-view').hidden", 10000, "logged out");
}

async function clickRoute(view, param) {
  const sel = ".nav-link[data-route='" + view + "']" + (param ? "[data-param='" + param + "']" : "");
  await evaluate("(() => { const all = Array.from(document.querySelectorAll(" + JSON.stringify(sel) + ")); const el = all.find((x) => x.offsetParent !== null); if (!el) throw new Error('missing nav route ' + " + JSON.stringify(view + ":" + (param || "")) + "); el.scrollIntoView({block:'center'}); el.click(); return true; })()");
  await sleep(300);
}

async function goHash(hash) {
  await evaluate("location.hash = " + JSON.stringify(hash));
  await sleep(350);
}

async function api(token, method, path, body) {
  const headers = { Authorization: "Bearer " + token };
  if (body !== undefined) headers["Content-Type"] = "application/json";
  const resp = await fetchWithTimeout(HUB_BASE + path, {
    method,
    headers,
    body: body !== undefined ? JSON.stringify(body) : undefined,
  }, 15000);
  const text = await resp.text();
  let data = null;
  try {
    data = text ? JSON.parse(text) : null;
  } catch (err) {
    data = { raw: text };
  }
  return { status: resp.status, data };
}

async function createAlert(title) {
  const resp = await fetchWithTimeout(DEMO_URL + "/api/alerts", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ title, severity: 1, service: "checkout-api" }),
  }, 15000);
  assert.equal(resp.status, 201);
  return await resp.json();
}

async function getTicket(id) {
  const resp = await fetchWithTimeout(DEMO_URL + "/api/tickets/" + encodeURIComponent(id), {}, 15000);
  assert.equal(resp.status, 200);
  return await resp.json();
}

async function listTasks() {
  const r = await api(TOKENS.owner, "GET", "/hub/v1/tasks");
  assert.equal(r.status, 200);
  return r.data.tasks || [];
}

async function waitTaskForAlert(alertId, status) {
  return await waitApi(async () => {
    const tasks = await listTasks();
    return tasks.find((t) => String(t.intent_summary || "").includes(alertId) && (!status || t.status === status)) || null;
  }, 25000, "task for alert " + alertId + " status=" + status);
}

async function findApproval(approvalId) {
  const r = await api(TOKENS.owner, "GET", "/hub/v1/approvals");
  assert.equal(r.status, 200);
  return (r.data.approvals || []).find((a) => a.approval_id === approvalId) || null;
}

async function forbiddenWriteActionCount() {
  const items = ["approve", "reject", "break-glass", "takeover-resolve", "takeover-task", "takeover-touchpoint", "release-takeover", "readonly-check", "cancel-task", "open-gate", "engage-estop", "release-estop", "open-estop", "open-estop-touchpoint"];
  let count = 0;
  for (const a of items) {
    count += await evaluate("document.querySelectorAll('[data-action=\"" + a + "\"]').length");
  }
  return count;
}

async function auditHas(pred, desc, timeoutMs) {
  return await waitApi(async () => {
    const r = await api(TOKENS.owner, "GET", "/hub/v1/audit?limit=300");
    if (r.status !== 200) return null;
    const recs = r.data.records || [];
    return recs.some(pred) ? true : null;
  }, timeoutMs || 12000, desc);
}

async function run() {
  await connectCDP();
  log("cdp connected");

  await goto(FILE_URL);
  await waitFor("!document.getElementById('login-view').hidden", 10000, "offline login view");
  const radius = await evaluate("getComputedStyle(document.querySelector('.login-card')).borderRadius");
  assert.ok(radius && radius !== "0px", "offline css must load");
  assert.ok((await pageText("#login-view")).includes("总图"), "login view mentions three-layer console");
  await click("#login-btn");
  await waitFor("!document.getElementById('login-error').hidden", 5000, "offline login validation");
  for (const req of requests.slice()) {
    assert.ok(req.url.startsWith("file://") || req.url.startsWith("data:"), "offline file page must not request external url: " + req.url);
  }
  await shot("01-login-offline.png");
  log("offline file login ok");
  await goto(CONSOLE_URL);
  await waitFor("!document.getElementById('login-view').hidden", 10000, "console origin login view");

  await login(TOKENS.alice, "alice");
  await waitFor("document.querySelector('.map-screen')", 12000, "alice map screen");
  let mapTxt = await pageText("#view-root");
  assert.ok(mapTxt.includes("L1 · 总图大屏") && mapTxt.includes("运行时事件流"), "map L1 header");
  assert.ok(mapTxt.includes(TPID), "map must include registered touchpoint: " + mapTxt.slice(0, 800));
  assert.ok(mapTxt.includes("系统边界") && mapTxt.includes("星核 CORE"), "map static topology must always render");
  assert.ok(mapTxt.includes("态势快照") && mapTxt.includes("星锚连接") && mapTxt.includes("星桥连接") && mapTxt.includes("漏斗状态") && mapTxt.includes("最近事件回放"), "map silent snapshot cards");
  assert.equal(await evaluate("document.querySelectorAll('#map-snapshot .snap-card').length"), 5, "map must render 5 silent snapshot cards");
  assert.ok(mapTxt.includes("实时流静默中") && mapTxt.includes("最近事件 ↓"), "map silent-state guidance");
  assert.equal(await evaluate("location.hash"), "#/map", "default landing route must be L1 map");
  await waitFor("document.querySelectorAll('#map-topology .topo-node[data-node-type=\"session\"]').length >= 1", 12000, "topology gateway session");
  const topo = await evaluate("(() => { const q = (sel) => document.querySelectorAll(sel); const sys = Array.from(q('#map-topology .topo-node[data-node-type=\"system\"]')); const pal = { ok: 'rgb(52, 168, 119)', anomaly: 'rgb(216, 84, 84)', stale: 'rgb(208, 156, 60)', isolated: 'rgb(154, 123, 224)' }; return { svg: q('#map-topology svg').length, core: q('#map-topology .topo-node[data-node-type=\"core\"]').length, anchors: q('#map-topology .topo-node[data-node-type=\"anchor\"]').length, systems: sys.length, gateway: q('#map-topology .topo-node[data-node-type=\"gateway\"]').length, sessions: q('#map-topology .topo-node[data-node-type=\"session\"]').length, south: q('#map-topology .topo-edge[data-edge-type=\"south\"]').length, north: q('#map-topology .topo-edge[data-edge-type=\"north\"]').length, northFlow: q('#map-topology .topo-flow[data-edge-type=\"north\"]').length, legendStates: q('.map-legend [data-health]').length, sysHealthOk: sys.filter((n) => n.getAttribute('data-health') === 'ok').length, sysHealthValid: sys.every((n) => { const st = n.getAttribute('data-health'); const box = n.querySelector('.topo-box'); return Boolean(pal[st]) && box && getComputedStyle(box).stroke === pal[st] && /^\\d+$/.test(n.getAttribute('data-anomalies') || ''); }) }; })()");
  assert.ok(topo.svg === 1 && topo.core === 1, "topology svg and core node");
  assert.ok(topo.anchors >= 2 && topo.systems >= 2, "topology anchor and system nodes");
  assert.equal(topo.gateway, 1, "topology gateway node");
  assert.ok(topo.sessions >= 1, "topology gateway session node");
  assert.ok(topo.south >= 4, "topology southbound edges");
  assert.ok(topo.north >= 1 && topo.northFlow >= 1, "topology northbound edge and flow path");
  assert.ok(topo.legendStates === 4, "topology situation legend states");
  assert.ok(topo.sysHealthOk >= 1 && topo.sysHealthValid, "topology situation health colors");
  await waitFor("!!document.querySelector('#map-topology .topo-flow.flowing')", 8000, "topology replay flow animation");
  const anchorParam = await evaluate("(() => { const el = document.querySelector('#map-topology .topo-node[data-node-type=\"anchor\"][data-route=\"touchpoint\"]'); if (!el) return ''; const p = el.getAttribute('data-param') || ''; el.dispatchEvent(new MouseEvent('click', { bubbles: true })); return p; })()");
  assert.ok(anchorParam, "topology anchor drilldown clickable");
  await sleep(350);
  assert.equal(await evaluate("location.hash"), "#/touchpoint/" + encodeURIComponent(anchorParam), "topology anchor drilldown route");
  await clickRoute("map", "");
  await waitFor("document.querySelector('#map-topology svg')", 10000, "map topology back after drilldown");
  await clickRoute("module", "events-funnel");
  assert.equal(await evaluate("document.getElementById('map-home-btn').hidden"), false, "map home shortcut visible off-map");
  await waitFor("document.getElementById('view-root').innerText.includes('已按敏感度摘要裁剪')", 15000, "alice S2 event trimmed notice");
  let txt = await pageText("#view-root");
  assert.ok(!txt.includes(FIX.eventSecret), "alice must not see S2 event secret");
  assert.ok((await pageText("#view-title")).includes("事件与漏斗") && txt.includes("L1 入口"), "events module content");
  await clickRoute("module", "orchestration");
  await waitFor("document.getElementById('view-root').innerText.includes('敏感度裁剪')", 15000, "alice S2 task trimmed row");
  await goHash("#/timeline/" + encodeURIComponent(FIX.taskS2));
  await waitFor("document.getElementById('view-root').innerText.includes('已裁剪')", 15000, "alice S2 timeline trimmed");
  txt = await pageText("#view-root");
  assert.ok(!txt.includes(FIX.secretParam) && !txt.includes("man-s2-ui"), "trimmed timeline must not leak secret params or manifest");
  assert.equal(await isDisabled("[data-action='readonly-check']"), true, "alice readonly check button must be disabled");
  await clickRoute("module", "situation-memory");
  await waitFor("document.getElementById('view-root').innerText.includes('敏感度裁剪')", 15000, "alice situation trimmed");
  txt = await pageText("#view-root");
  assert.ok(!txt.includes(FIX.situationSecret) && !txt.includes(FIX.eventSecret), "alice must not see S2 situation/event secrets");
  log("alice trimming and three-layer reads ok");
  await logout();

  await login(TOKENS.bob, "bob");
  await waitFor("document.querySelector('.map-screen')", 12000, "bob map screen");
  const alert1 = await createAlert("v2-ui live event");
  const liveTask = await waitTaskForAlert(alert1.alert.id, "waiting_approval");
  await waitFor("(() => { const el = document.querySelector('#map-ws-count'); return el && !el.innerText.includes('推送 0 条'); })()", 25000, "WSS push count");
  await waitFor("!!document.querySelector('#map-feed-body tr[data-feed-source=\"ws\"]')", 12000, "WSS live feed row");
  await waitFor("document.getElementById('view-root').innerText.includes('WSS 实时')", 12000, "map live label");
  await shot("02-map-live-wss.png");
  log("map WSS live feed ok");

  await goHash("#/todo/" + encodeURIComponent("approval:" + FIX.s2Approval));
  await waitFor("document.querySelector('[data-approval-id=\"" + FIX.s2Approval + "\"]')", 15000, "S2 approval brief");
  let cardTxt = await pageText('[data-approval-id="' + FIX.s2Approval + '"]');
  assert.ok(cardTxt.includes("已裁剪") || cardTxt.includes("break-glass"), "S2 approval must be shown trimmed");
  for (const secret of [FIX.v2Sum, FIX.v2Param, FIX.v2Digest]) {
    assert.ok(!cardTxt.includes(secret), "trimmed approval leaked " + secret);
  }
  assert.equal(await evaluate("document.querySelector('[data-approval-id=\"" + FIX.s2Approval + "\"] [data-action=\"approve\"]') === null"), true, "trimmed approval must not expose approve before break-glass");
  await shot("03-todo-s2-trimmed.png");
  assert.equal(await isDisabled("#break-glass-btn"), true, "break-glass requires reason");
  await fill("#break-glass-reason", "核对敏感工单参数与影响");
  assert.equal(await isDisabled("#break-glass-btn"), false, "break-glass enabled with reason");
  await click("#break-glass-btn");
  await waitFor("document.getElementById('view-root').innerText.includes(" + JSON.stringify(FIX.v2Sum) + ")", 12000, "break-glass reveal summary");
  let revealTxt = await pageText("#view-root");
  assert.ok(revealTxt.includes(FIX.v2Digest) && revealTxt.includes(FIX.v2Param) && revealTxt.includes("审计记录"), "break-glass reveal must include digest, params, audit id");
  await shot("04-todo-breakglass-revealed.png");
  await click('[data-approval-id="' + FIX.s2Approval + '"] [data-action="approve"]');
  await waitApi(async () => {
    const a = await findApproval(FIX.s2Approval);
    return a && a.status === "approved";
  }, 15000, "S2 approval approved after break-glass");
  await auditHas((r) => r.event_type === "approval" && r.decision === "break_glass_revealed" && String(r.detail || "").includes(FIX.s2Approval), "break-glass audit record");
  log("S2 approval break-glass reveal and approve ok");

  await goHash("#/todo/" + encodeURIComponent("approval:" + FIX.conflictApproval));
  await waitFor("document.querySelector('[data-approval-id=\"" + FIX.conflictApproval + "\"]')", 15000, "conflict approval brief");
  assert.equal(await isDisabled('[data-approval-id="' + FIX.conflictApproval + '"] [data-action="reject"]'), true, "reject must require reason");
  await fill("#approval-comment", "risk not accepted by oncall");
  assert.equal(await isDisabled('[data-approval-id="' + FIX.conflictApproval + '"] [data-action="reject"]'), false, "reject enabled after reason");
  await click('[data-approval-id="' + FIX.conflictApproval + '"] [data-action="reject"]');
  await waitApi(async () => {
    const a = await findApproval(FIX.conflictApproval);
    return a && a.status === "rejected";
  }, 15000, "approval rejected with reason");
  log("approval reject reason validation ok");

  await clickRoute("module", "approval");
  await waitFor("document.querySelector('[data-approval-id=\"" + FIX.expiredApproval + "\"]')", 15000, "expired approval listed");
  const expiredRowTxt = await pageText('[data-approval-id="' + FIX.expiredApproval + '"]');
  assert.ok(expiredRowTxt.includes("已过期"), "expired approval status must be visible");

  await goHash("#/timeline/" + encodeURIComponent(liveTask.task_id));
  await waitFor("document.querySelectorAll('.chain-rail .rail-node').length === 7", 15000, "timeline 7 stages");
  txt = await pageText("#view-root");
  for (const stage of ["事件", "漏斗", "任务", "审批", "命令", "回执", "对账"]) assert.ok(txt.includes(stage), "timeline missing stage " + stage);
  await shot("05-timeline-seven-stages.png");

  await clickRoute("touchpoint", TPID);
  await waitFor("document.getElementById('view-root').innerText.includes('身份、连接与租约')", 15000, "touchpoint detail");
  txt = await pageText("#view-root");
  for (const token of [TPID, "工具契约", "Skill 清单", "急停该星锚", "最近活动"]) assert.ok(txt.includes(token), "touchpoint detail missing " + token);
  await shot("06-touchpoint-detail.png");

  await clickRoute("module", "audit-evidence");
  await waitFor("document.querySelector('[data-chain-valid=\"true\"]')", 15000, "audit chain valid");
  await waitFor("document.getElementById('view-root').innerText.includes('审批揭示')", 12000, "break-glass audit visible");
  assert.ok((await pageText("#view-root")).includes("valid=true"), "audit page must show valid=true");
  await shot("07-audit-evidence.png");
  await logout();

  await login(TOKENS.sec, "sec.oncall");
  await waitFor("document.querySelector('.map-screen')", 12000, "sec map screen");
  await clickRoute("manage", "policy");
  await waitFor("document.getElementById('view-title').innerText.includes('管理 · 策略与触发')", 10000, "sec policy page");
  assert.equal(await evaluate("document.querySelector('[data-action=\"open-gate\"]') === null"), true, "security_oncall must not get gate controlled entry");
  await clickRoute("manage", "roles");
  await waitFor("document.getElementById('view-root').innerText.includes('角色矩阵')", 10000, "sec roles page");
  assert.ok((await pageText("#view-root")).includes("角色只读"), "roles page read-only banner");
  await clickRoute("manage", "ops-config");
  await waitFor("document.getElementById('view-root').innerText.includes('星锚接入')", 12000, "sec ops-config touchpoint access");
  txt = await pageText("#view-root");
  assert.ok(txt.includes("expected_touchpoints 白名单") && txt.includes(TPID), "ops-config must show whitelist and touchpoint status");
  assert.equal(await evaluate("document.querySelector('[data-action=\"open-gate\"]') === null"), true, "security_oncall must stay read-only on ops-config");
  await shot("08-manage-ops-touchpoint-access.png");
  for (const page of ["model", "budget", "assets"]) {
    await clickRoute("manage", page);
    await waitFor("document.getElementById('view-title').innerText.includes('管理 ·')", 8000, "sec manage " + page);
  }
  log("security_oncall read-only L3 and touchpoint access ok");
  await logout();

  await login(TOKENS.ops, "ops");
  await waitFor("document.querySelector('.map-screen')", 12000, "ops map screen");
  await goHash("#/timeline/" + encodeURIComponent(liveTask.task_id));
  await waitFor("document.querySelector('[data-action=\"readonly-check\"][data-task-id=\"" + liveTask.task_id + "\"]')", 15000, "readonly check button");
  await click('[data-action="readonly-check"][data-task-id="' + liveTask.task_id + '"]');
  await waitFor("document.getElementById('view-root').innerText.includes('只读核对完成')", 15000, "readonly check result");
  txt = await pageText("#view-root");
  assert.ok(txt.includes("memory_written") && txt.includes("false") && txt.includes(alert1.ticket.id), "readonly check result must show ticket and memory_written=false");
  const tkBefore = await getTicket(alert1.ticket.id);
  assert.ok(tkBefore.status === "open" && (!tkBefore.actions || tkBefore.actions.length === 0), "readonly check must not modify ticket");
  await shot("12-readonly-check.png");
  log("readonly get_ticket check ok");

  await clickRoute("todo", "");
  await waitFor("document.querySelector('[data-route=\"todo\"][data-param^=\"unknown:\"]')", 15000, "unknown queue item");
  await evaluate("(() => { const el = document.querySelector('[data-route=\"todo\"][data-param^=\"unknown:\"]'); el.scrollIntoView({block:'center'}); el.click(); return true; })()");
  await waitFor("document.querySelector('[data-action=\"takeover-resolve\"]')", 12000, "combined unknown action");
  assert.equal(await isDisabled('[data-action="takeover-resolve"]'), true, "combined unknown action requires reason");
  await fill("[data-unknown-reason]", "confirmed executed by ops");
  assert.equal(await isDisabled('[data-action="takeover-resolve"]'), false, "combined unknown action enabled");
  await shot("11-unknown-combined.png");
  await click('[data-action="takeover-resolve"]');
  await waitApi(async () => {
    const r = await api(TOKENS.ops, "GET", "/hub/v1/unknown");
    const rec = (r.data.unknown_queue || []).find((u) => u.task_id === FIX.taskUnknown);
    return rec && rec.status === "resolved_executed";
  }, 15000, "combined unknown resolved");
  await waitApi(async () => {
    const r = await api(TOKENS.ops, "GET", "/hub/v1/takeover");
    return (r.data.takeovers || []).length === 0;
  }, 12000, "combined takeover released");
  await auditHas((r) => r.event_type === "takeover" && r.decision === "taken_over" && r.task_id === FIX.taskUnknown, "combined takeover audit");
  await auditHas((r) => r.event_type === "reconcile" && r.decision === "resolved_executed" && r.task_id === FIX.taskUnknown, "unknown resolution audit");
  await auditHas((r) => r.event_type === "takeover" && r.decision === "released" && r.task_id === FIX.taskUnknown, "combined release audit");
  log("combined unknown takeover + resolution ok");

  await clickRoute("map", "");
  await waitFor("document.querySelector('.map-screen')", 10000, "ops map for estop");
  await click("#estop-open-btn");
  await waitFor("document.querySelector('.estop-modal')", 10000, "estop modal");
  assert.equal(await isDisabled("#estop-engage-btn"), true, "estop button disabled initially");
  await fill("#estop-reason", "v2-ui global drill");
  await evaluate("document.querySelector('#estop-ack').click()");
  await fill("#estop-confirm-phrase", "确认全局");
  assert.equal(await isDisabled("#estop-engage-btn"), true, "global estop requires exact confirmation phrase");
  await shot("09-estop-global-confirm.png");
  await fill("#estop-confirm-phrase", "确认全局急停");
  assert.equal(await isDisabled("#estop-engage-btn"), false, "global estop enabled with second confirmation");
  await click("#estop-engage-btn");
  await waitFor("!document.querySelector('.estop-modal')", 12000, "estop modal closed after engage");
  await waitFor("!document.getElementById('estop-banner').hidden && document.getElementById('estop-banner').innerText.includes('急停生效中')", 12000, "estop banner");
  await waitFor("document.getElementById('estop-banner').innerText.includes('v2-ui global drill')", 10000, "estop reason visible");
  await shot("10-estop-active-banner.png");
  await click("#estop-open-btn");
  await waitFor("document.querySelector('.estop-modal')", 10000, "estop modal reopen");
  await click('.active-estop [data-action="release-estop"][data-scope="global"]');
  await waitFor("document.getElementById('estop-banner').hidden", 12000, "global estop released");
  await evaluate("document.querySelector('[data-action=\"close-modal\"]')?.click()");
  await auditHas((r) => r.event_type === "estop" && r.decision === "engaged" && String(r.detail || "").includes("v2-ui global drill"), "global estop engaged audit");
  log("global estop strong confirm and release ok");

  await clickRoute("touchpoint", TPID);
  await waitFor("document.querySelector('[data-action=\"open-estop-touchpoint\"]')", 12000, "touchpoint estop quick entry");
  await click('[data-action="open-estop-touchpoint"]');
  await waitFor("document.querySelector('.estop-modal') && document.querySelector('.scope-card.selected')?.innerText.includes('星锚急停')", 10000, "touchpoint estop modal preselected");
  await fill("#estop-reason", "v2-ui touchpoint drill");
  await evaluate("document.querySelector('#estop-ack').click()");
  assert.equal(await isDisabled("#estop-confirm-phrase"), true, "local scope does not require global phrase");
  assert.equal(await isDisabled("#estop-engage-btn"), false, "touchpoint estop quick confirm enabled");
  await click("#estop-engage-btn");
  await waitFor("!document.querySelector('.estop-modal')", 12000, "touchpoint estop engaged");
  await waitFor("document.getElementById('estop-banner').innerText.includes('v2-ui touchpoint drill')", 12000, "touchpoint estop banner");
  await click("#estop-open-btn");
  await waitFor("document.querySelector('.estop-modal')", 10000, "estop modal for release");
  await click('.active-estop [data-action="release-estop"][data-scope="touchpoint"]');
  await waitFor("document.getElementById('estop-banner').hidden", 12000, "touchpoint estop released");
  await evaluate("document.querySelector('[data-action=\"close-modal\"]')?.click()");
  log("touchpoint quick estop ok");

  await clickRoute("manage", "policy");
  await waitFor("document.querySelector('[data-action=\"open-gate\"]')", 10000, "ops gate entry");
  await click('[data-action="open-gate"]');
  await waitFor("document.querySelector('.modal') && document.querySelector('.modal').innerText.includes('eval.Gate')", 10000, "gate modal");
  assert.ok((await pageText(".modal")).includes("受控入口"), "gate modal controlled entry text");
  await shot("13-gate-modal.png");
  await evaluate("document.querySelector('.modal [data-action=\"close-modal\"]')?.click()");

  await clickRoute("module", "audit-evidence");
  await waitFor("document.querySelector('[data-chain-valid=\"true\"]')", 15000, "ops audit chain valid");
  await waitFor("document.getElementById('audit-table-body').innerText.includes('结果判定：已执行')", 12000, "resolved audit visible");
  await waitFor("document.getElementById('audit-table-body').innerText.includes('审批揭示')", 12000, "break-glass audit visible");
  await shot("15-audit-chain.png");
  await logout();

  await login(TOKENS.auditor, "auditor.li");
  await waitFor("document.querySelector('.map-screen')", 12000, "auditor map screen");
  assert.ok((await pageText("#identity-chip")).includes("只读"), "auditor chip must show read-only");
  assert.equal(await isDisabled("#estop-open-btn"), true, "auditor estop button must be disabled");
  for (const route of [["map", ""], ["todo", ""], ["timeline", liveTask.task_id], ["touchpoint", TPID], ["module", "reconcile-unknown"], ["module", "audit-evidence"], ["module", "situation-memory"], ["module", "events-funnel"], ["manage", "policy"], ["manage", "roles"], ["manage", "ops-config"], ["manage", "model"], ["manage", "budget"], ["manage", "assets"]]) {
    if (route[0] === "map" || route[0] === "todo" || route[0] === "manage" || route[0] === "module") await clickRoute(route[0], route[1]);
    else if (route[0] === "timeline") await goHash("#/timeline/" + encodeURIComponent(route[1]));
    else await clickRoute("touchpoint", route[1]);
    await sleep(350);
    const count = await forbiddenWriteActionCount();
    assert.equal(count, 0, "auditor must not see write controls on " + route.join("/") + " count=" + count);
    assert.ok((await pageText("#view-root")).includes("只读"), "auditor view must show read-only banner on " + route.join("/"));
  }
  await clickRoute("module", "audit-evidence");
  await waitFor("document.querySelector('[data-chain-valid=\"true\"]')", 12000, "auditor audit chain valid");
  await shot("14-auditor-readonly.png");
  assert.equal(await evaluate("document.querySelector('.estop-modal') === null"), true, "auditor cannot open estop modal");
  log("auditor read-only view and zero write entries ok");
  await logout();

  const tokenResp = await fetchWithTimeout(TOKEN_URL, {}, 15000);
  const tokenJson = await tokenResp.json();
  await fill("#login-base", HUB_BASE);
  await fill("#login-token", tokenJson.token);
  await click("#login-btn");
  await waitFor("!document.getElementById('login-error').hidden && (document.getElementById('login-error').innerText.includes('认证失败') || document.getElementById('login-error').innerText.includes('会话已失效'))", 12000, "expired token login rejected");
  log("expired token login handling ok");

  assert.equal(cspViolations.length, 0, "CSP violations: " + JSON.stringify(cspViolations));
  assert.equal(pageErrors.filter((e) => !String(e).includes("Failed to load resource") && !String(e).includes("favicon")).length, 0, "page errors: " + JSON.stringify(pageErrors));
  const allowedOrigin = new URL(HUB_BASE).origin;
  for (const req of requests) {
    if (req.url.startsWith("file://") || req.url.startsWith("data:") || req.url.startsWith("about:")) continue;
    const u = new URL(req.url);
    const isWs = u.protocol === "ws:" || u.protocol === "wss:";
    const origin = (isWs ? (u.protocol === "wss:" ? "https://" : "http://") + u.host : u.origin);
    assert.equal(origin, allowedOrigin, "console must only contact hub origin, saw " + req.url);
  }
  assert.ok(CONSOLE_URL.endsWith("/console/"));
  log("no external requests, no CSP violations");
  console.log("UI E2E PASS");
}

let exitCode = 0;
try {
  await run();
} catch (err) {
  console.error("[ui-e2e] FAILED: " + (err && err.stack ? err.stack : String(err)));
  console.error("[ui-e2e] pageErrors: " + JSON.stringify(pageErrors.slice(0, 8)));
  console.error("[ui-e2e] cspViolations: " + JSON.stringify(cspViolations.slice(0, 8)));
  try {
    console.error("[ui-e2e] loginError: " + await pageText("#login-error"));
  } catch (err2) {
    void err2;
  }
  exitCode = 1;
} finally {
  killBrowser();
}
process.exit(exitCode);
