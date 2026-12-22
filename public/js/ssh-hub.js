(() => {
  'use strict';

  const state = {
    initialized: false,
    activeTab: 'hosts', // 'hosts' | 'keys' | 'security'
    accounts: [],
    selectedAccountKey: '',
    vms: [],
    loadingVMs: false,
    savedProfiles: [],
    keys: [],
    sshSettings: {
      allow_custom_targets: false,
      allow_private_targets: false,
      auth_enabled: false,
    },
  };

  function el(id) {
    return document.getElementById(id);
  }

  function esc(str) {
    return String(str ?? '')
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#39;');
  }

  function showMsg(id, text, isError = false) {
    const box = el(id);
    if (!box) return;
    box.textContent = text || '';
    box.className = 'form-message' + (text ? (isError ? ' error' : ' success') : '');
  }

  async function api(url, options = {}) {
    const opts = {
      credentials: 'same-origin',
      headers: {
        'Content-Type': 'application/json',
        ...(options.headers || {}),
      },
      ...options,
    };
    const resp = await fetch(url, opts);
    if (resp.status === 401) {
      window.location.href = '/login';
      throw new Error('未登录或会话已过期');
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

  function accountKey(provider, account) {
    return `${String(provider || '').toLowerCase()}/${account || ''}`;
  }

  function openVMSSHTab(provider, account, vmID) {
    const q = new URLSearchParams({
      mode: 'ssh',
      provider: String(provider || '').toLowerCase(),
      account: String(account || ''),
      vm: String(vmID || ''),
    });
    window.open(`/terminal?${q.toString()}`, '_blank', 'noopener');
  }

  function openCustomSSHTab(profileID = '') {
    const q = new URLSearchParams({ mode: 'custom' });
    if (profileID) q.set('profile', profileID);
    window.open(`/terminal?${q.toString()}`, '_blank', 'noopener');
  }

  function switchTab(tab) {
    state.activeTab = tab;
    document.querySelectorAll('#ssh-workspace-tabs .oci-ws-tab').forEach((btn) => {
      btn.classList.toggle('active', btn.dataset.sshTab === tab);
    });
    ['hosts', 'keys', 'security'].forEach((name) => {
      const pane = el(`ssh-tab-${name}`);
      if (pane) pane.hidden = name !== tab;
    });
    if (tab === 'hosts') {
      refreshHostsMetadata();
    } else if (tab === 'keys') {
      loadKeys();
    } else if (tab === 'security') {
      loadSecuritySettings();
    }
  }

  function initOnce() {
    if (state.initialized) return;
    state.initialized = true;

    document.querySelectorAll('#ssh-workspace-tabs .oci-ws-tab').forEach((btn) => {
      btn.addEventListener('click', () => switchTab(btn.dataset.sshTab || 'hosts'));
    });

    el('ssh-hub-refresh-btn')?.addEventListener('click', () => loadSSHHub(true));
    el('ssh-hub-open-custom-btn')?.addEventListener('click', () => openCustomSSHTab());
    el('ssh-hub-goto-security-btn')?.addEventListener('click', () => switchTab('security'));

    el('ssh-hub-account-pills')?.addEventListener('click', (e) => {
      const pill = e.target.closest('[data-ssh-acc-key]');
      if (!pill) return;
      selectAccount(pill.getAttribute('data-ssh-acc-key') || '');
    });

    el('ssh-hub-vm-reload-btn')?.addEventListener('click', () => {
      if (state.selectedAccountKey) selectAccount(state.selectedAccountKey);
    });

    el('ssh-hub-vm-list')?.addEventListener('click', (e) => {
      const btn = e.target.closest('[data-ssh-connect-vm]');
      if (!btn) return;
      openVMSSHTab(
        btn.getAttribute('data-provider'),
        btn.getAttribute('data-account'),
        btn.getAttribute('data-ssh-connect-vm')
      );
    });

    el('ssh-hub-saved-vms')?.addEventListener('click', async (e) => {
      const connBtn = e.target.closest('[data-saved-vm-connect]');
      if (connBtn) {
        openVMSSHTab(
          connBtn.getAttribute('data-provider'),
          connBtn.getAttribute('data-account'),
          connBtn.getAttribute('data-saved-vm-connect')
        );
        return;
      }
      const delBtn = e.target.closest('[data-del-profile-id]');
      if (delBtn) {
        await deleteProfile(delBtn.getAttribute('data-del-profile-id'));
      }
    });

    el('ssh-hub-custom-list')?.addEventListener('click', async (e) => {
      const connBtn = e.target.closest('[data-custom-connect-id]');
      if (connBtn) {
        openCustomSSHTab(connBtn.getAttribute('data-custom-connect-id'));
        return;
      }
      const delBtn = e.target.closest('[data-del-profile-id]');
      if (delBtn) {
        await deleteProfile(delBtn.getAttribute('data-del-profile-id'));
      }
    });

    // Keys tab
    el('ssh-hub-key-upload-btn')?.addEventListener('click', () => el('ssh-hub-key-file')?.click());
    el('ssh-hub-key-file')?.addEventListener('change', (e) => {
      const file = e.target.files?.[0];
      if (!file) return;
      const reader = new FileReader();
      reader.onload = () => {
        if (el('ssh-hub-key-private')) el('ssh-hub-key-private').value = String(reader.result || '').trim();
      };
      reader.readAsText(file);
      e.target.value = '';
    });
    el('ssh-hub-key-save-btn')?.addEventListener('click', saveKey);
    el('ssh-hub-keys-list')?.addEventListener('click', async (e) => {
      const delBtn = e.target.closest('[data-ssh-del-key]');
      if (!delBtn) return;
      const id = delBtn.getAttribute('data-ssh-del-key');
      if (!window.confirm('确定从服务端密钥库删除此私钥吗？')) return;
      try {
        await api(`/api/terminal/keys/${encodeURIComponent(id)}`, { method: 'DELETE' });
        await loadKeys();
        showMsg('ssh-hub-key-message', '已删除密钥。');
      } catch (err) {
        showMsg('ssh-hub-key-message', err.message, true);
      }
    });

    // Security tab
    el('ssh-allow-custom')?.addEventListener('change', syncSecurityToggleUI);
    el('ssh-settings-form')?.addEventListener('submit', saveSecuritySettings);
  }

  async function deleteProfile(id) {
    if (!id) return;
    if (!window.confirm('确定删除该已保存的 SSH 连接配置吗？')) return;
    try {
      await api(`/api/terminal/profiles/${encodeURIComponent(id)}`, { method: 'DELETE' });
      await refreshHostsMetadata();
      renderVMList();
    } catch (err) {
      alert('删除失败: ' + err.message);
    }
  }

  async function loadSSHHub(forceReloadVMs = false) {
    initOnce();
    await Promise.all([refreshHostsMetadata(), loadSecuritySettings()]);
    if (state.activeTab === 'keys') {
      await loadKeys();
    }
    if (forceReloadVMs && state.selectedAccountKey) {
      await selectAccount(state.selectedAccountKey);
    }
  }

  async function refreshHostsMetadata() {
    try {
      const [accounts, profResp, secResp] = await Promise.all([
        api('/api/accounts'),
        api('/api/terminal/profiles'),
        api('/api/settings/ssh'),
      ]);
      state.accounts = Array.isArray(accounts) ? accounts : [];
      state.savedProfiles = Array.isArray(profResp.profiles) ? profResp.profiles : [];
      state.sshSettings = {
        allow_custom_targets: Boolean(secResp.allow_custom_targets),
        allow_private_targets: Boolean(secResp.allow_private_targets),
        auth_enabled: Boolean(secResp.auth_enabled),
      };
      renderAccountPills();
      renderSavedVMs();
      renderCustomHosts();
    } catch (err) {
      const pills = el('ssh-hub-account-pills');
      if (pills) pills.innerHTML = `<div class="empty-state compact error">加载失败: ${esc(err.message)}</div>`;
    }
  }

  function renderAccountPills() {
    const wrap = el('ssh-hub-account-pills');
    if (!wrap) return;
    if (!state.accounts.length) {
      wrap.innerHTML = '<span style="font-size:12.5px;color:var(--muted);">暂无已配置云账号，请先在「系统设置 -> 云账号与配置管理」添加。</span>';
      return;
    }
    wrap.innerHTML = state.accounts
      .map((acc) => {
        const key = accountKey(acc.provider, acc.account);
        const active = key === state.selectedAccountKey ? 'active' : '';
        return `<button type="button" class="fw-pill ${active}" data-ssh-acc-key="${esc(key)}">
          <span class="badge ${esc(acc.provider)}" style="padding:1px 6px;font-size:10.5px;text-transform:uppercase;">${esc(acc.provider)}</span>
          <span>${esc(acc.account)}</span>
        </button>`;
      })
      .join('');
  }

  function findSavedVMProfile(provider, account, vmID) {
    return state.savedProfiles.find(
      (p) =>
        p.kind === 'vm' &&
        String(p.provider || '').toLowerCase() === String(provider || '').toLowerCase() &&
        p.account === account &&
        p.vm === vmID
    );
  }

  function renderSavedVMs() {
    const wrap = el('ssh-hub-saved-vms');
    const card = el('ssh-hub-saved-vms-card');
    if (!wrap || !card) return;
    const savedVMs = state.savedProfiles.filter((p) => p.kind === 'vm');
    card.hidden = savedVMs.length === 0;
    if (!savedVMs.length) return;
    wrap.innerHTML = savedVMs
      .map((p) => {
        const authLabel =
          p.auth_type === 'saved_key'
            ? '命名密钥'
            : p.auth_type === 'key'
            ? '加密私钥'
            : '加密密码';
        return `<div class="settings-account-card">
          <div class="settings-account-info">
            <div class="settings-account-title">
              <span class="badge ${esc(p.provider)}" style="text-transform:uppercase;margin-right:6px;">${esc(p.provider)}</span>
              <strong>${esc(p.account)} / ${esc(p.vm)}</strong>
            </div>
            <div class="settings-account-meta">用户: ${esc(p.username || '-')} · 端口: ${esc(p.port || 22)} · ${authLabel}${p.proxy_id ? ' · 代理: ' + esc(p.proxy_id) : ''}</div>
          </div>
          <div class="settings-account-actions">
            <button class="action-btn ssh" type="button" data-saved-vm-connect="${esc(p.vm)}" data-provider="${esc(p.provider)}" data-account="${esc(p.account)}">连接 SSH</button>
            <button class="action-btn oci-ip-btn-danger" type="button" data-del-profile-id="${esc(p.id)}">清除凭证</button>
          </div>
        </div>`;
      })
      .join('');
  }

  function renderCustomHosts() {
    const enabled = Boolean(state.sshSettings.allow_custom_targets);
    const openBtn = el('ssh-hub-open-custom-btn');
    const disabledHint = el('ssh-hub-custom-disabled');
    const listWrap = el('ssh-hub-custom-list');
    if (openBtn) openBtn.hidden = !enabled;
    if (disabledHint) disabledHint.hidden = enabled;
    if (!listWrap) return;

    if (!enabled) {
      listWrap.innerHTML = '';
      return;
    }

    const customList = state.savedProfiles.filter((p) => p.kind === 'custom');
    if (!customList.length) {
      listWrap.innerHTML = '<div class="empty-state compact">暂无已保存的自定义主机。点击右上角「新建自定义 SSH 连接」即可直连并按需加密保存。</div>';
      return;
    }

    listWrap.innerHTML = customList
      .map((p) => {
        const title = p.label ? `${p.label} (${p.host}:${p.port || 22})` : `${p.host}:${p.port || 22}`;
        const authLabel =
          p.auth_type === 'saved_key'
            ? '命名密钥'
            : p.auth_type === 'key'
            ? '加密私钥'
            : '加密密码';
        return `<div class="settings-account-card">
          <div class="settings-account-info">
            <div class="settings-account-title">
              <strong>${esc(title)}</strong>
            </div>
            <div class="settings-account-meta">用户: ${esc(p.username || '-')} · ${authLabel}${p.proxy_id ? ' · 代理: ' + esc(p.proxy_id) : ''}</div>
          </div>
          <div class="settings-account-actions">
            <button class="action-btn ssh" type="button" data-custom-connect-id="${esc(p.id)}">连接 SSH</button>
            <button class="action-btn oci-ip-btn-danger" type="button" data-del-profile-id="${esc(p.id)}">删除</button>
          </div>
        </div>`;
      })
      .join('');
  }

  async function selectAccount(key) {
    state.selectedAccountKey = key;
    renderAccountPills();
    const reloadBtn = el('ssh-hub-vm-reload-btn');
    if (reloadBtn) reloadBtn.disabled = !key;

    const listEl = el('ssh-hub-vm-list');
    if (!key) {
      state.vms = [];
      if (listEl) listEl.innerHTML = '<div class="empty-state compact">请先点击上方云账号，按需加载该账号下的实例列表。</div>';
      return;
    }

    const [provider, ...rest] = key.split('/');
    const account = rest.join('/');
    state.loadingVMs = true;
    if (listEl) listEl.innerHTML = `<div class="empty-state compact">正在加载 ${esc(provider)}/${esc(account)} 实例列表...</div>`;

    try {
      const vms = await api(`/api/vms?provider=${encodeURIComponent(provider)}&account=${encodeURIComponent(account)}`);
      state.vms = Array.isArray(vms) ? vms : [];
      renderVMList();
    } catch (err) {
      state.vms = [];
      if (listEl) listEl.innerHTML = `<div class="empty-state compact error">加载实例失败: ${esc(err.message)}</div>`;
    } finally {
      state.loadingVMs = false;
    }
  }

  function renderVMList() {
    const listEl = el('ssh-hub-vm-list');
    if (!listEl) return;
    if (!state.selectedAccountKey) {
      listEl.innerHTML = '<div class="empty-state compact">请先点击上方云账号，按需加载该账号下的实例列表。</div>';
      return;
    }
    if (!state.vms.length) {
      listEl.innerHTML = '<div class="empty-state compact">该账号下暂无实例。</div>';
      return;
    }
    const [provider, ...rest] = state.selectedAccountKey.split('/');
    const account = rest.join('/');

    listEl.innerHTML = state.vms
      .map((vm) => {
        const vmID = vm.id || vm.name || '';
        const name = vm.name || vmID;
        const ipv4 = vm.publicIP?.ipAddress && vm.publicIP.ipAddress !== '未分配' && vm.publicIP.ipAddress !== 'N/A' ? vm.publicIP.ipAddress : '无';
        const ipv6 = vm.ipv6 && vm.ipv6 !== '未分配' && vm.ipv6 !== 'N/A' ? vm.ipv6 : '无';
        const status = vm.status || 'Unknown';
        const isRunning = String(status).toLowerCase().includes('running');
        const saved = findSavedVMProfile(provider, account, vmID);
        return `<div class="settings-account-card">
          <div class="settings-account-info">
            <div class="settings-account-title">
              <strong>${esc(name)}</strong>
              <span class="status-pill ${isRunning ? 'running' : 'stopped'}" style="margin-left:8px;padding:1px 8px;font-size:11px;">${esc(status)}</span>
              ${saved ? '<span class="badge" style="margin-left:6px;">已保存加密凭证</span>' : ''}
            </div>
            <div class="settings-account-meta">IPv4: ${esc(ipv4)} · IPv6: ${esc(ipv6)} · ID: ${esc(vmID)}</div>
          </div>
          <div class="settings-account-actions">
            <button class="action-btn ssh" type="button" data-ssh-connect-vm="${esc(vmID)}" data-provider="${esc(provider)}" data-account="${esc(account)}">连接 SSH</button>
          </div>
        </div>`;
      })
      .join('');
  }

  // --- Keys Tab ---
  async function loadKeys() {
    const listEl = el('ssh-hub-keys-list');
    if (!listEl) return;
    try {
      const data = await api('/api/terminal/keys');
      state.keys = Array.isArray(data.keys) ? data.keys : [];
      if (!state.keys.length) {
        listEl.innerHTML = '<div class="empty-state compact">暂无已保存的命名 SSH 私钥。</div>';
        return;
      }
      listEl.innerHTML = state.keys
        .map(
          (k) => `<div class="settings-account-card">
          <div class="settings-account-info">
            <div class="settings-account-title">
              <strong>${esc(k.name)}</strong>
              ${k.has_passphrase ? '<span class="badge" style="margin-left:6px;">带口令</span>' : ''}
            </div>
            <div class="settings-account-meta">${esc(k.fingerprint || k.id)}${k.remark ? ' · ' + esc(k.remark) : ''}</div>
          </div>
          <div class="settings-account-actions">
            <button class="action-btn oci-ip-btn-danger" type="button" data-ssh-del-key="${esc(k.id)}">删除</button>
          </div>
        </div>`
        )
        .join('');
    } catch (err) {
      listEl.innerHTML = `<div class="empty-state compact error">加载失败: ${esc(err.message)}</div>`;
    }
  }

  async function saveKey() {
    const name = el('ssh-hub-key-name')?.value?.trim() || '';
    const remark = el('ssh-hub-key-remark')?.value?.trim() || '';
    const passphrase = el('ssh-hub-key-passphrase')?.value || '';
    const privateKey = el('ssh-hub-key-private')?.value?.trim() || '';
    if (!name || !privateKey) {
      showMsg('ssh-hub-key-message', '请填写密钥名称和私钥内容。', true);
      return;
    }
    const btn = el('ssh-hub-key-save-btn');
    if (btn) btn.disabled = true;
    try {
      await api('/api/terminal/keys', {
        method: 'POST',
        body: JSON.stringify({ name, remark, passphrase, private_key: privateKey }),
      });
      el('ssh-hub-key-name').value = '';
      el('ssh-hub-key-remark').value = '';
      el('ssh-hub-key-passphrase').value = '';
      el('ssh-hub-key-private').value = '';
      showMsg('ssh-hub-key-message', '密钥已使用 AES-256-GCM 加密保存到服务端密钥库。');
      await loadKeys();
    } catch (err) {
      showMsg('ssh-hub-key-message', err.message, true);
    } finally {
      if (btn) btn.disabled = false;
    }
  }

  // --- Security Tab ---
  function syncSecurityToggleUI() {
    const customEl = el('ssh-allow-custom');
    const privEl = el('ssh-allow-private');
    const privWrap = el('ssh-allow-private-wrap');
    const enabled = Boolean(customEl?.checked);
    if (privEl) {
      privEl.disabled = !enabled;
      if (!enabled) privEl.checked = false;
    }
    if (privWrap) {
      privWrap.style.opacity = enabled ? '1' : '0.55';
    }
  }

  async function loadSecuritySettings() {
    try {
      const data = await api('/api/settings/ssh');
      state.sshSettings = {
        allow_custom_targets: Boolean(data.allow_custom_targets),
        allow_private_targets: Boolean(data.allow_private_targets),
        auth_enabled: Boolean(data.auth_enabled),
      };
      if (el('ssh-allow-custom')) el('ssh-allow-custom').checked = state.sshSettings.allow_custom_targets;
      if (el('ssh-allow-private')) el('ssh-allow-private').checked = state.sshSettings.allow_private_targets;
      if (el('ssh-current-password-wrap')) el('ssh-current-password-wrap').hidden = !state.sshSettings.auth_enabled;
      if (el('ssh-current-password')) el('ssh-current-password').value = '';
      syncSecurityToggleUI();
      renderCustomHosts();
    } catch (err) {
      showMsg('ssh-settings-message', err.message, true);
    }
  }

  async function saveSecuritySettings(e) {
    e.preventDefault();
    const allowCustom = Boolean(el('ssh-allow-custom')?.checked);
    const allowPrivate = allowCustom && Boolean(el('ssh-allow-private')?.checked);
    const currentPassword = el('ssh-current-password')?.value || '';
    try {
      const data = await api('/api/settings/ssh', {
        method: 'POST',
        body: JSON.stringify({
          allow_custom_targets: allowCustom,
          allow_private_targets: allowPrivate,
          current_password: currentPassword,
        }),
      });
      await loadSecuritySettings();
      showMsg('ssh-settings-message', data.message || 'SSH 安全策略已保存并生效。');
    } catch (err) {
      showMsg('ssh-settings-message', err.message, true);
    }
  }

  window.sshHubModule = {
    loadSSHHub,
    switchTab,
  };
})();
