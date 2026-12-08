package a2a

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"

	"behalf/bridge/internal/chain"
)

// ClientConfig is one external agent allowed to call the bridge. Its signer
// (normally a session key of its grant) signs every tx made for it, so the
// on-chain task client is that key.
type ClientConfig struct {
	Name      string
	TokenHash [32]byte // sha256 of the bearer token; the token itself is never stored
	Signer    chain.Signer
	// Managed clients get their signer at runtime (Server.BindSigner); a
	// zero Signer leaves one unbound until then.
	Managed bool
}

// ErrUnbound answers a managed client's calls before it has a session.
var ErrUnbound = fmt.Errorf("%w: agent has no session yet: give it one in the Behalf app", sdk.ErrUnauthorized)

// RateLimit is a per-client token bucket over A2A requests.
type RateLimit struct {
	PerSecond float64
	Burst     int
}

// client is an authenticated caller.
type client struct {
	cfg ClientConfig
	cs  *clients

	mu     sync.Mutex
	tokens float64
	last   time.Time
}

// allow takes one request from the bucket; it returns the wait before the
// next request would pass when empty.
func (c *client) allow(rl RateLimit, now time.Time) (bool, time.Duration) {
	if rl.PerSecond <= 0 {
		return true, 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.last.IsZero() {
		c.tokens = float64(rl.Burst)
	} else {
		c.tokens = math.Min(float64(rl.Burst), c.tokens+now.Sub(c.last).Seconds()*rl.PerSecond)
	}
	c.last = now
	if c.tokens >= 1 {
		c.tokens--
		return true, 0
	}
	return false, time.Duration((1 - c.tokens) / rl.PerSecond * float64(time.Second))
}

type principalKey struct{}

func withPrincipal(ctx context.Context, c *client) context.Context {
	return context.WithValue(ctx, principalKey{}, c)
}

func principal(ctx context.Context) *client {
	c, _ := ctx.Value(principalKey{}).(*client)
	return c
}

// storeUser is the task store's owner of ctx's requests: the client name.
func storeUser(ctx context.Context) (string, error) {
	if c := principal(ctx); c != nil {
		return c.cfg.Name, nil
	}
	return "", sdk.ErrUnauthenticated
}

// clients resolves bearer tokens and on-chain task clients to callers.
type clients struct {
	list []*client
	rate RateLimit

	// mu guards byKey and every client's cfg.Signer.
	mu    sync.RWMutex
	byKey map[string]*client // signer key address -> client
}

// checkClients rejects configs where two clients could be taken for each
// other: a shared name, token or signer key would let one act on the other's
// tasks.
func checkClients(cfgs []ClientConfig) error {
	names, keys, tokens := map[string]bool{}, map[string]string{}, map[[32]byte]string{}
	for _, c := range cfgs {
		if c.Name == "" || names[c.Name] {
			return fmt.Errorf("client name %q: empty or duplicate", c.Name)
		}
		names[c.Name] = true
		if c.TokenHash == ([32]byte{}) {
			return fmt.Errorf("client %s: no token", c.Name)
		}
		if other, ok := tokens[c.TokenHash]; ok {
			return fmt.Errorf("clients %s and %s have the same token", other, c.Name)
		}
		tokens[c.TokenHash] = c.Name
		if c.Signer.Key().IsZero() {
			if !c.Managed {
				return fmt.Errorf("client %s: no signer", c.Name)
			}
			continue
		}
		k := c.Signer.Key().String()
		if other, ok := keys[k]; ok {
			return fmt.Errorf("clients %s and %s sign with the same key %s: tasks are owned by key", other, c.Name, k)
		}
		keys[k] = c.Name
	}
	return nil
}

func newClients(cfgs []ClientConfig, rl RateLimit) *clients {
	cs := &clients{byKey: map[string]*client{}, rate: rl}
	for _, c := range cfgs {
		cl := &client{cfg: c, cs: cs}
		cs.list = append(cs.list, cl)
		if !c.Signer.Key().IsZero() {
			cs.byKey[c.Signer.Key().String()] = cl
		}
	}
	return cs
}

// signer is c's current signer; ErrUnbound while a managed client has none.
func (cs *clients) signer(c *client) (chain.Signer, error) {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	if c.cfg.Signer.Key().IsZero() {
		return chain.Signer{}, ErrUnbound
	}
	return c.cfg.Signer, nil
}

// key is the client signing with key, nil when none.
func (cs *clients) key(key string) *client {
	cs.mu.RLock()
	defer cs.mu.RUnlock()
	return cs.byKey[key]
}

// bind swaps managed client name's signer; a zero signer unbinds it. Tasks
// its previous key owns are no longer its own.
func (cs *clients) bind(name string, s chain.Signer) error {
	if !s.Key().IsZero() && !s.IsSession() {
		return fmt.Errorf("client %s: a managed client signs with a session key", name)
	}
	cs.mu.Lock()
	defer cs.mu.Unlock()
	var c *client
	for _, x := range cs.list {
		if x.cfg.Name == name {
			c = x
		}
	}
	if c == nil || !c.cfg.Managed {
		return fmt.Errorf("client %q is not a managed client", name)
	}
	k := s.Key().String()
	if other, ok := cs.byKey[k]; ok && other != c && !s.Key().IsZero() {
		return fmt.Errorf("clients %s and %s would sign with the same key %s: tasks are owned by key", other.cfg.Name, name, k)
	}
	if old := c.cfg.Signer.Key(); !old.IsZero() {
		delete(cs.byKey, old.String())
	}
	c.cfg.Signer = s
	if !s.Key().IsZero() {
		cs.byKey[k] = c
	}
	return nil
}

func (cs *clients) byToken(tok string) *client {
	h := sha256.Sum256([]byte(tok))
	var found *client
	for _, c := range cs.list {
		if subtle.ConstantTimeCompare(h[:], c.cfg.TokenHash[:]) == 1 {
			found = c
		}
	}
	return found
}

// owner is the client whose key is the chain task's client; nil when the
// task belongs to no configured client.
func (cs *clients) owner(ct *chainTask) *client {
	g := ct.gnoMeta("")
	k, _ := g["client"].(string)
	return cs.key(k)
}

// authenticate requires "Authorization: Bearer <token>" of a configured
// client (401 otherwise) and applies its rate limit (429).
func (cs *clients) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme, tok, _ := strings.Cut(strings.TrimSpace(r.Header.Get("Authorization")), " ")
		var c *client
		if strings.EqualFold(scheme, "Bearer") && strings.TrimSpace(tok) != "" {
			c = cs.byToken(strings.TrimSpace(tok))
		}
		if c == nil {
			w.Header().Set("WWW-Authenticate", `Bearer realm="behalfd"`)
			http.Error(w, "missing or unknown bearer token", http.StatusUnauthorized)
			return
		}
		if ok, wait := c.allow(cs.rate, time.Now()); !ok {
			w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
			http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
			return
		}
		next.ServeHTTP(w, r.WithContext(withPrincipal(r.Context(), c)))
	})
}

// bearerScheme is the card's security declaration for authenticate.
const bearerScheme = sdk.SecuritySchemeName("bearer")

func declareBearer(c *sdk.AgentCard) {
	c.SecuritySchemes = sdk.NamedSecuritySchemes{
		bearerScheme: sdk.HTTPAuthSecurityScheme{Scheme: "Bearer", Description: "Per-client token issued by the bridge operator."},
	}
	c.SecurityRequirements = sdk.SecurityRequirementsOptions{{bearerScheme: {}}}
}
