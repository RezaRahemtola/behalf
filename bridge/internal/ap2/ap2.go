// Package ap2 builds and signs the attestation that behalf.AuthorizeAP2
// verifies: an ed25519 signature by the grant's bound verifier key.
package ap2

import (
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
)

// Payment is one AP2 payment presented to AuthorizeAP2 on grant GrantID.
type Payment struct {
	ChainID   string `json:"chainId"`
	Realm     string `json:"realm"` // behalf realm path
	GrantID   uint64 `json:"grant"`
	Mandate   string `json:"mandate"` // sha256 of the open mandate, lowercase hex, as bound by BindAP2
	Closed    string `json:"closed"`  // sha256 of the closed mandate, lowercase hex
	Payee     string `json:"payee"`
	Amount    int64  `json:"amount"` // ugnot
	PaymentID string `json:"paymentId"`
	Deadline  int64  `json:"deadline"` // unix seconds
	Ref       string `json:"ref"`
}

// Message is the exact byte string the realm verifies (holds.gno ap2Message).
// Fields are newline-separated, so none may contain a newline.
func (p Payment) Message() ([]byte, error) {
	for _, s := range []string{p.ChainID, p.Realm, p.Mandate, p.Closed, p.Payee, p.PaymentID, p.Ref} {
		if strings.ContainsAny(s, "\n") {
			return nil, errors.New("ap2: field contains a newline")
		}
	}
	return []byte("behalf/ap2/v1\n" + p.ChainID + "\n" + p.Realm + "\n" +
		strconv.FormatUint(p.GrantID, 10) + "\n" + p.Mandate + "\n" + p.Closed + "\n" + p.Payee + "\n" +
		strconv.FormatInt(p.Amount, 10) + "\n" + p.PaymentID + "\n" + strconv.FormatInt(p.Deadline, 10) + "\n" + p.Ref), nil
}

// Attest signs p and returns the attestation as lowercase hex.
func Attest(key ed25519.PrivateKey, p Payment) (string, error) {
	msg, err := p.Message()
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(ed25519.Sign(key, msg)), nil
}

// Verify reports whether attestation is pub's signature over p.
func Verify(pub ed25519.PublicKey, p Payment, attestation string) bool {
	msg, err := p.Message()
	if err != nil {
		return false
	}
	sig, err := hex.DecodeString(attestation)
	return err == nil && len(pub) == ed25519.PublicKeySize && ed25519.Verify(pub, msg, sig)
}

// PublicKeyHex is the verifierKey form BindAP2 takes.
func PublicKeyHex(key ed25519.PrivateKey) string {
	return hex.EncodeToString(key.Public().(ed25519.PublicKey))
}
