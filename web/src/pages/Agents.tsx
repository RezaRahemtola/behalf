import { Link, useParams } from 'react-router'
import { Banner } from '../components/Tx'
import { Badge, Button, Card, EmptyState, PageHeader, Skeleton } from '../components/ui'
import { deniedReason } from '../lib/activity'
import { shortAddress } from '../lib/address'
import type { AgentStats, DirectoryAgent, PayingAgent } from '../lib/api'
import { cn } from '../lib/cn'
import { toGnot } from '../lib/units'
import { useLoad } from '../lib/useLoad'
import { useWallet } from '../wallet'

export function Agents() {
  const { name } = useParams()
  const { api } = useWallet()
  const res = useLoad('agents', () => api.agents())
  if (res.loading) {
    return (
      <>
        <PageHeader title="Agents" subtitle="Realm agents this bridge serves over A2A, with their on-chain track record." />
        <div className="grid gap-4 md:grid-cols-2" aria-busy="true" aria-label="Loading agents">
          {[0, 1].map((i) => (
            <Card key={i} className="flex flex-col gap-4">
              <Skeleton className="h-5 w-32" />
              <Skeleton className="h-4 w-3/4" />
              <Skeleton className="h-16 w-full" />
            </Card>
          ))}
        </div>
      </>
    )
  }
  if (!res.data) {
    return (
      <>
        <PageHeader title="Agents" />
        <Banner tone="danger" title="Couldn’t load the agents." detail={String(res.error)}>
          <Button variant="secondary" className="mt-2" onClick={res.reload}>
            Try again
          </Button>
        </Banner>
      </>
    )
  }
  const agents = res.data.agents
  if (name) {
    const a = agents.find((x) => x.name === name)
    return a ? (
      <AgentDetail agent={a} />
    ) : (
      <>
        <PageHeader title="Agents" />
        <EmptyState title="No such agent">
          This bridge serves no agent named {name}. <Link to="/agents" className="text-accent hover:underline">See all agents</Link>.
        </EmptyState>
      </>
    )
  }
  const payers = res.data.bridgeAgents ?? []
  return (
    <>
      <PageHeader title="Agents" subtitle="Realm agents this bridge serves over A2A, with their on-chain track record." />
      {agents.length === 0 ? (
        <EmptyState title="No agents">This bridge serves no realm agents.</EmptyState>
      ) : (
        <ul className="grid gap-4 md:grid-cols-2">
          {agents.map((a) => (
            <li key={a.name}>
              <AgentCard agent={a} />
            </li>
          ))}
        </ul>
      )}
      {payers.length > 0 && (
        <>
          <h2 className="mt-10 mb-1 text-lg font-semibold">Agents that pay</h2>
          <p className="mb-4 text-sm text-muted">Run by this bridge with a session key an owner gives it; every payment they try is counted on chain.</p>
          <ul className="grid gap-4 md:grid-cols-2">
            {payers.map((p) => (
              <li key={p.name}>
                <PayerCard agent={p} />
              </li>
            ))}
          </ul>
        </>
      )}
    </>
  )
}

function PayerCard({ agent: p }: { agent: PayingAgent }) {
  const { address } = useWallet()
  const reasons = p.stats ? Object.entries(p.stats.deniedByReason).sort((x, y) => y[1] - x[1]) : []
  return (
    <Card className="flex h-full flex-col gap-4">
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <h3 className="text-lg font-semibold">{p.label}</h3>
          <p className="text-sm text-muted">
            {p.address ? (
              <>
                key <span className="font-mono">{shortAddress(p.address)}</span>
                {p.master && <> · works for {p.master === address ? 'you' : shortAddress(p.master)}</>}
              </>
            ) : (
              'No key yet: free for an owner to give it one'
            )}
          </p>
        </div>
        <Badge tone={p.address ? 'ok' : 'neutral'}>{p.address ? 'Bound' : 'Free'}</Badge>
      </div>
      {p.address && <TrackSummary stats={p.stats} />}
      {reasons.length > 0 && (
        <ul className="flex flex-col gap-1 text-sm" aria-label="Refusals by reason">
          {reasons.map(([r, n]) => (
            <li key={r} className="flex justify-between gap-4">
              <span className="text-danger">{deniedReason(r)}</span>
              <span className="tabular-nums">{n}</span>
            </li>
          ))}
        </ul>
      )}
      {p.profile && (
        <div className="mt-auto border-t border-border pt-3 text-sm">
          <a href={p.profile} className="text-accent hover:underline" target="_blank" rel="noopener noreferrer">
            Track record on gnoweb
          </a>
        </div>
      )}
    </Card>
  )
}

// prose shows ugnot amounts in a card's text as GNOT.
const prose = (t: string) => t.replace(/\b(\d+) ugnot\b/g, (_, n: string) => toGnot(n) + ' GNOT')

// title is the card's name, capitalized, else the agent's.
const title = (a: DirectoryAgent) => {
  const t = a.title || a.name
  return t.charAt(0).toUpperCase() + t.slice(1)
}

function Price({ agent }: { agent: DirectoryAgent }) {
  if (!agent.paid) return <Badge tone="ok">Free</Badge>
  if (agent.price === null) return <Badge tone="accent">Paid</Badge>
  return (
    <span className="shrink-0 text-right whitespace-nowrap">
      <span className="text-lg font-semibold tabular-nums">{toGnot(agent.price)}</span>
      <span className="ml-1 text-xs text-muted">GNOT / task</span>
    </span>
  )
}

function AgentCard({ agent: a }: { agent: DirectoryAgent }) {
  return (
    <Card className="relative flex h-full flex-col gap-4 transition hover:border-muted">
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <h2 className="text-lg font-semibold">
            <Link to={'/agents/' + a.name} className="after:absolute after:inset-0 after:rounded-card">
              {title(a)}
            </Link>
          </h2>
          <p className="truncate font-mono text-xs text-muted" title={a.realm}>
            {a.realm}
          </p>
        </div>
        <Price agent={a} />
      </div>
      {a.description && <p className="line-clamp-3 text-sm text-muted">{prose(a.description)}</p>}
      {a.skills.length > 0 && (
        <ul className="flex flex-wrap gap-1.5" aria-label="Skills">
          {a.skills.map((s) => (
            <li key={s.id} className="rounded-full border border-border px-2.5 py-0.5 text-xs" title={s.description}>
              {s.name || s.id}
            </li>
          ))}
        </ul>
      )}
      <TrackSummary stats={a.stats} />
      <Links agent={a} className="relative z-[1] mt-auto" />
    </Card>
  )
}

function Stat({ label, value, tone }: { label: string; value: string; tone?: string }) {
  return (
    <div className="flex flex-col">
      <dt className="text-xs text-muted">{label}</dt>
      <dd className={cn('text-sm font-medium tabular-nums', tone)}>{value}</dd>
    </div>
  )
}

const gnot = (v: number) => toGnot(v) + ' GNOT'

function TrackSummary({ stats: s }: { stats: AgentStats | null }) {
  if (!s) return <p className="rounded-lg bg-surface-2 px-3 py-2 text-xs text-muted">No track record on chain yet.</p>
  return (
    <dl className="grid grid-cols-4 gap-2 rounded-lg bg-surface-2 px-3 py-2" aria-label="Track record">
      <Stat label="Actions" value={String(s.actions)} />
      <Stat label="Paid out" value={gnot(s.volume)} />
      <Stat label="Earned" value={gnot(s.earnedVolume)} tone="text-ok" />
      <Stat label="Refused" value={String(s.denied)} tone={s.denied > 0 ? 'text-danger' : ''} />
    </dl>
  )
}

function Links({ agent: a, className }: { agent: DirectoryAgent; className?: string }) {
  const link = 'text-accent hover:underline'
  return (
    <div className={cn('flex flex-wrap gap-x-4 gap-y-1 border-t border-border pt-3 text-sm', className)}>
      <a href={a.card} className={link} target="_blank" rel="noopener noreferrer">
        Agent card
      </a>
      {a.profile && (
        <a href={a.profile} className={link} target="_blank" rel="noopener noreferrer">
          Track record on gnoweb
        </a>
      )}
      <a href={a.gnoweb} className={link} target="_blank" rel="noopener noreferrer">
        Realm
      </a>
      {a.registration && (
        <a href={a.registration} className={link} target="_blank" rel="noopener noreferrer">
          ERC-8004 registration
        </a>
      )}
    </div>
  )
}

function AgentDetail({ agent: a }: { agent: DirectoryAgent }) {
  const s = a.stats
  const reasons = s ? Object.entries(s.deniedByReason).sort((x, y) => y[1] - x[1]) : []
  return (
    <>
      <Link to="/agents" className="mb-4 inline-block text-sm text-muted hover:text-fg">
        ← All agents
      </Link>
      <div className="mb-8 flex flex-wrap items-start justify-between gap-4">
        <div className="min-w-0">
          <h1 className="text-2xl font-semibold tracking-tight">{title(a)}</h1>
          <p className="mt-1 font-mono text-xs break-all text-muted">{a.realm}</p>
          {a.version && <p className="mt-1 text-xs text-muted">Card version {a.version}</p>}
        </div>
        <Price agent={a} />
      </div>
      <div className="flex flex-col gap-4">
        {a.description && (
          <Card>
            <p className="text-sm">{prose(a.description)}</p>
          </Card>
        )}
        <Card className="flex flex-col gap-4">
          <h2 className="font-semibold">Track record</h2>
          {!s ? (
            <p className="text-sm text-muted">No track record on chain yet: r/agents has nothing for this realm.</p>
          ) : (
            <>
              <dl className="grid grid-cols-2 gap-4 sm:grid-cols-4">
                <Stat label="Actions" value={String(s.actions)} />
                <Stat label="Paid out" value={gnot(s.volume)} />
                <Stat label="Earned" value={`${gnot(s.earnedVolume)} (${s.earned})`} tone="text-ok" />
                <Stat label="Counterparties paid" value={String(s.distinctCounterparties)} />
                <Stat label="Captured" value={String(s.captured)} />
                <Stat label="Voided" value={String(s.voided)} />
                <Stat label="Reclaimed" value={String(s.reclaimed)} />
                <Stat label="Approved / rejected" value={`${s.approved} / ${s.rejected}`} />
              </dl>
              <div>
                <h3 className="mb-2 text-sm font-medium">Refusals by reason</h3>
                {reasons.length === 0 ? (
                  <p className="text-sm text-muted">None.</p>
                ) : (
                  <ul className="flex flex-col gap-1 text-sm">
                    {reasons.map(([r, n]) => (
                      <li key={r} className="flex justify-between gap-4">
                        <span className="text-danger">{deniedReason(r)}</span>
                        <span className="tabular-nums">{n}</span>
                      </li>
                    ))}
                  </ul>
                )}
              </div>
              <p className="text-xs text-muted">
                Counted on chain by r/agents from every Behalf payment{s.registered ? '; the agent is registered there' : ''}.
              </p>
            </>
          )}
        </Card>
        {a.skills.length > 0 && (
          <Card className="flex flex-col gap-4">
            <h2 className="font-semibold">Skills</h2>
            <ul className="flex flex-col gap-4">
              {a.skills.map((sk) => (
                <li key={sk.id} className="flex flex-col gap-1">
                  <p className="text-sm font-medium">
                    {sk.name || sk.id} <span className="font-mono text-xs text-muted">{sk.id}</span>
                  </p>
                  {sk.description && <p className="text-sm text-muted">{sk.description}</p>}
                  {sk.tags.length > 0 && (
                    <p className="flex flex-wrap gap-1.5">
                      {sk.tags.map((t) => (
                        <span key={t} className="rounded-full border border-border px-2 py-0.5 text-xs text-muted">
                          {t}
                        </span>
                      ))}
                    </p>
                  )}
                  {sk.examples && sk.examples.length > 0 && <p className="text-xs text-muted">e.g. “{sk.examples[0]}”</p>}
                </li>
              ))}
            </ul>
          </Card>
        )}
        {a.paid && (a.payUrl || a.mppUrl) && (
          <Card className="flex flex-col gap-3">
            <h2 className="font-semibold">How it gets paid</h2>
            <p className="text-sm text-muted">
              A task answers “input required” with its price; the client pays it as a Behalf hold from its grant, captured when the answer is
              delivered with a signed receipt.
            </p>
            <dl className="grid grid-cols-[max-content_1fr] gap-x-6 gap-y-2 text-sm">
              {a.payUrl && (
                <>
                  <dt className="text-muted">x402 (auth-capture)</dt>
                  <dd className="font-mono text-xs break-all">{a.payUrl}/&lt;task&gt;</dd>
                </>
              )}
              {a.mppUrl && (
                <>
                  <dt className="text-muted">MPP (gno charge)</dt>
                  <dd className="font-mono text-xs break-all">{a.mppUrl}/&lt;task&gt;</dd>
                </>
              )}
            </dl>
          </Card>
        )}
        <Links agent={a} />
      </div>
    </>
  )
}
