package session

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gnolang/gno/tm2/pkg/crypto"
	"github.com/gnolang/gno/tm2/pkg/crypto/bip39"
	"github.com/gnolang/gno/tm2/pkg/sdk/auth"
	"github.com/gnolang/gno/tm2/pkg/std"

	"behalf/bridge/internal/chain"
)

func TestSpendLimit(t *testing.T) {
	for _, tc := range []struct {
		z    Sizing
		want int64
		err  bool
	}{
		{Sizing{Authorizes: 1}, StorageAuthorize, false},
		{Sizing{Approvals: 1}, StorageApproval, false},
		{Sizing{AuthorizesAP2: 2, GasFee: 100_000}, 2 * (StorageAuthorizeAP2 + 100_000), false},
		{Sizing{AuthorizesAP2: -1, Calls: 2}, 0, true},
		{Sizing{Authorizes: 10, Approvals: 2, GasFee: 100_000}, 10*(StorageAuthorize+100_000) + 2*(StorageApproval+100_000), false},
		{Sizing{Calls: 3, CallBytes: 1000, GasFee: 100_000}, 3 * 200_000, false},
		{Sizing{Authorizes: 20, Approvals: 5, Calls: 20, CallBytes: 2000, GasFee: 100_000, MarginPct: 20},
			(20*(StorageAuthorize+100_000) + 5*(StorageApproval+100_000) + 20*300_000) * 120 / 100, false},
		{Sizing{Authorizes: 2, Approvals: 1, Calls: 1, GasFee: 100_000, AuthorizeFee: 25_000},
			2*(StorageAuthorize+25_000) + StorageApproval + 25_000 + 100_000, false},
		{Sizing{}, 0, true},
		{Sizing{Authorizes: -1, Calls: 2}, 0, true},
		{Sizing{Authorizes: 1, AuthorizeFee: -1}, 0, true},
		{Sizing{Authorizes: 1, MarginPct: -5}, 0, true},
	} {
		got, err := tc.z.SpendLimit()
		if (err != nil) != tc.err || got != tc.want {
			t.Errorf("%+v: %d, %v; want %d", tc.z, got, err, tc.want)
		}
	}
}

// fakeChain keeps one master's sessions and applies create/revoke msgs like
// the auth module (including its own limit check).
type fakeChain struct {
	now      time.Time
	sessions []chain.Session
	sent     []std.Msg
}

func (f *fakeChain) Sessions(context.Context, crypto.Address) ([]chain.Session, error) {
	return append([]chain.Session(nil), f.sessions...), nil
}

func (f *fakeChain) BlockTime(context.Context) (time.Time, error) { return f.now, nil }

func (f *fakeChain) Broadcast(_ context.Context, _ chain.Signer, _ chain.TxOpts, msgs ...std.Msg) ([]byte, string, error) {
	f.sent = append(f.sent, msgs...)
	for _, m := range msgs {
		switch m := m.(type) {
		case auth.MsgCreateSession:
			if len(f.sessions) >= MaxSessions {
				return nil, "h", &chain.TxError{Phase: "deliver", Log: "too many sessions: count=16, max=16", Err: errors.New("session limit")}
			}
			f.sessions = append(f.sessions, chain.Session{Address: m.SessionKey.Address(), PubKey: m.SessionKey,
				ExpiresAt: m.ExpiresAt, AllowPaths: m.AllowPaths, SpendLimit: m.SpendLimit})
		case auth.MsgRevokeSession:
			for i, s := range f.sessions {
				if s.Address == m.SessionKey.Address() {
					f.sessions = append(f.sessions[:i], f.sessions[i+1:]...)
				}
			}
		}
	}
	return nil, "h", nil
}

func master(*testing.T) chain.Signer {
	e, _ := bip39.NewEntropy(256)
	m, _ := bip39.NewMnemonic(e)
	s, err := chain.MnemonicSigner(m)
	if err != nil {
		panic(err)
	}
	return s
}

func request(dir, name string) Request {
	return Request{Name: name, ChainID: "dev", Namespace: "g1ns", TTL: time.Hour, SpendLimit: 1_000_000, Out: filepath.Join(dir, name+".json")}
}

func TestCreateWritesKeyAndRegisters(t *testing.T) {
	f := &fakeChain{now: time.Unix(1_800_000_000, 0)}
	ms := master(t)
	dir := t.TempDir()
	kf, err := Create(context.Background(), f, ms, request(dir, "agent"))
	if err != nil {
		t.Fatal(err)
	}
	msg := f.sent[0].(auth.MsgCreateSession)
	if msg.Creator != ms.Caller() || msg.SessionKey.Address().String() != kf.Address ||
		msg.ExpiresAt != f.now.Add(time.Hour).Unix() || len(msg.AllowPaths) != 1 || msg.AllowPaths[0] != "vm/exec:gno.land/r/g1ns" ||
		msg.SpendLimit.String() != "1000000ugnot" {
		t.Fatalf("msg %+v", msg)
	}
	fi, err := os.Stat(filepath.Join(dir, "agent.json"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("key file %v %v", fi, err)
	}
	back, err := ReadKeyFile(filepath.Join(dir, "agent.json"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := back.Signer()
	if err != nil || s.Key().String() != kf.Address || s.Caller() != ms.Caller() || !s.IsSession() {
		t.Fatalf("signer %v %v", s, err)
	}
	if _, err := Create(context.Background(), f, ms, request(dir, "agent")); err == nil || !strings.Contains(err.Error(), "exists") {
		t.Fatalf("overwrite: %v", err)
	}
	if _, err := Create(context.Background(), f, s, request(dir, "nested")); err == nil {
		t.Fatal("session key created a session")
	}
	os.Chmod(filepath.Join(dir, "agent.json"), 0o644)
	if _, err := ReadKeyFile(filepath.Join(dir, "agent.json")); err == nil {
		t.Fatal("world-readable key file accepted")
	}
}

// Review focus #5: the 17th session fails before any tx, naming what to
// revoke (expired ones first).
func TestCreateRefusesSeventeenth(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	f := &fakeChain{now: now}
	ms := master(t)
	dir := t.TempDir()
	for i := 0; i < MaxSessions; i++ {
		if _, err := Create(context.Background(), f, ms, request(dir, "a"+string(rune('a'+i)))); err != nil {
			t.Fatalf("session %d: %v", i+1, err)
		}
	}
	// Two of them have expired since.
	f.sessions[3].ExpiresAt = now.Add(-time.Minute).Unix()
	f.sessions[9].ExpiresAt = now.Add(-time.Hour).Unix()
	sent := len(f.sent)
	_, err := Create(context.Background(), f, ms, request(dir, "seventeenth"))
	var le *LimitError
	if !errors.As(err, &le) || len(f.sent) != sent {
		t.Fatalf("got %v, %d msgs sent", err, len(f.sent)-sent)
	}
	if _, err := os.Stat(filepath.Join(dir, "seventeenth.json")); !os.IsNotExist(err) {
		t.Fatalf("key file left behind: %v", err)
	}
	msg := err.Error()
	first := "behalfd session revoke -address " + f.sessions[9].Address.String() + "   # expired"
	second := "behalfd session revoke -address " + f.sessions[3].Address.String() + "   # expired"
	if !strings.Contains(msg, "has 16 sessions") || !strings.Contains(msg, "expired sessions count") ||
		!strings.Contains(msg, first) || strings.Index(msg, first) > strings.Index(msg, second) {
		t.Fatalf("message:\n%s", msg)
	}
	// After a revoke there is room again.
	if err := Revoke(context.Background(), f, ms, f.sessions[9].Address, chain.TxOpts{}); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(context.Background(), f, ms, request(dir, "seventeenth")); err != nil {
		t.Fatal(err)
	}
}

// A session created elsewhere between the check and the tx: the chain's
// refusal is reported the same way, and the unused key file is removed.
func TestCreateChainLimitRace(t *testing.T) {
	f := &fakeChain{now: time.Unix(1_800_000_000, 0)}
	ms := master(t)
	dir := t.TempDir()
	for i := 0; i < MaxSessions-1; i++ {
		if _, err := Create(context.Background(), f, ms, request(dir, "a"+string(rune('a'+i)))); err != nil {
			t.Fatal(err)
		}
	}
	race := &racingChain{fakeChain: f}
	_, err := Create(context.Background(), race, ms, request(dir, "late"))
	var le *LimitError
	if !errors.As(err, &le) || len(le.Sessions) != MaxSessions {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "late.json")); !os.IsNotExist(err) {
		t.Fatalf("key file left behind: %v", err)
	}
}

type racingChain struct{ *fakeChain }

func (r *racingChain) Broadcast(ctx context.Context, s chain.Signer, o chain.TxOpts, msgs ...std.Msg) ([]byte, string, error) {
	other := master(nil)
	pub, _ := other.PubKey()
	r.fakeChain.sessions = append(r.fakeChain.sessions, chain.Session{Address: pub.Address(), PubKey: pub})
	return r.fakeChain.Broadcast(ctx, s, o, msgs...)
}

func TestRevokeUnknown(t *testing.T) {
	f := &fakeChain{now: time.Now()}
	if err := Revoke(context.Background(), f, master(t), master(t).Key(), chain.TxOpts{}); err == nil || !strings.Contains(err.Error(), "is not a session") {
		t.Fatalf("got %v", err)
	}
}

func TestParseSessions(t *testing.T) {
	data := `[{"@type":"/gno.SessionAccount","BaseSessionAccount":{"BaseAccount":{"address":"g12573mg0ckcxnsw6uc8vf8hstj4wzm32kng3ptn","coins":"",
"public_key":{"@type":"/tm.PubKeySecp256k1","value":"A5NeM15BQ1oA4UTAObOozblvoVb7A+NXWc9UVDWzmRAQ"},"account_number":"61","sequence":"9"},
"master_address":"g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5","expires_at":"1796745201","spend_limit":"40000000ugnot","spend_used":"11884400ugnot","spend_reset":"1796140401"},
"allow_paths":["vm/exec:gno.land/r/g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5"]}]`
	ss, err := chain.ParseSessions([]byte(data))
	if err != nil || len(ss) != 1 {
		t.Fatal(ss, err)
	}
	s := ss[0]
	if s.Address.String() != "g12573mg0ckcxnsw6uc8vf8hstj4wzm32kng3ptn" || s.PubKey.Address() != s.Address ||
		s.Master.String() != "g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5" || s.ExpiresAt != 1796745201 || s.Sequence != 9 ||
		s.SpendUsed.AmountOf("ugnot") != 11884400 || s.SpendLimit.AmountOf("ugnot") != 40000000 || len(s.AllowPaths) != 1 ||
		!s.Expired(time.Unix(1796745201, 0)) || s.Expired(time.Unix(1796745200, 0)) {
		t.Fatalf("%+v", s)
	}
	if ss, err := chain.ParseSessions([]byte("null")); err != nil || ss != nil {
		t.Fatal(ss, err)
	}
}

func TestReadSecretFileRefusesOpenMode(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s")
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadSecretFile(p); err == nil {
		t.Fatal("0644 accepted")
	}
	os.Chmod(p, 0o600)
	if bz, err := ReadSecretFile(p); err != nil || string(bz) != "x" {
		t.Fatalf("%q, %v", bz, err)
	}
}

// createFor broadcasts master's MsgCreateSession for a prepared key, with
// edit applied to the msg.
func createFor(t *testing.T, f *fakeChain, ms chain.Signer, kf *KeyFile, edit func(*auth.MsgCreateSession)) {
	t.Helper()
	pub, err := crypto.PubKeyFromBech32(kf.PubKey)
	if err != nil {
		t.Fatal(err)
	}
	limit, _ := std.ParseCoins(kf.SpendLimit)
	msg := auth.MsgCreateSession{Creator: ms.Caller(), SessionKey: pub, ExpiresAt: kf.ExpiresAt, AllowPaths: kf.AllowPaths, SpendLimit: limit}
	if edit != nil {
		edit(&msg)
	}
	if _, _, err := f.Broadcast(context.Background(), ms, chain.TxOpts{}, msg); err != nil {
		t.Fatal(err)
	}
}

func TestPrepareCommit(t *testing.T) {
	f := &fakeChain{now: time.Unix(1_800_000_000, 0)}
	ms := master(t)
	dir := t.TempDir()
	out := filepath.Join(dir, "agent.json")
	req := Request{Name: "agent", ChainID: "dev", Namespace: "g1ns", ExpiresAt: f.now.Add(time.Hour).Unix(), SpendLimit: 1_000_000, Out: out}
	kf, err := Prepare(context.Background(), f, ms.Caller(), req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("prepare wrote %s: %v", out, err)
	}
	fi, err := os.Stat(PendingPath(out, kf.Address))
	if err != nil || fi.Mode().Perm() != 0o600 || kf.ExpiresAt != req.ExpiresAt || kf.Master != ms.Caller().String() || len(f.sent) != 0 {
		t.Fatalf("pending %v %v %+v", fi, err, kf)
	}
	addr, _ := crypto.AddressFromBech32(kf.Address)
	if _, err := Commit(context.Background(), f, out, addr); !errors.Is(err, ErrNotOnChain) {
		t.Fatalf("commit before the tx: %v", err)
	}
	createFor(t, f, ms, kf, nil)
	got, err := Commit(context.Background(), f, out, addr)
	if err != nil || got.Address != kf.Address {
		t.Fatalf("commit: %v %v", got, err)
	}
	back, err := ReadKeyFile(out)
	if err != nil || back.Mnemonic != kf.Mnemonic {
		t.Fatalf("key file: %v", err)
	}
	if _, err := os.Stat(PendingPath(out, kf.Address)); !os.IsNotExist(err) {
		t.Fatalf("pending left: %v", err)
	}
	if _, err := Commit(context.Background(), f, out, addr); !errors.Is(err, ErrNoPending) {
		t.Fatalf("second commit: %v", err)
	}
}

// Review focus #2: a session for the prepared key whose terms differ from
// the prepared ones never binds the key.
func TestCommitRefusesOtherTerms(t *testing.T) {
	for name, edit := range map[string]func(*auth.MsgCreateSession){
		"allowPaths": func(m *auth.MsgCreateSession) { m.AllowPaths = []string{"vm/exec:gno.land/r/other"} },
		"anyPath":    func(m *auth.MsgCreateSession) { m.AllowPaths = nil },
		"expiresAt":  func(m *auth.MsgCreateSession) { m.ExpiresAt++ },
		"spendLimit": func(m *auth.MsgCreateSession) { m.SpendLimit = std.Coins{std.NewCoin("ugnot", 2_000_000)} },
	} {
		t.Run(name, func(t *testing.T) {
			f := &fakeChain{now: time.Unix(1_800_000_000, 0)}
			ms := master(t)
			out := filepath.Join(t.TempDir(), "agent.json")
			kf, err := Prepare(context.Background(), f, ms.Caller(), Request{Name: "agent", Namespace: "g1ns", TTL: time.Hour, SpendLimit: 1_000_000, Out: out})
			if err != nil {
				t.Fatal(err)
			}
			createFor(t, f, ms, kf, edit)
			addr, _ := crypto.AddressFromBech32(kf.Address)
			if _, err := Commit(context.Background(), f, out, addr); !errors.Is(err, ErrNotOnChain) {
				t.Fatalf("got %v", err)
			}
			if _, err := os.Stat(out); !os.IsNotExist(err) {
				t.Fatalf("key file written: %v", err)
			}
		})
	}
}

func TestPrepareRefusesBadTerms(t *testing.T) {
	f := &fakeChain{now: time.Unix(1_800_000_000, 0)}
	ms := master(t)
	out := filepath.Join(t.TempDir(), "agent.json")
	day := int64(86400)
	for name, req := range map[string]Request{
		"both":      {TTL: time.Hour, ExpiresAt: f.now.Unix() + day},
		"neither":   {},
		"past":      {ExpiresAt: f.now.Unix()},
		"tooLong":   {ExpiresAt: f.now.Unix() + 91*day, MaxTTL: 90 * 24 * time.Hour},
		"ttlLong":   {TTL: 91 * 24 * time.Hour, MaxTTL: 90 * 24 * time.Hour},
		"noLimit":   {TTL: time.Hour, SpendLimit: -1},
		"namespace": {TTL: time.Hour, Namespace: "a/b"},
	} {
		if req.Namespace == "" {
			req.Namespace = "g1ns"
		}
		if req.SpendLimit == 0 {
			req.SpendLimit = 1
		}
		req.Out = out
		if _, err := Prepare(context.Background(), f, ms.Caller(), req); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := Prepare(context.Background(), f, ms.Caller(), Request{Namespace: "g1ns", ExpiresAt: f.now.Unix() + 90*day, MaxTTL: 90 * 24 * time.Hour, SpendLimit: 1, Out: out}); err != nil {
		t.Fatalf("90 days: %v", err)
	}
}

func TestCommitRefusesExpiredSession(t *testing.T) {
	f := &fakeChain{now: time.Unix(1_800_000_000, 0)}
	ms := master(t)
	out := filepath.Join(t.TempDir(), "agent.json")
	kf, err := Prepare(context.Background(), f, ms.Caller(), Request{Name: "agent", Namespace: "g1ns", TTL: time.Hour, SpendLimit: 1, Out: out})
	if err != nil {
		t.Fatal(err)
	}
	createFor(t, f, ms, kf, nil)
	f.now = time.Unix(kf.ExpiresAt, 0)
	addr, _ := crypto.AddressFromBech32(kf.Address)
	if _, err := Commit(context.Background(), f, out, addr); !errors.Is(err, ErrNotOnChain) {
		t.Fatalf("expired session committed: %v", err)
	}
}
