//go:build e2e

package e2e

import (
	"bufio"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"behalf/bridge/internal/chain"
)

type sse struct {
	resp *http.Response
	msgs chan sseMsg
}

type sseMsg struct {
	id, event string
	typ       string
	attrs     map[string]string
}

// openEvents opens /api/events for addr, resuming after lastID when set.
func openEvents(t *testing.T, p *pages, addr, lastID string) (*sse, int) {
	t.Helper()
	req, _ := http.NewRequest("GET", p.url+"/api/events?address="+addr, nil)
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 200 {
		resp.Body.Close()
		return nil, resp.StatusCode
	}
	s := &sse{resp: resp, msgs: make(chan sseMsg, 1000)}
	go func() {
		defer close(s.msgs)
		sc := bufio.NewScanner(resp.Body)
		var m sseMsg
		for sc.Scan() {
			line := sc.Text()
			switch {
			case line == "":
				if m.id != "" || m.event != "" {
					s.msgs <- m
				}
				m = sseMsg{}
			case strings.HasPrefix(line, "id: "):
				m.id = line[4:]
			case strings.HasPrefix(line, "event: "):
				m.event = line[7:]
			case strings.HasPrefix(line, "data: "):
				var d struct {
					Type  string
					Attrs map[string]string
				}
				json.Unmarshal([]byte(line[6:]), &d)
				m.typ, m.attrs = d.Type, d.Attrs
			}
		}
	}()
	t.Cleanup(func() { resp.Body.Close() })
	return s, 200
}

// until reads until want matches, returning every data message read.
func (s *sse) until(t *testing.T, d time.Duration, want func(sseMsg) bool) []sseMsg {
	t.Helper()
	var got []sseMsg
	deadline := time.After(d)
	for {
		select {
		case m, ok := <-s.msgs:
			if !ok {
				t.Fatalf("stream closed after %d messages", len(got))
			}
			if m.event == "" {
				got = append(got, m)
			}
			if want(m) {
				return got
			}
		case <-deadline:
			t.Fatalf("not seen after %d messages", len(got))
		}
	}
}

// The seeded pay-big request waits in its approver's inbox; on a fresh
// grant of test1, the owner's stream carries the request and the approver's
// Approve, a stream resumed with Last-Event-ID carries exactly what landed
// while it was down, and a fifth stream from one IP is refused.
func TestAppEventsAndApprovals(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, 3*time.Minute)
	p := startApp(t, e)

	var seededApprover string
	for _, g := range listGrants(t, p, ns).Grants {
		if g.Depth != 0 {
			continue
		}
		if code, body := p.get(t, "/api/holds?grant="+g.ID); code != 200 || !strings.Contains(body, `"key":"`+g.ID+`/pay-1"`) {
			continue
		}
		raw, err := e.c.QEval(ctx, behalf, "GetGrant("+g.ID+")")
		if err != nil {
			t.Fatal(err)
		}
		var gg struct{ Approver string }
		json.Unmarshal([]byte(raw), &gg)
		seededApprover = gg.Approver
	}
	if seededApprover == "" {
		t.Fatal("no seeded grant")
	}
	if code, body := p.get(t, "/api/approvals?approver="+seededApprover); code != 200 || !strings.Contains(body, `"paymentId":"pay-big"`) {
		t.Fatalf("seeded inbox: %d %s", code, body)
	}

	agent, appr := funded(t, ctx, e), funded(t, ctx, e)
	payee := freshKey(t).Key().String()
	gid, _, err := e.c.CallWith(ctx, e.test1, chain.TxOpts{Send: "3000000ugnot"}, behalf, "OpenGrant",
		agent.Caller().String(), "account", "budget=3000000;max=2000000;approve_above=1000000;payees="+payee,
		appr.Caller().String(), strconv.FormatInt(time.Now().Add(24*time.Hour).Unix(), 10))
	if err != nil {
		t.Fatal(err)
	}
	s, _ := openEvents(t, p, ns, "")
	s.until(t, time.Minute, func(m sseMsg) bool { return m.event == "ready" })
	s.until(t, time.Minute, func(m sseMsg) bool { return m.typ == "GrantOpened" && m.attrs["id"] == gid })

	dl := strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10)
	r, _, err := e.c.Call(ctx, agent, behalf, "Authorize", gid, payee, "1500000", token("big"), dl, "")
	task, ok := strings.CutPrefix(r, "needs_approval:")
	if err != nil || !ok {
		t.Fatalf("Authorize %q %v", r, err)
	}
	s.until(t, time.Minute, func(m sseMsg) bool { return m.typ == "ApprovalRequested" && m.attrs["task"] == task })
	deadline := time.Now().Add(time.Minute)
	for {
		code, body := p.get(t, "/api/approvals?approver="+appr.Caller().String())
		if code == 200 && strings.Contains(body, `"task":"`+task+`"`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("inbox: %d %s", code, body)
		}
		time.Sleep(time.Second)
	}
	if r, _, err := e.c.Call(ctx, appr, behalf, "Approve", task); err != nil || r != "ok" {
		t.Fatalf("Approve %q %v", r, err)
	}
	got := s.until(t, time.Minute, func(m sseMsg) bool { return m.typ == "ApprovalGranted" && m.attrs["task"] == task })
	last := got[len(got)-1].id
	s.resp.Body.Close()

	// Down: two more payments land.
	var pids []string
	for i := 0; i < 2; i++ {
		pid := token("small")
		if r, _, err := e.c.Call(ctx, agent, behalf, "Authorize", gid, payee, "100000", pid, dl, ""); err != nil || r != "ok:"+gid+"/"+pid {
			t.Fatalf("Authorize %q %v", r, err)
		}
		pids = append(pids, pid)
	}
	resumed, _ := openEvents(t, p, ns, last)
	seen := map[string]bool{}
	got = resumed.until(t, time.Minute, func(m sseMsg) bool { return m.typ == "HoldAuthorized" && m.attrs["paymentId"] == pids[1] })
	for _, m := range got {
		if seen[m.id] || m.id == "" {
			t.Fatalf("duplicate or empty id %q", m.id)
		}
		seen[m.id] = true
		if m.typ == "ApprovalGranted" && m.attrs["task"] == task {
			t.Fatal("resumed stream repeated an event before Last-Event-ID")
		}
	}
	if len(got) < 2 || got[len(got)-2].attrs["paymentId"] != pids[0] {
		t.Fatalf("resumed stream skipped the first payment: %+v", got)
	}

	// Three more next to the resumed one fill the per-IP cap of 4.
	for i := 0; i < 3; i++ {
		// The closed first stream frees its slot once the bridge sees it go.
		for start := time.Now(); ; time.Sleep(100 * time.Millisecond) {
			_, code := openEvents(t, p, ns, "")
			if code == 200 {
				break
			}
			if time.Since(start) > 5*time.Second {
				t.Fatalf("stream %d: %d", i+2, code)
			}
		}
	}
	if _, code := openEvents(t, p, ns, ""); code != http.StatusTooManyRequests {
		t.Fatalf("fifth stream from one IP: %d", code)
	}
}
