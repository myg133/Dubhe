import { state } from "../state/store.js";

let unauthorizedHandler = null;

export function setUnauthorizedHandler(fn) {
  unauthorizedHandler = fn;
}

export class ApiError extends Error {
  constructor(status, data) {
    super((data && data.message) || ("HTTP " + status));
    this.status = status;
    this.data = data || {};
    this.code = (data && data.code) || "";
  }
}

export async function api(path, options) {
  const opts = options || {};
  const headers = Object.assign({ Authorization: "Bearer " + state.token, "X-Client-Id": "console-web" }, opts.headers || {});
  let body;
  if (opts.body !== undefined) {
    headers["Content-Type"] = "application/json";
    body = JSON.stringify(opts.body);
  }
  const controller = typeof AbortController !== "undefined" ? new AbortController() : null;
  const timer = controller ? window.setTimeout(() => controller.abort(), 12000) : null;
  let resp;
  try {
    resp = await fetch(state.base + path, { method: opts.method || "GET", headers, body, cache: "no-store", signal: controller ? controller.signal : undefined });
  } catch (err) {
    const aborted = Boolean(controller && controller.signal.aborted);
    throw new ApiError(0, { code: aborted ? "TIMEOUT" : "NETWORK_ERROR", message: aborted ? "请求超时（12s）" : "网络请求失败：" + (err && err.message ? err.message : String(err)) });
  } finally {
    if (timer) window.clearTimeout(timer);
  }
  const text = await resp.text();
  let data = null;
  if (text) {
    try { data = JSON.parse(text); } catch (err) { data = { raw: text }; }
  }
  if (resp.status === 401) {
    if (unauthorizedHandler) unauthorizedHandler("HTTP 401");
    throw new ApiError(401, data || {});
  }
  if (!resp.ok) throw new ApiError(resp.status, data || {});
  return data;
}
