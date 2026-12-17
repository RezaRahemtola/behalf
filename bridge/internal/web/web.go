// Package web serves the human-facing pages of behalfd: the approval page
// that notifications link to (/a/{grant}/{task}) and the notification
// subscribe page (/notify), with gnotif as the primary channel and the
// bridge's own Web Push (/bp/) as the backup.
package web

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gnolang/gno/tm2/pkg/crypto"

	"behalf/bridge/internal/chain"
	"behalf/bridge/internal/events"
	"behalf/bridge/internal/webpush"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed static/style.css static/fonts/mona-sans.woff2 static/notify.js static/bp-sw.js static/vendor/gnotif-0.4.0/gnotif.js static/vendor/gnotif-0.4.0/sw.js static/vendor/gnotif-0.4.0/LICENSE
var staticFS embed.FS

// Chain reads chain state (chain.Client).
type Chain interface {
	QEval(ctx context.Context, pkg, expr string) (string, error)
	QEvalCall(ctx context.Context, pkg, fn string, args ...string) (string, error)
	Render(ctx context.Context, pkg, path string) (string, error)
	Height(ctx context.Context) (int64, error)
	Sessions(ctx context.Context, master crypto.Address) ([]chain.Session, error)
	TxResult(ctx context.Context, hash string) (*chain.TxStatus, error)
}

// Subscriber is the event feed (events.Feed).
type Subscriber interface {
	Subscribe(ctx context.Context, pkgPath string, types []string) (<-chan events.Event, error)
	History(ctx context.Context, pkgPath string, types []string, from, to int64) ([]events.Event, error)
	IndexedHeight(ctx context.Context) (int64, error)
}

// Gnotif is the primary notification server the subscribe page uses.
type Gnotif struct {
	Server  string // gnotif server base URL, e.g. https://gnotif.xyz/onyx; empty disables gnotif
	Network string // label only, e.g. "onyx"
}

// Push is the backup Web Push channel; nil in Config disables it.
type Push struct {
	VAPID   *webpush.VAPID
	Subject string // mailto: or https: contact sent to push services
	// StoreFile keeps subscriptions across restarts; empty keeps them in
	// memory only.
	StoreFile        string
	MaxSubscriptions int // default 10000
	MaxPerAddress    int // default 5
	// TTL is how long a subscription lasts unless renewed by subscribing
	// again; default 60 days.
	TTL time.Duration
	// EndpointHosts are the push service hosts subscriptions may point at
	// ("*.example.com" matches subdomains); default DefaultPushHosts.
	EndpointHosts []string
	// AllowInsecureEndpoints accepts any http(s) endpoint (local tests only).
	AllowInsecureEndpoints bool
	Client                 *http.Client
	Workers                int // default 4
}

// DefaultPushHosts are the push services browsers use (same list as gnotif).
var DefaultPushHosts = []string{
	"fcm.googleapis.com",
	"updates.push.services.mozilla.com",
	"web.push.apple.com",
	"*.notify.windows.com",
}

// RateLimit is a per-IP token bucket over approval page loads and
// subscription changes.
type RateLimit struct {
	PerSecond float64
	Burst     int
}

// Config is the web pages' deployment.
type Config struct {
	BaseURL string // public origin of behalfd (scheme://host[:port]); POSTs must come from it
	Escrow  string // r/behalf package path
	Gnoweb  string // gnoweb base URL the Approve/Reject links open, e.g. https://gno.land
	Gnotif  Gnotif
	Push    *Push
	// App, when set, serves the web app at /app/ and /api/config.
	App *App
	// ChainID, Namespace and AgentsRealm are published by /api/config.
	ChainID     string
	Namespace   string
	AgentsRealm string
	// Agents are the realm agents /api/config offers as one-click payees.
	Agents []RealmAgent
	// AppFS replaces the embedded app build (tests).
	AppFS fs.FS
	// Managed reports whether behalfd holds the session key of an address;
	// nil means none.
	Managed func(address string) bool
	// BridgeAgents, when set with App, serves /api/sessions/prepare and
	// /api/sessions/commit and lists the agents in /api/config.
	BridgeAgents BridgeAgents
	// Cards gives the A2A card served for a realm agent name (for
	// /api/agents); nil leaves cards out.
	Cards func(name string) any
	// Demo, when set with App, serves /api/demo, /api/demo/hire and
	// /api/demo/pay.
	Demo Demo
	// RateLimit defaults to 2/s with burst 10.
	RateLimit RateLimit
	// TrustForwardedFor takes the client IP from the last X-Forwarded-For
	// entry; set it only behind a proxy that appends that header.
	TrustForwardedFor bool
	Logger            *slog.Logger
	Now               func() time.Time
}

// RealmAgent is a realm agent behalfd serves.
type RealmAgent struct {
	Name  string `json:"name"`
	Realm string `json:"realm"`
	Paid  bool   `json:"paid"`
	// PayURL and MPPURL are where its tasks are paid (x402, MPP).
	PayURL string `json:"payUrl,omitempty"`
	MPPURL string `json:"mppUrl,omitempty"`
	// Registration is set when behalfd serves its ERC-8004 registration file.
	Registration bool `json:"registration,omitempty"`
}

// Server serves the pages and sends backup pushes.
type Server struct {
	cfg     Config
	chain   Chain
	feed    Subscriber
	origin  string
	gnoweb  string
	webPath string // escrow's gnoweb path, e.g. /r/<ns>/behalf/v0
	pages   map[string]*template.Template
	appFS   fs.FS
	limiter *limiter
	// cfgLimiter is the bucket of /api/config, which every page load reads;
	// 5x the main limit so API traffic cannot starve it.
	cfgLimiter *limiter
	// prepLimiter is the extra bucket of /api/sessions/prepare.
	prepLimiter *limiter
	demoLimiter *limiter
	// readLimiter is the bucket of the app's GET /api reads.
	readLimiter *limiter
	store       *store
	sender      *webpush.Sender
	csp         string
	notifCSP    string
	api         *apiState
	tasks       *taskIndex
	hub         *hub // the activity feed; nil without App or feed
}

// New checks cfg and loads the subscription store.
func New(c Chain, feed Subscriber, cfg Config) (*Server, error) {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.RateLimit.PerSecond == 0 {
		cfg.RateLimit = RateLimit{PerSecond: 2, Burst: 10}
	}
	if cfg.RateLimit.Burst < 1 {
		cfg.RateLimit.Burst = 1
	}
	if !strings.HasPrefix(cfg.Escrow, "gno.land/r/") {
		return nil, fmt.Errorf("web: escrow %q is not a gno.land/r/ package path", cfg.Escrow)
	}
	origin, err := originOf(cfg.BaseURL)
	if err != nil {
		return nil, fmt.Errorf("web: baseURL: %w", err)
	}
	gnoweb, err := originOf(cfg.Gnoweb)
	if err != nil {
		return nil, fmt.Errorf("web: gnoweb: %w", err)
	}
	s := &Server{
		cfg: cfg, chain: c, feed: feed, origin: origin, gnoweb: gnoweb,
		webPath:     strings.TrimPrefix(cfg.Escrow, "gno.land"),
		limiter:     newLimiter(cfg.RateLimit, 10000),
		cfgLimiter:  newLimiter(RateLimit{PerSecond: cfg.RateLimit.PerSecond * 5, Burst: cfg.RateLimit.Burst * 5}, 10000),
		prepLimiter: newLimiter(prepareRate, 10000),
		demoLimiter: newLimiter(demoRate, 10000),
	}
	if cfg.App != nil {
		a := *cfg.App
		a.defaults()
		if _, err := originOf(a.RPCPublic); err != nil {
			return nil, fmt.Errorf("web: app rpcPublic: %w", err)
		}
		s.cfg.App = &a
		s.readLimiter = newLimiter(a.ReadLimit, 10000)
		s.api = newAPIState()
		s.tasks = newTaskIndex()
		if feed != nil {
			s.hub = newHub(s)
		}
		if s.appFS = cfg.AppFS; s.appFS == nil {
			if s.appFS, err = fs.Sub(appFS, "appdist"); err != nil {
				return nil, err
			}
		}
	}
	connect := "'self'"
	if cfg.Gnotif.Server != "" {
		g, err := originOf(cfg.Gnotif.Server)
		if err != nil {
			return nil, fmt.Errorf("web: gnotif server: %w", err)
		}
		connect += " " + g
	}
	s.csp = "default-src 'none'; style-src 'self'; font-src 'self'; img-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
	s.notifCSP = "default-src 'none'; style-src 'self'; font-src 'self'; img-src 'self'; script-src 'self'; worker-src 'self'; connect-src " + connect +
		"; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
	if p := cfg.Push; p != nil {
		if p.VAPID == nil || !(strings.HasPrefix(p.Subject, "mailto:") || strings.HasPrefix(p.Subject, "https://")) {
			return nil, errors.New("web: push needs a VAPID key and a mailto: or https: subject")
		}
		if p.MaxSubscriptions == 0 {
			p.MaxSubscriptions = 10000
		}
		if p.MaxPerAddress == 0 {
			p.MaxPerAddress = 5
		}
		if len(p.EndpointHosts) == 0 {
			p.EndpointHosts = DefaultPushHosts
		}
		if p.TTL == 0 {
			p.TTL = 60 * 24 * time.Hour
		}
		if p.Workers == 0 {
			p.Workers = 4
		}
		if p.Client == nil {
			p.Client = &http.Client{
				Timeout:       10 * time.Second,
				Transport:     &http.Transport{Proxy: nil, MaxIdleConnsPerHost: 4},
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			}
		}
		if s.store, err = openStore(p.StoreFile, p.MaxSubscriptions, p.MaxPerAddress); err != nil {
			return nil, err
		}
		s.sender = &webpush.Sender{VAPID: p.VAPID, Subject: p.Subject, Client: p.Client, TTL: 24 * time.Hour}
	}
	if s.pages, err = parsePages(); err != nil {
		return nil, err
	}
	return s, nil
}

// originOf returns scheme://host of an absolute http(s) URL.
func originOf(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return "", fmt.Errorf("%q is not an absolute http(s) URL", raw)
	}
	return u.Scheme + "://" + u.Host, nil
}

func parsePages() (map[string]*template.Template, error) {
	base, err := template.New("base.html").ParseFS(templateFS, "templates/base.html")
	if err != nil {
		return nil, err
	}
	pages := map[string]*template.Template{}
	for _, name := range []string{"approval", "notify"} {
		t, err := template.Must(base.Clone()).ParseFS(templateFS, "templates/"+name+".html")
		if err != nil {
			return nil, err
		}
		pages[name] = t
	}
	return pages, nil
}

// Register adds the pages' routes to mux.
func (s *Server) Register(mux *http.ServeMux) {
	mux.Handle("GET /a/{grant}/{task}", s.limited(http.HandlerFunc(s.approval)))
	mux.HandleFunc("GET /notify", s.notify)
	mux.HandleFunc("GET /sw.js", s.serveFile("static/vendor/gnotif-0.4.0/sw.js", "no-cache"))
	mux.HandleFunc("GET /bp/sw.js", s.serveFile("static/bp-sw.js", "no-cache"))
	mux.HandleFunc("GET /static/style.css", s.serveFile("static/style.css", "public, max-age=300"))
	mux.HandleFunc("GET /static/mona-sans.woff2", s.serveFile("static/fonts/mona-sans.woff2", "public, max-age=86400, immutable"))
	mux.HandleFunc("GET /static/notify.js", s.serveFile("static/notify.js", "no-cache"))
	mux.HandleFunc("GET /static/gnotif-0.4.0.js", s.serveFile("static/vendor/gnotif-0.4.0/gnotif.js", "public, max-age=86400, immutable"))
	mux.HandleFunc("GET /static/gnotif-0.4.0.LICENSE", s.serveFile("static/vendor/gnotif-0.4.0/LICENSE", "public, max-age=86400"))
	if s.cfg.App != nil {
		s.registerApp(mux)
	}
	if s.store != nil {
		mux.Handle("POST /bp/subscribe", s.limited(s.sameOrigin(http.HandlerFunc(s.subscribe))))
		mux.Handle("POST /bp/unsubscribe", s.limited(s.sameOrigin(http.HandlerFunc(s.unsubscribe))))
	}
}

// reads applies the app's read bucket.
func (s *Server) reads(next http.Handler) http.Handler { return s.limitedBy(s.readLimiter, next) }

// Handler serves only the pages (tests and standalone use).
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	s.Register(mux)
	return mux
}

func (s *Server) serveFile(name, cache string) http.HandlerFunc {
	bz, err := fs.ReadFile(staticFS, name)
	if err != nil {
		panic(err)
	}
	ctype := "text/javascript; charset=utf-8"
	switch {
	case strings.HasSuffix(name, ".css"):
		ctype = "text/css; charset=utf-8"
	case strings.HasSuffix(name, ".woff2"):
		ctype = "font/woff2"
	case strings.HasSuffix(name, "LICENSE"):
		ctype = "text/plain; charset=utf-8"
	}
	return func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Type", ctype)
		h.Set("Cache-Control", cache)
		h.Set("X-Content-Type-Options", "nosniff")
		if strings.HasSuffix(name, ".js") {
			// The CSP of a worker script applies to the worker itself.
			h.Set("Content-Security-Policy", s.notifCSP)
		}
		w.Write(bz)
	}
}

func (s *Server) securityHeaders(w http.ResponseWriter, csp string) {
	h := w.Header()
	h.Set("Content-Security-Policy", csp)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
}

func (s *Server) render(w http.ResponseWriter, page string, status int, data any) {
	var b strings.Builder
	if err := s.pages[page].ExecuteTemplate(&b, "base.html", data); err != nil {
		s.cfg.Logger.Error("render", "page", page, "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	w.Write([]byte(b.String()))
}

// Run follows the escrow for the activity feed and sends backup pushes for
// ApprovalRequested events until ctx ends; event streams end with it.
func (s *Server) Run(ctx context.Context) error {
	if s.hub != nil {
		ctx, cancel := context.WithCancel(ctx)
		go s.hub.run(ctx)
		defer func() {
			cancel()
			<-s.hub.done
		}()
	}
	if s.store == nil || s.feed == nil {
		<-ctx.Done()
		return ctx.Err()
	}
	return s.pushLoop(ctx)
}
