import { isAddress, shortAddress } from './address'
import { policyMessage } from './errors'
import { bridgeExpiry, type BridgeKey } from './bridge'
import { MAX_SESSION_SECONDS } from './msgs'
import { parsePubKey, type AnyKey } from './pubkey'
import { parseRules, rawRules, rulesString, type Period, type Rules, type RulesForm } from './rules'
import { toGnot, toUgnot } from './units'

// The grant wizard's form: amounts in GNOT as typed, dates as yyyy-mm-dd
// (local time). checkGrant turns it into OpenGrant's arguments.

export type AgentKind = 'bridge' | 'session' | 'account'

export interface GrantForm {
  agentKind: AgentKind
  bridgeAgent: string // bridge: the agent's name
  agentKey: string // session: gpub1… or base64 pubkey
  agentAddress: string // account
  sessionLimit: string // session: GNOT of network fees the key may spend
  budget: string
  deposit: string
  periodBudget: string
  period: Period
  maxPerCall: string
  payees: string[]
  approveAbove: string
  approver: string // '' = the owner
  expiry: string
  subMax: string
  min: string
  recurrence: string
  charge: string[]
  notBefore: string
}

export type Field = Exclude<keyof GrantForm, 'agentKind' | 'period'> | 'agent'

export function dateInput(d: Date): string {
  const p = (n: number) => String(n).padStart(2, '0')
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`
}

// dayStart / dayEnd: unix seconds of a yyyy-mm-dd local date's first and
// last second.
export function dayStart(s: string): number | null {
  const m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(s)
  if (!m) return null
  const d = new Date(Number(m[1]), Number(m[2]) - 1, Number(m[3]))
  if (dateInput(d) !== s) return null
  return Math.floor(d.getTime() / 1000)
}

export function dayEnd(s: string): number | null {
  const t = dayStart(s)
  return t === null ? null : t + 86399
}

export function newGrantForm(now = new Date(), sessionLimit = '5'): GrantForm {
  const exp = new Date(now)
  exp.setDate(exp.getDate() + 30)
  return {
    agentKind: 'session', bridgeAgent: '', agentKey: '', agentAddress: '', sessionLimit,
    budget: '10', deposit: '10', periodBudget: '6', period: 'day', maxPerCall: '5',
    payees: [], approveAbove: '2', approver: '', expiry: dateInput(exp), subMax: '0',
    min: '', recurrence: '', charge: [], notBefore: '',
  }
}

export interface Agent {
  address: string
  keyType: 'session' | 'account'
  any?: AnyKey
}

export interface CheckedGrant {
  errors: Partial<Record<Field, string>>
  agent: Agent | null
  approver: string
  deposit: bigint
  sessionLimit: bigint
  expires: number // OpenGrant's expires argument and the session's expires_at
  constraints: string // canonical, without expires
  stored: string // what GetGrant.rules will read: constraints with expires
  rules: Rules | null // the stored rules
}

const POLICY_FIELD: Record<string, Field> = {
  budget: 'budget', period_budget: 'periodBudget', min: 'min', max: 'maxPerCall', max_per_call: 'maxPerCall',
  approve_above: 'approveAbove', sub_max: 'subMax', payees: 'payees', charge: 'charge',
  recurrence: 'recurrence', not_before: 'notBefore', expires: 'expiry',
}

const AMOUNT_ERR = 'Enter a GNOT amount, up to 6 decimals.'

// bridge is the key of the chosen bridge agent, once the bridge drew it.
// bridgeTtl is the chosen bridge agent's longest key, in seconds.
export function checkGrant(
  f: GrantForm,
  owner: string,
  nowSeconds = Math.floor(Date.now() / 1000),
  bridge?: BridgeKey | null,
  bridgeTtl?: number,
): CheckedGrant {
  const errors: Partial<Record<Field, string>> = {}
  const out: CheckedGrant = {
    errors, agent: null, approver: '', deposit: 0n, sessionLimit: 0n, expires: 0,
    constraints: '', stored: '', rules: null,
  }

  if (f.agentKind === 'bridge') {
    if (f.bridgeAgent === '') errors.agent = 'Pick a bridge agent.'
    else if (bridge && bridge.agent === f.bridgeAgent) {
      out.agent = { address: bridge.address, keyType: 'session', any: bridge.any }
      out.sessionLimit = bridge.spendLimit
    }
  } else if (f.agentKind === 'session') {
    if (f.agentKey.trim() === '') errors.agentKey = 'Paste the agent’s session public key.'
    else {
      try {
        const pk = parsePubKey(f.agentKey)
        out.agent = { address: pk.address, keyType: 'session', any: pk.any }
      } catch {
        errors.agentKey = 'Not a public key: paste a gpub1… key or a base64 secp256k1 key.'
      }
    }
    const lim = toUgnot(f.sessionLimit)
    if (lim === null || lim === 0n) errors.sessionLimit = 'Enter a fee allowance above 0 GNOT.'
    else out.sessionLimit = lim
  } else {
    const a = f.agentAddress.trim()
    if (a === '') errors.agentAddress = 'Enter the agent’s g1 address.'
    else if (!isAddress(a) || a !== a.toLowerCase()) errors.agentAddress = 'Not a valid g1 address.'
    else out.agent = { address: a, keyType: 'account' }
  }
  if (out.agent && out.agent.address === owner) {
    errors[f.agentKind === 'session' ? 'agentKey' : 'agentAddress'] = 'The agent can’t be your own account.'
  }

  out.approver = f.approver.trim() === '' ? owner : f.approver.trim()
  if (!isAddress(out.approver) || out.approver !== out.approver.toLowerCase()) errors.approver = 'Not a valid g1 address.'
  else if (out.agent && out.approver === out.agent.address) errors.approver = 'The approver can’t be the agent itself.'

  const rf: RulesForm = { budget: '', payees: f.payees, period: f.period, charge: f.charge }
  const amount = (field: Field, v: string, set: (u: string) => void) => {
    if (v.trim() === '') return
    const u = toUgnot(v)
    if (u === null) errors[field] = AMOUNT_ERR
    else set(u.toString())
  }
  amount('budget', f.budget, (u) => (rf.budget = u))
  if (f.budget.trim() === '') errors.budget = 'Set a total budget.'
  amount('periodBudget', f.periodBudget, (u) => (rf.periodBudget = u))
  amount('maxPerCall', f.maxPerCall, (u) => (rf.max = u))
  amount('approveAbove', f.approveAbove, (u) => (rf.approveAbove = u))
  amount('subMax', f.subMax, (u) => (rf.subMax = u))
  amount('min', f.min, (u) => (rf.min = u))
  // Zero optionals mean "unset" in the realm; they are left out so the
  // reviewed string is the canonical one.
  for (const k of ['periodBudget', 'max', 'approveAbove', 'subMax', 'min'] as const) {
    if (rf[k] === '0') delete rf[k]
  }
  if (!rf.periodBudget) delete rf.period
  if (f.recurrence.trim() !== '') {
    if (!/^[1-9]\d{0,5}$/.test(f.recurrence.trim())) errors.recurrence = 'Enter a whole number of payments.'
    else {
      rf.recurrence = f.recurrence.trim()
      rf.period = f.period
    }
  }
  if (f.notBefore !== '') {
    const t = dayStart(f.notBefore)
    if (t === null) errors.notBefore = 'Pick a date.'
    else rf.notBefore = String(t)
  }

  if (f.payees.length === 0) errors.payees = 'Add at least one payee.'

  // A bridge agent's grant ends with its key, which the bridge keeps short.
  const exp = f.agentKind === 'bridge' ? (bridge?.expiresAt ?? bridgeExpiry(bridgeTtl, nowSeconds)) : dayEnd(f.expiry)
  if (exp === null) errors.expiry = 'Pick an end date.'
  else if (exp <= nowSeconds) errors.expiry = 'The end date must be in the future.'
  else if (f.agentKind === 'session' && exp > nowSeconds + MAX_SESSION_SECONDS) {
    errors.expiry = 'A session key lasts at most 90 days: pick an earlier end date.'
  } else out.expires = exp

  if (rf.budget !== '' && !errors.budget) {
    const parsed = parseRules(rawRules(rf))
    if (!parsed.ok) {
      const key = /^policy: (\w+):/.exec(parsed.error)?.[1] ?? ''
      const field = POLICY_FIELD[key] ?? 'budget'
      if (!errors[field]) errors[field] = policyMessage(parsed.error)
    } else {
      out.constraints = rulesString(parsed.rules)
      if (out.expires) {
        const stored = { ...parsed.rules }
        if (stored.expires === 0n || BigInt(out.expires) < stored.expires) stored.expires = BigInt(out.expires)
        if (stored.notBefore !== 0n && stored.expires <= stored.notBefore) errors.notBefore = 'The grant must start before it ends.'
        out.rules = stored
        out.stored = rulesString(stored)
      }
    }
  }

  const dep = toUgnot(f.deposit)
  if (dep === null) errors.deposit = AMOUNT_ERR
  else {
    out.deposit = dep
    const b = toUgnot(f.budget)
    if (b !== null && dep < b) errors.deposit = `The deposit must cover the budget (at least ${toGnot(b)} GNOT).`
  }
  return out
}

export function hasErrors(c: CheckedGrant): boolean {
  return Object.keys(c.errors).length > 0
}

// STEP_FIELDS splits errors between the wizard's steps.
export const STEP_FIELDS: Field[][] = [
  ['agent', 'agentKey', 'agentAddress', 'sessionLimit'],
  ['budget', 'deposit', 'periodBudget', 'maxPerCall', 'payees', 'approveAbove', 'approver', 'expiry', 'subMax', 'min', 'recurrence', 'charge', 'notBefore'],
]

// ---- plain-English summary ----

export interface Labels {
  me: string
  agents?: Array<{ name: string; realm: string }>
}

export function payeeLabel(p: string, l: Labels): string {
  const a = l.agents?.find((x) => x.realm === p)
  if (a) return a.name
  if (p === l.me) return 'you'
  if (p.startsWith('gno.land/r/')) {
    const segs = p.split('/').filter((s) => !/^v\d+$/.test(s))
    return segs[segs.length - 1] ?? p
  }
  return shortAddress(p)
}

export function formatDate(unix: number | bigint): string {
  return new Date(Number(unix) * 1000).toLocaleDateString('en-US', { month: 'short', day: 'numeric', year: 'numeric' })
}

export function formatDateTime(unix: number | bigint): string {
  return new Date(Number(unix) * 1000).toLocaleString('en-US', { month: 'short', day: 'numeric', year: 'numeric', hour: 'numeric', minute: '2-digit' })
}

const g = (v: bigint) => toGnot(v)

function list(items: string[]): string {
  if (items.length <= 1) return items.join('')
  if (items.length === 2) return items[0] + ' or ' + items[1]
  return items.slice(0, -1).join(', ') + ' or ' + items[items.length - 1]
}

export function approverLabel(approver: string, l: Labels): string {
  return approver === l.me ? 'you' : shortAddress(approver)
}

// headline is the one-sentence summary of a grant.
export function headline(r: Rules, approver: string, l: Labels): string {
  const parts: string[] = []
  if (r.periodBudget > 0n) parts.push(`Can spend up to ${g(r.periodBudget)} GNOT/${r.period} (${g(r.budget)} GNOT in total)`)
  else parts.push(`Can spend up to ${g(r.budget)} GNOT in total`)
  if (r.max > 0n) parts.push(`never more than ${g(r.max)} GNOT per payment`)
  parts.push('only to ' + list(r.payees.map((p) => payeeLabel(p, l))))
  if (r.approveAbove > 0n) {
    const who = approverLabel(approver, l)
    parts.push(`asks ${who} above ${g(r.approveAbove)} GNOT`)
  }
  return parts.join(', ') + '.'
}

export interface RuleLine {
  label: string
  value: string
}

// ruleLines is the readable list of every rule.
export function ruleLines(r: Rules, approver: string, l: Labels): RuleLine[] {
  const out: RuleLine[] = [{ label: 'Total budget', value: `${g(r.budget)} GNOT` }]
  if (r.periodBudget > 0n) out.push({ label: `Per ${r.period}`, value: `up to ${g(r.periodBudget)} GNOT` })
  if (r.min > 0n && r.max > 0n) out.push({ label: 'Per payment', value: `${g(r.min)} – ${g(r.max)} GNOT` })
  else if (r.max > 0n) out.push({ label: 'Per payment', value: `at most ${g(r.max)} GNOT` })
  else if (r.min > 0n) out.push({ label: 'Per payment', value: `at least ${g(r.min)} GNOT` })
  if (r.recurrence > 0n) {
    out.push({ label: 'Payments', value: `at most ${r.recurrence} per ${r.period}` })
  }
  out.push({ label: 'Pays only', value: r.payees.map((p) => payeeLabel(p, l)).join(', ') })
  if (r.charge.length > 0) {
    out.push({ label: 'May pull payments', value: r.charge.map((p) => payeeLabel(p, l)).join(', ') })
  }
  out.push({
    label: 'Approval',
    value:
      r.approveAbove > 0n
        ? `${approverLabel(approver, l) === 'you' ? 'You approve' : shortAddress(approver) + ' approves'} anything above ${g(r.approveAbove)} GNOT`
        : 'Never asks: every payment within the limits goes through',
  })
  out.push({
    label: 'Sub-agents',
    value: r.subMax > 0n ? `may pass on up to ${g(r.subMax)} GNOT` : 'may not delegate',
  })
  if (r.notBefore > 0n) out.push({ label: 'Starts', value: formatDate(r.notBefore) })
  out.push({ label: 'Ends', value: r.expires > 0n ? formatDate(r.expires) : 'no end date' })
  return out
}

export function parseStored(rules: string): Rules | null {
  const r = parseRules(rules)
  return r.ok ? r.rules : null
}

