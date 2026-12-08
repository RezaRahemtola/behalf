// @vitest-environment node
import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { isAddress } from './address'
import { createSession, mCall, revokeSession, signerOf, type Msg } from './msgs'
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
    createSession: createSession(NS, agent.any, 1767225600, ['vm/exec:gno.land/r/' + NS], '40000000ugnot'),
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
    expect(() => createSession(NS, agent.any, 1, [], '1ugnot')).toThrow()
    expect(() => createSession(NS, agent.any, 1, Array(9).fill('*'), '1ugnot')).toThrow()
  })
})
