import { render, screen, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router'
import { afterEach, describe, expect, it, vi } from 'vitest'
import App from '../App'
import type { DirectoryAgent } from '../lib/api'
import keys from '../lib/testdata/pubkeys.json'

const OWNER = keys.find((k) => k.name === 'test1')!.address
const ESCROW = 'gno.land/r/' + OWNER + '/behalf/v0'
const INFER = 'gno.land/r/' + OWNER + '/agents/inference/v0'

const config = { chainId: 'dev', rpcPublic: 'http://127.0.0.1:26657', gnoweb: 'http://127.0.0.1:8888', escrow: ESCROW, agentsRealm: '', namespace: OWNER, gas: {}, agents: [] }

const inference: DirectoryAgent = {
  name: 'inference', realm: INFER, paid: true, title: 'Inference', description: 'Paid AI inference. Pay 100000 ugnot per task.', version: '1.0.0',
  skills: [{ id: 'infer', name: 'Infer', description: 'Answers a prompt', tags: ['ai'], examples: ['what is gno?'] }],
  price: 100000, card: '/agents/inference/.well-known/agent-card.json', payUrl: 'http://b/pay/inference', mppUrl: 'http://b/mpp/inference',
  registration: '/agents/inference/registration.json', gnoweb: 'http://127.0.0.1:8888/r/x/agents/inference/v0', profile: 'http://127.0.0.1:8888/r/x/agents/v0:' + INFER,
  stats: {
    id: INFER, name: 'inference', registered: true, actions: 2, volume: 0, captured: 0, voided: 1, reclaimed: 0, approved: 0, rejected: 0, delegated: 0,
    denied: 3, deniedByReason: { payee_not_allowed: 2, budget_exceeded: 1 }, distinctCounterparties: 0, earned: 4, earnedVolume: 400000,
  },
  tasks: { total: 5, completed: 4, failed: 1, canceled: 0, rejected: 0, open: 0 },
}
const echo: DirectoryAgent = {
  ...inference, name: 'echo', realm: 'gno.land/r/x/echo', paid: false, title: 'Echo', price: null, registration: undefined, payUrl: undefined, mppUrl: undefined,
  stats: { ...inference.stats!, actions: 0, volume: 0, denied: 0, deniedByReason: {}, earned: 0, earnedVolume: 0 },
  tasks: { total: 1, completed: 1, failed: 0, canceled: 0, rejected: 0, open: 0 },
}
const names: DirectoryAgent = { ...inference, name: 'names', realm: 'gno.land/r/x/names', paid: false, title: 'Names', price: null, stats: null, tasks: null, registration: undefined, payUrl: undefined, mppUrl: undefined }

afterEach(() => vi.unstubAllGlobals())

function setup(fail = false) {
  vi.stubGlobal(
    'fetch',
    vi.fn(async (u: string) => {
      if (u === '/api/config') return new Response(JSON.stringify({ ...config, bridgeAgents: [{ name: 'spare', label: 'Spare agent', bound: false, perOwner: true, keys: ['g1perowner0000000000000000000000000000000'] }] }))
      if (u === '/api/agents' && !fail) {
        const payer = { name: 'app-agent', label: 'Behalf demo agent', address: OWNER, master: 'g1other', stats: { ...inference.stats!, id: OWNER, denied: 1, deniedByReason: { payee_not_allowed: 1 } } }
        return new Response(JSON.stringify({ agents: [inference, echo, names], bridgeAgents: [payer, { name: 'spare', label: 'Spare agent', stats: { ...inference.stats!, actions: 7, denied: 0, deniedByReason: {}, keys: 1 } }] }))
      }
      return new Response('{"error":"chain unavailable"}', { status: 502 })
    }),
  )
}

const at = (path: string) =>
  render(
    <MemoryRouter initialEntries={[path]}>
      <App />
    </MemoryRouter>,
  )

describe('Agents', () => {
  it('lists each agent with its price, skills, track record and links', async () => {
    setup()
    at('/agents')
    const card = (await screen.findByRole('link', { name: 'Inference' })).closest('li')!
    expect(within(card).getByText('0.1')).toBeInTheDocument()
    expect(within(card).getByText('Infer')).toBeInTheDocument()
    expect(within(card).getByText('Paid AI inference. Pay 0.1 GNOT per task.')).toBeInTheDocument()
    const record = within(card).getByLabelText('Track record')
    expect(within(record).getByText('0.4 GNOT')).toBeInTheDocument()
    expect(within(record).getByText('3')).toBeInTheDocument()
    expect(within(record).getByText('Tasks').nextSibling?.firstChild?.textContent).toBe('5')
    expect(within(record).getByText('4 completed')).toBeInTheDocument()
    expect(within(record).queryByText('Actions')).not.toBeInTheDocument()
    const ec = within(screen.getByRole('link', { name: 'Echo' }).closest('li')!).getByLabelText('Track record')
    expect(within(ec).getByText('1 completed')).toBeInTheDocument()
    expect(within(ec).getByText('0 GNOT')).toBeInTheDocument()
    expect(within(ec).queryByText('Blocked')).not.toBeInTheDocument()
    expect(within(ec).queryByText('Paid')).not.toBeInTheDocument()
    expect(within(card).getByRole('link', { name: 'A2A card' })).toHaveAttribute('href', inference.card)
    expect(within(card).getByRole('link', { name: 'ERC-8004 registration' })).toHaveAttribute('href', inference.registration)
    const other = screen.getByRole('link', { name: 'Names' }).closest('li')!
    expect(within(other).getByText('Free')).toBeInTheDocument()
    expect(within(other).getByText('No on-chain record yet')).toBeInTheDocument()
    const payer = screen.getByRole('heading', { name: 'Behalf demo agent' }).closest('li')!
    expect(within(within(payer).getByLabelText('Blocked, by reason')).getByText('Blocked · payee not allowed')).toBeInTheDocument()
    expect(within(payer).getByText('In use')).toBeInTheDocument()
    const spare = screen.getByRole('heading', { name: 'Spare agent' }).closest('li')!
    expect(within(spare).getByText('In use')).toBeInTheDocument()
    expect(within(spare).queryByText('No key yet')).not.toBeInTheDocument()
    expect(within(spare).getByText(/^key g1perow/)).toBeInTheDocument()
    expect(within(within(spare).getByLabelText('Track record')).getByText('Actions').nextSibling?.textContent).toBe('7')
  })

  it('details an agent: refusals by reason in words and how it gets paid', async () => {
    setup()
    at('/agents/inference')
    expect(await screen.findByRole('heading', { name: 'Inference' })).toBeInTheDocument()
    expect(screen.getByText('Blocked · payee not allowed').nextSibling?.textContent).toBe('2')
    expect(screen.getByText('http://b/pay/inference/<task>')).toBeInTheDocument()
    expect(screen.getByText('e.g. “what is gno?”')).toBeInTheDocument()
  })

  it('says when the bridge cannot list them', async () => {
    setup(true)
    at('/agents')
    expect(await screen.findByText('Couldn’t load agents')).toBeInTheDocument()
  })
})
