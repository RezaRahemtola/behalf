package a2a

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"mime"
	"strings"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"github.com/a2aproject/a2a-go/v2/a2asrv/push"
)

// handler wraps a2a-go's request handler: reads go to the chain, and it adds
// what stock a2a-go does not do for this bridge (content-type checks, empty
// task lists as [], subscriptions to tasks no execution is running for).
type handler struct {
	a2asrv.RequestHandler
	b        *backend
	card     *sdk.AgentCard
	clients  *clients
	pushes   push.ConfigStore
	maxOpen  int // open (non-terminal) tasks per client on this agent
	maxPushs int // push configs per task
}

var _ a2asrv.RequestHandler = (*handler)(nil)

// current returns the caller's task as the chain has it now, refreshing the
// cache. A task whose on-chain client is another client's key is not found.
// A task the chain no longer has (never existed, or garbage-collected) is
// served from the cache if the bridge saw it for this caller, else not found.
func (h *handler) current(ctx context.Context, id sdk.TaskID) (*sdk.Task, error) {
	if id == "" {
		return nil, fmt.Errorf("%w: missing task id", sdk.ErrInvalidParams)
	}
	cached, err := h.b.hub.get(ctx, id)
	if err != nil {
		return nil, err
	}
	ct, err := h.b.fetch(ctx, id)
	if err != nil {
		if cached != nil {
			if !errors.Is(err, errNoTask) {
				h.b.log.Warn("task read failed; serving cache", "task", id, "err", err)
			}
			return cached.Task, nil
		}
		var re *reasonError
		if errors.Is(err, errNoTask) || errors.As(err, &re) {
			return nil, fmt.Errorf("%w: %s", sdk.ErrTaskNotFound, id)
		}
		return nil, fmt.Errorf("%w: read task: %v", sdk.ErrInternalError, err)
	}
	if owner := h.clients.owner(ct); owner == nil || owner != principal(ctx) {
		return nil, fmt.Errorf("%w: %s", sdk.ErrTaskNotFound, id)
	}
	return h.b.hub.apply(ctx, ct, h.b.realm, h.b.pay)
}

func (h *handler) GetTask(ctx context.Context, req *sdk.GetTaskRequest) (*sdk.Task, error) {
	if req.HistoryLength != nil && *req.HistoryLength < 0 {
		return nil, fmt.Errorf("%w: historyLength must not be negative", sdk.ErrInvalidParams)
	}
	t, err := h.current(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	return trimHistory(t, req.HistoryLength), nil
}

func trimHistory(t *sdk.Task, n *int) *sdk.Task {
	if n == nil || *n >= len(t.History) {
		return t
	}
	c := *t
	if *n == 0 {
		c.History = []*sdk.Message{}
	} else {
		c.History = t.History[len(t.History)-*n:]
	}
	return &c
}

func (h *handler) ListTasks(ctx context.Context, req *sdk.ListTasksRequest) (*sdk.ListTasksResponse, error) {
	resp, err := h.RequestHandler.ListTasks(ctx, req)
	if err != nil {
		return nil, err
	}
	if resp.Tasks == nil {
		resp.Tasks = []*sdk.Task{}
	}
	return resp, nil
}

func (h *handler) CancelTask(ctx context.Context, req *sdk.CancelTaskRequest) (*sdk.Task, error) {
	t, err := h.current(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	if t.Status.State.Terminal() {
		return nil, fmt.Errorf("%w: task is %s", sdk.ErrTaskNotCancelable, t.Status.State)
	}
	h.b.canceled.Delete(req.ID)
	got, err := h.RequestHandler.CancelTask(ctx, req)
	st, canceled := h.b.canceled.LoadAndDelete(req.ID)
	if !errors.Is(err, sdk.ErrTaskNotCancelable) || !canceled {
		return got, err
	}
	// a2a-go resolves a cancel that overlaps the end of the task's own
	// execution to that execution's result, even when the Cancel it ran
	// canceled the task on chain.
	cur, cerr := h.current(ctx, req.ID)
	if cerr != nil {
		return got, err
	}
	if cur.Status.State != sdk.TaskStateCanceled {
		c := *cur
		c.Status = st.(sdk.TaskStatus)
		cur = &c
	}
	return cur, nil
}

func (h *handler) SendMessage(ctx context.Context, req *sdk.SendMessageRequest) (sdk.SendMessageResult, error) {
	if err := h.checkMessage(ctx, req); err != nil {
		return nil, err
	}
	return h.RequestHandler.SendMessage(ctx, req)
}

func (h *handler) SendStreamingMessage(ctx context.Context, req *sdk.SendMessageRequest) iter.Seq2[sdk.Event, error] {
	if err := h.checkMessage(ctx, req); err != nil {
		return func(yield func(sdk.Event, error) bool) { yield(nil, err) }
	}
	return h.RequestHandler.SendStreamingMessage(ctx, req)
}

// checkMessage refuses, before a2a-go creates or loads anything, every
// message the executor could not turn into a tx: an execution error on an
// existing task would make a2a-go mark it FAILED although the chain did not.
func (h *handler) checkMessage(ctx context.Context, req *sdk.SendMessageRequest) error {
	if req == nil || req.Message == nil {
		return nil
	}
	if h.b.approvals {
		return errApprovalsSend
	}
	for _, p := range req.Message.Parts {
		mt := partMediaType(p)
		if !acceptsMedia(h.card, mt) {
			return fmt.Errorf("%w: %s not in the agent's input modes", sdk.ErrUnsupportedContentType, mt)
		}
	}
	var stored *sdk.Task
	if id := req.Message.TaskID; id != "" {
		t, err := h.current(ctx, id)
		if err != nil {
			return err
		}
		if t.Status.State != sdk.TaskStateInputRequired {
			return fmt.Errorf("%w: task %s is %s, not waiting for input", sdk.ErrUnsupportedOperation, id, t.Status.State)
		}
		if c := req.Message.ContextID; c != "" && c != t.ContextID {
			return fmt.Errorf("%w: contextId does not match the task's", sdk.ErrInvalidParams)
		}
		stored = t
		if req.Config != nil && req.Config.PushConfig != nil {
			if err := h.pushRoom(ctx, id); err != nil {
				return err
			}
		}
	} else {
		if c := req.Message.ContextID; c != "" && !validToken(c) {
			return fmt.Errorf("%w: contextId must match [A-Za-z0-9_.:-]{0,64}", sdk.ErrInvalidParams)
		}
		if err := h.openRoom(ctx); err != nil {
			return err
		}
	}
	_, _, err := h.b.input(req.Message, stored, req.Metadata)
	return err
}

var errApprovalsSend = fmt.Errorf("%w: approval tasks are created by Behalf Authorize; get, subscribe or cancel them by id", sdk.ErrUnsupportedOperation)

// openRoom refuses a new task once the caller has maxOpen open ones here.
func (h *handler) openRoom(ctx context.Context) error {
	if h.maxOpen <= 0 {
		return nil
	}
	open, token := 0, ""
	for {
		l, err := h.RequestHandler.ListTasks(ctx, &sdk.ListTasksRequest{PageSize: 100, PageToken: token})
		if err != nil {
			return err
		}
		for _, t := range l.Tasks {
			if !t.Status.State.Terminal() {
				open++
			}
		}
		if token = l.NextPageToken; token == "" {
			break
		}
	}
	if open >= h.maxOpen {
		return fmt.Errorf("%w: %d open tasks on this agent; finish or cancel some first", sdk.ErrInvalidRequest, open)
	}
	return nil
}

// pushRoom refuses another push config for a task that has maxPushs.
func (h *handler) pushRoom(ctx context.Context, id sdk.TaskID) error {
	cfgs, err := h.pushes.List(ctx, id)
	if err != nil {
		return err
	}
	if h.maxPushs > 0 && len(cfgs) >= h.maxPushs {
		return fmt.Errorf("%w: at most %d push configs per task", sdk.ErrInvalidParams, h.maxPushs)
	}
	return nil
}

func partMediaType(p *sdk.Part) string {
	if p.MediaType != "" {
		return p.MediaType
	}
	switch p.Content.(type) {
	case sdk.Text:
		return "text/plain"
	case sdk.Data:
		return "application/json"
	}
	return "application/octet-stream"
}

// acceptsMedia matches mt against the card's default and skill input modes,
// ignoring case and parameters and honouring type/* and */*.
func acceptsMedia(c *sdk.AgentCard, mt string) bool {
	want := baseMedia(mt)
	modes := append([]string(nil), c.DefaultInputModes...)
	for _, s := range c.Skills {
		modes = append(modes, s.InputModes...)
	}
	for _, m := range modes {
		m = baseMedia(m)
		if m == want || m == "*/*" {
			return true
		}
		if typ, ok := strings.CutSuffix(m, "/*"); ok && strings.HasPrefix(want, typ+"/") {
			return true
		}
	}
	return false
}

func baseMedia(s string) string {
	if mt, _, err := mime.ParseMediaType(s); err == nil {
		return mt
	}
	return strings.ToLower(strings.TrimSpace(s))
}

// SubscribeToTask checks the task before the stream starts, so a missing or
// terminal task is a plain error. It streams the task, then every change
// until a terminal state, whether an execution or the chain watcher made it.
// The subscription starts before the snapshot is read, so no change between
// them is lost; changes the snapshot already holds are skipped.
func (h *handler) SubscribeToTask(ctx context.Context, req *sdk.SubscribeToTaskRequest) iter.Seq2[sdk.Event, error] {
	if req == nil {
		return func(yield func(sdk.Event, error) bool) { yield(nil, sdk.ErrInvalidParams) }
	}
	sub := h.b.hub.subscribe(req.ID)
	t, err := h.current(ctx, req.ID)
	if err == nil && t.Status.State.Terminal() {
		err = fmt.Errorf("%w: task is %s", sdk.ErrUnsupportedOperation, t.Status.State)
	}
	if err != nil {
		h.b.hub.unsubscribe(req.ID, sub)
		return func(yield func(sdk.Event, error) bool) { yield(nil, err) }
	}
	return func(yield func(sdk.Event, error) bool) {
		defer h.b.hub.unsubscribe(req.ID, sub)
		if !yield(t, nil) {
			return
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-sub.dropped:
				return
			case ev := <-sub.ch:
				if seen(t, ev) {
					continue
				}
				if !yield(ev, nil) || final(ev) {
					return
				}
			}
		}
	}
}

// seen reports an event already reflected in snapshot t.
func seen(t *sdk.Task, ev sdk.Event) bool {
	switch v := ev.(type) {
	case *sdk.Task:
		return true
	case *sdk.TaskArtifactUpdateEvent:
		for _, a := range t.Artifacts {
			if a.ID == v.Artifact.ID {
				return true
			}
		}
	case *sdk.TaskStatusUpdateEvent:
		ts, es := t.Status.Timestamp, v.Status.Timestamp
		return v.Status.State == t.Status.State && ts != nil && es != nil && !es.After(*ts)
	}
	return false
}

func final(ev sdk.Event) bool {
	switch v := ev.(type) {
	case *sdk.Task:
		return v.Status.State.Terminal()
	case *sdk.TaskStatusUpdateEvent:
		return v.Status.State.Terminal()
	}
	return false
}

// Push config operations need the task in the cache: import it first.

func (h *handler) CreateTaskPushConfig(ctx context.Context, req *sdk.PushConfig) (*sdk.PushConfig, error) {
	if _, err := h.current(ctx, req.TaskID); err != nil {
		return nil, err
	}
	if err := h.pushRoom(ctx, req.TaskID); err != nil {
		return nil, err
	}
	return h.RequestHandler.CreateTaskPushConfig(ctx, req)
}

func (h *handler) GetTaskPushConfig(ctx context.Context, req *sdk.GetTaskPushConfigRequest) (*sdk.PushConfig, error) {
	if _, err := h.current(ctx, req.TaskID); err != nil {
		return nil, err
	}
	return h.RequestHandler.GetTaskPushConfig(ctx, req)
}

func (h *handler) ListTaskPushConfigs(ctx context.Context, req *sdk.ListTaskPushConfigRequest) (*sdk.ListTaskPushConfigResponse, error) {
	if _, err := h.current(ctx, req.TaskID); err != nil {
		return nil, err
	}
	return h.RequestHandler.ListTaskPushConfigs(ctx, req)
}

func (h *handler) DeleteTaskPushConfig(ctx context.Context, req *sdk.DeleteTaskPushConfigRequest) error {
	if _, err := h.current(ctx, req.TaskID); err != nil {
		return err
	}
	return h.RequestHandler.DeleteTaskPushConfig(ctx, req)
}
