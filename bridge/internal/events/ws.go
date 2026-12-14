package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

// graphql-transport-ws subscription ids.
const (
	idTx    = "tx"
	idBlock = "block"
)

var errStall = errors.New("indexer stream stalled")

// txQuery selects every successful tx. The selection keeps every event (by
// __typename) so positions match the node's event indexes.
const txQuery = `subscription { getTransactions(where:{success:{eq:true}}) ` + txFields + ` }`

const txFields = `{ hash index block_height response { events { __typename ... on GnoEvent { type pkg_path attrs { key value } } } } }`

// eventFilter is the GnoEvent where-clause for pkg and types.
func eventFilter(pkg string, types []string) string {
	ev := "pkg_path:{eq:" + gqlString(pkg) + "}"
	switch len(types) {
	case 0:
	case 1:
		ev += ", type:{eq:" + gqlString(types[0]) + "}"
	default:
		alts := make([]string, len(types))
		for i, t := range types {
			alts[i] = "{type:{eq:" + gqlString(t) + "}}"
		}
		ev += ", _or:[" + strings.Join(alts, ",") + "]"
	}
	return ev
}

const blockQuery = `subscription { getBlocks(where:{}) { height } }`

func gqlString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

type wsMsg struct {
	ID      string          `json:"id,omitempty"`
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

type txPayload struct {
	Data struct {
		GetTransactions struct {
			Hash        string `json:"hash"`
			Index       int    `json:"index"`
			BlockHeight int64  `json:"block_height"`
			Response    struct {
				Events []struct {
					Typename string `json:"__typename"`
					Type     string `json:"type"`
					PkgPath  string `json:"pkg_path"`
					Attrs    []struct {
						Key   string `json:"key"`
						Value string `json:"value"`
					} `json:"attrs"`
				} `json:"events"`
			} `json:"response"`
		} `json:"getTransactions"`
	} `json:"data"`
}

type blockPayload struct {
	Data struct {
		GetBlocks struct {
			Height int64 `json:"height"`
		} `json:"getBlocks"`
	} `json:"data"`
}

// item is a decoded subscription message: a block heartbeat or a tx's events.
type item struct {
	height int64
	block  bool
	events []Event
}

// stream follows the indexer until the WebSocket fails; live reports whether
// it got past the backfill. The backfill reads the indexer's GraphQL up to
// the first block the stream reports, so nothing between h.next and the live
// stream is lost; on failure h.next rewinds to just before the last block
// heartbeat.
func (h *hub) stream(ctx context.Context) (live bool, err error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	d := websocket.Dialer{Subprotocols: []string{"graphql-transport-ws"}, HandshakeTimeout: 10 * time.Second}
	conn, _, err := d.DialContext(ctx, h.cfg.IndexerWS, nil)
	if err != nil {
		return false, fmt.Errorf("dial: %w", err)
	}
	go func() {
		<-ctx.Done()
		conn.Close()
	}()

	if err := handshake(conn); err != nil {
		return false, err
	}
	// The tx subscription goes first so it is live no later than the block
	// heartbeat that bounds the backfill.
	for _, sb := range []struct{ id, q string }{{idTx, txQuery}, {idBlock, blockQuery}} {
		p, _ := json.Marshal(map[string]string{"query": sb.q})
		if err := conn.WriteJSON(wsMsg{ID: sb.id, Type: "subscribe", Payload: p}); err != nil {
			return false, fmt.Errorf("subscribe: %w", err)
		}
	}

	items := make(chan item, 256)
	errc := make(chan error, 1)
	go read(ctx, conn, items, errc)

	var (
		started bool
		last    int64 // highest block heartbeat
		lastTx  int64 // highest tx item height, or the first streamed height
		pending []Event
	)
	stall := time.NewTimer(h.cfg.StallTimeout)
	defer stall.Stop()
	// rewind sets where polling resumes: never past the last tx the stream
	// delivered (later txs of its block may be lost) nor closer than
	// resumeMargin to the last heartbeat, whichever is lower.
	rewind := func() {
		if !started {
			return
		}
		if to := min(last-resumeMargin, lastTx); to > h.next {
			h.next = to
		}
	}
	for {
		select {
		case <-ctx.Done():
			return started, ctx.Err()
		case err := <-errc:
			rewind()
			return started, err
		case <-stall.C:
			rewind()
			return started, errStall
		case it := <-items:
			if !it.block {
				if !started {
					pending = append(pending, it.events...)
					continue
				}
				lastTx = max(lastTx, it.height)
				for _, e := range it.events {
					h.emit(e)
				}
				continue
			}
			stall.Reset(h.cfg.StallTimeout)
			if !started {
				if err := h.fillIndexed(ctx, it.height); err != nil {
					return false, fmt.Errorf("backfill: %w", err)
				}
				started = true
				lastTx = h.next
				for _, e := range pending {
					lastTx = max(lastTx, e.Height)
				}
				h.log.Info("indexer stream live", "height", it.height)
				for _, e := range pending {
					h.emit(e)
				}
				pending = nil
			}
			if it.height > last {
				last = it.height
				h.sawIndexed(last)
				h.prune(min(last-keepBlocks, lastTx))
			}
		}
	}
}

func typeList(m matcher) []string {
	var ts []string
	for t := range m.types {
		ts = append(ts, t)
	}
	slices.Sort(ts)
	return ts
}

func handshake(conn *websocket.Conn) error {
	if err := conn.WriteJSON(wsMsg{Type: "connection_init", Payload: json.RawMessage(`{}`)}); err != nil {
		return fmt.Errorf("connection_init: %w", err)
	}
	conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	defer conn.SetReadDeadline(time.Time{})
	for {
		var m wsMsg
		if err := conn.ReadJSON(&m); err != nil {
			return fmt.Errorf("connection_ack: %w", err)
		}
		switch m.Type {
		case "connection_ack":
			return nil
		case "ping":
			if err := conn.WriteJSON(wsMsg{Type: "pong"}); err != nil {
				return err
			}
		default:
			return fmt.Errorf("connection_ack: got %q", m.Type)
		}
	}
}

// read decodes messages until the connection fails; it is the only writer
// after the subscriptions are sent (pongs).
func read(ctx context.Context, conn *websocket.Conn, items chan<- item, errc chan<- error) {
	fail := func(err error) {
		errc <- err
		conn.Close()
	}
	for {
		var m wsMsg
		if err := conn.ReadJSON(&m); err != nil {
			fail(err)
			return
		}
		switch m.Type {
		case "ping":
			if err := conn.WriteJSON(wsMsg{Type: "pong"}); err != nil {
				fail(err)
				return
			}
		case "pong", "ka":
		case "next":
			it, err := decode(m)
			if err != nil {
				fail(err)
				return
			}
			select {
			case items <- it:
			case <-ctx.Done():
				return
			}
		case "error":
			fail(fmt.Errorf("subscription %s: %s", m.ID, m.Payload))
			return
		case "complete":
			fail(fmt.Errorf("subscription %s completed", m.ID))
			return
		}
	}
}

func decode(m wsMsg) (item, error) {
	switch m.ID {
	case idBlock:
		var p blockPayload
		if err := json.Unmarshal(m.Payload, &p); err != nil {
			return item{}, fmt.Errorf("block payload: %w", err)
		}
		return item{block: true, height: p.Data.GetBlocks.Height}, nil
	case idTx:
		var p txPayload
		if err := json.Unmarshal(m.Payload, &p); err != nil {
			return item{}, fmt.Errorf("tx payload: %w", err)
		}
		tx := p.Data.GetTransactions
		it := item{height: tx.BlockHeight}
		for i, ev := range tx.Response.Events {
			if ev.Typename != "GnoEvent" {
				continue
			}
			attrs := make(map[string]string, len(ev.Attrs))
			for _, a := range ev.Attrs {
				if _, dup := attrs[a.Key]; !dup {
					attrs[a.Key] = a.Value
				}
			}
			it.events = append(it.events, Event{
				Type: ev.Type, PkgPath: ev.PkgPath, Attrs: attrs,
				TxHash: tx.Hash, Height: tx.BlockHeight, TxIndex: tx.Index, Index: i,
			})
		}
		return it, nil
	}
	return item{}, fmt.Errorf("unknown subscription id %q", m.ID)
}
