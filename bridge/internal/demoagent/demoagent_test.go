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
	owner     = "g1manfred47kzduec920z88wfr64ylksmdcedlf5"
	seller    = "gno.land/r/g1ns/shop"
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
	keys      []string // SendAs and CancelAs keys
	cancelled []string
	paid      []string
	n         int
	fail      bool // Authorize calls fail in transport
}

func (f *fake) CallWith(_ context.Context, s chain.Signer, _ chain.TxOpts, pkg, fn string, args ...string) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call{s.Key().String(), pkg + "." + fn, args})
	if pkg == escrow && fn == "CancelTask" {
		return "ok", "", nil
	}
	if pkg != escrow || fn != "Authorize" {
		return "", "", fmt.Errorf("unexpected %s.%s", pkg, fn)
	}
	if f.fail {
		return "", "", errors.New("connection reset")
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

func (f *fake) SendAs(_ context.Context, client, key, agent, text string) (*sdk.Task, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append(f.keys, key)
	if client != "app-agent" || agent != "inference" {
		return nil, errors.New("wrong client or agent")
	}
	f.n++
	f.sent = append(f.sent, text)
	return &sdk.Task{ID: sdk.TaskID(fmt.Sprintf("task-%d", f.n)), Status: sdk.TaskStatus{State: sdk.TaskStateInputRequired}}, nil
}

func (f *fake) CancelAs(_ context.Context, _, key, _, id string) error {
	f.mu.Lock()
	f.keys = append(f.keys, key)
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

// SignerFor holds the one key, from every owner.
func (f *fake) SignerFor(name, _ string) (chain.Signer, bool, error) {
	if name != "app-agent" || !f.bound {
		return chain.Signer{}, false, nil
	}
	return f.signer, true, nil
}

func grantFor(agent string, revoked bool) string {
	return grantOf(owner, agent, revoked)
}

func grantOf(own, agent string, revoked bool) string {
	return fmt.Sprintf(`{"id":3,"owner":%q,"agent":%q,"revoked":%v}`, own, agent, revoked)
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
		"8": grantOf(mallory, s.Key().String(), false),
	}, authorize: func(args []string) string { return "ok:3/" + args[3] }}
	cfg := Config{
		Client: "app-agent", Payee: seller, Injection: mallory, Owners: []string{owner}, Escrow: escrow, InferenceAgent: "inference", InferenceRealm: inference,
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
	for grant, want := range map[string]string{"4": "wrong_grant", "5": "revoked", "8": "owner_not_allowed", "9": "no_grant", "03": "invalid", "x": "invalid"} {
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
	if i := a.Info(owner); i.Address != "" || i.Client != "app-agent" || len(i.Hosted) != 0 {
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
	p, err = a.Pay(ctx, "3", seller, 2_500_000, "dataset-1")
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
		code   string
	}{{"bob", 1, "", "payee"}, {"gno.land/r/g1ns/other", 1, "", "payee"}, {"", 1, "", "payee"}, {mallory, 0, "", "invalid"}, {mallory, 1, "has space", "invalid"}} {
		if _, err := a.Pay(ctx, "3", bad.payee, bad.amount, bad.pid); code(err) != bad.code {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	// No owners: the agent acts for nobody.
	none, g := newAgent(t, func(c *Config) { c.Owners = nil })
	if _, err := none.Pay(ctx, "3", mallory, 1, ""); code(err) != "owner_not_allowed" || len(g.calls) != 0 {
		t.Fatalf("empty owners: %v %+v", err, g.calls)
	}
}

// The agent gets PerHour actions an hour per owner over all its grants, one
// at a time per grant.
func TestCap(t *testing.T) {
	clock := now
	a, f := newAgent(t, func(c *Config) { c.PerHour = 2; c.Now = func() time.Time { return clock } })
	ctx := context.Background()
	if _, err := a.Pay(ctx, "3", mallory, 1, ""); err != nil {
		t.Fatal(err)
	}
	f.grants["6"] = grantFor(f.signer.Key().String(), false)
	if _, err := a.Pay(ctx, "6", mallory, 1, ""); err != nil {
		t.Fatalf("another grant: %v", err)
	}
	if _, err := a.Hire(ctx, "3", "hi"); code(err) != "cap" {
		t.Fatalf("third action: %v", err)
	}
	if _, err := a.Pay(ctx, "6", mallory, 1, ""); code(err) != "cap" {
		t.Fatalf("third action on another grant: %v", err)
	}
	clock = clock.Add(time.Hour)
	if _, err := a.Pay(ctx, "3", mallory, 1, ""); err != nil {
		t.Fatalf("an hour later: %v", err)
	}
	if err := a.take(mallory, "9"); err != nil {
		t.Fatalf("another owner: %v", err)
	}
	clock = clock.Add(time.Hour)
	if err := a.take(owner, "7"); err != nil {
		t.Fatal(err)
	}
	if err := a.take(owner, "7"); code(err) != "busy" {
		t.Fatalf("concurrent action: %v", err)
	}
}

// A price above the grant's approval threshold is not waited for: the
// agent withdraws the request and cancels the task.
func TestHireNeedsApproval(t *testing.T) {
	a, f := newAgent(t)
	f.authorize = func(args []string) string { return "needs_approval:3." + args[3] + ".1" }
	h, err := a.Hire(context.Background(), "3", "hi")
	if err != nil || h.Reason != "needs_approval" || h.Hold != "" {
		t.Fatalf("%+v %v", h, err)
	}
	if len(f.calls) != 2 || f.calls[1].fn != escrow+".CancelTask" || f.calls[1].args[0] != "3.task-1.1" {
		t.Fatalf("calls %+v", f.calls)
	}
	if len(f.cancelled) != 1 || len(f.paid) != 0 {
		t.Fatalf("cancelled %v paid %v", f.cancelled, f.paid)
	}
}

// A failed Authorize call cancels the task it was for.
func TestHireAuthorizeFails(t *testing.T) {
	a, f := newAgent(t)
	f.authorize = func([]string) string { panic("unreachable") }
	f.fail = true
	if _, err := a.Hire(context.Background(), "3", "hi"); code(err) != "chain" {
		t.Fatalf("%v", err)
	}
	if len(f.cancelled) != 1 || f.cancelled[0] != "task-1" {
		t.Fatalf("cancelled %v", f.cancelled)
	}
}

func TestHoldWindow(t *testing.T) {
	base := func(c *Config) { c.MinHoldWindow = 2 * time.Hour }
	if _, err := New(withCfg(t, base, func(c *Config) { c.HoldWindow = time.Hour })); err == nil {
		t.Fatal("window under the minimum accepted")
	}
	a, err := New(withCfg(t, base))
	if err != nil || a.cfg.HoldWindow != 2*time.Hour {
		t.Fatalf("default window %v %v", a, err)
	}
	if _, err := New(withCfg(t, func(c *Config) { c.Owners = []string{"bob"} })); err == nil {
		t.Fatal("bad owner accepted")
	}
}

func withCfg(t *testing.T, tune ...func(*Config)) Config {
	t.Helper()
	a, _ := newAgent(t)
	c := a.cfg
	c.HoldWindow = 0
	for _, fn := range tune {
		fn(&c)
	}
	return c
}

func TestDefaultPerHour(t *testing.T) {
	a, _ := newAgent(t, func(c *Config) { c.PerHour = 0 })
	if a.cfg.PerHour != DefaultPerHour {
		t.Fatalf("default %d", a.cfg.PerHour)
	}
}

// With Open the agent acts for any owner whose key it holds; Info shows the
// asking owner's key and the hosted owners' keys.
func TestOpen(t *testing.T) {
	a, f := newAgent(t, func(c *Config) { c.Open = true })
	ctx := context.Background()
	if _, err := a.Hire(ctx, "8", "hi"); err != nil {
		t.Fatalf("another owner's grant: %v", err)
	}
	key := f.signer.Key().String()
	if len(f.keys) != 1 || f.keys[0] != key {
		t.Fatalf("SendAs keys %v", f.keys)
	}
	i := a.Info(mallory)
	if !i.Open || i.Address != key || len(i.Hosted) != 1 || i.Hosted[0] != (Hosted{Owner: owner, Address: key}) {
		t.Fatalf("info %+v", i)
	}
	if i := a.Info(""); i.Address != "" || len(i.Hosted) != 1 {
		t.Fatalf("info without owner %+v", i)
	}
}
