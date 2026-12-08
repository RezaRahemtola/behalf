import type { Api, Grant, Hold } from './api'
import type { SignedTx } from './adena'

// A committed tx is not a success: r/behalf refuses with reason strings
// instead of panicking, so every outcome is decided by a chain read after
// the tx (or by a refusal the tx itself returned). Never report success
// from the wallet response alone.

export type Verdict = { ok: true } | { ok: false; reason: string }

export type TxOutcome =
  | { status: 'ok'; tx: SignedTx }
  | { status: 'refused'; reason: string; tx: SignedTx }

// isRefusal: functions returning a reason string answer "ok" or "ok:<id>"
// on success; anything else is the refusal reason.
export function isRefusal(value: string): boolean {
  return value !== 'ok' && !value.startsWith('ok:')
}

export interface SubmitOpts {
  // The function returns a reason string (Approve, Reject, Reclaim, ...).
  returnsReason?: boolean
}

export async function submitAndVerify(
  send: () => Promise<SignedTx>,
  verify: (tx: SignedTx) => Promise<Verdict>,
  opts: SubmitOpts = {},
): Promise<TxOutcome> {
  const tx = await send()
  if (opts.returnsReason && tx.value !== undefined && isRefusal(tx.value)) {
    return { status: 'refused', reason: tx.value, tx }
  }
  let v: Verdict
  try {
    v = await verify(tx)
  } catch (e) {
    return { status: 'refused', reason: 'unverified: ' + (e instanceof Error ? e.message : String(e)), tx }
  }
  return v.ok ? { status: 'ok', tx } : { status: 'refused', reason: v.reason, tx }
}

// taskReason maps a non-matching GetTaskStatus to the realm's reason words.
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

// expectTask verifies an Approve (COMPLETED) or Reject (REJECTED).
export function expectTask(api: Api, task: string, want: 'TASK_STATE_COMPLETED' | 'TASK_STATE_REJECTED') {
  return async (): Promise<Verdict> => {
    const t = await api.task(task)
    if (!t) return { ok: false, reason: 'not_found' }
    if (t.status.state === want) return { ok: true }
    return { ok: false, reason: taskReason(t.status.state, t.status.message) }
  }
}

// expectHold verifies a hold reached state (e.g. reclaimed).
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
