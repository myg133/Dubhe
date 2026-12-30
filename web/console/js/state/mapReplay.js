import { api } from "../api/client.js";
import { applyLivePush } from "./feeds.js";
import { refreshNow } from "./refresh.js";
import { state } from "./store.js";
import { mapPathForEvent } from "../views/map/MapTopology.js";
import { enqueueMapPulse, resetMapPulses } from "../views/map/MapView.js";

const PAGE_LIMIT = 500;
const DEFAULT_LIMIT = 200;
const MAX_PAGES = 2;
const MAX_EVENTS = 1000;

let loadEpoch = 0;

function clearReplayTimer() {
  if (state.mapReplay.timer) {
    window.clearTimeout(state.mapReplay.timer);
    state.mapReplay.timer = null;
  }
}

function replayDelay() {
  const speed = Number(state.mapReplay.speed) || 1;
  return Math.max(40, Math.round(800 / speed));
}

function eventTs(ev) {
  return Number((ev && (ev.occurred_at_ms || ev.received_at_ms)) || 0);
}

function parseSeqInput(raw) {
  const text = String(raw === undefined || raw === null ? "" : raw).trim();
  if (!text) return 0;
  if (!/^\d+$/.test(text)) return -1;
  return Number(text);
}

function sortBySeq(list) {
  return (list || []).slice().sort((a, b) => Number(a.seq || 0) - Number(b.seq || 0));
}

async function fetchReplayEvents() {
  const from = parseSeqInput(state.mapReplay.fromSeq);
  const to = parseSeqInput(state.mapReplay.toSeq);
  if (from < 0 || to < 0) throw new Error("seq 需为非负整数");
  if (from > 0 && to > 0 && from > to) throw new Error("起始 seq 不能大于结束 seq");
  const out = [];
  const seen = new Set();
  let after = from > 1 ? from - 1 : 0;
  for (let page = 0; page < MAX_PAGES; page += 1) {
    const firstDefault = page === 0 && from === 0 && to === 0;
    const limit = firstDefault ? DEFAULT_LIMIT : PAGE_LIMIT;
    const query = "/hub/v1/events?limit=" + limit + (after > 0 ? "&after_seq=" + after : "");
    const data = await api(query);
    const latest = Number((data && data.latest_seq) || 0);
    const batch = sortBySeq((data && data.events) || []);
    if (!batch.length) break;
    for (const ev of batch) {
      const seq = Number(ev.seq || 0);
      if (seq <= 0) continue;
      if (from > 0 && seq < from) continue;
      if (to > 0 && seq > to) continue;
      if (seen.has(seq)) continue;
      seen.add(seq);
      out.push(ev);
    }
    const lastSeq = Number(batch[batch.length - 1].seq || 0);
    after = lastSeq;
    if (to > 0 && lastSeq >= to) break;
    if (latest > 0 && lastSeq >= latest) break;
    if (batch.length < limit) break;
    if (out.length >= MAX_EVENTS) break;
  }
  let events = sortBySeq(out);
  const span = Number(state.mapReplay.windowSpan) || 0;
  if (span > 0 && events.length) {
    let endTs = 0;
    for (const ev of events) endTs = Math.max(endTs, eventTs(ev));
    if (endTs > 0) events = events.filter((ev) => eventTs(ev) >= endTs - span * 1000);
  }
  if (events.length > MAX_EVENTS) events = events.slice(events.length - MAX_EVENTS);
  return { events, from, to };
}

function stepMapReplay() {
  if (!state.mapReplay.enabled || !state.mapReplay.playing) return;
  const events = state.mapReplay.events;
  if (state.mapReplay.cursor >= events.length) {
    state.mapReplay.playing = false;
    return;
  }
  const ev = events[state.mapReplay.cursor];
  state.mapReplay.cursor = state.mapReplay.cursor + 1;
  enqueueMapPulse(mapPathForEvent(ev), "replay");
  if (state.mapReplay.cursor >= events.length) {
    state.mapReplay.playing = false;
    return;
  }
  clearReplayTimer();
  state.mapReplay.timer = window.setTimeout(() => {
    state.mapReplay.timer = null;
    stepMapReplay();
  }, replayDelay());
}

function startReplayPlaying() {
  const total = state.mapReplay.events.length;
  if (!state.mapReplay.enabled || !total) return;
  if (state.mapReplay.cursor >= total) state.mapReplay.cursor = 0;
  state.mapReplay.playing = true;
  clearReplayTimer();
  stepMapReplay();
}

async function loadReplayRange(autoplay) {
  loadEpoch += 1;
  const epoch = loadEpoch;
  clearReplayTimer();
  state.mapReplay.playing = false;
  state.mapReplay.loading = true;
  state.mapReplay.error = "";
  try {
    const result = await fetchReplayEvents();
    if (epoch !== loadEpoch || !state.mapReplay.enabled) return;
    const events = result.events;
    state.mapReplay.events = events;
    state.mapReplay.cursor = 0;
    state.mapReplay.appliedFrom = events.length ? Number(events[0].seq || 0) : 0;
    state.mapReplay.appliedTo = events.length ? Number(events[events.length - 1].seq || 0) : 0;
    if (events.length) {
      state.mapReplay.fromSeq = String(state.mapReplay.appliedFrom);
      state.mapReplay.toSeq = String(state.mapReplay.appliedTo);
    }
    state.mapReplay.loading = false;
    if (events.length && autoplay) startReplayPlaying();
  } catch (err) {
    if (epoch !== loadEpoch || !state.mapReplay.enabled) return;
    state.mapReplay.loading = false;
    state.mapReplay.playing = false;
    state.mapReplay.events = [];
    state.mapReplay.cursor = 0;
    state.mapReplay.appliedFrom = 0;
    state.mapReplay.appliedTo = 0;
    state.mapReplay.error = "回放事件加载失败：" + (err && err.message ? err.message : String(err));
  }
}

export function openMapReplay() {
  if (state.mapReplay.enabled) return Promise.resolve();
  state.mapReplay.enabled = true;
  state.mapReplay.playing = false;
  state.mapReplay.speed = 1;
  state.mapReplay.loading = true;
  state.mapReplay.error = "";
  state.mapReplay.events = [];
  state.mapReplay.cursor = 0;
  state.mapReplay.fromSeq = "";
  state.mapReplay.toSeq = "";
  state.mapReplay.windowSpan = 0;
  state.mapReplay.appliedFrom = 0;
  state.mapReplay.appliedTo = 0;
  state.mapReplay.buffer = [];
  resetMapPulses();
  return loadReplayRange(true);
}

export function exitMapReplay() {
  const wasEnabled = Boolean(state.mapReplay.enabled);
  loadEpoch += 1;
  clearReplayTimer();
  state.mapReplay.enabled = false;
  state.mapReplay.playing = false;
  state.mapReplay.loading = false;
  state.mapReplay.error = "";
  state.mapReplay.events = [];
  state.mapReplay.cursor = 0;
  state.mapReplay.appliedFrom = 0;
  state.mapReplay.appliedTo = 0;
  state.mapReplay.fromSeq = "";
  state.mapReplay.toSeq = "";
  state.mapReplay.windowSpan = 0;
  state.mapReplay.speed = 1;
  const buffered = state.mapReplay.buffer.slice();
  state.mapReplay.buffer = [];
  resetMapPulses();
  if (buffered.length) {
    for (const item of buffered) applyLivePush(item);
  }
  if (wasEnabled && state.token) refreshNow();
}

export function toggleMapReplayPlay() {
  if (!state.mapReplay.enabled) return;
  if (state.mapReplay.playing) {
    state.mapReplay.playing = false;
    clearReplayTimer();
    return;
  }
  const total = state.mapReplay.events.length;
  if (!total || state.mapReplay.loading) return;
  if (state.mapReplay.cursor >= total) state.mapReplay.cursor = 0;
  state.mapReplay.playing = true;
  clearReplayTimer();
  stepMapReplay();
}

export function setMapReplaySpeed(speed) {
  const value = Number(speed);
  const picked = value === 4 || value === 16 ? value : 1;
  state.mapReplay.speed = picked;
  if (state.mapReplay.enabled && state.mapReplay.playing) {
    clearReplayTimer();
    state.mapReplay.timer = window.setTimeout(() => {
      state.mapReplay.timer = null;
      stepMapReplay();
    }, replayDelay());
  }
}

export function seekMapReplay(value) {
  if (!state.mapReplay.enabled) return;
  const total = state.mapReplay.events.length;
  const next = Math.max(0, Math.min(total, Math.floor(Number(value) || 0)));
  state.mapReplay.cursor = next;
  clearReplayTimer();
  resetMapPulses();
  if (next > 0) enqueueMapPulse(mapPathForEvent(state.mapReplay.events[next - 1]), "replay");
  if (state.mapReplay.playing) {
    if (next >= total) {
      state.mapReplay.playing = false;
      return;
    }
    state.mapReplay.timer = window.setTimeout(() => {
      state.mapReplay.timer = null;
      stepMapReplay();
    }, replayDelay());
  }
}

export function applyMapReplayRange() {
  if (!state.mapReplay.enabled) return Promise.resolve();
  return loadReplayRange(true);
}

export function setMapReplayWindowSpan(value) {
  const span = Number(value) || 0;
  state.mapReplay.windowSpan = span >= 0 ? span : 0;
  if (state.mapReplay.enabled) loadReplayRange(true);
}
