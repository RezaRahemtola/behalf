package web

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/gnolang/gno/tm2/pkg/crypto"
	"github.com/gnolang/gno/tm2/pkg/crypto/secp256k1"

	"behalf/bridge/internal/session"
)

// BridgeAgents hands out the session keys of bridge-run agents
// (session.Manager). Its key material never reaches this package.
type BridgeAgents interface {
	Agents(owner string) []session.AgentInfo
	Prepare(ctx context.Context, agent string, master crypto.Address, expiresAt int64, ttl time.Duration, requester, replaces string) (*session.Prepared, error)
	Commit(ctx context.Context, agent string, address crypto.Address) (session.AgentInfo, error)
}

// prepareRate is the per-IP bucket of well-formed /api/sessions/prepare
// calls, on top of the API's: each draws a key and writes a file.
var prepareRate = RateLimit{PerSecond: 0.1, Burst: 5}

func (s *Server) registerSessions(mux *http.ServeMux) {
	if s.cfg.BridgeAgents == nil {
		return
	}
	mux.Handle("POST /api/sessions/prepare", s.limited(s.sameOrigin(http.HandlerFunc(s.apiPrepare))))
	mux.Handle("POST /api/sessions/commit", s.limited(s.sameOrigin(http.HandlerFunc(s.apiCommit))))
}

func decodeStrict(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func validAgentName(s string) bool { return validToken(s) }

func anyOf(pub crypto.PubKey) *anyKey {
	pk, ok := pub.(secp256k1.PubKeySecp256k1)
	if !ok {
		return nil
	}
	return &anyKey{TypeURL: "/tm.PubKeySecp256k1", Value: base64.StdEncoding.EncodeToString(append([]byte{0x0a, 0x21}, pk[:]...))}
}

type prepareReq struct {
	Agent      string `json:"agent"`
	Master     string `json:"master"`
	TTLSeconds int64  `json:"ttlSeconds"`
	ExpiresAt  int64  `json:"expiresAt"`
	// Replaces is an unsigned key the caller drew before, to drop.
	Replaces string `json:"replaces,omitempty"`
}

type prepareOut struct {
	Agent      string   `json:"agent"`
	Master     string   `json:"master"`
	Address    string   `json:"address"`
	PubKey     string   `json:"pubkey"`
	Any        *anyKey  `json:"any"`
	AllowPaths []string `json:"allowPaths"`
	SpendLimit string   `json:"spendLimit"`
	ExpiresAt  int64    `json:"expiresAt"`
}

func (s *Server) apiPrepare(w http.ResponseWriter, r *http.Request) {
	var req prepareReq
	if err := decodeStrict(r, &req); err != nil {
		badRequest(w, "bad JSON")
		return
	}
	if !validAgentName(req.Agent) {
		badRequest(w, "agent must be a bridge agent name")
		return
	}
	if !validAddress(req.Master) {
		badRequest(w, "master must be a g1 address")
		return
	}
	if req.Replaces != "" && !validAddress(req.Replaces) {
		badRequest(w, "replaces must be a g1 address")
		return
	}
	if (req.TTLSeconds > 0) == (req.ExpiresAt > 0) || req.TTLSeconds < 0 || req.ExpiresAt < 0 {
		badRequest(w, "set exactly one of ttlSeconds and expiresAt")
		return
	}
	if ok, wait := s.prepLimiter.allow(s.clientIP(r), s.cfg.Now()); !ok {
		w.Header().Set("Retry-After", retryAfter(wait))
		writeValue(w, http.StatusTooManyRequests, sessionErr{Error: "too many keys requested; retry shortly", Code: "rate_limited"})
		return
	}
	master, _ := crypto.AddressFromBech32(req.Master)
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()
	p, err := s.cfg.BridgeAgents.Prepare(ctx, req.Agent, master, req.ExpiresAt, time.Duration(req.TTLSeconds)*time.Second, s.clientIP(r), req.Replaces)
	if err != nil {
		s.sessionError(w, r, err)
		return
	}
	a := anyOf(p.PubKey)
	if a == nil {
		s.sessionError(w, r, errors.New("prepared key is not secp256k1"))
		return
	}
	writeValue(w, http.StatusOK, prepareOut{
		Agent: p.Agent, Master: p.Master, Address: p.Address, PubKey: crypto.PubKeyToBech32(p.PubKey), Any: a,
		AllowPaths: p.AllowPaths, SpendLimit: p.SpendLimit, ExpiresAt: p.ExpiresAt,
	})
}

type commitReq struct {
	Agent   string `json:"agent"`
	Address string `json:"address"`
}

func (s *Server) apiCommit(w http.ResponseWriter, r *http.Request) {
	var req commitReq
	if err := decodeStrict(r, &req); err != nil {
		badRequest(w, "bad JSON")
		return
	}
	if !validAgentName(req.Agent) {
		badRequest(w, "agent must be a bridge agent name")
		return
	}
	if !validAddress(req.Address) {
		badRequest(w, "address must be a g1 address")
		return
	}
	addr, _ := crypto.AddressFromBech32(req.Address)
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()
	info, err := s.cfg.BridgeAgents.Commit(ctx, req.Agent, addr)
	if err != nil {
		s.sessionError(w, r, err)
		return
	}
	writeValue(w, http.StatusOK, info)
}

type sessionErr struct {
	Error     string `json:"error"`
	Code      string `json:"code"`
	Master    string `json:"master,omitempty"`
	ExpiresAt int64  `json:"expiresAt,omitempty"`
}

// sessionError answers a refused prepare or commit; anything else is a
// chain error, logged and not echoed.
func (s *Server) sessionError(w http.ResponseWriter, r *http.Request, err error) {
	var be *session.BoundError
	var le *session.LimitError
	switch {
	case errors.Is(err, session.ErrUnknownAgent):
		writeValue(w, http.StatusNotFound, sessionErr{Error: "not a bridge agent", Code: "unknown_agent"})
	case errors.As(err, &be):
		writeValue(w, http.StatusConflict, sessionErr{Error: be.Error(), Code: "bound", Master: be.Master, ExpiresAt: be.ExpiresAt})
	case errors.As(err, &le):
		writeValue(w, http.StatusConflict, sessionErr{
			Error: le.Master.String() + " has 16 session keys, the chain's maximum (expired ones count until revoked): revoke one first",
			Code:  "session_limit",
		})
	case errors.Is(err, session.ErrNotAllowed):
		writeValue(w, http.StatusForbidden, sessionErr{Error: err.Error(), Code: "not_allowed"})
	case errors.Is(err, session.ErrBusy):
		w.Header().Set("Retry-After", "60")
		writeValue(w, http.StatusTooManyRequests, sessionErr{Error: err.Error(), Code: "busy"})
	case errors.Is(err, session.ErrNotOnChain):
		writeValue(w, http.StatusConflict, sessionErr{Error: "the session is not on chain yet", Code: "not_on_chain"})
	case errors.Is(err, session.ErrNoPending):
		writeValue(w, http.StatusNotFound, sessionErr{Error: "no prepared key for this address", Code: "no_pending"})
	case errors.Is(err, session.ErrInvalid):
		writeValue(w, http.StatusBadRequest, sessionErr{Error: err.Error(), Code: "invalid"})
	default:
		s.chainError(w, r, err)
	}
}
