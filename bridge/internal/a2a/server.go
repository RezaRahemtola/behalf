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
	"github.com/a2aproject/a2a-go/v2/a2asrv/taskstore"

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

// AgentConfig is one served agent.
type AgentConfig struct {
	Name   string // URL segment: /agents/<Name>
	Realm  string // package path
	Kind   string
	TxOpts chain.TxOpts
	// Paid agents ask for payment in INPUT_REQUIRED (a2a-x402 metadata).
	Paid bool
	// TCK maps a2a-tck scenario message ids onto the echo realm's inputs.
	TCK bool
}

// Subscriber is the event feed (events.Feed).
type Subscriber interface {
	Subscribe(ctx context.Context, pkgPath string, types []string) (<-chan events.Event, error)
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
	cfg  AgentConfig
	b    *backend
	h    *handler
	card *sdk.AgentCard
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
	card, err := bridgeCard(raw, url, ac.Paid)
	if err != nil {
		return nil, err
	}
	declareBearer(card)
	// One store per agent, tasks owned by the client that created them.
	store := taskstore.NewInMemory(&taskstore.InMemoryStoreConfig{Authenticator: storeUser})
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
		b.pay = &payInfo{Network: "gno:" + s.cfg.ChainID, Escrow: s.cfg.Escrow, Resource: url}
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
	return &agent{cfg: ac, b: b, card: card, h: h}, nil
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

// Run polls open realm-agent tasks and follows approval events until ctx
// ends.
func (s *Server) Run(ctx context.Context) error {
	errc := make(chan error, len(s.agents))
	n := 0
	for _, a := range s.agents {
		n++
		switch a.cfg.Kind {
		case KindRealm:
			go func() { errc <- s.pollLoop(ctx, a) }()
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

// pollLoop re-reads every watched task: realm agents emit no task events,
// so changes made outside the bridge (a payment linked, a cancel by the
// client's own key) are only seen by polling.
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

// approvalsLoop imports every approval task an r/behalf event touches.
func (s *Server) approvalsLoop(ctx context.Context, a *agent) error {
	if s.feed == nil {
		<-ctx.Done()
		return ctx.Err()
	}
	ch, err := s.feed.Subscribe(ctx, a.cfg.Realm, ApprovalEvents)
	if err != nil {
		return fmt.Errorf("approvals feed: %w", err)
	}
	for ev := range ch {
		id := ev.Attrs["task"]
		if id == "" {
			continue
		}
		ct, err := a.b.fetch(ctx, sdk.TaskID(id))
		if err != nil {
			if !errors.Is(err, errNoTask) {
				a.b.log.Warn("approval task", "task", id, "event", ev.Type, "err", err)
			}
			continue
		}
		owner := s.clients.owner(ct)
		if owner == nil {
			continue
		}
		if _, err := a.b.hub.apply(withPrincipal(ctx, owner), ct, a.b.realm, nil); err != nil {
			a.b.log.Warn("approval task", "task", id, "event", ev.Type, "err", err)
		}
	}
	return ctx.Err()
}
