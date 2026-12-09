import type { Api, Grant, GrantRef } from './api'

export type GrantStatus = 'active' | 'expired' | 'revoked'

export function grantStatus(g: Grant, nowSeconds = Math.floor(Date.now() / 1000)): GrantStatus {
  if (g.revoked) return 'revoked'
  if (g.expires > 0 && nowSeconds >= g.expires) return 'expired'
  return 'active'
}

export const statusLabel = { active: 'Active', expired: 'Ended', revoked: 'Revoked' } as const

// holdLabel names a payment's hold state.
export const holdLabel = { held: 'Held', captured: 'Paid', voided: 'Voided', reclaimed: 'Reclaimed' } as const

export interface RootGrant {
  grant: Grant
  descendants: number
}

// loadRoots reads every root grant of owner, newest first.
export async function loadRoots(api: Api, owner: string): Promise<RootGrant[]> {
  const { grants } = await api.grants(owner)
  const roots = grants.filter((r) => r.depth === 0)
  const read = await Promise.all(roots.map((r) => api.grant(r.id)))
  const out: RootGrant[] = []
  read.forEach((g, i) => {
    if (!g) return
    const id = roots[i]!.id
    out.push({ grant: g, descendants: grants.filter((r: GrantRef) => r.root === id && r.depth > 0).length })
  })
  return out.sort((a, b) => b.grant.id - a.grant.id)
}

export interface GrantNode {
  grant: Grant
  children: GrantNode[]
}

// loadTree reads a grant's descendants (the realm caps depth at 4 and
// children at 16 per grant).
export async function loadTree(api: Api, g: Grant, depth = 0): Promise<GrantNode> {
  if (depth >= 4 || g.children.length === 0) return { grant: g, children: [] }
  const kids = await Promise.all(g.children.map((id) => api.grant(id)))
  const nodes = await Promise.all(kids.filter((k): k is Grant => k !== null).map((k) => loadTree(api, k, depth + 1)))
  return { grant: g, children: nodes }
}

export function countNodes(n: GrantNode): number {
  return n.children.reduce((s, c) => s + 1 + countNodes(c), 0)
}

// grantIds is the set of owner's grant ids listed now.
export async function grantIds(api: Api, owner: string): Promise<Set<string>> {
  const { grants } = await api.grants(owner)
  return new Set(grants.map((g) => g.id))
}

// findNewGrant returns a root grant of owner for agent that is not in known.
export async function findNewGrant(api: Api, owner: string, known: Set<string>, agent: string): Promise<string | null> {
  const { grants } = await api.grants(owner)
  for (const r of grants) {
    if (r.depth !== 0 || known.has(r.id)) continue
    const g = await api.grant(r.id)
    if (g && g.owner === owner && g.agent === agent) return r.id
  }
  return null
}

// otherGrantsOfAgent lists owner's active grants other than id whose agent
// is agent.
export async function otherGrantsOfAgent(api: Api, owner: string, agent: string, id: number): Promise<number[]> {
  const { grants } = await api.grants(owner)
  const read = await Promise.all(grants.filter((r) => r.id !== String(id)).map((r) => api.grant(r.id)))
  return read.filter((g): g is Grant => g !== null && g.agent === agent && grantStatus(g) === 'active').map((g) => g.id)
}
