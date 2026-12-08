/* WBOpus — Amiga Directory Opus 4 Dual-Pane File Manager Controller */
(() => {
  'use strict';

  const instances = new Map();
  const $ = (q, r = document) => r.querySelector(q);
  const $$ = (q, r = document) => [...r.querySelectorAll(q)];
  const enc = encodeURIComponent;
  const escHTML = (s) => String(s || '').replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');

  const fmtSize = (n) => {
    if (!n || n <= 0) return '0 B';
    if (n < 1024) return `${n} B`;
    if (n < 1048576) return `${(n / 1024).toFixed(1)} K`;
    if (n < 1073741824) return `${(n / 1048576).toFixed(1)} M`;
    return `${(n / 1073741824).toFixed(2)} G`;
  };

  const globToRegExp = (pattern) => {
    const escaped = pattern.replace(/[.+^${}()|[\]\\]/g, '\\$&').replace(/\*/g, '.*').replace(/\?/g, '.');
    return new RegExp('^' + escaped + '$', 'i');
  };

  const initInstance = (root) => {
    const id = root.dataset.wbopus;
    if (!id || instances.has(id)) return;

    const state = {
      active: 'left',
      dotfiles: false,
      panes: {
        left: { path: root.dataset.leftDir || '/', parent: '', entries: [], selected: new Set(), lastIdx: -1, sort: 'name', sizes: {} },
        right: { path: root.dataset.rightDir || '/', parent: '', entries: [], selected: new Set(), lastIdx: -1, sort: 'name', sizes: {} }
      }
    };

    const statusEl = $('[data-opus-status]', root);
    const viewerEl = $('[data-opus-viewer]', root);
    const viewerTitle = $('[data-opus-viewer-title]', root);
    const viewerPre = $('[data-opus-viewer-pre]', root);
    const setStatus = (msg) => { if (statusEl) statusEl.textContent = msg; };
    const otherSide = (s) => (s === 'left' ? 'right' : 'left');
    const srcPane = () => state.panes[state.active];
    const dstPane = () => state.panes[otherSide(state.active)];

    const syncRoles = () => {
      for (const side of ['left', 'right']) {
        const paneEl = $(`[data-opus-pane="${side}"]`, root);
        const roleEl = $(`[data-opus-role="${side}"]`, root);
        const isSrc = state.active === side;
        paneEl?.classList.toggle('is-source', isSrc);
        if (roleEl) roleEl.textContent = isSrc ? 'SRC' : 'DST';
      }
      const dotsBtn = $('[data-opus-cmd="dotfiles"]', root);
      dotsBtn?.classList.toggle('active', state.dotfiles);
    };

    const updatePaneStatus = (side) => {
      const p = state.panes[side];
      const statEl = $(`[data-opus-stat="${side}"]`, root);
      if (!statEl) return;
      let selBytes = 0;
      let selDirs = 0;
      let selFiles = 0;
      for (const e of p.entries) {
        if (!p.selected.has(e.path)) continue;
        if (e.isDir) {
          selDirs++;
          if (typeof p.sizes[e.path] === 'number') selBytes += p.sizes[e.path];
        } else {
          selFiles++;
          selBytes += e.size || 0;
        }
      }
      const totalDirs = p.entries.filter((e) => e.isDir).length;
      const totalFiles = p.entries.length - totalDirs;
      const selCount = selDirs + selFiles;
      statEl.textContent = selCount > 0
        ? `Sel: ${selCount} (${selDirs}d/${selFiles}f, ${fmtSize(selBytes)}) | Total: ${totalDirs}d, ${totalFiles}f`
        : `${totalDirs} dirs, ${totalFiles} files`;
    };

    const renderPane = (side) => {
      const p = state.panes[side];
      const tbody = $(`[data-opus-tbody="${side}"]`, root);
      const pathInp = $(`[data-opus-path="${side}"]`, root);
      const sortBtn = $(`[data-opus-sort="${side}"]`, root);
      if (pathInp) pathInp.value = p.path;
      if (sortBtn) sortBtn.textContent = `Sort: ${p.sort[0].toUpperCase()}${p.sort.slice(1)}`;
      if (!tbody) return;

      if (!p.entries.length) {
        tbody.innerHTML = '<tr><td colspan="4">(Drawer is empty)</td></tr>';
        updatePaneStatus(side);
        return;
      }

      tbody.innerHTML = p.entries.map((e, idx) => {
        const isSel = p.selected.has(e.path);
        const cls = `wb-list-row wb-opus-row${e.isDir ? ' is-dir' : ''}${isSel ? ' selected' : ''}`;
        const label = e.isDir ? `${e.name}/` : e.name;
        let sz = fmtSize(e.size);
        if (e.isDir) {
          sz = typeof p.sizes[e.path] === 'number' ? `[${fmtSize(p.sizes[e.path])}]` : 'Drawer';
        }
        return `<tr class="${cls}" data-side="${side}" data-idx="${idx}" data-path="${escHTML(e.path)}" data-isdir="${e.isDir ? '1' : '0'}">` +
          `<td>${escHTML(label)}</td><td>${escHTML(sz)}</td><td>${escHTML(e.perms)}</td><td>${escHTML(e.modTime)}</td></tr>`;
      }).join('');
      updatePaneStatus(side);
    };

    const loadPane = async (side, targetPath) => {
      const p = state.panes[side];
      const reqPath = targetPath !== undefined ? targetPath : p.path;
      const diskEl = $(`[data-opus-disk="${side}"]`, root);
      const drivesEl = $(`[data-opus-drives="${side}"]`, root);
      try {
        const url = `/api/wbopus/list?path=${enc(reqPath)}&sort=${enc(p.sort)}&dotfiles=${state.dotfiles ? '1' : '0'}`;
        const res = await fetch(url);
        if (!res.ok) {
          setStatus(`Error listing ${reqPath}: ${await res.text()}`);
          return;
        }
        const data = await res.json();
        p.path = data.path;
        p.parent = data.parent || '';
        p.entries = Array.isArray(data.entries) ? data.entries : [];
        p.selected.clear();
        p.lastIdx = -1;
        p.sizes = {};
        if (diskEl) {
          diskEl.textContent = data.totalBytes > 0
            ? `${fmtSize(data.freeBytes)} free / ${fmtSize(data.totalBytes)}`
            : data.path;
        }
        if (drivesEl && Array.isArray(data.drives)) {
          drivesEl.innerHTML = data.drives.map((d) =>
            `<button type="button" class="wb-mini-btn" data-opus-drive="${escHTML(d.mount)}" data-side="${side}">${escHTML(d.name)}</button>`
          ).join('');
        }
        renderPane(side);
      } catch (err) {
        setStatus('List failed: ' + (err?.message || err));
      }
    };

    const runOp = async (op, items, arg = '', reloadBoth = true) => {
      const src = srcPane();
      const dst = dstPane();
      setStatus(`[BUSY] ${op}...`);
      try {
        const res = await fetch('/api/wbopus/op', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ op, srcDir: src.path, dstDir: dst.path, items, arg })
        });
        if (!res.ok) {
          const msg = await res.text();
          setStatus(`Error: ${msg}`);
          await window.wbDialogs.alert(msg);
          return null;
        }
        const data = await res.json();
        setStatus(data.message || `${op} complete`);
        const trig = res.headers.get('X-TalkDOM-Trigger');
        if (trig && window.talkDOM) window.talkDOM.send(trig);
        if (reloadBoth) {
          await Promise.all([loadPane('left'), loadPane('right')]);
        }
        return data;
      } catch (err) {
        const msg = err?.message || String(err);
        setStatus('Operation failed: ' + msg);
        await window.wbDialogs.alert(msg);
        return null;
      }
    };

    const showPreview = (title, text) => {
      if (!viewerEl || !viewerPre) return;
      if (viewerTitle) viewerTitle.textContent = title;
      viewerPre.textContent = text;
      viewerEl.hidden = false;
    };

    const openSelectedOrPath = async (filePath, mode = 'read') => {
      const data = await runOp(mode, [filePath], '', false);
      if (data && typeof data.preview === 'string') {
        showPreview(data.message || filePath, data.preview);
      }
    };

    const handleCommand = async (cmd) => {
      const src = srcPane();
      const dst = dstPane();
      const selItems = [...src.selected];

      switch (cmd) {
        case 'close-viewer':
          if (viewerEl) viewerEl.hidden = true;
          return;
        case 'all':
          src.selected = new Set(src.entries.map((e) => e.path));
          renderPane(state.active);
          return;
        case 'none':
          src.selected.clear();
          renderPane(state.active);
          return;
        case 'toggle': {
          const next = new Set();
          for (const e of src.entries) {
            if (!src.selected.has(e.path)) next.add(e.path);
          }
          src.selected = next;
          renderPane(state.active);
          return;
        }
        case 'pattern': {
          const pat = await window.wbDialogs.prompt('Select matching pattern (e.g. *.go, *.png):', '*');
          if (!pat) return;
          const re = globToRegExp(pat.trim());
          src.selected.clear();
          for (const e of src.entries) {
            if (re.test(e.name)) src.selected.add(e.path);
          }
          renderPane(state.active);
          setStatus(`Pattern "${pat}" matched ${src.selected.size} item(s)`);
          return;
        }
        case 'swap': {
          const lp = state.panes.left.path;
          const rp = state.panes.right.path;
          await Promise.all([loadPane('left', rp), loadPane('right', lp)]);
          setStatus('Swapped left and right panes');
          return;
        }
        case 'sync':
          await loadPane(otherSide(state.active), src.path);
          setStatus(`Synced destination to ${src.path}`);
          return;
        case 'dotfiles':
          state.dotfiles = !state.dotfiles;
          syncRoles();
          await Promise.all([loadPane('left'), loadPane('right')]);
          setStatus(state.dotfiles ? 'Showing hidden dotfiles' : 'Hiding dotfiles');
          return;
        case 'refresh':
          await Promise.all([loadPane('left'), loadPane('right')]);
          setStatus('Refreshed both panes');
          return;
        case 'parent':
          if (src.parent) await loadPane(state.active, src.parent);
          return;
        case 'copy':
          if (!selItems.length) { await window.wbDialogs.alert('Select one or more items in the Source pane first.'); return; }
          await runOp('copy', selItems);
          return;
        case 'copy-as': {
          if (selItems.length !== 1) { await window.wbDialogs.alert('Select exactly one item in Source for Copy As.'); return; }
          const cur = selItems[0].split('/').pop() || '';
          const name = await window.wbDialogs.prompt(`Copy "${cur}" into ${dst.path} as:`, cur);
          if (name) await runOp('copy-as', selItems, name);
          return;
        }
        case 'move':
          if (!selItems.length) { await window.wbDialogs.alert('Select one or more items in the Source pane first.'); return; }
          await runOp('move', selItems);
          return;
        case 'rename': {
          if (selItems.length !== 1) { await window.wbDialogs.alert('Select exactly one item to rename.'); return; }
          const cur = selItems[0].split('/').pop() || '';
          const name = await window.wbDialogs.prompt(`Rename "${cur}" to:`, cur);
          if (name && name !== cur) await runOp('rename', selItems, name);
          return;
        }
        case 'mkdir': {
          const name = await window.wbDialogs.prompt(`New drawer name in ${src.path}:`);
          if (name) await runOp('mkdir', [], name);
          return;
        }
        case 'touch': {
          const name = await window.wbDialogs.prompt(`New file name in ${src.path}:`);
          if (name) await runOp('touch', [], name);
          return;
        }
        case 'delete': {
          if (!selItems.length) { await window.wbDialogs.alert('Select one or more items to delete.'); return; }
          const label = selItems.length === 1 ? selItems[0].split('/').pop() : `${selItems.length} selected items`;
          if (!(await window.wbDialogs.confirm(`Permanently delete ${label}?`))) return;
          await runOp('delete', selItems);
          return;
        }
        case 'read':
        case 'hexread':
          if (selItems.length !== 1) { await window.wbDialogs.alert(`Select one file for ${cmd === 'hexread' ? 'HexRead' : 'Read'}.`); return; }
          await openSelectedOrPath(selItems[0], cmd);
          return;
        case 'getsizes': {
          const targets = selItems.length ? selItems : src.entries.filter((e) => e.isDir).map((e) => e.path);
          if (!targets.length) { setStatus('No directories to measure'); return; }
          const data = await runOp('getsizes', targets, '', false);
          if (data && data.sizes) {
            Object.assign(src.sizes, data.sizes);
            renderPane(state.active);
          }
          return;
        }
        case 'chmod': {
          if (!selItems.length) { await window.wbDialogs.alert('Select one or more items for Protect (chmod).'); return; }
          const first = src.entries.find((e) => e.path === selItems[0]);
          const mode = await window.wbDialogs.prompt('Octal permissions (e.g. 0755 or 0644):', first?.mode || '0644');
          if (mode) await runOp('chmod', selItems, mode);
          return;
        }
        case 'archive': {
          if (!selItems.length) { await window.wbDialogs.alert('Select one or more items to archive.'); return; }
          const defName = (selItems[0].split('/').pop() || 'archive') + '.zip';
          const name = await window.wbDialogs.prompt(`Archive filename in ${dst.path} (.zip or .tar.gz):`, defName);
          if (name) await runOp('archive', selItems, name);
          return;
        }
        case 'download': {
          const files = src.entries.filter((e) => src.selected.has(e.path) && !e.isDir);
          if (!files.length) { await window.wbDialogs.alert('Select one or more files (not drawers) to download.'); return; }
          for (const f of files) {
            const a = Object.assign(document.createElement('a'), {
              href: `/api/file/download?path=${enc(f.path)}`,
              download: f.name,
              style: 'display:none'
            });
            document.body.appendChild(a);
            a.click();
            a.remove();
          }
          setStatus(`Downloading ${files.length} file(s)...`);
          return;
        }
        case 'upload': {
          const picker = Object.assign(document.createElement('input'), { type: 'file', multiple: true, style: 'display:none' });
          document.body.appendChild(picker);
          picker.addEventListener('change', async () => {
            const files = [...(picker.files || [])];
            picker.remove();
            if (!files.length) return;
            let count = 0;
            for (const f of files) {
              setStatus(`[BUSY] Uploading ${f.name} into ${src.path}...`);
              const res = await fetch(`/api/file/upload?dir=${enc(src.path)}&name=${enc(f.name)}`, {
                method: 'POST',
                headers: { 'Content-Type': 'application/octet-stream' },
                body: f
              });
              if (!res.ok) {
                await window.wbDialogs.alert(`Upload of "${f.name}" failed: ${await res.text()}`);
                break;
              }
              count++;
            }
            if (count > 0) {
              await Promise.all([loadPane('left'), loadPane('right')]);
              setStatus(`Uploaded ${count} file(s) to ${src.path}`);
            }
          }, { once: true });
          picker.addEventListener('cancel', () => picker.remove(), { once: true });
          picker.click();
          return;
        }
        case 'shell':
          if (window.talkDOM) window.talkDOM.send(`windows get: /api/win?kind=shell&dir=${enc(src.path)} apply: append`);
          return;
      }
    };

    root.addEventListener('click', async (e) => {
      const paneEl = e.target.closest('[data-opus-pane]');
      if (paneEl && paneEl.dataset.opusPane !== state.active) {
        state.active = paneEl.dataset.opusPane;
        syncRoles();
      }

      const sortBtn = e.target.closest('[data-opus-sort]');
      if (sortBtn) {
        const side = sortBtn.dataset.opusSort;
        const order = ['name', 'size', 'date'];
        const p = state.panes[side];
        p.sort = order[(order.indexOf(p.sort) + 1) % order.length];
        await loadPane(side);
        return;
      }

      const navBtn = e.target.closest('[data-opus-nav]');
      if (navBtn) {
        const side = navBtn.dataset.side;
        const p = state.panes[side];
        switch (navBtn.dataset.opusNav) {
          case 'parent':
            if (p.parent) await loadPane(side, p.parent);
            break;
          case 'home':
            await loadPane(side, root.dataset.leftDir || '');
            break;
          case 'root':
            await loadPane(side, '/');
            break;
          case 'go': {
            const inp = $(`[data-opus-path="${side}"]`, root);
            if (inp?.value.trim()) await loadPane(side, inp.value.trim());
            break;
          }
        }
        return;
      }

      const drvBtn = e.target.closest('[data-opus-drive]');
      if (drvBtn) {
        await loadPane(drvBtn.dataset.side, drvBtn.dataset.opusDrive);
        return;
      }

      const cmdBtn = e.target.closest('[data-opus-cmd]');
      if (cmdBtn) {
        await handleCommand(cmdBtn.dataset.opusCmd);
        return;
      }

      const row = e.target.closest('.wb-opus-row');
      if (row) {
        const side = row.dataset.side;
        const idx = parseInt(row.dataset.idx, 10);
        const p = state.panes[side];
        const path = row.dataset.path;
        if (e.shiftKey && p.lastIdx >= 0 && !Number.isNaN(idx)) {
          const lo = Math.min(p.lastIdx, idx);
          const hi = Math.max(p.lastIdx, idx);
          for (let i = lo; i <= hi; i++) {
            if (p.entries[i]) p.selected.add(p.entries[i].path);
          }
        } else {
          // Classic DOpus 4 toggle-select per click
          if (p.selected.has(path)) p.selected.delete(path);
          else p.selected.add(path);
        }
        p.lastIdx = idx;
        renderPane(side);
      }
    });

    root.addEventListener('dblclick', async (e) => {
      const row = e.target.closest('.wb-opus-row');
      if (!row) return;
      const side = row.dataset.side;
      const path = row.dataset.path;
      state.active = side;
      syncRoles();
      if (row.dataset.isdir === '1') {
        await loadPane(side, path);
      } else {
        await openSelectedOrPath(path, 'read');
      }
    });

    root.addEventListener('keydown', async (e) => {
      if (e.target.matches('[data-opus-path]')) {
        if (e.key === 'Enter') {
          e.preventDefault();
          const side = e.target.dataset.opusPath;
          if (e.target.value.trim()) await loadPane(side, e.target.value.trim());
        }
        return;
      }
      if (e.target.matches('input, textarea, select')) return;
      switch (e.key) {
        case 'Tab':
          e.preventDefault();
          state.active = otherSide(state.active);
          syncRoles();
          break;
        case 'Backspace':
          e.preventDefault();
          await handleCommand('parent');
          break;
        case 'F5':
          e.preventDefault();
          await handleCommand('copy');
          break;
        case 'F6':
          e.preventDefault();
          await handleCommand('move');
          break;
        case 'F7':
          e.preventDefault();
          await handleCommand('mkdir');
          break;
        case 'F8':
          e.preventDefault();
          await handleCommand('delete');
          break;
        case 'Escape':
          if (viewerEl && !viewerEl.hidden) {
            e.preventDefault();
            viewerEl.hidden = true;
          }
          break;
      }
    });

    instances.set(id, { root, state });
    syncRoles();
    loadPane('left');
    loadPane('right');
  };

  const syncWBOpus = () => {
    for (const [id] of instances) {
      if (!document.getElementById(`wbopus-${id}`)) instances.delete(id);
    }
    $$('[data-wbopus]').forEach(initInstance);
  };

  document.addEventListener('talkdom:done', syncWBOpus);
  new MutationObserver(syncWBOpus).observe(document.body, { childList: true, subtree: true });
})();
