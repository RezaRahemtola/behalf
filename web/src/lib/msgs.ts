import type { AnyKey } from './pubkey'

// Adena DoContract message shapes (docs/research/adena-sessions.md). Field
// names are the amino JSON names; testdata/msgs.golden.json pins them and the
// bridge decodes the same file (bridge/internal/chain/golden_test.go).

export interface MsgCall {
  type: '/vm.m_call'
  value: { caller: string; send: string; pkg_path: string; func: string; args: string[] }
}

export interface MsgCreateSession {
  type: '/auth.m_create_session'
  value: { creator: string; session_key: AnyKey; expires_at: string; allow_paths: string[]; spend_limit: string }
}

export interface MsgRevokeSession {
  type: '/auth.m_revoke_session'
  value: { creator: string; session_key: AnyKey }
}

export type Msg = MsgCall | MsgCreateSession | MsgRevokeSession

const UGNOT = /^(0|[1-9]\d*)ugnot$/

function coinsOrEmpty(c: string | undefined): string {
  if (c === undefined || c === '') return ''
  if (!UGNOT.test(c)) throw new Error('coins must look like 1000ugnot: ' + c)
  return c
}

// mCall args are passed as strings; the VM converts them to the function's
// parameter types.
export function mCall(caller: string, pkg: string, fn: string, args: Array<string | number | bigint>, send?: string): MsgCall {
  return {
    type: '/vm.m_call',
    value: { caller, send: coinsOrEmpty(send), pkg_path: pkg, func: fn, args: args.map(String) },
  }
}

// MAX_SESSION_SECONDS caps a session's lifetime (the chain allows ~4 years).
export const MAX_SESSION_SECONDS = 90 * 86400

export interface SessionScope {
  namespace: string // the Behalf deployment's namespace: allow paths stay under gno.land/r/<namespace>
  nowSeconds?: number
}

const SPEND_LIMIT = /^[1-9]\d*ugnot$/

// inScope says whether allow path p stays under the namespace's realms:
// the namespace root itself or a clean path below it.
function inScope(p: string, namespace: string): boolean {
  const root = 'vm/exec:gno.land/r/' + namespace
  if (p === root) return true
  if (!p.startsWith(root + '/')) return false
  const rest = p.slice(root.length + 1)
  return /^[a-z0-9_./-]+$/.test(rest) && !rest.split('/').some((seg) => seg === '' || seg === '..')
}

// behalfScoped says whether a session's allow paths all stay under the
// namespace's realms. No paths means unrestricted on chain, so not scoped.
export function behalfScoped(allowPaths: string[], namespace: string): boolean {
  return allowPaths.length > 0 && allowPaths.every((p) => inScope(p, namespace))
}

// createSession only builds sessions confined to vm/exec under the
// namespace's realms, with a positive ugnot spend limit and an expiry within
// MAX_SESSION_SECONDS.
export function createSession(
  creator: string,
  sessionKey: AnyKey,
  expiresAt: number | bigint,
  allowPaths: string[],
  spendLimit: string,
  scope: SessionScope,
): MsgCreateSession {
  if (!/^g1[0-9a-z]+$/.test(scope.namespace)) throw new Error('invalid namespace ' + scope.namespace)
  if (allowPaths.length === 0 || allowPaths.length > 8) throw new Error('a session needs 1 to 8 allow paths')
  const root = 'vm/exec:gno.land/r/' + scope.namespace
  for (const p of allowPaths) {
    if (!inScope(p, scope.namespace)) throw new Error('allow path outside ' + root + ': ' + p)
  }
  if (!SPEND_LIMIT.test(spendLimit)) throw new Error('spend limit must be a positive ugnot amount: ' + spendLimit)
  const now = BigInt(scope.nowSeconds ?? Math.floor(Date.now() / 1000))
  const exp = BigInt(expiresAt)
  if (exp <= now || exp > now + BigInt(MAX_SESSION_SECONDS)) {
    throw new Error('session expiry must be in the future and at most 90 days away')
  }
  return {
    type: '/auth.m_create_session',
    value: {
      creator,
      session_key: sessionKey,
      expires_at: exp.toString(),
      allow_paths: [...allowPaths],
      spend_limit: spendLimit,
    },
  }
}

export function revokeSession(creator: string, sessionKey: AnyKey): MsgRevokeSession {
  return { type: '/auth.m_revoke_session', value: { creator, session_key: sessionKey } }
}

// signerOf is the account that must sign msg.
export function signerOf(m: Msg): string {
  return m.type === '/vm.m_call' ? m.value.caller : m.value.creator
}
