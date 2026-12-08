// @vitest-environment node
import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { buildRules, parseRules, rawRules, rulesString, validate, type Rules } from './rules'
import { addr1, addr2, boundaryAccepted, canonical, chargeRejections, rejections, roundTrip } from './rules.fixtures'

const goTest = readFileSync(new URL('../../../gno/p/policy/parse_test.gno', import.meta.url), 'utf8')

function section(name: string): string {
  const start = goTest.indexOf('func ' + name + '(')
  const end = goTest.indexOf('\nfunc ', start + 1)
  return goTest.slice(start, end < 0 ? undefined : end)
}

function mustParse(s: string): Rules {
  const r = parseRules(s)
  if (!r.ok) throw new Error(r.error)
  return r.rules
}

// Evaluates the Go string expressions of parse_test.gno: literals and the
// test's constants joined with +.
const goConsts: Record<string, string> = {
  addr1, addr2, p: ';payees=' + addr1, shop: 'gno.land/r/demo/shop', cafe: 'gno.land/r/demo/cafe',
}

function splitTop(s: string, sep: string): string[] {
  const out: string[] = []
  let cur = ''
  let quoted = false
  for (let i = 0; i < s.length; i++) {
    const c = s[i]!
    if (quoted && c === '\\') {
      cur += c + s[++i]
      continue
    }
    if (c === '"') quoted = !quoted
    if (!quoted && c === sep) {
      out.push(cur)
      cur = ''
      continue
    }
    cur += c
  }
  out.push(cur)
  return out
}

function goExpr(expr: string): string {
  return splitTop(expr, '+')
    .map((t) => t.trim())
    .map((t) => {
      if (t.startsWith('"')) return JSON.parse(t) as string
      const v = goConsts[t]
      if (v === undefined) throw new Error('unknown Go identifier ' + t)
      return v
    })
    .join('')
}

const goLines = (fn: string, re: RegExp) => [...section(fn).matchAll(re)].map((m) => m[1]!)

describe('fixtures track parse_test.gno', () => {
  it('has the same rejection cases, inputs and errors', () => {
    const cases = goLines('TestRejections', /^\t\t\{(.*)\},$/gm).map((l) => splitTop(l, ',').map(goExpr))
    expect(cases).toEqual(rejections)
  })
  it('has the same boundary and round-trip inputs', () => {
    expect(goLines('TestBoundaryAccepted', /^\t\t(".*),$/gm).map(goExpr)).toEqual(boundaryAccepted)
    expect(goLines('TestRoundTrip', /^\t\t(".*),$/gm).map(goExpr)).toEqual(roundTrip)
  })
  it('has the same charge rejections', () => {
    const cases = goLines('TestParseCharge', /^\t\t("budget=100;payees=" \+ shop .*),$/gm).map((l) => splitTop(l, ':').map(goExpr))
    expect(new Set(cases.map((c) => JSON.stringify(c)))).toEqual(new Set(chargeRejections.map((c) => JSON.stringify(c))))
  })
})

describe('parseRules mirrors policy.Parse', () => {
  it.each(rejections)('rejects %s', (_name, input, error) => {
    expect(parseRules(input)).toEqual({ ok: false, error })
  })

  it.each(chargeRejections)('rejects charge %s', (input, error) => {
    expect(parseRules(input)).toEqual({ ok: false, error })
  })

  it.each(boundaryAccepted)('accepts %s', (input) => {
    expect(parseRules(input).ok).toBe(true)
  })

  it('parses the full example', () => {
    const r = mustParse(
      'approve_above=500;budget=1000000;expires=2000;max=900;max_per_call=800;min=10;not_before=1000;payees=' +
        addr1 + ',gno.land/r/demo/shop,' + addr2 + ';period=week;period_budget=50000;recurrence=3;sub_max=200000',
    )
    expect(r).toEqual({
      budget: 1000000n, periodBudget: 50000n, min: 10n, max: 800n, approveAbove: 500n, subMax: 200000n,
      period: 'week', recurrence: 3n, notBefore: 1000n, expires: 2000n,
      payees: [addr1, 'gno.land/r/demo/shop', addr2], charge: [],
    })
  })

  it('defaults and folds max_per_call', () => {
    const d = mustParse('budget=100;payees=' + addr1)
    expect([d.period, d.max, d.recurrence]).toEqual(['day', 0n, 0n])
    expect(mustParse('budget=100;payees=' + addr1 + ';max=50;max_per_call=30').max).toBe(30n)
    expect(mustParse('budget=100;payees=' + addr1 + ';max=20;max_per_call=30').max).toBe(20n)
    expect(mustParse('budget=100;payees=' + addr1 + ';max_per_call=30').max).toBe(30n)
  })

  it('accepts realm payees', () => {
    expect(parseRules('budget=100;payees=gno.land/r/demo/my-shop_v1.2').ok).toBe(true)
  })

  it.each(roundTrip)('round-trips %s', (input) => {
    const s1 = rulesString(mustParse(input))
    expect(rulesString(mustParse(s1))).toBe(s1)
    expect(mustParse(s1)).toEqual(mustParse(input))
  })

  it.each(canonical)('canonicalizes %s', (input, want) => {
    expect(rulesString(mustParse(input))).toBe(want)
  })
})

describe('form builder', () => {
  const shop = 'gno.land/r/demo/shop'

  it('builds the canonical string', () => {
    const f = { budget: '10000000', payees: [addr1, shop], charge: [shop], period: 'day', periodBudget: '6000000', max: '5000000', approveAbove: '2000000', subMax: '1000000', min: '' }
    expect(validate(f)).toBeNull()
    expect(buildRules(f)).toBe(
      'approve_above=2000000;budget=10000000;charge=' + shop + ';max=5000000;payees=' + addr1 + ',' + shop + ';period=day;period_budget=6000000;sub_max=1000000',
    )
  })

  it('reports policy errors for bad forms', () => {
    expect(validate({ budget: '', payees: [addr1] })).toBe('policy: budget: required')
    expect(validate({ budget: '0', payees: [addr1] })).toBe('policy: budget: must be > 0')
    expect(validate({ budget: '100', payees: [] })).toBe('policy: payees: required')
    expect(validate({ budget: '100', payees: [addr1], approveAbove: '100' })).toBe('policy: approve_above: must be < budget')
    expect(validate({ budget: '100', payees: [addr1], max: '50', approveAbove: '50' })).toBe('policy: approve_above: must be < max')
    expect(validate({ budget: '100', payees: [addr1], periodBudget: '101' })).toBe('policy: period_budget: must be <= budget')
    expect(validate({ budget: '100', payees: [addr1], subMax: '101' })).toBe('policy: sub_max: must be <= budget')
    expect(validate({ budget: '100', payees: [addr1], min: '20', max: '10' })).toBe('policy: min: must be <= max')
    expect(validate({ budget: '100', payees: [addr1], charge: [addr1] })).toBe('policy: charge: not a realm payee ' + addr1)
    expect(validate({ budget: '100', payees: [addr1], charge: [shop] })).toBe('policy: charge: not in payees ' + shop)
    expect(validate({ budget: '100', payees: [addr1], period: 'month' })).toBe('policy: period: must be hour, day or week')
    expect(validate({ budget: '100', payees: [' ' + addr1] })).toBe('policy: spaces not allowed')
    expect(validate({ budget: '1.5', payees: [addr1] })).toBe('policy: budget: invalid integer')
    expect(() => buildRules({ budget: '0', payees: [addr1] })).toThrow('policy: budget: must be > 0')
  })

  it('leaves blank fields out', () => {
    expect(rawRules({ budget: '5', payees: [addr1], max: '', charge: [] })).toBe('budget=5;payees=' + addr1)
  })
})
