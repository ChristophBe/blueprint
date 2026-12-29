package workflow

import (
	"strings"
	"testing"
	"text/template"
)

func TestValidateKindMismatch(t *testing.T) {
	obj := Schema{Required: []string{"a"}, Properties: map[string]Schema{"a": {}}}
	if err := ValidateStructured(obj, "x"); err == nil || !strings.Contains(err.Error(), "expected object, got string") {
		t.Errorf("err = %v", err)
	}
	if err := ValidateStructured(Schema{Items: &Schema{}}, "x"); err == nil || !strings.Contains(err.Error(), "expected array") {
		t.Errorf("err = %v", err)
	}
}

func TestValidatePathsAndNulls(t *testing.T) {
	nested := Schema{Type: "object", Required: []string{"a"}, Properties: map[string]Schema{
		"a": {Type: "object", Required: []string{"b"}, Properties: map[string]Schema{"b": {Type: "string", Enum: []any{"x"}}}}}}
	grid := Schema{Type: "array", Items: &Schema{Type: "array", Items: &Schema{Type: "integer"}}}
	tests := []struct {
		name   string
		schema Schema
		in     string
		want   string
	}{
		{"nested path", nested, `{"a": {"b": 1}}`, "a.b: expected string, got number"},
		{"nested enum", nested, `{"a": {"b": "y"}}`, "a.b: not one of the allowed values"},
		{"nested ok", nested, `{"a": {"b": "x"}}`, ""},
		{"top array path", Schema{Type: "array", Items: &Schema{Type: "string"}}, `["a", 1]`, "[1]: expected string, got number"},
		{"array of arrays", grid, `[[1], [2, "x"]]`, "[1][1]: expected integer, got string"},
		{"required null", Schema{Required: []string{"a"}, Properties: map[string]Schema{"a": {}}}, `{"a": null}`, ""},
		{"null typed", Schema{Type: "object", Properties: map[string]Schema{"a": {Type: "string"}}}, `{"a": null}`, "a: expected string, got null"},
	}
	for _, tt := range tests {
		err := ValidateStructured(tt.schema, parsed(t, tt.in))
		if (tt.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), tt.want)) {
			t.Errorf("%s: err = %v, want %q", tt.name, err, tt.want)
		}
	}
}

func TestEnumEqual(t *testing.T) {
	tests := []struct {
		e    any
		in   string
		want bool
	}{
		{"a", `"a"`, true}, {"a", `"b"`, false}, {true, `true`, true}, {true, `false`, false},
		{nil, `null`, true}, {nil, `0`, false}, {1, `"1"`, false}, {"1", `1`, false}, {1, `true`, false},
		{map[string]any{"a": 1}, `{"a": 1}`, false}, {[]any{1}, `[1]`, false},
		{1, `1.0`, true}, {1, `1e0`, true}, {2.5, `2.5`, true}, {uint64(9007199254740992), `9007199254740993`, false},
		{9007199254740992, `9007199254740992`, true}, {1000, `1e3`, true},
	}
	for _, tt := range tests {
		if got := enumEqual(tt.e, val(t, tt.in)); got != tt.want {
			t.Errorf("enumEqual(%#v, %s) = %v", tt.e, tt.in, got)
		}
	}
}

func TestIntegerEdges(t *testing.T) {
	for in, want := range map[string]bool{"1e2": true, "1e3": true, "1e30": true, "1.0": true, "1.5": false, "1e-2": false,
		"123456789012345678901234567890": true, "9223372036854775808": true} {
		if got := isInteger(parsed(t, in)); got != want {
			t.Errorf("isInteger(%s) = %v", in, got)
		}
	}
	if err := ValidateStructured(Schema{Type: "integer"}, parsed(t, "1e30")); err != nil {
		t.Error(err)
	}
	for v, want := range map[string]string{"1e30": "number", "null": "null", "[]": "array", "{}": "object", `"s"`: "string"} {
		if got := JSONType(val(t, v)); got != want {
			t.Errorf("JSONType(%s) = %s", v, got)
		}
	}
	if JSONType(struct{}{}) != "unknown" {
		t.Error("unknown type")
	}
}

func TestSchemaCheckEnumAndNested(t *testing.T) {
	bad := []Schema{
		{Enum: []any{map[string]any{"a": 1}}},
		{Enum: []any{[]any{1}}},
		{Type: "string", Enum: []any{1}},
		{Type: "integer", Enum: []any{1.5}},
		{Type: "integer", Enum: []any{1, nil}},
		{Type: "object", Properties: map[string]Schema{"a": {Type: "array", Items: &Schema{Type: "bad"}}}},
		{Type: "array", Items: &Schema{Type: "array", Items: &Schema{Enum: []any{[]any{}}}}},
	}
	for i, s := range bad {
		if err := s.Check(); err == nil {
			t.Errorf("%d: want error", i)
		}
	}
	if err := (Schema{Enum: []any{1, "a", true, nil}}).Check(); err != nil {
		t.Error(err)
	}
}

func TestOutputSchemaParseMore(t *testing.T) {
	const pre = "output_format: json, output_schema: "
	steps := map[string]string{
		"defer":    "{id: a, " + pre + "{type: object}, defer: {steps: [{id: b, run: x}]}}",
		"parallel": "{id: a, " + pre + "{type: object}, parallel: {steps: [{id: b, run: x}]}}",
		"wait":     "{id: a, " + pre + "{type: object}, wait: 1s}",
		"input":    "{id: a, " + pre + "{type: object}, input: {prompt: p}}",
		"approve":  "{id: a, " + pre + "{type: object}, approve: {prompt: p}}",
		"typo":     "{id: a, run: x, " + pre + "{require: [a]}}",
		"keyword":  "{id: a, run: x, " + pre + "{type: array, minItems: 1}}",
		"nested":   "{id: a, run: x, " + pre + "{properties: {a: {additionalProperties: false}}}}",
		"enum obj": "{id: a, run: x, " + pre + "{enum: [{a: 1}]}}",
		"bad enum": "{id: a, run: x, " + pre + "{type: string, enum: [1]}}",
		"required": "{id: a, run: x, " + pre + "{type: object, required: [k], properties: {j: {}}}}",
	}
	for name, st := range steps {
		if _, err := Parse([]byte("name: w\nsteps:\n  - " + st + "\n")); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	w, err := Parse([]byte("name: w\nsteps:\n  - {id: a, run: x, " + pre + "{enum: [1, 2.5, a, true, null]}}\n"))
	if err != nil {
		t.Fatal(err)
	}
	e := w.Steps[0].OutputSchema.Enum
	if len(e) != 5 || !enumEqual(e[0], parsed(t, "1")) || !enumEqual(e[1], parsed(t, "2.5")) || !enumEqual(e[4], nil) {
		t.Errorf("enum = %#v", e)
	}
}

func TestOutputFormatUnknownRejected(t *testing.T) {
	if _, err := Parse([]byte("name: w\nsteps:\n  - {id: a, run: x, output_format: xml}\n")); err == nil {
		t.Error("want error")
	}
}

// val is parsed that also accepts a top-level null, which ParseStructured rejects.
func val(t *testing.T, s string) any {
	t.Helper()
	if s == "null" {
		return nil
	}
	return parsed(t, s)
}

func TestHasKeyNonStringArgs(t *testing.T) {
	tm, err := template.New("t").Funcs(Funcs()).Parse(`{{hasKey .m 1}}{{hasKey .m .nothing}}{{hasKey .nothing "a"}}{{hasKey .m "a"}}`)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	if err := tm.Execute(&b, map[string]any{"m": map[string]any{"a": 1}}); err != nil || b.String() != "falsefalsefalsetrue" {
		t.Errorf("out = %q err = %v", b.String(), err)
	}
}

func TestHasKeyOnStringMap(t *testing.T) {
	tm, err := template.New("t").Funcs(Funcs()).Parse(`{{hasKey .m "a"}}{{hasKey .m "b"}}`)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	if err := tm.Execute(&b, map[string]any{"m": map[string]string{"a": "x"}}); err != nil || b.String() != "truefalse" {
		t.Errorf("out = %q err = %v", b.String(), err)
	}
}

func TestValidateKindBeforeEnum(t *testing.T) {
	s := Schema{Enum: []any{"a"}, Properties: map[string]Schema{"k": {}}}
	if err := ValidateStructured(s, "b"); err == nil || !strings.Contains(err.Error(), "expected object, got string") {
		t.Errorf("err = %v", err)
	}
	// a schema without type but with required/properties rejects null
	for _, sc := range []Schema{
		{Required: []string{"a"}, Properties: map[string]Schema{"a": {}}},
		{Properties: map[string]Schema{"a": {}}},
	} {
		if err := ValidateStructured(sc, nil); err == nil || !strings.Contains(err.Error(), "expected object, got null") {
			t.Errorf("err = %v", err)
		}
	}
}

func TestEnumEqualHugeExponent(t *testing.T) {
	for _, in := range []string{"1e999999999", "1e-999999999", "123456789012345678901234567890e999999999"} {
		if enumEqual(1, val(t, in)) || enumEqual(0, val(t, in)) {
			t.Errorf("%s equals a small number", in)
		}
		if !enumEqual(val(t, in), val(t, in)) {
			t.Errorf("%s not equal to itself", in)
		}
	}
}

func TestOutputSchemaMustBeMapping(t *testing.T) {
	for _, sc := range []string{"string", "[type, object]", "42"} {
		_, err := Parse([]byte("name: w\nsteps:\n  - {id: a, run: x, output_format: json, output_schema: " + sc + "}\n"))
		if err == nil {
			t.Errorf("output_schema: %s accepted", sc)
		}
	}
}
