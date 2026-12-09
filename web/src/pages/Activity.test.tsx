import { render, screen, within } from '@testing-library/react'
import { act } from 'react'
import { MemoryRouter } from 'react-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import App from '../App'
import type { AdenaApi } from '../lib/adena'
import type { StreamEvent } from '../lib/api'
import keys from '../lib/testdata/pubkeys.json'

const key = (n: string) => keys.find((k) => k.name === n)!
const OWNER = key('test1').address
const PAYEE = key('payee').address
const ESCROW = 'gno.land/r/' + OWNER + '/behalf/v0'

const config = { chainId: 'dev', rpcPublic: 'http://127.0.0.1:26657', gnoweb: 'http://127.0.0.1:8888', escrow: ESCROW, agentsRealm: '', namespace: OWNER, gas: {}, agents: [] }
const ok = (type: string, data: unknown = {}) => ({ code: 0, status: 'success', type, message: '', data })

class FakeSource {
  static last: FakeSource | null = null
  readyState = 1
  onmessage: ((m: MessageEvent<string>) => void) | null = null
  onerror: (() => void) | null = null
  listeners: Record<string, Array<() => void>> = {}
  constructor(public url: string) {
    FakeSource.last = this
  }
  addEventListener(t: string, fn: () => void) {
    ;(this.listeners[t] ??= []).push(fn)
  }
  close() {}
  send(e: StreamEvent) {
    act(() => this.onmessage?.({ data: JSON.stringify(e) } as MessageEvent<string>))
  }
  ready() {
    act(() => this.listeners.ready?.forEach((f) => f()))
  }
}

const ev = (id: string, type: string, attrs: Record<string, string>, time?: number): StreamEvent => ({ id, type, height: Number(id.split(':')[0]), tx: '3q2+7w==', attrs, time })

afterEach(() => {
  vi.unstubAllGlobals()
  delete window.adena
})

function setup(holds: Record<string, unknown> = {}) {
  FakeSource.last = null
  vi.stubGlobal('EventSource', FakeSource)
  const routes: Record<string, unknown> = {
    '/api/config': config,
    ['/api/approvals?approver=' + OWNER]: { approver: OWNER, approvals: [] },
    ...holds,
  }
  vi.stubGlobal(
    'fetch',
    vi.fn(async (u: string) => {
      if (!(u in routes)) return new Response('{"error":"x"}', { status: 500 })
      const r = routes[u]
      const v = typeof r === 'function' ? (r as () => unknown)() : r
      return v === null ? new Response('{"gone":true}', { status: 404 }) : new Response(JSON.stringify(v), { status: 200 })
    }),
  )
  window.adena = {
    AddEstablish: async () => ok('CONNECTION_SUCCESS'),
    AddNetwork: async () => ok('ADD_NETWORK_SUCCESS'),
    SwitchNetwork: async () => ok('SWITCH_NETWORK_SUCCESS'),
    GetAccount: async () => ok('GET_ACCOUNT', { address: OWNER, chainId: 'dev' }),
    DoContract: vi.fn(),
    On: () => {},
  } as unknown as AdenaApi
}

const at = (path: string) =>
  render(
    <MemoryRouter initialEntries={[path]}>
      <App />
    </MemoryRouter>,
  )

describe('Activity', () => {
  it('groups the feed by grant, says refusals in plain words and toasts live events only', async () => {
    setup()
    at('/activity')
    expect(await screen.findByLabelText('Loading activity')).toBeInTheDocument()
    await vi.waitFor(() => expect(FakeSource.last?.url).toBe('/api/events?address=' + OWNER))
    const s = FakeSource.last!
    s.send(ev('10:0:0', 'GrantOpened', { id: '3', owner: OWNER, agent: PAYEE }))
    s.send(ev('12:0:1', 'Denied', { grant: '3', owner: OWNER, reason: 'payee_not_allowed', amount: '1000000', payee: PAYEE, paymentId: 'inj-1' }))
    s.send(ev('13:0:0', 'Withdrawn', { id: '7', amount: '500000' }))
    s.ready()
    expect(await screen.findByText('Blocked · payee not allowed')).toBeInTheDocument()
    const groups = screen.getAllByRole('link', { name: /^Grant #\d+$/ }).map((a) => a.textContent)
    expect(groups).toEqual(['Grant #7', 'Grant #3'])
    expect(within(screen.getByRole('main')).getByText('Live')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Dismiss' })).toBeNull()

    s.send(ev('20:0:0', 'HoldCaptured', { hold: '3/pay-1', grant: '3', owner: OWNER, amount: '1500000', payee: PAYEE, paymentId: 'pay-1' }, Math.floor(Date.now() / 1000)))
    const toast = (await screen.findByRole('button', { name: 'Dismiss' })).parentElement!
    expect(within(toast).getByText(/^Paid 1.50 GNOT to g1/)).toBeInTheDocument()
    expect(screen.getAllByText('just now').length).toBeGreaterThan(0)
  })

  it('shows each approval request with its outcome, and decisions with the request’s amount', async () => {
    setup()
    at('/activity')
    await vi.waitFor(() => expect(FakeSource.last).not.toBeNull())
    const s = FakeSource.last!
    const req = (id: string, task: string) => ev(id, 'ApprovalRequested', { task, grant: '3', owner: OWNER, approver: OWNER, amount: '2500000', payee: PAYEE, paymentId: task.split('.')[1]! })
    s.send(req('10:0:0', '3.big.1'))
    s.send(req('11:0:0', '3.later.2'))
    s.send(ev('12:0:0', 'ApprovalGranted', { task: '3.big.1', grant: '3', paymentId: 'big' }))
    s.ready()
    const rows = await screen.findAllByText(/^Approval request · 2.50 GNOT/)
    expect(rows).toHaveLength(2)
    expect(within(rows[0]!.closest('a')!).getByText('Waiting')).toBeInTheDocument()
    expect(within(rows[1]!.closest('a')!).getByText('Approved')).toBeInTheDocument()
    expect(screen.getByText('Payment approved').nextSibling?.textContent).toMatch(/^2.50 GNOT to g1.* · Payment big$/)
  })

  it('lists a live request the bridge’s approvals list catches up with only later', async () => {
    let reads = 0
    const req = { task: '3.big.1', grant: '3', owner: OWNER, agent: PAYEE, payee: PAYEE, amount: 2_500_000, paymentId: 'big', deadline: Math.floor(Date.now() / 1000) + 600, height: 12 }
    setup({ ['/api/approvals?approver=' + OWNER]: () => ({ approver: OWNER, approvals: ++reads > 2 ? [req] : [] }) })
    at('/approvals')
    await vi.waitFor(() => expect(FakeSource.last).not.toBeNull())
    const s = FakeSource.last!
    s.ready()
    expect(await screen.findByText(/Nothing waiting\./)).toBeInTheDocument()
    s.send(ev('12:0:0', 'ApprovalRequested', { task: '3.big.1', grant: '3', owner: OWNER, approver: OWNER, amount: '2500000', payee: PAYEE, paymentId: 'big' }))
    expect(await screen.findByRole('button', { name: 'Approve payment' }, { timeout: 5000 })).toBeInTheDocument()
    expect(reads).toBe(3)
  })

  it('shows an empty feed', async () => {
    setup()
    at('/activity')
    await vi.waitFor(() => expect(FakeSource.last).not.toBeNull())
    FakeSource.last!.ready()
    expect(await screen.findByText('No events yet.')).toBeInTheDocument()
  })
})

describe('Receipt', () => {
  it('shows a captured payment', async () => {
    setup({
      '/api/holds/3/pay-1': { id: '3/pay-1', grant: 5, payee: PAYEE, amount: 1_500_000, paymentId: 'pay-1', deadline: 1_900_000_000, ref: 'order-7', state: 'captured', at: 1_800_000_000 },
      '/api/holds/3/pay-1/receipt': { payment_id: '3/pay-1', reference: 'pay-1', status: 'captured', amount: 1_500_000, payee: PAYEE, grant: 5, iat: 1_800_000_000, psp_confirmation_id: '' },
    })
    at('/holds/3/pay-1')
    expect(await screen.findByText('1.50')).toBeInTheDocument()
    expect(screen.getByText('Paid')).toBeInTheDocument()
    expect(screen.getByText('order-7')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Raw JSON' })).toHaveAttribute('href', '/api/holds/3/pay-1/receipt')
    expect(screen.getByRole('link', { name: 'View on gnoweb' })).toHaveAttribute('href', 'http://127.0.0.1:8888/r/' + OWNER + '/behalf/v0:hold/3/pay-1/receipt')
  })

  it('says a payment without a record was cleaned up or never existed', async () => {
    setup({ '/api/holds/3/old': null, '/api/holds/3/old/receipt': null })
    at('/holds/3/old')
    expect(await screen.findByText('No record')).toBeInTheDocument()
    expect(screen.getByText('Removed after settlement, or never existed.')).toBeInTheDocument()
  })
})
