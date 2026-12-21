'use strict';

(() => {
  const legacyPaths = {
    'projects-section': '/projects',
    'workspaces-section': '/workspaces',
    'environments-section': '/environments',
    'models-section': '/settings/models',
    'credentials-section': '/settings/credentials',
    'ssh-keys-section': '/settings/ssh-keys',
    'identity-section': '/settings/identity',
    'service-status': '/system/status',
    'commands-section': '/system/commands',
    'history-section': '/system/requests',
    'response-title': '/system/requests'
  };
  const legacyPath = Object.hasOwn(legacyPaths, location.hash.slice(1)) ? legacyPaths[location.hash.slice(1)] : '';
  if (legacyPath) {
    location.replace(legacyPath);
    return;
  }
  if (location.pathname === '/') history.replaceState(null, '', '/login');

  const registering = location.pathname === '/register';
  const form = document.getElementById(registering ? 'register-form' : 'login-form');
  const password = document.getElementById(registering ? 'register-password' : 'login-password');
  const confirmPassword = document.getElementById('register-confirm');
  const submit = document.getElementById('login-submit');
  const feedback = document.getElementById('login-feedback');
  const action = registering ? '注册' : '登录';
  let generation = 0;

  function showFeedback(message, error = false) {
    feedback.hidden = !message;
    feedback.className = 'inline-feedback ' + (error ? 'error' : 'success');
    feedback.textContent = message;
    if (error) feedback.focus();
  }

  try {
    sessionStorage.removeItem('rock.control-plane.api-token');
    const notice = sessionStorage.getItem('rock.login.notice');
    sessionStorage.removeItem('rock.login.notice');
    if (notice === 'password-changed') showFeedback('密码已更新，请重新登录。');
    if (notice === 'session-expired') showFeedback('登录会话已失效，请重新登录。', true);
    if (notice === 'registered') showFeedback('注册成功，请使用邮箱和密码登录。');
  } catch {}

  async function restoreSession() {
    const serial = generation;
    try {
      const response = await fetch('/v1/auth/session', {headers: {Accept: 'application/json'}, cache: 'no-store'});
      if (serial !== generation) return;
      if (response.ok) {
        location.replace('/workbench');
      }
    } catch {}
  }

  form.addEventListener('submit', async event => {
    event.preventDefault();
    if (submit.disabled) return;
    if (registering && password.value !== confirmPassword.value) {
      showFeedback('两次输入的密码不一致。', true);
      confirmPassword.focus();
      return;
    }
    const passwordBytes = new TextEncoder().encode(password.value).length;
    if (registering && (passwordBytes < 6 || passwordBytes > 72)) {
      showFeedback('密码需为 6 至 72 字节。', true);
      password.focus();
      return;
    }
    generation++;
    submit.disabled = true;
    submit.setAttribute('aria-busy', 'true');
    submit.textContent = '正在' + action + '…';
    showFeedback('');
    const body = {email: document.getElementById(registering ? 'register-email' : 'login-email').value, password: password.value};
    if (registering) body.display_name = document.getElementById('register-name').value;
    password.value = '';
    if (confirmPassword) confirmPassword.value = '';
    try {
      const response = await fetch(registering ? '/v1/auth/register' : '/v1/auth/login', {
        method: 'POST',
        headers: {Accept: 'application/json', 'Content-Type': 'application/json', 'X-Rock-CSRF': '1'},
        body: JSON.stringify(body)
      });
      body.password = '';
      if (!response.ok) {
        const payload = await response.json();
        showFeedback({
          INVALID_CREDENTIALS: '邮箱或密码不正确。',
          LOGIN_RATE_LIMITED: '尝试过多，请稍后再试。',
          ACCOUNT_EXISTS: '此邮箱已注册，请直接登录。',
          INVALID_COMMAND: '请检查输入；密码需为 6 至 72 字节。',
          INVALID_ORIGIN: '请求来源与平台地址不一致，请使用平台配置的访问地址。',
          LOGIN_UNAVAILABLE: '登录服务暂时不可用，请稍后再试。'
        }[payload.error?.code] || action + '失败，请稍后重试。', true);
        return;
      }
      if (registering) {
        try { sessionStorage.setItem('rock.login.notice', 'registered'); } catch {}
        location.replace('/login');
      } else location.replace('/workbench');
    } catch {
      showFeedback('暂时无法连接账号服务，请稍后重试。', true);
    } finally {
      body.password = '';
      submit.disabled = false;
      submit.removeAttribute('aria-busy');
      submit.textContent = action;
    }
  });
  window.addEventListener('pagehide', () => { generation++; password.value = ''; if (confirmPassword) confirmPassword.value = ''; });
  window.addEventListener('pageshow', event => { if (event.persisted) restoreSession(); });
  restoreSession();
})();
