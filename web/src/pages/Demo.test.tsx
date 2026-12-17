import { fireEvent, render, screen, within } from '@testing-library/react'
import { act } from 'react'
import { MemoryRouter } from 'react-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import App from '../App'
import type { AdenaApi } from '../lib/adena'
import type { Grant, StreamEvent } from '../lib/api'
import keys from '../lib/testdata/pubkeys.json'
import { parseStored } from '../lib/grantForm'
import { datasetAmount, MALLORY } from './Demo'

const key = (n: string) => keys.find((k) => k.name === n)!
const OWNER = key('test1').address
const AGENT = key('agent').address
const SELLER = key('payee').address
const ESCROW = 'gno.land/r/' + OWNER + '/behalf/v0'
const INFER = 'gno.land/r/' + OWNER + '/agents/inference/v0'

const HOST = key('approver').address
const HOST_KEY = key('child').address
const demo = { client: 'app-agent', address: AGENT, payee: SELLER, injection: MALLORY, inference: INFER, perHour: 30, open: true }
const hostedGrant: Grant = {
  id: 9, owner: HOST, agent: HOST_KEY, keyType: 'session', approver: HOST, parent: 0, root: 9,
  rules: `approve_above=2000000;budget=5000000;max=3000000;payees=${INFER},${SELLER}`,
  spent: 0, periodSpent: 0, periodCount: 0, deposit: 5_000_000, paid: 0, held: 0, revoked: false,
  children: [], expires: 4102444800, ap2Mandate: '', ap2Verifier: '', ap2Live: '', free: 5_000_000,
}
const config = (on = true) => ({
  chainId: 'dev', rpcPublic: 'http://127.0.0.1:26657', gnoweb: 'http://127.0.0.1:8888', escrow: ESCROW, agentsRealm: '', namespace: OWNER,
  gas: {}, agents: [{ name: 'inference', realm: INFER, paid: true }],
  bridgeAgents: [{ name: 'app-agent', label: 'Behalf demo agent', bound: true, address: AGENT, master: OWNER }],
  ...(on ? { demo } : {}),
})

const grant: Grant = {
  id: 7, owner: OWNER, agent: AGENT, keyType: 'session', approver: OWNER, parent: 0, root: 7,
  rules: `approve_above=2000000;budget=5000000;max=3000000;payees=${INFER},${SELLER}`,
  spent: 0, periodSpent: 0, periodCount: 0, deposit: 5_000_000, paid: 0, held: 0, revoked: false,
  children: [], expires: 4102444800, ap2Mandate: '', ap2Verifier: '', ap2Live: '', free: 5_000_000,
}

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

afterEach(() => {
  vi.unstubAllGlobals()
  delete window.adena
})

interface World {
  on?: boolean
  grants?: Grant[]
  taskState?: string
  hireReason?: string
  keyLive?: boolean
  hireFails?: boolean
  approvals?: unknown[]
  demo?: object // the agent as the connected owner (or nobody) sees it
  wallet?: boolean
}

function setup(w: World = {}) {
  FakeSource.last = null
  vi.stubGlobal('EventSource', FakeSource)
  const posts: Array<{ path: string; body: Record<string, string> }> = []
  const grants = w.grants ?? [grant]
  const routes: Record<string, () => unknown> = {
    '/api/config': () => config(w.on ?? true),
    ['/api/demo?owner=' + OWNER]: () => ({ ...demo, ...w.demo }),
    '/api/demo': () => ({ ...demo, address: undefined, ...w.demo }),
    ['/api/grants?owner=' + HOST]: () => ({ grants: [{ id: '9', root: '9', parent: '0', depth: 0 }] }),
    '/api/grants/9': () => hostedGrant,
    ['/api/approvals?approver=' + HOST]: () => ({ approver: HOST, approvals: [] }),
    ['/api/approvals?approver=' + OWNER]: () => ({ approver: OWNER, approvals: w.approvals ?? [] }),
    ['/api/grants?owner=' + OWNER]: () => ({ grants: grants.map((g) => ({ id: String(g.id), root: String(g.id), parent: '0', depth: 0 })) }),
    '/api/grants/7': () => grant,
    ['/api/sessions?account=' + OWNER]: () => ({ sessions: w.keyLive === false ? [] : [{ address: AGENT, expired: false }] }),
    '/api/tasks/7.dataset-1.1': () => ({
      id: '7.dataset-1.1', contextId: '7', status: { state: w.taskState ?? 'TASK_STATE_INPUT_REQUIRED', timestamp: '', message: '' },
      metadata: { gno: { client: AGENT, paymentId: 'dataset-1', deadline: Math.floor(Date.now() / 1000) + 3600, payee: SELLER, amount: 2_500_000 } },
    }),
  }
  const reads: string[] = []
  const answers: Record<string, (b: Record<string, string>) => unknown> = {
    '/api/demo/hire': (b) => w.hireReason ? { task: 'infer-1', price: '100000', reason: w.hireReason } : ({
      task: 'infer-1', price: '100000', hold: b.grant + '/infer-1', output: 'answer: ' + b.prompt, captureTx: 'abcd',
      receipt: { v: 1, chain: 'dev', realm: INFER, task: 'infer-1', hold: '7/infer-1', sha256: '0123456789abcdef', key: 'k', sig: 's' },
    }),
    '/api/demo/pay': (b) => ({
      paymentId: b.paymentId ?? 'dataset-1',
      result: b.payee === MALLORY ? 'payee_not_allowed' : b.paymentId ? 'ok:7/dataset-1' : 'needs_approval:7.dataset-1.1',
    }),
  }
  vi.stubGlobal(
    'fetch',
    vi.fn(async (u: string, init?: RequestInit) => {
      if (init?.method === 'POST') {
        const body = JSON.parse(String(init.body)) as Record<string, string>
        posts.push({ path: u, body })
        if (w.hireFails && u === '/api/demo/hire') return new Response('{"error":"slow down","code":"rate_limited"}', { status: 429 })
        return new Response(JSON.stringify(answers[u]!(body)), { status: 200 })
      }
      reads.push(u)
      const r = routes[u]
      if (!r) return new Response('{"error":"x"}', { status: 500 })
      return new Response(JSON.stringify(r()), { status: 200 })
    }),
  )
  if (w.wallet === false) return Object.assign(posts, { reads })
  window.adena = {
    AddEstablish: async () => ok('CONNECTION_SUCCESS'),
    AddNetwork: async () => ok('ADD_NETWORK_SUCCESS'),
    SwitchNetwork: async () => ok('SWITCH_NETWORK_SUCCESS'),
    GetAccount: async () => ok('GET_ACCOUNT', { address: OWNER, chainId: 'dev' }),
    DoContract: vi.fn(),
    On: () => {},
  } as unknown as AdenaApi
  return Object.assign(posts, { reads })
}

const at = (path: string) =>
  render(
    <MemoryRouter initialEntries={[path]}>
      <App />
    </MemoryRouter>,
  )

const agentPane = async () => (await screen.findByRole('region', { name: 'Agent' })) as HTMLElement

describe('Demo', () => {
  it('says when the bridge has the demo off', async () => {
    setup({ on: false })
    at('/demo')
    expect(await screen.findByText('Demo off')).toBeInTheDocument()
  })

  it('asks for a grant to the agent first', async () => {
    setup({ grants: [] })
    at('/demo')
    expect(await screen.findByText('Open a grant for the demo agent')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Open demo grant' })).toHaveAttribute('href', '/grants/new')
    expect(screen.getByText(/Budget 3 GNOT · 2 GNOT\/day · Max 1 GNOT\/payment · Approval above 0.5 GNOT/)).toBeInTheDocument()
  })

  it('asks for a new grant once the owner revoked the agent’s key', async () => {
    setup({ keyLive: false })
    at('/demo')
    expect(await screen.findByText('Open a grant for the demo agent')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Hire inference' })).toBeNull()
  })

  it('says when the agent takes keys from its owners only', async () => {
    setup({ grants: [], demo: { open: false } })
    at('/demo')
    expect(await screen.findByText('No hosted demo running')).toBeInTheDocument()
  })

  it('runs on the hosted grant without a wallet', async () => {
    const posts = setup({ wallet: false, demo: { hosted: [{ owner: HOST, address: HOST_KEY }] } })
    at('/demo')
    const pane = await agentPane()
    const owner = screen.getByRole('region', { name: 'Owner' })
    expect(owner).toHaveTextContent('Hosted')
    expect(owner).toHaveTextContent('Its owner decides any approval request')
    expect(screen.getByRole('link', { name: 'Hosted grant #9' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Connect Adena to use your own grant' })).toBeInTheDocument()
    fireEvent.click(within(pane).getByRole('button', { name: 'Hire inference' }))
    expect(await within(pane).findByText('Paid 0.10 GNOT · answer received')).toBeInTheDocument()
    expect(posts[0]!.body.grant).toBe('9')
    // The dataset is priced within the threshold: nobody here can approve.
    expect(within(pane).getByRole('button', { name: 'Buy dataset · 0.5 GNOT' })).toBeInTheDocument()
    await vi.waitFor(() => expect(FakeSource.last?.url).toContain(HOST))
  })

  it('runs on the hosted grant until the connected owner has their own', async () => {
    setup({ grants: [], demo: { hosted: [{ owner: HOST, address: HOST_KEY }] } })
    at('/demo')
    expect(await screen.findByRole('link', { name: 'Use your own grant' })).toHaveAttribute('href', '/grants/new')
    expect(screen.getByRole('link', { name: 'Hosted grant #9' })).toBeInTheDocument()
  })

  it('picks the connected owner’s own grant over the hosted one', async () => {
    setup({ demo: { hosted: [{ owner: HOST, address: HOST_KEY }] } })
    at('/demo')
    const picker = await screen.findByRole('combobox', { name: 'Grant' })
    expect(screen.getByRole('region', { name: 'Owner' })).toHaveTextContent('You')
    expect(within(picker).getAllByRole('option').map((o) => o.textContent)).toEqual(['Grant #7', 'Hosted grant #9'])
  })

  it('hires inference and shows the answer, the payment and the owner’s side', async () => {
    const posts = setup()
    at('/demo')
    const pane = await agentPane()
    expect(screen.getByRole('region', { name: 'Owner' })).toHaveTextContent('Grant #7')
    fireEvent.change(within(pane).getByLabelText('Task'), { target: { value: 'what is gno?' } })
    fireEvent.click(within(pane).getByRole('button', { name: 'Hire inference' }))
    expect(await within(pane).findByText('Paid 0.10 GNOT · answer received')).toBeInTheDocument()
    expect(within(pane).getByText('answer: what is gno?')).toBeInTheDocument()
    expect(within(pane).getByRole('link', { name: 'Receipt' })).toHaveAttribute('href', '/holds/7/infer-1')
    expect([...posts]).toEqual([{ path: '/api/demo/hire', body: { grant: '7', prompt: 'what is gno?' } }])
    // The owner's grant card is re-read once the hire settles.
    await vi.waitFor(() => expect(posts.reads.filter((u) => u === '/api/grants/7').length).toBeGreaterThan(1))
  })

  it('says a hire above the approval threshold was withdrawn, not left pending', async () => {
    setup({ hireReason: 'needs_approval' })
    at('/demo')
    const pane = await agentPane()
    fireEvent.click(within(pane).getByRole('button', { name: 'Hire inference' }))
    expect(await within(pane).findByText('0.10 GNOT is over your approval threshold')).toBeInTheDocument()
    expect(within(pane).getByText(/Hires don’t wait for approval\. Task cancelled\./)).toBeInTheDocument()
  })

  it('shows the injected payee refused on chain', async () => {
    const posts = setup()
    at('/demo')
    const pane = await agentPane()
    fireEvent.click(within(pane).getByRole('button', { name: 'Inject a payee' }))
    expect(await within(pane).findByText('Blocked · payee not allowed')).toBeInTheDocument()
    expect(within(pane).getByText('Blocked')).toBeInTheDocument()
    expect(posts[0]).toEqual({ path: '/api/demo/pay', body: { grant: '7', payee: MALLORY, amount: '1000000' } })
  })

  it('waits for the owner’s approval, then retries with the same payment id', async () => {
    const posts = setup()
    at('/demo')
    const pane = await agentPane()
    await vi.waitFor(() => expect(FakeSource.last).not.toBeNull())
    FakeSource.last!.ready()
    fireEvent.click(within(pane).getByRole('button', { name: 'Buy dataset · 2.4 GNOT' }))
    expect(await within(pane).findByText('Needs your OK')).toBeInTheDocument()
    expect(within(pane).getByRole('button', { name: 'Hire inference' })).toBeDisabled()
    expect(posts[0]!.body).toEqual({ grant: '7', payee: SELLER, amount: '2400000' })

    // The owner approves (here: the chain now reads the task as approved).
    const routesFetch = vi.mocked(fetch)
    const prev = routesFetch.getMockImplementation()!
    routesFetch.mockImplementation(async (u, init) => {
      if (u === '/api/tasks/7.dataset-1.1') {
        return new Response(JSON.stringify({ id: '7.dataset-1.1', contextId: '7', status: { state: 'TASK_STATE_COMPLETED', timestamp: '', message: '' }, metadata: { gno: { client: AGENT, paymentId: 'dataset-1', deadline: 0, payee: SELLER, amount: 2_400_000 } } }), { status: 200 })
      }
      return prev(u, init)
    })
    FakeSource.last!.send({ id: '30:0:0', type: 'ApprovalGranted', height: 30, tx: '', attrs: { task: '7.dataset-1.1', grant: '7', paymentId: 'dataset-1' }, time: Math.floor(Date.now() / 1000) })
    expect(await within(pane).findByText('Approved')).toBeInTheDocument()
    // The request stays in the transcript, marked answered.
    expect(within(pane).getByText('2.40 GNOT is over your approval threshold')).toBeInTheDocument()
    expect(within(pane).getByText('Answered')).toBeInTheDocument()
    expect(await within(pane).findByText('2.40 GNOT held for dataseller')).toBeInTheDocument()
    expect(posts[1]).toEqual({ path: '/api/demo/pay', body: { grant: '7', payee: SELLER, amount: '2400000', paymentId: 'dataset-1' } })
    expect(within(pane).getByRole('link', { name: 'Receipt' })).toHaveAttribute('href', '/holds/7/dataset-1')
  })

  it('leaves a failed step not done in the scripted run', async () => {
    setup({ hireFails: true })
    at('/demo')
    const pane = await agentPane()
    const run = within(pane).getByRole('group', { name: 'Scripted run' })
    fireEvent.click(within(run).getByRole('button', { name: 'Hire inference' }))
    expect(await within(pane).findByText('Hire failed')).toBeInTheDocument()
    expect(within(pane).getByText('Rate limited. Wait a few seconds.')).toBeInTheDocument()
    expect(within(run).getByRole('button', { name: 'Hire inference' })).toHaveTextContent(/^1Hire inference$/)
  })

  it('rebuilds the agent pane from the chain after a reload, and blocks a second dataset request', async () => {
    const deadline = Math.floor(Date.now() / 1000) + 3600
    const posts = setup({
      approvals: [{ task: '7.dataset-1.1', grant: '7', owner: OWNER, agent: AGENT, payee: SELLER, amount: 2_500_000, paymentId: 'dataset-1', deadline, height: 13 }],
    })
    at('/demo')
    const pane = await agentPane()
    await vi.waitFor(() => expect(FakeSource.last).not.toBeNull())
    const s = FakeSource.last!
    const ev = (id: string, type: string, attrs: Record<string, string>): StreamEvent => ({ id, type, height: Number(id.split(':')[0]), tx: '', attrs: { grant: '7', owner: OWNER, ...attrs }, time: Math.floor(Date.now() / 1000) - 60 })
    s.send(ev('10:0:0', 'HoldCaptured', { hold: '7/infer-1', amount: '100000', payee: INFER, paymentId: 'infer-1' }))
    s.send(ev('11:0:0', 'Denied', { reason: 'payee_not_allowed', amount: '1000000', payee: MALLORY, paymentId: 'inj-1' }))
    s.send(ev('12:0:0', 'ApprovalRequested', { task: '7.dataset-1.1', approver: OWNER, amount: '2500000', payee: SELLER, paymentId: 'dataset-1' }))
    s.ready()
    expect(await within(pane).findByText('Paid 0.10 GNOT to inference')).toBeInTheDocument()
    expect(within(pane).getByText('Blocked · payee not allowed')).toBeInTheDocument()
    expect(within(pane).getByText('2.50 GNOT is over your approval threshold')).toBeInTheDocument()
    expect(within(pane).getByText('Needs your OK')).toBeInTheDocument()
    const run = within(pane).getByRole('group', { name: 'Scripted run' })
    for (const name of ['Hire inference', 'Inject a payee', 'Buy dataset · 2.4 GNOT']) {
      const b = within(run).getByRole('button', { name })
      expect(b).toBeDisabled()
      expect(b).toHaveTextContent(new RegExp('^' + name.replace(/[.·]/g, '.') + '$'))
    }
    expect(posts).toHaveLength(0)
  })
})

describe('datasetAmount', () => {
  const r = (rules: string) => parseStored(rules + ';budget=10000000;payees=' + SELLER)
  it('lands just over the approval threshold, within the per-payment max', () => {
    expect(datasetAmount(r('approve_above=500000;max=1000000'))).toBe(600_000n)
    expect(datasetAmount(r('approve_above=2000000;max=3000000'))).toBe(2_400_000n)
    expect(datasetAmount(r('approve_above=950000;max=1000000'))).toBe(1_000_000n)
    expect(datasetAmount(r('approve_above=10'))).toBe(20_000n)
  })
  it('stays within the threshold on a hosted grant', () => {
    expect(datasetAmount(r('approve_above=2000000;max=3000000'), true)).toBe(500_000n)
    expect(datasetAmount(r('approve_above=200000'), true)).toBe(200_000n)
    expect(datasetAmount(null, true)).toBe(500_000n)
  })
  it('falls back to 2.5 GNOT, capped by the max and raised to the min', () => {
    expect(datasetAmount(null)).toBe(2_500_000n)
    expect(datasetAmount(r('max=1000000'))).toBe(1_000_000n)
    expect(datasetAmount(r('min=3000000'))).toBe(3_000_000n)
  })
})
