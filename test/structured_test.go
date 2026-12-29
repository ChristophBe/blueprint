package test

import (
	"strings"
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

const structuredFlow = `
name: structured
params: {payload: {default: '{"count": 2, "items": ["a", "b"], "who": "ada"}'}}
vars: {items: ""}
steps:
  - id: scan
    run: "printf '%s' '{{.params.payload}}'"
    output_format: json
    output_schema:
      type: object
      required: [count, items]
      properties:
        count: {type: integer}
        items: {type: array, items: {type: string}}
        who: {type: string, enum: [ada, bob]}
    set_json: {items: "{{.steps.scan.json.items | toJson}}"}
  - id: use
    run: 'echo "{{.steps.scan.json.count}} {{index .vars.items 1}} {{.steps.scan.json.who}}"'
`

// TestStructuredOutputFeedsLaterSteps parses output, validates it and keeps it as data and as a var.
func TestStructuredOutputFeedsLaterSteps(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, map[string]string{"structured.yaml": structuredFlow})
	code, r := runJSON(t, bin, dir, "structured")
	use, _ := r.Step("use")
	if code != 0 || r.Status != store.Success || strings.TrimSpace(use.Output) != "2 b ada" {
		t.Fatalf("code %d, run %s, use = %q (%s)", code, r.Status, use.Output, r.Error)
	}
	_, out, _ := exec1(t, bin, dir, "result", r.ID, "scan", "--json")
	if strings.TrimSpace(out) != `{"count":2,"items":["a","b"],"who":"ada"}` {
		t.Errorf("result --json = %q", out)
	}
	// a step without output_format has no data
	if code, _, errOut := exec1(t, bin, dir, "result", r.ID, "use", "--json"); code == 0 || !strings.Contains(errOut, "output_format") {
		t.Errorf("result --json of a plain step: code %d, %q", code, errOut)
	}
}

// TestStructuredOutputFailures: bad JSON and schema violations fail the step, name the path and never quote the value.
func TestStructuredOutputFailures(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, map[string]string{"structured.yaml": structuredFlow})
	for name, tc := range map[string]struct{ payload, want string }{
		"not json":       {"this is not json s3cr3t", "invalid JSON"},
		"wrong type":     {`{"count": 2, "items": ["a", 7, "c"], "who": "ada"}`, "items[1]"},
		"missing key":    {`{"items": []}`, "count"},
		"not in enum":    {`{"count": 1, "items": [], "who": "mallory-s3cr3t"}`, "who"},
		"fractional":     {`{"count": 1.5, "items": []}`, "count"},
		"top level null": {`null`, "null"},
	} {
		t.Run(name, func(t *testing.T) {
			code, r := runJSON(t, bin, dir, "structured", "-p", "payload="+tc.payload)
			scan, _ := r.Step("scan")
			use, _ := r.Step("use")
			if code != 1 || r.Status != store.Failed || scan.Status != store.Failed || use.Status != store.Pending {
				t.Fatalf("code %d, run %s, scan %s, use %s", code, r.Status, scan.Status, use.Status)
			}
			if !strings.Contains(r.Error, tc.want) && !strings.Contains(scan.Error, tc.want) {
				t.Errorf("error lacks %q: run %q, step %q", tc.want, r.Error, scan.Error)
			}
			if strings.Contains(r.Error+scan.Error, "s3cr3t") {
				t.Errorf("the error quotes the output: %q / %q", r.Error, scan.Error)
			}
		})
	}
}

// TestStructuredOutputFindsJSONInProse takes the fenced answer out of an agent-like text.
func TestStructuredOutputFindsJSONInProse(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, map[string]string{"prose.yaml": "name: prose\nsteps:\n" +
		"  - id: answer\n    output_format: json\n    run: |\n      echo 'Sure, here you go:'\n      echo '```json'\n      echo '{\"verdict\": \"approved\"}'\n      echo '```'\n      echo 'Anything else?'\n" +
		"  - id: gate\n    when: '{{ eq .steps.answer.json.verdict \"approved\" }}'\n    run: echo merged\n"})
	code, r := runJSON(t, bin, dir, "prose")
	gate, _ := r.Step("gate")
	if code != 0 || strings.TrimSpace(gate.Output) != "merged" {
		t.Fatalf("code %d, gate %+v, error %q", code, gate, r.Error)
	}
}

// TestStructuredOutputAllowedFailure: a tolerated parse error leaves the run going without data.
func TestStructuredOutputAllowedFailure(t *testing.T) {
	bin := build(t)
	dir := projectWith(t, map[string]string{"tolerant.yaml": `
name: tolerant
steps:
  - {id: bad, run: echo nope, output_format: json, allow_failure: true}
  - {id: after, run: 'echo went on {{.steps.bad.status}}'}
`})
	code, r := runJSON(t, bin, dir, "tolerant")
	after, _ := r.Step("after")
	if code != 0 || r.Status != store.Success || strings.TrimSpace(after.Output) != "went on failed" {
		t.Fatalf("code %d, run %s, after %q", code, r.Status, after.Output)
	}
}

// TestStructuredOutputIsCheckedWhenLoading rejects wrong uses before anything runs.
func TestStructuredOutputIsCheckedWhenLoading(t *testing.T) {
	bin := build(t)
	for name, y := range map[string]string{
		"json of a step without output_format": "name: a\nsteps:\n  - {id: x, run: echo '{}'}\n  - {id: y, run: 'echo {{.steps.x.json.k}}'}\n",
		"unknown schema keyword":               "name: a\nsteps:\n  - id: x\n    run: echo '{}'\n    output_format: json\n    output_schema: {type: object, minItems: 1}\n",
		"schema without output_format":         "name: a\nsteps:\n  - id: x\n    run: echo '{}'\n    output_schema: {type: object}\n",
		"unknown schema type":                  "name: a\nsteps:\n  - id: x\n    run: echo '{}'\n    output_format: json\n    output_schema: {type: map}\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := projectWith(t, map[string]string{"a.yaml": y})
			if code, _, errOut := exec1(t, bin, dir, "run", "a"); code == 0 || errOut == "" {
				t.Errorf("code %d, stderr %q: the workflow was accepted", code, errOut)
			}
		})
	}
}
