//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/gnolang/gno/tm2/pkg/crypto/bip39"
	"github.com/gnolang/gno/tm2/pkg/sdk/bank"
	"github.com/gnolang/gno/tm2/pkg/std"

	"behalf/bridge/internal/a2a"
	"behalf/bridge/internal/chain"
	"behalf/bridge/internal/session"
)

// Ops tests use fresh, funded master accounts: test1's 16 session slots are
// nearly all taken by the other e2e tests (sessions are never removed on a
// running chain).

var (
	buildOnce sync.Once
	behalfd   string
	buildErr  error
)

func behalfdBin(t *testing.T) string {
	t.Helper()
	buildOnce.Do(func() {
		dir, err := os.MkdirTemp("", "behalfd-e2e")
		if err != nil {
			buildErr = err
			return
		}
		behalfd = filepath.Join(dir, "behalfd")
		out, err := exec.Command("go", "build", "-o", behalfd, "../cmd/behalfd").CombinedOutput()
		if err != nil {
			buildErr = err
			behalfd = string(out)
		}
	})
	if buildErr != nil {
		t.Fatalf("build behalfd: %v\n%s", buildErr, behalfd)
	}
	return behalfd
}

// account is a fresh key with an on-chain account funded by test1.
type account struct {
	chain.Signer
	mnemonic string
}

func fundedAccount(t *testing.T, ctx context.Context, e env, ugnot int64) account {
	t.Helper()
	entropy, _ := bip39.NewEntropy(256)
	m, _ := bip39.NewMnemonic(entropy)
	s, err := chain.MnemonicSigner(m)
	if err != nil {
		t.Fatal(err)
	}
	msg := bank.MsgSend{FromAddress: e.test1.Caller(), ToAddress: s.Caller(), Amount: std.Coins{std.NewCoin("ugnot", ugnot)}}
	if _, _, err := e.c.Broadcast(ctx, e.test1, chain.TxOpts{}, msg); err != nil {
		t.Fatalf("fund: %v", err)
	}
	return account{Signer: s, mnemonic: m}
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// opsConfig writes a behalfd config whose signers are the given accounts'
// mnemonic files; it returns the config path.
func opsConfig(t *testing.T, e env, accounts map[string]account, extra string) string {
	t.Helper()
	dir := t.TempDir()
	var signers []string
	for name, a := range accounts {
		writeFile(t, filepath.Join(dir, name+".mnemonic"), a.mnemonic)
		signers = append(signers, strconv.Quote(name)+`:{"mnemonicFile":"`+name+`.mnemonic"}`)
	}
	var any string
	for name := range accounts {
		any = name
		break
	}
	cfg := `{"listen":"127.0.0.1:0","rpc":"` + getenv("BEHALF_RPC", "http://127.0.0.1:26657") + `","chainId":"dev",
"indexerWS":"` + e.indexer + `","namespace":"` + ns + `","escrow":"gno.land/r/{ns}/behalf/v0",
"signers":{` + strings.Join(signers, ",") + `},
"clients":[{"name":"c","signer":"` + any + `","tokenSHA256":"` + strings.Repeat("ab", 32) + `"}],
"agents":[{"name":"echo","realm":"gno.land/r/{ns}/agents/echo/v0"}]` + extra + `}`
	p := filepath.Join(dir, "behalfd.json")
	writeFile(t, p, cfg)
	return p
}

func run(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.Command(behalfdBin(t), args...)
	var o, eb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &eb
	err := cmd.Run()
	if ee, ok := err.(*exec.ExitError); ok {
		return o.String(), eb.String(), ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return o.String(), eb.String(), 0
}

var sessionLine = regexp.MustCompile(`(?m)^session (g1[a-z0-9]+) for `)

// session create -> use -> list -> revoke -> use fails; then the 17th
// session is refused with a revoke hint (review focus #5).
func TestSessionCLILifecycle(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, 4*time.Minute)
	owner := fundedAccount(t, ctx, e, 50_000_000)
	cfg := opsConfig(t, e, map[string]account{"owner": owner}, `,"sessions":{"master":"owner"}`)

	out, errOut, code := run(t, "session", "create", "-config", cfg, "-name", "agent1", "-authorizes", "2", "-approvals", "1", "-calls", "3", "-ttl", "2h")
	if code != 0 {
		t.Fatalf("create %d: %s%s", code, out, errOut)
	}
	m := sessionLine.FindStringSubmatch(out)
	if m == nil || !strings.Contains(out, "vm/exec:gno.land/r/"+ns) || strings.Contains(out, owner.mnemonic[:20]) {
		t.Fatalf("create output:\n%s", out)
	}
	addr := m[1]
	keyFile := filepath.Join(filepath.Dir(cfg), "sessions", "agent1.json")
	fi, err := os.Stat(keyFile)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("key file %v %v", fi, err)
	}
	kf, err := session.ReadKeyFile(keyFile)
	if err != nil || kf.Address != addr || strings.Contains(out, kf.Mnemonic[:20]) {
		t.Fatalf("key file %+v %v", kf, err)
	}
	want, _ := session.Sizing{Authorizes: 2, Approvals: 1, Calls: 3, CallBytes: 2000, GasFee: 100000, MarginPct: 20}.SpendLimit()
	if kf.SpendLimit != strconv.FormatInt(want, 10)+"ugnot" {
		t.Fatalf("spend limit %s, want %dugnot", kf.SpendLimit, want)
	}

	// Use: the session signs a call into the namespace as owner.
	sess, err := kf.Signer()
	if err != nil {
		t.Fatal(err)
	}
	id := token("ops-sess")
	res, _, err := e.c.Call(ctx, sess, echo, "SubmitTask", id, "echo", "ctx-ops", "hello")
	if err != nil || !strings.Contains(res, "TASK_STATE_COMPLETED") {
		t.Fatalf("use: %q, %v", res, err)
	}

	out, errOut, code = run(t, "session", "list", "-config", cfg)
	if code != 0 || !regexp.MustCompile(addr+`\s+active\s+\S+\s+\S+ GNOT/\S+ GNOT\s+1\s+vm/exec:gno.land/r/`+ns+`\s+agent1.json`).MatchString(out) ||
		!strings.Contains(out, "1 of 16 sessions") {
		t.Fatalf("list %d:\n%s%s", code, out, errOut)
	}

	if out, errOut, code = run(t, "session", "revoke", "-config", cfg, "-name", "agent1"); code != 0 || !strings.Contains(out, "revoked session "+addr) {
		t.Fatalf("revoke %d: %s%s", code, out, errOut)
	}
	if _, _, err := e.c.Call(ctx, sess, echo, "SubmitTask", token("ops-revoked"), "echo", "ctx-ops", "again"); err == nil {
		t.Fatal("revoked session still signs")
	}
	if out, _, _ = run(t, "session", "list", "-config", cfg); !strings.Contains(out, "0 of 16 sessions") {
		t.Fatalf("list after revoke:\n%s", out)
	}

	// Fill the account's 16 slots, then ask for a 17th through the CLI.
	dir := t.TempDir()
	for i := 0; i < session.MaxSessions; i++ {
		_, err := session.Create(ctx, e.c, owner.Signer, session.Request{Name: "s" + strconv.Itoa(i), ChainID: "dev", Namespace: ns,
			TTL: time.Hour, SpendLimit: 1_000_000, Out: filepath.Join(dir, strconv.Itoa(i)+".json")})
		if err != nil {
			t.Fatalf("session %d: %v", i+1, err)
		}
	}
	out, errOut, code = run(t, "session", "create", "-config", cfg, "-name", "agent17")
	if code != 1 || !strings.Contains(errOut, "has 16 sessions, the chain's maximum per account") ||
		!regexp.MustCompile(`behalfd session revoke -address g1[a-z0-9]+`).MatchString(errOut) {
		t.Fatalf("17th %d:\n%s%s", code, out, errOut)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(cfg), "sessions", "agent17.json")); !os.IsNotExist(err) {
		t.Fatalf("17th left a key file: %v", err)
	}
}

func grantField(t *testing.T, ctx context.Context, e env, gid, field string) int64 {
	t.Helper()
	if _, err := strconv.ParseUint(gid, 10, 64); err != nil {
		t.Fatal(err)
	}
	raw, err := e.c.QEval(ctx, behalf, "GetGrant("+gid+")")
	if err != nil {
		t.Fatal(err)
	}
	var g map[string]any
	if err := json.Unmarshal([]byte(raw), &g); err != nil {
		t.Fatalf("%s: %v", raw, err)
	}
	return int64(g[field].(float64))
}

// An expired held hold is found through the indexer and reclaimed by an
// unrelated account; its amount is no longer held by the grant.
func TestReclaimExpiredHold(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, 3*time.Minute)
	owner := fundedAccount(t, ctx, e, 50_000_000)
	sweeper := fundedAccount(t, ctx, e, 10_000_000)
	key := freshKey(t)
	sess := newSession(t, ctx, e.c, owner.Signer, key)
	from, err := e.c.Height(ctx)
	if err != nil {
		t.Fatal(err)
	}
	payee := freshKey(t).Key().String()
	gid, _, err := e.c.CallWith(ctx, owner.Signer, chain.TxOpts{Send: "3000000ugnot"}, behalf, "OpenGrant",
		key.Key().String(), "session", "budget=3000000;max=2000000;payees="+payee, freshKey(t).Key().String(),
		strconv.FormatInt(time.Now().Add(24*time.Hour).Unix(), 10))
	if err != nil {
		t.Fatal(err)
	}
	now, err := e.c.BlockTime(ctx)
	if err != nil {
		t.Fatal(err)
	}
	deadline := now.Unix() + 4
	short, long := token("short"), token("long")
	for pid, dl := range map[string]int64{short: deadline, long: now.Unix() + 3600} {
		if r, _, err := e.c.Call(ctx, sess, behalf, "Authorize", gid, payee, "700000", pid, strconv.FormatInt(dl, 10), ""); err != nil || r != "ok:"+gid+"/"+pid {
			t.Fatalf("Authorize %s: %q, %v", pid, r, err)
		}
	}
	if held := grantField(t, ctx, e, gid, "held"); held != 1_400_000 {
		t.Fatalf("held %d", held)
	}
	waitFor(t, 30*time.Second, "deadline passed", func() bool {
		bt, err := e.c.BlockTime(ctx)
		return err == nil && bt.Unix() > deadline
	})
	cfg := opsConfig(t, e, map[string]account{"sweeper": sweeper}, `,"reclaim":{"signer":"sweeper"}`)
	fromArg := strconv.FormatInt(from, 10)
	// The indexer may trail the node by a block.
	var out, errOut string
	var code int
	waitFor(t, 20*time.Second, "indexer has the holds", func() bool {
		out, errOut, code = run(t, "reclaim", "-config", cfg, "-from", fromArg, "-dry-run")
		return code == 0 && strings.Contains(out, "would-reclaim "+gid+"/"+short)
	})
	if !strings.Contains(out, "skipped       "+gid+"/"+long) || !strings.Contains(out, "deadline not reached") {
		t.Fatalf("dry run:\n%s%s", out, errOut)
	}
	if held := grantField(t, ctx, e, gid, "held"); held != 1_400_000 {
		t.Fatalf("dry run changed held: %d", held)
	}
	out, errOut, code = run(t, "reclaim", "-config", cfg, "-from", fromArg)
	if code != 0 || !regexp.MustCompile(`reclaimed\s+`+regexp.QuoteMeta(gid+"/"+short)+`\s+grant `+gid).MatchString(out) {
		t.Fatalf("reclaim %d:\n%s%s", code, out, errOut)
	}
	if held := grantField(t, ctx, e, gid, "held"); held != 700_000 {
		t.Fatalf("held after reclaim %d, want 700000", held)
	}
	hold, err := e.c.QEvalCall(ctx, behalf, "GetHold", gid+"/"+short)
	if err != nil || !strings.Contains(hold, `"state":"reclaimed"`) {
		t.Fatalf("hold %s, %v", hold, err)
	}
	// The freed budget is spendable again.
	if r, _, err := e.c.Call(ctx, sess, behalf, "Authorize", gid, payee, "1500000", token("after"), strconv.FormatInt(now.Unix()+3600, 10), ""); err != nil || !strings.HasPrefix(r, "ok:") {
		t.Fatalf("Authorize after reclaim: %q, %v", r, err)
	}
	// A second run finds nothing left to do.
	out, _, code = run(t, "reclaim", "-config", cfg, "-from", fromArg)
	if code != 0 || strings.Contains(out, "reclaimed ") {
		t.Fatalf("second run %d:\n%s", code, out)
	}
}

// A restarted bridge lists approval tasks that are still pending, including
// one requested while it was down.
func TestApprovalsImportedOnRestart(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, 3*time.Minute)
	owner := fundedAccount(t, ctx, e, 50_000_000)
	key := freshKey(t)
	sess := newSession(t, ctx, e.c, owner.Signer, key)
	payee := freshKey(t).Key().String()
	gid, _, err := e.c.CallWith(ctx, owner.Signer, chain.TxOpts{Send: "5000000ugnot"}, behalf, "OpenGrant",
		key.Key().String(), "session", "budget=5000000;max=2000000;approve_above=1000000;payees="+payee,
		freshKey(t).Key().String(), strconv.FormatInt(time.Now().Add(24*time.Hour).Unix(), 10))
	if err != nil {
		t.Fatal(err)
	}
	request := func() string {
		t.Helper()
		pid := token("imp")
		r, _, err := e.c.Call(ctx, sess, behalf, "Authorize", gid, payee, "1500000", pid, strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10), "")
		id, ok := strings.CutPrefix(r, "needs_approval:")
		if err != nil || !ok {
			t.Fatalf("Authorize %q, %v", r, err)
		}
		return id
	}
	approvals := a2a.AgentConfig{Name: "approvals", Realm: behalf, Kind: a2a.KindApprovals}
	listed := func(b *bridge, want ...string) func() bool {
		c := b.client(t, "approvals", sdk.TransportProtocolHTTPJSON)
		return func() bool {
			l, err := c.ListTasks(ctx, &sdk.ListTasksRequest{})
			if err != nil {
				t.Fatal(err)
			}
			have := map[string]bool{}
			for _, task := range l.Tasks {
				have[string(task.ID)] = task.Status.State == sdk.TaskStateInputRequired
			}
			for _, id := range want {
				if !have[id] {
					return false
				}
			}
			return true
		}
	}

	first := request()
	b1 := startBridge(t, e, e.c, one(sess), approvals)
	waitFor(t, 20*time.Second, "pending approval imported at start", listed(b1, first))
	b1.stop()

	second := request()
	b2 := startBridge(t, e, e.c, one(sess), approvals)
	waitFor(t, 20*time.Second, "both pending approvals after restart", listed(b2, first, second))
}
