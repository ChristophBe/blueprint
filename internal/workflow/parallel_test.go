package workflow

import (
	"strings"
	"testing"
)

func TestParseParallel(t *testing.T) {
	w, err := Parse([]byte(`
name: n
vars: {v: ""}
steps:
  - {id: first, run: x}
  - id: p
    parallel:
      max: 2
      steps:
        - {id: a, run: 'x {{.steps.first.output}}'}
        - {id: b, run: y}
    set: {v: '{{.steps.a.output}}{{.steps.b.output}}'}
  - {id: after, run: '{{.steps.a.output}} {{.steps.b.output}}'}
`))
	if err != nil || w.Steps[1].Parallel == nil || w.Steps[1].Parallel.Max != 2 || len(w.Steps[1].Parallel.Steps) != 2 {
		t.Fatalf("w = %+v err = %v", w, err)
	}
}

func TestParseParallelErrors(t *testing.T) {
	tests := []struct{ name, yaml, want string }{
		{"no steps", "name: n\nsteps: [{id: p, parallel: {steps: []}}]", "at least two"},
		{"one step", "name: n\nsteps: [{id: p, parallel: {steps: [{id: a, run: x}]}}]", "use the step directly"},
		{"sibling in nested loop", "name: n\nsteps: [{id: p, parallel: {steps: [{id: l, loop: {max: 1, steps: [{id: a, run: x}]}}, {id: b, run: '{{.steps.a.output}}'}]}}]", "cannot read each other's results"},
		{"negative max", "name: n\nsteps: [{id: p, parallel: {max: -1, steps: [{id: a, run: x}, {id: b, run: y}]}}]", "must not be negative"},
		{"combined kind", "name: n\nsteps: [{id: p, run: z, parallel: {steps: [{id: a, run: x}, {id: b, run: y}]}}]", "exactly one"},
		{"sibling output", "name: n\nsteps: [{id: p, parallel: {steps: [{id: a, run: x}, {id: b, run: '{{.steps.a.output}}'}]}}]", "not an earlier step"},
		{"set in branch", "name: n\nvars: {v: ''}\nsteps: [{id: p, parallel: {steps: [{id: a, run: x, set: {v: y}}, {id: b, run: y}]}}]", "set cannot be used inside a parallel"},
		{"set in nested", "name: n\nvars: {v: ''}\nsteps: [{id: p, parallel: {steps: [{id: l, loop: {max: 1, steps: [{id: a, run: x, set: {v: y}}]}}, {id: b, run: y}]}}]", "set cannot be used inside a parallel"},
		{"set in nested parallel", "name: n\nvars: {v: ''}\nsteps: [{id: p, parallel: {steps: [{id: q, parallel: {steps: [{id: a, run: x, set: {v: y}}, {id: c, run: z}]}}, {id: b, run: y}]}}]", "set cannot be used inside a parallel"},
		{"defer branch", "name: n\nsteps: [{id: p, parallel: {steps: [{id: d, defer: {steps: [{id: c, run: x}]}}, {id: b, run: y}]}}]", "cannot be a branch"},
		{"dir", "name: n\nsteps: [{id: p, dir: x, parallel: {steps: [{id: a, run: x}, {id: b, run: y}]}}]", "dir does not apply"},
		{"dup id", "name: n\nsteps: [{id: p, parallel: {steps: [{id: a, run: x}, {id: a, run: y}]}}]", "duplicate"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.yaml))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestParallelCallsAreValidated(t *testing.T) {
	a, err := Parse([]byte("name: a\nsteps: [{id: p, parallel: {steps: [{id: x, call: b}, {id: y, run: z}]}}]"))
	must(t, err)
	b, err := Parse([]byte("name: b\nsteps: [{id: p, parallel: {steps: [{id: x, call: a}, {id: y, run: z}]}}]"))
	must(t, err)
	if err := ValidateCalls([]Workflow{a, b}); err == nil || !strings.Contains(err.Error(), "cycle") {
		t.Fatalf("err = %v, want a call cycle", err)
	}
}
