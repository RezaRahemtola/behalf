//go:build e2e

package e2e

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/gnolang/gno/tm2/pkg/crypto"
	"github.com/gnolang/gno/tm2/pkg/sdk/auth"
	"github.com/gnolang/gno/tm2/pkg/std"

	"behalf/bridge/internal/chain"
	"behalf/bridge/internal/session"
	"behalf/bridge/internal/web"
)

func postJSON(t *testing.T, base, path, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest("POST", base+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", base)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	bz, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(bz)
}

// A bridge agent gets its session through the app API: prepare, the owner
// signs MsgCreateSession (standing in for Adena), commit; then its A2A calls
// are signed by the new session.
func TestManagedAgentSession(t *testing.T) {
	e := setup(t)
	ctx := ctxT(t, 3*time.Minute)
	owner := master(t, ctx, e)
	b := startBridge(t, e, e.c, map[string]chain.Signer{"agent": {}}, realmAgent("echo", echo))
	c := b.client(t, "echo", sdk.TransportProtocolJSONRPC)
	if _, err := c.SendMessage(ctx, &sdk.SendMessageRequest{Message: sdk.NewMessage(sdk.MessageRoleUser, sdk.NewTextPart("early"))}); err == nil ||
		!strings.Contains(err.Error(), "agent has no session yet") {
		t.Fatalf("unbound agent: %v", err)
	}

	dir := t.TempDir()
	mgr, err := session.NewManager(session.ManagerConfig{
		Chain: e.c, ChainID: "dev", Namespace: ns, SpendLimit: 5_000_000,
		Agents: []session.ManagedAgent{{Name: "agent", Label: "E2E agent", File: filepath.Join(dir, "agent.json")}},
		Bind:   b.srv.BindSigner,
		Logger: slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})),
	})
	if err != nil {
		t.Fatal(err)
	}
	hs := httptest.NewUnstartedServer(nil)
	base := "http://" + hs.Listener.Addr().String()
	s, err := web.New(e.c, nil, web.Config{
		BaseURL: base, Escrow: behalf, Gnoweb: gnoweb, ChainID: "dev", Namespace: ns,
		App:          &web.App{RPCPublic: getenv("BEHALF_RPC", "http://127.0.0.1:26657")},
		RateLimit:    web.RateLimit{PerSecond: 100, Burst: 100},
		BridgeAgents: mgr,
		Logger:       slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn})),
	})
	if err != nil {
		t.Fatal(err)
	}
	hs.Config.Handler = s.Handler()
	hs.Start()
	t.Cleanup(hs.Close)

	var bodies []string
	code, body := postJSON(t, base, "/api/sessions/prepare", `{"agent":"agent","master":"`+owner.Caller().String()+`","ttlSeconds":3600}`)
	bodies = append(bodies, body)
	if code != 200 {
		t.Fatalf("prepare %d %s", code, body)
	}
	var p struct {
		Address, PubKey, SpendLimit string
		AllowPaths                  []string
		ExpiresAt                   int64
	}
	if err := json.Unmarshal([]byte(body), &p); err != nil {
		t.Fatal(err)
	}
	pub, err := crypto.PubKeyFromBech32(p.PubKey)
	if err != nil || pub.Address().String() != p.Address {
		t.Fatalf("pubkey %v %v", pub, err)
	}
	code, body = postJSON(t, base, "/api/sessions/commit", `{"agent":"agent","address":"`+p.Address+`"}`)
	bodies = append(bodies, body)
	if code != 409 || !strings.Contains(body, "not_on_chain") {
		t.Fatalf("commit before the tx: %d %s", code, body)
	}

	limit, _ := std.ParseCoins(p.SpendLimit)
	msg := auth.MsgCreateSession{Creator: owner.Caller(), SessionKey: pub, ExpiresAt: p.ExpiresAt, AllowPaths: p.AllowPaths, SpendLimit: limit}
	if _, _, err := e.c.Broadcast(ctx, owner, chain.TxOpts{}, msg); err != nil {
		t.Fatalf("create session: %v", err)
	}
	code, body = postJSON(t, base, "/api/sessions/commit", `{"agent":"agent","address":"`+p.Address+`"}`)
	bodies = append(bodies, body)
	if code != 200 || !strings.Contains(body, `"bound":true`) {
		t.Fatalf("commit %d %s", code, body)
	}
	// A second owner cannot take it while the session is live.
	code, body = postJSON(t, base, "/api/sessions/prepare", `{"agent":"agent","master":"`+freshKey(t).Key().String()+`","ttlSeconds":3600}`)
	bodies = append(bodies, body)
	if code != 409 || !strings.Contains(body, `"code":"bound"`) {
		t.Fatalf("second owner: %d %s", code, body)
	}

	task := sendText(t, ctx, c, "hello managed")
	if task.Status.State != sdk.TaskStateCompleted || task.Artifacts[0].Parts[0].Text() != "hello managed" {
		t.Fatalf("%+v", task)
	}
	onChain, err := e.c.QEvalCall(ctx, echo, "GetTaskStatus", string(task.ID))
	if err != nil || !strings.Contains(onChain, `"client":"`+p.Address+`"`) {
		t.Fatalf("chain task %s, %v", onChain, err)
	}
	kf, err := session.ReadKeyFile(filepath.Join(dir, "agent.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range bodies {
		if strings.Contains(strings.ToLower(b), "mnemonic") || strings.Contains(b, strings.Fields(kf.Mnemonic)[0]+" ") {
			t.Fatalf("secret in a response: %s", b)
		}
	}
}
