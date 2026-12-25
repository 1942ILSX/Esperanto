// Applies the saved light/dark theme before stylesheets paint to prevent FOWT.
(() => {
  'use strict';
  try {
    const raw = localStorage.getItem('esperanto:theme');
    if (typeof raw !== 'string') return;
    const value = raw.trim().toLowerCase();
    if (value === 'light' || value === 'dark') {
      document.documentElement.dataset.theme = value;
    }
  } catch {
    // Storage access can throw under strict privacy or sandbox policies.
  }
})();
