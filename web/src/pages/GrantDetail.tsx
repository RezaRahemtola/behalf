import { useState, type ReactNode } from 'react'
import { Link, useParams } from 'react-router'
import { useLiveReload } from '../activity'
import { Bar } from '../components/Bar'
import { SessionList } from '../components/SessionList'
import { Address } from '../components/Copy'
import { Dialog } from '../components/Dialog'
import { Field, GnotInput, TextInput, inputClass, selectClass } from '../components/forms'
import { CanonicalRules, Headline, RuleList } from '../components/RuleSummary'
import { Banner, busy, SignButton, TxStatus, useTx, type TxState } from '../components/Tx'
import { Badge, Button, Card, EmptyState, PageHeader, Skeleton } from '../components/ui'
import { shortAddress } from '../lib/address'
import { grantOf } from '../lib/activity'
import { ap2Errors, fromIssueJson } from '../lib/ap2'
import type { Grant, HoldEntry, SessionInfo } from '../lib/api'
import { cn } from '../lib/cn'
import { checkDelegate, newDelegateForm, reusedSessionProblem, type DelegateField, type DelegateForm } from '../lib/delegateForm'
import { formatDate, formatDateTime, parseStored, payeeLabel, type Labels } from '../lib/grantForm'
import { countNodes, grantStatus, loadTree, otherGrantsOfAgent, statusLabel, statusTone, type GrantNode } from '../lib/grants'
import { sessionLimitGnot } from '../lib/sizing'
import { addSession, bindAP2, delegate, reclaim, revoke, withdraw } from '../lib/owner'
import { clearPending, loadPending, savePending } from '../lib/pending'
import { bridgeError, bridgeKey, commitBridge, stale, type BridgeKey } from '../lib/bridge'
import { parsePubKey } from '../lib/pubkey'
import type { Period } from '../lib/rules'
import { toGnot, toUgnot } from '../lib/units'
import { useLoad } from '../lib/useLoad'
import { useNow } from '../lib/useNow'
import { useWallet } from '../wallet'

function inTree(n: GrantNode, id: string): boolean {
  return String(n.grant.id) === id || n.children.some((c) => inTree(c, id))
}

interface Data {
  grant: Grant
  tree: GrantNode
  holds: HoldEntry[]
}

export function GrantDetail() {
  const { id = '' } = useParams()
  const { api, address, cfg } = useWallet()
  const valid = /^[1-9]\d{0,18}$/.test(id)
  const res = useLoad(valid ? id : null, async (): Promise<Data | null> => {
    const grant = await api.grant(id)
    if (!grant) return null
    const [tree, holds] = await Promise.all([
      loadTree(api, grant),
      api.holds(grant.root).then((h) => h.holds.filter((x) => grant.parent === 0 || x.grant === String(grant.id))),
    ])
    return { grant, tree, holds }
  })
  const sess = useLoad(address, async () => (await api.sessions(address!)).sessions)
  const reload = () => {
    res.reload()
    sess.reload()
  }
  useLiveReload((e) => {
    const g = res.data?.grant
    if (!g) return false
    return grantOf(e) === id || e.attrs.parent === id || !!e.attrs.hold?.startsWith(g.root + '/') || (!!res.data && inTree(res.data.tree, grantOf(e)))
  }, res.reload)

  const back = (
    <Link to="/grants" className="mb-4 inline-flex items-center gap-1 text-sm text-muted hover:text-fg">
      <span aria-hidden>←</span> All grants
    </Link>
  )
  if (!valid || res.data === null) {
    return (
      <>
        {back}
        <EmptyState title="Grant not found">There is no grant #{id} on this chain.</EmptyState>
      </>
    )
  }
  if (res.loading) {
    return (
      <>
        {back}
        <div className="flex flex-col gap-4" aria-busy="true" aria-label="Loading grant">
          <Skeleton className="h-8 w-48" />
          <Skeleton className="h-4 w-2/3" />
          <div className="grid gap-4 lg:grid-cols-3">
            <Skeleton className="h-64 lg:col-span-2" />
            <Skeleton className="h-64" />
          </div>
        </div>
      </>
    )
  }
  if (!res.data) {
    return (
      <>
        {back}
        <Banner tone="danger" title="Couldn’t load this grant." detail={String(res.error)}>
          <Button variant="secondary" className="mt-2" onClick={res.reload}>
            Try again
          </Button>
        </Banner>
      </>
    )
  }
  const labels: Labels = { me: address ?? '', agents: cfg?.agents }
  return (
    <>
      {back}
      {sess.error !== undefined && sess.data === undefined && (
        <div className="mb-6">
          <Banner tone="warn" title="Couldn’t read your session keys." detail={String(sess.error)}>
            Revoking and key setup wait until they load.
            <Button variant="secondary" className="mt-2" onClick={sess.reload}>
              Try again
            </Button>
          </Banner>
        </div>
      )}
      <Detail data={res.data} sessions={sess.data} labels={labels} reload={reload} />
    </>
  )
}

// sessions is undefined until the account's sessions are read: the session
// setup card and Revoke wait for it.
function Detail({ data, sessions: loaded, labels, reload }: { data: Data; sessions?: SessionInfo[]; labels: Labels; reload: () => void }) {
  const sessions = loaded ?? []
  const sessionsReady = loaded !== undefined
  const { address, cfg } = useWallet()
  const g = data.grant
  const rules = parseStored(g.rules)
  // A bridge agent's key is drawn per grant: once gone, no key can serve
  // this grant's agent address again.
  const pending = loadPending(String(g.id))
  const bridgeBound = !!cfg?.bridgeAgents?.some((a) => a.address === g.agent)
  const bridgeKeyGone = !pending?.bridgeAgent && bridgeBound
  const status = grantStatus(g)
  const isOwner = address === g.owner
  const session = sessions.find((s) => s.address === g.agent && !s.expired)
  const expiredSession = sessions.find((s) => s.address === g.agent && s.expired)
  const isRoot = g.parent === 0

  return (
    <div className="flex flex-col gap-6">
      <div>
        <div className="flex flex-wrap items-center gap-3">
          <PageHeader title={`Grant #${g.id}`} />
          <div className="mb-8 flex items-center gap-2">
            <Badge tone={statusTone[status]}>{statusLabel[status]}</Badge>
            {g.ap2Mandate && <Badge tone="accent">AP2 only</Badge>}
            {!isRoot && (
              <Link to={'/grants/' + g.parent} className="text-sm text-muted underline-offset-2 hover:text-fg hover:underline">
                sub-grant of #{g.parent}
              </Link>
            )}
          </div>
        </div>
        {rules && <Headline rules={rules} approver={g.approver} labels={labels} className="-mt-5 max-w-3xl text-lg text-muted" />}
      </div>

      {address && !isOwner && (
        <Banner tone="warn" title="You’re not the owner of this grant.">
          Connected as {shortAddress(address)}; only {shortAddress(g.owner)} can change it. Anyone can reclaim an expired hold.
        </Banner>
      )}

      {isOwner && sessionsReady && g.keyType === 'session' && !session && status === 'active' &&
        (bridgeKeyGone ? (
          <Banner tone="warn" title="The bridge agent’s key for this grant is gone.">
            It was revoked or expired, and a bridge agent gets a new key, so a new address, for each grant: this grant can’t act again. Revoke it and
            withdraw the free funds, or open a new grant for the agent.
          </Banner>
        ) : (
          <FinishSetup grant={g} expired={expiredSession} onDone={reload} />
        ))}
      {isOwner && session && pending?.bridgeAgent && pending.address === g.agent && !bridgeBound && status === 'active' && (
        <FinishBind grant={g} agent={pending.bridgeAgent} onDone={reload} />
      )}

      <div className="grid gap-6 lg:grid-cols-3">
        <div className="flex min-w-0 flex-col gap-6 lg:col-span-2">
          <Card className="flex flex-col gap-4">
            <h2 className="font-semibold">Spending</h2>
            {rules && <Bar label="Budget spent" used={BigInt(g.spent)} limit={rules.budget} />}
            {rules && rules.periodBudget > 0n && <Bar label={`This ${rules.period}`} used={BigInt(g.periodSpent)} limit={rules.periodBudget} />}
            {isRoot ? (
              <dl className="grid grid-cols-2 gap-3 sm:grid-cols-4">
                <Stat label="Deposit" value={g.deposit} />
                <Stat label="Paid out" value={g.paid} />
                <Stat label="Held" value={g.held} tone={g.held > 0 ? 'text-warn' : ''} />
                <Stat label="Free" value={g.free} tone="text-ok" />
              </dl>
            ) : (
              <p className="text-sm text-muted">
                Draws from grant{' '}
                <Link to={'/grants/' + g.root} className="underline">
                  #{g.root}
                </Link>
                ’s deposit ({toGnot(g.free)} GNOT free there).
              </p>
            )}
          </Card>

          <Card className="flex flex-col gap-3">
            <h2 className="font-semibold">Rules</h2>
            {rules ? <RuleList rules={rules} approver={g.approver} labels={labels} /> : <p className="text-sm text-muted">Unreadable rules.</p>}
            <CanonicalRules rules={g.rules} label="Exact rules on chain" />
          </Card>

          <Holds holds={data.holds} labels={labels} onChange={reload} />

          <Card className="flex flex-col gap-3">
            <h2 className="font-semibold">Sub-grants</h2>
            {data.tree.children.length === 0 ? (
              <p className="text-sm text-muted">{rules && rules.subMax > 0n ? 'None yet. The agent (or you) can pass on part of this grant.' : 'This grant doesn’t allow sub-grants.'}</p>
            ) : (
              <Tree nodes={data.tree.children} />
            )}
          </Card>
        </div>

        <div className="flex min-w-0 flex-col gap-6">
          <Card className="flex flex-col gap-3 text-sm">
            <h2 className="font-semibold">Agent</h2>
            <Address value={g.agent} full />
            <dl className="flex flex-col gap-2">
              <Row label="Key">{g.keyType === 'session' ? 'Session key on your account' : 'Its own account'}</Row>
              <Row label="Approver">{g.approver === address ? 'You' : <Address value={g.approver} />}</Row>
              <Row label="Ends">{g.expires > 0 ? formatDate(g.expires) : 'No end date'}</Row>
            </dl>
            {g.keyType === 'session' &&
              (sessionsReady ? (
                <SessionList sessions={sessions.filter((s) => s.address === g.agent)} onChange={reload} canRevoke={isOwner} />
              ) : (
                <p className="text-muted">Reading your session keys…</p>
              ))}
          </Card>
          <Actions data={data} isOwner={isOwner} session={session} sessionsReady={sessionsReady} reload={reload} />
        </div>
      </div>
    </div>
  )
}

function Row({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="flex items-center justify-between gap-3">
      <dt className="text-muted">{label}</dt>
      <dd className="text-right">{children}</dd>
    </div>
  )
}

function Stat({ label, value, tone }: { label: string; value: number; tone?: string }) {
  return (
    <div className="rounded-lg bg-surface-2 px-3 py-2">
      <dt className="text-xs text-muted">{label}</dt>
      <dd className={cn('font-semibold tabular-nums', tone)}>
        {toGnot(value)} <span className="text-xs font-normal text-muted">GNOT</span>
      </dd>
    </div>
  )
}

function Tree({ nodes }: { nodes: GrantNode[] }) {
  return (
    <ul className="flex flex-col gap-2 border-l border-border pl-4">
      {nodes.map((n) => {
        const r = parseStored(n.grant.rules)
        const st = grantStatus(n.grant)
        return (
          <li key={n.grant.id} className="flex flex-col gap-2">
            <Link to={'/grants/' + n.grant.id} className="flex flex-wrap items-center gap-x-3 gap-y-1 rounded-lg px-2 py-1.5 text-sm hover:bg-surface-2">
              <span className="font-medium">#{n.grant.id}</span>
              <span className="font-mono text-xs text-muted">{shortAddress(n.grant.agent)}</span>
              {r && (
                <span className="text-muted tabular-nums">
                  {toGnot(n.grant.spent)} / {toGnot(r.budget)} GNOT
                </span>
              )}
              <Badge tone={statusTone[st]}>{statusLabel[st]}</Badge>
            </Link>
            {n.children.length > 0 && <Tree nodes={n.children} />}
          </li>
        )
      })}
    </ul>
  )
}

const holdTone = { held: 'warn', captured: 'ok', voided: 'neutral', reclaimed: 'neutral' } as const

function Holds({ holds, labels, onChange }: { holds: HoldEntry[]; labels: Labels; onChange: () => void }) {
  const tx = useTx()
  const [key, setKey] = useState('')
  const now = useNow()
  return (
    <Card className="flex flex-col gap-3">
      <h2 className="font-semibold">Payments</h2>
      {holds.length === 0 ? (
        <p className="text-sm text-muted">No payments yet.</p>
      ) : (
        <div className="relative -mx-2 overflow-x-auto">
          <table className="w-full min-w-[32rem] text-sm">
            <thead>
              <tr className="text-left text-xs text-muted">
                <th className="px-2 py-1 font-medium">Payee</th>
                <th className="px-2 py-1 text-right font-medium">Amount</th>
                <th className="px-2 py-1 font-medium">Payment</th>
                <th className="px-2 py-1 font-medium">State</th>
                <th className="px-2 py-1">
                  <span className="sr-only">Action</span>
                </th>
              </tr>
            </thead>
            <tbody className="divide-y divide-border">
              {holds.map((h) => {
                const state = h.hold?.state
                const overdue = state === 'held' && h.hold!.deadline <= now
                return (
                  <tr key={h.key}>
                    <td className="px-2 py-2" title={h.payee}>
                      {payeeLabel(h.payee, labels)}
                    </td>
                    <td className="px-2 py-2 text-right tabular-nums">{toGnot(h.amount)} GNOT</td>
                    <td className="max-w-[10rem] truncate px-2 py-2 font-mono text-xs" title={h.paymentId}>
                      <Link to={'/holds/' + h.key} className="hover:text-accent hover:underline">
                        {h.paymentId}
                      </Link>
                    </td>
                    <td className="px-2 py-2">
                      {state ? (
                        <span className="flex flex-col items-start">
                          <Badge tone={holdTone[state]}>{state}</Badge>
                          {state === 'held' && (
                            <span className="mt-0.5 text-xs text-muted">{overdue ? 'deadline passed' : 'until ' + formatDateTime(h.hold!.deadline)}</span>
                          )}
                        </span>
                      ) : (
                        <span className="text-xs text-muted">settled and cleaned up</span>
                      )}
                    </td>
                    <td className="px-2 py-2 text-right">
                      {overdue && (
                        <SignButton
                          variant="secondary"
                          state={key === h.key ? tx.state : { phase: 'idle' }}
                          disabled={busy(tx.state)}
                          onClick={async () => {
                            setKey(h.key)
                            const s = await tx.run((c) => reclaim(c, h.key))
                            if (s.phase === 'ok') onChange()
                          }}
                        >
                          Reclaim
                        </SignButton>
                      )}
                    </td>
                  </tr>
                )
              })}
            </tbody>
          </table>
        </div>
      )}
      {key && <TxStatus state={tx.state} success="Reclaimed: the held amount is free again." />}
    </Card>
  )
}

// FinishBind hands a bridge agent the key already on chain for this grant.
function FinishBind({ grant, agent, onDone }: { grant: Grant; agent: string; onDone: () => void }) {
  const { api } = useWallet()
  const [binding, setBinding] = useState('')
  const bind = async () => {
    setBinding('binding')
    try {
      await commitBridge(api, agent, grant.agent)
    } catch (e) {
      setBinding(bridgeError(e, grant.owner))
      return
    }
    clearPending(String(grant.id))
    onDone()
  }
  return (
    <Card className="flex flex-col gap-3 border-accent/50">
      <h2 className="font-semibold">Finish setup</h2>
      <p className="text-sm text-muted">The agent’s key is on chain, but the bridge agent hasn’t taken it yet, so it can’t act.</p>
      {binding !== '' && binding !== 'binding' && <p className="text-sm text-danger">{binding}</p>}
      <div>
        <Button onClick={() => void bind()} disabled={binding === 'binding'}>
          {binding === 'binding' ? 'Handing the key over…' : 'Hand the key to the bridge agent'}
        </Button>
      </div>
    </Card>
  )
}

function FinishSetup({ grant, expired, onDone }: { grant: Grant; expired?: SessionInfo; onDone: () => void }) {
  const { cfg, api } = useWallet()
  const [binding, setBinding] = useState('')
  const pending = loadPending(String(grant.id))
  // A bridge agent's key terms are the bridge's: shown, not edited.
  const fromBridge = pending?.bridgeAgent
  const [key, setKey] = useState('')
  const [limit, setLimit] = useState(pending ? toGnot(pending.limit) : sessionLimitGnot(cfg))
  const tx = useTx()
  let err = ''
  let any = pending?.key
  if (!pending) {
    if (key.trim() !== '') {
      try {
        const pk = parsePubKey(key)
        if (pk.address !== grant.agent) err = 'This key belongs to ' + shortAddress(pk.address) + ', not to this grant’s agent.'
        else any = pk.any
      } catch {
        err = 'Not a public key.'
      }
    }
  }
  const lim = fromBridge ? BigInt(pending!.limit) : toUgnot(limit)
  const now = useNow()
  const expires = pending?.expires ?? Math.min(grant.expires || now + 30 * 86400, now + 90 * 86400 - 60)
  const bind = async () => {
    setBinding('binding')
    try {
      await commitBridge(api, fromBridge!, grant.agent)
    } catch (e) {
      setBinding(bridgeError(e, grant.owner))
      return
    }
    setBinding('bound')
    clearPending(String(grant.id))
    onDone()
  }
  return (
    <Card className="flex flex-col gap-3 border-accent/50">
      <h2 className="font-semibold">Finish setup</h2>
      <p className="text-sm text-muted">
        {expired
          ? 'The agent’s session key has expired, so it can’t act. Replace it: the old key is revoked and a new one created in the same transaction.'
          : 'The grant is open, but the agent has no session key yet, so it can’t act. Create it now.'}
      </p>
      {!pending && (
        <Field label="Agent public key" error={err || undefined}>
          {(p) => <textarea {...p} rows={2} value={key} onChange={(e) => setKey(e.target.value)} className={inputClass + ' font-mono text-xs'} spellCheck={false} />}
        </Field>
      )}
      {fromBridge ? (
        <dl className="flex flex-col gap-1 text-sm">
          <div className="flex justify-between gap-3">
            <dt className="text-muted">Key spend allowance</dt>
            <dd className="tabular-nums">{toGnot(lim!)} GNOT</dd>
          </div>
          <div className="flex justify-between gap-3">
            <dt className="text-muted">Key ends</dt>
            <dd>{formatDateTime(expires)}</dd>
          </div>
          <p className="text-xs text-muted">Set by the bridge for its agent: fees + storage, not payments.</p>
        </dl>
      ) : (
        <Field
          label="Key spend allowance"
          hint="Network fees, storage deposits and anything the key sends directly, from your balance."
          error={lim === null || lim === 0n ? 'Enter an amount above 0.' : undefined}
        >
          {(p) => <GnotInput {...p} value={limit} onChange={(e) => setLimit(e.target.value)} />}
        </Field>
      )}
      {tx.state.phase !== 'ok' && (
        <div>
          <SignButton
            state={tx.state}
            disabled={!any || !lim || lim === 0n}
            onClick={async () => {
              const s = await tx.run((c) => addSession(c, any!, grant.agent, expires, lim!, expired?.pubKey ?? undefined))
              if (s.phase !== 'ok') return
              if (fromBridge) await bind()
              else {
                clearPending(String(grant.id))
                onDone()
              }
            }}
          >
            {expired ? 'Replace session key in Adena' : 'Create session key in Adena'}
          </SignButton>
        </div>
      )}
      <TxStatus state={tx.state} success={fromBridge ? 'The key is on chain.' : 'The agent’s key is live.'} />
      {binding === 'binding' && <Banner tone="info" title="Handing the key to the bridge agent…" />}
      {binding === 'bound' && <Banner tone="ok" title="The bridge agent is live with its key." />}
      {binding !== '' && binding !== 'binding' && binding !== 'bound' && (
        <Banner tone="warn" title="The bridge agent hasn’t taken its key yet.">
          <p>{binding}</p>
          <Button variant="secondary" className="mt-2" onClick={() => void bind()}>
            Try again
          </Button>
        </Banner>
      )}
    </Card>
  )
}

type Open = '' | 'withdraw' | 'delegate' | 'ap2' | 'revoke'
type OnOk = (s: TxState) => void

function Actions({
  data,
  isOwner,
  session,
  sessionsReady,
  reload,
}: {
  data: Data
  isOwner: boolean
  session?: SessionInfo
  sessionsReady: boolean
  reload: () => void
}) {
  const [open, setOpen] = useState<Open>('')
  const g = data.grant
  const active = grantStatus(g) === 'active'
  const rules = parseStored(g.rules)
  const [dirty, setDirty] = useState(false)
  const close = () => {
    setOpen('')
    if (dirty) reload()
    setDirty(false)
  }
  const onOk = (s: TxState) => {
    if (s.phase === 'ok') setDirty(true)
  }
  const item = (k: Open, title: string, hint: string, enabled: boolean, danger = false) => (
    <button
      type="button"
      disabled={!enabled}
      onClick={() => setOpen(k)}
      className={cn(
        'flex w-full cursor-pointer flex-col items-start rounded-lg border border-border px-3 py-2 text-left transition hover:border-muted disabled:cursor-not-allowed disabled:opacity-50 disabled:hover:border-border',
        danger && 'hover:border-danger/60',
      )}
    >
      <span className={cn('text-sm font-medium', danger && 'text-danger')}>{title}</span>
      <span className="text-xs text-muted">{hint}</span>
    </button>
  )
  return (
    <Card className="flex flex-col gap-2">
      <h2 className="mb-1 font-semibold">Actions</h2>
      {g.parent === 0 && item('withdraw', 'Withdraw', `${toGnot(g.free)} GNOT free to take back`, isOwner && g.free > 0)}
      {item('delegate', 'Create a sub-grant', rules && rules.subMax > 0n ? `Pass on up to ${toGnot(rules.subMax)} GNOT` : 'Not allowed by this grant', isOwner && active && !!rules && rules.subMax > 0n)}
      {item('ap2', 'Bind AP2 mandate', g.ap2Mandate ? 'Already bound' : 'Make payments AP2-only', isOwner && active && g.ap2Mandate === '')}
      {item('revoke', 'Revoke', g.revoked ? 'Already revoked' : 'Stop the agent now', isOwner && !g.revoked && sessionsReady, true)}

      <Dialog open={open === 'withdraw'} onClose={close} title="Withdraw funds">
        <WithdrawForm grant={g} onOk={onOk} />
      </Dialog>
      <Dialog open={open === 'delegate'} onClose={close} title="Create a sub-grant">
        <DelegateDialog grant={g} onOk={onOk} />
      </Dialog>
      <Dialog open={open === 'ap2'} onClose={close} title="Bind an AP2 mandate">
        <AP2Form grant={g} onOk={onOk} />
      </Dialog>
      <Dialog open={open === 'revoke'} onClose={close} title={`Revoke grant #${g.id}?`}>
        <RevokeForm grant={g} session={session} subgrants={countNodes(data.tree)} onCancel={close} onOk={onOk} />
      </Dialog>
    </Card>
  )
}

function RevokeForm({ grant, session, subgrants, onCancel, onOk }: { grant: Grant; session?: SessionInfo; subgrants: number; onCancel: () => void; onOk: OnOk }) {
  const { api, address } = useWallet()
  const others = useLoad(session && address ? grant.id + '|' + session.address : null, () => otherGrantsOfAgent(api, address!, grant.agent, grant.id))
  const [choice, setChoice] = useState<boolean | null>(null)
  const shared = (others.data?.length ?? 0) > 0
  // No default unless the check succeeded: a failed check needs an explicit
  // choice before signing.
  const checkFailed = !!session && !others.loading && others.data === undefined
  const alsoKey = choice ?? (others.data !== undefined && !shared)
  const needChoice = checkFailed && choice === null
  const tx = useTx()
  const done = tx.state.phase === 'ok'
  return (
    <div className="flex flex-col gap-4 text-sm">
      <p>
        The agent loses the right to spend immediately
        {subgrants > 0 ? `, and so do its ${subgrants} sub-grant${subgrants > 1 ? 's' : ''}` : ', and so would any sub-grants'}. This can’t be undone.
      </p>
      {grant.held > 0 && <p className="text-muted">{toGnot(grant.held)} GNOT already held for payments stays held until each one is captured, voided or reclaimed.</p>}
      {session && !checkFailed && (
        <label className="flex items-start gap-2">
          <input
            type="checkbox"
            checked={alsoKey}
            onChange={(e) => setChoice(e.target.checked)}
            className="mt-0.5 accent-[var(--accent)]"
            disabled={done || others.loading}
          />
          <span>
            Also revoke the agent’s session key
            <span className="block text-xs text-muted">
              {others.loading
                ? 'Checking your other grants…'
                : checkFailed
                  ? ''
                  : shared
                  ? `Off by default: the same key also acts for your grant${others.data!.length > 1 ? 's' : ''} ${others.data!.map((i) => '#' + i).join(', ')}, which would stop too.`
                  : 'Same transaction. The key can then no longer sign anything for you.'}
            </span>
          </span>
        </label>
      )}
      {checkFailed && (
        <Banner tone="warn" title="Couldn’t check whether this key also serves your other grants." detail={String(others.error ?? '')}>
          Decide yourself: revoking the key stops every grant it acts for.
          <span className="mt-2 flex gap-4">
            <label className="flex items-center gap-1.5">
              <input type="radio" name="alsoKey" checked={choice === true} onChange={() => setChoice(true)} className="accent-[var(--accent)]" disabled={done} />
              Revoke the key too
            </label>
            <label className="flex items-center gap-1.5">
              <input type="radio" name="alsoKey" checked={choice === false} onChange={() => setChoice(false)} className="accent-[var(--accent)]" disabled={done} />
              Keep the key
            </label>
          </span>
        </Banner>
      )}
      <TxStatus state={tx.state} success="Revoked, confirmed on chain." />
      <div className="flex justify-end gap-2">
        <Button variant="secondary" onClick={onCancel} data-autofocus>
          {done ? 'Close' : 'Cancel'}
        </Button>
        {!done && (
          <SignButton state={tx.state} className="bg-danger text-white" disabled={(!!session && others.loading) || needChoice} onClick={() => tx.run((c) => revoke(c, grant, session && alsoKey ? session : undefined)).then(onOk)}>
            Revoke grant
          </SignButton>
        )}
      </div>
    </div>
  )
}

function WithdrawForm({ grant, onOk }: { grant: Grant; onOk: OnOk }) {
  const [amount, setAmount] = useState('')
  const tx = useTx()
  const u = toUgnot(amount)
  const err = amount === '' ? '' : u === null || u === 0n ? 'Enter an amount above 0.' : u > BigInt(grant.free) ? `At most ${toGnot(grant.free)} GNOT is free.` : ''
  const done = tx.state.phase === 'ok'
  return (
    <div className="flex flex-col gap-4 text-sm">
      <Field label="Amount" hint={`${toGnot(grant.free)} GNOT free: the deposit minus what was paid and what is held.`} error={err || undefined}>
        {(p) => (
          <div className="flex gap-2">
            <div className="flex-1">
              <GnotInput {...p} value={amount} onChange={(e) => setAmount(e.target.value)} disabled={done} />
            </div>
            <Button variant="secondary" onClick={() => setAmount(toGnot(grant.free))} disabled={done}>
              Max
            </Button>
          </div>
        )}
      </Field>
      {grant.held > 0 && (
        <Banner tone="info" title={`${toGnot(grant.held)} GNOT is held for pending payments.`}>
          It returns to free funds only after each payment is captured, voided or reclaimed.
        </Banner>
      )}
      <TxStatus state={tx.state} success={`Withdrawn ${u ? toGnot(u) : ''} GNOT to your account.`} />
      {!done && (
        <SignButton state={tx.state} disabled={!!err || u === null || u === 0n} onClick={() => tx.run((c) => withdraw(c, grant, u!)).then(onOk)}>
          Withdraw in Adena
        </SignButton>
      )}
    </div>
  )
}

function AP2Form({ grant, onOk }: { grant: Grant; onOk: OnOk }) {
  const [paste, setPaste] = useState('')
  const [hash, setHash] = useState('')
  const [key, setKey] = useState('')
  const [ack, setAck] = useState(false)
  const tx = useTx()
  const errs = ap2Errors({ mandateHash: hash, verifierKey: key })
  const done = tx.state.phase === 'ok'
  return (
    <div className="flex flex-col gap-4 text-sm">
      <Field label="Paste the issue output (optional)" hint="Only mandateHash and verifierKey are read from it.">
        {(p) => (
          <textarea
            {...p}
            rows={2}
            value={paste}
            spellCheck={false}
            className={inputClass + ' font-mono text-xs'}
            onChange={(e) => {
              setPaste(e.target.value)
              const f = fromIssueJson(e.target.value)
              if (f) {
                setHash(f.mandateHash)
                setKey(f.verifierKey)
              }
            }}
          />
        )}
      </Field>
      <Field label="Mandate hash" error={hash && errs.mandateHash}>
        {(p) => <TextInput {...p} value={hash} onChange={(e) => setHash(e.target.value.trim())} className="font-mono text-xs" spellCheck={false} />}
      </Field>
      <Field label="Verifier key" error={key && errs.verifierKey}>
        {(p) => <TextInput {...p} value={key} onChange={(e) => setKey(e.target.value.trim())} className="font-mono text-xs" spellCheck={false} />}
      </Field>
      <Banner tone="warn" title="This can only be done once.">
        The grant becomes AP2-only: plain Authorize and Charge answer ap2_required, and every payment needs an attestation from this verifier.
      </Banner>
      <label className="flex items-center gap-2">
        <input type="checkbox" checked={ack} onChange={(e) => setAck(e.target.checked)} className="accent-[var(--accent)]" disabled={done} />I understand
      </label>
      <TxStatus state={tx.state} success="AP2 mandate bound, confirmed on chain." />
      {!done && (
        <SignButton state={tx.state} disabled={!ack || Object.keys(errs).length > 0} onClick={() => tx.run((c) => bindAP2(c, grant, hash, key)).then(onOk)}>
          Bind in Adena
        </SignButton>
      )}
    </div>
  )
}

function DelegateDialog({ grant, onOk }: { grant: Grant; onOk: OnOk }) {
  const { address, cfg, api } = useWallet()
  const owner = address ?? ''
  const labels: Labels = { me: owner, agents: cfg?.agents }
  const [f, setF] = useState<DelegateForm>(() => newDelegateForm(grant, sessionLimitGnot(cfg)))
  const [show, setShow] = useState(false)
  const [bridge, setBridge] = useState<BridgeKey | null>(null)
  const [preparing, setPreparing] = useState(false)
  const [prepErr, setPrepErr] = useState('')
  const [binding, setBinding] = useState('')
  const tx = useTx()
  const bridgeAgents = cfg?.bridgeAgents ?? []
  const bridgeTtl = bridgeAgents.find((a) => a.name === f.bridgeAgent)?.maxTtlSeconds
  const key = f.agentKind === 'bridge' && bridge && bridge.agent === f.bridgeAgent ? bridge : null
  const c = checkDelegate(f, grant, undefined, key, bridgeTtl)
  const parent = parseStored(grant.rules)
  const set = <K extends keyof DelegateForm>(k: K, v: DelegateForm[K]) => setF((x) => ({ ...x, [k]: v }))
  const e = (k: DelegateField) => (show ? c.errors[k] : undefined)
  const done = tx.state.phase === 'ok'
  const ok = Object.keys(c.errors).length === 0 && c.constraints !== ''

  const bind = async (k: BridgeKey, id: string) => {
    setBinding('binding')
    try {
      await commitBridge(api, k.agent, k.address)
      clearPending(id)
      setBinding('bound')
    } catch (err) {
      setBinding(bridgeError(err, owner))
    }
  }

  // sign draws a bridge agent's key first; a session key already live on
  // the owner's account is reused, any other is created in the same tx.
  const sign = async () => {
    setShow(true)
    setPrepErr('')
    if (!ok) return
    let chk = c
    let fresh: BridgeKey | null = null
    setPreparing(true)
    try {
      if (f.agentKind === 'bridge') {
        let k = key
        if (!k || stale(k)) {
          k = await bridgeKey(api, cfg!, f.bridgeAgent, owner, c.sessionExpires, bridge)
          setBridge(k)
        }
        chk = checkDelegate(f, grant, undefined, k, bridgeTtl)
        if (!k.reuse) fresh = k
      } else if (f.agentKind === 'session' && c.agent) {
        const { sessions } = await api.sessions(owner)
        const live = sessions.find((x) => x.address === c.agent!.address && !x.expired)
        if (live) {
          const problem = reusedSessionProblem(live, cfg!.escrow, c.expires)
          if (problem) {
            setPrepErr(problem)
            return
          }
          chk = { ...c, agent: { ...c.agent, any: undefined } }
        }
      }
    } catch (err) {
      setPrepErr(bridgeError(err, owner))
      return
    } finally {
      setPreparing(false)
    }
    const agent = chk.agent
    if (Object.keys(chk.errors).length > 0 || !agent) return
    const session = agent.any && (f.agentKind !== 'bridge' || fresh) ? { expires: chk.sessionExpires, limit: chk.sessionLimit } : undefined
    const s = await tx.run((x) => delegate(x, grant, agent, chk.constraints, chk.stored, session))
    onOk(s)
    if (s.phase === 'ok' && fresh && s.id) {
      // Kept until the bridge takes the key: the sub-grant's page resumes it.
      savePending(s.id, { key: fresh.any!, address: fresh.address, expires: fresh.expiresAt, limit: fresh.spendLimit.toString(), bridgeAgent: fresh.agent })
      void bind(fresh, s.id)
    }
  }

  return (
    <div className="flex flex-col gap-4 text-sm">
      <p className="text-muted">The sub-grant draws from this grant’s deposit and can never exceed its rules.</p>
      <fieldset className="flex flex-col gap-1.5">
        <legend className="mb-1 font-medium">Who is the sub-agent?</legend>
        {(
          [
            ['account', 'Agent with its own account', 'It signs with its own g1 account and pays its own network fees.'],
            ['session', 'Agent with a session key', 'Its key becomes a session key on your account, limited to Behalf realms and a fee allowance.'],
            ['bridge', 'Bridge agent', bridgeAgents.length === 0 ? 'None on this bridge.' : 'An agent this bridge runs, on a fresh key that only you authorize.'],
          ] as const
        ).map(([v, title, hint]) => (
          <label key={v} className={cn('flex items-start gap-2', v === 'bridge' && bridgeAgents.length === 0 && 'opacity-55')}>
            <input
              type="radio"
              name="subAgentKind"
              checked={f.agentKind === v}
              disabled={v === 'bridge' && bridgeAgents.length === 0}
              onChange={() =>
                setF((x) => ({ ...x, agentKind: v, bridgeAgent: v === 'bridge' && x.bridgeAgent === '' ? (bridgeAgents[0]?.name ?? '') : x.bridgeAgent }))
              }
              className="mt-1 accent-[var(--accent)]"
            />
            <span className="flex flex-col">
              <span className="font-medium">{title}</span>
              <span className="text-xs text-muted">{hint}</span>
            </span>
          </label>
        ))}
      </fieldset>
      {f.agentKind === 'account' && (
        <Field label="Sub-agent address" error={e('child')}>
          {(p) => <TextInput {...p} value={f.child} onChange={(ev) => set('child', ev.target.value.trim())} placeholder="g1…" className="font-mono" spellCheck={false} />}
        </Field>
      )}
      {f.agentKind === 'session' && (
        <>
          <Field label="Sub-agent public key" hint="gpub1… or base64. A key already live on your account is reused." error={e('agentKey')}>
            {(p) => (
              <textarea
                {...p}
                rows={2}
                spellCheck={false}
                value={f.agentKey}
                onChange={(ev) => set('agentKey', ev.target.value)}
                className={inputClass + ' resize-none font-mono text-xs'}
              />
            )}
          </Field>
          {c.agent && (
            <p className="flex flex-wrap items-center gap-2">
              <span className="text-muted">Sub-agent address</span>
              <Address value={c.agent.address} />
            </p>
          )}
          <Field
            label="Key spend allowance"
            hint={c.sessionExpires ? `Network fees and storage, from your balance. The key ends ${formatDate(c.sessionExpires)}.` : 'Network fees and storage, from your balance.'}
            error={e('sessionLimit')}
          >
            {(p) => <GnotInput {...p} value={f.sessionLimit} onChange={(ev) => set('sessionLimit', ev.target.value)} />}
          </Field>
        </>
      )}
      {f.agentKind === 'bridge' && (
        <fieldset className="flex flex-col gap-1.5">
          <legend className="mb-1 font-medium">Which agent</legend>
          {bridgeAgents.map((a) => (
            <label key={a.name} className="flex items-center gap-2">
              <input
                type="radio"
                name="subBridgeAgent"
                checked={f.bridgeAgent === a.name}
                onChange={() => set('bridgeAgent', a.name)}
                className="accent-[var(--accent)]"
              />
              <span>{a.label}</span>
            </label>
          ))}
          {e('bridgeAgent') && <p className="text-xs text-danger">{e('bridgeAgent')}</p>}
          {key && (
            <p className="text-xs text-muted">
              {key.reuse
                ? `Reuses the key ${key.label} already holds for you.`
                : `This transaction also registers its key as a session key on your account, until ${formatDate(key.expiresAt)}, with ${toGnot(key.spendLimit)} GNOT for fees and storage.`}
            </p>
          )}
        </fieldset>
      )}
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label="Budget" hint={parent ? `At most ${toGnot(parent.subMax)} GNOT` : undefined} error={e('budget')}>
          {(p) => <GnotInput {...p} value={f.budget} onChange={(ev) => set('budget', ev.target.value)} />}
        </Field>
        <Field label="Max per payment" hint={parent && parent.max > 0n ? `At most ${toGnot(parent.max)} GNOT` : undefined} error={e('maxPerCall')}>
          {(p) => <GnotInput {...p} value={f.maxPerCall} onChange={(ev) => set('maxPerCall', ev.target.value)} />}
        </Field>
        <Field label="Cap per period" error={e('periodBudget')}>
          {(p) => (
            <div className="flex gap-2">
              <div className="min-w-0 flex-1">
                <GnotInput {...p} value={f.periodBudget} onChange={(ev) => set('periodBudget', ev.target.value)} />
              </div>
              <select aria-label="Period" value={f.period} onChange={(ev) => set('period', ev.target.value as Period)} className={selectClass}>
                <option value="hour">/ hour</option>
                <option value="day">/ day</option>
                <option value="week">/ week</option>
              </select>
            </div>
          )}
        </Field>
        <Field label="Ask for approval above" error={e('approveAbove')}>
          {(p) => <GnotInput {...p} value={f.approveAbove} onChange={(ev) => set('approveAbove', ev.target.value)} />}
        </Field>
        <Field label="Its own sub-delegation cap" error={e('subMax')}>
          {(p) => <GnotInput {...p} value={f.subMax} onChange={(ev) => set('subMax', ev.target.value)} />}
        </Field>
        <Field label="Ends on" hint="Empty: when this grant ends." error={e('expiry')}>
          {(p) => <TextInput {...p} type="date" value={f.expiry} onChange={(ev) => set('expiry', ev.target.value)} />}
        </Field>
      </div>
      <fieldset className="flex flex-col gap-1.5">
        <legend className="mb-1 font-medium">Payees</legend>
        {(parent?.payees ?? []).map((p) => (
          <label key={p} className="flex items-center gap-2">
            <input
              type="checkbox"
              checked={f.payees.includes(p)}
              onChange={(ev) => set('payees', ev.target.checked ? [...f.payees, p] : f.payees.filter((x) => x !== p))}
              className="accent-[var(--accent)]"
            />
            <span title={p}>{payeeLabel(p, labels)}</span>
          </label>
        ))}
        {e('payees') && <p className="text-xs text-danger">{e('payees')}</p>}
      </fieldset>
      {e('rules') && <p className="text-xs text-danger">{e('rules')}</p>}
      {ok && <CanonicalRules rules={c.stored} label="Exact rules of the sub-grant" />}
      <TxStatus state={tx.state} success={tx.state.phase === 'ok' && tx.state.id ? `Sub-grant #${tx.state.id} created.` : undefined} />
      {prepErr && (
        <Banner tone="danger" title="The sub-agent’s key isn’t ready.">
          {prepErr}
        </Banner>
      )}
      {tx.state.phase === 'refused' && tx.state.sent && (
        <p className="text-xs text-warn">
          The transaction was sent: check this grant’s sub-grants before creating it again, or you may end up with two.
        </p>
      )}
      {!done && (
        <SignButton state={tx.state} disabled={preparing} onClick={() => void sign()}>
          Create in Adena
        </SignButton>
      )}
      {binding === 'binding' && <Banner tone="info" title="Handing the key to the bridge agent…" />}
      {binding === 'bound' && <Banner tone="ok" title="The bridge agent is live with its key." />}
      {key && !key.reuse && binding !== '' && binding !== 'binding' && binding !== 'bound' && (
        <Banner tone="warn" title="The bridge agent hasn’t taken its key yet.">
          <p>{binding}</p>
          <Button
            variant="secondary"
            className="mt-2"
            onClick={() => {
              if (tx.state.phase === 'ok' && tx.state.id) void bind(key, tx.state.id)
            }}
          >
            Try again
          </Button>
        </Banner>
      )}
    </div>
  )
}
