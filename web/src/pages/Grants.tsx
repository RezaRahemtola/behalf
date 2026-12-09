import { Link } from 'react-router'
import { useLiveReload } from '../activity'
import { Avatar } from '../components/Avatar'
import { Bar, periodLabel } from '../components/Bar'
import { ConnectGate } from '../components/ConnectGate'
import { Address } from '../components/Copy'
import { Banner } from '../components/Tx'
import { Box, Button, ButtonLink, Empty, Icon, PageHeader, Skeleton, Tag } from '../components/ui'
import { formatDate, parseStored } from '../lib/grantForm'
import { grantStatus, loadRoots, statusLabel, type RootGrant } from '../lib/grants'
import { toGnot, toGnot2 } from '../lib/units'
import { useLoad } from '../lib/useLoad'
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

// summary is the page meta: active count, then what was paid and is held.
function summary(roots: RootGrant[]): string {
  const active = roots.filter((r) => grantStatus(r.grant) === 'active')
  const paid = roots.reduce((s, r) => s + BigInt(r.grant.paid), 0n)
  const held = roots.reduce((s, r) => s + BigInt(r.grant.held), 0n)
  return [`${active.length} active`, paid > 0n && `${toGnot(paid)} GNOT paid`, held > 0n && `${toGnot(held)} GNOT held`].filter(Boolean).join(' · ')
}

function GrantList({ owner }: { owner: string }) {
  const { api } = useWallet()
  const res = useLoad(owner, () => loadRoots(api, owner))
  useLiveReload(() => true, res.reload)
  const roots = res.data ?? []
  const header = <PageHeader title="Grants" meta={roots.length > 0 ? summary(roots) : undefined} actions={newGrant} />

  if (res.loading) {
    return (
      <>
        {header}
        <div className="grid grid-cols-[minmax(0,1fr)] gap-4 md:grid-cols-2" aria-busy="true" aria-label="Loading grants">
          {[0, 1].map((i) => (
            <Box key={i} className="flex flex-col gap-4 p-4">
              <Skeleton className="h-5 w-32" />
              <Skeleton className="h-2 w-full" />
              <Skeleton className="h-2 w-full" />
              <Skeleton className="h-10 w-full" />
            </Box>
          ))}
        </div>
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
  if (roots.length === 0) {
    return (
      <>
        {header}
        <Empty title="No grants">A grant sets what an agent may pay, to whom, and when it must ask you.</Empty>
      </>
    )
  }
  return (
    <>
      {header}
      <ul className="grid grid-cols-[minmax(0,1fr)] gap-4 md:grid-cols-2">
        {roots.map((r) => (
          <li key={r.grant.id}>
            <GrantCard root={r} />
          </li>
        ))}
      </ul>
    </>
  )
}

function Money({ label, value }: { label: string; value: number }) {
  return (
    <div className="flex flex-col">
      <dt className="text-13 text-muted">{label}</dt>
      <dd className="font-medium">{value > 0 ? toGnot2(value) : '0'}</dd>
    </div>
  )
}

export function GrantCard({ root }: { root: RootGrant }) {
  const g = root.grant
  const rules = parseStored(g.rules)
  const status = grantStatus(g)
  const { cfg } = useWallet()
  const agent = cfg?.bridgeAgents?.find((a) => a.address === g.agent)?.label
  return (
    <Box className="relative flex h-full flex-col gap-4 p-4">
      <div className="flex items-center gap-2.5">
        <Avatar name={agent} address={g.agent} />
        <div className="flex min-w-0 flex-1 flex-col leading-5">
          <span className="flex flex-wrap items-center gap-2">
            <Link to={'/grants/' + g.id} className="link font-medium after:absolute after:inset-0 after:rounded-md">
              Grant #{g.id}
            </Link>
            {status !== 'active' && <Tag tone={status === 'revoked' ? 'red' : 'neutral'}>{statusLabel[status]}</Tag>}
            {g.ap2Mandate && <Tag>AP2</Tag>}
          </span>
          <span className="relative z-[1] text-13 text-muted">
            <Address value={g.agent} />
          </span>
        </div>
        <span className="self-start text-13 whitespace-nowrap text-muted">
          {g.expires > 0 ? (status === 'expired' ? 'Ended ' : 'Ends ') + formatDate(g.expires) : 'No end date'}
        </span>
      </div>
      {rules && (
        <div className="flex flex-col gap-3">
          <Bar label="Budget" used={BigInt(g.spent)} limit={rules.budget} />
          {rules.periodBudget > 0n && <Bar label={periodLabel[rules.period]} used={BigInt(g.periodSpent)} limit={rules.periodBudget} />}
        </div>
      )}
      <dl className="grid grid-cols-4 gap-2 border-t border-line pt-3" aria-label="GNOT">
        <Money label="Deposit" value={g.deposit} />
        <Money label="Paid" value={g.paid} />
        <Money label="Held" value={g.held} />
        <Money label="Free" value={g.free} />
      </dl>
      {root.descendants > 0 && (
        <p className="mt-auto text-13 text-muted">{root.descendants === 1 ? '1 sub-grant' : `${root.descendants} sub-grants`}</p>
      )}
    </Box>
  )
}
