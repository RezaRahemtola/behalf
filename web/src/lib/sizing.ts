import type { AppConfig } from './api'
import { toGnot } from './units'

// A session key's SpendLimit pays everything the key does itself: network
// fees, storage deposits (never refunded) and anything it sends directly.
// Grant payments are not part of it.

export const DEFAULT_PAYMENTS = 20

// sessionLimit sizes the limit for `payments` holds plus one approval
// request per 10 of them, with the bridge's margin, rounded up to 0.1 GNOT.
export function sessionLimit(cfg: AppConfig | null, payments = DEFAULT_PAYMENTS): bigint {
  const z = cfg?.sessionSizing
  if (!z) return 5_000_000n
  const approvals = Math.max(1, Math.ceil(payments / 10))
  const base = BigInt(payments) * BigInt(z.storageAuthorize + z.authorizeFee) + BigInt(approvals) * BigInt(z.storageApproval + z.authorizeFee)
  const total = base + (base * BigInt(z.marginPct)) / 100n
  return ((total + 99_999n) / 100_000n) * 100_000n
}

export function sessionLimitGnot(cfg: AppConfig | null): string {
  return toGnot(sessionLimit(cfg))
}

export const storagePerPayment = (cfg: AppConfig | null) => toGnot(BigInt(cfg?.sessionSizing?.storageAuthorize ?? 370_000))
