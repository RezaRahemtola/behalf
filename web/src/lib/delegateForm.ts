import { isAddress } from './address'
import type { Grant } from './api'
import { policyMessage } from './errors'
import { dayEnd } from './grantForm'
import { inheritExpires, narrow } from './narrow'
import { parseRules, rawRules, rulesString, type Period, type RulesForm } from './rules'
import { toGnot, toUgnot } from './units'

// The owner's sub-grant form, checked like DelegateGrant: Parse, then
// Narrow against the parent with expires inherited when unset. Best effort:
// the realm decides.

export interface DelegateForm {
  child: string
  budget: string
  periodBudget: string
  period: Period
  maxPerCall: string
  approveAbove: string
  payees: string[]
  subMax: string
  expiry: string // '' = the parent's end
}

export type DelegateField = keyof DelegateForm | 'rules'

export interface CheckedDelegate {
  errors: Partial<Record<DelegateField, string>>
  constraints: string
  stored: string
}

export function newDelegateForm(parent: Grant): DelegateForm {
  const r = parseRules(parent.rules)
  const max = r.ok && r.rules.max > 0n ? r.rules.max : 0n
  return {
    child: '', budget: '', periodBudget: '', period: r.ok ? r.rules.period : 'day',
    maxPerCall: max > 0n ? toGnot(max) : '', approveAbove: '',
    payees: r.ok ? [...r.rules.payees] : [], subMax: '', expiry: '',
  }
}

const FIELD: Record<string, DelegateField> = {
  budget: 'budget', period_budget: 'periodBudget', max: 'maxPerCall', approve_above: 'approveAbove',
  payees: 'payees', sub_max: 'subMax', expires: 'expiry',
}

const NARROW_FIELD: Array<[RegExp, DelegateField]> = [
  [/delegation not allowed/, 'rules'],
  [/budget exceeds/, 'budget'],
  [/payee not allowed/, 'payees'],
  [/max exceeds/, 'maxPerCall'],
  [/expires after/, 'expiry'],
  [/sub_max exceeds/, 'subMax'],
]

export function checkDelegate(f: DelegateForm, parent: Grant, nowSeconds = Math.floor(Date.now() / 1000)): CheckedDelegate {
  const errors: CheckedDelegate['errors'] = {}
  const out: CheckedDelegate = { errors, constraints: '', stored: '' }
  const child = f.child.trim()
  if (!isAddress(child) || child !== child.toLowerCase()) errors.child = 'Enter the sub-agent’s g1 address.'
  else if (child === parent.agent || child === parent.owner || child === parent.approver) {
    errors.child = 'The sub-agent must differ from the agent, the owner and the approver.'
  }

  const rf: RulesForm = { budget: '', payees: f.payees }
  const amount = (k: DelegateField, v: string, set: (u: string) => void) => {
    if (v.trim() === '') return
    const u = toUgnot(v)
    if (u === null) errors[k] = 'Enter a GNOT amount, up to 6 decimals.'
    else if (u !== 0n) set(u.toString())
  }
  if (f.budget.trim() === '') errors.budget = 'Set a budget.'
  amount('budget', f.budget, (u) => (rf.budget = u))
  amount('periodBudget', f.periodBudget, (u) => {
    rf.periodBudget = u
    rf.period = f.period
  })
  amount('maxPerCall', f.maxPerCall, (u) => (rf.max = u))
  amount('approveAbove', f.approveAbove, (u) => (rf.approveAbove = u))
  amount('subMax', f.subMax, (u) => (rf.subMax = u))
  if (f.expiry !== '') {
    const t = dayEnd(f.expiry)
    if (t === null || t <= nowSeconds) errors.expiry = 'Pick a future date.'
    else rf.expires = String(t)
  }
  if (Object.keys(errors).length > 0 || rf.budget === '') return out

  const parsed = parseRules(rawRules(rf))
  if (!parsed.ok) {
    const k = FIELD[/^policy: (\w+):/.exec(parsed.error)?.[1] ?? ''] ?? 'rules'
    errors[k] = policyMessage(parsed.error)
    return out
  }
  const p = parseRules(parent.rules)
  if (!p.ok) {
    errors.rules = 'The parent’s rules can’t be read.'
    return out
  }
  const stored = inheritExpires(p.rules, parsed.rules)
  const n = narrow(p.rules, stored)
  if (n) {
    const k = NARROW_FIELD.find(([re]) => re.test(n))?.[1] ?? 'rules'
    errors[k] = policyMessage(n)
    return out
  }
  out.constraints = rulesString(parsed.rules)
  out.stored = rulesString(stored)
  return out
}
