package a2a

import (
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"
)

// maxRPCBody bounds the JSON-RPC request bodies the bridge rewrites.
const maxRPCBody = 4 << 20

// streamingMethods are the JSON-RPC methods answered with an SSE stream.
var streamingMethods = map[string]bool{"SendStreamingMessage": true, "SubscribeToTask": true}

// rpcCompat adapts JSON-RPC requests before a2a-go reads them:
//   - params keys in proto field-name form (task_id) are also accepted in
//     their JSON name form (taskId), as ProtoJSON parsers must; a2a-go only
//     knows the latter. Free-form metadata and data values are left as is.
//   - streaming requests accept application/json, so an error raised before
//     the first event (unknown or terminal task) is a plain JSON-RPC error
//     rather than an event inside a 200 SSE stream.
//   - a body declared as anything but JSON is refused with
//     ContentTypeNotSupportedError instead of being executed.
func rpcCompat(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, maxRPCBody+1))
		r.Body.Close()
		if err != nil || len(body) > maxRPCBody {
			http.Error(w, "request body too large or unreadable", http.StatusRequestEntityTooLarge)
			return
		}
		var req map[string]any
		jsonErr := json.Unmarshal(body, &req)
		if ct := r.Header.Get("Content-Type"); ct != "" && !isJSONMedia(ct) {
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{
				"jsonrpc": "2.0", "id": req["id"],
				"error": map[string]any{"code": -32005, "message": "incompatible content types: request Content-Type " + ct + " is not application/json"},
			})
			return
		}
		if jsonErr == nil {
			if p, ok := req["params"].(map[string]any); ok {
				req["params"] = camelKeys(p)
				if bz, err := json.Marshal(req); err == nil {
					body = bz
				}
			}
			if m, _ := req["method"].(string); streamingMethods[m] {
				acceptJSON(r)
			}
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.ContentLength = int64(len(body))
		next.ServeHTTP(w, r)
	})
}

// restCompat makes HTTP+JSON streaming requests accept application/json, for
// the same reason as rpcCompat.
func restCompat(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ":subscribe") || strings.HasSuffix(r.URL.Path, "/message:stream") {
			acceptJSON(r)
		}
		next.ServeHTTP(w, r)
	})
}

func isJSONMedia(ct string) bool {
	mt, _, err := mime.ParseMediaType(ct)
	return err == nil && (mt == "application/json" || strings.HasSuffix(mt, "+json"))
}

func acceptJSON(r *http.Request) {
	r.Header.Add("Accept", "application/json")
}

// camelKeys renames snake_case keys to lowerCamelCase, recursively, unless
// the camel key is present too. Values of metadata and data keys are opaque.
func camelKeys(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		ck := camel(k)
		if ck != k {
			if _, dup := m[ck]; dup {
				ck = k
			}
		}
		if ck != "metadata" && ck != "data" {
			v = camelValue(v)
		}
		out[ck] = v
	}
	return out
}

func camelValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return camelKeys(t)
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = camelValue(e)
		}
		return out
	}
	return v
}

func camel(s string) string {
	if !strings.Contains(s, "_") {
		return s
	}
	parts := strings.Split(s, "_")
	var b strings.Builder
	b.WriteString(parts[0])
	for _, p := range parts[1:] {
		if p == "" {
			continue
		}
		b.WriteString(strings.ToUpper(p[:1]) + p[1:])
	}
	return b.String()
}
