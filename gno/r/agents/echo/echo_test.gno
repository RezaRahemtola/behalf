package echo

import (
	"strings"
	"testing"

	"gno.land/p/nt/testutils/v0"
	"gno.land/p/nt/uassert/v0"
	"gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/v0"
)

var alice = testutils.TestAddress("echo-alice")

func has(t *testing.T, s, sub string) {
	t.Helper()
	uassert.True(t, strings.Contains(s, sub), s)
}

func TestStates(cur realm, t *testing.T) {
	testing.SetRealm(testing.NewUserRealm(alice))
	r := SubmitTask(cross(cur), "e1", "echo", "c1", "complete hi")
	has(t, r, "TASK_STATE_COMPLETED")
	has(t, r, "data:text/plain,complete hi")
	has(t, r, hashHex("complete hi"))
	has(t, SubmitTask(cross(cur), "e2", "echo", "", "fail now"), "TASK_STATE_FAILED")
	has(t, SubmitTask(cross(cur), "e3", "echo", "", "reject me"), "TASK_STATE_REJECTED")
	has(t, SubmitTask(cross(cur), "e4", "echo", "", "whatever"), "TASK_STATE_COMPLETED")
	has(t, GetTaskStatus("e4"), `"id":"e4"`)
	uassert.Equal(t, "{}", GetTaskStatus("nope"))
}

func TestInputContinuation(cur realm, t *testing.T) {
	testing.SetRealm(testing.NewUserRealm(alice))
	has(t, SubmitTask(cross(cur), "i1", "echo", "ctx", "input please"), "TASK_STATE_INPUT_REQUIRED")
	uassert.Equal(t, "bad_state", SubmitTask(cross(cur), "i1", "echo", "other", "more"))
	testing.SetRealm(testing.NewUserRealm(testutils.TestAddress("echo-eve")))
	uassert.Equal(t, "unauthorized", SubmitTask(cross(cur), "i1", "echo", "ctx", "more"))
	testing.SetRealm(testing.NewUserRealm(alice))
	r := SubmitTask(cross(cur), "i1", "echo", "ctx", "more")
	has(t, r, "TASK_STATE_COMPLETED")
	has(t, r, "TASK_STATE_WORKING")
	uassert.Equal(t, "bad_state", SubmitTask(cross(cur), "i1", "echo", "ctx", "again"))
}

func TestBadRequest(cur realm, t *testing.T) {
	testing.SetRealm(testing.NewUserRealm(alice))
	uassert.Equal(t, "bad_request", SubmitTask(cross(cur), "b1", "nope", "", "x"))
	uassert.Equal(t, "bad_request", SubmitTask(cross(cur), "b1", "echo", "", strings.Repeat("x", 1025)))
	has(t, SubmitTask(cross(cur), "", "echo", "", strings.Repeat("x", 1024)), "TASK_STATE_COMPLETED")
	for _, id := range []string{"a b", "a/b", "a?b", "a#b", "é", strings.Repeat("x", 65)} {
		uassert.Equal(t, "bad_request", SubmitTask(cross(cur), id, "echo", "", "x"))
		uassert.Equal(t, "bad_request", SubmitTask(cross(cur), "", "echo", id, "x"))
	}
	uassert.True(t, validID("A_b.c:d-1"))
}

func TestCancel(cur realm, t *testing.T) {
	testing.SetRealm(testing.NewUserRealm(alice))
	SubmitTask(cross(cur), "x1", "echo", "", "input")
	testing.SetRealm(testing.NewUserRealm(testutils.TestAddress("echo-eve")))
	uassert.Equal(t, "unauthorized", CancelTask(cross(cur), "x1"))
	uassert.Equal(t, "not_found", CancelTask(cross(cur), "zzz"))
	testing.SetRealm(testing.NewUserRealm(alice))
	has(t, CancelTask(cross(cur), "x1"), "TASK_STATE_CANCELED")
	uassert.Equal(t, "bad_state", CancelTask(cross(cur), "x1"))
}

func TestCardAndRegistration(cur realm, t *testing.T) {
	has(t, AgentCard(), `"id":"echo"`)
	has(t, agents.Stats(path), `"registered":true`)
}

func TestSessionClient(cur realm, t *testing.T) {
	sess := testutils.TestAddress("echo-session")
	old := sessionInfo
	defer func() { sessionInfo = old }()
	sessionInfo = func() (address, int64, []string, bool) { return sess, 0, nil, true }
	testing.SetRealm(testing.NewUserRealm(alice))
	SubmitTask(cross(cur), "s1", "echo", "", "input")
	has(t, GetTaskStatus("s1"), `"client":"`+sess.String()+`"`)
	sessionInfo = old
	uassert.Equal(t, "unauthorized", CancelTask(cross(cur), "s1"))
	sessionInfo = func() (address, int64, []string, bool) { return sess, 0, nil, true }
	has(t, CancelTask(cross(cur), "s1"), "TASK_STATE_CANCELED")
}

func TestRender(cur realm, t *testing.T) {
	testing.SetRealm(testing.NewUserRealm(alice))
	SubmitTask(cross(cur), "r1", "echo", "", "fail please")
	SubmitTask(cross(cur), "r.2:x", "echo", "", "<b>hi</b>")
	md := Render("")
	has(t, md, "# echo")
	has(t, md, "[SubmitTask echo](/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/echo/v0$help&func=SubmitTask&skillID=echo)")
	has(t, md, "[agent registry profile](/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5/agents/v0:"+path+")")
	has(t, md, "## Recent tasks")
	i, j := strings.Index(md, ":task/r.2:x)"), strings.Index(md, ":task/r1)")
	uassert.True(t, i > 0 && j > i, md)
	uassert.True(t, strings.Count(md, ":task/") <= recentTasks)
	page := Render("task/r.2:x")
	has(t, page, "# Task r\\.2\\:x")
	has(t, page, "**completed**")
	has(t, page, "data\\:text\\/plain\\,\\<b\\>hi\\<\\/b\\>")
	has(t, Render("task/r1"), "| status | failed as requested |")
	uassert.Equal(t, "task not found", Render("task/nope"))
	uassert.Equal(t, "not found", Render("other"))
	has(t, Render("?x=1"), "# echo")
	has(t, agents.Render(path), "- card: [gno.land/r/")
}
