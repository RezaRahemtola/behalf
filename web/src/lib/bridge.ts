import { shortAddress } from './address'
import { ApiError, type Api, type AppConfig, type BridgeAgent } from './api'
import { sessionAllowPaths } from './owner'
import { parsePubKey, type AnyKey } from './pubkey'

// Bridge agents: the bridge draws the key, the owner registers it as a
// session in the OpenGrant tx, then the bridge binds the agent to it.

// BridgeKey is the key a grant to a bridge agent names. any is unset when
// the owner's live session is reused (no create_session).
export interface BridgeKey {
  agent: string
  label: string
  address: string
  any?: AnyKey
  spendLimit: bigint // ugnot
  expiresAt: number
  reuse: boolean
  preparedAt: number // ms; a fresh key is drawn again past KEY_MAX_AGE_MS
}

// KEY_MAX_AGE_MS: older keys are drawn again before signing, well inside the
// bridge's 30 minutes for an unsigned key.
export const KEY_MAX_AGE_MS = 10 * 60_000

// BRIDGE_TTL_MARGIN keeps a bridge key's expiry inside the bridge's maximum
// despite clock skew between the browser and the chain.
export const BRIDGE_TTL_MARGIN = 600

// bridgeExpiry is the end of a fresh bridge key (and of its grant).
export function bridgeExpiry(maxTtlSeconds: number | undefined, nowSeconds = Math.floor(Date.now() / 1000)): number {
  return nowSeconds + (maxTtlSeconds ?? 86_400) - BRIDGE_TTL_MARGIN
}

// ownerPicksEnd: owner may bind a for longer than everyone else (the
// bridge's demo owners), so the wizard lets them pick the grant's end.
export function ownerPicksEnd(a: BridgeAgent | undefined, owner: string): boolean {
  return !!a?.ownerMaxTtlSeconds && !!a.owners?.includes(owner)
}

// bridgeTtlFor is the longest key a takes from owner, in seconds.
export function bridgeTtlFor(a: BridgeAgent | undefined, owner: string): number | undefined {
  return ownerPicksEnd(a, owner) ? a!.ownerMaxTtlSeconds : a?.maxTtlSeconds
}

// bridgeAgentOf is the bridge agent holding key address, if any.
export function bridgeAgentOf(cfg: AppConfig | null | undefined, address: string): BridgeAgent | undefined {
  return cfg?.bridgeAgents?.find((a) => a.address === address || a.keys?.includes(address))
}

export function stale(k: BridgeKey, nowMs = Date.now()): boolean {
  return !k.reuse && nowMs - k.preparedAt > KEY_MAX_AGE_MS
}

export const MAX_SESSIONS = 16

const ugnot = (c: string) => BigInt(/^(\d+)ugnot$/.exec(c)?.[1] ?? '0')

// bridgeKey reuses owner's live session of the agent, or asks the bridge
// for a fresh key expiring at expires. The bridge's answer is checked
// against what the app itself would sign. replaces is the unsigned key this
// draw supersedes: the bridge drops it, so redraws never fill the per-IP cap.
export async function bridgeKey(api: Api, cfg: AppConfig, agent: string, owner: string, expires?: number, replaces?: BridgeKey | null): Promise<BridgeKey> {
  const fresh = await api.config()
  const a = fresh.bridgeAgents?.find((x) => x.name === agent)
  if (!a) throw new Error('This bridge no longer runs that agent.')
  const held = a.perOwner ? (a.keys ?? []) : a.bound && a.master === owner && a.address ? [a.address] : []
  if (held.length > 0) {
    const { sessions } = await api.sessions(owner)
    const s = sessions.find((x) => held.includes(x.address) && !x.expired)
    if (s) return { agent, label: a.label, address: s.address, spendLimit: ugnot(s.spendLimit), expiresAt: s.expiresAt, reuse: true, preparedAt: Date.now() }
  }
  expires ??= bridgeExpiry(a.maxTtlSeconds)
  const old = replaces && !replaces.reuse && replaces.agent === agent ? replaces.address : undefined
  const p = await api.prepareSession(agent, owner, expires, old)
  const pk = parsePubKey(p.pubkey)
  const paths = sessionAllowPaths(cfg)
  if (
    p.agent !== agent || p.master !== owner || pk.address !== p.address || pk.any.value !== p.any.value || p.any.type_url !== pk.any.type_url ||
    p.expiresAt !== expires || p.allowPaths.length !== paths.length || p.allowPaths.some((x, i) => x !== paths[i]) || !/^[1-9]\d*ugnot$/.test(p.spendLimit)
  ) {
    throw new Error('Bridge returned a key with different terms. Nothing signed.')
  }
  return { agent, label: a.label, address: p.address, any: pk.any, spendLimit: ugnot(p.spendLimit), expiresAt: p.expiresAt, reuse: false, preparedAt: Date.now() }
}

// bridgeError says why the bridge refused a key.
export function bridgeError(e: unknown, owner: string): string {
  if (e instanceof ApiError) {
    const m = /bound to (g1[0-9a-z]+)/.exec(e.message)?.[1]
    switch (e.code) {
      case 'bound':
        return m === owner
          ? 'This agent already holds an active key of yours. Revoke it under Keys first.'
          : `In use by ${m ? shortAddress(m) : 'another owner'}. Pick another agent.`
      case 'session_limit':
        return `${MAX_SESSIONS} of ${MAX_SESSIONS} session keys used. Revoke an expired one under Keys.`
      case 'no_pending':
        return 'The bridge lost this key. Draw a new one.'
      case 'unknown_agent':
        return 'This bridge no longer runs that agent.'
      case 'not_allowed':
        return 'This agent takes keys from its listed owners only. Pick another agent.'
      case 'busy':
        return 'Too many unsigned keys for this agent. Retry in a few minutes.'
      case 'rate_limited':
        return 'Rate limited. Retry in a minute.'
    }
    if (e.status >= 500 || e.status === 0) return 'Bridge unreachable. Retry in a moment.'
    return e.message
  }
  return e instanceof Error ? e.message : String(e)
}

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms))

// commitBridge binds the agent once the bridge sees the session on chain,
// retrying for about ms.
export async function commitBridge(api: Api, agent: string, address: string, ms = 10_000, every = 1_500): Promise<BridgeAgent> {
  const end = Date.now() + ms
  for (;;) {
    try {
      return await api.commitSession(agent, address)
    } catch (e) {
      const retry = e instanceof ApiError && (e.code === 'not_on_chain' || e.status === 429 || e.status >= 500)
      if (!retry || Date.now() + every > end) throw e
    }
    await sleep(every)
  }
}
