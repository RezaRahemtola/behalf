package agents

import (
	"strconv"
	"strings"
	"testing"

	"gno.land/p/nt/testutils/v0"
	"gno.land/p/nt/uassert/v0"
)

const myPath = "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/bot/v0"

func TestRegisterUserAndRealm(cur realm, t *testing.T) {
	alice := testutils.TestAddress("alice")
	testing.SetRealm(testing.NewUserRealm(alice))
	id := Register(cross(cur), "Alice", "https://c", "repo@sha1", "a2a=https://x/a,mcp=https://x/m")
	uassert.Equal(t, alice.String(), id)

	testing.SetRealm(testing.NewCodeRealm(myPath))
	id = Register(cross(cur), "Bot", "https://c", "repo@sha1", "a2a=https://b/a?x=1")
	uassert.Equal(t, myPath, id)
	uassert.True(t, strings.Contains(Stats(myPath), `"registered":true`))
	uassert.True(t, strings.Contains(Render(""), "Bot"))
}

func TestResetOnNewSha(cur realm, t *testing.T) {
	p := "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/reset/v0"
	testing.SetRealm(testing.NewCodeRealm(p))
	Register(cross(cur), "R", "https://c", "s1", "")
	testing.SetRealm(testing.NewCodeRealm(BehalfPath))
	Record(cross(cur), p, "captured", "g1x", 50)
	testing.SetRealm(testing.NewCodeRealm(p))
	Register(cross(cur), "R2", "https://c", "s1", "")
	uassert.True(t, strings.Contains(Stats(p), `"volume":50`))
	Register(cross(cur), "R2", "https://c", "s2", "")
	s := Stats(p)
	uassert.True(t, strings.Contains(s, `"volume":0`))
	uassert.True(t, strings.Contains(s, `"resets":1`))
	uassert.True(t, strings.Contains(s, `"distinctCounterparties":0`))
}

func TestBadServices(cur realm, t *testing.T) {
	testing.SetRealm(testing.NewCodeRealm(myPath))
	for _, bad := range []string{"a", "a=", "=b", "a=b,", "a=b,a=c", "a= b", "a=b, c=d"} {
		uassert.AbortsContains(t, cur, "agents: ", func() { Register(cross(cur), "n", "https://c", "s", bad) })
	}
}

func TestInvalidInputs(cur realm, t *testing.T) {
	testing.SetRealm(testing.NewCodeRealm(myPath))
	long := strings.Repeat("a", 300)
	cases := []struct{ name, card, repo, svc, msg string }{
		{"", "", "r", "", "agents: invalid name"},
		{"n\nx", "", "r", "", "agents: invalid name"},
		{strings.Repeat("n", 65), "", "r", "", "agents: invalid name"},
		{"n", "", "", "", "agents: invalid repoAtSha"},
		{"n", "", "r`x", "", "agents: invalid repoAtSha"},
		{"n", "", "r x", "", "agents: invalid repoAtSha"},
		{"n", "", "r\n#h", "", "agents: invalid repoAtSha"},
		{"n", "javascript:alert(1)", "r", "", "agents: invalid cardURI"},
		{"n", "https://a b", "r", "", "agents: invalid cardURI"},
		{"n", "https://" + long, "r", "", "agents: invalid cardURI"},
		{"n", "", "r", "A=https://x", "agents: invalid service name"},
		{"n", "", "r", "a=ftp://x", "agents: invalid service endpoint"},
		{"n", "", "r", "a=https://x\ny", "agents: invalid service endpoint"},
		{"n", "", "r", "a=https://x,", "agents: invalid services"},
		{"n", "", "r", "a=https://x,a=https://y", "agents: duplicate service: a"},
		{"n", "", "r", "a1=gno.land/r/x,a2=gno.land/r/x,a3=gno.land/r/x,a4=gno.land/r/x,a5=gno.land/r/x,a6=gno.land/r/x,a7=gno.land/r/x,a8=gno.land/r/x,a9=gno.land/r/x", "agents: invalid services"},
	}
	for _, c := range cases {
		uassert.AbortsWithMessage(t, cur, c.msg, func() { Register(cross(cur), c.name, c.card, c.repo, c.svc) })
	}
	Register(cross(cur), "Fine Name", "gno.land/r/x", "a/b@c.d:e_f-1", "a-1=gno.land/r/x")
}

func TestCellEscape(cur realm, t *testing.T) {
	uassert.Equal(t, "\\[a\\]\\(b\\)\\<c\\>\\`d\\|e f", cell("[a](b)<c>`d|e\nf"))
}

func TestPagination(cur realm, t *testing.T) {
	testing.SetRealm(testing.NewCodeRealm(BehalfPath))
	for i := 0; i < 45; i++ {
		Record(cross(cur), "gno.land/r/pg/a"+strconv.Itoa(1000+i), "voided", "", 0)
	}
	total := nAgents
	rows := func(s string) int { return strings.Count(s, "\n| ") - 1 }
	p1, p2, p3 := Render(""), Render("?page=2"), Render("?page=3")
	uassert.Equal(t, 20, rows(p1))
	uassert.True(t, strings.Contains(p1, "[next page](?page=2)"))
	uassert.Equal(t, 20, rows(p2))
	uassert.True(t, strings.Contains(p2, "(?page=3)"))
	want := total - 40
	if want > 20 {
		want = 20
	}
	uassert.Equal(t, want, rows(p3))
	uassert.Equal(t, rows(Render("?page=1")), 20)
	uassert.Equal(t, 0, rows(Render("?page=99")))
}

func TestRecordUnauthorized(cur realm, t *testing.T) {
	testing.SetRealm(testing.NewUserRealm(testutils.TestAddress("mallory")))
	uassert.AbortsWithMessage(t, cur, "agents: unauthorized", func() { Record(cross(cur), "x", "voided", "", 0) })
	testing.SetRealm(testing.NewCodeRealm("gno.land/r/other/v0"))
	uassert.AbortsWithMessage(t, cur, "agents: unauthorized", func() { Record(cross(cur), "x", "voided", "", 0) })
}

func TestRecordEvents(cur realm, t *testing.T) {
	testing.SetRealm(testing.NewCodeRealm(BehalfPath))
	id := "gno.land/r/ghost/v0"
	Record(cross(cur), id, "captured", "g1a", 100)
	Record(cross(cur), id, "captured", "g1a", 25)
	Record(cross(cur), id, "captured", "g1b", 5)
	Record(cross(cur), id, "voided", "", 0)
	Record(cross(cur), id, "reclaimed", "", 0)
	Record(cross(cur), id, "denied:budget_exceeded", "g1c", 0)
	Record(cross(cur), id, "denied:budget_exceeded", "", 0)
	Record(cross(cur), id, "denied:revoked", "", 0)
	Record(cross(cur), id, "approved", "", 0)
	Record(cross(cur), id, "rejected", "", 0)
	Record(cross(cur), id, "delegated", "", 0)
	want := `{"id":"gno.land/r/ghost/v0","name":"","registered":false,"repoAtSha":"","resets":0,"actions":11,"volume":130,"captured":3,"voided":1,"reclaimed":1,"approved":1,"rejected":1,"delegated":1,"denied":3,"deniedByReason":{"budget_exceeded":2,"revoked":1},"distinctCounterparties":2,"earned":0,"earnedVolume":0}`
	uassert.Equal(t, want, Stats(id))
	uassert.Equal(t, "{}", Stats("nobody"))
	uassert.AbortsWithMessage(t, cur, "agents: unknown event: nope", func() { Record(cross(cur), id, "nope", "", 0) })
	uassert.AbortsWithMessage(t, cur, "agents: unknown event: deny", func() { Record(cross(cur), id, "deny", "", 0) })
	uassert.AbortsWithMessage(t, cur, "agents: unknown event: denied", func() { Record(cross(cur), id, "denied", "", 0) })
	uassert.AbortsWithMessage(t, cur, "agents: unknown denial reason: denied:bogus", func() { Record(cross(cur), id, "denied:bogus", "", 0) })
}

func TestRecordEveryReason(cur realm, t *testing.T) {
	testing.SetRealm(testing.NewCodeRealm(BehalfPath))
	id := "gno.land/r/reasons/v0"
	for _, r := range reasons {
		Record(cross(cur), id, "denied:"+r, "", 0)
	}
	uassert.Equal(t, len(reasons), len(get(id).byReason))
	uassert.True(t, strings.Contains(Stats(id), `"denied":12,`), Stats(id))
	uassert.True(t, strings.Contains(Stats(id), `"unauthorized":1,"mandate_in_use":1}`), Stats(id))
}

func TestRegistrationJSON(cur realm, t *testing.T) {
	p := "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/reg/v0"
	testing.SetRealm(testing.NewCodeRealm(p))
	Register(cross(cur), `Q"uote`, "https://c", "repo@abc", "a2a=https://h/a,mcp=https://h/m")
	want := `{"type":"https://eips.ethereum.org/EIPS/eip-8004#registration-v1","name":"Q\"uote","description":"Behalf agent ` + p + ` built from repo@abc","services":[{"name":"a2a","endpoint":"https://h/a"},{"name":"mcp","endpoint":"https://h/m"}],"x402Support":true,"active":true,"registrations":[]}`
	uassert.Equal(t, want, Render(p+"/registration.json"))
	uassert.Equal(t, "agent not found", Render("nope/registration.json"))
	uassert.Equal(t, "agent not found", Render("nope"))
	uassert.True(t, strings.Contains(Render(p), "repo@abc"))
}

func TestPeersCounted(cur realm, t *testing.T) {
	testing.SetRealm(testing.NewCodeRealm(BehalfPath))
	id := "gno.land/r/spill/v0"
	for i := 0; i < 12; i++ {
		Record(cross(cur), id, "captured", "g1p"+strconv.Itoa(i), 1)
		Record(cross(cur), id, "captured", "g1p0", 1)
	}
	uassert.True(t, strings.Contains(Stats(id), `"distinctCounterparties":12`))
	uassert.Equal(t, 12, get(id).peers)
}

func TestPeersAfterReset(cur realm, t *testing.T) {
	p := "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/repeer/v0"
	testing.SetRealm(testing.NewCodeRealm(p))
	Register(cross(cur), "R", "https://c", "s1", "")
	testing.SetRealm(testing.NewCodeRealm(BehalfPath))
	Record(cross(cur), p, "captured", "g1a", 1)
	Record(cross(cur), p, "captured", "g1b", 1)
	testing.SetRealm(testing.NewCodeRealm(p))
	Register(cross(cur), "R", "https://c", "s2", "")
	uassert.True(t, strings.Contains(Stats(p), `"distinctCounterparties":0`))
	testing.SetRealm(testing.NewCodeRealm(BehalfPath))
	Record(cross(cur), p, "captured", "g1a", 1)
	Record(cross(cur), p, "captured", "g1a", 1)
	Record(cross(cur), p, "captured", "g1c", 1)
	uassert.True(t, strings.Contains(Stats(p), `"distinctCounterparties":2`))
}

func TestRecordGranted(cur realm, t *testing.T) {
	testing.SetRealm(testing.NewCodeRealm(BehalfPath))
	id := "gno.land/r/granted/v0"
	uassert.Equal(t, "{}", Stats(id))
	Record(cross(cur), id, "granted", "g1x", 5)
	want := `{"id":"gno.land/r/granted/v0","name":"","registered":false,"repoAtSha":"","resets":0,"actions":0,"volume":0,"captured":0,"voided":0,"reclaimed":0,"approved":0,"rejected":0,"delegated":0,"denied":0,"deniedByReason":{},"distinctCounterparties":0,"earned":0,"earnedVolume":0}`
	uassert.Equal(t, want, Stats(id))
	Record(cross(cur), id, "granted", "", 0)
	uassert.Equal(t, want, Stats(id))
	Record(cross(cur), id, "voided", "", 0)
	contains := strings.Contains(Stats(id), `"actions":1`)
	uassert.True(t, contains)
	testing.SetRealm(testing.NewUserRealm(testutils.TestAddress("mallory")))
	uassert.AbortsWithMessage(t, cur, "agents: unauthorized", func() { Record(cross(cur), id, "granted", "", 0) })
	testing.SetRealm(testing.NewCodeRealm("gno.land/r/other/v0"))
	uassert.AbortsWithMessage(t, cur, "agents: unauthorized", func() { Record(cross(cur), id, "granted", "", 0) })
}

func has(t *testing.T, s, sub string) {
	t.Helper()
	uassert.True(t, strings.Contains(s, sub), s)
}

func TestEarned(cur realm, t *testing.T) {
	p := "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/earner/v0"
	uassert.False(t, IsRegistered(p))
	testing.SetRealm(testing.NewCodeRealm(BehalfPath))
	Record(cross(cur), p, "granted", "", 0)
	uassert.False(t, IsRegistered(p))
	testing.SetRealm(testing.NewCodeRealm(p))
	Register(cross(cur), "Earner", p, "repo@1", "a2a="+p)
	uassert.True(t, IsRegistered(p))
	testing.SetRealm(testing.NewCodeRealm(BehalfPath))
	for i := 0; i < 12; i++ {
		Record(cross(cur), p, "earned", "g1payer"+strconv.Itoa(i), 250000)
	}
	a := get(p)
	uassert.Equal(t, 12, a.earned)
	uassert.Equal(t, int64(3000000), a.earnedVolume)
	uassert.Equal(t, 0, a.actions)
	uassert.Equal(t, 0, a.peers)
	uassert.True(t, strings.HasSuffix(Stats(p), `,"distinctCounterparties":0,"earned":12,"earnedVolume":3000000}`), Stats(p))
	has(t, Render(p), "| **Earned** (captured, as payee) | 12 | 3 |")
	has(t, Render(p), "| **Paid** (captured, as payer) | 0 | 0 |")
	all := ""
	for pg := 1; pg <= nAgents/pageSize+1; pg++ {
		all += Render("?page=" + strconv.Itoa(pg))
	}
	has(t, all, "| [Earner]("+ProfileLink(p)+") | realm | 0 | 3 | 0 | 0 |")
	testing.SetRealm(testing.NewUserRealm(testutils.TestAddress("mallory")))
	uassert.AbortsWithMessage(t, cur, "agents: unauthorized", func() { Record(cross(cur), p, "earned", "", 1) })
	testing.SetRealm(testing.NewCodeRealm(p))
	uassert.AbortsWithMessage(t, cur, "agents: unauthorized", func() { Record(cross(cur), p, "earned", "", 1) })
}

func TestProfilePage(cur realm, t *testing.T) {
	p := "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/prof/v0"
	testing.SetRealm(testing.NewCodeRealm(p))
	Register(cross(cur), "Pro|f [x](y)", p, "repo@2", "a2a="+p+",web=https://x.test/a(b)")
	testing.SetRealm(testing.NewCodeRealm(BehalfPath))
	Record(cross(cur), p, "captured", "g1a", 1500000)
	Record(cross(cur), p, "denied:budget_exceeded", "", 0)
	md := Render(p)
	has(t, md, "# Pro\\|f \\[x\\]\\(y\\)")
	has(t, md, "- card: [gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/prof/v0](</r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/prof/v0>)")
	has(t, md, "[page](/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/v0:"+p+"/registration)")
	has(t, md, "| **Paid** (captured, as payer) | 1 | 1.5 |")
	has(t, md, "| refused | 1 |")
	has(t, md, "| `budget_exceeded` | 1 |")
	uassert.False(t, strings.Contains(md, "```"))
	reg := Render(p + "/registration")
	has(t, reg, "| web | [https://x.test/a\\(b\\)](<https://x.test/a(b)>) |")
	has(t, reg, "| a2a | [gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/prof/v0](</r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/prof/v0>) |")
	has(t, reg, "[registration.json]("+ProfileLink(p)+"/registration.json)")
	uassert.Equal(t, "agent not found", Render("nope/registration"))
	has(t, Render(p+"/registration.json"), `"name":"Pro|f [x](y)"`)
}

func TestUnregisteredProfile(cur realm, t *testing.T) {
	addr := testutils.TestAddress("unreg-agent").String()
	testing.SetRealm(testing.NewCodeRealm(BehalfPath))
	Record(cross(cur), addr, "voided", "", 0)
	md := Render(addr)
	has(t, md, "not registered")
	uassert.False(t, strings.Contains(md, "registration"))
}

func TestNavAndEscapedNames(cur realm, t *testing.T) {
	testing.SetRealm(testing.NewCodeRealm(BehalfPath))
	Record(cross(cur), "gno.land/r/nav/x", "voided", "", 0)
	testing.SetRealm(testing.NewCodeRealm("gno.land/r/nav/x"))
	Register(cross(cur), "**b**_i_|p", "", "r", "")
	all := ""
	for p := 1; p <= nAgents/pageSize+1; p++ {
		all += Render("?page=" + strconv.Itoa(p))
	}
	has(t, all, "| [\\*\\*b\\*\\*\\_i\\_\\|p](")
	has(t, Render(""), "[Behalf overview](/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/behalf/v0)")
	uassert.False(t, strings.Contains(Render(""), "[Agents]("))
	prof := Render("gno.land/r/nav/x")
	has(t, prof, "# \\*\\*b\\*\\*\\_i\\_\\|p\n")
	has(t, prof, "[Agents](/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/v0) · [Behalf overview](/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/behalf/v0)")
	has(t, Render("gno.land/r/nav/x/registration"), "# \\*\\*b\\*\\*\\_i\\_\\|p registration")
	has(t, Render("gno.land/r/nav/x/registration"), "| name | \\*\\*b")
}
