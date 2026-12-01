package a2a

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv/push"
	"github.com/a2aproject/a2a-go/v2/a2asrv/taskstore"

	"behalf/bridge/internal/events"
)

type userKey struct{}

func asUser(u string) context.Context { return context.WithValue(context.Background(), userKey{}, u) }

func testStore() (*cacheStore, *time.Time) {
	now := time.Unix(1_800_000_000, 0)
	s := newCacheStore(func(ctx context.Context) (string, error) {
		u, _ := ctx.Value(userKey{}).(string)
		return u, nil
	})
	s.now = func() time.Time { return now }
	return s, &now
}

func task(id string, st sdk.TaskState) *sdk.Task {
	return &sdk.Task{ID: sdk.TaskID(id), ContextID: "ctx", Status: sdk.TaskStatus{State: st},
		Metadata: map[string]any{"gno": map[string]any{"n": 1, "l": []any{"x"}}}}
}

func ids(ts []sdk.TaskID) []string {
	var out []string
	for _, t := range ts {
		out = append(out, string(t))
	}
	slices.Sort(out)
	return out
}

// The store keeps a2a-go InMemory semantics: owner isolation, versions,
// newest-first paging.
func TestCacheStoreSemantics(t *testing.T) {
	s, now := testStore()
	a, b := asUser("a"), asUser("b")
	for i := 0; i < 5; i++ {
		if _, err := s.Create(a, task(fmt.Sprint("t", i), sdk.TaskStateWorking)); err != nil {
			t.Fatal(err)
		}
		*now = now.Add(time.Second)
	}
	if _, err := s.Create(a, task("t0", sdk.TaskStateWorking)); !errors.Is(err, taskstore.ErrTaskAlreadyExists) {
		t.Fatal(err)
	}
	if _, err := s.Get(b, "t0"); !errors.Is(err, sdk.ErrTaskNotFound) {
		t.Fatalf("other owner: %v", err)
	}
	st, err := s.Get(a, "t1")
	if err != nil || st.Version != 1 || st.User != "a" {
		t.Fatal(st, err)
	}
	st.Task.Status.State = sdk.TaskStateCompleted
	if v, err := s.Update(a, &taskstore.UpdateRequest{Task: st.Task, PrevVersion: 1}); err != nil || v != 2 {
		t.Fatal(v, err)
	}
	if _, err := s.Update(a, &taskstore.UpdateRequest{Task: st.Task, PrevVersion: 1}); !errors.Is(err, taskstore.ErrConcurrentModification) {
		t.Fatal(err)
	}
	if _, err := s.Update(b, &taskstore.UpdateRequest{Task: st.Task}); !errors.Is(err, sdk.ErrTaskNotFound) {
		t.Fatal(err)
	}
	bad := task("bad", sdk.TaskStateWorking)
	bad.Metadata = map[string]any{"x": struct{}{}}
	if _, err := s.Create(a, bad); err == nil {
		t.Fatal("non-JSON metadata accepted")
	}
	var got []string
	tok := ""
	for {
		l, err := s.List(a, &sdk.ListTasksRequest{PageSize: 2, PageToken: tok})
		if err != nil || l.TotalSize != 5 {
			t.Fatal(l, err)
		}
		for _, tk := range l.Tasks {
			got = append(got, string(tk.ID))
		}
		if tok = l.NextPageToken; tok == "" {
			break
		}
	}
	if want := []string{"t1", "t4", "t3", "t2", "t0"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("order %v, want %v", got, want)
	}
	if l, err := s.List(b, &sdk.ListTasksRequest{}); err != nil || len(l.Tasks) != 0 {
		t.Fatal(l, err)
	}
	if l, err := s.List(a, &sdk.ListTasksRequest{Status: sdk.TaskStateCompleted}); err != nil || len(l.Tasks) != 1 {
		t.Fatal(l, err)
	}
}

func TestCacheStorePrune(t *testing.T) {
	s, now := testStore()
	a := asUser("a")
	add := func(id string, st sdk.TaskState) {
		if _, err := s.Create(a, task(id, st)); err != nil {
			t.Fatal(err)
		}
		*now = now.Add(time.Minute)
	}
	add("done-old", sdk.TaskStateCompleted)
	add("open-old", sdk.TaskStateInputRequired)
	add("kept-old", sdk.TaskStateFailed)
	add("done-new", sdk.TaskStateCanceled)
	add("open-new", sdk.TaskStateWorking)
	keep := func(id sdk.TaskID) bool { return id == "kept-old" }

	// TTL: only terminal tasks older than the TTL go; kept ones stay.
	*now = now.Add(-time.Minute)
	gone := s.prune(150*time.Second, 0, keep)
	if want := []string{"done-old"}; !reflect.DeepEqual(ids(gone), want) {
		t.Fatalf("ttl pruned %v, want %v", ids(gone), want)
	}
	// Cap: terminal first, then the least recently updated open task.
	add("open-newest", sdk.TaskStateWorking)
	gone = s.prune(time.Hour, 3, keep)
	if want := []string{"done-new", "open-old"}; !reflect.DeepEqual(ids(gone), want) || s.count() != 3 {
		t.Fatalf("cap pruned %v (left %d), want %v", ids(gone), s.count(), want)
	}
	if _, err := s.Get(a, "kept-old"); err != nil {
		t.Fatal(err)
	}
	// Forgotten tasks can be created again (re-import from the chain).
	if _, err := s.Create(a, task("open-old", sdk.TaskStateWorking)); err != nil {
		t.Fatal(err)
	}
}

func TestPruneDropsPushConfigs(t *testing.T) {
	s, now := testStore()
	a := asUser("a")
	s.Create(a, task("t", sdk.TaskStateCompleted))
	s.Create(a, task("u", sdk.TaskStateWorking))
	p := push.NewInMemoryStore()
	for _, id := range []sdk.TaskID{"t", "u"} {
		if _, err := p.Save(a, id, &sdk.PushConfig{URL: "https://example.com/hook"}); err != nil {
			t.Fatal(err)
		}
	}
	*now = now.Add(2 * time.Hour)
	forgetPushes(a, p, s.prune(time.Hour, 0, func(sdk.TaskID) bool { return false }))
	if l, _ := p.List(a, "t"); len(l) != 0 {
		t.Fatalf("pruned task keeps %d push configs", len(l))
	}
	if l, _ := p.List(a, "u"); len(l) != 1 {
		t.Fatalf("open task lost its push config")
	}
}

func TestPendingApprovals(t *testing.T) {
	e := func(typ, task string) events.Event {
		return events.Event{Type: typ, Attrs: map[string]string{"task": task}}
	}
	evs := []events.Event{
		e("ApprovalRequested", "1.a.1"),
		e("ApprovalRequested", "1.b.2"),
		e("ApprovalGranted", "1.a.1"),
		e("ApprovalRequested", "1.c.3"),
		e("ApprovalRejected", "1.c.3"),
		e("ApprovalRequested", "1.d.4"),
		e("ApprovalCancelled", "1.d.4"),
		e("ApprovalRequested", "2.e.5"),
		e("ApprovalExpired", "2.e.5"),
		e("ApprovalRequested", "2.f.6"),
		e("ApprovalExpired", "9.old.1"),
	}
	if got, want := pendingApprovals(evs), []string{"1.b.2", "2.f.6"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestPageTokenIDWithUnderscore(t *testing.T) {
	at := time.Unix(1_800_000_000, 123).UTC()
	for _, id := range []sdk.TaskID{"1.pay_big.3", "a_b_c", "plain"} {
		gotAt, gotID, err := decodePageToken(encodePageToken(at, id))
		if err != nil || gotID != id || !gotAt.Equal(at) {
			t.Errorf("%s: %v %s %v", id, gotAt, gotID, err)
		}
	}
	s, now := testStore()
	a := asUser("a")
	for _, id := range []string{"1.p_a.1", "1.p_b.2", "1.p_c.3"} {
		s.Create(a, task(id, sdk.TaskStateInputRequired))
		*now = now.Add(time.Second)
	}
	l, err := s.List(a, &sdk.ListTasksRequest{PageSize: 1})
	if err != nil {
		t.Fatal(err)
	}
	l, err = s.List(a, &sdk.ListTasksRequest{PageSize: 1, PageToken: l.NextPageToken})
	if err != nil || len(l.Tasks) != 1 || l.Tasks[0].ID != "1.p_b.2" {
		t.Fatalf("second page %+v, %v", l, err)
	}
}
