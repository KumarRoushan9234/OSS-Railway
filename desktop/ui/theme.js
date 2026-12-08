// Theme: System (default), Light or Dark, remembered on this computer. Loaded in <head> so the
// page never flashes the wrong colours; the sidebar switch calls setTheme.
const themeKey = 'ossr-theme'
function readTheme() {
  try { return localStorage.getItem(themeKey) || 'system' } catch { return 'system' }
}
function applyTheme(t) {
  if (t === 'light' || t === 'dark') document.documentElement.dataset.theme = t
  else delete document.documentElement.dataset.theme
  document.querySelectorAll('.theme button').forEach((b) => b.setAttribute('aria-pressed', String(b.value === t)))
}
function setTheme(t) {
  try { localStorage.setItem(themeKey, t) } catch {}
  applyTheme(t)
}
applyTheme(readTheme())
