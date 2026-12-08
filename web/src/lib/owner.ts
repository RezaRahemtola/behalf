import { WalletError, type SignedTx, type Wallet } from './adena'
import type { Api, AppConfig, GasKey, Grant, SessionInfo } from './api'
import type { Agent, CheckedGrant } from './grantForm'
import { createSession, mCall, revokeSession, type Msg } from './msgs'
import type { AnyKey } from './pubkey'
import { expectTask, submitAndVerify, taskPending, txValueFrom, type TxOutcome, type Verdict } from './tx'
import { coins } from './units'

// Owner transactions: each Action carries the exact msgs it will sign and
// run() sends them through submitAndVerify, so success is only reported
// after the chain read shows the transition.

export interface Ctx {
  api: Api
  wallet: Pick<Wallet, 'sign'>
  cfg: AppConfig
  me: string
  nowSeconds?: () => number
}

export interface Action {
  msgs: Msg[]
  gas: GasKey[]
  fee: bigint // ugnot
  run: () => Promise<TxOutcome & { id?: string }>
}

const ok: Verdict = { ok: true }
const no = (reason: string): Verdict => ({ ok: false, reason })
const now = (c: Ctx) => (c.nowSeconds ?? (() => Math.floor(Date.now() / 1000)))()

function action(c: Ctx, msgs: Msg[], gas: GasKey[], plan: Omit<Parameters<typeof submitAndVerify>[0], 'send'>, id?: () => string | undefined): Action {
  const fee = gas.reduce((s, k) => s + BigInt(c.cfg.gas[k]?.fee ?? 0), 0n)
  return {
    msgs,
    gas,
    fee,
    run: async () => {
      const out = await submitAndVerify({ ...plan, send: async () => settle(c, await c.wallet.sign(msgs, { signer: c.me, gasKey: gas.length === 1 ? gas[0]! : gas })) })
      const v = id?.()
      return v === undefined ? out : { ...out, id: v }
    },
  }
}

const SETTLE_TRIES = 30
const SETTLE_MS = 1000

// settle waits for a tx the wallet returned before its block (no height:
// Adena broadcasts sync unless asked to commit) to be committed, so the
// chain reads after it see its effects.
export async function settle(c: Ctx, tx: SignedTx, ms = SETTLE_MS): Promise<SignedTx> {
  if (tx.height > 0 || !tx.hash) return tx
  for (let i = 0; i < SETTLE_TRIES; i++) {
    const r = await c.api.tx(tx.hash).catch(() => null)
    if (r) {
      if (r.failed) throw new WalletError('failed', 'The transaction failed on chain.', { hash: tx.hash })
      return { ...tx, height: r.height, value: tx.value ?? r.value }
    }
    await new Promise((res) => setTimeout(res, ms))
  }
  return tx
}

// returned resolves a call's uint64 return value: from the wallet, else
// from the node by tx hash.
async function returned(c: Ctx, tx: SignedTx): Promise<string | undefined> {
  if (tx.value !== undefined) return tx.value
  if (!tx.hash) return undefined
  return txValueFrom(c.api)(tx.hash)
}

export function sessionAllowPaths(cfg: AppConfig): string[] {
  return ['vm/exec:gno.land/r/' + cfg.namespace]
}

function liveSession(ss: SessionInfo[], address: string): SessionInfo | undefined {
  return ss.find((s) => s.address === address && !s.expired)
}

function sessionMsg(c: Ctx, key: AnyKey, expires: number, limit: bigint) {
  return createSession(c.me, key, expires, sessionAllowPaths(c.cfg), coins(limit), {
    namespace: c.cfg.namespace,
    nowSeconds: now(c),
  })
}

async function sessionPresent(c: Ctx, address: string): Promise<Verdict> {
  const { sessions } = await c.api.sessions(c.me)
  return liveSession(sessions, address) ? ok : no('the agent’s session key is not on chain')
}

// openGrant: OpenGrant(agent, keyType, constraints, approver, expires) with
// the deposit, plus the agent's session in the same tx when withSession.
export function openGrant(c: Ctx, g: CheckedGrant, withSession: boolean): Action {
  const agent = g.agent
  if (!agent) throw new Error('no agent')
  const msgs: Msg[] = [
    mCall(c.me, c.cfg.escrow, 'OpenGrant', [agent.address, agent.keyType, g.constraints, g.approver, g.expires], coins(g.deposit)),
  ]
  const gas: GasKey[] = ['OpenGrant']
  if (withSession) {
    if (!agent.any) throw new Error('session agent without a key')
    msgs.push(sessionMsg(c, agent.any, g.expires, g.sessionLimit))
    gas.push('CreateSession')
  }
  let id: string | undefined
  return action(
    c,
    msgs,
    gas,
    {
      before: async () => {
        if (!withSession) return ok
        const { sessions } = await c.api.sessions(c.me)
        if (liveSession(sessions, agent.address)) return no('the agent already has a live session key')
        return sessions.length >= 16 ? no('you already have 16 session keys: revoke an expired one first') : ok
      },
      after: async (tx) => {
        const v = await returned(c, tx)
        if (v === undefined || !/^\d+$/.test(v)) return no('unverified: grant id unknown')
        id = v
        const got = await c.api.grant(v)
        if (!got) return no('unverified: grant ' + v + ' not readable yet')
        if (got.owner !== c.me || got.agent !== agent.address || got.keyType !== agent.keyType) return no('grant ' + v + ' is not the one sent')
        if (BigInt(got.deposit) !== g.deposit) return no('deposit on chain differs')
        if (got.rules !== g.stored) return no('rules on chain differ: ' + got.rules)
        return withSession ? sessionPresent(c, agent.address) : ok
      },
    },
    () => id,
  )
}

// addSession gives an existing session grant's agent its key; replace is
// the agent's expired session key, revoked in the same tx (the chain keeps
// one session per key).
export function addSession(c: Ctx, key: AnyKey, address: string, expires: number, limit: bigint, replace?: AnyKey): Action {
  const msgs: Msg[] = replace ? [revokeSession(c.me, replace), sessionMsg(c, key, expires, limit)] : [sessionMsg(c, key, expires, limit)]
  return action(c, msgs, replace ? ['RevokeSession', 'CreateSession'] : ['CreateSession'], {
    before: async () => {
      const { sessions } = await c.api.sessions(c.me)
      if (liveSession(sessions, address)) return no('the agent already has a live session key')
      if (sessions.length - (replace ? 1 : 0) >= 16) return no('you already have 16 session keys: revoke an expired one first')
      return ok
    },
    after: async () => sessionPresent(c, address),
  })
}

// revokeKey removes one of my session keys by its on-chain public key.
export function revokeKey(c: Ctx, s: SessionInfo): Action {
  if (!s.pubKey) throw new Error('session without a public key')
  return action(c, [revokeSession(c.me, s.pubKey)], ['RevokeSession'], {
    before: async () => {
      const { sessions } = await c.api.sessions(c.me)
      return sessions.some((x) => x.address === s.address) ? ok : no('the session key is already gone')
    },
    after: async () => {
      const { sessions } = await c.api.sessions(c.me)
      return sessions.some((x) => x.address === s.address) ? no('session key still on chain') : ok
    },
  })
}

async function readGrant(c: Ctx, id: number): Promise<Grant> {
  const g = await c.api.grant(id)
  if (!g) throw new Error('grant ' + id + ' not found')
  return g
}

// revoke: RevokeGrant(id), plus m_revoke_session for the agent's live
// session of mine when given.
export function revoke(c: Ctx, g: Grant, session?: SessionInfo): Action {
  const msgs: Msg[] = [mCall(c.me, c.cfg.escrow, 'RevokeGrant', [g.id])]
  const gas: GasKey[] = ['RevokeGrant']
  if (session) {
    if (!session.pubKey) throw new Error('session without a public key')
    msgs.push(revokeSession(c.me, session.pubKey))
    gas.push('RevokeSession')
  }
  return action(c, msgs, gas, {
    before: async () => ((await readGrant(c, g.id)).revoked ? no('already revoked') : ok),
    after: async () => {
      if (!(await readGrant(c, g.id)).revoked) return no('grant not revoked on chain')
      if (session) {
        const { sessions } = await c.api.sessions(c.me)
        if (sessions.some((s) => s.address === session.address)) return no('session key still on chain')
      }
      return ok
    },
  })
}

export function withdraw(c: Ctx, g: Grant, amount: bigint): Action {
  let deposit = 0n
  return action(c, [mCall(c.me, c.cfg.escrow, 'Withdraw', [g.id, amount])], ['Withdraw'], {
    before: async () => {
      const cur = await readGrant(c, g.id)
      if (cur.parent !== 0) return no('only a top-level grant holds funds')
      if (amount <= 0n) return no('amount must be positive')
      if (amount > BigInt(cur.free)) return no('more than the free funds')
      deposit = BigInt(cur.deposit)
      return ok
    },
    after: async () => {
      const cur = await readGrant(c, g.id)
      return BigInt(cur.deposit) === deposit - amount ? ok : no('deposit unchanged on chain')
    },
  })
}

export function reclaim(c: Ctx, key: string): Action {
  return action(c, [mCall(c.me, c.cfg.escrow, 'Reclaim', [key])], ['Reclaim'], {
    returnsReason: true,
    txValue: txValueFrom(c.api),
    before: async () => {
      const h = await c.api.hold(key)
      if (!h) return no('not_found')
      if (h.state !== 'held') return no('bad_state')
      if (now(c) < h.deadline) return no('the deadline has not passed yet')
      return ok
    },
    after: async (tx) => {
      const h = await c.api.hold(key)
      if (h?.state === 'reclaimed') return ok
      if (h === null && (await returned(c, tx)) === 'ok') return ok
      return no(h ? 'bad_state' : 'not_found')
    },
  })
}

// delegate: DelegateGrant(parent, child, keyType, constraints), plus the
// child's session key in the same tx when session is set; stored is the
// canonical rules the child will read (expires inherited when unset).
export function delegate(c: Ctx, parent: Grant, child: Agent, constraints: string, stored: string, session?: { expires: number; limit: bigint }): Action {
  const msgs: Msg[] = [mCall(c.me, c.cfg.escrow, 'DelegateGrant', [parent.id, child.address, child.keyType, constraints])]
  const gas: GasKey[] = ['DelegateGrant']
  if (session) {
    if (!child.any) throw new Error('session agent without a key')
    msgs.push(sessionMsg(c, child.any, session.expires, session.limit))
    gas.push('CreateSession')
  }
  let id: string | undefined
  return action(
    c,
    msgs,
    gas,
    {
      before: async () => {
        if ((await readGrant(c, parent.id)).revoked) return no('revoked')
        if (!session) return ok
        const { sessions } = await c.api.sessions(c.me)
        if (liveSession(sessions, child.address)) return no('the sub-agent already has a live session key')
        return sessions.length >= 16 ? no('you already have 16 session keys: revoke an expired one first') : ok
      },
      after: async (tx) => {
        const v = await returned(c, tx)
        if (v === undefined || !/^\d+$/.test(v)) return no('unverified: grant id unknown')
        id = v
        const got = await c.api.grant(v)
        if (!got) return no('unverified: grant ' + v + ' not readable yet')
        if (got.parent !== parent.id || got.agent !== child.address || got.keyType !== child.keyType) return no('grant ' + v + ' is not the one sent')
        if (got.rules !== stored) return no('rules on chain differ: ' + got.rules)
        return session ? sessionPresent(c, child.address) : ok
      },
    },
    () => id,
  )
}

export function bindAP2(c: Ctx, g: Grant, mandateHash: string, verifierKey: string): Action {
  return action(c, [mCall(c.me, c.cfg.escrow, 'BindAP2', [g.id, mandateHash, verifierKey])], ['BindAP2'], {
    before: async () => ((await readGrant(c, g.id)).ap2Mandate !== '' ? no('an AP2 mandate is already bound') : ok),
    after: async () => {
      const cur = await readGrant(c, g.id)
      return cur.ap2Mandate === mandateHash && cur.ap2Verifier === verifierKey ? ok : no('mandate not bound on chain')
    },
  })
}

// decide: Approve or Reject(taskID), signed by the grant's approver (c.me).
// The task must be pending before; after, GetTaskStatus must show the
// decision.
export function decide(c: Ctx, task: string, approve: boolean): Action {
  const fn = approve ? 'Approve' : 'Reject'
  return action(c, [mCall(c.me, c.cfg.escrow, fn, [task])], [fn], {
    returnsReason: true,
    txValue: txValueFrom(c.api),
    before: taskPending(c.api, task, () => now(c)),
    after: expectTask(c.api, task, approve ? 'TASK_STATE_COMPLETED' : 'TASK_STATE_REJECTED'),
  })
}
