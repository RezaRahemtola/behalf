import { isAddress } from './address'

// Port of gno/p/policy Parse and Rules.String: the same inputs must be
// accepted, with the same error strings, and canonicalize identically
// (rules.test.ts mirrors parse_test.gno).

export type Period = 'hour' | 'day' | 'week'

export interface Rules {
  budget: bigint
  periodBudget: bigint
  min: bigint
  max: bigint // folds max_per_call
  approveAbove: bigint
  subMax: bigint
  period: Period
  recurrence: number
  payees: string[]
  charge: string[]
  notBefore: bigint
  expires: bigint
}

export type ParseResult = { ok: true; rules: Rules } | { ok: false; error: string }

const REALM_PREFIX = 'gno.land/r/'
const INT64_MAX = 9223372036854775807n

const KNOWN = new Set([
  'budget', 'period', 'period_budget', 'recurrence', 'min', 'max', 'max_per_call',
  'payees', 'approve_above', 'sub_max', 'not_before', 'expires', 'charge',
])

const INT_KEYS = [
  'budget', 'period_budget', 'min', 'max', 'max_per_call', 'approve_above', 'sub_max', 'not_before', 'expires',
] as const

class PolicyError extends Error {}

const perr = (key: string, reason: string) => new PolicyError('policy: ' + key + ': ' + reason)

const isDigits = (s: string) => /^[0-9]+$/.test(s)

function parseInt64(key: string, v: string): bigint {
  if (v.startsWith('-') && isDigits(v.slice(1))) throw perr(key, 'negative')
  if (!isDigits(v)) throw perr(key, 'invalid integer')
  const n = BigInt(v)
  if (n > INT64_MAX) throw perr(key, 'invalid integer')
  return n
}

export function periodSeconds(p: string): number {
  switch (p) {
    case 'hour':
      return 3600
    case 'day':
      return 86400
    case 'week':
      return 604800
  }
  return 0
}

export function isRealmPath(p: string): boolean {
  if (!p.startsWith(REALM_PREFIX)) return false
  const rest = p.slice(REALM_PREFIX.length)
  if (rest.split('/').some((seg) => seg === '' || seg === '..')) return false
  return /^[a-z0-9_./-]*$/.test(rest)
}

export function isPayee(p: string): boolean {
  return p.startsWith(REALM_PREFIX) ? isRealmPath(p) : isAddress(p)
}

function parseOrThrow(s: string): Rules {
  if (/[ \t\n\r]/.test(s)) throw new PolicyError('policy: spaces not allowed')
  const raw = new Map<string, string>()
  if (s !== '') {
    for (const entry of s.split(';')) {
      if (entry === '') throw new PolicyError('policy: empty entry')
      const i = entry.indexOf('=')
      if (i < 0) throw perr(entry, 'missing value')
      const k = entry.slice(0, i)
      const v = entry.slice(i + 1)
      if (!KNOWN.has(k)) throw perr(k, 'unknown key')
      if (raw.has(k)) throw perr(k, 'duplicate key')
      if (v === '') throw perr(k, 'empty value')
      raw.set(k, v)
    }
  }

  const ints = new Map<string, bigint>()
  for (const k of INT_KEYS) {
    const v = raw.get(k)
    if (v !== undefined) ints.set(k, parseInt64(k, v))
  }
  const int = (k: string) => ints.get(k) ?? 0n

  if (!raw.has('budget')) throw perr('budget', 'required')
  if (int('budget') <= 0n) throw perr('budget', 'must be > 0')
  const r: Rules = {
    budget: int('budget'), periodBudget: 0n, min: 0n, max: 0n, approveAbove: 0n, subMax: 0n,
    period: 'day', recurrence: 0, payees: [], charge: [], notBefore: 0n, expires: 0n,
  }

  const rec = raw.get('recurrence')
  if (rec !== undefined) {
    const n = parseInt64('recurrence', rec)
    if (n < 1n) throw perr('recurrence', 'must be >= 1')
    r.recurrence = Number(n)
  }

  const period = raw.get('period')
  if (period !== undefined) {
    if (periodSeconds(period) === 0) throw perr('period', 'must be hour, day or week')
    r.period = period as Period
  }

  r.min = int('min')
  r.max = int('max')
  const mpc = ints.get('max_per_call')
  if (mpc !== undefined && (r.max === 0n || mpc < r.max)) r.max = mpc
  if (r.max !== 0n && r.min > r.max) throw perr('min', 'must be <= max')

  r.approveAbove = int('approve_above')
  if (r.approveAbove !== 0n) {
    if (r.max !== 0n) {
      if (r.approveAbove >= r.max) throw perr('approve_above', 'must be < max')
    } else if (r.approveAbove >= r.budget) {
      throw perr('approve_above', 'must be < budget')
    }
  }

  r.periodBudget = int('period_budget')
  if (r.periodBudget > r.budget) throw perr('period_budget', 'must be <= budget')
  r.subMax = int('sub_max')
  if (r.subMax > r.budget) throw perr('sub_max', 'must be <= budget')

  r.notBefore = int('not_before')
  r.expires = int('expires')
  if (r.notBefore !== 0n && r.expires !== 0n && r.expires <= r.notBefore) throw perr('expires', 'must be > not_before')

  const pv = raw.get('payees')
  if (pv === undefined) throw perr('payees', 'required')
  const seen = new Set<string>()
  for (const p of pv.split(',')) {
    if (!isPayee(p)) throw perr('payees', 'invalid payee ' + p)
    if (seen.has(p)) throw perr('payees', 'duplicate payee ' + p)
    seen.add(p)
    r.payees.push(p)
  }
  const cv = raw.get('charge')
  if (cv !== undefined) {
    const cseen = new Set<string>()
    for (const p of cv.split(',')) {
      if (!p.startsWith(REALM_PREFIX) || !isPayee(p)) throw perr('charge', 'not a realm payee ' + p)
      if (!seen.has(p)) throw perr('charge', 'not in payees ' + p)
      if (cseen.has(p)) throw perr('charge', 'duplicate payee ' + p)
      cseen.add(p)
      r.charge.push(p)
    }
  }
  return r
}

export function parseRules(s: string): ParseResult {
  try {
    return { ok: true, rules: parseOrThrow(s) }
  } catch (e) {
    if (e instanceof PolicyError) return { ok: false, error: e.message }
    throw e
  }
}

// rulesString is Rules.String(): sorted canonical keys, zero optionals
// omitted, payees and charge in input order.
export function rulesString(r: Rules): string {
  const parts: string[] = []
  const add = (k: string, v: string) => parts.push(k + '=' + v)
  const addInt = (k: string, v: bigint) => {
    if (v !== 0n) add(k, v.toString())
  }
  addInt('approve_above', r.approveAbove)
  add('budget', r.budget.toString())
  if (r.charge.length > 0) add('charge', r.charge.join(','))
  addInt('expires', r.expires)
  addInt('max', r.max)
  addInt('min', r.min)
  addInt('not_before', r.notBefore)
  add('payees', r.payees.join(','))
  add('period', r.period)
  addInt('period_budget', r.periodBudget)
  addInt('recurrence', BigInt(r.recurrence))
  addInt('sub_max', r.subMax)
  return parts.join(';')
}

// RulesForm holds the wizard's raw inputs; amounts are ugnot integer strings
// and blank fields are left out of the rules.
export interface RulesForm {
  budget: string
  payees: string[]
  period?: string
  periodBudget?: string
  min?: string
  max?: string
  approveAbove?: string
  subMax?: string
  recurrence?: string
  charge?: string[]
  notBefore?: string
  expires?: string
}

// rawRules joins the form into the key=value string Parse sees, without
// normalizing anything, so validation reports exactly what the realm would.
export function rawRules(f: RulesForm): string {
  const parts: string[] = []
  const add = (k: string, v: string | undefined) => {
    if (v !== undefined && v !== '') parts.push(k + '=' + v)
  }
  add('approve_above', f.approveAbove)
  add('budget', f.budget)
  add('charge', f.charge?.length ? f.charge.join(',') : undefined)
  add('expires', f.expires)
  add('max', f.max)
  add('min', f.min)
  add('not_before', f.notBefore)
  add('payees', f.payees.length ? f.payees.join(',') : undefined)
  add('period', f.period)
  add('period_budget', f.periodBudget)
  add('recurrence', f.recurrence)
  add('sub_max', f.subMax)
  return parts.join(';')
}

// validate returns policy.Parse's error for the form, or null.
export function validate(f: RulesForm): string | null {
  const r = parseRules(rawRules(f))
  return r.ok ? null : r.error
}

// buildRules returns the canonical rules string the realm stores
// (GetGrant.rules); throws the policy error for invalid input.
export function buildRules(f: RulesForm): string {
  const r = parseRules(rawRules(f))
  if (!r.ok) throw new Error(r.error)
  return rulesString(r.rules)
}
