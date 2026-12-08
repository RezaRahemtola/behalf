import { fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { AdenaApi } from '../lib/adena'
import { WalletProvider } from '../wallet'
import { WalletButton } from './WalletButton'

const ui = () => (
  <WalletProvider>
    <WalletButton />
  </WalletProvider>
)

const OWNER = 'g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5'

function stubConfig() {
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => new Response(JSON.stringify({ chainId: 'dev', rpcPublic: 'http://127.0.0.1:26657', gas: {} }), { status: 200 })),
  )
}

const res = (type: string, data: unknown = {}) => ({ code: 0, status: 'success', type, message: '', data })

function fakeAdena(): AdenaApi {
  return {
    AddEstablish: async () => res('CONNECTION_SUCCESS'),
    AddNetwork: async () => res('ADD_NETWORK_SUCCESS'),
    SwitchNetwork: async () => res('SWITCH_NETWORK_SUCCESS'),
    GetAccount: async () => res('GET_ACCOUNT', { address: OWNER, chainId: 'dev' }),
    DoContract: async () => res('TRANSACTION_SUCCESS'),
    On: () => {},
  } as unknown as AdenaApi
}

afterEach(() => {
  vi.unstubAllGlobals()
  delete window.adena
})

describe('WalletButton', () => {
  it('links to the Adena install page without the extension', async () => {
    stubConfig()
    render(ui())
    const link = await screen.findByRole('link', { name: 'Install Adena' }, { timeout: 5000 })
    expect(link).toHaveAttribute('href', 'https://adena.app/')
  })

  it('picks up a late injected extension and an existing connection', async () => {
    stubConfig()
    render(ui())
    await new Promise((r) => setTimeout(r, 400))
    window.adena = fakeAdena()
    expect(await screen.findByTitle(OWNER, undefined, { timeout: 3000 })).toHaveTextContent('g1jg8mtu…sqf5')
    expect(screen.queryByRole('link', { name: 'Install Adena' })).toBeNull()
  })

  it('connects and shows the account', async () => {
    stubConfig()
    let connected = false
    const base = fakeAdena()
    window.adena = {
      ...base,
      AddEstablish: async () => {
        connected = true
        return res('CONNECTION_SUCCESS')
      },
      GetAccount: async () => (connected ? res('GET_ACCOUNT', { address: OWNER, chainId: 'dev' }) : { ...res('NOT_CONNECTED'), status: 'failure' }),
    } as unknown as AdenaApi
    render(ui())
    const btn = await screen.findByRole('button', { name: 'Connect Adena' })
    await vi.waitFor(() => expect(btn).toBeEnabled())
    fireEvent.click(btn)
    expect(await screen.findByTitle(OWNER)).toHaveTextContent('g1jg8mtu…sqf5')
  })

  it('rechecks the account when the page gets focus back', async () => {
    stubConfig()
    let connected = true
    window.adena = {
      ...fakeAdena(),
      GetAccount: async () => (connected ? res('GET_ACCOUNT', { address: OWNER, chainId: 'dev' }) : { ...res('NOT_CONNECTED'), status: 'failure' }),
    } as unknown as AdenaApi
    render(ui())
    expect(await screen.findByTitle(OWNER, undefined, { timeout: 3000 })).toBeInTheDocument()
    connected = false
    fireEvent.focus(window)
    expect(await screen.findByRole('button', { name: 'Connect Adena' })).toBeInTheDocument()
  })

  it('asks to unlock a locked Adena, then shows the account', async () => {
    stubConfig()
    let locked = true
    window.adena = {
      ...fakeAdena(),
      AddEstablish: async () => {
        locked = false
        return { ...res('ALREADY_CONNECTED'), status: 'failure' }
      },
      GetAccount: async () => (locked ? { ...res('WALLET_LOCKED'), status: 'failure', code: 2000 } : res('GET_ACCOUNT', { address: OWNER, chainId: 'dev' })),
    } as unknown as AdenaApi
    render(ui())
    const btn = await screen.findByRole('button', { name: 'Unlock Adena' }, { timeout: 3000 })
    await vi.waitFor(() => expect(btn).toBeEnabled())
    fireEvent.click(btn)
    expect(await screen.findByTitle(OWNER)).toHaveTextContent('g1jg8mtu…sqf5')
  })
})
