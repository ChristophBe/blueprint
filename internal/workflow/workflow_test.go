package workflow

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const valid = `
name: fix
description: d
params:
  issue: {required: true}
  mode: {default: fast}
steps:
  - id: a
    run: echo {{.params.issue}}
  - id: b
    prompt: "fix {{.steps.a.output}} {{.params.mode}}"
`

func TestParseValid(t *testing.T) {
	w, err := Parse([]byte(valid))
	if err != nil {
		t.Fatal(err)
	}
	if w.Agent != DefaultAgent || len(w.Steps) != 2 {
		t.Errorf("unexpected workflow: %+v", w)
	}
}

func TestParseWait(t *testing.T) {
	for _, y := range []string{
		"name: n\nsteps: [{id: a, wait: 30s}]",
		"name: n\nsteps: [{id: a, wait: ' 30s '}]",
		"name: n\nparams: {delay: {default: 5s}}\nsteps: [{id: a, wait: '{{.params.delay}}'}]",
		"name: n\nparams: {delay: {}}\nsteps: [{id: a, wait: '{{.params.delay | default \"30s\"}}'}]",
	} {
		w, err := Parse([]byte(y))
		if err != nil || w.Steps[0].Wait == "" {
			t.Errorf("%q: %+v err = %v", y, w, err)
		}
	}
}

func TestParseWaitDuration(t *testing.T) {
	for in, want := range map[string]time.Duration{"30s": 30 * time.Second, " 2m\n": 2 * time.Minute, "24h": MaxWait} {
		if d, err := ParseWait(in); err != nil || d != want {
			t.Errorf("ParseWait(%q) = %v, %v; want %v", in, d, err, want)
		}
	}
	for _, in := range []string{"", "abc", "0s", "-1s", "3000h", "30"} {
		if _, err := ParseWait(in); err == nil || !strings.Contains(err.Error(), "invalid wait duration") {
			t.Errorf("ParseWait(%q) err = %v", in, err)
		}
	}
}

func TestParseErrors(t *testing.T) {
	tests := []struct{ name, yaml, want string }{
		{"bad yaml", "name: [", "parse workflow"},
		{"no name", "steps: [{id: a, run: x}]", "name is required"},
		{"no steps", "name: n", "at least one step"},
		{"bad id", "name: n\nsteps: [{id: 'a-b', run: x}]", "invalid id"},
		{"dup id", "name: n\nsteps: [{id: a, run: x}, {id: a, run: y}]", "duplicate"},
		{"both", "name: n\nsteps: [{id: a, run: x, prompt: y}]", "exactly one"},
		{"neither", "name: n\nsteps: [{id: a}]", "exactly one"},
		{"later ref", "name: n\nsteps: [{id: a, run: '{{.steps.b.output}}'}, {id: b, run: x}]", "not an earlier step"},
		{"bad template", "name: n\nsteps: [{id: a, run: 'echo {{.nope'}]", "invalid template"},
		{"unknown func", "name: n\nsteps: [{id: a, run: '{{nofunc 1}}'}]", "invalid template"},
		{"agent on run step", "name: n\nsteps: [{id: a, run: x, agent: foo}]", "only applies to prompt"},
		{"dir on loop", "name: n\nsteps: [{id: a, dir: /tmp, loop: {max: 1, steps: [{id: b, run: x}]}}]", "dir does not apply"},
		{"bad dir template", "name: n\nsteps: [{id: a, run: x, dir: '{{.nope'}]", "invalid template"},
		{"dir references later step", "name: n\nsteps: [{id: a, run: x, dir: '{{.steps.b.output}}'}, {id: b, run: x}]", "not an earlier step"},
		{"input and approve", "name: n\nsteps: [{id: a, input: q, approve: q}]", "exactly one"},
		{"input and run", "name: n\nsteps: [{id: a, input: q, run: x}]", "exactly one"},
		{"default on run step", "name: n\nsteps: [{id: a, run: x, default: d}]", "default only applies to input"},
		{"default on approve", "name: n\nsteps: [{id: a, approve: q, default: d}]", "default only applies to input"},
		{"dir on input", "name: n\nsteps: [{id: a, input: q, dir: /tmp}]", "dir does not apply"},
		{"agent on approve", "name: n\nsteps: [{id: a, approve: q, agent: x}]", "only applies to prompt"},
		{"bad question template", "name: n\nsteps: [{id: a, input: '{{.nope'}]", "invalid template"},
		{"question references later step", "name: n\nsteps: [{id: a, approve: '{{.steps.b.output}}'}, {id: b, run: x}]", "not an earlier step"},
		{"wait and run", "name: n\nsteps: [{id: a, wait: 1s, run: x}]", "exactly one"},
		{"wait not a duration", "name: n\nsteps: [{id: a, wait: abc}]", "invalid wait duration"},
		{"wait zero", "name: n\nsteps: [{id: a, wait: 0s}]", "invalid wait duration"},
		{"wait negative", "name: n\nsteps: [{id: a, wait: -1s}]", "invalid wait duration"},
		{"wait too long", "name: n\nsteps: [{id: a, wait: 3000h}]", "at most"},
		{"wait references undeclared step", "name: n\nsteps: [{id: a, wait: 1s, when: '{{eq .steps.zzz.status \"success\"}}'}]", "zzz"},
		{"dir on wait", "name: n\nsteps: [{id: a, wait: 1s, dir: /tmp}]", "dir does not apply"},
		{"agent on wait", "name: n\nsteps: [{id: a, wait: 1s, agent: x}]", "only applies to prompt"},
		{"default on wait", "name: n\nsteps: [{id: a, wait: 1s, default: x}]", "default only applies to input"},
		{"wait references later step", "name: n\nsteps: [{id: a, wait: '{{.steps.b.output}}'}, {id: b, run: x}]", "not an earlier step"},
		{"undeclared param", "name: n\nsteps: [{id: a, run: '{{.params.x}}'}]", "undeclared param"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.yaml))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want substring %q", err, tt.want)
			}
		})
	}
}

func TestResolveParams(t *testing.T) {
	w, _ := Parse([]byte(valid))
	got, err := w.ResolveParams(map[string]string{"issue": "7"})
	if err != nil || got["issue"] != "7" || got["mode"] != "fast" {
		t.Fatalf("got %v, %v", got, err)
	}
	if _, err := w.ResolveParams(nil); err == nil {
		t.Error("expected missing required error")
	}
	if _, err := w.ResolveParams(map[string]string{"issue": "1", "nope": "x"}); err == nil {
		t.Error("expected unknown param error")
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	if ws, err := Load(filepath.Join(dir, "missing")); err != nil || len(ws) != 0 {
		t.Fatalf("missing dir: %v %v", ws, err)
	}
	must(t, os.WriteFile(filepath.Join(dir, "a.yaml"), []byte(valid), 0o644))
	ws, err := Load(dir)
	if err != nil || len(ws) != 1 || ws[0].Name != "fix" {
		t.Fatalf("got %v, %v", ws, err)
	}
	must(t, os.WriteFile(filepath.Join(dir, "bad.yaml"), []byte("name: x"), 0o644))
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "bad.yaml") {
		t.Errorf("expected error naming bad.yaml, got %v", err)
	}
}

func TestParseAcceptsSprigAndRequired(t *testing.T) {
	y := "name: n\nparams: {x: {}}\nsteps: [{id: a, run: '{{ required \"need x\" .params.x | upper | quote }}'}]"
	if _, err := Parse([]byte(y)); err != nil {
		t.Fatal(err)
	}
}

const withLoop = `
name: heal
params: {x: {default: a}}
steps:
  - id: reproduce
    run: go test
    allow_failure: true
  - id: loop
    when: '{{ eq .steps.reproduce.status "failed" }}'
    loop:
      max: 3
      until: '{{ eq .steps.verify.status "success" }}'
      steps:
        - id: fix
          prompt: 'attempt {{.loop.index}}/{{.loop.max}} {{ .steps.verify.output | default .steps.reproduce.output }}'
        - id: verify
          run: go test
          allow_failure: true
  - id: report
    run: echo {{.steps.verify.output}} {{.steps.loop.iterations}}
`

func TestParseLoop(t *testing.T) {
	w, err := Parse([]byte(withLoop))
	if err != nil {
		t.Fatal(err)
	}
	l := w.Steps[1].Loop
	if l == nil || l.Max != 3 || len(l.Steps) != 2 || !w.Steps[0].AllowFailure || w.Steps[1].When == "" {
		t.Errorf("unexpected workflow: %+v", w.Steps)
	}
}

func TestParseLoopErrors(t *testing.T) {
	loop := func(extra string) string {
		return "name: n\nsteps:\n  - id: l\n    loop:\n" + extra
	}
	tests := []struct{ name, yaml, want string }{
		{"missing max", loop("      steps: [{id: a, run: x}]"), "max must be at least 1"},
		{"zero max", loop("      max: 0\n      steps: [{id: a, run: x}]"), "max must be at least 1"},
		{"no inner steps", loop("      max: 2"), "at least one step"},
		{"nested loop", loop("      max: 2\n      steps:\n        - id: b\n          loop: {max: 1, steps: [{id: c, run: x}]}"), "cannot be nested"},
		{"run and loop", "name: n\nsteps:\n  - id: l\n    run: x\n    loop: {max: 1, steps: [{id: a, run: x}]}", "exactly one"},
		{"dup id across nesting", "name: n\nsteps:\n  - id: a\n    run: x\n  - id: l\n    loop: {max: 1, steps: [{id: a, run: x}]}", "duplicate"},
		{"bad until template", loop("      max: 1\n      until: '{{.nope'\n      steps: [{id: a, run: x}]"), "invalid template"},
		{"until unknown step", loop("      max: 1\n      until: '{{.steps.zzz.status}}'\n      steps: [{id: a, run: x}]"), "not an earlier step"},
		{"inner references later outer step", "name: n\nsteps:\n  - id: l\n    loop: {max: 1, steps: [{id: a, run: '{{.steps.after.output}}'}]}\n  - id: after\n    run: x", "not an earlier step"},
		{"loop var outside loop", "name: n\nsteps: [{id: a, run: '{{.loop.index}}'}]", "only available inside a loop"},
		{"loop var in loop when", "name: n\nsteps:\n  - id: l\n    when: '{{.loop.index}}'\n    loop: {max: 1, steps: [{id: a, run: x}]}", "only available inside a loop"},
		{"bad when template", "name: n\nsteps: [{id: a, run: x, when: '{{.nope'}]", "invalid template"},
		{"when references later step", "name: n\nsteps: [{id: a, run: x, when: '{{.steps.b.status}}'}, {id: b, run: x}]", "not an earlier step"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.yaml))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want substring %q", err, tt.want)
			}
		})
	}
}

func TestParseDirAndAgent(t *testing.T) {
	y := `
name: n
params: {p: {}}
steps:
  - id: a
    run: pwd
  - id: b
    dir: '{{.run.dir}}/wt/{{.steps.a.output | trim}}/{{.params.p}}'
    agent: claude -p --permission-mode plan
    prompt: hi
`
	w, err := Parse([]byte(y))
	if err != nil {
		t.Fatal(err)
	}
	if w.Steps[1].Agent == "" || w.Steps[1].Dir == "" {
		t.Errorf("fields not parsed: %+v", w.Steps[1])
	}
}

// The workflows shipped in .blueprint/workflows must always be valid.
func TestBundledWorkflowsAreValid(t *testing.T) {
	ws, err := Load("../../.blueprint/workflows")
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, w := range ws {
		names[w.Name] = true
	}
	for _, want := range []string{"develop", "develop-commit", "develop-plan", "develop-review", "develop-test", "develop-publish", "develop-ci", "develop-issues"} {
		if !names[want] {
			t.Errorf("bundled workflow %q missing", want)
		}
	}
}

func TestParseGateSteps(t *testing.T) {
	y := `
name: n
params: {topic: {}}
steps:
  - id: plan
    run: echo plan
  - id: ok
    allow_failure: true
    approve: "Approve {{.params.topic}}? {{.steps.plan.output}}"
  - id: hint
    when: '{{ eq .steps.ok.status "failed" }}'
    input: "Hint?"
    default: none
`
	w, err := Parse([]byte(y))
	if err != nil {
		t.Fatal(err)
	}
	if w.Steps[1].Approve == "" || w.Steps[2].Input != "Hint?" || w.Steps[2].Default != "none" {
		t.Errorf("gate fields not parsed: %+v", w.Steps)
	}
}
