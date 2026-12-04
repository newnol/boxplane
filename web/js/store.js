/* Boxplane dashboard — shared state, data loading and operation tracking. */
window.BP = window.BP || {};

(() => {
  'use strict';

  const { $, $$, pick, normal, title, toast } = BP.util;
  const { api, auth } = BP;

  const terminalStates = new Set(['succeeded', 'failed', 'completed', 'cancelled', 'canceled', 'deleted']);

  const state = {
    projects: [],
    project: null,
    connections: [],
    allConnections: [],
    users: [],
    isOperator: false,
    inventory: [],
    operations: [],
    currentDelete: null,
    loading: false,
  };

  const providerName = connection => connection.name || title(connection.type || 'Provider');

  const asList = data => (Array.isArray(data) ? data : (data.items || []));

  const setHealth = ok => {
    for (const id of ['health-dot', 'footer-dot', 'footer-dot-2', 'footer-dot-3']) {
      const dot = $(`#${id}`);
      if (dot) dot.className = `status-dot ${ok ? 'ok' : 'bad'}`;
    }
    const healthLabel = $('#health-label');
    if (healthLabel) healthLabel.textContent = ok ? 'Connected' : 'Unavailable';
    for (const id of ['footer-api', 'footer-api-2', 'footer-api-3']) {
      const label = $(`#${id}`);
      if (label) label.textContent = ok ? 'Online' : 'Offline';
    }
  };

  /* ---------- Operations ---------- */

  function addOperation(op) {
    const idx = state.operations.findIndex(x => x.id === op.id);
    if (idx >= 0) state.operations[idx] = { ...state.operations[idx], ...op };
    else state.operations.unshift(op);
    renderOperations();
  }

  function renderOperations() {
    const { esc, date } = BP.util;
    const visible = state.operations.filter(op => !op.projectId || op.projectId === state.project?.id);
    const section = $('#operations-section');
    if (section) section.classList.toggle('hidden', !visible.length);
    const list = $('#operations-list');
    if (!list) return;
    list.innerHTML = visible.map(op => {
      const status = normal(op.state);
      const busy = !terminalStates.has(status.replaceAll(' ', ''));
      const symbol = op.action === 'delete' ? BP.util.icons.trash : BP.util.icons.plus;
      const reason = op.reason ? `<span class="op-reason">${esc(op.reason)}</span>` : '';
      const spinner = busy ? '<span class="spinner" aria-hidden="true"></span>' : '';
      return `<article class="operation-item">
        <span class="op-symbol" aria-hidden="true">${symbol}</span>
        <div class="op-main">
          <b>${esc(title(op.action))} ${esc(op.sandboxId || 'sandbox')}</b>
          <small>Operation ${esc(op.id || '—')} · Updated ${esc(date(op.updatedAt))}</small>
          ${reason}
        </div>
        <span class="pill ${esc(status.replaceAll(' ', '-'))}">${esc(title(op.state))}</span>
        ${spinner}
      </article>`;
    }).join('');
  }

  async function pollOperation(id, projectId = state.project?.id) {
    if (!id) return;
    for (let i = 0; i < 50; i++) {
      await new Promise(resolve => setTimeout(resolve, 1800));
      try {
        const op = await fetchOperation(id, projectId);
        addOperation(op);
        if (terminalStates.has(normal(op.state).replaceAll(' ', ''))) {
          notifyOperationDone(op);
          await loadData();
          return;
        }
      } catch (error) {
        addOperation({ id, state: 'unknown', reason: `Status check failed: ${error.message}` });
        return;
      }
    }
    addOperation({ id, state: 'reconciling', reason: 'Still waiting for a confirmed provider result. You can leave this page; the operation will remain tracked.' });
  }

  async function fetchOperation(id, projectId) {
    const data = await api(`/operations/${encodeURIComponent(id)}?projectId=${encodeURIComponent(projectId || '')}`);
    const raw = data.operation || data;
    return {
      id: pick(raw, 'id', 'ID') || id,
      sandboxId: pick(raw, 'sandboxId', 'SandboxID'),
      action: pick(raw, 'action', 'Action'),
      state: pick(raw, 'state', 'State'),
      reason: pick(raw, 'reason', 'Reason'),
      updatedAt: pick(raw, 'updatedAt', 'UpdatedAt') || new Date().toISOString(),
      projectId,
    };
  }

  function notifyOperationDone(op) {
    if (normal(op.state).includes('fail')) {
      toast(op.reason || 'The operation failed. Review its status for details.', true, `${title(op.action || 'Sandbox')} failed`);
    } else {
      toast(`${title(op.action || 'Sandbox')} operation finished.`, false, 'Operation complete');
    }
  }

  /* ---------- Project switcher ---------- */

  function renderProjectSwitcher() {
    const { esc } = BP.util;
    const menu = $('#project-menu');
    if (!menu) return;
    menu.innerHTML = state.projects.map(p => {
      const selected = p.id === state.project?.id;
      const role = esc(title(p.role || 'member'));
      return `<button class="project-option" role="option" aria-selected="${selected}" data-project="${esc(p.id)}">
        <span>${esc(p.name || p.id)}</span><small>${role}</small>
      </button>`;
    }).join('');
    menu.classList.toggle('hidden', state.projects.length <= 1);
    $('#project-switch').setAttribute('aria-expanded', 'false');
    $('#project-name').textContent = state.project?.name || 'No project';
    $('#project-role').textContent = state.project ? title(state.project.role || 'member') : 'No access';
    $$('.project-option', menu).forEach(option => option.addEventListener('click', () => {
      const next = state.projects.find(p => p.id === option.dataset.project);
      menu.classList.add('hidden');
      $('#project-switch').setAttribute('aria-expanded', 'false');
      if (!next || next.id === state.project?.id) return;
      state.project = next;
      state.connections = [];
      state.inventory = [];
      BP.renderInventory();
      void loadData(); // loadData handles its own errors and loading guard
    }));
  }

  /* ---------- Data loading ---------- */

  async function loadOperatorSections() {
    try {
      state.allConnections = asList(await api('/connections'));
    } catch {
      state.allConnections = [];
    }
    BP.renderAdminConnections();
    try {
      state.users = asList(await api('/users'));
    } catch {
      state.users = []; // a failed listing is not fatal; show the empty list
    }
    await BP.renderUsers();
  }

  async function loadProjectConnections() {
    if (!state.project) return;
    state.connections = asList(await api(`/projects/${encodeURIComponent(state.project.id)}/connections`));
  }

  async function fetchConnectionInventory(connection) {
    try {
      const inventory = await api(`/connections/${encodeURIComponent(pick(connection, 'id', 'ID'))}/inventory`);
      return { connection, inventory };
    } catch (error) {
      return { connection, error };
    }
  }

  function normalizeInventory(results) {
    return results.flatMap(r => (pick(r.inventory, 'items', 'Items') || []).map(x => {
      const nativeId = pick(x, 'nativeId', 'NativeID');
      const sandboxId = pick(x, 'sandboxId', 'SandboxID');
      return {
        ...x,
        id: sandboxId || nativeId || pick(x, 'id', 'ID'),
        sandboxId,
        nativeId,
        name: pick(x, 'name', 'Name'),
        state: pick(x, 'state', 'State'),
        managed: !!pick(x, 'managed', 'Managed'),
        observedAt: pick(x, 'observedAt', 'ObservedAt'),
        connectionId: pick(x, 'connectionId', 'ConnectionID') || pick(r.connection, 'id', 'ID'),
        providerName: providerName(r.connection),
      };
    }));
  }

  function syncFootText(errorCount) {
    if (!errorCount) return 'Snapshot time reported by connected providers';
    const plural = errorCount > 1 ? 's' : '';
    return `${errorCount} provider inventory request${plural} failed`;
  }

  function renderSyncSummary(results) {
    const { date } = BP.util;
    const times = results.map(r => pick(r.inventory, 'syncedAt', 'SyncedAt')).filter(Boolean).sort((a, b) => new Date(b) - new Date(a));
    $('#sync-value').textContent = times.length ? date(times[0]) : 'No snapshot yet';
    const errors = results.filter(r => r.error || pick(r.inventory, 'stale', 'Stale') || pick(r.inventory, 'error', 'Error'));
    $('#sync-foot').textContent = syncFootText(errors.length);
    if (errors.length) {
      const detail = errors.map(r => `${providerName(r.connection)}: ${r.error?.message || pick(r.inventory, 'error', 'Error') || 'showing a stale snapshot'}`).join(' · ');
      toast(detail, true, 'Inventory may be stale');
    }
  }

  async function loadData() {
    if (state.loading) return;
    state.loading = true;
    $('#refresh-button')?.classList.add('spinning');
    try {
      if (!auth.getToken()) {
        $('#token-dialog').showModal();
        throw new Error('Enter your Boxplane API bearer token to continue.');
      }
      state.projects = asList(await api('/projects'));
      if (!state.project && state.projects.length) state.project = state.projects[0];
      renderProjectSwitcher();

      state.isOperator = state.projects.some(p => p.role === 'operator');
      $('#admin-panel')?.classList.toggle('hidden', !state.isOperator);
      $('#nav-users')?.classList.toggle('hidden', !state.isOperator);
      if (state.isOperator) await loadOperatorSections();

      await loadProjectConnections();
      BP.renderProviders();

      const results = await Promise.all(state.connections.map(fetchConnectionInventory));
      state.inventory = normalizeInventory(results);
      BP.renderInventory();
      renderSyncSummary(results);
      setHealth(true);
    } catch (error) {
      setHealth(false);
      const body = $('#inventory-body');
      if (body) body.innerHTML = `<tr><td colspan="6" class="loading-row">${BP.util.esc(error.message)}</td></tr>`;
      $('#sync-value').textContent = 'Unavailable';
      toast(error.message, true, 'Could not load workspace');
      if (error.status === 401) $('#token-dialog').showModal();
    } finally {
      state.loading = false;
      $('#refresh-button')?.classList.remove('spinning');
    }
  }

  BP.state = state;
  BP.terminalStates = terminalStates;
  BP.providerName = providerName;
  BP.setHealth = setHealth;
  BP.loadData = loadData;
  BP.addOperation = addOperation;
  BP.renderOperations = renderOperations;
  BP.pollOperation = pollOperation;
})();
