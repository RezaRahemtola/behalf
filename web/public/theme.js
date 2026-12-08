try {
  var t = localStorage.getItem('behalf.theme')
  if (t !== 'light' && t !== 'dark') t = matchMedia('(prefers-color-scheme: light)').matches ? 'light' : 'dark'
  document.documentElement.dataset.theme = t
} catch {
  document.documentElement.dataset.theme = 'dark'
}
