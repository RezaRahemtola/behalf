import { base64, bech32 } from '@scure/base'
import { addressFromPk } from './address'

export const SECP256K1_TYPE_URL = '/tm.PubKeySecp256k1'

// Any is the session_key form Adena and the auth module take: value is the
// protobuf of {key} for /tm.PubKeySecp256k1, base64(0x0a 0x21 || pk33).
export interface AnyKey {
  type_url: string
  value: string
}

export interface PubKey {
  pk33: Uint8Array
  any: AnyKey
  address: string
}

const TYPE_BYTES = new TextEncoder().encode(SECP256K1_TYPE_URL)
// gpub1… is bech32 of the amino Any: 0x0a len(type_url) type_url 0x12 0x23 0x0a 0x21 pk33.
const GPUB_PREFIX = Uint8Array.from([0x0a, TYPE_BYTES.length, ...TYPE_BYTES, 0x12, 0x23, 0x0a, 0x21])

function fromPk33(pk33: Uint8Array): PubKey {
  if (pk33.length !== 33 || (pk33[0] !== 0x02 && pk33[0] !== 0x03)) {
    throw new Error('not a compressed secp256k1 public key')
  }
  const value = new Uint8Array(35)
  value.set([0x0a, 0x21])
  value.set(pk33, 2)
  return { pk33, any: { type_url: SECP256K1_TYPE_URL, value: base64.encode(value) }, address: addressFromPk(pk33) }
}

// parsePubKey accepts a gpub1… bech32 key (gnokey list) or the base64 of a
// 33-byte compressed secp256k1 key (Adena's public_key.value).
export function parsePubKey(input: string): PubKey {
  const s = input.trim()
  if (s.toLowerCase().startsWith('gpub1')) {
    let bz: Uint8Array
    try {
      const d = bech32.decode(s as `${string}1${string}`, false)
      bz = bech32.fromWords(d.words)
    } catch {
      throw new Error('invalid gpub key')
    }
    if (bz.length !== GPUB_PREFIX.length + 33 || GPUB_PREFIX.some((b, i) => bz[i] !== b)) {
      throw new Error('gpub key is not secp256k1')
    }
    return fromPk33(bz.slice(GPUB_PREFIX.length))
  }
  let bz: Uint8Array
  try {
    bz = base64.decode(s)
  } catch {
    throw new Error('expected a gpub1… key or a base64 public key')
  }
  return fromPk33(bz)
}

// pubKeyFromAny inverts AnyKey (on-chain session keys from /api/sessions).
export function pubKeyFromAny(a: AnyKey): PubKey {
  if (a.type_url !== SECP256K1_TYPE_URL) throw new Error('unsupported key type ' + a.type_url)
  const v = base64.decode(a.value)
  if (v.length !== 35 || v[0] !== 0x0a || v[1] !== 0x21) throw new Error('malformed key')
  return fromPk33(v.slice(2))
}
