import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { Link } from 'react-router'
import { Address } from '../components/Copy'
import { ConnectGate } from '../components/ConnectGate'
import { Field, GnotInput, TextInput, inputClass, selectClass } from '../components/forms'
import { PayeePicker } from '../components/PayeePicker'
import { CanonicalRules, Headline, RuleList } from '../components/RuleSummary'
import { Banner, busy, SignButton, TxStatus, useTx } from '../components/Tx'
import { Badge, Button, Card, PageHeader, Spinner } from '../components/ui'
import { WalletError } from '../lib/adena'
import type { GasKey } from '../lib/api'
import { cn } from '../lib/cn'
import {
  checkGrant,
  formatDate,
  newGrantForm,
  STEP_FIELDS,
  type AgentKind,
  type CheckedGrant,
  type Field as FieldName,
  type GrantForm,
  type Labels,
  payeeLabel,
} from '../lib/grantForm'
import { shortAddress } from '../lib/address'
import { findNewGrant, grantIds } from '../lib/grants'
import { bridgeError, bridgeKey, commitBridge, stale, type BridgeKey } from '../lib/bridge'
import type { BridgeAgent } from '../lib/api'
import { addSession, openGrant } from '../lib/owner'
import { DEFAULT_PAYMENTS, sessionLimitGnot, storagePerPayment } from '../lib/sizing'
import { clearPending, savePending } from '../lib/pending'
import type { Period } from '../lib/rules'
import { toGnot } from '../lib/units'
import { useWallet } from '../wallet'

const STEPS = ['Agent', 'Limits', 'Review'] as const

export function GrantNew() {
  return (
    <>
      <PageHeader title="New grant" subtitle="Give your agent a warrant, not a wallet: a budget and rules it can’t break." />
      <ConnectGate what="grants">
        <Wizard />
      </ConnectGate>
    </>
  )
}

function Stepper({ step }: { step: number }) {
  return (
    <ol className="mb-8 flex items-center gap-2 text-sm" aria-label="Steps">
      {STEPS.map((s, i) => (
        <li key={s} className="flex flex-1 items-center gap-2" aria-current={i === step ? 'step' : undefined}>
          <span
            className={cn(
              'grid size-7 shrink-0 place-items-center rounded-full border text-xs font-semibold',
              i < step && 'border-accent bg-accent text-accent-fg',
              i === step && 'border-accent text-accent',
              i > step && 'border-border text-muted',
            )}
          >
            {i < step ? '✓' : i + 1}
          </span>
          <span className={cn('font-medium', i === step ? 'text-fg' : 'text-muted')}>{s}</span>
          {i < STEPS.length - 1 && <span className="h-px flex-1 bg-border" aria-hidden />}
        </li>
      ))}
    </ol>
  )
}

function Wizard() {
  const { address, cfg, wallet, api } = useWallet()
  // The owner is pinned when the wizard starts: an Adena account switch
  // never changes who signs or who the default approver is.
  const [owner, setOwner] = useState(address!)
  const me = owner
  const [form, setForm] = useState<GrantForm>(() => newGrantForm(new Date(), sessionLimitGnot(cfg)))
  const [depositLinked, setDepositLinked] = useState(true)
  const [step, setStep] = useState(0)
  const [shown, setShown] = useState<boolean[]>([false, false])
  const sentRef = useRef(false)
  const switched = address !== null && address !== owner
  const [bridge, setBridge] = useState<BridgeKey | null>(null)
  const [bridgeBusy, setBridgeBusy] = useState(false)
  const [bridgeErr, setBridgeErr] = useState('')
  const key = form.agentKind === 'bridge' && bridge && bridge.agent === form.bridgeAgent ? bridge : null
  const bridgeTtl = cfg?.bridgeAgents?.find((a) => a.name === form.bridgeAgent)?.maxTtlSeconds

  useEffect(() => {
    if (!wallet) return
    return wallet.onAccountChange(() => {
      if (!sentRef.current) setStep(0)
    })
  }, [wallet])

  const startOver = () => {
    setOwner(address!)
    setForm(newGrantForm(new Date(), sessionLimitGnot(cfg)))
    setDepositLinked(true)
    setShown([false, false])
    setBridge(null)
    setBridgeErr('')
    setStep(0)
  }
  const checked = useMemo(() => checkGrant(form, me, undefined, key, bridgeTtl), [form, me, key, bridgeTtl])
  const labels: Labels = { me, agents: cfg?.agents }

  const set = <K extends keyof GrantForm>(k: K, v: GrantForm[K]) =>
    setForm((f) => {
      const next = { ...f, [k]: v }
      if (k === 'budget' && depositLinked) next.deposit = v as string
      if (k === 'payees') next.charge = f.charge.filter((c) => (v as string[]).includes(c))
      return next
    })

  const stepErrors = (i: number) => STEP_FIELDS[i]!.filter((k) => checked.errors[k])
  const err = (k: FieldName) => (shown[step] ? checked.errors[k] : undefined)

  // drawKey has the bridge draw the agent's key for this owner.
  const drawKey = async (): Promise<boolean> => {
    setBridgeErr('')
    setBridgeBusy(true)
    try {
      const k = await bridgeKey(api, cfg!, form.bridgeAgent, owner, undefined, bridge)
      setBridge(k)
      const errs = STEP_FIELDS[1]!.filter((f) => checkGrant(form, me, undefined, k, bridgeTtl).errors[f])
      if (errs.length > 0) {
        showErrors(1, errs)
        return false
      }
      return true
    } catch (e) {
      setBridgeErr(bridgeError(e, owner))
      return false
    } finally {
      setBridgeBusy(false)
    }
  }

  const showErrors = (i: number, errs: FieldName[]) => {
    setShown((s) => s.map((v, j) => (j === i ? true : v)))
    document.querySelector<HTMLElement>(`[data-field="${errs[0]}"] input, [data-field="${errs[0]}"] textarea`)?.focus()
  }

  const next = async () => {
    if (stepErrors(step).length > 0) {
      showErrors(step, stepErrors(step))
      return
    }
    if (step === 1 && form.agentKind === 'bridge' && (!key || stale(key))) {
      if (!(await drawKey())) return
    }
    setStep(step + 1)
    window.scrollTo?.({ top: 0 })
  }

  return (
    <div>
      <Stepper step={step} />
      {switched && (
        <div className="mb-6">
          <Banner tone="warn" title={`Adena switched to ${shortAddress(address!)}.`}>
            <p>
              This grant is being set up for {shortAddress(owner)}. Switch Adena back to that account to continue, or start over as{' '}
              {shortAddress(address!)}.
            </p>
            <Button variant="secondary" className="mt-2" onClick={startOver}>
              Start over as {shortAddress(address!)}
            </Button>
          </Banner>
        </div>
      )}
      {step === 0 && <AgentStep form={form} set={set} err={err} checked={checked} owner={owner} />}
      {step === 1 && (
        <LimitsStep
          form={form}
          set={set}
          err={err}
          checked={checked}
          labels={labels}
          me={me}
          depositLinked={depositLinked}
          setDepositLinked={setDepositLinked}
        />
      )}
      {step === 2 && (
        <ReviewStep
          checked={checked}
          labels={labels}
          owner={owner}
          switched={switched}
          bridge={key}
          onRedraw={drawKey}
          onSent={() => (sentRef.current = true)}
          onBack={() => setStep(1)}
        />
      )}
      {bridgeErr && step >= 1 && (
        <div className="mt-6">
          <Banner tone="danger" title="The bridge agent can’t take this grant.">
            {bridgeErr}
          </Banner>
        </div>
      )}
      {step < 2 && (
        <div className="mt-8 flex items-center justify-between gap-3">
          {step > 0 ? (
            <Button variant="secondary" onClick={() => setStep(step - 1)}>
              Back
            </Button>
          ) : (
            <span />
          )}
          <div className="flex items-center gap-3">
            {shown[step] && stepErrors(step).length > 0 && (
              <span className="text-sm text-danger" role="alert">
                Fix the highlighted fields.
              </span>
            )}
            <Button onClick={() => void next()} disabled={switched || bridgeBusy}>
              {bridgeBusy && <Spinner />}
              {step === 0 ? 'Next: limits' : 'Review'}
            </Button>
          </div>
        </div>
      )}
    </div>
  )
}

type Setter = <K extends keyof GrantForm>(k: K, v: GrantForm[K]) => void
type ErrFn = (k: FieldName) => string | undefined

function Choice({
  value,
  current,
  onPick,
  title,
  disabled,
  badge,
  children,
}: {
  value: AgentKind
  current: AgentKind
  onPick: (v: AgentKind) => void
  title: string
  disabled?: boolean
  badge?: string
  children: ReactNode
}) {
  const on = value === current
  return (
    <label
      className={cn(
        'flex cursor-pointer gap-3 rounded-card border p-4 transition',
        on ? 'border-accent bg-accent/5' : 'border-border bg-surface hover:border-muted',
        disabled && 'cursor-not-allowed opacity-55 hover:border-border',
      )}
    >
      <input
        type="radio"
        name="agentKind"
        value={value}
        checked={on}
        disabled={disabled}
        onChange={() => onPick(value)}
        className="mt-1 accent-[var(--accent)]"
      />
      <span className="flex flex-col gap-1">
        <span className="flex items-center gap-2 font-medium">
          {title}
          {badge && <Badge>{badge}</Badge>}
        </span>
        <span className="text-sm text-muted">{children}</span>
      </span>
    </label>
  )
}

function AgentStep({ form, set, err, checked, owner }: { form: GrantForm; set: Setter; err: ErrFn; checked: CheckedGrant; owner: string }) {
  const { cfg } = useWallet()
  const bridgeAgents = cfg?.bridgeAgents ?? []
  return (
    <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_20rem]">
      <fieldset className="flex flex-col gap-3">
        <legend className="mb-3 text-lg font-semibold">Who is the agent?</legend>
        <Choice
          value="bridge"
          current={form.agentKind}
          onPick={(v) => {
            set('agentKind', v)
            if (form.bridgeAgent === '' && bridgeAgents.length > 0) set('bridgeAgent', bridgeAgents[0]!.name)
          }}
          title="Bridge agent"
          disabled={bridgeAgents.length === 0}
          badge={bridgeAgents.length === 0 ? 'None here' : undefined}
        >
          An agent this Behalf bridge runs. It gets a fresh key that only you authorize, and works for you until you revoke it.
        </Choice>
        <Choice value="session" current={form.agentKind} onPick={(v) => set('agentKind', v)} title="My own agent">
          Paste your agent’s public key. Behalf turns it into a session key on your account, limited to Behalf realms and a spend allowance you set.
        </Choice>
        <Choice value="account" current={form.agentKind} onPick={(v) => set('agentKind', v)} title="Agent with its own account">
          The agent already has a Gno account (g1…) and pays its own network fees.
        </Choice>
      </fieldset>

      <Card className="flex flex-col gap-4 self-start">
        {form.agentKind === 'session' && (
          <>
            <div data-field="agentKey">
              <Field label="Agent public key" hint="gpub1… or base64. Only the public half: the agent keeps its secret." error={err('agentKey')}>
                {(p) => (
                  <textarea
                    {...p}
                    rows={3}
                    spellCheck={false}
                    value={form.agentKey}
                    onChange={(e) => set('agentKey', e.target.value)}
                    placeholder="gpub1pgfj7ard9eg82cjtv4u4xetrwqer2dntxyfzxz3pq…"
                    className={inputClass + ' resize-none font-mono text-xs'}
                  />
                )}
              </Field>
            </div>
            {checked.agent && (
              <p className="flex flex-wrap items-center gap-2 text-sm">
                <span className="text-muted">Agent address</span>
                <Address value={checked.agent.address} />
              </p>
            )}
            <div data-field="sessionLimit">
              <Field
                label="Key spend allowance"
                hint={`What the key may spend from your balance itself: network fees, storage deposits (about ${storagePerPayment(cfg)} GNOT per payment) and anything it sends directly. Sized for about ${DEFAULT_PAYMENTS} payments. Grant payments come from the deposit.`}
                error={err('sessionLimit')}
              >
                {(p) => <GnotInput {...p} value={form.sessionLimit} onChange={(e) => set('sessionLimit', e.target.value)} />}
              </Field>
            </div>
          </>
        )}
        {form.agentKind === 'account' && (
          <div data-field="agentAddress">
            <Field label="Agent address" error={err('agentAddress')}>
              {(p) => (
                <TextInput
                  {...p}
                  value={form.agentAddress}
                  onChange={(e) => set('agentAddress', e.target.value.trim())}
                  placeholder="g1…"
                  spellCheck={false}
                  autoComplete="off"
                  className="font-mono"
                />
              )}
            </Field>
          </div>
        )}
        {form.agentKind === 'bridge' && (
          <fieldset className="flex flex-col gap-2" data-field="agent">
            <legend className="mb-1 text-sm font-medium">Which agent</legend>
            {bridgeAgents.map((a) => (
              <label key={a.name} className="flex items-start gap-2 text-sm">
                <input
                  type="radio"
                  name="bridgeAgent"
                  checked={form.bridgeAgent === a.name}
                  onChange={() => set('bridgeAgent', a.name)}
                  className="mt-1 accent-[var(--accent)]"
                />
                <span className="flex flex-col">
                  <span className="font-medium">{a.label}</span>
                  <span className="text-xs text-muted">{bridgeStatus(a, owner)}</span>
                </span>
              </label>
            ))}
            {err('agent') && <p className="text-xs text-danger">{err('agent')}</p>}
            <p className="text-xs text-muted">
              Its key is a session key on your account, limited to Behalf realms and an allowance for network fees and storage. Grant payments come from the
              deposit.
            </p>
          </fieldset>
        )}
      </Card>
    </div>
  )
}

function bridgeStatus(a: BridgeAgent, owner: string): string {
  const until = a.expiresAt ? ' until ' + formatDate(a.expiresAt) : ''
  if (!a.bound || (a.expiresAt && a.expiresAt * 1000 <= Date.now())) return 'Free: it gets a fresh key for this grant.'
  if (a.master === owner) return 'Already works for you' + until + ': this grant reuses its key.'
  return `Works for ${shortAddress(a.master ?? '')}${until}, unless they revoked its key.`
}

function Section({ title, children, hint }: { title: string; hint?: string; children: ReactNode }) {
  return (
    <section className="flex flex-col gap-4 border-b border-border pb-6 last:border-0 last:pb-0">
      <div>
        <h3 className="font-semibold">{title}</h3>
        {hint && <p className="text-sm text-muted">{hint}</p>}
      </div>
      {children}
    </section>
  )
}

function LimitsStep({
  form,
  set,
  err,
  checked,
  labels,
  me,
  depositLinked,
  setDepositLinked,
}: {
  form: GrantForm
  set: Setter
  err: ErrFn
  checked: CheckedGrant
  labels: Labels
  me: string
  depositLinked: boolean
  setDepositLinked: (v: boolean) => void
}) {
  const { cfg } = useWallet()
  const agents = cfg?.agents ?? []
  const bridgeTtl = cfg?.bridgeAgents?.find((a) => a.name === form.bridgeAgent)?.maxTtlSeconds
  const [otherApprover, setOtherApprover] = useState(form.approver !== '')
  const realmPayees = form.payees.filter((p) => p.startsWith('gno.land/r/'))

  return (
    <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_20rem]">
      <Card className="flex flex-col gap-6">
        <Section title="Money" hint="The deposit is locked in escrow. Whatever the agent doesn’t spend, you can withdraw.">
          <div className="grid gap-4 sm:grid-cols-2">
            <div data-field="budget">
              <Field label="Total budget" error={err('budget')}>
                {(p) => <GnotInput {...p} value={form.budget} onChange={(e) => set('budget', e.target.value)} />}
              </Field>
            </div>
            <div data-field="deposit">
              <Field label="Deposit" hint={depositLinked ? 'Same as the budget.' : 'At least the budget.'} error={err('deposit')}>
                {(p) => (
                  <GnotInput
                    {...p}
                    value={form.deposit}
                    onChange={(e) => {
                      setDepositLinked(false)
                      set('deposit', e.target.value)
                    }}
                  />
                )}
              </Field>
            </div>
          </div>
        </Section>

        <Section title="Spending limits">
          <div className="grid gap-4 sm:grid-cols-2">
            <div data-field="periodBudget">
              <Field label="Cap per period" hint="Leave empty for no periodic cap." error={err('periodBudget')}>
                {(p) => (
                  <div className="flex gap-2">
                    <div className="min-w-0 flex-1">
                      <GnotInput {...p} value={form.periodBudget} onChange={(e) => set('periodBudget', e.target.value)} />
                    </div>
                    <select
                      aria-label="Period"
                      value={form.period}
                      onChange={(e) => set('period', e.target.value as Period)}
                      className={selectClass}
                    >
                      <option value="hour">/ hour</option>
                      <option value="day">/ day</option>
                      <option value="week">/ week</option>
                    </select>
                  </div>
                )}
              </Field>
            </div>
            <div data-field="maxPerCall">
              <Field label="Max per payment" hint="Leave empty for no per-payment cap." error={err('maxPerCall')}>
                {(p) => <GnotInput {...p} value={form.maxPerCall} onChange={(e) => set('maxPerCall', e.target.value)} />}
              </Field>
            </div>
          </div>
        </Section>

        <Section title="Who it can pay" hint="Payments to anyone else are refused on chain, whatever the agent is told.">
          <div data-field="payees">
            <Field label="Payees" error={err('payees')}>
              {(p) => (
                <PayeePicker
                  id={p.id}
                  describedBy={p['aria-describedby']}
                  value={form.payees}
                  onChange={(v) => set('payees', v)}
                  agents={agents}
                  error={err('payees')}
                />
              )}
            </Field>
          </div>
        </Section>

        <Section title="Approval" hint="Payments above the threshold wait for a one-click approval.">
          <div className="grid gap-4 sm:grid-cols-2">
            <div data-field="approveAbove">
              <Field label="Ask for approval above" hint="Leave empty to never ask." error={err('approveAbove')}>
                {(p) => <GnotInput {...p} value={form.approveAbove} onChange={(e) => set('approveAbove', e.target.value)} />}
              </Field>
            </div>
            <fieldset className="flex flex-col gap-1.5" data-field="approver">
              <legend className="mb-1.5 text-sm font-medium">Approver</legend>
              <label className="flex items-center gap-2 text-sm">
                <input
                  type="radio"
                  name="approver"
                  checked={!otherApprover}
                  onChange={() => {
                    setOtherApprover(false)
                    set('approver', '')
                  }}
                  className="accent-[var(--accent)]"
                />
                Me <span className="font-mono text-xs text-muted">{shortAddress(me)}</span>
              </label>
              <label className="flex items-center gap-2 text-sm">
                <input type="radio" name="approver" checked={otherApprover} onChange={() => setOtherApprover(true)} className="accent-[var(--accent)]" />
                Someone else
              </label>
              {otherApprover && (
                <TextInput
                  aria-label="Approver address"
                  aria-invalid={err('approver') ? true : undefined}
                  value={form.approver}
                  onChange={(e) => set('approver', e.target.value.trim())}
                  placeholder="g1…"
                  spellCheck={false}
                  className="font-mono"
                />
              )}
              {err('approver') && <p className="text-xs text-danger">{err('approver')}</p>}
            </fieldset>
          </div>
        </Section>

        <Section title="Duration and sub-agents">
          <div className="grid gap-4 sm:grid-cols-2">
            <div data-field="expiry">
              {form.agentKind === 'bridge' ? (
                <div className="flex flex-col gap-1.5 text-sm">
                  <span className="font-medium">Ends</span>
                  <p className="text-muted">
                    With the agent’s key: bridge agents work for at most {Math.round((bridgeTtl ?? 86400) / 3600)} hours, then the grant ends too.
                  </p>
                  {err('expiry') && <p className="text-xs text-danger">{err('expiry')}</p>}
                </div>
              ) : (
                <Field label="Ends on" hint="The grant and the agent’s key stop working after this day." error={err('expiry')}>
                  {(p) => <TextInput {...p} type="date" value={form.expiry} onChange={(e) => set('expiry', e.target.value)} />}
                </Field>
              )}
            </div>
            <div data-field="subMax">
              <Field label="Sub-delegation cap" hint="How much the agent may pass on to other agents. 0 = none." error={err('subMax')}>
                {(p) => <GnotInput {...p} value={form.subMax} onChange={(e) => set('subMax', e.target.value)} />}
              </Field>
            </div>
          </div>
        </Section>

        <details className="rounded-lg border border-border">
          <summary className="cursor-pointer px-4 py-3 text-sm font-medium select-none">Advanced</summary>
          <div className="grid gap-4 border-t border-border p-4 sm:grid-cols-2">
            <div data-field="min">
              <Field label="Min per payment" error={err('min')}>
                {(p) => <GnotInput {...p} value={form.min} onChange={(e) => set('min', e.target.value)} />}
              </Field>
            </div>
            <div data-field="recurrence">
              <Field label={`Max payments per ${form.period}`} error={err('recurrence')}>
                {(p) => <TextInput {...p} inputMode="numeric" value={form.recurrence} onChange={(e) => set('recurrence', e.target.value)} />}
              </Field>
            </div>
            <div data-field="notBefore">
              <Field label="Starts on" hint="Leave empty to start now." error={err('notBefore')}>
                {(p) => <TextInput {...p} type="date" value={form.notBefore} onChange={(e) => set('notBefore', e.target.value)} />}
              </Field>
            </div>
            <fieldset className="flex flex-col gap-1.5" data-field="charge">
              <legend className="mb-1.5 text-sm font-medium">May pull payments</legend>
              {realmPayees.length === 0 ? (
                <p className="text-xs text-muted">Add a realm payee to let it charge the grant directly (subscriptions).</p>
              ) : (
                realmPayees.map((p) => (
                  <label key={p} className="flex items-center gap-2 text-sm">
                    <input
                      type="checkbox"
                      checked={form.charge.includes(p)}
                      onChange={(e) => set('charge', e.target.checked ? [...form.charge, p] : form.charge.filter((c) => c !== p))}
                      className="accent-[var(--accent)]"
                    />
                    {payeeLabel(p, labels)}
                  </label>
                ))
              )}
              {err('charge') && <p className="text-xs text-danger">{err('charge')}</p>}
            </fieldset>
          </div>
        </details>
      </Card>

      <aside className="lg:sticky lg:top-20 lg:self-start">
        <Card className="flex flex-col gap-3">
          <h3 className="text-xs font-semibold tracking-wider text-muted uppercase">In plain English</h3>
          {checked.rules ? (
            <>
              <Headline rules={checked.rules} approver={checked.approver} labels={labels} className="text-base font-medium" />
              <RuleList rules={checked.rules} approver={checked.approver} labels={labels} />
            </>
          ) : form.payees.length === 0 ? (
            <p className="text-sm text-muted" aria-live="polite">
              Add at least one payee to see the summary.
            </p>
          ) : (
            <ul className="flex flex-col gap-1 text-sm text-danger" aria-live="polite">
              {STEP_FIELDS[1]!.filter((k) => checked.errors[k]).map((k) => (
                <li key={k}>{checked.errors[k]}</li>
              ))}
            </ul>
          )}
        </Card>
      </aside>
    </div>
  )
}

type Mode = 'together' | 'split'
type Landing = 'idle' | 'confirming' | 'lost' | 'checking' | 'offerSplit' | 'noSplit' | 'redrawn'

const POLL_MS = 1500

function ReviewStep({
  checked,
  labels,
  owner,
  switched,
  bridge,
  onRedraw,
  onSent,
  onBack,
}: {
  checked: CheckedGrant
  labels: Labels
  owner: string
  switched: boolean
  bridge: BridgeKey | null
  onRedraw: () => Promise<boolean>
  onSent: () => void
  onBack: () => void
}) {
  const { cfg, api } = useWallet()
  const tx = useTx(owner)
  const [mode, setMode] = useState<Mode>('together')
  const [landing, setLanding] = useState<Landing>('idle')
  const [landed, setLanded] = useState<string | null>(null)
  const [snapError, setSnapError] = useState(false)
  const live = useRef(true)
  useEffect(() => {
    live.current = true
    return () => {
      live.current = false
    }
  }, [])
  const agent = checked.agent!
  const rules = checked.rules!
  const isSession = agent.keyType === 'session'
  const withSession = isSession && mode === 'together' && !bridge?.reuse
  const [bind, setBind] = useState<{ phase: 'idle' | 'binding' | 'bound' | 'failed'; msg?: string }>({ phase: 'idle' })
  // bindAgent asks the bridge to take the key once its session is on chain.
  const bindAgent = async () => {
    if (!bridge || bridge.reuse) return
    setBind({ phase: 'binding' })
    try {
      await commitBridge(api, bridge.agent, bridge.address)
      if (live.current) setBind({ phase: 'bound' })
    } catch (e) {
      if (live.current) setBind({ phase: 'failed', msg: bridgeError(e, owner) })
    }
  }
  const gasKeys: GasKey[] = withSession ? ['OpenGrant', 'CreateSession'] : ['OpenGrant']
  const fee = gasKeys.reduce((s, k) => s + BigInt(cfg?.gas[k]?.fee ?? 0), 0n)

  const land = (id: string) => {
    if (!live.current) return
    setLanded(id)
    if (isSession && !withSession && agent.any) {
      savePending(id, {
        key: agent.any, address: agent.address, expires: checked.expires, limit: checked.sessionLimit.toString(),
        ...(bridge ? { bridgeAgent: bridge.agent } : {}),
      })
    }
    if (withSession && bridge) void bindAgent()
  }

  // pollFor looks for the grant this tx opened, for at most ms.
  const pollFor = async (known: Set<string>, ms: number): Promise<string | null> => {
    const end = Date.now() + ms
    while (live.current) {
      try {
        const id = await findNewGrant(api, owner, known, agent.address)
        if (id) return id
      } catch {
        // retried
      }
      if (Date.now() > end) return null
      await new Promise((r) => setTimeout(r, POLL_MS))
    }
    return null
  }

  const sign = async () => {
    setSnapError(false)
    if (bridge && stale(bridge)) {
      // An old waiting key may be gone from the bridge: sign a fresh one.
      if (await onRedraw()) setLanding('redrawn')
      return
    }
    if (landing === 'redrawn' || landing === 'noSplit') setLanding('idle')
    let known: Set<string>
    try {
      known = await grantIds(api, owner)
    } catch {
      setSnapError(true)
      return
    }
    onSent()
    const s = await tx.run((c) => openGrant(c, checked, withSession))
    if (s.phase === 'ok' && s.id) land(s.id)
    else if (s.phase === 'refused' && s.sent) {
      if (s.id) land(s.id)
      else {
        setLanding('confirming')
        const id = await pollFor(known, 60_000)
        if (id) land(id)
        else if (live.current) setLanding('lost')
      }
    } else if (s.phase === 'error' && withSession && s.error instanceof WalletError && s.error.kind === 'other') {
      // Adena refusing the combined tx falls back to two transactions,
      // unless the grant landed anyway.
      setLanding('checking')
      const id = await pollFor(known, 3_000)
      if (id) land(id)
      else if (live.current) setLanding(bridge ? 'noSplit' : 'offerSplit')
    }
  }

  const sent = landed !== null || landing === 'confirming' || landing === 'lost' || tx.state.phase === 'ok' || (tx.state.phase === 'refused' && tx.state.sent)
  // A refused-but-sent tx without a grant id is found by polling.
  const unverified = tx.state.phase === 'refused' && tx.state.sent && !tx.state.id
  const needsSecond = landed && isSession && mode === 'split' && !bridge?.reuse

  return (
    <div className="grid gap-6 lg:grid-cols-[minmax(0,1fr)_20rem]">
      <Card className="flex flex-col gap-6">
        <div>
          <h3 className="text-xs font-semibold tracking-wider text-muted uppercase">Your agent</h3>
          <Headline rules={rules} approver={checked.approver} labels={labels} className="mt-2 text-xl font-semibold tracking-tight" />
        </div>
        <RuleList rules={rules} approver={checked.approver} labels={labels} />
        <dl className="grid gap-3 text-sm sm:grid-cols-2">
          <div>
            <dt className="text-muted">Agent</dt>
            <dd className="mt-0.5 flex items-center gap-2">
              <Address value={agent.address} />
              <Badge>{isSession ? 'session key' : 'account'}</Badge>
            </dd>
          </div>
          <div>
            <dt className="text-muted">Approver</dt>
            <dd className="mt-0.5">{checked.approver === owner ? 'You' : <Address value={checked.approver} />}</dd>
          </div>
        </dl>
        {bridge && (
          <Banner tone="info" title={`${bridge.label}’s key`}>
            {bridge.reuse
              ? `This grant reuses the key ${bridge.label} already holds for you (until ${formatDate(bridge.expiresAt)}). Nothing else is signed for it.`
              : `This transaction also registers the key the bridge drew for ${bridge.label} as a session key on your account: it can call Behalf realms (gno.land/r/${shortAddress(cfg?.namespace ?? '')}/…) until ${formatDate(checked.expires)} and spend up to ${toGnot(checked.sessionLimit)} GNOT of your balance. That covers fees + storage, not payments (those come from the grant). The secret half never leaves the bridge; revoke the key any time on the Sessions page.`}
          </Banner>
        )}
        {isSession && !bridge && (
          <Banner tone="info" title="The agent’s session key">
            A key on your account that can call Behalf realms (gno.land/r/{shortAddress(cfg?.namespace ?? '')}/…, including its agents) until{' '}
            {formatDate(checked.expires)}. It may spend up to {toGnot(checked.sessionLimit)} GNOT of your balance itself: network fees, storage
            deposits (about {storagePerPayment(cfg)} GNOT per payment) and anything it sends directly. Grant payments come from the deposit, not
            from this. You can revoke it any time.
          </Banner>
        )}
        <CanonicalRules rules={checked.stored} />
      </Card>

      <aside className="flex flex-col gap-4 lg:sticky lg:top-20 lg:self-start">
        <Card className="flex flex-col gap-3">
          <dl className="flex flex-col gap-2 text-sm">
            <div className="flex justify-between">
              <dt className="text-muted">Deposit (escrow)</dt>
              <dd className="font-medium tabular-nums">{toGnot(checked.deposit)} GNOT</dd>
            </div>
            <div className="flex justify-between">
              <dt className="text-muted">Network fee</dt>
              <dd className="tabular-nums">{toGnot(fee)} GNOT</dd>
            </div>
            <div className="flex justify-between border-t border-border pt-2">
              <dt className="font-medium">You send</dt>
              <dd className="font-semibold tabular-nums">{toGnot(checked.deposit + fee)} GNOT</dd>
            </div>
          </dl>
          {!sent && (
            <>
              <SignButton state={tx.state} onClick={sign} className="w-full" disabled={landing === 'checking' || switched}>
                Sign in Adena
              </SignButton>
              <Button variant="ghost" onClick={onBack} disabled={busy(tx.state) || landing === 'checking'}>
                Edit limits
              </Button>
            </>
          )}
          {snapError && <Banner tone="danger" title="Can’t reach the Behalf bridge.">Nothing was sent. Try again in a moment.</Banner>}
          {unverified || landing === 'checking' ? null : (
            <TxStatus state={tx.state} success={tx.state.phase === 'ok' && tx.state.id ? `Grant #${tx.state.id} is open.` : undefined} />
          )}
          {landing === 'checking' && (
            <Banner tone="info" title={<span className="inline-flex items-center gap-2"><Spinner /> Checking whether the grant was opened…</span>} />
          )}
          {unverified && !landed && landing !== 'lost' && (
            <Banner tone="info" title={<span className="inline-flex items-center gap-2"><Spinner /> Sent, confirming…</span>}>
              The transaction went out. Waiting for the grant to appear on chain; don’t sign again.
            </Banner>
          )}
          {unverified && landed && <Banner tone="ok" title={`Grant #${landed} is open.`} />}
          {landing === 'lost' && !landed && (
            <Banner tone="warn" title="Sent, not confirmed yet.">
              It will appear in <Link to="/grants" className="underline">your grants</Link> once the chain confirms it. Don’t sign again.
            </Banner>
          )}
          {landing === 'redrawn' && (
            <Banner tone="info" title="The agent got a fresh key.">
              The one drawn earlier was over 10 minutes old, so the bridge drew a new one. Check the agent address and sign again.
            </Banner>
          )}
          {landing === 'noSplit' && (
            <Banner tone="danger" title="Adena couldn’t sign the grant and the agent’s key together.">
              A bridge agent needs both in one transaction, so nothing was sent. Try again, or update Adena.
            </Banner>
          )}
          {landing === 'offerSplit' && (
            <Banner tone="warn" title="Adena couldn’t sign both steps at once.">
              <p>Open the grant first, then give the agent its key in a second signature.</p>
              <Button
                variant="secondary"
                className="mt-2"
                onClick={() => {
                  setMode('split')
                  setLanding('idle')
                  tx.reset()
                }}
              >
                Continue in two steps
              </Button>
            </Banner>
          )}
        </Card>
        {needsSecond && <FinishSetupStep id={landed} checked={checked} owner={owner} switched={switched} onDone={() => void bindAgent()} />}
        {bridge && !bridge.reuse && bind.phase !== 'idle' && (
          <BindStatus label={bridge.label} state={bind} retry={() => void bindAgent()} />
        )}
        {landed && <Opened id={landed} expected={checked.stored} owner={owner} />}
      </aside>
    </div>
  )
}

function BindStatus({ label, state, retry }: { label: string; state: { phase: string; msg?: string }; retry: () => void }) {
  if (state.phase === 'binding') {
    return <Banner tone="info" title={<span className="inline-flex items-center gap-2"><Spinner /> Handing the key to {label}…</span>} />
  }
  if (state.phase === 'bound') return <Banner tone="ok" title={`${label} is live with its new key.`} />
  return (
    <Banner tone="warn" title={`${label} hasn’t taken its key yet.`}>
      <p>{state.msg}</p>
      <Button variant="secondary" className="mt-2" onClick={retry}>
        Try again
      </Button>
    </Banner>
  )
}

function FinishSetupStep({
  id,
  checked,
  owner,
  switched,
  onDone,
}: {
  id: string
  checked: CheckedGrant
  owner: string
  switched: boolean
  onDone: () => void
}) {
  const second = useTx(owner)
  const agent = checked.agent!
  return (
    <Card className="flex flex-col gap-3">
      <h3 className="font-semibold">Finish setup</h3>
      <p className="text-sm text-muted">Give the agent its session key so it can act on grant #{id}.</p>
      {second.state.phase !== 'ok' && (
        <SignButton
          disabled={switched}
          state={second.state}
          onClick={async () => {
            const s = await second.run((c) => addSession(c, agent.any!, agent.address, checked.expires, checked.sessionLimit))
            if (s.phase === 'ok') {
              clearPending(id)
              onDone()
            }
          }}
        >
          Create session key in Adena
        </SignButton>
      )}
      <TxStatus state={second.state} success="The agent’s key is live." />
    </Card>
  )
}

// Opened shows the stored rules next to the reviewed ones and waits for the
// grant to appear in the owner's list.
function Opened({ id, expected, owner }: { id: string; expected: string; owner: string }) {
  const { api } = useWallet()
  const [stored, setStored] = useState<string | null>(null)
  const [listed, setListed] = useState<'wait' | 'yes' | 'slow'>('wait')

  useEffect(() => {
    let live = true
    const started = Date.now()
    const wait = () => new Promise((r) => setTimeout(r, POLL_MS))
    const readRules = async () => {
      for (let i = 0; live && i < 20; i++) {
        try {
          const g = await api.grant(id)
          if (g) {
            if (live) setStored(g.rules)
            return
          }
        } catch {
          // retried
        }
        await wait()
      }
    }
    const poll = async () => {
      while (live) {
        try {
          const { grants } = await api.grants(owner)
          if (grants.some((g) => g.id === id)) {
            if (live) setListed('yes')
            return
          }
        } catch {
          // retried below
        }
        if (Date.now() - started > 30000) {
          if (live) setListed('slow')
          return
        }
        await wait()
      }
    }
    void readRules()
    void poll()
    return () => {
      live = false
    }
  }, [api, id, owner])

  const same = stored !== null && stored === expected
  return (
    <Card className="flex flex-col gap-3">
      <div className="flex items-center justify-between">
        <h3 className="font-semibold">Grant #{id}</h3>
        {stored !== null && <Badge tone={same ? 'ok' : 'danger'}>{same ? 'Rules match' : 'Rules differ'}</Badge>}
      </div>
      <div className="flex flex-col gap-2 text-xs">
        <p className="text-muted">You reviewed</p>
        <code className="rounded-lg bg-bg p-2 font-mono break-all">{expected}</code>
        <p className="text-muted">Stored on chain</p>
        <code className="rounded-lg bg-bg p-2 font-mono break-all">{stored ?? '…'}</code>
      </div>
      <p className="flex items-center gap-2 text-sm text-muted" aria-live="polite">
        {listed === 'wait' && (
          <>
            <Spinner /> Adding it to your grants…
          </>
        )}
        {listed === 'yes' && <span className="text-ok">Listed in your grants.</span>}
        {listed === 'slow' && 'The list is catching up; it will appear shortly.'}
      </p>
      <div className="flex gap-2">
        <Link to={'/grants/' + id} className="flex-1 rounded-lg bg-accent px-4 py-2 text-center text-sm font-semibold text-accent-fg hover:brightness-110">
          View grant
        </Link>
        <Link to="/grants" className="rounded-lg border border-border px-4 py-2 text-sm hover:border-muted">
          All grants
        </Link>
      </div>
    </Card>
  )
}
