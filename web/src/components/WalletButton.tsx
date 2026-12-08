import { useEffect, useMemo, useState } from 'react'
import { shortAddress } from '../lib/address'
import { ADENA_INSTALL_URL, createWallet, WalletError } from '../lib/adena'
import { createApi, type AppConfig } from '../lib/api'
import { Button, Pill } from './ui'

export function WalletButton() {
  const [cfg, setCfg] = useState<AppConfig | null>(null)
  const [address, setAddress] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    createApi()
      .config()
      .then(setCfg, () => setError('Bridge unreachable'))
  }, [])

  const wallet = useMemo(
    () => (cfg ? createWallet({ chainId: cfg.chainId, rpcUrl: cfg.rpcPublic, gas: cfg.gas ?? {} }) : null),
    [cfg],
  )

  // Adena may inject window.adena after the app starts.
  const [installed, setInstalled] = useState<boolean | null>(null)
  useEffect(() => {
    if (!wallet) return
    let tries = 0
    const check = () => {
      const ok = wallet.installed()
      if (ok || ++tries >= 10) {
        clearInterval(timer)
        setInstalled(ok)
      }
    }
    const timer = setInterval(check, 300)
    check()
    return () => clearInterval(timer)
  }, [wallet])

  useEffect(() => {
    if (!wallet || !installed) return
    let live = true
    wallet.account().then(
      (a) => live && setAddress(a?.address ?? null),
      () => {},
    )
    const off = wallet.onAccountChange(setAddress)
    return () => {
      live = false
      off()
    }
  }, [wallet, installed])

  if (installed === false) {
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

  if (address) {
    return (
      <Pill tone="ok" dot>
        <span className="font-mono" title={address}>
          {shortAddress(address)}
        </span>
      </Pill>
    )
  }

  const connect = async () => {
    if (!wallet) return
    setBusy(true)
    setError('')
    try {
      setAddress((await wallet.connect()).address)
    } catch (e) {
      setError(e instanceof WalletError ? e.message : 'Could not connect')
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="flex items-center gap-3">
      {error ? <span className="text-xs text-danger">{error}</span> : <Pill dot>Not connected</Pill>}
      <Button disabled={!wallet || !installed || busy} onClick={connect}>
        {busy ? 'Connecting…' : 'Connect Adena'}
      </Button>
    </div>
  )
}
