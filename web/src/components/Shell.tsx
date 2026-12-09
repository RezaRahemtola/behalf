import { useEffect, useState } from 'react'
import { Link, NavLink, Outlet, useLocation } from 'react-router'
import { useActivity, useLiveReload } from '../activity'
import { cn } from '../lib/cn'
import { useLoad } from '../lib/useLoad'
import { useNow } from '../lib/useNow'
import { useWallet } from '../wallet'
import { Logo } from './Logo'
import { Toasts } from './Toasts'
import { Icon } from './ui'
import { WalletButton } from './WalletButton'

const nav = [
  { to: '/grants', label: 'Grants', icon: 'grants' },
  { to: '/approvals', label: 'Approvals', icon: 'approvals' },
  { to: '/activity', label: 'Activity', icon: 'activity' },
  { to: '/sessions', label: 'Keys', icon: 'keys' },
  { to: '/agents', label: 'Agents', icon: 'agents' },
] as const

// title names the page in the mobile top bar.
function title(path: string): string {
  const [first, second] = path.split('/').filter(Boolean)
  if (first === 'grants' && second === 'new') return 'New grant'
  if (first === 'grants' && second) return 'Grant #' + second
  if (first === 'holds') return 'Payment'
  if (first === 'demo') return 'Demo'
  return nav.find((n) => n.to === '/' + first)?.label ?? 'Behalf'
}

const item = ({ isActive }: { isActive: boolean }) =>
  cn(
    'group flex h-8 items-center gap-2.5 rounded-md px-2 text-sm',
    isActive ? 'bg-accent-fill font-medium text-accent' : 'text-fg hover:bg-fill',
  )
const itemIcon = 'text-muted group-aria-[current=page]:text-accent'

function Nav() {
  const { approvals } = useActivity()
  const { api, address } = useWallet()
  const now = useNow(5000)
  const pending = approvals?.filter((a) => a.deadline > now).length ?? 0
  const grants = useLoad(address, async () => (await api.grants(address!)).grants.filter((g) => g.depth === 0).length)
  useLiveReload((e) => e.type === 'GrantOpened', grants.reload)
  return (
    <nav aria-label="Main" className="flex flex-col gap-0.5">
      {nav.map((n) => (
        <NavLink key={n.to} to={n.to} className={item}>
          <Icon name={n.icon} className={itemIcon} />
          {n.label}
          {n.to === '/grants' && grants.data !== undefined && grants.data > 0 && (
            <span className="ml-auto text-13 font-normal text-muted" aria-label={grants.data + ' grants'}>
              {grants.data}
            </span>
          )}
          {n.to === '/approvals' && pending > 0 && (
            <span
              className="ml-auto inline-flex h-[18px] min-w-[18px] items-center justify-center rounded-full bg-warn-fill px-[5px] text-xs font-semibold text-warn shadow-[inset_0_0_0_1px_var(--amber-line)]"
              aria-label={pending + ' pending'}
            >
              {pending}
            </span>
          )}
        </NavLink>
      ))}
      <div className="mx-2 my-2.5 h-px bg-line" />
      <NavLink to="/demo" className={item}>
        <Icon name="demo" className={itemIcon} />
        Demo
      </NavLink>
    </nav>
  )
}

// Status is the sidebar footer: the chain, the newest block seen and the feed.
function Status() {
  const { cfg } = useWallet()
  const { events, status } = useActivity()
  const block = events.reduce((m, e) => Math.max(m, e.height), 0)
  if (!cfg) return null
  return (
    <div className="mt-auto px-2 pt-4 text-[12.5px] leading-[18px] text-muted">
      <div className="flex justify-between gap-2">
        <span>{cfg.chainId}</span>
        {block > 0 && (
          <span>
            Block{' '}
            <Link to="/activity" className="link">
              {block}
            </Link>
          </span>
        )}
      </div>
      {status !== 'off' && <div role="status">{status === 'live' ? 'Live' : status === 'connecting' ? 'Connecting…' : 'Reconnecting…'}</div>}
    </div>
  )
}

function Sidebar({ className }: { className?: string }) {
  return (
    <div className={cn('flex flex-col gap-0.5 bg-side px-2.5 py-3', className)}>
      <NavLink to="/" aria-label="Behalf home" className="px-2 pt-1.5 pb-3.5">
        <Logo />
      </NavLink>
      <div className="mb-3">
        <WalletButton />
      </div>
      <Nav />
      <Status />
    </div>
  )
}

export function Shell() {
  const { pathname } = useLocation()
  // The demo page shows the live feed itself; toasts would cover it.
  const wide = pathname === '/demo'
  const [open, setOpen] = useState(false)
  useEffect(() => {
    if (!open) return
    const onKey = (e: KeyboardEvent) => e.key === 'Escape' && setOpen(false)
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [open])
  return (
    <div className="min-h-dvh xl:grid xl:grid-cols-[232px_minmax(0,1fr)]">
      <aside aria-label="Sidebar" className="hidden border-r border-line bg-side xl:block">
        <Sidebar className="sticky top-0 h-dvh overflow-y-auto" />
      </aside>

      <header className="sticky top-0 z-20 flex h-[52px] items-center gap-2.5 border-b border-line bg-bg px-3 xl:hidden">
        <button
          type="button"
          onClick={() => setOpen(true)}
          aria-label="Menu"
          aria-expanded={open}
          aria-controls="drawer"
          className="inline-flex size-[34px] cursor-pointer items-center justify-center rounded-md text-muted hover:bg-fill hover:text-fg"
        >
          <Icon name="menu" />
        </button>
        <span className="truncate text-lg font-semibold">{title(pathname)}</span>
      </header>
      {open && (
        <div className="fixed inset-0 z-30 xl:hidden">
          <button type="button" aria-label="Close menu" className="absolute inset-0 cursor-default bg-[rgba(26,27,31,0.32)]" onClick={() => setOpen(false)} />
          <aside
            id="drawer"
            className="absolute inset-y-0 left-0 w-[min(280px,85vw)] border-r border-line"
            onClick={(e) => (e.target as Element).closest('a') && setOpen(false)}
          >
            <Sidebar className="h-full overflow-y-auto" />
          </aside>
        </div>
      )}

      <main className={cn('mx-auto w-full min-w-0 px-4 pt-4 pb-16 md:px-8 md:pt-7', wide ? 'max-w-[110rem] md:pt-6' : 'max-w-[1128px]')}>
        <Outlet />
      </main>
      {!wide && <Toasts />}
    </div>
  )
}
