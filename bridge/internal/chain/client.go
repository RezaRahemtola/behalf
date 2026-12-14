// Package chain is the bridge's gno.land client: signed MsgCalls (plain or
// session keys) and read-only queries.
package chain

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gnolang/gno/gno.land/pkg/gnoclient"
	"github.com/gnolang/gno/gno.land/pkg/sdk/vm"
	"github.com/gnolang/gno/tm2/pkg/amino"
	rpcclient "github.com/gnolang/gno/tm2/pkg/bft/rpc/client"
	"github.com/gnolang/gno/tm2/pkg/bft/types"
	"github.com/gnolang/gno/tm2/pkg/std"
)

// TxOpts sets the fee, gas and coins of one tx. Zero fields take the client's
// defaults.
type TxOpts struct {
	GasFee    string // e.g. "100000ugnot"
	GasWanted int64
	Send      string // coins sent with a MsgCall, e.g. "1000000ugnot"
	Memo      string
}

// TxError is a tx that reached the node and failed in CheckTx or DeliverTx.
// Hash is set once the tx was hashed, so the failure can be looked up.
type TxError struct {
	Hash  string
	Phase string // "check" or "deliver"
	Log   string
	Err   error
}

func (e *TxError) Error() string {
	return fmt.Sprintf("tx %s %s failed: %v: %s", e.Hash, e.Phase, e.Err, e.Log)
}

func (e *TxError) Unwrap() error { return e.Err }

// ErrBroadcastUnknown means a broadcast's outcome could not be established:
// the tx may still commit. Errors carrying it are *UnknownError.
var ErrBroadcastUnknown = errors.New("tx outcome unknown")

// UnknownError is a broadcast whose tx was not found committed within the
// settle bound after the RPC call failed or was cancelled.
type UnknownError struct {
	Hash string
	Err  error // the broadcast error
}

func (e *UnknownError) Error() string {
	return fmt.Sprintf("tx %s: %v: %v", e.Hash, ErrBroadcastUnknown, e.Err)
}

func (e *UnknownError) Unwrap() []error { return []error{ErrBroadcastUnknown, e.Err} }

// Client talks to one gno.land node over RPC.
type Client struct {
	rpc     rpcclient.Client
	http    *rpcclient.RPCClient
	chainID string
	def     TxOpts

	// After an unknown broadcast outcome the key stays locked until the tx is
	// found or settleBlocks blocks pass (at most settleTimeout); a sequence is
	// never reused while its tx may still commit.
	settleBlocks  int64
	settleTimeout time.Duration
	settlePoll    time.Duration

	mu    sync.Mutex
	locks map[string]*sync.Mutex

	lim *Limiter
}

// Option configures a Client.
type Option func(*Client)

// WithGas sets the default fee and gas wanted.
func WithGas(fee string, wanted int64) Option {
	return func(c *Client) { c.def.GasFee, c.def.GasWanted = fee, wanted }
}

// WithLimiter paces the client's node requests through l; without it New
// uses NewLimiter(DefaultRPCRate, DefaultRPCBurst, 0).
func WithLimiter(l *Limiter) Option { return func(c *Client) { c.lim = l } }

// Default node request rate of a Client.
const (
	DefaultRPCRate  = 5
	DefaultRPCBurst = 20
)

// New connects to the node RPC at remote (e.g. "http://127.0.0.1:26657").
// Every request over http(s) goes through the client's Limiter.
func New(remote, chainID string, opts ...Option) (*Client, error) {
	c := newClient(nil, chainID, opts...)
	if c.lim == nil {
		c.lim = NewLimiter(DefaultRPCRate, DefaultRPCBurst, 0)
	}
	var rpc *rpcclient.RPCClient
	if u, ok := httpURL(remote); ok {
		rpc = rpcclient.NewRPCClient(&limitedCaller{url: u, lim: c.lim, hc: &http.Client{
			Transport: &http.Transport{DisableCompression: true, Proxy: http.ProxyFromEnvironment, MaxIdleConnsPerHost: 16},
		}})
	} else {
		var err error
		if rpc, err = rpcclient.NewHTTPClient(remote); err != nil {
			return nil, fmt.Errorf("rpc client: %w", err)
		}
	}
	c.rpc, c.http = rpc, rpc
	return c, nil
}

// httpURL is remote as an http(s) URL; tcp:// and scheme-less host:port mean
// http. Unix sockets are not.
func httpURL(remote string) (string, bool) {
	scheme, rest, found := strings.Cut(remote, "://")
	if !found {
		scheme, rest = "tcp", remote
	}
	host, _, _ := strings.Cut(rest, "/")
	if host == "" {
		return "", false
	}
	switch scheme {
	case "http", "https":
		return remote, true
	case "tcp":
		return "http://" + rest, true
	}
	return "", false
}

func newClient(rpc rpcclient.Client, chainID string, opts ...Option) *Client {
	c := &Client{
		rpc:           rpc,
		chainID:       chainID,
		def:           TxOpts{GasFee: "100000ugnot", GasWanted: 50_000_000},
		settleBlocks:  5,
		settleTimeout: 2 * time.Minute,
		settlePoll:    500 * time.Millisecond,
		locks:         map[string]*sync.Mutex{},
	}
	for _, o := range opts {
		o(c)
	}
	return c
}

// RPC exposes the underlying node client.
func (c *Client) RPC() *rpcclient.RPCClient { return c.http }

// ChainID is the chain id txs are signed for.
func (c *Client) ChainID() string { return c.chainID }

// Close releases the RPC client.
func (c *Client) Close() error {
	if c.http == nil {
		return nil
	}
	return c.http.Close()
}

// Call sends pkg.fn(args...) signed by s with the default fee and returns the
// first return value (strings unquoted) and the base64 tx hash.
func (c *Client) Call(ctx context.Context, s Signer, pkg, fn string, args ...string) (res, txHash string, err error) {
	return c.CallWith(ctx, s, TxOpts{}, pkg, fn, args...)
}

// CallWith is Call with explicit tx options.
func (c *Client) CallWith(ctx context.Context, s Signer, o TxOpts, pkg, fn string, args ...string) (res, txHash string, err error) {
	var send std.Coins
	if o.Send != "" {
		if send, err = std.ParseCoins(o.Send); err != nil {
			return "", "", fmt.Errorf("send: %w", err)
		}
	}
	msg := vm.MsgCall{Caller: s.Caller(), Send: send, PkgPath: pkg, Func: fn, Args: args}
	data, txHash, err := c.Broadcast(ctx, s, o, msg)
	if err != nil {
		return "", txHash, err
	}
	res, err = First(string(data))
	if err != nil {
		return "", txHash, err
	}
	return res, txHash, nil
}

// Broadcast signs msgs with s and broadcasts them, waiting for the block. It
// returns the DeliverTx data and the base64 tx hash. Txs of one key are
// serialized so their sequence numbers never collide.
func (c *Client) Broadcast(ctx context.Context, s Signer, o TxOpts, msgs ...std.Msg) (data []byte, txHash string, err error) {
	if o.GasFee == "" {
		o.GasFee = c.def.GasFee
	}
	if o.GasWanted == 0 {
		o.GasWanted = c.def.GasWanted
	}
	fee, err := std.ParseCoin(o.GasFee)
	if err != nil {
		return nil, "", fmt.Errorf("gas fee: %w", err)
	}
	for _, m := range msgs {
		if err := m.ValidateBasic(); err != nil {
			return nil, "", err
		}
	}
	tx := std.Tx{Msgs: msgs, Fee: std.NewFee(o.GasWanted, fee), Memo: o.Memo}

	lock := c.keyLock(s.Key().String())
	lock.Lock()
	unlock := true
	defer func() {
		if unlock {
			lock.Unlock()
		}
	}()

	gc := &gnoclient.Client{Signer: s.gno(c.chainID), RPCClient: c.rpc}
	// Zero account number/sequence makes SignTx query them: the session
	// account (auth/accounts/<master>/session/<key>) for session signers.
	signed, err := gc.SignTx(tx, 0, 0)
	if err != nil {
		return nil, "", fmt.Errorf("sign: %w", err)
	}
	bz, err := amino.Marshal(signed)
	if err != nil {
		return nil, "", fmt.Errorf("marshal tx: %w", err)
	}
	txHash = HashTx(bz)
	bres, err := c.rpc.BroadcastTxCommit(ctx, bz)
	if err != nil {
		if ctx.Err() != nil {
			// The caller is gone; settle in the background, still holding
			// the key so no later tx reuses this sequence.
			unlock = false
			go func() {
				defer lock.Unlock()
				c.settle(txHash)
			}()
			return nil, txHash, &UnknownError{Hash: txHash, Err: err}
		}
		st, serr := c.settle(txHash)
		if serr != nil {
			return nil, txHash, &UnknownError{Hash: txHash, Err: errors.Join(err, serr)}
		}
		if st.Err != nil {
			return nil, txHash, st.Err
		}
		return st.Data, txHash, nil
	}
	if bres.CheckTx.IsErr() {
		return nil, txHash, &TxError{Hash: txHash, Phase: "check", Log: bres.CheckTx.Log, Err: bres.CheckTx.Error}
	}
	if bres.DeliverTx.IsErr() {
		return nil, txHash, &TxError{Hash: txHash, Phase: "deliver", Log: bres.DeliverTx.Log, Err: bres.DeliverTx.Error}
	}
	return bres.DeliverTx.Data, txHash, nil
}

// Sign signs msgs with s at its current account sequence and returns the
// amino-encoded tx, for another party (an x402 facilitator) to broadcast.
func (c *Client) Sign(s Signer, o TxOpts, msgs ...std.Msg) ([]byte, error) {
	fee, err := std.ParseCoin(o.GasFee)
	if err != nil {
		return nil, fmt.Errorf("gas fee: %w", err)
	}
	tx := std.Tx{Msgs: msgs, Fee: std.NewFee(o.GasWanted, fee), Memo: o.Memo}
	gc := &gnoclient.Client{Signer: s.gno(c.chainID), RPCClient: c.rpc}
	signed, err := gc.SignTx(tx, 0, 0)
	if err != nil {
		return nil, fmt.Errorf("sign: %w", err)
	}
	return amino.Marshal(signed)
}

// TxStatus is a committed tx.
type TxStatus struct {
	Height  int64
	Data    []byte
	GasUsed int64
	Err     *TxError // set when DeliverTx failed
}

// TxResult looks up a committed tx by base64 hash; (nil, nil) when the node
// has no such tx (yet).
func (c *Client) TxResult(ctx context.Context, hash string) (*TxStatus, error) {
	raw, err := base64.StdEncoding.DecodeString(hash)
	if err != nil {
		return nil, fmt.Errorf("tx hash: %w", err)
	}
	res, err := c.rpc.Tx(ctx, raw)
	if err != nil {
		// The node answers a missing hash with NoTxResultForHashError.
		if msg := err.Error(); strings.Contains(msg, "Could not find tx result") || strings.Contains(msg, "not found") {
			return nil, nil
		}
		return nil, err
	}
	st := &TxStatus{Height: res.Height, Data: res.TxResult.Data, GasUsed: res.TxResult.GasUsed}
	if res.TxResult.IsErr() {
		st.Err = &TxError{Hash: hash, Phase: "deliver", Log: res.TxResult.Log, Err: res.TxResult.Error}
	}
	return st, nil
}

// settle waits for hash to show up committed, for at most settleBlocks blocks
// past the current height or settleTimeout.
func (c *Client) settle(hash string) (*TxStatus, error) {
	ctx, cancel := context.WithTimeout(context.Background(), c.settleTimeout)
	defer cancel()
	start, _ := c.Height(ctx)
	var last error
	for {
		st, err := c.TxResult(ctx, hash)
		if st != nil {
			return st, nil
		}
		last = err
		if h, err := c.Height(ctx); err == nil && start > 0 && h >= start+c.settleBlocks {
			// One more lookup: the tx may be in the block just reached.
			if st, _ := c.TxResult(ctx, hash); st != nil {
				return st, nil
			}
			return nil, fmt.Errorf("not committed after %d blocks", c.settleBlocks)
		}
		select {
		case <-ctx.Done():
			return nil, errors.Join(errors.New("settle timeout"), last)
		case <-time.After(c.settlePoll):
		}
	}
}

func (c *Client) keyLock(addr string) *sync.Mutex {
	c.mu.Lock()
	defer c.mu.Unlock()
	l, ok := c.locks[addr]
	if !ok {
		l = &sync.Mutex{}
		c.locks[addr] = l
	}
	return l
}

// QEval evaluates the Gno expression expr in pkg and returns the first result,
// strings unquoted. expr must not embed untrusted input: use QEvalCall.
func (c *Client) QEval(ctx context.Context, pkg, expr string) (string, error) {
	raw, err := c.QEvalRaw(ctx, pkg, expr)
	if err != nil {
		return "", err
	}
	return First(raw)
}

// QEvalCall evaluates fn(args...) in pkg with every arg passed as a quoted
// string literal, so untrusted ids cannot alter the expression.
func (c *Client) QEvalCall(ctx context.Context, pkg, fn string, args ...string) (string, error) {
	if !isIdent(fn) {
		return "", fmt.Errorf("qeval: invalid function name %q", fn)
	}
	q := make([]string, len(args))
	for i, a := range args {
		q[i] = strconv.Quote(a)
	}
	return c.QEval(ctx, pkg, fn+"("+strings.Join(q, ", ")+")")
}

func isIdent(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if !(r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || i > 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}

// QEvalRaw is QEval returning the VM's raw `(<literal> <type>)` output.
func (c *Client) QEvalRaw(ctx context.Context, pkg, expr string) (string, error) {
	return c.query(ctx, "vm/qeval", pkg+"."+expr)
}

// Render returns pkg's Render(path) output.
func (c *Client) Render(ctx context.Context, pkg, path string) (string, error) {
	return c.query(ctx, "vm/qrender", pkg+":"+path)
}

// Height returns the latest committed block height.
func (c *Client) Height(ctx context.Context) (int64, error) {
	st, err := c.rpc.Status(ctx, nil)
	if err != nil {
		return 0, err
	}
	return st.SyncInfo.LatestBlockHeight, nil
}

// ErrQuery wraps an ABCI query that the node answered with an error.
var ErrQuery = errors.New("query failed")

func (c *Client) query(ctx context.Context, path, data string) (string, error) {
	qres, err := c.rpc.ABCIQuery(ctx, path, []byte(data))
	if err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	if qres.Response.Error != nil {
		return "", fmt.Errorf("%w: %s %q: %v: %s", ErrQuery, path, data, qres.Response.Error, qres.Response.Log)
	}
	return string(qres.Response.Data), nil
}

// HashTx returns the base64 hash of an amino-encoded tx, the form the
// tx-indexer reports.
func HashTx(bz []byte) string {
	return base64.StdEncoding.EncodeToString(types.Tx(bz).Hash())
}

// QFuncs returns pkg's exported functions as vm/qfuncs JSON.
func (c *Client) QFuncs(ctx context.Context, pkg string) (string, error) {
	return c.query(ctx, "vm/qfuncs", pkg)
}

// QDoc returns pkg's documentation as vm/qdoc JSON.
func (c *Client) QDoc(ctx context.Context, pkg string) (string, error) {
	return c.query(ctx, "vm/qdoc", pkg)
}
