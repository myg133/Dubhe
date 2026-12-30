import { render } from "./vendor/preact.module.js";
import { updateWsStatus } from "./js/api/connection.js";
import { html } from "./js/lib/html.js";
import { applyRoute, parseHash } from "./js/state/router.js";
import { initSessionHandlers, restoreSession } from "./js/state/session.js";
import { state } from "./js/state/store.js";
import { App } from "./js/views/App.js";

initSessionHandlers();
const parsed = parseHash();
state.route = { view: parsed.view, param: parsed.param };
if (!location.hash && (location.protocol === "http:" || location.protocol === "https:")) {
  try { history.replaceState(null, "", location.pathname + location.search + "#/map"); } catch (err) { void err; }
}
updateWsStatus("", "未连接");
restoreSession();
if (location.hash) applyRoute();
const root = document.getElementById("app-root");
if (root) {
  root.replaceChildren();
  render(html`<${App} />`, root);
}
