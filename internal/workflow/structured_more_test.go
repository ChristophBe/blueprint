package workflow

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseStructuredEmbeddedFallbackIsConservative(t *testing.T) {
	for _, in := range []string{
		"Processed OK, see [1]",
		"done [] ",
		"[INFO] build finished [3 warnings]",
		"result:\n[1, 2, 3]\nbye",
		"{bad} [1]",
	} {
		if v, err := ParseStructured(in); err == nil {
			t.Errorf("ParseStructured(%q) = %#v, want error", in, v)
		}
	}
	// an object followed by a footnote or a log line with brackets is still found
	for _, in := range []string{
		"{\"a\": 1}\n[1] see docs",
		"[INFO] start\n{\"a\": 1}\n[INFO] done [ok]",
	} {
		v, err := ParseStructured(in)
		if err != nil || !reflect.DeepEqual(v, map[string]any{"a": json.Number("1")}) {
			t.Errorf("ParseStructured(%q) = %#v, %v", in, v, err)
		}
	}
}

func TestParseStructuredNull(t *testing.T) {
	for _, in := range []string{"null", " null\n", "```json\nnull\n```"} {
		if v, err := ParseStructured(in); err == nil || !strings.Contains(err.Error(), "null") {
			t.Errorf("ParseStructured(%q) = %#v, %v, want a null error", in, v, err)
		}
	}
	if v, err := ParseStructured(`{"a": null}`); err != nil || v == nil {
		t.Errorf("object with a null field = %#v, %v", v, err)
	}
}

func TestParseStructuredErrorWrapsAndHidesOutput(t *testing.T) {
	_, err := ParseStructured(`password=hunter2 {"a": `)
	var se *json.SyntaxError
	if err == nil || !errors.As(err, &se) || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("err = %v, want a wrapped *json.SyntaxError without the output", err)
	}
}

func largeLog() string {
	return strings.Repeat("[x {y [ { ", 50000) + `{"a": 1}`
}

func TestParseStructuredLargeInput(t *testing.T) {
	start := time.Now()
	v, err := ParseStructured(largeLog())
	if err != nil || !reflect.DeepEqual(v, map[string]any{"a": json.Number("1")}) {
		t.Fatalf("got %#v, %v", v, err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %v", d)
	}
}

func BenchmarkParseStructuredLargeInput(b *testing.B) {
	in := largeLog()
	for b.Loop() {
		if _, err := ParseStructured(in); err != nil {
			b.Fatal(err)
		}
	}
}

func TestStructuredValidateMore(t *testing.T) {
	loop := "loop: {max: 1, steps: [{id: i, run: x}]}"
	bad := map[string]struct{ y, want string }{
		"on parallel":         {"name: w\nsteps: [{id: s, output_format: json, parallel: {steps: [{id: i, run: x}]}}]", "only applies to run, prompt and call"},
		"on input":            {"name: w\nsteps: [{id: s, output_format: json, input: q}]", "only applies to run, prompt and call"},
		"set_json on loop":    {"name: w\nvars: {v: ''}\nsteps: [{id: s, set_json: {v: '1'}, " + loop + "}]", "set_json"},
		"set_json name":       {"name: w\nvars: {v: ''}\nsteps: [{id: s, run: x, set_json: {'a-b': '1'}}]", "in set_json"},
		"set name":            {"name: w\nvars: {v: ''}\nsteps: [{id: s, run: x, set: {'a-b': '1'}}]", "in set "},
		"json typo":           {"name: w\nsteps: [{id: a, run: x, output_format: json}, {id: b, run: '{{.steps.aa.json.n}}'}]", "not an earlier step"},
		"json without format": {"name: w\nsteps: [{id: a, run: x}, {id: b, run: '{{.steps.a.json.n}}'}]", "no output_format"},
		"own json w/o format": {"name: w\nvars: {v: ''}\nsteps: [{id: a, run: x, set_json: {v: '{{.steps.a.json}}'}}]", "no output_format"},
	}
	for name, tt := range bad {
		_, err := Parse([]byte(tt.y))
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tt.want)
		}
	}
	ok := "name: w\nsteps:\n  - id: a\n    run: x\n    output_format: json\n  - id: l\n    loop: {max: 1, steps: [{id: in, run: x, output_format: json}]}\n  - id: b\n    run: '{{.steps.a.json.n}} {{.steps.in.json.n}}'\n"
	if _, err := Parse([]byte(ok)); err != nil {
		t.Errorf("valid references: %v", err)
	}
}
