/* Boxplane dashboard — Users page (operator only). */
window.BP = window.BP || {};

(() => {
  'use strict';

  const { $, $$, esc, title, date, toast, showError, clearError, confirmDialog } = BP.util;
  const { api } = BP;

  async function renderUsers() {
    const state = BP.state;
    const list = $('#users-list');
    if (!state.users.length) {
      list.innerHTML = `<div class="empty-state">
        <div class="empty-art" aria-hidden="true"><svg viewBox="0 0 24 24" width="22" height="22" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><circle cx="9" cy="8" r="3.5"/><path d="M2.5 20a6.5 6.5 0 0 1 13 0M16 4.6a3.5 3.5 0 0 1 0 6.8M17.5 14.4a6.5 6.5 0 0 1 4 5.6"/></svg></div>
        <h3>No runtime users yet</h3>
        <p>Add a member or operator, then issue them an API token.</p>
      </div>`;
      return;
    }
    const withTokens = await Promise.all(state.users.map(async u => {
      try {
        const tokens = await api(`/users/${encodeURIComponent(u.actorId)}/tokens`);
        return { ...u, tokens: Array.isArray(tokens) ? tokens : [] };
      } catch {
        return { ...u, tokens: [] }; // token metadata is best-effort; a failed fetch renders the card without rows
      }
    }));
    list.innerHTML = withTokens.map(u => {
      const projects = Object.entries(u.projects || {})
        .map(([id, role]) => `<span class="grant-chip">${esc(id)} · ${esc(title(role))}</span>`).join('');
      const active = (u.tokens || []).filter(t => t.active).length;
      const tokenRows = (u.tokens || []).slice(0, 4).map(t => {
        const revokeButton = t.active
          ? `<button type="button" class="chip-x" data-revoke-token="${esc(t.id)}" data-revoke-actor="${esc(u.actorId)}" title="Revoke token" aria-label="Revoke ${esc(t.name || t.id)}">×</button>`
          : '';
        return `<div class="token-row ${t.active ? '' : 'revoked'}">
          <span class="token-name">${esc(t.name || t.id)}</span>
          <span class="token-meta">${t.active ? 'active' : 'revoked'} · ${esc(date(t.createdAt))}</span>${revokeButton}
        </div>`;
      }).join('');
      return `<article class="provider-card admin-card" data-actor="${esc(u.actorId)}">
        <div class="provider-badge" aria-hidden="true">${esc((u.actorId[0] || 'U').toUpperCase())}</div>
        <div class="provider-info">
          <b>${esc(u.actorId)}</b>
          <small>${esc(title(u.role))} · ${active} active token(s)</small>
          <div class="provider-capabilities">${projects || '<span class="capability">No projects</span>'}</div>
          <div class="token-list">${tokenRows || ''}</div>
        </div>
        <div class="admin-actions">
          <button type="button" class="text-button" data-edit-user="${esc(u.actorId)}">Edit</button>
          <button type="button" class="text-button" data-issue-token="${esc(u.actorId)}">Issue token</button>
          <button type="button" class="small-action" data-delete-user="${esc(u.actorId)}" title="Delete user" aria-label="Delete ${esc(u.actorId)}">${BP.util.icons.trash}</button>
        </div>
      </article>`;
    }).join('');

    $$('#users-list [data-issue-token]').forEach(button => button.addEventListener('click', async () => {
      const actor = button.dataset.issueToken;
      try {
        const response = await api(`/users/${encodeURIComponent(actor)}/tokens`, {
          method: 'POST',
          body: JSON.stringify({ name: 'issued from dashboard' }),
        });
        $('#token-reveal').textContent = response.token;
        $('#credential-dialog').showModal();
      } catch (error) { toast(error.message, true, 'Token issue failed'); }
    }));

    $$('#users-list [data-revoke-token]').forEach(button => button.addEventListener('click', async () => {
      try {
        await api(`/users/${encodeURIComponent(button.dataset.revokeActor)}/tokens/${encodeURIComponent(button.dataset.revokeToken)}`, { method: 'DELETE' });
        toast('Token revoked.', false, 'Token revoked');
        await renderUsers();
      } catch (error) { toast(error.message, true, 'Revoke failed'); }
    }));

    $$('#users-list [data-edit-user]').forEach(button => button.addEventListener('click', () => openUserDialog(button.dataset.editUser)));

    $$('#users-list [data-delete-user]').forEach(button => button.addEventListener('click', async () => {
      const actor = button.dataset.deleteUser;
      const ok = await confirmDialog({
        title: `Delete ${actor}?`,
        copy: `${actor} will be removed and all their tokens revoked. This action cannot be undone.`,
        okLabel: 'Delete user',
      });
      if (!ok) return;
      try {
        await api(`/users/${encodeURIComponent(actor)}`, { method: 'DELETE' });
        toast(`${actor} removed.`, false, 'User deleted');
        await BP.loadData();
      } catch (error) { toast(error.message, true, 'Delete failed'); }
    }));
  }

  function openUserDialog(actorId) {
    clearError($('#user-error'));
    const form = $('#user-form');
    form.reset();
    $('#user-dialog-title').textContent = actorId ? `Edit ${actorId}` : 'Add a user';
    if (actorId) {
      const user = BP.state.users.find(u => u.actorId === actorId);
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
    event.preventDefault();
    clearError($('#user-error'));
    const form = event.currentTarget;
    const submit = $('#user-submit');
    submit.disabled = true;
    submit.innerHTML = '<span class="spinner" aria-hidden="true"></span> Saving…';
    try {
      const data = new FormData(form);
      const formText = name => { const v = data.get(name); return typeof v === 'string' ? v : ''; };
      const jsonField = name => {
        const raw = formText(name).trim();
        if (!raw) return undefined;
        try { return JSON.parse(raw); } catch { throw new Error(`${name} must be valid JSON`); }
      };
      const roles = jsonField('projectRoles');
      const projects = {};
      for (const id of formText('projects').split(',').map(x => x.trim()).filter(Boolean)) {
        projects[id] = roles?.[id] || formText('role');
      }
      if (roles) for (const [id, role] of Object.entries(roles)) projects[id] = role;
      const body = { role: formText('role'), projects };
      const connections = jsonField('connections');
      if (connections) body.connections = connections;
      const editing = form.dataset.editing;
      const response = editing
        ? await api(`/users/${encodeURIComponent(editing)}`, { method: 'PUT', body: JSON.stringify(body) })
        : await api('/users', { method: 'POST', body: JSON.stringify({ ...body, actorId: formText('actorId').trim() }) });
      $('#user-dialog').close();
      form.reset();
      toast(editing ? `${response.actorId} updated.` : `${response.actorId} added. Issue them a token next.`, false, editing ? 'User updated' : 'User added');
      await BP.loadData();
    } catch (error) {
      showError($('#user-error'), error);
    } finally {
      submit.disabled = false;
      submit.innerHTML = 'Save user <span aria-hidden="true">→</span>';
    }
  }

  function initUsersPage() {
    $('#open-add-user').addEventListener('click', () => openUserDialog(''));
    $('#user-form').addEventListener('submit', saveUser);
  }

  BP.renderUsers = renderUsers;
  BP.openUserDialog = openUserDialog;
  BP.initUsersPage = initUsersPage;
})();
