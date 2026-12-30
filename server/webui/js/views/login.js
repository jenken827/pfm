// 登录页：本地账号密码 + Authentik/OIDC。登录后 JWT 只放内存 + localStorage。

import { h, setChildren } from '../dom.js';
import { login, session } from '../session.js';

async function oidcLogin() {
  const startRes = await fetch('/api/auth/oidc/start', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: '{}',
  });
  const start = await startRes.json().catch(() => ({}));
  if (!startRes.ok || !start.login_id || !start.auth_url) {
    throw new Error(start.error || `发起登录失败（HTTP ${startRes.status}）`);
  }
  const win = window.open(start.auth_url, '_blank');
  if (!win) throw new Error('请允许本站打开新窗口，然后在浏览器中完成登录');
  const deadline = Date.now() + 5 * 60 * 1000;
  while (Date.now() < deadline) {
    await new Promise((resolve) => setTimeout(resolve, 1000));
    const pollRes = await fetch(`/api/auth/oidc/poll?login_id=${encodeURIComponent(start.login_id)}`);
    const data = await pollRes.json().catch(() => ({}));
    if (!pollRes.ok) throw new Error(data.error || `登录状态查询失败（HTTP ${pollRes.status}）`);
    if (data.status === 'pending') continue;
    if (data.status === 'ok') {
      if (!data.token) throw new Error('登录响应缺少 token');
      const user = {
        userId: data.user_id || '',
        name: data.name || '',
        email: data.email || '',
        isAdmin: Boolean(data.is_admin),
        avatar: data.avatar || '',
      };
      session.save(data.token, user);
      return user;
    }
    throw new Error(data.error || '登录失败');
  }
  throw new Error('等待登录超时，请重试');
}

/**
 * 渲染登录卡片。
 * @param {HTMLElement} root 容器
 * @param {() => void} onSuccess 登录成功回调
 */
export function renderLogin(root, onSuccess) {
  const err = h('div', { class: 'error-text small' });
  const username = h('input', { type: 'text', placeholder: '用户名', autocomplete: 'username', required: '' });
  const password = h('input', { type: 'password', placeholder: '密码', autocomplete: 'current-password', required: '' });
  const submit = h('button', { class: 'primary', type: 'submit', text: '登录' });

  const localForm = h('form', {
    onsubmit: async (ev) => {
      ev.preventDefault();
      err.textContent = '';
      submit.disabled = true;
      submit.textContent = '登录中…';
      try {
        await login(username.value.trim(), password.value);
        password.value = '';
        onSuccess();
      } catch (e) {
        err.textContent = e.message;
      } finally {
        submit.disabled = false;
        submit.textContent = '登录';
      }
    },
  },
  h('div', { class: 'field' }, username),
  h('div', { class: 'field' }, password),
  submit);

  const oidcBtn = h('button', {
    type: 'button',
    class: 'primary',
    text: '使用 Authentik 登录',
    hidden: true,
  });
  oidcBtn.onclick = async () => {
    err.textContent = '';
    oidcBtn.disabled = true;
    oidcBtn.textContent = '请在浏览器中完成登录…';
    try {
      await oidcLogin();
      onSuccess();
    } catch (e) {
      err.textContent = e.message;
    } finally {
      oidcBtn.disabled = false;
      oidcBtn.textContent = '使用 Authentik 登录';
    }
  };

  setChildren(root, h('div', { class: 'card login-card' },
    h('div', { class: 'logo-row' },
      h('div', { class: 'logo', text: '📁' }),
      h('div', null,
        h('h1', { text: 'PFM 文件浏览' }),
        h('div', { class: 'muted small', text: '用服务端账号登录' }))),
    oidcBtn,
    localForm,
    err,
    h('p', { class: 'muted small', text: '浏览器版提供预览与常用文件管理；上传、备份、相册请在客户端操作。' })));

  if (!window.__pfmSkipAuthConfig) {
    fetch('/api/auth/config')
      .then((res) => (res.ok ? res.json() : null))
      .then((cfg) => {
        if (!cfg) return;
        const oidc = Boolean(cfg.oidc_enabled);
        const local = cfg.local_login_enabled !== false;
        oidcBtn.hidden = !oidc;
        localForm.hidden = !local;
        if (!oidc && !local) err.textContent = '当前没有可用的登录方式，请联系管理员。';
      })
      .catch(() => {});
  }
  setTimeout(() => username.focus(), 30);
}
