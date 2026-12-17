package a2a

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strings"
	"time"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"github.com/a2aproject/a2a-go/v2/a2asrv/push"

	"behalf/bridge/internal/chain"
	"behalf/bridge/internal/events"
)

// Kind of agent behind an endpoint.
const (
	KindRealm     = "realm"     // a p/a2a realm agent: SubmitTask/GetTaskStatus/CancelTask
	KindApprovals = "approvals" // r/behalf approval tasks
)

// ApprovalEvents are the r/behalf events that change an approval task.
var ApprovalEvents = []string{"ApprovalRequested", "ApprovalGranted", "ApprovalRejected", "ApprovalCancelled", "ApprovalExpired"}

// TaskEvents are the realm agents' task events (attrs task, state, context,
// client).
var TaskEvents = []string{"TaskUpdated"}

// AgentConfig is one served agent.
type AgentConfig struct {
	Name   string // URL segment: /agents/<Name>
	Realm  string // package path
	Kind   string
	TxOpts chain.TxOpts
	// Paid agents ask for payment in INPUT_REQUIRED (a2a-x402 metadata).
	Paid bool
	// PayURL is the x402 endpoint paid tasks are paid at (PayURL/<task>);
	// empty leaves the client to Authorize on chain itself.
	PayURL string
	// MPPURL is the MPP gno charge endpoint paid tasks are paid at
	// (MPPURL/<task>); empty offers no MPP.
	MPPURL string
	// ReceiptKey is the base64 ed25519 public key the paid service signs
	// delivery receipts with, published on the card.
	ReceiptKey string
	// TCK maps a2a-tck scenario message ids onto the echo realm's inputs.
	TCK bool
}

// Subscriber is the event feed (events.Feed).
type Subscriber interface {
	Subscribe(ctx context.Context, pkgPath string, types []string) (<-chan events.Event, error)
}

// Backlog is the event history (events.Feed).
type Backlog interface {
	Head(ctx context.Context) (int64, error)
	History(ctx context.Context, pkgPath string, types []string, from, to int64) ([]events.Event, error)
}

// Config is the server's deployment.
type Config struct {
	BaseURL string // public URL agents are reached at, without trailing slash
	ChainID string
	Escrow  string // r/behalf package path
	Default string // agent served at /.well-known/agent-card.json
	Agents  []AgentConfig
	// Clients are the only callers: every A2A request needs one's bearer
	// token, and its txs are signed by that client's signer.
	Clients        []ClientConfig
	RateLimit      RateLimit
	MaxOpenTasks   int           // per client and agent; default 32
	MaxPushConfigs int           // per task; default 4
	PushTimeout    time.Duration // default 5s
	PushWorkers    int           // default 8

	PollInterval   time.Duration // realm task polling; default 2s
	ResolveTimeout time.Duration // unknown tx outcome; default 2m
	WatchTTL       time.Duration // how long open tasks are polled; default 24h
	// TaskTTL is how long a terminal task stays cached after its last
	// change (default 1h); MaxTasks caps cached tasks per agent (default
	// 10000). Forgotten tasks are re-read from the chain on access.
	TaskTTL  time.Duration
	MaxTasks int
	// Backlog reads past events; with it, the approvals agent imports the
	// approval tasks still pending among the last ApprovalsLookback blocks
	// (default 50000) at start.
	Backlog           Backlog
	ApprovalsLookback int64
	// AllowPrivatePush lets push webhooks target loopback/private addresses
	// (TCK and local tests only).
	AllowPrivatePush bool
	Logger           *slog.Logger
}

// Server serves every configured agent from one mux.
type Server struct {
	cfg     Config
	chain   Chain
	feed    Subscriber
	agents  []*agent
	mux     *http.ServeMux
	clients *clients
}

type agent struct {
	cfg    AgentConfig
	b      *backend
	h      *handler
	card   *sdk.AgentCard
	store  *cacheStore
	pushes push.ConfigStore
}

// New reads each agent's card from its realm and builds the handlers.
func New(ctx context.Context, c Chain, feed Subscriber, cfg Config) (*Server, error) {
	if cfg.PollInterval == 0 {
		cfg.PollInterval = 2 * time.Second
	}
	if cfg.ResolveTimeout == 0 {
		cfg.ResolveTimeout = 2 * time.Minute
	}
	if cfg.WatchTTL == 0 {
		cfg.WatchTTL = 24 * time.Hour
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.MaxOpenTasks == 0 {
		cfg.MaxOpenTasks = 32
	}
	if cfg.MaxPushConfigs == 0 {
		cfg.MaxPushConfigs = 4
	}
	if cfg.PushTimeout == 0 {
		cfg.PushTimeout = 5 * time.Second
	}
	if cfg.PushWorkers == 0 {
		cfg.PushWorkers = 8
	}
	if cfg.TaskTTL == 0 {
		cfg.TaskTTL = time.Hour
	}
	if cfg.MaxTasks == 0 {
		cfg.MaxTasks = 10000
	}
	if cfg.ApprovalsLookback == 0 {
		cfg.ApprovalsLookback = 50000
	}
	if len(cfg.Clients) == 0 {
		return nil, errors.New("no clients configured: every A2A request needs a client's bearer token")
	}
	if err := checkClients(cfg.Clients); err != nil {
		return nil, err
	}
	if rl := &cfg.RateLimit; rl.PerSecond > 0 && rl.Burst < 1 {
		rl.Burst = int(math.Max(1, math.Ceil(rl.PerSecond)))
	}
	cfg.BaseURL = strings.TrimSuffix(cfg.BaseURL, "/")
	s := &Server{cfg: cfg, chain: c, feed: feed, mux: http.NewServeMux(), clients: newClients(cfg.Clients, cfg.RateLimit)}
	sender := newAsyncPush(ctx, cfg.PushWorkers, cfg.PushTimeout, cfg.AllowPrivatePush, cfg.Logger)
	seen := map[string]bool{}
	for _, ac := range cfg.Agents {
		if ac.Name == "" || seen[ac.Name] || strings.ContainsAny(ac.Name, "/{}") {
			return nil, fmt.Errorf("agent name %q: empty, duplicate or not a path segment", ac.Name)
		}
		seen[ac.Name] = true
		a, err := s.newAgent(ctx, ac, sender)
		if err != nil {
			return nil, fmt.Errorf("agent %s: %w", ac.Name, err)
		}
		s.agents = append(s.agents, a)
		s.mount(a)
	}
	if cfg.Default != "" {
		a := s.agent(cfg.Default)
		if a == nil {
			return nil, fmt.Errorf("default agent %q not configured", cfg.Default)
		}
		s.mux.Handle("GET "+a2asrv.WellKnownAgentCardPath, a2asrv.NewStaticAgentCardHandler(a.card))
	}
	return s, nil
}

func (s *Server) agent(name string) *agent {
	for _, a := range s.agents {
		if a.cfg.Name == name {
			return a
		}
	}
	return nil
}

// BindSigner gives managed client name its session key, replacing any
// previous one; a zero signer unbinds it. Calls already running keep the
// signer they started with.
func (s *Server) BindSigner(client string, signer chain.Signer) error {
	return s.clients.bind(client, signer)
}

// BindKey gives managed client name key signer in place of prev, keeping
// its other keys; signer becomes its default. Either may be zero.
func (s *Server) BindKey(client string, signer, prev chain.Signer) error {
	return s.clients.bindKey(client, signer, prev, false)
}

// URL is the A2A endpoint of the named agent.
func (s *Server) URL(name string) string { return s.cfg.BaseURL + "/agents/" + name }

func (s *Server) newAgent(ctx context.Context, ac AgentConfig, sender push.Sender) (*agent, error) {
	if ac.Kind != KindRealm && ac.Kind != KindApprovals {
		return nil, fmt.Errorf("unknown kind %q", ac.Kind)
	}
	raw, err := s.chain.QEvalCall(ctx, ac.Realm, "AgentCard")
	if err != nil {
		return nil, fmt.Errorf("read AgentCard: %w", err)
	}
	url := s.URL(ac.Name)
	card, err := bridgeCard(raw, url, ac.Paid, ac.ReceiptKey, ac.MPPURL)
	if err != nil {
		return nil, err
	}
	declareBearer(card)
	// One store per agent, tasks owned by the client that created them.
	store := newCacheStore(storeUser)
	pushes := push.NewInMemoryStore()
	log := s.cfg.Logger.With("agent", ac.Name)
	b := &backend{
		name: ac.Name, realm: ac.Realm, chain: s.chain, opts: ac.TxOpts,
		hub: newHub(store, pushes, sender, s.cfg.WatchTTL, log), log: log, tck: ac.TCK, approvals: ac.Kind == KindApprovals,
		poll: s.cfg.PollInterval, resolveTimeout: s.cfg.ResolveTimeout, watchTTL: s.cfg.WatchTTL,
	}
	for _, sk := range card.Skills {
		b.skills = append(b.skills, sk.ID)
	}
	if ac.Paid {
		b.pay = &payInfo{Network: "gno:" + s.cfg.ChainID, Escrow: s.cfg.Escrow, Resource: url, PayURL: ac.PayURL, MPPURL: ac.MPPURL}
	}
	var exec a2asrv.AgentExecutor = realmExecutor{b}
	if ac.Kind == KindApprovals {
		exec = approvalsExecutor{b}
	}
	enforcer, err := a2asrv.NewAgentCardEnforcer(card)
	if err != nil {
		return nil, err
	}
	inner := a2asrv.NewHandler(exec,
		a2asrv.WithTaskStore(store),
		a2asrv.WithPushNotifications(pushes, sender),
		a2asrv.WithCallInterceptors(enforcer),
		a2asrv.WithLogger(log),
	)
	h := &handler{RequestHandler: inner, b: b, card: card, clients: s.clients, pushes: pushes,
		maxOpen: s.cfg.MaxOpenTasks, maxPushs: s.cfg.MaxPushConfigs}
	return &agent{cfg: ac, b: b, card: card, h: h, store: store, pushes: pushes}, nil
}

// mount serves an agent at /agents/<name>: JSON-RPC on the path with and
// without trailing slash, HTTP+JSON below it, and its card at the well-known
// path below it and at GET on the path itself (a2a-go's resolver fetches a
// URL with a path as the card). Cards are public; everything else needs a
// client's bearer token.
func (s *Server) mount(a *agent) {
	p := "/agents/" + a.cfg.Name
	card := a2asrv.NewStaticAgentCardHandler(a.card)
	s.mux.Handle("GET "+p+a2asrv.WellKnownAgentCardPath, card)
	s.mux.Handle("GET "+p, card)
	rpc := s.clients.authenticate(rpcCompat(a2asrv.NewJSONRPCHandler(a.h)))
	s.mux.Handle("POST "+p, rpc)
	s.mux.Handle("POST "+p+"/{$}", rpc)
	s.mux.Handle(p+"/", s.clients.authenticate(http.StripPrefix(p, restCompat(a2asrv.NewRESTHandler(a.h)))))
}

// Handler is the HTTP handler for every agent.
func (s *Server) Handler() http.Handler { return s.mux }

// Card returns the card served for the named agent.
func (s *Server) Card(name string) *sdk.AgentCard {
	if a := s.agent(name); a != nil {
		return a.card
	}
	return nil
}

// TaskInput is the text input a task of the named agent was submitted with
// through this bridge: its first user message. False when the bridge holds
// no such task or message (submitted elsewhere, or before a restart).
func (s *Server) TaskInput(agent, id string) (string, bool) {
	a := s.agent(agent)
	if a == nil {
		return "", false
	}
	a.store.mu.RLock()
	defer a.store.mu.RUnlock()
	c, ok := a.store.tasks[sdk.TaskID(id)]
	if !ok {
		return "", false
	}
	for _, m := range c.task.History {
		if m.Role != sdk.MessageRoleUser {
			continue
		}
		var texts []string
		for _, p := range m.Parts {
			if t, ok := p.Content.(sdk.Text); ok {
				texts = append(texts, string(t))
			}
		}
		return strings.Join(texts, "\n"), len(texts) > 0
	}
	return "", false
}

// Run follows realm-agent task events, polls open realm-agent tasks and
// follows approval events until ctx ends.
func (s *Server) Run(ctx context.Context) error {
	errc := make(chan error, 3*len(s.agents))
	n := 0
	for _, a := range s.agents {
		n += 2
		go func() { errc <- s.pruneLoop(ctx, a) }()
		switch a.cfg.Kind {
		case KindRealm:
			n++
			go func() { errc <- s.pollLoop(ctx, a) }()
			go func() { errc <- s.taskEventsLoop(ctx, a) }()
		case KindApprovals:
			go func() { errc <- s.approvalsLoop(ctx, a) }()
		}
	}
	var errs []error
	for range n {
		if err := <-errc; err != nil && !errors.Is(err, context.Canceled) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// pollLoop re-reads every watched task. It is the fallback for
// taskEventsLoop: without an event feed (indexer and RPC down, or a gap
// while resubscribing) changes made outside the bridge (a payment linked, a
// cancel by the client's own key) are still seen.
func (s *Server) pollLoop(ctx context.Context, a *agent) error {
	t := time.NewTicker(s.cfg.PollInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
		now := time.Now()
		for id, w := range a.b.hub.watched() {
			if now.After(w.until) {
				a.b.hub.unwatch(id)
				continue
			}
			if a.b.hub.isActive(id) {
				continue
			}
			ct, err := a.b.fetch(ctx, id)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				if !errors.Is(err, errNoTask) {
					a.b.log.Warn("poll task", "task", id, "err", err)
				}
				continue
			}
			if s.clients.owner(ct) != w.owner {
				a.b.hub.unwatch(id)
				continue
			}
			task, err := a.b.hub.apply(withPrincipal(ctx, w.owner), ct, a.b.realm, a.b.pay)
			if err != nil {
				a.b.log.Warn("apply task", "task", id, "err", err)
				continue
			}
			switch {
			case task.Status.State.Terminal() && string(task.Status.State) == ct.Status.State:
				a.b.hub.unwatch(id)
			case !task.Status.State.Terminal():
				// A late commit can leave a task open past its reconcile
				// window; watchFor never goes past the first watch + WatchTTL.
				a.b.hub.watchFor(id, w.owner, a.b.watchTTL)
			}
		}
	}
}

// pruneLoop keeps an agent's task cache bounded; tasks in an execution or
// still polled stay.
func (s *Server) pruneLoop(ctx context.Context, a *agent) error {
	every := min(time.Minute, max(s.cfg.TaskTTL/4, time.Second))
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
		s.prune(ctx, a)
	}
}

func (s *Server) prune(ctx context.Context, a *agent) {
	watched := a.b.hub.watched()
	gone := a.store.prune(s.cfg.TaskTTL, s.cfg.MaxTasks, func(id sdk.TaskID) bool {
		_, w := watched[id]
		return w || a.b.hub.isActive(id)
	})
	forgetPushes(ctx, a.pushes, gone)
}

// Resubscribe delays after a failed or closed event feed.
var feedBackoffMin, feedBackoffMax = time.Second, 30 * time.Second

// follow hands every event of types from the agent's realm to on, calling
// subscribed after each successful subscribe. A failed or closed feed is
// resubscribed with capped exponential backoff.
func (s *Server) follow(ctx context.Context, a *agent, types []string, subscribed func(), on func(events.Event)) error {
	if s.feed == nil {
		<-ctx.Done()
		return ctx.Err()
	}
	delay := feedBackoffMin
	for {
		ch, err := s.feed.Subscribe(ctx, a.cfg.Realm, types)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			a.b.log.Error("event feed subscribe failed", "err", err, "retry_in", delay)
		} else {
			delay = feedBackoffMin
			subscribed()
			for ev := range ch {
				on(ev)
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			a.b.log.Error("event feed closed", "retry_in", delay)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		delay = min(delay*2, feedBackoffMax)
	}
}

// taskEventsLoop applies every realm task a TaskUpdated event names to the
// cache, for tasks of configured clients. A tx's events for one task are
// applied with a single read. Changes missed while resubscribing are left to
// pollLoop.
func (s *Server) taskEventsLoop(ctx context.Context, a *agent) error {
	var last string
	return s.follow(ctx, a, TaskEvents, func() { last = "" }, func(ev events.Event) {
		key := ev.TxHash + "/" + ev.Attrs["task"]
		if ev.TxHash != "" && key == last {
			return
		}
		last = key
		s.importTask(ctx, a, ev)
	})
}

func (s *Server) importTask(ctx context.Context, a *agent, ev events.Event) {
	id := sdk.TaskID(ev.Attrs["task"])
	owner := s.clients.key(ev.Attrs["client"])
	if id == "" || owner == nil || a.b.hub.isActive(id) {
		return
	}
	ct, err := a.b.fetch(ctx, id)
	if err != nil {
		if !errors.Is(err, errNoTask) && ctx.Err() == nil {
			a.b.log.Warn("task event", "task", id, "err", err)
		}
		return
	}
	if s.clients.owner(ct) != owner {
		return
	}
	task, err := a.b.hub.apply(withPrincipal(ctx, owner), ct, a.b.realm, a.b.pay)
	if err != nil {
		a.b.log.Warn("task event", "task", id, "err", err)
		return
	}
	if task.Status.State.Terminal() && string(task.Status.State) == ct.Status.State {
		a.b.hub.unwatch(id)
	}
}

// approvalsLoop imports every approval task an r/behalf event touches, after
// the ones still pending from before the start. Each resubscribe re-imports
// the pending window to cover the gap.
func (s *Server) approvalsLoop(ctx context.Context, a *agent) error {
	return s.follow(ctx, a, ApprovalEvents, func() {
		if s.cfg.Backlog == nil {
			return
		}
		// The subscription starts after the head it read; reading the head
		// again afterwards leaves no gap between history and stream.
		if err := s.importPending(ctx, a); err != nil && ctx.Err() == nil {
			a.b.log.Warn("pending approvals not imported", "err", err)
		}
	}, func(ev events.Event) {
		s.importApproval(ctx, a, ev.Attrs["task"], ev.Type)
	})
}

// maxImport bounds the approval tasks imported at start.
const maxImport = 1000

// importPending imports the approval tasks requested in the lookback window
// and not closed by a later event.
func (s *Server) importPending(ctx context.Context, a *agent) error {
	head, err := s.cfg.Backlog.Head(ctx)
	if err != nil {
		return err
	}
	from := max(head-s.cfg.ApprovalsLookback+1, 1)
	evs, err := s.cfg.Backlog.History(ctx, a.cfg.Realm, ApprovalEvents, from, head)
	if err != nil {
		return err
	}
	ids := pendingApprovals(evs)
	if len(ids) > maxImport {
		ids = ids[len(ids)-maxImport:]
	}
	for _, id := range ids {
		s.importApproval(ctx, a, id, "ApprovalRequested")
	}
	a.b.log.Info("pending approvals imported", "count", len(ids), "from", from, "to", head)
	return nil
}

// pendingApprovals returns, oldest first, the tasks of ApprovalRequested
// events with no later Granted/Rejected/Cancelled/Expired event.
func pendingApprovals(evs []events.Event) []string {
	open := map[string]bool{}
	var order []string
	for _, ev := range evs {
		id := ev.Attrs["task"]
		if id == "" {
			continue
		}
		if ev.Type == "ApprovalRequested" {
			if _, seen := open[id]; !seen {
				order = append(order, id)
			}
			open[id] = true
		} else {
			open[id] = false
		}
	}
	var out []string
	for _, id := range order {
		if open[id] {
			out = append(out, id)
		}
	}
	return out
}

func (s *Server) importApproval(ctx context.Context, a *agent, id, evType string) {
	if id == "" {
		return
	}
	ct, err := a.b.fetch(ctx, sdk.TaskID(id))
	if err != nil {
		if !errors.Is(err, errNoTask) {
			a.b.log.Warn("approval task", "task", id, "event", evType, "err", err)
		}
		return
	}
	owner := s.clients.owner(ct)
	if owner == nil {
		return
	}
	if _, err := a.b.hub.apply(withPrincipal(ctx, owner), ct, a.b.realm, nil); err != nil {
		a.b.log.Warn("approval task", "task", id, "event", evType, "err", err)
	}
}

// SendAs sends text to the named agent as client, as if over A2A with its
// bearer token: the task is the client's, its txs signed by its key key
// ("" for its default).
func (s *Server) SendAs(ctx context.Context, client, key, agentName, text string) (*sdk.Task, error) {
	a, c, err := s.as(client, key, agentName)
	if err != nil {
		return nil, err
	}
	res, err := a.h.SendMessage(withKey(withPrincipal(ctx, c), key), &sdk.SendMessageRequest{Message: sdk.NewMessage(sdk.MessageRoleUser, sdk.NewTextPart(text))})
	if err != nil {
		return nil, err
	}
	t, ok := res.(*sdk.Task)
	if !ok {
		return nil, fmt.Errorf("%s answered without a task", agentName)
	}
	return t, nil
}

// CancelAs cancels client's task id on the named agent, signing with key
// as SendAs.
func (s *Server) CancelAs(ctx context.Context, client, key, agentName, id string) error {
	a, c, err := s.as(client, key, agentName)
	if err != nil {
		return err
	}
	_, err = a.h.CancelTask(withKey(withPrincipal(ctx, c), key), &sdk.CancelTaskRequest{ID: sdk.TaskID(id)})
	return err
}

func (s *Server) as(client, key, agentName string) (*agent, *client, error) {
	a := s.agent(agentName)
	if a == nil {
		return nil, nil, fmt.Errorf("agent %q not configured", agentName)
	}
	for _, c := range s.clients.list {
		if c.cfg.Name == client {
			if _, err := s.clients.signerFor(c, key); err != nil {
				return nil, nil, err
			}
			return a, c, nil
		}
	}
	return nil, nil, fmt.Errorf("client %q not configured", client)
}
