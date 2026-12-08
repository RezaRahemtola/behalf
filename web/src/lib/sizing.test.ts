import { describe, expect, it } from 'vitest'
import type { AppConfig } from './api'
import { sessionLimit } from './sizing'

describe('sessionLimit', () => {
  it('covers fees and storage of the expected payments and approvals, with margin', () => {
    const cfg = { sessionSizing: { storageAuthorize: 370000, storageApproval: 410000, authorizeFee: 60000, marginPct: 20 } } as AppConfig
    // 20 × 0.43 + 2 × 0.47 = 9.54 GNOT, +20 % = 11.448, rounded up to 0.1
    expect(sessionLimit(cfg)).toBe(11_500_000n)
    expect(sessionLimit(cfg, 1)).toBe(1_100_000n)
    expect(sessionLimit(null)).toBe(5_000_000n)
  })
})
