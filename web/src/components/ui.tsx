import type { ButtonHTMLAttributes, HTMLAttributes, ReactNode } from 'react'
import { Link, type LinkProps } from 'react-router'
import { cn } from '../lib/cn'

type Variant = 'primary' | 'secondary' | 'quiet' | 'danger'
type Size = 'md' | 'lg'

const variants: Record<Variant, string> = {
  primary: 'border-accent bg-accent text-accent-fg hover:border-accent-hover hover:bg-accent-hover',
  secondary: 'border-border bg-surface text-fg hover:bg-sunk',
  quiet: 'border-transparent bg-transparent text-muted shadow-none hover:bg-fill hover:text-fg',
  danger: 'border-border bg-surface text-danger hover:bg-danger-fill',
}

const sizes: Record<Size, string> = {
  md: 'h-[34px] px-3.5 text-sm',
  lg: 'h-10 px-[18px] text-base',
}

// buttonClass styles a link as a button.
export function buttonClass(variant: Variant = 'secondary', size: Size = 'md', className?: string) {
  return cn(
    'inline-flex items-center justify-center gap-1.5 rounded-md border font-medium whitespace-nowrap shadow-[0_1px_0_rgba(30,34,60,0.04)] transition-colors',
    'cursor-pointer disabled:cursor-not-allowed disabled:opacity-50',
    variants[variant],
    sizes[size],
    className,
  )
}

export function Button({
  variant = 'primary',
  size = 'md',
  className,
  ...props
}: ButtonHTMLAttributes<HTMLButtonElement> & { variant?: Variant; size?: Size }) {
  return <button type="button" className={buttonClass(variant, size, className)} {...props} />
}

export function ButtonLink({ variant = 'primary', size = 'md', className, ...props }: LinkProps & { variant?: Variant; size?: Size }) {
  return <Link className={buttonClass(variant, size, className)} {...props} />
}

// Count is the filled pill inside a button ("Withdraw [4.90]").
export function Count({ children }: { children: ReactNode }) {
  return <span className="inline-flex h-5 items-center rounded-full bg-fill-2 px-1.5 text-[12.5px] font-medium">{children}</span>
}

// Box is the bordered list container; tables and lists sit
// in it edge to edge.
export function Box({ className, ...props }: HTMLAttributes<HTMLDivElement>) {
  return <div className={cn('rounded-md border border-border bg-surface', className)} {...props} />
}

export function BoxHead({ className, children }: { className?: string; children: ReactNode }) {
  return (
    <div className={cn('flex min-h-11 items-center gap-4 rounded-t-md border-b border-border bg-sunk px-4 py-2 text-sm text-muted', className)}>
      {children}
    </div>
  )
}

type Tone = 'neutral' | 'amber' | 'red' | 'green' | 'brand'

const tagTones: Record<Tone, string> = {
  neutral: 'border-border text-muted',
  amber: 'border-warn-line text-warn',
  red: 'border-danger-line text-danger',
  green: 'border-ok-line text-ok',
  brand: 'border-accent/30 text-accent',
}

// Tag marks an exception next to a name ("Key expired"); normal rows carry none.
export function Tag({ tone = 'neutral', className, children }: { tone?: Tone; className?: string; children: ReactNode }) {
  return (
    <span
      className={cn(
        'inline-flex h-5 shrink-0 items-center rounded-sm border px-1.5 align-[1px] text-xs leading-[18px] font-medium whitespace-nowrap',
        tagTones[tone],
        className,
      )}
    >
      {children}
    </span>
  )
}

const textTones: Record<Tone, string> = {
  neutral: 'text-muted',
  amber: 'text-warn',
  red: 'text-danger',
  green: 'text-ok',
  brand: 'text-accent',
}

// StatusText is a status as a coloured word (Waiting, Blocked, Success).
export function StatusText({ tone = 'neutral', className, children }: { tone?: Tone; className?: string; children: ReactNode }) {
  return (
    <span role="status" className={cn('text-sm font-medium whitespace-nowrap', textTones[tone], className)}>
      {children}
    </span>
  )
}

export function PageHeader({ title, meta, actions, className }: { title: ReactNode; meta?: ReactNode; actions?: ReactNode; className?: string }) {
  return (
    <header className={cn('flex flex-wrap items-start gap-x-4 gap-y-3', className ?? 'mb-6')}>
      <div className="min-w-0">
        <h1 className="text-2xl font-medium">{title}</h1>
        {meta && <div className="mt-1 flex flex-wrap items-center gap-x-1.5 text-sm text-muted">{meta}</div>}
      </div>
      {actions && <div className="flex flex-wrap gap-2 md:ml-auto">{actions}</div>}
    </header>
  )
}

// SectionHead is an h2 section title with an optional aside on the right.
export function SectionHead({ title, aside, className, as: H = 'h2' }: { title: ReactNode; aside?: ReactNode; className?: string; as?: 'h2' | 'h3' }) {
  return (
    <div className={cn('mb-2.5 flex items-baseline gap-2', className)}>
      <H className="text-lg font-semibold">{title}</H>
      {aside && <div className="ml-auto text-sm text-muted">{aside}</div>}
    </div>
  )
}

// Strip is the stat row: labels share one row, values share one baseline.
// Below sm each pair stacks in a 2-column grid; from sm the wrappers dissolve
// into one 2-row grid so values align on a baseline.
export function Strip({ items, className }: { items: Array<{ label: string; value: ReactNode }>; className?: string }) {
  return (
    <dl
      className={cn(
        'grid grid-cols-2 items-baseline gap-x-6 gap-y-3 sm:grid-flow-col sm:grid-cols-none sm:grid-rows-[auto_auto] sm:justify-start sm:gap-x-12 sm:gap-y-0',
        className,
      )}
    >
      {items.map((s) => (
        <div key={s.label} className="flex flex-col sm:contents">
          <dt className="pb-0.5 text-sm text-muted">{s.label}</dt>
          <dd className="text-xl font-medium">{s.value}</dd>
        </div>
      ))}
    </dl>
  )
}

export function Skeleton({ className }: { className?: string }) {
  return <div className={cn('animate-pulse rounded-md bg-fill', className)} aria-hidden />
}

export function Spinner({ className }: { className?: string }) {
  return (
    <svg viewBox="0 0 24 24" className={cn('size-4 animate-spin', className)} aria-hidden>
      <circle cx="12" cy="12" r="9" fill="none" stroke="currentColor" strokeOpacity="0.25" strokeWidth="3" />
      <path d="M21 12a9 9 0 0 0-9-9" fill="none" stroke="currentColor" strokeWidth="3" strokeLinecap="round" />
    </svg>
  )
}

// Empty is a list with nothing in it: one plain line, an optional title and action.
export function Empty({ title, children, action, className }: { title?: string; children?: ReactNode; action?: ReactNode; className?: string }) {
  return (
    <Box className={cn('flex flex-col items-start gap-2 px-4 py-5', className)}>
      {title && <h2 className="text-lg font-semibold">{title}</h2>}
      {children && <div className="text-muted">{children}</div>}
      {action && <div className="mt-1">{action}</div>}
    </Box>
  )
}

// Icon draws one 24-unit stroke icon of the set below.
export function Icon({ name, className }: { name: keyof typeof icons; className?: string }) {
  return (
    <svg
      viewBox="0 0 24 24"
      className={cn('size-4 shrink-0', className)}
      fill="none"
      stroke="currentColor"
      strokeWidth="1.6"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden
    >
      {icons[name]}
    </svg>
  )
}

const icons = {
  grants: (
    <>
      <path d="M7 3h7l4 4v14H7z" />
      <path d="M14 3v4h4M10 12h5M10 16h5" />
    </>
  ),
  approvals: (
    <>
      <path d="M4 13l2-8h12l2 8v6H4z" />
      <path d="M4 13h5l1 2h4l1-2h5" />
    </>
  ),
  activity: <path d="M3 12h4l3-7 4 14 3-7h4" />,
  keys: (
    <>
      <circle cx="8" cy="15" r="4" />
      <path d="M11 12l8-8M16 7l2 2M14 9l2 2" />
    </>
  ),
  agents: (
    <>
      <rect x="4" y="4" width="7" height="7" rx="1.5" />
      <rect x="13" y="4" width="7" height="7" rx="1.5" />
      <rect x="4" y="13" width="7" height="7" rx="1.5" />
      <rect x="13" y="13" width="7" height="7" rx="1.5" />
    </>
  ),
  demo: <path d="M8 5.5v13l10-6.5z" />,
  menu: <path d="M4 7h16M4 12h16M4 17h16" />,
  close: <path d="M6 6l12 12M18 6L6 18" />,
  plus: <path d="M12 5v14M5 12h14" />,
  copy: (
    <>
      <rect x="8.5" y="8.5" width="11" height="11" rx="2" />
      <path d="M15.5 8.5V6a1.5 1.5 0 0 0-1.5-1.5H6A1.5 1.5 0 0 0 4.5 6v8A1.5 1.5 0 0 0 6 15.5h2.5" />
    </>
  ),
  check: <path d="M5 12.5l4.5 4.5L19 7.5" />,
  clock: (
    <>
      <circle cx="12" cy="12" r="8.5" />
      <path d="M12 7.5V12l3 2" />
    </>
  ),
  user: (
    <>
      <circle cx="12" cy="8.5" r="3.5" />
      <path d="M5 19.5c1.3-3.3 3.9-5 7-5s5.7 1.7 7 5" />
    </>
  ),
  ok: (
    <>
      <circle cx="12" cy="12" r="8.5" />
      <path d="M8.5 12.5l2.3 2.3 4.7-5" />
    </>
  ),
  blocked: (
    <>
      <circle cx="12" cy="12" r="8.5" />
      <path d="M6 6l12 12" />
    </>
  ),
  web: (
    <>
      <circle cx="12" cy="12" r="8.5" />
      <path d="M3.5 12h17M12 3.5c2.8 3 2.8 14 0 17M12 3.5c-2.8 3-2.8 14 0 17" />
    </>
  ),
  send: <path d="M5 12h14M13 6l6 6-6 6" />,
  chevron: <path d="M9 6l6 6-6 6" />,
  more: <path d="M5 12h.01M12 12h.01M19 12h.01" strokeWidth="2.6" />,
  x: <path d="M7 7l10 10M17 7L7 17" />,
}
