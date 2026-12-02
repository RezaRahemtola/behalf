// Package infer is the paid inference service: an HTTP endpoint, behind x402
// auth-capture, that serves an inference realm task once its price is held in
// r/behalf. The hold's payment id is the task id. The operator links the
// hold (MarkPaid), the LLM answers the task's input, and Complete stores a
// signed receipt and captures the hold; an upstream failure calls Fail, which
// voids it. A hold left behind (service down, MarkPaid refused) is the
// payer's to reclaim after its deadline.
package infer

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	x402 "github.com/x402-foundation/x402/go/v2"
	x402http "github.com/x402-foundation/x402/go/v2/http"
	nethttpmw "github.com/x402-foundation/x402/go/v2/http/nethttp"

	"github.com/gnolang/x402/server/authcapture"

	"behalf/bridge/internal/chain"
)

// Chain is the part of *chain.Client the service uses.
type Chain interface {
	CallWith(ctx context.Context, s chain.Signer, o chain.TxOpts, pkg, fn string, args ...string) (res, txHash string, err error)
	QEvalCall(ctx context.Context, pkg, fn string, args ...string) (string, error)
}

// Inputs reads the input a task was submitted with over A2A.
type Inputs interface {
	TaskInput(agent, id string) (string, bool)
}

// Config is one paid inference endpoint.
type Config struct {
	Agent    string // A2A agent name the tasks were submitted to
	Realm    string // inference realm: the hold's payee
	Escrow   string // r/behalf path the hold is placed in
	Network  string // "gno:<chain id>"
	Chain    Chain
	Operator chain.Signer
	TxOpts   chain.TxOpts
	// ReceiptKey signs every delivered response.
	ReceiptKey ed25519.PrivateKey
	LLM        LLM
	LLMTimeout time.Duration // default 2m
	// Facilitator settles holds (the x402 fork's gnofacilitator).
	Facilitator x402.FacilitatorClient
	// HoldWindow is how long a hold waits for its capture; default 1h. It
	// must exceed the realm's MarkPaid margin (60s) plus the LLM's time.
	HoldWindow time.Duration
	// Secret keys the offers (>= 32 bytes); nil draws one per process.
	Secret []byte
	// ResultURL is where a response too long for the on-chain artifact URI
	// is served: ResultURL + "/" + task + "/result".
	ResultURL string
	Inputs    Inputs
	Logger    *slog.Logger
}

// Service serves POST /{task} (x402), POST /{task}?hold=<hold id> (a hold
// placed on chain outside x402) and GET /{task}/result; mount it under a
// prefix with StripPrefix.
type Service struct {
	cfg     Config
	handler http.Handler

	mu       sync.Mutex
	inflight map[string]bool
	results  *resultStore
}

// Result is the paid response's body.
type Result struct {
	Task        string  `json:"task"`
	Output      string  `json:"output"`
	Receipt     Receipt `json:"receipt"`
	Hold        string  `json:"hold"`
	Payer       string  `json:"payer"`
	AuthorizeTx string  `json:"authorizeTx"`
}

// New builds the service and its x402 middleware; it asks the facilitator
// for /supported once (a facilitator down at start is retried per request).
func New(cfg Config) (*Service, error) {
	switch {
	case cfg.Realm == "" || cfg.Escrow == "" || cfg.Network == "" || cfg.Agent == "":
		return nil, errors.New("infer: agent, realm, escrow and network are required")
	case len(cfg.ReceiptKey) != ed25519.PrivateKeySize:
		return nil, errors.New("infer: receipt key required")
	case cfg.Chain == nil || cfg.LLM == nil || cfg.Facilitator == nil || cfg.Inputs == nil:
		return nil, errors.New("infer: chain, llm, facilitator and inputs are required")
	}
	if cfg.LLMTimeout == 0 {
		cfg.LLMTimeout = 2 * time.Minute
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	scheme, err := authcapture.NewScheme(authcapture.Config{EscrowRealm: cfg.Escrow, HoldWindow: cfg.HoldWindow, Secret: cfg.Secret})
	if err != nil {
		return nil, err
	}
	s := &Service{cfg: cfg, inflight: map[string]bool{}, results: newResultStore(1000)}
	accepts := x402http.PaymentOptions{{
		Scheme: "auth-capture", Network: x402.Network(cfg.Network), PayTo: cfg.Realm,
		Price: x402http.DynamicPriceFunc(func(ctx context.Context, _ x402http.HTTPRequestContext) (x402.Price, error) {
			p, ok := ctx.Value(priceKey{}).(string)
			if !ok {
				return nil, errors.New("no task price")
			}
			return x402.AssetAmount{Asset: "ugnot", Amount: p}, nil
		}),
	}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /{task}", s.serveHTTP)
	paid := nethttpmw.X402Payment(nethttpmw.Config{
		Routes: x402http.RoutesConfig{"POST /*": {
			Accepts: accepts, Description: "Behalf inference task", MimeType: "application/json",
		}},
		Facilitator:            authcapture.RelayApprovals(cfg.Facilitator),
		Schemes:                []nethttpmw.SchemeConfig{{Network: x402.Network(cfg.Network), Server: scheme}},
		SyncFacilitatorOnStart: true,
		Timeout:                time.Minute,
	})(mux)
	s.handler = authcapture.Wrap(paid)
	return s, nil
}

type priceKey struct{}

// Handler serves the paths Service lists.
func (s *Service) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			s.serveResult(w, r)
			return
		}
		s.precheck(w, r)
	})
}

// payRe matches the inference realm's payment request note.
var payRe = regexp.MustCompile(`^payment required: ([0-9]+) ugnot to (\S+)$`)

// precheck refuses, before any payment, a request for a task this service
// cannot serve: unknown, not waiting for payment, priced for another payee,
// with no known input, or already being paid for.
func (s *Service) precheck(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(r.URL.Path, "/")
	if r.Method != http.MethodPost || !validToken(id) || id == "" {
		http.Error(w, "POST /<task id>", http.StatusNotFound)
		return
	}
	price, err := s.price(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	if hold := r.URL.Query().Get("hold"); hold != "" && r.Header.Get("PAYMENT-SIGNATURE") == "" {
		s.serveHeld(w, r, id, hold)
		return
	}
	if _, ok := s.cfg.Inputs.TaskInput(s.cfg.Agent, id); !ok {
		writeErr(w, http.StatusConflict, "this bridge holds no input for task "+id+": submit a new task")
		return
	}
	if r.Header.Get("PAYMENT-SIGNATURE") != "" {
		if !s.claim(id) {
			writeErr(w, http.StatusConflict, "task "+id+" is being paid for")
			return
		}
		defer s.release(id)
	}
	ctx, err := authcapture.WithPaymentID(context.WithValue(r.Context(), priceKey{}, price), id)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.handler.ServeHTTP(w, r.WithContext(ctx))
}

// maxInput is the realm's input limit.
const maxInput = 1024

// serveHeld serves a task whose hold the client placed on chain itself (an
// Authorize outside x402): MarkPaid checks the hold is this task's. The
// input is the one submitted through this bridge, else the body's
// {"input": ...}.
func (s *Service) serveHeld(w http.ResponseWriter, r *http.Request, id, hold string) {
	input, ok := s.cfg.Inputs.TaskInput(s.cfg.Agent, id)
	if !ok {
		var body struct {
			Input string `json:"input"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*maxInput)).Decode(&body); err != nil || body.Input == "" || len(body.Input) > maxInput {
			writeErr(w, http.StatusBadRequest, `this bridge holds no input for task `+id+`: send {"input": "..."}`)
			return
		}
		input = body.Input
	}
	if !s.claim(id) {
		writeErr(w, http.StatusConflict, "task "+id+" is being paid for")
		return
	}
	defer s.release(id)
	res, err := s.Serve(context.WithoutCancel(r.Context()), id, input, authcapture.Hold{ID: hold, PaymentID: id})
	writeResult(w, res, err)
}

func (s *Service) claim(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inflight[id] {
		return false
	}
	s.inflight[id] = true
	return true
}

func (s *Service) release(id string) {
	s.mu.Lock()
	delete(s.inflight, id)
	s.mu.Unlock()
}

// price is the realm's price for an unpaid task, from its payment note.
func (s *Service) price(ctx context.Context, id string) (string, error) {
	raw, err := s.cfg.Chain.QEvalCall(ctx, s.cfg.Realm, "GetTaskStatus", id)
	if err != nil {
		return "", fmt.Errorf("read task %s: %w", id, err)
	}
	var t struct {
		Status struct {
			State   string `json:"state"`
			Message string `json:"message"`
		} `json:"status"`
	}
	if raw == "{}" || json.Unmarshal([]byte(raw), &t) != nil {
		return "", fmt.Errorf("no task %s on %s", id, s.cfg.Realm)
	}
	if t.Status.State != "TASK_STATE_INPUT_REQUIRED" {
		return "", fmt.Errorf("task %s is %s, not waiting for payment", id, t.Status.State)
	}
	g := payRe.FindStringSubmatch(t.Status.Message)
	if g == nil || g[2] != s.cfg.Realm {
		return "", fmt.Errorf("task %s asks for no payment to %s", id, s.cfg.Realm)
	}
	return g[1], nil
}

// serveHTTP runs behind the middleware, once the hold is placed.
func (s *Service) serveHTTP(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("task")
	hold, ok := authcapture.HoldFromContext(r.Context())
	if !ok {
		writeErr(w, http.StatusInternalServerError, "no hold recorded")
		return
	}
	input, ok := s.cfg.Inputs.TaskInput(s.cfg.Agent, id)
	if !ok {
		writeErr(w, http.StatusConflict, "task input gone")
		return
	}
	// Chain calls outlive a client that hangs up: a hold linked to a task is
	// settled either way.
	res, err := s.Serve(context.WithoutCancel(r.Context()), id, input, hold)
	writeResult(w, res, err)
}

func writeResult(w http.ResponseWriter, res *Result, err error) {
	if err != nil {
		var se *serveError
		if errors.As(err, &se) {
			writeErr(w, se.status, se.Error())
			return
		}
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(res)
}

type serveError struct {
	status int
	msg    string
}

func (e *serveError) Error() string { return e.msg }

// Serve links hold to task, answers input and settles: Complete (capture)
// with a signed receipt on success, Fail (void) when the LLM fails. A refused
// MarkPaid leaves the hold to its deadline.
func (s *Service) Serve(ctx context.Context, task, input string, hold authcapture.Hold) (*Result, error) {
	log := s.cfg.Logger.With("task", task, "hold", hold.ID)
	res, _, err := s.call(ctx, "MarkPaid", task, hold.ID)
	if err != nil {
		return nil, &serveError{http.StatusBadGateway, "MarkPaid: " + err.Error()}
	}
	if !strings.Contains(res, `"TASK_STATE_WORKING"`) {
		log.Warn("MarkPaid refused; the hold is reclaimable after its deadline", "reason", res)
		return nil, &serveError{http.StatusConflict, "MarkPaid refused: " + res + "; hold " + hold.ID + " is reclaimable after its deadline"}
	}
	lctx, cancel := context.WithTimeout(ctx, s.cfg.LLMTimeout)
	out, err := s.cfg.LLM.Complete(lctx, input)
	cancel()
	if err != nil {
		log.Warn("upstream failed; failing the task", "err", err)
		s.fail(ctx, task, "upstream failure")
		return nil, &serveError{http.StatusBadGateway, "upstream failure; hold " + hold.ID + " voided"}
	}
	rc := Sign(s.cfg.ReceiptKey, task, hold.ID, []byte(out))
	uri := "data:text/plain," + out
	if len(uri) > maxField {
		uri = strings.TrimSuffix(s.cfg.ResultURL, "/") + "/" + task + "/result"
	}
	result := &Result{Task: task, Output: out, Receipt: rc, Hold: hold.ID, Payer: hold.Payer, AuthorizeTx: hold.Transaction}
	s.results.put(task, result)
	res, _, err = s.call(ctx, "Complete", task, rc.JSON(), uri)
	if err != nil || !strings.Contains(res, `"TASK_STATE_COMPLETED"`) {
		log.Error("Complete failed; failing the task", "res", res, "err", err)
		s.results.del(task)
		s.fail(ctx, task, "settlement failure")
		return nil, &serveError{http.StatusBadGateway, fmt.Sprintf("Complete: %q %v", res, err)}
	}
	return result, nil
}

// maxField is the inference realm's artifact field limit.
const maxField = 512

func (s *Service) fail(ctx context.Context, task, reason string) {
	if res, _, err := s.call(ctx, "Fail", task, reason); err != nil || !strings.Contains(res, `"TASK_STATE_FAILED"`) {
		s.cfg.Logger.Error("Fail", "task", task, "res", res, "err", err)
	}
}

func (s *Service) call(ctx context.Context, fn string, args ...string) (string, string, error) {
	return s.cfg.Chain.CallWith(ctx, s.cfg.Operator, s.cfg.TxOpts, s.cfg.Realm, fn, args...)
}

func (s *Service) serveResult(w http.ResponseWriter, r *http.Request) {
	id, ok := strings.CutSuffix(strings.Trim(r.URL.Path, "/"), "/result")
	res := s.results.get(id)
	if !ok || res == nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(res)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// validToken mirrors the realm's task id charset.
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

// resultStore keeps the last n results for GET /{task}/result.
type resultStore struct {
	mu    sync.Mutex
	n     int
	order []string
	m     map[string]*Result
}

func newResultStore(n int) *resultStore { return &resultStore{n: n, m: map[string]*Result{}} }

func (s *resultStore) put(id string, r *Result) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.m[id]; !ok {
		s.order = append(s.order, id)
	}
	s.m[id] = r
	for len(s.order) > s.n {
		delete(s.m, s.order[0])
		s.order = s.order[1:]
	}
}

func (s *resultStore) del(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, id)
}

func (s *resultStore) get(id string) *Result {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m[id]
}
