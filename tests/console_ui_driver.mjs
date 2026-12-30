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
  dave: ENV.MS07_TOKEN_DAVE,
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

const WATCHDOG_MS = 290000;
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
let fetchStub = null;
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
    if (msg.method === "Fetch.requestPaused") {
      const p = msg.params || {};
      const url = p.request && p.request.url ? p.request.url : "";
      const hit = fetchStub && fetchStub.match && url.indexOf(fetchStub.match) >= 0;
      const body = hit ? JSON.stringify(fetchStub.body) : "";
      const replyId = ++msgId;
      if (hit) {
        ws.send(JSON.stringify({ id: replyId, method: "Fetch.fulfillRequest", params: { requestId: p.requestId, responseCode: 200, responseHeaders: [{ name: "Content-Type", value: "application/json" }], body: Buffer.from(body).toString("base64") } }));
      } else {
        ws.send(JSON.stringify({ id: replyId, method: "Fetch.continueRequest", params: { requestId: p.requestId } }));
      }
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


const CONTRAST_EXPR = "(() => {\n  const parse = (str) => {\n    const m = String(str || \"\").match(/rgba?\\(([^)]+)\\)/);\n    if (!m) return null;\n    const p = m[1].split(/[,\\s/]+/).filter(Boolean).map(Number);\n    return { r: p[0], g: p[1], b: p[2], a: p.length > 3 ? p[3] : 1 };\n  };\n  const blend = (fg, bg) => {\n    const a = fg.a + bg.a * (1 - fg.a);\n    if (a <= 0) return { r: 255, g: 255, b: 255, a: 1 };\n    return { r: (fg.r * fg.a + bg.r * bg.a * (1 - fg.a)) / a, g: (fg.g * fg.a + bg.g * bg.a * (1 - fg.a)) / a, b: (fg.b * fg.a + bg.b * bg.a * (1 - fg.a)) / a, a };\n  };\n  const lum = (c) => {\n    const f = (v) => { v /= 255; return v <= 0.03928 ? v / 12.92 : Math.pow((v + 0.055) / 1.055, 2.4); };\n    return 0.2126 * f(c.r) + 0.7152 * f(c.g) + 0.0722 * f(c.b);\n  };\n  const ratio = (a, b) => { const la = lum(a), lb = lum(b); const hi = Math.max(la, lb), lo = Math.min(la, lb); return (hi + 0.05) / (lo + 0.05); };\n  const hex = (c) => \"#\" + [c.r, c.g, c.b].map((v) => Math.round(v).toString(16).padStart(2, \"0\")).join(\"\");\n  const DARK = { r: 13, g: 23, b: 39, a: 1 };\n  const PAGE = { r: 245, g: 246, b: 248, a: 1 };\n  const flatten = (el) => {\n    const chain = [];\n    let cur = el;\n    while (cur && cur.nodeType === 1) { chain.push(cur); cur = cur.parentElement; }\n    let acc = el.closest(\".map-board\") || el.closest(\".topo-node\") ? DARK : PAGE;\n    for (let i = chain.length - 1; i >= 0; i -= 1) {\n      const node = chain[i];\n      if (node.classList && node.classList.contains(\"map-board\")) { acc = DARK; continue; }\n      const bc = parse(getComputedStyle(node).backgroundColor);\n      if (bc && bc.a > 0) acc = blend(bc, acc);\n    }\n    return acc;\n  };\n  const skip = (el) => {\n    if (!el || el.nodeType !== 1) return true;\n    if (el.closest(\"[hidden]\") || el.closest(\"[aria-hidden='true']\")) return true;\n    if (el.matches(\":disabled\") || el.closest(\"button:disabled, input:disabled, select:disabled, textarea:disabled\")) return true;\n    const cs = getComputedStyle(el);\n    if (cs.display === \"none\" || cs.visibility === \"hidden\" || Number(cs.opacity) < 0.05) return true;\n    const r = el.getBoundingClientRect();\n    if (r.width < 1 || r.height < 1 || r.bottom < 0 || r.right < 0 || r.top > innerHeight || r.left > innerWidth) return true;\n    return false;\n  };\n  const text = [];\n  const svg = [];\n  const seen = new Set();\n  for (const el of Array.from(document.querySelectorAll(\"body *\"))) {\n    if (el.closest(\"svg\")) continue;\n    if (el.tagName === \"SCRIPT\" || el.tagName === \"STYLE\") continue;\n    const direct = Array.from(el.childNodes).filter((n) => n.nodeType === 3 && n.textContent.trim().length > 0).map((n) => n.textContent.trim()).join(\" \");\n    if (!direct || skip(el)) continue;\n    const cs = getComputedStyle(el);\n    const fg0 = parse(cs.color);\n    if (!fg0 || fg0.a < 0.05) continue;\n    const bg = flatten(el);\n    const fg = blend(fg0, bg);\n    const cr = ratio(fg, bg);\n    const fs = parseFloat(cs.fontSize);\n    const fw = Number(cs.fontWeight) || 400;\n    const need = (fs >= 24 || (fs >= 18.66 && fw >= 700)) ? 3 : 4.5;\n    if (cr + 0.005 < need) {\n      const sig = el.tagName + \".\" + String(el.className || \"\").slice(0, 40) + \"|\" + cs.color + \"|\" + hex(bg) + \"|\" + need;\n      if (!seen.has(sig)) { seen.add(sig); text.push({ text: direct.slice(0, 24), cls: String(el.className || \"\").slice(0, 40), color: cs.color, bg: hex(bg), cr: Math.round(cr * 100) / 100, need, fs }); }\n    }\n  }\n  const addSvg = (name, fg, bg, need) => {\n    if (!fg || !bg) return;\n    const cr = ratio(fg, bg);\n    if (cr + 0.005 < need) svg.push({ name, fg: hex(fg), bg: hex(bg), cr: Math.round(cr * 100) / 100, need });\n  };\n  const addSvgHex = (name, fgHex, bg, need) => {\n    const fg = parse(\"rgb(\" + [1, 3, 5].map((i) => parseInt(fgHex.slice(i, i + 2), 16)).join(\",\") + \")\");\n    addSvg(name, fg, bg, need);\n  };\n  const root = document.getElementById(\"map-topology-svg\");\n  if (root) {\n    for (const node of Array.from(document.querySelectorAll(\"#map-topology .topo-node\"))) {\n      const boxEl = node.querySelector(\".topo-box\");\n      if (!boxEl) continue;\n      const bcs = getComputedStyle(boxEl);\n      const fill = parse(bcs.fill);\n      const stroke = parse(bcs.stroke);\n      const ntype = node.getAttribute(\"data-node-type\");\n      for (const sel of [\".topo-title\", \".topo-line\", \".topo-state\"]) {\n        const t = node.querySelector(sel);\n        if (t) addSvg(\"node\" + sel + \":\" + ntype, parse(getComputedStyle(t).fill), fill, 4.5);\n      }\n      const badge = node.querySelector(\".topo-badge\");\n      const badgeBg = node.querySelector(\".topo-badge-bg\");\n      if (badge && badgeBg) addSvg(\"badge:\" + ntype, parse(getComputedStyle(badge).fill), parse(getComputedStyle(badgeBg).fill), 4.5);\n      const anom = node.querySelector(\".topo-anom-t\");\n      const anomBg = node.querySelector(\".topo-anom-bg\");\n      if (anom && anomBg) addSvg(\"anom:\" + ntype, parse(getComputedStyle(anom).fill), parse(getComputedStyle(anomBg).fill), 4.5);\n      addSvg(\"stroke-fill:\" + ntype, stroke, fill, 3);\n      addSvg(\"stroke-board:\" + ntype, stroke, DARK, 3);\n      const glyph = node.querySelector(\".topo-glyph\");\n      if (glyph) {\n        const gcs = getComputedStyle(glyph);\n        const gf = parse(gcs.fill);\n        const gs = parse(gcs.stroke);\n        const use = gf && gf.a > 0 ? gf : gs;\n        addSvg(\"glyph:\" + ntype, use, fill, 3);\n        addSvg(\"glyph-board:\" + ntype, use, DARK, 3);\n      }\n    }\n    for (const edge of Array.from(document.querySelectorAll(\"#map-topology .topo-edge\"))) addSvg(\"edge:\" + edge.getAttribute(\"data-edge-type\"), parse(getComputedStyle(edge).stroke), DARK, 3);\n    const legend = document.querySelector(\".map-legend\");\n    if (legend) {\n      const lbg = blend(parse(getComputedStyle(legend).backgroundColor) || { r: 13, g: 24, b: 42, a: 0.9 }, DARK);\n      for (const item of Array.from(legend.querySelectorAll(\".map-legend-item\"))) addSvg(\"legend-text:\" + item.textContent, parse(getComputedStyle(item).color), lbg, 4.5);\n      for (const g of Array.from(legend.querySelectorAll(\".lg-glyph\"))) {\n        const cs = getComputedStyle(g);\n        const fg = parse(cs.backgroundColor);\n        const use = fg && fg.a > 0 ? fg : parse(cs.borderBottomColor);\n        addSvg(\"legend-glyph:\" + g.getAttribute(\"data-health\"), use, lbg, 3);\n      }\n    }\n  }\n  return { text: text.slice(0, 12), svg: svg.slice(0, 12) };\n})()";
async function expectNoContrastIssues(label) {
  const res = await evaluate(CONTRAST_EXPR);
  assert.equal(res.text.length, 0, label + " text contrast failures: " + JSON.stringify(res.text.slice(0, 4)));
  assert.equal(res.svg.length, 0, label + " svg contrast failures: " + JSON.stringify(res.svg.slice(0, 4)));
  log("contrast AA ok: " + label);
}

async function setViewport(width, height) {
  await send("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 1, mobile: false });
  await sleep(320);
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

async function installHubProbe() {
  await evaluate("(() => { if (window.__ms07HubProbe) return true; const orig = window.fetch.bind(window); const probe = { inflight: 0, lastDone: Date.now() }; window.__ms07HubProbe = probe; window.fetch = (...args) => { const input = args[0]; const url = typeof input === 'string' ? input : ((input && input.url) || ''); const tracked = url.indexOf('/hub/v1/') >= 0; if (tracked) probe.inflight += 1; return orig(...args).finally(() => { if (tracked) { probe.inflight -= 1; probe.lastDone = Date.now(); } }); }; return true; })()");
}

async function waitAppIdle(timeoutMs, desc) {
  await waitFor("(() => { const el = document.getElementById('app-view'); return !el || (el.dataset.refreshing === 'false' && el.dataset.busy === 'false'); })()", timeoutMs || 10000, desc || "app idle");
}

async function waitHubQuiet(quietMs, desc) {
  await waitFor("window.__ms07HubProbe && window.__ms07HubProbe.inflight === 0 && (Date.now() - window.__ms07HubProbe.lastDone) >= " + quietMs, 15000, desc || "hub background refresh quiescent");
}

async function quiesceAutoRefresh() {
  await ensureAutoRefresh(false);
  await waitAppIdle(10000, "app idle before decision");
  await waitHubQuiet(250, "hub background refresh quiescent before decision");
}

async function openFreshTabCheck(url) {
  const resp = await fetchWithTimeout("http://127.0.0.1:" + CDP_PORT + "/json/new?" + encodeURIComponent(url), { method: "PUT" }, 10000);
  assert.equal(resp.status, 200, "fresh tab target created");
  const target = await resp.json();
  const tabWs = new WebSocket(target.webSocketDebuggerUrl);
  await new Promise((resolve, reject) => {
    tabWs.onopen = () => resolve();
    tabWs.onerror = () => reject(new Error("fresh tab cdp connect failed"));
  });
  let tabId = 0;
  const tabPending = new Map();
  tabWs.onmessage = (ev) => {
    let m;
    try { m = JSON.parse(ev.data); } catch (err) { return; }
    if (!m.id) return;
    const p = tabPending.get(m.id);
    if (!p) return;
    tabPending.delete(m.id);
    if (m.error) p.reject(new Error(JSON.stringify(m.error)));
    else p.resolve(m.result || {});
  };
  const sendTab = (method, params) => new Promise((resolve, reject) => {
    const id = ++tabId;
    tabPending.set(id, { resolve, reject });
    tabWs.send(JSON.stringify({ id, method, params: params || {} }));
  });
  const evalTab = async (expression) => {
    const r = await sendTab("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true });
    return r.result ? r.result.value : undefined;
  };
  try {
    let tabState = null;
    const deadline = Date.now() + 15000;
    while (Date.now() < deadline) {
      try {
        tabState = await evalTab("(() => { const lv = document.getElementById('login-view'); const av = document.getElementById('app-view'); return { ready: document.readyState === 'complete', loginVisible: Boolean(lv && !lv.hidden), appVisible: Boolean(av && !av.hidden), stored: sessionStorage.getItem('dubhe.console.session') }; })()");
        if (tabState && tabState.ready && tabState.loginVisible && !tabState.appVisible) break;
      } catch (err) {
        void err;
      }
      await sleep(150);
    }
    assert.ok(tabState && tabState.ready && tabState.loginVisible && !tabState.appVisible, "new tab must require login: " + JSON.stringify(tabState));
    assert.equal(tabState.stored, null, "new tab sessionStorage must start empty");
    log("fresh tab requires login ok");
  } finally {
    try { tabWs.close(); } catch (err) { void err; }
    try { await fetchWithTimeout("http://127.0.0.1:" + CDP_PORT + "/json/close/" + target.id, {}, 5000); } catch (err) { void err; }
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
  await waitAppIdle(12000, "app idle after login");
}

async function logout() {
  await click("#logout-btn");
  await waitFor("!document.getElementById('login-view').hidden && document.getElementById('app-view').hidden", 10000, "logged out");
  const remaining = await evaluate("sessionStorage.getItem('dubhe.console.session')");
  assert.equal(remaining, null, "logout must clear sessionStorage");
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
  await installHubProbe();

  await login(TOKENS.alice, "alice");
  await waitFor("document.querySelector('.map-screen')", 12000, "alice map screen");
  const storedBeforeReload = await evaluate("(() => { const raw = sessionStorage.getItem('dubhe.console.session'); let parsed = null; try { parsed = raw ? JSON.parse(raw) : null; } catch (err) { parsed = null; } return { raw: Boolean(raw), hasToken: Boolean(parsed && parsed.token), localRaw: localStorage.getItem('dubhe.console.session') }; })()");
  assert.ok(storedBeforeReload.raw && storedBeforeReload.hasToken, "login must persist session in sessionStorage");
  assert.equal(storedBeforeReload.localRaw, null, "session token must not be written to localStorage");
  await send("Page.reload");
  await waitFor("document.readyState === 'complete'", 15000, "page reload complete");
  await waitFor("document.getElementById('app-view') && !document.getElementById('app-view').hidden && document.getElementById('identity-chip').innerText.includes('alice')", 20000, "session restored after reload");
  await waitFor("document.querySelector('#ws-status.connected')", 10000, "ws connected after reload");
  await waitFor("document.querySelector('.map-screen')", 12000, "map after reload");
  assert.equal(await evaluate("document.getElementById('login-view').hidden"), true, "login view stays hidden after reload");
  await sleep(350);
  await waitAppIdle(15000, "app idle after reload");
  await installHubProbe();
  await shot("22-session-restored.png");
  await openFreshTabCheck(CONSOLE_URL);
  await waitFor("document.querySelector('#ws-status.connected')", 10000, "main tab stays connected after new tab check");
  log("sessionStorage refresh persistence ok");
  let mapTxt = await pageText("#view-root");
  assert.ok(mapTxt.includes("L1 · 总图大屏") && mapTxt.includes("运行时事件流"), "map L1 header");
  assert.ok(mapTxt.includes(TPID), "map must include registered touchpoint: " + mapTxt.slice(0, 800));
  assert.ok(mapTxt.includes("系统边界") && mapTxt.includes("星核 CORE"), "map static topology must always render");
  assert.ok(mapTxt.includes("态势快照") && mapTxt.includes("星锚连接") && mapTxt.includes("星桥连接") && mapTxt.includes("漏斗状态") && mapTxt.includes("最近事件回放"), "map silent snapshot cards");
  assert.equal(await evaluate("document.querySelectorAll('#map-snapshot .snap-card').length"), 5, "map must render 5 silent snapshot cards");
  assert.ok(mapTxt.includes("实时流静默中") && mapTxt.includes("最近事件 ↓"), "map silent-state guidance");
  assert.equal(await evaluate("location.hash"), "#/map", "default landing route must be L1 map");
  await waitFor("document.getElementById('core-identity') && document.getElementById('core-identity').dataset.coreId && document.getElementById('core-identity').innerText.includes('星核')", 12000, "current core identity chip");
  await waitFor("document.querySelectorAll('#map-topology .topo-node[data-node-type=\"session\"]').length >= 1", 12000, "topology gateway session");
  const topo = await evaluate("(() => { const q = (sel) => document.querySelectorAll(sel); const sys = Array.from(q('#map-topology .topo-node[data-node-type=\"system\"]')); const pal = { ok: 'rgb(52, 168, 119)', anomaly: 'rgb(216, 84, 84)', stale: 'rgb(208, 156, 60)', isolated: 'rgb(154, 123, 224)' }; return { svg: q('#map-topology svg').length, core: q('#map-topology .topo-node[data-node-type=\"core\"]').length, anchors: q('#map-topology .topo-node[data-node-type=\"anchor\"]').length, systems: sys.length, gateway: q('#map-topology .topo-node[data-node-type=\"gateway\"]').length, sessions: q('#map-topology .topo-node[data-node-type=\"session\"]').length, south: q('#map-topology .topo-edge[data-edge-type=\"south\"]').length, north: q('#map-topology .topo-edge[data-edge-type=\"north\"]').length, northFlow: q('#map-topology .topo-flow[data-edge-type=\"north\"]').length, legendStates: q('.map-legend [data-health]').length, overlap: document.getElementById('map-topology') ? document.getElementById('map-topology').dataset.overlap : '', glyphNodes: q('#map-topology .topo-node .topo-glyph').length, allNodes: q('#map-topology .topo-node').length, legendGlyphs: q('.map-legend .lg-glyph[data-health]').length, sysHealthOk: sys.filter((n) => n.getAttribute('data-health') === 'ok').length, sysHealthValid: sys.every((n) => { const st = n.getAttribute('data-health'); const box = n.querySelector('.topo-box'); return Boolean(pal[st]) && box && getComputedStyle(box).stroke === pal[st] && /^\\d+$/.test(n.getAttribute('data-anomalies') || ''); }) }; })()");
  assert.ok(topo.svg === 1 && topo.core === 1, "topology svg and core node");
  assert.ok(topo.anchors >= 2 && topo.systems >= 2, "topology anchor and system nodes");
  assert.equal(topo.gateway, 1, "topology gateway node");
  assert.ok(topo.sessions >= 1, "topology gateway session node");
  assert.ok(topo.south >= 4, "topology southbound edges");
  assert.ok(topo.north >= 1 && topo.northFlow >= 1, "topology northbound edge and flow path");
  assert.ok(topo.legendStates === 4, "topology situation legend states");
  assert.equal(topo.overlap, "0", "topology layout must not overlap nodes");
  assert.ok(topo.allNodes >= 6 && topo.glyphNodes === topo.allNodes, "every topology node must carry a health shape glyph");
  assert.equal(topo.legendGlyphs, 4, "legend must render four shape glyphs for non-color state identification");
  assert.ok(topo.sysHealthOk >= 1 && topo.sysHealthValid, "topology situation health colors");
  const typo = await evaluate("(() => { const rs = getComputedStyle(document.documentElement); const v = (n) => rs.getPropertyValue(n).trim(); const body = getComputedStyle(document.body); const title = document.getElementById('view-title'); const snap = document.querySelector('.snap-v'); const line = document.querySelector('#map-topology .topo-line'); const cardSub = document.querySelector('.card-sub'); const okBox = document.querySelector('#map-topology .topo-node.health-ok:not(.flowing) .topo-box'); let anomalyGlow = false; let reducedRule = false; for (const sh of document.styleSheets) { let rules = []; try { rules = sh.cssRules; } catch (err) { continue; } for (const r of rules) { const t = r.cssText || ''; if (t.includes('.topo-node.health-anomaly .topo-box') && t.includes('drop-shadow')) anomalyGlow = true; if (t.includes('prefers-reduced-motion')) reducedRule = true; } } return { fontSans: v('--font-sans'), fontMono: v('--font-mono'), fsDisplay: v('--fs-display'), fsTitle: v('--fs-title'), fsBody: v('--fs-body'), fsMeta: v('--fs-meta'), space: v('--space-8'), radius: v('--radius-md'), borderW: v('--border-w'), shadowCard: v('--shadow-card'), shadowOverlay: v('--shadow-overlay'), durFast: v('--dur-fast'), ease: v('--ease-standard'), focusRing: v('--focus-ring'), bodyFont: body.fontFamily, bodySize: body.fontSize, bodyLine: body.lineHeight, bodyTrack: body.letterSpacing, bodyNum: body.fontVariantNumeric, titleSize: title ? getComputedStyle(title).fontSize : '', snapSize: snap ? getComputedStyle(snap).fontSize : '', snapNum: snap ? getComputedStyle(snap).fontVariantNumeric : '', lineSize: line ? getComputedStyle(line).fontSize : '', cardSubSize: cardSub ? getComputedStyle(cardSub).fontSize : '', okFilter: okBox ? getComputedStyle(okBox).filter : '', anomalyGlow: anomalyGlow, reducedRule: reducedRule }; })()");
  assert.ok(typo.fontSans.includes("Segoe UI") && typo.fontSans.includes("PingFang SC") && typo.fontSans.indexOf("Segoe UI") < typo.fontSans.indexOf("PingFang SC"), "font stack must prefer Segoe UI for Latin and fall back to PingFang SC for CJK: " + typo.fontSans);
  assert.ok(typo.fontMono.includes("Cascadia Mono"), "mono stack missing Cascadia Mono");
  assert.ok(typo.fsDisplay === "26px" && typo.fsTitle === "17px" && typo.fsBody === "13px" && typo.fsMeta === "11px", "four-level font scale tokens: " + JSON.stringify(typo).slice(0, 300));
  assert.ok(typo.space === "8px" && typo.radius === "8px" && typo.borderW === "1px" && typo.shadowCard === "none" && typo.shadowOverlay.includes("rgba") && typo.durFast === "120ms" && typo.ease.includes("cubic-bezier") && typo.focusRing, "design tokens for space/radius/border/shadow/motion/focus: " + JSON.stringify(typo).slice(0, 400));
  assert.ok(typo.bodyFont.includes("Segoe UI") && typo.bodySize === "13px" && Math.abs(parseFloat(typo.bodyLine) - 20.15) < 0.6 && typo.bodyNum.includes("tabular-nums"), "body typography uses CJK line-height and tabular numerals: " + JSON.stringify(typo).slice(0, 300));
  assert.ok(typo.titleSize === "17px" && typo.snapSize === "26px" && typo.snapNum.includes("tabular-nums") && typo.lineSize === "11px" && typo.cardSubSize === "11px", "computed font scale and tabular numbers: " + JSON.stringify(typo).slice(0, 300));
  assert.ok(typo.anomalyGlow && typo.reducedRule && (typo.okFilter === "" || typo.okFilter === "none"), "map hierarchy rules and reduced-motion rule present: " + JSON.stringify(typo).slice(0, 300));
  const labelFit = await evaluate("(() => { const bad = []; for (const node of document.querySelectorAll('#map-topology .topo-node')) { const box = node.querySelector('.topo-box'); if (!box) continue; const bx = Number(box.getAttribute('x')); const bw = Number(box.getAttribute('width')); const by = Number(box.getAttribute('y')); const bh = Number(box.getAttribute('height')); for (const t of node.querySelectorAll('.topo-title, .topo-line')) { const b = t.getBBox(); if (b.x < bx + 5 || b.x + b.width > bx + bw - 4 || b.y < by + 2 || b.y + b.height > by + bh - 1) { bad.push({ node: node.getAttribute('data-node-type') + ':' + node.getAttribute('data-node-id'), text: t.textContent, left: Math.round(b.x - bx), right: Math.round(bx + bw - (b.x + b.width)), w: Math.round(b.width) }); } } } return bad.slice(0, 8); })()");
  assert.equal(labelFit.length, 0, "topology labels must stay inside node boxes: " + JSON.stringify(labelFit));
  await expectNoContrastIssues("map");
  await sleep(2800);
  const silentMap = await evaluate("(() => { const fs = document.getElementById('map-flow-status'); return { flowing: document.querySelectorAll('#map-topology .flowing').length, active: fs ? fs.dataset.active : '', silent: fs ? fs.dataset.silent : '', source: fs ? (fs.dataset.source || '') : '', replay: fs ? fs.dataset.replay : '', text: fs ? fs.innerText : '' }; })()");
  assert.equal(silentMap.flowing, 0, "replay off with no new events must keep topology static: " + JSON.stringify(silentMap));
  assert.ok(silentMap.active === "false" && silentMap.silent === "true" && silentMap.source === "" && silentMap.replay === "false", "replay off silent map status: " + JSON.stringify(silentMap));
  assert.ok(silentMap.text.includes("实时静默"), "silent map flow label: " + JSON.stringify(silentMap));
  log("silent map has no decorative flow loop: " + JSON.stringify(silentMap));
  await evaluate("if (document.activeElement) document.activeElement.blur();");
  await send("Input.dispatchKeyEvent", { type: "keyDown", key: "Tab", code: "Tab", windowsVirtualKeyCode: 9 });
  await send("Input.dispatchKeyEvent", { type: "keyUp", key: "Tab", code: "Tab", windowsVirtualKeyCode: 9 });
  await sleep(160);
  const focusInfo = await evaluate("(() => { const el = document.activeElement; const cs = el ? getComputedStyle(el) : null; return { fv: el ? el.matches(':focus-visible') : false, style: cs ? cs.outlineStyle : '', width: cs ? parseFloat(cs.outlineWidth) : 0, color: cs ? cs.outlineColor : '' }; })()");
  assert.ok(focusInfo.fv && focusInfo.style === "solid" && focusInfo.width >= 2 && focusInfo.color !== "rgba(0, 0, 0, 0)", "keyboard focus-visible must show unified ring: " + JSON.stringify(focusInfo));
  await evaluate("if (document.activeElement) document.activeElement.blur();");
  await send("Emulation.setEmulatedMedia", { features: [{ name: "prefers-reduced-motion", value: "reduce" }] });
  await sleep(180);
  const reducedMotion = await evaluate("(() => { const flow = document.querySelector('#map-topology .topo-flow.flowing'); const live = document.querySelector('.map-live i'); return { media: matchMedia('(prefers-reduced-motion: reduce)').matches, flow: flow ? getComputedStyle(flow).animationName : 'absent', live: live ? getComputedStyle(live).animationName : 'absent', trans: parseFloat(getComputedStyle(document.getElementById('manual-refresh')).transitionDuration) }; })()");
  assert.ok(reducedMotion.media && (reducedMotion.flow === "none" || reducedMotion.flow === "absent") && reducedMotion.live === "none" && reducedMotion.trans <= 0.001, "prefers-reduced-motion must disable map motion: " + JSON.stringify(reducedMotion));
  await send("Emulation.setEmulatedMedia", { features: [] });
  await sleep(150);
  log("focus-visible and reduced-motion ok");
  const anchorParam = await evaluate("(() => { const el = document.querySelector('#map-topology .topo-node[data-node-type=\"anchor\"][data-route=\"touchpoint\"]'); if (!el) return ''; const p = el.getAttribute('data-param') || ''; el.dispatchEvent(new MouseEvent('click', { bubbles: true })); return p; })()");
  assert.ok(anchorParam, "topology anchor drilldown clickable");
  await sleep(350);
  assert.equal(await evaluate("location.hash"), "#/touchpoint/" + encodeURIComponent(anchorParam), "topology anchor drilldown route");
  await clickRoute("map", "");
  await waitFor("document.querySelector('#map-topology svg')", 10000, "map topology back after drilldown");
  await setViewport(390, 844);
  await sleep(350);
  const narrow = await evaluate("(() => ({ docW: document.documentElement.scrollWidth, winW: window.innerWidth, topo: !!document.querySelector('#map-topology svg'), core: !!document.getElementById('core-identity') && !document.getElementById('core-identity').hidden }))()");
  assert.ok(narrow.topo && narrow.core, "narrow viewport keeps topology and core identity: " + JSON.stringify(narrow));
  assert.ok(narrow.docW <= narrow.winW + 1, "narrow viewport must not overflow horizontally: " + JSON.stringify(narrow));
  await setViewport(1440, 1020);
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
  const approveHashBefore = await evaluate("location.hash");
  await quiesceAutoRefresh();
  await click('[data-approval-id="' + FIX.s2Approval + '"] [data-action="approve"]');
  await waitApi(async () => {
    const a = await findApproval(FIX.s2Approval);
    return a && a.status === "approved";
  }, 15000, "S2 approval approved after break-glass");
  await auditHas((r) => r.event_type === "approval" && r.decision === "break_glass_revealed" && String(r.detail || "").includes(FIX.s2Approval), "break-glass audit record");
  await waitFor("location.hash !== " + JSON.stringify(approveHashBefore), 15000, "todo auto-advance after approve");
  await waitFor("document.querySelector('#todo-queue-status') && document.querySelector('.queue-item.active') && (document.querySelector('.queue-item.active').dataset.param || '') !== " + JSON.stringify("approval:" + FIX.s2Approval), 15000, "next todo item focused");
  const afterApproveKey = await evaluate("(() => { const el = document.querySelector('.queue-item.active'); return el ? el.dataset.param || '' : ''; })()");
  assert.ok(afterApproveKey && afterApproveKey !== "approval:" + FIX.s2Approval, "auto-advance should focus next todo item, got " + afterApproveKey);
  await ensureAutoRefresh(true);
  await shot("19-todo-auto-advance.png");
  log("approval auto-advance after approve ok");

  await goHash("#/todo/" + encodeURIComponent("approval:" + FIX.conflictApproval));
  await waitFor("document.querySelector('[data-approval-id=\"" + FIX.conflictApproval + "\"]')", 15000, "conflict approval brief");
  assert.equal(await isDisabled('[data-approval-id="' + FIX.conflictApproval + '"] [data-action="reject"]'), true, "reject must require reason");
  await fill("#approval-comment", "risk not accepted by oncall");
  assert.equal(await isDisabled('[data-approval-id="' + FIX.conflictApproval + '"] [data-action="reject"]'), false, "reject enabled after reason");
  await quiesceAutoRefresh();
  await click('[data-approval-id="' + FIX.conflictApproval + '"] [data-action="reject"]');
  await waitApi(async () => {
    const a = await findApproval(FIX.conflictApproval);
    return a && a.status === "rejected";
  }, 15000, "approval rejected with reason");
  await waitFor("document.querySelector('[data-todo-notice=\"advance\"]') && document.querySelector('.queue-item.active') && (document.querySelector('.queue-item.active').dataset.param || '') !== " + JSON.stringify("approval:" + FIX.conflictApproval), 15000, "todo auto-advance after reject");
  await ensureAutoRefresh(true);
  log("approval reject reason validation and auto-advance ok");

  await clickRoute("module", "approval");
  await waitFor("document.querySelector('[data-approval-id=\"" + FIX.expiredApproval + "\"]')", 15000, "expired approval listed");
  const expiredRowTxt = await pageText('[data-approval-id="' + FIX.expiredApproval + '"]');
  assert.ok(expiredRowTxt.includes("已过期"), "expired approval status must be visible");

  await goHash("#/timeline/" + encodeURIComponent(liveTask.task_id));
  await waitFor("document.querySelectorAll('.chain-rail .rail-node').length === 7", 15000, "timeline 7 stages");
  await expectNoContrastIssues("timeline");
  txt = await pageText("#view-root");
  for (const stage of ["事件", "漏斗", "任务", "审批", "命令", "回执", "对账"]) assert.ok(txt.includes(stage), "timeline missing stage " + stage);
  await shot("05-timeline-seven-stages.png");

  await clickRoute("touchpoint", TPID);
  await waitFor("document.getElementById('view-root').innerText.includes('身份、连接与租约')", 15000, "touchpoint detail");
  txt = await pageText("#view-root");
  for (const token of [TPID, "工具契约", "Skill 清单", "急停该星锚", "最近活动"]) assert.ok(txt.includes(token), "touchpoint detail missing " + token);
  await expectNoContrastIssues("touchpoint");
  await shot("06-touchpoint-detail.png");
  const rejectStubTime = Date.now() - 30000;
  const stubTp = "tp-stub-ui";
  const makeRegistryStub = (connected) => ({
    touchpoints: connected === null ? [] : [{ touchpoint_id: stubTp, connected, builtin: false, kind: "external", owner_dept: "it-ops", scope: "dept-private", tools: [], skills: [], event_sources: [] }],
    touchpoint_access: {
      expected_touchpoints: [
        { touchpoint_id: stubTp, whitelisted: true, in_registry: connected !== null, connected: connected === true, status: connected === null ? "waiting_registration" : (connected ? "active" : "disconnected"), owner_dept: "it-ops", scope: "dept-private", builtin: false, rejected_count: 5, last_reject_decision: "hello_rejected", last_reject_at_ms: rejectStubTime, last_reject_reason: "public key does not match pinned key" },
        { touchpoint_id: "tp-wait-ui", whitelisted: true, in_registry: false, connected: false, status: "waiting_registration", owner_dept: "it-ops", scope: "dept-private", builtin: false, rejected_count: 2, last_reject_decision: "register_rejected", last_reject_at_ms: Date.now() - 60000, last_reject_reason: "manifest must declare at least one event source" }
      ],
      rejected_total: 7,
      last_rejections: [{ audit_id: "aud-stub-1", seq: 1, timestamp_ms: rejectStubTime + 1000, touchpoint_id: "tp-wait-ui", decision: "register_rejected", reason: "manifest must declare at least one event source" }]
    }
  });
  fetchStub = { match: "/hub/v1/registry", body: makeRegistryStub(true) };
  await send("Fetch.enable", { patterns: [{ urlPattern: "*/hub/v1/registry*", requestStage: "Request" }] });
  await click("#manual-refresh");
  await sleep(400);
  await waitAppIdle(10000, "app idle after active registry stub");
  await goHash("#/touchpoint/" + stubTp);
  await waitFor("document.getElementById('view-root').innerText.includes('身份、连接与租约')", 10000, "touchpoint active stub page");
  const activeTpStubTxt = await pageText("#view-root");
  assert.ok(activeTpStubTxt.includes("已连接") && !activeTpStubTxt.includes("最近拒绝"), "registered active touchpoint must not show stale rejection: " + activeTpStubTxt.slice(0, 500));
  fetchStub = { match: "/hub/v1/registry", body: makeRegistryStub(false) };
  await click("#manual-refresh");
  await sleep(400);
  await waitAppIdle(10000, "app idle after disconnected registry stub");
  await waitFor("document.getElementById('view-root').innerText.includes('未连接')", 10000, "touchpoint disconnected stub page");
  const discTpStubTxt = await pageText("#view-root");
  assert.ok(!discTpStubTxt.includes("最近拒绝"), "registered disconnected touchpoint must not show stale rejection: " + discTpStubTxt.slice(0, 500));
  fetchStub = { match: "/hub/v1/registry", body: makeRegistryStub(null) };
  await click("#manual-refresh");
  await sleep(400);
  await waitAppIdle(10000, "app idle after waiting registry stub");
  await goHash("#/touchpoint/tp-wait-ui");
  await waitFor("document.getElementById('view-root').innerText.includes('最近拒绝')", 10000, "never-registered touchpoint shows rejection");
  await send("Fetch.disable");
  fetchStub = null;
  await click("#manual-refresh");
  await waitAppIdle(12000, "app idle after registry stub restore");
  log("touchpoint stale rejection display ok");

  await clickRoute("module", "audit-evidence");
  await waitFor("document.querySelector('[data-chain-valid=\"true\"]')", 15000, "audit chain valid");
  await waitFor("document.getElementById('view-root').innerText.includes('审批揭示')", 12000, "break-glass audit visible");
  assert.ok((await pageText("#view-root")).includes("valid=true"), "audit page must show valid=true");
  await expectNoContrastIssues("audit");
  await shot("07-audit-evidence.png");
  await clickRoute("module", "command-receipt");
  await waitFor("document.querySelector('.receipt-split') && document.getElementById('receipt-table')", 10000, "receipt split layout");
  const receiptSplit = await evaluate("(() => { const el = document.querySelector('.receipt-split'); const cs = getComputedStyle(el); return { cols: cs.gridTemplateColumns.split(' ').filter((x) => x && x !== '0px').length, panes: el.children.length, detail: !!document.getElementById('receipt-detail') || el.innerText.includes('暂无回执详情') }; })()");
  assert.equal(receiptSplit.panes, 2, "receipt split has list and detail panes");
  assert.equal(receiptSplit.cols, 2, "receipt split renders two columns on desktop: " + JSON.stringify(receiptSplit));
  assert.ok(receiptSplit.detail, "receipt detail pane rendered");
  const receiptTypo = await evaluate("(() => { const td = document.querySelector('#receipt-table td'); const th = document.querySelector('#receipt-table th'); const cs = td ? getComputedStyle(td) : null; return { tdSize: cs ? cs.fontSize : '', tdNum: cs ? cs.fontVariantNumeric : '', thSize: th ? getComputedStyle(th).fontSize : '' }; })()");
  assert.ok(receiptTypo.tdSize === "13px" && receiptTypo.tdNum.includes("tabular-nums") && receiptTypo.thSize === "11px", "table typography and tabular-nums: " + JSON.stringify(receiptTypo));
  await expectNoContrastIssues("receipts");
  const stubNow = Date.now();
  fetchStub = {
    match: "/hub/v1/bridge-admin/overview",
    body: {
      enabled: true,
      identity: { enabled: true, bridge_id: "bridge-e2e-a", core_id: "core-e2e-a", touchpoint_id: "bridge", public_key: "ZWVl", fingerprint: "SHA256:e2e-a" },
      connected_peers: 2,
      quarantined_peers: [],
      invitations: [],
      requests: [],
      joins: [],
      peers: [
        {
          peer_id: "hub-b", core_id: "core-hub-b", endpoint: "https://hub-b.example:7546", state: "connected", connected: true, quarantined: false, enabled: true,
          last_heartbeat_ms: stubNow, allowed_depts: ["it-ops"], max_sensitivity: "S1", note: "", origin: "invite", public_key_fingerprint: "SHA256:bbbb",
          inbox_count: 2, inbox_accepted: 2, inbox_duplicates: 0, inbox_blocked_sensitivity: 0, inbox_blocked_dept: 0,
          events_sent: 5, events_acked: 5, events_duplicates: 0, events_blocked_sensitivity: 0, events_blocked_dept: 0,
          delegations_in: 0, delegations_out: 1, delegations_rejected: 0,
          catalog: { skills: [{ skill_id: "os-ops", version: "1.0.0" }] },
          situation_summary: {
            core_id: "core-hub-b", generated_at_ms: stubNow, read_only: true, revision: 7, depts: ["it-ops"], max_sensitivity: "S1",
            counts: { systems: 2, entities: 3, anomalies: 1, active_anomalies: 1 },
            systems: [
              { system_id: "cabin2-vm", name: "cabin2-vm", dept_id: "it-ops", health: "healthy", anomaly_count: 0, sensitivity: "S1" },
              { system_id: "bridge", name: "bridge", dept_id: "it-ops", health: "degraded", anomaly_count: 1, sensitivity: "S1" }
            ],
            anomalies_by_severity: { warning: 1 }
          }
        },
        {
          peer_id: "hub-c", core_id: "core-hub-c", endpoint: "https://hub-c.example:7546", state: "connected", connected: true, quarantined: false, enabled: true,
          last_heartbeat_ms: stubNow, allowed_depts: ["it-ops"], max_sensitivity: "S2", note: "", origin: "invite", public_key_fingerprint: "SHA256:cccc",
          inbox_count: 0, inbox_accepted: 0, inbox_duplicates: 0, inbox_blocked_sensitivity: 0, inbox_blocked_dept: 0,
          events_sent: 0, events_acked: 0, events_duplicates: 0, events_blocked_sensitivity: 0, events_blocked_dept: 0,
          delegations_in: 0, delegations_out: 0, delegations_rejected: 0,
          situation_summary: {
            core_id: "core-hub-c", generated_at_ms: stubNow, read_only: true, revision: 3, depts: ["it-ops"], max_sensitivity: "S2",
            counts: { systems: 3, entities: 9, anomalies: 2, active_anomalies: 1 },
            systems: [{ system_id: "s2-sys", name: "s2-sys", dept_id: "it-ops", health: "healthy", anomaly_count: 0, sensitivity: "S2" }],
            anomalies_by_severity: { warning: 2 }
          }
        }
      ]
    }
  };
  await send("Fetch.enable", { patterns: [{ urlPattern: "*/hub/v1/bridge-admin/overview*", requestStage: "Request" }] });
  await waitFor("document.getElementById('core-identity').dataset.coreId === 'core-e2e-a'", 10000, "synthetic core identity");
  await clickRoute("map", "");
  await waitFor("document.querySelector('#map-topology .topo-node[data-node-type=\"peer\"]')", 8000, "map peer node from bridge overview");
  const peerMapTxt = await pageText("#map-topology");
  assert.ok(peerMapTxt.includes("对端态势 系统2·实体3·异常1"), "map shows peer situation summary: " + peerMapTxt.slice(0, 600));
  assert.ok(peerMapTxt.includes("对端态势 已裁剪"), "map trims peer summary above caller sensitivity");
  await clickRoute("module", "situation-memory");
  await waitFor("document.getElementById('peer-situations')", 10000, "peer situation card");
  const peerView = await evaluate("(() => { const q = (sel) => document.querySelector(sel); const b = q('[data-peer-core=\"core-hub-b\"]'); const c = q('[data-peer-core=\"core-hub-c\"]'); const txt = q('#peer-situations') ? q('#peer-situations').innerText : ''; return { bTrim: b ? b.dataset.trimmed : '', cTrim: c ? c.dataset.trimmed : '', hasActive: txt.includes('活跃异常'), hasCabin2: txt.includes('cabin2-vm'), hasS2: txt.includes('s2-sys'), hasTrimNotice: txt.includes('已裁剪') }; })()");
  assert.equal(peerView.bTrim, "false", "peer hub-b summary visible under caller sensitivity");
  assert.equal(peerView.cTrim, "true", "peer hub-c summary trimmed above caller sensitivity");
  assert.ok(peerView.hasActive && peerView.hasCabin2, "visible peer summary lists systems and counts");
  assert.ok(!peerView.hasS2 && peerView.hasTrimNotice, "trimmed peer summary must not leak systems");
  await shot("16-peer-situation.png");
  await send("Fetch.disable");
  fetchStub = null;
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
  await goHash("#/timeline/" + encodeURIComponent(FIX.taskUnknown));
  await waitFor("document.querySelectorAll('.chain-rail .rail-node').length === 7", 12000, "unknown task timeline");
  await click('.rail-node[data-stage="reconcile"]');
  await waitFor("document.querySelector('[data-audit-stage=\"reconcile\"]') && document.querySelector('#stage-reconcile .stage-audits [data-action=\"open-audit\"]')", 8000, "timeline reconcile stage linked audits");
  assert.ok((await pageText(".timeline-side")).includes("审计 · 对账"), "timeline side panel should show stage-filtered audit");
  const stageAuditText = await pageText("#stage-reconcile .stage-audits");
  assert.ok(stageAuditText.includes("结果判定：已执行") || stageAuditText.includes("手动接管"), "reconcile stage expands related audit anchors: " + stageAuditText.slice(0, 200));
  await shot("19b-timeline-stage-audit.png");
  await click('#stage-reconcile .stage-audits [data-action="open-audit"]');
  await sleep(450);
  assert.equal(await evaluate("location.hash"), "#/module/audit-evidence", "timeline audit anchor opens audit page");
  await waitFor("document.getElementById('view-root').innerText.includes('证据详情')", 8000, "audit evidence visible from timeline link");
  log("timeline stage to audit anchor link ok");

  await clickRoute("map", "");
  await waitFor("document.querySelector('.map-screen')", 10000, "ops map for estop");
  await click("#estop-open-btn");
  await waitFor("document.querySelector('.estop-modal')", 10000, "estop modal");
  assert.equal(await isDisabled("#estop-engage-btn"), true, "estop button disabled initially");
  await expectNoContrastIssues("estop modal");
  const globalPrev = await evaluate("(() => { const p = document.getElementById('estop-preview'); const what = document.getElementById('estop-preview-what'); const anc = document.getElementById('estop-preview-anchors'); const rel = document.getElementById('estop-preview-release'); return { scope: p ? p.dataset.scope : '', tasks: p ? Number(p.dataset.tasks) : -1, anchors: p ? Number(p.dataset.anchors) : -1, what: what ? what.innerText : '', anc: anc ? anc.innerText : '', rel: rel ? rel.innerText : '' }; })()");
  assert.equal(globalPrev.scope, "global", "estop preview scope global");
  assert.ok(globalPrev.tasks >= 1, "estop preview counts active tasks: " + JSON.stringify(globalPrev));
  assert.ok(globalPrev.anchors >= 2, "estop preview lists affected anchors: " + JSON.stringify(globalPrev));
  assert.ok(globalPrev.what.includes("在途任务") && globalPrev.what.includes("未决审批") && globalPrev.what.includes("新任务触发") && globalPrev.what.includes("命令"), "estop preview describes blocked items: " + globalPrev.what);
  assert.equal(globalPrev.rel, "全局急停角色", "estop preview shows release role for global scope");
  assert.ok(globalPrev.anc.length > 0 && globalPrev.anc !== "无", "estop preview lists anchor names");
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
  await waitFor("document.getElementById('estop-preview') && document.getElementById('estop-preview').dataset.scope === 'touchpoint'", 6000, "touchpoint estop preview scope");
  const localPrev = await evaluate("(() => ({ rel: (document.getElementById('estop-preview-release') || {}).innerText || '', anc: (document.getElementById('estop-preview-anchors') || {}).innerText || '', what: (document.getElementById('estop-preview-what') || {}).innerText || '' }))()");
  assert.equal(localPrev.rel, "本地急停角色", "local estop preview shows local release role");
  assert.ok(localPrev.anc.includes(TPID), "touchpoint estop preview lists the selected anchor: " + localPrev.anc);
  assert.ok(localPrev.what.includes("未决审批") && localPrev.what.includes("命令"), "touchpoint estop preview describes blocked items: " + localPrev.what);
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
  await fill("#audit-filter-keyword", "审批");
  await sleep(450);
  await evaluate("(() => { window.__auditExport = null; window.__auditExportBlob = null; if (!window.__origCreateObjectURL) window.__origCreateObjectURL = URL.createObjectURL.bind(URL); URL.createObjectURL = (blob) => { window.__auditExportBlob = blob; return window.__origCreateObjectURL(blob); }; if (!window.__origAnchorClick) window.__origAnchorClick = HTMLAnchorElement.prototype.click; HTMLAnchorElement.prototype.click = function() { if (this.download && this.download.endsWith('.json')) { window.__auditExport = { name: this.download }; return; } return window.__origAnchorClick.call(this); }; return true; })()");
  await click("#audit-export-btn");
  await waitFor("window.__auditExport && window.__auditExportBlob", 8000, "audit export generated");
  const exp = await evaluate("(async () => { const j = JSON.parse(await window.__auditExportBlob.text()); return { name: window.__auditExport.name, schema: j.schema, count: j.record_count, records: (j.records || []).length, chainValid: j.chain && j.chain.valid, filter: j.filter, first: (j.records || [])[0] ? { event_type: j.records[0].event_type, record_hash: j.records[0].record_hash, prev_hash: j.records[0].prev_hash } : null }; })()");
  assert.equal(exp.schema, "agentos.audit.export.v1", "audit export schema");
  assert.ok(exp.count > 0 && exp.records === exp.count, "audit export record count matches body: " + JSON.stringify(exp).slice(0, 300));
  assert.equal(exp.chainValid, true, "audit export carries chain validation");
  assert.equal(exp.filter && exp.filter.keyword, "审批", "audit export carries active filter");
  assert.ok(exp.first && exp.first.record_hash && exp.first.prev_hash, "audit export includes record hashes: " + JSON.stringify(exp.first));
  assert.ok(exp.name.endsWith(".json"), "audit export filename ends with .json");
  await shot("15a-audit-export.png");
  await click('[data-action="clear-audit-filters"]');
  await sleep(300);
  await shot("15-audit-chain.png");
  await logout();

  const finalAlert = await createAlert("v2-ui final approval");
  await waitTaskForAlert(finalAlert.alert.id, "waiting_approval");
  await login(TOKENS.dave, "dave");
  await waitFor("document.querySelector('.map-screen')", 12000, "dave map screen");
  await clickRoute("todo", "");
  await waitFor("document.querySelector('[data-action=\"approve\"]')", 15000, "dave single pending approval");
  const daveQueue = await evaluate("document.querySelectorAll('.queue-item').length");
  assert.equal(daveQueue, 1, "dave should have exactly one pending todo item: " + daveQueue);
  await click('[data-action="approve"]');
  await waitFor("document.querySelector('[data-todo-complete=\"1\"]')", 15000, "todo completion state after last approval");
  assert.ok((await pageText(".todo-complete")).includes("待办已清空"), "todo completion message");
  assert.equal(await evaluate("location.hash"), "#/todo", "todo completion clears selected item hash");
  await shot("17-todo-complete.png");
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

  await login(TOKENS.ops, "ops");
  await waitFor("document.querySelector('.map-screen')", 12000, "ops map storm screen");
  await waitFor("document.getElementById('core-identity').dataset.coreId", 10000, "core identity before storm");
  const stormAlerts = await Promise.all(Array.from({ length: 10 }, (_, i) => createAlert("v2-ui storm " + i)));
  assert.equal(stormAlerts.length, 10, "storm alerts created");
  await waitFor("(() => { const el = document.getElementById('map-ws-count'); return el && !el.innerText.includes('推送 0 条'); })()", 20000, "storm pushes received");
  await waitFor("document.getElementById('map-flow-status').dataset.active === 'true' && document.getElementById('map-flow-status').dataset.source === 'live'", 12000, "live event driven topology pulse");
  await sleep(600);
  const storm = await evaluate("(() => { const fs = document.getElementById('map-flow-status'); const svg = document.getElementById('map-topology-svg'); return { queue: fs ? Number(fs.dataset.queue || 0) : -1, active: fs ? fs.dataset.active : '', flows: document.querySelectorAll('#map-topology .flowing').length, nodes: document.querySelectorAll('#map-topology .topo-node').length, overlap: svg ? svg.dataset.overlap : '', errors: document.querySelectorAll('#load-error-banner').length }; })()");
  assert.ok(storm.queue >= 0 && storm.queue <= 6, "storm pulse queue bounded: " + JSON.stringify(storm));
  assert.ok(storm.nodes >= 6 && storm.overlap === "0", "map remains intact under storm: " + JSON.stringify(storm));
  assert.ok(storm.flows <= 24, "storm limits concurrent flowing elements: " + JSON.stringify(storm));
  assert.equal(storm.errors, 0, "storm must not surface load errors");
  await shot("18-map-storm.png");

  const wsCountBeforeReplay = await evaluate("document.getElementById('map-ws-count').innerText");
  await evaluate("document.getElementById('map-replay-toggle').click()");
  await waitFor("document.getElementById('map-replay-bar') && document.getElementById('map-replay-badge') && document.getElementById('map-replay-badge').innerText.includes('回放中')", 10000, "replay bar and badge");
  await waitFor("document.getElementById('map-replay-bar').dataset.loading === 'false' && document.getElementById('map-replay-cursor').innerText.includes('进度')", 15000, "replay history loaded");
  const replayUi = await evaluate("(() => { const live = document.querySelector('.map-live'); const win = document.getElementById('map-replay-window'); const cur = document.getElementById('map-replay-cursor'); return { live: live ? live.innerText : '', liveReplay: live ? live.className.includes('replay') : false, badge: document.getElementById('map-replay-badge').innerText, win: win ? win.innerText : '', cur: cur ? cur.innerText : '', rows: document.querySelectorAll('#map-feed-body tr[data-feed-source=\"replay\"]').length, head: document.getElementById('map-feed-card').innerText, total: Number(document.getElementById('map-replay-progress').max), options: document.querySelectorAll('#map-replay-window-span option').length }; })()");
  assert.ok(replayUi.badge.includes("回放中") && replayUi.live.includes("回放中") && replayUi.liveReplay, "replay badge and paused live label: " + JSON.stringify(replayUi));
  assert.ok(replayUi.win.includes("时间窗") && replayUi.cur.includes("进度") && replayUi.total >= 3, "replay window and progress: " + JSON.stringify(replayUi));
  assert.ok(replayUi.rows >= 1 && replayUi.head.includes("回放中") && replayUi.options >= 4, "replay feed rows, header and time window options: " + JSON.stringify(replayUi));
  await waitFor("(document.getElementById('map-flow-status').dataset.source || '') === 'replay'", 12000, "replay flow source");
  await waitFor("document.getElementById('map-flow-status').innerText.includes('回放驱动')", 8000, "replay flow label");
  await expectNoContrastIssues("map replay");
  await setViewport(390, 844);
  const replayNarrow = await evaluate("(() => ({ docW: document.documentElement.scrollWidth, winW: window.innerWidth, bar: !!document.getElementById('map-replay-bar') }))()");
  assert.ok(replayNarrow.bar && replayNarrow.docW <= replayNarrow.winW + 1, "replay bar must not overflow narrow viewport: " + JSON.stringify(replayNarrow));
  await setViewport(1440, 1020);
  await shot("20-map-replay-on.png");

  await evaluate("document.getElementById('map-replay-play').click()");
  await waitFor("document.getElementById('map-replay-play').innerText.includes('播放')", 5000, "replay paused");
  const pausedProgress = await evaluate("document.getElementById('map-replay-progress').value");
  const pausedCursor = await evaluate("document.getElementById('map-replay-cursor').innerText");
  await sleep(500);
  assert.equal(await evaluate("document.getElementById('map-replay-progress').value + '|' + document.getElementById('map-replay-cursor').innerText"), pausedProgress + "|" + pausedCursor, "replay pause must freeze progress");
  await evaluate("document.getElementById('map-replay-speed-4').click()");
  assert.equal(await evaluate("document.getElementById('map-replay-speed-4').classList.contains('active') && document.getElementById('map-replay-speed-4').getAttribute('aria-pressed') === 'true'"), true, "replay speed 4x selected");
  await evaluate("document.getElementById('map-replay-play').click()");
  await waitFor("document.getElementById('map-replay-play').innerText.includes('暂停')", 5000, "replay playing again");
  await waitFor("document.getElementById('map-replay-progress').value !== " + JSON.stringify(pausedProgress), 6000, "replay progress advances");
  await evaluate("document.getElementById('map-replay-play').click()");
  await waitFor("document.getElementById('map-replay-play').innerText.includes('播放')", 5000, "replay paused for scrub");
  await evaluate("(() => { const el = document.getElementById('map-replay-progress'); el.value = '2'; el.dispatchEvent(new Event('input', { bubbles: true })); return true; })()");
  await waitFor("document.getElementById('map-replay-cursor').innerText.includes('进度 2/')", 5000, "replay scrub to position 2");

  const rangeResp = await api(TOKENS.ops, "GET", "/hub/v1/events?limit=10");
  const latestSeq = Number(rangeResp.data.latest_seq || 0);
  assert.ok(latestSeq >= 5, "event history has enough events for replay range: " + latestSeq);
  await fill("#map-replay-from", String(latestSeq - 4));
  await fill("#map-replay-to", String(latestSeq - 1));
  await evaluate("document.getElementById('map-replay-apply').click()");
  await waitFor("document.getElementById('map-replay-cursor').innerText.includes('/4')", 15000, "replay seq range applied");
  assert.equal(await evaluate("document.getElementById('map-replay-window').innerText.includes('时间窗')"), true, "replay window text present after range apply");

  const countBeforeLiveProbe = await evaluate("document.getElementById('map-ws-count').innerText");
  await createAlert("replay pause live probe");
  await waitApi(async () => {
    const r = await api(TOKENS.ops, "GET", "/hub/v1/events?limit=10");
    return Number(r.data.latest_seq || 0) > latestSeq ? true : null;
  }, 25000, "new live event arrived during replay");
  await sleep(700);
  const duringReplay = await evaluate("(() => ({ count: document.getElementById('map-ws-count').innerText, wsRows: document.querySelectorAll('#map-feed-body tr[data-feed-source=\"ws\"]').length, replayRows: document.querySelectorAll('#map-feed-body tr[data-feed-source=\"replay\"]').length, liveCls: (document.querySelector('.map-live') || {}).className || '' }))()");
  assert.equal(duringReplay.count, countBeforeLiveProbe, "live push count must stay paused during replay");
  assert.equal(duringReplay.wsRows, 0, "live ws rows must not render during replay");
  assert.ok(duringReplay.replayRows >= 1, "replay rows remain rendered while live paused");
  assert.ok(duringReplay.liveCls.includes("replay"), "live label stays paused during replay");

  await evaluate("document.getElementById('map-replay-exit').click()");
  await waitFor("!document.getElementById('map-replay-bar') && !document.getElementById('map-replay-badge')", 10000, "replay exited");
  assert.equal(await evaluate("document.getElementById('map-replay-toggle').checked"), false, "replay switch must be off after exit");
  assert.equal(await evaluate("document.querySelector('.map-live').className.includes('replay')"), false, "live label restored after exit");
  assert.equal(await evaluate("document.getElementById('view-root').innerText.includes('回放中')"), false, "replay marking removed after exit");
  await waitFor("document.getElementById('map-ws-count').innerText !== " + JSON.stringify(countBeforeLiveProbe), 12000, "buffered pushes flushed after replay exit");
  await sleep(400);
  await waitAppIdle(15000, "app idle after replay exit");
  await waitHubQuiet(250, "hub quiet after replay exit");
  const afterResp = await api(TOKENS.ops, "GET", "/hub/v1/events?limit=5");
  const latestSeqAfter = Number(afterResp.data.latest_seq || 0);
  await waitApi(async () => {
    const snapText = await evaluate("document.getElementById('map-snapshot') ? document.getElementById('map-snapshot').innerText : ''");
    const m = snapText.match(/(\d+)\s*条事件/);
    return m && Number(m[1]) >= latestSeqAfter ? true : null;
  }, 15000, "latest state filled after replay exit");
  await waitFor("!!document.querySelector('#map-feed-body tr[data-feed-source=\"ws\"]')", 12000, "live ws feed restored after replay exit");
  await shot("21-map-replay-off.png");
  log("map replay on and off states ok: wsCount=" + wsCountBeforeReplay);
  await logout();

  await login(TOKENS.ops, "ops");
  await waitFor("document.querySelector('.map-screen')", 12000, "ops map before 401");
  await evaluate("(() => { window.__origFetchBefore401 = window.fetch; window.fetch = function(input, init) { const url = typeof input === 'string' ? input : ((input && input.url) || ''); if (url.indexOf('/hub/v1/') >= 0) return Promise.resolve(new Response(JSON.stringify({ code: 'ERR_CN_AUTH_INVALID', message: 'token expired' }), { status: 401, headers: { 'Content-Type': 'application/json' } })); return window.__origFetchBefore401(input, init); }; return true; })()");
  await click("#manual-refresh");
  await waitFor("!document.getElementById('login-view').hidden && document.getElementById('app-view').hidden", 10000, "401 returns to login view");
  await waitFor("document.getElementById('login-error').innerText.includes('会话已失效')", 8000, "401 shows session expired message");
  assert.equal(await evaluate("sessionStorage.getItem('dubhe.console.session')"), null, "401 must clear sessionStorage");
  await evaluate("(() => { if (window.__origFetchBefore401) window.fetch = window.__origFetchBefore401; return true; })()");
  log("401 session cleanup ok");

  await evaluate("(() => { sessionStorage.setItem('dubhe.console.session', JSON.stringify({ base: location.origin, token: 'invalid-token-for-restore' })); window.__restoreReloadMarker = 1; return true; })()");
  await send("Page.reload");
  await waitFor("document.readyState === 'complete' && !window.__restoreReloadMarker", 20000, "reload with invalid stored session");
  await waitFor("document.getElementById('session-restore').hidden && !document.getElementById('login-view').hidden && document.getElementById('login-error').innerText.includes('会话已失效')", 15000, "invalid stored session rejected on restore");
  assert.equal(await evaluate("sessionStorage.getItem('dubhe.console.session')"), null, "invalid stored session must be cleared");
  log("invalid stored session restore cleanup ok");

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
