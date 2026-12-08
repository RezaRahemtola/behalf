import { fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import type { AdenaApi } from '../lib/adena'
import { WalletButton } from './WalletButton'

const OWNER = 'g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5'

function stubConfig() {
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => new Response(JSON.stringify({ chainId: 'dev', rpcPublic: 'http://127.0.0.1:26657', gas: {} }), { status: 200 })),
  )
}

afterEach(() => {
  vi.unstubAllGlobals()
  delete window.adena
})

describe('WalletButton', () => {
  it('links to the Adena install page without the extension', async () => {
    stubConfig()
    render(<WalletButton />)
    const link = await screen.findByRole('link', { name: 'Install Adena' })
    expect(link).toHaveAttribute('href', 'https://adena.app/')
  })

  it('connects and shows the account', async () => {
    stubConfig()
    const res = (type: string, data: unknown = {}) => ({ code: 0, status: 'success', type, message: '', data })
    window.adena = {
      AddEstablish: async () => res('CONNECTION_SUCCESS'),
      AddNetwork: async () => res('ADD_NETWORK_SUCCESS'),
      SwitchNetwork: async () => res('SWITCH_NETWORK_SUCCESS'),
      GetAccount: async () => res('GET_ACCOUNT', { address: OWNER, chainId: 'dev' }),
      DoContract: async () => res('TRANSACTION_SUCCESS'),
      On: () => {},
    } as unknown as AdenaApi
    render(<WalletButton />)
    const btn = await screen.findByRole('button', { name: 'Connect Adena' })
    await vi.waitFor(() => expect(btn).toBeEnabled())
    fireEvent.click(btn)
    expect(await screen.findByTitle(OWNER)).toHaveTextContent('g1jg8mtu…sqf5')
  })
})
