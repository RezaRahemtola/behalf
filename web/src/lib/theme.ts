export type Theme = 'dark' | 'light'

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

// Dark unless the visitor chose otherwise.
export function initTheme(): void {
  let saved: string | null = null
  try {
    saved = localStorage.getItem(KEY)
  } catch {
    // storage unavailable
  }
  document.documentElement.dataset.theme = saved === 'light' ? 'light' : 'dark'
}
