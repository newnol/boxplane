/* Boxplane dashboard — shared utilities (plain script, global BP namespace). */
window.BP = window.BP || {};

(() => {
  'use strict';

  const $ = (s, root = document) => root.querySelector(s);
  const $$ = (s, root = document) => [...root.querySelectorAll(s)];

  const HTML_ESCAPES = { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' };
  const esc = value => String(value ?? '').replace(/[&<>"']/g, ch => HTML_ESCAPES[ch]);

  const pick = (obj, ...keys) => {
    for (const key of keys) if (obj?.[key] !== undefined && obj?.[key] !== null) return obj[key];
    return undefined;
  };

  const normal = value => String(value || 'unknown').toLowerCase().replaceAll('_', ' ').replaceAll('-', ' ');
  const title = value => normal(value).replace(/\b\w/g, c => c.toUpperCase());

  const date = value => {
    if (!value) return '—';
    const d = new Date(value);
    if (Number.isNaN(+d)) return esc(value);
    return d.toLocaleString(undefined, { month: 'short', day: 'numeric', hour: 'numeric', minute: '2-digit' });
  };

  const icons = {
    plus: '<svg viewBox="0 0 24 24" width="13" height="13" fill="none" stroke="currentColor" stroke-width="2.4" stroke-linecap="round" aria-hidden="true"><path d="M12 5v14M5 12h14"/></svg>',
    trash: '<svg viewBox="0 0 24 24" width="14" height="14" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M4 7h16M9 7V5a1 1 0 0 1 1-1h4a1 1 0 0 1 1 1v2M6 7l1 13a1 1 0 0 0 1 1h8a1 1 0 0 0 1-1l1-13"/></svg>',
    box: '<svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linejoin="round" aria-hidden="true"><path d="M4 8l8-4 8 4v8l-8 4-8-4z"/><path d="M4 8l8 4 8-4M12 12v8"/></svg>',
    plug: '<svg viewBox="0 0 24 24" width="15" height="15" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linejoin="round" aria-hidden="true"><path d="M9 7V3M15 7V3M7 7h10v4a5 5 0 0 1-10 0zM12 16v5"/></svg>',
  };

  const toast = (message, error = false, heading = error ? 'Something went wrong' : 'Done') => {
    const region = $('#toast-region');
    if (!region) return;
    const el = document.createElement('div');
    el.className = `toast${error ? ' error' : ''}`;
    const headingEl = document.createElement('b');
    headingEl.textContent = heading;
    el.append(headingEl, document.createTextNode(message));
    region.append(el);
    setTimeout(() => el.remove(), 5200);
  };

  const showError = (el, error) => {
    if (!el) return;
    const codeSuffix = error.code ? ` (${error.code})` : '';
    el.textContent = `${error.message}${codeSuffix}`;
    el.classList.remove('hidden');
  };
  const clearError = el => { if (el) { el.textContent = ''; el.classList.add('hidden'); } };

  // Ask for confirmation through the generic dialog instead of window.confirm.
  const confirmDialog = ({ title, copy, kicker = 'Please confirm', okLabel = 'Confirm' }) => new Promise(resolve => {
    const dialog = $('#confirm-dialog');
    if (!dialog) { resolve(false); return; }
    $('#confirm-dialog-title').textContent = title;
    $('#confirm-dialog-copy').textContent = copy;
    $('#confirm-dialog-kicker').textContent = kicker;
    $('#confirm-dialog-ok').textContent = okLabel;
    const ok = $('#confirm-dialog-ok');
    const cleanup = () => {
      ok.removeEventListener('click', onOk);
      dialog.removeEventListener('cancel', onClose);
      dialog.removeEventListener('close', onClose);
    };
    const onOk = () => { cleanup(); dialog.close(); resolve(true); };
    const onClose = () => { cleanup(); resolve(false); };
    ok.addEventListener('click', onOk);
    dialog.addEventListener('cancel', onClose);
    dialog.addEventListener('close', onClose);
    dialog.showModal();
  });

  BP.util = { $, $$, esc, pick, normal, title, date, icons, toast, showError, clearError, confirmDialog };
})();
