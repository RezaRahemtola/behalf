import { shortAddress } from './address'
import type { GasEntry, GasKey } from './api'
import { signerOf, type Msg } from './msgs'

// Hand-written typings of the injected window.adena API (Adena 1.23), only
// the calls Behalf uses; see docs/research/adena-sessions.md.

export const ADENA_INSTALL_URL = 'https://adena.app/'

export interface AdenaResponse<T = unknown> {
  code: number
  status: 'success' | 'failure'
  type: string
  message: string
  data: T
}

export interface AdenaAccount {
  address: string
  chainId: string
  status?: string
  public_key?: { '@type': string; value: string } | null
}

export interface NetworkInfo {
  chainId: string
  rpcUrl: string
}

export interface DoContractTx {
  messages: Msg[]
  gasFee: number
  gasWanted: number
  memo?: string
  networkInfo: NetworkInfo
  // Not in Adena's docs: without it Adena 1.23 broadcasts sync and answers
  // after CheckTx, with no height and no return value.
  commit?: boolean
}

export interface AdenaApi {
  AddEstablish(name: string): Promise<AdenaResponse>
  GetAccount(): Promise<AdenaResponse<AdenaAccount>>
  AddNetwork(n: { chainId: string; chainName: string; rpcUrl: string }): Promise<AdenaResponse>
  SwitchNetwork(chainId: string): Promise<AdenaResponse>
  DoContract(tx: DoContractTx, opts?: { isVisibleResult?: boolean }): Promise<AdenaResponse<unknown>>
  On(event: 'changedAccount' | 'changedNetwork', cb: (v: unknown) => void): void
}

declare global {
  interface Window {
    adena?: AdenaApi
  }
}

export type WalletErrorKind =
  | 'missing' // no extension
  | 'rejected' // the user declined in the popup
  | 'wrong_account' // the connected account is not the required signer
  | 'not_connected'
  | 'locked'
  | 'busy' // another request is waiting in Adena
  | 'failed' // the tx reached the chain and failed
  | 'other'

export class WalletError extends Error {
  readonly kind: WalletErrorKind
  readonly type: string // Adena response type, '' when raised by the app
  readonly log: string // chain log of a failed tx
  readonly hash: string
  constructor(kind: WalletErrorKind, message: string, opts: { type?: string; log?: string; hash?: string } = {}) {
    super(message)
    this.kind = kind
    this.type = opts.type ?? ''
    this.log = opts.log ?? ''
    this.hash = opts.hash ?? ''
  }
}

const REJECTED = new Set(['TRANSACTION_REJECTED', 'SIGN_REJECTED', 'CONNECTION_REJECTED', 'SWITCH_NETWORK_REJECTED', 'ADD_NETWORK_REJECTED'])
const NOT_CONNECTED = new Set(['NOT_CONNECTED', 'NO_ACCOUNT', 'NOT_INITIALIZED'])
const FAILED = new Set(['TRANSACTION_FAILED', 'SIGN_FAILED'])

function errorOf(r: AdenaResponse<unknown>, log = '', hash = ''): WalletError {
  const t = r.type ?? ''
  const msg = r.message || t || 'Adena error'
  if (REJECTED.has(t)) return new WalletError('rejected', 'Declined in Adena', { type: t })
  if (NOT_CONNECTED.has(t)) return new WalletError('not_connected', 'Connect Adena first', { type: t })
  if (t === 'WALLET_LOCKED') return new WalletError('locked', 'Unlock Adena first', { type: t })
  if (t === 'UNRESOLVED_TRANSACTION_EXISTS') return new WalletError('busy', 'Finish the pending request in Adena first', { type: t })
  if (FAILED.has(t)) return new WalletError('failed', log || msg, { type: t, log: log || msg, hash })
  return new WalletError('other', msg, { type: t })
}

// SignedTx is a tx Adena sent; height is 0 when Adena answered before its
// block. value is the first return value of the first message when Adena
// exposes the result data.
export interface SignedTx {
  hash: string
  height: number
  gasUsed: number
  value: string | undefined
  raw: unknown
}

type Obj = Record<string, unknown>
const obj = (v: unknown): Obj => (v !== null && typeof v === 'object' ? (v as Obj) : {})
const str = (v: unknown) => (typeof v === 'string' ? v : '')
const num = (v: unknown) => (typeof v === 'number' ? v : typeof v === 'string' && /^\d+$/.test(v) ? Number(v) : 0)

function deliverTx(data: unknown): Obj {
  const d = obj(data)
  return obj(d.deliverTx ?? d.deliver_tx ?? d.DeliverTx)
}

function responseBase(dt: Obj): Obj {
  return obj(dt.ResponseBase ?? dt.response_base ?? dt)
}

function decodeBase64(s: string): string {
  try {
    return new TextDecoder().decode(Uint8Array.from(atob(s), (c) => c.charCodeAt(0)))
  } catch {
    return ''
  }
}

// firstResult parses the VM's "(<literal> <type>)" output; strings are
// unquoted.
export function firstResult(out: string): string | undefined {
  const line = out.split('\n').find((l) => l.startsWith('('))
  if (!line) return undefined
  const m = /^\((.*) ([A-Za-z0-9_.[\]*]+)\)$/.exec(line.trim())
  if (!m) return undefined
  const lit = m[1]!
  if (m[2] === 'string') {
    try {
      return JSON.parse(lit) as string
    } catch {
      return undefined
    }
  }
  return lit
}

export function parseTx(data: unknown): SignedTx {
  const d = obj(data)
  const rb = responseBase(deliverTx(data))
  const out = str(rb.Data ?? rb.data)
  return {
    hash: str(d.hash ?? d.txHash),
    height: num(d.height),
    gasUsed: num(deliverTx(data).GasUsed ?? deliverTx(data).gas_used),
    value: out ? firstResult(decodeBase64(out)) : undefined,
    raw: data,
  }
}

function failureLog(data: unknown): string {
  const rb = responseBase(deliverTx(data))
  const check = responseBase(obj(obj(data).checkTx ?? obj(data).check_tx))
  return str(rb.Log ?? rb.log) || str(check.Log ?? check.log) || str(obj(data).log)
}

export interface WalletEnv {
  chainId: string
  chainName?: string
  rpcUrl: string
  gas: Partial<Record<GasKey, GasEntry>>
  adena?: () => AdenaApi | undefined
}

export interface SignOpts {
  signer: string
  gasKey: GasKey | GasKey[] // several keys add up, for multi-message txs
  memo?: string
}

export function createWallet(env: WalletEnv) {
  const get = env.adena ?? (() => (typeof window === 'undefined' ? undefined : window.adena))
  const accountListeners = new Set<(address: string | null) => void>()
  const networkListeners = new Set<(chainId: string) => void>()
  let hooked: AdenaApi | undefined
  // Adena sends no changedAccount to a site the new account never connected
  // to: every read reports a change it did not announce.
  let last: string | null | undefined
  const seen = (address: string | null) => {
    if (last !== undefined && address !== last) accountListeners.forEach((l) => l(address))
    last = address
  }

  function need(): AdenaApi {
    const a = get()
    if (!a) throw new WalletError('missing', 'Install Adena')
    return a
  }

  function hook(a: AdenaApi) {
    if (hooked === a) return
    hooked = a
    a.On('changedAccount', (v) => {
      const addr = typeof v === 'string' && v !== '' ? v : str(obj(v).address) || null
      last = addr
      accountListeners.forEach((l) => l(addr))
    })
    a.On('changedNetwork', (v) => {
      const id = typeof v === 'string' ? v : str(obj(v).chainId)
      networkListeners.forEach((l) => l(id))
    })
  }

  async function account(): Promise<AdenaAccount | null> {
    const a = need()
    const r = await a.GetAccount()
    if (r.status === 'success' && r.data?.address) {
      seen(r.data.address)
      return r.data
    }
    if (NOT_CONNECTED.has(r.type)) {
      seen(null)
      return null
    }
    throw errorOf(r)
  }

  return {
    installed: () => get() !== undefined,

    // connect asks for the site connection, adds and selects the app's
    // network; an existing network or an already selected one is fine.
    async connect(): Promise<AdenaAccount> {
      const a = need()
      let r = await a.AddEstablish('Behalf')
      if (r.status !== 'success' && r.type !== 'ALREADY_CONNECTED') throw errorOf(r)
      r = await a.AddNetwork({ chainId: env.chainId, chainName: env.chainName ?? 'Behalf ' + env.chainId, rpcUrl: env.rpcUrl })
      if (r.status !== 'success' && r.type !== 'NETWORK_ALREADY_EXISTS') throw errorOf(r)
      r = await a.SwitchNetwork(env.chainId)
      if (r.status !== 'success' && r.type !== 'REDUNDANT_CHANGE_REQUEST') throw errorOf(r)
      hook(a)
      const acct = await account()
      if (!acct) throw new WalletError('not_connected', 'Connect Adena first')
      return acct
    },

    account,

    onAccountChange(cb: (address: string | null) => void): () => void {
      const a = get()
      if (a) hook(a)
      accountListeners.add(cb)
      return () => accountListeners.delete(cb)
    },

    onNetworkChange(cb: (chainId: string) => void): () => void {
      const a = get()
      if (a) hook(a)
      networkListeners.add(cb)
      return () => networkListeners.delete(cb)
    },

    // sign sends msgs in one tx after checking that Adena's current account
    // is the signer every message names; networkInfo pins chain and RPC
    // whatever network the wallet shows.
    async sign(msgs: Msg[], opts: SignOpts): Promise<SignedTx> {
      if (msgs.length === 0) throw new Error('no messages')
      for (const m of msgs) {
        if (signerOf(m) !== opts.signer) throw new Error(`message ${m.type} is not signed by ${opts.signer}`)
      }
      const keys = Array.isArray(opts.gasKey) ? opts.gasKey : [opts.gasKey]
      let gasWanted = 0
      let gasFee = 0
      for (const k of keys) {
        const g = env.gas[k]
        if (!g) throw new Error('no gas entry for ' + k)
        gasWanted += g.wanted
        gasFee += g.fee
      }
      const a = need()
      const acct = await account()
      if (!acct) throw new WalletError('not_connected', 'Connect Adena first')
      if (acct.address !== opts.signer) {
        throw new WalletError('wrong_account', `Switch Adena to ${shortAddress(opts.signer)}`)
      }
      const r = await a.DoContract(
        { messages: msgs, gasFee, gasWanted, memo: opts.memo ?? '', networkInfo: { chainId: env.chainId, rpcUrl: env.rpcUrl }, commit: true },
        { isVisibleResult: false },
      )
      if (r.status !== 'success') throw errorOf(r, failureLog(r.data), str(obj(r.data).hash))
      const rb = responseBase(deliverTx(r.data))
      const err = rb.Error ?? rb.error
      if (err !== undefined && err !== null && err !== '') {
        const log = failureLog(r.data) || 'transaction failed'
        throw new WalletError('failed', log, { type: r.type, log, hash: str(obj(r.data).hash) })
      }
      return parseTx(r.data)
    },
  }
}

export type Wallet = ReturnType<typeof createWallet>
