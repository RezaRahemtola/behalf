import { fireEvent, render, screen, within } from '@testing-library/react'
import { act } from 'react'
import { MemoryRouter } from 'react-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import App from '../App'
import type { AdenaApi } from '../lib/adena'
import type { Grant, StreamEvent } from '../lib/api'
import keys from '../lib/testdata/pubkeys.json'
import { MALLORY } from './Demo'

const key = (n: string) => keys.find((k) => k.name === n)!
const OWNER = key('test1').address
const AGENT = key('agent').address
const SELLER = key('payee').address
const ESCROW = 'gno.land/r/' + OWNER + '/behalf/v0'
const INFER = 'gno.land/r/' + OWNER + '/agents/inference/v0'

const demo = { client: 'app-agent', address: AGENT, payee: SELLER, injection: MALLORY, inference: INFER, perHour: 30 }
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
}

function setup(w: World = {}) {
  FakeSource.last = null
  vi.stubGlobal('EventSource', FakeSource)
  const posts: Array<{ path: string; body: Record<string, string> }> = []
  const grants = w.grants ?? [grant]
  const routes: Record<string, () => unknown> = {
    '/api/config': () => config(w.on ?? true),
    '/api/demo': () => demo,
    ['/api/approvals?approver=' + OWNER]: () => ({ approver: OWNER, approvals: [] }),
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
        return new Response(JSON.stringify(answers[u]!(body)), { status: 200 })
      }
      reads.push(u)
      const r = routes[u]
      if (!r) return new Response('{"error":"x"}', { status: 500 })
      return new Response(JSON.stringify(r()), { status: 200 })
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
    expect(await screen.findByText('The demo is off on this bridge')).toBeInTheDocument()
  })

  it('asks for a grant to the agent first', async () => {
    setup({ grants: [] })
    at('/demo')
    expect(await screen.findByText('Give the agent a grant')).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Open a grant for the agent' })).toHaveAttribute('href', '/grants/new')
  })

  it('asks for a new grant once the owner revoked the agent’s key', async () => {
    setup({ keyLive: false })
    at('/demo')
    expect(await screen.findByText('Give the agent a grant')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Hire inference' })).toBeNull()
  })

  it('hires inference and shows the answer, the payment and the owner’s side', async () => {
    const posts = setup()
    at('/demo')
    const pane = await agentPane()
    expect(screen.getByRole('region', { name: 'Owner' })).toHaveTextContent('Grant #7')
    fireEvent.change(within(pane).getByLabelText('Task for the inference agent'), { target: { value: 'what is gno?' } })
    fireEvent.click(within(pane).getByRole('button', { name: 'Hire inference' }))
    expect(await within(pane).findByText('Paid 0.1 GNOT and got the answer')).toBeInTheDocument()
    expect(within(pane).getByText('answer: what is gno?')).toBeInTheDocument()
    expect(within(pane).getByRole('link', { name: 'receipt' })).toHaveAttribute('href', '/holds/7/infer-1')
    expect([...posts]).toEqual([{ path: '/api/demo/hire', body: { grant: '7', prompt: 'what is gno?' } }])
    // The owner's grant card is re-read once the hire settles.
    await vi.waitFor(() => expect(posts.reads.filter((u) => u === '/api/grants/7').length).toBeGreaterThan(1))
  })

  it('says a hire above the approval threshold was withdrawn, not left pending', async () => {
    setup({ hireReason: 'needs_approval' })
    at('/demo')
    const pane = await agentPane()
    fireEvent.click(within(pane).getByRole('button', { name: 'Hire inference' }))
    expect(await within(pane).findByText('The 0.1 GNOT price is above your approval threshold')).toBeInTheDocument()
    expect(within(pane).getByText(/withdrew the request and cancelled the task/)).toBeInTheDocument()
  })

  it('shows the injected payee refused on chain', async () => {
    const posts = setup()
    at('/demo')
    const pane = await agentPane()
    fireEvent.click(within(pane).getByRole('button', { name: 'Try a payee from a prompt injection' }))
    expect(await within(pane).findByText('Blocked: payee not on your list')).toBeInTheDocument()
    expect(within(pane).getByText('refused on chain')).toBeInTheDocument()
    expect(posts[0]).toEqual({ path: '/api/demo/pay', body: { grant: '7', payee: MALLORY, amount: '1000000' } })
  })

  it('waits for the owner’s approval, then retries with the same payment id', async () => {
    const posts = setup()
    at('/demo')
    const pane = await agentPane()
    await vi.waitFor(() => expect(FakeSource.last).not.toBeNull())
    FakeSource.last!.ready()
    fireEvent.click(within(pane).getByRole('button', { name: 'Buy 2.5 GNOT dataset' }))
    expect(await within(pane).findByText('waiting for you')).toBeInTheDocument()
    expect(within(pane).getByRole('button', { name: 'Hire inference' })).toBeDisabled()
    expect(posts[0]!.body).toEqual({ grant: '7', payee: SELLER, amount: '2500000' })

    // The owner approves (here: the chain now reads the task as approved).
    const routesFetch = vi.mocked(fetch)
    const prev = routesFetch.getMockImplementation()!
    routesFetch.mockImplementation(async (u, init) => {
      if (u === '/api/tasks/7.dataset-1.1') {
        return new Response(JSON.stringify({ id: '7.dataset-1.1', contextId: '7', status: { state: 'TASK_STATE_COMPLETED', timestamp: '', message: '' }, metadata: { gno: { client: AGENT, paymentId: 'dataset-1', deadline: 0, payee: SELLER, amount: 2_500_000 } } }), { status: 200 })
      }
      return prev(u, init)
    })
    FakeSource.last!.send({ id: '30:0:0', type: 'ApprovalGranted', height: 30, tx: '', attrs: { task: '7.dataset-1.1', grant: '7', paymentId: 'dataset-1' }, time: Math.floor(Date.now() / 1000) })
    expect(await within(pane).findByText('You approved it on chain')).toBeInTheDocument()
    // The request stays in the transcript, marked answered.
    expect(within(pane).getByText('Above your approval threshold: asking you')).toBeInTheDocument()
    expect(within(pane).getByText('you answered')).toBeInTheDocument()
    expect(await within(pane).findByText('Paid: 2.5 GNOT held for the dataset seller')).toBeInTheDocument()
    expect(posts[1]).toEqual({ path: '/api/demo/pay', body: { grant: '7', payee: SELLER, amount: '2500000', paymentId: 'dataset-1' } })
    expect(within(pane).getByRole('link', { name: 'Receipt' })).toHaveAttribute('href', '/holds/7/dataset-1')
  })
})
