package reclaim

import (
	"context"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"behalf/bridge/internal/chain"
	"behalf/bridge/internal/events"
)

func ev(typ, hold string) events.Event {
	return events.Event{Type: typ, Attrs: map[string]string{"hold": hold}}
}

func TestCandidates(t *testing.T) {
	evs := []events.Event{
		ev("HoldAuthorized", "1/a"),
		ev("HoldAuthorized", "1/b"),
		ev("HoldCaptured", "1/a"),
		ev("HoldAuthorized", "2/c"),
		ev("HoldVoided", "2/c"),
		ev("HoldAuthorized", "2/d"),
		ev("HoldReclaimed", "2/d"),
		// Re-authorized after the old hold was deleted: open again.
		ev("HoldAuthorized", "1/a"),
		ev("HoldAuthorized", "3/e"),
		ev("HoldCaptured", "9/unknown"),
		{Type: "HoldAuthorized", Attrs: map[string]string{}},
	}
	if got, want := Candidates(evs), []string{"1/a", "1/b", "3/e"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := Candidates(nil); got != nil {
		t.Fatalf("got %v", got)
	}
}

type fakeChain struct {
	now   time.Time
	holds map[string]Hold
	tasks map[string]string // task id -> state
	links map[string]string // task id -> linked hold (TaskHold)
	calls []string
}

func (f *fakeChain) QEvalRaw(_ context.Context, pkg, expr string) (string, error) {
	if arg, ok := strings.CutPrefix(expr, "TaskHold("); ok {
		id, err := strconv.Unquote(strings.TrimSuffix(arg, ")"))
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("(%q string)\n", f.links[id]), nil
	}
	if arg, ok := strings.CutPrefix(expr, "GetTaskStatus("); ok {
		id, err := strconv.Unquote(strings.TrimSuffix(arg, ")"))
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("(%q string)\n", `{"id":"`+id+`","status":{"state":"`+f.tasks[id]+`"}}`), nil
	}
	id, err := strconv.Unquote(strings.TrimSuffix(strings.TrimPrefix(expr, "HoldInfo("), ")"))
	if err != nil {
		return "", err
	}
	h, ok := f.holds[id]
	if !ok {
		return "(0 uint64)\n(\"\" string)\n(0 int64)\n(\"\" string)\n(\"\" string)\n(0 int64)\n(false bool)\n", nil
	}
	return fmt.Sprintf("(%d uint64)\n(%q string)\n(%d int64)\n(%q string)\n(%q string)\n(%d int64)\n(true bool)\n",
		h.Grant, h.Payee, h.Amount, id[strings.Index(id, "/")+1:], h.State, h.Deadline), nil
}

func (f *fakeChain) BlockTime(context.Context) (time.Time, error) { return f.now, nil }

func (f *fakeChain) Call(_ context.Context, _ chain.Signer, pkg, fn string, args ...string) (string, string, error) {
	f.calls = append(f.calls, fn+" "+args[0])
	if fn == "Fail" {
		f.tasks[args[0]] = "TASK_STATE_FAILED"
		return `{"status":{"state":"TASK_STATE_FAILED"}}`, "tx-fail", nil
	}
	h := f.holds[args[0]]
	if h.State != "held" || f.now.Unix() < h.Deadline {
		return "bad_state", "tx-" + args[0], nil
	}
	h.State = "reclaimed"
	f.holds[args[0]] = h
	return "ok", "tx-" + args[0], nil
}

func TestSweep(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	f := &fakeChain{now: now, holds: map[string]Hold{
		"1/a": {Grant: 1, Payee: "g1p", Amount: 5, State: "held", Deadline: now.Unix() - 10},
		"1/b": {Grant: 1, State: "held", Deadline: now.Unix() + 10},
		"1/c": {Grant: 1, State: "captured", Deadline: now.Unix() - 10},
		"2/d": {Grant: 2, State: "held", Deadline: now.Unix()},
		"2/e": {Grant: 2, State: "held", Deadline: now.Unix() - 1},
	}}
	ids := []string{"1/a", "1/b", "1/c", "1/gone", "2/d", "2/e"}

	res, err := Sweep(context.Background(), f, chain.Signer{}, "esc", ids, 10, true)
	if err != nil || len(f.calls) != 0 {
		t.Fatal(err, f.calls)
	}
	actions := func(rs []Result) string {
		var s []string
		for _, r := range rs {
			s = append(s, r.ID+"="+r.Action)
		}
		return strings.Join(s, " ")
	}
	if got := actions(res); got != "1/a=would-reclaim 1/b=skipped 1/c=skipped 1/gone=skipped 2/d=would-reclaim 2/e=would-reclaim" {
		t.Fatalf("dry run: %s", got)
	}
	// Bounded batch: two reclaims, the third due hold waits for the next run.
	res, err = Sweep(context.Background(), f, chain.Signer{}, "esc", ids, 2, false)
	if err != nil {
		t.Fatal(err)
	}
	if got := actions(res); got != "1/a=reclaimed 1/b=skipped 1/c=skipped 1/gone=skipped 2/d=reclaimed" {
		t.Fatalf("sweep: %s", got)
	}
	if !reflect.DeepEqual(f.calls, []string{"Reclaim 1/a", "Reclaim 2/d"}) || res[0].Hold.Amount != 5 || res[0].Hold.Payee != "g1p" {
		t.Fatalf("calls %v, %+v", f.calls, res[0].Hold)
	}
	res, _ = Sweep(context.Background(), f, chain.Signer{}, "esc", ids, 2, false)
	if got := actions(res); got != "1/a=skipped 1/b=skipped 1/c=skipped 1/gone=skipped 2/d=skipped 2/e=reclaimed" {
		t.Fatalf("second sweep: %s", got)
	}
}

// A WORKING inference task whose linked hold was reclaimed is failed; one
// linked to another hold, a finished one, an unlinked one and other payees'
// holds are left alone.
func TestFailStranded(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	const realm = "gno.land/r/x/agents/inference/v0"
	past := now.Unix() - 10
	f := &fakeChain{now: now, holds: map[string]Hold{
		"1/t1": {Grant: 1, Payee: realm, State: "held", Deadline: past},
		"1/t2": {Grant: 1, Payee: realm, State: "held", Deadline: past},
		"2/t2": {Grant: 2, Payee: realm, State: "held", Deadline: now.Unix() + 3600},
		"1/t3": {Grant: 1, Payee: realm, State: "held", Deadline: past},
		"1/t4": {Grant: 1, Payee: "g1other", State: "held", Deadline: past},
		"1/t5": {Grant: 1, Payee: realm, State: "held", Deadline: past},
	}, tasks: map[string]string{
		"t1": "TASK_STATE_WORKING", "t2": "TASK_STATE_WORKING", "t3": "TASK_STATE_COMPLETED",
		"t4": "TASK_STATE_WORKING", "t5": "TASK_STATE_INPUT_REQUIRED",
	}, links: map[string]string{"t1": "1/t1", "t2": "2/t2", "t3": "1/t3", "t4": "1/t4"}}
	ids := []string{"1/t1", "1/t2", "2/t2", "1/t3", "1/t4", "1/t5"}
	dry, _ := Sweep(context.Background(), f, chain.Signer{}, "esc", ids, 10, true)
	if got := FailStranded(context.Background(), f, chain.Signer{}, realm, dry, true); len(got) != 1 || got[0].ID != "t1" || got[0].Action != "would-fail-task" {
		t.Fatalf("dry run %+v", got)
	}
	res, _ := Sweep(context.Background(), f, chain.Signer{}, "esc", ids, 10, false)
	got := FailStranded(context.Background(), f, chain.Signer{}, realm, res, false)
	if len(got) != 1 || got[0].ID != "t1" || got[0].Action != "task-failed" {
		t.Fatalf("failed %+v", got)
	}
	for id, want := range map[string]string{"t1": "TASK_STATE_FAILED", "t2": "TASK_STATE_WORKING", "t4": "TASK_STATE_WORKING", "t5": "TASK_STATE_INPUT_REQUIRED"} {
		if f.tasks[id] != want {
			t.Fatalf("%s %s; calls %v", id, f.tasks[id], f.calls)
		}
	}
}

type fakeHistory struct {
	head  int64
	evs   []events.Event
	reads [][2]int64
}

func (h *fakeHistory) Head(context.Context) (int64, error) { return h.head, nil }

func (h *fakeHistory) History(_ context.Context, _ string, _ []string, from, to int64) ([]events.Event, error) {
	h.reads = append(h.reads, [2]int64{from, to})
	var out []events.Event
	for _, e := range h.evs {
		if e.Height >= from && e.Height <= to {
			out = append(out, e)
		}
	}
	return out, nil
}

// A Loop searches its lookback once, then only new blocks, and keeps the
// holds still held for the next run.
func TestLoop(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	f := &fakeChain{now: now, holds: map[string]Hold{
		"1/a": {Grant: 1, State: "held", Deadline: now.Unix() - 10},
		"1/b": {Grant: 1, State: "held", Deadline: now.Unix() + 10},
	}}
	at := func(e events.Event, h int64) events.Event { e.Height = h; return e }
	h := &fakeHistory{head: 100, evs: []events.Event{at(ev("HoldAuthorized", "1/a"), 95), at(ev("HoldAuthorized", "1/b"), 96)}}
	l := &Loop{Chain: f, Events: h, Escrow: "esc", Interval: time.Minute, Lookback: 10, Max: 5}
	if n, err := l.Once(context.Background()); n != 1 || err != nil || !reflect.DeepEqual(l.open, []string{"1/b"}) {
		t.Fatalf("first run %d %v open %v", n, err, l.open)
	}
	f.now = now.Add(time.Minute)
	h.head = 110
	h.evs = append(h.evs, at(ev("HoldAuthorized", "2/c"), 105))
	f.holds["2/c"] = Hold{Grant: 2, State: "held", Deadline: now.Unix()}
	if n, err := l.Once(context.Background()); n != 2 || err != nil || len(l.open) != 0 {
		t.Fatalf("second run %d %v open %v", n, err, l.open)
	}
	if want := [][2]int64{{91, 100}, {101, 110}}; !reflect.DeepEqual(h.reads, want) {
		t.Fatalf("reads %v", h.reads)
	}
	if !reflect.DeepEqual(f.calls, []string{"Reclaim 1/a", "Reclaim 1/b", "Reclaim 2/c"}) {
		t.Fatalf("calls %v", f.calls)
	}
}
