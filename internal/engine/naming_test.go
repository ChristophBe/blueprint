package engine

import (
	"context"
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

const namedFlow = `
name: n
run_name: "fix {{.params.issue}}"
params:
  issue: {required: true}
steps:
  - id: a
    description: "look at {{.params.issue}}"
    run: echo hi
  - id: b
    description: "after {{.steps.a.status}}"
    run: echo b
  - id: l
    loop:
      max: 2
      steps:
        - id: c
          description: "pass {{.loop.index}}"
          run: echo c
`

func TestRunNameAndDescriptions(t *testing.T) {
	ex := &fakeExec{out: map[string]string{"echo hi": "HI"}}
	run, err := Engine{Exec: ex, Store: &memStore{}}.Run(context.Background(), wf(t, namedFlow), map[string]string{"issue": "42"})
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if run.Name != "fix 42" {
		t.Errorf("name = %q", run.Name)
	}
	if s, _ := run.Step("a"); s.Description != "look at 42" {
		t.Errorf("a = %q", s.Description)
	}
	if s, _ := run.Step("b"); s.Description != "after success" {
		t.Errorf("b = %q", s.Description)
	}
	if got := run.Steps[2].Iterations[1].Steps[0].Description; got != "pass 2" {
		t.Errorf("loop step description = %q (%+v)", got, run.Steps[2].Iterations)
	}
}

func TestRunNameOverrideWins(t *testing.T) {
	run, err := Engine{Exec: &fakeExec{}, Store: &memStore{}, RunName: "mine"}.Run(context.Background(),
		wf(t, "name: n\nrun_name: x\nsteps: [{id: a, run: echo}]"), nil)
	if err != nil || run.Name != "mine" {
		t.Fatalf("name = %q err = %v", run.Name, err)
	}
}

func TestDescriptionRenderErrorDoesNotFailStep(t *testing.T) {
	// `required` fails only at render time
	w := wf(t, `name: n
steps:
  - id: a
    description: '{{required "boom" ""}}'
    run: echo
`)
	run, err := Engine{Exec: &fakeExec{}, Store: &memStore{}}.Run(context.Background(), w, nil)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	if s, _ := run.Step("a"); s.Description != "" {
		t.Errorf("description = %q", s.Description)
	}
}
