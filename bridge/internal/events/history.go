package events

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// maxHistoryPages bounds one History call: each indexer page holds at most
// 10000 txs.
const maxHistoryPages = 50

// Head returns the latest committed height.
func (f *Feed) Head(ctx context.Context) (int64, error) { return f.cfg.Blocks.Head(ctx) }

// IndexedHeight is the last height History serves in full: the indexer's
// latest block, or the node head when the feed has no indexer. Scans that
// stop at it never skip blocks the indexer has not reached yet.
func (f *Feed) IndexedHeight(ctx context.Context) (int64, error) {
	if f.cfg.IndexerWS == "" {
		return f.Head(ctx)
	}
	body := []byte(`{"query":"{ latestBlockHeight }"}`)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, httpURL(f.cfg.IndexerWS), bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return 0, fmt.Errorf("indexer height: %w", err)
	}
	defer resp.Body.Close()
	var out struct {
		Data struct {
			LatestBlockHeight *int64 `json:"latestBlockHeight"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&out); err != nil || resp.StatusCode != http.StatusOK || out.Data.LatestBlockHeight == nil {
		return 0, fmt.Errorf("indexer height: HTTP %d: %v", resp.StatusCode, err)
	}
	return *out.Data.LatestBlockHeight, nil
}

// History returns pkgPath's events of the given types (all when empty) at
// heights from..to inclusive, oldest first: from the indexer's
// getTransactions query, or by reading every block when the feed has no
// indexer (keep that range short).
func (f *Feed) History(ctx context.Context, pkgPath string, types []string, from, to int64) ([]Event, error) {
	if pkgPath == "" {
		return nil, errors.New("events: empty pkgPath")
	}
	from = max(from, 1)
	if from > to {
		return nil, nil
	}
	m := newMatcher(pkgPath, types)
	if f.cfg.IndexerWS == "" {
		var out []Event
		for h := from; h <= to; h++ {
			evs, err := f.cfg.Blocks.Events(ctx, h)
			if err != nil {
				return nil, fmt.Errorf("height %d: %w", h, err)
			}
			for _, e := range evs {
				if m.ok(e.PkgPath, e.Type) {
					out = append(out, e)
				}
			}
		}
		return out, nil
	}
	return indexerHistory(ctx, httpURL(f.cfg.IndexerWS), m, from, to)
}

// httpURL maps the indexer's GraphQL WebSocket URL to its HTTP endpoint.
func httpURL(ws string) string {
	switch {
	case strings.HasPrefix(ws, "wss://"):
		return "https://" + strings.TrimPrefix(ws, "wss://")
	case strings.HasPrefix(ws, "ws://"):
		return "http://" + strings.TrimPrefix(ws, "ws://")
	}
	return ws
}

func historyQuery(m matcher, from, to int64) string {
	return `query { getTransactions(where:{success:{eq:true}, block_height:{gt:` + fmt.Sprint(from-1) + `, lt:` + fmt.Sprint(to+1) + `}, ` +
		`response:{events:{GnoEvent:{` + eventFilter(m.pkg, typeList(m)) + `}}}}, order:{heightAndIndex:ASC}) ` +
		`{ hash index block_height response { events { __typename ... on GnoEvent { type pkg_path attrs { key value } } } } } }`
}

type historyResponse struct {
	Data struct {
		GetTransactions []json.RawMessage `json:"getTransactions"`
	} `json:"data"`
	Errors []struct {
		Message    string `json:"message"`
		Extensions struct {
			Code                    string `json:"code"`
			LastCompleteBlockHeight int64  `json:"lastCompleteBlockHeight"`
		} `json:"extensions"`
	} `json:"errors"`
}

// indexerHistory pages through the query: a result cut at the indexer's cap
// names the last height it holds in full, and the next page starts after it.
func indexerHistory(ctx context.Context, url string, m matcher, from, to int64) ([]Event, error) {
	hc := &http.Client{Timeout: 60 * time.Second}
	var out []Event
	for page := 0; from <= to; page++ {
		if page == maxHistoryPages {
			return nil, fmt.Errorf("indexer history: more than %d pages from height %d", maxHistoryPages, from)
		}
		body, _ := json.Marshal(map[string]string{"query": historyQuery(m, from, to)})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := hc.Do(req)
		if err != nil {
			return nil, fmt.Errorf("indexer history: %w", err)
		}
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("indexer history: %w", err)
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("indexer history: HTTP %d: %.200s", resp.StatusCode, raw)
		}
		var hr historyResponse
		if err := json.Unmarshal(raw, &hr); err != nil {
			return nil, fmt.Errorf("indexer history: %w", err)
		}
		next := to + 1
		for _, e := range hr.Errors {
			if e.Extensions.Code == "MAX_ELEMENTS_REACHED" && e.Extensions.LastCompleteBlockHeight >= from {
				next = e.Extensions.LastCompleteBlockHeight + 1
				continue
			}
			return nil, fmt.Errorf("indexer history: %s", e.Message)
		}
		for _, tx := range hr.Data.GetTransactions {
			p, _ := json.Marshal(map[string]any{"data": map[string]json.RawMessage{"getTransactions": tx}})
			it, err := decode(wsMsg{ID: idTx, Payload: p})
			if err != nil {
				return nil, err
			}
			if it.height >= next {
				continue
			}
			for _, e := range it.events {
				if m.ok(e.PkgPath, e.Type) {
					out = append(out, e)
				}
			}
		}
		from = next
	}
	return out, nil
}
