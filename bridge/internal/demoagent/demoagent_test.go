package demoagent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/gnolang/gno/tm2/pkg/crypto"

	"behalf/bridge/internal/chain"
	"behalf/bridge/internal/infer"
)

const (
	escrow    = "gno.land/r/g1ns/behalf/v0"
	inference = "gno.land/r/g1ns/agents/inference/v0"
	mnemonic  = "source bonus chronic canvas draft south burst lottery vacant surface solve popular case indicate oppose farm nothing bullet exhibit title speed wink action roast"
	mallory   = "g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5"
)

var now = time.Unix(1_800_000_000, 0)

type call struct {
	signer string
	fn     string
	args   []string
}

// fake is the chain, A2A server, inference service and session manager.
type fake struct {
	mu        sync.Mutex
	calls     []call
	grants    map[string]string
	authorize func(args []string) string
	signer    chain.Signer
	bound     bool
	sent      []string
	cancelled []string
	paid      []string
	n         int
}

func (f *fake) CallWith(_ context.Context, s chain.Signer, _ chain.TxOpts, pkg, fn string, args ...string) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call{s.Key().String(), pkg + "." + fn, args})
	if pkg != escrow || fn != "Authorize" {
		return "", "", fmt.Errorf("unexpected %s.%s", pkg, fn)
	}
	return f.authorize(args), "3q2+7w==", nil
}

func (f *fake) QEval(_ context.Context, pkg, expr string) (string, error) {
	id, ok := strings.CutPrefix(expr, "GetGrant(")
	if id, ok2 := strings.CutSuffix(id, ")"); ok && ok2 && pkg == escrow {
		if g, ok := f.grants[id]; ok {
			return g, nil
		}
		return "{}", nil
	}
	return "", fmt.Errorf("unexpected qeval %s.%s", pkg, expr)
}

func (f *fake) SendAs(_ context.Context, client, agent, text string) (*sdk.Task, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if client != "app-agent" || agent != "inference" {
		return nil, errors.New("wrong client or agent")
	}
	f.n++
	f.sent = append(f.sent, text)
	return &sdk.Task{ID: sdk.TaskID(fmt.Sprintf("task-%d", f.n)), Status: sdk.TaskStatus{State: sdk.TaskStateInputRequired}}, nil
}

func (f *fake) CancelAs(_ context.Context, _, _, id string) error {
	f.mu.Lock()
	f.cancelled = append(f.cancelled, id)
	f.mu.Unlock()
	return nil
}

func (f *fake) Quote(_ context.Context, task string) (string, string, error) {
	return "100000", infer.InputRef(f.sent[len(f.sent)-1]), nil
}

func (f *fake) PayHeld(_ context.Context, task, hold string) (*infer.Result, error) {
	f.mu.Lock()
	f.paid = append(f.paid, task+" "+hold)
	f.mu.Unlock()
	return &infer.Result{Task: task, Output: "answer", Hold: hold, CaptureTx: "abcd", Receipt: infer.Receipt{Task: task}}, nil
}

func (f *fake) Signer(name string) (chain.Signer, bool, error) {
	if name != "app-agent" || !f.bound {
		return chain.Signer{}, false, nil
	}
	return f.signer, true, nil
}

func grantFor(agent string, revoked bool) string {
	return fmt.Sprintf(`{"id":3,"owner":"g1owner","agent":%q,"revoked":%v}`, agent, revoked)
}

func newAgent(t *testing.T, tune ...func(*Config)) (*Agent, *fake) {
	t.Helper()
	s, err := chain.MnemonicSigner(mnemonic)
	if err != nil {
		t.Fatal(err)
	}
	s = s.AsSession(crypto.MustAddressFromString(mallory))
	f := &fake{signer: s, bound: true, grants: map[string]string{
		"3": grantFor(s.Key().String(), false),
		"4": grantFor("g1someoneelse", false),
		"5": grantFor(s.Key().String(), true),
	}, authorize: func(args []string) string { return "ok:3/" + args[3] }}
	cfg := Config{
		Client: "app-agent", Payee: mallory, Escrow: escrow, InferenceAgent: "inference", InferenceRealm: inference,
		Chain: f, A2A: f, Infer: f, Signers: f, Now: func() time.Time { return now },
	}
	for _, fn := range tune {
		fn(&cfg)
	}
	a, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return a, f
}

func code(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return fmt.Sprint(err)
}

// A hire submits the task as the managed client, holds the task's price for
// it on the grant with ref = the input's hash and paymentId = the task id,
// then has the inference service serve it against that hold.
func TestHireSequence(t *testing.T) {
	a, f := newAgent(t)
	h, err := a.Hire(context.Background(), "3", "  summarize my week  ")
	if err != nil {
		t.Fatal(err)
	}
	if len(f.sent) != 1 || f.sent[0] != "summarize my week" {
		t.Fatalf("sent %q", f.sent)
	}
	if len(f.calls) != 1 {
		t.Fatalf("calls %+v", f.calls)
	}
	c := f.calls[0]
	want := []string{"3", inference, "100000", "task-1", fmt.Sprint(now.Add(time.Hour).Unix()), infer.InputRef("summarize my week")}
	if c.fn != escrow+".Authorize" || c.signer != f.signer.Key().String() || strings.Join(c.args, " ") != strings.Join(want, " ") {
		t.Fatalf("authorize %+v\nwant %v", c, want)
	}
	if h.Task != "task-1" || h.Hold != "3/task-1" || h.Price != "100000" || h.Output != "answer" || h.Receipt == nil ||
		h.CaptureTx != "abcd" || h.AuthorizeTx != "deadbeef" || h.Reason != "" {
		t.Fatalf("%+v", h)
	}
	if len(f.paid) != 1 || f.paid[0] != "task-1 3/task-1" {
		t.Fatalf("paid %v", f.paid)
	}
}

// A refused hold is reported with its reason and the task is cancelled; no
// payment is served.
func TestHireRefused(t *testing.T) {
	a, f := newAgent(t)
	f.authorize = func([]string) string { return "budget_exceeded" }
	h, err := a.Hire(context.Background(), "3", "hi")
	if err != nil || h.Reason != "budget_exceeded" || h.Hold != "" {
		t.Fatalf("%+v %v", h, err)
	}
	if len(f.cancelled) != 1 || f.cancelled[0] != "task-1" || len(f.paid) != 0 {
		t.Fatalf("cancelled %v paid %v", f.cancelled, f.paid)
	}
}

// Only live grants naming the agent's current key are spent from, and only
// while it is bound; nothing reaches the chain otherwise.
func TestGrantChecks(t *testing.T) {
	a, f := newAgent(t)
	ctx := context.Background()
	for grant, want := range map[string]string{"4": "wrong_grant", "5": "revoked", "9": "no_grant", "03": "invalid", "x": "invalid"} {
		if _, err := a.Hire(ctx, grant, "hi"); code(err) != want {
			t.Errorf("hire on %s: %v, want %s", grant, err, want)
		}
		if _, err := a.Pay(ctx, grant, mallory, 5, ""); code(err) != want {
			t.Errorf("pay on %s: %v, want %s", grant, err, want)
		}
	}
	f.bound = false
	if _, err := a.Pay(ctx, "3", mallory, 5, ""); code(err) != "unbound" {
		t.Fatalf("unbound: %v", err)
	}
	if len(f.calls) != 0 || len(f.sent) != 0 {
		t.Fatalf("reached the chain: %+v %v", f.calls, f.sent)
	}
	if i := a.Info(); i.Address != "" || i.Client != "app-agent" {
		t.Fatalf("unbound info %+v", i)
	}
}

// Pay is a bare Authorize: the chain's answer comes back as is, and a
// retry keeps the payment id.
func TestPay(t *testing.T) {
	a, f := newAgent(t)
	f.authorize = func(args []string) string {
		if args[1] == mallory {
			return "payee_not_allowed"
		}
		return "needs_approval:3." + args[3] + ".1"
	}
	ctx := context.Background()
	p, err := a.Pay(ctx, "3", mallory, 1_000_000, "")
	if err != nil || p.Result != "payee_not_allowed" || !strings.HasPrefix(p.PaymentID, "demo-") || p.Tx != "deadbeef" {
		t.Fatalf("%+v %v", p, err)
	}
	p, err = a.Pay(ctx, "3", "gno.land/r/g1ns/shop", 2_500_000, "dataset-1")
	if err != nil || p.Result != "needs_approval:3.dataset-1.1" || p.PaymentID != "dataset-1" {
		t.Fatalf("%+v %v", p, err)
	}
	c := f.calls[1].args
	if c[2] != "2500000" || c[3] != "dataset-1" || c[5] != "" {
		t.Fatalf("args %v", c)
	}
	for _, bad := range []struct {
		payee  string
		amount int64
		pid    string
	}{{"bob", 1, ""}, {"gno.land/r/../x", 1, ""}, {mallory, 0, ""}, {mallory, 1, "has space"}} {
		if _, err := a.Pay(ctx, "3", bad.payee, bad.amount, bad.pid); code(err) != "invalid" {
			t.Errorf("%+v: %v", bad, err)
		}
	}
}

// Each grant gets PerHour actions an hour, one at a time.
func TestCap(t *testing.T) {
	clock := now
	a, f := newAgent(t, func(c *Config) { c.PerHour = 2; c.Now = func() time.Time { return clock } })
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if _, err := a.Pay(ctx, "3", mallory, 1, ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.Hire(ctx, "3", "hi"); code(err) != "cap" {
		t.Fatalf("third action: %v", err)
	}
	f.grants["6"] = grantFor(f.signer.Key().String(), false)
	if _, err := a.Pay(ctx, "6", mallory, 1, ""); err != nil {
		t.Fatalf("another grant: %v", err)
	}
	clock = clock.Add(time.Hour)
	if _, err := a.Pay(ctx, "3", mallory, 1, ""); err != nil {
		t.Fatalf("an hour later: %v", err)
	}
	if err := a.take("7"); err != nil {
		t.Fatal(err)
	}
	if err := a.take("7"); code(err) != "busy" {
		t.Fatalf("concurrent action: %v", err)
	}
}
