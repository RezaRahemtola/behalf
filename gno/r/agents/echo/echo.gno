// Package echo is an A2A agent that exercises every task state.
package echo

import (
	"chain"
	"chain/runtime"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"gno.land/p/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/a2a/v0"
	"gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/v0"
)

const (
	path     = "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/echo/v0"
	maxInput = 1024
	maxID    = 64
	skill    = "echo"
)

var store = a2a.NewStore()

func init(cur realm) {
	agents.Register(cross(cur), "echo", path, "github.com/RezaRahemtola/behalf@dev", "a2a="+path)
}

// sessionInfo is replaced by tests.
var sessionInfo = runtime.GetSessionInfo

// callerID is the session key for session-signed txs, the address for other
// users and the package path for realms.
func callerID(cur realm) string {
	prev := cur.Previous()
	if prev.IsUser() {
		if key, _, _, isSession := sessionInfo(); isSession {
			return key.String()
		}
		return prev.Address().String()
	}
	return prev.PkgPath()
}

// validID accepts behalf's paymentID charset; empty is allowed.
func validID(id string) bool {
	if len(id) > maxID {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == ':' || c == '-') {
			return false
		}
	}
	return true
}

func hashHex(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// SubmitTask runs the echo skill and returns the task JSON, or "bad_request",
// "unauthorized" or "bad_state". A repeated taskID continues an INPUT_REQUIRED
// task of the same client and contextID.
func SubmitTask(cur realm, taskID, skillID, contextID, input string) string {
	if skillID != skill || len(input) > maxInput || !validID(taskID) || !validID(contextID) {
		return "bad_request"
	}
	now := time.Now().Unix()
	client := callerID(cur)
	if taskID != "" {
		if t, ok := store.Get(taskID); ok {
			if t.Client != client {
				return "unauthorized"
			}
			if t.State != a2a.StateInputRequired || t.ContextID != contextID {
				return "bad_state"
			}
			move(t, a2a.StateWorking, "continued", now)
			complete(t, input, now)
			return GetTaskStatus(taskID)
		}
	}
	t, err := store.Submit(taskID, client, path, skill, contextID, hashHex(input), "", 0, now)
	if err != nil {
		return "bad_request"
	}
	emitTask(t, a2a.StateSubmitted)
	switch {
	case strings.HasPrefix(input, "fail"):
		move(t, a2a.StateFailed, "failed as requested", now)
	case strings.HasPrefix(input, "input"):
		move(t, a2a.StateInputRequired, "more input required", now)
	case strings.HasPrefix(input, "reject"):
		move(t, a2a.StateRejected, "rejected as requested", now)
	default:
		move(t, a2a.StateWorking, "working", now)
		complete(t, input, now)
	}
	return GetTaskStatus(t.ID)
}

func complete(t *a2a.Task, input string, now int64) {
	store.SetArtifact(t.ID, hashHex(input), "data:text/plain,"+input)
	move(t, a2a.StateCompleted, "done", now)
}

// move is store.Move plus its TaskUpdated event.
func move(t *a2a.Task, to a2a.State, note string, now int64) error {
	if err := store.Move(t.ID, to, note, now); err != nil {
		return err
	}
	emitTask(t, to)
	return nil
}

// emitTask emits TaskUpdated; bridges re-read the task with GetTaskStatus.
func emitTask(t *a2a.Task, s a2a.State) {
	chain.Emit("TaskUpdated", "task", t.ID, "state", string(s), "context", t.ContextID, "client", t.Client)
}

// GetTaskStatus returns the task JSON or "{}" when unknown.
func GetTaskStatus(taskID string) string {
	t, ok := store.Get(taskID)
	if !ok {
		return "{}"
	}
	return t.JSON()
}

// CancelTask cancels a non-terminal task; only its client may cancel. Returns
// the task JSON or "unauthorized", "bad_state", "not_found".
func CancelTask(cur realm, taskID string) string {
	t, ok := store.Get(taskID)
	if !ok {
		return "not_found"
	}
	if t.Client != callerID(cur) {
		return "unauthorized"
	}
	if move(t, a2a.StateCanceled, "canceled by client", time.Now().Unix()) != nil {
		return "bad_state"
	}
	return GetTaskStatus(taskID)
}

func card() a2a.Card {
	return a2a.Card{
		Name:        "echo",
		Description: "Test agent that exercises every A2A task state. Input prefixes: complete, fail, input, reject.",
		URL:         path,
		Version:     "1.0.0",
		Skills: []a2a.Skill{{
			ID: skill, Name: "Echo", Description: "Echoes the input or ends in the state named by its prefix.",
			Tags: []string{"test"},
		}},
	}
}

// AgentCard returns the A2A agent card JSON.
func AgentCard() string { return card().JSON() }

const recentTasks = 10

// Render serves the agent card with recent tasks at "" and a task page at
// "task/<id>"; GetTaskStatus and AgentCard stay the machine-readable forms.
func Render(p string) string {
	if i := strings.IndexByte(p, '?'); i >= 0 {
		p = p[:i]
	}
	switch {
	case p == "":
		return card().Markdown() + "- **Track record**: [agent registry profile](" + agents.ProfileLink(path) + ")\n" + "\n" + store.RecentMarkdown(path, recentTasks)
	case strings.HasPrefix(p, "task/"):
		if t, ok := store.Get(p[len("task/"):]); ok {
			return t.Markdown(path)
		}
		return "task not found"
	}
	return "not found"
}
