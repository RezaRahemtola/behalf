import { useState } from 'react'
import { Link } from 'react-router'
import type { SessionInfo } from '../lib/api'
import { MAX_SESSIONS } from '../lib/bridge'
import { formatDate } from '../lib/grantForm'
import { shortAddress } from '../lib/address'
import { revokeKey } from '../lib/owner'
import { useWallet } from '../wallet'
import { Bar } from './Bar'
import { Address } from './Copy'
import { Banner, busy, SignButton, TxStatus, useTx } from './Tx'
import { Badge } from './ui'

const ugnot = (c: string) => BigInt(/^(\d+)ugnot$/.exec(c)?.[1] ?? '0')

// revokeOrder lists sessions best revoked first: expired ones, then by
// earliest expiry (session.RevokeOrder).
export function revokeOrder(ss: SessionInfo[]): SessionInfo[] {
  const exp = (s: SessionInfo) => (s.expiresAt === 0 ? Number.MAX_SAFE_INTEGER : s.expiresAt)
  return [...ss].sort((a, b) => (a.expired !== b.expired ? (a.expired ? -1 : 1) : exp(a) - exp(b)))
}

// allowedRealms names a session's allow paths in words.
export function allowedRealms(paths: string[]): string {
  return paths
    .map((p) => {
      const m = /^vm\/exec:gno\.land\/r\/(g1[0-9a-z]+)(\/.*)?$/.exec(p)
      return m ? `Behalf realms (gno.land/r/${shortAddress(m[1]!)}${m[2] ?? ''}/…)` : p
    })
    .join(', ')
}

// SessionCount warns as the account nears the chain's 16 sessions.
export function SessionCount({ count }: { count: number }) {
  if (count >= MAX_SESSIONS) {
    return (
      <Banner tone="danger" title={`You have ${count} of ${MAX_SESSIONS} session keys.`}>
        That is the chain’s maximum, expired keys included: no agent can get a new key until you revoke one. Revoke expired ones first; they are listed
        first.
      </Banner>
    )
  }
  if (count >= MAX_SESSIONS - 2) {
    return (
      <Banner tone="warn" title={`You have ${count} of ${MAX_SESSIONS} session keys.`}>
        The chain allows {MAX_SESSIONS} per account and expired keys count until revoked. Revoke expired ones to keep room for new agents.
      </Banner>
    )
  }
  return null
}

// SessionList shows session keys with their allowance, expiry and the
// grants they act for, each revocable on its own.
export function SessionList({
  sessions,
  grants,
  onChange,
  canRevoke = true,
}: {
  sessions: SessionInfo[]
  grants?: Map<string, number[]> // session address -> my active grants naming it
  onChange: () => void
  canRevoke?: boolean
}) {
  if (sessions.length === 0) return <p className="text-sm text-muted">No session keys.</p>
  return (
    <ul className="flex flex-col gap-3">
      {revokeOrder(sessions).map((s) => (
        <SessionRow key={s.address} s={s} grants={grants?.get(s.address)} onChange={onChange} canRevoke={canRevoke} />
      ))}
    </ul>
  )
}

function SessionRow({ s, grants, onChange, canRevoke }: { s: SessionInfo; grants?: number[]; onChange: () => void; canRevoke: boolean }) {
  const { cfg } = useWallet()
  const tx = useTx()
  const [confirm, setConfirm] = useState(false)
  const limit = ugnot(s.spendLimit)
  const used = ugnot(s.spendUsed)
  const bridge = cfg?.bridgeAgents?.find((a) => a.address === s.address)
  const name = bridge ? bridge.label : s.bridgeManaged ? 'Bridge agent' : 'Agent key'
  const done = tx.state.phase === 'ok'
  return (
    <li className="flex flex-col gap-2 rounded-lg border border-border p-3 text-sm">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <span className="flex flex-wrap items-center gap-2">
          <span className="font-medium">{name}</span>
          <Address value={s.address} />
        </span>
        <span className="flex items-center gap-2">
          {s.bridgeManaged && <Badge tone="accent">Run by this bridge</Badge>}
          <Badge tone={done ? 'neutral' : s.expired ? 'warn' : 'ok'}>{done ? 'Revoked' : s.expired ? 'Expired' : 'Live'}</Badge>
        </span>
      </div>
      {limit > 0n && <Bar label="Fees & deposits used" used={used} limit={limit} />}
      {!s.expired && limit > 0n && used * 10n > limit * 8n && (
        <p className="text-xs text-warn" role="alert">
          Over 80% used: once it runs out, the agent can’t act.
        </p>
      )}
      <p className="text-xs text-muted">
        {s.expiresAt === 0 ? 'Never expires' : (s.expired ? 'Expired ' : 'Expires ') + formatDate(s.expiresAt)} · can call {allowedRealms(s.allowPaths)}
      </p>
      {grants !== undefined && (
        <p className="text-xs text-muted">
          {grants.length === 0 ? (
            'Acts for none of your active grants.'
          ) : (
            <>
              Acts for{' '}
              {grants.map((id, i) => (
                <span key={id}>
                  {i > 0 && ', '}
                  <Link to={'/grants/' + id} className="underline">
                    grant #{id}
                  </Link>
                </span>
              ))}
              .
            </>
          )}
        </p>
      )}
      {canRevoke && !done && s.pubKey && (
        <div className="flex flex-wrap items-center gap-2">
          {!confirm ? (
            <button type="button" onClick={() => setConfirm(true)} className="cursor-pointer text-xs text-danger underline-offset-2 hover:underline">
              Revoke key
            </button>
          ) : (
            <>
              <span className="text-xs">
                {grants && grants.length > 0 && !s.expired
                  ? `Grant${grants.length > 1 ? 's' : ''} ${grants.map((i) => '#' + i).join(', ')} stop${grants.length > 1 ? '' : 's'} working with it.`
                  : 'The key can no longer sign anything for you.'}
                {bridge ? ` ${bridge.label} becomes free for a new owner.` : ''}
              </span>
              <SignButton
                variant="secondary"
                className="text-danger"
                state={tx.state}
                onClick={async () => {
                  const r = await tx.run((c) => revokeKey(c, s))
                  if (r.phase === 'ok') onChange()
                }}
              >
                Revoke in Adena
              </SignButton>
              <button type="button" onClick={() => setConfirm(false)} disabled={busy(tx.state)} className="cursor-pointer text-xs text-muted hover:text-fg">
                Cancel
              </button>
            </>
          )}
        </div>
      )}
      <TxStatus state={tx.state} success="Revoked, confirmed on chain." />
    </li>
  )
}
