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

  /* ---------- WBBrowser (Isolated Pure-Go Host-Network Proxy Browser) ---------- */
  const normalizeClientURL = (raw) => {
    const s = (raw || '').trim();
    if (!s) return '';
    if (/^https?:\/\//i.test(s)) return s;
    if (/^(localhost|127\.|\[::1\])/i.test(s)) return 'http://' + s;
    return 'https://' + s;
  };

  window.addEventListener('message', (ev) => {
    const d = ev.data;
    if (!d || d.type !== 'wb-proxy-nav' || !d.url) return;
    for (const [, b] of browsers) {
      if (b.frame && b.frame.contentWindow === ev.source) {
        b.onFrameNav(d.url, d.title || '');
        break;
      }
    }
  });

  const syncBrowsers = () => {
    for (const [id] of browsers) {
      if (!document.getElementById(`browser-${id}`)) browsers.delete(id);
    }
    $$('[data-browser]').forEach((root) => {
      const id = root.dataset.browser;
      if (browsers.has(id)) return;
      const frame = $('[data-br-frame]', root);
      const stage = $('[data-br-stage]', root);
      const settingsEl = $('[data-br-settings]', root);
      const urlInput = $('[data-br-url]', root);
      const statusEl = $('[data-br-status]', root);
      const cookiesEl = $('[data-br-cookies]', root);
      const proxyPrefix = root.dataset.proxyPrefix || '';
      let homeURL = root.dataset.homeUrl || 'https://example.com';
      if (!frame || !proxyPrefix) return;

      const hist = [root.dataset.initUrl || homeURL];
      let histIdx = 0;
      let showingSettings = false;
      let settings = { homepage: homeURL, userAgent: '', allowJS: true, loadImages: true, allowLocalNetwork: false, insecureTLS: false };

      const refreshCookieCount = async () => {
        try {
          const r = await fetch('/api/browser/settings');
          if (!r.ok) return;
          const d = await r.json();
          if (d.settings) { settings = d.settings; homeURL = settings.homepage || homeURL; }
          if (cookiesEl && typeof d.cookies === 'number') cookiesEl.textContent = `Cookies: ${d.cookies}`;
        } catch (_) {}
      };

      const navigateTo = (rawURL, pushHistory = true) => {
        const target = normalizeClientURL(rawURL);
        if (!target) return;
        showingSettings = false;
        if (stage) stage.hidden = false;
        if (settingsEl) settingsEl.hidden = true;
        if (urlInput) urlInput.value = target;
        if (statusEl) statusEl.textContent = `Loading via host network: ${target}`;
        if (pushHistory && hist[histIdx] !== target) {
          hist.splice(histIdx + 1);
          hist.push(target);
          histIdx = hist.length - 1;
        }
        frame.src = `${proxyPrefix}?u=${enc(target)}`;
      };

      const escAttr = (s) => String(s || '').replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '&lt;');

      const renderSettings = () => {
        if (!settingsEl) return;
        settingsEl.innerHTML = `
          <div class="wb-vbox">
            <section class="wb-bevelbox">
              <div class="wb-bevelbox-title">WBBrowser Isolated Settings (./browser/config/settings.json)</div>
              <div class="wb-vbox">
                <div class="wb-field"><span class="wb-field-label">Homepage</span><div class="wb-string-wrap"><input class="wb-string" data-br-set="homepage" value="${escAttr(settings.homepage)}"></div></div>
                <div class="wb-field"><span class="wb-field-label">User-Agent</span><div class="wb-string-wrap"><input class="wb-string" data-br-set="userAgent" value="${escAttr(settings.userAgent)}"></div></div>
                <label class="wb-checkbox-btn ${settings.allowJS ? 'checked' : ''}" data-br-chk="allowJS"><span class="wb-checkbox-box">${settings.allowJS ? 'x' : ''}</span><span>Enable JavaScript (in isolated opaque sandbox)</span></label>
                <label class="wb-checkbox-btn ${settings.loadImages ? 'checked' : ''}" data-br-chk="loadImages"><span class="wb-checkbox-box">${settings.loadImages ? 'x' : ''}</span><span>Load Images</span></label>
                <label class="wb-checkbox-btn ${settings.allowLocalNetwork ? 'checked' : ''}" data-br-chk="allowLocalNetwork"><span class="wb-checkbox-box">${settings.allowLocalNetwork ? 'x' : ''}</span><span>Allow Local / Private LAN Access (127.0.0.1, 192.168.x.x, 10.x.x.x)</span></label>
                <label class="wb-checkbox-btn ${settings.insecureTLS ? 'checked' : ''}" data-br-chk="insecureTLS"><span class="wb-checkbox-box">${settings.insecureTLS ? 'x' : ''}</span><span>Allow Self-Signed TLS (for LAN routers / Proxmox / NAS)</span></label>
              </div>
            </section>
            <div class="wb-hbox">
              <button type="button" class="wb-btn" data-br-save-set>Save Settings</button>
              <button type="button" class="wb-btn" data-br-close-set>Back to Browser</button>
            </div>
            <div class="wb-readout">All cookies are stored server-side in ./browser/data/cookies.json and never touch your browser's cookies or storage.</div>
          </div>`;
      };

      const state = {
        frame,
        onFrameNav: (u, title) => {
          if (urlInput && document.activeElement !== urlInput) urlInput.value = u;
          if (hist[histIdx] !== u) { hist.splice(histIdx + 1); hist.push(u); histIdx = hist.length - 1; }
          if (statusEl) statusEl.textContent = title ? `${title} — ${u}` : u;
          refreshCookieCount();
        }
      };
      browsers.set(id, state);

      frame.addEventListener('load', () => { refreshCookieCount(); });

      root.addEventListener('click', async (e) => {
        const chk = e.target.closest('[data-br-chk]');
        if (chk) {
          const k = chk.dataset.brChk;
          settings[k] = !settings[k];
          renderSettings();
          return;
        }
        if (e.target.closest('[data-br-save-set]')) {
          const hp = $('[data-br-set="homepage"]', settingsEl);
          const ua = $('[data-br-set="userAgent"]', settingsEl);
          if (hp) settings.homepage = hp.value.trim() || 'https://example.com';
          if (ua) settings.userAgent = ua.value.trim();
          const res = await fetch('/api/browser/settings', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify(settings)
          });
          if (res.ok) {
            settings = await res.json();
            homeURL = settings.homepage;
            frame.setAttribute('sandbox', settings.allowJS ? 'allow-scripts allow-forms' : 'allow-forms');
            if (statusEl) statusEl.textContent = 'Saved isolated settings to ./browser/config/settings.json';
          }
          return;
        }
        if (e.target.closest('[data-br-close-set]')) {
          showingSettings = false;
          if (stage) stage.hidden = false;
          if (settingsEl) settingsEl.hidden = true;
          return;
        }
        const btn = e.target.closest('[data-br-act]');
        if (!btn) return;
        switch (btn.dataset.brAct) {
          case 'go':
            navigateTo(urlInput?.value || homeURL, true);
            break;
          case 'home':
            navigateTo(homeURL, true);
            break;
          case 'reload':
            navigateTo(hist[histIdx] || urlInput?.value || homeURL, false);
            break;
          case 'back':
            if (histIdx > 0) { histIdx--; navigateTo(hist[histIdx], false); }
            break;
          case 'forward':
            if (histIdx < hist.length - 1) { histIdx++; navigateTo(hist[histIdx], false); }
            break;
          case 'settings':
            showingSettings = !showingSettings;
            if (stage) stage.hidden = showingSettings;
            if (settingsEl) settingsEl.hidden = !showingSettings;
            if (showingSettings) { await refreshCookieCount(); renderSettings(); }
            break;
          case 'clear-data': {
            if (!(await window.wbDialogs.confirm('Clear isolated cookies (./browser/data/cookies.json), history, and cache?'))) return;
            const res = await fetch(`/api/browser/action?id=${enc(id)}&op=clear-data`, { method: 'POST' });
            if (statusEl) statusEl.textContent = res.ok ? await res.text() : 'Clear failed: ' + await res.text();
            await refreshCookieCount();
            break;
          }
        }
      });

      urlInput?.addEventListener('keydown', (e) => {
        if (e.key === 'Enter') { e.preventDefault(); navigateTo(urlInput.value, true); }
      });

      refreshCookieCount();
    });
  };

  // ---------- Headless Chromium (CDP + WebGL/2D Canvas) ----------
  const chromiums = new Map();

  const createCanvasRenderer = (canvas) => {
    const gl = canvas.getContext('webgl', { alpha: false, antialias: false, preserveDrawingBuffer: false });
    if (gl) {
      const vsSrc = 'attribute vec2 p;varying vec2 uv;void main(){uv=vec2(p.x*0.5+0.5,0.5-p.y*0.5);gl_Position=vec4(p,0.0,1.0);}';
      const fsSrc = 'precision mediump float;uniform sampler2D t;varying vec2 uv;void main(){gl_FragColor=texture2D(t,uv);}';
      const compile = (type, src) => {
        const s = gl.createShader(type);
        gl.shaderSource(s, src);
        gl.compileShader(s);
        return s;
      };
      const prog = gl.createProgram();
      gl.attachShader(prog, compile(gl.VERTEX_SHADER, vsSrc));
      gl.attachShader(prog, compile(gl.FRAGMENT_SHADER, fsSrc));
      gl.linkProgram(prog);
      gl.useProgram(prog);
      const buf = gl.createBuffer();
      gl.bindBuffer(gl.ARRAY_BUFFER, buf);
      gl.bufferData(gl.ARRAY_BUFFER, new Float32Array([-1, -1, 1, -1, -1, 1, 1, 1]), gl.STATIC_DRAW);
      const loc = gl.getAttribLocation(prog, 'p');
      gl.enableVertexAttribArray(loc);
      gl.vertexAttribPointer(loc, 2, gl.FLOAT, false, 0, 0);
      const tex = gl.createTexture();
      gl.bindTexture(gl.TEXTURE_2D, tex);
      gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_S, gl.CLAMP_TO_EDGE);
      gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_WRAP_T, gl.CLAMP_TO_EDGE);
      gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MIN_FILTER, gl.LINEAR);
      gl.texParameteri(gl.TEXTURE_2D, gl.TEXTURE_MAG_FILTER, gl.LINEAR);
      return {
        mode: 'WebGL',
        draw: (img) => {
          if (canvas.width !== img.naturalWidth || canvas.height !== img.naturalHeight) {
            canvas.width = img.naturalWidth;
            canvas.height = img.naturalHeight;
          }
          gl.viewport(0, 0, canvas.width, canvas.height);
          gl.bindTexture(gl.TEXTURE_2D, tex);
          gl.texImage2D(gl.TEXTURE_2D, 0, gl.RGBA, gl.RGBA, gl.UNSIGNED_BYTE, img);
          gl.drawArrays(gl.TRIANGLE_STRIP, 0, 4);
        }
      };
    }
    const ctx2d = canvas.getContext('2d');
    return {
      mode: '2D',
      draw: (img) => {
        if (!ctx2d) return;
        if (canvas.width !== img.naturalWidth || canvas.height !== img.naturalHeight) {
          canvas.width = img.naturalWidth;
          canvas.height = img.naturalHeight;
        }
        ctx2d.drawImage(img, 0, 0);
      }
    };
  };

  const syncChromium = () => {
    for (const [id, st] of chromiums) {
      if (!document.getElementById(`chromium-${id}`)) {
        st.destroy();
        chromiums.delete(id);
      }
    }
    $$('[data-chromium]').forEach((root) => {
      const id = root.dataset.chromium;
      if (chromiums.has(id)) return;
      const canvas = $('[data-chr-canvas]', root);
      const stage = $('[data-chr-stage]', root);
      const urlInput = $('[data-chr-url]', root);
      const statusEl = $('[data-chr-status]', root);
      const rendererEl = $('[data-chr-renderer]', root);
      const errEl = $('[data-chr-error]', root);
      const provBox = $('[data-chr-prov]', root);
      const provFill = $('[data-chr-prov-fill]', root);
      const provLabel = $('[data-chr-prov-label]', root);
      if (!canvas) return;

      const renderer = createCanvasRenderer(canvas);
      if (rendererEl) rendererEl.textContent = renderer.mode;

      let es = null;
      let provTimer = null;
      let resizeTimer = null;
      let lastMove = 0;

      const showError = (msg) => {
        if (!errEl) return;
        if (!msg) { errEl.hidden = true; errEl.textContent = ''; return; }
        errEl.hidden = false;
        errEl.textContent = msg;
      };

      const sendInput = (payload) => {
        fetch(`/api/chromium/input?id=${enc(id)}`, {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(payload)
        }).catch(() => {});
      };

      const connectStream = () => {
        if (es) { es.close(); es = null; }
        showError('');
        const rect = stage ? stage.getBoundingClientRect() : { width: 960, height: 520 };
        const w = Math.max(320, Math.round(rect.width || 960));
        const h = Math.max(240, Math.round(rect.height || 520));
        const initURL = urlInput?.value || root.dataset.initUrl || 'https://example.com';
        es = new EventSource(`/api/chromium/stream?id=${enc(id)}&w=${w}&h=${h}&url=${enc(initURL)}`);
        es.addEventListener('frame', (ev) => {
          const img = new Image();
          img.onload = () => renderer.draw(img);
          img.src = 'data:image/jpeg;base64,' + ev.data;
        });
        es.addEventListener('meta', (ev) => {
          try {
            const m = JSON.parse(ev.data);
            if (m.url && urlInput && document.activeElement !== urlInput) urlInput.value = m.url;
          } catch (_) {}
        });
        es.addEventListener('status', (ev) => {
          if (statusEl) statusEl.textContent = ev.data;
        });
        es.addEventListener('error', (ev) => {
          if (ev.data) {
            showError(ev.data);
            if (statusEl) statusEl.textContent = 'Chromium error';
            if (es) { es.close(); es = null; }
          }
        });
      };

      const startProvision = async () => {
        showError('');
        if (provBox) provBox.hidden = false;
        if (provFill) provFill.style.width = '2%';
        if (provLabel) provLabel.textContent = 'Starting Chromium download...';
        await fetch('/api/chromium/provision', { method: 'POST' });
        if (provTimer) clearInterval(provTimer);
        provTimer = setInterval(async () => {
          try {
            const r = await fetch('/api/chromium/provision/status');
            if (!r.ok) return;
            const st = await r.json();
            if (provFill) provFill.style.width = `${st.percent || 0}%`;
            if (provLabel) provLabel.textContent = `${st.percent || 0}% — ${st.stage || ''}`;
            if (!st.running) {
              clearInterval(provTimer);
              provTimer = null;
              if (st.error) {
                showError(st.error);
              } else if (st.done) {
                if (provBox) provBox.hidden = true;
                if (statusEl) statusEl.textContent = 'Provisioned Chromium — connecting...';
                connectStream();
              }
            }
          } catch (_) {}
        }, 500);
      };

      const canvasCoords = (e) => {
        const r = canvas.getBoundingClientRect();
        const sx = (canvas.width || r.width || 1) / (r.width || 1);
        const sy = (canvas.height || r.height || 1) / (r.height || 1);
        return { x: Math.round((e.clientX - r.left) * sx), y: Math.round((e.clientY - r.top) * sy) };
      };
      const modsFor = (e) => (e.altKey ? 1 : 0) | (e.ctrlKey ? 2 : 0) | (e.metaKey ? 4 : 0) | (e.shiftKey ? 8 : 0);
      const btnName = (b) => (b === 1 ? 'middle' : b === 2 ? 'right' : 'left');

      canvas.addEventListener('mousedown', (e) => {
        canvas.focus();
        const { x, y } = canvasCoords(e);
        sendInput({ kind: 'mouse', type: 'mousePressed', x, y, button: btnName(e.button), buttons: e.buttons, clicks: e.detail || 1, modifiers: modsFor(e) });
      });
      canvas.addEventListener('mouseup', (e) => {
        const { x, y } = canvasCoords(e);
        sendInput({ kind: 'mouse', type: 'mouseReleased', x, y, button: btnName(e.button), buttons: e.buttons, clicks: 1, modifiers: modsFor(e) });
      });
      canvas.addEventListener('mousemove', (e) => {
        const now = performance.now();
        if (now - lastMove < 32) return;
        lastMove = now;
        const { x, y } = canvasCoords(e);
        sendInput({ kind: 'mouse', type: 'mouseMoved', x, y, buttons: e.buttons, modifiers: modsFor(e) });
      });
      canvas.addEventListener('wheel', (e) => {
        e.preventDefault();
        const { x, y } = canvasCoords(e);
        sendInput({ kind: 'mouse', type: 'mouseWheel', x, y, deltaX: e.deltaX, deltaY: e.deltaY, modifiers: modsFor(e) });
      }, { passive: false });
      canvas.addEventListener('contextmenu', (e) => e.preventDefault());
      canvas.addEventListener('keydown', (e) => {
        e.preventDefault();
        const text = e.key.length === 1 && !e.ctrlKey && !e.metaKey ? e.key : (e.key === 'Enter' ? '\r' : '');
        sendInput({ kind: 'key', type: 'keyDown', key: e.key, code: e.code, text, modifiers: modsFor(e) });
      });
      canvas.addEventListener('keyup', (e) => {
        e.preventDefault();
        sendInput({ kind: 'key', type: 'keyUp', key: e.key, code: e.code, modifiers: modsFor(e) });
      });

      const ro = new ResizeObserver(() => {
        if (!stage) return;
        clearTimeout(resizeTimer);
        resizeTimer = setTimeout(() => {
          const r = stage.getBoundingClientRect();
          const w = Math.max(320, Math.round(r.width));
          const h = Math.max(240, Math.round(r.height));
          sendInput({ kind: 'resize', width: w, height: h });
        }, 180);
      });
      if (stage) ro.observe(stage);

      root.addEventListener('click', async (e) => {
        const btn = e.target.closest('[data-chr-act]');
        if (!btn) return;
        const act = btn.dataset.chrAct;
        switch (act) {
          case 'go': {
            const target = normalizeClientURL(urlInput?.value || '');
            if (!target) return;
            if (urlInput) urlInput.value = target;
            await fetch(`/api/chromium/action?id=${enc(id)}&op=navigate&url=${enc(target)}`, { method: 'POST' });
            break;
          }
          case 'back':
          case 'forward':
          case 'reload':
            await fetch(`/api/chromium/action?id=${enc(id)}&op=${act}`, { method: 'POST' });
            break;
          case 'provision':
            await startProvision();
            break;
          case 'clear-data': {
            if (!(await window.wbDialogs.confirm('Clear Chromium profile (./chromium/data) and cache (./chromium/cache)?'))) return;
            if (es) { es.close(); es = null; }
            const res = await fetch(`/api/chromium/action?id=${enc(id)}&op=clear-data`, { method: 'POST' });
            if (statusEl) statusEl.textContent = res.ok ? await res.text() : 'Clear failed';
            break;
          }
        }
      });

      urlInput?.addEventListener('keydown', (e) => {
        if (e.key === 'Enter') {
          e.preventDefault();
          const target = normalizeClientURL(urlInput.value);
          if (!target) return;
          urlInput.value = target;
          fetch(`/api/chromium/action?id=${enc(id)}&op=navigate&url=${enc(target)}`, { method: 'POST' }).catch(() => {});
        }
      });

      chromiums.set(id, {
        destroy: () => {
          if (es) es.close();
          if (provTimer) clearInterval(provTimer);
          if (resizeTimer) clearTimeout(resizeTimer);
          ro.disconnect();
          fetch(`/api/chromium/action?id=${enc(id)}&op=close`, { method: 'POST' }).catch(() => {});
        }
      });

      if (root.dataset.hasBin === '1') {
        connectStream();
      }
    });
  };

  document.addEventListener('talkdom:done', () => { syncSelectionClasses(); syncTerminals(); syncBrowsers(); syncChromium(); });
  new MutationObserver(() => { syncTerminals(); syncBrowsers(); syncChromium(); }).observe(document.body, { childList: true, subtree: true });

  talkDOM.send('desktop get: /api/desktop apply: inner');
})();
