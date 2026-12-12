/* Webbench UI Library — Intuition Window Manager & GadTools Widget Layer for talkDOM */
(() => {
  'use strict';

  const M = window.talkDOM?.methods;
  if (!M) return;

  let zTop = 20, cascade = 0, drag = null;
  const $ = (q, r = document) => r.querySelector(q);
  const $$ = (q, r = document) => [...r.querySelectorAll(q)];

  function requester(kind, message, initial = '') {
    const dialog = document.createElement('dialog');
    dialog.className = 'wb-ereq' + (kind === 'prompt' ? ' is-input' : '');
    const title = kind === 'prompt' ? 'Input Request' : 'System Request';
    dialog.setAttribute('aria-label', title);
    dialog.innerHTML = `<header class="wb-ereq-titlebar"><strong class="wb-ereq-drag"></strong><span class="wb-depth-mark wb-gadget wb-gadget-depth" aria-hidden="true"><span class="wb-glyph-depth"></span></span></header>
      <form method="dialog"><div class="wb-ereq-body"><p class="wb-ereq-text"></p></div>
      <div class="wb-ereq-gadgets"><button class="wb-btn" value="ok">Ok</button></div></form>`;
    $('.wb-ereq-drag', dialog).textContent = title;
    $('.wb-ereq-text', dialog).textContent = message;
    let input;
    if (kind === 'prompt') {
      const field = document.createElement('label');
      field.className = 'wb-ereq-field';
      field.innerHTML = 'Name: <span class="wb-string-wrap"><input class="wb-string"></span>';
      input = $('input', field);
      input.value = initial;
      input.setAttribute('aria-label', message);
      $('.wb-ereq-body', dialog).append(field);
    }
    if (kind !== 'alert') {
      const cancel = document.createElement('button');
      cancel.className = 'wb-btn';
      cancel.value = 'cancel';
      cancel.textContent = 'Cancel';
      $('.wb-ereq-gadgets', dialog).append(cancel);
    }
    $('form', dialog).addEventListener('submit', event => {
      event.preventDefault();
      dialog.close(event.submitter?.value || 'ok');
    });
    enableRequesterDrag(dialog);
    dialog.addEventListener('keydown', event => event.stopPropagation());
    document.body.append(dialog);
    return new Promise(resolve => {
      dialog.addEventListener('close', () => {
        const ok = dialog.returnValue === 'ok';
        dialog.remove();
        resolve(input ? (ok ? input.value : null) : ok);
      }, { once: true });
      dialog.showModal();
      if (input) { input.focus(); input.select(); }
    });
  }

  function enableRequesterDrag(dialog) {
    const bar = $('.wb-ereq-titlebar', dialog);
    bar.onpointerdown = event => {
      if (event.button !== 0) return;
      const rect = dialog.getBoundingClientRect();
      const dx = event.clientX - rect.left, dy = event.clientY - rect.top;
      dialog.style.margin = '0';
      dialog.style.inset = 'auto';
      const move = e => {
        dialog.style.left = Math.max(0, Math.min(innerWidth - rect.width, e.clientX - dx)) + 'px';
        dialog.style.top = Math.max(0, Math.min(innerHeight - rect.height, e.clientY - dy)) + 'px';
      };
      move(event);
      bar.setPointerCapture(event.pointerId);
      bar.onpointermove = move;
      bar.onlostpointercapture = () => { bar.onpointermove = null; };
      event.preventDefault();
    };
  }

  async function pickPath(mode, accept = () => true, initial = '') {
    const dialog = document.createElement('dialog');
    dialog.className = 'wb-ereq';
    dialog.setAttribute('aria-label', 'File browser');
    dialog.innerHTML = `<header class="wb-ereq-titlebar"><strong class="wb-ereq-drag">File Browser</strong><span class="wb-depth-mark wb-gadget wb-gadget-depth" aria-hidden="true"><span class="wb-glyph-depth"></span></span></header>
      <div class="wb-ereq-body"><output class="wb-readout wb-readout-white"></output><select class="wb-picker-list" size="12" aria-label="Drawer contents"></select></div>
      <div class="wb-ereq-gadgets"><button type="button" class="wb-btn" data-parent>Parent</button><button type="button" class="wb-btn" data-open>Open</button><button type="button" class="wb-btn" data-choose>Choose</button><button type="button" class="wb-btn" data-cancel>Cancel</button></div>`;
    const list = $('select', dialog);
    let current, parent, result = null, revision = 0;
    async function browse(path) {
      const request = ++revision;
      try {
        const response = await fetch('/api/picker?path=' + encodeURIComponent(path));
        if (!response.ok) throw Error(await response.text());
        const data = await response.json();
        if (request !== revision || !dialog.open) return;
        current = data.path; parent = data.parent;
        $('output', dialog).textContent = current;
        list.replaceChildren();
        for (const entry of data.entries) {
          if (!entry.Directory && (mode === 'directory' || !accept(entry.Name))) continue;
          const option = new Option(entry.Name + (entry.Directory ? '/' : ''), entry.Name);
          option.dataset.dir = String(entry.Directory);
          list.add(option);
        }
        list.selectedIndex = -1;
      } catch (err) { if (dialog.open && request === revision) $('output', dialog).textContent = err.message; }
    }
    function choose(open) {
      if (!current) return;
      const item = list.selectedOptions[0];
      const path = item ? current.replace(/\/$/, '') + '/' + item.value : current;
      if (item?.dataset.dir === 'true' && (open || mode === 'file')) return browse(path);
      if (mode === 'file' && !item) return;
      result = path; dialog.close();
    }
    list.ondblclick = () => choose(true);
    $('[data-open]', dialog).onclick = () => choose(true);
    $('[data-choose]', dialog).onclick = () => choose(false);
    $('[data-parent]', dialog).onclick = () => parent && browse(parent);
    $('[data-cancel]', dialog).onclick = () => dialog.close();
    enableRequesterDrag(dialog);
    dialog.onkeydown = event => event.stopPropagation();
    document.body.append(dialog);
    dialog.showModal();
    browse(initial);
    await new Promise(resolve => dialog.addEventListener('close', resolve, {once:true}));
    dialog.remove();
    return result;
  }

  window.wbDialogs = {
    pickPath,
    alert: message => requester('alert', message),
    confirm: message => requester('confirm', message),
    prompt: (message, initial) => requester('prompt', message, initial)
  };
  M['alert:'] = (_el, message) => window.wbDialogs.alert(message);
  M['input:'] = (_el, message, initial) => window.wbDialogs.prompt(message, initial);
  M['confirm:'] = async (_el, message) => {
    if (!await window.wbDialogs.confirm(message)) return Promise.reject('cancelled');
  };

  function focusWin(win) {
    if (!win) return;
    $$('.wb-window.active').forEach((w) => w.classList.remove('active'));
    win.classList.add('active');
    win.style.zIndex = String(++zTop);
  }

  Object.assign(M, {
    /* ---------- Intuition Window & Menu Primitives ---------- */
    'wb-menu:': (el, name) => $$('.wb-menu', el).forEach((m) =>
      m.classList.toggle('open', name !== 'none' && m.dataset.menu === name && !m.classList.contains('open'))),
    'wb-redirect:': (_el, target) => { window.location.replace(target || '/'); },
    'wb-theme:': (_el, mode) => {
      const cur = window.wbPrefs?.get?.() || {};
      const dark = mode === 'toggle' ? cur.palette !== 'dark' : mode === 'dark';
      if (window.wbPrefs) {
        window.wbPrefs.apply({ palette: dark ? 'dark' : 'classic' }, true);
      } else {
        const root = document.documentElement;
        if (dark) root.dataset.theme = 'dark'; else delete root.dataset.theme;
        try { localStorage.setItem('wb-theme', dark ? 'dark' : 'light'); } catch (_) { /* ignore */ }
        $$('[data-theme-toggle]').forEach((b) => b.setAttribute('aria-checked', String(dark)));
      }
    },
    'wb-prefs:': (_el, payload) => {
      if (!window.wbPrefs) return;
      if (payload === 'reset') { window.wbPrefs.reset(true); tickClocks(); return; }
      if (payload === 'beep') { window.wbPrefs.beep(); return; }
      try {
        const parsed = JSON.parse(decodeURIComponent(payload));
        const persist = parsed.__save === true;
        delete parsed.__save;
        window.wbPrefs.apply(parsed, persist);
        tickClocks();
      } catch (_) { /* ignore malformed payload */ }
    },
    'wb-close:': (_el, id) => $(`#${id}`)?.remove(),
    'wb-close-active:': () => $('.wb-window.active')?.remove(),
    'wb-zoom:': (_el, id) => { const w = $(`#${id}`); if (w) { w.classList.toggle('zoomed'); focusWin(w); syncWindowScrollbars(w); } },
    'wb-depth:': (el, id) => {
      const w = $(`#${id}`), ws = $$('.wb-window', el);
      if (!w || ws.length < 2) return;
      const top = ws.reduce((a, b) => (+a.style.zIndex > +b.style.zIndex ? a : b));
      if (w === top) {
        w.style.zIndex = String(Math.max(1, Math.min(...ws.map((x) => +x.style.zIndex || 10)) - 1));
        focusWin(ws.filter((x) => x !== w).reduce((a, b) => (+a.style.zIndex > +b.style.zIndex ? a : b)));
      } else focusWin(w);
    },
    'wb-cycle-win:': (el) => {
      const ws = $$('.wb-window', el);
      if (ws.length > 1) focusWin(ws.reduce((a, b) => (+a.style.zIndex < +b.style.zIndex ? a : b)));
    },
    'wb-cleanup:': () => $$('.wb-window').forEach((w, i) => {
      w.classList.remove('zoomed');
      w.style.left = `${120 + (i % 6) * 28}px`;
      w.style.top = `${24 + (i % 6) * 28}px`;
    }),

    /* ---------- GadTools 3.1 Widget Primitives ---------- */
    'ui-cycle:': (el) => {
      const opts = (el.dataset.options || '').split('|').filter(Boolean);
      if (!opts.length) return '';
      const next = ((parseInt(el.dataset.index || '0', 10) || 0) + 1) % opts.length;
      el.dataset.index = String(next);
      const val = opts[next];
      const lbl = $('.wb-cycle-label', el), inp = $('input[type="hidden"]', el);
      if (lbl) lbl.textContent = val;
      if (inp) inp.value = val;
      return val;
    },
    'ui-check:': (el) => {
      const on = el.classList.toggle('checked');
      const box = $('.wb-checkbox-box', el), inp = $('input[type="hidden"]', el);
      if (box) box.textContent = on ? 'x' : '';
      if (inp) inp.value = on ? 'true' : 'false';
      return on ? 'true' : 'false';
    },
    'ui-mx:': (el, val) => {
      $$('.wb-mx-item', el).forEach((b) => b.classList.toggle('selected', b.dataset.value === val));
      const inp = $('input[type="hidden"]', el);
      if (inp) inp.value = val;
      return val;
    },
    'ui-tab:': (el, key) => {
      $$(':scope > .wb-tab-bar > .wb-tab-btn', el).forEach((b) => b.classList.toggle('active', b.dataset.tab === key));
      $$(':scope > .wb-tab-panel', el).forEach((p) => p.classList.toggle('active', p.dataset.panel === key));
      return key;
    }
  });

  /* ---------- Intuition Event Delegation (Drag/Resize, Window Dedupe, Clock) ---------- */
  document.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && e.target.matches('form:not([sender-submit]) .wb-string')) {
      const btn = e.target.form?.querySelector('[sender*=" with: "]');
      if (btn) { e.preventDefault(); btn.click(); }
    }
  });

  document.addEventListener('input', (e) => {
    if (e.target.matches('.wb-slider[data-readout]')) {
      const out = $(`#${e.target.dataset.readout}`);
      if (out) out.textContent = e.target.value;
    }
  });

  document.addEventListener('mousedown', (e) => {
    if (!e.target.closest('.wb-menubar') && $('.wb-menu.open')) talkDOM.send('menubar wb-menu: none');
    const win = e.target.closest('.wb-window');
    if (win) focusWin(win);
    const h = e.target.closest('[data-drag], [data-resize]');
    const el = h && $(`#${h.dataset.drag || h.dataset.resize}`);
    if (el && !el.classList.contains('zoomed')) {
      drag = { el, move: Boolean(h.dataset.drag), x: e.clientX, y: e.clientY, l: el.offsetLeft, t: el.offsetTop, w: el.offsetWidth, h: el.offsetHeight };
    }
  });
  document.addEventListener('mousemove', (e) => {
    if (!drag) return;
    if (drag.move) { drag.el.style.left = `${Math.max(0, drag.l + e.clientX - drag.x)}px`; drag.el.style.top = `${Math.max(0, drag.t + e.clientY - drag.y)}px`; }
    else { drag.el.style.width = `${Math.max(280, drag.w + e.clientX - drag.x)}px`; drag.el.style.height = `${Math.max(160, drag.h + e.clientY - drag.y)}px`; syncWindowScrollbars(drag.el); }
  });
  document.addEventListener('mouseup', () => { drag = null; });

  /* ---------- Authentic AmigaOS 3.1 Live Proportional Window Scrollbars ---------- */
  const wiredWindows = new WeakSet();
  let scrollDrag = null;
  let scrollRepeat = null;

  function syncWindowScrollbars(win) {
    if (!win) return;
    const body = $('.wb-win-body', win);
    if (!body) return;

    const vTrack = $('[data-scroll-track="y"]', win);
    const vKnob = $('[data-scroll-knob="y"]', win);
    if (vTrack && vKnob) {
      const trackH = Math.max(0, vTrack.clientHeight - 2);
      const scrollH = Math.max(1, body.scrollHeight);
      const viewH = Math.max(1, body.clientHeight);
      const maxScroll = Math.max(0, scrollH - viewH);
      if (maxScroll <= 1 || trackH <= 0) {
        vKnob.style.top = '1px';
        vKnob.style.height = `${Math.max(0, trackH)}px`;
        vTrack.classList.add('is-full');
      } else {
        const knobH = Math.max(16, Math.min(trackH, Math.round((viewH / scrollH) * trackH)));
        const maxTop = Math.max(0, trackH - knobH);
        const top = Math.round((body.scrollTop / maxScroll) * maxTop);
        vKnob.style.top = `${1 + top}px`;
        vKnob.style.height = `${knobH}px`;
        vTrack.classList.remove('is-full');
      }
    }

    const hTrack = $('[data-scroll-track="x"]', win);
    const hKnob = $('[data-scroll-knob="x"]', win);
    if (hTrack && hKnob) {
      const trackW = Math.max(0, hTrack.clientWidth - 2);
      const scrollW = Math.max(1, body.scrollWidth);
      const viewW = Math.max(1, body.clientWidth);
      const maxScroll = Math.max(0, scrollW - viewW);
      if (maxScroll <= 1 || trackW <= 0) {
        hKnob.style.left = '1px';
        hKnob.style.width = `${Math.max(0, trackW)}px`;
        hTrack.classList.add('is-full');
      } else {
        const knobW = Math.max(16, Math.min(trackW, Math.round((viewW / scrollW) * trackW)));
        const maxLeft = Math.max(0, trackW - knobW);
        const left = Math.round((body.scrollLeft / maxScroll) * maxLeft);
        hKnob.style.left = `${1 + left}px`;
        hKnob.style.width = `${knobW}px`;
        hTrack.classList.remove('is-full');
      }
    }
  }

  function wireWindowScrollbars(win) {
    if (!win || wiredWindows.has(win)) return;
    const body = $('.wb-win-body', win);
    if (!body) return;
    wiredWindows.add(win);
    body.addEventListener('scroll', () => syncWindowScrollbars(win), { passive: true });
    if (typeof ResizeObserver !== 'undefined') {
      const ro = new ResizeObserver(() => syncWindowScrollbars(win));
      ro.observe(body);
      if (body.firstElementChild) ro.observe(body.firstElementChild);
    }
    const mo = new MutationObserver(() => requestAnimationFrame(() => syncWindowScrollbars(win)));
    mo.observe(body, { childList: true, subtree: true });
    requestAnimationFrame(() => syncWindowScrollbars(win));
  }

  const stopScrollRepeat = () => {
    if (scrollRepeat) { clearInterval(scrollRepeat.iv); clearTimeout(scrollRepeat.to); scrollRepeat = null; }
  };

  document.addEventListener('mousedown', (e) => {
    if (e.button !== 0) return;
    const arrow = e.target.closest('[data-scroll-dir]');
    if (arrow) {
      const win = arrow.closest('.wb-window');
      const body = win && $('.wb-win-body', win);
      if (!body) return;
      e.preventDefault();
      focusWin(win);
      const dir = arrow.dataset.scrollDir;
      const step = () => {
        if (dir === 'up') body.scrollTop -= 28;
        else if (dir === 'down') body.scrollTop += 28;
        else if (dir === 'left') body.scrollLeft -= 28;
        else if (dir === 'right') body.scrollLeft += 28;
        syncWindowScrollbars(win);
      };
      step();
      stopScrollRepeat();
      const to = setTimeout(() => {
        const iv = setInterval(step, 55);
        scrollRepeat = { to: null, iv };
      }, 280);
      scrollRepeat = { to, iv: null };
      return;
    }

    const knob = e.target.closest('[data-scroll-knob]');
    if (knob) {
      const win = knob.closest('.wb-window');
      const body = win && $('.wb-win-body', win);
      const track = knob.parentElement;
      if (!body || !track) return;
      e.preventDefault();
      focusWin(win);
      const axis = knob.dataset.scrollKnob;
      scrollDrag = {
        win, body, track, knob, axis,
        startClient: axis === 'y' ? e.clientY : e.clientX,
        startScroll: axis === 'y' ? body.scrollTop : body.scrollLeft
      };
      return;
    }

    const track = e.target.closest('[data-scroll-track]');
    if (track) {
      const win = track.closest('.wb-window');
      const body = win && $('.wb-win-body', win);
      const knobEl = $('[data-scroll-knob]', track);
      if (!body || !knobEl) return;
      e.preventDefault();
      focusWin(win);
      const r = knobEl.getBoundingClientRect();
      if (track.dataset.scrollTrack === 'y') {
        if (e.clientY < r.top) body.scrollTop -= Math.max(40, body.clientHeight - 24);
        else if (e.clientY > r.bottom) body.scrollTop += Math.max(40, body.clientHeight - 24);
      } else {
        if (e.clientX < r.left) body.scrollLeft -= Math.max(40, body.clientWidth - 24);
        else if (e.clientX > r.right) body.scrollLeft += Math.max(40, body.clientWidth - 24);
      }
      syncWindowScrollbars(win);
    }
  });

  document.addEventListener('mousemove', (e) => {
    if (!scrollDrag) return;
    const { win, body, track, knob, axis, startClient, startScroll } = scrollDrag;
    if (axis === 'y') {
      const maxScroll = Math.max(0, body.scrollHeight - body.clientHeight);
      const maxTravel = Math.max(1, (track.clientHeight - 2) - knob.offsetHeight);
      body.scrollTop = startScroll + ((e.clientY - startClient) / maxTravel) * maxScroll;
    } else {
      const maxScroll = Math.max(0, body.scrollWidth - body.clientWidth);
      const maxTravel = Math.max(1, (track.clientWidth - 2) - knob.offsetWidth);
      body.scrollLeft = startScroll + ((e.clientX - startClient) / maxTravel) * maxScroll;
    }
    syncWindowScrollbars(win);
  });

  document.addEventListener('mouseup', () => { scrollDrag = null; stopScrollRepeat(); });
  window.addEventListener('blur', () => { scrollDrag = null; stopScrollRepeat(); });

  const tickClocks = () => {
    const now = new Date(), s = now.getSeconds(), m = now.getMinutes(), h = now.getHours();
    const p = window.wbPrefs?.get?.() || { clock24h: true, clockSeconds: true, clockDate: false };
    const pad = (n) => String(n).padStart(2, '0');
    const hh = p.clock24h ? pad(h) : pad(((h + 11) % 12) + 1);
    const suffix = p.clock24h ? '' : (h >= 12 ? ' PM' : ' AM');
    const timeStr = `${hh}:${pad(m)}${p.clockSeconds ? ':' + pad(s) : ''}${suffix}`;
    const label = p.clockDate ? `${now.toISOString().slice(0, 10)} ${timeStr}` : timeStr;
    $$('[data-clock-root]').forEach((el) => {
      $('.clk-s', el)?.setAttribute('transform', `rotate(${s * 6} 50 50)`);
      $('.clk-m', el)?.setAttribute('transform', `rotate(${m * 6 + s * 0.1} 50 50)`);
      $('.clk-h', el)?.setAttribute('transform', `rotate(${(h % 12) * 30 + m * 0.5} 50 50)`);
      const d = $('[data-clock-digital]', el); if (d) d.textContent = label;
    });
  };
  setInterval(tickClocks, 1000);

  /* Position newly appended Intuition windows & deduplicate by data-key */
  document.addEventListener('talkdom:done', () => {
    const seen = new Map();
    for (const w of $$('.wb-window')) {
      const k = w.dataset.key;
      if (k && seen.has(k)) {
        const orig = seen.get(k);
        w.remove();
        focusWin(orig);
        continue;
      }
      if (k) seen.set(k, w);
      if (!w.dataset.placed) {
        const off = (cascade++ % 7) * 26;
        w.style.left = `${130 + off}px`;
        w.style.top = `${28 + off}px`;
        w.dataset.placed = '1';
        focusWin(w);
        $('.wb-term-screen', w)?.focus();
      }
      wireWindowScrollbars(w);
      syncWindowScrollbars(w);
    }
    tickClocks();
  });

  $$('.wb-window').forEach(wireWindowScrollbars);

  $$('[data-theme-toggle]').forEach((b) => b.setAttribute('aria-checked', String(document.documentElement.dataset.theme === 'dark')));

  $('[receiver="login-status"]')?.addEventListener('talkdom:error', (e) => {
    const code = e.detail?.error;
    const msg = code === 429 ? 'Too many login attempts. Please wait 60 seconds.' : 'Authentication failed - unauthorized or invalid credentials.';
    e.currentTarget.innerHTML = `<div class="wb-sysalert">${msg}</div>`;
  });
})();
