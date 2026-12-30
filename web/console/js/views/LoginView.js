import { html } from "../lib/html.js";
import { login } from "../state/session.js";
import { state } from "../state/store.js";

export function LoginView() {
  const err = state.ui.loginError || "";
  const busy = Boolean(state.busy.login);
  return html`
    <section id="login-view" class="login-view" hidden=${Boolean(state.token) || Boolean(state.sessionRestoring)}>
      <div class="login-card">
        <div class="brand-mark large">枢</div>
        <h1>天枢 · Dubhe 运行控制台</h1>
        <p class="login-sub">总图大屏 · 组件与模块 · 管理与配置</p>
        <form id="login-form" autocomplete="off" onSubmit=${(ev) => { ev.preventDefault(); login(); }}>
          <label for="login-base">星门网关地址</label>
          <input id="login-base" type="text" placeholder="https://127.0.0.1:7545" spellcheck="false"
            value=${state.loginBase || ""} readOnly=${Boolean(state.loginBaseLocked)}
            title=${state.loginBaseLocked ? "控制台经页面同源访问星门网关（CSP connect-src 'self'）" : null}
            onInput=${(ev) => { state.loginBase = ev.target.value; }} />
          <label for="login-token">IdP 访问令牌</label>
          <input id="login-token" type="password" placeholder="粘贴访问令牌（仅保存在此标签页）" spellcheck="false"
            value=${state.loginToken || ""} onInput=${(ev) => { state.loginToken = ev.target.value; }} />
          <button id="login-btn" type="submit" class="btn primary wide" disabled=${busy}>登录并协商能力</button>
        </form>
        <div id="login-error" class="alert error" hidden=${!err}>${err}</div>
        <p class="login-note">令牌仅保存在此标签页的会话存储里：刷新页面保持登录，关闭标签页或窗口即退出，不写入本地磁盘。</p>
        <p class="login-links"><a href="/hub/v1/docs/hub-onboarding.md" target="_blank" rel="noopener">星门接入手册</a><span>·</span><a href="/.well-known/agent-card.json" target="_blank" rel="noopener">Agent Card</a></p>
      </div>
    </section>
  `;
}
