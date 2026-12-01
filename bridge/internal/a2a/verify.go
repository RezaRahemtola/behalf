package a2a

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	sdk "github.com/a2aproject/a2a-go/v2/a2a"
)

// RealmQuerier reads a realm's card and its function list and docs.
type RealmQuerier interface {
	QEvalCall(ctx context.Context, pkg, fn string, args ...string) (string, error)
	QFuncs(ctx context.Context, pkg string) (string, error)
	QDoc(ctx context.Context, pkg string) (string, error)
}

// CardReport is the outcome of VerifyCard. It is an off-chain consistency
// check of what a realm declares, not a proof of behaviour.
type CardReport struct {
	Realm      string
	Skills     []string
	OK         []string
	Mismatches []string
}

type qfunc struct {
	FuncName string
	Params   []struct{ Name, Type string }
	Results  []struct{ Name, Type string }
}

type qdoc struct {
	PackageDoc string     `json:"package_doc"`
	Funcs      []qdocFunc `json:"funcs"`
}

type qdocFunc struct {
	Name     string `json:"name"`
	Type     string `json:"type"` // receiver type; "" for package functions
	Crossing bool   `json:"crossing"`
	Doc      string `json:"doc"`
	Params   []struct {
		Type string `json:"type"`
	} `json:"params"`
}

// a2aFunc is a function an A2A realm agent must export.
type a2aFunc struct {
	name     string
	crossing bool
	params   []string
}

var a2aFuncs = []a2aFunc{
	{"AgentCard", false, nil},
	{"GetTaskStatus", false, []string{"string"}},
	{"CancelTask", true, []string{"realm", "string"}},
	{"SubmitTask", true, []string{"realm", "string", "string", "string", "string"}},
}

// VerifyCard checks a realm's AgentCard() against its exported functions
// (vm/qfuncs) and docs (vm/qdoc): the A2A functions exist with the expected
// signatures, every card skill is named in the realm's docs, and served (the
// card a bridge serves, if given) declares the same skills. A realm without
// SubmitTask whose tasks come from other calls (r/behalf approvals) passes
// if it exports Approve.
func VerifyCard(ctx context.Context, q RealmQuerier, realm string, served *sdk.AgentCard) (*CardReport, error) {
	r := &CardReport{Realm: realm}
	raw, err := q.QEvalCall(ctx, realm, "AgentCard")
	if err != nil {
		return nil, fmt.Errorf("AgentCard: %w", err)
	}
	card, _, err := ParseRealmCard(raw)
	if err != nil {
		return nil, err
	}
	fj, err := q.QFuncs(ctx, realm)
	if err != nil {
		return nil, fmt.Errorf("qfuncs: %w", err)
	}
	var funcs []qfunc
	if err := json.Unmarshal([]byte(fj), &funcs); err != nil {
		return nil, fmt.Errorf("qfuncs json: %w", err)
	}
	dj, err := q.QDoc(ctx, realm)
	if err != nil {
		return nil, fmt.Errorf("qdoc: %w", err)
	}
	var doc qdoc
	if err := json.Unmarshal([]byte(dj), &doc); err != nil {
		return nil, fmt.Errorf("qdoc json: %w", err)
	}
	callable := map[string]qfunc{}
	for _, f := range funcs {
		callable[f.FuncName] = f
	}
	docs := doc.PackageDoc
	for _, want := range a2aFuncs {
		if want.name == "SubmitTask" {
			if _, ok := callable["SubmitTask"]; !ok {
				if _, ok := callable["Approve"]; ok {
					r.OK = append(r.OK, "no SubmitTask: tasks are created by other calls (approvals realm)")
					continue
				}
			}
		}
		f, ok := callable[want.name]
		if !ok {
			r.Mismatches = append(r.Mismatches, fmt.Sprintf("%s: not exported (vm/qfuncs)", want.name))
			continue
		}
		if len(f.Results) != 1 || f.Results[0].Type != "string" {
			r.Mismatches = append(r.Mismatches, fmt.Sprintf("%s: must return one string", want.name))
			continue
		}
		i := slices.IndexFunc(doc.Funcs, func(d qdocFunc) bool { return d.Name == want.name && d.Type == "" })
		if i < 0 {
			r.Mismatches = append(r.Mismatches, fmt.Sprintf("%s: missing from vm/qdoc", want.name))
			continue
		}
		d := doc.Funcs[i]
		var got []string
		for _, p := range d.Params {
			got = append(got, p.Type)
		}
		if d.Crossing != want.crossing || !slices.Equal(got, want.params) {
			r.Mismatches = append(r.Mismatches, fmt.Sprintf("%s(%s): want (%s)", want.name, strings.Join(got, ", "), strings.Join(want.params, ", ")))
			continue
		}
		if want.name == "SubmitTask" || want.name == "GetTaskStatus" {
			docs += "\n" + d.Doc
		}
		r.OK = append(r.OK, want.name+": exported with the A2A signature")
	}
	docs = strings.ToLower(strings.ReplaceAll(docs, `\_`, "_"))
	for _, s := range card.Skills {
		r.Skills = append(r.Skills, s.ID)
		if strings.Contains(docs, strings.ToLower(s.ID)) {
			r.OK = append(r.OK, fmt.Sprintf("skill %q: named in the realm docs", s.ID))
		} else {
			r.Mismatches = append(r.Mismatches, fmt.Sprintf("skill %q: not named in the package, SubmitTask or GetTaskStatus docs", s.ID))
		}
	}
	if served != nil {
		want := skillSet(card.Skills)
		got := skillSet(served.Skills)
		if slices.Equal(want, got) {
			r.OK = append(r.OK, "served card: same skills as the realm")
		} else {
			r.Mismatches = append(r.Mismatches, fmt.Sprintf("served card skills %v, realm declares %v", got, want))
		}
	}
	return r, nil
}

// skillSet lists each skill as "id|name|description", sorted.
func skillSet(skills []sdk.AgentSkill) []string {
	out := make([]string, len(skills))
	for i, s := range skills {
		out[i] = s.ID + "|" + s.Name + "|" + s.Description
	}
	slices.Sort(out)
	return out
}
