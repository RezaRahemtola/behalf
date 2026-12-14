package mppgno

import (
	"context"
	"encoding/base64"
	"fmt"
	"strconv"
	"time"

	"github.com/gnolang/gno/gno.land/pkg/sdk/vm"
	"github.com/gnolang/gno/tm2/pkg/crypto"
	"github.com/gnolang/gno/tm2/pkg/std"
	"github.com/tempoxyz/mpp-go/pkg/client"
	"github.com/tempoxyz/mpp-go/pkg/mpp"
)

// DefaultMaxDeposit is Payer.MaxDeposit when left zero: above what one
// Authorize stores (~0.15 GNOT at most), within the facilitator's default cap.
const DefaultMaxDeposit = 500_000

// Payer pays gno charges from one Behalf grant with its agent's (session)
// key: each credential is a fresh Authorize signed at the key's current
// sequence.
type Payer struct {
	Grant   string // grant id
	ChainID string
	Escrow  string // the Behalf realm path; challenges naming another are refused
	Caller  crypto.Address
	// Sign signs msg as a whole transaction and returns its amino bytes.
	Sign func(ctx context.Context, msg vm.MsgCall) ([]byte, error)
	// MaxAmount, when set, refuses challenges charging more ugnot.
	MaxAmount int64
	// Payee, when set, refuses challenges paying another recipient.
	Payee      string
	MaxDeposit int64
}

var _ client.Method = (*Payer)(nil)

func (p *Payer) Name() string   { return MethodName }
func (p *Payer) Intent() string { return IntentName }

// CreateCredential signs the Authorize the challenge asks for, after checking
// it pays from this payer's chain and escrow, to Payee, within MaxAmount and
// with a deadline still ahead.
func (p *Payer) CreateCredential(ctx context.Context, ch *mpp.Challenge) (*mpp.Credential, error) {
	msg, err := p.Authorize(ch.Request)
	if err != nil {
		return nil, err
	}
	tx, err := p.Sign(ctx, msg)
	if err != nil {
		return nil, fmt.Errorf("mppgno: sign: %w", err)
	}
	return &mpp.Credential{
		Challenge: ch.ToEcho(),
		Payload:   map[string]any{"type": "transaction", "transaction": base64.StdEncoding.EncodeToString(tx)},
	}, nil
}

// Authorize is the unsigned call a challenge request asks this payer for.
func (p *Payer) Authorize(request map[string]any) (vm.MsgCall, error) {
	c, err := ParseCharge(request)
	if err != nil {
		return vm.MsgCall{}, err
	}
	amount, _ := strconv.ParseInt(c.Amount, 10, 64)
	switch {
	case c.ChainID != p.ChainID:
		return vm.MsgCall{}, fmt.Errorf("mppgno: challenge is for chain %q, not %q", c.ChainID, p.ChainID)
	case c.Escrow != p.Escrow:
		return vm.MsgCall{}, fmt.Errorf("mppgno: challenge names escrow %q, not %q", c.Escrow, p.Escrow)
	case p.Payee != "" && c.Recipient != p.Payee:
		return vm.MsgCall{}, fmt.Errorf("mppgno: challenge pays %q, not %q", c.Recipient, p.Payee)
	case p.MaxAmount > 0 && amount > p.MaxAmount:
		return vm.MsgCall{}, fmt.Errorf("mppgno: challenge charges %d ugnot, over the %d limit", amount, p.MaxAmount)
	case c.Deadline <= time.Now().Unix():
		return vm.MsgCall{}, fmt.Errorf("mppgno: challenge deadline %d has passed", c.Deadline)
	}
	deposit := p.MaxDeposit
	if deposit == 0 {
		deposit = DefaultMaxDeposit
	}
	return vm.MsgCall{
		Caller:     p.Caller,
		PkgPath:    c.Escrow,
		Func:       "Authorize",
		Args:       []string{p.Grant, c.Recipient, c.Amount, c.PaymentID, strconv.FormatInt(c.Deadline, 10), c.Ref},
		MaxDeposit: std.Coins{std.NewCoin(Currency, deposit)},
	}, nil
}
