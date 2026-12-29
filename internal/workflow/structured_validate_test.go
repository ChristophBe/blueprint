package workflow

import (
	"strings"
	"testing"
	"text/template"
)

func parsed(t *testing.T, s string) any {
	t.Helper()
	v, err := ParseStructured(s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestValidateSchema(t *testing.T) {
	obj := Schema{Type: "object", Required: []string{"id", "items"}, Properties: map[string]Schema{
		"id":    {Type: "integer"},
		"kind":  {Type: "string", Enum: []any{"a", "b"}},
		"items": {Type: "array", Items: &Schema{Type: "object", Required: []string{"id"}, Properties: map[string]Schema{"id": {Type: "string"}}}},
	}}
	tests := []struct {
		name   string
		schema Schema
		in     string
		want   string // error substring, empty = valid
	}{
		{"ok", obj, `{"id": 1, "kind": "a", "items": [{"id": "x"}]}`, ""},
		{"missing key", obj, `{"id": 1}`, `output: missing required key "items"`},
		{"wrong type", obj, `{"id": "1", "items": []}`, "id: expected integer, got string"},
		{"fractional", obj, `{"id": 1.5, "items": []}`, "id: expected integer, got non-integer number"},
		{"integer as 1.0", obj, `{"id": 1.0, "items": []}`, ""},
		{"nested path", obj, `{"id": 1, "items": [{"id": "a"}, {"id": "b"}, {"id": 3}]}`, "items[2].id: expected string, got number"},
		{"enum", obj, `{"id": 1, "kind": "zzz", "items": []}`, "kind: not one of the allowed values"},
		{"number", Schema{Type: "number"}, `[1]`, "expected number, got array"},
		{"number ok", Schema{Type: "number"}, `1.5`, ""},
		{"boolean", Schema{Type: "boolean"}, `true`, ""},
		{"boolean bad", Schema{Type: "boolean"}, `"true"`, "expected boolean, got string"},
		{"numeric enum", Schema{Enum: []any{1, 2}}, `2`, ""},
		{"numeric enum bad", Schema{Enum: []any{1, 2}}, `3`, "allowed values"},
		{"array type", Schema{Type: "array"}, `{"a":1}`, "expected array, got object"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateStructured(tt.schema, parsed(t, tt.in))
			switch {
			case tt.want == "" && err != nil:
				t.Fatalf("err = %v", err)
			case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestValidateDoesNotLeakValues(t *testing.T) {
	s := Schema{Type: "object", Properties: map[string]Schema{"tok": {Type: "integer"}, "n": {Type: "string"}, "e": {Enum: []any{"ok"}}}}
	for _, in := range []string{`{"tok": "hunter2"}`, `{"n": 123456}`, `{"e": "hunter2"}`, `{"tok": 1.5123}`} {
		err := ValidateStructured(s, parsed(t, in))
		if err == nil || strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "123456") || strings.Contains(err.Error(), "5123") {
			t.Errorf("%s: err = %v", in, err)
		}
	}
}

func TestSchemaCheck(t *testing.T) {
	bad := []Schema{
		{Type: "float"},
		{Type: "object", Required: []string{"x"}},
		{Type: "string", Properties: map[string]Schema{"a": {}}},
		{Type: "object", Items: &Schema{}},
		{Properties: map[string]Schema{"a": {Type: "nope"}}},
	}
	for i, s := range bad {
		if err := s.Check(); err == nil {
			t.Errorf("%d: want error", i)
		}
	}
	good := Schema{Type: "object", Required: []string{"a"}, Properties: map[string]Schema{"a": {Type: "array", Items: &Schema{Type: "string"}}}}
	if err := good.Check(); err != nil {
		t.Error(err)
	}
}

func TestOutputSchemaParse(t *testing.T) {
	cases := map[string]string{
		"without output_format": "name: w\nsteps:\n  - {id: a, run: x, output_schema: {type: object}}\n",
		"loop step":             "name: w\nsteps:\n  - id: a\n    output_format: json\n    output_schema: {type: object}\n    loop:\n      max: 1\n      steps: [{id: b, run: x}]\n",
		"unknown type":          "name: w\nsteps:\n  - {id: a, run: x, output_format: json, output_schema: {type: nope}}\n",
		"required not declared": "name: w\nsteps:\n  - {id: a, run: x, output_format: json, output_schema: {type: object, required: [k]}}\n",
	}
	for name, y := range cases {
		if _, err := Parse([]byte(y)); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	w, err := Parse([]byte("name: w\nsteps:\n  - {id: a, run: x, output_format: json, output_schema: {type: object, required: [k], properties: {k: {type: string}}}}\n"))
	if err != nil || w.Steps[0].OutputSchema == nil || w.Steps[0].OutputSchema.Required[0] != "k" {
		t.Fatalf("w = %+v err = %v", w, err)
	}
}

func TestConditionHelpers(t *testing.T) {
	render := func(tpl string, data any) string {
		t.Helper()
		tm, err := template.New("t").Funcs(Funcs()).Parse(tpl)
		if err != nil {
			t.Fatal(err)
		}
		var b strings.Builder
		if err := tm.Execute(&b, data); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	d := map[string]any{"out": `{"a": [1]}`, "bad": "nope", "m": map[string]any{"a": []any{}, "z": nil}}
	tests := map[string]string{
		`{{isJSON .out}}`:                       "true",
		`{{isJSON .bad}}`:                       "false",
		`{{isJSON .nothing}}`:                   "false",
		`{{jsonValid .out}}`:                    "true",
		`{{hasKey .m "a"}}`:                     "true",
		`{{hasKey .m "z"}}`:                     "true",
		`{{hasKey .m "q"}}`:                     "false",
		`{{hasKey .bad "q"}}`:                   "false",
		`{{jsonType .m}}`:                       "object",
		`{{jsonType .m.a}}`:                     "array",
		`{{jsonType .bad}}`:                     "string",
		`{{jsonType .m.z}}`:                     "null",
		`{{jsonType 1.5}}`:                      "number",
		`{{jsonType true}}`:                     "boolean",
		`{{not (isJSON .bad)}}`:                 "true",
		`{{and (isJSON .out) (hasKey .m "a")}}`: "true",
	}
	for tpl, want := range tests {
		if got := render(tpl, d); got != want {
			t.Errorf("%s = %q, want %q", tpl, got, want)
		}
	}
}
