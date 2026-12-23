package workflow

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestParseStructured(t *testing.T) {
	tests := []struct {
		name, in string
		want     any
	}{
		{"object", ` {"a": "x"} `, map[string]any{"a": "x"}},
		{"array", `[1, 2]`, []any{json.Number("1"), json.Number("2")}},
		{"fenced", "```json\n{\"a\": true}\n```\n", map[string]any{"a": true}},
		{"fence without lang", "```\n[\"x\"]\n```", []any{"x"}},
		{"prose around", "Here you go:\n{\"a\": 1}\nHope it helps.", map[string]any{"a": json.Number("1")}},
		{"last of several", `{"a": 1} then {"b": 2}`, map[string]any{"b": json.Number("2")}},
		{"big number", `{"n": 12345678901234567890}`, map[string]any{"n": json.Number("12345678901234567890")}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseStructured(tt.in)
			if err != nil || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %#v, %v; want %#v", got, err, tt.want)
			}
		})
	}
}

func TestParseStructuredErrors(t *testing.T) {
	for _, in := range []string{"", "  \n", "plain text", `{"a": 1`, "true x", "{bad} trailing"} {
		if v, err := ParseStructured(in); err == nil {
			t.Errorf("ParseStructured(%q) = %v, want error", in, v)
		}
	}
	_, err := ParseStructured("not json " + strings.Repeat("x", 500) + "\nsecond line")
	if err == nil || len(err.Error()) > 300 || strings.Contains(err.Error(), "\n") || strings.Contains(err.Error(), "xxx") {
		t.Errorf("error should be short, single-line and not quote the output, got %v", err)
	}
}

func TestStructuredValidate(t *testing.T) {
	bad := map[string]string{
		"unknown format":      "name: w\nsteps: [{id: s, run: x, output_format: yaml}]",
		"on loop":             "name: w\nsteps: [{id: s, output_format: json, loop: {max: 1, steps: [{id: i, run: x}]}}]",
		"on defer":            "name: w\nsteps: [{id: s, output_format: json, defer: {steps: [{id: i, run: x}]}}]",
		"on wait":             "name: w\nsteps: [{id: s, output_format: json, wait: 1s}]",
		"on gate":             "name: w\nsteps: [{id: s, output_format: json, approve: ok}]",
		"json in desc":        "name: w\nsteps: [{id: a, run: x, output_format: json}, {id: s, run: x, description: '{{.steps.a.json.n}}'}]",
		"json in name":        "name: w\nrun_name: '{{.steps.a.json.n}}'\nsteps: [{id: a, run: x, output_format: json}]",
		"set both":            "name: w\nvars: {v: ''}\nsteps: [{id: s, run: x, set: {v: a}, set_json: {v: b}}]",
		"set_json undeclared": "name: w\nsteps: [{id: s, run: x, set_json: {v: b}}]",
	}
	for name, y := range bad {
		if _, err := Parse([]byte(y)); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	ok := "name: w\nvars: {v: ''}\nsteps: [{id: a, run: x, output_format: json, set_json: {v: '{{.steps.a.json | toJson}}'}}, {id: b, run: '{{.steps.a.json.n}}'}]"
	if _, err := Parse([]byte(ok)); err != nil {
		t.Fatal(err)
	}
}
