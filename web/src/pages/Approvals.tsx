import { useEffect, useRef, useState } from 'react'
import { Link, useParams } from 'react-router'
import { useActivity } from '../activity'
import { ConnectGate } from '../components/ConnectGate'
import { Address } from '../components/Copy'
import { EventIcon } from '../components/EventIcon'
import { Banner, busy, SignButton, TxStatus, useTx } from '../components/Tx'
import { Button, Card, EmptyState, PageHeader, Pill, Skeleton } from '../components/ui'
import { shortAddress } from '../lib/address'
import { countdown } from '../lib/activity'
import type { Api, Approval, TaskStatus } from '../lib/api'
import { cn } from '../lib/cn'
import { formatDateTime, payeeLabel, type Labels } from '../lib/grantForm'
import { decide } from '../lib/owner'
import { toGnot } from '../lib/units'
import { useLoad } from '../lib/useLoad'
import { useNow } from '../lib/useNow'
import { useWallet } from '../wallet'

export function Approvals() {
  return (
    <>
      <PageHeader title="Approvals" subtitle="Payments your agents asked you to approve: above a grant’s threshold, nothing moves without you." />
      <ConnectGate what="approvals">
        <Inbox />
      </ConnectGate>
    </>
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
  return (
    <div className="flex flex-col gap-4">
      {linked && <LinkedRequest task={linked} onDecided={onDecided} />}
      {decided.map((d) => (
        <RequestCard key={d.req.task} req={d.req} initial={d.outcome} focused={d.req.task === task} onDecided={onDecided} />
      ))}
      {pending.map((a) => (
        <RequestCard key={a.task} req={a} initial="pending" focused={a.task === task} onDecided={onDecided} />
      ))}
      {pending.length === 0 && decided.length === 0 && !linked && (
        <EmptyState title="No approvals waiting">
          {grant === undefined
            ? 'When an agent asks to pay more than a grant’s approval threshold, the request shows up here, and you get a notification if you turned them on.'
            : 'When the agent asks to pay above this grant’s approval threshold, the request shows up here.'}
        </EmptyState>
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
      <Banner tone="danger" title="Couldn’t read this approval request." detail={String(res.error)}>
        <Button variant="secondary" className="mt-2" onClick={res.reload}>
          Try again
        </Button>
      </Banner>
    )
  }
  if (!res.data) {
    return <EmptyState title="Request not found">This approval request no longer exists: requests are cleaned up a day after their deadline.</EmptyState>
  }
  return <RequestCard req={res.data.req} initial={res.data.outcome} focused onDecided={onDecided} />
}

const outcomeBanner: Record<Exclude<Outcome, 'pending'>, { tone: 'ok' | 'danger' | 'warn' | 'info'; title: string; body: string }> = {
  approved: {
    tone: 'ok',
    title: 'Approved, confirmed on chain.',
    body: 'The agent can now complete this payment.',
  },
  rejected: {
    tone: 'info',
    title: 'Rejected, confirmed on chain.',
    body: 'Nothing was paid, and this payment id can never be used again.',
  },
  expired: {
    tone: 'warn',
    title: 'This request expired.',
    body: 'The deadline passed before it was approved, so nothing was paid. The agent has to ask again.',
  },
  cancelled: {
    tone: 'info',
    title: 'The agent withdrew this request.',
    body: 'Nothing was paid.',
  },
  gone: {
    tone: 'info',
    title: 'This request no longer exists.',
    body: 'It was settled and cleaned up from the chain.',
  },
}

export function RequestCard({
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

  const labels: Labels = { me: address ?? '', agents: cfg?.agents }
  const left = countdown(req.deadline, now)
  const shown: Outcome = outcome === 'pending' && !left ? 'expired' : outcome
  const unknownApprover = !req.approver
  const wrongAccount = !unknownApprover && address !== req.approver
  const blocked = unknownApprover || wrongAccount
  const who = (a: string) => (a === address ? 'you' : <Address value={a} />)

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
      <Card
        className={cn('flex flex-col gap-5 transition', focused && 'border-accent/60 ring-1 ring-accent/30', shown !== 'pending' && 'opacity-95')}
        data-task={req.task}
      >
        <div className="flex flex-wrap items-center justify-between gap-3">
          <div className="flex items-center gap-3">
            <EventIcon
              kind={shown === 'approved' ? 'approved' : shown === 'rejected' ? 'rejected' : shown === 'pending' ? 'ask' : 'expired'}
              tone={shown === 'approved' ? 'ok' : shown === 'pending' ? 'warn' : 'neutral'}
            />
            <div>
              <p className="text-sm text-muted">
                {req.grant ? (
                  <Link to={'/grants/' + req.grant} className="hover:text-accent">
                    Grant #{req.grant}
                  </Link>
                ) : (
                  'Grant'
                )}{' '}
                · payment <span className="font-mono text-xs">{req.paymentId}</span>
              </p>
            </div>
          </div>
          {shown === 'pending' ? (
            <Pill tone={req.deadline - now < 120 ? 'danger' : 'warn'} dot>
              {left}
            </Pill>
          ) : (
            <Pill tone={shown === 'approved' ? 'ok' : 'neutral'}>{shown === 'gone' ? 'cleaned up' : shown}</Pill>
          )}
        </div>

        <div>
          <p className="text-4xl font-semibold tracking-tight tabular-nums">
            {toGnot(req.amount)}
            <span className="ml-1.5 text-lg font-medium text-muted">GNOT</span>
          </p>
          <p className="mt-1 flex flex-wrap items-center gap-1.5 text-sm text-muted">
            to{' '}
            {req.payee.startsWith('g1') && payeeLabel(req.payee, labels) !== 'you' ? (
              <Address value={req.payee} className="text-fg" />
            ) : (
              <span className="font-medium text-fg">{payeeLabel(req.payee, labels)}</span>
            )}
          </p>
        </div>

        <dl className="grid grid-cols-[max-content_1fr] gap-x-6 gap-y-2 border-t border-border pt-4 text-sm">
          {req.owner && (
            <>
              <dt className="text-muted">Owner</dt>
              <dd>{who(req.owner)}</dd>
            </>
          )}
          <dt className="text-muted">Agent</dt>
          <dd className="min-w-0">
            <Address value={req.agent} />
          </dd>
          <dt className="text-muted">Deadline</dt>
          <dd>{formatDateTime(req.deadline)}</dd>
          {req.approver && (
            <>
              <dt className="text-muted">Approver</dt>
              <dd>{who(req.approver)}</dd>
            </>
          )}
        </dl>

        {shown === 'pending' ? (
          <>
            {unknownApprover && (
              <Banner tone="warn" title="Couldn’t read who approves this request.">
                Reload the page to try again before approving or rejecting it.
              </Banner>
            )}
            {wrongAccount && (
              <Banner tone="warn" title={`This request is for ${shortAddress(req.approver)}.`}>
                Switch Adena to that account to approve or reject it.
              </Banner>
            )}
            <div className="flex flex-wrap gap-3">
              <SignButton state={choice === 'approve' ? tx.state : { phase: 'idle' }} disabled={busy(tx.state) || blocked} onClick={() => run(true)}>
                Approve
              </SignButton>
              <SignButton
                variant="secondary"
                className="text-danger"
                state={choice === 'reject' ? tx.state : { phase: 'idle' }}
                disabled={busy(tx.state) || blocked}
                onClick={() => run(false)}
              >
                Reject
              </SignButton>
            </div>
            <TxStatus state={tx.state} />
          </>
        ) : (
          <Banner tone={outcomeBanner[shown].tone} title={outcomeBanner[shown].title}>
            {outcomeBanner[shown].body}
          </Banner>
        )}
      </Card>
    </div>
  )
}
