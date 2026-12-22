document.addEventListener('DOMContentLoaded', () => {
  const form = document.getElementById('standalone-login-form');
  const titleEl = document.getElementById('login-title');
  const subtitleEl = document.getElementById('login-subtitle');
  const setupNotice = document.getElementById('setup-notice');
  const username = document.getElementById('login-username');
  const passwordLabel = document.getElementById('login-password-label');
  const password = document.getElementById('login-password');
  const confirmWrap = document.getElementById('login-confirm-wrap');
  const confirmPassword = document.getElementById('login-password-confirm');
  const submitBtn = document.getElementById('login-submit-btn');
  const errorBox = document.getElementById('login-error');

  let setupMode = false;

  function countNonWhitespace(str) {
    let n = 0;
    for (const ch of String(str || '')) {
      if (!/\s/.test(ch)) n++;
    }
    return n;
  }

  function applyMode(isSetup, defaultUsername) {
    setupMode = Boolean(isSetup);
    if (setupMode) {
      document.title = '首次初始化 - 多云 VM 管理面板';
      if (titleEl) titleEl.textContent = '初始化管理员密码';
      if (subtitleEl) subtitleEl.textContent = '新部署首次进入，请先设置面板登录密码';
      if (setupNotice) setupNotice.style.display = 'block';
      if (passwordLabel) passwordLabel.textContent = '设置密码（至少 4 个非空字符）';
      password.setAttribute('autocomplete', 'new-password');
      password.placeholder = '至少 4 个非空字符';
      if (confirmWrap) confirmWrap.hidden = false;
      confirmPassword.required = true;
      if (submitBtn) submitBtn.textContent = '设置密码并进入面板';
      if (!username.value.trim()) {
        username.value = defaultUsername || 'admin';
      }
      password.focus();
    } else {
      document.title = '登录 - 多云 VM 管理面板';
      if (titleEl) titleEl.textContent = '多云 VM 管理面板';
      if (subtitleEl) subtitleEl.textContent = '登录后才能查看和操作机器';
      if (setupNotice) setupNotice.style.display = 'none';
      if (passwordLabel) passwordLabel.textContent = '密码';
      password.setAttribute('autocomplete', 'current-password');
      password.placeholder = '';
      if (confirmWrap) confirmWrap.hidden = true;
      confirmPassword.required = false;
      confirmPassword.value = '';
      if (submitBtn) submitBtn.textContent = '登录';
    }
  }

  async function checkAuthState() {
    try {
      const response = await fetch('/api/auth', {
        cache: 'no-store',
        headers: { Accept: 'application/json' }
      });
      const data = await response.json();
      if (data.setup_required) {
        applyMode(true, data.default_username || 'admin');
        return;
      }
      if (!data.enabled || data.authenticated) {
        window.location.replace('/');
        return;
      }
      applyMode(false);
    } catch (error) {
      errorBox.textContent = `认证状态读取失败：${error.message}`;
    }
  }

  checkAuthState();

  form.addEventListener('submit', async event => {
    event.preventDefault();
    errorBox.textContent = '';

    const userVal = username.value.trim();
    const passVal = password.value;

    if (setupMode) {
      if (!userVal) {
        errorBox.textContent = '请填写管理员用户名';
        username.focus();
        return;
      }
      if (countNonWhitespace(passVal) < 4) {
        errorBox.textContent = '密码至少需要 4 个非空字符';
        password.focus();
        return;
      }
      if (passVal !== confirmPassword.value) {
        errorBox.textContent = '两次输入的密码不一致，请重新核对';
        confirmPassword.focus();
        return;
      }
    }

    if (submitBtn) submitBtn.disabled = true;
    try {
      const endpoint = setupMode ? '/api/setup' : '/api/login';
      const body = setupMode
        ? { username: userVal, password: passVal, confirm_password: confirmPassword.value }
        : { username: userVal, password: passVal };

      const response = await fetch(endpoint, {
        method: 'POST',
        cache: 'no-store',
        headers: {
          Accept: 'application/json',
          'Content-Type': 'application/json'
        },
        body: JSON.stringify(body)
      });
      const data = await response.json().catch(() => ({}));
      if (!response.ok || data.error) {
        if (response.status === 409 && data.setup_required) {
          applyMode(true, 'admin');
        }
        throw new Error(data.error || (setupMode ? '初始化设置失败' : '登录失败'));
      }
      password.value = '';
      confirmPassword.value = '';
      window.location.replace('/');
    } catch (error) {
      errorBox.textContent = error.message || (setupMode ? '初始化设置失败' : '登录失败');
    } finally {
      if (submitBtn) submitBtn.disabled = false;
    }
  });
});
