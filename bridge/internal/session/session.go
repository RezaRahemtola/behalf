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
// local stack (an Authorize with a 64-character ref ~365k on a fresh grant, an
// approval request ~400k). AuthorizeAP2 stores what Authorize does plus the
// grant's live AP2 hold key (~70 bytes once; ~337k measured with a
// 64-character ref).
// Storage deposits count against SpendUsed and are never re-credited.
const (
	StorageAuthorize    = 370_000
	StorageAuthorizeAP2 = 380_000
	StorageApproval     = 410_000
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
	Name       string
	ChainID    string
	Namespace  string // AllowPaths = vm/exec:gno.land/r/<Namespace>
	TTL        time.Duration
	SpendLimit int64 // ugnot
	Out        string
	TxOpts     chain.TxOpts
}

// Create registers a fresh key as a session of master and writes its key
// file. The file is written before the tx so a committed session never loses
// its key; it is removed when the tx definitely failed.
func Create(ctx context.Context, c Chain, master chain.Signer, req Request) (*KeyFile, error) {
	if master.IsSession() {
		return nil, errors.New("the master signer must be a plain key, not a session")
	}
	if req.Namespace == "" || strings.Contains(req.Namespace, "/") {
		return nil, fmt.Errorf("namespace %q: want one path segment, e.g. a g1 address", req.Namespace)
	}
	if req.TTL <= 0 || req.TTL > time.Duration(std.MaxSessionDuration)*time.Second {
		return nil, fmt.Errorf("ttl %v: want (0, %ds]", req.TTL, std.MaxSessionDuration)
	}
	if req.SpendLimit <= 0 {
		return nil, errors.New("spend limit must be positive")
	}
	if _, err := os.Stat(req.Out); err == nil {
		return nil, fmt.Errorf("%s exists", req.Out)
	}
	now, err := c.BlockTime(ctx)
	if err != nil {
		return nil, fmt.Errorf("block time: %w", err)
	}
	existing, err := c.Sessions(ctx, master.Caller())
	if err != nil {
		return nil, fmt.Errorf("sessions of %s: %w", master.Caller(), err)
	}
	if len(existing) >= MaxSessions {
		return nil, &LimitError{Master: master.Caller(), Sessions: existing, Now: now}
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
	limit := std.Coins{std.NewCoin("ugnot", req.SpendLimit)}
	kf := &KeyFile{
		Name: req.Name, ChainID: req.ChainID, Master: master.Caller().String(), Address: key.Key().String(),
		PubKey: crypto.PubKeyToBech32(pub), ExpiresAt: now.Add(req.TTL).Unix(),
		AllowPaths: []string{"vm/exec:gno.land/r/" + req.Namespace}, SpendLimit: limit.String(),
		CreatedAt: now.Unix(), Mnemonic: mnemonic,
	}
	if err := writeKeyFile(req.Out, kf); err != nil {
		return nil, err
	}
	msg := auth.MsgCreateSession{
		Creator: master.Caller(), SessionKey: pub, ExpiresAt: kf.ExpiresAt,
		AllowPaths: kf.AllowPaths, SpendLimit: limit,
	}
	if _, _, err := c.Broadcast(ctx, master, req.TxOpts, msg); err != nil {
		if errors.Is(err, chain.ErrBroadcastUnknown) {
			return nil, fmt.Errorf("%w (key kept in %s; check with behalfd session list)", err, req.Out)
		}
		os.Remove(req.Out)
		if strings.Contains(err.Error(), "too many sessions") {
			if ss, lerr := c.Sessions(ctx, master.Caller()); lerr == nil {
				return nil, &LimitError{Master: master.Caller(), Sessions: ss, Now: now}
			}
		}
		return nil, fmt.Errorf("create session: %w", err)
	}
	return kf, nil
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
