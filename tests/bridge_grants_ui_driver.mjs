import assert from "node:assert/strict";
import { spawn, spawnSync } from "node:child_process";
import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { setTimeout as sleep } from "node:timers/promises";

const ENV = process.env;
const BROWSER = ENV.R25_BROWSER;
const CDP_PORT = ENV.R25_CDP_PORT;
const USER_DATA_DIR = ENV.R25_USER_DATA_DIR;
const BASE_B = ENV.R25_BASE_B;
const TOKEN_OPS = ENV.R25_TOKEN_OPS;
const TOKEN_APPROVER = ENV.R25_TOKEN_APPROVER;
const SHOTS = ENV.R25_SHOTS_DIR;
const EVIDENCE = ENV.R25_EVIDENCE_PATH;
mkdirSync(SHOTS, { recursive: true });

const checks = [];
function log(msg) {
  console.log("[r25-ui-e2e] " + msg);
}
function mark(name, detail) {
  const item = { name, detail: detail || "", at: new Date().toISOString() };
  checks.push(item);
  log("CHECK " + name + (detail ? " · " + detail : ""));
}

const browserProc = spawn(BROWSER, [
  "--headless=new", "--disable-gpu", "--no-first-run", "--no-default-browser-check", "--disable-extensions",
  "--disable-background-networking", "--hide-scrollbars", "--window-size=1440,1020",
  "--remote-debugging-port=" + CDP_PORT, "--user-data-dir=" + USER_DATA_DIR, "about:blank",
], { stdio: "ignore", windowsHide: true });

function killBrowser() {
  try { browserProc.kill(); } catch (err) { void err; }
  if (process.platform === "win32" && browserProc.pid) {
    try { spawnSync("taskkill", ["/PID", String(browserProc.pid), "/T", "/F"], { stdio: "ignore", windowsHide: true }); } catch (err) { void err; }
  }
}

const WATCHDOG_MS = 230000;
setTimeout(() => {
  console.error("[r25-ui-e2e] FAILED: driver watchdog timeout after " + WATCHDOG_MS + "ms");
  killBrowser();
  process.exit(2);
}, WATCHDOG_MS);

let ws = null;
let msgId = 0;
const pending = new Map();
const pageErrors = [];

async function fetchWithTimeout(url, opts, timeoutMs) {
  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(new Error("fetch timeout after " + timeoutMs + "ms")), timeoutMs);
  try {
    return await fetch(url, Object.assign({}, opts || {}, { signal: controller.signal }));
  } finally {
    clearTimeout(timer);
  }
}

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
    if (!ws) { reject(new Error("cdp websocket not connected: " + method)); return; }
    const timer = setTimeout(() => { pending.delete(id); reject(new Error("cdp timeout after 15000ms: " + method)); }, 15000);
    pending.set(id, {
      resolve: (value) => { clearTimeout(timer); resolve(value); },
      reject: (err) => { clearTimeout(timer); reject(err); },
      method,
    });
    try { ws.send(JSON.stringify({ id, method, params: params || {} })); } catch (err) { clearTimeout(timer); pending.delete(id); reject(err); }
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
    try { msg = JSON.parse(ev.data); } catch (err) { return; }
    if (msg.id) {
      const p = pending.get(msg.id);
      if (!p) return;
      pending.delete(msg.id);
      if (msg.error) p.reject(new Error(p.method + ": " + JSON.stringify(msg.error)));
      else p.resolve(msg.result || {});
      return;
    }
    if (msg.method === "Runtime.exceptionThrown") {
      const d = msg.params && msg.params.exceptionDetails;
      pageErrors.push(d && d.exception ? (d.exception.description || d.text) : "exception");
    }
    if (msg.method === "Runtime.consoleAPICalled") {
      const p = msg.params || {};
      const text = (p.args || []).map((a) => (a.value !== undefined ? String(a.value) : (a.description || ""))).join(" ");
      if (p.type === "error") pageErrors.push(text);
    }
  };
  await send("Page.enable");
  await send("Runtime.enable");
  await send("Network.enable");
  await send("Emulation.setDeviceMetricsOverride", { width: 1440, height: 1020, deviceScaleFactor: 1, mobile: false });
}

async function evaluate(expression, awaitPromise) {
  const res = await send("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: awaitPromise !== false });
  if (res.exceptionDetails) {
    const d = res.exceptionDetails;
    throw new Error("eval failed: " + (d.exception && d.exception.description ? d.exception.description : d.text) + " expr=" + expression.slice(0, 200));
  }
  return res.result ? res.result.value : undefined;
}

async function waitFor(expression, timeoutMs, desc) {
  const deadline = Date.now() + (timeoutMs || 20000);
  while (Date.now() < deadline) {
    try { if (await evaluate("!!(" + expression + ")")) return; } catch (err) { void err; }
    await sleep(120);
  }
  let body = "";
  try { body = await evaluate("document.body ? document.body.innerText.slice(0, 3000) : ''"); } catch (err) { body = String(err); }
  throw new Error("timeout waiting for " + (desc || expression) + "; page=" + body);
}

async function waitAppIdle(timeoutMs, desc) {
  await waitFor("(() => { const el = document.getElementById('app-view'); return !el || (el.dataset.refreshing === 'false' && el.dataset.busy === 'false'); })()", timeoutMs || 10000, desc || "app idle");
}

async function click(selector) {
  await evaluate("(() => { const el = document.querySelector(" + JSON.stringify(selector) + "); if (!el) throw new Error('missing ' + " + JSON.stringify(selector) + "); if (el.disabled) throw new Error('disabled ' + " + JSON.stringify(selector) + "); el.scrollIntoView({block:'center'}); el.click(); return true; })()");
}

async function fill(selector, value) {
  await evaluate("(() => { const el = document.querySelector(" + JSON.stringify(selector) + "); if (!el) throw new Error('missing input ' + " + JSON.stringify(selector) + "); const proto = el.tagName === 'TEXTAREA' ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype; const setter = Object.getOwnPropertyDescriptor(proto, 'value').set; setter.call(el, " + JSON.stringify(value) + "); el.dispatchEvent(new Event('input', {bubbles:true})); el.dispatchEvent(new Event('change', {bubbles:true})); return true; })()");
}

async function selectValue(selector, value) {
  await evaluate("(() => { const el = document.querySelector(" + JSON.stringify(selector) + "); if (!el) throw new Error('missing select ' + " + JSON.stringify(selector) + "); el.value = " + JSON.stringify(value) + "; el.dispatchEvent(new Event('change', {bubbles:true})); return true; })()");
}

async function pageText() {
  return await evaluate("document.body ? document.body.innerText : ''");
}

async function goto(url) {
  await send("Page.navigate", { url });
  await waitFor("document.readyState === 'complete'", 15000, "load " + url);
  await sleep(300);
}

async function shot(name) {
  const res = await send("Page.captureScreenshot", { format: "png" });
  writeFileSync(join(SHOTS, name), Buffer.from(res.data, "base64"));
  log("screenshot " + name);
}

async function login(token, subject) {
  await waitFor("(document.getElementById('login-view') && !document.getElementById('login-view').hidden) || (document.getElementById('app-view') && !document.getElementById('app-view').hidden && document.getElementById('identity-chip').innerText.trim().length > 0)", 15000, "login view or restored session");
  const appVisible = await evaluate("Boolean(document.getElementById('app-view') && !document.getElementById('app-view').hidden)");
  if (appVisible) {
    const subjectNow = await evaluate("document.getElementById('identity-chip').innerText");
    if (subjectNow.includes(subject)) {
      await waitAppIdle(12000, "app idle after restored session");
      return;
    }
    await click("#logout-btn");
    await waitFor("!document.getElementById('login-view').hidden && document.getElementById('app-view').hidden", 10000, "logged out before switching account");
  }
  await fill("#login-token", token);
  await click("#login-btn");
  await waitFor("document.getElementById('app-view') && !document.getElementById('app-view').hidden && document.getElementById('identity-chip').innerText.includes(" + JSON.stringify(subject) + ")", 15000, "login as " + subject);
  await waitAppIdle(12000, "app idle after login");
}

async function goGrantsTab() {
  await click(".nav-link[data-route='manage'][data-param='bridge']");
  await waitFor("document.querySelector('#bridge-tabs')", 12000, "bridge tabs visible");
  await click("[data-action='bridge-tab'][data-tab='grants']");
  await waitFor("document.querySelector('#bridge-grant-status') && document.body.innerText.includes('出站暴露（本核允许对端使用）') && document.body.innerText.includes('入站使用（本核可使用对端）')", 12000, "capability grants tab with two tables");
  await waitFor("!document.body.innerText.includes('正在读取能力授权表')", 12000, "grants loaded");
  await waitAppIdle(8000, "grants tab idle");
}

async function grantApi(path) {
  const resp = await fetchWithTimeout(BASE_B + path, { headers: { Authorization: "Bearer " + TOKEN_APPROVER } }, 8000);
  return { status: resp.status, data: await resp.json() };
}

async function createGrant(direction, domain, skill, version) {
  await click("[data-action='bridge-grant-create-open'][data-direction='" + direction + "']");
  await waitFor("document.querySelector('#bridge-grant-create-domain')", 8000, "grant create modal " + direction);
  await selectValue("#bridge-grant-create-direction", direction);
  await fill("#bridge-grant-create-domain", domain);
  await fill("#bridge-grant-create-skill", skill);
  await fill("#bridge-grant-create-version", version);
  await selectValue("#bridge-grant-create-sens", "S1");
  if (direction === "outbound_expose") {
    await fill("#bridge-grant-create-localdept", "it-ops");
    await fill("#bridge-grant-create-depts", "it-ops");
  }
  await click("#bridge-grant-create-confirm");
  await click("#bridge-grant-create-submit-btn");
  await waitFor("!document.querySelector('#bridge-grant-create-domain')", 15000, "grant create modal closed " + direction);
}

const FORBIDDEN = [
  "outbound_expose", "inbound_use", "pending_approval", "suspended", "revoked", "legacy", "grants",
  "cap.manifest.v1", "cap.card.v1", "deleg.envelope.v2", "ERR_BRIDGE", "card_invalid", "signature_invalid",
];

function assertNoRawEnums(text, stage) {
  const hits = FORBIDDEN.filter((t) => text.includes(t));
  assert.equal(hits.length, 0, stage + " leaked internal enums: " + JSON.stringify(hits));
}

async function run() {
  await connectCDP();
  await goto(BASE_B + "/console/");
  await login(TOKEN_OPS, "ops.zhang");
  await goGrantsTab();
  const initialText = await pageText();
  assert.ok(initialText.includes("出站暴露（本核允许对端使用）"), "outbound table missing");
  assert.ok(initialText.includes("入站使用（本核可使用对端）"), "inbound table missing");
  assert.ok(initialText.includes("能力级授权") || initialText.includes("仅桥级兼容"), "federation mode label missing");
  assertNoRawEnums(initialText, "grants empty");
  await shot("01-grants-empty.png");
  mark("星桥页新增能力授权页签并展示两张授权表", "outbound/inbound tables visible for peer hub-a");

  await click("[data-action='bridge-grant-create-open'][data-direction='outbound_expose']");
  await waitFor("document.querySelector('#bridge-grant-create-domain')", 8000, "outbound create modal");
  await fill("#bridge-grant-create-domain", "alerting");
  await fill("#bridge-grant-create-skill", "alert-triage");
  await fill("#bridge-grant-create-version", "=1.0.0");
  await selectValue("#bridge-grant-create-sens", "S1");
  await fill("#bridge-grant-create-localdept", "it-ops");
  await fill("#bridge-grant-create-depts", "it-ops");
  await click("#bridge-grant-create-confirm");
  const modalText = await pageText();
  assert.ok(modalText.includes("强确认"), "create modal strong confirm label missing");
  await shot("02-grant-create-modal.png");
  await click("#bridge-grant-create-submit-btn");
  await waitFor("!document.querySelector('#bridge-grant-create-domain')", 15000, "outbound create closed");
  await waitFor("document.body.innerText.includes('待审批')", 12000, "outbound pending visible");
  const pendingText = await pageText();
  assert.ok(pendingText.includes("alert-triage"), "requested skill not shown");
  assertNoRawEnums(pendingText, "outbound pending");
  await shot("03-outbound-pending.png");
  mark("申请出站暴露（逐能力精确授权 + 强确认）", "alert-triage pending approval");

  await createGrant("inbound_use", "alerting", "alert-triage", "=1.0.0");
  await waitFor("(document.body.innerText.match(/待审批/g) || []).length >= 2", 12000, "both pending rows visible");
  assert.ok((await pageText()).includes("入站使用（本核可使用对端）"), "inbound table missing after create");
  await shot("04-both-pending.png");
  mark("申请入站使用（右侧授权表）", "two pending grants across both tables");

  await goto(BASE_B + "/console/");
  await login(TOKEN_APPROVER, "approver-b");
  await goGrantsTab();
  await waitFor("document.querySelector(\"[data-action='bridge-grant-decision-open'][data-dir='outbound_expose'][data-decision='approve']\")", 12000, "outbound approve button");
  await click("[data-action='bridge-grant-decision-open'][data-dir='outbound_expose'][data-decision='approve']");
  await waitFor("document.querySelector('#bridge-grant-comment')", 8000, "decision modal");
  await fill("#bridge-grant-comment", "核对能力清单摘要后批准");
  await click("#bridge-grant-decision-confirm");
  await shot("05-grant-approve-modal.png");
  await click("#bridge-grant-decision-submit-btn");
  await waitFor("!document.querySelector('#bridge-grant-comment')", 15000, "decision modal closed");
  await waitFor("document.querySelector(\"[data-action='bridge-grant-state-open'][data-dir='outbound_expose'][data-op='suspend']\")", 12000, "outbound active state");
  await click("[data-action='bridge-grant-decision-open'][data-dir='inbound_use'][data-decision='approve']");
  await waitFor("document.querySelector('#bridge-grant-comment')", 8000, "inbound decision modal");
  await click("#bridge-grant-decision-confirm");
  await click("#bridge-grant-decision-submit-btn");
  await waitFor("document.querySelector(\"[data-action='bridge-grant-state-open'][data-dir='inbound_use'][data-op='suspend']\")", 15000, "inbound active state");
  const activeText = await pageText();
  assert.ok(activeText.includes("生效中"), "approved grants should show active in Chinese");
  assertNoRawEnums(activeText, "approved");
  await shot("06-grants-active.png");
  mark("审批人批准申请（申请人与审批人分离）", "outbound + inbound active");

  await click("[data-action='bridge-grant-state-open'][data-dir='outbound_expose'][data-op='suspend']");
  await waitFor("document.querySelector('#bridge-grant-reason')", 8000, "suspend modal");
  await fill("#bridge-grant-reason", "演练暂停");
  await click("#bridge-grant-state-confirm");
  await shot("07-grant-suspend-modal.png");
  await click("#bridge-grant-state-submit-btn");
  await waitFor("document.querySelector(\"[data-action='bridge-grant-state-open'][data-dir='outbound_expose'][data-op='resume']\")", 15000, "outbound suspended after reason");
  const suspText = await pageText();
  assert.ok(suspText.includes("已暂停"), "suspended label missing");
  assertNoRawEnums(suspText, "suspended");
  await shot("08-grant-suspended.png");
  mark("暂停授权（理由必填 + 强确认）", "outbound suspended");

  await click("[data-action='bridge-grant-state-open'][data-dir='outbound_expose'][data-op='revoke']");
  await waitFor("document.querySelector('#bridge-grant-reason')", 8000, "revoke modal");
  await fill("#bridge-grant-reason", "演练吊销");
  await click("#bridge-grant-state-confirm");
  await shot("09-grant-revoke-modal.png");
  await click("#bridge-grant-state-submit-btn");
  await waitFor("document.querySelector(\"[data-action='bridge-grant-decision-open'][data-dir='outbound_expose']\") === null", 15000, "outbound revoked action buttons gone");
  await waitFor("document.body.innerText.includes('已吊销')", 12000, "revoked label visible");
  const revokedText = await pageText();
  assert.ok(revokedText.includes("失效") || revokedText.includes("已吊销于"), "expiry/revocation info missing");
  assertNoRawEnums(revokedText, "revoked");
  await shot("10-grant-revoked.png");
  mark("吊销授权（不可恢复 + 强确认）", "outbound revoked, inbound active remains");
  mark("界面无内部枚举与英文状态漏出", "grants page text scanned for internal enum leakage");

  const api = await grantApi("/hub/v1/bridge-admin/peers/hub-a/capability-grants");
  assert.equal(api.status, 200, "grant api status " + api.status);
  const list = api.data.grants || [];
  const out = list.find((g) => g.direction === "outbound_expose" && g.skill_id === "alert-triage");
  const inn = list.find((g) => g.direction === "inbound_use" && g.skill_id === "alert-triage");
  assert.ok(out && out.state === "revoked", "outbound grant should be revoked: " + JSON.stringify(out));
  assert.ok(inn && inn.state === "active", "inbound grant should be active: " + JSON.stringify(inn));
  const cardInfo = (api.data.grants || []).length;
  const ov = await fetchWithTimeout(BASE_B + "/hub/v1/bridge-admin/overview", { headers: { Authorization: "Bearer " + TOKEN_OPS } }, 8000);
  const ovData = await ov.json();
  const peerA = (ovData.peers || []).find((p) => p.peer_id === "hub-a");
  assert.ok(peerA && peerA.capability_card && peerA.capability_card.supported === true, "peer capability card state missing in overview: " + JSON.stringify(ovData.peers || []));
  mark("服务端状态与界面一致", "outbound=revoked inbound=active grants=" + cardInfo + " card_version=" + (peerA.capability_card.version || 0));

  assert.equal(pageErrors.filter((e) => !String(e).includes("favicon")).length, 0, "console page should have no JS errors: " + JSON.stringify(pageErrors.slice(0, 5)));
  log("ALL CHECKS PASSED: " + checks.length);
  if (EVIDENCE) {
    writeFileSync(EVIDENCE, JSON.stringify({ pass: true, checks, page_errors: pageErrors, finished_at: new Date().toISOString() }, null, 2));
  }
}

run().then(async () => {
  killBrowser();
  await sleep(800);
  process.exit(0);
}).catch(async (err) => {
  console.error("[r25-ui-e2e] FAILED: " + (err && err.stack ? err.stack : String(err)));
  if (EVIDENCE) {
    try {
      writeFileSync(EVIDENCE, JSON.stringify({ pass: false, checks, error: String(err && err.message ? err.message : err), page_errors: pageErrors, failed_at: new Date().toISOString() }, null, 2));
    } catch (werr) { void werr; }
  }
  killBrowser();
  await sleep(800);
  process.exit(1);
});
