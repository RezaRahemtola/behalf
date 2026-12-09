import { useState } from 'react'
import { Link } from 'react-router'
import type { SessionInfo } from '../lib/api'
import { MAX_SESSIONS } from '../lib/bridge'
import { formatDate } from '../lib/grantForm'
import { behalfScoped } from '../lib/msgs'
import { revokeKey } from '../lib/owner'
import { useWallet } from '../wallet'
import { Bar } from './Bar'
import { Address } from './Copy'
import { Banner, busy, SignButton, TxStatus, useTx } from './Tx'
import { Avatar } from './Avatar'
import { Button, Tag } from './ui'

const ugnot = (c: string) => BigInt(/^(\d+)ugnot$/.exec(c)?.[1] ?? '0')

// revokeOrder lists sessions best revoked first: expired ones, then by
// earliest expiry (session.RevokeOrder).
function revokeOrder(ss: SessionInfo[]): SessionInfo[] {
  const exp = (s: SessionInfo) => (s.expiresAt === 0 ? Number.MAX_SAFE_INTEGER : s.expiresAt)
  return [...ss].sort((a, b) => (a.expired !== b.expired ? (a.expired ? -1 : 1) : exp(a) - exp(b)))
}

// SessionCount warns as the account nears the chain's 16 sessions.
export function SessionCount({ count }: { count: number }) {
  if (count >= MAX_SESSIONS) {
    return (
      <Banner tone="danger" title={`${count} of ${MAX_SESSIONS} session keys used`}>
        No new keys until you revoke one. Expired keys are listed first.
      </Banner>
    )
  }
  if (count >= MAX_SESSIONS - 2) {
    return (
      <Banner tone="warn" title={`${count} of ${MAX_SESSIONS} session keys used`}>
        Expired keys count until revoked.
      </Banner>
    )
  }
  return null
}

// Scope says what a session key may call: "Behalf realms only" when every
// allow path stays under the Behalf namespace, else the raw paths flagged.
function Scope({ s }: { s: SessionInfo }) {
  const { cfg } = useWallet()
  if (!cfg) return <span className="font-mono text-[12.5px] break-all">{s.allowPaths.join(', ')}</span>
  if (behalfScoped(s.allowPaths, cfg.namespace)) return <span title={s.allowPaths.join(', ')}>Behalf realms only</span>
  return (
    <span className="inline-flex flex-wrap items-center gap-1.5">
      <Tag tone="red">Wider scope</Tag>
      <span className="font-mono text-[12.5px] break-all">{s.allowPaths.length === 0 ? 'any message' : s.allowPaths.join(', ')}</span>
    </span>
  )
}

// SessionList shows session keys with their allowance, expiry and the
// grants they act for, each revocable on its own. detail lays one key out
// as label/value rows (grant detail).
export function SessionList({
  sessions,
  grants,
  onChange,
  canRevoke = true,
  detail,
}: {
  sessions: SessionInfo[]
  grants?: Map<string, number[]> // session address -> my active grants naming it
  onChange: () => void
  canRevoke?: boolean
  detail?: boolean
}) {
  if (sessions.length === 0) return <p className="text-muted">No session keys.</p>
  return (
    <ul className="flex flex-col">
      {revokeOrder(sessions).map((s) => (
        <SessionRow key={s.address} s={s} grants={grants?.get(s.address)} onChange={onChange} canRevoke={canRevoke} detail={detail} />
      ))}
    </ul>
  )
}

function SessionRow({ s, grants, onChange, canRevoke, detail }: { s: SessionInfo; grants?: number[]; onChange: () => void; canRevoke: boolean; detail?: boolean }) {
  const { cfg } = useWallet()
  const tx = useTx()
  const [confirm, setConfirm] = useState(false)
  const limit = ugnot(s.spendLimit)
  const used = ugnot(s.spendUsed)
  const bridge = cfg?.bridgeAgents?.find((a) => a.address === s.address)
  const name = bridge
    ? bridge.label
    : s.bridgeManaged
      ? 'Hosted agent'
      : grants && grants.length > 0
        ? `Agent of grant${grants.length > 1 ? 's' : ''} ${grants.map((i) => '#' + i).join(', ')}`
        : 'Session key'
  const done = tx.state.phase === 'ok'
  const status = (done || s.expired) && <Tag tone={done ? 'neutral' : 'amber'}>{done ? 'Revoked' : 'Expired'}</Tag>
  const expiry = s.expiresAt === 0 ? 'Never' : formatDate(s.expiresAt)
  const warn = !s.expired && limit > 0n && used * 10n > limit * 8n && (
    <p className="text-13 text-warn" role="alert">
      Over 80% used. At 100% the agent stops.
    </p>
  )
  const revoke = canRevoke && !done && s.pubKey && (
    <div className="flex flex-wrap items-center gap-2">
      {!confirm ? (
        <button type="button" onClick={() => setConfirm(true)} className="cursor-pointer text-sm text-muted underline-offset-3 hover:text-danger hover:underline">
          Revoke key
        </button>
      ) : (
        <>
          <span className="text-sm">
            {grants && grants.length > 0 && !s.expired ? `Stops grant${grants.length > 1 ? 's' : ''} ${grants.map((i) => '#' + i).join(', ')}.` : 'The key stops working.'}
            {bridge ? ` ${bridge.label} becomes available.` : ''}
          </span>
          <SignButton
            variant="danger"
            state={tx.state}
            onClick={async () => {
              const r = await tx.run((c) => revokeKey(c, s))
              if (r.phase === 'ok') onChange()
            }}
          >
            Revoke in Adena
          </SignButton>
          <Button variant="quiet" onClick={() => setConfirm(false)} disabled={busy(tx.state)}>
            Cancel
          </Button>
        </>
      )}
    </div>
  )

  if (detail) {
    return (
      <li className="flex flex-col gap-3">
        <dl className="grid grid-cols-[7rem_minmax(0,1fr)] gap-x-4 border-t border-line pt-1">
          <dt className="py-[7px] text-muted">Key</dt>
          <dd className="flex min-w-0 flex-wrap items-center gap-2 py-[7px]">
            <Address value={s.address} />
            {status}
            {!done && !s.expired && <span className="sr-only">Active</span>}
            <span className="block w-full text-13 text-muted">{bridge || s.bridgeManaged ? 'Hosted on this bridge' : 'Session key on your account'}</span>
          </dd>
          <dt className="py-[7px] text-muted">Expires</dt>
          <dd className="py-[7px]">{expiry}</dd>
          <dt className="py-[7px] text-muted">Scope</dt>
          <dd className="min-w-0 py-[7px]">
            <Scope s={s} />
          </dd>
          {limit > 0n && (
            <>
              <dt className="py-[7px] text-muted">Allowance</dt>
              <dd className="py-[7px]">
                <Bar label="Key allowance" used={used} limit={limit} verb="used" bare />
              </dd>
            </>
          )}
        </dl>
        {warn}
        {revoke}
        <TxStatus state={tx.state} success="Key revoked" />
      </li>
    )
  }

  return (
    <li className="flex flex-col gap-2.5 border-b border-line py-3.5 last:border-0">
      <div className="flex items-center gap-2.5">
        <Avatar name={bridge ? bridge.label : undefined} address={s.address} />
        <div className="flex min-w-0 flex-1 flex-col leading-5">
          <span className="flex flex-wrap items-center gap-2">
            <span className="font-medium">{name}</span>
            {status}
          </span>
          <span className="text-13 text-muted">
            <Address value={s.address} /> · {s.expiresAt === 0 ? 'Never expires' : (s.expired ? 'Expired ' : 'Expires ') + expiry} · <Scope s={s} />
          </span>
        </div>
        {!done && !s.expired && <span className="sr-only">Active</span>}
      </div>
      {limit > 0n && <Bar label="Key allowance" used={used} limit={limit} verb="used" className="max-w-md text-sm" />}
      {warn}
      {grants !== undefined && (
        <p className="text-13 text-muted">
          {grants.length === 0 ? (
            'No active grants'
          ) : (
            <>
              Grants{' '}
              {grants.map((id, i) => (
                <span key={id}>
                  {i > 0 && ', '}
                  <Link to={'/grants/' + id} className="link">
                    #{id}
                  </Link>
                </span>
              ))}
            </>
          )}
        </p>
      )}
      {revoke}
      <TxStatus state={tx.state} success="Key revoked" />
    </li>
  )
}
