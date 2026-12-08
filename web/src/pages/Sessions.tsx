import { ConnectGate } from '../components/ConnectGate'
import { SessionCount, SessionList } from '../components/SessionList'
import { Banner } from '../components/Tx'
import { Button, Card, PageHeader, Skeleton } from '../components/ui'
import type { Api, Grant } from '../lib/api'
import { MAX_SESSIONS } from '../lib/bridge'
import { grantStatus } from '../lib/grants'
import { useLoad } from '../lib/useLoad'
import { useWallet } from '../wallet'

export function Sessions() {
  return (
    <>
      <PageHeader title="Session keys" subtitle="The keys your agents sign with: each limited to Behalf realms, a spend allowance and an end date." />
      <ConnectGate what="session keys">
        <SessionsBody />
      </ConnectGate>
    </>
  )
}

// grantsByAgent maps each agent address to owner's active grants naming it.
export async function grantsByAgent(api: Api, owner: string): Promise<Map<string, number[]>> {
  const { grants } = await api.grants(owner)
  const read = await Promise.all(grants.map((r) => api.grant(r.id)))
  const out = new Map<string, number[]>()
  for (const g of read.filter((x): x is Grant => x !== null && x.owner === owner && grantStatus(x) === 'active')) {
    out.set(g.agent, [...(out.get(g.agent) ?? []), g.id])
  }
  return out
}

function SessionsBody() {
  const { api, address } = useWallet()
  const sess = useLoad(address, async () => (await api.sessions(address!)).sessions)
  // The grant names are a nicety: the list works without them.
  const grants = useLoad(address, () => grantsByAgent(api, address!).catch(() => undefined))
  const reload = () => {
    sess.reload()
    grants.reload()
  }
  if (sess.loading) {
    return (
      <div className="flex flex-col gap-3" aria-busy="true" aria-label="Loading session keys">
        <Skeleton className="h-24" />
        <Skeleton className="h-24" />
      </div>
    )
  }
  if (!sess.data) {
    return (
      <Banner tone="danger" title="Couldn’t read your session keys." detail={String(sess.error)}>
        <Button variant="secondary" className="mt-2" onClick={reload}>
          Try again
        </Button>
      </Banner>
    )
  }
  const ss = sess.data
  return (
    <div className="flex flex-col gap-6">
      <SessionCount count={ss.length} />
      <Card className="flex flex-col gap-4">
        <div className="flex items-baseline justify-between">
          <h2 className="font-semibold">Your keys</h2>
          <span className="text-sm text-muted tabular-nums">
            {ss.length} of {MAX_SESSIONS}
          </span>
        </div>
        <SessionList sessions={ss} grants={grants.data ?? undefined} onChange={reload} />
      </Card>
      <p className="text-xs text-muted">
        A key spends only network fees and storage deposits from your balance, up to its allowance; grant payments come from each grant’s deposit.
        Expired keys still count toward the {MAX_SESSIONS} the chain allows until you revoke them.
      </p>
    </div>
  )
}
