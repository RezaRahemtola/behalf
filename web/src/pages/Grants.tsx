import { Link } from 'react-router'
import { useActivity, useLiveReload } from '../activity'
import { Avatar } from '../components/Avatar'
import { ConnectGate } from '../components/ConnectGate'
import { Banner } from '../components/Tx'
import { Box, Button, ButtonLink, Empty, Icon, PageHeader, Skeleton, Strip, Tag } from '../components/ui'
import { shortAddress } from '../lib/address'
import type { Api, Approval, Grant, SessionInfo } from '../lib/api'
import { cn } from '../lib/cn'
import { formatDate, parseStored, payeeLabel, type Labels, labelsFor } from '../lib/grantForm'
import { grantStatus, statusLabel } from '../lib/grants'
import { toGnot2 } from '../lib/units'
import { useLoad } from '../lib/useLoad'
import { useNow } from '../lib/useNow'
import { useWallet } from '../wallet'

export function Grants() {
  const { address } = useWallet()
  if (address) return <GrantList owner={address} />
  return (
    <>
      <PageHeader title="Grants" />
      <ConnectGate what="your grants">{null}</ConnectGate>
    </>
  )
}

const newGrant = (
  <ButtonLink to="/grants/new">
    <Icon name="plus" className="text-accent-fg" /> New grant
  </ButtonLink>
)

interface Listed {
  grants: Grant[] // newest first, sub-grants included
  sessions: SessionInfo[] | null // null when the read failed: no key tags then
}

// loadGrants reads every grant of owner and, for the key tags, its sessions.
async function loadGrants(api: Api, owner: string): Promise<Listed> {
  const { grants } = await api.grants(owner)
  const [read, sessions] = await Promise.all([
    Promise.all(grants.map((r) => api.grant(r.id))),
    api.sessions(owner).then((r) => r.sessions, () => null),
  ])
  return { grants: read.filter((g): g is Grant => g !== null).sort((a, b) => b.id - a.id), sessions }
}

const sum = (xs: number[]) => xs.reduce((s, x) => s + BigInt(x), 0n)

function GrantList({ owner }: { owner: string }) {
  const { api, cfg } = useWallet()
  const { approvals } = useActivity()
  const now = useNow(5000)
  const res = useLoad(owner, () => loadGrants(api, owner))
  useLiveReload(() => true, res.reload)
  const labels: Labels = labelsFor(owner, cfg)
  const grants = res.data?.grants ?? []
  const waiting = (approvals ?? []).filter((a) => a.deadline > now)
  const roots = grants.filter((g) => g.parent === 0)
  const open = grants.filter((g) => grantStatus(g) === 'active').length

  const header = <PageHeader title="Grants" actions={newGrant} />
  if (res.loading) {
    return (
      <>
        {header}
        <Box className="flex flex-col gap-4 p-4" aria-busy="true" aria-label="Loading grants">
          {[0, 1, 2].map((i) => (
            <Skeleton key={i} className="h-9 w-full" />
          ))}
        </Box>
      </>
    )
  }
  if (res.error && !res.data) {
    return (
      <>
        {header}
        <Banner tone="danger" title="Couldn’t load your grants." detail={String(res.error)}>
          <Button variant="secondary" className="mt-2" onClick={res.reload}>
            Try again
          </Button>
        </Banner>
      </>
    )
  }
  if (grants.length === 0) {
    return (
      <>
        {header}
        <Empty title="No grants">A grant sets what an agent may pay, to whom, and when it must ask you.</Empty>
      </>
    )
  }
  const ended = grants.length - open
  return (
    <>
      {header}
      <div className="mb-5 flex flex-wrap items-end justify-between gap-x-8 gap-y-3">
        <Strip
          items={[
            { label: 'In escrow', value: `${toGnot2(sum(roots.map((g) => g.free + g.held)))} GNOT` },
            { label: 'Paid', value: `${toGnot2(sum(roots.map((g) => g.paid)))} GNOT` },
            ...(waiting.length > 0 ? [{ label: 'Waiting for you', value: `${toGnot2(sum(waiting.map((a) => a.amount)))} GNOT` }] : []),
          ]}
        />
        <p className="text-sm text-muted">
          {open} open{ended > 0 && ` · ${ended} ended`}
        </p>
      </div>
      <Box className="hidden md:block">
        <table className="t">
          <thead>
            <tr>
              <th>Grant</th>
              <th>Agent</th>
              <th>Pays</th>
              <th>Ends</th>
              <th className="amt">Period cap</th>
              <th className="amt">Budget</th>
              <th className="amt">Left, GNOT</th>
            </tr>
          </thead>
          <tbody>
            {grants.map((g) => (
              <GrantRow key={g.id} g={g} labels={labels} waiting={waiting} sessions={res.data!.sessions} />
            ))}
          </tbody>
        </table>
      </Box>
      <ul className="border-t border-line md:hidden">
        {grants.map((g) => (
          <GrantItem key={g.id} g={g} labels={labels} waiting={waiting} sessions={res.data!.sessions} />
        ))}
      </ul>
    </>
  )
}

interface RowProps {
  g: Grant
  labels: Labels
  waiting: Approval[]
  sessions: SessionInfo[] | null
}

// facts is what one grant row shows, shared by the table and the phone list.
function facts({ g, labels, waiting, sessions }: RowProps, agentLabel?: string) {
  const rules = parseStored(g.rules)
  const status = grantStatus(g)
  const asks = waiting.filter((a) => a.grant === String(g.id)).length
  const keyExpired =
    status === 'active' && g.keyType === 'session' && sessions !== null && !sessions.some((s) => s.address === g.agent && !s.expired)
  const tag =
    status !== 'active' ? (
      <Tag tone={status === 'revoked' ? 'red' : 'neutral'}>{statusLabel[status]}</Tag>
    ) : asks > 0 ? (
      <Tag tone="amber">{asks} needs approval</Tag>
    ) : keyExpired ? (
      <Tag tone="amber">Key expired</Tag>
    ) : null
  const kind = g.parent !== 0 ? null : agentLabel ? 'Hosted agent' : g.keyType === 'session' ? 'Session key' : 'Own account'
  const payees = rules?.payees ?? []
  const pays = payees.length > 2 ? `${payees.length} payees` : payees.map((p) => payeeLabel(p, labels)).join(', ')
  const left = rules ? rules.budget - BigInt(g.spent) : 0n
  return { rules, status, tag, kind, pays, left: left > 0n ? left : 0n }
}

function GrantRow(p: RowProps) {
  const { cfg } = useWallet()
  const { g } = p
  const agentLabel = cfg?.bridgeAgents?.find((a) => a.address === g.agent)?.label
  const f = facts(p, agentLabel)
  const faded = f.status !== 'active'
  return (
    <tr className={cn(faded && 'text-muted')}>
      <td className="w-[72px]">
        <Link to={'/grants/' + g.id} className="link">
          #{g.id}
        </Link>
      </td>
      <td>
        <div className="flex items-center gap-2.5">
          <Avatar name={agentLabel} address={g.agent} />
          <div className="flex min-w-0 flex-col leading-5">
            <span className="flex flex-wrap items-center gap-2">
              <span className={cn(!faded && 'font-medium text-fg')}>{agentLabel ?? shortAddress(g.agent)}</span>
              {f.tag}
            </span>
            <small className="text-13 text-muted">
              {agentLabel && <>{shortAddress(g.agent)} · </>}
              {f.kind ?? (
                <>
                  Sub-grant of{' '}
                  <Link to={'/grants/' + g.parent} className="link">
                    #{g.parent}
                  </Link>
                </>
              )}
            </small>
          </div>
        </div>
      </td>
      <td>{f.pays}</td>
      <td className="whitespace-nowrap text-muted">{g.expires > 0 ? formatDate(g.expires) : '—'}</td>
      <td className="amt font-normal text-muted">{f.rules && f.rules.periodBudget > 0n ? `${toGnot2(f.rules.periodBudget)} / ${f.rules.period}` : '—'}</td>
      <td className="amt font-normal text-muted">{f.rules ? toGnot2(f.rules.budget) : '—'}</td>
      <td className={cn('amt', !faded && 'text-fg')}>{toGnot2(f.left)}</td>
    </tr>
  )
}

function GrantItem(p: RowProps) {
  const { cfg } = useWallet()
  const { g } = p
  const agentLabel = cfg?.bridgeAgents?.find((a) => a.address === g.agent)?.label
  const f = facts(p, agentLabel)
  return (
    <li className="relative grid grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-x-3 gap-y-0.5 border-b border-line py-3">
      <span className="row-span-2">
        <Avatar name={agentLabel} address={g.agent} />
      </span>
      <span className="flex min-w-0 flex-wrap items-center gap-2">
        <Link to={'/grants/' + g.id} className="truncate font-medium after:absolute after:inset-0">
          {agentLabel ?? shortAddress(g.agent)}
        </Link>
        {f.tag}
      </span>
      <span className="text-right font-medium">{toGnot2(f.left)}</span>
      <span className="truncate text-13 text-muted">
        <span className="text-accent">#{g.id}</span> · {f.pays}
      </span>
      <span className="text-right text-13 text-muted">left</span>
    </li>
  )
}
