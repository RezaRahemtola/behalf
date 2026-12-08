import { bech32 } from '@scure/base'
import { ripemd160 } from '@noble/hashes/legacy.js'
import { sha256 } from '@noble/hashes/sha2.js'

// isAddress mirrors gno's address.IsValid: bech32 (any case, not mixed) with
// prefix "g" decoding to 20 bytes.
export function isAddress(s: string): boolean {
  try {
    const d = bech32.decode(s as `${string}1${string}`, false)
    return d.prefix === 'g' && bech32.fromWords(d.words).length === 20
  } catch {
    return false
  }
}

// addressFromPk is tm2's secp256k1 address: bech32("g", ripemd160(sha256(pk33))).
export function addressFromPk(pk33: Uint8Array): string {
  return bech32.encode('g', bech32.toWords(ripemd160(sha256(pk33))), false)
}

export function shortAddress(a: string): string {
  return a.length > 14 ? a.slice(0, 8) + '…' + a.slice(-4) : a
}
