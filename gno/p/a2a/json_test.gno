package a2a

import (
	"strings"
	"testing"

	"gno.land/p/nt/uassert/v0"
	"gno.land/p/nt/urequire/v0"
)

func TestTaskJSONGolden(t *testing.T) {
	s := NewStore()
	_, err := s.Submit("t-1", "g1c", "g1p", "echo", "ctx1", "hash1", "ipfs://in", 2000000000, 1234567890)
	urequire.NoError(t, err)
	task, _ := s.Get("t-1")
	want := `{"id":"t-1","contextId":"ctx1","status":{"state":"TASK_STATE_SUBMITTED","timestamp":"2009-02-13T23:31:30Z"},"artifacts":[],"history":[{"state":"TASK_STATE_SUBMITTED","timestamp":"2009-02-13T23:31:30Z","note":""}],"metadata":{"gno":{"client":"g1c","provider":"g1p","skill":"echo","inputHash":"hash1","inputURI":"ipfs://in","paymentId":"","deadline":2000000000}}}`
	uassert.Equal(t, want, task.JSON())
}

func TestTaskJSONCompleted(t *testing.T) {
	s := NewStore()
	s.Submit("t-1", "g1c", "g1p", "echo", "ctx1", "hash1", "ipfs://in", 5, 1234567890)
	urequire.NoError(t, s.SetArtifact("t-1", "ah", "ipfs://out"))
	urequire.NoError(t, s.Move("t-1", StateCompleted, "done", 1234567891))
	urequire.NoError(t, s.SetPayment("t-1", "pay-1"))
	task, _ := s.Get("t-1")
	want := `{"id":"t-1","contextId":"ctx1","status":{"state":"TASK_STATE_COMPLETED","timestamp":"2009-02-13T23:31:31Z","message":"done"},"artifacts":[{"artifactId":"t-1-artifact","parts":[{"kind":"text","text":"ipfs://out"}],"metadata":{"hash":"ah"}}],"history":[{"state":"TASK_STATE_SUBMITTED","timestamp":"2009-02-13T23:31:30Z","note":""},{"state":"TASK_STATE_COMPLETED","timestamp":"2009-02-13T23:31:31Z","note":"done"}],"metadata":{"gno":{"client":"g1c","provider":"g1p","skill":"echo","inputHash":"hash1","inputURI":"ipfs://in","paymentId":"pay-1","deadline":5}}}`
	uassert.Equal(t, want, task.JSON())
}

func TestEscape(t *testing.T) {
	uassert.Equal(t, `"a\"b\\c\nd\re\tf\u0001"`, quote("a\"b\\c\nd\re\tf\x01"))
	uassert.Equal(t, `""`, quote(""))
	uassert.Equal(t, `"\u0008\u000c\u001f"`, quote("\b\f\x1f"))
	uassert.Equal(t, "\"h\u00e9llo \u4e16\u754c\"", quote("h\u00e9llo \u4e16\u754c"))
}

func TestEscapeInvalidUTF8(t *testing.T) {
	uassert.Equal(t, "\"a\ufffdb\"", quote("a\xffb"))
	uassert.Equal(t, "\"\ufffd\ufffd(\"", quote("\x80\xc3("))
	// truncated multi-byte sequence followed by a valid rune
	uassert.Equal(t, "\"\ufffd\u00e9\"", quote("\xe4\u00e9"))
	uassert.Equal(t, "\"\u4e16\"", quote("\u4e16"))
}

func TestTaskJSONEscapes(t *testing.T) {
	s := NewStore()
	s.Submit("t-1", "c", "p", "s", "x\"y", "", "line1\nline2", 0, 0)
	task, _ := s.Get("t-1")
	j := task.JSON()
	uassert.True(t, strings.Contains(j, `"contextId":"x\"y"`))
	uassert.True(t, strings.Contains(j, `"inputURI":"line1\nline2"`))
}

func TestCardJSONGolden(t *testing.T) {
	c := Card{
		Name: "Echo", Description: "says \"hi\"", URL: "https://x/a2a", Version: "1.0.0",
		Skills:    []Skill{{ID: "echo", Name: "Echo", Description: "d", Tags: []string{"a", "b"}}},
		Streaming: false, Push: true,
		Extensions: []string{"https://ext/1"},
	}
	want := `{"name":"Echo","description":"says \"hi\"","version":"1.0.0","supportedInterfaces":[{"url":"https://x/a2a","protocolBinding":"JSONRPC","protocolVersion":"1.0"}],"capabilities":{"streaming":false,"pushNotifications":true},"defaultInputModes":["text/plain"],"defaultOutputModes":["text/plain"],"skills":[{"id":"echo","name":"Echo","description":"d","tags":["a","b"]}],"extensions":[{"uri":"https://ext/1"}]}`
	uassert.Equal(t, want, c.JSON())
}

func TestCardJSONEmpty(t *testing.T) {
	want := `{"name":"","description":"","version":"","supportedInterfaces":[{"url":"","protocolBinding":"JSONRPC","protocolVersion":"1.0"}],"capabilities":{"streaming":false,"pushNotifications":false},"defaultInputModes":["text/plain"],"defaultOutputModes":["text/plain"],"skills":[],"extensions":[]}`
	uassert.Equal(t, want, Card{}.JSON())
}

func TestTaskPaymentJSON(t *testing.T) {
	task := &Task{ID: "t-1", ContextID: "7", PaymentID: "p-1", Deadline: 9}
	j := task.PaymentJSON(`g1"x`, 1500000)
	uassert.True(t, strings.HasSuffix(j, `,"paymentId":"p-1","deadline":9,"payee":"g1\"x","amount":1500000}}}`), j)
	uassert.Equal(t, task.JSON(), strings.Replace(j, `,"payee":"g1\"x","amount":1500000`, "", 1))
}
