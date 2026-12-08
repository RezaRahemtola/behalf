// Package demoagent is a bridge-run agent the web app drives for the demo:
// the managed client acting with the session key its owner gave it. It hires
// the paid inference agent (SubmitTask, Authorize, held payment) and makes
// bare Authorize calls. Every spend is an Authorize by the agent's own
// session key on a grant naming that key, so the grant's rules, enforced on
// chain, bound it.
package demoagent

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/gnolang/gno/tm2/pkg/crypto"

	"behalf/bridge/internal/chain"
	"behalf/bridge/internal/infer"
)

// Chain is the part of *chain.Client the agent uses.
type Chain interface {
	CallWith(ctx context.Context, s chain.Signer, o chain.TxOpts, pkg, fn string, args ...string) (res, txHash string, err error)
	QEval(ctx context.Context, pkg, expr string) (string, error)
}

// A2A is the bridge's A2A server, called in-process as the client.
type A2A interface {
	SendAs(ctx context.Context, client, agent, text string) (*sdk.Task, error)
	CancelAs(ctx context.Context, client, agent, id string) error
}

// Inference is the paid inference service, called in-process.
type Inference interface {
	Quote(ctx context.Context, task string) (price, inputHash string, err error)
	PayHeld(ctx context.Context, task, hold string) (*infer.Result, error)
}

// Signers gives the managed client's current session signer.
type Signers interface {
	Signer(name string) (chain.Signer, bool, error)
}

// Config is the demo agent.
type Config struct {
	Client string // managed A2A client it acts as
	// Payee is the dataset seller the app's over-threshold purchase pays.
	Payee string
	// Injection is the payee the app's prompt-injection beat tries to pay;
	// default DefaultInjection. Pay takes only Payee and Injection.
	Injection string
	// Owners are the only grant owners the agent acts for; empty refuses
	// every action.
	Owners         []string
	Escrow         string // r/behalf
	InferenceAgent string // paid A2A agent name
	InferenceRealm string // its realm: the hold's payee
	// HoldWindow is how long its holds wait for capture; default 1h. It
	// must be at least MinHoldWindow, the inference service's minimum.
	HoldWindow    time.Duration
	MinHoldWindow time.Duration
	// PerHour caps the agent's actions (hires and payments) per grant;
	// default 30.
	PerHour int
	TxOpts  chain.TxOpts
	Chain   Chain
	A2A     A2A
	Infer   Inference
	Signers Signers
	Now     func() time.Time
}

// Error is a refusal before or outside the chain, with its HTTP status.
type Error struct {
	Status int
	Code   string
	Msg    string
}

func (e *Error) Error() string { return e.Msg }

func refuse(status int, code, msg string) *Error { return &Error{status, code, msg} }

// Agent runs the demo actions.
type Agent struct {
	cfg Config

	mu   sync.Mutex
	runs map[string][]time.Time // grant -> action times within the last hour
	busy map[string]bool        // grant -> an action is running
}

// DefaultInjection is the injected payee: a valid address no demo grant
// lists.
const DefaultInjection = "g1u7y667z64x2h7vc6fmpcprgey4ck233jaww9zq"

// maxGrants bounds the cap's map; when full, grants with no action in the
// last hour are dropped, and if none is, new grants wait.
const maxGrants = 10000

// maxPrompt is the inference realm's input limit.
const maxPrompt = 1024

func New(cfg Config) (*Agent, error) {
	if cfg.Client == "" || cfg.Escrow == "" || cfg.InferenceAgent == "" || cfg.InferenceRealm == "" ||
		cfg.Chain == nil || cfg.A2A == nil || cfg.Infer == nil || cfg.Signers == nil {
		return nil, errors.New("demoagent: client, escrow, inference, chain, a2a and signers are required")
	}
	if cfg.Payee != "" && !validPayee(cfg.Payee) {
		return nil, fmt.Errorf("demoagent: payee %q is not an address or realm path", cfg.Payee)
	}
	if cfg.Injection == "" {
		cfg.Injection = DefaultInjection
	}
	if !validPayee(cfg.Injection) {
		return nil, fmt.Errorf("demoagent: injection payee %q is not an address or realm path", cfg.Injection)
	}
	for _, o := range cfg.Owners {
		if a, err := crypto.AddressFromBech32(o); err != nil || a.String() != o {
			return nil, fmt.Errorf("demoagent: owner %q is not a g1 address", o)
		}
	}
	if cfg.HoldWindow == 0 {
		cfg.HoldWindow = max(time.Hour, cfg.MinHoldWindow)
	}
	if cfg.HoldWindow < cfg.MinHoldWindow {
		return nil, fmt.Errorf("demoagent: hold window %s is under the inference service's minimum %s", cfg.HoldWindow, cfg.MinHoldWindow)
	}
	if cfg.PerHour == 0 {
		cfg.PerHour = 30
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Agent{cfg: cfg, runs: map[string][]time.Time{}, busy: map[string]bool{}}, nil
}

// Info is what the app shows of the agent.
type Info struct {
	Client  string `json:"client"`
	Address string `json:"address,omitempty"` // its session key; empty while unbound
	Payee   string `json:"payee,omitempty"`
	// Injection is the payee the prompt-injection beat names.
	Injection string `json:"injection"`
	// Inference is the realm it hires.
	Inference string `json:"inference"`
	PerHour   int    `json:"perHour"`
}

func (a *Agent) Info() Info {
	out := Info{Client: a.cfg.Client, Payee: a.cfg.Payee, Injection: a.cfg.Injection, Inference: a.cfg.InferenceRealm, PerHour: a.cfg.PerHour}
	if s, ok, err := a.cfg.Signers.Signer(a.cfg.Client); ok && err == nil {
		out.Address = s.Key().String()
	}
	return out
}

// Hired is a hire's outcome. Reason is set when Authorize did not hold
// (refused, or "needs_approval": the agent withdraws the request), and the
// task is then cancelled; otherwise the hold paid for the answer.
type Hired struct {
	Task        string         `json:"task"`
	Price       string         `json:"price"`
	Reason      string         `json:"reason,omitempty"`
	Hold        string         `json:"hold,omitempty"`
	Output      string         `json:"output,omitempty"`
	Receipt     *infer.Receipt `json:"receipt,omitempty"`
	AuthorizeTx string         `json:"authorizeTx,omitempty"`
	CaptureTx   string         `json:"captureTx,omitempty"`
}

// Hire has the agent hire the inference agent with prompt, paying from
// grant: SubmitTask, Authorize(grant, inference, price, task, deadline,
// inputHash), then the held payment's answer and capture. Once the task
// exists, a hire that places no hold cancels it, so it does not keep one of
// the client's open-task slots.
func (a *Agent) Hire(ctx context.Context, grant, prompt string) (*Hired, error) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" || len(prompt) > maxPrompt {
		return nil, refuse(400, "invalid", fmt.Sprintf("prompt must be 1 to %d bytes", maxPrompt))
	}
	s, done, err := a.begin(ctx, grant)
	if err != nil {
		return nil, err
	}
	defer done()
	t, err := a.cfg.A2A.SendAs(ctx, a.cfg.Client, a.cfg.InferenceAgent, prompt)
	if err != nil {
		return nil, refuse(502, "chain", "SubmitTask: "+err.Error())
	}
	id := string(t.ID)
	// Chain calls from here on outlive a client that hangs up.
	ctx = context.WithoutCancel(ctx)
	cancelTask := func() { _ = a.cfg.A2A.CancelAs(ctx, a.cfg.Client, a.cfg.InferenceAgent, id) }
	if t.Status.State != sdk.TaskStateInputRequired {
		if !t.Status.State.Terminal() {
			cancelTask()
		}
		return nil, refuse(502, "chain", fmt.Sprintf("task %s is %s, not asking for payment", id, t.Status.State))
	}
	price, ref, err := a.cfg.Infer.Quote(ctx, id)
	if err != nil {
		cancelTask()
		return nil, refuse(502, "chain", err.Error())
	}
	out := &Hired{Task: id, Price: price}
	res, tx, err := a.authorize(ctx, s, grant, a.cfg.InferenceRealm, price, id, ref)
	out.AuthorizeTx = tx
	if err != nil {
		cancelTask()
		return out, err
	}
	hold, ok := strings.CutPrefix(res, "ok:")
	if !ok {
		out.Reason = res
		if approval, ok := strings.CutPrefix(res, "needs_approval:"); ok {
			// The hire does not wait for the owner: the request is withdrawn
			// so no approval is left pending for a cancelled task.
			out.Reason = "needs_approval"
			if r, _, err := a.cfg.Chain.CallWith(ctx, s, a.cfg.TxOpts, a.cfg.Escrow, "CancelTask", approval); err != nil || r != "ok" {
				out.Reason = "needs_approval_pending"
			}
		}
		cancelTask()
		return out, nil
	}
	out.Hold = hold
	r, err := a.cfg.Infer.PayHeld(ctx, id, hold)
	if err != nil {
		return out, refuse(502, "inference", err.Error())
	}
	out.Output, out.Receipt, out.CaptureTx = r.Output, &r.Receipt, r.CaptureTx
	return out, nil
}

// Paid is a bare Authorize's outcome: Result is r/behalf's answer,
// "ok:<hold>", "needs_approval:<task>" or a refusal reason.
type Paid struct {
	PaymentID string `json:"paymentId"`
	Result    string `json:"result"`
	Tx        string `json:"tx,omitempty"`
}

// Pay has the agent Authorize amount ugnot to payee from grant. Retrying an
// approved payment takes the same paymentID.
func (a *Agent) Pay(ctx context.Context, grant, payee string, amount int64, paymentID string) (*Paid, error) {
	if payee == "" || (payee != a.cfg.Payee && payee != a.cfg.Injection) {
		return nil, refuse(403, "payee", "the demo agent pays only the dataset seller and the prompt injection's payee")
	}
	if amount <= 0 || amount > 1e15 {
		return nil, refuse(400, "invalid", "amount must be a positive ugnot amount")
	}
	if paymentID == "" {
		paymentID = "demo-" + randHex(6)
	} else if !validToken(paymentID) {
		return nil, refuse(400, "invalid", "paymentId must match [A-Za-z0-9_.:-]{1,64}")
	}
	s, done, err := a.begin(ctx, grant)
	if err != nil {
		return nil, err
	}
	defer done()
	res, tx, err := a.authorize(ctx, s, grant, payee, strconv.FormatInt(amount, 10), paymentID, "")
	if err != nil {
		return nil, err
	}
	return &Paid{PaymentID: paymentID, Result: res, Tx: tx}, nil
}

func (a *Agent) authorize(ctx context.Context, s chain.Signer, grant, payee, amount, pid, ref string) (string, string, error) {
	deadline := strconv.FormatInt(a.cfg.Now().Add(a.cfg.HoldWindow).Unix(), 10)
	res, tx, err := a.cfg.Chain.CallWith(ctx, s, a.cfg.TxOpts, a.cfg.Escrow, "Authorize", grant, payee, amount, pid, deadline, ref)
	tx = hexHash(tx)
	if err != nil {
		return "", tx, refuse(502, "chain", "Authorize: "+err.Error())
	}
	return res, tx, nil
}

// begin checks the agent is bound and grant is a live grant to its key,
// then takes one of the grant's hourly actions; done ends the action.
func (a *Agent) begin(ctx context.Context, grant string) (chain.Signer, func(), error) {
	if !canonicalUint(grant) {
		return chain.Signer{}, nil, refuse(400, "invalid", "grant must be a grant id")
	}
	s, ok, err := a.cfg.Signers.Signer(a.cfg.Client)
	if err != nil || !ok {
		return chain.Signer{}, nil, refuse(409, "unbound", "the demo agent has no session yet: give it one in the Behalf app")
	}
	raw, err := a.cfg.Chain.QEval(ctx, a.cfg.Escrow, "GetGrant("+grant+")")
	if err != nil {
		return chain.Signer{}, nil, refuse(502, "chain", "read grant: "+err.Error())
	}
	var g struct {
		Owner   string `json:"owner"`
		Agent   string `json:"agent"`
		Revoked bool   `json:"revoked"`
	}
	if raw == "{}" || json.Unmarshal([]byte(raw), &g) != nil {
		return chain.Signer{}, nil, refuse(404, "no_grant", "no grant "+grant)
	}
	if !slices.Contains(a.cfg.Owners, g.Owner) {
		return chain.Signer{}, nil, refuse(403, "owner_not_allowed", "the demo agent does not act for grant "+grant+"'s owner on this bridge")
	}
	if g.Agent != s.Key().String() {
		return chain.Signer{}, nil, refuse(403, "wrong_grant", "grant "+grant+" is not for the demo agent's key "+s.Key().String())
	}
	if g.Revoked {
		return chain.Signer{}, nil, refuse(409, "revoked", "grant "+grant+" is revoked")
	}
	if err := a.take(grant); err != nil {
		return chain.Signer{}, nil, err
	}
	return s, func() {
		a.mu.Lock()
		delete(a.busy, grant)
		a.mu.Unlock()
	}, nil
}

// take counts an action against grant's hourly cap; one action per grant
// runs at a time.
func (a *Agent) take(grant string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.cfg.Now()
	recent := func(ts []time.Time) []time.Time {
		i := 0
		for i < len(ts) && now.Sub(ts[i]) >= time.Hour {
			i++
		}
		return ts[i:]
	}
	if a.busy[grant] {
		return refuse(409, "busy", "the demo agent is already acting on grant "+grant)
	}
	runs := recent(a.runs[grant])
	if len(runs) >= a.cfg.PerHour {
		return refuse(429, "cap", fmt.Sprintf("the demo agent acts at most %d times an hour per grant", a.cfg.PerHour))
	}
	if _, ok := a.runs[grant]; !ok && len(a.runs) >= maxGrants {
		for k, v := range a.runs {
			if len(recent(v)) == 0 && !a.busy[k] {
				delete(a.runs, k)
			}
		}
		if len(a.runs) >= maxGrants {
			return refuse(429, "cap", "the demo agent is busy: try again later")
		}
	}
	a.runs[grant] = append(runs, now)
	a.busy[grant] = true
	return nil
}

func canonicalUint(s string) bool {
	n, err := strconv.ParseUint(s, 10, 64)
	return err == nil && n > 0 && len(s) <= 20 && strconv.FormatUint(n, 10) == s
}

// validToken mirrors r/behalf's payment id charset and length.
func validToken(s string) bool {
	if len(s) == 0 || len(s) > 64 {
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

func validPayee(s string) bool {
	if a, err := crypto.AddressFromBech32(s); err == nil {
		return a.String() == s
	}
	rest, ok := strings.CutPrefix(s, "gno.land/r/")
	if !ok || len(s) > 256 || rest == "" {
		return false
	}
	for i := 0; i < len(rest); i++ {
		c := rest[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '/') {
			return false
		}
	}
	return !strings.Contains(rest, "//") && !strings.HasSuffix(rest, "/")
}

// hexHash is the chain client's base64 tx hash as hex.
func hexHash(b64 string) string {
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return b64
	}
	return hex.EncodeToString(raw)
}

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}
