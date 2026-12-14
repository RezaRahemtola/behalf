package events

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func keys(evs []Event) []string {
	var out []string
	for _, e := range evs {
		out = append(out, e.Key())
	}
	return out
}

func TestHistoryPollOnly(t *testing.T) {
	c := &fakeChain{}
	for i := 0; i < 12; i++ {
		c.produce()
	}
	f, _ := New(Config{Blocks: c})
	got, err := f.History(context.Background(), pkgA, []string{"Want"}, 4, 9)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"tx-6-0#1", "tx-9-0#1"}; strings.Join(keys(got), ",") != strings.Join(want, ",") {
		t.Fatalf("got %v, want %v", keys(got), want)
	}
}

// The indexer caps a result at a block boundary and names the last complete
// height; History resumes after it and returns each event once.
func TestHistoryIndexerPaging(t *testing.T) {
	c := &fakeChain{}
	for i := 0; i < 30; i++ {
		c.produce()
	}
	rng := regexp.MustCompile(`block_height:\{gt:(-?\d+), lt:(\d+)\}`)
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Query string }
		json.NewDecoder(r.Body).Decode(&req)
		queries = append(queries, req.Query)
		m := rng.FindStringSubmatch(req.Query)
		if m == nil || !strings.HasPrefix(req.Query, "query {") {
			http.Error(w, "bad query", 400)
			return
		}
		gt, _ := strconv.ParseInt(m[1], 10, 64)
		lt, _ := strconv.ParseInt(m[2], 10, 64)
		var txs []json.RawMessage
		var errs []map[string]any
		n := 0
		for h := gt + 1; h < lt; h++ {
			if n >= 3 {
				// Cut after three matching txs, mid-range.
				errs = append(errs, map[string]any{"message": "max elements", "extensions": map[string]any{
					"code": "MAX_ELEMENTS_REACHED", "lastCompleteBlockHeight": h - 1}})
				break
			}
			for _, tx := range groupTxs(c.block(h)) {
				if hasPkg(tx, pkgA) {
					var p struct {
						Data struct{ GetTransactions json.RawMessage }
					}
					json.Unmarshal(txJSON(tx), &p)
					txs = append(txs, p.Data.GetTransactions)
					n++
				}
			}
		}
		json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"getTransactions": txs}, "errors": errs})
	}))
	defer srv.Close()
	f, _ := New(Config{Blocks: c, IndexerWS: "ws" + strings.TrimPrefix(srv.URL, "http") + "/graphql/query"})
	got, err := f.History(context.Background(), pkgA, []string{"Want"}, 1, 30)
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for h := 3; h <= 30; h += 3 {
		want = append(want, "tx-"+strconv.Itoa(h)+"-0#1")
	}
	if strings.Join(keys(got), ",") != strings.Join(want, ",") {
		t.Fatalf("got %v\nwant %v", keys(got), want)
	}
	if len(queries) < 3 {
		t.Fatalf("%d queries: no paging", len(queries))
	}
}

func TestIndexedHeight(t *testing.T) {
	c := &fakeChain{}
	for i := 0; i < 7; i++ {
		c.produce()
	}
	f, _ := New(Config{Blocks: c})
	if h, err := f.IndexedHeight(context.Background()); err != nil || h != 7 {
		t.Fatalf("poll only: %d %v", h, err)
	}
	var body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Query string }
		json.NewDecoder(r.Body).Decode(&req)
		if req.Query != "{ latestBlockHeight }" {
			http.Error(w, "bad query", 400)
			return
		}
		w.Write([]byte(body))
	}))
	defer srv.Close()
	f, _ = New(Config{Blocks: c, IndexerWS: "ws" + strings.TrimPrefix(srv.URL, "http") + "/graphql/query"})
	body = `{"data":{"latestBlockHeight":5}}`
	if h, err := f.IndexedHeight(context.Background()); err != nil || h != 5 {
		t.Fatalf("indexer: %d %v", h, err)
	}
	body = `{"errors":[{"message":"x"}]}`
	if h, err := f.IndexedHeight(context.Background()); err != nil || h != 5 {
		t.Fatalf("not cached: %d %v", h, err)
	}
	f, _ = New(Config{Blocks: c, IndexerWS: "ws" + strings.TrimPrefix(srv.URL, "http") + "/graphql/query"})
	if _, err := f.IndexedHeight(context.Background()); err == nil {
		t.Fatal("no height accepted")
	}
}
