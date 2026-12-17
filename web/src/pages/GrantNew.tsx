import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react'
import { Link, useLocation } from 'react-router'
import { Address } from '../components/Copy'
import { ConnectGate } from '../components/ConnectGate'
import { Field, GnotInput, PeriodInput, TextInput, inputClass } from '../components/forms'
import { PayeePicker } from '../components/PayeePicker'
import { CanonicalRules, Headline, RuleList } from '../components/RuleSummary'
import { Banner, busy, SignButton, TxStatus, useTx } from '../components/Tx'
import { Avatar } from '../components/Avatar'
import { Box, Button, ButtonLink, buttonClass, Icon, PageHeader, Spinner, Tag } from '../components/ui'
import { WalletError } from '../lib/adena'
import type { GasKey } from '../lib/api'
import { cn } from '../lib/cn'
import {
  checkGrant,
  dayEnd,
  formatDate,
  labelsFor,
  demoGrantForm,
  halfOf,
  newGrantForm,
  type DemoPrefill,
  STEP_FIELDS,
  type AgentKind,
  type CheckedGrant,
  type Field as FieldName,
  type GrantForm,
  type Labels,
} from '../lib/grantForm'
import { shortAddress } from '../lib/address'
import { findNewGrant, grantIds } from '../lib/grants'
import { bridgeError, bridgeExpiry, bridgeKey, bridgeTtlFor, commitBridge, ownerPicksEnd, stale, type BridgeKey } from '../lib/bridge'
import type { BridgeAgent } from '../lib/api'
import { addSession, openGrant } from '../lib/owner'
import { DEFAULT_PAYMENTS, sessionLimitGnot, storagePerPayment } from '../lib/sizing'
import { clearPending, savePending } from '../lib/pending'
import { toGnot, toGnot2 } from '../lib/units'
import { useWallet } from '../wallet'

const STEPS = ['Agent', 'Limits', 'Review'] as const
const STEP_TITLES = ['Choose the agent', 'Set limits', 'Review'] as const

export function GrantNew() {
  const { address } = useWallet()
  if (address) return <Wizard />
  return (
    <>
      <PageHeader title="New grant" />
      <ConnectGate what="grants">
        <Wizard />
      </ConnectGate>
    </>
  )
}

function Stepper({ step }: { step: number }) {
  return (
    <ol className="flex items-center gap-1.5 text-sm text-muted" aria-label="Steps">
      {STEPS.map((s, i) => (
        <li key={s} className="flex items-center gap-1.5" aria-current={i === step ? 'step' : undefined}>
          <span className={cn(i === step && 'font-medium text-fg', i < step && 'text-accent')}>{s}</span>
          {i < STEPS.length - 1 && <span aria-hidden>›</span>}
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
  const demo = (useLocation().state as { demo?: DemoPrefill } | null)?.demo
  const freshForm = () => (demo ? demoGrantForm(new Date(), sessionLimitGnot(cfg), demo) : newGrantForm(new Date(), sessionLimitGnot(cfg)))
  const [form, setForm] = useState<GrantForm>(freshForm)
  const [approveTouched, setApproveTouched] = useState(!!demo)
  const [depositLinked, setDepositLinked] = useState(true)
  const [step, setStep] = useState(0)
  const [shown, setShown] = useState<boolean[]>([false, false])
  const sentRef = useRef(false)
  const switched = address !== null && address !== owner
  const [bridge, setBridge] = useState<BridgeKey | null>(null)
  const [bridgeBusy, setBridgeBusy] = useState(false)
  const [bridgeErr, setBridgeErr] = useState('')
  const key = form.agentKind === 'bridge' && bridge && bridge.agent === form.bridgeAgent ? bridge : null
  const bridgeAgent = cfg?.bridgeAgents?.find((a) => a.name === form.bridgeAgent)
  const bridgeTtl = bridgeTtlFor(bridgeAgent, me)
  const pickEnd = ownerPicksEnd(bridgeAgent, me)

  useEffect(() => {
    if (!wallet) return
    return wallet.onAccountChange(() => {
      if (!sentRef.current) setStep(0)
    })
  }, [wallet])

  const startOver = () => {
    setOwner(address!)
    setForm(freshForm())
    setApproveTouched(!!demo)
    setDepositLinked(true)
    setShown([false, false])
    setBridge(null)
    setBridgeErr('')
    setStep(0)
  }
  const checked = useMemo(() => checkGrant(form, me, undefined, key, bridgeTtl, pickEnd), [form, me, key, bridgeTtl, pickEnd])
  const labels: Labels = labelsFor(me, cfg)

  const set = <K extends keyof GrantForm>(k: K, v: GrantForm[K]) => {
    if (k === 'approveAbove') setApproveTouched(true)
    setForm((f) => {
      const next = { ...f, [k]: v }
      if (k === 'budget' && depositLinked) next.deposit = v as string
      if (k === 'maxPerCall' && !approveTouched) next.approveAbove = halfOf(v as string) ?? f.approveAbove
      if (k === 'payees') next.charge = f.charge.filter((c) => (v as string[]).includes(c))
      return next
    })
  }

  const stepErrors = (i: number) => STEP_FIELDS[i]!.filter((k) => checked.errors[k])
  const err = (k: FieldName) => (shown[step] ? checked.errors[k] : undefined)

  // drawKey has the bridge draw the agent's key for this owner.
  const drawKey = async (): Promise<boolean> => {
    setBridgeErr('')
    setBridgeBusy(true)
    try {
      const k = await bridgeKey(api, cfg!, form.bridgeAgent, owner, pickEnd ? (dayEnd(form.expiry) ?? undefined) : undefined, bridge)
      setBridge(k)
      const errs = STEP_FIELDS[1]!.filter((f) => checkGrant(form, me, undefined, k, bridgeTtl, pickEnd).errors[f])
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
    if (step === 1 && form.agentKind === 'bridge' && (!key || stale(key) || (!key.reuse && key.expiresAt !== checked.expires))) {
      if (!(await drawKey())) return
    }
    setStep(step + 1)
    window.scrollTo?.({ top: 0 })
  }

  const head = (
    <>
      <h1 className="text-2xl font-medium">{STEP_TITLES[step]}</h1>
      {switched && (
        <Banner tone="warn" title={`Adena switched to ${shortAddress(address!)}`}>
          <p>Switch back to {shortAddress(owner)}, or start over.</p>
          <Button variant="secondary" className="mt-2" onClick={startOver}>
            Start over as {shortAddress(address!)}
          </Button>
        </Banner>
      )}
      {bridgeErr && step >= 1 && (
        <Banner tone="danger" title="Hosted agent unavailable">
          {bridgeErr}
        </Banner>
      )}
    </>
  )
  const nav = (
    <div className="flex flex-col gap-2">
      {shown[step] && stepErrors(step).length > 0 && (
        <span className="text-sm text-danger" role="alert">
          Fix the highlighted fields.
        </span>
      )}
      <div className="flex gap-2">
        {step > 0 && (
          <Button variant="secondary" size="lg" onClick={() => setStep(step - 1)}>
            Back
          </Button>
        )}
        <Button size="lg" className="flex-1" onClick={() => void next()} disabled={switched || bridgeBusy}>
          {bridgeBusy && <Spinner />}
          {step === 0 ? 'Next' : 'Review'}
        </Button>
      </div>
    </div>
  )
  const hosted = key ? key.label : form.agentKind === 'bridge' ? cfg?.bridgeAgents?.find((a) => a.name === form.bridgeAgent)?.label : undefined
  const agentAddr = checked.agent?.address

  return (
    <div className="fixed inset-0 z-40 overflow-y-auto bg-bg">
      <div className="sticky top-0 z-10 flex min-h-14 flex-wrap items-center gap-x-4 gap-y-1 border-b border-line bg-bg px-3 py-2 md:px-6">
        <Link to="/grants" aria-label="Close" className={buttonClass('quiet', 'md', 'w-[34px] px-0')}>
          <Icon name="close" />
        </Link>
        <span className="font-semibold">New grant</span>
        <Stepper step={step} />
        {(hosted || agentAddr) && (
          <span className="ml-auto hidden items-center gap-2 text-sm sm:flex">
            <Avatar name={hosted} address={agentAddr} size={20} />
            {hosted && <span className="font-medium">{hosted}</span>}
            {agentAddr && <span className="text-muted">{shortAddress(agentAddr)}</span>}
          </span>
        )}
      </div>
      <div className="mx-auto grid w-full max-w-[1144px] grid-cols-[minmax(0,1fr)] gap-10 px-4 pt-6 pb-20 md:px-10 md:pt-8 lg:grid-cols-[minmax(0,740px)_300px] lg:justify-center lg:gap-16">
        {step === 0 && <AgentStep form={form} set={set} err={err} checked={checked} owner={owner} head={head} nav={nav} />}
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
            head={head}
            nav={nav}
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
            head={head}
          />
        )}
      </div>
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
    <label className={cn('flex cursor-pointer gap-3 border-b border-line py-3 last:border-0', disabled && 'cursor-not-allowed opacity-55')}>
      <input type="radio" name="agentKind" value={value} checked={on} disabled={disabled} onChange={() => onPick(value)} className="mt-1" />
      <span className="flex flex-col">
        <span className="flex items-center gap-2 font-medium">
          {title}
          {badge && <Tag>{badge}</Tag>}
        </span>
        <span className="text-sm text-muted">{children}</span>
      </span>
    </label>
  )
}

function AgentStep({
  form,
  set,
  err,
  checked,
  owner,
  head,
  nav,
}: {
  form: GrantForm
  set: Setter
  err: ErrFn
  checked: CheckedGrant
  owner: string
  head: ReactNode
  nav: ReactNode
}) {
  const { cfg } = useWallet()
  const bridgeAgents = cfg?.bridgeAgents ?? []
  return (
    <>
    <div className="flex min-w-0 flex-col gap-6">
      {head}
      <fieldset className="flex flex-col border-t border-line">
        <legend className="sr-only">Agent</legend>
        <Choice
          value="bridge"
          current={form.agentKind}
          onPick={(v) => {
            set('agentKind', v)
            if (form.bridgeAgent === '' && bridgeAgents.length > 0) set('bridgeAgent', bridgeAgents[0]!.name)
          }}
          title="Hosted agent"
          disabled={bridgeAgents.length === 0}
          badge={bridgeAgents.length === 0 ? 'None available' : undefined}
        >
          Runs on this bridge. Gets a fresh key that you sign for.
        </Choice>
        <Choice value="session" current={form.agentKind} onPick={(v) => set('agentKind', v)} title="Session key">
          Paste its public key. It becomes a session key on your account, Behalf realms only.
        </Choice>
        <Choice value="account" current={form.agentKind} onPick={(v) => set('agentKind', v)} title="Own account">
          Has its own g1 address. Pays its own gas.
        </Choice>
      </fieldset>

      <div className="flex max-w-[480px] flex-col gap-4">
        {form.agentKind === 'session' && (
          <>
            <div data-field="agentKey">
              <Field label="Agent public key" hint="gpub1… or base64. Public key only." error={err('agentKey')}>
                {(p) => (
                  <textarea
                    {...p}
                    rows={3}
                    spellCheck={false}
                    value={form.agentKey}
                    onChange={(e) => set('agentKey', e.target.value)}
                    placeholder="gpub1pgfj7ard9eg82cjtv4u4xetrwqer2dntxyfzxz3pq…"
                    className={inputClass + ' resize-none font-mono text-13'}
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
                label="Key allowance"
                hint={`Gas + storage from your balance. ≈${storagePerPayment(cfg)} GNOT per payment, sized for ≈${DEFAULT_PAYMENTS}.`}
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
                  className="mt-1"
                />
                <span className="flex flex-col">
                  <span className="font-medium">{a.label}</span>
                  <span className="text-13 text-muted">{bridgeStatus(a, owner)}</span>
                </span>
              </label>
            ))}
            {err('agent') && <p className="text-13 text-danger">{err('agent')}</p>}
          </fieldset>
        )}
      </div>
      <div className="max-w-[480px]">{nav}</div>
    </div>
    <aside />
    </>
  )
}

function bridgeStatus(a: BridgeAgent, owner: string): string {
  const until = a.expiresAt ? ' until ' + formatDate(a.expiresAt) : ''
  if (!a.bound || (a.expiresAt && a.expiresAt * 1000 <= Date.now())) return 'Available'
  if (a.master === owner) return 'Yours' + until + ' · key reused'
  return `In use by ${shortAddress(a.master ?? '')}${until}`
}

function Section({ title, children, hint }: { title: string; hint?: string; children: ReactNode }) {
  return (
    <section className="grid grid-cols-[minmax(0,1fr)] gap-3 border-t border-line py-7 md:grid-cols-[200px_minmax(0,480px)] md:gap-10">
      <div>
        <h2 className="text-lg font-semibold">{title}</h2>
        {hint && <p className="mt-1 text-sm text-muted">{hint}</p>}
      </div>
      <div className="flex min-w-0 flex-col gap-4">{children}</div>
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
  head,
  nav,
}: {
  form: GrantForm
  set: Setter
  err: ErrFn
  checked: CheckedGrant
  labels: Labels
  me: string
  depositLinked: boolean
  setDepositLinked: (v: boolean) => void
  head: ReactNode
  nav: ReactNode
}) {
  const { cfg } = useWallet()
  const agents = cfg?.agents ?? []
  const bridgeAgent = cfg?.bridgeAgents?.find((a) => a.name === form.bridgeAgent)
  const bridgeTtl = bridgeTtlFor(bridgeAgent, me)
  const pickEnd = ownerPicksEnd(bridgeAgent, me)
  const [otherApprover, setOtherApprover] = useState(form.approver !== '')
  const gas = (form.agentKind === 'account' ? ['OpenGrant'] : ['OpenGrant', 'CreateSession']).reduce((s, k) => s + BigInt(cfg?.gas[k as GasKey]?.fee ?? 0), 0n)

  return (
    <>
      <div className="flex min-w-0 flex-col">
        <div className="mb-6 flex flex-col gap-4">{head}</div>
        <Section title="Budget" hint="Locked in escrow. Withdraw what’s unspent any time.">
          <div className="grid grid-cols-[minmax(0,1fr)] gap-4 sm:grid-cols-2">
            <div data-field="budget">
              <Field label="Spend up to" error={err('budget')}>
                {(p) => <GnotInput {...p} value={form.budget} onChange={(e) => set('budget', e.target.value)} />}
              </Field>
            </div>
            <div data-field="deposit">
              <Field label="Deposit" hint={depositLinked ? undefined : 'At least the budget.'} error={err('deposit')}>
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

        <Section title="Caps">
          <div className="grid grid-cols-[minmax(0,1fr)] gap-4 sm:grid-cols-2">
            <div data-field="periodBudget">
              <Field label="Per period" error={err('periodBudget')}>
                {(p) => (
                  <PeriodInput {...p} placeholder="No cap" value={form.periodBudget} onChange={(e) => set('periodBudget', e.target.value)} period={form.period} onPeriod={(v) => set('period', v)} />
                )}
              </Field>
            </div>
            <div data-field="maxPerCall">
              <Field label="Per payment" error={err('maxPerCall')}>
                {(p) => <GnotInput {...p} placeholder="No cap" value={form.maxPerCall} onChange={(e) => set('maxPerCall', e.target.value)} />}
              </Field>
            </div>
          </div>
        </Section>

        <Section title="Payees" hint="Anyone else is blocked on chain.">
          <div data-field="payees">
            <Field label={<span className="sr-only">Payees</span>} error={err('payees')}>
              {(p) => (
                <PayeePicker
                  id={p.id}
                  describedBy={p['aria-describedby']}
                  value={form.payees}
                  onChange={(v) => set('payees', v)}
                  agents={agents}
                  error={err('payees')}
                  charge={form.charge}
                  onCharge={(v) => set('charge', v)}
                />
              )}
            </Field>
          </div>
          {err('charge') && (
            <p className="text-13 text-danger" data-field="charge">
              {err('charge')}
            </p>
          )}
        </Section>

        <Section title="Approval" hint="Above this, payments wait for the approver.">
          <div className="grid grid-cols-[minmax(0,1fr)] gap-4 sm:grid-cols-2">
            <div data-field="approveAbove">
              <Field label="Approval threshold" error={err('approveAbove')}>
                {(p) => <GnotInput {...p} placeholder="Never" value={form.approveAbove} onChange={(e) => set('approveAbove', e.target.value)} />}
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
                />
                Me <span className="text-13 text-muted">{shortAddress(me)}</span>
              </label>
              <label className="flex items-center gap-2 text-sm">
                <input type="radio" name="approver" checked={otherApprover} onChange={() => setOtherApprover(true)} />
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
              {err('approver') && <p className="text-13 text-danger">{err('approver')}</p>}
            </fieldset>
          </div>
        </Section>

        <Section title="End date and sub-grants">
          <div className="grid grid-cols-[minmax(0,1fr)] gap-4 sm:grid-cols-2">
            <div data-field="expiry">
              {form.agentKind === 'bridge' && !pickEnd ? (
                <div className="flex flex-col gap-1.5 text-sm">
                  <span className="font-medium">Ends</span>
                  <p className="text-muted">In {Math.round((bridgeTtl ?? 86400) / 3600)} h, when the hosted agent’s key expires.</p>
                  {err('expiry') && <p className="text-13 text-danger">{err('expiry')}</p>}
                </div>
              ) : (
                <Field
                  label="Ends on"
                  hint={pickEnd ? `Grant and the hosted agent’s key expire at end of day, by ${formatDate(bridgeExpiry(bridgeTtl))}.` : 'Grant and key expire at end of day.'}
                  error={err('expiry')}
                >
                  {(p) => <TextInput {...p} type="date" value={form.expiry} onChange={(e) => set('expiry', e.target.value)} />}
                </Field>
              )}
            </div>
            <div data-field="subMax">
              <Field label="Sub-grant limit" hint="0 = none" error={err('subMax')}>
                {(p) => <GnotInput {...p} value={form.subMax} onChange={(e) => set('subMax', e.target.value)} />}
              </Field>
            </div>
          </div>
        </Section>

        <details className="group border-t border-line py-6">
          <summary className="flex w-fit cursor-pointer list-none items-center gap-1.5 font-medium select-none [&::-webkit-details-marker]:hidden">
            <Icon name="chevron" className="size-3.5 text-muted transition-transform group-open:rotate-90" />
            Advanced
          </summary>
          <div className="mt-5 grid max-w-[480px] gap-4 sm:grid-cols-2 md:ml-[240px]">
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
              <Field label="Starts on" hint="Empty = now" error={err('notBefore')}>
                {(p) => <TextInput {...p} type="date" value={form.notBefore} onChange={(e) => set('notBefore', e.target.value)} />}
              </Field>
            </div>
          </div>
        </details>
      </div>

      <aside className="lg:sticky lg:top-[88px] lg:self-start lg:pt-[58px]">
        <div className="flex flex-col gap-3">
          <h2 className="text-lg font-semibold">Summary</h2>
          {checked.rules ? (
            <>
              <Headline rules={checked.rules} approver={checked.approver} labels={labels} />
              <dl className="grid grid-cols-[1fr_auto] border-t border-line pt-1">
                <dt className="py-[7px] text-muted">Deposit</dt>
                <dd className="py-[7px] text-right">{toGnot2(checked.deposit)}</dd>
                <dt className="py-[7px] text-muted">Gas</dt>
                <dd className="py-[7px] text-right">≈ {toGnot2(gas)}</dd>
                <dt className="border-t border-line py-[9px] text-lg font-semibold">Total</dt>
                <dd className="border-t border-line py-[9px] text-right text-lg font-semibold">{toGnot2(checked.deposit + gas)} GNOT</dd>
              </dl>
            </>
          ) : form.payees.length === 0 ? (
            <p className="text-sm text-muted" aria-live="polite">
              Add a payee to see the summary.
            </p>
          ) : (
            <ul className="flex flex-col gap-1 text-sm text-danger" aria-live="polite">
              {STEP_FIELDS[1]!.filter((k) => checked.errors[k]).map((k) => (
                <li key={k}>{checked.errors[k]}</li>
              ))}
            </ul>
          )}
          <div className="mt-3">{nav}</div>
        </div>
      </aside>
    </>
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
  head,
}: {
  checked: CheckedGrant
  labels: Labels
  owner: string
  switched: boolean
  bridge: BridgeKey | null
  onRedraw: () => Promise<boolean>
  onSent: () => void
  onBack: () => void
  head: ReactNode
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
    <>
      <div className="flex min-w-0 flex-col gap-6">
        {head}
        <Headline rules={rules} approver={checked.approver} labels={labels} className="text-xl font-medium" />
        <RuleList rules={rules} approver={checked.approver} labels={labels} className="border-t border-line pt-1" />
        <dl className="grid grid-cols-[minmax(0,1fr)] gap-3 sm:grid-cols-2">
          <div>
            <dt className="text-sm text-muted">Agent</dt>
            <dd className="mt-0.5 flex items-center gap-2">
              <Address value={agent.address} />
              <Tag>{isSession ? 'Session key' : 'Own account'}</Tag>
            </dd>
          </div>
          <div>
            <dt className="text-sm text-muted">Approver</dt>
            <dd className="mt-0.5">{checked.approver === owner ? 'You' : <Address value={checked.approver} />}</dd>
          </div>
        </dl>
        {bridge && (
          <Banner tone="info" title={`${bridge.label}’s key`}>
            {bridge.reuse
              ? `Reuses ${bridge.label}’s key, valid until ${formatDate(bridge.expiresAt)}. Nothing else to sign.`
              : `Also registers ${bridge.label}’s key on your account. Behalf realms only · until ${formatDate(checked.expires)} · ${toGnot(checked.sessionLimit)} GNOT key allowance for gas + storage. Payments come from the deposit. Revoke any time under Keys.`}
          </Banner>
        )}
        {isSession && !bridge && (
          <Banner tone="info" title="Session key">
            Behalf realms only · until {formatDate(checked.expires)} · {toGnot(checked.sessionLimit)} GNOT key allowance (gas + storage, ≈
            {storagePerPayment(cfg)} GNOT per payment). Payments come from the deposit. Revocable any time.
          </Banner>
        )}
        <CanonicalRules rules={checked.stored} />
      </div>

      <aside className="flex flex-col gap-4 lg:sticky lg:top-[88px] lg:self-start lg:pt-[58px]">
        <Box className="flex flex-col gap-3 p-4">
          <dl className="flex flex-col gap-2">
            <div className="flex justify-between">
              <dt className="text-muted">Deposit</dt>
              <dd>{toGnot2(checked.deposit)} GNOT</dd>
            </div>
            <div className="flex justify-between">
              <dt className="text-muted">Gas</dt>
              <dd>{toGnot2(fee)} GNOT</dd>
            </div>
            <div className="flex justify-between border-t border-line pt-2 text-lg font-semibold">
              <dt>Total</dt>
              <dd>{toGnot2(checked.deposit + fee)} GNOT</dd>
            </div>
          </dl>
          {!sent && (
            <>
              <SignButton state={tx.state} onClick={sign} size="lg" className="w-full" disabled={landing === 'checking' || switched}>
                Sign in Adena
              </SignButton>
              <Button variant="secondary" onClick={onBack} disabled={busy(tx.state) || landing === 'checking'}>
                Back
              </Button>
            </>
          )}
          {snapError && <Banner tone="danger" title="Bridge unreachable">Nothing sent. Retry in a moment.</Banner>}
          {unverified || landing === 'checking' ? null : (
            <TxStatus state={tx.state} success={tx.state.phase === 'ok' && tx.state.id ? `Grant #${tx.state.id} is open` : undefined} />
          )}
          {landing === 'checking' && (
            <Banner tone="info" title={<span className="inline-flex items-center gap-2"><Spinner /> Checking for the grant…</span>} />
          )}
          {unverified && !landed && landing !== 'lost' && (
            <Banner tone="info" title={<span className="inline-flex items-center gap-2"><Spinner /> Sent, confirming…</span>}>
              Don’t sign again.
            </Banner>
          )}
          {unverified && landed && <Banner tone="ok" title={`Grant #${landed} is open`} />}
          {landing === 'lost' && !landed && (
            <Banner tone="warn" title="Sent, not confirmed yet">
              It appears in{' '}
              <Link to="/grants" className="link">
                Grants
              </Link>{' '}
              once confirmed. Don’t sign again.
            </Banner>
          )}
          {landing === 'redrawn' && (
            <Banner tone="info" title="New agent key">
              The earlier key was over 10 min old. Check the address, then sign.
            </Banner>
          )}
          {landing === 'noSplit' && (
            <Banner tone="danger" title="Adena can’t sign grant + key in one tx">
              Hosted agents need both in one tx. Nothing sent. Retry, or update Adena.
            </Banner>
          )}
          {landing === 'offerSplit' && (
            <Banner tone="warn" title="Sign in two steps">
              <p>Adena can’t sign both at once. Open the grant, then add the key.</p>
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
        </Box>
        {needsSecond && <FinishSetupStep id={landed} checked={checked} owner={owner} switched={switched} onDone={() => void bindAgent()} />}
        {bridge && !bridge.reuse && bind.phase !== 'idle' && (
          <BindStatus label={bridge.label} state={bind} retry={() => void bindAgent()} />
        )}
        {landed && <Opened id={landed} expected={checked.stored} owner={owner} />}
      </aside>
    </>
  )
}

function BindStatus({ label, state, retry }: { label: string; state: { phase: string; msg?: string }; retry: () => void }) {
  if (state.phase === 'binding') {
    return <Banner tone="info" title={<span className="inline-flex items-center gap-2"><Spinner /> Sending the key to {label}…</span>} />
  }
  if (state.phase === 'bound') return <Banner tone="ok" title={`${label} is ready.`} />
  return (
    <Banner tone="warn" title={`${label} hasn’t picked up its key.`}>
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
    <Box className="flex flex-col gap-3 p-4">
      <h3 className="text-lg font-semibold">Finish setup</h3>
      <p className="text-sm text-muted">Add the agent’s session key to activate grant #{id}.</p>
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
      <TxStatus state={second.state} success="Session key active" />
    </Box>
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
    <Box className="flex flex-col gap-3 p-4">
      <div className="flex items-center justify-between">
        <h3 className="text-lg font-semibold">Grant #{id}</h3>
        {stored !== null && <Tag tone={same ? 'green' : 'red'}>{same ? 'Rules match' : 'Rules differ'}</Tag>}
      </div>
      <div className="flex flex-col gap-2 text-13">
        <p className="text-muted">You reviewed</p>
        <code className="rounded-md bg-sunk p-2 font-mono text-xs break-all">{expected}</code>
        <p className="text-muted">Stored on chain</p>
        <code className="rounded-md bg-sunk p-2 font-mono text-xs break-all">{stored ?? '…'}</code>
      </div>
      <p className="flex items-center gap-2 text-sm text-muted" aria-live="polite">
        {listed === 'wait' && (
          <>
            <Spinner /> Waiting for the grants list…
          </>
        )}
        {listed === 'yes' && <span className="text-ok">Listed in your grants.</span>}
        {listed === 'slow' && 'Grants list is behind. It will appear shortly.'}
      </p>
      <div className="flex gap-2">
        <ButtonLink to={'/grants/' + id} className="flex-1">
          View grant
        </ButtonLink>
        <ButtonLink to="/grants" variant="secondary">
          All grants
        </ButtonLink>
      </div>
    </Box>
  )
}
