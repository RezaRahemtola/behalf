import { Link } from 'react-router'
import { Button, ButtonLink } from '../components/ui'
import { useWallet } from '../wallet'

export function Landing() {
  const w = useWallet()
  return (
    <div className="flex max-w-xl flex-col items-start pt-10 md:pt-16">
      <h1 className="text-3xl font-medium tracking-[-0.015em]">Give your agent a warrant, not a wallet.</h1>
      <p className="mt-3 text-muted">Budget, caps, payees and an approval threshold, enforced by a Gno realm.</p>
      <div className="mt-8 flex flex-wrap items-center gap-4">
        {w.address ? (
          <ButtonLink to="/grants" size="lg">
            Grants
          </ButtonLink>
        ) : (
          <Button size="lg" onClick={w.connect} disabled={!w.wallet || !w.installed || w.connecting}>
            {w.connecting ? 'Connecting…' : w.locked ? 'Unlock Adena' : 'Connect Adena'}
          </Button>
        )}
        <Link to="/demo" className="link">
          Open the demo
        </Link>
      </div>
      {w.connectError && <p className="mt-3 text-sm text-danger">{w.connectError}</p>}
    </div>
  )
}
