/* Webbench 3.1 — Minimal JS glue on top of talkDOM (talkdom.org) & filesystem.md */
(() => {
  'use strict';

  const S = { fs: { meta: {}, drives: [], byPath: {}, byAmiga: {} }, selected: null, z: 20, seq: 0, cas: 0, hist: {} };
  const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));
  const enc = encodeURIComponent;
  const dec = (s) => decodeURIComponent(s || '');
  const $ = (q, r = document) => r.querySelector(q);
  const $$ = (q, r = document) => [...r.querySelectorAll(q)];
  const tpl = (id, map) => Object.entries(map).reduce((h, [k, v]) => h.replaceAll(`__${k}__`, v), $(`#${id}`).innerHTML);
  const setStatus = (msg) => { const el = $('[receiver="status"]'); if (el) talkDOM.deliver(el, 'text:', [msg]); };

  /* 1. Structured filesystem.md Parser */
  function parseFilesystem(md) {
    const fs = { meta: {}, drives: [], byPath: {}, byAmiga: {} };
    const stack = [];
    let cur = null, fence = false, body = false;

    for (const line of String(md || '').replace(/\r\n/g, '\n').split('\n')) {
      if (fence) { if (/^```\s*$/.test(line)) fence = false; else if (cur) cur.lines.push(line); continue; }
      if (/^```/.test(line)) { fence = body = true; continue; }

      const h = line.match(/^(#{2,6})\s+(Drive|Folder|Drawer|File):\s*(.+?)\s*$/i);
      if (h) {
        const level = h[1].length, kw = h[2].toLowerCase(), kind = kw === 'drive' ? 'drive' : kw === 'file' ? 'file' : 'folder';
        const name = h[3].trim();
        while (stack.length && stack.at(-1).level >= level) stack.pop();
        const parent = stack.at(-1)?.node || null;
        const path = parent ? `${parent.path}/${name}` : name;
        const amigaPath = !parent ? `${name}:` : !parent.parentPath ? `${parent.name}:${name}` : `${parent.amigaPath}/${name}`;
        const node = { kind, name, path, amigaPath, parentPath: parent?.path || null, meta: {}, children: [], lines: [], content: '' };
        (parent ? parent.children : fs.drives).push(node);
        fs.byPath[path] = fs.byAmiga[amigaPath.toLowerCase()] = node;
        stack.push({ level, node });
        cur = node; body = false;
        continue;
      }

      const m = !body && line.match(/^-\s+([a-zA-Z0-9_-]+):\s*(.*)$/);
      if (m) { (cur ? cur.meta : fs.meta)[m[1].toLowerCase()] = m[2].trim(); continue; }
      if (cur?.kind === 'file' && (body || line.trim())) { body = true; cur.lines.push(line); }
    }

    for (const n of Object.values(fs.byPath)) {
      n.content = n.lines.join('\n').trimEnd();
      n.meta.icon ||= n.kind === 'drive' ? 'disk' : n.kind === 'folder' ? 'drawer' : 'doc';
      n.meta.flags ||= '----rwed';
      n.meta.date ||= '14-Jul-94 12:00:00';
      if (n.kind === 'file' && !n.meta.size) n.meta.size = String(n.content.length);
    }
    return fs;
  }

  /* 2. Icon & Window Render Helpers */
  const VALID_ICONS = new Set(['ram', 'disk', 'hdd', 'drawer', 'trash', 'shell', 'prefs', 'clock', 'tool', 'script', 'doc']);
  const iconSvg = (t) => {
    const k = VALID_ICONS.has(t) ? t : 'doc';
    return `<span class="wb-icon-art"><svg class="svg-normal" viewBox="0 0 28 19"><use href="#ico-${k}-0"/></svg><svg class="svg-selected" viewBox="0 0 28 19"><use href="#ico-${k}-1"/></svg></span>`;
  };

  const renderIcon = (n) => `<button type="button" class="wb-icon${S.selected === n.path ? ' selected' : ''}" data-path="${esc(n.path)}" sender="desktop select: ${enc(n.path)}; menubar menu: none" dblsender="windows open: ${enc(n.path)} | windows apply: append; menubar menu: none">${iconSvg(n.meta.icon)}<span class="wb-icon-label">${esc(n.name)}</span></button>`;

  function renderDrawer(n, mode = 'icon') {
    const items = [...n.children];
    if (mode === 'name') items.sort((a, b) => a.name.localeCompare(b.name));
    if (mode === 'size') items.sort((a, b) => Number(b.meta.size || 0) - Number(a.meta.size || 0));
    if (!items.length) return '<div class="wb-empty-drawer">(Drawer is empty)</div>';
    if (mode === 'icon') return `<div class="wb-icon-grid">${items.map(renderIcon).join('')}</div>`;
    return `<table class="wb-list-table"><thead><tr><th>Name</th><th>Size</th><th>Flags</th><th>Date</th></tr></thead><tbody>${
      items.map((c) => `<tr class="wb-list-row${S.selected === c.path ? ' selected' : ''}" data-path="${esc(c.path)}" sender="desktop select: ${enc(c.path)}" dblsender="windows open: ${enc(c.path)} | windows apply: append"><td class="wb-list-kind">${esc(c.name)}</td><td>${c.kind === 'folder' ? 'Drawer' : `${esc(c.meta.size)} bytes`}</td><td>${esc(c.meta.flags)}</td><td>${esc(c.meta.date)}</td></tr>`).join('')
    }</tbody></table>`;
  }

  const fmtK = (k) => (k >= 1048576 ? `${(k / 1048576).toFixed(1)}G` : k >= 10240 ? `${Math.round(k / 1024)}M` : `${k}K`);
  function volumeStats(n) {
    let r = n;
    while (r?.parentPath && S.fs.byPath[r.parentPath]) r = S.fs.byPath[r.parentPath];
    const cap = parseInt(r?.meta.capacity || '880', 10) || 880, used = parseInt(r?.meta.used || '128', 10) || 0, free = Math.max(0, cap - used);
    return `${Math.min(100, Math.round((used / cap) * 100))}% full, ${fmtK(free)} free, ${fmtK(used)} in use`;
  }

  function focusWin(win) {
    if (!win) return;
    $$('.wb-window.active').forEach((w) => w.classList.remove('active'));
    win.classList.add('active');
    win.style.zIndex = String(++S.z);
  }

  function winHtml({ key, title, path = '', realpath = '', dirurl = '', fileurl = '', view = 'icon', subbar = '', body = '', w = 500, h = 310, bodyClass = '' }) {
    const existing = $(`.wb-window[data-key="${CSS.escape(key)}"]`);
    if (existing) { focusWin(existing); return ''; }
    const id = `w${++S.seq}`, off = (S.cas++ % 7) * 26;
    $$('.wb-window.active').forEach((el) => el.classList.remove('active'));
    return tpl('tpl-window', {
      ID: id, KEY: esc(key), PATH: esc(path), REALPATH: esc(realpath), DIRURL: esc(dirurl), FILEURL: esc(fileurl),
      VIEW: esc(view), TITLE: esc(title), BODYCLASS: bodyClass,
      SUBBAR: subbar ? `<div class="wb-win-subbar">${subbar}</div>` : '',
      BODY: body, STYLE: `left:${130 + off}px;top:${28 + off}px;width:${w}px;height:${h}px;z-index:${++S.z}`
    });
  }

  function openAppWin(title, winurl, comment = 'Webbench UI SDK Application', w = 620, h = 400) {
    const id = `w${S.seq + 1}`;
    const html = winHtml({
      key: `sdk:${winurl}`, title, w, h,
      subbar: `<span class="wb-subbar-info">${esc(comment)}</span><span class="wb-subbar-actions"><button type="button" class="wb-mini-btn" sender="body-${id} get: ${winurl} apply: inner">Reload</button></span>`,
      body: '<div class="wb-empty-drawer">Loading application...</div>'
    });
    if (html) setTimeout(() => talkDOM.send(`body-${id} get: ${winurl} apply: inner`), 0);
    return html;
  }

  function openNode(n) {
    if (!n) return '';
    if (n.meta.sender) { talkDOM.send(n.meta.sender); return ''; }
    if (n.meta.winurl) return openAppWin(n.name, n.meta.winurl, n.meta.comment || n.name, parseInt(n.meta.width || '600', 10), parseInt(n.meta.height || '380', 10));
    if (n.meta.url) {
      const id = `w${S.seq + 1}`, recv = n.meta.poll ? `live-${id} get: ${n.meta.url} apply: text poll: ${n.meta.poll}` : `live-${id}`;
      const editBtns = n.meta.realpath ? `<button type="button" class="wb-mini-btn" sender="windows edit-file: ${id}">Edit</button><button type="button" class="wb-mini-btn" sender="windows save-file: ${id}">Save</button>` : '';
      const html = winHtml({
        key: `url:${n.path}`, title: `MultiView: ${n.name}`, path: n.path, realpath: n.meta.realpath || '', fileurl: n.meta.url, w: 600, h: 360,
        subbar: `<span class="wb-subbar-info">${esc(n.amigaPath)} (${esc(n.meta.size || '0')} bytes)</span><span class="wb-subbar-actions">${editBtns}<button type="button" class="wb-mini-btn" sender="windows info: ${enc(n.path)} | windows apply: append">Info</button><button type="button" class="wb-mini-btn" sender="live-${id} get: ${n.meta.url} apply: text">Reload</button></span>`,
        body: `<pre class="wb-doc-view" receiver="${esc(recv)}">Fetching ${esc(n.name)}...</pre>`
      });
      if (html && !n.meta.poll) setTimeout(() => talkDOM.send(`live-${id} get: ${n.meta.url} apply: text`), 0);
      return html;
    }
    if (n.meta.type === 'app' && n.meta.app === 'shell') return shellWin();
    if (n.meta.type === 'app' && n.meta.app === 'clock') return winHtml({ key: 'app:clock', title: 'Clock', w: 280, h: 240, body: $('#tpl-clock').innerHTML });
    if (n.meta.type === 'source') { talkDOM.send('windows get: ./filesystem.md | windows raw-win: filesystem.md | windows apply: append'); return ''; }
    if (n.kind === 'file') {
      return winHtml({
        key: `file:${n.path}`, title: `MultiView: ${n.name}`, path: n.path, w: 560, h: 340,
        subbar: `<span class="wb-subbar-info">${esc(n.amigaPath)} - ${esc(n.meta.size)} bytes (${esc(n.meta.flags)})</span><span class="wb-subbar-actions"><button type="button" class="wb-mini-btn" sender="windows info: ${enc(n.path)} | windows apply: append">Info</button></span>`,
        body: `<pre class="wb-doc-view">${esc(n.content || '(Empty file)')}</pre>`
      });
    }
    const id = `w${S.seq + 1}`, parentBtn = n.parentPath ? `<button type="button" class="wb-mini-btn" sender="windows open: ${enc(n.parentPath)} | windows apply: append">Parent</button>` : '';
    const fsBtns = n.meta.realpath ? `<button type="button" class="wb-mini-btn" sender="windows fs-mkdir: ${id}">+Drawer</button><button type="button" class="wb-mini-btn" sender="windows fs-touch: ${id}">+File</button>` : '';
    const needLoad = !n.children.length && n.meta.dirurl && !n.loaded;
    const html = winHtml({
      key: `dir:${n.path}`, title: n.amigaPath, path: n.path, realpath: n.meta.realpath || '', dirurl: n.meta.dirurl || '', view: 'icon', w: 580, h: 330,
      subbar: `<span class="wb-subbar-info">${esc(volumeStats(n))}</span><span class="wb-subbar-actions">${fsBtns}${parentBtn}<button type="button" class="wb-mini-btn" sender="windows win-view: ${id} mode: icon">Icon</button><button type="button" class="wb-mini-btn" sender="windows win-view: ${id} mode: name">Name</button></span>`,
      body: needLoad ? '<div class="wb-empty-drawer">Reading drawer...</div>' : renderDrawer(n, 'icon')
    });
    if (html && needLoad) setTimeout(() => talkDOM.send(`body-${id} get: ${n.meta.dirurl} | body-${id} mount-dir: ${enc(n.path)} | body-${id} apply: inner`), 0);
    return html;
  }

  function infoWin(n) {
    if (!n) return '';
    const flags = n.meta.flags, bytes = n.kind === 'file' ? Number(n.meta.size || 0) : n.children.length;
    const checks = [['Script','s'],['Archived','a'],['Readable','r'],['Writable','w'],['Executable','e'],['Deletable','d']]
      .map(([l, c]) => `<div class="wb-flag-box"><span class="wb-check${flags.includes(c) ? ' on' : ''}">${flags.includes(c) ? 'x' : ''}</span><span>${l}</span></div>`).join('');
    return winHtml({
      key: `info:${n.path}`, title: `Information: ${n.name}`, w: 480, h: 360,
      body: `<div class="wb-requester"><div class="wb-info-top"><div class="wb-info-iconbox">${iconSvg(n.meta.icon)}</div><dl class="wb-info-meta"><dt>Object:</dt><dd>${esc(n.amigaPath)}</dd><dt>Host Path:</dt><dd>${esc(n.meta.realpath || '-')}</dd><dt>${n.kind === 'file' ? 'Size:' : 'Items:'}</dt><dd>${n.kind === 'file' ? `${bytes} bytes (${Math.max(1, Math.ceil(bytes / 512))} blocks)` : `${bytes} entries`}</dd><dt>Modified:</dt><dd>${esc(n.meta.date)}</dd></dl></div><div class="wb-req-panel"><div class="wb-req-header">Protection Bits (${esc(flags)})</div><div class="wb-flags-grid">${checks}</div></div><div class="wb-req-panel"><div class="wb-req-header">Comment</div><div>${esc(n.meta.comment || '-')}</div></div><div class="wb-req-actions"><button type="button" class="wb-btn" sender="windows close: w${S.seq + 1}">OK</button></div></div>`
    });
  }

  function shellWin() {
    const id = `w${S.seq + 1}`;
    S.hist[id] = { list: [], idx: 0 };
    const html = winHtml({
      key: `shell:${id}`, title: 'Webbench Shell', w: 620, h: 320, bodyClass: 'wb-shell-body',
      body: `<div class="wb-shell-log" receiver="shell-log-${id}">New Shell process ${S.seq + 1} - Connected to host $SHELL\n</div><div class="wb-shell-line"><span class="wb-shell-prompt" id="prompt-${id}" receiver="prompt-${id}">1.~&gt;</span><input class="wb-shell-input" id="input-${id}" data-shell="${id}" autocomplete="off" spellcheck="false" aria-label="Shell command"></div>`
    });
    if (html) setTimeout(() => { talkDOM.send(`shell-log-${id} post: /api/shell?id=${id} apply: append`); $(`#input-${id}`)?.focus(); }, 0);
    return html;
  }

  function targetDirRealpath(arg) {
    const win = arg === 'active' ? $('.wb-window.active') : $(`#${arg}`);
    return win?.dataset.dirurl ? win.dataset.realpath : (S.fs.byPath[S.selected]?.kind === 'folder' || S.fs.byPath[S.selected]?.kind === 'drive' ? S.fs.byPath[S.selected]?.meta.realpath : '');
  }

  /* 3. Register Minimal talkDOM.methods */
  const M = window.talkDOM?.methods;
  if (!M) return;

  Object.assign(M, {
    'mount:': (_el, md) => {
      const next = parseFilesystem(md);
      S.fs = { meta: next.meta, drives: next.drives, byPath: { ...S.fs.byPath, ...next.byPath }, byAmiga: { ...S.fs.byAmiga, ...next.byAmiga } };
      return S.fs.drives.map(renderIcon).join('');
    },
    'mount-dir:': (el, md, encPath) => {
      const p = S.fs.byPath[dec(encPath)];
      if (!p) return '';
      const attach = (list, par) => list.map((c) => {
        c.parentPath = par.path;
        c.path = `${par.path}/${c.name}`;
        c.amigaPath = !par.parentPath ? `${par.name}:${c.name}` : `${par.amigaPath}/${c.name}`;
        S.fs.byPath[c.path] = S.fs.byAmiga[c.amigaPath.toLowerCase()] = c;
        c.children = attach(c.children, c);
        return c;
      });
      p.children = attach(parseFilesystem(`## Drive: _\n${md}`).drives[0]?.children || [], p);
      p.loaded = true;
      return renderDrawer(p, el.closest('.wb-window')?.dataset.view || 'icon');
    },
    'prompt:': (el, encodedPrompt) => { el.textContent = dec(encodedPrompt); },
    'select:': (_el, p) => {
      S.selected = p === 'none' ? null : dec(p);
      $$('.wb-icon, .wb-list-row').forEach((el) => el.classList.toggle('selected', S.selected !== null && el.dataset.path === S.selected));
      if (S.selected && S.fs.byPath[S.selected]) setStatus(`Selected ${S.fs.byPath[S.selected].amigaPath}`);
    },
    'toggle:': (el, cls) => el.classList.toggle(cls),
    'menu:': (el, name) => $$('.wb-menu', el).forEach((m) => m.classList.toggle('open', name !== 'none' && m.dataset.menu === name && !m.classList.contains('open'))),
    'open:': (_el, p) => openNode(S.fs.byPath[dec(p)]),
    'open-selected:': () => (S.selected ? openNode(S.fs.byPath[S.selected]) : ''),
    'info:': (_el, p) => infoWin(S.fs.byPath[dec(p)]),
    'info-selected:': () => (S.selected ? infoWin(S.fs.byPath[S.selected]) : ''),
    'open-parent:': () => { const n = S.fs.byPath[$('.wb-window.active')?.dataset.path]; return n?.parentPath ? openNode(S.fs.byPath[n.parentPath]) : ''; },
    'close:': (_el, id) => $(`#${id}`)?.remove(),
    'close-active:': () => $('.wb-window.active')?.remove(),
    'clear:': (el) => { el.innerHTML = ''; },
    'zoom:': (_el, id) => { const w = $(`#${id}`); if (w) { w.classList.toggle('zoomed'); focusWin(w); } },
    'depth:': (el, id) => {
      const w = $(`#${id}`), ws = $$('.wb-window', el);
      if (!w || ws.length < 2) return;
      const top = ws.reduce((a, b) => (+a.style.zIndex > +b.style.zIndex ? a : b));
      if (w === top) { w.style.zIndex = String(Math.max(1, Math.min(...ws.map((x) => +x.style.zIndex || 10)) - 1)); focusWin(ws.filter((x) => x !== w).reduce((a, b) => (+a.style.zIndex > +b.style.zIndex ? a : b))); }
      else focusWin(w);
    },
    'cycle:': (el) => { const ws = $$('.wb-window', el); if (ws.length > 1) focusWin(ws.reduce((a, b) => (+a.style.zIndex < +b.style.zIndex ? a : b))); },
    'view:': (_el, mode) => { const a = $('.wb-window.active'); if (a?.dataset.path) talkDOM.send(`windows win-view: ${a.id} mode: ${mode}`); },
    'win-view:mode:': (_el, id, mode) => {
      const w = $(`#${id}`), n = w && S.fs.byPath[w.dataset.path];
      if (w && n && n.kind !== 'file') { w.dataset.view = mode; $('.wb-win-body', w).innerHTML = renderDrawer(n, mode); }
    },
    'refresh:': (_el, scope) => (scope === 'all' ? $$('.wb-window') : [$('.wb-window.active')].filter(Boolean)).forEach((w) => {
      if ($('.wb-doc-edit', w)) return;
      if (w.dataset.dirurl) {
        talkDOM.send(`body-${w.id} get: ${w.dataset.dirurl} | body-${w.id} mount-dir: ${enc(w.dataset.path)} | body-${w.id} apply: inner`);
      } else if (w.dataset.fileurl) {
        talkDOM.send(`live-${w.id} get: ${w.dataset.fileurl} apply: text`);
      } else {
        const n = S.fs.byPath[w.dataset.path], b = $('.wb-win-body', w);
        if (n && b) b.innerHTML = n.kind === 'file' ? `<pre class="wb-doc-view">${esc(n.content || '(Empty file)')}</pre>` : renderDrawer(n, w.dataset.view || 'icon');
      }
    }),
    'fs-mkdir:': (_el, target) => {
      const dir = targetDirRealpath(target);
      if (!dir) { alert('Open or select a drawer first.'); return; }
      const name = prompt('New Drawer name:');
      if (name) talkDOM.send(`status post: /api/fs/op?op=mkdir&path=${enc(dir)}&name=${enc(name)} apply: text`);
    },
    'fs-touch:': (_el, target) => {
      const dir = targetDirRealpath(target);
      if (!dir) { alert('Open or select a drawer first.'); return; }
      const name = prompt('New File name:');
      if (name) talkDOM.send(`status post: /api/fs/op?op=touch&path=${enc(dir)}&name=${enc(name)} apply: text`);
    },
    'fs-copy:': () => {
      const rp = S.fs.byPath[S.selected]?.meta.realpath;
      if (rp) talkDOM.send(`status post: /api/fs/op?op=copy&path=${enc(rp)} apply: text`);
    },
    'fs-rename:': () => {
      const n = S.fs.byPath[S.selected];
      if (!n?.meta.realpath) return;
      const name = prompt(`Rename "${n.name}" to:`, n.name);
      if (name && name !== n.name) talkDOM.send(`status post: /api/fs/op?op=rename&path=${enc(n.meta.realpath)}&name=${enc(name)} apply: text`);
    },
    'fs-delete:': () => {
      const n = S.fs.byPath[S.selected];
      if (!n?.meta.realpath) return;
      S.selected = null;
      talkDOM.send(`status post: /api/fs/op?op=delete&path=${enc(n.meta.realpath)} apply: text`);
    },
    'edit-file:': (_el, id) => {
      const w = $(`#${id}`), pre = w && $('.wb-doc-view', w);
      if (!pre) return;
      const ta = document.createElement('textarea');
      ta.className = 'wb-doc-edit';
      ta.value = pre.textContent;
      pre.replaceWith(ta);
      ta.focus();
    },
    'save-file:': async (_el, id) => {
      const w = $(`#${id}`), ta = w && $('.wb-doc-edit', w);
      if (!w?.dataset.realpath || !ta) return;
      const text = ta.value;
      const res = await fetch(`/api/fs/op?op=write&path=${enc(w.dataset.realpath)}`, { method: 'POST', body: text });
      if (!res.ok) { alert(await res.text()); return; }
      setStatus(await res.text());
      const pre = document.createElement('pre');
      pre.className = 'wb-doc-view';
      pre.setAttribute('receiver', `live-${id}`);
      pre.textContent = text;
      ta.replaceWith(pre);
      const trig = res.headers.get('X-TalkDOM-Trigger');
      if (trig) talkDOM.send(trig);
    },
    'last-msg:': () => winHtml({
      key: 'req:lastmsg', title: 'Last Message', w: 420, h: 175,
      body: `<div class="wb-requester"><div class="wb-req-panel">${esc($('[receiver="status"]')?.textContent || 'No recent messages.')}</div><div class="wb-req-actions"><button type="button" class="wb-btn" sender="windows close: w${S.seq + 1}">OK</button></div></div>`
    }),
    'cleanup:': () => $$('.wb-window').forEach((w, i) => { w.classList.remove('zoomed'); w.style.left = `${120 + (i % 6) * 28}px`; w.style.top = `${24 + (i % 6) * 28}px`; }),
    'about:': () => winHtml({ key: 'req:about', title: 'About Webbench', w: 450, h: 230, body: tpl('tpl-about', { KS: esc(S.fs.meta.kickstart || '40.68'), WB: esc(S.fs.meta.webbench || '40.42'), ID: `w${S.seq + 1}` }) }),
    'app:': (_el, appId) => openAppWin(appId === 'sysmon' ? 'SysMonitor' : 'GadTools Gallery', `/api/apps/${appId}`),
    'shell:': () => shellWin(),
    'clock:': () => winHtml({ key: 'app:clock', title: 'Clock', w: 280, h: 240, body: $('#tpl-clock').innerHTML }),
    'raw-win:': (_el, content, title) => winHtml({ key: `raw:${title}`, title: `MultiView: ${title} (Live)`, w: 600, h: 380, subbar: `<span class="wb-subbar-info">Live source fetched via talkDOM get: ./${esc(title)}</span>`, body: `<pre class="wb-doc-view">${esc(content)}</pre>` })
  });

  /* 4. Minimal Event Bridges (dblsender, Host Shell Enter/History, Window Drag/Resize, Clock) */
  document.addEventListener('dblclick', (e) => { const el = e.target.closest('[dblsender]'); if (el) talkDOM.send(el.getAttribute('dblsender')); });
  document.addEventListener('keydown', (e) => {
    if (e.target.matches('[data-shell]')) {
      const id = e.target.dataset.shell, h = S.hist[id];
      if (e.key === 'Enter') {
        const v = e.target.value;
        e.target.value = '';
        if (v.trim() && h) { h.list.push(v); h.idx = h.list.length; }
        if (v.trim() === 'clear') { const l = $(`[receiver="shell-log-${id}"]`); if (l) l.innerHTML = ''; return; }
        talkDOM.send(`shell-log-${id} post: /api/shell?id=${id}&cmd=${enc(v)} apply: append`).then(() => {
          const l = $(`[receiver="shell-log-${id}"]`); if (l) l.scrollTop = l.scrollHeight;
        });
      } else if ((e.key === 'ArrowUp' || e.key === 'ArrowDown') && h?.list.length) {
        e.preventDefault();
        h.idx = Math.max(0, Math.min(h.list.length, h.idx + (e.key === 'ArrowUp' ? -1 : 1)));
        e.target.value = h.list[h.idx] || '';
      }
    } else if (e.key === 'Escape') talkDOM.send('menubar menu: none');
  });

  let drag = null;
  document.addEventListener('mousedown', (e) => {
    if (!e.target.closest('.wb-menubar') && $('.wb-menu.open')) talkDOM.send('menubar menu: none');
    const win = e.target.closest('.wb-window');
    if (win) focusWin(win);
    const h = e.target.closest('[data-drag], [data-resize]');
    const el = h && $(`#${h.dataset.drag || h.dataset.resize}`);
    if (el && !el.classList.contains('zoomed')) drag = { el, move: Boolean(h.dataset.drag), x: e.clientX, y: e.clientY, l: el.offsetLeft, t: el.offsetTop, w: el.offsetWidth, h: el.offsetHeight };
  });
  document.addEventListener('mousemove', (e) => {
    if (!drag) return;
    if (drag.move) { drag.el.style.left = `${Math.max(0, drag.l + e.clientX - drag.x)}px`; drag.el.style.top = `${Math.max(0, drag.t + e.clientY - drag.y)}px`; }
    else { drag.el.style.width = `${Math.max(280, drag.w + e.clientX - drag.x)}px`; drag.el.style.height = `${Math.max(160, drag.h + e.clientY - drag.y)}px`; }
  });
  document.addEventListener('mouseup', () => { drag = null; });

  const tickClocks = () => {
    const now = new Date(), s = now.getSeconds(), m = now.getMinutes(), h = now.getHours();
    $$('[data-clock-root]').forEach((el) => {
      $('.clk-s', el)?.setAttribute('transform', `rotate(${s * 6} 50 50)`);
      $('.clk-m', el)?.setAttribute('transform', `rotate(${m * 6 + s * 0.1} 50 50)`);
      $('.clk-h', el)?.setAttribute('transform', `rotate(${(h % 12) * 30 + m * 0.5} 50 50)`);
      const d = $('[data-clock-digital]', el); if (d) d.textContent = now.toTimeString().slice(0, 8);
    });
  };
  setInterval(tickClocks, 1000);
  document.addEventListener('talkdom:done', tickClocks);

  document.addEventListener('talkdom:error', (e) => {
    const msg = e.detail?.error?.message || String(e.detail?.error || 'Operation aborted');
    if (msg.toLowerCase().includes('cancel')) return;
    setStatus(`Webbench Request - ${msg}`);
  });

  /* 5. Boot Webbench 3.1 via talkDOM */
  talkDOM.send('desktop get: ./filesystem.md | desktop mount: root | desktop apply: inner; membar get: /api/mem apply: text');
})();
