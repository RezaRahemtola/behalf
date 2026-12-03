// Package mppgno is the MPP (Machine Payments Protocol) "gno" payment method,
// charge intent, as specified in bridge/docs/draft-gno-charge-00.md: the
// credential is a signed, unbroadcast MsgCall to the Behalf realm's Authorize,
// and the server settles it through the x402 auth-capture facilitator, which
// applies the same checks it applies to an x402 payment before broadcasting.
package mppgno

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/x402-foundation/x402/go/v2/types"
)

// Method and intent names, and the one currency the method charges in.
const (
	MethodName = "gno"
	IntentName = "charge"
	Currency   = "ugnot"
)

// Charge is one gno charge request: amount ugnot held for Recipient in the
// Escrow realm under PaymentID, capturable until Deadline, bound to Ref.
type Charge struct {
	Amount     string // ugnot, canonical decimal
	Recipient  string // payee: realm path or g1 address
	ExternalID string // seller's record (the task id)
	ChainID    string
	Escrow     string // Behalf realm path
	PaymentID  string
	Deadline   int64 // unix seconds
	Ref        string
}

// Request is the challenge's request object. Every value is a string, so the
// HMAC-bound JSON encoding has no number to normalize.
func (c Charge) Request() map[string]any {
	req := map[string]any{
		"amount":    c.Amount,
		"currency":  Currency,
		"recipient": c.Recipient,
		"methodDetails": map[string]any{
			"chainId":         c.ChainID,
			"escrowRealm":     c.Escrow,
			"paymentId":       c.PaymentID,
			"captureDeadline": strconv.FormatInt(c.Deadline, 10),
			"ref":             c.Ref,
		},
	}
	if c.ExternalID != "" {
		req["externalId"] = c.ExternalID
	}
	return req
}

// ParseCharge reads a challenge's request object.
func ParseCharge(req map[string]any) (Charge, error) {
	str := func(m map[string]any, k string) (string, error) {
		v, ok := m[k].(string)
		if !ok {
			return "", fmt.Errorf("mppgno: request %s is %T, want a string", k, m[k])
		}
		return v, nil
	}
	var c Charge
	var err error
	if cur, err := str(req, "currency"); err != nil || cur != Currency {
		return Charge{}, fmt.Errorf("mppgno: currency %v, want %q", req["currency"], Currency)
	}
	if c.Amount, err = str(req, "amount"); err != nil {
		return Charge{}, err
	}
	if n, err := strconv.ParseInt(c.Amount, 10, 64); err != nil || n <= 0 || strconv.FormatInt(n, 10) != c.Amount {
		return Charge{}, fmt.Errorf("mppgno: amount %q is not a positive integer", c.Amount)
	}
	if c.Recipient, err = str(req, "recipient"); err != nil {
		return Charge{}, err
	}
	if v, ok := req["externalId"]; ok {
		if c.ExternalID, ok = v.(string); !ok {
			return Charge{}, errors.New("mppgno: request externalId is not a string")
		}
	}
	d, ok := req["methodDetails"].(map[string]any)
	if !ok {
		return Charge{}, errors.New("mppgno: request has no methodDetails object")
	}
	for k, dst := range map[string]*string{"chainId": &c.ChainID, "escrowRealm": &c.Escrow, "paymentId": &c.PaymentID, "ref": &c.Ref} {
		if *dst, err = str(d, k); err != nil {
			return Charge{}, err
		}
	}
	deadline, err := str(d, "captureDeadline")
	if err != nil {
		return Charge{}, err
	}
	if c.Deadline, err = strconv.ParseInt(deadline, 10, 64); err != nil || strconv.FormatInt(c.Deadline, 10) != deadline {
		return Charge{}, fmt.Errorf("mppgno: captureDeadline %q is not unix seconds", deadline)
	}
	if c.Recipient == "" || c.Escrow == "" || c.PaymentID == "" || c.ChainID == "" {
		return Charge{}, errors.New("mppgno: recipient, chainId, escrowRealm and paymentId are required")
	}
	return c, nil
}

// Requirements is the x402 auth-capture offer the charge corresponds to: the
// facilitator binds the credential's Authorize call to it.
func (c Charge) Requirements() types.PaymentRequirements {
	return types.PaymentRequirements{
		Scheme: "auth-capture", Network: "gno:" + c.ChainID, Asset: Currency, Amount: c.Amount, PayTo: c.Recipient,
		MaxTimeoutSeconds: 60,
		Extra: map[string]any{
			"assetTransferMethod": "realm-call",
			"paymentFlow":         "escrow",
			"operatorType":        "custom",
			"captureMode":         "deferred",
			"escrowRealm":         c.Escrow,
			"paymentId":           c.PaymentID,
			"captureDeadline":     c.Deadline,
			"ref":                 c.Ref,
		},
	}
}
