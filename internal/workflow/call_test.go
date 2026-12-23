package workflow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseCall(t *testing.T) {
	y := `
name: n
params: {version: {}}
steps:
  - id: a
    run: echo hi
  - id: build
    call: build-image
    with: {tag: "{{.params.version}}-{{.steps.a.output}}"}
`
	w, err := Parse([]byte(y))
	if err != nil {
		t.Fatal(err)
	}
	if s := w.Steps[1]; s.Call != "build-image" || s.With["tag"] == "" {
		t.Errorf("call not parsed: %+v", s)
	}
}

func TestParseCallErrors(t *testing.T) {
	cases := []struct{ name, step, want string }{
		{"call and run", "{id: a, call: x, run: echo}", "exactly one of"},
		{"with without call", "{id: a, run: echo, with: {k: v}}", "with only applies"},
		{"dir", "{id: a, call: x, dir: .}", "dir and agent do not apply"},
		{"agent", "{id: a, call: x, agent: cat}", "dir and agent do not apply"},
		{"bad step ref", "{id: a, call: x, with: {k: '{{.steps.nope.output}}'}}", "not an earlier step"},
		{"bad param ref", "{id: a, call: x, with: {k: '{{.params.nope}}'}}", "undeclared param"},
		{"bad template", "{id: a, call: x, with: {k: '{{'}}", "invalid template"},
	}
	for _, c := range cases {
		_, err := Parse([]byte("name: n\nsteps: [" + c.step + "]"))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", c.name, err, c.want)
		}
	}
}

func mustParse(t *testing.T, y string) Workflow {
	t.Helper()
	w, err := Parse([]byte(y))
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestValidateCalls(t *testing.T) {
	callee := `
name: callee
params: {tag: {required: true}, opt: {}}
steps: [{id: a, run: echo}]
`
	caller := func(with string) string {
		return "name: caller\nsteps:\n  - id: c\n    call: callee\n" + with
	}
	cases := []struct{ name, caller, want string }{
		{"ok", caller("    with: {tag: x}\n"), ""},
		{"ok in loop", "name: caller\nsteps:\n  - id: l\n    loop:\n      max: 1\n      steps:\n        - {id: c, call: callee, with: {tag: x}}\n", ""},
		{"unknown target", "name: caller\nsteps: [{id: c, call: nope}]", `unknown workflow "nope"`},
		{"unknown key", caller("    with: {tag: x, bogus: y}\n"), `unknown param "bogus"`},
		{"missing required", caller(""), `required param "tag"`},
		{"unknown target in defer", "name: caller\nsteps:\n  - id: d\n    defer:\n      steps: [{id: c, call: nope}]\n", "unknown workflow"},
	}
	for _, c := range cases {
		err := ValidateCalls([]Workflow{mustParse(t, callee), mustParse(t, c.caller)})
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: err = %v, want %q", c.name, err, c.want)
		}
	}
}

func TestValidateCallsCycles(t *testing.T) {
	mk := func(name, target string) Workflow {
		return mustParse(t, "name: "+name+"\nsteps: [{id: c, call: "+target+"}]")
	}
	leaf := mustParse(t, "name: leaf\nsteps: [{id: a, run: echo}]")
	cases := []struct {
		name string
		all  []Workflow
		want string
	}{
		{"self", []Workflow{mk("a", "a")}, "a -> a"},
		{"direct", []Workflow{mk("a", "b"), mk("b", "a")}, "cycle"},
		{"indirect", []Workflow{mk("a", "b"), mk("b", "c"), mk("c", "a")}, "a -> b -> c -> a"},
		{"diamond is fine", []Workflow{mk("a", "b"), mk("b", "leaf"), mk("c", "leaf"), leaf}, ""},
	}
	for _, c := range cases {
		err := ValidateCalls(c.all)
		switch {
		case c.want == "" && err != nil:
			t.Errorf("%s: %v", c.name, err)
		case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
			t.Errorf("%s: err = %v, want %q", c.name, err, c.want)
		}
	}
}

func TestLoadValidatesCalls(t *testing.T) {
	dir := t.TempDir()
	write := func(file, y string) {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(y), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a.yaml", "name: a\nsteps: [{id: c, call: b}]")
	write("b.yaml", "name: b\nsteps: [{id: c, call: a}]")
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Errorf("err = %v, want cycle", err)
	}
	write("b.yaml", "name: b\nsteps: [{id: c, run: echo}]")
	if _, err := Load(dir); err != nil {
		t.Errorf("valid pair: %v", err)
	}
}

func TestLoadRejectsDuplicateNames(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"a.yaml", "b.yaml"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("name: same\nsteps: [{id: x, run: echo}]"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	_, err := Load(dir)
	if err == nil || !strings.Contains(err.Error(), "b.yaml") || !strings.Contains(err.Error(), "already used by a.yaml") {
		t.Errorf("err = %v", err)
	}
}

func TestValidateCallsDuplicateNames(t *testing.T) {
	a := mustParse(t, "name: a\nsteps: [{id: x, run: echo}]")
	if err := ValidateCalls([]Workflow{a, a}); err != nil {
		t.Errorf("duplicates without calls must load: %v", err)
	}
	caller := mustParse(t, "name: c\nsteps: [{id: x, call: a}]")
	err := ValidateCalls([]Workflow{a, a, caller})
	if err == nil || !strings.Contains(err.Error(), "several workflows have that name") {
		t.Errorf("err = %v", err)
	}
}

func TestParseRejectsTemplatedCall(t *testing.T) {
	_, err := Parse([]byte("name: n\nparams: {x: {}}\nsteps: [{id: a, call: '{{.params.x}}'}]"))
	if err == nil || !strings.Contains(err.Error(), "cannot be templated") {
		t.Errorf("err = %v", err)
	}
}

func TestValidateCallsEmptyWithCountsAsMissing(t *testing.T) {
	callee := mustParse(t, "name: callee\nparams: {tag: {required: true}}\nsteps: [{id: a, run: echo}]")
	caller := mustParse(t, "name: caller\nsteps: [{id: c, call: callee, with: {tag: ''}}]")
	if err := ValidateCalls([]Workflow{callee, caller}); err == nil || !strings.Contains(err.Error(), `required param "tag"`) {
		t.Errorf("err = %v", err)
	}
}
