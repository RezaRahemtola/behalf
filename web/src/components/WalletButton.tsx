import { shortAddress } from '../lib/address'
import { ADENA_INSTALL_URL } from '../lib/adena'
import { useWallet } from '../wallet'
import { Button, Pill } from './ui'

export function WalletButton() {
  const w = useWallet()

  if (w.installed === false) {
    return (
      <a
        href={ADENA_INSTALL_URL}
        target="_blank"
        rel="noopener noreferrer"
        className="rounded-lg bg-accent px-4 py-2 text-sm font-semibold text-accent-fg hover:brightness-110"
      >
        Install Adena
      </a>
    )
  }

  if (w.address) {
    return (
      <Pill tone="ok" dot>
        <span className="font-mono" title={w.address}>
          {shortAddress(w.address)}
        </span>
      </Pill>
    )
  }

  const error = w.cfgError ? 'Bridge unreachable' : w.connectError
  return (
    <div className="flex items-center gap-3">
      {error ? (
        <span className="text-xs text-danger">{error}</span>
      ) : (
        <span className="hidden sm:inline">
          <Pill dot>{w.locked ? 'Adena is locked' : 'Not connected'}</Pill>
        </span>
      )}
      <Button disabled={!w.wallet || !w.installed || w.connecting} onClick={w.connect}>
        {w.connecting ? 'Connecting…' : w.locked ? 'Unlock Adena' : 'Connect Adena'}
      </Button>
    </div>
  )
}
