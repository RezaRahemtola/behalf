import { useState, type ReactNode } from 'react'
import { Link, useParams } from 'react-router'
import { useActivity, useLiveReload } from '../activity'
import { Bar, periodLabel } from '../components/Bar'
import { SessionList } from '../components/SessionList'
import { Address } from '../components/Copy'
import { Dialog } from '../components/Dialog'
import { Avatar } from '../components/Avatar'
import { Payee, payeeTitle, Realm } from '../components/Payee'
import { Field, GnotInput, PeriodInput, TextInput, inputClass } from '../components/forms'
import { CanonicalRules, Headline } from '../components/RuleSummary'
import { Banner, busy, SignButton, TxStatus, useTx, type TxState } from '../components/Tx'
import { Box, Button, ButtonLink, Count, Empty, Icon, PageHeader, SectionHead, Skeleton, Strip, StatusText, Tag } from '../components/ui'
import { shortAddress } from '../lib/address'
import { deniedReason, grantOf } from '../lib/activity'
import { ap2Errors, fromIssueJson } from '../lib/ap2'
import type { Approval, Grant, HoldEntry, SessionInfo, StreamEvent } from '../lib/api'
import { cn } from '../lib/cn'
import { checkDelegate, newDelegateForm, reusedSessionProblem, type DelegateField, type DelegateForm } from '../lib/delegateForm'
import { formatDate, formatDateTime, parseStored, payeeLabel, ruleLines, type Labels, labelsFor, knownName, formatShort, formatTime, inTime } from '../lib/grantForm'
import { countNodes, grantStatus, holdLabel, loadTree, otherGrantsOfAgent, statusLabel, type GrantNode } from '../lib/grants'
import { sessionLimitGnot } from '../lib/sizing'
import { addSession, bindAP2, decide, delegate, reclaim, revoke, withdraw } from '../lib/owner'
import { clearPending, loadPending, savePending } from '../lib/pending'
import { bridgeError, bridgeKey, commitBridge, stale, type BridgeKey } from '../lib/bridge'
import { parsePubKey } from '../lib/pubkey'
import { toGnot, toGnot2, toUgnot } from '../lib/units'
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
    <div className="mb-1.5 flex items-center gap-1.5 text-sm text-muted">
      <Link to="/grants" className="link">
        Grants
      </Link>
      <span aria-hidden>›</span>
      <span>#{id}</span>
    </div>
  )
  if (!valid || res.data === null) {
    return (
      <>
        {back}
        <Empty title={`Grant #${id} not found`} />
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
          <div className="grid grid-cols-[minmax(0,1fr)] gap-4 lg:grid-cols-3">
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
  const labels: Labels = labelsFor(address ?? '', cfg)
  return (
    <>
      {back}
      {sess.error !== undefined && sess.data === undefined && (
        <div className="mb-6">
          <Banner tone="warn" title="Couldn’t load your session keys" detail={String(sess.error)}>
            Revoke and key setup need them.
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
  const hosted = cfg?.bridgeAgents?.find((a) => a.address === g.agent)
  const bridgeBound = !!hosted
  const bridgeKeyGone = !pending?.bridgeAgent && bridgeBound
  const status = grantStatus(g)
  const isOwner = address === g.owner
  const session = sessions.find((s) => s.address === g.agent && !s.expired)
  const expiredSession = sessions.find((s) => s.address === g.agent && s.expired)
  const isRoot = g.parent === 0
  const { events } = useActivity()
  const signed = events.find((e) => (e.type === 'GrantOpened' || e.type === 'GrantDelegated') && grantOf(e) === String(g.id))?.time
  const gnoweb = (p: string) => (cfg?.gnoweb && p.startsWith('gno.land/') ? cfg.gnoweb + p.slice('gno.land'.length) : undefined)
  const extra = rules ? ruleLines(rules, g.approver, labels).filter((l) => ['Pull payments', 'Sub-grants', 'Starts', 'Payments'].includes(l.label) || (l.label === 'Per payment' && rules.min > 0n)) : []

  return (
    <div className="flex flex-col gap-6">
      <PageHeader
        className="mb-0"
        title={
          <span className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
            Grant #{g.id}
            {hosted && <span className="font-normal text-muted">{hosted.label}</span>}
            {status !== 'active' && <Tag tone={status === 'revoked' ? 'red' : 'neutral'}>{statusLabel[status]}</Tag>}
            {g.ap2Mandate && <Tag>AP2</Tag>}
          </span>
        }
        meta={
          <>
            {signed && (
              <>
                <span>Signed {formatDate(signed)}</span>
                <span>·</span>
              </>
            )}
            <span>{g.expires > 0 ? (status === 'expired' ? 'Ended ' : 'Ends ') + formatDate(g.expires) : 'No end date'}</span>
            {cfg && (
              <>
                <span>·</span>
                <Realm path={cfg.escrow} />
              </>
            )}
            {!isRoot && (
              <>
                <span>·</span>
                <span>
                  Sub-grant of{' '}
                  <Link to={'/grants/' + g.parent} className="link">
                    #{g.parent}
                  </Link>
                </span>
              </>
            )}
          </>
        }
        actions={<Actions data={data} isOwner={isOwner} session={session} sessionsReady={sessionsReady} reload={reload} />}
      />

      {address && !isOwner && (
        <Banner tone="warn" title="Read-only">
          Owner is {shortAddress(g.owner)}. Anyone can reclaim an expired hold.
        </Banner>
      )}

      <Asks grant={g} labels={labels} agentLabel={hosted?.label} />

      {isOwner && sessionsReady && g.keyType === 'session' && !session && status === 'active' &&
        (bridgeKeyGone ? (
          <Banner tone="warn" title="Hosted agent’s key is gone">
            Hosted agents get a new address per grant, so this grant can’t act again. Revoke and withdraw, or open a new grant.
          </Banner>
        ) : (
          <FinishSetup grant={g} expired={expiredSession} onDone={reload} />
        ))}
      {isOwner && session && pending?.bridgeAgent && pending.address === g.agent && !bridgeBound && status === 'active' && (
        <FinishBind grant={g} agent={pending.bridgeAgent} onDone={reload} />
      )}

      <div className="grid grid-cols-[minmax(0,1fr)] items-start gap-x-14 gap-y-5 lg:grid-cols-[auto_minmax(0,26rem)]">
        {isRoot ? (
          <Strip
            items={[
              { label: 'Free', value: <Hero value={g.free} /> },
              { label: 'Deposit', value: toGnot2(g.deposit) },
              { label: 'Paid', value: toGnot2(g.paid) },
              { label: 'Held', value: g.held > 0 ? toGnot2(g.held) : '0' },
            ]}
          />
        ) : (
          <p className="text-muted">
            Funded by grant{' '}
            <Link to={'/grants/' + g.root} className="link">
              #{g.root}
            </Link>{' '}
            · {toGnot(g.free)} GNOT free
          </p>
        )}
        {rules && (
          <div className="flex flex-col gap-3.5 lg:pt-1">
            <Bar label="Budget" used={BigInt(g.spent)} limit={rules.budget} />
            {rules.periodBudget > 0n && <Bar label={periodLabel[rules.period]} used={BigInt(g.periodSpent)} limit={rules.periodBudget} />}
          </div>
        )}
      </div>

      <div className="mt-2 grid grid-cols-[minmax(0,1fr)] gap-x-10 gap-y-10 lg:grid-cols-[minmax(0,1fr)_minmax(0,20rem)]">
        <div className="flex min-w-0 flex-col gap-10">
          <Payments grant={g} holds={data.holds} labels={labels} onChange={reload} />
          {data.tree.children.length > 0 && (
            <section>
              <SectionHead title="Sub-grants" aside={countNodes(data.tree)} />
              <Tree nodes={data.tree.children} />
            </section>
          )}
        </div>

        <div className="flex min-w-0 flex-col gap-10">
          <section>
            <details className="group">
              <summary className="mb-2.5 flex cursor-pointer list-none items-baseline gap-2 [&::-webkit-details-marker]:hidden">
                <h2 className="text-lg font-semibold">Rules</h2>
                <span className="link ml-auto text-sm">Raw rules</span>
              </summary>
              <code className="mb-3 block rounded-md bg-sunk px-3 py-2 font-mono text-[12.5px] break-all">{g.rules}</code>
            </details>
            {rules ? <Headline rules={rules} approver={g.approver} labels={labels} href={gnoweb} /> : <p className="text-muted">Can’t parse these rules.</p>}
            <dl className="mt-4 grid grid-cols-[8rem_minmax(0,1fr)] gap-x-4 border-t border-line pt-1">
              {extra.map((l) => (
                <Row key={l.label} label={l.label}>
                  {l.value}
                </Row>
              ))}
              <Row label="AP2">{g.ap2Mandate ? 'Required' : 'Not required'}</Row>
              {g.approver !== address && (
                <Row label="Approver">
                  <Address value={g.approver} />
                </Row>
              )}
            </dl>
          </section>

          <section>
            <SectionHead title={g.keyType === 'session' ? 'Session key' : 'Agent'} />
            {g.keyType === 'session' ? (
              sessionsReady ? (
                sessions.some((s) => s.address === g.agent) ? (
                  <SessionList sessions={sessions.filter((s) => s.address === g.agent)} onChange={reload} canRevoke={isOwner} detail />
                ) : (
                  <dl className="grid grid-cols-[7rem_minmax(0,1fr)] gap-x-4 border-t border-line pt-1">
                    <Row label="Agent">
                      <Address value={g.agent} />
                    </Row>
                    <Row label="Key">None on your account</Row>
                  </dl>
                )
              ) : (
                <p className="text-muted">Loading keys…</p>
              )
            ) : (
              <dl className="grid grid-cols-[7rem_minmax(0,1fr)] gap-x-4 border-t border-line pt-1">
                <Row label="Agent">
                  <Address value={g.agent} />
                  <span className="block text-13 text-muted">Own account</span>
                </Row>
              </dl>
            )}
          </section>
        </div>
      </div>
    </div>
  )
}

function Row({ label, children }: { label: string; children: ReactNode }) {
  return (
    <>
      <dt className="py-[7px] text-muted">{label}</dt>
      <dd className="min-w-0 py-[7px]">{children}</dd>
    </>
  )
}

// Hero is the one large figure: whole GNOT, superscript cents, plain unit.
function Hero({ value }: { value: number }) {
  const [whole, frac] = toGnot2(value).split('.')
  return (
    <span className="text-3xl font-medium tracking-[-0.015em]">
      {whole}
      {frac && <span className="cents">.{frac}</span>}
      <span className="ml-1 text-xl font-normal tracking-normal">GNOT</span>
    </span>
  )
}

function Tree({ nodes }: { nodes: GrantNode[] }) {
  return (
    <ul className="flex flex-col gap-1 border-l border-line pl-4">
      {nodes.map((n) => {
        const r = parseStored(n.grant.rules)
        const st = grantStatus(n.grant)
        return (
          <li key={n.grant.id} className="flex flex-col gap-2">
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1 py-1.5">
              <Link to={'/grants/' + n.grant.id} className="link font-medium">
                #{n.grant.id}
              </Link>
              <span className="text-13 text-muted">{shortAddress(n.grant.agent)}</span>
              {r && (
                <span className="text-sm text-muted">
                  {toGnot(n.grant.spent)} of {toGnot(r.budget)} GNOT spent
                </span>
              )}
              {st !== 'active' && <Tag tone={st === 'revoked' ? 'red' : 'neutral'}>{statusLabel[st]}</Tag>}
            </div>
            {n.children.length > 0 && <Tree nodes={n.children} />}
          </li>
        )
      })}
    </ul>
  )
}

// Asks is the approval flash: payments of this grant waiting for the
// connected approver, with Reject here and Review on the approvals page.
function Asks({ grant, labels, agentLabel }: { grant: Grant; labels: Labels; agentLabel?: string }) {
  const { approvals, reloadApprovals } = useActivity()
  const now = useNow(1000)
  const tx = useTx()
  const [task, setTask] = useState('')
  const rules = parseStored(grant.rules)
  const asks = (approvals ?? []).filter((a) => a.grant === String(grant.id) && a.deadline > now)
  if (asks.length === 0) return null
  return (
    <div className="flex flex-col gap-2">
      {asks.map((a) => (
        <div key={a.task} className="flex flex-col gap-3 rounded-md border border-warn-line bg-warn-fill px-4 py-3 md:flex-row md:items-center" data-ask={a.task}>
          <span className="hidden text-warn md:flex">
            <Icon name="clock" />
          </span>
          <p className="min-w-0 flex-1">
            {agentLabel ?? 'The agent'} wants to pay <b className="font-semibold">{toGnot2(a.amount)} GNOT</b> to {payeeLabel(a.payee, labels)}.
            {rules && rules.approveAbove > 0n && <> Over your {toGnot(rules.approveAbove)} GNOT approval threshold.</>}
          </p>
          <div className="flex items-center gap-2">
            <span className="mr-2 text-sm whitespace-nowrap text-warn">Expires {formatTime(a.deadline)} · {inTime(a.deadline, now)}</span>
            <SignButton
              variant="secondary"
              state={task === a.task ? tx.state : { phase: 'idle' }}
              disabled={busy(tx.state)}
              onClick={async () => {
                setTask(a.task)
                const s = await tx.run((c) => decide(c, a.task, false))
                if (s.phase === 'ok') reloadApprovals()
              }}
            >
              Reject
            </SignButton>
            <ButtonLink to={'/approvals/' + a.task}>Review</ButtonLink>
          </div>
        </div>
      ))}
      {task && <TxStatus state={tx.state} success="Rejected" />}
    </div>
  )
}

const holdTone = { held: 'amber', captured: 'green', voided: 'neutral', reclaimed: 'neutral' } as const

// Line is one row of the payments table: a hold, a payment waiting for
// approval, or one the escrow blocked.
interface Line {
  key: string
  payee: string
  amount: string
  paymentId: string
  height: number
  at?: number
  hold?: HoldEntry
  kind: 'hold' | 'approval' | 'blocked'
  reason?: string
}

function lines(grant: Grant, holds: HoldEntry[], approvals: Approval[], events: StreamEvent[]): Line[] {
  const id = String(grant.id)
  const asked = new Set(approvals.filter((a) => a.grant === id).map((a) => a.paymentId))
  const out: Line[] = holds.map((h) => ({
    key: h.key, payee: h.payee, amount: h.amount, paymentId: h.paymentId, height: h.height, at: h.hold?.at,
    hold: h, kind: !h.hold && asked.has(h.paymentId) ? 'approval' : 'hold',
  }))
  const seen = new Set(holds.map((h) => h.grant + '/' + h.paymentId))
  for (const a of approvals) {
    if (a.grant !== id || seen.has(a.grant + '/' + a.paymentId)) continue
    out.push({ key: 'ask:' + a.task, payee: a.payee, amount: String(a.amount), paymentId: a.paymentId, height: a.height, kind: 'approval' })
  }
  for (const e of events) {
    if (e.type !== 'Denied' || grantOf(e) !== id) continue
    out.push({ key: 'denied:' + e.id, payee: e.attrs.payee ?? '', amount: e.attrs.amount ?? '0', paymentId: e.attrs.paymentId ?? '', height: e.height, at: e.time, kind: 'blocked', reason: e.attrs.reason })
  }
  return out.sort((x, y) => y.height - x.height)
}

function Payments({ grant, holds, labels, onChange }: { grant: Grant; holds: HoldEntry[]; labels: Labels; onChange: () => void }) {
  const { approvals, events } = useActivity()
  const tx = useTx()
  const [key, setKey] = useState('')
  const now = useNow()
  const rows = lines(grant, holds, approvals ?? [], events)
  const allowed = parseStored(grant.rules)?.payees ?? []
  const blocked = rows.filter((r) => r.kind === 'blocked').length
  const reclaimButton = (r: Line) => (
    <SignButton
      variant="secondary"
      state={key === r.key ? tx.state : { phase: 'idle' }}
      disabled={busy(tx.state)}
      onClick={async () => {
        setKey(r.key)
        const s = await tx.run((c) => reclaim(c, r.key))
        if (s.phase === 'ok') onChange()
      }}
    >
      Reclaim
    </SignButton>
  )
  const view = (r: Line) => {
    const state = r.hold?.hold?.state
    const overdue = state === 'held' && r.hold!.hold!.deadline <= now
    const tag = r.kind === 'approval' ? <Tag tone="amber">Needs approval</Tag> : r.kind === 'blocked' ? <Tag tone="red">Blocked</Tag> : null
    const status =
      r.kind === 'blocked' ? (
        <span className="text-danger">{deniedReason(r.reason ?? '').replace(/^Blocked · /, '')}</span>
      ) : r.kind === 'approval' ? (
        'Waiting for you'
      ) : state ? (
        <>
          <StatusText tone={holdTone[state]} className="text-13">
            {holdLabel[state]}
          </StatusText>
          {state === 'held' && <> · {overdue ? 'Overdue' : 'until ' + formatShort(r.hold!.hold!.deadline)}</>}
        </>
      ) : (
        'Removed'
      )
    return { overdue, tag, status }
  }
  return (
    <section>
      <SectionHead title="Payments" aside={rows.length > 0 ? `${rows.length}${blocked > 0 ? ` · ${blocked} blocked` : ''}` : undefined} />
      {rows.length === 0 ? (
        <p className="text-muted">No payments</p>
      ) : (
        <>
          <Box className="relative hidden overflow-x-auto md:block">
            <table className="t">
              <thead>
                <tr>
                  <th>Payee</th>
                  <th>Payment</th>
                  <th>Block</th>
                  <th className="amt">GNOT</th>
                </tr>
              </thead>
              <tbody>
                {rows.map((r) => {
                  const v = view(r)
                  return (
                    <tr key={r.key}>
                      <td>
                        <Payee p={r.payee} labels={labels} allowed={allowed} tag={v.tag} />
                      </td>
                      <td>
                        <span className="flex flex-col leading-5">
                          {r.hold && r.kind === 'hold' ? (
                            <Link to={'/holds/' + r.hold.key} className="link max-w-[12rem] truncate" title={r.paymentId}>
                              {r.paymentId}
                            </Link>
                          ) : (
                            <span className="max-w-[12rem] truncate" title={r.paymentId}>
                              {r.paymentId || '—'}
                            </span>
                          )}
                          <span className="text-13 text-muted">
                            {v.status}
                            {r.at ? ' · ' + formatShort(r.at) : ''}
                          </span>
                        </span>
                        {v.overdue && <div className="mt-1.5">{reclaimButton(r)}</div>}
                      </td>
                      <td className="text-muted">{r.height > 0 ? r.height : '—'}</td>
                      <td className={cn('amt', r.kind === 'blocked' && 'font-normal text-muted line-through')}>{toGnot2(r.amount)}</td>
                    </tr>
                  )
                })}
              </tbody>
            </table>
          </Box>
          <ul className="border-t border-line md:hidden">
            {rows.map((r) => {
              const v = view(r)
              return (
                <li key={r.key} className="grid grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-x-3 gap-y-0.5 border-b border-line py-3">
                  <span className="row-span-2">
                    <Avatar name={knownName(r.payee, labels)} address={r.payee} />
                  </span>
                  <span className="truncate font-medium">{payeeTitle(r.payee, labels, allowed)}</span>
                  <span className={cn('text-right font-medium', r.kind === 'blocked' && 'font-normal text-muted line-through')}>{toGnot2(r.amount)}</span>
                  <span className="truncate text-13 text-muted">
                    {r.hold && r.kind === 'hold' ? (
                      <Link to={'/holds/' + r.hold.key} className="link">
                        {r.paymentId}
                      </Link>
                    ) : (
                      r.paymentId
                    )}{' '}
                    · {v.status}
                  </span>
                  <span className="text-right">{v.tag}</span>
                  {v.overdue && <div className="col-span-3 col-start-2 mt-1.5">{reclaimButton(r)}</div>}
                </li>
              )
            })}
          </ul>
        </>
      )}
      {key && (
        <div className="mt-3">
          <TxStatus state={tx.state} success="Reclaimed. The amount is free again." />
        </div>
      )}
    </section>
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
    <Box className="flex flex-col gap-3 border-warn-line bg-warn-fill p-4">
      <h2 className="text-lg font-semibold">Finish setup</h2>
      <p>Key is on chain. The hosted agent hasn’t picked it up.</p>
      {binding !== '' && binding !== 'binding' && <p className="text-sm text-danger">{binding}</p>}
      <div>
        <Button onClick={() => void bind()} disabled={binding === 'binding'}>
          {binding === 'binding' ? 'Sending key…' : 'Send key to agent'}
        </Button>
      </div>
    </Box>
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
    <Box className="flex flex-col gap-3 border-warn-line bg-warn-fill p-4">
      <h2 className="text-lg font-semibold">Finish setup</h2>
      <p>{expired ? 'Key expired. Replace it in one tx.' : 'No session key yet. The agent can’t act until you add one.'}</p>
      {!pending && (
        <Field label="Agent public key" error={err || undefined}>
          {(p) => <textarea {...p} rows={2} value={key} onChange={(e) => setKey(e.target.value)} className={inputClass + ' font-mono text-13'} spellCheck={false} />}
        </Field>
      )}
      {fromBridge ? (
        <dl className="flex flex-col gap-1 text-sm">
          <div className="flex justify-between gap-3">
            <dt className="text-muted">Key allowance</dt>
            <dd>{toGnot(lim!)} GNOT</dd>
          </div>
          <div className="flex justify-between gap-3">
            <dt className="text-muted">Key ends</dt>
            <dd>{formatDateTime(expires)}</dd>
          </div>
          <p className="text-13 text-muted">Set by the bridge. Gas + storage only.</p>
        </dl>
      ) : (
        <Field
          label="Key allowance"
          hint="Gas + storage, from your balance."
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
      <TxStatus state={tx.state} success={fromBridge ? 'Key on chain' : 'Session key active'} />
      {binding === 'binding' && <Banner tone="info" title="Sending key to the hosted agent…" />}
      {binding === 'bound' && <Banner tone="ok" title="Hosted agent ready" />}
      {binding !== '' && binding !== 'binding' && binding !== 'bound' && (
        <Banner tone="warn" title="The hosted agent hasn’t picked up its key.">
          <p>{binding}</p>
          <Button variant="secondary" className="mt-2" onClick={() => void bind()}>
            Try again
          </Button>
        </Banner>
      )}
    </Box>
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
  const [menu, setMenu] = useState(false)
  const canWithdraw = isOwner && g.free > 0
  const canDelegate = isOwner && active && !!rules && rules.subMax > 0n
  const canAP2 = isOwner && active && g.ap2Mandate === ''
  const canRevoke = isOwner && !g.revoked && sessionsReady
  // Why an owner can't use a main action, shown under the buttons.
  const why = isOwner
    ? [
        g.parent === 0 && !canWithdraw && 'Nothing free to withdraw',
        !canDelegate && (active ? 'Sub-grant limit is 0' : 'Sub-grants need an active grant'),
      ].filter(Boolean)
    : []
  const menuItem = (k: Open, title: string, hint: string, enabled: boolean, danger = false) => (
    <button
      type="button"
      role="menuitem"
      disabled={!enabled}
      onClick={() => {
        setMenu(false)
        setOpen(k)
      }}
      className="flex w-full cursor-pointer flex-col items-start rounded-sm px-3 py-2 text-left hover:bg-sunk disabled:cursor-not-allowed disabled:opacity-60"
    >
      <span className={cn('text-sm font-medium', danger && 'text-danger')}>{title}</span>
      <span className="text-13 text-muted">{hint}</span>
    </button>
  )
  return (
    <div className="flex flex-col gap-1.5 md:items-end">
      <div className="flex flex-wrap gap-2">
        {g.parent === 0 && (
          <Button variant="secondary" disabled={!canWithdraw} onClick={() => setOpen('withdraw')}>
            Withdraw <Count>{toGnot2(g.free)}</Count>
          </Button>
        )}
        <Button variant="secondary" disabled={!canDelegate} onClick={() => setOpen('delegate')}>
          Sub-grant
        </Button>
        <div
          className="relative"
          onBlur={(e) => !e.currentTarget.contains(e.relatedTarget as Node | null) && setMenu(false)}
          onKeyDown={(e) => e.key === 'Escape' && setMenu(false)}
        >
          <Button variant="secondary" aria-label="More actions" aria-haspopup="menu" aria-expanded={menu} onClick={() => setMenu((m) => !m)} className="w-[34px] px-0">
            <Icon name="more" />
          </Button>
          {menu && (
            <div role="menu" className="absolute right-0 z-20 mt-1 w-64 rounded-md border border-border bg-surface p-1 shadow-[0_8px_24px_rgba(30,34,60,0.12)]">
              {menuItem('ap2', 'Require AP2', g.ap2Mandate ? 'Already required' : 'Every payment needs a mandate', canAP2)}
              {menuItem('revoke', 'Revoke', g.revoked ? 'Already revoked' : 'Ends the grant. Unspent funds stay withdrawable.', canRevoke, true)}
            </div>
          )}
        </div>
      </div>
      {why.length > 0 && <p className="text-13 text-muted">{why.join(' · ')}</p>}

      <Dialog open={open === 'withdraw'} onClose={close} title="Withdraw">
        <WithdrawForm grant={g} onOk={onOk} />
      </Dialog>
      <Dialog open={open === 'delegate'} onClose={close} title="Sub-grant">
        <DelegateDialog grant={g} onOk={onOk} />
      </Dialog>
      <Dialog open={open === 'ap2'} onClose={close} title="Require AP2">
        <AP2Form grant={g} onOk={onOk} />
      </Dialog>
      <Dialog open={open === 'revoke'} onClose={close} title={`Revoke grant #${g.id}?`}>
        <RevokeForm grant={g} session={session} subgrants={countNodes(data.tree)} onCancel={close} onOk={onOk} />
      </Dialog>
    </div>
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
        {subgrants > 0 ? `The agent and its ${subgrants} sub-grant${subgrants > 1 ? 's' : ''} stop now.` : 'The agent stops now.'} Can’t be undone.
      </p>
      {grant.held > 0 && <p className="text-muted">{toGnot(grant.held)} GNOT held stays held until paid, voided or reclaimed.</p>}
      {session && !checkFailed && (
        <label className="flex items-start gap-2">
          <input
            type="checkbox"
            checked={alsoKey}
            onChange={(e) => setChoice(e.target.checked)}
            className="mt-1"
            disabled={done || others.loading}
          />
          <span>
            Also revoke the agent’s session key
            <span className="block text-13 text-muted">
              {others.loading
                ? 'Checking your other grants…'
                : checkFailed
                  ? ''
                  : shared
                  ? `Off. This key also serves grant${others.data!.length > 1 ? 's' : ''} ${others.data!.map((i) => '#' + i).join(', ')}.`
                  : 'Same tx. The key stops working.'}
            </span>
          </span>
        </label>
      )}
      {checkFailed && (
        <Banner tone="warn" title="Couldn’t check this key’s other grants" detail={String(others.error ?? '')}>
          Revoking it stops every grant it serves.
          <span className="mt-2 flex gap-4">
            <label className="flex items-center gap-1.5">
              <input type="radio" name="alsoKey" checked={choice === true} onChange={() => setChoice(true)} disabled={done} />
              Revoke the key too
            </label>
            <label className="flex items-center gap-1.5">
              <input type="radio" name="alsoKey" checked={choice === false} onChange={() => setChoice(false)} disabled={done} />
              Keep the key
            </label>
          </span>
        </Banner>
      )}
      <TxStatus state={tx.state} success="Grant revoked" />
      <div className="flex justify-end gap-2">
        <Button variant="secondary" onClick={onCancel} data-autofocus>
          {done ? 'Close' : 'Cancel'}
        </Button>
        {!done && (
          <SignButton state={tx.state} variant="danger" disabled={(!!session && others.loading) || needChoice} onClick={() => tx.run((c) => revoke(c, grant, session && alsoKey ? session : undefined)).then(onOk)}>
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
      <Field label="Amount" hint={`${toGnot(grant.free)} GNOT free (deposit − paid − held)`} error={err || undefined}>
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
        <Banner tone="info" title={`${toGnot(grant.held)} GNOT held`}>
          Becomes free only if voided or reclaimed.
        </Banner>
      )}
      <TxStatus state={tx.state} success={`Withdrew ${u ? toGnot(u) : ''} GNOT`} />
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
            className={inputClass + ' font-mono text-13'}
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
        {(p) => <TextInput {...p} value={hash} onChange={(e) => setHash(e.target.value.trim())} className="font-mono text-13" spellCheck={false} />}
      </Field>
      <Field label="Verifier key" error={key && errs.verifierKey}>
        {(p) => <TextInput {...p} value={key} onChange={(e) => setKey(e.target.value.trim())} className="font-mono text-13" spellCheck={false} />}
      </Field>
      <Banner tone="warn" title="Permanent">
        Every payment will need an attestation from this verifier. Plain Authorize and Charge fail with ap2_required.
      </Banner>
      <label className="flex items-center gap-2">
        <input type="checkbox" checked={ack} onChange={(e) => setAck(e.target.checked)} disabled={done} />I understand this is permanent
      </label>
      <TxStatus state={tx.state} success="AP2 mandate bound" />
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
  const labels: Labels = labelsFor(owner, cfg)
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
      <p className="text-muted">Funded by this grant’s deposit. Can’t exceed its rules.</p>
      <fieldset className="flex flex-col gap-1.5">
        <legend className="mb-1 font-medium">Sub-agent</legend>
        {(
          [
            ['account', 'Own account', 'Signs with its own g1 address. Pays its own gas.'],
            ['session', 'Session key', 'Its key becomes a session key on your account, Behalf realms only.'],
            ['bridge', 'Hosted agent', bridgeAgents.length === 0 ? 'None available' : 'Runs on this bridge. Gets a fresh key that you sign for.'],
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
              className="mt-1"
            />
            <span className="flex flex-col">
              <span className="font-medium">{title}</span>
              <span className="text-13 text-muted">{hint}</span>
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
          <Field label="Sub-agent public key" hint="gpub1… or base64. An active key on your account is reused." error={e('agentKey')}>
            {(p) => (
              <textarea
                {...p}
                rows={2}
                spellCheck={false}
                value={f.agentKey}
                onChange={(ev) => set('agentKey', ev.target.value)}
                className={inputClass + ' resize-none font-mono text-13'}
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
            label="Key allowance"
            hint={c.sessionExpires ? `Gas + storage, from your balance. Key ends ${formatDate(c.sessionExpires)}.` : 'Gas + storage, from your balance.'}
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
              />
              <span>{a.label}</span>
            </label>
          ))}
          {e('bridgeAgent') && <p className="text-13 text-danger">{e('bridgeAgent')}</p>}
          {key && (
            <p className="text-13 text-muted">
              {key.reuse
                ? `Reuses ${key.label}’s key.`
                : `Also registers its session key · until ${formatDate(key.expiresAt)} · ${toGnot(key.spendLimit)} GNOT key allowance.`}
            </p>
          )}
        </fieldset>
      )}
      <div className="grid grid-cols-[minmax(0,1fr)] gap-3 sm:grid-cols-2">
        <Field label="Budget" hint={parent ? `Max ${toGnot(parent.subMax)} GNOT` : undefined} error={e('budget')}>
          {(p) => <GnotInput {...p} value={f.budget} onChange={(ev) => set('budget', ev.target.value)} />}
        </Field>
        <Field label="Max per payment" hint={parent && parent.max > 0n ? `Max ${toGnot(parent.max)} GNOT` : undefined} error={e('maxPerCall')}>
          {(p) => <GnotInput {...p} value={f.maxPerCall} onChange={(ev) => set('maxPerCall', ev.target.value)} />}
        </Field>
        <Field label="Period cap" error={e('periodBudget')}>
          {(p) => <PeriodInput {...p} value={f.periodBudget} onChange={(ev) => set('periodBudget', ev.target.value)} period={f.period} onPeriod={(v) => set('period', v)} />}
        </Field>
        <Field label="Approval threshold" error={e('approveAbove')}>
          {(p) => <GnotInput {...p} value={f.approveAbove} onChange={(ev) => set('approveAbove', ev.target.value)} />}
        </Field>
        <Field label="Sub-grant limit" error={e('subMax')}>
          {(p) => <GnotInput {...p} value={f.subMax} onChange={(ev) => set('subMax', ev.target.value)} />}
        </Field>
        <Field label="Ends on" hint="Empty = same as this grant" error={e('expiry')}>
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
            />
            <span title={p}>{payeeLabel(p, labels)}</span>
          </label>
        ))}
        {e('payees') && <p className="text-13 text-danger">{e('payees')}</p>}
      </fieldset>
      {e('rules') && <p className="text-13 text-danger">{e('rules')}</p>}
      {ok && <CanonicalRules rules={c.stored} />}
      <TxStatus state={tx.state} success={tx.state.phase === 'ok' && tx.state.id ? `Sub-grant #${tx.state.id} created` : undefined} />
      {prepErr && (
        <Banner tone="danger" title="The sub-agent’s key isn’t ready.">
          {prepErr}
        </Banner>
      )}
      {tx.state.phase === 'refused' && tx.state.sent && (
        <p className="text-13 text-warn">Sent. Check Sub-grants before retrying, or you may create two.</p>
      )}
      {!done && (
        <SignButton state={tx.state} disabled={preparing} onClick={() => void sign()}>
          Sign in Adena
        </SignButton>
      )}
      {binding === 'binding' && <Banner tone="info" title="Sending key to the hosted agent…" />}
      {binding === 'bound' && <Banner tone="ok" title="Hosted agent ready" />}
      {key && !key.reuse && binding !== '' && binding !== 'binding' && binding !== 'bound' && (
        <Banner tone="warn" title="The hosted agent hasn’t picked up its key.">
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
