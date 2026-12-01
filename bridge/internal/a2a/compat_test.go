package a2a

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
)

func TestCamelKeys(t *testing.T) {
	in := map[string]any{
		"task_id":        "t",
		"history_length": 2.0,
		"metadata":       map[string]any{"user_key": 1.0},
		"message": map[string]any{
			"message_id": "m",
			"parts":      []any{map[string]any{"data": map[string]any{"x_y": 1.0}, "media_type": "application/json"}},
		},
		"both_set": 1.0, "bothSet": 2.0,
	}
	want := map[string]any{
		"taskId":        "t",
		"historyLength": 2.0,
		"metadata":      map[string]any{"user_key": 1.0},
		"message": map[string]any{
			"messageId": "m",
			"parts":     []any{map[string]any{"data": map[string]any{"x_y": 1.0}, "mediaType": "application/json"}},
		},
		"both_set": 1.0, "bothSet": 2.0,
	}
	if got := camelKeys(in); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v\nwant %v", got, want)
	}
}

func TestRPCCompat(t *testing.T) {
	var gotBody map[string]any
	var gotAccept []string
	h := rpcCompat(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bz, _ := io.ReadAll(r.Body)
		json.Unmarshal(bz, &gotBody)
		gotAccept = r.Header.Values("Accept")
	}))
	req := httptest.NewRequest("POST", "/", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"SubscribeToTask","params":{"task_id":"x"}}`))
	req.Header.Set("Accept", "text/event-stream")
	h.ServeHTTP(httptest.NewRecorder(), req)
	if gotBody["params"].(map[string]any)["taskId"] != "x" {
		t.Fatalf("params %v", gotBody["params"])
	}
	if !reflect.DeepEqual(gotAccept, []string{"text/event-stream", "application/json"}) {
		t.Fatalf("accept %v", gotAccept)
	}
	// Non-streaming methods keep their Accept header; invalid JSON passes through.
	req = httptest.NewRequest("POST", "/", strings.NewReader(`{"method":"GetTask","params":{"id":"x"}}`))
	h.ServeHTTP(httptest.NewRecorder(), req)
	if len(gotAccept) != 0 {
		t.Fatalf("accept %v", gotAccept)
	}
	req = httptest.NewRequest("POST", "/", strings.NewReader(`{not json`))
	var raw string
	rpcCompat(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bz, _ := io.ReadAll(r.Body)
		raw = string(bz)
	})).ServeHTTP(httptest.NewRecorder(), req)
	if raw != `{not json` {
		t.Fatalf("body %q", raw)
	}
}

func TestRPCCompatRejectsNonJSONBody(t *testing.T) {
	called := false
	h := rpcCompat(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	req := httptest.NewRequest("POST", "/", strings.NewReader(`{"jsonrpc":"2.0","id":7,"method":"SendMessage","params":{}}`))
	req.Header.Set("Content-Type", "text/plain")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var resp struct {
		ID    float64
		Error struct{ Code int }
	}
	json.Unmarshal(rec.Body.Bytes(), &resp)
	if called || resp.ID != 7 || resp.Error.Code != -32005 {
		t.Fatalf("called %v, response %s", called, rec.Body)
	}
	for _, ct := range []string{"application/json", "application/json; charset=utf-8", "application/a2a+json", ""} {
		called = false
		req := httptest.NewRequest("POST", "/", strings.NewReader(`{}`))
		if ct != "" {
			req.Header.Set("Content-Type", ct)
		}
		h.ServeHTTP(httptest.NewRecorder(), req)
		if !called {
			t.Fatalf("%q refused", ct)
		}
	}
}

func TestAcceptsMedia(t *testing.T) {
	card := &sdk.AgentCard{DefaultInputModes: []string{"text/plain"}, Skills: []sdk.AgentSkill{{InputModes: []string{"image/*"}}}}
	for mt, want := range map[string]bool{
		"text/plain": true, "TEXT/PLAIN; charset=utf-8": true, "image/png": true,
		"application/json": false, "application/x-unsupported-tck-type": false,
	} {
		if got := acceptsMedia(card, mt); got != want {
			t.Errorf("%s: %v", mt, got)
		}
	}
	if !acceptsMedia(&sdk.AgentCard{DefaultInputModes: []string{"*/*"}}, "application/zip") {
		t.Error("*/* rejected")
	}
	if partMediaType(sdk.NewTextPart("x")) != "text/plain" || partMediaType(sdk.NewDataPart(map[string]any{})) != "application/json" {
		t.Error("part media types")
	}
}
