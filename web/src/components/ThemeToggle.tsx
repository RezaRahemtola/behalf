import { useState } from 'react'
import { currentTheme, setTheme } from '../lib/theme'
import { Button } from './ui'

export function ThemeToggle() {
  const [theme, set] = useState(currentTheme)
  const next = theme === 'dark' ? 'light' : 'dark'
  return (
    <Button
      variant="ghost"
      className="px-2.5"
      aria-label={`Switch to ${next} theme`}
      onClick={() => {
        setTheme(next)
        set(next)
      }}
    >
      {theme === 'dark' ? '☀' : '☾'}
    </Button>
  )
}
