import { isAddress } from './address'
import type { Grant, SessionInfo } from './api'
import { bridgeExpiry, type BridgeKey } from './bridge'
import { policyMessage } from './errors'
import { dayEnd, formatDate, type Agent, type AgentKind } from './grantForm'
import { MAX_SESSION_SECONDS } from './msgs'
import { inheritExpires, narrow } from './narrow'
import { parsePubKey } from './pubkey'
import { parseRules, rawRules, rulesString, type Period, type RulesForm } from './rules'
import { toGnot, toUgnot } from './units'

// The owner's sub-grant form, checked like DelegateGrant: Parse, then
// Narrow against the parent with expires inherited when unset. Best effort:
// the realm decides.

export interface DelegateForm {
  agentKind: AgentKind
  bridgeAgent: string // bridge: the agent's name
  agentKey: string // session: gpub1… or base64 pubkey
  sessionLimit: string // session: GNOT of network fees the key may spend
  child: string // account: the sub-agent's address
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
  agent: Agent | null
  // A session agent's key on the owner's account: its end (the sub-grant's,
  // within MAX_SESSION_SECONDS) and fee allowance when the dialog creates it.
  sessionExpires: number
  sessionLimit: bigint
  expires: number // the sub-grant's end; 0 = none
  constraints: string
  stored: string
}

export function newDelegateForm(parent: Grant, sessionLimit = '5'): DelegateForm {
  const r = parseRules(parent.rules)
  const max = r.ok && r.rules.max > 0n ? r.rules.max : 0n
  return {
    agentKind: 'account', bridgeAgent: '', agentKey: '', sessionLimit,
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

// bridge is the key the bridge drew (or reuses) for f.bridgeAgent; until
// then a bridge agent has no address. bridgeTtl is its longest key, in
// seconds.
export function checkDelegate(
  f: DelegateForm,
  parent: Grant,
  nowSeconds = Math.floor(Date.now() / 1000),
  bridge?: BridgeKey | null,
  bridgeTtl?: number,
): CheckedDelegate {
  const errors: CheckedDelegate['errors'] = {}
  const out: CheckedDelegate = { errors, agent: null, sessionExpires: 0, sessionLimit: 0n, expires: 0, constraints: '', stored: '' }
  let field: DelegateField = 'child'
  if (f.agentKind === 'bridge') {
    field = 'bridgeAgent'
    if (f.bridgeAgent === '') errors.bridgeAgent = 'Pick a bridge agent.'
    else if (bridge && bridge.agent === f.bridgeAgent) {
      out.agent = { address: bridge.address, keyType: 'session', any: bridge.any }
      out.sessionLimit = bridge.spendLimit
    }
  } else if (f.agentKind === 'session') {
    field = 'agentKey'
    if (f.agentKey.trim() === '') errors.agentKey = 'Paste the sub-agent’s session public key.'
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
    const child = f.child.trim()
    if (!isAddress(child) || child !== child.toLowerCase()) errors.child = 'Enter the sub-agent’s g1 address.'
    else out.agent = { address: child, keyType: 'account' }
  }
  const a = out.agent?.address
  if (a && f.agentKind === 'bridge' && a === parent.agent) {
    errors[field] = 'This bridge agent already acts for this grant with that key: pick another agent.'
  } else if (a && (a === parent.agent || a === parent.owner || a === parent.approver)) {
    errors[field] = 'The sub-agent must differ from the agent, the owner and the approver.'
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
  out.expires = Number(stored.expires)
  if (f.agentKind !== 'account') {
    const cap = f.agentKind === 'bridge' ? bridgeExpiry(bridgeTtl, nowSeconds) : nowSeconds + MAX_SESSION_SECONDS
    const end = stored.expires > 0n && stored.expires < BigInt(cap) ? Number(stored.expires) : cap
    out.sessionExpires = f.agentKind === 'bridge' && bridge ? bridge.expiresAt : end
  }
  return out
}

// reusedSessionProblem says why a live session key can't serve a sub-grant
// ending at end (0 = never) in the realm at pkgPath, or null if it can.
// Allow paths match like the chain's: "*", a route/type entry without a
// path, or a path equal to or a "/"-bounded prefix of pkgPath.
export function reusedSessionProblem(s: SessionInfo, pkgPath: string, end: number): string | null {
  const covers = s.allowPaths.length === 0 || s.allowPaths.some((p) => {
    if (p === '*' || p === 'vm/exec') return true
    const path = p.startsWith('vm/exec:') ? p.slice('vm/exec:'.length) : null
    return path !== null && (pkgPath === path || pkgPath.startsWith(path + '/'))
  })
  if (!covers) return 'This key’s session can’t call Behalf: revoke it on the Sessions page, or pick another key.'
  if (end === 0 || s.expiresAt < end) {
    return `This key’s session ends ${formatDate(s.expiresAt)}, before the sub-grant does: give the sub-grant an earlier end date, or pick another key.`
  }
  return null
}
