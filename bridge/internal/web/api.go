package web

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gnolang/gno/tm2/pkg/crypto"
	"github.com/gnolang/gno/tm2/pkg/crypto/secp256k1"

	"behalf/bridge/internal/chain"
	"behalf/bridge/internal/events"
	"behalf/bridge/internal/reclaim"
)

// The app's read API: typed GETs over r/behalf reads and the escrow's event
// history. Every path segment is validated before it reaches a query, ids go
// into qeval only as canonical uint64s or quoted strings, and responses never
// carry key material beyond public keys.

const (
	apiTimeout = 15 * time.Second
	// listTTL bounds how stale a list (grants of an owner, holds of a root)
	// may be; single-object reads are never cached, so a read after a tx
	// always sees the chain.
	listTTL        = 3 * time.Second
	maxGrantDepth  = 4
	maxTreeNodes   = 100
	maxHoldsListed = 50
	maxListCache   = 1024
	// listSlots caps concurrent list builds (each runs up to maxTreeNodes or
	// maxHoldsListed queries).
	listSlots = 4
)

type apiState struct {
	slots chan struct{}

	grantsIdx *index // GrantOpened: owner -> root ids
	holdsIdx  *index // hold events: root -> hold key -> latest event
	tasksIdx  *index // approval events: approver -> undecided task -> request

	mu    sync.Mutex
	cache map[string]cached
}

type cached struct {
	body []byte
	at   time.Time
}

func newAPIState() *apiState {
	return &apiState{
		slots:     make(chan struct{}, listSlots),
		grantsIdx: &index{types: []string{"GrantOpened"}, roots: map[string][]rootRec{}},
		holdsIdx:  &index{types: reclaim.HoldEvents, holds: map[string]map[string]*holdRec{}},
		tasksIdx:  &index{types: approvalEvents, tasks: map[string]map[string]*taskRec{}, taskOf: map[string]string{}},
		cache:     map[string]cached{},
	}
}

// index follows a set of escrow events incrementally over the app lookback,
// shared by all requests.
type index struct {
	types []string

	mu      sync.Mutex
	scanned int64
	at      time.Time
	roots   map[string][]rootRec           // owner -> root grants, oldest first
	holds   map[string]map[string]*holdRec // root -> hold key -> latest event
	tasks   map[string]map[string]*taskRec // approver -> task -> request
	taskOf  map[string]string              // task -> approver
}

type rootRec struct {
	id     string
	height int64
}

type holdRec struct {
	Key       string `json:"key"`
	Grant     string `json:"grant"`
	Payee     string `json:"payee"`
	Amount    string `json:"amount"`
	PaymentID string `json:"paymentId"`
	LastEvent string `json:"lastEvent"`
	Height    int64  `json:"height"`
	txIndex   int
	evIndex   int
}

func (r *holdRec) before(e events.Event) bool {
	if r.Height != e.Height {
		return r.Height < e.Height
	}
	if r.txIndex != e.TxIndex {
		return r.txIndex < e.TxIndex
	}
	return r.evIndex < e.Index
}

// refresh scans new blocks at most every listTTL, up to the last height the
// feed has indexed in full; ix.mu must be held.
func (ix *index) refresh(ctx context.Context, s *Server) error {
	now := s.cfg.Now()
	if !ix.at.IsZero() && now.Sub(ix.at) < listTTL {
		return nil
	}
	head, err := s.chain.Height(ctx)
	if err != nil {
		return err
	}
	indexed, err := s.feed.IndexedHeight(ctx)
	if err != nil {
		return err
	}
	floor := max(1, head-s.cfg.App.Lookback+1)
	to := min(head, indexed)
	from := max(floor, ix.scanned+1)
	if from <= to {
		evs, err := s.feed.History(ctx, s.cfg.Escrow, ix.types, from, to)
		if err != nil {
			return err
		}
		for _, e := range evs {
			ix.apply(e)
		}
		ix.scanned = to
	}
	ix.prune(floor)
	ix.at = now
	return nil
}

func (ix *index) apply(e events.Event) {
	if ix.tasks != nil {
		ix.applyTask(e)
		return
	}
	if ix.roots != nil {
		owner, id := e.Attrs["owner"], e.Attrs["id"]
		if e.Type == "GrantOpened" && validGrant(id) && !slices.ContainsFunc(ix.roots[owner], func(r rootRec) bool { return r.id == id }) {
			ix.roots[owner] = append(ix.roots[owner], rootRec{id, e.Height})
		}
		return
	}
	key := e.Attrs["hold"]
	root, pid, ok := strings.Cut(key, "/")
	if !ok || !validGrant(root) || !validToken(pid) {
		return
	}
	m := ix.holds[root]
	if m == nil {
		m = map[string]*holdRec{}
		ix.holds[root] = m
	}
	r := m[key]
	if r == nil {
		r = &holdRec{Key: key}
		m[key] = r
	} else if !r.before(e) {
		return
	}
	r.Grant, r.Payee, r.Amount, r.PaymentID = e.Attrs["grant"], e.Attrs["payee"], e.Attrs["amount"], e.Attrs["paymentId"]
	r.LastEvent, r.Height, r.txIndex, r.evIndex = e.Type, e.Height, e.TxIndex, e.Index
}

// prune drops roots opened and closed holds last touched before the lookback
// window.
func (ix *index) prune(floor int64) {
	for owner, rs := range ix.roots {
		rs = slices.DeleteFunc(rs, func(r rootRec) bool { return r.height < floor })
		if len(rs) == 0 {
			delete(ix.roots, owner)
		} else {
			ix.roots[owner] = rs
		}
	}
	for root, m := range ix.holds {
		for k, r := range m {
			if r.LastEvent != "HoldAuthorized" && r.Height < floor {
				delete(m, k)
			}
		}
		if len(m) == 0 {
			delete(ix.holds, root)
		}
	}
	for appr, m := range ix.tasks {
		for task, r := range m {
			if r.Height < floor {
				ix.dropTask(appr, task)
			}
		}
	}
}

func (s *Server) registerAPI(mux *http.ServeMux) {
	if s.feed != nil {
		mux.Handle("GET /api/grants", s.limited(http.HandlerFunc(s.apiGrants)))
		mux.Handle("GET /api/holds", s.limited(http.HandlerFunc(s.apiHolds)))
		mux.Handle("GET /api/approvals", s.limited(http.HandlerFunc(s.apiApprovals)))
		mux.Handle("GET /api/events", s.limited(http.HandlerFunc(s.apiEvents)))
	}
	mux.Handle("GET /api/grants/{id}", s.limited(http.HandlerFunc(s.apiGrant)))
	mux.Handle("GET /api/holds/{root}/{pid}", s.limited(http.HandlerFunc(s.apiHold)))
	mux.Handle("GET /api/holds/{root}/{pid}/receipt", s.limited(http.HandlerFunc(s.apiReceipt)))
	mux.Handle("GET /api/tasks/{task}", s.limited(http.HandlerFunc(s.apiTask)))
	mux.Handle("GET /api/sessions", s.limited(http.HandlerFunc(s.apiSessions)))
	mux.Handle("GET /api/txs", s.limited(http.HandlerFunc(s.apiTx)))
}

func writeJSON(w http.ResponseWriter, status int, body []byte) {
	h := w.Header()
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	w.Write(body)
}

func writeValue(w http.ResponseWriter, status int, v any) {
	bz, err := json.Marshal(v)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, []byte(`{"error":"internal error"}`))
		return
	}
	writeJSON(w, status, bz)
}

func badRequest(w http.ResponseWriter, msg string) {
	writeValue(w, http.StatusBadRequest, map[string]string{"error": msg})
}

func gone(w http.ResponseWriter) {
	writeJSON(w, http.StatusNotFound, []byte(`{"gone":true}`))
}

// chainError answers a failed chain read without echoing node internals.
func (s *Server) chainError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, errBusy) {
		writeValue(w, http.StatusServiceUnavailable, map[string]string{"error": "busy, retry shortly"})
		return
	}
	s.cfg.Logger.Warn("api read", "path", r.URL.Path, "err", err)
	writeValue(w, http.StatusBadGateway, map[string]string{"error": "chain unavailable"})
}

var errBusy = errors.New("busy")

// validAddress accepts only the canonical lowercase bech32 form, so it can
// key caches.
func validAddress(s string) bool {
	a, err := crypto.AddressFromBech32(s)
	return err == nil && a.String() == s
}

// validToken mirrors r/behalf's payment id charset and length.
func validToken(s string) bool {
	if len(s) == 0 || len(s) > 64 {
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

func emptyJSON(raw string) bool { return strings.TrimSpace(raw) == "{}" }

// cachedList serves key from the list cache or builds it in one of the
// list slots.
func (s *Server) cachedList(ctx context.Context, key string, build func() (any, error)) ([]byte, error) {
	a := s.api
	now := s.cfg.Now()
	a.mu.Lock()
	if c, ok := a.cache[key]; ok && now.Sub(c.at) < listTTL {
		a.mu.Unlock()
		return c.body, nil
	}
	a.mu.Unlock()
	select {
	case a.slots <- struct{}{}:
	case <-ctx.Done():
		return nil, errBusy
	}
	defer func() { <-a.slots }()
	v, err := build()
	if err != nil {
		return nil, err
	}
	bz, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.cache) >= maxListCache {
		for k, c := range a.cache {
			if now.Sub(c.at) >= listTTL || len(a.cache) >= maxListCache {
				delete(a.cache, k)
			}
		}
	}
	a.cache[key] = cached{body: bz, at: now}
	return bz, nil
}

// grantHead is the part of GetGrant the API walks.
type grantHead struct {
	Owner    string   `json:"owner"`
	Parent   uint64   `json:"parent"`
	Root     uint64   `json:"root"`
	Children []uint64 `json:"children"`
	Deposit  int64    `json:"deposit"`
	Paid     int64    `json:"paid"`
	Held     int64    `json:"held"`
}

// getGrant returns GetGrant's JSON for a canonical id; "" when unknown.
func (s *Server) getGrant(ctx context.Context, id string) (string, *grantHead, error) {
	raw, err := s.chain.QEval(ctx, s.cfg.Escrow, "GetGrant("+id+")")
	if err != nil {
		return "", nil, err
	}
	if emptyJSON(raw) {
		return "", nil, nil
	}
	var g grantHead
	if err := json.Unmarshal([]byte(raw), &g); err != nil {
		return "", nil, err
	}
	return raw, &g, nil
}

type grantRef struct {
	ID     string `json:"id"`
	Root   string `json:"root"`
	Parent string `json:"parent"`
	Depth  int    `json:"depth"`
}

func (s *Server) apiGrants(w http.ResponseWriter, r *http.Request) {
	owner := r.URL.Query().Get("owner")
	if !validAddress(owner) {
		badRequest(w, "owner must be a g1 address")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()
	bz, err := s.cachedList(ctx, "grants:"+owner, func() (any, error) {
		ix := s.api.grantsIdx
		ix.mu.Lock()
		err := ix.refresh(ctx, s)
		var roots []string
		for _, r := range ix.roots[owner] {
			roots = append(roots, r.id)
		}
		height := ix.scanned
		ix.mu.Unlock()
		if err != nil {
			return nil, err
		}
		out := struct {
			Owner     string     `json:"owner"`
			Height    int64      `json:"height"`
			Grants    []grantRef `json:"grants"`
			Truncated bool       `json:"truncated,omitempty"`
		}{Owner: owner, Height: height, Grants: []grantRef{}}
		slices.Reverse(roots)
		type node struct {
			id, parent string
			depth      int
		}
	walk:
		for _, root := range roots {
			queue := []node{{root, "0", 0}}
			for len(queue) > 0 {
				n := queue[0]
				queue = queue[1:]
				if len(out.Grants) >= maxTreeNodes {
					out.Truncated = true
					break walk
				}
				_, g, err := s.getGrant(ctx, n.id)
				if err != nil {
					return nil, err
				}
				if g == nil || g.Owner != owner {
					continue
				}
				out.Grants = append(out.Grants, grantRef{ID: n.id, Root: strconv.FormatUint(g.Root, 10), Parent: n.parent, Depth: n.depth})
				if n.depth < maxGrantDepth {
					for _, c := range g.Children {
						queue = append(queue, node{strconv.FormatUint(c, 10), n.id, n.depth + 1})
					}
				}
			}
		}
		return out, nil
	})
	if err != nil {
		s.chainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, bz)
}

func (s *Server) apiGrant(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validGrant(id) {
		badRequest(w, "bad grant id")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()
	raw, g, err := s.getGrant(ctx, id)
	if err != nil {
		s.chainError(w, r, err)
		return
	}
	if g == nil {
		gone(w)
		return
	}
	root := g
	if g.Parent != 0 {
		if _, root, err = s.getGrant(ctx, strconv.FormatUint(g.Root, 10)); err != nil {
			s.chainError(w, r, err)
			return
		}
		if root == nil {
			s.chainError(w, r, errors.New("root of grant "+id+" missing"))
			return
		}
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		s.chainError(w, r, err)
		return
	}
	fields["free"] = json.RawMessage(strconv.FormatInt(root.Deposit-root.Paid-root.Held, 10))
	writeValue(w, http.StatusOK, fields)
}

func (s *Server) apiHolds(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("grant")
	if !validGrant(id) {
		badRequest(w, "bad grant id")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()
	_, g, err := s.getGrant(ctx, id)
	if err != nil {
		s.chainError(w, r, err)
		return
	}
	if g == nil {
		gone(w)
		return
	}
	root := strconv.FormatUint(g.Root, 10)
	bz, err := s.cachedList(ctx, "holds:"+root, func() (any, error) {
		ix := s.api.holdsIdx
		ix.mu.Lock()
		err := ix.refresh(ctx, s)
		recs := make([]holdRec, 0, len(ix.holds[root]))
		for _, h := range ix.holds[root] {
			recs = append(recs, *h)
		}
		ix.mu.Unlock()
		if err != nil {
			return nil, err
		}
		// Open holds first, then the most recent.
		slices.SortFunc(recs, func(a, b holdRec) int {
			ao, bo := a.LastEvent == "HoldAuthorized", b.LastEvent == "HoldAuthorized"
			if ao != bo {
				if ao {
					return -1
				}
				return 1
			}
			if c := cmp.Compare(b.Height, a.Height); c != 0 {
				return c
			}
			return strings.Compare(a.Key, b.Key)
		})
		type entry struct {
			holdRec
			Hold json.RawMessage `json:"hold"`
		}
		out := struct {
			Root      string  `json:"root"`
			Holds     []entry `json:"holds"`
			Truncated bool    `json:"truncated,omitempty"`
		}{Root: root, Holds: []entry{}}
		if len(recs) > maxHoldsListed {
			recs, out.Truncated = recs[:maxHoldsListed], true
		}
		for _, rec := range recs {
			raw, err := s.chain.QEvalCall(ctx, s.cfg.Escrow, "GetHold", rec.Key)
			if err != nil {
				return nil, err
			}
			e := entry{holdRec: rec, Hold: json.RawMessage("null")}
			if !emptyJSON(raw) && json.Valid([]byte(raw)) {
				e.Hold = json.RawMessage(raw)
			}
			out.Holds = append(out.Holds, e)
		}
		return out, nil
	})
	if err != nil {
		s.chainError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, bz)
}

func (s *Server) holdKey(w http.ResponseWriter, r *http.Request) (string, bool) {
	root, pid := r.PathValue("root"), r.PathValue("pid")
	if !validGrant(root) || !validToken(pid) {
		badRequest(w, "bad hold key")
		return "", false
	}
	return root + "/" + pid, true
}

// rawJSON answers a realm read that returns JSON, "{}" or "not found" for an
// unknown object.
func (s *Server) rawJSON(w http.ResponseWriter, r *http.Request, raw string, err error) {
	switch {
	case err != nil:
		s.chainError(w, r, err)
	case emptyJSON(raw) || strings.TrimSpace(raw) == "not found":
		gone(w)
	case !json.Valid([]byte(raw)):
		s.chainError(w, r, errors.New("realm returned invalid JSON"))
	default:
		writeJSON(w, http.StatusOK, []byte(raw))
	}
}

func (s *Server) apiHold(w http.ResponseWriter, r *http.Request) {
	key, ok := s.holdKey(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()
	raw, err := s.chain.QEvalCall(ctx, s.cfg.Escrow, "GetHold", key)
	s.rawJSON(w, r, raw, err)
}

func (s *Server) apiReceipt(w http.ResponseWriter, r *http.Request) {
	key, ok := s.holdKey(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()
	raw, err := s.chain.Render(ctx, s.cfg.Escrow, "hold/"+key+"/receipt.json")
	s.rawJSON(w, r, raw, err)
}

func (s *Server) apiTask(w http.ResponseWriter, r *http.Request) {
	task := r.PathValue("task")
	if _, ok := parseTask(task); !ok {
		badRequest(w, "bad task id")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()
	raw, err := s.chain.QEvalCall(ctx, s.cfg.Escrow, "GetTaskStatus", task)
	s.rawJSON(w, r, raw, err)
}

type anyKey struct {
	TypeURL string `json:"type_url"`
	Value   string `json:"value"`
}

type sessionOut struct {
	Address       string   `json:"address"`
	PubKey        *anyKey  `json:"pubKey"`
	ExpiresAt     int64    `json:"expiresAt"`
	Expired       bool     `json:"expired"`
	SpendLimit    string   `json:"spendLimit"`
	SpendUsed     string   `json:"spendUsed"`
	AllowPaths    []string `json:"allowPaths"`
	BridgeManaged bool     `json:"bridgeManaged"`
}

func (s *Server) apiSessions(w http.ResponseWriter, r *http.Request) {
	account := r.URL.Query().Get("account")
	if !validAddress(account) {
		badRequest(w, "account must be a g1 address")
		return
	}
	master, _ := crypto.AddressFromBech32(account)
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()
	ss, err := s.chain.Sessions(ctx, master)
	if err != nil {
		s.chainError(w, r, err)
		return
	}
	now := s.cfg.Now()
	out := make([]sessionOut, 0, len(ss))
	for _, x := range ss {
		o := sessionOut{
			Address: x.Address.String(), ExpiresAt: x.ExpiresAt, Expired: x.Expired(now),
			SpendLimit: x.SpendLimit.String(), SpendUsed: x.SpendUsed.String(), AllowPaths: x.AllowPaths,
		}
		if o.AllowPaths == nil {
			o.AllowPaths = []string{}
		}
		if pk, ok := x.PubKey.(secp256k1.PubKeySecp256k1); ok {
			o.PubKey = &anyKey{TypeURL: "/tm.PubKeySecp256k1", Value: base64.StdEncoding.EncodeToString(append([]byte{0x0a, 0x21}, pk[:]...))}
		}
		if s.cfg.Managed != nil {
			o.BridgeManaged = s.cfg.Managed(o.Address)
		}
		out = append(out, o)
	}
	writeValue(w, http.StatusOK, struct {
		Account  string       `json:"account"`
		Sessions []sessionOut `json:"sessions"`
	}{account, out})
}

// txHash accepts a tx hash as base64 (the indexer's form) or hex and returns
// the base64 form TxResult takes.
func txHash(s string) (string, bool) {
	if bz, err := hex.DecodeString(s); err == nil && len(bz) == 32 {
		return base64.StdEncoding.EncodeToString(bz), true
	}
	if bz, err := base64.StdEncoding.DecodeString(s); err == nil && len(bz) == 32 {
		return s, true
	}
	return "", false
}

// apiTx reports a committed tx's outcome as the node recorded it: value is
// the first return value of its first message, so the app reads a refusal
// string even when the wallet does not expose the result.
func (s *Server) apiTx(w http.ResponseWriter, r *http.Request) {
	hash, ok := txHash(r.URL.Query().Get("hash"))
	if !ok {
		badRequest(w, "hash must be a 32-byte base64 or hex tx hash")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), apiTimeout)
	defer cancel()
	st, err := s.chain.TxResult(ctx, hash)
	if err != nil {
		s.chainError(w, r, err)
		return
	}
	if st == nil {
		gone(w)
		return
	}
	out := struct {
		Hash   string  `json:"hash"`
		Height int64   `json:"height"`
		Failed bool    `json:"failed"`
		Value  *string `json:"value,omitempty"`
	}{Hash: hash, Height: st.Height, Failed: st.Err != nil}
	if st.Err == nil {
		if v, err := chain.First(string(st.Data)); err == nil {
			out.Value = &v
		}
	}
	writeValue(w, http.StatusOK, out)
}
