// Package session creates, lists and revokes the session keys external
// agents sign with: a fresh secp256k1 key per agent, registered on the
// master account with AllowPaths limited to one namespace and a SpendLimit
// sized for Behalf's storage deposits and gas.
package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/gnolang/gno/tm2/pkg/crypto"
	"github.com/gnolang/gno/tm2/pkg/crypto/bip39"
	"github.com/gnolang/gno/tm2/pkg/sdk/auth"
	"github.com/gnolang/gno/tm2/pkg/std"

	"behalf/bridge/internal/chain"
)

// Storage deposits per call in ugnot at 100 ugnot/byte, rounded up from the
// local stack's worst case (a grant's first holds with a 64-character ref and
// a realm payee ~81k, its first approval request ~92k; steady state ~34k and
// ~24k) plus a max-length (256-byte) payee, stored in both records (~+42k).
// AuthorizeAP2 stores what Authorize does plus the grant's live AP2 hold key
// (~70 bytes once).
// Storage deposits count against SpendUsed and are never re-credited.
const (
	StorageAuthorize    = 140_000
	StorageAuthorizeAP2 = 150_000
	StorageApproval     = 150_000
	DepositPerByte      = 100
)

// MaxSessions is the chain's limit per account; expired sessions count until
// revoked.
const MaxSessions = std.MaxSessionsPerAccount

// Sizing is the expected use of one session over its lifetime.
type Sizing struct {
	Authorizes    int   // Authorize calls that place a hold
	AuthorizesAP2 int   // AuthorizeAP2 calls that place a hold
	Approvals     int   // Authorize calls that open an approval request
	Calls         int   // other txs (SubmitTask, CancelTask, ...)
	CallBytes     int64 // state growth per other tx
	GasFee        int64 // ugnot paid per tx
	// AuthorizeFee is the ugnot fee of an Authorize tx when another client
	// signs it (the x402 TypeScript client offers 2 × gasWanted × gas price); 0 means GasFee.
	AuthorizeFee int64
	MarginPct    int64 // added on top
}

// SpendLimit is the lifetime SpendLimit in ugnot: storage deposits plus the
// gas fee of every tx, plus the margin.
func (z Sizing) SpendLimit() (int64, error) {
	if z.Authorizes < 0 || z.AuthorizesAP2 < 0 || z.Approvals < 0 || z.Calls < 0 || z.CallBytes < 0 || z.GasFee < 0 || z.AuthorizeFee < 0 || z.MarginPct < 0 {
		return 0, errors.New("sizing: negative value")
	}
	if z.Authorizes+z.AuthorizesAP2+z.Approvals+z.Calls == 0 {
		return 0, errors.New("sizing: no calls expected")
	}
	authFee := z.AuthorizeFee
	if authFee == 0 {
		authFee = z.GasFee
	}
	base := int64(z.Authorizes)*(StorageAuthorize+authFee) +
		int64(z.AuthorizesAP2)*(StorageAuthorizeAP2+authFee) +
		int64(z.Approvals)*(StorageApproval+authFee) +
		int64(z.Calls)*(z.CallBytes*DepositPerByte+z.GasFee)
	return base + base*z.MarginPct/100, nil
}

// Chain is the part of *chain.Client sessions need.
type Chain interface {
	Sessions(ctx context.Context, master crypto.Address) ([]chain.Session, error)
	BlockTime(ctx context.Context) (time.Time, error)
	Broadcast(ctx context.Context, s chain.Signer, o chain.TxOpts, msgs ...std.Msg) ([]byte, string, error)
}

// KeyFile is a session key on disk (mode 0600). Mnemonic is the secret.
type KeyFile struct {
	Name       string   `json:"name"`
	ChainID    string   `json:"chainId"`
	Master     string   `json:"master"`
	Address    string   `json:"address"`
	PubKey     string   `json:"pubkey"`
	ExpiresAt  int64    `json:"expiresAt"`
	AllowPaths []string `json:"allowPaths"`
	SpendLimit string   `json:"spendLimit"`
	CreatedAt  int64    `json:"createdAt"`
	Mnemonic   string   `json:"mnemonic"`
}

// Signer returns the key signing as a session of its master.
func (k *KeyFile) Signer() (chain.Signer, error) {
	s, err := chain.MnemonicSigner(k.Mnemonic)
	if err != nil {
		return chain.Signer{}, err
	}
	if s.Key().String() != k.Address {
		return chain.Signer{}, fmt.Errorf("session key file %s: mnemonic is not %s", k.Name, k.Address)
	}
	master, err := crypto.AddressFromBech32(k.Master)
	if err != nil {
		return chain.Signer{}, fmt.Errorf("session key file %s master: %w", k.Name, err)
	}
	return s.AsSession(master), nil
}

// ReadSecretFile reads a secret file, refusing one other users can access.
func ReadSecretFile(path string) ([]byte, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("%s: mode %v, want 0600", path, fi.Mode().Perm())
	}
	return os.ReadFile(path)
}

// ReadKeyFile reads a key file, refusing one other users can read.
func ReadKeyFile(path string) (*KeyFile, error) {
	bz, err := ReadSecretFile(path)
	if err != nil {
		return nil, err
	}
	var k KeyFile
	if err := json.Unmarshal(bz, &k); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &k, nil
}

// writeKeyFile creates path with mode 0600; it never overwrites.
func writeKeyFile(path string, k *KeyFile) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	bz, _ := json.MarshalIndent(k, "", "  ")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(bz, '\n')); err != nil {
		f.Close()
		os.Remove(path)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(path)
		return err
	}
	return f.Close()
}

// LimitError is a create refused because the master has MaxSessions.
type LimitError struct {
	Master   crypto.Address
	Sessions []chain.Session
	Now      time.Time
}

func (e *LimitError) Error() string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s has %d sessions, the chain's maximum per account (expired sessions count until revoked); revoke one first:",
		e.Master, len(e.Sessions))
	for _, s := range RevokeOrder(e.Sessions, e.Now) {
		state := "expires " + time.Unix(s.ExpiresAt, 0).UTC().Format(time.RFC3339)
		switch {
		case s.ExpiresAt == 0:
			state = "never expires"
		case s.Expired(e.Now):
			state = "expired"
		}
		fmt.Fprintf(&b, "\n  behalfd session revoke -address %s   # %s", s.Address, state)
	}
	return b.String()
}

// RevokeOrder lists sessions best revoked first: expired ones, then by
// earliest expiry.
func RevokeOrder(ss []chain.Session, now time.Time) []chain.Session {
	out := append([]chain.Session(nil), ss...)
	exp := func(s chain.Session) int64 {
		if s.ExpiresAt == 0 {
			return 1 << 62
		}
		return s.ExpiresAt
	}
	sort.SliceStable(out, func(i, j int) bool {
		ei, ej := out[i].Expired(now), out[j].Expired(now)
		if ei != ej {
			return ei
		}
		return exp(out[i]) < exp(out[j])
	})
	return out
}

// Request is one session to create.
type Request struct {
	Name      string
	ChainID   string
	Namespace string // AllowPaths = vm/exec:gno.land/r/<Namespace>
	// Exactly one of TTL and ExpiresAt (unix seconds) sets the expiry.
	TTL       time.Duration
	ExpiresAt int64
	// MaxTTL caps the expiry after the block time; 0 means the chain's
	// std.MaxSessionDuration.
	MaxTTL     time.Duration
	SpendLimit int64 // ugnot
	// SpendPer, when set, makes SpendLimit an allowance per SpendPer of
	// the key's life (rounded up): the chain's limit is a lifetime cap.
	SpendPer time.Duration
	Out      string
	TxOpts   chain.TxOpts
}

var (
	// ErrInvalid marks a request refused before any key is made.
	ErrInvalid = errors.New("invalid session request")
	// ErrNotOnChain is a prepared key with no matching session of its
	// master on chain (yet).
	ErrNotOnChain = errors.New("session not on chain")
	// ErrNoPending is a commit for a key that was never prepared, or was
	// pruned or committed already.
	ErrNoPending = errors.New("no prepared key for this address")
)

// PendingPath is where Prepare keeps the key of address until Commit
// renames it to out.
func PendingPath(out, address string) string {
	return filepath.Join(PendingDir(out), address+".json")
}

// PendingDir holds out's prepared keys.
func PendingDir(out string) string {
	return strings.TrimSuffix(out, ".json") + ".pending"
}

// Prepare checks req against master's sessions on chain, draws a fresh key
// and writes it to PendingPath(req.Out, address) (mode 0600). It never
// touches req.Out itself. The returned file holds the mnemonic: callers
// must not pass it on.
func Prepare(ctx context.Context, c Chain, master crypto.Address, req Request) (*KeyFile, error) {
	if master.IsZero() {
		return nil, fmt.Errorf("%w: no master", ErrInvalid)
	}
	if req.Namespace == "" || strings.Contains(req.Namespace, "/") {
		return nil, fmt.Errorf("%w: namespace %q: want one path segment, e.g. a g1 address", ErrInvalid, req.Namespace)
	}
	if req.SpendLimit <= 0 {
		return nil, fmt.Errorf("%w: spend limit must be positive", ErrInvalid)
	}
	maxTTL := time.Duration(std.MaxSessionDuration) * time.Second
	if req.MaxTTL > 0 && req.MaxTTL < maxTTL {
		maxTTL = req.MaxTTL
	}
	if (req.TTL == 0) == (req.ExpiresAt == 0) {
		return nil, fmt.Errorf("%w: set exactly one of ttl and expiresAt", ErrInvalid)
	}
	if req.TTL < 0 || req.TTL > maxTTL {
		return nil, fmt.Errorf("%w: ttl %v: want (0, %v]", ErrInvalid, req.TTL, maxTTL)
	}
	now, err := c.BlockTime(ctx)
	if err != nil {
		return nil, fmt.Errorf("block time: %w", err)
	}
	expires := req.ExpiresAt
	if req.TTL > 0 {
		expires = now.Add(req.TTL).Unix()
	}
	if expires <= now.Unix() || expires > now.Add(maxTTL).Unix() {
		return nil, fmt.Errorf("%w: expiresAt %d: want after the block time %d and at most %v later", ErrInvalid, expires, now.Unix(), maxTTL)
	}
	limit := req.SpendLimit
	if per := int64(req.SpendPer / time.Second); per > 0 {
		limit *= (expires - now.Unix() + per - 1) / per
	}
	existing, err := c.Sessions(ctx, master)
	if err != nil {
		return nil, fmt.Errorf("sessions of %s: %w", master, err)
	}
	if len(existing) >= MaxSessions {
		return nil, &LimitError{Master: master, Sessions: existing, Now: now}
	}
	entropy, err := bip39.NewEntropy(256)
	if err != nil {
		return nil, err
	}
	mnemonic, err := bip39.NewMnemonic(entropy)
	if err != nil {
		return nil, err
	}
	key, err := chain.MnemonicSigner(mnemonic)
	if err != nil {
		return nil, err
	}
	pub, err := key.PubKey()
	if err != nil {
		return nil, err
	}
	kf := &KeyFile{
		Name: req.Name, ChainID: req.ChainID, Master: master.String(), Address: key.Key().String(),
		PubKey: crypto.PubKeyToBech32(pub), ExpiresAt: expires,
		AllowPaths: []string{"vm/exec:gno.land/r/" + req.Namespace},
		SpendLimit: std.Coins{std.NewCoin("ugnot", limit)}.String(),
		CreatedAt:  now.Unix(), Mnemonic: mnemonic,
	}
	if err := writeKeyFile(PendingPath(req.Out, kf.Address), kf); err != nil {
		return nil, err
	}
	return kf, nil
}

// Matches reports whether s is the session kf was prepared for: same key,
// expiry, allow paths and spend limit.
func (k *KeyFile) Matches(s chain.Session) bool {
	return s.Address.String() == k.Address && s.PubKey != nil && crypto.PubKeyToBech32(s.PubKey) == k.PubKey &&
		s.ExpiresAt == k.ExpiresAt && slices.Equal(s.AllowPaths, k.AllowPaths) && s.SpendLimit.String() == k.SpendLimit
}

// Verify reads the pending key of address and finds its live session
// among its master's sessions on chain; a missing, expired or different
// session is ErrNotOnChain.
func Verify(ctx context.Context, c Chain, out string, address crypto.Address) (*KeyFile, error) {
	p := PendingPath(out, address.String())
	kf, err := ReadKeyFile(p)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoPending
	}
	if err != nil {
		return nil, err
	}
	if kf.Address != address.String() {
		return nil, fmt.Errorf("%s holds the key of %s", p, kf.Address)
	}
	master, err := crypto.AddressFromBech32(kf.Master)
	if err != nil {
		return nil, fmt.Errorf("%s master: %w", p, err)
	}
	now, err := c.BlockTime(ctx)
	if err != nil {
		return nil, fmt.Errorf("block time: %w", err)
	}
	ss, err := c.Sessions(ctx, master)
	if err != nil {
		return nil, fmt.Errorf("sessions of %s: %w", master, err)
	}
	if !slices.ContainsFunc(ss, func(s chain.Session) bool { return kf.Matches(s) && !s.Expired(now) }) {
		return nil, ErrNotOnChain
	}
	return kf, nil
}

// ErrNotDurable wraps a directory sync failure after Promote's rename: out
// already holds the new key, so callers must treat the promote as done.
var ErrNotDurable = errors.New("key file renamed but directory not synced")

// syncDir is replaced in tests.
var syncDir = func(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

// Promote renames the pending key of address to out, replacing out, and
// syncs the directory so the rename survives a crash. An error wrapping
// ErrNotDurable means the rename happened.
func Promote(out, address string) error { return PromoteTo(out, address, out) }

// PromoteTo is Promote with the key moved to file instead of out.
func PromoteTo(out, address, file string) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	if err := os.Rename(PendingPath(out, address), file); err != nil {
		return err
	}
	os.Remove(PendingDir(out))
	if err := syncDir(filepath.Dir(file)); err != nil {
		return fmt.Errorf("%w: %w", ErrNotDurable, err)
	}
	return nil
}

// Commit is Verify then Promote; an ErrNotDurable promote still returns the
// key, with the error.
func Commit(ctx context.Context, c Chain, out string, address crypto.Address) (*KeyFile, error) {
	kf, err := Verify(ctx, c, out, address)
	if err != nil {
		return nil, err
	}
	if err := Promote(out, kf.Address); err != nil {
		if errors.Is(err, ErrNotDurable) {
			return kf, err
		}
		return nil, err
	}
	return kf, nil
}

// Create registers a fresh key as a session of master and writes its key
// file: Prepare, the create tx, then Commit. The key is on disk before the
// tx so a committed session never loses it; it is removed when the tx
// definitely failed.
func Create(ctx context.Context, c Chain, master chain.Signer, req Request) (*KeyFile, error) {
	if master.IsSession() {
		return nil, errors.New("the master signer must be a plain key, not a session")
	}
	if _, err := os.Stat(req.Out); err == nil {
		return nil, fmt.Errorf("%s exists", req.Out)
	}
	kf, err := Prepare(ctx, c, master.Caller(), req)
	if err != nil {
		return nil, err
	}
	pending := PendingPath(req.Out, kf.Address)
	drop := func() {
		os.Remove(pending)
		os.Remove(PendingDir(req.Out))
	}
	pub, err := crypto.PubKeyFromBech32(kf.PubKey)
	if err != nil {
		drop()
		return nil, err
	}
	limit, err := std.ParseCoins(kf.SpendLimit)
	if err != nil {
		drop()
		return nil, err
	}
	msg := auth.MsgCreateSession{
		Creator: master.Caller(), SessionKey: pub, ExpiresAt: kf.ExpiresAt,
		AllowPaths: kf.AllowPaths, SpendLimit: limit,
	}
	if _, _, err := c.Broadcast(ctx, master, req.TxOpts, msg); err != nil {
		if errors.Is(err, chain.ErrBroadcastUnknown) {
			return nil, fmt.Errorf("%w (key kept in %s; check with behalfd session list)", err, pending)
		}
		drop()
		if strings.Contains(err.Error(), "too many sessions") {
			if ss, lerr := c.Sessions(ctx, master.Caller()); lerr == nil {
				return nil, &LimitError{Master: master.Caller(), Sessions: ss, Now: time.Unix(kf.CreatedAt, 0)}
			}
		}
		return nil, fmt.Errorf("create session: %w", err)
	}
	committed, err := Commit(ctx, c, req.Out, pub.Address())
	if errors.Is(err, ErrNotDurable) {
		return committed, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%w (key kept in %s)", err, pending)
	}
	return committed, nil
}

// Revoke removes master's session addr.
func Revoke(ctx context.Context, c Chain, master chain.Signer, addr crypto.Address, o chain.TxOpts) error {
	if master.IsSession() {
		return errors.New("the master signer must be a plain key, not a session")
	}
	ss, err := c.Sessions(ctx, master.Caller())
	if err != nil {
		return err
	}
	for _, s := range ss {
		if s.Address != addr {
			continue
		}
		if s.PubKey == nil {
			return fmt.Errorf("session %s: no public key on chain", addr)
		}
		_, _, err := c.Broadcast(ctx, master, o, auth.MsgRevokeSession{Creator: master.Caller(), SessionKey: s.PubKey})
		return err
	}
	return fmt.Errorf("%s is not a session of %s", addr, master.Caller())
}
