/* WBCode — Statically Linked Browser IDE for Webbench 3.1 (Host FS + Local Fish) */
(() => {
  'use strict';

  const enc = encodeURIComponent;
  const $ = (q, r = document) => r.querySelector(q);
  const $$ = (q, r = document) => [...r.querySelectorAll(q)];
  const instances = new WeakSet();

  const LANG_MAP = {
    go: 'Go', nix: 'Nix', js: 'JavaScript', mjs: 'JavaScript', ts: 'TypeScript',
    tsx: 'TypeScript', jsx: 'JavaScript', html: 'HTML', htm: 'HTML', css: 'CSS',
    json: 'JSON', md: 'Markdown', fish: 'Fish', sh: 'Shell', bash: 'Shell',
    py: 'Python', rs: 'Rust', c: 'C', h: 'C', cpp: 'C++', yaml: 'YAML', yml: 'YAML',
    toml: 'TOML', mk: 'Makefile'
  };

  const TOKEN_RE = /(\/\/[^\n]*|\/\*[\s\S]*?\*\/|#[^\n]*)|("(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])*'|`(?:\\.|[^`\\])*`)|\b(package|import|func|return|if|else|for|range|switch|case|default|type|struct|interface|var|const|defer|go|chan|select|map|nil|true|false|let|in|with|inherit|rec|function|class|async|await|try|catch|finally|throw|new|export|from|def|elif|pass|fn|pub|mut|impl|match|use|end|set|begin|while|break|continue)\b|\b(\d+(?:\.\d+)?)\b/g;

  const escHTML = (s) => String(s || '').replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;').replace(/'/g, '&#39;');

  const detectLang = (path) => {
    const base = (path || '').split('/').pop() || '';
    if (base === 'Makefile' || base === 'Dockerfile') return base;
    const ext = base.includes('.') ? base.split('.').pop().toLowerCase() : '';
    return LANG_MAP[ext] || 'Plain Text';
  };

  const highlightCode = (text, lang) => {
    if (!text) return '';
    if (lang === 'Plain Text') return escHTML(text) + '\n';
    let out = '';
    let last = 0;
    TOKEN_RE.lastIndex = 0;
    for (let m; (m = TOKEN_RE.exec(text)) !== null; ) {
      if (m.index > last) out += escHTML(text.slice(last, m.index));
      const raw = escHTML(m[0]);
      if (m[1]) out += `<span class="wb-term-dim">${raw}</span>`;
      else if (m[2]) out += `<span class="wb-term-green">${raw}</span>`;
      else if (m[3]) out += `<span class="wb-term-blue">${raw}</span>`;
      else if (m[4]) out += `<span class="wb-term-magenta">${raw}</span>`;
      else out += raw;
      last = TOKEN_RE.lastIndex;
    }
    if (last < text.length) out += escHTML(text.slice(last));
    return out + '\n';
  };

  function initWBCode(root) {
    if (instances.has(root)) return;
    instances.add(root);

    const id = root.dataset.wbcode;
    const wsPathEl = $('[data-wbc-wspath]', root);
    const treeEl = $('[data-wbc-tree]', root);
    const tabsEl = $('[data-wbc-tabs]', root);
    const editorWrap = $('[data-wbc-editor-wrap]', root);
    const gutterEl = $('[data-wbc-gutter]', root);
    const hlEl = $('[data-wbc-highlight]', root);
    const ta = $('[data-wbc-textarea]', root);
    const settingsPane = $('[data-wbc-settings]', root);
    const termPane = $('[data-wbc-term-pane]', root);
    const statusEl = $('[data-wbc-status]', root);
    const cursorEl = $('[data-wbc-cursor]', root);
    const langEl = $('[data-wbc-lang]', root);
    const searchIn = $('[data-wbc-search-in]', root);
    const searchOut = $('[data-wbc-search-out]', root);

    let workspace = root.dataset.workspace || '/';
    let settings = { tabSize: 2, insertSpaces: true, wordWrap: false, lineNumbers: true, autoSave: false, showHidden: false, shell: 'fish (project-local)' };
    const expanded = new Set([workspace]);
    const dirCache = new Map();
    const tabs = []; // { path, name, content, savedContent, cursor, scroll }
    let activePath = null;
    let showingSettings = false;
    let autoSaveTimer = null;
    let persistTimer = null;
    let activeSideTab = 'explorer';
    let restoring = false;

    const setStatus = (msg) => { if (statusEl) statusEl.textContent = msg; };
    const activeTab = () => tabs.find((t) => t.path === activePath) || null;

    const sendStateNow = () => {
      if (restoring) return;
      const cur = activeTab();
      if (cur) { cur.cursor = ta.selectionStart || 0; cur.scroll = ta.scrollTop || 0; }
      const drafts = {}, cursor = {}, scroll = {};
      for (const t of tabs) {
        if (t.content !== t.savedContent) drafts[t.path] = t.content;
        if (t.cursor) cursor[t.path] = t.cursor;
        if (t.scroll) scroll[t.path] = t.scroll;
      }
      fetch('/api/wbcode/state', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({
          workspace,
          openFiles: tabs.map((t) => t.path),
          active: activePath || '',
          expanded: [...expanded],
          termOpen: termPane ? !termPane.hidden : true,
          sideTab: activeSideTab,
          searchQuery: searchIn?.value || '',
          drafts,
          cursor,
          scroll
        })
      }).catch(() => {});
    };

    const persistState = (debounced = false) => {
      if (restoring) return;
      clearTimeout(persistTimer);
      if (debounced) persistTimer = setTimeout(sendStateNow, 350);
      else sendStateNow();
    };

    const applyEditorSettings = () => {
      if (gutterEl) gutterEl.hidden = !settings.lineNumbers;
      ta.classList.toggle('wrap', Boolean(settings.wordWrap));
      hlEl.classList.toggle('wrap', Boolean(settings.wordWrap));
      renderEditorView();
    };

    const updateCursorInfo = () => {
      const pos = ta.selectionStart || 0;
      const before = ta.value.slice(0, pos);
      const lines = before.split('\n');
      if (cursorEl) cursorEl.textContent = `Ln ${lines.length}, Col ${lines[lines.length - 1].length + 1}`;
    };

    const renderEditorView = () => {
      const tab = activeTab();
      const lang = tab ? detectLang(tab.path) : 'Plain Text';
      if (langEl) langEl.textContent = lang;
      const lineCount = Math.max(1, ta.value.split('\n').length);
      if (gutterEl) {
        let nums = '';
        for (let i = 1; i <= lineCount; i++) nums += i + (i < lineCount ? '\n' : '');
        gutterEl.textContent = nums;
      }
      if (hlEl) hlEl.innerHTML = highlightCode(ta.value, lang);
      updateCursorInfo();
    };

    const renderTabs = () => {
      tabsEl.replaceChildren();
      for (const t of tabs) {
        const dirty = t.content !== t.savedContent;
        const btn = document.createElement('div');
        btn.className = 'wb-code-tab' + (t.path === activePath && !showingSettings ? ' active' : '');
        btn.dataset.openTab = t.path;
        btn.innerHTML = `<span class="wb-code-tab-name">${escHTML(t.name)}${dirty ? ' *' : ''}</span><button type="button" class="wb-code-tab-x" data-close-tab="${escHTML(t.path)}" title="Close">x</button>`;
        tabsEl.append(btn);
      }
    };

    const showSettingsPane = (show) => {
      showingSettings = show;
      if (editorWrap) editorWrap.hidden = show;
      if (settingsPane) settingsPane.hidden = !show;
      renderTabs();
      if (show) renderSettingsForm();
    };

    const renderSettingsForm = () => {
      settingsPane.innerHTML = `
        <div class="wb-vbox">
          <section class="wb-bevelbox">
            <div class="wb-bevelbox-title">WBCode Isolated Settings (./wbcode/config/settings.json)</div>
            <div class="wb-vbox">
              <div class="wb-field"><span class="wb-field-label">Tab Size</span><div class="wb-string-wrap"><input class="wb-string" type="number" min="1" max="8" data-set="tabSize" value="${settings.tabSize}"></div></div>
              <label class="wb-checkbox-btn ${settings.insertSpaces ? 'checked' : ''}" data-set-chk="insertSpaces"><span class="wb-checkbox-box">${settings.insertSpaces ? 'x' : ''}</span><span>Insert Spaces on Tab</span></label>
              <label class="wb-checkbox-btn ${settings.lineNumbers ? 'checked' : ''}" data-set-chk="lineNumbers"><span class="wb-checkbox-box">${settings.lineNumbers ? 'x' : ''}</span><span>Show Line Numbers</span></label>
              <label class="wb-checkbox-btn ${settings.wordWrap ? 'checked' : ''}" data-set-chk="wordWrap"><span class="wb-checkbox-box">${settings.wordWrap ? 'x' : ''}</span><span>Word Wrap</span></label>
              <label class="wb-checkbox-btn ${settings.autoSave ? 'checked' : ''}" data-set-chk="autoSave"><span class="wb-checkbox-box">${settings.autoSave ? 'x' : ''}</span><span>Auto-Save Changes</span></label>
              <label class="wb-checkbox-btn ${settings.showHidden ? 'checked' : ''}" data-set-chk="showHidden"><span class="wb-checkbox-box">${settings.showHidden ? 'x' : ''}</span><span>Show Hidden Dotfiles in Explorer</span></label>
              <div class="wb-field"><span class="wb-field-label">Integrated Shell</span><div class="wb-readout wb-readout-white">${escHTML(settings.shell)}</div></div>
            </div>
          </section>
          <div class="wb-hbox">
            <button type="button" class="wb-btn" data-wbc-save-settings>Save Settings</button>
            <button type="button" class="wb-btn" data-wbc-close-settings>Back to Editor</button>
          </div>
        </div>`;
    };

    const selectTab = (path, jumpLine) => {
      const prev = activeTab();
      if (prev) { prev.cursor = ta.selectionStart || 0; prev.scroll = ta.scrollTop || 0; }
      const tab = tabs.find((t) => t.path === path);
      if (!tab) return;
      activePath = path;
      showSettingsPane(false);
      ta.value = tab.content;
      ta.disabled = false;
      renderEditorView();
      renderTabs();
      if (jumpLine && jumpLine > 1) {
        const lines = ta.value.split('\n');
        let offset = 0;
        for (let i = 0; i < Math.min(jumpLine - 1, lines.length); i++) offset += lines[i].length + 1;
        ta.focus();
        ta.setSelectionRange(offset, offset);
        ta.scrollTop = Math.max(0, (jumpLine - 4) * 16);
      } else {
        const pos = Math.min(tab.cursor || 0, ta.value.length);
        ta.setSelectionRange(pos, pos);
        ta.scrollTop = tab.scroll || 0;
      }
      syncScroll();
      updateCursorInfo();
      persistState();
    };

    const openFile = async (path, jumpLine) => {
      const existing = tabs.find((t) => t.path === path);
      if (existing) { selectTab(path, jumpLine); return; }
      setStatus('Opening ' + path + '...');
      try {
        const res = await fetch(`/api/wbcode/file?path=${enc(path)}`);
        const text = await res.text();
        if (!res.ok) throw new Error(text);
        const name = path.split('/').pop() || path;
        tabs.push({ path, name, content: text, savedContent: text });
        selectTab(path, jumpLine);
        setStatus('Opened ' + path);
      } catch (err) {
        setStatus('Open failed: ' + err.message);
      }
    };

    const saveActiveFile = async () => {
      const tab = activeTab();
      if (!tab) { setStatus('No open file to save.'); return; }
      try {
        const res = await fetch(`/api/wbcode/file?path=${enc(tab.path)}`, { method: 'POST', body: tab.content });
        const msg = await res.text();
        if (!res.ok) throw new Error(msg);
        tab.savedContent = tab.content;
        renderTabs();
        persistState();
        setStatus(msg);
      } catch (err) {
        setStatus('Save failed: ' + err.message);
      }
    };

    const loadDir = async (dir) => {
      const res = await fetch(`/api/wbcode/tree?path=${enc(dir)}`);
      if (!res.ok) throw new Error(await res.text());
      const data = await res.json();
      dirCache.set(dir, data.entries || []);
    };

    const renderTreeNode = (dir, depth, frag) => {
      const entries = dirCache.get(dir) || [];
      for (const e of entries) {
        const row = document.createElement('button');
        row.type = 'button';
        row.className = 'wb-code-tree-item' + (e.isDir ? ' is-dir' : '') + (e.path === activePath ? ' active' : '');
        row.style.paddingLeft = `${6 + depth * 14}px`;
        row.dataset.treePath = e.path;
        row.dataset.treeDir = e.isDir ? '1' : '0';
        const marker = e.isDir ? (expanded.has(e.path) ? '[-] ' : '[+] ') : '    ';
        row.textContent = marker + e.name;
        frag.append(row);
        if (e.isDir && expanded.has(e.path)) renderTreeNode(e.path, depth + 1, frag);
      }
    };

    const renderTree = () => {
      const frag = document.createDocumentFragment();
      renderTreeNode(workspace, 0, frag);
      treeEl.replaceChildren(frag);
    };

    const refreshWorkspace = async (newDir) => {
      if (newDir) {
        workspace = newDir;
        root.dataset.workspace = workspace;
        expanded.clear();
        expanded.add(workspace);
        dirCache.clear();
        if (wsPathEl) wsPathEl.textContent = workspace;
        // Sync integrated local fish terminal directory
        fetch(`/api/shell/input?id=${enc('wbcode-' + id)}`, { method: 'POST', body: `cd '${workspace.replace(/'/g, "'\\''")}'\r` }).catch(() => {});
        persistState();
      }
      try {
        await loadDir(workspace);
        for (const d of expanded) {
          if (d !== workspace) await loadDir(d).catch(() => {});
        }
        renderTree();
      } catch (err) {
        treeEl.textContent = 'Error: ' + err.message;
      }
    };

    const syncScroll = () => {
      hlEl.scrollTop = ta.scrollTop;
      hlEl.scrollLeft = ta.scrollLeft;
      gutterEl.scrollTop = ta.scrollTop;
    };

    ta.addEventListener('scroll', () => { syncScroll(); persistState(true); });
    ta.addEventListener('input', () => {
      const tab = activeTab();
      if (tab) {
        tab.content = ta.value;
        tab.cursor = ta.selectionStart || 0;
        renderTabs();
        persistState(true);
        if (settings.autoSave) {
          clearTimeout(autoSaveTimer);
          autoSaveTimer = setTimeout(saveActiveFile, 800);
        }
      }
      renderEditorView();
    });
    ta.addEventListener('keyup', () => { updateCursorInfo(); persistState(true); });
    ta.addEventListener('click', () => { updateCursorInfo(); persistState(true); });
    ta.addEventListener('keydown', (e) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 's') {
        e.preventDefault();
        saveActiveFile();
        return;
      }
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'p') {
        e.preventDefault();
        quickOpen();
        return;
      }
      if (e.key === 'Tab') {
        e.preventDefault();
        const ins = settings.insertSpaces ? ' '.repeat(settings.tabSize || 2) : '\t';
        const s = ta.selectionStart, end = ta.selectionEnd;
        ta.value = ta.value.slice(0, s) + ins + ta.value.slice(end);
        ta.setSelectionRange(s + ins.length, s + ins.length);
        ta.dispatchEvent(new Event('input'));
      }
    });

    const quickOpen = async () => {
      const rel = await window.wbDialogs.prompt('Quick Open file (relative to workspace):');
      if (!rel) return;
      const full = rel.startsWith('/') ? rel : workspace.replace(/\/$/, '') + '/' + rel;
      openFile(full);
    };

    const runSearch = async () => {
      const q = searchIn?.value?.trim() || '';
      if (!q) return;
      searchOut.textContent = 'Searching...';
      try {
        const res = await fetch(`/api/wbcode/search?workspace=${enc(workspace)}&q=${enc(q)}`);
        const hits = await res.json();
        searchOut.replaceChildren();
        if (!hits || !hits.length) { searchOut.textContent = 'No matches found.'; return; }
        for (const h of hits) {
          const btn = document.createElement('button');
          btn.type = 'button';
          btn.className = 'wb-code-search-hit';
          btn.dataset.hitPath = h.path;
          btn.dataset.hitLine = String(h.line);
          btn.textContent = `${h.rel}:${h.line}  ${h.text}`;
          searchOut.append(btn);
        }
      } catch (err) {
        searchOut.textContent = 'Search failed: ' + err.message;
      }
    };

    searchIn?.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); runSearch(); } });
    searchIn?.addEventListener('input', () => persistState(true));

    root.addEventListener('click', async (e) => {
      const sideBtn = e.target.closest('[data-wbc-side]');
      if (sideBtn) {
        const key = sideBtn.dataset.wbcSide;
        activeSideTab = key;
        $$('[data-wbc-side]', root).forEach((b) => b.classList.toggle('active', b.dataset.wbcSide === key));
        $$('[data-wbc-side-panel]', root).forEach((p) => p.classList.toggle('active', p.dataset.wbcSidePanel === key));
        if (key === 'search') searchIn?.focus();
        persistState();
        return;
      }
      const treeItem = e.target.closest('[data-tree-path]');
      if (treeItem) {
        const p = treeItem.dataset.treePath;
        if (treeItem.dataset.treeDir === '1') {
          if (expanded.has(p)) expanded.delete(p);
          else { expanded.add(p); await loadDir(p).catch(() => {}); }
          renderTree();
          persistState();
        } else {
          await openFile(p);
          renderTree();
        }
        return;
      }
      const closeTabBtn = e.target.closest('[data-close-tab]');
      if (closeTabBtn) {
        e.stopPropagation();
        const p = closeTabBtn.dataset.closeTab;
        const idx = tabs.findIndex((t) => t.path === p);
        if (idx >= 0) {
          const t = tabs[idx];
          if (t.content !== t.savedContent && !(await window.wbDialogs.confirm(`Discard unsaved changes in ${t.name}?`))) return;
          tabs.splice(idx, 1);
          if (activePath === p) {
            const next = tabs[Math.max(0, idx - 1)];
            if (next) selectTab(next.path);
            else { activePath = null; ta.value = ''; renderEditorView(); renderTabs(); }
          } else renderTabs();
          persistState();
        }
        return;
      }
      const openTabEl = e.target.closest('[data-open-tab]');
      if (openTabEl) { selectTab(openTabEl.dataset.openTab); return; }

      const hitBtn = e.target.closest('[data-hit-path]');
      if (hitBtn) { openFile(hitBtn.dataset.hitPath, Number(hitBtn.dataset.hitLine)); return; }

      const termOp = e.target.closest('[data-wbc-term-op]');
      if (termOp) {
        fetch(`/api/shell/action?id=${enc('wbcode-' + id)}&op=${enc(termOp.dataset.wbcTermOp)}`, { method: 'POST' });
        return;
      }

      const chk = e.target.closest('[data-set-chk]');
      if (chk) {
        const k = chk.dataset.setChk;
        settings[k] = !settings[k];
        renderSettingsForm();
        return;
      }
      if (e.target.closest('[data-wbc-save-settings]')) {
        const ts = $('[data-set="tabSize"]', settingsPane);
        if (ts) settings.tabSize = Math.max(1, Math.min(8, parseInt(ts.value, 10) || 2));
        const res = await fetch('/api/wbcode/settings', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(settings)
        });
        if (res.ok) {
          settings = await res.json();
          applyEditorSettings();
          await refreshWorkspace();
          setStatus('Saved isolated settings to ./wbcode/config/settings.json');
        }
        return;
      }
      if (e.target.closest('[data-wbc-close-settings]')) { showSettingsPane(false); return; }

      const actBtn = e.target.closest('[data-wbc-act]');
      if (!actBtn) return;
      switch (actBtn.dataset.wbcAct) {
        case 'open-folder': {
          const picked = await window.wbDialogs.pickPath('directory', () => true, workspace);
          if (picked) await refreshWorkspace(picked);
          break;
        }
        case 'new-file': {
          const name = await window.wbDialogs.prompt('New file name in ' + workspace + ':');
          if (!name) return;
          const res = await fetch(`/api/fs/op?op=touch&path=${enc(workspace)}&name=${enc(name)}`, { method: 'POST' });
          if (!res.ok) { await window.wbDialogs.alert(await res.text()); return; }
          await refreshWorkspace();
          await openFile(workspace.replace(/\/$/, '') + '/' + name);
          break;
        }
        case 'new-folder': {
          const name = await window.wbDialogs.prompt('New folder name in ' + workspace + ':');
          if (!name) return;
          const res = await fetch(`/api/fs/op?op=mkdir&path=${enc(workspace)}&name=${enc(name)}`, { method: 'POST' });
          if (!res.ok) { await window.wbDialogs.alert(await res.text()); return; }
          await refreshWorkspace();
          break;
        }
        case 'save':
          await saveActiveFile();
          break;
        case 'quick-open':
          await quickOpen();
          break;
        case 'toggle-term':
          if (termPane) { termPane.hidden = !termPane.hidden; persistState(); }
          break;
        case 'settings':
          showSettingsPane(!showingSettings);
          break;
        case 'run-search':
          await runSearch();
          break;
      }
    });

    // Bootstrap isolated settings + restore last saved state from ./wbcode/data/state.json
    (async () => {
      restoring = true;
      try {
        const [sr, str] = await Promise.all([
          fetch('/api/wbcode/settings').catch(() => null),
          fetch('/api/wbcode/state').catch(() => null)
        ]);
        if (sr?.ok) settings = await sr.json();
        applyEditorSettings();
        let savedState = null;
        if (str?.ok) savedState = await str.json();
        if (savedState) {
          if (savedState.workspace) {
            workspace = savedState.workspace;
            root.dataset.workspace = workspace;
            if (wsPathEl) wsPathEl.textContent = workspace;
          }
          expanded.clear();
          expanded.add(workspace);
          if (Array.isArray(savedState.expanded)) {
            for (const d of savedState.expanded) if (d) expanded.add(d);
          }
          if (typeof savedState.termOpen === 'boolean' && termPane) {
            termPane.hidden = !savedState.termOpen;
          }
          if (savedState.sideTab === 'search' || savedState.sideTab === 'explorer') {
            activeSideTab = savedState.sideTab;
            $$('[data-wbc-side]', root).forEach((b) => b.classList.toggle('active', b.dataset.wbcSide === activeSideTab));
            $$('[data-wbc-side-panel]', root).forEach((p) => p.classList.toggle('active', p.dataset.wbcSidePanel === activeSideTab));
          }
          if (searchIn && savedState.searchQuery) searchIn.value = savedState.searchQuery;
        }
        await refreshWorkspace();
        if (savedState && Array.isArray(savedState.openFiles)) {
          for (const f of savedState.openFiles) {
            if (!f) continue;
            await openFile(f);
            const t = tabs.find((x) => x.path === f);
            if (t) {
              if (savedState.drafts && typeof savedState.drafts[f] === 'string') t.content = savedState.drafts[f];
              if (savedState.cursor && typeof savedState.cursor[f] === 'number') t.cursor = savedState.cursor[f];
              if (savedState.scroll && typeof savedState.scroll[f] === 'number') t.scroll = savedState.scroll[f];
            }
          }
          const target = savedState.active && tabs.some((t) => t.path === savedState.active) ? savedState.active : tabs[0]?.path;
          if (target) selectTab(target);
        }
        renderTree();
      } finally {
        restoring = false;
      }
    })();
  }

  const scan = () => $$('[data-wbcode]').forEach(initWBCode);
  document.addEventListener('talkdom:done', scan);
  new MutationObserver(scan).observe(document.body, { childList: true, subtree: true });
  if (document.readyState !== 'loading') scan();
  else document.addEventListener('DOMContentLoaded', scan, { once: true });
})();
