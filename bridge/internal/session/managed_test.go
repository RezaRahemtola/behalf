package session

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gnolang/gno/tm2/pkg/crypto"
	"github.com/gnolang/gno/tm2/pkg/sdk/auth"
	"github.com/gnolang/gno/tm2/pkg/std"

	"behalf/bridge/internal/chain"
)

// multiChain keeps the sessions of every master.
type multiChain struct {
	now      time.Time
	sessions map[crypto.Address][]chain.Session
}

func (c *multiChain) Sessions(_ context.Context, m crypto.Address) ([]chain.Session, error) {
	return append([]chain.Session(nil), c.sessions[m]...), nil
}

func (c *multiChain) BlockTime(context.Context) (time.Time, error) { return c.now, nil }

func (c *multiChain) Broadcast(context.Context, chain.Signer, chain.TxOpts, ...std.Msg) ([]byte, string, error) {
	return nil, "", errors.New("not used")
}

// sign stands in for the owner's wallet: MsgCreateSession for p as master.
func (c *multiChain) sign(t *testing.T, master crypto.Address, p *Prepared, edit func(*auth.MsgCreateSession)) {
	t.Helper()
	limit, _ := std.ParseCoins(p.SpendLimit)
	m := auth.MsgCreateSession{Creator: master, SessionKey: p.PubKey, ExpiresAt: p.ExpiresAt, AllowPaths: p.AllowPaths, SpendLimit: limit}
	if edit != nil {
		edit(&m)
	}
	c.sessions[master] = append(c.sessions[master], chain.Session{Address: m.SessionKey.Address(), PubKey: m.SessionKey, Master: master,
		ExpiresAt: m.ExpiresAt, AllowPaths: m.AllowPaths, SpendLimit: m.SpendLimit})
}

func (c *multiChain) revoke(master crypto.Address, addr string) {
	ss := c.sessions[master]
	for i, s := range ss {
		if s.Address.String() == addr {
			c.sessions[master] = append(ss[:i:i], ss[i+1:]...)
			return
		}
	}
}

type bindLog struct {
	binds map[string]chain.Signer
	log   []string // bound key per call, "" for an unbind
}

func newManager(t *testing.T, c Chain, dir string) (*Manager, *bindLog) {
	t.Helper()
	b := &bindLog{binds: map[string]chain.Signer{}}
	m, err := NewManager(ManagerConfig{
		Chain: c, ChainID: "dev", Namespace: "g1ns", SpendLimit: 3_000_000,
		Agents: []ManagedAgent{{Name: "bridge-agent", Label: "Bridge agent", File: filepath.Join(dir, "bridge-agent.json")}},
		Bind: func(n string, s, _ chain.Signer) error {
			b.binds[n] = s
			k := ""
			if !s.Key().IsZero() {
				k = s.Key().String()
			}
			b.log = append(b.log, k)
			return nil
		},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return m, b
}

func addrOf(t *testing.T, s string) crypto.Address {
	a, err := crypto.AddressFromBech32(s)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// bindTo prepares, signs and commits the agent for owner.
func bindTo(t *testing.T, m *Manager, c *multiChain, owner crypto.Address) *Prepared {
	t.Helper()
	ctx := context.Background()
	p, err := m.Prepare(ctx, "bridge-agent", owner, c.now.Add(24*time.Hour).Unix(), 0, "", "")
	if err != nil {
		t.Fatal(err)
	}
	c.sign(t, owner, p, nil)
	if _, err := m.Commit(ctx, "bridge-agent", addrOf(t, p.Address)); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestManagedBindAndRestart(t *testing.T) {
	c := &multiChain{now: time.Unix(1_800_000_000, 0), sessions: map[crypto.Address][]chain.Session{}}
	dir := t.TempDir()
	m, b := newManager(t, c, dir)
	if ag := m.Agents(""); len(ag) != 1 || ag[0].Bound || ag[0].Label != "Bridge agent" {
		t.Fatalf("%+v", ag)
	}
	if _, ok, _ := m.Signer("bridge-agent"); ok {
		t.Fatal("unbound agent has a signer")
	}
	if _, err := m.Prepare(context.Background(), "other", master(t).Caller(), 0, time.Hour, "", ""); !errors.Is(err, ErrUnknownAgent) {
		t.Fatalf("unknown agent: %v", err)
	}
	owner := master(t).Caller()
	p := bindTo(t, m, c, owner)
	if p.AllowPaths[0] != "vm/exec:gno.land/r/g1ns" || p.SpendLimit != "3000000ugnot" || p.Master != owner.String() {
		t.Fatalf("%+v", p)
	}
	s := b.binds["bridge-agent"]
	if s.Key().String() != p.Address || s.Caller() != owner || !s.IsSession() || !m.Managed(p.Address) {
		t.Fatalf("bound %v", s)
	}
	ag := m.Agents("")[0]
	if !ag.Bound || ag.Address != p.Address || ag.Master != owner.String() || ag.ExpiresAt != p.ExpiresAt {
		t.Fatalf("%+v", ag)
	}
	if fi, err := os.Stat(filepath.Join(dir, "bridge-agent.json")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("key file %v %v", fi, err)
	}
	// Committing the bound key again is a no-op.
	if _, err := m.Commit(context.Background(), "bridge-agent", addrOf(t, p.Address)); err != nil {
		t.Fatal(err)
	}
	// A restart binds the key file.
	m2, _ := newManager(t, c, dir)
	if s, ok, err := m2.Signer("bridge-agent"); !ok || err != nil || s.Key().String() != p.Address || s.Caller() != owner {
		t.Fatalf("restart: %v %v %v", s, ok, err)
	}
}

// Review focus #2: nobody can rebind an agent while its owner's session is
// live; after that owner revokes (or the session expires), anyone can.
func TestManagedRebind(t *testing.T) {
	ctx := context.Background()
	c := &multiChain{now: time.Unix(1_800_000_000, 0), sessions: map[crypto.Address][]chain.Session{}}
	m, b := newManager(t, c, t.TempDir())
	alice, mallory := master(t).Caller(), master(t).Caller()
	// mallory prepares while the agent is free, and signs later.
	early, err := m.Prepare(ctx, "bridge-agent", mallory, c.now.Add(time.Hour).Unix(), 0, "", "")
	if err != nil {
		t.Fatal(err)
	}
	pa := bindTo(t, m, c, alice)

	var be *BoundError
	if _, err := m.Prepare(ctx, "bridge-agent", mallory, 0, time.Hour, "", ""); !errors.As(err, &be) || be.Master != alice.String() ||
		err.Error() != "bound to "+alice.String()+"; its owner must revoke first" {
		t.Fatalf("prepare while bound: %v", err)
	}
	c.sign(t, mallory, early, nil)
	if _, err := m.Commit(ctx, "bridge-agent", addrOf(t, early.Address)); !errors.As(err, &be) {
		t.Fatalf("commit while bound: %v", err)
	}
	// Even alice must revoke before a new key.
	if _, err := m.Prepare(ctx, "bridge-agent", alice, 0, time.Hour, "", ""); !errors.As(err, &be) {
		t.Fatalf("owner prepare while bound: %v", err)
	}
	if b.binds["bridge-agent"].Key().String() != pa.Address {
		t.Fatal("binding changed")
	}

	c.revoke(alice, pa.Address)
	if _, err := m.Commit(ctx, "bridge-agent", addrOf(t, early.Address)); err != nil {
		t.Fatalf("commit after revoke: %v", err)
	}
	if s := b.binds["bridge-agent"]; s.Key().String() != early.Address || s.Caller() != mallory || m.Managed(pa.Address) {
		t.Fatalf("rebound %v", s)
	}

	// Expiry frees it too.
	c.now = time.Unix(early.ExpiresAt, 0)
	if _, err := m.Prepare(ctx, "bridge-agent", alice, c.now.Add(time.Hour).Unix(), 0, "", ""); err != nil {
		t.Fatalf("prepare after expiry: %v", err)
	}
}

func pendingCount(t *testing.T, dir string) int {
	paths, _ := filepath.Glob(filepath.Join(PendingDir(filepath.Join(dir, "bridge-agent.json")), "*.json"))
	return len(paths)
}

// Prepare abuse: whoever floods prepare (any masters, the owner's
// included, from any IPs) is refused past the per-IP and per-agent caps;
// nothing is kept per master, so the owner is never locked out by name, and
// the owner's waiting key is never dropped.
func TestManagedPrepareFlood(t *testing.T) {
	ctx := context.Background()
	c := &multiChain{now: time.Unix(1_800_000_000, 0), sessions: map[crypto.Address][]chain.Session{}}
	dir := t.TempDir()
	m, b := newManager(t, c, dir)
	owner := master(t).Caller()
	// One IP naming the owner as master: capped at 4 keys for that IP.
	n := 0
	for ; n < 10; n++ {
		if _, err := m.Prepare(ctx, "bridge-agent", owner, 0, time.Hour, "198.51.100.9", ""); err != nil {
			if !errors.Is(err, ErrBusy) {
				t.Fatal(err)
			}
			break
		}
	}
	if n != 4 {
		t.Fatalf("one IP prepared %d keys", n)
	}
	// The owner, from their own IP, still gets a key.
	mine, err := m.Prepare(ctx, "bridge-agent", owner, c.now.Add(time.Hour).Unix(), 0, "203.0.113.1", "")
	if err != nil {
		t.Fatalf("owner locked out: %v", err)
	}
	// Many IPs: capped at 16 waiting keys for the agent.
	for i := 0; i < 40; i++ {
		_, err := m.Prepare(ctx, "bridge-agent", master(t).Caller(), 0, time.Hour, "10.0.0."+string(rune('a'+i)), "")
		if err != nil && !errors.Is(err, ErrBusy) {
			t.Fatal(err)
		}
	}
	if got := pendingCount(t, dir); got != 16 {
		t.Fatalf("%d pending keys", got)
	}
	if _, err := os.Stat(PendingPath(filepath.Join(dir, "bridge-agent.json"), mine.Address)); err != nil {
		t.Fatalf("owner's key dropped: %v", err)
	}
	c.sign(t, owner, mine, nil)
	if _, err := m.Commit(ctx, "bridge-agent", addrOf(t, mine.Address)); err != nil {
		t.Fatal(err)
	}
	if b.binds["bridge-agent"].Key().String() != mine.Address {
		t.Fatal("not bound to the owner's key")
	}
}

// A key its owner signed is bound at the next prepare even if the app never
// committed it, whatever its age; unsigned keys past PendingTTL go.
func TestManagedSweep(t *testing.T) {
	ctx := context.Background()
	c := &multiChain{now: time.Unix(1_800_000_000, 0), sessions: map[crypto.Address][]chain.Session{}}
	dir := t.TempDir()
	m, b := newManager(t, c, dir)
	m.cfg.PendingTTL = time.Nanosecond
	stale, err := m.Prepare(ctx, "bridge-agent", master(t).Caller(), 0, time.Hour, "", "")
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Millisecond)
	alice := master(t).Caller()
	signed, err := m.Prepare(ctx, "bridge-agent", alice, 0, time.Hour, "", "")
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "bridge-agent.json")
	if _, err := os.Stat(PendingPath(out, stale.Address)); !os.IsNotExist(err) {
		t.Fatalf("stale unsigned key kept: %v", err)
	}
	c.sign(t, alice, signed, nil)
	time.Sleep(time.Millisecond)
	var be *BoundError
	if _, err := m.Prepare(ctx, "bridge-agent", master(t).Caller(), 0, time.Hour, "", ""); !errors.As(err, &be) || be.Master != alice.String() {
		t.Fatalf("prepare after alice signed: %v", err)
	}
	if s := b.binds["bridge-agent"]; s.Key().String() != signed.Address || s.Caller() != alice {
		t.Fatalf("bound %v", s)
	}
	if kf, err := ReadKeyFile(out); err != nil || kf.Address != signed.Address {
		t.Fatalf("key file %v %v", kf, err)
	}
}

// A master's other signed waiting keys go once one binds; another
// master's stay.
func TestManagedBindDropsMastersSpareKeys(t *testing.T) {
	ctx := context.Background()
	c := &multiChain{now: time.Unix(1_800_000_000, 0), sessions: map[crypto.Address][]chain.Session{}}
	dir := t.TempDir()
	m, _ := newManager(t, c, dir)
	alice, bob := master(t).Caller(), master(t).Caller()
	var keys []*Prepared
	for _, who := range []crypto.Address{alice, alice, bob} {
		p, err := m.Prepare(ctx, "bridge-agent", who, 0, time.Hour, "", "")
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, p)
	}
	for i, who := range []crypto.Address{alice, alice, bob} {
		c.sign(t, who, keys[i], nil)
	}
	if _, err := m.Commit(ctx, "bridge-agent", addrOf(t, keys[0].Address)); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "bridge-agent.json")
	if _, err := os.Stat(PendingPath(out, keys[1].Address)); !os.IsNotExist(err) {
		t.Fatalf("alice's spare signed key kept: %v", err)
	}
	if _, err := os.Stat(PendingPath(out, keys[2].Address)); err != nil {
		t.Fatalf("bob's key dropped: %v", err)
	}
}

// A key file that can't be written undoes the bind.
func TestManagedBindRollsBack(t *testing.T) {
	ctx := context.Background()
	c := &multiChain{now: time.Unix(1_800_000_000, 0), sessions: map[crypto.Address][]chain.Session{}}
	dir := t.TempDir()
	m, b := newManager(t, c, dir)
	owner := master(t).Caller()
	p, err := m.Prepare(ctx, "bridge-agent", owner, 0, time.Hour, "", "")
	if err != nil {
		t.Fatal(err)
	}
	c.sign(t, owner, p, nil)
	os.Chmod(dir, 0o500)
	defer os.Chmod(dir, 0o700)
	if _, err := m.Commit(ctx, "bridge-agent", addrOf(t, p.Address)); err == nil {
		t.Fatal("bound without a key file")
	}
	if len(b.log) != 2 || b.log[0] != p.Address || b.log[1] != "" || m.Managed(p.Address) {
		t.Fatalf("binds %v", b.log)
	}
}

func TestUnbind(t *testing.T) {
	c := &multiChain{now: time.Unix(1_800_000_000, 0), sessions: map[crypto.Address][]chain.Session{}}
	dir := t.TempDir()
	m, _ := newManager(t, c, dir)
	bindTo(t, m, c, master(t).Caller())
	if _, err := m.Prepare(context.Background(), "bridge-agent", master(t).Caller(), 0, time.Hour, "", ""); err == nil {
		t.Fatal("prepared while bound")
	}
	c.sessions = map[crypto.Address][]chain.Session{}
	if _, err := m.Prepare(context.Background(), "bridge-agent", master(t).Caller(), 0, time.Hour, "", ""); err != nil {
		t.Fatal(err)
	}
	removed, err := Unbind(m.cfg.Agents[0])
	if err != nil || len(removed) != 2 {
		t.Fatalf("%v %v", removed, err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("left %v", entries)
	}
}

// A directory sync failure after the rename keeps the bind: the key file
// is already the new key.
func TestManagedBindSyncFailureKeepsBind(t *testing.T) {
	ctx := context.Background()
	c := &multiChain{now: time.Unix(1_800_000_000, 0), sessions: map[crypto.Address][]chain.Session{}}
	dir := t.TempDir()
	m, b := newManager(t, c, dir)
	orig := syncDir
	syncDir = func(string) error { return errors.New("sync failed") }
	defer func() { syncDir = orig }()
	owner := master(t).Caller()
	p, err := m.Prepare(ctx, "bridge-agent", owner, 0, time.Hour, "", "")
	if err != nil {
		t.Fatal(err)
	}
	c.sign(t, owner, p, nil)
	if _, err := m.Commit(ctx, "bridge-agent", addrOf(t, p.Address)); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if len(b.log) != 1 || b.log[0] != p.Address || !m.Managed(p.Address) {
		t.Fatalf("binds %v", b.log)
	}
	kf, err := ReadKeyFile(filepath.Join(dir, "bridge-agent.json"))
	if err != nil || kf.Address != p.Address {
		t.Fatalf("key file %v %v", kf, err)
	}
}

// replaces drops only the caller's own unsigned key of the same master.
func TestManagedPrepareReplaces(t *testing.T) {
	ctx := context.Background()
	c := &multiChain{now: time.Unix(1_800_000_000, 0), sessions: map[crypto.Address][]chain.Session{}}
	dir := t.TempDir()
	m, _ := newManager(t, c, dir)
	out := filepath.Join(dir, "bridge-agent.json")
	alice, bob := master(t).Caller(), master(t).Caller()
	const ip = "203.0.113.5"
	a1, err := m.Prepare(ctx, "bridge-agent", alice, 0, time.Hour, ip, "")
	if err != nil {
		t.Fatal(err)
	}
	b1, err := m.Prepare(ctx, "bridge-agent", bob, 0, time.Hour, ip, "")
	if err != nil {
		t.Fatal(err)
	}
	other, err := m.Prepare(ctx, "bridge-agent", alice, 0, time.Hour, "198.51.100.1", "")
	if err != nil {
		t.Fatal(err)
	}
	exists := func(p *Prepared) bool { _, err := os.Stat(PendingPath(out, p.Address)); return err == nil }
	// Another master's key, another requester's key: kept.
	if _, err := m.Prepare(ctx, "bridge-agent", alice, 0, time.Hour, ip, b1.Address); err != nil || !exists(b1) {
		t.Fatalf("bob's key: %v %v", err, exists(b1))
	}
	if _, err := m.Prepare(ctx, "bridge-agent", alice, 0, time.Hour, ip, other.Address); err != nil || !exists(other) {
		t.Fatalf("other requester's key: %v %v", err, exists(other))
	}
	// A signed key is never dropped by a redraw: the sweep binds it.
	c.sign(t, alice, a1, nil)
	var be *BoundError
	if _, err := m.Prepare(ctx, "bridge-agent", alice, 0, time.Hour, ip, a1.Address); !errors.As(err, &be) || !m.Managed(a1.Address) {
		t.Fatalf("signed key: %v", err)
	}
}

// Redraws naming the superseded key never reach the per-IP cap.
func TestManagedPrepareRedrawsUnderCap(t *testing.T) {
	ctx := context.Background()
	c := &multiChain{now: time.Unix(1_800_000_000, 0), sessions: map[crypto.Address][]chain.Session{}}
	m, _ := newManager(t, c, t.TempDir())
	owner := master(t).Caller()
	prev := ""
	for i := 0; i < 10; i++ {
		p, err := m.Prepare(ctx, "bridge-agent", owner, 0, time.Hour, "203.0.113.5", prev)
		if err != nil {
			t.Fatalf("redraw %d: %v", i, err)
		}
		prev = p.Address
	}
}

// A demo owner may bind the agent past MaxTTL; its key's spend limit grows
// with each MaxTTL it lasts. Anyone else stays within MaxTTL.
func TestManagedOwnerMaxTTL(t *testing.T) {
	c := &multiChain{now: time.Unix(1_800_000_000, 0), sessions: map[crypto.Address][]chain.Session{}}
	owner := master(t).Caller()
	m, err := NewManager(ManagerConfig{
		Chain: c, ChainID: "dev", Namespace: "g1ns", SpendLimit: 3_000_000,
		Agents: []ManagedAgent{{Name: "bridge-agent", File: filepath.Join(t.TempDir(), "bridge-agent.json"),
			OwnerMaxTTL: 14 * 24 * time.Hour, Owners: []string{owner.String()}}},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	if ag := m.Agents("")[0]; ag.MaxTTLSeconds != 86400 || ag.OwnerMaxTTLSeconds != 14*86400 || ag.Owners[0] != owner.String() {
		t.Fatalf("%+v", ag)
	}
	ctx := context.Background()
	long := c.now.Add(10*24*time.Hour + time.Hour).Unix()
	other := addrOf(t, "g1jg8mtutu9khhfwc4nxmuhcpftf0pajdhfvsqf5")
	if _, err := m.Prepare(ctx, "bridge-agent", other, long, 0, "", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("other master past MaxTTL: %v", err)
	}
	if _, err := m.Prepare(ctx, "bridge-agent", owner, c.now.Add(15*24*time.Hour).Unix(), 0, "", ""); !errors.Is(err, ErrInvalid) {
		t.Fatalf("owner past OwnerMaxTTL: %v", err)
	}
	p, err := m.Prepare(ctx, "bridge-agent", owner, long, 0, "", "")
	if err != nil || p.ExpiresAt != long || p.SpendLimit != "33000000ugnot" {
		t.Fatalf("%+v %v", p, err)
	}
	if p, err := m.Prepare(ctx, "bridge-agent", other, c.now.Add(24*time.Hour).Unix(), 0, "", ""); err != nil || p.SpendLimit != "3000000ugnot" {
		t.Fatalf("%+v %v", p, err)
	}
}

// newPerOwner is newManager with a PerOwner agent; binds logs "key<-prev".
func newPerOwner(t *testing.T, c Chain, dir string, owners []string, only bool) (*Manager, *[]string) {
	t.Helper()
	var binds []string
	k := func(s chain.Signer) string {
		if s.Key().IsZero() {
			return ""
		}
		return s.Key().String()
	}
	m, err := NewManager(ManagerConfig{
		Chain: c, ChainID: "dev", Namespace: "g1ns", SpendLimit: 3_000_000,
		Agents: []ManagedAgent{{Name: "bridge-agent", File: filepath.Join(dir, "bridge-agent.json"), PerOwner: true, OwnersOnly: only, Owners: owners}},
		Bind: func(_ string, s, prev chain.Signer) error {
			binds = append(binds, k(s)+"<-"+k(prev))
			return nil
		},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return m, &binds
}

// A PerOwner agent holds one key per owner at once, each in its own file,
// and reports the asking owner's.
func TestManagedPerOwner(t *testing.T) {
	ctx := context.Background()
	c := &multiChain{now: time.Unix(1_800_000_000, 0), sessions: map[crypto.Address][]chain.Session{}}
	dir := t.TempDir()
	m, binds := newPerOwner(t, c, dir, nil, false)
	alice, bob := master(t).Caller(), master(t).Caller()
	pa := bindTo(t, m, c, alice)
	pb := bindTo(t, m, c, bob)
	if want := []string{pa.Address + "<-", pb.Address + "<-"}; len(*binds) != 2 || (*binds)[0] != want[0] || (*binds)[1] != want[1] {
		t.Fatalf("binds %v", *binds)
	}
	for _, o := range []struct {
		master crypto.Address
		key    string
	}{{alice, pa.Address}, {bob, pb.Address}} {
		if s, ok, err := m.SignerFor("bridge-agent", o.master.String()); !ok || err != nil || s.Key().String() != o.key || s.Caller() != o.master {
			t.Fatalf("signer of %s: %v %v %v", o.master, s.Key(), ok, err)
		}
		if a := m.Agents(o.master.String())[0]; !a.Bound || a.Address != o.key || !a.PerOwner || len(a.Keys) != 2 {
			t.Fatalf("info for %s: %+v", o.master, a)
		}
		if _, err := os.Stat(filepath.Join(dir, "bridge-agent.owners", o.master.String()+".json")); err != nil {
			t.Fatal(err)
		}
	}
	if a := m.Agents("")[0]; a.Bound || a.Address != "" {
		t.Fatalf("info for nobody: %+v", a)
	}
	var be *BoundError
	if _, err := m.Prepare(ctx, "bridge-agent", alice, 0, time.Hour, "", ""); !errors.As(err, &be) || be.Master != alice.String() {
		t.Fatalf("alice while bound: %v", err)
	}
	// Alice's next key replaces her own only.
	c.revoke(alice, pa.Address)
	pa2 := bindTo(t, m, c, alice)
	if last := (*binds)[len(*binds)-1]; last != pa2.Address+"<-"+pa.Address {
		t.Fatalf("rebind %v", *binds)
	}
	if s, _, _ := m.SignerFor("bridge-agent", bob.String()); s.Key().String() != pb.Address || m.Managed(pa.Address) || !m.Managed(pb.Address) {
		t.Fatal("bob's key changed")
	}
	m2, _ := newPerOwner(t, c, dir, nil, false)
	if ss, err := m2.Signers("bridge-agent"); err != nil || len(ss) != 2 {
		t.Fatalf("restart: %d %v", len(ss), err)
	}
}

// OwnersOnly takes keys from its owners only; a PerOwner agent's single
// key file moves to its owner's file.
func TestManagedPerOwnerOnlyAndMigration(t *testing.T) {
	ctx := context.Background()
	c := &multiChain{now: time.Unix(1_800_000_000, 0), sessions: map[crypto.Address][]chain.Session{}}
	dir := t.TempDir()
	alice, bob := master(t).Caller(), master(t).Caller()
	single, _ := newManager(t, c, dir)
	p := bindTo(t, single, c, alice)

	m, _ := newPerOwner(t, c, dir, []string{alice.String()}, true)
	if s, ok, _ := m.SignerFor("bridge-agent", alice.String()); !ok || s.Key().String() != p.Address {
		t.Fatal("single key not carried over")
	}
	if _, err := os.Stat(filepath.Join(dir, "bridge-agent.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("single key file left: %v", err)
	}
	if _, err := m.Prepare(ctx, "bridge-agent", bob, 0, time.Hour, "", ""); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("bob: %v", err)
	}
	if a := m.Agents(alice.String())[0]; !a.OwnersOnly || len(a.Owners) != 1 || a.Address != p.Address {
		t.Fatalf("%+v", a)
	}
}

// Another owner's prepare binds a signed key its owner never committed,
// and still gets its own key.
func TestManagedPerOwnerSweep(t *testing.T) {
	ctx := context.Background()
	c := &multiChain{now: time.Unix(1_800_000_000, 0), sessions: map[crypto.Address][]chain.Session{}}
	m, _ := newPerOwner(t, c, t.TempDir(), nil, false)
	alice, bob := master(t).Caller(), master(t).Caller()
	pa, err := m.Prepare(ctx, "bridge-agent", alice, 0, time.Hour, "", "")
	if err != nil {
		t.Fatal(err)
	}
	c.sign(t, alice, pa, nil)
	if _, err := m.Prepare(ctx, "bridge-agent", bob, 0, time.Hour, "", ""); err != nil {
		t.Fatalf("bob: %v", err)
	}
	if s, ok, _ := m.SignerFor("bridge-agent", alice.String()); !ok || s.Key().String() != pa.Address {
		t.Fatal("alice's signed key not bound")
	}
}
