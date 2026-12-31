(() => {
  'use strict';

  /* ---------------------------------------------------------------- state */
  const state = {
    version: '',
    setupRequired: true,
    authenticated: false,
    view: 'dashboard',
    overview: null,
    tasks: [],
    snapshot: '',
    modalStack: [],
    pollTimer: null,
    pollInFlight: false,
  };

  const $ = (selector, root = document) => root.querySelector(selector);

  const ICONS = {
    dashboard: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="3" width="7" height="7" rx="1.5"/><rect x="14" y="3" width="7" height="7" rx="1.5"/><rect x="3" y="14" width="7" height="7" rx="1.5"/><rect x="14" y="14" width="7" height="7" rx="1.5"/></svg>',
    tasks: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M4 5.5h16M4 12h16M4 18.5h9"/><circle cx="18.5" cy="18.5" r="2.5"/><path d="M18.5 17.2v2.2l1.4.9"/></svg>',
    activity: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M3 12h4l2.5-7 5 14 2.5-7h4"/></svg>',
    clock: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="9"/><path d="M12 7v5l3.5 2"/></svg>',
    history: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M4 12a8 8 0 1 0 2.3-5.6L4 8.7"/><path d="M4 4v5h5"/><path d="M12 8v4l3 2"/></svg>',
    plus: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.1" stroke-linecap="round"><path d="M12 5v14M5 12h14"/></svg>',
    play: '<svg viewBox="0 0 24 24" fill="currentColor"><path d="M8 5.5v13l11-6.5L8 5.5Z"/></svg>',
    refresh: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.9" stroke-linecap="round" stroke-linejoin="round"><path d="M20 7v5h-5"/><path d="M4.5 17v-5h5"/><path d="M6.3 9a7 7 0 0 1 11.5-1.8L20 12M4 12l2.2 4.8A7 7 0 0 0 17.7 15"/></svg>',
    qr: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M4 4h6v6H4zM14 4h6v6h-6zM4 14h6v6H4z"/><path d="M15 14h2v2h-2zM19 14v2M15 19h3M19 18v2M21 21h-1"/></svg>',
    folder: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linejoin="round"><path d="M3 6.5A1.5 1.5 0 0 1 4.5 5h5l2 2.5h8A1.5 1.5 0 0 1 21 9v8.5a1.5 1.5 0 0 1-1.5 1.5h-15A1.5 1.5 0 0 1 3 17.5v-11Z"/></svg>',
    info: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="9"/><path d="M12 11v5M12 7.5v.2"/></svg>',
    alert: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M10.3 4.4 2.7 17.5A1.8 1.8 0 0 0 4.3 20h15.4a1.8 1.8 0 0 0 1.6-2.5L13.7 4.4a2 2 0 0 0-3.4 0Z"/><path d="M12 9v4M12 16.5v.2"/></svg>',
    film: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.7" stroke-linecap="round" stroke-linejoin="round"><rect x="3" y="4" width="18" height="16" rx="2.5"/><path d="M8 4v16M16 4v16M3 9h5M3 15h5M16 9h5M16 15h5"/></svg>',
    logout: '<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M10 4H6a2 2 0 0 0-2 2v12a2 2 0 0 0 2 2h4"/><path d="M15 8l4 4-4 4M19 12H9"/></svg>',
  };

  function icon(name, className = '') {
    const span = document.createElement('span');
    span.className = ('icon-wrap ' + className).trim();
    span.setAttribute('aria-hidden', 'true');
    span.innerHTML = ICONS[name] || '';
    return span;
  }

  function appendChildren(node, children) {
    for (const child of children) {
      if (child === null || child === undefined || child === false) continue;
      if (Array.isArray(child)) appendChildren(node, child);
      else if (child instanceof Node) node.appendChild(child);
      else node.appendChild(document.createTextNode(String(child)));
    }
  }

  function h(tag, attrs, ...children) {
    const node = document.createElement(tag);
    if (attrs) {
      for (const [key, value] of Object.entries(attrs)) {
        if (value === null || value === undefined || value === false) continue;
        if (key === 'class') node.className = value;
        else if (key === 'text') node.textContent = value;
        else if (key === 'value') node.value = value;
        else if (key === 'checked' || key === 'disabled' || key === 'selected') node[key] = Boolean(value);
        else if (key.startsWith('on') && typeof value === 'function') node.addEventListener(key.slice(2).toLowerCase(), value);
        else if (key === 'dataset') Object.assign(node.dataset, value);
        else node.setAttribute(key, value === true ? '' : String(value));
      }
    }
    appendChildren(node, children);
    return node;
  }

  function spinner() {
    return h('span', { class: 'spinner', 'aria-hidden': 'true' });
  }

  /* ---------------------------------------------------------------- utilities */
  const STATUS_LABELS = { running: '运行中', success: '成功', partial: '部分完成', failed: '失败', canceled: '已取消' };
  const TRIGGER_LABELS = { manual: '手动', schedule: '定时' };

  function fmtDateTime(value, fallback = '—') {
    if (!value) return fallback;
    const d = new Date(value);
    if (Number.isNaN(d.getTime())) return fallback;
    return d.toLocaleString('zh-CN', { year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hour12: false });
  }

  function fmtTime(value, fallback = '—') {
    if (!value) return fallback;
    const d = new Date(value);
    if (Number.isNaN(d.getTime())) return fallback;
    return d.toLocaleTimeString('zh-CN', { hour12: false });
  }

  function fmtBytes(n) {
    if (!Number.isFinite(n) || n <= 0) return '0 B';
    if (n < 1024) return `${n} B`;
    const units = ['KB', 'MB', 'GB', 'TB'];
    let v = n;
    let i = -1;
    do { v /= 1024; i++; } while (v >= 1024 && i < units.length - 1);
    return `${v >= 10 ? v.toFixed(1) : v.toFixed(2)} ${units[i]}`;
  }

  function fmtDuration(start, finished) {
    if (!start) return '—';
    const end = finished ? new Date(finished).getTime() : Date.now();
    const s = Math.max(0, Math.round((end - new Date(start).getTime()) / 1000));
    if (s < 1) return '<1 秒';
    if (s < 60) return `${s} 秒`;
    const m = Math.floor(s / 60);
    const r = s % 60;
    if (m < 60) return `${m} 分 ${r} 秒`;
    const h = Math.floor(m / 60);
    return `${h} 小时 ${m % 60} 分`;
  }

  function statusBadge(status) {
    if (status === 'running') return h('span', { class: 'status-badge running' }, spinner(), STATUS_LABELS.running);
    return h('span', { class: `status-badge ${status || 'muted'}` }, STATUS_LABELS[status] || status || '未知');
  }

  function metricValue(v) {
    return h('b', {}, String(v ?? 0));
  }

  function runCounts(counts, short = false) {
    const c = counts || {};
    const strm = h('span', {}, 'STRM 写入 ', metricValue(c.strm_written), ' / 未变 ', metricValue(c.strm_unchanged), ' / 清理 ', metricValue(c.strm_removed));
    const side = h('span', {}, short ? '旁挂 ' : '旁挂 下载 ', metricValue(c.sidecars_downloaded), ' / 未变 ', metricValue(c.sidecars_unchanged), ' / 清理 ', metricValue(c.sidecars_removed));
    const parts = [strm, side];
    if (c.errors) parts.push(h('span', { class: 'text-danger' }, '错误 ', metricValue(c.errors)));
    if (c.warnings) parts.push(h('span', {}, '警告 ', metricValue(c.warnings)));
    return h('div', { class: 'run-counts' }, parts);
  }

  /* ---------------------------------------------------------------- toast + api */
  let els = null;

  function toast(message, type = 'info', timeout = 4800) {
    if (!els || !els.toastRoot) return;
    const node = h('div', { class: `toast ${type}`, role: 'status' }, message);
    els.toastRoot.appendChild(node);
    const ttl = type === 'error' ? Math.max(timeout, 6500) : timeout;
    window.setTimeout(() => {
      node.classList.add('leaving');
      window.setTimeout(() => node.remove(), 220);
    }, ttl);
  }

  class ApiError extends Error {
    constructor(message, status) {
      super(message);
      this.name = 'ApiError';
      this.status = status;
    }
  }

  async function api(path, options = {}) {
    const init = { method: options.method || 'GET', headers: {}, credentials: 'same-origin' };
    if (options.body !== undefined) {
      init.headers['Content-Type'] = 'application/json';
      init.body = JSON.stringify(options.body);
    }
    let response;
    try {
      response = await fetch(path, init);
    } catch (e) {
      throw new ApiError('无法连接服务器，请确认服务正在运行', 0);
    }
    const text = await response.text();
    let data = null;
    if (text) {
      try { data = JSON.parse(text); } catch (e) { data = null; }
    }
    if (!response.ok) {
      if (response.status === 401 && !options.skipAuthRedirect) handleUnauthorized();
      const message = data && typeof data.error === 'string' ? data.error : `请求失败（HTTP ${response.status}）`;
      throw new ApiError(message, response.status);
    }
    return data;
  }

  /* ---------------------------------------------------------------- auth screen */
  function showAuth(mode, message = '') {
    state.authenticated = false;
    closeAllModals();
    if (els.appShell) els.appShell.classList.add('hidden');
    if (els.authScreen) els.authScreen.classList.remove('hidden');
    renderAuth(mode, message);
    document.title = mode === 'setup' ? '初始化 · Cloud STRM' : '登录 · Cloud STRM';
  }

  function renderAuth(mode, message) {
    const copy = els.authCopy;
    const form = els.authForm;
    copy.replaceChildren();
    form.replaceChildren();
    form.removeAttribute('data-mode');

    if (mode === 'offline') {
      copy.append(
        h('h1', { id: 'auth-title' }, '无法连接 Cloud STRM'),
        h('p', {}, '管理服务暂时没有响应。请确认容器正在运行，然后再试一次。')
      );
      form.append(
        h('div', { class: 'form-error show', role: 'alert' }, message || '连接失败'),
        h('button', { type: 'button', class: 'btn primary', onclick: () => boot() }, '重试连接')
      );
      return;
    }

    const setup = mode === 'setup';
    copy.append(
      h('h1', { id: 'auth-title' }, setup ? '欢迎使用 Cloud STRM' : '欢迎回来'),
      h('p', {}, setup ? '首次启动，请先创建管理员密码。它只用于登录这个管理台，请妥善保存。' : '登录管理台，查看夸克TV任务、执行记录和生成结果。')
    );

    const errorBox = h('div', { class: 'form-error', role: 'alert' });
    if (message) { errorBox.textContent = message; errorBox.classList.add('show'); }

    const password = h('input', { class: 'input', id: 'auth-password', name: 'password', type: 'password', autocomplete: setup ? 'new-password' : 'current-password', placeholder: setup ? '至少 8 个字符' : '输入管理员密码', required: true });
    const passwordField = h('div', { class: 'field' }, h('label', { class: 'field-label', for: 'auth-password' }, setup ? '管理员密码' : '管理员密码'), password);

    let confirmField = null;
    let confirmInput = null;
    if (setup) {
      confirmInput = h('input', { class: 'input', id: 'auth-confirm', name: 'confirm', type: 'password', autocomplete: 'new-password', placeholder: '再次输入密码', required: true });
      confirmField = h('div', { class: 'field' }, h('label', { class: 'field-label', for: 'auth-confirm' }, '确认密码'), confirmInput);
    }

    const submit = h('button', { type: 'submit', class: 'btn primary' }, setup ? '创建管理员并进入' : '进入管理台');
    form.append(...(setup ? [passwordField, confirmField] : [passwordField]), errorBox, submit);

    form.onsubmit = async (event) => {
      event.preventDefault();
      if (submit.disabled) return;
      errorBox.classList.remove('show');
      const pw = password.value;
      if (setup) {
        if (pw.length < 8) { errorBox.textContent = '密码至少需要 8 个字符。'; errorBox.classList.add('show'); password.focus(); return; }
        if (pw !== confirmInput.value) { errorBox.textContent = '两次输入的密码不一致，请重新确认。'; errorBox.classList.add('show'); confirmInput.focus(); return; }
      } else if (!pw) {
        errorBox.textContent = '请输入管理员密码。'; errorBox.classList.add('show'); password.focus(); return;
      }
      submit.disabled = true;
      const originalText = submit.textContent;
      submit.replaceChildren(spinner(), setup ? '正在创建…' : '正在登录…');
      try {
        await api(setup ? '/api/setup' : '/api/login', { method: 'POST', body: { password: pw }, skipAuthRedirect: true });
        state.authenticated = true;
        state.setupRequired = false;
        password.value = '';
        if (confirmInput) confirmInput.value = '';
        await enterApp();
      } catch (err) {
        errorBox.textContent = err.message || '操作失败，请重试。';
        errorBox.classList.add('show');
        submit.disabled = false;
        submit.textContent = originalText;
        password.focus();
      }
    };
    window.setTimeout(() => password.focus(), 60);
  }

  async function boot() {
    try {
      const status = await api('/api/status', { skipAuthRedirect: true });
      state.version = status.version || '';
      state.setupRequired = Boolean(status.setup_required);
      state.authenticated = Boolean(status.authenticated);
      if (state.setupRequired) showAuth('setup');
      else if (state.authenticated) await enterApp();
      else showAuth('login');
    } catch (err) {
      showAuth('offline', err.message);
    }
  }

  function handleUnauthorized() {
    if (!state.authenticated && !state.overview) return;
    state.authenticated = false;
    state.overview = null;
    state.tasks = [];
    state.snapshot = '';
    showAuth('login', '登录状态已失效，请重新登录。');
  }

  async function enterApp() {
    state.authenticated = true;
    els.authScreen.classList.add('hidden');
    els.appShell.classList.remove('hidden');
    document.title = '总览 · Cloud STRM';
    state.view = 'dashboard';
    state.snapshot = '';
    state.overview = null;
    state.tasks = [];
    renderChrome();
    renderLoading();
    await refreshAll({ silent: false, initial: true });
    startPolling();
  }

  /* ---------------------------------------------------------------- data loading */
  async function loadData() {
    const [overview, taskList] = await Promise.all([
      api('/api/overview'),
      api('/api/tasks'),
    ]);
    const tasks = Array.isArray(taskList.tasks) ? taskList.tasks : [];
    const snapshot = JSON.stringify({ overview, tasks });
    state.overview = overview;
    state.tasks = tasks;
    state.version = overview.version || state.version;
    if (snapshot !== state.snapshot) {
      state.snapshot = snapshot;
      renderChrome();
      renderCurrentView();
    }
  }

  async function refreshAll(options = {}) {
    try {
      await loadData();
      if (options.initial) renderCurrentView();
    } catch (err) {
      if (err.status === 401) return;
      if (!options.silent) toast(err.message, 'error');
      if (options.initial) renderLoadError(err.message);
    }
  }

  function startPolling() {
    if (state.pollTimer) window.clearInterval(state.pollTimer);
    state.pollTimer = window.setInterval(async () => {
      if (!state.authenticated || state.pollInFlight) return;
      state.pollInFlight = true;
      try { await loadData(); } catch (err) { /* 401 is handled by api(); transient errors wait for next tick */ }
      finally { state.pollInFlight = false; }
    }, 3000);
  }

  /* ---------------------------------------------------------------- modal framework */
  function openModal({ title, subtitle = '', size = '', body = null, footer = null, onClose = null, initialFocus = null }) {
    const previousFocus = document.activeElement;
    const titleId = `modal-title-${Date.now()}-${Math.floor(Math.random() * 10000)}`;
    const titleEl = h('h2', { class: 'modal-title', id: titleId }, title);
    const subEl = h('p', { class: 'modal-sub' + (subtitle ? '' : ' hidden') }, subtitle);
    const closeBtn = h('button', { type: 'button', class: 'modal-close', 'aria-label': '关闭', title: '关闭' }, '×');
    const header = h('div', { class: 'modal-header' }, h('div', {}, titleEl, subEl), closeBtn);
    const bodyEl = h('div', { class: 'modal-body' });
    const footerEl = h('div', { class: 'modal-footer' });
    const dialog = h('div', { class: `modal ${size}`.trim(), role: 'dialog', 'aria-modal': 'true', 'aria-labelledby': titleId }, header, bodyEl, footerEl);
    const backdrop = h('div', { class: 'modal-backdrop' });
    const layer = h('div', { class: 'modal-layer' }, backdrop, dialog);

    const handle = {
      layer, dialog, bodyEl, footerEl, titleEl, subEl, closed: false, onClose,
      close() {
        if (handle.closed) return;
        handle.closed = true;
        layer.remove();
        state.modalStack = state.modalStack.filter((m) => m !== handle);
        if (state.modalStack.length === 0) document.body.classList.remove('modal-open');
        if (typeof handle.onClose === 'function') handle.onClose();
        if (previousFocus && previousFocus.isConnected && typeof previousFocus.focus === 'function') {
          try { previousFocus.focus(); } catch (e) { /* noop */ }
        }
      },
      setTitle(t, s = '') {
        titleEl.textContent = t;
        subEl.textContent = s;
        subEl.classList.toggle('hidden', !s);
      },
      setBody(...nodes) { bodyEl.replaceChildren(); appendChildren(bodyEl, nodes); bodyEl.scrollTop = 0; },
      setFooter(...nodes) { footerEl.replaceChildren(); appendChildren(footerEl, nodes); },
    };
    closeBtn.addEventListener('click', () => handle.close());
    backdrop.addEventListener('click', () => handle.close());
    els.modalRoot.appendChild(layer);
    state.modalStack.push(handle);
    document.body.classList.add('modal-open');
    if (body) handle.setBody(body);
    if (footer) handle.setFooter(footer);
    window.setTimeout(() => {
      if (handle.closed) return;
      const target = initialFocus || dialog.querySelector('input:not([type=hidden]):not([disabled]), button.btn.primary, button.btn');
      if (target && typeof target.focus === 'function') target.focus();
    }, 40);
    return handle;
  }

  function closeAllModals() {
    for (const modal of [...state.modalStack]) modal.close();
  }

  function loadingBlock(text = '正在加载…') {
    return h('div', { class: 'picker-loading' }, spinner(), text);
  }

  /* ---------------------------------------------------------------- chrome / views */
  const VIEW_META = {
    dashboard: { eyebrow: 'DASHBOARD', title: '总览', subtitle: '夸克TV 媒体库的 STRM 生成与运行状态，一眼掌握。' },
    tasks: { eyebrow: 'TASKS', title: '同步任务', subtitle: '配置来源与输出，增量生成 STRM、下载旁挂文件并安全清理。' },
    account: { eyebrow: 'ACCOUNT', title: '夸克账号', subtitle: '管理 Cloud STRM 使用的夸克TV登录凭据。' },
  };

  function renderChrome() {
    const meta = VIEW_META[state.view] || VIEW_META.dashboard;
    els.pageEyebrow.textContent = meta.eyebrow;
    els.pageTitle.textContent = meta.title;
    els.pageSubtitle.textContent = meta.subtitle;
    document.title = `${meta.title} · Cloud STRM`;

    els.nav.forEach((btn) => btn.classList.toggle('active', btn.dataset.view === state.view));

    els.pageActions.replaceChildren();
    if (state.view === 'dashboard' || state.view === 'tasks') {
      els.pageActions.append(h('button', { type: 'button', class: 'btn primary', onclick: () => openTaskForm(null) }, icon('plus'), '新建任务'));
    } else if (state.view === 'account') {
      els.pageActions.append(h('button', { type: 'button', class: 'btn ghost', onclick: () => refreshAll({ silent: false }) }, icon('refresh'), '刷新状态'));
    }

    const q = state.overview && state.overview.quark;
    els.sidebarAccount.replaceChildren();
    if (q) {
      const cls = q.reauth_needed ? 'warning' : q.connected ? 'connected' : 'disconnected';
      const label = q.reauth_needed ? '夸克TV 需重新登录' : q.connected ? (q.label || '夸克TV 已连接') : '夸克TV 未连接';
      els.sidebarAccount.append(h('span', { class: `status-dot ${cls}` }), h('span', { class: 'account-text' }, label));
    } else {
      els.sidebarAccount.append(h('span', { class: 'status-dot disconnected' }), h('span', { class: 'account-text' }, '连接状态加载中'));
    }
    els.versionLine.textContent = `Cloud STRM${state.version ? ' v' + state.version : ''}`;
  }

  function renderLoading() {
    els.viewRoot.replaceChildren(h('div', { class: 'panel empty-state' }, spinner(), h('p', { class: 'muted loading-copy' }, '正在加载数据…')));
  }

  function renderLoadError(message) {
    els.viewRoot.replaceChildren(
      h('div', { class: 'panel empty-state' },
        h('span', { class: 'empty-icon' }, icon('alert')),
        h('h2', { class: 'empty-title' }, '数据加载失败'),
        h('p', { class: 'empty-text' }, message || '无法连接服务器'),
        h('button', { type: 'button', class: 'btn primary', onclick: async () => { renderLoading(); await refreshAll({ silent: false, initial: true }); } }, '重试')
      )
    );
  }

  function renderCurrentView() {
    if (!state.authenticated) return;
    if (state.view === 'dashboard') els.viewRoot.replaceChildren(renderDashboard());
    else if (state.view === 'tasks') els.viewRoot.replaceChildren(renderTasksView());
    else if (state.view === 'account') els.viewRoot.replaceChildren(renderAccountView());
  }

  function switchView(view) {
    if (!VIEW_META[view] || state.view === view) return;
    state.view = view;
    renderChrome();
    renderCurrentView();
    window.scrollTo({ top: 0, behavior: 'auto' });
  }

  /* ---------------------------------------------------------------- dashboard */
  function connectionBanner() {
    const q = state.overview && state.overview.quark;
    if (!q) return null;
    let cls = 'connected';
    let title = '夸克TV 已连接';
    let sub = '登录状态正常';
    let actionLabel = '管理账号';
    if (q.reauth_needed) {
      cls = 'warning';
      title = '夸克TV 需要重新登录';
      sub = '登录凭据已失效，下一次生成会失败。请重新扫码连接账号。';
      actionLabel = '重新登录';
    } else if (!q.connected) {
      cls = 'disconnected';
      title = '尚未连接夸克TV';
      sub = '连接账号后，Cloud STRM 才能读取云盘目录、生成 STRM 并下载旁挂文件。';
      actionLabel = '去连接';
    } else if (q.label) {
      title = `夸克TV 已连接 · ${q.label}`;
    }
    return h('div', { class: `connection-banner ${cls}` },
      h('div', { class: 'connection-left' }, h('span', { class: `status-dot ${cls}` }), h('div', { class: 'connection-copy' }, h('div', { class: 'connection-title' }, title), h('div', { class: 'connection-sub' }, sub))),
      h('button', { type: 'button', class: 'btn ' + (cls === 'connected' ? 'ghost' : 'soft') + ' small', onclick: () => switchView('account') }, actionLabel)
    );
  }

  function renderDashboard() {
    const ov = state.overview;
    if (!ov) return h('div');
    const stats = ov.stats || {};
    const recent = Array.isArray(ov.recent_runs) ? ov.recent_runs : [];
    const next = ov.next_run;
    const latest = recent[0];

    const statCards = h('div', { class: 'stats-grid' },
      h('div', { class: 'stat-card teal' },
        h('div', { class: 'stat-label' }, h('span', { class: 'stat-icon' }, icon('tasks')), '任务总数'),
        h('div', { class: 'stat-value' }, String(stats.tasks ?? 0)),
        h('div', { class: 'stat-hint' }, `已启用 ${stats.enabled_tasks ?? 0} 个`)
      ),
      h('div', { class: 'stat-card blue' },
        h('div', { class: 'stat-label' }, h('span', { class: 'stat-icon blue' }, icon('activity')), '正在运行'),
        h('div', { class: 'stat-value' }, String(stats.running_tasks ?? 0)),
        h('div', { class: 'stat-hint' }, (stats.running_tasks ?? 0) > 0 ? '同步任务正在执行' : '当前没有运行中的任务')
      ),
      h('div', { class: 'stat-card amber' },
        h('div', { class: 'stat-label' }, h('span', { class: 'stat-icon amber' }, icon('clock')), '下次自动运行'),
        h('div', { class: 'stat-value time' }, next ? fmtDateTime(next) : '未计划'),
        h('div', { class: 'stat-hint' }, next ? '按服务器时区定时触发' : '没有已启用的定时计划')
      ),
      h('div', { class: 'stat-card teal' },
        h('div', { class: 'stat-label' }, h('span', { class: 'stat-icon' }, icon('history')), '最近运行'),
        h('div', { class: 'stat-value' }, String(recent.length)),
        h('div', { class: 'stat-hint' }, latest ? `最近一次：${STATUS_LABELS[latest.status] || latest.status}` : '尚无运行记录')
      )
    );

    const recentPanel = h('section', { class: 'panel recent-panel' },
      h('div', { class: 'panel-head' }, h('h2', { class: 'panel-title' }, '最近运行'), h('span', { class: 'panel-meta' }, recent.length ? `最近 ${recent.length} 条记录` : ''))
    );
    if (!recent.length) {
      recentPanel.append(
        h('div', { class: 'empty-state' },
          h('span', { class: 'empty-icon' }, icon('film')),
          h('h3', { class: 'empty-title' }, '还没有运行记录'),
          h('p', { class: 'empty-text' }, '创建同步任务后点击「立即生成」，这里会显示每次同步的状态、统计与日志。'),
          h('button', { type: 'button', class: 'btn primary', onclick: () => openTaskForm(null) }, icon('plus'), '新建第一个任务')
        )
      );
    } else {
      const rows = recent.map((run) => h('tr', {},
        h('td', { class: 'nowrap' }, fmtDateTime(run.started_at)),
        h('td', { class: 'primary-cell' }, run.task_name || run.task_id),
        h('td', { class: 'nowrap' }, TRIGGER_LABELS[run.trigger] || run.trigger || '—'),
        h('td', {}, statusBadge(run.status)),
        h('td', {}, runCounts(run.counts, true)),
        h('td', {}, h('button', { type: 'button', class: 'table-action', onclick: () => openStandaloneRun(run) }, '查看日志'))
      ));
      recentPanel.append(
        h('div', { class: 'table-wrap' },
          h('table', { class: 'data-table' },
            h('thead', {}, h('tr', {}, h('th', {}, '开始时间'), h('th', {}, '任务'), h('th', {}, '触发'), h('th', {}, '状态'), h('th', {}, '结果'), h('th', {}, ''))),
            h('tbody', {}, rows)
          )
        )
      );
    }

    return h('div', { class: 'dashboard-grid' }, statCards, connectionBanner(), recentPanel);
  }

  /* ---------------------------------------------------------------- tasks view */
  function renderTasksView() {
    const wrap = h('div', { class: 'stack' });
    wrap.append(h('div', { class: 'tasks-intro' }, icon('info'),
      h('div', {}, '每个任务把一个夸克TV目录映射到本地目录。STRM 地址由「站点 URL + URL 前缀 + 挂载路径 + 源文件相对路径」组成，中文与空格会自动编码。内置播放会按需返回夸克临时 302 地址；也可把站点 URL 指向外部播放网关。')
    ));
    if (!state.tasks.length) {
      wrap.append(h('section', { class: 'panel empty-state' },
        h('span', { class: 'empty-icon' }, icon('film')),
        h('h2', { class: 'empty-title' }, '还没有挂载任务'),
        h('p', { class: 'empty-text' }, '先连接夸克账号，再新建一个任务：选择云盘目录、填写站点 URL 与本地输出目录，设置执行计划即可自动生成 STRM。'),
        h('button', { type: 'button', class: 'btn primary', onclick: () => openTaskForm(null) }, icon('plus'), '新建任务')
      ));
      return wrap;
    }
    const list = h('div', { class: 'task-list' });
    for (const task of state.tasks) list.append(renderTaskCard(task));
    wrap.append(list);
    return wrap;
  }

  function infoItem(label, value, options = {}) {
    const children = [h('div', { class: 'info-label' }, label)];
    const val = h('div', { class: 'info-value' + (options.path ? ' path' : '') });
    appendChildren(val, options.children || [value]);
    children.push(val);
    if (options.sub) children.push(h('span', { class: 'info-sub' }, options.sub));
    if (options.title) val.title = options.title;
    return h('div', { class: 'info-item' }, children);
  }

  function renderTaskCard(task) {
    const running = Boolean(task.running);
    const last = task.last_run || null;
    const prefixText = task.url_prefix ? task.url_prefix : '（无前缀）';
    const enabledBadge = task.enabled ? h('span', { class: 'badge on' }, '已启用') : h('span', { class: 'badge off' }, '已停用');
    const topBadges = [enabledBadge];
    if (running) topBadges.push(statusBadge('running'));

    const card = h('article', { class: 'panel task-card' + (running ? ' running' : '') });
    card.append(
      h('div', { class: 'task-top' },
        h('div', {},
          h('div', { class: 'task-title-wrap' }, h('h2', { class: 'task-name' }, task.name), ...topBadges),
          h('p', { class: 'task-description' }, `任务 ${task.id} · 更新于 ${fmtDateTime(task.updated_at)}`)
        )
      )
    );

    const scheduleChildren = [h('code', { class: 'schedule-code' }, task.schedule)];
    const scheduleSub = task.enabled
      ? (task.next_run ? `下次运行：${fmtDateTime(task.next_run)}` : '计划将于下一次定时器刷新后生效')
      : '任务已停用，定时不会触发';
    const sizeSub = task.min_file_size_mb > 0 ? `小于 ${task.min_file_size_mb} MB 的视频将被忽略` : '不限制视频大小';

    card.append(h('div', { class: 'task-info' },
      infoItem('夸克根目录', task.root_fid === '0' ? '根目录 (FID 0)' : task.root_fid, { sub: task.root_fid === '0' ? '从整个夸克云盘开始' : '从指定文件夹开始' }),
      infoItem('站点 URL', task.site_url, { title: task.site_url }),
      infoItem('URL 前缀', prefixText, { sub: 'STRM 基础路径' }),
      infoItem('挂载路径', task.mount_path, { sub: '虚拟挂载目录' }),
      infoItem('本地输出目录', task.output_dir, { path: true, title: task.output_dir }),
      infoItem('执行计划', null, { children: scheduleChildren, sub: scheduleSub }),
      infoItem('文件过滤', `${task.video_extensions.length} 种视频 · ${task.sidecar_extensions.length} 种旁挂`, { sub: sizeSub }),
      infoItem('运行状态', running ? '正在同步…' : (task.enabled ? '等待调度或手动触发' : '已停用，可手动生成'))
    ));

    const lastChildren = [];
    if (!last) {
      lastChildren.push('尚未运行');
    } else {
      lastChildren.push(statusBadge(last.status));
      lastChildren.push(h('span', {}, `${TRIGGER_LABELS[last.trigger] || last.trigger || '运行'}触发 · ${fmtDateTime(last.finished_at || last.started_at)}`));
      if (last.finished_at) lastChildren.push(h('span', {}, `耗时 ${fmtDuration(last.started_at, last.finished_at)}`));
      lastChildren.push(runCounts(last.counts, true));
    }

    const actions = [];
    if (running) {
      actions.push(h('button', { type: 'button', class: 'btn ghost small', onclick: (e) => cancelTask(task, e.currentTarget) }, '取消运行'));
    } else {
      actions.push(h('button', { type: 'button', class: 'btn primary small', onclick: (e) => runTask(task, e.currentTarget) }, icon('play'), '立即生成'));
    }
    actions.push(h('button', { type: 'button', class: 'btn ghost small', onclick: () => openRunHistory(task) }, '运行记录'));
    actions.push(h('button', { type: 'button', class: 'btn ghost small', disabled: running, title: running ? '运行结束后才能编辑' : '编辑任务', onclick: () => openTaskForm(task) }, '编辑'));
    actions.push(h('button', { type: 'button', class: 'btn ghost small', disabled: running, title: running ? '运行结束后才能删除' : '删除任务', onclick: () => confirmDeleteTask(task) }, '删除'));

    card.append(h('div', { class: 'task-foot' },
      h('div', { class: 'task-last-run' }, lastChildren),
      h('div', { class: 'task-actions' }, actions)
    ));

    if (last && (last.status === 'failed' || last.status === 'partial') && last.error) {
      card.append(h('div', { class: 'task-error' + (last.status === 'partial' ? ' partial' : '') }, last.error));
    }
    return card;
  }

  async function runTask(task, button) {
    if (button) button.disabled = true;
    try {
      await api(`/api/tasks/${encodeURIComponent(task.id)}/run`, { method: 'POST' });
      toast('已开始生成，运行状态会自动刷新。', 'success');
      await refreshAll({ silent: true });
    } catch (err) {
      if (err.status === 401) return;
      toast(err.message, 'error');
      if (err.status === 409) await refreshAll({ silent: true });
    } finally {
      if (button && button.isConnected) button.disabled = false;
    }
  }

  async function cancelTask(task, button) {
    if (button) button.disabled = true;
    try {
      await api(`/api/tasks/${encodeURIComponent(task.id)}/cancel`, { method: 'POST' });
      toast('正在取消运行…', 'info');
      await refreshAll({ silent: true });
    } catch (err) {
      if (err.status !== 401) toast(err.message, 'error');
      await refreshAll({ silent: true });
    } finally {
      if (button && button.isConnected) button.disabled = false;
    }
  }

  /* ---------------------------------------------------------------- task form */
  function parseExts(text) {
    return String(text || '').split(/[\s,;，；]+/).map((s) => s.trim().replace(/^\./, '').toLowerCase()).filter(Boolean);
  }

  const SCHEDULE_PRESETS = [
    ['每天 04:00', '0 4 * * *'],
    ['每 6 小时', '0 */6 * * *'],
    ['每小时', '0 * * * *'],
    ['每 30 分钟', '*/30 * * * *'],
    ['每周日 03:30', '30 3 * * 0'],
  ];

  function openTaskForm(existing) {
    const editing = Boolean(existing);
    const t = existing || {
      name: '', site_url: '', url_prefix: '/d', mount_path: '/夸克TV', root_fid: '0', output_dir: '/strm',
      schedule: '0 4 * * *', enabled: true, video_extensions: ['mp4', 'mov', 'mkv', 'avi', 'wmv', 'flv', 'ts', 'm2ts', 'rmvb', 'webm', 'mpg', 'mpeg', 'm4v', '3gp'],
      sidecar_extensions: ['ass', 'srt', 'vtt', 'sub', 'ssa', 'sup', 'nfo', 'xml', 'json', 'jpg', 'jpeg', 'png', 'webp', 'gif', 'bmp'], min_file_size_mb: 0,
    };

    const form = h('form', { id: 'task-form', novalidate: true });
    const errorBox = h('div', { class: 'form-error', role: 'alert' });

    const nameInput = h('input', { class: 'input', id: 'f-name', name: 'name', type: 'text', maxlength: '100', required: true, placeholder: '例如：家庭影院', value: t.name || '' });
    const enabledInput = h('input', { type: 'checkbox', name: 'enabled', id: 'f-enabled', checked: t.enabled !== false });
    const enabledRow = h('div', { class: 'check-row span-2' },
      h('div', { class: 'check-copy' }, h('div', { class: 'check-title' }, '启用定时生成'), h('div', { class: 'check-help' }, '停用后不会按计划自动运行，但仍可在任务卡片上手动「立即生成」。')),
      h('label', { class: 'switch', for: 'f-enabled' }, enabledInput, h('span', { class: 'switch-track' }))
    );

    const siteInput = h('input', { class: 'input', id: 'f-site', name: 'site_url', type: 'url', required: true, placeholder: 'https://media.example.com', value: t.site_url || '' });
    const prefixInput = h('input', { class: 'input', id: 'f-prefix', name: 'url_prefix', type: 'text', placeholder: '/d', value: t.url_prefix ?? '/d' });
    const mountInput = h('input', { class: 'input', id: 'f-mount', name: 'mount_path', type: 'text', required: true, placeholder: '/夸克TV', value: t.mount_path || '' });
    const rootInput = h('input', { class: 'input', id: 'f-root', name: 'root_fid', type: 'text', required: true, placeholder: '0', value: t.root_fid || '0' });
    const rootNote = h('div', { class: 'field-help' }, '填 0 表示夸克云盘根目录，也可以填写文件夹 FID 或点击「浏览」从云盘中选择。');
    const folderBtn = h('button', { type: 'button', class: 'btn ghost', onclick: () => openFolderPicker((folder) => {
      rootInput.value = folder.fid;
      rootNote.textContent = `已选择云盘目录：${folder.path}（FID ${folder.fid}）`;
      rootInput.focus();
    }) }, icon('folder'), '浏览');

    const outputInput = h('input', { class: 'input', id: 'f-output', name: 'output_dir', type: 'text', required: true, placeholder: '/strm', value: t.output_dir || '' });
    const scheduleInput = h('input', { class: 'input', id: 'f-schedule', name: 'schedule', type: 'text', required: true, autocomplete: 'off', spellcheck: 'false', placeholder: '0 4 * * *', value: t.schedule || '0 4 * * *' });
    const presetChips = h('div', { class: 'chip-row' }, ...SCHEDULE_PRESETS.map(([label, expr]) => h('button', { type: 'button', class: 'chip', onclick: () => { scheduleInput.value = expr; scheduleInput.focus(); } }, label)));
    const minSizeInput = h('input', { class: 'input', id: 'f-size', name: 'min_file_size_mb', type: 'number', min: '0', step: '1', inputmode: 'numeric', value: t.min_file_size_mb ?? 0 });
    const videoInput = h('input', { class: 'input', id: 'f-video', name: 'video_extensions', type: 'text', required: true, spellcheck: 'false', placeholder: 'mp4, mkv, avi', value: (t.video_extensions || []).join(', ') });
    const sidecarInput = h('input', { class: 'input', id: 'f-sidecar', name: 'sidecar_extensions', type: 'text', spellcheck: 'false', placeholder: 'srt, ass, nfo, jpg', value: (t.sidecar_extensions || []).join(', ') });

    const field = (label, input, help = '', options = {}) => {
      const kids = [h('label', { class: 'field-label', for: input.id }, label, options.required ? h('span', { class: 'req' }, '*') : null), input];
      if (help) kids.push(h('div', { class: 'field-help' }, help));
      return h('div', { class: 'field' + (options.class ? ' ' + options.class : '') }, kids);
    };

    form.append(
      errorBox,
      h('div', { class: 'form-section-title' }, '基础设置'),
      h('div', { class: 'form-grid' },
        field('任务名称', nameInput, '', { class: 'span-2', required: true }),
        enabledRow
      ),
      h('div', { class: 'form-section-title' }, '播放地址 · 将写入 .strm'),
      h('div', { class: 'form-grid' },
        field('站点 URL', siteInput, '播放地址的对外地址，可带基础路径；使用内置播放时请填本服务可从播放器访问的地址。不要包含 ? 查询参数、# 锚点或账号密码。', { class: 'span-2', required: true }),
        field('URL 前缀', prefixInput, '默认 /d；留空或填 / 表示不带前缀。必须以 / 开头。'),
        field('挂载路径', mountInput, '播放路径的虚拟挂载目录；需与 URL 前缀和任务对应，内置播放与外部网关都使用它。', { required: true }),
        h('div', { class: 'field span-2' },
          h('label', { class: 'field-label', for: 'f-root' }, '夸克根目录 FID', h('span', { class: 'req' }, '*')),
          h('div', { class: 'input-row' }, rootInput, folderBtn),
          rootNote
        )
      ),
      h('div', { class: 'form-section-title' }, '本地输出与计划'),
      h('div', { class: 'form-grid' },
        field('本地输出目录', outputInput, '服务器或容器内的绝对路径。每个任务必须使用互不包含的目录；请提前映射卷并授予写权限。', { class: 'span-2', required: true }),
        h('div', { class: 'field span-2' },
          h('label', { class: 'field-label', for: 'f-schedule' }, '执行计划', h('span', { class: 'req' }, '*')),
          scheduleInput, presetChips,
          h('div', { class: 'field-help' }, '支持 5 段 cron（分 时 日 月 周）或 @every 6h，最短间隔 1 分钟；按服务器时区解释。')
        ),
        field('最小视频大小（MB）', minSizeInput, '小于该值的视频不生成 STRM；填 0 表示不过滤。旁挂文件不按此过滤。')
      ),
      h('div', { class: 'form-section-title' }, '文件类型过滤'),
      h('div', { class: 'form-grid' },
        field('视频扩展名', videoInput, '用逗号、分号或空格分隔；不区分大小写，可带点。命中的视频生成同名 .strm。', { class: 'span-2', required: true }),
        field('旁挂文件扩展名', sidecarInput, '字幕、元数据、封面图等。命中的文件会按源目录结构原样下载到本地；留空表示不下载旁挂。', { class: 'span-2' })
      )
    );

    const submitBtn = h('button', { type: 'button', class: 'btn primary' }, editing ? '保存修改' : '创建任务');
    const cancelBtn = h('button', { type: 'button', class: 'btn ghost' }, '取消');
    const modal = openModal({ title: editing ? '编辑任务' : '新建任务', subtitle: editing ? `任务 ${existing.id}` : '将夸克TV目录映射为自动更新的本地 STRM 库', size: 'wide', body: form, footer: [cancelBtn, submitBtn], initialFocus: nameInput });
    cancelBtn.addEventListener('click', () => modal.close());

    function showFormError(message) {
      errorBox.textContent = message;
      errorBox.classList.add('show');
      errorBox.scrollIntoView({ block: 'nearest', behavior: 'smooth' });
    }

    async function submitForm() {
      if (submitBtn.disabled) return;
      errorBox.classList.remove('show');
      const name = nameInput.value.trim();
      const siteUrl = siteInput.value.trim();
      const schedule = scheduleInput.value.trim();
      if (!name) { showFormError('请填写任务名称。'); nameInput.focus(); return; }
      if (!siteUrl) { showFormError('请填写站点 URL。'); siteInput.focus(); return; }
      if (!mountInput.value.trim()) { showFormError('请填写挂载路径，例如 /夸克TV。'); mountInput.focus(); return; }
      if (!outputInput.value.trim()) { showFormError('请填写本地输出目录。'); outputInput.focus(); return; }
      if (!schedule) { showFormError('请填写执行计划，例如 0 4 * * *。'); scheduleInput.focus(); return; }
      if (!parseExts(videoInput.value).length) { showFormError('请至少填写一个视频扩展名。'); videoInput.focus(); return; }
      const sizeRaw = String(minSizeInput.value).trim();
      const size = sizeRaw === '' ? 0 : Number(sizeRaw);
      if (!Number.isInteger(size) || size < 0) { showFormError('最小视频大小必须是不小于 0 的整数（MB）。'); minSizeInput.focus(); return; }
      const payload = {
        name,
        site_url: siteUrl,
        url_prefix: prefixInput.value.trim(),
        mount_path: mountInput.value.trim(),
        root_fid: rootInput.value.trim() || '0',
        output_dir: outputInput.value.trim(),
        schedule,
        enabled: enabledInput.checked,
        video_extensions: parseExts(videoInput.value),
        sidecar_extensions: parseExts(sidecarInput.value),
        min_file_size_mb: size,
      };
      submitBtn.disabled = true;
      const original = submitBtn.textContent;
      submitBtn.replaceChildren(spinner(), editing ? '保存中…' : '创建中…');
      try {
        if (editing) await api(`/api/tasks/${encodeURIComponent(existing.id)}`, { method: 'PUT', body: payload });
        else await api('/api/tasks', { method: 'POST', body: payload });
        modal.close();
        toast(editing ? '任务配置已保存，下次运行生效。' : '任务已创建，可选择「立即生成」或等待定时触发。', 'success');
        await refreshAll({ silent: true });
      } catch (err) {
        if (err.status === 401) return;
        submitBtn.disabled = false;
        submitBtn.textContent = original;
        showFormError(err.message);
      }
    }
    submitBtn.addEventListener('click', submitForm);
    form.addEventListener('submit', (e) => { e.preventDefault(); submitForm(); });
  }

  function openFolderPicker(onSelect) {
    const stack = [{ fid: '0', name: '夸克根目录' }];
    let loading = false;
    const pathEl = h('div', { class: 'picker-path' });
    const listEl = h('div', { class: 'picker-list' });
    const note = h('div', { class: 'field-help' }, '进入目标文件夹后点击「选择当前目录」。只会同步所选目录及子目录。');
    const chooseBtn = h('button', { type: 'button', class: 'btn primary' }, '选择当前目录');
    const cancelBtn = h('button', { type: 'button', class: 'btn ghost' }, '取消');
    const modal = openModal({
      title: '选择夸克根目录', subtitle: '从夸克云盘中选择要同步的文件夹',
      body: [pathEl, listEl, h('div', { class: 'picker-note' }, note)],
      footer: [cancelBtn, chooseBtn], initialFocus: null,
    });
    cancelBtn.addEventListener('click', () => modal.close());

    function renderPath() {
      pathEl.replaceChildren();
      stack.forEach((item, idx) => {
        if (idx > 0) pathEl.append(h('span', { class: 'picker-sep' }, '/'));
        const current = idx === stack.length - 1;
        pathEl.append(h('button', { type: 'button', class: 'picker-crumb' + (current ? ' current' : ''), disabled: current, onclick: () => { stack.splice(idx + 1); loadCurrent(); } }, item.name));
      });
    }

    async function loadCurrent() {
      if (loading || modal.closed) return;
      loading = true;
      const current = stack[stack.length - 1];
      renderPath();
      listEl.replaceChildren(loadingBlock('正在读取云盘目录…'));
      try {
        const data = await api(`/api/quark/files?parent_fid=${encodeURIComponent(current.fid)}`);
        if (modal.closed) return;
        const folders = Array.isArray(data.folders) ? data.folders : [];
        listEl.replaceChildren();
        if (!folders.length) {
          listEl.append(h('div', { class: 'folder-empty' }, icon('folder'), '此目录下没有子文件夹', h('br'), '可直接选择当前目录'));
          return;
        }
        for (const folder of folders) {
          listEl.append(h('button', { type: 'button', class: 'folder-item', onclick: () => { stack.push({ fid: folder.fid, name: folder.name }); loadCurrent(); } },
            h('span', { class: 'folder-left' }, icon('folder'), h('span', { class: 'folder-name' }, folder.name)),
            h('span', { class: 'folder-arrow', 'aria-hidden': 'true' }, '›')
          ));
        }
      } catch (err) {
        if (modal.closed) return;
        if (err.status === 401) return;
        listEl.replaceChildren(h('div', { class: 'folder-empty' }, icon('alert'), h('div', {}, err.message), h('div', { class: 'folder-retry' }, h('button', { type: 'button', class: 'btn ghost small', onclick: () => loadCurrent() }, '重试'))));
      } finally {
        loading = false;
      }
    }

    chooseBtn.addEventListener('click', () => {
      const cur = stack[stack.length - 1];
      onSelect({ fid: cur.fid, path: stack.map((x) => x.name).join('/') });
      modal.close();
    });
    loadCurrent();
  }

  /* ---------------------------------------------------------------- delete */
  function confirmDeleteTask(task) {
    const cancelBtn = h('button', { type: 'button', class: 'btn ghost' }, '取消');
    const deleteBtn = h('button', { type: 'button', class: 'btn danger' }, '删除任务配置');
    const modal = openModal({
      title: '删除任务', size: 'small',
      body: [
        h('p', { class: 'confirm-copy' }, '确定删除任务 ', h('strong', {}, task.name), ' 吗？'),
        h('div', { class: 'confirm-note danger-copy' }, icon('alert'), h('div', {}, '仅删除任务配置与运行记录。已经生成的 STRM 和旁挂文件会保留在本地目录，之后不再自动更新或清理。')),
      ],
      footer: [cancelBtn, deleteBtn],
    });
    cancelBtn.addEventListener('click', () => modal.close());
    deleteBtn.addEventListener('click', async () => {
      if (deleteBtn.disabled) return;
      deleteBtn.disabled = true;
      deleteBtn.replaceChildren(spinner(), '删除中…');
      try {
        await api(`/api/tasks/${encodeURIComponent(task.id)}`, { method: 'DELETE' });
        modal.close();
        toast('任务已删除，本地已生成的文件保持不变。', 'success');
        await refreshAll({ silent: true });
      } catch (err) {
        if (err.status === 401) return;
        deleteBtn.disabled = false;
        deleteBtn.textContent = '删除任务配置';
        toast(err.message, 'error');
      }
    });
  }

  /* ---------------------------------------------------------------- history + logs */
  async function openRunHistory(task) {
    const modal = openModal({ title: `运行记录 · ${task.name}`, subtitle: '每次运行的摘要，最多保留最近 100 次', size: 'wide' });
    await renderRunHistoryInto(modal, task);
  }

  async function renderRunHistoryInto(modal, task) {
    if (modal.closed) return;
    modal.setTitle(`运行记录 · ${task.name}`, '每次运行的摘要，最多保留最近 100 次');
    modal.setBody(loadingBlock('正在读取运行记录…'));
    const refreshBtn = h('button', { type: 'button', class: 'btn ghost small', onclick: () => renderRunHistoryInto(modal, task) }, icon('refresh'), '刷新');
    const closeBtn = h('button', { type: 'button', class: 'btn ghost small', onclick: () => modal.close() }, '关闭');
    modal.setFooter([refreshBtn, closeBtn]);
    try {
      const data = await api(`/api/tasks/${encodeURIComponent(task.id)}/runs`);
      if (modal.closed) return;
      const runs = Array.isArray(data.runs) ? data.runs : [];
      if (!runs.length) {
        modal.setBody(h('div', { class: 'empty-state compact' }, h('span', { class: 'empty-icon' }, icon('history')), h('h3', { class: 'empty-title' }, '还没有运行记录'), h('p', { class: 'empty-text' }, '点击任务卡片上的「立即生成」，开始第一次同步。')));
        return;
      }
      const list = h('div', { class: 'run-history-list' });
      for (const run of runs) {
        const main = h('div', { class: 'run-history-main' },
          h('div', { class: 'run-history-time' }, `${fmtDateTime(run.started_at)} · ${TRIGGER_LABELS[run.trigger] || run.trigger || '运行'}触发`),
          h('div', { class: 'run-history-sub' }, `${STATUS_LABELS[run.status] || run.status}${run.finished_at ? ' · 耗时 ' + fmtDuration(run.started_at, run.finished_at) : ''} · STRM 写入 ${run.counts ? run.counts.strm_written : 0} / 未变 ${run.counts ? run.counts.strm_unchanged : 0} / 清理 ${run.counts ? run.counts.strm_removed : 0} · 旁挂下载 ${run.counts ? run.counts.sidecars_downloaded : 0}`),
          run.error ? h('div', { class: 'run-history-sub' }, run.error) : null
        );
        const detailBtn = h('button', { type: 'button', class: 'btn ghost small', onclick: () => renderRunDetailInto(modal, task, run.id, true) }, '查看日志');
        list.append(h('div', { class: 'run-history-row' }, main, h('div', { class: 'run-history-side' }, statusBadge(run.status), detailBtn)));
      }
      modal.setBody(list);
    } catch (err) {
      if (modal.closed || err.status === 401) return;
      modal.setBody(h('div', { class: 'empty-state' }, h('span', { class: 'empty-icon' }, icon('alert')), h('h3', { class: 'empty-title' }, '无法读取运行记录'), h('p', { class: 'empty-text' }, err.message)));
    }
  }

  function openStandaloneRun(run) {
    const modal = openModal({ title: `运行日志 · ${run.task_name || run.task_id}`, subtitle: '运行详情', size: 'wide' });
    renderRunDetailInto(modal, { id: run.task_id, name: run.task_name || run.task_id }, run.id, false);
  }

  function runSummaryCards(run) {
    const c = run.counts || {};
    const card = (k, v) => h('div', { class: 'run-kv' }, h('div', { class: 'k' }, k), h('div', { class: 'v' }, v));
    return h('div', { class: 'run-detail-summary' },
      card('STRM · 写入 / 未变 / 清理', `${c.strm_written ?? 0} / ${c.strm_unchanged ?? 0} / ${c.strm_removed ?? 0}`),
      card('旁挂 · 下载 / 未变 / 清理', `${c.sidecars_downloaded ?? 0} / ${c.sidecars_unchanged ?? 0} / ${c.sidecars_removed ?? 0}`),
      card('错误 / 警告', `${c.errors ?? 0} / ${c.warnings ?? 0}`),
      card('下载流量', fmtBytes(c.bytes_downloaded || 0))
    );
  }

  async function renderRunDetailInto(modal, task, runId, fromHistory) {
    if (modal.closed) return;
    modal.setTitle(`运行日志 · ${task.name}`, '运行详情与执行日志');
    modal.setBody(loadingBlock('正在读取运行日志…'));
    const fetchDetail = () => renderRunDetailInto(modal, task, runId, fromHistory);
    const footer = [];
    if (fromHistory) footer.push(h('button', { type: 'button', class: 'btn ghost small', onclick: () => renderRunHistoryInto(modal, task) }, '← 返回运行记录'));
    footer.push(h('button', { type: 'button', class: 'btn ghost small', onclick: fetchDetail }, icon('refresh'), '刷新'));
    footer.push(h('button', { type: 'button', class: 'btn ghost small', onclick: () => modal.close() }, '关闭'));
    modal.setFooter(footer);
    try {
      const run = await api(`/api/tasks/${encodeURIComponent(task.id)}/runs/${encodeURIComponent(runId)}`);
      if (modal.closed) return;
      const c = run.counts || {};
      const top = h('div', { class: 'run-detail-line' },
        statusBadge(run.status),
        h('span', { class: 'dot' }),
        h('span', {}, `${TRIGGER_LABELS[run.trigger] || run.trigger || '运行'}触发`),
        h('span', { class: 'dot' }),
        h('span', {}, `开始 ${fmtDateTime(run.started_at)}`),
        h('span', { class: 'dot' }),
        h('span', {}, run.finished_at ? `耗时 ${fmtDuration(run.started_at, run.finished_at)}` : '仍在运行'),
      );
      const statsLine = h('div', { class: 'run-history-sub run-scan-line' }, `扫描 ${c.directories_scanned ?? 0} 个目录 / ${c.files_scanned ?? 0} 个文件；视频命中 ${c.videos_matched ?? 0}（大小过滤 ${c.videos_filtered ?? 0}），旁挂命中 ${c.sidecars_matched ?? 0}。`);
      const nodes = [top, runSummaryCards(run), statsLine];
      if (run.error) nodes.push(h('div', { class: 'task-error run-detail-error' + (run.status === 'partial' ? ' partial' : '') }, run.error));

      const logs = Array.isArray(run.logs) ? run.logs : [];
      const logBox = h('div', { class: 'log-box' });
      if (run.status === 'running') {
        logBox.append(h('div', { class: 'log-empty' }, '任务正在运行，日志将在本次运行结束后保存。稍后点击「刷新」。'));
      } else if (!logs.length) {
        logBox.append(h('div', { class: 'log-empty' }, '本次运行没有日志'));
      } else {
        const list = h('div', { class: 'log-list', role: 'log' });
        for (const line of logs) {
          const level = line.level || 'info';
          const levelLabel = level === 'error' ? '错误' : level === 'warn' ? '警告' : '信息';
          const time = new Date(line.time);
          list.append(h('div', { class: `log-line ${level}` },
            h('span', { class: 'log-time', title: Number.isNaN(time.getTime()) ? '' : time.toLocaleString('zh-CN', { hour12: false }) }, Number.isNaN(time.getTime()) ? '--:--:--' : fmtTime(line.time)),
            h('span', { class: `log-level ${level}` }, levelLabel),
            h('span', { class: 'log-msg' }, line.message || '')
          ));
        }
        logBox.append(list);
        if (run.logs_truncated) logBox.append(h('div', { class: 'log-note' }, '日志过长，仅保留并显示前 1000 行；统计数字仍然完整。'));
      }
      nodes.push(logBox);
      modal.setBody(...nodes);
    } catch (err) {
      if (modal.closed || err.status === 401) return;
      modal.setBody(h('div', { class: 'empty-state' }, h('span', { class: 'empty-icon' }, icon('alert')), h('h3', { class: 'empty-title' }, '无法读取运行日志'), h('p', { class: 'empty-text' }, err.message)));
    }
  }

  /* ---------------------------------------------------------------- account view */
  function renderAccountView() {
    const ov = state.overview;
    if (!ov) return h('div');
    const q = ov.quark || {};
    const cls = q.reauth_needed ? 'warning' : q.connected ? 'connected' : 'disconnected';
    const title = q.reauth_needed ? '需要重新登录夸克TV' : q.connected ? (q.label || '夸克TV 已连接') : '连接夸克TV账号';
    const desc = q.reauth_needed
      ? '当前保存的登录凭据已失效或过期。请重新扫码授权；在重新登录前，任务运行会失败。'
      : q.connected
        ? 'Cloud STRM 已连接到你的夸克TV账号。任务会直接通过夸克TV接口读取目录、生成 STRM 并下载旁挂文件。'
        : '使用夸克 App 扫码授权后，即可创建同步任务。登录凭据只保存在服务器端的数据目录里，不会发送到浏览器界面。';

    const actions = [];
    if (q.connected || q.reauth_needed) {
      actions.push(h('button', { type: 'button', class: 'btn primary', onclick: () => openQrModal() }, icon('qr'), q.reauth_needed ? '重新扫码登录' : '重新扫码'));
    } else {
      actions.push(h('button', { type: 'button', class: 'btn primary', onclick: () => openQrModal() }, icon('qr'), '生成登录二维码'));
    }
    if (q.connected && !q.reauth_needed) {
      actions.push(h('button', { type: 'button', class: 'btn soft', onclick: (e) => refreshAccount(e.currentTarget) }, icon('refresh'), '刷新登录'));
    }
    if (q.connected || q.reauth_needed) {
      actions.push(h('button', { type: 'button', class: 'btn danger', onclick: () => confirmDisconnect() }, '断开连接'));
    }

    const facts = [];
    if (q.connected || q.reauth_needed) {
      facts.push(
        infoItem('授权状态', q.reauth_needed ? '需要重新验证' : '正常'),
        infoItem('令牌有效期', q.expires_at ? fmtDateTime(q.expires_at) : '由夸克接口决定'),
        infoItem('最近更新时间', q.updated_at ? fmtDateTime(q.updated_at) : '—'),
        infoItem('连接方式', '夸克TV 扫码授权')
      );
    }

    const hero = h('section', { class: `panel account-hero ${cls}` },
      h('div', { class: 'account-hero-content' },
        h('div', { class: 'account-status-line' }, h('span', { class: `status-dot ${cls}` }), h('span', { class: 'status-badge ' + (cls === 'connected' ? 'success' : cls === 'warning' ? 'partial' : 'muted') }, cls === 'connected' ? '已连接' : cls === 'warning' ? '需要重新登录' : '未连接')),
        h('h2', {}, title),
        h('p', {}, desc),
        facts.length ? h('div', { class: 'account-facts' }, facts) : null,
        h('div', { class: 'account-actions' }, actions)
      )
    );

    const notes = h('section', { class: 'panel account-note' },
      h('h3', {}, '连接说明'),
      h('ul', { class: 'note-list' },
        h('li', {}, '点击「生成登录二维码」，然后用手机上的夸克 App 扫码并确认授权。二维码有效期约 5 分钟，过期后可随时刷新。'),
        h('li', {}, 'Cloud STRM 会在访问令牌即将过期或接口提示失效时，自动使用刷新令牌续期并写回数据目录。'),
        h('li', {}, '如果提示需要重新登录，说明刷新凭据也已失效：请重新扫码，旧任务配置和本地文件不会丢失。'),
        h('li', {}, '断开连接只会清除本程序保存的授权，不会注销或修改你的夸克账号。断开后定时任务仍会触发，但因未登录而失败。')
      ),
      h('div', { class: 'account-time-note' }, `页面显示时间为浏览器本地时间。服务器的定时触发使用服务器时区，可在容器环境中设置 TZ。${state.version ? ' 当前版本 v' + state.version + '。' : ''}`)
    );

    return h('div', { class: 'account-layout' }, hero, notes);
  }

  async function refreshAccount(button) {
    if (button) button.disabled = true;
    try {
      await api('/api/quark/refresh', { method: 'POST' });
      toast('夸克TV登录状态已刷新。', 'success');
      await refreshAll({ silent: true });
    } catch (err) {
      if (err.status !== 401) toast(err.message, 'error');
      await refreshAll({ silent: true });
    } finally {
      if (button && button.isConnected) button.disabled = false;
    }
  }

  function confirmDisconnect() {
    const cancelBtn = h('button', { type: 'button', class: 'btn ghost' }, '取消');
    const confirmBtn = h('button', { type: 'button', class: 'btn danger' }, '断开连接');
    const modal = openModal({
      title: '断开夸克TV连接', size: 'small',
      body: [
        h('p', { class: 'confirm-copy' }, '确定清除本程序保存的夸克TV授权吗？'),
        h('div', { class: 'confirm-note danger-copy' }, icon('alert'), h('div', {}, '断开后，所有任务都会因未登录而无法运行，直到重新扫码。现有任务配置与本地已生成的文件不会受影响。')),
      ],
      footer: [cancelBtn, confirmBtn],
    });
    cancelBtn.addEventListener('click', () => modal.close());
    confirmBtn.addEventListener('click', async () => {
      if (confirmBtn.disabled) return;
      confirmBtn.disabled = true;
      confirmBtn.replaceChildren(spinner(), '断开中…');
      try {
        await api('/api/quark/disconnect', { method: 'POST' });
        modal.close();
        toast('已断开夸克TV连接。', 'success');
        await refreshAll({ silent: true });
      } catch (err) {
        if (err.status === 401) return;
        confirmBtn.disabled = false;
        confirmBtn.textContent = '断开连接';
        toast(err.message, 'error');
      }
    });
  }

  function openQrModal() {
    let stopped = false;
    let sessionId = null;
    let deadline = 0;
    let pollTimer = null;
    let tickTimer = null;

    const img = h('img', { alt: '夸克TV登录二维码', width: '220', height: '220' });
    const qrBox = h('div', { class: 'qr-box' });
    const statusEl = h('div', { class: 'qr-status' });
    const hintEl = h('p', { class: 'qr-hint' });
    const refreshBtn = h('button', { type: 'button', class: 'btn soft small' }, icon('refresh'), '刷新二维码');
    const closeBtn = h('button', { type: 'button', class: 'btn ghost small' }, '关闭');
    const modal = openModal({
      title: '扫码连接夸克TV', subtitle: '使用夸克 App 扫描并确认授权', size: 'small',
      body: h('div', { class: 'qr-inline' }, qrBox, statusEl, hintEl),
      footer: [refreshBtn, closeBtn],
      onClose: () => { stopped = true; window.clearTimeout(pollTimer); window.clearInterval(tickTimer); },
    });
    closeBtn.addEventListener('click', () => modal.close());
    refreshBtn.addEventListener('click', () => loadQr());

    function setStatus(text, kind = '', withSpinner = false) {
      statusEl.className = 'qr-status' + (kind ? ' ' + kind : '');
      statusEl.replaceChildren();
      if (withSpinner) statusEl.append(spinner());
      statusEl.append(document.createTextNode(text));
    }

    function setPlaceholder(text) {
      qrBox.replaceChildren(h('div', { class: 'qr-placeholder' }, spinner(), h('span', {}, text)));
    }

    function remainingText() {
      const secs = Math.max(0, Math.ceil((deadline - Date.now()) / 1000));
      return `${String(Math.floor(secs / 60)).padStart(2, '0')}:${String(secs % 60).padStart(2, '0')}`;
    }

    function startCountdown() {
      window.clearInterval(tickTimer);
      tickTimer = window.setInterval(() => {
        if (stopped) return;
        if (deadline && Date.now() < deadline) hintEl.textContent = `二维码剩余约 ${remainingText()}；过期后可刷新。`;
        else if (deadline) hintEl.textContent = '二维码可能已过期，正在确认状态…';
      }, 1000);
      hintEl.textContent = `二维码剩余约 ${remainingText()}；过期后可刷新。`;
    }

    async function loadQr() {
      window.clearTimeout(pollTimer);
      window.clearInterval(tickTimer);
      sessionId = null;
      refreshBtn.disabled = true;
      setPlaceholder('正在生成二维码…');
      setStatus('正在向夸克申请登录二维码…', '', true);
      hintEl.textContent = '';
      try {
        const qr = await api('/api/quark/qr', { method: 'POST' });
        if (stopped) return;
        sessionId = qr.session_id;
        img.src = qr.image_src;
        qrBox.replaceChildren(img);
        deadline = new Date(qr.expires_at).getTime();
        setStatus('请使用夸克 App 扫一扫并确认授权。', '', true);
        startCountdown();
        pollTimer = window.setTimeout(pollQr, 1600);
      } catch (err) {
        if (stopped || err.status === 401) return;
        setPlaceholder('二维码暂时不可用');
        setStatus(err.message || '生成二维码失败，请重试。', 'error');
        hintEl.textContent = '点击「刷新二维码」重试。';
      } finally {
        if (!stopped) refreshBtn.disabled = false;
      }
    }

    async function pollQr() {
      if (stopped || !sessionId) return;
      try {
        const res = await api(`/api/quark/qr/${encodeURIComponent(sessionId)}`);
        if (stopped) return;
        if (res.status === 'authorized') {
          window.clearInterval(tickTimer);
          setStatus(res.message || '授权成功，夸克TV已连接。', 'success');
          hintEl.textContent = '账号连接完成，正在刷新管理台数据…';
          toast('夸克TV连接成功。', 'success');
          window.setTimeout(() => { if (!stopped) modal.close(); }, 750);
          window.setTimeout(() => { if (state.authenticated) refreshAll({ silent: true }); }, 900);
          return;
        }
        if (res.status === 'pending') {
          setStatus('等待在夸克 App 中确认授权…', '', true);
          pollTimer = window.setTimeout(pollQr, 2000);
          return;
        }
        window.clearInterval(tickTimer);
        setStatus(res.message || '二维码已过期，请刷新后重新扫码。', res.status || 'expired');
        hintEl.textContent = '点击「刷新二维码」重新获取。';
      } catch (err) {
        if (stopped || err.status === 401) return;
        if (err.status === 404) {
          window.clearInterval(tickTimer);
          setStatus(err.message, 'expired');
          hintEl.textContent = '点击「刷新二维码」重新获取。';
        } else {
          setStatus(`查询扫码状态失败：${err.message}`, 'error');
          pollTimer = window.setTimeout(pollQr, 2500);
        }
      }
    }

    loadQr();
  }

  /* ---------------------------------------------------------------- events / init */
  async function logout() {
    const btn = els.logoutBtn;
    if (btn.disabled) return;
    btn.disabled = true;
    try {
      await api('/api/logout', { method: 'POST', skipAuthRedirect: true });
    } catch (err) { /* local session is cleared regardless */ }
    btn.disabled = false;
    state.authenticated = false;
    state.overview = null;
    state.tasks = [];
    state.snapshot = '';
    state.view = 'dashboard';
    showAuth('login');
    toast('已退出登录。', 'info');
  }

  function onKeyDown(event) {
    if (event.key === 'Escape' && state.modalStack.length) {
      event.preventDefault();
      state.modalStack[state.modalStack.length - 1].close();
    }
  }

  function init() {
    els = {
      authScreen: $('#auth-screen'),
      authCopy: $('#auth-copy'),
      authForm: $('#auth-form'),
      appShell: $('#app-shell'),
      nav: Array.from(document.querySelectorAll('.nav-item')),
      pageEyebrow: $('#page-eyebrow'),
      pageTitle: $('#page-title'),
      pageSubtitle: $('#page-subtitle'),
      pageActions: $('#page-actions'),
      viewRoot: $('#view-root'),
      sidebarAccount: $('#sidebar-account'),
      versionLine: $('#version-line'),
      logoutBtn: $('#logout-btn'),
      modalRoot: $('#modal-root'),
      toastRoot: $('#toast-root'),
    };
    els.nav.forEach((btn) => btn.addEventListener('click', () => switchView(btn.dataset.view)));
    els.logoutBtn.addEventListener('click', logout);
    document.addEventListener('keydown', onKeyDown);
    boot();
  }

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', init);
  else init();
})();
