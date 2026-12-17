import { Link, useParams } from 'react-router'
import { Banner } from '../components/Tx'
import { Avatar } from '../components/Avatar'
import { Box, Button, Empty, PageHeader, SectionHead, Skeleton, Tag } from '../components/ui'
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
  const cfg = useLoad('config', () => api.config())
  if (res.loading) {
    return (
      <>
        <PageHeader title="Agents" meta="Services your agents can pay, with their on-chain record." />
        <div className="grid grid-cols-[minmax(0,1fr)] gap-4 md:grid-cols-2" aria-busy="true" aria-label="Loading agents">
          {[0, 1].map((i) => (
            <Box key={i} className="flex flex-col gap-4 p-4">
              <Skeleton className="h-5 w-32" />
              <Skeleton className="h-4 w-3/4" />
              <Skeleton className="h-16 w-full" />
            </Box>
          ))}
        </div>
      </>
    )
  }
  if (!res.data) {
    return (
      <>
        <PageHeader title="Agents" />
        <Banner tone="danger" title="Couldn’t load agents" detail={String(res.error)}>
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
        <Empty
          title={`No agent named ${name}`}
          action={
            <Link to="/agents" className="link">
              All agents
            </Link>
          }
        />
      </>
    )
  }
  const payers = res.data.bridgeAgents ?? []
  return (
    <>
      <PageHeader title="Agents" meta="Services your agents can pay, with their on-chain record." />
      {agents.length === 0 ? (
        <Empty>No services on this bridge.</Empty>
      ) : (
        <ul className="grid grid-cols-[minmax(0,1fr)] gap-4 md:grid-cols-2">
          {agents.map((a) => (
            <li key={a.name}>
              <AgentCard agent={a} />
            </li>
          ))}
        </ul>
      )}
      {payers.length > 0 && (
        <>
          <SectionHead title="Hosted agents" className="mt-8" />
          <ul className="grid grid-cols-[minmax(0,1fr)] gap-4 md:grid-cols-2">
            {payers.map((p) => (
              <li key={p.name}>
                <PayerCard agent={p} keys={cfg.data?.bridgeAgents?.find((b) => b.name === p.name)?.keys ?? []} />
              </li>
            ))}
          </ul>
        </>
      )}
    </>
  )
}

// keys: every key a per-owner agent holds; its PayingAgent carries none.
function PayerCard({ agent: p, keys }: { agent: PayingAgent; keys: string[] }) {
  const { address } = useWallet()
  const reasons = p.stats ? Object.entries(p.stats.deniedByReason).sort((x, y) => y[1] - x[1]) : []
  return (
    <Box className="flex h-full flex-col gap-4 p-4">
      <div className="flex items-center gap-2.5">
        <Avatar name={p.label} />
        <div className="min-w-0 flex-1 leading-5">
          <div className="flex flex-wrap items-center gap-2">
            <h3 className="font-medium">{p.label}</h3>
            <Tag>{p.address || keys.length > 0 ? 'In use' : 'Available'}</Tag>
          </div>
          <p className="text-13 text-muted">
            {p.address ? (
              <>
                key {shortAddress(p.address)}
                {p.master && <> · works for {p.master === address ? 'you' : shortAddress(p.master)}</>}
              </>
            ) : keys.length > 0 ? (
              keys.length === 1 ? `key ${shortAddress(keys[0]!)}` : `${keys.length} keys`
            ) : (
              'No key yet'
            )}
          </p>
        </div>
      </div>
      {(p.address || p.stats) && <TrackSummary stats={p.stats} />}
      {reasons.length > 0 && (
        <ul className="flex flex-col gap-1 text-sm" aria-label="Blocked, by reason">
          {reasons.map(([r, n]) => (
            <li key={r} className="flex justify-between gap-4">
              <span className="text-danger">{deniedReason(r)}</span>
              <span>{n}</span>
            </li>
          ))}
        </ul>
      )}
      {p.profile && (
        <div className="mt-auto border-t border-line pt-3 text-sm">
          <a href={p.profile} className="link" target="_blank" rel="noopener noreferrer">
            Record on gnoweb
          </a>
        </div>
      )}
    </Box>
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
  if (!agent.paid) return <span className="shrink-0 text-muted">Free</span>
  if (agent.price === null) return <span className="shrink-0 text-muted">Paid</span>
  return (
    <span className="shrink-0 text-right whitespace-nowrap">
      <span className="font-medium">{toGnot(agent.price)}</span>
      <span className="ml-1 text-13 text-muted">GNOT / task</span>
    </span>
  )
}

function AgentCard({ agent: a }: { agent: DirectoryAgent }) {
  return (
    <Box className="relative flex h-full flex-col gap-4 p-4">
      <div className="flex items-center gap-2.5">
        <Avatar name={title(a)} />
        <div className="min-w-0 flex-1 leading-5">
          <h2 className="font-medium">
            <Link to={'/agents/' + a.name} className="after:absolute after:inset-0 after:rounded-md hover:text-accent">
              {title(a)}
            </Link>
          </h2>
          <p className="truncate text-13 text-muted" title={a.realm}>
            {a.realm}
          </p>
        </div>
        <Price agent={a} />
      </div>
      {a.description && <p className="line-clamp-3 text-muted">{prose(a.description)}</p>}
      {a.skills.length > 0 && (
        <ul className="flex flex-wrap gap-1.5" aria-label="Skills">
          {a.skills.map((s) => (
            <li key={s.id} title={s.description}>
              <Tag>{s.name || s.id}</Tag>
            </li>
          ))}
        </ul>
      )}
      <ServiceSummary agent={a} />
      <Links agent={a} className="relative z-[1] mt-auto" />
    </Box>
  )
}

function Stat({ label, value, tone, hint }: { label: string; value: string; tone?: string; hint?: string }) {
  return (
    <div className="flex flex-col">
      <dt className="text-13 text-muted">{label}</dt>
      <dd className={cn('font-medium', tone)}>
        {value}
        {hint && <span className="block text-13 font-normal text-muted">{hint}</span>}
      </dd>
    </div>
  )
}

const gnot = (v: number) => toGnot(v) + ' GNOT'

function TrackSummary({ stats: s }: { stats: AgentStats | null }) {
  if (!s) return <p className="text-13 text-muted">No on-chain record yet</p>
  return (
    <dl className="grid grid-cols-4 gap-2 border-t border-line pt-3" aria-label="Track record">
      <Stat label="Actions" value={String(s.actions)} />
      <Stat label="Paid" value={gnot(s.volume)} />
      <Stat label="Earned" value={gnot(s.earnedVolume)} />
      <Stat label="Blocked" value={String(s.denied)} tone={s.denied > 0 ? 'text-danger' : ''} />
    </dl>
  )
}

// ServiceSummary is a service's record: the tasks it handled and what it
// earned; payer-side stats only when non-zero.
function ServiceSummary({ agent: a }: { agent: DirectoryAgent }) {
  const s = a.stats
  const t = a.tasks
  if (!s && !t) return <p className="text-13 text-muted">No on-chain record yet</p>
  return (
    <dl className="grid grid-cols-4 gap-2 border-t border-line pt-3" aria-label="Track record">
      <Stat label="Tasks" value={t ? String(t.total) : '–'} hint={t && t.total > 0 ? `${t.completed} completed` : undefined} />
      <Stat label="Earned" value={gnot(s?.earnedVolume ?? 0)} />
      {s && s.volume > 0 && <Stat label="Paid" value={gnot(s.volume)} />}
      {s && s.denied > 0 && <Stat label="Blocked" value={String(s.denied)} tone="text-danger" />}
    </dl>
  )
}

function Links({ agent: a, className }: { agent: DirectoryAgent; className?: string }) {
  const link = 'link'
  return (
    <div className={cn('flex flex-wrap gap-x-4 gap-y-1 border-t border-line pt-3 text-sm', className)}>
      <a href={a.card} className={link} target="_blank" rel="noopener noreferrer">
        A2A card
      </a>
      {a.profile && (
        <a href={a.profile} className={link} target="_blank" rel="noopener noreferrer">
          Record on gnoweb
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
      <div className="mb-1.5 flex items-center gap-1.5 text-sm text-muted">
        <Link to="/agents" className="link">
          Agents
        </Link>
        <span aria-hidden>›</span>
      </div>
      <PageHeader title={title(a)} meta={<span className="break-all">{a.realm}{a.version && ' · v' + a.version}</span>} actions={<Price agent={a} />} />
      <div className="flex flex-col gap-8">
        {a.description && <p>{prose(a.description)}</p>}
        <section>
          <SectionHead title="Track record" />
          {!s ? (
            <p className="text-muted">No on-chain record yet</p>
          ) : (
            <div className="flex flex-col gap-4">
              <dl className="grid grid-cols-2 gap-4 sm:grid-cols-4">
                {a.tasks && <Stat label="Tasks" value={String(a.tasks.total)} hint={`${a.tasks.completed} completed · ${a.tasks.failed + a.tasks.canceled + a.tasks.rejected} failed · ${a.tasks.open} open`} />}
                <Stat label="Actions" value={String(s.actions)} />
                <Stat label="Paid" value={gnot(s.volume)} />
                <Stat label="Earned" value={`${gnot(s.earnedVolume)} (${s.earned})`} />
                <Stat label="Payees" value={String(s.distinctCounterparties)} />
                <Stat label="Payments paid" value={String(s.captured)} />
                <Stat label="Voided" value={String(s.voided)} />
                <Stat label="Reclaimed" value={String(s.reclaimed)} />
                <Stat label="Approved / rejected" value={`${s.approved} / ${s.rejected}`} />
              </dl>
              <div>
                <h3 className="mb-2 text-sm font-medium">Blocked, by reason</h3>
                {reasons.length === 0 ? (
                  <p className="text-sm text-muted">None</p>
                ) : (
                  <ul className="flex flex-col gap-1 text-sm">
                    {reasons.map(([r, n]) => (
                      <li key={r} className="flex justify-between gap-4">
                        <span className="text-danger">{deniedReason(r)}</span>
                        <span>{n}</span>
                      </li>
                    ))}
                  </ul>
                )}
              </div>
              <p className="text-13 text-muted">Counted by r/agents on every Behalf payment{s.registered ? ' · Registered' : ''}</p>
            </div>
          )}
        </section>
        {a.skills.length > 0 && (
          <section>
            <SectionHead title="Skills" />
            <ul className="flex flex-col divide-y divide-line border-t border-line">
              {a.skills.map((sk) => (
                <li key={sk.id} className="flex flex-col gap-1 py-3">
                  <p className="font-medium">
                    {sk.name || sk.id} <span className="text-13 font-normal text-muted">{sk.id}</span>
                  </p>
                  {sk.description && <p className="text-muted">{sk.description}</p>}
                  {sk.tags.length > 0 && (
                    <p className="flex flex-wrap gap-1.5">
                      {sk.tags.map((t) => (
                        <Tag key={t}>{t}</Tag>
                      ))}
                    </p>
                  )}
                  {sk.examples && sk.examples.length > 0 && <p className="text-13 text-muted">e.g. “{sk.examples[0]}”</p>}
                </li>
              ))}
            </ul>
          </section>
        )}
        {a.paid && (a.payUrl || a.mppUrl) && (
          <section className="flex flex-col gap-3">
            <SectionHead title="Payment" className="mb-0" />
            <p className="text-muted">Price quoted per task. Paid as a hold from the caller’s grant, captured on delivery with a signed receipt.</p>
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
          </section>
        )}
        <Links agent={a} />
      </div>
    </>
  )
}
