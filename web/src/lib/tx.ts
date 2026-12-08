import type { Api, Grant, Hold } from './api'
import type { SignedTx } from './adena'

// A committed tx is not a success: r/behalf refuses with reason strings
// instead of panicking. A tx counts as ok only when the precondition held
// before sending, the chain read after it shows the transition, and the
// tx's own return value (from the wallet, else from the node by hash) is not
// a refusal.

export type Verdict = { ok: true } | { ok: false; reason: string }

export type TxOutcome =
  | { status: 'ok'; tx: SignedTx }
  | { status: 'refused'; reason: string; tx: SignedTx | null } // null: refused before sending

// isRefusal: functions returning a reason string answer "ok" or "ok:<id>"
// on success; anything else is the refusal reason.
export function isRefusal(value: string): boolean {
  return value !== 'ok' && !value.startsWith('ok:')
}

export interface TxPlan {
  // State the call needs (task pending, hold held, ...); checked first.
  before: () => Promise<Verdict>
  send: () => Promise<SignedTx>
  // The transition the call must have made.
  after: (tx: SignedTx) => Promise<Verdict>
  // The function returns a reason string (Approve, Reject, Reclaim, ...).
  returnsReason?: boolean
  // The node's record of the tx's first return value, for when the wallet
  // does not expose it; undefined when unknown.
  txValue?: (hash: string) => Promise<string | undefined>
}

const message = (e: unknown) => (e instanceof Error ? e.message : String(e))

export async function submitAndVerify(p: TxPlan): Promise<TxOutcome> {
  let pre: Verdict
  try {
    pre = await p.before()
  } catch (e) {
    return { status: 'refused', reason: 'unverified: ' + message(e), tx: null }
  }
  if (!pre.ok) return { status: 'refused', reason: pre.reason, tx: null }

  const tx = await p.send()
  let value = tx.value
  if (value === undefined && p.returnsReason && p.txValue && tx.hash) {
    try {
      value = await p.txValue(tx.hash)
    } catch {
      // the chain read below still decides
    }
  }
  if (p.returnsReason && value !== undefined && isRefusal(value)) {
    return { status: 'refused', reason: value, tx }
  }
  let post: Verdict
  try {
    post = await p.after(tx)
  } catch (e) {
    return { status: 'refused', reason: 'unverified: ' + message(e), tx }
  }
  return post.ok ? { status: 'ok', tx } : { status: 'refused', reason: post.reason, tx }
}

export const always = async (): Promise<Verdict> => ({ ok: true })

export function txValueFrom(api: Api) {
  return async (hash: string) => (await api.tx(hash))?.value
}

// taskReason maps a GetTaskStatus state to the realm's reason words.
function taskReason(state: string, message: string): string {
  switch (state) {
    case 'TASK_STATE_INPUT_REQUIRED':
      return 'still pending'
    case 'TASK_STATE_COMPLETED':
      return 'already approved'
    case 'TASK_STATE_REJECTED':
      return 'already rejected'
    case 'TASK_STATE_CANCELED':
      return message === 'expired' ? 'expired' : 'cancelled'
  }
  return state || 'unknown'
}

// taskPending is Approve/Reject's precondition: pending and before its
// deadline (by this clock; the realm's block time decides at the margin).
export function taskPending(api: Api, task: string, nowSeconds = () => Math.floor(Date.now() / 1000)) {
  return async (): Promise<Verdict> => {
    const t = await api.task(task)
    if (!t) return { ok: false, reason: 'not_found' }
    if (t.status.state !== 'TASK_STATE_INPUT_REQUIRED') return { ok: false, reason: taskReason(t.status.state, t.status.message) }
    if (nowSeconds() >= t.metadata.gno.deadline) return { ok: false, reason: 'expired' }
    return { ok: true }
  }
}

// expectTask verifies an Approve (COMPLETED) or Reject (REJECTED).
export function expectTask(api: Api, task: string, want: 'TASK_STATE_COMPLETED' | 'TASK_STATE_REJECTED') {
  return async (): Promise<Verdict> => {
    const t = await api.task(task)
    if (!t) return { ok: false, reason: 'not_found' }
    if (t.status.state === want) return { ok: true }
    return { ok: false, reason: taskReason(t.status.state, t.status.message) }
  }
}

// expectHold verifies a hold is in state (held before Reclaim, reclaimed
// after it).
export function expectHold(api: Api, key: string, state: Hold['state']) {
  return async (): Promise<Verdict> => {
    const h = await api.hold(key)
    if (!h) return { ok: false, reason: 'not_found' }
    return h.state === state ? { ok: true } : { ok: false, reason: 'state is ' + h.state }
  }
}

// expectGrant verifies a grant read satisfies check, which returns null when
// satisfied or the reason it is not.
export function expectGrant(api: Api, id: string | number, check: (g: Grant) => string | null) {
  return async (): Promise<Verdict> => {
    const g = await api.grant(id)
    if (!g) return { ok: false, reason: 'not_found' }
    const r = check(g)
    return r === null ? { ok: true } : { ok: false, reason: r }
  }
}
