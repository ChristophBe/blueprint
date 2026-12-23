package workflow

import (
	"strings"
	"testing"
)

func TestParseVarsAndSet(t *testing.T) {
	w, err := Parse([]byte(`
name: w
vars: {a: "0", b: ""}
steps:
  - id: s
    run: x
    set: {a: "{{.steps.s.output}}", b: "{{.vars.a}}"}
  - id: l
    loop:
      max: 2
      steps:
        - id: i
          run: y
          set: {a: "{{.steps.i.output}}"}
  - id: d
    defer:
      steps:
        - id: c
          run: z
          set: {b: "{{.vars.a}}"}
`))
	if err != nil || w.Vars["a"] != "0" || w.Steps[0].Set["b"] == "" {
		t.Fatalf("w = %+v err = %v", w, err)
	}
}

// A step or param named "vars" is not a reference to a workflow var.
func TestParseVarsRefIgnoresStepAndParamNamedVars(t *testing.T) {
	_, err := Parse([]byte(`
name: w
vars: {a: x}
params: {vars: {}}
steps:
  - id: vars
    run: x
  - id: s
    run: 'echo {{.steps.vars.output}} {{.params.vars}} {{.vars.a}}'
`))
	if err != nil {
		t.Fatalf("false positive: %v", err)
	}
}

func TestParseVarsErrors(t *testing.T) {
	cases := map[string]struct{ y, want string }{
		"undeclared set":   {"vars: {a: x}\nsteps: [{id: s, run: x, set: {b: y}}]", "undeclared var"},
		"undeclared ref":   {"steps: [{id: s, run: 'echo {{.vars.zz}}'}]", "undeclared var"},
		"set on loop":      {"vars: {a: x}\nsteps: [{id: s, set: {a: y}, loop: {max: 1, steps: [{id: i, run: x}]}}]", "set does not apply"},
		"set on defer":     {"vars: {a: x}\nsteps: [{id: s, set: {a: y}, defer: {steps: [{id: i, run: x}]}}]", "set does not apply"},
		"bad template":     {"vars: {a: x}\nsteps: [{id: s, run: x, set: {a: '{{ .x '}}]", "invalid template"},
		"later step":       {"vars: {a: x}\nsteps: [{id: s, run: x, set: {a: '{{.steps.t.output}}'}}, {id: t, run: y}]", "not an earlier step"},
		"bad declared":     {"vars: {a-b: x}\nsteps: [{id: s, run: x}]", "invalid var name"},
		"bad name":         {"vars: {a: x}\nsteps: [{id: s, run: x, set: {'a-b': y}}]", "invalid var name"},
		"until undeclared": {"steps: [{id: l, loop: {max: 2, until: '{{eq .vars.zz \"1\"}}', steps: [{id: i, run: x}]}}]", "undeclared var"},
	}
	for name, c := range cases {
		_, err := Parse([]byte("name: w\n" + c.y))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", name, err, c.want)
		}
	}
}
