import { describe, expect, it } from 'vitest'
import { checkGrant, dayEnd, formatDate, headline, newGrantForm, ruleLines, type GrantForm } from './grantForm'
import keys from './testdata/pubkeys.json'
import { parseRules } from './rules'

const key = (n: string) => keys.find((k) => k.name === n)!
const OWNER = key('test1').address
const APPROVER = key('approver').address
const PAYEE = key('payee').address
const INFER = 'gno.land/r/' + OWNER + '/agents/inference/v0'
const NOW = Math.floor(new Date(2026, 11, 8, 12).getTime() / 1000)

function form(over: Partial<GrantForm> = {}): GrantForm {
  return { ...newGrantForm(new Date(2026, 11, 8, 12)), agentKey: key('agent').gpub, payees: [INFER, PAYEE], ...over }
}

describe('checkGrant', () => {
  it('builds OpenGrant arguments from the default form', () => {
    const c = checkGrant(form(), OWNER, NOW)
    expect(c.errors).toEqual({})
    expect(c.agent).toMatchObject({ address: key('agent').address, keyType: 'session' })
    expect(c.agent?.any?.type_url).toBe('/tm.PubKeySecp256k1')
    expect(c.approver).toBe(OWNER)
    expect(c.deposit).toBe(10_000_000n)
    expect(c.sessionLimit).toBe(5_000_000n)
    expect(c.expires).toBe(dayEnd('2027-01-07'))
    expect(c.constraints).toBe(`approve_above=2000000;budget=10000000;max=5000000;payees=${INFER},${PAYEE};period=day;period_budget=6000000`)
    expect(c.stored).toBe(`approve_above=2000000;budget=10000000;expires=${c.expires};max=5000000;payees=${INFER},${PAYEE};period=day;period_budget=6000000`)
    expect(parseRules(c.stored).ok).toBe(true)
  })

  it('maps each policy error to its field in plain words', () => {
    const cases: Array<[Partial<GrantForm>, string, RegExp]> = [
      [{ approveAbove: '5' }, 'approveAbove', /below the max per payment/],
      [{ maxPerCall: '', approveAbove: '10' }, 'approveAbove', /below the budget/],
      [{ periodBudget: '11' }, 'periodBudget', /can’t exceed the total budget/],
      [{ subMax: '11' }, 'subMax', /can’t exceed the total budget/],
      [{ min: '6' }, 'min', /can’t exceed the maximum/],
      [{ payees: [] }, 'payees', /at least one payee/],
      [{ budget: '0', deposit: '0' }, 'budget', /more than 0/],
      [{ budget: '1.0000001' }, 'budget', /up to 6 decimals/],
      [{ deposit: '9' }, 'deposit', /at least 10 GNOT/],
      [{ expiry: '2026-12-01' }, 'expiry', /future/],
      [{ expiry: '2027-04-01' }, 'expiry', /90 days/],
      [{ agentKey: 'nope' }, 'agentKey', /Not a public key/],
      [{ agentKey: key('test1').gpub }, 'agentKey', /own account/],
      [{ approver: key('agent').address }, 'approver', /can’t be the agent/],
      [{ approver: 'g1bad' }, 'approver', /valid g1/],
      [{ sessionLimit: '0' }, 'sessionLimit', /above 0/],
      [{ recurrence: '0' }, 'recurrence', /whole number/],
      [{ charge: [PAYEE] }, 'charge', /Only realms can pull/],
      [{ agentKind: 'account', agentAddress: 'g1xyz' }, 'agentAddress', /valid g1/],
      [{ agentKind: 'bridge' }, 'agent', /Pick a bridge agent/],
    ]
    for (const [over, field, re] of cases) {
      const c = checkGrant(form(over), OWNER, NOW)
      expect(c.errors[field as keyof typeof c.errors], JSON.stringify(over)).toMatch(re)
    }
  })

  it('accepts an account agent beyond 90 days, a separate approver and blank optionals', () => {
    const c = checkGrant(
      form({ agentKind: 'account', agentAddress: PAYEE, approver: APPROVER, expiry: '2027-06-01', periodBudget: '', maxPerCall: '', approveAbove: '', payees: [INFER] }),
      OWNER,
      NOW,
    )
    expect(c.errors).toEqual({})
    expect(c.agent).toEqual({ address: PAYEE, keyType: 'account' })
    expect(c.approver).toBe(APPROVER)
    expect(c.constraints).toBe(`budget=10000000;payees=${INFER};period=day`)
  })

  it('includes recurrence, charge and not_before from the advanced fields', () => {
    const c = checkGrant(form({ recurrence: '3', charge: [INFER], notBefore: '2026-12-10', period: 'week' }), OWNER, NOW)
    expect(c.errors).toEqual({})
    expect(c.constraints).toContain(`charge=${INFER}`)
    expect(c.constraints).toContain('recurrence=3')
    expect(c.constraints).toContain('period=week')
    expect(c.constraints).toContain('not_before=' + Math.floor(new Date(2026, 11, 10).getTime() / 1000))
  })
})

describe('summary', () => {
  const c = checkGrant(form(), OWNER, NOW)
  const labels = { me: OWNER, agents: [{ name: 'inference', realm: INFER }] }

  it('reads as one sentence', () => {
    expect(headline(c.rules!, OWNER, labels)).toBe(
      'Can spend up to 6 GNOT/day (10 GNOT in total), never more than 5 GNOT per payment, only to inference or g1nqzz0j…df0y, asks you above 2 GNOT.',
    )
    expect(headline(c.rules!, APPROVER, labels)).toMatch(/asks g1ge87r9…plf8 above 2 GNOT\.$/)
    const plain = parseRules(`budget=1500000;payees=${INFER}`)
    expect(plain.ok && headline(plain.rules, OWNER, labels)).toBe('Can spend up to 1.5 GNOT in total, only to inference.')
  })

  it('lists every rule', () => {
    expect(ruleLines(c.rules!, OWNER, labels)).toEqual([
      { label: 'Total budget', value: '10 GNOT' },
      { label: 'Per day', value: 'up to 6 GNOT' },
      { label: 'Per payment', value: 'at most 5 GNOT' },
      { label: 'Pays only', value: 'inference, g1nqzz0j…df0y' },
      { label: 'Approval', value: 'You approve anything above 2 GNOT' },
      { label: 'Sub-agents', value: 'may not delegate' },
      { label: 'Ends', value: formatDate(c.expires) },
    ])
    const r = parseRules(`budget=10;min=2;max=5;recurrence=4;period=hour;payees=${INFER};charge=${INFER};sub_max=3;not_before=100;expires=200`)
    const lines = r.ok ? ruleLines(r.rules, APPROVER, labels) : []
    expect(lines.map((l) => l.value)).toContain('0.000002 – 0.000005 GNOT')
    expect(lines.map((l) => l.value)).toContain('at most 4 per hour')
    expect(lines.map((l) => l.value)).toContain('may pass on up to 0.000003 GNOT')
    expect(lines.find((l) => l.label === 'May pull payments')?.value).toBe('inference')
    expect(lines.find((l) => l.label === 'Approval')?.value).toBe('Never asks: every payment within the limits goes through')
  })
})
