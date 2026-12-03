// Package erc8004 serves each realm agent's ERC-8004 registration file
// (registration-v1): r/agents' `<id>/registration.json` render plus the
// bridge's own A2A endpoint, the realm's Gno address and the EVM
// registrations known from config.
package erc8004

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sync"
	"time"

	"github.com/gnolang/gno/tm2/pkg/crypto"
)

// Renderer reads a realm's Render output (chain.Client).
type Renderer interface {
	Render(ctx context.Context, pkg, path string) (string, error)
}

// Agent is one served realm agent. AgentID is its id on the identity
// registry, 0 until registered. X402 is whether the bridge takes x402
// payments for it; it overrides the realm's x402Support. MPP, when set, is
// its MPP gno charge endpoint, listed as an "MPP" service.
type Agent struct {
	Name    string
	Realm   string
	AgentID uint64
	X402    bool
	MPP     string
}

// MPPVersion is the MPP gno method draft the bridge implements
// (a2a.MPPDraft).
const MPPVersion = "draft-gno-charge-00"

type Config struct {
	Chain       Renderer
	AgentsRealm string // r/agents package path
	BaseURL     string // public bridge origin, no trailing slash
	ChainID     string // Gno chain id
	// Registry is the CAIP-10 identity registry, "eip155:<chain>:0x<addr>".
	Registry string
	Image    string // optional registration-v1 image URL
	Agents   []Agent
}

// RegistryPattern is the CAIP-10 form of Config.Registry.
var RegistryPattern = regexp.MustCompile(`^eip155:[0-9]+:0x[0-9a-fA-F]{40}$`)

// A2AVersion is the A2A protocol version the bridge's cards speak.
const A2AVersion = "1.0.1"

// Service is a registration-v1 services entry.
type Service struct {
	Name     string `json:"name"`
	Endpoint string `json:"endpoint"`
	Version  string `json:"version,omitempty"`
}

// Registration is a registration-v1 entry of registrations[].
type Registration struct {
	AgentID       uint64 `json:"agentId"`
	AgentRegistry string `json:"agentRegistry"`
}

// File is the registration-v1 document.
type File struct {
	Type          string         `json:"type"`
	Name          string         `json:"name"`
	Description   string         `json:"description"`
	Image         string         `json:"image,omitempty"`
	Services      []Service      `json:"services"`
	X402Support   bool           `json:"x402Support"`
	Active        bool           `json:"active"`
	Registrations []Registration `json:"registrations"`
}

// Server serves the registration files.
type Server struct {
	cfg    Config
	byName map[string]Agent
	now    func() time.Time

	mu    sync.Mutex
	cache map[string]cached
}

// CacheTTL bounds how stale a served file is: each GET would otherwise cost
// a chain Render.
const CacheTTL = 60 * time.Second

type cached struct {
	f       *File
	expires time.Time
}

func New(cfg Config) (*Server, error) {
	if cfg.Chain == nil || cfg.AgentsRealm == "" || cfg.BaseURL == "" || cfg.ChainID == "" {
		return nil, fmt.Errorf("erc8004: chain, agents realm, base URL and chain id are required")
	}
	if !RegistryPattern.MatchString(cfg.Registry) {
		return nil, fmt.Errorf("erc8004: registry %q: want eip155:<chain>:0x<address>", cfg.Registry)
	}
	s := &Server{cfg: cfg, byName: map[string]Agent{}, now: time.Now, cache: map[string]cached{}}
	for _, a := range cfg.Agents {
		s.byName[a.Name] = a
	}
	return s, nil
}

// Register mounts the per-agent files and the domain-level listing.
func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /agents/{name}/registration.json", s.agentFile)
	mux.HandleFunc("GET /.well-known/agent-registration.json", s.listing)
}

// CardURL is the A2A agent card URL of a served agent.
func CardURL(baseURL, name string) string {
	return baseURL + "/agents/" + name + "/.well-known/agent-card.json"
}

// RealmAddress is the Gno address of a realm package.
func RealmAddress(realm string) string {
	return crypto.AddressFromPreimage([]byte("pkgPath:" + realm)).String()
}

// Build composes the registration file of a: the realm's render with the
// bridge's A2A endpoint and the realm address appended to its services, and
// x402Support from the bridge's config.
func (s *Server) Build(ctx context.Context, a Agent) (*File, error) {
	raw, err := s.cfg.Chain.Render(ctx, s.cfg.AgentsRealm, a.Realm+"/registration.json")
	if err != nil {
		return nil, err
	}
	var f File
	if err := json.Unmarshal([]byte(raw), &f); err != nil {
		return nil, fmt.Errorf("r/agents render for %s: %q", a.Realm, truncate(raw, 80))
	}
	f.Services = append(f.Services,
		Service{Name: "A2A", Endpoint: CardURL(s.cfg.BaseURL, a.Name), Version: A2AVersion},
		Service{Name: "gno", Endpoint: "gno:" + s.cfg.ChainID + ":" + RealmAddress(a.Realm)},
	)
	if a.MPP != "" {
		f.Services = append(f.Services, Service{Name: "MPP", Endpoint: a.MPP, Version: MPPVersion})
	}
	f.X402Support = a.X402
	if f.Image == "" {
		f.Image = s.cfg.Image
	}
	f.Registrations = s.registrations(a)
	return &f, nil
}

func (s *Server) registrations(a Agent) []Registration {
	if a.AgentID == 0 {
		return []Registration{}
	}
	return []Registration{{AgentID: a.AgentID, AgentRegistry: s.cfg.Registry}}
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func (s *Server) agentFile(w http.ResponseWriter, r *http.Request) {
	a, ok := s.byName[r.PathValue("name")]
	if !ok {
		http.NotFound(w, r)
		return
	}
	s.mu.Lock()
	c, ok := s.cache[a.Name]
	s.mu.Unlock()
	if ok && s.now().Before(c.expires) {
		writeJSON(w, c.f)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	f, err := s.Build(ctx, a)
	if err != nil {
		http.Error(w, "registration unavailable", http.StatusBadGateway)
		return
	}
	s.mu.Lock()
	s.cache[a.Name] = cached{f: f, expires: s.now().Add(CacheTTL)}
	s.mu.Unlock()
	writeJSON(w, f)
}

func (s *Server) listing(w http.ResponseWriter, r *http.Request) {
	out := struct {
		Registrations []Registration `json:"registrations"`
	}{Registrations: []Registration{}}
	for _, a := range s.cfg.Agents {
		out.Registrations = append(out.Registrations, s.registrations(a)...)
	}
	writeJSON(w, out)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "public, max-age=60")
	json.NewEncoder(w).Encode(v)
}
