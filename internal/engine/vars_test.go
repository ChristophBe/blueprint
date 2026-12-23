package engine

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ChristophBe/dev-flow/internal/store"
)

// outByCmd returns an executor whose output is looked up by exact command.
func outByCmd(m map[string]string, fail ...string) *scriptExec {
	return &scriptExec{fn: func(c call, _ int) (string, error) {
		for _, f := range fail {
			if c.command == f {
				return m[c.command], errors.New("boom")
			}
		}
		return m[c.command], nil
	}}
}

func TestVarsDefaultsVisible(t *testing.T) {
	ex := outByCmd(nil)
	run, err := runWith(t, ex, `
name: w
vars: {x: hello}
steps:
  - id: a
    run: echo {{.vars.x}}
`, nil)
	if err != nil || ex.calls[0].command != "echo hello" || run.Vars["x"] != "hello" {
		t.Fatalf("run = %+v err = %v calls = %v", run, err, ex.calls)
	}
}

func TestVarsSetFromOutput(t *testing.T) {
	ex := outByCmd(map[string]string{"pick": " main\n"})
	run, err := runWith(t, ex, `
name: w
vars: {branch: ""}
steps:
  - id: pick
    run: pick
    set: {branch: "{{.steps.pick.output | trim}}"}
  - id: use
    run: use {{.vars.branch}}
`, nil)
	if err != nil || ex.calls[1].command != "use main" || run.Vars["branch"] != "main" {
		t.Fatalf("run = %+v err = %v calls = %v", run, err, ex.calls)
	}
}

func TestVarsSetNotAppliedOnFailureSkipOrApplyOnAllowFailure(t *testing.T) {
	// hard failure: unchanged
	run, err := runWith(t, outByCmd(nil, "a"), `
name: w
vars: {x: old}
steps:
  - id: a
    run: a
    set: {x: new}
`, nil)
	if err == nil || run.Vars["x"] != "old" {
		t.Errorf("failed step applied set: %+v err = %v", run.Vars, err)
	}
	// allow_failure: applied
	run, err = runWith(t, outByCmd(nil, "a"), `
name: w
vars: {x: old}
steps:
  - id: a
    run: a
    allow_failure: true
    set: {x: "{{.steps.a.status}}"}
`, nil)
	if err != nil || run.Vars["x"] != "failed" {
		t.Errorf("allow_failure set = %+v err = %v", run.Vars, err)
	}
	// skipped: unchanged
	run, err = runWith(t, outByCmd(nil), `
name: w
vars: {x: old}
steps:
  - id: a
    run: a
    when: "false"
    set: {x: new}
`, nil)
	if err != nil || run.Vars["x"] != "old" {
		t.Errorf("skipped step applied set: %+v err = %v", run.Vars, err)
	}
}

func TestVarsPersistAcrossLoopIterations(t *testing.T) {
	ex := outByCmd(nil)
	run, err := runWith(t, ex, `
name: w
vars: {n: "0"}
steps:
  - id: l
    loop:
      max: 10
      until: '{{ eq .vars.n "3" }}'
      steps:
        - id: t
          run: try {{.vars.n}}
          set: {n: "{{ add1 (atoi .vars.n) }}"}
`, nil)
	if err != nil || run.Vars["n"] != "3" || len(ex.calls) != 3 {
		t.Fatalf("vars = %+v err = %v calls = %v", run.Vars, err, ex.calls)
	}
	if ex.calls[2].command != "try 2" {
		t.Errorf("calls = %v", ex.calls)
	}
}

func TestVarsDeferSeesVarsAfterFailure(t *testing.T) {
	ex := outByCmd(nil, "boom")
	_, err := runWith(t, ex, `
name: w
vars: {x: ""}
steps:
  - id: a
    run: ok
    set: {x: set}
  - id: d
    defer:
      steps:
        - id: c
          run: cleanup {{.vars.x}}
  - id: b
    run: boom
`, nil)
	if err == nil || ex.calls[len(ex.calls)-1].command != "cleanup set" {
		t.Fatalf("err = %v calls = %v", err, ex.calls)
	}
}

func TestVarsSetIsAtomicAndUsesOldValues(t *testing.T) {
	run, err := runWith(t, outByCmd(nil), `
name: w
vars: {a: one, b: two}
steps:
  - id: s
    run: x
    set: {a: "{{.vars.b}}", b: "{{.vars.a}}"}
`, nil)
	if err != nil || run.Vars["a"] != "two" || run.Vars["b"] != "one" {
		t.Fatalf("vars = %+v err = %v", run.Vars, err)
	}
	// a render error applies nothing and fails the step
	run, err = runWith(t, outByCmd(nil), `
name: w
vars: {a: one, b: two}
steps:
  - id: s
    run: x
    set: {a: changed, b: '{{ required "nope" "" }}'}
`, nil)
	if err == nil || !strings.Contains(err.Error(), "nope") || run.Vars["a"] != "one" {
		t.Fatalf("vars = %+v err = %v", run.Vars, err)
	}
	if st, _ := run.Step("s"); st.Status != store.Failed {
		t.Errorf("step = %+v", st)
	}
}

func TestVarsPersistedAndCloned(t *testing.T) {
	ms := &memStore{}
	run, err := Engine{Exec: outByCmd(nil), Store: ms}.Run(context.Background(), wf(t, `
name: w
vars: {x: a}
steps:
  - id: s
    run: x
    set: {x: b}
`), nil)
	if err != nil {
		t.Fatal(err)
	}
	if first := ms.saves[0]; first.Vars["x"] != "a" {
		t.Errorf("first snapshot vars = %+v", first.Vars)
	}
	// the snapshot taken when step s finished already has the new value
	found := false
	for _, s := range ms.saves {
		if s.Vars["x"] == "b" {
			found = true
		}
	}
	if !found || run.Vars["x"] != "b" {
		t.Errorf("new value not persisted: %+v", run.Vars)
	}
	ms.saves[0].Vars["x"] = "mutated"
	if run.Vars["x"] != "b" {
		t.Errorf("snapshot shares the map with the run")
	}
}
