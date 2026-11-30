package agents

import (
	"chain"
	"strconv"
	"strings"

	"gno.land/p/nt/avl/v0"
)

const BehalfPath = "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/behalf/v0"

// reasons is sorted; denied-by-reason counters are indexed by position.
var reasons = []string{
	"already_settled", "amount_out_of_range", "budget_exceeded", "exceeds_parent",
	"expired", "needs_approval", "outside_execution_date", "payee_not_allowed",
	"recurrence_exceeded", "revoked", "unauthorized",
}

type service struct{ name, endpoint string }

type agent struct {
	id, name, card, repo, services string
	registered                     bool
	resets                         int
	actions, captured, voided      int
	reclaimed, approved, rejected  int
	delegated, denied              int
	volume                         int64
	byReason                       [11]int
	peers                          *avl.Tree
}

var agents avl.Tree // id -> *agent

func get(id string) *agent {
	v := agents.Get(id)
	if v == nil {
		return nil
	}
	return v.(*agent)
}

// Register creates or updates the caller's entry. Same repoAtSha keeps stats;
// a different one resets them.
func Register(cur realm, name, cardURI, repoAtSha, services string) string {
	prev := cur.Previous()
	id := prev.PkgPath()
	if prev.IsUser() {
		id = prev.Address().String()
	}
	checkText(name, 1, 64, "name")
	checkRepo(repoAtSha)
	if cardURI != "" {
		checkURI(cardURI, "cardURI")
	}
	parseServices(services)
	a := get(id)
	if a == nil {
		a = &agent{id: id}
		agents.Set(id, a)
	}
	if a.registered && a.repo != repoAtSha {
		*a = agent{id: id, resets: a.resets + 1}
	}
	a.name, a.card, a.repo, a.services = name, cardURI, repoAtSha, services
	a.registered = true
	chain.Emit("AgentRegistered", "id", id, "repoAtSha", repoAtSha)
	return id
}

const maxServices = 8

func hasControl(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func checkText(s string, min, max int, field string) {
	if len(s) < min || len(s) > max || hasControl(s) {
		panic("agents: invalid " + field)
	}
}

func inSet(s, extra string, upper bool) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || (upper && c >= 'A' && c <= 'Z') || strings.IndexByte(extra, c) >= 0 {
			continue
		}
		return false
	}
	return true
}

func checkRepo(s string) {
	if len(s) < 1 || len(s) > 128 || !inSet(s, "._:/@-", true) {
		panic("agents: invalid repoAtSha")
	}
}

func checkURI(s, field string) {
	if len(s) < 1 || len(s) > 256 || strings.ContainsAny(s, " \x7f") || hasControl(s) ||
		!(strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "gno.land/")) {
		panic("agents: invalid " + field)
	}
}

// parseServices panics on malformed input; empty string means no services.
func parseServices(s string) []service {
	if s == "" {
		return nil
	}
	var out []service
	seen := map[string]bool{}
	for _, p := range strings.Split(s, ",") {
		i := strings.Index(p, "=")
		if i <= 0 || i == len(p)-1 {
			panic("agents: invalid services")
		}
		n, e := p[:i], p[i+1:]
		if len(n) > 32 || !inSet(n, "_-", false) {
			panic("agents: invalid service name")
		}
		checkURI(e, "service endpoint")
		if seen[n] {
			panic("agents: duplicate service: " + n)
		}
		seen[n] = true
		out = append(out, service{n, e})
		if len(out) > maxServices {
			panic("agents: invalid services")
		}
	}
	return out
}

func reasonIndex(r string) int {
	for i, x := range reasons {
		if x == r {
			return i
		}
	}
	return -1
}

// Record is callable only by the behalf realm.
func Record(cur realm, agentID, event, counterparty string, amount int64) {
	prev := cur.Previous()
	if prev.IsUser() || prev.PkgPath() != BehalfPath {
		panic("agents: unauthorized")
	}
	ri := -1
	if strings.HasPrefix(event, "denied:") {
		ri = reasonIndex(event[len("denied:"):])
		if ri < 0 {
			panic("agents: unknown denial reason: " + event)
		}
		event = "deny"
	}
	switch event {
	case "captured", "voided", "reclaimed", "deny", "approved", "rejected", "delegated":
	default:
		panic("agents: unknown event: " + event)
	}
	a := get(agentID)
	if a == nil {
		a = &agent{id: agentID}
		agents.Set(agentID, a)
	}
	a.actions++
	switch event {
	case "captured":
		a.captured++
		a.volume += amount
	case "voided":
		a.voided++
	case "reclaimed":
		a.reclaimed++
	case "approved":
		a.approved++
	case "rejected":
		a.rejected++
	case "delegated":
		a.delegated++
	case "deny":
		a.denied++
		a.byReason[ri]++
	}
	if counterparty != "" {
		if a.peers == nil {
			a.peers = avl.NewTree()
		}
		a.peers.Set(counterparty, true)
	}
}

func Stats(agentID string) string {
	a := get(agentID)
	if a == nil {
		return "{}"
	}
	var b strings.Builder
	b.WriteString(`{"id":` + quote(a.id) + `,"name":` + quote(a.name))
	b.WriteString(`,"registered":` + strconv.FormatBool(a.registered))
	b.WriteString(`,"repoAtSha":` + quote(a.repo))
	for _, f := range []struct {
		k string
		v int64
	}{
		{"resets", int64(a.resets)}, {"actions", int64(a.actions)}, {"volume", a.volume},
		{"captured", int64(a.captured)}, {"voided", int64(a.voided)},
		{"reclaimed", int64(a.reclaimed)}, {"approved", int64(a.approved)},
		{"rejected", int64(a.rejected)}, {"delegated", int64(a.delegated)},
		{"denied", int64(a.denied)},
	} {
		b.WriteString(`,"` + f.k + `":` + strconv.FormatInt(f.v, 10))
	}
	b.WriteString(`,"deniedByReason":{`)
	first := true
	for i, r := range reasons {
		if a.byReason[i] == 0 {
			continue
		}
		if !first {
			b.WriteByte(',')
		}
		first = false
		b.WriteString(quote(r) + ":" + strconv.Itoa(a.byReason[i]))
	}
	n := 0
	if a.peers != nil {
		n = a.peers.Size()
	}
	b.WriteString(`},"distinctCounterparties":` + strconv.Itoa(n) + "}")
	return b.String()
}
