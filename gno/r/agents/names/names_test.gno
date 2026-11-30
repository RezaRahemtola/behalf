package names

import (
	"strings"
	"testing"

	"gno.land/p/nt/testutils/v0"
	"gno.land/p/nt/uassert/v0"
	"gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/v0"
	susers "gno.land/r/sys/users"
)

var (
	alice = testutils.TestAddress("names-alice")
	bob   = testutils.TestAddress("names-bob")
)

func has(t *testing.T, s, sub string) {
	t.Helper()
	uassert.True(t, strings.Contains(s, sub), s)
}

func TestLookupAndAvailable(cur realm, t *testing.T) {
	testing.SetRealm(testing.NewCodeRealm("gno.land/r/sys/users/init"))
	if err := susers.RegisterUser(cross(cur), "nym-alicetest123", alice); err != nil {
		t.Fatal(err)
	}

	testing.SetRealm(testing.NewUserRealm(bob))
	r := SubmitTask(cross(cur), "l1", "lookup", "", "nym-alicetest123")
	has(t, r, "TASK_STATE_COMPLETED")
	has(t, r, "nym-alicetest123 -> "+alice.String())
	has(t, SubmitTask(cross(cur), "l2", "lookup", "", alice.String()), "nym-alicetest123 -> "+alice.String())
	has(t, SubmitTask(cross(cur), "l3", "lookup", "", "nym-nobodyhere999"), "TASK_STATE_FAILED")
	has(t, SubmitTask(cross(cur), "l4", "lookup", "", bob.String()), "not found")

	r = SubmitTask(cross(cur), "a1", "available", "", "nym-freshname123")
	has(t, r, "TASK_STATE_COMPLETED")
	has(t, r, "register: ")
	has(t, r, "namereg/v0$help")
	has(t, r, "func=Register")
	has(t, r, "username=nym-freshname123")
	has(t, SubmitTask(cross(cur), "a2", "available", "", "nym-alicetest123"), "data:text/plain,taken")
	has(t, SubmitTask(cross(cur), "a3", "available", "", "bad name"), "TASK_STATE_FAILED")
	has(t, SubmitTask(cross(cur), "a4", "available", "", "nym-gnofoo123"), "TASK_STATE_FAILED")
	has(t, SubmitTask(cross(cur), "a5", "available", "", "nym-admin123"), "TASK_STATE_FAILED")
}

func TestBadRequestAndCancel(cur realm, t *testing.T) {
	testing.SetRealm(testing.NewUserRealm(bob))
	uassert.Equal(t, "bad_request", SubmitTask(cross(cur), "", "nope", "", "x"))
	uassert.Equal(t, "bad_request", SubmitTask(cross(cur), "", "lookup", "", strings.Repeat("x", 1025)))
	for _, id := range []string{"a b", "a/b", "a?b", "é", strings.Repeat("x", 65)} {
		uassert.Equal(t, "bad_request", SubmitTask(cross(cur), id, "lookup", "", "x"))
	}
	SubmitTask(cross(cur), "dup", "lookup", "", "x")
	uassert.Equal(t, "bad_request", SubmitTask(cross(cur), "dup", "lookup", "", "x"))
	uassert.Equal(t, "{}", GetTaskStatus("none"))
	uassert.Equal(t, "not_found", CancelTask(cross(cur), "none"))
	uassert.Equal(t, "bad_state", CancelTask(cross(cur), "dup"))
	testing.SetRealm(testing.NewUserRealm(alice))
	uassert.Equal(t, "unauthorized", CancelTask(cross(cur), "dup"))
}

func TestCardAndRegistration(cur realm, t *testing.T) {
	has(t, AgentCard(), `"id":"lookup"`)
	has(t, AgentCard(), `"id":"available"`)
	has(t, agents.Stats(path), `"registered":true`)
}

func TestSessionClient(cur realm, t *testing.T) {
	sess := testutils.TestAddress("names-session")
	old := sessionInfo
	defer func() { sessionInfo = old }()
	sessionInfo = func() (address, int64, []string, bool) { return sess, 0, nil, true }
	testing.SetRealm(testing.NewUserRealm(alice))
	SubmitTask(cross(cur), "s1", "lookup", "", "x")
	has(t, GetTaskStatus("s1"), `"client":"`+sess.String()+`"`)
	sessionInfo = old
	uassert.Equal(t, "unauthorized", CancelTask(cross(cur), "s1"))
	sessionInfo = func() (address, int64, []string, bool) { return sess, 0, nil, true }
	uassert.Equal(t, "bad_state", CancelTask(cross(cur), "s1"))
}

func TestRender(cur realm, t *testing.T) {
	testing.SetRealm(testing.NewUserRealm(bob))
	SubmitTask(cross(cur), "rn1", "available", "", "nym-renderx123")
	md := Render("")
	has(t, md, "# names")
	has(t, md, "- **Lookup** (`lookup`): ")
	has(t, md, "skillID=available")
	has(t, md, ":task/rn1)")
	has(t, Render("task/rn1"), "# Task rn1")
}
