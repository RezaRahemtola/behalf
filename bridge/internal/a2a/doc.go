// Package a2a serves Gno realm agents and Behalf approvals over A2A with
// a2a-go. The chain is the source of truth: tasks are read with
// GetTaskStatus, and a2a-go's task store is only a cache of what the chain
// confirmed.
//
// Callers are configured clients identified by bearer token; each client's
// signer signs its txs, so a task belongs to the client whose key is the
// task's on-chain client, and no other client can see, continue or cancel
// it. Agent cards are public.
//
// Task states and metadata.gno:
//   - Every state comes from the chain, except while a tx's outcome is
//     unknown (the broadcast result was lost). Then the task is SUBMITTED (if
//     new) and WORKING with metadata.gno.pending = true and
//     metadata.gno.txHash. These two say only "sent, not confirmed".
//   - Once resolved, pending is gone and the task shows the chain's states.
//     A tx that failed or never appeared leaves a new task FAILED (with
//     metadata.gno.error) and a continued task back in its chain state. A
//     FAILED task whose tx commits later is replaced by the chain's state.
//   - A message the realm refused, or whose tx failed, leaves an existing
//     task in its chain state with metadata.gno.error set.
//   - metadata.gno.history is the on-chain state list; A2A history holds the
//     messages the bridge saw.
package a2a
