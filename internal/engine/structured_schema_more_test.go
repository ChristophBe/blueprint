package engine

import (
	"strings"
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

func callsOf(ex *scriptExec) string {
	got := ""
	for _, c := range ex.calls {
		got += c.command
	}
	return got
}

func TestValidOfSkippedAndPlainSteps(t *testing.T) {
	ex := outByCmd(map[string]string{"emit": `{"n": 1}`}, "bad")
	_, err := runWith(t, ex, `
name: w
steps:
  - {id: skipped, run: S, when: 'false'}
  - {id: plain, run: P}
  - {id: checked, run: emit, output_format: json}
  - {id: bad, run: bad, allow_failure: true}
  - {id: a, run: A, when: '{{.steps.skipped.valid}}'}
  - {id: b, run: B, when: '{{.steps.plain.valid}}'}
  - {id: c, run: C, when: '{{.steps.bad.valid}}'}
  - {id: d, run: D, when: '{{not .steps.bad.valid}}'}
  - {id: e, run: E, when: '{{.steps.checked.valid}}'}
`, nil)
	if err != nil {
		t.Fatal(err)
	}
	// only a step with output_format that succeeded is valid
	if got := callsOf(ex); got != "PemitbadDE" {
		t.Errorf("calls = %q", got)
	}
}

func TestValidOfStepThatRunsLater(t *testing.T) {
	ex := outByCmd(map[string]string{"emit": `{"n": 1}`})
	_, err := runWith(t, ex, `
name: w
steps:
  - id: l
    loop:
      max: 2
      until: '{{.steps.later.valid}}'
      steps:
        - {id: first, run: F, when: '{{.steps.later.valid}}'}
        - {id: p, parallel: {steps: [{id: p1, run: P1, when: '{{.steps.later.valid}}'}, {id: p2, run: P2}]}}
        - {id: later, run: emit, output_format: json}
`, nil)
	if err != nil {
		t.Fatal(err)
	}
	// in the first iteration "later" has not run yet, so .valid is false and
	// "first" is skipped; the loop ends after that iteration
	if got := callsOf(ex); got != "P2emit" {
		t.Errorf("calls = %q", got)
	}
}

func TestLoopNeverValidEndsAtMax(t *testing.T) {
	ex := outByCmd(map[string]string{"emit": `{"n": "bad"}`})
	run, err := runWith(t, ex, `
name: w
steps:
  - id: ask
    loop:
      max: 3
      until: '{{.steps.x.valid}}'
      steps:
        - id: x
          run: emit
          output_format: json
          output_schema: {type: object, properties: {n: {type: integer}}}
          allow_failure: true
`, nil)
	if count(ex.calls, "emit") != 3 {
		t.Fatalf("calls = %v", ex.calls)
	}
	s, _ := run.Step("ask")
	if len(s.Iterations) != 3 {
		t.Errorf("iterations = %d", len(s.Iterations))
	}
	// a loop that never becomes valid fails the loop step and the run
	if err == nil || !strings.Contains(err.Error(), "max iterations") || run.Status != store.Failed || s.Status != store.Failed {
		t.Errorf("err = %v run = %s loop = %s %s", err, run.Status, s.Status, s.Error)
	}
}

func TestIfAndUntilHelpers(t *testing.T) {
	n := 0
	ex := &scriptExec{fn: func(c call, _ int) (string, error) {
		if c.command == "emit" {
			n++
			if n >= 2 {
				return `{"ok": true}`, nil
			}
			return "not json", nil
		}
		return "", nil
	}}
	run, err := runWith(t, ex, `
name: w
steps:
  - id: poll
    loop:
      max: 5
      until: '{{isJSON .steps.x.output}}'
      steps:
        - {id: x, run: emit}
  - id: k
    loop:
      max: 5
      until: '{{hasKey .steps.y.json "ok"}}'
      steps:
        - {id: y, run: emit, output_format: json}
`, nil)
	if err != nil || run.Status != store.Success {
		t.Fatalf("err = %v run = %+v", err, run)
	}
	if count(ex.calls, "emit") != 3 {
		t.Errorf("calls = %v", ex.calls)
	}
}

func TestIfWithHelpers(t *testing.T) {
	ex := outByCmd(map[string]string{"emit": `{"a": 1}`})
	_, err := runWith(t, ex, `
name: w
steps:
  - {id: x, run: emit, output_format: json}
  - {id: y, run: 'Y{{if hasKey .steps.x.json "a"}}1{{end}}{{if hasKey .steps.x.json "b"}}2{{end}}{{if not (isJSON .steps.x.output)}}3{{end}}'}
`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := callsOf(ex); got != "emitY1" {
		t.Errorf("calls = %q", got)
	}
}

func TestHasKeyOnVarsBeforeSetJSON(t *testing.T) {
	ex := outByCmd(nil)
	_, err := runWith(t, ex, `
name: w
vars: {x: hi}
steps:
  - {id: a, run: A, when: '{{hasKey .vars "x"}}'}
  - {id: b, run: B, when: '{{hasKey .vars "nope"}}'}
`, nil)
	if err != nil || callsOf(ex) != "A" {
		t.Errorf("err = %v calls = %q", err, callsOf(ex))
	}
}

func TestHelpersOnNilData(t *testing.T) {
	ex := outByCmd(map[string]string{"emit": `{"n": "x"}`})
	_, err := runWith(t, ex, `
name: w
steps:
  - id: x
    run: emit
    output_format: json
    output_schema: {type: object, properties: {n: {type: integer}}}
    allow_failure: true
  - {id: a, run: A, when: '{{hasKey .steps.x.json "n"}}'}
  - {id: b, run: B, when: '{{eq (jsonType .steps.x.json) "null"}}'}
  - {id: c, run: C, when: '{{isJSON .steps.x.json}}'}
  - {id: d, run: D, when: '{{hasKey .steps.x.json 1}}'}
`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := callsOf(ex); got != "emitB" {
		t.Errorf("calls = %q", got)
	}
}

func TestOutputFormatErrorKeepsPrefix(t *testing.T) {
	ex := outByCmd(map[string]string{"emit": "not json"})
	_, err := runWith(t, ex, "name: w\nsteps:\n  - {id: x, run: emit, output_format: json, output_schema: {type: object}}\n", nil)
	if err == nil || !strings.Contains(err.Error(), "output_format:") || strings.Contains(err.Error(), "output_schema:") {
		t.Errorf("err = %v", err)
	}
}

func TestSchemaFailureAllowFailureSkipsSetAndSetJSON(t *testing.T) {
	ex := outByCmd(map[string]string{"emit": `{"n": "x"}`})
	run, err := runWith(t, ex, `
name: w
vars: {v: "", j: ""}
steps:
  - id: x
    run: emit
    output_format: json
    output_schema: {type: object, properties: {n: {type: integer}}}
    allow_failure: true
    set: {v: "{{.steps.x.output}}"}
    set_json: {j: "{{.steps.x.json | toJson}}"}
`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if run.Vars["v"] != "" || run.VarData["j"] != nil {
		t.Errorf("vars = %v data = %v", run.Vars, run.VarData)
	}
}

func TestSchemaFailureInParallelBranch(t *testing.T) {
	ex := outByCmd(map[string]string{"emit": `{"n": "x"}`, "other": "ok"})
	run, err := runWith(t, ex, `
name: w
steps:
  - id: p
    parallel:
      steps:
        - {id: x, run: emit, output_format: json, output_schema: {type: object, properties: {n: {type: integer}}}}
        - {id: z, run: other}
`, nil)
	if err == nil || !strings.Contains(err.Error(), "output_schema") || run.Status != store.Failed {
		t.Fatalf("err = %v run = %+v", err, run)
	}
	if s, _ := run.Step("x"); s.Status != store.Failed || s.Data != nil {
		t.Errorf("step x = %+v", s)
	}
	if s, _ := run.Step("p"); s.Status != store.Failed {
		t.Errorf("step p = %+v", s)
	}
}

func TestSchemaFailureInDeferStep(t *testing.T) {
	ex := outByCmd(map[string]string{"emit": `{"n": "x"}`})
	run, err := runWith(t, ex, `
name: w
steps:
  - id: d
    defer:
      steps:
        - {id: x, run: emit, output_format: json, output_schema: {type: object, properties: {n: {type: integer}}}}
  - {id: after, run: A}
`, nil)
	if err == nil || !strings.Contains(err.Error(), "output_schema") || run.Status != store.Failed {
		t.Fatalf("err = %v run = %+v", err, run)
	}
	if s, _ := run.Step("x"); s.Status != store.Failed || s.Data != nil {
		t.Errorf("step x = %+v", s)
	}
}
