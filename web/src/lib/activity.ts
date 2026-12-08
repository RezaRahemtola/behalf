import type { StreamEvent } from './api'
import { payeeLabel, type Labels } from './grantForm'
import { toGnot } from './units'

// Plain-words views of escrow events for the activity feed and toasts.

export type EventKind =
  'grant' | 'delegate' | 'revoke' | 'withdraw' | 'ap2' | 'hold' | 'paid' | 'release' | 'blocked' | 'ask' | 'approved' | 'rejected' | 'expired'
export type EventTone = 'neutral' | 'ok' | 'warn' | 'danger' | 'accent'

export interface Described {
  kind: EventKind
  tone: EventTone
  title: string
  detail: string
  grant: string // the grant it belongs to; "" when unknown
  link?: string // app route with more
}

// DENIED says why the escrow refused a payment, per r/behalf and p/policy
// reason strings.
const DENIED: Record<string, string> = {
  payee_not_allowed: 'payee not on your list',
  amount_out_of_range: 'amount outside the per-payment limits',
  budget_exceeded: 'over budget',
  recurrence_exceeded: 'too many payments this period',
  outside_execution_date: 'outside the grant’s dates',
  revoked: 'grant revoked',
  expired: 'grant expired',
  unauthorized: 'not signed by the grant’s agent',
  already_settled: 'payment id already used',
  exceeds_parent: 'over the parent grant’s limits',
  mandate_in_use: 'AP2 mandate busy with another payment',
}

export function deniedReason(reason: string): string {
  return 'Blocked: ' + (DENIED[reason] ?? reason.replaceAll('_', ' '))
}

const gnot = (a: string | undefined) => (a && /^\d+$/.test(a) ? toGnot(a) + ' GNOT' : '')

export function grantOf(e: StreamEvent): string {
  return e.attrs.grant ?? e.attrs.id ?? ''
}

export function describe(e: StreamEvent, l: Labels): Described {
  const a = e.attrs
  const grant = grantOf(e)
  const payee = a.payee ? payeeLabel(a.payee, l) : ''
  const pay = [gnot(a.amount), payee && 'to ' + payee].filter(Boolean).join(' ')
  const pid = a.paymentId ? 'Payment ' + a.paymentId : ''
  const receipt = a.hold ? '/holds/' + a.hold : undefined
  const d = (kind: EventKind, tone: EventTone, title: string, detail = '', link?: string): Described => ({ kind, tone, title, detail, grant, link })
  switch (e.type) {
    case 'GrantOpened':
      return d('grant', 'accent', `Grant #${grant} opened`, a.agent ? 'Agent ' + payeeLabel(a.agent, l) : '', '/grants/' + grant)
    case 'GrantDelegated':
      return d('delegate', 'accent', `Sub-grant #${grant} created`, a.parent ? 'Under grant #' + a.parent : '', '/grants/' + grant)
    case 'Revoked':
      return d('revoke', 'neutral', `Grant #${grant} revoked`, 'Its agent can no longer spend from it.', '/grants/' + grant)
    case 'Withdrawn':
      return d('withdraw', 'neutral', `Withdrew ${gnot(a.amount)}`, `From grant #${grant}`, '/grants/' + grant)
    case 'AP2Bound':
      return d('ap2', 'accent', 'AP2 mandate bound', `Grant #${grant} now pays only against it`, '/grants/' + grant)
    case 'HoldAuthorized':
      return d('hold', 'warn', `${gnot(a.amount)} held`, [payee && 'For ' + payee, pid].filter(Boolean).join(' · '), receipt)
    case 'HoldCaptured':
      return d('paid', 'ok', `Paid ${pay}`, pid, receipt)
    case 'HoldVoided':
      return d('release', 'neutral', `${gnot(a.amount)} released`, [payee && 'Payee ' + payee + ' voided it', pid].filter(Boolean).join(' · '), receipt)
    case 'HoldReclaimed':
      return d('release', 'neutral', `${gnot(a.amount)} reclaimed`, ['Not captured before its deadline', pid].filter(Boolean).join(' · '), receipt)
    case 'Denied':
      return d('blocked', 'danger', deniedReason(a.reason ?? ''), [pay, pid].filter(Boolean).join(' · '), '/grants/' + grant)
    case 'ApprovalRequested':
      return d('ask', 'warn', `Approval needed: ${pay}`, pid, a.task ? '/approvals/' + a.task : undefined)
    case 'ApprovalGranted':
      return d('approved', 'ok', 'Payment approved', pid)
    case 'ApprovalRejected':
      return d('rejected', 'danger', 'Payment rejected', pid)
    case 'ApprovalExpired':
      return d('expired', 'neutral', 'Approval request expired', pid)
    case 'ApprovalCancelled':
      return d('expired', 'neutral', 'Approval request withdrawn by the agent', pid)
  }
  return d('grant', 'neutral', e.type, '')
}

export type RequestOutcome = 'waiting' | 'approved' | 'rejected' | 'expired' | 'withdrawn'

const DECISION: Record<string, RequestOutcome> = {
  ApprovalGranted: 'approved',
  ApprovalRejected: 'rejected',
  ApprovalExpired: 'expired',
  ApprovalCancelled: 'withdrawn',
}

export interface Approvals {
  outcome: (task: string) => RequestOutcome
  request: (task: string) => StreamEvent | undefined
}

// approvalsOf pairs approval requests with their decisions among events.
export function approvalsOf(events: StreamEvent[]): Approvals {
  const out = new Map<string, RequestOutcome>()
  const req = new Map<string, StreamEvent>()
  for (const e of events) {
    const t = e.attrs.task
    if (!t) continue
    if (e.type === 'ApprovalRequested') req.set(t, e)
    else if (DECISION[e.type]) out.set(t, DECISION[e.type]!)
  }
  return { outcome: (t) => out.get(t) ?? 'waiting', request: (t) => req.get(t) }
}

// describeWith is describe, with decision events carrying their request's
// amount and payee.
export function describeWith(e: StreamEvent, l: Labels, a: Approvals): Described {
  const d = describe(e, l)
  const r = e.attrs.task && DECISION[e.type] ? a.request(e.attrs.task) : undefined
  if (!r) return d
  const payee = r.attrs.payee ? payeeLabel(r.attrs.payee, l) : ''
  const pay = [gnot(r.attrs.amount), payee && 'to ' + payee].filter(Boolean).join(' ')
  return { ...d, detail: [pay, d.detail].filter(Boolean).join(' · ') }
}

export interface GrantGroup {
  grant: string
  events: StreamEvent[] // newest first
}

// groupByGrant keeps events newest first and groups them by grant, the
// group with the newest event first.
export function groupByGrant(events: StreamEvent[]): GrantGroup[] {
  const out: GrantGroup[] = []
  const at = new Map<string, GrantGroup>()
  for (const e of events) {
    const g = grantOf(e)
    let grp = at.get(g)
    if (!grp) {
      grp = { grant: g, events: [] }
      at.set(g, grp)
      out.push(grp)
    }
    grp.events.push(e)
  }
  return out
}

// ago is a coarse relative time.
export function ago(unix: number, nowSeconds: number): string {
  const d = Math.max(0, nowSeconds - unix)
  if (d < 10) return 'just now'
  if (d < 60) return d + ' s ago'
  if (d < 3600) return Math.floor(d / 60) + ' min ago'
  if (d < 86400) return Math.floor(d / 3600) + ' h ago'
  return Math.floor(d / 86400) + ' d ago'
}

// countdown is the time left until deadline, or null once it passed.
export function countdown(deadline: number, nowSeconds: number): string | null {
  const d = deadline - nowSeconds
  if (d <= 0) return null
  if (d < 60) return d + ' s left'
  if (d < 3600) return `${Math.floor(d / 60)} min ${String(d % 60).padStart(2, '0')} s left`
  const h = Math.floor(d / 3600)
  return `${h} h ${Math.floor((d % 3600) / 60)} min left`
}

// txHex is a tx hash as hex (the indexer reports base64).
export function txHex(b64: string): string {
  try {
    return Array.from(atob(b64), (c) => c.charCodeAt(0).toString(16).padStart(2, '0')).join('')
  } catch {
    return b64
  }
}
