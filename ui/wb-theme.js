/* Webbench 3.1 — Prefs engine & pre-paint theme/palette/pattern/font/pointer bootstrap */
(() => {
  'use strict';

  const KEY = 'wb-prefs-v1';
  const DEFAULTS = {
    palette: 'classic',
    desktopPattern: 'solid',
    windowPattern: 'solid',
    backdrop: false,
    fontFamily: 'topaz-plus',
    fontSize: 16,
    pointerStyle: 'amiga31',
    pointerSize: 24,
    hideMembar: false,
    hideStripes: false,
    iconSpacing: 'normal',
    clock24h: true,
    clockSeconds: true,
    clockDate: false,
    displayBeep: true,
    audioBeep: true,
    beepPitch: 440,
    beepVolume: 35
  };

  const FONT_MAP = {
    'topaz-plus': "'TopazPlus A1200', 'Topaz A1200', monospace",
    'topaz': "'Topaz A1200', 'TopazPlus A1200', monospace",
    'mono': "ui-monospace, 'SFMono-Regular', Menlo, Consolas, monospace"
  };

  const POINTER_PALETTES = {
    amiga31:  { hi: '%23ffccaa', body: '%23ee4444', sh: '%23000000' },
    wb13:     { hi: '%23ffffff', body: '%23ff8800', sh: '%23000020' },
    contrast: { hi: '%23ffffff', body: '%23ffffff', sh: '%23000000' },
    ember:    { hi: '%23fff1de', body: '%23d0582f', sh: '%230b0807' }
  };

  function makeCursorURI(kind, sz, pal) {
    const p = POINTER_PALETTES[pal] || POINTER_PALETTES.amiga31;
    const s = Math.max(16, Math.min(32, parseInt(sz, 10) || 24));
    const half = Math.round(s / 2);
    if (kind === 'text') {
      return `url("data:image/svg+xml,<svg xmlns='http://www.w3.org/2000/svg' width='${s}' height='${s}' viewBox='0 0 16 16' shape-rendering='crispEdges'><path fill='${p.hi}' d='M3 1h9v1H3zM3 2h1v1H3zM6 3h1v9H6zM3 12h9v1H3zM3 13h1v1H3z'/><path fill='${p.body}' d='M4 2h7v1H4zM7 3h1v10H7zM4 13h7v1H4z'/><path fill='${p.sh}' d='M11 2h1v1h-1zM4 3h2v1H4zM8 3h3v1H8zM8 4h1v8H8zM11 13h1v1h-1zM4 14h8v1H4z'/></svg>") ${half} ${half}`;
    }
    if (kind === 'resize') {
      return `url("data:image/svg+xml,<svg xmlns='http://www.w3.org/2000/svg' width='${s}' height='${s}' viewBox='0 0 16 16' shape-rendering='crispEdges'><path fill='${p.hi}' d='M1 1h6v1H1zM1 2h1v5H1zM5 4h1v1H5zM6 5h1v1H6zM7 6h1v1H7zM8 7h1v1H8zM9 8h1v1H9zM10 9h1v1h-1zM13 9h1v1h-1zM12 10h1v1h-1zM9 12h3v1H9zM9 13h1v1H9z'/><path fill='${p.body}' d='M2 2h4v1H2zM2 3h2v1H2zM2 4h3v1H2zM2 5h1v1H2zM5 5h1v1H5zM6 6h1v1H6zM7 7h1v1H7zM8 8h1v1H8zM9 9h1v1H9zM10 10h1v1h-1zM13 10h1v1h-1zM11 11h3v1h-3zM12 12h2v1h-2zM10 13h4v1h-4z'/><path fill='${p.sh}' d='M6 2h1v1H6zM4 3h2v1H4zM6 4h1v1H6zM3 5h1v1H3zM7 5h1v1H7zM2 6h1v1H2zM8 6h1v1H8zM9 7h1v1H9zM10 8h1v1h-1zM11 9h1v1h-1zM14 9h1v6h-1zM10 14h4v1h-4z'/></svg>") ${half} ${half}`;
    }
    return `url("data:image/svg+xml,<svg xmlns='http://www.w3.org/2000/svg' width='${s}' height='${s}' viewBox='0 0 16 16' shape-rendering='crispEdges'><path fill='${p.hi}' d='M0 0h2v1H0zM0 1h2v1H0zM3 1h1v1H3zM0 2h2v1H0zM5 2h1v1H5zM1 3h1v1H1zM7 3h1v1H7zM1 4h1v1H1zM9 4h1v1H9zM1 5h2v1H1zM10 5h1v1h-1zM2 6h1v1H2zM2 7h1v1H2zM2 8h2v1H2zM3 9h1v1H3zM6 9h1v1H6zM3 10h1v1H3zM7 10h1v1H7zM8 11h1v1H8zM9 12h1v1H9z'/><path fill='${p.body}' d='M2 1h1v1H2zM2 2h3v1H2zM2 3h5v1H2zM2 4h7v1H2zM3 5h7v1H3zM3 6h8v1H3zM3 7h5v1H3zM4 8h4v1H4zM4 9h1v1H4zM7 9h2v1H7zM8 10h2v1H8zM9 11h2v1H9zM10 12h2v1h-2zM10 13h2v1h-2z'/><path fill='${p.sh}' d='M11 6h1v1h-1zM8 7h4v1H8zM8 8h1v1H8zM5 9h1v1H5zM9 9h1v1H9zM4 10h1v1H4zM10 10h1v1h-1zM7 11h1v1H7zM11 11h1v1h-1zM8 12h1v1H8zM12 12h1v1h-1zM9 13h1v1H9zM12 13h1v1h-1zM10 14h3v1h-3z'/></svg>") 0 0`;
  }

  let current = { ...DEFAULTS };

  function load() {
    const merged = { ...DEFAULTS };
    try {
      const raw = localStorage.getItem(KEY);
      if (raw) {
        Object.assign(merged, JSON.parse(raw));
      } else if (localStorage.getItem('wb-theme') === 'dark') {
        merged.palette = 'dark';
      }
    } catch (_) { /* storage unavailable */ }
    return merged;
  }

  function apply(patch, persist = false) {
    current = { ...current, ...(patch || {}) };
    const root = document.documentElement;

    if (!current.palette || current.palette === 'classic') delete root.dataset.theme;
    else root.dataset.theme = current.palette;

    if (!current.desktopPattern || current.desktopPattern === 'solid') delete root.dataset.desktopPattern;
    else root.dataset.desktopPattern = current.desktopPattern;

    if (!current.windowPattern || current.windowPattern === 'solid') delete root.dataset.winPattern;
    else root.dataset.winPattern = current.windowPattern;

    root.style.setProperty('--wb-font', FONT_MAP[current.fontFamily] || FONT_MAP['topaz-plus']);
    const fs = Math.max(12, Math.min(22, parseInt(current.fontSize, 10) || 16));
    root.style.setProperty('--wb-font-size', fs + 'px');

    root.style.setProperty('--wb-arrow-cursor', makeCursorURI('arrow', current.pointerSize, current.pointerStyle));
    root.style.setProperty('--wb-text-cursor', makeCursorURI('text', current.pointerSize, current.pointerStyle));
    root.style.setProperty('--wb-nwse-resize-cursor', makeCursorURI('resize', current.pointerSize, current.pointerStyle));

    if (current.hideMembar) root.dataset.hideMembar = 'true'; else delete root.dataset.hideMembar;
    if (current.hideStripes) root.dataset.hideStripes = 'true'; else delete root.dataset.hideStripes;
    if (current.iconSpacing && current.iconSpacing !== 'normal') root.dataset.iconSpacing = current.iconSpacing;
    else delete root.dataset.iconSpacing;

    const desk = document.querySelector('.wb-desktop');
    if (desk) desk.classList.toggle('backdrop', Boolean(current.backdrop));

    document.querySelectorAll('[data-theme-toggle]').forEach((b) => {
      b.setAttribute('aria-checked', String(current.palette === 'dark'));
    });

    if (persist) {
      try {
        localStorage.setItem(KEY, JSON.stringify(current));
        localStorage.setItem('wb-theme', current.palette === 'dark' ? 'dark' : 'light');
      } catch (_) { /* ignore */ }
    }
    return current;
  }

  function reset(persist = true) {
    return apply({ ...DEFAULTS }, persist);
  }

  function beep(override) {
    const cfg = { ...current, ...(override || {}) };
    if (cfg.displayBeep) {
      const root = document.documentElement;
      root.classList.add('wb-display-beep');
      setTimeout(() => root.classList.remove('wb-display-beep'), 180);
    }
    if (cfg.audioBeep) {
      try {
        const AC = window.AudioContext || window.webkitAudioContext;
        if (!AC) return;
        const ac = new AC();
        const osc = ac.createOscillator();
        const gain = ac.createGain();
        osc.type = 'square';
        osc.frequency.value = Math.max(150, Math.min(2000, parseInt(cfg.beepPitch, 10) || 440));
        gain.gain.value = Math.max(0, Math.min(1, (parseInt(cfg.beepVolume, 10) || 35) / 100)) * 0.25;
        osc.connect(gain);
        gain.connect(ac.destination);
        osc.start();
        setTimeout(() => { osc.stop(); ac.close(); }, 140);
      } catch (_) { /* audio blocked */ }
    }
  }

  window.wbPrefs = {
    defaults: () => ({ ...DEFAULTS }),
    get: () => ({ ...current }),
    load,
    apply,
    reset,
    beep
  };

  apply(load(), false);
  document.addEventListener('DOMContentLoaded', () => apply(current, false));
})();
