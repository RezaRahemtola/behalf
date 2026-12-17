import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import App from '../App'
import type { AdenaApi } from '../lib/adena'
import { dateInput, dayEnd } from '../lib/grantForm'
import keys from '../lib/testdata/pubkeys.json'

const key = (n: string) => keys.find((k) => k.name === n)!
const OWNER = key('test1').address
const AGENT = key('agent')
const PAYEE = key('payee').address
const ESCROW = 'gno.land/r/' + OWNER + '/behalf/v0'
const INFER = 'gno.land/r/' + OWNER + '/agents/inference/v0'

const config = {
  chainId: 'dev', rpcPublic: 'http://127.0.0.1:26657', gnoweb: '', escrow: ESCROW, agentsRealm: '', namespace: OWNER,
  gas: { OpenGrant: { wanted: 28600000, fee: 28600 }, CreateSession: { wanted: 1800000, fee: 1800 } },
  agents: [{ name: 'inference', realm: INFER, paid: true }],
}

const ok = (type: string, data: unknown = {}) => ({ code: 0, status: 'success', type, message: '', data })
const b64 = (s: string) => btoa(s)

interface Chain {
  stored: string
  listed: boolean
  session: boolean
}

function stub(chain: Chain) {
  const routes: Record<string, () => unknown> = {
    '/api/config': () => config,
    '/api/grants/7': () => ({ id: 7, owner: OWNER, agent: AGENT.address, keyType: 'session', deposit: 12000000, rules: chain.stored }),
    ['/api/sessions?account=' + OWNER]: () => ({ sessions: chain.session ? [{ address: AGENT.address, expired: false }] : [] }),
    ['/api/grants?owner=' + OWNER]: () => ({ grants: chain.listed ? [{ id: '7', root: '7', parent: '0', depth: 0 }] : [] }),
  }
  vi.stubGlobal(
    'fetch',
    vi.fn(async (u: string) => {
      const r = routes[u]
      return r ? new Response(JSON.stringify(r()), { status: 200 }) : new Response('{"error":"x"}', { status: 500 })
    }),
  )
}

const canonicalShown = () => within(screen.getByText('Raw rules').closest('details')!).getByText(/^approve_above=/).textContent!

// onSign runs as the tx lands (e.g. the session appears on chain).
function adena(over: Partial<AdenaApi> = {}, onSign?: () => void) {
  const DoContract = vi.fn(async () => {
    onSign?.()
    return ok('TRANSACTION_SUCCESS', { hash: 'aGFzaA==', height: '9', deliverTx: { ResponseBase: { Error: null, Data: b64('(7 uint64)\n\n') } } })
  })
  window.adena = {
    AddEstablish: async () => ok('CONNECTION_SUCCESS'),
    AddNetwork: async () => ok('ADD_NETWORK_SUCCESS'),
    SwitchNetwork: async () => ok('SWITCH_NETWORK_SUCCESS'),
    GetAccount: async () => ok('GET_ACCOUNT', { address: OWNER, chainId: 'mainnet' }),
    DoContract,
    On: () => {},
    ...over,
  } as unknown as AdenaApi
  return DoContract
}

afterEach(() => {
  vi.unstubAllGlobals()
  delete window.adena
  localStorage.clear()
})

async function fillToReview() {
  render(
    <MemoryRouter initialEntries={['/grants/new']}>
      <App />
    </MemoryRouter>,
  )
  fireEvent.change(await screen.findByLabelText('Agent public key'), { target: { value: AGENT.gpub } })
  expect(await screen.findByTitle(AGENT.address)).toBeInTheDocument()
  fireEvent.click(screen.getByRole('button', { name: 'Next' }))

  fireEvent.change(screen.getByLabelText('Spend up to'), { target: { value: '12' } })
  expect(screen.getByLabelText('Deposit')).toHaveValue('12')
  fireEvent.change(screen.getByLabelText('Per payment'), { target: { value: '1' } })
  expect(screen.getByLabelText('Approval threshold')).toHaveValue('0.5')
  fireEvent.change(screen.getByLabelText('Approval threshold'), { target: { value: '2' } })
  fireEvent.click(screen.getByRole('button', { name: 'Review' }))
  expect(screen.getByText('Add at least one payee.')).toBeInTheDocument()
  expect(screen.getByText('Approval threshold must be below max per payment.')).toBeInTheDocument()

  fireEvent.change(screen.getByLabelText('Per payment'), { target: { value: '5' } })
  fireEvent.click(screen.getByRole('button', { name: /\+ inference/ }))
  fireEvent.change(screen.getByPlaceholderText('g1… or gno.land/r/…'), { target: { value: PAYEE } })
  fireEvent.click(screen.getByRole('button', { name: 'Add' }))
  const summary = screen.getByText(/^6 GNOT\/day/)
  expect(summary).toHaveTextContent('6 GNOT/day, 12 GNOT total, max 5 GNOT per payment. Only to inference or g1nqzz0j…df0y. Above 2 GNOT, asks you.')
  fireEvent.click(screen.getByRole('button', { name: 'Review' }))
  return screen.findByRole('button', { name: 'Sign in Adena' })
}

// bridgeWorld serves a free bridge agent whose prepares draw AGENT's key
// (then, when keys is given, those addresses in turn).
function bridgeWorld(chain: Chain, agent: Record<string, unknown> = {}) {
  const posts: Array<{ path: string; body: Record<string, unknown> }> = []
  const any = { type_url: '/tm.PubKeySecp256k1', value: btoa(String.fromCharCode(0x0a, 0x21, ...Uint8Array.from(atob(AGENT.pubkey), (c) => c.charCodeAt(0)))) }
  vi.stubGlobal(
    'fetch',
    vi.fn(async (u: string, init?: RequestInit) => {
      const json = (v: unknown, status = 200) => new Response(JSON.stringify(v), { status })
      if (init?.method === 'POST') {
        const body = JSON.parse(String(init.body)) as Record<string, unknown>
        posts.push({ path: u, body })
        if (u === '/api/sessions/prepare') {
          return json({ agent: 'app-agent', master: OWNER, address: AGENT.address, pubkey: AGENT.gpub, any, allowPaths: ['vm/exec:gno.land/r/' + OWNER], spendLimit: '14064000ugnot', expiresAt: body.expiresAt })
        }
        if (u === '/api/sessions/commit') return json({ name: 'app-agent', label: 'Behalf demo agent', bound: true, address: AGENT.address, master: OWNER })
      }
      if (u === '/api/config') return json({ ...config, bridgeAgents: [{ name: 'app-agent', label: 'Behalf demo agent', bound: false, maxTtlSeconds: 86400, ...agent }] })
      if (u === '/api/grants/7') return json({ id: 7, owner: OWNER, agent: AGENT.address, keyType: 'session', deposit: 12000000, rules: chain.stored })
      if (u === '/api/sessions?account=' + OWNER) return json({ sessions: chain.session ? [{ address: AGENT.address, expired: false }] : [] })
      if (u === '/api/grants?owner=' + OWNER) return json({ grants: chain.listed ? [{ id: '7', root: '7', parent: '0', depth: 0 }] : [] })
      return json({ error: 'x' }, 500)
    }),
  )
  return { posts, any }
}

async function bridgeToReview() {
  render(
    <MemoryRouter initialEntries={['/grants/new']}>
      <App />
    </MemoryRouter>,
  )
  fireEvent.click(await screen.findByRole('radio', { name: /^Hosted agent/ }))
  expect(screen.getByRole('radio', { name: /Behalf demo agent/ })).toBeChecked()
  fireEvent.click(screen.getByRole('button', { name: 'Next' }))
  expect(screen.getByText(/In 24 h, when the hosted agent’s key expires/)).toBeInTheDocument()
  expect(screen.queryByLabelText('Ends on')).toBeNull()
  fireEvent.change(screen.getByLabelText('Spend up to'), { target: { value: '12' } })
  fireEvent.click(screen.getByRole('button', { name: /\+ inference/ }))
  fireEvent.click(screen.getByRole('button', { name: 'Review' }))
  return screen.findByRole('button', { name: 'Sign in Adena' })
}

describe('GrantNew', () => {
  it('signs OpenGrant and the session in one DoContract and shows the stored rules', async () => {
    const chain = { stored: '', listed: true, session: false }
    stub(chain)
    const doContract = adena({}, () => (chain.session = true))
    const sign = await fillToReview()
    const canonical = canonicalShown()
    chain.stored = canonical
    expect(screen.getByText('12.0304 GNOT')).toBeInTheDocument()
    fireEvent.click(sign)
    expect(await screen.findByText(/^Grant #7 is open/)).toBeInTheDocument()
    expect(await screen.findByText('Rules match')).toBeInTheDocument()
    expect(await screen.findByText('Listed in your grants.', undefined, { timeout: 3000 })).toBeInTheDocument()

    expect(doContract).toHaveBeenCalledTimes(1)
    const [tx, opts] = doContract.mock.calls[0] as unknown as [Record<string, unknown>, unknown]
    expect(opts).toEqual({ isVisibleResult: false })
    expect(tx.networkInfo).toEqual({ chainId: 'dev', rpcUrl: 'http://127.0.0.1:26657' })
    expect(tx.gasWanted).toBe(28600000 + 1800000)
    expect(tx.gasFee).toBe(28600 + 1800)
    const expires = /expires=(\d+)/.exec(canonical)![1]!
    expect(canonical).toBe(`approve_above=2000000;budget=12000000;expires=${expires};max=5000000;payees=${INFER},${PAYEE};period=day;period_budget=6000000`)
    const pk33 = Uint8Array.from(atob(AGENT.pubkey), (c) => c.charCodeAt(0))
    expect(tx.messages).toEqual([
      {
        type: '/vm.m_call',
        value: {
          caller: OWNER, send: '12000000ugnot', pkg_path: ESCROW, func: 'OpenGrant',
          args: [AGENT.address, 'session', canonical.replace(`expires=${expires};`, ''), OWNER, expires],
        },
      },
      {
        type: '/auth.m_create_session',
        value: {
          creator: OWNER,
          session_key: { type_url: '/tm.PubKeySecp256k1', value: btoa(String.fromCharCode(0x0a, 0x21, ...pk33)) },
          expires_at: expires, allow_paths: ['vm/exec:gno.land/r/' + OWNER], spend_limit: '5000000ugnot',
        },
      },
    ])
  })

  it('blocks a wrong Adena account before DoContract', async () => {
    stub({ stored: '', listed: false, session: false })
    let calls = 0
    const doContract = adena({
      GetAccount: async () => ok('GET_ACCOUNT', { address: calls++ < 1 ? OWNER : AGENT.address, chainId: 'dev' }) as never,
    })
    fireEvent.click(await fillToReview())
    expect(await screen.findByText(/^Switch Adena to g1/)).toBeInTheDocument()
    expect(doContract).not.toHaveBeenCalled()
  })

  it('shows a realm panic in plain words, then falls back to two steps and finishes setup', async () => {
    const chain = { stored: '', listed: false, session: false }
    stub(chain)
    const doContract = adena()
    doContract.mockResolvedValueOnce({ code: 4000, status: 'failure', type: 'TRANSACTION_FAILED', message: '', data: { log: 'behalf: deposit below budget' } } as never)
    doContract.mockResolvedValueOnce({ code: 4000, status: 'failure', type: 'UNSUPPORTED_TYPE', message: 'unsupported', data: {} } as never)
    const sign = await fillToReview()
    chain.stored = canonicalShown()
    fireEvent.click(sign)
    expect(await screen.findByText('The deposit must cover the whole budget.')).toBeInTheDocument()
    fireEvent.click(sign)
    fireEvent.click(await screen.findByRole('button', { name: 'Continue in two steps' }, { timeout: 6000 }))
    expect(screen.getByText('0.0286 GNOT')).toBeInTheDocument()

    doContract.mockImplementationOnce(async () => {
      chain.listed = true
      return ok('TRANSACTION_SUCCESS', { hash: 'aGFzaA==', height: '9', deliverTx: { ResponseBase: { Error: null, Data: b64('(7 uint64)\n\n') } } }) as never
    })
    fireEvent.click(screen.getByRole('button', { name: 'Sign in Adena' }))
    expect(await screen.findByText(/^Grant #7 is open/)).toBeInTheDocument()
    const opened = (doContract.mock.calls[2] as unknown as [{ messages: Array<{ type: string; value: { func?: string } }> }])[0].messages
    expect(opened.map((m) => m.type + ':' + (m.value.func ?? ''))).toEqual(['/vm.m_call:OpenGrant'])
    const pending = JSON.parse(localStorage.getItem('behalf.pendingSession.7')!)
    expect(pending).toMatchObject({ address: AGENT.address, limit: '5000000', key: { type_url: '/tm.PubKeySecp256k1' } })

    doContract.mockImplementationOnce(async () => {
      chain.session = true
      return ok('TRANSACTION_SUCCESS', { hash: 'aGFzaA==', height: '10', deliverTx: { ResponseBase: { Error: null, Data: '' } } }) as never
    })
    fireEvent.click(screen.getByRole('button', { name: 'Create session key in Adena' }))
    expect(await screen.findByText(/^Session key active/)).toBeInTheDocument()
    const [tx] = doContract.mock.calls[3] as unknown as [{ messages: unknown[]; gasFee: number }]
    expect(tx.gasFee).toBe(1800)
    expect(tx.messages).toEqual([
      {
        type: '/auth.m_create_session',
        value: {
          creator: OWNER, session_key: pending.key, expires_at: String(pending.expires),
          allow_paths: ['vm/exec:gno.land/r/' + OWNER], spend_limit: '5000000ugnot',
        },
      },
    ])
    expect(localStorage.getItem('behalf.pendingSession.7')).toBeNull()
  }, 15000)

  it('pins the owner: an account switch resets to the first step and blocks going on', async () => {
    stub({ stored: '', listed: false, session: false })
    let change: (v: unknown) => void = () => {}
    adena({ On: ((ev: string, cb: (v: unknown) => void) => ev === 'changedAccount' && (change = cb)) as never })
    await fillToReview()
    act(() => change(AGENT.address))
    expect(await screen.findByText(`Adena switched to g12573mg…3ptn`)).toBeInTheDocument()
    expect(screen.getByLabelText('Agent public key')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Next' })).toBeDisabled()
    act(() => change(OWNER))
    expect(screen.queryByText(/Adena switched/)).toBeNull()
    expect(screen.getByRole('button', { name: 'Next' })).toBeEnabled()
  })

  it('shows a sent but unverified grant as confirming, never offers a second signature, and links it once found', async () => {
    const chain = { stored: 'x', listed: false, session: false }
    stub(chain)
    const doContract = adena()
    doContract.mockImplementationOnce(async () => {
      setTimeout(() => (chain.listed = true), 500)
      return ok('TRANSACTION_SUCCESS', { hash: '', height: '9', deliverTx: { ResponseBase: { Error: null, Data: '' } } }) as never
    })
    fireEvent.click(await fillToReview())
    expect(await screen.findByText('Sent, confirming…')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Sign in Adena' })).toBeNull()
    expect(await screen.findByText(/^Grant #7 is open/, undefined, { timeout: 4000 })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'View grant' })).toHaveAttribute('href', '/grants/7')
    expect(doContract).toHaveBeenCalledTimes(1)
  }, 10000)

  it('gives a bridge agent a fresh key in the OpenGrant tx, then binds it', async () => {
    const chain = { stored: '', listed: true, session: false }
    const { posts, any } = bridgeWorld(chain)
    const doContract = adena({}, () => (chain.session = true))
    const before = Math.floor(Date.now() / 1000)
    const sign = await bridgeToReview()
    expect(posts).toEqual([{ path: '/api/sessions/prepare', body: { agent: 'app-agent', master: OWNER, expiresAt: expect.any(Number) } }])
    const exp = posts[0]!.body.expiresAt as number
    expect(exp).toBeGreaterThanOrEqual(before + 86400 - 600)
    expect(exp).toBeLessThanOrEqual(Math.floor(Date.now() / 1000) + 86400 - 600)
    expect(screen.getByText(/Payments come from the deposit\. Revoke any time under Keys\./)).toBeInTheDocument()
    chain.stored = canonicalShown()
    fireEvent.click(sign)
    expect(await screen.findByText('Behalf demo agent is ready.', undefined, { timeout: 4000 })).toBeInTheDocument()
    const [tx] = doContract.mock.calls[0] as unknown as [{ messages: Array<{ type: string; value: Record<string, unknown> }> }]
    expect(tx.messages.map((m) => m.type)).toEqual(['/vm.m_call', '/auth.m_create_session'])
    expect(tx.messages[0]!.value.args).toEqual([AGENT.address, 'session', expect.any(String), OWNER, String(exp)])
    expect(tx.messages[1]!.value).toEqual({
      creator: OWNER, session_key: any, expires_at: String(exp),
      allow_paths: ['vm/exec:gno.land/r/' + OWNER], spend_limit: '14064000ugnot',
    })
    expect(posts[1]).toEqual({ path: '/api/sessions/commit', body: { agent: 'app-agent', address: AGENT.address } })
  }, 10000)

  it('lets a demo owner pick the end of a longer bridge key', async () => {
    const chain = { stored: '', listed: true, session: false }
    const { posts } = bridgeWorld(chain, { ownerMaxTtlSeconds: 14 * 86400, owners: [OWNER] })
    adena({}, () => (chain.session = true))
    render(
      <MemoryRouter initialEntries={['/grants/new']}>
        <App />
      </MemoryRouter>,
    )
    fireEvent.click(await screen.findByRole('radio', { name: /^Hosted agent/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Next' }))
    expect(screen.queryByText(/when the hosted agent’s key expires/)).toBeNull()
    const end = new Date()
    end.setDate(end.getDate() + 10)
    const day = dateInput(end)
    fireEvent.change(screen.getByLabelText('Ends on'), { target: { value: day } })
    fireEvent.change(screen.getByLabelText('Spend up to'), { target: { value: '12' } })
    fireEvent.click(screen.getByRole('button', { name: /\+ inference/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Review' }))
    await screen.findByRole('button', { name: 'Sign in Adena' })
    expect(posts).toEqual([{ path: '/api/sessions/prepare', body: { agent: 'app-agent', master: OWNER, expiresAt: dayEnd(day) } }])
  })

  it('draws a fresh key when the waiting one is over 10 minutes old', async () => {
    const chain = { stored: '', listed: true, session: false }
    const { posts } = bridgeWorld(chain)
    const doContract = adena()
    const sign = await bridgeToReview()
    const real = Date.now()
    const clock = vi.spyOn(Date, 'now').mockReturnValue(real + 11 * 60_000)
    fireEvent.click(sign)
    expect(await screen.findByText('New agent key')).toBeInTheDocument()
    clock.mockRestore()
    const prepares = posts.filter((p) => p.path === '/api/sessions/prepare')
    expect(prepares).toHaveLength(2)
    expect(prepares[0]!.body).not.toHaveProperty('replaces')
    expect(prepares[1]!.body).toMatchObject({ replaces: AGENT.address })
    expect(doContract).not.toHaveBeenCalled()
  })

  it('never splits a bridge agent’s grant from its key', async () => {
    const chain = { stored: '', listed: false, session: false }
    bridgeWorld(chain)
    const doContract = adena()
    doContract.mockResolvedValueOnce({ code: 4000, status: 'failure', type: 'UNSUPPORTED_TYPE', message: 'unsupported', data: {} } as never)
    fireEvent.click(await bridgeToReview())
    expect(await screen.findByText('Adena can’t sign grant + key in one tx', undefined, { timeout: 6000 })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Continue in two steps' })).toBeNull()
    expect(doContract).toHaveBeenCalledTimes(1)
  }, 10000)

  it('says when the bridge agent works for someone else', async () => {
    const other = key('approver').address
    vi.stubGlobal(
      'fetch',
      vi.fn(async (u: string, init?: RequestInit) => {
        const json = (v: unknown, status = 200) => new Response(JSON.stringify(v), { status })
        if (init?.method === 'POST') return json({ error: 'bound to ' + other + '; its owner must revoke first', code: 'bound', master: other }, 409)
        if (u === '/api/config') return json({ ...config, bridgeAgents: [{ name: 'app-agent', label: 'Behalf demo agent', bound: true, master: other, address: AGENT.address, expiresAt: 4102444800 }] })
        return json({ error: 'x' }, 500)
      }),
    )
    const doContract = adena()
    render(
      <MemoryRouter initialEntries={['/grants/new']}>
        <App />
      </MemoryRouter>,
    )
    fireEvent.click(await screen.findByRole('radio', { name: /^Hosted agent/ }))
    expect(screen.getByText(/In use by g1ge87r9…plf8 until/)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Next' }))
    fireEvent.click(screen.getByRole('button', { name: /\+ inference/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Review' }))
    expect(await screen.findByText(/In use by g1ge87r9…plf8\. Pick another agent\./)).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Sign in Adena' })).toBeNull()
    expect(doContract).not.toHaveBeenCalled()
  })

  it('says in the summary which limit is off before the fields are flagged', async () => {
    stub({ stored: '', listed: true, session: false })
    adena()
    render(
      <MemoryRouter initialEntries={['/grants/new']}>
        <App />
      </MemoryRouter>,
    )
    fireEvent.change(await screen.findByLabelText('Agent public key'), { target: { value: AGENT.gpub } })
    fireEvent.click(screen.getByRole('button', { name: 'Next' }))
    fireEvent.click(screen.getByRole('button', { name: /\+ inference/ }))
    fireEvent.change(screen.getByLabelText('Spend up to'), { target: { value: '5' } })
    const summary = screen.getByText('Summary').parentElement!
    expect(within(summary).getByText('Period cap can’t exceed the budget.')).toBeInTheDocument()
    expect(screen.getAllByText('Period cap can’t exceed the budget.')).toHaveLength(1)
  })
})
