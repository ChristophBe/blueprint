package engine

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
	"github.com/ChristophBe/blueprint/internal/workflow"
)

func TestStructuredNullOutputFails(t *testing.T) {
	run, err := runWith(t, outByCmd(map[string]string{"emit": "null"}), `
name: w
steps:
  - id: x
    run: emit
    output_format: json
`, nil)
	if err == nil || !strings.Contains(err.Error(), "null") || run.Status != store.Failed {
		t.Fatalf("err = %v run = %+v", err, run)
	}
}

func TestStructuredSkippedStepDataIsTemplateError(t *testing.T) {
	// the step declares output_format but never ran, so there is no data
	_, err := runWith(t, outByCmd(nil), `
name: w
steps:
  - id: x
    when: 'false'
    run: emit
    output_format: json
  - id: y
    run: '{{.steps.x.json.a}}'
`, nil)
	// a skipped step has no data: reading a field of it is a template error
	if err == nil || !strings.Contains(err.Error(), "template") || !strings.Contains(err.Error(), `"y"`) {
		t.Fatalf("want a template error naming step y, got %v", err)
	}
}

func TestStructuredParseFailureInLoopAndParallel(t *testing.T) {
	for name, y := range map[string]string{
		"loop": `
name: w
steps:
  - id: l
    loop:
      max: 2
      steps:
        - {id: x, run: emit, output_format: json}
`,
		"parallel": `
name: w
steps:
  - id: p
    parallel:
      steps:
        - {id: x, run: emit, output_format: json}
        - {id: z, run: other}
`,
	} {
		t.Run(name, func(t *testing.T) {
			run, err := runWith(t, fixedExec{"not json"}, y, nil)
			if err == nil || !strings.Contains(err.Error(), "output_format") || run.Status != store.Failed {
				t.Fatalf("err = %v run = %+v", err, run)
			}
			if s, _ := run.Step("x"); s.Status != store.Failed || s.Data != nil {
				t.Errorf("step x = %+v", s)
			}
		})
	}
}

func TestSetJSONInvalidRenderedJSON(t *testing.T) {
	for _, val := range []string{"not json", "null", ""} {
		run, err := runWith(t, outByCmd(nil), `
name: w
vars: {v: keep}
steps:
  - id: a
    run: emit
    set_json: {v: '`+val+`'}
`, nil)
		if err == nil || !strings.Contains(err.Error(), "set_json v") || run.Vars["v"] != "keep" || run.VarData != nil {
			t.Errorf("%q: err = %v vars = %v data = %v", val, err, run.Vars, run.VarData)
		}
	}
}

func TestSetAndSetJSONKeepVarsInSync(t *testing.T) {
	// set_json, then set in a later step
	run, err := runWith(t, outByCmd(nil), `
name: w
vars: {v: init}
steps:
  - id: a
    run: emit
    set_json: {v: '{"k": [1, 2]}'}
  - id: b
    run: 'b {{.vars.v.k}}'
  - id: c
    run: emit
    set: {v: plain}
  - id: d
    run: 'd {{.vars.v}}'
`, nil)
	if err != nil || run.Vars["v"] != "plain" || run.VarData["v"] != nil {
		t.Fatalf("err = %v vars = %v data = %v", err, run.Vars, run.VarData)
	}

	// set, then set_json: the stored string is the JSON text, not the old one
	ex := outByCmd(nil)
	run, err = runWith(t, ex, `
name: w
vars: {v: init}
steps:
  - id: a
    run: emit
    set: {v: plain}
  - id: b
    run: emit
    set_json: {v: '{"k": 1}'}
  - id: c
    run: 'c {{.vars.v.k}}'
`, nil)
	if err != nil || run.Vars["v"] != `{"k":1}` || run.VarData["v"] == nil || ex.calls[2].command != "c 1" {
		t.Fatalf("err = %v vars = %v data = %v calls = %v", err, run.Vars, run.VarData, ex.calls)
	}
	// the saved snapshots agree, too
	if got := run.Clone(); got.Vars["v"] != `{"k":1}` {
		t.Errorf("clone vars = %v", got.Vars)
	}
}

func TestVarsMissingKeyOnlyChangesAfterSetJSON(t *testing.T) {
	// A workflow without set_json keeps the old behaviour: a missing key of
	// .vars renders as the empty string. Once a set_json has run, .vars holds
	// structured values and a missing key renders as "<no value>" (documented).
	ex := outByCmd(nil)
	_, err := runWith(t, ex, `
name: w
vars: {x: hi, s: ""}
steps:
  - id: a
    run: 'a [{{index .vars "zz"}}]'
  - id: b
    run: emit
    set_json: {s: '{"k": 1}'}
  - id: c
    run: 'c [{{index .vars "zz"}}]'
`, nil)
	if err != nil || ex.calls[0].command != "a []" || ex.calls[2].command != "c [<no value>]" {
		t.Fatalf("err = %v calls = %v", err, ex.calls)
	}
}

func TestTemplatesCannotMutateStructuredValues(t *testing.T) {
	ex := outByCmd(map[string]string{"emit": `{"a": 1, "l": [1]}`})
	run, err := runWith(t, ex, `
name: w
vars: {cfg: ""}
steps:
  - id: x
    run: emit
    output_format: json
    set_json: {cfg: '{{.steps.x.json | toJson}}'}
  - id: m
    run: 'm {{ $_ := set .vars.cfg "k" "v" }}{{ $_ := set .steps.x.json "z" 1 }}{{ $_ := unset .vars.cfg "a" }}{{index .vars.cfg "k"}}'
  - id: n
    run: 'n {{index .vars.cfg "k"}} {{index .steps.x.json "z"}} {{.vars.cfg.a}}'
`, nil)
	if err != nil || ex.calls[1].command != "m v" || ex.calls[2].command != "n <no value> <no value> 1" {
		t.Fatalf("err = %v calls = %v", err, ex.calls)
	}
	want := map[string]any{"a": json.Number("1"), "l": []any{json.Number("1")}}
	if s, _ := run.Step("x"); !reflect.DeepEqual(s.Data, want) || !reflect.DeepEqual(run.VarData["cfg"], want) {
		t.Errorf("data = %#v var data = %#v", s.Data, run.VarData["cfg"])
	}
}

// fixedExec answers every command with the same output; unlike scriptExec it
// is safe for parallel branches.
type fixedExec struct{ out string }

func (f fixedExec) Exec(context.Context, string, string, []string) (string, error) {
	return f.out, nil
}

// TestParallelTemplatesShareStructuredValues runs under -race: the branches
// render concurrently and every template modifies the shared structured values.
func TestParallelTemplatesShareStructuredValues(t *testing.T) {
	ex := fixedExec{`{"a": 1}`}
	var branches strings.Builder
	for _, id := range []string{"b1", "b2", "b3", "b4"} {
		branches.WriteString(`        - {id: ` + id + `, run: '{{ $_ := set .vars.cfg "` + id + `" 1 }}{{ $_ := set .steps.x.json "` + id + `" 1 }}ok'}` + "\n")
	}
	run, err := runWith(t, ex, `
name: w
vars: {cfg: ""}
steps:
  - id: x
    run: emit
    output_format: json
    set_json: {cfg: '{{.steps.x.json | toJson}}'}
  - id: p
    parallel:
      steps:
`+branches.String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"a": json.Number("1")}
	if s, _ := run.Step("x"); !reflect.DeepEqual(s.Data, want) || !reflect.DeepEqual(run.VarData["cfg"], want) {
		t.Errorf("data = %#v var data = %#v", s.Data, run.VarData["cfg"])
	}
}

func TestExecuteAgainClearsOldData(t *testing.T) {
	outs := []string{`{"a": 1}`, "not json"}
	ex := &scriptExec{fn: func(_ call, n int) (string, error) { return outs[n-1], nil }}
	r := &runner{Engine: Engine{Exec: ex, Store: &memStore{}}, run: &store.Run{ID: "r1", Steps: []store.StepResult{{ID: "x"}}}}
	s := workflow.Step{ID: "x", Run: "emit", OutputFormat: "json"}
	res := &r.run.Steps[0]
	if _, err := r.execute(context.Background(), workflow.Workflow{}, s, res, &scope{}); err != nil || res.Data == nil {
		t.Fatalf("first: err = %v res = %+v", err, res)
	}
	if _, err := r.execute(context.Background(), workflow.Workflow{}, s, res, &scope{}); err == nil || res.Data != nil {
		t.Fatalf("second: err = %v data = %#v, want the old data gone", err, res.Data)
	}
}
