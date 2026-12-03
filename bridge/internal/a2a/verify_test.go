package a2a

import (
	"context"
	"strings"
	"testing"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
)

type fakeQuerier struct{ card, funcs, doc string }

func (q fakeQuerier) QEvalCall(context.Context, string, string, ...string) (string, error) {
	return q.card, nil
}
func (q fakeQuerier) QFuncs(context.Context, string) (string, error) { return q.funcs, nil }
func (q fakeQuerier) QDoc(context.Context, string) (string, error)   { return q.doc, nil }

const (
	realmT     = `{"Name":"cur","Type":"interface {...}","Value":""}`
	strT       = `{"Name":"x","Type":"string","Value":""}`
	resT       = `"Results":[{"Name":".res.0","Type":"string","Value":""}]`
	echoQFuncs = `[{"FuncName":"SubmitTask","Params":[` + realmT + `,` + strT + `,` + strT + `,` + strT + `,` + strT + `],` + resT + `},` +
		`{"FuncName":"GetTaskStatus","Params":[` + strT + `],` + resT + `},` +
		`{"FuncName":"CancelTask","Params":[` + realmT + `,` + strT + `],` + resT + `},` +
		`{"FuncName":"AgentCard","Params":null,` + resT + `}]`
	echoQDoc = `{"package_doc":"Package echo is an A2A agent.\n","funcs":[
		{"type":"","name":"SubmitTask","crossing":true,"doc":"SubmitTask runs the echo skill.","params":[{"type":"realm"},{"type":"string"},{"type":"string"},{"type":"string"},{"type":"string"}]},
		{"type":"","name":"GetTaskStatus","crossing":false,"doc":"","params":[{"type":"string"}]},
		{"type":"","name":"CancelTask","crossing":true,"doc":"","params":[{"type":"realm"},{"type":"string"}]},
		{"type":"","name":"AgentCard","crossing":false,"doc":"","params":[]}]}`
)

func TestVerifyCard(t *testing.T) {
	ctx := context.Background()
	q := fakeQuerier{card: echoCard, funcs: echoQFuncs, doc: echoQDoc}
	r, err := VerifyCard(ctx, q, "r/echo", nil)
	if err != nil || len(r.Mismatches) != 0 {
		t.Fatalf("clean echo: %+v, %v", r, err)
	}

	served, _ := bridgeCard(echoCard, "http://b", false, "", "")
	if r, _ := VerifyCard(ctx, q, "r/echo", served); len(r.Mismatches) != 0 {
		t.Fatalf("served card: %v", r.Mismatches)
	}
	served.Skills = append(served.Skills, sdk.AgentSkill{ID: "extra", Name: "Extra"})
	if r, _ := VerifyCard(ctx, q, "r/echo", served); len(r.Mismatches) != 1 || !strings.Contains(r.Mismatches[0], "served card") {
		t.Fatalf("served extra skill: %v", r.Mismatches)
	}

	undocumented := q
	undocumented.card = strings.Replace(echoCard, `"id":"echo"`, `"id":"translate"`, 1)
	if r, _ := VerifyCard(ctx, undocumented, "r/echo", nil); len(r.Mismatches) != 1 || !strings.Contains(r.Mismatches[0], `"translate"`) {
		t.Fatalf("undocumented skill: %v", r.Mismatches)
	}

	noCancel := q
	noCancel.funcs = strings.Replace(echoQFuncs, `"CancelTask"`, `"Cancel"`, 1)
	if r, _ := VerifyCard(ctx, noCancel, "r/echo", nil); len(r.Mismatches) != 1 || !strings.Contains(r.Mismatches[0], "CancelTask: not exported") {
		t.Fatalf("missing CancelTask: %v", r.Mismatches)
	}

	notCrossing := q
	notCrossing.doc = strings.Replace(echoQDoc, `"name":"CancelTask","crossing":true`, `"name":"CancelTask","crossing":false`, 1)
	if r, _ := VerifyCard(ctx, notCrossing, "r/echo", nil); len(r.Mismatches) != 1 || !strings.Contains(r.Mismatches[0], "CancelTask(") {
		t.Fatalf("non-crossing CancelTask: %v", r.Mismatches)
	}
}
