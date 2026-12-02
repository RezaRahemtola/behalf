package infer

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"behalf/bridge/internal/a2a"
)

// Receipt is the service's signature over a response it delivered for a
// task's hold. Its compact JSON is the task artifact's hash on chain.
type Receipt struct {
	Version int    `json:"v"`
	Chain   string `json:"chain"` // chain id
	Realm   string `json:"realm"` // inference realm the task is on
	Task    string `json:"task"`
	Hold    string `json:"hold"`
	SHA256  string `json:"sha256"` // hex sha256 of the response bytes
	Key     string `json:"key"`    // base64 ed25519 public key
	Sig     string `json:"sig"`    // base64 ed25519 signature over Message()
}

const receiptDomain = a2a.ReceiptDomain

// Message is the signed bytes: the domain, chain id, realm, task, hold and
// response hash, one per line. None of them carries a newline (chain id and
// realm path syntax, realm id charset).
func (r Receipt) Message() []byte {
	return []byte(receiptDomain + "\n" + r.Chain + "\n" + r.Realm + "\n" + r.Task + "\n" + r.Hold + "\n" + r.SHA256)
}

// Sign returns the receipt for response, delivered for task on realm (chain
// chainID) under hold.
func Sign(key ed25519.PrivateKey, chainID, realm, task, hold string, response []byte) Receipt {
	sum := sha256.Sum256(response)
	r := Receipt{
		Version: 1, Chain: chainID, Realm: realm, Task: task, Hold: hold, SHA256: hex.EncodeToString(sum[:]),
		Key: base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)),
	}
	r.Sig = base64.StdEncoding.EncodeToString(ed25519.Sign(key, r.Message()))
	return r
}

// Verify checks that r signs response under its own key and, when want is
// set, that the key is want.
func (r Receipt) Verify(response []byte, want ed25519.PublicKey) error {
	if r.Version != 1 {
		return fmt.Errorf("receipt version %d", r.Version)
	}
	sum := sha256.Sum256(response)
	if r.SHA256 != hex.EncodeToString(sum[:]) {
		return errors.New("receipt: response hash mismatch")
	}
	pub, err := base64.StdEncoding.DecodeString(r.Key)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return errors.New("receipt: bad key")
	}
	if want != nil && !want.Equal(ed25519.PublicKey(pub)) {
		return errors.New("receipt: signed by another key")
	}
	sig, err := base64.StdEncoding.DecodeString(r.Sig)
	if err != nil || !ed25519.Verify(pub, r.Message(), sig) {
		return errors.New("receipt: bad signature")
	}
	return nil
}

// JSON is the compact form recorded on chain.
func (r Receipt) JSON() string {
	bz, _ := json.Marshal(r)
	return string(bz)
}

// ParseReceipt decodes a receipt's JSON.
func ParseReceipt(s string) (Receipt, error) {
	var r Receipt
	dec := json.NewDecoder(strings.NewReader(s))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&r); err != nil {
		return Receipt{}, fmt.Errorf("receipt: %w", err)
	}
	if r.Sig == "" || r.SHA256 == "" {
		return Receipt{}, errors.New("receipt: incomplete")
	}
	return r, nil
}

// NewKey returns a fresh receipt key's seed, base64.
func NewKey() (string, error) {
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(priv.Seed()), nil
}

// ParseKey decodes a base64 ed25519 seed.
func ParseKey(seed string) (ed25519.PrivateKey, error) {
	bz, err := base64.StdEncoding.DecodeString(strings.TrimSpace(seed))
	if err != nil || len(bz) != ed25519.SeedSize {
		return nil, errors.New("receipt key: want a base64 32-byte ed25519 seed")
	}
	return ed25519.NewKeyFromSeed(bz), nil
}

// WriteKeyFile creates path (mode 0600, never overwritten) holding a fresh
// seed and returns the public key, base64.
func WriteKeyFile(path string) (string, error) {
	seed, err := NewKey()
	if err != nil {
		return "", err
	}
	key, _ := ParseKey(seed)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := f.WriteString(seed + "\n"); err != nil {
		f.Close()
		os.Remove(path)
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)), nil
}
