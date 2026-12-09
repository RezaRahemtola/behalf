import { Link } from 'react-router'
import { useActivity } from '../activity'
import { ConnectGate } from '../components/ConnectGate'
import { EventIcon } from '../components/EventIcon'
import { Box, BoxHead, ButtonLink, Empty, PageHeader, Skeleton, StatusText } from '../components/ui'
import { ago, approvalsOf, describeWith, grantOf, groupByGrant, type Approvals, type RequestOutcome } from '../lib/activity'
import type { StreamEvent } from '../lib/api'
import { cn } from '../lib/cn'
import type { Labels } from '../lib/grantForm'
import { useNow } from '../lib/useNow'
import { useWallet } from '../wallet'

export function Activity() {
  return (
    <>
      <PageHeader title="Activity" actions={<LiveStatus />} />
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
    <span className={cn('inline-flex items-center gap-1.5 text-sm font-medium whitespace-nowrap', live ? 'text-ok' : 'text-warn')} role="status">
      <span className={cn('size-1.5 rounded-full bg-current', live && 'live-dot')} aria-hidden />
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
        <Empty title="Feed offline">Bridge not answering. Retrying.</Empty>
      )
    }
    return (
      <div className="flex flex-col gap-4" aria-busy="true" aria-label="Loading activity">
        {[0, 1].map((i) => (
          <Box key={i} className="flex flex-col gap-4 p-4">
            <Skeleton className="h-5 w-28" />
            {[0, 1, 2].map((j) => (
              <div key={j} className="flex items-center gap-3">
                <Skeleton className="size-5 rounded-full" />
                <div className="flex flex-1 flex-col gap-2">
                  <Skeleton className="h-4 w-1/2" />
                  <Skeleton className="h-3 w-1/3" />
                </div>
              </div>
            ))}
          </Box>
        ))}
      </div>
    )
  }
  if (events.length === 0 && grant !== undefined) {
    return <Empty>No events for this grant yet.</Empty>
  }
  if (events.length === 0) {
    return (
      <Empty action={<ButtonLink to="/grants/new">New grant</ButtonLink>}>No events yet.</Empty>
    )
  }
  return (
    <div className="flex flex-col gap-4">
      {groupByGrant(events).map((g) => (
        <Box key={g.grant}>
          <BoxHead>
            {g.grant ? (
              <Link to={'/grants/' + g.grant} className="link font-medium">
                Grant #{g.grant}
              </Link>
            ) : (
              <span className="font-medium text-fg">No grant</span>
            )}
            <span className="ml-auto">
              {g.events.length} {g.events.length === 1 ? 'event' : 'events'}
            </span>
          </BoxHead>
          <ol className="divide-y divide-line">
            {g.events.map((e) => (
              <EventRow key={e.id} e={e} labels={labels} approvals={approvals} now={now} />
            ))}
          </ol>
        </Box>
      ))}
    </div>
  )
}

const outcomeWord: Record<RequestOutcome, { word: string; tone: 'amber' | 'green' | 'red' | 'neutral' }> = {
  waiting: { word: 'Waiting', tone: 'amber' },
  approved: { word: 'Approved', tone: 'green' },
  rejected: { word: 'Rejected', tone: 'red' },
  expired: { word: 'Expired', tone: 'neutral' },
  withdrawn: { word: 'Withdrawn', tone: 'neutral' },
}

function EventRow({ e, labels, approvals, now }: { e: StreamEvent; labels: Labels; approvals: Approvals; now: number }) {
  const d = describeWith(e, labels, approvals)
  const outcome = e.type === 'ApprovalRequested' && e.attrs.task ? approvals.outcome(e.attrs.task) : null
  const body = (
    <>
      <EventIcon kind={d.kind} tone={d.tone} />
      <div className="min-w-0 flex-1">
        <p className="font-medium">{d.title}</p>
        {d.detail && <p className="truncate text-13 text-muted">{d.detail}</p>}
      </div>
      {outcome && <StatusText tone={outcomeWord[outcome].tone}>{outcomeWord[outcome].word}</StatusText>}
      <span className="w-20 shrink-0 text-right text-13 text-muted" title={'Block ' + e.height}>
        {e.time ? ago(e.time, now) : 'block ' + e.height}
      </span>
    </>
  )
  const row = 'flex items-center gap-3 px-4 py-3'
  return (
    <li className={cn(!!e.time && now - e.time < 30 && 'event-in')}>
      {d.link ? (
        <Link to={d.link} className={cn(row, 'hover:bg-sunk')}>
          {body}
        </Link>
      ) : (
        <div className={row}>{body}</div>
      )}
    </li>
  )
}
