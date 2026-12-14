package events

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// maxHistoryPages bounds one History call: each indexer page holds at most
// 10000 txs.
const maxHistoryPages = 50

// cached is a height read over the network, shared for cacheTTL. Holding mu
// through the read makes concurrent callers wait for one request.
type cached struct {
	mu sync.Mutex
	v  int64
	at time.Time
}

const cacheTTL = time.Second

func (c *cached) set(v int64) {
	c.mu.Lock()
	c.v, c.at = v, time.Now()
	c.mu.Unlock()
}

func (c *cached) get(ctx context.Context, read func(context.Context) (int64, error)) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.at.IsZero() && time.Since(c.at) < cacheTTL {
		return c.v, nil
	}
	v, err := read(ctx)
	if err != nil {
		return 0, err
	}
	c.v, c.at = v, time.Now()
	return v, nil
}

func (f *Feed) heights() (head, indexed int64) {
	f.mu.Lock()
	h := f.hub
	f.mu.Unlock()
	if h == nil {
		return 0, 0
	}
	return h.heights()
}

// Head returns the latest committed height: the open subscriptions' recent
// view when there is one, else the node's (cached briefly).
func (f *Feed) Head(ctx context.Context) (int64, error) {
	if head, _ := f.heights(); head > 0 {
		return head, nil
	}
	return f.head.get(ctx, f.cfg.Blocks.Head)
}

// IndexedHeight is the last height History serves in full: the indexer's
// latest block, or the node head when the feed has no indexer. Scans that
// stop at it never skip blocks the indexer has not reached yet.
func (f *Feed) IndexedHeight(ctx context.Context) (int64, error) {
	if f.cfg.IndexerWS == "" {
		return f.Head(ctx)
	}
	if _, indexed := f.heights(); indexed > 0 {
		return indexed, nil
	}
	return f.indexed.get(ctx, f.queryIndexedHeight)
}

// startHead is the height a first subscription starts after: the indexer's,
// else the node's. It runs with f.mu held, while no hub runs.
func (f *Feed) startHead(ctx context.Context) (int64, error) {
	if f.cfg.IndexerWS != "" {
		if h, err := f.indexed.get(ctx, f.queryIndexedHeight); err == nil {
			return h, nil
		}
	}
	h, err := f.head.get(ctx, f.cfg.Blocks.Head)
	if err != nil {
		return 0, fmt.Errorf("events: head: %w", err)
	}
	return h, nil
}

func (f *Feed) queryIndexedHeight(ctx context.Context) (int64, error) {
	var out struct {
		Data struct {
			LatestBlockHeight *int64 `json:"latestBlockHeight"`
		} `json:"data"`
	}
	raw, err := gqlPost(ctx, f.hc, httpURL(f.cfg.IndexerWS), "{ latestBlockHeight }", 1<<16)
	if err != nil {
		return 0, fmt.Errorf("indexer height: %w", err)
	}
	if err := json.Unmarshal(raw, &out); err != nil || out.Data.LatestBlockHeight == nil {
		return 0, fmt.Errorf("indexer height: no height in %.200s", raw)
	}
	return *out.Data.LatestBlockHeight, nil
}

// RateLimitedError is an HTTP 429 from the indexer.
type RateLimitedError struct{ Wait time.Duration }

func (e *RateLimitedError) Error() string {
	return fmt.Sprintf("indexer rate limited (HTTP 429), retry after %s", e.Wait)
}

// RetryAfter is the indexer's Retry-After, 0 when absent.
func (e *RateLimitedError) RetryAfter() time.Duration { return e.Wait }

// gqlPost runs a GraphQL query and returns the body of a 200 response.
func gqlPost(ctx context.Context, hc *http.Client, url, query string, limit int64) ([]byte, error) {
	body, _ := json.Marshal(map[string]string{"query": query})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		var wait time.Duration
		if s, err := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After"))); err == nil && s > 0 {
			wait = time.Duration(s) * time.Second
		}
		return nil, &RateLimitedError{Wait: wait}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d: %.200s", resp.StatusCode, raw)
	}
	return raw, nil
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
		for h := from; h <= to; h += rpcBatch {
			evs, err := blockEvents(ctx, f.cfg.Blocks, h, min(to, h+rpcBatch-1))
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
	return indexerHistory(ctx, f.hc, httpURL(f.cfg.IndexerWS), m, from, to)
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

// historyQuery selects the successful txs at heights from..to with an event
// m matches (every tx for the zero matcher).
func historyQuery(m matcher, from, to int64) string {
	ev := ""
	if m.pkg != "" {
		ev = `, response:{events:{GnoEvent:{` + eventFilter(m.pkg, typeList(m)) + `}}}`
	}
	return `query { getTransactions(where:{success:{eq:true}, block_height:{gt:` + fmt.Sprint(from-1) + `, lt:` + fmt.Sprint(to+1) + `}` +
		ev + `}, order:{heightAndIndex:ASC}) ` + txFields + ` }`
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
func indexerHistory(ctx context.Context, hc *http.Client, url string, m matcher, from, to int64) ([]Event, error) {
	var out []Event
	for page := 0; from <= to; page++ {
		if page == maxHistoryPages {
			return nil, fmt.Errorf("indexer history: more than %d pages from height %d", maxHistoryPages, from)
		}
		raw, err := gqlPost(ctx, hc, url, historyQuery(m, from, to), 256<<20)
		if err != nil {
			return nil, fmt.Errorf("indexer history: %w", err)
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
