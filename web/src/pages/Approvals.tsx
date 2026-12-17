import { useEffect, useRef, useState } from 'react'
import { Link, useParams } from 'react-router'
import { useActivity } from '../activity'
import { ConnectGate } from '../components/ConnectGate'
import { Address } from '../components/Copy'
import { Banner, busy, SignButton, TxStatus, useTx } from '../components/Tx'
import { Box, Button, Empty, PageHeader, SectionHead, Skeleton, StatusText } from '../components/ui'
import { shortAddress } from '../lib/address'
import type { Api, Approval, TaskStatus } from '../lib/api'
import { cn } from '../lib/cn'
import { formatDateTime, formatTime, inTime, type Labels, labelsFor } from '../lib/grantForm'
import { Payee } from '../components/Payee'
import { decide } from '../lib/owner'
import { toGnot2 } from '../lib/units'
import { useLoad } from '../lib/useLoad'
import { useNow } from '../lib/useNow'
import { useWallet } from '../wallet'
import { bridgeAgentOf } from '../lib/bridge'

export function Approvals() {
  return (
    <div className="max-w-[44rem]">
      <PageHeader title="Approvals" meta="Payments over a grant’s approval threshold." />
      <ConnectGate what="approvals">
        <Inbox />
      </ConnectGate>
    </div>
  )
}

// Request is an approval request as the card shows it; approver signs.
export interface Request extends Approval {
  approver: string
}

// Outcome is a request's state as GetTaskStatus reads it.
export type Outcome = 'pending' | 'approved' | 'rejected' | 'expired' | 'cancelled' | 'gone'

export function outcomeOf(t: TaskStatus | null, nowSeconds: number): Outcome {
  if (!t) return 'gone'
  switch (t.status.state) {
    case 'TASK_STATE_INPUT_REQUIRED':
      return nowSeconds < t.metadata.gno.deadline ? 'pending' : 'expired'
    case 'TASK_STATE_COMPLETED':
      return 'approved'
    case 'TASK_STATE_REJECTED':
      return 'rejected'
    case 'TASK_STATE_CANCELED':
      return t.status.message === 'expired' ? 'expired' : 'cancelled'
  }
  return 'gone'
}

const seconds = () => Math.floor(Date.now() / 1000)

// Inbox lists the account's pending requests; with grant, only that grant's.
export function Inbox({ grant }: { grant?: string } = {}) {
  const { task } = useParams()
  const { address } = useWallet()
  const { approvals, approvalsError, reloadApprovals } = useActivity()
  // Decided here: kept on screen with their verified outcome after they
  // leave the pending list.
  const [decided, setDecided] = useState<Array<{ req: Request; outcome: Outcome }>>([])
  const onDecided = (req: Request, outcome: Outcome) => {
    setDecided((d) => [{ req, outcome }, ...d.filter((x) => x.req.task !== req.task)])
    reloadApprovals()
  }

  if (approvals === null && !approvalsError) {
    return (
      <div className="flex flex-col gap-4" aria-busy="true" aria-label="Loading approvals">
        <Skeleton className="h-56" />
        <Skeleton className="h-56" />
      </div>
    )
  }
  if (approvals === null) {
    return (
      <Banner tone="danger" title="Couldn’t load your approvals." detail={String(approvalsError)}>
        <Button variant="secondary" className="mt-2" onClick={reloadApprovals}>
          Try again
        </Button>
      </Banner>
    )
  }
  const done = new Set(decided.map((d) => d.req.task))
  const pending: Request[] = approvals
    .filter((a) => !done.has(a.task) && (grant === undefined || a.grant === grant))
    .map((a) => ({ ...a, approver: address! }))
  const linked = task && !pending.some((a) => a.task === task) && !done.has(task) ? task : null
  const heads = grant === undefined
  return (
    <div className="flex flex-col gap-4">
      {heads && (pending.length > 0 || linked) && <SectionHead title="Waiting for you" className="mb-0" />}
      {linked && <LinkedRequest task={linked} onDecided={onDecided} />}
      {pending.map((a) => (
        <RequestCard key={a.task} req={a} initial="pending" focused={a.task === task} onDecided={onDecided} />
      ))}
      {heads && decided.length > 0 && <SectionHead title="Decided" aside="This session" className="mt-4 mb-0" />}
      {decided.map((d) => (
        <RequestCard key={d.req.task} req={d.req} initial={d.outcome} focused={d.req.task === task} onDecided={onDecided} />
      ))}
      {pending.length === 0 && decided.length === 0 && !linked && (
        <Empty>
          Nothing waiting.
          {grant === undefined && (
            <>
              {' '}
              <a href="/notify" className="link">
                Turn on notifications
              </a>
            </>
          )}
        </Empty>
      )}
    </div>
  )
}

// requestOf builds a card's request from a chain read, for a deep link to
// a request that is not in this account's pending list.
async function requestOf(api: Api, task: string): Promise<{ req: Request; outcome: Outcome } | null> {
  const t = await api.task(task)
  if (!t) return null
  const root = await api.grant(task.split('.')[0]!)
  const g = t.metadata.gno
  return {
    req: {
      task,
      grant: t.contextId,
      owner: root?.owner ?? '',
      agent: g.client,
      payee: g.payee,
      amount: g.amount,
      paymentId: g.paymentId,
      deadline: g.deadline,
      height: 0,
      approver: root?.approver ?? '',
    },
    outcome: outcomeOf(t, seconds()),
  }
}

function LinkedRequest({ task, onDecided }: { task: string; onDecided: (r: Request, o: Outcome) => void }) {
  const { api } = useWallet()
  const res = useLoad(task, () => requestOf(api, task))
  if (res.loading) return <Skeleton className="h-56" />
  if (res.error) {
    return (
      <Banner tone="danger" title="Couldn’t load this approval request" detail={String(res.error)}>
        <Button variant="secondary" className="mt-2" onClick={res.reload}>
          Try again
        </Button>
      </Banner>
    )
  }
  if (!res.data) {
    return <Empty title="Approval request not found">Requests are removed 24 h after their deadline.</Empty>
  }
  return <RequestCard req={res.data.req} initial={res.data.outcome} focused onDecided={onDecided} />
}

const outcomeBanner: Record<Exclude<Outcome, 'pending'>, { tone: 'ok' | 'danger' | 'warn' | 'info'; title: string; body: string }> = {
  approved: { tone: 'ok', title: 'Approved', body: 'The agent can now pay.' },
  rejected: { tone: 'info', title: 'Rejected', body: '0 GNOT paid. This payment id can’t be reused.' },
  expired: { tone: 'warn', title: 'Expired', body: '0 GNOT paid. The agent must ask again.' },
  cancelled: { tone: 'info', title: 'Withdrawn by the agent', body: '0 GNOT paid.' },
  gone: { tone: 'info', title: 'Removed', body: 'Settled and removed from chain state.' },
}

const outcomeWord: Record<Exclude<Outcome, 'pending'>, { word: string; tone: 'green' | 'red' | 'neutral' }> = {
  approved: { word: 'Approved', tone: 'green' },
  rejected: { word: 'Rejected', tone: 'red' },
  expired: { word: 'Expired', tone: 'neutral' },
  cancelled: { word: 'Withdrawn', tone: 'neutral' },
  gone: { word: 'Removed', tone: 'neutral' },
}

function RequestCard({
  req,
  initial,
  focused,
  onDecided,
}: {
  req: Request
  initial: Outcome
  focused?: boolean
  onDecided: (r: Request, o: Outcome) => void
}) {
  const { api, address, cfg } = useWallet()
  const tx = useTx(req.approver || undefined)
  const now = useNow(1000)
  const [outcome, setOutcome] = useState<Outcome>(initial)
  const [choice, setChoice] = useState<'approve' | 'reject' | null>(null)
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (focused) ref.current?.scrollIntoView?.({ block: 'center', behavior: 'smooth' })
  }, [focused])

  const labels: Labels = labelsFor(address ?? '', cfg)
  const left = inTime(req.deadline, now)
  const shown: Outcome = outcome === 'pending' && !left ? 'expired' : outcome
  const unknownApprover = !req.approver
  const wrongAccount = !unknownApprover && address !== req.approver
  const blocked = unknownApprover || wrongAccount
  const who = (a: string) => (a === address ? 'You' : <Address value={a} />)
  const hosted = bridgeAgentOf(cfg, req.agent)?.label

  const run = async (approve: boolean) => {
    setChoice(approve ? 'approve' : 'reject')
    await tx.run((c) => decide(c, req.task, approve))
    // The chain read decides what the card shows, whatever the tx said.
    let o: Outcome
    try {
      o = outcomeOf(await api.task(req.task), seconds())
    } catch {
      return
    }
    if (o === 'pending') return
    setOutcome(o)
    tx.reset()
    onDecided(req, o)
  }

  return (
    <div ref={ref}>
      <Box className={cn('flex flex-col gap-4 p-4', focused && 'border-accent shadow-[0_0_0_3px_var(--brand-ring)]')} data-task={req.task}>
        <div className="flex items-center gap-2.5">
          <Payee p={req.payee} labels={labels} allowed={[req.payee]} className="flex-1" />
          <p className="text-2xl font-medium whitespace-nowrap">
            {toGnot2(req.amount)} <span className="text-base font-normal text-muted">GNOT</span>
          </p>
        </div>

        <p className="flex flex-wrap items-center gap-x-1.5 text-13 text-muted">
          {req.grant ? (
            <Link to={'/grants/' + req.grant} className="link">
              Grant #{req.grant}
            </Link>
          ) : (
            'Grant'
          )}
          <span>·</span>
          <span>{req.paymentId}</span>
          <span>·</span>
          {shown === 'pending' ? (
            <span role="status" className={req.deadline - now < 120 ? 'text-danger' : 'text-warn'}>
              expires {left}
            </span>
          ) : (
            <StatusText tone={outcomeWord[shown].tone} className="text-13">
              {outcomeWord[shown].word}
            </StatusText>
          )}
        </p>

        <dl className="grid grid-cols-[max-content_1fr] gap-x-6 gap-y-1.5 border-t border-line pt-3 text-sm">
          {req.owner && req.owner !== address && (
            <>
              <dt className="text-muted">Owner</dt>
              <dd>{who(req.owner)}</dd>
            </>
          )}
          <dt className="text-muted">Requested by</dt>
          <dd className="min-w-0">{hosted ?? <Address value={req.agent} />}</dd>
          <dt className="text-muted">{shown === 'pending' ? 'Expires' : 'Deadline'}</dt>
          <dd>{shown === 'pending' ? `${formatTime(req.deadline)} · ${left}` : formatDateTime(req.deadline)}</dd>
          {req.approver && req.approver !== address && (
            <>
              <dt className="text-muted">Approver</dt>
              <dd>{who(req.approver)}</dd>
            </>
          )}
        </dl>

        {shown === 'pending' ? (
          <>
            {unknownApprover && (
              <Banner tone="warn" title="Approver unknown">
                Reload before deciding.
              </Banner>
            )}
            {wrongAccount && (
              <Banner tone="warn" title={`Approver is ${shortAddress(req.approver)}`}>
                Switch Adena to that account.
              </Banner>
            )}
            <div className="grid grid-cols-[1fr_1.4fr] gap-2 sm:flex sm:justify-end">
              <SignButton
                variant="danger"
                size="lg"
                state={choice === 'reject' ? tx.state : { phase: 'idle' }}
                disabled={busy(tx.state) || blocked}
                onClick={() => run(false)}
              >
                Reject
              </SignButton>
              <SignButton size="lg" state={choice === 'approve' ? tx.state : { phase: 'idle' }} disabled={busy(tx.state) || blocked} onClick={() => run(true)}>
                Approve payment
              </SignButton>
            </div>
            <TxStatus state={tx.state} />
          </>
        ) : (
          <Banner tone={outcomeBanner[shown].tone} title={outcomeBanner[shown].title}>
            {outcomeBanner[shown].body}
          </Banner>
        )}
      </Box>
    </div>
  )
}
