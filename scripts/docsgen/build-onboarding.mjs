import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..');
const SD_PATH = path.join(ROOT, 'docs/design/system-design.md');
const OUT_DIR = path.join(ROOT, 'docs/onboarding');
const MD_NAME = 'hub-onboarding.md';
const JSON_NAME = 'hub-onboarding.json';
const DOC_MD_URL = '/hub/v1/docs/hub-onboarding.md';
const DOC_JSON_URL = '/hub/v1/docs/hub-onboarding.json';
const ALLOWED_COMMAND = 'go run ./scripts/idp-mint';

function stripTicks(s) {
  return String(s).replace(/`/g, '').trim();
}

function splitRow(line) {
  let s = line.trim();
  if (s.startsWith('|')) s = s.slice(1);
  if (s.endsWith('|')) s = s.slice(0, -1);
  const cells = [];
  let cur = '';
  let inCode = false;
  for (let i = 0; i < s.length; i += 1) {
    const ch = s[i];
    if (ch === '\\' && s[i + 1] === '|') {
      cur += '|';
      i += 1;
      continue;
    }
    if (ch === '`') {
      inCode = !inCode;
      cur += ch;
      continue;
    }
    if (ch === '|' && !inCode) {
      cells.push(cur.trim());
      cur = '';
      continue;
    }
    cur += ch;
  }
  cells.push(cur.trim());
  return cells;
}

function backtickSpans(text) {
  const spans = [];
  for (let i = 0; i < text.length; i += 1) {
    if (text[i] === '`') {
      const j = text.indexOf('`', i + 1);
      if (j > i) {
        spans.push(text.slice(i + 1, j));
        i = j;
      }
    }
  }
  return spans;
}

function section(lines, startRe, stopRe) {
  const s = lines.findIndex((l) => startRe.test(l));
  if (s < 0) throw new Error('section not found: ' + startRe);
  let e = lines.length;
  for (let i = s + 1; i < lines.length; i += 1) {
    if (stopRe.test(lines[i])) {
      e = i;
      break;
    }
  }
  return lines.slice(s, e);
}

function parseTables(sec) {
  const tables = [];
  let i = 0;
  while (i < sec.length) {
    if (/^\s*\|/.test(sec[i]) && i + 1 < sec.length && /^\s*\|?\s*:?-{3,}/.test(sec[i + 1])) {
      const head = splitRow(sec[i]).map(stripTicks);
      i += 2;
      const rows = [];
      while (i < sec.length && /^\s*\|/.test(sec[i])) {
        rows.push(splitRow(sec[i]));
        i += 1;
      }
      tables.push({ head, rows });
    } else {
      i += 1;
    }
  }
  return tables;
}

function sanitize(text) {
  let s = String(text);
  const rules = [
    [/服务端 `client\.hello`\/REST 时用 `shared\/identity` UserVerifier 校验 token 并\*\*从令牌重建\*\*/, '服务端在 `client.hello`/REST 时校验 token 并**从令牌重建**'],
    [/；星核据此签发下行 `RequesterToken`（`sub`=请求人，`act`=星核）/, ''],
    [/`core\/hub\.DecideApproval` 与 `governance\.DecideApprovalAs` 双重校验并返回本码/, '服务端双重校验并返回本码'],
    [/与 `governance\.DecideApprovalAs`/, '与审批人资格规则'],
    [/按同一策略与 `approvers` 计算（MS-07）/, '按同一策略与 `approvers` 计算。'],
    [/（MS-07）/, ''],
    [/（R-04，DEC-107）/, ''],
    [/；持久化在星核 `kv`/, ''],
    [/并写审计 `event_type=degradation`[^；]*；/, '；'],
    [/（`AllowWakeupLayers` 部门窗口；/, '（'],
    [/；拒绝不落库并写审计 `memory\/rejected_out_of_scope`（语义）\/直接拒绝（程序\/流程）/, '；拒绝不落库'],
    [/（MS-07 复核返工）/, ''],
    [/`northbound\.Options` 可配置；/, ''],
    [/①请求人 `scope` 必须满足 `governance\.PermissionSatisfied`/, '①请求人 `scope` 必须满足权限校验'],
    [/后端未实现可选 `CapabilityBackend` → 404 `ERR_CN_NOT_FOUND`/, '能力目录后端不可用 → 404 `ERR_CN_NOT_FOUND`'],
    [/；`core\/hub\.CapabilityBackend\.QueryCapabilities` 可选接口保持旧 stub 后端兼容/, ''],
    [/（`R-05` 批量审批，逐项复用单条路径、允许部分成功）/, ''],
    [/（`CTR-N-11`）/, ''],
    [/；`a2a\.MapTaskState` 断言/, ''],
    [/，抽象 `Store` 接口供 MS-10 Redis/, ''],
    [/；每次降级写审计 `degradation`/, ''],
  ];
  for (const [re, rep] of rules) s = s.replace(re, rep);
  s = s.replace(/\s+/g, ' ').replace(/\s+；/g, '；').trim();
  return s;
}

function parseMessageRow(cell) {
  const out = [];
  for (const span of backtickSpans(cell)) {
    const idx = span.indexOf('{');
    const namePart = (idx >= 0 ? span.slice(0, idx) : span).trim();
    const body = idx >= 0 ? span.slice(idx) : '';
    if (!/^[a-z][a-z0-9_.]*(?:\/[a-z][a-z0-9_.]*)*$/.test(namePart)) continue;
    const parts = namePart.split('/');
    const first = parts[0];
    if (!first.includes('.') && first !== 'error') continue;
    const dot = first.lastIndexOf('.');
    const prefix = first.slice(0, dot + 1);
    const names = [first];
    for (const alt of parts.slice(1)) names.push(prefix + alt);
    for (const n of names) out.push({ type: n, payload: body || null });
  }
  return out;
}

function expandBrackets(p) {
  const m = /\[([^\[\]]+)\]/.exec(p);
  if (!m) return [p];
  const base = p.slice(0, m.index);
  const rest = p.slice(m.index + m[0].length);
  const withPart = base + m[1] + rest;
  const withoutPart = base + rest;
  const out = [];
  for (const v of expandBrackets(withPart)) out.push(v);
  for (const v of expandBrackets(withoutPart)) out.push(v);
  return out;
}

function expandPipes(p) {
  const segs = p.split('/');
  let acc = [''];
  for (let i = 0; i < segs.length; i += 1) {
    const seg = segs[i];
    const alts = seg.includes('|') ? seg.split('|') : [seg];
    const next = [];
    for (const a of acc) for (const alt of alts) next.push(i === 0 ? alt : a + '/' + alt);
    acc = next;
  }
  return acc;
}

function normalizeQuery(q) {
  if (!q) return '';
  return q.split('&').map((kv) => kv.replace(/=$/, '')).filter(Boolean).join(', ');
}

function extractEndpoints(text) {
  const out = [];
  const segs = text.split('；');
  for (const seg of segs) {
    const labelMatch = /^([^`：]{1,40})：/.exec(seg.trim());
    const group = labelMatch ? labelMatch[1].trim() : '基础端点';
    const re = /((?:GET|POST|PUT|DELETE|PATCH)(?:\|(?:GET|POST|PUT|DELETE|PATCH))*)\s+`?(\/[^\s`（），、；]+)/g;
    let m;
    while ((m = re.exec(seg)) !== null) {
      const methods = m[1].split('|');
      let rawPath = m[2];
      let query = '';
      const qi = rawPath.indexOf('?');
      if (qi >= 0) {
        query = normalizeQuery(rawPath.slice(qi + 1));
        rawPath = rawPath.slice(0, qi);
      }
      const variants = expandBrackets(rawPath).flatMap((x) => expandPipes(x));
      for (const method of methods) {
        for (const v of variants) out.push({ method, path: v, query, group });
      }
    }
  }
  return out;
}

function authFor(method, p) {
  if (p === '/hub/v1/healthz' || p === '/.well-known/agent-card.json' || p.startsWith('/hub/v1/docs/')) return '无（公开）';
  if (p === '/hub/v1/oob/approval/{id}' && method === 'GET') return '无 Bearer；`ticket` 查询参数';
  if (p === '/hub/v1/oob/approval/{id}' && method === 'POST') return 'Bearer IdP token + `ticket` + `args_digest`';
  if (p === '/hub/v1/adapters/im/webhook') return '事件体 `idp_token`（IM 适配器令牌）';
  return 'Bearer IdP token';
}

function mdCell(s) {
  return String(s ?? '').replace(/\|/g, '\\|').replace(/\r?\n/g, ' ').trim();
}

function parseExamples(sec83) {
  const start = sec83.findIndex((l) => /^#### 8\.3\.1 /.test(l));
  if (start < 0) throw new Error('8.3.1 examples section missing');
  let end = sec83.length;
  for (let i = start + 1; i < sec83.length; i += 1) {
    if (/^#{3,4} /.test(sec83[i])) {
      end = i;
      break;
    }
  }
  const lines = sec83.slice(start + 1, end);
  const items = [];
  let cur = null;
  for (let i = 0; i < lines.length; i += 1) {
    const line = lines[i];
    const head = /^\*\*示例\s+(\d+)：(.+)\*\*$/.exec(line.trim());
    if (head) {
      cur = { n: Number(head[1]), title: head[2].trim(), note: '', raw: null };
      items.push(cur);
      continue;
    }
    if (!cur) continue;
    if (line.startsWith('说明：') && !cur.note) {
      cur.note = sanitize(line.slice(3));
      continue;
    }
    if (line.startsWith('```json')) {
      const buf = [];
      i += 1;
      while (i < lines.length && !/^```/.test(lines[i])) {
        buf.push(lines[i]);
        i += 1;
      }
      cur.raw = buf.join('\n');
    }
  }
  const keys = ['client_hello', 'intent_submit', 'task_response', 'a2a_message_send', 'task_input'];
  if (items.length !== keys.length) throw new Error('expected 5 examples, got ' + items.length);
  const out = {};
  items.forEach((it, i) => {
    if (it.n !== i + 1) throw new Error('example order unexpected: ' + it.n);
    if (!it.raw) throw new Error('example missing json: ' + it.title);
    if (!it.note) throw new Error('example missing note: ' + it.title);
    let body;
    try {
      body = JSON.parse(it.raw);
    } catch (e) {
      throw new Error('example invalid json: ' + it.title + ': ' + e.message);
    }
    out[keys[i]] = { title: it.title, note: it.note, body };
  });
  if (out.client_hello.body.v !== 'hub.v1' || out.client_hello.body.type !== 'client.hello') throw new Error('client.hello example invalid');
  if (!out.client_hello.body.payload || out.client_hello.body.payload.client_type !== 'a2a') throw new Error('client.hello example payload invalid');
  if (!out.intent_submit.body.text || !out.intent_submit.body.idempotency_key) throw new Error('intent example invalid');
  if (!out.task_response.body.task_id || out.task_response.body.status !== 'succeeded') throw new Error('task response example invalid');
  if (out.a2a_message_send.body.jsonrpc !== '2.0' || out.a2a_message_send.body.method !== 'message/send') throw new Error('a2a example invalid');
  if (!out.task_input.body.kind || !out.task_input.body.data) throw new Error('task input example invalid');
  if (!['clarification_answer', 'selection', 'upload', 'takeover_request'].includes(out.task_input.body.kind)) throw new Error('task input example kind invalid');
  return out;
}

const SCHEMA_ENDPOINTS = [
  'POST /hub/v1/uploads',
  'POST /hub/v1/situation/correct',
  'POST /hub/v1/memories/semantic',
  'POST /hub/v1/memories/procedural',
  'POST /hub/v1/memories/review',
  'POST /hub/v1/memories/correct',
  'POST /hub/v1/memories/flows',
  'POST /hub/v1/approvals/batch',
  'POST /hub/v1/unknown/resolve',
  'POST /hub/v1/estop',
  'POST /hub/v1/estop/release',
  'POST /hub/v1/takeover',
  'POST /hub/v1/takeover/release',
  'POST /hub/v1/oob/approval/{id}',
  'POST /hub/v1/adapters/im/webhook',
  'POST /hub/v1/tasks/{id}/readonly-check',
  'POST /hub/v1/approvals/{id}/break_glass',
];

const BEHAVIOR_NOTE_TITLES = [
  ['通知拉取与存活 WS 会话（cut11）', 'notifications_pull'],
  ['事件通道差异（cut11）', 'subscription_pull_vs_events'],
  ['任务列表分页（cut11）', 'tasks_pagination'],
  ['审计可见性与链计数（cut11）', 'audit_visibility'],
  ['审批票据安全注记（cut11）', 'approval_ticket_security'],
  ['第二刀补充注记（R-17 收口，DEC-121..128）', 'second_cut_supplement'],
];

function parseRequestSchemas(sec83) {
  const start = sec83.findIndex((l) => /^#### 8\.3\.2 /.test(l));
  if (start < 0) throw new Error('8.3.2 request schema section missing');
  let end = sec83.length;
  for (let i = start + 1; i < sec83.length; i += 1) {
    if (/^#{3,4} /.test(sec83[i])) {
      end = i;
      break;
    }
  }
  const lines = sec83.slice(start + 1, end);
  const tables = parseTables(lines);
  if (tables.length !== 1) throw new Error('request schema table count ' + tables.length);
  const table = tables[0];
  if (table.head.length !== 4 || table.head[0] !== '端点') throw new Error('request schema table header unexpected: ' + JSON.stringify(table.head));
  const rows = table.rows.map((r, idx) => {
    if (r.length !== 4) throw new Error('request schema row ' + idx + ' cells ' + r.length);
    const endpoints = backtickSpans(r[0]).filter((s) => /^(GET|POST|PUT|DELETE|PATCH) \//.test(s));
    if (endpoints.length === 0) throw new Error('request schema row missing endpoints: ' + r[0]);
    const exSpan = backtickSpans(r[3]).find((s) => s.trim().startsWith('{'));
    if (!exSpan) throw new Error('request schema row missing example: ' + endpoints.join(';'));
    let example;
    try {
      example = JSON.parse(exSpan);
    } catch (e) {
      throw new Error('request schema example invalid json (' + endpoints.join(';') + '): ' + e.message);
    }
    return { endpoints, fields: r[1].trim(), constraints: r[2].trim(), example };
  });
  const all = rows.flatMap((r) => r.endpoints);
  for (const need of SCHEMA_ENDPOINTS) if (!all.includes(need)) throw new Error('request schema endpoint missing: ' + need);
  const intro = sanitize(lines.filter((l) => l.trim() && !/^\s*\|/.test(l)).join(' '));
  if (!intro) throw new Error('request schema intro missing');
  const rowFor = (ep) => rows.find((r) => r.endpoints.includes(ep));
  const sem = rowFor('POST /hub/v1/memories/semantic');
  for (const cat of ['system_catalog', 'ownership', 'relationship', 'terminology', 'reviewed_preference', 'reviewed_rule', 'conclusion_summary']) {
    if (!sem.constraints.includes('`' + cat + '`')) throw new Error('memory category missing in schema: ' + cat);
  }
  if (sem.constraints.includes('`observation`') === false) throw new Error('memory invalid category example missing');
  for (const v of ['`personal`', '`dept`', '`global`']) if (!sem.constraints.includes(v)) throw new Error('memory scope enum missing in schema: ' + v);
  const est = rowFor('POST /hub/v1/estop');
  for (const v of ['`global`', '`dept`', '`touchpoint`', '`task`']) if (!est.constraints.includes(v)) throw new Error('estop scope enum missing in schema: ' + v);
  const tko = rowFor('POST /hub/v1/takeover');
  for (const v of ['`task`', '`touchpoint`']) if (!tko.constraints.includes(v)) throw new Error('takeover scope enum missing in schema: ' + v);
  const unk = rowFor('POST /hub/v1/unknown/resolve');
  for (const v of ['`executed`', '`not_executed`']) if (!unk.constraints.includes(v)) throw new Error('unknown resolution enum missing in schema: ' + v);
  const imp = rowFor('POST /hub/v1/adapters/im/webhook');
  for (const v of ['`connect`', '`ping`', '`intent`', '`approval_decision`']) if (!imp.constraints.includes(v)) throw new Error('im webhook type enum missing in schema: ' + v);
  if (!rowFor('POST /hub/v1/uploads').fields.includes('content_base64')) throw new Error('uploads content_base64 missing in schema');
  if (!rowFor('POST /hub/v1/oob/approval/{id}').fields.includes('ticket')) throw new Error('oob ticket field missing in schema');
  return { intro, rows };
}

function parseBehaviorNotes(sec83) {
  const start = sec83.findIndex((l) => /^#### 8\.3\.3 /.test(l));
  if (start < 0) throw new Error('8.3.3 behavior notes section missing');
  let end = sec83.length;
  for (let i = start + 1; i < sec83.length; i += 1) {
    if (/^#{3,4} /.test(sec83[i])) {
      end = i;
      break;
    }
  }
  const out = {};
  for (const line of sec83.slice(start + 1, end)) {
    const m = /^\*\*(.+?)\*\*：(.+)$/.exec(line.trim());
    if (!m) continue;
    const found = BEHAVIOR_NOTE_TITLES.find(([title]) => title === m[1]);
    if (!found) throw new Error('unexpected behavior note: ' + m[1]);
    out[found[1]] = sanitize(m[2]);
  }
  for (const [title, key] of BEHAVIOR_NOTE_TITLES) if (!out[key]) throw new Error('behavior note missing: ' + title);
  return out;
}

function buildModel() {
  const raw = fs.readFileSync(SD_PATH, 'utf8').replace(/\r\n/g, '\n');
  const lines = raw.split('\n');

  const sec331 = section(lines, /^#### 3\.3\.1 /, /^#### 3\.3\.2 |^### 3\.4 /);
  const table331 = parseTables(sec331)[0];
  const cell331 = (prefix) => {
    const row = table331.rows.find((r) => r[0].startsWith(prefix));
    if (!row) throw new Error('3.3.1 row not found: ' + prefix);
    return row[1];
  };

  const sec83 = section(lines, /^### 8\.3 /, /^### 8\.4 /);
  const ctr = new Map();
  for (const line of sec83) {
    if (!/^\|\s*CTR-N-\d+\s*\|/.test(line)) continue;
    const cells = splitRow(line);
    if (cells.length !== 6) throw new Error('unexpected CTR row cells ' + cells.length + ' for ' + cells[0]);
    ctr.set(cells[0], { id: cells[0], name: cells[1], fields: cells[2], failure: cells[3], idem: cells[4], status: cells[5] });
  }
  for (const need of ['CTR-N-01', 'CTR-N-02', 'CTR-N-03', 'CTR-N-04', 'CTR-N-05', 'CTR-N-06', 'CTR-N-07', 'CTR-N-09', 'CTR-N-10', 'CTR-N-11', 'CTR-N-13', 'CTR-N-20']) {
    if (!ctr.has(need)) throw new Error('missing contract ' + need);
  }

  const sec85 = section(lines, /^### 8\.5 /, /^### 8\.6 /);
  const limitLine = sec85.find((l) => l.startsWith('| `max_message_bytes` /'));
  if (!limitLine) throw new Error('limits row not found');
  const limitCells = splitRow(limitLine);
  const limitsText = sanitize(limitCells[3]);

  const sec89 = section(lines, /^### 8\.9 /, /^### 8\.10 /);
  const errors = [];
  for (const t of parseTables(sec89)) {
    for (const r of t.rows) {
      if (!/^ERR-CN-\d+$/.test(r[0])) continue;
      const descRaw = r.slice(3, r.length - 1).join('|').trim();
      errors.push({
        id: r[0],
        code: stripTicks(r[1]),
        http_status: Number(r[2]),
        description: sanitize(descRaw),
        retryable: stripTicks(r[r.length - 1]),
      });
    }
  }
  if (errors.length < 20) throw new Error('ERR_CN rows missing: ' + errors.length);
  if (!errors.find((e) => e.id === 'ERR-CN-25' && e.code === 'ERR_CN_CALLBACK_REJECTED')) throw new Error('ERR-CN-25 callback rejected row missing');

  const cbRow = sec85.find((l) => l.startsWith('| `security.callback_push` |'));
  if (!cbRow) throw new Error('security.callback_push config row missing');
  const cbDefault = (name) => {
    const m = new RegExp(name.replace(/[.*+?^${}()|[\]\\]/g, '\\$&') + '\\(默认 ([^，\\)；]+)').exec(cbRow);
    if (!m) throw new Error('callback_push default missing: ' + name);
    return m[1];
  };
  const callbackDefaults = {
    enabled: false,
    challenge_ttl_ms: Number(cbDefault('challenge_ttl_ms')),
    subscription_ttl_ms: Number(cbDefault('subscription_ttl_ms')),
    connect_timeout_ms: Number(cbDefault('connect_timeout_ms')),
    request_timeout_ms: Number(cbDefault('request_timeout_ms')),
    max_attempts: Number(cbDefault('max_attempts')),
    backoff_base_ms: Number(cbDefault('backoff_base_ms')),
    backoff_max_ms: Number(cbDefault('backoff_max_ms')),
    timestamp_window_ms: Number(cbDefault('timestamp_window_ms')),
    max_queue_depth: Number(cbDefault('max_queue_depth')),
    max_queue_age_ms: Number(cbDefault('max_queue_age_ms')),
    rate_limit_per_min: Number(cbDefault('rate_limit_per_min')),
    global_rate_limit_per_min: Number(cbDefault('global_rate_limit_per_min')),
    max_in_flight: Number(cbDefault('max_in_flight')),
    max_in_flight_global: Number(cbDefault('max_in_flight_global')),
    max_subscriptions_per_subject: Number(cbDefault('max_subscriptions_per_subject')),
    challenge_rate_limit_per_10min: Number(cbDefault('challenge_rate_limit_per_10min')),
    max_body_bytes: Number(cbDefault('max_body_bytes')),
  };
  if (callbackDefaults.challenge_ttl_ms !== 60000 || callbackDefaults.max_attempts !== 8 || callbackDefaults.max_in_flight !== 1) throw new Error('callback defaults mismatch with design');

  const mintHeadingLine = sec83.find((l) => l.startsWith('**R-13 开发态本地令牌铸造**'));
  const mintCommandLine = sec83.find((l) => l.startsWith('命令：`'));
  const mintOutputLine = sec83.find((l) => l.startsWith('命令标准输出即访问令牌'));
  const mintTable = parseTables(sec83).find((t) => t.head[0] === '参数');
  if (!mintHeadingLine || !mintCommandLine || !mintOutputLine || !mintTable) throw new Error('R-13 mint section missing');
  const mintNoteMatch = /^\*\*R-13 开发态本地令牌铸造\*\*（(.+)）：$/.exec(mintHeadingLine.trim());
  if (!mintNoteMatch) throw new Error('R-13 mint heading format unexpected');
  const mintCommand = backtickSpans(mintCommandLine)[0];
  const mintParams = mintTable.rows.map((r) => ({
    flag: stripTicks(r[0]),
    default: stripTicks(r[1]),
    description: stripTicks(r[2]),
  }));
  const defaultByFlag = Object.fromEntries(mintParams.map((p) => [p.flag, p.default]));
  const exampleFlags = ['-sub', '-dept', '-roles', '-scope', '-max-sensitivity', '-ttl'].filter((f) => defaultByFlag[f] !== undefined);
  const mintExample = ALLOWED_COMMAND + ' ' + exampleFlags.map((f) => f + ' ' + (defaultByFlag[f] === '*' ? '"*"' : defaultByFlag[f])).join(' ');

  const negotiationParagraph = sanitize(lines.find((l) => l.startsWith('**能力协商规则**：')).replace(/^\*\*能力协商规则\*\*：/, ''));

  const examples = parseExamples(sec83);
  const requestSchemas = parseRequestSchemas(sec83);
  const behaviorNotes = parseBehaviorNotes(sec83);
  const aliasLine = sec83.find((l) => l.startsWith('**根级兼容别名（G2）**：'));
  if (!aliasLine) throw new Error('root aliases line missing');
  const rootAliases = sanitize(aliasLine.replace(/^\*\*根级兼容别名（G2）\*\*：/, ''));
  for (const aliasNeed of ['/tasks', '/events', '/situation', '/registry', '/audit/records', '/audit/chain', '/approvals', '/receipts', '/memories', '等价于 `/hub/v1/*` 的兼容别名']) {
    if (!rootAliases.includes(aliasNeed)) throw new Error('root aliases missing ' + aliasNeed);
  }
  const authDenialLine = sec83.find((l) => l.startsWith('**鉴权拒绝审计（R-14）**：'));
  const taskInputLine = sec83.find((l) => l.startsWith('**REST 任务输入续接（R-15）**：'));
  if (!authDenialLine || !taskInputLine) throw new Error('R-14/R-15 manual lines missing');
  const authDenialAudit = sanitize(authDenialLine.replace(/^\*\*鉴权拒绝审计（R-14）\*\*：/, ''));
  const taskInputRules = sanitize(taskInputLine.replace(/^\*\*REST 任务输入续接（R-15）\*\*：/, ''));

  const envelopeCell = cell331('信封');
  const envelopeSpec = backtickSpans(envelopeCell).find((s) => s.startsWith('{v:"hub.v1"'));
  if (!envelopeSpec) throw new Error('envelope spec not found');
  const envelopeRest = envelopeCell.slice(envelopeCell.indexOf('`' + envelopeSpec + '`') + envelopeSpec.length + 2);
  const envelopeRules = envelopeRest.split('；').map((s) => sanitize(s.replace(/^[；。\s]+|[。\s]+$/g, ''))).filter(Boolean);

  const clientToHub = parseMessageRow(cell331('客户端 → 中枢'));
  const hubToClient = parseMessageRow(cell331('中枢 → 客户端'));
  if (clientToHub.length < 8 || hubToClient.length < 10) throw new Error('message type extraction incomplete');

  const authProduction = sanitize(cell331('认证'));
  const approvalBinding = sanitize(cell331('审批绑定'));
  const progressAndIdempotency = sanitize(cell331('进度与幂等'));
  const stateMapping = sanitize(cell331('状态映射'));
  const subscriptionPush = sanitize(cell331('订阅推送'));

  const relLine = lines.find((l) => l.startsWith('| 北向连接与订阅（MS-06） |'));
  const relCells = relLine ? splitRow(relLine) : [];
  const connFacts = relCells.length >= 3 ? sanitize(relCells[1]) + '；' + sanitize(relCells[2]) : '';

  const securityBulletLine = lines.find((l) => /^\s*- 写操作默认审批、不可逆双人/.test(l));
  const approvalBullet = lines.find((l) => l.startsWith('- 审批：'));
  const crossDeptBullet = lines.find((l) => l.startsWith('- 跨部门：'));
  if (!securityBulletLine || !approvalBullet || !crossDeptBullet) throw new Error('security bullets missing');

  const endpoints = [];
  const epIndex = new Map();
  const addEndpoint = (ep) => {
    if (!ep.path.startsWith('/hub/v1/') && ep.path !== '/.well-known/agent-card.json' && ep.path !== '/a2a/v1') return;
    if (ep.path === '/hub/v1/ws' || ep.path === '/console/' || ep.path.startsWith('/hub/v1/test')) return;
    const key = ep.method + ' ' + ep.path;
    if (epIndex.has(key)) {
      const cur = epIndex.get(key);
      if (!cur.query && ep.query) cur.query = ep.query;
      if (cur.group === '基础端点' && ep.group !== '基础端点') cur.group = ep.group;
      return;
    }
    const item = { method: ep.method, path: ep.path, auth: authFor(ep.method, ep.path), query: ep.query, group: ep.group };
    epIndex.set(key, item);
    endpoints.push(item);
  };
  for (const ep of extractEndpoints(cell331('传输'))) addEndpoint(ep);
  for (const ep of extractEndpoints(ctr.get('CTR-N-01').fields)) addEndpoint(ep);
  for (const ep of extractEndpoints(ctr.get('CTR-N-07').fields)) addEndpoint(ep);
  for (const ep of extractEndpoints(ctr.get('CTR-N-13').fields)) addEndpoint(ep);
  for (const ep of extractEndpoints(ctr.get('CTR-N-20').fields)) addEndpoint(ep);
  for (const ep of endpoints) {
    if (ep.path === '/hub/v1/tasks' || ep.path === '/hub/v1/approvals') ep.group = 'REST 查询/动作';
  }
  for (const need of ['GET /hub/v1/docs/hub-onboarding.md', 'GET /hub/v1/docs/hub-onboarding.json', 'GET /.well-known/agent-card.json', 'POST /hub/v1/oob/approval/{id}', 'GET /hub/v1/oob/approval/{id}']) {
    if (!epIndex.has(need)) throw new Error('endpoint missing: ' + need);
  }
  endpoints.unshift({ method: 'GET', path: '/', auth: '无（公开）', query: '', group: '发现入口' });

  const errorBodyMatch = /\{error, code, message, http_status, retryable, retry_after_ms\?, approval\?, correlation_id\?\}/.exec(ctr.get('CTR-N-01').fields);
  const statusMapMatch = /HTTP 状态映射 ([0-9/]+)/.exec(ctr.get('CTR-N-01').fields);
  if (!errorBodyMatch || !statusMapMatch) throw new Error('error body spec missing');

  const ctrIndex = [...ctr.values()].map((c) => ({ id: c.id, name: stripTicks(c.name) }));

  const model = {
    schema: 'agentos.hub.onboarding.v1',
    source: 'SD §3.3.1, §8.3, §8.5, §8.9',
    protocol: 'hub.v1',
    gateway: {
      name: '天枢 · Dubhe Hub',
      role: 'StarGate northbound gateway',
      protocol_version: 'hub.v1',
      base_url: '<gateway-origin>',
      websocket: '/hub/v1/ws',
      rest_base: '/hub/v1',
      agent_card: '/.well-known/agent-card.json',
      docs: {
        url_field_in_agent_card: 'docs_url',
        markdown: DOC_MD_URL,
        json: DOC_JSON_URL,
      },
      transport: 'HTTPS/WSS（TLS 1.2+，生产 TLS 1.3；显式回环可开发明文）',
    },
    authentication: {
      production: {
        type: 'OIDC / OAuth 2.1（公司 IdP access token）',
        rest: 'Authorization: Bearer <IdP access token>',
        websocket: 'client.hello.payload.idp_token',
        websocket_alt: 'Authorization: Bearer',
        summary: authProduction,
        identity_claims: ['sub', 'dept_id', 'roles', 'scope', 'max_sensitivity', 'jti', 'act_chain'],
        permission_view: 'server.welcome.permissions{estop_global, estop_local, takeover, replay, ops, approver}',
        failure_code: 'ERR_CN_AUTH_INVALID',
        failure: '401；WebSocket 首帧失败同时关闭连接（Close 4401）',
      },
      development_local_mint: {
        note: mintNoteMatch[1],
        command: mintCommand,
        example: mintExample,
        parameters: mintParams,
        output: mintOutputLine,
      },
    },
    envelope: {
      spec: envelopeSpec,
      rules: envelopeRules,
    },
    discovery: {
      url: '/',
      method: 'GET',
      auth: '无（公开）',
      links: [
        { name: 'agent_card', url: '/.well-known/agent-card.json', method: 'GET', auth: '无（公开）', description: 'A2A Agent Card：网关身份、能力、端点与 docs_url。' },
        { name: 'onboarding_md', url: DOC_MD_URL, method: 'GET', auth: '无（公开）', description: '接入手册 Markdown：鉴权、协议、端点、最小示例与根级兼容别名。' },
        { name: 'onboarding_json', url: DOC_JSON_URL, method: 'GET', auth: '无（公开）', description: '接入手册 JSON：机器可读版本。' },
        { name: 'console', url: '/console/', method: 'GET', auth: '无（公开）', description: 'Web 控制台（登录卡片下方含接入手册与 Agent Card 链接）。' },
        { name: 'healthz', url: '/hub/v1/healthz', method: 'GET', auth: '无（公开）', description: '公开健康检查。' },
        { name: 'a2a', url: '/hub/v1/a2a', method: 'POST', auth: 'Bearer IdP token', description: 'A2A JSON-RPC 端点（message/send、tasks/get、tasks/list；别名 /a2a/v1）。' },
      ],
    },
    examples,
    root_aliases: rootAliases,
    auth_denial_audit: authDenialAudit,
    task_input: taskInputRules,
    message_types: {
      client_to_hub: clientToHub,
      hub_to_client: hubToClient,
    },
    capability_negotiation: negotiationParagraph,
    approval_binding: approvalBinding,
    progress_and_idempotency: progressAndIdempotency,
    state_mapping: stateMapping,
    subscription: subscriptionPush,
    a2a: {
      agent_card: 'GET /.well-known/agent-card.json（增量字段 docs_url 指向本手册）',
      jsonrpc: 'POST /hub/v1/a2a（别名 /a2a/v1）',
      rules: sanitize(ctr.get('CTR-N-07').fields),
    },
    request_schema_intro: requestSchemas.intro,
    request_schemas: requestSchemas.rows,
    behavior_notes: behaviorNotes,
    correlation: sanitize(ctr.get('CTR-N-09').fields),
    error_body: {
      fields: errorBodyMatch[0],
      correlation_id: 'REST 错误体、WS 响应信封与 error payload 均含 correlation_id（与 trace_id 同源）；REST 响应头 X-Correlation-Id 与 X-Trace-Id 同值',
      http_status_mapping: statusMapMatch[1],
    },
    rest_endpoints: endpoints,
    errors,
    event_resume: {
      rules: sanitize(ctr.get('CTR-N-11').fields),
      failures: sanitize(ctr.get('CTR-N-11').failure),
    },
    capabilities_catalog: {
      rules: sanitize(ctr.get('CTR-N-10').fields),
      failures: sanitize(ctr.get('CTR-N-10').failure),
      idempotency: sanitize(ctr.get('CTR-N-10').idem),
    },
    limits_and_notes: [
      limitCells[0] + '：' + limitsText,
      'WebSocket 失败语义：' + sanitize(ctr.get('CTR-N-01').failure),
      'hello 与会话：' + sanitize(ctr.get('CTR-N-02').failure) + '；' + sanitize(ctr.get('CTR-N-02').idem),
      '连接与订阅：' + connFacts,
      '意图提交失败语义：' + sanitize(ctr.get('CTR-N-03').failure),
      '订阅失败语义：' + sanitize(ctr.get('CTR-N-06').failure),
    ],
    security_boundary: [
      '外部 agent 不可代签审批：审批只能由合格的人类审批人通过带 IdP 身份的 `approval.decision` 或 OOB 页面提交，并绑定 `approval_id + args_digest`；模型/agent 不得代签。',
      securityBulletLine.replace(/^\s*-\s*/, '').trim(),
      approvalBullet.replace(/^- 审批：/, '').trim(),
      crossDeptBullet.replace(/^- 跨部门：/, '').trim(),
      '审批票据安全：`ticket` 与 `out_of_band_url` 是带外审批凭据，客户端不得写入日志、审计、指标、文档、代码仓库或聊天回复；持有票据仍须携带本人 IdP 令牌并通过审批人资格、非请求人与 `args_digest` 绑定校验（见 §4.2）。',
    ],
    public_redlines: [
      '本手册不含任何凭证值、密钥、私钥或访问令牌。',
      '访问令牌只能通过 `Authorization: Bearer <token>` 或 `client.hello.payload.idp_token` 传输，不得写入代码、文档、日志或回复。',
      '本手册不含内部部署细节、内部主机地址、端口或内部目录路径（本地开发 mint 命令除外）。',
      '所有路径均相对于网关 origin；网关基址从 Agent Card 或本文档所在 origin 推导。',
    ],
    callback_push: {
      switch: 'security.callback_push.enabled=true',
      enabled_by_default: false,
      hello_fields: {
        url: 'callback.url（https 绝对 URL，禁 userinfo/fragment/query，长度 ≤2048，私网/环回/链路本地/云元数据等保留网段默认拒绝）',
        credential: 'callback.credential{hmac_secret(必填，base64url 无 padding，解码 32–64B), bearer_token?(可选 1–4096B，无控制字符，以 Authorization: Bearer 发送)}',
        notify: 'callback.notify{types[](event|task.terminal|approval.request), topics[]?(默认 ["tasks","approvals"]), filters?{dept_id,task_id,requester}}',
      },
      example: {
        client_id: 'host-agent',
        client_type: 'other',
        capabilities: { streaming: false, approval_ui: false, rich_media: false, push: true, async: true, max_message_bytes: 65536 },
        idp_token: '<IdP access token>',
        callback: {
          url: 'https://callback.example/hooks/dubhe',
          credential: { hmac_secret: '<base64url-32B-shared-secret>', bearer_token: '<optional-agent-issued-token>' },
          notify: { types: ['event', 'task.terminal', 'approval.request'], topics: ['tasks', 'approvals'], filters: { dept_id: 'it-ops' } },
        },
      },
      challenge: {
        request_kind: 'challenge',
        request_fields: ['v=callback.v1', 'kind=challenge', 'callback_id', 'challenge_id', 'nonce', 'ts_ms', 'expires_at_ms', 'sender.core_id'],
        response: { status: '2xx within 5s', body: { challenge_id: '<echo>', nonce: '<echo>' }, max_body_bytes: 4096 },
        ttl_ms: callbackDefaults.challenge_ttl_ms,
        max_attempts: 3,
        retries: ['1s', '2s'],
        activation: 'state active; WS callback.status{callback_id, state, reason, expires_at_ms}',
      },
      envelope: {
        v: 'callback.v1',
        kind: 'notification',
        fields: ['callback_id', 'delivery_id', 'seq', 'notification_type', 'topic', 'ts_ms', 'attempt', 'sender.core_id', 'sensitivity', 'trace_id?', 'payload'],
        headers: ['Content-Type: application/json', 'User-Agent: Dubhe-Callback/1.0', 'X-Dubhe-Callback-Id', 'X-Dubhe-Delivery-Id', 'X-Dubhe-Seq', 'X-Dubhe-Notification-Type', 'X-Dubhe-Attempt', 'X-Dubhe-Timestamp', 'X-Dubhe-Signature', 'Authorization: Bearer <optional>'],
        signature: 'sha256=<hex(HMAC_SHA256(hmac_secret, X-Dubhe-Timestamp + "." + raw_body))>',
        timestamp_window_ms: callbackDefaults.timestamp_window_ms,
        delivery_id: 'dlv- + first 16 hex of sha256(callback_id, seq) domain-separated',
      },
      delivery: {
        ack: 'HTTP 2xx within 5s; delivery_id stable across retries; ts_ms/attempt refreshed and re-signed',
        retryable: ['network', 'timeout', '408', '425', '429', '5xx'],
        non_retryable: ['3xx', '4xx except 408/425/429', 'TLS certificate error'],
        dead_letter: 'max_attempts or non-retryable or item TTL; readable via pull until TTL',
        degrade: '401/403 or 3 dead letters in 10 minutes or queue overflow; requires re-hello + challenge to recover',
        defaults: callbackDefaults,
      },
      pull: {
        rest: 'GET /hub/v1/notifications?callback_id=<callback_id>&since_seq=<seq>&limit=<1-200>',
        ws: 'subscription.pull{callback_id, since_seq}',
        response: '{callback_id, events:[{seq, notification_type, topic, ts_ms, delivery_id, delivery_state, payload, attempts}], next_seq, latest_seq}',
        list: 'GET /hub/v1/callbacks',
        revoke: 'DELETE /hub/v1/callbacks/{id}',
      },
      a2a: {
        methods: ['tasks/pushNotificationConfig/set', 'tasks/pushNotificationConfig/get', 'tasks/pushNotificationConfig/list', 'tasks/pushNotificationConfig/delete'],
        aliases: ['pushNotificationConfig/set', 'pushNotificationConfig/get', 'pushNotificationConfig/list', 'pushNotificationConfig/delete'],
        send_mapping: 'message/send configuration.pushNotificationConfig',
        wire_profile: 'a2a.task.v1（A2A Task 根对象，不外包 callback.v1；头/HMAC/序号/审计一致）',
        signing_secret: '省略时服务端生成 32B 并在 set 响应返回一次，get/list 不回显',
        agent_card: 'capabilities.pushNotifications 随 security.callback_push.enabled 动态',
      },
      errors: ['ERR_CN_CALLBACK_REJECTED', 'ERR_CN_UNSUPPORTED_TYPE', 'ERR_CN_FORBIDDEN', 'ERR_CN_NOT_FOUND', 'ERR_CN_CONFLICT', 'ERR_CN_RATE_LIMITED'],
      audit_event_type: 'callback',
    },
    contracts: ctrIndex,
  };
  return model;
}

function renderMarkdown(m) {
  const out = [];
  const p = (s) => out.push(s);
  p('# 星门接入手册（StarGate Onboarding Manual）');
  p('');
  p('> 自动生成自系统设计（SD）§3.3.1、§8.3、§8.5、§8.9；请勿手工编辑，SD 变更后由 design-gen 重新生成。');
  p('> 机器可读版本（JSON）：`' + DOC_JSON_URL + '`');
  p('> 发现入口：`GET /`（公开 JSON 发现索引，无需认证）与 `GET /.well-known/agent-card.json` 的 `docs_url` 字段。以下路径均相对于网关 origin（`<gateway-origin>`）；WebSocket 用 `wss://`，REST 用 `https://`（显式回环开发场景可用明文）。');
  p('> 最小可复制示例见 §12，根级兼容别名见 §13。');
  p('');
  p('## 1. 网关身份与版本');
  p('');
  p('| 项 | 值 |');
  p('| --- | --- |');
  p('| 名称 | 天枢 · Dubhe Hub（星门 / 北向接入网关） |');
  p('| 协议版本 | `hub.v1` |');
  p('| WebSocket | `/hub/v1/ws`（JSON 文本帧；支持 wss/TLS） |');
  p('| REST 基址 | `/hub/v1` |');
  p('| Agent Card | `GET /.well-known/agent-card.json`（含 `docs_url`） |');
  p('| 接入手册 Markdown | `' + DOC_MD_URL + '` |');
  p('| 接入手册 JSON | `' + DOC_JSON_URL + '` |');
  p('| 公开发现索引 | `GET /`（无需认证；返回 Agent Card、接入手册、控制台、healthz、A2A 的 URL 与一句话说明） |');
  p('| 传输安全 | ' + m.gateway.transport + ' |');
  p('');
  p('## 2. 鉴权');
  p('');
  p('### 2.1 生产（OIDC / OAuth 2.1）');
  p('');
  p(m.authentication.production.summary);
  p('');
  p('- REST / JSON-RPC / 上传：`' + m.authentication.production.rest + '`');
  p('- WebSocket 首帧：`' + m.authentication.production.websocket + '`（或握手 `' + m.authentication.production.websocket_alt + '` 头）');
  p('- 身份声明：`' + m.authentication.production.identity_claims.join('`, `') + '`（服务端校验令牌后从令牌重建，不信任客户端声明的身份/角色）');
  p('- 权限视图：`' + m.authentication.production.permission_view + '`');
  p('- 失败：`' + m.authentication.production.failure_code + '`，' + m.authentication.production.failure);
  p('');
  p('### 2.2 当前开发态：本地 IdP 令牌铸造（仅 dev/本地部署）');
  p('');
  p(m.authentication.development_local_mint.note);
  p('');
  p('```bash');
  p(m.authentication.development_local_mint.command);
  p('```');
  p('');
  p('使用默认值的示例：');
  p('');
  p('```bash');
  p(m.authentication.development_local_mint.example);
  p('```');
  p('');
  p('| 参数 | 默认 | 说明 |');
  p('| --- | --- | --- |');
  for (const prm of m.authentication.development_local_mint.parameters) {
    p('| `' + mdCell(prm.flag) + '` | `' + mdCell(prm.default) + '` | ' + mdCell(prm.description) + ' |');
  }
  p('');
  p(m.authentication.development_local_mint.output);
  p('');
  p('### 2.3 鉴权拒绝审计与取证（R-14）');
  p('');
  p(m.auth_denial_audit);
  p('');
  p('## 3. 原生协议（WSS `/hub/v1/ws`，`hub.v1`）');
  p('');
  p('### 3.1 信封');
  p('');
  p('`' + m.envelope.spec + '`');
  p('');
  for (const r of m.envelope.rules) p('- ' + r);
  p('- 未认证/非 `client.hello` 首帧/非法版本/畸形帧 → `error` 后关闭连接（WS Close 4401/1008）；超过 `max_message_bytes` → `413 ERR_CN_PAYLOAD_TOO_LARGE` 后关闭（Close 1009）。');
  p('');
  p('### 3.2 客户端 → 中枢');
  p('');
  p('| 类型 | payload |');
  p('| --- | --- |');
  for (const msg of m.message_types.client_to_hub) p('| `' + msg.type + '` | ' + (msg.payload ? '`' + mdCell(msg.payload) + '`' : '（无 payload 定义）') + ' |');
  p('');
  p('### 3.3 中枢 → 客户端');
  p('');
  p('| 类型 | payload |');
  p('| --- | --- |');
  for (const msg of m.message_types.hub_to_client) p('| `' + msg.type + '` | ' + (msg.payload ? '`' + mdCell(msg.payload) + '`' : '（无 payload 定义）') + ' |');
  p('');
  p('### 3.4 能力协商与降级');
  p('');
  p(m.capability_negotiation);
  p('');
  p('### 3.5 审批绑定');
  p('');
  p(m.approval_binding);
  p('');
  p('### 3.6 进度与幂等');
  p('');
  p(m.progress_and_idempotency);
  p('');
  p('### 3.7 状态映射（A2A 兼容）');
  p('');
  p(m.state_mapping);
  p('');
  p('### 3.8 A2A 兼容（Agent Card + JSON-RPC）');
  p('');
  p('- Agent Card：`' + m.a2a.agent_card + '`');
  p('- JSON-RPC：`' + m.a2a.jsonrpc + '`');
  p('- 规则：' + m.a2a.rules);
  p('');
  p('### 3.9 关联 ID 兼容回显');
  p('');
  p(m.correlation);
  p('');
  p('### 3.10 订阅推送');
  p('');
  p(m.subscription);
  p('');
  p('拉取通道（`subscription.pull` / `GET /hub/v1/notifications`）仅读取存活 WS 会话的拉取队列，与 `GET /hub/v1/events` 全局事件流的差异及纯 REST 客户端替代见 §4.2。');
  p('');
  p('### 3.11 回调推送（R-21，可选）');
  p('');
  p('开关前提：`security.callback_push.enabled=true`（默认关闭；关闭时 `client.hello.callback` 不改变 hello 成功，但 `server.welcome.callback.state=rejected`、`reason=disabled`，既有 WS/pull 行为不变）。认证复用既有 IdP 令牌（`Authorization: Bearer` 或 `client.hello.idp_token`）。');
  p('');
  p('`client.hello.callback` 字段：`url`（`https://` 绝对 URL，禁 userinfo/fragment/query，长度 ≤2048，解析到私网/环回/链路本地/云元数据等保留网段默认拒绝）、`credential.hmac_secret`（必填，base64url 无 padding，解码 32–64 字节 HMAC-SHA256 共享密钥）、`credential.bearer_token`（可选，1–4096 字节，禁止控制字符/换行，回调时以 `Authorization: Bearer <value>` 发送）、`notify.types[]`（非空，枚举 `event`、`task.terminal`、`approval.request`）、`notify.topics[]`（可选，默认 `["tasks","approvals"]`；含 `task.terminal` 时须含 `tasks`，含 `approval.request` 时须含 `approvals`）、`notify.filters?`（`dept_id`/`task_id`/`requester`，`requester` 必须等于认证主体）。最小声明示例：');
  p('');
  p('```json');
  p('{');
  p('  "client_id": "host-agent",');
  p('  "client_type": "other",');
  p('  "capabilities": {"streaming": false, "approval_ui": false, "rich_media": false, "push": true, "async": true, "max_message_bytes": 65536},');
  p('  "idp_token": "<IdP access token>",');
  p('  "callback": {');
  p('    "url": "https://callback.example/hooks/dubhe",');
  p('    "credential": {"hmac_secret": "<base64url-32B-shared-secret>", "bearer_token": "<optional-agent-issued-token>"},');
  p('    "notify": {"types": ["event", "task.terminal", "approval.request"], "topics": ["tasks", "approvals"], "filters": {"dept_id": "it-ops"}}');
  p('  }');
  p('}');
  p('```');
  p('');
  p('`server.welcome.callback{callback_id, state, reason?, challenge_id?, expires_at_ms?, notify}` 仅在本次 hello 声明 `callback` 时出现。星门随即向 `callback.url` POST `callback.v1` challenge（`kind:"challenge"`，含 `challenge_id`/`nonce`/`ts_ms`/`expires_at_ms`，头与通知相同但不含 `X-Dubhe-Seq`、`X-Dubhe-Notification-Type` 为 `challenge`，并带 `X-Dubhe-Challenge-Id`）；接收端须在默认 5 秒（`request_timeout_ms`）内返回 HTTP 2xx 且响应体为 JSON `{"challenge_id":"<原值>","nonce":"<原样回显>"}`（最多读取 4 KiB，不跟随重定向，校验 HMAC 签名/时间戳/可选 Bearer）；通过后状态 `active` 并经既有 WS 连接推送 `callback.status{callback_id, state, reason, expires_at_ms}`。challenge 默认 60 秒 TTL 内最多 3 次（首试+1s/2s 退避，只对网络错误/超时/408/425/429/5xx 重试）；变更 URL/凭据要求重新 challenge，新成功前旧配置保持有效并原子切换；仅修改 `notify` 在 `active` 下校验后立即生效；订阅有效期 24 小时滑动（再次 `client.hello` 续期，同配置不重复 challenge 并复用 `callback_id` 与 `seq`）。`GET /hub/v1/callbacks` 查询当前主体回调摘要（不含凭据与完整 URL）；`DELETE /hub/v1/callbacks/{id}` 撤销并删除凭据密文。');
  p('');
  p('通知以 HTTPS POST 发送，`callback.v1` 信封 `{v:"callback.v1", kind:"notification", callback_id, delivery_id, seq, notification_type, topic, ts_ms, attempt, sender:{core_id}, sensitivity, trace_id?, payload}`；请求头：`Content-Type: application/json`、`User-Agent: Dubhe-Callback/1.0`、`X-Dubhe-Callback-Id`、`X-Dubhe-Delivery-Id`（`dlv-` + 16 位十六进制，重试不变）、`X-Dubhe-Seq`（订阅持久序号，从 1 单调）、`X-Dubhe-Notification-Type`（`event`/`task.terminal`/`approval.request`）、`X-Dubhe-Attempt`、`X-Dubhe-Timestamp`（Unix 毫秒，等于 `body.ts_ms`）、`X-Dubhe-Signature: sha256=<hex>`、可选 `Authorization: Bearer`。验签伪代码：');
  p('');
  p('```text');
  p('raw = exact request body bytes');
  p('ts = header X-Dubhe-Timestamp');
  p('if ts != body.ts_ms: reject');
  p('if abs(now_ms - ts) > 300000: reject');
  p('want = hex(HMAC_SHA256(hmac_secret, ts + "." + raw))');
  p('if !constant_time_equal("sha256=" + want, header X-Dubhe-Signature): reject');
  p('if bearer_token configured and header Authorization != "Bearer " + bearer_token: reject');
  p('dedupe by X-Dubhe-Delivery-Id and (callback_id, seq)');
  p('```');
  p('');
  p('接收端 HTTP 2xx（默认 5 秒超时）视为确认；重试沿用同一 `delivery_id` 与 `seq`，刷新 `ts_ms`/`attempt` 并重新签名。不可重试失败（3xx 与 4xx 除 408/425/429、TLS 证书校验错误）或达 `max_attempts`（默认 8）或条目 TTL 到期转 `dead_letter` 并保留供拉取；网络错误/超时/408/425/429/5xx 指数退避重试（默认 1s–300s ±20%，尊重 429 `Retry-After` 且不超过上限）；401/403、10 分钟内 3 条死信或队列溢出使订阅 `degraded`（停止自动回调，拉取仍可读），须重新 `client.hello` + challenge 成功恢复；队列 512/24h、每主体 4 个订阅、challenge 每主体 10 分钟 5 次与全局 20 次、投递 60/min/订阅与 600/min 全局；超限 `429 ERR_CN_RATE_LIMITED`。回调仅承载通知与摘要（不含审批票据、带外链接、IdP 令牌、原始工具参数），审批决定/任务操作/急停/接管仍须凭自己的 IdP 令牌走既有 REST/WS。');
  p('');
  p('拉取兜底：`GET /hub/v1/notifications?callback_id=<callback_id>&since_seq=<seq>&limit=<1-200>`（或 WS `subscription.pull{callback_id, since_seq}`）读取该订阅持久收件箱 `seq > since_seq` 的条目，响应 `{callback_id, events:[{seq, notification_type, topic, ts_ms, delivery_id, delivery_state, payload, attempts}], next_seq, latest_seq}`；读取不改变投递状态，也不代替 2xx 确认。');
  p('');
  p('A2A 映射：`tasks/pushNotificationConfig/set`、`tasks/pushNotificationConfig/get`、`tasks/pushNotificationConfig/list`、`tasks/pushNotificationConfig/delete`（别名 `pushNotificationConfig/set` 等）与 `message/send` 的 `configuration.pushNotificationConfig` 绑定任务作用域并映射同一 challenge/收件箱/投递/审计管道；`token` 映射 Bearer，`signingSecret` 可选（省略时服务端生成 32 字节并在 `set` 响应返回一次，get/list 不回显）；`a2a.task.v1` 投递体为 A2A Task 根对象（不外包 `callback.v1`），头/签名/序号/审计一致；Agent Card `capabilities.pushNotifications` 随开关动态置真。');
  p('');
  p('错误码：`ERR_CN_CALLBACK_REJECTED`（400，A2A 配置被 URL 策略拒绝或回调推送未启用）、`ERR_CN_UNSUPPORTED_TYPE`（400，枚举/凭据/过滤器非法）、`ERR_CN_FORBIDDEN`（403，`filters.requester` 非本人或跨主体访问）、`ERR_CN_NOT_FOUND`（404，订阅不存在或已撤销）、`ERR_CN_CONFLICT`（409，A2A 重复 id 配置不同）、`ERR_CN_RATE_LIMITED`（429，配额/challenge 超限）；审计事件 `event_type=callback`（固定 JSON detail，不含密钥、URL 路径或业务正文）。');
  p('');
  p('## 4. REST 端点表（`/hub/v1/*` 与 OOB）');
  p('');
  p('所有 REST 响应带 `X-Correlation-Id`（与 `X-Trace-Id` 同值）。错误体：`' + m.error_body.fields + '`；HTTP 状态映射 `' + m.error_body.http_status_mapping + '`。');
  p('');
  p('| 方法 | 路径 | 鉴权 | 查询参数（SD 列出） | 类别 |');
  p('| --- | --- | --- | --- | --- |');
  for (const ep of m.rest_endpoints) {
    p('| ' + ep.method + ' | `' + mdCell(ep.path) + '` | ' + mdCell(ep.auth) + ' | ' + (ep.query ? mdCell(ep.query) : '—') + ' | ' + mdCell(ep.group) + ' |');
  }
  p('');
  p('说明：`POST /hub/v1/intents` 等价于 `intent.submit`；`POST /hub/v1/tasks/{id}/cancel` 等价于 `task.cancel`；`POST /hub/v1/tasks/{id}/input` 等价于 `sensory.input`（用于 `waiting_input` 任务续接）；`POST /hub/v1/approvals/{id}/decision` 等价于 `approval.decision`；`POST /hub/v1/approvals/batch` 为批量审批（仅合格审批人可用）；OOB 页面 `GET` 用 `ticket` 渲染，`POST` 需 Bearer + `ticket` + `args_digest`。');
  p('');
  p(m.task_input);
  p('');
  p('### 4.1 REST 请求体 schema（全部 POST 端点，cut11/R-17）');
  p('');
  p(m.request_schema_intro);
  p('');
  p('| 端点 | 请求体字段（★必填） | 合法枚举与约束 | 最小 JSON 示例 |');
  p('| --- | --- | --- | --- |');
  for (const rs of m.request_schemas) {
    const eps = rs.endpoints.map((e) => '`' + e + '`').join('、');
    p('| ' + eps + ' | ' + mdCell(rs.fields) + ' | ' + mdCell(rs.constraints) + ' | `' + mdCell(JSON.stringify(rs.example)) + '` |');
  }
  p('');
  p('### 4.2 行为口径与安全注记（cut11）');
  p('');
  p('- **通知拉取与存活 WS 会话**：' + m.behavior_notes.notifications_pull);
  p('- **事件通道差异**：' + m.behavior_notes.subscription_pull_vs_events);
  p('- **任务列表分页**：' + m.behavior_notes.tasks_pagination);
  p('- **审计可见性与链计数**：' + m.behavior_notes.audit_visibility);
  p('- **审批票据安全注记**：' + m.behavior_notes.approval_ticket_security);
  p('');
  p('## 5. 错误码表（`ERR_CN_*`）');
  p('');
  p('| ID | 码 | HTTP | 说明 | 可重试 |');
  p('| --- | --- | --- | --- | --- |');
  for (const e of m.errors) p('| ' + e.id + ' | `' + e.code + '` | ' + e.http_status + ' | ' + mdCell(e.description) + ' | ' + mdCell(e.retryable) + ' |');
  p('');
  p('## 6. 事件续传（`after_seq` / `Last-Event-ID`）');
  p('');
  p(m.event_resume.rules);
  p('');
  p('- 失败语义：' + m.event_resume.failures);
  p('');
  p('调用方式（摘要）：');
  p('');
  p('- 轮询：`GET /hub/v1/events?after_seq=<seq>&limit=<n>`；不传 `after_seq` 时可带 `Last-Event-ID: <seq>` 请求头（查询参数优先）；返回全局事件流（可见性/敏感度裁剪，`latest_seq` 为全局事件序号）。');
  p('- 通知：`GET /hub/v1/notifications?since_seq=<seq>&session_id=<WS session_id>`（或 `after_seq` / `Last-Event-ID`）仅读取调用者当前存活 WS 会话的拉取队列，与 WS `subscription.pull{since_seq}` 等价；无存活会话返回 `404 ERR_CN_NOT_FOUND`（`session not found`）。纯 REST 客户端（无 WS 会话）请用 `GET /hub/v1/events` 获取事件流，状态用 `GET /hub/v1/tasks[/{id}]` 与 `GET /hub/v1/approvals[/{id}]`，详见 §4.2。');
  p('- WS `subscription.pull{since_seq}`：返回本会话拉取队列（会话内序号从 1 起，新会话为空），不是全局事件历史；与 `GET /hub/v1/events` 的游标空间不同，详见 §4.2。');
  p('- 全局事件流游标为非负整数事件 `seq`，单调递增；非整数游标返回 `400 ERR_CN_UNSUPPORTED_TYPE`。');
  p('');
  p('## 7. capabilities 目录用法（`/hub/v1/capabilities`，按身份裁剪）');
  p('');
  p(m.capabilities_catalog.rules);
  p('');
  p('- 失败语义：' + m.capabilities_catalog.failures);
  p('- 幂等性：' + m.capabilities_catalog.idempotency);
  p('- 调用方式（摘要）：`GET /hub/v1/capabilities?q=<关键字>&type=skill|tool`（仅 GET，Bearer IdP token）；返回只读运行时目录，按请求人 `scope`、部门与 `max_sensitivity` 裁剪，超敏感度项以 `trimmed:true` 只返回名称/存在摘要。');
  p('');
  p('## 8. 限流与注意事项');
  p('');
  for (const n of m.limits_and_notes) p('- ' + n);
  p('');
  p('## 9. 安全边界声明');
  p('');
  for (const b of m.security_boundary) p('- ' + b);
  p('');
  p('## 10. 公开安全红线');
  p('');
  for (const r of m.public_redlines) p('- ' + r);
  p('');
  p('## 11. 契约索引');
  p('');
  p('| 契约 ID | 名称 |');
  p('| --- | --- |');
  for (const c of m.contracts) p('| ' + c.id + ' | ' + mdCell(c.name) + ' |');
  p('');
  p('## 12. 最小可复制示例');
  p('');
  p('以下五组示例由 SD §8.3.1 原样透传，复制后只需替换 `<IdP access token>` 占位符；示例不含任何真实凭证。');
  p('');
  const exOrder = ['client_hello', 'intent_submit', 'task_response', 'a2a_message_send', 'task_input'];
  exOrder.forEach((key, idx) => {
    const ex = m.examples[key];
    p('### 12.' + (idx + 1) + ' ' + ex.title);
    p('');
    p('说明：' + ex.note);
    p('');
    p('```json');
    p(JSON.stringify(ex.body, null, 2));
    p('```');
    p('');
  });
  p('## 13. 根级兼容别名（G2）');
  p('');
  p(m.root_aliases);
  p('');
  return out.join('\n');
}

function audit(markdown, jsonText, model) {
  const issues = [];
  const scan = (name, text) => {
    const cleaned = text.split(ALLOWED_COMMAND).join('');
    const forbidden = [
      [/\b[A-Za-z]:\\(?:Users|Projects|Windows|Program|tmp)\b/, 'windows-path'],
      [/\b(?:Users|Projects)[\\/]agent_OS\b/i, 'workspace-path'],
      [/(?<![A-Za-z0-9_/-])(?:core|northbound|shared|touchpoint|var|scripts|tests|deploy|cmd|docs|tools)\//, 'internal-path'],
      [/web\/console|\/var\/cabin1\//, 'internal-path'],
      [/\.go\b/, 'go-file'],
      [/\b(?:127\.0\.0\.1|localhost|0\.0\.0\.0)\b/, 'local-host'],
      [/\b192\.168\.\d+\.\d+\b/, 'lan-ip'],
      [/idp\.key|core\.key|admin\.token|secrets\//, 'secret-file'],
      [/-----BEGIN|PRIVATE KEY/, 'private-key'],
      [/AGENTOS_[A-Z_]*(?:KEY|TOKEN|SECRET)/, 'secret-env'],
      [/\b(?:UserVerifier|RequesterToken|DecideApprovalAs|AllowWakeupLayers|CapabilityBackend|ContractBackend|Governance\.)\b/, 'internal-identifier'],
    ];
    for (const [re, label] of forbidden) {
      const m = re.exec(cleaned);
      if (m) issues.push(name + ' forbidden ' + label + ': ' + cleaned.slice(Math.max(0, m.index - 50), m.index + 70).replace(/\s+/g, ' '));
    }
  };
  scan('markdown', markdown);
  scan('json', jsonText);
  const mustMd = [
    '星门接入手册', 'hub.v1', 'OIDC', 'OAuth 2.1', 'scripts/idp-mint', 'client.hello', 'server.welcome', 'intent.submit',
    'task.progress', 'task.terminal', 'approval.decision', 'approval.request', 'subscription.set', 'subscription.pull',
    '/hub/v1/intents', '/hub/v1/tasks', '/hub/v1/approvals/{id}/decision', '/hub/v1/oob/approval/{id}',
    '/hub/v1/capabilities', '/hub/v1/docs/hub-onboarding.md', '/hub/v1/docs/hub-onboarding.json',
    'ERR_CN_AUTH_INVALID', 'ERR_CN_MEMORY_NOT_FOUND', 'after_seq', 'Last-Event-ID', '不可代签',
    '公开发现索引', '最小可复制示例', '合法枚举', '"type": "client.hello"', '"idempotency_key": "intent-diag-001"',
    '"status": "succeeded"', '"method": "message/send"', '根级兼容别名', '/audit/records', '/audit/chain',
    '等价于 `/hub/v1/*` 的兼容别名', '/hub/v1/tasks/{id}/input', 'waiting_input', '鉴权拒绝审计', 'event_type=auth',
    '"kind": "clarification_answer"',
    'REST 请求体 schema', 'content_base64', 'system_catalog', 'ownership', 'relationship', 'terminology',
    'reviewed_preference', 'reviewed_rule', 'conclusion_summary', 'observation', 'not_executed',
    'approval_decision', '/hub/v1/adapters/im/webhook', '/hub/v1/memories/flows', 'session not found',
    'chain.count', 'out_of_band_url', 'limit', 'offset',
    '3.11 回调推送（R-21，可选）', 'security.callback_push.enabled=true', 'X-Dubhe-Signature', 'X-Dubhe-Delivery-Id',
    'ERR_CN_CALLBACK_REJECTED', 'pushNotificationConfig', 'GET /hub/v1/callbacks', 'DELETE /hub/v1/callbacks/{id}',
    'callback_id=<callback_id>', 'subscription.pull{callback_id, since_seq}',
  ];
  for (const needle of mustMd) if (!markdown.includes(needle)) issues.push('markdown missing ' + needle);
  if (!Array.isArray(model.rest_endpoints) || model.rest_endpoints.length < 30) issues.push('endpoint count too low');
  if (!Array.isArray(model.request_schemas) || model.request_schemas.length < 15) issues.push('request schemas count too low');
  if (Array.isArray(model.request_schemas)) {
    const eps = model.request_schemas.flatMap((r) => r.endpoints || []);
    for (const need of SCHEMA_ENDPOINTS) if (!eps.includes(need)) issues.push('request schema endpoint missing ' + need);
  }
  if (!model.behavior_notes || !model.behavior_notes.notifications_pull || !model.behavior_notes.subscription_pull_vs_events || !model.behavior_notes.tasks_pagination || !model.behavior_notes.audit_visibility || !model.behavior_notes.approval_ticket_security) issues.push('behavior notes incomplete');
  if (!model.rest_endpoints.some((ep) => ep.method === 'GET' && ep.path === '/')) issues.push('discovery endpoint missing');
  if (!Array.isArray(model.errors) || model.errors.length < 25) issues.push('error count too low');
  if (!model.callback_push || !model.callback_push.example || !model.callback_push.challenge) issues.push('callback push section missing');
  const cbDefaults = model.callback_push && model.callback_push.delivery && model.callback_push.delivery.defaults;
  if (!cbDefaults) issues.push('callback push defaults missing');
  else if (cbDefaults.challenge_ttl_ms !== 60000 || cbDefaults.max_attempts !== 8 || cbDefaults.max_in_flight !== 1) issues.push('callback push defaults mismatch');
  if (model.message_types.client_to_hub.length < 10) issues.push('client message count too low');
  if (model.message_types.hub_to_client.length < 14) issues.push('server message count too low');
  if (!model.examples || Object.keys(model.examples).length !== 5) issues.push('examples count wrong');
  if (!model.examples || !model.examples.task_input) issues.push('task input example missing');
  if (!model.auth_denial_audit || !model.task_input) issues.push('R-14/R-15 manual sections missing');
  if (!model.root_aliases || model.root_aliases.length < 100) issues.push('root aliases missing');
  if (!model.discovery || !Array.isArray(model.discovery.links) || model.discovery.links.length !== 6) issues.push('discovery links wrong');
  if (issues.length) throw new Error('onboarding audit failed:\n' + issues.join('\n'));
}

export function buildOnboarding() {
  const model = buildModel();
  const markdown = renderMarkdown(model) + '\n';
  const jsonText = JSON.stringify(model, null, 2) + '\n';
  audit(markdown, jsonText, model);
  fs.mkdirSync(OUT_DIR, { recursive: true });
  fs.writeFileSync(path.join(OUT_DIR, MD_NAME), markdown, 'utf8');
  fs.writeFileSync(path.join(OUT_DIR, JSON_NAME), jsonText, 'utf8');
  console.log('onboarding', MD_NAME, Buffer.byteLength(markdown, 'utf8'), 'bytes');
  console.log('onboarding', JSON_NAME, Buffer.byteLength(jsonText, 'utf8'), 'bytes');
  return { markdown, jsonText, model };
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  buildOnboarding();
}
