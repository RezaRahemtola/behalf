import { Link } from 'react-router'
import { useActivity } from '../activity'
import { ConnectGate } from '../components/ConnectGate'
import { EventIcon } from '../components/EventIcon'
import { Badge, Card, EmptyState, PageHeader, Skeleton } from '../components/ui'
import { ago, approvalsOf, describeWith, grantOf, groupByGrant, type Approvals, type RequestOutcome } from '../lib/activity'
import type { StreamEvent } from '../lib/api'
import { cn } from '../lib/cn'
import type { Labels } from '../lib/grantForm'
import { useNow } from '../lib/useNow'
import { useWallet } from '../wallet'

export function Activity() {
  return (
    <>
      <div className="relative">
        <PageHeader title="Activity" subtitle="What your agents did with your grants, as it lands on chain." />
        <div className="absolute top-0.5 right-0">
          <LiveStatus />
        </div>
      </div>
      <ConnectGate what="your activity">
        <Timeline />
      </ConnectGate>
    </>
  )
}

export function LiveStatus() {
  const { status } = useActivity()
  const { address } = useWallet()
  if (!address) return null
  const live = status === 'live'
  return (
    <span
      className={cn(
        'inline-flex items-center gap-2 rounded-full border px-3 py-1 text-xs font-medium whitespace-nowrap',
        live ? 'border-ok/40 text-ok' : 'border-warn/40 text-warn',
      )}
      role="status"
    >
      <span className={cn('size-2 rounded-full bg-current', live && 'live-dot')} aria-hidden />
      {live ? 'Live' : status === 'connecting' ? 'Connecting…' : 'Reconnecting…'}
    </span>
  )
}

// Timeline is the account's feed grouped by grant; with grant, only that
// grant's events.
export function Timeline({ grant }: { grant?: string } = {}) {
  const { events: all, loaded, status } = useActivity()
  const events = grant === undefined ? all : all.filter((e) => grantOf(e) === grant)
  const { address, cfg } = useWallet()
  const now = useNow(10000)
  const labels: Labels = { me: address!, agents: cfg?.agents }
  const approvals = approvalsOf(events)
  if (!loaded && events.length === 0) {
    if (status === 'reconnecting') {
      return (
        <EmptyState title="Can’t reach the live feed">
          The Behalf bridge isn’t answering right now. The app keeps retrying, and your activity appears here as soon as it’s back.
        </EmptyState>
      )
    }
    return (
      <div className="flex flex-col gap-4" aria-busy="true" aria-label="Loading activity">
        {[0, 1].map((i) => (
          <Card key={i} className="flex flex-col gap-4">
            <Skeleton className="h-5 w-28" />
            {[0, 1, 2].map((j) => (
              <div key={j} className="flex items-center gap-3">
                <Skeleton className="size-8 rounded-full" />
                <div className="flex flex-1 flex-col gap-2">
                  <Skeleton className="h-4 w-1/2" />
                  <Skeleton className="h-3 w-1/3" />
                </div>
              </div>
            ))}
          </Card>
        ))}
      </div>
    )
  }
  if (events.length === 0 && grant !== undefined) {
    return <EmptyState title="Nothing yet">This grant’s payments, holds and refusals show up here as they land on chain.</EmptyState>
  }
  if (events.length === 0) {
    return (
      <EmptyState
        title="Nothing yet"
        action={
          <Link to="/grants/new" className="rounded-lg bg-accent px-4 py-2 text-sm font-semibold text-accent-fg hover:brightness-110">
            Open a grant
          </Link>
        }
      >
        Payments, holds, refusals and approval requests on your grants show up here the moment they land on chain.
      </EmptyState>
    )
  }
  return (
    <div className="flex flex-col gap-4">
      {groupByGrant(events).map((g) => (
        <Card key={g.grant} className="p-0">
          <header className="flex items-center justify-between border-b border-border px-5 py-3">
            {g.grant ? (
              <Link to={'/grants/' + g.grant} className="font-semibold hover:text-accent">
                Grant #{g.grant}
              </Link>
            ) : (
              <span className="font-semibold">Other</span>
            )}
            <span className="text-xs text-muted">
              {g.events.length} {g.events.length === 1 ? 'event' : 'events'}
            </span>
          </header>
          <ol className="divide-y divide-border">
            {g.events.map((e) => (
              <EventRow key={e.id} e={e} labels={labels} approvals={approvals} now={now} />
            ))}
          </ol>
        </Card>
      ))}
    </div>
  )
}

const outcomeTone: Record<RequestOutcome, 'warn' | 'ok' | 'danger' | 'neutral'> = {
  waiting: 'warn',
  approved: 'ok',
  rejected: 'danger',
  expired: 'neutral',
  withdrawn: 'neutral',
}

function EventRow({ e, labels, approvals, now }: { e: StreamEvent; labels: Labels; approvals: Approvals; now: number }) {
  const d = describeWith(e, labels, approvals)
  const outcome = e.type === 'ApprovalRequested' && e.attrs.task ? approvals.outcome(e.attrs.task) : null
  const body = (
    <>
      <EventIcon kind={d.kind} tone={d.tone} />
      <div className="min-w-0 flex-1">
        <p className={cn('text-sm font-medium', d.tone === 'danger' && 'text-danger')}>{d.title}</p>
        {d.detail && <p className="truncate text-xs text-muted">{d.detail}</p>}
      </div>
      {outcome && <Badge tone={outcomeTone[outcome]}>{outcome}</Badge>}
      <span className="w-20 shrink-0 text-right text-xs text-muted tabular-nums" title={'Block ' + e.height}>
        {e.time ? ago(e.time, now) : 'block ' + e.height}
      </span>
    </>
  )
  const row = 'flex items-center gap-3 px-5 py-3'
  return (
    <li className={cn(!!e.time && now - e.time < 30 && 'event-in')}>
      {d.link ? (
        <Link to={d.link} className={cn(row, 'transition hover:bg-surface-2')}>
          {body}
        </Link>
      ) : (
        <div className={row}>{body}</div>
      )}
    </li>
  )
}
