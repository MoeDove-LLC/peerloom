// Runs before first paint so the page never flashes the wrong theme.
(function () {
  var t = null
  try { t = localStorage.getItem('peerloom.theme') } catch (e) {}
  var dark = t === 'dark' || (t !== 'light' && matchMedia('(prefers-color-scheme: dark)').matches)
  document.documentElement.classList.toggle('dark', dark)
})()
