/* Webbench 3.1 — Thin Desktop, File Action & Interactive PTY Shell Glue */
(() => {
  'use strict';

  const M = window.talkDOM?.methods;
  if (!M) return;

  let selected = null;
  const terms = new Map();
  const enc = encodeURIComponent;
  const dec = (s) => decodeURIComponent((s || '').replace(/\+/g, ' '));
  const $ = (q, r = document) => r.querySelector(q);
  const $$ = (q, r = document) => [...r.querySelectorAll(q)];
  const setStatus = (msg) => { const el = $('[receiver="status"]'); if (el) talkDOM.deliver(el, 'text:', [msg]); };
  const selectedEl = () => selected && $$(`[data-path="${CSS.escape(selected)}"]`)[0];

  document.addEventListener('click', async event => {
    const button = event.target.closest('[data-pick], [data-extract]');
    const app = button?.closest('[data-unpacker]');
    if (!app) return;
    const source = $('[data-source]', app), dest = $('[data-dest]', app);
    const result = $('[data-result]', app);
    const buttons = $$('button', app);
    buttons.forEach(b => { b.disabled = true; });
    try {
      if (button.dataset.pick) {
        const mode = button.dataset.pick;
        const path = await wbDialogs.pickPath(mode, name => /\.(tar|zip|gz|tgz)$/i.test(name));
        if (!path) return;
        if (mode === 'directory') { dest.value = path; return; }
        source.value = path;
      }
      const extract = button.hasAttribute('data-extract');
      if (!source.value || (extract && !dest.value)) {
        result.textContent = 'Choose an archive and a destination drawer.';
        return;
      }
      const query = new URLSearchParams({source:source.value, dest:dest.value});
      const response = await fetch('/api/unpack?' + query, {method:extract ? 'POST' : 'GET'});
      result.textContent = await response.text();
    } catch (err) { result.textContent = err.message; }
    finally { buttons.forEach(b => { b.disabled = false; }); }
  });

  const syncSelectionClasses = () => {
    $$('.wb-icon, .wb-list-row').forEach((el) => el.classList.toggle('selected', selected !== null && el.dataset.path === selected));
  };

  const targetDirPath = (arg) => {
    const win = arg === 'active' ? $('.wb-window.active') : $(`#${arg}`);
    return win?.dataset.realpath && win.dataset.key?.startsWith('dir:') ? win.dataset.realpath : (selectedEl()?.dataset.realpath || '');
  };

  Object.assign(M, {
    'select:': (_el, p) => { selected = p === 'none' ? null : dec(p); syncSelectionClasses(); },
    'prompt:': (el, p) => { el.textContent = dec(p); },
    'open-selected:': () => { if (selected) talkDOM.send(`windows get: /api/open?path=${enc(selected)} apply: append`); },
    'info-selected:': () => { if (selected) talkDOM.send(`windows get: /api/info?path=${enc(selected)} apply: append`); },
    'open-parent:': () => {
      const p = $('.wb-window.active')?.dataset.parent;
      if (p) talkDOM.send(`windows get: /api/open?path=${enc(p)} apply: append`);
    },
    'view:': (_el, mode) => {
      const w = $('.wb-window.active');
      if (w?.dataset.path && w.dataset.key?.startsWith('dir:')) {
        const url = `/api/drawer?path=${enc(w.dataset.path)}&mode=${enc(mode)}`;
        w.dataset.refreshUrl = url;
        talkDOM.send(`body-${w.id} get: ${url} apply: inner`);
      }
    },
    'refresh:': (_el, scope) => (scope === 'all' ? $$('.wb-window') : [$('.wb-window.active')].filter(Boolean)).forEach((w) => {
      if ($('.wb-doc-edit', w) || !w.dataset.refreshUrl) return;
      talkDOM.send(`${w.dataset.refreshTarget} get: ${w.dataset.refreshUrl} apply: ${w.dataset.refreshMode || 'inner'}`);
    }),
    'fs-mkdir:': async (_el, target) => {
      const dir = targetDirPath(target);
      const name = dir ? await window.wbDialogs.prompt('New Drawer name:') : (await window.wbDialogs.alert('Open a drawer window first.'), '');
      if (name) talkDOM.send(`status post: /api/fs/op?op=mkdir&path=${enc(dir)}&name=${enc(name)} apply: text`);
    },
    'fs-touch:': async (_el, target) => {
      const dir = targetDirPath(target);
      const name = dir ? await window.wbDialogs.prompt('New File name:') : (await window.wbDialogs.alert('Open a drawer window first.'), '');
      if (name) talkDOM.send(`status post: /api/fs/op?op=touch&path=${enc(dir)}&name=${enc(name)} apply: text`);
    },
    'fs-copy:': () => { const rp = selectedEl()?.dataset.realpath; if (rp) talkDOM.send(`status post: /api/fs/op?op=copy&path=${enc(rp)} apply: text`); },
    'fs-rename:': async () => {
      const el = selectedEl(), rp = el?.dataset.realpath, cur = selected?.split('/').pop() || '';
      const name = rp ? await window.wbDialogs.prompt(`Rename "${cur}" to:`, cur) : '';
      if (name && name !== cur) talkDOM.send(`status post: /api/fs/op?op=rename&path=${enc(rp)}&name=${enc(name)} apply: text`);
    },
    'fs-delete:': () => {
      const rp = selectedEl()?.dataset.realpath;
      if (rp) { selected = null; talkDOM.send(`status post: /api/fs/op?op=delete&path=${enc(rp)} apply: text`); }
    },
    'edit-file:': (_el, id) => {
      const pre = $(`#${id} .wb-doc-view`);
      if (!pre) return;
      const ta = Object.assign(document.createElement('textarea'), { className: 'wb-doc-edit', value: pre.textContent });
      pre.replaceWith(ta);
      ta.focus();
    },
    'save-file:': async (_el, id) => {
      const w = $(`#${id}`), ta = w && $('.wb-doc-edit', w);
      if (!w?.dataset.realpath || !ta) return;
      const res = await fetch(`/api/fs/op?op=write&path=${enc(w.dataset.realpath)}`, { method: 'POST', body: ta.value });
      if (!res.ok) { await window.wbDialogs.alert(await res.text()); return; }
      setStatus(await res.text());
      const pre = Object.assign(document.createElement('pre'), { className: 'wb-doc-view', textContent: ta.value });
      pre.setAttribute('receiver', `live-${id}`);
      ta.replaceWith(pre);
      const trig = res.headers.get('X-TalkDOM-Trigger');
      if (trig) talkDOM.send(trig);
    },
    'last-msg:': () => window.wbDialogs.alert($('[receiver="status"]')?.textContent || 'Webbench 3.1 ready.')
  });

  /* ---------- Interactive PTY Terminal Stream & Keystroke Bridge ---------- */
  const sendTerm = (id, data) => {
    const s = terms.get(id);
    if (!s || !data) return;
    s.buf += data;
    if (s.sending) return;
    s.sending = true;
    (async () => {
      while (s.buf) {
        const chunk = s.buf; s.buf = '';
        await fetch(`/api/shell/input?id=${enc(id)}`, { method: 'POST', body: chunk });
      }
      s.sending = false;
    })();
  };

  const syncTerminals = () => {
    for (const [id, s] of terms) {
      if (!document.getElementById(`term-${id}`)) {
        s.es.close();
        s.ro?.disconnect();
        clearTimeout(s.resizeTimer);
        terms.delete(id);
        fetch(`/api/shell/action?id=${enc(id)}&op=close`, { method: 'POST' });
      }
    }
    $$('[data-term]').forEach((el) => {
      const id = el.dataset.term;
      if (terms.has(id)) return;
      const es = new EventSource(`/api/shell/stream?id=${enc(id)}&dir=${enc(el.dataset.dir || '')}`);
      const state = { es, buf: '', sending: false, rows: 0, cols: 0, resizeTimer: null, ro: null };
      terms.set(id, state);
      const syncSize = () => {
        const cs = getComputedStyle(el);
        const padX = (parseFloat(cs.paddingLeft) || 0) + (parseFloat(cs.paddingRight) || 0);
        const padY = (parseFloat(cs.paddingTop) || 0) + (parseFloat(cs.paddingBottom) || 0);
        const lh = parseFloat(cs.lineHeight) || 16;
        const cw = (parseFloat(cs.fontSize) || 16) / 2;
        const cols = Math.max(20, Math.min(300, Math.floor((el.clientWidth - padX) / cw)));
        const rows = Math.max(4, Math.min(200, Math.floor((el.clientHeight - padY) / lh)));
        if (rows === state.rows && cols === state.cols) return;
        state.rows = rows; state.cols = cols;
        clearTimeout(state.resizeTimer);
        state.resizeTimer = setTimeout(() => {
          fetch(`/api/shell/action?id=${enc(id)}&op=resize&rows=${rows}&cols=${cols}`, { method: 'POST' });
        }, 60);
      };
      if (typeof ResizeObserver !== 'undefined') {
        state.ro = new ResizeObserver(syncSize);
        state.ro.observe(el);
      }
      requestAnimationFrame(syncSize);
      es.onmessage = (ev) => {
        const f = JSON.parse(ev.data), win = el.closest('.wb-window');
        el.innerHTML = f.html;
        el.scrollTop = f.alt ? 0 : el.scrollHeight;
        if (win) {
          const t = $('.wb-win-title', win), sb = $('.wb-subbar-info', win);
          if (t && f.title) t.textContent = f.title;
          if (sb && f.subbar) sb.textContent = f.subbar;
        }
      };
    });
  };

  document.addEventListener('click', (e) => {
    if (e.target.matches('.wb-win-body, .wb-icon-grid')) {
      selected = null;
      syncSelectionClasses();
    }
  });

  const KEY_MAP = { Enter: '\r', Backspace: '\x7f', Tab: '\t', Escape: '\x1b', ArrowUp: '\x1b[A', ArrowDown: '\x1b[B', ArrowRight: '\x1b[C', ArrowLeft: '\x1b[D', Home: '\x1b[H', End: '\x1b[F', Delete: '\x1b[3~', PageUp: '\x1b[5~', PageDown: '\x1b[6~' };
  document.addEventListener('keydown', (e) => {
    const term = e.target.closest('[data-term]');
    if (!term) {
      if (e.key === 'Escape') { talkDOM.send('menubar wb-menu: none'); return; }
      if (e.key === 'Enter') {
        const item = e.target.closest('.wb-icon[dblsender], .wb-list-row[dblsender]');
        if (item) { e.preventDefault(); talkDOM.send(item.getAttribute('dblsender')); }
      }
      return;
    }
    if (e.metaKey) return;
    const id = term.dataset.term;
    if (e.ctrlKey && e.key.length === 1) {
      const code = e.key.toUpperCase().charCodeAt(0);
      if (code >= 64 && code <= 95) { e.preventDefault(); sendTerm(id, String.fromCharCode(code - 64)); }
      return;
    }
    if (KEY_MAP[e.key]) { e.preventDefault(); sendTerm(id, KEY_MAP[e.key]); return; }
    if (e.key.length === 1 && !e.altKey) { e.preventDefault(); sendTerm(id, e.key); }
  });

  document.addEventListener('paste', (e) => {
    const term = e.target.closest('[data-term]');
    if (!term) return;
    e.preventDefault();
    sendTerm(term.dataset.term, e.clipboardData?.getData('text') || '');
  });

  document.addEventListener('talkdom:done', () => { syncSelectionClasses(); syncTerminals(); });
  new MutationObserver(syncTerminals).observe(document.body, { childList: true, subtree: true });

  talkDOM.send('desktop get: /api/desktop apply: inner');
})();
