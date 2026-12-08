import type { Rules } from './rules'

// Port of gno/p/policy Narrow: same checks, order and error strings. The
// realm sets an unset child expires to the parent's before calling it
// (inheritExpires).

export function narrow(parent: Rules, child: Rules): string | null {
  const err = (reason: string) => 'policy: narrow: ' + reason
  if (parent.subMax === 0n) return err('delegation not allowed')
  if (child.budget > parent.subMax) return err('budget exceeds parent sub_max')
  const allowed = new Set(parent.payees)
  for (const p of child.payees) {
    if (!allowed.has(p)) return err('payee not allowed by parent: ' + p)
  }
  const pull = new Set(parent.charge)
  for (const p of child.charge) {
    if (!pull.has(p)) return err('charge payee not allowed by parent: ' + p)
  }
  if (parent.max > 0n && (child.max === 0n || child.max > parent.max)) return err('max exceeds parent max')
  if (parent.expires > 0n && child.expires > parent.expires) return err('expires after parent expires')
  if (child.subMax > parent.subMax) return err('sub_max exceeds parent sub_max')
  return null
}

export function inheritExpires(parent: Rules, child: Rules): Rules {
  return child.expires === 0n ? { ...child, expires: parent.expires } : child
}
