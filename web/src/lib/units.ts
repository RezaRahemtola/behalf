// ugnot amounts are decimal strings on the wire and bigint in math; GNOT has
// exactly 6 decimals. No floats anywhere.

export const UGNOT_PER_GNOT = 1_000_000n
export const INT64_MAX = 9223372036854775807n

const GNOT_RE = /^(\d+)(?:\.(\d{1,6}))?$/

// toUgnot parses a non-negative GNOT amount ("1", "1.5", "0.000001") into
// ugnot; null for anything else, more than 6 decimals, or above int64.
export function toUgnot(gnot: string): bigint | null {
  const m = GNOT_RE.exec(gnot.trim())
  if (!m) return null
  const whole = BigInt(m[1]!)
  const frac = BigInt((m[2] ?? '').padEnd(6, '0'))
  const v = whole * UGNOT_PER_GNOT + frac
  return v > INT64_MAX ? null : v
}

// parseUgnot accepts a canonical non-negative integer string within int64.
export function parseUgnot(s: string): bigint | null {
  if (!/^(0|[1-9]\d*)$/.test(s)) return null
  const v = BigInt(s)
  return v > INT64_MAX ? null : v
}

// toGnot formats ugnot like r/behalf: no trailing zeros, no decimal point for
// whole amounts.
export function toGnot(ugnot: bigint | number | string): string {
  let v = BigInt(ugnot)
  const neg = v < 0n
  if (neg) v = -v
  let s = (v / UGNOT_PER_GNOT).toString()
  const f = v % UGNOT_PER_GNOT
  if (f !== 0n) s += '.' + f.toString().padStart(6, '0').replace(/0+$/, '')
  return neg ? '-' + s : s
}

export function coins(ugnot: bigint): string {
  return ugnot.toString() + 'ugnot'
}

// toGnot2 is toGnot with at least 2 decimals, for amounts in tables and stat rows.
export function toGnot2(ugnot: bigint | number | string): string {
  const s = toGnot(ugnot)
  const [whole, frac = ''] = s.split('.')
  return whole + '.' + frac.padEnd(2, '0')
}
