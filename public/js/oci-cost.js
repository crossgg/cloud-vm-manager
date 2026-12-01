(() => {
  'use strict';

  const PALETTE = [
    '#3b82f6',
    '#10b981',
    '#f59e0b',
    '#8b5cf6',
    '#06b6d4',
    '#ec4899',
    '#64748b',
  ];

  const state = {
    initialized: false,
    loadedAccount: '',
    lastResult: null,
    sortField: 'date',
    sortDesc: true,
    searchQuery: '',
  };

  function el(id) {
    return document.getElementById(id);
  }

  function esc(v) {
    return String(v ?? '')
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#39;');
  }

  function fmtDateInput(d) {
    const y = d.getFullYear();
    const m = String(d.getMonth() + 1).padStart(2, '0');
    const day = String(d.getDate()).padStart(2, '0');
    return `${y}-${m}-${day}`;
  }

  function fmtMoney(num, currency = 'USD', isUsage = false) {
    const val = Number(num || 0);
    if (isUsage) {
      return val >= 100 ? val.toFixed(2) : val.toFixed(4).replace(/\.?0+$/, '') || '0';
    }
    return `${val.toFixed(2)} ${currency || 'USD'}`;
  }

  function applyPresetRange(preset) {
    const now = new Date();
    const today = new Date(now.getFullYear(), now.getMonth(), now.getDate());
    let start = new Date(today);
    let end = new Date(today);
    let granularity = 'DAILY';

    switch (preset) {
      case '7d':
        start.setDate(today.getDate() - 6);
        break;
      case '30d':
        start.setDate(today.getDate() - 29);
        break;
      case 'mtd':
        start = new Date(today.getFullYear(), today.getMonth(), 1);
        break;
      case 'last_month':
        start = new Date(today.getFullYear(), today.getMonth() - 1, 1);
        end = new Date(today.getFullYear(), today.getMonth(), 0);
        break;
      case '6m':
        start = new Date(today.getFullYear(), today.getMonth() - 5, 1);
        granularity = 'MONTHLY';
        break;
      default:
        start = new Date(today.getFullYear(), today.getMonth(), 1);
    }

    if (el('oci-cost-start')) el('oci-cost-start').value = fmtDateInput(start);
    if (el('oci-cost-end')) el('oci-cost-end').value = fmtDateInput(end);
    if (el('oci-cost-granularity')) el('oci-cost-granularity').value = granularity;

    document.querySelectorAll('#oci-cost-presets .dns-filter-pill').forEach((btn) => {
      btn.classList.toggle('active', btn.getAttribute('data-cost-preset') === preset);
    });
  }

  function initCostAnalysis() {
    if (state.initialized) return;
    state.initialized = true;

    applyPresetRange('mtd');

    el('oci-cost-presets')?.addEventListener('click', (e) => {
      const btn = e.target.closest('[data-cost-preset]');
      if (!btn) return;
      applyPresetRange(btn.getAttribute('data-cost-preset'));
      queryCostAnalysis();
    });

    ['oci-cost-start', 'oci-cost-end'].forEach((id) => {
      el(id)?.addEventListener('change', () => {
        document.querySelectorAll('#oci-cost-presets .dns-filter-pill').forEach((b) => b.classList.remove('active'));
      });
    });

    ['oci-cost-granularity', 'oci-cost-groupby', 'oci-cost-querytype', 'oci-cost-service-filter'].forEach((id) => {
      el(id)?.addEventListener('change', () => queryCostAnalysis());
    });

    el('oci-cost-query-btn')?.addEventListener('click', () => queryCostAnalysis());
    el('oci-cost-export-btn')?.addEventListener('click', exportCostCSV);
    el('oci-cost-table-search')?.addEventListener('input', (e) => {
      state.searchQuery = e.target.value.trim().toLowerCase();
      renderDetailTable();
    });

    el('oci-cost-table-wrap')?.addEventListener('click', (e) => {
      const th = e.target.closest('[data-sort-col]');
      if (!th) return;
      const col = th.getAttribute('data-sort-col');
      if (state.sortField === col) {
        state.sortDesc = !state.sortDesc;
      } else {
        state.sortField = col;
        state.sortDesc = col === 'amount' || col === 'date' || col === 'quantity';
      }
      renderDetailTable();
    });
  }

  async function loadCostAnalysis(force = false) {
    initCostAnalysis();
    if (!selectedAccount || selectedAccount.provider !== 'oci') return;
    if (!force && state.loadedAccount === selectedAccount.account && state.lastResult) {
      return;
    }
    await queryCostAnalysis();
  }

  async function queryCostAnalysis() {
    if (!selectedAccount || selectedAccount.provider !== 'oci') return;
    const acc = selectedAccount.account;
    const startDate = el('oci-cost-start')?.value || '';
    const endDate = el('oci-cost-end')?.value || '';
    const granularity = el('oci-cost-granularity')?.value || 'DAILY';
    const groupBy = el('oci-cost-groupby')?.value || 'service';
    const queryType = el('oci-cost-querytype')?.value || 'COST';
    const serviceFilter = el('oci-cost-service-filter')?.value || '';

    const metaEl = el('oci-cost-meta');
    const queryBtn = el('oci-cost-query-btn');
    const exportBtn = el('oci-cost-export-btn');
    if (metaEl) metaEl.textContent = `账号：${acc} · 正在向 OCI Usage API 查询成本数据...`;
    if (queryBtn) queryBtn.disabled = true;
    if (exportBtn) exportBtn.disabled = true;

    hideSectionsForLoading();

    try {
      const qs = new URLSearchParams({
        startDate,
        endDate,
        granularity,
        queryType,
        groupBy,
        service: serviceFilter,
      });
      const data = await fetchJSON(`/api/oci/${encodeURIComponent(acc)}/cost-analysis?${qs.toString()}`);
      if (!selectedAccount || selectedAccount.account !== acc) return;

      state.loadedAccount = acc;
      state.lastResult = data;
      renderCostAnalysisResult(data);
    } catch (err) {
      const errBox = el('oci-cost-error-box');
      if (errBox) {
        errBox.hidden = false;
        errBox.innerHTML = `<span class="error">成本分析查询失败：${esc(err.message)}</span>`;
      }
      if (metaEl) metaEl.textContent = `账号：${acc} · 查询失败`;
    } finally {
      if (queryBtn) queryBtn.disabled = false;
    }
  }

  function hideSectionsForLoading() {
    el('oci-cost-policy-banner').hidden = true;
    el('oci-cost-error-box').hidden = true;
    el('oci-cost-summary').hidden = true;
    el('oci-cost-charts-wrap').hidden = true;
    el('oci-cost-table-section').hidden = true;
  }

  function renderCostAnalysisResult(data) {
    const metaEl = el('oci-cost-meta');
    if (metaEl) {
      metaEl.textContent = `账号：${data.account || '-'} | Home Region：${data.homeRegion || '-'} | 统计周期：${data.startDate} ~ ${data.endDate}`;
    }

    if (data.status === 'unauthorized') {
      renderPolicyGuideBanner(data.policyGuide, data.message);
      return;
    }

    if (data.status !== 'ok') {
      const errBox = el('oci-cost-error-box');
      if (errBox) {
        errBox.hidden = false;
        errBox.textContent = data.message || '成本分析查询异常';
      }
      return;
    }

    // Update service filter dropdown preserving selection
    const svcSelect = el('oci-cost-service-filter');
    if (svcSelect && Array.isArray(data.availableServices) && data.availableServices.length > 0 && !data.serviceFilter) {
      const currentVal = svcSelect.value;
      svcSelect.innerHTML =
        '<option value="">全部服务</option>' +
        data.availableServices.map((s) => `<option value="${esc(s)}">${esc(s)}</option>`).join('');
      svcSelect.value = currentVal;
    }

    const isUsage = data.queryType === 'USAGE';
    const isCredit = data.queryType === 'ALLCREDIT' || data.queryType === 'CREDIT' || data.queryType === 'EXPIREDCREDIT';
    const metricTitle = isUsage ? '总用量合计' : isCredit ? '赠金抵扣/变动合计' : '区间总消费';
    const avgLabel = data.granularity === 'MONTHLY' ? '月均消费' : '日均消费';

    const summaryEl = el('oci-cost-summary');
    if (summaryEl) {
      const peak = data.peakBucket;
      const top = data.topGroup;
      summaryEl.innerHTML = `
        <div class="oci-overview-card">
          <span class="stat-label">${metricTitle} (${esc(data.startDate)} ~ ${esc(data.endDate)})</span>
          <strong>${esc(isUsage ? fmtMoney(data.totalQuantity, '', true) : fmtMoney(data.totalAmount, data.currency))}</strong>
        </div>
        <div class="oci-overview-card">
          <span class="stat-label">${isUsage ? '日均/月均用量' : avgLabel} (${data.bucketCount || 0} ${data.granularity === 'MONTHLY' ? '个月' : '天'})</span>
          <strong>${esc(isUsage ? fmtMoney((data.totalQuantity || 0) / Math.max(1, data.bucketCount || 1), '', true) : fmtMoney(data.averagePerBucket, data.currency))}</strong>
        </div>
        <div class="oci-overview-card">
          <span class="stat-label">峰值日期</span>
          <strong>${peak ? esc(fmtMoney(peak.amount, data.currency, isUsage)) : '--'}</strong>
          <div style="margin-top:4px;font-size:12px;color:var(--muted);">${peak ? esc(peak.date) : '-'}</div>
        </div>
        <div class="oci-overview-card">
          <span class="stat-label">最高占比维度 (${esc(data.groupBy)})</span>
          <strong style="font-size:16px;">${top ? esc(top.name) : '暂无数据'}</strong>
          <div style="margin-top:4px;font-size:12px;color:var(--muted);">${top ? `${esc(fmtMoney(top.amount, data.currency, isUsage))} (${Number(top.sharePercent || 0).toFixed(1)}%)` : '-'}</div>
        </div>
      `;
      summaryEl.hidden = false;
    }

    renderChartAndBreakdown(data);
    renderDetailTable();

    if (el('oci-cost-export-btn')) {
      el('oci-cost-export-btn').disabled = !(data.items && data.items.length > 0);
    }
  }

  function renderPolicyGuideBanner(guide, message) {
    const banner = el('oci-cost-policy-banner');
    if (!banner) return;
    const g = guide || {
      consolePolicyUrl: 'https://cloud.oracle.com/identity/policies',
      consoleCostUrl: 'https://cloud.oracle.com/usage/cost-analysis',
      statements: [
        'allow group <你的组名> to read usage-reports in tenancy',
        'allow group <你的组名> to inspect tenancies in tenancy',
      ],
      steps: [
        '1. 打开 OCI 控制台「身份与安全 -> 策略 (Policies)」页面。',
        '2. 左侧「区间 (Compartment)」务必选择租户根区间 (root)。',
        '3. 点击「创建策略」，切换为手动编辑器并粘贴上方两条语句（替换 <你的组名>，如 Administrators）。',
      ],
    };
    const stmtText = (g.statements || []).join('\n');

    banner.innerHTML = `
      <div class="az-guide-icon"><i class="bi bi-shield-exclamation"></i></div>
      <div class="az-guide-body">
        <strong>403 / 无 OCI 成本分析读取权限 — 需在租户根区间开启 IAM Policy</strong>
        <p style="margin:6px 0 8px;">${esc(message || '当前 API Key 尚未授权读取 Usage Reports。')}</p>
        <div style="display:flex;flex-wrap:wrap;gap:8px;margin-bottom:8px;">
          <a class="secondary-btn" href="${esc(g.consolePolicyUrl)}" target="_blank" rel="noopener noreferrer" style="width:auto;min-height:32px;padding:0 12px;display:inline-flex;align-items:center;gap:6px;text-decoration:none;">
            <i class="bi bi-box-arrow-up-right"></i> 打开 OCI 策略配置页 (Policies)
          </a>
          <a class="ghost-btn" href="${esc(g.consoleCostUrl)}" target="_blank" rel="noopener noreferrer" style="width:auto;min-height:32px;padding:0 12px;display:inline-flex;align-items:center;gap:6px;text-decoration:none;">
            <i class="bi bi-bar-chart"></i> 打开 OCI 官方成本分析页
          </a>
          <button type="button" id="oci-copy-policy-btn" class="secondary-btn" style="width:auto;min-height:32px;padding:0 12px;">
            <i class="bi bi-clipboard"></i> 复制 Policy 语句
          </button>
          <button type="button" id="oci-goto-iam-btn" class="ghost-btn" style="width:auto;min-height:32px;padding:0 12px;">
            前往本面板「用户管理 / 策略」 →
          </button>
        </div>
        <pre class="oci-policy-code">${esc(stmtText)}</pre>
        <div style="font-size:12.5px;color:var(--muted);">
          ${(g.steps || []).map((s) => `<div>${esc(s)}</div>`).join('')}
        </div>
      </div>
    `;
    banner.hidden = false;

    el('oci-copy-policy-btn')?.addEventListener('click', async () => {
      try {
        await navigator.clipboard.writeText(stmtText);
        el('oci-copy-policy-btn').textContent = '已复制到剪贴板';
      } catch {
        // Ignore clipboard denial
      }
    });
    el('oci-goto-iam-btn')?.addEventListener('click', () => {
      const iamBtn = document.querySelector('#oci-workspace-tabs .oci-ws-tab[data-oci-tab="users"]');
      iamBtn?.click();
    });
  }

  function renderChartAndBreakdown(data) {
    const wrap = el('oci-cost-charts-wrap');
    const chartEl = el('oci-cost-chart');
    const legendEl = el('oci-cost-chart-legend');
    const bdEl = el('oci-cost-breakdown');
    if (!wrap || !chartEl || !bdEl) return;

    const groups = Array.isArray(data.groups) ? data.groups : [];
    const timeline = Array.isArray(data.timeline) ? data.timeline : [];
    const isUsage = data.queryType === 'USAGE';

    const topNames = groups.slice(0, 6).map((g) => g.name);
    const hasOther = groups.length > 6;
    const legendList = hasOther ? [...topNames, '其他'] : topNames;
    const colorMap = {};
    legendList.forEach((name, idx) => {
      colorMap[name] = PALETTE[idx % PALETTE.length];
    });

    if (el('oci-cost-chart-title')) {
      el('oci-cost-chart-title').textContent = `${data.granularity === 'MONTHLY' ? '月度' : '每日'}趋势 (${data.queryType})`;
    }
    if (legendEl) {
      legendEl.innerHTML = legendList
        .map(
          (name) =>
            `<span class="oci-cost-legend-item"><span class="oci-cost-legend-dot" style="background:${colorMap[name]}"></span><span>${esc(name)}</span></span>`
        )
        .join('');
    }

    if (!timeline.length) {
      chartEl.innerHTML = '<div class="empty-state compact">所选时间范围内暂无数据。</div>';
    } else {
      const maxTotal = Math.max(0.0001, ...timeline.map((pt) => Math.abs(isUsage ? pt.totalQuantity || 0 : pt.totalAmount || 0)));
      const barsHTML = timeline
        .map((pt, idx) => {
          const val = isUsage ? pt.totalQuantity || 0 : pt.totalAmount || 0;
          const totalPct = Math.min(100, Math.max(val > 0 ? 2 : 0, (Math.abs(val) / maxTotal) * 100));

          let segsHTML = '';
          if (isUsage || val <= 0) {
            segsHTML = `<div class="oci-cost-bar-seg" style="height:100%;background:${PALETTE[0]};"></div>`;
          } else {
            const byGroup = pt.byGroup || {};
            let otherSum = 0;
            const entries = [];
            Object.entries(byGroup).forEach(([gName, gAmt]) => {
              if (topNames.includes(gName)) {
                entries.push([gName, gAmt]);
              } else {
                otherSum += gAmt;
              }
            });
            if (otherSum > 0) entries.push(['其他', otherSum]);
            segsHTML = entries
              .filter(([, gAmt]) => gAmt > 0)
              .map(([gName, gAmt]) => {
                const segPct = Math.max(2, (gAmt / Math.max(0.0001, val)) * 100);
                return `<div class="oci-cost-bar-seg" style="height:${segPct.toFixed(2)}%;background:${colorMap[gName] || PALETTE[6]};"></div>`;
              })
              .join('');
          }

          return `<div class="oci-cost-bar-col" data-pt-idx="${idx}">
            <div class="oci-cost-bar-stack" style="height:${totalPct.toFixed(2)}%;">${segsHTML}</div>
          </div>`;
        })
        .join('');

      const firstDate = timeline[0]?.date || '';
      const midDate = timeline[Math.floor(timeline.length / 2)]?.date || '';
      const lastDate = timeline[timeline.length - 1]?.date || '';

      chartEl.innerHTML = `
        <div class="oci-cost-bars-area" id="oci-cost-bars-area">${barsHTML}</div>
        <div class="oci-cost-axis-labels">
          <span>${esc(firstDate)}</span>
          ${timeline.length > 4 ? `<span>${esc(midDate)}</span>` : ''}
          <span>${esc(lastDate)}</span>
        </div>
      `;

      attachChartTooltips(chartEl, timeline, data.currency, isUsage);
    }

    if (!groups.length) {
      bdEl.innerHTML = '<div class="empty-state compact">暂无分组数据。</div>';
    } else {
      bdEl.innerHTML = groups
        .map((g, idx) => {
          const color = PALETTE[Math.min(idx, PALETTE.length - 1)];
          const pct = Math.min(100, Math.max(0, Number(g.sharePercent || 0)));
          const valText = isUsage
            ? `${fmtMoney(g.quantity, '', true)} ${g.unit || ''}`
            : `${fmtMoney(g.amount, data.currency)} (${pct.toFixed(1)}%)`;
          return `<div class="oci-cost-bd-row">
            <div class="oci-cost-bd-head">
              <span class="oci-cost-bd-name" title="${esc(g.name)}">${esc(g.name)}</span>
              <span class="oci-cost-bd-val">${esc(valText)}</span>
            </div>
            <div class="oci-cost-bd-track">
              <div class="oci-cost-bd-fill" style="width:${pct.toFixed(1)}%;background:${color};"></div>
            </div>
          </div>`;
        })
        .join('');
    }

    wrap.hidden = false;
  }

  function attachChartTooltips(chartEl, timeline, currency, isUsage) {
    let tooltip = el('oci-cost-floating-tooltip');
    if (!tooltip) {
      tooltip = document.createElement('div');
      tooltip.id = 'oci-cost-floating-tooltip';
      tooltip.className = 'oci-cost-tooltip';
      tooltip.hidden = true;
      document.body.appendChild(tooltip);
    }

    const area = chartEl.querySelector('#oci-cost-bars-area');
    if (!area) return;

    area.addEventListener('mousemove', (e) => {
      const col = e.target.closest('[data-pt-idx]');
      if (!col) {
        tooltip.hidden = true;
        return;
      }
      const idx = parseInt(col.getAttribute('data-pt-idx'), 10);
      const pt = timeline[idx];
      if (!pt) return;

      const rows = Object.entries(pt.byGroup || {})
        .sort((a, b) => b[1] - a[1])
        .slice(0, 6)
        .map(([k, v]) => `<div style="display:flex;justify-content:space-between;gap:12px;"><span>${esc(k)}</span><strong>${esc(fmtMoney(v, currency, isUsage))}</strong></div>`)
        .join('');

      tooltip.innerHTML = `
        <div style="font-weight:700;margin-bottom:6px;border-bottom:1px solid var(--panel-border);padding-bottom:4px;">${esc(pt.date)}</div>
        ${rows || '<div style="color:var(--muted);">0 消费</div>'}
        <div style="margin-top:6px;padding-top:4px;border-top:1px solid var(--panel-border);display:flex;justify-content:space-between;">
          <span>合计</span>
          <strong>${esc(isUsage ? fmtMoney(pt.totalQuantity, '', true) : fmtMoney(pt.totalAmount, currency))}</strong>
        </div>
      `;
      tooltip.hidden = false;
      const x = Math.min(window.innerWidth - 260, e.clientX + 14);
      const y = Math.max(12, e.clientY - 24);
      tooltip.style.left = `${x}px`;
      tooltip.style.top = `${y}px`;
    });

    area.addEventListener('mouseleave', () => {
      tooltip.hidden = true;
    });
  }

  function renderDetailTable() {
    const sec = el('oci-cost-table-section');
    const wrap = el('oci-cost-table-wrap');
    const countEl = el('oci-cost-row-count');
    const data = state.lastResult;
    if (!sec || !wrap || !data || data.status !== 'ok') return;

    const q = state.searchQuery;
    let items = Array.isArray(data.items) ? [...data.items] : [];
    if (q) {
      items = items.filter((it) => {
        const hay = `${it.date} ${it.group} ${it.service || ''} ${it.skuName || ''} ${it.region || ''} ${it.compartmentName || ''} ${it.resourceId || ''}`.toLowerCase();
        return hay.includes(q);
      });
    }

    const dir = state.sortDesc ? -1 : 1;
    items.sort((a, b) => {
      switch (state.sortField) {
        case 'group':
          return dir * String(a.group || '').localeCompare(String(b.group || ''));
        case 'quantity':
          return dir * ((a.quantity || 0) - (b.quantity || 0));
        case 'amount':
          return dir * ((a.amount || 0) - (b.amount || 0));
        case 'date':
        default:
          if (a.date !== b.date) return dir * String(a.date || '').localeCompare(String(b.date || ''));
          return -1 * ((a.amount || 0) - (b.amount || 0));
      }
    });

    if (countEl) countEl.textContent = String(items.length);
    sec.hidden = false;

    if (!items.length) {
      wrap.innerHTML = '<div class="empty-state compact">暂无匹配的明细记录。</div>';
      return;
    }

    const sortArrow = (col) => (state.sortField === col ? (state.sortDesc ? ' ↓' : ' ↑') : '');
    const rowsHTML = items
      .slice(0, 500)
      .map(
        (it) => `<tr>
          <td class="dns-mono-cell">${esc(it.date)}</td>
          <td>${esc(it.group || '-')}</td>
          <td>${esc(it.service || '-')}</td>
          <td class="dns-mono-cell">${esc(fmtMoney(it.quantity, '', true))}${it.unit ? ` <span style="color:var(--muted);font-size:11px;">${esc(it.unit)}</span>` : ''}</td>
          <td class="dns-mono-cell"><strong>${esc(fmtMoney(it.amount, it.currency || data.currency))}</strong></td>
        </tr>`
      )
      .join('');

    const capNote = items.length > 500 ? `<div style="padding:8px 12px;font-size:12px;color:var(--muted);">当前页面展示前 500 条，共 ${items.length} 条；点击「导出 CSV」可下载全量明细。</div>` : '';
    wrap.innerHTML = `
      <table class="dns-records-table">
        <thead>
          <tr>
            <th style="cursor:pointer;" data-sort-col="date">日期${sortArrow('date')}</th>
            <th style="cursor:pointer;" data-sort-col="group">分组 (${esc(data.groupBy)})${sortArrow('group')}</th>
            <th>服务</th>
            <th style="cursor:pointer;" data-sort-col="quantity">用量${sortArrow('quantity')}</th>
            <th style="cursor:pointer;" data-sort-col="amount">费用${sortArrow('amount')}</th>
          </tr>
        </thead>
        <tbody>${rowsHTML}</tbody>
      </table>
      ${capNote}
    `;
  }

  function exportCostCSV() {
    const data = state.lastResult;
    if (!data || !Array.isArray(data.items) || !data.items.length) return;

    const headers = ['Date', 'Group', 'Service', 'Region', 'Compartment', 'SKU', 'ResourceID', 'Quantity', 'Unit', 'Amount', 'Currency'];
    const csvEscape = (v) => `"${String(v ?? '').replace(/"/g, '""')}"`;
    const lines = [headers.join(',')];
    data.items.forEach((it) => {
      lines.push(
        [
          it.date,
          it.group,
          it.service,
          it.region,
          it.compartmentName,
          it.skuName,
          it.resourceId,
          it.quantity,
          it.unit,
          it.amount,
          it.currency || data.currency,
        ]
          .map(csvEscape)
          .join(',')
      );
    });

    const blob = new Blob(['\uFEFF' + lines.join('\r\n')], { type: 'text/csv;charset=utf-8;' });
    const url = URL.createObjectURL(blob);
    const a = document.createElement('a');
    a.href = url;
    a.download = `oci-cost-${data.account}-${data.startDate}_${data.endDate}.csv`;
    document.body.appendChild(a);
    a.click();
    document.body.removeChild(a);
    URL.revokeObjectURL(url);
  }

  window.ociCostModule = {
    loadCostAnalysis,
    queryCostAnalysis,
  };
})();
