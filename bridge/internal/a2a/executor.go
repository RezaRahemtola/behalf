package a2a

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"

	"behalf/bridge/internal/chain"
)

// Chain is the part of *chain.Client the A2A server uses.
type Chain interface {
	CallWith(ctx context.Context, s chain.Signer, o chain.TxOpts, pkg, fn string, args ...string) (res, txHash string, err error)
	QEvalCall(ctx context.Context, pkg, fn string, args ...string) (string, error)
	TxResult(ctx context.Context, hash string) (*chain.TxStatus, error)
}

// maxInput and validToken mirror the realm agents' SubmitTask checks.
const maxInput = 1024

func validToken(s string) bool {
	if len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == ':' || c == '-') {
			return false
		}
	}
	return true
}

// backend is one agent's chain side.
type backend struct {
	name, realm string
	chain       Chain
	opts        chain.TxOpts
	skills      []string
	pay         *payInfo
	hub         *hub
	log         *slog.Logger
	// tck maps a2a-tck scenario message ids to echo input prefixes.
	tck       bool
	approvals bool
	// canceled holds the CANCELED status a Cancel emitted, by task id, until
	// handler.CancelTask takes it.
	canceled sync.Map
	// executeEnd, when set (tests), runs as an Execute returns.
	executeEnd atomic.Pointer[func(sdk.TaskID)]

	poll           time.Duration
	resolveTimeout time.Duration
	watchTTL       time.Duration
}

// signer is the key that signs txs for ctx's caller.
func signer(ctx context.Context) (chain.Signer, error) {
	c := principal(ctx)
	if c == nil {
		return chain.Signer{}, sdk.ErrUnauthenticated
	}
	key, _ := ctx.Value(keyCtx{}).(string)
	return c.cs.signerFor(c, key)
}

// fetch reads a task from the chain.
func (b *backend) fetch(ctx context.Context, id sdk.TaskID) (*chainTask, error) {
	res, err := b.chain.QEvalCall(ctx, b.realm, "GetTaskStatus", string(id))
	if err != nil {
		return nil, err
	}
	return parseChainTask(res)
}

// emitter yields events to a2a-go and to the hub's subscribers, and keeps
// the last state it emitted.
type emitter struct {
	hub    *hub
	yield  func(sdk.Event, error) bool
	state  sdk.TaskState
	status sdk.TaskStatus
}

func (e *emitter) emit(evs ...sdk.Event) bool {
	for _, ev := range evs {
		switch v := ev.(type) {
		case *sdk.Task:
			e.state, e.status = v.Status.State, v.Status
		case *sdk.TaskStatusUpdateEvent:
			e.state, e.status = v.Status.State, v.Status
		}
		e.hub.publish(ev)
		if !e.yield(ev, nil) {
			return false
		}
	}
	return true
}

// reconcileWindow is how long a task the bridge failed for an unresolved tx
// is still polled: its tx can only commit while it may sit in a mempool.
const reconcileWindow = 10 * time.Minute

// realmExecutor runs SubmitTask/CancelTask txs for a realm agent. It only
// emits states read back from the chain, with one exception: a new task
// whose SubmitTask outcome stays unresolved (ResolveTimeout, ~2 min) is
// reported FAILED with metadata.gno.error, though the tx may still commit
// (the task is polled for reconcileWindow and then follows the chain).
// Until then an unknown broadcast outcome is shown as WORKING with
// metadata.gno.pending.
type realmExecutor struct{ *backend }

var _ a2asrv.AgentExecutor = realmExecutor{}

func (x realmExecutor) Execute(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[sdk.Event, error] {
	return func(yield func(sdk.Event, error) bool) {
		out := &emitter{hub: x.hub, yield: yield}
		x.hub.begin(ec.TaskID)
		defer x.hub.end(ec.TaskID)
		if f := x.executeEnd.Load(); f != nil {
			defer (*f)(ec.TaskID)
		}
		s, err := signer(ctx)
		if err != nil {
			x.refuse(ctx, ec, out, err)
			return
		}
		skill, input, err := x.input(ec.Message, ec.StoredTask, ec.Metadata)
		if err == nil && ec.StoredTask == nil && !validToken(ec.ContextID) {
			err = fmt.Errorf("%w: contextId must match [A-Za-z0-9_.:-]{0,64}", sdk.ErrInvalidParams)
		}
		if err == nil && ec.StoredTask != nil && ec.StoredTask.Status.State != sdk.TaskStateInputRequired {
			err = fmt.Errorf("%w: task %s is %s", sdk.ErrUnsupportedOperation, ec.TaskID, ec.StoredTask.Status.State)
		}
		if err != nil {
			x.refuse(ctx, ec, out, err)
			return
		}
		if x.tck && ec.StoredTask == nil && strings.HasPrefix(ec.Message.ID, tckReplyPrefix) {
			x.reply(ctx, ec, yield, input)
			return
		}
		var userMsg *sdk.Message
		if ec.StoredTask == nil {
			userMsg = ec.Message
		}
		res, hash, err := x.chain.CallWith(ctx, s, x.opts, x.realm, "SubmitTask",
			string(ec.TaskID), skill, ec.ContextID, input)
		x.finish(ctx, ec, out, "SubmitTask", res, hash, err, userMsg)
		if out.state != sdk.TaskStateUnspecified && !out.state.Terminal() {
			x.hub.watchFor(ec.TaskID, principal(ctx), x.watchTTL)
		}
	}
}

func (x realmExecutor) Cancel(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[sdk.Event, error] {
	return func(yield func(sdk.Event, error) bool) {
		x.hub.begin(ec.TaskID)
		defer x.hub.end(ec.TaskID)
		out := &emitter{hub: x.hub, yield: yield}
		defer x.noteCanceled(ec.TaskID, out)
		s, err := signer(ctx)
		if err != nil {
			yield(nil, err)
			return
		}
		res, hash, err := x.chain.CallWith(ctx, s, x.opts, x.realm, "CancelTask", string(ec.TaskID))
		x.finish(ctx, ec, out, "CancelTask", res, hash, err, nil)
	}
}

// noteCanceled records a Cancel that emitted CANCELED for handler.CancelTask.
func (b *backend) noteCanceled(id sdk.TaskID, out *emitter) {
	if out.state == sdk.TaskStateCanceled {
		b.canceled.Store(id, out.status)
	}
}

// finish turns a tx outcome into events. A refused or failed tx emits no
// state. An unknown SubmitTask outcome emits WORKING (pending), then the
// resolved chain state; if the tx never took effect, a new task ends FAILED
// and a continued one returns to its chain state. An unknown CancelTask
// outcome emits nothing until resolved.
func (b *backend) finish(ctx context.Context, ec *a2asrv.ExecutorContext, out *emitter, fn, res, hash string, err error, userMsg *sdk.Message) {
	prev := ec.StoredTask
	if fn == "CancelTask" && errors.Is(err, chain.ErrBroadcastUnknown) {
		b.log.Warn("tx outcome unknown", "fn", fn, "task", ec.TaskID, "tx", hash)
		ct, rerr := b.resolve(ctx, ec.TaskID, hash, historyLen(prev))
		if rerr != nil {
			out.yield(nil, fmt.Errorf("%w: CancelTask transaction %s: %v", sdk.ErrInternalError, hash, rerr))
			return
		}
		out.emit(ct.steps(b.realm, prev, nil, b.pay)...)
		return
	}
	switch {
	case err == nil:
		ct, perr := parseChainTask(res)
		if errors.Is(perr, errStatusOnly) {
			// The tx succeeded: a failed read-back must not report it as refused.
			full, ferr := b.fetch(ctx, ec.TaskID)
			if ferr != nil {
				b.log.Warn("read back after "+fn, "task", ec.TaskID, "err", ferr)
				full, ferr = b.resolve(ctx, ec.TaskID, hash, historyLen(prev))
			}
			if ferr != nil {
				b.log.Warn("read back after "+fn, "task", ec.TaskID, "err", ferr)
				ev := sdk.NewStatusUpdateEvent(ec, sdk.TaskStateFromString(ct.Status.State), nil)
				ev.Metadata = map[string]any{"gno": map[string]any{"realm": b.realm, "txHash": hash}}
				out.emit(ev)
				return
			}
			ct, perr = full, nil
		}
		var re *reasonError
		if errors.As(perr, &re) {
			if fn == "CancelTask" {
				b.refuse(ctx, ec, out, re.cancelError())
			} else {
				b.refuse(ctx, ec, out, re.sdkError())
			}
			return
		}
		if perr != nil {
			b.refuse(ctx, ec, out, fmt.Errorf("%w: %s result: %v", sdk.ErrInternalError, fn, perr))
			return
		}
		out.emit(ct.steps(b.realm, prev, userMsg, b.pay)...)
	case errors.Is(err, chain.ErrBroadcastUnknown):
		b.log.Warn("tx outcome unknown", "fn", fn, "task", ec.TaskID, "tx", hash)
		pending := pendingEvents(ec, prev, userMsg, b.realm, fn, hash)
		if !out.emit(pending...) {
			return
		}
		if prev == nil {
			prev = pending[0].(*sdk.Task)
		}
		ct, rerr := b.resolve(ctx, ec.TaskID, hash, historyLen(prev))
		if rerr != nil {
			b.hub.watchFor(ec.TaskID, principal(ctx), reconcileWindow)
			if ec.StoredTask != nil {
				b.refuse(ctx, ec, out, fmt.Errorf("%s transaction %s: %v", fn, hash, rerr))
				return
			}
			ev := sdk.NewStatusUpdateEvent(ec, sdk.TaskStateFailed,
				agentText(ec, fmt.Sprintf("%s transaction %s: %v", fn, hash, rerr)))
			ev.Metadata = map[string]any{"gno": map[string]any{"realm": b.realm, "txHash": hash, "pending": false, "error": rerr.Error()}}
			out.emit(ev)
			return
		}
		out.emit(ct.steps(b.realm, prev, nil, b.pay)...)
	default:
		var txErr *chain.TxError
		if errors.As(err, &txErr) {
			b.refuse(ctx, ec, out, fmt.Errorf("%w: %s transaction %s failed in %s: %s", sdk.ErrInternalError, fn, txErr.Hash, txErr.Phase, txErr.Log))
			return
		}
		b.refuse(ctx, ec, out, fmt.Errorf("%w: %s: %v", sdk.ErrInternalError, fn, err))
	}
}

// refuse reports err for a message or cancel that changed nothing on chain.
// For a new task, or a cancel, it is the call's error. For a message on an
// existing task it is a status event restoring the task's chain state with
// metadata.gno.error: an execution error would make a2a-go mark the task
// FAILED.
func (b *backend) refuse(ctx context.Context, ec *a2asrv.ExecutorContext, out *emitter, err error) {
	if ec.StoredTask == nil || ec.Message == nil {
		out.yield(nil, err)
		return
	}
	b.log.Warn("message refused", "task", ec.TaskID, "err", err)
	status, meta := ec.StoredTask.Status, map[string]any{}
	if g, ok := ec.StoredTask.Metadata["gno"].(map[string]any); ok {
		for k, v := range g {
			meta[k] = v
		}
	}
	if cur, ferr := b.fetch(ctx, ec.TaskID); ferr == nil {
		t := cur.toTask(b.realm, nil, b.pay)
		status, meta = t.Status, t.Metadata["gno"].(map[string]any)
	}
	delete(meta, "pending")
	meta["error"] = err.Error()
	out.emit(&sdk.TaskStatusUpdateEvent{TaskID: ec.TaskID, ContextID: ec.ContextID, Status: status, Metadata: map[string]any{"gno": meta}})
}

// pendingEvents announce a tx whose outcome is unknown: the task (if new) and
// WORKING marked pending with the tx hash. Nothing in them is a chain state.
func pendingEvents(ec *a2asrv.ExecutorContext, prev *sdk.Task, userMsg *sdk.Message, realm, fn, hash string) []sdk.Event {
	var evs []sdk.Event
	meta := map[string]any{"gno": map[string]any{"realm": realm, "txHash": hash, "pending": true}}
	if prev == nil {
		t := sdk.NewSubmittedTask(ec, userMsg)
		if userMsg == nil {
			t.History = nil
		}
		t.Metadata = meta
		evs = append(evs, t)
	}
	ev := sdk.NewStatusUpdateEvent(ec, sdk.TaskStateWorking,
		agentText(ec, fmt.Sprintf("%s sent in transaction %s; waiting for the chain to confirm it", fn, hash)))
	if prev != nil {
		g := map[string]any{}
		if old, ok := prev.Metadata["gno"].(map[string]any); ok {
			for k, v := range old {
				g[k] = v
			}
		}
		g["txHash"], g["pending"] = hash, true
		meta = map[string]any{"gno": g}
	}
	ev.Metadata = meta
	return append(evs, ev)
}

func agentText(ec *a2asrv.ExecutorContext, s string) *sdk.Message {
	return sdk.NewMessageForTask(sdk.MessageRoleAgent, ec, sdk.NewTextPart(s))
}

// resolve finds the outcome of a tx whose broadcast result was lost: the
// committed result, or a task read showing more than known history entries.
func (b *backend) resolve(ctx context.Context, id sdk.TaskID, hash string, known int) (*chainTask, error) {
	deadline := time.Now().Add(b.resolveTimeout)
	for {
		st, err := b.chain.TxResult(ctx, hash)
		if err != nil {
			b.log.Warn("tx lookup", "tx", hash, "err", err)
		}
		if st != nil {
			if st.Err != nil {
				return nil, fmt.Errorf("failed on chain: %s", st.Err.Log)
			}
			if v, err := chain.First(string(st.Data)); err == nil {
				ct, perr := parseChainTask(v)
				var re *reasonError
				switch {
				case perr == nil:
					return ct, nil
				case errors.Is(perr, errStatusOnly):
					if ct, err := b.fetch(ctx, id); err == nil {
						return ct, nil
					}
				case errors.As(perr, &re) && re.Code == "ok":
					return b.fetch(ctx, id)
				case errors.As(perr, &re):
					return nil, fmt.Errorf("refused by the realm: %s", re.Code)
				}
			}
		}
		if ct, err := b.fetch(ctx, id); err == nil && len(ct.History) > known {
			return ct, nil
		}
		if time.Now().After(deadline) {
			return nil, errors.New("not found on chain")
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(b.poll):
		}
	}
}

// input extracts the skill and realm input from a message. Text parts are the
// input. The skill comes from metadata "skill", a "<skill>:" text prefix, the
// task (on continuation) or the card's first skill.
func (b *backend) input(m *sdk.Message, stored *sdk.Task, reqMeta map[string]any) (skill, input string, err error) {
	if m == nil {
		return "", "", fmt.Errorf("%w: message required", sdk.ErrInvalidParams)
	}
	var texts []string
	for _, p := range m.Parts {
		if t, ok := p.Content.(sdk.Text); ok {
			texts = append(texts, string(t))
		}
	}
	if len(texts) == 0 {
		return "", "", fmt.Errorf("%w: %s takes text input", sdk.ErrUnsupportedContentType, b.name)
	}
	input = strings.Join(texts, "\n")
	skill = b.skills[0]
	if stored != nil {
		if g, ok := stored.Metadata["gno"].(map[string]any); ok {
			if s, ok := g["skill"].(string); ok && s != "" {
				skill = s
			}
		}
	}
	if s, ok := metaString(m.Metadata, "skill"); ok {
		skill = s
	} else if s, ok := metaString(reqMeta, "skill"); ok {
		skill = s
	} else if len(b.skills) > 1 {
		for _, s := range b.skills {
			if rest, ok := strings.CutPrefix(input, s+":"); ok {
				skill, input = s, strings.TrimSpace(rest)
				break
			}
		}
	}
	if !contains(b.skills, skill) {
		return "", "", fmt.Errorf("%w: unknown skill %q (have %s)", sdk.ErrInvalidParams, skill, strings.Join(b.skills, ", "))
	}
	if b.tck {
		input = tckInput(m.ID, input)
	}
	if len(input) > maxInput {
		return "", "", fmt.Errorf("%w: input over %d bytes", sdk.ErrInvalidParams, maxInput)
	}
	return skill, input, nil
}

// reply answers a message with the realm's read-only Reply: an agent
// message, no tx and no task.
func (b *backend) reply(ctx context.Context, ec *a2asrv.ExecutorContext, yield func(sdk.Event, error) bool, input string) {
	res, err := b.chain.QEvalCall(ctx, b.realm, "Reply", input)
	if err != nil {
		yield(nil, fmt.Errorf("%w: Reply: %v", sdk.ErrInternalError, err))
		return
	}
	m := sdk.NewMessage(sdk.MessageRoleAgent, sdk.NewTextPart(res))
	m.ContextID = ec.ContextID
	yield(m, nil)
}

// tckReplyPrefix is the a2a-tck scenario that expects a message, not a task.
const tckReplyPrefix = "tck-message-response"

// tckInput maps an a2a-tck scenario (named by the message id prefix) to the
// echo realm input that makes the realm itself produce the expected state,
// artifact or reply. Scenarios echo cannot express pass through unchanged.
// tck-artifact-file-url must be matched before tck-artifact-file.
func tckInput(messageID, input string) string {
	switch {
	case strings.HasPrefix(messageID, "tck-input-required"):
		return "input " + input
	case strings.HasPrefix(messageID, "tck-reject-task"):
		return "reject " + input
	case strings.HasPrefix(messageID, "tck-artifact-text"):
		return "Generated text content"
	case strings.HasPrefix(messageID, "tck-artifact-file-url"):
		return "artifact-url https://example.com/output.txt"
	case strings.HasPrefix(messageID, "tck-artifact-file"):
		return "artifact-file tck"
	case strings.HasPrefix(messageID, "tck-artifact-data"):
		return "artifact-data key=value&count=42"
	case strings.HasPrefix(messageID, tckReplyPrefix):
		return "Direct message response"
	}
	return input
}

func metaString(m map[string]any, k string) (string, bool) {
	s, ok := m[k].(string)
	return s, ok && s != ""
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// approvalsExecutor serves r/behalf approval tasks. They are created by
// Authorize, never by a message; cancel is the grant agent's own on-chain
// CancelTask, so only the session key that is the task's client may cancel.
type approvalsExecutor struct{ *backend }

func (x approvalsExecutor) Execute(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[sdk.Event, error] {
	return func(yield func(sdk.Event, error) bool) {
		x.refuse(ctx, ec, &emitter{hub: x.hub, yield: yield}, errApprovalsSend)
	}
}

func (x approvalsExecutor) Cancel(ctx context.Context, ec *a2asrv.ExecutorContext) iter.Seq2[sdk.Event, error] {
	return func(yield func(sdk.Event, error) bool) {
		client := ""
		if ec.StoredTask != nil {
			if g, ok := ec.StoredTask.Metadata["gno"].(map[string]any); ok {
				client, _ = g["client"].(string)
			}
		}
		s, err := signer(ctx)
		if err != nil || !s.IsSession() || client != s.Key().String() {
			yield(nil, fmt.Errorf("%w: only the grant agent's session key may cancel an approval request", sdk.ErrUnauthorized))
			return
		}
		x.hub.begin(ec.TaskID)
		defer x.hub.end(ec.TaskID)
		out := &emitter{hub: x.hub, yield: yield}
		defer x.noteCanceled(ec.TaskID, out)
		res, hash, err := x.chain.CallWith(ctx, s, x.opts, x.realm, "CancelTask", string(ec.TaskID))
		if err == nil {
			if res != "ok" {
				out.yield(nil, (&reasonError{Code: res}).cancelError())
				return
			}
			ct, ferr := x.fetch(ctx, ec.TaskID)
			if ferr != nil {
				out.yield(nil, fmt.Errorf("%w: read back after cancel: %v", sdk.ErrInternalError, ferr))
				return
			}
			out.emit(ct.steps(x.realm, ec.StoredTask, nil, nil)...)
			return
		}
		if errors.Is(err, chain.ErrBroadcastUnknown) {
			ct, rerr := x.resolve(ctx, ec.TaskID, hash, historyLen(ec.StoredTask))
			if rerr != nil {
				out.yield(nil, fmt.Errorf("%w: CancelTask transaction %s: %v", sdk.ErrInternalError, hash, rerr))
				return
			}
			out.emit(ct.steps(x.realm, ec.StoredTask, nil, nil)...)
			return
		}
		out.yield(nil, fmt.Errorf("%w: CancelTask: %v", sdk.ErrInternalError, err))
	}
}
