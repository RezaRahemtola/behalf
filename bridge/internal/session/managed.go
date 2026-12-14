package session

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gnolang/gno/tm2/pkg/crypto"

	"behalf/bridge/internal/chain"
)

// Managed agents are bridge-run A2A clients whose session key an owner
// gives through the web app: Prepare draws the key and keeps it pending,
// the owner signs MsgCreateSession for it, Commit checks the session on
// chain and binds the client to it. An agent stays bound to its owner until
// that owner's session for it is revoked or expired.

// ManagedAgent is one bridge-run client.
type ManagedAgent struct {
	Name  string // A2A client name
	Label string
	File  string // its key file; missing while unbound
	// OwnerMaxTTL replaces the manager's MaxTTL for keys of Owners.
	OwnerMaxTTL time.Duration
	Owners      []string
}

// maxTTL is the longest key a may take from master.
func (a ManagedAgent) maxTTL(def time.Duration, master string) time.Duration {
	if a.OwnerMaxTTL > 0 && slices.Contains(a.Owners, master) {
		return a.OwnerMaxTTL
	}
	return def
}

// AgentInfo is a managed agent's public state.
type AgentInfo struct {
	Name      string `json:"name"`
	Label     string `json:"label"`
	Bound     bool   `json:"bound"`
	Address   string `json:"address,omitempty"`
	Master    string `json:"master,omitempty"`
	ExpiresAt int64  `json:"expiresAt,omitempty"`
	// MaxTTLSeconds is the longest session the agent takes; masters in
	// Owners get OwnerMaxTTLSeconds instead.
	MaxTTLSeconds      int64    `json:"maxTtlSeconds"`
	OwnerMaxTTLSeconds int64    `json:"ownerMaxTtlSeconds,omitempty"`
	Owners             []string `json:"owners,omitempty"`
}

// Prepared is a pending key as the owner signs it; it holds no secret.
type Prepared struct {
	Agent      string
	Master     string
	Address    string
	PubKey     crypto.PubKey
	AllowPaths []string
	SpendLimit string
	ExpiresAt  int64
}

// ManagerConfig configures a Manager.
type ManagerConfig struct {
	Chain     Chain
	ChainID   string
	Namespace string
	// SpendLimit (ugnot) is every managed session's limit.
	SpendLimit int64
	Agents     []ManagedAgent
	// Bind swaps the signer of an A2A client (a2a.Server.BindSigner).
	Bind func(client string, s chain.Signer) error
	// MaxTTL caps a session's lifetime; default DefaultManagedTTL.
	MaxTTL time.Duration
	// PendingTTL is how long a prepared key waits for its session; default
	// 30m. After that it is dropped unless its session is live on chain.
	PendingTTL time.Duration
	// MaxPending caps prepared keys waiting per agent (default 16) and per
	// requester (default 4); a prepare over a cap is refused with ErrBusy,
	// never served by dropping a waiting key.
	MaxPending          int
	MaxPendingRequester int
	Logger              *slog.Logger
}

// DefaultManagedTTL caps a bridge agent's session: an owner's binding ends
// within a day unless renewed, so an agent cannot be held for long.
const DefaultManagedTTL = 24 * time.Hour

var (
	// ErrUnknownAgent is a name that is not a managed agent.
	ErrUnknownAgent = errors.New("not a bridge agent")
	// ErrBusy refuses a prepare while too many keys wait for their session.
	ErrBusy = errors.New("too many keys are waiting for their session; try again in a few minutes")
)

// BoundError refuses to rebind an agent whose current owner's session is
// still live.
type BoundError struct {
	Master    string
	ExpiresAt int64
}

func (e *BoundError) Error() string {
	return fmt.Sprintf("bound to %s; its owner must revoke first", e.Master)
}

// Manager prepares, commits and tracks managed agents' session keys.
type Manager struct {
	cfg ManagerConfig

	// locks serialize each agent's live check, pending keys and bind.
	locks map[string]*sync.Mutex

	mu    sync.Mutex
	bound map[string]*KeyFile // agent -> key in use
	// requester of each pending key's address, for MaxPendingRequester.
	requester map[string]string
}

// NewManager reads the agents' key files; an existing file is the agent's
// binding at start.
func NewManager(cfg ManagerConfig) (*Manager, error) {
	if cfg.MaxTTL == 0 {
		cfg.MaxTTL = DefaultManagedTTL
	}
	if cfg.PendingTTL == 0 {
		cfg.PendingTTL = 30 * time.Minute
	}
	if cfg.MaxPending == 0 {
		cfg.MaxPending = 16
	}
	if cfg.MaxPendingRequester == 0 {
		cfg.MaxPendingRequester = 4
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.Namespace == "" || strings.Contains(cfg.Namespace, "/") {
		return nil, fmt.Errorf("managed agents need a namespace (one path segment), got %q", cfg.Namespace)
	}
	if cfg.SpendLimit <= 0 {
		return nil, errors.New("managed agents need a positive spend limit")
	}
	m := &Manager{cfg: cfg, bound: map[string]*KeyFile{}, requester: map[string]string{}, locks: map[string]*sync.Mutex{}}
	names, files := map[string]bool{}, map[string]bool{}
	for _, a := range cfg.Agents {
		if a.Name == "" || names[a.Name] || a.File == "" || files[a.File] {
			return nil, fmt.Errorf("managed agent %q: empty or duplicate name or key file", a.Name)
		}
		names[a.Name], files[a.File] = true, true
		m.locks[a.Name] = &sync.Mutex{}
		kf, err := ReadKeyFile(a.File)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("managed agent %s: %w", a.Name, err)
		}
		if kf.ChainID != "" && kf.ChainID != cfg.ChainID {
			return nil, fmt.Errorf("managed agent %s: key is for chain %s, not %s", a.Name, kf.ChainID, cfg.ChainID)
		}
		m.bound[a.Name] = kf
	}
	return m, nil
}

func (m *Manager) agent(name string) (ManagedAgent, bool) {
	for _, a := range m.cfg.Agents {
		if a.Name == name {
			return a, true
		}
	}
	return ManagedAgent{}, false
}

// Signer is the bound signer of agent at start; ok is false while unbound.
func (m *Manager) Signer(agent string) (s chain.Signer, ok bool, err error) {
	m.mu.Lock()
	kf := m.bound[agent]
	m.mu.Unlock()
	if kf == nil {
		return chain.Signer{}, false, nil
	}
	s, err = kf.Signer()
	return s, err == nil, err
}

func (m *Manager) info(a ManagedAgent, kf *KeyFile) AgentInfo {
	label := a.Label
	if label == "" {
		label = a.Name
	}
	out := AgentInfo{Name: a.Name, Label: label, MaxTTLSeconds: int64(m.cfg.MaxTTL / time.Second)}
	if a.OwnerMaxTTL > 0 && len(a.Owners) > 0 {
		out.OwnerMaxTTLSeconds, out.Owners = int64(a.OwnerMaxTTL/time.Second), a.Owners
	}
	if kf != nil {
		out.Bound, out.Address, out.Master, out.ExpiresAt = true, kf.Address, kf.Master, kf.ExpiresAt
	}
	return out
}

// Agents lists the managed agents in config order.
func (m *Manager) Agents() []AgentInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]AgentInfo, 0, len(m.cfg.Agents))
	for _, a := range m.cfg.Agents {
		out = append(out, m.info(a, m.bound[a.Name]))
	}
	return out
}

// Managed reports whether address is a managed agent's bound key.
func (m *Manager) Managed(address string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, kf := range m.bound {
		if kf.Address == address {
			return true
		}
	}
	return false
}

// live reports whether kf's session is on chain and unexpired.
func (m *Manager) live(ctx context.Context, kf *KeyFile) (bool, error) {
	master, err := crypto.AddressFromBech32(kf.Master)
	if err != nil {
		return false, err
	}
	now, err := m.cfg.Chain.BlockTime(ctx)
	if err != nil {
		return false, err
	}
	ss, err := m.cfg.Chain.Sessions(ctx, master)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(ss, func(s chain.Session) bool { return s.Address.String() == kf.Address && !s.Expired(now) }), nil
}

// free refuses with a BoundError while agent's current session is live.
func (m *Manager) free(ctx context.Context, agent string) error {
	m.mu.Lock()
	kf := m.bound[agent]
	m.mu.Unlock()
	if kf == nil {
		return nil
	}
	live, err := m.live(ctx, kf)
	if err != nil {
		return err
	}
	if live {
		return &BoundError{Master: kf.Master, ExpiresAt: kf.ExpiresAt}
	}
	return nil
}

// MaxTTL is the longest session a managed agent takes.
func (m *Manager) MaxTTL() time.Duration { return m.cfg.MaxTTL }

// Prepare draws a pending key of agent for master, expiring at expiresAt
// (or after ttl). The agent must be free. Nothing here proves the caller
// controls master: binding needs master's own create_session tx (Commit).
// requester (the caller's IP) only counts toward MaxPendingRequester.
// replaces names a key this caller drew before and no longer wants: it is
// dropped first when it is master's, drawn by requester, and not signed.
func (m *Manager) Prepare(ctx context.Context, agent string, master crypto.Address, expiresAt int64, ttl time.Duration, requester, replaces string) (*Prepared, error) {
	a, ok := m.agent(agent)
	if !ok {
		return nil, ErrUnknownAgent
	}
	l := m.locks[agent]
	l.Lock()
	defer l.Unlock()
	if err := m.free(ctx, agent); err != nil {
		return nil, err
	}
	if err := m.sweep(ctx, a, requester, master.String(), replaces); err != nil {
		return nil, err
	}
	kf, err := Prepare(ctx, m.cfg.Chain, master, Request{
		Name: agent, ChainID: m.cfg.ChainID, Namespace: m.cfg.Namespace,
		TTL: ttl, ExpiresAt: expiresAt, MaxTTL: a.maxTTL(m.cfg.MaxTTL, master.String()),
		SpendLimit: m.cfg.SpendLimit, SpendPer: m.cfg.MaxTTL, Out: a.File,
	})
	if err != nil {
		return nil, err
	}
	pub, err := crypto.PubKeyFromBech32(kf.PubKey)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.requester[kf.Address] = requester
	m.mu.Unlock()
	m.cfg.Logger.Info("managed session prepared", "agent", agent, "master", kf.Master, "address", kf.Address, "expiresAt", kf.ExpiresAt)
	return &Prepared{
		Agent: agent, Master: kf.Master, Address: kf.Address, PubKey: pub,
		AllowPaths: kf.AllowPaths, SpendLimit: kf.SpendLimit, ExpiresAt: kf.ExpiresAt,
	}, nil
}

// signed reports whether kf's prepared session is live on chain: its
// master signed it.
func (m *Manager) signed(ctx context.Context, kf *KeyFile, now time.Time) (bool, error) {
	master, err := crypto.AddressFromBech32(kf.Master)
	if err != nil {
		return false, err
	}
	ss, err := m.cfg.Chain.Sessions(ctx, master)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(ss, func(s chain.Session) bool { return kf.Matches(s) && !s.Expired(now) }), nil
}

type waiting struct {
	path string
	at   time.Time
	kf   *KeyFile
}

// waitingKeys lists a's pending keys, oldest first; unreadable ones are
// kept and counted with a nil kf.
func (m *Manager) waitingKeys(a ManagedAgent) []waiting {
	paths, _ := filepath.Glob(filepath.Join(PendingDir(a.File), "*.json"))
	var out []waiting
	for _, p := range paths {
		fi, err := os.Stat(p)
		if err != nil {
			continue
		}
		kf, err := ReadKeyFile(p)
		if err != nil {
			m.cfg.Logger.Warn("unreadable pending key kept", "file", p, "err", err)
			kf = nil
		}
		out = append(out, waiting{p, fi.ModTime(), kf})
	}
	slices.SortStableFunc(out, func(x, y waiting) int { return x.at.Compare(y.at) })
	return out
}

func (m *Manager) drop(w waiting) {
	os.Remove(w.path)
	if w.kf != nil {
		m.mu.Lock()
		delete(m.requester, w.kf.Address)
		m.mu.Unlock()
	}
}

// sweep resolves agent a's pending keys: the oldest key its master signed
// is bound right away (the agent is free: the caller checked); a key not
// signed past PendingTTL is dropped; a key whose state the chain can't
// tell is kept; replaces is dropped per Prepare. Then it refuses with
// ErrBusy when a cap is reached, or with a BoundError when it bound the
// agent. a's lock must be held.
func (m *Manager) sweep(ctx context.Context, a ManagedAgent, requester, master, replaces string) error {
	wall := time.Now()
	now, err := m.cfg.Chain.BlockTime(ctx)
	if err != nil {
		return err
	}
	total, byRequester := 0, 0
	for _, w := range m.waitingKeys(a) {
		if w.kf == nil {
			total++
			continue
		}
		signed, err := m.signed(ctx, w.kf, now)
		switch {
		case err == nil && signed:
			addr, _ := crypto.AddressFromBech32(w.kf.Address)
			info, err := m.bindLocked(ctx, a, addr)
			if err != nil {
				return err
			}
			return &BoundError{Master: info.Master, ExpiresAt: info.ExpiresAt}
		case err == nil && wall.Sub(w.at) > m.cfg.PendingTTL:
			m.drop(w)
			continue
		}
		m.mu.Lock()
		mine := requester != "" && m.requester[w.kf.Address] == requester
		m.mu.Unlock()
		if err == nil && replaces != "" && w.kf.Address == replaces && w.kf.Master == master && mine {
			m.drop(w)
			continue
		}
		total++
		if mine {
			byRequester++
		}
	}
	if total >= m.cfg.MaxPending || byRequester >= m.cfg.MaxPendingRequester {
		return ErrBusy
	}
	return nil
}

// Commit binds agent to the prepared key of address once its session is
// live on chain. Committing the key already bound is a no-op.
func (m *Manager) Commit(ctx context.Context, agent string, address crypto.Address) (AgentInfo, error) {
	a, ok := m.agent(agent)
	if !ok {
		return AgentInfo{}, ErrUnknownAgent
	}
	l := m.locks[agent]
	l.Lock()
	defer l.Unlock()
	m.mu.Lock()
	cur := m.bound[agent]
	m.mu.Unlock()
	if cur != nil && cur.Address == address.String() {
		return m.info(a, cur), nil
	}
	if err := m.free(ctx, agent); err != nil {
		return AgentInfo{}, err
	}
	return m.bindLocked(ctx, a, address)
}

// bindLocked binds a to the verified pending key of address, then makes it
// a's key file; the agent must be free and a's lock held. The master's
// other waiting keys of a that it signed are dropped: one binding per
// signature round, so a master can't keep spare signed keys in the queue.
func (m *Manager) bindLocked(ctx context.Context, a ManagedAgent, address crypto.Address) (AgentInfo, error) {
	kf, err := Verify(ctx, m.cfg.Chain, a.File, address)
	if err != nil {
		return AgentInfo{}, err
	}
	s, err := kf.Signer()
	if err != nil {
		return AgentInfo{}, err
	}
	m.mu.Lock()
	prev := m.bound[a.Name]
	m.mu.Unlock()
	if err := m.cfg.Bind(a.Name, s); err != nil {
		return AgentInfo{}, fmt.Errorf("bind %s: %w", a.Name, err)
	}
	if err := Promote(a.File, kf.Address); errors.Is(err, ErrNotDurable) {
		m.cfg.Logger.Warn("managed key saved but not synced", "agent", a.Name, "err", err)
	} else if err != nil {
		back := chain.Signer{}
		if prev != nil {
			if ps, perr := prev.Signer(); perr == nil {
				back = ps
			}
		}
		if berr := m.cfg.Bind(a.Name, back); berr != nil {
			m.cfg.Logger.Error("rolling back a bind failed", "agent", a.Name, "err", berr)
		}
		return AgentInfo{}, fmt.Errorf("save %s key: %w", a.Name, err)
	}
	m.mu.Lock()
	m.bound[a.Name] = kf
	delete(m.requester, kf.Address)
	m.mu.Unlock()
	if now, err := m.cfg.Chain.BlockTime(ctx); err == nil {
		for _, w := range m.waitingKeys(a) {
			if w.kf != nil && w.kf.Master == kf.Master {
				if signed, err := m.signed(ctx, w.kf, now); err == nil && signed {
					m.drop(w)
				}
			}
		}
	}
	m.cfg.Logger.Info("managed session bound", "agent", a.Name, "master", kf.Master, "address", kf.Address)
	return m.info(a, kf), nil
}

// Unbind removes agent's key file and every waiting key (operator command;
// the running bridge keeps its signer until restarted).
func Unbind(a ManagedAgent) ([]string, error) {
	var removed []string
	paths, _ := filepath.Glob(filepath.Join(PendingDir(a.File), "*.json"))
	for _, p := range append(paths, a.File) {
		if err := os.Remove(p); err == nil {
			removed = append(removed, p)
		} else if !errors.Is(err, os.ErrNotExist) {
			return removed, err
		}
	}
	os.Remove(PendingDir(a.File))
	return removed, nil
}
