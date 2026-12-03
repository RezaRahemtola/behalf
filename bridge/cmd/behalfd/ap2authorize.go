package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/gnolang/gno/gno.land/pkg/sdk/vm"
	"github.com/gnolang/gno/tm2/pkg/std"

	"behalf/bridge/internal/chain"
	"behalf/bridge/internal/session"
)

// ap2Authorize sends one behalf.AuthorizeAP2 signed by a session key and
// prints {"result","hold","tx"} as JSON. Exit 0 when a hold was placed, 1 when
// the realm answered anything else (refusal or needs_approval), 2 on errors.
func ap2Authorize(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("ap2-authorize", flag.ContinueOnError)
	fs.SetOutput(stderr)
	rpc := fs.String("rpc", "http://127.0.0.1:26657", "node RPC")
	keyFile := fs.String("key", "", "session key file (behalfd session create)")
	escrow := fs.String("escrow", "", "Behalf realm path")
	grant := fs.Uint64("grant", 0, "AP2-bound grant id")
	payee := fs.String("payee", "", "payee (realm path or g1 address)")
	amount := fs.Int64("amount", 0, "ugnot")
	paymentID := fs.String("payment-id", "", "payment id (the closed mandate's transaction_id)")
	deadline := fs.Int64("deadline", 0, "capture deadline, unix seconds")
	ref := fs.String("ref", "", "hold ref (optional)")
	closed := fs.String("closed", "", "sha256 of the closed mandate, 64 lowercase hex")
	attestation := fs.String("attestation", "", "verifier ed25519 signature, 128 hex")
	maxDeposit := fs.String("max-deposit", "500000ugnot", "storage deposit cap")
	gasFee := fs.String("gas-fee", "60000ugnot", "tx fee")
	gasWanted := fs.Int64("gas-wanted", 30_000_000, "tx gas limit")
	if err := fs.Parse(args); err != nil || fs.NArg() != 0 || *keyFile == "" || *escrow == "" || *grant == 0 ||
		*payee == "" || *amount <= 0 || *paymentID == "" || *deadline <= 0 || *closed == "" || *attestation == "" {
		fmt.Fprintln(stderr, "usage: behalfd ap2-authorize -key <session key file> -escrow <behalf realm> -grant <gid> -payee <p> -amount <ugnot> -payment-id <id> -deadline <unix> [-ref <ref>] -closed <hex> -attestation <hex> [-rpc URL]")
		return 2
	}
	// Malformed hex panics in the realm, which still costs the fee.
	if !isHex(*closed, 32, true) || !isHex(*attestation, 64, false) {
		fmt.Fprintln(stderr, "ap2-authorize: -closed must be 64 lowercase hex, -attestation 128 hex")
		return 2
	}
	deposit, err := std.ParseCoins(*maxDeposit)
	if err != nil {
		fmt.Fprintln(stderr, "max-deposit:", err)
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
	msg := vm.MsgCall{
		Caller: signer.Caller(), MaxDeposit: deposit, PkgPath: *escrow, Func: "AuthorizeAP2",
		Args: []string{strconv.FormatUint(*grant, 10), *payee, strconv.FormatInt(*amount, 10), *paymentID,
			strconv.FormatInt(*deadline, 10), *ref, *closed, *attestation},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	data, hash, err := c.Broadcast(ctx, signer, chain.TxOpts{GasFee: *gasFee, GasWanted: *gasWanted}, msg)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	res, err := chain.First(string(data))
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	out := struct {
		Result string `json:"result"`
		Hold   string `json:"hold,omitempty"`
		Tx     string `json:"tx"`
	}{Result: res, Tx: hash}
	hold, ok := strings.CutPrefix(res, "ok:")
	if ok {
		out.Hold = hold
	}
	bz, _ := json.Marshal(out)
	fmt.Fprintln(stdout, string(bz))
	if !ok {
		return 1
	}
	return 0
}

// isHex reports whether s is n bytes of hex (lowercase only when lower).
func isHex(s string, n int, lower bool) bool {
	if len(s) != 2*n || lower && strings.ToLower(s) != s {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}
