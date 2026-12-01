package chain

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gnolang/gno/gno.land/pkg/gnoland"
	"github.com/gnolang/gno/tm2/pkg/amino"
	abci "github.com/gnolang/gno/tm2/pkg/bft/abci/types"
	rpcclient "github.com/gnolang/gno/tm2/pkg/bft/rpc/client"
	ctypes "github.com/gnolang/gno/tm2/pkg/bft/rpc/core/types"
	"github.com/gnolang/gno/tm2/pkg/bft/types"
)

// fakeRPC is a node whose BroadcastTxCommit fails while the tx commits
// commitAfter Tx lookups later (never when commitAfter < 0).
type fakeRPC struct {
	rpcclient.Client

	mu          sync.Mutex
	addr        string
	seq         uint64
	height      int64
	commitAfter int
	lookups     int
	committed   map[string]bool
	queried     []uint64 // account sequence served to each signing
	broadcasts  int
	block       chan struct{} // when set, BroadcastTxCommit waits on it
}

func (f *fakeRPC) ABCIQuery(_ context.Context, path string, _ []byte) (*ctypes.ResultABCIQuery, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !strings.HasPrefix(path, "auth/accounts/") {
		return nil, fmt.Errorf("unexpected query %s", path)
	}
	f.queried = append(f.queried, f.seq)
	acc := gnoland.GnoAccount{}
	acc.BaseAccount.AccountNumber = 7
	acc.BaseAccount.Sequence = f.seq
	bz, err := amino.MarshalJSON(acc)
	if err != nil {
		return nil, err
	}
	return &ctypes.ResultABCIQuery{Response: abci.ResponseQuery{ResponseBase: abci.ResponseBase{Data: bz}}}, nil
}

func (f *fakeRPC) BroadcastTxCommit(ctx context.Context, tx types.Tx) (*ctypes.ResultBroadcastTxCommit, error) {
	f.mu.Lock()
	f.broadcasts++
	n, block := f.broadcasts, f.block
	f.mu.Unlock()
	if n == 1 {
		if block != nil {
			select {
			case <-block:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return nil, errors.New("read: connection reset")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	return &ctypes.ResultBroadcastTxCommit{DeliverTx: abci.ResponseDeliverTx{ResponseBase: abci.ResponseBase{Data: []byte(`("second" string)`)}}}, nil
}

func (f *fakeRPC) Tx(_ context.Context, hash []byte) (*ctypes.ResultTx, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookups++
	k := string(hash)
	if !f.committed[k] && f.commitAfter >= 0 && f.lookups > f.commitAfter {
		f.committed[k] = true
		f.seq++
	}
	if !f.committed[k] {
		return nil, fmt.Errorf("Could not find tx result for hash #%X", hash)
	}
	return &ctypes.ResultTx{Height: f.height, TxResult: abci.ResponseDeliverTx{ResponseBase: abci.ResponseBase{Data: []byte(`("first" string)`)}}}, nil
}

func (f *fakeRPC) Status(context.Context, *int64) (*ctypes.ResultStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.height++
	st := &ctypes.ResultStatus{}
	st.SyncInfo.LatestBlockHeight = f.height
	return st, nil
}

func testClient(t *testing.T, commitAfter int) (*Client, *fakeRPC, Signer) {
	t.Helper()
	s, err := MnemonicSigner("source bonus chronic canvas draft south burst lottery vacant surface solve popular case indicate oppose farm nothing bullet exhibit title speed wink action roast")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeRPC{commitAfter: commitAfter, committed: map[string]bool{}}
	c := newClient(f, "dev")
	c.settlePoll = time.Millisecond
	c.settleBlocks = 20
	return c, f, s
}

func call(c *Client, ctx context.Context, s Signer) (string, string, error) {
	return c.Call(ctx, s, "gno.land/r/test/x", "Do", "a")
}

func TestBroadcastErrorSettlesBeforeNextTx(t *testing.T) {
	c, f, s := testClient(t, 3)
	ctx := context.Background()
	done := make(chan struct{})
	var res string
	var err error
	go func() {
		defer close(done)
		res, _, err = call(c, ctx, s)
	}()
	// A second tx of the same key waits for the first to settle.
	time.Sleep(5 * time.Millisecond)
	res2, _, err2 := call(c, ctx, s)
	<-done
	if err != nil || res != "first" {
		t.Fatalf("first: %q, %v", res, err)
	}
	if err2 != nil || res2 != "second" {
		t.Fatalf("second: %q, %v", res2, err2)
	}
	if fmt.Sprint(f.queried) != "[0 1]" {
		t.Fatalf("sequences signed with %v, want [0 1]", f.queried)
	}
}

func TestBroadcastUnknownOutcome(t *testing.T) {
	c, f, s := testClient(t, -1)
	_, hash, err := call(c, context.Background(), s)
	var ue *UnknownError
	if !errors.Is(err, ErrBroadcastUnknown) || !errors.As(err, &ue) || ue.Hash != hash || hash == "" {
		t.Fatalf("got %v (hash %q)", err, hash)
	}
	if f.lookups < 2 {
		t.Fatalf("only %d lookups", f.lookups)
	}
}

func TestBroadcastCancelKeepsKeyLocked(t *testing.T) {
	c, f, s := testClient(t, 10)
	f.block = make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	errc := make(chan error, 1)
	go func() {
		_, _, err := call(c, ctx, s)
		errc <- err
	}()
	time.Sleep(5 * time.Millisecond)
	cancel()
	if err := <-errc; !errors.Is(err, ErrBroadcastUnknown) {
		t.Fatalf("cancelled call: %v", err)
	}
	// The background settle still owns the key: the next tx signs only after
	// the first one committed.
	if _, _, err := call(c, context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(f.queried) != "[0 1]" {
		t.Fatalf("sequences signed with %v, want [0 1]", f.queried)
	}
}

func TestQEvalCallQuotes(t *testing.T) {
	q := &qevalRPC{}
	c := newClient(q, "dev")
	if _, err := c.QEvalCall(context.Background(), "gno.land/r/x", "GetTaskStatus", `a") + Evil("`); err != nil {
		t.Fatal(err)
	}
	if want := `gno.land/r/x.GetTaskStatus("a\") + Evil(\"")`; q.data != want {
		t.Fatalf("expr %s, want %s", q.data, want)
	}
	if _, err := c.QEvalCall(context.Background(), "gno.land/r/x", "F()+G", "a"); err == nil {
		t.Fatal("bad function name accepted")
	}
}

type qevalRPC struct {
	rpcclient.Client
	data string
}

func (q *qevalRPC) ABCIQuery(_ context.Context, _ string, data []byte) (*ctypes.ResultABCIQuery, error) {
	q.data = string(data)
	return &ctypes.ResultABCIQuery{Response: abci.ResponseQuery{ResponseBase: abci.ResponseBase{Data: []byte(`("{}" string)`)}}}, nil
}
