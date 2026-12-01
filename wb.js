/* Webbench 3.1 — Thin Desktop, File Action & Shell Glue (UI rendered by Go pkg/wbui + talkDOM) */
(() => {
  'use strict';

  const M = window.talkDOM?.methods;
  if (!M) return;

  let selected = null;
  const hist = {};
  const enc = encodeURIComponent;
  const dec = (s) => decodeURIComponent(s || '');
  const $ = (q, r = document) => r.querySelector(q);
  const $$ = (q, r = document) => [...r.querySelectorAll(q)];
  const setStatus = (msg) => { const el = $('[receiver="status"]'); if (el) talkDOM.deliver(el, 'text:', [msg]); };
  const selectedEl = () => selected && $$(`[data-path="${CSS.escape(selected)}"]`)[0];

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
    'fs-mkdir:': (_el, target) => {
      const dir = targetDirPath(target);
      const name = dir ? prompt('New Drawer name:') : (alert('Open a drawer window first.'), '');
      if (name) talkDOM.send(`status post: /api/fs/op?op=mkdir&path=${enc(dir)}&name=${enc(name)} apply: text`);
    },
    'fs-touch:': (_el, target) => {
      const dir = targetDirPath(target);
      const name = dir ? prompt('New File name:') : (alert('Open a drawer window first.'), '');
      if (name) talkDOM.send(`status post: /api/fs/op?op=touch&path=${enc(dir)}&name=${enc(name)} apply: text`);
    },
    'fs-copy:': () => { const rp = selectedEl()?.dataset.realpath; if (rp) talkDOM.send(`status post: /api/fs/op?op=copy&path=${enc(rp)} apply: text`); },
    'fs-rename:': () => {
      const el = selectedEl(), rp = el?.dataset.realpath, cur = selected?.split('/').pop() || '';
      const name = rp ? prompt(`Rename "${cur}" to:`, cur) : '';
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
      if (!res.ok) { alert(await res.text()); return; }
      setStatus(await res.text());
      const pre = Object.assign(document.createElement('pre'), { className: 'wb-doc-view', textContent: ta.value });
      pre.setAttribute('receiver', `live-${id}`);
      ta.replaceWith(pre);
      const trig = res.headers.get('X-TalkDOM-Trigger');
      if (trig) talkDOM.send(trig);
    },
    'last-msg:': () => alert($('[receiver="status"]')?.textContent || 'Webbench 3.1 ready.')
  });

  document.addEventListener('talkdom:done', syncSelectionClasses);
  document.addEventListener('keydown', (e) => {
    if (e.target.matches('[data-shell]')) {
      const id = e.target.dataset.shell, h = (hist[id] ||= { list: [], idx: 0 });
      if (e.key === 'Enter') {
        const v = e.target.value; e.target.value = '';
        if (v.trim()) { h.list.push(v); h.idx = h.list.length; }
        if (v.trim() === 'clear') { const l = $(`[receiver="shell-log-${id}"]`); if (l) l.innerHTML = ''; return; }
        talkDOM.send(`shell-log-${id} post: /api/shell?id=${id}&cmd=${enc(v)} apply: append`).then(() => {
          const l = $(`[receiver="shell-log-${id}"]`); if (l) l.scrollTop = l.scrollHeight;
        });
      } else if ((e.key === 'ArrowUp' || e.key === 'ArrowDown') && h.list.length) {
        e.preventDefault();
        h.idx = Math.max(0, Math.min(h.list.length, h.idx + (e.key === 'ArrowUp' ? -1 : 1)));
        e.target.value = h.list[h.idx] || '';
      }
    } else if (e.key === 'Escape') talkDOM.send('menubar wb-menu: none');
  });

  talkDOM.send('desktop get: /api/desktop apply: inner');
})();
