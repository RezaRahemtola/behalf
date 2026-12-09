// @vitest-environment node
import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { isAddress } from './address'
import { behalfScoped, createSession, mCall, revokeSession, signerOf, type Msg } from './msgs'
import { parsePubKey, pubKeyFromAny } from './pubkey'
import keys from './testdata/pubkeys.json'

const golden = JSON.parse(readFileSync(new URL('./testdata/msgs.golden.json', import.meta.url), 'utf8')) as Record<string, Msg>

const key = (name: string) => {
  const k = keys.find((k) => k.name === name)
  if (!k) throw new Error(name)
  return k
}
const NS = key('test1').address
const BEHALF = 'gno.land/r/' + NS + '/behalf/v0'

describe('pubkey', () => {
  it.each(keys)('derives $name from gpub and base64', (k) => {
    const a = parsePubKey(k.gpub)
    expect(a.address).toBe(k.address)
    const b = parsePubKey(k.pubkey)
    expect(b.address).toBe(k.address)
    expect(b.any).toEqual(a.any)
    expect(pubKeyFromAny(a.any).address).toBe(k.address)
    expect(isAddress(k.address)).toBe(true)
  })

  it('rejects bad keys', () => {
    expect(() => parsePubKey('gpub1abc')).toThrow()
    expect(() => parsePubKey('AAAA')).toThrow('compressed secp256k1')
    expect(() => parsePubKey('not base64!')).toThrow()
    expect(() => pubKeyFromAny({ type_url: '/tm.PubKeyEd25519', value: '' })).toThrow('unsupported')
  })

  it('validates addresses like gno', () => {
    expect(isAddress(NS.toUpperCase())).toBe(true)
    for (const bad of ['', 'g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf1', 'g1jg8mtutu9', 'cosmos1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5', key('agent').gpub, 'G1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5']) {
      expect(isAddress(bad)).toBe(false)
    }
  })
})

describe('msgs golden', () => {
  const agent = parsePubKey(key('agent').gpub)
  const built: Record<string, Msg> = {
    openGrant: mCall(NS, BEHALF, 'OpenGrant', [agent.address, 'session', 'budget=10000000;payees=' + key('payee').address + ';period=day', key('approver').address, 1767225600], '10000000ugnot'),
    approve: mCall(key('approver').address, BEHALF, 'Approve', ['3.pay-big.1']),
    withdraw: mCall(NS, BEHALF, 'Withdraw', [3n, 2500000n]),
    createSession: createSession(NS, agent.any, 1767225600, ['vm/exec:gno.land/r/' + NS], '40000000ugnot', { namespace: NS, nowSeconds: 1767225600 - 7 * 86400 }),
    revokeSession: revokeSession(NS, agent.any),
  }

  it('matches testdata/msgs.golden.json', () => {
    expect(built).toEqual(golden)
  })

  it('names the signer', () => {
    expect(signerOf(built.approve!)).toBe(key('approver').address)
    expect(signerOf(built.createSession!)).toBe(NS)
  })

  it('rejects malformed coins and paths', () => {
    expect(() => mCall(NS, BEHALF, 'OpenGrant', [], '1.5gnot')).toThrow()
  })

  describe('createSession scope', () => {
    const now = 1767225600
    const scope = { namespace: NS, nowSeconds: now }
    const root = 'vm/exec:gno.land/r/' + NS
    const make = (paths: string[], limit = '1ugnot', exp = now + 3600) => () => createSession(NS, agent.any, exp, paths, limit, scope)

    it('accepts the namespace and realms under it', () => {
      expect(make([root, root + '/behalf/v0', root + '/agents/echo/v0'])).not.toThrow()
      expect(make([root], '1ugnot', now + 90 * 86400)).not.toThrow()
    })

    it.each([
      ['no paths', []],
      ['nine paths', Array(9).fill(root)],
      ['wildcard', ['*']],
      ['other namespace', ['vm/exec:gno.land/r/' + key('payee').address]],
      ['namespace prefix', [root + 'x']],
      ['bank send', ['bank/send']],
      ['vm/run', ['vm/run:gno.land/r/' + NS]],
      ['dotdot', [root + '/../x']],
      ['empty segment', [root + '//x']],
      ['trailing slash', [root + '/']],
      ['uppercase', [root + '/Behalf']],
    ])('rejects %s', (_n, paths) => {
      expect(make(paths)).toThrow()
    })

    it.each([[''], ['0ugnot'], ['01ugnot'], ['1.5ugnot'], ['5gnot'], ['-1ugnot'], ['1ugnot,2foo']])('rejects spend limit %j', (limit) => {
      expect(make([root], limit)).toThrow('spend limit')
    })

    it.each([now, now - 1, now + 90 * 86400 + 1])('rejects expiry %i', (exp) => {
      expect(make([root], '1ugnot', exp)).toThrow('expiry')
    })

    it('rejects a bad namespace', () => {
      expect(() => createSession(NS, agent.any, now + 60, ['vm/exec:gno.land/r/x'], '1ugnot', { namespace: 'x', nowSeconds: now })).toThrow('namespace')
    })
  })
})

describe('behalfScoped', () => {
  const ns = 'g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5'
  const root = 'vm/exec:gno.land/r/' + ns
  it('accepts only paths under the namespace', () => {
    expect(behalfScoped([root], ns)).toBe(true)
    expect(behalfScoped([root, root + '/agents/inference'], ns)).toBe(true)
    expect(behalfScoped([], ns)).toBe(false)
    expect(behalfScoped(['*'], ns)).toBe(false)
    expect(behalfScoped(['vm/exec'], ns)).toBe(false)
    expect(behalfScoped([root + 'x'], ns)).toBe(false)
    expect(behalfScoped([root + '/../other'], ns)).toBe(false)
    expect(behalfScoped([root, 'bank/send'], ns)).toBe(false)
  })
})
