import type { AnyKey } from './pubkey'

// Typed client of behalfd's /api read endpoints (same origin only).

export interface GasEntry {
  wanted: number
  fee: number // ugnot
}

export type GasKey =
  | 'OpenGrant' | 'DelegateGrant' | 'RevokeGrant' | 'Withdraw' | 'Approve' | 'Reject'
  | 'BindAP2' | 'Reclaim' | 'CreateSession' | 'RevokeSession'

export interface RealmAgent {
  name: string
  realm: string
  paid: boolean
}

export interface AppConfig {
  chainId: string
  rpcPublic: string
  gnoweb: string
  escrow: string
  agentsRealm: string
  namespace: string
  gas: Record<GasKey, GasEntry>
  agents?: RealmAgent[]
  sessionSizing?: { storageAuthorize: number; storageApproval: number; authorizeFee: number; marginPct: number }
}

export interface GrantRef {
  id: string
  root: string
  parent: string
  depth: number
}

// Grant is r/behalf GetGrant JSON plus free (root deposit - paid - held).
export interface Grant {
  id: number
  owner: string
  agent: string
  keyType: 'session' | 'account'
  approver: string
  parent: number
  root: number
  rules: string
  spent: number
  periodSpent: number
  periodCount: number
  deposit: number
  paid: number
  held: number
  revoked: boolean
  children: number[]
  expires: number
  ap2Mandate: string
  ap2Verifier: string
  ap2Live: string
  free: number
}

export interface Hold {
  id: string
  grant: number
  payee: string
  amount: number
  paymentId: string
  deadline: number
  ref: string
  state: 'held' | 'captured' | 'voided' | 'reclaimed'
  at: number
}

export interface HoldEntry {
  key: string
  grant: string
  payee: string
  amount: string
  paymentId: string
  lastEvent: string
  height: number
  hold: Hold | null // null once settled and cleaned up
}

export interface Receipt {
  payment_id: string
  reference: string
  status: string
  amount: number
  payee: string
  grant: number
  iat: number
  psp_confirmation_id: string
}

export interface TaskStatus {
  id: string
  contextId: string
  status: { state: string; timestamp: string; message: string }
  metadata: {
    gno: { client: string; paymentId: string; deadline: number; payee: string; amount: number }
  }
}

export interface SessionInfo {
  address: string
  pubKey: AnyKey | null
  expiresAt: number
  expired: boolean
  spendLimit: string
  spendUsed: string
  allowPaths: string[]
  bridgeManaged: boolean
}

export interface TxRecord {
  hash: string
  height: number
  failed: boolean
  value?: string // first return value of the first message
}

export class ApiError extends Error {
  readonly status: number
  constructor(status: number, message: string) {
    super(message)
    this.status = status
  }
}

type Fetch = typeof fetch

const RETRIES_429 = 3

// get returns null for a {"gone":true} 404: the object is unknown, or was
// settled and cleaned up. A rate-limited read is retried after Retry-After
// (at most 5 s each).
async function get<T>(f: Fetch, path: string): Promise<T | null> {
  let r = await f(path, { headers: { Accept: 'application/json' }, credentials: 'same-origin' })
  for (let i = 0; r.status === 429 && i < RETRIES_429; i++) {
    const s = Number(r.headers.get('Retry-After'))
    await new Promise((ok) => setTimeout(ok, Math.min(Number.isFinite(s) && s > 0 ? s : 1, 5) * 1000))
    r = await f(path, { headers: { Accept: 'application/json' }, credentials: 'same-origin' })
  }
  let body: unknown = null
  try {
    body = await r.json()
  } catch {
    // non-JSON error page
  }
  if (r.status === 404 && (body as { gone?: boolean } | null)?.gone) return null
  if (!r.ok) {
    const msg = (body as { error?: string } | null)?.error ?? r.statusText
    throw new ApiError(r.status, msg)
  }
  return body as T
}

async function must<T>(p: Promise<T | null>, what: string): Promise<T> {
  const v = await p
  if (v === null) throw new ApiError(404, what + ' not found')
  return v
}

const q = encodeURIComponent

export function createApi(f: Fetch = (...a) => fetch(...a)) {
  return {
    config: () => must(get<AppConfig>(f, '/api/config'), 'config'),
    grants: (owner: string) => must(get<{ owner: string; height: number; grants: GrantRef[] }>(f, '/api/grants?owner=' + q(owner)), 'grants'),
    grant: (id: string | number) => get<Grant>(f, '/api/grants/' + q(String(id))),
    holds: (grant: string | number) => must(get<{ root: string; holds: HoldEntry[] }>(f, '/api/holds?grant=' + q(String(grant))), 'holds'),
    hold: (key: string) => get<Hold>(f, '/api/holds/' + key.split('/').map(q).join('/')),
    receipt: (key: string) => get<Receipt>(f, '/api/holds/' + key.split('/').map(q).join('/') + '/receipt'),
    task: (id: string) => get<TaskStatus>(f, '/api/tasks/' + q(id)),
    tx: (hash: string) => get<TxRecord>(f, '/api/txs?hash=' + q(hash)),
    sessions: (account: string) => must(get<{ account: string; sessions: SessionInfo[] }>(f, '/api/sessions?account=' + q(account)), 'sessions'),
  }
}

export type Api = ReturnType<typeof createApi>
