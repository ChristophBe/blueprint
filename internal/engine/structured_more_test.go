package engine

import (
	"strings"
	"testing"

	"github.com/ChristophBe/dev-flow/internal/store"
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
  - {id: bad, run: bad, allow_failure: true}
  - {id: a, run: A, when: '{{.steps.skipped.valid}}'}
  - {id: b, run: B, when: '{{.steps.plain.valid}}'}
  - {id: c, run: C, when: '{{.steps.bad.valid}}'}
  - {id: d, run: D, when: '{{not .steps.bad.valid}}'}
`, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := callsOf(ex); got != "PbadBD" {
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
	t.Logf("err = %v run = %s loop = %s %s", err, run.Status, s.Status, s.Error)
	if len(s.Iterations) != 3 {
		t.Errorf("iterations = %d", len(s.Iterations))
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
