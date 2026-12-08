import { Link } from 'react-router'
import { useLiveReload } from '../activity'
import { Bar } from '../components/Bar'
import { ConnectGate } from '../components/ConnectGate'
import { Address } from '../components/Copy'
import { Banner } from '../components/Tx'
import { Badge, Button, Card, EmptyState, PageHeader, Skeleton } from '../components/ui'
import { formatDate, headline, parseStored, type Labels } from '../lib/grantForm'
import { grantStatus, loadRoots, statusLabel, statusTone, type RootGrant } from '../lib/grants'
import { toGnot } from '../lib/units'
import { useLoad } from '../lib/useLoad'
import { useWallet } from '../wallet'

const newLink = 'inline-flex items-center gap-2 rounded-lg bg-accent px-4 py-2 text-sm font-semibold text-accent-fg hover:brightness-110'

export function Grants() {
  const { address } = useWallet()
  return (
    <>
      <div className="mb-8 flex flex-wrap items-end justify-between gap-4">
        <PageHeader title="Your grants" subtitle="What each agent may spend, and what it has spent." />
        {address && (
          <Link to="/grants/new" className={newLink + ' mb-8'}>
            <span aria-hidden>+</span> New grant
          </Link>
        )}
      </div>
      <ConnectGate what="your grants">
        <GrantList owner={address!} />
      </ConnectGate>
    </>
  )
}

function GrantList({ owner }: { owner: string }) {
  const { api, cfg } = useWallet()
  const res = useLoad(owner, () => loadRoots(api, owner))
  useLiveReload(() => true, res.reload)
  const labels: Labels = { me: owner, agents: cfg?.agents }

  if (res.loading) {
    return (
      <div className="grid gap-4 md:grid-cols-2" aria-busy="true" aria-label="Loading grants">
        {[0, 1].map((i) => (
          <Card key={i} className="flex flex-col gap-4">
            <Skeleton className="h-5 w-32" />
            <Skeleton className="h-4 w-3/4" />
            <Skeleton className="h-2 w-full" />
            <Skeleton className="h-2 w-full" />
            <Skeleton className="h-10 w-full" />
          </Card>
        ))}
      </div>
    )
  }
  if (res.error && !res.data) {
    return (
      <Banner tone="danger" title="Couldn’t load your grants." detail={String(res.error)}>
        <Button variant="secondary" className="mt-2" onClick={res.reload}>
          Try again
        </Button>
      </Banner>
    )
  }
  const roots = res.data ?? []
  if (roots.length === 0) {
    return (
      <EmptyState
        title="No grants yet"
        action={
          <Link to="/grants/new" className={newLink}>
            Open your first grant
          </Link>
        }
      >
        A grant gives an agent a budget and rules it can’t break: who it may pay, how much, and when it must ask you.
      </EmptyState>
    )
  }
  return (
    <ul className="grid gap-4 md:grid-cols-2">
      {roots.map((r) => (
        <li key={r.grant.id}>
          <GrantCard root={r} labels={labels} />
        </li>
      ))}
    </ul>
  )
}

function Money({ label, value, tone }: { label: string; value: number; tone?: string }) {
  return (
    <div className="flex flex-col">
      <dt className="text-xs text-muted">{label}</dt>
      <dd className={'text-sm font-medium tabular-nums ' + (tone ?? '')}>
        {toGnot(value)}
        <span className="ml-0.5 text-[0.65rem] font-normal text-muted">GNOT</span>
      </dd>
    </div>
  )
}

export function GrantCard({ root, labels }: { root: RootGrant; labels: Labels }) {
  const g = root.grant
  const rules = parseStored(g.rules)
  const status = grantStatus(g)
  return (
    <Card className="relative flex h-full flex-col gap-4 transition hover:border-muted">
      <div className="flex items-start justify-between gap-3">
        <div className="flex min-w-0 flex-col gap-1">
          <h2 className="text-lg font-semibold">
            <Link to={'/grants/' + g.id} className="after:absolute after:inset-0 after:rounded-card">
              Grant #{g.id}
            </Link>
          </h2>
          <span className="relative z-[1] flex items-center gap-2 text-sm text-muted">
            Agent <Address value={g.agent} />
          </span>
        </div>
        <div className="flex flex-col items-end gap-1">
          <Badge tone={statusTone[status]}>{statusLabel[status]}</Badge>
          {g.ap2Mandate && <Badge tone="accent">AP2</Badge>}
        </div>
      </div>
      {rules && <p className="text-sm text-balance text-muted">{headline(rules, g.approver, labels)}</p>}
      {rules && (
        <div className="flex flex-col gap-3">
          <Bar label="Budget spent" used={BigInt(g.spent)} limit={rules.budget} />
          {rules.periodBudget > 0n && <Bar label={`This ${rules.period}`} used={BigInt(g.periodSpent)} limit={rules.periodBudget} />}
        </div>
      )}
      <dl className="grid grid-cols-4 gap-2 rounded-lg bg-surface-2 px-3 py-2">
        <Money label="Deposit" value={g.deposit} />
        <Money label="Paid" value={g.paid} />
        <Money label="Held" value={g.held} tone={g.held > 0 ? 'text-warn' : ''} />
        <Money label="Free" value={g.free} tone="text-ok" />
      </dl>
      <div className="mt-auto flex items-center justify-between text-xs text-muted">
        <span>
          {root.descendants === 0 ? 'No sub-grants' : root.descendants === 1 ? '1 sub-grant' : `${root.descendants} sub-grants`}
        </span>
        <span>{g.expires > 0 ? (status === 'expired' ? 'Ended ' : 'Ends ') + formatDate(g.expires) : 'No end date'}</span>
      </div>
    </Card>
  )
}
