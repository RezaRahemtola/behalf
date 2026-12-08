export type Theme = 'dark' | 'light'

// public/theme.js sets the initial theme before first paint; it reads the same key.
const KEY = 'behalf.theme'

export function currentTheme(): Theme {
  return document.documentElement.dataset.theme === 'light' ? 'light' : 'dark'
}

export function setTheme(t: Theme): void {
  document.documentElement.dataset.theme = t
  try {
    localStorage.setItem(KEY, t)
  } catch {
    // storage unavailable: the choice lasts for this page only
  }
}
