import { ADENA_INSTALL_URL } from '../lib/adena'
import { useWallet } from '../wallet'
import { Avatar } from './Avatar'
import { Address } from './Copy'
import { Button, buttonClass } from './ui'

// WalletButton is the sidebar's account block: the connected account, or
// the one control that gets there.
export function WalletButton() {
  const w = useWallet()

  if (w.installed === false) {
    return (
      <a href={ADENA_INSTALL_URL} target="_blank" rel="noopener noreferrer" className={buttonClass('primary', 'md', 'w-full')}>
        Install Adena
      </a>
    )
  }

  if (w.address) {
    return (
      <div className="flex items-center gap-2 rounded-md border border-border bg-surface px-2 py-1.5">
        <Avatar address={w.address} size={22} />
        <div className="flex min-w-0 flex-1 flex-col leading-[17px]">
          <Address value={w.address} className="font-medium" />
          <span className="text-xs text-muted">Adena{w.cfg ? ' · ' + w.cfg.chainId : ''}</span>
        </div>
      </div>
    )
  }

  const error = w.cfgError ? 'Bridge unreachable' : w.connectError
  return (
    <div className="flex flex-col gap-1.5">
      <Button className="w-full" disabled={!w.wallet || !w.installed || w.connecting} onClick={w.connect}>
        {w.connecting ? 'Connecting…' : w.locked ? 'Unlock Adena' : 'Connect Adena'}
      </Button>
      {error && <span className="px-1 text-13 text-danger">{error}</span>}
    </div>
  )
}
