import { NavLink, Outlet, useLocation } from 'react-router'
import { useActivity } from '../activity'
import { cn } from '../lib/cn'
import { useNow } from '../lib/useNow'
import { Logo } from './Logo'
import { ThemeToggle } from './ThemeToggle'
import { Toasts } from './Toasts'
import { WalletButton } from './WalletButton'

const nav = [
  { to: '/grants', label: 'Grants' },
  { to: '/sessions', label: 'Sessions' },
  { to: '/approvals', label: 'Approvals' },
  { to: '/activity', label: 'Activity' },
  { to: '/agents', label: 'Agents' },
  { to: '/demo', label: 'Demo' },
]

function NavItems({ className, itemClass }: { className: string; itemClass?: string }) {
  const { approvals, status } = useActivity()
  const now = useNow(5000)
  const pending = approvals?.filter((a) => a.deadline > now).length ?? 0
  return (
    <nav aria-label="Main" className={className}>
      {nav.map((n) => (
        <NavLink
          key={n.to}
          to={n.to}
          className={({ isActive }) =>
            cn(
              'flex items-center justify-between gap-2 rounded-lg px-3 py-2 text-sm transition',
              itemClass,
              isActive
                ? 'bg-surface-2 font-medium text-fg'
                : 'text-muted hover:bg-surface hover:text-fg',
            )
          }
        >
          {n.label}
          {n.to === '/approvals' && pending > 0 && (
            <span
              className="min-w-5 rounded-full bg-warn px-1.5 text-center text-xs font-semibold text-bg tabular-nums"
              aria-label={pending + ' pending'}
            >
              {pending}
            </span>
          )}
          {n.to === '/activity' && status === 'live' && (
            <span className="live-dot size-1.5 rounded-full bg-ok" aria-label="live" />
          )}
        </NavLink>
      ))}
    </nav>
  )
}

export function Shell() {
  // The demo page shows the live feed itself; toasts would cover it.
  const wide = useLocation().pathname === '/demo'
  return (
    <div className="flex min-h-dvh flex-col">
      <header className="sticky top-0 z-10 flex h-14 items-center justify-between border-b border-border bg-bg/85 px-5 backdrop-blur">
        <NavLink to="/" aria-label="Behalf home">
          <Logo />
        </NavLink>
        <div className="flex items-center gap-3">
          <ThemeToggle />
          <WalletButton />
        </div>
      </header>
      <NavItems
        className="flex gap-1 overflow-x-auto border-b border-border px-3 py-2 md:hidden"
        itemClass="whitespace-nowrap"
      />
      <div className="flex flex-1">
        <NavItems className="hidden w-52 shrink-0 flex-col gap-1 border-r border-border p-3 md:flex" />
        <main className={cn('mx-auto w-full min-w-0 flex-1 p-6', wide ? 'max-w-[110rem] md:px-8 md:py-6' : 'max-w-5xl md:p-10')}>
          <Outlet />
        </main>
      </div>
      {!wide && <Toasts />}
    </div>
  )
}
