import type { ReactNode } from 'react'
import { ADENA_INSTALL_URL } from '../lib/adena'
import { useWallet } from '../wallet'
import { Button, EmptyState } from './ui'

// ConnectGate renders children only with a connected account.
export function ConnectGate({ what, children }: { what: string; children: ReactNode }) {
  const w = useWallet()
  if (w.address) return <>{children}</>
  if (w.cfgError) {
    return <EmptyState title="Can’t reach the Behalf bridge">Check that behalfd is running, then reload the page.</EmptyState>
  }
  if (w.installed === false) {
    return (
      <EmptyState
        title="Install Adena to continue"
        action={
          <a href={ADENA_INSTALL_URL} target="_blank" rel="noopener noreferrer" className="rounded-lg bg-accent px-4 py-2 text-sm font-semibold text-accent-fg hover:brightness-110">
            Get Adena
          </a>
        }
      >
        Behalf uses the Adena wallet to sign {what}. Your keys never leave it.
      </EmptyState>
    )
  }
  return (
    <EmptyState
      title={w.locked ? 'Adena is locked' : 'Connect your wallet'}
      action={
        <Button onClick={w.connect} disabled={!w.wallet || !w.installed || w.connecting}>
          {w.connecting ? 'Connecting…' : w.locked ? 'Unlock Adena' : 'Connect Adena'}
        </Button>
      }
    >
      {w.locked ? 'Unlock' : 'Connect'} Adena to see and sign {what}.{w.connectError && <span className="mt-2 block text-danger">{w.connectError}</span>}
    </EmptyState>
  )
}
