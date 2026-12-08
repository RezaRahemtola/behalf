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

export function createSession(
  creator: string,
  sessionKey: AnyKey,
  expiresAt: number | bigint,
  allowPaths: string[],
  spendLimit: string,
): MsgCreateSession {
  if (allowPaths.length === 0 || allowPaths.length > 8) throw new Error('a session needs 1 to 8 allow paths')
  return {
    type: '/auth.m_create_session',
    value: {
      creator,
      session_key: sessionKey,
      expires_at: String(expiresAt),
      allow_paths: [...allowPaths],
      spend_limit: coinsOrEmpty(spendLimit),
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
