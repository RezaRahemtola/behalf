import { WalletError } from './adena'

// Plain-language messages for wallet errors, realm panics and refusal
// reasons. detail keeps the raw text for the "details" toggle.

export interface Explained {
  title: string
  detail: string
}

const POLICY: Record<string, string> = {
  'budget: required': 'Set a total budget.',
  'budget: must be > 0': 'The budget must be more than 0.',
  'approve_above: must be < max': 'Approval threshold must be below max per payment.',
  'approve_above: must be < budget': 'Approval threshold must be below the budget.',
  'period_budget: must be <= budget': 'Period cap can’t exceed the budget.',
  'sub_max: must be <= budget': 'Sub-grant limit can’t exceed the budget.',
  'min: must be <= max': 'Min per payment can’t exceed max per payment.',
  'payees: required': 'Add at least one payee.',
  'expires: must be > not_before': 'The grant must end after it starts.',
  'recurrence: must be >= 1': 'Max payments per period must be at least 1.',
  'narrow: delegation not allowed': 'This grant’s sub-grant limit is 0.',
  'narrow: budget exceeds parent sub_max': 'Budget exceeds this grant’s sub-grant limit.',
  'narrow: max exceeds parent max': 'Set a max per payment, at most this grant’s.',
  'narrow: expires after parent expires': 'The sub-grant can’t outlive this grant.',
  'narrow: sub_max exceeds parent sub_max': 'Sub-grant limit exceeds this grant’s.',
}

// FIELD_LABEL names a rules key as the forms label it.
const FIELD_LABEL: Record<string, string> = {
  budget: 'Budget',
  period_budget: 'Period cap',
  max: 'Max per payment',
  min: 'Min per payment',
  approve_above: 'Approval threshold',
  sub_max: 'Sub-grant limit',
  recurrence: 'Max payments per period',
  not_before: 'Start date',
  expires: 'End date',
}

// policyMessage turns a "policy: …" error into a sentence; unknown ones are
// returned as they are.
export function policyMessage(err: string): string {
  const s = err.replace(/^policy: /, '')
  if (POLICY[s]) return POLICY[s]
  let m = /^payees: invalid payee (.*)$/.exec(s)
  if (m) return `“${m[1]}” is not a g1 address or a gno.land/r/ realm.`
  m = /^payees: duplicate payee (.*)$/.exec(s)
  if (m) return `${m[1]} is listed twice.`
  m = /^charge: not in payees (.*)$/.exec(s)
  if (m) return `${m[1]} must be a payee to pull payments.`
  m = /^charge: not a realm payee (.*)$/.exec(s)
  if (m) return `Only realms can pull payments, not ${m[1]}.`
  m = /^narrow: (charge )?payee not allowed by parent: (.*)$/.exec(s)
  if (m) return `${m[2]} is not ${m[1] ? 'allowed to pull payments' : 'a payee'} in this grant.`
  m = /^(\w+): (invalid integer|negative)$/.exec(s)
  if (m) return `${FIELD_LABEL[m[1]!] ?? m[1]} is not a valid amount.`
  return err
}

const REALM: Record<string, string> = {
  'deposit below budget': 'The deposit must cover the whole budget.',
  'must be called directly by the owner': 'Sign this from your own account, not a session key.',
  'invalid agent': 'The agent address is not valid.',
  'keyType must be session or account': 'Unknown agent type.',
  'invalid approver': 'The approver address is not valid.',
  'approver must differ from agent': 'The approver can’t be the agent itself.',
  'constraints expires must be in the future': 'The end date must be in the future.',
  'expires must be in the future': 'The end date must be in the future.',
  'only ugnot accepted': 'Deposits must be in GNOT.',
  'realm balance below escrowed deposits': 'Escrow balance check failed. Try again later.',
  'parent revoked': 'This grant has been revoked.',
  'parent expired': 'This grant has expired.',
  unauthorized: 'Only the grant’s owner can do this.',
  'invalid child': 'The sub-agent address is not valid.',
  'invalid child agent': 'The sub-agent must differ from the agent, the owner and the approver.',
  'too many children': 'This grant already has the maximum of 16 sub-grants.',
  'delegation too deep': 'Sub-grants can only go 4 levels deep.',
  'only root grants hold funds': 'Only a top-level grant holds funds.',
  'amount must be positive': 'Enter an amount above 0.',
  'amount exceeds free funds': 'More than this grant’s free balance.',
  'realm balance too low': 'Escrow can’t pay this out right now.',
  'AP2 mandate already bound': 'An AP2 mandate is already bound to this grant.',
  'grant not active': 'This grant is revoked or expired.',
  'mandateHash must be 64 lowercase hex': 'The mandate hash must be 64 lowercase hex characters.',
  'verifierKey must be 64 lowercase hex': 'The verifier key must be 64 lowercase hex characters.',
  'grant not found': 'This grant does not exist.',
}

// realmMessage finds a "behalf: …" panic in a chain log.
export function realmMessage(log: string): string | null {
  const m = /behalf: ([^\n"\\]+)/.exec(log)
  if (!m) return null
  const s = m[1]!.trim()
  if (s.startsWith('policy: ')) return policyMessage(s)
  return REALM[s] ?? null
}

const REASONS: Record<string, string> = {
  not_found: 'Already settled and removed.',
  bad_state: 'Already settled, or the deadline hasn’t passed.',
  already_settled: 'Already settled.',
  unauthorized: 'This account can’t do that.',
  revoked: 'The grant is revoked.',
  expired: 'Request or grant expired.',
}

// reasonMessage explains a refusal from submitAndVerify.
export function reasonMessage(reason: string): string {
  if (reason.startsWith('unverified: ')) return 'Sent, not confirmed yet. Refresh in a moment.'
  return REASONS[reason] ?? reason
}

export function explain(e: unknown): Explained {
  if (e instanceof WalletError) {
    switch (e.kind) {
      case 'rejected':
        return { title: 'Declined in Adena.', detail: '' }
      case 'failed': {
        const friendly = realmMessage(e.log)
        return { title: friendly ?? 'The transaction failed on chain.', detail: e.log }
      }
      case 'missing':
      case 'not_connected':
      case 'locked':
      case 'busy':
      case 'wrong_account':
        return { title: e.message, detail: '' }
      default:
        return { title: 'Adena error: ' + firstLine(e.message), detail: e.message + (e.type ? ` (${e.type})` : '') }
    }
  }
  const msg = e instanceof Error ? e.message : String(e)
  return { title: realmMessage(msg) ?? firstLine(msg), detail: msg }
}

// firstLine is an error's first line, cut to 120 characters.
function firstLine(msg: string): string {
  const l = msg.split('\n')[0]!.trim()
  return l.length > 120 ? l.slice(0, 119) + '…' : l || 'Unknown error'
}
