//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gnolang/gno/tm2/pkg/crypto/bip39"

	"behalf/bridge/internal/ap2"
	"behalf/bridge/internal/chain"
	"behalf/bridge/internal/session"
)

// ap2Env is one AP2-bound grant paid by a session key through the Python
// service in clients/ap2 (TAP issuer, verifier, agent CLI).
type ap2Env struct {
	e        env
	dir      string
	gid      string
	keyFile  string
	verifier string // base URL
	merchant [2]account
	mandate  string
}

// ap2py runs clients/ap2/cli.py; it returns stdout and the exit code.
func ap2py(t *testing.T, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command("uv", append([]string{"run", "--locked", "-q", "cli.py"}, args...)...)
	cmd.Dir = "../../clients/ap2"
	var o, eb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &eb
	err := cmd.Run()
	if ee, ok := err.(*exec.ExitError); ok {
		if ee.ExitCode() == 2 {
			t.Fatalf("cli.py %v: %s", args[0], eb.String())
		}
		return o.String(), ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return o.String(), 0
}

func setupAP2(t *testing.T, ctx context.Context) *ap2Env {
	t.Helper()
	if _, err := exec.LookPath("uv"); err != nil {
		t.Skip("uv not installed (clients/ap2)")
	}
	e := setup(t)
	a := &ap2Env{e: e, dir: t.TempDir()}
	p := func(name string) string { return filepath.Join(a.dir, name) }
	rpc := getenv("BEHALF_RPC", "http://127.0.0.1:26657")

	// Agent session key of the owner, as a behalfd key file.
	entropy, _ := bip39.NewEntropy(256)
	mnemonic, _ := bip39.NewMnemonic(entropy)
	key, err := chain.MnemonicSigner(mnemonic)
	if err != nil {
		t.Fatal(err)
	}
	owner := master(t, ctx, e)
	newSession(t, ctx, e.c, owner, key)
	kf, _ := json.Marshal(session.KeyFile{Name: "ap2-agent", ChainID: "dev", Master: owner.Caller().String(),
		Address: key.Key().String(), Mnemonic: mnemonic})
	a.keyFile = p("agent-session.json")
	writeFile(t, a.keyFile, string(kf))

	a.merchant = [2]account{fundedAccount(t, ctx, e, 5_000_000), fundedAccount(t, ctx, e, 5_000_000)}
	rules := "budget=2000000;max=1000000;payees=" + a.merchant[0].Caller().String() + "," + a.merchant[1].Caller().String()
	a.gid, _, err = e.c.CallWith(ctx, owner, chain.TxOpts{Send: "2000000ugnot"}, behalf, "OpenGrant",
		key.Key().String(), "session", rules, freshKey(t).Key().String(), strconv.FormatInt(time.Now().Add(24*time.Hour).Unix(), 10))
	if err != nil {
		t.Fatal(err)
	}

	ap2py(t, "keygen", "p256", "--kid", "tap", "-o", p("tap.jwk"))
	ap2py(t, "keygen", "p256", "--kid", "agent", "-o", p("agent.jwk"))
	ap2py(t, "keygen", "p256", "--kid", "receipts", "-o", p("receipts.jwk"))
	vkey, _ := ap2py(t, "keygen", "ed25519", "-o", p("verifier.key"))
	out, _ := ap2py(t, "issue", "--rpc", rpc, "--escrow", behalf, "--tap-key", p("tap.jwk"), "--agent-pub", p("agent.jwk.pub"),
		"--grant", a.gid, "--verifier-key", strings.TrimSpace(vkey), "-o", p("open.sdjwt"))
	var issued struct{ MandateHash, VerifierKey string }
	if err := json.Unmarshal([]byte(out), &issued); err != nil {
		t.Fatalf("issue: %v %s", err, out)
	}
	a.mandate = issued.MandateHash
	// The user's own tx; the service only printed it.
	if _, _, err := e.c.Call(ctx, owner, behalf, "BindAP2", a.gid, issued.MandateHash, issued.VerifierKey); err != nil {
		t.Fatalf("BindAP2: %v", err)
	}

	addr := freePort(t)
	a.verifier = "http://" + addr
	srv := exec.Command("uv", "run", "--locked", "-q", "cli.py", "serve", "--rpc", rpc, "--escrow", behalf,
		"--verifier-key", p("verifier.key"), "--tap-pub", p("tap.jwk.pub"), "--receipt-key", p("receipts.jwk"),
		"--state", p("verifier-state.json"), "--listen", addr, "--iss", "behalf-e2e")
	srv.Dir = "../../clients/ap2"
	srv.Stdout, srv.Stderr = os.Stderr, os.Stderr
	// uv runs python as a child: kill the whole group.
	srv.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Kill(-srv.Process.Pid, syscall.SIGKILL); srv.Wait() })
	waitFor(t, 30*time.Second, "verifier", func() bool {
		resp, err := http.Get(a.verifier + "/info")
		if err == nil {
			resp.Body.Close()
		}
		return err == nil && resp.StatusCode == 200
	})
	return a
}

type ap2Paid struct {
	Result, Hold, Tx, Mandate, Closed string
	Refused                           map[string]string
}

// pay runs the agent flow: present, attest, AuthorizeAP2 via behalfd.
func (a *ap2Env) pay(t *testing.T, merchant int, pid string) (ap2Paid, int) {
	t.Helper()
	out, code := ap2py(t, "pay", "--rpc", getenv("BEHALF_RPC", "http://127.0.0.1:26657"), "--escrow", behalf,
		"--agent-key", filepath.Join(a.dir, "agent.jwk"), "--open", filepath.Join(a.dir, "open.sdjwt"),
		"--grant", a.gid, "--payee", a.merchant[merchant].Caller().String(), "--amount", "100000", "--payment-id", pid,
		"--deadline", strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10), "--ref", "ap2:"+pid,
		"--verifier", a.verifier, "--session-key", a.keyFile, "--behalfd", behalfdBin(t))
	var r ap2Paid
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatalf("pay %s: %v %q", pid, err, out)
	}
	return r, code
}

// Review #1: one AP2 mandate presented at two merchants. The second
// presentation is refused on chain (mandate_in_use) while the first hold is
// live; once merchant 0 captures, merchant 1 can be paid. The captured hold
// gets an ES256 AP2 receipt that the SDK verifies.
func TestAP2SameMandateTwoMerchants(t *testing.T) {
	ctx := ctxT(t, 5*time.Minute)
	a := setupAP2(t, ctx)

	first, code := a.pay(t, 0, token("ap2-a"))
	if code != 0 || !strings.HasPrefix(first.Result, "ok:") || first.Mandate != a.mandate {
		t.Fatalf("first: %d %+v", code, first)
	}
	second, code := a.pay(t, 1, token("ap2-b"))
	if code != 1 || second.Result != "mandate_in_use" || second.Tx == "" {
		t.Fatalf("second while first held: %d %+v", code, second)
	}
	if s := holdState(t, ctx, a.e, first.Hold); s != "held" {
		t.Fatalf("first hold %s", s)
	}

	res, captureTx, err := a.e.c.Call(ctx, a.merchant[0].Signer, behalf, "Capture", first.Hold)
	if err != nil || res != "ok" {
		t.Fatalf("capture: %q %v", res, err)
	}
	third, code := a.pay(t, 1, token("ap2-c"))
	if code != 0 || !strings.HasPrefix(third.Result, "ok:") {
		t.Fatalf("after capture: %d %+v", code, third)
	}

	jwt, code := ap2py(t, "receipt", "--verifier", a.verifier, "--hold", first.Hold, "--tx", captureTx)
	jwt = strings.TrimSpace(jwt)
	if code != 0 || strings.Count(jwt, ".") != 2 {
		t.Fatalf("receipt: %d %s", code, jwt)
	}
	if out, code := ap2py(t, "verify-receipt", "--verifier", a.verifier, "--closed", first.Closed, jwt); code != 0 {
		t.Fatalf("verify-receipt: %s", out)
	}
	if _, code := ap2py(t, "verify-receipt", "--verifier", a.verifier, "--closed", third.Closed, jwt); code != 1 {
		t.Fatal("receipt verified against another closed mandate")
	}
	// Not captured yet: no receipt.
	if out, code := ap2py(t, "receipt", "--verifier", a.verifier, "--hold", third.Hold, "--tx", captureTx); code != 1 || !strings.Contains(out, "not_captured") {
		t.Fatalf("receipt of a held hold: %d %s", code, out)
	}
}

// Review #2: a valid presentation attested by a verifier key the grant did
// not bind is refused on chain (unauthorized) and places no hold.
func TestAP2UnregisteredVerifier(t *testing.T) {
	ctx := ctxT(t, 5*time.Minute)
	a := setupAP2(t, ctx)
	pid := token("ap2-rogue")
	payee := a.merchant[0].Caller().String()
	chainTok, _ := ap2py(t, "present", "--agent-key", filepath.Join(a.dir, "agent.jwk"), "--open", filepath.Join(a.dir, "open.sdjwt"),
		"--grant", a.gid, "--payee", payee, "--amount", "100000", "--payment-id", pid, "--aud", "behalf-ap2-verifier")
	segs := strings.Split(strings.TrimSpace(chainTok), "~~")
	if len(segs) != 2 {
		t.Fatalf("chain %q", chainTok)
	}
	closed := sha256.Sum256([]byte(segs[1]))
	gid, _ := strconv.ParseUint(a.gid, 10, 64)
	p := ap2.Payment{ChainID: "dev", Realm: behalf, GrantID: gid, Mandate: a.mandate, Closed: hex.EncodeToString(closed[:]),
		Payee: payee, Amount: 100000, PaymentID: pid, Deadline: time.Now().Add(time.Hour).Unix(), Ref: ""}
	_, rogue, _ := ed25519.GenerateKey(nil)
	att, err := ap2.Attest(rogue, p)
	if err != nil {
		t.Fatal(err)
	}
	stdout, _, code := run(t, "ap2-authorize", "-rpc", getenv("BEHALF_RPC", "http://127.0.0.1:26657"), "-key", a.keyFile,
		"-escrow", behalf, "-grant", a.gid, "-payee", payee, "-amount", "100000", "-payment-id", pid,
		"-deadline", strconv.FormatInt(p.Deadline, 10), "-closed", p.Closed, "-attestation", att)
	var r ap2Paid
	json.Unmarshal([]byte(stdout), &r)
	if code != 1 || r.Result != "unauthorized" {
		t.Fatalf("rogue attestation: %d %s", code, stdout)
	}
	if s := holdState(t, ctx, a.e, a.gid+"/"+pid); s != "" {
		t.Fatalf("hold placed: %s", s)
	}
	// The bound verifier attests the same payment; it goes through.
	ok, code := a.pay(t, 0, pid)
	if code != 0 || ok.Hold != a.gid+"/"+pid {
		t.Fatalf("bound verifier: %d %+v", code, ok)
	}
}
