// Package mppgnotest runs the x402 fork's real auth-capture facilitator over
// HTTP against a scripted chain, and signs gno charge credentials with a
// fixed secp256k1 key the scripted chain knows, for tests.
package mppgnotest

import (
	"context"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"

	"github.com/gnolang/gno/gno.land/pkg/sdk/vm"
	"github.com/gnolang/gno/tm2/pkg/amino"
	"github.com/gnolang/gno/tm2/pkg/crypto"
	"github.com/gnolang/gno/tm2/pkg/crypto/secp256k1"
	"github.com/gnolang/gno/tm2/pkg/std"
	x402 "github.com/x402-foundation/x402/go/v2"
	x402http "github.com/x402-foundation/x402/go/v2/http"

	"github.com/gnolang/x402/facilitator"
	"github.com/gnolang/x402/facilitator/authcapture"
	"github.com/gnolang/x402/facilitator/exact"

	"behalf/bridge/internal/mppgno"
)

const (
	ChainID     = "dev"
	ApprovalURL = "http://approve.test"
	number      = 7
	sequence    = 3
)

// Key is the payer's key; Caller its address.
func Key() crypto.PrivKey         { return secp256k1.GenPrivKeySecp256k1([]byte("behalf-mppgno-payer")) }
func Caller() crypto.Address      { return Key().PubKey().Address() }
func RealmResult(s string) []byte { return []byte("(" + strconv.Quote(s) + " string)\n\n") }

// Node is a scripted chain: Result is what the Authorize call returns, both
// simulated and delivered. Broadcasts counts the transactions sent.
type Node struct {
	mu         sync.Mutex
	Result     string
	Broadcasts int
}

var (
	_ authcapture.Node = (*Node)(nil)
	_ exact.Node       = (*Node)(nil)
)

func (n *Node) result() []byte {
	n.mu.Lock()
	defer n.mu.Unlock()
	return RealmResult(n.Result)
}

func (n *Node) SignerAccount(context.Context, *std.Tx) (exact.SignerAccount, error) {
	return exact.SignerAccount{Account: &std.BaseAccount{
		Address: Caller(), PubKey: Key().PubKey(), AccountNumber: number, Sequence: sequence,
	}}, nil
}

func (n *Node) Simulate(*std.Tx) error                      { return nil }
func (n *Node) SimulateCall(*std.Tx) ([]byte, error)        { return n.result(), nil }
func (n *Node) AwaitDelivery(context.Context, string) error { return nil }
func (n *Node) AwaitResult(context.Context, string) ([]byte, error) {
	return n.result(), nil
}

func (n *Node) Broadcast([]byte) (string, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.Broadcasts++
	return "ABCDEF" + strconv.Itoa(n.Broadcasts), nil
}

// Sent is the number of transactions broadcast.
func (n *Node) Sent() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.Broadcasts
}

// Facilitator serves the fork's facilitator for escrow over HTTP on n and
// returns a client of it.
func Facilitator(t *testing.T, n *Node, escrow string) x402.FacilitatorClient {
	t.Helper()
	mech := authcapture.NewFacilitator(n, ChainID, authcapture.Config{EscrowRealms: []string{escrow}, ApprovalURL: ApprovalURL})
	srv := facilitator.New(n, ChainID, facilitator.WithScheme(mech), facilitator.WithRateLimit(facilitator.RateLimit{PerSecond: 1e6, Burst: 1e6}))
	hs := httptest.NewServer(srv.Handler())
	t.Cleanup(hs.Close)
	return x402http.NewHTTPFacilitatorClient(&x402http.FacilitatorConfig{URL: hs.URL})
}

// Sign signs msg with Key at the account Node reports.
func Sign(msg vm.MsgCall) ([]byte, error) {
	tx := std.Tx{Msgs: []std.Msg{msg}, Fee: std.NewFee(30_000_000, std.NewCoin("ugnot", 60000))}
	sb, err := tx.GetSignBytes(ChainID, number, sequence)
	if err != nil {
		return nil, err
	}
	sig, err := Key().Sign(sb)
	if err != nil {
		return nil, err
	}
	tx.Signatures = []std.Signature{{PubKey: Key().PubKey(), Signature: sig}}
	return amino.Marshal(tx)
}

// Payer pays from grant 7 on ChainID through escrow; mutate, when set,
// changes each call before it is signed.
func Payer(escrow string, mutate func(*vm.MsgCall)) *mppgno.Payer {
	return &mppgno.Payer{
		Grant: "7", ChainID: ChainID, Escrow: escrow, Caller: Caller(),
		Sign: func(_ context.Context, msg vm.MsgCall) ([]byte, error) {
			if mutate != nil {
				mutate(&msg)
			}
			return Sign(msg)
		},
	}
}
