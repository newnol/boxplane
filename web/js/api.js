/* Boxplane dashboard — API client. Attaches the bearer token to every /api/v1 call. */
window.BP = window.BP || {};

(() => {
  'use strict';

  const { pick } = BP.util;
  const API = '/api/v1';
  const TOKEN_KEY = 'boxplane-token';

  const getToken = () => sessionStorage.getItem(TOKEN_KEY) || '';
  const setToken = token => {
    if (token) sessionStorage.setItem(TOKEN_KEY, token);
    else sessionStorage.removeItem(TOKEN_KEY);
  };

  const api = async (path, options = {}) => {
    const token = getToken();
    const headers = {
      Accept: 'application/json',
      ...(options.body ? { 'Content-Type': 'application/json' } : {}),
      ...(token ? { Authorization: `Bearer ${token}` } : {}),
      ...(options.headers || {}),
    };
    let response;
    try {
      response = await fetch(`${API}${path}`, { credentials: 'same-origin', ...options, headers });
    } catch {
      throw new Error('Boxplane API could not be reached. Check that the control plane is running and try again.');
    }
    const contentType = response.headers.get('content-type') || '';
    const data = contentType.includes('json') ? await response.json().catch(() => ({})) : await response.text().catch(() => '');
    if (!response.ok) {
      const err = new Error(
        pick(data, 'message', 'error') || (typeof data === 'string' && data) || `Request failed (${response.status})`
      );
      err.code = data?.code;
      err.status = response.status;
      err.operationId = data?.operationId;
      throw err;
    }
    return data;
  };

  // Client-side idempotency keys for sandbox requests. crypto.randomUUID is
  // used when available; the fallback draws from the CSPRNG, never Math.random.
  const uuid = () => {
    if (crypto.randomUUID) return crypto.randomUUID();
    const bytes = crypto.getRandomValues(new Uint8Array(16));
    return [...bytes].map(b => b.toString(16).padStart(2, '0')).join('');
  };

  BP.api = api;
  BP.auth = { getToken, setToken };
  BP.uuid = uuid;
})();
