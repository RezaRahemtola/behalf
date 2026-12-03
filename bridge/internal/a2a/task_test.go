package a2a

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
)

const testRealm = "gno.land/r/test/agents/echo/v0"

// realmJSON renders a task the way p/a2a Task.JSON does.
func realmJSON(id, ctxID, artifact string, states ...string) string {
	var hist []string
	for i, s := range states {
		note := map[int]string{1: "working"}[i]
		if i > 0 && i == len(states)-1 {
			note = "done"
			if s == "TASK_STATE_INPUT_REQUIRED" {
				note = "more input required"
			}
		}
		hist = append(hist, fmt.Sprintf(`{"state":%q,"timestamp":"2026-12-01T10:00:0%dZ","note":%q}`, s, i, note))
	}
	last := states[len(states)-1]
	lastNote := ""
	if len(states) > 1 {
		var e chainEvent
		json.Unmarshal([]byte(hist[len(hist)-1]), &e)
		lastNote = e.Note
	}
	msg := ""
	if lastNote != "" {
		msg = fmt.Sprintf(`,"message":%q`, lastNote)
	}
	arts := ""
	if artifact != "" {
		arts = fmt.Sprintf(`{"artifactId":%q,"parts":[{"kind":"text","text":%q}],"metadata":{"hash":"abc"}}`, id+"-artifact", artifact)
	}
	return fmt.Sprintf(`{"id":%q,"contextId":%q,"status":{"state":%q,"timestamp":"2026-12-01T10:00:0%dZ"%s},"artifacts":[%s],"history":[%s],"metadata":{"gno":{"client":"g1client","provider":%q,"skill":"echo","inputHash":"","inputURI":"","paymentId":"","deadline":0}}}`,
		id, ctxID, last, len(states)-1, msg, arts, strings.Join(hist, ","), testRealm)
}

func mustParse(t *testing.T, s string) *chainTask {
	t.Helper()
	ct, err := parseChainTask(s)
	if err != nil {
		t.Fatal(err)
	}
	return ct
}

func kinds(evs []sdk.Event) []string {
	var out []string
	for _, ev := range evs {
		switch v := ev.(type) {
		case *sdk.Task:
			out = append(out, "task:"+string(v.Status.State))
		case *sdk.TaskStatusUpdateEvent:
			out = append(out, "status:"+string(v.Status.State))
		case *sdk.TaskArtifactUpdateEvent:
			out = append(out, "artifact:"+v.Artifact.Parts[0].Text())
		}
	}
	return out
}

func TestParseChainTaskReasonCodes(t *testing.T) {
	if _, err := parseChainTask("{}"); !errors.Is(err, errNoTask) {
		t.Fatalf("{}: %v", err)
	}
	for code, want := range map[string]error{
		"bad_request": sdk.ErrInvalidParams, "unauthorized": sdk.ErrUnauthorized,
		"bad_state": sdk.ErrTaskNotCancelable, "not_found": sdk.ErrTaskNotFound,
	} {
		_, err := parseChainTask(code)
		var re *reasonError
		if !errors.As(err, &re) || !errors.Is(re.sdkError(), want) {
			t.Fatalf("%s: %v", code, err)
		}
	}
	if _, err := parseChainTask(`{"id":""}`); err == nil {
		t.Fatal("task without id accepted")
	}
	if _, err := parseChainTask(`{"id":"t1","status":{"state":"TASK_STATE_CANCELED"}}`); !errors.Is(err, errStatusOnly) {
		t.Fatalf("status-only result: %v", err)
	}
}

func TestStepsNewTask(t *testing.T) {
	ct := mustParse(t, realmJSON("t1", "c1", "data:text/plain,hello", "TASK_STATE_SUBMITTED", "TASK_STATE_WORKING", "TASK_STATE_COMPLETED"))
	user := sdk.NewMessage(sdk.MessageRoleUser, sdk.NewTextPart("hello"))
	evs := ct.steps(testRealm, nil, user, nil)
	want := []string{"task:TASK_STATE_SUBMITTED", "status:TASK_STATE_WORKING", "artifact:hello", "status:TASK_STATE_COMPLETED"}
	if got := kinds(evs); !reflect.DeepEqual(got, want) {
		t.Fatalf("events %v, want %v", got, want)
	}
	snap := evs[0].(*sdk.Task)
	if snap.ID != "t1" || snap.ContextID != "c1" || len(snap.History) != 1 || snap.History[0] != user {
		t.Fatalf("snapshot %+v", snap)
	}
	if historyLen(snap) != 1 {
		t.Fatalf("snapshot carries %d history entries", historyLen(snap))
	}
	final := evs[3].(*sdk.TaskStatusUpdateEvent)
	if final.Status.Message.Parts[0].Text() != "done" || final.Status.Message.ID != "t1.s2" {
		t.Fatalf("final message %+v", final.Status.Message)
	}
	g := final.Metadata["gno"].(map[string]any)
	if g["realm"] != testRealm || g["client"] != "g1client" || len(g["history"].([]any)) != 3 {
		t.Fatalf("final metadata %v", g)
	}
	task := ct.toTask(testRealm, nil, nil)
	if task.Status.Timestamp == nil || task.Status.Timestamp.Second() != 2 {
		t.Fatalf("timestamp %v", task.Status.Timestamp)
	}
}

func TestStepsContinuation(t *testing.T) {
	first := mustParse(t, realmJSON("t1", "c1", "", "TASK_STATE_SUBMITTED", "TASK_STATE_INPUT_REQUIRED"))
	prev := first.toTask(testRealm, nil, nil)
	next := mustParse(t, realmJSON("t1", "c1", "data:text/plain,more", "TASK_STATE_SUBMITTED", "TASK_STATE_INPUT_REQUIRED", "TASK_STATE_WORKING", "TASK_STATE_COMPLETED"))
	got := kinds(next.steps(testRealm, prev, nil, nil))
	want := []string{"status:TASK_STATE_WORKING", "artifact:more", "status:TASK_STATE_COMPLETED"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("events %v, want %v", got, want)
	}
	// Unchanged chain state: nothing to emit.
	if evs := first.steps(testRealm, prev, nil, nil); len(evs) != 0 {
		t.Fatalf("no-op emitted %v", kinds(evs))
	}
}

func TestStepsAfterPending(t *testing.T) {
	// A pending task (unknown tx outcome) carries no chain history: the
	// resolved chain state is emitted from the first state after SUBMITTED.
	pending := &sdk.Task{ID: "t1", ContextID: "c1", Status: sdk.TaskStatus{State: sdk.TaskStateWorking},
		Metadata: map[string]any{"gno": map[string]any{"pending": true}}}
	ct := mustParse(t, realmJSON("t1", "c1", "", "TASK_STATE_SUBMITTED", "TASK_STATE_REJECTED"))
	evs := ct.steps(testRealm, pending, nil, nil)
	if got := kinds(evs); !reflect.DeepEqual(got, []string{"status:TASK_STATE_REJECTED"}) {
		t.Fatalf("events %v", got)
	}
	g := evs[0].(*sdk.TaskStatusUpdateEvent).Metadata["gno"].(map[string]any)
	if _, ok := g["pending"]; ok {
		t.Fatal("resolved metadata still pending")
	}
}

func TestArtifactParts(t *testing.T) {
	for _, tc := range []struct {
		uri, kind, text, file, media string
		data                         any
	}{
		{uri: "data:text/plain,hello, world", kind: "text", text: "hello, world"},
		{uri: "data:text/plain;charset=utf-8,caf%C3%A9%20%2F%20100%25", kind: "text", text: "café / 100%"},
		{uri: "data:text/plain,100% raw", kind: "text", text: "100% raw"},
		{uri: "data:,plain", kind: "text", text: "plain"},
		{uri: "data:text/plain;base64,aGk=", kind: "text", text: "hi"},
		{uri: `data:application/json,{"key":"value","count":42}`, kind: "data", data: map[string]any{"key": "value", "count": float64(42)}},
		{uri: "data:text/plain;name=output.txt,tck", kind: "raw", file: "output.txt", media: "text/plain", text: "tck"},
		{uri: "data:text/plain;name=output.txt;base64,dGNr", kind: "raw", file: "output.txt", media: "text/plain", text: "tck"},
		{uri: "data:application/json;base64,eyJrZXkiOiJ2YWx1ZSIsImNvdW50Ijo0Mn0=", kind: "data", data: map[string]any{"key": "value", "count": float64(42)}},
		{uri: "data:image/png;base64,AAE=", kind: "raw", media: "image/png", text: "\x00\x01"},
		{uri: "https://example.com/output.txt", kind: "url", file: "output.txt", media: "text/plain"},
		{uri: "ipfs://bafy", kind: "url"},
	} {
		ps := artifactParts(tc.uri)
		if len(ps) != 1 {
			t.Fatalf("%s: %d parts", tc.uri, len(ps))
		}
		p := ps[0]
		switch tc.kind {
		case "text":
			if p.Text() != tc.text || p.Filename != "" {
				t.Errorf("%s: text %q", tc.uri, p.Text())
			}
		case "data":
			if !reflect.DeepEqual(p.Data(), tc.data) {
				t.Errorf("%s: data %#v", tc.uri, p.Data())
			}
		case "raw":
			if string(p.Raw()) != tc.text || p.Filename != tc.file || p.MediaType != tc.media {
				t.Errorf("%s: raw %q %q %q", tc.uri, p.Raw(), p.Filename, p.MediaType)
			}
		case "url":
			if string(p.URL()) != tc.uri || p.Filename != tc.file || p.MediaType != tc.media {
				t.Errorf("%s: url %q %q %q", tc.uri, p.URL(), p.Filename, p.MediaType)
			}
		}
	}
}

func TestPaymentRequiredMetadata(t *testing.T) {
	js := realmJSON("t9", "c9", "", "TASK_STATE_SUBMITTED", "TASK_STATE_INPUT_REQUIRED")
	js = strings.ReplaceAll(js, "more input required", "payment required: 100000 ugnot to gno.land/r/test/agents/inference/v0")
	pay := &payInfo{Network: "gno:dev", Escrow: "gno.land/r/test/behalf/v0", Resource: "http://bridge/agents/inference"}
	task := mustParse(t, js).toTask(testRealm, nil, pay)
	m := task.Status.Message.Metadata
	if m["x402.payment.status"] != "payment-required" {
		t.Fatalf("metadata %v", m)
	}
	acc := m["x402.payment.required"].(map[string]any)["accepts"].([]any)[0].(map[string]any)
	extra := acc["extra"].(map[string]any)
	if acc["maxAmountRequired"] != "100000" || acc["payTo"] != "gno.land/r/test/agents/inference/v0" ||
		acc["network"] != "gno:dev" || extra["paymentId"] != "t9" || extra["escrow"] != "gno.land/r/test/behalf/v0" {
		t.Fatalf("accepts %v", acc)
	}
	if extra["ref"] != "" {
		t.Fatalf("ref %v without an input hash", extra["ref"])
	}
	hashed := strings.Replace(js, `"inputHash":""`, `"inputHash":"ab12"`, 1)
	if r := mustParse(t, hashed).toTask(testRealm, nil, pay).Status.Message.Metadata["x402.payment.required"].(map[string]any)["accepts"].([]any)[0].(map[string]any)["extra"].(map[string]any)["ref"]; r != "ab12" {
		t.Fatalf("ref %v", r)
	}
	if acc["resource"] != "http://bridge/agents/inference" || extra["escrowRealm"] != "gno.land/r/test/behalf/v0" ||
		extra["operatorType"] != "custom" || extra["captureMode"] != "deferred" {
		t.Fatalf("accepts %v", acc)
	}
	pay.PayURL = "http://bridge/pay/inference"
	paid := mustParse(t, js).toTask(testRealm, nil, pay)
	acc = paid.Status.Message.Metadata["x402.payment.required"].(map[string]any)["accepts"].([]any)[0].(map[string]any)
	if acc["resource"] != "http://bridge/pay/inference/t9" {
		t.Fatalf("resource %v", acc["resource"])
	}
	if _, ok := paid.Status.Message.Metadata["mpp.payment.required"]; ok {
		t.Fatal("mpp offered without an MPP endpoint")
	}
	pay.MPPURL = "http://bridge/mpp/inference"
	mppMeta := mustParse(t, hashed).toTask(testRealm, nil, pay).Status.Message.Metadata
	mp := mppMeta["mpp.payment.required"].(map[string]any)
	md := mp["methodDetails"].(map[string]any)
	if mp["method"] != "gno" || mp["intent"] != "charge" || mp["resource"] != "http://bridge/mpp/inference/t9" || mp["amount"] != "100000" ||
		mp["currency"] != "ugnot" || mp["recipient"] != "gno.land/r/test/agents/inference/v0" || md["chainId"] != "dev" ||
		md["escrowRealm"] != "gno.land/r/test/behalf/v0" || md["paymentId"] != "t9" || md["ref"] != "ab12" || mppMeta["x402.payment.required"] == nil {
		t.Fatalf("mpp %v", mp)
	}
	// Other agents' input requests are not payments.
	plain := mustParse(t, realmJSON("t8", "c8", "", "TASK_STATE_SUBMITTED", "TASK_STATE_INPUT_REQUIRED")).toTask(testRealm, nil, pay)
	if plain.Status.Message.Metadata != nil {
		t.Fatalf("plain input request decorated: %v", plain.Status.Message.Metadata)
	}
}

// A delivery receipt recorded as the artifact's hash is exposed as
// metadata.gno.receipt, with the plain hash beside it.
func TestArtifactReceipt(t *testing.T) {
	receipt := `{"v":1,"task":"t9","hold":"1/t9","sha256":"ab12","key":"k","sig":"s"}`
	js := realmJSON("t9", "c9", "the answer", "TASK_STATE_SUBMITTED", "TASK_STATE_WORKING", "TASK_STATE_COMPLETED")
	js = strings.Replace(js, `"metadata":{"hash":"abc"}`, `"metadata":{"hash":`+strconv.Quote(receipt)+`}`, 1)
	g := mustParse(t, js).toTask(testRealm, nil, nil).Artifacts[0].Metadata["gno"].(map[string]any)
	r, _ := g["receipt"].(map[string]any)
	if g["hash"] != "sha256:ab12" || r["sig"] != "s" || r["hold"] != "1/t9" {
		t.Fatalf("artifact metadata %v", g)
	}
	plain := mustParse(t, realmJSON("t8", "c8", "x", "TASK_STATE_SUBMITTED", "TASK_STATE_COMPLETED")).toTask(testRealm, nil, nil)
	if g := plain.Artifacts[0].Metadata["gno"].(map[string]any); g["hash"] != "abc" || g["receipt"] != nil {
		t.Fatalf("plain artifact metadata %v", g)
	}
}

const echoCard = `{"name":"echo","description":"Test agent.","version":"1.0.0","supportedInterfaces":[{"url":"gno.land/r/test/agents/echo/v0","protocolBinding":"JSONRPC","protocolVersion":"1.0"}],"capabilities":{"streaming":false,"pushNotifications":false},"defaultInputModes":["text/plain"],"defaultOutputModes":["text/plain"],"skills":[{"id":"echo","name":"Echo","description":"Echoes.","tags":["test"]}],"extensions":[{"uri":"https://example.com/ext"}]}`

func TestBridgeCard(t *testing.T) {
	c, err := bridgeCard(echoCard, "http://b/agents/echo", true, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.SupportedInterfaces) != 2 || c.SupportedInterfaces[0].URL != "http://b/agents/echo" ||
		c.SupportedInterfaces[0].ProtocolBinding != sdk.TransportProtocolJSONRPC ||
		c.SupportedInterfaces[1].ProtocolBinding != sdk.TransportProtocolHTTPJSON {
		t.Fatalf("interfaces %+v", c.SupportedInterfaces)
	}
	if !c.Capabilities.Streaming || !c.Capabilities.PushNotifications {
		t.Fatal("streaming/push not declared")
	}
	var uris []string
	for _, e := range c.Capabilities.Extensions {
		uris = append(uris, e.URI)
	}
	if !reflect.DeepEqual(uris, []string{"https://example.com/ext", X402ExtensionURI}) {
		t.Fatalf("extensions %v", uris)
	}
	if c.Name != "echo" || len(c.Skills) != 1 || c.Skills[0].ID != "echo" {
		t.Fatalf("identity %+v", c)
	}
	keyed, err := bridgeCard(echoCard, "http://b/agents/echo", true, "cHVi", "")
	if err != nil {
		t.Fatal(err)
	}
	if p := keyed.Capabilities.Extensions[1].Params; p["receiptKey"] != "cHVi" || p["receiptAlg"] != "ed25519" || p["receiptDomain"] != ReceiptDomain {
		t.Fatalf("receipt params %v", p)
	}
	if c.Capabilities.Extensions[1].Params != nil {
		t.Fatalf("params without a key: %v", c.Capabilities.Extensions[1].Params)
	}
	withMPP, err := bridgeCard(echoCard, "http://b/agents/echo", true, "", "http://b/mpp/echo")
	if err != nil {
		t.Fatal(err)
	}
	m := withMPP.Capabilities.Extensions[2]
	if len(withMPP.Capabilities.Extensions) != 3 || m.URI != MPPExtensionURI ||
		m.Params["endpoint"] != "http://b/mpp/echo" || m.Params["method"] != "gno" || m.Params["intent"] != "charge" {
		t.Fatalf("mpp extension %+v", withMPP.Capabilities.Extensions)
	}
	if unpaid, _ := bridgeCard(echoCard, "u", false, "", "http://b/mpp/echo"); len(unpaid.Capabilities.Extensions) != 1 {
		t.Fatalf("unpaid card advertises payments: %+v", unpaid.Capabilities.Extensions)
	}
	if _, err := bridgeCard(`{"name":"x"}`, "u", false, "", ""); err == nil {
		t.Fatal("card without skills accepted")
	}
}

func TestTCKInput(t *testing.T) {
	for id, want := range map[string]string{
		"tck-input-required-ab12":    "input hi",
		"tck-reject-task-ab12":       "reject hi",
		"tck-artifact-text-ab12":     "Generated text content",
		"tck-artifact-file-ab12":     "artifact-file tck",
		"tck-artifact-file-url-ab12": "artifact-url https://example.com/output.txt",
		"tck-artifact-data-ab12":     "artifact-data key=value&count=42",
		"tck-message-response-ab12":  "Direct message response",
		"tck-complete-task-ab12":     "hi",
		"m-1":                        "hi",
	} {
		if got := tckInput(id, "hi"); got != want {
			t.Errorf("%s: %q, want %q", id, got, want)
		}
	}
}
