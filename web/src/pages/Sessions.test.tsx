import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import App from '../App'
import type { AdenaApi } from '../lib/adena'
import keys from '../lib/testdata/pubkeys.json'

const key = (n: string) => keys.find((k) => k.name === n)!
const OWNER = key('test1').address
const AGENT = key('agent').address
const NS = 'vm/exec:gno.land/r/' + OWNER
const PK = { type_url: '/tm.PubKeySecp256k1', value: 'CiEDk14zXkFDWgDhRMA5s6jNuW+hVvsD41dZz1RUNbOZEBA=' }

const config = {
  chainId: 'dev', rpcPublic: 'http://127.0.0.1:26657', gnoweb: '', escrow: 'gno.land/r/' + OWNER + '/behalf/v0', agentsRealm: '', namespace: OWNER,
  gas: { RevokeSession: { wanted: 1300000, fee: 1300 } },
  bridgeAgents: [{ name: 'app-agent', label: 'Behalf demo agent', bound: true, address: AGENT, master: OWNER, expiresAt: 4102444800 }],
}

const ok = (type: string, data: unknown = {}) => ({ code: 0, status: 'success', type, message: '', data })

function filler(i: number, expired: boolean, expiresAt: number) {
  return { address: 'g1filler' + i, pubKey: null, expiresAt, expired, spendLimit: '1000000ugnot', spendUsed: '0ugnot', allowPaths: [NS], bridgeManaged: false }
}

afterEach(() => {
  vi.unstubAllGlobals()
  delete window.adena
})

describe('Sessions', () => {
  it('lists expired keys first, warns near 16 and revokes one key with its on-chain pubkey', async () => {
    let gone = false
    const live = { address: AGENT, pubKey: PK, expiresAt: 4102444800, expired: false, spendLimit: '14000000ugnot', spendUsed: '12000000ugnot', allowPaths: [NS], bridgeManaged: true }
    const sessions = () => [
      ...(gone ? [] : [live]),
      ...Array.from({ length: 12 }, (_, i) => filler(i, false, 4000000000 + i)),
      filler(90, true, 1700000000),
      filler(91, true, 1600000000),
    ]
    vi.stubGlobal(
      'fetch',
      vi.fn(async (u: string) => {
        const json = (v: unknown, status = 200) => new Response(JSON.stringify(v), { status })
        if (u === '/api/config') return json(config)
        if (u === '/api/sessions?account=' + OWNER) return json({ account: OWNER, sessions: sessions() })
        if (u === '/api/grants?owner=' + OWNER) return json({ grants: [{ id: '7', root: '7', parent: '0', depth: 0 }] })
        if (u === '/api/grants/7') return json({ id: 7, owner: OWNER, agent: AGENT, revoked: false, expires: 0 })
        return json({ error: 'x' }, 500)
      }),
    )
    const DoContract = vi.fn(async () => {
      gone = true
      return ok('TRANSACTION_SUCCESS', { hash: 'aGFzaA==', height: '9', deliverTx: { ResponseBase: { Error: null, Data: '' } } })
    })
    window.adena = {
      AddEstablish: async () => ok('CONNECTION_SUCCESS'),
      GetAccount: async () => ok('GET_ACCOUNT', { address: OWNER }),
      DoContract,
      On: () => {},
    } as unknown as AdenaApi
    render(
      <MemoryRouter initialEntries={['/sessions']}>
        <App />
      </MemoryRouter>,
    )
    expect(await screen.findByText('15 of 16 session keys used')).toBeInTheDocument()
    const items = screen.getAllByRole('listitem')
    expect(items[0]).toHaveTextContent('g1filler91')
    expect(items[1]).toHaveTextContent('g1filler90')
    const mine = items.find((li) => li.textContent?.includes('Behalf demo agent'))!
    expect(await within(mine).findByText(/^Grants/)).toHaveTextContent('Grants #7')
    expect(within(mine).getByRole('alert')).toHaveTextContent('Over 80% used')
    fireEvent.click(within(mine).getByRole('button', { name: 'Revoke key' }))
    expect(within(mine).getByText(/Stops grant #7\. Behalf demo agent becomes available\./)).toBeInTheDocument()
    fireEvent.click(within(mine).getByRole('button', { name: 'Revoke in Adena' }))
    await waitFor(() => expect(screen.queryByText('Behalf demo agent')).toBeNull())
    expect(screen.getByText('14 of 16 used · Behalf realms only')).toBeInTheDocument()
    expect(within(items[0]!).getByText('Behalf realms only')).toBeInTheDocument()
    const [tx] = DoContract.mock.calls[0] as unknown as [{ messages: unknown[] }]
    expect(tx.messages).toEqual([{ type: '/auth.m_revoke_session', value: { creator: OWNER, session_key: PK } }])
  })

  it('flags keys whose allow paths reach beyond the Behalf namespace', async () => {
    const wide = [
      { ...filler(1, false, 4000000000), allowPaths: [NS, 'vm/exec:gno.land/r/someone/else'] },
      { ...filler(2, false, 4000000001), allowPaths: [] },
      filler(3, false, 4000000002),
    ]
    vi.stubGlobal(
      'fetch',
      vi.fn(async (u: string) => {
        const json = (v: unknown, status = 200) => new Response(JSON.stringify(v), { status })
        if (u === '/api/config') return json(config)
        if (u === '/api/sessions?account=' + OWNER) return json({ account: OWNER, sessions: wide })
        return json({ error: 'x' }, 500)
      }),
    )
    window.adena = { AddEstablish: async () => ok('CONNECTION_SUCCESS'), GetAccount: async () => ok('GET_ACCOUNT', { address: OWNER }), On: () => {} } as unknown as AdenaApi
    render(
      <MemoryRouter initialEntries={['/sessions']}>
        <App />
      </MemoryRouter>,
    )
    expect(await screen.findByText('3 of 16 used · 2 with wider scope')).toBeInTheDocument()
    const [a, b, c] = screen.getAllByRole('listitem')
    expect(within(a!).getByText('Wider scope')).toBeInTheDocument()
    expect(within(a!).getByText(NS + ', vm/exec:gno.land/r/someone/else')).toBeInTheDocument()
    expect(within(b!).getByText('any message')).toBeInTheDocument()
    expect(within(c!).queryByText('Wider scope')).toBeNull()
    expect(within(c!).getByText('Behalf realms only')).toBeInTheDocument()
  })
})
