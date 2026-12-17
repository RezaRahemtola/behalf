package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"behalf/bridge/internal/demoagent"
)

// The agents directory (/api/agents) and the demo agent (/api/demo).

// Demo is the bridge-run demo agent (demoagent.Agent).
type Demo interface {
	Info(owner string) demoagent.Info
	Hire(ctx context.Context, grant, prompt string) (*demoagent.Hired, error)
	Pay(ctx context.Context, grant, payee string, amount int64, paymentID string) (*demoagent.Paid, error)
}

// demoRate is the per-IP bucket of demo actions, on top of the API's; each
// sends txs signed by the demo agent's key.
var demoRate = RateLimit{PerSecond: 0.2, Burst: 6}

type skillOut struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	Examples    []string `json:"examples,omitempty"`
}

type agentOut struct {
	Name        string     `json:"name"`
	Realm       string     `json:"realm"`
	Paid        bool       `json:"paid"`
	Title       string     `json:"title"` // the card's name
	Description string     `json:"description"`
	Version     string     `json:"version"`
	Skills      []skillOut `json:"skills"`
	// Price is the paid agent's price per task in ugnot; null when unknown.
	Price        *int64 `json:"price"`
	Card         string `json:"card"` // card URL path on this bridge
	PayURL       string `json:"payUrl,omitempty"`
	MPPURL       string `json:"mppUrl,omitempty"`
	Registration string `json:"registration,omitempty"` // ERC-8004 registration file path
	Gnoweb       string `json:"gnoweb"`                 // the realm on gnoweb
	Profile      string `json:"profile,omitempty"`      // its r/agents profile on gnoweb
	// Stats is r/agents Stats for the realm; null without a record.
	Stats json.RawMessage `json:"stats"`
	// Tasks counts the A2A tasks it handled over the app lookback; null
	// when the task events are unavailable.
	Tasks *taskCounts `json:"tasks"`
}

// cardView is the part of an A2A card the directory shows.
type cardView struct {
	Name        string     `json:"name"`
	Description string     `json:"description"`
	Version     string     `json:"version"`
	Skills      []skillOut `json:"skills"`
}

const maxDirectoryAgents = 32

func (s *Server) apiAgents(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()
	bz, err := s.cachedList(ctx, "agents", func() (any, error) { return s.agents(ctx) })
	if err != nil {
		s.chainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, bz)
}

func (s *Server) agents(ctx context.Context) (any, error) {
	var err error
	out := []agentOut{}
	realms := make([]string, 0, len(s.cfg.Agents))
	for i, a := range s.cfg.Agents {
		if i < maxDirectoryAgents {
			realms = append(realms, a.Realm)
		}
	}
	tasks := s.taskCounts(ctx, realms)
	for i, a := range s.cfg.Agents {
		if i == maxDirectoryAgents {
			break
		}
		o := agentOut{
			Name: a.Name, Realm: a.Realm, Paid: a.Paid, Skills: []skillOut{},
			Card: "/agents/" + a.Name + "/.well-known/agent-card.json", PayURL: a.PayURL, MPPURL: a.MPPURL,
			Gnoweb: s.gnoweb + strings.TrimPrefix(a.Realm, "gno.land"),
		}
		if a.Registration {
			o.Registration = "/agents/" + a.Name + "/registration.json"
		}
		if s.cfg.Cards != nil {
			if c := s.cfg.Cards(a.Name); c != nil {
				var v cardView
				if bz, err := json.Marshal(c); err == nil && json.Unmarshal(bz, &v) == nil {
					o.Title, o.Description, o.Version = v.Name, v.Description, v.Version
					for _, sk := range v.Skills {
						if sk.Tags == nil {
							sk.Tags = []string{}
						}
						o.Skills = append(o.Skills, sk)
					}
				}
			}
		}
		if a.Paid {
			// The realm's unexported price var; qeval reads package scope.
			if p, err := s.chain.QEval(ctx, a.Realm, "price"); err == nil {
				if n, err := strconv.ParseInt(strings.TrimSpace(p), 10, 64); err == nil && n >= 0 {
					o.Price = &n
				}
			} else if ctx.Err() != nil {
				return nil, ctx.Err()
			}
		}
		if ar := s.cfg.AgentsRealm; ar != "" {
			o.Profile = s.gnoweb + strings.TrimPrefix(ar, "gno.land") + ":" + a.Realm
			st, err := s.stats(ctx, a.Realm)
			if err != nil {
				return nil, err
			}
			o.Stats = st
		}
		if c, ok := tasks[a.Realm]; ok {
			o.Tasks = &c
		}
		out = append(out, o)
	}
	payers := []payerOut{}
	if s.cfg.BridgeAgents != nil {
		for i, a := range s.cfg.BridgeAgents.Agents("") {
			if i == maxDirectoryAgents {
				break
			}
			p := payerOut{Name: a.Name, Label: a.Label, Address: a.Address, Master: a.Master}
			if a.Address != "" && s.cfg.AgentsRealm != "" {
				p.Profile = s.gnoweb + strings.TrimPrefix(s.cfg.AgentsRealm, "gno.land") + ":" + a.Address
				if p.Stats, err = s.stats(ctx, a.Address); err != nil {
					return nil, err
				}
			} else if len(a.Keys) > 0 && s.cfg.AgentsRealm != "" {
				if p.Stats, err = s.keysStats(ctx, a.Keys); err != nil {
					return nil, err
				}
			}
			payers = append(payers, p)
		}
	}
	return map[string]any{"agents": out, "bridgeAgents": payers}, nil
}

// payerOut is a bridge-run agent and the track record of its current key.
type payerOut struct {
	Name    string          `json:"name"`
	Label   string          `json:"label"`
	Address string          `json:"address,omitempty"`
	Master  string          `json:"master,omitempty"`
	Profile string          `json:"profile,omitempty"`
	Stats   json.RawMessage `json:"stats"`
}

// stats is r/agents Stats for id; nil without a record or when the read
// fails (logged), an error only when ctx ended.
func (s *Server) stats(ctx context.Context, id string) (json.RawMessage, error) {
	raw, err := s.chain.QEvalCall(ctx, s.cfg.AgentsRealm, "Stats", id)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		s.cfg.Logger.Warn("agents directory: Stats", "id", id, "err", err)
		return nil, nil
	}
	if raw == "{}" || !json.Valid([]byte(raw)) {
		return nil, nil
	}
	return json.RawMessage(raw), nil
}

// maxStatsKeys caps the keys whose stats one per-owner agent sums.
const maxStatsKeys = 32

// keysStats sums the r/agents Stats of a per-owner agent's keys: every
// number field, and deniedByReason per reason. distinctCounterparties is
// the sum over keys, an upper bound. Nil when no key has a record.
func (s *Server) keysStats(ctx context.Context, keys []string) (json.RawMessage, error) {
	sum := map[string]any{}
	reasons := map[string]float64{}
	found := false
	for i, k := range keys {
		if i == maxStatsKeys {
			break
		}
		raw, err := s.stats(ctx, k)
		if err != nil {
			return nil, err
		}
		var m map[string]any
		if raw == nil || json.Unmarshal(raw, &m) != nil {
			continue
		}
		found = true
		for f, v := range m {
			switch v := v.(type) {
			case float64:
				n, _ := sum[f].(float64)
				sum[f] = n + v
			case map[string]any:
				if f == "deniedByReason" {
					for r, c := range v {
						if c, ok := c.(float64); ok {
							reasons[r] += c
						}
					}
				}
			case bool:
				if f == "registered" {
					b, _ := sum[f].(bool)
					sum[f] = b || v
				}
			}
		}
	}
	if !found {
		return nil, nil
	}
	sum["deniedByReason"] = reasons
	sum["keys"] = min(len(keys), maxStatsKeys)
	return json.Marshal(sum)
}

func (s *Server) registerDemo(mux *http.ServeMux) {
	if s.cfg.Demo == nil {
		return
	}
	mux.Handle("GET /api/demo", s.reads(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		owner, ok := ownerParam(r)
		if !ok {
			badRequest(w, "owner must be a g1 address")
			return
		}
		writeValue(w, http.StatusOK, s.cfg.Demo.Info(owner))
	})))
	mux.Handle("POST /api/demo/hire", s.limited(s.sameOrigin(s.limitedBy(s.demoLimiter, http.HandlerFunc(s.apiDemoHire)))))
	mux.Handle("POST /api/demo/pay", s.limited(s.sameOrigin(s.limitedBy(s.demoLimiter, http.HandlerFunc(s.apiDemoPay)))))
}

type hireReq struct {
	Grant  string `json:"grant"`
	Prompt string `json:"prompt"`
}

type payReq struct {
	Grant     string `json:"grant"`
	Payee     string `json:"payee"`
	Amount    string `json:"amount"` // ugnot
	PaymentID string `json:"paymentId,omitempty"`
}

func (s *Server) apiDemoHire(w http.ResponseWriter, r *http.Request) {
	var req hireReq
	if err := decodeStrict(r, &req); err != nil {
		badRequest(w, "bad JSON")
		return
	}
	h, err := s.cfg.Demo.Hire(r.Context(), req.Grant, req.Prompt)
	s.demoAnswer(w, h, err)
}

func (s *Server) apiDemoPay(w http.ResponseWriter, r *http.Request) {
	var req payReq
	if err := decodeStrict(r, &req); err != nil {
		badRequest(w, "bad JSON")
		return
	}
	amount, err := strconv.ParseInt(req.Amount, 10, 64)
	if err != nil || strconv.FormatInt(amount, 10) != req.Amount {
		badRequest(w, "amount must be ugnot digits")
		return
	}
	p, err := s.cfg.Demo.Pay(r.Context(), req.Grant, req.Payee, amount, req.PaymentID)
	s.demoAnswer(w, p, err)
}

var demoFailure = map[string]string{
	"chain":     "a chain call failed: try again",
	"inference": "the inference service could not serve the paid task; its hold is voided or reclaimable after its deadline",
}

// demoAnswer writes v, or the refusal; a hire that failed after its hold
// carries the hire with the error.
func (s *Server) demoAnswer(w http.ResponseWriter, v any, err error) {
	if err == nil {
		writeValue(w, http.StatusOK, v)
		return
	}
	var e *demoagent.Error
	if !errors.As(err, &e) {
		s.cfg.Logger.Warn("demo agent", "err", err)
		writeValue(w, http.StatusBadGateway, map[string]string{"error": "the demo agent failed", "code": "internal"})
		return
	}
	msg := e.Msg
	if e.Status >= 500 {
		// Chain and service errors stay in the log: they carry node internals.
		s.cfg.Logger.Warn("demo agent", "code", e.Code, "err", e.Msg)
		msg = demoFailure[e.Code]
		if msg == "" {
			msg = "the demo agent failed"
		}
	}
	body := map[string]any{"error": msg, "code": e.Code}
	if h, ok := v.(*demoagent.Hired); ok && h != nil {
		body["hire"] = h
	}
	writeValue(w, e.Status, body)
}

// ownerParam is the optional ?owner= a reply is shaped for; ok is false
// when it is not a g1 address.
func ownerParam(r *http.Request) (string, bool) {
	o := r.URL.Query().Get("owner")
	return o, o == "" || validAddress(o)
}
