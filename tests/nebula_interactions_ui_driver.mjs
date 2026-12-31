import assert from "node:assert/strict";
import { spawn, spawnSync } from "node:child_process";
import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { setTimeout as sleep } from "node:timers/promises";

const ENV = process.env;
const BROWSER = ENV.NEBULA_BROWSER;
const CDP_PORT = ENV.NEBULA_CDP_PORT;
const USER_DATA_DIR = ENV.NEBULA_USER_DATA_DIR;
const BASE_B = ENV.NEBULA_BASE_B;
const TOKEN_OPS = ENV.NEBULA_TOKEN_OPS;
const TOKEN_APPROVER = ENV.NEBULA_TOKEN_APPROVER;
const SHOTS = ENV.NEBULA_SHOTS_DIR;
const EVIDENCE = ENV.NEBULA_EVIDENCE_PATH;
const CTRL_A = ENV.NEBULA_CTRL_A;
const CTRL_TOKEN = ENV.NEBULA_CTRL_TOKEN;
const CORR = ENV.NEBULA_CORR;
const TASK_B = ENV.NEBULA_TASK_B;
const INITIAL_FP = ENV.NEBULA_INITIAL_FP;
mkdirSync(SHOTS, { recursive: true });

const checks = [];
function log(msg) {
  console.log("[nebula-ui-e2e] " + msg);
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

const WATCHDOG_MS = 210000;
setTimeout(() => {
  console.error("[nebula-ui-e2e] FAILED: driver watchdog timeout after " + WATCHDOG_MS + "ms");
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
      reject: (err) => { clearTimeout(timer); pending.delete(id); reject(err); },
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

async function pageTextNoTech() {
  return await evaluate("(() => { if (!document.body) return ''; const c = document.body.cloneNode(true); c.querySelectorAll('.tech-box').forEach((x) => x.remove()); return c.innerText; })()");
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

async function goPeersTab() {
  await click(".nav-link[data-route='manage'][data-param='bridge']");
  await waitFor("document.querySelector('#bridge-tabs')", 12000, "bridge tabs visible");
  await click("[data-action='bridge-tab'][data-tab='peers']");
  await waitFor("document.body.innerText.includes('桥身份密钥轮换') && document.body.innerText.includes('星桥对端')", 12000, "bridge peers tab visible");
  await waitAppIdle(8000, "peers tab idle");
}

async function ctrlA(method, path, body) {
  const headers = { "X-Admin-Token": CTRL_TOKEN };
  const opts = { method, headers };
  if (body !== undefined) {
    headers["Content-Type"] = "application/json";
    opts.body = JSON.stringify(body);
  }
  const resp = await fetchWithTimeout(CTRL_A + path, opts, 10000);
  const data = await resp.json();
  if (!resp.ok) throw new Error("control A " + method + " " + path + " -> " + resp.status + " " + JSON.stringify(data));
  return data;
}

const FORBIDDEN = [
  "outbound_expose", "inbound_use", "pending_approval", "suspended", "revoked", "legacy", "grants",
  "cap.manifest.v1", "cap.card.v1", "deleg.envelope.v2", "ERR_BRIDGE", "card_invalid", "signature_invalid",
  "due_soon", "unsynced", "local-governance", "fail-closed",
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
  assert.ok(initialText.includes("跨核能力授权聚合"), "aggregate card missing");
  assert.ok(initialText.includes("按需拉取细清单摘要"), "manifest pull entry missing");
  assertNoRawEnums(initialText, "grants initial");

  await click("[data-action='bridge-manifest-pull-open']");
  await waitFor("document.querySelector('#bridge-manifest-skill')", 8000, "manifest pull modal");
  await fill("#bridge-manifest-skill", "alert-triage");
  await fill("#bridge-manifest-version", "1.0.0");
  await click("#bridge-manifest-pull-btn");
  await waitFor("document.querySelector('#bridge-manifest-summary')", 15000, "manifest summary");
  const summaryText = await pageText();
  assert.ok(summaryText.includes("细清单摘要 · alert-triage@1.0.0"), "summary title missing");
  assert.ok(summaryText.includes("绑定工具"), "bound tools missing");
  assert.ok(summaryText.includes("输入字段"), "input fields missing");
  assert.ok(summaryText.includes("必填输入"), "required inputs missing");
  assert.ok(summaryText.includes("清单有效期至"), "manifest expiry missing");
  assert.ok(summaryText.includes("本次按需向对端拉取"), "fresh on-demand pull marker missing");
  assert.ok(summaryText.includes("不整包同步、不预先落全量清单"), "progressive disclosure note missing");
  assertNoRawEnums(await pageTextNoTech(), "manifest summary");
  await shot("01-manifest-summary.png");
  mark("委派前按需拉取对端细清单摘要", "L2 summary pulled on demand for alert-triage@1.0.0 with digest/tools/schema/limits");
  await click("#bridge-manifest-use-btn");
  await waitFor("document.querySelector('#bridge-grant-create-domain')", 8000, "prefilled inbound grant modal");
  const prefill = await evaluate("({ domain: document.querySelector('#bridge-grant-create-domain').value, skill: document.querySelector('#bridge-grant-create-skill').value, version: document.querySelector('#bridge-grant-create-version').value, digest: document.querySelector('#bridge-grant-create-digest').value })");
  assert.equal(prefill.domain, "alerting", "prefill domain mismatch");
  assert.equal(prefill.skill, "alert-triage", "prefill skill mismatch");
  assert.equal(prefill.version, "=1.0.0", "prefill version mismatch");
  assert.ok(String(prefill.digest).startsWith("sha256:"), "prefill manifest digest missing");
  await click(".modal-close");
  await waitFor("!document.querySelector('#bridge-grant-create-domain')", 8000, "prefill modal closed");
  mark("细清单摘要带入入站使用申请", "domain/version/manifest digest prefilled, still explicit per-skill grant");

  await click("[data-action='bridge-grant-batch-create-open']");
  await waitFor("document.querySelector('#bridge-grant-batch-domain-0')", 8000, "batch create modal");
  await selectValue("#bridge-grant-batch-direction", "inbound_use");
  await waitFor("!document.querySelector('#bridge-grant-batch-depts')", 6000, "inbound direction hides outbound fields");
  await fill("#bridge-grant-batch-domain-0", "alerting");
  await fill("#bridge-grant-batch-skill-0", "alert-triage");
  await fill("#bridge-grant-batch-version-0", "=1.0.0");
  await click("#bridge-grant-batch-add");
  await waitFor("document.querySelector('#bridge-grant-batch-domain-1')", 8000, "second batch row");
  await fill("#bridge-grant-batch-domain-1", "ticketing");
  await fill("#bridge-grant-batch-skill-1", "ticket-close");
  await fill("#bridge-grant-batch-version-1", "=1.0.0");
  await click("#bridge-grant-batch-confirm");
  const batchModalText = await pageText();
  assert.ok(batchModalText.includes("不支持通配符，不提供一键全开"), "batch explicit note missing");
  assert.ok(batchModalText.includes("各自审批与单独吊销"), "batch independent note missing");
  assertNoRawEnums(await pageTextNoTech(), "batch create modal");
  await shot("02-batch-apply-modal.png");
  await click("#bridge-grant-batch-submit-btn");
  await waitFor("!document.querySelector('#bridge-grant-batch-domain-0')", 15000, "batch create modal closed");
  await waitFor("document.body.innerText.includes('跨对端待审批授权（2）') && document.body.innerText.includes('ticket-close')", 15000, "batch pending aggregate visible");
  await waitAppIdle(8000, "batch pending idle");
  const pendText = await pageText();
  assert.ok(pendText.includes("跨核能力授权聚合"), "aggregate card title missing");
  assert.ok(pendText.includes("此处按对端聚合展示全部待审批授权"), "aggregate explanation missing");
  assert.ok(pendText.includes("仅审批人可执行批量审批"), "separation hint missing for ops");
  assertNoRawEnums(await pageTextNoTech(), "batch pending aggregate");
  await shot("03-batch-pending-aggregate.png");
  mark("跨核授权聚合视图与批量申请（逐条显式）", "two explicit grants pending in aggregate view; no wildcard, no one-click all");

  await goto(BASE_B + "/console/");
  await login(TOKEN_APPROVER, "approver-b");
  await goGrantsTab();
  await waitFor("document.querySelectorAll(\"input[id^='grant-select-']\").length >= 2", 12000, "pending grant checkboxes visible for approver");
  for (let i = 0; i < 2; i += 1) {
    const clicked = await evaluate("(() => { const el = Array.from(document.querySelectorAll(\"input[id^='grant-select-']\")).find((x) => !x.checked); if (!el) return false; el.click(); return true; })()");
    assert.ok(clicked, "failed to toggle pending grant checkbox " + i);
    await sleep(300);
  }
  await waitFor("document.body.innerText.includes('已勾选 2 条') && !document.querySelector('#grant-batch-approve-btn').disabled", 8000, "two grants explicitly selected");
  await click("#grant-batch-approve-btn");
  await waitFor("document.querySelector('#bridge-grant-batch-comment')", 8000, "batch decision modal");
  const decisionText = await pageText();
  assert.ok(decisionText.includes("逐条明确选择"), "batch decision explicit label missing");
  assert.ok(decisionText.includes("可单独暂停或吊销"), "batch decision independent note missing");
  assert.ok(decisionText.includes("强确认"), "batch decision strong confirm missing");
  await fill("#bridge-grant-batch-comment", "批量审批：逐项核对能力与细清单摘要");
  await click("#bridge-grant-batch-decision-confirm");
  await shot("04-batch-approve-modal.png");
  await click("#bridge-grant-batch-decision-submit-btn");
  await waitFor("!document.querySelector('#bridge-grant-batch-comment')", 15000, "batch decision modal closed");
  await waitFor("(() => { const rows = Array.from(document.querySelectorAll('table tr')); return rows.some((r) => r.innerText.includes('ticket-close') && r.innerText.includes('生效中')) && rows.some((r) => r.innerText.includes('alert-triage') && r.innerText.includes('生效中')); })()", 15000, "batch grants active");
  await waitAppIdle(8000, "batch active idle");
  const activeText = await pageText();
  assert.ok(activeText.includes("跨核能力授权聚合"), "aggregate card missing after approval");
  assertNoRawEnums(await pageTextNoTech(), "batch active");
  await shot("05-batch-active-aggregate.png");
  mark("批量审批逐条显式确认", "two selected grants approved individually with own approval records");

  await evaluate("(() => { const rows = Array.from(document.querySelectorAll('table tr')); const row = rows.find((r) => r.innerText.includes('ticket-close') && r.innerText.includes('生效中')); if (!row) throw new Error('no active ticket-close row'); const btn = row.querySelector(\"[data-action='bridge-grant-state-open'][data-op='revoke']\"); if (!btn) throw new Error('no revoke button'); btn.click(); return true; })()");
  await waitFor("document.querySelector('#bridge-grant-reason')", 8000, "single revoke modal");
  await fill("#bridge-grant-reason", "单独吊销演练（仅吊销该条）");
  await click("#bridge-grant-state-confirm");
  await click("#bridge-grant-state-submit-btn");
  await waitFor("!document.querySelector('#bridge-grant-reason')", 15000, "single revoke modal closed");
  await waitFor("(() => { const rows = Array.from(document.querySelectorAll('table tr')); return rows.some((r) => r.innerText.includes('ticket-close') && r.innerText.includes('已吊销')) && rows.some((r) => r.innerText.includes('alert-triage') && r.innerText.includes('生效中')); })()", 15000, "single revoke applied without sibling");
  await waitAppIdle(8000, "single revoke idle");
  await shot("06-grant-single-revoked.png");
  mark("批量批准后仍可单独吊销", "ticket-close revoked individually; alert-triage remains active");

  const aGrants = await ctrlA("GET", "/api/admin/bridge/peers/hub-b/capability-grants");
  const aTarget = (aGrants.grants || []).find((g) => g.direction === "outbound_expose" && g.skill_id === "alert-triage");
  assert.ok(aTarget && aTarget.grant_id, "hub-a outbound alert-triage grant missing");
  await ctrlA("POST", "/api/admin/bridge/peers/hub-b/capability-grants/" + encodeURIComponent(aTarget.grant_id) + "/suspend", { confirm: true, reason: "UI 能力卡差异演练" });
  await waitFor("document.querySelector('.card-diff-row.removed') && document.body.innerText.includes('星核级能力卡版本差异') && document.body.innerText.includes('移除能力')", 15000, "card diff removed highlighted");
  const diffRemovedText = await pageText();
  assert.ok(diffRemovedText.includes("alert-triage"), "removed diff row missing skill");
  assertNoRawEnums(await pageTextNoTech(), "card diff removed");
  await shot("07-card-diff-removed.png");
  mark("能力卡版本变化差异高亮（移除）", "peer card version advanced; removed alert-triage highlighted");
  await ctrlA("POST", "/api/admin/bridge/peers/hub-b/capability-grants/" + encodeURIComponent(aTarget.grant_id) + "/resume", { confirm: true });
  await waitFor("document.querySelector('.card-diff-row.added') && document.body.innerText.includes('新增能力')", 15000, "card diff added highlighted");
  const diffAddedText = await pageText();
  assert.ok(diffAddedText.includes("alert-triage"), "added diff row missing skill");
  await shot("08-card-diff-added.png");
  mark("能力卡版本变化差异高亮（新增）", "resumed grant shows added alert-triage highlighted");

  await waitFor("(() => { const alerts = Array.from(document.querySelectorAll('.alert')).map((x) => x.innerText).join(' '); return alerts.includes('临近到期') || alerts.includes('已过期'); })()", 30000, "card renewal warning alert");
  const warnText = await pageText();
  assert.ok(warnText.includes("能力卡续签告警"), "renewal warning card missing");
  assert.ok(warnText.includes("需要续签"), "renewal warning text missing");
  assertNoRawEnums(await pageTextNoTech(), "card renewal warning");
  await evaluate("(() => { const cards = Array.from(document.querySelectorAll('.card')); const target = cards.find((c) => c.innerText.includes('能力卡续签告警')); if (target) target.scrollIntoView({ block: 'start' }); return Boolean(target); })()");
  await sleep(150);
  await shot("09-card-renewal-warning.png");
  mark("能力卡临近到期/需要续签告警", "renewal warning alert shown before/at expiry");
  await click("[data-action='bridge-card-renew-open'][data-peer-id='hub-a']");
  await waitFor("document.querySelector('#bridge-card-renew-confirm')", 8000, "card renew modal");
  await click("#bridge-card-renew-confirm");
  await shot("10-card-renew-modal.png");
  await click("#bridge-card-renew-submit-btn");
  await waitFor("!document.querySelector('#bridge-card-renew-confirm')", 15000, "card renew modal closed");
  await waitAppIdle(8000, "card renew idle");
  const renewText = await pageText();
  assert.ok(renewText.includes("本端已签发版本"), "local card version text missing after renew");
  assertNoRawEnums(await pageTextNoTech(), "card renewed");
  await shot("11-card-renewed.png");
  mark("本端能力卡续签（版本链延续）", "renewed local card for peer via governance action");
  await click("[data-action='bridge-card-refresh-open'][data-peer-id='hub-a']");
  await waitFor("document.querySelector('#bridge-card-refresh-confirm')", 8000, "card refresh modal");
  const refreshModalText = await pageText();
  assert.ok(refreshModalText.includes("强确认"), "card refresh confirm checkbox missing");
  assert.ok(refreshModalText.includes("写审计"), "card refresh audit note missing");
  await click("#bridge-card-refresh-confirm");
  await shot("11b-card-refresh-modal.png");
  await click("#bridge-card-refresh-submit-btn");
  await waitFor("!document.querySelector('#bridge-card-refresh-confirm')", 15000, "card refresh modal closed");
  await sleep(800);
  await waitAppIdle(8000, "card refresh idle");
  const refreshText = await pageText();
  assert.ok(refreshText.includes("验签通过"), "peer card not verified after refresh");
  mark("刷新对端能力卡（强确认 + 审计）", "peer card refreshed via confirm dialog and audit; signature verified");

  await goto(BASE_B + "/console/");
  await login(TOKEN_OPS, "ops.zhang");
  await click(".nav-link[data-route='module'][data-param='audit-evidence']");
  await waitFor("document.querySelector('#audit-filter-correlation')", 12000, "audit correlation filter input");
  await fill("#audit-filter-correlation", CORR);
  await click("#audit-correlation-apply");
  await waitFor("document.body.innerText.includes('跨核审计链') && document.body.innerText.includes('关联任务与联邦上下文')", 15000, "cross-core audit chain visible");
  await waitAppIdle(8000, "audit correlation idle");
  const auditText = await pageTextNoTech();
  assert.ok(auditText.includes(CORR), "correlation id missing in audit chain");
  assert.ok(auditText.includes("被叫核（跨核入站任务）"), "inbound federation context missing");
  assert.ok(auditText.includes("星桥委托已受理"), "bridge_delegation_accepted phrase missing");
  assert.ok(auditText.includes("关联记录"), "correlation chain row marker missing");
  assertNoRawEnums(auditText, "audit correlation chain");
  await shot("12-audit-correlation-chain.png");
  mark("审计页按跨核关联编号串联双侧链", "correlation filter lists local chain + matched inbound task federation context");
  await evaluate("location.hash = '#/timeline/' + encodeURIComponent(" + JSON.stringify(TASK_B) + ")");
  await waitFor("document.body.innerText.includes('跨核 · 被叫核任务') && document.body.innerText.includes(" + JSON.stringify(CORR) + ")", 15000, "timeline federation context visible");
  await waitFor("document.querySelector(\"[data-action='open-correlation-audit']\")", 8000, "timeline correlation jump button");
  await click("[data-action='open-correlation-audit']");
  await waitFor("document.body.innerText.includes('跨核审计链') && document.body.innerText.includes('关联任务与联邦上下文')", 15000, "jump back to audit correlation chain");
  await waitAppIdle(8000, "audit jump idle");
  await shot("13-correlation-jump-from-timeline.png");
  mark("时间线按关联编号跳转审计链", "timeline task view jumps to audit page filtered by correlation id");

  await goPeersTab();
  const fpBefore = await evaluate("document.getElementById('bridge-own-fp').innerText.trim()");
  assert.equal(fpBefore, INITIAL_FP, "initial bridge fingerprint mismatch");
  await click("#bridge-key-rotate-open-btn");
  await waitFor("document.querySelector('#bridge-key-rotate-reason')", 8000, "key rotation request modal");
  const reqModalText = await pageText();
  assert.ok(reqModalText.includes("申请与审批分离"), "rotation governance note missing");
  assert.ok(reqModalText.includes("旧能力卡与旧令牌验签失败"), "rotation fail-closed warning missing");
  await fill("#bridge-key-rotate-reason", "UI 演练：测试桥临时密钥轮换验证");
  await click("#bridge-key-rotate-confirm");
  await shot("14-key-rotate-request-modal.png");
  await click("#bridge-key-rotate-submit-btn");
  await waitFor("!document.querySelector('#bridge-key-rotate-reason')", 15000, "key rotation request modal closed");
  await waitFor("document.body.innerText.includes('待审批轮换申请') && document.body.innerText.includes('仅非申请人审批人可批准或拒绝')", 12000, "pending rotation visible to requester");
  await waitAppIdle(8000, "key rotation pending idle");
  const pendingNo = await evaluate("document.querySelector(\"[data-action='bridge-key-rotate-decision-open']\") === null");
  assert.ok(pendingNo, "requester should not see approve/reject buttons");
  assertNoRawEnums(await pageText(), "key rotation pending ops");
  await shot("15-key-rotate-pending-ops.png");
  mark("桥身份密钥轮换申请（ops 提交，申请人不可批准）", "pending rotation recorded; requester has no approve entry");

  await goto(BASE_B + "/console/");
  await login(TOKEN_APPROVER, "approver-b");
  await goPeersTab();
  await waitFor("document.querySelector(\"[data-action='bridge-key-rotate-decision-open'][data-decision='approve']\")", 12000, "approver rotation decision button");
  const approverText = await pageText();
  assert.ok(approverText.includes("批准并轮换"), "approver approve label missing");
  assert.ok(approverText.includes("待审批轮换申请"), "pending rotation card missing for approver");
  assertNoRawEnums(await pageText(), "key rotation pending approver");
  await shot("16-key-rotate-pending-approver.png");
  await click("[data-action='bridge-key-rotate-decision-open'][data-decision='approve']");
  await waitFor("document.querySelector('#bridge-key-rotate-comment')", 8000, "key rotation decision modal");
  await fill("#bridge-key-rotate-comment", "双人审批通过（测试桥临时密钥轮换）");
  await click("#bridge-key-rotate-decision-confirm");
  await shot("17-key-rotate-approve-modal.png");
  await click("#bridge-key-rotate-decision-submit-btn");
  await waitFor("!document.querySelector('#bridge-key-rotate-comment')", 15000, "key rotation decision modal closed");
  await waitFor("document.body.innerText.includes('已完成 · 新密钥已生效')", 15000, "key rotation completed visible");
  await waitAppIdle(8000, "key rotation completed idle");
  const fpAfter = await evaluate("document.getElementById('bridge-own-fp').innerText.trim()");
  assert.notEqual(fpAfter, fpBefore, "bridge fingerprint should change after rotation");
  assert.ok(fpAfter.startsWith("SHA256:"), "rotated fingerprint format unexpected");
  const afterText = await pageText();
  assert.ok(afterText.includes("桥身份密钥轮换"), "key rotation card missing after completion");
  assert.ok(afterText.includes("新指纹"), "rotation history new fingerprint missing");
  assert.ok(afterText.includes("审批人 approver-b"), "rotation approval actor missing");
  assertNoRawEnums(afterText, "key rotation completed");
  await shot("18-key-rotate-completed.png");
  mark("桥身份密钥轮换审批并生效（测试桥）", "approver-b approved; fingerprint changed; history shows completed");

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
  console.error("[nebula-ui-e2e] FAILED: " + (err && err.stack ? err.stack : String(err)));
  if (EVIDENCE) {
    try {
      writeFileSync(EVIDENCE, JSON.stringify({ pass: false, checks, error: String(err && err.message ? err.message : err), page_errors: pageErrors, failed_at: new Date().toISOString() }, null, 2));
    } catch (werr) { void werr; }
  }
  killBrowser();
  await sleep(800);
  process.exit(1);
});
