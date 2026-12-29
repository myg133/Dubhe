import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { buildOnboarding } from './build-onboarding.mjs';

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..');
const OUT = path.join(ROOT, 'docs/design');

function esc(s) {
  return String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
}

function inline(s) {
  let out = '';
  let i = 0;
  while (i < s.length) {
    if (s[i] === '`') {
      const j = s.indexOf('`', i + 1);
      if (j > i) {
        out += '<code>' + esc(s.slice(i + 1, j)) + '</code>';
        i = j + 1;
        continue;
      }
    }
    if (s.startsWith('**', i)) {
      const j = s.indexOf('**', i + 2);
      if (j > i) {
        out += '<strong>' + inline(s.slice(i + 2, j)) + '</strong>';
        i = j + 2;
        continue;
      }
    }
    if (s[i] === '[') {
      const m = /^\[([^\]]+)\]\(([^)\s]+)\)/.exec(s.slice(i));
      if (m) {
        out += '<a href="' + esc(m[2]) + '">' + inline(m[1]) + '</a>';
        i += m[0].length;
        continue;
      }
    }
    if (s[i] === '<') {
      const m = /^<\/?[a-zA-Z][^>]*>/.exec(s.slice(i));
      if (m) {
        out += m[0];
        i += m[0].length;
        continue;
      }
    }
    out += esc(s[i]);
    i += 1;
  }
  return out;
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

function slugId(prefix, n) {
  return prefix + '-' + n;
}

function parse(md) {
  const lines = md.replace(/\r\n/g, '\n').split('\n');
  const blocks = [];
  const toc = [];
  let i = 0;
  let hn = 0;
  while (i < lines.length) {
    const line = lines[i];
    if (/^```/.test(line)) {
      const lang = line.slice(3).trim();
      const buf = [];
      i += 1;
      while (i < lines.length && !/^```/.test(lines[i])) {
        buf.push(lines[i]);
        i += 1;
      }
      i += 1;
      blocks.push({ t: 'code', lang, text: buf.join('\n') });
      continue;
    }
    const svg = /^@@SVG:([a-zA-Z0-9_-]+)@@\s*$/.exec(line);
    if (svg) {
      blocks.push({ t: 'html', html: svgMap[svg[1]] || '' });
      i += 1;
      continue;
    }
    const h = /^(#{1,4})\s+(.*)$/.exec(line);
    if (h) {
      const level = h[1].length;
      const text = h[2].trim();
      if (level === 1) {
        blocks.push({ t: 'h1', text });
      } else {
        hn += 1;
        const id = slugId('h', hn);
        blocks.push({ t: 'h' + level, id, text });
        if (level === 2 || level === 3) toc.push({ level, id, text });
      }
      i += 1;
      continue;
    }
    if (/^\s*---+\s*$/.test(line)) {
      blocks.push({ t: 'hr' });
      i += 1;
      continue;
    }
    if (/^\s*>/.test(line)) {
      const buf = [];
      while (i < lines.length && /^\s*>/.test(lines[i])) {
        buf.push(lines[i].replace(/^\s*>\s?/, ''));
        i += 1;
      }
      blocks.push({ t: 'quote', lines: buf });
      continue;
    }
    if (/^\s*\|/.test(line) && i + 1 < lines.length && /^\s*\|?\s*:?-{3,}/.test(lines[i + 1])) {
      const head = splitRow(line);
      i += 2;
      const rows = [];
      while (i < lines.length && /^\s*\|/.test(lines[i])) {
        rows.push(splitRow(lines[i]));
        i += 1;
      }
      blocks.push({ t: 'table', head, rows });
      continue;
    }
    if (/^\s*\|/.test(line) && blocks.length && blocks[blocks.length - 1].t === 'table') {
      const prev = blocks[blocks.length - 1];
      while (i < lines.length && /^\s*\|/.test(lines[i])) {
        prev.rows.push(splitRow(lines[i]));
        i += 1;
      }
      continue;
    }
    const listMatch = /^(\s*)([-*]|\d+\.)\s+/.exec(line);
    if (listMatch) {
      const items = [];
      let baseIndent = listMatch[1].length;
      const ordered = /\d+\./.test(listMatch[2]);
      while (i < lines.length) {
        const m = /^(\s*)([-*]|\d+\.)\s+(.*)$/.exec(lines[i]);
        if (m) {
          if (m[1].length < baseIndent) break;
          const level = Math.round((m[1].length - baseIndent) / 2);
          items.push({ level: Math.max(0, level), ordered: /\d+\./.test(m[2]), text: m[3] });
          i += 1;
          continue;
        }
        if (lines[i].trim() === '') {
          const nxt = lines[i + 1] || '';
          if (/^(\s*)([-*]|\d+\.)\s+/.test(nxt)) {
            i += 1;
            continue;
          }
          break;
        }
        if (/^\s+/.test(lines[i]) && items.length) {
          items[items.length - 1].text += ' ' + lines[i].trim();
          i += 1;
          continue;
        }
        break;
      }
      blocks.push({ t: 'list', items });
      continue;
    }
    if (line.trim() === '') {
      i += 1;
      continue;
    }
    const buf = [];
    while (i < lines.length && lines[i].trim() !== '' && !/^(#{1,4})\s/.test(lines[i]) && !/^```/.test(lines[i]) && !/^\s*>/.test(lines[i]) && !/^\s*\|/.test(lines[i]) && !/^(\s*)([-*]|\d+\.)\s+/.test(lines[i]) && !/^\s*---+\s*$/.test(lines[i]) && !/^@@SVG:/.test(lines[i])) {
      buf.push(lines[i].trim());
      i += 1;
    }
    blocks.push({ t: 'p', text: buf.join(' ') });
  }
  return { blocks, toc };
}

function renderBlocks(blocks) {
  const out = [];
  for (const b of blocks) {
    if (b.t === 'h1') out.push('<h1>' + inline(b.text) + '</h1>');
    else if (b.t === 'h2' || b.t === 'h3' || b.t === 'h4') {
      out.push('<' + b.t + ' id="' + b.id + '"><a class="anchor" href="#' + b.id + '">#</a>' + inline(b.text) + '</' + b.t + '>');
    } else if (b.t === 'p') out.push('<p>' + inline(b.text) + '</p>');
    else if (b.t === 'hr') out.push('<hr>');
    else if (b.t === 'quote') out.push('<blockquote>' + b.lines.map((l) => '<p>' + inline(l) + '</p>').join('') + '</blockquote>');
    else if (b.t === 'code') out.push('<pre><code>' + esc(b.text) + '</code></pre>');
    else if (b.t === 'html') out.push(b.html);
    else if (b.t === 'table') {
      const head = '<thead><tr>' + b.head.map((c) => '<th>' + inline(c) + '</th>').join('') + '</tr></thead>';
      const rows = b.rows.map((r) => {
        const cells = [];
        for (let k = 0; k < b.head.length; k += 1) cells.push('<td>' + inline(r[k] ?? '') + '</td>');
        return '<tr>' + cells.join('') + '</tr>';
      }).join('');
      out.push('<div class="table-wrap"><table>' + head + '<tbody>' + rows + '</tbody></table></div>');
    } else if (b.t === 'list') {
      let html = '';
      let stack = [];
      for (const it of b.items) {
        while (stack.length > it.level + 1) {
          html += '</li></' + stack.pop() + '>';
        }
        if (stack.length === it.level + 1) {
          html += '</li>';
          const tag = it.ordered ? 'ol' : 'ul';
          if (stack[stack.length - 1] !== tag) {
            html += '</' + stack.pop() + '><' + tag + '>';
            stack.push(tag);
          }
        } else {
          const tag = it.ordered ? 'ol' : 'ul';
          html += '<' + tag + '>';
          stack.push(tag);
        }
        let txt = it.text;
        if (/^\[ \]\s/.test(txt)) txt = '☐ ' + txt.slice(4);
        else if (/^\[x\]\s/i.test(txt)) txt = '☑ ' + txt.slice(4);
        html += '<li>' + inline(txt);
      }
      while (stack.length) {
        html += '</li></' + stack.pop() + '>';
      }
      out.push(html);
    }
  }
  return out.join('\n');
}

const C = {
  ink: '#0f172a',
  text: '#334155',
  line: '#94a3b8',
  blue: '#1d4ed8',
  blueBg: '#eff6ff',
  blueBd: '#93c5fd',
  green: '#047857',
  greenBg: '#ecfdf5',
  greenBd: '#6ee7b7',
  amber: '#b45309',
  amberBg: '#fffbeb',
  amberBd: '#fcd34d',
  red: '#b91c1c',
  redBg: '#fef2f2',
  redBd: '#fca5a5',
  purple: '#6d28d9',
  purpleBg: '#f5f3ff',
  purpleBd: '#c4b5fd',
  slateBg: '#f1f5f9',
  white: '#ffffff',
};

function box(x, y, w, h, title, lines = [], opt = {}) {
  const fill = opt.fill || C.white;
  const stroke = opt.stroke || C.blueBd;
  const dash = opt.dash ? ' stroke-dasharray="6 4"' : '';
  let s = `<rect x="${x}" y="${y}" width="${w}" height="${h}" rx="9" fill="${fill}" stroke="${stroke}" stroke-width="1.5"${dash}/>`;
  const tx = x + w / 2;
  const fs = opt.fs || 13;
  const tfs = opt.tfs || 13.5;
  if (opt.left) {
    s += `<text x="${x + 12}" y="${y + 22}" font-size="${tfs}" font-weight="700" fill="${C.ink}">${esc(title)}</text>`;
    lines.forEach((l, idx) => {
      s += `<text x="${x + 12}" y="${y + 22 + (idx + 1) * (fs + 5)}" font-size="${fs}" fill="${C.text}">${esc(l)}</text>`;
    });
  } else {
    s += `<text x="${tx}" y="${y + 22}" text-anchor="middle" font-size="${tfs}" font-weight="700" fill="${C.ink}">${esc(title)}</text>`;
    lines.forEach((l, idx) => {
      s += `<text x="${tx}" y="${y + 22 + (idx + 1) * (fs + 5)}" text-anchor="middle" font-size="${fs}" fill="${C.text}">${esc(l)}</text>`;
    });
  }
  return s;
}

function arrow(x1, y1, x2, y2, opt = {}) {
  const color = opt.color || C.line;
  const w = opt.w || 1.6;
  const dash = opt.dash ? ' stroke-dasharray="5 4"' : '';
  return `<line x1="${x1}" y1="${y1}" x2="${x2}" y2="${y2}" stroke="${color}" stroke-width="${w}"${dash} marker-end="url(#${opt.marker || 'arr'})"/>`;
}

function label(x, y, text, opt = {}) {
  return `<text x="${x}" y="${y}" font-size="${opt.fs || 12}" fill="${opt.fill || C.text}" text-anchor="${opt.anchor || 'middle'}" font-weight="${opt.weight || 400}">${esc(text)}</text>`;
}

function defs() {
  return `<defs>
  <marker id="arr" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse"><path d="M0,0 L10,5 L0,10 z" fill="${C.line}"/></marker>
  <marker id="arrBlue" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse"><path d="M0,0 L10,5 L0,10 z" fill="${C.blue}"/></marker>
  <marker id="arrGreen" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse"><path d="M0,0 L10,5 L0,10 z" fill="${C.green}"/></marker>
  <marker id="arrRed" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse"><path d="M0,0 L10,5 L0,10 z" fill="${C.red}"/></marker>
  </defs>`;
}

function figure(inner, vbW, vbH, caption) {
  return `<figure class="diagram"><div class="svg-wrap"><svg viewBox="0 0 ${vbW} ${vbH}" xmlns="http://www.w3.org/2000/svg" role="img" aria-label="${esc(caption)}">${defs()}${inner}</svg></div><figcaption>${esc(caption)}</figcaption></figure>`;
}

const svgMap = {};

svgMap.context = figure([
  label(500, 22, '系统上下文：唯一智能内核 + 双向协议 + 触点（当前 gRPC 绑定）', { fs: 15, weight: 700, fill: C.ink }),
  box(20, 55, 200, 120, '客户端触点（北向）', ['Web 控制台 / IM / CLI·IDE', 'A2A 客户端', '意图 · 审批决定 · 感官输入', '不持有业务权限'], { fill: C.greenBg, stroke: C.greenBd, left: true }),
  box(260, 65, 170, 100, '北向接入网关', ['WSS /hub/v1/ws', 'REST · 附件 · A2A', '能力协商与降级'], { fill: C.greenBg, stroke: C.greenBd }),
  box(470, 45, 300, 330, '星核（Core）', [], { fill: C.blueBg, stroke: C.blueBd, tfs: 15 }),
  box(488, 78, 264, 38, '接入层 gateway：握手 · 注册 · L0 · 信用背压', [], { fill: C.white, stroke: C.blueBd, fs: 12, tfs: 12.5 }),
  box(488, 124, 264, 38, '事件与漏斗池：pipeline · funnel（L1/触发）', [], { fill: C.white, stroke: C.blueBd, tfs: 12.5 }),
  box(488, 170, 264, 38, '治理关口：权限 · 敏感度 · 预算 · 审批 · 急停', [], { fill: C.white, stroke: C.blueBd, tfs: 12.5 }),
  box(488, 216, 264, 38, '编排：Temporal 工作流 · 对账 · 回执', [], { fill: C.white, stroke: C.blueBd, tfs: 12.5 }),
  box(488, 262, 264, 38, '推理池：无状态 · 一次运行=一个决策单元', [], { fill: C.white, stroke: C.blueBd, tfs: 12.5 }),
  box(488, 308, 264, 46, '态势 · 记忆 · 审计 · 运行时注册（易失）', [], { fill: C.white, stroke: C.blueBd, tfs: 12.5 }),
  box(820, 55, 160, 190, '系统触点', ['通道客户端', 'PEP 本地复核', 'MCP 工具层', '感知器 · 本地队列', 'Skill 包（含历史版本）', '脚本沙箱（计划）'], { fill: C.amberBg, stroke: C.amberBd, left: true, fs: 12 }),
  box(820, 290, 160, 80, '被连接系统', ['业务系统 / 数据库', '既有 MCP Server', 'G1–G5 接入'], { fill: C.slateBg, stroke: C.line }),
  arrow(220, 105, 258, 105, { marker: 'arrGreen' }),
  arrow(258, 128, 220, 128, { marker: 'arrGreen' }),
  label(240, 190, 'HTTPS/WSS', { fs: 11 }),
  arrow(430, 115, 468, 115, { marker: 'arrBlue', color: C.blue, w: 2 }),
  arrow(468, 140, 430, 140, { marker: 'arrBlue', color: C.blue, w: 2 }),
  label(450, 182, 'B1 北向', { fs: 11 }),
  arrow(770, 125, 818, 125, { marker: 'arrBlue', color: C.blue, w: 2 }),
  arrow(818, 150, 770, 150, { marker: 'arrBlue', color: C.blue, w: 2 }),
  label(794, 190, 'B2 南向', { fs: 11 }),
  label(794, 206, 'gRPC', { fs: 11 }),
  label(794, 220, 'tp.v1', { fs: 11 }),
  arrow(900, 245, 900, 288, { marker: 'arr', color: C.line }),
  arrow(880, 288, 880, 245, { marker: 'arr', color: C.line }),
  label(940, 272, 'MCP', { fs: 11 }),
  arrow(470, 345, 240, 420, { dash: true, color: C.purple, marker: 'arr' }),
  box(20, 420, 180, 78, 'Temporal Server', ['持久工作流 / 信号', '自建私有部署（计划）'], { fill: C.purpleBg, stroke: C.purpleBd, fs: 12 }),
  box(220, 420, 180, 78, 'anspire 模型网关', ['唯一模型出口', '能力清单 PEND-01'], { fill: C.purpleBg, stroke: C.purpleBd, fs: 12 }),
  box(420, 420, 180, 78, '公司 IdP / KMS', ['OIDC / OAuth 2.1', '工作负载身份（计划）'], { fill: C.purpleBg, stroke: C.purpleBd, fs: 12 }),
  box(620, 420, 180, 78, 'PostgreSQL · Redis', ['生产主存储 / 易失共享', '对象存储（计划）'], { fill: C.purpleBg, stroke: C.purpleBd, fs: 12 }),
  box(820, 420, 160, 78, '监控 / SIEM', ['OTel 指标 · trace', '审计转发（计划）'], { fill: C.purpleBg, stroke: C.purpleBd, fs: 12 }),
], 1000, 520, '图 1 · 系统上下文与逻辑架构（实线=已实现/当前；虚线/计划=目标形态）');

svgMap.topology = figure([
  label(500, 22, '进程拓扑与状态归属：状态全部外置，进程可随时重启', { fs: 15, weight: 700, fill: C.ink }),
  box(20, 45, 450, 270, 'agentd（星核进程，可多实例）', [], { fill: C.blueBg, stroke: C.blueBd, tfs: 15 }),
  box(38, 78, 200, 52, '接入层 (gateway)', ['gRPC 双向流 · 握手 · 信用'], { fs: 12, tfs: 12 },
  ),
  box(252, 78, 200, 52, '事件与漏斗池', ['pipeline · funnel（按源分区）'], { fs: 12, tfs: 12 }),
  box(38, 142, 200, 52, '推理 agent 池', ['无状态 · inference.Provider'], { fs: 12, tfs: 12 }),
  box(252, 142, 200, 52, '任务执行池', ['Temporal worker · TaskWorkflow'], { fs: 12, tfs: 12 }),
  box(38, 206, 200, 46, '治理关口', ['governance · PEP 远端复核配合'], { fs: 12, tfs: 12 }),
  box(252, 206, 200, 46, '控制面（仅回环）', ['127.0.0.1:7444 · 运维/调试'], { fs: 12, tfs: 12 }),
  box(38, 262, 414, 40, '运行时注册（易失）· 连接对象 · 消费者 goroutine · 唤醒配额窗口', [], { fill: C.white, stroke: C.line, fs: 12, tfs: 12.5 }),
  box(540, 45, 250, 270, 'touchpointd（系统触点，有状态边缘单元）', [], { fill: C.amberBg, stroke: C.amberBd, tfs: 14.5 }),
  box(558, 78, 214, 38, '通道客户端：握手 / 重连 / 续传 / 信用', [], { fs: 11.5, tfs: 12 }),
  box(558, 122, 104, 42, 'PEP 本地复核', ['令牌/审批/幂等'], { fs: 11, tfs: 12 }),
  box(670, 122, 102, 42, 'MCP 客户端', ['tools/call'], { fs: 11, tfs: 12 }),
  box(558, 170, 104, 42, '感知器', ['alert-poll / 订阅'], { fs: 11, tfs: 12 }),
  box(670, 170, 102, 42, 'Skill 管理', ['L1/L2/L3 历史版本'], { fs: 11, tfs: 12 }),
  box(558, 218, 214, 36, '本地事件队列 / 游标 / 幂等表 / 回执', [], { fs: 11.5, tfs: 12 }),
  box(558, 260, 214, 40, '本地密钥 + skill 私有存储（唯一事实来源）', [], { fs: 11.5, tfs: 12 }),
  box(840, 55, 145, 90, 'Temporal Server', ['工作流历史 / 定时器', '信号 / 任务队列'], { fill: C.purpleBg, stroke: C.purpleBd, fs: 12 }),
  box(840, 190, 145, 100, 'MCP Server / 被连接系统', ['真实系统或演示系统', '仅所属触点可达'], { fill: C.slateBg, stroke: C.line, fs: 12 }),
  arrow(470, 100, 538, 100, { color: C.blue, w: 2, marker: 'arrBlue' }),
  arrow(538, 125, 470, 125, { color: C.blue, w: 2, marker: 'arrBlue' }),
  label(504, 92, 'gRPC 流', { fs: 11 }),
  arrow(450, 165, 838, 95, { color: C.purple, dash: true, marker: 'arr' }),
  label(660, 125, 'Temporal SDK', { fs: 11 }),
  arrow(732, 163, 838, 230, { color: C.amber, marker: 'arr' }),
  label(792, 188, 'MCP', { fs: 11 }),
  box(20, 360, 230, 84, 'core.db（bbolt）', ['v0.1 全量状态：事件/任务/审批', '回执/审计/急停/态势'], { fill: C.white, stroke: C.blueBd, fs: 12, dash: true }),
  box(270, 360, 230, 84, 'PostgreSQL（计划）', ['生产主状态库（DEC-06）', 'TBL-P-01..20'], { fill: C.white, stroke: C.blueBd, fs: 12, dash: true }),
  box(520, 360, 220, 84, 'touchpoint.db + skills/', ['游标/未确认/事件日志', '幂等表/回执/历史版本'], { fill: C.white, stroke: C.amberBd, fs: 12 }),
  box(760, 360, 220, 84, 'Redis（计划）', ['运行时注册 + 租约', '会话/订阅/限流（DEC-07）'], { fill: C.white, stroke: C.purpleBd, fs: 12, dash: true }),
  arrow(130, 315, 130, 358, { dash: true }),
  arrow(385, 315, 385, 358, { dash: true }),
  arrow(665, 300, 665, 358, {}),
  arrow(620, 315, 800, 358, { dash: true }),
], 1000, 470, '图 2 · 进程与存储拓扑（dashed=生产目标/计划；状态不在进程内）');

svgMap.trust = figure([
  label(480, 22, '治理关口与信任边界', { fs: 15, weight: 700, fill: C.ink }),
  box(20, 60, 170, 150, '客户端域', ['Web/IM/CLI/A2A', '员工 IdP 令牌', '不持业务权限'], { fill: C.greenBg, stroke: C.greenBd, fs: 12 }),
  box(235, 45, 330, 250, '中枢服务域（平台组）', [], { fill: C.blueBg, stroke: C.blueBd, tfs: 15 }),
  box(255, 78, 290, 40, 'B1 北向：IdP 令牌 → 重建身份 → RBAC', [], { fs: 12, tfs: 12.5 }),
  box(255, 126, 290, 40, '治理关口（治理组强制校验，模型绕不过）', [], { fs: 12, tfs: 12.5 }),
  box(255, 174, 290, 40, '编排 / 推理池 / 态势 / 审计 / 资产', [], { fs: 12, tfs: 12.5 }),
  box(255, 222, 140, 52, 'B2 南向出口', ['mTLS + 签名令牌/凭证'], { fs: 11.5, tfs: 12 }),
  box(410, 222, 135, 52, 'B4 模型出口', ['仅经 anspire'], { fs: 12, tfs: 12 }),
  box(605, 45, 190, 250, '触点域', ['独立工作负载身份', '本地 PEP 强制复核', '系统凭证按连接隔离', '仅所属触点可调 MCP'], { fill: C.amberBg, stroke: C.amberBd, fs: 12 }),
  box(830, 60, 140, 150, '被连接系统域', ['业务系统', '既有 MCP', 'G1–G5 接入'], { fill: C.slateBg, stroke: C.line, fs: 12 }),
  arrow(190, 120, 253, 120, { color: C.green, marker: 'arrGreen' }),
  label(215, 108, 'B1', { fs: 12, weight: 700, fill: C.green }),
  arrow(585, 120, 603, 120, { color: C.blue, marker: 'arrBlue' }),
  label(594, 108, 'B2', { fs: 12, weight: 700, fill: C.blue }),
  arrow(795, 120, 828, 120, { color: C.amber, marker: 'arr' }),
  label(812, 108, 'B3', { fs: 12, weight: 700, fill: C.amber }),
  arrow(480, 295, 480, 340, { color: C.purple, marker: 'arr' }),
  label(530, 322, 'B4：请求带请求人/dept/敏感度上限/预算', { fs: 11, anchor: 'start' }),
  box(360, 340, 240, 60, '模型域：anspire 模型网关', ['唯一模型出口 · 审计透传 · 配额'], { fill: C.purpleBg, stroke: C.purpleBd, fs: 12 }),
  box(60, 340, 240, 60, '身份域：公司 IdP + 工作负载身份', ['OIDC / OAuth 2.1 / RFC 8693 / mTLS'], { fill: C.greenBg, stroke: C.greenBd, fs: 12 }),
  box(660, 340, 270, 60, 'B6 运维面 / B5 数据出域', ['管理动作审计 · S2/S3 明细不落态势'], { fill: C.slateBg, stroke: C.line, fs: 12 }),
], 990, 425, '图 3 · 信任边界与治理关口（B1–B6）');

svgMap.comm = figure([
  label(500, 22, '通信时序：统一 gRPC 双向流（事件 / 命令 / 回执 / 心跳 / 技能）', { fs: 15, weight: 700, fill: C.ink }),
  box(30, 55, 170, 50, '系统触点', ['通道客户端 + PEP'], { fill: C.amberBg, stroke: C.amberBd, tfs: 13 }),
  box(290, 55, 190, 50, '星核接入层', ['gateway.Channel'], { fill: C.blueBg, stroke: C.blueBd, tfs: 13 }),
  box(560, 55, 210, 50, '管道 / 漏斗 / 编排', ['pipeline · funnel · orchestration'], { fill: C.blueBg, stroke: C.blueBd, tfs: 13 }),
  box(840, 55, 140, 50, 'Temporal', ['TaskWorkflow'], { fill: C.purpleBg, stroke: C.purpleBd, tfs: 13 }),
  `<line x1="115" y1="110" x2="115" y2="520" stroke="${C.line}" stroke-width="1.2" stroke-dasharray="4 4"/>`,
  `<line x1="385" y1="110" x2="385" y2="520" stroke="${C.line}" stroke-width="1.2" stroke-dasharray="4 4"/>`,
  `<line x1="665" y1="110" x2="665" y2="520" stroke="${C.line}" stroke-width="1.2" stroke-dasharray="4 4"/>`,
  `<line x1="910" y1="110" x2="910" y2="520" stroke="${C.line}" stroke-width="1.2" stroke-dasharray="4 4"/>`,
  arrow(120, 150, 380, 150, { color: C.green, marker: 'arrGreen', w: 2 }), label(250, 142, '① Event（cursor / dedup_key / priority）', { fs: 11.5 }),
  label(250, 168, '受 credit 窗口约束', { fs: 11, fill: C.green }),
  arrow(380, 192, 120, 192, { color: C.blue, marker: 'arrBlue' }), label(250, 186, '② EventAck（acked_cursors）', { fs: 11.5 }),
  arrow(380, 222, 120, 222, { color: C.blue, marker: 'arrBlue' }), label(250, 216, '③ Backpressure（credit 绝对值 / action / retry_after）', { fs: 11.5 }),
  arrow(380, 250, 660, 250, { color: C.blue, marker: 'arrBlue' }), label(520, 244, 'L0 持久化 → 通知分发器', { fs: 11.5 }),
  arrow(665, 282, 380, 282, { color: C.blue, marker: 'arrBlue' }), label(522, 276, '④ DescribeSkill / FetchSkill（L2 / L3）', { fs: 11.5 }),
  arrow(380, 312, 120, 312, { color: C.blue, marker: 'arrBlue' }), label(250, 306, '⑤ 技能请求下行', { fs: 11.5 }),
  arrow(120, 336, 380, 336, { color: C.green, marker: 'arrGreen' }), label(250, 330, 'SkillSummary / SkillDocument（签名）', { fs: 11.5 }),
  arrow(660, 372, 910, 372, { color: C.purple, marker: 'arr' }), label(785, 366, 'StartTask / 信号', { fs: 11.5 }),
  arrow(910, 398, 660, 398, { color: C.purple, marker: 'arr' }), label(785, 392, '调度 TaskWorkflow / Activity', { fs: 11.5 }),
  arrow(665, 430, 380, 430, { color: C.blue, marker: 'arrBlue', w: 2 }), label(522, 424, '⑥ Command（action / params / 令牌 / 审批凭证 / 幂等键）', { fs: 11.5 }),
  label(522, 448, '含 action=reconcile / replay / cancel', { fs: 11, fill: C.blue }),
  arrow(380, 470, 120, 470, { color: C.blue, marker: 'arrBlue' }), label(250, 464, '⑥ Command 下行', { fs: 11.5 }),
  arrow(120, 492, 380, 492, { color: C.green, marker: 'arrGreen' }), label(250, 486, '⑦ Ack（收到）→ ⑧ Receipt（签名结果，后置）', { fs: 11.5 }),
  label(910, 510, '⚙ 同一连接共用连接对象、游标与回执体系', { fs: 11, anchor: 'end' }),
], 1000, 530, '图 4 · 南向通信时序（当前 gRPC 双向流绑定；MCP 目标绑定见 DEC-03）');

svgMap.northbound = figure([
  label(500, 22, '北向：原生中枢接入协议 + 客户端适配层（第二刀 MS-06/07）', { fs: 15, weight: 700, fill: C.ink }),
  box(20, 55, 190, 250, '客户端触点', ['Web 控制台 / 桌面', 'IM 机器人（卡片）', 'CLI / IDE（文本流）', '已有 A2A 平台', '不持业务权限，只做'], { fill: C.greenBg, stroke: C.greenBd, fs: 12 }),
  box(260, 55, 250, 250, '北向接入网关 + 适配层', [], { fill: C.blueBg, stroke: C.blueBd, tfs: 14 }),
  box(276, 88, 218, 34, 'WSS /hub/v1/ws · REST 附件/healthz', [], { fs: 11.5, tfs: 12 }),
  box(276, 128, 218, 34, 'client.hello：IdP 令牌 + 能力协商', [], { fs: 11.5, tfs: 12 }),
  box(276, 168, 218, 34, '降级决策 + 审计（语义不降级）', [], { fs: 11.5, tfs: 12 }),
  box(276, 208, 218, 34, 'IM / CLI / A2A 适配器', [], { fs: 11.5, tfs: 12 }),
  box(276, 248, 218, 40, '会话 · 订阅 · 推送（Redis/DB）', [], { fs: 11.5, tfs: 12 }),
  box(560, 55, 200, 250, '星核服务接口（CTR-M-06）', [], { fill: C.blueBg, stroke: C.blueBd, tfs: 14 }),
  box(574, 88, 172, 32, 'SubmitIntent → Task', [], { fs: 11.5, tfs: 12 }),
  box(574, 126, 172, 32, 'DecideApproval + Temporal 信号', [], { fs: 11.5, tfs: 12 }),
  box(574, 164, 172, 32, 'Cancel · Takeover · Query*', [], { fs: 11.5, tfs: 12 }),
  box(574, 202, 172, 32, 'SubscribeEvents / 漏斗结果', [], { fs: 11.5, tfs: 12 }),
  box(574, 240, 172, 48, '查询：态势/注册表/审计/审批/unknown', [], { fs: 11.5, tfs: 12 }),
  box(810, 55, 170, 120, '治理/编排/态势/审计', ['权限 · 审批 · 急停 · 接管', 'Temporal 工作流', '态势/记忆/审计'], { fill: C.slateBg, stroke: C.line, fs: 12 }),
  box(810, 185, 170, 120, 'Web 控制台（MS-07）', ['事件流与漏斗结果', '任务看板 · 审批批/拒', '急停与手动接管', '审计与回执 · unknown'], { fill: C.greenBg, stroke: C.greenBd, fs: 12 }),
  arrow(210, 105, 258, 105, { color: C.green, marker: 'arrGreen' }),
  arrow(258, 125, 210, 125, { color: C.blue, marker: 'arrBlue' }),
  label(234, 95, 'WSS/REST', { fs: 11 }),
  arrow(510, 110, 558, 110, { color: C.blue, marker: 'arrBlue' }),
  arrow(558, 135, 510, 135, { color: C.green, marker: 'arrGreen' }),
  label(534, 100, '内部接口', { fs: 11 }),
  arrow(760, 120, 808, 120, { color: C.line, marker: 'arr' }),
  arrow(895, 175, 895, 183, { color: C.green, marker: 'arrGreen' }),
  box(810, 320, 170, 88, '能力降级（语义不降级）', ['流式 → 分段/一次返回', '审批 UI → 带外链接', '富媒体 → 链接/摘要', '推送 → 拉取'], { fill: C.amberBg, stroke: C.amberBd, fs: 11, tfs: 12 }),
  label(660, 344, 'A2A：Agent Card · SendMessage · GetTask · TaskState 映射', { fs: 11.5 }),
], 990, 425, '图 5 · 北向接入链路（原生协议优先，四类客户端适配与能力降级）');

svgMap.deploy = figure([
  label(500, 22, '部署形态：单机（v0.1 已验证）vs 生产（多实例 + 共享状态，DEC-05/06/07）', { fs: 15, weight: 700, fill: C.ink }),
  box(20, 45, 450, 300, '单机形态：开发 / 测试 / 演示 / 单域试点', [], { fill: C.slateBg, stroke: C.line, tfs: 14 }),
  box(40, 92, 120, 58, 'demo-system', ['假告警+工单', '仅演示'], { fill: C.white, stroke: C.amberBd, fs: 11, tfs: 12 }),
  box(185, 92, 120, 58, 'mcp-server', ['MCP 工具层', '仅演示'], { fill: C.white, stroke: C.amberBd, fs: 11, tfs: 12 }),
  box(330, 92, 125, 58, 'Temporal CLI', ['server start-dev', '本地文件持久化'], { fill: C.white, stroke: C.purpleBd, fs: 11, tfs: 12 }),
  box(40, 200, 160, 70, 'agentd', ['gRPC 随机 · control 回环', 'bbolt core.db + core.key'], { fill: C.white, stroke: C.blueBd, fs: 11, tfs: 13 }),
  box(260, 200, 195, 70, 'touchpointd', ['到 agentd gRPC 随机', 'touchpoint.db + skills/ + key'], { fill: C.white, stroke: C.amberBd, fs: 11, tfs: 13 }),
  arrow(185, 121, 162, 121, { color: C.line, marker: 'arr' }),
  label(173, 112, 'HTTP', { fs: 10 }),
  arrow(245, 150, 330, 198, { color: C.amber, marker: 'arr' }),
  label(303, 172, 'MCP', { fs: 10.5 }),
  arrow(200, 222, 258, 222, { color: C.blue, w: 2, marker: 'arrBlue' }),
  arrow(258, 246, 200, 246, { color: C.blue, w: 2, marker: 'arrBlue' }),
  arrow(150, 198, 360, 152, { color: C.purple, dash: true, marker: 'arr' }),
  label(262, 168, 'Temporal SDK', { fs: 10.5 }),
  label(235, 290, 'gRPC 双向流（localhost 明文 + 签名握手/令牌/回执）', { fs: 11 }),
  label(245, 326, '约束：仅用于开发/演示/单域试点；禁止暴露非可信网络', { fs: 11.5, fill: C.amber }),

  box(500, 45, 480, 300, '生产形态：多实例无状态 + 共享持久化 + mTLS', [], { fill: C.blueBg, stroke: C.blueBd, tfs: 14 }),
  box(520, 82, 130, 52, '北向 L7 网关', ['HTTPS/WSS :8443'], { fill: C.greenBg, stroke: C.greenBd, fs: 11, tfs: 12 }),
  box(675, 82, 130, 52, '北向网关 × N', ['MOD-25/26 无状态'], { fill: C.white, stroke: C.blueBd, fs: 11, tfs: 12 }),
  box(830, 82, 130, 52, 'Web 控制台', ['静态资源（MS-07）'], { fill: C.greenBg, stroke: C.greenBd, fs: 11, tfs: 12 }),
  box(520, 160, 195, 68, 'agentd × N（:7443 mTLS）', ['接入层·管道·治理·worker', '控制面仅回环 :7444'], { fill: C.white, stroke: C.blueBd, fs: 11, tfs: 12.5 }),
  box(730, 160, 195, 68, 'Temporal 集群（自建）', ['frontend / history / matching', 'namespace agent-os-prod'], { fill: C.purpleBg, stroke: C.purpleBd, fs: 11, tfs: 12.5 }),
  box(520, 255, 195, 72, 'PostgreSQL + Redis + 对象存储', ['主状态 TBL-P-* · 运行时注册', 'skill/资产按 digest 寻址'], { fill: C.white, stroke: C.purpleBd, fs: 11, tfs: 12 }),
  box(730, 255, 195, 72, 'touchpointd（每系统）+ MCP', ['mTLS 出站 · 凭据保险库注入', '本地游标/幂等/历史版本'], { fill: C.amberBg, stroke: C.amberBd, fs: 11, tfs: 12 }),
  arrow(650, 108, 673, 108, { color: C.blue, marker: 'arrBlue' }),
  arrow(830, 108, 807, 108, { color: C.green, marker: 'arrGreen' }),
  arrow(585, 134, 600, 158, { color: C.blue, marker: 'arrBlue' }),
  arrow(715, 192, 728, 192, { color: C.purple, marker: 'arr' }),
  arrow(617, 228, 617, 253, { color: C.line, marker: 'arr' }),
  label(860, 342, 'touchpointd ↔ agentd：mTLS 双向流', { fs: 10.5 }),
  label(500, 366, '默认端口（DEC-21）：南向 7443 · 北向 8443 · 控制面 127.0.0.1:7444 · Temporal 7233/UI 8233；开发/演示使用随机空闲端口', { fs: 11.5 }),
], 1000, 390, '图 6 · 部署形态（左：单机；右：生产目标形态）');

svgMap.roadmap = figure([
  label(500, 22, '路线图依赖顺序：先不依赖用户事实的工程地基与第二刀，决策门通过后才接真实系统', { fs: 14.5, weight: 700, fill: C.ink }),
  box(20, 55, 150, 58, 'MS-00', ['规范先行', 'commentlint 工具'], { fill: C.greenBg, stroke: C.greenBd, fs: 11, tfs: 13 }),
  box(20, 130, 150, 58, 'MS-01', ['存量注释清理', '生成代码策略'], { fill: C.greenBg, stroke: C.greenBd, fs: 11, tfs: 13 }),
  box(20, 222, 150, 56, 'MS-04', ['跨平台 · race', '重启 E2E'], { fill: C.blueBg, stroke: C.blueBd, fs: 11, tfs: 13 }),
  box(200, 68, 150, 64, 'MS-02', ['传输与运行时', '可靠性'], { fill: C.blueBg, stroke: C.blueBd, fs: 11, tfs: 13 }),
  box(200, 150, 150, 58, 'MS-03', ['生命周期·预算', '配额·补偿'], { fill: C.blueBg, stroke: C.blueBd, fs: 11, tfs: 13 }),
  box(380, 68, 150, 64, 'MS-05', ['mTLS · IdP', '强身份 · RBAC'], { fill: C.purpleBg, stroke: C.purpleBd, fs: 11, tfs: 13 }),
  box(380, 150, 170, 56, 'MS-06', ['第二刀 A 北向接入', '协议 + 适配层'], { fill: C.greenBg, stroke: C.greenBd, fs: 11, tfs: 13 }),
  box(380, 226, 170, 56, 'MS-07', ['第二刀 B Web 控制台', '+ 手动接管'], { fill: C.greenBg, stroke: C.greenBd, fs: 11, tfs: 13 }),
  box(580, 55, 160, 58, 'MS-08', ['第二刀 态势最小', '模型 + 记忆'], { fill: C.greenBg, stroke: C.greenBd, fs: 11, tfs: 13 }),
  box(580, 134, 160, 58, 'MS-09', ['第二刀 评测/OTel', '+ anspire（B 门）'], { fill: C.greenBg, stroke: C.greenBd, fs: 11, tfs: 13 }),
  box(580, 213, 160, 58, 'MS-10', ['生产基础设施', 'PG/Redis/Temporal'], { fill: C.blueBg, stroke: C.blueBd, fs: 11, tfs: 13 }),
  box(790, 55, 190, 78, 'MS-11 决策门（用户）', ['PEND-02 首个舱段选型', '选型标准 + 用户提供材料', '未通过不得开工 MS-12'], { fill: C.redBg, stroke: C.redBd, fs: 11.5, tfs: 12.5 }),
  box(790, 195, 190, 68, 'MS-12 首个真实舱段', ['2–4 系统 · 事件闭环', '演练 · 实测回填'], { fill: C.amberBg, stroke: C.amberBd, fs: 11.5, tfs: 12.5 }),
  box(790, 292, 190, 56, 'MS-13（条件触发）', ['MCP 绑定评估/切换', 'DEC-03 满足后'], { fill: C.slateBg, stroke: C.line, fs: 11, tfs: 12.5, dash: true }),
  arrow(95, 113, 95, 128, { color: C.line, marker: 'arr' }),
  arrow(170, 158, 198, 108, { color: C.line, marker: 'arr' }),
  arrow(170, 165, 198, 178, { color: C.line, marker: 'arr' }),
  arrow(215, 132, 150, 220, { color: C.line, marker: 'arr' }),
  arrow(350, 98, 378, 98, { color: C.line, marker: 'arr' }),
  arrow(320, 132, 410, 148, { color: C.line, marker: 'arr' }),
  `<path d="M275 66 V42 H660 V53" fill="none" stroke="${C.green}" stroke-width="1.6" stroke-dasharray="5 4" marker-end="url(#arrGreen)"/>`,
  arrow(430, 132, 430, 148, { color: C.line, marker: 'arr' }),
  arrow(465, 206, 465, 224, { color: C.line, marker: 'arr' }),
  arrow(550, 178, 578, 164, { color: C.green, marker: 'arrGreen', dash: true }),
  arrow(740, 232, 788, 226, { color: C.line, marker: 'arr' }),
  arrow(885, 133, 885, 193, { color: C.red, marker: 'arrRed', w: 2 }),
  arrow(885, 263, 885, 290, { color: C.line, marker: 'arr', dash: true }),
  label(500, 374, 'PEND-01（anspire 能力清单）→ MS-09 B 部分；PEND-02（首个舱段）→ MS-11 决策门 → MS-12；其余原待定项已按设计理念决定（SD §10），待用户次日复核', { fs: 11.2 }),
], 1000, 392, '图 7 · 路线图里程碑依赖（绿色=第二刀相关；红色=用户决策门；虚线=条件/并行）');

const PAGES = [
  { key: 'design', file: 'system-design.html', md: 'system-design.md', brand: '天枢 · Dubhe 系统设计', sub: 'v1.0 · 实现级 · 给 Agent 的施工图', title: '天枢 · Dubhe 系统设计（实现级）', navLabel: '系统设计' },
  { key: 'standards', file: 'development-standards.html', md: 'development-standards.md', brand: '天枢 · Dubhe 开发规范', sub: 'v1.0 · 硬约束：代码零注释', title: '天枢 · Dubhe 开发规范', navLabel: '开发规范' },
  { key: 'roadmap', file: 'roadmap.html', md: 'roadmap.md', brand: '天枢 · Dubhe 开发路线图', sub: 'v1.0 · 从已验证 v0.1 出发', title: '天枢 · Dubhe 开发路线图', navLabel: '路线图' },
  { key: 'ms11', file: 'ms11-decision-gate.html', md: 'ms11-decision-gate.md', brand: '天枢 · Dubhe MS-11 决策门', sub: '首个舱段选型材料包 · 待用户输入（PEND-02）', title: '天枢 · Dubhe MS-11 决策门：首个舱段选型材料包', navLabel: 'MS-11 决策门' },
  { key: 'ms13', file: 'ms13-mcp-binding-eval.html', md: 'ms13-mcp-binding-eval.md', brand: '天枢 · Dubhe MS-13 评估', sub: 'MCP 绑定评估与切换 · 维持现行（不切换）', title: '天枢 · Dubhe MS-13 条件项评估：MCP 绑定评估与切换材料包', navLabel: 'MS-13 评估' },
];

const CSS = `
:root{--bg:#f3f5f8;--panel:#fff;--ink:#1f2937;--ink-strong:#0f172a;--muted:#64748b;--line:#e2e8f0;--line-strong:#cfd8e3;--soft:#f8fafc;--accent:#1d4ed8;--accent-soft:#eff6ff;--th:#f1f5f9;--code-bg:#0f172a;--code-ink:#e2e8f0;--inline-bg:#eef2f7}
*{box-sizing:border-box}
html{scroll-behavior:smooth;scroll-padding-top:18px}
body{margin:0;background:var(--bg);color:var(--ink);font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Hiragino Sans GB","Microsoft YaHei","Noto Sans CJK SC","Source Han Sans SC",sans-serif;font-size:15.5px;line-height:1.78;-webkit-font-smoothing:antialiased}
a{color:var(--accent);text-decoration:none}
a:hover{text-decoration:underline}
.layout{display:grid;grid-template-columns:310px minmax(0,1fr);align-items:start;min-height:100vh}
.sidebar{position:sticky;top:0;height:100vh;overflow-y:auto;background:var(--panel);border-right:1px solid var(--line);padding:20px 12px 46px}
.sidebar::-webkit-scrollbar{width:8px}
.sidebar::-webkit-scrollbar-thumb{background:#dbe2ea;border-radius:8px}
.side-brand{padding:0 10px 12px;border-bottom:1px solid #eef2f7;margin-bottom:10px}
.brand-title{display:block;font-size:15px;font-weight:700;color:var(--ink-strong);line-height:1.45}
.brand-title:hover{text-decoration:none;color:var(--accent)}
.brand-sub{font-size:12px;color:var(--muted);margin-top:4px}
.pagenav{display:flex;gap:6px;padding:0 8px 10px;flex-wrap:wrap}
.pagenav a{font-size:12.5px;padding:4px 10px;border:1px solid #dbe2ea;border-radius:999px;color:#475569;background:#fff}
.pagenav a.active{background:#0f172a;color:#fff;border-color:#0f172a}
.pagenav a:hover{text-decoration:none;border-color:#94a3b8}
.toc{font-size:12.8px}
.toc ul{list-style:none;margin:0;padding:0}
.toc li{margin:0}
.toc a{display:block;padding:4px 9px;color:#475569;border-left:2px solid transparent;border-radius:5px;line-height:1.5;word-break:break-word}
.toc a:hover{background:#f1f5f9;color:var(--ink-strong);text-decoration:none}
.toc .toc-h2 > a{font-weight:650;color:var(--ink-strong);font-size:13.1px;margin-top:6px}
.toc .toc-h3 > a{padding-left:16px;font-size:12.4px}
.toc a.active{background:var(--accent-soft);color:var(--accent);border-left-color:#2563eb;font-weight:600}
.content-col{padding:24px 34px 80px;min-width:0}
.topbar{max-width:1040px;margin:0 auto 14px;display:flex;flex-wrap:wrap;align-items:center;gap:8px;font-size:12.5px;color:#475569;line-height:1.6}
.chip{background:#fff;border:1px solid #dbe2ea;border-radius:999px;padding:3px 10px;white-space:nowrap}
.chip.primary{background:#0f172a;color:#fff;border-color:#0f172a}
.quick{margin-left:auto;color:var(--muted)}
.page{max-width:1040px;margin:0 auto;background:var(--panel);border:1px solid var(--line);border-radius:14px;box-shadow:0 10px 32px rgba(15,23,42,.06);padding:44px 58px 56px}
article{min-width:0}
h1,h2,h3,h4{color:var(--ink-strong);line-height:1.42;font-weight:700}
h1{font-size:29px;margin:0 0 16px;letter-spacing:.2px;padding-bottom:16px;border-bottom:1px solid var(--line)}
h2{position:relative;font-size:22px;margin:40px 0 14px;padding-top:18px;border-top:2px solid var(--line);scroll-margin-top:14px}
h3{position:relative;font-size:18px;margin:26px 0 10px;scroll-margin-top:14px}
h4{position:relative;font-size:15.6px;margin:20px 0 8px;color:#172554;scroll-margin-top:14px}
h2:first-of-type{margin-top:24px}
.anchor{position:absolute;left:-1.05em;top:0;color:#94a3b8;font-weight:400;opacity:0;transition:opacity .15s;text-decoration:none}
h2:hover .anchor,h3:hover .anchor,h4:hover .anchor{opacity:1}
.anchor:hover{text-decoration:none;color:var(--accent)}
p{margin:9px 0}
strong{color:var(--ink-strong);font-weight:680}
article ul,article ol{margin:8px 0 12px;padding-left:1.55em}
article li{margin:5px 0}
article li>ul,article li>ol{margin:4px 0 6px}
article ul{list-style:disc}
article ul ul{list-style:circle}
article hr{border:0;border-top:1px solid var(--line);margin:32px 0}
article blockquote{margin:14px 0 18px;padding:12px 18px;background:var(--soft);border-left:4px solid #64748b;border-radius:0 8px 8px 0;color:#334155}
article blockquote p{margin:3px 0;font-size:14px;line-height:1.7}
article blockquote:first-of-type{background:#f1f5f9;border-left-color:#334155}
code{font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,"Liberation Mono","Courier New",monospace;font-size:.88em;background:var(--inline-bg);color:#0f172a;padding:1px 5px;border-radius:4px;border:1px solid #e2e8f0;word-break:break-word}
pre{margin:14px 0 18px;padding:15px 18px;background:var(--code-bg);color:var(--code-ink);border-radius:9px;overflow-x:auto;line-height:1.58;font-size:13px}
pre code{background:transparent;border:none;color:inherit;padding:0;font-size:13px;white-space:pre}
.table-wrap{margin:12px 0 18px;overflow-x:auto;border:1px solid var(--line-strong);border-radius:9px;background:#fff}
table{border-collapse:collapse;width:100%;margin:0;font-size:13.2px;line-height:1.62}
thead th{background:var(--th);color:var(--ink-strong);font-weight:700;text-align:left;padding:9px 11px;border-bottom:2px solid var(--line-strong);border-right:1px solid var(--line);vertical-align:top}
thead th:last-child{border-right:none}
tbody td{padding:8px 11px;border-top:1px solid var(--line);border-right:1px solid var(--line);vertical-align:top;word-break:break-word}
tbody td:last-child{border-right:none}
tbody tr:nth-child(even){background:#fafcfe}
tbody tr:hover{background:#f5f9ff}
tbody td:first-child{color:var(--ink-strong)}
.diagram{margin:16px 0 20px;padding:12px;border:1px solid var(--line);border-radius:12px;background:linear-gradient(180deg,#fbfdff,#f8fafc)}
.svg-wrap{overflow-x:auto}
.diagram svg{display:block;width:100%;min-width:760px;height:auto;font-family:inherit}
.diagram figcaption{font-size:12.5px;color:var(--muted);text-align:center;margin-top:8px}
.footer-note{max-width:1040px;margin:16px auto 0;text-align:center;color:#7b8a9c;font-size:12px;line-height:1.7}
.back-top{position:fixed;right:22px;bottom:22px;border:1px solid #cbd5e1;background:#0f172a;color:#fff;font-size:12.5px;padding:8px 12px;border-radius:999px;cursor:pointer;opacity:0;pointer-events:none;transition:opacity .2s;box-shadow:0 6px 18px rgba(15,23,42,.22)}
.back-top.show{opacity:.92;pointer-events:auto}
.back-top:hover{opacity:1}
@media (max-width:1080px){
  .layout{display:block}
  .sidebar{position:static;height:auto;max-height:380px;border-right:none;border-bottom:1px solid var(--line);padding:16px 14px 18px}
  .content-col{padding:18px 12px 64px}
  .page{padding:26px 18px 36px;border-radius:10px}
  .topbar{padding:0 4px}
  .quick{margin-left:0;width:100%}
  h1{font-size:24px}
  h2{font-size:20px}
  h3{font-size:16.8px}
  .anchor{display:none}
  table{font-size:12.6px}
  thead th,tbody td{padding:7px 8px}
}
@media print{
  @page{margin:14mm 12mm}
  body{background:#fff;font-size:10.5pt;line-height:1.62;color:#000}
  .layout{display:block}
  .sidebar,.topbar,.back-top,.footer-note{display:none!important}
  .content-col{padding:0}
  .page{max-width:none;border:none;border-radius:0;box-shadow:none;padding:0;margin:0}
  h1{font-size:20pt;border-bottom:1pt solid #999;padding-bottom:8pt}
  h2{font-size:15pt;margin:20pt 0 8pt;padding-top:10pt;border-top:1pt solid #bbb}
  h3{font-size:12.5pt;margin:14pt 0 6pt}
  h4{font-size:11pt;margin:10pt 0 4pt}
  h2,h3,h4{break-after:avoid;page-break-after:avoid}
  .anchor{display:none!important}
  a{color:#000;text-decoration:none}
  code{background:#f2f2f2;border:.5pt solid #ccc}
  pre{background:#f5f5f5;color:#000;border:.5pt solid #ccc;white-space:pre-wrap;word-break:break-word}
  pre code{color:#000}
  .table-wrap{overflow:visible;border:.75pt solid #666;border-radius:0}
  table{font-size:8.8pt;line-height:1.45}
  thead{display:table-header-group}
  thead th{background:#eee!important;border-bottom:1pt solid #666;padding:4pt 5pt;print-color-adjust:exact;-webkit-print-color-adjust:exact}
  tbody td{padding:3.5pt 5pt;border-top:.5pt solid #999}
  .diagram{break-inside:avoid;border:.5pt solid #999}
}
`;

const JS = `
(function(){
  var links = Array.prototype.slice.call(document.querySelectorAll('.toc a'));
  var map = {};
  links.forEach(function(a){ map[a.getAttribute('href').slice(1)] = a; });
  var heads = Array.prototype.slice.call(document.querySelectorAll('h2[id],h3[id]'));
  function setActive(id){
    links.forEach(function(a){ a.classList.remove('active'); });
    if (map[id]) map[id].classList.add('active');
  }
  if ('IntersectionObserver' in window) {
    var obs = new IntersectionObserver(function(entries){
      var vis = entries.filter(function(e){ return e.isIntersecting; });
      if (vis.length) setActive(vis[0].target.id);
    }, { rootMargin: '-10% 0px -75% 0px', threshold: 0 });
    heads.forEach(function(h){ obs.observe(h); });
    if (heads.length) setActive(heads[0].id);
  }
  var btn = document.querySelector('.back-top');
  window.addEventListener('scroll', function(){
    if (window.scrollY > 600) btn.classList.add('show'); else btn.classList.remove('show');
  });
  btn.addEventListener('click', function(){ window.scrollTo({ top: 0, behavior: 'smooth' }); });
})();
`;

function buildPage(page) {
  const md = fs.readFileSync(path.join(OUT, page.md), 'utf8');
  const { blocks, toc } = parse(md);
  const body = renderBlocks(blocks);
  const tocHtml = toc.map((t) => `<li class="toc-${'h' + t.level}"><a href="#${t.id}">${inline(t.text)}</a></li>`).join('\n');
  const nav = PAGES.map((p) => `<a href="${p.file}" class="${p.key === page.key ? 'active' : ''}">${p.navLabel}</a>`).join('');
  const html = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="color-scheme" content="light">
<title>${esc(page.title)}</title>
<style>${CSS}</style>
</head>
<body>
<div class="layout">
<aside class="sidebar">
  <div class="side-brand">
    <a class="brand-title" href="${page.file}">${esc(page.brand)}</a>
    <div class="brand-sub">${esc(page.sub)}</div>
  </div>
  <nav class="pagenav">${nav}</nav>
  <nav class="toc" aria-label="目录"><ul>
${tocHtml}
  </ul></nav>
</aside>
<div class="content-col">
  <div class="topbar">
    <span class="chip primary">离线阅读版</span>
    <span class="chip">自包含 · 无外网资源</span>
    <span class="chip">配套：系统设计 / 开发规范 / 路线图 / MS-11 决策门 / MS-13 评估</span>
    <span class="quick"><a href="#top">返回顶部 ↑</a></span>
  </div>
  <div class="page" id="top">
  <article>
${body}
  </article>
  </div>
  <div class="footer-note">天枢 · Dubhe · docs/design/${esc(page.file)} · 由 docs/design/${esc(page.md)} 生成（文本一致；图为内联 SVG）</div>
</div>
</div>
<button class="back-top" type="button" aria-label="返回顶部">↑ 顶部</button>
<script>${JS}</script>
</body>
</html>
`;
  fs.writeFileSync(path.join(OUT, page.file), html, 'utf8');
  return { file: page.file, bytes: Buffer.byteLength(html, 'utf8'), toc: toc.length };
}

for (const p of PAGES) {
  const r = buildPage(p);
  console.log(r.file, r.bytes, 'bytes', 'toc=' + r.toc);
}
buildOnboarding();
