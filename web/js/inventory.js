/* Boxplane dashboard — Sandboxes (inventory) page. */
window.BP = window.BP || {};

(() => {
  'use strict';

  const { $, $$, esc, pick, normal, title, date, icons, toast, showError, clearError } = BP.util;
  const { api, uuid } = BP;

  /* ---------- Row helpers ---------- */

  function lifecycleActions(st) {
    if (st === 'running') return ['stop'];
    if (st === 'stopped') return ['start', 'resume'];
    return [];
  }

  function lifecycleButtons(available, connection, itemId) {
    return available
      .filter(action => connection?.capabilities?.includes(action))
      .map(action => `<button type="button" class="lifecycle-button" data-id="${esc(itemId)}" data-action="${action}">${title(action)}</button>`)
      .join('');
  }

  function actionsCell(isManaged, itemId, name, buttons) {
    if (!isManaged || !itemId) return '<span class="external-label">No actions</span>';
    const del = `<button class="small-action delete-button" data-id="${esc(itemId)}" data-name="${esc(name)}" title="Delete sandbox" aria-label="Delete ${esc(name)}">${icons.trash}</button>`;
    return `<div class="row-actions">${buttons}${del}</div>`;
  }

  function emptyCopyText() {
    const state = BP.state;
    if (state.inventory.length) return 'Try a different search or filter.';
    if (state.connections.length) return 'No resources appear in the current provider snapshot.';
    return 'Ask your Boxplane operator to configure a provider connection for this project.';
  }

  function inventoryRow(x) {
    const state = BP.state;
    const c = state.connections.find(a => a.id === (x.connectionId || x.providerConnectionId));
    const provider = x.providerName || (c ? BP.providerName(c) : title(x.provider || x.type || 'Provider'));
    const nativeId = pick(x, 'nativeId', 'NativeID');
    const itemId = pick(x, 'id', 'ID', 'sandboxId', 'SandboxID');
    const id = nativeId || itemId || 'Resource ID unavailable';
    const name = pick(x, 'name', 'Name') || (nativeId ? `Sandbox ${nativeId}` : `Sandbox ${itemId || ''}`);
    const isManaged = !!pick(x, 'managed', 'Managed');
    const st = normal(pick(x, 'state', 'State', 'status', 'Status'));
    const buttons = lifecycleButtons(lifecycleActions(st), c, itemId);
    const actions = actionsCell(isManaged, itemId, name, buttons);
    const icon = isManaged ? icons.box : icons.plug;
    const iconClass = isManaged ? '' : 'external';
    const ownershipClass = isManaged ? 'managed-text' : '';
    const ownership = isManaged ? 'Managed' : 'External · read-only';
    const observed = esc(date(pick(x, 'observedAt', 'ObservedAt', 'lastSeen', 'LastSeen')));
    return `<tr>
        <td><div class="resource-cell">
          <span class="resource-icon ${iconClass}" aria-hidden="true">${icon}</span>
          <span class="resource-meta"><b>${esc(name)}</b><small>${esc(id)}</small></span>
        </div></td>
        <td><span class="provider-cell"><span class="provider-logo" aria-hidden="true">${esc(provider[0]?.toUpperCase() || 'P')}</span>${esc(provider)}</span></td>
        <td><span class="pill ${esc(st.replaceAll(' ', '-'))}">${esc(title(st))}</span></td>
        <td><span class="ownership ${ownershipClass}">${ownership}</span></td>
        <td>${observed}</td>
        <td>${actions}</td>
      </tr>`;
  }

  /* ---------- Rendering ---------- */

  function renderInventory() {
    const state = BP.state;
    const query = $('#search-input')?.value.trim().toLowerCase() || '';
    const filter = $('#filter-select')?.value || 'all';
    const items = state.inventory.filter(x =>
      (filter === 'all' || (filter === 'managed') === !!x.managed) &&
      (!query || `${x.name || ''} ${x.nativeId || ''} ${x.id || ''} ${x.type || ''}`.toLowerCase().includes(query)));
    const managed = state.inventory.filter(x => x.managed).length;

    $('#total-count').textContent = state.inventory.length;
    $('#managed-count').textContent = managed;
    $('#external-count').textContent = state.inventory.length - managed;
    $('#nav-count').textContent = state.inventory.length;
    $('#inventory-caption').textContent = state.inventory.length
      ? `${items.length} shown · ${state.inventory.length} total`
      : 'No resources in the current snapshot';

    $('#inventory-body').innerHTML = items.map(inventoryRow).join('');

    const isEmpty = !items.length;
    $('#empty-state').classList.toggle('hidden', !isEmpty);
    $('.table-wrap').classList.toggle('hidden', isEmpty);
    if (isEmpty) {
      $('#empty-copy').textContent = emptyCopyText();
      $('#empty-action').textContent = '＋ Create sandbox';
    }

    $$('.lifecycle-button').forEach(button => button.addEventListener('click', () => {
      void startLifecycle(button);
    }));
    $$('.delete-button').forEach(btn => btn.addEventListener('click', () => confirmDelete(btn.dataset.id, btn.dataset.name)));
  }

  async function startLifecycle(button) {
    const { id, action } = button.dataset;
    const projectId = BP.state.project.id;
    button.disabled = true;
    try {
      const response = await api(`/sandboxes/${encodeURIComponent(id)}/actions?projectId=${encodeURIComponent(projectId)}`, {
        method: 'POST',
        headers: { 'Idempotency-Key': uuid() },
        body: JSON.stringify({ action }),
      });
      BP.addOperation({ id: response.operationId, sandboxId: id, projectId, action, state: response.state, updatedAt: new Date().toISOString() });
      void BP.pollOperation(response.operationId, projectId);
    } catch (error) {
      button.disabled = false;
      toast(error.message, true, `${title(action)} failed`);
    }
  }

  /* ---------- Create ---------- */

  const openCreate = () => {
    clearError($('#create-error'));
    $('#create-dialog').showModal();
  };

  async function createSandbox(event) {
    event.preventDefault();
    clearError($('#create-error'));
    const state = BP.state;
    const formElement = event.currentTarget;
    const form = new FormData(formElement);
    const submit = $('#create-submit');
    submit.disabled = true;
    submit.innerHTML = '<span class="spinner" aria-hidden="true"></span> Creating…';
    try {
      if (!state.project) throw new Error('No project is available for sandbox creation.');
      const key = uuid();
      const response = await api(`/projects/${encodeURIComponent(state.project.id)}/sandboxes`, {
        method: 'POST',
        body: JSON.stringify({ connectionId: form.get('connectionId'), templateVersion: form.get('templateVersion'), idempotencyKey: key }),
      });
      $('#create-dialog').close();
      formElement.reset();
      formElement.elements.templateVersion.value = 'v1';
      const opId = pick(response, 'operationId', 'OperationID');
      const sandboxId = pick(response, 'sandboxId', 'SandboxID');
      BP.addOperation({ id: opId, sandboxId, projectId: state.project.id, action: 'create', state: pick(response, 'state', 'State') || 'queued', updatedAt: new Date().toISOString() });
      toast('Track provisioning progress in Recent operations.', false, 'Sandbox request queued');
      void BP.pollOperation(opId, state.project.id);
      setTimeout(() => { void BP.loadData(); }, 1800);
    } catch (error) {
      showError($('#create-error'), error);
    } finally {
      submit.disabled = false;
      submit.innerHTML = 'Create sandbox <span aria-hidden="true">→</span>';
    }
  }

  /* ---------- Delete ---------- */

  function confirmDelete(id, name) {
    BP.state.currentDelete = { id, name };
    $('#delete-copy').textContent = `${name} will be removed through its provider. This action cannot be undone.`;
    $('#delete-dialog').showModal();
  }

  async function deleteSandbox() {
    const state = BP.state;
    const target = state.currentDelete;
    if (!target) return;
    const button = $('#confirm-delete');
    button.disabled = true;
    button.textContent = 'Submitting…';
    try {
      const response = await api(`/sandboxes/${encodeURIComponent(target.id)}`, {
        method: 'DELETE',
        headers: { 'Idempotency-Key': uuid() },
      });
      $('#delete-dialog').close();
      const opId = pick(response, 'operationId', 'OperationID', 'id', 'ID');
      const projectId = state.project?.id;
      if (opId) {
        BP.addOperation({ id: opId, sandboxId: target.id, projectId, action: 'delete', state: pick(response, 'state', 'State') || 'queued', updatedAt: new Date().toISOString() });
        void BP.pollOperation(opId, projectId);
      }
      const msg = opId
        ? 'Deletion request accepted. The row remains until the provider confirms removal.'
        : 'Deletion request accepted. Reload the view to see the provider result.';
      toast(msg, false, 'Delete requested');
      setTimeout(() => { void BP.loadData(); }, 1500);
    } catch (error) {
      const codeSuffix = error.code ? ` (${error.code})` : '';
      toast(`${error.message}${codeSuffix}`, true, 'Delete failed');
    } finally {
      button.disabled = false;
      button.textContent = 'Delete sandbox';
      state.currentDelete = null;
    }
  }

  BP.renderInventory = renderInventory;
  BP.openCreate = openCreate;
  BP.createSandbox = createSandbox;
  BP.deleteSandbox = deleteSandbox;
})();
