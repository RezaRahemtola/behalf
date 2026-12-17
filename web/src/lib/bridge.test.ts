import { describe, expect, it, vi } from 'vitest'
import { createApi, type AppConfig } from './api'
import { ApiError } from './api'
import { bridgeAgentOf, bridgeError, bridgeExpiry, bridgeKey, bridgeTtlFor, commitBridge, KEY_MAX_AGE_MS, ownerPicksEnd, stale, type BridgeKey } from './bridge'
import { parsePubKey } from './pubkey'
import keys from './testdata/pubkeys.json'

const key = (n: string) => keys.find((k) => k.name === n)!
const OWNER = key('test1').address
const OTHER = key('approver').address
const AGENT = key('agent')
const EXP = 1_800_000_000
const cfg = { namespace: OWNER } as AppConfig

function fetcher(routes: Record<string, Array<[number, unknown]>>) {
  const calls: Array<{ path: string; body?: unknown }> = []
  const f = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
    const path = String(input)
    calls.push({ path, body: init?.body ? JSON.parse(String(init.body)) : undefined })
    const list = routes[path] ?? [[500, { error: 'no route' }]]
    const [status, body] = list.length > 1 ? list.shift()! : list[0]!
    return new Response(JSON.stringify(body), { status })
  })
  return { api: createApi(f as unknown as typeof fetch), calls }
}

const config = (agent: object) => [[200, { bridgeAgents: [{ name: 'bot', label: 'Demo bot', bound: false, ...agent }] }]] as Array<[number, unknown]>

const prepared = (over: object = {}) => ({
  agent: 'bot', master: OWNER, address: AGENT.address, pubkey: AGENT.gpub, any: parsePubKey(AGENT.gpub).any,
  allowPaths: ['vm/exec:gno.land/r/' + OWNER], spendLimit: '14064000ugnot', expiresAt: EXP, ...over,
})

describe('bridgeKey', () => {
  it('takes a prepared key that matches what the app signs', async () => {
    const { api, calls } = fetcher({ '/api/config': config({}), '/api/sessions/prepare': [[200, prepared()]] })
    const k = await bridgeKey(api, cfg, 'bot', OWNER, EXP)
    expect(k).toEqual({ agent: 'bot', label: 'Demo bot', address: AGENT.address, any: parsePubKey(AGENT.gpub).any, spendLimit: 14_064_000n, expiresAt: EXP, reuse: false, preparedAt: expect.any(Number) })
    expect(calls[1]).toEqual({ path: '/api/sessions/prepare', body: { agent: 'bot', master: OWNER, expiresAt: EXP } })
  })

  it('asks the bridge to drop the unsigned key it supersedes', async () => {
    const { api, calls } = fetcher({ '/api/config': config({}), '/api/sessions/prepare': [[200, prepared()]] })
    const old = await bridgeKey(api, cfg, 'bot', OWNER, EXP)
    await bridgeKey(api, cfg, 'bot', OWNER, EXP, old)
    expect(calls[3]!.body).toEqual({ agent: 'bot', master: OWNER, expiresAt: EXP, replaces: AGENT.address })
    await bridgeKey(api, cfg, 'bot', OWNER, EXP, { ...old, reuse: true })
    await bridgeKey(api, cfg, 'bot', OWNER, EXP, { ...old, agent: 'other' })
    expect(calls[5]!.body).not.toHaveProperty('replaces')
    expect(calls[7]!.body).not.toHaveProperty('replaces')
  })

  it.each([
    ['another address', { address: key('payee').address }],
    ['another master', { master: OTHER }],
    ['wider allow paths', { allowPaths: ['vm/exec:gno.land/r/' + OWNER, 'vm/exec:gno.land/r/x'] }],
    ['another expiry', { expiresAt: EXP + 1 }],
    ['a non-ugnot limit', { spendLimit: '5foo' }],
  ])('refuses a prepared key with %s', async (_, over) => {
    const { api } = fetcher({ '/api/config': config({}), '/api/sessions/prepare': [[200, prepared(over)]] })
    await expect(bridgeKey(api, cfg, 'bot', OWNER, EXP)).rejects.toThrow(/different terms/)
  })

  it('reuses my live session of the agent without a new key', async () => {
    const { api, calls } = fetcher({
      '/api/config': config({ bound: true, master: OWNER, address: AGENT.address, expiresAt: EXP }),
      ['/api/sessions?account=' + OWNER]: [[200, { sessions: [{ address: AGENT.address, expired: false, expiresAt: EXP, spendLimit: '9ugnot' }] }]],
    })
    expect(await bridgeKey(api, cfg, 'bot', OWNER, EXP - 10)).toMatchObject({ reuse: true, address: AGENT.address, expiresAt: EXP, spendLimit: 9n })
    expect(calls.some((c) => c.path === '/api/sessions/prepare')).toBe(false)
  })

  it('reuses my live session of a per-owner agent, found among its keys', async () => {
    const { api, calls } = fetcher({
      '/api/config': config({ perOwner: true, keys: [key('payee').address, AGENT.address] }),
      ['/api/sessions?account=' + OWNER]: [[200, { sessions: [{ address: AGENT.address, expired: false, expiresAt: EXP, spendLimit: '9ugnot' }] }]],
    })
    expect(await bridgeKey(api, cfg, 'bot', OWNER, EXP - 10)).toMatchObject({ reuse: true, address: AGENT.address })
    expect(calls.some((c) => c.path === '/api/sessions/prepare')).toBe(false)
  })

  it('says when the agent takes keys from its owners only', () => {
    expect(bridgeError(new ApiError(403, 'x', 'not_allowed'), OWNER)).toBe('This agent takes keys from its listed owners only. Pick another agent.')
  })

  it('says who holds a bound agent', async () => {
    const { api } = fetcher({
      '/api/config': config({ bound: true, master: OTHER, address: AGENT.address }),
      '/api/sessions/prepare': [[409, { error: 'bound to ' + OTHER + '; its owner must revoke first', code: 'bound', master: OTHER }]],
    })
    const e = await bridgeKey(api, cfg, 'bot', OWNER, EXP).catch((x: unknown) => x)
    expect(bridgeError(e, OWNER)).toBe('In use by g1ge87r9…plf8. Pick another agent.')
  })
})

describe('commitBridge', () => {
  it('retries until the session is on chain', async () => {
    const { api, calls } = fetcher({
      '/api/sessions/commit': [
        [409, { error: 'not yet', code: 'not_on_chain' }],
        [409, { error: 'not yet', code: 'not_on_chain' }],
        [200, { name: 'bot', label: 'Demo bot', bound: true, address: AGENT.address, master: OWNER }],
      ],
    })
    expect(await commitBridge(api, 'bot', AGENT.address, 1000, 1)).toMatchObject({ bound: true })
    expect(calls).toHaveLength(3)
  })

  it('does not retry a refusal', async () => {
    const { api, calls } = fetcher({ '/api/sessions/commit': [[409, { error: 'bound to ' + OTHER, code: 'bound' }]] })
    await expect(commitBridge(api, 'bot', AGENT.address, 1000, 1)).rejects.toThrow(/bound to/)
    expect(calls).toHaveLength(1)
  })
})

describe('bridge key terms', () => {
  it('ends inside the bridge maximum and goes stale after 10 minutes', () => {
    expect(bridgeExpiry(86_400, 1000)).toBe(1000 + 86_400 - 600)
    const k = { reuse: false, preparedAt: 0 } as BridgeKey
    expect(stale(k, KEY_MAX_AGE_MS)).toBe(false)
    expect(stale(k, KEY_MAX_AGE_MS + 1)).toBe(true)
    expect(stale({ ...k, reuse: true }, KEY_MAX_AGE_MS + 1)).toBe(false)
  })

  it('gives the demo owners the longer key', () => {
    const a = { name: 'bot', label: '', bound: false, maxTtlSeconds: 86_400, ownerMaxTtlSeconds: 1_209_600, owners: [OWNER] }
    expect(ownerPicksEnd(a, OWNER)).toBe(true)
    expect(bridgeTtlFor(a, OWNER)).toBe(1_209_600)
    expect(ownerPicksEnd(a, 'g1other')).toBe(false)
    expect(bridgeTtlFor(a, 'g1other')).toBe(86_400)
    expect(bridgeTtlFor({ ...a, owners: undefined }, OWNER)).toBe(86_400)
  })

  it('says a lost key in plain words', () => {
    expect(bridgeError(new ApiError(404, 'no prepared key for this address', 'no_pending'), OWNER)).toBe('The bridge lost this key. Draw a new one.')
  })

  it('asks for a key ending inside the agent maximum', async () => {
    const { api, calls } = fetcher({
      '/api/config': config({ maxTtlSeconds: 3600 }),
      '/api/sessions/prepare': [[409, { error: 'x', code: 'busy' }]],
    })
    const before = Math.floor(Date.now() / 1000)
    await bridgeKey(api, cfg, 'bot', OWNER).catch(() => {})
    const exp = (calls[1]!.body as { expiresAt: number }).expiresAt
    expect(exp).toBeGreaterThanOrEqual(before + 3000)
    expect(exp).toBeLessThanOrEqual(Math.floor(Date.now() / 1000) + 3000)
  })
})

describe('bridgeAgentOf', () => {
  it('finds the agent by its key or any of its per-owner keys', () => {
    const c = { bridgeAgents: [{ name: 'a', label: 'A', bound: true, address: OWNER }, { name: 'b', label: 'B', bound: false, perOwner: true, keys: [AGENT.address] }] } as AppConfig
    expect(bridgeAgentOf(c, OWNER)?.name).toBe('a')
    expect(bridgeAgentOf(c, AGENT.address)?.name).toBe('b')
    expect(bridgeAgentOf(c, OTHER)).toBeUndefined()
  })
})
