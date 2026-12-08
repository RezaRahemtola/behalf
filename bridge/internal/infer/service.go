// Package infer is the paid inference service: an HTTP endpoint, behind x402
// auth-capture or an MPP gno charge, that serves an inference realm task once
// its price is held in r/behalf. The hold's payment id is the task id. The operator links the
// hold (MarkPaid), the LLM answers the task's input, and Complete stores a
// signed receipt and captures the hold; an upstream failure calls Fail, which
// voids it. A hold left behind (service down, MarkPaid refused) is the
// payer's to reclaim after its deadline.
package infer

import (
	"context"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tempoxyz/mpp-go/pkg/mpp"
	mppserver "github.com/tempoxyz/mpp-go/pkg/server"
	x402 "github.com/x402-foundation/x402/go/v2"
	x402http "github.com/x402-foundation/x402/go/v2/http"
	nethttpmw "github.com/x402-foundation/x402/go/v2/http/nethttp"
	"github.com/x402-foundation/x402/go/v2/types"

	"github.com/gnolang/x402/server/authcapture"

	"behalf/bridge/internal/chain"
	"behalf/bridge/internal/mppgno"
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
	// Facilitator settles holds (the x402 fork's gnofacilitator), for x402
	// and MPP alike.
	Facilitator x402.FacilitatorClient
	// HoldWindow is how long a hold waits for its capture; default 1h. It
	// must exceed the realm's MarkPaid margin (60s) plus the LLM's time.
	HoldWindow time.Duration
	// Secret keys the x402 offers and MPP challenges (>= 32 bytes); nil
	// draws one per process.
	Secret []byte
	// ResultURL is where a response too long for the on-chain artifact URI
	// is served: ResultURL + "/" + task + "/result".
	ResultURL string
	Inputs    Inputs
	Logger    *slog.Logger
}

// Service serves POST /{task} (x402), POST /{task}?hold=<hold id> (a hold
// placed on chain outside x402, its ref the input's InputRef) and
// GET /{task}/result; mount it under a prefix with StripPrefix. MPPHandler
// serves POST /{task} paid with an MPP gno charge.
type Service struct {
	cfg     Config
	handler http.Handler
	mpp     *mppgno.Server
	scheme  *authcapture.Scheme
	window  time.Duration

	mu       sync.Mutex
	inflight map[string]bool
	mppReady bool // the facilitator admitted the escrow realm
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
	CaptureTx   string  `json:"captureTx,omitempty"` // Complete's tx hash, hex like AuthorizeTx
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
		cfg.LLMTimeout = DefaultLLMTimeout
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	window := cfg.HoldWindow
	if window == 0 {
		window = authcapture.DefaultHoldWindow
	}
	if min := MinHoldWindow(cfg.LLMTimeout); window < min {
		return nil, fmt.Errorf("infer: hold window %s is under %s, twice the realm's MarkPaid margin plus the LLM timeout", window, min)
	}
	if cfg.Secret == nil {
		cfg.Secret = make([]byte, 32)
		if _, err := rand.Read(cfg.Secret); err != nil {
			return nil, err
		}
	}
	inner, err := authcapture.NewScheme(schemeConfig(cfg))
	if err != nil {
		return nil, err
	}
	server := refScheme{inner}
	mac := hmac.New(sha256.New, cfg.Secret)
	mac.Write([]byte("behalf/mpp-gno/challenge"))
	mppSrv, err := mppgno.NewServer(mppgno.Config{
		Realm: cfg.Realm, Secret: []byte(hex.EncodeToString(mac.Sum(nil))), Facilitator: cfg.Facilitator,
	})
	if err != nil {
		return nil, err
	}
	s := &Service{cfg: cfg, mpp: mppSrv, scheme: inner, window: window, inflight: map[string]bool{}, results: newResultStore(1000)}
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	err = s.mppSupported(sctx)
	cancel()
	if errors.Is(err, errUnsupported) {
		return nil, err
	}
	if err != nil {
		cfg.Logger.Warn("facilitator unreachable; MPP charges wait for it", "err", err)
	}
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
		Schemes:                []nethttpmw.SchemeConfig{{Network: x402.Network(cfg.Network), Server: server}},
		SyncFacilitatorOnStart: true,
		Timeout:                time.Minute,
	})(mux)
	s.handler = authcapture.Wrap(paid)
	return s, nil
}

type priceKey struct{}

// schemeConfig is the x402 scheme's config for cfg (defaults applied).
func schemeConfig(cfg Config) authcapture.Config {
	return authcapture.Config{
		EscrowRealm: cfg.Escrow, HoldWindow: cfg.HoldWindow, Secret: cfg.Secret,
		MinCaptureSlack: captureNeed(cfg.LLMTimeout),
	}
}

type refKey struct{}

// DefaultLLMTimeout is Config.LLMTimeout when left zero.
const DefaultLLMTimeout = 2 * time.Minute

// markPaidMargin is the inference realm's minHoldLife: MarkPaid refuses a
// hold with less left before its deadline.
const markPaidMargin = 60 * time.Second

// completeSlack is the time left for Complete (capture) after the LLM.
const completeSlack = 30 * time.Second

// captureNeed is the least time a hold must have left before its deadline
// to be served: MarkPaid's margin, the LLM call and Complete. It is the
// scheme's MinCaptureSlack, so a late-paid offer still leaves it.
func captureNeed(llmTimeout time.Duration) time.Duration {
	return markPaidMargin + llmTimeout + completeSlack
}

// MinHoldWindow is the shortest hold window: twice MarkPaid's margin plus
// the LLM timeout, which also keeps captureNeed below the window as the
// scheme requires of MinCaptureSlack.
func MinHoldWindow(llmTimeout time.Duration) time.Duration {
	return 2 * (markPaidMargin + llmTimeout)
}

// InputRef is the Authorize ref binding a hold to the input it pays for: the
// hex sha256 of the input, 64 characters (r/behalf's ref limit).
func InputRef(input string) string {
	sum := sha256.Sum256([]byte(input))
	return hex.EncodeToString(sum[:])
}

// refScheme offers each request's input hash as extra.ref, so the payer's
// Authorize binds the hold to that input on chain.
type refScheme struct{ *scheme }

// The middleware finds the hold-keeping hooks by type assertion on refScheme.
var (
	_ x402.SchemeNetworkServer              = refScheme{}
	_ x402.BeforeSettleHookProvider         = refScheme{}
	_ x402.AfterSettleHookProvider          = refScheme{}
	_ x402.SettleOnCancelProvider           = refScheme{}
	_ x402.FacilitatorSupportValidator      = refScheme{}
	_ x402.EnrichSettlementResponseProvider = refScheme{}
)

// scheme names the embedded field so authcapture.Scheme's Scheme method is
// promoted rather than shadowed by it.
type scheme = authcapture.Scheme

func (s refScheme) EnhancePaymentRequirements(ctx context.Context, req types.PaymentRequirements, kind types.SupportedKind, ext []string) (types.PaymentRequirements, error) {
	if ref, ok := ctx.Value(refKey{}).(string); ok {
		extra := maps.Clone(req.Extra)
		if extra == nil {
			extra = map[string]any{}
		}
		extra["ref"] = ref
		req.Extra = extra
	}
	return s.scheme.EnhancePaymentRequirements(ctx, req, kind, ext)
}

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
// cannot serve (see payable and bridgeInput) or already being paid for. The
// offer's ref is the input's hash.
func (s *Service) precheck(w http.ResponseWriter, r *http.Request) {
	id, price, inputHash, ok := s.payable(w, r)
	if !ok {
		return
	}
	if hold := r.URL.Query().Get("hold"); hold != "" && r.Header.Get("PAYMENT-SIGNATURE") == "" {
		s.serveHeld(w, r, id, hold, price, inputHash)
		return
	}
	if _, ok := s.bridgeInput(w, id, inputHash); !ok {
		return
	}
	if r.Header.Get("PAYMENT-SIGNATURE") != "" {
		if !s.claim(w, id) {
			return
		}
		defer s.release(id)
	}
	ctx := context.WithValue(context.WithValue(r.Context(), priceKey{}, price), refKey{}, inputHash)
	ctx, err := authcapture.WithPaymentID(ctx, id)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	s.handler.ServeHTTP(w, r.WithContext(ctx))
}

// payable reads POST /{task} for a task waiting for its price to this realm,
// writing the refusal when it is not: unknown, not waiting for payment or
// priced for another payee.
func (s *Service) payable(w http.ResponseWriter, r *http.Request) (id, price, inputHash string, ok bool) {
	id = strings.Trim(r.URL.Path, "/")
	if r.Method != http.MethodPost || !validToken(id) || id == "" {
		http.Error(w, "POST /<task id>", http.StatusNotFound)
		return "", "", "", false
	}
	price, inputHash, err := s.unpaid(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusConflict, err.Error())
		return "", "", "", false
	}
	return id, price, inputHash, true
}

// bridgeInput is the input task id was submitted with through this bridge;
// it writes the refusal when there is none or it is not the one the realm
// hashed.
func (s *Service) bridgeInput(w http.ResponseWriter, id, inputHash string) (string, bool) {
	input, ok := s.cfg.Inputs.TaskInput(s.cfg.Agent, id)
	if !ok {
		writeErr(w, http.StatusConflict, "this bridge holds no input for task "+id+": submit a new task")
		return "", false
	}
	if InputRef(input) != inputHash {
		writeErr(w, http.StatusConflict, "task "+id+" was submitted with a different input than this bridge holds")
		return "", false
	}
	return input, true
}

// MPPHandler serves POST /{task} paid with an MPP gno charge
// (specs/mpp/draft-gno-charge-00.md): the credential's Authorize is
// settled through the facilitator, then served as an x402-paid task is. Mount
// it under a prefix with StripPrefix.
func (s *Service) MPPHandler() http.Handler { return http.HandlerFunc(s.serveMPP) }

var errUnsupported = errors.New("infer: the facilitator does not admit the escrow realm for auth-capture")

// mppSupported checks, until it once succeeds, that the facilitator admits
// the escrow realm as x402's scheme requires (ValidateFacilitatorSupport):
// otherwise it would refuse every MPP credential.
func (s *Service) mppSupported(ctx context.Context) error {
	s.mu.Lock()
	ready := s.mppReady
	s.mu.Unlock()
	if ready {
		return nil
	}
	sup, err := s.cfg.Facilitator.GetSupported(ctx)
	if err != nil {
		return fmt.Errorf("infer: facilitator /supported: %w", err)
	}
	for _, k := range sup.Kinds {
		if k.Scheme == "auth-capture" && k.Network == s.cfg.Network &&
			s.scheme.ValidateFacilitatorSupport(x402.Network(k.Network), k, sup.Extensions) == nil {
			s.mu.Lock()
			s.mppReady = true
			s.mu.Unlock()
			return nil
		}
	}
	return fmt.Errorf("%w %s on %s", errUnsupported, s.cfg.Escrow, s.cfg.Network)
}

func (s *Service) serveMPP(w http.ResponseWriter, r *http.Request) {
	id, price, inputHash, ok := s.payable(w, r)
	if !ok {
		return
	}
	if err := s.mppSupported(r.Context()); err != nil {
		writeErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	input, ok := s.bridgeInput(w, id, inputHash)
	if !ok {
		return
	}
	auth := r.Header.Get("Authorization")
	if cred, _ := mpp.FindPaymentAuthorizationStrict(auth); cred != "" {
		if !s.claim(w, id) {
			return
		}
		defer s.release(id)
	}
	c := mppgno.Charge{
		Amount: price, Recipient: s.cfg.Realm, ExternalID: id, ChainID: s.chainID(), Escrow: s.cfg.Escrow,
		PaymentID: id, Ref: inputHash, Deadline: mppgno.Deadline(auth, time.Now(), s.window, captureNeed(s.cfg.LLMTimeout)),
	}
	res, err := s.mpp.Charge(r.Context(), auth, c)
	if err != nil || res == nil || res.IsChallenge() {
		var ch *mpp.Challenge
		if res != nil {
			ch = res.Challenge
		}
		mppserver.WritePaymentResponse(w, err, ch)
		return
	}
	hold := mppgno.HoldOf(res.Receipt)
	out, err := s.Serve(context.WithoutCancel(r.Context()), id, input,
		authcapture.Hold{ID: hold.ID, Transaction: hold.Transaction, Payer: hold.Payer, PaymentID: id})
	if err == nil {
		if out.CaptureTx != "" {
			res.Receipt.Extensions["captureTx"] = out.CaptureTx
		}
		if hdr, ferr := mpp.FormatReceiptWithError(res.Receipt); ferr == nil {
			w.Header().Set(mpp.HeaderPaymentReceipt, hdr)
			w.Header().Set("Cache-Control", "private")
		}
	}
	writeResult(w, out, err)
}

// maxInput is the realm's input limit.
const maxInput = 1024

// serveHeld serves a task whose hold the client placed on chain itself (an
// Authorize outside x402) with ref = InputRef(input). The input is the one
// submitted through this bridge, else the body's {"input": ...}; either way
// the hold must pay for this task and this input before any tx is sent.
func (s *Service) serveHeld(w http.ResponseWriter, r *http.Request, id, holdID, price, inputHash string) {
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
	res, err := s.held(context.WithoutCancel(r.Context()), id, holdID, input, price, inputHash)
	writeResult(w, res, err)
}

// held serves task id, whose input is input, against hold holdID.
func (s *Service) held(ctx context.Context, id, holdID, input, price, inputHash string) (*Result, error) {
	if InputRef(input) != inputHash {
		return nil, &serveError{http.StatusForbidden, "this is not task " + id + "'s input (its sha256 is not the task's inputHash)"}
	}
	if status, err := s.checkHold(ctx, id, holdID, price, inputHash); err != nil {
		return nil, &serveError{status, err.Error()}
	}
	s.mu.Lock()
	busy := s.inflight[id]
	s.inflight[id] = true
	s.mu.Unlock()
	if busy {
		return nil, &serveError{http.StatusConflict, "task " + id + " is being paid for"}
	}
	defer s.release(id)
	return s.Serve(ctx, id, input, authcapture.Hold{ID: holdID, PaymentID: id})
}

// Quote is what task id, submitted through this bridge, costs: its price
// (ugnot) and the input hash the paying hold's ref must be.
func (s *Service) Quote(ctx context.Context, id string) (price, inputHash string, err error) {
	if !validToken(id) || id == "" {
		return "", "", fmt.Errorf("bad task id %q", id)
	}
	return s.unpaid(ctx, id)
}

// PayHeld serves task id, submitted through this bridge, against hold holdID
// placed on chain by the task's client: the in-process POST /{task}?hold=.
func (s *Service) PayHeld(ctx context.Context, id, holdID string) (*Result, error) {
	price, inputHash, err := s.Quote(ctx, id)
	if err != nil {
		return nil, &serveError{http.StatusConflict, err.Error()}
	}
	input, ok := s.cfg.Inputs.TaskInput(s.cfg.Agent, id)
	if !ok {
		return nil, &serveError{http.StatusConflict, "this bridge holds no input for task " + id}
	}
	return s.held(ctx, id, holdID, input, price, inputHash)
}

// checkHold reads the hold and refuses one that does not pay price for task
// to the realm, bound to input by its ref, with captureNeed left.
func (s *Service) checkHold(ctx context.Context, task, holdID, price, inputHash string) (int, error) {
	raw, err := s.cfg.Chain.QEvalCall(ctx, s.cfg.Escrow, "GetHold", holdID)
	if err != nil {
		return http.StatusBadGateway, fmt.Errorf("read hold %s: %w", holdID, err)
	}
	var h struct {
		Payee     string `json:"payee"`
		Amount    int64  `json:"amount"`
		PaymentID string `json:"paymentId"`
		Deadline  int64  `json:"deadline"`
		Ref       string `json:"ref"`
		State     string `json:"state"`
	}
	want, _ := strconv.ParseInt(price, 10, 64)
	switch {
	case raw == "{}" || json.Unmarshal([]byte(raw), &h) != nil:
		return http.StatusConflict, fmt.Errorf("no hold %s", holdID)
	case h.State != "held" || h.Payee != s.cfg.Realm || h.PaymentID != task || h.Amount < want:
		return http.StatusConflict, fmt.Errorf("hold %s does not pay %s ugnot to %s for task %s", holdID, price, s.cfg.Realm, task)
	case h.Deadline <= time.Now().Add(captureNeed(s.cfg.LLMTimeout)).Unix():
		return http.StatusConflict, fmt.Errorf("hold %s is too close to its deadline", holdID)
	case h.Ref != inputHash:
		return http.StatusForbidden, fmt.Errorf("hold %s pays for another input (its ref is not the task's inputHash)", holdID)
	}
	return 0, nil
}

// claim marks task id as being paid for, writing the refusal when it
// already is.
func (s *Service) claim(w http.ResponseWriter, id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inflight[id] {
		writeErr(w, http.StatusConflict, "task "+id+" is being paid for")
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

// unpaid reads a task waiting for payment: the realm's price, from its
// payment note, and the input hash the realm stored at SubmitTask, which the
// paying hold's ref must equal.
func (s *Service) unpaid(ctx context.Context, id string) (price, inputHash string, err error) {
	raw, err := s.cfg.Chain.QEvalCall(ctx, s.cfg.Realm, "GetTaskStatus", id)
	if err != nil {
		return "", "", fmt.Errorf("read task %s: %w", id, err)
	}
	var t struct {
		Status struct {
			State   string `json:"state"`
			Message string `json:"message"`
		} `json:"status"`
		Metadata struct {
			Gno struct {
				InputHash string `json:"inputHash"`
			} `json:"gno"`
		} `json:"metadata"`
	}
	if raw == "{}" || json.Unmarshal([]byte(raw), &t) != nil {
		return "", "", fmt.Errorf("no task %s on %s", id, s.cfg.Realm)
	}
	if t.Status.State != "TASK_STATE_INPUT_REQUIRED" {
		return "", "", fmt.Errorf("task %s is %s, not waiting for payment", id, t.Status.State)
	}
	g := payRe.FindStringSubmatch(t.Status.Message)
	if g == nil || g[2] != s.cfg.Realm {
		return "", "", fmt.Errorf("task %s asks for no payment to %s", id, s.cfg.Realm)
	}
	if t.Metadata.Gno.InputHash == "" {
		return "", "", fmt.Errorf("task %s has no input hash", id)
	}
	return g[1], t.Metadata.Gno.InputHash, nil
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
// MarkPaid leaves the hold to its deadline. A call whose outcome is unknown
// is settled by the task's state read back.
func (s *Service) Serve(ctx context.Context, task, input string, hold authcapture.Hold) (*Result, error) {
	log := s.cfg.Logger.With("task", task, "hold", hold.ID)
	res, _, err := s.call(ctx, "MarkPaid", task, hold.ID)
	if err != nil && s.state(ctx, task) != "TASK_STATE_WORKING" {
		return nil, &serveError{http.StatusBadGateway, "MarkPaid: " + err.Error()}
	}
	if err == nil && !strings.Contains(res, `"TASK_STATE_WORKING"`) {
		log.Warn("MarkPaid refused; the hold is reclaimable after its deadline", "reason", res)
		return nil, &serveError{http.StatusConflict, "MarkPaid refused: " + res + "; hold " + hold.ID + " is reclaimable after its deadline"}
	}
	out, err := s.complete(ctx, input)
	if err != nil {
		log.Warn("upstream failed; failing the task", "err", err)
		s.fail(ctx, task, "upstream failure")
		return nil, &serveError{http.StatusBadGateway, "upstream failure; hold " + hold.ID + " voided"}
	}
	rc := Sign(s.cfg.ReceiptKey, s.chainID(), s.cfg.Realm, task, hold.ID, []byte(out))
	uri := "data:text/plain;charset=utf-8," + url.PathEscape(out)
	if len(uri) > maxField {
		uri = strings.TrimSuffix(s.cfg.ResultURL, "/") + "/" + task + "/result"
	}
	result := &Result{Task: task, Output: out, Receipt: rc, Hold: hold.ID, Payer: hold.Payer, AuthorizeTx: hold.Transaction}
	s.results.put(task, result)
	res, txHash, err := s.call(ctx, "Complete", task, rc.JSON(), uri)
	result.CaptureTx = hexHash(txHash)
	if err != nil && s.state(ctx, task) == "TASK_STATE_COMPLETED" {
		return result, nil
	}
	if err != nil || !strings.Contains(res, `"TASK_STATE_COMPLETED"`) {
		log.Error("Complete failed; failing the task", "res", res, "err", err)
		s.results.del(task)
		s.fail(ctx, task, "settlement failure")
		return nil, &serveError{http.StatusBadGateway, fmt.Sprintf("Complete: %q %v", res, err)}
	}
	return result, nil
}

// complete calls the LLM; a panic is an error.
func (s *Service) complete(ctx context.Context, input string) (out string, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("llm panic: %v", p)
		}
	}()
	lctx, cancel := context.WithTimeout(ctx, s.cfg.LLMTimeout)
	defer cancel()
	return s.cfg.LLM.Complete(lctx, input)
}

// state is the task's state on chain, "" when unreadable.
func (s *Service) state(ctx context.Context, task string) string {
	raw, err := s.cfg.Chain.QEvalCall(ctx, s.cfg.Realm, "GetTaskStatus", task)
	if err != nil {
		return ""
	}
	var t struct {
		Status struct {
			State string `json:"state"`
		} `json:"status"`
	}
	_ = json.Unmarshal([]byte(raw), &t)
	return t.Status.State
}

// hexHash is the chain client's base64 tx hash in the facilitator's hex.
func hexHash(b64 string) string {
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return b64
	}
	return hex.EncodeToString(raw)
}

func (s *Service) chainID() string { return strings.TrimPrefix(s.cfg.Network, "gno:") }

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
