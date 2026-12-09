import { ConnectGate } from '../components/ConnectGate'
import { SessionCount, SessionList } from '../components/SessionList'
import { Banner } from '../components/Tx'
import { Box, Button, PageHeader, Skeleton } from '../components/ui'
import type { Api, Grant, SessionInfo } from '../lib/api'
import { behalfScoped } from '../lib/msgs'
import { MAX_SESSIONS } from '../lib/bridge'
import { grantStatus } from '../lib/grants'
import { useLoad } from '../lib/useLoad'
import { useWallet } from '../wallet'

export function Sessions() {
  const { address } = useWallet()
  if (address) return <SessionsBody />
  return (
    <>
      <PageHeader title="Session keys" />
      <ConnectGate what="session keys">
        <SessionsBody />
      </ConnectGate>
    </>
  )
}

// scopeNote says whether every key stays within Behalf realms.
function scopeNote(ss: SessionInfo[], namespace: string): string {
  const wide = ss.filter((s) => !behalfScoped(s.allowPaths, namespace)).length
  return wide === 0 ? 'Behalf realms only' : `${wide} with wider scope`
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
  const { api, address, cfg } = useWallet()
  const sess = useLoad(address, async () => (await api.sessions(address!)).sessions)
  // The grant names are a nicety: the list works without them.
  const grants = useLoad(address, () => grantsByAgent(api, address!).catch(() => undefined))
  const reload = () => {
    sess.reload()
    grants.reload()
  }
  const header = (meta?: string) => <PageHeader title="Session keys" meta={meta} />
  if (sess.loading) {
    return (
      <>
        {header()}
        <div className="flex flex-col gap-3" aria-busy="true" aria-label="Loading session keys">
          <Skeleton className="h-24" />
          <Skeleton className="h-24" />
        </div>
      </>
    )
  }
  if (!sess.data) {
    return (
      <>
        {header()}
        <Banner tone="danger" title="Couldn’t load your session keys" detail={String(sess.error)}>
          <Button variant="secondary" className="mt-2" onClick={reload}>
            Try again
          </Button>
        </Banner>
      </>
    )
  }
  const ss = sess.data
  return (
    <>
      {header(`${ss.length} of ${MAX_SESSIONS} used` + (cfg ? ' · ' + scopeNote(ss, cfg.namespace) : ''))}
      <div className="flex flex-col gap-6">
        <SessionCount count={ss.length} />
        <Box className="px-4">
          <SessionList sessions={ss} grants={grants.data ?? undefined} onChange={reload} />
        </Box>
        <p className="text-13 text-muted">
          Key allowance covers gas + storage. Payments come from grant deposits. Expired keys count toward the {MAX_SESSIONS} until revoked.
        </p>
      </div>
    </>
  )
}
