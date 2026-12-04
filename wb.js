/* Webbench 3.1 — Thin Desktop, File Action & Interactive PTY Shell Glue */
(() => {
  'use strict';

  const M = window.talkDOM?.methods;
  if (!M) return;

  let selected = null;
  const terms = new Map();
  const browsers = new Map();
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

  /* ---------- Host-Network Chromium Browser (WebGL with 2D Canvas Fallback) ---------- */
  const createBrowserRenderer = (canvas) => {
    try {
      const gl = canvas.getContext('webgl2', { antialias: false }) || canvas.getContext('webgl', { antialias: false }) || canvas.getContext('experimental-webgl');
      if (gl) {
        const compile = (type, src) => {
          const sh = gl.createShader(type);
          gl.shaderSource(sh, src);
          gl.compileShader(sh);
          if (!gl.getShaderParameter(sh, gl.COMPILE_STATUS)) return null;
          return sh;
        };
        const vs = compile(gl.VERTEX_SHADER, 'attribute vec2 a_pos; varying vec2 v_uv; void main(){ v_uv = a_pos * 0.5 + 0.5; gl_Position = vec4(a_pos, 0.0, 1.0); }');
        const fs = compile(gl.FRAGMENT_SHADER, 'precision mediump float; uniform sampler2D u_tex; varying vec2 v_uv; void main(){ gl_FragColor = texture2D(u_tex, v_uv); }');
        if (vs && fs) {
          const prog = gl.createProgram();
          gl.attachShader(prog, vs); gl.attachShader(prog, fs); gl.linkProgram(prog);
          if (gl.getProgramParameter(prog, gl.LINK_STATUS)) {
            gl.useProgram(prog);
            const buf = gl.createBuffer();
            gl.bindBuffer(gl.ARRAY_BUFFER, buf);
            gl.bufferData(gl.ARRAY_BUFFER, new Float32Array([-1, -1, 1, -1, -1, 1, 1, 1]), gl.STATIC_DRAW);
            const loc = gl.getAttribLocation(prog, 'a_pos');
            gl.enableVertexAttribArray(loc);
            gl.vertexAttribPointer(loc, 2, gl.FLOAT, false, 0, 0);
            const tex = gl.createTexture();
            gl.bindTexture(gl.TEXTURE_2D, tex);
            gl.pixelStorei(gl.UNPACK_FLIP_Y_WEBGL, true);
            gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE);
            gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE);
            gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.LINEAR);
            gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, gl.LINEAR);
            return {
              mode: 'WebGL',
              draw: (img) => {
                const w = img.naturalWidth || img.width || canvas.width;
                const h = img.naturalHeight || img.height || canvas.height;
                if (canvas.width !== w || canvas.height !== h) { canvas.width = w; canvas.height = h; }
                gl.viewport(0, 0, canvas.width, canvas.height);
                gl.bindTexture(gl.TEXTURE_2D, tex);
                gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA, gl.RGBA, gl.UNSIGNED_BYTE, img);
                gl.drawArrays(gl.TRIANGLE_STRIP, 0, 4);
              }
            };
          }
        }
      }
    } catch (_) { /* fall back to 2D canvas */ }
    const ctx = canvas.getContext('2d');
    return {
      mode: '2D Canvas',
      draw: (img) => {
        const w = img.naturalWidth || img.width || canvas.width;
        const h = img.naturalHeight || img.height || canvas.height;
        if (canvas.width !== w || canvas.height !== h) { canvas.width = w; canvas.height = h; }
        ctx?.drawImage(img, 0, 0, canvas.width, canvas.height);
      }
    };
  };

  const syncBrowsers = () => {
    for (const [id, b] of browsers) {
      if (!document.getElementById(`browser-${id}`)) {
        b.es.close();
        b.ro?.disconnect();
        clearTimeout(b.resizeTimer);
        browsers.delete(id);
        fetch(`/api/browser/action?id=${enc(id)}&op=close`, { method: 'POST' });
      }
    }
    $$('[data-browser]').forEach((root) => {
      const id = root.dataset.browser;
      if (browsers.has(id)) return;
      const canvas = $('[data-br-canvas]', root);
      const urlInput = $('[data-br-url]', root);
      const statusEl = $('[data-br-status]', root);
      const errEl = $('[data-br-error]', root);
      const rendererEl = $('[data-br-renderer]', root);
      const stage = $('.wb-browser-stage', root);
      if (!canvas) return;

      const renderer = createBrowserRenderer(canvas);
      if (rendererEl) rendererEl.textContent = 'Renderer: ' + renderer.mode;

      const initURL = root.dataset.initUrl || 'https://example.com';
      const es = new EventSource(`/api/browser/stream?id=${enc(id)}&url=${enc(initURL)}`);
      const state = { es, ro: null, resizeTimer: null, w: 0, h: 0, lastMove: 0 };
      browsers.set(id, state);

      const postAction = (op, extra = '') => fetch(`/api/browser/action?id=${enc(id)}&op=${enc(op)}${extra}`, { method: 'POST' });
      const postInput = (payload) => fetch(`/api/browser/input?id=${enc(id)}`, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
      });
      const coords = (e) => {
        const rect = canvas.getBoundingClientRect();
        const sx = (canvas.width || rect.width || 1) / (rect.width || 1);
        const sy = (canvas.height || rect.height || 1) / (rect.height || 1);
        return { x: Math.round((e.clientX - rect.left) * sx), y: Math.round((e.clientY - rect.top) * sy) };
      };
      const mods = (e) => (e.altKey ? 1 : 0) | (e.ctrlKey ? 2 : 0) | (e.metaKey ? 4 : 0) | (e.shiftKey ? 8 : 0);

      root.addEventListener('click', async (e) => {
        const prov = e.target.closest('[data-br-provision]');
        if (prov) {
          prov.disabled = true;
          const bar = $('[data-br-progress]', root);
          const fill = $('[data-br-progress-fill]', root);
          const label = $('[data-br-progress-text]', root);
          if (bar) bar.hidden = false;
          if (fill) fill.style.width = '2%';
          if (label) label.textContent = 'Starting download...';
          if (statusEl) statusEl.textContent = 'Downloading portable Chromium into ./browser/...';
          const poll = setInterval(async () => {
            try {
              const sr = await fetch('/api/browser/provision/status');
              if (!sr.ok) return;
              const st = await sr.json();
              if (fill) fill.style.width = `${Math.max(0, Math.min(100, st.percent || 0))}%`;
              if (label && st.message) label.textContent = st.message;
              if (statusEl && st.message) statusEl.textContent = st.message;
            } catch (_) { /* ignore transient poll errors */ }
          }, 300);
          try {
            const res = await fetch('/api/browser/provision', { method: 'POST' });
            const txt = await res.text();
            if (!res.ok) throw new Error(txt);
            if (fill) fill.style.width = '100%';
            if (label) label.textContent = '100% — Ready!';
            if (statusEl) statusEl.textContent = txt + ' — click Reload in window bar to launch.';
            prov.closest('.wb-vbox')?.querySelector('.wb-sysalert')?.remove();
            prov.remove();
          } catch (err) {
            if (label) label.textContent = 'Failed: ' + err.message;
            if (statusEl) statusEl.textContent = 'Provision failed: ' + err.message;
            prov.disabled = false;
          } finally {
            clearInterval(poll);
          }
          return;
        }
        const btn = e.target.closest('[data-br-act]');
        if (!btn) return;
        const act = btn.dataset.brAct;
        if (act === 'clear-data') {
          if (!(await window.wbDialogs.confirm('Clear Chromium cookies, session data, and disk cache in ./browser/?'))) return;
          if (statusEl) statusEl.textContent = 'Clearing Chromium data & cache...';
          const res = await postAction('clear-data');
          if (statusEl) statusEl.textContent = res.ok ? (await res.text()) + ' — click Reload in window bar to start fresh.' : 'Clear failed: ' + (await res.text());
          return;
        }
        if (act === 'go') postAction('nav', `&url=${enc(urlInput?.value || '')}`);
        else postAction(act);
      });
      urlInput?.addEventListener('keydown', (e) => {
        if (e.key === 'Enter') { e.preventDefault(); postAction('nav', `&url=${enc(urlInput.value)}`); canvas.focus(); }
      });

      const btnName = (b) => (b === 2 ? 'right' : b === 1 ? 'middle' : 'left');
      canvas.addEventListener('mousedown', (e) => {
        canvas.focus();
        const p = coords(e);
        postInput({ kind: 'mousePressed', x: p.x, y: p.y, button: btnName(e.button), clickCount: e.detail || 1, modifiers: mods(e) });
      });
      canvas.addEventListener('mouseup', (e) => {
        const p = coords(e);
        postInput({ kind: 'mouseReleased', x: p.x, y: p.y, button: btnName(e.button), clickCount: e.detail || 1, modifiers: mods(e) });
      });
      canvas.addEventListener('mousemove', (e) => {
        const now = Date.now();
        if (now - state.lastMove < 45) return;
        state.lastMove = now;
        const p = coords(e);
        postInput({ kind: 'mouseMoved', x: p.x, y: p.y, modifiers: mods(e) });
      });
      canvas.addEventListener('wheel', (e) => {
        e.preventDefault();
        const p = coords(e);
        postInput({ kind: 'mouseWheel', x: p.x, y: p.y, deltaX: e.deltaX, deltaY: e.deltaY, modifiers: mods(e) });
      }, { passive: false });
      canvas.addEventListener('keydown', (e) => {
        if (e.metaKey) return;
        e.preventDefault();
        const text = e.key.length === 1 && !e.ctrlKey && !e.altKey ? e.key : '';
        postInput({ kind: 'keyDown', key: e.key, code: e.code, text, keyCode: e.keyCode || 0, modifiers: mods(e) });
      });
      canvas.addEventListener('keyup', (e) => {
        if (e.metaKey) return;
        postInput({ kind: 'keyUp', key: e.key, code: e.code, keyCode: e.keyCode || 0, modifiers: mods(e) });
      });

      const syncSize = () => {
        if (!stage) return;
        const w = Math.max(320, Math.min(1920, Math.floor(stage.clientWidth - 4)));
        const h = Math.max(200, Math.min(1200, Math.floor(stage.clientHeight - 4)));
        if (w === state.w && h === state.h) return;
        state.w = w; state.h = h;
        clearTimeout(state.resizeTimer);
        state.resizeTimer = setTimeout(() => postAction('resize', `&w=${w}&h=${h}`), 120);
      };
      if (typeof ResizeObserver !== 'undefined' && stage) {
        state.ro = new ResizeObserver(syncSize);
        state.ro.observe(stage);
      }
      requestAnimationFrame(syncSize);

      const img = new Image();
      img.onload = () => renderer.draw(img);
      es.onmessage = (ev) => {
        const f = JSON.parse(ev.data);
        if (f.frame) img.src = 'data:image/jpeg;base64,' + f.frame;
        if (urlInput && f.url && document.activeElement !== urlInput) urlInput.value = f.url;
        if (errEl) {
          if (f.error) { errEl.textContent = f.error; errEl.hidden = false; }
          else { errEl.textContent = ''; errEl.hidden = true; }
        }
        if (statusEl) {
          statusEl.textContent = f.error ? f.error.split('\n')[0] : (f.running ? (f.title ? `${f.title} — ${f.url}` : f.url) : 'Chromium disconnected');
        }
      };
    });
  };

  document.addEventListener('talkdom:done', () => { syncSelectionClasses(); syncTerminals(); syncBrowsers(); });
  new MutationObserver(() => { syncTerminals(); syncBrowsers(); }).observe(document.body, { childList: true, subtree: true });

  talkDOM.send('desktop get: /api/desktop apply: inner');
})();
