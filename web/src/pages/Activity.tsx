import { labelsFor } from '../lib/grantForm'
import { Link } from 'react-router'
import { useActivity } from '../activity'
import { ConnectGate } from '../components/ConnectGate'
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
export function Timeline({ grant, compact }: { grant?: string; compact?: boolean } = {}) {
  const { events: all, loaded, status } = useActivity()
  const events = grant === undefined ? all : all.filter((e) => grantOf(e) === grant)
  const { address, cfg } = useWallet()
  const now = useNow(10000)
  const labels: Labels = labelsFor(address!, cfg)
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
  if (compact) {
    return (
      <ol className="divide-y divide-line">
        {events.map((e) => (
          <EventRow key={e.id} e={e} labels={labels} approvals={approvals} now={now} compact />
        ))}
      </ol>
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

// status is the coloured word at a row's right edge.
function status(e: StreamEvent, approvals: Approvals): { word: string; tone: 'amber' | 'green' | 'red' | 'neutral' } {
  if (e.type === 'ApprovalRequested' && e.attrs.task) return outcomeWord[approvals.outcome(e.attrs.task)]
  if (e.type === 'Denied') return { word: 'Blocked', tone: 'red' }
  if (e.type === 'ApprovalRejected') return { word: 'Rejected', tone: 'red' }
  if (e.type === 'ApprovalExpired') return { word: 'Expired', tone: 'neutral' }
  if (e.type === 'ApprovalCancelled') return { word: 'Withdrawn', tone: 'neutral' }
  return { word: 'Success', tone: 'green' }
}

// EventRow is a chain-feed row: block, event, detail and age, status at the right.
function EventRow({ e, labels, approvals, now, compact }: { e: StreamEvent; labels: Labels; approvals: Approvals; now: number; compact?: boolean }) {
  const d = describeWith(e, labels, approvals)
  const st = status(e, approvals)
  const body = (
    <>
      <span className="text-13 text-muted" title={'Block ' + e.height}>
        {e.height}
      </span>
      <div className="min-w-0">
        <p>{d.title}</p>
        {d.detail && <p className="text-13 [overflow-wrap:anywhere] text-muted">{d.detail}</p>}
      </div>
      <span className="flex flex-col items-end gap-0.5">
        <StatusText tone={st.tone} className="text-13">
          {st.word}
        </StatusText>
        <span className="text-13 whitespace-nowrap text-muted">{e.time ? ago(e.time, now) : ''}</span>
      </span>
    </>
  )
  const row = cn('grid grid-cols-[52px_minmax(0,1fr)_auto] items-start gap-x-3', compact ? 'py-2.5' : 'px-4 py-3')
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
