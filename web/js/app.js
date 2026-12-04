/* Boxplane dashboard — bootstrap, router, theme and shared chrome wiring. */
window.BP = window.BP || {};

(() => {
  'use strict';

  const { $, $$ } = BP.util;
  const { auth } = BP;

  const PAGES = {
    inventory: { title: 'Sandboxes', el: 'inventory-page' },
    providers: { title: 'Connections', el: 'providers-page' },
    users: { title: 'Users', el: 'users-page' },
  };

  function switchPage(page) {
    if (!PAGES[page] || (page === 'users' && !BP.state.isOperator)) page = 'inventory';
    for (const [key, def] of Object.entries(PAGES)) {
      $(`#${def.el}`)?.classList.toggle('hidden', key !== page);
    }
    $$('.nav-item').forEach(a => a.classList.toggle('active', a.dataset.page === page));
    $('#crumb').textContent = PAGES[page].title;
    history.replaceState(null, '', `#${page}`);
  }

  /* ---------- Theme ---------- */

  const THEME_KEY = 'boxplane-theme';

  function applyTheme(theme) {
    document.documentElement.dataset.theme = theme;
    const meta = $('#meta-theme');
    if (meta) meta.setAttribute('content', theme === 'dark' ? '#0d1210' : '#f6f7f9');
    $('#theme-toggle')?.setAttribute('aria-label', theme === 'dark' ? 'Switch to light theme' : 'Switch to dark theme');
  }

  function initTheme() {
    const stored = localStorage.getItem(THEME_KEY);
    const theme = stored || (window.matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light');
    applyTheme(theme);
    $('#theme-toggle').addEventListener('click', () => {
      const next = document.documentElement.dataset.theme === 'dark' ? 'light' : 'dark';
      localStorage.setItem(THEME_KEY, next);
      applyTheme(next);
    });
  }

  /* ---------- Token / API access ---------- */

  function initTokenFlow() {
    $('#token-button').addEventListener('click', () => {
      $('#token-form').elements.token.value = auth.getToken();
      $('#token-dialog').showModal();
    });
    $('#token-form').addEventListener('submit', e => {
      e.preventDefault();
      auth.setToken(new FormData(e.currentTarget).get('token').trim());
      location.reload();
    });
  }

  /* ---------- Dialog helpers ---------- */

  function initDialogs() {
    $$('[data-close]').forEach(b => b.addEventListener('click', () => {
      // The token dialog cannot be dismissed without a token.
      if (b.dataset.close === 'token-dialog' && !auth.getToken()) return;
      $(`#${b.dataset.close}`)?.close();
    }));
    for (const id of ['create-dialog', 'delete-dialog', 'confirm-dialog', 'connection-dialog', 'user-dialog', 'credential-dialog']) {
      $(`#${id}`)?.addEventListener('click', e => { if (e.target === e.currentTarget) e.currentTarget.close(); });
    }
    $('#token-dialog').addEventListener('click', e => {
      if (e.target === e.currentTarget && auth.getToken()) e.currentTarget.close();
    });
    $('#token-copy-button').addEventListener('click', () => {
      navigator.clipboard?.writeText($('#token-reveal').textContent || '')
        .then(() => toast('Token copied to clipboard.', false, 'Copied'))
        .catch(() => {});
    });
  }

  /* ---------- Init ---------- */

  function init() {
    initTheme();

    $$('.nav-item').forEach(a => a.addEventListener('click', e => {
      e.preventDefault();
      switchPage(a.dataset.page);
    }));

    $('#project-switch').addEventListener('click', () => {
      const menu = $('#project-menu');
      if (BP.state.projects.length > 1) {
        menu.classList.toggle('hidden');
        $('#project-switch').setAttribute('aria-expanded', String(!menu.classList.contains('hidden')));
      }
    });
    document.addEventListener('click', e => {
      if (!e.target.closest('#project-switch') && !e.target.closest('#project-menu')) {
        $('#project-menu').classList.add('hidden');
        $('#project-switch').setAttribute('aria-expanded', 'false');
      }
    });

    $('#open-create').addEventListener('click', BP.openCreate);
    $('#empty-action').addEventListener('click', BP.openCreate);
    $('#create-form').addEventListener('submit', BP.createSandbox);
    $('#confirm-delete').addEventListener('click', BP.deleteSandbox);

    $('#refresh-button').addEventListener('click', BP.loadData);
    $('#sync-button').addEventListener('click', BP.loadData);
    $('#provider-refresh').addEventListener('click', BP.loadData);
    $('#users-refresh').addEventListener('click', BP.loadData);
    $('#search-input').addEventListener('input', BP.renderInventory);
    $('#filter-select').addEventListener('change', BP.renderInventory);
    $('#clear-operations').addEventListener('click', () => {
      BP.state.operations = BP.state.operations.filter(o => !BP.terminalStates.has(BP.util.normal(o.state).replaceAll(' ', '')));
      BP.renderOperations();
    });

    BP.initProviderForm();
    BP.initUsersPage();
    initTokenFlow();
    initDialogs();

    const hash = location.hash.replace('#', '');
    switchPage(PAGES[hash] ? hash : 'inventory');

    if (auth.getToken()) {
      BP.loadData();
    } else {
      $('#token-dialog .close-button').hidden = true;
      $('#token-dialog').showModal();
    }
  }

  document.addEventListener('DOMContentLoaded', init);
})();
