package mppgno

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/tempoxyz/mpp-go/pkg/mpp"
	"github.com/tempoxyz/mpp-go/pkg/server"
	x402 "github.com/x402-foundation/x402/go/v2"
	"github.com/x402-foundation/x402/go/v2/types"

	facilitatorauthcapture "github.com/gnolang/x402/facilitator/authcapture"
)

// DefaultChallengeTTL is how long a challenge stays payable when
// Config.ChallengeTTL is zero.
const DefaultChallengeTTL = 5 * time.Minute

// settleTimeout bounds one facilitator settle, which waits for the block.
const settleTimeout = time.Minute

// Config is a gno charge server.
type Config struct {
	Realm string // the WWW-Authenticate realm
	// Secret keys the challenge ids (>= 32 bytes). Challenges outlive neither
	// a change of it nor a move to an instance holding another.
	Secret       []byte
	Facilitator  x402.FacilitatorClient
	ChallengeTTL time.Duration
}

// Server issues gno charge challenges and settles their credentials.
type Server struct {
	cfg    Config
	intent server.Intent
}

// NewServer checks cfg and returns its server.
func NewServer(cfg Config) (*Server, error) {
	switch {
	case len(cfg.Secret) < 32:
		return nil, errors.New("mppgno: secret must be at least 32 bytes")
	case cfg.Facilitator == nil:
		return nil, errors.New("mppgno: facilitator required")
	}
	if cfg.ChallengeTTL == 0 {
		cfg.ChallengeTTL = DefaultChallengeTTL
	}
	s := &Server{cfg: cfg}
	intent, err := server.NewIntent(IntentName, server.IntentHooks{Verify: s.settle})
	if err != nil {
		return nil, err
	}
	s.intent = intent
	return s, nil
}

// Hold is the hold a settled credential placed.
type Hold struct {
	ID          string
	Transaction string // Authorize tx hash, hex
	Payer       string
}

// HoldOf reads the hold from a receipt Charge returned.
func HoldOf(r *mpp.Receipt) Hold {
	if r == nil {
		return Hold{}
	}
	tx, _ := r.Extensions["authorizeTx"].(string)
	payer, _ := r.Extensions["payer"].(string)
	return Hold{ID: r.Reference, Transaction: tx, Payer: payer}
}

// Charge answers authorization (the request's Authorization header) for c: a
// challenge to pay it, a refusal (with a fresh or echoed challenge), or the
// receipt of the hold the credential placed.
func (s *Server) Charge(ctx context.Context, authorization string, c Charge) (*server.VerifyResult, error) {
	return server.VerifyOrChallenge(ctx, server.VerifyParams{
		Authorization: authorization,
		Intent:        s.intent,
		Request:       c.Request(),
		Realm:         s.cfg.Realm,
		SecretKey:     string(s.cfg.Secret),
		Method:        MethodName,
		Description:   "Behalf hold of " + c.Amount + " ugnot for " + c.Recipient,
		Expires:       mpp.ExpiresIn(s.cfg.ChallengeTTL),
	})
}

// Deadline is the capture deadline to offer: the one authorization's
// credential echoes when it still leaves more than slack and no more than
// window, else now+window. The challenge HMAC then proves an echoed deadline
// was this server's.
func Deadline(authorization string, now time.Time, window, slack time.Duration) int64 {
	fresh := now.Add(window).Unix()
	header, err := mpp.FindPaymentAuthorizationStrict(authorization)
	if err != nil || header == "" {
		return fresh
	}
	cred, err := mpp.ParseCredential(header)
	if err != nil || cred.Challenge.Method != MethodName {
		return fresh
	}
	req, err := mpp.B64Decode(cred.Challenge.Request)
	if err != nil {
		return fresh
	}
	c, err := ParseCharge(req)
	if err != nil || c.Deadline <= now.Add(slack).Unix() || c.Deadline > fresh {
		return fresh
	}
	return c.Deadline
}

// settle is the charge intent's verification: the credential's transaction,
// settled through the facilitator against the challenge's request. The
// facilitator refuses before broadcasting any transaction that does not
// call Authorize with exactly the request's terms.
func (s *Server) settle(ctx context.Context, cred *mpp.Credential, request map[string]any) (*mpp.Receipt, error) {
	c, err := ParseCharge(request)
	if err != nil {
		return nil, err
	}
	if t, _ := cred.Payload["type"].(string); t != "transaction" {
		return nil, mpp.ErrInvalidPayload(`payload type must be "transaction"`)
	}
	txB64, _ := cred.Payload["transaction"].(string)
	if txB64 == "" {
		return nil, mpp.ErrInvalidPayload("payload has no transaction")
	}
	req := c.Requirements()
	payload, err := json.Marshal(x402PaymentPayload(req, txB64))
	if err != nil {
		return nil, err
	}
	reqBytes, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), settleTimeout)
	defer cancel()
	res, err := s.cfg.Facilitator.Settle(sctx, payload, reqBytes)
	if err != nil {
		var se *x402.SettleError
		if errors.As(err, &se) {
			return nil, refusal(cred, se.ErrorReason, se.Transaction, nil)
		}
		return nil, fmt.Errorf("mppgno: settle: %w", err)
	}
	if !res.Success {
		return nil, refusal(cred, res.ErrorReason, res.Transaction, res.Extra)
	}
	hold, _ := res.Extra["holdId"].(string)
	if hold == "" {
		return nil, mpp.ErrVerificationFailed("the facilitator named no hold")
	}
	return mpp.Success(MethodName, hold, mpp.WithExternalID(c.ExternalID), mpp.WithExtensions(map[string]any{
		"authorizeTx": res.Transaction, "payer": res.Payer, "chainId": c.ChainID,
	})), nil
}

// refusal maps a facilitator refusal to its MPP problem: a credential already
// settled is a replay; an approval request carries the approver's link.
func refusal(cred *mpp.Credential, reason, tx string, extra map[string]any) error {
	details := map[string]any{"reason": reason}
	if tx != "" {
		details["transaction"] = tx
	}
	switch reason {
	case facilitatorauthcapture.ReasonApprovalRequired:
		pe := mpp.ErrPaymentActionRequired("approval required")
		for _, k := range []string{"approvalTask", "approvalUrl"} {
			if v, ok := extra[k]; ok {
				details[k] = v
			}
		}
		if u, ok := extra["approvalUrl"].(string); ok {
			pe.Hint = "Ask the grant's approver to approve at " + u + ", then pay a fresh challenge."
		}
		pe.Details = details
		return pe
	case facilitatorauthcapture.ReasonPaymentAlreadyCollected, facilitatorauthcapture.ReasonDuplicateSettlement,
		facilitatorauthcapture.ReasonSequenceMismatch:
		pe := mpp.ErrCredentialReplayed(reason)
		pe.Details = details
		return pe
	case x402.ErrSettlementPending:
		pe := mpp.ErrPaymentOutcomeUnknown(cred.Challenge.ID)
		pe.Details = details
		return pe
	}
	if r, ok := extra["escrowReason"]; ok {
		details["escrowReason"] = r
	}
	pe := mpp.ErrVerificationFailed(reason)
	pe.Details = details
	return pe
}

func x402PaymentPayload(req types.PaymentRequirements, txB64 string) types.PaymentPayload {
	return types.PaymentPayload{X402Version: 2, Accepted: req, Payload: map[string]any{"transaction": txB64}}
}
