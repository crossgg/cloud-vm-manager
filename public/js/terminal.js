(() => {
  'use strict';

  const params = new URLSearchParams(window.location.search);
  const initialMode = (params.get('mode') || 'ssh').toLowerCase();
  const isSerialPage = initialMode === 'serial' || initialMode === 'history';
  const state = {
    isSerialPage,
    mode: isSerialPage ? initialMode : 'ssh', // Serial page: 'serial'|'history'; SSH page: 'ssh'
    isCustom: !isSerialPage && (initialMode === 'custom' || !params.get('vm')),
    initialProfileID: params.get('profile') || '',
    provider: (params.get('provider') || '').toLowerCase(),
    account: params.get('account') || '',
    vmID: params.get('vm') || '',
    vm: null,
    sshSettings: { allow_custom_targets: false, allow_private_targets: false },
    keys: [],
    proxies: [],
    customProfiles: [],
    savedProfile: null,
    selectedCustomProfileID: '',
    ws: null,
    term: null,
    fitAddon: null,
    fontSize: 14,
    connected: false,
    rawHistoryText: '',
    lastHistoryCapture: null,
  };

  function el(id) {
    return document.getElementById(id);
  }

  function escapeHTML(str) {
    return String(str ?? '')
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#39;');
  }

  function sessionStorageKey() {
    if (state.isCustom) {
      return `cvm_ssh_session:custom:${state.selectedCustomProfileID || 'draft'}`;
    }
    return `cvm_ssh_session:${state.provider}:${state.account}:${state.vmID}`;
  }

  async function apiRequest(url, options = {}) {
    const resp = await fetch(url, {
      credentials: 'same-origin',
      headers: {
        'Content-Type': 'application/json',
        ...(options.headers || {}),
      },
      ...options,
    });
    if (resp.status === 401) {
      window.location.href = '/login';
      throw new Error('会话已过期，请重新登录');
    }
    const text = await resp.text();
    let data = {};
    try {
      data = text ? JSON.parse(text) : {};
    } catch {
      data = { raw: text };
    }
    if (!resp.ok) {
      throw new Error(data.error || data.message || text || `HTTP ${resp.status}`);
    }
    return data;
  }

  function setStatus(status, text) {
    const pill = el('term-status-pill');
    const txt = el('term-status-text');
    if (pill) {
      pill.className = 'status-pill' + (status ? ' ' + status : '');
    }
    if (txt) {
      txt.textContent = text || '';
    }
    state.connected = status === 'connected';
    if (el('disconnect-btn')) el('disconnect-btn').disabled = !(status === 'connected' || status === 'connecting');
    if (el('serial-send-enter-btn')) el('serial-send-enter-btn').disabled = !(state.mode === 'serial' && status === 'connected');
  }

  function setHint(id, msg, kind = '') {
    const node = el(id);
    if (!node) return;
    node.textContent = msg || '';
    node.className = 'hint-bar' + (kind ? ' ' + kind : '');
  }

  function initTerminal() {
    if (state.term) return;
    const TermCtor = window.Terminal;
    const FitCtor = window.FitAddon?.FitAddon || window.FitAddon;
    if (!TermCtor) {
      el('xterm-stage').innerHTML = '<div style="padding:16px;color:#fda4af;">xterm.js 加载失败，请刷新页面。</div>';
      return;
    }
    const term = new TermCtor({
      cursorBlink: true,
      fontSize: state.fontSize,
      fontFamily: '"JetBrains Mono", Menlo, Consolas, "Courier New", monospace',
      scrollback: 5000,
      theme: {
        background: '#090d16',
        foreground: '#e2e8f0',
        cursor: '#38bdf8',
        selectionBackground: 'rgba(56, 189, 248, 0.3)',
      },
    });
    const fitAddon = FitCtor ? new FitCtor() : null;
    if (fitAddon) {
      term.loadAddon(fitAddon);
    }
    term.open(el('xterm-stage'));
    if (fitAddon) {
      try { fitAddon.fit(); } catch {}
    }

    term.onData((data) => {
      if (state.ws && state.ws.readyState === WebSocket.OPEN) {
        state.ws.send(JSON.stringify({ type: 'input', data }));
      }
    });

    term.onResize(({ cols, rows }) => {
      if (state.ws && state.ws.readyState === WebSocket.OPEN) {
        state.ws.send(JSON.stringify({ type: 'resize', cols, rows }));
      }
    });

    const stage = el('xterm-stage');
    if (window.ResizeObserver && stage) {
      const ro = new ResizeObserver(() => fitTerminal());
      ro.observe(stage);
    }
    window.addEventListener('resize', () => fitTerminal());

    state.term = term;
    state.fitAddon = fitAddon;
  }

  function fitTerminal() {
    if (!state.fitAddon || !state.term || el('xterm-stage').hidden) return;
    try {
      state.fitAddon.fit();
    } catch {}
  }

  function writeTerminalNotice(text, colorCode = '36') {
    if (!state.term) return;
    state.term.writeln(`\x1b[${colorCode}m${text}\x1b[0m`);
  }

  function disconnectWS(silent = false) {
    if (state.ws) {
      const ws = state.ws;
      state.ws = null;
      try { ws.close(); } catch {}
    }
    if (!silent) {
      setStatus('', '未连接');
      el('footer-left').textContent = '连接已断开';
    }
  }

  function buildWSURL(path) {
    const proto = window.location.protocol === 'https:' ? 'wss:' : 'ws:';
    return `${proto}//${window.location.host}${path}`;
  }

  function switchMode(nextMode) {
    if (state.isSerialPage) {
      state.mode = nextMode === 'history' ? 'history' : 'serial';
    } else {
      state.mode = 'ssh';
    }

    document.querySelectorAll('#term-mode-tabs .mode-tab').forEach((btn) => {
      btn.classList.toggle('active', btn.dataset.mode === state.mode);
    });

    el('ssh-config-panel').hidden = state.isSerialPage;
    el('serial-config-panel').hidden = !state.isSerialPage || state.mode !== 'serial';
    el('xterm-stage').hidden = state.isSerialPage && state.mode === 'history';
    el('history-stage').hidden = !(state.isSerialPage && state.mode === 'history');
    el('toggle-panel-btn').hidden = state.isSerialPage && state.mode === 'history';

    if (!(state.isSerialPage && state.mode === 'history')) {
      setTimeout(() => fitTerminal(), 50);
    }
    if (state.isSerialPage && state.mode === 'history' && !state.lastHistoryCapture && state.provider === 'oci') {
      loadOCIConsoleHistory();
    }
  }

  function populateProxySelects() {
    const sshSel = el('ssh-proxy');
    const serSel = el('serial-proxy');
    const options = state.proxies
      .map((p) => `<option value="${escapeHTML(p.id)}">${escapeHTML(p.name)} (${escapeHTML(p.scheme || 'proxy')})</option>`)
      .join('');
    if (sshSel) {
      const cur = sshSel.value;
      sshSel.innerHTML = '<option value="">直连（不走代理）</option>' + options;
      if (cur) sshSel.value = cur;
    }
    if (serSel) {
      const cur = serSel.value;
      serSel.innerHTML = '<option value="">自动沿用 OCI 账号代理</option><option value="direct">强制直连</option>' + options;
      if (cur) serSel.value = cur;
    }
  }

  function populateSavedKeysSelect() {
    const sel = el('ssh-saved-key');
    if (!sel) return;
    const prev = sel.value;
    sel.innerHTML =
      '<option value="">-- 请选择已保存密钥 --</option>' +
      state.keys
        .map(
          (k) =>
            `<option value="${escapeHTML(k.id)}">${escapeHTML(k.name)}${k.fingerprint ? ` (${escapeHTML(k.fingerprint.slice(0, 18))}...)` : ''}</option>`
        )
        .join('');
    if (prev && state.keys.some((k) => k.id === prev)) {
      sel.value = prev;
    }
  }

  function populateCustomProfilesSelect() {
    const sel = el('custom-profile-select');
    if (!sel) return;
    sel.innerHTML =
      '<option value="">-- 新建或手填主机 --</option>' +
      state.customProfiles
        .map((p) => {
          const title = p.label ? `${p.label} (${p.host}:${p.port || 22})` : `${p.host}:${p.port || 22}`;
          return `<option value="${escapeHTML(p.id)}">${escapeHTML(title)}</option>`;
        })
        .join('');
    sel.value = state.selectedCustomProfileID || '';
    if (el('delete-custom-profile-btn')) {
      el('delete-custom-profile-btn').disabled = !state.selectedCustomProfileID;
    }
  }

  function syncAuthTypeUI() {
    const authType = el('ssh-auth-type').value;
    el('auth-password-row').hidden = authType !== 'password';
    el('auth-saved-key-row').hidden = authType !== 'saved_key';
    el('auth-key-row').hidden = authType !== 'key';
  }

  function applyProfileToForm(prof) {
    if (!prof) {
      el('saved-password-badge').hidden = true;
      el('saved-key-badge').hidden = true;
      el('ssh-clear-saved-btn').hidden = true;
      return;
    }
    if (state.isCustom) {
      el('custom-label-input').value = prof.label || '';
      el('custom-host-input').value = prof.host || '';
    } else if (prof.ip_preference && el('ssh-ip-pref')) {
      el('ssh-ip-pref').value = prof.ip_preference;
    }
    if (prof.port) el('ssh-port').value = prof.port;
    if (prof.username) el('ssh-username').value = prof.username;
    if (prof.auth_type) el('ssh-auth-type').value = prof.auth_type;
    if (prof.saved_key_id) el('ssh-saved-key').value = prof.saved_key_id;
    if (prof.proxy_id !== undefined && el('ssh-proxy')) el('ssh-proxy').value = prof.proxy_id || '';

    el('ssh-password').value = '';
    el('ssh-private-key').value = '';
    el('ssh-passphrase').value = '';

    el('saved-password-badge').hidden = !prof.has_password;
    el('saved-key-badge').hidden = !prof.has_private_key;
    el('ssh-clear-saved-btn').hidden = false;
    el('ssh-save-mode').value = 'server';
    syncAuthTypeUI();
  }

  function restoreSessionStorageDraft() {
    try {
      const raw = sessionStorage.getItem(sessionStorageKey());
      if (!raw) return false;
      const draft = JSON.parse(raw);
      if (state.isCustom) {
        if (draft.label) el('custom-label-input').value = draft.label;
        if (draft.host) el('custom-host-input').value = draft.host;
      } else if (draft.ip_preference) {
        el('ssh-ip-pref').value = draft.ip_preference;
      }
      if (draft.port) el('ssh-port').value = draft.port;
      if (draft.username) el('ssh-username').value = draft.username;
      if (draft.auth_type) el('ssh-auth-type').value = draft.auth_type;
      if (draft.saved_key_id) el('ssh-saved-key').value = draft.saved_key_id;
      if (draft.proxy_id !== undefined) el('ssh-proxy').value = draft.proxy_id;
      if (draft.password) el('ssh-password').value = draft.password;
      if (draft.private_key) el('ssh-private-key').value = draft.private_key;
      if (draft.passphrase) el('ssh-passphrase').value = draft.passphrase;
      el('ssh-save-mode').value = 'session';
      syncAuthTypeUI();
      return true;
    } catch {
      return false;
    }
  }

  function persistSessionStorageDraft() {
    const payload = {
      label: el('custom-label-input')?.value?.trim() || '',
      host: el('custom-host-input')?.value?.trim() || '',
      ip_preference: el('ssh-ip-pref')?.value || 'auto',
      port: parseInt(el('ssh-port')?.value || '22', 10) || 22,
      username: el('ssh-username')?.value?.trim() || '',
      auth_type: el('ssh-auth-type')?.value || 'password',
      saved_key_id: el('ssh-saved-key')?.value || '',
      proxy_id: el('ssh-proxy')?.value || '',
      password: el('ssh-password')?.value || '',
      private_key: el('ssh-private-key')?.value || '',
      passphrase: el('ssh-passphrase')?.value || '',
    };
    try {
      sessionStorage.setItem(sessionStorageKey(), JSON.stringify(payload));
    } catch {}
  }

  function clearSessionStorageDraft() {
    try {
      sessionStorage.removeItem(sessionStorageKey());
    } catch {}
  }

  function activeProfileObject() {
    if (state.isCustom) {
      return state.customProfiles.find((p) => p.id === state.selectedCustomProfileID) || null;
    }
    return state.savedProfile;
  }

  async function saveCurrentProfileToServer(silent = false) {
    const authType = el('ssh-auth-type').value;
    const payload = {
      id: state.isCustom ? state.selectedCustomProfileID : '',
      kind: state.isCustom ? 'custom' : 'vm',
      label: el('custom-label-input')?.value?.trim() || '',
      provider: state.provider,
      account: state.account,
      vm: state.vmID,
      host: el('custom-host-input')?.value?.trim() || '',
      port: parseInt(el('ssh-port').value || '22', 10) || 22,
      username: el('ssh-username').value.trim(),
      ip_preference: el('ssh-ip-pref')?.value || 'auto',
      auth_type: authType,
      saved_key_id: el('ssh-saved-key').value || '',
      proxy_id: el('ssh-proxy').value || '',
      password: authType === 'password' ? el('ssh-password').value : '',
      private_key: authType === 'key' ? el('ssh-private-key').value.trim() : '',
      passphrase: authType === 'key' ? el('ssh-passphrase').value : '',
    };

    const res = await apiRequest('/api/terminal/profiles', {
      method: 'POST',
      body: JSON.stringify(payload),
    });
    const prof = res.profile;
    if (state.isCustom) {
      const idx = state.customProfiles.findIndex((p) => p.id === prof.id);
      if (idx >= 0) state.customProfiles[idx] = prof;
      else state.customProfiles.push(prof);
      state.selectedCustomProfileID = prof.id;
      populateCustomProfilesSelect();
    } else {
      state.savedProfile = prof;
    }
    applyProfileToForm(prof);
    clearSessionStorageDraft();
    if (!silent) {
      setHint('ssh-config-msg', '连接配置已使用 AES-256-GCM 加密保存到服务端。', 'success');
    }
    return prof;
  }

  async function clearSavedProfile() {
    const prof = activeProfileObject();
    if (!prof) return;
    if (!window.confirm('确定清除服务端已保存的加密连接凭证吗？')) return;
    try {
      await apiRequest(`/api/terminal/profiles/${encodeURIComponent(prof.id)}`, { method: 'DELETE' });
      if (state.isCustom) {
        state.customProfiles = state.customProfiles.filter((p) => p.id !== prof.id);
        state.selectedCustomProfileID = '';
        populateCustomProfilesSelect();
        el('custom-label-input').value = '';
        el('custom-host-input').value = '';
      } else {
        state.savedProfile = null;
      }
      applyProfileToForm(null);
      el('ssh-save-mode').value = 'none';
      setHint('ssh-config-msg', '已清除服务端保存的凭证。', 'success');
    } catch (err) {
      setHint('ssh-config-msg', err.message, 'error');
    }
  }

  async function connectSSH() {
    if (state.isCustom && !state.sshSettings.allow_custom_targets) {
      setHint('ssh-config-msg', '自定义 SSH 主机未开启，请先在主面板「系统设置 -> SSH 与终端」中开启。', 'error');
      return;
    }
    const username = el('ssh-username').value.trim();
    if (!username) {
      setHint('ssh-config-msg', '请输入 SSH 用户名。', 'error');
      return;
    }
    const host = el('custom-host-input')?.value?.trim() || '';
    if (state.isCustom && !host) {
      setHint('ssh-config-msg', '请输入目标主机 IP 或域名。', 'error');
      return;
    }

    const saveMode = el('ssh-save-mode').value;
    const authType = el('ssh-auth-type').value;
    let prof = activeProfileObject();

    if (saveMode === 'session') {
      persistSessionStorageDraft();
    } else if (saveMode === 'none') {
      clearSessionStorageDraft();
    } else if (saveMode === 'server') {
      try {
        prof = await saveCurrentProfileToServer(true);
      } catch (err) {
        setHint('ssh-config-msg', '保存加密凭证失败: ' + err.message, 'error');
        return;
      }
    }

    initTerminal();
    disconnectWS(true);
    state.term.reset();
    fitTerminal();
    setStatus('connecting', '连接中...');
    setHint('ssh-config-msg', '');

    const ws = new WebSocket(buildWSURL('/api/ws/ssh'));
    ws.binaryType = 'arraybuffer';
    state.ws = ws;

    const useSavedSecret = Boolean(
      prof &&
        ((authType === 'password' && !el('ssh-password').value && prof.has_password) ||
          (authType === 'key' && !el('ssh-private-key').value.trim() && prof.has_private_key) ||
          (authType === 'saved_key' && prof.saved_key_id))
    );

    ws.onopen = () => {
      const initMsg = {
        type: 'init',
        mode: state.isCustom ? 'custom' : 'vm',
        provider: state.provider,
        account: state.account,
        vm: state.vmID,
        ip_preference: el('ssh-ip-pref')?.value || 'auto',
        host,
        port: parseInt(el('ssh-port').value || '22', 10) || 22,
        username,
        auth_type: authType,
        password: authType === 'password' ? el('ssh-password').value : '',
        private_key: authType === 'key' ? el('ssh-private-key').value.trim() : '',
        passphrase: authType === 'key' ? el('ssh-passphrase').value : '',
        saved_key_id: authType === 'saved_key' ? el('ssh-saved-key').value : '',
        profile_id: prof?.id || '',
        use_saved_secret: useSavedSecret,
        proxy_id: el('ssh-proxy').value || '',
        cols: state.term?.cols || 120,
        rows: state.term?.rows || 36,
      };
      ws.send(JSON.stringify(initMsg));
    };

    ws.onmessage = (ev) => {
      if (ev.data instanceof ArrayBuffer) {
        state.term?.write(new Uint8Array(ev.data));
        return;
      }
      try {
        const msg = JSON.parse(ev.data);
        if (msg.type === 'status') {
          if (msg.status === 'connecting') {
            setStatus('connecting', '连接中...');
            writeTerminalNotice(`[SSH] ${msg.message}`);
          } else if (msg.status === 'connected') {
            setStatus('connected', '已连接');
            el('ssh-config-panel').hidden = true;
            setTimeout(() => {
              fitTerminal();
              state.term?.focus();
            }, 60);
            const meta = msg.meta || {};
            const fp = meta.fingerprint ? ` · 指纹 ${meta.fingerprint}` : '';
            const px = meta.proxy_id ? ` · 代理 ${meta.proxy_id}` : ' · 直连';
            el('footer-left').textContent = `SSH 已连接: ${meta.username || username}@${meta.target || ''}${px}${fp}`;
          } else if (msg.status === 'error') {
            setStatus('error', '连接失败');
            setHint('ssh-config-msg', msg.message, 'error');
            writeTerminalNotice(`[错误] ${msg.message}`, '31');
            el('ssh-config-panel').hidden = false;
          } else if (msg.status === 'closed') {
            setStatus('', '会话已结束');
            writeTerminalNotice(`\r\n[SSH] ${msg.message || '连接已关闭'}`, '33');
          }
        }
      } catch {}
    };

    ws.onerror = () => {
      setStatus('error', 'WebSocket 异常');
    };

    ws.onclose = () => {
      if (state.ws === ws) {
        state.ws = null;
        if (state.connected) {
          setStatus('', '已断开');
          writeTerminalNotice('\r\n[SSH] 连接已断开', '33');
        }
      }
    };
  }

  function connectOCISerial() {
    if (state.provider !== 'oci' || !state.account || !state.vmID) return;
    initTerminal();
    disconnectWS(true);
    state.term.reset();
    fitTerminal();
    setStatus('connecting', '申请 OCI 串口中...');

    const ws = new WebSocket(buildWSURL('/api/ws/oci-serial'));
    ws.binaryType = 'arraybuffer';
    state.ws = ws;

    ws.onopen = () => {
      const replaceExisting = el('serial-replace-existing') ? Boolean(el('serial-replace-existing').checked) : true;
      ws.send(
        JSON.stringify({
          type: 'init',
          account: state.account,
          vm: state.vmID,
          proxy_id: el('serial-proxy')?.value || '',
          replace_existing: replaceExisting,
          cols: state.term?.cols || 120,
          rows: state.term?.rows || 36,
        })
      );
    };

    ws.onmessage = (ev) => {
      if (ev.data instanceof ArrayBuffer) {
        state.term?.write(new Uint8Array(ev.data));
        return;
      }
      try {
        const msg = JSON.parse(ev.data);
        if (msg.type === 'status') {
          if (msg.status === 'connecting') {
            setStatus('connecting', '建立串口中...');
            writeTerminalNotice(`[OCI 串口] ${msg.message}`);
          } else if (msg.status === 'connected') {
            setStatus('connected', '串口已连接');
            writeTerminalNotice('[OCI 串口] 已接入实例串行控制台。若无输出，请按 Enter 键或点击「重启实例」观察引导画面。', '32');
            setTimeout(() => {
              fitTerminal();
              state.term?.focus();
            }, 60);
            const meta = msg.meta || {};
            el('footer-left').textContent = `OCI 串口已连接: ${meta.jump_host || ''} · 临时连接将在断开时自动清理`;
          } else if (msg.status === 'error') {
            setStatus('error', '串口连接失败');
            writeTerminalNotice(`[错误] ${msg.message}`, '31');
          } else if (msg.status === 'closed') {
            setStatus('', '串口已关闭');
            writeTerminalNotice(`\r\n[OCI 串口] ${msg.message || '连接已关闭，临时串口连接已自动清理'}`, '33');
          }
        }
      } catch {}
    };

    ws.onclose = () => {
      if (state.ws === ws) {
        state.ws = null;
        if (state.connected) {
          setStatus('', '串口已断开');
          writeTerminalNotice('\r\n[OCI 串口] 连接已断开，后端已自动清理临时串口连接。', '33');
        }
      }
    };
  }

  async function loadOCIConsoleHistory() {
    if (state.provider !== 'oci') return;
    const btn = el('history-refresh-btn');
    if (btn) btn.disabled = true;
    el('history-meta').textContent = '正在向 OCI 捕获并拉取启动日志（通常需 3~10 秒）...';
    el('history-pre').textContent = '正在捕获实例串口日志快照，请稍候...';
    try {
      const data = await apiRequest(
        `/api/vm/oci/${encodeURIComponent(state.account)}/${encodeURIComponent(state.vmID)}/console-history`
      );
      state.lastHistoryCapture = data;
      state.rawHistoryText = data.content || '';
      renderFilteredHistory();
      el('history-meta').textContent = `已拉取 ${(data.length || 0).toLocaleString()} 字节 · 快照时间 ${data.timeCreated || '-'}`;
      el('history-copy-btn').disabled = !state.rawHistoryText;
      el('history-download-btn').disabled = !state.rawHistoryText;
    } catch (err) {
      el('history-meta').textContent = '拉取失败';
      el('history-pre').textContent = '拉取 OCI 启动日志失败: ' + err.message;
    } finally {
      if (btn) btn.disabled = false;
    }
  }

  function renderFilteredHistory() {
    const q = (el('history-filter-input')?.value || '').trim().toLowerCase();
    const raw = state.rawHistoryText || '';
    if (!raw) {
      el('history-pre').textContent = '（OCI 返回的启动日志为空）';
      return;
    }
    if (!q) {
      el('history-pre').textContent = raw;
      return;
    }
    const matched = raw.split('\n').filter((line) => line.toLowerCase().includes(q));
    el('history-pre').textContent = matched.length ? matched.join('\n') : `未匹配到包含 "${q}" 的日志行。`;
  }

  async function triggerOCIReset() {
    if (state.provider !== 'oci') return;
    if (!window.confirm(`确定向 OCI 实例 ${state.vm?.name || state.vmID} 发送重启 (RESET) 指令吗？\n\n若串口终端已连接，重启后可实时看到 BIOS / GRUB 引导界面。`)) {
      return;
    }
    const btn = el('oci-reset-btn');
    if (btn) btn.disabled = true;
    try {
      await apiRequest(
        `/api/vm/oci/${encodeURIComponent(state.account)}/${encodeURIComponent(state.vmID)}/restart`,
        { method: 'POST', body: '{}' }
      );
      writeTerminalNotice('[面板操作] 已发送 OCI 实例重启 (RESET) 指令，请留意串口输出...', '33');
    } catch (err) {
      alert('发送重启失败: ' + err.message);
    } finally {
      if (btn) btn.disabled = false;
    }
  }

  // --- Key Vault Modal ---
  async function openVaultModal() {
    el('vault-modal').hidden = false;
    setHint('vault-modal-msg', '');
    await refreshVaultKeys();
  }

  async function refreshVaultKeys() {
    try {
      const data = await apiRequest('/api/terminal/keys');
      state.keys = Array.isArray(data.keys) ? data.keys : [];
      populateSavedKeysSelect();
      const wrap = el('vault-keys-list');
      if (!state.keys.length) {
        wrap.innerHTML = '<div class="hint-bar">暂无已保存密钥，可在下方添加。</div>';
        return;
      }
      wrap.innerHTML = state.keys
        .map(
          (k) => `<div class="list-item">
          <div>
            <strong>${escapeHTML(k.name)}</strong>
            ${k.has_passphrase ? '<span class="saved-badge" style="margin-left:6px;">带口令</span>' : ''}
            ${k.remark ? `<span style="margin-left:8px;color:var(--muted);font-size:12px;">${escapeHTML(k.remark)}</span>` : ''}
            <div class="list-item-meta">${escapeHTML(k.fingerprint || k.id)}</div>
          </div>
          <div style="display:flex;gap:6px;">
            <button class="btn" type="button" data-use-key-id="${escapeHTML(k.id)}">选用</button>
            <button class="btn btn-danger" type="button" data-del-key-id="${escapeHTML(k.id)}">删除</button>
          </div>
        </div>`
        )
        .join('');
    } catch (err) {
      setHint('vault-modal-msg', err.message, 'error');
    }
  }

  async function saveVaultKey() {
    const name = el('vault-key-name').value.trim();
    const remark = el('vault-key-remark').value.trim();
    const privateKey = el('vault-key-private').value.trim();
    const passphrase = el('vault-key-passphrase').value;
    if (!name || !privateKey) {
      setHint('vault-modal-msg', '请填写密钥名称和私钥内容。', 'error');
      return;
    }
    const btn = el('vault-key-save-btn');
    btn.disabled = true;
    try {
      const res = await apiRequest('/api/terminal/keys', {
        method: 'POST',
        body: JSON.stringify({ name, remark, private_key: privateKey, passphrase }),
      });
      el('vault-key-name').value = '';
      el('vault-key-remark').value = '';
      el('vault-key-private').value = '';
      el('vault-key-passphrase').value = '';
      await refreshVaultKeys();
      if (res.key?.id) {
        el('ssh-auth-type').value = 'saved_key';
        el('ssh-saved-key').value = res.key.id;
        syncAuthTypeUI();
      }
      setHint('vault-modal-msg', '密钥已加密保存，可直接下拉复用。', 'success');
    } catch (err) {
      setHint('vault-modal-msg', err.message, 'error');
    } finally {
      btn.disabled = false;
    }
  }

  // --- OCI Console Connections Modal ---
  async function openOCIConnsModal() {
    el('oci-conns-modal').hidden = false;
    el('oci-conns-manual-result').hidden = true;
    setHint('oci-conns-msg', '');
    await refreshOCIConns();
  }

  async function refreshOCIConns() {
    const listEl = el('oci-conns-list');
    listEl.innerHTML = '<div class="hint-bar">加载中...</div>';
    try {
      const data = await apiRequest(
        `/api/vm/oci/${encodeURIComponent(state.account)}/${encodeURIComponent(state.vmID)}/console-connections`
      );
      const rawList = Array.isArray(data.connections) ? data.connections : [];
      const rank = (s) => {
        const u = String(s || '').toUpperCase();
        if (u === 'ACTIVE') return 0;
        if (u === 'CREATING') return 1;
        if (u === 'DELETING') return 2;
        return 3;
      };
      const list = rawList.slice().sort((a, b) => rank(a.lifecycleState) - rank(b.lifecycleState));
      state.ociConnections = list;
      if (!list.length) {
        listEl.innerHTML = '<div class="hint-bar">当前实例没有串口连接记录。</div>';
        return;
      }
      listEl.innerHTML = list
        .map((c) => {
          const st = String(c.lifecycleState || 'UNKNOWN').toUpperCase();
          const isTerminated = st === 'DELETED' || st === 'FAILED';
          const isDeleting = st === 'DELETING';
          return `<div class="list-item" style="${isTerminated ? 'opacity:0.55;' : ''}">
          <div style="min-width:0;flex:1;">
            <strong>${escapeHTML(st)}</strong>${st === 'ACTIVE' ? ' <span class="saved-badge" style="margin-left:6px;">占用中 (OCI 单实例上限 1 个)</span>' : ''}
            <div class="list-item-meta">${escapeHTML(c.id)}</div>
            ${!isTerminated && c.connectionString ? `<div class="cmd-box">${escapeHTML(c.connectionString)}</div>` : ''}
          </div>
          <div style="display:flex;flex-direction:column;gap:6px;">
            ${!isTerminated && c.connectionString ? `<button class="btn" type="button" data-copy-cmd="${escapeHTML(c.connectionString)}">复制命令</button>` : ''}
            ${!isTerminated ? `<button class="btn btn-danger" type="button" data-del-ociconn="${escapeHTML(c.id)}" ${isDeleting ? 'disabled' : ''}>${isDeleting ? '删除中...' : '删除'}</button>` : ''}
          </div>
        </div>`;
        })
        .join('');
    } catch (err) {
      listEl.innerHTML = `<div class="hint-bar error">加载失败: ${escapeHTML(err.message)}</div>`;
    }
  }

  async function createManualOCIConn(replaceExisting = false) {
    const btn = el('oci-conns-create-btn');
    const hasActive = (state.ociConnections || []).some((c) => {
      const s = String(c.lifecycleState || '').toUpperCase();
      return s === 'ACTIVE' || s === 'CREATING';
    });
    if (!replaceExisting && hasActive) {
      if (!window.confirm('该实例当前已有 ACTIVE/CREATING 串口连接（OCI 每个实例同一时间仅允许 1 个串口连接）。\n\n是否自动先删除旧连接并创建新的本地串口连接？')) {
        return;
      }
      replaceExisting = true;
    }

    btn.disabled = true;
    setHint('oci-conns-msg', replaceExisting ? '正在清理旧连接并创建新串口连接（约需 5~15 秒）...' : '正在创建串口连接并等待就绪...');
    try {
      const resp = await fetch(
        `/api/vm/oci/${encodeURIComponent(state.account)}/${encodeURIComponent(state.vmID)}/console-connections`,
        {
          method: 'POST',
          credentials: 'same-origin',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ replace_existing: replaceExisting }),
        }
      );
      if (resp.status === 401) {
        window.location.href = '/login';
        return;
      }
      const data = await resp.json().catch(() => ({}));
      if (resp.status === 409 && !replaceExisting) {
        btn.disabled = false;
        if (window.confirm(`${data.error || '该实例已存在串口连接。'}\n\n是否立即删除旧连接并重新创建？`)) {
          return createManualOCIConn(true);
        }
        setHint('oci-conns-msg', data.error || '已取消替换。', 'warn');
        await refreshOCIConns();
        return;
      }
      if (!resp.ok || data.error) {
        throw new Error(data.error || `HTTP ${resp.status}`);
      }
      const box = el('oci-conns-manual-result');
      const conn = data.connection || {};
      box.hidden = false;
      box.innerHTML = `<div class="list-item" style="flex-direction:column;align-items:stretch;">
        <strong style="color:#6ee7b7;">已创建串口连接（请保存临时私钥并在本地使用以下命令连接）</strong>
        <div class="cmd-box">${escapeHTML(conn.connectionString || '')}</div>
        <div class="config-actions" style="margin-top:8px;">
          <button class="btn" type="button" id="copy-manual-cmd-btn">复制 SSH 命令</button>
          <button class="btn btn-primary" type="button" id="download-manual-key-btn">下载对应私钥 (.pem)</button>
        </div>
      </div>`;
      el('copy-manual-cmd-btn')?.addEventListener('click', () => {
        navigator.clipboard?.writeText(conn.connectionString || '');
        setHint('oci-conns-msg', '已复制串口 SSH 命令。', 'success');
      });
      el('download-manual-key-btn')?.addEventListener('click', () => {
        const blob = new Blob([data.private_key || ''], { type: 'application/x-pem-file' });
        const a = document.createElement('a');
        a.href = URL.createObjectURL(blob);
        a.download = `oci-serial-${(state.vm?.name || 'instance').replace(/[^a-zA-Z0-9._-]/g, '_')}.pem`;
        a.click();
        URL.revokeObjectURL(a.href);
      });
      setHint('oci-conns-msg', '创建成功。', 'success');
      await refreshOCIConns();
    } catch (err) {
      setHint('oci-conns-msg', err.message, 'error');
    } finally {
      btn.disabled = false;
    }
  }

  function readFileIntoTextarea(fileInput, targetTextarea) {
    const file = fileInput.files?.[0];
    if (!file) return;
    const reader = new FileReader();
    reader.onload = () => {
      targetTextarea.value = String(reader.result || '').trim();
    };
    reader.readAsText(file);
    fileInput.value = '';
  }

  async function bootstrap() {
    initTerminal();
    const qs = new URLSearchParams();
    if (!state.isCustom) {
      qs.set('provider', state.provider);
      qs.set('account', state.account);
      qs.set('vm', state.vmID);
    }

    try {
      const data = await apiRequest(`/api/terminal/bootstrap${qs.toString() ? '?' + qs.toString() : ''}`);
      state.sshSettings = data.ssh_settings || { allow_custom_targets: false, allow_private_targets: false };
      state.keys = Array.isArray(data.keys) ? data.keys : [];
      state.proxies = Array.isArray(data.proxies) ? data.proxies : [];
      state.customProfiles = Array.isArray(data.custom_profiles) ? data.custom_profiles : [];
      state.vm = data.vm || null;
      state.savedProfile = data.saved_profile || null;

      populateProxySelects();
      populateSavedKeysSelect();
      populateCustomProfilesSelect();

      if (state.isCustom) {
        el('term-provider-pill').textContent = 'CUSTOM SSH';
        document.title = '自定义 SSH 终端 · 多云 VM 管理面板';
        el('term-title').textContent = '自定义 SSH 终端';
        el('term-subtitle').textContent = state.sshSettings.allow_private_targets
          ? '允许公网与私网/本机目标（云元数据始终拦截）'
          : '仅允许公网 IP / 域名（自动拦截私网、本机与元数据地址）';
        el('vm-ip-field').hidden = true;
        el('custom-host-bar').hidden = false;
        el('term-mode-tabs').hidden = true;
        el('open-vault-btn').hidden = false;
        el('oci-reset-btn').hidden = true;
        el('oci-conns-btn').hidden = true;
        if (!state.sshSettings.allow_custom_targets) {
          el('custom-disabled-banner').hidden = false;
          el('ssh-connect-btn').disabled = true;
          el('ssh-save-profile-btn').disabled = true;
        }
        if (state.initialProfileID) {
          const matched = state.customProfiles.find((p) => p.id === state.initialProfileID);
          if (matched) {
            state.selectedCustomProfileID = matched.id;
            populateCustomProfilesSelect();
            applyProfileToForm(matched);
          }
        } else {
          restoreSessionStorageDraft();
        }
        switchMode('ssh');
      } else if (state.isSerialPage) {
        const vm = state.vm;
        const provPill = el('term-provider-pill');
        provPill.textContent = 'OCI SERIAL';
        provPill.className = 'provider-pill oci';
        const title = vm?.name || state.vmID;
        document.title = `${title} · OCI 串口控制台`;
        el('term-title').textContent = `${title} · 串口控制台`;
        el('term-subtitle').textContent = vm
          ? `oci/${state.account} · 状态: ${vm.status || '-'} · 实例 ID: ${state.vmID}`
          : data.vm_error || `oci/${state.account}/${state.vmID}`;

        el('term-mode-tabs').hidden = false;
        el('open-vault-btn').hidden = true;
        el('oci-reset-btn').hidden = false;
        el('oci-conns-btn').hidden = false;
        if (data.vm_error) {
          setHint('serial-hint', data.vm_error, 'error');
        }
        switchMode(state.mode);
      } else {
        const vm = state.vm;
        const provPill = el('term-provider-pill');
        provPill.textContent = (state.provider || 'VM').toUpperCase();
        provPill.className = `provider-pill ${state.provider}`;
        const title = vm?.name || state.vmID;
        document.title = `${title} · WebSSH 终端`;
        el('term-title').textContent = title;
        el('term-subtitle').textContent = vm
          ? `${state.provider}/${state.account} · IPv4: ${vm.ipv4 || '无'} · IPv6: ${vm.ipv6 || '无'}`
          : data.vm_error || `${state.provider}/${state.account}/${state.vmID}`;

        // Pure WebSSH view: never mix OCI serial controls here.
        el('term-mode-tabs').hidden = true;
        el('open-vault-btn').hidden = false;
        el('oci-reset-btn').hidden = true;
        el('oci-conns-btn').hidden = true;

        // Populate VM IP choices
        const ipSel = el('ssh-ip-pref');
        const opts = ['<option value="auto">自动优先 IPv4</option>'];
        if (vm?.ipv4) opts.push(`<option value="ipv4">IPv4 (${escapeHTML(vm.ipv4)})</option>`);
        if (vm?.ipv6) opts.push(`<option value="ipv6">IPv6 (${escapeHTML(vm.ipv6)})</option>`);
        ipSel.innerHTML = opts.join('');

        if (vm?.default_username) {
          el('ssh-username').value = vm.default_username;
        }
        if (vm?.default_proxy_id && el('ssh-proxy')) {
          el('ssh-proxy').value = vm.default_proxy_id;
        }

        if (state.savedProfile) {
          applyProfileToForm(state.savedProfile);
        } else {
          restoreSessionStorageDraft();
        }
        if (data.vm_error) {
          setHint('ssh-config-msg', data.vm_error, 'error');
        }
        switchMode('ssh');
      }
    } catch (err) {
      setHint('ssh-config-msg', '初始化终端失败: ' + err.message, 'error');
      setStatus('error', '加载失败');
    }
  }

  function bindEvents() {
    document.querySelectorAll('#term-mode-tabs .mode-tab').forEach((btn) => {
      btn.addEventListener('click', () => {
        if (state.connected && btn.dataset.mode !== state.mode) {
          if (!window.confirm('切换模式将断开当前终端连接，是否继续？')) return;
          disconnectWS();
        }
        switchMode(btn.dataset.mode);
      });
    });

    el('toggle-panel-btn')?.addEventListener('click', () => {
      const target = state.mode === 'serial' ? el('serial-config-panel') : el('ssh-config-panel');
      if (target) {
        target.hidden = !target.hidden;
        setTimeout(() => fitTerminal(), 50);
      }
    });

    el('font-dec-btn')?.addEventListener('click', () => {
      state.fontSize = Math.max(11, state.fontSize - 1);
      if (state.term) {
        state.term.options.fontSize = state.fontSize;
        fitTerminal();
      }
    });

    el('font-inc-btn')?.addEventListener('click', () => {
      state.fontSize = Math.min(22, state.fontSize + 1);
      if (state.term) {
        state.term.options.fontSize = state.fontSize;
        fitTerminal();
      }
    });

    el('disconnect-btn')?.addEventListener('click', () => disconnectWS());
    el('ssh-auth-type')?.addEventListener('change', syncAuthTypeUI);
    el('ssh-connect-btn')?.addEventListener('click', connectSSH);
    el('ssh-save-profile-btn')?.addEventListener('click', async () => {
      try {
        await saveCurrentProfileToServer(false);
      } catch (err) {
        setHint('ssh-config-msg', err.message, 'error');
      }
    });
    el('ssh-clear-saved-btn')?.addEventListener('click', clearSavedProfile);

    el('ssh-key-upload-btn')?.addEventListener('click', () => el('ssh-key-file').click());
    el('ssh-key-file')?.addEventListener('change', () => readFileIntoTextarea(el('ssh-key-file'), el('ssh-private-key')));

    el('custom-profile-select')?.addEventListener('change', (e) => {
      state.selectedCustomProfileID = e.target.value;
      el('delete-custom-profile-btn').disabled = !state.selectedCustomProfileID;
      const prof = state.customProfiles.find((p) => p.id === state.selectedCustomProfileID) || null;
      if (prof) {
        applyProfileToForm(prof);
      } else {
        el('custom-label-input').value = '';
        el('custom-host-input').value = '';
        applyProfileToForm(null);
        el('ssh-save-mode').value = 'none';
      }
    });
    el('delete-custom-profile-btn')?.addEventListener('click', clearSavedProfile);

    // OCI serial & history
    el('serial-connect-btn')?.addEventListener('click', connectOCISerial);
    el('serial-send-enter-btn')?.addEventListener('click', () => {
      if (state.ws && state.ws.readyState === WebSocket.OPEN) {
        state.ws.send(JSON.stringify({ type: 'input', data: '\r' }));
        state.term?.focus();
      }
    });
    el('oci-reset-btn')?.addEventListener('click', triggerOCIReset);
    el('oci-conns-btn')?.addEventListener('click', openOCIConnsModal);
    el('serial-manage-conns-btn')?.addEventListener('click', openOCIConnsModal);
    el('oci-conns-close')?.addEventListener('click', () => (el('oci-conns-modal').hidden = true));
    el('oci-conns-refresh-btn')?.addEventListener('click', refreshOCIConns);
    el('oci-conns-create-btn')?.addEventListener('click', () => createManualOCIConn(false));
    el('oci-conns-list')?.addEventListener('click', async (e) => {
      const copyBtn = e.target.closest('[data-copy-cmd]');
      if (copyBtn) {
        navigator.clipboard?.writeText(copyBtn.getAttribute('data-copy-cmd') || '');
        setHint('oci-conns-msg', '已复制命令。', 'success');
        return;
      }
      const delBtn = e.target.closest('[data-del-ociconn]');
      if (delBtn) {
        const id = delBtn.getAttribute('data-del-ociconn');
        if (!window.confirm('确定删除该 OCI 串口连接吗？')) return;
        delBtn.disabled = true;
        setHint('oci-conns-msg', '正在删除并等待 OCI 彻底终止该串口连接...');
        try {
          await apiRequest(
            `/api/vm/oci/${encodeURIComponent(state.account)}/${encodeURIComponent(state.vmID)}/console-connections/${encodeURIComponent(id)}`,
            { method: 'DELETE' }
          );
          setHint('oci-conns-msg', '旧串口连接已彻底终止，现在可以新建连接。', 'success');
          await refreshOCIConns();
        } catch (err) {
          delBtn.disabled = false;
          setHint('oci-conns-msg', err.message, 'error');
        }
      }
    });

    el('history-refresh-btn')?.addEventListener('click', loadOCIConsoleHistory);
    el('history-filter-input')?.addEventListener('input', renderFilteredHistory);
    el('history-copy-btn')?.addEventListener('click', () => {
      navigator.clipboard?.writeText(state.rawHistoryText || '');
      el('history-meta').textContent = '已复制全部启动日志到剪贴板';
    });
    el('history-download-btn')?.addEventListener('click', () => {
      const blob = new Blob([state.rawHistoryText || ''], { type: 'text/plain;charset=utf-8' });
      const a = document.createElement('a');
      a.href = URL.createObjectURL(blob);
      a.download = `oci-console-${(state.vm?.name || 'instance').replace(/[^a-zA-Z0-9._-]/g, '_')}.log`;
      a.click();
      URL.revokeObjectURL(a.href);
    });

    // Vault modal
    el('open-vault-btn')?.addEventListener('click', openVaultModal);
    el('quick-add-key-btn')?.addEventListener('click', openVaultModal);
    el('vault-modal-close')?.addEventListener('click', () => (el('vault-modal').hidden = true));
    el('vault-key-upload-btn')?.addEventListener('click', () => el('vault-key-file').click());
    el('vault-key-file')?.addEventListener('change', () => readFileIntoTextarea(el('vault-key-file'), el('vault-key-private')));
    el('vault-key-save-btn')?.addEventListener('click', saveVaultKey);
    el('vault-keys-list')?.addEventListener('click', async (e) => {
      const useBtn = e.target.closest('[data-use-key-id]');
      if (useBtn) {
        el('ssh-auth-type').value = 'saved_key';
        el('ssh-saved-key').value = useBtn.getAttribute('data-use-key-id');
        syncAuthTypeUI();
        el('vault-modal').hidden = true;
        return;
      }
      const delBtn = e.target.closest('[data-del-key-id]');
      if (delBtn) {
        const id = delBtn.getAttribute('data-del-key-id');
        if (!window.confirm('确定从密钥库删除此私钥吗？')) return;
        try {
          await apiRequest(`/api/terminal/keys/${encodeURIComponent(id)}`, { method: 'DELETE' });
          await refreshVaultKeys();
          setHint('vault-modal-msg', '已删除密钥。', 'success');
        } catch (err) {
          setHint('vault-modal-msg', err.message, 'error');
        }
      }
    });

    window.addEventListener('beforeunload', () => disconnectWS(true));
  }

  document.addEventListener('DOMContentLoaded', () => {
    bindEvents();
    syncAuthTypeUI();
    bootstrap();
  });
})();
