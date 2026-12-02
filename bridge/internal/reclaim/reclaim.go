// Package reclaim returns expired held payments to their grant vaults:
// r/behalf's Reclaim may be called by anyone once a hold's deadline passed.
package reclaim

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"behalf/bridge/internal/chain"
	"behalf/bridge/internal/events"
)

// HoldEvents are the r/behalf events that open or close a hold.
var HoldEvents = []string{"HoldAuthorized", "HoldCaptured", "HoldVoided", "HoldReclaimed"}

// Candidates returns, oldest first, the holds of HoldAuthorized events with
// no later capture, void or reclaim. A hold id can be authorized again once
// its old hold was deleted, so the last event per id decides.
func Candidates(evs []events.Event) []string {
	open := map[string]bool{}
	var order []string
	for _, ev := range evs {
		id := ev.Attrs["hold"]
		if id == "" {
			continue
		}
		if ev.Type == "HoldAuthorized" {
			if _, seen := open[id]; !seen {
				order = append(order, id)
			}
			open[id] = true
		} else {
			open[id] = false
		}
	}
	var out []string
	for _, id := range order {
		if open[id] {
			out = append(out, id)
		}
	}
	return out
}

// Hold is r/behalf's HoldInfo.
type Hold struct {
	ID        string
	Grant     uint64
	Payee     string
	Amount    int64
	PaymentID string
	State     string
	Deadline  int64
}

// Chain is the part of *chain.Client the sweeper uses.
type Chain interface {
	QEvalRaw(ctx context.Context, pkg, expr string) (string, error)
	BlockTime(ctx context.Context) (time.Time, error)
	Call(ctx context.Context, s chain.Signer, pkg, fn string, args ...string) (res, txHash string, err error)
}

// Info reads a hold with HoldInfo; nil when the realm has none.
func Info(ctx context.Context, c Chain, escrow, id string) (*Hold, error) {
	raw, err := c.QEvalRaw(ctx, escrow, "HoldInfo("+strconv.Quote(id)+")")
	if err != nil {
		return nil, err
	}
	vals, err := chain.ParseResults(raw)
	if err != nil {
		return nil, err
	}
	if len(vals) != 7 {
		return nil, fmt.Errorf("HoldInfo(%q): %d values", id, len(vals))
	}
	if vals[6].Literal != "true" {
		return nil, nil
	}
	h := &Hold{ID: id, Payee: vals[1].String(), PaymentID: vals[3].String(), State: vals[4].String()}
	if h.Grant, err = strconv.ParseUint(vals[0].Literal, 10, 64); err != nil {
		return nil, fmt.Errorf("HoldInfo grant: %w", err)
	}
	if h.Amount, err = strconv.ParseInt(vals[2].Literal, 10, 64); err != nil {
		return nil, fmt.Errorf("HoldInfo amount: %w", err)
	}
	if h.Deadline, err = strconv.ParseInt(vals[5].Literal, 10, 64); err != nil {
		return nil, fmt.Errorf("HoldInfo deadline: %w", err)
	}
	return h, nil
}

// Result is what happened to one candidate.
type Result struct {
	Hold   *Hold // nil when the realm has no such hold
	ID     string
	Action string // reclaimed | would-reclaim | skipped | failed
	Detail string
	TxHash string
}

// Sweep checks each candidate with HoldInfo and reclaims held ones whose
// deadline is at or before the latest block time, at most max (dry run:
// reports them only).
func Sweep(ctx context.Context, c Chain, s chain.Signer, escrow string, ids []string, max int, dryRun bool) ([]Result, error) {
	now, err := c.BlockTime(ctx)
	if err != nil {
		return nil, fmt.Errorf("block time: %w", err)
	}
	var out []Result
	done := 0
	for _, id := range ids {
		if done >= max {
			break
		}
		h, err := Info(ctx, c, escrow, id)
		if err != nil {
			out = append(out, Result{ID: id, Action: "failed", Detail: err.Error()})
			continue
		}
		switch {
		case h == nil:
			out = append(out, Result{ID: id, Action: "skipped", Detail: "not found (deleted)"})
			continue
		case h.State != "held":
			out = append(out, Result{ID: id, Hold: h, Action: "skipped", Detail: h.State})
			continue
		case h.Deadline > now.Unix():
			out = append(out, Result{ID: id, Hold: h, Action: "skipped", Detail: "deadline not reached"})
			continue
		}
		done++
		if dryRun {
			out = append(out, Result{ID: id, Hold: h, Action: "would-reclaim"})
			continue
		}
		res, hash, err := c.Call(ctx, s, escrow, "Reclaim", id)
		switch {
		case err != nil:
			out = append(out, Result{ID: id, Hold: h, Action: "failed", Detail: err.Error(), TxHash: hash})
		case res != "ok":
			out = append(out, Result{ID: id, Hold: h, Action: "failed", Detail: "realm returned " + res, TxHash: hash})
		default:
			out = append(out, Result{ID: id, Hold: h, Action: "reclaimed", TxHash: hash})
		}
	}
	return out, nil
}

// FailStranded fails the inference tasks a reclaim stranded: a task of realm
// (an inference agent) still WORKING whose paying hold, one in res with
// payee realm, was reclaimed. The task id is the hold's paymentID; a task is
// left alone while any hold for it among evs is still held, as that one may
// be the hold linked to it. op is the realm's operator; with dryRun nothing
// is sent.
func FailStranded(ctx context.Context, c Chain, op chain.Signer, escrow, realm string, evs []events.Event, res []Result, dryRun bool) []Result {
	var out []Result
	done := map[string]bool{}
	for _, r := range res {
		if r.Hold == nil || r.Hold.Payee != realm || (r.Action != "reclaimed" && r.Action != "would-reclaim") {
			continue
		}
		task := r.Hold.PaymentID
		if done[task] {
			continue
		}
		done[task] = true
		if open, err := heldFor(ctx, c, escrow, task, evs, r.ID, dryRun); err != nil || open {
			continue
		}
		raw, err := c.QEvalRaw(ctx, realm, "GetTaskStatus("+strconv.Quote(task)+")")
		if err != nil {
			out = append(out, Result{ID: task, Action: "failed", Detail: "task status: " + err.Error()})
			continue
		}
		if st, _ := chain.First(raw); !strings.Contains(st, `"state":"TASK_STATE_WORKING"`) {
			continue
		}
		if dryRun {
			out = append(out, Result{ID: task, Action: "would-fail-task"})
			continue
		}
		got, hash, err := c.Call(ctx, op, realm, "Fail", task, "hold reclaimed")
		switch {
		case err != nil:
			out = append(out, Result{ID: task, Action: "failed", Detail: "Fail: " + err.Error(), TxHash: hash})
		case !strings.Contains(got, `"TASK_STATE_FAILED"`):
			out = append(out, Result{ID: task, Action: "failed", Detail: "Fail: realm returned " + got, TxHash: hash})
		default:
			out = append(out, Result{ID: task, Action: "task-failed", TxHash: hash})
		}
	}
	return out
}

// heldFor reports whether a hold for paymentID among evs, other than the
// reclaimed one (still held in a dry run), is held.
func heldFor(ctx context.Context, c Chain, escrow, paymentID string, evs []events.Event, reclaimed string, dryRun bool) (bool, error) {
	seen := map[string]bool{}
	for _, ev := range evs {
		id := ev.Attrs["hold"]
		_, pid, ok := strings.Cut(id, "/")
		if ev.Type != "HoldAuthorized" || !ok || pid != paymentID || seen[id] || (dryRun && id == reclaimed) {
			continue
		}
		seen[id] = true
		h, err := Info(ctx, c, escrow, id)
		if err != nil {
			return false, err
		}
		if h != nil && h.State == "held" {
			return true, nil
		}
	}
	return false, nil
}
