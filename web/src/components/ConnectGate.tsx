import type { ReactNode } from 'react'
import { ADENA_INSTALL_URL } from '../lib/adena'
import { useWallet } from '../wallet'
import { Button, buttonClass, Empty } from './ui'

// ConnectGate renders children only with a connected account.
export function ConnectGate({ what, children }: { what: string; children: ReactNode }) {
  const w = useWallet()
  if (w.address) return <>{children}</>
  if (w.cfgError) {
    return <Empty title="Bridge unreachable">Start behalfd, then reload.</Empty>
  }
  if (w.installed === false) {
    return (
      <Empty
        title="Adena required"
        action={
          <a href={ADENA_INSTALL_URL} target="_blank" rel="noopener noreferrer" className={buttonClass('primary')}>
            Get Adena
          </a>
        }
      >
        Behalf signs with the Adena wallet.
      </Empty>
    )
  }
  return (
    <Empty
      action={
        <Button onClick={w.connect} disabled={!w.wallet || !w.installed || w.connecting}>
          {w.connecting ? 'Connecting…' : w.locked ? 'Unlock Adena' : 'Connect Adena'}
        </Button>
      }
    >
      {w.locked ? 'Unlock' : 'Connect'} Adena to see {what}.{w.connectError && <span className="mt-2 block text-danger">{w.connectError}</span>}
    </Empty>
  )
}
