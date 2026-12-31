import { useEffect, useReducer } from "../lib/html.js";

const rawState = {
  base: "",
  token: "",
  ws: null,
  wsAttempt: 0,
  wsReconnectTimer: null,
  wsConnected: false,
  wsKind: "",
  wsText: "未连接",
  sessionId: "",
  identity: null,
  permissions: {},
  capabilities: null,
  degradations: [],
  subscriptionId: "",
  route: { view: "map", param: "" },
  routeEpoch: 0,
  pendingEstopOpen: false,
  sessionRestoring: false,
  autoRefresh: true,
  pollTimer: null,
  tickTimer: null,
  refreshSoonTimer: null,
  refreshing: false,
  pendingRefresh: false,
  loaded: false,
  loadErrors: [],
  events: [],
  latestSeq: 0,
  pipeline: {},
  tasks: [],
  approvals: [],
  unknown: [],
  audit: { records: [], chain: null },
  receipts: [],
  situation: {},
  situationDetail: null,
  memories: [],
  estop: [],
  takeovers: [],
  registry: { touchpoints: [], touchpoint_access: null },
  wsFeed: [],
  wsFeedSeq: 0,
  wsPushCount: 0,
  wsLastPushAt: 0,
  selectedReceiptId: "",
  receiptScroll: 0,
  auditFocus: "",
  auditScroll: 0,
  auditFilter: { event_type: "", task_id: "", keyword: "" },
  auditCorrelationInput: "",
  auditAppliedCorrelation: "",
  timelineStage: "",
  todoNotice: null,
  comments: {},
  conflicts: {},
  busy: {},
  bgReason: {},
  bgReveal: {},
  bgError: {},
  unknownResolution: {},
  unknownReason: {},
  unknownError: {},
  readonlyResult: {},
  readonlyError: {},
  takeoverReason: {},
  takeoverError: {},
  cancelReason: {},
  cancelError: {},
  tpTakeoverReason: {},
  tpError: {},
  estopForm: { scope: "global", target: "", reason: "", ack: false, phrase: "", error: "" },
  bridgeAdmin: { enabled: false, identity: null, peers: [], invitations: [], requests: [], joins: [], can_ops: false, can_approve: false, federation: { enabled: false, default_mode: "legacy" } },
  bridgeGrants: { items: [], loaded: false, error: "" },
  bridgeUi: {
    error: "", busy: false, inviteAck: false, inviteResult: null,
    tab: "peers", peerId: "",
    join: { endpoint: "", code: "", depts: "it-ops", sens: "S1", note: "", confirm: false },
    manual: { peerId: "", coreId: "", endpoint: "", pubkey: "", depts: "it-ops", sens: "S1", note: "", enabled: true, confirm: false, fp: "" },
    edit: { peerId: "", depts: "", sens: "S1", note: "", enabled: true, confirm: false },
    toggle: { peerId: "", enabled: true, confirm: false },
    del: { peerId: "", typed: "" },
    quarantine: { peerId: "", mode: "quarantine", reason: "", confirm: false },
    joinReason: {}, joinError: {}, joinBusy: {},
    create: { peerId: "", direction: "outbound_expose", domain: "", skill: "", version: "=1.0.0", sens: "S1", reqDepts: "it-ops", localDept: "it-ops", manifestDigest: "", days: "", confirm: false },
    decide: { peerId: "", grantId: "", action: "approve", comment: "", confirm: false },
    grantState: { peerId: "", grantId: "", action: "suspend", reason: "", confirm: false },
    importConfirm: { peerId: "", confirm: false },
    grantError: "", grantBusy: false,
    batchCreate: { peerId: "", direction: "outbound_expose", rows: [{ domain: "", skill: "", version: "=1.0.0", sens: "S1" }], localDept: "it-ops", reqDepts: "it-ops", days: "", confirm: false },
    batchSelect: {},
    batchDecision: { action: "approve", items: [], comment: "", confirm: false },
    manifestPull: { peerId: "", skill: "", version: "", summary: null, error: "", busy: false },
    cardRenew: { peerId: "", confirm: false },
    cardRefresh: { peerId: "", confirm: false },
    keyRotate: { reason: "", confirm: false },
    keyRotateDecide: { rotationId: "", action: "approve", comment: "", confirm: false },
  },
  topology: { sessions: [], total: 0, available: true },
  mapView: { zoom: 1, panX: 0, panY: 0 },
  mapPulse: { queue: [], active: null, timer: null, lastStart: 0, lastLiveAt: 0, seenSeq: 0, seenInit: false },
  mapReplay: {
    enabled: false, playing: false, speed: 1, loading: false, error: "",
    events: [], fromSeq: "", toSeq: "", windowSpan: 0, appliedFrom: 0, appliedTo: 0,
    cursor: 0, timer: null, buffer: [],
  },
  modal: null,
  lastActionMessage: "",
  ui: { globalAlert: null, loginError: "", toast: null },
  flashNodes: {},
  loginBase: typeof location !== "undefined" && (location.protocol === "http:" || location.protocol === "https:") ? location.origin : "",
  loginBaseLocked: typeof location !== "undefined" && (location.protocol === "http:" || location.protocol === "https:"),
  loginToken: "",
};

const proxyCache = new WeakMap();
const listeners = new Set();
let scheduled = false;

function wrappable(value) {
  if (!value || typeof value !== "object") return false;
  if (typeof Node !== "undefined" && value instanceof Node) return false;
  if (typeof WebSocket !== "undefined" && value instanceof WebSocket) return false;
  if (Array.isArray(value)) return true;
  const proto = Object.getPrototypeOf(value);
  return proto === Object.prototype || proto === null;
}

function scheduleNotify() {
  if (scheduled) return;
  scheduled = true;
  Promise.resolve().then(() => {
    scheduled = false;
    for (const fn of Array.from(listeners)) {
      try { fn(); } catch (err) { void err; }
    }
  });
}

function wrap(target) {
  if (!wrappable(target)) return target;
  const cached = proxyCache.get(target);
  if (cached) return cached;
  const proxy = new Proxy(target, {
    get(obj, key, receiver) {
      const value = Reflect.get(obj, key, receiver);
      if (typeof value === "function" && Array.isArray(obj)) return value;
      return wrappable(value) ? wrap(value) : value;
    },
    set(obj, key, value, receiver) {
      const prev = obj[key];
      const ok = Reflect.set(obj, key, value, receiver);
      if (prev !== value) scheduleNotify();
      return ok;
    },
    deleteProperty(obj, key) {
      const had = Object.prototype.hasOwnProperty.call(obj, key);
      const ok = Reflect.deleteProperty(obj, key);
      if (had) scheduleNotify();
      return ok;
    },
  });
  proxyCache.set(target, proxy);
  return proxy;
}

export const state = wrap(rawState);

export function subscribe(fn) {
  listeners.add(fn);
  return () => listeners.delete(fn);
}

export function useStore() {
  const [, force] = useReducer((x) => x + 1, 0);
  useEffect(() => {
    const off = subscribe(() => force());
    force();
    return off;
  }, []);
  return state;
}

export function notifyStore() {
  scheduleNotify();
}

export function resetDataState() {
  state.topology = { sessions: [], total: 0, available: true };
  state.mapView = { zoom: 1, panX: 0, panY: 0 };
  state.mapPulse = { queue: [], active: null, timer: null, lastStart: 0, lastLiveAt: 0, seenSeq: 0, seenInit: false };
  if (typeof window !== "undefined" && state.mapReplay && state.mapReplay.timer) window.clearTimeout(state.mapReplay.timer);
  state.mapReplay = {
    enabled: false, playing: false, speed: 1, loading: false, error: "",
    events: [], fromSeq: "", toSeq: "", windowSpan: 0, appliedFrom: 0, appliedTo: 0,
    cursor: 0, timer: null, buffer: [],
  };
  state.sessionRestoring = false;
  state.events = [];
  state.latestSeq = 0;
  state.pipeline = {};
  state.tasks = [];
  state.approvals = [];
  state.unknown = [];
  state.audit = { records: [], chain: null };
  state.receipts = [];
  state.situation = {};
  state.situationDetail = null;
  state.memories = [];
  state.estop = [];
  state.takeovers = [];
  state.registry = { touchpoints: [], touchpoint_access: null };
  state.wsFeed = [];
  state.wsFeedSeq = 0;
  state.wsPushCount = 0;
  state.wsLastPushAt = 0;
  state.selectedReceiptId = "";
  state.receiptScroll = 0;
  state.auditFocus = "";
  state.auditScroll = 0;
  state.auditFilter = { event_type: "", task_id: "", keyword: "" };
  state.auditCorrelationInput = "";
  state.auditAppliedCorrelation = "";
  state.timelineStage = "";
  state.todoNotice = null;
  state.comments = {};
  state.conflicts = {};
  state.busy = {};
  state.bgReason = {};
  state.bgReveal = {};
  state.bgError = {};
  state.unknownResolution = {};
  state.unknownReason = {};
  state.unknownError = {};
  state.readonlyResult = {};
  state.readonlyError = {};
  state.takeoverReason = {};
  state.takeoverError = {};
  state.cancelReason = {};
  state.cancelError = {};
  state.tpTakeoverReason = {};
  state.tpError = {};
  state.estopForm = { scope: "global", target: "", reason: "", ack: false, phrase: "", error: "" };
  state.bridgeAdmin = { enabled: false, identity: null, peers: [], invitations: [], requests: [], joins: [], can_ops: false, can_approve: false, federation: { enabled: false, default_mode: "legacy" } };
  state.bridgeGrants = { items: [], loaded: false, error: "" };
  state.bridgeUi = {
    error: "", busy: false, inviteAck: false, inviteResult: null,
    tab: "peers", peerId: "",
    join: { endpoint: "", code: "", depts: "it-ops", sens: "S1", note: "", confirm: false },
    manual: { peerId: "", coreId: "", endpoint: "", pubkey: "", depts: "it-ops", sens: "S1", note: "", enabled: true, confirm: false, fp: "" },
    edit: { peerId: "", depts: "", sens: "S1", note: "", enabled: true, confirm: false },
    toggle: { peerId: "", enabled: true, confirm: false },
    del: { peerId: "", typed: "" },
    quarantine: { peerId: "", mode: "quarantine", reason: "", confirm: false },
    joinReason: {}, joinError: {}, joinBusy: {},
    create: { peerId: "", direction: "outbound_expose", domain: "", skill: "", version: "=1.0.0", sens: "S1", reqDepts: "it-ops", localDept: "it-ops", manifestDigest: "", days: "", confirm: false },
    decide: { peerId: "", grantId: "", action: "approve", comment: "", confirm: false },
    grantState: { peerId: "", grantId: "", action: "suspend", reason: "", confirm: false },
    importConfirm: { peerId: "", confirm: false },
    grantError: "", grantBusy: false,
    batchCreate: { peerId: "", direction: "outbound_expose", rows: [{ domain: "", skill: "", version: "=1.0.0", sens: "S1" }], localDept: "it-ops", reqDepts: "it-ops", days: "", confirm: false },
    batchSelect: {},
    batchDecision: { action: "approve", items: [], comment: "", confirm: false },
    manifestPull: { peerId: "", skill: "", version: "", summary: null, error: "", busy: false },
    cardRenew: { peerId: "", confirm: false },
    cardRefresh: { peerId: "", confirm: false },
    keyRotate: { reason: "", confirm: false },
    keyRotateDecide: { rotationId: "", action: "approve", comment: "", confirm: false },
  };
  state.modal = null;
  state.lastActionMessage = "";
  state.loaded = false;
  state.loadErrors = [];
  state.refreshing = false;
  state.pendingRefresh = false;
  state.flashNodes = {};
}
