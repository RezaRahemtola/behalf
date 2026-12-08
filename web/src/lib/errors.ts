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
  'approve_above: must be < max': 'The approval threshold must be below the max per payment.',
  'approve_above: must be < budget': 'The approval threshold must be below the budget.',
  'period_budget: must be <= budget': 'The per-period cap can’t exceed the total budget.',
  'sub_max: must be <= budget': 'The sub-delegation cap can’t exceed the total budget.',
  'min: must be <= max': 'The minimum per payment can’t exceed the maximum.',
  'payees: required': 'Add at least one payee.',
  'expires: must be > not_before': 'The grant must end after it starts.',
  'recurrence: must be >= 1': 'The payment count must be at least 1.',
  'narrow: delegation not allowed': 'This grant doesn’t allow sub-delegation (its sub-delegation cap is 0).',
  'narrow: budget exceeds parent sub_max': 'The budget is above what this grant may pass on.',
  'narrow: max exceeds parent max': 'The max per payment must be set and no higher than this grant’s.',
  'narrow: expires after parent expires': 'The sub-grant can’t outlive this grant.',
  'narrow: sub_max exceeds parent sub_max': 'The sub-delegation cap is above this grant’s.',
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
  if (m) return `${m[1]} can only pull payments if it is also a payee.`
  m = /^charge: not a realm payee (.*)$/.exec(s)
  if (m) return `Only realms can pull payments, not ${m[1]}.`
  m = /^narrow: (charge )?payee not allowed by parent: (.*)$/.exec(s)
  if (m) return `${m[2]} is not ${m[1] ? 'allowed to pull payments' : 'a payee'} in this grant.`
  m = /^(\w+): (invalid integer|negative)$/.exec(s)
  if (m) return `${m[1]} is not a valid amount.`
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
  'realm balance below escrowed deposits': 'The escrow realm is out of balance; try again later.',
  'parent revoked': 'This grant has been revoked.',
  'parent expired': 'This grant has expired.',
  unauthorized: 'Only the grant’s owner can do this.',
  'invalid child': 'The sub-agent address is not valid.',
  'invalid child agent': 'The sub-agent must differ from the agent, the owner and the approver.',
  'too many children': 'This grant already has the maximum of 16 sub-grants.',
  'delegation too deep': 'Sub-grants can only go 4 levels deep.',
  'only root grants hold funds': 'Only a top-level grant holds funds.',
  'amount must be positive': 'Enter an amount above 0.',
  'amount exceeds free funds': 'That is more than the free funds of this grant.',
  'realm balance too low': 'The escrow realm can’t pay this out right now.',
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
  not_found: 'It no longer exists: it was settled and cleaned up.',
  bad_state: 'Not possible in its current state (already settled, or the deadline hasn’t passed yet).',
  already_settled: 'Already settled.',
  unauthorized: 'This account isn’t allowed to do that.',
  revoked: 'The grant is revoked.',
  expired: 'This request (or its grant) has expired.',
}

// reasonMessage explains a refusal from submitAndVerify.
export function reasonMessage(reason: string): string {
  if (reason.startsWith('unverified: ')) return 'Sent, but the result could not be confirmed on chain yet. Refresh in a moment.'
  return REASONS[reason] ?? reason
}

export function explain(e: unknown): Explained {
  if (e instanceof WalletError) {
    switch (e.kind) {
      case 'rejected':
        return { title: 'You declined the request in Adena.', detail: '' }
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
        return { title: 'Adena returned an error.', detail: e.message + (e.type ? ` (${e.type})` : '') }
    }
  }
  const msg = e instanceof Error ? e.message : String(e)
  return { title: realmMessage(msg) ?? 'Something went wrong.', detail: msg }
}
