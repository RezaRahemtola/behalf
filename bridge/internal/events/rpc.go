package events

import (
	"context"
	"encoding/base64"
	"fmt"

	gnochain "github.com/gnolang/gno/gnovm/stdlibs/chain"
	rpcclient "github.com/gnolang/gno/tm2/pkg/bft/rpc/client"
)

// BlockSource reads committed blocks.
type BlockSource interface {
	// Head is the latest committed height.
	Head(ctx context.Context) (int64, error)
	// Events returns the gno events of the successful txs at height, in
	// (tx, event) order.
	Events(ctx context.Context, height int64) ([]Event, error)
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
	blk, err := b.RPC.Block(ctx, &height)
	if err != nil {
		return nil, fmt.Errorf("block: %w", err)
	}
	txs := blk.Block.Data.Txs
	if len(txs) == 0 {
		return nil, nil
	}
	res, err := b.RPC.BlockResults(ctx, &height)
	if err != nil {
		return nil, fmt.Errorf("block results: %w", err)
	}
	dtxs := res.Results.DeliverTxs
	if len(dtxs) != len(txs) {
		return nil, fmt.Errorf("%d txs but %d results", len(txs), len(dtxs))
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
