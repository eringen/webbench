/* Webbench 3.1 — apply saved colour scheme before first paint (no flash) */
(() => {
  try {
    if (localStorage.getItem('wb-theme') === 'dark') document.documentElement.dataset.theme = 'dark';
  } catch (_) { /* storage unavailable: keep classic palette */ }
})();
