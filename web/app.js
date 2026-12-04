(() => {
  'use strict';
  const API = '/api/v1';
  const $ = (s, root = document) => root.querySelector(s);
  const $$ = (s, root = document) => [...root.querySelectorAll(s)];
  const state = { projects: [], project: null, connections: [], allConnections: [], users: [], isOperator: false, inventory: [], operations: [], currentDelete: null, testedProvider: false, loading: false, token: sessionStorage.getItem('boxplane-token') || '' };
  const terminalStates = new Set(['succeeded', 'failed', 'completed', 'cancelled', 'canceled', 'deleted']);
  const esc = value => String(value ?? '').replace(/[&<>"']/g, ch => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[ch]));
  const pick = (obj, ...keys) => { for (const key of keys) if (obj?.[key] !== undefined && obj?.[key] !== null) return obj[key]; return undefined; };
  const normal = value => String(value || 'unknown').toLowerCase().replaceAll('_', ' ').replaceAll('-', ' ');
  const title = value => normal(value).replace(/\b\w/g, c => c.toUpperCase());
  const date = value => { if (!value) return '—'; const d = new Date(value); return Number.isNaN(+d) ? esc(value) : d.toLocaleString(undefined, { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' }); };
  const toast = (message, error = false, heading = error ? 'Something went wrong' : 'Done') => {
    const el = document.createElement('div'); el.className = `toast${error ? ' error' : ''}`; el.innerHTML = `<b>${esc(heading)}</b>${esc(message)}`; $('#toast-region').append(el); setTimeout(() => el.remove(), 5200);
  };
  const api = async (path, options = {}) => {
    const headers = { Accept: 'application/json', ...(options.body ? { 'Content-Type': 'application/json' } : {}), ...(state.token ? { Authorization: `Bearer ${state.token}` } : {}), ...(options.headers || {}) };
    let response;
    try { response = await fetch(`${API}${path}`, { credentials: 'same-origin', ...options, headers }); }
    catch { throw new Error('Boxplane API could not be reached. Check that the control plane is running and try again.'); }
    const contentType = response.headers.get('content-type') || '';
    const data = contentType.includes('json') ? await response.json().catch(() => ({})) : await response.text().catch(() => '');
    if (!response.ok) { const err = new Error(data?.message || data?.error || (typeof data === 'string' && data) || `Request failed (${response.status})`); err.code = data?.code; err.status = response.status; err.operationId = data?.operationId; throw err; }
    return data;
  };
  const showError = (el, error) => { el.textContent = `${error.message}${error.code ? ` (${error.code})` : ''}`; el.classList.remove('hidden'); };
  const clearError = el => { el.textContent = ''; el.classList.add('hidden'); };
  const setHealth = ok => {
    for (const id of ['health-dot', 'footer-dot', 'footer-dot-2']) { const dot = $(`#${id}`); if (dot) dot.className = `status-dot ${ok ? 'ok' : 'bad'}`; }
    for (const id of ['health-label', 'footer-api', 'footer-api-2']) { const label = $(`#${id}`); if (label) label.textContent = ok ? (id === 'health-label' ? 'Connected' : 'Online') : (id === 'health-label' ? 'Unavailable' : 'Offline'); }
  };
  function providerName(connection) { return connection.name || title(connection.type || 'Provider'); }
  function renderProviders() {
    const list = $('#providers-list');
    if (!state.connections.length) { list.innerHTML = `<div class="empty-state"><div class="empty-art">◈</div><h3>No configured connections</h3><p>Ask your Boxplane operator to configure a provider connection and grant it to this project.</p></div>`; }
    else list.innerHTML = state.connections.map(c => {
      const caps = Array.isArray(c.capabilities) ? c.capabilities : Object.entries(c.capabilities || {}).filter(([,v]) => !!v).map(([k]) => k);
      const status = normal(c.status || 'connected'); const isGood = ['connected','ready','healthy','online','ok'].some(s => status.includes(s));
      return `<article class="provider-card"><div class="provider-badge">${esc((providerName(c)[0] || 'P').toUpperCase())}</div><div class="provider-info"><b>${esc(providerName(c))}</b><small>${esc(title(c.type))} · ${esc(c.endpoint || 'Endpoint not reported')}</small><div class="provider-capabilities">${caps.length ? caps.map(x => `<span class="capability">${esc(title(x))}</span>`).join('') : '<span class="capability">Capabilities not reported</span>'}</div></div><span class="provider-state" style="${isGood ? '' : 'background:#f1f3f2;color:#79857d'}">${esc(title(c.status || 'Connected'))}</span></article>`;
    }).join('');
    const select = $('#create-connection');
    select.innerHTML = `<option value="">Select a provider</option>` + state.connections.map(c => `<option value="${esc(c.id)}">${esc(providerName(c))} · ${esc(title(c.type))}</option>`).join('');
    $('#open-create').disabled = state.connections.length === 0;
    $('#open-create').title = state.connections.length ? '' : 'A provider connection must be configured and granted to this project first';
    $('#empty-action').classList.toggle('hidden', state.connections.length === 0);
  }
  function renderInventory() {
    const query = $('#search-input').value.trim().toLowerCase(), filter = $('#filter-select').value;
    const items = state.inventory.filter(x => (filter === 'all' || (filter === 'managed') === !!x.managed) && (!query || `${x.name || ''} ${x.nativeId || ''} ${x.id || ''} ${x.type || ''}`.toLowerCase().includes(query)));
    const managed = state.inventory.filter(x => x.managed).length;
    $('#total-count').textContent = state.inventory.length; $('#managed-count').textContent = managed; $('#external-count').textContent = state.inventory.length - managed; $('#nav-count').textContent = state.inventory.length;
    $('#inventory-caption').textContent = state.inventory.length ? `${items.length} shown · ${state.inventory.length} total` : 'No resources in the current snapshot';
    $('#inventory-body').innerHTML = items.map(x => {
      const c = state.connections.find(a => a.id === (x.connectionId || x.providerConnectionId));
      const provider = x.providerName || (c ? providerName(c) : title(x.provider || x.type || 'Provider'));
      const nativeId = pick(x,'nativeId','NativeID'), itemId = pick(x,'id','ID','sandboxId','SandboxID');
      const id = nativeId || itemId || 'Resource ID unavailable';
      const name = pick(x,'name','Name') || (nativeId ? `Sandbox ${nativeId}` : `Sandbox ${itemId || ''}`);
      const managed = !!pick(x,'managed','Managed'); const st = normal(pick(x,'state','State','status','Status'));
      const available = st === 'running' ? ['stop'] : st === 'stopped' ? ['start', 'resume'] : [];
      const buttons = available.filter(action => c?.capabilities?.includes(action)).map(action =>
        `<button type="button" class="text-button lifecycle-button" data-id="${esc(itemId)}" data-action="${action}">${title(action)}</button>`
      ).join('');
      return `<tr><td><div class="resource-cell"><span class="resource-icon ${managed ? '' : 'external'}">${managed ? '▣' : '◈'}</span><span class="resource-meta"><b>${esc(name)}</b><small>${esc(id)}</small></span></div></td><td><span class="provider-cell"><span class="provider-logo">${esc(provider[0]?.toUpperCase() || 'P')}</span>${esc(provider)}</span></td><td><span class="pill ${esc(st.replaceAll(' ', '-'))}">${esc(title(st))}</span></td><td><span class="ownership ${managed ? 'managed-text' : ''}">${managed ? 'Managed' : 'External · read-only'}</span></td><td>${esc(date(pick(x,'observedAt','ObservedAt','lastSeen','LastSeen')))}</td><td>${managed && itemId ? `<div class="row-actions">${buttons}<button class="small-action delete-button" data-id="${esc(itemId)}" data-name="${esc(name)}" title="Delete sandbox" aria-label="Delete ${esc(name)}">⌫</button></div>` : '<span class="external-label">No actions</span>'}</td></tr>`;
    }).join('');
    const isEmpty = !items.length; $('#empty-state').classList.toggle('hidden', !isEmpty); $('.table-wrap').classList.toggle('hidden', isEmpty);
    if (isEmpty) { $('#empty-copy').textContent = state.inventory.length ? 'Try a different search or filter.' : state.connections.length ? 'No resources appear in the current provider snapshot.' : 'Ask your Boxplane operator to configure a provider connection for this project.'; $('#empty-action').textContent = '＋ Create sandbox'; }
    $$('.lifecycle-button').forEach(button => button.addEventListener('click', async () => {
      const { id, action } = button.dataset;
      const projectId = state.project.id;
      button.disabled = true;
      try {
        const response = await api(`/sandboxes/${encodeURIComponent(id)}/actions?projectId=${encodeURIComponent(projectId)}`, {
          method: 'POST', headers: { 'Idempotency-Key': crypto.randomUUID() }, body: JSON.stringify({ action })
        });
        addOperation({ id: response.operationId, sandboxId: id, projectId, action, state: response.state, updatedAt: new Date().toISOString() });
        pollOperation(response.operationId, projectId);
      } catch (error) {
        button.disabled = false;
        toast(error.message, true, `${title(action)} failed`);
      }
    }));
    $$('.delete-button').forEach(btn => btn.addEventListener('click', () => confirmDelete(btn.dataset.id, btn.dataset.name)));
  }
  async function loadData() {
    if (state.loading) return; state.loading = true; $('#refresh-button').classList.add('spinning');
    try {
      if (!state.token) { $('#token-dialog').showModal(); throw new Error('Enter your Boxplane API bearer token to continue.'); }
      const projects = await api('/projects'); state.projects = Array.isArray(projects) ? projects : (projects.items || []);
      if (!state.project && state.projects.length) state.project = state.projects[0];
      $('#project-menu').innerHTML = state.projects.map(p => `<button class="project-option" role="option" aria-selected="${p.id === state.project?.id}" data-project="${esc(p.id)}">${esc(p.name || p.id)}</button>`).join('');
      $('#project-menu').classList.toggle('hidden', state.projects.length <= 1);
      $('#project-switch').setAttribute('aria-expanded','false');
      $('#project-name').textContent = state.project?.name || 'No project'; $('#project-role').textContent = state.project ? title(state.project.role || 'member') : 'No access';
      $$('.project-option').forEach(option => option.addEventListener('click', () => {
        const next = state.projects.find(p => p.id === option.dataset.project); if (!next || next.id === state.project?.id) { $('#project-menu').classList.add('hidden'); return; }
        state.project = next; state.connections = []; state.inventory = []; $('#project-menu').classList.add('hidden'); renderInventory(); loadData();
      }));
      state.isOperator = state.projects.some(p => p.role === 'operator');
      $('#admin-panel').classList.toggle('hidden', !state.isOperator);
      $('#nav-users').classList.toggle('hidden', !state.isOperator);
      if (state.isOperator) {
        try { const all = await api('/connections'); state.allConnections = Array.isArray(all) ? all : (all.items || []); renderAdminConnections(); }
        catch (error) { state.allConnections = []; renderAdminConnections(); }
        try { const all = await api('/users'); state.users = Array.isArray(all) ? all : (all.items || []); await renderUsers(); }
        catch { state.users = []; await renderUsers(); } // a failed listing is not fatal; show the empty list
      }
      if (state.project) { const connections = await api(`/projects/${encodeURIComponent(state.project.id)}/connections`); state.connections = Array.isArray(connections) ? connections : (connections.items || []); }
      renderProviders();
      const results = await Promise.all(state.connections.map(async c => { try { const inv = await api(`/connections/${encodeURIComponent(pick(c,'id','ID'))}/inventory`); return { connection: c, inventory: inv }; } catch (error) { return { connection: c, error }; } }));
      state.inventory = results.flatMap(r => (pick(r.inventory,'items','Items') || []).map(x => {
        const nativeId = pick(x,'nativeId','NativeID'), sandboxId = pick(x,'sandboxId','SandboxID');
        return { ...x, id:sandboxId || nativeId || pick(x,'id','ID'), sandboxId, nativeId, name:pick(x,'name','Name'), state:pick(x,'state','State'), managed:!!pick(x,'managed','Managed'), observedAt:pick(x,'observedAt','ObservedAt'), connectionId:pick(x,'connectionId','ConnectionID') || pick(r.connection,'id','ID'), providerName:providerName(r.connection) };
      }));
      renderInventory();
      const times = results.map(r => pick(r.inventory,'syncedAt','SyncedAt')).filter(Boolean).sort((a,b) => new Date(b) - new Date(a));
      $('#sync-value').textContent = times.length ? date(times[0]) : 'No snapshot yet';
      const errors = results.filter(r => r.error || pick(r.inventory,'stale','Stale') || pick(r.inventory,'error','Error'));
      $('#sync-foot').textContent = errors.length ? `${errors.length} provider inventory request${errors.length > 1 ? 's' : ''} failed` : 'Snapshot time reported by connected providers';
      if (errors.length) toast(errors.map(r => `${providerName(r.connection)}: ${r.error?.message || pick(r.inventory,'error','Error') || 'showing a stale snapshot'}`).join(' · '), true, 'Inventory may be stale');
      setHealth(true);
    } catch (error) { setHealth(false); $('#inventory-body').innerHTML = `<tr><td colspan="6" class="loading-row">${esc(error.message)}</td></tr>`; $('#sync-value').textContent = 'Unavailable'; toast(error.message, true, 'Could not load workspace'); if (error.status === 401) $('#token-dialog').showModal(); }
    finally { state.loading = false; $('#refresh-button').classList.remove('spinning'); }
  }
  const openCreate = () => { clearError($('#create-error')); $('#create-dialog').showModal(); };
  async function createSandbox(event) {
    event.preventDefault(); clearError($('#create-error')); const formElement = event.currentTarget; const form = new FormData(formElement); const submit = $('#create-submit'); submit.disabled = true; submit.innerHTML = '<span class="spinner"></span> Creating…';
    const key = crypto.randomUUID ? crypto.randomUUID() : `${Date.now()}-${Math.random().toString(36).slice(2)}`;
    try {
      if (!state.project) throw new Error('No project is available for sandbox creation.');
      const response = await api(`/projects/${encodeURIComponent(state.project.id)}/sandboxes`, { method: 'POST', body: JSON.stringify({ connectionId: form.get('connectionId'), templateVersion: form.get('templateVersion'), idempotencyKey: key }) });
      $('#create-dialog').close(); formElement.reset(); formElement.elements.templateVersion.value = 'v1';
      const opId = pick(response,'operationId','OperationID'), sandboxId = pick(response,'sandboxId','SandboxID');
      addOperation({ id:opId, sandboxId, projectId:state.project.id, action:'create', state:pick(response,'state','State') || 'queued', updatedAt:new Date().toISOString() });
      toast('Track provisioning progress in Recent operations.', false, 'Sandbox request queued');
      pollOperation(opId, state.project.id); setTimeout(loadData, 1800);
    } catch (error) { showError($('#create-error'), error); }
    finally { submit.disabled = false; submit.innerHTML = 'Create sandbox <span>→</span>'; }
  }
  function confirmDelete(id, name) { state.currentDelete = { id, name }; $('#delete-copy').textContent = `${name} will be removed through its provider. This action cannot be undone.`; $('#delete-dialog').showModal(); }
  async function deleteSandbox() {
    const target = state.currentDelete; if (!target) return; const button = $('#confirm-delete'); button.disabled = true; button.textContent = 'Submitting…';
    try { const response = await api(`/sandboxes/${encodeURIComponent(target.id)}`, { method:'DELETE', headers:{ 'Idempotency-Key': crypto.randomUUID ? crypto.randomUUID() : `${Date.now()}` } }); $('#delete-dialog').close(); const opId = pick(response,'operationId','OperationID','id','ID'), projectId = state.project?.id; if (opId) { addOperation({ id:opId, sandboxId:target.id, projectId, action:'delete', state:pick(response,'state','State') || 'queued', updatedAt:new Date().toISOString() }); pollOperation(opId, projectId); }
      toast(opId ? 'Deletion request accepted. The row remains until the provider confirms removal.' : 'Deletion request accepted. Reload the view to see the provider result.', false, 'Delete requested'); setTimeout(loadData, 1500);
    } catch (error) { toast(`${error.message}${error.code ? ` (${error.code})` : ''}`, true, 'Delete failed'); }
    finally { button.disabled = false; button.textContent = 'Delete sandbox'; state.currentDelete = null; }
  }
  function addOperation(op) { const idx = state.operations.findIndex(x => x.id === op.id); if (idx >= 0) state.operations[idx] = { ...state.operations[idx], ...op }; else state.operations.unshift(op); renderOperations(); }
  function renderOperations() {
    const visible = state.operations.filter(op => !op.projectId || op.projectId === state.project?.id);
    const section = $('#operations-section'); section.classList.toggle('hidden', !visible.length);
    $('#operations-list').innerHTML = visible.map(op => { const status = normal(op.state); const busy = !terminalStates.has(status.replaceAll(' ', '')); return `<article class="operation-item"><span class="op-symbol">${op.action === 'delete' ? '⌫' : '＋'}</span><div class="op-main"><b>${esc(title(op.action))} ${esc(op.sandboxId || 'sandbox')}</b><small>Operation ${esc(op.id || '—')} · Updated ${esc(date(op.updatedAt))}</small>${op.reason ? `<span class="op-reason">${esc(op.reason)}</span>` : ''}</div><span class="pill ${esc(status.replaceAll(' ', '-'))}">${esc(title(op.state))}</span>${busy ? '<span class="spinner"></span>' : ''}</article>`; }).join('');
  }
  async function pollOperation(id, projectId = state.project?.id) {
    if (!id) return;
    for (let i=0; i<50; i++) {
      await new Promise(resolve => setTimeout(resolve, 1800));
      try { const data = await api(`/operations/${encodeURIComponent(id)}?projectId=${encodeURIComponent(projectId || '')}`); const raw = data.operation || data; const op = { id:pick(raw,'id','ID') || id, sandboxId:pick(raw,'sandboxId','SandboxID'), action:pick(raw,'action','Action'), state:pick(raw,'state','State'), reason:pick(raw,'reason','Reason'), updatedAt:pick(raw,'updatedAt','UpdatedAt') || new Date().toISOString(), projectId }; addOperation(op);
        if (terminalStates.has(normal(op.state).replaceAll(' ', ''))) { if (normal(op.state).includes('fail')) toast(op.reason || 'The operation failed. Review its status for details.', true, `${title(op.action || 'Sandbox')} failed`); else toast(`${title(op.action || 'Sandbox')} operation finished.`, false, 'Operation complete'); await loadData(); return; }
      } catch (error) { addOperation({ id, state:'unknown', reason:`Status check failed: ${error.message}` }); return; }
    }
    addOperation({ id, state:'reconciling', reason:'Still waiting for a confirmed provider result. You can leave this page; the operation will remain tracked.' });
  }
  function renderAdminConnections() {
    const list = $('#admin-connections');
    if (!state.allConnections.length) { list.innerHTML = `<div class="empty-state"><div class="empty-art">◈</div><h3>No connections yet</h3><p>Add a provider connection, test it, then grant it to a project.</p></div>`; return; }
    list.innerHTML = state.allConnections.map(c => {
      const grants = Array.isArray(c.grants) ? c.grants : [];
      const grantChips = grants.map(project => `<span class="grant-chip">${esc(project)}<button type="button" class="chip-x" data-revoke-project="${esc(project)}" data-revoke-id="${esc(c.id)}" aria-label="Revoke ${esc(project)}">×</button></span>`).join('');
      return `<article class="provider-card admin-card" data-connection="${esc(c.id)}"><div class="provider-badge">${esc((providerName(c)[0] || 'P').toUpperCase())}</div><div class="provider-info"><b>${esc(providerName(c))}</b><small>${esc(title(c.type))} · ${esc(c.endpoint || 'no endpoint')} · ${esc(c.source === 'env' ? 'server config' : 'runtime')}</small><div class="provider-capabilities">${(c.capabilities || []).map(x => `<span class="capability">${esc(title(x))}</span>`).join('') || '<span class="capability">No capabilities reported</span>'}</div>
        <div class="grant-row"><span class="grant-label">Grants:</span>${grantChips || '<span class="grant-none">none</span>'}<span class="grant-add"><input type="text" placeholder="project id" aria-label="Project to grant"><button type="button" class="text-button" data-grant-id="${esc(c.id)}">Grant</button></span></div></div><div class="admin-actions">${c.source === 'api' ? `<button type="button" class="small-action" data-remove-id="${esc(c.id)}" title="Remove connection">⌫</button>` : ''}</div></article>`;
    }).join('');
    $$('#admin-connections [data-grant-id]').forEach(button => button.addEventListener('click', async () => {
      const input = button.parentElement.querySelector('input');
      const project = input.value.trim();
      if (!project) { toast('Enter a project id first.', true); return; }
      try { await api(`/projects/${encodeURIComponent(project)}/connections/${encodeURIComponent(button.dataset.grantId)}`, { method: 'PUT' }); toast(`Granted to ${project}.`, false, 'Connection granted'); await loadData(); }
      catch (error) { toast(error.message, true, 'Grant failed'); }
    }));
    $$('#admin-connections [data-revoke-project]').forEach(button => button.addEventListener('click', async () => {
      try { await api(`/projects/${encodeURIComponent(button.dataset.revokeProject)}/connections/${encodeURIComponent(button.dataset.revokeId)}`, { method: 'DELETE' }); toast(`Revoked from ${button.dataset.revokeProject}.`, false, 'Grant revoked'); await loadData(); }
      catch (error) { toast(error.message, true, 'Revoke failed'); }
    }));
    $$('#admin-connections [data-remove-id]').forEach(button => button.addEventListener('click', async () => {
      if (!confirm('Remove this connection? Members lose access immediately.')) return;
      try { await api(`/connections/${encodeURIComponent(button.dataset.removeId)}`, { method: 'DELETE' }); toast('Connection removed.', false, 'Connection removed'); await loadData(); }
      catch (error) { toast(error.message, true, 'Remove failed'); }
    }));
  }
  function connectionSpecFromForm(form, includeToken) {
    const data = new FormData(form);
    const jsonField = value => { const raw = (data.get(value) || '').trim(); if (!raw) return undefined; try { return JSON.parse(raw); } catch { throw new Error(`${value} must be valid JSON`); } };
    const spec = { type: data.get('type'), name: data.get('name') || undefined, tokenEnv: data.get('tokenEnv') || undefined, url: data.get('url') || undefined, path: data.get('path') || undefined, projectID: data.get('projectID') || undefined, templates: jsonField('templates'), resources: jsonField('resources') };
    const id = (data.get('id') || '').trim();
    if (id) spec.id = id;
    for (const key of Object.keys(spec)) if (spec[key] === undefined) delete spec[key];
    if (includeToken) { const token = (data.get('token') || '').trim(); if (token) spec.token = token; }
    return spec;
  }
  async function testConnection(form) {
    clearError($('#connection-error'));
    const result = $('#connection-test-result');
    result.classList.remove('hidden');
    result.innerHTML = '<span class="spinner"></span> Testing connection…';
    try {
      const spec = connectionSpecFromForm(form, true);
      const response = await api('/connections/test', { method: 'POST', body: JSON.stringify(spec) });
      const steps = (response.steps || []).map(step => `<li class="${step.status === 'pass' ? 'pass' : 'fail'}">${esc(title(step.name))}: ${esc(step.status)}${step.detail ? ` — ${esc(step.detail)}` : ''}</li>`).join('');
      result.innerHTML = `<ul class="test-steps">${steps}</ul>${response.inventoryItems !== undefined ? `<p class="form-hint">Inventory: ${response.inventoryItems} item(s)${response.inventoryHasMore ? ' on the first page' : ''}.</p>` : ''}`;
    } catch (error) { result.classList.add('hidden'); showError($('#connection-error'), error); }
  }
  async function saveConnection(event) {
    event.preventDefault(); clearError($('#connection-error'));
    const form = event.currentTarget, submit = $('#connection-submit');
    submit.disabled = true; submit.innerHTML = '<span class="spinner"></span> Saving…';
    try {
      const spec = connectionSpecFromForm(form, false);
      const response = await api('/connections', { method: 'POST', body: JSON.stringify(spec) });
      $('#connection-dialog').close(); form.reset();
      toast(`Connection ${response.id} saved. Grant it to a project to make it usable.`, false, 'Connection saved');
      await loadData();
    } catch (error) { showError($('#connection-error'), error); }
    finally { submit.disabled = false; submit.innerHTML = 'Save connection <span>→</span>'; }
  }

  async function renderUsers() {
    const list = $('#users-list');
    if (!state.users.length) { list.innerHTML = `<div class="empty-state"><div class="empty-art">◍</div><h3>No runtime users yet</h3><p>Add a member or operator, then issue them an API token.</p></div>`; return; }
    const withTokens = await Promise.all(state.users.map(async u => {
      try { const tokens = await api(`/users/${encodeURIComponent(u.actorId)}/tokens`); return { ...u, tokens: Array.isArray(tokens) ? tokens : [] }; }
      catch { return { ...u, tokens: [] }; } // token metadata is best-effort; a failed fetch renders the card without rows
    }));
    list.innerHTML = withTokens.map(u => {
      const projects = Object.entries(u.projects || {}).map(([id, role]) => `<span class="grant-chip">${esc(id)} · ${esc(title(role))}</span>`).join('');
      const active = (u.tokens || []).filter(t => t.active).length;
      const tokenRows = (u.tokens || []).slice(0, 4).map(t => {
        const revokeButton = t.active
          ? `<button type="button" class="chip-x" data-revoke-token="${esc(t.id)}" data-revoke-actor="${esc(u.actorId)}" title="Revoke token" aria-label="Revoke ${esc(t.name || t.id)}">×</button>`
          : '';
        const status = t.active ? 'active' : 'revoked';
        return `<div class="token-row ${t.active ? '' : 'revoked'}"><span class="token-name">${esc(t.name || t.id)}</span><span class="token-meta">${status} · ${esc(date(t.createdAt))}</span>${revokeButton}</div>`;
      }).join('');
      return `<article class="provider-card admin-card" data-actor="${esc(u.actorId)}"><div class="provider-badge">${esc((u.actorId[0] || 'U').toUpperCase())}</div><div class="provider-info"><b>${esc(u.actorId)}</b><small>${esc(title(u.role))} · ${active} active token(s)</small><div class="provider-capabilities">${projects || '<span class="capability">No projects</span>'}</div><div class="token-list">${tokenRows || ''}</div></div><div class="admin-actions"><button type="button" class="text-button" data-edit-user="${esc(u.actorId)}">Edit</button><button type="button" class="text-button" data-issue-token="${esc(u.actorId)}">Issue token</button><button type="button" class="small-action" data-delete-user="${esc(u.actorId)}" title="Delete user">⌫</button></div></article>`;
    }).join('');
    $$('#users-list [data-issue-token]').forEach(button => button.addEventListener('click', async () => {
      const actor = button.dataset.issueToken;
      try {
        const response = await api(`/users/${encodeURIComponent(actor)}/tokens`, { method: 'POST', body: JSON.stringify({ name: 'issued from dashboard' }) });
        $('#token-reveal').textContent = response.token;
        $('#credential-dialog').showModal();
      } catch (error) { toast(error.message, true, 'Token issue failed'); }
    }));
    $$('#users-list [data-revoke-token]').forEach(button => button.addEventListener('click', async () => {
      try { await api(`/users/${encodeURIComponent(button.dataset.revokeActor)}/tokens/${encodeURIComponent(button.dataset.revokeToken)}`, { method: 'DELETE' }); toast('Token revoked.', false, 'Token revoked'); await renderUsers(); }
      catch (error) { toast(error.message, true, 'Revoke failed'); }
    }));
    $$('#users-list [data-edit-user]').forEach(button => button.addEventListener('click', () => openUserDialog(button.dataset.editUser)));
    $$('#users-list [data-delete-user]').forEach(button => button.addEventListener('click', async () => {
      const actor = button.dataset.deleteUser;
      if (!confirm(`Delete ${actor} and revoke all their tokens?`)) return;
      try { await api(`/users/${encodeURIComponent(actor)}`, { method: 'DELETE' }); toast(`${actor} removed.`, false, 'User deleted'); await loadData(); }
      catch (error) { toast(error.message, true, 'Delete failed'); }
    }));
  }
  function openUserDialog(actorId) {
    clearError($('#user-error'));
    const form = $('#user-form');
    form.reset();
    $('#user-dialog-title').textContent = actorId ? `Edit ${actorId}` : 'Add a user';
    if (actorId) {
      const user = state.users.find(u => u.actorId === actorId);
      if (user) {
        form.elements.actorId.value = user.actorId;
        form.elements.actorId.disabled = true;
        form.elements.role.value = user.role || 'member';
        form.elements.projects.value = Object.keys(user.projects || {}).join(', ');
        form.elements.projectRoles.value = Object.entries(user.projects || {}).length ? JSON.stringify(user.projects) : '';
        form.elements.connections.value = user.connections && Object.keys(user.connections).length ? JSON.stringify(user.connections) : '';
      }
    } else {
      form.elements.actorId.disabled = false;
    }
    form.dataset.editing = actorId || '';
    $('#user-dialog').showModal();
  }
  async function saveUser(event) {
    event.preventDefault(); clearError($('#user-error'));
    const form = event.currentTarget, submit = $('#user-submit');
    submit.disabled = true; submit.innerHTML = '<span class="spinner"></span> Saving…';
    try {
      const data = new FormData(form);
      const formText = name => { const v = data.get(name); return typeof v === 'string' ? v : ''; };
      const jsonField = name => { const raw = formText(name).trim(); if (!raw) return undefined; try { return JSON.parse(raw); } catch { throw new Error(`${name} must be valid JSON`); } };
      const roles = jsonField('projectRoles');
      const projects = {};
      for (const id of formText('projects').split(',').map(x => x.trim()).filter(Boolean)) {
        projects[id] = roles?.[id] || formText('role');
      }
      if (roles) {
        for (const [id, role] of Object.entries(roles)) {
          projects[id] = role;
        }
      }
      const body = { role: formText('role'), projects };
      const connections = jsonField('connections');
      if (connections) body.connections = connections;
      const editing = form.dataset.editing;
      const response = editing
        ? await api(`/users/${encodeURIComponent(editing)}`, { method: 'PUT', body: JSON.stringify(body) })
        : await api('/users', { method: 'POST', body: JSON.stringify({ ...body, actorId: formText('actorId').trim() }) });
      $('#user-dialog').close(); form.reset();
      toast(editing ? `${response.actorId} updated.` : `${response.actorId} added. Issue them a token next.`, false, editing ? 'User updated' : 'User added');
      await loadData();
    } catch (error) { showError($('#user-error'), error); }
    finally { submit.disabled = false; submit.innerHTML = 'Save user <span>→</span>'; }
  }

  function switchPage(page) {
    if (!['inventory', 'providers', 'users'].includes(page) || (page === 'users' && !state.isOperator)) page = 'inventory';
    for (const id of ['inventory-page', 'providers-page', 'users-page']) { const el = $(`#${id}`); if (el) el.classList.toggle('hidden', !id.startsWith(page)); }
    $$('.nav-item').forEach(a => a.classList.toggle('active', a.dataset.page === page));
    $('#crumb').textContent = { inventory: 'Sandboxes', providers: 'Providers', users: 'Users' }[page];
    history.replaceState(null, '', `#${page}`);
  }
  function init() {
    $$('.nav-item').forEach(a => a.addEventListener('click', e => { e.preventDefault(); switchPage(a.dataset.page); }));
    $('#project-switch').addEventListener('click', () => { const menu = $('#project-menu'); if (state.projects.length > 1) { menu.classList.toggle('hidden'); $('#project-switch').setAttribute('aria-expanded', String(!menu.classList.contains('hidden'))); } });
    document.addEventListener('click', e => { if (!e.target.closest('#project-switch') && !e.target.closest('#project-menu')) { $('#project-menu').classList.add('hidden'); $('#project-switch').setAttribute('aria-expanded','false'); } });
    $('#open-create').addEventListener('click', openCreate); $('#empty-action').addEventListener('click', openCreate);
    $('#create-form').addEventListener('submit', createSandbox); $('#confirm-delete').addEventListener('click', deleteSandbox);
    $('#token-button').addEventListener('click', () => { $('#token-form').elements.token.value = state.token; $('#token-dialog').showModal(); });
    $('#token-form').addEventListener('submit', e => { e.preventDefault(); state.token = new FormData(e.currentTarget).get('token').trim(); sessionStorage.setItem('boxplane-token', state.token); location.reload(); });
    $$('[data-close]').forEach(b => b.addEventListener('click', () => { if (b.dataset.close !== 'token-dialog' || state.token) $(`#${b.dataset.close}`).close(); }));
    $('#open-add-user').addEventListener('click', () => openUserDialog(''));
    $('#user-form').addEventListener('submit', saveUser);
    $('#users-refresh').addEventListener('click', () => loadData());
    $('#token-copy-button').addEventListener('click', () => { navigator.clipboard?.writeText($('#token-reveal').textContent || '').then(() => toast('Token copied to clipboard.', false, 'Copied')).catch(() => {}); });
    $('#user-dialog').addEventListener('click', e => { if (e.target === e.currentTarget) e.currentTarget.close(); });
    $('#credential-dialog').addEventListener('click', e => { if (e.target === e.currentTarget) e.currentTarget.close(); });
    $('#open-add-connection').addEventListener('click', () => { clearError($('#connection-error')); $('#connection-test-result').classList.add('hidden'); $('#connection-dialog').showModal(); });
    $('#connection-type').addEventListener('change', e => { const type = e.target.value; $('#field-url').classList.toggle('hidden', type === 'fixture'); $('#field-path').classList.toggle('hidden', type !== 'fixture'); $('#field-project-id').classList.toggle('hidden', type !== 'differently'); });
    $('#connection-test').addEventListener('click', () => testConnection($('#connection-form')));
    $('#connection-form').addEventListener('submit', saveConnection);
    $('#connection-dialog').addEventListener('click', e => { if (e.target === e.currentTarget) e.currentTarget.close(); });
    $('#refresh-button').addEventListener('click', loadData); $('#sync-button').addEventListener('click', loadData); $('#provider-refresh').addEventListener('click', loadData); $('#search-input').addEventListener('input', renderInventory); $('#filter-select').addEventListener('change', renderInventory);
    $('#clear-operations').addEventListener('click', () => { state.operations = state.operations.filter(o => !terminalStates.has(normal(o.state).replaceAll(' ', ''))); renderOperations(); });
    $('#create-dialog').addEventListener('click', e => { if (e.target === e.currentTarget) e.currentTarget.close(); }); $('#delete-dialog').addEventListener('click', e => { if (e.target === e.currentTarget) e.currentTarget.close(); }); $('#token-dialog').addEventListener('click', e => { if (e.target === e.currentTarget && state.token) e.currentTarget.close(); });
    switchPage(location.hash === '#providers' ? 'providers' : 'inventory'); if (state.token) loadData(); else { $('#token-dialog .close-button').hidden = true; $('#token-dialog').showModal(); }
  }
  document.addEventListener('DOMContentLoaded', init);
})();
