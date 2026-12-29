package engine

import (
	"strings"
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

// A set_json var keeps its JSON text in Vars without HTML escaping; templates
// read the structured value.
func TestSetJSONTextIsNotHTMLEscaped(t *testing.T) {
	ex := outByCmd(nil)
	run, err := runWith(t, ex, `
name: w
vars: {v: ""}
steps:
  - id: a
    run: a
    set_json: {v: '{"b": "<x> & y", "a": 1}'}
  - id: b
    run: 'use {{.vars.v.b}}'
`, nil)
	if err != nil || ex.calls[1].command != "use <x> & y" {
		t.Fatalf("err = %v calls = %v", err, ex.calls)
	}
	if got, want := run.Vars["v"], `{"a":1,"b":"<x> & y"}`; got != want {
		t.Errorf("Vars[v] = %s, want %s", got, want)
	}
}

// A step whose output_format parsing failed has no data, so neither its set
// nor its set_json runs, even with allow_failure: reading the missing data
// is not a trap, the run just continues.
func TestStructuredAllowFailureParseFailureSkipsSet(t *testing.T) {
	const y = `
name: w
vars: {k: "", x: ""}
steps:
  - id: s
    run: emit
    output_format: json
    allow_failure: true
    set: {k: "{{.steps.s.status}}"}
    %s
  - id: after
    run: after
`
	run, err := runWith(t, outByCmd(map[string]string{"emit": "not json"}), strings.Replace(y, "%s", "", 1), nil)
	if err != nil || run.Vars["k"] != "" {
		t.Fatalf("set ran for the step without data: err = %v vars = %v", err, run.Vars)
	}
	s, _ := run.Step("s")
	if !strings.Contains(s.Error, "output_format") || s.Data != nil {
		t.Errorf("step error/data not recorded: %+v", s)
	}

	run, err = runWith(t, outByCmd(map[string]string{"emit": "not json"}),
		strings.Replace(y, "%s", `set_json: {x: "{{.steps.s.json | toJson}}"}`, 1), nil)
	if err != nil || run.Status != store.Success || run.Vars["x"] != "" {
		t.Fatalf("set_json ran for the step without data: err = %v run = %+v", err, run)
	}
	if s, _ := run.Step("s"); !strings.Contains(s.Error, "output_format") {
		t.Errorf("step error = %q", s.Error)
	}
	if s, _ := run.Step("after"); s.Status != store.Success {
		t.Errorf("run did not continue after the allowed failure: %+v", s)
	}
}

// A prompt step goes through the same path as run and is parsed too.
func TestStructuredPromptStepIsParsed(t *testing.T) {
	ex := &scriptExec{fn: func(c call, _ int) (string, error) {
		if c.stdin == "ask" {
			return "Sure:\n{\"a\": 1}", nil
		}
		return "", nil
	}}
	run, err := runWith(t, ex, `
name: w
steps:
  - id: p
    prompt: ask
    output_format: json
  - id: use
    run: 'use {{.steps.p.json.a}}'
`, nil)
	if err != nil || ex.calls[1].command != "use 1" {
		t.Fatalf("err = %v run = %+v calls = %v", err, run, ex.calls)
	}
}

func BenchmarkRenderLargeData(b *testing.B) {
	big := make([]any, 100000)
	for i := range big {
		big[i] = map[string]any{"i": i, "s": "value"}
	}
	run := store.Run{
		ID:      "r",
		Steps:   []store.StepResult{{ID: "a", Status: store.Success, Data: big}},
		VarData: map[string]any{"v": big},
		Vars:    map[string]string{"v": ""},
	}
	r := &runner{Engine: Engine{Store: &memStore{}}, run: &run}
	for name, text := range map[string]string{
		"unused": "{{.steps.a.output}}",
		"json":   "{{len .steps.a.json}}",
		"vars":   "{{len .vars.v}}",
	} {
		b.Run(name, func(b *testing.B) {
			for b.Loop() {
				if _, err := r.render(text, &scope{}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
