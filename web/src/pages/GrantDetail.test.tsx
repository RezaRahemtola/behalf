import { fireEvent, render, screen, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest'
import App from '../App'
import type { AdenaApi } from '../lib/adena'
import type { Grant } from '../lib/api'
import keys from '../lib/testdata/pubkeys.json'

const key = (n: string) => keys.find((k) => k.name === n)!
const OWNER = key('test1').address
const AGENT = key('agent').address
const PAYEE = key('payee').address
const ESCROW = 'gno.land/r/' + OWNER + '/behalf/v0'
const SESSION_KEY = { type_url: '/tm.PubKeySecp256k1', value: 'CiEDk14zXkFDWgDhRMA5s6jNuW+hVvsD41dZz1RUNbOZEBA=' }

const config = {
  chainId: 'dev', rpcPublic: 'http://127.0.0.1:26657', gnoweb: '', escrow: ESCROW, agentsRealm: '', namespace: OWNER,
  gas: { RevokeGrant: { wanted: 9300000, fee: 9300 }, RevokeSession: { wanted: 1300000, fee: 1300 }, Withdraw: { wanted: 12000000, fee: 12000 }, DelegateGrant: { wanted: 36000000, fee: 36000 }, CreateSession: { wanted: 1800000, fee: 1800 } },
  agents: [],
}

const grant = (over: Partial<Grant> = {}): Grant => ({
  id: 3, owner: OWNER, agent: AGENT, keyType: 'session', approver: OWNER, parent: 0, root: 3,
  rules: `approve_above=2000000;budget=10000000;max=5000000;payees=${PAYEE};period=day;period_budget=6000000;sub_max=1000000`,
  spent: 1_900_000, periodSpent: 1_900_000, periodCount: 2, deposit: 10_000_000, paid: 1_600_000, held: 300_000, revoked: false,
  children: [], expires: 4102444800, ap2Mandate: '', ap2Verifier: '', ap2Live: '', free: 8_100_000, ...over,
})

const ok = (type: string, data: unknown = {}) => ({ code: 0, status: 'success', type, message: '', data })

beforeAll(() => {
  HTMLDialogElement.prototype.showModal ??= function (this: HTMLDialogElement) {
    this.setAttribute('open', '')
  }
  HTMLDialogElement.prototype.close ??= function (this: HTMLDialogElement) {
    this.removeAttribute('open')
  }
})

afterEach(() => {
  vi.unstubAllGlobals()
  delete window.adena
})

function setup(grants: Grant[], listFails = false) {
  let revoked = false
  let sessions = [{ address: AGENT, pubKey: SESSION_KEY, expiresAt: 4102444800, expired: false, spendLimit: '5000000ugnot', spendUsed: '1000000ugnot', allowPaths: ['vm/exec:gno.land/r/' + OWNER], bridgeManaged: false }]
  const routes: Record<string, () => unknown> = {
    '/api/config': () => config,
    '/api/grants/3': () => grant({ revoked }),
    '/api/holds?grant=3': () => ({ root: '3', holds: [] }),
    ['/api/sessions?account=' + OWNER]: () => ({ sessions }),
    '/api/grants/5': () => grant({ id: 5 }),
    ['/api/grants?owner=' + OWNER]: () => ({ grants: grants.map((g) => ({ id: String(g.id), root: String(g.root), parent: String(g.parent), depth: g.parent ? 1 : 0 })) }),
  }
  vi.stubGlobal(
    'fetch',
    vi.fn(async (u: string) => {
      if (listFails && u.startsWith('/api/grants?owner=')) return new Response('{"error":"chain unavailable"}', { status: 502 })
      const r = routes[u]
      return r ? new Response(JSON.stringify(r()), { status: 200 }) : new Response('{"error":"x"}', { status: 500 })
    }),
  )
  const DoContract = vi.fn(async () => {
    revoked = true
    sessions = []
    return ok('TRANSACTION_SUCCESS', { hash: 'aGFzaA==', height: '9', deliverTx: { ResponseBase: { Error: null, Data: '' } } })
  })
  window.adena = {
    AddEstablish: async () => ok('CONNECTION_SUCCESS'),
    AddNetwork: async () => ok('ADD_NETWORK_SUCCESS'),
    SwitchNetwork: async () => ok('SWITCH_NETWORK_SUCCESS'),
    GetAccount: async () => ok('GET_ACCOUNT', { address: OWNER, chainId: 'dev' }),
    DoContract,
    On: () => {},
  } as unknown as AdenaApi
  return DoContract
}

const at = (path: string) =>
  render(
    <MemoryRouter initialEntries={[path]}>
      <App />
    </MemoryRouter>,
  )

describe('GrantDetail', () => {
  it('revokes the grant and the agent session key in one tx', async () => {
    const doContract = setup([grant()])
    at('/grants/3')
    expect(await screen.findByText('Live')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /^Revoke.*Stop the agent/ }))
    const dialog = screen.getByRole('dialog', { name: 'Revoke grant #3?' })
    expect(within(dialog).getByText(/0.3 GNOT already held/)).toBeInTheDocument()
    const box = within(dialog).getByRole('checkbox', { name: /Also revoke the agent’s session key/ })
    await vi.waitFor(() => expect(box).toBeChecked())
    expect(within(dialog).getByRole('button', { name: 'Cancel' })).toHaveFocus()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Revoke grant' }))
    expect(await within(dialog).findByText('Revoked, confirmed on chain.')).toBeInTheDocument()
    const [tx] = doContract.mock.calls[0] as unknown as [Record<string, unknown>]
    expect(tx.messages).toEqual([
      { type: '/vm.m_call', value: { caller: OWNER, send: '', pkg_path: ESCROW, func: 'RevokeGrant', args: ['3'] } },
      { type: '/auth.m_revoke_session', value: { creator: OWNER, session_key: SESSION_KEY } },
    ])
    expect(tx.gasFee).toBe(10600)
    expect(tx.networkInfo).toEqual({ chainId: 'dev', rpcUrl: 'http://127.0.0.1:26657' })
  })

  it('leaves the session key alone by default when another grant uses it', async () => {
    const doContract = setup([grant(), grant({ id: 5, root: 5 })])
    at('/grants/3')
    expect(await screen.findByText('Live')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /^Revoke.*Stop the agent/ }))
    const dialog = screen.getByRole('dialog', { name: 'Revoke grant #3?' })
    expect(await within(dialog).findByText(/also acts for your grant #5/)).toBeInTheDocument()
    expect(within(dialog).getByRole('checkbox', { name: /Also revoke/ })).not.toBeChecked()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Revoke grant' }))
    expect(await within(dialog).findByText('Revoked, confirmed on chain.')).toBeInTheDocument()
    const [tx] = doContract.mock.calls[0] as unknown as [{ messages: unknown[] }]
    expect(tx.messages).toEqual([{ type: '/vm.m_call', value: { caller: OWNER, send: '', pkg_path: ESCROW, func: 'RevokeGrant', args: ['3'] } }])
  })

  it('asks for an explicit choice when the shared-key check fails', async () => {
    const doContract = setup([grant()], true)
    at('/grants/3')
    expect(await screen.findByText('Live')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /^Revoke.*Stop the agent/ }))
    const dialog = screen.getByRole('dialog', { name: 'Revoke grant #3?' })
    expect(await within(dialog).findByText('Couldn’t check whether this key also serves your other grants.')).toBeInTheDocument()
    expect(within(dialog).queryByRole('checkbox')).toBeNull()
    const sign = within(dialog).getByRole('button', { name: 'Revoke grant' })
    expect(sign).toBeDisabled()
    fireEvent.click(within(dialog).getByRole('radio', { name: 'Keep the key' }))
    expect(sign).toBeEnabled()
    fireEvent.click(within(dialog).getByRole('radio', { name: 'Revoke the key too' }))
    fireEvent.click(sign)
    expect(await within(dialog).findByText('Revoked, confirmed on chain.')).toBeInTheDocument()
    const [tx] = doContract.mock.calls[0] as unknown as [{ messages: Array<{ type: string }> }]
    expect(tx.messages.map((m) => m.type)).toEqual(['/vm.m_call', '/auth.m_revoke_session'])
  })

  it('caps a withdrawal at the free funds and explains held funds', async () => {
    const doContract = setup([grant()])
    at('/grants/3')
    await screen.findByText('Live')
    fireEvent.click(screen.getByRole('button', { name: /^Withdraw/ }))
    const dialog = screen.getByRole('dialog', { name: 'Withdraw funds' })
    expect(within(dialog).getByText(/returns to free funds only after/)).toBeInTheDocument()
    fireEvent.change(within(dialog).getByLabelText('Amount'), { target: { value: '9' } })
    expect(within(dialog).getByText('At most 8.1 GNOT is free.')).toBeInTheDocument()
    expect(within(dialog).getByRole('button', { name: 'Withdraw in Adena' })).toBeDisabled()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Max' }))
    expect(within(dialog).getByLabelText('Amount')).toHaveValue('8.1')
    expect(doContract).not.toHaveBeenCalled()
  })
})

describe('Sub-grant dialog', () => {
  it('delegates to a session key and creates the key in the same tx', async () => {
    const doContract = setup([grant()])
    at('/grants/3')
    await screen.findByText('Live')
    fireEvent.click(screen.getByRole('button', { name: /^Create a sub-grant/ }))
    const dialog = screen.getByRole('dialog', { name: 'Create a sub-grant' })
    fireEvent.click(within(dialog).getByRole('radio', { name: /Agent with a session key/ }))
    fireEvent.change(within(dialog).getByLabelText('Sub-agent public key'), { target: { value: key('child').gpub } })
    fireEvent.change(within(dialog).getByLabelText('Budget'), { target: { value: '0.5' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create in Adena' }))
    await vi.waitFor(() => expect(doContract).toHaveBeenCalled())
    const [tx] = doContract.mock.calls[0] as unknown as [{ messages: Array<{ type: string; value: Record<string, unknown> }> }]
    expect(tx.messages.map((m) => m.type)).toEqual(['/vm.m_call', '/auth.m_create_session'])
    expect(tx.messages[0]!.value).toMatchObject({ func: 'DelegateGrant', args: ['3', key('child').address, 'session', `budget=500000;max=5000000;payees=${PAYEE};period=day`] })
    expect(tx.messages[1]!.value).toMatchObject({ creator: OWNER, spend_limit: expect.stringMatching(/^[1-9]\d*ugnot$/) })
  })
})

describe('Grants', () => {
  it('lists root grants with bars, money and status', async () => {
    setup([grant(), grant({ id: 4, parent: 3, root: 3 })])
    at('/grants')
    expect(await screen.findByRole('link', { name: 'Grant #3' })).toBeInTheDocument()
    expect(screen.getByText('Active')).toBeInTheDocument()
    expect(screen.getByText('1 sub-grant')).toBeInTheDocument()
    expect(screen.getByLabelText('Budget spent: 1.9 of 10 GNOT')).toBeInTheDocument()
    expect(screen.getByLabelText('This day: 1.9 of 6 GNOT')).toBeInTheDocument()
  })

  it('shows the empty state', async () => {
    setup([])
    at('/grants')
    expect(await screen.findByText('No grants yet')).toBeInTheDocument()
  })

  it('finishes a bridge agent’s setup with the bridge’s terms read-only and says live only once bound', async () => {
    localStorage.setItem('behalf.pendingSession.3', JSON.stringify({ key: SESSION_KEY, address: AGENT, expires: Math.floor(Date.now() / 1000) + 43200, limit: '14064000', bridgeAgent: 'app-agent' }))
    let live = false
    let commits = 0
    const json = (v: unknown, status = 200) => new Response(JSON.stringify(v), { status })
    vi.stubGlobal(
      'fetch',
      vi.fn(async (u: string, init?: RequestInit) => {
        if (init?.method === 'POST' && u === '/api/sessions/commit') {
          return ++commits === 1
            ? json({ error: 'no prepared key for this address', code: 'no_pending' }, 404)
            : json({ name: 'app-agent', label: 'Behalf demo agent', bound: true, address: AGENT, master: OWNER })
        }
        if (u === '/api/config') return json({ ...config, gas: { CreateSession: { wanted: 1800000, fee: 1800 } } })
        if (u === '/api/grants/3') return json(grant())
        if (u === '/api/holds?grant=3') return json({ root: '3', holds: [] })
        if (u === '/api/sessions?account=' + OWNER) {
          return json({ sessions: live ? [{ address: AGENT, pubKey: SESSION_KEY, expiresAt: 4102444000, expired: false, spendLimit: '14064000ugnot', spendUsed: '0ugnot', allowPaths: [], bridgeManaged: true }] : [] })
        }
        return json({ error: 'x' }, 500)
      }),
    )
    const DoContract = vi.fn(async () => {
      live = true
      return ok('TRANSACTION_SUCCESS', { hash: 'aGFzaA==', height: '9', deliverTx: { ResponseBase: { Error: null, Data: '' } } })
    })
    window.adena = {
      AddEstablish: async () => ok('CONNECTION_SUCCESS'),
      GetAccount: async () => ok('GET_ACCOUNT', { address: OWNER, chainId: 'dev' }),
      DoContract,
      On: () => {},
    } as unknown as AdenaApi
    at('/grants/3')
    const card = (await screen.findByRole('heading', { name: 'Finish setup' })).closest('div')!
    expect(within(card).queryByLabelText('Key spend allowance')).toBeNull()
    expect(within(card).getByText('14.064 GNOT')).toBeInTheDocument()
    fireEvent.click(within(card).getByRole('button', { name: 'Create session key in Adena' }))
    expect(await within(card).findByText('The bridge no longer holds this key — get a fresh one.')).toBeInTheDocument()
    expect(within(card).queryByText('The bridge agent is live with its key.')).toBeNull()
    fireEvent.click(within(card).getByRole('button', { name: 'Try again' }))
    await vi.waitFor(() => expect(commits).toBe(2))
    expect(DoContract).toHaveBeenCalledTimes(1)
    localStorage.clear()
  })

  it('says a bridge agent’s grant can’t act again once its key is gone', async () => {
    setup([grant()])
    const routes = vi.mocked(fetch).getMockImplementation()!
    vi.mocked(fetch).mockImplementation(async (u, init) => {
      if (u === '/api/config') return new Response(JSON.stringify({ ...config, bridgeAgents: [{ name: 'app-agent', label: 'Behalf demo agent', bound: true, address: AGENT, master: OWNER }] }), { status: 200 })
      if (u === '/api/sessions?account=' + OWNER) return new Response(JSON.stringify({ sessions: [] }), { status: 200 })
      return routes(u, init)
    })
    at('/grants/3')
    expect(await screen.findByText('The bridge agent’s key for this grant is gone.')).toBeInTheDocument()
    expect(screen.queryByRole('heading', { name: 'Finish setup' })).toBeNull()
  })
})
