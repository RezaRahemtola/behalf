import { describe, expect, it, vi } from 'vitest'
import type { SignedTx } from './adena'
import { createApi, type AppConfig, type Grant } from './api'
import { checkGrant, newGrantForm } from './grantForm'
import { bindAP2, delegate, openGrant, reclaim, revoke, settle, withdraw, type Ctx } from './owner'
import { parsePubKey } from './pubkey'
import keys from './testdata/pubkeys.json'

const key = (n: string) => keys.find((k) => k.name === n)!
const OWNER = key('test1').address
const ESCROW = 'gno.land/r/' + OWNER + '/behalf/v0'
const PAYEE = key('payee').address
const NOW = 1_800_000_000

const cfg = {
  chainId: 'dev', rpcPublic: '', gnoweb: '', escrow: ESCROW, agentsRealm: '', namespace: OWNER,
  gas: { OpenGrant: { wanted: 1, fee: 100 }, CreateSession: { wanted: 1, fee: 10 }, Withdraw: { wanted: 1, fee: 5 }, Reclaim: { wanted: 1, fee: 5 }, RevokeGrant: { wanted: 1, fee: 3 }, RevokeSession: { wanted: 1, fee: 1 }, BindAP2: { wanted: 1, fee: 30 } },
} as unknown as AppConfig

type Route = [number, unknown] | Array<[number, unknown]>
function api(routes: Record<string, Route>) {
  const seen: Record<string, number> = {}
  const f = vi.fn(async (input: RequestInfo | URL) => {
    const k = String(input)
    let r = routes[k] ?? [500, { error: 'no route ' + k }]
    if (Array.isArray(r[0])) {
      const list = r as Array<[number, unknown]>
      r = list[Math.min(seen[k] ?? 0, list.length - 1)]!
      seen[k] = (seen[k] ?? 0) + 1
    }
    const [status, body] = r as [number, unknown]
    return new Response(JSON.stringify(body), { status })
  })
  return createApi(f as unknown as typeof fetch)
}

const tx = (value?: string): SignedTx => ({ hash: 'aGFzaA==', height: 1, gasUsed: 1, value, raw: {} })

function ctx(routes: Record<string, Route>, value?: string) {
  const sign = vi.fn(async () => tx(value))
  const c: Ctx = { api: api(routes), wallet: { sign }, cfg, me: OWNER, nowSeconds: () => NOW }
  return { c, sign }
}

const grant = (over: Partial<Grant> = {}): Grant => ({
  id: 3, owner: OWNER, agent: key('agent').address, keyType: 'session', approver: OWNER, parent: 0, root: 3,
  rules: 'budget=10000000;payees=' + PAYEE + ';period=day', spent: 0, periodSpent: 0, periodCount: 0, deposit: 10_000_000,
  paid: 0, held: 0, revoked: false, children: [], expires: 0, ap2Mandate: '', ap2Verifier: '', ap2Live: '', free: 10_000_000, ...over,
})

describe('openGrant', () => {
  const f = { ...newGrantForm(new Date(NOW * 1000)), agentKey: key('agent').gpub, payees: [PAYEE] }
  const checked = checkGrant(f, OWNER, NOW)

  it('refuses a 17th session key before signing', async () => {
    const full = Array.from({ length: 16 }, (_, i) => ({ address: 'g1' + i, expired: i < 2 }))
    const { c, sign } = ctx({ ['/api/sessions?account=' + OWNER]: [200, { sessions: full }] })
    expect(await openGrant(c, checked, true).run()).toMatchObject({ status: 'refused', reason: expect.stringMatching(/16 session keys/) })
    expect(sign).not.toHaveBeenCalled()
  })

  it('signs OpenGrant then create_session in one tx and verifies both', async () => {
    const g = grant({ rules: checked.stored })
    const { c, sign } = ctx({
      '/api/grants/3': [200, g],
      ['/api/sessions?account=' + OWNER]: [
        [200, { sessions: [] }],
        [200, { sessions: [{ address: key('agent').address, expired: false }] }],
      ],
    }, '3')
    const a = openGrant(c, checked, true)
    expect(a.fee).toBe(110n)
    expect(await a.run()).toMatchObject({ status: 'ok', id: '3' })
    expect(sign).toHaveBeenCalledWith(a.msgs, { signer: OWNER, gasKey: ['OpenGrant', 'CreateSession'] })
    expect(a.msgs[0]).toEqual({
      type: '/vm.m_call',
      value: {
        caller: OWNER, send: '10000000ugnot', pkg_path: ESCROW, func: 'OpenGrant',
        args: [key('agent').address, 'session', checked.constraints, OWNER, String(checked.expires)],
      },
    })
    expect(a.msgs[1]).toEqual({
      type: '/auth.m_create_session',
      value: {
        creator: OWNER,
        session_key: { type_url: '/tm.PubKeySecp256k1', value: btoa(String.fromCharCode(0x0a, 0x21, ...atob(key('agent').pubkey).split('').map((ch) => ch.charCodeAt(0)))) },
        expires_at: String(checked.expires), allow_paths: ['vm/exec:gno.land/r/' + OWNER], spend_limit: '5000000ugnot',
      },
    })
  })

  it('refuses when the stored rules differ from the reviewed ones', async () => {
    const { c } = ctx({ '/api/grants/3': [200, grant({ rules: 'budget=1;payees=' + PAYEE + ';period=day' })] }, '3')
    expect(await openGrant(c, checked, false).run()).toMatchObject({ status: 'refused', reason: expect.stringMatching(/^rules on chain differ/) })
  })

  it('takes the grant id from the node when the wallet hides it', async () => {
    const { c } = ctx({ '/api/txs?hash=aGFzaA%3D%3D': [200, { value: '3' }], '/api/grants/3': [200, grant({ rules: checked.stored })] })
    expect(await openGrant(c, checked, false).run()).toMatchObject({ status: 'ok', id: '3' })
  })
})

describe('owner actions', () => {
  it('does not send a withdrawal above the free funds', async () => {
    const { c, sign } = ctx({ '/api/grants/3': [200, grant({ free: 1_000_000 })] })
    expect(await withdraw(c, grant(), 2_000_000n).run()).toMatchObject({ status: 'refused', reason: 'more than the free funds', tx: null })
    expect(sign).not.toHaveBeenCalled()
  })

  it('withdraws only when the deposit dropped by the amount', async () => {
    const { c } = ctx({ '/api/grants/3': [[200, grant()], [200, grant({ deposit: 8_000_000 })]] })
    const a = withdraw(c, grant(), 2_000_000n)
    expect(a.msgs[0]!.value).toMatchObject({ func: 'Withdraw', args: ['3', '2000000'], send: '' })
    expect(await a.run()).toMatchObject({ status: 'ok' })
    const { c: c2 } = ctx({ '/api/grants/3': [200, grant()] })
    expect(await withdraw(c2, grant(), 2_000_000n).run()).toMatchObject({ status: 'refused', reason: 'deposit unchanged on chain' })
  })

  it('reclaims only past the deadline and shows the returned reason', async () => {
    const hold = (state: string, deadline: number) => ({ id: '3/p', grant: 3, payee: PAYEE, amount: 1, paymentId: 'p', deadline, ref: '', state, at: 0 })
    let t = ctx({ '/api/holds/3/p': [200, hold('held', NOW + 10)] })
    expect(await reclaim(t.c, '3/p').run()).toMatchObject({ status: 'refused', reason: 'the deadline has not passed yet', tx: null })
    expect(t.sign).not.toHaveBeenCalled()
    t = ctx({ '/api/holds/3/p': [200, hold('held', NOW - 10)] }, 'bad_state')
    expect(await reclaim(t.c, '3/p').run()).toMatchObject({ status: 'refused', reason: 'bad_state' })
    t = ctx({ '/api/holds/3/p': [[200, hold('held', NOW - 10)], [200, hold('reclaimed', NOW - 10)]] }, 'ok')
    expect(await reclaim(t.c, '3/p').run()).toMatchObject({ status: 'ok' })
  })

  it('revokes the grant and the agent session in one tx', async () => {
    const s = { address: key('agent').address, pubKey: { type_url: '/tm.PubKeySecp256k1', value: 'AAA' }, expired: false }
    const { c, sign } = ctx({
      '/api/grants/3': [[200, grant()], [200, grant({ revoked: true })]],
      ['/api/sessions?account=' + OWNER]: [200, { sessions: [] }],
    })
    const a = revoke(c, grant(), s as never)
    expect(a.msgs).toEqual([
      { type: '/vm.m_call', value: { caller: OWNER, send: '', pkg_path: ESCROW, func: 'RevokeGrant', args: ['3'] } },
      { type: '/auth.m_revoke_session', value: { creator: OWNER, session_key: s.pubKey } },
    ])
    expect(await a.run()).toMatchObject({ status: 'ok' })
    expect(sign).toHaveBeenCalledWith(a.msgs, { signer: OWNER, gasKey: ['RevokeGrant', 'RevokeSession'] })
  })

  it('does not bind AP2 twice', async () => {
    const { c, sign } = ctx({ '/api/grants/3': [200, grant({ ap2Mandate: 'a'.repeat(64) })] })
    expect(await bindAP2(c, grant(), 'b'.repeat(64), 'c'.repeat(64)).run()).toMatchObject({ status: 'refused', tx: null })
    expect(sign).not.toHaveBeenCalled()
  })
})

describe('delegate', () => {
  const rules = 'budget=500000;payees=' + PAYEE
  const parent = grant({ rules: rules + ';sub_max=1000000' })
  const sk = key('child')

  it('signs DelegateGrant for a session key with its create_session and verifies both', async () => {
    const { c, sign } = ctx({
      '/api/grants/3': [200, parent],
      '/api/grants/7': [200, grant({ id: 7, parent: 3, agent: sk.address, keyType: 'session', rules })],
      ['/api/sessions?account=' + OWNER]: [
        [200, { sessions: [] }],
        [200, { sessions: [{ address: sk.address, expired: false }] }],
      ],
    }, '7')
    const child = { address: sk.address, keyType: 'session' as const, any: parsePubKey(sk.gpub).any }
    const a = delegate(c, parent, child, rules, rules, { expires: NOW + 3600, limit: 5_000_000n })
    expect(await a.run()).toMatchObject({ status: 'ok', id: '7' })
    expect(sign).toHaveBeenCalledWith(a.msgs, { signer: OWNER, gasKey: ['DelegateGrant', 'CreateSession'] })
    expect(a.msgs[0]).toEqual({
      type: '/vm.m_call',
      value: { caller: OWNER, send: '', pkg_path: ESCROW, func: 'DelegateGrant', args: ['3', sk.address, 'session', rules] },
    })
    expect(a.msgs[1]).toMatchObject({ type: '/auth.m_create_session', value: { creator: OWNER, expires_at: String(NOW + 3600), spend_limit: '5000000ugnot' } })
  })

  it('refuses a sub-grant recorded with another key type', async () => {
    const { c } = ctx({
      '/api/grants/3': [200, parent],
      '/api/grants/7': [200, grant({ id: 7, parent: 3, agent: sk.address, keyType: 'account', rules })],
    }, '7')
    const a = delegate(c, parent, { address: sk.address, keyType: 'session' }, rules, rules)
    expect(a.msgs).toHaveLength(1)
    expect(await a.run()).toMatchObject({ status: 'refused', reason: 'grant 7 is not the one sent' })
  })
})

describe('settle', () => {
  const pending: SignedTx = { hash: 'aGFzaA==', height: 0, gasUsed: 0, value: undefined, raw: {} }

  it('waits for a tx returned before its block, then verifies with its committed value', async () => {
    const parent = grant()
    const child = key('child').address
    const { c, sign } = ctx({
      '/api/grants/3': [200, parent],
      '/api/txs?hash=aGFzaA%3D%3D': [
        [404, { gone: true }],
        [200, { hash: 'aGFzaA==', height: 9, failed: false, value: '7' }],
      ],
      '/api/grants/7': [200, grant({ id: 7, parent: 3, agent: child, keyType: 'account', rules: 'budget=500000;payees=' + PAYEE })],
    })
    sign.mockResolvedValueOnce(pending)
    const out = await delegate(c, parent, { address: child, keyType: 'account' }, 'budget=500000;payees=' + PAYEE, 'budget=500000;payees=' + PAYEE).run()
    expect(out).toMatchObject({ status: 'ok', id: '7', tx: { height: 9, value: '7' } })
  })

  it('reports a tx that failed in its block', async () => {
    const { c } = ctx({ '/api/txs?hash=aGFzaA%3D%3D': [200, { hash: 'aGFzaA==', height: 9, failed: true }] })
    await expect(settle(c, pending, 1)).rejects.toMatchObject({ kind: 'failed' })
  })
})
