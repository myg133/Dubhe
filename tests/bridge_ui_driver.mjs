import assert from "node:assert/strict";
import { spawn, spawnSync } from "node:child_process";
import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { setTimeout as sleep } from "node:timers/promises";

const ENV = process.env;
const BROWSER = ENV.R20_BROWSER;
const CDP_PORT = ENV.R20_CDP_PORT;
const USER_DATA_DIR = ENV.R20_USER_DATA_DIR;
const BASE_A = ENV.R20_BASE_A;
const BASE_B = ENV.R20_BASE_B;
const TOKEN_A_OPS = ENV.R20_TOKEN_A_OPS;
const TOKEN_B_ADMIN = ENV.R20_TOKEN_B_ADMIN;
const TOKEN_B_VIEWER = ENV.R20_TOKEN_B_VIEWER;
const SHOTS = ENV.R20_SHOTS_DIR;
const EXPECT_B_FP = ENV.R20_EXPECT_B_FP;
const EXPECT_B_PUB = ENV.R20_EXPECT_B_PUB;
const EXPECT_A_FP = ENV.R20_EXPECT_A_FP;
const EVIDENCE = ENV.R20_EVIDENCE_PATH;
mkdirSync(SHOTS, { recursive: true });

const checks = [];
function log(msg) {
  console.log("[r20-ui-e2e] " + msg);
}
function mark(name, detail) {
  const item = { name, detail: detail || "", at: new Date().toISOString() };
  checks.push(item);
  log("CHECK " + name + (detail ? " · " + detail : ""));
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

const WATCHDOG_MS = 230000;
setTimeout(() => {
  console.error("[r20-ui-e2e] FAILED: driver watchdog timeout after " + WATCHDOG_MS + "ms");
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
    try {
      if (await evaluate("!!(" + expression + ")")) return;
    } catch (err) {
      void err;
    }
    await sleep(120);
  }
  let body = "";
  try {
    body = await evaluate("document.body ? document.body.innerText.slice(0, 3000) : ''");
  } catch (err) {
    body = String(err);
  }
  throw new Error("timeout waiting for " + (desc || expression) + "; page=" + body);
}

async function waitAppIdle(timeoutMs, desc) {
  await waitFor("(() => { const el = document.getElementById('app-view'); return !el || (el.dataset.refreshing === 'false' && el.dataset.busy === 'false'); })()", timeoutMs || 10000, desc || "app idle");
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
    await sleep(200);
  }
  throw new Error("timeout api " + (desc || "") + " last=" + String(last));
}

async function click(selector) {
  await evaluate("(() => { const el = document.querySelector(" + JSON.stringify(selector) + "); if (!el) throw new Error('missing ' + " + JSON.stringify(selector) + "); if (el.disabled) throw new Error('disabled ' + " + JSON.stringify(selector) + "); el.scrollIntoView({block:'center'}); el.click(); return true; })()");
}

async function exists(selector) {
  return await evaluate("Boolean(document.querySelector(" + JSON.stringify(selector) + "))");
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
      log("restored same-tab session for " + subject);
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

async function goBridgePage() {
  await click(".nav-link[data-route='manage'][data-param='bridge']");
  await waitFor("document.querySelector('#bridge-own-fp') && document.querySelector('#bridge-own-fp').innerText.includes('SHA256:')", 12000, "bridge page with own fingerprint");
  await waitAppIdle(8000, "bridge page idle");
}

async function overview(base, token) {
  const resp = await fetchWithTimeout(base + "/hub/v1/bridge-admin/overview", { headers: { Authorization: "Bearer " + token } }, 8000);
  const data = await resp.json();
  return { status: resp.status, data };
}

async function hubCall(method, base, path, token, body) {
  const resp = await fetchWithTimeout(base + path, {
    method,
    headers: { Authorization: "Bearer " + token, "Content-Type": "application/json" },
    body: body === undefined ? undefined : JSON.stringify(body),
  }, 8000);
  let data = null;
  try { data = await resp.json(); } catch (err) { data = null; }
  return { status: resp.status, data };
}

async function run() {
  await connectCDP();

  await goto(BASE_B + "/console/");
  await login(TOKEN_B_ADMIN, "user/it-ops");
  await goBridgePage();
  const bFp = await evaluate("document.querySelector('#bridge-own-fp').innerText");
  assert.equal(bFp, EXPECT_B_FP, "hub-b fingerprint must match bridge identity");
  const emptyText = await pageText();
  assert.ok(emptyText.includes("暂无对端"), "hub-b bridge page should start with no peers");
  assert.ok(emptyText.includes("本端桥身份"), "hub-b identity card missing");
  assert.ok(emptyText.includes("生成邀请码"), "generate invite button missing");
  await shot("01-b-bridge-empty.png");
  mark("hub-b 星桥页初始状态与指纹展示", "fingerprint=" + bFp);

  await click("[data-action='bridge-invite-open']");
  await waitFor("document.querySelector('#bridge-invite-ack')", 8000, "invite modal");
  await click("#bridge-invite-ack");
  await waitFor("!document.querySelector('#bridge-invite-create-btn').disabled", 8000, "invite create enabled");
  await click("#bridge-invite-create-btn");
  await waitFor("document.querySelector('#bridge-invite-code') && document.querySelector('#bridge-invite-code').value.startsWith('sbinv1.')", 15000, "invite code generated");
  const inviteCode = await evaluate("document.querySelector('#bridge-invite-code').value");
  assert.ok(inviteCode.length > 40, "invite code should be non-trivial");
  await shot("02-b-invite-code.png");
  await click(".modal-foot [data-action='close-modal']");
  await waitFor("!document.querySelector('#bridge-invite-code')", 8000, "invite modal closed");
  mark("hub-b 生成一次性邀请码", "invite code length=" + inviteCode.length);

  await goto(BASE_A + "/console/");
  await login(TOKEN_A_OPS, "user/it-ops");
  await goBridgePage();
  const aFp = await evaluate("document.querySelector('#bridge-own-fp').innerText");
  assert.equal(aFp, EXPECT_A_FP, "hub-a fingerprint must match bridge identity");
  await shot("03-a-bridge-page.png");

  await click("[data-action='bridge-join-open']");
  await waitFor("document.querySelector('#bridge-join-endpoint')", 8000, "join wizard");
  const wizardText = await pageText();
  assert.ok(wizardText.includes("本端桥身份"), "join wizard step 1 missing");
  assert.ok(wizardText.includes("强确认"), "join wizard strong confirm missing");
  await fill("#bridge-join-endpoint", BASE_B);
  await fill("#bridge-join-code", inviteCode);
  await fill("#bridge-join-depts", "it-ops");
  await selectValue("#bridge-join-sens", "S1");
  await fill("#bridge-join-note", "UI E2E 邀请建桥");
  await click("#bridge-join-confirm");
  await shot("04-a-join-wizard.png");
  await click("#bridge-join-submit-btn");
  await waitFor("!document.querySelector('#bridge-join-code')", 15000, "join wizard closed");
  await waitFor("document.body.innerText.includes('等待对端审批')", 15000, "hub-a join pending visible");
  await shot("05-a-join-pending.png");
  mark("hub-a 邀请码建桥向导提交", "request pending visible");

  const preApprovalB = await overview(BASE_B, TOKEN_B_ADMIN);
  assert.equal(preApprovalB.status, 200);
  assert.equal((preApprovalB.data.peers || []).length, 0, "hub-b must not have peer before approval");
  assert.equal((preApprovalB.data.requests || []).length, 1, "hub-b should show pending join request");
  assert.equal(preApprovalB.data.requests[0].status, "pending");
  assert.equal(preApprovalB.data.can_approve, true);

  await goto(BASE_B + "/console/");
  await login(TOKEN_B_ADMIN, "user/it-ops");
  await click(".nav-link[data-route='todo']");
  await waitFor("document.body.innerText.includes('建桥申请')", 15000, "bridge join request in todo");
  const todoText = await pageText();
  assert.ok(todoText.includes("hub-a"), "todo brief should show origin core hub-a");
  assert.ok(todoText.includes("SHA256:"), "todo brief should show origin fingerprint");
  assert.ok(todoText.includes("it-ops"), "todo brief should show requested depts");
  await waitFor("document.querySelector('#bridge-join-comment')", 8000, "join comment input");
  await fill("#bridge-join-comment", "UI E2E 核对指纹后批准建桥");
  await shot("06-b-todo-bridge-request.png");
  await click("[data-action='bridge-join-approve']");
  await waitFor("!document.body.innerText.includes('建桥申请')", 20000, "todo bridge request cleared after approval");
  mark("hub-b 审批人在待我处理批准建桥申请", "origin=hub-a fingerprint shown");

  await waitApi(async () => {
    const b = await overview(BASE_B, TOKEN_B_ADMIN);
    const a = await overview(BASE_A, TOKEN_A_OPS);
    const pb = (b.data.peers || [])[0];
    const pa = (a.data.peers || [])[0];
    return Boolean(pb && pb.connected && pb.origin === "invite" && pa && pa.connected && pa.origin === "invite");
  }, 25000, "both sides auto-configured and connected");
  mark("批准后自动双向落配置并连接", "origin=invite on both sides");

  await goBridgePage();
  await waitFor("document.body.innerText.includes('已连接') && document.body.innerText.includes('邀请建桥') && document.body.innerText.includes('hub-a')", 15000, "hub-b connected peer row");
  await shot("07-b-bridge-connected.png");
  const bConnectedText = await pageText();
  assert.ok(bConnectedText.includes("UI E2E 邀请建桥"), "hub-b peer row should keep the invite note");
  assert.ok(bConnectedText.includes("最近心跳"), "hub-b peer row should show heartbeat column");

  await click(".nav-link[data-route='map']");
  await waitFor("(() => { const el = document.querySelector('#map-topology .topo-node[data-node-type=\"bridge\"][data-node-id=\"hub-a\"]') || document.querySelector(\"[data-map-node='bridge:hub-a']\"); return Boolean(el) && ((el.innerText || el.textContent || '').includes('已连接')); })()", 15000, "map bridge node connected");
  await shot("08-b-map-bridge-node.png");
  mark("大屏星桥节点由对端状态驱动", "bridge:hub-a 已连接");

  await goBridgePage();
  await click("[data-action='bridge-edit-open']");
  await waitFor("document.querySelector('#bridge-edit-depts')", 8000, "edit modal");
  await fill("#bridge-edit-depts", "it-ops");
  await fill("#bridge-edit-note", "UI E2E 已编辑");
  await click("#bridge-edit-confirm");
  await click("#bridge-edit-submit-btn");
  await waitFor("!document.querySelector('#bridge-edit-depts')", 15000, "edit modal closed");
  await waitFor("document.body.innerText.includes('UI E2E 已编辑')", 15000, "edited note visible");
  await shot("09-b-peer-edited.png");
  mark("编辑对端（允许部门/敏感度/备注）", "note updated via hot reload");

  await click("[data-action='bridge-quarantine-open']");
  await waitFor("document.querySelector('#bridge-quarantine-reason')", 8000, "quarantine modal");
  await fill("#bridge-quarantine-reason", "UI E2E 隔离演练");
  await click("#bridge-quarantine-confirm");
  await click("#bridge-quarantine-submit-btn");
  await waitFor("document.querySelector(\"[data-action='bridge-quarantine-open'][data-mode='unquarantine']\")", 15000, "peer quarantined");
  await shot("10-b-peer-quarantined.png");
  const quarantined = await overview(BASE_B, TOKEN_B_ADMIN);
  assert.equal(quarantined.data.peers[0].quarantined, true, "hub-b peer should be quarantined");
  await click("[data-action='bridge-quarantine-open'][data-mode='unquarantine']");
  await waitFor("document.querySelector('#bridge-quarantine-confirm')", 8000, "unquarantine modal");
  await click("#bridge-quarantine-confirm");
  await click("#bridge-quarantine-submit-btn");
  await waitApi(async () => {
    const b = await overview(BASE_B, TOKEN_B_ADMIN);
    const p = (b.data.peers || [])[0];
    return Boolean(p && p.quarantined === false && p.connected === true);
  }, 25000, "peer reconnected after unquarantine");
  mark("隔离/解除沿用既有桥隔离能力", "quarantined=true then reconnected");

  await goBridgePage();
  await click("[data-action='bridge-manual-open']");
  await waitFor("document.querySelector('#bridge-manual-pubkey')", 8000, "manual pin modal");
  await fill("#bridge-manual-pubkey", EXPECT_B_PUB);
  await waitFor("document.querySelector('#bridge-manual-fp').innerText === " + JSON.stringify(EXPECT_B_FP), 8000, "live fingerprint matches expected");
  await shot("11-b-manual-pin-wizard.png");
  await click(".modal-foot [data-action='close-modal']");
  await waitFor("!document.querySelector('#bridge-manual-pubkey')", 8000, "manual modal closed");
  mark("手动互 pin 高级向导与实时指纹", "live fingerprint=" + EXPECT_B_FP);

  await goto(BASE_B + "/console/");
  await login(TOKEN_B_VIEWER, "viewer.li");
  await goBridgePage();
  const viewerText = await pageText();
  assert.ok(!(await exists("[data-action='bridge-invite-open']")), "viewer must not see invite button");
  assert.ok(!(await exists("[data-action='bridge-edit-open']")), "viewer must not see edit button");
  assert.ok(viewerText.includes("仅 ops 角色可生成邀请码"), "viewer should see ops-only note");
  await shot("12-b-viewer-readonly.png");
  const rInvite = await hubCall("POST", BASE_B, "/hub/v1/bridge-admin/invitations", TOKEN_B_VIEWER, { confirm: true });
  assert.equal(rInvite.status, 403, "viewer invite must be 403");
  const rPatch = await hubCall("PATCH", BASE_B, "/hub/v1/bridge-admin/peers/hub-a", TOKEN_B_VIEWER, { note: "x", confirm: true });
  assert.equal(rPatch.status, 403, "viewer patch must be 403");
  const rDelete = await hubCall("DELETE", BASE_B, "/hub/v1/bridge-admin/peers/hub-a?confirm=hub-a", TOKEN_B_VIEWER, { confirm: "hub-a" });
  assert.equal(rDelete.status, 403, "viewer delete must be 403");
  const rJoin = await hubCall("POST", BASE_B, "/hub/v1/bridge-admin/requests/any/decision", TOKEN_B_VIEWER, { decision: "approved" });
  assert.equal(rJoin.status, 403, "viewer decision must be 403");
  mark("越权 403（只读身份界面隐藏写入口 + 服务端拒绝）", "invite/patch/delete/decision all 403");

  await goto(BASE_B + "/console/");
  await login(TOKEN_B_ADMIN, "user/it-ops");
  await goBridgePage();
  await waitFor("document.querySelector(\"[data-action='bridge-delete-open']\")", 12000, "delete button present");
  await click("[data-action='bridge-delete-open']");
  await waitFor("document.querySelector('#bridge-delete-confirm')", 8000, "delete modal");
  assert.equal(await isDisabled("#bridge-delete-submit-btn"), true, "delete submit must be disabled before typing peer id");
  await fill("#bridge-delete-confirm", "hub-a");
  await waitFor("!document.querySelector('#bridge-delete-submit-btn').disabled", 8000, "delete submit enabled after typing peer id");
  await shot("13-b-delete-confirm.png");
  await click("#bridge-delete-submit-btn");
  await waitFor("!document.querySelector(\"[data-action='bridge-edit-open']\")", 15000, "peer row removed after delete");
  await shot("14-b-peer-deleted.png");
  const afterDelete = await overview(BASE_B, TOKEN_B_ADMIN);
  assert.equal((afterDelete.data.peers || []).length, 0, "hub-b peer list should be empty after delete");
  mark("删除对端（强确认 + 审计）", "peer removed via console");

  assert.equal(pageErrors.filter((e) => !String(e).includes("favicon")).length, 0, "console page should have no JS errors: " + JSON.stringify(pageErrors.slice(0, 5)));
  log("ALL CHECKS PASSED: " + checks.length);
  if (EVIDENCE) {
    writeFileSync(EVIDENCE, JSON.stringify({ pass: true, checks, page_errors: pageErrors, finished_at: new Date().toISOString() }, null, 2));
  }
}

run().then(() => {
  killBrowser();
  process.exit(0);
}).catch((err) => {
  console.error("[r20-ui-e2e] FAILED: " + (err && err.stack ? err.stack : String(err)));
  if (EVIDENCE) {
    try {
      writeFileSync(EVIDENCE, JSON.stringify({ pass: false, checks, error: String(err && err.message ? err.message : err), page_errors: pageErrors, failed_at: new Date().toISOString() }, null, 2));
    } catch (werr) {
      void werr;
    }
  }
  killBrowser();
  process.exit(1);
});
