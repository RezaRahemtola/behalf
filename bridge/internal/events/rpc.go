package events

import (
	"context"
	"encoding/base64"
	"fmt"

	gnochain "github.com/gnolang/gno/gnovm/stdlibs/chain"
	abci "github.com/gnolang/gno/tm2/pkg/bft/abci/types"
	rpcclient "github.com/gnolang/gno/tm2/pkg/bft/rpc/client"
	ctypes "github.com/gnolang/gno/tm2/pkg/bft/rpc/core/types"
	"github.com/gnolang/gno/tm2/pkg/bft/types"
)

// BlockSource reads committed blocks.
type BlockSource interface {
	// Head is the latest committed height.
	Head(ctx context.Context) (int64, error)
	// Events returns the gno events of the successful txs at height, in
	// (tx, event) order.
	Events(ctx context.Context, height int64) ([]Event, error)
}

// rangeSource reads the events of several blocks at once.
type rangeSource interface {
	// EventsRange returns the gno events of the successful txs at heights
	// from..to (at most rpcBatch blocks), in chain order.
	EventsRange(ctx context.Context, from, to int64) ([]Event, error)
}

// blockEvents reads the events of blocks from..to.
func blockEvents(ctx context.Context, b BlockSource, from, to int64) ([]Event, error) {
	if r, ok := b.(rangeSource); ok {
		return r.EventsRange(ctx, from, to)
	}
	var out []Event
	for h := from; h <= to; h++ {
		evs, err := b.Events(ctx, h)
		if err != nil {
			return nil, fmt.Errorf("height %d: %w", h, err)
		}
		out = append(out, evs...)
	}
	return out, nil
}

// RPCBlocks reads blocks from a node's RPC.
type RPCBlocks struct{ RPC *rpcclient.RPCClient }

func (b RPCBlocks) Head(ctx context.Context) (int64, error) {
	st, err := b.RPC.Status(ctx, nil)
	if err != nil {
		return 0, err
	}
	return st.SyncInfo.LatestBlockHeight, nil
}

func (b RPCBlocks) Events(ctx context.Context, height int64) ([]Event, error) {
	return b.EventsRange(ctx, height, height)
}

// EventsRange takes one request for the block metas of from..to, and one
// batch for the blocks and results of those holding txs.
func (b RPCBlocks) EventsRange(ctx context.Context, from, to int64) ([]Event, error) {
	info, err := b.RPC.BlockchainInfo(ctx, from, to)
	if err != nil {
		return nil, fmt.Errorf("blockchain info: %w", err)
	}
	var heights []int64
	for _, m := range info.BlockMetas {
		if m != nil && m.Header.NumTxs > 0 {
			heights = append(heights, m.Header.Height)
		}
	}
	if len(heights) == 0 {
		return nil, nil
	}
	batch := b.RPC.NewBatch()
	for _, h := range heights {
		if err := batch.Block(&h); err != nil {
			return nil, err
		}
		if err := batch.BlockResults(&h); err != nil {
			return nil, err
		}
	}
	res, err := batch.Send(ctx)
	if err != nil {
		return nil, fmt.Errorf("blocks: %w", err)
	}
	blocks := map[int64]*ctypes.ResultBlock{}
	results := map[int64]*ctypes.ResultBlockResults{}
	for _, r := range res {
		switch r := r.(type) {
		case *ctypes.ResultBlock:
			if r.Block != nil {
				blocks[r.Block.Height] = r
			}
		case *ctypes.ResultBlockResults:
			results[r.Height] = r
		}
	}
	var out []Event
	for _, h := range heights {
		blk, rs := blocks[h], results[h]
		if blk == nil || rs == nil || rs.Results == nil {
			return nil, fmt.Errorf("height %d: block or results missing", h)
		}
		evs, err := txEvents(h, blk.Block.Data.Txs, rs.Results.DeliverTxs)
		if err != nil {
			return nil, err
		}
		out = append(out, evs...)
	}
	return out, nil
}

func txEvents(height int64, txs types.Txs, dtxs []abci.ResponseDeliverTx) ([]Event, error) {
	if len(dtxs) != len(txs) {
		return nil, fmt.Errorf("height %d: %d txs but %d results", height, len(txs), len(dtxs))
	}
	var out []Event
	for i, tx := range txs {
		if dtxs[i].IsErr() {
			continue
		}
		hash := base64.StdEncoding.EncodeToString(tx.Hash())
		for j, raw := range dtxs[i].Events {
			ev, ok := raw.(gnochain.Event)
			if !ok {
				continue
			}
			attrs := make(map[string]string, len(ev.Attributes))
			for _, a := range ev.Attributes {
				if _, dup := attrs[a.Key]; !dup {
					attrs[a.Key] = a.Value
				}
			}
			out = append(out, Event{
				Type: ev.Type, PkgPath: ev.PkgPath, Attrs: attrs,
				TxHash: hash, Height: height, TxIndex: i, Index: j,
			})
		}
	}
	return out, nil
}
