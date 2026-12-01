package a2a

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2aevent"
	"github.com/a2aproject/a2a-go/v2/a2asrv/push"
	"github.com/a2aproject/a2a-go/v2/a2asrv/taskstore"
)

// hub is one agent's live task state outside a2a-go executions: it fans
// events out to SubscribeToTask streams, applies chain changes seen outside
// an execution to the task store and sends their push notifications.
type hub struct {
	store  taskstore.Store
	pushes push.ConfigStore
	sender push.Sender
	log    *slog.Logger

	mu     sync.Mutex
	subs   map[sdk.TaskID]map[*subscriber]struct{}
	active map[sdk.TaskID]int
	watch  map[sdk.TaskID]watch
	// maxWatch bounds how long any task is polled from its first watch.
	maxWatch time.Duration

	applyMu sync.Mutex
}

// watch is a task the poller re-reads until until, as its owner.
// limit is fixed when the task is first watched; no refresh goes past it.
type watch struct {
	until time.Time
	limit time.Time
	owner *client
}

// subscriber is one SubscribeToTask stream. dropped is closed when it fell
// a full buffer behind; its stream then ends and the client resubscribes.
type subscriber struct {
	ch      chan sdk.Event
	dropped chan struct{}
	once    sync.Once
}

const subscriberBuffer = 64

func newHub(store taskstore.Store, pushes push.ConfigStore, sender push.Sender, maxWatch time.Duration, log *slog.Logger) *hub {
	return &hub{
		store: store, pushes: pushes, sender: sender, log: log, maxWatch: maxWatch,
		subs:   map[sdk.TaskID]map[*subscriber]struct{}{},
		active: map[sdk.TaskID]int{},
		watch:  map[sdk.TaskID]watch{},
	}
}

func (h *hub) subscribe(id sdk.TaskID) *subscriber {
	s := &subscriber{ch: make(chan sdk.Event, subscriberBuffer), dropped: make(chan struct{})}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.subs[id] == nil {
		h.subs[id] = map[*subscriber]struct{}{}
	}
	h.subs[id][s] = struct{}{}
	return s
}

func (h *hub) unsubscribe(id sdk.TaskID, s *subscriber) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.subs[id], s)
	if len(h.subs[id]) == 0 {
		delete(h.subs, id)
	}
}

// publish hands ev to the task's subscribers without blocking: a subscriber
// whose buffer is full is dropped.
func (h *hub) publish(ev sdk.Event) {
	id := ev.TaskInfo().TaskID
	h.mu.Lock()
	defer h.mu.Unlock()
	for s := range h.subs[id] {
		select {
		case s.ch <- ev:
		default:
			s.once.Do(func() { close(s.dropped) })
			delete(h.subs[id], s)
		}
	}
}

// begin marks a task as being changed by an a2a-go execution; apply leaves
// it alone until end, so the execution's store updates never race ours.
func (h *hub) begin(id sdk.TaskID) {
	h.mu.Lock()
	h.active[id]++
	h.mu.Unlock()
}

func (h *hub) end(id sdk.TaskID) {
	h.mu.Lock()
	if h.active[id]--; h.active[id] <= 0 {
		delete(h.active, id)
	}
	h.mu.Unlock()
}

func (h *hub) isActive(id sdk.TaskID) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.active[id] > 0
}

// watchFor keeps polling a task, as owner, until d from now, but never
// past maxWatch after the task was first watched.
func (h *hub) watchFor(id sdk.TaskID, owner *client, d time.Duration) {
	if owner == nil {
		return
	}
	now := time.Now()
	h.mu.Lock()
	defer h.mu.Unlock()
	w, ok := h.watch[id]
	if !ok {
		w = watch{limit: now.Add(h.maxWatch), owner: owner}
	}
	until := now.Add(d)
	if until.After(w.limit) {
		until = w.limit
	}
	if until.After(w.until) {
		w.until = until
	}
	h.watch[id] = w
}

func (h *hub) unwatch(id sdk.TaskID) {
	h.mu.Lock()
	delete(h.watch, id)
	h.mu.Unlock()
}

func (h *hub) watched() map[sdk.TaskID]watch {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make(map[sdk.TaskID]watch, len(h.watch))
	for k, v := range h.watch {
		out[k] = v
	}
	return out
}

// get returns the cached task, nil when the store has none.
func (h *hub) get(ctx context.Context, id sdk.TaskID) (*taskstore.StoredTask, error) {
	st, err := h.store.Get(ctx, id)
	if errors.Is(err, sdk.ErrTaskNotFound) {
		return nil, nil
	}
	return st, err
}

// apply brings the cached task to the chain state c: it stores, pushes and
// publishes the events between them. It does nothing while an execution owns
// the task, or when c is older than the cache (fewer history entries): the
// poller and the event loop read the chain concurrently, outside applyMu. A cached terminal task that the chain contradicts (a tx the
// bridge gave up on committed late) is replaced whole: a2a-go refuses
// updates to terminal tasks. ctx's principal must be the task's owner. It
// returns the cached task afterwards.
func (h *hub) apply(ctx context.Context, c *chainTask, realm string, pay *payInfo) (*sdk.Task, error) {
	id := sdk.TaskID(c.ID)
	h.applyMu.Lock()
	defer h.applyMu.Unlock()
	st, err := h.get(ctx, id)
	if err != nil {
		return nil, err
	}
	if h.isActive(id) {
		if st != nil {
			return st.Task, nil
		}
		return c.toTask(realm, nil, pay), nil
	}
	var prev *sdk.Task
	if st != nil {
		prev = st.Task
	}
	if prev != nil && len(c.History) < historyLen(prev) {
		return prev, nil
	}
	if prev != nil && prev.Status.State.Terminal() &&
		(string(prev.Status.State) != c.Status.State || historyLen(prev) != len(c.History)) {
		return h.replace(ctx, st, c, realm, pay)
	}
	for _, ev := range c.steps(realm, prev, nil, pay) {
		if st, err = h.write(ctx, st, ev); err != nil {
			return nil, err
		}
		h.notify(ctx, ev)
		h.publish(ev)
	}
	if st == nil {
		return c.toTask(realm, nil, pay), nil
	}
	return st.Task, nil
}

func (h *hub) replace(ctx context.Context, st *taskstore.StoredTask, c *chainTask, realm string, pay *payInfo) (*sdk.Task, error) {
	next := c.toTask(realm, st.Task.History, pay)
	ev := &sdk.TaskStatusUpdateEvent{TaskID: next.ID, ContextID: next.ContextID, Status: next.Status, Metadata: next.Metadata}
	if _, err := h.store.Update(ctx, &taskstore.UpdateRequest{Task: next, Event: ev, PrevTask: st.Task, PrevVersion: st.Version}); err != nil {
		return nil, err
	}
	for _, a := range next.Artifacts {
		h.notify(ctx, &sdk.TaskArtifactUpdateEvent{TaskID: next.ID, ContextID: next.ContextID, Artifact: a, LastChunk: true})
	}
	h.notify(ctx, ev)
	h.publish(ev)
	return next, nil
}

func (h *hub) write(ctx context.Context, st *taskstore.StoredTask, ev sdk.Event) (*taskstore.StoredTask, error) {
	if st == nil {
		task, ok := ev.(*sdk.Task)
		if !ok {
			return nil, errors.New("first event of an uncached task must be the task")
		}
		v, err := h.store.Create(ctx, task)
		if err != nil {
			return nil, err
		}
		return &taskstore.StoredTask{Task: task, Version: v}, nil
	}
	next, err := a2aevent.ApplyUpdate(st.Task, ev)
	if err != nil {
		return nil, err
	}
	v, err := h.store.Update(ctx, &taskstore.UpdateRequest{Task: next, Event: ev, PrevTask: st.Task, PrevVersion: st.Version})
	if err != nil {
		return nil, err
	}
	return &taskstore.StoredTask{Task: next, Version: v, User: st.User}, nil
}

// notify sends ev to the task's push configs; failures are logged only.
func (h *hub) notify(ctx context.Context, ev sdk.Event) {
	if h.pushes == nil || h.sender == nil {
		return
	}
	cfgs, err := h.pushes.List(ctx, ev.TaskInfo().TaskID)
	if err != nil {
		h.log.Warn("push configs", "task", ev.TaskInfo().TaskID, "err", err)
		return
	}
	for _, c := range cfgs {
		if err := h.sender.SendPush(ctx, c, ev); err != nil {
			h.log.Warn("push", "task", ev.TaskInfo().TaskID, "url", c.URL, "err", err)
		}
	}
}
