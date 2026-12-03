// Package integration runs the gno/ packages on an in-memory gnoland node with
// txtar scripts (testdata/*.txtar).
package integration

import (
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gnolang/gno/gno.land/pkg/integration"
	gno_integration "github.com/gnolang/gno/gnovm/pkg/integration"
	"github.com/gnolang/gno/tm2/pkg/crypto"
	"github.com/gnolang/gno/tm2/pkg/crypto/bip39"
	"github.com/gnolang/gno/tm2/pkg/crypto/keys"
	"github.com/rogpeppe/go-internal/testscript"
	"github.com/stretchr/testify/require"
)

func TestScripts(t *testing.T) {
	root, err := filepath.Abs("../..")
	require.NoError(t, err)
	if os.Getenv("GNOROOT") == "" {
		t.Setenv("GNOROOT", filepath.Join(root, ".cache", "gno"))
	}

	p := gno_integration.NewTestingParams(t, "testdata")
	setup := p.Setup
	p.Setup = func(env *testscript.Env) error {
		if err := setup(env); err != nil {
			return err
		}
		ns := "g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5"
		for k, v := range map[string]string{
			"NS":     ns,
			"BEHALF": "gno.land/r/" + ns + "/behalf/v0",
			"AGENTS": "gno.land/r/" + ns + "/agents/v0",
			"ECHO":   "gno.land/r/" + ns + "/agents/echo/v0",
			"NAMES":  "gno.land/r/" + ns + "/agents/names/v0",
			"INFER":  "gno.land/r/" + ns + "/agents/inference/v0",
		} {
			env.Setenv(k, v)
		}
		// loadpkg only accepts directories under $WORK.
		return copyPackages(filepath.Join(root, "gno"), filepath.Join(env.WorkDir, "gno"))
	}
	p.Cmds = map[string]func(ts *testscript.TestScript, neg bool, args []string){
		"addkey":     addkeyCmd,
		"pubkey":     pubkeyCmd,
		"capture":    captureCmd,
		"gasline":    gaslineCmd,
		"storagemax": storagemaxCmd,
		"gasmax":     gasmaxCmd,
		"now":        nowCmd,
		"calc":       calcCmd,
		"eq":         eqCmd,
		"txcost":     txcostCmd,
		"sleep":      sleepCmd,
		"expand":     expandCmd,
		"ap2key":     ap2keyCmd,
		"ap2sign":    ap2signCmd,
	}
	require.NoError(t, integration.SetupGnolandTestscript(t, &p))
	testscript.Run(t, p)
}

// copyPackages copies src/{p,r,deps} without test files: their imports are not
// deployable and loadpkg would try to resolve them.
func copyPackages(src, dst string) error {
	for _, top := range []string{"p", "r", "deps"} {
		base := filepath.Join(src, top)
		err := filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(src, path)
			if d.IsDir() {
				return os.MkdirAll(filepath.Join(dst, rel), 0o755)
			}
			name := d.Name()
			if strings.HasSuffix(name, "_test.gno") || strings.HasSuffix(name, "_filetest.gno") {
				return nil
			}
			if !strings.HasSuffix(name, ".gno") && name != "gnomod.toml" {
				return nil
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(dst, rel), b, 0o644)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// addkey NAME creates a keybase key that has no on-chain account, as session
// keys require. Sets NAME_user_addr and NAME_pubkey.
func addkeyCmd(ts *testscript.TestScript, neg bool, args []string) {
	if len(args) != 1 {
		ts.Fatalf("usage: addkey NAME")
	}
	kb, err := keys.NewKeyBaseFromDir(ts.Getenv("GNOHOME"))
	ts.Check(err)
	entropy, err := bip39.NewEntropy(256)
	ts.Check(err)
	mnemonic, err := bip39.NewMnemonic(entropy)
	ts.Check(err)
	info, err := kb.CreateAccount(args[0], mnemonic, "", "", 0, 0)
	ts.Check(err)
	ts.Setenv(args[0]+"_user_addr", info.GetAddress().String())
	ts.Setenv(args[0]+"_pubkey", crypto.PubKeyToBech32(info.GetPubKey()))
}

// pubkey NAME sets NAME_pubkey from the keybase.
func pubkeyCmd(ts *testscript.TestScript, neg bool, args []string) {
	if len(args) != 1 {
		ts.Fatalf("usage: pubkey NAME")
	}
	kb, err := keys.NewKeyBaseFromDir(ts.Getenv("GNOHOME"))
	ts.Check(err)
	info, err := kb.GetByNameOrAddress(args[0])
	ts.Check(err)
	ts.Setenv(args[0]+"_pubkey", crypto.PubKeyToBech32(info.GetPubKey()))
}

// capture VAR REGEXP sets VAR to the first submatch of REGEXP in the last
// command's stdout.
func captureCmd(ts *testscript.TestScript, neg bool, args []string) {
	if len(args) != 2 {
		ts.Fatalf("usage: capture VAR REGEXP")
	}
	m := regexp.MustCompile(args[1]).FindStringSubmatch(ts.ReadFile("stdout"))
	if m == nil || len(m) < 2 {
		ts.Fatalf("capture %s: no match for %q", args[0], args[1])
	}
	ts.Setenv(args[0], m[1])
}

var (
	gasRe     = regexp.MustCompile(`GAS USED:\s+(\d+)`)
	storageRe = regexp.MustCompile(`STORAGE DELTA:\s+(-?\d+) bytes`)
	depositRe = regexp.MustCompile(`STORAGE FEE:\s+(\d+)ugnot`)
)

// gasline LABEL logs gas used, storage delta and storage fee of the last tx
// as a "GASLINE" log line.
func gaslineCmd(ts *testscript.TestScript, neg bool, args []string) {
	if len(args) != 1 {
		ts.Fatalf("usage: gasline LABEL")
	}
	out := ts.ReadFile("stdout")
	pick := func(re *regexp.Regexp) string {
		if m := re.FindStringSubmatch(out); m != nil {
			return m[1]
		}
		return "-"
	}
	gas := pick(gasRe)
	if _, err := strconv.Atoi(gas); err != nil {
		ts.Fatalf("gasline %s: no GAS USED in stdout", args[0])
	}
	ts.Logf("%s", fmt.Sprintf("GASLINE %s gas=%s storage=%s fee=%s", args[0], gas, pick(storageRe), pick(depositRe)))
}

// storagemax LABEL MAX logs the last tx's storage delta in bytes (negative
// for a refund) as a "STORAGE" log line and fails if it exceeds MAX or the tx
// reported none.
func storagemaxCmd(ts *testscript.TestScript, neg bool, args []string) {
	if len(args) != 2 {
		ts.Fatalf("usage: storagemax LABEL MAX")
	}
	limit, err := strconv.ParseInt(args[1], 10, 64)
	ts.Check(err)
	out := ts.ReadFile("stdout")
	if !gasRe.MatchString(out) {
		ts.Fatalf("storagemax %s: no GAS USED in stdout", args[0])
	}
	m := storageRe.FindStringSubmatch(out)
	if m == nil {
		ts.Fatalf("storagemax %s: no STORAGE DELTA in stdout", args[0])
	}
	delta, err := strconv.ParseInt(m[1], 10, 64)
	ts.Check(err)
	ts.Logf("STORAGE %s delta=%d max=%d", args[0], delta, limit)
	if delta > limit {
		ts.Fatalf("storagemax %s: delta %d > %d bytes", args[0], delta, limit)
	}
}

// gasmax LABEL MAX logs the last tx's gas used as a "GASMAX" log line and
// fails if it exceeds MAX.
func gasmaxCmd(ts *testscript.TestScript, neg bool, args []string) {
	if len(args) != 2 {
		ts.Fatalf("usage: gasmax LABEL MAX")
	}
	limit, err := strconv.ParseInt(args[1], 10, 64)
	ts.Check(err)
	m := gasRe.FindStringSubmatch(ts.ReadFile("stdout"))
	if m == nil {
		ts.Fatalf("gasmax %s: no GAS USED in stdout", args[0])
	}
	gas, err := strconv.ParseInt(m[1], 10, 64)
	ts.Check(err)
	ts.Logf("GASMAX %s gas=%d max=%d", args[0], gas, limit)
	if gas > limit {
		ts.Fatalf("gasmax %s: %d > %d gas", args[0], gas, limit)
	}
}

// now VAR [SECONDS] sets VAR to the current unix time plus SECONDS; block
// time on the in-memory node follows wall time.
func nowCmd(ts *testscript.TestScript, neg bool, args []string) {
	if len(args) < 1 || len(args) > 2 {
		ts.Fatalf("usage: now VAR [SECONDS]")
	}
	off := int64(0)
	if len(args) == 2 {
		n, err := strconv.ParseInt(args[1], 10, 64)
		ts.Check(err)
		off = n
	}
	ts.Setenv(args[0], strconv.FormatInt(time.Now().Unix()+off, 10))
}

// calc VAR N [+|- N]... sets VAR to the integer result.
func calcCmd(ts *testscript.TestScript, neg bool, args []string) {
	if len(args) < 2 || len(args)%2 != 0 {
		ts.Fatalf("usage: calc VAR N [+|- N]...")
	}
	parse := func(s string) int64 {
		n, err := strconv.ParseInt(s, 10, 64)
		ts.Check(err)
		return n
	}
	v := parse(args[1])
	for i := 2; i < len(args); i += 2 {
		switch args[i] {
		case "+":
			v += parse(args[i+1])
		case "-":
			v -= parse(args[i+1])
		default:
			ts.Fatalf("calc: bad operator %q", args[i])
		}
	}
	ts.Setenv(args[0], strconv.FormatInt(v, 10))
}

// eq A B fails unless A == B (negated with !).
func eqCmd(ts *testscript.TestScript, neg bool, args []string) {
	if len(args) != 2 {
		ts.Fatalf("usage: eq A B")
	}
	if (args[0] == args[1]) == neg {
		ts.Fatalf("eq: %q vs %q (neg=%v)", args[0], args[1], neg)
	}
}

var refundRe = regexp.MustCompile(`STORAGE REFUND:\s+(\d+)ugnot`)

// txcost VAR FEE sets VAR to what the last tx cost its signer: FEE plus the
// storage fee, minus any storage refund.
func txcostCmd(ts *testscript.TestScript, neg bool, args []string) {
	if len(args) != 2 {
		ts.Fatalf("usage: txcost VAR FEE")
	}
	out := ts.ReadFile("stdout")
	v, err := strconv.ParseInt(args[1], 10, 64)
	ts.Check(err)
	if m := depositRe.FindStringSubmatch(out); m != nil {
		n, _ := strconv.ParseInt(m[1], 10, 64)
		v += n
	}
	if m := refundRe.FindStringSubmatch(out); m != nil {
		n, _ := strconv.ParseInt(m[1], 10, 64)
		v -= n
	}
	ts.Setenv(args[0], strconv.FormatInt(v, 10))
}

// sleep DURATION pauses the script, e.g. to let block time pass an expiry.
func sleepCmd(ts *testscript.TestScript, neg bool, args []string) {
	if len(args) != 1 {
		ts.Fatalf("usage: sleep DURATION")
	}
	d, err := time.ParseDuration(args[0])
	ts.Check(err)
	time.Sleep(d)
}

// expand SRC DST writes SRC to DST with $VAR and ${VAR} replaced from the
// script environment.
func expandCmd(ts *testscript.TestScript, neg bool, args []string) {
	if len(args) != 2 {
		ts.Fatalf("usage: expand SRC DST")
	}
	out := os.Expand(ts.ReadFile(args[0]), ts.Getenv)
	ts.Check(os.WriteFile(ts.MkAbs(args[1]), []byte(out), 0o644))
}

// ap2Message mirrors bridge/internal/ap2.Payment.Message, the text behalf's
// AuthorizeAP2 verifies; TestAP2Golden pins both to the same vector.
func ap2Message(chainID, realm, gid, mandate, closed, payee, amount, paymentID, deadline, ref string) []byte {
	return []byte(strings.Join([]string{"behalf/ap2/v1", chainID, realm, gid, mandate, closed, payee, amount, paymentID, deadline, ref}, "\n"))
}

func ap2Key(seedHex string) (ed25519.PrivateKey, error) {
	seed, err := hex.DecodeString(seedHex)
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("bad ed25519 seed %q", seedHex)
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

// ap2key VAR SEED sets VAR to the hex ed25519 public key of the hex SEED.
func ap2keyCmd(ts *testscript.TestScript, neg bool, args []string) {
	if len(args) != 2 {
		ts.Fatalf("usage: ap2key VAR SEED")
	}
	k, err := ap2Key(args[1])
	ts.Check(err)
	ts.Setenv(args[0], hex.EncodeToString(k.Public().(ed25519.PublicKey)))
}

// ap2sign VAR SEED GID MANDATE CLOSED PAYEE AMOUNT PAYMENTID DEADLINE REF sets
// VAR to the hex AuthorizeAP2 attestation for chain tendermint_test and $BEHALF.
func ap2signCmd(ts *testscript.TestScript, neg bool, args []string) {
	if len(args) != 10 {
		ts.Fatalf("usage: ap2sign VAR SEED GID MANDATE CLOSED PAYEE AMOUNT PAYMENTID DEADLINE REF")
	}
	k, err := ap2Key(args[1])
	ts.Check(err)
	a := args[2:]
	msg := ap2Message("tendermint_test", ts.Getenv("BEHALF"), a[0], a[1], a[2], a[3], a[4], a[5], a[6], a[7])
	ts.Setenv(args[0], hex.EncodeToString(ed25519.Sign(k, msg)))
}

func TestAP2Golden(t *testing.T) {
	bz, err := os.ReadFile("../../bridge/internal/ap2/testdata/attestation-v1.json")
	require.NoError(t, err)
	var g struct {
		Seed, PublicKey, Message, Attestation string
		Payment                               struct {
			ChainID   string `json:"chainId"`
			Realm     string
			Grant     uint64
			Mandate   string
			Closed    string
			Payee     string
			Amount    int64
			PaymentID string `json:"paymentId"`
			Deadline  int64
			Ref       string
		}
	}
	require.NoError(t, json.Unmarshal(bz, &g))
	p := g.Payment
	msg := ap2Message(p.ChainID, p.Realm, strconv.FormatUint(p.Grant, 10), p.Mandate, p.Closed, p.Payee,
		strconv.FormatInt(p.Amount, 10), p.PaymentID, strconv.FormatInt(p.Deadline, 10), p.Ref)
	require.Equal(t, g.Message, string(msg))
	k, err := ap2Key(g.Seed)
	require.NoError(t, err)
	require.Equal(t, g.PublicKey, hex.EncodeToString(k.Public().(ed25519.PublicKey)))
	require.Equal(t, g.Attestation, hex.EncodeToString(ed25519.Sign(k, msg)))
}
