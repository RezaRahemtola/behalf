package agents

import (
	"strings"
	"testing"

	"gno.land/p/nt/testutils/v0"
	"gno.land/p/nt/uassert/v0"
)

const myPath = "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/bot/v0"

func TestRegisterUserAndRealm(cur realm, t *testing.T) {
	alice := testutils.TestAddress("alice")
	testing.SetRealm(testing.NewUserRealm(alice))
	id := Register(cross(cur), "Alice", "ipfs://c", "repo@sha1", "a2a=https://x/a,mcp=https://x/m")
	uassert.Equal(t, alice.String(), id)

	testing.SetRealm(testing.NewCodeRealm(myPath))
	id = Register(cross(cur), "Bot", "ipfs://c", "repo@sha1", "a2a=https://b/a?x=1")
	uassert.Equal(t, myPath, id)
	uassert.True(t, strings.Contains(Stats(myPath), `"registered":true`))
	uassert.True(t, strings.Contains(Render(""), "Bot"))
}

func TestResetOnNewSha(cur realm, t *testing.T) {
	p := "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/reset/v0"
	testing.SetRealm(testing.NewCodeRealm(p))
	Register(cross(cur), "R", "c", "s1", "")
	testing.SetRealm(testing.NewCodeRealm(BehalfPath))
	Record(cross(cur), p, "captured", "g1x", 50)
	testing.SetRealm(testing.NewCodeRealm(p))
	Register(cross(cur), "R2", "c", "s1", "")
	uassert.True(t, strings.Contains(Stats(p), `"volume":50`))
	Register(cross(cur), "R2", "c", "s2", "")
	s := Stats(p)
	uassert.True(t, strings.Contains(s, `"volume":0`))
	uassert.True(t, strings.Contains(s, `"resets":1`))
	uassert.True(t, strings.Contains(s, `"distinctCounterparties":0`))
}

func TestBadServices(cur realm, t *testing.T) {
	testing.SetRealm(testing.NewCodeRealm(myPath))
	for _, bad := range []string{"a", "a=", "=b", "a=b,", "a=b,a=c", "a= b", "a=b, c=d"} {
		uassert.AbortsContains(t, cur, "agents: ", func() { Register(cross(cur), "n", "c", "s", bad) })
	}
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
	want := `{"id":"gno.land/r/ghost/v0","name":"","registered":false,"repoAtSha":"","resets":0,"actions":11,"volume":130,"captured":3,"voided":1,"reclaimed":1,"approved":1,"rejected":1,"delegated":1,"denied":3,"deniedByReason":{"budget_exceeded":2,"revoked":1},"distinctCounterparties":3}`
	uassert.Equal(t, want, Stats(id))
	uassert.Equal(t, "{}", Stats("nobody"))
	uassert.AbortsWithMessage(t, cur, "agents: unknown event: nope", func() { Record(cross(cur), id, "nope", "", 0) })
	uassert.AbortsWithMessage(t, cur, "agents: unknown denial reason: denied:bogus", func() { Record(cross(cur), id, "denied:bogus", "", 0) })
}

func TestRegistrationJSON(cur realm, t *testing.T) {
	p := "gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/reg/v0"
	testing.SetRealm(testing.NewCodeRealm(p))
	Register(cross(cur), `Q"uote`, "c", "repo@abc", "a2a=https://h/a,mcp=https://h/m")
	want := `{"type":"https://eips.ethereum.org/EIPS/eip-8004#registration-v1","name":"Q\"uote","description":"Behalf agent ` + p + ` built from repo@abc","services":[{"name":"a2a","endpoint":"https://h/a"},{"name":"mcp","endpoint":"https://h/m"}],"x402Support":true,"active":true,"registrations":[]}`
	uassert.Equal(t, want, Render(p+"/registration.json"))
	uassert.Equal(t, "agent not found", Render("nope/registration.json"))
	uassert.Equal(t, "agent not found", Render("nope"))
	uassert.True(t, strings.Contains(Render(p), "repo@abc"))
}
