import { createContext, useCallback, useContext, useEffect, useMemo, useState, type ReactNode } from 'react'
import { createWallet, WalletError, type AdenaApi, type Wallet } from './lib/adena'
import { createApi, type Api, type AppConfig } from './lib/api'
import type { Ctx } from './lib/owner'

// App-wide config, read API and wallet state.

export interface WalletState {
  api: Api
  cfg: AppConfig | null
  cfgError: boolean
  wallet: Wallet | null
  installed: boolean | null // null while waiting for a late injection
  address: string | null
  locked: boolean // Adena answered WALLET_LOCKED; connect() asks it to unlock
  connecting: boolean
  connectError: string
  connect: () => Promise<void>
  // ctx is the owner-tx context of the connected account.
  ctx: Ctx | null
}

const WalletContext = createContext<WalletState | null>(null)

export function WalletProvider({
  children,
  api: apiIn,
  adena,
}: {
  children: ReactNode
  api?: Api
  adena?: () => AdenaApi | undefined
}) {
  const api = useMemo(() => apiIn ?? createApi(), [apiIn])
  const [cfg, setCfg] = useState<AppConfig | null>(null)
  const [cfgError, setCfgError] = useState(false)
  const [address, setAddress] = useState<string | null>(null)
  const [installed, setInstalled] = useState<boolean | null>(null)
  const [connecting, setConnecting] = useState(false)
  const [connectError, setConnectError] = useState('')
  const [locked, setLocked] = useState(false)

  useEffect(() => {
    api.config().then(setCfg, () => setCfgError(true))
  }, [api])

  const wallet = useMemo(
    () => (cfg ? createWallet({ chainId: cfg.chainId, rpcUrl: cfg.rpcPublic, gas: cfg.gas ?? {}, adena }) : null),
    [cfg, adena],
  )

  // Adena may inject window.adena after the app starts.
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
    const read = () =>
      wallet.account().then(
        (a) => {
          if (!live) return
          setAddress(a?.address ?? null)
          setLocked(false)
        },
        (e: unknown) => live && e instanceof WalletError && e.kind === 'locked' && setLocked(true),
      )
    void read()
    const off = wallet.onAccountChange(setAddress)
    // Coming back from the Adena popup or another tab: the account may have
    // changed, or Adena locked or unlocked, without an event.
    const recheck = () => {
      if (document.visibilityState === 'visible') void read()
    }
    window.addEventListener('focus', recheck)
    document.addEventListener('visibilitychange', recheck)
    return () => {
      live = false
      off()
      window.removeEventListener('focus', recheck)
      document.removeEventListener('visibilitychange', recheck)
    }
  }, [wallet, installed])

  const connect = useCallback(async () => {
    if (!wallet) return
    setConnecting(true)
    setConnectError('')
    try {
      setAddress((await wallet.connect()).address)
      setLocked(false)
    } catch (e) {
      setConnectError(e instanceof WalletError ? e.message : 'Couldn’t connect to Adena')
    } finally {
      setConnecting(false)
    }
  }, [wallet])

  const ctx = useMemo<Ctx | null>(
    () => (cfg && wallet && address ? { api, cfg, wallet, me: address } : null),
    [api, cfg, wallet, address],
  )

  const value = useMemo<WalletState>(
    () => ({ api, cfg, cfgError, wallet, installed, address, locked, connecting, connectError, connect, ctx }),
    [api, cfg, cfgError, wallet, installed, address, locked, connecting, connectError, connect, ctx],
  )
  return <WalletContext.Provider value={value}>{children}</WalletContext.Provider>
}

export function useWallet(): WalletState {
  const v = useContext(WalletContext)
  if (!v) throw new Error('useWallet outside WalletProvider')
  return v
}
