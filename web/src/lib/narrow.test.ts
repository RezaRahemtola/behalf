import { describe, expect, it } from 'vitest'
import { fromIssueJson, ap2Errors } from './ap2'
import type { Grant } from './api'
import { checkDelegate, newDelegateForm, reusedSessionProblem } from './delegateForm'
import { explain, policyMessage, realmMessage, reasonMessage } from './errors'
import { WalletError } from './adena'
import { narrow } from './narrow'
import { parseRules, type Rules } from './rules'
import keys from './testdata/pubkeys.json'

const mk = (s: string): Rules => {
  const r = parseRules(s)
  if (!r.ok) throw new Error(r.error)
  return r.rules
}
const addr = (n: string) => keys.find((k) => k.name === n)!.address
const addr1 = addr('payee')
const addr2 = addr('child')

// Mirrors TestNarrow in gno/p/policy/evaluate_test.gno.
describe('narrow', () => {
  const p = 'payees=' + addr1 + ',' + addr2
  const parent = mk('budget=1000;sub_max=600;max=100;expires=500;' + p)
  it.each([
    ['ok', 'budget=600;max=100;expires=500;sub_max=600;payees=' + addr1, null],
    ['ok inherit expires', 'budget=10;max=50;payees=' + addr2, null],
    ['budget', 'budget=601;max=100;payees=' + addr1, 'policy: narrow: budget exceeds parent sub_max'],
    ['payee', 'budget=10;max=10;payees=gno.land/r/x/y', 'policy: narrow: payee not allowed by parent: gno.land/r/x/y'],
    ['max unset', 'budget=10;payees=' + addr1, 'policy: narrow: max exceeds parent max'],
    ['max higher', 'budget=10;max=101;payees=' + addr1, 'policy: narrow: max exceeds parent max'],
    ['expires later', 'budget=10;max=10;expires=501;payees=' + addr1, 'policy: narrow: expires after parent expires'],
  ])('%s', (_, child, want) => {
    expect(narrow(parent, mk(child))).toBe(want)
  })

  it('checks sub_max, charge and delegation', () => {
    expect(narrow(parent, { ...mk('budget=10;max=10;payees=' + addr1), subMax: 601n })).toBe('policy: narrow: sub_max exceeds parent sub_max')
    const shop = 'gno.land/r/demo/shop'
    const cafe = 'gno.land/r/demo/cafe'
    const cp = mk(`budget=1000;sub_max=500;payees=${shop},${cafe};charge=${shop}`)
    expect(narrow(cp, mk(`budget=10;payees=${shop};charge=${shop}`))).toBeNull()
    expect(narrow(cp, mk(`budget=10;payees=${shop},${cafe}`))).toBeNull()
    expect(narrow(cp, mk(`budget=10;payees=${cafe};charge=${cafe}`))).toBe('policy: narrow: charge payee not allowed by parent: ' + cafe)
    expect(narrow(mk('budget=1000;' + p), mk('budget=1;payees=' + addr1))).toBe('policy: narrow: delegation not allowed')
    expect(narrow(mk('budget=1000;sub_max=500;' + p), mk('budget=500;expires=9;payees=' + addr1))).toBeNull()
  })
})

const grant = (rules: string): Grant => ({
  id: 1, owner: addr('test1'), agent: addr('agent'), keyType: 'session', approver: addr('approver'), parent: 0, root: 1, rules,
  spent: 0, periodSpent: 0, periodCount: 0, deposit: 10_000_000, paid: 0, held: 0, revoked: false, children: [], expires: 4102444800,
  ap2Mandate: '', ap2Verifier: '', ap2Live: '', free: 10_000_000,
})

describe('checkDelegate', () => {
  const parent = grant(`budget=10000000;expires=4102444800;max=5000000;payees=${addr1},${addr2};period=day;sub_max=1000000`)
  const base = () => ({ ...newDelegateForm(parent), child: addr('mallory'), budget: '0.5' })

  it('prefills the parent max and payees and inherits expires', () => {
    const c = checkDelegate(base(), parent, 1_800_000_000)
    expect(c.errors).toEqual({})
    expect(c.constraints).toBe(`budget=500000;max=5000000;payees=${addr1},${addr2};period=day`)
    expect(c.stored).toBe(`budget=500000;expires=4102444800;max=5000000;payees=${addr1},${addr2};period=day`)
  })

  it('reports narrowing and child errors on their fields', () => {
    const at = (over: object) => checkDelegate({ ...base(), ...over }, parent, 1_800_000_000).errors
    expect(at({ budget: '2' }).budget).toMatch(/exceeds this grant’s sub-grant limit/)
    expect(at({ maxPerCall: '' }).maxPerCall).toMatch(/Set a max per payment/)
    expect(at({ maxPerCall: '6' }).maxPerCall).toMatch(/at most this grant’s/)
    expect(at({ child: addr('agent') }).child).toMatch(/must differ/)
    expect(at({ child: addr('approver') }).child).toMatch(/must differ/)
    expect(at({ payees: [] }).payees).toMatch(/at least one payee/)
    expect(at({ subMax: '0.6' }).subMax).toMatch(/Sub-grant limit can’t exceed the budget/)
    expect(checkDelegate(base(), grant(`budget=10;payees=${addr1}`), 1).errors.rules).toMatch(/sub-grant limit is 0/)
  })

  it('takes a session key, whose session ends with the sub-grant within 90 days', () => {
    const k = keys.find((x) => x.name === 'mallory')!
    const now = 1_800_000_000
    const c = checkDelegate({ ...base(), agentKind: 'session', agentKey: k.gpub, sessionLimit: '2' }, parent, now)
    expect(c.errors).toEqual({})
    expect(c.agent).toMatchObject({ address: k.address, keyType: 'session' })
    expect(c.sessionLimit).toBe(2_000_000n)
    expect(c.sessionExpires).toBe(now + 90 * 86400)
    expect(checkDelegate({ ...base(), agentKind: 'session', agentKey: k.gpub, expiry: '2027-01-15' }, parent, now).sessionExpires).toBeLessThan(now + 90 * 86400)
    const at = (over: object) => checkDelegate({ ...base(), agentKind: 'session', ...over }, parent, now).errors
    expect(at({ agentKey: 'nope' }).agentKey).toMatch(/Not a public key/)
    expect(at({ agentKey: keys.find((x) => x.name === 'agent')!.gpub }).agentKey).toMatch(/must differ/)
    expect(at({ agentKey: k.gpub, sessionLimit: '0' }).sessionLimit).toMatch(/above 0/)
  })

  it('names a bridge agent by the key the bridge drew', () => {
    const f = { ...base(), agentKind: 'bridge' as const, bridgeAgent: 'echo' }
    expect(checkDelegate(f, parent, 1).agent).toBeNull()
    expect(checkDelegate({ ...f, bridgeAgent: '' }, parent, 1).errors.bridgeAgent).toMatch(/Pick/)
    const k = { agent: 'echo', label: 'Echo', address: addr('mallory'), spendLimit: 7n, expiresAt: 99, reuse: false, preparedAt: 0 }
    const c = checkDelegate(f, parent, 1, k)
    expect(c.agent).toMatchObject({ address: addr('mallory'), keyType: 'session' })
    expect([c.sessionExpires, c.sessionLimit]).toEqual([99, 7n])
    expect(checkDelegate(f, parent, 1, { ...k, address: addr('agent') }).errors.bridgeAgent).toMatch(/already acts for this grant/)
    expect(checkDelegate(f, parent, 1, { ...k, address: addr('approver') }).errors.bridgeAgent).toMatch(/must differ/)
  })

  it('checks a reused session key covers the realm until the sub-grant ends', () => {
    const ns = addr('test1')
    const s = { address: addr('mallory'), pubKey: null, expiresAt: 100, expired: false, spendLimit: '1ugnot', spendUsed: '0ugnot', allowPaths: ['vm/exec:gno.land/r/' + ns], bridgeManaged: false }
    const pkg = 'gno.land/r/' + ns + '/behalf/v0'
    expect(reusedSessionProblem(s, pkg, 100)).toBeNull()
    expect(reusedSessionProblem({ ...s, allowPaths: ['*'] }, pkg, 50)).toBeNull()
    expect(reusedSessionProblem({ ...s, allowPaths: ['vm/exec:' + pkg] }, pkg, 50)).toBeNull()
    expect(reusedSessionProblem({ ...s, allowPaths: ['vm/exec:gno.land/r/' + ns + '/agents'] }, pkg, 50)).toMatch(/can’t call Behalf realms/)
    expect(reusedSessionProblem({ ...s, allowPaths: ['vm/exec:gno.land/r/' + ns.slice(0, -1)] }, pkg, 50)).toMatch(/can’t call Behalf realms/)
    expect(reusedSessionProblem({ ...s, allowPaths: ['bank/send'] }, pkg, 50)).toMatch(/can’t call Behalf realms/)
    expect(reusedSessionProblem(s, pkg, 101)).toMatch(/before the sub-grant\./)
    expect(reusedSessionProblem(s, pkg, 0)).toMatch(/before the sub-grant\./)
  })
})

describe('errors', () => {
  it('maps realm panics and keeps the raw log', () => {
    const e = new WalletError('failed', 'x', { log: 'VM call panic: behalf: deposit below budget\nstack…' })
    expect(explain(e)).toEqual({ title: 'The deposit must cover the whole budget.', detail: 'VM call panic: behalf: deposit below budget\nstack…' })
    expect(realmMessage('behalf: policy: approve_above: must be < max')).toMatch(/Approval threshold/)
    expect(realmMessage('behalf: something new')).toBeNull()
    expect(explain(new WalletError('failed', 'x', { log: 'out of gas' })).title).toBe('The transaction failed on chain.')
    expect(explain(new WalletError('rejected', 'x')).title).toBe('Declined in Adena.')
    expect(explain(new WalletError('wrong_account', 'Switch Adena account to g1abc')).title).toBe('Switch Adena account to g1abc')
    expect(policyMessage('policy: payees: invalid payee g1x')).toBe('“g1x” is not a g1 address or a gno.land/r/ realm.')
    expect(reasonMessage('bad_state')).toMatch(/deadline hasn’t passed/)
    expect(reasonMessage('unverified: boom')).toMatch(/not confirmed yet/)
  })
})

describe('ap2', () => {
  const h = 'a'.repeat(64)
  const k = 'b'.repeat(64)
  it('extracts the issue fields and validates hex', () => {
    expect(fromIssueJson(JSON.stringify({ mandateHash: h, verifierKey: k, bindAP2: 'gnokey maketx …' }))).toEqual({ mandateHash: h, verifierKey: k })
    expect(fromIssueJson('not json')).toBeNull()
    expect(fromIssueJson('[1]')).toBeNull()
    expect(ap2Errors({ mandateHash: h, verifierKey: k })).toEqual({})
    expect(Object.keys(ap2Errors({ mandateHash: h.toUpperCase(), verifierKey: k.slice(1) }))).toEqual(['mandateHash', 'verifierKey'])
  })
})
