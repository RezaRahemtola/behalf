// AP2 binding input: the mandate hash and verifier key as typed, or pasted
// out of clients/ap2 `issue` JSON ({mandateHash, verifierKey, ...}); any other
// content of the JSON is ignored.

export const HEX64 = /^[0-9a-f]{64}$/

export interface AP2Fields {
  mandateHash: string
  verifierKey: string
}

export function fromIssueJson(text: string): AP2Fields | null {
  let v: unknown
  try {
    v = JSON.parse(text)
  } catch {
    return null
  }
  if (v === null || typeof v !== 'object' || Array.isArray(v)) return null
  const o = v as Record<string, unknown>
  const s = (x: unknown) => (typeof x === 'string' ? x.trim() : '')
  const out = { mandateHash: s(o.mandateHash), verifierKey: s(o.verifierKey) }
  return out.mandateHash || out.verifierKey ? out : null
}

export function ap2Errors(f: AP2Fields): Partial<Record<keyof AP2Fields, string>> {
  const e: Partial<Record<keyof AP2Fields, string>> = {}
  if (!HEX64.test(f.mandateHash)) e.mandateHash = 'Must be 64 lowercase hex characters.'
  if (!HEX64.test(f.verifierKey)) e.verifierKey = 'Must be 64 lowercase hex characters.'
  return e
}
