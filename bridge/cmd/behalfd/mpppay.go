package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/gnolang/gno/gno.land/pkg/sdk/vm"
	"github.com/tempoxyz/mpp-go/pkg/client"
	"github.com/tempoxyz/mpp-go/pkg/mpp"

	"behalf/bridge/internal/chain"
	"behalf/bridge/internal/mppgno"
	"behalf/bridge/internal/session"
)

// mppPay pays one MPP gno charge with a session key: POST url, sign the
// challenge's Authorize, send it once. Exit 0 when paid, 1 when refused, 2 on
// errors.
func mppPay(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("mpp-pay", flag.ContinueOnError)
	fs.SetOutput(stderr)
	rpc := fs.String("rpc", "http://127.0.0.1:26657", "node RPC (reads the key's account sequence)")
	keyFile := fs.String("key", "", "session key file (behalfd session create)")
	grant := fs.String("grant", "", "grant id the session key pays from")
	escrow := fs.String("escrow", "", "Behalf realm path; challenges naming another are refused")
	maxAmount := fs.Int64("max-amount", 0, "refuse challenges charging more ugnot (required, > 0)")
	payee := fs.String("payee", "", "refuse challenges paying another recipient (realm path or g1 address)")
	gasFee := fs.String("gas-fee", "60000ugnot", "Authorize tx fee")
	gasWanted := fs.Int64("gas-wanted", 30_000_000, "Authorize tx gas limit")
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 || *keyFile == "" || *grant == "" || *escrow == "" || *maxAmount <= 0 {
		fmt.Fprintln(stderr, "usage: behalfd mpp-pay -key <session key file> -grant <gid> -escrow <behalf realm> -max-amount <ugnot> [-payee <realm>] [-rpc URL] <url>")
		return 2
	}
	kf, err := session.ReadKeyFile(*keyFile)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	signer, err := kf.Signer()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	c, err := chain.New(*rpc, kf.ChainID)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	defer c.Close()
	payer := &mppgno.Payer{
		Grant: *grant, ChainID: kf.ChainID, Escrow: *escrow, Caller: signer.Caller(), MaxAmount: *maxAmount, Payee: *payee,
		Sign: func(_ context.Context, msg vm.MsgCall) ([]byte, error) {
			return c.Sign(signer, chain.TxOpts{GasFee: *gasFee, GasWanted: *gasWanted}, msg)
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fs.Arg(0), nil)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	// One payment attempt: a refused credential (approval pending, replay)
	// is reported, never re-signed.
	resp, err := client.New([]client.Method{payer}, client.WithMaxRetries(1)).Do(req)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	fmt.Fprintf(stderr, "HTTP %d\n", resp.StatusCode)
	if raw, err := mpp.B64Decode(resp.Header.Get(mpp.HeaderPaymentReceipt)); err == nil && raw != nil {
		bz, _ := json.Marshal(raw)
		fmt.Fprintf(stderr, "Payment-Receipt: %s\n", bz)
	}
	stdout.Write(body)
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}
