package engine

import (
	"context"
	"strings"
	"testing"

	"github.com/ChristophBe/dev-flow/internal/store"
)

func TestStructuredOutputInTemplates(t *testing.T) {
	ex := outByCmd(map[string]string{"emit": "```json\n{\"a\": 1, \"items\": [\"x\", \"y\"]}\n```"})
	run, err := runWith(t, ex, `
name: w
vars: {items: "", first: ""}
steps:
  - id: x
    run: emit
    output_format: json
    set_json: {items: "{{.steps.x.json.items | toJson}}"}
    set: {first: "{{index .steps.x.json.items 0}}"}
  - id: use
    run: use {{.steps.x.json.a}} {{index .vars.items 1}} {{.vars.first}}
`, nil)
	if err != nil || ex.calls[1].command != "use 1 y x" {
		t.Fatalf("err = %v calls = %v", err, ex.calls)
	}
	if s, _ := run.Step("x"); s.Data == nil || !strings.Contains(s.Output, "```") {
		t.Errorf("step = %+v", s)
	}
	if run.VarData["items"] == nil {
		t.Errorf("var data = %v", run.VarData)
	}
}

func TestStructuredInvalidOutput(t *testing.T) {
	ex := outByCmd(map[string]string{"emit": "not json"})
	run, err := runWith(t, ex, `
name: w
steps:
  - id: x
    run: emit
    output_format: json
  - id: after
    run: after
`, nil)
	if err == nil || !strings.Contains(err.Error(), "output_format") || run.Status != store.Failed || len(ex.calls) != 1 {
		t.Fatalf("err = %v run = %+v", err, run)
	}

	run, err = runWith(t, outByCmd(map[string]string{"emit": "not json"}), `
name: w
steps:
  - id: x
    run: emit
    output_format: json
    allow_failure: true
  - id: after
    when: '{{eq .steps.x.status "failed"}}'
    run: after
`, nil)
	s, _ := run.Step("x")
	if err != nil || s.Data != nil || s.Status != store.Failed || s.Error == "" {
		t.Fatalf("err = %v step = %+v", err, s)
	}
}

func TestStructuredNoDataIsTemplateError(t *testing.T) {
	_, err := runWith(t, outByCmd(map[string]string{"emit": "{}"}), `
name: w
steps:
  - id: x
    run: emit
  - id: y
    run: '{{.steps.x.json.a}}'
`, nil)
	if err == nil {
		t.Fatal("want error reading json of a step without output_format")
	}
}

func TestStructuredCallAndLoop(t *testing.T) {
	callee := wf(t, "name: callee\nsteps: [{id: one, run: emit}]")
	caller := wf(t, `
name: caller
vars: {v: ""}
steps:
  - id: c
    call: callee
    output_format: json
  - id: l
    loop:
      max: 2
      steps:
        - id: in
          run: 'in {{.steps.c.json.k}}'
          set_json: {v: '{"i": {{.loop.index}}}'}
`)
	ex := outByCmd(map[string]string{"emit": `{"k": "val"}`})
	run, err := Engine{Exec: ex, Store: &memStore{}, Resolver: resolverOf(callee)}.Run(context.Background(), caller, nil)
	if err != nil {
		t.Fatal(err)
	}
	if s, _ := run.Step("c"); s.Data == nil {
		t.Errorf("call step has no data: %+v", s)
	}
	if ex.calls[1].command != "in val" || run.VarData["v"] == nil {
		t.Errorf("calls = %v vars = %v", ex.calls, run.VarData)
	}
}

func TestStructuredSkippedStepHasNoData(t *testing.T) {
	run, err := runWith(t, outByCmd(nil), `
name: w
steps:
  - id: x
    when: 'false'
    run: emit
    output_format: json
`, nil)
	if s, _ := run.Step("x"); err != nil || s.Data != nil || s.Status != store.Skipped {
		t.Fatalf("err = %v step = %+v", err, s)
	}
}
