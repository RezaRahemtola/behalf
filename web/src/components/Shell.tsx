import { NavLink, Outlet } from 'react-router-dom'
import { cn } from '../lib/cn'
import { Logo } from './Logo'
import { ThemeToggle } from './ThemeToggle'
import { Button, Pill } from './ui'

const nav = [
  { to: '/grants', label: 'Grants' },
  { to: '/approvals', label: 'Approvals' },
  { to: '/activity', label: 'Activity' },
  { to: '/agents', label: 'Agents' },
  { to: '/demo', label: 'Demo' },
]

export function Shell() {
  return (
    <div className="flex min-h-dvh flex-col">
      <header className="sticky top-0 z-10 flex h-14 items-center justify-between border-b border-border bg-bg/85 px-5 backdrop-blur">
        <NavLink to="/" aria-label="Behalf home">
          <Logo />
        </NavLink>
        <div className="flex items-center gap-3">
          <Pill dot>Not connected</Pill>
          <ThemeToggle />
          <Button disabled>Connect Adena</Button>
        </div>
      </header>
      <div className="flex flex-1">
        <nav
          aria-label="Main"
          className="hidden w-52 shrink-0 flex-col gap-1 border-r border-border p-3 md:flex"
        >
          {nav.map((n) => (
            <NavLink
              key={n.to}
              to={n.to}
              className={({ isActive }) =>
                cn(
                  'rounded-lg px-3 py-2 text-sm transition',
                  isActive
                    ? 'bg-surface-2 font-medium text-fg'
                    : 'text-muted hover:bg-surface hover:text-fg',
                )
              }
            >
              {n.label}
            </NavLink>
          ))}
        </nav>
        <main className="mx-auto w-full max-w-5xl flex-1 p-6 md:p-10">
          <Outlet />
        </main>
      </div>
    </div>
  )
}
