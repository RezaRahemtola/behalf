import type { AnyKey } from './pubkey'

// A session grant opened without its session key (two-step fallback); the
// grant page resumes from it.
export interface PendingSession {
  key: AnyKey
  address: string
  expires: number
  limit: string // ugnot
  bridgeAgent?: string // a bridge agent: committed after the session tx
}

const KEY = 'behalf.pendingSession.'

export function savePending(grant: string, p: PendingSession): void {
  try {
    localStorage.setItem(KEY + grant, JSON.stringify(p))
  } catch {
    // storage unavailable: the grant page asks for the key again
  }
}

export function loadPending(grant: string): PendingSession | null {
  try {
    const v = JSON.parse(localStorage.getItem(KEY + grant) ?? 'null') as PendingSession | null
    return v && typeof v.address === 'string' && v.key?.type_url ? v : null
  } catch {
    return null
  }
}

export function clearPending(grant: string): void {
  try {
    localStorage.removeItem(KEY + grant)
  } catch {
    // storage unavailable
  }
}
