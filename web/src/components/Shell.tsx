import { useEffect, useRef, useState } from 'react'
import { NavLink, Outlet, useLocation } from 'react-router'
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
  const grants = useLoad(address, async () => (await api.grants(address!)).grants.length)
  useLiveReload((e) => e.type === 'GrantOpened' || e.type === 'GrantDelegated', grants.reload)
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
  const { events } = useActivity()
  const block = events.reduce((m, e) => Math.max(m, e.height), 0)
  if (!cfg) return null
  return (
    <div className="mt-auto px-2 pt-4 text-[12.5px] leading-[18px] text-muted">
      <div className="flex justify-between gap-2">
        <span>{cfg.chainId}</span>
        {block > 0 && <span>Block {block}</span>}
      </div>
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
  const drawer = useRef<HTMLDialogElement>(null)
  useEffect(() => {
    const d = drawer.current
    if (!d) return
    if (open && !d.open) {
      if (typeof d.showModal === 'function') d.showModal()
      else d.setAttribute('open', '')
    } else if (!open && d.open) {
      if (typeof d.close === 'function') d.close()
      else d.removeAttribute('open')
    }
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
          aria-haspopup="dialog"
          aria-expanded={open}
          className="inline-flex size-[34px] cursor-pointer items-center justify-center rounded-md text-muted hover:bg-fill hover:text-fg"
        >
          <Icon name="menu" />
        </button>
        <span className="truncate text-lg font-semibold">{title(pathname)}</span>
      </header>
      {/* Native modal: focus moves in, is trapped, and returns to Menu on close. */}
      <dialog
        ref={drawer}
        aria-label="Menu"
        className="drawer xl:hidden"
        onClose={() => setOpen(false)}
        onClick={(e) => {
          // A click on the backdrop lands on the dialog itself.
          if (e.target === e.currentTarget || (e.target as Element).closest('a')) setOpen(false)
        }}
      >
        {open && <Sidebar className="h-full overflow-y-auto" />}
      </dialog>

      <main className={cn('mx-auto w-full min-w-0 px-4 pt-4 pb-16 md:px-8 md:pt-7', wide ? 'max-w-[110rem] md:pt-6' : 'max-w-[1128px]')}>
        <Outlet />
      </main>
      {!wide && <Toasts />}
    </div>
  )
}
