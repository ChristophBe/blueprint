package workflow

import (
	"strings"
	"testing"
)

func TestParseDefer(t *testing.T) {
	w, err := Parse([]byte("name: n\nsteps:\n  - {id: a, run: x}\n  - {id: d, defer: {steps: [{id: c, run: 'echo {{.steps.a.output}} {{.run.status}}'}]}}"))
	if err != nil || w.Steps[1].Defer == nil || len(w.Steps[1].Defer.Steps) != 1 {
		t.Fatalf("w = %+v err = %v", w, err)
	}
}

func TestParseDeferErrors(t *testing.T) {
	tests := []struct{ name, yaml, want string }{
		{"empty", "name: n\nsteps: [{id: d, defer: {steps: []}}]", "at least one step"},
		{"with run", "name: n\nsteps: [{id: d, run: x, defer: {steps: [{id: c, run: y}]}}]", "exactly one"},
		{"with prompt", "name: n\nsteps: [{id: d, prompt: x, defer: {steps: [{id: c, run: y}]}}]", "exactly one"},
		{"with loop", "name: n\nsteps: [{id: d, loop: {max: 1, steps: [{id: e, run: z}]}, defer: {steps: [{id: c, run: y}]}}]", "exactly one"},
		{"with dir", "name: n\nsteps: [{id: d, dir: x, defer: {steps: [{id: c, run: y}]}}]", "dir and agent"},
		{"with agent", "name: n\nsteps: [{id: d, agent: x, defer: {steps: [{id: c, run: y}]}}]", "agent"},
		{"with when", "name: n\nsteps: [{id: d, when: 'true', defer: {steps: [{id: c, run: y}]}}]", "when does not apply"},
		{"dup id", "name: n\nsteps: [{id: a, run: x}, {id: d, defer: {steps: [{id: a, run: y}]}}]", "duplicate"},
		{"undeclared ref", "name: n\nsteps: [{id: d, defer: {steps: [{id: c, run: '{{.steps.nope.output}}'}]}}]", "not an earlier step"},
		{"later ref", "name: n\nsteps: [{id: d, defer: {steps: [{id: c, run: '{{.steps.a.output}}'}]}}, {id: a, run: x}]", "not an earlier step"},
		{"body id not visible after defer", "name: n\nsteps: [{id: d, defer: {steps: [{id: c, run: y}]}}, {id: e, run: '{{.steps.c.output}}'}]", "not an earlier step"},
		{"loop in defer in loop", "name: n\nsteps: [{id: l, loop: {max: 2, steps: [{id: d, defer: {steps: [{id: l2, loop: {max: 1, steps: [{id: c, run: x}]}}]}}]}}]", "loops cannot be nested"},
		{"run.error in run", "name: n\nsteps: [{id: d, defer: {steps: [{id: c, run: 'notify {{.run.error}}'}]}}]", "BLUEPRINT_RUN_ERROR"},
		{"run.error in dir", "name: n\nsteps: [{id: d, defer: {steps: [{id: c, run: x, dir: '{{.run.error}}'}]}}]", "BLUEPRINT_RUN_ERROR"},
		{"bad timeout", "name: n\nsteps: [{id: d, defer: {timeout: soon, steps: [{id: c, run: y}]}}]", "timeout"},
		{"negative timeout", "name: n\nsteps: [{id: d, defer: {timeout: -5m, steps: [{id: c, run: y}]}}]", "timeout"},
		{"run.error with spaces", "name: n\nsteps: [{id: d, defer: {steps: [{id: c, run: 'notify {{ .run.error }}'}]}}]", "BLUEPRINT_RUN_ERROR"},
		{"run piped", "name: n\nsteps: [{id: d, defer: {steps: [{id: c, run: 'notify {{.run | toJson}}'}]}}]", "BLUEPRINT_RUN_ERROR"},
		{"run via index", "name: n\nsteps: [{id: d, defer: {steps: [{id: c, run: 'notify {{index .run \"error\"}}'}]}}]", "BLUEPRINT_RUN_ERROR"},
		{"run via with", "name: n\nsteps: [{id: d, defer: {steps: [{id: c, run: 'notify {{with .run}}{{.error}}{{end}}'}]}}]", "BLUEPRINT_RUN_ERROR"},
		{"run.error in loop in defer", "name: n\nsteps: [{id: d, defer: {steps: [{id: l, loop: {max: 1, steps: [{id: c, run: 'x {{.run.error}}'}]}}]}}]", "BLUEPRINT_RUN_ERROR"},
		{"zero timeout", "name: n\nsteps: [{id: d, defer: {timeout: 0s, steps: [{id: c, run: y}]}}]", "timeout"},
		{"nested", "name: n\nsteps: [{id: d, defer: {steps: [{id: e, defer: {steps: [{id: c, run: y}]}}]}}]", "nested"},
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

func TestParseDeferOK(t *testing.T) {
	for name, y := range map[string]string{
		"timeout":           "name: n\nsteps: [{id: d, defer: {timeout: 30m, steps: [{id: c, run: y}]}}]",
		"run.error prompt":  "name: n\nsteps: [{id: d, defer: {steps: [{id: c, prompt: 'failed: {{.run.error}}'}]}}]",
		"run.error in when": "name: n\nsteps: [{id: d, defer: {steps: [{id: c, run: y, when: '{{ne .run.error \"\"}}'}]}}]",
		"safe run vars":     "name: n\nsteps: [{id: d, defer: {steps: [{id: c, run: 'echo {{.run.id}} {{.run.dir}} {{.run.status}}'}]}}]",
		"step named run":    "name: n\nsteps: [{id: run, run: x}, {id: d, defer: {steps: [{id: c, run: 'echo {{.steps.run.output}}'}]}}]",
		"run.error outside": "name: n\nsteps: [{id: a, run: 'echo {{.run.error}}'}]",
		"loop in defer":     "name: n\nsteps: [{id: d, defer: {steps: [{id: l, loop: {max: 2, steps: [{id: c, run: y}]}}]}}]",
	} {
		if _, err := Parse([]byte(y)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}
