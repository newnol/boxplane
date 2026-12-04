/* Boxplane dashboard — Connections (providers) page. */
window.BP = window.BP || {};

(() => {
  'use strict';

  const { $, $$, esc, title, normal, toast, showError, clearError, confirmDialog } = BP.util;
  const { api } = BP;

  /* ---------- Project-scoped providers ---------- */

  function renderProviders() {
    const state = BP.state;
    const list = $('#providers-list');
    if (!state.connections.length) {
      list.innerHTML = `<div class="empty-state">
        <div class="empty-art" aria-hidden="true">${BP.util.icons.plug}</div>
        <h3>No configured connections</h3>
        <p>Ask your Boxplane operator to configure a provider connection and grant it to this project.</p>
      </div>`;
    } else {
      list.innerHTML = state.connections.map(c => {
        const caps = Array.isArray(c.capabilities)
          ? c.capabilities
          : Object.entries(c.capabilities || {}).filter(([, v]) => !!v).map(([k]) => k);
        const status = normal(c.status || 'connected');
        const isGood = ['connected', 'ready', 'healthy', 'online', 'ok'].some(s => status.includes(s));
        return `<article class="provider-card">
          <div class="provider-badge" aria-hidden="true">${esc((BP.providerName(c)[0] || 'P').toUpperCase())}</div>
          <div class="provider-info">
            <b>${esc(BP.providerName(c))}</b>
            <small>${esc(title(c.type))} · ${esc(c.endpoint || 'Endpoint not reported')}</small>
            <div class="provider-capabilities">${caps.length
              ? caps.map(x => `<span class="capability">${esc(title(x))}</span>`).join('')
              : '<span class="capability">Capabilities not reported</span>'}</div>
          </div>
          <span class="provider-state ${isGood ? '' : 'dim'}">${esc(title(c.status || 'Connected'))}</span>
        </article>`;
      }).join('');
    }

    const select = $('#create-connection');
    select.innerHTML = `<option value="">Select a provider</option>` +
      state.connections.map(c => `<option value="${esc(c.id)}">${esc(BP.providerName(c))} · ${esc(title(c.type))}</option>`).join('');
    const open = $('#open-create');
    open.disabled = state.connections.length === 0;
    open.title = state.connections.length ? '' : 'A provider connection must be configured and granted to this project first';
    $('#empty-action').classList.toggle('hidden', state.connections.length === 0);
  }

  /* ---------- Operator: workspace connections ---------- */

  function renderAdminConnections() {
    const state = BP.state;
    const list = $('#admin-connections');
    if (!state.allConnections.length) {
      list.innerHTML = `<div class="empty-state">
        <div class="empty-art" aria-hidden="true">${BP.util.icons.plug}</div>
        <h3>No connections yet</h3>
        <p>Add a provider connection, test it, then grant it to a project.</p>
      </div>`;
      return;
    }
    list.innerHTML = state.allConnections.map(c => {
      const grants = Array.isArray(c.grants) ? c.grants : [];
      const grantChips = grants.map(project =>
        `<span class="grant-chip">${esc(project)}<button type="button" class="chip-x" data-revoke-project="${esc(project)}" data-revoke-id="${esc(c.id)}" aria-label="Revoke ${esc(project)}">×</button></span>`).join('');
      const caps = Array.isArray(c.capabilities) ? c.capabilities : [];
      return `<article class="provider-card admin-card" data-connection="${esc(c.id)}">
        <div class="provider-badge" aria-hidden="true">${esc((BP.providerName(c)[0] || 'P').toUpperCase())}</div>
        <div class="provider-info">
          <b>${esc(BP.providerName(c))}</b>
          <small>${esc(title(c.type))} · ${esc(c.endpoint || 'no endpoint')} · ${esc(c.source === 'env' ? 'server config' : 'runtime')}</small>
          <div class="provider-capabilities">${caps.map(x => `<span class="capability">${esc(title(x))}</span>`).join('') || '<span class="capability">No capabilities reported</span>'}</div>
          <div class="grant-row">
            <span class="grant-label">Grants:</span>
            ${grantChips || '<span class="grant-none">none</span>'}
            <span class="grant-add"><input type="text" placeholder="project id" aria-label="Project to grant"><button type="button" class="text-button" data-grant-id="${esc(c.id)}">Grant</button></span>
          </div>
        </div>
        <div class="admin-actions">${c.source === 'api'
          ? `<button type="button" class="small-action" data-remove-id="${esc(c.id)}" title="Remove connection" aria-label="Remove connection">${BP.util.icons.trash}</button>`
          : ''}</div>
      </article>`;
    }).join('');

    $$('#admin-connections [data-grant-id]').forEach(button => button.addEventListener('click', async () => {
      const input = button.parentElement.querySelector('input');
      const project = input.value.trim();
      if (!project) { toast('Enter a project id first.', true); return; }
      try {
        await api(`/projects/${encodeURIComponent(project)}/connections/${encodeURIComponent(button.dataset.grantId)}`, { method: 'PUT' });
        toast(`Granted to ${project}.`, false, 'Connection granted');
        await BP.loadData();
      } catch (error) { toast(error.message, true, 'Grant failed'); }
    }));

    $$('#admin-connections [data-revoke-project]').forEach(button => button.addEventListener('click', async () => {
      try {
        await api(`/projects/${encodeURIComponent(button.dataset.revokeProject)}/connections/${encodeURIComponent(button.dataset.revokeId)}`, { method: 'DELETE' });
        toast(`Revoked from ${button.dataset.revokeProject}.`, false, 'Grant revoked');
        await BP.loadData();
      } catch (error) { toast(error.message, true, 'Revoke failed'); }
    }));

    $$('#admin-connections [data-remove-id]').forEach(button => button.addEventListener('click', async () => {
      const id = button.dataset.removeId;
      const ok = await confirmDialog({
        title: 'Remove this connection?',
        copy: `${id} will be removed and members lose access immediately. This action cannot be undone.`,
        okLabel: 'Remove connection',
      });
      if (!ok) return;
      try {
        await api(`/connections/${encodeURIComponent(id)}`, { method: 'DELETE' });
        toast('Connection removed.', false, 'Connection removed');
        await BP.loadData();
      } catch (error) { toast(error.message, true, 'Remove failed'); }
    }));
  }

  /* ---------- Add / test connection form ---------- */

  function connectionSpecFromForm(form, includeToken) {
    const data = new FormData(form);
    const jsonField = value => {
      const raw = (data.get(value) || '').trim();
      if (!raw) return undefined;
      try { return JSON.parse(raw); } catch { throw new Error(`${value} must be valid JSON`); }
    };
    const spec = {
      type: data.get('type'),
      name: data.get('name') || undefined,
      tokenEnv: data.get('tokenEnv') || undefined,
      url: data.get('url') || undefined,
      path: data.get('path') || undefined,
      projectID: data.get('projectID') || undefined,
      templates: jsonField('templates'),
      resources: jsonField('resources'),
    };
    const id = (data.get('id') || '').trim();
    if (id) spec.id = id;
    for (const key of Object.keys(spec)) if (spec[key] === undefined) delete spec[key];
    if (includeToken) {
      const token = (data.get('token') || '').trim();
      if (token) spec.token = token;
    }
    return spec;
  }

  function testStepItem(step) {
    const cls = step.status === 'pass' ? 'pass' : 'fail';
    const detail = step.detail ? ` — ${esc(step.detail)}` : '';
    return `<li class="${cls}">${esc(title(step.name))}: ${esc(step.status)}${detail}</li>`;
  }

  function inventoryNote(response) {
    if (response.inventoryItems === undefined) return '';
    const more = response.inventoryHasMore ? ' on the first page' : '';
    return `<p class="form-hint">Inventory: ${response.inventoryItems} item(s)${more}.</p>`;
  }

  function testResultHtml(response) {
    const steps = (response.steps || []).map(testStepItem).join('');
    return `<ul class="test-steps">${steps}</ul>${inventoryNote(response)}`;
  }

  async function testConnection(form) {
    clearError($('#connection-error'));
    const result = $('#connection-test-result');
    result.classList.remove('hidden');
    result.innerHTML = '<span class="spinner" aria-hidden="true"></span> Testing connection…';
    try {
      const spec = connectionSpecFromForm(form, true);
      const response = await api('/connections/test', { method: 'POST', body: JSON.stringify(spec) });
      result.innerHTML = testResultHtml(response);
    } catch (error) {
      result.classList.add('hidden');
      showError($('#connection-error'), error);
    }
  }

  async function saveConnection(event) {
    event.preventDefault();
    clearError($('#connection-error'));
    const form = event.currentTarget;
    const submit = $('#connection-submit');
    submit.disabled = true;
    submit.innerHTML = '<span class="spinner" aria-hidden="true"></span> Saving…';
    try {
      const spec = connectionSpecFromForm(form, false);
      const response = await api('/connections', { method: 'POST', body: JSON.stringify(spec) });
      $('#connection-dialog').close();
      form.reset();
      toast(`Connection ${response.id} saved. Grant it to a project to make it usable.`, false, 'Connection saved');
      await BP.loadData();
    } catch (error) {
      showError($('#connection-error'), error);
    } finally {
      submit.disabled = false;
      submit.innerHTML = 'Save connection <span aria-hidden="true">→</span>';
    }
  }

  function openConnectionDialog() {
    clearError($('#connection-error'));
    $('#connection-test-result').classList.add('hidden');
    $('#connection-dialog').showModal();
  }

  function initProviderForm() {
    $('#connection-type').addEventListener('change', e => {
      const type = e.target.value;
      $('#field-url').classList.toggle('hidden', type === 'fixture');
      $('#field-path').classList.toggle('hidden', type !== 'fixture');
      $('#field-project-id').classList.toggle('hidden', type !== 'differently');
    });
    $('#connection-test').addEventListener('click', () => testConnection($('#connection-form')));
    $('#connection-form').addEventListener('submit', saveConnection);
    $('#open-add-connection').addEventListener('click', openConnectionDialog);
  }

  BP.renderProviders = renderProviders;
  BP.renderAdminConnections = renderAdminConnections;
  BP.initProviderForm = initProviderForm;
})();
