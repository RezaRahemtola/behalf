package a2a

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
)

// chainTask is the task JSON of p/a2a (Task.JSON / PaymentJSON).
type chainTask struct {
	ID        string `json:"id"`
	ContextID string `json:"contextId"`
	Status    struct {
		State     string `json:"state"`
		Timestamp string `json:"timestamp"`
		Message   string `json:"message"`
	} `json:"status"`
	Artifacts []struct {
		ID    string `json:"artifactId"`
		Parts []struct {
			Kind string `json:"kind"`
			Text string `json:"text"`
		} `json:"parts"`
		Metadata map[string]any `json:"metadata"`
	} `json:"artifacts"`
	History []chainEvent `json:"history"`
	// Kept raw so every metadata.gno field reaches the client unchanged.
	Metadata map[string]json.RawMessage `json:"metadata"`
}

type chainEvent struct {
	State     string `json:"state"`
	Timestamp string `json:"timestamp"`
	Note      string `json:"note"`
}

// errNoTask is GetTaskStatus's "{}": unknown, or garbage-collected.
var errNoTask = errors.New("no such task on chain")

// errStatusOnly is a state-changing call's {"id","status"} result, returned
// with that partial task: the full task must be read back with GetTaskStatus.
var errStatusOnly = errors.New("status-only task result")

// parseChainTask decodes a GetTaskStatus/SubmitTask result. Reason codes
// (bad_request, unauthorized, ...) are returned as *reasonError.
func parseChainTask(s string) (*chainTask, error) {
	s = strings.TrimSpace(s)
	if s == "{}" {
		return nil, errNoTask
	}
	if !strings.HasPrefix(s, "{") {
		return nil, &reasonError{Code: s}
	}
	var t chainTask
	if err := json.Unmarshal([]byte(s), &t); err != nil {
		return nil, fmt.Errorf("task json: %w", err)
	}
	if t.ID != "" && len(t.History) == 0 && t.Status.State != "" {
		return &t, errStatusOnly
	}
	if t.ID == "" || len(t.History) == 0 {
		return nil, fmt.Errorf("task json: missing id or history")
	}
	return &t, nil
}

// reasonError is a realm reason code returned instead of a task.
type reasonError struct{ Code string }

func (e *reasonError) Error() string { return "realm returned " + e.Code }

// sdkError maps a realm reason code to the matching A2A error.
func (e *reasonError) sdkError() error {
	var base error
	switch strings.SplitN(e.Code, ":", 2)[0] {
	case "not_found":
		base = sdk.ErrTaskNotFound
	case "unauthorized":
		base = sdk.ErrUnauthorized
	case "bad_state":
		base = sdk.ErrTaskNotCancelable
	default:
		base = sdk.ErrInvalidParams
	}
	return fmt.Errorf("%w: realm returned %s", base, e.Code)
}

// cancelError is sdkError for a CancelTask refusal: "expired" (the request
// lapsed before the cancel) leaves a task that can no longer be canceled.
func (e *reasonError) cancelError() error {
	if e.Code == "expired" {
		return fmt.Errorf("%w: realm returned %s", sdk.ErrTaskNotCancelable, e.Code)
	}
	return e.sdkError()
}

func parseTime(s string) *time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return nil
	}
	t = t.UTC()
	return &t
}

// gnoMeta is the task's metadata.gno plus the realm path and the on-chain
// state history, the only record of intermediate states.
func (c *chainTask) gnoMeta(realm string) map[string]any {
	m := map[string]any{}
	if raw, ok := c.Metadata["gno"]; ok {
		_ = json.Unmarshal(raw, &m)
	}
	m["realm"] = realm
	hist := make([]any, len(c.History))
	for i, e := range c.History {
		hist[i] = map[string]any{"state": e.State, "timestamp": e.Timestamp, "note": e.Note}
	}
	m["history"] = hist
	return m
}

// historyLen is the number of on-chain history entries a mapped task carries.
func historyLen(t *sdk.Task) int {
	if t == nil {
		return 0
	}
	g, _ := t.Metadata["gno"].(map[string]any)
	h, _ := g["history"].([]any)
	return len(h)
}

// statusMessage is the agent message carrying a state's note. Its id is
// derived from the history position so remapping the same chain state
// yields an equal status.
func statusMessage(taskID, contextID string, i int, note string) *sdk.Message {
	if note == "" {
		return nil
	}
	m := sdk.NewMessage(sdk.MessageRoleAgent, sdk.NewTextPart(note))
	m.ID = taskID + ".s" + strconv.Itoa(i)
	m.TaskID = sdk.TaskID(taskID)
	m.ContextID = contextID
	return m
}

// artifactParts maps the realm's artifact URI to A2A parts. A data: URI
// carries its content inline: text/plain (or no type) as text,
// application/json as data, anything else as raw bytes; a name= parameter
// is the filename. Any other URI is a file URL named after its last path
// segment, typed by its extension.
func artifactParts(uri string) []*sdk.Part {
	if !strings.HasPrefix(uri, "data:") {
		p := sdk.NewFileURLPart(sdk.URL(uri), "")
		if u, err := url.Parse(uri); err == nil && u.Scheme != "" {
			if base := path.Base(u.Path); base != "." && base != "/" {
				p.Filename = base
				if mt, _, err := mime.ParseMediaType(mime.TypeByExtension(path.Ext(base))); err == nil {
					p.MediaType = mt
				}
			}
		}
		return []*sdk.Part{p}
	}
	head, data, ok := strings.Cut(uri[len("data:"):], ",")
	if !ok {
		return []*sdk.Part{sdk.NewTextPart(uri)}
	}
	params := strings.Split(head, ";")
	mt, name, b64 := strings.ToLower(params[0]), "", false
	for _, prm := range params[1:] {
		switch {
		case prm == "base64":
			b64 = true
		case strings.HasPrefix(prm, "name="):
			name, _ = url.PathUnescape(prm[len("name="):])
		}
	}
	// RFC 2397: non-base64 data is percent-encoded; raw text that is not
	// valid escaping is taken as is.
	content := []byte(data)
	if u, err := url.PathUnescape(data); err == nil && !b64 {
		content = []byte(u)
	}
	if b64 {
		dec, err := base64.StdEncoding.DecodeString(data)
		if err != nil {
			return []*sdk.Part{sdk.NewTextPart(uri)}
		}
		content = dec
	}
	var p *sdk.Part
	switch {
	case name != "":
		p = sdk.NewRawPart(content)
		p.Filename = name
		if mt == "" {
			mt = "text/plain"
		}
		p.MediaType = mt
	case mt == "" || mt == "text/plain":
		p = sdk.NewTextPart(string(content))
	case mt == "application/json":
		var v any
		if json.Unmarshal(content, &v) != nil {
			return []*sdk.Part{sdk.NewTextPart(string(content))}
		}
		p = sdk.NewDataPart(v)
	default:
		p = sdk.NewRawPart(content)
		p.MediaType = mt
	}
	return []*sdk.Part{p}
}

func (c *chainTask) artifacts() []*sdk.Artifact {
	out := make([]*sdk.Artifact, 0, len(c.Artifacts))
	for _, a := range c.Artifacts {
		art := &sdk.Artifact{ID: sdk.ArtifactID(a.ID), Metadata: map[string]any{}}
		for _, p := range a.Parts {
			art.Parts = append(art.Parts, artifactParts(p.Text)...)
			art.Metadata["uri"] = p.Text
		}
		if a.Metadata != nil {
			art.Metadata["hash"] = a.Metadata["hash"]
			if r, ok := receiptOf(a.Metadata["hash"]); ok {
				art.Metadata["hash"] = "sha256:" + r["sha256"].(string)
				art.Metadata["receipt"] = r
			}
		}
		art.Metadata = map[string]any{"gno": art.Metadata}
		out = append(out, art)
	}
	return out
}

// receiptOf reads a signed delivery receipt (infer.Receipt) recorded as an
// artifact's hash.
func receiptOf(v any) (map[string]any, bool) {
	s, ok := v.(string)
	if !ok || !strings.HasPrefix(s, "{") {
		return nil, false
	}
	var r map[string]any
	if json.Unmarshal([]byte(s), &r) != nil {
		return nil, false
	}
	if _, ok := r["sha256"].(string); !ok {
		return nil, false
	}
	if _, ok := r["sig"].(string); !ok {
		return nil, false
	}
	return r, true
}

// toTask maps the chain task to A2A. history is the A2A message history the
// bridge keeps (the chain stores only input hashes).
func (c *chainTask) toTask(realm string, history []*sdk.Message, pay *payInfo) *sdk.Task {
	last := len(c.History) - 1
	t := &sdk.Task{
		ID:        sdk.TaskID(c.ID),
		ContextID: c.ContextID,
		Artifacts: c.artifacts(),
		History:   history,
		Metadata:  map[string]any{"gno": c.gnoMeta(realm)},
		Status: sdk.TaskStatus{
			State:     sdk.TaskStateFromString(c.Status.State),
			Message:   statusMessage(c.ID, c.ContextID, last, c.Status.Message),
			Timestamp: parseTime(c.Status.Timestamp),
		},
	}
	inputHash, _ := t.Metadata["gno"].(map[string]any)["inputHash"].(string)
	pay.decorate(t.Status.Message, inputHash)
	return t
}

// steps returns the events that move prev (nil for a task the bridge has not
// emitted yet) to the chain state c, one status update per on-chain history
// entry not yet emitted. Every event carries only chain-confirmed state.
func (c *chainTask) steps(realm string, prev *sdk.Task, userMsg *sdk.Message, pay *payInfo) []sdk.Event {
	full := c.toTask(realm, nil, pay)
	info := sdk.TaskInfo{TaskID: full.ID, ContextID: full.ContextID}
	var evs []sdk.Event
	from := max(historyLen(prev), 1)
	if prev == nil {
		first := c.History[0]
		snap := &sdk.Task{
			ID: full.ID, ContextID: full.ContextID,
			Status: sdk.TaskStatus{State: sdk.TaskStateFromString(first.State), Timestamp: parseTime(first.Timestamp)},
		}
		if userMsg != nil {
			snap.History = []*sdk.Message{userMsg}
		}
		snap.Metadata = map[string]any{"gno": c.prefixMeta(realm, 1)}
		evs = append(evs, snap)
	}
	have := map[sdk.ArtifactID]bool{}
	if prev != nil {
		for _, a := range prev.Artifacts {
			have[a.ID] = true
		}
	}
	last := len(c.History) - 1
	for i := from; i <= last; i++ {
		if i == last {
			for _, a := range full.Artifacts {
				if !have[a.ID] {
					evs = append(evs, &sdk.TaskArtifactUpdateEvent{TaskID: info.TaskID, ContextID: info.ContextID, Artifact: a, LastChunk: true})
				}
			}
			ev := &sdk.TaskStatusUpdateEvent{TaskID: info.TaskID, ContextID: info.ContextID, Status: full.Status}
			ev.Metadata = map[string]any{"gno": full.Metadata["gno"]}
			evs = append(evs, ev)
			continue
		}
		e := c.History[i]
		ev := &sdk.TaskStatusUpdateEvent{
			TaskID: info.TaskID, ContextID: info.ContextID,
			Status: sdk.TaskStatus{
				State:     sdk.TaskStateFromString(e.State),
				Message:   statusMessage(c.ID, c.ContextID, i, e.Note),
				Timestamp: parseTime(e.Timestamp),
			},
		}
		ev.Metadata = map[string]any{"gno": c.prefixMeta(realm, i+1)}
		evs = append(evs, ev)
	}
	if from > last && prev != nil && changedBeyondHistory(prev, full) {
		// Same history, new artifact or metadata (e.g. a payment linked).
		for _, a := range full.Artifacts {
			if !have[a.ID] {
				evs = append(evs, &sdk.TaskArtifactUpdateEvent{TaskID: info.TaskID, ContextID: info.ContextID, Artifact: a, LastChunk: true})
			}
		}
		ev := &sdk.TaskStatusUpdateEvent{TaskID: info.TaskID, ContextID: info.ContextID, Status: full.Status}
		ev.Metadata = map[string]any{"gno": full.Metadata["gno"]}
		evs = append(evs, ev)
	}
	return evs
}

// prefixMeta is gnoMeta with the history cut to its first n entries.
func (c *chainTask) prefixMeta(realm string, n int) map[string]any {
	m := c.gnoMeta(realm)
	m["history"] = m["history"].([]any)[:n]
	return m
}

func changedBeyondHistory(prev, cur *sdk.Task) bool {
	if len(prev.Artifacts) != len(cur.Artifacts) || prev.Status.State != cur.Status.State {
		return true
	}
	pj, _ := json.Marshal(prev.Metadata["gno"])
	cj, _ := json.Marshal(cur.Metadata["gno"])
	return string(pj) != string(cj)
}

// payRe matches the inference realm's payment request note.
var payRe = regexp.MustCompile(`^payment required: ([0-9]+) ugnot to (\S+)$`)

// X402ExtensionURI identifies the a2a-x402 payment extension.
const X402ExtensionURI = "https://github.com/google-a2a/a2a-x402/v0.1"

// payInfo describes how this deployment takes payments for realm agents.
type payInfo struct {
	Network  string // "gno:<chain id>"
	Escrow   string // Behalf realm path
	Resource string // the agent's A2A URL
	// PayURL, when set, is the x402 endpoint a task is paid at:
	// PayURL + "/" + task id.
	PayURL string
	// MPPURL, when set, is the MPP gno charge endpoint a task is paid at:
	// MPPURL + "/" + task id.
	MPPURL string
}

// MPPDraft names the MPP payment method specification the mpp metadata
// follows (specs/mpp/draft-gno-charge-00.md).
const MPPDraft = "draft-gno-charge-00" // erc8004.MPPVersion

// decorate adds the a2a-x402 payment-required metadata to an agent message
// whose text is the realm's payment request. extra.ref is the task's input
// hash, which the paying hold's ref must equal; the 402 at resource carries
// the binding offer. With an MPP endpoint, mpp.payment.required names it as
// a second way to pay the same hold; its 402 carries the binding challenge.
func (p *payInfo) decorate(m *sdk.Message, inputHash string) {
	if p == nil || m == nil || len(m.Parts) != 1 {
		return
	}
	g := payRe.FindStringSubmatch(m.Parts[0].Text())
	if g == nil {
		return
	}
	resource := p.Resource
	if p.PayURL != "" {
		resource = p.PayURL + "/" + string(m.TaskID)
	}
	m.Metadata = map[string]any{
		"x402.payment.status": "payment-required",
		"x402.payment.required": map[string]any{
			"x402Version": 1,
			"accepts": []any{map[string]any{
				"scheme":            "auth-capture",
				"network":           p.Network,
				"maxAmountRequired": g[1],
				"asset":             "ugnot",
				"payTo":             g[2],
				"resource":          resource,
				"description":       m.Parts[0].Text(),
				"mimeType":          "text/plain",
				"maxTimeoutSeconds": 86400,
				"extra": map[string]any{
					"assetTransferMethod": "realm-call",
					"operatorType":        "custom",
					"captureMode":         "deferred",
					"escrowRealm":         p.Escrow,
					"escrow":              p.Escrow,
					"func":                "Authorize",
					"paymentId":           string(m.TaskID),
					"ref":                 inputHash,
				},
			}},
		},
	}
	if p.MPPURL != "" {
		m.Metadata["mpp.payment.required"] = map[string]any{
			"method":    "gno",
			"intent":    "charge",
			"spec":      MPPDraft,
			"resource":  p.MPPURL + "/" + string(m.TaskID),
			"amount":    g[1],
			"currency":  "ugnot",
			"recipient": g[2],
			"methodDetails": map[string]any{
				"chainId":     strings.TrimPrefix(p.Network, "gno:"),
				"escrowRealm": p.Escrow,
				"paymentId":   string(m.TaskID),
				"ref":         inputHash,
			},
		}
	}
}
