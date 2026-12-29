import { chip, healthBadge, memoryStatusBadge, statusBadge } from "../../components/Badges.js";
import { card, emptyBox, fact, simpleTable } from "../../components/Primitives.js";
import { entityTypeText, fmtClock, fmtWhen, humanText, shortText } from "../../lib/format.js";
import { e } from "../../lib/html.js";
import { bridgePeerStateText, bridgePeers, bridgeStateTone, peerSituationView } from "../../state/selectors.js";
import { eventHuman } from "../../state/feeds.js";
import { state } from "../../state/store.js";
import { moduleAudit } from "./ModulesView.js";

export function peerSituationCard() {
  const peers = bridgePeers().filter((p) => p && p.situation_summary);
  if (!peers.length) return null;
  const blocks = peers.map((p) => {
    const sv = peerSituationView(p);
    const core = p.core_id || p.peer_id || "—";
    const head = e("div", { class: "peer-sit-head" },
      e("div", { class: "row wrap" }, e("b", { class: "mono" }, core), chip(bridgePeerStateText(p), bridgeStateTone(p), "sm")),
      e("span", { class: "tiny muted" }, "上限 " + (p.max_sensitivity || "—") + " · 同步 " + (sv.generatedAtMs ? fmtClock(sv.generatedAtMs) : "—"))
    );
    if (sv.trimmed && !sv.counts) {
      return e("div", { class: "peer-sit", dataset: { peerCore: core, trimmed: "true" } }, head,
        e("div", { class: "peer-sit-trim" }, "超过当前身份敏感度上限（" + ((state.identity && state.identity.max_sensitivity) || "S0") + "），已裁剪"));
    }
    const c = sv.counts || {};
    const sysRows = (sv.systems || []).map((x) => [
      e("span", { class: "mono tiny" }, x.system_id || "—"),
      healthBadge(x.health || x.status || "—"),
      e("span", { class: "tiny" }, String(x.anomaly_count !== undefined ? x.anomaly_count : 0)),
      e("span", { class: "tiny mono" }, x.sensitivity || sv.maxSensitivity)
    ]);
    return e("div", { class: "peer-sit", dataset: { peerCore: core, trimmed: sv.trimmed ? "true" : "false" } }, head,
      e("div", { class: "peer-sit-metrics" },
        e("span", null, "系统 ", e("b", null, String(c.systems || 0))),
        e("span", null, "实体 ", e("b", null, String(c.entities || 0))),
        e("span", null, "异常 ", e("b", null, String(c.anomalies || 0))),
        e("span", null, "活跃异常 ", e("b", null, String(c.active_anomalies || 0))),
        e("span", null, "部门 ", e("b", null, (sv.depts || []).join("、") || "—"))
      ),
      sysRows.length ? simpleTable(["系统", "健康", "异常", "敏感度"], sysRows, "无系统", { compact: true }) : null,
      sv.trimmed && sv.hiddenSystems ? e("div", { class: "tiny muted mt6" }, "另有 " + sv.hiddenSystems + " 个系统超过当前身份敏感度上限，已裁剪") : null
    );
  });
  return card("对端星核 · 过桥态势", chip("只读 · 按敏感度裁剪", "outline", "sm"), e("div", { class: "peer-sit-list", id: "peer-situations" }, ...blocks));
}


export function renderSituationModule() {
  const d = state.situationDetail || {};
  const legacy = state.situation || {};
  const legacyRows = Object.entries(legacy).map(([k, v]) => {
    const rec = v || {};
    return [
      e("span", { class: "tiny" }, rec.source || "—"),
      e("span", { class: "mono tiny" }, rec.entity_id || k),
      rec.trimmed ? chip("已摘要化", "violet", "sm") : chip("完整", "ok", "sm"),
      e("span", { class: "tiny" }, rec.trimmed ? "仅元数据（敏感度 " + (rec.sensitivity || "—") + "）" : shortText(rec.last_event_type ? eventHuman({ event_type: rec.last_event_type }) : (rec.detail || rec), 64)),
      e("span", { class: "tiny mono nowrap" }, fmtWhen(rec.last_seen_ms))
    ];
  });
  const sitRows = (arr, fields) => (arr || []).map((x) => fields.map((f) => e("td", { class: "tiny" + (f.mono ? " mono" : "") }, f.get(x))));
  const renderList = (title, arr, fields, emptyText) => card(title, chip(String((arr || []).length), "outline", "sm"), (arr || []).length ? simpleTable(fields.map((f) => f.label), sitRows(arr, fields), emptyText, { compact: true }) : emptyBox(emptyText));
  const trimmedCount = d.trimmed_count || 0;
  const facts = [
    fact("修订", d.revision !== undefined ? d.revision : "—", "态势快照版本"),
    fact("系统", (d.systems || []).length, "可见系统"),
    fact("实体", (d.entities || []).length, "可见实体"),
    fact("异常", (d.anomalies || []).length, "未闭环异常"),
    fact("依赖边", (d.edges || []).length, "系统依赖"),
    fact("已裁剪", trimmedCount, "超敏感度摘要化")
  ];
  const fieldsSystems = [
    { label: "系统", mono: true, get: (x) => x.system_id || "—" },
    { label: "名称", get: (x) => x.name || "—" },
    { label: "负责部门", get: (x) => (x.owner_dept || x.owner || "—") },
    { label: "健康", get: (x) => healthBadge(x.health || x.status || "—") },
    { label: "数据陈旧", get: (x) => (x.stale ? chip("陈旧", "warn", "sm") : "—") }
  ];
  const fieldsEntities = [
    { label: "实体", mono: true, get: (x) => (x.entity_id || "—") },
    { label: "类型", get: (x) => entityTypeText(x.entity_type || "—") },
    { label: "所属系统", mono: true, get: (x) => x.system_id || "—" },
    { label: "状态", get: (x) => healthBadge(x.health || x.status || "—") },
    { label: "异常数", get: (x) => String(x.anomaly_count !== undefined ? x.anomaly_count : "—") }
  ];
  const fieldsAnomalies = [
    { label: "对象", mono: true, get: (x) => (x.entity_id || x.entity_type || x.anomaly_id || "—") },
    { label: "状态", get: (x) => statusBadge(x.status || "—") },
    { label: "摘要", get: (x) => shortText(x.summary || x.title || "—", 64) }
  ];
  const fieldsEdges = [
    { label: "起点", mono: true, get: (x) => x.from || x.from_ref || "—" },
    { label: "终点", mono: true, get: (x) => x.to || x.to_ref || "—" },
    { label: "类型", get: (x) => x.edge_type || x.type || "—" }
  ];
  const memRows = state.memories.map((mm) => {
    const kind = String(mm.kind || mm.memory_kind || "—");
    const kindLabel = { procedural: "程序", semantic: "语义", episodic: "情景" }[kind] || kind;
    return [
      e("span", { class: "tiny" }, kindLabel + (mm.category ? " · " + mm.category : "")),
      e("span", { class: "tiny break" }, shortText(humanText(mm.summary || mm.text || "—"), 84)),
      e("span", { class: "tiny mono" }, mm.scope || "—"),
      chip(mm.sensitivity || "—", "info", "sm"),
      memoryStatusBadge(mm.status || mm.admission || mm.state || "—"),
      e("span", { class: "tiny break" }, shortText(mm.source_ref || mm.ref || mm.memory_id || "—", 40))
    ];
  });
  return e("div", { class: "stack" },
    e("div", { class: "facts" }, ...facts),
    trimmedCount > 0 ? e("div", { class: "alert warn" }, "敏感度裁剪 · " + trimmedCount + " 条对象超过当前身份上限") : null,
    peerSituationCard(),
    e("div", { class: "grid-2" }, renderList("系统", d.systems, fieldsSystems, "暂无系统"), renderList("实体", d.entities, fieldsEntities, "暂无实体")),
    e("div", { class: "grid-2" }, renderList("异常", d.anomalies, fieldsAnomalies, "暂无异常"), renderList("依赖边", d.edges, fieldsEdges, "暂无依赖边")),
    card("态势对象", chip(String(legacyRows.length) + " 条", "outline", "sm"),
      legacyRows.length ? simpleTable(["来源", "对象", "状态", "详情", "最近更新"], legacyRows, "暂无态势映射", { compact: true }) : emptyBox("暂无态势对象")
    ),
    card("记忆（" + state.memories.length + "）", chip("候选不参与检索 · 不含原始文本", "outline", "sm"),
      memRows.length ? simpleTable(["类型", "摘要", "范围", "敏感度", "状态", "来源引用"], memRows, "暂无记忆", { compact: true }) : emptyBox("当前视图无记忆记录或已裁剪")
    ),
    moduleAudit(["situation", "memory"], 8)
  );
}

