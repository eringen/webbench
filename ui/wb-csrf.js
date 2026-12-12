/* Webbench Same-Origin CSRF Fetch Interceptor & talkDOM Config (loaded before talkDOM) */
(() => {
  'use strict';
  window.talkDOMConfig = Object.assign({ csrfMeta: 'wb-csrf', csrfHeader: 'X-Webbench-CSRF' }, window.talkDOMConfig);
  const origFetch = window.fetch.bind(window);
  window.fetch = (input, init = {}) => {
    const method = String(init.method || (input instanceof Request ? input.method : 'GET')).toUpperCase();
    const urlStr = typeof input === 'string' ? input : (input instanceof URL ? input.href : input.url);
    let sameOrigin = false;
    try {
      sameOrigin = new URL(urlStr, window.location.href).origin === window.location.origin;
    } catch (_) {
      sameOrigin = false;
    }
    if (sameOrigin && method !== 'GET' && method !== 'HEAD') {
      const csrf = document.querySelector('meta[name="wb-csrf"]')?.content || '';
      const headers = new Headers(init.headers || (input instanceof Request ? input.headers : undefined));
      if (csrf && !headers.has('X-Webbench-CSRF')) headers.set('X-Webbench-CSRF', csrf);
      init = { ...init, headers };
    }
    return origFetch(input, init);
  };
})();
