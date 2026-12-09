import { fireEvent, render, screen, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import App from '../App'
import type { AdenaApi } from '../lib/adena'
import keys from '../lib/testdata/pubkeys.json'

const key = (n: string) => keys.find((k) => k.name === n)!
const OWNER = key('test1').address
const AGENT = key('agent').address
const PAYEE = key('payee').address
const APPROVER = key('approver').address
const ESCROW = 'gno.land/r/' + OWNER + '/behalf/v0'
const TASK = '3.pay-big.1'

const config = {
  chainId: 'dev', rpcPublic: 'http://127.0.0.1:26657', gnoweb: 'http://127.0.0.1:8888', escrow: ESCROW, agentsRealm: '', namespace: OWNER,
  gas: { Approve: { wanted: 19300000, fee: 19300 }, Reject: { wanted: 19300000, fee: 19300 } },
  agents: [],
}

const soon = () => Math.floor(Date.now() / 1000) + 600

const taskJSON = (state: string, message = '', deadline = soon()) => ({
  id: TASK, contextId: '3', status: { state, timestamp: '', message },
  metadata: { gno: { client: AGENT, paymentId: 'pay-big', deadline, payee: PAYEE, amount: 2_500_000 } },
})

const ok = (type: string, data: unknown = {}) => ({ code: 0, status: 'success', type, message: '', data })

afterEach(() => {
  vi.unstubAllGlobals()
  delete window.adena
})

interface World {
  task: ReturnType<typeof taskJSON> | null
  listed: boolean
  approver: string
  txValue?: string
  after: ReturnType<typeof taskJSON>
}

function setup(w: World) {
  const routes: Record<string, () => unknown> = {
    '/api/config': () => config,
    ['/api/approvals?approver=' + OWNER]: () => ({
      approver: OWNER,
      approvals: w.listed ? [{ task: TASK, grant: '3', owner: OWNER, agent: AGENT, payee: PAYEE, amount: 2_500_000, paymentId: 'pay-big', deadline: w.task!.metadata.gno.deadline, height: 40 }] : [],
    }),
    ['/api/tasks/' + TASK]: () => w.task,
    '/api/grants/3': () => (w.approver ? { id: 3, owner: OWNER, approver: w.approver, root: 3, parent: 0 } : null),
    '/api/txs?hash=aGFzaA%3D%3D': () => ({ hash: 'aGFzaA==', height: 9, failed: false, value: w.txValue }),
  }
  vi.stubGlobal(
    'fetch',
    vi.fn(async (u: string) => {
      const r = routes[u]
      if (!r) return new Response('{"error":"x"}', { status: 500 })
      const v = r()
      return v === null ? new Response('{"gone":true}', { status: 404 }) : new Response(JSON.stringify(v), { status: 200 })
    }),
  )
  const DoContract = vi.fn(async () => {
    w.task = w.after
    w.listed = false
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

const card = async () => (await screen.findByText('pay-big')).closest('[data-task]') as HTMLElement

describe('Approvals', () => {
  it('approves as the approver, then shows the state the chain reads', async () => {
    const pending = taskJSON('TASK_STATE_INPUT_REQUIRED')
    const doContract = setup({ task: pending, listed: true, approver: OWNER, txValue: 'ok', after: taskJSON('TASK_STATE_COMPLETED') })
    at('/approvals')
    const c = await card()
    expect(within(c).getByText('2.50')).toBeInTheDocument()
    expect(within(c).getByText(/^expires in \d+ min$/)).toBeInTheDocument()
    const nav = screen.getAllByRole('navigation', { name: 'Main' })[0]!
    expect(await within(nav).findByLabelText('1 pending')).toBeInTheDocument()
    fireEvent.click(within(c).getByRole('button', { name: 'Approve payment' }))
    expect(await screen.findByText('The agent can now pay.')).toBeInTheDocument()
    const [tx] = doContract.mock.calls[0] as unknown as [Record<string, unknown>]
    expect(tx.messages).toEqual([{ type: '/vm.m_call', value: { caller: OWNER, send: '', pkg_path: ESCROW, func: 'Approve', args: [TASK] } }])
    expect(tx.networkInfo).toEqual({ chainId: 'dev', rpcUrl: 'http://127.0.0.1:26657' })
    await vi.waitFor(() => expect(within(nav).queryByLabelText('1 pending')).toBeNull())
  })

  it('shows the expired banner when the chain expired the request instead', async () => {
    setup({
      task: taskJSON('TASK_STATE_INPUT_REQUIRED'), listed: true, approver: OWNER, txValue: 'expired',
      after: taskJSON('TASK_STATE_CANCELED', 'expired'),
    })
    at('/approvals')
    fireEvent.click(within(await card()).getByRole('button', { name: 'Approve payment' }))
    expect(await screen.findByText('0 GNOT paid. The agent must ask again.')).toBeInTheDocument()
    expect(screen.queryByText(/Approved/)).toBeNull()
  })

  it('opens a deep-linked request and refuses to sign as another account', async () => {
    const doContract = setup({ task: taskJSON('TASK_STATE_INPUT_REQUIRED'), listed: false, approver: APPROVER, after: taskJSON('TASK_STATE_COMPLETED') })
    at('/approvals/' + TASK)
    const c = await card()
    expect(within(c).getByText(/Approver is g1/)).toBeInTheDocument()
    expect(within(c).getByRole('button', { name: 'Approve payment' })).toBeDisabled()
    expect(doContract).not.toHaveBeenCalled()
  })

  it('refuses to sign when the approver could not be read, and names the owner', async () => {
    const doContract = setup({ task: taskJSON('TASK_STATE_INPUT_REQUIRED'), listed: false, approver: '', after: taskJSON('TASK_STATE_COMPLETED') })
    at('/approvals/' + TASK)
    const c = await card()
    expect(within(c).getByText('Approver unknown')).toBeInTheDocument()
    expect(within(c).getByRole('button', { name: 'Approve payment' })).toBeDisabled()
    expect(within(c).getByRole('button', { name: 'Reject' })).toBeDisabled()
    expect(doContract).not.toHaveBeenCalled()
  })

  it('drops owner and approver rows when both are you, and names the payee as allowed', async () => {
    setup({ task: taskJSON('TASK_STATE_INPUT_REQUIRED'), listed: true, approver: OWNER, after: taskJSON('TASK_STATE_COMPLETED') })
    at('/approvals')
    const c = await card()
    expect(within(c).queryByText('Owner')).toBeNull()
    expect(within(c).queryByText('Approver')).toBeNull()
    expect(within(c).getByText('Allowed payee')).toBeInTheDocument()
    expect(within(c).getByText('Expires').nextSibling?.textContent).toMatch(/^\d\d:\d\d · in \d+ min$/)
  })

  it('shows a decided deep-linked request with its outcome and no buttons', async () => {
    setup({ task: taskJSON('TASK_STATE_REJECTED'), listed: false, approver: OWNER, after: taskJSON('TASK_STATE_REJECTED') })
    at('/approvals/' + TASK)
    const c = await card()
    expect(within(c).getByText('0 GNOT paid. This payment id can’t be reused.')).toBeInTheDocument()
    expect(within(c).queryByRole('button', { name: 'Approve payment' })).toBeNull()
  })

  it('says when nothing waits', async () => {
    setup({ task: null, listed: false, approver: OWNER, after: taskJSON('TASK_STATE_COMPLETED') })
    at('/approvals')
    expect(await screen.findByText(/Nothing waiting\./)).toBeInTheDocument()
  })
})
