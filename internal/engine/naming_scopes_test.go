package engine

import (
	"context"
	"testing"

	"github.com/ChristophBe/blueprint/internal/store"
)

// Steps inside a defer block get their description, rendered when the deferred
// block runs (so it sees the final run status).
func TestDescriptionInDeferInnerSteps(t *testing.T) {
	w := wf(t, `name: n
params: {p: {}}
steps:
  - id: d
    defer:
      steps:
        - {id: c, description: "clean {{.params.p}} after {{.run.status}}", run: echo}
  - id: a
    run: echo
`)
	run, err := Engine{Exec: &fakeExec{}, Store: &memStore{}}.Run(context.Background(), w, map[string]string{"p": "x"})
	if err != nil {
		t.Fatal(err)
	}
	d, _ := run.Step("d")
	if len(d.Deferred) != 1 || d.Deferred[0].Description != "clean x after success" {
		t.Errorf("deferred = %+v", d.Deferred)
	}
}

// Every pass of a loop renders the inner descriptions again, so a retried step
// shows the current iteration and the previous result's status.
func TestDescriptionRenderedOnEveryLoopPass(t *testing.T) {
	w := wf(t, `name: n
steps:
  - id: l
    loop:
      max: 3
      until: '{{ eq .loop.index 3 }}'
      steps:
        - {id: c, description: "pass {{.loop.index}}/{{.loop.max}}", run: echo}
`)
	run, err := Engine{Exec: &fakeExec{}, Store: &memStore{}}.Run(context.Background(), w, nil)
	if err != nil || run.Status != store.Success {
		t.Fatalf("run = %+v err = %v", run, err)
	}
	its := run.Steps[0].Iterations
	if len(its) != 3 {
		t.Fatalf("iterations = %d", len(its))
	}
	for i, it := range its {
		if got, want := it.Steps[0].Description, []string{"pass 1/3", "pass 2/3", "pass 3/3"}[i]; got != want {
			t.Errorf("pass %d description = %q, want %q", i+1, got, want)
		}
	}
}
