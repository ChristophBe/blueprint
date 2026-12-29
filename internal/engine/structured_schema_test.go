package engine

import (
	"strings"
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

func TestOutputSchemaFailsStep(t *testing.T) {
	ex := outByCmd(map[string]string{"emit": `{"n": "secret-value"}`})
	run, err := runWith(t, ex, `
name: w
steps:
  - id: x
    run: emit
    output_format: json
    output_schema: {type: object, required: [n], properties: {n: {type: integer}}}
  - {id: after, run: after}
`, nil)
	if err == nil || !strings.Contains(err.Error(), "output_schema: n: expected integer, got string") || strings.Contains(err.Error(), "secret-value") || run.Status != store.Failed || len(ex.calls) != 1 {
		t.Fatalf("err = %v run = %+v", err, run)
	}
}

func TestOutputSchemaAllowFailure(t *testing.T) {
	ex := outByCmd(map[string]string{"emit": `{"n": "x"}`})
	run, err := runWith(t, ex, `
name: w
vars: {v: ""}
steps:
  - id: x
    run: emit
    output_format: json
    output_schema: {type: object, properties: {n: {type: integer}}}
    allow_failure: true
    set_json: {v: "{{.steps.x.json | toJson}}"}
  - id: after
    when: '{{not .steps.x.valid}}'
    run: after
`, nil)
	if err != nil || len(ex.calls) != 2 {
		t.Fatalf("err = %v calls = %v", err, ex.calls)
	}
	if s, _ := run.Step("x"); s.Status != store.Failed || s.Data != nil || run.VarData["v"] != nil {
		t.Errorf("step = %+v vars = %v", s, run.VarData)
	}
}

func TestLoopUntilValid(t *testing.T) {
	emits := 0
	ex := &scriptExec{fn: func(c call, _ int) (string, error) {
		emits++
		if emits >= 2 {
			return `{"n": 1}`, nil
		}
		return `{"n": "bad"}`, nil
	}}
	run, err := runWith(t, ex, `
name: w
steps:
  - id: l
    loop:
      max: 5
      until: '{{.steps.x.valid}}'
      steps:
        - id: x
          run: emit
          output_format: json
          output_schema: {type: object, properties: {n: {type: integer}}}
          allow_failure: true
`, nil)
	if err != nil || run.Status != store.Success || count(ex.calls, "emit") != 2 {
		t.Fatalf("err = %v status = %s calls = %v", err, run.Status, ex.calls)
	}
}

func TestWhenWithStructuredHelpers(t *testing.T) {
	ex := outByCmd(map[string]string{"emit": `{"items": [1], "name": "n"}`, "text": "plain"})
	_, err := runWith(t, ex, `
name: w
steps:
  - {id: x, run: emit, output_format: json}
  - {id: t, run: text}
  - {id: a, run: A, when: '{{hasKey .steps.x.json "items"}}'}
  - {id: b, run: B, when: '{{hasKey .steps.x.json "nope"}}'}
  - {id: c, run: C, when: '{{eq (jsonType .steps.x.json.items) "array"}}'}
  - {id: d, run: D, when: '{{isJSON .steps.t.output}}'}
  - {id: e, run: E, when: '{{not (isJSON .steps.t.output)}}'}
  - {id: f, run: F, when: '{{isJSON .steps.x.output}}'}
`, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := ""
	for _, c := range ex.calls {
		got += c.command
	}
	if got != "emittextACEF" {
		t.Errorf("calls = %q", got)
	}
}
