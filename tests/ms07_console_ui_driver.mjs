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
  owner: ENV.MS07_TOKEN_OWNER,
  ops: ENV.MS07_TOKEN_OPS,
  carol: ENV.MS07_TOKEN_CAROL,
};
const FIX = {
  taskS2: ENV.MS07_TASK_S2,
  secretParam: ENV.MS07_SECRET_PARAM,
  secretPlan: ENV.MS07_SECRET_PLAN,
  secretImpact: ENV.MS07_SECRET_IMPACT,
  s2SituationKey: ENV.MS07_SIT_S2_KEY,
  eventSecret: ENV.MS07_EVENT_SECRET,
  situationSecret: ENV.MS07_SITUATION_SECRET,
  taskUnknown: ENV.MS07_TASK_UNKNOWN,
  expiredApproval: ENV.MS07_EXPIRED_APPROVAL,
  conflictApproval: ENV.MS07_CONFLICT_APPROVAL,
  conflictTask: ENV.MS07_CONFLICT_TASK,
  conflictDigest: ENV.MS07_CONFLICT_DIGEST,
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
  "--window-size=1440,1000",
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

const WATCHDOG_MS = 150000;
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
      if (resp.ok) {
        return await resp.json();
      }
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
  if (!page || !page.webSocketDebuggerUrl) {
    throw new Error("no page target in CDP list");
  }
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
      if (!p) {
        return;
      }
      pending.delete(msg.id);
      if (msg.error) {
        p.reject(new Error(p.method + ": " + JSON.stringify(msg.error)));
      } else {
        p.resolve(msg.result || {});
      }
      return;
    }
    if (msg.method === "Network.requestWillBeSent") {
      const u = msg.params && msg.params.request ? msg.params.request.url : "";
      if (u) {
        requests.push({ url: u, type: msg.params.type || "" });
      }
    }
    if (msg.method === "Runtime.exceptionThrown") {
      const d = msg.params && msg.params.exceptionDetails;
      pageErrors.push(d && d.exception ? (d.exception.description || d.text) : "exception");
    }
    if (msg.method === "Runtime.consoleAPICalled") {
      const p = msg.params || {};
      const text = (p.args || []).map((a) => a.value !== undefined ? String(a.value) : (a.description || "")).join(" ");
      if (p.type === "error") {
        pageErrors.push(text);
      }
      if (text.includes("Content Security Policy") || text.includes("Refused to")) {
        cspViolations.push(text);
      }
    }
  };
  await send("Page.enable");
  await send("Runtime.enable");
  await send("Network.enable");
  await send("Emulation.setDeviceMetricsOverride", { width: 1440, height: 1000, deviceScaleFactor: 1, mobile: false });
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
      if (await evaluate("!!(" + expression + ")")) {
        return;
      }
    } catch (err) {
      void err;
    }
    await sleep(100);
  }
  let body = "";
  try {
    body = await evaluate("document.body ? document.body.innerText.slice(0, 2500) : ''");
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
      if (v) {
        return v;
      }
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

async function clickText(text, selector) {
  const sel = selector || "button";
  const ok = await evaluate("(() => { const els = Array.from(document.querySelectorAll(" + JSON.stringify(sel) + ")); const el = els.find((x) => x.textContent.trim() === " + JSON.stringify(text) + " && !x.disabled && x.offsetParent !== null); if (!el) return false; el.scrollIntoView({block:'center'}); el.click(); return true; })()");
  if (!ok) {
    throw new Error("button not found or disabled: " + text);
  }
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
  await sleep(200);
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

async function shotFull(name) {
  const metrics = await send("Page.getLayoutMetrics");
  const size = metrics.cssContentSize || metrics.contentSize;
  const width = Math.max(320, Math.ceil(size.width));
  const height = Math.max(320, Math.ceil(size.height));
  const res = await send("Page.captureScreenshot", {
    format: "png",
    captureBeyondViewport: true,
    clip: { x: 0, y: 0, width, height, scale: 1 },
  });
  writeFileSync(join(SHOTS, name), Buffer.from(res.data, "base64"));
  log("screenshot " + name + " full " + width + "x" + height);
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
  await ensureAutoRefresh(true);
  await sleep(300);
}

async function logout() {
  await click("#logout-btn");
  await waitFor("!document.getElementById('login-view').hidden && document.getElementById('app-view').hidden", 10000, "logged out");
}

async function nav(view) {
  await click(".nav-item[data-view='" + view + "']");
  await sleep(250);
}

async function api(token, method, path, body) {
  const headers = { Authorization: "Bearer " + token };
  if (body !== undefined) {
    headers["Content-Type"] = "application/json";
  }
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

async function waitTaskStatus(taskId, status) {
  return await waitApi(async () => {
    const r = await api(TOKENS.owner, "GET", "/hub/v1/tasks/" + encodeURIComponent(taskId));
    if (r.status === 200 && r.data && r.data.status === status) {
      return r.data;
    }
    return null;
  }, 25000, "task " + taskId + " status=" + status);
}

async function findApproval(taskId, status) {
  const r = await api(TOKENS.owner, "GET", "/hub/v1/approvals");
  assert.equal(r.status, 200);
  return (r.data.approvals || []).find((a) => a.task_id === taskId && (!status || a.status === status)) || null;
}

async function waitApproval(taskId, status) {
  return await waitApi(async () => await findApproval(taskId, status), 20000, "approval for " + taskId + " " + status);
}

async function waitCardStatus(approvalId, status) {
  await waitFor("(() => { const el = document.querySelector('[data-approval-id=\"" + approvalId + "\"]'); return el && el.dataset.status === " + JSON.stringify(status) + "; })()", 15000, "approval card " + approvalId + " status " + status);
}

async function cardText(approvalId) {
  return await pageText('[data-approval-id="' + approvalId + '"]');
}

async function run() {
  await connectCDP();
  log("cdp connected");

  await goto(FILE_URL);
  await waitFor("!document.getElementById('login-view').hidden", 10000, "offline login view");
  const radius = await evaluate("getComputedStyle(document.querySelector('.login-card')).borderRadius");
  assert.ok(radius && radius !== "0px", "offline css must load");
  await click("#login-btn");
  await waitFor("!document.getElementById('login-error').hidden", 5000, "offline login validation");
  const offlineRequests = requests.slice();
  for (const req of offlineRequests) {
    assert.ok(req.url.startsWith("file://") || req.url.startsWith("data:"), "offline file page must not request external url: " + req.url);
  }
  await shot("01-offline-file-login.png");
  log("offline file console ok");

  await goto(CONSOLE_URL);
  await login(TOKENS.alice, "alice");
  await waitFor("document.getElementById('panel-overview').innerText.includes('alice')", 10000, "overview identity");

  await nav("estop");
  await waitFor("document.getElementById('estop-engage-btn')", 10000, "estop form");
  assert.equal(await isDisabled("#estop-engage-btn"), true, "alice must not trigger global estop");
  await fill("#takeover-target", "task-s2-ui");
  assert.equal(await isDisabled("#takeover-engage-btn"), true, "alice must not take over tasks");
  const denyEstop = await api(TOKENS.alice, "POST", "/hub/v1/estop", { scope: "global", reason: "ui deny" });
  assert.equal(denyEstop.status, 403);
  const denyTakeover = await api(TOKENS.alice, "POST", "/hub/v1/takeover", { scope: "task", target: FIX.taskS2, reason: "ui deny" });
  assert.equal(denyTakeover.status, 403);
  const denyUnknown = await api(TOKENS.alice, "POST", "/hub/v1/unknown/resolve", { task_id: FIX.taskUnknown, run_id: "run-1", step_id: "step-1", resolution: "executed" });
  assert.equal(denyUnknown.status, 403);

  await nav("unknown");
  await waitFor("document.getElementById('panel-unknown').innerText.includes(" + JSON.stringify(FIX.taskUnknown) + ")", 12000, "unknown fixture visible");
  assert.equal(await isDisabled("[data-unknown-resolve]"), true, "alice must not resolve unknown");
  assert.ok((await pageText("#panel-unknown")).includes("无 ops 角色"));

  await nav("situation");
  await waitFor("document.getElementById('panel-situation').innerText.includes('已摘要化')", 12000, "situation trimmed");
  let sitText = await pageText("#panel-situation");
  assert.ok(sitText.includes("超出敏感度上限"));
  assert.ok(!sitText.includes(FIX.situationSecret), "situation secret must not leak to alice");

  await nav("events");
  await waitFor("document.getElementById('panel-events').innerText.includes('已按敏感度摘要裁剪')", 12000, "events trimmed");
  let evText = await pageText("#panel-events");
  assert.ok(!evText.includes(FIX.eventSecret), "S2 event secret must not leak to alice");
  assert.ok(evText.includes("重放"));

  await nav("tasks");
  await waitFor("document.querySelector('tr[data-task-id=\"" + FIX.taskS2 + "\"]')", 12000, "S2 task row");
  await click("tr[data-task-id='" + FIX.taskS2 + "']");
  await waitFor("document.getElementById('panel-tasks').innerText.includes('敏感度裁剪')", 10000, "S2 task trimmed detail");
  let taskPanelText = await pageText("#panel-tasks");
  assert.ok(!taskPanelText.includes(FIX.secretParam), "trimmed task must not leak params");
  assert.ok(!taskPanelText.includes("man-s2-ui"), "trimmed task must not leak manifest");

  const alert1 = await createAlert("console e2e single approval");
  const task1 = await waitTaskForAlert(alert1.alert.id, "waiting_approval");
  await waitFor("document.getElementById('panel-tasks').innerText.includes(" + JSON.stringify(alert1.alert.id) + ")", 25000, "new demo task visible in console");
  await nav("tasks");
  await waitFor("document.querySelector('tr[data-task-id=\"" + task1.task_id + "\"]')", 12000, "task1 row");
  await click("tr[data-task-id='" + task1.task_id + "']");
  await waitFor("document.getElementById('panel-tasks').innerText.includes('step-3')", 12000, "task1 steps detail");
  const cancelDisabled = await evaluate("(() => { const b = Array.from(document.querySelectorAll('#panel-tasks button')).find((x) => x.textContent.includes('取消任务')); return b ? b.disabled : null; })()");
  assert.equal(cancelDisabled, true, "alice cannot cancel requester-owned trigger task");
  await shot("03-alice-task-detail.png");

  await nav("events");
  await waitFor("document.getElementById('panel-events').innerText.includes(" + JSON.stringify(alert1.alert.id) + ")", 12000, "demo event visible");
  evText = await pageText("#panel-events");
  assert.ok(evText.includes("alerting"), "event source should be alerting");
  assert.ok(evText.includes("l1_entered") && evText.includes("l1_passed") && evText.includes("triggered") && evText.includes("consumer_funnel"));
  await shot("02-alice-events-funnel.png");
  log("alice views and trimming ok");

  await logout();
  await login(TOKENS.bob, "bob");
  const appr1 = await waitApproval(task1.task_id, "pending");
  await nav("approvals");
  await waitFor("document.querySelector('[data-approval-id=\"" + appr1.approval_id + "\"]')", 12000, "approval card for task1");
  const card1 = await cardText(appr1.approval_id);
  assert.ok(card1.includes("alerting.ack_ticket"));
  assert.ok(card1.includes("可逆写 · 单人"));
  assert.ok(card1.includes("所需人数"));
  assert.ok(card1.includes("0/1"));
  assert.ok(card1.includes("args_digest"));
  assert.ok(card1.includes(appr1.args_digest));
  assert.ok(card1.includes("摘要：") && card1.includes("影响：") && card1.includes("回滚："));
  assert.ok(card1.includes("剩余时间"));
  await shot("04-bob-single-approval.png");
  await click('[data-approval-id="' + appr1.approval_id + '"] [data-action="approve"]');
  await waitApi(async () => {
    const a = await findApproval(task1.task_id, "approved");
    return a;
  }, 15000, "approval1 approved");
  await waitTaskStatus(task1.task_id, "succeeded");
  await waitApi(async () => {
    const tk = await getTicket(alert1.ticket.id);
    return tk.status === "acknowledged" && (tk.actions || []).length === 1;
  }, 15000, "ticket1 acknowledged once");
  await nav("tasks");
  await waitFor("(() => { const tr = document.querySelector('tr[data-task-id=\"" + task1.task_id + "\"]'); return tr && tr.innerText.includes('succeeded'); })()", 12000, "task1 succeeded in UI");
  log("single approval ok");

  const alert2 = await createAlert("console e2e irreversible");
  const intentResp = await api(TOKENS.alice, "POST", "/hub/v1/intents", {
    text: "关闭工单 " + alert2.ticket.id,
    idempotency_key: "ui-close-" + Date.now(),
    task_hint: {
      skill_id: "ticket-close",
      skill_version: "1.0.0",
      touchpoint_id: TPID,
      context: { alert_id: alert2.alert.id, ticket_id: alert2.ticket.id },
    },
  });
  assert.equal(intentResp.status, 200, JSON.stringify(intentResp.data));
  const task2id = intentResp.data.task_id;
  assert.ok(task2id);
  await waitTaskStatus(task2id, "waiting_approval");
  const appr2 = await waitApproval(task2id, "pending");
  assert.equal(appr2.required_approvals, 2);
  await nav("approvals");
  await waitFor("document.querySelector('[data-approval-id=\"" + appr2.approval_id + "\"]')", 12000, "irreversible approval card");
  const card2 = await cardText(appr2.approval_id);
  assert.ok(card2.includes("不可逆写 · 双人"));
  assert.ok(card2.includes("2 人（已批准 0/2）"));
  await click('[data-approval-id="' + appr2.approval_id + '"] [data-action="approve"]');
  await waitFor("document.querySelector('[data-approval-id=\"" + appr2.approval_id + "\"]')?.innerText.includes('已批准 1/2')", 12000, "two person progress 1/2");
  await shot("05-bob-two-person-progress.png");
  const stillOpen = await getTicket(alert2.ticket.id);
  assert.equal(stillOpen.status, "open");
  await logout();
  await login(TOKENS.dave, "dave");
  await nav("approvals");
  await waitFor("document.querySelector('[data-approval-id=\"" + appr2.approval_id + "\"]')?.innerText.includes('已批准 1/2')", 12000, "dave sees progress 1/2");
  await click('[data-approval-id="' + appr2.approval_id + '"] [data-action="approve"]');
  await waitApi(async () => await findApproval(task2id, "approved"), 15000, "irreversible approval final approved");
  await waitTaskStatus(task2id, "succeeded");
  await waitApi(async () => {
    const tk = await getTicket(alert2.ticket.id);
    return tk.status === "closed" && (tk.actions || []).length === 1;
  }, 15000, "ticket2 closed once");
  log("irreversible double approval ok");

  const alert3 = await createAlert("console e2e reject");
  const task3 = await waitTaskForAlert(alert3.alert.id, "waiting_approval");
  const appr3 = await waitApproval(task3.task_id, "pending");
  await logout();
  await login(TOKENS.bob, "bob");
  await nav("approvals");
  await waitFor("document.querySelector('[data-approval-id=\"" + appr3.approval_id + "\"]')", 12000, "reject approval card");
  assert.equal(await evaluate("document.querySelector('[data-approval-id=\"" + appr3.approval_id + "\"] [data-action=\"reject\"]').disabled"), true, "reject must require reason");
  await fill('[data-approval-id="' + appr3.approval_id + '"] input.comment', "risk not accepted by oncall");
  assert.equal(await evaluate("document.querySelector('[data-approval-id=\"" + appr3.approval_id + "\"] [data-action=\"reject\"]').disabled"), false, "reject enabled after reason");
  await click('[data-approval-id="' + appr3.approval_id + '"] [data-action="reject"]');
  await waitApi(async () => await findApproval(task3.task_id, "rejected"), 15000, "approval rejected");
  const failedTask = await waitTaskStatus(task3.task_id, "failed");
  assert.equal(failedTask.reason, "approval_rejected");
  const ticket3 = await getTicket(alert3.ticket.id);
  assert.equal(ticket3.status, "open");
  await nav("approvals");
  await selectValue("#approval-filter", "all");
  await waitFor("document.querySelector('[data-approval-id=\"" + appr3.approval_id + "\"]')?.dataset.status === 'rejected'", 12000, "rejected card visible");
  await shot("06-reject.png", '[data-approval-id="' + appr3.approval_id + '"]');
  log("reject ok");

  await waitFor("document.querySelector('[data-approval-id=\"" + FIX.expiredApproval + "\"]')?.dataset.status === 'expired'", 12000, "expired approval card");
  const expCard = await pageText('[data-approval-id="' + FIX.expiredApproval + '"]');
  assert.ok(expCard.includes("已过期"));
  assert.equal(await isDisabled('[data-approval-id="' + FIX.expiredApproval + '"] [data-action="approve"]'), true);
  assert.equal(await isDisabled('[data-approval-id="' + FIX.expiredApproval + '"] [data-action="reject"]'), true);
  await shot("07-expired.png", '[data-approval-id="' + FIX.expiredApproval + '"]');
  log("expired approval display ok");

  await selectValue("#approval-filter", "pending");
  await waitFor("document.querySelector('[data-approval-id=\"" + FIX.conflictApproval + "\"]')?.dataset.status === 'pending'", 12000, "conflict approval card");
  await ensureAutoRefresh(false);
  await sleep(600);
  const extApprove = await api(TOKENS.bob, "POST", "/hub/v1/approvals/" + FIX.conflictApproval + "/decision", {
    approval_id: FIX.conflictApproval,
    args_digest: FIX.conflictDigest,
    decision: "approved",
    comment: "approved externally",
  });
  assert.equal(extApprove.status, 200, JSON.stringify(extApprove.data));
  await sleep(250);
  const staleStatus = await evaluate("document.querySelector('[data-approval-id=\"" + FIX.conflictApproval + "\"]')?.dataset.status");
  assert.equal(staleStatus, "pending", "auto refresh pause must keep stale card");
  await click('[data-approval-id="' + FIX.conflictApproval + '"] [data-action="approve"]');
  await waitFor("document.querySelector('[data-approval-id=\"" + FIX.conflictApproval + "\"]')?.innerText.includes('审批状态冲突')", 15000, "conflict banner");
  await waitCardStatus(FIX.conflictApproval, "approved");
  await shot("08-conflict.png");
  await ensureAutoRefresh(true);
  log("conflict display ok");

  const alert4 = await createAlert("console e2e estop inflight");
  const task4 = await waitTaskForAlert(alert4.alert.id, "waiting_approval");
  const appr4 = await waitApproval(task4.task_id, "pending");
  await logout();
  await login(TOKENS.owner, "owner");
  await nav("estop");
  await selectValue("#estop-scope", "global");
  await fill("#estop-reason", "ui global drill");
  await click("#estop-engage-btn");
  await waitFor("!document.getElementById('estop-banner').hidden && document.getElementById('estop-banner').innerText.includes('急停生效中')", 12000, "estop banner");
  await waitFor("document.getElementById('panel-estop').innerText.includes('ui global drill')", 12000, "active estop listed");
  await waitTaskStatus(task4.task_id, "canceled");
  await waitApi(async () => {
    const r = await api(TOKENS.owner, "GET", "/hub/v1/approvals/" + appr4.approval_id);
    return r.status === 200 && r.data.status === "canceled";
  }, 15000, "in-flight approval canceled");
  const alert5 = await createAlert("console e2e estop blocked");
  await sleep(1800);
  const afterEstopTasks = await listTasks();
  assert.ok(!afterEstopTasks.some((t) => String(t.intent_summary || "").includes(alert5.alert.id)), "global estop must block new task");
  const pipeBlocked = await api(TOKENS.owner, "GET", "/hub/v1/pipeline");
  assert.ok(pipeBlocked.data.funnel.estop_blocked >= 1, "estop_blocked funnel count must increment");
  await shot("09-estop.png");
  await clickText("解除");
  await waitFor("document.getElementById('estop-banner').hidden", 12000, "estop banner hidden after release");
  await waitFor("!document.getElementById('panel-estop').innerText.includes('ui global drill')", 12000, "active estop removed");
  const alert6 = await createAlert("console e2e resumed after estop");
  const task6 = await waitTaskForAlert(alert6.alert.id, "waiting_approval");
  assert.ok(task6.task_id);
  await nav("tasks");
  await waitFor("document.getElementById('panel-tasks').innerText.includes(" + JSON.stringify(alert6.alert.id) + ")", 20000, "task visible after estop release");
  log("global estop ok");

  const alert7 = await createAlert("console e2e takeover");
  const task7 = await waitTaskForAlert(alert7.alert.id, "waiting_approval");
  const appr7 = await waitApproval(task7.task_id, "pending");
  await nav("estop");
  await selectValue("#takeover-scope", "task");
  await fill("#takeover-target", task7.task_id);
  await fill("#takeover-reason", "ui takeover drill");
  await click("#takeover-engage-btn");
  await waitFor("document.getElementById('panel-estop').innerText.includes('ui takeover drill')", 12000, "takeover listed");
  await waitFor("document.getElementById('panel-estop').innerText.includes('当前态势') && document.getElementById('panel-estop').innerText.includes('未闭环 Step') && document.getElementById('panel-estop').innerText.includes('待审批项')", 12000, "takeover handoff sections");
  const handoffText = await pageText("#panel-estop");
  assert.ok(handoffText.includes(task7.task_id));
  assert.ok(handoffText.includes(appr7.approval_id), "handoff must contain pending approval");
  assert.ok(handoffText.includes("操作单") && handoffText.includes("建议"));
  await waitFor("!document.getElementById('estop-banner').hidden && document.getElementById('estop-banner').innerText.includes('手动接管生效中')", 8000, "takeover banner");
  await shotFull("10-takeover-handoff.png");
  const approveWhileTakeover = await api(TOKENS.bob, "POST", "/hub/v1/approvals/" + appr7.approval_id + "/decision", {
    approval_id: appr7.approval_id,
    args_digest: appr7.args_digest,
    decision: "approved",
    comment: "approved during takeover",
  });
  assert.equal(approveWhileTakeover.status, 200);
  await sleep(1600);
  const ticket7 = await getTicket(alert7.ticket.id);
  assert.equal(ticket7.status, "open", "taken over task must not auto execute");
  const task7Now = await api(TOKENS.owner, "GET", "/hub/v1/tasks/" + task7.task_id);
  assert.notEqual(task7Now.data.status, "succeeded");
  assert.equal(task7Now.data.takeover_active, true);
  await clickText("交还");
  await waitFor("!document.getElementById('panel-estop').innerText.includes('ui takeover drill')", 12000, "takeover released");
  await waitTaskStatus(task7.task_id, "succeeded");
  await waitApi(async () => {
    const tk = await getTicket(alert7.ticket.id);
    return tk.status === "acknowledged" && (tk.actions || []).length === 1;
  }, 15000, "ticket7 acknowledged after takeover release");
  log("manual takeover ok");

  const lowTakeover = await api(TOKENS.owner, "POST", "/hub/v1/takeover", { scope: "task", target: FIX.taskS2, reason: "low privilege handoff check" });
  assert.equal(lowTakeover.status, 200, JSON.stringify(lowTakeover.data));
  assert.equal(lowTakeover.data.active, true);
  await logout();
  await login(TOKENS.alice, "alice");
  const aliceTakeoverList = await api(TOKENS.alice, "GET", "/hub/v1/takeover");
  assert.equal(aliceTakeoverList.status, 200);
  const aliceTk = (aliceTakeoverList.data.takeovers || []).find((r) => r.scope === "task" && r.target === FIX.taskS2);
  assert.ok(aliceTk && aliceTk.handoff, "same-dept low-priv user must receive a trimmed takeover handoff");
  const aliceRaw = JSON.stringify(aliceTakeoverList.data);
  for (const secret of [FIX.secretParam, FIX.secretPlan, FIX.secretImpact, FIX.situationSecret, FIX.eventSecret]) {
    assert.ok(!aliceRaw.includes(secret), "alice takeover API leaked secret " + secret);
  }
  const aliceHO = aliceTk.handoff;
  assert.ok(Array.isArray(aliceHO.unclosed_steps) && aliceHO.unclosed_steps.length >= 1, "trimmed handoff must keep unclosed step rows");
  assert.equal(aliceHO.unclosed_steps[0].trimmed, true, "low-priv step must be trimmed");
  assert.equal(aliceHO.unclosed_steps[0].params, undefined, "low-priv step must not expose params");
  assert.equal(aliceHO.unclosed_steps[0].plan_reason, undefined, "low-priv step must not expose plan reason");
  assert.equal(aliceHO.unclosed_steps[0].expected_impact, undefined, "low-priv step must not expose expected impact");
  const aliceSit = aliceHO.situation && aliceHO.situation.situation ? aliceHO.situation.situation[FIX.s2SituationKey] : null;
  assert.ok(aliceSit, "trimmed handoff must include situation summary row");
  assert.equal(aliceSit.trimmed, true, "S2 situation must be summarized for S1 caller");
  assert.equal(aliceSit.detail_secret, undefined, "trimmed situation must not expose detail secret");
  const carolTakeoverList = await api(TOKENS.carol, "GET", "/hub/v1/takeover");
  assert.equal(carolTakeoverList.status, 200);
  assert.ok(!(carolTakeoverList.data.takeovers || []).some((r) => r.scope === "task" && r.target === FIX.taskS2), "cross-dept user must not see takeover record");
  await nav("estop");
  await waitFor("document.getElementById('panel-estop').innerText.includes(" + JSON.stringify(FIX.taskS2) + ") && document.getElementById('panel-estop').innerText.includes('当前态势') && document.getElementById('panel-estop').innerText.includes('未闭环 Step') && document.getElementById('panel-estop').innerText.includes('待审批项') && document.getElementById('panel-estop').innerText.includes('已裁剪')", 12000, "alice trimmed takeover handoff panel");
  const alicePanel = await pageText("#panel-estop");
  for (const secret of [FIX.secretParam, FIX.secretPlan, FIX.secretImpact, FIX.situationSecret, FIX.eventSecret]) {
    assert.ok(!alicePanel.includes(secret), "alice console takeover handoff leaked secret " + secret);
  }
  assert.ok(alicePanel.includes("S2/S3 摘要化"), "alice console must show summarized situation badge");
  await shotFull("15-alice-takeover-trimmed.png");
  await logout();
  await login(TOKENS.owner, "owner");
  const relLow = await api(TOKENS.owner, "POST", "/hub/v1/takeover/release", { scope: "task", target: FIX.taskS2 });
  assert.equal(relLow.status, 200, JSON.stringify(relLow.data));
  await nav("estop");
  await waitFor("!document.getElementById('panel-estop').innerText.includes(" + JSON.stringify(FIX.taskS2) + ")", 12000, "low-priv takeover released");
  log("low-priv takeover handoff trimmed ok");

  await nav("audit");
  await waitFor("document.getElementById('panel-audit').innerText.includes('valid=true')", 12000, "audit chain valid");
  const chainValid = await evaluate("document.querySelector('[data-chain-valid]')?.dataset.chainValid");
  assert.equal(chainValid, "true");
  await selectValue("#audit-filter-type", "takeover");
  await waitFor("document.getElementById('audit-table-slot').innerText.includes('taken_over') && document.getElementById('audit-table-slot').innerText.includes('released')", 12000, "takeover audit filter");
  const auditFiltered = await pageText("#audit-table-slot");
  assert.ok(auditFiltered.includes("unclosed_steps="), "takeover audit detail should include handoff summary");
  assert.ok(!auditFiltered.includes("degraded:"), "event_type filter must exclude other event types");
  await fill("#audit-filter-task", task7.task_id);
  await waitFor("document.getElementById('audit-table-slot').innerText.includes(" + JSON.stringify(task7.task_id) + ")", 8000, "audit task filter");
  await shot("11-audit-takeover-and-chain.png");
  await fill("#audit-filter-task", "");
  await waitFor("document.querySelectorAll('#receipt-section-slot tbody tr').length > 0", 10000, "receipt rows");
  await click("#receipt-section-slot tbody tr");
  await waitFor("document.getElementById('receipt-section-slot').innerText.includes('签名验证') && document.getElementById('receipt-section-slot').innerText.includes('valid=true')", 10000, "receipt detail");
  const receiptText = await pageText("#receipt-section-slot");
  assert.ok(receiptText.includes("验签通过"));
  assert.ok(receiptText.includes("args_digest") && receiptText.includes("result_digest"));
  assert.ok(receiptText.includes("幂等命中") && receiptText.includes("对账状态"));
  await shot("12-receipt-detail.png", "#receipt-section-slot .mt12");
  log("audit and receipt ok");

  await logout();
  await login(TOKENS.ops, "ops");
  await nav("unknown");
  await waitFor("document.getElementById('panel-unknown').innerText.includes(" + JSON.stringify(FIX.taskUnknown) + ")", 12000, "unknown queue ops view");
  assert.equal(await isDisabled("[data-unknown-resolve]"), false, "ops resolve button must be enabled");
  await fill("[data-unknown-reason]", "checked source system manually");
  await click("[data-unknown-resolve]");
  await waitFor("document.getElementById('panel-unknown').innerText.includes('resolved_executed')", 12000, "unknown resolved status");
  assert.equal(await isDisabled("[data-unknown-resolve]"), true, "resolved unknown button disabled");
  await shot("13-unknown-resolved.png", "[data-unknown-resolve]");
  await clickText("查看处置审计");
  await waitFor("document.getElementById('audit-table-slot').innerText.includes('resolved_executed')", 12000, "unknown resolution audit record");
  log("unknown resolution ok");

  await logout();
  const tokenResp = await fetchWithTimeout(TOKEN_URL, {}, 15000);
  const tokenJson = await tokenResp.json();
  await login(tokenJson.token, "shortlived");
  await waitFor("!document.getElementById('login-view').hidden && !document.getElementById('login-error').hidden && document.getElementById('login-error').innerText.includes('会话已失效')", 30000, "session expired redirect");
  await shot("14-session-expired.png");
  assert.ok((await pageText("#login-error")).includes("会话已失效"));
  log("session expiry handling ok");

  assert.equal(cspViolations.length, 0, "CSP violations: " + JSON.stringify(cspViolations));
  assert.equal(pageErrors.filter((e) => !String(e).includes("Failed to load resource") && !String(e).includes("favicon")).length, 0, "page errors: " + JSON.stringify(pageErrors));
  const allowedOrigin = new URL(HUB_BASE).origin;
  for (const req of requests) {
    if (req.url.startsWith("file://") || req.url.startsWith("data:") || req.url.startsWith("about:")) {
      continue;
    }
    const u = new URL(req.url);
    const isWs = u.protocol === "ws:" || u.protocol === "wss:";
    const origin = (isWs ? (u.protocol === "wss:" ? "https://" : "http://") + u.host : u.origin);
    assert.equal(origin, allowedOrigin, "console must only contact hub origin, saw " + req.url);
  }
  log("no external requests, no CSP violations");
  console.log("UI E2E PASS");
}

let exitCode = 0;
try {
  await run();
} catch (err) {
  console.error("[ui-e2e] FAILED: " + (err && err.stack ? err.stack : String(err)));
  exitCode = 1;
} finally {
  try {
    await send("Browser.close");
  } catch (err) {
    void err;
  }
  try {
    if (ws) {
      ws.close();
    }
  } catch (err) {
    void err;
  }
  killBrowser();
}
process.exit(exitCode);
